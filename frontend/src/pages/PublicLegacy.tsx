import { useLayoutEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { randomUUID } from "../crypto";
import { checkPostWrite, postProblem, type PostWrite } from "../lib/publicDraft";
import { useWritingSurface } from "./useWritingSurface";
import "./publicEditor.css";
import { VaultNav } from "../components/SectionNav";
import { useOutletContext } from "react-router-dom";
import {
  CheckCircle2, ExternalLink, FlaskConical, Globe, Pencil, Plus,
  Rss, Send, Share2, Trash2,
} from "lucide-react";
import { usePageDraft } from "../lib/navigationGuard";
import { api, isUncertainNetworkError } from "../lib/api";
import { errorMessage, formatDate, useAsyncData } from "../lib/utils";
import type {
  PublicLegacyPost, PublicPublishJob, PublicPublishTarget,
  PublicReleaseSimulationResult, PublishTargetKind, PulseOverview,
} from "../types";
import { useAuth } from "../components/AuthContext";
import { useToast } from "../components/Toast";
import {
  Badge, Button, Disclosure, ErrorState, Field, Loading, Modal, Notice,
  PageHeader, StatusDot,
} from "../components/ui";

interface ConsoleOutletContext {
  refreshOverview: () => Promise<void>;
  overview: PulseOverview | null;
}

const targetSpecs: Array<{
  kind: PublishTargetKind;
  label: string;
  desc: string;
  endpointLabel: string;
  endpointPlaceholder: string;
  endpointRequired: boolean;
  tokenLabel: string;
  tokenPlaceholder: string;
  tokenRequired: boolean;
}> = [
  {
    kind: "GITHUB_GIST",
    label: "GitHub Gist",
    desc: "触发后会在 GitHub 创建公开 Gist。",
    endpointLabel: "自定义 API 地址（留空用 GitHub 官方）",
    endpointPlaceholder: "留空默认 https://api.github.com/gists",
    endpointRequired: false,
    tokenLabel: "GitHub Personal Access Token（需勾选 gist 权限）",
    tokenPlaceholder: "ghp_... 或 github_pat_...",
    tokenRequired: true,
  },
  {
    kind: "TELEGRAPH",
    label: "Telegraph",
    desc: "触发后会创建公开的 Telegraph 文章。",
    endpointLabel: "自定义 API 地址（留空用官方）",
    endpointPlaceholder: "留空默认 https://api.telegra.ph/createPage",
    endpointRequired: false,
    tokenLabel: "Telegraph access_token",
    tokenPlaceholder: "填入 Telegraph 账号 access_token",
    tokenRequired: true,
  },
  {
    kind: "CUSTOM_WEBHOOK",
    label: "自定义 Webhook",
    desc: "触发后会向该地址发送全文。",
    endpointLabel: "HTTPS Webhook 地址",
    endpointPlaceholder: "https://blog-hooks.example.com/publish",
    endpointRequired: true,
    tokenLabel: "HMAC 签名密钥（可选）",
    tokenPlaceholder: "在 X-Afterglow-Signature-256 中校验",
    tokenRequired: false,
  },
];

const targetKindLabels: Record<string, string> = {
  GITHUB_GIST: "GitHub Gist",
  TELEGRAPH: "Telegraph",
  CUSTOM_WEBHOOK: "自定义 Webhook",
};

const publishJobStatusLabels: Record<string, string> = {
  PENDING: "等待发布",
  IN_FLIGHT: "发布中",
  PUBLISHED: "已发布",
  FAILED_RETRYING: "重试中",
  DEAD_LETTER: "发布失败",
  CANCELLED: "已取消",
};

function isSafeHttpUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "https:" || parsed.protocol === "http:";
  } catch {
    return false;
  }
}

