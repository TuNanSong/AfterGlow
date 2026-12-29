// AfterGlow 站外独立可用性监控（Cloudflare Worker Cron Trigger）
// 职责：与抗回滚 Watchdog 完全分离。每 5 分钟从公网独立探测主站 /readyz，
// 当主服务器彻底宕机、证书失效或进入 PAUSED_ANOMALY（返回 503）时，从站外直推告警。
//
// 必需 Secrets / Vars：
//   TARGET_READYZ_URL : 例如 https://afterglow.example.com/readyz
//   ALERT_WEBHOOK_URL : 支持 Bark (https://api.day.app/<key>) / 企业微信 / 飞书 / 自定义 Webhook
// 可选 Secrets / KV：
//   UPTIME_KV         : 强烈推荐绑定 KV，连续 2 次失败告警并在恢复时推送通知；若未绑定则单次失败立即告警
//   STATUS_TOKEN      : 若设置，则允许通过 Authorization: Bearer <STATUS_TOKEN> 手动触发一次探测（未授权 GET 仅返回只读状态）

export default {
  async scheduled(_event, env, ctx) {
    ctx.waitUntil(checkTarget(env));
  },
  async fetch(request, env) {
    const authHeader = request.headers.get("Authorization") || "";
    const statusToken = (env.STATUS_TOKEN || "").trim();
    const isAuthorizedManualProbe =
      statusToken.length >= 16 && authHeader === `Bearer ${statusToken}`;

    if (isAuthorizedManualProbe) {
      const result = await checkTarget(env);
      return new Response(JSON.stringify(result, null, 2), {
        headers: { "Content-Type": "application/json; charset=utf-8" },
      });
    }

    // Public GET is strictly read-only so unauthenticated callers cannot mutate KV or trigger alert spam.
    const lastState = env.UPTIME_KV ? (await env.UPTIME_KV.get("last_state")) || "UNKNOWN" : "STATELESS";
    const lastOk = env.UPTIME_KV ? (await env.UPTIME_KV.get("last_ok_utc")) || null : null;
    return new Response(
      JSON.stringify({ ok: true, mode: "read-only", last_state: lastState, last_ok_utc: lastOk }, null, 2),
      { headers: { "Content-Type": "application/json; charset=utf-8" } },
    );
  },
};

async function checkTarget(env) {
  const url = (env.TARGET_READYZ_URL || "").trim();
  if (!url) {
    return { ok: false, error: "TARGET_READYZ_URL not configured" };
  }
  const nowISO = new Date().toISOString();
  let healthy = false;
  let detail = "";

  try {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), 8000);
    const resp = await fetch(url, {
      method: "GET",
      headers: { "User-Agent": "AfterGlow-External-Uptime/1.0" },
      signal: ctrl.signal,
    });
    clearTimeout(timer);
    const body = await resp.text();
    if (resp.status === 200) {
      healthy = true;
      detail = body.slice(0, 200);
    } else {
      detail = `HTTP ${resp.status}: ${body.slice(0, 200)}`;
    }
  } catch (err) {
    detail = err instanceof Error ? err.message : String(err);
  }

  const hasKV = Boolean(env.UPTIME_KV);
  const prevState = hasKV ? (await env.UPTIME_KV.get("last_state")) || "UP" : "UP";
  const failCountRaw = hasKV ? Number((await env.UPTIME_KV.get("fail_count")) || "0") : 0;

  if (healthy) {
    if (hasKV) {
      await env.UPTIME_KV.put("fail_count", "0");
      await env.UPTIME_KV.put("last_state", "UP");
      await env.UPTIME_KV.put("last_ok_utc", nowISO);
    }
    if (prevState === "DOWN") {
      await sendAlert(env, "AfterGlow 主站已恢复在线", `探测恢复正常（${nowISO}）：${url}`);
    }
    return { ok: true, checked_utc: nowISO, detail };
  }

  const nextFails = failCountRaw + 1;
  if (hasKV) {
    await env.UPTIME_KV.put("fail_count", String(nextFails));
  }
  // 绑定 KV 时连续 2 次失败（约 10 分钟）触发告警；未绑定 KV 时退化为单次失败立即告警，避免静默失灵
  const alertThreshold = hasKV ? 2 : 1;
  if (nextFails >= alertThreshold && prevState !== "DOWN") {
    if (hasKV) {
      await env.UPTIME_KV.put("last_state", "DOWN");
    }
    await sendAlert(
      env,
      "AfterGlow 主站离线或异常暂停",
      `连续 ${nextFails} 次探测失败（${nowISO}）\n目标：${url}\n详情：${detail}\n请立即登录服务器检查容器、证书或磁盘状态。`,
    );
  }
  return { ok: false, checked_utc: nowISO, fail_count: nextFails, detail };
}

async function sendAlert(env, title, body) {
  const hook = (env.ALERT_WEBHOOK_URL || "").trim();
  if (!hook) return;
  const isBark = hook.includes("api.day.app/");
  const isWeCom = hook.includes("qyapi.weixin.qq.com");
  const isFeishu = hook.includes("open.feishu.cn");

  let payload;
  if (isBark) {
    payload = { title, body, level: "timeSensitive", group: "AfterGlow" };
  } else if (isWeCom) {
    payload = { msgtype: "text", text: { content: `${title}\n${body}` } };
  } else if (isFeishu) {
    payload = { msg_type: "text", content: { text: `${title}\n${body}` } };
  } else {
    payload = { title, body, source: "afterglow-uptime-monitor" };
  }

  await fetch(hook, {
    method: "POST",
    headers: { "Content-Type": "application/json; charset=utf-8" },
    body: JSON.stringify(payload),
  }).catch(() => undefined);
}
