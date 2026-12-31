package api

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A period is a time range. Only the unbounded sparkline endpoint uses a
// latest-N query. Keep the peaks of paired readings together (RX + TX, I/O).
var metricWindows = map[string]time.Duration{
	"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour,
}

const metricColumns = "cpu_percent, load_avg_1, mem_used_mb, mem_total_mb, mem_percent, swap_used_mb, swap_total_mb, disk_used_gb, disk_total_gb, disk_percent, disk_read_mbps, disk_write_mbps, net_rx_mbps, net_tx_mbps, process_count, uptime_sec"

func aggregateMetricsSQL() string {
	columns := []string{
		"min(recorded_at) AS recorded_at", "max(recorded_at) AS last_recorded_at", "count(*) AS sample_count",
		"max(cpu_percent) AS cpu_peak", "max(mem_percent) AS mem_peak", "max(disk_percent) AS disk_peak",
		"max(net_rx_mbps+net_tx_mbps) AS net_peak", "max(disk_read_mbps+disk_write_mbps) AS disk_io_peak",
		"max(load_avg_1) AS load_peak", "now() AS range_end", "$3::float8 AS bucket_seconds",
	}
	for _, name := range strings.Split(metricColumns, ", ") {
		columns = append(columns, fmt.Sprintf("avg(%s)::float8 AS %s", name, name))
	}
	return "SELECT " + strings.Join(columns, ", ") + `
  FROM metrics
  WHERE server_id=$1 AND recorded_at > now()-make_interval(secs=>$2::float8) AND recorded_at<=now()
  GROUP BY date_bin(make_interval(secs=>$3::float8), recorded_at, now())
  ORDER BY min(recorded_at)`
}

var periodQuery = aggregateMetricsSQL()

func (s *Server) HandleServerMetrics(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeErr(w, 400, "invalid server id")
		return
	}
	q := r.URL.Query()
	duration, period := metricWindows[q.Get("period")]
	if !period && q.Get("period") != "" {
		writeErr(w, 400, "invalid period")
		return
	}
	limit := 60
	if period {
		limit = 450
	}
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil || limit < 1 || limit > 500 {
			writeErr(w, 400, "limit must be 1..500")
			return
		}
	}
	query := "SELECT * FROM (SELECT recorded_at, " + metricColumns + " FROM metrics WHERE server_id=$1 ORDER BY recorded_at DESC LIMIT $2) AS recent ORDER BY recorded_at"
	args := []any{id, limit}
	if period {
		query = periodQuery
		// Round up to a microsecond to keep the result within the requested limit.
		micros := (duration.Microseconds() + int64(limit) - 1) / int64(limit)
		args = []any{id, duration.Seconds(), float64(micros) / 1e6}
	}
	rows, err := s.pool.Query(r.Context(), query, args...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	items := make([]map[string]any, 0, limit)
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		item := make(map[string]any, len(values))
		for i, f := range rows.FieldDescriptions() {
			item[f.Name] = values[i]
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, items)
}

