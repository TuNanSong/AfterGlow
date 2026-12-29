import { useId } from "react";
import { Cloud, Laptop, Server } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { cx } from "../lib/utils";

export const deploymentChoices = [
  { value: "DUAL_CORE", title: "云服务器 + Mac", compact: "云 + Mac", icon: Cloud,
    detail: "云端计时发信，Mac 伴侣辅助报平安。" },
  { value: "MAC_STANDALONE", title: "仅用这台 Mac", compact: "只用 Mac", icon: Laptop,
    detail: "关机或休眠时无法提醒或交付。" },
  { value: "CLOUD_ONLY", title: "仅用云服务器", compact: "只用云端", icon: Server,
    detail: "云端独立运行，无需 Mac。" },
] as const;

export const loginChoices = [
  { value: "PASSKEY_FIRST", title: "使用通行密钥", detail: "部分设备打开信匣时仍需主密码。" },
  { value: "PASSWORD_FIRST", title: "使用邮箱和密码", detail: "" },
] as const;

export const witnessChoices = [
  { value: "witness", title: "亲友见证模式", detail: "开通后需添加至少一位见证人。" },
  { value: "solo", title: "独居守护模式", detail: "" },
] as const;

type Choice<T extends string> = {
  value: T;
  title: string;
  compact?: string;
  icon?: LucideIcon;
  detail: string;
};

export function SetupChoices<T extends string>({
  legend, options, selected, onChange, detail,
}: {
  legend: string;
  options: ReadonlyArray<Choice<T>>;
  selected: T;
  onChange: (value: T) => void;
  detail?: string;
}) {
  const uid = useId();
  const hint = detail ?? options.find((opt) => opt.value === selected)?.detail;
  return (
    <fieldset className="min-w-0">
      <legend className="mb-2 text-[13.5px] font-medium">{legend}</legend>
      <div className={cx("grid gap-1.5 sm:gap-2.5", options.length === 3 ? "grid-cols-3" : "grid-cols-2")}>
        {options.map(({ value, title, compact, icon: Icon }) => {
          const active = value === selected;
          return (
            <label
              key={value}
              className={cx(
                "relative flex min-h-11 min-w-0 cursor-pointer items-center justify-center gap-1.5 rounded-[8px] border px-1.5 py-2.5 text-center text-[13px] leading-5 transition-colors has-focus-visible:outline-2 has-focus-visible:outline-offset-2 has-focus-visible:outline-[var(--color-ink)] max-[360px]:text-xs",
                Icon && "flex-col",
                active
                  ? "border-[var(--color-ink)] bg-[var(--color-canvas)] font-semibold"
                  : "border-[var(--color-border)] text-[var(--color-ink-secondary)] hover:border-[var(--color-border-strong)]",
              )}
            >
              {Icon && <Icon size={17} aria-hidden="true" />}
              <span className="flex items-center justify-center gap-1.5">
                <input
                  name={uid}
                  type="radio"
                  value={value}
                  checked={active}
                  aria-label={title}
                  aria-describedby={hint ? `${uid}-detail` : undefined}
                  className={cx("size-3.5 shrink-0 accent-[var(--color-ink)]", Icon && "max-[380px]:absolute max-[380px]:top-2 max-[380px]:left-2")}
                  onChange={() => onChange(value)}
                />
                {compact ? (
                  <>
                    <span className="sm:hidden">{compact}</span>
                    <span className="hidden sm:inline">{title}</span>
                  </>
                ) : title}
              </span>
            </label>
          );
        })}
      </div>
      {hint && (
        <p id={`${uid}-detail`} className="mt-2 text-xs leading-5 text-[var(--color-ink-secondary)]" aria-live="polite">{hint}</p>
      )}
    </fieldset>
  );
}
