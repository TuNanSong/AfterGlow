<p align="center">
  <picture>
    <source media="(max-width: 699px), (min-width: 768px) and (max-width: 959px)" srcset="docs/images/readme/afterglow-mobile.webp">
    <img src="docs/images/readme/afterglow.webp" width="100%" alt="AfterGlow · 让 Agent 替我处理身后事。如果有一天我不在了，请照着这份清单，一件一件办好。">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/TuNanSong/AfterGlow/releases/latest"><strong>下载最新版</strong></a>&nbsp;·&nbsp;<a href="https://github.com/TuNanSong/AfterGlow/releases/download/v0.3.4/AfterGlow-Practice.html"><strong>离线样信</strong></a>&nbsp;·&nbsp;<a href="#快速启动">自己部署</a>
</p>

**AfterGlow** 是一个可以自己部署的数字遗产平台。你可以提前写下遗言，把照片和文件留给指定的人。你还可以让 **Mac 上的 Agent 按你生前的安排，替你处理身后事。**

## 我想交给 Agent 的两件事

> 把我和妈妈这些年的合影单独存一份，省得她一张张找。还有我和阿南一起做的作品页，也替我留一份。

我先选好合影所在的文件夹，填上作品页的网址。等交付条件满足，Agent 就会把合影单独备份，把公开网页存成快照，并在我的 Mac 上生成交接档案。

<p align="center">
  <picture>
    <source media="(max-width: 699px), (min-width: 768px) and (max-width: 959px)" srcset="docs/images/readme/agent-mobile.webp">
    <img src="docs/images/readme/agent.webp" width="100%" alt="AfterGlow 交接清单和设备页面。交接安排选择先备份再移交、仅本机 Agent 自动执行。工作室的 Mac 可查看权限与自检，也可发起试跑。">
  </picture>
</p>

如果还想给阿南留一份作品说明，可以单独授权自己的 **AI Agent**，让它为公开的作品目录写一份导读，告诉阿南从哪个文件开始看。

### 交付前，先在自己的 Mac 上试跑

1. **连接 Mac。** 在「守望 → Mac 伴侣」连接设备，只授权需要的动作和文件夹。
2. **写下安排。** 在「信匣 → 建清单」选择「照片与回忆线索」，把「由谁处理」设为「仅本机 Agent 自动执行」。也可以选「本机 Agent + 亲友协同」。
3. **选好动作和设备。** 展开「本机伴侣动作」，按需添加「导出媒体」「网页快照」和「交接包」。在「留给谁」选择「指定亲友或本机伴侣」，勾选对应的 Mac，加密保存。
4. **先试跑。** 回到「Mac 伴侣」，查看「权限与自检」，点「试跑」看回执。默认只做演练，确认权限和范围后再启用实际执行。

**想让妈妈直接收到照片？** Agent 导出的备份会留在 Mac 上。要寄给妈妈的那一份，在信匣点「加附件」，提前选好照片，指定她为收件人。

<details>
<summary>哪些事由本机完成？什么时候才会调用 AI？</summary>

文件导出、网页快照和交接档案由 Mac 伴侣内置的执行器完成，无需调用大模型。

要让 AI 整理作品说明，需预先配置本机 Agent CLI 的模板，并单独授权。此功能仅对「照片与回忆」中允许展示标准摘要的非高敏任务开放。

本机伴侣默认处于演练状态。实际执行需要本人签名、设备授权和本机明确启用 `--armed`。高敏内容不交给外部 Agent CLI。详见 [Agent 执行与授权说明](docs/architecture/LEGACY_AND_AGENT_CONTRACT.md)。

</details>

## 从写信到交付

### 哪一份给谁，由你决定

《我们俩的合影》留给妈妈，《最后一帧》留给阿南。至于那本《拍摄日记》，可以只留给自己。每封信都能单独指定收件人，写完也可以先封存。

<p align="center">
  <picture>
    <source media="(max-width: 699px), (min-width: 768px) and (max-width: 959px)" srcset="docs/images/readme/vault-mobile.webp">
    <img src="docs/images/readme/vault.webp" width="100%" alt="私密信匣的三封信，分别指定妈妈、阿南和仅自己可见。">
  </picture>
</p>

### 万一我只是忘了报平安呢？

启用自动报平安后，日常解锁 Mac 就能更新记录。长期没有回应，AfterGlow 会先提醒你。默认还要经过冷静期、亲友核实和异议期，**只有足够多的见证人确认你仍然失联，且异议期内无人反对，才会开始交付。**

