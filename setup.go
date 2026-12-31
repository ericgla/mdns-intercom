package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// randomWord returns 80 random bits as four groups, without characters that look alike.
func randomWord() string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz123456789" // 32 characters, so every byte maps evenly.
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	var word strings.Builder
	for i, b := range raw {
		if i > 0 && i%4 == 0 {
			word.WriteByte('-')
		}
		word.WriteByte(alphabet[b%32])
	}
	return word.String()
}

// lanAddress finds the address this host uses on its default route. Nothing is sent.
func lanAddress() string {
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// applyEnvironment lets container settings override the file. Empty variables are ignored.
func applyEnvironment(cfg *config) error {
	for name, field := range map[string]*string{
		"INTERCOM_CHANNEL": &cfg.Channel, "INTERCOM_ACCESS_CODE": &cfg.AccessCode, "INTERCOM_LAN_IP": &cfg.LANIP,
	} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			*field = value
		}
	}
	port := func(name string) (int, error) {
		value := strings.TrimSpace(os.Getenv(name))
		if value == "" {
			return 0, nil
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 65535 {
			return 0, fmt.Errorf("%s must be a port number", name)
		}
		return n, nil
	}
	lan, err := port("INTERCOM_LAN_PORT")
	if err != nil {
		return err
	}
	if lan != 0 {
		cfg.LANPort = lan
	}
	web, err := port("INTERCOM_WEB_PORT")
	if err != nil {
		return err
	}
	if web != 0 {
		// This port is open to the network, so it always uses HTTPS.
		cfg.WebListen = net.JoinHostPort("0.0.0.0", strconv.Itoa(web))
		if cfg.TLSCert == "" && cfg.TLSKey == "" {
			cfg.TLSCert, cfg.TLSKey = "cert.pem", "key.pem"
		}
	}
	return nil
}

// loadConfig reads the configuration, creating it on first start. It fills in a missing
// channel or access code and saves it, but never replaces one that is set. Settings from the
// environment are used but not saved.
func loadConfig(path string) (config, error) {
	var cfg config
	data, err := os.ReadFile(path)
	created := errors.Is(err, fs.ErrNotExist)
	switch {
	case created:
		cfg = config{Name: "Web Intercom", LANPort: 8181, WebListen: "127.0.0.1:8443"}
	case err != nil:
		return cfg, err
	default:
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return cfg, err
		}
	}
	saved := cfg
	if err := applyEnvironment(&cfg); err != nil {
		return cfg, err
	}
	if cfg.LANIP == "" {
		cfg.LANIP = lanAddress()
	}
	var generated []string
	if strings.TrimSpace(cfg.Channel) == "" {
		cfg.Channel = randomWord()
		saved.Channel = cfg.Channel
		generated = append(generated, "channel")
	}
	if strings.TrimSpace(cfg.AccessCode) == "" {
		cfg.AccessCode = randomWord()
		saved.AccessCode = cfg.AccessCode
		generated = append(generated, "access_code")
	}
	if len(generated) == 0 {
		return cfg, nil
	}
	if err := saveConfig(path, saved); err != nil {
		return cfg, fmt.Errorf("saving the generated %s: %w", strings.Join(generated, " and "), err)
	}
	if created {
		log.Printf("Created %s.", path)
	}
	// The values are secrets, so the log only says where to find them.
	log.Printf("Generated a random %s in %s. Set the same channel on your other devices.", strings.Join(generated, " and "), path)
	return cfg, nil
}

func saveConfig(path string, cfg config) error {
	if cfg.Peers == nil {
		cfg.Peers = []peer{}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	return writePrivate(path, out.Bytes())
}

// writePrivate replaces a file in one step, so a failure cannot leave half of it.
func writePrivate(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*") // readable by the owner only
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
