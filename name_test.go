package main

import (
	"context"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestRoomName(t *testing.T) {
	for _, name := range []string{"Sam's Phone", "  Büro 2 ", strings.Repeat("a", 40)} {
		if got, err := roomName(name); err != nil || got != strings.TrimSpace(name) {
			t.Errorf("roomName(%q) = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"", " ", "a.b", `a\b`, "a\nb", "a\x1bb", strings.Repeat("a", 41), strings.Repeat("ü", 32)} {
		if got, err := roomName(name); err == nil {
			t.Errorf("roomName(%q) accepted as %q", name, got)
		}
	}
}

func TestBrowserDeviceName(t *testing.T) {
	const code = "test-access-code-1234"
	h, url := testHub(t, config{AccessCode: code, Peers: []peer{{Name: "Kitchen", IP: "192.0.2.1", Port: 8181}}}, peer{Name: "Kitchen"}, peer{Name: "iPhone"})
	h.discover(context.Background(), nil)
	s, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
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
	_ = s.WriteJSON(map[string]string{"action": "hello", "code": code, "name": "Office PC", "device": "iPhone"})
	m := expect("ready")
	b := onlyBridge(t, h)
	if m["name"] != "Office PC" || b.currentName() != "Office PC" {
		t.Fatalf("hello name not applied: %v", m)
	}
	for _, tc := range []struct{ request, name, saved string }{
		{" Sam's Phone ", "Sam's Phone", "Sam's Phone"},
		{"kitchen", "kitchen 2", "kitchen"},
		{"a.b", "", ""},
		{"", "iPhone 2", ""},
	} {
		before := b.currentName()
		_ = s.WriteJSON(map[string]string{"action": "rename", "name": tc.request})
		m := expect("name")
		if tc.name == "" {
			if m["error"] == nil || b.currentName() != before {
				t.Errorf("rename %q was not rejected: %v", tc.request, m)
			}
		} else if m["name"] != tc.name || m["saved"] != tc.saved || b.currentName() != tc.name {
			t.Errorf("rename %q: %v", tc.request, m)
		}
	}
}

func TestUniqueName(t *testing.T) {
	rooms := []peer{{Name: "iPhone"}, {Name: "IPHONE 2"}, {Name: strings.Repeat("a", 40)}, {Name: strings.Repeat("ü", 31)}}
	for name, want := range map[string]string{
		"Mac":                   "Mac",
		"iphone":                "iphone 3",
		strings.Repeat("a", 40): strings.Repeat("a", 38) + " 2",
		strings.Repeat("ü", 31): strings.Repeat("ü", 30) + " 2",
	} {
		if got := uniqueName(name, rooms); got != want || !validName(got) {
			t.Errorf("uniqueName(%q) = %q, want %q", name, got, want)
		}
	}
}
