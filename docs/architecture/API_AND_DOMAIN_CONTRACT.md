# Afterglow 域模型、业务闭环验证与前后端 API 契约（API_AND_DOMAIN_CONTRACT.md）

> 本文保留最初的架构设计。0.3.4 的实际行为以本节、`backend/internal/server/server.go` 与契约测试为准。数据库当前为 schema 10。

> **协作边界**：
> - **后端（Go + SQLite）**：负责状态机不变量、停机与时钟跳变保护、事务一致性、Ed25519 签名与密文 Schema 校验、审计链与外部抗回滚锚点、At-Least-Once 持久化 Outbox、见证人独立令牌限流与安全隔离演练。
> - **前端（React + TypeScript + Tailwind + shadcn/ui）**：负责高信任感视觉界面、浏览器端 Web Crypto 加密/Ed25519 签名/解密、严格 CSP 防 XSS（严禁 `innerHTML`）、可打印纸质应急卡（含 QR + Crockford Base32 校验码）以及离线 HTML 解密器。

---

## 0.3.4 网站与服务端

0.3.4 延用 0.3.3 接口。私信试读、称呼核对和选句修改只读取本机草稿与已有的联系人资料，不生成新的交付记录。

| 界面 | 请求或入口 | 服务端行为 |
| --- | --- | --- |
| 拆开样信 | `GET /practice` 或 `/practice.html` | 仅返回静态资源。演示信件、答案、密钥均在浏览器临时生成，不请求业务 API。 |
| 信匣筛选 | 摘要载入后在浏览器本地筛选 | 条件只用于当前解锁期间的视图，不写入网址。分类与接收人可以组合，匹配多位接收人的内容只计入结果一次。 |
| 纸卡收好 | `PATCH /api/v1/recipients/{id}` | 新版确认附上 `expected_claim_key_id`。服务端在事务内比对，卡号不符返回 409 与 `RECIPIENT_CARD_CHANGED`。收到 `updated: true` 后刷新接收人状态。查看、打印和下载均不提交确认。 |
| 接收人通讯录 | `GET /api/v1/recipients?handoff=1` | 仅在请求交接进度时，为有效接收人增加 `handoff`。字段为 `item_count`、`confirmed`、`mock_mail`。仅计入当前版本的有效授权。亲友需有在用信件、本卡、本邮箱和近 365 天已核对的非模拟演练。仅看名单无需加载信件列表。无参数响应不变。 |
| 公开遗言 | `POST /api/v1/public-posts`、`PUT /api/v1/public-posts/{id}` | 网站新文章默认 `status=DRAFT`、`publish_on_release=false`。已安排文章再次编辑保留原公开时机。两种状态均为明文。 |
| 首页清单 | `GET /api/v1/health/handoff` | 仅登录可见。人数来自有效亲友，交接覆盖按有当前授权的亲友去重。纸卡记录只表示导出，模拟邮件不计有效演练。 |
| 信匣与移除接收人前的核对 | `GET /api/v1/vault/items?view=summary` | 单次数据库快照返回条目元数据与授权收信人 ID，不返回密文、密钥封装或签名包。无参数时保留旧版完整响应。 |
| 阅读、编辑、复制、重新加密 | `GET /api/v1/vault/items/{id}` | 登录后单独返回该条目的本人密钥封装和密文。网站提交 `If-Match: "7"` 一类带引号版本。版本不符返回 409，已移除返回 404。切换信件、锁定或离开时取消旧阅读。 |
| 保存与移除 | `PUT /api/v1/vault/items/{id}`、`DELETE /api/v1/vault/items/{id}` | 新版本须连续。删除使用同样的版本条件，冲突返回 409 `VAULT_ITEM_CHANGED`。后端兼容未提供条件的旧客户端。 |
| 两处接收人表单 | `POST /api/v1/recipients`、`PATCH /api/v1/recipients/{id}` | 称呼去除首尾空白后，UTF-8 长度最多 256 字节。网页在生成纸卡前检查，服务端超限返回 400 和 `RECIPIENT_LABEL_TOO_LONG`。未传称呼的标记和更新不受影响。 |
| 常规与周期 | `PUT /api/v1/pulse/policy` | 单位只用于输入与展示。提交整数秒，切换单位本身不改变草稿秒数。不足最小时长或未确认无人见证的风险时不能保存。 |
| 移除收信人 | `DELETE /api/v1/recipients/{id}` | 默认先由网页重新加密共享原件，专属原件转仅自己。明确要求删除时提交 `{"delete_solo_items":[{"id":"item-1","item_version":7}]}`。服务端在同一事务核对专属授权及版本，软删除勾选的原件并停用收信人。仍有关联、版本不符或状态变化均拒绝。前序逐件重封装为单独提交，异常时需及时刷新核对。 |
| 发出演练 | `POST /api/v1/rehearsals` | 校验签名、接收人、卡、邮件模式及预期邮箱。网页要求真实发送前明确同意，单独发演练包，交付计时不变。返回排队不表示已收到。 |
| 演练进度与核对 | `GET /api/v1/rehearsals`、`POST /api/v1/rehearsals/{id}/confirm` | 列表不显示正确暗号。服务商已受理、接收资料仍匹配且允许核对时方可提交亲友回报的暗号。模拟结果单列。 |
| 模拟练习附件 | `GET /api/v1/rehearsals/{id}/sample` | 仅本机调试与模拟邮箱同时启用时可在登录态下载当前演练附件。正式环境返回 404。 |
| 启停外部平台 | `PATCH /api/v1/publish-targets/{id}` | 仅提交 `enabled`，要求近期复核。停用和取消未发、待重试任务同事务提交。保留已在途回执。停用期间禁止测试，有在途任务时拒绝重新启用，均返回 409。 |
| 发件记录 | `/settings?tab=security&section=outbox` | 区分排队、发送中、等待重试、服务商已受理、撤销、撤销时已在途及失败。已提交状态须继续逐条核对。 |
| 接收人拆信 | `GET /api/v1/vault/offline-decryptor` | 单文件读取器。用纸卡核验来源、解密单包或本人归档中匹配的包。整份归档包含其他收件资料，只交对应单包。 |

