package workers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	pool          *pgxpool.Pool
	clients       *ws.ClientHub
	gateway       *GatewayConfig
	serviceRunner ServiceRunner
	cooldownMu    sync.Mutex
	cooldowns     map[string]time.Time
}

func NewMonitorWorker(pool *pgxpool.Pool, clients *ws.ClientHub, gateway *GatewayConfig) *MonitorWorker {
	return &MonitorWorker{
		pool:      pool,
		clients:   clients,
		gateway:   gateway,
		cooldowns: make(map[string]time.Time),
	}
}

func (m *MonitorWorker) SetServiceRunner(fn ServiceRunner) {
	m.serviceRunner = fn
}

func (m *MonitorWorker) Start(ctx context.Context) {
	go m.checksLoop(ctx)
}

func (m *MonitorWorker) TriggerAlert(ctx context.Context, serverID int, serverName, rule, severity string, val, thresh float64, message string) {
	key := fmt.Sprintf("%d:%s", serverID, rule)
	m.cooldownMu.Lock()
	last, exists := m.cooldowns[key]
	if exists && time.Since(last) < 2*time.Minute {
		m.cooldownMu.Unlock()
		return
	}
	m.cooldowns[key] = time.Now()
	m.cooldownMu.Unlock()

	var alertID int64
	err := m.pool.QueryRow(ctx, `
		INSERT INTO alerts (server_id, severity, rule_name, message, metric_value, threshold_value, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'active')
		RETURNING id
	`, serverID, severity, rule, message, val, thresh).Scan(&alertID)
	if err != nil {
		return
	}

	m.clients.Broadcast(shared.Envelope{
		Type: shared.MsgLiveAlert,
		Payload: map[string]any{
			"id":        alertID,
			"server_id": serverID,
			"severity":  severity,
			"rule_name": rule,
			"message":   message,
		},
	})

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
	resp, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Printf("[alerts] telegram send error: %v", err)
		return
	}
	resp.Body.Close()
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

	failedServers := make(map[int]bool)
	for _, c := range list {
		var status string
		var latency float64
		var errMsg string
		if c.checkType == "service" && m.serviceRunner != nil {
			status, latency, errMsg = m.serviceRunner(ctx, c.serverID, c.target)
		} else {
			status, latency, errMsg = executeCheck(c.checkType, c.target, c.port)
		}
		_, _ = m.pool.Exec(ctx, `
			UPDATE checks SET status = $2, latency_ms = $3, error_message = $4, last_checked_at = NOW()
			WHERE id = $1
		`, c.id, status, latency, errMsg)
		if status == "fail" {
			failedServers[c.serverID] = true
			m.TriggerAlert(ctx, c.serverID, c.serverName, "check_"+c.checkType, "warning", 0, 1,
				fmt.Sprintf("%s: сбой проверки %s (%s): %s", c.serverName, c.checkType, c.target, errMsg))
		}
	}

	for sid := range failedServers {
		tag, err := m.pool.Exec(ctx, `UPDATE servers SET status = 'warning', updated_at = NOW() WHERE id = $1 AND status = 'online'`, sid)
		if err == nil && tag.RowsAffected() > 0 {
			m.clients.Broadcast(shared.Envelope{
				Type:    shared.MsgServerStatus,
				Payload: map[string]any{"server_id": sid, "status": "warning"},
			})
		}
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
