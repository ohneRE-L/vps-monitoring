package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

func Connect(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("pgxpool.New: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres ping: %w", err)
	}
	return pool, nil
}

func MigrateAndSeed(ctx context.Context, pool *pgxpool.Pool, migrationPath string, cfg SeedConfig) error {
	sqlBytes, err := os.ReadFile(migrationPath)
	if err != nil {
		return fmt.Errorf("read migration %s: %w", migrationPath, err)
	}
	if _, err := pool.Exec(ctx, string(sqlBytes)); err != nil {
		return fmt.Errorf("exec migration: %w", err)
	}

	// Seed Roles (Table 1.1)
	roles := []struct {
		name string
		desc string
	}{
		{"Administrator", "Полное управление пользователями, серверами, командами, файлами и аудитом"},
		{"Operator", "Просмотр серверов, мониторинг, диагностика и передача файлов"},
		{"Viewer", "Только просмотр дашборда и графиков метрик"},
	}
	for _, r := range roles {
		_, err := pool.Exec(ctx, `
			INSERT INTO roles (name, description) VALUES ($1, $2)
			ON CONFLICT (name) DO NOTHING
		`, r.name, r.desc)
		if err != nil {
			return err
		}
	}

	// Seed Permissions Matrix (Table 1.1)
	type permDef struct {
		role   string
		module string
		access string
	}
	perms := []permDef{
		{"Administrator", "dashboard", "full"},
		{"Administrator", "servers", "full"},
		{"Administrator", "files", "full"},
		{"Administrator", "commands", "full"},
		{"Administrator", "audit_users", "full"},

		{"Operator", "dashboard", "full"},
		{"Operator", "servers", "none"},
		{"Operator", "files", "full"},
		{"Operator", "commands", "limited"},
		{"Operator", "audit_users", "none"},

		{"Viewer", "dashboard", "readonly"},
		{"Viewer", "servers", "none"},
		{"Viewer", "files", "none"},
		{"Viewer", "commands", "none"},
		{"Viewer", "audit_users", "none"},
	}
	for _, p := range perms {
		_, err := pool.Exec(ctx, `
			INSERT INTO permissions (role_id, module, access)
			SELECT id, $2, $3 FROM roles WHERE name = $1
			ON CONFLICT (role_id, module) DO NOTHING
		`, p.role, p.module, p.access)
		if err != nil {
			return err
		}
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var empty bool
	if err = tx.QueryRow(ctx, "SELECT NOT EXISTS(SELECT 1 FROM users)").Scan(&empty); err != nil {
		return err
	}
	if empty {
		users := DemoAccounts
		if !cfg.Demo {
			users = []Account{{"admin", cfg.AdminPassword, "Administrator"}}
		}
		for _, u := range users {
			hash, err := passwordHash(u.Password, cfg.Demo)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO users (username,password_hash,role_id)
       SELECT $1,$2,id FROM roles WHERE name=$3`, u.Username, hash, u.Role); err != nil {
				return err
			}
		}
	} else if !cfg.Demo {
		// Upgrade only the original admin password. Never overwrite a custom password.
		var hash string
		if err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT password_hash FROM users WHERE username='admin'),'')`).Scan(&hash); err != nil {
			return err
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(DemoAccounts[0].Password)) == nil {
			replacement, err := passwordHash(cfg.AdminPassword, false)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, "UPDATE users SET password_hash=$1 WHERE username='admin' AND password_hash=$2", replacement, hash); err != nil {
				return err
			}
		}
	}
	dbAddr := pool.Config().ConnConfig
	if cfg.LocalToken != "" {
		var id int
		if err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT server_id FROM agents WHERE agent_uid='vps-local-01'),0)`).Scan(&id); err != nil {
			return err
		}
		if id == 0 {
			if err = tx.QueryRow(ctx, `INSERT INTO servers (name,hostname,ip_address,os_name,status)
         VALUES ('VPS-01 (Local)','localhost','127.0.0.1','Linux / Host','offline') RETURNING id`).Scan(&id); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO agents(server_id,agent_uid,token_hash,version)
          VALUES($1,'vps-local-01',$2,'1.0.0')`, id, HashToken(cfg.LocalToken)); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO checks(server_id,check_type,target,port,managed_key)
       VALUES ($1,'tcp',$2,$3,'database'),($1,'http',$4,$5,'health')`, id, dbAddr.Host, int(dbAddr.Port), cfg.HealthURL, cfg.Port); err != nil {
				return err
			}
		} else if !cfg.Demo {
			if _, err = tx.Exec(ctx, `UPDATE agents SET token_hash=$1 WHERE server_id=$2 AND token_hash=$3`,
				HashToken(cfg.LocalToken), id, HashToken(DemoToken)); err != nil {
				return err
			}
		}
	}
	// Match only the original probes on the built-in agent. A deleted check stays deleted.
	for _, probe := range []struct {
		key, kind, oldTarget, target string
		oldPort, port                int
	}{
		{"health", "http", "http://127.0.0.1:8080/api/health", cfg.HealthURL, 8080, cfg.Port},
		{"database", "tcp", "127.0.0.1", dbAddr.Host, 5432, int(dbAddr.Port)},
	} {
		if _, err = tx.Exec(ctx, `UPDATE checks SET managed_key=$1 WHERE id=(
			SELECT min(c.id) FROM checks c JOIN agents a ON a.server_id=c.server_id
			WHERE a.agent_uid='vps-local-01' AND c.check_type=$2 AND c.target=$3 AND c.port=$4
			  AND c.managed_key IS NULL
			  AND NOT EXISTS(SELECT 1 FROM checks WHERE server_id=c.server_id AND managed_key=$1))`,
			probe.key, probe.kind, probe.oldTarget, probe.oldPort); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE checks SET target=$2,port=$3,status='unknown',last_checked_at=NULL,error_message=''
			WHERE managed_key=$1 AND (target<>$2 OR port<>$3)`, probe.key, probe.target, probe.port); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `
		UPDATE agents SET is_connected=false WHERE is_connected;
		UPDATE servers SET status='offline' WHERE status<>'offline';
		UPDATE file_transfers SET status='cancel_unknown' WHERE status='cancel_requested';
		UPDATE file_transfers SET status='result_unknown' WHERE status IN ('pending','transferring')
	`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type SeedConfig struct {
	Demo                                 bool
	AdminPassword, LocalToken, HealthURL string
	Port                                 int
}

type Account struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

var DemoAccounts = []Account{{"admin", "admin123", "Administrator"}, {"operator", "operator123", "Operator"}, {"viewer", "viewer123", "Viewer"}}

const DemoToken = "dev-agent-token"

func IsDemoLogin(name, pw string) bool {
	for _, u := range DemoAccounts {
		if name == u.Username && pw == u.Password {
			return true
		}
	}
	return false
}

func passwordHash(password string, demo bool) (string, error) {
	if !demo && (len(strings.TrimSpace(password)) < 12 || len(password) > 72) {
		return "", fmt.Errorf("set INITIAL_ADMIN_PASSWORD (12–72 bytes) for first startup or to replace the demo password")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
