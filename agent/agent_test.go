package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"server-monitor/shared"
)

func TestRingBufferWrapAround(t *testing.T) {
	rb := NewRingBuffer(3)
	for i := 1; i <= 5; i++ {
		rb.Push(&shared.TelemetryPayload{CPUPercent: float64(i * 10)})
	}
	if rb.Len() != 3 {
		t.Fatalf("expected len 3, got %d", rb.Len())
	}
	expected := []float64{30, 40, 50}
	for _, want := range expected {
		item, ok := rb.Pop()
		if !ok || item.CPUPercent != want {
			t.Fatalf("expected %.0f, got %v (ok=%v)", want, item, ok)
		}
	}
	if _, ok := rb.Pop(); ok {
		t.Fatal("expected empty buffer")
	}
}

func TestProtectedPathGuard(t *testing.T) {
	if !isProtectedPath("/") {
		t.Fatal("/ must be protected")
	}
	if !isProtectedPath("/etc") {
		t.Fatal("/etc must be protected")
	}
	if isProtectedPath("/var/backups/test.tar.gz") {
		t.Fatal("/var/backups/test.tar.gz should not be blocked")
	}
}

func TestAgentLimits(t *testing.T) {
	for _, interval := range []time.Duration{-time.Second, 0, 45 * time.Second} {
		client := NewAgentClient("", "", "", "", interval)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := client.Run(ctx); err == nil {
			t.Fatalf("accepted interval %s", interval)
		}
	}
	var output commandOutput
	data := bytes.Repeat([]byte("X"), 512*1024)
	if n, err := output.Write(data); err != nil || n != len(data) || output.buf.Len() != 256*1024 ||
		!strings.Contains(output.String(), "256 КиБ") {
		t.Fatal("command output did not drain with a bounded buffer")
	}
}

func TestFileReplyReservation(t *testing.T) {
	base := t.TempDir()
	t.Setenv("AGENT_FILES_DIR", base)
	client := NewAgentClient("", "", "", "", time.Second)
	for len(client.sendCh) < cap(client.sendCh) {
		client.sendCh <- shared.Envelope{Type: shared.MsgTrafficResult}
	}
	req := shared.Envelope{Type: shared.MsgFileOp, RequestID: "mkdir", Payload: shared.FileOpRequest{Op: "mkdir", Path: "new"}}
	if client.handleServerMessage(req) {
		t.Fatal("accepted operation without space for its response")
	}
	if _, err := os.Stat(filepath.Join(base, "new")); !os.IsNotExist(err) {
		t.Fatal("rejected operation modified the filesystem")
	}
	<-client.sendCh
	if !client.handleServerMessage(req) {
		t.Fatal("request rejected with one available slot")
	}
	client.reportP2P(shared.P2PStatusUpdate{TransferID: 1, Status: "completed"})
	for i := 0; i < cap(client.sendCh); i++ {
		select {
		case env := <-client.sendCh:
			if env.RequestID == req.RequestID && env.Payload.(shared.FileOpResult).OK {
				return
			}
		case <-time.After(time.Second):
			t.Fatal("file response timed out")
		}
	}
	t.Fatal("file response missing")
}

func TestFullReplyQueueKeepsOrder(t *testing.T) {
	client := NewAgentClient("", "", "", "", time.Second)
	for i := 0; i < cap(client.sendCh); i++ {
		client.sendCh <- shared.Envelope{Type: shared.MsgCommandResult, Payload: i}
	}
	client.reportP2P(shared.P2PStatusUpdate{TransferID: 71, Status: "completed"})
	for i := 0; i < cap(client.sendCh); i++ {
		if got := (<-client.sendCh).Payload; got != i {
			t.Fatalf("reply %d reordered: got %v", i, got)
		}
	}
	if client.pending[71].Status != "completed" || len(client.retryP2P) != 1 {
		t.Fatal("terminal result was not scheduled for delivery")
	}
}

func TestP2PIdleDeadline(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	conn := idleConn{Conn: left, timeout: 500 * time.Millisecond}
	go func() {
		for i := 0; i < 3; i++ {
			time.Sleep(200 * time.Millisecond)
			_, _ = right.Write([]byte{1})
		}
	}()
	buf := make([]byte, 1)
	for i := 0; i < 3; i++ {
		if _, err := conn.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Read(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected idle timeout, got %v", err)
	}
}
