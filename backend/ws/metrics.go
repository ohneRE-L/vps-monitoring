package ws

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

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
	t.Timestamp = t.Timestamp.UTC()
	sample := t.Timestamp.Format(time.RFC3339Nano)
	lock := h.statusLock(id)
	lock.Lock()
	defer lock.Unlock()
	h.mu.RLock()
	current := h.agents[id] == ac
	h.mu.RUnlock()
	if !current {
		return nil
	}
	previous, _ := h.LatestTelemetry(id)
	partitions := make(map[string]float64)
	for _, d := range t.Disks {
		if d.Mountpoint != "" && d.Mountpoint != "/" && !strings.EqualFold(d.Mountpoint, "C:\\") {
			partitions[partitionRule(d.Mountpoint)] = d.UsedPercent
		}
	}
	// Historical samples are kept for charts, but must not change the
	// current status or close incidents raised by a newer sample.
	fresh := now.Sub(t.Timestamp) <= 30*time.Second && t.Timestamp.After(previous.Timestamp)
	err = pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
		INSERT INTO metrics (server_id,cpu_percent,load_avg_1,load_avg_5,load_avg_15,
		mem_used_mb,mem_total_mb,mem_percent,swap_used_mb,swap_total_mb,
		disk_used_gb,disk_total_gb,disk_percent,disk_read_mbps,disk_write_mbps,
		net_rx_mbps,net_tx_mbps,net_rx_packets,net_tx_packets,process_count,uptime_sec,recorded_at,sample_id,processed,partition_usage)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)
		ON CONFLICT DO NOTHING`,
			id, t.CPUPercent, t.LoadAvg1, t.LoadAvg5, t.LoadAvg15, t.MemUsedMB, t.MemTotalMB, t.MemPercent, t.SwapUsedMB, t.SwapTotalMB,
			t.DiskUsedGB, t.DiskTotalGB, t.DiskPercent, t.DiskReadMBps, t.DiskWriteMBps, t.NetRxMBps, t.NetTxMBps,
			int64(t.NetRxPackets), int64(t.NetTxPackets), t.ProcessCount, int64(t.UptimeSec), t.Timestamp, sample, !fresh, partitions)
		if err != nil || (!fresh && tag.RowsAffected() == 1) {
			return err
		}
		var unfinished, newest bool
		err = tx.QueryRow(ctx, `SELECT NOT processed, NOT EXISTS(
			SELECT FROM metrics WHERE server_id=$1 AND recorded_at>$3)
			FROM metrics WHERE server_id=$1 AND sample_id=$2 FOR UPDATE`, id, sample, t.Timestamp).Scan(&unfinished, &newest)
		fresh = fresh && newest && unfinished
		if err != nil || !unfinished {
			return err
		}
		if !fresh && tag.RowsAffected() == 1 {
			_, err := tx.Exec(ctx, `UPDATE metrics SET processed=true WHERE server_id=$1 AND sample_id=$2`, id, sample)
			return err
		}
		if !fresh {
			return recoverHistoricalSample(ctx, tx, serverName, t, sample)
		}
		if _, err := tx.Exec(ctx, `UPDATE servers SET uptime_sec=$2,updated_at=now() WHERE id=$1`, id, int64(t.UptimeSec)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE agents SET last_seen_at=now() WHERE server_id=$1`, id)
		return err
	})
	if err != nil {
		return err
	}
	if !fresh {
		return nil
	}
	h.latestMu.Lock()
	h.latest[id] = t
	h.latestMu.Unlock()
	_ = ac.conn.SetReadDeadline(now.Add(30 * time.Second))
	if h.onAlert != nil {
		if previous.Timestamp.IsZero() || ac.offlinePending {
			h.onAlert(ctx, id, "agent_offline", "info", 1, 1, serverName+" · связь с агентом восстановлена", false)
			ac.offlinePending, err = h.incidentOpen(ctx, id, "agent_offline")
			if err != nil {
				return err
			}
		}
		if err := h.resourceAlerts(ctx, ac, serverName, t, partitions); err != nil {
			return err
		}
	}
	if _, err := h.pool.Exec(ctx, `UPDATE metrics SET processed=true WHERE server_id=$1 AND sample_id=$2`, id, sample); err != nil {
		return err
	}
	status := h.refreshStatus(ctx, id)
	h.clients.Broadcast(shared.Envelope{Type: shared.MsgLiveTelemetry, Payload: struct {
		shared.TelemetryPayload
		Status string `json:"status"`
	}{t, status}})
	return nil
}

