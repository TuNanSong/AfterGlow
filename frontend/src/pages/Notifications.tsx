import { useState } from "react";
import type { FormEvent } from "react";
import { Link, useOutletContext } from "react-router-dom";
import {
  ArrowUpRight, ChevronDown, Download, Laptop,
  Plus, RefreshCw, Send, Smartphone, Terminal, Trash2,
} from "lucide-react";
import { api, isUncertainNetworkError, saveBlob } from "../lib/api";
import { channelMutation, channelTestProblem, deliveryFeedback } from "./notificationFeedback";
import { usePageDraft } from "../lib/navigationGuard";
import { cx, errorMessage, formatDate, formatDuration, useAsyncData } from "../lib/utils";
import type {
  EvidenceStrengthReport, HealthReport, NotificationChannel, NotificationDelivery,
  NotifyChannelKind, NotifyStageFilter, PassiveSourceKind, PassiveToken, PulseOverview,
} from "../types";
import { WatchNav } from "../components/SectionNav";
import { useAuth } from "../components/AuthContext";
import { useToast } from "../components/Toast";
import {
  Button, Disclosure, ErrorState, Field, Modal, Notice,
  PageHeader, SecretDisplay, StatusDot,
} from "../components/ui";

interface ConsoleOutletContext {
  refreshOverview: () => Promise<void>;
  overview: PulseOverview | null;
}

interface ChannelKindSpec {
  kind: NotifyChannelKind;
  shortName: string;
  guideUrl?: { label: string; href: string };
  guideSteps: string[];
  endpointLabel: string;
  endpointPlaceholder: string;
  endpointRequired: boolean;
  secretLabel?: string;
  secretPlaceholder?: string;
  secretRequired?: boolean;
  extraKey?: string;
  extraLabel?: string;
  extraPlaceholder?: string;
}

const channelSpecs: ChannelKindSpec[] = [
  {
    kind: "DINGTALK",
    shortName: "钉钉",
    guideSteps: [
      "在钉钉群添加自定义机器人，安全设置务必勾选「加签」。",
      "分别复制 Webhook 地址与 SEC 开头的加签密钥填入下方。",
    ],
    endpointLabel: "钉钉机器人地址",
    endpointPlaceholder: "https://oapi.dingtalk.com/robot/send?access_token=...",
    endpointRequired: true,
    secretLabel: "加签密钥（必填，SEC 开头）",
    secretPlaceholder: "粘贴 SEC 开头的加签密钥",
    secretRequired: true,
  },
  {
    kind: "FEISHU",
    shortName: "飞书",
    guideSteps: [
      "在飞书提醒群添加自定义机器人，复制 Webhook 地址。",
      "如开启签名校验，把密钥填入下方选填框。",
    ],
    endpointLabel: "飞书机器人地址",
    endpointPlaceholder: "https://open.feishu.cn/open-apis/bot/v2/hook/...",
    endpointRequired: true,
    secretLabel: "签名密钥（可选）",
    secretPlaceholder: "未开启可留空",
  },
  {
    kind: "SERVERCHAN",
    shortName: "Server酱",
    guideUrl: { label: "sct.ftqq.com", href: "https://sct.ftqq.com" },
    guideSteps: [
      "微信扫码登录并绑定推送通道。",
      "复制 SendKey 粘贴到下方保存即可。",
    ],
    endpointLabel: "自建接口覆盖（留空用官方地址）",
    endpointPlaceholder: "留空即可",
    endpointRequired: false,
    secretLabel: "SendKey",
    secretPlaceholder: "SCT... 或 sctp1234t...",
    secretRequired: true,
  },
  {
    kind: "BARK",
    shortName: "Bark",
    guideSteps: [
      "App Store 下载「Bark」，在系统通知中开启「关键提醒」。",
      "复制 Bark 推送地址粘贴到下方保存即可。",
    ],
    endpointLabel: "Bark 推送地址",
    endpointPlaceholder: "https://api.day.app/你的Key",
    endpointRequired: true,
    extraKey: "sound",
    extraLabel: "提示音（可选）",
    extraPlaceholder: "例如：alarm / glass",
  },
  {
    kind: "WECOM",
    shortName: "企业微信",
    guideSteps: [
      "在企业微信自建提醒群，点右上角「…」→「添加群机器人」。",
      "复制 Webhook 地址粘贴到下方即可。",
    ],
    endpointLabel: "企业微信机器人地址",
    endpointPlaceholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...",
    endpointRequired: true,
  },
  {
    kind: "PUSHPLUS",
    shortName: "PushPlus（微信）",
    guideUrl: { label: "www.pushplus.plus", href: "https://www.pushplus.plus" },
    guideSteps: [
      "微信扫码登录并关注公众号。",
      "复制顶部 Token 粘贴到下方即可。",
    ],
    endpointLabel: "自建接口覆盖（留空用官方地址）",
    endpointPlaceholder: "留空即可",
    endpointRequired: false,
    secretLabel: "PushPlus Token",
    secretPlaceholder: "粘贴复制好的 Token",
    secretRequired: true,
    extraKey: "topic",
    extraLabel: "群组 Topic（可选，留空仅发给自己）",
    extraPlaceholder: "留空只发给自己",
  },
  {
    kind: "SMS_VOICE_WEBHOOK",
    shortName: "短信 / 电话网关",
    guideSteps: [
      "填入第三方短信或语音外呼中转服务的 HTTPS 触发地址。",
    ],
    endpointLabel: "HTTPS 网关地址",
    endpointPlaceholder: "https://your-gateway.example.com/alert-call",
    endpointRequired: true,
    secretLabel: "签名密钥（可选）",
    secretPlaceholder: "可选",
    extraKey: "phone",
    extraLabel: "目标手机号（可选）",
    extraPlaceholder: "+8613800138000",
  },
  {
    kind: "CUSTOM_WEBHOOK",
    shortName: "自定义 Webhook",
    guideSteps: [
      "填入接收 HTTPS POST JSON 的地址即可。",
    ],
    endpointLabel: "HTTPS Webhook 地址",
    endpointPlaceholder: "https://hooks.example.com/afterglow",
    endpointRequired: true,
    secretLabel: "签名密钥（可选）",
    secretPlaceholder: "可选",
  },
];

const stageFilterShortLabels: Record<NotifyStageFilter, string> = {
  ALL: "全阶段提醒",
  WARNING: "预警与常规体检",
  GRACE: "冷静期起",
  URGENT: "仅紧急阶段",
};

const stageFilterLabels: Record<NotifyStageFilter, string> = {
  ALL: "全部阶段都提醒（推荐）",
  WARNING: "超时预警与常规体检",
  GRACE: "冷静期、紧急提醒与紧急体检",
  URGENT: "紧急提醒与紧急体检",
};

const deliveryStatusLabels: Record<string, string> = {
  PENDING: "等待发送",
  IN_FLIGHT: "发送中",
  DELIVERED: "服务商已受理",
  FAILED_RETRYING: "等待重试",
  DEAD_LETTER: "已停止重试",
  CANCELLED: "已取消",
};

const stageShortLabels: Record<string, string> = {
  WARNING: "超时提醒",
  GRACE: "冷静期",
  VERIFICATION: "亲友核实",
  OBJECTION_WINDOW: "最终异议期",
  PAUSED_ANOMALY: "安全暂停",
  TEST: "测试消息",
  URGENT: "紧急提醒",
  HEALTH: "系统体检",
  HEALTH_URGENT: "紧急体检",
};

