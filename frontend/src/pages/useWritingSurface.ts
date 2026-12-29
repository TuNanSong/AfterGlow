import { useLayoutEffect, useRef, useState } from "react";

// Use the text node under the visible part of the letter. In the absence of
// a caret API, restore the viewport but keep focus off an invisible caret.
function visibleCaret(reader: HTMLElement, paper: HTMLElement): number | "end" | undefined {
  const viewport = reader.getBoundingClientRect();
  const sheet = paper.getBoundingClientRect();
  const line = parseFloat(getComputedStyle(paper).lineHeight);
  if (sheet.bottom <= viewport.bottom + line / 3) return "end";
  const x = sheet.left + 3;
  const y = Math.min(viewport.bottom - line, viewport.top + 2.5 * line);
  const caret = document.caretPositionFromPoint?.(x, y);
  const range = caret ? null : document.caretRangeFromPoint?.(x, y);
  const node = caret?.offsetNode ?? range?.startContainer;
  if (node?.nodeType !== Node.TEXT_NODE || node !== paper.firstChild) return;
  return caret?.offset ?? range?.startOffset;
}

export type Passage = { start: number; end: number; offset: number };

// Preserve the reading position when the same letter is opened for editing.
// Never copy the text into a measurement node or browser storage.
export function useWritingSurface(enabled: boolean, id: string | undefined, preview = false) {
  const body = useRef<HTMLTextAreaElement>(null);
  const [position, setPosition] = useState<{
    top: number; width: number; font: string; start: number; end: number; direction: "forward" | "backward" | "none";
  } | null>(null);
  // Opening the keyboard can shrink the viewport after focus. The taller
  // pre-keyboard viewport may have clamped a scroll near the last line.
  const returnTarget = useRef<{ top: number; start: number; end: number; until: number } | null>(null);
  const reflowOffset = useRef<number | null>(null);

  function pause() {
    const field = body.current;
    const scroller = field?.closest<HTMLElement>(".print-modal-body");
    if (!scroller || !field) return;
    reflowOffset.current = null;
    setPosition({
      top: scroller.scrollTop, width: field.clientWidth, font: getComputedStyle(field).fontSize,
      start: field.selectionStart, end: field.selectionEnd, direction: field.selectionDirection,
    });
  }

  // Use the visible proof before it is unmounted. The editor and proof have
  // matching line boxes, so this also works after rotation or a type change.
  function measureReturn(paper?: HTMLElement | null) {
    const text = paper?.firstChild;
    if (!position || !paper || !text || text.nodeType !== Node.TEXT_NODE) return;
    if (paper.clientWidth === position.width && getComputedStyle(paper).fontSize === position.font) return;
    const caret = document.createRange();
    const index = Math.min(position.start, (text as Text).length);
    caret.setStart(text, index);
    caret.collapse(true);
    const line = caret.getClientRects()[0];
    if (line) reflowOffset.current = line.top - paper.getBoundingClientRect().top;
  }
  function restore(passage?: Passage) {
    const field = body.current;
    const scroller = field?.closest<HTMLElement>(".print-modal-body");
    if (!scroller || !field || !position) return;
    field.focus({ preventScroll: true });
    const { start, end } = passage ?? position;
    field.setSelectionRange(start, end, passage ? "forward" : position.direction);
    const origin = scroller.scrollTop + field.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    const offset = passage?.offset ?? reflowOffset.current;
    reflowOffset.current = null;
    const top = offset === null ? position.top : origin + offset - Math.min(96, scroller.clientHeight * .24);
    scroller.scrollTop = top;
    returnTarget.current = scroller.scrollTop + 1 < top ? { start, end, top, until: performance.now() + 1600 } : null;
    setPosition(null);
  }
  const fromReader = useRef<{ id: string; offset: number; caret?: number | "end"; atStart?: boolean } | null>(null);
  function rememberPosition(button: HTMLElement, itemID: string) {
    const panel = button.closest('[role="dialog"]');
    const reader = panel?.querySelector<HTMLElement>(".print-modal-body");
    const paper = reader?.querySelector<HTMLElement>(".vault-reading");
    fromReader.current = reader && paper && reader.scrollTop > 24
      ? {
          id: itemID,
          offset: (reader.getBoundingClientRect().top - paper.getBoundingClientRect().top) / Math.max(1, paper.offsetHeight),
          caret: visibleCaret(reader, paper),
        } : paper?.closest("[data-letter-page]") ? { id: itemID, atStart: true, offset: 0, caret: 0 } : null;
  }

  useLayoutEffect(() => {
    const field = body.current;
    const scroller = field?.closest<HTMLElement>(".print-modal-body");
    if (enabled && preview) return;
    if (!enabled || !field || !scroller) { setPosition(null); return; }
    const viewport = window.visualViewport;
    const panel = scroller.closest<HTMLElement>(".print-modal-panel");
    const backdrop = panel?.parentElement;
    const nativeSizing = CSS.supports("field-sizing", "content");
    const resizeField = () => {
      if (nativeSizing) return;
      const old = scroller.scrollTop;
      field.style.height = "0px";
      // The native input event can precede React restoring the blank-page
      // prompt. Keep an empty field sized by CSS instead of pinning the old
      // minimum in an inline height when the last character is deleted.
      if (field.value) {
        const style = getComputedStyle(field);
        const border = parseFloat(style.borderTopWidth) + parseFloat(style.borderBottomWidth);
        field.style.height = (field.scrollHeight + border) + "px";
      }
      scroller.scrollTop = old;
    };
    const revealEnd = () => {
      if (document.activeElement !== field || field.selectionStart !== field.value.length) return;
      const bottom = field.getBoundingClientRect().bottom;
      const available = scroller.getBoundingClientRect().bottom;
      if (bottom > available && field.scrollHeight > scroller.clientHeight * .7) {
        const line = parseFloat(getComputedStyle(field).lineHeight);
        // A paste or keyboard can move the end by many screens. For a short
        // draft the lower edge may only be minimum padding, not the last line.
        const filled = field.scrollHeight > parseFloat(getComputedStyle(field).minHeight) + 2;
        if (field.value.length && (filled || bottom - available < line * 3)) {
          scroller.scrollTop += bottom - available + Math.min(line, scroller.clientHeight / 5);
        }
      }
    };
    // Leave room to write the opening lines even with a short keyboard viewport.
    const tools = field.form?.querySelector<HTMLElement>(".public-writing-tools");
    let focusFrame = 0;
    const revealWritingArea = () => {
      if (document.activeElement !== field) return;
      const view = scroller.getBoundingClientRect();
      const rect = field.getBoundingClientRect();
      const top = rect.top;
      const line = parseFloat(getComputedStyle(field).lineHeight);
      if (tools) {
        if (top > view.bottom - line * 1.75) scroller.scrollTop += top - view.top - tools.offsetHeight - 8;
      } else if (view.height < 390) {
        // For a short note keep the entire writing area in view. A
        // selection of the last word has a start before the end caret.
        if (rect.height <= view.height && (top < view.top || rect.bottom > view.bottom)) {
          scroller.scrollTop += top - view.top - Math.min(12, (view.height - rect.height) / 2);
        } else if (field.selectionStart === 0 && top > view.bottom - line * 3.25) {
          scroller.scrollTop += top - view.top - 12;
        } else if (field.value && field.selectionEnd === field.value.length && rect.bottom > view.bottom) {
          scroller.scrollTop += rect.bottom - view.bottom + Math.min(8, line / 4);
        }
      }
    };
    const onFocus = () => {
      if (!nativeSizing) resizeField();
      cancelAnimationFrame(focusFrame);
      focusFrame = requestAnimationFrame(revealWritingArea);
    };
    let viewHeight = viewport?.height ?? 0;
    let viewportFrame = 0;
    const resizeViewport = () => {
      if (!backdrop || !viewport || viewport.scale !== 1) return;
      backdrop.toggleAttribute("data-compact-writing", viewport.height <= 480);
      backdrop.style.setProperty("--writing-height", viewport.height + "px");
      backdrop.style.setProperty("--writing-offset", viewport.offsetTop + "px");
      if (viewHeight > viewport.height) {
        cancelAnimationFrame(viewportFrame);
        viewportFrame = requestAnimationFrame(() => {
          // Re-measure after applying the compact field height, even if
          // only the visual viewport changed (a software keyboard).
          resizeField();
          const target = returnTarget.current;
          if (target && performance.now() < target.until && document.activeElement === field &&
              field.selectionStart === target.start && field.selectionEnd === target.end) {
            scroller.scrollTop = target.top;
            if (scroller.scrollTop + 1 >= target.top) returnTarget.current = null;
          }
          revealWritingArea();
          revealEnd();
        });
      }
      viewHeight = viewport.height;
    };
    let frame = 0;
    const onInput = () => {
      returnTarget.current = null;
      resizeField();
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(revealEnd);
    };
    const observer = nativeSizing ? null : new ResizeObserver(resizeField);
    observer?.observe(scroller);
    field.addEventListener("input", onInput);
    field.addEventListener("focus", onFocus);
    viewport?.addEventListener("resize", resizeViewport);
    viewport?.addEventListener("scroll", resizeViewport);
    resizeViewport();
    resizeField();
    const position = fromReader.current;
    fromReader.current = null;
    if (position && id === position.id) {
      const end = position.caret === "end";
      if (position.caret === undefined) {
        panel?.querySelector<HTMLButtonElement>(".vault-paper-title")?.focus({ preventScroll: true });
      } else {
        const index = position.caret === "end" ? field.value.length : position.caret;
        field.focus({ preventScroll: true });
        field.setSelectionRange(index, index);
      }
      const origin = scroller.scrollTop + field.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
      const top = origin + position.offset * field.offsetHeight;
      scroller.scrollTop = position.atStart ? 0 : end ? Math.max(top, origin + field.offsetHeight - scroller.clientHeight + 8) : top;
    }
    return () => {
      cancelAnimationFrame(frame);
      cancelAnimationFrame(viewportFrame);
      cancelAnimationFrame(focusFrame);
      field.removeEventListener("focus", onFocus);
      observer?.disconnect();
      field.removeEventListener("input", onInput);
      viewport?.removeEventListener("resize", resizeViewport);
      viewport?.removeEventListener("scroll", resizeViewport);
      returnTarget.current = null;
      backdrop?.removeAttribute("data-compact-writing");
      backdrop?.style.removeProperty("--writing-height");
      backdrop?.style.removeProperty("--writing-offset");
    };
  }, [enabled, id, preview]);
  return { body, rememberPosition, pause, measureReturn, resume: () => restore(), restore, reviewing: position !== null, clearPause: () => setPosition(null) };
}
