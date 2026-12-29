import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { Check, Copy, Download, MessageCircle, RefreshCw } from "lucide-react";
import { saveBlob } from "../lib/api";
import { resolveMaintainerWeChat } from "../lib/maintainer";
import { copyText } from "../lib/utils";
import { useAuth } from "../components/AuthContext";
import { useToast } from "../components/Toast";
import {
  Button, Disclosure, Field, Modal, Notice, PageHeader, SecretDisplay, StatusDot,
} from "../components/ui";
import {
  AI_DEPLOYMENT_PREFLIGHT, SMTP_PRESETS, buildDeploymentTemplate, checkCurrentService, deploymentDomain,
} from "./cloudDeployment";
import type { DeploymentFields } from "./cloudDeployment";

type ModalMode = "config" | "preflight" | "contact" | null;
type ServiceCheck = Awaited<ReturnType<typeof checkCurrentService>> & { time: string };

function CurrentSite() {
  const { bootstrap } = useAuth();
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState<ServiceCheck | null>(null);
  const request = useRef<AbortController | null>(null);
  const count = bootstrap?.passkey_count;
  const origin = typeof window === "undefined" ? "当前站点" : window.location.origin;

  useEffect(() => () => request.current?.abort(), []);

  async function runCheck() {
    if (checking) return;
    const controller = new AbortController();
    request.current = controller;
    setChecking(true);
    setResult(null);
    const status = await checkCurrentService(controller.signal);
    if (controller.signal.aborted) return;
    const time = new Date().toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" });
    setResult({ ...status, time });
    setChecking(false);
  }

  return (
    <section className="card px-4 py-1 sm:px-5" aria-label="当前站点">
      <div className="flex flex-wrap items-center justify-between gap-3 py-4">
        <div className="min-w-0 space-y-1">
          <h2 className="text-xs text-[var(--color-ink-secondary)]">当前地址</h2>
          <p className="text-sm font-medium [overflow-wrap:anywhere]">{origin}</p>
          <div aria-live="polite">
            {result && (
              <StatusDot tone={result.passed ? "green" : "amber"}>
                {result.label} · {result.time}
              </StatusDot>
            )}
          </div>
        </div>
        <Button variant="secondary" size="sm" loading={checking} onClick={() => void runCheck()}>
          {!checking && <RefreshCw size={14} aria-hidden="true" />}
          {checking ? "检查中…" : result ? "重新检查" : "检查服务"}
        </Button>
      </div>
      <div className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-[13px]">
        <span>
          通行密钥
          <span className="ml-2 text-[var(--color-ink-secondary)]">
            {count === 0 ? "未绑定" : typeof count === "number" && count > 0 ? `已绑定 ${count} 把` : "未确认"}
          </span>
        </span>
        <Link to="/settings#passkey" className="inline-flex min-h-10 items-center px-2 font-medium underline-offset-4 hover:underline">
          管理通行密钥
        </Link>
      </div>
    </section>
  );
}

function TemplateDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { toast } = useToast();
  const [preset, setPreset] = useState<string>(SMTP_PRESETS[0].id);
  const [fields, setFields] = useState<DeploymentFields>(() => ({
    domain: typeof window !== "undefined" ? deploymentDomain(window.location.hostname) : "",
    host: SMTP_PRESETS[0].host,
    port: SMTP_PRESETS[0].port,
  }));
  const [issue, setIssue] = useState<{ field: keyof DeploymentFields; message: string } | null>(null);

  function update(field: keyof DeploymentFields, value: string) {
    if (field === "host") setPreset("custom");
    setFields((current) => ({ ...current, [field]: value }));
    if (issue?.field === field) setIssue(null);
  }

  function fieldProps(field: keyof DeploymentFields) {
    return {
      id: `deploy-${field}`,
      value: fields[field],
      autoComplete: "off",
      autoCapitalize: "none",
      spellCheck: false,
      "aria-invalid": issue?.field === field,
      "aria-describedby": issue?.field === field ? "deploy-field-error" : undefined,
      onChange: (event: React.ChangeEvent<HTMLInputElement>) => update(field, event.target.value),
    };
  }

  function download(event: React.FormEvent) {
    event.preventDefault();
    const template = buildDeploymentTemplate(fields);
    if (!template.ok) {
      setIssue(template);
      document.getElementById(`deploy-${template.field}`)?.focus();
      return;
    }
    try {
      saveBlob(template.content, "afterglow.env", "text/plain;charset=utf-8");
      toast("已发起下载，请在服务器上补齐邮件配置。");
      onClose();
    } catch {
      toast("下载未完成，请允许浏览器保存文件。", "error");
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="生成部署模板"
      description="只填域名和邮件服务器。账号与授权码留到服务器上填写。"
      medium
      footer={
        <Button type="submit" form="deploy-template" className="w-full" size="lg">
          <Download size={15} aria-hidden="true" />下载 afterglow.env
        </Button>
      }
    >
      <form id="deploy-template" className="space-y-4" onSubmit={download} noValidate>
        <Field label="站点域名" required>
          <input {...fieldProps("domain")} className="input" placeholder="填写已解析的域名" inputMode="url" required />
        </Field>
        <Field label="发信服务">
          <select
            className="input"
            value={preset}
            onChange={(event) => {
              const selected = SMTP_PRESETS.find((option) => option.id === event.target.value);
              if (!selected) return;
              setPreset(selected.id);
              setFields((current) => ({ ...current, host: selected.host, port: selected.port }));
              if (issue?.field !== "domain") setIssue(null);
            }}
          >
            {SMTP_PRESETS.map((option) => <option key={option.id} value={option.id}>{option.label}</option>)}
          </select>
        </Field>
        <div className="grid grid-cols-[minmax(0,1fr)_80px] gap-3 sm:grid-cols-[minmax(0,1fr)_100px]">
          <Field label="SMTP 主机" required>
            <input {...fieldProps("host")} className="input" required />
          </Field>
          <Field label="端口" required>
            <input {...fieldProps("port")} className="input" inputMode="numeric" required />
          </Field>
        </div>
        {issue && <div id="deploy-field-error"><Notice tone="red">{issue.message}</Notice></div>}
      </form>
    </Modal>
  );
}