调试工作台新库写入禁用的 `afterglow-workbench-only-v1` 标记。拒绝用正式服务打开此类库，也拒绝调试程序接管旧的未标记文件。此项无新增表或列。

## 1. 核心数据模型（SQLite WAL Schema v1.1）

启用 `PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`。

### 1.1 Owner 与认证表（`owner_profile`）
- `id` (`CHECK (id = 1)`), `display_name`, `email`
- `login_password_hash`（独立登录密码的 Argon2id 哈希，**与 Vault 加密主密码解耦**）
- `vault_kdf_salt_b64url`, `vault_kdf_params_json`
- `wrapped_vault_kek_master_json`（由高熵 Vault 主密码派生 `MasterKEK` 包裹）
- `wrapped_vault_kek_recovery_json`（由 256-bit `RecoveryCode` 派生 `RecoveryKEK` 包裹）
- `recovery_auth_key_hash`（`RecoveryAuthKey` 的 Argon2id 哈希，服务端绝不接触原始 `RecoveryCode`）
- `owner_sign_pub_b64url`（Owner Ed25519 身份公钥，明文存库并印于所有纸质应急卡）
- `wrapped_sign_priv_owner_json`（Owner Ed25519 私钥，由 `Owner_Vault_KEK` 加密保管）
- `kill_switch_hash`（系统生成的高熵 `>= 128-bit` 紧急撤回码哈希）
- `created_at`, `updated_at`

