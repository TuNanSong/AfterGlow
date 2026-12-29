package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	agcrypto "github.com/afterglow-project/afterglow/internal/crypto"
	_ "modernc.org/sqlite"
)

const (
	GenesisAuditHash = "GENESIS_AFTERGLOW_AUDIT_V1"
	TimeFormatUTC    = "2006-01-02T15:04:05Z"
)

var (
	ErrAuditChainBroken = errors.New("store: audit hash chain verification failed")
	ErrNotFound         = errors.New("store: record not found")
)

type Store struct {
	db     *sql.DB
	dbPath string
}

func buildSQLiteDSN(dbPath string) string {
	params := url.Values{}
	params.Add("_pragma", "foreign_keys(1)")
	params.Add("_pragma", "busy_timeout(5000)")
	params.Add("_pragma", "journal_mode(WAL)")
	params.Add("_pragma", "synchronous(FULL)")
	if dbPath == ":memory:" {
		return "file::memory:?cache=shared&" + params.Encode()
	}
	if strings.HasPrefix(dbPath, "file:") {
		if strings.Contains(dbPath, "?") {
			return dbPath + "&" + params.Encode()
		}
		return dbPath + "?" + params.Encode()
	}
	return "file:" + dbPath + "?" + params.Encode()
}

func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return nil, fmt.Errorf("store: create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	// Single connection ensures serialized WAL writes and guarantees strictly sequential audit_events seqs.
	// IMPORTANT: Never call Store.DB() inside a WithTx callback (would deadlock on the single connection).
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: apply schema: %w", err)
	}

	s := &Store{db: db, dbPath: dbPath}
	if err := s.runMigrations(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.ensureSingletonRows(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file:") {
		for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
			_ = os.Chmod(p, 0o600)
		}
	}
	return s, nil
}

// OpenReadOnly opens an existing SQLite database strictly in read-only query_only mode
// without running schema creation, migrations, or WAL writes.
func OpenReadOnly(dbPath string) (*Store, error) {
	if dbPath == "" || dbPath == ":memory:" {
		return nil, errors.New("store: read-only open requires a concrete file path")
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil, fmt.Errorf("store: stat db: %w", err)
	}
	params := url.Values{}
	params.Add("mode", "ro")
	params.Add("_pragma", "query_only(1)")
	params.Add("_pragma", "busy_timeout(5000)")
	dsn := "file:" + dbPath + "?" + params.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open read-only sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return &Store{db: db, dbPath: dbPath}, nil
}

// OpenExistingNoMigrate opens an already-existing SQLite file without creating tables,
// running migrations, or seeding rows (suitable for VACUUM INTO online snapshots).
func OpenExistingNoMigrate(dbPath string) (*Store, error) {
	if dbPath == "" || dbPath == ":memory:" {
		return nil, errors.New("store: open existing requires a concrete file path")
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil, fmt.Errorf("store: stat db: %w", err)
	}
	params := url.Values{}
	params.Add("mode", "rw")
	params.Add("_pragma", "busy_timeout(5000)")
	dsn := "file:" + dbPath + "?" + params.Encode()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open existing sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return &Store{db: db, dbPath: dbPath}, nil
}

