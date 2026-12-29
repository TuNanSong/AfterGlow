import { useId, useLayoutEffect, useRef, useState } from "react";
import { Search, X } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { cx } from "../lib/utils";
import { Modal } from "./ui";

export interface CommandAction {
  id: string;
  label: string;
  hint?: string;
  keywords: string;
  icon: LucideIcon;
  run: () => void;
}

export function CommandPalette({ actions, onClose }: { actions: CommandAction[]; onClose: () => void }) {
  const [query, setQuery] = useState("");
  const [index, setIndex] = useState(-1);
  const keyboardChoice = useRef(false);
  const listId = useId();
  const options = useRef<HTMLDivElement>(null);
  const fromPointer = useRef(false);
  const term = query.trim().toLowerCase();
  // Freeze the visible roster for this opening. Finishing a check-in or
  // reconnecting must not insert a different operation under a pointer or
  // keyboard selection. Only a currently available command can execute.
  const [roster] = useState(() => actions.map(({ id, label, hint, icon, keywords }) =>
    ({ id, label, hint, icon, keywords })));
  const matches = roster.filter(item =>
    [item.label, item.hint, item.keywords].some(text => text?.toLowerCase().includes(term)),
  ).map(item => ({
    ...item, command: actions.find(current => current.id === item.id && current.label === item.label),
  }));
  const active = matches[Math.min(index, matches.length - 1)];

  useLayoutEffect(() => {
    // Mouse movement must not move the row out from under the pointer.
    if (!active || fromPointer.current) return;
    options.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({
      block: "nearest", inline: "nearest", behavior: "instant",
    });
  }, [active?.id, query]);

  return (
    <Modal open onClose={onClose} title="快速跳转" headless>
      <div className="flex items-center gap-3 bg-[var(--paper)] py-1.5 pr-2 pl-4">
        <Search size={16} className="shrink-0 text-[#646875]" aria-hidden="true" />
        <input
          role="combobox"
          aria-label="搜索快捷操作"
          aria-expanded="true"
          aria-autocomplete="list"
          aria-controls={listId}
          aria-activedescendant={active ? listId + "-" + active.id : undefined}
          autoComplete="off"
          className="min-h-11 min-w-0 flex-1 border-0 bg-transparent text-base text-[#14161f] outline-none placeholder:text-[#646875] sm:text-sm"
          value={query}
          placeholder="搜索页面或操作"
          onChange={(event) => {
            fromPointer.current = false;
            setQuery(event.target.value);
            keyboardChoice.current = false;
            setIndex(event.target.value.trim() ? 0 : -1);
          }}
          onKeyDown={(event) => {
            if (event.nativeEvent.isComposing || event.keyCode === 229 || !matches.length) return;
            if (event.key === "ArrowDown" || event.key === "ArrowUp") {
              event.preventDefault();
              const delta = event.key === "ArrowDown" ? 1 : -1;
              fromPointer.current = false;
              keyboardChoice.current = true;
              setIndex(current => current < 0 ? (delta === 1 ? 0 : matches.length - 1)
                : (current + delta + matches.length) % matches.length);
            } else if (event.key === "Enter") {
              event.preventDefault();
              // A blank input or pointer hover must never reset a check-in timer.
              if (!active || event.repeat || fromPointer.current) return;
              if (!keyboardChoice.current && (!term || active.id === "act-checkin")) return;
              active.command?.run();
            }
          }}
        />
        <button
          type="button"
          aria-label="关闭快速跳转"
          className="flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-[#646875] hover:bg-[#f2ede4]"
          onClick={onClose}
        >
          <X size={17} className="sm:hidden" aria-hidden="true" />
          <kbd className="hidden rounded-[5px] border border-[rgba(20,22,31,0.12)] bg-[#f9f6f0] px-1.5 py-0.5 text-[10.5px] sm:inline">Esc</kbd>
        </button>
      </div>
      <div
        id={listId}
        ref={options}
        role="listbox"
        aria-label="快捷操作"
        className="scrollbar-thin max-h-[min(20rem,calc(100dvh-10rem))] overflow-y-auto overscroll-contain p-1.5"
      >
        {matches.map((item, idx) => {
          const Icon = item.icon;
          const selected = active === item;
          return (
            <div
              key={item.id}
              id={listId + "-" + item.id}
              role="option"
              aria-selected={selected}
              aria-disabled={!item.command || undefined}
              onPointerMove={event => {
                if (event.pointerType !== "mouse" || selected) return;
                fromPointer.current = true;
                keyboardChoice.current = false;
                setIndex(idx);
              }}
              onMouseDown={event => event.preventDefault()}
              onClick={item.command?.run}
              className={cx(
                "flex min-h-11 w-full items-center gap-3 rounded-[7px] px-3 py-2 text-left text-[13px]",
                item.command ? "cursor-pointer" : "cursor-default opacity-60",
                selected ? "bg-[#f2ede4] font-medium text-[#14161f]" : "text-[#4a4e5c] hover:bg-[#f9f6f0]",
              )}
            >
              <Icon size={15} className="shrink-0" aria-hidden="true" />
              <span className="min-w-0 flex-1">{item.label}</span>
              {(item.hint || !item.command) && <span className="max-w-[52%] text-right text-xs text-[#646875]">{item.command ? item.hint : "暂不可用"}</span>}
            </div>
          );
        })}
      </div>
      {!matches.length && <p role="status" className="py-8 text-center text-sm text-[#646875]">没有匹配的操作</p>}
      <div className="hidden bg-[#f9f6f0]/80 px-4 py-2 text-[11px] text-[#646875] sm:block">
        ↑↓ 选择 · ↵ 执行
      </div>
    </Modal>
  );
}
