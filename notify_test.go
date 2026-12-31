package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type pushRequest struct{ ttl, auth string }

// testPush stands in for a browser maker's notification service.
func testPush(t *testing.T, h *hub, status *int) (chan pushRequest, map[string]any) {
	t.Helper()
	got := make(chan pushRequest, 10)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- pushRequest{r.Header.Get("TTL"), r.Header.Get("Authorization")}
		w.WriteHeader(*status)
	}))
	t.Cleanup(server.Close)
	h.pushClient = server.Client()
	h.pushAllowed = func(endpoint string) bool { return strings.HasPrefix(endpoint, server.URL) }
	key, _ := ecdh.P256().GenerateKey(rand.Reader)
	encode := base64.RawURLEncoding.EncodeToString
	return got, map[string]any{"endpoint": server.URL + "/x", "keys": map[string]string{
		"p256dh": encode(key.PublicKey().Bytes()), "auth": encode(make([]byte, 16)),
	}}
}

// pushFile is a place to save to until the test ends.
func pushFile(t *testing.T, h *hub) string {
	path := filepath.Join(t.TempDir(), "push.json")
	t.Cleanup(func() { // before the folder is removed
		h.saving.Lock()
		defer h.saving.Unlock()
		h.pushPath = ""
	})
	return path
}

func waitPush(t *testing.T, got chan pushRequest) pushRequest {
	t.Helper()
	select {
	case r := <-got:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no notification was sent")
		return pushRequest{}
	}
}

func (b *testBrowser) missed(n int) []any {
	b.t.Helper()
	return b.until("missed calls", func(m map[string]any) bool { return m["type"] == "missed" && len(m["calls"].([]any)) == n })["calls"].([]any)
}

func TestCallsReachAwayBrowser(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode, Channel: "home"})
	path := pushFile(t, h)
	if err := h.loadPush(path); err != nil {
		t.Fatal(err)
	}
	status := http.StatusCreated
	got, subscription := testPush(t, h, &status)
	desk := open(t, url, "one", "Desk", testCode)
	phone := open(t, url, "two", "Phone", testCode)
	phone.do(map[string]any{"action": "push", "push": subscription, "test": true})
	if r := waitPush(t, got); !strings.HasPrefix(r.auth, "vapid t=") {
		t.Errorf("test notification: %+v", r)
	}

	// In view, a call needs no notification. In the background, it does.
	desk.lists("Phone", true)
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	id := phone.phase("incoming")
	phone.do(map[string]any{"action": "hangup", "id": id})
	desk.phase("idle")
	if len(got) != 0 {
		t.Error("notified about a call that was in view")
	}
	if calls := h.records["two"]; len(calls.Missed) != 0 {
		t.Errorf("a declined call was missed: %+v", calls.Missed)
	}

	// Away: still on the network, and a call waits for the page to open.
	phone.Close()
	desk.until("Phone away", func(m map[string]any) bool {
		if m["type"] == "peers" {
			for _, p := range m["peers"].([]any) {
				if p := p.(map[string]any); p["name"] == "Phone" && p["away"] == true {
					return true
				}
			}
		}
		return false
	})
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	desk.phase("ringing")
	if r := waitPush(t, got); r.ttl != "55" {
		t.Errorf("call notification lives %s s", r.ttl)
	}
	phone = open(t, url, "two", "Phone", testCode)
	if phone.hello["name"] != "Phone" || phone.hello["push"] != true {
		t.Errorf("came back as %v", phone.hello)
	}
	phone.do(map[string]any{"action": "answer", "id": phone.phase("incoming")})
	desk.phase("active")
	phone.do(map[string]any{"action": "hangup", "id": id + 1})
	desk.phase("idle")

	// Missed: a second notification, and a list that survives until it is dismissed.
	phone.Close()
	time.Sleep(200 * time.Millisecond)
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	desk.phase("dialing")
	deskID := desk.phase("ringing")
	waitPush(t, got)
	desk.do(map[string]any{"action": "hangup", "id": deskID})
	waitPush(t, got)
	phone = open(t, url, "two", "Phone", testCode)
	call := phone.missed(1)[0].(map[string]any)
	if call["from"] != "Desk" {
		t.Errorf("missed call: %v", call)
	}

	// Everything is private on disk and survives a restart.
	time.Sleep(200 * time.Millisecond)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("push.json: %v, %v", info, err)
	}
	restarted, _ := testHub(t, config{AccessCode: testCode, Channel: "home"})
	pushFile(t, restarted) // only for its cleanup
	if err := restarted.loadPush(path); err != nil || restarted.vapidPublic != h.vapidPublic {
		t.Fatalf("reload: %v", err)
	}
	restarted.restore(context.Background())
	if b := onlyBridge(t, restarted); b.currentName() != "Phone" || b.subscription() == nil || len(b.missedCalls()) != 1 {
		t.Error("the phone was not restored")
	}

	phone.do(map[string]any{"action": "dismiss", "id": call["id"]})
	phone.missed(0)

	// The service says the subscription ended, so the phone leaves the network.
	phone.Close()
	time.Sleep(200 * time.Millisecond)
	status = http.StatusGone
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	waitPush(t, got)
	desk.phase("idle")
	desk.lists("Phone", false)
}

