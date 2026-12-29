package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/shared"
)

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

type clientConn struct {
	userID    int
	sessionID string
	conn      *websocket.Conn
	writeMu   sync.Mutex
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

func (h *ClientHub) Revoke(userID int, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for conn, cc := range h.clients {
		if cc.userID == userID && (sessionID == "" || cc.sessionID == sessionID) {
			delete(h.clients, conn)
			conn.Close()
		}
	}
}

func (h *ClientHub) HandleWS(jwtSecret string, pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("token")
		claims, err := auth.ParseToken(jwtSecret, tok)
		if err != nil || !auth.SessionActive(r.Context(), pool, claims) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		cc := &clientConn{conn: conn, userID: claims.UserID, sessionID: claims.ID}
		h.mu.Lock()
		h.clients[conn] = cc
		h.mu.Unlock()

		defer func() {
			h.mu.Lock()
			delete(h.clients, conn)
			h.mu.Unlock()
			conn.Close()
		}()

		if !auth.SessionActive(r.Context(), pool, claims) {
			return
		}
		timer := time.AfterFunc(time.Until(claims.ExpiresAt.Time), func() { conn.Close() })
		defer timer.Stop()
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
	thresholds map[string]*thresholdState
	warning    atomic.Bool
	protocol2  bool
	p2pDir     bool
	serverID   int
	agentUID   string
	traffic    bool
	conn       *websocket.Conn
	writeMu    sync.Mutex
}

func (ac *agentConn) writeJSON(env shared.Envelope) error {
	ac.writeMu.Lock()
	defer ac.writeMu.Unlock()
	_ = ac.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return ac.conn.WriteJSON(env)
}

// AlertCallback is invoked when telemetry crosses a threshold.
type AlertCallback func(ctx context.Context, serverID int, rule, severity string, val, thresh float64, msg string, active bool)

// AgentHub manages connected resident Go agents.
type AgentHub struct {
	pool        *pgxpool.Pool
	clients     *ClientHub
	onAlert     AlertCallback
	demo        bool
	statusLocks [64]sync.Mutex
	mu          sync.RWMutex
	agents      map[int]*agentConn // serverID -> conn
	pendingMu   sync.Mutex
	pending     map[string]chan shared.Envelope
	latestMu    sync.RWMutex
	latest      map[int]shared.TelemetryPayload
}

func NewAgentHub(pool *pgxpool.Pool, clients *ClientHub, onAlert AlertCallback, demo bool) *AgentHub {
	return &AgentHub{
		pool:    pool,
		clients: clients,
		onAlert: onAlert, demo: demo,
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

func (h *AgentHub) SupportsP2PDir(serverID int) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ac, ok := h.agents[serverID]
	return ok && ac.p2pDir
}

func (h *AgentHub) IsConnected(serverID int) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[serverID]
	return ok
}

var ErrTrafficUnsupported = errors.New("agent does not support destination counters")

// SendRequest sends a synchronous request to an agent and waits for its correlated ResponseID.
func (h *AgentHub) SendRequest(ctx context.Context, serverID int, env shared.Envelope, timeout time.Duration) (shared.Envelope, error) {
	h.mu.RLock()
	ac, ok := h.agents[serverID]
	h.mu.RUnlock()
	if !ok {
		return shared.Envelope{}, fmt.Errorf("agent for server %d is offline", serverID)
	}
	if env.Type == shared.MsgGetTraffic && !ac.traffic {
		return shared.Envelope{}, ErrTrafficUnsupported
	}
	if !h.demo && !ac.protocol2 && (env.Type == shared.MsgExecCommand || env.Type == shared.MsgFileOp || env.Type == shared.MsgP2PListen) {
		return shared.Envelope{}, errors.New("Для этой операции обновите агент до версии 1.2")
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
	if !h.demo && !ac.protocol2 && env.Type == shared.MsgP2PSend {
		return errors.New("Для передачи обновите агент до версии 1.2")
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
		if err != nil || (!h.demo && tok == db.DemoToken) || storedHash != db.HashToken(tok) {
			http.Error(w, "invalid agent credentials", http.StatusUnauthorized)
			return
		}

		conn, err := upgrader.Upgrade(w, r, http.Header{"X-Telemetry-Ack": []string{"1"}})
		if err != nil {
			return
		}

		ac := &agentConn{serverID: serverID, agentUID: uid, conn: conn, traffic: r.Header.Get("X-Agent-Traffic") == "1", protocol2: r.Header.Get("X-Agent-Protocol") == "2", p2pDir: r.Header.Get("X-Agent-P2P-Dir") == "1"}
		h.mu.Lock()
		if old, exists := h.agents[serverID]; exists {
			old.conn.Close()
		}
		h.agents[serverID] = ac
		h.mu.Unlock()

		h.latestMu.Lock()
		delete(h.latest, serverID)
		h.latestMu.Unlock()
		_, _ = h.pool.Exec(context.Background(), `UPDATE agents SET is_connected=true WHERE server_id=$1`, serverID)
		h.RefreshStatus(context.Background(), serverID)
		// The receiver may have committed while its WebSocket was disconnected.
		// Ask it to finish or replay the outcome of an outstanding cancellation.
		h.retryCancellations(r.Context(), ac)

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
			h.latestMu.Lock()
			delete(h.latest, serverID)
			h.latestMu.Unlock()
			_, _ = h.pool.Exec(context.Background(), `UPDATE file_transfers SET status='cancel_unknown'
				WHERE target_server_id=$1 AND status='cancel_requested'`, serverID)
			if h.onAlert != nil {
				h.onAlert(context.Background(), serverID, "agent_offline", "critical", 0, 1,
					fmt.Sprintf("%s: нет связи с агентом", serverName), true)
			}
			h.RefreshStatus(context.Background(), serverID)
			log.Printf("[ws] agent disconnected: uid=%s server=%s", uid, serverName)
		}()

		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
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
			if env.RequestID != "" && strings.HasPrefix(env.RequestID, fmt.Sprintf("%d-", serverID)) {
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

			if env.Type == shared.MsgTelemetry {
				if err := h.recordTelemetry(context.Background(), ac, serverName, env); err != nil {
					log.Printf("[metrics] server %d: %v", serverID, err)
					return
				}
				if env.RequestID != "" {
					if err := ac.writeJSON(shared.Envelope{Type: shared.MsgServerAck, RequestID: env.RequestID}); err != nil {
						return
					}
				}
				continue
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
			UPDATE agents SET version = $2, cpu_cores = $3, mem_total_mb = $4
			WHERE server_id = $1
		`, serverID, hello.Version, hello.CPUCores, hello.MemTotalMB)

		h.clients.Broadcast(shared.Envelope{Type: shared.MsgServerStatus, Payload: map[string]any{"server_id": serverID, "refresh": true}})

	case shared.MsgP2PStatus:
		var st shared.P2PStatusUpdate
		if err := json.Unmarshal(b, &st); err != nil {
			return
		}
		if st.Status != "transferring" && st.Status != "completed" && st.Status != "failed" && st.Status != "cancelled" {
			return
		}
		if st.FileSize < 0 || st.BytesTransferred < 0 || len(st.SHA256) > 64 {
			return
		}
		if st.EntryType != "" && st.EntryType != "file" && st.EntryType != "dir" {
			return
		}
		_, err := h.pool.Exec(ctx, `WITH changed AS (
			UPDATE file_transfers SET status=$2, file_size=CASE WHEN $2 IN ('failed','cancelled') THEN file_size ELSE $3 END,
			bytes_transferred=GREATEST(bytes_transferred, $7),
			entry_type=CASE WHEN $8<>'' THEN $8 ELSE entry_type END,
			sha256=CASE WHEN $2 IN ('failed','cancelled') THEN sha256 ELSE $4 END, error_message=$5,
			completed_at=CASE WHEN $2<>'transferring' THEN now() END
			WHERE id=$1 AND (
				(status IN ('pending','transferring') AND (
					($2='completed' AND target_server_id=$6) OR ($2='transferring' AND source_server_id=$6)
					OR ($2='failed' AND $6 IN (source_server_id,target_server_id))))
				OR (status IN ('cancel_requested','cancel_unknown') AND target_server_id=$6
					AND $2 IN ('completed','cancelled','failed')))
			RETURNING id,initiated_by,source_server_id,status,cancel_requested_at)
			INSERT INTO audit_logs(user_id,username,action,target_server_id,details,result)
			SELECT CASE WHEN changed.status<>'cancelled' THEN initiated_by END,
				CASE WHEN changed.status='cancelled' THEN 'agent' ELSE COALESCE(u.username,'agent') END,
				CASE WHEN changed.status='cancelled' THEN 'p2p_cancel' ELSE 'p2p_transfer' END,
				source_server_id, '№'||changed.id||CASE
					WHEN changed.status='completed' AND cancel_requested_at IS NOT NULL THEN ' · Завершено до отмены'
					WHEN changed.status='failed' THEN ' · '||$5 ELSE '' END,
				CASE WHEN changed.status='failed' THEN 'error' ELSE 'success' END
			FROM changed LEFT JOIN users u ON u.id=initiated_by WHERE changed.status<>'transferring'`,
			st.TransferID, st.Status, st.FileSize, st.SHA256, st.Error, serverID, st.BytesTransferred, st.EntryType)
		if err != nil {
			log.Printf("[p2p] status update: %v", err)
		}
	}
}

func (h *AgentHub) retryCancellations(ctx context.Context, ac *agentConn) {
	rows, err := h.pool.Query(ctx, `SELECT id FROM file_transfers
		WHERE target_server_id=$1 AND status IN ('cancel_requested','cancel_unknown')`, ac.serverID)
	if err != nil {
		log.Printf("[p2p] load cancellations: %v", err)
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		log.Printf("[p2p] read cancellations: %v", err)
		return
	}
	for _, id := range ids {
		if err := ac.writeJSON(shared.Envelope{Type: shared.MsgP2PCancel, Payload: shared.P2PCancelRequest{TransferID: id}}); err != nil {
			return
		}
	}
}

func nodeStatus(connected, failed bool, t shared.TelemetryPayload) string {
	if !connected {
		return "offline"
	}
	if failed || t.CPUPercent > 90 || t.MemPercent > 90 || t.DiskPercent > 90 {
		return "warning"
	}
	for _, d := range t.Disks {
		if d.UsedPercent > 90 {
			return "warning"
		}
	}
	return "online"
}

// Serialize check results and telemetry for the same node so neither can
// overwrite a more recent status based on just one of the two sources.
func (h *AgentHub) RefreshStatus(ctx context.Context, id int) string {
	lock := &h.statusLocks[uint(id)%uint(len(h.statusLocks))]
	lock.Lock()
	defer lock.Unlock()
	h.mu.RLock()
	ac, connected := h.agents[id]
	h.mu.RUnlock()
	var failed bool
	if connected {
		if err := h.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM checks WHERE server_id=$1 AND status IN ('fail','warn'))`, id).Scan(&failed); err != nil {
			log.Printf("[status] checks: %v", err)
			failed = true
		}
	}
	status := nodeStatus(connected, failed || (connected && ac.warning.Load()), shared.TelemetryPayload{})
	tag, err := h.pool.Exec(ctx, `UPDATE servers SET status=$2,updated_at=now() WHERE id=$1 AND status<>$2`, id, status)
	if err != nil {
		log.Printf("[status] update: %v", err)
	} else if tag.RowsAffected() > 0 {
		h.clients.Broadcast(shared.Envelope{Type: shared.MsgServerStatus, Payload: map[string]any{"server_id": id, "status": status}})
	}
	return status
}