const passivePresets: Array<{
  source: PassiveSourceKind;
  title: string;
  desc: string;
  defaultLabel: string;
  icon: "phone" | "mac" | "other";
}> = [
  {
    source: "IOS_SHORTCUT",
    title: "iPhone 无感自动报平安",
    desc: "通过系统快捷指令，在指定场景发出续期请求",
    defaultLabel: "我的 iPhone 无感报平安",
    icon: "phone",
  },
  {
    source: "MAC_DAEMON",
    title: "Mac 定时脚本",
    desc: "登录后每 12 小时定时请求续期，不检测本人是否在用电脑",
    defaultLabel: "我的 Mac 自动报平安",
    icon: "mac",
  },
  {
    source: "ANDROID_AUTO",
    title: "安卓 / 其他脚本",
    desc: "用于 Tasker、MacroDroid、Windows 或自建脚本",
    defaultLabel: "其他设备自动报平安",
    icon: "other",
  },
];

const sourceKindLabels: Record<string, string> = {
  IOS_SHORTCUT: "iPhone 快捷指令",
  MAC_DAEMON: "Mac 电脑",
  ANDROID_AUTO: "安卓自动化",
  WINDOWS_DAEMON: "Windows 电脑",
  GITHUB_ACTIVITY: "GitHub 足迹",
  RSS_FEED: "RSS 足迹",
  BILIBILI_PUBLIC: "B站动态",
  CUSTOM: "自定义设备",
};

interface IssuedPassiveTokenResp {
  id: string;
  label: string;
  source_kind: string;
  bearer_token: string;
  endpoint_url: string;
  curl_example: string;
  note: string;
}

function shellQuote(s: string): string {
  return `'${s.replace(/'/g, `'"'"'`)}'`;
}

function buildMacKeepAliveScript(endpoint: string, token: string): string {
  return [
    "#!/usr/bin/env bash",
    "set -euo pipefail",
    "",
    'echo "正在测试连接 AfterGlow 自动报平安..."',
    `ENDPOINT=${shellQuote(endpoint)}`,
    `TOKEN=${shellQuote(token)}`,
    'mkdir -p "$HOME/.afterglow" && chmod 700 "$HOME/.afterglow"',
    'cat > "$HOME/.afterglow/keepalive.sh" <<EOF',
    "#!/usr/bin/env bash",
    'curl -fsS --max-time 15 -X POST "$ENDPOINT" -H "Authorization: Bearer $TOKEN" >/dev/null',
    "EOF",
    'chmod 700 "$HOME/.afterglow/keepalive.sh"',
    '"$HOME/.afterglow/keepalive.sh"',
    'echo "✓ 服务器已受理本次续期请求，请到控制台核对。"',
    "",
    'PLIST="$HOME/Library/LaunchAgents/com.afterglow.keepalive.plist"',
    'mkdir -p "$HOME/Library/LaunchAgents"',
    'cat > "$PLIST" <<EOF',
    '<?xml version="1.0" encoding="UTF-8"?>',
    '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">',
    '<plist version="1.0"><dict>',
    "  <key>Label</key><string>com.afterglow.keepalive</string>",
    "  <key>ProgramArguments</key><array><string>/bin/bash</string><string>$HOME/.afterglow/keepalive.sh</string></array>",
    "  <key>RunAtLoad</key><true/>",
    "  <key>StartInterval</key><integer>43200</integer>",
    "</dict></plist>",
    "EOF",
    'launchctl unload "$PLIST" 2>/dev/null || true',
    'launchctl load "$PLIST"',
    'echo "✓ 已启用定时请求。仍需定期主动报平安，并在口令到期前更新。"',
    'echo "按任意键关闭此窗口..."',
    "read -n 1 -s -r || true",
    "",
  ].join("\n");
}

type ChannelDraft = {
  label: string; stageFilter: NotifyStageFilter; endpointURL: string; secretToken: string; extraVal: string;
};
type DeviceDraft = { label: string; ttl: string };

function hasChannelEdits(draft: ChannelDraft, spec: ChannelKindSpec, editing: NotificationChannel | null) {
  return draft.label !== (editing?.label ?? spec.shortName.split("（")[0]) ||
    draft.stageFilter !== (editing?.stage_filter ?? "ALL") ||
    Boolean(draft.endpointURL || draft.secretToken || draft.extraVal);
}

function hasDeviceEdits(source: PassiveSourceKind, label: string, ttl: string) {
  return label !== passivePresets.find(p => p.source === source)?.defaultLabel || Number(ttl) !== 180;
}

