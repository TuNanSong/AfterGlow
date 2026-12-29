import { lazy, Suspense, useRef } from "react";
import type { KeyboardEvent } from "react";
import { useSearchParams } from "react-router-dom";
import { Loading } from "../components/ui";

import Recipients from "./Recipients";

const Witnesses = lazy(() => import("./Witnesses"));

export type PeopleTab = "recipients" | "witnesses";

const PEOPLE_TABS: Array<{ id: PeopleTab; label: string }> = [
  { id: "recipients", label: "接收人" },
  { id: "witnesses", label: "见证人" },
];

export default function PeopleHub({ defaultTab = "recipients" }: { defaultTab?: PeopleTab }) {
  const [params, setParams] = useSearchParams();
  const raw = params.get("tab");
  const activeTab: PeopleTab = raw === "witnesses" || raw === "recipients" ? raw : defaultTab;
  const tabRefs = useRef<Array<HTMLButtonElement | null>>([]);

  function switchTab(next: PeopleTab) {
    const nextParams = new URLSearchParams(params);
    nextParams.set("tab", next);
    setParams(nextParams, { replace: false });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    let nextIndex = -1;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % PEOPLE_TABS.length;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + PEOPLE_TABS.length) % PEOPLE_TABS.length;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = PEOPLE_TABS.length - 1;
    if (nextIndex !== -1) {
      event.preventDefault();
      switchTab(PEOPLE_TABS[nextIndex].id);
      tabRefs.current[nextIndex]?.focus();
    }
  }


  return (
    <div className="space-y-6">
      <div className="ag-sections" role="tablist" aria-label="托付分区">
          {PEOPLE_TABS.map((tab, idx) => {
            const selected = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                ref={(el) => { tabRefs.current[idx] = el; }}
                id={`people-tab-${tab.id}`}
                type="button"
                role="tab"
                aria-selected={selected}
                aria-controls={selected ? `people-panel-${tab.id}` : undefined}
                tabIndex={selected ? 0 : -1}
                onClick={() => switchTab(tab.id)}
                onKeyDown={(e) => handleTabKeyDown(e, idx)}
              >
                {tab.label}
              </button>
            );
          })}
      </div>

      <div
        id={`people-panel-${activeTab}`}
        role="tabpanel"
        aria-labelledby={`people-tab-${activeTab}`}
      >
        <Suspense fallback={<Loading />}>
          {activeTab === "recipients" ? <Recipients /> : <Witnesses />}
        </Suspense>
      </div>
    </div>
  );
}
