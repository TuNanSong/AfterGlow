import { lazy, Suspense, useRef } from "react";
import type { KeyboardEvent } from "react";
import { WatchNav } from "../components/SectionNav";
import { useSearchParams } from "react-router-dom";
import { cx } from "../lib/utils";
import Workbench from "./Workbench";

const Governance = lazy(() => import("./Governance"));
const CloudDeploy = lazy(() => import("./CloudDeploy"));

export type SystemTab = "general" | "security" | "deploy";

const systemTabs: Array<{ id: SystemTab; label: string }> = [
  { id: "general", label: "常规与周期" },
  { id: "security", label: "安全体检" },
  { id: "deploy", label: "服务器部署" },
];

export default function SystemHub({ defaultTab = "general" }: { defaultTab?: SystemTab }) {
  const [params, setParams] = useSearchParams();
  const raw = params.get("tab");
  const activeTab: SystemTab =
    raw === "general" || raw === "security" || raw === "deploy" ? raw : defaultTab;
  const mobileTabRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const desktopTabRefs = useRef<Array<HTMLButtonElement | null>>([]);

  function switchTab(next: SystemTab) {
    if (next === activeTab) return;
    const nextParams = new URLSearchParams(params);
    nextParams.set("tab", next);
    nextParams.delete("section");
    setParams(nextParams, { replace: false });
  }

  function handleTabKeyDown(
    event: KeyboardEvent<HTMLButtonElement>,
    index: number,
    orientation: "horizontal" | "vertical",
  ) {
    const prevKey = orientation === "vertical" ? "ArrowUp" : "ArrowLeft";
    const nextKey = orientation === "vertical" ? "ArrowDown" : "ArrowRight";
    let nextIdx = -1;
    if (event.key === nextKey) nextIdx = (index + 1) % systemTabs.length;
    else if (event.key === prevKey) nextIdx = (index - 1 + systemTabs.length) % systemTabs.length;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = systemTabs.length - 1;
    if (nextIdx !== -1) {
      event.preventDefault();
      switchTab(systemTabs[nextIdx].id);
      const refList = orientation === "vertical" ? desktopTabRefs : mobileTabRefs;
      requestAnimationFrame(() => {
        const tab = refList.current[nextIdx];
        if (tab?.getAttribute("aria-selected") === "true") tab.focus();
      });
    }
  }

  return (
    <div className="space-y-6">
      <WatchNav />

      <div className="grid min-w-0 grid-cols-[minmax(0,1fr)] items-start gap-6 lg:grid-cols-[174px_minmax(0,1fr)] lg:gap-10">
        <div
          role="tablist"
          aria-label="设置子项"
          className="ag-switcher lg:hidden"
        >
          {systemTabs.map((tab, idx) => {
            const active = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                ref={(el) => { mobileTabRefs.current[idx] = el; }}
                id={`system-tab-m-${tab.id}`}
                type="button"
                role="tab"
                aria-selected={active}
                aria-controls={active ? `system-panel-${tab.id}` : undefined}
                tabIndex={active ? 0 : -1}
                onClick={() => switchTab(tab.id)}
                onKeyDown={(e) => handleTabKeyDown(e, idx, "horizontal")}
              >
                {tab.label}
              </button>
            );
          })}
        </div>

        {/* Desktop sticky left-rail sidebar */}
        <aside className="hidden lg:sticky lg:top-20 lg:block">
          <div role="tablist" aria-label="设置导航" aria-orientation="vertical" className="space-y-1">
            {systemTabs.map((tab, idx) => {
              const active = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  ref={(el) => { desktopTabRefs.current[idx] = el; }}
                  id={`system-tab-d-${tab.id}`}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  aria-controls={active ? `system-panel-${tab.id}` : undefined}
                  tabIndex={active ? 0 : -1}
                  onClick={() => switchTab(tab.id)}
                  onKeyDown={(e) => handleTabKeyDown(e, idx, "vertical")}
                  className={cx(
                    "group relative block min-h-11 w-full rounded-[9px] px-3.5 py-2.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#14161f]/60",
                    active
                      ? "bg-[#f2ede4] text-[#14161f]"
                      : "text-[#4a4e5c] hover:bg-[#f2ede4]/55 hover:text-[#14161f]",
                  )}
                >
                  {active && (
                    <span
                      aria-hidden="true"
                      className="absolute bottom-2.5 left-0 top-2.5 w-[2.5px] rounded-full bg-[#14161f]"
                    />
                  )}
                  <div className={cx("text-[13.5px]", active ? "font-medium text-[#14161f]" : "font-normal")}>
                    {tab.label}
                  </div>
                </button>
              );
            })}
          </div>
        </aside>

        <div
          id={`system-panel-${activeTab}`}
          role="tabpanel"
          aria-label={systemTabs.find(tab => tab.id === activeTab)?.label}
          className="min-w-0"
        >
          <Suspense fallback={
            <div role="status" className="space-y-6">
              <span className="sr-only">正在读取设置</span>
              <div aria-hidden="true" className="h-10 w-40 rounded bg-[#ede8de]" />
              <div aria-hidden="true" className="h-48 rounded-[10px] border border-[var(--rule)] bg-[#fffefb]" />
            </div>
          }>
            {activeTab === "general" ? <Workbench /> : activeTab === "security" ? <Governance /> : <CloudDeploy />}
          </Suspense>
        </div>
      </div>
    </div>
  );
}