export default function Notifications() {
  const { bootstrap } = useAuth();
  const { toast } = useToast();
  const outlet = useOutletContext<ConsoleOutletContext | null>();
  const debugMode = outlet?.overview?.debug_mode === true;
  const evidence = useAsyncData(() => api<EvidenceStrengthReport>("/api/v1/pulse/evidence-strength"), []);
  const health = useAsyncData(() => api<HealthReport[]>("/api/v1/health/reports"), []);
  const channels = useAsyncData(() => api<NotificationChannel[]>("/api/v1/notifications/channels"), []);
  const deliveries = useAsyncData(() => api<NotificationDelivery[]>("/api/v1/notifications/deliveries?limit=20"), []);
  const tokens = useAsyncData(() => api<PassiveToken[]>("/api/v1/passive-tokens"), []);

  const [createOpen, setCreateOpen] = useState(false);
  const [editingChannel, setEditingChannel] = useState<NotificationChannel | null>(null);
  const [replaceDestination, setReplaceDestination] = useState(false);
  const showRouteFields = !editingChannel || replaceDestination;
  const [showChannelPicker, setShowChannelPicker] = useState(true);
  const [kind, setKind] = useState<NotifyChannelKind>("DINGTALK");
  const [label, setLabel] = useState("钉钉");
  const [stageFilter, setStageFilter] = useState<NotifyStageFilter>("ALL");
  const [endpointURL, setEndpointURL] = useState("");
  const [secretToken, setSecretToken] = useState("");
  const [extraVal, setExtraVal] = useState("");
  const [channelBusy, setChannelBusy] = useState("");
  const [channelError, setChannelError] = useState("");
  // Keep new destinations separate, in memory for this one dialog only.
  const [channelDrafts, setChannelDrafts] = useState<Partial<Record<NotifyChannelKind, ChannelDraft>>>({});

  const [tokenSource, setTokenSource] = useState<PassiveSourceKind>("IOS_SHORTCUT");
  const [tokenLabel, setTokenLabel] = useState(passivePresets[0].defaultLabel);
  const [deviceDrafts, setDeviceDrafts] = useState<Partial<Record<PassiveSourceKind, DeviceDraft>>>({});
  const [tokenTTL, setTokenTTL] = useState("180");
  const [tokenBusy, setTokenBusy] = useState("");
  const [tokenError, setTokenError] = useState("");
  const [issuedToken, setIssuedToken] = useState<IssuedPassiveTokenResp | null>(null);
  const [passiveOpen, setPassiveOpen] = useState(false);
  const [deleteChannelTarget, setDeleteChannelTarget] = useState<NotificationChannel | null>(null);
  const [revokeTokenTarget, setRevokeTokenTarget] = useState<PassiveToken | null>(null);

  const spec = channelSpecs.find((s) => s.kind === kind) ?? channelSpecs[0];
  const currentChannel = { label, stageFilter, endpointURL, secretToken, extraVal };
  const channelChanged = hasChannelEdits(currentChannel, spec, editingChannel);
  const deviceChanged = hasDeviceEdits(tokenSource, tokenLabel, tokenTTL);
  const isReminderDirty =
    (createOpen && (replaceDestination || channelChanged || Object.keys(channelDrafts).length > 0)) ||
    (passiveOpen && (deviceChanged || Object.keys(deviceDrafts).length > 0));
  const isSaving = channelBusy === "save" || tokenBusy === "create";
  usePageDraft(isSaving ? "saving" : isReminderDirty && "reminder");

  function refreshChannels() {
    evidence.reload();
    channels.reload();
    deliveries.reload();
  }

  function refreshAll() {
    refreshChannels();
    tokens.reload();
    void outlet?.refreshOverview();
  }

  function resetChannelForm(nextKind: NotifyChannelKind = "DINGTALK") {
    const nextSpec = channelSpecs.find((s) => s.kind === nextKind) ?? channelSpecs[0];
    setKind(nextSpec.kind);
    setLabel(nextSpec.shortName.split("（")[0]);
    setStageFilter("ALL");
    setEndpointURL("");
    setSecretToken("");
    setExtraVal("");
    setChannelError("");
  }

  function switchChannel(next: NotifyChannelKind) {
    if (next === kind) return;
    const draft = channelDrafts[next];
    const others = { ...channelDrafts };
    delete others[next];
    if (channelChanged) others[kind] = currentChannel;
    setChannelDrafts(others);
    if (!draft) return resetChannelForm(next);
    setKind(next);
    setLabel(draft.label);
    setStageFilter(draft.stageFilter);
    setEndpointURL(draft.endpointURL);
    setSecretToken(draft.secretToken);
    setExtraVal(draft.extraVal);
    setChannelError("");
  }

  function closeChannelModal() {
    setChannelDrafts({});
    setCreateOpen(false);
    setEditingChannel(null);
    setReplaceDestination(false);
    resetChannelForm();
  }

  function openCreateModal(presetKind?: NotifyChannelKind) {
    if (channelBusy) return;
    resetChannelForm(presetKind ?? "DINGTALK");
    setShowChannelPicker(!presetKind);
    setCreateOpen(true);
  }

  function openChannelEditor(channel: NotificationChannel) {
    if (channelBusy) return;
    resetChannelForm(channel.kind);
    setShowChannelPicker(false);
    setEditingChannel(channel);
    setReplaceDestination(false);
    setLabel(channel.label);
    setStageFilter(channel.stage_filter);
    setCreateOpen(true);
  }

  async function sendTest(id: string, saved = false) {
    const prefix = saved ? "通道已保存。" : "";
    try {
      const res = await api<{ ok?: boolean; error?: string }>(
        `/api/v1/notifications/channels/${encodeURIComponent(id)}/test`,
        { method: "POST" },
      );
      if (res?.ok === true) {
        toast(`${prefix}已受理，请核对手机。`);
      } else {
        toast(`${prefix}${res?.error || "回执异常，请核对接收端。"}`, "error");
      }
    } catch (reason) {
      toast(prefix + channelTestProblem(reason), "error");
    }
  }

  async function submitChannel(event: FormEvent) {
    event.preventDefault();
    if (channelBusy) return;
    setChannelError("");
    if (showRouteFields) {
      if (spec.endpointRequired && !endpointURL.trim()) return setChannelError(`请先填写${spec.endpointLabel}`);
      if (spec.secretRequired && !secretToken.trim()) return setChannelError(`请先填写${spec.secretLabel}`);
    }
    setChannelBusy("save");
    try {
      const path = "/api/v1/notifications/channels";
      const payload = channelMutation({
        label: label.trim() || spec.shortName.split("（")[0],
        kind, stageFilter, endpoint: endpointURL, secret: secretToken, extraKey: spec.extraKey, extraValue: extraVal,
      }, editingChannel, replaceDestination);
      const channel = await api<NotificationChannel>(
        editingChannel ? `${path}/${encodeURIComponent(editingChannel.id)}` : path,
        { method: editingChannel ? "PATCH" : "POST", body: JSON.stringify(payload) },
      );
      closeChannelModal();
      if (showRouteFields) {
        setChannelBusy(`test:${channel.id}`);
        channels.reload();
        await sendTest(channel.id, true);
      } else {
        toast("提醒已更新");
      }
      refreshAll();
    } catch (reason) {
      if (isUncertainNetworkError(reason)) {
        closeChannelModal();
        refreshAll();
        toast("保存结果未知，请先核对列表。", "error");
      } else {
        setChannelError(errorMessage(reason));
      }
    } finally {
      setChannelBusy("");
    }
  }

  async function toggleChannel(ch: NotificationChannel) {
    setChannelBusy(`toggle:${ch.id}`);
    try {
      await api(`/api/v1/notifications/channels/${encodeURIComponent(ch.id)}`, {
        method: "PATCH",
        body: JSON.stringify({ enabled: !ch.enabled }),
      });
      toast(ch.enabled ? `已暂停「${ch.label}」` : `已启用「${ch.label}」`);
      refreshAll();
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setChannelBusy("");
    }
  }

  async function testChannel(ch: NotificationChannel) {
    if (channelBusy) return;
    setChannelBusy(`test:${ch.id}`);
    try {
      await sendTest(ch.id);
      refreshAll();
    } finally {
      setChannelBusy("");
    }
  }

  async function confirmDeleteChannel() {
    if (!deleteChannelTarget) return;
    const ch = deleteChannelTarget;
    setChannelBusy(`del:${ch.id}`);
    try {
      await api(`/api/v1/notifications/channels/${encodeURIComponent(ch.id)}`, { method: "DELETE" });
      setDeleteChannelTarget(null);
      toast(`已删除「${ch.label}」`);
      refreshAll();
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setChannelBusy("");
    }
  }

  async function createPassiveToken(event: FormEvent) {
    event.preventDefault();
    if (tokenBusy) return;
    const ttlDays = Number(tokenTTL);
    const preset = passivePresets.find((p) => p.source === tokenSource);
    const finalLabel = tokenLabel.trim() || preset?.defaultLabel || "自动报平安设备";
    if (!Number.isInteger(ttlDays) || ttlDays < 1 || ttlDays > 365) {
      return setTokenError("有效期须为 1 至 365 天");
    }
    setTokenBusy("create");
    setTokenError("");
    try {
      const issued = await api<IssuedPassiveTokenResp>("/api/v1/passive-tokens", {
        method: "POST",
        body: JSON.stringify({
          label: finalLabel,
          source_kind: tokenSource,
          ttl_days: ttlDays,
        }),
      });
      setIssuedToken(issued);
      setPassiveOpen(false);
      setTokenTTL("180");
      if (preset) setTokenLabel(preset.defaultLabel);
      refreshAll();
    } catch (reason) {
      setTokenError(errorMessage(reason));
    } finally {
      setTokenBusy("");
    }
  }

  async function confirmRevokeToken() {
    if (!revokeTokenTarget) return;
    const tok = revokeTokenTarget;
    setTokenBusy(`revoke:${tok.id}`);
    try {
      await api(`/api/v1/passive-tokens/${encodeURIComponent(tok.id)}`, { method: "DELETE" });
      setRevokeTokenTarget(null);
      toast(`已停用「${tok.label}」`);
      refreshAll();
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setTokenBusy("");
    }
  }

  const ev = evidence.data;
  const channelList = channels.data ?? [];
  const loadingChannels = channels.loading && !channels.data;
  // Use the overview only to reserve space. It cannot tell us which channels
  // are paused, or whether any of them can deliver a notification.
  const pendingRows = loadingChannels ? Math.min(4, outlet?.overview?.enabled_notify_channel_count ?? 0) : 0;
  const enabledChannelCount = channelList.filter((ch) => ch.enabled).length;
  const verifiedChannelCount = channelList.filter((ch) => ch.enabled && ch.last_status === "OK").length;
  const failedChannelCount = channelList.filter((ch) => ch.enabled && ch.last_status === "ERROR").length;
  const deliveryList = deliveries.data ?? [];
  const retryCount = deliveryList.filter((row) => row.status === "FAILED_RETRYING").length;
  const stoppedCount = deliveryList.filter((row) => row.status === "DEAD_LETTER").length;
  const passiveLimit = outlet?.overview?.pulse.max_passive_streak_sec;
  const tokenList = tokens.data ?? [];
  const serverNowMs = outlet?.overview?.server_time_utc && Number.isFinite(Date.parse(outlet.overview.server_time_utc))
    ? Date.parse(outlet.overview.server_time_utc)
    : Date.now();
  const activeTokens = tokenList.filter((tok) => {
    if (tok.revoked_utc) return false;
    const expiresMs = tok.expires_utc ? Date.parse(tok.expires_utc) : NaN;
    return !Number.isFinite(expiresMs) || expiresMs > serverNowMs;
  });
  const reportedTokensCount = activeTokens.filter((tok) => {
    const age = serverNowMs - Date.parse(tok.last_used_utc);
    return Number.isFinite(age) && age >= 0 && age <= 7 * 86400000;
  }).length;
  const passiveEndpoint = new URL("/api/v1/pulse/passive-checkin", window.location.origin).toString();
  const isLocalOrigin = ["localhost", "127.0.0.1", "::1"].includes(window.location.hostname);

  const latestSmtpProbe = health.error ? undefined : health.data?.[0]?.items?.find((item) => item.key === "tls_smtp_probe");
  const emailTone: "green" | "amber" | "red" | "neutral" = latestSmtpProbe
    ? latestSmtpProbe.status === "OK"
      ? "green"
      : latestSmtpProbe.status === "FAIL"
        ? "red"
        : "amber"
    : "neutral";
  const emailNote = latestSmtpProbe
    ? latestSmtpProbe.status === "OK"
      ? "体检通过"
      : latestSmtpProbe.status === "FAIL"
        ? "体检异常"
        : "建议复查"
    : health.error ? "体检记录未加载" : "待体检";
  const passkeyCount = ev?.passkey_count ?? (bootstrap?.passkey_available ? 1 : 0);
  const hasDeliveryProblem = failedChannelCount > 0 || emailTone === "red";
  const waitingForChannels = channels.error || channels.loading;
  const evTone: "green" | "amber" | "red" | "neutral" = hasDeliveryProblem
    ? "red"
    : waitingForChannels || !enabledChannelCount ? "neutral" : verifiedChannelCount > 0 ? "green" : "amber";
  const evBadgeLabel = hasDeliveryProblem
    ? "通道异常"
    : waitingForChannels ? "待核对" : !enabledChannelCount ? "未开启手机提醒" : verifiedChannelCount === 0 ? "待测试" : "服务商已受理";

  const summaryItems = [
    {
      target: "/settings?tab=security&section=health",
      label: "证书与邮件",
      tone: emailTone,
      note: emailNote,
    },
    {
      target: "phone-alerts",
      label: "手机强提醒",
      tone: (failedChannelCount > 0 ? "red" : verifiedChannelCount > 0 ? "green" : enabledChannelCount > 0 ? "amber" : "neutral"),
      note: channels.error
        ? "状态未知"
        : failedChannelCount > 0
          ? `${failedChannelCount} 路投递失败`
          : verifiedChannelCount > 0
            ? `${verifiedChannelCount} 路有回执`
            : enabledChannelCount > 0
              ? `${enabledChannelCount} 路待测试`
              : "待接入",
    },
    {
      target: "automatic-checkin",
      label: "自动报平安",
      tone: (reportedTokensCount > 0 ? "green" : activeTokens.length > 0 ? "amber" : "neutral"),
      note: tokens.error
        ? "状态未知"
        : reportedTokensCount > 0
          ? `${reportedTokensCount} 台近期上报`
          : activeTokens.length > 0
            ? `${activeTokens.length} 台待上报`
            : "可选",
    },
    {
      target: "/settings#passkey",
      label: "通行密钥",
      tone: (passkeyCount > 0 ? "green" : "neutral"),
      note: passkeyCount > 0 ? `已绑定 ${passkeyCount} 把` : "未绑定",
    },
  ] as const;

  return (
    <div className="page-enter space-y-6 max-[440px]:[&_.ag-page-actions]:w-full">
      <WatchNav />
      <PageHeader
        title="提醒与自动报平安"
        actions={channelList.length > 0 || pendingRows > 0 ? (
          <>
            <Button
              variant="secondary"
              className="w-11"
              aria-label="刷新状态"
              title="刷新状态"
              disabled={loadingChannels}
              loading={channels.isRefreshing || deliveries.isRefreshing}
              onClick={refreshChannels}
            >
              {!(channels.isRefreshing || deliveries.isRefreshing) && <RefreshCw size={15} />}
            </Button>
            <Button className="max-[440px]:flex-1" disabled={loadingChannels || Boolean(channelBusy)} onClick={() => openCreateModal()}>
              <Plus size={15} />添加提醒
            </Button>
          </>
        ) : null}
      />

      {evidence.error ? (
        <ErrorState message={`配置概览加载失败。${evidence.error}`} retry={evidence.reload} />
      ) : (
        <section className="card p-4 sm:p-6" aria-label="提醒配置" aria-busy={!ev}>
          <details className="group">
            <summary className="block min-h-11 cursor-pointer list-none rounded-[var(--radius-control)] py-2 [&::-webkit-details-marker]:hidden">
              <span className="flex items-center justify-between gap-2">
                <span className="inline-flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 max-[360px]:gap-x-1 sm:gap-x-3">
                  <span className="font-serif-cn text-[18px] font-medium leading-6 text-[#14161f] sm:text-[19px]">配置概览</span>
                  {ev ? <StatusDot tone={evTone}>{evBadgeLabel}</StatusDot> : <span aria-hidden="true" className="h-3 w-12 rounded bg-[#ebe5dc]" />}
                </span>
                <span className="inline-flex shrink-0 items-center gap-2 text-[13px] tabular-nums text-[#646875]">
                  <ChevronDown aria-hidden="true" size={16} className="transition-transform group-open:rotate-180" />
                </span>
              </span>
            </summary>
            <div className="mt-3 mb-4 rounded-[10px] bg-[var(--paper-inset)] p-4 text-[13px] leading-5 sm:p-5">
              <div className="flex items-center justify-between gap-3">
                <h3 className="font-medium text-[#14161f]">配置评分依据</h3>
                {ev && <span className="tabular-nums text-[var(--color-ink-secondary)]">配置评分 {ev.score} / 100</span>}
              </div>
              {ev ? (
                <dl className="mt-3 grid gap-3 lg:grid-cols-3 lg:gap-5">
                  {ev.dimensions.map((dim) => (
                    <div key={dim.key}>
                      <dt className="flex flex-wrap items-baseline justify-between gap-x-2 text-[#4a4e5c]">
                        <span>{dim.label}</span>
                        <span className="tabular-nums">{dim.score} / {dim.max_score}</span>
                      </dt>
                      <dd className="mt-1 text-[#646875]">{dim.summary}</dd>
                    </div>
                  ))}
                </dl>
              ) : <span className="text-[#646875]">正在加载…</span>}
            </div>
          </details>
          <nav aria-label="前往设置" className="mt-2 grid grid-cols-2 gap-x-2 gap-y-3 sm:mt-3 sm:grid-cols-4 sm:gap-x-3">
            {summaryItems.map(({ target, label, tone, note }) => {
              const inside = (
                <>
                  <span className="inline-flex items-center gap-1 text-[13px] leading-5 text-[var(--color-ink-muted)]">
                    {label}<ArrowUpRight size={13} aria-hidden="true" />
                  </span>
                  {ev ? <StatusDot tone={tone} className="font-medium">{note}</StatusDot> :
                    <span aria-hidden="true" className="h-4 w-16 rounded bg-[var(--paper-inset)]" />}
                </>
              );
              const style = "flex min-h-11 flex-col items-start gap-1 rounded-[var(--radius-control)] py-1.5 text-left transition-colors hover:bg-[var(--paper-inset)]";
              return target.startsWith("/") ? (
                <Link key={target} to={target} className={style}>{inside}</Link>
              ) : (
                <button key={target} type="button" className={style} onClick={() => {
                  const panel = document.getElementById(target);
                  panel?.focus({ preventScroll: true });
                  panel?.scrollIntoView({ block: "start" });
                }}>{inside}</button>
              );
            })}
          </nav>
        </section>
      )}

      <section id="phone-alerts" tabIndex={-1} aria-label="手机提醒" aria-busy={loadingChannels} className="scroll-mt-24 space-y-4">
        {pendingRows > 0 ? (
          <div className="space-y-3" role="status" aria-label="正在加载提醒">
            {Array.from({ length: pendingRows }, (_, i) => (
              <div key={i} aria-hidden="true" className="card flex flex-col justify-between gap-3 p-4 sm:gap-5 sm:p-6 lg:flex-row lg:items-center">
                <div className="flex h-11 flex-1 flex-col justify-center gap-2 md:flex-auto">
                  <span className="h-4 w-24 rounded bg-[#ebe5dc]" />
                  <span className="h-3 w-40 rounded bg-[#f2ede4]" />
                </div>
                <div className="h-10 w-44 rounded bg-[#f2ede4] sm:h-9" />
              </div>
            ))}
          </div>
        ) : channels.error ? (
          <ErrorState message={channels.error} retry={channels.reload} />
        ) : channelList.length === 0 ? (
          <div className="card space-y-4 p-4 sm:space-y-5 sm:p-6">
            <h2 className="font-serif-cn text-[18px] font-medium leading-6 text-[#14161f] sm:text-[19px]">
              {loadingChannels ? "正在加载提醒…" : "选择提醒方式"}
            </h2>
            <div className="grid auto-rows-fr grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-4">
              {channelSpecs.map((item) => (
                <button
                  key={item.kind}
                  type="button"
                  disabled={loadingChannels || Boolean(channelBusy)}
                  aria-hidden={loadingChannels}
                  onClick={() => openCreateModal(item.kind)}
                  className="flex min-h-14 items-center justify-between gap-1.5 rounded-[10px] bg-[#f7f4ee] px-3 py-2 text-left text-[13px] font-medium leading-5 text-[#14161f] transition-colors hover:bg-[#efe9dd] disabled:opacity-60 sm:px-4 sm:text-sm"
                >
                  <span className={cx("min-w-0 break-words", loadingChannels && "rounded bg-[#ebe5dc] text-transparent")}>{item.shortName}</span>
                  <Plus size={15} aria-hidden="true" className={cx("shrink-0 text-[#646875]", loadingChannels && "invisible")} />
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="space-y-3 sm:space-y-5">
            {channelList.map((ch) => {
              const kindLabel = channelSpecs.find((s) => s.kind === ch.kind)?.shortName ?? ch.kind;
              const channelStatus = !ch.enabled
                ? { tone: "neutral" as const, label: "已暂停" }
                : ch.last_status === "ERROR"
                  ? { tone: "red" as const, label: "投递失败" }
                  : ch.last_status === "OK"
                    ? { tone: "green" as const, label: "服务商已受理" }
                    : { tone: "amber" as const, label: "待测试" };
              return (
                <div key={ch.id} className="card flex flex-col justify-between gap-3 p-4 sm:gap-5 sm:p-6 lg:flex-row lg:items-center">
                  <div className="min-w-0 flex-1 space-y-2">
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
                      <h2 className="font-serif-cn break-words text-[18px] font-medium leading-6 text-[#14161f] sm:text-[19px]">{ch.label}</h2>
                      <StatusDot tone={channelStatus.tone}>{channelStatus.label}</StatusDot>
                    </div>
                    <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-[13px] leading-5 text-[#646875]">
                      {ch.label !== kindLabel && <span>{kindLabel}</span>}
                      {ch.stage_filter !== "ALL" && <span>{stageFilterShortLabels[ch.stage_filter] ?? ch.stage_filter}</span>}
                      <span className="min-w-0 break-all">{ch.target_masked || "已配置"}</span>
                      {ch.last_tested_utc && <span className="tabular-nums">上次测试 {formatDate(ch.last_tested_utc)}</span>}
                    </div>
                    {ch.last_error && <div className="break-words text-[13px] leading-5 text-[#9f2a26]">失败原因：{ch.last_error}</div>}
                  </div>
                  <div className="flex flex-wrap items-center gap-1 text-[13px] max-sm:justify-between max-sm:[&>button:not(:first-child)]:min-w-11 max-sm:[&>button]:px-1.5 sm:gap-2">
                    <Button size="sm" variant="secondary" disabled={Boolean(channelBusy)} onClick={() => void testChannel(ch)} loading={channelBusy === `test:${ch.id}`}>
                      <Send size={13} />发送测试
                    </Button>
                    <button
                      type="button"
                      disabled={Boolean(channelBusy)}
                      onClick={() => openChannelEditor(ch)}
                      className="inline-flex min-h-11 items-center justify-center rounded-[6px] px-2.5 text-[#4a4e5c] transition hover:bg-[#f2ede4] sm:min-h-9"
                    >
                      编辑
                    </button>
                    <button
                      type="button"
                      disabled={Boolean(channelBusy)}
                      onClick={() => void toggleChannel(ch)}
                      className="inline-flex min-h-11 items-center justify-center rounded-[6px] px-2.5 text-[#4a4e5c] transition hover:bg-[#f2ede4] hover:text-[#14161f] sm:min-h-9"
                    >
                      {ch.enabled ? "暂停" : "启用"}
                    </button>
                    <button
                      type="button"
                      disabled={Boolean(channelBusy)}
                      className="inline-flex min-h-11 items-center justify-center rounded-[6px] px-2.5 text-[#646875] transition hover:bg-[#fdf1f0] hover:text-[#9f2a26] sm:min-h-9"
                      onClick={() => setDeleteChannelTarget(ch)}
                    >
                      删除
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {deliveries.error ? (
        <ErrorState message={`发送记录暂时无法加载。${deliveries.error}`} retry={deliveries.reload} />
      ) : deliveryList.length > 0 ? (
        <Disclosure
          summary={`最近 ${deliveryList.length} 条推送记录`}
          meta={stoppedCount > 0
            ? <StatusDot tone="red">{stoppedCount} 条已停止重试</StatusDot>
            : retryCount > 0 ? <StatusDot tone="amber">{retryCount} 条等待重试</StatusDot> : null}
          className="ag-guide"
        >
          <div className="mb-2 grid gap-2">
            {deliveryList.map((item) => {
              const feedback = deliveryFeedback(item);
              return (
                <div key={item.id} className="min-w-0 space-y-1 rounded-[10px] bg-[var(--paper-sheet)] px-4 py-3 text-[13px]">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="break-all font-medium text-[#14161f]">{item.title}</span>
                    <StatusDot tone={item.status === "DELIVERED" ? "green" : item.status === "DEAD_LETTER" ? "red" : item.status === "CANCELLED" ? "neutral" : "amber"}>
                      {deliveryStatusLabels[item.status] ?? item.status}
                    </StatusDot>
                  </div>
                  <div className="break-all text-[#646875]">
                    {item.channel_label || item.kind} · {stageShortLabels[item.stage] ?? item.stage} · {formatDate(item.delivered_utc || item.updated_utc)}
                  </div>
                  {feedback && <div className="break-words leading-5 text-[#4a4e5c]">{feedback}</div>}
                </div>
              );
            })}
          </div>
        </Disclosure>
      ) : null}

      {/* Section 2: Symmetric Full-Width Passive Keep-Alive Tray */}
      <section id="automatic-checkin" tabIndex={-1} aria-label="自动报平安" className="card scroll-mt-24 space-y-4 p-4 sm:space-y-5 sm:p-6">
        <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <h2 className="font-serif-cn text-[18px] font-medium leading-6 text-[#14161f] sm:text-[19px]">自动报平安</h2>
              <span className="text-xs text-[#646875]">可选</span>
            </div>
            <p className="mt-2 text-[13px] leading-5 text-[#646875]">
              {passiveLimit ? `每 ${formatDuration(passiveLimit)} 仍需主动报平安一次。` : "达到复核上限后需主动报平安。"}
            </p>
          </div>
          <Button
            type="button"
            size="sm"
            variant="secondary"
            className="shrink-0"
            aria-expanded={passiveOpen}
            onClick={() => setPassiveOpen((v) => !v)}
          >
            {passiveOpen ? "收起配置" : "添加设备"}
            <ChevronDown size={14} className={cx("transition-transform", passiveOpen && "rotate-180")} />
          </Button>
        </div>

        {passiveOpen && (
          <form onSubmit={createPassiveToken} className="space-y-4" onChange={() => { if (tokenError) setTokenError(""); }}>
            <div className="grid gap-3 md:grid-cols-3">
              {passivePresets.map((p) => {
                const active = tokenSource === p.source;
                const Icon = p.icon === "phone" ? Smartphone : p.icon === "mac" ? Laptop : Terminal;
                return (
                  <button
                    key={p.source}
                    type="button"
                    aria-pressed={active}
                    disabled={Boolean(tokenBusy)}
                    onClick={() => {
                      if (active) return;
                      const draft = deviceDrafts[p.source];
                      const others = { ...deviceDrafts };
                      delete others[p.source];
                      if (deviceChanged) others[tokenSource] = { label: tokenLabel, ttl: tokenTTL };
                      setDeviceDrafts(others);
                      setTokenSource(p.source);
                      setTokenLabel(draft?.label ?? p.defaultLabel);
                      setTokenTTL(draft?.ttl ?? "180");
                      setTokenError("");
                    }}
                    className={cx(
                      "flex min-w-0 flex-col items-start rounded-[10px] border p-4 text-left transition",
                      active
                        ? "border-[#14161f] bg-[#fffefb]"
                        : "border-transparent bg-[#f7f4ee] hover:border-[rgba(20,22,31,0.2)]",
                    )}
                  >
                    <div className="flex items-center gap-2 text-[13px] font-medium leading-5 text-[#14161f]">
                      <Icon size={14} className={cx("shrink-0", active ? "text-[#14161f]" : "text-[#646875]")} />
                      <span>{p.title}</span>
                    </div>
                    <p className="mt-1 text-[13px] leading-5 text-[#646875]">{p.desc}</p>
                  </button>
                );
              })}
            </div>

            {tokenSource === "MAC_DAEMON" && (
              <Notice tone="amber">
                无人使用时脚本也可能续期。按实际活动报平安请连接
                <Link className="ag-text-hit whitespace-nowrap font-medium underline underline-offset-2" to="/agents"> Mac 伴侣</Link>。
              </Notice>
            )}

            <div className="flex flex-col justify-between gap-3 sm:flex-row sm:items-start">
              <Disclosure summary="自定义设备与有效期" meta={<span>{tokenTTL || "—"} 天</span>} className="ag-guide min-w-0 flex-1">
                <div className="mt-2 grid gap-3 pb-1 sm:grid-cols-2">
                  <Field label="设备备注">
                    <input className="input" disabled={Boolean(tokenBusy)} value={tokenLabel} onChange={(e) => setTokenLabel(e.target.value)} maxLength={100} />
                  </Field>
                  <Field label="有效期（天）" hint="1~365 天">
                    <input className="input mono" disabled={Boolean(tokenBusy)} type="number" min={1} max={365} value={tokenTTL} onChange={(e) => setTokenTTL(e.target.value)} />
                  </Field>
                </div>
              </Disclosure>
              <Button type="submit" size="md" className="shrink-0 sm:mt-1" loading={tokenBusy === "create"}>
                <Plus size={15} />
                {tokenSource === "MAC_DAEMON"
                  ? "生成 Mac 脚本"
                  : tokenSource === "IOS_SHORTCUT"
                    ? "生成 iPhone 配置"
                    : "生成报平安口令"}
              </Button>
            </div>

            {tokenError && <ErrorState message={tokenError} />}
          </form>
        )}

        {tokens.error ? (
          <ErrorState message={`自动报平安设备加载失败：${tokens.error}`} retry={tokens.reload} />
        ) : activeTokens.length > 0 ? (
          <div className="grid gap-2">
            {activeTokens.map((tok) => {
              const lastMs = tok.last_used_utc ? Date.parse(tok.last_used_utc) : NaN;
              const staleDays = Number.isFinite(lastMs) ? (serverNowMs - lastMs) / 86400000 : NaN;
              const tokStatus = !tok.last_used_utc
                ? { tone: "amber" as const, label: "待首次上报" }
                  : !Number.isFinite(staleDays) || staleDays < 0
                    ? { tone: "amber" as const, label: "上报时间待核对" }
                    : staleDays > 7
                  ? { tone: "amber" as const, label: "超过 7 天未上报" }
                  : { tone: "green" as const, label: "近 7 天有上报" };
              return (
                <div key={tok.id} className="flex items-center justify-between gap-2.5 rounded-[10px] bg-[#f7f4ee] px-4 py-3 text-[13px]">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium text-[#14161f]">{tok.label}</span>
                      <StatusDot tone={tokStatus.tone}>{tokStatus.label}</StatusDot>
                    </div>
                    <div className="mt-1 text-[13px] text-[#646875]">
                      {sourceKindLabels[tok.source_kind ?? "CUSTOM"] ?? "自定义"} · {tok.last_used_utc ? `上次上报 ${formatDate(tok.last_used_utc, false)}` : "尚未上报"}
                      {tok.expires_utc && ` · 有效至 ${formatDate(tok.expires_utc, false)}`}
                    </div>
                  </div>
                  <button
                    type="button"
                    disabled={tokenBusy === `revoke:${tok.id}`}
                    className="inline-flex min-h-11 shrink-0 items-center rounded-[6px] px-2 text-[13px] text-[#646875] transition hover:bg-[#fdf1f0] hover:text-[#9f2a26] sm:min-h-9"
                    onClick={() => setRevokeTokenTarget(tok)}
                  >
                    停用
                  </button>
                </div>
              );
            })}
          </div>
        ) : null}

        {!tokens.error && tokenList.length > activeTokens.length && (
          <Disclosure
            summary={`已停用或过期设备（${tokenList.length - activeTokens.length} 台）`}
            className="ag-guide"
          >
            <div className="mt-1 pb-1 text-[13px] text-[#646875]">
              {tokenList
                .filter((tok) => !activeTokens.some((a) => a.id === tok.id))
                .map((tok) => {
                  const revoked = Boolean(tok.revoked_utc);
                  return (
                    <div key={tok.id} className="flex items-center justify-between gap-2 py-2 opacity-75">
                      <span className="truncate">{tok.label}</span>
                      <StatusDot tone={revoked ? "neutral" : "amber"}>{revoked ? "已停用" : "已过期"}</StatusDot>
                    </div>
                  );
                })}
            </div>
          </Disclosure>
        )}
      </section>

      {/* Issued Passive Keep-Alive Guide Modal */}
      <Modal
        open={issuedToken !== null}
        onClose={() => setIssuedToken(null)}
        dismissible={false}
        title="自动报平安配置"
        description="口令仅显示一次。请妥善保存，勿转发。"
        wide
        footer={
          <div className="flex justify-end">
            <Button variant="primary" onClick={() => setIssuedToken(null)}>已保存，关闭</Button>
          </div>
        }
      >
        {issuedToken && (
          <div className="space-y-4">
            {isLocalOrigin && issuedToken.source_kind !== "MAC_DAEMON" && (
              <Notice tone="amber">
                手机无法访问本机地址。请用正式网址重新生成。
              </Notice>
            )}

            {issuedToken.source_kind === "MAC_DAEMON" ? (
              <div className="space-y-3 text-xs leading-6 text-[#4a4e5c]">
                <div className="font-medium text-[#14161f]">安装 Mac 定时脚本</div>
                <Notice tone="amber">安装时会尝试续期，其后定时执行。脚本含口令，请勿共享。</Notice>
                <div>1. 将脚本保存到「下载」文件夹。</div>
                <div>2. 在「终端」运行以下命令，安装后台任务。</div>
                <SecretDisplay label="终端命令" value='bash "$HOME/Downloads/AfterGlow-自动报平安.sh"' />
                <Button
                  size="md"
                  onClick={() => {
                    saveBlob(
                      buildMacKeepAliveScript(issuedToken.endpoint_url || passiveEndpoint, issuedToken.bearer_token),
                      "AfterGlow-自动报平安.sh",
                      "text/x-shellscript;charset=utf-8",
                    );
                    toast("已下载 AfterGlow-自动报平安.sh，在终端运行上方命令即可");
                  }}
                >
                  <Download size={15} />下载 Mac 自动报平安脚本 (.sh)
                </Button>
              </div>
            ) : issuedToken.source_kind === "IOS_SHORTCUT" ? (
              <div className="space-y-4">
                <div className="grid gap-3 lg:grid-cols-2">
                  <SecretDisplay label="1. 请求网址" value={issuedToken.endpoint_url || passiveEndpoint} />
                  <SecretDisplay label="2. 口令（含 Bearer）" value={`Bearer ${issuedToken.bearer_token}`} />
                </div>

                <div className="text-[13px] leading-6 text-[#4a4e5c]">
                  <Disclosure summary="iPhone 设置步骤" className="ag-guide">
                    <ol className="list-decimal space-y-1 pl-4">
                      <li>打开「快捷指令」→「自动化」→「+」。</li>
                      <li>选择「充电器已连接」等日常事件，勾选「立即运行」。</li>
                      <li>新建自动化，添加「获取 URL 内容」，粘贴上方网址。</li>
                      <li>方法选 <strong>POST</strong>。新增标头 <code className="mono">Authorization</code>，值粘贴上方完整口令。</li>
                    </ol>
                    <p className="mt-2 text-[#646875]">首次运行后核对上报时间。口令到期须重新配置。</p>
                  </Disclosure>
                </div>
              </div>
            ) : (
              <div className="space-y-4">
                <div className="grid gap-3 lg:grid-cols-2">
                  <SecretDisplay label="请求地址（HTTP POST URL）" value={issuedToken.endpoint_url || passiveEndpoint} />
                  <SecretDisplay label="Authorization 请求头值" value={`Bearer ${issuedToken.bearer_token}`} />
                </div>

                <div className="text-[13px] leading-6 text-[#4a4e5c]">
                  <Disclosure summary="安卓或脚本设置步骤" className="ag-guide">
                    <ol className="list-decimal space-y-1 pl-4">
                      <li>在 Tasker 或 MacroDroid 新建触发条件，如充电。</li>
                      <li>添加 HTTP Request，方法选 <strong>POST</strong>，填入请求地址。</li>
                      <li>新增标头 <code className="mono">Authorization</code>，值粘贴上方完整口令。</li>
                      <li>也可把下方 curl 命令添加到系统定时任务。</li>
                    </ol>
                  </Disclosure>
                </div>

                <SecretDisplay label="直接可用的 curl 命令" value={issuedToken.curl_example} />
              </div>
            )}

            {issuedToken.source_kind !== "ANDROID_AUTO" && issuedToken.source_kind !== "CUSTOM" && (
              <Disclosure
                summary="查看 curl 命令"
                className="ag-guide"
              >
                <div className="mt-2">
                  <SecretDisplay value={issuedToken.curl_example} />
                </div>
              </Disclosure>
            )}
          </div>
        )}
      </Modal>

      <Modal open={deleteChannelTarget !== null} onClose={() => { if (!channelBusy) setDeleteChannelTarget(null); }} title="确认删除这条提醒？">
        {deleteChannelTarget && (
          <div className="space-y-4">
            <p className="text-sm text-[var(--color-ink-secondary,#4a4e5a)]">「{deleteChannelTarget.label}」的记录将一并删除。已发请求无法撤回。</p>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={Boolean(channelBusy)} onClick={() => setDeleteChannelTarget(null)}>取消</Button>
              <Button variant="danger" loading={channelBusy === `del:${deleteChannelTarget.id}`} onClick={() => void confirmDeleteChannel()}>
                <Trash2 size={14} />确认删除
              </Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={revokeTokenTarget !== null} onClose={() => { if (!tokenBusy) setRevokeTokenTarget(null); }} title="确认停用这台设备？">
        {revokeTokenTarget && (
          <div className="space-y-4">
            <p className="text-sm text-[var(--color-ink-secondary,#4a4e5a)]">停用「{revokeTokenTarget.label}」后，这台设备的自动报平安会立即失效。</p>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={Boolean(tokenBusy)} onClick={() => setRevokeTokenTarget(null)}>取消</Button>
              <Button variant="danger" loading={tokenBusy === `revoke:${revokeTokenTarget.id}`} onClick={() => void confirmRevokeToken()}>
                <Trash2 size={14} />确认停用
              </Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal
        open={createOpen}
        onClose={() => { if (!channelBusy) closeChannelModal(); }}
        title={editingChannel ? `编辑${spec.shortName}提醒` : showChannelPicker ? "添加提醒方式" : `接入 ${spec.shortName}`}
        description={debugMode ? "调试模式不外发，请只用测试数据。" : editingChannel ? undefined : "保存时会发送真实测试消息。"}
        medium={showChannelPicker}
        footer={
          <>
            {channelError && <div className="mb-2 max-h-[22dvh] overflow-auto"><ErrorState message={channelError} /></div>}
            <div className="flex items-center justify-between gap-3">
              {!showChannelPicker && !editingChannel ? (
                <button
                  type="button"
                  disabled={Boolean(channelBusy)}
                  onClick={() => setShowChannelPicker(true)}
                  className="inline-flex min-h-11 min-w-11 items-center whitespace-nowrap text-[13px] text-[#646875] transition hover:text-[#14161f]"
                >
                  换通道
                </button>
              ) : (
                <span />
              )}
              <div className="flex items-center gap-2">
                <Button type="button" variant="secondary" disabled={Boolean(channelBusy)} onClick={closeChannelModal}>取消</Button>
                <Button type="submit" form="notify-channel-form" loading={channelBusy === "save"}>
                  {showRouteFields ? <><Send size={14} />保存并测试</> : "保存修改"}
                </Button>
              </div>
            </div>
          </>
        }
      >
        <form id="notify-channel-form" onSubmit={submitChannel} onChange={() => { if (channelError) setChannelError(""); }}>
          <fieldset disabled={Boolean(channelBusy)} className="min-w-0 space-y-4">
            {editingChannel && (
              <div className="space-y-2 rounded-[8px] bg-[#f9f6f0] px-4 py-3 text-xs leading-5 text-[#4a4e5c]">
                <div className="break-all">当前目标　{editingChannel.target_masked || "已配置"}</div>
                <label className="flex min-h-8 cursor-pointer items-center gap-2 font-medium text-[#14161f]">
                  <input
                    type="checkbox"
                    checked={replaceDestination}
                    onChange={(event) => {
                      setReplaceDestination(event.target.checked);
                      setEndpointURL("");
                      setSecretToken("");
                      setExtraVal("");
                      setChannelError("");
                    }}
                  />
                  更换地址或密钥
                </label>
                {replaceDestination && (
                  <p>留空项将清除。{!debugMode && "排队中的提醒会改投新地址，暂停中也会发送测试。"}</p>
                )}
              </div>
            )}
            {showChannelPicker && (
              <div className="flex flex-wrap gap-1.5">
                {channelSpecs.map((item) => {
                  const active = kind === item.kind;
                  return (
                    <button
                      key={item.kind}
                      type="button"
                      aria-pressed={active}
                      onClick={() => switchChannel(item.kind)}
                      className={cx(
                        "min-h-11 rounded-[8px] border px-3 py-1.5 text-[13px] transition sm:min-h-9",
                        active
                          ? "border-[#14161f] bg-[#14161f] font-medium text-white"
                          : "border-[rgba(20,22,31,0.14)] bg-[#fffefb] text-[#4a4e5c] hover:border-[rgba(20,22,31,0.34)] hover:text-[#14161f]",
                      )}
                    >
                      {item.shortName}
                    </button>
                  );
                })}
              </div>
            )}

            {showRouteFields && (
              <>
                <Disclosure summary="接入指南" className="ag-guide">
                  <ol className="list-decimal space-y-1 pl-4 text-[13px] leading-6 text-[#4a4e5c]">
                    {spec.guideSteps.map((step, idx) => (
                      <li key={idx}>
                        {idx === 0 && spec.guideUrl ? (
                          <>
                            打开{" "}
                            <a
                              href={spec.guideUrl.href}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="ag-text-hit [--hit-shift:8px] font-medium text-[#14161f] underline underline-offset-2"
                            >
                              {spec.guideUrl.label}
                            </a>
                            ，{step}
                          </>
                        ) : (
                          step
                        )}
                      </li>
                    ))}
                  </ol>
                </Disclosure>

                {spec.endpointRequired && (
                  <Field label={spec.endpointLabel} required>
                    <input
                      className="input mono"
                      type="url"
                      autoComplete="off"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      value={endpointURL}
                      onChange={(e) => setEndpointURL(e.target.value)}
                      placeholder={spec.endpointPlaceholder}
                      required
                    />
                  </Field>
                )}

                {spec.secretLabel && (
                  <Field label={spec.secretLabel} required={spec.secretRequired}>
                    <input
                      className="input mono"
                      type="password"
                      autoCapitalize="none"
                      autoCorrect="off"
                      autoComplete="off"
                      value={secretToken}
                      onChange={(e) => setSecretToken(e.target.value)}
                      placeholder={spec.secretPlaceholder}
                      required={spec.secretRequired}
                    />
                  </Field>
                )}

              </>
            )}

            <Disclosure
              summary={editingChannel ? "备注与提醒时机" : "更多选项"}
              defaultOpen={Boolean(editingChannel)}
              className="ag-guide"
            >
              <div className="mt-2 space-y-3 pb-1">
                <div className="grid gap-3 sm:grid-cols-2">
                  <Field label="备注名称">
                    <input className="input" value={label} onChange={(e) => setLabel(e.target.value)} maxLength={120} />
                  </Field>
                  <Field label="提醒时机">
                    <select className="input" value={stageFilter} onChange={(e) => setStageFilter(e.target.value as NotifyStageFilter)}>
                      {Object.entries(stageFilterLabels).map(([k, v]) => (
                        <option key={k} value={k}>{v}</option>
                      ))}
                    </select>
                  </Field>
                </div>
                {showRouteFields && !spec.endpointRequired && (
                  <Field label={spec.endpointLabel}>
                    <input
                      className="input mono"
                      type="url"
                      autoComplete="off"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      value={endpointURL}
                      onChange={(e) => setEndpointURL(e.target.value)}
                      placeholder={spec.endpointPlaceholder}
                    />
                  </Field>
                )}
                {showRouteFields && spec.extraLabel && (
                  <Field label={spec.extraLabel}>
                    <input className="input" value={extraVal} onChange={(e) => setExtraVal(e.target.value)} placeholder={spec.extraPlaceholder} />
                  </Field>
                )}
              </div>
            </Disclosure>

          </fieldset>
        </form>
      </Modal>
    </div>
  );
}
