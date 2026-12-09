package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/backend/workers"
	"server-monitor/backend/ws"
	"server-monitor/shared"
)

type Server struct {
	pool      *pgxpool.Pool
	hub       *ws.AgentHub
	clients   *ws.ClientHub
	gateway   *workers.GatewayConfig
	monitor   *workers.MonitorWorker
	jwtSecret string
}

func NewServer(pool *pgxpool.Pool, hub *ws.AgentHub, clients *ws.ClientHub, gateway *workers.GatewayConfig, monitor *workers.MonitorWorker, jwtSecret string) *Server {
	return &Server{
		pool:      pool,
		hub:       hub,
		clients:   clients,
		gateway:   gateway,
		monitor:   monitor,
		jwtSecret: jwtSecret,
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) audit(ctx context.Context, userID *int, username, action string, serverID *int, targetName, details, result, ip string) {
	_, _ = s.pool.Exec(ctx, `
		INSERT INTO audit_logs (user_id, username, action, target_server_id, target_name, details, result, ip_address)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, userID, username, action, serverID, targetName, details, result, ip)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- Auth ---

func (s *Server) HandleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var id int
	var pwHash, roleName string
	var active bool
	err := s.pool.QueryRow(r.Context(), `
		SELECT u.id, u.password_hash, r.name, u.is_active
		FROM users u JOIN roles r ON r.id = u.role_id
		WHERE u.username = $1
	`, req.Username).Scan(&id, &pwHash, &roleName, &active)

	ip := auth.ClientIP(r)
	if err != nil || !active || !auth.CheckPassword(pwHash, req.Password) {
		s.audit(r.Context(), nil, req.Username, "auth_login_failed", nil, "", "неверный логин или пароль", "denied", ip)
		writeErr(w, http.StatusUnauthorized, "неверный логин или пароль")
		return
	}

	tok, err := auth.IssueToken(s.jwtSecret, id, req.Username, roleName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token generation failed")
		return
	}
	_, _ = s.pool.Exec(r.Context(), `UPDATE users SET last_login_at = NOW() WHERE id = $1`, id)
	s.audit(r.Context(), &id, req.Username, "auth_login", nil, "", "успешный вход в систему", "success", ip)

	writeJSON(w, http.StatusOK, map[string]any{
		"token": tok,
		"user": map[string]any{
			"id":       id,
			"username": req.Username,
			"role":     roleName,
		},
	})
}

func (s *Server) HandleMe(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       u.UserID,
		"username": u.Username,
		"role":     u.Role,
	})
}

func (s *Server) HandleLogout(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	s.audit(r.Context(), &u.UserID, u.Username, "auth_logout", nil, "", "выход из системы", "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Servers ---

func (s *Server) HandleListServers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT s.id, s.name, s.hostname, s.ip_address, s.os_name, s.os_version, s.uptime_sec, s.status,
		       a.agent_uid, a.version, a.cpu_cores, a.mem_total_mb, a.is_connected, a.last_seen_at
		FROM servers s
		LEFT JOIN agents a ON a.server_id = s.id
		ORDER BY s.id ASC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var id, cpuCores int
		var uptime, memTotal int64
		var name, host, ip, osName, osVer, status, agentUID, agentVer string
		var connected bool
		var lastSeen *time.Time
		if err := rows.Scan(&id, &name, &host, &ip, &osName, &osVer, &uptime, &status,
			&agentUID, &agentVer, &cpuCores, &memTotal, &connected, &lastSeen); err != nil {
			continue
		}
		item := map[string]any{
			"id":           id,
			"name":         name,
			"hostname":     host,
			"ip_address":   ip,
			"os_name":      osName,
			"os_version":   osVer,
			"uptime_sec":   uptime,
			"status":       status,
			"agent_uid":    agentUID,
			"agent_ver":    agentVer,
			"cpu_cores":    cpuCores,
			"mem_total_mb": memTotal,
			"is_connected": connected,
			"last_seen_at": lastSeen,
		}
		if latest, ok := s.hub.LatestTelemetry(id); ok {
			item["latest"] = latest
		}
		out = append(out, item)
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleCreateServer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Name      string `json:"name"`
		IPAddress string `json:"ip_address"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" || req.IPAddress == "" {
		writeErr(w, http.StatusBadRequest, "name and ip_address are required")
		return
	}

	var serverID int
	err := s.pool.QueryRow(r.Context(), `
		INSERT INTO servers (name, ip_address, status) VALUES ($1, $2, 'offline') RETURNING id
	`, req.Name, req.IPAddress).Scan(&serverID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	agentUID := fmt.Sprintf("srv-%d-%s", serverID, randHex(4))
	rawToken := "agt_" + randHex(16)
	_, err = s.pool.Exec(r.Context(), `
		INSERT INTO agents (server_id, agent_uid, token_hash) VALUES ($1, $2, $3)
	`, serverID, agentUID, db.HashToken(rawToken))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.audit(r.Context(), &u.UserID, u.Username, "server_create", &serverID, req.Name,
		fmt.Sprintf("IP: %s, AgentUID: %s", req.IPAddress, agentUID), "success", auth.ClientIP(r))

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":          serverID,
		"name":        req.Name,
		"ip_address":  req.IPAddress,
		"agent_uid":   agentUID,
		"agent_token": rawToken,
	})
}

