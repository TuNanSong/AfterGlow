import { PracticeLink } from "./PracticeLink";
import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { ArrowRight, Check, ChevronDown, ChevronRight } from "lucide-react";
import type { PulseOverview, HandoffSummary } from "../types";
import { api } from "../lib/api";
import { useAsyncData } from "../lib/utils";
import { handoffSteps } from "../lib/handoff";
import { ErrorState } from "./ui";

export function HandoffGuide({ overview }: { overview: PulseOverview }) {
  if (overview.pulse.status !== "ACTIVE") return <OverviewLinks overview={overview} />;
  return <ActiveHandoff overview={overview} />;
}

function OverviewLinks({ overview }: { overview: PulseOverview }) {
  const links = [
    ["/vault", "私密留存", overview.active_vault_item_count],
    ["/people", "托付对象", overview.active_recipient_count],
    ["/notifications", "手机提醒", overview.enabled_notify_channel_count ?? 0],
  ] as const;
  return (
    <section aria-label="守护概况" className="daily-counts">
      {links.map(([to, label, count]) => (
        <Link key={to} to={to}>
          <span className="font-brand">{count}</span>
          <span>{label}</span>
        </Link>
      ))}
    </section>
  );
}

function ActiveHandoff({ overview }: { overview: PulseOverview }) {
  const [includeDone, setIncludeDone] = useState(false);
  const query = useAsyncData(signal => api<HandoffSummary>("/api/v1/health/handoff", { signal }),
    [overview.active_recipient_count, overview.active_vault_item_count, overview.enabled_notify_channel_count]);
  const reload = query.reload;
  useEffect(() => {
    const onShow = () => { if (document.visibilityState === "visible") reload(); };
    document.addEventListener("visibilitychange", onShow);
    window.addEventListener("online", onShow);
    return () => {
      document.removeEventListener("visibilitychange", onShow);
      window.removeEventListener("online", onShow);
    };
  }, [reload]);
  const summary = query.data;
  if (query.error || !summary) return (
    <section className="plans-guide" aria-label="亲友交接进度">
      <div className="plans-loading" role="status">
        {query.error ? <ErrorState message="暂时无法核对交接进度" retry={reload} /> : "正在核对交接安排…"}
      </div>
      <OverviewLinks overview={overview} />
    </section>
  );
  const steps = handoffSteps(summary, overview);
  const done = steps.filter(step => step.done).length;
  const pending = steps.filter(step => !step.done);
  const next = pending[0];
  const visible = !next || includeDone ? [...pending, ...steps.filter(step => step.done)] : pending;
  const simulated = summary.mock_mail && next === steps.at(-1);
  const nextTitle = simulated ? "试收一封演练信" : next?.label;
  return (
    <section aria-label="亲友交接进度" className="plans-guide">
      {next ? (
        <Link to={next.to} state={next.action ? { handoffAction: next.action } : null}
          aria-label={nextTitle} aria-describedby="plans-next-detail" className="plans-next">
          <div>
            <span className="plans-kicker">接下来</span>
            <h2 className="font-serif-cn">{nextTitle}</h2>
            <p id="plans-next-detail">{next.detail}</p>
          </div>
          <ArrowRight aria-hidden="true" size={20} strokeWidth={1.65} />
        </Link>
      ) : (
        <div className="plans-next plans-ready">
          <div>
            <span className="plans-kicker"><Check size={15} aria-hidden="true" />近一年</span>
            <h2 className="font-serif-cn">演练暗号已核对</h2>
            <p>换了纸卡或邮箱，记得再试一次。</p>
          </div>
        </div>
      )}
      <details className="plans-index" onToggle={event => { if (!event.currentTarget.open) setIncludeDone(false); }}>
        <summary>
          <span>交接清单</span>
          <span className="plans-total"><span className="sr-only">已完成 </span>{done} / {steps.length}</span>
          <ChevronDown size={16} aria-hidden="true" />
        </summary>
        <ol id="plans-steps">
          {visible.map((step) => (
            <li key={step.label}>
              <Link to={step.to} state={step.action && !step.done ? { handoffAction: step.action } : null}
                aria-current={step === next ? "step" : undefined}
                aria-describedby={step === next ? "plans-next-detail" : undefined}>
                <span className="plans-mark" aria-hidden="true">
                  {step.done ? <Check size={16} /> : steps.indexOf(step) + 1}
                </span>
                <span>
                  <span className="sr-only">{step.done ? "已完成" : "待办"}</span>
                  <strong>{step.label}</strong>
                  {step !== next && <span className="plans-detail">{step.detail}</span>}
                </span>
                <ChevronRight size={15} aria-hidden="true" />
              </Link>
            </li>
          ))}
        </ol>
        {done > 0 && next && (
          <button type="button" className="plans-history" aria-controls="plans-steps" aria-expanded={includeDone} onClick={() => setIncludeDone(v => !v)}>
            {includeDone ? "收起已完成项" : "查看已完成的 " + done + " 项"}
          </button>
        )}
        <p className="plans-disclaimer">只计入指定给亲友的内容。演练通过不保证日后送达。</p>
        <div className="plans-helpers">
          <Link to="/notifications">
            {summary.accepted_channels > 0 ? "已受理提醒 " + summary.accepted_channels + " 条" : (overview.enabled_notify_channel_count ?? 0) > 0 ? "提醒待测试" : "添加手机提醒"}
          </Link>
          <PracticeLink>拆开样信</PracticeLink>
        </div>
      </details>
      <OverviewLinks overview={overview} />
      {overview.pulse.required_witness_quorum === 0 &&
        <p className="plans-witness">{overview.pulse.allow_no_witness_release ? "交付前不经见证人核实。" : "请先确认见证设置。"}
          <Link to="/settings?tab=general">调整见证</Link>
        </p>
      }
    </section>
  );
}
