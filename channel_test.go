package main

import (
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestBrowserChannel(t *testing.T) {
	const code = "test-access-code-1234"
	h, url := testHub(t, config{AccessCode: code, Channel: "home"})
	open := func(channel string) (*websocket.Conn, func(string) map[string]any) {
		t.Helper()
		s, _, err := websocket.DefaultDialer.Dial(url, nil)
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
		_ = s.WriteJSON(map[string]any{"action": "hello", "code": code, "channel": channel})
		expect("ready")
		// A reply to any command proves the browser is registered.
		_ = s.WriteJSON(map[string]string{"action": "rename", "name": "Den"})
		expect("name")
		return s, expect
	}

	s, expect := open("")
	b := onlyBridge(t, h)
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
	b.call = &call{phase: "active", cancel: func() {}}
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
	defer second.Close()
	channels := map[string]int{}
	for _, other := range h.all() {
		channels[other.currentChannel()]++
	}
	if len(channels) != 2 || channels["19"] != 1 || channels["kids"] != 1 || h.config.Channel != "home" {
		t.Errorf("channels in use: %v", channels)
	}
}

func TestBrowsersOnOtherChannelsAreHidden(t *testing.T) {
	_, url := testHub(t, config{AccessCode: testCode, Channel: "home"}, peer{Name: "Kitchen", IP: "192.0.2.5", Port: 80})
	den := open(t, url, "den", "Den", testCode)
	den.lists("Kitchen", true)
	// Naming the default channel is the same as leaving it blank.
	attic := openWith(t, url, map[string]any{"action": "hello", "code": testCode, "browser": "attic", "name": "Attic", "channel": "home"})
	den.lists("Attic", true)
	attic.lists("Den", true)

	attic.do(map[string]any{"action": "channel", "channel": "kids"})
	den.lists("Attic", false)
	attic.lists("Den", false)
	attic.do(map[string]any{"action": "refresh"})
	attic.lists("Kitchen", true) // does not say which channel it is on

	// A hidden browser still has its name.
	den.do(map[string]any{"action": "rename", "name": "Attic"})
	if m := den.until("a name", func(m map[string]any) bool { return m["type"] == "name" }); m["name"] != "Attic 2" {
		t.Errorf("renamed to %v, want Attic 2", m["name"])
	}
	attic.do(map[string]any{"action": "channel", "channel": ""})
	den.lists("Attic", true)
	attic.lists("Attic 2", true)
}

func TestDeviceOnOtherChannelIsMarked(t *testing.T) {
	b := &bridge{config: config{Channel: "home"}}
	marked := func() bool {
		peers := []peer{{Name: "Office"}, {Name: "Kitchen"}}
		b.markOtherChannel(peers)
		if peers[1].OtherChannel {
			t.Error("Kitchen is marked")
		}
		return peers[0].OtherChannel
	}
	b.noteDelivery("Office", "old", errOtherChannel)
	if marked() {
		t.Error("marked for a channel no longer in use")
	}
	b.noteDelivery("Office", "home", errOtherChannel)
	if !marked() {
		t.Error("not marked after refusing")
	}
	b.noteDelivery("Office", "home", nil)
	if marked() {
		t.Error("still marked after a delivery")
	}
	b.noteDelivery("Office", "home", errOtherChannel)
	b.refused["Office"] = time.Now().Add(-otherChannelFor)
	if marked() {
		t.Error("still marked after an hour")
	}
}
