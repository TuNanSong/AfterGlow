import {
  buildPasskeyVaultKEKAAD,
  decodeBase64URL,
  derivePasskeyKEK,
  encodeBase64URL,
  lenPrefix,
  unwrapKeyWithKEK,
  utf8,
  wrapKeyWithKEK,
} from "../crypto";
import type { KeyWrapEnvelope } from "../crypto";
import { api } from "./api";
import type { AuthProfile, PulseStatus } from "../types";

interface RegisterOptionsResponse {
  challenge: string;
  prf_salt_b64url: string;
  expected_origin: string;
  rp: { id: string; name: string };
  user: { id: string; name: string; displayName: string };
  pubKeyCredParams: PublicKeyCredentialParameters[];
  authenticatorSelection: AuthenticatorSelectionCriteria;
  attestation: AttestationConveyancePreference;
  excludeCredentials: Array<{
    id: string;
    type: "public-key";
    transports?: AuthenticatorTransport[];
  }>;
}

interface AssertionOptionsResponse {
  available: boolean;
  rp_id?: string;
  expected_origin?: string;
  challenge?: string;
  userVerification?: UserVerificationRequirement;
  allowCredentials?: Array<{
    id: string;
    type: "public-key";
    transports?: AuthenticatorTransport[];
    prf_enabled?: boolean;
    prf_salt_b64url?: string;
  }>;
}

interface PRFExtensionResult {
  enabled?: boolean;
  results?: {
    first?: BufferSource;
    second?: BufferSource;
  };
}

export interface PasskeyRegisterResult {
  id: string;
  label: string;
  prf_enabled: boolean;
  prf_salt_b64url: string;
  created_utc: string;
  prf_supported_by_authenticator: boolean;
}

export interface PasskeyLoginResult {
  profile: AuthProfile;
  unwrappedVault: {
    kek: Uint8Array;
    ownerSeed: Uint8Array;
    ownerPublicKey: Uint8Array;
  } | null;
}

export interface PasskeyCheckinResult {
  status: PulseStatus;
  state_epoch: number;
  last_alive_utc?: string;
  last_active_checkin_utc: string;
  next_deadline_utc?: string;
  heartbeat_interval_sec?: number;
  server_time_utc?: string;
  already_applied?: boolean;
}

export type PasskeyContextIssue =
  | { kind: "loopback_ip"; localhostUrl: string }
  | { kind: "lan_or_http" };

function isIPLiteral(hostname: string): boolean {
  const clean = hostname.replace(/^\[|\]$/g, "");
  return /^(\d{1,3}\.){3}\d{1,3}$/.test(clean) || clean.includes(":");
}

export function getPasskeyContextIssue(): PasskeyContextIssue | null {
  if (typeof window === "undefined") return null;
  const { protocol, hostname, port, pathname, search, hash } = window.location;
  const lowerHost = hostname.toLowerCase();
  if (lowerHost === "127.0.0.1" || lowerHost === "::1" || lowerHost === "[::1]") {
    const portSuffix = port ? `:${port}` : "";
    return {
      kind: "loopback_ip",
      localhostUrl: `${protocol}//localhost${portSuffix}${pathname}${search}${hash}`,
    };
  }
  if (lowerHost === "localhost" || lowerHost.endsWith(".localhost")) {
    return null;
  }
  if (protocol !== "https:" || isIPLiteral(lowerHost)) {
    return { kind: "lan_or_http" };
  }
  return null;
}

export function isWebAuthnSupported(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.PublicKeyCredential !== "undefined" &&
    typeof navigator !== "undefined" &&
    typeof navigator.credentials?.create === "function" &&
    typeof navigator.credentials?.get === "function"
  );
}

function toArrayBuffer(bytes: Uint8Array): ArrayBuffer {
  const copy = new Uint8Array(bytes.byteLength);
  copy.set(bytes);
  return copy.buffer;
}

function bytesFromBufferSource(src: ArrayBuffer | ArrayBufferView): Uint8Array {
  if (src instanceof ArrayBuffer) return new Uint8Array(src.slice(0));
  return new Uint8Array(src.buffer.slice(src.byteOffset, src.byteOffset + src.byteLength));
}

