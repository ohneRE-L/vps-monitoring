package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"

	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/shared"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type clientConn struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
}

// ClientHub manages connected SPA WebSocket browsers.
type ClientHub struct {
	mu      sync.RWMutex
	clients map[*websocket.Conn]*clientConn
}

func NewClientHub() *ClientHub {
	return &ClientHub{
		clients: make(map[*websocket.Conn]*clientConn),
	}
}

func (h *ClientHub) HandleWS(jwtSecret string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("token")
		if _, err := auth.ParseToken(jwtSecret, tok); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		cc := &clientConn{conn: conn}
		h.mu.Lock()
		h.clients[conn] = cc
		h.mu.Unlock()

		defer func() {
			h.mu.Lock()
			delete(h.clients, conn)
			h.mu.Unlock()
			conn.Close()
		}()

		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}
}

func (h *ClientHub) Broadcast(env shared.Envelope) {
	data, err := json.Marshal(env)
	if err != nil {
		return
	}
	h.mu.RLock()
	conns := make([]*clientConn, 0, len(h.clients))
	for _, cc := range h.clients {
		conns = append(conns, cc)
	}
	h.mu.RUnlock()

	for _, cc := range conns {
		cc.writeMu.Lock()
		_ = cc.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err := cc.conn.WriteMessage(websocket.TextMessage, data)
		cc.writeMu.Unlock()
		if err != nil {
			h.mu.Lock()
			delete(h.clients, cc.conn)
			h.mu.Unlock()
			cc.conn.Close()
		}
	}
}

type agentConn struct {
	serverID int
	agentUID string
	conn     *websocket.Conn
	writeMu  sync.Mutex
}

func (ac *agentConn) writeJSON(env shared.Envelope) error {
	ac.writeMu.Lock()
	defer ac.writeMu.Unlock()
	_ = ac.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return ac.conn.WriteJSON(env)
}

// AlertCallback is invoked when telemetry crosses a threshold.
type AlertCallback func(ctx context.Context, serverID int, serverName, rule string, severity string, val, thresh float64, msg string)

// AgentHub manages connected resident Go agents.
type AgentHub struct {
	pool      *pgxpool.Pool
	clients   *ClientHub
	onAlert   AlertCallback
	mu        sync.RWMutex
	agents    map[int]*agentConn // serverID -> conn
	pendingMu sync.Mutex
	pending   map[string]chan shared.Envelope
	latestMu  sync.RWMutex
	latest    map[int]shared.TelemetryPayload
}

func NewAgentHub(pool *pgxpool.Pool, clients *ClientHub, onAlert AlertCallback) *AgentHub {
	return &AgentHub{
		pool:    pool,
		clients: clients,
		onAlert: onAlert,
		agents:  make(map[int]*agentConn),
		pending: make(map[string]chan shared.Envelope),
		latest:  make(map[int]shared.TelemetryPayload),
	}
}

func (h *AgentHub) LatestTelemetry(serverID int) (shared.TelemetryPayload, bool) {
	h.latestMu.RLock()
	defer h.latestMu.RUnlock()
	p, ok := h.latest[serverID]
	return p, ok
}

func (h *AgentHub) IsConnected(serverID int) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[serverID]
	return ok
}

// SendRequest sends a synchronous request to an agent and waits for its correlated ResponseID.
func (h *AgentHub) SendRequest(ctx context.Context, serverID int, env shared.Envelope, timeout time.Duration) (shared.Envelope, error) {
	h.mu.RLock()
	ac, ok := h.agents[serverID]
	h.mu.RUnlock()
	if !ok {
		return shared.Envelope{}, fmt.Errorf("agent for server %d is offline", serverID)
	}

	reqID := fmt.Sprintf("%d-%d", serverID, time.Now().UnixNano())
	env.RequestID = reqID
	ch := make(chan shared.Envelope, 1)

	h.pendingMu.Lock()
	h.pending[reqID] = ch
	h.pendingMu.Unlock()

	defer func() {
		h.pendingMu.Lock()
		delete(h.pending, reqID)
		h.pendingMu.Unlock()
	}()

	if err := ac.writeJSON(env); err != nil {
		return shared.Envelope{}, err
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-time.After(timeout):
		return shared.Envelope{}, fmt.Errorf("agent request timed out after %s", timeout)
	case <-ctx.Done():
		return shared.Envelope{}, ctx.Err()
	}
}

