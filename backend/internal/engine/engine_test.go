package engine

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	"github.com/afterglow-project/afterglow/internal/store"
	"github.com/google/uuid"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t.UTC()} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type flakyMailer struct {
	mu           sync.Mutex
	failNext     int
	alwaysFail   bool
	delivered    []MailMessage
	mockFallback *MockSMTPProvider
}

func (f *flakyMailer) Send(ctx context.Context, msg MailMessage) (*MailSendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.alwaysFail {
		return nil, errors.New("smtp connection refused")
	}
	if f.failNext > 0 {
		f.failNext--
		f.delivered = append(f.delivered, msg)
		return nil, errors.New("i/o timeout after DATA")
	}
	f.delivered = append(f.delivered, msg)
	if f.mockFallback != nil {
		return f.mockFallback.Send(ctx, msg)
	}
	return &MailSendResult{ProviderMessageID: "prov-" + uuid.NewString()}, nil
}

type memAnchor struct {
	mu          sync.Mutex
	unreachable bool
	latest      map[string]*AnchorPeerState
}

func newMemAnchor() *memAnchor { return &memAnchor{latest: make(map[string]*AnchorPeerState)} }

func (a *memAnchor) PushCheckpoint(_ context.Context, endpoint, _ string, cp AnchorCheckpoint) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.unreachable {
		return errors.New("anchor network unreachable")
	}
	prev := a.latest[endpoint]
	if prev != nil && (cp.StateEpoch < prev.StateEpoch || cp.AuditSeq < prev.AuditSeq) {
		return errors.New("anchor rejected rollback checkpoint")
	}
	a.latest[endpoint] = &AnchorPeerState{
		PeerID:                  endpoint,
		InstanceID:              cp.InstanceID,
		StateEpoch:              cp.StateEpoch,
		AuditSeq:                cp.AuditSeq,
		ChainHeadHashB64URL:     cp.ChainHeadHashB64URL,
		EmergencyBundleRevision: cp.EmergencyBundleRevision,
	}
	return nil
}

func (a *memAnchor) FetchLatest(_ context.Context, endpoint, _ string) (*AnchorPeerState, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.unreachable {
		return nil, errors.New("anchor network unreachable")
	}
	return a.latest[endpoint], nil
}

const testExecutorSecret = "exec-high-entropy-secret-9988"

var (
	cachedExecHashOnce sync.Once
	cachedExecHash     string
)

func getTestExecutorHash(t *testing.T) string {
	t.Helper()
	cachedExecHashOnce.Do(func() {
		var err error
		cachedExecHash, err = HashSecretArgon2id(testExecutorSecret)
		if err != nil {
			panic(err)
		}
	})
	return cachedExecHash
}

type testHarness struct {
	st        *store.Store
	clk       *fakeClock
	mailer    *flakyMailer
	anchor    *memAnchor
	eng       *Engine
	ownerPub  ed25519.PublicKey
	ownerPriv ed25519.PrivateKey
	ownerKEK  []byte
	dbPath    string
}

func newHarness(t *testing.T) *testHarness {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "afterglow.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	clk := newFakeClock(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	mailer := &flakyMailer{mockFallback: &MockSMTPProvider{Store: st, Clock: clk}}
	anchor := newMemAnchor()
	eng := New(st, clk, mailer, anchor)

	pub, priv, _ := agcrypto.GenerateOwnerSignKeyPair()
	kek, _ := agcrypto.RandomBytes(32)
	nowStr := clk.Now().Format(store.TimeFormatUTC)

	err = st.WithTx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`
			INSERT INTO owner_profile (
				id, instance_id, display_name, email, login_password_hash,
				vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
				wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
				wrapped_sign_priv_owner_json, kill_switch_hash, executor_id, executor_email, executor_auth_hash, created_utc, updated_utc
			) VALUES (1, 'inst-1', '测试主人', 'owner@example.com', 'hash', 'salt', '{}', '{}', '{}', 'rechash', ?, '{}', 'kshash', 'exec-1', 'executor@example.com', ?, ?, ?)
		`, agcrypto.EncodeBase64URL(pub), getTestExecutorHash(t), nowStr, nowStr); err != nil {
			return err
		}
		return eng.ActivateOnSetupTx(context.Background(), tx, "owner-1")
	})
	if err != nil {
		t.Fatalf("setup owner: %v", err)
	}
	return &testHarness{
		st:        st,
		clk:       clk,
		mailer:    mailer,
		anchor:    anchor,
		eng:       eng,
		ownerPub:  pub,
		ownerPriv: priv,
		ownerKEK:  kek,
		dbPath:    dbPath,
	}
}

