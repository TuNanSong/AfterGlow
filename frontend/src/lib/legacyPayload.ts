import type {
  LegacyAction,
  LegacyActionKind,
  LegacyDisposition,
  LegacyExecutorTarget,
  LegacyPayload,
  LegacySensitivity,
  VaultCategory,
} from "../types";

export const LEGACY_PAYLOAD_SCHEMA_V1 = "afterglow.legacy_payload.v1" as const;

export const STRUCTURED_DEFAULT_CATEGORIES: ReadonlySet<VaultCategory> = new Set<VaultCategory>([
  "asset_finance",
  "membership_accounts",
  "memories_media",
  "cleanup_directive",
]);

export const DISPOSITION_LABELS: Record<LegacyDisposition, { label: string; desc: string }> = {
  HANDOVER: { label: "本地交接移交", desc: "解密后生成受限权限交接档案，交由指定接收人查看" },
  BACKUP_THEN_HANDOVER: { label: "先备份再移交", desc: "先导出本机文件或抓取网页快照，再一并打包移交" },
  DESTROY: { label: "安全销毁清理", desc: "由已解除安全锁的本机执行器按白名单清理目标路径" },
  ARCHIVE_LOCAL: { label: "仅本地归档", desc: "写入本机受限目录留档，不对外传输" },
};

export const EXECUTOR_TARGET_LABELS: Record<LegacyExecutorTarget, string> = {
  HUMAN: "仅亲友手工处理",
  AGENT: "仅本机 Agent 自动执行",
  BOTH: "本机 Agent + 亲友协同",
};

export const SENSITIVITY_LABELS: Record<LegacySensitivity, { label: string; desc: string }> = {
  HIGH_SECRET_NO_CLOUD_LLM: {
    label: "高敏本地专用（严禁传公有云大模型）",
    desc: "经由 afterglow-mcp 读取时强制脱敏，仅本地伴侣执行器可解密落地",
  },
  STANDARD: {
    label: "标准摘要可见",
    desc: "允许在释放后向受控 MCP 客户端展示脱敏摘要与动作参数（金融与清理类仍强制脱敏）",
  },
};

export const ACTION_KIND_META: Record<
  LegacyActionKind,
  { label: string; shortLabel: string; desc: string; paramKey: string; paramLabel: string; placeholder: string }
> = {
  handover_package: {
    label: "生成本地加密交接包",
    shortLabel: "交接包",
    desc: "将本条解密记录写入本机 0600 权限交接目录（默认开启）",
    paramKey: "output_subdir",
    paramLabel: "输出子目录名",
    placeholder: "例如：finance-handover",
  },
  media_export: {
    label: "导出白名单本地文件 / 媒体",
    shortLabel: "导出媒体",
    desc: "从本机伴侣 --allowed-roots 白名单目录内复制照片、视频或文档到交接目录",
    paramKey: "source_path",
    paramLabel: "本机源文件或目录路径",
    placeholder: "例如：~/Pictures/FamilyArchive",
  },
  web_backup_snapshot: {
    label: "抓取公开网页快照归档",
    shortLabel: "网页快照",
    desc: "下载指定公网 https:// 页面并保存至本地交接目录（自动拦截内网 IP）",
    paramKey: "url",
    paramLabel: "目标公网 HTTPS 地址",
    placeholder: "https://example.com/my-archive",
  },
  local_cleanup: {
    label: "清理本机白名单路径",
    shortLabel: "白名单清理",
    desc: "仅当本机伴侣显式 --armed 且路径位于 --allowed-roots 白名单内时才执行删除",
    paramKey: "target_path",
    paramLabel: "待清理的目标文件或目录路径",
    placeholder: "例如：~/Desktop/PrivateDrafts",
  },
  agent_cli_task: {
    label: "唤起本机预设 Agent CLI（轨道二）",
    shortLabel: "轨道二 CLI",
    desc: "仅用于非高敏个性化遗愿（仅限「照片与回忆」+「标准摘要可见」，须本机 0600 预设模板 + --armed）",
    paramKey: "instruction",
    paramLabel: "交给本机 Agent 执行的精简指令",
    placeholder: "例如：整理指定公开创作目录并生成摘要说明",
  },
};

export function isCategoryForcedHighSecret(category: VaultCategory): boolean {
  return category !== "memories_media";
}

export function isExternalAgentCLIAllowed(category: VaultCategory, sensitivity: LegacySensitivity): boolean {
  return category === "memories_media" && sensitivity === "STANDARD";
}

