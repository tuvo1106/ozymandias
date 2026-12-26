import { NavLink } from "react-router";
import { tabClass } from "../../ui/Panel";

const TABS = [
  { to: "/metrics/explorer", label: "Explorer" },
  { to: "/metrics/summary", label: "Summary" },
] as const;

/** The Metrics section's pages. */
export function MetricsTabs() {
  return (
    <nav aria-label="Metrics pages" className="flex gap-1">
      {TABS.map((t) => (
        <NavLink key={t.to} to={t.to} className={tabClass}>
          {t.label}
        </NavLink>
      ))}
    </nav>
  );
}
