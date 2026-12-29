export const ATTACHMENT_BUNDLE_SCHEMA_V1 = "afterglow.attachment_bundle.v1" as const;

export const MAX_ATTACHMENT_COUNT = 5;
export const MAX_ATTACHMENT_TOTAL_BYTES = 12 * 1024 * 1024; // 12 MiB raw single-recipient ceiling
export const MAX_VAULT_BODY_SAFE_BYTES = 34 * 1024 * 1024; // Leave margin under backend 38 MiB limit

export function maxAttachmentBytesForRecipients(recipientCount: number): number {
  const copies = Math.max(1, recipientCount) + 1; // top-level payload + 1 copy per grant manifest
  // Base64 expansion (~1.34x) inside JSON + AES-GCM base64url (~1.34x) ≈ 1.80x per copy
  const safeRaw = Math.floor(MAX_VAULT_BODY_SAFE_BYTES / (copies * 1.85));
  return Math.max(512 * 1024, Math.min(MAX_ATTACHMENT_TOTAL_BYTES, safeRaw));
}

export interface VaultAttachmentFile {
  id: string;
  name: string;
  mime: string;
  size: number;
  data_b64: string;
}

export interface AttachmentBundlePayload {
  schema: typeof ATTACHMENT_BUNDLE_SCHEMA_V1;
  title: string;
  notes: string;
  files: VaultAttachmentFile[];
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

export function isPreviewableImage(mime: string): boolean {
  return ["image/png", "image/jpeg", "image/webp", "image/gif"].includes(mime.toLowerCase());
}

export function parseAttachmentBundle(rawText: string): AttachmentBundlePayload | null {
  const trimmed = rawText.trim();
  if (!trimmed.startsWith("{")) return null;
  try {
    const parsed = JSON.parse(trimmed) as Partial<AttachmentBundlePayload>;
    if (parsed && parsed.schema === ATTACHMENT_BUNDLE_SCHEMA_V1 && Array.isArray(parsed.files)) {
      const files = parsed.files
        .filter(
          (f): f is VaultAttachmentFile =>
            Boolean(
              f &&
              typeof f.name === "string" &&
              f.name.length > 0 &&
              typeof f.data_b64 === "string" &&
              /^[A-Za-z0-9+/=\s]*$/.test(f.data_b64),
            ),
        )
        .slice(0, MAX_ATTACHMENT_COUNT)
        .map((f, idx) => ({
          id: typeof f.id === "string" && f.id ? f.id : `att-${idx}`,
          name: f.name,
          mime: typeof f.mime === "string" && f.mime ? f.mime : "application/octet-stream",
          size: typeof f.size === "number" && Number.isFinite(f.size) && f.size >= 0 ? f.size : Math.floor((f.data_b64.length * 3) / 4),
          data_b64: f.data_b64.replace(/\s+/g, ""),
        }));
      return {
        schema: ATTACHMENT_BUNDLE_SCHEMA_V1,
        title: typeof parsed.title === "string" ? parsed.title : "",
        notes: typeof parsed.notes === "string" ? parsed.notes : "",
        files,
      };
    }
    return null;
  } catch {
    return null;
  }
}

export function serializeAttachmentBundle(payload: AttachmentBundlePayload): string {
  return JSON.stringify(payload);
}

export function readFileAsAttachment(file: File, signal?: AbortSignal): Promise<VaultAttachmentFile> {
  return new Promise((resolve, reject) => {
    signal?.throwIfAborted();
    const reader = new FileReader();
    const cleanup = () => {
      signal?.removeEventListener("abort", cancel);
      reader.onload = reader.onerror = reader.onabort = null;
    };
    const cancel = () => {
      cleanup();
      if (reader.readyState === FileReader.LOADING) reader.abort();
      reject(new DOMException("已取消读取附件", "AbortError"));
    };
    signal?.addEventListener("abort", cancel, { once: true });
    reader.onabort = cancel;
    reader.onerror = () => {
      cleanup();
      reject(new Error(`读取文件「${file.name}」失败`));
    };
    reader.onload = () => {
      cleanup();
      const result = String(reader.result ?? "");
      const comma = result.indexOf(",");
      const b64 = comma >= 0 ? result.slice(comma + 1) : result;
      resolve({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        name: file.name,
        mime: file.type || "application/octet-stream",
        size: file.size,
        data_b64: b64,
      });
    };
    try {
      reader.readAsDataURL(file);
    } catch (reason) {
      cleanup();
      reject(reason);
    }
  });
}

export function base64ToBlob(b64: string, mime: string): Blob {
  let binary: string;
  try {
    binary = atob(b64.replace(/\s+/g, ""));
  } catch {
    throw new Error("附件数据格式已损坏，无法解码下载");
  }
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return new Blob([bytes], { type: mime || "application/octet-stream" });
}