// runMigrations ensures smooth upgrades from earlier schema versions by adding missing columns idempotently.
func (s *Store) runMigrations() error {
	if _, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_utc TEXT NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}

	type colMigration struct {
		table, col, def string
	}
	cols := []colMigration{
		{"owner_profile", "executor_id", "TEXT NOT NULL DEFAULT ''"},
		{"owner_profile", "executor_email", "TEXT NOT NULL DEFAULT ''"},
		{"owner_profile", "executor_auth_hash", "TEXT NOT NULL DEFAULT ''"},
		{"pulse_state", "verification_round", "INTEGER NOT NULL DEFAULT 0"},
		{"pulse_state", "verification_timeout_sec", "INTEGER NOT NULL DEFAULT 2592000"},
		{"verification_tokens", "verification_round", "INTEGER NOT NULL DEFAULT 0"},
		{"verification_tokens", "raw_token_ephemeral", "TEXT NOT NULL DEFAULT ''"},
		{"verification_votes", "verification_round", "INTEGER NOT NULL DEFAULT 0"},
		{"verification_votes", "action_scope", "TEXT NOT NULL DEFAULT 'VERIFY_STAGE'"},
		{"quick_checkin_tokens", "raw_token_ephemeral", "TEXT NOT NULL DEFAULT ''"},
		{"quick_checkin_tokens", "consumed_idempotency_key", "TEXT NOT NULL DEFAULT ''"},
		{"outbox_deliveries", "token_ref_table", "TEXT NOT NULL DEFAULT ''"},
		{"outbox_deliveries", "token_ref_id", "TEXT NOT NULL DEFAULT ''"},
		{"outbox_deliveries", "worker_id", "TEXT NOT NULL DEFAULT ''"},
		{"outbox_deliveries", "lease_until_utc", "TEXT NOT NULL DEFAULT ''"},
		{"recipients", "recipient_kind", "TEXT NOT NULL DEFAULT 'HUMAN'"},
		{"vault_items", "ownership_mode", "TEXT NOT NULL DEFAULT 'RECIPIENTS'"},
		{"passive_tokens", "source_kind", "TEXT NOT NULL DEFAULT 'CUSTOM'"},
		{"passive_tokens", "agent_id", "TEXT NOT NULL DEFAULT ''"},
		{"pulse_state", "snooze_until_utc", "TEXT NOT NULL DEFAULT ''"},
		{"pulse_state", "snooze_reason", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "remember_device", "INTEGER NOT NULL DEFAULT 0"},
		{"sessions", "absolute_expires_utc", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "last_seen_utc", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "last_reauth_utc", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "device_label", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "ip_masked", "TEXT NOT NULL DEFAULT ''"},
		{"owner_profile", "auth_priority", "TEXT NOT NULL DEFAULT 'PASSKEY_FIRST'"},
		{"owner_profile", "recovery_require_kill_switch", "INTEGER NOT NULL DEFAULT 1"},
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("store: begin column migrations: %w", err)
	}
	for _, m := range cols {
		exists, err := columnExistsTx(tx, m.table, m.col)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if !exists {
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", m.table, m.col, m.def)); err != nil {
				if !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
					_ = tx.Rollback()
					return fmt.Errorf("store: migrate %s.%s: %w", m.table, m.col, err)
				}
			}
		}
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_passive_tokens_agent ON passive_tokens(agent_id, revoked_utc)`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("store: create idx_passive_tokens_agent: %w", err)
	}
	nowStr := time.Now().UTC().Format(TimeFormatUTC)
	if _, err := tx.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (2, ?)`, nowStr); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit column migrations: %w", err)
	}

	// Migration v3: expand vault_items.category CHECK constraint on existing v1/v2 databases safely.
	if err := s.migrateVaultCategoriesV3(nowStr); err != nil {
		return err
	}
	// Migration v4: record Solo Mode, China notification channels, and isolated Public Legacy tables.
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (4, ?)`, nowStr); err != nil {
		return err
	}
	// Migration v5: allow DRY_RUN_TEST in agent_directives.kind on existing databases.
	if err := s.migrateAgentDirectivesDryRunV5(nowStr); err != nil {
		return err
	}
	// Migration v6: record travel snooze columns and incremental audit_chain_checkpoints table.
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (6, ?)`, nowStr); err != nil {
		return err
	}
	// Migration v7: record idempotency columns & action_idempotency table for resilient mobile check-in/kill-switch retries.
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (7, ?)`, nowStr); err != nil {
		return err
	}
	// Migration v8: record sliding remember-device session columns (7d sliding / 30d absolute / device label / reauth).
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (8, ?)`, nowStr); err != nil {
		return err
	}
	// Migration v9: auth priority preference, B1 dual-factor recovery flag, and 'reauth' WebAuthn challenge purpose.
	if err := s.migrateWebAuthnReauthV9(nowStr); err != nil {
		return err
	}
	// Migration v10: add dual-core deployment_mode/runtime_profile + SQL coupling guard + agent_directives.lease_started_utc
	// (placed strictly AFTER all table-rebuilding migrations such as v5 so columns can never be dropped on upgrade).
	if err := s.migrateDualCoreAndDirectiveLeaseV10(nowStr); err != nil {
		return err
	}
	return nil
}

