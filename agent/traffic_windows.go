package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"time"

	"github.com/SEKOIA-IO/etw"
	"golang.org/x/sys/windows"
)

const trafficSession = "InfraPulse-Outbound"

// Microsoft-Windows-Kernel-Network send events start with PID, byte count,
// destination and source. No payload bytes are part of these events.
func (m *trafficMeter) windowsSend(now time.Time, id uint16, data []byte) {
	var addr netip.Addr
	switch id {
	case 10, 42:
		if len(data) < 12 {
			return
		}
		addr = netip.AddrFrom4([4]byte(data[8:12]))
	case 26, 58:
		if len(data) < 24 {
			return
		}
		addr = netip.AddrFrom16([16]byte(data[8:24]))
	default:
		return
	}
	proto := byte(6)
	if id == 42 || id == 58 {
		proto = 17
	}
	m.record(now, addr, proto, uint64(binary.LittleEndian.Uint32(data[4:8])))
}

func (m *trafficMeter) observe(ctx context.Context) error {
	provider, err := windows.GUIDFromString("{7dd42a49-5329-4832-8dfd-43d979153a88}")
	if err != nil {
		return err
	}
	// Keep an exclusive marker while the trace is live. A forced termination
	// releases the handle, allowing the next agent to reclaim its own trace.
	name, _ := windows.UTF16PtrFromString("Global\\" + trafficSession)
	lock, err := windows.CreateMutex(nil, false, name)
	if lock != 0 {
		defer windows.CloseHandle(lock)
	}
	if err != nil {
		return err
	}
	session, err := etw.NewSession(etw.WithName(trafficSession))
	var exists etw.ExistsError
	if errors.As(err, &exists) {
		if err = etw.KillSession(trafficSession); err != nil {
			return err
		}
		session, err = etw.NewSession(etw.WithName(trafficSession))
	}
	if err != nil {
		return err
	}
	events := etw.EventIdFilter{PositiveFilter: true, EventIds: []uint16{10, 26, 42, 58}}
	err = session.AddProvider(provider, etw.WithFilter(events))
	// Some 32-bit ETW stacks reject the native ID filter. The callback
	// enforces the same send-only allowlist on both paths.
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		err = session.AddProvider(provider)
	}
	if err != nil {
		session.Close()
		return err
	}
	m.ready(time.Now())
	done := make(chan error, 1)
	go func() {
		done <- session.Process(func(e *etw.Event) {
			if e.Header.ProviderID == provider {
				m.windowsSend(time.Now(), e.Header.ID, e.UserData())
			}
		})
	}()
	ticker := time.NewTicker(slotDuration)
	defer ticker.Stop()
	var lost uint64
	for {
		select {
		case <-ctx.Done():
			err := session.Close()
			<-done
			return err
		case err := <-done:
			session.Close()
			return err
		case now := <-ticker.C:
			var delta uint64
			if stats, err := session.Stat(); err == nil {
				if stats.LostEvents >= lost {
					delta = stats.LostEvents - lost
				}
				lost = stats.LostEvents
			}
			m.tick(now, delta)
		}
	}
}

// start.ps1 asks the agent to stop cleanly before resorting to Stop-Process.
// That gives the real-time ETW session time to release its system resources.
func init() {
	watchLauncher = func(ctx context.Context, stop context.CancelFunc) {
		name, _ := windows.UTF16PtrFromString(fmt.Sprintf("Local\\InfraPulse-Stop-%d", os.Getpid()))
		event, err := windows.CreateEvent(nil, 0, 0, name)
		if event != 0 {
			defer windows.CloseHandle(event)
		}
		if err != nil {
			return
		}
		for ctx.Err() == nil {
			result, err := windows.WaitForSingleObject(event, 500)
			if err != nil {
				return
			}
			if result == windows.WAIT_OBJECT_0 {
				stop()
				return
			}
		}
	}
}
