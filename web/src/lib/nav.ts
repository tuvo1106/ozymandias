/** The product's navigation: the sections of the sidebar. */

/** One top-level section of the UI. */
export interface NavItem {
  /** Label shown in the sidebar. */
  label: string;
  /** Route path; every path under it belongs to this section. */
  path: string;
  /** The icon, as the `d` of one path stroked on a 20 by 20 grid. */
  icon: string;
  /** One sentence on what the section will do. */
  description: string;
}

/** Sidebar sections, in display order. */
export const NAV_ITEMS: readonly NavItem[] = [
  {
    label: "Metrics",
    path: "/metrics",
    icon: "M3 15l4-6 4 3 6-8",
    description: "Explore any metric: pick a name, filter by tags, group, and chart it over time.",
  },
  {
    label: "Dashboards",
    path: "/dashboards",
    icon: "M3 3h6v8H3zM11 3h6v4h-6zM11 9h6v8h-6zM3 13h6v4H3z",
    description: "Saved grids of widgets, provisioned from git, with template variables and a shared crosshair.",
  },
  {
    label: "Logs",
    path: "/logs",
    icon: "M3 5h14M3 10h14M3 15h9",
    description: "Search, facet and live-tail logs from every app and container.",
  },
  {
    label: "APM",
    path: "/apm",
    icon: "M3 4h9M6 10h9M9 16h8",
    description: "Services, traces, flame graphs and the service map — with logs one click from any span.",
  },
  {
    label: "Monitors",
    path: "/monitors",
    icon: "M10 3a5 5 0 0 1 5 5v4l2 3H3l2-3V8a5 5 0 0 1 5-5zM8 17h4",
    description: "Alert on any query, with hysteresis, no-data detection and notifications.",
  },
];

/** Shown only when ozyd has auth on: without it there are no keys. */
export const KEYS_ITEM: NavItem = {
  label: "API keys",
  path: "/keys",
  icon: "M8 12a4 4 0 1 1 3-1.4L17 16v2h-3v-2h-2l-2-2",
  description: "What each API key sent, what it was refused, and how near it is to its limits.",
};

/**
 * Returns the section a pathname belongs to, or undefined for paths outside
 * every section. Matches whole path segments: "/logs/x" is in Logs,
 * "/logsearch" is not.
 */
export function findNavItem(pathname: string): NavItem | undefined {
  return NAV_ITEMS.find((item) => pathname === item.path || pathname.startsWith(item.path + "/"));
}
