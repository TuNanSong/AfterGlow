import { useId } from "react";
import { cx } from "../lib/utils";

// Preserve the prior textarea limit and the server's UTF-8 limit. A pasted
// explanation must stay intact so the writer can choose what to remove.
const MAX_NOTE_LENGTH = 170;

export function reviewNoteTooLong(value: string) {
  return value.length > MAX_NOTE_LENGTH || new TextEncoder().encode(value.trim()).length > 512;
}

export function PublicReviewNote({
  label, value, onChange, required, readOnly, placeholder,
}: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  required: boolean;
  readOnly: boolean;
  placeholder?: string;
}) {
  const id = useId();
  const invalid = reviewNoteTooLong(value);
  return (
    <div className="space-y-1.5">
      <div className="flex items-baseline justify-between gap-2">
        <label htmlFor={id} className="text-[13px] font-medium leading-5">
          {label}{required && <span aria-hidden="true" className="ml-0.5 text-[var(--color-danger)]">*</span>}
        </label>
        <span id={`${id}-length`} className={cx("text-xs tabular-nums", invalid ? "text-[var(--color-danger)]" : "text-[var(--color-ink-muted)]")}>
          {value.length} / {MAX_NOTE_LENGTH}
        </span>
      </div>
      <textarea
        id={id}
        className="input min-h-20 max-h-[min(14rem,42dvh)] [field-sizing:content]"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
        required={required}
        readOnly={readOnly}
        aria-invalid={invalid}
        aria-describedby={invalid ? `${id}-length ${id}-error` : `${id}-length`}
        rows={3}
      />
      {invalid && (
        <p id={`${id}-error`} role="alert" className="text-xs leading-5 text-[var(--color-danger)]">
          超出字数上限，请精简后再提交。
        </p>
      )}
    </div>
  );
}
