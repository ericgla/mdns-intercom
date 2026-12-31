package main

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"testing"
)

func TestAnnouncementWireSignature(t *testing.T) {
	headers := make(http.Header)
	headers.Set(announceFrom, "Kitchen")
	headers.Set(announceText, "Dinner%27s+ready")
	got := signature("sample house", "1735689600", "00112233445566778899aabb",
		"POST", "/announce", headers, []byte{0x01, 0x80})
	const want = "684e7f8d4ffef68d3586fb7386a069e5d22945506633a14d53eba6a058d8610c"
	if hex.EncodeToString(got) != want {
		t.Fatalf("signature %x, want %s", got, want)
	}
}

func TestReadIntercomVoice(t *testing.T) {
	wire := append([]byte{'S', 0x02, 0x80}, make([]byte, 640)...)
	kind, voice, err := readMessage(bytes.NewReader(wire))
	if err != nil || kind != 'S' || len(voice) != 640 {
		t.Fatalf("got type %q and %d bytes, error %v", kind, len(voice), err)
	}
	if _, _, err := readMessage(bytes.NewReader([]byte{'S', 0x02, 0x81})); err == nil {
		t.Fatal("accepted a voice frame longer than the firmware frame limit")
	}
}