func (h *testHarness) addWitness(t *testing.T, id, name, email, passphrase string) {
	t.Helper()
	now := h.clk.Now().Format(store.TimeFormatUTC)
	hash, err := HashSecretArgon2id(passphrase)
	if err != nil {
		t.Fatalf("hash witness passphrase: %v", err)
	}
	_, err = h.st.DB().Exec(`
		INSERT INTO witnesses (id, display_name, email, passphrase_hash, status, created_utc, updated_utc)
		VALUES (?, ?, ?, ?, 'ACTIVE', ?, ?)
	`, id, name, email, hash, now, now)
	if err != nil {
		t.Fatalf("add witness: %v", err)
	}
}

func (h *testHarness) setShortPolicy(t *testing.T, quorum int64) {
	t.Helper()
	_, err := h.eng.UpdatePolicy(context.Background(), PolicyUpdate{
		HeartbeatIntervalSec:   3600, // 1h
		WarningDurationSec:     1800, // 30m
		GraceDurationSec:       1800, // 30m
		VerificationTimeoutSec: 7200, // 2h
		ObjectionDurationSec:   1800, // 30m
		MaxPassiveStreakSec:    7200, // 2h
		RequiredWitnessQuorum:  quorum,
		ConfirmNoWitnessRisk:   quorum == 0,
		MaxTickGapSec:          600,  // 10m
		MaxClockJumpSec:        3600, // 1h
		ProviderOutagePauseSec: 900,  // 15m
	}, "owner-1")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}
}

func (h *testHarness) advanceStepByStep(t *testing.T, total, step time.Duration) {
	t.Helper()
	ctx := context.Background()
	for elapsed := time.Duration(0); elapsed < total; elapsed += step {
		h.clk.Advance(step)
		if _, err := h.eng.Tick(ctx); err != nil {
			t.Fatalf("tick failed: %v", err)
		}
		if _, err := h.eng.ProcessOutboxOnce(ctx); err != nil {
			t.Fatalf("process outbox failed: %v", err)
		}
	}
}

func (h *testHarness) extractLatestMailToken(t *testing.T, toEmail string) string {
	t.Helper()
	var body string
	err := h.st.DB().QueryRow(`SELECT body_text FROM mock_mailbox WHERE to_email = ? ORDER BY rowid DESC LIMIT 1`, toEmail).Scan(&body)
	if err != nil {
		t.Fatalf("read mail for %s: %v", toEmail, err)
	}
	idx := strings.Index(body, "#token=")
	if idx < 0 {
		t.Fatalf("missing token in mail body: %s", body)
	}
	return strings.TrimSpace(body[idx+len("#token="):])
}

func TestPolicyOverflowAndBoundsRejected(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// Overflow values that previously wrapped time.Duration negative (MiniMax P0-1)
	badCases := []PolicyUpdate{
		{HeartbeatIntervalSec: 9223372036854775807, WarningDurationSec: 3600, GraceDurationSec: 3600, ObjectionDurationSec: 3600, MaxPassiveStreakSec: 3600, RequiredWitnessQuorum: 1},
		{HeartbeatIntervalSec: 3600, WarningDurationSec: 18446744074, GraceDurationSec: 3600, ObjectionDurationSec: 3600, MaxPassiveStreakSec: 3600, RequiredWitnessQuorum: 1},
		{HeartbeatIntervalSec: 3600, WarningDurationSec: 3600, GraceDurationSec: 3600, ObjectionDurationSec: 3600, MaxPassiveStreakSec: 3600, MaxTickGapSec: 9223372036854775807, RequiredWitnessQuorum: 1},
	}
	for _, p := range badCases {
		if _, err := h.eng.UpdatePolicy(ctx, p, "owner-1"); !errors.Is(err, ErrInvalidPolicyValue) {
			t.Errorf("expected ErrInvalidPolicyValue for overflow policy %+v, got %v", p, err)
		}
	}
}

