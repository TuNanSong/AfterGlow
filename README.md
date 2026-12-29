# <img src="frontend/public/icon-192.png" alt="" width="36" align="center"> AfterGlow

**如果有一天我不在了，谁能替我完成留下的心愿？**

AfterGlow 是一个可以自己部署的数字遗产平台。提前写好信、存好照片和文件，为每一份内容指定收件人。你还可以把需要处理的事写进清单，交给 Mac 上的 Agent。

比如，把和妈妈的合影单独备份，再把和朋友一起做的作品页存成快照。符合你设定的交付条件后，本机 Agent 才能按授权范围执行。你可以提前自检、试跑，看看还有哪些权限需要确认。

[**下载最新版**](https://github.com/TuNanSong/AfterGlow/releases/latest) · [**离线拆一封样信**](https://github.com/TuNanSong/AfterGlow/releases/download/v0.3.4/AfterGlow-Practice.html) · [**如何选择安装包**](docs/DOWNLOADS.md) · [**部署说明**](#快速启动)

开通账号和拆信需要浏览器支持 Ed25519。建议使用更新到当前版本的浏览器。使用 Chrome 时请确认[版本为 137 或更高](https://developer.chrome.com/release-notes/137)。访问自建站点请使用 HTTPS，本地试用可用回环地址。

## 从写信到交付

- **写好，先自己保管。** 一套实例由一位本人管理。信件正文和附件在浏览器里加密。可以先封存给自己，之后再决定交给谁。
- **平时，照常用电脑。** 启用自动报平安后，解锁 Mac 就能更新平安记录。长期失联会触发提醒，默认还要经过亲友核实和异议期。
- **收信时，也能离线读。** 亲友事先备好纸卡、密文和离线工具，断网也可以验证和阅读。只想试试，可下载样信，或打开自己实例的 `/practice`。

- 先看[本版说明](docs/RELEASE-0.3.4.md)，了解网站改动与本地验收步骤。
- 只在双方同意后寄出演练包。服务商受理、亲友读到和核对暗号是三个不同阶段。
- 不在标题、称呼中填写秘密。这些信息与收信邮箱、投递状态需要服务端处理。
- 启动交付后，已发出或在途的文件可能无法撤回。请保留独立备份。

## 使用边界

1. **没心跳 ≠ 死亡**：任何超时信号只证明“长期无法确认存活”，绝不直接等价于死亡判定。
2. **默认拒绝无人值守的不可逆破坏**：所有私密内容交付均默认受多级时间屏障、防误触冷静期、紧急撤回码（Kill-Switch）与见证人核实保护（独居 0 见证模式须经显式高风险确认）；本地伴侣清理与外部 Agent CLI 能力默认拉上保险栓（`armed=false`），须按需分项授权并显式解锁 `--armed`。
3. **诚实的零知识与信任边界**：
   - **私密信匣内容（书信、清单、加密附件）**：浏览器端独立 `DEK` 加密，Owner Ed25519 私钥签名防伪造；服务端不接触明文与信匣主密码。
   - **通知与系统凭据（SMTP、Webhook、提醒通道等）**：属于最小权限能力令牌，与私密信匣内容严格隔离。
   - **明确承认残余风险**：纯浏览器端零知识可防离线数据库泄露，但无法免疫“已被篡改的主节点前端代码”；详见 [安全策略](SECURITY.md) 与 [威胁模型](docs/architecture/THREAT_MODEL.md)。
4. **脱离服务器仍可长期离线验真与解密**：每条交付记录采用独立 `DEK` 信封加密与 Owner 签名；亲友凭彩排时预先保存并验真的单文件 `afterglow-decrypt.html`、加密归档与纸质交接卡，即可完全离线验证来源并解密。
5. **像维护消防设备一样做年检**：内置依赖体检（发信、证书、外部抗回滚锚点、备份状态、见证人有效性）、Shamir 门限拆卡与可随时演练的恢复流程。

## 运行方式

AfterGlow 支持在初始化页与治理设置页（`ACTIVE` 态）按需选择三种使用形态，并由部署形态确定性派生状态机运行画像：

- **云服务器与 Mac 协同（`DUAL_CORE` → `SERVER_24X7`，推荐）**：云端 7×24 负责生命脉搏计时、多通道催签、见证核实、亲友零知识邮件交付与公开遗言托管；Mac 伴侣（`afterglow-companion` + `afterglow-mcp`）负责日常无感保活（屏幕解锁 + 非锁屏真实键鼠活跃 + 经活跃校验的 MCP 保活）、Apple Reminders 提醒同步，以及死后双链路执行（0 Token 原生 Go 执行器优先兜底 + 本地白名单 Agent CLI 唤起承接非高敏个性化遗愿）。Mac 临时关机不阻塞云端交付，日后开机自动补执行。
- **仅用这台 Mac（`MAC_STANDALONE` → `DESKTOP_SLEEP_TOLERANT`，无服务器）**：本机通过 macOS `launchd` 常驻控制面与伴侣，默认启用 `ACTIVE` 期休眠容忍策略（缓冲期仍严守 1h 停机重置、禁止跳级、时钟倒退拦截与通知实发倒计时）及纯出站通道，建议搭配免费 Cloudflare Workers 看门狗与异域应急镜像提供彻底断电失联兜底。
- **仅用云服务器（`CLOUD_ONLY` → `SERVER_24X7`，暂不连 Mac）**：100% 云端独立闭环，无需本机伴侣即可完整运行，未来随时可绑定 Mac 升级。

## 项目文档

- [双核三态架构、无感伴侣、MCP 与死后双链路执行契约](docs/architecture/LEGACY_AND_AGENT_CONTRACT.md)
- [威胁模型与动作授权矩阵](docs/architecture/THREAT_MODEL.md)
- [零知识密码学、来源签名与离线解密包规范](docs/architecture/CRYPTO_SPEC.md)
- [状态机不变量、双运行策略、外部抗回滚锚点与恢复演练规范](docs/architecture/STATE_MACHINE_AND_RECOVERY.md)
- [域模型、业务闭环验证与前后端 API 契约](docs/architecture/API_AND_DOMAIN_CONTRACT.md)
- [安全漏洞披露与支持边界](SECURITY.md)
- [法律与平台合规边界指南](LEGAL_BOUNDARIES.md)

## 快速启动

### 前置条件

- **源码构建**：Go 1.26+、Node.js 22+（含 npm）
- **生产部署**：Linux 服务器（建议 2C2G 及以上）、Docker Engine + Docker Compose v2.24.4 或更高、已解析到服务器公网 IP 的自有域名（放行 TCP 80 / TCP 443 / UDP 443，用于自动 HTTPS 与 Face ID / Touch ID 通行密钥）

### 方式一：本地全功能调试工作台（推荐首次体验）

一键构建前端、内嵌进单 Go 二进制并以本机 `127.0.0.1:8080` 启动调试模式（内置模拟时钟、Mock SMTP 发件箱与演练剧场）：

```bash
make run-debug
```

未设置 `AFTERGLOW_BOOTSTRAP_TOKEN` 时，未开通实例会在受保护的启动日志生成随机开通码。自行设置的开通码不会打印。浏览器打开 `http://127.0.0.1:8080/setup`。只想试读时可打开 `/practice`。

调试工作台默认用 `./data/afterglow-debug-v3.db`。旧版未标记的调试库请保留，使用 `make run-debug DEBUG_DB=./data/try-local.db` 指向新文件。严禁指向正式数据。

### 方式二：生产服务器一键部署（Docker + Caddy 自动 HTTPS，推荐）

生产模式默认关闭调试工作台并要求配置真实 SMTP：

```bash
[ -e deploy/.env ] || (umask 077 && set -C && cat deploy/.env.example > deploy/.env)
chmod 600 deploy/.env
# 编辑 deploy/.env，填写 AFTERGLOW_DOMAIN 与真实 SMTP 凭据（严禁将备份口令写入 deploy/.env）

# 仅在首次安装且没有口令文件时创建。请将口令另行离线保管。
if [ ! -e /etc/afterglow-backup.pass ] && [ ! -e deploy/.backup.pass ]; then
  (umask 077 && set -C && openssl rand -hex 32 > deploy/.backup.pass) || exit 1
fi

# 一键启动 AfterGlow + Caddy 自动 HTTPS（升级时自动触发升级前加密热备）
bash deploy/tencent-cloud-deploy.sh
```

共用已有 Nginx 时，保留已有反向代理。将 `AFTERGLOW_DOMAIN` 留空以禁用 Caddy，单独设置 `AFTERGLOW_PUBLIC_BASE_URL`、WebAuthn 来源与 RP ID、代理信任和本机端口。核对 [Nginx 示例](deploy/nginx-afterglow.conf.example) 后使用相同部署脚本。已部署站点先确认镜像、数据卷与外部入口，执行备份和恢复演练。专用脚本不负责改动宿主机反向代理。

Docker 调试工作台使用独立项目、独立卷和 `127.0.0.1:18080`。请使用 Compose v2.24.4+。

```bash
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.debug.yml up --build
```

### 加密热备与恢复演练

```bash
# 执行在线一致性 Argon2id + AES-256-GCM 加密热备（默认写入 /var/backups/afterglow）
bash deploy/backup-sqlite.sh

# 在最小权限隔离环境中执行 SHA-256 校验、AEAD 解密与只读审计链验真
bash deploy/restore-drill.sh /var/backups/afterglow/<最新文件>.agbak
```

> 异机灾备提示：请同时妥善保管 `/data/afterglow.db.token.key`（或在 `deploy/.env` 中固定 `AFTERGLOW_TOKEN_ENC_KEY`），以确保迁移至新主机后既有一次性报平安/核实链接仍可解密。

### 运行完整测试与校验

```bash
make test
make deploy-validate
```

这些命令运行前端单测、类型检查、生产打包、后端 `go vet` 与 `go test -race ./...`、嵌入式资源检查、离线解密互通、部署保护测试和三种 Compose 配置解析。仅有独立 Compose 命令时，可传入 `COMPOSE_BIN=/path/to/docker-compose`。另见[浏览器实测](docs/RELEASE-0.3.1.md)。

## 许可协议（License）

本项目采用自定义源码可用许可 **MIT + NO CLAUDE License (`LicenseRef-MITNC-1.0`)** 发布。

> **合规提示**：由于该许可明文排除了 Anthropic 及 Claude 相关主体与模型，按 OSI 开源定义它属于**源码可用（Source-Available）**而非 OSI 标准开源协议；具体排他条款及 TDM 权利保留在不同司法管辖区的法律执行力取决于当地法律与事实认定。详见 [LICENSE](LICENSE)。
