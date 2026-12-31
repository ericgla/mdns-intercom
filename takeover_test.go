package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBrowserTakeover(t *testing.T) {
	const code = "test-access-code-1234"
	b := &bridge{config: config{Name: "Default", AccessCode: code}, name: "Default", renamed: make(chan struct{}, 1)}
	server := httptest.NewServer(http.HandlerFunc(b.connectBrowser))
	defer server.Close()
	hello := func(code string, takeover bool) (*websocket.Conn, string) {
		t.Helper()
		s, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
		_ = s.WriteJSON(map[string]any{"action": "hello", "code": code, "takeover": takeover})
		var m map[string]any
		if err := s.ReadJSON(&m); err != nil {
			t.Fatal(err)
		}
		return s, m["type"].(string)
	}
	client := func() *browser {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.client
	}

	first, kind := hello(code, false)
	if kind != "ready" {
		t.Fatalf("first browser: %s", kind)
	}
	owner := client()
	if _, kind := hello(code, false); kind != "denied" || client() != owner {
		t.Fatalf("second browser without takeover: %s", kind)
	}
	if _, kind := hello("wrong", true); kind != "denied" || client() != owner {
		t.Fatalf("takeover with a wrong code: %s", kind)
	}
	b.mu.Lock()
	b.call = &call{browser: owner, phase: "active", cancel: func() {}}
	b.mu.Unlock()
	if _, kind := hello(code, true); kind != "denied" || client() != owner {
		t.Fatalf("takeover during a call: %s", kind)
	}
	b.mu.Lock()
	b.call = nil
	b.mu.Unlock()

	second, kind := hello(code, true)
	if kind != "ready" {
		t.Fatalf("takeover: %s", kind)
	}
	replaced := client()
	if replaced == owner {
		t.Fatal("takeover kept the first browser")
	}
	// The first browser is told, then closed, and its cleanup must not evict the new one.
	told := false
	for {
		var m map[string]any
		if err := first.ReadJSON(&m); err != nil {
			break
		}
		told = told || m["type"] == "denied"
	}
	time.Sleep(100 * time.Millisecond)
	if !told || client() != replaced {
		t.Fatalf("first browser told: %v, new browser kept: %v", told, client() == replaced)
	}
	second.Close()
}
