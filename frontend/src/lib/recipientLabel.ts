import { MAX_RECIPIENT_LABEL_BYTES, utf8 } from "../crypto";

// Both entry points must accept labels that fit the signed handoff format.
export function recipientLabelError(value: string): string {
  const label = value.trim();
  if (!label) return "请填写称呼。";
  if (utf8(label).byteLength > MAX_RECIPIENT_LABEL_BYTES) {
    return `称呼过长，请缩短至 ${MAX_RECIPIENT_LABEL_BYTES} 字节以内（约 ${Math.floor(MAX_RECIPIENT_LABEL_BYTES / 3)} 个汉字）。`;
  }
  return "";
}
