package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxVoice = 15 * 16000 * 2
	maxIncomingVoice = 20 * 16000 * 2
	// The header names and the key label below are part of the announcement protocol.
	announceTime = "X-Techo5-Time"
	announceAuth = "X-Techo5-Auth"
	announceFrom = "X-Techo5-From"
	announceText = "X-Techo5-Text"
	announceKind = "X-Techo5-Kind"
	announceID = "X-Techo5-Id"
	announceSkew = 5*time.Minute
)

func signature(word, timestamp, nonce, method, path string, h http.Header, pcm []byte) []byte {
	key := sha256.Sum256([]byte("techo5-announce hmac:" + word))
	bodyHash := sha256.Sum256(pcm)
	mac := hmac.New(sha256.New, key[:])
	fields := []string{"v1", timestamp, nonce, method, path, h.Get(announceFrom),
		h.Get(announceText), h.Get(announceKind), h.Get(announceID), hex.EncodeToString(bodyHash[:])}
	_, _ = io.WriteString(mac, strings.Join(fields, "\n")+"\n")
	return mac.Sum(nil)
}

func (b *bridge) incomingAnnouncement(w http.ResponseWriter, r *http.Request) {
	audio, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxIncomingVoice))
	if err != nil || len(audio)%2 != 0 {
		http.Error(w, "Invalid audio", http.StatusBadRequest)
		return
	}
	fields := strings.Fields(r.Header.Get(announceAuth))
	if len(fields) != 4 || fields[0] != "v1" || len(fields[2]) != 24 {
		http.Error(w, "Signed announcement required", http.StatusForbidden)
		return
	}
	_, nonceErr := hex.DecodeString(fields[2])
	sent, timeErr := strconv.ParseInt(fields[1], 10, 64)
	got, macErr := hex.DecodeString(fields[3])
	want := signature(b.currentChannel(), fields[1], fields[2], r.Method, r.URL.Path, r.Header, audio)
	if nonceErr != nil || timeErr != nil || macErr != nil || !hmac.Equal(want, got) {
		http.Error(w, "Wrong channel", http.StatusForbidden)
		return
	}
	now := time.Now()
	skew := now.Sub(time.Unix(sent, 0))
	if skew < -announceSkew || skew > announceSkew {
		w.Header().Set(announceTime, strconv.FormatInt(now.Unix(), 10))
		http.Error(w, "Clock mismatch", http.StatusConflict)
		return
	}
	if r.Header.Get(announceKind) != "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	name, _ := url.QueryUnescape(r.Header.Get(announceFrom))
	msg, _ := url.QueryUnescape(r.Header.Get(announceText))
	name, msg = shortText(name, 40), shortText(msg, 160)
	if msg == "" && len(audio) == 0 {
		http.Error(w, "Empty announcement", http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	reachable := b.client != nil || b.subscription() != nil
	b.mu.Unlock()
	if !reachable {
		http.Error(w, "Browser unavailable", http.StatusServiceUnavailable)
		return
	}
	if !b.hub.firstUse(strconv.Itoa(b.port)+" "+fields[2], now, time.Unix(sent, 0).Add(announceSkew+time.Second)) {
		http.Error(w, "Repeated announcement or busy", http.StatusForbidden)
		return
	}
	b.receive(broadcast{ID: rand.Uint32() | 1, From: name, Text: msg, Voice: audio, Time: now})
	w.WriteHeader(http.StatusNoContent)
}

// maxWaiting broadcasts are kept for a browser, in memory only.
const maxWaiting = 8

type broadcast struct {
	Type  string    `json:"type"`
	ID    uint32    `json:"id"`
	From  string    `json:"from"`
	Text  string    `json:"text"`
	Voice []byte    `json:"voice"`
	Time  time.Time `json:"time"`

	notified bool
}

// receive keeps a broadcast until the page confirms it, because a phone's connection can
// be dead without the server knowing. A browser that is not in view is also notified.
func (b *bridge) receive(m broadcast) {
	m.Type = "announcement"
	b.mu.Lock()
	defer b.mu.Unlock()
	m.notified = b.client == nil || b.client.hidden
	b.waiting = append(b.waiting, m)
	b.waiting = b.waiting[max(0, len(b.waiting)-maxWaiting):]
	b.deliverLocked(m)
	if m.notified {
		b.notifyBroadcast(m)
	}
}

// deliverLocked sends broadcasts in the background, because recordings can take a while on
// a slow network. During a call they wait, so that they do not hold up its audio.
func (b *bridge) deliverLocked(messages ...broadcast) {
	c := b.client
	if c == nil || b.call != nil || len(messages) == 0 {
		return
	}
	go func() {
		for _, m := range messages {
			if c.send(m) != nil {
				return
			}
		}
	}()
}

// confirm forgets a broadcast that has reached the page.
func (b *bridge) confirm(id uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.waiting = slices.DeleteFunc(b.waiting, func(m broadcast) bool { return m.ID == id })
}

// firstUse records an announcement so that a copy of it is refused, even after the browser reconnects.
func (h *hub) firstUse(nonce string, now, until time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for old, expires := range h.nonces {
		if now.After(expires) {
			delete(h.nonces, old)
		}
	}
	if _, seen := h.nonces[nonce]; seen || len(h.nonces) >= 4096 {
		return false
	}
	h.nonces[nonce] = until
	return true
}

var announceClient = &http.Client{
	Timeout: 5*time.Second,
	Transport: &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// errOtherChannel means that a device refused a broadcast because its channel differs.
var errOtherChannel = errors.New("announcement: different channel")

// otherChannelFor is how long a device that refused a broadcast is marked in the device list,
// the same as on TECHO5's setup page.
const otherChannelFor = time.Hour

// noteDelivery remembers which devices are on another channel. Devices do not advertise
// their channel, so a refused broadcast is the only sign of it.
func (b *bridge) noteDelivery(name, channel string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if channel != cmp.Or(b.channel, b.config.Channel) {
		return // switched since it was sent
	}
	if err == nil {
		delete(b.refused, name)
	} else if errors.Is(err, errOtherChannel) {
		if b.refused == nil {
			b.refused = make(map[string]time.Time)
		}
		b.refused[name] = time.Now()
	}
}

// markOtherChannel marks the devices that refused a broadcast recently.
func (b *bridge) markOtherChannel(peers []peer) {
	b.mu.Lock()
	defer b.mu.Unlock()
	maps.DeleteFunc(b.refused, func(_ string, at time.Time) bool { return time.Since(at) >= otherChannelFor })
	for i := range peers {
		_, peers[i].OtherChannel = b.refused[peers[i].Name]
	}
}

func (b *bridge) sendAnnouncement(ctx context.Context, target peer, channel, phrase string, voice []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now()
	for try := 0; try < 2; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+target.address()+"/announce", bytes.NewReader(voice))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "audio/L16; rate=16000; channels=1")
		req.Header.Set(announceFrom, url.QueryEscape(b.currentName()))
		req.Header.Set(announceText, url.QueryEscape(phrase))
		ts := strconv.FormatInt(now.Unix(), 10)
		nonce := hex.EncodeToString(randBytes())
		mac := signature(channel, ts, nonce, req.Method, req.URL.Path, req.Header, voice)
		req.Header.Set(announceAuth, "v1 "+ts+" "+nonce+" "+hex.EncodeToString(mac))
		resp, err := announceClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusConflict && try == 0 {
			if theirs, err := strconv.ParseInt(resp.Header.Get(announceTime), 10, 64); err == nil {
				now = time.Unix(theirs, 0)
				continue
			}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		if resp.StatusCode == http.StatusForbidden {
			return errOtherChannel
		}
		return fmt.Errorf("announcement: %s", resp.Status)
	}
	return fmt.Errorf("announcement clocks disagree")
}

