# Afterglow 双核三态架构、无感伴侣、MCP 与死后双链路执行契约（LEGACY_AND_AGENT_CONTRACT.md）

> **文档状态**：v2.0 双核三态架构规范（完全向后兼容 v1.2 基线）  
> **核心原则**：不破坏 Afterglow 零知识边界、不破坏 10 态生命脉搏安全门禁、绝不将未授权明文高敏资产暴露给服务端或第三方公有云大模型、不自造 Agent Harness。

---

## 1. 一核双端、三态自由组合拓扑

Afterglow 支持三种正式部署与使用形态（初始化首屏 3 选 1，仅限 `ACTIVE` 态在治理设置页原子切换；`runtime_profile` 由 `deployment_mode` 确定性派生并受数据库 `CHECK` 约束，禁止跨组合错配）：

| 形态（`deployment_mode`） | 派生状态机画像（`runtime_profile`） | 核心分工、可达性与容灾特性 |
| :--- | :--- | :--- |
| **`DUAL_CORE`（云服务器 + Mac 协同，推荐）** | `SERVER_24X7` | 云端 7×24 管时钟、催签、见证、亲友邮件与公开遗言；Mac 管无感保活、Apple 提醒同步与死后双链路执行。位于 NAT 后的 Mac 默认走纯出站轮询（仅当配置了可达公网 HTTPS 端点时才支持云端 Webhook 推送，严禁向回环/私网 IP 推送）。Mac 临时关机绝不卡住云端交付，日后开机自动补领未完成任务 |
| **`MAC_STANDALONE`（仅用这台 Mac，无服务器）** | `DESKTOP_SLEEP_TOLERANT` | 本机 `launchd` 同时常驻 `afterglow` 控制面 + `afterglow-companion` + `afterglow-mcp`，默认面向独居纯出站模式（SMTP、Bark/企微、Gist/Telegraph）；若需手机外网快签或见证人远程投票，须配置出站隧道（如 Cloudflare Tunnel / Tailscale Funnel）。`ACTIVE` 态容忍休眠与短期关机（缓冲期仍严守 1h 停机重置 + 禁止跳级 + 通知实发倒计时），并建议挂接免费 Cloudflare Watchdog 与异域应急镜像以防彻底断电失联 |
| **`CLOUD_ONLY`（仅用云服务器，暂不连 Mac）** | `SERVER_24X7` | 100% 云端独立闭环；切入 `CLOUD_ONLY` 时引导停用或吊销既有 `EXECUTOR` 执行器，若仍存在活跃实弹执行器则严禁静默隐藏告警；未来随时可绑定 Mac 升级为 `DUAL_CORE` |

> **策略切换与物理迁移边界**：在治理页切换 `deployment_mode` 仅调整本控制面的运行画像与伴侣协作策略（且仅限 `ACTIVE` 态）；将控制面从云端整体迁移至 Mac（或反向迁移）属于跨主机迁移，必须先停止旧节点调度、导出加密热备并切走单写者，绝不同时运行两个共享同一身份的活跃控制面以防脑裂。

```mermaid
flowchart LR
    subgraph Cloud["控制面（云服务器 Docker/VPS 或 纯 Mac 本机 launchd）"]
        API["Go + SQLite Control Plane\n10 态状态机 (SERVER_24X7 / DESKTOP_SLEEP_TOLERANT) + Outbox + 审计链"]
        DQ["agent_directives 死后任务队列\n+ Signed Webhook Dispatcher"]
        API --> DQ
    end

    subgraph LocalMac["Mac 本机伴侣与双链路执行层（macOS 原生二进制，不套 Docker）"]
        COMP["afterglow-companion\n(launchd 开机自启)"]
        SENSE["无感活跃感知\n(解锁事件 + 非锁屏真实键鼠)"]
        MCP["afterglow-mcp\n(stdio JSON-RPC 2.0)"]
        TANDEM["Tandem CLI / App\n(Apple Reminders 提醒事项)"]
        TRACK1["轨道一：原生 Go 确定性执行器\n(0 Token 优先兜底：清理/导出/快照/交接)"]
        TRACK2["轨道二：本机 Agent CLI 唤起器\n(0600 固定绝对路径白名单 + 无 shell argv\n+ 进度感知看门狗 + 最小上下文切片)"]
        LLM["本机大模型客户端 / Agent"]

        SENSE -->|"仅 ACTIVE 期每日节流被动保活"| COMP
        COMP -->|"纯出站轮询 / 上报体检与回执"| API
        COMP -->|"15 天签到提醒 & 紧急预警"| TANDEM
        COMP -->|"RELEASING 后验签解密：先全量轨道一"| TRACK1
        COMP -->|"再按 priority 切片唤起轨道二"| TRACK2
        LLM <-->|"MCP stdio（受活跃校验保活 / 进度汇报）"| MCP
        MCP -->|"控制面 API"| API
        MCP -->|"提醒同步"| TANDEM
    end

    DQ -.->|"仅当配置公网 HTTPS 端点时 HMAC-SHA256 Webhook 推送"| COMP
    DQ -.->|"默认纯出站轮询；关机时留队，下次开机或 pmset 唤醒自动补领"| COMP
```

