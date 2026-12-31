package workers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"server-monitor/backend/ws"
	"server-monitor/shared"
)

type GatewayConfig struct {
	mu               sync.RWMutex
	TelegramBotToken string `json:"telegram_bot_token"`
	TelegramChatID   string `json:"telegram_chat_id"`
	SMTPHost         string `json:"smtp_host"`
	AlertEmail       string `json:"alert_email"`
}

func (g *GatewayConfig) Get() (string, string, string, string) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.TelegramBotToken, g.TelegramChatID, g.SMTPHost, g.AlertEmail
}

func (g *GatewayConfig) Update(tgToken, tgChat, smtpHost, email string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.TelegramBotToken = tgToken
	g.TelegramChatID = tgChat
	g.SMTPHost = smtpHost
	g.AlertEmail = email
}

type ServiceRunner func(ctx context.Context, serverID int, serviceName string) (string, float64, string)

type MonitorWorker struct {
	latest        func(int) (shared.TelemetryPayload, bool)
	checks        sync.Mutex
	pool          *pgxpool.Pool
	clients       *ws.ClientHub
	gateway       *GatewayConfig
	serviceRunner ServiceRunner
	updateStatus  func(context.Context, int) string
}

func NewMonitorWorker(pool *pgxpool.Pool, clients *ws.ClientHub, gateway *GatewayConfig) *MonitorWorker {
	return &MonitorWorker{
		pool:    pool,
		clients: clients,
		gateway: gateway,
	}
}

func (m *MonitorWorker) SetServiceRunner(fn ServiceRunner) {
	m.serviceRunner = fn
}

func (m *MonitorWorker) Start(ctx context.Context) {
	go m.checksLoop(ctx)
}

func (m *MonitorWorker) SetStatusUpdater(f func(context.Context, int) string) { m.updateStatus = f }

func (m *MonitorWorker) SetTelemetrySource(f func(int) (shared.TelemetryPayload, bool)) { m.latest = f }

func (m *MonitorWorker) RemoveCheck(ctx context.Context, serverID, id int) {
	m.TriggerAlert(ctx, serverID, fmt.Sprintf("check_%d", id), "", 0, 0, "", false)
	m.updateStatus(ctx, serverID)
}

// Acknowledgement silences reminders. Only recovery closes the incident.
// Store a separate event for each scheduled notification, including reminders.
func (m *MonitorWorker) TriggerAlert(ctx context.Context, serverID int, rule, severity string, val, thresh float64, message string, active bool) {
	if !active {
		var previous string
		var reason string
		if strings.HasPrefix(rule, "low_disk_") {
			reason = message
		}
		err := m.pool.QueryRow(ctx, `UPDATE alerts SET status='resolved',resolved_at=now(),
			message=CASE WHEN $3::text='' THEN message ELSE message || ' · ' || $3 END
      WHERE server_id=$1 AND rule_name=$2 AND resolved_at IS NULL AND status<>'resolved' RETURNING message`, serverID, rule, reason).Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return
		}
		if err != nil {
			log.Printf("[alerts] resolve: %v", err)
			return
		}
		m.clients.Broadcast(shared.Envelope{Type: shared.MsgLiveAlert, Payload: map[string]any{"server_id": serverID, "status": "resolved"}})
		recovery := "Восстановление · " + previous
		if reason != "" {
			recovery = "Наблюдение завершено · " + previous
		}
		if rule == "agent_offline" && message != "" {
			recovery = message
		}
		go m.sendTelegram(recovery)
		go m.sendEmail(recovery)
		return
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		log.Printf("[alerts] begin: %v", err)
		return
	}
	defer tx.Rollback(ctx)
	if rule == "agent_offline" {
		// A delayed disconnect callback must not open an incident after
		// a replacement connection has already reported recovery.
		var connected bool
		err := tx.QueryRow(ctx, `SELECT is_connected FROM agents WHERE server_id=$1 FOR UPDATE`, serverID).Scan(&connected)
		if errors.Is(err, pgx.ErrNoRows) || connected {
			return
		}
		if err != nil {
			log.Printf("[alerts] connection state: %v", err)
			return
		}
	}
	var id int64
	var status string
	var sample *shared.TelemetryPayload
	if m.latest != nil {
		if t, ok := m.latest(serverID); ok {
			sample = &t
		}
	}
	err = tx.QueryRow(ctx, `
   INSERT INTO alerts(server_id,rule_name,severity,metric_value,threshold_value,message,snapshot)
   VALUES($1,$2,$3,$4,$5,$6,jsonb_build_object('telemetry',$7::jsonb,'checks',COALESCE(
     (SELECT jsonb_agg(jsonb_build_object('target',target,'check_type',check_type,'status',status,'latency_ms',latency_ms)) FROM checks WHERE server_id=$1),'[]'::jsonb)))
   ON CONFLICT(server_id,rule_name) WHERE resolved_at IS NULL AND status<>'resolved' DO UPDATE
     SET message=excluded.message, metric_value=excluded.metric_value,severity=excluded.severity
   RETURNING id,status`, serverID, rule, severity, val, thresh, message, sample).Scan(&id, &status)
	if err != nil {
		log.Printf("[alerts] incident: %v", err)
		return
	}
	tag, err := tx.Exec(ctx, `INSERT INTO alert_events(alert_id,message)
   SELECT $1,$2 WHERE $3::text='active' AND NOT EXISTS(
      SELECT FROM alert_events WHERE alert_id=$1 AND created_at>now()-interval '2 minutes')`, id, message, status)
	if err != nil {
		log.Printf("[alerts] event: %v", err)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		log.Printf("[alerts] commit: %v", err)
		return
	}
	if tag.RowsAffected() == 0 {
		return
	}
	m.clients.Broadcast(shared.Envelope{Type: shared.MsgLiveAlert, Payload: map[string]any{"id": id, "server_id": serverID, "severity": severity, "rule_name": rule, "message": message}})
	go m.sendTelegram(message)
	go m.sendEmail(message)
}

