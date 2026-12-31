package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSendToOneDevice(t *testing.T) {
	const code = "test-access-code-1234"
	var kitchen, office atomic.Int32
	device := func(name string, count *atomic.Int32, status int) peer {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			w.WriteHeader(status)
		}))
		t.Cleanup(s.Close)
		host, port, _ := net.SplitHostPort(s.Listener.Addr().String())
		n, _ := strconv.Atoi(port)
		return peer{Name: name, IP: host, Port: n}
	}
	b := &bridge{
		config: config{Name: "Default", AccessCode: code, Channel: "home", Peers: []peer{
			device("Kitchen", &kitchen, http.StatusNoContent), device("Office", &office, http.StatusForbidden),
		}},
		name: "Default", renamed: make(chan struct{}, 1),
	}
	server := httptest.NewServer(http.HandlerFunc(b.connectBrowser))
	defer server.Close()
	s, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
	_ = s.WriteJSON(map[string]string{"action": "hello", "code": code})
	for _, tc := range []struct {
		to, text        string
		delivered       bool
		kitchen, office int32
	}{
		{"Kitchen", "Delivered to Kitchen.", true, 1, 0},
		{"Office", "Could not deliver to Office. Check that it is on the same channel.", false, 1, 1},
		{"Garage", "Not sent. Garage is no longer online.", false, 1, 1}, // never falls back to everyone
		{"", "Delivered to 1 of 2 devices. Unavailable: Office.", true, 2, 2},
	} {
		_ = s.WriteJSON(map[string]string{"action": "announce", "peer": tc.to, "text": "Hello"})
		var m map[string]any
		for m["type"] != "broadcast" {
			m = nil
			if err := s.ReadJSON(&m); err != nil {
				t.Fatal(err)
			}
		}
		delivered, _ := m["delivered"].(bool)
		if m["text"] != tc.text || delivered != tc.delivered || kitchen.Load() != tc.kitchen || office.Load() != tc.office {
			t.Errorf("to %q: %v, Kitchen got %d, Office got %d", tc.to, m, kitchen.Load(), office.Load())
		}
		for busy := true; busy; time.Sleep(time.Millisecond) {
			b.mu.Lock()
			busy = b.publishing
			b.mu.Unlock()
		}
	}
}
