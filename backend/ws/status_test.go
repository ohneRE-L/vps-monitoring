package ws

import (
	"server-monitor/shared"
	"testing"
)

func TestNodeStatus(t *testing.T) {
	for _, tc := range []struct {
		name              string
		connected, failed bool
		metrics           shared.TelemetryPayload
		want              string
	}{
		{"disconnected takes precedence", false, true, shared.TelemetryPayload{CPUPercent: 98}, "offline"},
		{"check persists across telemetry", true, true, shared.TelemetryPayload{CPUPercent: 2}, "warning"},
		{"healthy", true, false, shared.TelemetryPayload{MemPercent: 90}, "online"},
		{"resource threshold", true, false, shared.TelemetryPayload{DiskPercent: 91}, "warning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nodeStatus(tc.connected, tc.failed, tc.metrics); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
