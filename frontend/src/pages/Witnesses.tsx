import { useState } from "react";
import type { FormEvent } from "react";
import { Link } from "react-router-dom";
import { FileDown, LockKeyhole, RefreshCw, UserPlus } from "lucide-react";
import { usePageDraft } from "../lib/navigationGuard";
import { useHandoffForm } from "../lib/useHandoffForm";
import { api } from "../lib/api";
import { downloadPdfBlob, generateWitnessLetterPDF } from "../lib/pdf";
import { errorMessage, formatDate, pulseLabels, pulseTone, randomSecret, useAsyncData } from "../lib/utils";
import type { PulseOverview, Witness } from "../types";
import { useAuth } from "../components/AuthContext";
import { useToast } from "../components/Toast";
import { PeopleCard } from "../components/PeopleCard";
import {
  Button, Disclosure, ErrorState, Field, Loading, Modal, Notice,
  PageHeader, SecretDisplay, StatusDot,
} from "../components/ui";

interface CreateWitnessResponse {
  id: string;
  generated_passphrase?: string;
}

function newWitnessForm() {
  return { displayName: "", email: "", passphrase: `AGWT-${randomSecret(32)}` };
}

export default function Witnesses() {
  const { profile } = useAuth();
  const { toast } = useToast();
  const witnessQuery = useAsyncData(signal => api<Witness[]>("/api/v1/witnesses", { signal }), []);
  const overviewQuery = useAsyncData(signal => api<PulseOverview>("/api/v1/pulse/status", { signal }), []);
  const [createOpen, setCreateOpen] = useHandoffForm("witness");
  const [form, setForm] = useState(newWitnessForm);
  const [createBusy, setCreateBusy] = useState(false);
  const [createError, setCreateError] = useState("");
  const [createdSecret, setCreatedSecret] = useState<{ name: string; email: string; value: string } | null>(null);
  const [pdfBusy, setPdfBusy] = useState(false);
  const [revokeTarget, setRevokeTarget] = useState<Witness | null>(null);
  const [revokeBusy, setRevokeBusy] = useState(false);
  const [revokeError, setRevokeError] = useState("");

  usePageDraft(createdSecret ? "witnessCode" : createBusy ? "saving" :
    createOpen && Boolean(form.displayName || form.email) && "contact");

  const witnesses = witnessQuery.data ?? [];
  const activeWitnesses = witnesses.filter((witness) => witness.status === "ACTIVE");
  const revokedWitnesses = witnesses.filter((witness) => witness.status !== "ACTIVE");
  const overview = overviewQuery.data;
  const pulse = overview?.pulse;
  const activeCount = witnessQuery.data ? activeWitnesses.length : (overview?.active_witness_count ?? 0);
  const quorum = pulse?.required_witness_quorum ?? 0;
  const currentPulseTone = pulse ? pulseTone(pulse.status) : "neutral";
  const showVerificationCounts = Boolean(pulse && (pulse.status === "VERIFICATION" || pulse.status === "OBJECTION_WINDOW"));

  function openCreate() {
    setForm(newWitnessForm());
    setCreateError("");
    setCreateOpen(true);
  }

  async function createWitness(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const displayName = form.displayName.trim();
    const email = form.email.trim();
    const passphrase = form.passphrase.trim();
    if (!displayName || !email) return setCreateError("请填写称呼和邮箱");
    if (passphrase && passphrase.length < 12) return setCreateError("核实码至少需要 12 位");
    setCreateBusy(true);
    setCreateError("");
    try {
      const response = await api<CreateWitnessResponse>("/api/v1/witnesses", {
        method: "POST",
        body: JSON.stringify({ display_name: displayName, email, passphrase }),
      });
      const oneTimeSecret = response.generated_passphrase ?? passphrase;
      if (!oneTimeSecret) throw new Error("未生成核实码，请移除后重试");
      setCreateOpen(false);
      setCreatedSecret({ name: displayName, email, value: oneTimeSecret });
      witnessQuery.reload();
      overviewQuery.reload();
    } catch (reason) {
      setCreateError(errorMessage(reason));
    } finally {
      setCreateBusy(false);
    }
  }

  async function revokeWitness() {
    if (!revokeTarget) return;
    setRevokeBusy(true);
    setRevokeError("");
    try {
      await api<{ revoked: boolean }>(`/api/v1/witnesses/${encodeURIComponent(revokeTarget.id)}`, { method: "DELETE" });
      toast(`已移除见证人「${revokeTarget.display_name}」`);
      setRevokeTarget(null);
      witnessQuery.reload();
      overviewQuery.reload();
    } catch (reason) {
      setRevokeError(errorMessage(reason));
    } finally {
      setRevokeBusy(false);
    }
  }

  async function downloadWitnessPDF() {
    if (!createdSecret || pdfBusy) return;
    setPdfBusy(true);
    try {
      const blob = await generateWitnessLetterPDF({
        witnessName: createdSecret.name,
        witnessEmail: createdSecret.email,
        passphrase: createdSecret.value,
        ownerName: profile?.display_name || "发起人",
        ownerEmail: profile?.email || "",
      });
      const safeName = createdSecret.name.replace(/[\\/:*?"<>|]/g, "_");
      downloadPdfBlob(blob, `AfterGlow-见证人核实函-${safeName}.pdf`);
      toast("请确认核实函已保存");
    } catch (reason) {
      toast(`生成 PDF 失败：${errorMessage(reason)}`, "error");
    } finally {
      setPdfBusy(false);
    }
  }

  return (
    <div className="page-enter space-y-6">
      <PageHeader
        title="亲友见证"
        summary={
          overview && pulse ? (
            <>
              <span className="inline-flex items-center gap-3">
                <span>已设 {activeCount} 位</span>
                <span aria-hidden="true">·</span>
                <span>{quorum === 0 ? "未启用见证" : `需 ${quorum} 人核实`}</span>
              </span>
              <StatusDot tone={currentPulseTone}>{pulseLabels[pulse.status]}</StatusDot>
              {showVerificationCounts && (
                <span>本轮确认 {overview.current_round_confirmed} / 暂停 {overview.current_round_vetoed}</span>
              )}
            </>
          ) : undefined
        }
        actions={
          activeWitnesses.length > 0 ? (
            <Button size="md" onClick={openCreate}><UserPlus size={15} />添加见证人</Button>
          ) : undefined
        }
      />

      {overviewQuery.error && <ErrorState message={overviewQuery.error} retry={overviewQuery.reload} />}

      {pulse && quorum > 0 && activeCount < quorum && (
        <Notice tone="amber">
          还需 {quorum - activeCount} 位见证人。<Link to="/settings?tab=general" className="ag-text-hit underline">调整人数</Link>
        </Notice>
      )}
      {pulse && quorum === 0 && activeCount > 0 && (
        <Notice tone="amber">
          已添加的人暂不参与核实。<Link to="/settings?tab=general" className="ag-text-hit underline">启用见证</Link>
        </Notice>
      )}

      {witnessQuery.loading && !witnessQuery.data ? (
        <Loading />
      ) : witnessQuery.error ? (
        <ErrorState message={witnessQuery.error} retry={witnessQuery.reload} />
      ) : activeWitnesses.length === 0 ? (
        <section className="card p-5 sm:p-6">
          <div className="flex flex-col gap-5 sm:flex-row sm:items-center sm:justify-between">
            <div className="min-w-0 space-y-2">
              <h2 className="font-serif-cn text-[19px] font-semibold">请谁来确认你平安？</h2>
              <p className="max-w-xl text-[13px] leading-6 text-[#4a4e5c]">
                {pulse && quorum === 0 ? <>交付前无人核实。<Link className="ag-text-hit underline" to="/settings?tab=general">启用见证</Link></> : "见证人只负责核实近况，看不到信件。"}
              </p>
            </div>
            <div className="shrink-0">
              <Button variant={pulse && quorum === 0 ? "secondary" : "primary"} size="md" onClick={openCreate}>
                <UserPlus size={15} />添加见证人
              </Button>
            </div>
          </div>
        </section>
      ) : (
        <div className="people-cards gap-3 sm:gap-5">
          {activeWitnesses.map((witness) => {
            const lockedUntil = new Date(witness.locked_until_utc);
            const referenceNow = overview?.server_time_utc ? Date.parse(overview.server_time_utc) : Date.now();
            const locked = witness.locked_until_utc !== "" && !Number.isNaN(lockedUntil.getTime()) && lockedUntil.getTime() > (Number.isFinite(referenceNow) ? referenceNow : Date.now());
            return (
              <PeopleCard
                key={witness.id}
                kind="witness"
                name={witness.display_name}
                status={
                  <>
                    {locked ? (
                      <span className="inline-flex items-center gap-1.5 text-[var(--color-danger)]">
                        <LockKeyhole size={13} aria-hidden="true" />临时锁定
                      </span>
                    ) : !pulse ? (
                      <StatusDot>已添加</StatusDot>
                    ) : quorum === 0 ? (
                      <StatusDot tone="amber">暂不参与核实</StatusDot>
                    ) : (
                      <StatusDot tone="green">有效</StatusDot>
                    )}
                    {locked ? (
                      <time dateTime={witness.locked_until_utc}>锁定至 {formatDate(witness.locked_until_utc)}</time>
                    ) : (
                      <time dateTime={witness.created_utc}>添加于 {formatDate(witness.created_utc, false)}</time>
                    )}
                  </>
                }
                email={witness.email}
                contact={<bdi dir="ltr">{witness.email}</bdi>}
                onRemove={() => { setRevokeTarget(witness); setRevokeError(""); }}
              />
            );
          })}
        </div>
      )}

      <div className="ag-guides">
        {revokedWitnesses.length > 0 && (
          <Disclosure summary={`已移除的历史见证人（${revokedWitnesses.length}）`} className="ag-guide">
            <ul className="space-y-2">
              {revokedWitnesses.map((witness) => (
                <li key={witness.id} className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 text-[13px] [overflow-wrap:anywhere]">
                  <bdi className="min-w-0 font-medium text-[var(--color-ink)]">{witness.display_name}</bdi>
                  <bdi className="min-w-0" dir="ltr">{witness.email}</bdi>
                </li>
              ))}
            </ul>
          </Disclosure>
        )}

        <Disclosure summary="何时通知见证人？" className="ag-guide">
          <p>启用见证后，冷静期结束仍未报平安，系统才会发送核实邮件。若你平安或情况不明，见证人可暂停交付，转入人工复核。</p>
        </Disclosure>
      </div>

      <Modal open={createOpen} onClose={() => { if (!createBusy) setCreateOpen(false); }} title="添加见证人" description="请先征得本人同意。">
        <form onSubmit={createWitness} noValidate className="space-y-4">
          <Field label="称呼" required>
            <input className="input" value={form.displayName} onChange={(event) => setForm((current) => ({ ...current, displayName: event.target.value }))} required maxLength={80} autoComplete="off" placeholder="例如：好友老陈" />
          </Field>
          <Field label="邮箱" required>
            <input className="input" type="email" value={form.email} onChange={(event) => setForm((current) => ({ ...current, email: event.target.value }))} required autoComplete="off" placeholder="witness@example.com" />
          </Field>
          <Disclosure summary="更换核实码（已自动生成）" className="ag-guide">
            <div className="flex items-center gap-2">
              <input
                className="input mono min-w-0 flex-1"
                aria-label="专属核实码"
                value={form.passphrase}
                onChange={(event) => setForm((current) => ({ ...current, passphrase: event.target.value }))}
                minLength={12}
                autoComplete="new-password"
                spellCheck={false}
              />
              <Button type="button" variant="secondary" className="shrink-0" onClick={() => setForm((current) => ({ ...current, passphrase: `AGWT-${randomSecret(32)}` }))}>
                <RefreshCw size={14} />换一个
              </Button>
            </div>
          </Disclosure>
          {createError && <Notice tone="red">{createError}</Notice>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="secondary" disabled={createBusy} onClick={() => setCreateOpen(false)}>取消</Button>
            <Button type="submit" loading={createBusy}>添加见证人</Button>
          </div>
        </form>
      </Modal>

      <Modal open={createdSecret !== null} onClose={() => undefined} dismissible={false} title="保存见证人核实函">
        {createdSecret && (
          <div className="space-y-4">
            <Notice tone="amber">核实码只显示一次，请先下载或抄写。</Notice>
            <SecretDisplay label={`${createdSecret.name} 的核实码`} value={createdSecret.value} />
            <div className="flex flex-wrap gap-2">
              <Button className="flex-1" onClick={() => void downloadWitnessPDF()} loading={pdfBusy}>
                <FileDown size={15} />下载核实函
              </Button>
              <Button variant="secondary" onClick={() => setCreatedSecret(null)}>我已保存</Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={revokeTarget !== null} onClose={() => { if (!revokeBusy) setRevokeTarget(null); }} title="确认移除见证人？">
        {revokeTarget && (
          <div className="space-y-4">
            <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)] [overflow-wrap:anywhere]">移除「<bdi>{revokeTarget.display_name}</bdi>」后，其核实链接与核实码会立即失效。</p>
            {revokeError && <Notice tone="red">{revokeError}</Notice>}
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={revokeBusy} onClick={() => setRevokeTarget(null)}>取消</Button>
              <Button variant="danger" loading={revokeBusy} onClick={revokeWitness}>确认移除</Button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  );
}
