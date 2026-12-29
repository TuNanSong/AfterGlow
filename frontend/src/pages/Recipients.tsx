import { ContactAddress } from "../components/ContactAddress";
import { PracticeLink } from "../components/PracticeLink";
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { recipientHints } from "../lib/recipientIdentity";
import { recipientLabelError } from "../lib/recipientLabel";
import { paperQRDataURL } from "../lib/paperQR";
import { MailCheck, Plus } from "lucide-react";
import { usePageDraft } from "../lib/navigationGuard";
import { useHandoffForm } from "../lib/useHandoffForm";
import { DRILL_PATH } from "../lib/handoff";
import { api } from "../lib/api";
import { recordPaperSaved } from "../lib/paperReceipt";
import { splitKeyLines } from "../lib/pdf";
import { errorMessage, useAsyncData } from "../lib/utils";
import type { Recipient, VaultSummary } from "../types";
import { listVault, ownerEnvelope } from "../lib/vaultRead";
import {
  computeClaimKeyID, computePublicKeyFingerprint, createSignedBundle, decodeBase64URL,
  decryptOwnerItemPayload, encodePaperKey, encryptItemPayload, lenPrefix, randomBytes, randomUUID,
  unwrapKeyWithKEK, utf8, utf8Decode, wrapDEKForOwner, wrapKeyWithKEK,
} from "../crypto";
import type { KeyWrapEnvelope, SignedBundle } from "../crypto";
import { useAuth } from "../components/AuthContext";
import { BrandLockup } from "../components/Brand";
import { RecipientDirectory } from "./RecipientDirectory";
import { VaultUnlock } from "../components/VaultUnlock";
import { EmergencyCardModal } from "../components/EmergencyCard";
import type { EmergencyCardData } from "../components/EmergencyCard";
import { Button, Disclosure, ErrorState, Field, FieldGroup, Loading, Modal, Notice, PageHeader, SecretDisplay } from "../components/ui";
import { useToast } from "../components/Toast";

const claimOwnerAAD = () => lenPrefix(utf8("afterglow-claim-key-owner-v1"));
const SAMPLE_CLAIM_KEY = "AGCK1-7K3M9-P2V8Q-4X6N2-W9R5T-8H3J6-M4C7B-2F9D5-K6L8P-3Q7V4-N2X9W-R5T8H";

