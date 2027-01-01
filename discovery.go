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

func (h *hub) browseMDNS(ctx context.Context) []peer {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	found := make(map[string]peer)
	entries := make(chan *zeroconf.ServiceEntry, 16)
	done := make(chan error, 1)
	var options []zeroconf.ClientOption
	if len(h.ifaces) != 0 {
		options = append(options, zeroconf.SelectIfaces(h.ifaces))
	}
	go func() { done <- zeroconf.Browse(ctx, service, domain, entries, options...) }()
	for entries != nil {
		select {
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				log.Printf("mDNS discovery: %v", err)
			}
			// On error before browsing starts, the library leaves entries open.
			for len(entries) > 0 {
				h.addDiscovered(found, <-entries)
			}
			entries = nil
		case entry, ok := <-entries:
			if !ok {
				entries = nil
				continue
			}
			h.addDiscovered(found, entry)
		}
	}
	for _, p := range h.config.Peers {
		found[strings.ToLower(p.Name)] = p
	}
	if len(found) == 0 {
		return []peer{}
	}
	return slices.SortedFunc(maps.Values(found), func(a, b peer) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

func (h *hub) addDiscovered(found map[string]peer, entry *zeroconf.ServiceEntry) {
	p := peer{Name: entry.Instance, Port: entry.Port}
	for _, field := range entry.Text {
		if name, ok := strings.CutPrefix(field, "name="); ok {
			p.Name = name
		}
		if field == browserRecord {
			p.Browser = true
		}
	}
	if !validName(p.Name) || p.Port < 1 || p.Port > 65535 {
		return
	}
	for _, addresses := range [][]net.IP{entry.AddrIPv4, entry.AddrIPv6} {
		for _, ip := range addresses {
			if ip.IsGlobalUnicast() {
				p.IP = ip.String()
				found[strings.ToLower(p.Name)] = p
				return
			}
		}
	}
}