func (s *Store) migrateWebAuthnReauthV9(nowStr string) error {
	var migrated int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = 9`).Scan(&migrated)
	if migrated > 0 {
		return nil
	}
	var tableSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'webauthn_challenges'`).Scan(&tableSQL); err != nil {
		return fmt.Errorf("store: inspect webauthn_challenges schema: %w", err)
	}
	if !strings.Contains(tableSQL, "'reauth'") {
		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("store: begin v9 migration: %w", err)
		}
		stmts := []string{
			`DROP TABLE webauthn_challenges;`,
			`CREATE TABLE webauthn_challenges (
				challenge_hash TEXT PRIMARY KEY,
				purpose TEXT NOT NULL CHECK (purpose IN ('register','auth','checkin','reauth')),
				prf_salt_b64url TEXT NOT NULL DEFAULT '',
				expires_utc TEXT NOT NULL,
				consumed_utc TEXT NOT NULL DEFAULT '',
				created_utc TEXT NOT NULL
			);`,
			`CREATE INDEX IF NOT EXISTS idx_webauthn_challenges_exp ON webauthn_challenges(expires_utc);`,
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: v9 migration exec failed: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit v9 migration: %w", err)
		}
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (9, ?)`, nowStr)
	return err
}

func (s *Store) migrateDualCoreAndDirectiveLeaseV10(nowStr string) error {
	var migrated int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = 10`).Scan(&migrated)

	// Always guarantee required v10 columns exist even if an older DB upgraded through table rebuilds.
	v10Cols := []struct {
		table, col, def string
	}{
		{"pulse_state", "deployment_mode", "TEXT NOT NULL DEFAULT 'DUAL_CORE'"},
		{"pulse_state", "runtime_profile", "TEXT NOT NULL DEFAULT 'SERVER_24X7'"},
		{"agent_directives", "lease_started_utc", "TEXT NOT NULL DEFAULT ''"},
	}
	for _, m := range v10Cols {
		exists, err := s.columnExists(m.table, m.col)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", m.table, m.col, m.def)); err != nil {
				return fmt.Errorf("store: v10 migrate %s.%s: %w", m.table, m.col, err)
			}
		}
	}

	// Enforce DB-level deployment_mode <-> runtime_profile coupling on upgraded databases too
	// (both BEFORE INSERT and BEFORE UPDATE, matching fresh schema CHECK parity).
	if _, err := s.db.Exec(`
		CREATE TRIGGER IF NOT EXISTS trg_pulse_state_mode_profile_insert_guard
		BEFORE INSERT ON pulse_state
		WHEN NOT (
			(NEW.deployment_mode = 'MAC_STANDALONE' AND NEW.runtime_profile = 'DESKTOP_SLEEP_TOLERANT')
			OR (NEW.deployment_mode IN ('DUAL_CORE','CLOUD_ONLY') AND NEW.runtime_profile = 'SERVER_24X7')
		)
		BEGIN
			SELECT RAISE(ABORT, 'invalid deployment_mode/runtime_profile combination');
		END;
	`); err != nil {
		return fmt.Errorf("store: create v10 mode/profile insert trigger: %w", err)
	}
	if _, err := s.db.Exec(`
		CREATE TRIGGER IF NOT EXISTS trg_pulse_state_mode_profile_guard
		BEFORE UPDATE ON pulse_state
		WHEN NOT (
			(NEW.deployment_mode = 'MAC_STANDALONE' AND NEW.runtime_profile = 'DESKTOP_SLEEP_TOLERANT')
			OR (NEW.deployment_mode IN ('DUAL_CORE','CLOUD_ONLY') AND NEW.runtime_profile = 'SERVER_24X7')
		)
		BEGIN
			SELECT RAISE(ABORT, 'invalid deployment_mode/runtime_profile combination');
		END;
	`); err != nil {
		return fmt.Errorf("store: create v10 mode/profile trigger: %w", err)
	}

	if migrated > 0 {
		return nil
	}

	if _, err := s.db.Exec(`
		UPDATE pulse_state
		SET deployment_mode = CASE
				WHEN deployment_mode IN ('DUAL_CORE','MAC_STANDALONE','CLOUD_ONLY') THEN deployment_mode
				ELSE 'DUAL_CORE'
			END,
			runtime_profile = CASE
				WHEN deployment_mode = 'MAC_STANDALONE' THEN 'DESKTOP_SLEEP_TOLERANT'
				ELSE 'SERVER_24X7'
			END
		WHERE id = 1
	`); err != nil {
		return fmt.Errorf("store: normalize v10 deployment_mode/runtime_profile: %w", err)
	}

	// Backfill lease_started_utc for any in-flight CLAIMED/RUNNING directives on upgraded DBs.
	// Derive start from lease_until_utc (-10m default lease) or updated_utc rather than created_utc,
	// so directives created hours earlier while a Mac was asleep are not falsely failed on upgrade.
	nowTime, parseNowErr := time.Parse(TimeFormatUTC, nowStr)
	if parseNowErr != nil {
		nowTime = time.Now().UTC()
	}
	rows, err := s.db.Query(`
		SELECT id, lease_until_utc, updated_utc, created_utc
		FROM agent_directives
		WHERE status IN ('CLAIMED','RUNNING') AND lease_started_utc = ''
	`)
	if err != nil {
		return fmt.Errorf("store: query v10 in-flight directives: %w", err)
	}
	type inFlightRow struct {
		id, leaseUntil, updatedUTC, createdUTC string
	}
	var toBackfill []inFlightRow
	for rows.Next() {
		var r inFlightRow
		if scanErr := rows.Scan(&r.id, &r.leaseUntil, &r.updatedUTC, &r.createdUTC); scanErr != nil {
			rows.Close()
			return fmt.Errorf("store: scan v10 in-flight directive: %w", scanErr)
		}
		toBackfill = append(toBackfill, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: iterate v10 in-flight directives: %w", err)
	}
	for _, r := range toBackfill {
		var started time.Time
		if lu, err := time.Parse(TimeFormatUTC, strings.TrimSpace(r.leaseUntil)); err == nil {
			started = lu.Add(-10 * time.Minute)
		} else if upd, err := time.Parse(TimeFormatUTC, strings.TrimSpace(r.updatedUTC)); err == nil {
			started = upd
		} else {
			started = nowTime
		}
		if started.After(nowTime) {
			started = nowTime
		}
		if cr, err := time.Parse(TimeFormatUTC, strings.TrimSpace(r.createdUTC)); err == nil && started.Before(cr) {
			started = cr
		}
		if _, err := s.db.Exec(`UPDATE agent_directives SET lease_started_utc = ? WHERE id = ? AND lease_started_utc = ''`,
			started.UTC().Format(TimeFormatUTC), r.id); err != nil {
			return fmt.Errorf("store: backfill v10 lease_started_utc for %s: %w", r.id, err)
		}
	}

	_, err = s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (10, ?)`, nowStr)
	return err
}

func (s *Store) migrateAgentDirectivesDryRunV5(nowStr string) error {
	var migrated int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = 5`).Scan(&migrated)
	if migrated > 0 {
		return nil
	}
	var tableSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'agent_directives'`).Scan(&tableSQL); err != nil {
		return fmt.Errorf("store: inspect agent_directives schema: %w", err)
	}
	if !strings.Contains(tableSQL, "DRY_RUN_TEST") {
		ctx := context.Background()
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return fmt.Errorf("store: pin conn for v5 migration: %w", err)
		}
		defer conn.Close()

		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF;`); err != nil {
			return fmt.Errorf("store: disable foreign_keys for v5 migration: %w", err)
		}
		defer func() {
			_, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON;`)
		}()
		var fkState int
		if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&fkState); err != nil || fkState != 0 {
			return fmt.Errorf("store: refusing v5 rebuild while foreign_keys=%d (err=%v)", fkState, err)
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin v5 migration: %w", err)
		}
		stmts := []string{
			`CREATE TABLE agent_directives_v5 (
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
				lease_started_utc TEXT NOT NULL DEFAULT '',
				lease_until_utc TEXT NOT NULL DEFAULT '',
				attempt_count INTEGER NOT NULL DEFAULT 0,
				result_summary_json TEXT NOT NULL DEFAULT '{}',
				last_error TEXT NOT NULL DEFAULT '',
				created_utc TEXT NOT NULL,
				updated_utc TEXT NOT NULL,
				completed_utc TEXT NOT NULL DEFAULT ''
			);`,
			`INSERT INTO agent_directives_v5 (
				id, idempotency_key, state_epoch, release_id, agent_id, kind,
				bundles_json, bundle_count, status, claim_token, lease_started_utc, lease_until_utc,
				attempt_count, result_summary_json, last_error, created_utc, updated_utc, completed_utc
			) SELECT
				id, idempotency_key, state_epoch, release_id, agent_id, kind,
				bundles_json, bundle_count, status, claim_token, '', lease_until_utc,
				attempt_count, result_summary_json, last_error, created_utc, updated_utc, completed_utc
			FROM agent_directives;`,
			`DROP TABLE agent_directives;`,
			`ALTER TABLE agent_directives_v5 RENAME TO agent_directives;`,
			`CREATE INDEX IF NOT EXISTS idx_directives_agent_status ON agent_directives(agent_id, status);`,
			`CREATE INDEX IF NOT EXISTS idx_agent_webhooks_directive ON agent_webhook_deliveries(directive_id);`,
			`CREATE INDEX IF NOT EXISTS idx_agent_webhooks_agent ON agent_webhook_deliveries(agent_id, status);`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: execute v5 migration step: %w", err)
			}
		}
		fkRows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check;`)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: foreign_key_check before v5 commit: %w", err)
		}
		hasViolation := fkRows.Next()
		fkIterErr := fkRows.Err()
		_ = fkRows.Close()
		if hasViolation || fkIterErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: foreign_key_check detected integrity violation before v5 commit (err=%v)", fkIterErr)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (5, ?)`, nowStr); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (5, ?)`, nowStr)
	return err
}

