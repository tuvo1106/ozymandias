import { NavLink } from "react-router";

const TABS = [
  { to: "/metrics/explorer", label: "Explorer" },
  { to: "/metrics/summary", label: "Summary" },
] as const;

/** The Metrics section's pages. */
export function MetricsTabs() {
  return (
    <nav aria-label="Metrics pages" className="flex gap-1 border-b border-line text-sm">
      {TABS.map((t) => (
        <NavLink
          key={t.to}
          to={t.to}
          className={({ isActive }) =>
            `-mb-px border-b-2 px-3 py-1.5 ${
              isActive ? "border-accent font-medium" : "border-transparent text-mute hover:text-ink"
            }`
          }
        >
          {t.label}
        </NavLink>
      ))}
    </nav>
  );
}
