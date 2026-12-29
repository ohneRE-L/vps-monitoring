package ws

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"server-monitor/shared"
)

func (h *AgentHub) recordTelemetry(ctx context.Context, ac *agentConn, serverName string, env shared.Envelope) error {
	b, err := json.Marshal(env.Payload)
	if err != nil {
		return err
	}
	var t shared.TelemetryPayload
	if err := json.Unmarshal(b, &t); err != nil {
		return err
	}
	id := ac.serverID
	t.ServerID = id
	now := time.Now().UTC()
	if t.Timestamp.IsZero() {
		t.Timestamp = now
	}
	if t.Timestamp.After(now.Add(30 * time.Second)) {
		return errors.New("agent clock is ahead of server")
	}
	sample := t.Timestamp.UTC().Format(time.RFC3339Nano)
	var fresh bool
	err = h.pool.QueryRow(ctx, `WITH inserted AS (
		INSERT INTO metrics (server_id,cpu_percent,load_avg_1,load_avg_5,load_avg_15,
		mem_used_mb,mem_total_mb,mem_percent,swap_used_mb,swap_total_mb,
		disk_used_gb,disk_total_gb,disk_percent,disk_read_mbps,disk_write_mbps,
		net_rx_mbps,net_tx_mbps,net_rx_packets,net_tx_packets,process_count,uptime_sec,recorded_at,sample_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23)
		ON CONFLICT DO NOTHING RETURNING id)
		SELECT EXISTS(SELECT FROM inserted) AND NOT EXISTS(SELECT FROM metrics WHERE server_id=$1 AND recorded_at>$22)`,
		id, t.CPUPercent, t.LoadAvg1, t.LoadAvg5, t.LoadAvg15, t.MemUsedMB, t.MemTotalMB, t.MemPercent, t.SwapUsedMB, t.SwapTotalMB,
		t.DiskUsedGB, t.DiskTotalGB, t.DiskPercent, t.DiskReadMBps, t.DiskWriteMBps, t.NetRxMBps, t.NetTxMBps,
		int64(t.NetRxPackets), int64(t.NetTxPackets), t.ProcessCount, int64(t.UptimeSec), t.Timestamp, sample).Scan(&fresh)
	if err != nil {
		return err
	}
	if !fresh || now.Sub(t.Timestamp) > 30*time.Second {
		return nil
	}
	h.mu.RLock()
	if h.agents[id] != ac {
		h.mu.RUnlock()
		return nil
	}
	h.latestMu.Lock()
	previous := h.latest[id]
	if !t.Timestamp.After(previous.Timestamp) {
		h.latestMu.Unlock()
		h.mu.RUnlock()
		return nil
	}
	h.latest[id] = t
	h.latestMu.Unlock()
	h.mu.RUnlock()
	_ = ac.conn.SetReadDeadline(now.Add(30 * time.Second))
	if _, err := h.pool.Exec(ctx, `UPDATE servers SET uptime_sec=$2,updated_at=now() WHERE id=$1`, id, int64(t.UptimeSec)); err != nil {
		return err
	}
	if _, err := h.pool.Exec(ctx, `UPDATE agents SET last_seen_at=now() WHERE server_id=$1`, id); err != nil {
		return err
	}
	if h.onAlert != nil {
		if previous.Timestamp.IsZero() {
			h.onAlert(ctx, id, "agent_offline", "info", 1, 1, serverName+" · связь с агентом восстановлена", false)
		}
		if err := h.resourceAlerts(ctx, ac, serverName, t); err != nil {
			return err
		}
	}
	status := h.RefreshStatus(ctx, id)
	h.clients.Broadcast(shared.Envelope{Type: shared.MsgLiveTelemetry, Payload: struct {
		shared.TelemetryPayload
		Status string `json:"status"`
	}{t, status}})
	return nil
}

func (h *AgentHub) resourceAlerts(ctx context.Context, ac *agentConn, name string, t shared.TelemetryPayload) error {
	rules, err := Rules(ctx, h.pool, t.ServerID)
	if err != nil {
		return err
	}
	if ac.thresholds == nil {
		ac.thresholds = make(map[string]*thresholdState)
		rows, err := h.pool.Query(ctx, `SELECT rule_name FROM alerts WHERE server_id=$1 AND resolved_at IS NULL AND status<>'resolved'`, t.ServerID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				return err
			}
			ac.thresholds[key] = &thresholdState{active: true}
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	warning := false
	alert := func(metric, key, severity, label string, value float64) {
		rule := rules[metric]
		state := ac.thresholds[key]
		if state == nil {
			state = &thresholdState{}
			ac.thresholds[key] = state
		}
		wasActive := state.active
		active := state.observe(t.Timestamp, rule, value)
		if active || wasActive {
			h.onAlert(ctx, t.ServerID, key, severity, value, rule.Threshold, fmt.Sprintf("%s · %s %.1f%% при пороге %.1f%%", name, label, value, rule.Threshold), active)
		}
		warning = warning || active
	}
	alert("cpu", "high_cpu", "warning", "Загрузка CPU", t.CPUPercent)
	alert("ram", "high_ram", "warning", "Занято памяти", t.MemPercent)
	root := t.DiskPercent
	seen := map[string]bool{}
	for _, d := range t.Disks {
		mount := d.Mountpoint
		if mount == "/" || strings.EqualFold(mount, "C:\\") {
			root = max(root, d.UsedPercent)
			continue
		}
		if mount == "" || seen[mount] {
			continue
		}
		seen[mount] = true
		key := fmt.Sprintf("low_disk_%x", sha256.Sum256([]byte(mount)))[:41]
		alert("disk", key, "critical", "Раздел "+mount, d.UsedPercent)
	}
	alert("disk", "low_disk", "critical", "Основной диск", root)
	ac.warning.Store(warning)
	return nil
}
