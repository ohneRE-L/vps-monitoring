-- Migration: 001_init.sql
-- 10 core tables per Section 1.3:
-- users, roles, permissions, servers, agents, metrics, checks, alerts, file_transfers, audit_logs

CREATE TABLE IF NOT EXISTS roles (
    id          SERIAL PRIMARY KEY,
    name        VARCHAR(32) NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS permissions (
    id          SERIAL PRIMARY KEY,
    role_id     INTEGER NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    module      VARCHAR(64) NOT NULL,
    access      VARCHAR(32) NOT NULL, -- 'full', 'readonly', 'limited', 'none'
    UNIQUE(role_id, module)
);

CREATE TABLE IF NOT EXISTS users (
    id            SERIAL PRIMARY KEY,
    username      VARCHAR(64) NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    role_id       INTEGER NOT NULL REFERENCES roles(id),
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    last_login_at TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS servers (
    id          SERIAL PRIMARY KEY,
    name        VARCHAR(128) NOT NULL,
    hostname    VARCHAR(255) NOT NULL DEFAULT '',
    ip_address  VARCHAR(64) NOT NULL,
    os_name     VARCHAR(128) NOT NULL DEFAULT 'Linux',
    os_version  VARCHAR(128) NOT NULL DEFAULT '',
    uptime_sec  BIGINT NOT NULL DEFAULT 0,
    status      VARCHAR(16) NOT NULL DEFAULT 'offline', -- 'online', 'warning', 'offline'
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS agents (
    id           SERIAL PRIMARY KEY,
    server_id    INTEGER NOT NULL UNIQUE REFERENCES servers(id) ON DELETE CASCADE,
    agent_uid    VARCHAR(64) NOT NULL UNIQUE,
    token_hash   TEXT NOT NULL,
    version      VARCHAR(32) NOT NULL DEFAULT '1.0.0',
    cpu_cores    INTEGER NOT NULL DEFAULT 0,
    mem_total_mb BIGINT NOT NULL DEFAULT 0,
    is_connected BOOLEAN NOT NULL DEFAULT FALSE,
    last_seen_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS metrics (
    id              BIGSERIAL PRIMARY KEY,
    server_id       INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    cpu_percent     DOUBLE PRECISION NOT NULL DEFAULT 0,
    load_avg_1      DOUBLE PRECISION NOT NULL DEFAULT 0,
    load_avg_5      DOUBLE PRECISION NOT NULL DEFAULT 0,
    load_avg_15     DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_used_mb     DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_total_mb    DOUBLE PRECISION NOT NULL DEFAULT 0,
    mem_percent     DOUBLE PRECISION NOT NULL DEFAULT 0,
    swap_used_mb    DOUBLE PRECISION NOT NULL DEFAULT 0,
    swap_total_mb   DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_used_gb    DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_total_gb   DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_percent    DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_read_mbps  DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_write_mbps DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx_mbps     DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_tx_mbps     DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx_packets  BIGINT NOT NULL DEFAULT 0,
    net_tx_packets  BIGINT NOT NULL DEFAULT 0,
    process_count   INTEGER NOT NULL DEFAULT 0,
    uptime_sec      BIGINT NOT NULL DEFAULT 0,
    recorded_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_metrics_server_time ON metrics(server_id, recorded_at DESC);

CREATE TABLE IF NOT EXISTS checks (
    id              SERIAL PRIMARY KEY,
    server_id       INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    check_type      VARCHAR(16) NOT NULL, -- 'icmp', 'tcp', 'http'
    target          VARCHAR(255) NOT NULL,
    port            INTEGER NOT NULL DEFAULT 0,
    status          VARCHAR(16) NOT NULL DEFAULT 'unknown', -- 'ok', 'warn', 'fail', 'unknown'
    latency_ms      DOUBLE PRECISION NOT NULL DEFAULT 0,
    error_message   TEXT NOT NULL DEFAULT '',
    last_checked_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS alerts (
    id              BIGSERIAL PRIMARY KEY,
    server_id       INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    severity        VARCHAR(16) NOT NULL DEFAULT 'warning', -- 'info', 'warning', 'critical'
    rule_name       VARCHAR(64) NOT NULL,
    message         TEXT NOT NULL,
    metric_value    DOUBLE PRECISION NOT NULL DEFAULT 0,
    threshold_value DOUBLE PRECISION NOT NULL DEFAULT 0,
    status          VARCHAR(16) NOT NULL DEFAULT 'active', -- 'active', 'acknowledged', 'resolved'
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_alerts_status_time ON alerts(status, created_at DESC);

CREATE TABLE IF NOT EXISTS file_transfers (
    id               BIGSERIAL PRIMARY KEY,
    source_server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    target_server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    source_path      TEXT NOT NULL,
    target_path      TEXT NOT NULL,
    file_size        BIGINT NOT NULL DEFAULT 0,
    sha256           VARCHAR(64) NOT NULL DEFAULT '',
    mode             VARCHAR(32) NOT NULL DEFAULT 'agent_to_agent', -- 'agent_to_agent', 'proxy'
    status           VARCHAR(16) NOT NULL DEFAULT 'pending', -- 'pending', 'transferring', 'completed', 'failed'
    error_message    TEXT NOT NULL DEFAULT '',
    initiated_by     INTEGER REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at     TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS audit_logs (
    id               BIGSERIAL PRIMARY KEY,
    user_id          INTEGER REFERENCES users(id) ON DELETE SET NULL,
    username         VARCHAR(64) NOT NULL,
    action           VARCHAR(64) NOT NULL,
    target_server_id INTEGER REFERENCES servers(id) ON DELETE SET NULL,
    target_name      VARCHAR(128) NOT NULL DEFAULT '',
    details          TEXT NOT NULL DEFAULT '',
    result           VARCHAR(16) NOT NULL DEFAULT 'success', -- 'success', 'denied', 'error'
    ip_address       VARCHAR(64) NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_time ON audit_logs(created_at DESC);

CREATE TABLE IF NOT EXISTS user_sessions (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_user_sessions_user ON user_sessions(user_id);
CREATE TABLE IF NOT EXISTS gateway_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
    telegram_token BYTEA NOT NULL,
    telegram_chat_id TEXT NOT NULL,
    smtp_host TEXT NOT NULL,
    alert_email TEXT NOT NULL
);
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS sample_id TEXT;
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS processed BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE metrics ADD COLUMN IF NOT EXISTS partition_usage JSONB;
CREATE UNIQUE INDEX IF NOT EXISTS idx_metric_sample ON metrics(server_id,sample_id) WHERE sample_id IS NOT NULL;
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS acknowledged_by TEXT;
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS acknowledged_at TIMESTAMPTZ;
ALTER TABLE alerts ADD COLUMN IF NOT EXISTS snapshot JSONB;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS alert_id BIGINT REFERENCES alerts(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_audit_incident ON audit_logs(alert_id) WHERE alert_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS alert_rules (
  server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
  metric TEXT NOT NULL CHECK (metric IN ('cpu','ram','disk')),
  threshold DOUBLE PRECISION NOT NULL CHECK (threshold>0 AND threshold<=100),
  recovery DOUBLE PRECISION NOT NULL CHECK (recovery>=0 AND recovery<=threshold),
  delay_sec INTEGER NOT NULL CHECK (delay_sec BETWEEN 0 AND 3600),
  PRIMARY KEY(server_id,metric)
);

-- Managed checks follow the listener when its port changes. Leave custom checks alone.
ALTER TABLE checks ADD COLUMN IF NOT EXISTS managed_key text;
CREATE UNIQUE INDEX IF NOT EXISTS idx_managed_checks ON checks(server_id, managed_key);

-- Earlier versions opened a new alert on every reminder. Retain the old rows
-- as history and keep only the newest open incident for each rule.
DO $$
BEGIN
 IF to_regclass('idx_open_incident') IS NULL THEN
   UPDATE alerts SET status='resolved', resolved_at=now()
    WHERE status='active' AND (rule_name='agent_online' OR rule_name IN ('check_http','check_tcp','check_service','check_icmp'));
   WITH ranked AS (
     SELECT id, row_number() OVER (PARTITION BY server_id,rule_name ORDER BY created_at DESC,id DESC) AS n
     FROM alerts WHERE resolved_at IS NULL AND status<>'resolved'
   )
   UPDATE alerts SET status='resolved',resolved_at=now() WHERE id IN (SELECT id FROM ranked WHERE n>1);
   CREATE UNIQUE INDEX idx_open_incident ON alerts(server_id,rule_name) WHERE resolved_at IS NULL AND status<>'resolved';
 END IF;
END $$;

CREATE TABLE IF NOT EXISTS alert_events (
 id BIGSERIAL PRIMARY KEY,
 alert_id BIGINT NOT NULL REFERENCES alerts(id) ON DELETE CASCADE,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 message TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_events_time ON alert_events(alert_id, created_at DESC);
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS bytes_transferred BIGINT NOT NULL DEFAULT 0;
ALTER TABLE file_transfers ALTER COLUMN status TYPE VARCHAR(24);
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS entry_type VARCHAR(8) NOT NULL DEFAULT 'file';
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS replace_existing BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS approved_by INTEGER REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS cancel_requested_at TIMESTAMPTZ;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS last_progress_at TIMESTAMPTZ;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS result_server_id INTEGER;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS rejected_by INTEGER REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE file_transfers ADD COLUMN IF NOT EXISTS rejection_reason TEXT NOT NULL DEFAULT '';
