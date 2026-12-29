import { ContactAddress } from "../components/ContactAddress";
import { recipientLabelError } from "../lib/recipientLabel";
import { differentSalutation, recipientHints } from "../lib/recipientIdentity";
import { VaultRecipientChoices } from "./VaultRecipientChoices";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import {
  BookOpenText, Bot, CheckCircle2, ChevronDown, ChevronUp, CopyPlus, CreditCard, Download, Ellipsis, FileText, Globe,
  Image, KeyRound, LoaderCircle, LockKeyhole, Mail, NotebookText, Paperclip, Pencil, Plus, Trash2, Upload,
} from "lucide-react";
import { listVault, ownerEnvelope } from "../lib/vaultRead";
import { checkVaultWrite, type VaultWrite } from "../lib/vaultReceipt";
import { api, ApiError, isUncertainNetworkError, saveBlob } from "../lib/api";
import { useWritingSurface, type Passage } from "./useWritingSurface";
import { CheckGreeting, LetterTrial, ReadingSize, VaultLetter, WritingPaper } from "./VaultLetter";
import { usePageDraft } from "../lib/navigationGuard";
import { cx, errorMessage, formatDate, registerVaultDraftGuard, useAsyncData } from "../lib/utils";
import type { EmergencyArchive, LegacyPayload, Recipient, VaultCategory, VaultItem, VaultSummary } from "../types";
import {
  createDefaultLegacyPayload,
  parseLegacyPayload,
  serializeLegacyPayload,
  STRUCTURED_DEFAULT_CATEGORIES,
  validateLegacyPayloadForSave,
} from "../lib/legacyPayload";
import {
  ATTACHMENT_BUNDLE_SCHEMA_V1,
  base64ToBlob,
  formatBytes,
  isPreviewableImage,
  MAX_ATTACHMENT_COUNT,
  MAX_VAULT_BODY_SAFE_BYTES,
  maxAttachmentBytesForRecipients,
  parseAttachmentBundle,
  readFileAsAttachment,
  serializeAttachmentBundle,
} from "../lib/vaultAttachment";
import type { AttachmentBundlePayload, VaultAttachmentFile } from "../lib/vaultAttachment";
import {
  computeClaimKeyID, createSignedBundle, decryptOwnerItemPayload, encryptItemPayload, lenPrefix,
  randomBytes, randomUUID, unwrapKeyWithKEK, utf8, utf8Decode, wrapDEKForOwner, wrapKeyWithKEK,
} from "../crypto";
import type { KeyWrapEnvelope, SignedBundle } from "../crypto";
import { useAuth } from "../components/AuthContext";
import { VaultShelf } from "./VaultShelf";
import { VaultUnlock } from "../components/VaultUnlock";
import { StructuredLegacyEditor, StructuredLegacyPreview } from "../components/StructuredLegacyEditor";
import { Badge, Button, ErrorState, Field, FieldGroup, Loading, Modal, Notice } from "../components/ui";
import { useToast } from "../components/Toast";
import "./vaultEditor.css";
import "./letterSheet.css";

const categories: Record<VaultCategory, { label: string; shortLabel: string; icon: typeof BookOpenText }> = {
  letter: { label: "书信 / 遗愿", shortLabel: "书信", icon: Mail },
  asset_finance: { label: "资产与银行卡", shortLabel: "资产清单", icon: NotebookText },
  membership_accounts: { label: "网站会员与订阅", shortLabel: "会员与订阅", icon: CreditCard },
  memories_media: { label: "照片与回忆线索", shortLabel: "照片与回忆", icon: Image },
  cleanup_directive: { label: "本机清理指令", shortLabel: "清理指令", icon: Bot },
  accounts: { label: "账户与密码", shortLabel: "账户线索", icon: KeyRound },
  instructions: { label: "事务指引", shortLabel: "事务指引", icon: FileText },
  attachment_bundle: { label: "资料汇编", shortLabel: "附件", icon: Paperclip },
};

const LEGACY_DRAFT_STORAGE_KEY = "afterglow:vault-draft:v1";

function clearLegacyDraftStorage() {
  try {
    sessionStorage.removeItem(LEGACY_DRAFT_STORAGE_KEY);
  } catch {
    // Ignore storage restriction errors
  }
}

interface EditorState { item: VaultSummary | null; body: string }
const claimOwnerAAD = () => lenPrefix(utf8("afterglow-claim-key-owner-v1"));

function buildEditorSnapshot(state: {
  title: string;
  editCategory: VaultCategory;
  editorMode: "text" | "structured" | "attachment";
  ownershipMode: "RECIPIENTS" | "SELF_ONLY";
  body: string;
  structuredPayload: LegacyPayload;
  attachmentNotes: string;
  attachmentFiles: VaultAttachmentFile[];
  selected: string[];
}): string {
  return JSON.stringify({
    title: state.title.trim(),
    editCategory: state.editCategory,
    editorMode: state.editorMode,
    ownershipMode: state.ownershipMode,
    body: state.body,
    structuredPayload: state.structuredPayload,
    attachmentNotes: state.attachmentNotes,
    attachmentFileIds: state.attachmentFiles.map((f) => f.id),
    selected: [...state.selected].sort(),
  });
}

export function vaultSaveProblem(reason: unknown): string {
  // Older servers return a raw version conflict in the shared save envelope.
  if (reason instanceof ApiError && reason.status === 409 && reason.code === "VAULT_SAVE_FAILED") {
    if (reason.message.startsWith("version regression:")) {
      return "内容已在别处更新。本次未保存，请先保留修改，再刷新列表。";
    }
    if (reason.message.startsWith("deleted vault item")) {
      return "原件已删除。本次未保存，请先保留修改。";
    }
    if (reason.message.startsWith("recipient ") || reason.message.startsWith("bundle claim_key_id ")) {
      return "收信人或纸卡已变更。本次未保存，请先保留修改，再重新选择收信人。";
    }
  }
  return errorMessage(reason);
}

export function archiveDownloadProblem(archive: unknown): string {
  if (!archive || typeof archive !== "object" || !("bundles" in archive) || !Array.isArray(archive.bundles)) {
    return "归档内容异常，未下载。请重试。";
  }
  if (!archive.bundles.length) return "暂无可导出的密文包。请先指定收信人并加密保存。";
  return "";
}

