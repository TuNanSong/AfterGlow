# Afterglow 状态机不变量、外部抗回滚锚点、投递语义与恢复演练规范（STATE_MACHINE_AND_RECOVERY.md）

> **文档状态**：Phase 0 架构基线 **v1.1**（已修补阶段中途停机、时钟前跳、单机哈希链局限、至少一次投递及恶意否决死锁反例）

---

## 1. 核心状态机定义（10 态完整模型）

```mermaid
stateDiagram-v2
    [*] --> UNINITIALIZED: "首次启动（需本地 Bootstrap Token）"
    UNINITIALIZED --> ACTIVE: "完成主密钥、Ed25519 密钥与恢复码确认"

    ACTIVE --> ACTIVE: "Owner 主动保活 / 受限被动保活（受 Max Passive Streak 约束）"
    ACTIVE --> WARNING: "在线连续运行满 heartbeat_interval"

    WARNING --> ACTIVE: "Owner 任一合法签到或撤回"
    WARNING --> GRACE: "至少 1 条 Owner 预警已被 Provider 接受 且 完整在线满 warning_duration"

    GRACE --> ACTIVE: "Owner 撤回（Web / 快签 / Kill-Switch）"
    GRACE --> VERIFICATION: "至少 1 条冷静期通知被接受 且 完整在线满 grace_duration（默认启用见证人）"
    GRACE --> OBJECTION_WINDOW: "显式关闭见证人的高风险模式 且 冷静期满"

    VERIFICATION --> ACTIVE: "仅 Owner 本人合法签到或撤回"
    VERIFICATION --> REVIEW_REQUIRED: "任意见证人提交有效否决(Veto)（保留全部历史投票，不复位 ACTIVE）"
    VERIFICATION --> OBJECTION_WINDOW: "达到 M-of-N 见证人有效确认"

    OBJECTION_WINDOW --> ACTIVE: "仅 Owner 本人合法签到或撤回"
    OBJECTION_WINDOW --> REVIEW_REQUIRED: "任意见证人提交有效异议否决"
    OBJECTION_WINDOW --> RELEASING: "完整在线满 objection_duration 且无否决"

    REVIEW_REQUIRED --> ACTIVE: "Owner 合法签到解除争议"
    REVIEW_REQUIRED --> OBJECTION_WINDOW: "按人工核实协议解除单人恶意否决（需多数确认/非受益执行人介入）"

    RELEASING --> RELEASE_SUBMITTED: "所有待投递任务均已被 Provider 接受或转入人工介入"

    ACTIVE --> PAUSED_ANOMALY: "时钟倒退 / 异常前跳 / 外部锚点回滚 / 持续无法发信"
    WARNING --> PAUSED_ANOMALY: "时钟/锚点/发信故障"
    GRACE --> PAUSED_ANOMALY: "时钟/锚点/发信故障"
    VERIFICATION --> PAUSED_ANOMALY: "时钟/锚点/发信故障"
    OBJECTION_WINDOW --> PAUSED_ANOMALY: "时钟/锚点/发信故障"
    PAUSED_ANOMALY --> ACTIVE: "Owner 人工核查验密恢复"
    PAUSED_ANOMALY --> REVIEW_REQUIRED: "长期异常且 Owner 失联超人工介入阈值（转非受益执行人核实）"
```

---

## 2. 强制状态机不变量（后端事务 + 属性测试锁定）

