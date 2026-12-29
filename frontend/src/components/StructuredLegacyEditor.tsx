import { useState } from "react";
import { Plus, ShieldAlert, Trash2 } from "lucide-react";
import { randomUUID } from "../crypto";
import type {
  LegacyAction,
  LegacyActionKind,
  LegacyBankAccount,
  LegacyDisposition,
  LegacyExecutorTarget,
  LegacyMediaLocation,
  LegacyMembershipItem,
  LegacyPayload,
  LegacySensitivity,
  VaultCategory,
} from "../types";
import {
  ACTION_KIND_META,
  DISPOSITION_LABELS,
  EXECUTOR_TARGET_LABELS,
  isCategoryForcedHighSecret,
  isExternalAgentCLIAllowed,
  SENSITIVITY_LABELS,
} from "../lib/legacyPayload";
import { Badge, Button, Disclosure, Field, Notice } from "./ui";

const ACTION_KINDS: LegacyActionKind[] = [
  "handover_package",
  "media_export",
  "web_backup_snapshot",
  "local_cleanup",
  "agent_cli_task",
];

function createAction(kind: LegacyActionKind): LegacyAction {
  const baseId = `act-${kind.replace(/_/g, "-")}-${randomUUID().slice(0, 8)}`;
  switch (kind) {
    case "handover_package":
      return {
        id: baseId,
        kind,
        description: "写入本地 0600 权限交接档案",
        params: { output_subdir: "handover", include_sensitive_fields: true },
      };
    case "media_export":
      return {
        id: baseId,
        kind,
        description: "从白名单目录导出照片或资料",
        params: { source_path: "" },
      };
    case "web_backup_snapshot":
      return {
        id: baseId,
        kind,
        description: "抓取公开网页快照归档",
        params: { url: "" },
      };
    case "local_cleanup":
      return {
        id: baseId,
        kind,
        description: "清理白名单内的私密目录或缓存",
        params: { target_path: "" },
      };
    case "agent_cli_task":
      return {
        id: baseId,
        kind,
        priority: 100,
        description: "交给本机预设 Agent CLI 执行的非高敏个性化任务",
        params: { instruction: "", cli_preset: "" },
      };
  }
}

