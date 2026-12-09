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
