package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestVaultCategoryMigrationV2ToV3PreservesDataAndFK(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v2.db")

	// 1. Seed a genuine v2 SQLite database with the OLD 4-category CHECK constraint and existing FK rows.
	rawDB, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	v2SQL := `
	CREATE TABLE recipients (
		id TEXT PRIMARY KEY, label TEXT NOT NULL, email TEXT NOT NULL UNIQUE,
		claim_key_id TEXT NOT NULL, wrapped_claim_key_owner_json TEXT NOT NULL DEFAULT '',
		card_printed_utc TEXT NOT NULL DEFAULT '', decryptor_verified_utc TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'ACTIVE', created_utc TEXT NOT NULL, updated_utc TEXT NOT NULL
	);
	CREATE TABLE vault_items (
		id TEXT PRIMARY KEY,
		category TEXT NOT NULL CHECK (category IN ('letter','accounts','instructions','attachment_bundle')),
		title_label TEXT NOT NULL DEFAULT '',
		item_version INTEGER NOT NULL,
		schema_version TEXT NOT NULL,
		crypto_suite TEXT NOT NULL,
		payload_nonce_b64url TEXT NOT NULL,
		payload_ciphertext_b64url TEXT NOT NULL,
		payload_aad_b64url TEXT NOT NULL,
		payload_sha256_b64url TEXT NOT NULL,
		wrapped_dek_owner_json TEXT NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('ACTIVE','DELETED')) DEFAULT 'ACTIVE',
		created_utc TEXT NOT NULL,
		updated_utc TEXT NOT NULL
	);
	CREATE TABLE vault_item_grants (
		id TEXT PRIMARY KEY,
		item_id TEXT NOT NULL REFERENCES vault_items(id) ON DELETE CASCADE,
		item_version INTEGER NOT NULL,
		recipient_id TEXT NOT NULL REFERENCES recipients(id),
		delivery_mode TEXT NOT NULL DEFAULT 'claim_key_v1',
		bundle_id TEXT NOT NULL UNIQUE,
		wrapped_dek_recipient_json TEXT NOT NULL,
		bundle_manifest_json TEXT NOT NULL,
		owner_signature_b64url TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'ACTIVE',
		created_utc TEXT NOT NULL
	);
	INSERT INTO recipients (id, label, email, claim_key_id, created_utc, updated_utc)
		VALUES ('r1', 'Alice', 'alice@example.com', '0123456789abcdef', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	INSERT INTO vault_items (id, category, title_label, item_version, schema_version, crypto_suite,
		payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
		wrapped_dek_owner_json, status, created_utc, updated_utc)
		VALUES ('item-1', 'letter', 'Old Letter', 1, 'afterglow.bundle.v1', 'ag-v1',
		'n', 'c', 'a', 's', '{}', 'ACTIVE', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	INSERT INTO vault_item_grants (id, item_id, item_version, recipient_id, bundle_id,
		wrapped_dek_recipient_json, bundle_manifest_json, owner_signature_b64url, status, created_utc)
		VALUES ('g1', 'item-1', 1, 'r1', 'b1', '{}', '{}', 'sig', 'ACTIVE', '2026-01-01T00:00:00Z');
	`
	if _, err := rawDB.Exec(v2SQL); err != nil {
		t.Fatalf("seed v2 db failed: %v", err)
	}
	_ = rawDB.Close()

	// 2. Open with Store.Open -> triggers migration v3 + adds new tables and columns.
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(v2 db) failed: %v", err)
	}
	defer st.Close()

	// Verify old row and grant survived intact
	var title, rcptKind string
	if err := st.DB().QueryRow(`SELECT title_label FROM vault_items WHERE id = 'item-1'`).Scan(&title); err != nil || title != "Old Letter" {
		t.Fatalf("old vault_items row lost: title=%q err=%v", title, err)
	}
	if err := st.DB().QueryRow(`SELECT recipient_kind FROM recipients WHERE id = 'r1'`).Scan(&rcptKind); err != nil || rcptKind != "HUMAN" {
		t.Fatalf("expected migrated recipient_kind=HUMAN, got %q err=%v", rcptKind, err)
	}
	var grantCnt int
	if err := st.DB().QueryRow(`SELECT COUNT(1) FROM vault_item_grants WHERE item_id = 'item-1'`).Scan(&grantCnt); err != nil || grantCnt != 1 {
		t.Fatalf("expected grant preserved, got %d err=%v", grantCnt, err)
	}

	// 3. Verify all 4 new legacy categories insert cleanly!
	for _, cat := range []string{"asset_finance", "membership_accounts", "memories_media", "cleanup_directive"} {
		_, err := st.DB().Exec(`
			INSERT INTO vault_items (id, category, title_label, item_version, schema_version, crypto_suite,
				payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
				wrapped_dek_owner_json, status, created_utc, updated_utc)
			VALUES (?, ?, ?, 1, 'afterglow.bundle.v1', 'ag-v1', 'n', 'c', 'a', 's', '{}', 'ACTIVE', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')
		`, "item-"+cat, cat, "Title "+cat)
		if err != nil {
			t.Fatalf("insert new category %q failed: %v", cat, err)
		}
	}

	// Verify invalid category is still rejected by CHECK constraint
	if _, err := st.DB().Exec(`
		INSERT INTO vault_items (id, category, title_label, item_version, schema_version, crypto_suite,
			payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
			wrapped_dek_owner_json, status, created_utc, updated_utc)
		VALUES ('bad', 'invalid_cat', 'Bad', 1, 'afterglow.bundle.v1', 'ag-v1', 'n', 'c', 'a', 's', '{}', 'ACTIVE', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid category")
	}

	if err := st.IntegrityCheck(context.Background()); err != nil {
		t.Fatalf("sqlite integrity check failed after migration: %v", err)
	}

	// 4. Re-opening must be idempotent
	_ = st.Close()
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-open migrated db failed: %v", err)
	}
	_ = st2.Close()
}

func TestVerifyAuditChainIncrementalAndTamperDetection(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "audit-inc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	now := time.Now().UTC()
	appendOne := func(evType string) {
		t.Helper()
		if err := st.WithTx(ctx, func(tx *sql.Tx) error {
			_, err := AppendAuditTx(ctx, tx, 1, evType, "OWNER", "owner-1", map[string]any{"k": evType}, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	appendOne("EV_1")
	appendOne("EV_2")
	seq1, hash1, err := st.VerifyAuditChainIncremental(ctx)
	if err != nil || seq1 != 2 || hash1 == "" {
		t.Fatalf("incremental verify 1 failed: seq=%d hash=%q err=%v", seq1, hash1, err)
	}

	appendOne("EV_3")
	seq2, hash2, err := st.VerifyAuditChainIncremental(ctx)
	if err != nil || seq2 != 3 || hash2 == hash1 {
		t.Fatalf("incremental verify 2 failed: seq=%d hash=%q err=%v", seq2, hash2, err)
	}

	headSeq, headHash, err := st.LatestAuditHead(ctx)
	if err != nil || headSeq != 3 || headHash != hash2 {
		t.Fatalf("LatestAuditHead mismatch: got (%d,%q) want (3,%q) err=%v", headSeq, headHash, hash2, err)
	}

	// Simulate offline attacker tampering SQLite file directly -> incremental check must fail!
	if _, err := st.DB().Exec(`DROP TRIGGER IF EXISTS trg_audit_no_update`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE audit_events SET payload_canonical_json = '{"k":"TAMPERED"}' WHERE seq = 3`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.VerifyAuditChainIncremental(ctx); err == nil {
		t.Fatal("expected VerifyAuditChainIncremental to detect tampering at checkpoint row")
	}
}