func (m *MonitorWorker) sendEmail(text string) {
	_, _, smtpHost, toEmail := m.gateway.Get()
	if smtpHost == "" || toEmail == "" {
		return
	}
	hostOnly, _, err := net.SplitHostPort(smtpHost)
	if err != nil {
		hostOnly = smtpHost
		smtpHost = net.JoinHostPort(smtpHost, "587")
	}
	from := os.Getenv("SMTP_FROM")
	if from == "" {
		from = "alerts@infrapulse.local"
	}
	var smtpAuth smtp.Auth
	if user, pass := os.Getenv("SMTP_USER"), os.Getenv("SMTP_PASS"); user != "" {
		smtpAuth = smtp.PlainAuth("", user, pass, hostOnly)
	}
	msg := []byte(fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: [InfraPulse] Alert\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		from, toEmail, text,
	))
	if err := smtp.SendMail(smtpHost, smtpAuth, from, []string{toEmail}, msg); err != nil {
		log.Printf("[alerts] smtp send error: %v", err)
	}
}

func (m *MonitorWorker) sendTelegram(text string) {
	tok, chatID, _, _ := m.gateway.Get()
	if tok == "" || chatID == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{
		"chat_id": chatID,
		"text":    "[ServerMonitor] " + text,
	})
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", tok)
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Printf("[alerts] telegram send error")
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("[alerts] telegram: HTTP %d", resp.StatusCode)
	}
}

func (m *MonitorWorker) checksLoop(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	m.runAllChecks(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.runAllChecks(ctx)
		}
	}
}

func (m *MonitorWorker) runAllChecks(ctx context.Context) {
	m.RunChecks(ctx, 0)
}

func (m *MonitorWorker) RunChecks(ctx context.Context, onlyServerID int) {
	m.checks.Lock()
	defer m.checks.Unlock()
	query := `
		SELECT c.id, c.server_id, s.name, c.check_type, c.target, c.port
		FROM checks c
		JOIN servers s ON s.id = c.server_id
	`
	var args []any
	if onlyServerID > 0 {
		query += ` WHERE c.server_id = $1`
		args = append(args, onlyServerID)
	}
	rows, err := m.pool.Query(ctx, query, args...)
	if err != nil {
		return
	}
	defer rows.Close()

	type chk struct {
		id         int
		serverID   int
		serverName string
		checkType  string
		target     string
		port       int
	}
	var list []chk
	for rows.Next() {
		var c chk
		if err := rows.Scan(&c.id, &c.serverID, &c.serverName, &c.checkType, &c.target, &c.port); err == nil {
			list = append(list, c)
		}
	}

	rows.Close()
	checkedServers := make(map[int]bool)
	var running sync.WaitGroup
	limit := make(chan struct{}, 5)
	for _, c := range list {
		checkedServers[c.serverID] = true
		limit <- struct{}{}
		running.Add(1)
		go func() {
			defer running.Done()
			defer func() { <-limit }()
			var status string
			var latency float64
			var errMsg string
			if c.checkType == "service" && m.serviceRunner != nil {
				status, latency, errMsg = m.serviceRunner(ctx, c.serverID, c.target)
			} else {
				status, latency, errMsg = executeCheck(c.checkType, c.target, c.port)
			}
			if status == "skipped" {
				if _, err := m.pool.Exec(ctx, `UPDATE checks SET error_message=$2 WHERE id=$1`, c.id, errMsg); err != nil {
					log.Printf("[checks] skipped service %d: %v", c.id, err)
				}
				return
			}
			tag, err := m.pool.Exec(ctx, `UPDATE checks SET status=$2,latency_ms=$3,error_message=$4,last_checked_at=now() WHERE id=$1`, c.id, status, latency, errMsg)
			if err != nil || tag.RowsAffected() == 0 {
				return
			}
			m.TriggerAlert(ctx, c.serverID, fmt.Sprintf("check_%d", c.id), "warning", 0, 1,
				fmt.Sprintf("%s: сбой проверки %s (%s): %s", c.serverName, c.checkType, c.target, errMsg), status == "fail" || status == "warn")
		}()
	}
	running.Wait()
	for sid := range checkedServers {
		m.updateStatus(ctx, sid)
	}
}

func executeCheck(checkType, target string, port int) (string, float64, string) {
	start := time.Now()
	switch checkType {
	case "tcp":
		addr := net.JoinHostPort(target, fmt.Sprintf("%d", port))
		conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
		lat := float64(time.Since(start).Milliseconds())
		if err != nil {
			return "fail", lat, err.Error()
		}
		conn.Close()
		return "ok", lat, ""

	case "http":
		urlTarget := strings.TrimSpace(target)
		if !strings.HasPrefix(urlTarget, "http://") && !strings.HasPrefix(urlTarget, "https://") {
			urlTarget = "https://" + urlTarget
		}
		client := &http.Client{Timeout: 4 * time.Second}
		resp, err := client.Get(urlTarget)
		lat := float64(time.Since(start).Milliseconds())
		if err != nil {
			return "fail", lat, err.Error()
		}
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return "warn", lat, fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "ok", lat, ""

	case "icmp":
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("ping", "-n", "1", "-w", "2000", target)
		} else {
			cmd = exec.Command("ping", "-c", "1", "-W", "2", target)
		}
		err := cmd.Run()
		lat := float64(time.Since(start).Milliseconds())
		if err != nil {
			return "fail", lat, "ping timeout/unreachable"
		}
		return "ok", lat, ""

	default:
		return "unknown", 0, "unsupported check type"
	}
}