1. **禁止跳级（No State Skipping）**：任何非终态绝不可跳过中间阶段直接进入 `RELEASING`。即便机器长期关机（例如在 `DESKTOP_SLEEP_TOLERANT` 画像下 29 天未开机），唤醒后最多单步进入 `WARNING` 并完整走完后续缓冲期（若超过 `max_clock_jump_sec` 上限则转入 `PAUSED_ANOMALY`），绝不会开机瞬间直接释放或损毁。
2. **双运行画像共行（`SERVER_24X7` vs `DESKTOP_SLEEP_TOLERANT`）与时钟双向跳变保护**：
   - `runtime_profile` 由 `deployment_mode` **确定性派生**并受数据库 `CHECK` 约束，禁止非法组合（仅限 `ACTIVE` 态经 Owner 认证会话通过 `PUT /api/v1/pulse/policy` 原子切换，并同步应用画像预设与记录审计日志）：
     - **`DUAL_CORE` / `CLOUD_ONLY` → `SERVER_24X7`（默认云端画像）**：面向 7×24 云服务器/NAS，默认 `max_tick_gap_sec = 3600`（1 小时）、`max_clock_jump_sec = 86400`（24 小时）；
     - **`MAC_STANDALONE` → `DESKTOP_SLEEP_TOLERANT`（本机休眠容忍画像）**：面向无服务器、跑在个人 Mac 的场景，默认 `max_tick_gap_sec = 3600`（保留给非 `ACTIVE` 缓冲期严防休眠消耗冷静期）、`max_clock_jump_sec = 2592000`（30 天，最大可配上限不超过 30 天）；`ACTIVE` 态内 `gap <= max_clock_jump_sec` 的合盖休眠与短期关机记为 `TICK_GAP_ABSORBED` 审计事件并平稳吸收，随后下一正常 tick 按真实流失时间单步判定是否进入 `WARNING`。
   - **两条画像共享的不可动摇底线**：
     - **单调高水位时钟倒退检测**：调度器每 60 秒 tick 并维护永不回退的墙钟高水位 `last_observed_utc`；若 `now < last_observed_utc - 5m`，两种画像均立即切入 `PAUSED_ANOMALY` 并发出告警（同时记录单进程内单调时钟漂移检测以防范持续慢速回拨）；
     - **缓冲期休眠/停机保护（防离线偷吃冷静期，同时防每晚合盖死锁）**：任何处于 `WARNING`、`GRACE`、`VERIFICATION` 或 `OBJECTION_WINDOW` 缓冲期的阶段，一旦发生超过 `max_tick_gap_sec`（默认 1 小时）的停机或休眠，重启/唤醒首个 tick **严禁推进阶段**，并补发提醒与重签令牌：在 `SERVER_24X7` 画像下整段重置 `stage_entered_utc` 并原子清空 `WARNING`/`GRACE` 的 `stage_notified_utc`；在 `DESKTOP_SLEEP_TOLERANT` 画像下将 `stage_entered_utc` 与已记录的 `stage_notified_utc` 向后平移休眠时长 `gap`（即“合盖期间暂停计时，唤醒后续跑剩余在线冷静期”），既绝不让休眠消耗冷静期，也避免每晚合盖把多日冷静期清零死锁；
     - **极端前跳熔断**：在 `ACTIVE` 态若 `gap > max_clock_jump_sec`（`SERVER_24X7` 超 24 小时、`DESKTOP_SLEEP_TOLERANT` 超 30 天），立即切入 `PAUSED_ANOMALY`（原因 `CLOCK_JUMP_FORWARD`）报警。
3. **通知实际提交门槛（Delivery-Gated Countdown）**：
   - 每次进入新阶段（如 `ACTIVE -> WARNING`、`WARNING -> GRACE`）或因停机重置阶段时，事务内**强制清空 `stage_notified_utc`**（绝不沿用上一阶段时间戳）；
   - `WARNING` 与 `GRACE` 阶段的倒计时起算点定义为当前阶段的 `stage_notified_utc`——即至少有一条发往 Owner 的当前阶段通知被外部发信服务商（SMTP `250 OK`）或已启用的大陆推送通道返回明确成功回执的时间（单靠第三方推送时建议配置 ≥2 条独立通道或 SMTP + 推送组合）；
   - 若因通道故障导致 `WARNING` 或 `GRACE` 持续 `provider_outage_pause_sec`（默认 48 小时，自 `stage_entered_utc` 起算）仍无法向 Owner 成功提交任何当前阶段通知，系统禁止推进到下一阶段，自动切入 `PAUSED_ANOMALY` 并通过备用告警渠道报警。
4. **否决不等于证明本人存活（修复 P0-6 反例）**：
   - 见证人提交「否决（Veto）」进入 **`REVIEW_REQUIRED`**，**绝不清空已有的见证人确认记录，也不自动复位为 `ACTIVE`**；
   - 只有 Owner 本人通过有效登录签到、Passkey 生物识别签到、一次性快签或高熵 Kill-Switch，才能证明本人存活并将状态安全复位回 `ACTIVE`。