### 1.2 核心状态机表（`pulse_state`）
- `id` (`CHECK (id = 1)`)
- `status`：`UNINITIALIZED | ACTIVE | WARNING | GRACE | VERIFICATION | OBJECTION_WINDOW | REVIEW_REQUIRED | RELEASING | RELEASE_SUBMITTED | PAUSED_ANOMALY`
- `state_epoch`（单调递增整数）
- `deployment_mode`：`DUAL_CORE | MAC_STANDALONE | CLOUD_ONLY`（默认 `DUAL_CORE`，存量库幂等迁移回填 `DUAL_CORE`；初始化 3 选 1，仅限 `ACTIVE` 态在治理页切换）
- `runtime_profile`：`SERVER_24X7 | DESKTOP_SLEEP_TOLERANT`（由 `deployment_mode` 确定性派生并用 `CHECK` 约束：`DUAL_CORE`/`CLOUD_ONLY` → `SERVER_24X7`；`MAC_STANDALONE` → `DESKTOP_SLEEP_TOLERANT`；存量库迁移回填 `SERVER_24X7`）
- `heartbeat_interval_sec`, `warning_duration_sec`, `grace_duration_sec`, `verification_timeout_sec`, `objection_duration_sec`
- `max_passive_streak_sec`（被动保活连续上限，默认 90 天 = `7776000`，推荐档位 30 / 60 / 90 天）
- `max_tick_gap_sec`（非 `ACTIVE` 缓冲期停机重置阈值，默认 `3600` 秒）
- `max_clock_jump_sec`（`ACTIVE` 态极端前跳异常熔断上限：`SERVER_24X7` 默认 `86400` 秒 / 24 小时；`DESKTOP_SLEEP_TOLERANT` 默认 `2592000` 秒 / 30 天，最大不超过 30 天）
- `provider_outage_pause_sec`（`WARNING`/`GRACE` 持续无法发出任何通知时暂停推进的保护阈值，默认 `172800` 秒 / 48 小时）
- `required_witness_quorum`（默认 `>= 1`，设为 0 须显式确认高风险或启用 Solo 独居模式）
- `allow_no_witness_release`（布尔，默认 `false`）
- `last_alive_utc`（最近任意合法保活时间）
- `last_active_checkin_utc`（最近一次**主动人工签到**时间，由 Web 登录签到、Passkey 生物识别签到、一次性快签与 Kill-Switch 刷新，用于 `max_passive_streak_sec` 校验）
- `stage_entered_utc`（进入当前阶段时间）
- `stage_notified_utc`（当前阶段至少 1 条关键通知被外部发信服务商或大陆推送通道实际接受的时间；每次进入新阶段及停机重置时必须清空，作为当前阶段 `WARNING`/`GRACE` 的真实倒计时起点）
- `last_observed_utc`（调度器永不回退的高水位墙钟，用于检测倒退与异常前跳/停机）
- `emergency_bundle_revision`（应急加密镜像递增版本号）
- `anomaly_reason`

### 1.3 零知识保险箱与签名交付表（A 类数据）
- `recipients`：`id`, `label`, `email`, `claim_key_id`, `wrapped_claim_key_owner_json`（可选由 Owner KEK 加密托管以便复用纸卡）, `card_printed_at`, `decryptor_verified_at`, `status`（`ACTIVE | REVOKED`）
- `vault_items`：`id`, `category`（`letter | accounts | instructions | attachment_bundle | asset_finance | membership_accounts | memories_media | cleanup_directive`）, `ownership_mode`（`RECIPIENTS | SELF_ONLY`）, `item_version`, `schema_version`, `crypto_suite`, `payload_nonce_b64url`, `payload_ciphertext_b64url`, `payload_aad_b64url`, `payload_sha256_b64url`, `wrapped_dek_owner_json`, `created_at`, `updated_at`
- `vault_item_grants`：`id`, `item_id`, `item_version`, `recipient_id`, `delivery_mode`（`claim_key_v1 | shamir_v1`）, `bundle_id`, `wrapped_dek_recipient_json`, `bundle_manifest_json`（Canonical JSON）, `owner_signature_b64url`（Owner Ed25519 签名，后端入库前验签！）, `status`（`ACTIVE | SUPERSEDED | REVOKED`）

### 1.4 见证人与分离令牌会话表
- `witnesses`：`id`, `display_name`, `email`, `passphrase_hash`（系统生成高熵核实码哈希）, `failed_attempts`, `locked_until_utc`, `status`（`ACTIVE | REVOKED`）
- `verification_tokens`：`id`, `state_epoch`, `witness_id`, `action_scope`（`VERIFY_STAGE | OBJECTION_VETO`）, `token_hash`, `expires_utc`, `consumed_utc`（一次性消费，防重放）
- `verification_votes`：`id`, `state_epoch`, `witness_id`, `decision`（`CONFIRMED | VETOED`）, `decided_utc`, `note`（进入 `REVIEW_REQUIRED` 时完整保留历史记录）

### 1.5 凭据、At-Least-Once 发件箱、审计、锚点与彩排表
- `channel_configs`（B 类能力令牌）：SMTP 凭据、告警 Webhook 配置、被动保活令牌（带 `token_hash`, `label`, `expires_utc`, `last_used_utc`, `last_ip_masked`, `revoked_utc`）。
- `outbox_deliveries`：
  - `id`, `idempotency_key` (`UNIQUE` = `SHA-256(state_epoch || kind || channel_id || target_id || item_id || item_version || notification_seq)`)
  - `state_epoch`, `release_id`, `bundle_id`, `kind`, `channel_id`, `target_email`, `rfc_message_id`（稳定去重 Message-ID）
  - `payload_json`, `status`（`PENDING | ACCEPTED_BY_PROVIDER | FAILED_RETRYING | DEAD_LETTER | CANCELLED`）
  - `provider_message_id`, `attempt_count`, `next_retry_utc`, `accepted_utc`, `last_error`
