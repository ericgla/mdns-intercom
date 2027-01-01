package main

import (
	"context"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

// phoneApp runs the intercom inside the Android app, where the app's own page is the only
// browser. It works without a server: the phone is a device on the network by itself.
type phoneApp struct {
	dir      string
	config   config
	listener net.Listener
	events   chan []byte // for the app's background service, as JSON

	mu  sync.Mutex
	hub *hub // nil without a network
}

// startApp keeps its files in a folder that only the app can read.
func startApp(dir string) (*phoneApp, error) {
	cfg, err := loadConfig(filepath.Join(dir, "config.json"))
	if err != nil {
		return nil, err
	}
	cfg.Name, cfg.TLSCert, cfg.TLSKey = "Android phone", "", ""
	if cfg.LANPort == 0 {
		cfg.LANPort = 8181
	}
	// Other apps on the phone can reach this port too, but they do not know the access code.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	a := &phoneApp{dir: dir, config: cfg, listener: listener, events: make(chan []byte, 64)}
	web := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(a.connect)}
	go func() { _ = web.Serve(listener) }()
	return a, nil
}

func (a *phoneApp) connect(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	h := a.hub
	a.mu.Unlock()
	if r.URL.Path != "/socket" || h == nil {
		http.Error(w, "No network", http.StatusServiceUnavailable)
		return
	}
	h.connectBrowser(w, r)
}

func (a *phoneApp) socketURL() string { return "ws://" + a.listener.Addr().String() + "/socket" }

// setNetwork moves the intercom to another network, or off the network without an address.
// Android does not let Go list the network interfaces, so the app names the one to use.
func (a *phoneApp) setNetwork(ip string, iface *net.Interface) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hub != nil {
		a.hub.close()
		a.hub = nil
	}
	if ip == "" {
		return nil
	}
	cfg := a.config
	cfg.LANIP = ip
	h := newHub(cfg)
	h.app = a.event
	if iface != nil {
		h.ifaces = []net.Interface{*iface}
	}
	if err := h.loadPush(filepath.Join(a.dir, "app.json")); err != nil {
		return err
	}
	a.hub = h
	go h.restore(context.Background())
	return nil
}

// event passes something on to the background service. Callers hold locks, so it never waits.
func (a *phoneApp) event(message map[string]any) {
	body, err := json.Marshal(message)
	if err != nil {
		return
	}
	select {
	case a.events <- body:
	default:
		log.Print("The app is not reading its events.")
	}
}

// decline turns down a ringing call from its notification.
func (a *phoneApp) decline() {
	a.mu.Lock()
	h := a.hub
	a.mu.Unlock()
	if h == nil {
		return
	}
	for _, b := range h.all() {
		b.mu.Lock()
		if c := b.call; c != nil && c.phase == "incoming" {
			c.handled = true
			_ = writeMessage(c.conn, 'D', nil)
			b.finishLocked(c, "")
		}
		b.mu.Unlock()
	}
}

// close takes every browser off the network and saves.
func (h *hub) close() {
	h.joining.Lock() // held for good, so nobody joins again
	for _, b := range h.all() {
		b.mu.Lock()
		b.finishLocked(b.call, "")
		b.leave()
		if b.client != nil {
			b.client.socket.Close()
		}
		b.mu.Unlock()
		<-b.done
	}
	if err := h.savePush(); err != nil {
		log.Printf("saving: %v", err)
	}
	h.saving.Lock()
	h.pushPath = "" // a later save would overwrite the next hub's
	h.saving.Unlock()
}