### 离线、关机与物理防线（4 层闭环）
1. **在线轮询与可选公网推送**：默认由本机伴侣通过纯出站轮询拉取状态与任务；若为 `EXECUTOR` 配置了公网可达 HTTPS `webhook_url`（生产环境严禁回环/私网 IP），进入 `RELEASING` 时后端同步发送 HMAC-SHA256 签名事件并写入持久化 `agent_directives`。
2. **插电待机定时唤醒 + 关机后开机自动补执行**：本机 `afterglow-companion` 随 macOS `launchd` 开机自启（插电长待机可配合 `pmset` 定时短暂唤醒联网）；联网后轮询 `POST /api/v1/agent/directives/claim`，即使状态机已进入 `RELEASE_SUBMITTED`，未完成的 `PENDING` 指令依然会被认领并执行，不因本机离线而阻塞亲友邮件投递。
3. **关机靠 FileVault、开机靠 Companion 的隐私闭环**：开启 macOS FileVault 全盘加密与强开机密码后，若机器彻底关机且无人解锁，硬盘密文在密码学上已等同于不可读取；一旦机器处于开机/待机状态或未来被解锁联网，`afterglow-companion` 立刻触发损毁与善后动作。
4. **纯 Mac 彻底断电兜底**：纯 Mac 单机用户建议挂接零成本 Cloudflare Workers Watchdog 监测长期失联并留存异域加密应急镜像；真正核心的书信、账号线索与加密备份密钥存放于零知识信匣中。

---

## 1.5 日常无感保活与按需分项权限模型

### 1.5.1 无感保活（真正用得住 + 防他人代用电脑误续命）
- **两路自动保活源（服务端按设备每日自动去重 + 本机节流）**：
  1. **本机活跃感知（`afterglow-companion`）**：监听 macOS 屏幕解锁事件及非锁屏状态下的真实键鼠活跃（`HIDIdleTime` 低于活跃阈值）。**锁屏状态或无人操作纯挂机绝不续命**。
  2. **iPhone / 移动设备无感保活（`POST /api/v1/pulse/passive-checkin`）**：通过 iOS 快捷指令（充电器 / 家里 Wi-Fi / 打开微信静默触发），服务端按设备每日自动去重，不膨胀审计链。
- **两层周期不打架**：
  - **短心跳（如 7~14 天）**：平时无感自动续命，零打扰；一旦真出事无人使用设备，能迅速发现失联并进入 `WARNING`。
  - **可调强复核上限（`max_passive_streak_sec`，新装默认 30 天 = `2592000` 秒，提供 15 / 30 / 60 / 90 天推荐档位）**：兜底防范极端“他人知道密码代用电脑”风险，满周期后拒绝续命并提前 14 天告警，要求本人通过主动签到（Web 登录签到、触控ID / 面容ID 通行密钥签到、一次性快签或 Kill-Switch）完成强确认。
