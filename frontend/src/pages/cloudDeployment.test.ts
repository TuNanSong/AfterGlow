import { afterEach, describe, expect, it, vi } from "vitest";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { resolveMaintainerWeChat } from "../lib/maintainer";
import { AI_DEPLOYMENT_PREFLIGHT, SMTP_PRESETS, buildDeploymentTemplate, checkCurrentService, deploymentDomain } from "./cloudDeployment";
import CloudDeploy from "./CloudDeploy";

const { bootstrap } = vi.hoisted(() => ({
  bootstrap: { passkey_count: 0, maintainer_wechat: "" },
}));
vi.mock("../components/AuthContext", () => ({ useAuth: () => ({ bootstrap }) }));
vi.mock("../components/Toast", () => ({ useToast: () => ({ toast: () => undefined }) }));

const base = { domain: "https://Letters.MyFamily.cn/", host: "smtp.mail.co", port: "587" };

describe("deployment template", () => {
  it("exports only public configuration, never an account, password, token or support contact", () => {
    const fields = {
      ...base,
      smtpUser: "private@example.org",
      smtpPass: "local-fixture-smtp",
      bootstrapToken: "local-fixture-bootstrap",
      maintainer: "local-fixture-contact",
    };
    const result = buildDeploymentTemplate(fields);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.content).toContain("AFTERGLOW_DOMAIN=letters.myfamily.cn\n");
    expect(result.content).toContain("AFTERGLOW_WEBAUTHN_ORIGIN=https://letters.myfamily.cn\n");
    expect(result.content).toContain("AFTERGLOW_SMTP_HOST=smtp.mail.co\n");
    expect(result.content).toContain("AFTERGLOW_SMTP_USER=\nAFTERGLOW_SMTP_PASS=\nAFTERGLOW_SMTP_FROM=\n");
    expect(result.content).not.toMatch(/BOOTSTRAP_TOKEN|TOKEN_ENC_KEY|BACKUP_PASSPHRASE|local-fixture|private@/);
    expect(AI_DEPLOYMENT_PREFLIGHT).toContain("只读");
    expect(AI_DEPLOYMENT_PREFLIGHT).not.toMatch(/AFTERGLOW_|private@|local-fixture|myfamily|smtp\.mail|@|https?:\/\//i);
  });

  it("accepts the three built-in SMTP presets and custom port 465", () => {
    for (const { host, port } of SMTP_PRESETS.filter((option) => option.id !== "custom")) {
      expect(buildDeploymentTemplate({ domain: base.domain, host, port }).ok).toBe(true);
    }
    expect(buildDeploymentTemplate({ ...base, port: "465" }).ok).toBe(true);
  });

  it.each([
    "localhost", "[::1]", "127.0.0.1", "service.local", "dev.test", "example.com", "sub.example.org",
    "invalid..net", "a-.cn", "site.cn:8443", "site.cn/path", "user@site.cn", "site.cn\nSETTING=1",
    "https://site.cn/?key=something",
  ])("rejects invalid or nonpublic Caddy site %s", (value) => {
    expect(deploymentDomain(value)).toBe("");
    expect(buildDeploymentTemplate({ ...base, domain: value })).toMatchObject({ ok: false, field: "domain" });
  });

  it("identifies invalid SMTP hostnames or ports without echoing input", () => {
    for (const host of ["", "smtp.example.com", "user@smtp.site.cn", "mail.co\nNEXT=2", "mail.co:587"]) {
      expect(buildDeploymentTemplate({ ...base, host })).toMatchObject({ ok: false, field: "host" });
    }
    for (const port of ["0", "65536", "0x10", "7e1", "25.0", "25\r", "587\nNEXT=2"]) {
      expect(buildDeploymentTemplate({ ...base, port })).toMatchObject({ ok: false, field: "port" });
    }
  });
});

describe("deployment page", () => {
  function page() {
    return renderToStaticMarkup(createElement(MemoryRouter, null, createElement(CloudDeploy)));
  }

  it("keeps assistance opt-in, instructions collapsed and status evidence-based", () => {
    const html = page();
    expect(html).not.toMatch(/联系维护者|已在线运行|已就绪|检查通过|<details[^>]* open/);
    expect(html).toContain("未绑定");
    expect(html).toContain("检查服务");
    expect(html).toContain("AI 预检指令");
    expect(html).toContain("生成配置模板");
    expect(html).toContain("自设的开通码，或启动日志里的随机码");
    bootstrap.maintainer_wechat = "  Team_Contact-2  ";
    try {
      expect(page()).toContain("联系维护者");
      expect(resolveMaintainerWeChat(bootstrap.maintainer_wechat)).toBe("Team_Contact-2");
    } finally {
      bootstrap.maintainer_wechat = "";
    }
  });

  it("never invents a personal contact for absent, disabled or malformed values", () => {
    for (const id of [undefined, "", "   ", "None", "OFF", "disabled", "false", "0", "multi\nline", "https://contact.cn"]) {
      expect(resolveMaintainerWeChat(id)).toBeNull();
    }
  });
});

describe("current service check", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("only checks same-origin readiness and distinguishes a valid response from partial data", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json({ ok: true, data: { ready: true } }))
      .mockResolvedValueOnce(Response.json({ ok: true, data: { ready: "true" } }))
      .mockResolvedValueOnce(Response.json({ ok: true, data: { status: "ACTIVE" } }))
      .mockResolvedValueOnce(Response.json({ ok: false, error: { code: "PAUSED_ANOMALY", message: "paused" } }, { status: 503 }))
      .mockRejectedValueOnce(new TypeError("offline"));
    vi.stubGlobal("fetch", fetch);
    const signal = new AbortController().signal;
    await expect(checkCurrentService(signal)).resolves.toMatchObject({ passed: true });
    await expect(checkCurrentService(signal)).resolves.toMatchObject({ passed: false });
    await expect(checkCurrentService(signal)).resolves.toMatchObject({ passed: false });
    await expect(checkCurrentService(signal)).resolves.toMatchObject({ passed: false, label: expect.stringContaining("暂停") });
    await expect(checkCurrentService(signal)).resolves.toMatchObject({ passed: false });
    for (const [url, options] of fetch.mock.calls) {
      expect(url).toBe("/readyz");
      expect(options.cache).toBe("no-store");
      expect(options.redirect).toBe("error");
      expect(options.method ?? "GET").toBe("GET");
    }
  });
});
