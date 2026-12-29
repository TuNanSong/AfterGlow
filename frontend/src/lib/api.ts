import type { ApiErrorShape } from "../types";

let csrfToken = "";
let csrfRefreshInFlight: Promise<string | null> | null = null;
let reauthHandler: (() => Promise<boolean>) | null = null;

export function setCSRFToken(token: string) {
  csrfToken = token;
}

async function refreshCSRFTokenFromSession(): Promise<string | null> {
  if (csrfRefreshInFlight) return csrfRefreshInFlight;
  csrfRefreshInFlight = (async () => {
    const controller = new AbortController();
    const timer = globalThis.setTimeout(() => controller.abort(), 8000);
    try {
      const res = await fetch("/api/v1/auth/me", {
        method: "GET",
        credentials: "include",
        signal: controller.signal,
      });
      if (res.status === 401 && typeof window !== "undefined") {
        window.dispatchEvent(new CustomEvent("afterglow:session-expired"));
        return null;
      }
      if (!res.ok) return null;
      const body = (await res.json().catch(() => null)) as
        | { ok?: boolean; data?: { csrf_token?: unknown } }
        | null;
      const next = body?.ok && typeof body.data?.csrf_token === "string" ? body.data.csrf_token : "";
      if (!next) return null;
      csrfToken = next;
      return next;
    } catch {
      return null;
    } finally {
      globalThis.clearTimeout(timer);
      csrfRefreshInFlight = null;
    }
  })();
  return csrfRefreshInFlight;
}

export function registerReauthHandler(handler: (() => Promise<boolean>) | null) {
  reauthHandler = handler;
}

export class ApiError extends Error {
  status: number;
  code: string;
  uncertain?: boolean;

  constructor(status: number, error: ApiErrorShape, uncertain = false) {
    super(error.message);
    this.name = "ApiError";
    this.status = status;
    this.code = error.code;
    this.uncertain = uncertain;
  }
}

export interface ApiOptions extends RequestInit {
  timeoutMs?: number;
  idempotencyKey?: string;
  _reauthRetried?: boolean;
  _csrfRetried?: boolean;
}

const DEFAULT_API_TIMEOUT_MS = 15000;

export function isOffline(): boolean {
  return typeof navigator !== "undefined" && navigator.onLine === false;
}

export function isOfflineError(reason: unknown): boolean {
  return reason instanceof ApiError && reason.code === "OFFLINE";
}

export function isUncertainNetworkError(reason: unknown): boolean {
  if (reason instanceof ApiError) {
    if (reason.code === "OFFLINE") return false;
    return Boolean(reason.uncertain) || reason.code === "NETWORK_TIMEOUT" || reason.code === "NETWORK_UNCERTAIN";
  }
  return false;
}