- **硬隔离铁律**：被动保活严格使用独立 `AFTERGLOW_PASSIVE_TOKEN`（与 `AFTERGLOW_AGENT_TOKEN` 彻底分权、**严禁向轨道二外部子进程或 IDE MCP 配置注入 `AFTERGLOW_PASSIVE_TOKEN`**，吊销伴侣时同事务联动吊销关联被动令牌），且**仅在 `ACTIVE` 态生效**；一旦离开 `ACTIVE` 进入 `WARNING` 或后续阶段，所有自动/被动保活立即被拒绝且不更新任何时间戳。

### 1.5.2 保险栓（`--armed`）、规范动作枚举与按需分项权限真值表
- **默认拉上保险栓**：`afterglow-companion` 安装后默认处于安全演练态（`armed=false`），防新手误操作；需用户完成体检并确认风险后显式开启 `--armed`。日常无感保活（`passive_checkin`）与提醒同步（`reminders_sync`）不受 `armed` 限制。
- **规范执行动作枚举**（服务端 `agent_endpoints.allowed_actions` 与载荷 `actions[].kind` 统一使用）：
  `handover_package`、`media_export`、`web_backup_snapshot`（兼容别名 `web_backup`）、`local_cleanup`、`agent_cli_task`。
- **四重授权求交真值表（fail-closed）**：
  > `有效执行权限 = 服务端 allowed_actions ∩ 本机分项权限配置 ∩（所有变更/清理/外联/CLI 动作必须满足 armed=true）∩ Owner Ed25519 验签通过`
- **本机分项权限按需自选**（禁止一刀切索要全盘权限）：
  1. `passive_checkin`：仅开启无感保活，**零文件清理权限**（豁免 `armed`）；
  2. `reminders_sync`：保留 Tandem → Apple Reminders 提醒同步，仅需提醒事项权限（豁免 `armed`）；
  3. `whitelist_fs`：仅对用户自选 canonical 白名单文件夹授予 `media_export` / `local_cleanup` 权限（经 `filepath.EvalSymlinks` 固化并用 Go `os.OpenRoot` 防路径穿越与符号链接逃逸）；
  4. `system_tcc_cleanup`：独立维护的受保护系统数据白名单（浏览器记录、聊天缓存等），**仅由轨道一原生代码执行，绝不授予轨道二外部 CLI**；体检明确告知 macOS 完全磁盘访问权限（Full Disk Access）属于进程级全盘高权并需用户单独二次确认；
  5. `external_agent_cli`：独立开关，控制死后是否允许通过轨道二唤起本机预设的白名单 Agent CLI（须同时满足 `服务端 allowed_actions 含 agent_cli_task` + `本机 external_agent_cli=true` + `armed=true`）。
- **每周自动就绪体检（Readiness Probe）**：本机伴侣定期自检并随心跳上报脱敏报告——`armed` 保险栓状态、本地 Owner 公钥指纹与 ClaimKey 完整性、**EXECUTOR 令牌剩余有效期（到期前 30 天告警）**、已选白名单目录的真实可读/可写探测、FileVault 开启状态，以及所选外部 Agent CLI 的**路径存在性与可执行位检查（周检绝不在生前自动执行外部 CLI）**；真跑演练仅限 Owner 显式触发并在隔离沙盒目录中执行。

---

## 2. 扩展遗物清单分类与双链路执行契约（`afterglow.legacy_payload.v1`）

### 2.1 `vault_items.category` 扩展（SQLite v3 幂等迁移）
保留原有 4 类并新增 4 类专业遗物分类：
- 原有：`letter`、`accounts`、`instructions`、`attachment_bundle`
- 新增：
  - `asset_finance`：资金存放位置、银行卡线索/密码、证券与数字资产位置
  - `membership_accounts`：各网站账号、会员订阅数据、待取消自动续费清单
  - `memories_media`：照片、视频、个人创作与需爬取备份留给后人的资料清单
  - `cleanup_directive`：本机桌面文件、浏览器浏览记录、聊天缓存等销毁/清理指令