- `audit_events`：`seq`, `state_epoch`, `event_type`, `actor_type`, `actor_id`, `payload_canonical_json`, `prev_hash_b64url`, `event_hash_b64url`, `created_utc`
- `anchor_peers`：外部抗回滚锚点与加密应急镜像节点配置（支持自有付费 VPS / 独立存储 / 免费节点自由组合）
- `official_legacy_checklist`：Apple / Google / Bitwarden / 法定遗嘱线索配置体检状态
- `health_checks` & `rehearsal_runs`：周期体检结果与完全隔离的年度彩排记录

---

## 2. REST API 契约（`/api/v1`）

统一响应：`{"ok": true, "data": ...}` 或 `{"ok": false, "error": {"code": "...", "message": "..."}}`。  
管理端认证：`HttpOnly + Secure + SameSite=Strict` Cookie + `X-CSRF-Token` 双重校验，全站严格 CSP 头。

### 2.1 初始化与认证（防抢注与零知识恢复）
- `GET /api/v1/system/bootstrap`：返回是否已初始化、公开版本、`owner_sign_pub_b64url`（若已初始化）、官方离线解密器 SHA-256。
- `POST /api/v1/auth/setup`：**必须携带服务端首次启动生成并输出到本地日志的一次性 `bootstrap_token`**；提交独立 `login_password`、Vault KDF 参数、`wrapped_vault_kek_master_json`、`wrapped_vault_kek_recovery_json`、`recovery_auth_key_b64url`、`owner_sign_pub_b64url`、`wrapped_sign_priv_owner_json` 及高熵 `kill_switch_code`。
- `POST /api/v1/auth/login`：提交邮箱与独立 `login_password`，建立会话并返回加密后的 `wrapped_vault_kek_master_json` 与 `wrapped_sign_priv_owner_json`。
- `POST /api/v1/auth/logout`：销毁会话。
- `POST /api/v1/auth/recover/challenge` + `POST /api/v1/auth/recover/complete`：两步零知识自助恢复——前端仅提交由 `RecoveryCode` 派生的 `recovery_auth_key_b64url`（严格限流），获取 `wrapped_vault_kek_recovery_json` 在浏览器本地解包后，再上传新的 `login_password` 与新包裹的 `wrapped_vault_kek_master_json`；原始 `RecoveryCode` 绝不上网。

### 2.2 生命脉搏与状态机（Pulse）
- `GET /api/v1/pulse/status`：返回 10 态当前状态、`state_epoch`、`deployment_mode`、`runtime_profile`、`max_tick_gap_sec`、`max_clock_jump_sec`、`provider_outage_pause_sec`、`stage_entered_utc`、`stage_notified_utc`、`last_active_checkin_utc`、是否已配置外部抗回滚锚点等。
- `PUT /api/v1/pulse/policy`：仅在 `ACTIVE` 态允许修改策略参数（含 `deployment_mode` 切换并原子派生 `runtime_profile` 与应用画像默认 `max_tick_gap_sec`/`max_clock_jump_sec`，同时记录审计事件）；将 `required_witness_quorum` 设为 `0` 时必须显式传入 `confirm_no_witness_risk: true` 或 `solo_mode: true`。
- `POST /api/v1/pulse/checkin`：Owner 主动签到（更新 `last_alive_utc` 与 `last_active_checkin_utc`，若处于非终态预警/核实/异议/争议态则安全复位至 `ACTIVE` 并递增 `state_epoch`）。
- `POST /api/v1/pulse/quick-checkin`（公开限流端点）：邮件一次性快签链接指向前端页面 `#token=...`，真人点击按钮后由前端发起 `POST` 消费令牌（`GET` 绝不改状态），同步刷新 `last_alive_utc` 与 `last_active_checkin_utc`。
- `POST /api/v1/pulse/kill-switch`（公开强限流端点）：高熵紧急撤回码一键复位至 `ACTIVE` 并刷新 `last_active_checkin_utc`。
- `POST /api/v1/pulse/passive-checkin`（Bearer 只读限权 Token）：**硬性校验 `status == ACTIVE`（非 `ACTIVE` 态一律返回错误且绝不更新任何保活时间戳）**，并受 `max_passive_streak_sec` 上限约束，超限返回 `ACTIVE_CHECKIN_REQUIRED` 并触发提醒。
- `POST /api/v1/pulse/anomaly-resolve`：Owner 验密确认已排查时钟/回滚/发信异常后复位 `ACTIVE`。
- `POST /api/v1/pulse/review-resolve`：处理 `REVIEW_REQUIRED` 争议状态（Owner 签到解除，或按人工核实协议记录审理结果）。