function encodeBufferSource(src: ArrayBuffer | ArrayBufferView): string {
  return encodeBase64URL(bytesFromBufferSource(src));
}

function extractPRFOutput(cred: PublicKeyCredential): { enabled: boolean; first: Uint8Array | null } {
  const ext = (cred.getClientExtensionResults?.() ?? {}) as { prf?: PRFExtensionResult };
  const prf = ext.prf;
  if (!prf) return { enabled: false, first: null };
  const first = prf.results?.first ? bytesFromBufferSource(prf.results.first) : null;
  return {
    enabled: Boolean(prf.enabled || (first && first.byteLength === 32)),
    first: first && first.byteLength === 32 ? first : null,
  };
}

function normalizeWebAuthnError(err: unknown): Error {
  if (err instanceof DOMException) {
    if (err.name === "NotAllowedError") {
      return new Error("已取消验证或超时，请重试");
    }
    if (err.name === "InvalidStateError") {
      return new Error("这台设备已经绑定过了，无需重复添加");
    }
    if (err.name === "SecurityError") {
      const issue = getPasskeyContextIssue();
      if (issue?.kind === "loopback_ip") {
        return new Error("浏览器不允许在 127.0.0.1 下使用触控ID / 面容ID，请改用 localhost 地址打开");
      }
      return new Error("浏览器规定触控ID / 面容ID 不能在纯 IP 或普通 HTTP 下使用；本机请改用 localhost，内网请使用 HTTPS 域名（如 Tailscale 或内网证书）");
    }
    if (err.name === "NotSupportedError") {
      return new Error("当前浏览器或设备暂不支持这种验证方式");
    }
  }
  return err instanceof Error ? err : new Error(String(err));
}

async function wrapVaultKEKForPasskey(
  prfOutput: Uint8Array,
  prfSalt: Uint8Array,
  credID: string,
  vaultKEK: Uint8Array,
): Promise<KeyWrapEnvelope> {
  const passkeyKEK = await derivePasskeyKEK(prfOutput, prfSalt);
  try {
    return await wrapKeyWithKEK(passkeyKEK, vaultKEK, buildPasskeyVaultKEKAAD(credID));
  } finally {
    passkeyKEK.fill(0);
  }
}

