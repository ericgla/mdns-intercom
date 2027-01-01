package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// testHub runs a hub on loopback that never touches mDNS.
func testHub(t *testing.T, cfg config, rooms ...peer) (*hub, string) {
	t.Helper()
	cfg.Name, cfg.LANIP = "Default", "127.0.0.1"
	for base := 21000; cfg.LANPort == 0; base += maxBrowsers {
		free := true
		for i := range maxBrowsers {
			l, err := net.Listen("tcp4", net.JoinHostPort(cfg.LANIP, strconv.Itoa(base+i)))
			if err != nil {
				free = false
				break
			}
			l.Close()
		}
		if free {
			cfg.LANPort = base
		}
	}
	h := newHub(cfg)
	h.advertise = func(string, int) (func(), error) { return func() {}, nil }
	h.browse = func(context.Context) []peer { return append(slices.Clone(rooms), cfg.Peers...) }
	server := httptest.NewServer(http.HandlerFunc(h.connectBrowser))
	t.Cleanup(func() {
		for _, b := range h.all() {
			b.mu.Lock()
			b.leave()
			if b.client != nil {
				b.client.socket.Close()
			}
			b.mu.Unlock()
			<-b.done
		}
		server.Close()
	})
	return h, "ws" + strings.TrimPrefix(server.URL, "http")
}

func onlyBridge(t *testing.T, h *hub) *bridge {
	t.Helper()
	all := h.all()
	if len(all) != 1 {
		t.Fatalf("%d browsers connected, want 1", len(all))
	}
	return all[0]
}

const testCode = "test-access-code-1234"

type testBrowser struct {
	*websocket.Conn
	t     *testing.T
	hello map[string]any // the reply to hello
}

func open(t *testing.T, url, id, name, code string) *testBrowser {
	t.Helper()
	return openWith(t, url, map[string]any{"action": "hello", "code": code, "browser": id, "name": name})
}

func openWith(t *testing.T, url string, hello map[string]any) *testBrowser {
	t.Helper()
	s, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_ = s.SetReadDeadline(time.Now().Add(10 * time.Second))
	b := &testBrowser{Conn: s, t: t}
	b.do(hello)
	if err := s.ReadJSON(&b.hello); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *testBrowser) do(m map[string]any) { _ = b.WriteJSON(m) }

// until reads until a message passes, and returns it.
func (b *testBrowser) until(what string, pass func(map[string]any) bool) map[string]any {
	b.t.Helper()
	for {
		kind, data, err := b.ReadMessage()
		if err != nil {
			b.t.Fatalf("waiting for %s: %v", what, err)
		}
		m := map[string]any{"type": "audio", "bytes": len(data)}
		if kind == websocket.TextMessage {
			_ = json.Unmarshal(data, &m)
		}
		if pass(m) {
			return m
		}
	}
}

func (b *testBrowser) lists(name string, want bool) {
	b.t.Helper()
	b.until("a list with "+name, func(m map[string]any) bool {
		if m["type"] != "peers" {
			return false
		}
		return slices.ContainsFunc(m["peers"].([]any), func(p any) bool { return p.(map[string]any)["name"] == name }) == want
	})
}

func (b *testBrowser) phase(want string) uint32 {
	b.t.Helper()
	m := b.until("call phase "+want, func(m map[string]any) bool { return m["type"] == "call" && m["phase"] == want })
	return uint32(m["id"].(float64))
}

