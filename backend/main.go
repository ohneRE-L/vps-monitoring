package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"server-monitor/backend/api"
	"server-monitor/backend/auth"
	"server-monitor/backend/db"
	"server-monitor/backend/workers"
	"server-monitor/backend/ws"
	"server-monitor/shared"
)

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	dsn := envOrDefault("DATABASE_URL", "postgres://monitor:monitor_secret_password@localhost:5432/server_monitor?sslmode=disable")
	addr := envOrDefault("LISTEN_ADDR", ":8080")
	jwtSecret := envOrDefault("JWT_SECRET", "dev-jwt-secret-change-in-production")
	migrationPath := envOrDefault("MIGRATION_PATH", "migrations/001_init.sql")
	staticDir := envOrDefault("STATIC_DIR", "frontend/dist")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	if err := db.MigrateAndSeed(ctx, pool, migrationPath); err != nil {
		log.Fatalf("migration/seed failed: %v", err)
	}
	log.Println("[db] PostgreSQL connected, schema migrated & seeded")

	clientHub := ws.NewClientHub()
	gateway := &workers.GatewayConfig{
		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramChatID:   os.Getenv("TELEGRAM_CHAT_ID"),
	}
	monitorWorker := workers.NewMonitorWorker(pool, clientHub, gateway)
	agentHub := ws.NewAgentHub(pool, clientHub, monitorWorker.TriggerAlert)
	validServiceName := regexp.MustCompile(`^[a-zA-Z0-9_.@-]+$`)
	monitorWorker.SetServiceRunner(func(ctx context.Context, serverID int, serviceName string) (string, float64, string) {
		if !validServiceName.MatchString(serviceName) {
			return "fail", 0, "invalid service name"
		}
		start := time.Now()
		resp, err := agentHub.SendRequest(ctx, serverID, shared.Envelope{
			Type:    shared.MsgExecCommand,
			Payload: shared.ExecCommandRequest{Command: "systemctl is-active " + serviceName, TimeoutSec: 10},
		}, 12*time.Second)
		lat := float64(time.Since(start).Milliseconds())
		if err != nil {
			return "fail", lat, err.Error()
		}
		b, _ := json.Marshal(resp.Payload)
		var res shared.ExecCommandResult
		if err := json.Unmarshal(b, &res); err != nil {
			return "fail", lat, err.Error()
		}
		if res.ExitCode == 0 {
			return "ok", lat, ""
		}
		errTxt := res.Stdout
		if res.Stderr != "" {
			errTxt = res.Stderr
		}
		if errTxt == "" {
			errTxt = "service inactive"
		}
		return "fail", lat, errTxt
	})

	monitorWorker.Start(ctx)

	srv := api.NewServer(pool, agentHub, clientHub, gateway, monitorWorker, jwtSecret)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("POST /api/auth/login", srv.HandleLogin)

	// WebSockets
	mux.HandleFunc("GET /ws/agent", agentHub.HandleWS())
	mux.HandleFunc("GET /ws/client", clientHub.HandleWS(jwtSecret))

	// Protected API routes
	authMW := auth.Middleware(jwtSecret)
	adminOnly := auth.RequireRoles("Administrator")
	adminOrOp := auth.RequireRoles("Administrator", "Operator")

	mux.Handle("GET /api/auth/me", authMW(http.HandlerFunc(srv.HandleMe)))
	mux.Handle("POST /api/auth/logout", authMW(http.HandlerFunc(srv.HandleLogout)))

	mux.Handle("GET /api/servers", authMW(http.HandlerFunc(srv.HandleListServers)))
	mux.Handle("POST /api/servers", authMW(adminOnly(http.HandlerFunc(srv.HandleCreateServer))))
	mux.Handle("PUT /api/servers/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleUpdateServer))))
	mux.Handle("DELETE /api/servers/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleDeleteServer))))
	mux.Handle("GET /api/servers/{id}/metrics", authMW(http.HandlerFunc(srv.HandleServerMetrics)))
	mux.Handle("GET /api/servers/{id}/checks", authMW(http.HandlerFunc(srv.HandleListChecks)))
	mux.Handle("POST /api/servers/{id}/checks", authMW(adminOnly(http.HandlerFunc(srv.HandleCreateCheck))))
	mux.Handle("POST /api/servers/{id}/checks/run", authMW(adminOrOp(http.HandlerFunc(srv.HandleRunChecks))))
	mux.Handle("DELETE /api/checks/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleDeleteCheck))))

	mux.Handle("POST /api/servers/{id}/exec", authMW(adminOrOp(http.HandlerFunc(srv.HandleExecCommand))))
	mux.Handle("POST /api/servers/{id}/files", authMW(adminOrOp(http.HandlerFunc(srv.HandleFileOp))))

	mux.Handle("GET /api/transfers", authMW(adminOrOp(http.HandlerFunc(srv.HandleListTransfers))))
	mux.Handle("POST /api/transfers", authMW(adminOrOp(http.HandlerFunc(srv.HandleStartTransfer))))

	mux.Handle("GET /api/alerts", authMW(http.HandlerFunc(srv.HandleListAlerts)))
	mux.Handle("POST /api/alerts/ack-all", authMW(adminOrOp(http.HandlerFunc(srv.HandleAckAllAlerts))))
	mux.Handle("POST /api/alerts/{id}/ack", authMW(adminOrOp(http.HandlerFunc(srv.HandleAckAlert))))
	mux.Handle("GET /api/settings/gateway", authMW(adminOnly(http.HandlerFunc(srv.HandleGetGateway))))
	mux.Handle("PUT /api/settings/gateway", authMW(adminOnly(http.HandlerFunc(srv.HandleUpdateGateway))))

	mux.Handle("GET /api/users", authMW(adminOnly(http.HandlerFunc(srv.HandleListUsers))))
	mux.Handle("POST /api/users", authMW(adminOnly(http.HandlerFunc(srv.HandleCreateUser))))
	mux.Handle("PUT /api/users/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleUpdateUser))))
	mux.Handle("GET /api/audit-logs", authMW(adminOnly(http.HandlerFunc(srv.HandleListAuditLogs))))

	// Serve built SPA if present
	if info, err := os.Stat(staticDir); err == nil && info.IsDir() {
		fs := http.FileServer(http.Dir(staticDir))
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			p := filepath.Join(staticDir, r.URL.Path)
			if _, err := os.Stat(p); err != nil {
				http.ServeFile(w, r, filepath.Join(staticDir, "index.html"))
				return
			}
			fs.ServeHTTP(w, r)
		})
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           corsMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	certFile := os.Getenv("TLS_CERT_FILE")
	keyFile := os.Getenv("TLS_KEY_FILE")
	go func() {
		if certFile != "" && keyFile != "" {
			log.Printf("[api] listening on %s (HTTPS/TLS)", addr)
			if err := httpServer.ListenAndServeTLS(certFile, keyFile); err != nil && err != http.ErrServerClosed {
				log.Fatalf("https server error: %v", err)
			}
			return
		}
		log.Printf("[api] listening on %s", addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	log.Println("central server stopped cleanly")
}
