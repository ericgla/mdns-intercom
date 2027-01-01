package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/zeroconf/v2"
)

// maxBrowsers can be on the network at once, connected or waiting for notifications. Each has its own LAN port, counting up from lan_port.
const maxBrowsers = 10

// hub gives every browser its own bridge, so each is a separate device on the network.
type hub struct {
	config    config
	advertise func(name string, port int) (stop func(), err error)
	browse    func(context.Context) []peer
	app       func(message map[string]any) // tells the phone app, which stays reachable while its page is closed
	ifaces    []net.Interface              // empty to use all of them

	joining sync.Mutex // held while a browser joins, so two cannot claim the same place

	// mu may be locked while holding a bridge's mutex, never the other way around.
	mu      sync.Mutex
	bridges map[*bridge]bool
	rooms   []peer // other devices found by the last discovery
	ports   [maxBrowsers]portUse
	nonces  map[string]time.Time // announcements already received, by port
	records map[string]*record   // by browser ID

	saving                    sync.Mutex
	pushPath                  string
	vapidPrivate, vapidPublic string
	pushClient                *http.Client
	pushAllowed               func(endpoint string) bool
	pushEvery                 time.Duration // between notifications of a call that is ringing
}

// portUse remembers who had a port. Devices keep a browser's address for a while, so
// a returning browser gets its old port and a new one avoids recently used ports.
type portUse struct {
	id       string
	released time.Time
}

func newHub(cfg config) *hub {
	h := &hub{config: cfg, bridges: make(map[*bridge]bool), nonces: make(map[string]time.Time), records: make(map[string]*record)}
	h.pushClient, h.pushAllowed, h.pushEvery = pushClient, allowedPush, 10*time.Second
	h.advertise = h.advertiseMDNS
	h.browse = h.browseMDNS
	return h
}

func (h *hub) advertiseMDNS(name string, port int) (func(), error) {
	// Leaving withdraws the host name too, so browsers cannot share one.
	hash := sha256.Sum256([]byte(h.config.Name + "@" + h.config.LANIP))
	server, err := zeroconf.RegisterProxy(name, service, domain, port,
		fmt.Sprintf("mdns-intercom-%x-%d", hash[:6], port), []string{h.config.LANIP},
		[]string{"name=" + name, browserRecord}, h.ifaces)
	if err != nil {
		return nil, err
	}
	return server.Shutdown, nil
}

// ownLocked reports whether an address belongs to a connected browser.
func (h *hub) ownLocked(p peer) bool {
	if p.IP != h.config.LANIP {
		return false
	}
	for b := range h.bridges {
		if b.port == p.Port {
			return true
		}
	}
	return false
}

// othersLocked lists the connected browsers except one.
func (h *hub) othersLocked(except *bridge) []peer {
	var others []peer
	for b := range h.bridges {
		if b != except && b.name != "" { // still joining
			others = append(others, b.peerLocked())
		}
	}
	return others
}

// peerLocked is how other browsers see this one.
func (b *bridge) peerLocked() peer {
	return peer{Name: b.name, IP: b.config.LANIP, Port: b.port, Browser: true, Away: !b.present}
}

func (h *hub) takenLocked(b *bridge) []peer {
	rooms := slices.DeleteFunc(slices.Clone(h.rooms), h.ownLocked)
	return append(rooms, h.othersLocked(b)...)
}

// channelLocked is a browser's channel, or the default.
func (h *hub) channelLocked(b *bridge) string {
	return cmp.Or(b.savedChannel, h.config.Channel)
}

