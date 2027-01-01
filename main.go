package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// The service name is part of the call protocol. Devices find each other by it.
const service = "_techo5._tcp"
const domain = "local."

// browserRecord marks a browser in its mDNS record. Other devices ignore it.
const browserRecord = "app=mdns-intercom"

//go:embed web/*
var assets embed.FS

// pageFiles names the files of the current page, so that a page from an older version can
// tell that it is out of date. The names change with their contents.
var pageFiles = sync.OnceValue(func() []string {
	page, _ := assets.ReadFile("web/index.html")
	return regexp.MustCompile(`/assets/index-[^"]+\.(?:js|css)`).FindAllString(string(page), -1)
})

type peer struct {
	Name         string `json:"name"`
	IP           string `json:"ip"`
	Port         int    `json:"port"`
	AnnounceOnly bool   `json:"announce_only,omitempty"`
	Browser      bool   `json:"browser,omitempty"` // uses this app
	Away         bool   `json:"away,omitempty"`    // a browser that gets calls as notifications
	OtherChannel bool   `json:"other_channel,omitempty"` // refused a broadcast in the last hour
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

// bridge is one connected browser's presence on the network.
type bridge struct {
	hub        *hub
	config     config
	id         string // stays the same when the browser reconnects
	port       int
	listener   net.Listener
	ctx        context.Context
	leave      context.CancelFunc
	done       chan struct{} // closed when the browser has left the network
	renamed    chan struct{}
	handshakes chan struct{}
	pushes     chan pushMessage

	// Guarded by the hub mutex.
	name         string // device name in use
	wanted       string // name before any number
	savedChannel string // same as channel
	present      bool   // whether client is set

	mu         sync.Mutex
	client     *browser // nil while the browser is away
	channel    string   // empty for the default
	call       *call
	callID     uint32
	waiting    []broadcast // not yet confirmed by the page, oldest first
	publishing bool
	refused    map[string]time.Time // devices on another channel, by name, and when they last said so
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

// currentChannel is the browser's channel, or the default from the configuration.
func (b *bridge) currentChannel() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.channel != "" {
		return b.channel
	}
	return b.config.Channel
}

func (b *bridge) currentName() string {
	b.hub.mu.Lock()
	defer b.hub.mu.Unlock()
	return b.name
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
	if cfg.LANPort < 1 || cfg.LANPort > 65535-maxBrowsers+1 {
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

func run(cfg config, pushPath string) error {
	// Browsers get their ports as they connect, so check the address now.
	probe, err := net.Listen("tcp4", net.JoinHostPort(cfg.LANIP, "0"))
	if err != nil {
		return fmt.Errorf("lan_ip: %w", err)
	}
	probe.Close()
	if cfg.TLSCert != "" {
		if err := ensureCertificate(cfg.TLSCert, cfg.TLSKey, cfg.LANIP); err != nil {
			return fmt.Errorf("certificate: %w", err)
		}
	}
	h := newHub(cfg)
	if err := h.loadPush(pushPath); err != nil {
		return fmt.Errorf("notifications: %w", err)
	}
	go h.restore(context.Background())
	go h.cleanUpDaily()
	errs := make(chan error, 1)

	// Go does not know this type, and minimal containers have no MIME database.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	webMux := http.NewServeMux()
	webMux.HandleFunc("GET /socket", h.connectBrowser)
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
			w.Header().Set("Permissions-Policy", "microphone=(self), camera=(self)")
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
	log.Printf("Browser listener on %s. Connected browsers use ports %d to %d on %s.",
		cfg.WebListen, cfg.LANPort, cfg.LANPort+maxBrowsers-1, cfg.LANIP)
	return <-errs
}

func main() {
	path := flag.String("config", "config.json", "path to the bridge configuration")
	flag.Parse()
	cfg, err := readConfig(*path)
	if err == nil {
		err = run(cfg, filepath.Join(filepath.Dir(*path), "push.json"))
	}
	if err != nil {
		log.Fatal(err)
	}
}