// SendOneWay sends an asynchronous directive (e.g., p2p_send) to an agent.
func (h *AgentHub) SendOneWay(serverID int, env shared.Envelope) error {
	h.mu.RLock()
	ac, ok := h.agents[serverID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("agent for server %d is offline", serverID)
	}
	return ac.writeJSON(env)
}

func (h *AgentHub) HandleWS() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid := r.Header.Get("X-Agent-UID")
		tok := r.Header.Get("X-Agent-Token")
		if uid == "" || tok == "" {
			http.Error(w, "missing agent credentials", http.StatusUnauthorized)
			return
		}

		var serverID int
		var serverName, storedHash string
		err := h.pool.QueryRow(r.Context(), `
			SELECT a.server_id, s.name, a.token_hash
			FROM agents a
			JOIN servers s ON s.id = a.server_id
			WHERE a.agent_uid = $1
		`, uid).Scan(&serverID, &serverName, &storedHash)
		if err != nil || storedHash != db.HashToken(tok) {
			http.Error(w, "invalid agent credentials", http.StatusUnauthorized)
			return
		}

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}

		ac := &agentConn{serverID: serverID, agentUID: uid, conn: conn}
		h.mu.Lock()
		if old, exists := h.agents[serverID]; exists {
			old.conn.Close()
		}
		h.agents[serverID] = ac
		h.mu.Unlock()

		var prevLastSeen *time.Time
		_ = h.pool.QueryRow(context.Background(), `SELECT last_seen_at FROM agents WHERE server_id = $1`, serverID).Scan(&prevLastSeen)

		_, _ = h.pool.Exec(context.Background(), `
			UPDATE agents SET is_connected = TRUE, last_seen_at = NOW() WHERE server_id = $1
		`, serverID)
		_, _ = h.pool.Exec(context.Background(), `
			UPDATE servers SET status = 'online', updated_at = NOW() WHERE id = $1
		`, serverID)

		if prevLastSeen != nil && h.onAlert != nil {
			_, _ = h.pool.Exec(context.Background(), `
				UPDATE alerts SET status = 'resolved', resolved_at = NOW()
				WHERE server_id = $1 AND rule_name = 'agent_offline' AND status = 'active'
			`, serverID)
			h.onAlert(context.Background(), serverID, serverName, "agent_online", "info", 1, 1,
				fmt.Sprintf("%s: сервер восстановил работоспособность", serverName))
		}

		h.clients.Broadcast(shared.Envelope{
			Type:    shared.MsgServerStatus,
			Payload: map[string]any{"server_id": serverID, "status": "online"},
		})

		log.Printf("[ws] agent connected: uid=%s server=%s (id=%d)", uid, serverName, serverID)

		defer func() {
			wasActive := false
			h.mu.Lock()
			if cur, ok := h.agents[serverID]; ok && cur == ac {
				delete(h.agents, serverID)
				wasActive = true
			}
			h.mu.Unlock()
			conn.Close()

			if !wasActive {
				return
			}

			_, _ = h.pool.Exec(context.Background(), `
				UPDATE agents SET is_connected = FALSE WHERE server_id = $1
			`, serverID)
			_, _ = h.pool.Exec(context.Background(), `
				UPDATE servers SET status = 'offline', updated_at = NOW() WHERE id = $1
			`, serverID)

			if h.onAlert != nil {
				h.onAlert(context.Background(), serverID, serverName, "agent_offline", "critical", 0, 1,
					fmt.Sprintf("%s: отключился агент (потеря связи с узлом)", serverName))
			}

			h.clients.Broadcast(shared.Envelope{
				Type:    shared.MsgServerStatus,
				Payload: map[string]any{"server_id": serverID, "status": "offline"},
			})
			log.Printf("[ws] agent disconnected: uid=%s server=%s", uid, serverName)
		}()

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env shared.Envelope
			if err := json.Unmarshal(raw, &env); err != nil {
				continue
			}

			// Correlated response
			if env.RequestID != "" {
				h.pendingMu.Lock()
				ch, exists := h.pending[env.RequestID]
				h.pendingMu.Unlock()
				if exists {
					select {
					case ch <- env:
					default:
					}
					continue
				}
			}

			h.handleAgentMessage(context.Background(), serverID, serverName, env)
		}
	}
}

