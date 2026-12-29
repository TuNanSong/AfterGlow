import type {
  Argon2idParams,
  EncryptedPayload,
  KeyWrapEnvelope,
  SignedBundle,
} from "./crypto";

export type { Argon2idParams, EncryptedPayload, KeyWrapEnvelope, SignedBundle };

export interface ApiErrorShape {
  code: string;
  message: string;
}

export type AuthPriority = "PASSKEY_FIRST" | "PASSWORD_FIRST" | "BALANCED";

export type DeploymentMode = "DUAL_CORE" | "MAC_STANDALONE" | "CLOUD_ONLY";

export type RuntimeProfile = "SERVER_24X7" | "DESKTOP_SLEEP_TOLERANT";

export interface AgentReadinessSummary {
  checked_utc?: string;
  armed?: boolean;
  owner_pub_configured?: boolean;
  owner_pub_matches?: boolean;
  claim_key_configured?: boolean;
  claim_key_ready?: boolean;
  allowed_roots_total?: number;
  allowed_roots_ok?: number;
  roots_total?: number;
  roots_ok?: number;
  agent_cli_ready?: boolean;
  agent_cli_presets?: number;
  tandem_available?: boolean;
  filevault_enabled?: boolean | null;
  token_days_remaining?: number;
  token_days_left?: number;
  warnings?: string[];
  warnings_count?: number;
  permissions?: {
    passive_checkin?: boolean;
    reminders_sync?: boolean;
    whitelist_fs?: boolean;
    system_tcc_cleanup?: boolean;
    external_agent_cli?: boolean;
  };
}

export interface BootstrapStatus {
  initialized: boolean;
  version: string;
  offline_decryptor_sha256: string;
  owner_sign_pub_b64url?: string;
  owner_pub_fingerprint_hex?: string;
  passkey_count?: number;
  passkey_available?: boolean;
  auth_priority?: AuthPriority;
  recovery_require_kill_switch?: boolean;
  maintainer_wechat?: string;
}

export interface InfraRenewalMeta {
  domain_name: string;
  domain_expires_date: string;
  domain_auto_renew: boolean;
  server_provider: string;
  server_expires_date: string;
  server_auto_renew: boolean;
  notes: string;
  updated_utc?: string;
}

export interface PulseReceipt {
  status: PulseStatus;
  state_epoch: number;
  last_alive_utc?: string;
  last_active_checkin_utc?: string;
  next_deadline_utc?: string;
  heartbeat_interval_sec?: number;
  server_time_utc?: string;
  already_applied?: boolean;
}

export interface AuthProfile {
  csrf_token: string;
  display_name: string;
  email: string;
  vault_kdf_salt_b64url: string;
  vault_kdf_params: Argon2idParams;
  wrapped_vault_kek_master: KeyWrapEnvelope;
  owner_sign_pub_b64url: string;
  owner_pub_fingerprint_hex?: string;
  wrapped_sign_priv_owner: KeyWrapEnvelope;
  executor_id?: string;
  executor_email?: string;
  auth_priority?: AuthPriority;
  recovery_require_kill_switch?: boolean;
  passkey_id?: string;
  passkey_prf_enabled?: boolean;
  passkey_prf_salt_b64url?: string;
  wrapped_vault_kek_passkey?: KeyWrapEnvelope;
}

export interface PasskeyItem {
  id: string;
  label: string;
  prf_enabled: boolean;
  prf_salt_b64url?: string;
  sign_count: number;
  transports: string[];
  last_used_utc: string;
  created_utc: string;
}

export type AgentRole = "COMPANION" | "EXECUTOR";

export type AgentActionKind =
  | "pulse_read"
  | "tandem_reminder"
  | "handover_package"
  | "web_backup"
  | "media_export"
  | "local_cleanup"
  | "agent_cli_task";

export interface AgentEndpoint {
  id: string;
  label: string;
  role: AgentRole;
  bound_recipient_id: string;
  webhook_url: string;
  has_webhook_secret: boolean;
  allowed_actions: string[];
  status: "ACTIVE" | "REVOKED" | string;
  expires_utc: string;
  last_seen_utc: string;
  last_ip_masked: string;
  last_metadata: Record<string, unknown>;
  revoked_utc: string;
  created_utc: string;
  updated_utc: string;
}

export interface RegisteredAgentResult {
  endpoint: AgentEndpoint;
  bearer_token: string;
  webhook_secret?: string;
  note: string;
}

