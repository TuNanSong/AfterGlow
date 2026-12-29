import { describe, expect, it } from "vitest";
import type { AgentDirective, AgentEndpoint } from "../../types";
import { buildCapabilities, type BuildCapabilitiesParams } from "./capabilities";
import { AGENT_ONLINE_WINDOW_MS, buildAIPrompt, isAgentRecentlyOnline, maskWebhookURL } from "./constants";

describe("Webhook display", () => {
  it("shows only the origin, even for a short path", () => {
    expect(maskWebhookURL("https://example.invalid/a?test=1#demo")).toBe("https://example.invalid");
    expect(maskWebhookURL("https://example.invalid:8443/my/long/test/destination")).toBe("https://example.invalid:8443");
  });
  it("does not echo unsupported or malformed values", () => {
    expect(maskWebhookURL("not a URL")).toBe("地址已隐藏");
    expect(maskWebhookURL("mailto:demo@example.invalid")).toBe("地址已隐藏");
  });
});

const now = Date.parse("2026-01-11T10:00:00Z");
const timestamp = (offset = 0) => new Date(now + offset).toISOString();

const mac: AgentEndpoint = {
  id: "sample-mac",
  label: "测试 Mac",
  role: "EXECUTOR",
  bound_recipient_id: "",
  webhook_url: "",
  has_webhook_secret: false,
  allowed_actions: ["pulse_read", "media_export", "local_cleanup"],
  status: "ACTIVE",
  expires_utc: timestamp(86400000),
  last_seen_utc: timestamp(),
  last_ip_masked: "",
  last_metadata: { passive_status: "checked_in" },
  revoked_utc: "",
  created_utc: timestamp(-86400000),
  updated_utc: timestamp(),
};

const dryRun: AgentDirective = {
  id: "dry-run",
  state_epoch: 1,
  release_id: "",
  agent_id: mac.id,
  kind: "DRY_RUN_TEST",
  bundle_count: 0,
  status: "SUCCEEDED",
  lease_until_utc: "",
  attempt_count: 1,
  result_summary: { allowed_roots_count: 2, armed: true },
  last_error: "",
  created_utc: timestamp(-30000),
  updated_utc: timestamp(-15000),
  completed_utc: timestamp(-15000),
};

function feature(id: string, overrides: Partial<BuildCapabilitiesParams> = {}) {
  return buildCapabilities({
    activeAgents: [mac],
    activeExecutors: [mac],
    hasMacPassiveToken: true,
    passiveAgentIds: new Set([mac.id]),
    currentPolicyMaxPassiveDays: 30,
    directives: [dryRun],
    passiveTokensFailed: false,
    recipientMap: new Map(),
    serverNowMs: now,
    statusSyncFailed: false,
    statusSyncLoading: false,
    ...overrides,
  }).find((item) => item.id === id)!;
}

describe("device and feature status", () => {
  it("distinguishes recent activity from stale and invalid timestamps", () => {
    expect(isAgentRecentlyOnline(timestamp(-AGENT_ONLINE_WINDOW_MS), now)).toBe(true);
    expect(isAgentRecentlyOnline(timestamp(-AGENT_ONLINE_WINDOW_MS - 1), now)).toBe(false);
    expect(isAgentRecentlyOnline(timestamp(86400000), now)).toBe(false);
    expect(isAgentRecentlyOnline("invalid", now)).toBe(false);
  });

  it("requires permission to show countdown access", () => {
    expect(feature("mcp_pulse").state).toBe("ready");
    expect(feature("mcp_pulse", { activeAgents: [{ ...mac, allowed_actions: [] }] }).state).not.toBe("ready");
  });

  it("keeps inactive and unrelated renewal records out of the active state", () => {
    expect(feature("passive_keepalive").state).toBe("ready");
    expect(feature("passive_keepalive", { passiveAgentIds: new Set(["another-mac"]) }).state).not.toBe("ready");
    const idle = { ...mac, last_metadata: { passive_status: "idle_or_locked:idle" } };
    expect(feature("passive_keepalive", { activeAgents: [idle] }).state).not.toBe("ready");
  });

  it("does not show an earlier successful check after a later failed run", () => {
    const failed = { ...dryRun, id: "failed", status: "FAILED", completed_utc: timestamp() };
    expect(feature("media_export").state).toBe("ready");
    for (const directives of [[dryRun, failed], [failed, dryRun]]) {
      expect(feature("media_export", { directives }).state).not.toBe("ready");
    }
  });

  it("describes a historical unlock without asserting current safety", () => {
    expect(feature("local_cleanup").statusLabel).toBe("试跑时已解锁");
    expect(feature("local_cleanup", { directives: [] }).statusLabel).toBe("待核对");
    expect(feature("local_cleanup", { statusSyncFailed: true }).statusLabel).toBe("未同步");
    expect(feature("media_export", { statusSyncLoading: true }).state).not.toBe("ready");
  });

  it("keeps secrets out of default installation instructions", () => {
    const prompt = buildAIPrompt({
      origin: "https://example.org",
      label: "测试 Mac",
      role: "EXECUTOR",
      setupMode: "executor",
      includeSecrets: false,
      bearerToken: "fixture-bearer",
      passiveToken: "fixture-passive",
      webhookSecret: "fixture-webhook",
      claimPaper: "fixture-claim",
      allowedActions: mac.allowed_actions,
      allowedRoots: "",
      ownerSignPub: "",
      strongRecheckDays: 30,
    });
    expect(prompt).not.toContain("fixture-");
    expect(prompt).toContain("本机开发版");
  });
});