export function StructuredLegacyEditor({
  category,
  value,
  onChange,
}: {
  category: VaultCategory;
  value: LegacyPayload;
  onChange: (next: LegacyPayload) => void;
}) {
  const forcedHighSecret = isCategoryForcedHighSecret(category);
  const effectiveSensitivity: LegacySensitivity = forcedHighSecret ? "HIGH_SECRET_NO_CLOUD_LLM" : value.sensitivity;
  const canUseAgentCLI = isExternalAgentCLIAllowed(category, effectiveSensitivity);
  const sf = value.sensitive_fields ?? {};
  const bankAccounts = sf.bank_accounts ?? [];
  const memberships = sf.memberships ?? [];
  const mediaLocations = sf.media_locations ?? [];
  // A changed category must not hide a previous section that will still be saved.
  const hasText = (row: object) => Object.values(row).some((v) => typeof v === "string" && v.trim());
  const showBanks = category === "asset_finance" || bankAccounts.some(hasText);
  const showMemberships = category === "membership_accounts" || memberships.some(hasText);
  const showMedia = category === "memories_media" || mediaLocations.some(hasText);
  const otherNote = category === "cleanup_directive" ? "general_notes" : "cleanup_notes";
  const retained = [
    showBanks && category !== "asset_finance" && "账户",
    showMemberships && category !== "membership_accounts" && "订阅",
    showMedia && category !== "memories_media" && "资料位置",
    sf[otherNote]?.trim() && (otherNote === "general_notes" ? "备注" : "清理备注"),
  ].filter(Boolean);
  const actions = value.actions ?? [];
  const hasCleanup = value.disposition === "DESTROY" || actions.some((action) => action.kind === "local_cleanup");
  const hasCLI = actions.some((action) => action.kind === "agent_cli_task");
  const [editingActions, setEditingActions] = useState(false);
  const needsReview = editingActions || hasCleanup || actions.some((action) => action.kind !== "handover_package");

  function patch(partial: Partial<LegacyPayload>) {
    onChange({ ...value, ...partial });
  }

  function patchSensitive(partial: Record<string, unknown>) {
    onChange({
      ...value,
      sensitive_fields: { ...sf, ...partial },
    });
  }

  function updateAction(index: number, nextAct: LegacyAction) {
    const next = [...actions];
    next[index] = nextAct;
    patch({ actions: next });
  }

  function removeAction(index: number) {
    setEditingActions(true);
    patch({ actions: actions.filter((_, i) => i !== index) });
  }

  function addAction(kind: LegacyActionKind) {
    setEditingActions(true);
    patch({ actions: [...actions, createAction(kind)] });
  }

  return (
    <div className="space-y-4 sm:space-y-5">
      {effectiveSensitivity === "HIGH_SECRET_NO_CLOUD_LLM" ? (
        <p className="text-[13px] leading-5 text-[#8c4516]">高敏内容仅限本机处理，禁用云端 AI。</p>
      ) : (
        <p className="text-[13px] leading-5 text-[#8c4516]">触发后可读取摘要和动作参数，请勿写入敏感信息。</p>
      )}

      {hasCleanup && (
        <Notice tone="red">包含文件清理。解除安全锁后可能永久删除白名单内的文件，请核对路径。</Notice>
      )}
      {hasCLI && !canUseAgentCLI && (
        <Notice tone="amber">当前分类或权限禁止使用 CLI，保存前请移除此动作。</Notice>
      )}

      {retained.length > 0 && (
        <Notice tone="amber">还会保存其他分类的{retained.join("、")}。请核对下方内容。</Notice>
      )}
      {showBanks && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">资金账户</span>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={() =>
                patchSensitive({
                  bank_accounts: [
                    ...bankAccounts,
                    { institution: "", last4: "", location_note: "", secret_hint: "" } as LegacyBankAccount,
                  ],
                })
              }
            >
              <Plus size={13} />添加账户
            </Button>
          </div>
          {bankAccounts.map((acc, idx) => (
            <div key={idx} className="grid gap-2 rounded-[10px] bg-[#f7f4ee] p-3 sm:p-4 sm:grid-cols-2">
              <input
                className="input"
                value={acc.institution}
                onChange={(e) => {
                  const next = [...bankAccounts];
                  next[idx] = { ...acc, institution: e.target.value };
                  patchSensitive({ bank_accounts: next });
                }}
                aria-label={`第 ${idx + 1} 项银行或机构`}
                placeholder="银行或机构"
              />
              <div className="flex gap-2">
                <input
                  className="input mono flex-1"
                  value={acc.last4}
                  onChange={(e) => {
                    const next = [...bankAccounts];
                    next[idx] = { ...acc, last4: e.target.value };
                    patchSensitive({ bank_accounts: next });
                  }}
                  aria-label={`第 ${idx + 1} 项账号尾号`}
                  placeholder="账号尾号"
                />
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="text-[#9f2a26]"
                  onClick={() => patchSensitive({ bank_accounts: bankAccounts.filter((_, i) => i !== idx) })}
                  aria-label="删除账户"
                >
                  <Trash2 size={14} />
                </Button>
              </div>
              <input
                className="input"
                value={acc.location_note}
                onChange={(e) => {
                  const next = [...bankAccounts];
                  next[idx] = { ...acc, location_note: e.target.value };
                  patchSensitive({ bank_accounts: next });
                }}
                aria-label={`第 ${idx + 1} 项卡片或存折位置`}
                placeholder="卡片或存折位置"
              />
              <input
                className="input"
                value={acc.secret_hint}
                onChange={(e) => {
                  const next = [...bankAccounts];
                  next[idx] = { ...acc, secret_hint: e.target.value };
                  patchSensitive({ bank_accounts: next });
                }}
                aria-label={`第 ${idx + 1} 项交接说明`}
                placeholder="交接说明"
              />
            </div>
          ))}
        </div>
      )}

      {showMemberships && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">账号与订阅</span>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={() =>
                patchSensitive({
                  memberships: [
                    ...memberships,
                    { service: "", account_hint: "", cancel_auto_renew: true, notes: "" } as LegacyMembershipItem,
                  ],
                })
              }
            >
              <Plus size={13} />添加订阅
            </Button>
          </div>
          {memberships.map((m, idx) => (
            <div key={idx} className="space-y-2 rounded-[10px] bg-[#f7f4ee] p-3 sm:p-4">
              <div className="grid gap-2 sm:grid-cols-2">
                <input
                  className="input"
                  value={m.service}
                  onChange={(e) => {
                    const next = [...memberships];
                    next[idx] = { ...m, service: e.target.value };
                    patchSensitive({ memberships: next });
                  }}
                  aria-label={`第 ${idx + 1} 项平台名称`}
                  placeholder="平台名称"
                />
                <div className="flex gap-2">
                  <input
                    className="input flex-1"
                    value={m.account_hint}
                    onChange={(e) => {
                      const next = [...memberships];
                      next[idx] = { ...m, account_hint: e.target.value };
                      patchSensitive({ memberships: next });
                    }}
                    aria-label={`第 ${idx + 1} 项登录账号`}
                    placeholder="登录账号"
                  />
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    className="text-[#9f2a26]"
                    onClick={() => patchSensitive({ memberships: memberships.filter((_, i) => i !== idx) })}
                    aria-label="删除订阅"
                  >
                    <Trash2 size={14} />
                  </Button>
                </div>
              </div>
              <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                <label className="flex min-h-11 shrink-0 cursor-pointer items-center gap-2 text-[13px] text-[var(--color-ink-secondary,#4a4e5c)] sm:min-h-9">
                  <input
                    type="checkbox"
                    className="h-4 w-4 accent-[var(--color-ink,#14161f)]"
                    checked={m.cancel_auto_renew}
                    onChange={(e) => {
                      const next = [...memberships];
                      next[idx] = { ...m, cancel_auto_renew: e.target.checked };
                      patchSensitive({ memberships: next });
                    }}
                  />
                  <span>需取消自动续费</span>
                </label>
                <input
                  className="input flex-1"
                  value={m.notes}
                  onChange={(e) => {
                    const next = [...memberships];
                    next[idx] = { ...m, notes: e.target.value };
                    patchSensitive({ memberships: next });
                  }}
                  aria-label={`第 ${idx + 1} 项处理方式`}
                  placeholder="处理方式"
                />
              </div>
            </div>
          ))}
        </div>
      )}

      {showMedia && (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">照片与创作位置</span>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              onClick={() =>
                patchSensitive({
                  media_locations: [
                    ...mediaLocations,
                    { label: "", location: "", notes: "" } as LegacyMediaLocation,
                  ],
                })
              }
            >
              <Plus size={13} />添加位置
            </Button>
          </div>
          {mediaLocations.map((loc, idx) => (
            <div key={idx} className="grid gap-2 rounded-[10px] bg-[#f7f4ee] p-3 sm:p-4 sm:grid-cols-3">
              <input
                className="input"
                value={loc.label}
                onChange={(e) => {
                  const next = [...mediaLocations];
                  next[idx] = { ...loc, label: e.target.value };
                  patchSensitive({ media_locations: next });
                }}
                aria-label={`第 ${idx + 1} 项资料名称`}
                placeholder="资料名称"
              />
              <input
                className="input"
                value={loc.location}
                onChange={(e) => {
                  const next = [...mediaLocations];
                  next[idx] = { ...loc, location: e.target.value };
                  patchSensitive({ media_locations: next });
                }}
                aria-label={`第 ${idx + 1} 项存放位置`}
                placeholder="存放位置"
              />
              <div className="flex gap-2">
                <input
                  className="input flex-1"
                  value={loc.notes}
                  onChange={(e) => {
                    const next = [...mediaLocations];
                    next[idx] = { ...loc, notes: e.target.value };
                    patchSensitive({ media_locations: next });
                  }}
                  aria-label={`第 ${idx + 1} 项整理说明`}
                  placeholder="整理说明"
                />
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="text-[#9f2a26]"
                  onClick={() => patchSensitive({ media_locations: mediaLocations.filter((_, i) => i !== idx) })}
                  aria-label="删除位置"
                >
                  <Trash2 size={14} />
                </Button>
              </div>
            </div>
          ))}
        </div>
      )}

      {sf[otherNote]?.trim() && (
        <Field label={otherNote === "general_notes" ? "原备注" : "原清理备注"}>
          <textarea
            className="input min-h-20 bg-[#fffefb] leading-6"
            value={sf[otherNote]}
            onChange={(event) => patchSensitive({ [otherNote]: event.target.value })}
          />
        </Field>
      )}
      <Field label={category === "cleanup_directive" ? "清理备注" : "备注（可选）"}>
        <textarea
          className="input min-h-20 bg-[#fffefb] leading-6"
          value={category === "cleanup_directive" ? (sf.cleanup_notes ?? "") : (sf.general_notes ?? "")}
          onChange={(e) =>
            patchSensitive(
              category === "cleanup_directive"
                ? { cleanup_notes: e.target.value }
                : { general_notes: e.target.value },
            )
          }
          placeholder={
            category === "cleanup_directive"
              ? "只填写已加入白名单的本机路径。"
              : "其他注意事项"
          }
        />
      </Field>

      <h3 className="font-serif-cn text-[17px] font-medium">交接安排</h3>
      <div className="grid gap-3 sm:grid-cols-3">
        <Field label="触发后">
          <select
            className="input"
            value={value.disposition}
            onChange={(e) => patch({ disposition: e.target.value as LegacyDisposition })}
          >
            {(Object.keys(DISPOSITION_LABELS) as LegacyDisposition[]).map((k) => (
              <option key={k} value={k}>{DISPOSITION_LABELS[k].label}</option>
            ))}
          </select>
        </Field>
        <Field label="由谁处理">
          <select
            className="input"
            value={value.executor_target}
            onChange={(e) => patch({ executor_target: e.target.value as LegacyExecutorTarget })}
          >
            {(Object.keys(EXECUTOR_TARGET_LABELS) as LegacyExecutorTarget[]).map((k) => (
              <option key={k} value={k}>{EXECUTOR_TARGET_LABELS[k]}</option>
            ))}
          </select>
        </Field>
        <Field label="摘要权限">
          <select
            className="input"
            value={forcedHighSecret ? "HIGH_SECRET_NO_CLOUD_LLM" : value.sensitivity}
            disabled={forcedHighSecret}
            onChange={(e) => patch({ sensitivity: e.target.value as LegacySensitivity })}
          >
            {(Object.keys(SENSITIVITY_LABELS) as LegacySensitivity[]).map((k) => (
              <option key={k} value={k}>{k === "HIGH_SECRET_NO_CLOUD_LLM" ? "仅限本机" : "标准摘要可见"}</option>
            ))}
          </select>
        </Field>
      </div>

      <Field label="执行说明">
        <textarea
          className="input min-h-20 bg-[#fffefb] leading-6"
          value={value.summary_for_agent ?? ""}
          onChange={(e) => patch({ summary_for_agent: e.target.value })}
          placeholder="希望接收人如何处理？"
        />
      </Field>

      <Disclosure
        summary="本机伴侣动作"
        meta={actions.length === 1 ? ACTION_KIND_META[actions[0].kind]?.shortLabel : `${actions.length} 项`}
        defaultOpen={needsReview}
        className="ag-guide"
      >
        <div className="space-y-3">
          <div className="flex flex-wrap gap-1.5">
            {ACTION_KINDS.map((kind) => {
              const disabledCLI = kind === "agent_cli_task" && !canUseAgentCLI;
              return (
                <Button
                  key={kind}
                  type="button"
                  size="sm"
                  variant="secondary"
                  disabled={disabledCLI}
                  title={
                    disabledCLI
                      ? "仅「照片与回忆」且「标准摘要可见」时可用"
                      : ACTION_KIND_META[kind].label
                  }
                  onClick={() => addAction(kind)}
                >
                  <Plus size={12} />{ACTION_KIND_META[kind].shortLabel}
                </Button>
              );
            })}
          </div>

          {actions.length === 0 ? (
            <div className="text-[13px] leading-5 text-[var(--color-ink-muted,#646875)]">
              交接或本地归档时默认生成交接包。
            </div>
          ) : (
            <div className="space-y-2.5">
              {actions.map((act, idx) => {
                const meta = ACTION_KIND_META[act.kind] ?? ACTION_KIND_META.handover_package;
                const paramVal = String(act.params?.[meta.paramKey] ?? "");
                const badgeTone = act.kind === "local_cleanup" ? "red" : act.kind === "agent_cli_task" ? "amber" : "blue";
                return (
                  <div key={`${act.id}-${idx}`} className="space-y-2.5 rounded-[10px] bg-[#f7f4ee] p-3 sm:p-4">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <Badge tone={badgeTone}>{meta.label}</Badge>
                      </div>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="text-[#9f2a26]"
                        onClick={() => removeAction(idx)}
                      >
                        <Trash2 size={13} />移除
                      </Button>
                    </div>
                    <div className="text-[13px] leading-5 text-[var(--color-ink-muted,#646875)]">{meta.desc}</div>
                    <div className="grid gap-2 sm:grid-cols-2">
                      <Field label={meta.paramLabel} required={act.kind !== "handover_package"}>
                        <input
                          data-editor-field={`action-${idx}`}
                          className="input mono"
                          value={paramVal}
                          onChange={(e) =>
                            updateAction(idx, {
                              ...act,
                              params: { ...(act.params ?? {}), [meta.paramKey]: e.target.value },
                            })
                          }
                          placeholder={meta.placeholder}
                        />
                      </Field>
                      <Field label="动作备注（可选）">
                        <input
                          className="input"
                          value={act.description ?? ""}
                          onChange={(e) => updateAction(idx, { ...act, description: e.target.value })}
                          placeholder="可写入日志或交给亲友"
                        />
                      </Field>
                    </div>
                    {act.kind === "agent_cli_task" && (
                      <div className="grid gap-2 sm:grid-cols-2">
                        <Field label="本机 CLI 预设名（可选）" hint="留空使用本机默认预设。">
                          <input
                            className="input mono"
                            value={String(act.params?.cli_preset ?? "")}
                            onChange={(e) =>
                              updateAction(idx, {
                                ...act,
                                params: { ...(act.params ?? {}), cli_preset: e.target.value },
                              })
                            }
                            placeholder="例如：codex-safe / trae-flash"
                          />
                        </Field>
                        <Field label="执行优先级（整数）" hint="常规动作优先。CLI 数字越小越先执行。">
                          <input
                            data-editor-field={`priority-${idx}`}
                            className="input mono"
                            type="number"
                            min={0}
                            max={10000}
                            step={1}
                            value={act.priority ?? 100}
                            onChange={(e) => {
                              const raw = e.target.value.trim();
                              updateAction(idx, {
                                ...act,
                                priority: raw === "" ? undefined : Number(raw),
                              });
                            }}
                          />
                        </Field>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </Disclosure>
    </div>
  );
}

function actionDetails(action: LegacyAction) {
  const meta = ACTION_KIND_META[action.kind];
  const entries = Object.entries(action.params ?? {}).map(([key, value]) => {
    const label = key === meta?.paramKey ? meta.paramLabel
      : key === "include_sensitive_fields" ? "包含敏感字段"
        : key === "cli_preset" ? "本机预设" : key;
    const text = typeof value === "boolean" ? (value ? "是" : "否")
      : typeof value === "string" ? value : JSON.stringify(value);
    return { key, label, text };
  });
  if (action.priority !== undefined) {
    entries.push({ key: "priority", label: "执行优先级", text: String(action.priority) });
  }
  return entries.filter(entry => entry.text?.trim());
}

export function StructuredLegacyPreview({ payload }: { payload: LegacyPayload }) {
  const sf = payload.sensitive_fields ?? {};
  const banks = sf.bank_accounts ?? [];
  const memberships = sf.memberships ?? [];
  const medias = sf.media_locations ?? [];
  const actions = payload.actions ?? [];

  return (
    <div className="space-y-5 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone="ink">{DISPOSITION_LABELS[payload.disposition]?.label ?? payload.disposition}</Badge>
        <Badge tone="neutral">{EXECUTOR_TARGET_LABELS[payload.executor_target] ?? payload.executor_target}</Badge>
        <Badge tone={payload.sensitivity === "HIGH_SECRET_NO_CLOUD_LLM" ? "amber" : "green"}>
          {payload.sensitivity === "HIGH_SECRET_NO_CLOUD_LLM" ? "高敏本地专用（禁公有云模型）" : "标准摘要可见"}
        </Badge>
      </div>

      {banks.length > 0 && (
        <div className="space-y-2">
          <div className="font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">银行卡 / 资金账户线索</div>
          <div className="grid gap-2.5 sm:grid-cols-2">
            {banks.map((b, i) => (
              <div key={i} className="rounded-[10px] bg-[#f7f4ee] p-3.5 text-[13px] leading-5">
                <div className="font-semibold text-[var(--color-ink,#14161f)]">
                  {b.institution || "未命名机构"} {b.last4 ? `· 尾号 ${b.last4}` : ""}
                </div>
                {b.location_note && <div className="mt-1 text-[var(--color-ink-secondary,#4a4e5c)]">位置：{b.location_note}</div>}
                {b.secret_hint && <div className="mt-1 text-[var(--color-warm-text,#8c4516)]">线索：{b.secret_hint}</div>}
              </div>
            ))}
          </div>
        </div>
      )}

      {memberships.length > 0 && (
        <div className="space-y-2">
          <div className="font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">网站账号与订阅清单</div>
          <div className="space-y-2">
            {memberships.map((m, i) => (
              <div key={i} className="flex flex-wrap items-center justify-between gap-2 rounded-[10px] bg-[#f7f4ee] px-3.5 py-3 text-[13px] leading-5">
                <div>
                  <span className="font-semibold text-[var(--color-ink,#14161f)]">{m.service || "未命名平台"}</span>
                  {m.account_hint && <span className="ml-2 text-[var(--color-ink-secondary,#4a4e5c)]">{m.account_hint}</span>}
                  {m.notes && <div className="mt-0.5 text-[var(--color-ink-muted,#646875)]">{m.notes}</div>}
                </div>
                {m.cancel_auto_renew && <Badge tone="amber">需取消续费</Badge>}
              </div>
            ))}
          </div>
        </div>
      )}

      {medias.length > 0 && (
        <div className="space-y-2">
          <div className="font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">照片与创作位置</div>
          <div className="space-y-2">
            {medias.map((loc, i) => (
              <div key={i} className="rounded-[10px] bg-[#f7f4ee] px-3.5 py-3 text-[13px] leading-5">
                <div className="font-semibold text-[var(--color-ink,#14161f)]">{loc.label || "未命名位置"}</div>
                {loc.location && <div className="mono mt-0.5 text-[var(--color-ink,#14161f)]">{loc.location}</div>}
                {loc.notes && <div className="mt-0.5 text-[var(--color-ink-muted,#646875)]">{loc.notes}</div>}
              </div>
            ))}
          </div>
        </div>
      )}

      {(["general_notes", "cleanup_notes"] as const).map(key => sf[key] && (
        <div key={key}>
          <h3 className="font-serif-cn text-[16px] font-medium">{key === "general_notes" ? "备注" : "清理备注"}</h3>
          <p className="mt-1 whitespace-pre-wrap text-[15px] leading-7">{sf[key]}</p>
        </div>
      ))}

      {payload.summary_for_agent && (
        <div className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
          <h3 className="mb-1 font-serif-cn text-[16px] font-medium text-[var(--color-ink)]">执行说明</h3>
          <p className="whitespace-pre-wrap">{payload.summary_for_agent}</p>
        </div>
      )}

      {actions.length > 0 && (
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 font-serif-cn text-[16px] font-medium leading-6 text-[var(--color-ink,#14161f)]">
            <ShieldAlert size={14} className="text-[var(--color-ink,#14161f)]" />本机伴侣动作 · {actions.length} 项
          </div>
          <div className="space-y-2">
            {actions.map((act, i) => {
              const meta = ACTION_KIND_META[act.kind];
              const fields = actionDetails(act);
              return (
                <div key={`${act.id}-${i}`} className="rounded-[10px] bg-[#f7f4ee] p-3.5 text-[13px] leading-5">
                  <div className="flex flex-wrap items-center gap-2 break-words">
                    <Badge tone={act.kind === "local_cleanup" ? "red" : act.kind === "agent_cli_task" ? "amber" : "blue"}>
                      {meta?.label ?? act.kind}
                    </Badge>
                    {act.description && <span className="text-[var(--color-ink-secondary,#4a4e5c)]">{act.description}</span>}
                  </div>
                  {fields.length > 0 && (
                    <dl className="mt-2 grid gap-1">
                      {fields.map(({ key, label, text }, index) => (
                        <div key={`${key}-${index}`} className="flex flex-wrap items-baseline gap-x-3">
                          <dt className="text-[var(--color-ink-muted)]">{label}</dt>
                          <dd className="min-w-0 whitespace-pre-wrap">{text}</dd>
                        </div>
                      ))}
                    </dl>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      <Disclosure summary="查看明文 JSON" className="ag-guide">
        <pre className="mono mt-2 max-h-60 overflow-auto rounded-[8px] bg-[var(--color-surface-subtle,#f2ede4)] p-3 text-[11px] text-[var(--color-ink-secondary,#4a4e5c)]">
          {JSON.stringify(payload, null, 2)}
        </pre>
      </Disclosure>
    </div>
  );
}