func (h *AgentHub) incidentOpen(ctx context.Context, id int, key string) (bool, error) {
	var open bool
	err := h.pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM alerts WHERE server_id=$1 AND rule_name=$2
		AND resolved_at IS NULL AND status<>'resolved')`, id, key).Scan(&open)
	return open, err
}

func partitionRule(mount string) string {
	return fmt.Sprintf("low_disk_%x", sha256.Sum256([]byte(mount)))[:41]
}

// Only an unfinished replay can create historical incidents. Commit the
// evidence and the processed flag together, without changing live state.
func recoverHistoricalSample(ctx context.Context, tx pgx.Tx, name string, t shared.TelemetryPayload, sample string) error {
	rules, err := Rules(ctx, tx, t.ServerID)
	if err != nil {
		return err
	}
	err = eachResource(t, func(metric, key, severity, label string, value float64) error {
		rule := rules[metric]
		if value <= rule.Threshold || rule.Delay > 0 {
			return nil
		}
		message := fmt.Sprintf("%s · %s %.1f%% при пороге %.1f%% · восстановлено из повторного замера", name, label, value, rule.Threshold)
		_, err := tx.Exec(ctx, `INSERT INTO alerts(server_id,rule_name,severity,metric_value,threshold_value,message,status,created_at,resolved_at,snapshot)
			SELECT $1,$2::varchar,$3,$4,$5,$6,'resolved',$7::timestamptz,$7,jsonb_build_object('telemetry',$8::jsonb)
			WHERE NOT EXISTS (SELECT FROM alerts WHERE server_id=$1 AND rule_name=$2 AND
				((created_at<=$7 AND coalesce(resolved_at,$7)>=$7) OR snapshot->'telemetry'->>'timestamp'=$9::text))`,
			t.ServerID, key, severity, value, rule.Threshold, message, t.Timestamp, t, sample)
		return err
	})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE metrics SET processed=true WHERE server_id=$1 AND sample_id=$2`, t.ServerID, sample)
	return err
}

func (h *AgentHub) resourceAlerts(ctx context.Context, ac *agentConn, name string, t shared.TelemetryPayload, partitions map[string]float64) error {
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
	alert := func(metric, key, severity, label string, value float64) error {
		rule := rules[metric]
		state := ac.thresholds[key]
		if state == nil {
			state = &thresholdState{}
			ac.thresholds[key] = state
		}
		state.missing = false
		wasActive := state.active
		active := state.observe(t.Timestamp, rule, value)
		if active || wasActive {
			var message string
			if active {
				message = fmt.Sprintf("%s · %s %.1f%% при пороге %.1f%%", name, label, value, rule.Threshold)
			}
			h.onAlert(ctx, t.ServerID, key, severity, value, rule.Threshold, message, active)
		}
		// Only commit a transition in memory once it is visible in the DB.
		// A failed close remains active and is retried on the next sample.
		if active != wasActive {
			open, err := h.incidentOpen(ctx, t.ServerID, key)
			if err != nil {
				return err
			}
			state.active = open
			if active && !open {
				return fmt.Errorf("incident %s was not saved", key)
			}
		}
		warning = warning || state.active
		return nil
	}
	if err := eachResource(t, alert); err != nil {
		return err
	}
	for key, state := range ac.thresholds {
		if !strings.HasPrefix(key, "low_disk_") {
			continue
		}
		if _, seen := partitions[key]; seen {
			continue
		}
		if !state.active {
			delete(ac.thresholds, key)
			continue
		}
		// Older agents and incomplete scans cannot confirm removal.
		// Require two consecutive complete inventories without the mount.
		if t.DisksComplete && state.missing {
			h.onAlert(ctx, t.ServerID, key, "", 0, 0, "Раздел отключён", false)
			open, err := h.incidentOpen(ctx, t.ServerID, key)
			if err != nil {
				return err
			}
			if !open {
				delete(ac.thresholds, key)
				continue
			}
		} else if !state.missing {
			_, err := h.pool.Exec(ctx, `UPDATE alerts SET message=message || ' · Нет данных'
				WHERE server_id=$1 AND rule_name=$2 AND resolved_at IS NULL AND message NOT LIKE '% · Нет данных'`, t.ServerID, key)
			if err != nil {
				return err
			}
		}
		state.missing = t.DisksComplete
		warning = true
	}
	ac.warning.Store(warning)
	return nil
}

func eachResource(t shared.TelemetryPayload, alert func(metric, key, severity, label string, value float64) error) error {
	if err := alert("cpu", "high_cpu", "warning", "Загрузка CPU", t.CPUPercent); err != nil {
		return err
	}
	if err := alert("ram", "high_ram", "warning", "Занято памяти", t.MemPercent); err != nil {
		return err
	}
	root := t.DiskPercent
	for _, d := range t.Disks {
		mount := d.Mountpoint
		if mount == "/" || strings.EqualFold(mount, "C:\\") {
			root = max(root, d.UsedPercent)
			continue
		}
		if mount == "" {
			continue
		}
		if err := alert("disk", partitionRule(mount), "critical", "Раздел "+mount, d.UsedPercent); err != nil {
			return err
		}
	}
	return alert("disk", "low_disk", "critical", "Основной диск", root)
}
