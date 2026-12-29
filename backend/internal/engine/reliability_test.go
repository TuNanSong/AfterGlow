package engine

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/afterglow-project/afterglow/internal/store"
)

func TestQuickCheckinIdempotentRetryAndNextDeadline(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clk := &fakeClock{now: baseTime}
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)

	// Initialize owner profile and pulse state
	nowStr := baseTime.Format(store.TimeFormatUTC)
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-1', 'Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		UPDATE pulse_state SET status = 'WARNING', state_epoch = 2, last_alive_utc = ?, last_active_checkin_utc = ?, heartbeat_interval_sec = 86400
		WHERE id = 1
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed pulse: %v", err)
	}

	rawToken := "test-quick-token-0123456789"
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO quick_checkin_tokens (id, state_epoch, token_hash, expires_utc, created_utc)
		VALUES ('qt-1', 2, ?, ?, ?)
	`, HashToken("quick", rawToken), baseTime.Add(24*time.Hour).Format(store.TimeFormatUTC), nowStr); err != nil {
		t.Fatalf("insert quick token: %v", err)
	}

	// First submission succeeds
	ps1, already1, err := eng.ConsumeQuickCheckinTokenIdempotent(ctx, rawToken, "idem-mobile-retry-1")
	if err != nil {
		t.Fatalf("first quick checkin failed: %v", err)
	}
	if already1 || ps1.Status != StatusActive {
		t.Fatalf("expected fresh ACTIVE checkin, got already=%v status=%s", already1, ps1.Status)
	}
	deadline := NextDeadlineUTC(ps1)
	if deadline == "" {
		t.Fatalf("expected non-empty NextDeadlineUTC")
	}

	// Weak-network retry with SAME idempotency key within 10m returns alreadyApplied=true
	clk.now = clk.now.Add(2 * time.Minute)
	ps2, already2, err := eng.ConsumeQuickCheckinTokenIdempotent(ctx, rawToken, "idem-mobile-retry-1")
	if err != nil {
		t.Fatalf("idempotent retry should succeed: %v", err)
	}
	if !already2 || ps2.Status != StatusActive {
		t.Fatalf("expected alreadyApplied=true & ACTIVE, got already=%v status=%s", already2, ps2.Status)
	}

	// Different idempotency key must be rejected
	if _, _, err := eng.ConsumeQuickCheckinTokenIdempotent(ctx, rawToken, "idem-other-key"); err != ErrInvalidToken {
		t.Fatalf("expected ErrInvalidToken for different idempotency key, got %v", err)
	}

	// After 10m window expires, even same idempotency key must be rejected
	clk.now = baseTime.Add(15 * time.Minute)
	if _, _, err := eng.ConsumeQuickCheckinTokenIdempotent(ctx, rawToken, "idem-mobile-retry-1"); err != ErrInvalidToken {
		t.Fatalf("expected ErrInvalidToken after idempotency window, got %v", err)
	}
}

func TestHealthCheckIncludesNotificationAndPublicDeadLettersAndPeriodicAlert(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "afterglow.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	baseTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	clk := &fakeClock{now: baseTime}
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)
	eng.SetHealthProbeConfig(HealthProbeConfig{DBPath: dbPath, DebugMode: true})

	nowStr := baseTime.Format(store.TimeFormatUTC)
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-1', 'Owner', 'owner@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		UPDATE pulse_state SET status = 'ACTIVE', state_epoch = 1, last_alive_utc = ?, last_active_checkin_utc = ? WHERE id = 1
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed pulse: %v", err)
	}

	// Seed a dead-letter notification delivery
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO notification_channels (id, label, kind, stage_filter, endpoint_url, enabled, created_utc, updated_utc)
		VALUES ('ch-1', 'Bark', 'BARK', 'ALL', 'https://api.day.app/testkey1234', 1, ?, ?)
	`, nowStr, nowStr); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO notification_deliveries (id, idempotency_key, state_epoch, stage, channel_id, kind, title, body_text, status, next_retry_utc, created_utc, updated_utc)
		VALUES ('nd-1', 'k1', 1, 'WARNING', 'ch-1', 'BARK', 't', 'b', 'DEAD_LETTER', ?, ?, ?)
	`, nowStr, nowStr, nowStr); err != nil {
		t.Fatalf("seed dead notification: %v", err)
	}

	// Periodic check should run immediately because no previous health check exists
	rep, ran, err := eng.RunPeriodicHealthCheckIfDue(ctx, 7*24*time.Hour)
	if err != nil {
		t.Fatalf("periodic health check failed: %v", err)
	}
	if !ran || rep == nil {
		t.Fatalf("expected periodic check to run")
	}
	if rep.OverallStatus != "CRITICAL" {
		t.Fatalf("expected CRITICAL overall status due to dead-letter notification, got %s", rep.OverallStatus)
	}
	foundNotif := false
	for _, it := range rep.Items {
		if it.Key == "notification_channels_health" && it.Status == "FAIL" {
			foundNotif = true
		}
	}
	if !foundNotif {
		t.Fatalf("expected notification_channels_health FAIL item in report")
	}

	// An alert email should have been enqueued into outbox_deliveries
	var alertCount int64
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM outbox_deliveries WHERE kind = 'HEALTH_ALERT'`).Scan(&alertCount); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if alertCount != 1 {
		t.Fatalf("expected 1 HEALTH_ALERT outbox item, got %d", alertCount)
	}

	// Calling again before interval elapses should be a no-op
	if _, ran2, err := eng.RunPeriodicHealthCheckIfDue(ctx, 7*24*time.Hour); err != nil || ran2 {
		t.Fatalf("expected second periodic check within interval to skip, got ran=%v err=%v", ran2, err)
	}

	// Online backup & verify round-trip
	snapPath := filepath.Join(tmpDir, "snapshot.db")
	if err := st.BackupTo(ctx, snapPath); err != nil {
		t.Fatalf("BackupTo failed: %v", err)
	}
	snapStore, err := store.Open(snapPath)
	if err != nil {
		t.Fatalf("open snapshot store: %v", err)
	}
	defer func() { _ = snapStore.Close() }()
	if _, _, err := snapStore.VerifyAuditChain(ctx); err != nil {
		t.Fatalf("snapshot audit chain verify failed: %v", err)
	}
}

