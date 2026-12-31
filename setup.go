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

// loadConfig reads the configuration, creating it on first start. It fills in a missing
// channel or access code and saves it, but never replaces one that is set.
func loadConfig(path string) (config, error) {
	var cfg config
	data, err := os.ReadFile(path)
	created := errors.Is(err, fs.ErrNotExist)
	switch {
	case created:
		cfg = config{Name: "Web Intercom", LANIP: lanAddress(), LANPort: 8181, WebListen: "127.0.0.1:8443"}
	case err != nil:
		return cfg, err
	default:
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			return cfg, err
		}
	}
	var generated []string
	if strings.TrimSpace(cfg.Channel) == "" {
		cfg.Channel = randomWord()
		generated = append(generated, "channel")
	}
	if strings.TrimSpace(cfg.AccessCode) == "" {
		cfg.AccessCode = randomWord()
		generated = append(generated, "access_code")
	}
	if len(generated) == 0 {
		return cfg, nil
	}
	if err := saveConfig(path, cfg); err != nil {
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