export async function registerPasskey(
  label: string,
  vaultKEK?: Uint8Array | null,
): Promise<PasskeyRegisterResult> {
  if (!isWebAuthnSupported()) {
    throw new Error("当前浏览器不支持 WebAuthn 通行密钥（触控ID / 面容ID）");
  }
  const opts = await api<RegisterOptionsResponse>("/api/v1/auth/passkeys/register/options", {
    method: "POST",
    body: JSON.stringify({}),
  });
  const prfSaltBytes = decodeBase64URL(opts.prf_salt_b64url);

  const createOptions: CredentialCreationOptions = {
    publicKey: {
      challenge: toArrayBuffer(decodeBase64URL(opts.challenge)),
      rp: opts.rp,
      user: {
        id: toArrayBuffer(decodeBase64URL(opts.user.id)),
        name: opts.user.name,
        displayName: opts.user.displayName,
      },
      pubKeyCredParams: opts.pubKeyCredParams,
      authenticatorSelection: opts.authenticatorSelection,
      attestation: opts.attestation,
      excludeCredentials: opts.excludeCredentials.map((cred) => ({
        id: toArrayBuffer(decodeBase64URL(cred.id)),
        type: "public-key",
        transports: cred.transports,
      })),
      timeout: 60000,
      extensions: {
        prf: {
          eval: {
            first: toArrayBuffer(prfSaltBytes),
          },
        },
      } as AuthenticationExtensionsClientInputs,
    },
  };

  let created: Credential | null;
  try {
    created = await navigator.credentials.create(createOptions);
  } catch (err) {
    throw normalizeWebAuthnError(err);
  }
  if (!created || !(created instanceof PublicKeyCredential)) {
    throw new Error("未获取到有效的通行密钥凭证");
  }

  const response = created.response as AuthenticatorAttestationResponse;
  const credID = encodeBufferSource(created.rawId);
  const transports = typeof response.getTransports === "function" ? response.getTransports() : [];
  const prfRes = extractPRFOutput(created);

  let wrappedVaultKEKPasskey: KeyWrapEnvelope | undefined;
  let prfEnabled = false;
  if (vaultKEK && prfRes.first) {
    try {
      wrappedVaultKEKPasskey = await wrapVaultKEKForPasskey(prfRes.first, prfSaltBytes, credID, vaultKEK);
      prfEnabled = true;
    } catch {
      // Never abandon an already-created platform credential if local PRF wrapping fails; still register passkey for login/check-in.
      wrappedVaultKEKPasskey = undefined;
      prfEnabled = false;
    } finally {
      prfRes.first.fill(0);
    }
  } else {
    prfRes.first?.fill(0);
  }
  prfSaltBytes.fill(0);

  const verified = await api<{
    id: string;
    label: string;
    prf_enabled: boolean;
    prf_salt_b64url: string;
    created_utc: string;
  }>("/api/v1/auth/passkeys/register/verify", {
    method: "POST",
    body: JSON.stringify({
      challenge: opts.challenge,
      id: credID,
      label: label.trim(),
      transports,
      prf_enabled: prfEnabled,
      ...(wrappedVaultKEKPasskey ? { wrapped_vault_kek_passkey: wrappedVaultKEKPasskey } : {}),
      response: {
        clientDataJSON: encodeBufferSource(response.clientDataJSON),
        attestationObject: encodeBufferSource(response.attestationObject),
      },
    }),
  });

  return {
    ...verified,
    prf_supported_by_authenticator: prfRes.enabled,
  };
}

/**
 * Enable or rotate PRF one-tap vault unlock on an existing registered Passkey.
 * Requires the vault to already be unlocked in memory so we can wrap Owner_Vault_KEK locally.
 */
export async function enablePasskeyVaultWrap(
  credID: string,
  prfSaltB64URL: string,
  transports: string[],
  vaultKEK: Uint8Array,
): Promise<{ updated: boolean; prf_enabled: boolean; prf_salt_b64url: string }> {
  if (!isWebAuthnSupported()) {
    throw new Error("当前浏览器不支持 WebAuthn 通行密钥");
  }
  if (!prfSaltB64URL) {
    throw new Error("该通行密钥缺少 PRF 盐值，请移除后重新添加");
  }
  const prfSaltBytes = decodeBase64URL(prfSaltB64URL);
  const localChallenge = new Uint8Array(32);
  crypto.getRandomValues(localChallenge);

  let assertion: Credential | null;
  try {
    assertion = await navigator.credentials.get({
      publicKey: {
        challenge: toArrayBuffer(localChallenge),
        userVerification: "required",
        timeout: 60000,
        allowCredentials: [
          {
            id: toArrayBuffer(decodeBase64URL(credID)),
            type: "public-key",
            transports: transports as AuthenticatorTransport[],
          },
        ],
        extensions: {
          prf: {
            eval: {
              first: toArrayBuffer(prfSaltBytes),
            },
          },
        } as AuthenticationExtensionsClientInputs,
      },
    });
  } catch (err) {
    throw normalizeWebAuthnError(err);
  }
  if (!assertion || !(assertion instanceof PublicKeyCredential)) {
    throw new Error("未获取到有效的通行密钥验证响应");
  }
  const prfRes = extractPRFOutput(assertion);
  if (!prfRes.first) {
    throw new Error("当前浏览器或设备暂不支持 WebAuthn PRF 扩展（仍可无密码登录，解锁保险箱时回退主密码）");
  }
  try {
    const wrapped = await wrapVaultKEKForPasskey(prfRes.first, prfSaltBytes, credID, vaultKEK);
    return await api<{ updated: boolean; prf_enabled: boolean; prf_salt_b64url: string }>(
      `/api/v1/auth/passkeys/${encodeURIComponent(credID)}/vault-wrap`,
      {
        method: "PATCH",
        body: JSON.stringify({
          prf_salt_b64url: prfSaltB64URL,
          wrapped_vault_kek_passkey: wrapped,
        }),
      },
    );
  } finally {
    prfRes.first.fill(0);
  }
}