export async function api<T>(path: string, options: ApiOptions = {}): Promise<T> {
  const {
    timeoutMs = DEFAULT_API_TIMEOUT_MS,
    idempotencyKey,
    _reauthRetried = false,
    _csrfRetried = false,
    signal: externalSignal,
    ...rest
  } = options;
  const method = (rest.method ?? "GET").toUpperCase();
  const isMutation = !["GET", "HEAD", "OPTIONS"].includes(method);
  const headers = new Headers(rest.headers);
  if (rest.body && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
  if (isMutation && csrfToken) {
    headers.set("X-CSRF-Token", csrfToken);
  }
  if (idempotencyKey) {
    headers.set("Idempotency-Key", idempotencyKey);
  }

  if (isOffline()) {
    throw new ApiError(0, {
      code: "OFFLINE",
      message: "当前设备处于离线状态，请求尚未发出，请恢复网络后重试",
    }, false);
  }

  const controller = new AbortController();
  let timedOut = false;
  const timer = timeoutMs > 0
    ? globalThis.setTimeout(() => {
        timedOut = true;
        controller.abort();
      }, timeoutMs)
    : undefined;

  const onExternalAbort = () => controller.abort();
  if (externalSignal) {
    if (externalSignal.aborted) controller.abort();
    else externalSignal.addEventListener("abort", onExternalAbort, { once: true });
  }

  let response: Response;
  try {
    response = await fetch(path, {
      ...rest,
      method,
      headers,
      credentials: "include",
      signal: controller.signal,
    });
  } catch (err) {
    if (timedOut) {
      throw new ApiError(0, {
        code: "NETWORK_TIMEOUT",
        message: "请求超时，结果暂未确认。请先核对操作记录。",
      }, true);
    }
    if (externalSignal?.aborted) {
      throw err;
    }
    throw new ApiError(0, {
      code: "NETWORK_UNCERTAIN",
      message: "网络连接中断，结果暂未确认。请联网后核对记录。",
    }, true);
  } finally {
    if (timer !== undefined) globalThis.clearTimeout(timer);
    if (externalSignal) externalSignal.removeEventListener("abort", onExternalAbort);
  }

  const contentType = response.headers.get("Content-Type") ?? "";
  const isGatewayUncertain = isMutation && [502, 503, 504].includes(response.status);
  if (!contentType.includes("application/json")) {
    if (!response.ok) {
      throw new ApiError(
        response.status,
        {
          code: isGatewayUncertain ? "NETWORK_UNCERTAIN" : "HTTP_ERROR",
          message: isGatewayUncertain
            ? `网关暂时不可用（${response.status}）。请先核对操作结果。`
            : `请求失败（${response.status}）`,
        },
        isGatewayUncertain,
      );
    }
    throw new ApiError(
      response.status,
      {
        code: "INVALID_RESPONSE",
        message: isMutation
          ? "服务器返回了非 JSON 响应（可能经过了代理拦截页），操作结果暂未确认，请检查网络并刷新核对状态"
          : "服务器返回了非 JSON 响应，请检查网络连接或代理配置",
      },
      isMutation,
    );
  }

  let rawEnvelope: unknown;
  try {
    rawEnvelope = await response.json();
  } catch {
    throw new ApiError(
      response.status,
      {
        code: "NETWORK_UNCERTAIN",
        message: "回执不完整，请先核对操作结果。",
      },
      isMutation,
    );
  }

  if (
    !rawEnvelope ||
    typeof rawEnvelope !== "object" ||
    Array.isArray(rawEnvelope) ||
    typeof (rawEnvelope as Record<string, unknown>).ok !== "boolean"
  ) {
    throw new ApiError(
      response.status,
      {
        code: "INVALID_RESPONSE",
        message: "服务器响应格式异常，请稍后重试或检查服务版本",
      },
      isMutation,
    );
  }

  const envelope = rawEnvelope as { ok: true; data: T } | { ok: false; error?: Partial<ApiErrorShape> };

  if (!response.ok || !envelope.ok) {
    const hasStructuredServerError =
      !envelope.ok &&
      Boolean(envelope.error) &&
      typeof envelope.error === "object" &&
      typeof envelope.error.code === "string" &&
      typeof envelope.error.message === "string";
    const error: ApiErrorShape = hasStructuredServerError
      ? { code: envelope.error!.code!, message: envelope.error!.message! }
      : { code: "HTTP_ERROR", message: `请求失败（${response.status}）` };
    if (response.status === 401 && ["UNAUTHORIZED", "SESSION_EXPIRED"].includes(error.code) && typeof window !== "undefined") {
      window.dispatchEvent(new CustomEvent("afterglow:session-expired"));
    }
    if (
      response.status === 403 &&
      error.code === "CSRF_INVALID" &&
      isMutation &&
      !_csrfRetried &&
      path !== "/api/v1/auth/me"
    ) {
      const refreshed = await refreshCSRFTokenFromSession();
      if (refreshed) {
        return api<T>(path, { ...options, _csrfRetried: true });
      }
    }
    if (
      response.status === 403 &&
      error.code === "REAUTH_REQUIRED" &&
      !_reauthRetried &&
      path !== "/api/v1/auth/reauth" &&
      reauthHandler
    ) {
      const ok = await reauthHandler();
      if (ok) {
        return api<T>(path, { ...options, _reauthRetried: true });
      }
    }
    // If the server explicitly returned a structured JSON error envelope (e.g. NOTIFY_TEST_FAILED on 502),
    // the operation result is definitely known rather than network-uncertain.
    throw new ApiError(response.status, error, isGatewayUncertain && !hasStructuredServerError);
  }
  return envelope.data;
}

export async function downloadFile(path: string, filename: string, timeoutMs = 60000) {
  const controller = new AbortController();
  let timedOut = false;
  const timer = globalThis.setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, timeoutMs);
  let response: Response;
  try {
    response = await fetch(path, { credentials: "include", signal: controller.signal });
  } catch (err) {
    if (timedOut) {
      throw new ApiError(0, { code: "NETWORK_TIMEOUT", message: "文件下载超时，请检查网络后重试" });
    }
    throw err;
  } finally {
    globalThis.clearTimeout(timer);
  }
  if (!response.ok) {
    const body = (await response.json().catch(() => null)) as { error?: ApiErrorShape } | null;
    throw new ApiError(response.status, body?.error ?? { code: "DOWNLOAD_FAILED", message: "下载失败" });
  }
  const blob = await response.blob();
  saveBlob(blob, filename);
  return response.headers.get("X-Afterglow-SHA256");
}

export function saveBlob(content: BlobPart, filename: string, type = "application/octet-stream") {
  const blob = content instanceof Blob ? content : new Blob([content], { type });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function jsonBody(value: unknown): RequestInit {
  return { body: JSON.stringify(value) };
}
