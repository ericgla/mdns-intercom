package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

const (
	maxMissed = 20
	// keepUnused is how long a browser that never comes back stays reachable.
	keepUnused = 30 * 24 * time.Hour
)

type missedCall struct {
	ID   uint32    `json:"id"`
	From string    `json:"from"`
	Time time.Time `json:"time"`
}

// record is what the server remembers about a browser between connections.
type record struct {
	ID      string                `json:"id"`
	Name    string                `json:"name"`
	Channel string                `json:"channel,omitempty"` // empty for the default
	Port    int                   `json:"port"`
	Push    *webpush.Subscription `json:"push,omitempty"` // set while notifications are on
	Missed  []missedCall          `json:"missed,omitempty"`
	Seen    time.Time             `json:"seen"` // last time it was connected
}

// pushState is saved next to the configuration. It holds a private key.
type pushState struct {
	PublicKey  string    `json:"public_key"`
	PrivateKey string    `json:"private_key"`
	Browsers   []*record `json:"browsers"`
}

// loadPush reads the saved browsers. Without a path nothing is saved.
func (h *hub) loadPush(path string) error {
	h.pushPath = path
	var state pushState
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	for _, r := range state.Browsers {
		if r != nil && r.ID != "" && (h.app != nil || time.Since(r.Seen) < keepUnused) {
			h.records[r.ID] = r
			if i := r.Port - h.config.LANPort; i >= 0 && i < maxBrowsers {
				h.ports[i] = portUse{id: r.ID, released: r.Seen}
			}
		}
	}
	if state.PrivateKey != "" && state.PublicKey != "" {
		h.vapidPrivate, h.vapidPublic = state.PrivateKey, state.PublicKey
		return nil
	}
	if h.vapidPrivate, h.vapidPublic, err = webpush.GenerateVAPIDKeys(); err != nil {
		return err
	}
	return h.savePush()
}

func (h *hub) savePush() error {
	h.saving.Lock()
	defer h.saving.Unlock()
	if h.pushPath == "" {
		return nil
	}
	h.mu.Lock()
	state := pushState{PublicKey: h.vapidPublic, PrivateKey: h.vapidPrivate, Browsers: []*record{}}
	for _, r := range h.records {
		state.Browsers = append(state.Browsers, r)
	}
	slices.SortFunc(state.Browsers, func(a, b *record) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(state, "", "  ")
	h.mu.Unlock()
	if err != nil {
		return err
	}
	return writePrivate(h.pushPath, append(data, '\n'))
}

// remember changes a browser's record and saves it. Records with nothing to keep are dropped.
func (b *bridge) remember(change func(r *record)) {
	if b.id == "" {
		return
	}
	h := b.hub
	h.mu.Lock()
	r := h.records[b.id]
	if r == nil {
		r = &record{ID: b.id}
		h.records[b.id] = r
	}
	r.Name, r.Channel, r.Port = b.wanted, b.savedChannel, b.port
	if b.present || r.Seen.IsZero() {
		r.Seen = time.Now()
	}
	change(r)
	if r.Push == nil && len(r.Missed) == 0 && h.app == nil {
		delete(h.records, b.id)
	}
	h.mu.Unlock()
	h.save()
}

// save writes in the background, because callers may hold a bridge's mutex.
func (h *hub) save() {
	go func() {
		if err := h.savePush(); err != nil {
			log.Printf("saving notifications: %v", err)
		}
	}()
}

func (b *bridge) subscription() *webpush.Subscription {
	b.hub.mu.Lock()
	defer b.hub.mu.Unlock()
	if r := b.hub.records[b.id]; r != nil && b.id != "" {
		return r.Push
	}
	return nil
}

// reachableAway reports whether calls and broadcasts reach this browser while its page is closed.
func (b *bridge) reachableAway() bool {
	return b.hub.app != nil || b.subscription() != nil
}

// tellApp passes the state of a call to the phone app's background service.
func (b *bridge) tellApp(kind, from string) {
	if b.hub.app != nil {
		b.hub.app(map[string]any{"type": kind, "from": from})
	}
}

func (b *bridge) missedCalls() []missedCall {
	b.hub.mu.Lock()
	defer b.hub.mu.Unlock()
	if r := b.hub.records[b.id]; r != nil && b.id != "" {
		return slices.Clone(r.Missed)
	}
	return nil
}

// sendMissedLocked is called with the bridge mutex held.
func (b *bridge) sendMissedLocked() {
	if b.client != nil {
		_ = b.client.send(map[string]any{"type": "missed", "calls": append([]missedCall{}, b.missedCalls()...)})
	}
}

// missedLocked records a call that ended without an answer. The bridge mutex must be held.
func (b *bridge) missedLocked(from string, pushed bool) {
	m := missedCall{ID: rand.Uint32() | 1, From: from, Time: time.Now()}
	b.remember(func(r *record) {
		r.Missed = append([]missedCall{m}, r.Missed...)
		r.Missed = r.Missed[:min(len(r.Missed), maxMissed)]
	})
	b.sendMissedLocked()
	if pushed || b.client == nil || b.client.hidden {
		b.notify("missed", from)
	}
}

// dismiss removes one missed call, or all for 0.
func (b *bridge) dismiss(id uint32) {
	b.remember(func(r *record) {
		r.Missed = slices.DeleteFunc(r.Missed, func(m missedCall) bool { return id == 0 || m.ID == id })
	})
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sendMissedLocked()
}

// allowedPush limits where a browser can make the server send requests.
func allowedPush(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") || len(endpoint) > 2048 {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "fcm.googleapis.com" || host == "jmt17.google.com" ||
		strings.HasSuffix(host, ".push.apple.com") ||
		strings.HasSuffix(host, ".push.services.mozilla.com") ||
		strings.HasSuffix(host, ".notify.windows.com")
}

// subscribe turns notifications on, or off without a subscription.
func (b *bridge) subscribe(c *browser, s *webpush.Subscription, test bool) {
	if s != nil && (b.id == "" || !b.hub.pushAllowed(s.Endpoint) || len(s.Keys.Auth) > 64 || len(s.Keys.P256dh) > 256) {
		_ = c.send(map[string]any{"type": "push", "on": false, "error": "This browser's notification service is not supported."})
		return
	}
	if was := b.subscription() != nil; was != (s != nil) {
		log.Printf("Notifications for %s are now %s.", b.currentName(), map[bool]string{true: "on", false: "off"}[!was])
	}
	b.remember(func(r *record) { r.Push = s })
	_ = c.send(map[string]any{"type": "push", "on": s != nil})
	if s != nil && test {
		b.notify("test", "")
	}
}

var pushClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// notify queues a notification about a call.
func (b *bridge) notify(kind, from string) {
	ttl := 24 * time.Hour
	if kind != "missed" {
		ttl = ringTime // pointless once the call is over
	}
	b.queue(map[string]any{"type": kind, "from": from, "missed": len(b.missedCalls())}, "call", ttl)
}

// ringAwayLocked notifies about an incoming call, and again while it rings, because phones
// play only a short sound. It pauses while the page is in view, where the call rings.
func (b *bridge) ringAwayLocked(c *call) {
	if b.client == nil || b.client.hidden {
		c.pushed = true
		b.notify("call", c.peer)
	}
	time.AfterFunc(b.hub.pushEvery, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.call == c && c.phase == "incoming" {
			b.ringAwayLocked(c)
		}
	})
}