func (s *Store) migrateVaultCategoriesV3(nowStr string) error {
	var migrated int
	_ = s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = 3`).Scan(&migrated)
	if migrated > 0 {
		return nil
	}
	var tableSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'vault_items'`).Scan(&tableSQL); err != nil {
		return fmt.Errorf("store: inspect vault_items schema: %w", err)
	}
	if !strings.Contains(tableSQL, "asset_finance") {
		ctx := context.Background()
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return fmt.Errorf("store: pin conn for v3 migration: %w", err)
		}
		defer conn.Close()

		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF;`); err != nil {
			return fmt.Errorf("store: disable foreign_keys for v3 migration: %w", err)
		}
		defer func() {
			_, _ = conn.ExecContext(ctx, `PRAGMA foreign_keys = ON;`)
		}()
		var fkState int
		if err := conn.QueryRowContext(ctx, `PRAGMA foreign_keys;`).Scan(&fkState); err != nil || fkState != 0 {
			return fmt.Errorf("store: refusing v3 rebuild while foreign_keys=%d (err=%v)", fkState, err)
		}

		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin v3 migration: %w", err)
		}
		stmts := []string{
			`CREATE TABLE vault_items_v3 (
				id TEXT PRIMARY KEY,
				category TEXT NOT NULL CHECK (category IN (
					'letter','accounts','instructions','attachment_bundle',
					'asset_finance','membership_accounts','memories_media','cleanup_directive'
				)),
				title_label TEXT NOT NULL DEFAULT '',
				item_version INTEGER NOT NULL,
				schema_version TEXT NOT NULL,
				crypto_suite TEXT NOT NULL,
				payload_nonce_b64url TEXT NOT NULL,
				payload_ciphertext_b64url TEXT NOT NULL,
				payload_aad_b64url TEXT NOT NULL,
				payload_sha256_b64url TEXT NOT NULL,
				wrapped_dek_owner_json TEXT NOT NULL,
				ownership_mode TEXT NOT NULL CHECK (ownership_mode IN ('RECIPIENTS','SELF_ONLY')) DEFAULT 'RECIPIENTS',
				status TEXT NOT NULL CHECK (status IN ('ACTIVE','DELETED')) DEFAULT 'ACTIVE',
				created_utc TEXT NOT NULL,
				updated_utc TEXT NOT NULL
			);`,
			`INSERT INTO vault_items_v3 (
				id, category, title_label, item_version, schema_version, crypto_suite,
				payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
				wrapped_dek_owner_json, status, created_utc, updated_utc
			) SELECT
				id, category, title_label, item_version, schema_version, crypto_suite,
				payload_nonce_b64url, payload_ciphertext_b64url, payload_aad_b64url, payload_sha256_b64url,
				wrapped_dek_owner_json, status, created_utc, updated_utc
			FROM vault_items;`,
			`DROP TABLE vault_items;`,
			`ALTER TABLE vault_items_v3 RENAME TO vault_items;`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: execute v3 migration step: %w", err)
			}
		}
		// Run PRAGMA foreign_key_check INSIDE the transaction BEFORE committing!
		fkRows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check;`)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: foreign_key_check before v3 commit: %w", err)
		}
		hasViolation := fkRows.Next()
		fkIterErr := fkRows.Err()
		_ = fkRows.Close()
		if hasViolation || fkIterErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: foreign_key_check detected integrity violation before v3 commit (err=%v)", fkIterErr)
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (3, ?)`, nowStr); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit v3 migration: %w", err)
		}
		return nil
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO schema_migrations (version, applied_utc) VALUES (3, ?)`, nowStr)
	return err
}