亲友有疑问可以暂停交付。交付开始前，你也可以点「报平安并撤回」。

<p align="center">
  <picture>
    <source media="(max-width: 699px), (min-width: 768px) and (max-width: 959px)" srcset="docs/images/readme/check-in-mobile.webp">
    <img src="docs/images/readme/check-in.webp" width="100%" alt="日常报平安页面显示 Mac 自动报平安和下次提醒时间。进入异议期后，本人仍可报平安并撤回。">
  </picture>
</p>

### 亲友收到的信，长什么样？

[下载《外婆的老照片》](https://github.com/TuNanSong/AfterGlow/releases/download/v0.3.4/AfterGlow-Practice.html)，用浏览器打开，拆开信封，试着回一句暗号。不用注册，断网也能读，不会发送邮件。

<p align="center">
  <picture>
    <source media="(max-width: 699px), (min-width: 768px) and (max-width: 959px)" srcset="docs/images/readme/letter-mobile.webp">
    <img src="docs/images/readme/letter.webp" width="100%" alt="离线样信《外婆的老照片》。小满打开信封，读到外婆照片的存放位置和暗号「桂花糖」。">
  </picture>
  <br>
  <sub>以上均为 AfterGlow 实际界面截图，人物、信件和交接安排使用演示数据。</sub>
</p>

正式交付前，和亲友一起演练一次。提前保存好纸质交接卡、加密归档和核验过的离线工具 `afterglow-decrypt.html`，即使将来网站停了，也能离线验证来源、解密读信。

<p align="center"><strong>希望你永远用不上它。</strong></p>

## 运行方式

| 我想怎么用 | 运行方式 | Mac 关机时 |
| --- | --- | --- |
| 用自己的电脑托管 | **只用 Mac**，在本机运行网站和伴侣 | 本机服务暂停，重新开机后按规则继续 |
| 寄信不依赖家里的电脑开机 | **服务器 + Mac**，服务器负责计时、核实和发信，Mac 执行本地清单 | 服务器可以继续交付，Mac 重新上线后补领任务 |
| 先写信，以后再接入设备 | **只用服务器**，独立运行网站和邮件交付 | 没有绑定 Mac 时，无法执行本地清单 |

[选择安装包](docs/DOWNLOADS.md) · [查看 v0.3.4 更新](docs/RELEASE-0.3.4.md) · [了解三种运行方式](docs/architecture/LEGACY_AND_AGENT_CONTRACT.md)

## 使用边界

- **超时只表示暂时联系不上。** AfterGlow 无法判定死亡，也不能代替法定遗嘱。跳过见证人须单独确认风险。已寄出或在途的内容可能无法撤回。
- **正文和附件在浏览器里加密。** 服务端仍要处理标题、称呼、邮箱和投递状态，请勿把秘密写在这些位置。使用前请确认站点和前端代码可信。
- **给重要资料留独立备份。** 经双方同意再寄出演练包，和亲友核对暗号。定期检查设备权限、发信服务、见证人和恢复卡。

<details>
<summary>加密、离线恢复与运行限制</summary>

每套实例由一位本人管理。书信、清单和附件采用独立数据密钥加密，并由本人使用 Ed25519 签名。服务端无需取得信匣主密码或正文。通知通道凭据另行保管。浏览器端加密无法抵御被篡改的站点代码。

可使用门限拆卡、依赖体检、紧急撤回码和加密热备。发信服务受理、亲友读到、双方核对暗号是三个不同阶段。请定期演练恢复，并检查证书和外部防回滚记录。

仅用 Mac 时，远程核实需要亲友能访问你的站点。长期断电请另做异地备份和外部监测。初始化后可在正常运行期间切换运行方式，跨主机迁移仍需独立备份和恢复。

</details>

## 快速启动

只想先看看效果，可以[下载演示包](docs/DOWNLOADS.md)。演示使用临时数据库和模拟邮箱，请使用虚构资料。Mac 下载版未经 Apple 公证。

开通和拆信需要浏览器支持 Ed25519。Chrome 请使用 [137 或更高版本](https://developer.chrome.com/release-notes/137)。正式站点使用 HTTPS，本机试用可用回环地址。

### 从源码在本机试用

准备 Go 1.26+、Node.js 22+ 和 npm，在仓库根目录运行以下命令。

```bash
make run-debug
```

打开 `http://127.0.0.1:8080/setup`，用启动日志中的一次性开通码初始化。自行设置了 `AFTERGLOW_BOOTSTRAP_TOKEN` 时，直接使用该值，日志不会显示它。只想试读样信可访问 `http://127.0.0.1:8080/practice`。

调试工作台含模拟时钟、模拟邮箱和演练工具，默认数据库为 `./data/afterglow-debug-v3.db`。保留旧调试库时，可用 `make run-debug DEBUG_DB=./data/try-local.db` 指向新文件。请勿指向正式数据。

<details>
<summary><strong>在 Linux 服务器部署 · Docker 与 Caddy</strong></summary>

准备 Linux 服务器（建议至少 2 核、2 GB 内存）、Docker Engine、Docker Compose v2.24.4+、已解析到服务器的域名和可用的 SMTP 服务。使用 Caddy 自动配置 HTTPS 时，放行 TCP 80、TCP 443 和 UDP 443。

首次安装先创建配置文件，然后编辑 `deploy/.env`，填写 `AFTERGLOW_DOMAIN` 和 SMTP 凭据。备份口令单独离线保管，不要写入 `deploy/.env`。

```bash
[ -e deploy/.env ] || (umask 077 && set -C && cat deploy/.env.example > deploy/.env)
chmod 600 deploy/.env
```

确认配置后再启动。已有站点先核对镜像、数据卷和外部入口，完成备份和恢复演练。

```bash
if [ ! -e /etc/afterglow-backup.pass ] && [ ! -e deploy/.backup.pass ]; then
  (umask 077 && set -C && openssl rand -hex 32 > deploy/.backup.pass) || exit 1
fi
bash deploy/tencent-cloud-deploy.sh
```

使用已有 Nginx 时，保留原反向代理并将 `AFTERGLOW_DOMAIN` 留空以禁用 Caddy。单独设置 `AFTERGLOW_PUBLIC_BASE_URL`、WebAuthn 来源与 RP ID、代理信任和本机端口。对照 [Nginx 示例](deploy/nginx-afterglow.conf.example) 后再运行部署脚本。脚本不会替你改动宿主机的反向代理。

</details>

<details>
<summary><strong>用 Docker 启动独立调试环境</strong></summary>

使用 Docker Compose v2.24.4+，调试工作台使用独立项目、独立卷和 `127.0.0.1:18080`。

```bash
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.debug.yml up --build
```

</details>

<details>
<summary><strong>加密热备与恢复演练</strong></summary>

在线备份默认写入 `/var/backups/afterglow`。恢复演练会核对 SHA-256、验证并解密备份，以只读方式检查数据库和审计链。

```bash
bash deploy/backup-sqlite.sh
printf '请输入要验证的 .agbak 文件完整路径 '
read -r BACKUP_FILE
bash deploy/restore-drill.sh "$BACKUP_FILE"
```

异机恢复还需妥善保管 `/data/afterglow.db.token.key`，或在 `deploy/.env` 中固定 `AFTERGLOW_TOKEN_ENC_KEY`，以便迁移后继续解密原有的一次性报平安和核实链接。

</details>

<details>
<summary><strong>运行测试与部署校验</strong></summary>

```bash
make test
make deploy-validate
```

覆盖前端单测、类型检查、生产打包、后端 `go vet` 和 `go test -race ./...`、嵌入式资源、离线解密互通、部署保护和三种 Compose 配置。只有独立 Compose 命令时，可传入 `COMPOSE_BIN=/path/to/docker-compose`。另见[浏览器实测](docs/RELEASE-0.3.1.md)。

</details>

## 项目文档

- [本机 Agent、Mac 伴侣与 MCP](docs/architecture/LEGACY_AND_AGENT_CONTRACT.md) · [交付流程与恢复演练](docs/architecture/STATE_MACHINE_AND_RECOVERY.md)
- [威胁模型与动作授权](docs/architecture/THREAT_MODEL.md) · [加密、签名与离线解密](docs/architecture/CRYPTO_SPEC.md) · [数据模型与 API](docs/architecture/API_AND_DOMAIN_CONTRACT.md)
- [安全策略与漏洞披露](SECURITY.md) · [法律与平台边界](LEGAL_BOUNDARIES.md)

## 许可协议（License）

AfterGlow 使用自定义源码可用许可 [MIT + NO CLAUDE License](LICENSE)（`LicenseRef-MITNC-1.0`）。该许可排除了 Anthropic 及 Claude 相关主体与模型，不属于 OSI 标准开源许可。具体条款和文本与数据挖掘权利保留请参阅许可原文。