5. **被动保活仅限 `ACTIVE` 且受主动复核上限约束（Max Passive Streak）**：
   - 任何被动保活（Mac 伴侣屏幕解锁 + 非锁屏真实键鼠活跃、经本机活跃校验的 MCP 伴侣保活、可选手机快捷指令）**仅在 `ACTIVE` 态生效**；一旦离开 `ACTIVE` 进入 `WARNING` 及后续阶段一律拒绝且不更新任何保活时间戳；
   - 连续仅靠被动保活达到上限（默认 **90 天** = `7776000` 秒，推荐可选档位 **30 / 60 / 90 天**）后，被动接口拒绝继续延长截止时间并提前 14 天告警，必须由 Owner 完成一次主动人工签到（Web 登录签到、Passkey 生物识别签到、一次性快签或 Kill-Switch，均更新 `last_active_checkin_utc`）。
6. **演练绝对隔离**：彩排数据存于独立 `rehearsal_runs` 表，绝不读写 `pulse_state` 或真实 `vault_items`。

---

## 3. 审计链边界与外部抗回滚锚点协议（AUDIT_ANCHOR_PROTOCOL）

### 3.1 本地审计链的诚实边界
- 本地 SQLite `audit_events` 采用 SHA-256 哈希链（`event_hash = SHA-256(prev_hash || CanonicalJSON(event))`）；
- **明确声明**：本地链仅用于检测**磁盘静默损坏、程序 Bug 或未掌握完整写权限的局部篡改**；它**无法防御 root 重写整条链，也无法单靠本机识别从合法旧快照完整回滚数据库**。

### 3.2 外部抗回滚锚点协议（可选独立运行域）
用户可将任意一台独立机器（推荐自有第二台按年续费 VPS，也支持 Cloudflare Workers / 只追加外部存储）配置为 **Anchor / Watchdog 节点**：

1. **推送内容**：每次 `state_epoch` 变更及每小时定期心跳，主节点向 Anchor 推送并签名（使用主节点专属锚点签名密钥）：
   ```json
   {
     "instance_id": "uuid",
     "state_epoch": 42,
     "status": "ACTIVE",
     "audit_seq": 1088,
     "chain_head_hash_b64url": "...",
     "observed_utc": "2026-12-22T15:00:00Z",
     "emergency_bundle_revision": 7
   }
   ```
2. **单调不回退校验（Anchor 侧）**：Anchor 仅接受 `incoming.state_epoch >= stored.state_epoch` 且 `incoming.audit_seq >= stored.audit_seq` 的记录；若收到倒退纪元，Anchor 拒绝覆盖并立即向 Owner 与非受益执行人发出 **`SNAPSHOT_ROLLBACK_ALERT`**；
3. **启动对账（主节点侧）**：主节点每次重启时向所有已注册 Anchor 拉取最高 `(state_epoch, audit_seq)`；一旦发现外部锚点高于本地数据库，主节点立即进入 `PAUSED_ANOMALY`（原因：`ROLLBACK_DETECTED`），拒绝任何自动状态推进；
4. **单机透明提示**：若用户未配置外部 Anchor，控制台首页常驻中性提示：“当前处于单机模式，未启用外部抗回滚锚点”。

---

## 4. 投递语义与持久化 Outbox（DELIVERY_SEMANTICS）

### 4.1 诚实的投递语义：至少一次（At-Least-Once）
SMTP 及第三方邮件 API **不具备端到端精确一次（Exactly-Once）语义**（例如 SMTP 已接受邮件但在返回 `250 OK` 前断网，重试会导致收件人收到两封邮件）。Afterglow 明确采用 **At-Least-Once 投递语义，优先保证不丢失，并在接收人侧提供清晰去重**：

1. **修复后的 Outbox 幂等入队键**（防漏发提醒，同时防重复入队）：
   ```text
   idempotency_key = SHA-256(
       state_epoch || kind || channel_id || recipient_or_target_id || item_id || item_version || notification_seq
   )
   ```
   - 高频催签（例如 `WARNING` 第 1、2、3 次提醒）通过递增 `notification_seq` 获得各自独立键，不会被误去重；
   - 同一阶段、同一序号、同一接收人、同一渠道在重启时绝不会重复入队。