func (s *Store) columnExists(table, col string) (bool, error) {
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, rows.Err()
}

func columnExistsTx(tx *sql.Tx, table, col string) (bool, error) {
	rows, err := tx.Query(fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

func (s *Store) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx: %w", err)
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit tx: %w", err)
	}
	return nil
}

func (s *Store) ensureSingletonRows() error {
	now := time.Now().UTC().Format(TimeFormatUTC)
	if _, err := s.db.Exec(`
		INSERT OR IGNORE INTO pulse_state (id, status, state_epoch, verification_round)
		VALUES (1, 'UNINITIALIZED', 0, 0)
	`); err != nil {
		return fmt.Errorf("store: seed pulse_state: %w", err)
	}

	if _, err := s.db.Exec(`
		INSERT OR IGNORE INTO channel_configs (id, kind, label, config_json, enabled, updated_utc)
		VALUES ('default-mock-smtp', 'MOCK_SMTP', '内置调试发信箱（Mock SMTP）', '{}', 1, ?)
	`, now); err != nil {
		return fmt.Errorf("store: seed default channel: %w", err)
	}

	defaults := []struct {
		key, title, provider string
	}{
		{"apple_legacy", "Apple iCloud 遗产联系人（Legacy Contact）", "Apple"},
		{"google_inactive", "Google 不活跃账户管理员（Inactive Account Manager）", "Google"},
		{"password_manager", "密码管理器紧急访问（Bitwarden / 1Password Emergency Access）", "Password Manager"},
		{"legal_will", "法定公证/书面遗嘱存放位置线索", "Legal"},
	}
	for _, d := range defaults {
		if _, err := s.db.Exec(`
			INSERT OR IGNORE INTO official_legacy_checklist (key, title, provider, status, notes, updated_utc)
			VALUES (?, ?, ?, 'NOT_STARTED', '', ?)
		`, d.key, d.title, d.provider, now); err != nil {
			return fmt.Errorf("store: seed checklist %s: %w", d.key, err)
		}
	}
	return nil
}

