package store

const schemaSQL = `
CREATE TABLE IF NOT EXISTS owner_profile (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	instance_id TEXT NOT NULL,
	display_name TEXT NOT NULL,
	email TEXT NOT NULL,
	login_password_hash TEXT NOT NULL,
	vault_kdf_salt_b64url TEXT NOT NULL,
	vault_kdf_params_json TEXT NOT NULL,
	wrapped_vault_kek_master_json TEXT NOT NULL,
	wrapped_vault_kek_recovery_json TEXT NOT NULL,
	recovery_auth_key_hash TEXT NOT NULL,
	owner_sign_pub_b64url TEXT NOT NULL,
	wrapped_sign_priv_owner_json TEXT NOT NULL,
	kill_switch_hash TEXT NOT NULL,
	executor_id TEXT NOT NULL DEFAULT '',
	executor_email TEXT NOT NULL DEFAULT '',
	executor_auth_hash TEXT NOT NULL DEFAULT '',
	auth_priority TEXT NOT NULL DEFAULT 'PASSKEY_FIRST',
	recovery_require_kill_switch INTEGER NOT NULL DEFAULT 1,
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS pulse_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	status TEXT NOT NULL CHECK (status IN (
		'UNINITIALIZED','ACTIVE','WARNING','GRACE','VERIFICATION',
		'OBJECTION_WINDOW','REVIEW_REQUIRED','RELEASING','RELEASE_SUBMITTED','PAUSED_ANOMALY'
	)),
	state_epoch INTEGER NOT NULL DEFAULT 0,
	verification_round INTEGER NOT NULL DEFAULT 0,
	heartbeat_interval_sec INTEGER NOT NULL DEFAULT 2592000 CHECK (heartbeat_interval_sec BETWEEN 60 AND 315360000),
	warning_duration_sec INTEGER NOT NULL DEFAULT 604800 CHECK (warning_duration_sec BETWEEN 60 AND 315360000),
	grace_duration_sec INTEGER NOT NULL DEFAULT 604800 CHECK (grace_duration_sec BETWEEN 60 AND 315360000),
	verification_timeout_sec INTEGER NOT NULL DEFAULT 2592000 CHECK (verification_timeout_sec BETWEEN 60 AND 315360000),
	objection_duration_sec INTEGER NOT NULL DEFAULT 172800 CHECK (objection_duration_sec BETWEEN 60 AND 315360000),
	max_passive_streak_sec INTEGER NOT NULL DEFAULT 2592000 CHECK (max_passive_streak_sec BETWEEN 60 AND 315360000),
	max_tick_gap_sec INTEGER NOT NULL DEFAULT 3600 CHECK (max_tick_gap_sec BETWEEN 60 AND 315360000),
	max_clock_jump_sec INTEGER NOT NULL DEFAULT 86400 CHECK (max_clock_jump_sec BETWEEN 300 AND 315360000),
	provider_outage_pause_sec INTEGER NOT NULL DEFAULT 172800 CHECK (provider_outage_pause_sec BETWEEN 60 AND 315360000),
	required_witness_quorum INTEGER NOT NULL DEFAULT 1 CHECK (required_witness_quorum >= 0),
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
	snooze_reason TEXT NOT NULL DEFAULT '',
	deployment_mode TEXT NOT NULL DEFAULT 'DUAL_CORE' CHECK (deployment_mode IN ('DUAL_CORE','MAC_STANDALONE','CLOUD_ONLY')),
	runtime_profile TEXT NOT NULL DEFAULT 'SERVER_24X7' CHECK (runtime_profile IN ('SERVER_24X7','DESKTOP_SLEEP_TOLERANT')),
	CHECK (
		(deployment_mode = 'MAC_STANDALONE' AND runtime_profile = 'DESKTOP_SLEEP_TOLERANT')
		OR (deployment_mode IN ('DUAL_CORE','CLOUD_ONLY') AND runtime_profile = 'SERVER_24X7')
	)
);

CREATE TABLE IF NOT EXISTS recipients (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	email TEXT NOT NULL UNIQUE,
	recipient_kind TEXT NOT NULL CHECK (recipient_kind IN ('HUMAN','AGENT')) DEFAULT 'HUMAN',
	claim_key_id TEXT NOT NULL,
	wrapped_claim_key_owner_json TEXT NOT NULL DEFAULT '',
	card_printed_utc TEXT NOT NULL DEFAULT '',
	decryptor_verified_utc TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL CHECK (status IN ('ACTIVE','REVOKED')) DEFAULT 'ACTIVE',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS vault_items (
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
);

CREATE TABLE IF NOT EXISTS vault_item_grants (
	id TEXT PRIMARY KEY,
	item_id TEXT NOT NULL REFERENCES vault_items(id) ON DELETE CASCADE,
	item_version INTEGER NOT NULL,
	recipient_id TEXT NOT NULL REFERENCES recipients(id),
	delivery_mode TEXT NOT NULL CHECK (delivery_mode IN ('claim_key_v1','shamir_v1')) DEFAULT 'claim_key_v1',
	bundle_id TEXT NOT NULL UNIQUE,
	wrapped_dek_recipient_json TEXT NOT NULL,
	bundle_manifest_json TEXT NOT NULL,
	owner_signature_b64url TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('ACTIVE','SUPERSEDED','REVOKED')) DEFAULT 'ACTIVE',
	created_utc TEXT NOT NULL,
	UNIQUE(item_id, item_version, recipient_id)
);
CREATE INDEX IF NOT EXISTS idx_grants_item_status ON vault_item_grants(item_id, status);
CREATE INDEX IF NOT EXISTS idx_grants_recipient_status ON vault_item_grants(recipient_id, status);

CREATE TABLE IF NOT EXISTS witnesses (
	id TEXT PRIMARY KEY,
	display_name TEXT NOT NULL,
	email TEXT NOT NULL UNIQUE,
	passphrase_hash TEXT NOT NULL,
	failed_attempts INTEGER NOT NULL DEFAULT 0,
	locked_until_utc TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL CHECK (status IN ('ACTIVE','REVOKED')) DEFAULT 'ACTIVE',
	last_contact_verified_utc TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS verification_tokens (
	id TEXT PRIMARY KEY,
	state_epoch INTEGER NOT NULL,
	verification_round INTEGER NOT NULL,
	witness_id TEXT NOT NULL REFERENCES witnesses(id),
	action_scope TEXT NOT NULL CHECK (action_scope IN ('VERIFY_STAGE','OBJECTION_VETO')),
	token_hash TEXT NOT NULL UNIQUE,
	raw_token_ephemeral TEXT NOT NULL DEFAULT '',
	expires_utc TEXT NOT NULL,
	consumed_utc TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_vtok_round_witness ON verification_tokens(verification_round, witness_id, action_scope);

-- Append-only vote ledger preserving every historical confirmation and veto without overwriting.
CREATE TABLE IF NOT EXISTS verification_votes (
	id TEXT PRIMARY KEY,
	state_epoch INTEGER NOT NULL,
	verification_round INTEGER NOT NULL,
	witness_id TEXT NOT NULL REFERENCES witnesses(id),
	action_scope TEXT NOT NULL CHECK (action_scope IN ('VERIFY_STAGE','OBJECTION_VETO')),
	decision TEXT NOT NULL CHECK (decision IN ('CONFIRMED','VETOED')),
	decided_utc TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_votes_round ON verification_votes(verification_round, witness_id, decision);

CREATE TABLE IF NOT EXISTS quick_checkin_tokens (
	id TEXT PRIMARY KEY,
	state_epoch INTEGER NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	raw_token_ephemeral TEXT NOT NULL DEFAULT '',
	expires_utc TEXT NOT NULL,
	consumed_utc TEXT NOT NULL DEFAULT '',
	consumed_idempotency_key TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS passive_tokens (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	source_kind TEXT NOT NULL DEFAULT 'CUSTOM',
	agent_id TEXT NOT NULL DEFAULT '',
	token_hash TEXT NOT NULL UNIQUE,
	expires_utc TEXT NOT NULL,
	last_used_utc TEXT NOT NULL DEFAULT '',
	last_ip_masked TEXT NOT NULL DEFAULT '',
	revoked_utc TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS channel_configs (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL CHECK (kind IN ('MOCK_SMTP','SMTP','WEBHOOK')),
	label TEXT NOT NULL,
	config_json TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS outbox_deliveries (
	id TEXT PRIMARY KEY,
	idempotency_key TEXT NOT NULL UNIQUE,
	state_epoch INTEGER NOT NULL,
	release_id TEXT NOT NULL DEFAULT '',
	bundle_id TEXT NOT NULL DEFAULT '',
	item_id TEXT NOT NULL DEFAULT '',
	item_version INTEGER NOT NULL DEFAULT 0,
	recipient_id TEXT NOT NULL DEFAULT '',
	token_ref_table TEXT NOT NULL DEFAULT '',
	token_ref_id TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL CHECK (kind IN (
		'OWNER_WARNING','OWNER_GRACE','OWNER_ANOMALY','OWNER_PASSIVE_LIMIT',
		'WITNESS_REQUEST','WITNESS_OBJECTION_NOTICE','WITNESS_CANCELLED',
		'RECIPIENT_BUNDLE','HEALTH_ALERT','DRILL_BUNDLE'
	)),
	channel_id TEXT NOT NULL,
	target_email TEXT NOT NULL,
	rfc_message_id TEXT NOT NULL,
	subject TEXT NOT NULL,
	body_text TEXT NOT NULL,
	attachment_name TEXT NOT NULL DEFAULT '',
	attachment_json TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL CHECK (status IN (
		'PENDING','IN_FLIGHT','ACCEPTED_BY_PROVIDER','SENT_AFTER_CANCEL','FAILED_RETRYING','DEAD_LETTER','CANCELLED'
	)) DEFAULT 'PENDING',
	worker_id TEXT NOT NULL DEFAULT '',
	lease_until_utc TEXT NOT NULL DEFAULT '',
	provider_message_id TEXT NOT NULL DEFAULT '',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	next_retry_utc TEXT NOT NULL,
	accepted_utc TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox_deliveries(status, next_retry_utc);
CREATE INDEX IF NOT EXISTS idx_outbox_recipient_item ON outbox_deliveries(recipient_id, item_id, status);

CREATE TABLE IF NOT EXISTS audit_events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	state_epoch INTEGER NOT NULL,
	event_type TEXT NOT NULL,
	actor_type TEXT NOT NULL,
	actor_id TEXT NOT NULL,
	payload_canonical_json TEXT NOT NULL,
	prev_hash_b64url TEXT NOT NULL,
	event_hash_b64url TEXT NOT NULL,
	created_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_chain_checkpoints (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last_seq INTEGER NOT NULL DEFAULT 0,
	last_hash_b64url TEXT NOT NULL DEFAULT '',
	verified_utc TEXT NOT NULL DEFAULT ''
);

CREATE TRIGGER IF NOT EXISTS trg_audit_no_update
BEFORE UPDATE ON audit_events
BEGIN
	SELECT RAISE(ABORT, 'audit_events is append-only and cannot be updated');
END;

CREATE TRIGGER IF NOT EXISTS trg_audit_no_delete
BEFORE DELETE ON audit_events
BEGIN
	SELECT RAISE(ABORT, 'audit_events is append-only and cannot be deleted');
END;

CREATE TABLE IF NOT EXISTS anchor_peers (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('VPS_WATCHDOG','FREE_EDGE','OBJECT_STORAGE','LOCAL_MOCK')),
	endpoint_url TEXT NOT NULL,
	shared_secret TEXT NOT NULL DEFAULT '',
	last_synced_epoch INTEGER NOT NULL DEFAULT 0,
	last_synced_audit_seq INTEGER NOT NULL DEFAULT 0,
	last_synced_revision INTEGER NOT NULL DEFAULT 0,
	last_sync_utc TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS official_legacy_checklist (
	key TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	provider TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('NOT_STARTED','IN_PROGRESS','CONFIGURED','NOT_APPLICABLE')) DEFAULT 'NOT_STARTED',
	notes TEXT NOT NULL DEFAULT '',
	last_reviewed_utc TEXT NOT NULL DEFAULT '',
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS health_checks (
	id TEXT PRIMARY KEY,
	checked_utc TEXT NOT NULL,
	overall_status TEXT NOT NULL CHECK (overall_status IN ('HEALTHY','DEGRADED','CRITICAL')),
	report_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS rehearsal_runs (
	id TEXT PRIMARY KEY,
	recipient_id TEXT NOT NULL,
	recipient_label TEXT NOT NULL,
	target_email TEXT NOT NULL,
	bundle_id TEXT NOT NULL,
	expected_code_hash TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('SENT','CONFIRMED','FAILED')) DEFAULT 'SENT',
	created_utc TEXT NOT NULL,
	confirmed_utc TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	token_hash TEXT NOT NULL UNIQUE,
	csrf_token TEXT NOT NULL,
	remember_device INTEGER NOT NULL DEFAULT 0,
	expires_utc TEXT NOT NULL,
	absolute_expires_utc TEXT NOT NULL DEFAULT '',
	last_seen_utc TEXT NOT NULL DEFAULT '',
	last_reauth_utc TEXT NOT NULL DEFAULT '',
	device_label TEXT NOT NULL DEFAULT '',
	ip_masked TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS mock_mailbox (
	id TEXT PRIMARY KEY,
	outbox_id TEXT NOT NULL,
	rfc_message_id TEXT NOT NULL,
	provider_message_id TEXT NOT NULL,
	to_email TEXT NOT NULL,
	subject TEXT NOT NULL,
	body_text TEXT NOT NULL,
	attachment_name TEXT NOT NULL DEFAULT '',
	attachment_json TEXT NOT NULL DEFAULT '',
	received_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS agent_endpoints (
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
CREATE INDEX IF NOT EXISTS idx_agents_role_status ON agent_endpoints(role, status);

CREATE TABLE IF NOT EXISTS agent_directives (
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
);
CREATE INDEX IF NOT EXISTS idx_directives_agent_status ON agent_directives(agent_id, status);

CREATE TABLE IF NOT EXISTS agent_webhook_deliveries (
	id TEXT PRIMARY KEY,
	idempotency_key TEXT NOT NULL UNIQUE,
	state_epoch INTEGER NOT NULL,
	release_id TEXT NOT NULL,
	agent_id TEXT NOT NULL REFERENCES agent_endpoints(id),
	directive_id TEXT NOT NULL REFERENCES agent_directives(id),
	event_type TEXT NOT NULL,
	target_url TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	status TEXT NOT NULL CHECK (status IN ('PENDING','IN_FLIGHT','DELIVERED','FAILED_RETRYING','DEAD_LETTER','CANCELLED')) DEFAULT 'PENDING',
	worker_id TEXT NOT NULL DEFAULT '',
	lease_until_utc TEXT NOT NULL DEFAULT '',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	next_retry_utc TEXT NOT NULL,
	delivered_utc TEXT NOT NULL DEFAULT '',
	last_http_status INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_webhooks_pending ON agent_webhook_deliveries(status, next_retry_utc);
CREATE INDEX IF NOT EXISTS idx_agent_webhooks_directive ON agent_webhook_deliveries(directive_id);
CREATE INDEX IF NOT EXISTS idx_agent_webhooks_agent ON agent_webhook_deliveries(agent_id, status);

CREATE TABLE IF NOT EXISTS owner_passkeys (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	public_key_json TEXT NOT NULL,
	sign_count INTEGER NOT NULL DEFAULT 0,
	prf_enabled INTEGER NOT NULL DEFAULT 0,
	prf_salt_b64url TEXT NOT NULL DEFAULT '',
	wrapped_vault_kek_passkey_json TEXT NOT NULL DEFAULT '',
	transports_json TEXT NOT NULL DEFAULT '[]',
	last_used_utc TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS webauthn_challenges (
	challenge_hash TEXT PRIMARY KEY,
	purpose TEXT NOT NULL CHECK (purpose IN ('register','auth','checkin','reauth')),
	prf_salt_b64url TEXT NOT NULL DEFAULT '',
	expires_utc TEXT NOT NULL,
	consumed_utc TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_webauthn_challenges_exp ON webauthn_challenges(expires_utc);

CREATE TABLE IF NOT EXISTS notification_channels (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN (
		'BARK','WECOM','FEISHU','DINGTALK','SERVERCHAN','PUSHPLUS','SMS_VOICE_WEBHOOK','CUSTOM_WEBHOOK'
	)),
	stage_filter TEXT NOT NULL CHECK (stage_filter IN ('ALL','WARNING','GRACE','URGENT')) DEFAULT 'ALL',
	endpoint_url TEXT NOT NULL DEFAULT '',
	secret_token TEXT NOT NULL DEFAULT '',
	extra_config_json TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	last_tested_utc TEXT NOT NULL DEFAULT '',
	last_status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS notification_deliveries (
	id TEXT PRIMARY KEY,
	idempotency_key TEXT NOT NULL UNIQUE,
	state_epoch INTEGER NOT NULL,
	stage TEXT NOT NULL,
	channel_id TEXT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	body_text TEXT NOT NULL,
	priority TEXT NOT NULL DEFAULT 'NORMAL',
	status TEXT NOT NULL CHECK (status IN ('PENDING','IN_FLIGHT','DELIVERED','FAILED_RETRYING','DEAD_LETTER','CANCELLED')) DEFAULT 'PENDING',
	worker_id TEXT NOT NULL DEFAULT '',
	lease_until_utc TEXT NOT NULL DEFAULT '',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	next_retry_utc TEXT NOT NULL,
	delivered_utc TEXT NOT NULL DEFAULT '',
	last_http_status INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_notif_deliveries_pending ON notification_deliveries(status, next_retry_utc);

CREATE TABLE IF NOT EXISTS public_legacy_posts (
	id TEXT PRIMARY KEY,
	slug TEXT NOT NULL UNIQUE,
	title TEXT NOT NULL,
	author_display_name TEXT NOT NULL DEFAULT '',
	content_markdown TEXT NOT NULL,
	tags_json TEXT NOT NULL DEFAULT '[]',
	publish_on_release INTEGER NOT NULL DEFAULT 1,
	status TEXT NOT NULL CHECK (status IN ('DRAFT','SCHEDULED','PUBLISHED','REVOKED')) DEFAULT 'SCHEDULED',
	published_release_id TEXT NOT NULL DEFAULT '',
	published_utc TEXT NOT NULL DEFAULT '',
	owner_signature_b64url TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_public_posts_status ON public_legacy_posts(status, published_utc);

CREATE TABLE IF NOT EXISTS public_publish_targets (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('GITHUB_GIST','TELEGRAPH','CUSTOM_WEBHOOK')),
	endpoint_url TEXT NOT NULL DEFAULT '',
	access_token TEXT NOT NULL DEFAULT '',
	config_json TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	last_tested_utc TEXT NOT NULL DEFAULT '',
	last_status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS public_publish_jobs (
	id TEXT PRIMARY KEY,
	idempotency_key TEXT NOT NULL UNIQUE,
	state_epoch INTEGER NOT NULL,
	release_id TEXT NOT NULL,
	post_id TEXT NOT NULL REFERENCES public_legacy_posts(id) ON DELETE CASCADE,
	target_id TEXT NOT NULL REFERENCES public_publish_targets(id) ON DELETE CASCADE,
	status TEXT NOT NULL CHECK (status IN ('PENDING','IN_FLIGHT','PUBLISHED','FAILED_RETRYING','DEAD_LETTER','CANCELLED')) DEFAULT 'PENDING',
	worker_id TEXT NOT NULL DEFAULT '',
	lease_until_utc TEXT NOT NULL DEFAULT '',
	attempt_count INTEGER NOT NULL DEFAULT 0,
	next_retry_utc TEXT NOT NULL,
	external_url TEXT NOT NULL DEFAULT '',
	published_utc TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_utc TEXT NOT NULL,
	updated_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_public_jobs_pending ON public_publish_jobs(status, next_retry_utc);

CREATE TABLE IF NOT EXISTS action_idempotency (
	key_hash TEXT PRIMARY KEY,
	action TEXT NOT NULL,
	response_json TEXT NOT NULL,
	created_utc TEXT NOT NULL,
	expires_utc TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_action_idempotency_exp ON action_idempotency(expires_utc);

CREATE TABLE IF NOT EXISTS infra_renewal_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	domain_name TEXT NOT NULL DEFAULT '',
	domain_expires_date TEXT NOT NULL DEFAULT '',
	domain_auto_renew INTEGER NOT NULL DEFAULT 0,
	server_provider TEXT NOT NULL DEFAULT '',
	server_expires_date TEXT NOT NULL DEFAULT '',
	server_auto_renew INTEGER NOT NULL DEFAULT 0,
	notes TEXT NOT NULL DEFAULT '',
	updated_utc TEXT NOT NULL DEFAULT ''
);
`
