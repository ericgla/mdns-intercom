package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/gorilla/websocket"
)

type browser struct {
	socket      *websocket.Conn
	ctx         context.Context
	mu          sync.Mutex
	writeMu     sync.Mutex
	peers       []peer
	missed      map[string]int // searches in a row that missed a listed device
	discovering atomic.Bool
	waiting     atomic.Bool // the browser asked for a list and has no answer yet
	device      string // device type, such as iPhone
	page        string // one loaded page, which reconnects with the same value
	hidden      bool   // page is in the background, guarded by the bridge mutex
}

type browserCommand struct {
	Action string `json:"action"`
	Code   string `json:"code"`
	Peer   string `json:"peer"`
	Name   string `json:"name"`
	Device string `json:"device"`
	Channel string `json:"channel"`
	Browser string `json:"browser"`
	Hidden bool `json:"hidden"`
	Page string `json:"page"`
	Push *webpush.Subscription `json:"push"`
	Test bool `json:"test"`
	ID     uint32 `json:"id"`
	Text   string `json:"text"`
	Voice  []byte `json:"voice"`
}

func (c *browser) send(message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// Recordings are large, and a cellular network can be slow.
	_ = c.socket.SetWriteDeadline(time.Now().Add(time.Second + time.Duration(len(data)/40000)*time.Second))
	if err = c.socket.WriteMessage(websocket.TextMessage, data); err != nil {
		c.socket.Close()
	}
	return err
}

func (c *browser) sendAudio(body []byte) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.socket.SetWriteDeadline(time.Now().Add(time.Second))
	if err := c.socket.WriteMessage(websocket.BinaryMessage, body); err != nil {
		c.socket.Close()
	}
}

func (c *browser) notice(text string) {
	_ = c.send(map[string]string{"type": "notice", "text": text})
}

func (c *browser) targets() []peer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peers
}

// refreshInterval is how often a connected browser's device list updates by itself.
const refreshInterval = 15 * time.Second

// refresh looks for devices in the background. A quiet refresh only reports changes.
func (b *bridge) refresh(c *browser, quiet bool) {
	if !quiet {
		c.waiting.Store(true) // answered by the current search if one is running
	}
	if !c.discovering.CompareAndSwap(false, true) {
		return
	}
	go func() {
		found := b.hub.discover(c.ctx, b)
		if c.ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		listed := slices.DeleteFunc(slices.Clone(c.peers), b.hub.ours)
		peers := mergePeers(listed, found, c.missed)
		b.markOtherChannel(peers)
		changed := !slices.Equal(peers, c.peers)
		c.peers = peers
		c.mu.Unlock()
		c.discovering.Store(false)
		if c.waiting.Swap(false) || changed {
			_ = c.send(map[string]any{"type": "peers", "peers": peers})
		}
		b.checkName(c)
	}()
}