export function createDefaultLegacyPayload(category: VaultCategory, title = ""): LegacyPayload {
  switch (category) {
    case "asset_finance":
      return {
        schema: LEGACY_PAYLOAD_SCHEMA_V1,
        category,
        title,
        disposition: "HANDOVER",
        executor_target: "BOTH",
        sensitivity: "HIGH_SECRET_NO_CLOUD_LLM",
        summary_for_agent: "进入释放期后，将财务与银行卡交接清单写入本机受限交接目录，严禁上传任何公有云大模型。",
        actions: [
          {
            id: "act-handover-finance",
            kind: "handover_package",
            description: "写入本地财务交接清单（0600 权限）",
            params: { output_subdir: "finance-handover", include_sensitive_fields: true },
          },
        ],
        sensitive_fields: {
          bank_accounts: [
            { institution: "", last4: "", location_note: "", secret_hint: "" },
          ],
          general_notes: "",
        },
      };
    case "membership_accounts":
      return {
        schema: LEGACY_PAYLOAD_SCHEMA_V1,
        category,
        title,
        disposition: "HANDOVER",
        executor_target: "BOTH",
        sensitivity: "HIGH_SECRET_NO_CLOUD_LLM",
        summary_for_agent: "进入释放期后整理会员账号与自动续费停用清单并交付指定亲友。",
        actions: [
          {
            id: "act-handover-membership",
            kind: "handover_package",
            description: "输出网站账号与订阅退订清单",
            params: { output_subdir: "memberships-handover", include_sensitive_fields: true },
          },
        ],
        sensitive_fields: {
          memberships: [
            { service: "", account_hint: "", cancel_auto_renew: true, notes: "" },
          ],
          general_notes: "",
        },
      };
    case "memories_media":
      return {
        schema: LEGACY_PAYLOAD_SCHEMA_V1,
        category,
        title,
        disposition: "BACKUP_THEN_HANDOVER",
        executor_target: "BOTH",
        sensitivity: "STANDARD",
        summary_for_agent: "导出指定白名单目录中的照片、视频或公开创作网页快照，打包留给后人。",
        actions: [
          {
            id: "act-export-media",
            kind: "media_export",
            description: "从白名单目录导出珍贵照片与创作归档",
            params: { source_path: "" },
          },
          {
            id: "act-handover-media",
            kind: "handover_package",
            description: "写入媒体索引清单",
            params: { output_subdir: "memories-media", include_sensitive_fields: true },
          },
        ],
        sensitive_fields: {
          media_locations: [
            { label: "", location: "", notes: "" },
          ],
          general_notes: "",
        },
      };
    case "cleanup_directive":
      return {
        schema: LEGACY_PAYLOAD_SCHEMA_V1,
        category,
        title,
        disposition: "DESTROY",
        executor_target: "AGENT",
        sensitivity: "HIGH_SECRET_NO_CLOUD_LLM",
        summary_for_agent: "确认进入释放期且本机执行器解除安全锁后，清理下列白名单内的个人目录与缓存文件。",
        actions: [
          {
            id: "act-cleanup-1",
            kind: "local_cleanup",
            description: "清理指定私密工作目录或本地缓存",
            params: { target_path: "" },
          },
        ],
        sensitive_fields: {
          cleanup_notes: "",
        },
      };
    default:
      return {
        schema: LEGACY_PAYLOAD_SCHEMA_V1,
        category,
        title,
        disposition: "HANDOVER",
        executor_target: "HUMAN",
        sensitivity: "HIGH_SECRET_NO_CLOUD_LLM",
        summary_for_agent: "",
        actions: [
          {
            id: "act-handover-default",
            kind: "handover_package",
            description: "生成本地加密交接包",
            params: { output_subdir: category, include_sensitive_fields: true },
          },
        ],
        sensitive_fields: {
          general_notes: "",
        },
      };
  }
}

export function parseLegacyPayload(rawText: string): LegacyPayload | null {
  const trimmed = rawText.trim();
  if (!trimmed.startsWith("{")) return null;
  try {
    const parsed = JSON.parse(trimmed) as Partial<LegacyPayload>;
    if (parsed && parsed.schema === LEGACY_PAYLOAD_SCHEMA_V1 && typeof parsed.category === "string") {
      return {
        schema: LEGACY_PAYLOAD_SCHEMA_V1,
        category: parsed.category as VaultCategory,
        title: typeof parsed.title === "string" ? parsed.title : "",
        disposition: (parsed.disposition as LegacyDisposition) || "HANDOVER",
        executor_target: (parsed.executor_target as LegacyExecutorTarget) || "BOTH",
        sensitivity: (parsed.sensitivity as LegacySensitivity) || "HIGH_SECRET_NO_CLOUD_LLM",
        summary_for_agent: typeof parsed.summary_for_agent === "string" ? parsed.summary_for_agent : "",
        actions: Array.isArray(parsed.actions) ? parsed.actions : [],
        sensitive_fields:
          parsed.sensitive_fields && typeof parsed.sensitive_fields === "object"
            ? parsed.sensitive_fields
            : {},
      };
    }
    return null;
  } catch {
    return null;
  }
}

