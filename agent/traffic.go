package main

import (
	"context"
	"errors"
	"log"
	"net/netip"
	"os"
	"runtime"
	"sort"
	"sync"
	"time"

	"server-monitor/shared"
)

const (
	slotDuration = 5 * time.Second
	slotCount    = int64(15 * time.Minute / slotDuration)
	maxAddresses = 1024
	maxResults   = 100
)

type trafficVolume struct{ tcp, udp, other uint64 }

type trafficHistory struct {
	last  int64
	slots [slotCount]trafficVolume
}

// Only destination counters are retained. The invalid address is a single
// overflow bucket, so even a burst of new peers cannot grow memory unbounded.
type trafficMeter struct {
	mu      sync.Mutex
	status  string
	started time.Time
	slot    int64
	peers   map[netip.Addr]*trafficHistory
	dropped [slotCount]uint64
}

func newTrafficMeter() *trafficMeter {
	return &trafficMeter{status: "starting", peers: make(map[netip.Addr]*trafficHistory)}
}

var errTrafficUnsupported = errors.New("unsupported operating system")

func (m *trafficMeter) start(ctx context.Context) func() {
	if os.Getenv("AGENT_TRAFFIC") == "0" {
		m.status = "disabled"
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := m.observe(ctx)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.status = "error"
		if errors.Is(err, os.ErrPermission) {
			m.status = "permission"
		}
		if errors.Is(err, errTrafficUnsupported) {
			m.status = "unsupported"
		}
		clear(m.peers)
		log.Printf("[traffic] outgoing traffic monitoring unavailable: %v", err)
	}()
	return func() { cancel(); <-done }
}

func (m *trafficMeter) ready(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.started, m.status = now, "ready"
}

// Advance on receipt and on a timer so idle destinations expire too.
func (m *trafficMeter) advance(now time.Time) {
	next := int64(now.Sub(m.started) / slotDuration)
	if next <= m.slot {
		return
	}
	if next-m.slot >= slotCount {
		clear(m.peers)
		clear(m.dropped[:])
		m.slot = next
		return
	}
	for addr, h := range m.peers {
		if next-h.last >= slotCount {
			delete(m.peers, addr)
			continue
		}
		for i := m.slot + 1; i <= next; i++ {
			h.slots[i%slotCount] = trafficVolume{}
		}
	}
	for i := m.slot + 1; i <= next; i++ {
		m.dropped[i%slotCount] = 0
	}
	m.slot = next
}

func (m *trafficMeter) record(now time.Time, addr netip.Addr, proto byte, n uint64) {
	addr = addr.Unmap()
	if n == 0 || !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advance(now)
	h := m.peers[addr]
	if h == nil {
		if len(m.peers) >= maxAddresses {
			addr = netip.Addr{}
			h = m.peers[addr]
		}
		if h == nil {
			h = &trafficHistory{}
			m.peers[addr] = h
		}
	}
	h.last = m.slot
	v := &h.slots[m.slot%slotCount]
	switch proto {
	case 6:
		v.tcp += n
	case 17:
		v.udp += n
	default:
		v.other += n
	}
}

func (m *trafficMeter) tick(now time.Time, lost uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advance(now)
	m.dropped[m.slot%slotCount] += lost
}

func (m *trafficMeter) snapshot(now time.Time, window time.Duration) shared.TrafficSnapshot {
	m.mu.Lock()
	s := shared.TrafficSnapshot{Status: m.status, Platform: runtime.GOOS}
	if window < slotDuration || window > time.Duration(slotCount)*slotDuration {
		s.Status = "invalid"
	}
	if s.Status != "ready" {
		m.mu.Unlock()
		return s
	}
	m.advance(now)
	first := max(0, m.slot+1-int64(window/slotDuration))
	s.Seconds = max(1, int((now.Sub(m.started)-time.Duration(first)*slotDuration).Round(time.Second)/time.Second))
	for i := first; i <= m.slot; i++ {
		s.Dropped += m.dropped[i%slotCount]
	}
	s.Destinations = make([]shared.TrafficDestination, 0, len(m.peers))
	for addr, h := range m.peers {
		if h.last < first {
			continue
		}
		var d shared.TrafficDestination
		for i := first; i <= h.last; i++ {
			v := h.slots[i%slotCount]
			d.TCP += v.tcp
			d.UDP += v.udp
			d.Other += v.other
		}
		s.TotalBytes += d.Bytes()
		if !addr.IsValid() {
			s.RemainingBytes += d.Bytes()
			continue
		}
		d.IP = addr.String()
		s.Destinations = append(s.Destinations, d)
	}
	m.mu.Unlock()
	sort.Slice(s.Destinations, func(i, j int) bool {
		a, b := s.Destinations[i], s.Destinations[j]
		if a.Bytes() == b.Bytes() {
			return a.IP < b.IP
		}
		return a.Bytes() > b.Bytes()
	})
	if len(s.Destinations) > maxResults {
		for _, d := range s.Destinations[maxResults:] {
			s.RemainingBytes += d.Bytes()
		}
		s.Destinations = s.Destinations[:maxResults]
	}
	return s
}
