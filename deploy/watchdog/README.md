# AfterGlow 独立抗回滚边缘看门狗（Cloudflare Workers 免费层）

本目录提供与 AfterGlow 后端 `HTTPAnchorClient` 完全协议兼容的独立外部抗回滚看门狗节点，零服务器维护成本，部署在 Cloudflare Workers 免费额度上即可防御主节点数据库快照回滚与审计链分叉。

## 3 步部署

```bash
cd deploy/watchdog

# 1. 创建持久化 KV 命名空间并填入 wrangler.toml
npx wrangler kv namespace create AFTERGLOW_ANCHOR_KV

# 2. 设置高熵共享密钥（至少 32 位随机字符，与 AfterGlow 控制台「外部备份节点」填入同一密钥）
npx wrangler secret put ANCHOR_SECRET

# 3. 发布上线
npx wrangler deploy
```

部署完成后，在 AfterGlow 控制台 **「安全与体检 → 外部备份 → 添加节点」** 中：
- 节点类型选 **边缘节点（FREE_EDGE）**
- 地址填你的 Worker 域名（如 `https://afterglow-watchdog.<你的子域>.workers.dev`）
- 共享密钥填第 2 步设置的 `ANCHOR_SECRET`，点击「立即同步」即可生效。
