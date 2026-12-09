package main

import (
	"testing"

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
