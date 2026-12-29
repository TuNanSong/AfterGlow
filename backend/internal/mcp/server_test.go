package mcp

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/afterglow-project/afterglow/internal/agentclient"
	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/engine"
	"github.com/afterglow-project/afterglow/internal/server"
	"github.com/afterglow-project/afterglow/internal/store"
)

func TestMCPStdioSlimToolSuiteAndHiddenPostMortemTools(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mcp-test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	adjClk := server.NewAdjustableClock()
	eng := engine.New(st, adjClk, &engine.MockSMTPProvider{Store: st, Clock: adjClk}, nil)
	srv := server.New(st, eng, server.Config{BootstrapToken: "AGBOOT-mcp-1", DebugMode: true, AdjustableClk: adjClk})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	ownerPub, _, _ := agcrypto.GenerateOwnerSignKeyPair()
	agentClaimKey, _ := agcrypto.RandomBytes(32)
	agentCKID, _ := agcrypto.ComputeClaimKeyID(agentClaimKey)
	nowStr := adjClk.Now().UTC().Format(store.TimeFormatUTC)

	if _, err := st.DB().Exec(`
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash, vault_kdf_salt_b64url, vault_kdf_params_json,
			wrapped_vault_kek_master_json, wrapped_vault_kek_recovery_json, recovery_auth_key_hash,
			owner_sign_pub_b64url, wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-mcp', 'Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', ?, '{}', 'k', ?, ?)
	`, agcrypto.EncodeBase64URL(ownerPub), nowStr, nowStr); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`
		UPDATE pulse_state SET status = 'ACTIVE', state_epoch = 1, verification_round = 1,
			last_alive_utc = ?, last_active_checkin_utc = ?, stage_entered_utc = ?, last_observed_utc = ?
		WHERE id = 1
	`, nowStr, nowStr, nowStr, nowStr); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO recipients (id, label, email, recipient_kind, claim_key_id, status, created_utc, updated_utc)
		VALUES ('rcpt-exec', 'Agent', 'agent@agent.afterglow.internal', 'AGENT', ?, 'ACTIVE', ?, ?)
	`, agentCKID, nowStr, nowStr); err != nil {
		t.Fatal(err)
	}

	reg, err := eng.RegisterAgent(context.Background(), engine.RegisterAgentParams{
		Label: "MCP Executor", Role: engine.AgentRoleExecutor, BoundRecipientID: "rcpt-exec",
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Daily mode hides post-mortem tools from tools/list (only 2 daily tools exposed)
	dailySrv := NewServer(Config{
		Client:     agentclient.New(ts.URL, reg.BearerToken, ""),
		StatePath:  filepath.Join(t.TempDir(), "state.json"),
		ConsoleURL: ts.URL,
	})

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"afterglow_pulse_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"afterglow_poll_directives","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"afterglow_agent_heartbeat","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"afterglow_passive_checkin","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"afterglow_decrypt_directive","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"resources/read","params":{"uri":"afterglow://pulse/status"}}`,
	}

	var out bytes.Buffer
	if err := dailySrv.ServeStdio(context.Background(), strings.NewReader(strings.Join(requests, "\n")+"\n"), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("expected 8 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}
	// tools/list in daily mode must contain the 2 daily tools and hide the 2 post-mortem tools
	if !strings.Contains(lines[1], "afterglow_pulse_status") || !strings.Contains(lines[1], "afterglow_sync_tandem_reminder") {
		t.Fatalf("daily tools/list missing core daily tools: %s", lines[1])
	}
	for _, hidden := range []string{"afterglow_poll_directives", "afterglow_report_directive", "afterglow_agent_heartbeat", "afterglow_passive_checkin", "afterglow_decrypt_directive"} {
		if strings.Contains(lines[1], hidden) {
			t.Fatalf("daily tools/list must not expose %s: %s", hidden, lines[1])
		}
	}
	// pulse status works
	if !strings.Contains(lines[2], "ACTIVE") || !strings.Contains(lines[2], "next_strong_checkin_due_utc") {
		t.Fatalf("pulse status unexpected: %s", lines[2])
	}
	// daily mode must reject post-mortem tool calls fail-closed
	if !strings.Contains(lines[3], "disabled in daily mode") {
		t.Fatalf("daily mode poll_directives must fail closed: %s", lines[3])
	}
	// removed 3 tools return unknown tool error
	for idx, removed := range []string{"afterglow_agent_heartbeat", "afterglow_passive_checkin", "afterglow_decrypt_directive"} {
		if !strings.Contains(lines[4+idx], "unknown tool "+removed) {
			t.Fatalf("expected removed tool %s to return unknown tool, got: %s", removed, lines[4+idx])
		}
	}
	// resource read works
	if !strings.Contains(lines[7], "afterglow://pulse/status") || !strings.Contains(lines[7], "ACTIVE") {
		t.Fatalf("resources/read unexpected: %s", lines[7])
	}

	// 2. Post-mortem mode lists all 4 retained tools and allows pre-mortem poll (which still returns empty list)
	postSrv := NewServer(Config{
		Client:                 agentclient.New(ts.URL, reg.BearerToken, ""),
		StatePath:              filepath.Join(t.TempDir(), "state2.json"),
		ConsoleURL:             ts.URL,
		IncludePostMortemTools: true,
	})
	var out2 bytes.Buffer
	postReqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"afterglow_poll_directives","arguments":{}}}`,
	}, "\n") + "\n"
	if err := postSrv.ServeStdio(context.Background(), strings.NewReader(postReqs), &out2); err != nil {
		t.Fatalf("post-mortem ServeStdio failed: %v", err)
	}
	postLines := strings.Split(strings.TrimSpace(out2.String()), "\n")
	if len(postLines) != 2 {
		t.Fatalf("expected 2 post-mortem responses, got %d", len(postLines))
	}
	for _, kept := range []string{"afterglow_pulse_status", "afterglow_sync_tandem_reminder", "afterglow_poll_directives", "afterglow_report_directive"} {
		if !strings.Contains(postLines[0], kept) {
			t.Fatalf("post-mortem tools/list missing %s: %s", kept, postLines[0])
		}
	}
	if !strings.Contains(postLines[1], `\"directives\": []`) {
		t.Fatalf("post-mortem pre-release poll_directives must still be empty: %s", postLines[1])
	}
}
