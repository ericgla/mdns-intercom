package main

import (
	"os"
	"path/filepath"
	"regexp"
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
