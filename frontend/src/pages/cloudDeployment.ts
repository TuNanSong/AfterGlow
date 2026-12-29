import { api, ApiError } from "../lib/api";

// Deliberately constant. Never interpolate form values, location, env files or
// account data into a message that could be pasted into a third-party service.
export const AI_DEPLOYMENT_PREFLIGHT = [
  "请只读核对 AfterGlow 自托管部署准备情况。",
  "只查看 README.md 和 deploy 目录下的 .env.example、Dockerfile、Compose 文件、Caddyfile 与部署脚本。勿访问服务器、外部服务或真实配置，勿读取日志、密钥、备份或数据库。",
  "列出运行依赖、域名和 HTTPS、邮件、备份恢复及回滚的检查项，分清已核对、待本人验证和受阻事项。实际收信、通行密钥登录和恢复演练需要分别验证。",
  "不要索取或输出密码、授权码、开通码或私钥。请只返回检查结果，等待我单独确认，不安装、不改动、不部署。",
].join("\n\n");

export const SMTP_PRESETS = [
  { id: "qq", label: "QQ 邮箱", host: "smtp.qq.com", port: "587" },
  { id: "163", label: "网易 163", host: "smtp.163.com", port: "587" },
  { id: "resend", label: "Resend", host: "smtp.resend.com", port: "587" },
  { id: "custom", label: "自定义", host: "", port: "587" },
] as const;

export interface DeploymentFields {
  domain: string;
  host: string;
  port: string;
}

type TemplateResult =
  | { ok: true; content: string }
  | { ok: false; field: keyof DeploymentFields; message: string };

function validHost(hostname: string) {
  if (!hostname || hostname.length > 253 || /(^|\.)example\.(com|org|net)$/.test(hostname)) return false;
  return hostname.split(".").every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label));
}

export function deploymentDomain(input: string): string {
  if (/[\r\n\0]/.test(input)) return "";
  const hostname = input.trim().toLowerCase().replace(/^https?:\/\//, "").replace(/\/+$/, "");
  if (!validHost(hostname) || !/\.[a-z]{2,63}$/.test(hostname)) return "";
  if (/\.(local|localhost|test|example|invalid|internal|lan|localdomain|home\.arpa)$/.test(hostname)) return "";
  return hostname;
}

export function buildDeploymentTemplate(fields: DeploymentFields): TemplateResult {
  const domain = deploymentDomain(fields.domain);
  if (!domain) return { ok: false, field: "domain", message: "请输入对外使用的域名，不含端口或路径。" };
  const smtpHost = fields.host.trim().toLowerCase();
  if (/[\r\n\0]/.test(fields.host) || !validHost(smtpHost)) {
    return { ok: false, field: "host", message: "请填写 SMTP 主机名，不含协议、端口或账号。" };
  }
  const port = fields.port.trim();
  if (/[\r\n\0]/.test(fields.port) || !/^[1-9]\d{0,4}$/.test(port) || Number(port) > 65535) {
    return { ok: false, field: "port", message: "端口应为 1 到 65535 的整数。" };
  }
  return {
    ok: true,
    content: [
      "# AfterGlow · Docker + Caddy",
      "# 仅用于新装。将文件放到服务器的 deploy/.env，设为 0600，再填写邮件账号、授权码和发件地址。",
      `AFTERGLOW_DOMAIN=${domain}`,
      `AFTERGLOW_PUBLIC_BASE_URL=https://${domain}`,
      `AFTERGLOW_WEBAUTHN_RP_ID=${domain}`,
      `AFTERGLOW_WEBAUTHN_ORIGIN=https://${domain}`,
      "AFTERGLOW_TRUST_PROXY=true",
      "",
      `AFTERGLOW_SMTP_HOST=${smtpHost}`,
      `AFTERGLOW_SMTP_PORT=${port}`,
      "AFTERGLOW_SMTP_USER=",
      "AFTERGLOW_SMTP_PASS=",
      "AFTERGLOW_SMTP_FROM=",
      "",
      "# 不在此文件中保存备份口令。未自设开通码时，随机码见启动日志。",
      "# 选填。此微信号会通过公开接口提供，仅填写可公开的维护者联系方式。",
      "# AFTERGLOW_MAINTAINER_WECHAT=",
      "",
    ].join("\n"),
  };
}

// Only the current origin is checked, never an address entered in the form.
export async function checkCurrentService(signal: AbortSignal) {
  try {
    const data = await api<{ ready?: boolean }>("/readyz", {
      cache: "no-store", signal, timeoutMs: 6000, redirect: "error",
    });
    return data?.ready === true
      ? { passed: true, label: "当前服务检查通过" }
      : { passed: false, label: "响应异常，无法确认服务状态" };
  } catch (reason) {
    if (reason instanceof ApiError && reason.code === "PAUSED_ANOMALY") {
      return { passed: false, label: "服务已暂停，请查看安全体检" };
    }
    if (reason instanceof ApiError && reason.code === "DB_UNREADY") {
      return { passed: false, label: "状态存储不可用" };
    }
    return { passed: false, label: "暂时无法连接，请重试" };
  }
}