func TestOutboxNeverStoresPlaintextTokensAndQuickCheckinAtomic(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	h.addWitness(t, "w1", "见证人1", "w1@example.com", "wit-secret-1")
	ctx := context.Background()

	// Advance into WARNING
	h.advanceStepByStep(t, 65*time.Minute, 5*time.Minute)

	// Verify outbox_deliveries.body_text NEVER stores raw token (only placeholder)
	var outboxBody string
	if err := h.st.DB().QueryRow(`SELECT body_text FROM outbox_deliveries WHERE kind = 'OWNER_WARNING' LIMIT 1`).Scan(&outboxBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outboxBody, ActionTokenPlaceholder) {
		t.Fatalf("expected outbox body to contain placeholder, got: %s", outboxBody)
	}
	// Verify ephemeral raw token was scrubbed from quick_checkin_tokens after provider acceptance!
	var ephemeral string
	if err := h.st.DB().QueryRow(`SELECT raw_token_ephemeral FROM quick_checkin_tokens LIMIT 1`).Scan(&ephemeral); err != nil {
		t.Fatal(err)
	}
	if ephemeral != "" {
		t.Fatalf("ephemeral raw token MUST be scrubbed after dispatch, got len=%d", len(ephemeral))
	}

	// Owner uses delivered quick-checkin token -> atomic single-tx reset to ACTIVE
	tok := h.extractLatestMailToken(t, "owner@example.com")
	ps, err := h.eng.ConsumeQuickCheckinToken(ctx, tok)
	if err != nil || ps.Status != StatusActive {
		t.Fatalf("quick checkin failed: status=%v err=%v", ps, err)
	}
	// Replaying token must fail
	if _, err := h.eng.ConsumeQuickCheckinToken(ctx, tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken on replay, got %v", err)
	}
}

func TestQuickCheckinCannotSilentlyClearPausedAnomaly(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	ctx := context.Background()

	// Reach WARNING to obtain a quick-checkin token
	h.advanceStepByStep(t, 65*time.Minute, 5*time.Minute)
	tok := h.extractLatestMailToken(t, "owner@example.com")

	// Inject clock backward -> PAUSED_ANOMALY
	h.clk.Advance(-15 * time.Minute)
	ps, _ := h.eng.Tick(ctx)
	if ps.Status != StatusPausedAnomaly {
		t.Fatalf("expected PAUSED_ANOMALY, got %s", ps.Status)
	}
	// Quick-checkin link MUST NOT clear PAUSED_ANOMALY
	if _, err := h.eng.ConsumeQuickCheckinToken(ctx, tok); !errors.Is(err, ErrAnomalyRequiresResolve) {
		t.Fatalf("expected ErrAnomalyRequiresResolve, got %v", err)
	}
	// Explicit ResolveAnomalyByOwner succeeds
	ps, err := h.eng.ResolveAnomalyByOwner(ctx, "owner-1", "verified NTP sync restored")
	if err != nil || ps.Status != StatusActive {
		t.Fatalf("ResolveAnomalyByOwner failed: %v", err)
	}
}

