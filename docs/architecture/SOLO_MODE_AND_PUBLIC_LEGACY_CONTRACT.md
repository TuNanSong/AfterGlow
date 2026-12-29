# Afterglow Solo Mode, Evidence Strength, China Ladder Notifications & Public Legacy Contract

## 1. Design Principles & Security Boundaries
1. **Honest Zero-Knowledge Isolation**:
   - Private vault entries (`vault_items`) — whether assigned to recipients (`ownership_mode = 'RECIPIENTS'`) or kept as encrypted self-only notes (`ownership_mode = 'SELF_ONLY'`) — remain 100% browser-encrypted AES-256-GCM. The server never sees plaintext.
   - Public post-mortem entries (`public_legacy_posts`) MUST be rendered and pushed in plaintext when triggered. Therefore they are stored in a dedicated, explicitly labeled table (`public_legacy_posts`), strictly separated from `vault_items` so the zero-knowledge guarantee of the private vault is never weakened or misrepresented.
2. **Solo Mode (0-Witness Native Support)**:
   - Witnesses are optional. Users can initialize or switch into **独居模式（Solo Mode）** (`required_witness_quorum = 0`, `allow_no_witness_release = 1`) without encountering scary red health-check failures.
   - Protection against false triggers relies on **多源无感设备保活 + 大陆阶梯式强触达通知 + 冷静期与异议窗口** rather than social-media scraping.
   - Existing strict API contract (`required_witness_quorum == 0 && !confirm_no_witness_risk && !solo_mode -> ErrNoWitnessRiskUnverified`) remains intact for backward compatibility.
3. **No Secret Leakage to Third-Party Push Relays**:
   - Third-party notification providers (Bark, WeCom, Feishu, DingTalk, ServerChan, PushPlus, SMS/Voice Webhook, Custom Webhook) MUST NEVER receive raw `quick_checkin_token` secrets. Alerts direct the owner to log in or use Passkey one-tap biometric check-in.
   - Stored channel secrets/tokens and publish target access tokens are masked (`target_masked`, `has_secret`) on all list APIs and never returned in plaintext after creation.
4. **SSRF & XSS Hardening**:
   - All outbound HTTP calls (notification channels & external publishers) use dial-time IP validation rejecting non-public, private, loopback, link-local, CGNAT, metadata, and NAT64 (`64:ff9b::/96`, `64:ff9b:1::/48`) addresses in production, disable HTTP redirects, ignore ambient proxies (`Proxy: nil`), and cap response body reads.
   - Built-in public memorial pages (`GET /memorial`, `GET /p/{slug}`, `GET /memorial/feed.xml`) escape all user content before Markdown rendering (no raw HTML passthrough), enforce strict CSP, and return `404` for any post not in `PUBLISHED` state.

## 2. Vault 3-Way Ownership Model
- **留给指定人 (`vault_items`, `ownership_mode = 'RECIPIENTS'`)**: Browser-encrypted AES-256-GCM + per-recipient ClaimKey wrapped DEK + Owner Ed25519 signature.
- **仅自己封存 / 备忘 (`vault_items`, `ownership_mode = 'SELF_ONLY'`)**: Browser-encrypted AES-256-GCM + `wrapped_dek_owner` only (`grants = []`). Server verifies payload nonce/ciphertext/AAD/SHA-256 and `wrapped_dek_owner` envelope validity.
- **触发后公开发布 (`public_legacy_posts`)**: Stored separately in plaintext Markdown, strictly invisible (`404`) before release, atomically flipped from `SCHEDULED` to `PUBLISHED` when the state machine enters `RELEASING` (or via Debug Simulation in Debug Mode).

## 3. Multi-Dimensional Survival Evidence Strength (`LOW` / `MEDIUM` / `HIGH`)
Computed dynamically from live configuration and recent signals (0–100 score):
- **Passive Multi-Source Heartbeat (max 35 pts)**:
  - Active passive tokens with source kinds (`IOS_SHORTCUT`, `ANDROID_AUTO`, `MAC_DAEMON`, `WINDOWS_DAEMON`, `GITHUB_ACTIVITY`, `RSS_FEED`, `BILIBILI_PUBLIC`, `CUSTOM`) or active Agent Companion.
  - Extra credit for ≥ 2 distinct device/activity sources and recent heartbeat activity within 14 days.
- **Strong Reachability Ladder (max 35 pts)**:
  - Enabled China instant push channels (`BARK`, `WECOM`, `FEISHU`, `DINGTALK`, `SERVERCHAN`, `PUSHPLUS`, `SMS_VOICE_WEBHOOK`, `CUSTOM_WEBHOOK`).
  - Bonus for ≥ 2 independent push channels and verified successful test delivery (`last_status = 'OK'`), plus real SMTP / SMS-Voice escalation.
