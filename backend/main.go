package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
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
	dsn := os.Getenv("DATABASE_URL")
	addr := envOrDefault("LISTEN_ADDR", ":8090")
	demo := os.Getenv("DEMO_MODE") == "1"
	if demo && os.Getenv("LISTEN_ADDR") == "" {
		addr = "127.0.0.1:8090"
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		log.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		log.Fatal("invalid LISTEN_ADDR port")
	}
	jwtSecret := os.Getenv("JWT_SECRET")
	localToken := os.Getenv("LOCAL_AGENT_TOKEN")
	if demo {
		if !net.ParseIP(host).IsLoopback() {
			log.Fatal("DEMO_MODE requires a loopback LISTEN_ADDR")
		}
		var key [32]byte
		rand.Read(key[:])
		jwtSecret = hex.EncodeToString(key[:])
		if localToken == "" {
			localToken = db.DemoToken
		}
	} else {
		if len(strings.TrimSpace(jwtSecret)) < 32 || jwtSecret == "dev-jwt-secret-change-in-production" || strings.HasPrefix(jwtSecret, "замените-") {
			log.Fatal("set JWT_SECRET to a unique random value of at least 32 bytes")
		}
		if localToken != "" && len(localToken) < 24 {
			log.Fatal("LOCAL_AGENT_TOKEN must be at least 24 bytes")
		}
	}
	certFile, keyFile := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	scheme := "http"
	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			log.Fatal("set both TLS_CERT_FILE and TLS_KEY_FILE")
		}
		scheme = "https"
	}
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	} else if host == "::" {
		host = "::1"
	}
	if dsn == "" {
		log.Fatal("set DATABASE_URL to a PostgreSQL connection string")
	}
	cfg := db.SeedConfig{Demo: demo, AdminPassword: os.Getenv("INITIAL_ADMIN_PASSWORD"), LocalToken: localToken,
		Port: port, HealthURL: fmt.Sprintf("%s://%s/api/health", scheme, net.JoinHostPort(host, portText))}
	migrationPath := envOrDefault("MIGRATION_PATH", "migrations/001_init.sql")
	staticDir := envOrDefault("STATIC_DIR", "frontend/dist")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer pool.Close()

	if err := db.MigrateAndSeed(ctx, pool, migrationPath, cfg); err != nil {
		log.Fatalf("migration/seed failed: %v", err)
	}
	log.Println("[db] PostgreSQL connected, schema migrated & seeded")

	clientHub := ws.NewClientHub()
	gateway := &workers.GatewayConfig{
		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramChatID:   os.Getenv("TELEGRAM_CHAT_ID"),
	}
	if !demo {
		if err := gateway.Load(ctx, pool, jwtSecret); err != nil {
			log.Fatal("[gateway] ", err)
		}
	}
	monitorWorker := workers.NewMonitorWorker(pool, clientHub, gateway)
	agentHub := ws.NewAgentHub(pool, clientHub, monitorWorker.TriggerAlert, demo)
	monitorWorker.SetStatusUpdater(agentHub.RefreshStatus)
	monitorWorker.SetTelemetrySource(agentHub.LatestTelemetry)
	monitorWorker.SetServiceRunner(func(ctx context.Context, serverID int, serviceName string) (string, float64, string) {
		if !shared.ValidServiceName(serviceName) {
			return "fail", 0, "invalid service name"
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		request := shared.Envelope{
			Type:    shared.MsgExecCommand,
			Payload: shared.ExecCommandRequest{Role: "monitor", Command: "systemctl is-active " + serviceName, TimeoutSec: 10},
		}
		resp, err := agentHub.SendRequest(ctx, serverID, request, 12*time.Second)
		if errors.Is(err, ws.ErrAgentBusy) {
			select {
			case <-ctx.Done():
				return "skipped", 0, "Проверка пропущена: агент занят"
			case <-time.After(100 * time.Millisecond):
			}
			resp, err = agentHub.SendRequest(ctx, serverID, request, 2*time.Second)
			if err != nil {
				return "skipped", 0, "Проверка пропущена: " + err.Error()
			}
		}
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

	srv := api.NewServer(pool, agentHub, clientHub, gateway, monitorWorker, jwtSecret, demo)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		data := map[string]any{"port": port}
		if demo {
			data["demo_accounts"] = db.DemoAccounts
		}
		_ = json.NewEncoder(w).Encode(data)
	})
	mux.HandleFunc("POST /api/auth/login", srv.HandleLogin)

	// WebSockets
	mux.HandleFunc("GET /ws/agent", agentHub.HandleWS())
	mux.HandleFunc("GET /ws/client", clientHub.HandleWS(jwtSecret, pool))

	// Protected API routes
	authMW := auth.Middleware(jwtSecret, pool)
	adminOnly := auth.RequireRoles("Administrator")
	adminOrOp := auth.RequireRoles("Administrator", "Operator")

	mux.Handle("GET /api/auth/me", authMW(http.HandlerFunc(srv.HandleMe)))
	mux.Handle("POST /api/auth/logout", authMW(http.HandlerFunc(srv.HandleLogout)))

	mux.Handle("GET /api/servers", authMW(http.HandlerFunc(srv.HandleListServers)))
	mux.Handle("POST /api/servers", authMW(adminOnly(http.HandlerFunc(srv.HandleCreateServer))))
	mux.Handle("PUT /api/servers/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleUpdateServer))))
	mux.Handle("DELETE /api/servers/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleDeleteServer))))
	mux.Handle("GET /api/servers/{id}/metrics", authMW(http.HandlerFunc(srv.HandleServerMetrics)))
	mux.Handle("GET /api/servers/{id}/availability", authMW(http.HandlerFunc(srv.HandleAvailability)))
	mux.Handle("GET /api/servers/{id}/traffic", authMW(adminOrOp(http.HandlerFunc(srv.HandleServerTraffic))))
	mux.Handle("GET /api/servers/{id}/checks", authMW(http.HandlerFunc(srv.HandleListChecks)))
	mux.Handle("POST /api/servers/{id}/checks", authMW(adminOnly(http.HandlerFunc(srv.HandleCreateCheck))))
	mux.Handle("POST /api/servers/{id}/checks/run", authMW(adminOrOp(http.HandlerFunc(srv.HandleRunChecks))))
	mux.Handle("DELETE /api/checks/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleDeleteCheck))))

	mux.Handle("POST /api/servers/{id}/exec", authMW(adminOrOp(http.HandlerFunc(srv.HandleExecCommand))))
	mux.Handle("POST /api/servers/{id}/files", authMW(adminOrOp(http.HandlerFunc(srv.HandleFileOp))))

	mux.Handle("GET /api/transfers", authMW(adminOrOp(http.HandlerFunc(srv.HandleListTransfers))))
	mux.Handle("POST /api/transfers", authMW(adminOrOp(http.HandlerFunc(srv.HandleStartTransfer))))
	mux.Handle("POST /api/transfers/{id}/approve", authMW(adminOnly(http.HandlerFunc(srv.HandleApproveTransfer))))
	mux.Handle("POST /api/transfers/{id}/reject", authMW(adminOnly(http.HandlerFunc(srv.HandleRejectTransfer))))
	mux.Handle("POST /api/transfers/{id}/cancel", authMW(adminOrOp(http.HandlerFunc(srv.HandleCancelTransfer))))

	mux.Handle("GET /api/alerts", authMW(http.HandlerFunc(srv.HandleListAlerts)))
	mux.Handle("GET /api/alerts/{id}", authMW(http.HandlerFunc(srv.HandleIncident)))
	mux.Handle("POST /api/alerts/{id}/service", authMW(adminOrOp(http.HandlerFunc(srv.HandleIncidentService))))
	mux.Handle("GET /api/servers/{id}/rules", authMW(http.HandlerFunc(srv.HandleRules)))
	mux.Handle("PUT /api/servers/{id}/rules", authMW(adminOnly(http.HandlerFunc(srv.HandleRules))))
	mux.Handle("POST /api/alerts/ack-all", authMW(adminOrOp(http.HandlerFunc(srv.HandleAckAllAlerts))))
	mux.Handle("POST /api/alerts/{id}/ack", authMW(adminOrOp(http.HandlerFunc(srv.HandleAckAlert))))
	mux.Handle("GET /api/settings/gateway", authMW(adminOnly(http.HandlerFunc(srv.HandleGetGateway))))
	mux.Handle("PUT /api/settings/gateway", authMW(adminOnly(http.HandlerFunc(srv.HandleUpdateGateway))))

	mux.Handle("GET /api/users", authMW(adminOnly(http.HandlerFunc(srv.HandleListUsers))))
	mux.Handle("POST /api/users", authMW(adminOnly(http.HandlerFunc(srv.HandleCreateUser))))
	mux.Handle("PUT /api/users/{id}", authMW(adminOnly(http.HandlerFunc(srv.HandleUpdateUser))))
	mux.Handle("GET /api/audit-logs", authMW(adminOnly(http.HandlerFunc(srv.HandleListAuditLogs))))

	// Never report a healthy HTML response for a missing API route.
	mux.Handle("/api/", http.NotFoundHandler())
	mux.Handle("/ws/", http.NotFoundHandler())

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

	var handler http.Handler = mux
	if !demo {
		handler = corsMiddleware(mux)
	}
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		if certFile != "" && keyFile != "" {
			log.Printf("[api] listening on %s (HTTPS/TLS)", addr)
			if err := httpServer.ServeTLS(listener, certFile, keyFile); err != nil && err != http.ErrServerClosed {
				log.Fatalf("https server error: %v", err)
			}
			return
		}
		log.Printf("[api] listening on %s", addr)
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	monitorWorker.Start(ctx)
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	log.Println("central server stopped cleanly")
}
