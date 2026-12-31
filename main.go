package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/libp2p/zeroconf/v2"
)

// The service name is part of the call protocol. Devices find each other by it.
const service = "_techo5._tcp"
const domain = "local."

//go:embed web/*
var assets embed.FS

type peer struct {
	Name         string `json:"name"`
	IP           string `json:"ip"`
	Port         int    `json:"port"`
	AnnounceOnly bool   `json:"announce_only,omitempty"`
}

func (p peer) address() string {
	return net.JoinHostPort(p.IP, strconv.Itoa(p.Port))
}

type config struct {
	Name       string `json:"name"`
	Channel  string `json:"channel"`
	AccessCode string `json:"access_code"`
	LANIP      string `json:"lan_ip"`
	LANPort    int    `json:"lan_port"`
	WebListen  string `json:"web_listen"`
	TLSCert    string `json:"tls_cert"`
	TLSKey     string `json:"tls_key"`
	Peers      []peer `json:"peers"`
}

type bridge struct {
	config config
	mu sync.Mutex
	name string // room name in use, guarded by mu
	renamed chan struct{}
	rooms []peer // other rooms found by the last discovery, guarded by mu
	client *browser
	call *call
	nonces map[string]time.Time
	publishing bool
	handshakes chan struct{}
}

func validName(name string) bool {
	return name != "" && len([]rune(name)) <= 40 &&
		len(name) <= 63 && !strings.ContainsAny(name, "\r\n\x00")
}

