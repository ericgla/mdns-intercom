package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"

	"mdns-intercom/sealed"
)

// These strings are part of the call protocol and must match the devices exactly.
const intercomProtocol = "techo5-intercom/1"
const intercomLabel = "techo5-intercom psk"
const audioBytes = 640 // 20 ms of 16 kHz mono, signed 16-bit little-endian PCM.

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func readMessage(r io.Reader) (byte, []byte, error) {
	var header [3]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size := int(binary.BigEndian.Uint16(header[1:]))
	if size > audioBytes {
		return 0, nil, errors.New("invalid intercom frame size")
	}
	body := make([]byte, size)
	_, err := io.ReadFull(r, body)
	return header[0], body, err
}

func writeMessage(c net.Conn, kind byte, body []byte) error {
	frame := make([]byte, 3+len(body))
	frame[0] = kind
	binary.BigEndian.PutUint16(frame[1:], uint16(len(body)))
	copy(frame[3:], body)
	_ = c.SetWriteDeadline(time.Now().Add(time.Second))
	_, err := c.Write(frame)
	return err
}

type call struct {
	browser *browser
	peer    string
	phase   string
	ctx     context.Context
	cancel  context.CancelFunc
	conn    net.Conn
	timer   *time.Timer
}

func (b *bridge) reserve(owner *browser, name, phase string, conn net.Conn) *call {
	b.mu.Lock()
	defer b.mu.Unlock()
	if owner == nil || b.client != owner || b.call != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(owner.ctx)
	c := &call{browser: owner, peer: name, phase: phase, conn: conn, ctx: ctx, cancel: cancel}
	b.call = c
	owner.callID++
	if conn != nil {
		if err := writeMessage(conn, 'R', nil); err != nil {
			b.finishLocked(c, "")
			return nil
		}
	}
	c.timer = time.AfterFunc(35*time.Second, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.call == c && c.phase != "active" {
			if c.phase == "incoming" {
				_ = writeMessage(c.conn, 'D', nil)
			}
			b.finishLocked(c, "No answer")
		}
	})
	owner.status(phase, name, "")
	return c
}

func (b *bridge) finishLocked(c *call, detail string) {
	if c == nil || b.call != c {
		return
	}
	if c.timer != nil {
		c.timer.Stop()
	}
	c.cancel()
	if c.conn != nil {
		c.conn.Close()
	}
	b.call = nil
	c.browser.status("idle", "", detail)
}

func (b *bridge) commandCall(owner *browser, command string, id uint32, body []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.call
	if c == nil || c.browser != owner || owner.callID != id {
		return
	}
	switch command {
	case "answer":
		if c.phase == "incoming" {
			if err := writeMessage(c.conn, 'A', nil); err != nil {
				b.finishLocked(c, "Call disconnected")
				return
			}
			b.activate(c)
		}
	case "hangup":
		if c.conn != nil {
			kind := byte('X')
			if c.phase == "incoming" {
				kind = 'D'
			}
			_ = writeMessage(c.conn, kind, nil)
		}
		b.finishLocked(c, "Call ended")
	case "audio":
		if c.phase == "active" && len(body) == audioBytes {
			if err := writeMessage(c.conn, 'S', body); err != nil {
				b.finishLocked(c, "Call disconnected")
			}
		}
	}
}

// activate is called with the bridge mutex held.
func (b *bridge) activate(c *call) {
	c.phase = "active"
	c.timer.Stop()
	c.browser.status(c.phase, c.peer, "")
}

func (b *bridge) incomingCall(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), intercomProtocol) {
		http.Error(w, "Intercom upgrade required", http.StatusBadRequest)
		return
	}
	select {
	case b.handshakes <- struct{}{}:
	default:
		http.Error(w, "Busy", http.StatusServiceUnavailable)
		return
	}
	holding := true
	defer func() {
		if holding {
			<-b.handshakes
		}
	}()
	raw, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(5*time.Second))
	if _, err := fmt.Fprintf(raw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", intercomProtocol); err != nil {
		return
	}
	conn, err := sealed.Server(bufferedConn{raw, rw.Reader}, intercomProtocol, sealed.Key(intercomLabel, b.currentChannel()))
	if err != nil {
		return
	}
	kind, body, err := readMessage(conn)
	if err != nil || kind != 'H' {
		return
	}
	<-b.handshakes
	holding = false
	_ = raw.SetDeadline(time.Time{})

	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, string(body)))
	runes := []rune(name)
	if len(runes) > 40 {
		name = string(runes[:40])
	}
	if name == "" {
		name = "Another device"
	}
	b.mu.Lock()
	owner := b.client
	b.mu.Unlock()
	if owner == nil {
		_ = writeMessage(conn, 'N', nil)
		return
	}
	c := b.reserve(owner, name, "incoming", conn)
	if c == nil {
		_ = writeMessage(conn, 'B', nil)
		return
	}
	b.readCall(c, conn, false)
}

func (b *bridge) dial(c *call, target peer) {
	conn, err := dialEcho(c.ctx, target, b.currentName(), b.currentChannel())
	b.mu.Lock()
	if b.call != c {
		b.mu.Unlock()
		if conn != nil {
			conn.Close()
		}
		return
	}
	if err != nil {
		log.Printf("call to %s: %v", target.Name, err)
		b.finishLocked(c, "Could not connect. Check that the device is on and on the same channel.")
		b.mu.Unlock()
		return
	}
	c.conn = conn
	b.mu.Unlock()
	b.readCall(c, conn, true)
}

func dialEcho(ctx context.Context, target peer, name, channel string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 5*time.Second}
	raw, err := dialer.DialContext(ctx, "tcp", target.address())
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			raw.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	_ = raw.SetDeadline(time.Now().Add(5*time.Second))
	if _, err := fmt.Fprintf(raw, "GET /intercom HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", target.address(), intercomProtocol); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(raw)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return nil, fmt.Errorf("intercom upgrade: %s", resp.Status)
	}
	conn, err := sealed.Client(bufferedConn{raw, reader}, intercomProtocol, sealed.Key(intercomLabel, channel))
	if err != nil {
		return nil, err
	}
	if err := writeMessage(conn, 'H', []byte(name)); err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	success = true
	return conn, nil
}

func (b *bridge) readCall(c *call, conn net.Conn, outgoing bool) {
	detail := "Call ended"
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.finishLocked(c, detail)
	}()
	for {
		b.mu.Lock()
		active := c.phase == "active"
		b.mu.Unlock()
		wait := 38 * time.Second
		if active {
			wait = 6 * time.Second
		}
		_ = conn.SetReadDeadline(time.Now().Add(wait))
		kind, body, err := readMessage(conn)
		if err != nil || kind == 'X' {
			return
		}
		b.mu.Lock()
		if b.call != c {
			b.mu.Unlock()
			return
		}
		switch {
		case kind == 'S' && c.phase == "active" && len(body) == audioBytes:
			c.browser.sendAudio(body)
		case outgoing && kind == 'R' && c.phase == "dialing":
			c.phase = "ringing"
			c.browser.status(c.phase, c.peer, "")
		case outgoing && kind == 'A' && (c.phase == "dialing" || c.phase == "ringing"):
			b.activate(c)
		case outgoing && kind == 'B':
			detail = "Device is busy"
		case outgoing && kind == 'N':
			detail = "Device is unavailable or has Do Not Disturb on"
		case outgoing && kind == 'D':
			detail = "Call declined or unanswered"
		}
		b.mu.Unlock()
		if outgoing && strings.ContainsRune("BND", rune(kind)) {
			return
		}
	}
}