// IntegrityCheck runs SQLite PRAGMA integrity_check and reads ALL returned rows.
func (s *Store) IntegrityCheck(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "PRAGMA integrity_check;")
	if err != nil {
		return err
	}
	defer rows.Close()
	var issues []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return err
		}
		if line != "ok" {
			issues = append(issues, line)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(issues) > 0 {
		return fmt.Errorf("store: sqlite integrity_check failed: %s", strings.Join(issues, "; "))
	}
	return nil
}

type AuditEvent struct {
	Seq                  int64  `json:"seq"`
	StateEpoch           int64  `json:"state_epoch"`
	EventType            string `json:"event_type"`
	ActorType            string `json:"actor_type"`
	ActorID              string `json:"actor_id"`
	PayloadCanonicalJSON string `json:"payload_canonical_json"`
	PrevHashB64URL       string `json:"prev_hash_b64url"`
	EventHashB64URL      string `json:"event_hash_b64url"`
	CreatedUTC           string `json:"created_utc"`
}

func computeAuditEventHash(prevHash string, stateEpoch int64, eventType, actorType, actorID, payloadCanonical, createdUTC string) string {
	input := agcrypto.LenPrefix(
		[]byte("afterglow-audit-v1"),
		[]byte(prevHash),
		[]byte(fmt.Sprintf("%d", stateEpoch)),
		[]byte(eventType),
		[]byte(actorType),
		[]byte(actorID),
		[]byte(payloadCanonical),
		[]byte(createdUTC),
	)
	sum := sha256.Sum256(input)
	return agcrypto.EncodeBase64URL(sum[:])
}

// AppendAuditTx appends a hash-chained audit event inside an active transaction.
func AppendAuditTx(ctx context.Context, tx *sql.Tx, stateEpoch int64, eventType, actorType, actorID string, payload any, now time.Time) (*AuditEvent, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	canon, err := agcrypto.MarshalCanonicalJSON(payload)
	if err != nil {
		return nil, fmt.Errorf("store: canonicalize audit payload: %w", err)
	}
	prevHash := GenesisAuditHash
	err = tx.QueryRowContext(ctx, `SELECT event_hash_b64url FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&prevHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: read prev audit hash: %w", err)
	}
	created := now.UTC().Format(TimeFormatUTC)
	eventHash := computeAuditEventHash(prevHash, stateEpoch, eventType, actorType, actorID, string(canon), created)
	res, err := tx.ExecContext(ctx, `
		INSERT INTO audit_events (state_epoch, event_type, actor_type, actor_id, payload_canonical_json, prev_hash_b64url, event_hash_b64url, created_utc)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, stateEpoch, eventType, actorType, actorID, string(canon), prevHash, eventHash, created)
	if err != nil {
		return nil, fmt.Errorf("store: insert audit event: %w", err)
	}
	seq, _ := res.LastInsertId()
	return &AuditEvent{
		Seq:                  seq,
		StateEpoch:           stateEpoch,
		EventType:            eventType,
		ActorType:            actorType,
		ActorID:              actorID,
		PayloadCanonicalJSON: string(canon),
		PrevHashB64URL:       prevHash,
		EventHashB64URL:      eventHash,
		CreatedUTC:           created,
	}, nil
}