### 2.2 客户端加密明文结构（仅在浏览器端与授权接收端解密，服务端永不接触）
```json
{
  "schema": "afterglow.legacy_payload.v1",
  "category": "asset_finance",
  "title": "主银行卡与资金存放总览",
  "disposition": "HANDOVER",
  "executor_target": "BOTH",
  "sensitivity": "HIGH_SECRET_NO_CLOUD_LLM",
  "summary_for_agent": "进入释放期后，将本地解密后的财务交接清单封装并移交指定接收人，禁止上传或发送给任何公有云大模型。",
  "actions": [
    {
      "id": "act-1",
      "kind": "handover_package",
      "description": "生成本地加密交接包并通知指定亲友",
      "params": {
        "output_subdir": "finance-handover",
        "include_sensitive_fields": true
      }
    }
  ],
  "sensitive_fields": {
    "bank_accounts": [
      {
        "institution": "招商银行",
        "last4": "8842",
        "location_note": "主储蓄卡在书房抽屉红色卡包",
        "secret_hint": "取款密码与证件信息（仅本地解密可见）"
      }
    ],
    "memberships": [],
    "media_locations": []
  }
}
```

### 2.3 安全红线：Default-Deny 高敏隔离与确定性脱敏白名单
- **无条件剥离**：任何条目（无论 `sensitivity` 或 `category`）在送往 `afterglow-mcp` LLM 工具或轨道二外部 Agent CLI 前，均**无条件清空 `sensitive_fields` 与 `raw_fallback_text`**。
- **Default-Deny 类别锁死**：凡 `sensitivity != "STANDARD"`，或 `category` 属于 `asset_finance`、`cleanup_directive`、`membership_accounts`、`accounts`、`letter`、`instructions`、`attachment_bundle` 的条目，向 MCP/LLM 仅返回确定性结构摘要（固定元数据 + `actions[].{id, kind, param_keys}`），**绝不外发 `title`、`summary_for_agent`、`actions[].description` 或 `actions[].params` 的值**，且**严禁送入轨道二外部 Agent CLI**。
- 银行卡密码、支付私钥与私密遗言正文仅允许在轨道一原生 Go 执行器（本地写入 `0700`/`0600` 交接目录）或亲友离线 HTML 解密器中本地解密。

### 2.4 死后双链路执行（先全量轨道一，再切片轨道二；不自造 Harness）
所有执行均先校验 `executor_target ∈ {"AGENT", "BOTH"}` 及四重授权交集：
1. **阶段 A — 轨道一：原生 Go 确定性执行器（0 Token，同批永远最先执行）**
   - 认领批次中所有已授权的轨道一动作（`local_cleanup`、`handover_package`、`media_export`、`web_backup_snapshot`）**必须先于任何轨道二任务全部执行完毕**，按 `(directive_id, action_id)` 记录本地完成检查点。
   - 动作级幂等：清理目标已不存在（`os.IsNotExist`）视为已达成；单个非关键动作失败（如某网页快照超时）绝不阻断其余高优先级清理或交接动作。
2. **阶段 B — 轨道二：本机外部 Agent CLI 唤起器（`agent_cli_task`，仅用于非高敏个性化长尾遗愿）**
   - **不自造 Agent Harness + 防 RCE 硬边界**：仅允许通过本机属主本人、`0600` 权限配置文件中预设的**固定绝对路径二进制 + 结构化 `argv` 数组**经 `exec.CommandContext` 无 shell 启动（严禁经 `sh -c` 拼接云端参数，严禁云端下发可执行路径或任意命令）。
   - **环境与工作目录隔离**：启动子进程前**强制清空全部敏感环境变量**（绝不继承 `AFTERGLOW_AGENT_TOKEN`、`AFTERGLOW_AGENT_CLAIM_KEY`、`AFTERGLOW_PASSIVE_TOKEN`、`AFTERGLOW_WEBHOOK_SECRET`），并在独立隔离临时目录运行；仅传递通过 §2.3 校验的 `STANDARD` 脱敏任务 Prompt（经 stdin 传入）。*诚实声明残余边界：在单用户 macOS 桌面会话下同 UID 子进程仍共享普通用户文件权限，因此凭据类及受 TCC 保护数据的清理必须留在轨道一原生执行，轨道二仅承载非高敏个性化遗愿（可选配合 macOS `sandbox-exec` 屏蔽 `~/.afterglow` 目录）。*
   - **按任务切片 + 显式优先级省额度**：每条 `agent_cli_task` 支持可选整数 `priority`（默认 `100`，数值越小越先执行），每条任务单独起一次极简短上下文会话（仅喂精简目标、边界与脱敏进度要求），避免无关上下文耗尽 Token 额度。
   - **进度感知看门狗 + 服务端绝对租约上限**：伴侣持续监测子进程输出活跃度与阶段进度，并以 `RUNNING` 状态（在 `result_summary_json` 中携带单调递增 `progress_seq` 与 `step`）向服务端续租（每次步长 10 分钟）；服务端强制实施不可突破的**绝对总租约上限（默认 `max_total_lease_sec = 7200` / 2 小时）**，本地空闲无输出超阈值（默认 10 分钟）或触发绝对上限时立刻终止子进程组并推进下一条任务。

