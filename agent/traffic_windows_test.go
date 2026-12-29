package main

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"
)

func TestTrafficWindowsEvents(t *testing.T) {
	m := newTrafficMeter()
	now := time.Now()
	m.ready(now)
	data := make([]byte, 48)
	binary.LittleEndian.PutUint32(data[4:8], 345)
	addr := netip.MustParseAddr("2001:db8::8")
	copy(data[8:], addr.AsSlice())
	m.windowsSend(now, 26, data)
	m.windowsSend(now, 58, data)
	m.windowsSend(now, 27, data) // receive
	m.windowsSend(now, 26, data[:21])
	ip := netip.MustParseAddr("192.0.2.5")
	copy(data[8:], ip.AsSlice())
	m.windowsSend(now, 10, data)
	m.windowsSend(now, 11, data) // receive
	m.windowsSend(now, 42, data[:8])
	s := m.snapshot(now, time.Minute)
	if len(s.Destinations) != 2 || s.TotalBytes != 3*345 || s.Destinations[0].IP != addr.String() ||
		s.Destinations[0].UDP != 345 || s.Destinations[1].IP != ip.String() || s.Destinations[1].TCP != 345 {
		t.Fatal(s)
	}
}
