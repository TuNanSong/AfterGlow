import { useCallback, useEffect, useRef, useState } from "react";
import type { PulseStatus } from "../types";

export function cx(...values: Array<string | false | null | undefined>) {
  return values.filter(Boolean).join(" ");
}

export function formatDate(value: string | undefined, withTime = true) {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat("zh-CN", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    ...(withTime ? { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false } : {}),
  }).format(date);
}

export function formatHumanTime(value: string | undefined, serverTimeISO?: string): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  const now = serverTimeISO && Number.isFinite(Date.parse(serverTimeISO)) ? new Date(serverTimeISO) : new Date();
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();
  const hhmm = new Intl.DateTimeFormat("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  }).format(date);
  if (sameDay) return `今天 ${hhmm}`;
  const sameYear = date.getFullYear() === now.getFullYear();
  if (sameYear) {
    return `${date.getMonth() + 1}月${date.getDate()}日 ${hhmm}`;
  }
  return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日 ${hhmm}`;
}

export function formatDuration(seconds: number) {
  if (seconds >= 86400 && seconds % 86400 === 0) return `${seconds / 86400} 天`;
  if (seconds >= 3600 && seconds % 3600 === 0) return `${seconds / 3600} 小时`;
  if (seconds >= 60 && seconds % 60 === 0) return `${seconds / 60} 分钟`;
  return `${seconds} 秒`;
}

export function nextCheckinDeadline(lastAlive: string, heartbeatSeconds: number) {
  if (!lastAlive) return "";
  const ts = Date.parse(lastAlive);
  if (!Number.isFinite(ts)) return "";
  return new Date(ts + heartbeatSeconds * 1000).toISOString().replace(/\.\d{3}Z$/, "Z");
}

export const pulseLabels: Record<PulseStatus, string> = {
  UNINITIALIZED: "尚未初始化",
  ACTIVE: "平安在线",
  WARNING: "失联预警",
  GRACE: "冷静确认期",
  VERIFICATION: "见证核实中",
  OBJECTION_WINDOW: "异议窗口",
  REVIEW_REQUIRED: "需要人工复核",
  RELEASING: "遗愿释放中",
  RELEASE_SUBMITTED: "交付已提交",
  PAUSED_ANOMALY: "异常安全暂停",
};

export function pulseTone(status: PulseStatus): "green" | "amber" | "red" | "neutral" {
  if (status === "ACTIVE") return "green";
  if (["WARNING", "GRACE", "VERIFICATION", "OBJECTION_WINDOW"].includes(status)) return "amber";
  if (["REVIEW_REQUIRED", "PAUSED_ANOMALY"].includes(status)) return "red";
  return "neutral";
}

export async function copyText(text: string) {
  if (navigator.clipboard && window.isSecureContext) {
    await navigator.clipboard.writeText(text);
    return;
  }
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.top = "-9999px";
  textarea.style.opacity = "0";
  document.body.appendChild(textarea);
  textarea.select();
  try {
    const ok = document.execCommand("copy");
    if (!ok) throw new Error("浏览器拒绝复制到剪贴板，请手动复制");
  } finally {
    document.body.removeChild(textarea);
  }
}

function uniformRandomIndex(limit: number): number {
  if (limit <= 1 || limit > 256) throw new Error("invalid random range");
  const maxValid = 256 - (256 % limit);
  const buf = new Uint8Array(16);
  for (;;) {
    crypto.getRandomValues(buf);
    for (let i = 0; i < buf.length; i += 1) {
      if (buf[i] < maxValid) return buf[i] % limit;
    }
  }
}

export function randomSecret(length = 32) {
  const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789";
  let out = "";
  for (let i = 0; i < length; i += 1) {
    out += alphabet[uniformRandomIndex(alphabet.length)];
  }
  return out;
}

// 256 distinct, easy-to-transcribe words (8 bits per word) combined with an 8-char Crockford Base32 group (40 bits)
// => 6 * 8 + 40 = 88 bits of uniform entropy and ~45+ ASCII characters (always >= 20 chars).
const phraseWords = [
  "acorn", "alder", "amber", "anchor", "anise", "apple", "apron", "arbor",
  "aspen", "aster", "atlas", "autumn", "badge", "baker", "bamboo", "banjo",
  "banyan", "barley", "basin", "beacon", "beech", "berry", "birch", "bison",
  "blossom", "boulder", "breeze", "bridge", "brook", "brush", "cabin", "cairn",
  "camber", "camel", "candle", "canopy", "canyon", "canvas", "cedar", "chalk",
  "chapel", "cherry", "chime", "cider", "cinder", "citron", "clay", "cliff",
  "clover", "cobalt", "cocoa", "compass", "copper", "coral", "cotton", "cove",
  "cradle", "crane", "creek", "crest", "cricket", "crocus", "crown", "crystal",
  "cypress", "dahlia", "daisy", "dawn", "delta", "dewdrop", "dill", "dolphin",
  "dove", "drift", "dune", "eagle", "earth", "echo", "egret", "elder",
  "elm", "ember", "emerald", "fable", "falcon", "fennel", "fern", "fiddle",
  "field", "fig", "finch", "fir", "fjord", "flame", "flax", "flint",
  "flora", "flute", "forest", "fossil", "fountain", "fox", "frost", "garden",
  "garnet", "gazelle", "gecko", "ginger", "glacier", "glade", "gleam", "glen",
  "granite", "grape", "grove", "harbor", "harvest", "haven", "hawk", "hazel",
  "hearth", "heather", "heron", "hickory", "hill", "hollow", "honey", "horizon",
  "indigo", "iris", "island", "ivory", "ivy", "jade", "jasmine", "jasper",
  "juniper", "kayak", "kelp", "kestrel", "kettle", "kiln", "kindle", "lagoon",
  "lantern", "larch", "lark", "laurel", "lavender", "leaf", "lemon", "lichen",
  "lilac", "linden", "linen", "lotus", "lumen", "maple", "marble", "marigold",
  "marsh", "meadow", "melon", "mesa", "mica", "mill", "mint", "mirror",
  "mist", "monarch", "moon", "morning", "moss", "mulberry", "myrtle", "nectar",
  "nest", "nimbus", "nutmeg", "oak", "oasis", "oat", "ochre", "olive",
  "onyx", "opal", "orange", "orchard", "orchid", "oriole", "osprey", "otter",
  "owl", "palace", "palm", "pansy", "papaya", "paper", "parcel", "parsley",
  "pasture", "pebble", "pecan", "pelican", "peony", "pepper", "perch", "petal",
  "pewter", "phoenix", "picnic", "pillar", "pine", "pipit", "plover", "plum",
  "pond", "poplar", "poppy", "porch", "prairie", "prism", "quail", "quartz",
  "quill", "quince", "rain", "raven", "reed", "reef", "ridge", "river",
  "robin", "rose", "rowan", "ruby", "saffron", "sage", "sail", "salmon",
  "sandal", "sapphire", "satin", "savanna", "scarf", "schooner", "sequoia", "sesame",
  "shell", "shingle", "shore", "sierra", "silk", "silver", "skylark", "slate",
];

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";

export function generatePassphrase() {
  const words: string[] = [];
  for (let i = 0; i < 6; i += 1) {
    words.push(phraseWords[uniformRandomIndex(phraseWords.length)]);
  }
  let suffix = "";
  for (let i = 0; i < 8; i += 1) {
    suffix += crockfordAlphabet[uniformRandomIndex(crockfordAlphabet.length)];
  }
  return `${words.join("-")}-${suffix.slice(0, 4)}-${suffix.slice(4)}`;
}

export function useAsyncData<T>(loader: (signal: AbortSignal) => Promise<T>, dependencies: unknown[] = [], enabled = true) {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const seqRef = useRef(0);
  useEffect(() => {
    const seq = ++seqRef.current;
    if (!enabled) return;
    const controller = new AbortController();
    let alive = true;
    setLoading(true);
    setError("");
    Promise.resolve()
      .then(async () => {
        if (!alive) return;
        const value = await loader(controller.signal);
        if (alive && seq === seqRef.current) setData(value);
      })
      .catch((reason: unknown) => { if (alive && seq === seqRef.current) setError(errorMessage(reason)); })
      .finally(() => { if (alive && seq === seqRef.current) setLoading(false); });
    return () => { alive = false; controller.abort(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...dependencies, revision, enabled]);
  const reload = useCallback(() => setRevision((value) => value + 1), []);
  const isRefreshing = loading && data !== null;
  const isStale = Boolean(error && data !== null);
  return { data, setData, loading, isRefreshing, isStale, error, reload };
}

type VaultDraftGuard = () => boolean;
const vaultDraftGuards = new Set<VaultDraftGuard>();

export function registerVaultDraftGuard(guard: VaultDraftGuard): () => void {
  vaultDraftGuards.add(guard);
  return () => {
    vaultDraftGuards.delete(guard);
  };
}

export function hasUnsavedVaultDraft(): boolean {
  for (const guard of vaultDraftGuards) {
    if (guard()) return true;
  }
  return false;
}

const settingsDraftGuards = new Set<VaultDraftGuard>();

export function registerSettingsDraftGuard(guard: VaultDraftGuard): () => void {
  settingsDraftGuards.add(guard);
  return () => {
    settingsDraftGuards.delete(guard);
  };
}

export function hasUnsavedSettingsDraft(): boolean {
  for (const guard of settingsDraftGuards) {
    if (guard()) return true;
  }
  return false;
}

export function extractHashToken() {
  const params = new URLSearchParams(window.location.hash.replace(/^#/, ""));
  return params.get("token")?.trim() ?? "";
}

const CRYPTO_ERROR_MESSAGES: Record<string, string> = {
  INVALID_PAPER_KEY: "这串密钥格式不对，请检查前缀和连字符是否完整",
  INVALID_CHECKSUM: "这串密钥可能抄错或漏了字符，请对照核对后再试",
  DECRYPTION_FAILED: "密码或密钥不对，打不开这份加密内容",
  WEAK_KILL_SWITCH: "紧急撤回码长度不足，请粘贴完整的撤回码",
  INVALID_SIGNATURE: "内容防伪签名验证未通过，文件可能已被改动",
  INVALID_KDF_PARAMS: "加密参数校验未通过，请刷新页面后重试",
  INVALID_KEY_LENGTH: "密钥长度异常，请检查是否粘贴完整",
  INVALID_NONCE_LENGTH: "加密数据格式异常，无法解密",
  EMPTY_PASSPHRASE: "请先输入密码",
};

export function errorMessage(reason: unknown): string {
  if (reason && typeof reason === "object" && "code" in reason) {
    const code = String((reason as { code?: unknown }).code ?? "");
    if (CRYPTO_ERROR_MESSAGES[code]) return CRYPTO_ERROR_MESSAGES[code];
  }
  if (reason instanceof Error) {
    const msg = reason.message || "";
    if (/AES-GCM authentication|decryption failed/i.test(msg)) return CRYPTO_ERROR_MESSAGES.DECRYPTION_FAILED;
    if (/checksum mismatch/i.test(msg)) return CRYPTO_ERROR_MESSAGES.INVALID_CHECKSUM;
    if (/Expected paper-key prefix|Invalid Crockford|Expected 55 Base32/i.test(msg)) return CRYPTO_ERROR_MESSAGES.INVALID_PAPER_KEY;
    if (/Kill switch code must be at least/i.test(msg)) return CRYPTO_ERROR_MESSAGES.WEAK_KILL_SWITCH;
    return msg || "操作未完成，请稍后重试";
  }
  return "操作未完成，请稍后重试";
}

export function createIdempotencyKey(prefix = "ag"): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return `${prefix}-${crypto.randomUUID()}`;
  }
  return `${prefix}-${Date.now().toString(36)}-${randomSecret(16)}`;
}

export function detectInAppBrowser(): string | null {
  if (typeof navigator === "undefined") return null;
  const ua = navigator.userAgent || "";
  if (/MicroMessenger/i.test(ua)) return "微信内置浏览器";
  if (/DingTalk/i.test(ua)) return "钉钉内置浏览器";
  if (/QQ\//i.test(ua)) return "QQ 内置浏览器";
  if (/Weibo/i.test(ua)) return "微博内置浏览器";
  return null;
}

export function formatRemainingFromNow(deadlineISO?: string, serverTimeISO?: string): string {
  if (!deadlineISO) return "";
  const deadlineMs = Date.parse(deadlineISO);
  if (!Number.isFinite(deadlineMs)) return "";
  const nowMs = serverTimeISO && Number.isFinite(Date.parse(serverTimeISO)) ? Date.parse(serverTimeISO) : Date.now();
  const diffSec = Math.max(0, Math.floor((deadlineMs - nowMs) / 1000));
  if (diffSec < 60) return "不足 1 分钟";
  const days = Math.floor(diffSec / 86400);
  const hours = Math.floor((diffSec % 86400) / 3600);
  const minutes = Math.floor((diffSec % 3600) / 60);
  if (days >= 1) return `${days} 天 ${hours} 小时`;
  if (hours >= 1) return `${hours} 小时 ${minutes} 分钟`;
  return `${minutes} 分钟`;
}
