package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
)

type mockWebhookDispatcher struct {
	mu       sync.Mutex
	failNext int
	requests []WebhookRequest
}

func TestCompanionDeadlineIncludesTravelSnooze(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	ctx := context.Background()
	companion, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{Label: "Travel", Role: AgentRoleCompanion}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	assertDeadline := func(want time.Time) {
		t.Helper()
		view, err := h.eng.GetAgentPulseView(ctx, &companion.Endpoint, "127.0.0.0/24")
		if err != nil {
			t.Fatal(err)
		}
		if view.NextDeadlineUTC != want.Format(store.TimeFormatUTC) {
			t.Fatalf("deadline=%q, want %s", view.NextDeadlineUTC, want)
		}
	}
	normalDeadline := h.clk.Now().Add(time.Hour)
	assertDeadline(normalDeadline)
	if _, err := h.eng.SetTravelSnooze(ctx, 3, "holiday", "owner-1"); err != nil {
		t.Fatal(err)
	}
	assertDeadline(normalDeadline.Add(72 * time.Hour))
	if _, err := h.eng.ClearTravelSnooze(ctx, "owner-1"); err != nil {
		t.Fatal(err)
	}
	assertDeadline(normalDeadline)
}

func (m *mockWebhookDispatcher) Dispatch(_ context.Context, req WebhookRequest) (*WebhookResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests = append(m.requests, req)
	if m.failNext > 0 {
		m.failNext--
		return &WebhookResult{HTTPStatus: 503}, errors.New("agent mac currently powered off")
	}
	return &WebhookResult{HTTPStatus: 202}, nil
}