// roomName checks a name the bridge can advertise. Periods and backslashes have
// special meaning in mDNS instance names.
func roomName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !validName(name) || strings.ContainsAny(name, `.\`) || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", errors.New("Use up to 40 characters (63 bytes) without periods or backslashes.")
	}
	return name, nil
}

// uniqueName adds a number to a name that another room already uses.
func uniqueName(name string, rooms []peer) string {
	taken := func(candidate string) bool {
		return slices.ContainsFunc(rooms, func(p peer) bool { return strings.EqualFold(p.Name, candidate) })
	}
	candidate := name
	for n := 2; taken(candidate); n++ {
		suffix := " " + strconv.Itoa(n)
		base := []rune(name)
		for !validName(string(base) + suffix) {
			base = base[:len(base)-1]
		}
		candidate = strings.TrimSpace(string(base)) + suffix
	}
	return candidate
}

// channelName checks a channel chosen in a browser.
func channelName(channel string) (string, error) {
	channel = strings.TrimSpace(channel)
	if channel == "" || len([]rune(channel)) > 64 || strings.ContainsFunc(channel, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", errors.New("Use up to 64 characters for a channel.")
	}
	return channel, nil
}

// currentChannel is the connected browser's channel, or the default from the configuration.
func (b *bridge) currentChannel() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client != nil && b.client.channel != "" {
		return b.client.channel
	}
	return b.config.Channel
}

func (b *bridge) currentName() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.name
}

// setNameLocked is called with the bridge mutex held. run re-advertises the room.
func (b *bridge) setNameLocked(name string) {
	if b.name == name {
		return
	}
	b.name = name
	select {
	case b.renamed <- struct{}{}:
	default:
	}
}

func (b *bridge) advertise(name string) (*zeroconf.Server, error) {
	hostHash := sha256.Sum256([]byte(b.config.Name + "@" + b.config.LANIP))
	return zeroconf.RegisterProxy(name, service, domain, b.config.LANPort,
		fmt.Sprintf("mdns-intercom-%x", hostHash[:6]), []string{b.config.LANIP},
		[]string{"name=" + name}, nil)
}

func readConfig(path string) (config, error) {
	cfg, err := loadConfig(path)
	if err != nil {
		return cfg, err
	}
	name, err := roomName(cfg.Name)
	if err != nil {
		return cfg, fmt.Errorf("invalid device name: %w", err)
	}
	cfg.Name = name
	if cfg.Channel == "" || len(cfg.AccessCode) < 16 ||
		cfg.AccessCode == "replace with a long random code" || cfg.AccessCode == cfg.Channel {
		return cfg, errors.New("set a channel and a separate random browser access code of at least 16 characters")
	}
	ip := net.ParseIP(cfg.LANIP)
	if ip.To4() == nil || !ip.IsGlobalUnicast() {
		return cfg, errors.New("lan_ip must be the bridge host's LAN IPv4 address")
	}
	if cfg.LANPort == 0 {
		cfg.LANPort = 8181
	}
	if cfg.LANPort < 1 || cfg.LANPort > 65535 {
		return cfg, errors.New("invalid LAN port")
	}
	if cfg.WebListen == "" {
		cfg.WebListen = "0.0.0.0:8443"
	}
	if cfg.TLSCert == "" || cfg.TLSKey == "" {
		host, _, err := net.SplitHostPort(cfg.WebListen)
		if cfg.TLSCert != "" || cfg.TLSKey != "" || err != nil ||
			(host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return cfg, errors.New("configure both TLS files or use a loopback listener behind an HTTPS proxy")
		}
	}
	for i := range cfg.Peers {
		p := &cfg.Peers[i]
		p.Name = strings.TrimSpace(p.Name)
		if p.Port == 0 {
			p.Port = 8181
		}
		if !validName(p.Name) || strings.EqualFold(p.Name, cfg.Name) ||
			!net.ParseIP(p.IP).IsGlobalUnicast() || p.Port < 1 || p.Port > 65535 {
			return cfg, fmt.Errorf("invalid static peer at index %d", i)
		}
	}
	return cfg, nil
}

func run(cfg config) error {
	b := &bridge{config: cfg, name: cfg.Name, renamed: make(chan struct{}, 1), nonces: make(map[string]time.Time), handshakes: make(chan struct{}, 4)}
	lanMux := http.NewServeMux()
	lanMux.HandleFunc("GET /intercom", b.incomingCall)
	lanMux.HandleFunc("POST /announce", b.incomingAnnouncement)
	lan := &http.Server{Handler: lanMux, ReadTimeout: 8*time.Second, WriteTimeout: 8*time.Second}
	listener, err := net.Listen("tcp4", net.JoinHostPort(cfg.LANIP, strconv.Itoa(cfg.LANPort)))
	if err != nil {
		return err
	}
	defer listener.Close()
	errs := make(chan error, 2)
	go func() { errs <- lan.Serve(listener) }()
	// Look for other rooms first, so this one does not start with a name in use.
	rooms := b.discover(context.Background())
	b.mu.Lock()
	b.name = uniqueName(cfg.Name, rooms)
	advertised := b.name
	b.mu.Unlock()
	mdns, err := b.advertise(advertised)
	if err != nil {
		return fmt.Errorf("advertising this device over mDNS: %w", err)
	}
	defer func() {
		if mdns != nil {
			mdns.Shutdown()
		}
	}()

	// Go does not know this type, and minimal containers have no MIME database.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	webMux := http.NewServeMux()
	webMux.HandleFunc("GET /socket", b.connectBrowser)
	static, err := fs.Sub(assets, "web")
	if err != nil {
		return err
	}
	webMux.Handle("GET /", http.FileServer(http.FS(static)))
	web := &http.Server{
		Addr: cfg.WebListen, ReadHeaderTimeout: 5*time.Second, IdleTimeout: 60*time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Permissions-Policy", "microphone=(self)")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
			webMux.ServeHTTP(w, r)
		}),
	}
	go func() {
		if cfg.TLSCert != "" {
			errs <- web.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
		} else {
			errs <- web.ListenAndServe()
		}
	}()
	log.Printf("%s advertised on %s. Browser listener on %s.", advertised, listener.Addr(), cfg.WebListen)
	for {
		select {
		case err := <-errs:
			return err
		case <-b.renamed:
			name := b.currentName()
			if name == advertised && mdns != nil {
				continue
			}
			if mdns != nil {
				mdns.Shutdown()
			}
			mdns, err = b.advertise(name)
			if err != nil {
				mdns = nil
				log.Printf("advertising %s over mDNS: %v", name, err)
				time.AfterFunc(5*time.Second, func() {
					select {
					case b.renamed <- struct{}{}:
					default:
					}
				})
				continue
			}
			advertised = name
			log.Printf("Now advertised as %s.", name)
		}
	}
}

func main() {
	path := flag.String("config", "config.json", "path to the bridge configuration")
	flag.Parse()
	cfg, err := readConfig(*path)
	if err == nil {
		err = run(cfg)
	}
	if err != nil {
		log.Fatal(err)
	}
}
