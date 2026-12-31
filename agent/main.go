package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

var watchLauncher func(context.Context, context.CancelFunc)

func main() {
	serverURL := flag.String("server", envOrDefault("SERVER_URL", "ws://127.0.0.1:8090/ws/agent"), "Central server WebSocket URL")
	agentUID := flag.String("uid", envOrDefault("AGENT_UID", "vps-local-01"), "Unique Agent UID")
	agentToken := flag.String("token", envOrDefault("AGENT_TOKEN", ""), "Agent authentication token")
	listenIP := flag.String("listen-ip", envOrDefault("AGENT_LISTEN_IP", "127.0.0.1"), "Advertised IP for Agent-to-Agent TLS transfers")
	interval := flag.Duration("interval", 2*time.Second, "Telemetry collection interval")
	flag.Parse()
	if *agentToken == "" {
		log.Fatal("set AGENT_TOKEN or -token")
	}

	log.Printf("Starting server-agent uid=%s interval=%s target=%s", *agentUID, *interval, *serverURL)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if watchLauncher != nil {
		go watchLauncher(ctx, stop)
	}

	client := NewAgentClient(*serverURL, *agentUID, *agentToken, *listenIP, *interval)
	if err := client.Run(ctx); err != nil {
		log.Fatalf("P2P result storage: %v", err)
	}
	log.Println("server-agent stopped cleanly")
}
