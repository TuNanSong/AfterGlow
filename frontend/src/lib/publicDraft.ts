import type { PublicLegacyPost } from "../types";
import { api } from "./api";
import type { Receipt } from "./vaultReceipt";

export type PostWrite = Pick<PublicLegacyPost, "id" | "slug" | "title" | "content_markdown" | "author_display_name" | "tags" | "status" | "publish_on_release">;
type Problem = { field: "title" | "body" | "author" | "tags" | "slug"; message: string };
const encoder = new TextEncoder();

// Match the server's UTF-8 limits before sending. Never silently truncate a title or signature.
export function postProblem(post: PostWrite): Problem | null {
  if (!post.title) return { field: "title", message: "请填写标题" };
  if (encoder.encode(post.title).length > 200) return { field: "title", message: "标题过长，请缩短至约 66 个汉字以内。" };
  if (!post.content_markdown.trim()) return { field: "body", message: "请填写正文" };
  if (encoder.encode(post.content_markdown.trim()).length > 256 * 1024) return { field: "body", message: "正文超过 256 KB，请分篇保存。" };
  if (encoder.encode(post.author_display_name).length > 80) return { field: "author", message: "署名过长，请缩短至约 26 个汉字以内。" };
  if (post.tags.length > 12) return { field: "tags", message: "最多 12 个标签，请删去 " + (post.tags.length - 12) + " 个。" };
  const index = post.tags.findIndex(tag => encoder.encode(tag).length > 32);
  if (index >= 0) return { field: "tags", message: "第 " + (index + 1) + " 个标签过长，请缩短至约 10 个汉字以内。" };
  if (post.slug && !/^[a-z0-9][a-z0-9-]{1,62}[a-z0-9]$/.test(post.slug)) {
    return { field: "slug", message: "短链接需 3 至 64 位英文或数字，中间可用短横线。" };
  }
  return null;
}

function matches(actual: PublicLegacyPost, expected: PostWrite, ownerName: string) {
  return actual.id === expected.id && actual.title === expected.title &&
    (expected.slug ? actual.slug === expected.slug : Boolean(actual.slug)) &&
    actual.author_display_name === (expected.author_display_name || ownerName) &&
    actual.content_markdown === expected.content_markdown.trim() &&
    JSON.stringify(actual.tags) === JSON.stringify(expected.tags) &&
    actual.status === expected.status && actual.publish_on_release === expected.publish_on_release;
}

// A draft and a scheduled post may contain identical text. Reconcile status too.
export async function checkPostWrite(sent: PostWrite, original: PublicLegacyPost | null, ownerName: string): Promise<Receipt<PublicLegacyPost>> {
  try {
    const posts = await api<PublicLegacyPost[]>("/api/v1/public-posts");
    const item = posts.find(post => post.id === sent.id);
    if (!item) return { state: original ? "different" : "unseen" };
    if (matches(item, sent, ownerName)) return { state: "confirmed", item };
    return { state: original && matches(item, original, original.author_display_name) ? "unseen" : "different" };
  } catch {
    return { state: "unknown" };
  }
}
