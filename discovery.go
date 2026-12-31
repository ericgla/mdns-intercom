package main

import (
	"context"
	"log"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/libp2p/zeroconf/v2"
)

// discover finds the other rooms and remembers them for choosing names.
func (b *bridge) discover(ctx context.Context) []peer {
	peers := b.browse(ctx)
	if ctx.Err() == nil {
		b.mu.Lock()
		b.rooms = peers
		b.mu.Unlock()
	}
	return peers
}

func (b *bridge) browse(ctx context.Context) []peer {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	found := make(map[string]peer)
	entries := make(chan *zeroconf.ServiceEntry, 16)
	done := make(chan error, 1)
	go func() { done <- zeroconf.Browse(ctx, service, domain, entries) }()
	for entries != nil {
		select {
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				log.Printf("mDNS discovery: %v", err)
			}
			// On error before browsing starts, the library leaves entries open.
			for len(entries) > 0 {
				b.addDiscovered(found, <-entries)
			}
			entries = nil
		case entry, ok := <-entries:
			if !ok {
				entries = nil
				continue
			}
			b.addDiscovered(found, entry)
		}
	}
	for _, p := range b.config.Peers {
		found[strings.ToLower(p.Name)] = p
	}
	if len(found) == 0 {
		return []peer{}
	}
	return slices.SortedFunc(maps.Values(found), func(a, b peer) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func (b *bridge) addDiscovered(found map[string]peer, entry *zeroconf.ServiceEntry) {
	p := peer{Name: entry.Instance, Port: entry.Port}
	for _, field := range entry.Text {
		if name, ok := strings.CutPrefix(field, "name="); ok {
			p.Name = name
		}
	}
	if !validName(p.Name) || p.Port < 1 || p.Port > 65535 {
		return
	}
	for _, addresses := range [][]net.IP{entry.AddrIPv4, entry.AddrIPv6} {
		for _, ip := range addresses {
			if ip.IsGlobalUnicast() && (ip.String() != b.config.LANIP || p.Port != b.config.LANPort) {
				p.IP = ip.String()
				found[strings.ToLower(p.Name)] = p
				return
			}
		}
	}
}
