package main

import (
	"sync"

	"server-monitor/shared"
)

// RingBuffer is a fixed-capacity, non-blocking circular buffer for telemetry frames.
// When full, it overwrites the oldest entry so the agent never OOMs during network outages.
type RingBuffer struct {
	mu   sync.Mutex
	buf  []*shared.TelemetryPayload
	head int
	size int
	cap  int
}

func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = 256
	}
	return &RingBuffer{
		buf: make([]*shared.TelemetryPayload, capacity),
		cap: capacity,
	}
}

func (r *RingBuffer) Push(item *shared.TelemetryPayload) *shared.TelemetryPayload {
	r.mu.Lock()
	defer r.mu.Unlock()

	var evicted *shared.TelemetryPayload
	if r.size == r.cap {
		evicted = r.buf[r.head]
		r.buf[r.head] = item
		r.head = (r.head + 1) % r.cap
	} else {
		idx := (r.head + r.size) % r.cap
		r.buf[idx] = item
		r.size++
	}
	return evicted
}

func (r *RingBuffer) Pop() (*shared.TelemetryPayload, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.size == 0 {
		return nil, false
	}
	item := r.buf[r.head]
	r.buf[r.head] = nil
	r.head = (r.head + 1) % r.cap
	r.size--
	return item, true
}

func (r *RingBuffer) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.size
}