export interface AgentDirective {
  id: string;
  state_epoch: number;
  release_id: string;
  agent_id: string;
  kind: string;
  allowed_actions?: string[];
  bundle_count: number;
  status: "PENDING" | "CLAIMED" | "RUNNING" | "SUCCEEDED" | "FAILED" | "CANCELLED" | string;
  lease_until_utc: string;
  attempt_count: number;
  result_summary: Record<string, unknown> | null;
  last_error: string;
  created_utc: string;
  updated_utc: string;
  completed_utc: string;
}

export interface AgentWebhookDelivery {
  id: string;
  state_epoch: number;
  release_id: string;
  agent_id: string;
  directive_id: string;
  event_type: string;
  target_url: string;
  status: string;
  attempt_count: number;
  next_retry_utc: string;
  delivered_utc: string;
  last_http_status: number;
  last_error: string;
  created_utc: string;
  updated_utc: string;
}

export interface AgentDirectivesResponse {
  directives: AgentDirective[];
  webhooks: AgentWebhookDelivery[];
}

export type LegacyDisposition =
  | "HANDOVER"
  | "BACKUP_THEN_HANDOVER"
  | "DESTROY"
  | "ARCHIVE_LOCAL";

export type LegacyExecutorTarget = "HUMAN" | "AGENT" | "BOTH";

export type LegacySensitivity = "STANDARD" | "HIGH_SECRET_NO_CLOUD_LLM";

export type LegacyActionKind =
  | "handover_package"
  | "media_export"
  | "web_backup_snapshot"
  | "local_cleanup"
  | "agent_cli_task";

export interface LegacyAction {
  id: string;
  kind: LegacyActionKind;
  priority?: number;
  description?: string;
  params?: Record<string, unknown>;
}

export interface LegacyBankAccount {
  institution: string;
  last4: string;
  location_note: string;
  secret_hint: string;
}

export interface LegacyMembershipItem {
  service: string;
  account_hint: string;
  cancel_auto_renew: boolean;
  notes: string;
}

export interface LegacyMediaLocation {
  label: string;
  location: string;
  notes: string;
}

export interface LegacyPayload {
  schema: "afterglow.legacy_payload.v1";
  category: VaultCategory;
  title: string;
  disposition: LegacyDisposition;
  executor_target: LegacyExecutorTarget;
  sensitivity: LegacySensitivity;
  summary_for_agent?: string;
  actions?: LegacyAction[];
  sensitive_fields?: {
    bank_accounts?: LegacyBankAccount[];
    memberships?: LegacyMembershipItem[];
    media_locations?: LegacyMediaLocation[];
    cleanup_notes?: string;
    general_notes?: string;
    [key: string]: unknown;
  };
}

export type PulseStatus =
  | "UNINITIALIZED"
  | "ACTIVE"
  | "WARNING"
  | "GRACE"
  | "VERIFICATION"
  | "OBJECTION_WINDOW"
  | "REVIEW_REQUIRED"
  | "RELEASING"
  | "RELEASE_SUBMITTED"
  | "PAUSED_ANOMALY";

export interface PulseState {
  status: PulseStatus;
  state_epoch: number;
  verification_round: number;
  deployment_mode?: DeploymentMode;
  runtime_profile?: RuntimeProfile;
  heartbeat_interval_sec: number;
  warning_duration_sec: number;
  grace_duration_sec: number;
  verification_timeout_sec: number;
  objection_duration_sec: number;
  max_passive_streak_sec: number;
  max_tick_gap_sec: number;
  max_clock_jump_sec: number;
  provider_outage_pause_sec: number;
  required_witness_quorum: number;
  allow_no_witness_release: boolean;
  last_alive_utc: string;
  last_active_checkin_utc: string;
  stage_entered_utc: string;
  stage_notified_utc: string;
  last_observed_utc: string;
  emergency_bundle_revision: number;
  anomaly_reason: string;
  notification_seq: number;
  last_alive_source: string;
  snooze_until_utc?: string;
  snooze_reason?: string;
}

export interface EvidenceDimension {
  key: string;
  label: string;
  score: number;
  max_score: number;
  status: "STRONG" | "MODERATE" | "WEAK";
  summary: string;
}

export interface EvidenceStrengthReport {
  score: number;
  level: "LOW" | "MEDIUM" | "HIGH";
  level_label: string;
  mode: "SOLO" | "WITNESS";
  solo_mode: boolean;
  active_passive_tokens: number;
  distinct_source_kinds: string[];
  recent_heartbeat_count: number;
  enabled_notify_channels: number;
  verified_notify_channels: number;
  active_witness_count: number;
  passkey_count: number;
  dimensions: EvidenceDimension[];
  recommendations: string[];
}