func (s *Server) HandleAvailability(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeErr(w, 400, "invalid server id")
		return
	}
	days := 7
	if raw := r.URL.Query().Get("days"); raw != "" {
		days, err = strconv.Atoi(raw)
		if err != nil || (days != 7 && days != 30) {
			writeErr(w, 400, "days must be 7 or 30")
			return
		}
	}
	var createdAt time.Time
	err = s.pool.QueryRow(r.Context(), `SELECT created_at FROM servers WHERE id=$1`, id).Scan(&createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, 404, "Сервер не найден")
		return
	}
	if err != nil {
		writeErr(w, 500, "Ошибка загрузки сервера")
		return
	}
	now := time.Now().UTC()
	start := now.AddDate(0, 0, -days)
	if createdAt.After(start) {
		start = createdAt.UTC()
	}
	// A sample confirms up to one heartbeat timeout. Missing measurements
	// are unknown unless an offline incident covers the gap.
	var checkOutages int
	var observedSec, downtimeSec, longestSec float64
	err = s.pool.QueryRow(r.Context(), `
		WITH offline AS (
			SELECT tstzrange(greatest(created_at, $2), least(coalesce(resolved_at, $3), $3)) AS span
			FROM alerts WHERE server_id=$1 AND rule_name='agent_offline'
			  AND created_at < $3 AND coalesce(resolved_at, $3) > greatest(created_at, $2)
		), samples AS (
			-- A sample covers the next 30 seconds. All samples in a
			-- 30-second bucket overlap, so their union is exactly one range.
			SELECT min(recorded_at) AS first_seen, max(recorded_at) AS last_seen
			FROM metrics WHERE server_id=$1 AND recorded_at > $2 - interval '30 seconds' AND recorded_at < $3
			GROUP BY date_bin(interval '30 seconds', recorded_at, $2)
		), observed AS (
			SELECT span FROM offline
			UNION ALL
			SELECT tstzrange(greatest(first_seen, $2), least(last_seen + interval '30 seconds', $3))
			FROM samples
		), outages AS (
			SELECT extract(epoch FROM upper(span)-lower(span)) AS seconds
			FROM unnest((SELECT range_agg(span) FROM offline)) AS span
		)
		SELECT (SELECT count(*) FROM alerts WHERE server_id=$1 AND starts_with(rule_name, 'check_')
		          AND created_at <= $3 AND coalesce(resolved_at, $3) >= $2),
		       (SELECT coalesce(sum(extract(epoch FROM upper(span)-lower(span))), 0)
		          FROM unnest((SELECT range_agg(span) FROM observed)) AS span),
		       coalesce(sum(seconds), 0), coalesce(max(seconds), 0)
		FROM outages
	`, id, start, now).Scan(&checkOutages, &observedSec, &downtimeSec, &longestSec)
	if err != nil {
		writeErr(w, 500, "Ошибка расчёта доступности")
		return
	}
	var uptime, downtime, longest any
	if observedSec > 0 {
		uptime = math.Round(10000*(1-downtimeSec/observedSec)) / 100
		downtime = int64(math.Round(downtimeSec))
		longest = int64(math.Round(longestSec))
	}
	unknownSec := int64(math.Round(math.Max(0, now.Sub(start).Seconds()-observedSec)))

	type outage struct {
		ID          int64      `json:"id"`
		StartedAt   time.Time  `json:"started_at"`
		EndedAt     *time.Time `json:"ended_at"`
		DurationSec int64      `json:"duration_sec"`
		Message     string     `json:"message"`
	}
	rows, err := s.pool.Query(r.Context(), `
		SELECT id, created_at, resolved_at, message
		FROM alerts
		WHERE server_id=$1 AND rule_name='agent_offline'
		  AND created_at < $3 AND COALESCE(resolved_at, $3) > greatest(created_at, $2)
		ORDER BY created_at ASC
	`, id, start, now)
	if err != nil {
		writeErr(w, 500, "Ошибка расчёта доступности")
		return
	}
	defer rows.Close()

	var outages []outage
	for rows.Next() {
		var o outage
		if err := rows.Scan(&o.ID, &o.StartedAt, &o.EndedAt, &o.Message); err != nil {
			writeErr(w, 500, "Ошибка чтения инцидентов")
			return
		}
		cs := o.StartedAt.UTC()
		if cs.Before(start) {
			cs = start
		}
		ce := now
		if o.EndedAt != nil && o.EndedAt.UTC().Before(ce) {
			ce = o.EndedAt.UTC()
		}
		if ce.Before(cs) {
			continue
		}
		dur := ce.Sub(cs).Seconds()
		o.DurationSec = int64(math.Round(dur))
		outages = append(outages, o)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, 500, "Ошибка чтения инцидентов")
		return
	}
	recent := make([]outage, 0, min(20, len(outages)))
	for i := len(outages) - 1; i >= 0 && len(recent) < 20; i-- {
		recent = append(recent, outages[i])
	}
	writeJSON(w, 200, map[string]any{
		"days":               days,
		"window_start":       start,
		"window_end":         now,
		"uptime_percent":     uptime,
		"unknown_sec":        unknownSec,
		"downtime_sec":       downtime,
		"longest_outage_sec": longest,
		"outage_count":       len(outages),
		"check_outage_count": checkOutages,
		"outages":            recent,
	})
}