// mergePeers keeps a device that one search missed, because devices sometimes answer
// late, and drops it when a second search in a row misses it.
func mergePeers(listed, found []peer, missed map[string]int) []peer {
	merged := slices.Clone(found)
	for _, old := range listed {
		if slices.ContainsFunc(found, func(p peer) bool { return strings.EqualFold(p.Name, old.Name) }) {
			delete(missed, old.Name)
			continue
		}
		renamed := slices.ContainsFunc(found, func(p peer) bool { return p.address() == old.address() })
		missed[old.Name]++
		if renamed || missed[old.Name] > 1 {
			delete(missed, old.Name)
			continue
		}
		merged = append(merged, old)
	}
	slices.SortFunc(merged, func(a, b peer) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return merged
}

var upgrade = websocket.Upgrader{HandshakeTimeout: 5*time.Second}

// appOrigin is where the phone app's page comes from. Only the app accepts it.
const appOrigin = "http://tauri.localhost"

func (h *hub) connectBrowser(w http.ResponseWriter, r *http.Request) {
	up := upgrade
	if h.app != nil {
		up.CheckOrigin = func(r *http.Request) bool { return r.Header.Get("Origin") == appOrigin }
	}
	s, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer s.Close()
	s.SetReadLimit(710000) // 15 seconds of base64 PCM plus JSON.
	_ = s.SetReadDeadline(time.Now().Add(5*time.Second))
	var cmd browserCommand
	if err := s.ReadJSON(&cmd); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c := &browser{socket: s, ctx: ctx, hidden: cmd.Hidden, page: shortText(cmd.Page, 64), peers: h.config.Peers, missed: make(map[string]int), device: cmd.Device}
	want := sha256.Sum256([]byte(h.config.AccessCode))
	got := sha256.Sum256([]byte(cmd.Code))
	if cmd.Action != "hello" || subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		_ = c.send(map[string]string{"type": "denied", "text": "Access code did not match."})
		return
	}

	b, fresh, err := h.join(shortText(cmd.Browser, 64), c.page)
	if err != nil {
		_ = c.send(map[string]any{"type": "denied", "text": err.Error(), "retry": true})
		return
	}
	channel, channelErr := "", error(nil)
	if cmd.Channel != "" {
		channel, channelErr = channelName(cmd.Channel)
	}
	b.setChannel(channel)
	wanted, nameErr := b.wantedName(c, cmd.Name)
	if nameErr != nil {
		wanted, _ = b.wantedName(c, "")
	}
	name, nameText := b.useName(wanted)
	if fresh {
		go b.serve()
	}
	b.attach(c, name)
	defer b.detach(c)
	if channelErr != nil {
		c.notice("Your saved channel can't be used, so this device is on the default channel. " + channelErr.Error())
	} else if nameErr != nil {
		c.notice("Your saved device name can't be used. " + nameErr.Error())
	} else if nameText != "" {
		c.notice(nameText)
	}

	_ = s.SetReadDeadline(time.Now().Add(35*time.Second))
	s.SetPongHandler(func(string) error {
		return s.SetReadDeadline(time.Now().Add(35*time.Second))
	})
	go func() {
		ticker := time.NewTicker(12*time.Second)
		defer ticker.Stop()
		search := time.NewTicker(refreshInterval)
		defer search.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-search.C:
				b.mu.Lock()
				idle := h.app != nil && c.hidden // saves the phone's battery
				b.mu.Unlock()
				if !idle {
					b.refresh(c, true)
				}
			case <-ticker.C:
				// Pages cannot see WebSocket pings, so this tells them the connection works.
				_ = c.send(map[string]string{"type": "alive"})
				if err := s.WriteControl(websocket.PingMessage, nil, time.Now().Add(25*time.Second)); err != nil {
					s.Close()
					return
				}
			}
		}
	}()
	b.refresh(c, false)
	h.refreshOthers(b)
	for {
		kind, payload, err := s.ReadMessage()
		if err != nil {
			return
		}
		if kind == websocket.BinaryMessage {
			if len(payload) == 4+audioBytes {
				b.commandCall(c, "audio", binary.BigEndian.Uint32(payload[:4]), payload[4:])
			}
			continue
		}
		cmd = browserCommand{}
		if err := json.Unmarshal(payload, &cmd); err != nil {
			c.notice("Invalid request.")
			continue
		}
		switch cmd.Action {
		case "refresh": 
			b.refresh(c, false)
		case "rename":
			b.rename(c, cmd.Name)
		case "channel":
			b.switchChannel(c, cmd.Channel)
		case "dial": 
			b.startCall(c, cmd.Peer)
		case "answer", "hangup": 
			b.commandCall(c, cmd.Action, cmd.ID, nil)
		case "alive":
			_ = c.send(map[string]string{"type": "alive"})
		case "hidden":
			b.mu.Lock()
			c.hidden = cmd.Hidden
			b.mu.Unlock()
		case "push":
			b.subscribe(c, cmd.Push, cmd.Test)
		case "received":
			b.confirm(cmd.ID)
		case "dismiss":
			b.dismiss(cmd.ID)
		case "announce": 
			b.publish(c, cmd.Peer, cmd.Text, cmd.Voice)
		}
	}
}

