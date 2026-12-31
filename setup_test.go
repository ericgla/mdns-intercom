package main

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var wordFormat = regexp.MustCompile(`^[a-z1-9]{4}(-[a-z1-9]{4}){3}$`)

func TestFirstStartGeneratesSecretsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	first, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !wordFormat.MatchString(first.Channel) || !wordFormat.MatchString(first.AccessCode) || first.Channel == first.AccessCode {
		t.Fatalf("unexpected secrets %q and %q", first.Channel, first.AccessCode)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v, error %v", info.Mode(), err)
	}
	again, err := loadConfig(path)
	if err != nil || again.Channel != first.Channel || again.AccessCode != first.AccessCode {
		t.Fatalf("second start changed the secrets, error %v", err)
	}
}

func TestExistingSettingsAreKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	complete := `{"name":"Den","channel":"My House","access_code":"a-long-access-code","lan_ip":"192.168.1.20"}`
	if err := os.WriteFile(path, []byte(complete), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := loadConfig(path); err != nil || cfg.Channel != "My House" {
		t.Fatalf("channel %q, error %v", cfg.Channel, err)
	}
	if data, _ := os.ReadFile(path); string(data) != complete {
		t.Fatal("a complete config was rewritten")
	}

	partial := `{"name":"Den","channel":"","access_code":"a-long-access-code","lan_ip":"192.168.1.20","peers":[{"name":"Office","ip":"192.168.1.32","port":8181,"announce_only":true}]}`
	if err := os.WriteFile(path, []byte(partial), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path)
	if err != nil || !wordFormat.MatchString(cfg.Channel) || cfg.AccessCode != "a-long-access-code" ||
		cfg.Name != "Den" || len(cfg.Peers) != 1 || !cfg.Peers[0].AnnounceOnly {
		t.Fatalf("config after filling in the channel: %+v, error %v", cfg, err)
	}
}

func TestRandomWordsDiffer(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		word := randomWord()
		if seen[word] || !wordFormat.MatchString(word) {
			t.Fatalf("bad or repeated word %q", word)
		}
		seen[word] = true
	}
}

func TestEnvironmentOverridesAreNotSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("INTERCOM_CHANNEL", " Our House ")
	t.Setenv("INTERCOM_LAN_IP", "192.168.1.9")
	t.Setenv("INTERCOM_WEB_PORT", "9443")
	t.Setenv("INTERCOM_LAN_PORT", "")
	cfg, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Channel != "Our House" || cfg.LANIP != "192.168.1.9" || cfg.WebListen != "0.0.0.0:9443" ||
		cfg.LANPort != 8181 || cfg.TLSCert != "cert.pem" || cfg.TLSKey != "key.pem" || !wordFormat.MatchString(cfg.AccessCode) {
		t.Fatalf("config with environment settings: %+v", cfg)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "Our House") || strings.Contains(string(data), "192.168.1.9") || !strings.Contains(string(data), cfg.AccessCode) {
		t.Fatalf("saved config %s, error %v", data, err)
	}
	again, err := readConfig(path)
	if err != nil || again.AccessCode != cfg.AccessCode {
		t.Fatalf("second start changed the access code, error %v", err)
	}
	t.Setenv("INTERCOM_WEB_PORT", "https")
	if _, err := readConfig(path); err == nil {
		t.Fatal("accepted a web port that is not a number")
	}
}

func TestSelfSignedCertificate(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	read := func() string {
		data, err := os.ReadFile(cert)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if err := ensureCertificate(cert, key, "192.168.1.9"); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil || pair.Leaf.VerifyHostname("192.168.1.9") != nil {
		t.Fatalf("unusable certificate, error %v", err)
	}
	if info, err := os.Stat(key); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v, error %v", info.Mode(), err)
	}
	first := read()
	if err := ensureCertificate(cert, key, "192.168.1.9"); err != nil || read() != first {
		t.Fatalf("replaced a good certificate, error %v", err)
	}
	if err := ensureCertificate(cert, key, "192.168.1.10"); err != nil || read() == first {
		t.Fatalf("kept a certificate for another address, error %v", err)
	}
	// A missing key is a mistake to report, not a reason to replace someone's certificate.
	second := read()
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := ensureCertificate(cert, key, "192.168.1.10"); err == nil || read() != second {
		t.Fatal("did not report the missing key")
	}
}