func TestInfraRenewalHealthCheckWarningsAndCritical(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	clk := &fakeClock{now: time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)}
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)
	eng.SetHealthProbeConfig(HealthProbeConfig{DebugMode: false})

	findItem := func(rep *HealthReport, key string) *HealthCheckItem {
		for i := range rep.Items {
			if rep.Items[i].Key == key {
				return &rep.Items[i]
			}
		}
		return nil
	}

	// 1. Unconfigured renewal dates in production -> advisory OK (no spurious alerts on upgraded servers)
	rep0, err := eng.RunHealthCheck(ctx)
	if err != nil {
		t.Fatalf("RunHealthCheck unconfigured: %v", err)
	}
	it0 := findItem(rep0, "infra_renewal")
	if it0 == nil || it0.Status != "OK" {
		t.Fatalf("expected infra_renewal advisory OK when unset, got %+v", it0)
	}

	// 2. Invalid date format -> sentinel ErrInvalidRenewalDate
	if _, err := eng.SaveInfraRenewalMeta(ctx, InfraRenewalMeta{DomainExpiresDate: "2027/01/15"}, "owner-1"); !errors.Is(err, ErrInvalidRenewalDate) {
		t.Fatalf("expected ErrInvalidRenewalDate for malformed date, got %v", err)
	}

	// 3. Domain expires in 20 days without auto-renew -> WARN; auto-renew at 5 days -> WARN (not FAIL)
	if _, err := eng.SaveInfraRenewalMeta(ctx, InfraRenewalMeta{
		DomainName:        "afterglow.example.com",
		DomainExpiresDate: "2027-01-15",
		DomainAutoRenew:   false,
		ServerProvider:    "Tencent Cloud",
		ServerExpiresDate: "2026-12-31",
		ServerAutoRenew:   true,
	}, "owner-1"); err != nil {
		t.Fatalf("SaveInfraRenewalMeta: %v", err)
	}
	rep1, err := eng.RunHealthCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	it1 := findItem(rep1, "infra_renewal")
	if it1 == nil || it1.Status != "WARN" {
		t.Fatalf("expected infra_renewal WARN (auto-renew 5d must not FAIL), got %+v", it1)
	}

	// 4. Server expires in 5 days WITHOUT auto-renew -> FAIL
	if _, err := eng.SaveInfraRenewalMeta(ctx, InfraRenewalMeta{
		DomainName:        "afterglow.example.com",
		DomainExpiresDate: "2027-12-26",
		DomainAutoRenew:   true,
		ServerProvider:    "Tencent Cloud",
		ServerExpiresDate: "2026-12-31",
		ServerAutoRenew:   false,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	rep2, err := eng.RunHealthCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	it2 := findItem(rep2, "infra_renewal")
	if it2 == nil || it2.Status != "FAIL" {
		t.Fatalf("expected infra_renewal FAIL at 5d without auto-renew, got %+v", it2)
	}

	// 5. Same-day expiry without auto-renew -> FAIL mentioning 今日到期
	todayStr := clk.Now().In(time.Local).Format("2006-01-02")
	if _, err := eng.SaveInfraRenewalMeta(ctx, InfraRenewalMeta{
		DomainExpiresDate: todayStr,
		DomainAutoRenew:   false,
	}, "owner-1"); err != nil {
		t.Fatal(err)
	}
	rep3, err := eng.RunHealthCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	it3 := findItem(rep3, "infra_renewal")
	if it3 == nil || it3.Status != "FAIL" || !strings.Contains(it3.Details, "今日到期") || !strings.Contains(it3.Details, "未登记") {
		t.Fatalf("expected same-day FAIL with 今日到期 and 未登记, got %+v", it3)
	}
}

func TestPassiveCheckinDailyDedupPreventsAuditBloat(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	clk := &fakeClock{now: base.UTC()}
	eng := New(st, clk, &MockSMTPProvider{Store: st, Clock: clk}, nil)
	nowStr := clk.Now().UTC().Format(store.TimeFormatUTC)
	_, _ = st.DB().Exec(`
		INSERT INTO owner_profile (
			id, instance_id, display_name, email, login_password_hash,
			vault_kdf_salt_b64url, vault_kdf_params_json, wrapped_vault_kek_master_json,
			wrapped_vault_kek_recovery_json, recovery_auth_key_hash, owner_sign_pub_b64url,
			wrapped_sign_priv_owner_json, kill_switch_hash, created_utc, updated_utc
		) VALUES (1, 'inst-dedup', 'Owner', 'o@example.com', 'h', 's', '{}', '{}', '{}', 'r', 'p', '{}', 'k', ?, ?)
	`, nowStr, nowStr)
	_, _ = st.DB().Exec(`
		UPDATE pulse_state SET status = 'ACTIVE', state_epoch = 1, last_alive_utc = ?,
		       last_active_checkin_utc = ?, stage_entered_utc = ?, last_observed_utc = ? WHERE id = 1
	`, nowStr, nowStr, nowStr, nowStr)

	rawTok := "agpt_test_ios_dedup_token_123456"
	expStr := clk.Now().UTC().Add(30 * 24 * time.Hour).Format(store.TimeFormatUTC)
	_, err = st.DB().Exec(`
		INSERT INTO passive_tokens (id, label, token_hash, source_kind, expires_utc, created_utc)
		VALUES ('pt-ios-1', 'iPhone 微信触发', ?, 'IOS_SHORTCUT', ?, ?)
	`, HashToken("passive", rawTok), expStr, nowStr)
	if err != nil {
		t.Fatal(err)
	}

	// First check-in writes 1 PASSIVE_CHECKIN audit event
	if _, err := eng.PassiveCheckin(ctx, rawTok, "127.0.0.x"); err != nil {
		t.Fatalf("first PassiveCheckin failed: %v", err)
	}
	// Second check-in 2 hours later on same day must deduplicate silently
	clk.now = clk.now.Add(2 * time.Hour)
	if _, err := eng.PassiveCheckin(ctx, rawTok, "127.0.0.x"); err != nil {
		t.Fatalf("second PassiveCheckin failed: %v", err)
	}
	var auditCount int64
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_events WHERE event_type = 'PASSIVE_CHECKIN'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("expected 1 PASSIVE_CHECKIN audit event on same day, got %d", auditCount)
	}

	// Next day (>12h & new local calendar date) must record a new check-in
	clk.now = clk.now.Add(24 * time.Hour)
	if _, err := eng.PassiveCheckin(ctx, rawTok, "127.0.0.x"); err != nil {
		t.Fatalf("next-day PassiveCheckin failed: %v", err)
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_events WHERE event_type = 'PASSIVE_CHECKIN'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 {
		t.Fatalf("expected 2 PASSIVE_CHECKIN audit events across 2 days, got %d", auditCount)
	}
}