func TestSeveralBrowsers(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode, Channel: "home"}, peer{Name: "Kitchen", IP: "192.0.2.1", Port: 8181})
	desk := open(t, url, "one", "Desk", testCode)
	desk.lists("Kitchen", true)
	phone := open(t, url, "two", "Phone", testCode)
	tablet := open(t, url, "three", "phone", testCode)
	if desk.hello["name"] != "Desk" || phone.hello["name"] != "Phone" || tablet.hello["name"] != "phone 2" {
		t.Fatalf("names: %v, %v, %v", desk.hello, phone.hello, tablet.hello)
	}
	if bad := open(t, url, "one", "Desk", "wrong"); bad.hello["type"] != "denied" || len(h.all()) != 3 {
		t.Fatalf("wrong code: %v", bad.hello)
	}
	desk.lists("phone 2", true)
	phone.lists("Desk", true)
	for _, p := range h.discover(context.Background(), &bridge{}) {
		if p.Browser != (p.Name != "Kitchen") {
			t.Errorf("wrong device type: %+v", p)
		}
	}

	// Desk calls Phone while the tablet stays free.
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	id := phone.phase("incoming")
	phone.do(map[string]any{"action": "answer", "id": id})
	phone.phase("active")
	deskID := desk.phase("active")
	frame := binary.BigEndian.AppendUint32(nil, deskID)
	_ = desk.WriteMessage(websocket.BinaryMessage, append(frame, make([]byte, audioBytes)...))
	if m := phone.until("audio", func(m map[string]any) bool { return m["type"] == "audio" }); m["bytes"] != audioBytes {
		t.Errorf("audio: %v", m)
	}
	// The same browser cannot replace a connection that is on a call.
	if again := open(t, url, "one", "Desk", testCode); again.hello["type"] != "denied" {
		t.Errorf("replaced during a call: %v", again.hello)
	}
	phone.do(map[string]any{"action": "hangup", "id": id})
	desk.phase("idle")

	// A message can go to just one of them.
	tablet.lists("Phone", true)
	desk.do(map[string]any{"action": "announce", "peer": "Phone", "text": "Hello"})
	desk.until("delivery", func(m map[string]any) bool { return m["text"] == "Delivered to Phone." })
	phone.until("announcement", func(m map[string]any) bool { return m["type"] == "announcement" && m["from"] == "Desk" })

	phone.Close()
	desk.lists("Phone", false)
}

func TestPageReturnsDuringCall(t *testing.T) {
	_, url := testHub(t, config{AccessCode: testCode})
	desk := open(t, url, "one", "Desk", testCode)
	hello := map[string]any{"action": "hello", "code": testCode, "browser": "two", "name": "Phone", "page": "p"}
	phone := openWith(t, url, hello)
	desk.lists("Phone", true)
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	phone.do(map[string]any{"action": "answer", "id": phone.phase("incoming")})
	desk.phase("active")
	// Another tab has to wait for the call, and is told to try again.
	if other := open(t, url, "two", "Phone", testCode); other.hello["type"] != "denied" || other.hello["retry"] != true {
		t.Errorf("another tab: %v", other.hello)
	}
	// The same page lost its network, for example by leaving Wi-Fi, and returns at once.
	if again := openWith(t, url, hello); again.hello["type"] != "ready" || again.hello["name"] != "Phone" {
		t.Errorf("the page could not return: %v", again.hello)
	}
	desk.phase("idle")
}

func TestBrowserReconnects(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode})
	first := open(t, url, "one", "Desk", testCode)
	port := onlyBridge(t, h).port
	second := open(t, url, "one", "Desk", testCode)
	if second.hello["name"] != "Desk" || onlyBridge(t, h).port != port {
		t.Fatalf("second tab: %v on port %d, want %d", second.hello, onlyBridge(t, h).port, port)
	}
	first.until("being told", func(m map[string]any) bool { return m["type"] == "denied" })
	b := onlyBridge(t, h)
	second.Close()
	<-b.done
	// Another browser avoids the port that was just used, and the first one gets it back.
	other := open(t, url, "two", "Phone", testCode)
	if got := onlyBridge(t, h).port; got == port || other.hello["type"] != "ready" {
		t.Fatalf("a new browser took port %d", got)
	}
	open(t, url, "one", "Desk", testCode)
	if !slices.ContainsFunc(h.all(), func(b *bridge) bool { return b.port == port && b.id == "one" }) {
		t.Error("the returning browser did not get its port back")
	}
}

func TestBrowserLimit(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode})
	for i := range maxBrowsers {
		if b := open(t, url, strconv.Itoa(i), "Tab", testCode); b.hello["type"] != "ready" {
			t.Fatalf("browser %d: %v", i, b.hello)
		}
	}
	if b := open(t, url, "extra", "Tab", testCode); b.hello["type"] != "denied" {
		t.Errorf("too many browsers: %v", b.hello)
	}
	names := map[string]bool{}
	for _, b := range h.all() {
		names[b.currentName()] = true
	}
	if len(names) != maxBrowsers {
		t.Errorf("names are not unique: %v", names)
	}
}
