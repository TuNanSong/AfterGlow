// Native scroll margins handle ordinary focus changes. Some browsers consider
// a textarea's caret visible even when the fixed mobile navigation covers it.
export function watchPageFocus(main: HTMLElement, header: HTMLElement, bottomBar: HTMLElement) {
  const viewport = window.visualViewport;
  let frame = 0;
  let settle = 0;
  let keyAt = -Infinity;
  let focusAt = -Infinity;
  let initialHeight = 0;

  function cancel() {
    keyAt = focusAt = -Infinity;
    window.cancelAnimationFrame(frame);
    window.clearTimeout(settle);
  }

  function reveal(target: HTMLElement) {
    window.cancelAnimationFrame(frame);
    frame = window.requestAnimationFrame(() => {
      if (document.activeElement !== target || !main.contains(target) ||
          target.closest('[inert], [role="dialog"], [aria-modal="true"]')) return;
      const field = target.getBoundingClientRect();
      const nav = bottomBar.getBoundingClientRect();
      const start = viewport?.offsetTop ?? 0;
      const end = start + (viewport?.height ?? window.innerHeight);
      // The measured bar includes the device safe area and disappears on desktop.
      const top = Math.max(start, header.getBoundingClientRect().bottom) + 8;
      const compose = main.querySelector<HTMLElement>(".vault-create");
      const dock = compose && !compose.contains(target) && getComputedStyle(compose).position === "fixed" && compose.offsetHeight
        ? compose.getBoundingClientRect().top : end;
      const bottom = Math.min(nav.height ? nav.top : end, end, dock) - 8;
      if (!field.height || !field.width || bottom <= top) return;
      if (field.height > bottom - top && field.top <= top && field.bottom >= bottom) return;
      const dy = field.top < top ? field.top - top : Math.max(0, field.bottom - bottom);
      if (Math.abs(dy) > 1) window.scrollBy({ top: Math.round(dy), behavior: "instant" });
    });
  }

  function onKey(event: KeyboardEvent) {
    if (event.key === "Tab" || event.key.startsWith("Arrow") || event.key === "Home" || event.key === "End") {
      keyAt = performance.now();
    }
  }

  function onFocus(event: FocusEvent) {
    if (!(event.target instanceof HTMLElement)) return;
    const keyboard = performance.now() - keyAt < 200;
    cancel();
    focusAt = performance.now();
    initialHeight = viewport?.height ?? window.innerHeight;
    if (keyboard) reveal(event.target);
  }

  function onResize() {
    window.clearTimeout(settle);
    const target = document.activeElement;
    if (!(target instanceof HTMLElement) || !main.contains(target) ||
        !target.matches("textarea, input, [contenteditable=true]") ||
        performance.now() - focusAt > 1500 || (viewport && viewport.scale !== 1)) return;
    // Only react to a keyboard-sized reduction immediately after editing starts.
    // Ordinary pointer clicks, page scrolling and address-bar motion stay native.
    if (initialHeight - (viewport?.height ?? window.innerHeight) > 80) {
      settle = window.setTimeout(() => reveal(target), 120);
    }
  }

  const resizeTarget = viewport ?? window;
  document.addEventListener("keydown", onKey, true);
  main.addEventListener("focusin", onFocus);
  resizeTarget.addEventListener("resize", onResize);
  const gestures = ["pointerdown", "wheel", "touchmove"] as const;
  for (const name of gestures) document.addEventListener(name, cancel, { capture: true, passive: true });
  return () => {
    cancel();
    document.removeEventListener("keydown", onKey, true);
    main.removeEventListener("focusin", onFocus);
    resizeTarget.removeEventListener("resize", onResize);
    for (const name of gestures) document.removeEventListener(name, cancel, true);
  };
}