### 2.3 接收人、零知识保险箱与应急包
- `GET / POST / PATCH / DELETE /api/v1/recipients`：管理接收人、纸质卡指纹、`decryptor_verified_at`；撤销接收人时强制校验该接收人关联条目是否已完成新 `DEK` 重加密，并自动 `CANCELLED` 未发送的旧 Outbox 任务。
- `GET / POST / PUT / DELETE /api/v1/vault/items`：后端严格校验密文 Schema、Base64URL 编码、nonce 长度、SHA-256 及 **Owner Ed25519 签名合法性**，验签通过才允许入库并递增 `emergency_bundle_revision`。
- `GET /api/v1/vault/emergency-archive`：导出最新版本的完整签名加密应急包归档（供同步至独立非受益运行域或离线冷备）。
- `GET /api/v1/vault/offline-decryptor`：下载零外链单文件 `afterglow-decrypt.html` 及对应 SHA-256。

### 2.4 见证人与分离核实端点
- `GET / POST / DELETE /api/v1/witnesses`：管理见证人列表与系统生成的高熵核实码哈希。
- `POST /api/v1/verify/inspect`（公开限流端点，通过 POST body 传 `token`，避免令牌进入 URL Query / Access Log / `Referer`）：返回脱敏后的核实上下文与允许的 `action_scope`。
- `POST /api/v1/verify/submit`（公开强限流 + 锁定端点）：提交 `{ "token": "...", "passphrase": "...", "decision": "CONFIRMED" | "VETOED", "note": "..." }`，消费一次性令牌并写入不可变审计链。

### 2.5 外部锚点、健康巡检、官方清单与年度彩排
- `GET / PUT /api/v1/checklist/official`：官方数字遗产配置体检清单。
- `GET / POST / DELETE /api/v1/anchors`：配置外部抗回滚锚点与加密应急镜像节点（支持自有付费 VPS Watchdog / 独立存储），并提供 `POST /api/v1/anchors/sync` 手动触发对账测试。
- `GET / POST /api/v1/health/run`：查看与触发周期健康巡检。
- `GET / POST /api/v1/rehearsals` 与 `POST /api/v1/rehearsals/:id/confirm`：发起与核验年度真实彩排（完全独立数据表）。
- `GET /api/v1/audit/events` 与 `GET /api/v1/outbox`：查看审计链校验状态与发件箱投递明细。

---

## 3. Phase 1 测试先行研发顺序（强制执行）

后端开发严格按以下 5 个里程碑顺序落地，每一阶段必须全绿测试后才能进入下一阶段：

1. **M1 · 密码学 Golden Test Vectors & 离线 HTML 解密器**：固化 Go 与浏览器 Web Crypto 互通的加密、HKDF、Crockford Base32+CRC16、Ed25519 签验、伪造包拦截测试向量，以及零外链离线 HTML 解密器原型。
2. **M2 · 状态机引擎与故障注入测试**：覆盖全部 10 态合法/非法跳转属性测试（Property-Based Tests）、各非终态停机 30 天测试、墙钟前跳/后退测试、外部锚点回滚检测测试、SMTP 持续失败阻断推进测试、单人恶意否决进 `REVIEW_REQUIRED` 测试与 `Max Passive Streak` 拦截测试。
3. **M3 · At-Least-Once Outbox 与版本撤销测试**：基于本地 Mock SMTP 模拟“接受后断网重试产生重复投递、稳定 Message-ID、高频催签不误去重、撤销接收人自动取消旧 Outbox 任务”。
4. **M4 · 完整 Go + SQLite REST API & Bootstrap/鉴权/限流**：落地全部 `/api/v1` 接口、独立登录与零知识恢复、见证人防泄露令牌、官方清单、体检与隔离彩排，并打通端到端集成测试。
5. **M5 · 移交前端给 TRAE CLI（Kimi）并严格审校**：提供已验证的 Go 后端二进制 + Mock SMTP 开发模式 + Golden Vectors，由 TRAE CLI 按本契约与设计规范实现高颜值 React 前端，随后由主架构师逐项做安全（CSP/XSS/密钥不泄露）、密码学互通与端到端验收。
