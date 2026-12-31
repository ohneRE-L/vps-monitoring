package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"server-monitor/backend/db"
	"server-monitor/backend/workers"
	"server-monitor/backend/ws"
)

// Opt in with TEST_DATABASE_URL. Each run gets a private schema, even when
// the database has existing tables with the same names.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL for PostgreSQL integration tests")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	schema := "monitor_test_" + randHex(8)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		pool.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		pool.Close()
	})
	return pool
}

func TestProductionSetup(t *testing.T) {
	const migration = "../../migrations/001_init.sql"
	ctx := context.Background()
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			pool := testPool(t)
			if legacy {
				if err := db.MigrateAndSeed(ctx, pool, migration, db.SeedConfig{Demo: true}); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.MigrateAndSeed(ctx, pool, migration, db.SeedConfig{}); err == nil {
				t.Fatal("an unset production password was accepted")
			}
			password := randHex(16)
			for _, supplied := range []string{password, randHex(16)} {
				if err := db.MigrateAndSeed(ctx, pool, migration, db.SeedConfig{AdminPassword: supplied}); err != nil {
					t.Fatal(err)
				}
				var hash string
				var users int
				if err := pool.QueryRow(ctx, "SELECT password_hash,(SELECT count(*) FROM users) FROM users WHERE username='admin'").Scan(&hash, &users); err != nil {
					t.Fatal(err)
				}
				if !legacy && users != 1 {
					t.Fatalf("unexpected accounts in fresh database: %d", users)
				}
				if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)); err != nil {
					t.Fatal("custom admin password was not retained")
				}
			}
		})
	}
}