func (h *AgentHub) handleAgentMessage(ctx context.Context, serverID int, serverName string, env shared.Envelope) {
	b, _ := json.Marshal(env.Payload)

	switch env.Type {
	case shared.MsgAgentHello:
		var hello shared.AgentHello
		if err := json.Unmarshal(b, &hello); err != nil {
			return
		}
		_, _ = h.pool.Exec(ctx, `
			UPDATE servers SET hostname = $2, os_name = $3, os_version = $4, updated_at = NOW()
			WHERE id = $1
		`, serverID, hello.Hostname, hello.OSName, hello.OSVersion)
		_, _ = h.pool.Exec(ctx, `
			UPDATE agents SET version = $2, cpu_cores = $3, mem_total_mb = $4, last_seen_at = NOW()
			WHERE server_id = $1
		`, serverID, hello.Version, hello.CPUCores, hello.MemTotalMB)

	case shared.MsgTelemetry:
		var t shared.TelemetryPayload
		if err := json.Unmarshal(b, &t); err != nil {
			return
		}
		t.ServerID = serverID
		if t.Timestamp.IsZero() {
			t.Timestamp = time.Now().UTC()
		}

		h.latestMu.Lock()
		h.latest[serverID] = t
		h.latestMu.Unlock()

		status := "online"
		if t.CPUPercent > 90 || t.MemPercent > 90 || t.DiskPercent > 90 {
			status = "warning"
		}

		_, _ = h.pool.Exec(ctx, `
			INSERT INTO metrics (
				server_id, cpu_percent, load_avg_1, load_avg_5, load_avg_15,
				mem_used_mb, mem_total_mb, mem_percent, swap_used_mb, swap_total_mb,
				disk_used_gb, disk_total_gb, disk_percent, disk_read_mbps, disk_write_mbps,
				net_rx_mbps, net_tx_mbps, net_rx_packets, net_tx_packets, process_count, uptime_sec, recorded_at
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22)
		`, serverID, t.CPUPercent, t.LoadAvg1, t.LoadAvg5, t.LoadAvg15,
			t.MemUsedMB, t.MemTotalMB, t.MemPercent, t.SwapUsedMB, t.SwapTotalMB,
			t.DiskUsedGB, t.DiskTotalGB, t.DiskPercent, t.DiskReadMBps, t.DiskWriteMBps,
			t.NetRxMBps, t.NetTxMBps, int64(t.NetRxPackets), int64(t.NetTxPackets), t.ProcessCount, int64(t.UptimeSec), t.Timestamp)

		_, _ = h.pool.Exec(ctx, `UPDATE servers SET status = $2, uptime_sec = $3, updated_at = NOW() WHERE id = $1`, serverID, status, int64(t.UptimeSec))
		_, _ = h.pool.Exec(ctx, `UPDATE agents SET last_seen_at = NOW() WHERE server_id = $1`, serverID)

		h.clients.Broadcast(shared.Envelope{
			Type:    shared.MsgLiveTelemetry,
			Payload: t,
		})

		if h.onAlert != nil {
			if t.CPUPercent > 90 {
				h.onAlert(ctx, serverID, serverName, "high_cpu", "warning", t.CPUPercent, 90,
					fmt.Sprintf("%s: высокая загрузка CPU (%.1f%% > 90%%)", serverName, t.CPUPercent))
			}
			if t.MemPercent > 90 {
				h.onAlert(ctx, serverID, serverName, "high_ram", "warning", t.MemPercent, 90,
					fmt.Sprintf("%s: высокое потребление RAM (%.1f%% > 90%%)", serverName, t.MemPercent))
			}
			if t.DiskPercent > 90 {
				h.onAlert(ctx, serverID, serverName, "low_disk", "critical", t.DiskPercent, 90,
					fmt.Sprintf("%s: мало места на диске (занято %.1f%% > 90%%)", serverName, t.DiskPercent))
			}
		}

	case shared.MsgP2PStatus:
		var st shared.P2PStatusUpdate
		if err := json.Unmarshal(b, &st); err != nil {
			return
		}
		if st.Status == "completed" {
			_, _ = h.pool.Exec(ctx, `
				UPDATE file_transfers SET status = 'completed', file_size = $2, sha256 = $3, completed_at = NOW()
				WHERE id = $1
			`, st.TransferID, st.FileSize, st.SHA256)
		} else if st.Status == "failed" {
			_, _ = h.pool.Exec(ctx, `
				UPDATE file_transfers SET status = 'failed', error_message = $2, completed_at = NOW()
				WHERE id = $1
			`, st.TransferID, st.Error)
		} else {
			_, _ = h.pool.Exec(ctx, `
				UPDATE file_transfers SET status = $2, file_size = $3, sha256 = $4 WHERE id = $1
			`, st.TransferID, st.Status, st.FileSize, st.SHA256)
		}
	}
}
