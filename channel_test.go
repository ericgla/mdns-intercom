package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBrowserChannel(t *testing.T) {
	const code = "test-access-code-1234"
	b := &bridge{config: config{Name: "Default", AccessCode: code, Channel: "home"}, name: "Default", renamed: make(chan struct{}, 1)}
	server := httptest.NewServer(http.HandlerFunc(b.connectBrowser))
	defer server.Close()
	open := func(channel string) (*websocket.Conn, func(string) map[string]any) {
		t.Helper()
		s, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
		expect := func(kind string) map[string]any {
			t.Helper()
			for {
				var m map[string]any
				if err := s.ReadJSON(&m); err != nil {
					t.Fatal(err)
				}
				if m["type"] == kind {
					return m
				}
			}
		}
		_ = s.WriteJSON(map[string]any{"action": "hello", "code": code, "channel": channel, "takeover": true})
		expect("ready")
		// A reply to any command proves the browser is registered.
		_ = s.WriteJSON(map[string]string{"action": "rename", "name": "Den"})
		expect("name")
		return s, expect
	}

	if got := b.currentChannel(); got != "home" {
		t.Fatalf("channel without a browser: %q", got)
	}
	s, expect := open("")
	defer s.Close()
	for _, tc := range []struct{ request, want string }{
		{" Channel 19 ", "Channel 19"}, {"", "home"}, {"19", "19"},
	} {
		_ = s.WriteJSON(map[string]string{"action": "channel", "channel": tc.request})
		if m := expect("channel"); m["error"] != nil || b.currentChannel() != tc.want {
			t.Errorf("switch to %q: %v, now %q", tc.request, m, b.currentChannel())
		}
	}
	for _, bad := range []string{"a\nb", strings.Repeat("a", 65)} {
		_ = s.WriteJSON(map[string]string{"action": "channel", "channel": bad})
		if m := expect("channel"); m["error"] == nil || b.currentChannel() != "19" {
			t.Errorf("switch to %q was accepted: %v", bad, m)
		}
	}
	b.mu.Lock()
	b.call = &call{browser: b.client, phase: "active", cancel: func() {}}
	b.mu.Unlock()
	_ = s.WriteJSON(map[string]string{"action": "channel", "channel": "20"})
	if m := expect("channel"); m["error"] == nil || b.currentChannel() != "19" {
		t.Errorf("switched during a call: %v", m)
	}
	b.mu.Lock()
	b.call = nil
	b.mu.Unlock()

	// Another browser has its own channel, and the default never changes.
	second, _ := open("kids")
	if got := b.currentChannel(); got != "kids" {
		t.Errorf("second browser's channel: %q", got)
	}
	second.Close()
	for i := 0; b.currentChannel() != "home" && i < 50; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if got := b.currentChannel(); got != "home" || b.config.Channel != "home" {
		t.Errorf("channel after disconnecting: %q", got)
	}
}