export default function Recipients() {
  const { profile, vault } = useAuth();
  const { toast } = useToast();
  const { data, loading, error, reload } = useAsyncData(signal => api<Recipient[]>("/api/v1/recipients?handoff=1", { signal }));
  const [addOpen, setAddOpen] = useHandoffForm("person");
  const [recipientKind, setRecipientKind] = useState<"HUMAN" | "AGENT">("HUMAN");
  const [label, setLabel] = useState("");
  const [labelError, setLabelError] = useState("");
  const labelInput = useRef<HTMLInputElement>(null);
  const [email, setEmail] = useState("");
  const [card, setCard] = useState<EmergencyCardData | null>(null);
  const [agentSecretModal, setAgentSecretModal] = useState<{ recipient: Recipient; claimPaper: string } | null>(null);
  const [pendingAction, setPendingAction] = useState<{ kind: "reprint" | "agentKey"; recipient: Recipient } | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<Recipient | null>(null);
  // A full inventory is only needed when reviewing the impact of removal.
  const itemsQuery = useAsyncData(listVault, [revokeTarget?.id], Boolean(revokeTarget));
  const [deleteSoloOnRevoke, setDeleteSoloOnRevoke] = useState(false);
  const [sampleQR, setSampleQR] = useState("");
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");

  usePageDraft(busy ? "saving" : addOpen && Boolean(label || email) && "contact");
  const needsSample = Boolean(data && !data.some(item => item.status === "ACTIVE"));
  useEffect(() => {
    if (!needsSample) return;
    let alive = true;
    paperQRDataURL(SAMPLE_CLAIM_KEY)
      .then((url) => { if (alive) setSampleQR(url); })
      .catch(() => { if (alive) setSampleQR(""); });
    return () => { alive = false; };
  }, [needsSample]);

  const active = data?.filter((item) => item.status === "ACTIVE") ?? [];
  const hints = recipientHints(active);
  const hasCompanion = active.some(person => person.recipient_kind === "AGENT");
  const hasFamily = active.some(person => person.recipient_kind !== "AGENT");
  const affectedItems = revokeTarget
    ? (itemsQuery.data ?? []).filter((item) => item.grants.some((grant) => grant.recipient_id === revokeTarget.id))
    : [];
  const sharedAffectedItems = affectedItems.filter((item) =>
    item.grants.some((grant) => grant.recipient_id !== revokeTarget?.id && active.some((r) => r.id === grant.recipient_id)),
  );
  const soloAffectedItems = affectedItems.filter((item) =>
    !item.grants.some((grant) => grant.recipient_id !== revokeTarget?.id && active.some((r) => r.id === grant.recipient_id)),
  );

  async function fingerprint() {
    return profile ? computePublicKeyFingerprint(decodeBase64URL(profile.owner_sign_pub_b64url)) : "";
  }

  async function createRecipient(event: React.FormEvent) {
    event.preventDefault();
    if (!vault || !profile || busy) return;
    setActionError("");
    const recipientLabel = label.trim();
    const error = recipientLabelError(recipientLabel);
    if (error) {
      setLabelError(error);
      labelInput.current?.focus();
      return;
    }
    setLabelError("");
    setBusy(true);
    const claimKey = randomBytes(32);
    try {
      const claimPaper = encodePaperKey("AGCK1", claimKey);
      const claimKeyID = await computeClaimKeyID(claimKey);
      const wrapped = await wrapKeyWithKEK(vault.kek, claimKey, claimOwnerAAD());
      const result = await api<{ id: string; recipient_kind?: "HUMAN" | "AGENT"; claim_key_id: string }>("/api/v1/recipients", {
        method: "POST",
        body: JSON.stringify({
          id: randomUUID(),
          label: recipientLabel,
          email: email.trim(),
          recipient_kind: recipientKind,
          claim_key_id: claimKeyID,
          wrapped_claim_key_owner_json: JSON.stringify(wrapped),
        }),
      });
      const resolvedKind = result.recipient_kind ?? recipientKind;
      const recipient: Recipient = {
        id: result.id,
        label: recipientLabel,
        email: email.trim() || `agent-${result.id}@agent.afterglow.internal`,
        recipient_kind: resolvedKind,
        claim_key_id: claimKeyID,
        wrapped_claim_key_owner_json: JSON.stringify(wrapped),
        card_printed_utc: "",
        decryptor_verified_utc: "",
        status: "ACTIVE",
        created_utc: "",
        updated_utc: "",
      };
      setAddOpen(false);
      setLabel("");
      setEmail("");
      setRecipientKind("HUMAN");
      if (resolvedKind === "AGENT") {
        setAgentSecretModal({ recipient, claimPaper });
      } else {
        setCard({ recipient, claimPaper, ownerPub: profile.owner_sign_pub_b64url, fingerprint: await fingerprint() });
      }
      reload();
    } catch (reason) {
      setActionError(errorMessage(reason));
    } finally {
      claimKey.fill(0);
      setBusy(false);
    }
  }

  async function showAgentKey(recipient: Recipient) {
    if (!vault || !profile) {
      setPendingAction({ kind: "agentKey", recipient });
      return;
    }
    setActionError("");
    let claimKey: Uint8Array | null = null;
    try {
      const envelope = JSON.parse(recipient.wrapped_claim_key_owner_json) as KeyWrapEnvelope;
      claimKey = await unwrapKeyWithKEK(vault.kek, envelope, claimOwnerAAD());
      setAgentSecretModal({ recipient, claimPaper: encodePaperKey("AGCK1", claimKey) });
    } catch {
      setActionError("无法解开该接收人的密钥，请确认信匣主密码");
    } finally {
      claimKey?.fill(0);
    }
  }

  async function reprint(recipient: Recipient) {
    if (!vault || !profile) {
      setPendingAction({ kind: "reprint", recipient });
      return;
    }
    setActionError("");
    let claimKey: Uint8Array | null = null;
    try {
      const envelope = JSON.parse(recipient.wrapped_claim_key_owner_json) as KeyWrapEnvelope;
      claimKey = await unwrapKeyWithKEK(vault.kek, envelope, claimOwnerAAD());
      setCard({ recipient, claimPaper: encodePaperKey("AGCK1", claimKey), ownerPub: profile.owner_sign_pub_b64url, fingerprint: await fingerprint() });
    } catch {
      setActionError("无法解开该接收人的密钥，请确认信匣主密码");
    } finally {
      claimKey?.fill(0);
    }
  }

  useEffect(() => {
    if (!vault || !profile || !pendingAction) return;
    const next = pendingAction;
    setPendingAction(null);
    if (next.kind === "reprint") void reprint(next.recipient);
    else if (next.kind === "agentKey") void showAgentKey(next.recipient);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [vault, profile, pendingAction]);

  async function revoke() {
    if (!revokeTarget || busy || !itemsQuery.data || itemsQuery.loading || itemsQuery.error) return;
    setBusy(true);
    setActionError("");
    try {
      const [latestItems, latestRecipients] = await Promise.all([
        listVault(),
        api<Recipient[]>("/api/v1/recipients"),
      ]);
      const latestActive = latestRecipients.filter((r) => r.status === "ACTIVE");
      const freshAffected = latestItems.filter((item) => item.grants.some((grant) => grant.recipient_id === revokeTarget.id));
      const freshShared = freshAffected.filter((item) =>
        item.grants.some((grant) => grant.recipient_id !== revokeTarget.id && latestActive.some((r) => r.id === grant.recipient_id)),
      );
      const freshSolo = freshAffected.filter((item) =>
        !item.grants.some((grant) => grant.recipient_id !== revokeTarget.id && latestActive.some((r) => r.id === grant.recipient_id)),
      );

      // The checkboxes describe the versions the owner actually reviewed.
      // A new or edited letter is never silently folded into a bulk removal.
      const changed = (reviewed: VaultSummary[], latest: VaultSummary[]) => {
        const versions = new Map(reviewed.map(item => [item.id, item.item_version]));
        return versions.size !== latest.length || latest.some(item => versions.get(item.id) !== item.item_version);
      };
      if (changed(soloAffectedItems, freshSolo) || changed(sharedAffectedItems, freshShared)) {
        throw new Error("关联内容有变化，请核对更新后的清单再决定。");
      }
      const needVaultForRevoke = freshShared.length > 0 || (freshSolo.length > 0 && !deleteSoloOnRevoke);
      if (needVaultForRevoke && !vault) {
        throw new Error("重封装关联留存需要先解锁私密信匣，以确保你的原件安全保留");
      }

      if (freshShared.length > 0 && vault) {
        for (const item of freshShared) {
          const remainingIDs = item.grants
            .map((g) => g.recipient_id)
            .filter((rid) => rid !== revokeTarget.id && latestActive.some((r) => r.id === rid));
          const envelope = await ownerEnvelope(item);
          const plaintextBytes = await decryptOwnerItemPayload(vault.kek, item.id, item.item_version, envelope.wrapped_dek_owner, envelope.payload);
          const dek = randomBytes(32);
          const payloadNonce = randomBytes(12);
          try {
            const plaintextStr = utf8Decode(plaintextBytes);
            const nextVersion = item.item_version + 1;
            const releaseID = randomUUID();
            const createdAt = new Date();
            const grants: SignedBundle[] = [];
            let wrappedDEKOwner: KeyWrapEnvelope | null = null;
            for (const rid of remainingIDs) {
              const recipient = latestActive.find((r) => r.id === rid);
              if (!recipient) continue;
              const envelope = JSON.parse(recipient.wrapped_claim_key_owner_json) as KeyWrapEnvelope;
              const claimKey = await unwrapKeyWithKEK(vault.kek, envelope, claimOwnerAAD());
              try {
                const created = await createSignedBundle({
                  bundleID: randomUUID(), releaseID, isDrill: false, itemID: item.id, itemVersion: nextVersion,
                  createdAt, recipientID: recipient.id, recipientLabel: recipient.label,
                  ownerSeed: vault.ownerSeed, ownerSignPublicKey: vault.ownerPublicKey,
                  claimKey, plaintext: plaintextStr, includeOwnerWrap: !wrappedDEKOwner, ownerVaultKEK: vault.kek,
                  dek, payloadNonce,
                });
                grants.push(created.signedBundle);
                if (created.wrappedDEKOwner) wrappedDEKOwner = created.wrappedDEKOwner;
              } finally {
                claimKey.fill(0);
              }
            }
            if (!wrappedDEKOwner || grants.length === 0) throw new Error(`条目「${item.title_label}」更新失败`);
            await api(`/api/v1/vault/items/${item.id}`, {
              method: "PUT",
              body: JSON.stringify({
                id: item.id, category: item.category, title_label: item.title_label,
                item_version: nextVersion, wrapped_dek_owner: wrappedDEKOwner,
                payload: grants[0].manifest.payload, grants,
              }),
            });
          } finally {
            plaintextBytes.fill(0);
            dek.fill(0);
          }
        }
      }
      if (!deleteSoloOnRevoke && vault) {
        for (const soloItem of freshSolo) {
          const envelope = await ownerEnvelope(soloItem);
          const plaintextBytes = await decryptOwnerItemPayload(vault.kek, soloItem.id, soloItem.item_version, envelope.wrapped_dek_owner, envelope.payload);
          const dek = randomBytes(32);
          const payloadNonce = randomBytes(12);
          try {
            const plaintextStr = utf8Decode(plaintextBytes);
            const nextVersion = soloItem.item_version + 1;
            const payload = await encryptItemPayload(dek, soloItem.id, nextVersion, plaintextStr, undefined, payloadNonce);
            const wrappedDEKOwner = await wrapDEKForOwner(vault.kek, soloItem.id, nextVersion, dek);
            await api(`/api/v1/vault/items/${soloItem.id}`, {
              method: "PUT",
              body: JSON.stringify({
                id: soloItem.id,
                category: soloItem.category,
                title_label: soloItem.title_label,
                ownership_mode: "SELF_ONLY",
                item_version: nextVersion,
                wrapped_dek_owner: wrappedDEKOwner,
                payload,
                grants: [],
              }),
            });
          } finally {
            plaintextBytes.fill(0);
            dek.fill(0);
          }
        }
      }
      const removeOriginals = deleteSoloOnRevoke && freshSolo.length > 0;
      const outcome = await api<{ revoked: boolean; solo_deleted?: number }>(`/api/v1/recipients/${encodeURIComponent(revokeTarget.id)}`, {
        method: "DELETE",
        body: removeOriginals ? JSON.stringify({
          delete_solo_items: freshSolo.map(item => ({ id: item.id, item_version: item.item_version })),
        }) : undefined,
      });
      if (!outcome.revoked || (removeOriginals && outcome.solo_deleted !== freshSolo.length)) {
        throw new Error("未能确认移除结果，请先刷新收信人和信匣。");
      }
      toast(freshSolo.length
        ? removeOriginals ? `已移除 ${revokeTarget.label}，已删除 ${freshSolo.length} 条专属原件` :
          `已移除 ${revokeTarget.label}，${freshSolo.length} 条原件已转为「仅自己」`
        : `已移除 ${revokeTarget.label}`);
      setRevokeTarget(null);
      setDeleteSoloOnRevoke(false);
      reload();
      itemsQuery.setData(null);
    } catch (reason) {
      setDeleteSoloOnRevoke(false);
      reload();
      itemsQuery.reload();
      setActionError(errorMessage(reason));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="page-enter space-y-6">
      <PageHeader
        title={hasCompanion ? hasFamily ? "亲友与伴侣" : "本机伴侣" : "亲友与纸卡"}
        actions={
          active.length > 0 ? (
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
              {hasFamily && <Link className="hidden min-h-11 sm:inline-flex items-center text-[13px] font-medium text-[var(--color-warm-text)] hover:underline" to={DRILL_PATH}>亲友演练</Link>}
              <Button size="md" onClick={() => { setActionError(""); setRecipientKind("HUMAN"); setAddOpen(true); }}>
                <Plus size={15} />添加接收人
              </Button>
            </div>
          ) : undefined
        }
      />

      {actionError && <ErrorState message={actionError} />}

      {loading && !data ? (
        <Loading />
      ) : error ? (
        <ErrorState message={error} retry={reload} />
      ) : active.length === 0 ? (
        /* Physical Emergency Paper Card Showcase Spread */
        <section className="people-intro grid items-center gap-6 lg:grid-cols-[1.05fr_0.95fr]">
          <div className="min-w-0 space-y-5">
            <div>
              <h2 className="font-serif-cn mt-2 text-[22px] font-medium leading-snug text-[#14161f]">
                这封信，留给谁？
              </h2>
              <p className="mt-2.5 text-[13.5px] leading-6 text-[#4a4e5c]">
                每人一张纸卡，请和密文分开保管。
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-3">
              <Button size="md" onClick={() => { setActionError(""); setRecipientKind("HUMAN"); setAddOpen(true); }}>
                <Plus size={15} />添加接收人
              </Button>
            </div>

            <PracticeLink className="inline-flex min-h-11 items-center text-[13px] text-[#8c4516] underline underline-offset-4">试收一封样信</PracticeLink>
          </div>

          {/* Authentic Physical Paper Card Specimen matching EmergencyCard PDF */}
          <div className="people-specimen min-w-0 sm:p-7">
            <div className="card-hero mx-auto w-full max-w-[380px] p-4 text-[#14161f] sm:p-5">
              <div className="flex items-center justify-between pb-1">
                <BrandLockup size="sm" />
                <span className="rounded-[4px] bg-[#f2ede4] px-2 py-0.5 text-[11px] text-[#4a4e5c]">
                  样卡
                </span>
              </div>

              <div className="mt-4">
                <div className="font-serif-cn text-[17px] font-medium text-[#14161f]">
                  数字遗产访问密钥
                </div>
                <div className="mt-1 text-xs text-[#646875]">
                  接收人：最信任的亲友
                </div>
              </div>

              <div className="people-specimen-key mt-4 flex items-center gap-3.5 rounded-[8px] bg-[var(--paper)] p-3">
                <div className="flex size-20 shrink-0 items-center justify-center rounded-[5px] bg-white sm:size-24">
                  {sampleQR ? (
                    <img src={sampleQR} alt="示例离线二维码" className="h-full w-full object-contain [image-rendering:pixelated]" />
                  ) : (
                    <span className="text-[11px] text-[#646875]">QR</span>
                  )}
                </div>
                <div className="min-w-0 w-full flex-1">
                  <div className="text-xs text-[#555965]">离线访问密钥</div>
                  <div className="mono mt-1 space-y-0.5 text-xs font-medium leading-5 text-[#14161f]">
                    {splitKeyLines(SAMPLE_CLAIM_KEY).map((line) => (
                      <div key={line} className="[overflow-wrap:anywhere]">{line}</div>
                    ))}
                  </div>
                </div>
              </div>

              <div className="mt-4 flex items-center justify-between text-[11px] text-[#646875]">
                <span>需另备密文和离线工具</span>
                <span className="mono">A4 PDF</span>
              </div>
            </div>
            <div className="mt-3 text-center text-[12px] text-[#646875]">
              示例密钥无效
            </div>
          </div>
        </section>
      ) : (
        <div className="space-y-5">
          <RecipientDirectory
            key={active.length}
            people={active}
            hints={hints}
            onPaper={recipient => void reprint(recipient)}
            onDeviceKey={recipient => void showAgentKey(recipient)}
            onRemove={recipient => { itemsQuery.setData(null); setRevokeTarget(recipient); setDeleteSoloOnRevoke(false); setActionError(""); }}
          />

          {hasFamily && <Link className="inline-flex min-h-11 items-center gap-2 text-sm text-[var(--color-warm-text)] sm:hidden" to={DRILL_PATH}>
            <MailCheck size={16} aria-hidden="true" />亲友演练
          </Link>}
          <Disclosure summary={hasCompanion ? "如何保管纸卡和本机密钥？" : "如何保管纸卡？"} className="ag-guide">
            <p>导出后，请当面或通过可信渠道把纸卡交给本人，再用演练暗号核对。更换纸卡或邮箱后需重新演练。</p>
            <p>纸卡不能登录。持卡人拿到对应密文就能解密，请分开保管。</p>
            {hasCompanion && <p>本机密钥只保存在你自己的设备上，不要发送给亲友。</p>}
          </Disclosure>
        </div>
      )}

      <Modal
        open={Boolean(pendingAction && !vault)}
        onClose={() => setPendingAction(null)}
        title="开启私密信匣以继续"
        description={pendingAction && <>开启后将立即为「<bdi>{pendingAction.recipient.label}</bdi>」处理密钥
          {hints.has(pendingAction.recipient.id) && <ContactAddress className="block" value={hints.get(pendingAction.recipient.id)!.detail} />}</>}
      >
        <VaultUnlock compact />
      </Modal>

      <Modal open={addOpen} onClose={() => { if (!busy) { setLabelError(""); setAddOpen(false); } }} title="添加接收人">
        {!vault ? (
          <div className="space-y-3">
            <p className="text-xs leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">解锁后可生成纸卡。</p>
            <VaultUnlock compact />
          </div>
        ) : (
          <form onSubmit={createRecipient} className="space-y-4">
            <FieldGroup label="接收人类型">
              <div className="grid grid-cols-2 gap-2.5">
                <button
                  type="button"
                  aria-pressed={recipientKind === "HUMAN"}
                  onClick={() => setRecipientKind("HUMAN")}
                  className={`rounded-[8px] border px-3.5 py-3 text-left text-xs transition ${
                    recipientKind === "HUMAN"
                      ? "border-[var(--color-ink,#14161f)] bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink,#14161f)]"
                      : "border-[var(--color-border,rgba(20,22,31,0.11))] bg-white text-[var(--color-ink-secondary,#4a4e5c)]"
                  }`}
                >
                  <div className="font-semibold">亲友</div>
                  <div className="mt-0.5 text-[11px] opacity-80">邮件和纸卡</div>
                </button>
                <button
                  type="button"
                  aria-pressed={recipientKind === "AGENT"}
                  onClick={() => setRecipientKind("AGENT")}
                  className={`rounded-[8px] border px-3.5 py-3 text-left text-xs transition ${
                    recipientKind === "AGENT"
                      ? "border-[var(--color-ink,#14161f)] bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink,#14161f)]"
                      : "border-[var(--color-border,rgba(20,22,31,0.11))] bg-white text-[var(--color-ink-secondary,#4a4e5c)]"
                  }`}
                >
                  <div className="font-semibold">本机伴侣</div>
                  <div className="mt-0.5 text-[11px] opacity-80">Mac 归档或清理</div>
                </button>
              </div>
            </FieldGroup>
            <div className="space-y-1.5">
              <Field label="称呼" required>
                <input
                  ref={labelInput}
                  className="input"
                  required
                  aria-invalid={labelError ? true : undefined}
                  aria-describedby={labelError ? "recipient-label-error" : undefined}
                  value={label}
                  onChange={(e) => { setLabel(e.target.value); setLabelError(""); }}
                  placeholder={recipientKind === "AGENT" ? "例如：我的 MacBook" : "例如：伴侣 / 父母 / 好友小陈"}
                  autoFocus
                />
              </Field>
              {labelError && <p id="recipient-label-error" role="alert" className="text-xs leading-5 text-[var(--color-danger)]">{labelError}</p>}
            </div>
            <Field
              label={recipientKind === "AGENT" ? "邮箱（可选）" : "接收邮箱"}
              hint={recipientKind === "AGENT" ? "本机任务不通过邮件交付。" : "将来触发交付时，加密文件包会发送到这个邮箱"}
              required={recipientKind === "HUMAN"}
            >
              <input
                className="input"
                type="email"
                required={recipientKind === "HUMAN"}
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder={recipientKind === "AGENT" ? "可留空" : "family@example.com"}
              />
            </Field>
            {actionError && <Notice tone="red">{actionError}</Notice>}
            <Button type="submit" className="w-full" size="lg" loading={busy}>
              {recipientKind === "AGENT" ? "生成本机密钥" : "生成应急纸卡"}
            </Button>
          </form>
        )}
      </Modal>

      <Modal open={!!revokeTarget} onClose={() => { if (!busy) { setRevokeTarget(null); setDeleteSoloOnRevoke(false); } }} title="确认移除接收人？"
        description={revokeTarget && hints.has(revokeTarget.id) ? <ContactAddress value={hints.get(revokeTarget.id)!.detail} /> : undefined}>
        <div className="space-y-4">
          <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)] [overflow-wrap:anywhere]">
            移除「<bdi>{revokeTarget?.label}</bdi>」后，{revokeTarget?.recipient_kind === "AGENT" ? (
              <>不再向它交付新任务。<strong>已交付或执行中的任务可能无法撤回。</strong></>
            ) : (
              <>待发邮件将取消。<strong>已发或发送中的邮件可能无法撤回。</strong></>
            )}
          </p>
          {itemsQuery.loading && <Loading />}
          {itemsQuery.error && <ErrorState message={itemsQuery.error} retry={itemsQuery.reload} />}
          {!itemsQuery.loading && !itemsQuery.error && affectedItems.length > 0 && (
            <Notice tone="amber" title={`关联到 ${affectedItems.length} 条私密信匣内容`}>
              {sharedAffectedItems.length > 0 && (
                <div>· {sharedAffectedItems.length} 条与其他人共享的内容会自动重新加密并移出该接收人。</div>
              )}
              {soloAffectedItems.length > 0 && (
                <div>
                  · {soloAffectedItems.length} 条专属内容{deleteSoloOnRevoke ? "将从信匣删除" : "将转为「仅自己」"}。
                </div>
              )}
            </Notice>
          )}
          {!itemsQuery.loading && !itemsQuery.error && soloAffectedItems.length > 0 && (
            <label className="flex cursor-pointer items-start gap-2.5 rounded-[8px] border border-[#efc7c5] bg-[#fdf1f0]/70 px-3.5 py-3 text-xs text-[#9f2a26]">
              <input
                type="checkbox"
                className="mt-0.5 h-4 w-4 shrink-0 accent-[#9f2a26]"
                checked={deleteSoloOnRevoke}
                onChange={(e) => setDeleteSoloOnRevoke(e.target.checked)}
                disabled={busy}
              />
              <span>
                <strong>同时删除这 {soloAffectedItems.length} 条专属原件，无法在信匣恢复</strong>
                <span className="mt-0.5 block text-[11.5px] text-[#7a2e2b]">默认保留原件。已导出的归档不受影响。</span>
              </span>
            </label>
          )}
          {deleteSoloOnRevoke && soloAffectedItems.length > 0 && (
            <ul className="max-h-36 list-inside list-disc overflow-y-auto text-sm text-[#9f2a26]">
              {soloAffectedItems.map(item => <li key={item.id} className="break-all">{item.title_label || "未命名"}</li>)}
            </ul>
          )}
          {!itemsQuery.loading && !itemsQuery.error && (sharedAffectedItems.length > 0 || (soloAffectedItems.length > 0 && !deleteSoloOnRevoke)) && !vault && (
            <div className="space-y-2">
              <p className="text-xs text-[#646875]">请先开启信匣，才能为其他人重新加密并保留原件。</p>
              <VaultUnlock compact />
            </div>
          )}
          {actionError && <Notice tone="red">{actionError}</Notice>}
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="secondary" disabled={busy} onClick={() => { setRevokeTarget(null); setDeleteSoloOnRevoke(false); }}>取消</Button>
            <Button
              variant="danger"
              loading={busy}
              disabled={
                itemsQuery.data === null || itemsQuery.loading ||
                Boolean(itemsQuery.error) ||
                ((sharedAffectedItems.length > 0 || (soloAffectedItems.length > 0 && !deleteSoloOnRevoke)) && !vault)
              }
              onClick={revoke}
            >
              {deleteSoloOnRevoke && soloAffectedItems.length > 0 ? `移除并删除 ${soloAffectedItems.length} 条原件` : "确认移除并保留原件"}
            </Button>
          </div>
        </div>
      </Modal>

      <Modal open={agentSecretModal !== null} onClose={() => setAgentSecretModal(null)} title="本机解密密钥" wide>
        {agentSecretModal && (
          <div className="space-y-4">
            <Notice tone="amber" title="仅保存在你自己的设备上">
              请把密钥存入仅自己可读写的文件，再前往{" "}
              <Link
                to="/agents"
                onClick={() => setAgentSecretModal(null)}
                className="font-semibold underline underline-offset-2"
              >
                守望 → Mac 伴侣
              </Link>{" "}
              绑定给「<bdi className="[overflow-wrap:anywhere]">{agentSecretModal.recipient.label}</bdi>」。
            </Notice>
            <SecretDisplay label="专属访问密钥（AGCK1）" value={agentSecretModal.claimPaper} />
            <SecretDisplay
              label="一步写入本机受限权限文件（macOS / Linux）"
              value={`mkdir -p ~/.afterglow && chmod 700 ~/.afterglow\nprintf '%s\\n' '${agentSecretModal.claimPaper}' > ~/.afterglow/agent-claim-key.txt\nchmod 600 ~/.afterglow/agent-claim-key.txt`}
            />
            <div className="flex justify-end gap-2">
              <Button variant="secondary" onClick={() => setAgentSecretModal(null)}>关闭</Button>
            </div>
          </div>
        )}
      </Modal>

      <EmergencyCardModal
        data={card}
        onClose={() => setCard(null)}
        onPrinted={async () => {
          if (!card) return;
          try { await recordPaperSaved(card.recipient); }
          finally { reload(); }
        }}
      />
    </div>
  );
}
