package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"
)

// A cooked socket strips the link layer. Restrict it in the kernel to
// PACKET_OUTGOING and return only the fixed IP header, even for large sends.
// The byte count comes from the IP length field, not the truncated read.
func outgoingHeaders(fd int) error {
	const ancillary = 0xfffff000 // SKF_AD_OFF in linux/filter.h
	const load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	const equal = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	filter := []unix.SockFilter{
		{Code: load, K: ancillary + 4}, // SKF_AD_PKTTYPE
		{Code: equal, K: unix.PACKET_OUTGOING, Jf: 5},
		{Code: load, K: ancillary}, // SKF_AD_PROTOCOL
		{Code: equal, K: unix.ETH_P_IP, Jt: 1},
		{Code: equal, K: unix.ETH_P_IPV6, Jt: 1, Jf: 2},
		{Code: unix.BPF_RET | unix.BPF_K, K: 20},
		{Code: unix.BPF_RET | unix.BPF_K, K: 40},
		{Code: unix.BPF_RET | unix.BPF_K, K: 0},
	}
	return unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER,
		&unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]})
}

func (m *trafficMeter) linuxSend(now time.Time, header []byte) {
	switch {
	case len(header) == 20 && header[0]>>4 == 4:
		size := binary.BigEndian.Uint16(header[2:4])
		if size < 20 {
			return
		}
		addr := netip.AddrFrom4([4]byte(header[16:20]))
		m.record(now, addr, header[9], uint64(size))
	case len(header) == 40 && header[0]>>4 == 6:
		size := uint64(binary.BigEndian.Uint16(header[4:6])) + 40
		addr := netip.AddrFrom16([16]byte(header[24:40]))
		m.record(now, addr, header[6], size)
	}
}

func (m *trafficMeter) observe(ctx context.Context) error {
	// Protocol 0 keeps the socket inactive until the filter is installed.
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err = outgoingHeaders(fd); err != nil {
		return err
	}
	if err = unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &unix.Timeval{Usec: 500000}); err != nil {
		return err
	}
	protocol := binary.NativeEndian.Uint16([]byte{0, unix.ETH_P_ALL})
	if err = unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: protocol}); err != nil {
		return err
	}
	m.ready(time.Now())
	next := time.Now().Add(slotDuration)
	var header [40]byte
	for ctx.Err() == nil {
		n, err := unix.Read(fd, header[:])
		now := time.Now()
		if err == nil {
			m.linuxSend(now, header[:n])
		} else if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			return err
		}
		if !now.Before(next) {
			var lost uint64
			if stats, err := unix.GetsockoptTpacketStats(fd, unix.SOL_PACKET, unix.PACKET_STATISTICS); err == nil {
				lost = uint64(stats.Drops) // reset on read
			}
			m.tick(now, lost)
			next = now.Add(slotDuration)
		}
	}
	return nil
}
