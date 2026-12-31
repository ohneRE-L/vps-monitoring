package ws

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type Rule struct {
	Metric    string  `json:"metric"`
	Threshold float64 `json:"threshold"`
	Recovery  float64 `json:"recovery"`
	Delay     int     `json:"delay_sec"`
}

func Rules(ctx context.Context, pool interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, id int) (map[string]Rule, error) {
	rules := map[string]Rule{
		"cpu":  {Metric: "cpu", Threshold: 90, Recovery: 90},
		"ram":  {Metric: "ram", Threshold: 90, Recovery: 90},
		"disk": {Metric: "disk", Threshold: 90, Recovery: 90},
	}
	rows, err := pool.Query(ctx, `SELECT metric,threshold,recovery,delay_sec FROM alert_rules WHERE server_id=$1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.Metric, &r.Threshold, &r.Recovery, &r.Delay); err != nil {
			return nil, err
		}
		rules[r.Metric] = r
	}
	return rules, rows.Err()
}

type thresholdState struct {
	missing bool
	rule    Rule
	started time.Time
	last    time.Time
	active  bool
}

func (s *thresholdState) observe(now time.Time, rule Rule, value float64) bool {
	if s.rule != rule || now.Sub(s.last) > 30*time.Second {
		s.started = time.Time{}
	}
	s.rule = rule
	s.last = now
	if s.active {
		s.active = value > rule.Recovery
	} else if value > rule.Threshold {
		if s.started.IsZero() {
			s.started = now
		}
		s.active = now.Sub(s.started) >= time.Duration(rule.Delay)*time.Second
	}
	if value <= rule.Threshold {
		s.started = time.Time{}
	}
	return s.active
}