export async function loginWithPasskey(rememberDevice = false): Promise<PasskeyLoginResult> {
  if (!isWebAuthnSupported()) {
    throw new Error("当前浏览器不支持 WebAuthn 通行密钥");
  }
  const opts = await api<AssertionOptionsResponse>("/api/v1/auth/passkeys/login/options", {
    method: "POST",
    body: JSON.stringify({}),
  });
  if (!opts.available || !opts.challenge || !opts.allowCredentials?.length) {
    throw new Error("当前账号尚未绑定通行密钥，请先使用密码登录后在「设置」中绑定");
  }

  const evalByCredential: Record<string, { first: ArrayBuffer }> = {};
  for (const cred of opts.allowCredentials) {
    if (cred.prf_enabled && cred.prf_salt_b64url) {
      evalByCredential[cred.id] = {
        first: toArrayBuffer(decodeBase64URL(cred.prf_salt_b64url)),
      };
    }
  }

  const getOptions: CredentialRequestOptions = {
    publicKey: {
      challenge: toArrayBuffer(decodeBase64URL(opts.challenge)),
      rpId: opts.rp_id,
      userVerification: opts.userVerification ?? "required",
      timeout: 60000,
      allowCredentials: opts.allowCredentials.map((cred) => ({
        id: toArrayBuffer(decodeBase64URL(cred.id)),
        type: "public-key",
        transports: cred.transports,
      })),
      ...(Object.keys(evalByCredential).length > 0
        ? {
            extensions: {
              prf: { evalByCredential },
            } as AuthenticationExtensionsClientInputs,
          }
        : {}),
    },
  };

  let assertion: Credential | null;
  try {
    assertion = await navigator.credentials.get(getOptions);
  } catch (err) {
    throw normalizeWebAuthnError(err);
  }
  if (!assertion || !(assertion instanceof PublicKeyCredential)) {
    throw new Error("未获取到有效的通行密钥认证响应");
  }

  const response = assertion.response as AuthenticatorAssertionResponse;
  const credID = encodeBufferSource(assertion.rawId);
  const prfRes = extractPRFOutput(assertion);

  try {
    const profile = await api<AuthProfile>("/api/v1/auth/passkeys/login/verify", {
      method: "POST",
      body: JSON.stringify({
        challenge: opts.challenge,
        id: credID,
        remember_device: rememberDevice,
        response: {
          clientDataJSON: encodeBufferSource(response.clientDataJSON),
          authenticatorData: encodeBufferSource(response.authenticatorData),
          signature: encodeBufferSource(response.signature),
        },
      }),
    });

    let unwrappedVault: PasskeyLoginResult["unwrappedVault"] = null;
    if (
      prfRes.first &&
      profile.passkey_prf_enabled &&
      profile.passkey_prf_salt_b64url &&
      profile.wrapped_vault_kek_passkey
    ) {
      const prfSalt = decodeBase64URL(profile.passkey_prf_salt_b64url);
      const passkeyKEK = await derivePasskeyKEK(prfRes.first, prfSalt);
      let kek: Uint8Array | null = null;
      try {
        kek = await unwrapKeyWithKEK(
          passkeyKEK,
          profile.wrapped_vault_kek_passkey,
          buildPasskeyVaultKEKAAD(profile.passkey_id || credID),
        );
        const ownerSeed = await unwrapKeyWithKEK(
          kek,
          profile.wrapped_sign_priv_owner,
          lenPrefix(utf8("afterglow-sign-priv-v1")),
        );
        unwrappedVault = {
          kek,
          ownerSeed,
          ownerPublicKey: decodeBase64URL(profile.owner_sign_pub_b64url),
        };
        kek = null; // Ownership transferred
      } catch {
        // Fallback cleanly to manual vault passphrase unlock if PRF unwrap fails
        kek?.fill(0);
      } finally {
        passkeyKEK.fill(0);
      }
    }

    return { profile, unwrappedVault };
  } finally {
    prfRes.first?.fill(0);
  }
}