function CopyAction({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const [failed, setFailed] = useState(false);
  const timer = useRef<number | null>(null);
  useEffect(() => () => {
    if (timer.current !== null) window.clearTimeout(timer.current);
  }, []);
  async function copy() {
    try {
      await copyText(value);
      setFailed(false);
      setCopied(true);
      if (timer.current !== null) window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setFailed(true);
    }
  }
  return (
    <div className="space-y-2">
      {failed && <Notice tone="red">请选中上方文字，手动复制。</Notice>}
      <Button className="w-full" size="lg" onClick={() => void copy()}>
        {copied ? <Check size={15} aria-hidden="true" /> : <Copy size={15} aria-hidden="true" />}
        {copied ? "已复制" : label}
      </Button>
    </div>
  );
}

function DeploymentGuide() {
  return (
    <section className="ag-guides" aria-label="部署说明">
      <Disclosure summary="首次部署" className="ag-guide">
        <div className="space-y-3 pt-2 pb-4 text-[13px] leading-6 text-[var(--color-ink-secondary)]">
          <p>准备 Docker、Compose v2 和已解析的域名。确认服务器可用 TCP 80、443 及 UDP 443。</p>
          <p>上传项目和下载的 afterglow.env。在服务器项目根目录执行，仅用于新装。</p>
          <SecretDisplay
            label="创建配置，不覆盖已有文件"
            value={[
              "if [ -e deploy/.env ] || [ -L deploy/.env ]; then",
              "  echo '已有配置，请先核对。'",
              "else",
              "  install -m 600 afterglow.env deploy/.env",
              "fi",
            ].join("\n")}
          />
          <p>在服务器上编辑 deploy/.env，补齐 SMTP 账号、授权码与发件地址。备份口令单独存入 deploy/.backup.pass，至少 16 位，权限 0600。</p>
          <SecretDisplay label="启动 Docker 与 Caddy" value="bash deploy/tencent-cloud-deploy.sh" />
          <p>首次开通用自设的开通码，或启动日志里的随机码。勿转发日志或截图。</p>
        </div>
      </Disclosure>
      <Disclosure summary="上线核对" className="ag-guide">
        <ol className="list-decimal space-y-2 pt-2 pb-4 pl-5 text-[13px] leading-6 text-[var(--color-ink-secondary)]">
          <li>从外网访问目标域名，确认 HTTPS 和 /readyz 正常。上方检查只针对当前地址。</li>
          <li>用目标设备绑定通行密钥并实际登录。另发一封演练邮件，确认亲友收信。</li>
          <li>验证加密备份可恢复，再接入站外监控。监控模板见 deploy/uptime-monitor/。</li>
        </ol>
      </Disclosure>
      <Disclosure summary="备份与恢复演练" className="ag-guide">
        <div className="space-y-3 pt-2 pb-4 text-[13px] leading-6 text-[var(--color-ink-secondary)]">
          <p>升级或迁移前先备份。在服务器项目根目录用 Bash 执行，另行保管链接密钥 afterglow.db.token.key 或已配置的独立密钥。</p>
          <SecretDisplay label="创建加密备份" value="bash deploy/backup-sqlite.sh" />
          <SecretDisplay
            label="校验备份，需同目录的 .sha256 文件"
            value={'read -r -p "备份文件完整路径 (.agbak) " backup_file && bash deploy/restore-drill.sh "$backup_file"'}
          />
        </div>
      </Disclosure>
    </section>
  );
}

export default function CloudDeploy() {
  const { bootstrap } = useAuth();
  const [mode, setMode] = useState<ModalMode>(null);
  const contact = resolveMaintainerWeChat(bootstrap?.maintainer_wechat);
  const close = () => setMode(null);

  return (
    <div className="page-enter space-y-5">
      <PageHeader title="服务器部署" />
      <CurrentSite />
      <div className="flex flex-wrap items-center gap-2.5">
        <Button onClick={() => setMode("config")}><Download size={15} aria-hidden="true" />生成配置模板</Button>
        <Button variant="secondary" onClick={() => setMode("preflight")}>AI 预检指令</Button>
        {contact && (
          <Button variant="ghost" onClick={() => setMode("contact")}>
            <MessageCircle size={15} aria-hidden="true" />联系维护者
          </Button>
        )}
      </div>
      <DeploymentGuide />

      <TemplateDialog open={mode === "config"} onClose={close} />
      <Modal
        open={mode === "preflight"}
        onClose={close}
        title="AI 预检指令"
        description="仅复制下方文字，不含本站配置。"
        medium
        footer={<CopyAction value={AI_DEPLOYMENT_PREFLIGHT} label="复制预检指令" />}
      >
        <pre className="whitespace-pre-wrap font-sans text-[13px] leading-6 text-[var(--color-ink-secondary)] [overflow-wrap:anywhere]">
          {AI_DEPLOYMENT_PREFLIGHT}
        </pre>
      </Modal>
      {contact && (
        <Modal
          open={mode === "contact"}
          onClose={close}
          title="联系维护者"
          description="请勿发送密码、授权码、开通码或应急卡。"
          footer={<CopyAction value={contact} label="复制微信号" />}
        >
          <div className="space-y-1">
            <p className="text-xs text-[var(--color-ink-secondary)]">微信号</p>
            <code className="block select-all text-lg font-medium [overflow-wrap:anywhere]">{contact}</code>
          </div>
        </Modal>
      )}
    </div>
  );
}