func TestAgentPrivilegesPreMortemGatePostMortemReleaseOfflineClaimAndWebhook(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 0) // explicit no-witness fast release path for deterministic engine testing
	ctx := context.Background()

	whMock := &mockWebhookDispatcher{failNext: 1} // simulate Mac offline on first webhook attempt!
	h.eng.SetWebhookDispatcher(whMock)

	// 1. Seed a HUMAN recipient and a dedicated AGENT recipient
	humanClaimKey, _ := agcrypto.RandomBytes(32)
	humanCKID, _ := agcrypto.ComputeClaimKeyID(humanClaimKey)
	agentClaimKey, _ := agcrypto.RandomBytes(32)
	agentCKID, _ := agcrypto.ComputeClaimKeyID(agentClaimKey)

	nowStr := h.clk.Now().UTC().Format(store.TimeFormatUTC)
	if _, err := h.st.DB().Exec(`
		INSERT INTO recipients (id, label, email, recipient_kind, claim_key_id, status, created_utc, updated_utc)
		VALUES
			('rcpt-human', 'Family', 'family@example.com', 'HUMAN', ?, 'ACTIVE', ?, ?),
			('rcpt-agent', 'Mac Companion Executor', 'agent-mac@agent.afterglow.internal', 'AGENT', ?, 'ACTIVE', ?, ?)
	`, humanCKID, nowStr, nowStr, agentCKID, nowStr, nowStr); err != nil {
		t.Fatal(err)
	}

	// Create encrypted legacy items: one for human, one cleanup/handover directive for agent
	vaultKEK, _ := agcrypto.RandomBytes(32)
	humanGrant, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID: "bnd-human-1", ReleaseID: "rel-pending", ItemID: "item-finance", ItemVersion: 1,
		CreatedAt: h.clk.Now(), RecipientID: "rcpt-human", RecipientLabel: "Family",
		OwnerSignPriv: h.ownerPriv, IncludeOwnerWrap: true, OwnerVaultKEK: vaultKEK,
		ClaimKey: humanClaimKey, Plaintext: []byte(`{"bank":"CMB","pin":"123456"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	agentGrant, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID: "bnd-agent-1", ReleaseID: "rel-pending", ItemID: "item-cleanup", ItemVersion: 1,
		CreatedAt: h.clk.Now(), RecipientID: "rcpt-agent", RecipientLabel: "Mac Companion Executor",
		OwnerSignPriv: h.ownerPriv, IncludeOwnerWrap: true, OwnerVaultKEK: vaultKEK,
		ClaimKey: agentClaimKey, Plaintext: []byte(`{"schema":"afterglow.legacy_payload.v1","category":"cleanup_directive","disposition":"DESTROY"}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	insertItemAndGrant := func(cat string, g *agcrypto.CreatedItemGrant) {
		mCanon, _ := agcrypto.MarshalCanonicalJSON(g.SignedBundle.Manifest)
		wrapOwner, _ := json.Marshal(g.WrappedDEKOwner)
		wrapRcpt, _ := json.Marshal(g.SignedBundle.Manifest.WrappedDEK)
		if _, err := h.st.DB().Exec(`
			INSERT INTO vault_items (id, category, title_label, item_version, schema_version, crypto_suite,
				payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
				wrapped_dek_owner_json, status, created_utc, updated_utc)
			VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, 'ACTIVE', ?, ?)
		`, g.SignedBundle.Manifest.ItemID, cat, cat, agcrypto.BundleSchemaVersion, agcrypto.CryptoSuiteV1,
			g.SignedBundle.Manifest.Payload.NonceB64URL, g.SignedBundle.Manifest.Payload.CiphertextB64URL,
			g.SignedBundle.Manifest.Payload.AADB64URL, g.SignedBundle.Manifest.Payload.CiphertextSHA256B64URL,
			string(wrapOwner), nowStr, nowStr); err != nil {
			t.Fatal(err)
		}
		if _, err := h.st.DB().Exec(`
			INSERT INTO vault_item_grants (id, item_id, item_version, recipient_id, delivery_mode, bundle_id,
				wrapped_dek_recipient_json, bundle_manifest_json, owner_signature_b64url, status, created_utc)
			VALUES (?, ?, 1, ?, 'claim_key_v1', ?, ?, ?, ?, 'ACTIVE', ?)
		`, "grant-"+g.SignedBundle.Manifest.BundleID, g.SignedBundle.Manifest.ItemID, g.SignedBundle.Manifest.RecipientID,
			g.SignedBundle.Manifest.BundleID, string(wrapRcpt), string(mCanon), g.SignedBundle.OwnerSignatureB64URL, nowStr); err != nil {
			t.Fatal(err)
		}
	}
	insertItemAndGrant("asset_finance", humanGrant)
	insertItemAndGrant("cleanup_directive", agentGrant)

	// 2. Register COMPANION agent: must reject binding a recipient!
	if _, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label: "Bad Companion", Role: AgentRoleCompanion, BoundRecipientID: "rcpt-agent",
	}, "owner-1"); !errors.Is(err, ErrAgentForbiddenRole) {
		t.Fatalf("expected ErrAgentForbiddenRole when companion binds recipient, got %v", err)
	}
	// SSRF / URL validation (strict in production: loopback/private/CGNAT/metadata ALL blocked unless allowInsecure=true)
	for _, badURL := range []string{
		"file:///etc/passwd",
		"http://169.254.169.254/latest",
		"https://100.100.100.200/latest",
		"https://10.0.0.5/internal",
		"https://100.64.0.10/tailscale",
		"http://127.0.0.1:9191/webhook",
		"http://evil.example.com/hook",
		"https://user:pass@evil.com/hook",
	} {
		if err := ValidateWebhookURL(badURL, false); !errors.Is(err, ErrInvalidWebhookURL) {
			t.Fatalf("expected ErrInvalidWebhookURL for %q in prod mode, got %v", badURL, err)
		}
	}
	if err := ValidateWebhookURL("http://127.0.0.1:9191/webhook", true); err != nil {
		t.Fatalf("loopback webhook should be allowed when allowInsecure=true: %v", err)
	}
	// Unknown allowed_action must fail closed
	if _, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label: "Bad Action", Role: AgentRoleExecutor, AllowedActions: []string{"rm_rf_everything"},
	}, "owner-1"); !errors.Is(err, ErrInvalidPolicyValue) {
		t.Fatalf("expected ErrInvalidPolicyValue for unknown action, got %v", err)
	}

	compReg, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label: "Mac Tandem Companion", Role: AgentRoleCompanion,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	execReg, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label:            "Mac Post-Mortem Executor",
		Role:             AgentRoleExecutor,
		BoundRecipientID: "rcpt-agent",
		WebhookURL:       "http://127.0.0.1:9191/webhook",
		AllowedActions:   []string{"pulse_read", "handover_package", "local_cleanup"},
		AllowInsecureURL: true,
	}, "owner-1")
	if err != nil {
		t.Fatal(err)
	}

	compAuth, err := h.eng.AuthenticateAgent(ctx, compReg.BearerToken)
	if err != nil {
		t.Fatal(err)
	}
	execAuth, err := h.eng.AuthenticateAgent(ctx, execReg.BearerToken)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Pre-mortem hard gate: COMPANION forbidden; EXECUTOR gets empty list in ACTIVE!
	if _, _, err := h.eng.ClaimAgentDirectives(ctx, compAuth, 5); !errors.Is(err, ErrAgentForbiddenRole) {
		t.Fatalf("companion must be forbidden from claiming directives, got %v", err)
	}
	preDirs, preStatus, err := h.eng.ClaimAgentDirectives(ctx, execAuth, 5)
	if err != nil || len(preDirs) != 0 || preStatus != StatusActive {
		t.Fatalf("expected 0 pre-mortem directives in ACTIVE, got %d status=%s (err=%v)", len(preDirs), preStatus, err)
	}

	// Verify agent pulse read + heartbeat NEVER extend Owner's last_alive_utc!
	beforePS, _ := h.eng.GetPulseState(ctx)
	h.clk.Advance(30 * time.Second)
	if _, err := h.eng.GetAgentPulseView(ctx, compAuth, "127.0.0.0/24"); err != nil {
		t.Fatal(err)
	}
	if err := h.eng.RecordAgentHeartbeat(ctx, compAuth, "127.0.0.0/24", map[string]any{"tandem": "ok"}); err != nil {
		t.Fatal(err)
	}
	afterPS, _ := h.eng.GetPulseState(ctx)
	if afterPS.LastAliveUTC != beforePS.LastAliveUTC {
		t.Fatalf("agent heartbeat illegally extended owner last_alive_utc: %s -> %s", beforePS.LastAliveUTC, afterPS.LastAliveUTC)
	}

	// 4. Advance state machine through ACTIVE -> WARNING -> GRACE -> OBJECTION_WINDOW -> RELEASING -> RELEASE_SUBMITTED
	// Notice: Mac is offline (webhook fails first try), yet human email delivery STILL completes RELEASE_SUBMITTED!
	advanceSteps := func(total, stepDur time.Duration) {
		for elapsed := time.Duration(0); elapsed < total; elapsed += stepDur {
			h.clk.Advance(stepDur)
			if _, err := h.eng.Tick(ctx); err != nil {
				t.Fatalf("tick failed: %v", err)
			}
			if _, err := h.eng.ProcessOutboxOnce(ctx); err != nil {
				t.Fatalf("outbox failed: %v", err)
			}
		}
	}
	advanceSteps(65*time.Minute, 5*time.Minute) // ACTIVE -> WARNING + email
	advanceSteps(35*time.Minute, 5*time.Minute) // WARNING -> GRACE + email
	advanceSteps(35*time.Minute, 5*time.Minute) // GRACE -> OBJECTION_WINDOW
	advanceSteps(35*time.Minute, 5*time.Minute) // OBJECTION_WINDOW -> RELEASING -> email delivered -> RELEASE_SUBMITTED!

	finalPS, _ := h.eng.GetPulseState(ctx)
	if finalPS.Status != StatusReleaseSubmitted {
		t.Fatalf("expected RELEASE_SUBMITTED even when Mac webhook failed, got %s", finalPS.Status)
	}

	// Verify SMTP email was sent ONLY to HUMAN recipient (NOT to pure AGENT recipient!)
	var humanMails, agentMails int
	_ = h.st.DB().QueryRow(`SELECT COUNT(1) FROM mock_mailbox WHERE to_email = 'family@example.com'`).Scan(&humanMails)
	_ = h.st.DB().QueryRow(`SELECT COUNT(1) FROM mock_mailbox WHERE to_email = 'agent-mac@agent.afterglow.internal'`).Scan(&agentMails)
	if humanMails != 1 || agentMails != 0 {
		t.Fatalf("expected 1 human email and 0 agent emails, got human=%d agent=%d", humanMails, agentMails)
	}

	// 5. Webhook first dispatch fails (Mac powered off), retries after 1m backoff, succeeds and passes HMAC verification!
	if n, err := h.eng.ProcessAgentWebhooksOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first webhook attempt unexpected: n=%d err=%v", n, err)
	}
	h.clk.Advance(2 * time.Minute)
	if n, err := h.eng.ProcessAgentWebhooksOnce(ctx); err != nil || n != 1 {
		t.Fatalf("second webhook attempt unexpected: n=%d err=%v", n, err)
	}
	whMock.mu.Lock()
	if len(whMock.requests) != 2 {
		t.Fatalf("expected 2 webhook attempts, got %d", len(whMock.requests))
	}
	lastWH := whMock.requests[1]
	whMock.mu.Unlock()
	sig := SignWebhookPayload(execReg.WebhookSecret, lastWH.Timestamp, lastWH.Payload)
	if !VerifyWebhookSignature(execReg.WebhookSecret, lastWH.Timestamp, lastWH.Payload, sig) {
		t.Fatal("HMAC-SHA256 webhook signature verification failed")
	}

	// 6. Simulate Mac powered off for 15 FULL DAYS after RELEASE_SUBMITTED!
	// Even 15 days later, when the Mac boots up, it claims the PENDING directive cleanly!
	h.clk.Advance(15 * 24 * time.Hour)
	claimed, claimStatus, err := h.eng.ClaimAgentDirectives(ctx, execAuth, 5)
	if err != nil || len(claimed) != 1 || claimStatus != StatusReleaseSubmitted {
		t.Fatalf("expected 1 claimed directive after 15d Mac offline, got %d status=%s (err=%v)", len(claimed), claimStatus, err)
	}
	dir := claimed[0]
	if dir.Kind != "SIGNED_BUNDLES" || dir.BundleCount != 1 || dir.ClaimToken == "" {
		t.Fatalf("unexpected claimed directive: %+v", dir)
	}

	// Wrong claim_token rejected
	if _, err := h.eng.ReportAgentDirective(ctx, execAuth, dir.ID, "wrong-token", DirectiveStatusSucceeded, nil, ""); !errors.Is(err, ErrDirectiveLeaseDenied) {
		t.Fatalf("expected ErrDirectiveLeaseDenied for wrong claim_token, got %v", err)
	}

	// Transient RETRY deferral returns directive to PENDING so next claim succeeds cleanly!
	if _, err := h.eng.ReportAgentDirective(ctx, execAuth, dir.ID, dir.ClaimToken, DirectiveStatusRetry, map[string]any{"reason": "network_transient"}, "retry later"); err != nil {
		t.Fatalf("report RETRY failed: %v", err)
	}
	claimed2, _, err := h.eng.ClaimAgentDirectives(ctx, execAuth, 5)
	if err != nil || len(claimed2) != 1 || claimed2[0].AttemptCount != 2 {
		t.Fatalf("expected reclaim after RETRY with attempt_count=2, got %+v err=%v", claimed2, err)
	}
	dir = claimed2[0]

	// Report RUNNING then SUCCEEDED (and verify Bundles is NOT echoed back in response!)
	repRun, err := h.eng.ReportAgentDirective(ctx, execAuth, dir.ID, dir.ClaimToken, DirectiveStatusRunning, map[string]any{"step": "decrypting"}, "")
	if err != nil || len(repRun.Bundles) != 0 {
		t.Fatalf("report RUNNING failed or echoed bundles: err=%v bundlesLen=%d", err, len(repRun.Bundles))
	}
	if _, err := h.eng.ReportAgentDirective(ctx, execAuth, dir.ID, dir.ClaimToken, DirectiveStatusSucceeded, map[string]any{"cleaned": 1}, ""); err != nil {
		t.Fatalf("report SUCCEEDED failed: %v", err)
	}
	// Terminal overwrite rejected
	if _, err := h.eng.ReportAgentDirective(ctx, execAuth, dir.ID, dir.ClaimToken, DirectiveStatusFailed, nil, "late error"); !errors.Is(err, ErrDirectiveLeaseDenied) {
		t.Fatalf("expected ErrDirectiveLeaseDenied on terminal directive, got %v", err)
	}

	// Verify immutable audit hash chain remains 100% intact
	if _, _, err := h.st.VerifyAuditChain(ctx); err != nil {
		t.Fatalf("audit chain broken: %v", err)
	}
}

func TestRevokeAgentAlsoRevokesLinkedPassiveTokens(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	reg, err := h.eng.RegisterAgent(ctx, RegisterAgentParams{
		Label: "MacBook Companion",
		Role:  AgentRoleExecutor,
	}, "owner-1")
	if err != nil {
		t.Fatalf("RegisterAgent failed: %v", err)
	}
	_, passiveTok, err := h.eng.IssuePassiveTokenForAgent(ctx, "MacBook Auto", PassiveSourceMacDaemon, reg.Endpoint.ID, 90*24*time.Hour, "owner-1")
	if err != nil {
		t.Fatalf("IssuePassiveTokenForAgent failed: %v", err)
	}
	if _, err := h.eng.PassiveCheckin(ctx, passiveTok, "127.0.0.1"); err != nil {
		t.Fatalf("expected passive checkin before revoke to succeed: %v", err)
	}

	if err := h.eng.RevokeAgent(ctx, reg.Endpoint.ID, "owner-1"); err != nil {
		t.Fatalf("RevokeAgent failed: %v", err)
	}
	if _, err := h.eng.PassiveCheckin(ctx, passiveTok, "127.0.0.1"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected linked passive token to be revoked with agent, got %v", err)
	}
}
