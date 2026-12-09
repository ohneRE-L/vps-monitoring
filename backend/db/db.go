package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"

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

func MigrateAndSeed(ctx context.Context, pool *pgxpool.Pool, migrationPath string) error {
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

	// Seed Default Users if users table is empty
	var userCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount); err != nil {
		return err
	}
	if userCount == 0 {
		seedUsers := []struct {
			username string
			password string
			role     string
		}{
			{"admin", "admin123", "Administrator"},
			{"operator", "operator123", "Operator"},
			{"viewer", "viewer123", "Viewer"},
		}
		for _, u := range seedUsers {
			hash, err := bcrypt.GenerateFromPassword([]byte(u.password), bcrypt.DefaultCost)
			if err != nil {
				return err
			}
			_, err = pool.Exec(ctx, `
				INSERT INTO users (username, password_hash, role_id)
				SELECT $1, $2, id FROM roles WHERE name = $3
				ON CONFLICT (username) DO NOTHING
			`, u.username, string(hash), u.role)
			if err != nil {
				return err
			}
		}
	}

	// Seed initial local server + agent if servers table is empty
	var srvCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM servers`).Scan(&srvCount); err != nil {
		return err
	}
	if srvCount == 0 {
		var serverID int
		err := pool.QueryRow(ctx, `
			INSERT INTO servers (name, hostname, ip_address, os_name, status)
			VALUES ('VPS-01 (Local)', 'localhost', '127.0.0.1', 'Linux / Host', 'offline')
			RETURNING id
		`).Scan(&serverID)
		if err != nil {
			return err
		}
		sum := sha256.Sum256([]byte("dev-agent-token"))
		tokHash := hex.EncodeToString(sum[:])
		_, err = pool.Exec(ctx, `
			INSERT INTO agents (server_id, agent_uid, token_hash, version)
			VALUES ($1, 'vps-local-01', $2, '1.0.0')
		`, serverID, tokHash)
		if err != nil {
			return err
		}
		_, err = pool.Exec(ctx, `
			INSERT INTO checks (server_id, check_type, target, port, status)
			VALUES ($1, 'tcp', '127.0.0.1', 5432, 'unknown'),
			       ($1, 'http', 'http://127.0.0.1:8080/api/health', 8080, 'unknown')
		`, serverID)
		if err != nil {
			return err
		}
	}

	return nil
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