// discover finds the devices a browser can reach, including the other browsers on its
// channel. Other devices do not advertise a channel, so all of them are included.
// Without a browser, as after a restart, it finds the browsers on every channel.
func (h *hub) discover(ctx context.Context, b *bridge) []peer {
	found := h.browse(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	found = slices.DeleteFunc(found, h.ownLocked)
	if ctx.Err() == nil {
		h.rooms = slices.Clone(found)
	}
	peers := append([]peer{}, found...)
	for other := range h.bridges {
		if other == b || other.name == "" || (b != nil && h.channelLocked(other) != h.channelLocked(b)) {
			continue
		}
		other := other.peerLocked()
		peers = slices.DeleteFunc(peers, func(p peer) bool { return strings.EqualFold(p.Name, other.Name) })
		peers = append(peers, other)
	}
	return peers
}

// ours reports whether an address is or was a browser's. Discovery always knows which of
// those a browser can reach, so one that it leaves out is gone or on another channel.
func (h *hub) ours(p peer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := p.Port - h.config.LANPort
	return p.IP == h.config.LANIP && i >= 0 && i < maxBrowsers && (!h.ports[i].released.IsZero() || h.ownLocked(p))
}

// refreshOthers updates the lists of the other browsers after one joined, left or was renamed.
func (h *hub) refreshOthers(except *bridge) {
	for _, b := range h.all() {
		if b == except {
			continue
		}
		b.mu.Lock()
		c := b.client
		b.mu.Unlock()
		if c != nil {
			b.refresh(c, true)
		}
	}
}

func (h *hub) all() []*bridge {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Collect(maps.Keys(h.bridges))
}

var errFull = errors.New("Too many browsers are connected. Disconnect one and try again.")

func (h *hub) listen(id string) (net.Listener, int, error) {
	h.mu.Lock()
	uses := h.ports
	var free []int
	for i := range uses {
		if !h.ownLocked(peer{IP: h.config.LANIP, Port: h.config.LANPort + i}) {
			free = append(free, i)
		}
	}
	h.mu.Unlock()
	slices.SortStableFunc(free, func(a, b int) int {
		if mine := id != "" && uses[a].id == id; mine || (id != "" && uses[b].id == id) {
			if mine {
				return -1
			}
			return 1
		}
		return cmp.Compare(uses[a].released.UnixNano(), uses[b].released.UnixNano())
	})
	for _, i := range free {
		port := h.config.LANPort + i
		listener, err := net.Listen("tcp4", net.JoinHostPort(h.config.LANIP, strconv.Itoa(port)))
		if err == nil {
			return listener, port, nil
		}
		log.Printf("skipping LAN port %d: %v", port, err)
	}
	return nil, 0, errFull
}

func (h *hub) findLocked(id string) *bridge {
	if id != "" {
		for b := range h.bridges {
			if b.id == id {
				return b
			}
		}
	}
	return nil
}

// join finds the browser's bridge if it is still on the network, or opens one. A new one
// is not advertised until serve is called.
func (h *hub) join(id, page string) (b *bridge, fresh bool, err error) {
	h.joining.Lock()
	defer h.joining.Unlock()
	h.mu.Lock()
	b = h.findLocked(id)
	h.mu.Unlock()
	if b != nil {
		kept, err := b.replaceClient(page)
		if kept || err != nil {
			return b, false, err
		}
		select {
		case <-b.done:
		case <-time.After(5 * time.Second):
			return nil, false, errors.New("The earlier connection is still closing. Try again.")
		}
	}
	if b, err = h.open(id); errors.Is(err, errFull) && h.dropOldest() {
		b, err = h.open(id)
	}
	return b, true, err
}

// open is called with joining held.
func (h *hub) open(id string) (*bridge, error) {
	listener, port, err := h.listen(id)
	if err != nil {
		return nil, err
	}
	b := &bridge{
		hub: h, config: h.config, id: id, port: port, listener: listener, done: make(chan struct{}),
		renamed: make(chan struct{}, 1), handshakes: make(chan struct{}, 4), pushes: make(chan pushMessage, 16),
	}
	b.ctx, b.leave = context.WithCancel(context.Background())
	h.mu.Lock()
	h.bridges[b] = true
	h.ports[port-h.config.LANPort] = portUse{id: id}
	h.mu.Unlock()
	return b, nil
}

// dropOldest makes room by taking the browser that has been away longest off the network.
// It returns when it next connects.
func (h *hub) dropOldest() bool {
	h.mu.Lock()
	var oldest *bridge
	for b := range h.bridges {
		if r := h.records[b.id]; !b.present && r != nil && (oldest == nil || r.Seen.Before(h.records[oldest.id].Seen)) {
			oldest = b
		}
	}
	h.mu.Unlock()
	if oldest == nil {
		return false
	}
	oldest.mu.Lock()
	oldest.finishLocked(oldest.call, "")
	oldest.leave()
	oldest.mu.Unlock()
	<-oldest.done
	return true
}

// replaceClient closes an earlier connection from the same browser, such as another tab or
// one that lost its network, unless it is on a call. A call that is still ringing moves to
// the new connection. If the same page returns, its old connection is dead and so is the call. It reports whether the bridge stays on the network.
func (b *bridge) replaceClient(page string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ctx.Err() != nil {
		return false, nil
	}
	if b.client != nil {
		if page != "" && page == b.client.page && b.call != nil && b.call.phase != "incoming" {
			b.finishLocked(b.call, "Connection lost")
		}
		if b.call != nil && b.call.phase != "incoming" {
			return true, errors.New("This browser is on a call in another tab. Try again when it ends.")
		}
		_ = b.client.send(map[string]string{"type": "denied", "text": "The intercom moved to another tab in this browser."})
		b.client.socket.Close()
		b.client = nil
	}
	return true, nil
}

// attach connects a browser to its bridge and passes on a call that is ringing.
func (b *bridge) attach(c *browser, name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	files := pageFiles()
	if b.hub.app != nil {
		files = nil // the app brings its own page
	}
	_ = c.send(map[string]any{"type": "ready", "name": name, "push_key": b.hub.vapidPublic, "push": b.reachableAway(), "files": files})
	b.client = c
	b.setPresent(true)
	b.remember(func(*record) {})
	b.sendMissedLocked()
	if b.call != nil {
		b.statusLocked(b.call.phase, b.call.peer, "")
	}
	b.deliverLocked(slices.Clone(b.waiting)...)
}

// detach handles a browser that disconnected. With notifications on, it stays on the
// network and a ringing call keeps ringing.
func (b *bridge) detach(c *browser) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client != c {
		return // it reconnected already
	}
	stays := b.reachableAway()
	if b.call != nil && (!stays || b.call.phase != "incoming") {
		b.finishLocked(b.call, "Browser disconnected")
	}
	b.client = nil
	b.remember(func(*record) {}) // it was here until now
	b.setPresent(false)
	if !stays {
		b.leave()
		return
	}
	if b.call != nil && !b.call.pushed {
		b.ringAwayLocked(b.call)
	}
	// The page may have closed before it received these.
	for i := range b.waiting {
		if m := &b.waiting[i]; !m.notified {
			m.notified = true
			b.notifyBroadcast(*m)
		}
	}
	go b.hub.refreshOthers(b)
}

