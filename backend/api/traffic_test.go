package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/backend/ws"
	"server-monitor/shared"
)

func TestTrafficAccess(t *testing.T) {
	s := &Server{hub: ws.NewAgentHub(nil, nil, nil, false)}
	handler := auth.Middleware("test")(auth.RequireRoles("Administrator", "Operator")(http.HandlerFunc(s.HandleServerTraffic)))
	for _, tc := range []struct {
		role, id, period string
		code             int
	}{
		{"", "1", "", 401},
		{"Viewer", "1", "", 403},
		{"Administrator", "1", "12h", 400},
		{"Operator", "-1", "1m", 400},
		{"Operator", "1", "15m", 200},
		{"Administrator", "1", "", 200},
	} {
		req := httptest.NewRequest(http.MethodGet, "/traffic?period="+tc.period, nil)
		req.SetPathValue("id", tc.id)
		if tc.role != "" {
			token, err := auth.IssueToken("test", 1, "test", tc.role)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatalf("%+v got %d", tc, w.Code)
		}
		if w.Code == 200 && (!strings.Contains(w.Body.String(), "offline") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store")) {
			t.Fatal("missing offline state or cache protection")
		}
	}
}

func TestAgentTrafficAPI(t *testing.T) {
	pool := testPool(t)
	cfg := db.SeedConfig{Demo: true, LocalToken: db.DemoToken, HealthURL: "http://127.0.0.1:8080/api/health", Port: 8080}
	if err := db.MigrateAndSeed(context.Background(), pool, "../../migrations/001_init.sql", cfg); err != nil {
		t.Fatal(err)
	}
	hub := ws.NewAgentHub(pool, ws.NewClientHub(), nil, true)
	s := &Server{hub: hub}
	closed := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { closed <- struct{}{} }()
		hub.HandleWS()(w, r)
	}))
	defer server.Close()
	headers := http.Header{}
	headers.Set("X-Agent-UID", "vps-local-01")
	headers.Set("X-Agent-Token", db.DemoToken)
	for _, capable := range []bool{false, true} {
		if capable {
			headers.Set("X-Agent-Traffic", "1")
		}
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), headers)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		waitConnected(t, hub, true)
		req := httptest.NewRequest(http.MethodGet, "/traffic?period=1m", nil)
		req.SetPathValue("id", "1")
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() { defer close(done); s.HandleServerTraffic(w, req) }()
		if capable {
			var env shared.Envelope
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if err := conn.ReadJSON(&env); err != nil {
				t.Fatal(err)
			}
			if env.Type != shared.MsgGetTraffic || env.Payload != "1m" || env.RequestID == "" {
				t.Fatal("unexpected request")
			}
			env.Type = shared.MsgTrafficResult
			env.Payload = shared.TrafficSnapshot{Status: "ready", Seconds: 15, TotalBytes: 120, Destinations: []shared.TrafficDestination{{IP: "192.0.2.1", TCP: 120}}}
			if err := conn.WriteJSON(env); err != nil {
				t.Fatal(err)
			}
		}
		<-done
		var result shared.TrafficSnapshot
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		if capable {
			if result.Status != "ready" || len(result.Destinations) != 1 || result.Destinations[0].TCP != 120 {
				t.Fatal(result)
			}
		} else if result.Status != "upgrade" {
			t.Fatal("old agent should not be queried")
		}
		conn.Close()
		<-closed
		waitConnected(t, hub, false)
	}
}

func waitConnected(t *testing.T, hub *ws.AgentHub, connected bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if hub.IsConnected(1) == connected {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("agent connection state did not change")
}