func (s *Server) HandleUpdateServer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	var req struct {
		Name      string `json:"name"`
		IPAddress string `json:"ip_address"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.IPAddress) == "" {
		writeErr(w, http.StatusBadRequest, "name and ip_address are required")
		return
	}
	name := strings.TrimSpace(req.Name)
	ipAddr := strings.TrimSpace(req.IPAddress)
	tag, err := s.pool.Exec(r.Context(), `
		UPDATE servers SET name = $2, ip_address = $3, updated_at = NOW() WHERE id = $1
	`, id, name, ipAddr)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "server not found")
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "server_update", &id, name,
		fmt.Sprintf("IP: %s", ipAddr), "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"name":       name,
		"ip_address": ipAddr,
	})
}

func (s *Server) HandleDeleteServer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	var name string
	_ = s.pool.QueryRow(r.Context(), `SELECT name FROM servers WHERE id = $1`, id).Scan(&name)
	_, err = s.pool.Exec(r.Context(), `DELETE FROM servers WHERE id = $1`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "server_delete", nil, name, fmt.Sprintf("deleted server id=%d", id), "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleServerMetrics(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	limit := 60
	if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 500 {
		limit = l
	}

	intervalSQL := ""
	switch r.URL.Query().Get("period") {
	case "15m":
		intervalSQL = " AND recorded_at >= NOW() - INTERVAL '15 minutes'"
		if r.URL.Query().Get("limit") == "" {
			limit = 300
		}
	case "1h":
		intervalSQL = " AND recorded_at >= NOW() - INTERVAL '1 hour'"
		if r.URL.Query().Get("limit") == "" {
			limit = 400
		}
	case "6h":
		intervalSQL = " AND recorded_at >= NOW() - INTERVAL '6 hours'"
		if r.URL.Query().Get("limit") == "" {
			limit = 500
		}
	case "24h":
		intervalSQL = " AND recorded_at >= NOW() - INTERVAL '24 hours'"
		if r.URL.Query().Get("limit") == "" {
			limit = 500
		}
	}

	rows, err := s.pool.Query(r.Context(), `
		SELECT cpu_percent, load_avg_1, mem_used_mb, mem_total_mb, mem_percent,
		       swap_used_mb, swap_total_mb, disk_used_gb, disk_total_gb, disk_percent,
		       disk_read_mbps, disk_write_mbps, net_rx_mbps, net_tx_mbps, process_count, uptime_sec, recorded_at
		FROM metrics
		WHERE server_id = $1`+intervalSQL+`
		ORDER BY recorded_at DESC
		LIMIT $2
	`, id, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var items []map[string]any
	for rows.Next() {
		var cpu, l1, mu, mt, mp, su, st, du, dt, dp, dr, dw, rx, tx float64
		var procs int
		var up int64
		var ts time.Time
		if err := rows.Scan(&cpu, &l1, &mu, &mt, &mp, &su, &st, &du, &dt, &dp, &dr, &dw, &rx, &tx, &procs, &up, &ts); err != nil {
			continue
		}
		items = append(items, map[string]any{
			"cpu_percent":     cpu,
			"load_avg_1":      l1,
			"mem_used_mb":     mu,
			"mem_total_mb":    mt,
			"mem_percent":     mp,
			"swap_used_mb":    su,
			"swap_total_mb":   st,
			"disk_used_gb":    du,
			"disk_total_gb":   dt,
			"disk_percent":    dp,
			"disk_read_mbps":  dr,
			"disk_write_mbps": dw,
			"net_rx_mbps":     rx,
			"net_tx_mbps":     tx,
			"process_count":   procs,
			"uptime_sec":      up,
			"recorded_at":     ts,
		})
	}
	// Reverse to chronological order for charts
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, items)
}

// --- Checks ---

func (s *Server) HandleListChecks(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT id, check_type, target, port, status, latency_ms, error_message, last_checked_at
		FROM checks WHERE server_id = $1 ORDER BY id ASC
	`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var cid, port int
		var ctype, target, status, errMsg string
		var lat float64
		var checkedAt *time.Time
		if err := rows.Scan(&cid, &ctype, &target, &port, &status, &lat, &errMsg, &checkedAt); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id":              cid,
			"check_type":      ctype,
			"target":          target,
			"port":            port,
			"status":          status,
			"latency_ms":      lat,
			"error_message":   errMsg,
			"last_checked_at": checkedAt,
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleCreateCheck(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	var req struct {
		CheckType string `json:"check_type"`
		Target    string `json:"target"`
		Port      int    `json:"port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Target == "" {
		writeErr(w, http.StatusBadRequest, "invalid check payload")
		return
	}
	var cid int
	err = s.pool.QueryRow(r.Context(), `
		INSERT INTO checks (server_id, check_type, target, port) VALUES ($1, $2, $3, $4) RETURNING id
	`, id, req.CheckType, req.Target, req.Port).Scan(&cid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": cid})
}

func (s *Server) HandleDeleteCheck(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid check id")
		return
	}
	_, err = s.pool.Exec(r.Context(), `DELETE FROM checks WHERE id = $1`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleRunChecks(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	s.monitor.RunChecks(r.Context(), id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Remote Command Execution ---

var dangerousPatterns = []string{"rm ", "mkfs", "dd ", "shutdown", "reboot", "poweroff", "kill -9", "chmod 777 /", ":(){"}
var operatorAllowedPrefixes = []string{"df", "free", "uptime", "ps", "top", "uname", "ls", "cat /proc", "systemctl status", "docker ps", "ip addr", "ss ", "netstat"}

func isDangerousCommand(cmd string) bool {
	low := strings.ToLower(cmd)
	for _, p := range dangerousPatterns {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

func isOperatorSafeCommand(cmd string) bool {
	if strings.ContainsAny(cmd, ";&|`><\n\r") || strings.Contains(cmd, "$(") {
		return false
	}
	trimmed := strings.TrimSpace(strings.ToLower(cmd))
	for _, pref := range operatorAllowedPrefixes {
		if strings.HasPrefix(trimmed, pref) {
			return true
		}
	}
	return false
}

func (s *Server) HandleExecCommand(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}

	var req struct {
		Command   string `json:"command"`
		Confirmed bool   `json:"confirmed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
		writeErr(w, http.StatusBadRequest, "command is required")
		return
	}

	var srvName string
	_ = s.pool.QueryRow(r.Context(), `SELECT name FROM servers WHERE id = $1`, id).Scan(&srvName)

	// Operator role restriction per Table 1.1
	if u.Role == "Operator" && !isOperatorSafeCommand(req.Command) {
		s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, req.Command, "denied", auth.ClientIP(r))
		writeErr(w, http.StatusForbidden, "роли Operator разрешены только безопасные диагностические команды (df, free, uptime, ps, systemctl status, docker ps)")
		return
	}

	if isDangerousCommand(req.Command) && !req.Confirmed {
		writeJSON(w, http.StatusConflict, map[string]any{
			"requires_confirmation": true,
			"error":                 "Обнаружена потенциально опасная команда. Требуется подтверждение.",
		})
		return
	}

	resp, err := s.hub.SendRequest(r.Context(), id, shared.Envelope{
		Type: shared.MsgExecCommand,
		Payload: shared.ExecCommandRequest{
			Command:    req.Command,
			TimeoutSec: 30,
		},
	}, 35*time.Second)
	if err != nil {
		s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, req.Command, "error", auth.ClientIP(r))
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}

	s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, req.Command, "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, resp.Payload)
}

// --- File Manager ---

func (s *Server) HandleFileOp(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	var req shared.FileOpRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid file request")
		return
	}

	var srvName string
	_ = s.pool.QueryRow(r.Context(), `SELECT name FROM servers WHERE id = $1`, id).Scan(&srvName)

	resp, err := s.hub.SendRequest(r.Context(), id, shared.Envelope{
		Type:    shared.MsgFileOp,
		Payload: req,
	}, 20*time.Second)
	if err != nil {
		if req.Op != "list" {
			s.audit(r.Context(), &u.UserID, u.Username, "file_"+req.Op, &id, srvName, req.Path, "error", auth.ClientIP(r))
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if req.Op != "list" {
		s.audit(r.Context(), &u.UserID, u.Username, "file_"+req.Op, &id, srvName, req.Path, "success", auth.ClientIP(r))
	}
	writeJSON(w, http.StatusOK, resp.Payload)
}

// --- Agent-to-Agent File Transfer ---

func (s *Server) HandleListTransfers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT ft.id, ft.source_server_id, s1.name, ft.target_server_id, s2.name,
		       ft.source_path, ft.target_path, ft.file_size, ft.sha256, ft.mode,
		       ft.status, ft.error_message, ft.created_at, ft.completed_at
		FROM file_transfers ft
		JOIN servers s1 ON s1.id = ft.source_server_id
		JOIN servers s2 ON s2.id = ft.target_server_id
		ORDER BY ft.created_at DESC
		LIMIT 50
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var tid, fileSize int64
		var srcID, dstID int
		var srcName, dstName, srcPath, dstPath, sha, mode, status, errMsg string
		var createdAt time.Time
		var completedAt *time.Time
		if err := rows.Scan(&tid, &srcID, &srcName, &dstID, &dstName, &srcPath, &dstPath, &fileSize, &sha, &mode, &status, &errMsg, &createdAt, &completedAt); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id":                 tid,
			"source_server_id":   srcID,
			"source_server_name": srcName,
			"target_server_id":   dstID,
			"target_server_name": dstName,
			"source_path":        srcPath,
			"target_path":        dstPath,
			"file_size":          fileSize,
			"sha256":             sha,
			"mode":               mode,
			"status":             status,
			"error_message":      errMsg,
			"created_at":         createdAt,
			"completed_at":       completedAt,
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleStartTransfer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		SourceServerID int    `json:"source_server_id"`
		TargetServerID int    `json:"target_server_id"`
		SourcePath     string `json:"source_path"`
		TargetPath     string `json:"target_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SourcePath == "" || req.TargetPath == "" {
		writeErr(w, http.StatusBadRequest, "invalid transfer request")
		return
	}

	var transferID int64
	err := s.pool.QueryRow(r.Context(), `
		INSERT INTO file_transfers (source_server_id, target_server_id, source_path, target_path, mode, status, initiated_by)
		VALUES ($1, $2, $3, $4, 'agent_to_agent', 'pending', $5)
		RETURNING id
	`, req.SourceServerID, req.TargetServerID, req.SourcePath, req.TargetPath, u.UserID).Scan(&transferID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	sessionToken := randHex(24)

	// Step 1: Instruct target agent to open TLS listener
	listenResp, err := s.hub.SendRequest(r.Context(), req.TargetServerID, shared.Envelope{
		Type: shared.MsgP2PListen,
		Payload: shared.P2PListenRequest{
			TransferID: transferID,
			TargetPath: req.TargetPath,
			Token:      sessionToken,
		},
	}, 10*time.Second)
	if err != nil {
		_, _ = s.pool.Exec(r.Context(), `UPDATE file_transfers SET status = 'failed', error_message = $2 WHERE id = $1`, transferID, err.Error())
		writeErr(w, http.StatusBadGateway, "target agent unreachable: "+err.Error())
		return
	}

	b, _ := json.Marshal(listenResp.Payload)
	var ready shared.P2PListenReady
	_ = json.Unmarshal(b, &ready)
	if ready.Error != "" {
		_, _ = s.pool.Exec(r.Context(), `UPDATE file_transfers SET status = 'failed', error_message = $2 WHERE id = $1`, transferID, ready.Error)
		writeErr(w, http.StatusBadGateway, ready.Error)
		return
	}

	// Step 2: Instruct source agent to stream directly to target agent via TLS
	if err := s.hub.SendOneWay(req.SourceServerID, shared.Envelope{
		Type: shared.MsgP2PSend,
		Payload: shared.P2PSendRequest{
			TransferID: transferID,
			SourcePath: req.SourcePath,
			TargetAddr: ready.ListenAddr,
			Token:      sessionToken,
			CertSHA256: ready.CertSHA256,
		},
	}); err != nil {
		_, _ = s.pool.Exec(r.Context(), `UPDATE file_transfers SET status = 'failed', error_message = $2 WHERE id = $1`, transferID, err.Error())
		writeErr(w, http.StatusBadGateway, "source agent unreachable: "+err.Error())
		return
	}

	s.audit(r.Context(), &u.UserID, u.Username, "p2p_transfer", &req.SourceServerID, "",
		fmt.Sprintf("%s -> server %d:%s", req.SourcePath, req.TargetServerID, req.TargetPath), "success", auth.ClientIP(r))

	writeJSON(w, http.StatusAccepted, map[string]any{
		"transfer_id": transferID,
		"status":      "transferring",
		"target_addr": ready.ListenAddr,
	})
}

// --- Alerts & Gateway ---

func (s *Server) HandleListAlerts(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT a.id, a.server_id, s.name, a.severity, a.rule_name, a.message, a.metric_value, a.threshold_value, a.status, a.created_at
		FROM alerts a JOIN servers s ON s.id = a.server_id
		ORDER BY a.created_at DESC LIMIT 100
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var id int64
		var sid int
		var sname, sev, rule, msg, status string
		var val, thresh float64
		var created time.Time
		if err := rows.Scan(&id, &sid, &sname, &sev, &rule, &msg, &val, &thresh, &status, &created); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id":              id,
			"server_id":       sid,
			"server_name":     sname,
			"severity":        sev,
			"rule_name":       rule,
			"message":         msg,
			"metric_value":    val,
			"threshold_value": thresh,
			"status":          status,
			"created_at":      created,
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleAckAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid alert id")
		return
	}
	_, err = s.pool.Exec(r.Context(), `UPDATE alerts SET status = 'acknowledged', resolved_at = NOW() WHERE id = $1`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleAckAllAlerts(w http.ResponseWriter, r *http.Request) {
	_, err := s.pool.Exec(r.Context(), `UPDATE alerts SET status = 'acknowledged', resolved_at = NOW() WHERE status = 'active'`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleGetGateway(w http.ResponseWriter, r *http.Request) {
	tgTok, tgChat, smtpHost, email := s.gateway.Get()
	writeJSON(w, http.StatusOK, map[string]string{
		"telegram_bot_token": tgTok,
		"telegram_chat_id":   tgChat,
		"smtp_host":          smtpHost,
		"alert_email":        email,
	})
}

func (s *Server) HandleUpdateGateway(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TelegramBotToken string `json:"telegram_bot_token"`
		TelegramChatID   string `json:"telegram_chat_id"`
		SMTPHost         string `json:"smtp_host"`
		AlertEmail       string `json:"alert_email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid payload")
		return
	}
	s.gateway.Update(req.TelegramBotToken, req.TelegramChatID, req.SMTPHost, req.AlertEmail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Users & Audit ---

func (s *Server) HandleListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT u.id, u.username, r.name, u.is_active, u.last_login_at, u.created_at
		FROM users u JOIN roles r ON r.id = u.role_id
		ORDER BY u.id ASC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var id int
		var uname, role string
		var active bool
		var lastLogin *time.Time
		var created time.Time
		if err := rows.Scan(&id, &uname, &role, &active, &lastLogin, &created); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id":            id,
			"username":      uname,
			"role":          role,
			"is_active":     active,
			"last_login_at": lastLogin,
			"created_at":    created,
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleCreateUser(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" {
		writeErr(w, http.StatusBadRequest, "username, password and role are required")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var newID int
	err = s.pool.QueryRow(r.Context(), `
		INSERT INTO users (username, password_hash, role_id)
		SELECT $1, $2, id FROM roles WHERE name = $3
		RETURNING id
	`, req.Username, hash, req.Role).Scan(&newID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "failed to create user (duplicate username or invalid role)")
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "user_create", nil, req.Username, "role="+req.Role, "success", auth.ClientIP(r))
	writeJSON(w, http.StatusCreated, map[string]any{"id": newID})
}

func (s *Server) HandleUpdateUser(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		Role     string `json:"role"`
		IsActive *bool  `json:"is_active"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid payload")
		return
	}

	var targetName, currentRole string
	var currentActive bool
	err = s.pool.QueryRow(r.Context(), `
		SELECT u.username, r.name, u.is_active
		FROM users u JOIN roles r ON r.id = u.role_id
		WHERE u.id = $1
	`, id).Scan(&targetName, &currentRole, &currentActive)
	if err != nil {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}

	newRole := currentRole
	if req.Role != "" {
		newRole = req.Role
	}
	newActive := currentActive
	if req.IsActive != nil {
		newActive = *req.IsActive
	}

	tag, err := s.pool.Exec(r.Context(), `
		UPDATE users
		SET role_id = (SELECT id FROM roles WHERE name = $2),
		    is_active = $3
		WHERE id = $1 AND EXISTS (SELECT 1 FROM roles WHERE name = $2)
	`, id, newRole, newActive)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusBadRequest, "invalid role or update failed")
		return
	}

	s.audit(r.Context(), &u.UserID, u.Username, "user_role_update", nil, targetName,
		fmt.Sprintf("role=%s active=%v", newRole, newActive), "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"id":        id,
		"username":  targetName,
		"role":      newRole,
		"is_active": newActive,
	})
}

func (s *Server) HandleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT id, username, action, target_name, details, result, ip_address, created_at
		FROM audit_logs ORDER BY created_at DESC LIMIT 200
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []map[string]any
	for rows.Next() {
		var id int64
		var uname, action, tname, details, result, ip string
		var created time.Time
		if err := rows.Scan(&id, &uname, &action, &tname, &details, &result, &ip, &created); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id":          id,
			"username":    uname,
			"action":      action,
			"target_name": tname,
			"details":     details,
			"result":      result,
			"ip_address":  ip,
			"created_at":  created,
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}
