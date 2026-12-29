package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"server-monitor/shared"
)

func TestOutgoingTraffic(t *testing.T) {
	m := newTrafficMeter()
	start := time.Unix(1000, 0)
	m.ready(start)
	v4 := netip.MustParseAddr("192.0.2.3")
	v6 := netip.MustParseAddr("2001:db8::1")
	for _, local := range []string{"127.0.0.1", "::1", "::ffff:127.1.2.3", "0.0.0.0"} {
		m.record(start, netip.MustParseAddr(local), 6, 999)
	}
	m.record(start, v6, 6, 400)
	m.tick(start, 7)
	now := start.Add(61 * time.Second)
	m.record(now, v4, 17, 100)
	m.record(now, netip.MustParseAddr("::ffff:192.0.2.3"), 6, 200)
	m.record(now, v4, 1, 1)
	s := m.snapshot(now, time.Minute)
	if len(s.Destinations) != 1 || s.Destinations[0].TCP != 200 || s.Destinations[0].UDP != 100 ||
		s.TotalBytes != 301 || s.Dropped != 0 || s.Seconds != 56 {
		t.Fatalf("last minute %+v", s)
	}
	s = m.snapshot(now, 5*time.Minute)
	if len(s.Destinations) != 2 || s.Destinations[0].IP != v6.String() || s.TotalBytes != 701 || s.Dropped != 7 || s.Seconds != 61 {
		t.Fatalf("last five minutes %+v", s)
	}
	m.tick(start.Add(15*time.Minute), 0)
	if s = m.snapshot(start.Add(15*time.Minute), 15*time.Minute); s.TotalBytes != 301 || s.Dropped != 0 {
		t.Fatal(s)
	}
	m.tick(now.Add(15*time.Minute), 0)
	if len(m.peers) != 0 {
		t.Fatal("expired addresses retained")
	}
}

func TestTrafficBoundAndRequest(t *testing.T) {
	a := NewAgentClient("", "", "", "", time.Second)
	m := a.traffic
	start := time.Now()
	m.ready(start)
	for i := 1; i <= maxAddresses+10; i++ {
		var ip [4]byte
		binary.BigEndian.PutUint32(ip[:], uint32(i))
		m.record(start, netip.AddrFrom4(ip), 6, uint64(i))
	}
	a.handleServerMessage(shared.Envelope{Type: shared.MsgGetTraffic, Payload: "15m", RequestID: "request"})
	response := <-a.sendCh
	if response.Type != shared.MsgTrafficResult || response.RequestID != "request" {
		t.Fatal("invalid correlation")
	}
	s := response.Payload.(shared.TrafficSnapshot)
	if len(m.peers) > maxAddresses+1 || len(s.Destinations) != maxResults || s.Destinations[0].TCP != maxAddresses {
		t.Fatal("unexpected ranking or size")
	}
	total := s.RemainingBytes
	for _, d := range s.Destinations {
		total += d.Bytes()
	}
	if total != s.TotalBytes || total != (maxAddresses+10)*(maxAddresses+11)/2 {
		t.Fatal("overflow lost bytes")
	}
}

// Opt in on a host with traffic permissions. Both endpoints belong to this
// process, using an address of this machine so the loopback exclusion stays on.
func TestLocalTrafficObservation(t *testing.T) {
	if os.Getenv("TEST_LOCAL_TRAFFIC") != "1" {
		t.Skip("set TEST_LOCAL_TRAFFIC=1")
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var ip net.IP
	for _, addr := range addrs {
		if a, ok := addr.(*net.IPNet); ok && a.IP.To4() != nil && a.IP.IsPrivate() {
			ip = a.IP
			break
		}
	}
	if ip == nil {
		t.Skip("no private IPv4 address")
	}
	m := newTrafficMeter()
	stop := m.start(context.Background())
	defer stop()
	for i := 0; i < 50; i++ {
		s := m.snapshot(time.Now(), time.Minute)
		if s.Status == "ready" {
			break
		}
		if s.Status != "starting" {
			t.Fatal(s.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	addr := net.JoinHostPort(ip.String(), "0")
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	go func() {
		conn, err := tcp.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.Copy(io.Discard, conn)
		}
	}()
	conn, err := net.DialTimeout("tcp4", tcp.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 1200)
	for i := 0; i < 8; i++ {
		if _, err = udp.WriteTo(buf, udp.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		if _, err = conn.Write(buf); err != nil {
			t.Fatal(err)
		}
	}
	var tcpBytes, udpBytes uint64
	for i := 0; i < 60; i++ {
		time.Sleep(100 * time.Millisecond)
		s := m.snapshot(time.Now(), time.Minute)
		for _, d := range s.Destinations {
			if d.IP == ip.String() {
				tcpBytes, udpBytes = d.TCP, d.UDP
				if tcpBytes >= 9600 && udpBytes >= 9600 {
					t.Logf("local transfer observed TCP=%d UDP=%d", tcpBytes, udpBytes)
					return
				}
			}
		}
	}
	t.Fatalf("expected 9600 bytes each, observed TCP=%d UDP=%d", tcpBytes, udpBytes)
}