---

## 3. Agent 身份、权限分级与死后指令门禁

### 3.1 Agent 角色（`agent_endpoints.role`）
| 角色 | 用途 | 生前权限 | 死后权限 | 严格禁止 |
| :--- | :--- | :--- | :--- | :--- |
| **`COMPANION`** | 本机伴侣、MCP 只读接入、Tandem 15 天提醒同步 | 查脉搏状态、上报 Agent 在线心跳与就绪体检、响应 Owner 主动发起的无害 `DRY_RUN_TEST`（零 bundle） | 查脉搏状态、上报心跳 | 严禁拉取任何真实遗物指令或 `SignedBundle`；严禁代替本人做主动签到 |
| **`EXECUTOR`** | Mac 完整伴侣、死后遗物交接/备份/清理执行器（可绑定专属 `bound_recipient_id`） | 查脉搏状态、上报 Agent 在线心跳与就绪体检、响应无害 `DRY_RUN_TEST`（零 bundle；真实指令恒返回空）；仅当显式配置独立 `AFTERGLOW_PASSIVE_TOKEN` 且处于 `ACTIVE` 态并通过本机解锁真人活跃校验时允许受强复核上限约束的被动续命 | 仅在 `RELEASING` / `RELEASE_SUBMITTED` 可认领并回执已签发指令 | 生前绝不可读任何密文包；轨道二外部子进程强制清空全部敏感变量，吊销执行器时联动吊销关联被动令牌 |

### 3.2 零知识 Agent 执行链路（防服务端伪造新指令）
1. Owner 在 Vault 中为 `EXECUTOR` Agent 绑定的 `recipient_id` 生成专属 `ClaimKey`（仅保存在本机，不上传明文），并对每条需由 Agent 执行的遗物/清理条目用 **Owner Ed25519 私钥签名** 形成标准 `SignedBundle`。
2. 状态机在 `ACTIVE` / `WARNING` / `GRACE` / `VERIFICATION` / `OBJECTION_WINDOW` / `REVIEW_REQUIRED` / `PAUSED_ANOMALY` 任意阶段，**严禁生成或下发任何真实遗物指令或 `SignedBundle`**；唯一例外是 Owner 显式触发的无害连通自检 `DRY_RUN_TEST`（强制 `bundles = []`，零解密、零文件改动、不进入轨道一/二执行路径）。
3. 仅当通过全部安全门禁、状态机事务化进入 `RELEASING` 时：
   - 后端在 `transitionToReleasingTx` 中为所有 `ACTIVE` 且未过期的 `EXECUTOR` Agent 生成 `agent_directives`（幂等键防重复）；
   - 若绑定了 `bound_recipient_id`，指令携带该接收人所有活跃的 `SignedBundle`（JSON 数组）并附带该 Agent 的 `allowed_actions`；未绑定接收人时生成仅含 `release_id` / `state_epoch` 的 `RELEASE_SIGNAL` 元数据指令；
   - 同步为配置了公网 HTTPS `webhook_url` 的 Agent 入队 `agent_webhook_deliveries` 异步通知（HMAC-SHA256 签名 + 指数退避重试，**不阻塞** `RELEASING -> RELEASE_SUBMITTED`）。