export function serializeLegacyPayload(payload: LegacyPayload, titleOverride?: string, categoryOverride?: VaultCategory): string {
  const category = categoryOverride ?? payload.category;
  const sensitivity: LegacySensitivity = isCategoryForcedHighSecret(category)
    ? "HIGH_SECRET_NO_CLOUD_LLM"
    : payload.sensitivity;

  const cleanedActions: LegacyAction[] = (payload.actions ?? [])
    .filter((act) => act && act.kind)
    .map((act, idx) => ({
      id: act.id?.trim() || `act-${idx + 1}`,
      kind: act.kind,
      ...(typeof act.priority === "number" && Number.isFinite(act.priority)
        ? { priority: Math.round(act.priority) }
        : {}),
      ...(act.description?.trim() ? { description: act.description.trim() } : {}),
      ...(act.params && Object.keys(act.params).length > 0 ? { params: act.params } : {}),
    }));

  const sf = payload.sensitive_fields ?? {};
  const cleanedSensitive: Record<string, unknown> = {};
  if (Array.isArray(sf.bank_accounts)) {
    const rows = sf.bank_accounts.filter(
      (r) => r.institution.trim() || r.last4.trim() || r.location_note.trim() || r.secret_hint.trim(),
    );
    if (rows.length > 0) cleanedSensitive.bank_accounts = rows;
  }
  if (Array.isArray(sf.memberships)) {
    const rows = sf.memberships.filter(
      (r) => r.service.trim() || r.account_hint.trim() || r.notes.trim(),
    );
    if (rows.length > 0) cleanedSensitive.memberships = rows;
  }
  if (Array.isArray(sf.media_locations)) {
    const rows = sf.media_locations.filter(
      (r) => r.label.trim() || r.location.trim() || r.notes.trim(),
    );
    if (rows.length > 0) cleanedSensitive.media_locations = rows;
  }
  if (typeof sf.cleanup_notes === "string" && sf.cleanup_notes.trim()) {
    cleanedSensitive.cleanup_notes = sf.cleanup_notes.trim();
  }
  if (typeof sf.general_notes === "string" && sf.general_notes.trim()) {
    cleanedSensitive.general_notes = sf.general_notes.trim();
  }
  // Preserve any additional custom keys from existing payloads
  for (const [k, v] of Object.entries(sf)) {
    if (!["bank_accounts", "memberships", "media_locations", "cleanup_notes", "general_notes"].includes(k)) {
      cleanedSensitive[k] = v;
    }
  }

  const normalized: LegacyPayload = {
    schema: LEGACY_PAYLOAD_SCHEMA_V1,
    category,
    title: (titleOverride ?? payload.title).trim(),
    disposition: payload.disposition,
    executor_target: payload.executor_target,
    sensitivity,
    ...(payload.summary_for_agent?.trim() ? { summary_for_agent: payload.summary_for_agent.trim() } : {}),
    actions: cleanedActions,
    ...(Object.keys(cleanedSensitive).length > 0 ? { sensitive_fields: cleanedSensitive } : {}),
  };

  return JSON.stringify(normalized, null, 2);
}

export function validateLegacyPayloadForSave(payload: LegacyPayload, categoryOverride?: VaultCategory): string {
  const effectiveCategory = categoryOverride ?? payload.category;
  const effectiveSensitivity: LegacySensitivity = isCategoryForcedHighSecret(effectiveCategory)
    ? "HIGH_SECRET_NO_CLOUD_LLM"
    : payload.sensitivity;

  for (const act of payload.actions ?? []) {
    if (act.kind === "media_export") {
      const p = String(act.params?.source_path ?? "").trim();
      if (!p) return "「导出本地文件 / 媒体」动作必须填写白名单内的源路径（source_path）";
    }
    if (act.kind === "local_cleanup") {
      const p = String(act.params?.target_path ?? "").trim();
      if (!p) return "「清理本机白名单路径」动作必须填写待清理目标路径（target_path）";
      if (["/", "/System", "/usr", "/bin", "/etc", "/Users", "~", "~/"].includes(p)) {
        return `拒绝危险路径「${p}」：严禁清理系统目录或整个用户主目录，请指定具体子目录`;
      }
    }
    if (act.kind === "web_backup_snapshot") {
      const u = String(act.params?.url ?? "").trim();
      if (!u || (!u.startsWith("https://") && !u.startsWith("http://"))) {
        return "「抓取公开网页快照」动作必须填写有效的 http(s):// 地址";
      }
    }
    if (act.kind === "agent_cli_task") {
      if (!isExternalAgentCLIAllowed(effectiveCategory, effectiveSensitivity)) {
        return "「唤起本机预设 Agent CLI（轨道二）」仅允许用于「照片与回忆」且为「标准摘要可见」的条目；金融、账号、清理、遗言与高敏条目已由系统默认硬隔离";
      }
      const inst = String(act.params?.instruction ?? "").trim();
      if (!inst) {
        return "「唤起本机预设 Agent CLI（轨道二）」动作必须填写精简执行指令（instruction）";
      }
      if (act.priority !== undefined && (!Number.isSafeInteger(act.priority) || act.priority < 0 || act.priority > 10000)) {
        return "轨道二动作优先级须为 0 至 10000 之间的整数";
      }
    }
  }
  return "";
}
