import type { HealthReport } from "../types";

type Item = HealthReport["items"][number];

// Present past reports and fresh results consistently without rewriting the record.
// Keep unfamiliar details intact, especially failure reasons and quantities.
export function presentHealthItem(item: Item): Item {
  const { key, details } = item;
  switch (key) {
    case "sqlite_integrity":
      return { ...item, label: "数据库完整性", details: details === "PRAGMA integrity_check 通过" ? "完整性检查通过。" : details };
    case "audit_chain":
      return { ...item, label: "操作记录校验", details: details.replace(/^已校验 (\d+) 条不可变事件，序号连续完整$/, "已校验 $1 条记录，序号连续。") };
    case "agent_readiness":
      return { ...item, label: "Mac 伴侣与 AI 助手", details: details
        .replace("尚未绑定 Agent 或本机伴侣（可选扩展能力）", "尚未连接，可按需添加。")
        .replace("个 AGENT 接收人存在活跃遗物授权但缺少未过期的 EXECUTOR 节点", "个本机伴侣仍有交接任务，但没有可用的执行设备。")
        .replace("Agent Webhook 死信", "Webhook 投递失败")
        .replace("查询 Agent 队列失败", "查询设备队列失败")
        .replace("个活跃 Agent 节点，无死信或覆盖缺口", "个连接，无投递失败或缺少执行设备的任务。")
        .replace("个活跃 Agent，其中", "个连接，其中") };
    case "notification_channels_health":
      return { ...item, label: "手机提醒", details: details
        .replace("尚未启用任何国内即时强提醒通道（Bark/企业微信/飞书/钉钉），建议至少配置 1 条防邮件漏看", "尚未添加。建议开启一种手机提醒，以免漏看邮件。")
        .replace("「提醒与保活」", "「手机提醒」") };
    default:
      return item;
  }
}