func TestCleanUp(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode})
	path := pushFile(t, h)
	if err := h.loadPush(path); err != nil {
		t.Fatal(err)
	}
	status := http.StatusCreated
	got, subscription := testPush(t, h, &status)
	desk := open(t, url, "one", "Desk", testCode)
	phone := open(t, url, "two", "Phone", testCode)
	desk.lists("Phone", true)
	for _, b := range []*testBrowser{desk, phone} {
		b.do(map[string]any{"action": "push", "push": subscription})
		b.until("push on", func(m map[string]any) bool { return m["type"] == "push" })
	}
	phone.Close()
	time.Sleep(200 * time.Millisecond)
	seen := func(id string) time.Time {
		h.mu.Lock()
		defer h.mu.Unlock()
		if r := h.records[id]; r != nil {
			return r.Seen
		}
		return time.Time{}
	}
	left := seen("two")

	// A missed call does not count as being used.
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	waitPush(t, got)
	desk.do(map[string]any{"action": "hangup", "id": desk.phase("ringing")})
	desk.phase("idle")
	waitPush(t, got) // about the missed call
	h.mu.Lock()
	missed := len(h.records["two"].Missed)
	h.mu.Unlock()
	if missed != 1 || !seen("two").Equal(left) {
		t.Errorf("%d missed calls, seen %v, want %v", missed, seen("two"), left)
	}

	h.cleanUp(left.Add(29 * 24 * time.Hour))
	if seen("two").IsZero() || len(h.all()) != 2 {
		t.Error("removed after 29 days")
	}
	h.cleanUp(left.Add(31 * 24 * time.Hour))
	desk.lists("Phone", false)
	if !seen("two").IsZero() || seen("one").IsZero() || onlyBridge(t, h).currentName() != "Desk" {
		t.Error("after 31 days, only the connected browser should remain")
	}
	if again := open(t, url, "two", "Phone", testCode); again.hello["type"] != "ready" || again.hello["push"] != false {
		t.Errorf("could not come back: %v", again.hello)
	}
}

func TestCallNotificationRepeats(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode})
	h.pushEvery = 150 * time.Millisecond
	if err := h.loadPush(""); err != nil {
		t.Fatal(err)
	}
	status := http.StatusCreated
	got, subscription := testPush(t, h, &status)
	quiet := func(when string) {
		t.Helper()
		time.Sleep(100 * time.Millisecond) // for one that is on its way
		for len(got) > 0 {
			<-got
		}
		time.Sleep(500 * time.Millisecond)
		if len(got) != 0 {
			t.Errorf("still notifying %s", when)
		}
	}
	desk := open(t, url, "one", "Desk", testCode)
	phone := open(t, url, "two", "Phone", testCode)
	phone.do(map[string]any{"action": "push", "push": subscription})
	phone.until("push on", func(m map[string]any) bool { return m["type"] == "push" })
	desk.lists("Phone", true)
	phone.Close()
	time.Sleep(200 * time.Millisecond)

	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	for range 3 {
		waitPush(t, got)
	}
	phone = open(t, url, "two", "Phone", testCode)
	id := phone.phase("incoming")
	quiet("while the page is in view")
	phone.do(map[string]any{"action": "hidden", "hidden": true})
	waitPush(t, got) // out of view again
	phone.do(map[string]any{"action": "answer", "id": id})
	desk.phase("active")
	quiet("after the answer")
	phone.do(map[string]any{"action": "hangup", "id": id})
	desk.phase("idle")

	phone.Close()
	time.Sleep(200 * time.Millisecond)
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	deskID := desk.phase("ringing")
	waitPush(t, got)
	desk.do(map[string]any{"action": "hangup", "id": deskID})
	desk.phase("idle")
	quiet("after the caller gave up")
}