func (b *bridge) setPresent(present bool) {
	b.hub.mu.Lock()
	defer b.hub.mu.Unlock()
	b.present = present
}

// serve answers devices on the browser's port and advertises it until the browser leaves the network.
func (b *bridge) serve() {
	ctx := b.ctx
	go b.sendPushes(ctx)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /intercom", b.incomingCall)
	mux.HandleFunc("POST /announce", b.incomingAnnouncement)
	lan := &http.Server{Handler: mux, ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second}
	go func() { _ = lan.Serve(b.listener) }()
	var stop func()
	var advertised string
	for ctx.Err() == nil {
		if name := b.currentName(); name != advertised || stop == nil {
			if stop != nil {
				stop()
			}
			var err error
			if stop, err = b.hub.advertise(name, b.port); err != nil {
				stop = nil
				log.Printf("advertising %s over mDNS: %v", name, err)
				time.AfterFunc(5*time.Second, b.readvertise)
			} else {
				advertised = name
				log.Printf("%s is online on port %d.", name, b.port)
			}
		}
		select {
		case <-ctx.Done():
		case <-b.renamed:
		}
	}
	if stop != nil {
		stop()
	}
	lan.Close()
	b.listener.Close()
	b.hub.mu.Lock()
	delete(b.hub.bridges, b)
	b.hub.ports[b.port-b.config.LANPort].released = time.Now()
	b.hub.mu.Unlock()
	log.Printf("%s went offline.", b.currentName())
	close(b.done)
	b.hub.refreshOthers(b)
}

func (b *bridge) readvertise() {
	select {
	case b.renamed <- struct{}{}:
	default:
	}
}
