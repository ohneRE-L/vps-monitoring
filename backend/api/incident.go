package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"server-monitor/backend/auth"
	"server-monitor/backend/ws"
	"server-monitor/shared"
)

func (s *Server) acknowledge(r *http.Request, id *int64) error {
	u := auth.UserFromContext(r.Context())
	_, err := s.pool.Exec(r.Context(), `WITH changed AS (
		UPDATE alerts SET status='acknowledged',acknowledged_by=$2,acknowledged_at=now()
		WHERE status='active' AND ($1::bigint IS NULL OR id=$1) RETURNING id,server_id)
		INSERT INTO audit_logs(user_id,username,action,target_server_id,details,result,ip_address,alert_id)
		SELECT $3,$2,'alert_ack',server_id,'№'||id,'success',$4,id FROM changed`, id, u.Username, u.UserID, auth.ClientIP(r))
	return err
}

func (s *Server) HandleIncident(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid incident")
		return
	}
	var result json.RawMessage
	err = s.pool.QueryRow(r.Context(), `SELECT jsonb_build_object(
		'id',a.id,'server_id',a.server_id,'server_name',s.name,'rule_name',a.rule_name,'message',a.message,'status',a.status,
		'created_at',a.created_at,'acknowledged_at',a.acknowledged_at,'acknowledged_by',a.acknowledged_by,
		'resolved_at',a.resolved_at,'snapshot',a.snapshot,
		'history',COALESCE((SELECT jsonb_agg(jsonb_build_object('recorded_at',m.recorded_at,'cpu_percent',m.cpu_percent,
			'mem_percent',m.mem_percent,'disk_percent',CASE WHEN left(a.rule_name,9)='low_disk_'
				THEN m.partition_usage->a.rule_name ELSE to_jsonb(m.disk_percent) END,
			'net_rx_mbps',m.net_rx_mbps,'net_tx_mbps',m.net_tx_mbps)
			ORDER BY m.recorded_at) FROM metrics m WHERE m.server_id=a.server_id AND m.recorded_at BETWEEN
			a.created_at-interval '5 minutes' AND a.created_at+interval '5 minutes'),'[]'::jsonb),
		'services',COALESCE((SELECT jsonb_agg(target ORDER BY target) FROM checks WHERE server_id=a.server_id AND check_type='service'),'[]'::jsonb),
		'actions',COALESCE((SELECT jsonb_agg(jsonb_build_object('created_at',created_at,'username',username,'details',details,'result',result)
			ORDER BY created_at) FROM audit_logs WHERE alert_id=a.id AND action='service_action' AND $2),'[]'::jsonb))
		FROM alerts a JOIN servers s ON s.id=a.server_id WHERE a.id=$1`, id, auth.UserFromContext(r.Context()).Role == "Administrator").Scan(&result)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "Инцидент не найден")
		return
	}
	if err != nil {
		writeErr(w, 500, "Ошибка загрузки инцидента")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, result)
}