export default function Vault() {
  const { vault } = useAuth();
  const { toast } = useToast();
  const navigate = useNavigate();
  const location = useLocation();
  const composeLetter = location.state?.handoffAction === "letter";
  const composeRecipientID = typeof location.state?.composeRecipientID === "string" ? location.state.composeRecipientID : "";
  const consumedCompose = useRef<string | null>(null);
  const itemsQuery = useAsyncData(listVault);
  const recipientsQuery = useAsyncData(signal => api<Recipient[]>("/api/v1/recipients",{ signal }));
  const [readerMenu, setReaderMenu] = useState(false);
  const [unreadable, setUnreadable] = useState<VaultSummary | null>(null);
  const [shelfRevision, setShelfRevision] = useState(0);
  const [editor, setEditor] = useState<EditorState | null>(null);
  const [preview, setPreview] = useState<{ item: VaultSummary; text: string } | null>(null);
  const reader = useMemo(() => {
    if (!preview || !vault) return;
    const attachment = parseAttachmentBundle(preview.text);
    const legacy = attachment ? null : parseLegacyPayload(preview.text);
    return { attachment, legacy, letter: !attachment && !legacy && preview.item.category === "letter" };
  }, [preview, vault]);
  const [trial, setTrial] = useState(false);
  const [large, setLarge] = useState(false);
  const toggleSize = () => setLarge(previous => !previous);
  const [audienceVisit, setAudienceVisit] = useState(0);
  const pendingWritingFocus = useRef<"body" | "audience" | Passage | null>(null);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [archiveBusy, setArchiveBusy] = useState(false);
  const [archiveError, setArchiveError] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<VaultSummary | null>(null);
  const [deleteConflict, setDeleteConflict] = useState(false);
  const [title, setTitle] = useState("");
  const [chosenCategory, setEditCategory] = useState<VaultItem["category"]>("letter");
  const [ownershipMode, setOwnershipMode] = useState<"RECIPIENTS" | "SELF_ONLY">("RECIPIENTS");
  const [editorMode, setEditorMode] = useState<"text" | "structured" | "attachment">("text");
  const [hasChecklistDraft, setHasChecklistDraft] = useState(false);
  const [hasTextDraft, setHasTextDraft] = useState(false);
  const [structuredPayload, setStructuredPayload] = useState<LegacyPayload>(() => createDefaultLegacyPayload("asset_finance"));
  // A suggested note is derived from the letter until the owner edits it.
  // An explicitly cleared note is different from one never entered.
  const [authoredNote, setAuthoredNote] = useState<string | null>(null);
  const [autoAttachment, setAutoAttachment] = useState(false);
  const editCategory = editorMode === "attachment" && autoAttachment ? "attachment_bundle" : chosenCategory;
  const [attachmentFiles, setAttachmentFiles] = useState<VaultAttachmentFile[]>([]);
  const [readingFiles, setReadingFiles] = useState(0);
  const fileBatch = useRef<AbortController | null>(null);
  const saveRequest = useRef<AbortController | null>(null);
  const [pendingReceipt, setPendingReceipt] = useState<{ sent: VaultWrite; snapshot: string } | null>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const lastEditorControl = useRef<HTMLElement | null>(null);
  const [validation, setValidation] = useState<{ field: string; message: string } | null>(null);
  const [body, setBody] = useState("");
  const attachmentNotes = authoredNote ?? (editorMode === "attachment" ? body : "");
  const [selected, setSelected] = useState<string[]>([]);
  const [inlineRcptOpen, setInlineRcptOpen] = useState(false);
  const [inlineRcptLabel, setInlineRcptLabel] = useState("");
  const [inlineRcptEmail, setInlineRcptEmail] = useState("");
  const [inlineRcptBusy, setInlineRcptBusy] = useState(false);
  const inlineNameInput = useRef<HTMLInputElement>(null);
  const [inlineNameError, setInlineNameError] = useState("");
  const [busy, setBusy] = useState(false);
  const [reading, setReading] = useState<{ id: string; kind: "preview" | "edit" | "duplicate" } | null>(null);
  const [pendingAction, setPendingAction] = useState<{ kind: "preview" | "edit" | "duplicate"; item: VaultSummary } | null>(null);
  const [actionError, setActionError] = useState("");
  const [confirmDiscardEditor, setConfirmDiscardEditor] = useState(false);
  const editorSnapshotRef = useRef<string>("");
  const rawTextBufferRef = useRef<string>("");
  const readController = useRef<AbortController | null>(null);
  const activeVaultRef = useRef(vault);
  activeVaultRef.current = vault;
  const draftItemIDRef = useRef<string | null>(null);

  // Drafts stay in memory. Work started for one unlock must not populate the next one.
  useLayoutEffect(() => () => {
    fileBatch.current?.abort();
    fileBatch.current = null;
    saveRequest.current?.abort();
    saveRequest.current = null;
  }, [vault]);

  useLayoutEffect(() => {
    if (!validation || !vault) return;
    const field = formRef.current?.querySelector<HTMLElement>(`[data-editor-field="${validation.field}"]`);
    if (!field) return;
    const section = field.closest("details");
    if (section) section.open = true;
    field.focus({ preventScroll: true });
    (field.closest("label") ?? field).scrollIntoView({ block: "center", inline: "nearest" });
  }, [validation, vault]);

  function invalid(field: string, message: string) {
    setActionError("");
    setValidation({ field, message });
  }

  useEffect(() => {
    clearLegacyDraftStorage();
    return () => {
      readController.current?.abort();
    };
  }, []);

  useEffect(() => {
    if (!vault) {
      lastEditorControl.current = null;
      setReadingFiles(0);
      setValidation(null);
      readController.current?.abort();
      setPreview(null);
      setReaderMenu(false);
      pendingWritingFocus.current = null;
      setTrial(false);
      setLarge(false);
      setUnreadable(null);
      setDeleteTarget(null);
      setReading(null);
      setBusy(false);
      // Preserve unsaved letter draft in memory when session expires so VaultUnlock inside the modal can recover it
      if (hasEditorChangesRef.current()) {
        return;
      }
      draftItemIDRef.current = null;
      clearLegacyDraftStorage();
      editorSnapshotRef.current = "";
      rawTextBufferRef.current = "";
      setEditor(null);
      setTitle("");
      setBody("");
      setStructuredPayload(createDefaultLegacyPayload("asset_finance"));
      setAuthoredNote(null);
      setAutoAttachment(false);
      setAttachmentFiles([]);
      setSelected([]);
      resetInlineRecipient();
      setInlineRcptBusy(false);
      setConfirmDiscardEditor(false);
      setActionError("");
    }
  }, [vault]);

  const textMode = Boolean(vault && editor && editorMode === "text");
  const trying = textMode && trial;
  const writing = useWritingSurface(textMode, editor?.item?.id, trying);
  usePageDraft((busy || inlineRcptBusy) && "saving");
  const activeRecipients = useMemo(() => recipientsQuery.data?.filter((item) => item.status === "ACTIVE") ?? [], [recipientsQuery.data]);
  const hints = useMemo(() => recipientHints(activeRecipients), [activeRecipients]);
  function closeEditorForce() {
    setTrial(false);
    pendingWritingFocus.current = null;
    setPendingReceipt(null);
    lastEditorControl.current = null;
    fileBatch.current?.abort();
    fileBatch.current = null;
    setReadingFiles(0);
    setValidation(null);
    clearLegacyDraftStorage();
    draftItemIDRef.current = null;
    rawTextBufferRef.current = "";
    editorSnapshotRef.current = "";
    setEditor(null);
    resetInlineRecipient();
    setStructuredPayload(createDefaultLegacyPayload("asset_finance"));
    setBody("");
    setTitle("");
    setAttachmentFiles([]);
    setAuthoredNote(null);
    setAutoAttachment(false);
    setActionError("");
    setConfirmDiscardEditor(false);
  }

  function hasEditorChanges(): boolean {
    if (!editor) return false;
    if (fileBatch.current || saveRequest.current || inlineRcptBusy ||
        (inlineRcptOpen && (inlineRcptLabel.trim() || inlineRcptEmail.trim()))) return true;
    return Boolean(pendingReceipt) || currentSnapshot() !== editorSnapshotRef.current;
  }

  function currentSnapshot() {
    return buildEditorSnapshot({
      title,
      editCategory,
      editorMode,
      ownershipMode,
      body,
      structuredPayload,
      attachmentNotes,
      attachmentFiles,
      selected,
    });
  }

  const hasEditorChangesRef = useRef(hasEditorChanges);
  hasEditorChangesRef.current = hasEditorChanges;

  useEffect(() => {
    return registerVaultDraftGuard(() => hasEditorChangesRef.current());
  }, []);

  function requestCloseEditor() {
    if (busy || inlineRcptBusy) return;
    if (trying) return endTrial("body");
    if (confirmDiscardEditor) {
      resumeEditing();
      return;
    }
    if (hasEditorChanges()) {
      setConfirmDiscardEditor(true);
      return;
    }
    closeEditorForce();
  }

  function resumeEditing() {
    setConfirmDiscardEditor(false);
    const target = lastEditorControl.current;
    requestAnimationFrame(() => {
      if (target?.isConnected && formRef.current?.contains(target)) target.focus({ preventScroll: true });
    });
  }

  function handleNavigateToPublicLegacy() {
    navigate("/public-legacy");
  }

  function openCreate(
    preset?: { category: VaultCategory; mode: "text" | "structured" | "attachment"; titleHint: string },
    chosenHumanID?: string,
  ) {
    cancelRead();
    setValidation(null);
    setActionError("");
    setConfirmDiscardEditor(false);
    draftItemIDRef.current = randomUUID();
    rawTextBufferRef.current = "";
    setEditor({ item: null, body: "" });
    setHasChecklistDraft(false);
    setHasTextDraft(false);
    const nextCat = preset?.category ?? "letter";
    const nextMode = preset?.mode ?? (STRUCTURED_DEFAULT_CATEGORIES.has(nextCat) ? "structured" : nextCat === "attachment_bundle" ? "attachment" : "text");
    const nextTitle = preset?.titleHint ?? "";
    const nextPayload = createDefaultLegacyPayload(nextCat, nextTitle);
    // A general creation starts private. Only an explicit handoff shortcut
    // opens the addressee chooser; it never selects someone by inference.
    const nextOwnership = chosenHumanID || (composeLetter && activeRecipients.length) ? "RECIPIENTS" : "SELF_ONLY";
    setTitle(nextTitle);
    setEditCategory(nextCat);
    setEditorMode(nextMode);
    setStructuredPayload(nextPayload);
    setAuthoredNote(null);
    setAutoAttachment(false);
    setAttachmentFiles([]);
    setOwnershipMode(nextOwnership);
    setBody("");
    setInlineRcptOpen(false);
    const nextSelected = chosenHumanID ? [chosenHumanID] : [];
    setSelected(nextSelected);
    editorSnapshotRef.current = buildEditorSnapshot({
      title: nextTitle,
      editCategory: nextCat,
      editorMode: nextMode,
      ownershipMode: nextOwnership,
      body: "",
      structuredPayload: nextPayload,
      attachmentNotes: "",
      attachmentFiles: [],
      selected: nextSelected,
    });
  }

  // A direct “write to this person” action applies once. Never infer a
  // recipient from the query string, re-open on refresh or replace a draft.
  useEffect(() => {
    if ((!composeRecipientID && !composeLetter) || !vault || consumedCompose.current === location.key) return;
    if (recipientsQuery.loading || recipientsQuery.error || !recipientsQuery.data) return;
    consumedCompose.current = location.key;
    const nextState = { ...location.state };
    delete nextState.composeRecipientID;
    delete nextState.handoffAction;
    navigate({ pathname: location.pathname, search: location.search, hash: location.hash }, {
      replace: true, state: Object.keys(nextState).length ? nextState : null,
    });
    if (editor || pendingAction || preview || deleteTarget || archiveOpen || busy) {
      toast("已保留当前内容，请稍后再写。");
      return;
    }
    if (!composeRecipientID) {
      openCreate();
      return;
    }
    const person = recipientsQuery.data.find((entry) =>
      entry.id === composeRecipientID && entry.status === "ACTIVE" && entry.recipient_kind === "HUMAN",
    );
    if (!person) {
      setActionError("该亲友已停用或不存在，请重新选择。");
      return;
    }
    openCreate(undefined, person.id);
  }, [composeRecipientID, composeLetter, location, vault, recipientsQuery.loading, recipientsQuery.error, recipientsQuery.data, editor, pendingAction, preview, deleteTarget, archiveOpen, busy]);

  const attachmentLimit = maxAttachmentBytesForRecipients(ownershipMode === "SELF_ONLY" ? 0 : Math.max(1, selected.length));
  const attachmentBytes = attachmentFiles.reduce((sum, file) => sum + file.size, 0);
  const selectedRecipients = activeRecipients.filter((person) => selected.includes(person.id));
  const audience = ownershipMode === "SELF_ONLY" ? "仅自己封存" :
    selectedRecipients.length !== selected.length ? "请核对接收人" :
    selectedRecipients.length > 1 ? `已选 ${selectedRecipients.length} 位` :
    selectedRecipients.length === 1 ? `给${selectedRecipients[0].label}` : "选择接收人";
  const hint = ownershipMode === "RECIPIENTS" && selectedRecipients.length === 1 ? hints.get(selectedRecipients[0].id) : undefined;
  const audienceLabel = hint ? audience + "，" + hint.detail : audience;
  const discrepancy = textMode && editCategory === "letter" && !recipientsQuery.error && ownershipMode === "RECIPIENTS"
    ? differentSalutation(body, activeRecipients, selected) : undefined;
  // A check is a fresh view of the current choices. A filter used while
  // browsing may hide the very person the writer has come back to verify.
  function reviewAudience() {
    setAudienceVisit(n => n + 1);
    pendingWritingFocus.current = "audience";
  }

  function showAudience() {
    if (writing.reviewing) return writing.resume();
    writing.pause();
    reviewAudience();
  }

  function focusAudience() {
    const choices = formRef.current?.querySelector<HTMLElement>(".vault-delivery-choices");
    const current = choices?.querySelector<HTMLButtonElement>("button[aria-pressed=true]");
    current?.focus({ preventScroll: true });
    choices?.closest('[role="group"]')?.scrollIntoView({ block: "start", inline: "nearest" });
    const checked = formRef.current?.querySelector<HTMLButtonElement>('[data-editor-field="recipient"][aria-pressed=true]');
    checked?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }

  function startTrial() {
    if (!textMode || busy || inlineRcptBusy || confirmDiscardEditor || pendingReceipt) return;
    if (!body.trim()) return invalid("body", "先写几句，再试读。");
    if (!writing.reviewing) writing.pause();
    setTrial(true);
  }

  function endTrial(target: NonNullable<typeof pendingWritingFocus.current>) {
    writing.measureReturn(formRef.current?.parentElement?.querySelector<HTMLElement>(".letter-trial .vault-reading"));
    if (target === "audience") reviewAudience();
    else pendingWritingFocus.current = target;
    setTrial(false);
  }

  // Restoration must happen after the form is visible and the field has
  // grown to its full height, including in browsers without field-sizing.
  useLayoutEffect(() => {
    const target = pendingWritingFocus.current;
    if (!target || trying) return;
    pendingWritingFocus.current = null;
    if (!textMode) return;
    if (target === "audience") focusAudience();
    else writing.restore(target === "body" ? undefined : target);
  });
  const needsDetails = selectedRecipients.some(person => hints.has(person.id));
  const needsCard = selectedRecipients.some((person) => person.recipient_kind !== "AGENT" && !person.card_printed_utc);

  async function handleAttachmentUpload(fileList: FileList | null) {
    if (!fileList?.length || !vault || !editor || busy || fileBatch.current || confirmDiscardEditor) return;
    setValidation(null);
    setActionError("");
    const incoming = Array.from(fileList);
    if (attachmentFiles.length + incoming.length > MAX_ATTACHMENT_COUNT) {
      return setActionError(`单条记录最多附带 ${MAX_ATTACHMENT_COUNT} 个加密文件`);
    }
    const addedBytes = incoming.reduce((sum, file) => sum + file.size, 0);
    if (attachmentBytes + addedBytes > attachmentLimit) {
      return setActionError(`附件总量上限为 ${formatBytes(attachmentLimit)}，请压缩或分开保存。`);
    }
    const controller = new AbortController();
    fileBatch.current = controller;
    setReadingFiles(incoming.length);
    try {
      const loaded = await Promise.all(incoming.map(file => readFileAsAttachment(file, controller.signal)));
      if (!controller.signal.aborted && activeVaultRef.current === vault) {
        setAttachmentFiles(prev => [...prev, ...loaded]);
      }
    } catch (reason) {
      if (!controller.signal.aborted) {
        controller.abort();
        setActionError(errorMessage(reason));
      }
    } finally {
      if (fileBatch.current === controller) {
        fileBatch.current = null;
        setReadingFiles(0);
      }
    }
  }

  function resetInlineRecipient() {
    setValidation(null);
    setInlineRcptOpen(false);
    setInlineRcptLabel("");
    setInlineRcptEmail("");
    setInlineNameError("");
  }

  async function createInlineRecipient() {
    if (!vault || busy || inlineRcptBusy) return;
    setValidation(null);
    const recipientLabel = inlineRcptLabel.trim();
    const emailTrimmed = inlineRcptEmail.trim();
    const nameError = recipientLabelError(recipientLabel);
    setInlineNameError(nameError);
    if (nameError) {
      setActionError("");
      inlineNameInput.current?.focus();
      return;
    }
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(emailTrimmed)) {
      return invalid("recipient-email", "请填写有效的接收邮箱。");
    }
    setInlineRcptBusy(true);
    setActionError("");
    const claimKey = randomBytes(32);
    try {
      const claimKeyID = await computeClaimKeyID(claimKey);
      const wrapped = await wrapKeyWithKEK(vault.kek, claimKey, claimOwnerAAD());
      const created = await api<{ id: string }>("/api/v1/recipients", {
        method: "POST",
        body: JSON.stringify({
          id: randomUUID(),
          label: recipientLabel,
          email: emailTrimmed,
          recipient_kind: "HUMAN",
          claim_key_id: claimKeyID,
          wrapped_claim_key_owner_json: JSON.stringify(wrapped),
        }),
      });
      if (activeVaultRef.current !== vault) {
        recipientsQuery.reload();
        return;
      }
      const nowIso = new Date().toISOString();
      const optimisticRecipient: Recipient = {
        id: created.id,
        label: recipientLabel,
        email: emailTrimmed,
        recipient_kind: "HUMAN",
        claim_key_id: claimKeyID,
        wrapped_claim_key_owner_json: JSON.stringify(wrapped),
        card_printed_utc: "",
        decryptor_verified_utc: "",
        status: "ACTIVE",
        created_utc: nowIso,
        updated_utc: nowIso,
      };
      recipientsQuery.setData((prev) => [...(prev ?? []), optimisticRecipient]);
      recipientsQuery.reload();
      setSelected((prev) => [...prev, created.id]);
      resetInlineRecipient();
      toast(`已选中「${recipientLabel}」`);
    } catch (reason) {
      setActionError(errorMessage(reason));
    } finally {
      claimKey.fill(0);
      setInlineRcptBusy(false);
    }
  }

  function handleCategoryChange(nextCategory: VaultCategory) {
    setEditCategory(nextCategory);
    setAutoAttachment(false);
    if (nextCategory === "attachment_bundle") {
      if (editorMode === "text") rawTextBufferRef.current = body;
      setEditorMode("attachment");
      return;
    }
    if (STRUCTURED_DEFAULT_CATEGORIES.has(nextCategory)) {
      if (editorMode === "text" && !body.trim()) {
        setEditorMode("structured");
        setStructuredPayload((prev) => hasChecklistDraft ? { ...prev, category: nextCategory } : createDefaultLegacyPayload(nextCategory, title));
      } else if (editorMode === "structured") {
        setStructuredPayload((prev) => {
          const defaults = createDefaultLegacyPayload(nextCategory, title || prev.title);
          const mergedSensitive: Record<string, unknown> = { ...(defaults.sensitive_fields ?? {}) };
          for (const [k, v] of Object.entries(prev.sensitive_fields ?? {})) {
            if (typeof v === "string") {
              if (v.trim() || k in mergedSensitive) mergedSensitive[k] = v;
            } else if (Array.isArray(v)) {
              if (v.length > 0 || k in mergedSensitive) mergedSensitive[k] = v;
            } else if (v !== undefined && v !== null) {
              mergedSensitive[k] = v;
            }
          }
          return {
            ...prev,
            category: nextCategory,
            summary_for_agent: prev.summary_for_agent || defaults.summary_for_agent,
            sensitive_fields: mergedSensitive,
            actions: prev.actions && prev.actions.length > 0 ? prev.actions : defaults.actions,
          };
        });
      }
    } else if (editorMode === "structured") {
      setStructuredPayload((prev) => ({ ...prev, category: nextCategory }));
    } else if (editorMode === "attachment") {
      setBody(hasTextDraft ? rawTextBufferRef.current : attachmentNotes);
      setEditorMode("text");
    }
  }

  function switchEditorMode(nextMode: "text" | "structured" | "attachment") {
    if (nextMode === editorMode || fileBatch.current) return;
    setValidation(null);
    if (editorMode === "text") {
      rawTextBufferRef.current = body;
    }
    if (nextMode === "attachment") {
      setEditorMode("attachment");
      setAutoAttachment(chosenCategory === "letter");
      return;
    }
    if (nextMode === "structured") {
      const sourceText = editorMode === "attachment" ? attachmentNotes : body;
      const parsed = parseLegacyPayload(sourceText);
      if (hasChecklistDraft) {
        setStructuredPayload((prev) => ({ ...prev, category: chosenCategory }));
      } else if (parsed) {
        setHasChecklistDraft(true);
        setStructuredPayload({ ...parsed, category: chosenCategory });
      } else if (sourceText.trim()) {
        setStructuredPayload((prev) => ({
          ...prev,
          category: chosenCategory,
          title: title || prev.title,
          sensitive_fields: {
            ...(prev.sensitive_fields ?? {}),
            ...(chosenCategory === "cleanup_directive" ? { cleanup_notes: sourceText } : { general_notes: sourceText }),
          },
        }));
      } else {
        setStructuredPayload((prev) => ({ ...prev, category: chosenCategory }));
      }
      setEditorMode("structured");
    } else {
      if (editorMode === "structured") {
        // Never silently overwrite a user's handwritten letter with raw JSON
        if (hasTextDraft || rawTextBufferRef.current.trim()) {
          setBody(rawTextBufferRef.current);
        } else {
          const notesCandidate =
            typeof structuredPayload.sensitive_fields?.general_notes === "string"
              ? structuredPayload.sensitive_fields.general_notes
              : typeof structuredPayload.sensitive_fields?.cleanup_notes === "string"
                ? structuredPayload.sensitive_fields.cleanup_notes
                : "";
          setBody(notesCandidate || structuredPayload.summary_for_agent || "");
        }
      } else if (editorMode === "attachment") {
        setBody(hasTextDraft ? rawTextBufferRef.current : attachmentNotes);
      }
      setEditorMode("text");
    }
  }

  // An outstanding read is cancelled on lock, on unmount, or when a
  // different action takes over. Only copy the key after the bytes arrive.
  function cancelRead() {
    readController.current?.abort();
    readController.current = null;
    setReading(null);
  }

  async function readItem(item: VaultSummary, kind: "preview" | "edit" | "duplicate") {
    if (reading?.id === item.id && reading.kind === kind && readController.current) return;
    if (!vault) {
      setPendingAction({ kind, item });
      return;
    }
    if (kind !== "preview" && (recipientsQuery.error || !recipientsQuery.data)) {
      const msg = "接收人列表未加载，请刷新后再编辑。";
      setActionError(msg);
      toast(msg, "error");
      recipientsQuery.reload();
      return;
    }
    cancelRead();
    const controller = new AbortController();
    readController.current = controller;
    const current = () => !controller.signal.aborted && readController.current === controller && activeVaultRef.current === vault;
    setUnreadable(null);
    setReading({ id: item.id, kind });
    setActionError("");
    let kekCopy: Uint8Array | undefined;
    let plaintext: Uint8Array | undefined;
    try {
      const envelope = await ownerEnvelope(item, controller.signal);
      if (!current()) return;
      kekCopy = new Uint8Array(vault.kek);
      plaintext = await decryptOwnerItemPayload(kekCopy, item.id, item.item_version, envelope.wrapped_dek_owner, envelope.payload);
      if (!current()) return;
      const decoded = utf8Decode(plaintext);
      if (kind === "preview") {
        setPreview({ item, text: decoded });
        return;
      }
      const duplicate = kind === "duplicate";
      setValidation(null);
      const parsedLegacy = parseLegacyPayload(decoded);
      const parsedAttach = parseAttachmentBundle(decoded);
      draftItemIDRef.current = duplicate ? randomUUID() : null;
      setConfirmDiscardEditor(false);
      setEditor({ item: duplicate ? null : item, body: decoded });
      const nextTitle = duplicate ? item.title_label + "（副本）" : item.title_label;
      const nextOwnership: "RECIPIENTS" | "SELF_ONLY" =
        item.ownership_mode === "SELF_ONLY" || item.grants.length === 0 ? "SELF_ONLY" : "RECIPIENTS";
      const nextMode = parsedAttach ? "attachment" : parsedLegacy ? "structured" : "text";
      const nextPayload = parsedLegacy
        ? { ...parsedLegacy, category: item.category }
        : createDefaultLegacyPayload(item.category, nextTitle);
      const nextAttachNotes = parsedAttach ? parsedAttach.notes : "";
      const nextAttachFiles = parsedAttach ? parsedAttach.files : [];
      const initialBody = nextMode === "text" ? decoded : nextAttachNotes;
      rawTextBufferRef.current = initialBody;
      setHasChecklistDraft(nextMode === "structured");
      setHasTextDraft(nextMode === "text");
      const activeIDs = new Set(activeRecipients.map((r) => r.id));
      const nextSelected = item.grants.map((grant) => grant.recipient_id).filter((id) => activeIDs.has(id));
      const droppedCount = item.grants.length - nextSelected.length;
      if (droppedCount > 0) toast(`已移除 ${droppedCount} 位停用的接收人，请核对后保存。`);
      setTitle(nextTitle);
      setEditCategory(item.category);
      setOwnershipMode(nextOwnership);
      setBody(initialBody);
      setInlineRcptOpen(false);
      setEditorMode(nextMode);
      setStructuredPayload(nextPayload);
      setAuthoredNote(parsedAttach ? nextAttachNotes : null);
      setAutoAttachment(false);
      setAttachmentFiles(nextAttachFiles);
      setSelected(nextSelected);
      editorSnapshotRef.current = buildEditorSnapshot({
        title: nextTitle,
        editCategory: item.category,
        editorMode: nextMode,
        ownershipMode: nextOwnership,
        body: initialBody,
        structuredPayload: nextPayload,
        attachmentNotes: nextAttachNotes,
        attachmentFiles: nextAttachFiles,
        selected: nextSelected,
      });
    } catch (reason) {
      if (!current()) return;
      const stale = reason instanceof ApiError && (reason.code === "VAULT_ITEM_CHANGED" || reason.status === 404);
      if (stale) {
        itemsQuery.reload();
        toast(reason.status === 404 ? "这份内容已移除。" : "内容已变更，请重新点开。", "error");
        return;
      }
      if (kind === "preview") setUnreadable(item);
      const msg = (kind === "duplicate" ? "复制失败，" : "读取失败，") + errorMessage(reason);
      setActionError(msg);
    } finally {
      kekCopy?.fill(0);
      plaintext?.fill(0);
      if (readController.current === controller) {
        readController.current = null;
        setReading(null);
      }
    }
  }

  useEffect(() => {
    if (!vault || !pendingAction) return;
    const next = pendingAction;
    setPendingAction(null);
    void readItem(next.item, next.kind);
  }, [vault, pendingAction]);

  const displayedText = editorMode === "structured"
    ? [structuredPayload.sensitive_fields?.general_notes, structuredPayload.sensitive_fields?.cleanup_notes].map((note) => note?.trim())
    : [editorMode === "attachment" ? attachmentNotes.trim() : body.trim()];
  const omittedDrafts = [
    editorMode !== "attachment" && attachmentFiles.length > 0 && `${attachmentFiles.length} 个附件`,
    editorMode !== "attachment" && attachmentNotes.trim() && !displayedText.includes(attachmentNotes.trim()) && "附件附言",
    editorMode !== "structured" && hasChecklistDraft && "清单",
    editorMode !== "text" && hasTextDraft && body.trim() && !displayedText.includes(body.trim()) && "文字正文",
    ownershipMode === "SELF_ONLY" && inlineRcptOpen && (inlineRcptLabel.trim() || inlineRcptEmail.trim()) && "未添加的接收人",
  ].filter(Boolean);
  const omittedWarning = omittedDrafts.length ? `当前格式不会保存${omittedDrafts.join("、")}。` : "";

  function finishSave() {
    toast(editor?.item ? "内容已加密更新" : ownershipMode === "SELF_ONLY" ? "已加密封存为仅自己可见" : "内容已加密保存");
    if (!editor?.item) setShelfRevision(revision => revision + 1);
    closeEditorForce();
    itemsQuery.reload();
  }

  async function reconcile(pending: NonNullable<typeof pendingReceipt>, request: AbortController) {
    const receipt = await checkVaultWrite(pending.sent, request.signal);
    if (request.signal.aborted || activeVaultRef.current !== vault || !editor) return;
    setPendingReceipt(receipt.state === "unknown" ? pending : null);
    if (receipt.state === "unknown") {
      setActionError("未收到保存结果。联网后请点「核对保存」。");
    } else if (receipt.state === "unseen") {
      setActionError("暂未查到这次保存。内容仍在本页，可再点「加密保存」。");
    } else if (receipt.state === "different") {
      setActionError("信匣里的版本已变动。请保留本页内容，再核对原件。");
    } else if (receipt.state === "confirmed") {
      if (pending.snapshot === currentSnapshot() && !(inlineRcptOpen && (inlineRcptLabel.trim() || inlineRcptEmail.trim()))) {
        finishSave();
      } else {
        // The next explicit save must update the recovered revision, including
        // when the original operation created a completely new letter.
        editorSnapshotRef.current = pending.snapshot;
        setEditor({ ...editor, item: receipt.item });
        setActionError("已核对上次保存。本页的新修改尚未保存。");
        itemsQuery.reload();
      }
    }
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (!editor || !vault || trying || busy || inlineRcptBusy || confirmDiscardEditor || fileBatch.current || saveRequest.current) return;
    if (pendingReceipt) {
      const request = new AbortController();
      saveRequest.current = request;
      setBusy(true);
      setActionError("");
      try {
        await reconcile(pendingReceipt, request);
      } finally {
        if (saveRequest.current === request) {
          saveRequest.current = null;
          setBusy(false);
        }
      }
      return;
    }
    if (!title.trim()) return invalid("title", "请填写标题。");
    let finalPlaintext = body;
    if (editorMode === "attachment") {
      if (attachmentFiles.length === 0 && !attachmentNotes.trim()) {
        return invalid("files", "请选择文件或填写附言。");
      }
      if (attachmentBytes > attachmentLimit) return invalid("files", `附件超出当前上限 ${formatBytes(attachmentLimit)}，请移除部分文件。`);
      const bundlePayload: AttachmentBundlePayload = {
        schema: ATTACHMENT_BUNDLE_SCHEMA_V1,
        title: title.trim(),
        notes: attachmentNotes.trim(),
        files: attachmentFiles,
      };
      finalPlaintext = serializeAttachmentBundle(bundlePayload);
    } else if (editorMode === "structured") {
      const validationErr = validateLegacyPayloadForSave(structuredPayload, editCategory);
      if (validationErr) {
        const index = structuredPayload.actions?.findIndex(action =>
          validateLegacyPayloadForSave({ ...structuredPayload, actions: [action] }, editCategory));
        const action = index === undefined ? undefined : structuredPayload.actions?.[index];
        const priorityOnly = action?.kind === "agent_cli_task" &&
          !validateLegacyPayloadForSave({ ...structuredPayload, actions: [{ ...action, priority: undefined }] }, editCategory);
        return invalid(`${priorityOnly ? "priority" : "action"}-${index}`, validationErr.replace(/（(?:source_path|target_path|instruction)）$/, ""));
      }
      finalPlaintext = serializeLegacyPayload(structuredPayload, title, editCategory);
    } else if (!body.trim()) {
      return invalid("body", "请填写正文。");
    }
    if (ownershipMode === "RECIPIENTS" && inlineRcptOpen && (inlineRcptLabel.trim() || inlineRcptEmail.trim())) {
      return invalid(inlineRcptLabel.trim() ? "recipient-email" : "recipient-name", "新接收人尚未添加，请先添加或取消。");
    }
    if (ownershipMode === "RECIPIENTS" && selected.length === 0) {
      return invalid("recipient", "请选择接收人，或仅自己封存。");
    }
    if (omittedWarning && !window.confirm(omittedWarning + "仍要保存吗？")) return;
    const request = new AbortController();
    saveRequest.current = request;
    setValidation(null);
    setBusy(true);
    setActionError("");
    try {
      const itemID = editor.item?.id ?? (draftItemIDRef.current ?? (draftItemIDRef.current = randomUUID()));
      const itemVersion = (editor.item?.item_version ?? 0) + 1;
      const dek = randomBytes(32);
      const payloadNonce = randomBytes(12);
      const releaseID = randomUUID();
      const createdAt = new Date();
      const grants: SignedBundle[] = [];
      let wrappedDEKOwner: KeyWrapEnvelope | null = null;
      let payload: VaultItem["payload"] | null = null;
      try {
        if (ownershipMode === "SELF_ONLY") {
          payload = await encryptItemPayload(dek, itemID, itemVersion, finalPlaintext, undefined, payloadNonce);
          wrappedDEKOwner = await wrapDEKForOwner(vault.kek, itemID, itemVersion, dek);
        } else {
          for (const recipientID of selected) {
            const recipient = activeRecipients.find((item) => item.id === recipientID);
            if (!recipient) throw new Error("接收人列表已更新，请刷新重试");
            const envelope = JSON.parse(recipient.wrapped_claim_key_owner_json) as KeyWrapEnvelope;
            const claimKey = await unwrapKeyWithKEK(vault.kek, envelope, claimOwnerAAD());
            try {
              const created = await createSignedBundle({
                bundleID: randomUUID(), releaseID, isDrill: false, itemID, itemVersion, createdAt,
                recipientID: recipient.id, recipientLabel: recipient.label,
                ownerSeed: vault.ownerSeed, ownerSignPublicKey: vault.ownerPublicKey,
                claimKey, plaintext: finalPlaintext, includeOwnerWrap: !wrappedDEKOwner, ownerVaultKEK: vault.kek,
                dek, payloadNonce,
              });
              grants.push(created.signedBundle);
              if (created.wrappedDEKOwner) wrappedDEKOwner = created.wrappedDEKOwner;
            } finally {
              claimKey.fill(0);
            }
          }
          if (grants.length > 0) payload = grants[0].manifest.payload;
        }
      } finally {
        dek.fill(0);
      }
      if (!wrappedDEKOwner || !payload) throw new Error("加密失败，请重试");
      const sent = {
        id: itemID,
        category: editCategory,
        title_label: title.trim(),
        ownership_mode: ownershipMode,
        item_version: itemVersion,
        wrapped_dek_owner: wrappedDEKOwner,
        payload,
        grants,
      };
      const serializedRequest = JSON.stringify(sent);
      if (utf8(serializedRequest).byteLength > MAX_VAULT_BODY_SAFE_BYTES) {
        throw new Error(
          `加密后超过单次上传上限（${formatBytes(MAX_VAULT_BODY_SAFE_BYTES)}），请分开保存。`,
        );
      }
      if (request.signal.aborted || activeVaultRef.current !== vault) return;
      try {
        await api(`/api/v1/vault/items${editor.item ? `/${itemID}` : ""}`, {
          method: editor.item ? "PUT" : "POST",
          signal: request.signal,
          timeoutMs: 90000,
          body: serializedRequest,
        });
      } catch (reason) {
        if (request.signal.aborted || activeVaultRef.current !== vault) return;
        if (!isUncertainNetworkError(reason)) throw reason;
        const pending = {
          sent: { ...sent, grants: grants.map(g => ({ recipient_id: g.manifest.recipient_id })) },
          snapshot: currentSnapshot(),
        };
        setPendingReceipt(pending);
        await reconcile(pending, request);
        return;
      }
      if (request.signal.aborted || activeVaultRef.current !== vault) return;
      finishSave();
    } catch (reason) {
      if (!request.signal.aborted) setActionError(vaultSaveProblem(reason));
    } finally {
      if (saveRequest.current === request) {
        saveRequest.current = null;
        setBusy(false);
      }
    }
  }

  function closeDeleteModal() {
    if (busy) return;
    setDeleteTarget(null);
    setDeleteConflict(false);
    setActionError("");
  }

  async function remove() {
    if (!deleteTarget || busy || deleteConflict) return;
    setActionError("");
    setBusy(true);
    try {
      await api(`/api/v1/vault/items/${deleteTarget.id}`, {
        method: "DELETE",
        headers: { "If-Match": `"${deleteTarget.item_version}"` },
      });
      toast("已删除");
      setDeleteTarget(null);
      itemsQuery.reload();
    } catch (reason) {
      if (reason instanceof ApiError && reason.status === 409 && reason.code === "VAULT_ITEM_CHANGED") {
        setDeleteConflict(true);
      } else {
        setActionError(errorMessage(reason));
      }
    } finally {
      setBusy(false);
    }
  }

  async function exportArchive() {
    if (archiveBusy) return;
    setArchiveBusy(true);
    setArchiveError("");
    try {
      const archive = await api<EmergencyArchive>("/api/v1/vault/emergency-archive");
      const issue = archiveDownloadProblem(archive);
      if (issue) {
        setArchiveError(issue);
        return;
      }
      saveBlob(JSON.stringify(archive, null, 2), `afterglow-backup-r${archive.emergency_bundle_revision}.json`, "application/json");
      setArchiveOpen(false);
      toast("已请求下载应急归档");
    } catch (reason) {
      setArchiveError(errorMessage(reason));
    } finally {
      setArchiveBusy(false);
    }
  }

  function requestRemove(item: VaultSummary) {
    cancelRead();
    setReaderMenu(false);
    setPreview(null);
    setDeleteConflict(false);
    setActionError("");
    setDeleteTarget(item);
  }

  return (
    <div className="page-enter vault-paper">
      <VaultShelf
        key={vault ? `unlocked-${shelfRevision}` : "locked"}
        items={vault && !itemsQuery.error ? itemsQuery.data : null}
        recipients={vault && recipientsQuery.data && !recipientsQuery.error ? activeRecipients : null}
        categories={categories}
        readingId={reading?.id}
        onRead={item => void readItem(item, "preview")}
        onCreate={category => openCreate({
          category, titleHint: "",
          mode: category === "attachment_bundle" ? "attachment" : category === "asset_finance" ? "structured" : "text",
        })}
        onArchive={() => { setArchiveError(""); setArchiveOpen(true); }}
        onRefresh={() => { setActionError(""); itemsQuery.reload(); recipientsQuery.reload(); }}
        onCardSaved={recipientsQuery.reload}
        cancelRead={cancelRead}
      >
        {actionError && !editor && !deleteTarget && (
          <div>
            <ErrorState message={actionError} />
            {unreadable && vault && (
              <Button variant="ghost" onClick={() => requestRemove(unreadable)}>删除「{unreadable.title_label}」</Button>
            )}
          </div>
        )}
        {vault && recipientsQuery.error && (
          <ErrorState message={`接收人状态未知，${recipientsQuery.error}`} retry={recipientsQuery.reload} />
        )}
        {!vault ? (
          <section aria-label="开启私密信匣" className="card w-full">
            <div className="flex flex-col gap-5 p-4 sm:p-6 lg:flex-row lg:items-center lg:justify-between">
              <div className="flex items-center gap-3">
                <span className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-[#fbf2e8] text-[#8c4516]">
                  <LockKeyhole size={17} />
                </span>
                <div>
                  <h2 className="font-serif-cn text-[19px] font-medium text-[#14161f]">解锁信匣</h2>
                  <p className="mt-1 text-[13px] leading-5 text-[#646875]">刷新或关闭页面后自动上锁。</p>
                </div>
              </div>
              <div className="w-full min-w-0 lg:max-w-lg">
                <VaultUnlock inline />
              </div>
            </div>
          </section>
        ) : itemsQuery.loading && !itemsQuery.data ? (
          <Loading />
        ) : itemsQuery.error ? (
          <ErrorState message={itemsQuery.error} retry={itemsQuery.reload} />
        ) : null}
      </VaultShelf>

      <Modal open={archiveOpen} onClose={() => { if (!archiveBusy) setArchiveOpen(false); }} title="导出应急归档">
        <div className="space-y-4">
          <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
            仅含指定收信人的密文包，不含仅自己封存的内容。文件含收信人称呼和邮箱，请与纸卡分开保管。整份请勿转发。
          </p>
          {archiveError && <Notice tone="amber">{archiveError}</Notice>}
          <div className="flex justify-end gap-2">
            <Button variant="secondary" disabled={archiveBusy} onClick={() => setArchiveOpen(false)}>取消</Button>
            <Button variant="primary" loading={archiveBusy} onClick={exportArchive}><Download size={14} />下载归档</Button>
          </div>
        </div>
      </Modal>

      {/* Keepsake Preview Modal */}
      <Modal
        open={!!preview && !!vault}
        headless={reader?.letter}
        onClose={() => { setReaderMenu(false); setPreview(null); }}
        title={preview?.item.title_label ?? "查看内容"}
        description={preview && !reader?.letter ? `${categories[preview.item.category]?.shortLabel ?? "留存"} · 更新于 ${formatDate(preview.item.updated_utc).slice(0, 16)}` : undefined}
        wide
        footer={preview && (
          <div className="vault-reader-actions">
            <button type="button" onClick={event => { const it = preview.item; writing.rememberPosition(event.currentTarget, it.id); setPreview(null); void readItem(it, "edit"); }}>
              <Pencil size={16} />编辑
            </button>
            <button type="button" aria-haspopup="dialog" onClick={() => setReaderMenu(true)}>
              <Ellipsis size={17} />更多
            </button>
            {reader?.letter && <ReadingSize large={large} onToggle={toggleSize} />}
            <button type="button" onClick={() => setPreview(null)}><Mail size={16} />合上</button>
          </div>
        )}
      >
        {preview && (() => {
          const parsedAttach = reader?.attachment;
          const parsedLegacy = reader?.legacy;
          return (
            <div className="vault-reader space-y-4 outline-none" data-modal-start tabIndex={-1}>
              {parsedAttach ? (
                <div className="space-y-4">
                  <Badge tone="ink"><Paperclip size={12} />{parsedAttach.files.length ? `加密附件 · ${parsedAttach.files.length} 个文件` : "仅附言"}</Badge>
                  {parsedAttach.notes && (
                    <div className="font-serif-cn whitespace-pre-wrap rounded-[10px] bg-[#f7f4ee] p-4 text-[15px] sm:p-5 leading-8 text-[#14161f]">
                      {parsedAttach.notes}
                    </div>
                  )}
                  <div className="grid gap-3 sm:grid-cols-2">
                    {parsedAttach.files.map((f) => (
                      <div key={f.id} className="min-w-0 space-y-2.5 rounded-[10px] bg-[#f7f4ee] p-3.5">
                        {isPreviewableImage(f.mime) && (
                          <img
                            src={`data:${f.mime};base64,${f.data_b64}`}
                            alt={f.name}
                            className="max-h-52 w-full rounded-[6px] bg-[#f2ede4] object-contain"
                          />
                        )}
                        <div className="flex items-center justify-between gap-2 text-xs">
                          <div className="min-w-0 [overflow-wrap:anywhere]">
                            <div className="font-semibold text-[#14161f]">{f.name}</div>
                            <div className="text-xs text-[#646875] [overflow-wrap:anywhere]">{formatBytes(f.size)} · {f.mime}</div>
                          </div>
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            className="shrink-0"
                            title={`下载 ${f.name}`}
                            onClick={() => {
                              try {
                                saveBlob(base64ToBlob(f.data_b64, f.mime), f.name);
                              } catch (reason) {
                                toast(errorMessage(reason), "error");
                              }
                            }}
                          >
                            <Download size={13} />下载
                          </Button>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              ) : parsedLegacy ? (
                <StructuredLegacyPreview payload={parsedLegacy} />
              ) : reader?.letter ? (
                <VaultLetter title={preview.item.title_label} body={preview.text}
                  self={preview.item.ownership_mode === "SELF_ONLY" || !preview.item.grants.length}
                  ids={preview.item.grants.map(grant => grant.recipient_id)}
                  people={recipientsQuery.error ? [] : activeRecipients} hints={hints} large={large}
                  date={formatDate(preview.item.updated_utc).slice(0, 16)} />
              ) : (
                <article className="vault-reading font-serif-cn">
                  {preview.text}
                </article>
              )}
            </div>
          );
        })()}
      </Modal>

      <Modal open={!!vault && !!preview && readerMenu} onClose={() => setReaderMenu(false)} title="更多操作">
        {preview && (
          <div className="vault-manage">
            <button type="button" onClick={() => {
              const it = preview.item;
              setReaderMenu(false);
              setPreview(null);
              void readItem(it, "duplicate");
            }}><CopyPlus size={17} />复制一份</button>
            <button type="button" className="vault-remove" onClick={() => requestRemove(preview.item)}><Trash2 size={17} />删除</button>
          </div>
        )}
      </Modal>

      {/* Unsealed text and files live only in this editing session. */}
      <Modal
        open={!!editor}
        headless={Boolean(vault && editorMode === "text")}
        onClose={requestCloseEditor}
        title={trying ? "试读" : editor?.item ? "编辑私密内容" : editorMode === "attachment" ? "上传附件" : editorMode === "structured" ? "建立清单" : "写一封信"}
        description={!vault ? "解锁后可继续编辑草稿。" : undefined}
        wide
        footer={
          trying ? null : vault || confirmDiscardEditor ? (
            <div className="vault-editor-footer">
              {discrepancy && !writing.reviewing && !confirmDiscardEditor && !validation && !actionError && !busy && !inlineRcptBusy &&
                <CheckGreeting names={discrepancy} onReview={showAudience} />}
              {vault && !confirmDiscardEditor && (validation || actionError) && (
                <p id="vault-editor-error" role="alert">{validation?.message || actionError}</p>
              )}
              {vault && omittedWarning && !validation && !actionError && !confirmDiscardEditor && (
                <p className="text-[var(--color-warm-text)]">{omittedWarning}</p>
              )}
              {confirmDiscardEditor ? (
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <span className="text-xs font-medium text-[#9f2a26]">
                    {pendingReceipt ? "保存结果尚未确认，确定关闭？" : "草稿未保存，确定放弃？"}
                  </span>
                  <div className="flex items-center gap-2">
                    <Button type="button" autoFocus size="sm" variant="secondary" onClick={resumeEditing}>
                      继续编辑
                    </Button>
                    <Button type="button" size="sm" variant="danger" onClick={() => closeEditorForce()}>
                      放弃并关闭
                    </Button>
                  </div>
                </div>
              ) : (
                <div className="vault-save-actions flex flex-wrap items-center justify-end gap-2">
                  {readingFiles > 0 && <span role="status" className="mr-auto text-[13px]">正在读取附件…</span>}
                  <Button type="button" variant={editorMode === "text" ? "ghost" : "secondary"} disabled={busy || inlineRcptBusy} onClick={requestCloseEditor}>
                    取消
                  </Button>
                  {editorMode === "text" && (
                    <button type="button" className="vault-paper-title" onClick={showAudience}
                      disabled={busy || inlineRcptBusy} aria-label={audienceLabel + (writing.reviewing ? "，回到正文" : "，更改封存对象")} title={audienceLabel}>
                      <span className="min-w-0">
                        <bdi>{audience}</bdi>
                        {hint && <bdi dir="ltr" className="text-xs">{hint.short}</bdi>}
                      </span>
                      {writing.reviewing ? <ChevronUp size={14} aria-hidden="true" /> : <ChevronDown size={14} aria-hidden="true" />}
                    </button>
                  )}
                  {editorMode === "text" && (
                    <button type="button" className="letter-try" disabled={busy || inlineRcptBusy || !!pendingReceipt} onClick={startTrial}>试读</button>
                  )}
                  <Button
                    type="submit"
                    form="vault-editor-form"
                    loading={busy}
                    disabled={readingFiles > 0 || inlineRcptBusy || (!pendingReceipt && ownershipMode === "RECIPIENTS" && !activeRecipients.length)}
                  >
                    {pendingReceipt ? (busy ? "核对中" : "核对保存") : busy ? "保存中" : "加密保存"}
                  </Button>
                </div>
              )}
            </div>
          ) : (
            <div className="flex justify-end">
              <Button type="button" variant="secondary" onClick={requestCloseEditor}>取消</Button>
            </div>
          )
        }
      >
        {!vault ? (
          <VaultUnlock compact />
        ) : (
          <>
          {trying && (
            <LetterTrial title={title} body={body.replace(/\r\n?/g, "\n")} stationery={editCategory === "letter"}
              self={ownershipMode === "SELF_ONLY"} ids={selected}
              people={recipientsQuery.error ? [] : activeRecipients} hints={hints}
              large={large} onToggle={toggleSize} discrepancy={discrepancy}
              resume={passage => endTrial(passage ?? "body")} review={() => endTrial("audience")} />
          )}
          <form id="vault-editor-form" hidden={trying} ref={formRef} onSubmit={submit} noValidate aria-busy={busy || undefined}
            onFocusCapture={event => {
              lastEditorControl.current = event.target;
              if (writing.reviewing && event.target.matches('[data-editor-field="body"], [data-editor-field="title"]')) writing.clearPause();
            }}
            onKeyDown={event => {
              if (event.defaultPrevented || event.nativeEvent.isComposing || event.keyCode === 229) return;
              if (event.key === "Enter" && event.target instanceof HTMLInputElement && ["text", "search", "number", "url", "email"].includes(event.target.type)) {
                // Enter after naming a letter is a return to writing, not consent to save.
                event.preventDefault();
                if (event.target.dataset.editorField === "title") writing.body.current?.focus();
              }
              if (writing.reviewing && event.key === "Escape" && !confirmDiscardEditor && !busy && !inlineRcptBusy) {
                event.preventDefault();
                writing.resume();
              }
            }}
            onChange={() => { if (validation) setValidation(null); }}>
            <fieldset className="vault-editor-fields" data-mode={editorMode} data-large={large} disabled={busy || confirmDiscardEditor || trying}>
            <WritingPaper title={title} onTitle={setTitle} invalid={validation?.field}
              text={editorMode === "text" ? {
                message: body, letter: editCategory === "letter", field: writing.body,
                onChange: value => { setHasTextDraft(true); setBody(value); },
              } : undefined} />
            <div className="vault-editor-tools">
              <select className="input" aria-label="分类" disabled={readingFiles > 0} value={editCategory}
                onChange={(e) => handleCategoryChange(e.target.value as VaultCategory)}>
                {Object.entries(categories).map(([key, value]) => (
                  <option key={key} value={key}>{value.label}</option>
                ))}
              </select>
              <div className="ag-switcher" role="group" aria-label="内容形式">
                {([
                  { key: "text", label: "文字" },
                  { key: "structured", label: "清单" },
                  { key: "attachment", label: "附件" },
                ] as const).map((m) => (
                  <button
                    key={m.key}
                    type="button"
                    disabled={readingFiles > 0}
                    aria-pressed={editorMode === m.key}
                    onClick={() => switchEditorMode(m.key)}
                    className="aria-pressed:bg-[var(--paper-sheet)] aria-pressed:font-medium aria-pressed:text-[var(--color-ink)] aria-pressed:shadow-xs"
                  >
                    {m.label}
                  </button>
                ))}
              </div>
            </div>

            {editorMode === "attachment" ? (
              <div className="vault-attachments">
                <label className="vault-file-picker" aria-busy={readingFiles > 0 || undefined}>
                  <span aria-hidden="true">{readingFiles ? <LoaderCircle size={19} className="animate-spin" /> : <Upload size={19} />}</span>
                  <span>
                    <strong>{readingFiles ? `正在读取 ${readingFiles} 个文件…` : "选择图片、PDF 或文档"}</strong>
                    <small>{attachmentFiles.length ? `已选 ${attachmentFiles.length} / ${MAX_ATTACHMENT_COUNT} 个` : `最多 ${MAX_ATTACHMENT_COUNT} 个`} · {formatBytes(attachmentBytes)} / {formatBytes(attachmentLimit)}</small>
                  </span>
                  <input
                    type="file"
                    data-editor-field="files"
                    aria-invalid={validation?.field === "files" || undefined}
                    disabled={readingFiles > 0}
                    multiple
                    accept="image/*,.pdf,.txt,.md,.doc,.docx,.xls,.xlsx,.csv"
                    className="sr-only"
                    onChange={(e) => {
                      void handleAttachmentUpload(e.target.files);
                      e.target.value = "";
                    }}
                  />
                </label>

                {attachmentBytes > attachmentLimit && (
                  <Notice tone="amber">附件已超出当前上限，请分开保存。</Notice>
                )}

                {attachmentFiles.length > 0 && (
                  <div className="space-y-2">
                    {attachmentFiles.map((f) => (
                      <div key={f.id} className="vault-file-row">
                        <div className="flex min-w-0 items-center gap-2.5">
                          <Paperclip size={14} className="shrink-0 text-[#4a4e5c]" />
                          <div className="min-w-0">
                            <div className="font-medium text-[#14161f] [overflow-wrap:anywhere]">{f.name}</div>
                            <div className="text-[11px] text-[#646875]">{formatBytes(f.size)}</div>
                          </div>
                        </div>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="shrink-0 text-[#9f2a26]"
                          title={`移除 ${f.name}`}
                          onClick={() => { setValidation(null); setActionError(""); setAttachmentFiles((prev) => prev.filter((item) => item.id !== f.id)); }}
                        >
                          <Trash2 size={13} />移除
                        </Button>
                      </div>
                    ))}
                  </div>
                )}

                <Field label="附言（可选）">
                  <textarea
                    className="input font-serif-cn min-h-24 bg-[#fffefb] leading-7"
                    value={attachmentNotes}
                    onChange={(e) => setAuthoredNote(e.target.value)}
                    placeholder="用途或注意事项"
                  />
                </Field>
              </div>
            ) : editorMode === "structured" ? (
              <StructuredLegacyEditor
                category={editCategory}
                value={structuredPayload}
                onChange={(next) => { setHasChecklistDraft(true); setStructuredPayload(next); }}
              />
            ) : null}

            <FieldGroup label="留给谁" className="letter-delivery">
              <div className="vault-delivery-choices">
                {([
                  {
                    mode: "SELF_ONLY" as const,
                    title: "仅自己封存",
                    desc: "不会发出",
                  },
                  {
                    mode: "RECIPIENTS" as const,
                    title: "指定亲友或本机伴侣",
                    desc: "触发后交给所选对象",
                  },
                ]).map((opt) => {
                  const activeOpt = ownershipMode === opt.mode;
                  return (
                    <button
                      key={opt.mode}
                      type="button"
                      aria-pressed={activeOpt}
                      onClick={() => { setValidation(null); setOwnershipMode(opt.mode); }}
                      className={cx(
                        "flex items-start justify-between gap-3 rounded-[10px] border px-3.5 py-3 text-left transition",
                        activeOpt
                          ? "border-[#1e5f42]/35 bg-[#edf6f1]/70 text-[#14161f] shadow-[0_2px_10px_-6px_rgba(30,95,66,0.35)]"
                          : "border-[rgba(20,22,31,0.1)] bg-[#f9f6f0]/75 text-[#646875] hover:border-[rgba(20,22,31,0.22)] hover:bg-[#fffefb] hover:text-[#14161f]",
                      )}
                    >
                      <div className="min-w-0">
                        <div className="text-[13px] font-medium text-[#14161f]">{opt.title}</div>
                        <div className="mt-0.5 text-[11.5px] leading-4 text-[#646875]">{opt.desc}</div>
                      </div>
                      <span
                        aria-hidden="true"
                        className={cx(
                          "mt-0.5 flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded-full transition",
                          activeOpt ? "text-[#1e5f42]" : "border border-[rgba(20,22,31,0.2)] bg-[#fffefb]",
                        )}
                      >
                        {activeOpt && <CheckCircle2 size={16} />}
                      </span>
                    </button>
                  );
                })}
              </div>
            </FieldGroup>

            {ownershipMode === "RECIPIENTS" && (
              <FieldGroup label={selectedRecipients.length ? `已选 ${selectedRecipients.length} 位接收人` : "选择接收人"} required>
                <div className="space-y-2.5 rounded-[10px] bg-[#f7f4ee] p-3">
                  <VaultRecipientChoices key={audienceVisit} people={activeRecipients} hints={hints} selected={selected}
                    invalid={validation?.field === "recipient"}
                    onChange={ids => { setValidation(null); setSelected(ids); }} />

                  {!inlineRcptOpen ? (
                    <button
                      type="button"
                      onClick={() => { setValidation(null); setInlineRcptOpen(true); }}
                      className="inline-flex min-h-11 items-center gap-1.5 text-[13px] font-medium text-[#4a4e5c] hover:text-[#14161f] sm:min-h-9"
                    >
                      <Plus size={13} />添加接收人
                    </button>
                  ) : (
                    <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-center">
                      <input
                        className="input"
                        ref={inlineNameInput}
                        data-editor-field="recipient-name"
                        aria-label="接收人称呼"
                        readOnly={inlineRcptBusy}
                        aria-invalid={inlineNameError ? true : undefined}
                        aria-describedby={inlineNameError ? "inline-name-error" : undefined}
                        value={inlineRcptLabel}
                        onChange={(e) => { setInlineRcptLabel(e.target.value); setInlineNameError(""); }}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                            e.preventDefault();
                            void createInlineRecipient();
                          }
                        }}
                        placeholder="称呼"
                      />
                      <input
                        className="input"
                        type="email"
                        aria-label="接收邮箱"
                        data-editor-field="recipient-email"
                        aria-invalid={validation?.field === "recipient-email" || undefined}
                        readOnly={inlineRcptBusy}
                        value={inlineRcptEmail}
                        onChange={(e) => setInlineRcptEmail(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                            e.preventDefault();
                            void createInlineRecipient();
                          }
                        }}
                        placeholder="接收邮箱"
                      />
                      <div className="flex items-center gap-1.5">
                        <Button type="button" size="md" loading={inlineRcptBusy} disabled={busy} onClick={() => void createInlineRecipient()}>
                          添加
                        </Button>
                        <Button type="button" size="md" variant="ghost" disabled={inlineRcptBusy} onClick={resetInlineRecipient}>
                          取消
                        </Button>
                      </div>
                      {inlineNameError && <p id="inline-name-error" role="alert" className="text-xs leading-5 text-[var(--color-danger)] sm:col-span-3">{inlineNameError}</p>}
                    </div>
                  )}
                </div>
              </FieldGroup>
            )}

            {ownershipMode === "RECIPIENTS" && (
              <div role="status" className="space-y-1 break-words text-xs leading-5">
                {selectedRecipients.length > 0 ? (
                  <span className="block text-[13px] text-[var(--color-ink-secondary)] [overflow-wrap:anywhere]">触发后交给 {selectedRecipients.map((person, index) => (
                    <span key={person.id} className={needsDetails ? "mt-1 block" : undefined}>
                      {!needsDetails && index > 0 && "、"}<bdi>{person.label}</bdi>
                      {hints.has(person.id) && <ContactAddress className="block text-[var(--color-ink-muted)]" value={hints.get(person.id)!.detail} />}
                    </span>
                  ))}</span>
                ) : activeRecipients.length > 0 && validation?.field !== "recipient" && (
                  <p className="text-[#8c4516]">请至少选择一位接收人。</p>
                )}
                {needsCard && <p className="text-[#8c4516]">加密保存后，请点击「纸卡待保存」，将纸卡当面交给对方。</p>}
              </div>
            )}
            {writing.reviewing && <button type="button" className="vault-resume" disabled={busy || inlineRcptBusy} onClick={writing.resume}>
              <ChevronUp size={15} aria-hidden="true" />回到正文
            </button>}
            <button type="button" onClick={handleNavigateToPublicLegacy} className="vault-to-public">
              <Globe size={14} />去写公开遗言 →
            </button>
            </fieldset>
          </form>
          </>
        )}
      </Modal>

      <Modal
        open={Boolean(pendingAction && !vault)}
        onClose={() => setPendingAction(null)}
        title="解锁信匣"
        description={
          pendingAction
            ? `开启后将自动${pendingAction.kind === "preview" ? "阅读" : pendingAction.kind === "edit" ? "编辑" : "复制"}「${pendingAction.item.title_label}」`
            : undefined
        }
      >
        <VaultUnlock compact />
      </Modal>

      <Modal open={!!deleteTarget} onClose={closeDeleteModal} title={deleteConflict ? "内容已更新" : "确认删除这条内容？"}>
        <div className="space-y-4">
          <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4A4E5A)]">
            {deleteConflict
              ? "未删除。请先刷新列表，核对最新内容后再决定。"
              : `删除「${deleteTarget?.title_label}」无法恢复，未发出的关联任务将取消。`}
          </p>
          {actionError && <Notice tone="red">{actionError}</Notice>}
          <div className="flex justify-end gap-2">
            <Button variant="secondary" disabled={busy} onClick={closeDeleteModal}>取消</Button>
            {deleteConflict ? (
              <Button variant="primary" onClick={() => { closeDeleteModal(); itemsQuery.reload(); }}>刷新列表</Button>
            ) : (
              <Button variant="danger" loading={busy} onClick={remove}><Trash2 size={14} />确认删除</Button>
            )}
          </div>
        </div>
      </Modal>
    </div>
  );
}