4. 本机执行器收到或拉取指令后，**必须先用本地固定的 `owner_sign_pub_b64url` 验签每份 `SignedBundle`** 并按 §1.5.2 四重门禁求交校验，任一校验失败立刻 fail-closed 拒绝执行并上报异常！（注：预签名可防被攻破服务端伪造或篡改内容，但若主节点被 root 接管仍可能重放既有预签名包，因此须配合本机 `--armed` 保险栓与桌面可取消提示窗口，详见 `THREAT_MODEL.md` T1/R5。）

---

## 4. 新增 REST API 契约（`/api/v1`）

### 4.1 管理端（Owner Session + CSRF）
- `GET /api/v1/agents`：列出所有已注册 Agent（脱敏，绝不回显 token 或完整 webhook secret，附带 `expires_utc` 与最近就绪体检摘要）。
- `POST /api/v1/agents`：创建新 Agent，支持 `label`, `role` (`COMPANION|EXECUTOR`), `bound_recipient_id` (可选), `webhook_url` (可选公网 HTTPS), `allowed_actions` (规范动作枚举数组), `ttl_days` (默认 365)。一次性返回 `bearer_token`（`agag_...`）与自动生成的 `webhook_secret`（若配置了 webhook）。
- `DELETE /api/v1/agents/{id}`：吊销 Agent，并自动取消其尚未认领的 `PENDING` 指令与未发送的 Webhook。
- `GET /api/v1/agent-directives`：查看所有死后 Agent 指令状态、认领记录、执行回执与 Webhook 投递明细。

### 4.2 Agent 专属端（Bearer `agag_...` + 独立限流桶）
- `GET /api/v1/agent/pulse`：返回当前生命脉搏摘要（`status`, `state_epoch`, `deployment_mode`, `runtime_profile`, `last_alive_utc`, `last_active_checkin_utc`, `heartbeat_interval_sec`, `warning_duration_sec`, `grace_duration_sec`, `next_recommended_checkin_utc`, `stage_entered_utc`, `server_time_utc`, `agent_role`, `token_expires_utc`）。
- `POST /api/v1/agent/heartbeat`：上报 Agent 节点版本、主机标签、Tandem 同步状态以及脱敏的本机就绪体检报告 `meta.readiness`（含 `armed`、`owner_pub_configured`、`claim_key_configured`、`permissions_summary`、`allowed_roots_checked`、`agent_cli_ready`、`filevault_enabled`、`token_days_remaining` 等；写入 `agent_endpoints.last_seen_utc` 与 `last_meta_json`，**绝不修改 `pulse_state.last_alive_utc`**）。
- `POST /api/v1/agent/directives/claim`：仅 `EXECUTOR` 角色且系统处于 `RELEASING` 或 `RELEASE_SUBMITTED` 时原子租约认领待执行指令（带 `lease_until_utc`，超时自动可重领，支持宕机恢复）；生前严禁下发任何真实遗物指令或 `SignedBundle`，仅允许认领无害 `DRY_RUN_TEST`（`bundles = []`）。
- `POST /api/v1/agent/directives/{id}/report`：提交指令执行状态（`RUNNING` / `SUCCEEDED` / `FAILED` / `RETRY`）、脱敏结果摘要 JSON（含单调递增 `progress_seq` 与阶段摘要 `step`）与错误信息；其中 `RUNNING` 阶段上报兼作**进度心跳续租**（每次延长租约步长，但受服务端不可突破的绝对截止时间上限 `max_total_lease_sec = 7200` 约束），校验租约归属并追加至不可变 `audit_events` 哈希链。

---

## 5. MCP 工具清单（`afterglow-mcp` stdio JSON-RPC 2.0）

| 工具名 | 权限与默认可见性 | 说明 |
| :--- | :--- | :--- |
| `afterglow_pulse_status` | `COMPANION` 或 `EXECUTOR`（日常默认可见） | 获取生命脉搏状态、部署形态/运行画像、倒计时、下次建议签到时间与强复核到期时间 |
| `afterglow_sync_tandem_reminder` | 本机 `afterglow-reminders` / `tandem` + `COMPANION`/`EXECUTOR`（日常默认可见） | 按 15 天（可配）周期将签到提醒或紧急预警同步至 Apple Reminders，幂等去重且默认安排在白天时段 |
| `afterglow_poll_directives` | `EXECUTOR`（日常隐藏，设 `AFTERGLOW_MCP_INCLUDE_POSTMORTEM=true` 暴露） | 仅死后释放阶段拉取已授权的签名指令单（生前不返回任何真实遗物包，仅允许无害 `DRY_RUN_TEST`） |
| `afterglow_report_directive` | `EXECUTOR`（日常隐藏，设 `AFTERGLOW_MCP_INCLUDE_POSTMORTEM=true` 暴露） | 回传执行状态、阶段进度心跳（`RUNNING` + `progress_seq` 在服务端绝对上限内续租）与脱敏摘要到审计链 |