func TestMonitoring(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	cfg := db.SeedConfig{Demo: true, LocalToken: db.DemoToken, HealthURL: "http://127.0.0.1:8080/api/health", Port: 8080}
	migrate := func(t *testing.T) {
		t.Helper()
		if err := db.MigrateAndSeed(ctx, pool, "../../migrations/001_init.sql", cfg); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(t *testing.T, sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	count := func(t *testing.T, sql string, want int) {
		t.Helper()
		var got int
		if err := pool.QueryRow(ctx, sql).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: got %d, want %d", sql, got, want)
		}
	}
	migrate(t)
	client := ws.NewClientHub()
	worker := workers.NewMonitorWorker(pool, client, &workers.GatewayConfig{})
	srv := &Server{pool: pool, clients: client}
	get := func(t *testing.T, fn http.HandlerFunc, path string, dst any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.SetPathValue("id", "1")
		w := httptest.NewRecorder()
		fn(w, req)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), dst); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("migration and ports", func(t *testing.T) {
		exec(t, `UPDATE checks SET target='127.0.0.1',port=5432 WHERE managed_key='database';
			UPDATE checks SET managed_key=NULL;
			INSERT INTO checks(server_id,check_type,target,port) VALUES (1,'tcp','example.org',5432)`)
		cfg.Port = 18129
		cfg.HealthURL = "http://127.0.0.1:18129/api/health"
		migrate(t)
		count(t, "SELECT count(*) FROM checks WHERE target='http://127.0.0.1:18129/api/health' AND port=18129", 1)
		count(t, "SELECT count(*) FROM checks WHERE target='example.org' AND port=5432 AND managed_key IS NULL", 1)
		var host string
		var port int
		if err := pool.QueryRow(ctx, "SELECT target,port FROM checks WHERE managed_key='database'").Scan(&host, &port); err != nil {
			t.Fatal(err)
		}
		if host != pool.Config().ConnConfig.Host || port != int(pool.Config().ConnConfig.Port) {
			t.Fatalf("database check points to %s:%d", host, port)
		}
		count(t, "SELECT count(*) FROM checks", 3)
	})
	t.Run("whole period and short peak", func(t *testing.T) {
		exec(t, `INSERT INTO metrics(server_id,recorded_at,cpu_percent)
         SELECT 1,now()-interval '2 seconds'*i,CASE WHEN i=20 THEN 99 ELSE 10 END FROM generate_series(0,43199) i`)
		for period, duration := range metricWindows {
			var rows []struct {
				At    time.Time `json:"recorded_at"`
				Last  time.Time `json:"last_recorded_at"`
				Count int       `json:"sample_count"`
				Peak  float64   `json:"cpu_peak"`
			}
			get(t, srv.HandleServerMetrics, fmt.Sprintf("/metrics?period=%s&limit=100", period), &rows)
			if len(rows) != 100 || rows[len(rows)-1].Last.Sub(rows[0].At) < duration-5*time.Second {
				t.Fatalf("%s not fully covered (%d buckets)", period, len(rows))
			}
			var peak float64
			var samples int
			for _, row := range rows {
				samples += row.Count
				peak = max(peak, row.Peak)
			}
			if peak != 99 || samples < int(duration.Seconds()/2)-2 {
				t.Fatalf("lost samples or peak: %s %d %v", period, samples, peak)
			}
		}
	})
	t.Run("skipped service check preserves previous result", func(t *testing.T) {
		exec(t, `INSERT INTO servers(id,name,ip_address) VALUES (2,'services','127.0.0.1');
			INSERT INTO checks(server_id,check_type,target,port,status,latency_ms)
			VALUES (2,'service','example',0,'ok',7),(2,'service','broken',0,'fail',8);
			INSERT INTO alerts(server_id,rule_name,message)
			SELECT 2,'check_'||id,'down' FROM checks WHERE target='broken'`)
		worker.SetServiceRunner(func(context.Context, int, string) (string, float64, string) {
			return "skipped", 0, "busy"
		})
		worker.SetStatusUpdater(func(context.Context, int) string { return "warning" })
		worker.RunChecks(ctx, 2)
		count(t, "SELECT count(*) FROM checks WHERE error_message='busy' AND ((status='ok' AND latency_ms=7) OR (status='fail' AND latency_ms=8))", 2)
		count(t, "SELECT count(*) FROM alerts WHERE starts_with(rule_name, 'check_') AND resolved_at IS NULL", 1)
		exec(t, "DELETE FROM servers WHERE id=2")
	})
	t.Run("open incidents survive history pagination", func(t *testing.T) {
		trigger := func(active bool) { worker.TriggerAlert(ctx, 1, "high_ram", "warning", 94, 90, "high memory", active) }
		worker.TriggerAlert(ctx, 1, "agent_offline", "critical", 0, 1, "offline", true)
		trigger(true)
		trigger(true)
		exec(t, `INSERT INTO alerts(server_id,rule_name,message,status,resolved_at) SELECT 1,'older','test','resolved',now() FROM generate_series(1,105)`)
		var summary struct {
			Total int
			Items []struct{ Severity string }
		}
		get(t, srv.HandleListAlerts, "/alerts?active=1&summary=1", &summary)
		if summary.Total != 2 || len(summary.Items) != 2 || summary.Items[0].Severity != "critical" {
			t.Fatalf("wrong priority or count: %+v", summary)
		}
		count(t, "SELECT count(*) FROM alert_events", 2)
		exec(t, "UPDATE alert_events SET created_at=now()-interval '3 minutes'")
		trigger(true)
		count(t, "SELECT count(*) FROM alert_events", 3)
		count(t, "SELECT count(*) FROM alerts WHERE rule_name='high_ram'", 1)
		exec(t, "UPDATE alerts SET status='acknowledged' WHERE rule_name='high_ram'")
		trigger(true)
		count(t, "SELECT count(*) FROM alerts WHERE status='active'", 1)
		trigger(false)
		count(t, "SELECT count(*) FROM alerts WHERE rule_name='high_ram' AND status='resolved'", 1)
		trigger(true)
		count(t, "SELECT count(*) FROM alerts WHERE rule_name='high_ram'", 2)
	})
}