func (s *Server) HandleIncidentService(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var req struct {
		Service      string `json:"service"`
		Action       string `json:"action"`
		Confirmation string `json:"confirmation"`
	}
	if err != nil || json.NewDecoder(r.Body).Decode(&req) != nil || !shared.ValidServiceName(req.Service) {
		writeErr(w, 400, "Некорректное имя службы")
		return
	}
	var serverID int
	var name string
	err = s.pool.QueryRow(r.Context(), `SELECT a.server_id,s.name FROM alerts a JOIN servers s ON s.id=a.server_id
		WHERE a.id=$1 AND a.resolved_at IS NULL AND EXISTS(SELECT FROM checks WHERE server_id=a.server_id AND check_type='service' AND target=$2)`, id, req.Service).Scan(&serverID, &name)
	if err != nil {
		writeErr(w, 409, "Инцидент закрыт или служба отсутствует в проверках")
		return
	}
	change := req.Action == "start" || req.Action == "stop" || req.Action == "restart"
	if req.Action != "status" && (!change || u.Role != "Administrator") {
		writeErr(w, 403, "Действие запрещено")
		return
	}
	if change && !s.confirmations.check(w, r, serverID, fmt.Sprintf("incident:%d:%s:%s", id, req.Action, req.Service), req.Confirmation) {
		return
	}
	// Persist the operation before dispatch. A crash during execution leaves
	// the original audit row available for reconciliation.
	details := req.Service + " · " + req.Action
	var auditID int64
	err = s.pool.QueryRow(r.Context(), `INSERT INTO audit_logs(user_id,username,action,target_server_id,target_name,details,result,ip_address,alert_id)
		VALUES($1,$2,'service_action',$3,$4,$5,'started',$6,$7) RETURNING id`,
		u.UserID, u.Username, serverID, name, details, auth.ClientIP(r), id).Scan(&auditID)
	if err != nil {
		writeErr(w, 500, "Не удалось записать действие в журнал")
		return
	}
	resp, err := s.hub.SendRequest(r.Context(), serverID, shared.Envelope{Type: shared.MsgExecCommand, Payload: shared.ExecCommandRequest{
		Command: "systemctl " + req.Action + " " + req.Service, Role: u.Role, Confirmed: change, TimeoutSec: 30}}, 35*time.Second)
	var result shared.ExecCommandResult
	status := "success"
	valid := err == nil && decodeAgentResponse(resp, shared.MsgCommandResult, &result)
	if !valid || result.ExitCode != 0 || result.Error != "" {
		status = "error"
	}
	if valid {
		details += fmt.Sprintf(" · exit=%d · %d мс", result.ExitCode, result.DurationMs)
	} else if err == nil || errors.Is(err, ws.ErrOutcomeUnknown) {
		status = "unknown"
	} else {
		details += " · " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	_, auditErr := s.pool.Exec(ctx, `UPDATE audit_logs SET details=$2,result=$3 WHERE id=$1`, auditID, details, status)
	if auditErr != nil {
		writeErr(w, 500, "Не удалось записать действие в журнал")
		return
	}
	if !valid {
		if status == "unknown" {
			writeErr(w, 502, ws.ErrOutcomeUnknown.Error())
		} else {
			writeErr(w, 502, err.Error())
		}
		return
	}
	writeJSON(w, 200, result)
}

func (s *Server) HandleRules(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid server id")
		return
	}
	if r.Method == http.MethodGet {
		rules, err := ws.Rules(r.Context(), s.pool, id)
		if err != nil {
			writeErr(w, 500, "Ошибка загрузки порогов")
			return
		}
		writeJSON(w, 200, rules)
		return
	}
	var rule ws.Rule
	if json.NewDecoder(r.Body).Decode(&rule) != nil || (rule.Metric != "cpu" && rule.Metric != "ram" && rule.Metric != "disk") ||
		rule.Threshold <= 0 || rule.Threshold > 100 || rule.Recovery < 0 || rule.Recovery > rule.Threshold || rule.Delay < 0 || rule.Delay > 3600 {
		writeErr(w, 400, "Проверьте порог, уровень восстановления и длительность")
		return
	}
	var serverName string
	err = s.pool.QueryRow(r.Context(), `SELECT name FROM servers WHERE id=$1`, id).Scan(&serverName)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "Сервер не найден")
		return
	}
	if err != nil {
		writeErr(w, 500, "Ошибка проверки сервера")
		return
	}
	_, err = s.pool.Exec(r.Context(), `INSERT INTO alert_rules(server_id,metric,threshold,recovery,delay_sec) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT(server_id,metric) DO UPDATE SET threshold=excluded.threshold,recovery=excluded.recovery,delay_sec=excluded.delay_sec`, id, rule.Metric, rule.Threshold, rule.Recovery, rule.Delay)
	if err != nil {
		writeErr(w, 500, "Ошибка сохранения порогов")
		return
	}
	u := auth.UserFromContext(r.Context())
	s.audit(r.Context(), &u.UserID, u.Username, "rule_update", &id, serverName, fmt.Sprintf("%s · %.1f%% / %.1f%% · %d с", rule.Metric, rule.Threshold, rule.Recovery, rule.Delay), "success", auth.ClientIP(r))
	writeJSON(w, 200, rule)
}