func TestVerificationEarlyVetoNoDeadlockAndObjectionResetReissuesTokens(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 2) // 2-of-3 quorum
	h.addWitness(t, "w1", "见证人甲", "w1@example.com", "wit-pass-1")
	h.addWitness(t, "w2", "见证人乙", "w2@example.com", "wit-pass-2")
	h.addWitness(t, "w3", "恶意见证人丙", "w3@example.com", "wit-pass-3")
	ctx := context.Background()

	// Reach VERIFICATION
	h.advanceStepByStep(t, 145*time.Minute, 5*time.Minute)
	tok1 := h.extractLatestMailToken(t, "w1@example.com")
	tok2 := h.extractLatestMailToken(t, "w2@example.com")
	tok3 := h.extractLatestMailToken(t, "w3@example.com")

	// P0-2 scenario: W1 confirms (1 < 2), W3 IMMEDIATELY vetoes BEFORE W2 confirms -> REVIEW_REQUIRED
	if _, err := h.eng.SubmitWitnessDecision(ctx, tok1, "wit-pass-1", "CONFIRMED", "ok", nil); err != nil {
		t.Fatal(err)
	}
	ps, err := h.eng.SubmitWitnessDecision(ctx, tok3, "wit-pass-3", "VETOED", "malicious early veto", nil)
	if err != nil || ps.Status != StatusReviewRequired {
		t.Fatalf("expected REVIEW_REQUIRED, got %v (%v)", ps, err)
	}
	// Executor cannot resolve yet while confirmedCount=1 < quorum=2
	if _, err := h.eng.ResolveReviewToObjectionWindow(ctx, "exec-1", testExecutorSecret, "premature"); err == nil {
		t.Fatal("must not resolve review before quorum is satisfied")
	}
	// W2 can STILL submit CONFIRMED using VERIFY_STAGE token in REVIEW_REQUIRED (no deadlock!)
	if _, err := h.eng.SubmitWitnessDecision(ctx, tok2, "wit-pass-2", "CONFIRMED", "verified offline", nil); err != nil {
		t.Fatalf("W2 must be able to confirm in REVIEW_REQUIRED: %v", err)
	}
	// Wrong executor credential must be rejected
	if _, err := h.eng.ResolveReviewToObjectionWindow(ctx, "exec-1", "wrong-secret", "bad"); !errors.Is(err, ErrUnauthorizedExecutor) {
		t.Fatalf("expected ErrUnauthorizedExecutor, got %v", err)
	}
	// Valid executor resolves review -> OBJECTION_WINDOW (with refreshed last_observed_utc!)
	ps, err = h.eng.ResolveReviewToObjectionWindow(ctx, "exec-1", testExecutorSecret, "verified death certificate")
	if err != nil || ps.Status != StatusObjectionWindow {
		t.Fatalf("expected OBJECTION_WINDOW, got %v (%v)", ps, err)
	}
	_, _ = h.eng.ProcessOutboxOnce(ctx)

	// P0-3 scenario: Inject 3-day downtime inside OBJECTION_WINDOW -> timer resets AND fresh OBJECTION_VETO tokens are issued!
	h.clk.Advance(3 * 24 * time.Hour)
	ps, err = h.eng.Tick(ctx)
	if err != nil || ps.Status != StatusObjectionWindow {
		t.Fatalf("expected OBJECTION_WINDOW timer reset after 3d downtime, got %v (%v)", ps, err)
	}
	_, _ = h.eng.ProcessOutboxOnce(ctx)
	// New veto token sent to W1 after downtime reset MUST be usable!
	freshVetoTok := h.extractLatestMailToken(t, "w1@example.com")
	if _, err := h.eng.InspectWitnessToken(ctx, freshVetoTok); err != nil {
		t.Fatalf("fresh OBJECTION_VETO token after downtime reset must be valid: %v", err)
	}
}

