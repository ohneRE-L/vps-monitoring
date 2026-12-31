package api

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/backend/workers"
	"server-monitor/backend/ws"
	"server-monitor/shared"
)

type Server struct {
	transferLocks [64]sync.Mutex
	confirmations confirmations
	pool          *pgxpool.Pool
	hub           *ws.AgentHub
	clients       *ws.ClientHub
	gateway       *workers.GatewayConfig
	monitor       *workers.MonitorWorker
	jwtSecret     string
	demo          bool
}

func NewServer(pool *pgxpool.Pool, hub *ws.AgentHub, clients *ws.ClientHub, gateway *workers.GatewayConfig, monitor *workers.MonitorWorker, jwtSecret string, demo bool) *Server {
	return &Server{
		pool:      pool,
		hub:       hub,
		clients:   clients,
		gateway:   gateway,
		monitor:   monitor,
		jwtSecret: jwtSecret, demo: demo,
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO audit_logs (user_id, username, action, target_server_id, target_name, details, result, ip_address)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, userID, username, action, serverID, targetName, details, result, ip)
	if err != nil {
		log.Printf("[audit] failed to write %s: %v", action, err)
	}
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
	if err != nil || !active || (!s.demo && db.IsDemoLogin(req.Username, req.Password)) || !auth.CheckPassword(pwHash, req.Password) {
		s.audit(r.Context(), nil, req.Username, "auth_login_failed", nil, "", "неверный логин или пароль", "denied", ip)
		writeErr(w, http.StatusUnauthorized, "неверный логин или пароль")
		return
	}

	tok, err := auth.IssueToken(s.jwtSecret, id, req.Username, roleName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token generation failed")
		return
	}
	claims, err := auth.ParseToken(s.jwtSecret, tok)
	if err != nil {
		writeErr(w, 500, "session error")
		return
	}
	tag, err := s.pool.Exec(r.Context(), `WITH expired AS (DELETE FROM user_sessions WHERE expires_at<=now()),
		login AS (UPDATE users SET last_login_at=now() WHERE id=$1 AND is_active AND role_id=(SELECT id FROM roles WHERE name=$2) RETURNING id)
		INSERT INTO user_sessions(id,user_id,expires_at) SELECT $3,id,$4 FROM login`, id, roleName, claims.ID, claims.ExpiresAt.Time)
	if err != nil {
		writeErr(w, 500, "session error")
		return
	}
	if tag.RowsAffected() != 1 {
		writeErr(w, 401, "Состояние учётной записи изменилось")
		return
	}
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
	if _, err := s.pool.Exec(r.Context(), `DELETE FROM user_sessions WHERE id=$1 AND user_id=$2`, u.ID, u.UserID); err != nil {
		writeErr(w, 500, "session error")
		return
	}
	s.clients.Revoke(u.UserID, u.ID)
	s.audit(r.Context(), &u.UserID, u.Username, "auth_logout", nil, "", "выход из системы", "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Servers ---

func (s *Server) HandleListServers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.pool.Query(r.Context(), `
		SELECT s.id, s.name, s.hostname, s.ip_address, s.os_name, s.os_version, s.uptime_sec, s.status,
		       COALESCE(a.agent_uid,''), COALESCE(a.version,''), COALESCE(a.cpu_cores,0),
		       COALESCE(a.mem_total_mb,0), COALESCE(a.is_connected,false), a.last_seen_at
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
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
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
		if connected {
			if latest, ok := s.hub.LatestTelemetry(id); ok {
				item["latest"] = latest
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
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

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, 500, "Ошибка создания сервера")
		return
	}
	defer tx.Rollback(context.Background())
	var serverID int
	err = tx.QueryRow(ctx, `
		INSERT INTO servers (name, ip_address, status) VALUES ($1, $2, 'offline') RETURNING id
	`, req.Name, req.IPAddress).Scan(&serverID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	agentUID := fmt.Sprintf("srv-%d-%s", serverID, randHex(4))
	rawToken := "agt_" + randHex(16)
	_, err = tx.Exec(ctx, `
		INSERT INTO agents (server_id, agent_uid, token_hash) VALUES ($1, $2, $3)
	`, serverID, agentUID, db.HashToken(rawToken))
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.audit(r.Context(), &u.UserID, u.Username, "server_create", &serverID, req.Name,
		fmt.Sprintf("IP: %s, AgentUID: %s", req.IPAddress, agentUID), "success", auth.ClientIP(r))
	s.refreshInventory(serverID)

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
	s.refreshInventory(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"name":       name,
		"ip_address": ipAddr,
	})
}

func (s *Server) refreshInventory(id int) {
	s.clients.Broadcast(shared.Envelope{Type: shared.MsgServerStatus, Payload: map[string]any{"server_id": id, "refresh": true}})
}

func (s *Server) HandleDeleteServer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	err = pgx.BeginFunc(r.Context(), s.pool, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(r.Context(), `DELETE FROM servers WHERE id=$1 RETURNING name`, id).Scan(&name); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO audit_logs(user_id,username,action,target_name,details,result,ip_address)
			VALUES($1,$2,'server_delete',$3,$4,'success',$5)`, u.UserID, u.Username, name, fmt.Sprintf("deleted server id=%d", id), auth.ClientIP(r))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "Сервер уже удалён или не найден")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.refreshInventory(id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Target) == "" {
		writeErr(w, http.StatusBadRequest, "invalid check payload")
		return
	}
	var cid int
	req.Target = strings.TrimSpace(req.Target)
	switch req.CheckType {
	case "tcp":
		if req.Port < 1 || req.Port > 65535 {
			writeErr(w, 400, "Укажите TCP-порт от 1 до 65535")
			return
		}
	case "service":
		if !shared.ValidServiceName(req.Target) {
			writeErr(w, 400, "Некорректное имя службы")
			return
		}
	case "http", "icmp":
	default:
		writeErr(w, 400, "Неизвестный тип проверки")
		return
	}
	err = s.pool.QueryRow(r.Context(), `
		INSERT INTO checks (server_id, check_type, target, port) VALUES ($1, $2, $3, $4) RETURNING id
	`, id, req.CheckType, req.Target, req.Port).Scan(&cid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	u := auth.UserFromContext(r.Context())
	s.audit(r.Context(), &u.UserID, u.Username, "check_create", &id, "", fmt.Sprintf("%s · №%d", req.CheckType, cid), "success", auth.ClientIP(r))
	writeJSON(w, http.StatusCreated, map[string]any{"id": cid})
}

func (s *Server) HandleDeleteCheck(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid check id")
		return
	}
	var serverID int
	err = s.pool.QueryRow(r.Context(), `DELETE FROM checks WHERE id=$1 RETURNING server_id`, id).Scan(&serverID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.monitor.RemoveCheck(r.Context(), serverID, id)
	u := auth.UserFromContext(r.Context())
	s.audit(r.Context(), &u.UserID, u.Username, "check_delete", &serverID, "", fmt.Sprintf("№%d", id), "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleRunChecks(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}
	s.monitor.RunChecks(r.Context(), id)
	u := auth.UserFromContext(r.Context())
	s.audit(r.Context(), &u.UserID, u.Username, "checks_run", &id, "", "", "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Remote Command Execution ---

func decodeAgentResponse(env shared.Envelope, kind shared.MessageType, dst any) bool {
	if env.Type != kind || env.Payload == nil {
		return false
	}
	data, err := json.Marshal(env.Payload)
	return err == nil && json.Unmarshal(data, dst) == nil
}

func (s *Server) HandleExecCommand(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid server id")
		return
	}

	var req struct {
		Command      string `json:"command"`
		Confirmation string `json:"confirmation"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Command) == "" {
		writeErr(w, http.StatusBadRequest, "command is required")
		return
	}

	var srvName string
	_ = s.pool.QueryRow(r.Context(), `SELECT name FROM servers WHERE id = $1`, id).Scan(&srvName)

	diagnostic := shared.Diagnostic(req.Command)
	details := "Команда администратора"
	if diagnostic != nil {
		details = strings.Join(diagnostic, " ")
	}
	if diagnostic == nil {
		if u.Role != "Administrator" {
			s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, "Недопустимая команда", "denied", auth.ClientIP(r))
			writeErr(w, 403, "Оператору доступны только диагностические команды")
			return
		}
		if !s.confirmations.check(w, r, id, "exec:"+req.Command, req.Confirmation) {
			return
		}
	}

	resp, err := s.hub.SendRequest(r.Context(), id, shared.Envelope{
		Type: shared.MsgExecCommand,
		Payload: shared.ExecCommandRequest{
			Command: req.Command, Role: u.Role, Confirmed: diagnostic == nil,
			TimeoutSec: 30,
		},
	}, 35*time.Second)
	if err != nil {
		status := "error"
		if errors.Is(err, ws.ErrOutcomeUnknown) {
			status = "unknown"
		}
		s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, details, status, auth.ClientIP(r))
		writeErr(w, 502, err.Error())
		return
	}
	var result shared.ExecCommandResult
	if !decodeAgentResponse(resp, shared.MsgCommandResult, &result) {
		s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, details, "unknown", auth.ClientIP(r))
		writeErr(w, 502, ws.ErrOutcomeUnknown.Error())
		return
	}
	status := "success"
	if result.ExitCode != 0 || result.Error != "" {
		status = "error"
	}
	details = fmt.Sprintf("%s · exit=%d · %d мс", details, result.ExitCode, result.DurationMs)
	s.audit(r.Context(), &u.UserID, u.Username, "exec_command", &id, srvName, details, status, auth.ClientIP(r))
	writeJSON(w, 200, result)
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

	action := "file_" + req.Op
	switch req.Op {
	case "read", "list", "mkdir", "write", "delete", "rename":
	default:
		action = "file_invalid"
	}
	if action == "file_invalid" || !shared.FilePathAllowed(req.Path) || (req.Path == "." && req.Op != "list") || (req.Op == "rename" && (!shared.FilePathAllowed(req.NewPath) || req.NewPath == ".")) {
		s.audit(r.Context(), &u.UserID, u.Username, action, &id, srvName, "Недопустимый путь или операция", "denied", auth.ClientIP(r))
		writeErr(w, 400, "Укажите относительный путь в каталоге агента")
		return
	}
	resp, err := s.hub.SendRequest(r.Context(), id, shared.Envelope{Type: shared.MsgFileOp, Payload: req}, 20*time.Second)
	var result shared.FileOpResult
	valid := err == nil && decodeAgentResponse(resp, shared.MsgFileResult, &result)
	status := "success"
	if !valid || !result.OK || result.Error != "" {
		status = "error"
	}
	if !valid && (err == nil || errors.Is(err, ws.ErrOutcomeUnknown)) {
		status = "unknown"
	}
	if req.Op != "list" || status != "success" {
		s.audit(r.Context(), &u.UserID, u.Username, action, &id, srvName, req.Path, status, auth.ClientIP(r))
	}
	if !valid {
		if err != nil {
			writeErr(w, 502, err.Error())
		} else {
			writeErr(w, 502, ws.ErrOutcomeUnknown.Error())
		}
		return
	}
	writeJSON(w, 200, result)
}

// --- Agent-to-Agent File Transfer ---

const transferStatusSQL = `CASE
	WHEN ft.status='cancel_requested' AND ft.cancel_requested_at < now()-interval '60 seconds' THEN 'cancel_unknown'
	WHEN ft.status IN ('pending','transferring') AND coalesce(ft.last_progress_at,ft.created_at) < now()-interval '2 minutes' THEN 'result_unknown'
	ELSE ft.status END`

func transferCancelError(u *auth.Claims, initiatedBy *int, status string) (int, string) {
	if u == nil || (u.Role != "Administrator" && (u.Role != "Operator" || initiatedBy == nil || *initiatedBy != u.UserID)) {
		return http.StatusForbidden, "Недостаточно прав для отмены этой передачи"
	}
	switch status {
	case "awaiting_approval", "pending", "transferring", "result_unknown":
		return 0, ""
	case "cancel_requested", "cancel_unknown":
		return http.StatusConflict, "Отмена уже запрошена"
	default:
		return http.StatusConflict, "Передача уже завершена"
	}
}

func (s *Server) HandleListTransfers(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	rows, err := s.pool.Query(r.Context(), `
		SELECT ft.id, ft.source_server_id, s1.name, ft.target_server_id, s2.name,
		       ft.source_path, ft.target_path, ft.entry_type, ft.replace_existing,
		       ft.file_size, ft.bytes_transferred, ft.sha256, ft.mode,
		       `+transferStatusSQL+`,
		       ft.error_message, ft.rejection_reason,
		       ft.initiated_by, COALESCE(u1.username, ''), COALESCE(u2.username, ''),
		       ft.created_at, ft.completed_at, ft.approved_at, ft.cancel_requested_at IS NOT NULL
		FROM file_transfers ft
		JOIN servers s1 ON s1.id = ft.source_server_id
		JOIN servers s2 ON s2.id = ft.target_server_id
		LEFT JOIN users u1 ON u1.id = ft.initiated_by
		LEFT JOIN users u2 ON u2.id = ft.approved_by
		WHERE ft.status IN ('awaiting_approval','pending','transferring','result_unknown','cancel_requested','cancel_unknown')
		   OR ft.id IN (SELECT id FROM file_transfers
			WHERE status NOT IN ('awaiting_approval','pending','transferring','result_unknown','cancel_requested','cancel_unknown')
			ORDER BY created_at DESC, id DESC LIMIT 50)
		ORDER BY CASE WHEN ft.status = 'awaiting_approval' THEN 0 ELSE 1 END, ft.created_at DESC, ft.id DESC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	out := make([]map[string]any, 0)
	for rows.Next() {
		var tid, fileSize, bytesTransferred int64
		var srcID, dstID int
		var initiatedBy *int
		var replaceExisting, cancelRequested bool
		var srcName, dstName, srcPath, dstPath, entryType, sha, mode, status, errMsg, rejReason, reqBy, appBy string
		var createdAt time.Time
		var completedAt, approvedAt *time.Time
		if err := rows.Scan(
			&tid, &srcID, &srcName, &dstID, &dstName,
			&srcPath, &dstPath, &entryType, &replaceExisting,
			&fileSize, &bytesTransferred, &sha, &mode,
			&status, &errMsg, &rejReason,
			&initiatedBy, &reqBy, &appBy,
			&createdAt, &completedAt, &approvedAt, &cancelRequested,
		); err != nil {
			continue
		}
		cancelCode, _ := transferCancelError(u, initiatedBy, status)
		out = append(out, map[string]any{
			"id":                 tid,
			"can_cancel":         cancelCode == 0,
			"source_server_id":   srcID,
			"source_server_name": srcName,
			"target_server_id":   dstID,
			"target_server_name": dstName,
			"source_path":        srcPath,
			"target_path":        dstPath,
			"entry_type":         entryType,
			"replace_existing":   replaceExisting,
			"file_size":          fileSize,
			"bytes_transferred":  bytesTransferred,
			"sha256":             sha,
			"mode":               mode,
			"status":             status,
			"error_message":      errMsg,
			"rejection_reason":   rejReason,
			"initiated_by":       initiatedBy,
			"requested_by_name":  reqBy,
			"approved_by_name":   appBy,
			"created_at":         createdAt,
			"completed_at":       completedAt,
			"approved_at":        approvedAt,
			"cancel_requested":   cancelRequested,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleCancelTransfer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid transfer id")
		return
	}
	lock := &s.transferLocks[id%int64(len(s.transferLocks))]
	lock.Lock()
	defer lock.Unlock()
	var srcID, dstID int
	var prevStatus, effectiveStatus string
	var initiatedBy *int
	err = s.pool.QueryRow(r.Context(), `
		SELECT source_server_id, target_server_id, status, initiated_by, `+transferStatusSQL+`
		FROM file_transfers ft WHERE id=$1
	`, id).Scan(&srcID, &dstID, &prevStatus, &initiatedBy, &effectiveStatus)
	if err != nil {
		writeErr(w, http.StatusNotFound, "Передача не найдена")
		return
	}
	if code, message := transferCancelError(u, initiatedBy, effectiveStatus); code != 0 {
		writeErr(w, code, message)
		return
	}
	// Under the dispatch lock, pending means the sender has not been started.
	// Once dispatched, only the receiver can confirm whether it published the file.
	ctx := context.WithoutCancel(r.Context())
	status, result := "cancelled", "success"
	if effectiveStatus == "transferring" || effectiveStatus == "result_unknown" {
		status, result = "cancel_requested", "started"
	}
	tag, err := s.pool.Exec(ctx, `
		WITH changed AS (
			UPDATE file_transfers SET status=$2::text, cancel_requested_at=now(),
				completed_at=CASE WHEN $2='cancelled' THEN now() END
			WHERE id=$1 AND status=$3
			RETURNING id, source_server_id
		)
		INSERT INTO audit_logs(user_id, username, action, target_server_id, details, result, ip_address)
		SELECT $4, $5, 'p2p_cancel', source_server_id, '№'||id, $6, $7 FROM changed
	`, id, status, prevStatus, u.UserID, u.Username, result, auth.ClientIP(r))
	if err != nil {
		log.Printf("[p2p] cancel %d: %v", id, err)
		writeErr(w, 500, "Ошибка отмены передачи")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusConflict, "Статус передачи изменился. Обновите список")
		return
	}
	if prevStatus != "awaiting_approval" {
		env := shared.Envelope{Type: shared.MsgP2PCancel, Payload: shared.P2PCancelRequest{TransferID: id}}
		_ = s.hub.SendOneWay(srcID, env)
		if err := s.hub.SendOneWay(dstID, env); err != nil && status == "cancel_requested" {
			if _, err := s.pool.Exec(ctx, `UPDATE file_transfers SET status='cancel_unknown' WHERE id=$1 AND status='cancel_requested'`, id); err != nil {
				log.Printf("[p2p] save unconfirmed cancellation %d: %v", id, err)
			}
			status = "cancel_unknown"
		}
	}
	if status != "cancelled" {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": status})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": status})
}

func transferOperation(id int64, srcID int, srcPath, dstPath string) string {
	return fmt.Sprintf("p2p:%d:%d:%q:%q", id, srcID, srcPath, dstPath)
}

func (s *Server) dispatchTransfer(w http.ResponseWriter, r *http.Request, transferID int64, srcID, dstID int, srcPath, dstPath string, replace, approval bool) bool {
	ctx := context.WithoutCancel(r.Context())
	fail := func(message string) bool {
		u := auth.UserFromContext(r.Context())
		tag, err := s.pool.Exec(ctx, `
			WITH changed AS (
				UPDATE file_transfers SET status='failed', error_message=$2, completed_at=now()
				WHERE id=$1 AND status IN ('pending','transferring')
				RETURNING id, source_server_id
			)
			INSERT INTO audit_logs(user_id, username, action, target_server_id, details, result, ip_address)
			SELECT $3, $4, 'p2p_transfer', source_server_id, '№'||id||' · '||$2, 'error', $5 FROM changed
		`, transferID, message, u.UserID, u.Username, auth.ClientIP(r))
		switch {
		case err != nil:
			writeErr(w, 500, "Не удалось обновить статус передачи")
		case tag.RowsAffected() == 0:
			writeErr(w, 409, "Передача уже завершена или отменена")
		default:
			writeErr(w, 502, message)
		}
		return false
	}
	if !s.hub.IsConnected(srcID) || !s.hub.IsConnected(dstID) {
		return fail("Для передачи оба агента должны быть подключены")
	}
	if !s.demo && (!s.hub.SupportsP2PDir(srcID) || !s.hub.SupportsP2PDir(dstID)) {
		return fail("Обновите оба агента до версии 1.3 для передачи файлов и директорий")
	}
	sessionToken := randHex(24)
	listenResp, err := s.hub.SendRequest(r.Context(), dstID, shared.Envelope{
		Type: shared.MsgP2PListen,
		Payload: shared.P2PListenRequest{
			TransferID:   transferID,
			TargetPath:   dstPath,
			Replace:      replace,
			AllowAnyPath: true,
			Token:        sessionToken,
		},
	}, 10*time.Second)
	// Do not hold the lock while waiting for the listener. Cancellation can
	// finish immediately, even when the receiver is slow or disconnected.
	lock := &s.transferLocks[transferID%int64(len(s.transferLocks))]
	lock.Lock()
	defer lock.Unlock()
	cancelReceiver := func() {
		_ = s.hub.SendOneWay(dstID, shared.Envelope{Type: shared.MsgP2PCancel, Payload: shared.P2PCancelRequest{TransferID: transferID}})
	}
	if err != nil {
		cancelReceiver()
		return fail("target agent unreachable: " + err.Error())
	}
	var ready shared.P2PListenReady
	if !decodeAgentResponse(listenResp, shared.MsgP2PListenReady, &ready) || ready.TransferID != transferID {
		ready.Error = "Некорректный ответ приёмника"
	}
	if ready.Exists && !replace {
		// Restore the operator's request, or discard the provisional direct
		// request. A cancelled row must stay terminal in both cases.
		query := `DELETE FROM file_transfers WHERE id=$1 AND status='pending'`
		var operationID int64
		if approval {
			query = `UPDATE file_transfers SET status='awaiting_approval',approved_by=NULL,approved_at=NULL WHERE id=$1 AND status='pending'`
			operationID = transferID
		}
		tag, err := s.pool.Exec(ctx, query, transferID)
		if err != nil {
			writeErr(w, 500, "Не удалось обновить статус передачи")
			return false
		}
		if tag.RowsAffected() == 0 {
			writeErr(w, 409, "Передача уже завершена или отменена")
			return false
		}
		s.confirmations.check(w, r, dstID, transferOperation(operationID, srcID, srcPath, dstPath), "")
		return false
	}
	if ready.Error != "" {
		return fail(ready.Error)
	}
	if r.Context().Err() != nil {
		cancelReceiver()
		return fail("Запрос прерван")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE file_transfers SET status='transferring',last_progress_at=now() WHERE id=$1 AND status='pending'`, transferID)
	if err != nil || tag.RowsAffected() == 0 {
		cancelReceiver()
		if err != nil {
			writeErr(w, 500, "Не удалось обновить статус передачи")
		} else {
			writeErr(w, 409, "Передача уже завершена или отменена")
		}
		return false
	}
	if err := s.hub.SendOneWay(srcID, shared.Envelope{
		Type: shared.MsgP2PSend,
		Payload: shared.P2PSendRequest{
			SupportsPreparation: ready.SupportsPreparation,
			TransferID:          transferID,
			SourcePath:          srcPath,
			TargetAddr:          ready.ListenAddr,
			AllowAnyPath:        true,
			Token:               sessionToken,
			CertSHA256:          ready.CertSHA256,
		},
	}); err != nil {
		cancelReceiver()
		return fail("source agent unreachable: " + err.Error())
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"transfer_id": transferID,
		"status":      "transferring",
		"target_addr": ready.ListenAddr,
	})
	return true
}

func (s *Server) HandleStartTransfer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	var req struct {
		SourceServerID int    `json:"source_server_id"`
		TargetServerID int    `json:"target_server_id"`
		SourcePath     string `json:"source_path"`
		TargetPath     string `json:"target_path"`
		Replace        bool   `json:"replace"`
		Confirmation   string `json:"confirmation"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SourcePath == "" || req.TargetPath == "" {
		writeErr(w, http.StatusBadRequest, "invalid transfer request")
		return
	}
	srcPath := strings.TrimSpace(req.SourcePath)
	dstPath := strings.TrimSpace(req.TargetPath)
	if !shared.P2PPathAllowed(srcPath, true) || !shared.P2PPathAllowed(dstPath, true) ||
		req.SourceServerID == req.TargetServerID || req.SourceServerID <= 0 || req.TargetServerID <= 0 {
		s.audit(r.Context(), &u.UserID, u.Username, "p2p_transfer", nil, "", "Недопустимый путь или совпадение узлов", "denied", auth.ClientIP(r))
		writeErr(w, 400, "Выберите разные серверы и укажите допустимые пути (корневые разделы и /proc, /sys, /dev запрещены)")
		return
	}

	if u.Role != "Administrator" {
		var transferID int64
		err := s.pool.QueryRow(r.Context(), `
			INSERT INTO file_transfers (source_server_id, target_server_id, source_path, target_path, replace_existing, mode, status, initiated_by)
			VALUES ($1, $2, $3, $4, $5, 'agent_to_agent', 'awaiting_approval', $6)
			RETURNING id
		`, req.SourceServerID, req.TargetServerID, srcPath, dstPath, req.Replace, u.UserID).Scan(&transferID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r.Context(), &u.UserID, u.Username, "p2p_request", &req.SourceServerID, "",
			fmt.Sprintf("№%d · %s → сервер %d · %s", transferID, srcPath, req.TargetServerID, dstPath), "started", auth.ClientIP(r))
		writeJSON(w, http.StatusAccepted, map[string]any{
			"transfer_id": transferID,
			"status":      "awaiting_approval",
		})
		return
	}

	replace := req.Replace || req.Confirmation != ""
	if replace && !s.confirmations.check(w, r, req.TargetServerID, transferOperation(0, req.SourceServerID, srcPath, dstPath), req.Confirmation) {
		return
	}
	var transferID int64
	err := s.pool.QueryRow(r.Context(), `
		INSERT INTO file_transfers (source_server_id, target_server_id, source_path, target_path, replace_existing, mode, status, initiated_by, approved_by, approved_at)
		VALUES ($1, $2, $3, $4, $5, 'agent_to_agent', 'pending', $6, $6, now())
		RETURNING id
	`, req.SourceServerID, req.TargetServerID, srcPath, dstPath, replace, u.UserID).Scan(&transferID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.dispatchTransfer(w, r, transferID, req.SourceServerID, req.TargetServerID, srcPath, dstPath, replace, false) {
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "p2p_transfer", &req.SourceServerID, "",
		fmt.Sprintf("№%d · %s → сервер %d · %s", transferID, srcPath, req.TargetServerID, dstPath), "started", auth.ClientIP(r))
}

func (s *Server) HandleApproveTransfer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid transfer id")
		return
	}
	var req struct {
		Replace      *bool  `json:"replace"`
		Confirmation string `json:"confirmation"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	var srcID, dstID int
	var srcPath, dstPath, status string
	var storedReplace bool
	err = s.pool.QueryRow(r.Context(), `
		SELECT source_server_id, target_server_id, source_path, target_path, replace_existing, status
		FROM file_transfers WHERE id=$1
	`, id).Scan(&srcID, &dstID, &srcPath, &dstPath, &storedReplace, &status)
	if err != nil {
		writeErr(w, http.StatusNotFound, "Запрос не найден")
		return
	}
	if status != "awaiting_approval" {
		writeErr(w, http.StatusConflict, "Запрос уже обработан")
		return
	}
	replace := storedReplace || req.Confirmation != ""
	if req.Replace != nil {
		replace = *req.Replace || req.Confirmation != ""
	}
	// Mark approved only when dispatching actually proceeds past confirmation.
	operation := transferOperation(id, srcID, srcPath, dstPath)
	if replace && !s.confirmations.check(w, r, dstID, operation, req.Confirmation) {
		return
	}
	tag, err := s.pool.Exec(r.Context(), `
		UPDATE file_transfers
		SET status='pending', last_progress_at=now(), replace_existing=$2, approved_by=$3, approved_at=now()
		WHERE id=$1 AND status='awaiting_approval'
	`, id, replace, u.UserID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusConflict, "Запрос уже обработан")
		return
	}
	if !s.dispatchTransfer(w, r, id, srcID, dstID, srcPath, dstPath, replace, true) {
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "p2p_approve", &srcID, "",
		fmt.Sprintf("№%d · %s → сервер %d · %s", id, srcPath, dstID, dstPath), "success", auth.ClientIP(r))
}

func (s *Server) HandleRejectTransfer(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid transfer id")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "Некорректная причина отклонения")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > 300 || strings.ContainsRune(reason, 0) {
		writeErr(w, 400, "Укажите причину длиной до 300 символов без нулевых символов")
		return
	}
	var srcID int
	err = s.pool.QueryRow(r.Context(), `
		UPDATE file_transfers
		SET status='rejected', rejected_by=$2, rejection_reason=$3, completed_at=now()
		WHERE id=$1 AND status='awaiting_approval'
		RETURNING source_server_id
	`, id, u.UserID, reason).Scan(&srcID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusConflict, "Запрос уже обработан или не найден")
		return
	}
	if err != nil {
		writeErr(w, 500, "Ошибка сохранения причины отклонения")
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "p2p_reject", &srcID, "",
		fmt.Sprintf("№%d · %s", id, reason), "denied", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Alerts & Gateway ---

func (s *Server) HandleListAlerts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if q.Has("page") && (err != nil || page < 1 || page > 10000000) {
		writeErr(w, 400, "invalid page")
		return
	}
	if page == 0 {
		page = 1
	}
	limit := 100
	order := "ORDER BY a.created_at DESC,a.id DESC"
	if q.Get("active") == "1" {
		order = "WHERE a.status='active' ORDER BY CASE a.severity WHEN 'critical' THEN 0 WHEN 'warning' THEN 1 ELSE 2 END,a.created_at DESC,a.id DESC"
	}
	if q.Has("page") {
		limit = 25
	}
	if q.Get("summary") == "1" {
		limit = 5
		page = 1
	}
	rows, err := s.pool.Query(r.Context(), `
  SELECT a.id,a.server_id,s.name,a.severity,a.rule_name,a.message,a.metric_value,a.threshold_value,a.status,a.created_at,
         count(*) OVER(),(SELECT count(*) FROM alert_events e WHERE e.alert_id=a.id)
  FROM alerts a JOIN servers s ON s.id=a.server_id `+order+" LIMIT $1 OFFSET $2", limit, (page-1)*limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var total int64
	var out []map[string]any
	for rows.Next() {
		var id, events int64
		var sid int
		var sname, sev, rule, msg, status string
		var val, thresh float64
		var created time.Time
		if err := rows.Scan(&id, &sid, &sname, &sev, &rule, &msg, &val, &thresh, &status, &created, &total, &events); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, map[string]any{
			"id":              id,
			"server_id":       sid,
			"server_name":     sname,
			"severity":        sev,
			"rule_name":       rule,
			"event_count":     events,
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
	if err := rows.Err(); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if q.Has("page") || q.Get("summary") == "1" {
		writeJSON(w, 200, map[string]any{"items": out, "total": total, "page": page, "page_size": limit})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) HandleAckAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid alert id")
		return
	}
	err = s.acknowledge(r, &id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.clients.Broadcast(shared.Envelope{Type: shared.MsgLiveAlert, Payload: map[string]string{"status": "acknowledged"}})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleAckAllAlerts(w http.ResponseWriter, r *http.Request) {
	err := s.acknowledge(r, nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.clients.Broadcast(shared.Envelope{Type: shared.MsgLiveAlert, Payload: map[string]string{"status": "acknowledged"}})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) HandleGetGateway(w http.ResponseWriter, r *http.Request) {
	tgTok, tgChat, smtpHost, email := s.gateway.Get()
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"telegram_configured": tgTok != "",
		"telegram_chat_id":    tgChat,
		"smtp_host":           smtpHost,
		"alert_email":         email,
	})
}

func (s *Server) HandleUpdateGateway(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TelegramBotToken string `json:"telegram_bot_token"`
		ClearToken       bool   `json:"clear_token"`
		TelegramChatID   string `json:"telegram_chat_id"`
		SMTPHost         string `json:"smtp_host"`
		AlertEmail       string `json:"alert_email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid payload")
		return
	}
	if strings.ContainsAny(req.AlertEmail+req.SMTPHost+req.TelegramBotToken+req.TelegramChatID, "\r\n") {
		writeErr(w, 400, "Некорректные настройки")
		return
	}
	pool := s.pool
	if s.demo {
		pool = nil
	}
	u := auth.UserFromContext(r.Context())
	err := s.gateway.Save(r.Context(), pool, s.jwtSecret, strings.TrimSpace(req.TelegramBotToken), req.TelegramChatID, req.SMTPHost, req.AlertEmail, req.ClearToken)
	if err != nil {
		s.audit(r.Context(), &u.UserID, u.Username, "gateway_update", nil, "", "", "error", auth.ClientIP(r))
		writeErr(w, 500, "Не удалось сохранить настройки")
		return
	}
	s.audit(r.Context(), &u.UserID, u.Username, "gateway_update", nil, "", "", "success", auth.ClientIP(r))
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

	ctx := r.Context()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, 500, "Ошибка обновления пользователя")
		return
	}
	defer tx.Rollback(context.Background())
	// All role and activation changes share this lock. Read the user and
	// count administrators only after any concurrent change has committed.
	var adminRoleID int
	if err := tx.QueryRow(ctx, `SELECT id FROM roles WHERE name='Administrator' FOR UPDATE`).Scan(&adminRoleID); err != nil {
		writeErr(w, 500, "Ошибка проверки роли администратора")
		return
	}
	var targetName, currentRole string
	var currentActive bool
	err = tx.QueryRow(ctx, `
		SELECT u.username, r.name, u.is_active
		FROM users u JOIN roles r ON r.id = u.role_id
		WHERE u.id = $1 FOR UPDATE OF u
	`, id).Scan(&targetName, &currentRole, &currentActive)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		writeErr(w, 500, "Ошибка чтения пользователя")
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

	if currentActive && currentRole == "Administrator" && (!newActive || newRole != currentRole) {
		var otherAdmin bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM users WHERE role_id=$1 AND is_active AND id<>$2)`, adminRoleID, id).Scan(&otherAdmin)
		if err != nil {
			writeErr(w, 500, "Ошибка проверки администраторов")
			return
		}
		if !otherAdmin {
			writeErr(w, http.StatusConflict, "Нельзя отключить или понизить последнего активного администратора")
			return
		}
	}
	tag, err := tx.Exec(ctx, `
		WITH updated AS (UPDATE users
		SET role_id = (SELECT id FROM roles WHERE name = $2),
		    is_active = $3
		WHERE id = $1 AND EXISTS (SELECT 1 FROM roles WHERE name = $2)
		RETURNING id), revoked AS (DELETE FROM user_sessions WHERE user_id IN (SELECT id FROM updated))
		SELECT id FROM updated
	`, id, newRole, newActive)
	if err != nil {
		writeErr(w, 500, "Ошибка обновления пользователя")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusBadRequest, "invalid role or update failed")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, 500, "Ошибка сохранения пользователя")
		return
	}

	s.clients.Revoke(id, "")
	s.audit(r.Context(), &u.UserID, u.Username, "user_role_update", nil, targetName,
		fmt.Sprintf("role=%s active=%v", newRole, newActive), "success", auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"id":        id,
		"username":  targetName,
		"role":      newRole,
		"is_active": newActive,
	})
}

func csvCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func parseAuditTime(raw string, endOfDay bool) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, time.Local); err == nil {
		if endOfDay {
			return t.AddDate(0, 0, 1), true
		}
		return t, true
	}
	return time.Time{}, false
}

func (s *Server) HandleListAuditLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var conds []string
	var args []any
	add := func(sql string, val any) {
		args = append(args, val)
		conds = append(conds, fmt.Sprintf(sql, len(args)))
	}
	if search := strings.TrimSpace(q.Get("q")); search != "" {
		like := "%" + search + "%"
		args = append(args, like)
		p := len(args)
		conds = append(conds, fmt.Sprintf("(username ILIKE $%d OR action ILIKE $%d OR target_name ILIKE $%d OR details ILIKE $%d OR ip_address ILIKE $%d)", p, p, p, p, p))
	}
	if res := q.Get("result"); res != "" {
		if res != "success" && res != "denied" && res != "error" && res != "started" && res != "unknown" {
			writeErr(w, http.StatusBadRequest, "invalid result filter")
			return
		}
		add("result = $%d", res)
	}
	if raw := q.Get("server_id"); raw != "" {
		sid, err := strconv.Atoi(raw)
		if err != nil || sid <= 0 {
			writeErr(w, http.StatusBadRequest, "invalid server_id")
			return
		}
		add("target_server_id = $%d", sid)
	}
	if raw := q.Get("alert_id"); raw != "" {
		aid, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || aid <= 0 {
			writeErr(w, http.StatusBadRequest, "invalid alert_id")
			return
		}
		add("alert_id = $%d", aid)
	}
	if raw := q.Get("from"); raw != "" {
		t, ok := parseAuditTime(raw, false)
		if !ok {
			writeErr(w, http.StatusBadRequest, "invalid from date")
			return
		}
		add("created_at >= $%d", t)
	}
	if raw := q.Get("to"); raw != "" {
		t, ok := parseAuditTime(raw, true)
		if !ok {
			writeErr(w, http.StatusBadRequest, "invalid to date")
			return
		}
		add("created_at < $%d", t)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	isCSV := q.Get("format") == "csv"
	paged := q.Has("page") && !isCSV
	page := 1
	limit := 200
	if paged {
		p, err := strconv.Atoi(q.Get("page"))
		if err != nil || p < 1 || p > 10000000 {
			writeErr(w, http.StatusBadRequest, "invalid page")
			return
		}
		page = p
		limit = 50
	}
	totalSQL, pagination := "0::bigint", ""
	if !isCSV {
		args = append(args, limit, (page-1)*limit)
		pagination = fmt.Sprintf("LIMIT $%d OFFSET $%d", len(args)-1, len(args))
		if paged {
			totalSQL = "count(*) OVER()"
		}
	}
	rows, err := s.pool.Query(r.Context(), fmt.Sprintf(`
		SELECT id, username, action, target_server_id, target_name, details, result, ip_address, alert_id, created_at, %s
		FROM audit_logs %s ORDER BY created_at DESC, id DESC %s
	`, totalSQL, where, pagination), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	if isCSV {
		// Prepare the entire export before sending a success status. A failed
		// database read must not produce a valid-looking partial download.
		file, err := os.CreateTemp("", "infrapulse-audit-*.csv")
		if err != nil {
			writeErr(w, 500, "Ошибка подготовки CSV")
			return
		}
		defer os.Remove(file.Name())
		defer file.Close()
		if _, err := file.Write([]byte("\xef\xbb\xbf")); err != nil {
			writeErr(w, 500, "Ошибка записи CSV")
			return
		}
		cw := csv.NewWriter(file)
		if err := cw.Write([]string{"ID", "Время", "Пользователь", "Операция", "ID узла", "Узел / Объект", "ID инцидента", "Детали", "Результат", "IP-адрес"}); err != nil {
			writeErr(w, 500, "Ошибка записи CSV")
			return
		}
		for rows.Next() {
			var id, total int64
			var sid *int
			var aid *int64
			var uname, action, tname, details, result, ip string
			var created time.Time
			if err := rows.Scan(&id, &uname, &action, &sid, &tname, &details, &result, &ip, &aid, &created, &total); err != nil {
				writeErr(w, 500, "Ошибка чтения журнала аудита")
				return
			}
			sidStr, aidStr := "", ""
			if sid != nil {
				sidStr = strconv.Itoa(*sid)
			}
			if aid != nil {
				aidStr = strconv.FormatInt(*aid, 10)
			}
			if err := cw.Write([]string{
				strconv.FormatInt(id, 10),
				created.UTC().Format(time.RFC3339),
				csvCell(uname),
				csvCell(action),
				sidStr,
				csvCell(tname),
				aidStr,
				csvCell(details),
				csvCell(result),
				csvCell(ip),
			}); err != nil {
				writeErr(w, 500, "Ошибка записи CSV")
				return
			}
		}
		cw.Flush()
		if rows.Err() != nil || cw.Error() != nil {
			writeErr(w, 500, "Ошибка экспорта журнала аудита")
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="infrapulse-audit.csv"`)
		w.Header().Set("Cache-Control", "private, no-store")
		http.ServeContent(w, r, "infrapulse-audit.csv", time.Time{}, file)
		return
	}

	var total int64
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var sid *int
		var aid *int64
		var uname, action, tname, details, result, ip string
		var created time.Time
		if err := rows.Scan(&id, &uname, &action, &sid, &tname, &details, &result, &ip, &aid, &created, &total); err != nil {
			writeErr(w, 500, "Ошибка чтения журнала аудита")
			return
		}
		out = append(out, map[string]any{
			"id":               id,
			"username":         uname,
			"action":           action,
			"target_server_id": sid,
			"target_name":      tname,
			"details":          details,
			"result":           result,
			"ip_address":       ip,
			"alert_id":         aid,
			"created_at":       created,
		})
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if paged {
		writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": total, "page": page, "page_size": limit})
		return
	}
	writeJSON(w, http.StatusOK, out)
}
