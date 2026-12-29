import { Link, useLocation } from "react-router-dom";

type Section = { to: string; label: string };

const vaultSections: Section[] = [
  { to: "/vault", label: "私密留存" },
  { to: "/public-legacy", label: "公开遗言" },
];

const watchSections: Section[] = [
  { to: "/notifications", label: "手机提醒" },
  { to: "/agents", label: "Mac 伴侣" },
  { to: "/settings", label: "设置" },
];

function SectionNav({ label, sections }: { label: string; sections: Section[] }) {
  const path = useLocation().pathname.replace(/\/+$/, "").toLowerCase();
  return (
    <nav aria-label={label} className="ag-sections">
      {sections.map(({ to, label: text }) =>
        path === to ? (
          <span key={to} aria-current="page">{text}</span>
        ) : (
          <Link key={to} to={to}>{text}</Link>
        ),
      )}
    </nav>
  );
}

export function VaultNav() {
  return <SectionNav label="信匣分区" sections={vaultSections} />;
}

export function WatchNav() {
  return <SectionNav label="守望分区" sections={watchSections} />;
}