export interface PulseOverview {
  pulse: PulseState;
  solo_mode?: boolean;
  evidence_strength?: EvidenceStrengthReport;
  server_time_utc: string;
  external_anchor_enabled: boolean;
  external_anchor_count: number;
  active_witness_count: number;
  active_recipient_count: number;
  active_vault_item_count: number;
  public_post_count?: number;
  published_public_post_count?: number;
  enabled_notify_channel_count?: number;
  active_executor_agent_count?: number;
  current_round_confirmed: number;
  current_round_vetoed: number;
  debug_mode: boolean;
  clock_offset_sec?: number;
}

export interface PolicyInput {
  deployment_mode?: DeploymentMode;
  heartbeat_interval_sec: number;
  warning_duration_sec: number;
  grace_duration_sec: number;
  verification_timeout_sec: number;
  objection_duration_sec: number;
  max_passive_streak_sec: number;
  required_witness_quorum: number;
  confirm_no_witness_risk: boolean;
  solo_mode?: boolean;
  max_tick_gap_sec: number;
  max_clock_jump_sec: number;
  provider_outage_pause_sec: number;
}

export type PassiveSourceKind =
  | "IOS_SHORTCUT"
  | "ANDROID_AUTO"
  | "MAC_DAEMON"
  | "WINDOWS_DAEMON"
  | "GITHUB_ACTIVITY"
  | "RSS_FEED"
  | "BILIBILI_PUBLIC"
  | "CUSTOM";

export interface PassiveToken {
  id: string;
  label: string;
  source_kind?: PassiveSourceKind | string;
  agent_id?: string;
  expires_utc: string;
  last_used_utc: string;
  last_ip_masked: string;
  revoked_utc: string;
  created_utc: string;
}

export type NotifyChannelKind =
  | "BARK"
  | "WECOM"
  | "FEISHU"
  | "DINGTALK"
  | "SERVERCHAN"
  | "PUSHPLUS"
  | "SMS_VOICE_WEBHOOK"
  | "CUSTOM_WEBHOOK";

export type NotifyStageFilter = "ALL" | "WARNING" | "GRACE" | "URGENT";

export interface NotificationChannel {
  id: string;
  label: string;
  kind: NotifyChannelKind;
  stage_filter: NotifyStageFilter;
  target_masked: string;
  has_secret: boolean;
  extra_config: Record<string, unknown>;
  enabled: boolean;
  last_tested_utc: string;
  last_status: string;
  last_error: string;
  created_utc: string;
  updated_utc: string;
}

export interface NotificationDelivery {
  id: string;
  state_epoch: number;
  stage: string;
  channel_id: string;
  channel_label?: string;
  kind: string;
  title: string;
  priority: string;
  status: string;
  attempt_count: number;
  next_retry_utc: string;
  delivered_utc: string;
  last_http_status: number;
  last_error: string;
  created_utc: string;
  updated_utc: string;
}

export interface PublicLegacyPost {
  id: string;
  slug: string;
  title: string;
  author_display_name: string;
  content_markdown: string;
  tags: string[];
  publish_on_release: boolean;
  status: "DRAFT" | "SCHEDULED" | "PUBLISHED" | "REVOKED";
  published_release_id: string;
  published_utc: string;
  owner_signature_b64url: string;
  external_urls?: string[];
  created_utc: string;
  updated_utc: string;
}

export type PublishTargetKind = "GITHUB_GIST" | "TELEGRAPH" | "CUSTOM_WEBHOOK";

export interface PublicPublishTarget {
  id: string;
  label: string;
  kind: PublishTargetKind;
  endpoint_url: string;
  target_masked: string;
  has_token: boolean;
  config: Record<string, unknown>;
  enabled: boolean;
  last_tested_utc: string;
  last_status: string;
  last_error: string;
  created_utc: string;
  updated_utc: string;
}

export interface PublicPublishJob {
  id: string;
  state_epoch: number;
  release_id: string;
  post_id: string;
  post_slug?: string;
  post_title?: string;
  target_id: string;
  target_label?: string;
  target_kind?: string;
  status: string;
  attempt_count: number;
  next_retry_utc: string;
  external_url: string;
  published_utc: string;
  last_error: string;
  created_utc: string;
  updated_utc: string;
}

export interface PublicReleaseSimulationResult {
  dry_run: boolean;
  release_id: string;
  memorial_index_path: string;
  memorial_feed_path: string;
  published_post_count: number;
  external_jobs_queued: number;
  external_jobs_run: number;
  posts: PublicLegacyPost[];
  jobs: PublicPublishJob[];
}

export interface Recipient {
  id: string;
  label: string;
  email: string;
  recipient_kind?: "HUMAN" | "AGENT";
  claim_key_id: string;
  wrapped_claim_key_owner_json: string;
  card_printed_utc: string;
  decryptor_verified_utc: string;
  handoff?: { item_count: number; confirmed: boolean; mock_mail: boolean };
  status: "ACTIVE" | "REVOKED";
  created_utc: string;
  updated_utc: string;
}