func randBytes() []byte {
	var nonce [12]byte
	_, _ = crand.Read(nonce[:])
	return nonce[:]
}

// publish sends a broadcast to every device, or a message to the one named.
func (b *bridge) publish(c *browser, only, phrase string, voice []byte) {
	phrase = shortText(phrase, 160)
	targets := c.targets()
	channel := b.currentChannel()
	if len(voice) > maxVoice || len(voice)%2 != 0 || (phrase == "" && len(voice) == 0) {
		_ = c.send(map[string]string{"type":"broadcast", "text":"Record up to 15 seconds or enter a message."})
		return
	}
	if only != "" {
		i := slices.IndexFunc(targets, func(p peer) bool { return p.Name == only })
		if i < 0 {
			_ = c.send(map[string]string{"type":"broadcast", "text":"Not sent. " + only + " is no longer online."})
			return
		}
		targets = targets[i:i+1]
	}
	if len(targets) == 0 {
		_ = c.send(map[string]string{"type":"broadcast", "text":"No devices found. Refresh the device list."})
		return
	}
	b.mu.Lock()
	if b.publishing {
		b.mu.Unlock()
		_ = c.send(map[string]string{"type":"broadcast", "text":"A broadcast is already being sent."})
		return
	}
	b.publishing = true
	b.mu.Unlock()
	go func() {
		defer func() {
			b.mu.Lock()
			b.publishing = false
			b.mu.Unlock()
		}()
		type result struct {
			name string
			err  error
		}
		results := make(chan result, len(targets))
		for _, target := range targets {
			go func(target peer) {
				results <- result{target.Name, b.sendAnnouncement(c.ctx, target, channel, phrase, voice)}
			}(target)
		}
		var unavailable, otherChannel []string
		for range targets {
			result := <-results
			b.noteDelivery(result.name, channel, result.err)
			if errors.Is(result.err, errOtherChannel) {
				otherChannel = append(otherChannel, result.name)
			} else if result.err != nil {
				unavailable = append(unavailable, result.name)
			}
		}
		slices.Sort(unavailable)
		slices.Sort(otherChannel)
		failed := len(unavailable) + len(otherChannel)
		detail := fmt.Sprintf("Delivered to %d of %d devices.", len(targets)-failed, len(targets))
		if len(unavailable) != 0 {
			detail += " Unavailable: " + strings.Join(unavailable, ", ") + "."
		}
		if len(otherChannel) != 0 {
			detail += " On a different channel: " + strings.Join(otherChannel, ", ") + ". Check the channel on each, capitals included."
		}
		if only != "" {
			detail = "Delivered to " + only + "."
			if len(otherChannel) != 0 {
				detail = "Not delivered. " + only + " is on a different channel. Check the channel on both, capitals included."
			} else if failed != 0 {
				detail = "Could not deliver to " + only + ". Check that it is on."
			}
		}
		_ = c.send(map[string]any{"type":"broadcast", "text":detail, "delivered":failed < len(targets)})
		b.refresh(c, true) // shows who is on another channel
	}()
}