func TestMigrationV9ToV10BackfillsLeaseSafelyAndEnforcesInsertUpdateTriggers(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-v9.db")

	// Seed a realistic pre-v10 SQLite database (no deployment_mode/runtime_profile on pulse_state,
	// no lease_started_utc on agent_directives) containing a directive created 12h ago while Mac slept
	// and claimed 2m ago (lease_until = now + 8m).
	rawDB, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	created12hAgo := now.Add(-12 * time.Hour).Format(TimeFormatUTC)
	updated2mAgo := now.Add(-2 * time.Minute).Format(TimeFormatUTC)
	leaseUntil8m := now.Add(8 * time.Minute).Format(TimeFormatUTC)

	seedSQL := `
	CREATE TABLE pulse_state (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		status TEXT NOT NULL DEFAULT 'ACTIVE',
		state_epoch INTEGER NOT NULL DEFAULT 1,
		verification_round INTEGER NOT NULL DEFAULT 0,
		heartbeat_interval_sec INTEGER NOT NULL DEFAULT 2592000,
		warning_duration_sec INTEGER NOT NULL DEFAULT 604800,
		grace_duration_sec INTEGER NOT NULL DEFAULT 604800,
		verification_timeout_sec INTEGER NOT NULL DEFAULT 2592000,
		objection_duration_sec INTEGER NOT NULL DEFAULT 172800,
		max_passive_streak_sec INTEGER NOT NULL DEFAULT 7776000,
		max_tick_gap_sec INTEGER NOT NULL DEFAULT 3600,
		max_clock_jump_sec INTEGER NOT NULL DEFAULT 86400,
		provider_outage_pause_sec INTEGER NOT NULL DEFAULT 172800,
		required_witness_quorum INTEGER NOT NULL DEFAULT 1,
		allow_no_witness_release INTEGER NOT NULL DEFAULT 0,
		last_alive_utc TEXT NOT NULL DEFAULT '',
		last_active_checkin_utc TEXT NOT NULL DEFAULT '',
		stage_entered_utc TEXT NOT NULL DEFAULT '',
		stage_notified_utc TEXT NOT NULL DEFAULT '',
		last_observed_utc TEXT NOT NULL DEFAULT '',
		emergency_bundle_revision INTEGER NOT NULL DEFAULT 0,
		anomaly_reason TEXT NOT NULL DEFAULT '',
		notification_seq INTEGER NOT NULL DEFAULT 0,
		last_alive_source TEXT NOT NULL DEFAULT '',
		snooze_until_utc TEXT NOT NULL DEFAULT '',
		snooze_reason TEXT NOT NULL DEFAULT ''
	);
	INSERT INTO pulse_state (id, status) VALUES (1, 'ACTIVE');
	CREATE TABLE agent_endpoints (
		id TEXT PRIMARY KEY,
		label TEXT NOT NULL,
		role TEXT NOT NULL CHECK (role IN ('COMPANION','EXECUTOR')),
		token_hash TEXT NOT NULL UNIQUE,
		bound_recipient_id TEXT NOT NULL DEFAULT '',
		webhook_url TEXT NOT NULL DEFAULT '',
		webhook_secret TEXT NOT NULL DEFAULT '',
		allowed_actions_json TEXT NOT NULL DEFAULT '[]',
		status TEXT NOT NULL CHECK (status IN ('ACTIVE','REVOKED')) DEFAULT 'ACTIVE',
		expires_utc TEXT NOT NULL,
		last_seen_utc TEXT NOT NULL DEFAULT '',
		last_ip_masked TEXT NOT NULL DEFAULT '',
		last_metadata_json TEXT NOT NULL DEFAULT '{}',
		revoked_utc TEXT NOT NULL DEFAULT '',
		created_utc TEXT NOT NULL,
		updated_utc TEXT NOT NULL
	);
	CREATE TABLE agent_directives (
		id TEXT PRIMARY KEY,
		idempotency_key TEXT NOT NULL UNIQUE,
		state_epoch INTEGER NOT NULL,
		release_id TEXT NOT NULL,
		agent_id TEXT NOT NULL REFERENCES agent_endpoints(id),
		kind TEXT NOT NULL CHECK (kind IN ('SIGNED_BUNDLES','RELEASE_SIGNAL','DRY_RUN_TEST')),
		bundles_json TEXT NOT NULL DEFAULT '[]',
		bundle_count INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL CHECK (status IN ('PENDING','CLAIMED','RUNNING','SUCCEEDED','FAILED','CANCELLED')) DEFAULT 'PENDING',
		claim_token TEXT NOT NULL DEFAULT '',
		lease_until_utc TEXT NOT NULL DEFAULT '',
		attempt_count INTEGER NOT NULL DEFAULT 0,
		result_summary_json TEXT NOT NULL DEFAULT '{}',
		last_error TEXT NOT NULL DEFAULT '',
		created_utc TEXT NOT NULL,
		updated_utc TEXT NOT NULL,
		completed_utc TEXT NOT NULL DEFAULT ''
	);
	`
	if _, err := rawDB.Exec(seedSQL); err != nil {
		t.Fatalf("seed v9 schema failed: %v", err)
	}
	if _, err := rawDB.Exec(`
		INSERT INTO agent_endpoints (id, label, role, token_hash, status, expires_utc, created_utc, updated_utc)
		VALUES ('ag-1', 'Mac', 'EXECUTOR', 'hash-1', 'ACTIVE', '2028-01-01T00:00:00Z', ?, ?)
	`, created12hAgo, created12hAgo); err != nil {
		t.Fatalf("seed v9 agent failed: %v", err)
	}
	if _, err := rawDB.Exec(`
		INSERT INTO agent_directives (id, idempotency_key, state_epoch, release_id, agent_id, kind, status, claim_token, lease_until_utc, attempt_count, created_utc, updated_utc)
		VALUES ('dir-1', 'idem-dir-1', 1, 'rel-1', 'ag-1', 'SIGNED_BUNDLES', 'RUNNING', 'clm-1', ?, 1, ?, ?)
	`, leaseUntil8m, created12hAgo, updated2mAgo); err != nil {
		t.Fatalf("seed v9 directive dir-1 failed: %v", err)
	}
	if _, err := rawDB.Exec(`
		INSERT INTO agent_directives (id, idempotency_key, state_epoch, release_id, agent_id, kind, status, claim_token, lease_until_utc, attempt_count, created_utc, updated_utc)
		VALUES ('dir-2', 'idem-dir-2', 1, 'rel-1', 'ag-1', 'SIGNED_BUNDLES', 'CLAIMED', 'clm-2', '', 1, ?, ?)
	`, created12hAgo, updated2mAgo); err != nil {
		t.Fatalf("seed v9 directive dir-2 failed: %v", err)
	}
	_ = rawDB.Close()

	// Upgrade via Store.Open -> runs v10 migration.
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(v9 db) failed: %v", err)
	}
	defer st.Close()

	// 1a. Verify dir-1 lease_started_utc equals exact lease_until_utc - 10m (= updated2mAgo), not 12h-old created_utc.
	var leaseStarted1 string
	if err := st.DB().QueryRow(`SELECT lease_started_utc FROM agent_directives WHERE id = 'dir-1'`).Scan(&leaseStarted1); err != nil {
		t.Fatalf("read dir-1 lease_started_utc failed: %v", err)
	}
	wantStarted1 := now.Add(-2 * time.Minute).Format(TimeFormatUTC)
	if leaseStarted1 != wantStarted1 {
		t.Fatalf("dir-1 lease_started_utc mismatch: got %s want %s (created=%s)", leaseStarted1, wantStarted1, created12hAgo)
	}

	// 1b. Verify dir-2 (missing lease_until_utc) falls back cleanly to updated_utc, not 12h-old created_utc.
	var leaseStarted2 string
	if err := st.DB().QueryRow(`SELECT lease_started_utc FROM agent_directives WHERE id = 'dir-2'`).Scan(&leaseStarted2); err != nil {
		t.Fatalf("read dir-2 lease_started_utc failed: %v", err)
	}
	if leaseStarted2 != updated2mAgo {
		t.Fatalf("dir-2 lease_started_utc fallback mismatch: got %s want %s", leaseStarted2, updated2mAgo)
	}

	// 2. Verify BEFORE UPDATE trigger blocks mismatched deployment_mode/runtime_profile on upgraded DB
	if _, err := st.DB().Exec(`UPDATE pulse_state SET deployment_mode = 'MAC_STANDALONE', runtime_profile = 'SERVER_24X7' WHERE id = 1`); err == nil {
		t.Fatal("expected BEFORE UPDATE trigger to reject mismatched deployment_mode/runtime_profile")
	}

	// 3. Verify BEFORE INSERT trigger blocks INSERT OR REPLACE with mismatched combination
	if _, err := st.DB().Exec(`DELETE FROM pulse_state WHERE id = 1`); err != nil {
		t.Fatalf("delete pulse_state failed: %v", err)
	}
	if _, err := st.DB().Exec(`INSERT INTO pulse_state (id, status, deployment_mode, runtime_profile) VALUES (1, 'ACTIVE', 'DUAL_CORE', 'DESKTOP_SLEEP_TOLERANT')`); err == nil {
		t.Fatal("expected BEFORE INSERT trigger to reject mismatched deployment_mode/runtime_profile")
	}
	if _, err := st.DB().Exec(`INSERT INTO pulse_state (id, status, deployment_mode, runtime_profile) VALUES (1, 'ACTIVE', 'MAC_STANDALONE', 'DESKTOP_SLEEP_TOLERANT')`); err != nil {
		t.Fatalf("expected valid MAC_STANDALONE/DESKTOP_SLEEP_TOLERANT insert to succeed: %v", err)
	}
}

