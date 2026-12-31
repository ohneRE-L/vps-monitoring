package ws

import "testing"

func TestNodeStatus(t *testing.T) {
	for _, tc := range []struct {
		name              string
		connected, failed bool
		want              string
	}{
		{"disconnected takes precedence", false, true, "offline"},
		{"check or resource warning", true, true, "warning"},
		{"healthy", true, false, "online"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := nodeStatus(tc.connected, tc.failed); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