---

## 6. WebAuthn Passkey 无密码登录、PRF 保险箱免密解包与生物识别签到契约

### 6.1 为什么 Passkey 可以安全替代日常长密码
1. **登录密码替代**：浏览器通过 `navigator.credentials.get()` 完成 Face ID / Touch ID 生物验证（后端强制校验 `UP + UV` 标志、`rpIdHash`、`origin`、一次性挑战与 `sign_count` 单调递增），无需记忆登录口令即可签发 HttpOnly Session + CSRF 令牌。
2. **零知识保险箱免密解包（WebAuthn PRF 扩展）**：
   - 注册 Passkey 时服务端生成 32 字节随机 `prf_salt_b64url`；
   - 支持 PRF 的认证器（macOS/iOS Apple Passkeys、Chrome + iCloud Keychain、YubiKey 等）在生物验证后仅在浏览器本地产出 32 字节确定性 `prf_output`（**绝不上传服务端**）；
   - 浏览器端执行 `PasskeyKEK = HKDF-SHA256(ikm=prf_output, salt=prf_salt, info="afterglow-passkey-kek-v1")`，使用 `AAD = LenPrefix("afterglow-passkey-vault-kek-v1", credential_id)` 将 `Owner_Vault_KEK` 加密包裹为 `wrapped_vault_kek_passkey` 存入 `owner_passkeys`；
   - 下次访问时 **按一次 Face ID / Touch ID** 同时完成登录认证与保险箱自动解锁。
3. **兜底与恢复安全边界**：
   - 不支持 WebAuthn PRF 的旧浏览器仍可无密码登录，随后回退输入保险箱主密码解锁；
   - 256-bit 离线纸质 `RecoveryCode` 始终保留为最终应急恢复手段；
   - 一旦触发 `POST /api/v1/auth/recover/complete`，服务端在同事务内自动清除全部旧 `owner_passkeys` 与未消费挑战，防止遗失设备继续登录。

### 6.2 Passkey REST API
- `GET /api/v1/system/bootstrap`：额外返回 `passkey_count` 与 `passkey_available`，便于登录页优先展示通行密钥入口。
- `GET /api/v1/auth/passkeys`（Session）：列出已绑定的通行密钥（最多 10 枚）。
- `POST /api/v1/auth/passkeys/register/options` + `POST /api/v1/auth/passkeys/register/verify`（Session + CSRF）：绑定新 Passkey 并可选写入 `wrapped_vault_kek_passkey`。
- `PATCH /api/v1/auth/passkeys/{id}/vault-wrap`（Session + CSRF）：为已有 Passkey 补充或轮换 `wrapped_vault_kek_passkey`。
- `DELETE /api/v1/auth/passkeys/{id}`（Session + CSRF）：移除指定设备通行密钥。
- `POST /api/v1/auth/passkeys/login/options` + `POST /api/v1/auth/passkeys/login/verify`（公开强限流）：一次生物验证同时签发 Session 并返回 `wrapped_vault_kek_passkey` 与 `passkey_prf_salt_b64url`。
- `POST /api/v1/pulse/passkey-checkin/options` + `POST /api/v1/pulse/passkey-checkin/verify`（公开高可用限流桶）：在 `ACTIVE`/`WARNING`/`GRACE`/`VERIFICATION`/`OBJECTION_WINDOW`/`REVIEW_REQUIRED` 状态下凭 Face ID / Touch ID 一键完成本人主动签到（`source="passkey_biometric"`），仍严格遵守 `PAUSED_ANOMALY` 与 `RELEASING` 安全不变量。
