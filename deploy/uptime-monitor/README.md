# AfterGlow 站外独立可用性监控（Uptime Monitor）

> **为什么需要它？**  
> 当你的主服务器彻底宕机、停电或欠费停机时，主站自身无法发送任何告警邮件或推送。  
> 仓库中另一份 `deploy/watchdog/` 是**抗回滚锚点**，而本目录是**站外可用性监控**——两者职责完全分离，共同组成生产级双保险。

## 快速部署（Cloudflare Workers 免费层，约 2 分钟）

1. 在 `deploy/uptime-monitor/` 目录新建 `wrangler.toml`：

```toml
name = "afterglow-uptime"
main = "cloudflare-uptime-worker.js"
compatibility_date = "2026-01-01"

[triggers]
crons = ["*/5 * * * *"]

[vars]
TARGET_READYZ_URL = "https://你的域名/readyz"
```

2. 创建 KV 命名空间并绑定为 `UPTIME_KV`（用于连续 2 次失败防抖与恢复通知）：

```bash
npx wrangler kv namespace create UPTIME_KV
```

3. 配置告警通道（支持 Bark、企业微信、飞书或自定义 Webhook）：

```bash
npx wrangler secret put ALERT_WEBHOOK_URL
# 例如输入：https://api.day.app/<你的BarkKey>
npx wrangler deploy
```

> 也可直接使用 UptimeRobot / Better Stack 监控 `https://你的域名/readyz`（期望 HTTP 200），无需部署代码。
