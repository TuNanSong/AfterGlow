package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

func TestExtractSMTPAddress(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "no-reply@example.com", want: "no-reply@example.com"},
		{in: "AfterGlow <no-reply@example.com>", want: "no-reply@example.com"},
		{in: `"AfterGlow Notifier" <alerts@example.org>`, want: "alerts@example.org"},
		{in: "", wantErr: true},
		{in: "not-an-email", wantErr: true},
	}
	for _, tc := range cases {
		got, err := extractSMTPAddress(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("extractSMTPAddress(%q) expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("extractSMTPAddress(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("extractSMTPAddress(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStageMatchesFilterIsolatesHealthStage(t *testing.T) {
	if !stageMatchesFilter(NotifyStageHealth, NotifyStageAll) {
		t.Fatalf("expected HEALTH to match ALL")
	}
	if !stageMatchesFilter(NotifyStageHealth, NotifyStageWarning) {
		t.Fatalf("expected HEALTH to route to WARNING channels")
	}
	if stageMatchesFilter(NotifyStageHealth, NotifyStageGrace) {
		t.Fatalf("expected HEALTH not to route to GRACE-only channels")
	}
	if !stageMatchesFilter(NotifyStageHealthUrgent, NotifyStageGrace) {
		t.Fatalf("expected HEALTH_URGENT to route to GRACE channels")
	}
	if NotifyStageHealth == NotifyStageWarning || NotifyStageHealthUrgent == NotifyStageGrace {
		t.Fatalf("health stages must remain distinct from pulse countdown stages")
	}
}

func TestDowntimeResetInVerificationReissuesFreshWitnessTokens(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)
	ctx := context.Background()

	nowStr := base.Format(store.TimeFormatUTC)
	if _, err := st.DB().Exec(`
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-downtime', 'Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO witnesses (id, display_name, email, passphrase_hash, status, created_utc, updated_utc)
		VALUES ('w-1', 'Alice', 'alice@example.com', 'ph', 'ACTIVE', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed witness: %v", err)
	}
	if _, err := st.DB().Exec(`
		UPDATE pulse_state
		SET status = 'VERIFICATION', state_epoch = 3, verification_round = 1,
		    stage_entered_utc = ?, last_observed_utc = ?, last_alive_utc = ?, last_active_checkin_utc = ?,
		    verification_timeout_sec = 86400, max_tick_gap_sec = 3600, notification_seq = 1
		WHERE id = 1
	`, nowStr, nowStr, nowStr, nowStr); err != nil {
		t.Fatalf("seed pulse: %v", err)
	}
	// Seed an initial token that expired during downtime
	oldExp := base.Add(24 * time.Hour).Format(store.TimeFormatUTC)
	if _, err := st.DB().Exec(`
		INSERT INTO verification_tokens (id, state_epoch, verification_round, witness_id, action_scope, token_hash, raw_token_ephemeral, expires_utc, created_utc)
		VALUES ('old-tok', 3, 1, 'w-1', 'VERIFY_STAGE', 'oldhash', 'oldraw', ?, ?)
	`, oldExp, nowStr); err != nil {
		t.Fatalf("seed old token: %v", err)
	}

	// Simulate 48h server downtime -> exceeds max_tick_gap_sec and original token expiry
	clk.Advance(48 * time.Hour)
	ps, err := eng.Tick(ctx)
	if err != nil {
		t.Fatalf("tick after downtime: %v", err)
	}
	if ps.Status != StatusVerification {
		t.Fatalf("expected status to remain VERIFICATION after downtime reset, got %s", ps.Status)
	}

	var oldConsumed, oldRaw string
	if err := st.DB().QueryRow(`SELECT consumed_utc, raw_token_ephemeral FROM verification_tokens WHERE id = 'old-tok'`).Scan(&oldConsumed, &oldRaw); err != nil {
		t.Fatalf("query old token: %v", err)
	}
	if oldConsumed == "" || oldRaw != "" {
		t.Fatalf("expected old token to be invalidated and scrubbed, got consumed=%q raw=%q", oldConsumed, oldRaw)
	}

	var freshCount int
	var freshExp string
	if err := st.DB().QueryRow(`
		SELECT COUNT(1), COALESCE(MAX(expires_utc), '')
		FROM verification_tokens
		WHERE witness_id = 'w-1' AND action_scope = 'VERIFY_STAGE' AND consumed_utc = ''
	`).Scan(&freshCount, &freshExp); err != nil {
		t.Fatalf("query fresh token: %v", err)
	}
	if freshCount != 1 {
		t.Fatalf("expected 1 fresh VERIFY_STAGE token reissued, got %d", freshCount)
	}
	expTime, err := time.Parse(store.TimeFormatUTC, freshExp)
	if err != nil || !expTime.After(clk.Now()) {
		t.Fatalf("expected fresh token expiry after current time, got %q", freshExp)
	}
}

func TestEphemeralTokensAreAEADEncryptedAtRestInSQLite(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)
	ctx := context.Background()

	nowStr := base.Format(store.TimeFormatUTC)
	if _, err := st.DB().Exec(`
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-seal', 'Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := st.DB().Exec(`
		UPDATE pulse_state
		SET status = 'ACTIVE', state_epoch = 1, heartbeat_interval_sec = 3600,
		    last_alive_utc = ?, last_active_checkin_utc = ?, stage_entered_utc = ?, last_observed_utc = ?,
		    max_tick_gap_sec = 7200
		WHERE id = 1
	`, nowStr, nowStr, nowStr, nowStr); err != nil {
		t.Fatalf("seed pulse: %v", err)
	}

	// Trigger ACTIVE -> WARNING so quick_checkin_tokens receives a freshly issued token
	clk.Advance(65 * time.Minute)
	if _, err := eng.Tick(ctx); err != nil {
		t.Fatalf("tick to WARNING: %v", err)
	}

	var stored string
	if err := st.DB().QueryRow(`SELECT raw_token_ephemeral FROM quick_checkin_tokens LIMIT 1`).Scan(&stored); err != nil {
		t.Fatalf("query stored token: %v", err)
	}
	if !strings.HasPrefix(stored, ephemeralTokenCipherPrefix) {
		t.Fatalf("expected raw_token_ephemeral to be AEAD sealed with prefix %q, got %q", ephemeralTokenCipherPrefix, stored)
	}
	// A read-only DB attacker reading raw_token_ephemeral cannot use it directly!
	if _, err := eng.ConsumeQuickCheckinToken(ctx, stored); err == nil {
		t.Fatalf("sealed DB column value must NOT be accepted directly as a quick-checkin token")
	}

	// Outbox worker decrypts in memory, dispatches email, and scrubs the column
	if _, err := eng.ProcessOutboxOnce(ctx); err != nil {
		t.Fatalf("process outbox: %v", err)
	}
	var body string
	if err := st.DB().QueryRow(`SELECT body_text FROM mock_mailbox WHERE to_email = 'owner@example.com' ORDER BY received_utc DESC LIMIT 1`).Scan(&body); err != nil {
		t.Fatalf("query mock mailbox: %v", err)
	}
	idx := strings.Index(body, "/quick-checkin#token=")
	if idx == -1 {
		t.Fatalf("expected delivered email to contain quick-checkin link, got: %s", body)
	}
	deliveredTok := strings.Fields(body[idx+len("/quick-checkin#token="):])[0]
	ps, err := eng.ConsumeQuickCheckinToken(ctx, deliveredTok)
	if err != nil || ps.Status != StatusActive {
		t.Fatalf("expected delivered decrypted token to succeed, got status=%v err=%v", ps, err)
	}
}

func TestReleaseEnqueuesLazyAttachmentAndMaterializesOnDispatch(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)
	ctx := context.Background()

	nowStr := base.Format(store.TimeFormatUTC)
	if _, err := st.DB().Exec(`
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-lazy', 'Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO recipients (id, label, email, recipient_kind, claim_key_id, wrapped_claim_key_owner_json, status, created_utc, updated_utc)
		VALUES ('r-1', 'Bob', 'bob@example.com', 'HUMAN', '0123456789abcdef', '{}', 'ACTIVE', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed recipient: %v", err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO vault_items (
			id, category, title_label, item_version, schema_version, crypto_suite,
			payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
			wrapped_dek_owner_json, status, created_utc, updated_utc
		) VALUES ('item-1', 'letter', 'Letter', 1, '1.0', 'AES-256-GCM', 'n', 'c', 'a', 's', '{}', 'ACTIVE', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	if _, err := st.DB().Exec(`
		INSERT INTO vault_item_grants (
			id, item_id, item_version, recipient_id, bundle_id, wrapped_dek_recipient_json,
			bundle_manifest_json, owner_signature_b64url, status, created_utc
		) VALUES ('g-1', 'item-1', 1, 'r-1', 'bundle-lazy-1', '{}', '{"bundle_id":"bundle-lazy-1","item_version":1}', 'sig-abc-123', 'ACTIVE', ?)
	`, nowStr); err != nil {
		t.Fatalf("seed grant: %v", err)
	}
	if _, err := st.DB().Exec(`
		UPDATE pulse_state
		SET status = 'OBJECTION_WINDOW', state_epoch = 5, objection_duration_sec = 3600,
		    stage_entered_utc = ?, last_observed_utc = ?, last_alive_utc = ?, last_active_checkin_utc = ?,
		    max_tick_gap_sec = 7200
		WHERE id = 1
	`, nowStr, nowStr, nowStr, nowStr); err != nil {
		t.Fatalf("seed pulse: %v", err)
	}

	// Advance past objection window -> RELEASING
	clk.Advance(65 * time.Minute)
	ps, err := eng.Tick(ctx)
	if err != nil || ps.Status != StatusReleasing {
		t.Fatalf("expected RELEASING, got status=%v err=%v", ps, err)
	}

	// Outbox row must NOT duplicate bundle_manifest_json inside the release tick tx!
	var storedAtt string
	if err := st.DB().QueryRow(`SELECT attachment_json FROM outbox_deliveries WHERE bundle_id = 'bundle-lazy-1'`).Scan(&storedAtt); err != nil {
		t.Fatalf("query outbox attachment_json: %v", err)
	}
	if storedAtt != "" {
		t.Fatalf("expected lazy empty attachment_json in outbox_deliveries, got len=%d", len(storedAtt))
	}

	// Dispatch materializes the signed bundle JSON lazily and delivers it to the recipient
	if _, err := eng.ProcessOutboxOnce(ctx); err != nil {
		t.Fatalf("process outbox: %v", err)
	}
	var deliveredAtt string
	if err := st.DB().QueryRow(`SELECT attachment_json FROM mock_mailbox WHERE to_email = 'bob@example.com' LIMIT 1`).Scan(&deliveredAtt); err != nil {
		t.Fatalf("query mock mailbox attachment: %v", err)
	}
	var decoded struct {
		Manifest struct {
			BundleID string `json:"bundle_id"`
		} `json:"manifest"`
		OwnerSignatureB64URL string `json:"owner_signature_b64url"`
	}
	if err := json.Unmarshal([]byte(deliveredAtt), &decoded); err != nil {
		t.Fatalf("unmarshal delivered attachment: %v (raw=%s)", err, deliveredAtt)
	}
	if decoded.Manifest.BundleID != "bundle-lazy-1" || decoded.OwnerSignatureB64URL != "sig-abc-123" {
		t.Fatalf("unexpected materialized bundle: %+v", decoded)
	}
}
