/**
 * The dashboard definition as the UI sees it, and the pure functions that make one drawable. The
 * types mirror `internal/dashboard`; docs/dashboards.md is normative, and the server validates.
 */

/** The grid is twelve columns wide, as `dashboard.Columns` says. */
export const COLUMNS = 12;

/** Widget kinds this build draws. */
export type WidgetType =
  | "timeseries"
  | "query_value"
  | "toplist"
  | "table"
  | "heatmap"
  | "note"
  | "monitor_summary"
  | "alert_value"
  | "service_summary";

/** A monitor status as the monitor API spells it. */
export type MonitorStatusName = "OK" | "WARN" | "ALERT" | "NO_DATA";

/**
 * What a monitor_summary lists. `tag` and `q` mean what the monitor list's `?tag=` and `?q=` mean;
 * `status` is a set, because "triggered" is three statuses (docs/dashboards.md).
 */
export interface MonitorSummaryFilter {
  tag?: string;
  status?: MonitorStatusName[];
  q?: string;
}

/** How a timeseries draws a line. */
export type Display = "line" | "area" | "bars" | "points";

/** How a line collapses to the one number a query_value or cell shows. */
export type Reducer = "last" | "avg" | "sum" | "min" | "max";

/**
 * Every reducer this build can apply. A map, so that the compiler requires an entry for each: an
 * array missing one would compile, and [[isReducer]] would refuse it.
 */
const REDUCERS = {
  last: true,
  avg: true,
  sum: true,
  min: true,
  max: true,
} satisfies Record<Reducer, true>;

/**
 * Whether this build can apply `v`: a stored definition may name a reducer it has never heard of.
 */
export function isReducer(v: string | undefined): v is Reducer {
  return v !== undefined && Object.hasOwn(REDUCERS, v);
}

/** A conditional format's comparison. */
export type Op = ">" | ">=" | "<" | "<=" | "=" | "!=";

/** Where a widget sits, in grid cells rather than pixels. */
export interface Layout {
  x: number;
  y: number;
  w: number;
  h: number;
}

/** One thing a widget asks for. */
export interface DashboardQuery {
  q: string;
  name?: string;
  display?: Display;
  reducer?: Reducer;
}

/** A chart's vertical axis. */
export interface YAxis {
  min?: number;
  max?: number;
  /** A label, not a conversion: "req/s", "ms", "%". */
  unit?: string;
  /** "linear" (the default) or "log". */
  scale?: string;
}

/** Colours a value that compares true. */
export interface ConditionalFormat {
  op: Op;
  value: number;
  /** A palette name, not CSS — see [[conditionalColor]]. */
  color: string;
}

/** One widget of a dashboard. */
export interface Widget {
  id: string;
  type: WidgetType;
  title?: string;
  layout: Layout;
  queries?: DashboardQuery[];
  yaxis?: YAxis;
  precision?: number;
  conditional_formats?: ConditionalFormat[];
  limit?: number;
  markdown?: string;
  /** What a monitor_summary lists. */
  monitor_filter?: MonitorSummaryFilter;
  /** The monitor an alert_value shows, by uid. */
  monitor_uid?: string;
  /** A service_summary's environment; empty is every one. */
  env?: string;
}

/** One selector on the variable bar. */
export interface TemplateVar {
  /** What queries write as `$name`. */
  name: string;
  /** The tag key whose values the selector offers. */
  tag: string;
  /** Selected when the URL says nothing; "*" or empty means every value. */
  default?: string;
}

/** A dashboard definition. */
export interface Dashboard {
  uid?: string;
  title: string;
  description?: string;
  template?: boolean;
  template_vars?: TemplateVar[];
  widgets: Widget[];
}

/** A dashboard as the API serves it: the definition plus the database's columns. */
export interface StoredDashboard extends Dashboard {
  id: number;
  provisioned: boolean;
  created_at: string;
  updated_at: string;
}

/**
 * The widgets top to bottom, then left to right. The DOM and tab order follow it, since the
 * definition's order means nothing visually.
 */
export function widgetsInReadingOrder(widgets: readonly Widget[]): Widget[] {
  return [...widgets].sort(
    (a, b) =>
      a.layout.y - b.layout.y ||
      a.layout.x - b.layout.x ||
      a.id.localeCompare(b.id),
  );
}

/**
 * The CSS grid placement for a widget, counted from 1. Out-of-range values are clamped, for a
 * definition that the server has not checked yet.
 */
export function gridArea(layout: Layout): {
  gridColumn: string;
  gridRow: string;
} {
  const w = Math.min(Math.max(layout.w, 1), COLUMNS);
  const x = Math.min(Math.max(layout.x, 0), COLUMNS - w);
  const h = Math.max(layout.h, 1);
  const y = Math.max(layout.y, 0);
  return {
    gridColumn: `${x + 1} / span ${w}`,
    gridRow: `${y + 1} / span ${h}`,
  };
}

/** How many rows the grid needs to hold every widget. */
export function gridRows(widgets: readonly Widget[]): number {
  return widgets.reduce(
    (rows, w) =>
      Math.max(rows, Math.max(w.layout.y, 0) + Math.max(w.layout.h, 1)),
    0,
  );
}

/**
 * Reduces a line to one number. Nulls are skipped: an empty bucket was not measured, and is not
 * zero. A line that is all null gives null.
 */
export function reduceSeries(
  points: readonly (number | null)[],
  reducer: Reducer,
): number | null {
  const values: number[] = [];
  for (const p of points) if (p !== null && Number.isFinite(p)) values.push(p);
  if (values.length === 0) return null;
  switch (reducer) {
    case "last":
      return values[values.length - 1] ?? null;
    case "sum":
      return values.reduce((a, b) => a + b, 0);
    case "avg":
      return values.reduce((a, b) => a + b, 0) / values.length;
    case "min":
      return Math.min(...values);
    case "max":
      return Math.max(...values);
    default:
      // A stored definition can name a reducer this build does not know.
      return null;
  }
}

/**
 * The first conditional format that matches, in the author's order, so that the rules read as a
 * cascade.
 */
export function matchConditionalFormat(
  value: number | null,
  formats: readonly ConditionalFormat[] | undefined,
): ConditionalFormat | undefined {
  if (value === null || !formats) return undefined;
  return formats.find((f) => {
    switch (f.op) {
      case ">":
        return value > f.value;
      case ">=":
        return value >= f.value;
      case "<":
        return value < f.value;
      case "<=":
        return value <= f.value;
      case "=":
        return value === f.value;
      case "!=":
        return value !== f.value;
    }
  });
}

/**
 * The metric a query selects, read off its text. A heuristic, for the variable bar's dropdown:
 * being wrong costs an empty list.
 */
export function queryMetric(q: string): string | undefined {
  return /(?:^|[\s(])[a-z0-9_]+:([a-zA-Z0-9._\-/]+)\s*\{/.exec(q)?.[1];
}

/**
 * The first metric a dashboard's widgets query. Not a union, which would offer combinations that
 * select nothing.
 */
export function firstMetric(widgets: readonly Widget[]): string | undefined {
  for (const w of widgetsInReadingOrder(widgets)) {
    for (const q of w.queries ?? []) {
      const metric = queryMetric(q.q);
      if (metric) return metric;
    }
  }
  return undefined;
}
