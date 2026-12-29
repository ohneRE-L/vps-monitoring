package main

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

func TestTrafficLinuxHeaders(t *testing.T) {
	m := newTrafficMeter()
	now := time.Now()
	m.ready(now)
	v4 := netip.MustParseAddr("192.0.2.2")
	v6 := netip.MustParseAddr("2001:db8::1")
	ip := make([]byte, 20)
	ip[0], ip[9] = 0x45, 6
	copy(ip[16:], v4.AsSlice())
	binary.BigEndian.PutUint16(ip[2:], 700)
	m.linuxSend(now, ip)
	ip6 := make([]byte, 40)
	ip6[0], ip6[6] = 0x60, 17
	binary.BigEndian.PutUint16(ip6[4:], 1000)
	copy(ip6[24:], v6.AsSlice())
	m.linuxSend(now, ip6)
	m.linuxSend(now, ip6[:20])
	m.linuxSend(now, ip[:16])
	s := m.snapshot(now, time.Minute)
	if len(s.Destinations) != 2 || s.TotalBytes != 1740 || s.Destinations[0].IP != v6.String() ||
		s.Destinations[0].UDP != 1040 || s.Destinations[1].IP != v4.String() || s.Destinations[1].TCP != 700 {
		t.Fatal(s)
	}
}
