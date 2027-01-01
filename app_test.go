package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func openApp(t *testing.T, a *phoneApp, hidden bool) *testBrowser {
	t.Helper()
	s, _, err := websocket.DefaultDialer.Dial(a.socketURL(), http.Header{"Origin": {appOrigin}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
	b := &testBrowser{Conn: s, t: t}
	b.do(map[string]any{"action": "hello", "code": a.config.AccessCode, "browser": "app", "name": "Pixel", "channel": "home", "hidden": hidden})
	if err := s.ReadJSON(&b.hello); err != nil {
		t.Fatal(err)
	}
	return b
}

func (a *phoneApp) expect(t *testing.T, kind string) map[string]any {
	t.Helper()
	for {
		select {
		case data := <-a.events:
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			if m["type"] == kind {
				return m
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no %s event", kind)
		}
	}
}

// The phone stays reachable while its page is closed, also after moving to another network
// and after the app restarts.
func TestPhoneApp(t *testing.T) {
	dir := t.TempDir()
	start := func() *phoneApp {
		t.Helper()
		a, err := startApp(dir)
		if err != nil {
			t.Fatal(err)
		}
		a.config.LANPort = 21900
		t.Cleanup(func() { _ = a.setNetwork("", nil); a.listener.Close() })
		return a
	}
	a := start()
	if r, err := http.Get("http://" + a.listener.Addr().String() + "/socket"); err != nil || r.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("without a network: %v, %v", r, err)
	}
	if err := a.setNetwork("127.0.0.1", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := websocket.DefaultDialer.Dial(a.socketURL(), http.Header{"Origin": {"https://example.com"}}); err == nil {
		t.Fatal("another origin was accepted")
	}
	page := openApp(t, a, false)
	if page.hello["type"] != "ready" || page.hello["name"] != "Pixel" {
		t.Fatalf("hello: %v", page.hello)
	}
	page.Close()

	_, url := testHub(t, config{AccessCode: testCode, Channel: "home", Peers: []peer{{Name: "Pixel", IP: "127.0.0.1", Port: 21900}}})
	desk := open(t, url, "desk", "Desk", testCode)
	desk.lists("Pixel", true)
	ring := func(a *phoneApp) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			desk.do(map[string]any{"action": "dial", "peer": "Pixel"})
			m := desk.until("an answer", func(m map[string]any) bool {
				return m["type"] == "call" && (m["phase"] == "ringing" || m["phase"] == "idle")
			})
			if m["phase"] == "ringing" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("does not ring: %v", m)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if m := a.expect(t, "call"); m["from"] != "Desk" {
			t.Errorf("call event: %v", m)
		}
	}
	ring(a)
	a.decline()
	desk.phase("idle")
	a.expect(t, "call_end")

	// Opening the app during a call shows it, and it can be answered there.
	ring(a)
	page = openApp(t, a, false)
	id := page.phase("incoming")
	page.do(map[string]any{"action": "answer", "id": id})
	desk.phase("active")
	a.expect(t, "call_active")
	page.do(map[string]any{"action": "hangup", "id": id})
	desk.phase("idle")
	page.Close()

	// A broadcast is announced, and kept for the page.
	desk.do(map[string]any{"action": "announce", "text": "Dinner"})
	if m := a.expect(t, "broadcast"); m["text"] != "Dinner" {
		t.Errorf("broadcast event: %v", m)
	}

	for _, ip := range []string{"", "127.0.0.1"} {
		if err := a.setNetwork(ip, nil); err != nil {
			t.Fatal(err)
		}
	}
	ring(a) // without opening the page
	a.decline()
	desk.phase("idle")
	_ = a.setNetwork("", nil)
	restarted := start()
	if restarted.config.AccessCode != a.config.AccessCode {
		t.Error("the access code changed")
	}
	if err := restarted.setNetwork("127.0.0.1", nil); err != nil {
		t.Fatal(err)
	}
	ring(restarted)
	restarted.decline()
}