func TestAnchorForkDetectionRevisionRollbackAndFailClosedUnreachable(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	nowStr := h.clk.Now().Format(store.TimeFormatUTC)
	_, err := h.st.DB().Exec(`
		INSERT INTO anchor_peers (id, label, kind, endpoint_url, shared_secret, enabled, created_utc)
		VALUES ('anchor-vps2', 'VPS2', 'VPS_WATCHDOG', 'https://vps2.example/anchor', 'sec', 1, ?)
	`, nowStr)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.eng.PushAnchorCheckpoints(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. Codex P0-1: Same (state_epoch, audit_seq), DIFFERENT chain_head_hash -> AUDIT_CHAIN_FORK_DETECTED!
	h.anchor.latest["https://vps2.example/anchor"].ChainHeadHashB64URL = "FORKED_REMOTE_HEAD_HASH"
	detected, err := h.eng.ReconcileAnchorsOnStartup(ctx)
	if err != nil || !detected {
		t.Fatalf("expected fork detection, detected=%v err=%v", detected, err)
	}
	ps, _ := h.eng.GetPulseState(ctx)
	if ps.Status != StatusPausedAnomaly || !strings.HasPrefix(ps.AnomalyReason, "AUDIT_CHAIN_FORK_DETECTED") {
		t.Fatalf("expected AUDIT_CHAIN_FORK_DETECTED, got %s (%s)", ps.Status, ps.AnomalyReason)
	}

	// Resolve anomaly and re-sync clean checkpoint
	_, _ = h.eng.ResolveAnomalyByOwner(ctx, "owner-1", "resolved")
	_ = h.eng.PushAnchorCheckpoints(ctx)

	// 2. Fail-closed when ALL enabled anchors are unreachable on startup
	h.anchor.unreachable = true
	detected, err = h.eng.ReconcileAnchorsOnStartup(ctx)
	if err != nil || !detected {
		t.Fatalf("expected fail-closed anomaly when all anchors unreachable, detected=%v err=%v", detected, err)
	}
	ps, _ = h.eng.GetPulseState(ctx)
	if ps.Status != StatusPausedAnomaly || ps.AnomalyReason != "ANCHOR_ALL_UNREACHABLE_ON_STARTUP" {
		t.Fatalf("expected ANCHOR_ALL_UNREACHABLE_ON_STARTUP, got %s (%s)", ps.Status, ps.AnomalyReason)
	}
}

func TestAuditTableImmutabilityTriggersAndInvalidStageTimestampAnomaly(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// SQLite triggers MUST block UPDATE and DELETE on audit_events
	if _, err := h.st.DB().Exec(`UPDATE audit_events SET event_type = 'HACKED' WHERE seq = 1`); err == nil {
		t.Fatal("expected trigger to block UPDATE on audit_events")
	}
	if _, err := h.st.DB().Exec(`DELETE FROM audit_events WHERE seq = 1`); err == nil {
		t.Fatal("expected trigger to block DELETE on audit_events")
	}

	// Corrupt stage_entered_utc in WARNING -> Tick MUST enter PAUSED_ANOMALY instead of silently stalling
	h.setShortPolicy(t, 1)
	h.advanceStepByStep(t, 65*time.Minute, 5*time.Minute)
	_, err := h.st.DB().Exec(`UPDATE pulse_state SET stage_entered_utc = 'not-a-time' WHERE id = 1`)
	if err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(5 * time.Minute)
	ps, err := h.eng.Tick(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ps.Status != StatusPausedAnomaly || ps.AnomalyReason != "INVALID_STAGE_ENTERED_TIME" {
		t.Fatalf("expected PAUSED_ANOMALY(INVALID_STAGE_ENTERED_TIME), got %s (%s)", ps.Status, ps.AnomalyReason)
	}
}

func TestPassiveTokenValidationDeduplicationAndEndToEndRelease(t *testing.T) {
	h := newHarness(t)
	h.setShortPolicy(t, 1) // max_passive_streak = 2h, quorum = 1
	h.addWitness(t, "w1", "见证人甲", "w1@example.com", "wit-pass-1")
	ctx := context.Background()

	// Issue real passive token
	_, rawPTok, err := h.eng.IssuePassiveToken(ctx, "apple_watch", 30*24*time.Hour, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	// Invalid token rejected
	if _, err := h.eng.PassiveCheckin(ctx, "invalid-token", "127.0.0.x"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
	// Valid token within 2h streak succeeds
	h.clk.Advance(1 * time.Hour)
	if _, err := h.eng.PassiveCheckin(ctx, rawPTok, "127.0.0.x"); err != nil {
		t.Fatalf("valid passive checkin failed: %v", err)
	}
	// Past 2h streak: calling 3 times must reject AND enqueue ONLY 1 deduplicated email (no flood!)
	h.clk.Advance(70 * time.Minute)
	for i := 0; i < 3; i++ {
		if _, err := h.eng.PassiveCheckin(ctx, rawPTok, "127.0.0.x"); !errors.Is(err, ErrActiveCheckinRequired) {
			t.Fatalf("expected ErrActiveCheckinRequired, got %v", err)
		}
	}
	var limitMailCount int
	_ = h.st.DB().QueryRow(`SELECT COUNT(1) FROM outbox_deliveries WHERE kind = 'OWNER_PASSIVE_LIMIT'`).Scan(&limitMailCount)
	if limitMailCount != 1 {
		t.Fatalf("expected exactly 1 deduplicated OWNER_PASSIVE_LIMIT mail, got %d", limitMailCount)
	}

	// Add encrypted signed bundle & walk through full release to RELEASE_SUBMITTED + offline decrypt
	claimKey, _ := agcrypto.RandomBytes(32)
	claimKeyID, _ := agcrypto.ComputeClaimKeyID(claimKey)
	secret := "致家人：一切安好，密码与账单指引都在这里。"
	created, err := agcrypto.CreateSignedBundle(agcrypto.BundleCreateParams{
		BundleID:         "bnd-full-1",
		ReleaseID:        "rel-pending",
		ItemID:           "item-full-1",
		ItemVersion:      1,
		CreatedAt:        h.clk.Now(),
		RecipientID:      "rcpt-1",
		RecipientLabel:   "家人",
		OwnerSignPriv:    h.ownerPriv,
		IncludeOwnerWrap: true,
		OwnerVaultKEK:    h.ownerKEK,
		ClaimKey:         claimKey,
		Plaintext:        []byte(secret),
	})
	if err != nil {
		t.Fatal(err)
	}
	mCanon, _ := agcrypto.MarshalCanonicalJSON(created.SignedBundle.Manifest)
	woJSON, _ := json.Marshal(created.WrappedDEKOwner)
	wrJSON, _ := json.Marshal(created.SignedBundle.Manifest.WrappedDEK)
	nowStr := h.clk.Now().Format(store.TimeFormatUTC)
	_, _ = h.st.DB().Exec(`INSERT INTO recipients (id, label, email, claim_key_id, status, created_utc, updated_utc) VALUES ('rcpt-1','家人','fam@example.com',?,'ACTIVE',?,?)`, claimKeyID, nowStr, nowStr)
	_, _ = h.st.DB().Exec(`INSERT INTO vault_items (id, category, title_label, item_version, schema_version, crypto_suite, payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url, wrapped_dek_owner_json, status, created_utc, updated_utc) VALUES ('item-full-1','letter','家书',1,?,?,?,?,?,?,?,'ACTIVE',?,?)`,
		created.SignedBundle.Manifest.SchemaVersion, created.SignedBundle.Manifest.CryptoSuite,
		created.SignedBundle.Manifest.Payload.NonceB64URL, created.SignedBundle.Manifest.Payload.CiphertextB64URL,
		created.SignedBundle.Manifest.Payload.AADB64URL, created.SignedBundle.Manifest.Payload.CiphertextSHA256B64URL,
		string(woJSON), nowStr, nowStr)
	_, _ = h.st.DB().Exec(`INSERT INTO vault_item_grants (id, item_id, item_version, recipient_id, delivery_mode, bundle_id, wrapped_dek_recipient_json, bundle_manifest_json, owner_signature_b64url, status, created_utc) VALUES ('g1','item-full-1',1,'rcpt-1','claim_key_v1','bnd-full-1',?,?,?,'ACTIVE',?)`,
		string(wrJSON), string(mCanon), created.SignedBundle.OwnerSignatureB64URL, nowStr)

	// Owner does active check-in, then goes silent through WARNING -> GRACE -> VERIFICATION
	_, _ = h.eng.OwnerActiveCheckin(ctx, "web", "owner-1")
	h.advanceStepByStep(t, 145*time.Minute, 5*time.Minute)
	witTok := h.extractLatestMailToken(t, "w1@example.com")
	ps, err := h.eng.SubmitWitnessDecision(ctx, witTok, "wit-pass-1", "CONFIRMED", "verified", nil)
	if err != nil || ps.Status != StatusObjectionWindow {
		t.Fatalf("expected OBJECTION_WINDOW, got %v (%v)", ps, err)
	}
	h.advanceStepByStep(t, 40*time.Minute, 5*time.Minute)
	ps, _ = h.eng.GetPulseState(ctx)
	if ps.Status != StatusReleaseSubmitted {
		t.Fatalf("expected RELEASE_SUBMITTED, got %s", ps.Status)
	}
	var attJSON string
	if err := h.st.DB().QueryRow(`SELECT attachment_json FROM mock_mailbox WHERE to_email = 'fam@example.com' LIMIT 1`).Scan(&attJSON); err != nil {
		t.Fatal(err)
	}
	b, err := agcrypto.ParseSignedBundleStrict([]byte(attJSON))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := agcrypto.DecryptSignedBundle(h.ownerPub, claimKey, b)
	if err != nil || string(pt) != secret {
		t.Fatalf("end-to-end offline decrypt failed: err=%v got=%q", err, string(pt))
	}

	// Verify health check runs cleanly
	rep, err := h.eng.RunHealthCheck(ctx)
	if err != nil || len(rep.Items) < 10 {
		t.Fatalf("unexpected health report: %+v (%v)", rep, err)
	}
	_ = os.Remove(h.dbPath + ".bak")
}

func TestDowntime30DaysAndSMTPOutageBlocking(t *testing.T) {
	// 1. 30-day downtime in ACTIVE / WARNING / GRACE / OBJECTION_WINDOW never skips or releases
	stages := []Status{StatusActive, StatusWarning, StatusGrace, StatusObjectionWindow}
	for _, target := range stages {
		t.Run("downtime_30d_"+string(target), func(t *testing.T) {
			h := newHarness(t)
			h.setShortPolicy(t, 0)
			ctx := context.Background()
			switch target {
			case StatusWarning:
				h.advanceStepByStep(t, 65*time.Minute, 5*time.Minute)
			case StatusGrace:
				h.advanceStepByStep(t, 100*time.Minute, 5*time.Minute)
			case StatusObjectionWindow:
				h.advanceStepByStep(t, 140*time.Minute, 5*time.Minute)
			}
			ps, _ := h.eng.GetPulseState(ctx)
			if ps.Status != target {
				t.Fatalf("expected %s, got %s", target, ps.Status)
			}
			h.clk.Advance(30 * 24 * time.Hour)
			after, err := h.eng.Tick(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status == StatusReleasing || after.Status == StatusReleaseSubmitted {
				t.Fatalf("CRITICAL: 30d downtime in %s jumped to %s", target, after.Status)
			}
			if target == StatusActive && after.Status != StatusPausedAnomaly {
				t.Fatalf("expected PAUSED_ANOMALY for 30d jump in ACTIVE, got %s", after.Status)
			}
			if target != StatusActive && after.Status != target {
				t.Fatalf("expected %s timer reset, got %s", target, after.Status)
			}
		})
	}

	// 2. SMTP outage blocks WARNING -> GRACE and pauses safely
	h := newHarness(t)
	h.setShortPolicy(t, 1)
	h.addWitness(t, "w1", "W1", "w1@example.com", "pass-1")
	h.mailer.alwaysFail = true
	h.advanceStepByStep(t, 95*time.Minute, 5*time.Minute)
	ps, _ := h.eng.GetPulseState(context.Background())
	if ps.Status != StatusPausedAnomaly || ps.AnomalyReason != "PROVIDER_OUTAGE_WARNING" {
		t.Fatalf("expected PAUSED_ANOMALY(PROVIDER_OUTAGE_WARNING), got %s (%s)", ps.Status, ps.AnomalyReason)
	}
}

func TestAtLeastOnceOutboxRetryAndRevocationCancellation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	err := h.st.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      1,
			ItemID:          "item-retry",
			ItemVersion:     1,
			RecipientID:     "rcpt-retry",
			NotificationSeq: 1,
			Kind:            "HEALTH_ALERT",
			TargetEmail:     "owner@example.com",
			Subject:         "retry test",
			BodyText:        "body",
			Now:             h.clk.Now(),
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.mailer.failNext = 1
	_, _ = h.eng.ProcessOutboxOnce(ctx)
	h.clk.Advance(2 * time.Minute)
	_, _ = h.eng.ProcessOutboxOnce(ctx)
	if len(h.mailer.delivered) != 2 || h.mailer.delivered[0].RFCMessageID != h.mailer.delivered[1].RFCMessageID {
		t.Fatalf("expected 2 At-Least-Once attempts with identical RFC Message-ID, got %d", len(h.mailer.delivered))
	}

	// Unclaimed delivery cancelled on revocation is never sent
	err = h.st.WithTx(ctx, func(tx *sql.Tx) error {
		_, _, err := enqueueOutboxTx(ctx, tx, OutboxEnqueueParams{
			StateEpoch:      1,
			ItemID:          "item-cancel",
			ItemVersion:     1,
			RecipientID:     "rcpt-cancel",
			NotificationSeq: 1,
			Kind:            "RECIPIENT_BUNDLE",
			TargetEmail:     "r2@example.com",
			Subject:         "cancel test",
			BodyText:        "body",
			Now:             h.clk.Now(),
		})
		if err != nil {
			return err
		}
		n, err := CancelPendingOutboxForRecipientItemTx(ctx, tx, "rcpt-cancel", "item-cancel", h.clk.Now())
		if err != nil || n != 1 {
			return fmt.Errorf("expected 1 cancelled, got %d (%v)", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	before := len(h.mailer.delivered)
	_, _ = h.eng.ProcessOutboxOnce(ctx)
	if len(h.mailer.delivered) != before {
		t.Fatal("cancelled outbox delivery must NOT be dispatched")
	}
}

func TestTruncateUTF8BytesPreservesValidUTF8OnChineseAnomalyNote(t *testing.T) {
	longChinese := strings.Repeat("已核对服务器时间与审计链确认无异常", 40) // > 1800 UTF-8 bytes
	truncated := truncateUTF8Bytes(longChinese, MaxTextNoteBytes)
	if len(truncated) > MaxTextNoteBytes || !utf8.ValidString(truncated) {
		t.Fatalf("truncateUTF8Bytes broke UTF-8 or exceeded max bytes: len=%d valid=%v", len(truncated), utf8.ValidString(truncated))
	}

	h := newHarness(t)
	ctx := context.Background()
	// Force PAUSED_ANOMALY via large clock backward jump
	h.clk.Advance(-2 * time.Hour)
	ps, err := h.eng.Tick(ctx)
	if err != nil || ps.Status != StatusPausedAnomaly {
		t.Fatalf("expected PAUSED_ANOMALY, got %v (%v)", ps, err)
	}
	h.clk.Advance(2 * time.Hour)
	// Resolve with >512-byte multi-byte Chinese note must NOT fail Canonical JSON UTF-8 validation
	ps, err = h.eng.ResolveAnomalyByOwner(ctx, "owner-1", longChinese)
	if err != nil || ps.Status != StatusActive {
		t.Fatalf("ResolveAnomalyByOwner failed on long Chinese note: ps=%+v err=%v", ps, err)
	}
}

func TestTravelSnoozeExtendsDeadlineAndClearsOnCheckin(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Set a 7-day travel snooze while ACTIVE
	ps, err := h.eng.SetTravelSnooze(ctx, 7, "新疆自驾游", "owner-1")
	if err != nil || ps.SnoozeUntilUTC == "" || ps.SnoozeReason != "新疆自驾游" {
		t.Fatalf("SetTravelSnooze failed: ps=%+v err=%v", ps, err)
	}

	// Advance past normal heartbeat (1 hour in harness) by small steps; must stay ACTIVE while snoozed!
	for i := 0; i < 6; i++ {
		h.clk.Advance(30 * time.Minute)
		ps, err = h.eng.Tick(ctx)
		if err != nil {
			t.Fatalf("tick failed: %v", err)
		}
		if ps.Status != StatusActive {
			t.Fatalf("expected ACTIVE during travel snooze, got %s", ps.Status)
		}
	}

	// Owner returns home and checks in -> snooze must clear cleanly
	ps, err = h.eng.OwnerActiveCheckin(ctx, "web_console", "owner-1")
	if err != nil || ps.SnoozeUntilUTC != "" || ps.SnoozeReason != "" {
		t.Fatalf("expected OwnerActiveCheckin to clear travel snooze, got %+v err=%v", ps, err)
	}

	// Reject out-of-range snooze days
	if _, err := h.eng.SetTravelSnooze(ctx, 90, "too long", "owner-1"); !errors.Is(err, ErrInvalidPolicyValue) {
		t.Fatalf("expected ErrInvalidPolicyValue for 90 days, got %v", err)
	}
}
