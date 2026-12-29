import { api, ApiError, isUncertainNetworkError } from "../lib/api";
import type { AuthPriority, DeploymentMode, KeyWrapEnvelope, BootstrapStatus } from "../types";

export interface PreparedSetup {
  request: {
    bootstrap_token: string;
    display_name: string;
    email: string;
    login_password: string;
    vault_kdf_salt_b64url: string;
    vault_kdf_params: { memory_kib: number; time: number; threads: number };
    wrapped_vault_kek_master: KeyWrapEnvelope;
    wrapped_vault_kek_recovery: KeyWrapEnvelope;
    recovery_auth_key_b64url: string;
    owner_sign_pub_b64url: string;
    wrapped_sign_priv_owner: KeyWrapEnvelope;
    kill_switch_code: string;
    executor_id: string;
    executor_email: string;
    executor_secret: string;
    solo_mode: boolean;
    deployment_mode: DeploymentMode;
    auth_priority: AuthPriority;
    recovery_require_kill_switch: boolean;
  };
  recoveryCode: string;
  fingerprint: string;
  vaultPassword: string;
}

interface IdentityFields {
  bootstrap: string;
  name: string;
  email: string;
  loginPassword: string;
}

interface ProtectionFields {
  loginPassword: string;
  vaultPassword: string;
  soloMode: boolean;
  soloConfirmed: boolean;
  executorEnabled: boolean;
  executorID: string;
  executorEmail: string;
}

export type SetupIssue = {
  field: keyof IdentityFields | keyof ProtectionFields;
  message: string;
};

function isBareEmail(input: string): boolean {
  const address = input.trim();
  const parts = address.split("@");
  return parts.length === 2 && !/[\s<>,;]/.test(address)
    && parts.every((part) => part.length > 0 && !part.startsWith(".") && !part.endsWith(".") && !part.includes(".."));
}

export function validateLoginPassword(password: string): SetupIssue | null {
  return Array.from(password.trim()).length < 12
    ? { field: "loginPassword", message: "登录密码至少需要 12 个字符，不计首尾空格。" }
    : null;
}

export function validateIdentity(fields: IdentityFields): SetupIssue | null {
  // An operator may configure their own bootstrap token with no AGBOOT prefix.
  if (!fields.bootstrap.trim()) return { field: "bootstrap", message: "请输入自设的开通码，或启动日志里的随机码。" };
  if (!fields.name.trim()) return { field: "name", message: "请填写称呼，可以用昵称。" };
  if (!isBareEmail(fields.email)) return { field: "email", message: "请填写完整的邮箱地址，例如 you@example.com。" };
  return validateLoginPassword(fields.loginPassword);
}

export function validateVaultPassword(fields: Pick<ProtectionFields, "loginPassword" | "vaultPassword">): SetupIssue | null {
  if (Array.from(fields.vaultPassword.trim()).length < 20) {
    return { field: "vaultPassword", message: "信匣主密码至少 20 个字符，不计首尾空格。也可以选「换一串」。" };
  }
  if (fields.vaultPassword.trim() === fields.loginPassword.trim()) {
    return { field: "vaultPassword", message: "请使用独立的信匣主密码，和登录密码分开。" };
  }
  return null;
}

export function validateProtection(fields: ProtectionFields): SetupIssue | null {
  const passwordIssue = validateVaultPassword(fields);
  if (passwordIssue) return passwordIssue;
  if (fields.soloMode && !fields.soloConfirmed) {
    return { field: "soloConfirmed", message: "请确认独居模式的风险，或选择亲友见证。" };
  }
  if (fields.executorEnabled && !fields.executorID.trim()) {
    return { field: "executorID", message: "请填写执行人编号。" };
  }
  if (fields.executorEnabled && !isBareEmail(fields.executorEmail)) {
    return { field: "executorEmail", message: "请填写完整的执行人邮箱。" };
  }
  return null;
}

export type SetupOutcome = "created" | "not-created" | "check-again" | "different-owner" | "invalid-token";

// A lost response can hide a successful one-time setup. Compare against the public
// identifier of the already printed cards before offering another submission.
export async function checkSetupOutcome(ownerPublicKey: string): Promise<SetupOutcome> {
  try {
    const boot = await api<BootstrapStatus>("/api/v1/system/bootstrap", { timeoutMs: 8000, cache: "no-store" });
    if (boot?.initialized === false) return "not-created";
    if (boot?.initialized !== true || typeof boot.owner_sign_pub_b64url !== "string" || !boot.owner_sign_pub_b64url) {
      return "check-again";
    }
    return boot.owner_sign_pub_b64url === ownerPublicKey ? "created" : "different-owner";
  } catch {
    return "check-again";
  }
}

export async function submitSetup(request: { owner_sign_pub_b64url: string }): Promise<SetupOutcome> {
  try {
    await api("/api/v1/auth/setup", { method: "POST", timeoutMs: 30000, body: JSON.stringify(request) });
    return "created";
  } catch (reason) {
    const code = reason instanceof ApiError ? reason.code : "";
    if (!isUncertainNetworkError(reason) && code !== "ALREADY_INITIALIZED" && code !== "INVALID_BOOTSTRAP_TOKEN") {
      throw reason;
    }
    const outcome = await checkSetupOutcome(request.owner_sign_pub_b64url);
    return outcome === "not-created" && code === "INVALID_BOOTSTRAP_TOKEN" ? "invalid-token" : outcome;
  }
}
