package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/afterglow-project/afterglow/internal/agentclient"
	"github.com/afterglow-project/afterglow/internal/mcp"
	"github.com/afterglow-project/afterglow/internal/tandem"
)

func main() {
	// MCP stdio reserves stdout exclusively for JSON-RPC frames; log diagnostics to stderr only.
	log.SetOutput(os.Stderr)

	baseURL := strings.TrimSpace(os.Getenv("AFTERGLOW_URL"))
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}
	agentToken := strings.TrimSpace(os.Getenv("AFTERGLOW_AGENT_TOKEN"))
	consoleURL := strings.TrimSpace(os.Getenv("AFTERGLOW_CONSOLE_URL"))
	statePath := strings.TrimSpace(os.Getenv("AFTERGLOW_STATE_PATH"))

	defaultDays := parseEnvInt("AFTERGLOW_REMINDER_DAYS", 15)
	defaultHour := parseEnvInt("AFTERGLOW_REMINDER_HOUR", 10)
	includePostMortem := strings.EqualFold(strings.TrimSpace(os.Getenv("AFTERGLOW_MCP_INCLUDE_POSTMORTEM")), "true")

	var tc *tandem.Client
	if c, err := tandem.NewClient(os.Getenv("TANDEM_BIN")); err == nil {
		tc = c
	}

	srv := mcp.NewServer(mcp.Config{
		Client:                 agentclient.New(baseURL, agentToken, ""),
		TandemClient:           tc,
		StatePath:              statePath,
		ConsoleURL:             consoleURL,
		DefaultDays:            defaultDays,
		DefaultHour:            defaultHour,
		IncludePostMortemTools: includePostMortem,
	})

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && err != context.Canceled {
		log.Fatalf("afterglow-mcp: stdio error: %v", err)
	}
}

func parseEnvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}