func (b *bridge) notifyBroadcast(m broadcast) {
	b.queue(map[string]any{"type": "broadcast", "id": m.ID, "from": m.From, "text": m.Text}, "", time.Hour)
}

// queue keeps notifications in order. One with a topic replaces an earlier one that the
// service has not delivered yet.
func (b *bridge) queue(message map[string]any, topic string, ttl time.Duration) {
	if b.hub.app != nil {
		b.hub.app(message)
		return
	}
	if b.subscription() == nil {
		return
	}
	message["time"] = time.Now().UnixMilli()
	body, _ := json.Marshal(message)
	select {
	case b.pushes <- pushMessage{body, topic, ttl}:
	default:
	}
}

type pushMessage struct {
	body  []byte
	topic string
	ttl   time.Duration
}

func (b *bridge) sendPushes(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-b.pushes:
			b.push(ctx, m)
		}
	}
}

func (b *bridge) push(ctx context.Context, m pushMessage) {
	s := b.subscription()
	if s == nil {
		return
	}
	// Errors can contain the subscription's address, which is a secret, so they are not logged in full.
	resp, err := webpush.SendNotificationWithContext(ctx, m.body, s, &webpush.Options{
		HTTPClient: b.hub.pushClient, TTL: int(m.ttl.Seconds()), Urgency: webpush.UrgencyHigh, Topic: m.topic,
		// Services require a contact. This one is a placeholder that identifies nobody.
		Subscriber:     "https://example.com",
		VAPIDPublicKey: b.hub.vapidPublic, VAPIDPrivateKey: b.hub.vapidPrivate,
	})
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("could not reach the notification service for %s", b.currentName())
		}
		return
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		log.Printf("%s no longer accepts notifications.", b.currentName())
		b.mu.Lock()
		defer b.mu.Unlock()
		b.remember(func(r *record) {
			if r.Push != nil && r.Push.Endpoint == s.Endpoint {
				r.Push = nil
			}
		})
		if b.client != nil {
			_ = b.client.send(map[string]any{"type": "push", "on": false})
		} else if b.subscription() == nil {
			b.finishLocked(b.call, "")
			b.leave()
		}
	case resp.StatusCode >= 300:
		log.Printf("notification service refused a message for %s: %s", b.currentName(), resp.Status)
	}
}

// cleanUp forgets browsers that have not been connected for a long time.
func (h *hub) cleanUp(now time.Time) {
	h.joining.Lock() // nobody returns meanwhile
	defer h.joining.Unlock()
	h.mu.Lock()
	var unused []*bridge
	for id, r := range h.records {
		b := h.findLocked(id)
		switch {
		case b != nil && b.present:
			r.Seen = now
		case now.Sub(r.Seen) < keepUnused:
		default:
			delete(h.records, id)
			if b != nil {
				unused = append(unused, b)
			}
		}
	}
	h.mu.Unlock()
	h.save()
	for _, b := range unused {
		log.Printf("%s was not used for %d days, so it is removed.", b.currentName(), int(keepUnused.Hours()/24))
		b.mu.Lock()
		if b.client == nil {
			b.finishLocked(b.call, "")
			b.leave()
		}
		b.mu.Unlock()
	}
}

func (h *hub) cleanUpDaily() {
	for now := range time.Tick(24 * time.Hour) {
		h.cleanUp(now)
	}
}

// restore puts browsers with notifications back on the network after a restart.
func (h *hub) restore(ctx context.Context) {
	h.discover(ctx, nil) // names in use
	h.mu.Lock()
	var ids []string
	for id, r := range h.records {
		if r.Push != nil || h.app != nil {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.joining.Lock()
		h.mu.Lock()
		r := h.records[id]
		ok := r != nil && (r.Push != nil || h.app != nil) && h.findLocked(id) == nil
		var saved record
		if ok {
			saved = *r
		}
		h.mu.Unlock()
		if ok {
			if b, err := h.open(id); err == nil {
				b.channel, b.savedChannel = saved.Channel, saved.Channel
				b.useName(saved.Name)
				go b.serve()
			}
		}
		h.joining.Unlock()
	}
}
