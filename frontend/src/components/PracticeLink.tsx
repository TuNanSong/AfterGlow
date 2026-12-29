import type { ReactNode } from "react";
import { ArrowUpRight } from "lucide-react";

// Keep the form and its intended destination in the originating tab only.
// The standalone sample never receives a name, secret, return URL or opener.
export function PracticeLink({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <a href="/practice#preview" target="_blank" rel="noopener noreferrer"
      aria-description="在新标签页试读，关闭后继续" title="在新标签页试读，关闭后继续" className={className}>
      {children}<ArrowUpRight size={14} className="ml-1" aria-hidden="true" />
    </a>
  );
}