- **Safety Barriers & Anti-False-Trigger Guards (max 30 pts, advisory confidence indicator)**:
  - Warning + Grace + Objection total buffer ≥ 7 days.
  - Witness quorum satisfied (in `WITNESS` mode) OR Solo Mode enhanced with Passkey / External Anchor. (Hard release gates remain the delivery-gated Warning + Grace + Objection countdowns and monotonic clock / anti-rollback invariants; Solo Mode explicitly permits 0-witness operation without blocking on external VPS anchors.)
- **Rating**:
  - `HIGH`: score ≥ 75
  - `MEDIUM`: 40 ≤ score < 75
  - `LOW`: score < 40

## 4. China Ladder Notification Channels
Supported `kind` values:
- `BARK`: Device key (`https://api.day.app/{key}`) or self-hosted HTTPS URL; JSON POST with `title`, `body`, `group: "Afterglow"`, `level: "timeSensitive"` / `"critical"`. Checks `code == 200`.
- `WECOM`: WeCom group robot key or full webhook URL; `msgtype: "text"`. Checks `errcode == 0`.
- `FEISHU`: Feishu bot key or full webhook URL; `msg_type: "text"`, optional HMAC-SHA256 `timestamp` + `sign`. Checks `code == 0` / `StatusCode == 0`.
- `DINGTALK`: DingTalk bot `access_token` or full URL; `msgtype: "text"`, optional HMAC-SHA256 `timestamp` + `sign` query params. Checks `errcode == 0`.
- `SERVERCHAN`: ServerChan Turbo / ³ (`sctp{uid}t...` -> `https://{uid}.push.ft07.com/send/{key}.send`, `SCT...` -> `https://sctapi.ftqq.com/{key}.send`). Checks `code == 0`.
- `PUSHPLUS`: `https://www.pushplus.plus/send` with `token`, `title`, `content`, `template: "txt"`, optional `topic`. Checks `code == 200`.
- `SMS_VOICE_WEBHOOK`: Custom HTTPS endpoint for Aliyun/Tencent SMS or Voice call bridge, signed with `X-Afterglow-Signature-256`.
- `CUSTOM_WEBHOOK`: Generic HTTPS webhook with structured JSON payload and optional `X-Afterglow-Signature-256`.

Stage filtering (`stage_filter`): `ALL`, `WARNING`, `GRACE`, `URGENT`.
Delivery-gated countdown integration: On every transition into `WARNING` or `GRACE` (and on downtime stage resets), `pulse_state.stage_notified_utc` is atomically cleared. When a current-stage `WARNING` or `GRACE` notification is successfully accepted by SMTP or an enabled push channel, `pulse_state.stage_notified_utc` is recorded if still empty for the current stage, ensuring each stage has an independent delivery-gated countdown.

## 5. Public Memorial & External Auto-Publish
- **Built-in Public Memorial Routes** (no auth required, rate-limited):
  - `GET /memorial` — Server-rendered warm-ivory Cyber Memorial index page (returns 404/empty notice if no posts are `PUBLISHED`).
  - `GET /p/{slug}` — Individual published legacy letter (strictly `404` if not `PUBLISHED`).
  - `GET /memorial/feed.xml` — Valid Atom 1.0 XML feed of `PUBLISHED` posts.
  - `GET /api/v1/public/memorial` & `GET /api/v1/public/memorial/{slug}` — Public JSON read endpoints.
- **External Auto-Publish Targets** (`public_publish_targets` + leased `public_publish_jobs`):
  - `GITHUB_GIST`: `POST https://api.github.com/gists` (configurable `api_base_url` in debug/test), saves returned `html_url`.
  - `TELEGRAPH`: `POST https://api.telegra.ph/createPage`, converts Markdown paragraphs/headings into Telegraph Node array, saves `result.url`.
  - `CUSTOM_WEBHOOK`: `POST` JSON payload with post title, slug, markdown, published timestamp, and HMAC-SHA256 signature.
- **Debug Simulation**:
  - `POST /api/v1/debug/simulate-public-release` (strictly `DebugMode == true`, authenticated Owner only): supports `dry_run: true` (preview) or `dry_run: false` (immediately publishes `SCHEDULED` posts in debug mode, runs external publish jobs, and returns live `/memorial` & `/p/{slug}` URLs without irreversibly locking the state machine).