// wantedName resolves a browser's requested name. Empty means its device type,
// or the configured name if the type is unknown.
func (b *bridge) wantedName(c *browser, requested string) (string, error) {
	if strings.TrimSpace(requested) != "" {
		return roomName(requested)
	}
	if name, err := roomName(c.device); err == nil {
		return name, nil
	}
	return b.config.Name, nil
}

// useName applies a wanted name, numbered if another device has it. The text tells
// the user about a number.
func (b *bridge) useName(wanted string) (name, text string) {
	b.hub.mu.Lock()
	defer b.hub.mu.Unlock()
	return b.useNameLocked(wanted)
}

func (b *bridge) useNameLocked(wanted string) (name, text string) {
	name = uniqueName(wanted, b.hub.takenLocked(b))
	b.wanted = wanted
	if b.name != name {
		b.name = name
		b.readvertise()
	}
	if name != wanted {
		text = "Another device is called " + wanted + ", so this device is using " + name + "."
	}
	return name, text
}

// checkName moves a browser off a name that a new discovery found in use.
func (b *bridge) checkName(c *browser) {
	b.hub.mu.Lock()
	if uniqueName(b.name, b.hub.takenLocked(b)) == b.name {
		b.hub.mu.Unlock()
		return
	}
	name, text := b.useNameLocked(b.wanted)
	b.hub.mu.Unlock()
	_ = c.send(map[string]string{"type": "renamed", "name": name, "text": text})
	b.hub.refreshOthers(b)
}

func (b *bridge) rename(c *browser, requested string) {
	wanted, err := b.wantedName(c, requested)
	if err != nil {
		_ = c.send(map[string]string{"type": "name", "error": err.Error()})
		return
	}
	name, text := b.useName(wanted)
	saved := wanted
	if strings.TrimSpace(requested) == "" {
		saved = ""
	}
	_ = c.send(map[string]string{"type": "name", "name": name, "saved": saved, "text": text})
	b.remember(func(*record) {})
	b.hub.refreshOthers(b)
}

func (b *bridge) setChannel(channel string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if channel != b.channel {
		b.refused = nil // those were on another channel than the old one
	}
	b.channel = channel
	b.hub.mu.Lock()
	defer b.hub.mu.Unlock()
	b.savedChannel = channel
}

// switchChannel moves one browser to another channel. Empty means the default.
func (b *bridge) switchChannel(c *browser, requested string) {
	channel := ""
	if strings.TrimSpace(requested) != "" {
		var err error
		if channel, err = channelName(requested); err != nil {
			_ = c.send(map[string]string{"type": "channel", "error": err.Error()})
			return
		}
	}
	b.mu.Lock()
	if b.call != nil {
		b.mu.Unlock()
		_ = c.send(map[string]string{"type": "channel", "error": "Finish the call before switching channels."})
		return
	}
	b.mu.Unlock()
	b.setChannel(channel)
	_ = c.send(map[string]string{"type": "channel", "saved": channel})
	b.remember(func(*record) {})
	b.refresh(c, false) // also checks that the device name is still free
	b.hub.refreshOthers(b)
}

func (b *bridge) startCall(c *browser, name string) {
	for _, target := range c.targets() {
		if target.Name == name && !target.AnnounceOnly {
			if call := b.reserve(c, target.Name, "dialing", nil); call != nil {
				go b.dial(call, target)
			} else {
				c.notice("A call is already in progress.")
			}
			return
		}
	}
	c.notice("Could not find that device. Refresh the device list.")
}

func shortText(value string, length int) string {
	runes := []rune(strings.TrimSpace(value))
	return string(runes[:min(length, len(runes))])
}