export type VaultCategory =
  | "letter"
  | "accounts"
  | "instructions"
  | "attachment_bundle"
  | "asset_finance"
  | "membership_accounts"
  | "memories_media"
  | "cleanup_directive";

export interface VaultItem {
  id: string;
  category: VaultCategory;
  title_label: string;
  ownership_mode?: "RECIPIENTS" | "SELF_ONLY";
  item_version: number;
  schema_version: string;
  crypto_suite: string;
  payload: EncryptedPayload;
  wrapped_dek_owner: KeyWrapEnvelope;
  grants: Array<{
    bundle_id: string;
    recipient_id: string;
    delivery_mode: string;
    manifest: SignedBundle["manifest"];
    owner_signature_b64url: string;
  }>;
  created_utc: string;
  updated_utc: string;
}

export type VaultSummary = Pick<VaultItem, "id" | "category" | "title_label" | "ownership_mode" | "item_version" | "created_utc" | "updated_utc"> & {
  grants: Array<{ recipient_id: string }>;
};

export type OwnerEnvelope = Pick<VaultItem, "id" | "item_version" | "payload" | "wrapped_dek_owner">;

export interface Witness {
  id: string;
  display_name: string;
  email: string;
  status: "ACTIVE" | "REVOKED";
  failed_attempts: number;
  locked_until_utc: string;
  last_contact_verified_utc: string;
  created_utc: string;
}

export interface ChecklistItem {
  key: string;
  title: string;
  provider: string;
  status: "NOT_STARTED" | "IN_PROGRESS" | "CONFIGURED" | "NOT_APPLICABLE";
  notes: string;
  last_reviewed_utc: string;
  updated_utc: string;
}

export interface Anchor {
  id: string;
  label: string;
  kind: "VPS_WATCHDOG" | "FREE_EDGE" | "OBJECT_STORAGE" | "LOCAL_MOCK";
  endpoint_url: string;
  last_synced_epoch: number;
  last_synced_audit_seq: number;
  last_synced_revision: number;
  last_sync_utc: string;
  last_error: string;
  enabled: boolean;
  created_utc: string;
}

export interface HealthReport {
  id: string;
  checked_utc: string;
  overall_status: "HEALTHY" | "DEGRADED" | "CRITICAL";
  items: Array<{ key: string; label: string; status: "OK" | "WARN" | "FAIL"; details: string }>;
}

export interface HandoffSummary {
  mock_mail: boolean;
  debug_mailbox: boolean;
  people: number;
  assigned: number;
  cards: number;
  confirmed: number;
  accepted_channels: number;
}

export interface Rehearsal {
  id: string;
  recipient_id: string;
  recipient_label: string;
  target_email: string;
  bundle_id: string;
  /** Legacy lifecycle flag. SENT alone is not an SMTP receipt. */
  status: "SENT" | "CONFIRMED" | "FAILED";
  delivery_status: string;
  next_retry_utc?: string;
  mock: boolean;
  current_recipient: boolean;
  can_confirm: boolean;
  created_utc: string;
  confirmed_utc: string;
}

export interface AuditData {
  chain_valid: boolean;
  chain_max_seq: number;
  chain_head_hash: string;
  events: Array<{
    seq: number;
    state_epoch: number;
    event_type: string;
    actor_type: string;
    actor_id: string;
    payload_canonical_json: string;
    prev_hash_b64url: string;
    event_hash_b64url: string;
    created_utc: string;
  }>;
}

export interface OutboxItem {
  id: string;
  state_epoch: number;
  release_id: string;
  bundle_id: string;
  item_id: string;
  item_version: number;
  recipient_id: string;
  kind: string;
  channel_id: string;
  target_email: string;
  rfc_message_id: string;
  subject: string;
  attachment_name: string;
  status: string;
  provider_message_id: string;
  attempt_count: number;
  next_retry_utc: string;
  accepted_utc: string;
  last_error: string;
  created_utc: string;
  updated_utc: string;
}

export interface DebugMail {
  id: string;
  outbox_id: string;
  rfc_message_id: string;
  provider_message_id: string;
  to_email: string;
  subject: string;
  body_text: string;
  attachment_name: string;
  attachment_json: string;
  received_utc: string;
}

export interface EmergencyArchive {
  exported_utc: string;
  emergency_bundle_revision: number;
  offline_decryptor_sha256: string;
  warning: string;
  bundles: Array<{
    bundle_id: string;
    item_id: string;
    item_version: number;
    recipient_label: string;
    recipient_email: string;
    signed_bundle: SignedBundle;
  }>;
}