2. **接收人侧防重复困扰**：
   - 每条邮件任务生成固定的 RFC 5322 `Message-ID`（`<ag-{outbox_id}@{domain}>`），帮助邮件客户端自动聚合线程；
   - 邮件主题与附件文件名明确携带 `ReleaseID`、`BundleID` 与 `ItemVersion`，并在正文注明“如因网络重试收到多份相同编号邮件，任选一份即可”；
   - 数据库严格记录 `provider_message_id` 与投递状态：`PENDING -> ACCEPTED_BY_PROVIDER | FAILED_RETRYING | DEAD_LETTER | CANCELLED`。
3. **状态语义精准拆分**：
   - **`RELEASING`**：已通过全部授权门禁，所有交付任务已持久化写入 Outbox 并正在投递；
   - **`RELEASE_SUBMITTED`**：全部任务已达到 `ACCEPTED_BY_PROVIDER`（或已标记为需人工接管的 `DEAD_LETTER`）。**系统明确不宣称 `RELEASE_SUBMITTED` 等同于“接收人已打开并解密”**。

---

## 5. 实际加密应急包存储与人工恢复协议（解决主节点永久死亡）

为了在“主节点于 `RELEASING` 之前或中途彻底永久停机”时依然能让亲友拿到遗愿，系统定义**离线加密应急包镜像协议**：

1. **镜像内容是实际密文包（而非仅哈希）**：
   - 每次 Vault 条目新增、编辑或撤销重加密时，主节点打包生成最新版本的**完整加密应急镜像（含全部有效接收人的 `.agbundle.json`，全部带 Owner Ed25519 签名，不含任何明文与 `ClaimKey`）**；
   - 自动同步至用户自选的独立存储域（第二台付费 VPS Anchor 节点的加密目录、或独立的私有云/对象存储）。
2. **生前访问隔离原则**：
   - 该加密应急镜像的访问凭证**严禁提前交给普通受益人**（否则受益人拿到密文 + 手中纸质 `ClaimKey` 会提前阅读）；
   - 访问入口由 **非受益执行人（Non-Beneficiary Executor）** 或 **独立见证人** 保管（也可分片保管）。
3. **主节点失联或状态锁死时的标准人工恢复流程**：
   - **触发场景**：主节点连续失联超 14 天且 Owner 未响应 Watchdog 告警；或主节点因单恶意见证人无限否决停在 `REVIEW_REQUIRED`；或 Owner 已故后主节点误入 `PAUSED_ANOMALY`；
   - **执行步骤**：
     1. 非受益执行人通过线下方式核实 Owner 真实状况（电话、上门、直系亲属核实或官方死亡证明）；
     2. 核实确认后，从独立存储域取出最新版本的加密应急镜像，按文件名中的 `recipient_label` 将对应的 `.agbundle.json` 交给各位接收人；
     3. 接收人用彩排时已本地留存的可信离线 HTML 解密器 + 纸质应急卡验证 Owner Ed25519 签名并离线解密。

---

## 6. 依赖健康巡检与年度真实彩排

### 6.1 周期健康巡检
每 7 天自动执行并生成状态报告：
- SMTP / 发信通道连通性及月度轻测试；
- 对外 HTTPS 证书剩余有效期；
- 外部 Anchor / Watchdog 同步延迟与应急包修订号一致性；
- 被动活跃适配器（如 Apple Watch 快捷指令）最近上报状态与距主动复核上限剩余天数；
- SQLite `PRAGMA integrity_check` 与本地审计链连续性校验；
- 距上次年度真实彩排天数（超 365 天标黄提醒）。

### 6.2 年度真实彩排（必须验证 4 个真实环节）
1. **通道真实可达**：通过真实 SMTP 发送标注 `[年度演练 / DRILL]` 的测试 `.agbundle.json`（由 Owner Ed25519 签名、使用该接收人真实 `ClaimKey` 加密无害测试暗号）；
2. **解密器本地留存验真**：引导接收人保存一份可信离线 `afterglow-decrypt.html` 到本地/网盘并完成一次验签解密，以后正式交付优先直接复用该本地副本；
3. **纸质应急卡健在校验**：接收人用手中纸质卡解密出随机暗号并反馈核验；
4. **见证人全流程演练**：见证人真实使用核实链接 + 核实校验码演练一次「确认」或「否决」。
