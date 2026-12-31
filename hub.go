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

// maxBrowsers can be connected at once. Each has its own LAN port, counting up from lan_port.
const maxBrowsers = 10

// hub gives every connected browser its own bridge, so each is a separate device on the network.
type hub struct {
	config    config
	advertise func(name string, port int) (stop func(), err error)
	browse    func(context.Context) []peer

	joining sync.Mutex // held while a browser joins, so two cannot claim the same place

	// mu may be locked while holding a bridge's mutex, never the other way around.
	mu      sync.Mutex
	bridges map[*bridge]bool
	rooms   []peer // other devices found by the last discovery
	ports   [maxBrowsers]portUse
	nonces  map[string]time.Time // announcements already received, by port
}

// portUse remembers who had a port. Devices keep a browser's address for a while, so
// a returning browser gets its old port and a new one avoids recently used ports.
type portUse struct {
	id       string
	released time.Time
}

func newHub(cfg config) *hub {
	h := &hub{config: cfg, bridges: make(map[*bridge]bool), nonces: make(map[string]time.Time)}
	h.advertise = h.advertiseMDNS
	h.browse = h.browseMDNS
	return h
}

func (h *hub) advertiseMDNS(name string, port int) (func(), error) {
	// Leaving withdraws the host name too, so browsers cannot share one.
	hash := sha256.Sum256([]byte(h.config.Name + "@" + h.config.LANIP))
	server, err := zeroconf.RegisterProxy(name, service, domain, port,
		fmt.Sprintf("mdns-intercom-%x-%d", hash[:6], port), []string{h.config.LANIP},
		[]string{"name=" + name, browserRecord}, nil)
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
			others = append(others, peer{Name: b.name, IP: h.config.LANIP, Port: b.port, Browser: true})
		}
	}
	return others
}

func (h *hub) takenLocked(b *bridge) []peer {
	rooms := slices.DeleteFunc(slices.Clone(h.rooms), h.ownLocked)
	return append(rooms, h.othersLocked(b)...)
}

// discover finds the devices a browser can reach, including the other browsers.
func (h *hub) discover(ctx context.Context, b *bridge) []peer {
	found := h.browse(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	found = slices.DeleteFunc(found, h.ownLocked)
	if ctx.Err() == nil {
		h.rooms = slices.Clone(found)
	}
	peers := append([]peer{}, found...)
	for _, other := range h.othersLocked(b) {
		peers = slices.DeleteFunc(peers, func(p peer) bool { return strings.EqualFold(p.Name, other.Name) })
		peers = append(peers, other)
	}
	return peers
}

// left reports whether an address was a browser's and nobody has it now.
func (h *hub) left(p peer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := p.Port - h.config.LANPort
	return p.IP == h.config.LANIP && i >= 0 && i < maxBrowsers && !h.ports[i].released.IsZero() && !h.ownLocked(p)
}

// refreshOthers updates the lists of the other browsers after one joined, left or was renamed.
func (h *hub) refreshOthers(except *bridge) {
	for _, b := range h.all() {
		if b != except {
			b.refresh(b.owner, true)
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

// join makes a browser a device on the network until leave is called.
func (h *hub) join(c *browser) (*bridge, error) {
	h.joining.Lock()
	defer h.joining.Unlock()
	if err := h.replace(c.id); err != nil {
		return nil, err
	}
	listener, port, err := h.listen(c.id)
	if err != nil {
		return nil, err
	}
	b := &bridge{
		hub: h, config: h.config, owner: c, client: c, port: port, listener: listener, done: make(chan struct{}),
		renamed: make(chan struct{}, 1), handshakes: make(chan struct{}, 4),
	}
	h.mu.Lock()
	h.bridges[b] = true
	h.ports[port-h.config.LANPort] = portUse{id: c.id}
	h.mu.Unlock()
	return b, nil
}

// replace closes an earlier connection from the same browser, such as another tab or
// one that lost its network, unless it is on a call.
func (h *hub) replace(id string) error {
	if id == "" {
		return nil
	}
	h.mu.Lock()
	var previous *bridge
	for b := range h.bridges {
		if b.owner.id == id {
			previous = b
		}
	}
	h.mu.Unlock()
	if previous == nil {
		return nil
	}
	previous.mu.Lock()
	busy := previous.call != nil
	previous.mu.Unlock()
	if busy {
		return errors.New("This browser is on a call in another tab. Try again when it ends.")
	}
	_ = previous.owner.send(map[string]string{"type": "denied", "text": "The intercom moved to another tab in this browser."})
	previous.owner.socket.Close()
	select {
	case <-previous.done:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("The earlier connection is still closing. Try again.")
	}
}

// serve answers devices on the browser's port and advertises it until the browser leaves.
func (b *bridge) serve(ctx context.Context) {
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
	log.Printf("%s disconnected.", b.currentName())
	close(b.done)
	b.hub.refreshOthers(b)
}

func (b *bridge) readvertise() {
	select {
	case b.renamed <- struct{}{}:
	default:
	}
}