func TestLegacyPassiveTokensWithoutAgentIDMigratesCleanly(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy-passive.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE passive_tokens (
			id TEXT PRIMARY KEY,
			label TEXT NOT NULL,
			source_kind TEXT NOT NULL DEFAULT 'CUSTOM',
			token_hash TEXT NOT NULL UNIQUE,
			expires_utc TEXT NOT NULL,
			last_used_utc TEXT NOT NULL DEFAULT '',
			last_ip_masked TEXT NOT NULL DEFAULT '',
			revoked_utc TEXT NOT NULL DEFAULT '',
			created_utc TEXT NOT NULL
		);
		INSERT INTO passive_tokens (id, label, source_kind, token_hash, expires_utc, created_utc)
		VALUES ('pt-legacy', 'Old iPhone', 'IOS_SHORTCUT', 'hash-legacy', '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	`)
	_ = rawDB.Close()
	if err != nil {
		t.Fatalf("seed legacy passive_tokens: %v", err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open on legacy passive_tokens DB failed: %v", err)
	}
	defer st.Close()

	var agentID string
	if err := st.DB().QueryRow(`SELECT agent_id FROM passive_tokens WHERE id = 'pt-legacy'`).Scan(&agentID); err != nil {
		t.Fatalf("expected migrated agent_id column: %v", err)
	}
	if agentID != "" {
		t.Fatalf("expected default empty agent_id, got %q", agentID)
	}
	var idxName string
	if err := st.DB().QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='idx_passive_tokens_agent'`).Scan(&idxName); err != nil {
		t.Fatalf("expected idx_passive_tokens_agent index to exist after migration: %v", err)
	}
}