// VerifyAuditChainTx verifies contiguous sequence numbers (1..maxSeq) and SHA-256 hash links inside a transaction.
func VerifyAuditChainTx(ctx context.Context, tx *sql.Tx) (maxSeq int64, headHash string, err error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT seq, state_epoch, event_type, actor_type, actor_id, payload_canonical_json, prev_hash_b64url, event_hash_b64url, created_utc
		FROM audit_events ORDER BY seq ASC
	`)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	return scanAndVerifyAuditRows(rows)
}

// VerifyAuditChain verifies contiguous sequence numbers and SHA-256 hashes across the local audit log.
func (s *Store) VerifyAuditChain(ctx context.Context) (maxSeq int64, headHash string, err error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, state_epoch, event_type, actor_type, actor_id, payload_canonical_json, prev_hash_b64url, event_hash_b64url, created_utc
		FROM audit_events ORDER BY seq ASC
	`)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	return scanAndVerifyAuditRows(rows)
}

// LatestAuditHead returns the latest audit sequence and hash in O(1) via primary key index.
func (s *Store) LatestAuditHead(ctx context.Context) (maxSeq int64, headHash string, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT seq, event_hash_b64url FROM audit_events ORDER BY seq DESC LIMIT 1
	`).Scan(&maxSeq, &headHash)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, GenesisAuditHash, nil
	}
	return maxSeq, headHash, err
}

// VerifyAuditChainIncremental verifies audit events starting from the last verified checkpoint in O(delta).
// If no checkpoint exists or the checkpoint row no longer matches its stored hash, it falls back to full verification.
func (s *Store) VerifyAuditChainIncremental(ctx context.Context) (maxSeq int64, headHash string, err error) {
	var cpSeq int64
	var cpHash string
	cpErr := s.db.QueryRowContext(ctx, `SELECT last_seq, last_hash_b64url FROM audit_chain_checkpoints WHERE id = 1`).Scan(&cpSeq, &cpHash)
	startSeq := int64(1)
	expectedPrev := GenesisAuditHash
	if cpErr == nil && cpSeq > 0 && cpHash != "" {
		var prefixCount int64
		countErr := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_events WHERE seq <= ?`, cpSeq).Scan(&prefixCount)
		var cpRow AuditEvent
		rowErr := s.db.QueryRowContext(ctx, `
			SELECT seq, state_epoch, event_type, actor_type, actor_id, payload_canonical_json, prev_hash_b64url, event_hash_b64url, created_utc
			FROM audit_events WHERE seq = ?
		`, cpSeq).Scan(
			&cpRow.Seq, &cpRow.StateEpoch, &cpRow.EventType, &cpRow.ActorType, &cpRow.ActorID,
			&cpRow.PayloadCanonicalJSON, &cpRow.PrevHashB64URL, &cpRow.EventHashB64URL, &cpRow.CreatedUTC,
		)
		if countErr == nil && prefixCount == cpSeq && rowErr == nil && cpRow.EventHashB64URL == cpHash {
			prevLinkOK := true
			if cpSeq > 1 {
				var prevRowHash string
				if pErr := s.db.QueryRowContext(ctx, `SELECT event_hash_b64url FROM audit_events WHERE seq = ?`, cpSeq-1).Scan(&prevRowHash); pErr != nil || prevRowHash != cpRow.PrevHashB64URL {
					prevLinkOK = false
				}
			}
			recomputedCP := computeAuditEventHash(
				cpRow.PrevHashB64URL, cpRow.StateEpoch, cpRow.EventType, cpRow.ActorType,
				cpRow.ActorID, cpRow.PayloadCanonicalJSON, cpRow.CreatedUTC,
			)
			if prevLinkOK && recomputedCP == cpHash {
				startSeq = cpSeq + 1
				expectedPrev = cpHash
				maxSeq = cpSeq
				headHash = cpHash
			} else {
				_, _ = s.db.ExecContext(ctx, `DELETE FROM audit_chain_checkpoints WHERE id = 1`)
			}
		} else {
			_, _ = s.db.ExecContext(ctx, `DELETE FROM audit_chain_checkpoints WHERE id = 1`)
		}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, state_epoch, event_type, actor_type, actor_id, payload_canonical_json, prev_hash_b64url, event_hash_b64url, created_utc
		FROM audit_events WHERE seq >= ? ORDER BY seq ASC
	`, startSeq)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()

	expectedSeq := startSeq
	if startSeq == 1 {
		headHash = GenesisAuditHash
		maxSeq = 0
	}
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.Seq, &e.StateEpoch, &e.EventType, &e.ActorType, &e.ActorID, &e.PayloadCanonicalJSON, &e.PrevHashB64URL, &e.EventHashB64URL, &e.CreatedUTC); err != nil {
			return 0, "", err
		}
		if e.Seq != expectedSeq {
			return maxSeq, headHash, fmt.Errorf("%w: sequence gap detected (expected %d, got %d)", ErrAuditChainBroken, expectedSeq, e.Seq)
		}
		if e.PrevHashB64URL != expectedPrev {
			return maxSeq, headHash, fmt.Errorf("%w: seq %d prev hash mismatch", ErrAuditChainBroken, e.Seq)
		}
		recomputed := computeAuditEventHash(e.PrevHashB64URL, e.StateEpoch, e.EventType, e.ActorType, e.ActorID, e.PayloadCanonicalJSON, e.CreatedUTC)
		if recomputed != e.EventHashB64URL {
			return maxSeq, headHash, fmt.Errorf("%w: seq %d event hash mismatch", ErrAuditChainBroken, e.Seq)
		}
		expectedPrev = e.EventHashB64URL
		headHash = e.EventHashB64URL
		maxSeq = e.Seq
		expectedSeq++
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	if maxSeq > 0 {
		nowStr := time.Now().UTC().Format(TimeFormatUTC)
		_, _ = s.db.ExecContext(ctx, `
			INSERT INTO audit_chain_checkpoints (id, last_seq, last_hash_b64url, verified_utc)
			VALUES (1, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET last_seq = excluded.last_seq, last_hash_b64url = excluded.last_hash_b64url, verified_utc = excluded.verified_utc
		`, maxSeq, headHash, nowStr)
	}
	return maxSeq, headHash, nil
}

func scanAndVerifyAuditRows(rows *sql.Rows) (maxSeq int64, headHash string, err error) {
	expectedPrev := GenesisAuditHash
	headHash = GenesisAuditHash
	var expectedSeq int64 = 1
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.Seq, &e.StateEpoch, &e.EventType, &e.ActorType, &e.ActorID, &e.PayloadCanonicalJSON, &e.PrevHashB64URL, &e.EventHashB64URL, &e.CreatedUTC); err != nil {
			return 0, "", err
		}
		if e.Seq != expectedSeq {
			return maxSeq, headHash, fmt.Errorf("%w: sequence gap detected (expected %d, got %d)", ErrAuditChainBroken, expectedSeq, e.Seq)
		}
		if e.PrevHashB64URL != expectedPrev {
			return maxSeq, headHash, fmt.Errorf("%w: seq %d prev hash mismatch", ErrAuditChainBroken, e.Seq)
		}
		want := computeAuditEventHash(e.PrevHashB64URL, e.StateEpoch, e.EventType, e.ActorType, e.ActorID, e.PayloadCanonicalJSON, e.CreatedUTC)
		if e.EventHashB64URL != want {
			return maxSeq, headHash, fmt.Errorf("%w: seq %d hash mismatch", ErrAuditChainBroken, e.Seq)
		}
		expectedPrev = e.EventHashB64URL
		headHash = e.EventHashB64URL
		maxSeq = e.Seq
		expectedSeq++
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	return maxSeq, headHash, nil
}

// BackupTo creates a transactionally consistent online snapshot using SQLite VACUUM INTO
// and immediately verifies the destination file with PRAGMA integrity_check.
func (s *Store) BackupTo(ctx context.Context, dstPath string) error {
	cleanDst := filepath.Clean(strings.TrimSpace(dstPath))
	if cleanDst == "" || cleanDst == "." {
		return errors.New("store: destination backup path is empty")
	}
	if s.dbPath != "" && s.dbPath != ":memory:" && !strings.HasPrefix(s.dbPath, "file:") {
		srcAbs, err1 := filepath.Abs(s.dbPath)
		dstAbs, err2 := filepath.Abs(cleanDst)
		if err1 == nil && err2 == nil && srcAbs == dstAbs {
			return errors.New("store: backup destination cannot be the live database file itself")
		}
	}
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o700); err != nil {
		return fmt.Errorf("store: prepare backup dir: %w", err)
	}
	_ = os.Remove(cleanDst)
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, cleanDst); err != nil {
		_ = os.Remove(cleanDst)
		return fmt.Errorf("store: vacuum into backup: %w", err)
	}
	if err := os.Chmod(cleanDst, 0o600); err != nil {
		return fmt.Errorf("store: chmod backup file: %w", err)
	}
	ro, err := OpenReadOnly(cleanDst)
	if err != nil {
		return fmt.Errorf("store: open backup read-only for verify: %w", err)
	}
	defer func() { _ = ro.Close() }()
	if err := ro.IntegrityCheck(ctx); err != nil {
		return fmt.Errorf("store: backup integrity failed: %w", err)
	}
	return nil
}