func TestBroadcastsReachAwayBrowser(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode, Channel: "home"})
	if err := h.loadPush(""); err != nil {
		t.Fatal(err)
	}
	status := http.StatusCreated
	got, subscription := testPush(t, h, &status)
	desk := open(t, url, "one", "Desk", testCode)
	phone := open(t, url, "two", "Phone", testCode)
	phone.do(map[string]any{"action": "push", "push": subscription})
	phone.until("push on", func(m map[string]any) bool { return m["type"] == "push" && m["on"] == true })
	desk.lists("Phone", true)
	announce := func(text string, voice []byte) {
		t.Helper()
		desk.do(map[string]any{"action": "announce", "peer": "Phone", "text": text, "voice": voice})
		desk.until("delivery", func(m map[string]any) bool { return m["text"] == "Delivered to Phone." })
	}
	heard := func(text string) map[string]any {
		t.Helper()
		return phone.until("broadcast "+text, func(m map[string]any) bool { return m["type"] == "announcement" && m["text"] == text })
	}
	announce("in view", nil)
	phone.do(map[string]any{"action": "received", "id": heard("in view")["id"]})
	phone.do(map[string]any{"action": "hidden", "hidden": true})
	time.Sleep(100 * time.Millisecond)
	if len(got) != 0 {
		t.Error("notified about a broadcast that was in view")
	}
	announce("in the background", nil)
	if r := waitPush(t, got); r.ttl != "3600" {
		t.Errorf("notification lives %s s", r.ttl)
	}
	heard("in the background") // never confirmed, as if the phone had gone to sleep
	phone.Close()
	time.Sleep(200 * time.Millisecond)
	announce("closed", make([]byte, maxVoice))
	waitPush(t, got)

	phone = open(t, url, "two", "Phone", testCode)
	phone.do(map[string]any{"action": "received", "id": heard("in the background")["id"]})
	m := heard("closed")
	if m["from"] != "Desk" || len(m["voice"].(string)) < maxVoice {
		t.Error("the recording did not arrive")
	}
	phone.do(map[string]any{"action": "received", "id": m["id"]})
	time.Sleep(100 * time.Millisecond)
	for _, b := range h.all() {
		b.mu.Lock()
		if len(b.waiting) != 0 {
			t.Errorf("%d broadcasts still waiting", len(b.waiting))
		}
		b.mu.Unlock()
	}
}

func TestBroadcastWhileClosing(t *testing.T) {
	h, url := testHub(t, config{AccessCode: testCode, Channel: "home"})
	if err := h.loadPush(""); err != nil {
		t.Fatal(err)
	}
	status := http.StatusCreated
	got, subscription := testPush(t, h, &status)
	desk := open(t, url, "one", "Desk", testCode)
	phone := open(t, url, "two", "Phone", testCode)
	phone.do(map[string]any{"action": "push", "push": subscription})
	phone.until("push on", func(m map[string]any) bool { return m["type"] == "push" && m["on"] == true })
	desk.lists("Phone", true)
	for _, text := range []string{"received", "too late"} {
		desk.do(map[string]any{"action": "announce", "peer": "Phone", "text": text})
		desk.until("delivery", func(m map[string]any) bool { return m["text"] == "Delivered to Phone." })
		m := phone.until("broadcast", func(m map[string]any) bool { return m["type"] == "announcement" && m["text"] == text })
		if text == "received" {
			phone.do(map[string]any{"action": "received", "id": m["id"]})
		}
	}
	time.Sleep(100 * time.Millisecond)
	if len(got) != 0 {
		t.Error("notified while the page was in view")
	}
	phone.Close()
	waitPush(t, got)
	time.Sleep(200 * time.Millisecond)
	if len(got) != 0 {
		t.Error("also notified about a broadcast that was received")
	}
}

func TestMissedWithoutNotifications(t *testing.T) {
	_, url := testHub(t, config{AccessCode: testCode})
	desk := open(t, url, "one", "Desk", testCode)
	phone := open(t, url, "two", "Phone", testCode)
	desk.lists("Phone", true)
	desk.do(map[string]any{"action": "dial", "peer": "Phone"})
	phone.phase("incoming")
	desk.do(map[string]any{"action": "hangup", "id": desk.phase("ringing")})
	phone.missed(1)
	phone.Close()
	desk.lists("Phone", false)
	open(t, url, "two", "Phone", testCode).missed(1) // kept across a reload
}

func TestAllowedPush(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://web.push.apple.com/abc":                       true,
		"https://fcm.googleapis.com/fcm/send/abc":              true,
		"https://updates.push.services.mozilla.com/wpush/v2/a": true,
		"http://fcm.googleapis.com/x":                          false,
		"https://fcm.googleapis.com:8443/x":                    false,
		"https://fcm.googleapis.com.example.com/x":             false,
		"https://fcm.googleapis.com@192.0.2.1/x":               false,
		"https://192.0.2.1/x":                                  false,
	} {
		if got := allowedPush(endpoint); got != want {
			t.Errorf("allowedPush(%q) = %v", endpoint, got)
		}
	}
}