function stripMarkdownExcerpt(md: string): string {
  return md
    .replace(/\r\n/g, "\n")
    .split("\n")
    .map((line) =>
      line
        .replace(/^\s{0,3}#{1,6}\s+/, "")
        .replace(/^\s*>\s?/, "")
        .replace(/^\s*[-*+]\s+/, "")
        .replace(/[*_`~]/g, "")
        .trim(),
    )
    .filter(Boolean)
    .join("\n");
}

function renderSafeMarkdownPreview(md: string) {
  const lines = md.replace(/\r\n/g, "\n").split("\n");
  const blocks: Array<{ type: "h1" | "h2" | "h3" | "quote" | "hr" | "li" | "p"; text: string }> = [];
  for (const raw of lines) {
    const line = raw.trim();
    if (!line) continue;
    if (line === "---" || line === "***") blocks.push({ type: "hr", text: "" });
    else if (line.startsWith("### ")) blocks.push({ type: "h3", text: line.slice(4) });
    else if (line.startsWith("## ")) blocks.push({ type: "h2", text: line.slice(3) });
    else if (line.startsWith("# ")) blocks.push({ type: "h1", text: line.slice(2) });
    else if (line.startsWith("> ")) blocks.push({ type: "quote", text: line.slice(2) });
    else if (line.startsWith("- ") || line.startsWith("* ")) blocks.push({ type: "li", text: line.slice(2) });
    else blocks.push({ type: "p", text: line });
  }
  return blocks;
}

function EditorialPreviewPaper({
  title,
  author,
  markdown,
  tags,
  metaLine,
  className,
}: {
  title: string;
  author: string;
  markdown: string;
  tags?: string[];
  metaLine?: string;
  className?: string;
}) {
  return (
    <article
      className={`rounded-[12px] bg-[var(--paper-inset)] p-5 text-[var(--color-ink)] [overflow-wrap:anywhere] sm:p-7 ${className ?? ""}`}
    >
      <header className="pb-2">
        <div className="text-[11px] font-medium tracking-[0.14em] text-[#646875]">
          纪念页预览
        </div>
        <h3 className="font-serif-cn mt-2 text-[22px] font-medium leading-snug text-[#14161f]">
          {title.trim() || "（未命名公开遗言）"}
        </h3>
        <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-[#646875]">
          <span>署名：{author.trim() || "默认账号昵称"}</span>
          {metaLine && <span>· {metaLine}</span>}
        </div>
        {tags && tags.length > 0 && (
          <div className="mt-3 flex flex-wrap gap-1.5">
            {tags.map((tag) => (
              <span
                key={tag}
                className="rounded-[5px] border border-[rgba(20,22,31,0.12)] bg-[#f9f6f0] px-2 py-0.5 text-[11px] text-[#4a4e5c]"
              >
                {tag}
              </span>
            ))}
          </div>
        )}
      </header>
      <div className="font-serif-cn mt-5 space-y-3 text-[17px] leading-8 text-[#242220]">
        {markdown.trim() ? (
          renderSafeMarkdownPreview(markdown).map((b, idx) => {
            if (b.type === "hr") return <hr key={idx} className="my-4 border-[var(--color-warm-border,#eed7be)]" />;
            if (b.type === "h1") return <h1 key={idx} className="text-xl font-semibold text-[var(--color-ink,#14161f)]">{b.text}</h1>;
            if (b.type === "h2") return <h2 key={idx} className="text-lg font-semibold text-[var(--color-ink,#14161f)]">{b.text}</h2>;
            if (b.type === "h3") return <h3 key={idx} className="text-base font-semibold text-[var(--color-ink,#14161f)]">{b.text}</h3>;
            if (b.type === "quote") {
              return (
                <blockquote
                  key={idx}
                  className="border-l-2 border-[var(--color-warm,#C86D2D)] bg-[var(--color-warm-soft,#fbf2e8)]/55 px-4 py-2 text-[14px] leading-7 text-[#4A3B31]"
                >
                  {b.text}
                </blockquote>
              );
            }
            if (b.type === "li") return <div key={idx} className="pl-3">· {b.text}</div>;
            return <p key={idx}>{b.text}</p>;
          })
        ) : (
          <p className="font-sans text-xs text-[var(--color-ink-muted,#646875)]">
            写下正文后可预览。
          </p>
        )}
      </div>
    </article>
  );
}

export default function PublicLegacy() {
  const { profile } = useAuth();
  const { toast } = useToast();
  const outlet = useOutletContext<ConsoleOutletContext | null>();
  const postsQuery = useAsyncData(() => api<PublicLegacyPost[]>("/api/v1/public-posts"), []);
  const targetsQuery = useAsyncData(() => api<PublicPublishTarget[]>("/api/v1/publish-targets"), []);
  const jobsQuery = useAsyncData(() => api<PublicPublishJob[]>("/api/v1/publish-jobs?limit=30"), []);

  const [postModalOpen, setPostModalOpen] = useState(false);
  const [editingPost, setEditingPost] = useState<PublicLegacyPost | null>(null);
  const [title, setTitle] = useState("");
  const [slug, setSlug] = useState("");
  const [authorName, setAuthorName] = useState("");
  const [tagsText, setTagsText] = useState("公开信, 纪念");
  const [markdown, setMarkdown] = useState("");
  const [status, setStatus] = useState<"SCHEDULED" | "DRAFT">("DRAFT");
  const [previewMode, setPreviewMode] = useState<"edit" | "preview">("edit");
  const titleRef = useRef<HTMLInputElement>(null);
  const draftID = useRef("");
  const [pendingPost, setPendingPost] = useState<{ sent: PostWrite; snapshot: string } | null>(null);
  const writing = useWritingSurface(postModalOpen, editingPost?.id, previewMode === "preview");
  useLayoutEffect(() => {
    if (postModalOpen && previewMode === "edit" && writing.reviewing) writing.resume();
  });

  function showView(next: "edit" | "preview") {
    if (next === previewMode) return;
    if (next === "preview") writing.pause();
    setPreviewMode(next);
  }
  const [postBusy, setPostBusy] = useState(false);
  const [postError, setPostError] = useState("");

  const [targetModalOpen, setTargetModalOpen] = useState(false);
  const [targetKind, setTargetKind] = useState<PublishTargetKind>("GITHUB_GIST");
  const [targetLabel, setTargetLabel] = useState("GitHub Gist");
  const [targetEndpoint, setTargetEndpoint] = useState("");
  const [targetToken, setTargetToken] = useState("");
  const [targetBusy, setTargetBusy] = useState("");
  const [targetError, setTargetError] = useState("");

  const [simBusy, setSimBusy] = useState("");
  const [confirmLiveSimOpen, setConfirmLiveSimOpen] = useState(false);
  const [simResult, setSimResult] = useState<PublicReleaseSimulationResult | null>(null);
  const [deletePostTarget, setDeletePostTarget] = useState<PublicLegacyPost | null>(null);
  const [pendingToggle, setPendingToggle] = useState<PublicPublishTarget | null>(null);
  const [pendingTest, setPendingTest] = useState<PublicPublishTarget | null>(null);
  const [deletePublishTarget, setDeletePublishTarget] = useState<PublicPublishTarget | null>(null);

  const debugMode = outlet?.overview?.debug_mode === true;
  const posts = postsQuery.data ?? [];
  const targets = targetsQuery.data ?? [];
  const jobs = jobsQuery.data ?? [];
  const publishedCount = posts.filter((p) => p.status === "PUBLISHED").length;
  const scheduledCount = posts.filter((post) => post.status === "SCHEDULED").length;
  const hasSyncFailure = Boolean(targetsQuery.error || jobsQuery.error) ||
    targets.some((target) => target.enabled && target.last_status === "ERROR") ||
    jobs.some((job) => job.status === "FAILED_RETRYING" || job.status === "DEAD_LETTER");
  const targetSpec = targetSpecs.find((t) => t.kind === targetKind) ?? targetSpecs[0];

  function refreshAll() {
    postsQuery.reload();
    targetsQuery.reload();
    jobsQuery.reload();
    void outlet?.refreshOverview();
  }

  const postInitialRef = useRef("");
  const [confirmDiscardPost, setConfirmDiscardPost] = useState(false);

  function snapshotPost(s: { title: string; slug: string; authorName: string; tagsText: string; markdown: string; status: "SCHEDULED" | "DRAFT" }) {
    return JSON.stringify(s);
  }

  const postSnapshot = snapshotPost({ title, slug, authorName, tagsText, markdown, status });
  const postDirty = postModalOpen && (!!pendingPost || postSnapshot !== postInitialRef.current);
  const targetDirty = targetModalOpen && Boolean(targetEndpoint || targetToken || targetLabel !== "GitHub Gist" || targetKind !== "GITHUB_GIST");
  usePageDraft(postBusy || targetBusy === "create" ? "saving" : postDirty ? "post" : targetDirty && "target");

  function openNewPost() {
    draftID.current = randomUUID();
    setPendingPost(null);
    setEditingPost(null);
    setTitle("");
    setSlug("");
    setAuthorName("");
    setTagsText("公开信");
    setMarkdown("");
    setStatus("DRAFT");
    setPostError("");
    setConfirmDiscardPost(false);
    setPreviewMode("edit");
    postInitialRef.current = snapshotPost({
      title: "",
      slug: "",
      authorName: "",
      tagsText: "公开信",
      markdown: "",
      status: "DRAFT",
    });
    setPostModalOpen(true);
  }

  function openEditPost(p: PublicLegacyPost) {
    setPendingPost(null);
    const nextTags = (p.tags ?? []).join(", ");
    const nextStatus = p.status === "DRAFT" ? "DRAFT" : "SCHEDULED";
    setEditingPost(p);
    setTitle(p.title);
    setSlug(p.slug);
    setAuthorName(p.author_display_name);
    setTagsText(nextTags);
    setMarkdown(p.content_markdown);
    setStatus(nextStatus);
    setPostError("");
    setConfirmDiscardPost(false);
    setPreviewMode("edit");
    postInitialRef.current = snapshotPost({
      title: p.title,
      slug: p.slug,
      authorName: p.author_display_name,
      tagsText: nextTags,
      markdown: p.content_markdown,
      status: nextStatus,
    });
    setPostModalOpen(true);
  }

  function closeTargetModal() {
    if (targetBusy === "create") return;
    setTargetModalOpen(false);
    setTargetEndpoint("");
    setTargetToken("");
    setTargetError("");
  }

  function requestClosePostModal() {
    if (postBusy) return;
    if (confirmDiscardPost) {
      setConfirmDiscardPost(false);
      return;
    }
    if (postDirty) {
      setConfirmDiscardPost(true);
      return;
    }
    setPostModalOpen(false);
  }

  function finishPost() {
    setPostModalOpen(false);
    setSimResult(null);
    toast(status === "DRAFT" ? "已保存草稿" : "已保存，触发后公开");
    refreshAll();
  }

  async function reconcilePost(pending: NonNullable<typeof pendingPost>) {
    const receipt = await checkPostWrite(pending.sent, editingPost, profile?.display_name || "");
    if (receipt.state === "unknown") {
      setPendingPost(pending);
      setPostError("未收到保存结果。联网后请点「核对保存」。");
      return;
    }
    if (receipt.state === "different") {
      // Keep a later edit by someone else from being overwritten by a retry.
      setPendingPost(pending);
      setPostError("原稿已有变动。请保留本页内容，再核对原稿。");
      return;
    }
    setPendingPost(null);
    if (receipt.state === "unseen") {
      setPostError("暂未查到这次保存。内容仍在本页，可再保存一次。");
    } else if (receipt.state === "confirmed") {
      if (postSnapshot === pending.snapshot) {
        finishPost();
      } else {
        postInitialRef.current = pending.snapshot;
        setEditingPost(receipt.item);
        if (!slug.trim() && !pending.sent.slug) setSlug(receipt.item.slug);
        setPostError("已核对上次保存。本页的新修改尚未保存。");
        refreshAll();
      }
    }
  }

  async function savePost(event: FormEvent) {
    event.preventDefault();
    if (postBusy || confirmDiscardPost) return;
    const sent: PostWrite = {
      id: editingPost?.id ?? draftID.current,
      slug: slug.trim().toLowerCase(), title: title.trim(), author_display_name: authorName.trim(),
      content_markdown: markdown, tags: parsedTags, publish_on_release: status === "SCHEDULED", status,
    };
    const problem = !pendingPost && postProblem(sent);
    if (problem) {
      setPostError(problem.message);
      if (problem.field === "body") setPreviewMode("edit");
      const form = event.currentTarget as HTMLFormElement;
      requestAnimationFrame(() => {
        const field = problem.field === "title" ? titleRef.current : problem.field === "body" ? writing.body.current
          : form.querySelector<HTMLInputElement>(`[data-post-field="${problem.field}"]`);
        const details = field?.closest("details");
        if (details) details.open = true;
        field?.focus({ preventScroll: true });
        field?.scrollIntoView({ block: "center" });
      });
      return;
    }
    setPostBusy(true);
    setPostError("");
    try {
      if (pendingPost) {
        await reconcilePost(pendingPost);
        return;
      }
      const url = editingPost ? `/api/v1/public-posts/${encodeURIComponent(editingPost.id)}` : "/api/v1/public-posts";
      await api<PublicLegacyPost>(url, { method: editingPost ? "PUT" : "POST", body: JSON.stringify(sent) });
      finishPost();
    } catch (reason) {
      if (isUncertainNetworkError(reason)) {
        const pending = { sent, snapshot: postSnapshot };
        setPendingPost(pending);
        await reconcilePost(pending);
      } else {
        setPostError(errorMessage(reason));
      }
    } finally {
      setPostBusy(false);
    }
  }

  async function confirmDeletePost() {
    if (!deletePostTarget) return;
    const p = deletePostTarget;
    setPostBusy(true);
    try {
      await api(`/api/v1/public-posts/${encodeURIComponent(p.id)}`, { method: "DELETE" });
      setDeletePostTarget(null);
      setSimResult(null);
      toast(p.status === "PUBLISHED" ? "已下线" : "已删除");
      refreshAll();
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setPostBusy(false);
    }
  }

  async function saveTarget(event: FormEvent) {
    event.preventDefault();
    if (targetBusy) return;
    setTargetError("");
    if (!targetLabel.trim()) return setTargetError("请填写目标名称");
    if (targetSpec.endpointRequired && !targetEndpoint.trim()) return setTargetError(`请填写${targetSpec.endpointLabel}`);
    if (targetSpec.tokenRequired && !targetToken.trim()) return setTargetError(`请填写${targetSpec.tokenLabel}`);
    setTargetBusy("create");
    try {
      await api<PublicPublishTarget>("/api/v1/publish-targets", {
        method: "POST",
        body: JSON.stringify({
          label: targetLabel.trim(),
          kind: targetKind,
          endpoint_url: targetEndpoint.trim(),
          access_token: targetToken.trim(),
          enabled: true,
        }),
      });
      setTargetModalOpen(false);
      setTargetEndpoint("");
      setTargetToken("");
      setSimResult(null);
      toast("已启用外部同步");
      refreshAll();
    } catch (reason) {
      setTargetError(errorMessage(reason));
    } finally {
      setTargetBusy("");
    }
  }

  async function confirmToggle(target: PublicPublishTarget) {
    if (targetBusy) return;
    setTargetBusy("toggle:" + target.id);
    try {
      const saved = await api<PublicPublishTarget>(`/api/v1/publish-targets/${encodeURIComponent(target.id)}`, {
        method: "PATCH",
        body: JSON.stringify({ enabled: !target.enabled }),
      });
      targetsQuery.setData((rows) => rows?.map(t => t.id === saved.id ? saved : t) ?? rows);
      setSimResult(null);
      toast(saved.enabled ? "已启用外部同步" : "已停用外部同步");
    } catch (reason) {
      toast(isUncertainNetworkError(reason) ? "结果待核对，请刷新后再试。" : errorMessage(reason), "error");
    } finally {
      setPendingToggle(null);
      setTargetBusy("");
      refreshAll();
    }
  }

  async function testTarget(t: PublicPublishTarget) {
    if (targetBusy) return;
    setPendingTest(null);
    setTargetBusy(`test:${t.id}`);
    try {
      const res = await api<{ ok: boolean; external_url?: string; message?: string }>(
        `/api/v1/publish-targets/${encodeURIComponent(t.id)}/test`,
        { method: "POST" },
      );
      if (res?.ok === true) {
        toast(res.external_url ? `测试内容已发布到 ${res.external_url}` : "平台已受理测试");
      } else {
        toast("测试结果待核对，请在平台查看。", "error");
      }
      refreshAll();
    } catch (reason) {
      toast(isUncertainNetworkError(reason) ? "结果未知，请先在平台核对，避免重复发布。" : errorMessage(reason), "error");
      refreshAll();
    } finally {
      setTargetBusy("");
    }
  }

  async function confirmDeleteTarget() {
    if (!deletePublishTarget) return;
    const t = deletePublishTarget;
    setTargetBusy(`del:${t.id}`);
    try {
      await api(`/api/v1/publish-targets/${encodeURIComponent(t.id)}`, { method: "DELETE" });
      setDeletePublishTarget(null);
      setSimResult(null);
      toast(`已删除「${t.label}」`);
      refreshAll();
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setTargetBusy("");
    }
  }

  async function runSimulate(dryRun: boolean) {
    setSimBusy(dryRun ? "dry" : "live");
    try {
      const res = await api<PublicReleaseSimulationResult>("/api/v1/debug/simulate-public-release", {
        method: "POST",
        body: JSON.stringify({ dry_run: dryRun }),
      });
      setSimResult(res);
      toast(dryRun ? `将公开 ${res.published_post_count} 篇` : `站内已公开 ${res.published_post_count} 篇`);
      refreshAll();
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setSimBusy("");
    }
  }

  const parsedTags = tagsText
    .split(/[,，]/)
    .map((s) => s.trim())
    .filter(Boolean);

  return (
    <div className="page-enter space-y-6">
      <VaultNav />

      <PageHeader
        title="公开遗言"
        description="以明文保存，请勿写入密码或隐私。"
      />

      {/* Memorial cover and the actions available before publication. */}
      <section className="card memorial-cover overflow-hidden p-5 sm:p-6">
        <div className="flex flex-col gap-5 sm:flex-row sm:items-center sm:justify-between">
          <div className="flex min-w-0 items-center gap-4 sm:gap-5">
            {/* Compact tactile clothbound mini-cover */}
            <div className="relative flex h-[92px] w-[72px] shrink-0 flex-col items-center justify-center overflow-hidden rounded-[6px] border border-[rgba(20,22,31,0.22)] bg-[#23211e] text-[#f5efe5] shadow-[0_14px_26px_-18px_rgba(20,22,31,0.6)]">
              <div
                aria-hidden="true"
                className="pointer-events-none absolute inset-y-0 left-0 w-2 border-r border-white/10 bg-gradient-to-r from-black/35 to-transparent"
              />
              <div className="flex h-[74px] w-[52px] flex-col items-center justify-center rounded-[2px] border border-[#d6b68a]/25">
                <div
                  aria-hidden="true"
                  className="h-7 w-5 rounded-t-full border border-b-0 border-[#e7c99f]/35"
                  style={{
                    background:
                      "linear-gradient(180deg, rgba(164,174,196,0.2) 0%, rgba(226,162,86,0.48) 68%, rgba(255,244,224,0.9) 100%)",
                  }}
                />
                <div className="mt-2 h-px w-5 bg-[#d6b68a]/35" />
              </div>
            </div>

            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <StatusDot tone={publishedCount ? "green" : scheduledCount ? "amber" : "neutral"}>
                  {postsQuery.error ? "状态未知" : postsQuery.loading && !postsQuery.data ? "加载中" : publishedCount ? `已公开 ${publishedCount} 篇` : "未公开"}
                </StatusDot>
                {scheduledCount > 0 && <span className="text-xs text-[#646875]">{scheduledCount} 篇待触发</span>}
              </div>
              <h2 className="font-serif-cn mt-1.5 break-words text-[20px] font-medium leading-snug text-[#14161f]">
                {profile?.display_name ? <><bdi>{profile.display_name}</bdi>的<span className="whitespace-nowrap">纪念页</span></> : "公开纪念页"}
              </h2>
            </div>
          </div>

          <div className="memorial-cover-actions">
            {!postsQuery.error && postsQuery.data && (
              <Button variant="primary" onClick={openNewPost}>
                <Plus size={15} />{posts.length ? "写一篇" : "写第一篇"}
              </Button>
            )}
            {publishedCount > 0 ? (
              <>
                <a
                  href="/memorial"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex min-h-10 items-center justify-center gap-1.5 rounded-[8px] border border-[rgba(20,22,31,0.16)] bg-[#fffefb] px-3.5 py-2 text-xs font-medium text-[#14161f] transition hover:border-[#14161f]"
                >
                  <Globe size={13.5} />查看纪念页 <ExternalLink size={11.5} />
                </a>
                <a
                  href="/memorial/feed.xml"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex min-h-10 items-center justify-center gap-1.5 rounded-[8px] border border-[rgba(20,22,31,0.12)] bg-[#f9f6f0] px-3 py-2 text-xs text-[#4a4e5c] transition hover:border-[rgba(20,22,31,0.3)] hover:text-[#14161f]"
                >
                  <Rss size={13} />RSS
                </a>
              </>
            ) : (
              <a
                href="/api/v1/public-posts/memorial-preview"
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-h-10 items-center justify-center gap-1.5 rounded-[8px] border border-[rgba(20,22,31,0.18)] bg-[#fffefb] px-3.5 py-2 text-xs font-medium text-[#14161f] transition hover:border-[#14161f] hover:bg-[#f9f6f0]"
              >
                <Globe size={13.5} />预览纪念页 <ExternalLink size={11.5} />
              </a>
            )}
          </div>
        </div>
      </section>

      {/* Manuscripts List */}
      <section className="space-y-4">
        {postsQuery.loading && !postsQuery.data ? (
          <Loading />
        ) : postsQuery.error ? (
          <ErrorState message={postsQuery.error} retry={postsQuery.reload} />
        ) : posts.length === 0 ? null : (
          <div className="space-y-4">
            {posts.map((p) => {
              const actionWord =
                p.status === "PUBLISHED" ? "下线公开页" : p.status === "SCHEDULED" ? "删除" : "删除草稿";
              return (
                <article
                  key={p.id}
                  className="card public-article p-5 sm:p-6"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-3">
                      <StatusDot tone={p.status === "PUBLISHED" ? "green" : p.status === "SCHEDULED" ? "amber" : "neutral"}>
                        {p.status === "PUBLISHED" ? "已公开（不可再编辑）" : p.status === "SCHEDULED" ? "待触发公开" : "草稿"}
                      </StatusDot>
                    </div>
                    <span className="tabular-nums text-[12px] text-[#646875]">
                      {formatDate(p.updated_utc, false)}
                    </span>
                  </div>

                  <h3 className="font-serif-cn mt-3 break-words text-[20px] font-medium leading-snug text-[#14161f]">
                    {p.title}
                  </h3>
                  {p.status === "PUBLISHED" && (
                    <div className="mt-1 break-all text-xs text-[#646875]">
                      <code className="mono">/p/{p.slug}</code>
                      {p.author_display_name ? ` · 署名 ${p.author_display_name}` : ""}
                    </div>
                  )}

                  <p className="font-serif-cn mt-3 line-clamp-3 whitespace-pre-wrap text-[16px] leading-7 text-[#4a4e5c] [overflow-wrap:anywhere]">
                    {stripMarkdownExcerpt(p.content_markdown)}
                  </p>

                  {p.external_urls && p.external_urls.filter(isSafeHttpUrl).length > 0 && (
                    <div className="mt-3 flex flex-wrap gap-3">
                      {p.external_urls.filter(isSafeHttpUrl).map((u) => {
                        let hostLabel = "外部归档链接";
                        try {
                          hostLabel = new URL(u).hostname;
                        } catch {
                          // keep fallback
                        }
                        return (
                          <a
                            key={u}
                            href={u}
                            target="_blank"
                            rel="noopener noreferrer"
                            className="inline-flex items-center gap-1 text-xs font-medium text-[#1e5f42] underline-offset-4 hover:underline"
                          >
                            <ExternalLink size={11} />{hostLabel}
                          </a>
                        );
                      })}
                    </div>
                  )}

                  <div className="public-article-actions mt-4 flex flex-wrap items-center gap-x-3 gap-y-2 text-[13px]">
                    {p.status === "PUBLISHED" ? (
                      <a
                        href={`/p/${encodeURIComponent(p.slug)}`}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex min-h-9 items-center gap-1.5 rounded-[7px] border border-[rgba(20,22,31,0.16)] bg-[#fffefb] px-3 py-1.5 font-medium text-[#14161f] transition hover:border-[#14161f]"
                      >
                        <ExternalLink size={13} />打开公开页
                      </a>
                    ) : (
                      <>
                        <button
                          type="button"
                          onClick={() => openEditPost(p)}
                          className="inline-flex items-center gap-2 rounded-[var(--radius-control)] bg-[var(--paper-inset)] px-4 font-medium text-[var(--color-ink)] transition-colors hover:bg-[#ebe5dc]"
                        >
                          <Pencil size={14} aria-hidden="true" />{p.status === "DRAFT" ? "继续写" : "编辑"}
                        </button>
                        <a
                          href={`/api/v1/public-posts/${encodeURIComponent(p.slug)}/preview`}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="inline-flex items-center gap-1.5 px-2 text-[var(--color-ink-secondary)] hover:text-[var(--color-warm-text)]"
                        >
                          预览公开页 <ExternalLink size={13} aria-hidden="true" />
                        </a>
                      </>
                    )}
                    <button
                      type="button"
                      className="ml-auto inline-flex min-w-11 items-center justify-center gap-1 rounded-[var(--radius-control)] px-2 text-[var(--color-ink-muted)] transition-colors hover:bg-[#fdf1f0] hover:text-[#9f2a26]"
                      title={actionWord}
                      aria-label={`${actionWord}「${p.title}」`}
                      onClick={() => setDeletePostTarget(p)}
                    >
                      <Trash2 size={15} aria-hidden="true" />{p.status === "PUBLISHED" && actionWord}
                    </button>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>

      <Disclosure
        summary="外部同步"
        meta={hasSyncFailure
          ? <StatusDot tone="red">请核对</StatusDot>
          : <span>{targets.length ? `${targets.length} 个平台` : "可选"}</span>}
        className="ag-guide"
      >
        <div className="space-y-3 pb-3">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-xs leading-5 text-[#646875]">站内下线不会删除外部副本。</p>
            <Button size="sm" variant="secondary" disabled={Boolean(targetBusy)} onClick={() => {
              setTargetError("");
              setTargetKind("GITHUB_GIST");
              setTargetLabel("GitHub Gist");
              setTargetModalOpen(true);
            }}>
              <Share2 size={14} />添加平台
            </Button>
          </div>

          {targetsQuery.loading && !targetsQuery.data ? (
            <Loading />
          ) : targetsQuery.error ? (
            <ErrorState message={targetsQuery.error} retry={targetsQuery.reload} />
          ) : targets.length === 0 ? null : (
            <div className="grid gap-2">
              {targets.map((t) => (
                <div key={t.id} className="linen-panel flex flex-col justify-between gap-3 px-4 py-4 sm:flex-row sm:items-center">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <span className="break-all text-sm font-medium text-[#14161f]">{t.label}</span>
                      <span className="text-xs text-[#646875]">{targetKindLabels[t.kind] ?? t.kind}</span>
                      {!t.enabled && <StatusDot tone="neutral">已停用</StatusDot>}
                      {t.enabled && t.last_status === "OK" && <StatusDot tone="green">上次测试已受理</StatusDot>}
                      {t.enabled && t.last_status === "ERROR" && <StatusDot tone="red">上次失败</StatusDot>}
                    </div>
                    <div className="mt-1 break-all text-xs text-[#646875]">
                      <code className="mono">{t.target_masked || "已配置"}</code>
                      {t.last_error ? ` · 错误：${t.last_error}` : ""}
                    </div>
                  </div>
                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    <Button size="sm" variant="secondary" onClick={() => setPendingTest(t)} disabled={!t.enabled || Boolean(targetBusy)} loading={targetBusy === `test:${t.id}`}>
                      <Send size={13} />测试发布
                    </Button>
                    <Button size="sm" variant="secondary" disabled={Boolean(targetBusy)} onClick={() => setPendingToggle(t)}>
                      {t.enabled ? "停用" : "启用"}
                    </Button>
                    <button
                      type="button"
                      className="inline-flex min-h-10 items-center rounded-[6px] px-2.5 text-xs text-[#646875] transition hover:bg-[#fdf1f0] hover:text-[#9f2a26] sm:min-h-9"
                      onClick={() => setDeletePublishTarget(t)}
                      disabled={Boolean(targetBusy)}
                    >
                      删除
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}

          {jobsQuery.error && <ErrorState message="同步记录加载失败" retry={jobsQuery.reload} />}
          {jobs.length > 0 && (
            <div className="pt-2">
              <div className="mb-2 text-xs font-medium text-[#4a4e5c]">最近同步记录</div>
              <div className="grid gap-1">
                {jobs.slice(0, 12).map((j) => (
                  <div key={j.id} className="flex flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2.5 text-xs even:bg-[var(--paper)]">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <span className="font-medium text-[#14161f]">{j.post_title || j.post_slug}</span>
                      <span className="text-[#646875]">→ {j.target_label || j.target_kind}</span>
                      <StatusDot tone={j.status === "PUBLISHED" ? "green" : j.status === "DEAD_LETTER" ? "red" : j.status === "CANCELLED" ? "neutral" : "amber"}>
                        {publishJobStatusLabels[j.status] ?? j.status}
                      </StatusDot>
                    </div>
                    {j.external_url && isSafeHttpUrl(j.external_url) ? (
                      <a href={j.external_url} target="_blank" rel="noopener noreferrer" className="inline-flex min-h-10 items-center gap-1 font-medium text-[#14161f] hover:underline">
                        打开外部链接 <ExternalLink size={12} />
                      </a>
                    ) : j.last_error ? (
                      <span className="text-[#9f2a26]">{j.last_error}</span>
                    ) : null}
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      </Disclosure>

      {debugMode && (
        <details className="rounded-[10px] border border-[#eed7be] bg-[#fbf2e8]/65 px-5 py-3.5 text-xs">
          <summary className="flex cursor-pointer list-none items-center justify-between gap-2 font-medium text-[#14161f] [&::-webkit-details-marker]:hidden">
            <span className="inline-flex items-center gap-1.5">
              <FlaskConical size={13} className="text-[#8c4516]" />调试发布预演
            </span>
            <Badge tone="amber">DEBUG</Badge>
          </summary>
          <p className="mt-2 leading-5 text-[#4a4e5c]">
            预演只检查。站内发布会立即公开。
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button size="sm" variant="secondary" onClick={() => void runSimulate(true)} loading={simBusy === "dry"} disabled={Boolean(simBusy)}>
              <FlaskConical size={13} />预演检查
            </Button>
            <Button size="sm" variant="secondary" onClick={() => setConfirmLiveSimOpen(true)} loading={simBusy === "live"} disabled={Boolean(simBusy)}>
              <Send size={13} />站内发布
            </Button>
          </div>
          {simResult && (
            <div className="mt-3 text-xs">
              <div className="flex items-center gap-1.5 font-medium text-[#1e5f42]">
                <CheckCircle2 size={13} />
                <span>
                  {simResult.dry_run
                    ? `预演通过：将公开 ${simResult.published_post_count} 篇`
                    : `站内已公开 ${simResult.published_post_count} 篇`}
                </span>
              </div>
              {!simResult.dry_run && simResult.posts.length > 0 && (
                <div className="mt-1.5 flex flex-wrap gap-2">
                  {simResult.posts.map((p) => (
                    <a key={p.id} href={`/p/${encodeURIComponent(p.slug)}`} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-medium text-[#14161f] underline underline-offset-2">
                      /p/{p.slug} <ExternalLink size={10} />
                    </a>
                  ))}
                </div>
              )}
            </div>
          )}
        </details>
      )}

      <Modal
        open={deletePostTarget !== null}
        onClose={() => { if (!postBusy) setDeletePostTarget(null); }}
        title={
          deletePostTarget?.status === "PUBLISHED"
            ? "确认下线公开纪念页？"
            : deletePostTarget?.status === "SCHEDULED"
              ? "确认删除待发布文章？"
              : "确认删除这篇草稿？"
        }
      >
        {deletePostTarget && (
          <div className="space-y-4">
            <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
              {deletePostTarget.status === "PUBLISHED"
                ? `「${deletePostTarget.title}」将从本站移除，无法恢复。外部副本须另行删除。`
                : deletePostTarget.status === "SCHEDULED"
                  ? `删除「${deletePostTarget.title}」后无法恢复，触发时不再公开。`
                  : `删除草稿「${deletePostTarget.title}」后将无法恢复。`}
            </p>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={postBusy} onClick={() => setDeletePostTarget(null)}>取消</Button>
              <Button variant="danger" loading={postBusy} onClick={() => void confirmDeletePost()}>
                <Trash2 size={14} />
                {deletePostTarget.status === "PUBLISHED" ? "确认下线" : "确认删除"}
              </Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={pendingToggle !== null} onClose={() => { if (!targetBusy) setPendingToggle(null); }}
        title={pendingToggle?.enabled ? "停用外部同步？" : "启用外部同步？"}>
        {pendingToggle && (
          <div className="space-y-4">
            <p className="text-sm leading-6 text-[#4a4e5c]">
              {pendingToggle.enabled
                ? `取消「${pendingToggle.label}」的排队与重试。已在途或已发布的内容可能无法撤回。`
                : `后续公开文章将同步到「${pendingToggle.label}」。不会补发已取消的文章。`}
            </p>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={Boolean(targetBusy)} onClick={() => setPendingToggle(null)}>取消</Button>
              <Button loading={Boolean(targetBusy)} onClick={() => void confirmToggle(pendingToggle)}>
                {pendingToggle.enabled ? "确认停用" : "确认启用"}
              </Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={pendingTest !== null} onClose={() => setPendingTest(null)} title="测试发布？">
        {pendingTest && (
          <div className="space-y-4">
            <Notice tone="amber">{debugMode ? "调试模式会拦截外部发布。" : "测试会提交示例文章和平台名称。对方可能公开并保留副本。"}</Notice>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" onClick={() => setPendingTest(null)}>取消</Button>
              <Button variant="primary" onClick={() => void testTarget(pendingTest)}>确认测试</Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={deletePublishTarget !== null} onClose={() => { if (!targetBusy) setDeletePublishTarget(null); }} title="确认删除平台？">
        {deletePublishTarget && (
          <div className="space-y-4">
            <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
              不再同步到「{deletePublishTarget.label}」。已发布的外部副本不会删除。
            </p>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={Boolean(targetBusy)} onClick={() => setDeletePublishTarget(null)}>取消</Button>
              <Button variant="danger" loading={targetBusy === `del:${deletePublishTarget.id}`} onClick={() => void confirmDeleteTarget()}>
                <Trash2 size={14} />确认删除
              </Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={confirmLiveSimOpen} onClose={() => { if (!simBusy) setConfirmLiveSimOpen(false); }} title="确认立即公开？">
        <div className="space-y-4">
          <Notice tone="red">
            所有待触发的文章将立即公开，任何能访问本站的人都能阅读，且无法再编辑。
          </Notice>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" disabled={Boolean(simBusy)} onClick={() => setConfirmLiveSimOpen(false)}>取消</Button>
            <Button
              variant="danger"
              loading={simBusy === "live"}
              onClick={() => {
                setConfirmLiveSimOpen(false);
                void runSimulate(false);
              }}
            >
              <Send size={14} />确认公开
            </Button>
          </div>
        </div>
      </Modal>

      <Modal
        open={postModalOpen}
        onClose={requestClosePostModal}
        title={editingPost ? "编辑公开遗言" : "写公开遗言"}
        description="明文保存，请避开密码与隐私。"
        wide
        footer={
          <div className="space-y-2.5">
            {postError && <ErrorState message={postError} />}
            {confirmDiscardPost ? (
              <div className="flex flex-wrap items-center justify-between gap-3">
                <span className="text-xs font-medium text-[#9f2a26]">{pendingPost ? "保存结果尚未确认，确定关闭？" : "有未保存的修改，确定放弃？"}</span>
                <div className="flex items-center gap-2">
                  <Button type="button" size="sm" autoFocus variant="secondary" onClick={() => setConfirmDiscardPost(false)}>继续编辑</Button>
                  <Button type="button" size="sm" variant="danger" onClick={() => { setConfirmDiscardPost(false); setPendingPost(null); setPostModalOpen(false); }}>放弃并关闭</Button>
                </div>
              </div>
            ) : (
              <div className="flex justify-end gap-2">
                <Button type="button" variant="secondary" disabled={postBusy} onClick={requestClosePostModal}>取消</Button>
                <Button type="submit" form="public-post-editor-form" loading={postBusy}>
                  {pendingPost ? (postBusy ? "核对中" : "核对保存") : status === "DRAFT" ? "保存草稿" : "保存，触发后公开"}
                </Button>
              </div>
            )}
          </div>
        }
      >
        <form id="public-post-editor-form" onSubmit={savePost} noValidate aria-busy={postBusy}
          onKeyDown={event => {
            if (event.key !== "Enter" || event.defaultPrevented || event.nativeEvent.isComposing || event.keyCode === 229) return;
            if (!(event.target instanceof HTMLInputElement)) return;
            event.preventDefault();
            if (event.target !== titleRef.current) return;
            showView("edit");
            if (!writing.reviewing) requestAnimationFrame(() => writing.body.current?.focus());
          }}>
          <fieldset className="min-w-0 space-y-5" disabled={postBusy || confirmDiscardPost}>
            <Field label="标题" required>
              <input
                ref={titleRef}
                className="input public-title font-serif-cn"
                value={title}
                onChange={(e) => { setTitle(e.target.value); setPostError(""); }}
                placeholder="致路过这里的朋友"
                required
              />
            </Field>

            <div className="space-y-2">
              <div className="public-writing-tools flex flex-wrap items-center justify-between gap-2">
                <label htmlFor="public-legacy-markdown" className="text-[13px] font-medium text-[var(--color-ink,#14161f)]">
                  正文<span className="ml-0.5 text-[#9f2a26]">*</span>
                  <span className="ml-2 text-xs font-normal text-[#646875]">Markdown</span>
                </label>
                <div
                  role="group"
                  aria-label="正文视图"
                  className="public-write-view"
                >
                  {([
                    { key: "edit", label: "写正文" },
                    { key: "preview", label: "预览效果" },
                  ] as const).map((tab) => (
                    <button
                      key={tab.key}
                      type="button"
                      aria-pressed={previewMode === tab.key}
                      onClick={() => showView(tab.key)}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              </div>

              {previewMode === "edit" ? (
                <textarea
                  ref={writing.body}
                  id="public-legacy-markdown"
                  className="input font-serif-cn public-letter-body"
                  value={markdown}
                  onChange={(e) => { setMarkdown(e.target.value); setPostError(""); }}
                  placeholder="写下想公开的话…"
                  required
                />
              ) : (
                <EditorialPreviewPaper
                  title={title}
                  author={authorName.trim() || profile?.display_name || ""}
                  markdown={markdown}
                  tags={parsedTags}
                  className="min-h-[260px] break-words"
                />
              )}
            </div>

            <Field label="公开时机">
              <select className="input" value={status} onChange={(e) => setStatus(e.target.value as "SCHEDULED" | "DRAFT")}>
                <option value="DRAFT">仅保存草稿</option>
                <option value="SCHEDULED">触发后自动公开</option>
              </select>
            </Field>
            <Disclosure
              summary="署名、标签与短链接"
              className="ag-guide"
            >
              <div className="mt-3.5 grid gap-3.5 sm:grid-cols-2">
                <Field label="署名（可选）">
                  <input data-post-field="author" className="input" value={authorName} onChange={(e) => { setAuthorName(e.target.value); setPostError(""); }} placeholder="留空使用账号昵称" />
                </Field>
                <Field label="标签（逗号分隔）">
                  <input data-post-field="tags" className="input" value={tagsText} onChange={(e) => { setTagsText(e.target.value); setPostError(""); }} placeholder="公开信, 纪念" />
                </Field>
                <Field label="公开短链接（可选）" hint="留空自动生成">
                  <input data-post-field="slug" className="input mono" value={slug} onChange={(e) => { setSlug(e.target.value); setPostError(""); }} placeholder="例如：farewell-2026" />
                </Field>
              </div>
            </Disclosure>
          </fieldset>
        </form>
      </Modal>

      <Modal
        open={targetModalOpen}
        onClose={closeTargetModal}
        title="添加外部平台"
        wide
      >
        <form onSubmit={saveTarget}>
          <fieldset className="min-w-0 space-y-4" disabled={targetBusy === "create"}>
            <Field label="平台类型" required>
              <select
                className="input"
                value={targetKind}
                onChange={(e) => {
                  const k = e.target.value as PublishTargetKind;
                  setTargetKind(k);
                  const s = targetSpecs.find((x) => x.kind === k);
                  if (s) setTargetLabel(s.label.split("（")[0]);
                  setTargetEndpoint("");
                  setTargetToken("");
                }}
              >
                {targetSpecs.map((item) => (
                  <option key={item.kind} value={item.kind}>{item.label}</option>
                ))}
              </select>
            </Field>
            <p className="text-xs leading-5 text-[#8c4516]">{debugMode ? "调试模式不外发，请只用测试数据。" : targetSpec.desc + " 站内下线不会删除外部副本。"}</p>
            <Field label="目标名称" required>
              <input className="input" value={targetLabel} onChange={(e) => setTargetLabel(e.target.value)} required />
            </Field>
            {targetSpec.endpointRequired && (
              <Field label={targetSpec.endpointLabel} required>
                <input className="input mono" type="url" autoComplete="off" value={targetEndpoint} onChange={(e) => setTargetEndpoint(e.target.value)} placeholder={targetSpec.endpointPlaceholder} required />
              </Field>
            )}
            {targetSpec.tokenRequired && (
              <Field label={targetSpec.tokenLabel} required>
                <input className="input mono" type="password" autoComplete="off" value={targetToken} onChange={(e) => setTargetToken(e.target.value)} placeholder={targetSpec.tokenPlaceholder} required />
              </Field>
            )}
            <Disclosure key={targetKind} className="ag-guide" summary={targetSpec.endpointRequired ? "签名设置（可选）" : "自定义接口（可选）"}>
              {!targetSpec.endpointRequired && (
                <Field label={targetSpec.endpointLabel}>
                  <input className="input mono" type="url" autoComplete="off" value={targetEndpoint} onChange={(e) => setTargetEndpoint(e.target.value)} placeholder={targetSpec.endpointPlaceholder} />
                </Field>
              )}
              {!targetSpec.tokenRequired && (
                <Field label={targetSpec.tokenLabel}>
                  <input className="input mono" type="password" autoComplete="off" value={targetToken} onChange={(e) => setTargetToken(e.target.value)} placeholder={targetSpec.tokenPlaceholder} />
                </Field>
              )}
            </Disclosure>
            {targetError && <ErrorState message={targetError} />}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" disabled={targetBusy === "create"} onClick={closeTargetModal}>取消</Button>
              <Button type="submit" loading={targetBusy === "create"}>保存并启用</Button>
            </div>
          </fieldset>
        </form>
      </Modal>
    </div>
  );
}
