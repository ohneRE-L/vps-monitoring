package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"
)

// The release workflow sets this to the tag and short revision.
var agentVersion = "dev"

func buildVersion() string {
	if agentVersion != "dev" {
		return agentVersion
	}
	info, ok := debug.ReadBuildInfo()
	if ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && len(setting.Value) >= 8 {
				return "dev+" + setting.Value[:8]
			}
		}
	}
	return agentVersion
}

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
	interval := flag.Duration("interval", 2*time.Second, "Telemetry collection interval (0 < interval <= 20s)")
	flag.Parse()
	if *agentToken == "" {
		log.Fatal("set AGENT_TOKEN or -token")
	}

	log.Printf("Starting server-agent version=%s uid=%s interval=%s target=%s", buildVersion(), *agentUID, *interval, *serverURL)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if watchLauncher != nil {
		go watchLauncher(ctx, stop)
	}

	client := NewAgentClient(*serverURL, *agentUID, *agentToken, *listenIP, *interval)
	if err := client.Run(ctx); err != nil {
		log.Fatalf("agent: %v", err)
	}
	log.Println("server-agent stopped cleanly")
}