export async function checkinWithPasskey(): Promise<PasskeyCheckinResult> {
  if (!isWebAuthnSupported()) {
    throw new Error("当前浏览器不支持 WebAuthn 通行密钥");
  }
  const opts = await api<AssertionOptionsResponse>("/api/v1/pulse/passkey-checkin/options", {
    method: "POST",
    body: JSON.stringify({}),
  });
  if (!opts.available || !opts.challenge || !opts.allowCredentials?.length) {
    throw new Error("当前账号尚未绑定通行密钥，请先登录后在「设置」中绑定设备");
  }

  let assertion: Credential | null;
  try {
    assertion = await navigator.credentials.get({
      publicKey: {
        challenge: toArrayBuffer(decodeBase64URL(opts.challenge)),
        rpId: opts.rp_id,
        userVerification: opts.userVerification ?? "required",
        timeout: 60000,
        allowCredentials: opts.allowCredentials.map((cred) => ({
          id: toArrayBuffer(decodeBase64URL(cred.id)),
          type: "public-key",
          transports: cred.transports,
        })),
      },
    });
  } catch (err) {
    throw normalizeWebAuthnError(err);
  }
  if (!assertion || !(assertion instanceof PublicKeyCredential)) {
    throw new Error("未获取到有效的通行密钥验证响应");
  }

  const response = assertion.response as AuthenticatorAssertionResponse;
  const credID = encodeBufferSource(assertion.rawId);

  return api<PasskeyCheckinResult>("/api/v1/pulse/passkey-checkin/verify", {
    method: "POST",
    body: JSON.stringify({
      challenge: opts.challenge,
      id: credID,
      response: {
        clientDataJSON: encodeBufferSource(response.clientDataJSON),
        authenticatorData: encodeBufferSource(response.authenticatorData),
        signature: encodeBufferSource(response.signature),
      },
    }),
  });
}

export async function reauthWithPasskey(): Promise<{ reauthenticated: boolean; method: string; last_reauth_utc: string }> {
  if (!isWebAuthnSupported()) {
    throw new Error("当前浏览器不支持 WebAuthn 通行密钥");
  }
  const opts = await api<AssertionOptionsResponse>("/api/v1/auth/passkeys/reauth/options", {
    method: "POST",
    body: JSON.stringify({}),
  });
  if (!opts.available || !opts.challenge || !opts.allowCredentials?.length) {
    throw new Error("当前账号尚未绑定通行密钥，请先在「设置」中绑定设备或改用登录密码复核");
  }

  let assertion: Credential | null;
  try {
    assertion = await navigator.credentials.get({
      publicKey: {
        challenge: toArrayBuffer(decodeBase64URL(opts.challenge)),
        rpId: opts.rp_id,
        userVerification: opts.userVerification ?? "required",
        timeout: 60000,
        allowCredentials: opts.allowCredentials.map((cred) => ({
          id: toArrayBuffer(decodeBase64URL(cred.id)),
          type: "public-key",
          transports: cred.transports,
        })),
      },
    });
  } catch (err) {
    throw normalizeWebAuthnError(err);
  }
  if (!assertion || !(assertion instanceof PublicKeyCredential)) {
    throw new Error("未获取到有效的通行密钥验证响应");
  }

  const response = assertion.response as AuthenticatorAssertionResponse;
  const credID = encodeBufferSource(assertion.rawId);

  return api<{ reauthenticated: boolean; method: string; last_reauth_utc: string }>("/api/v1/auth/passkeys/reauth/verify", {
    method: "POST",
    body: JSON.stringify({
      challenge: opts.challenge,
      id: credID,
      response: {
        clientDataJSON: encodeBufferSource(response.clientDataJSON),
        authenticatorData: encodeBufferSource(response.authenticatorData),
        signature: encodeBufferSource(response.signature),
      },
    }),
  });
}
