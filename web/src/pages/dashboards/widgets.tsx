/**
 * The widget types drawn from `/api/v1/query/batch`. Each takes its definition and one result per
 * query, with a hole where there is none, and never fetches (ADR-0018).
 */
import type { TimeRange } from "../../lib/timeRange";
import { useMemo } from "react";
import { TimeseriesChart } from "../../charts/TimeseriesChart";
import { alignSeries, formatValue, seriesLabel } from "../../lib/chartData";
import {
  isReducer,
  matchConditionalFormat,
  reduceSeries,
  type DashboardQuery,
  type Widget,
} from "../../lib/dashboard";
import type { BatchResult } from "../../lib/dashboardsApi";
import type { FormatColor } from "../../lib/dashboardEditor";
import type { SketchState } from "../../lib/useDashboards";
import type { Series } from "../../lib/metricsApi";
import type { Marker } from "../../lib/annotations";
import { lineColors, shortNames, type ColorMap, type LegendLine } from "../../lib/legend";
import { sparkPoints } from "../../lib/apmView";
import { WidgetFrame } from "./WidgetFrame";

/** What every widget renderer is given. */
export interface WidgetProps {
  widget: Widget;
  /** One entry per query the definition wrote; undefined where none arrived. */
  results: (BatchResult | undefined)[];
  /** The window the server evaluated, for a chart's x-axis. */
  xRange?: [number, number];
  /**
   * The range the dashboard asks for, for widgets that fetch for themselves and cannot wait for
   * xRange.
   */
  range?: TimeRange;
  /** Charts sharing this key share a cursor. */
  syncKey?: string;
  /**
   * The sketch behind a heatmap; no other widget has one. On the shared props because the renderer
   * table gives every widget the same.
   */
  sketch?: SketchState;
  /** Warnings the page has already said above the grid ([[sharedWarnings]]). */
  hiddenWarnings?: ReadonlySet<string>;
  /** Monitor transitions to mark on a timeseries, when the overlay is on. */
  markers?: Marker[];
  /** The dashboard's colour per tag value. */
  colorMap?: ColorMap;
}

/** The first error across a widget's queries, or undefined. Only one, as the box is small. */
function firstError(
  results: readonly (BatchResult | undefined)[],
): string | undefined {
  for (const r of results)
    if (r?.status === "error") return r.error ?? "this query was refused";
  return undefined;
}

/**
 * Whether every query is blank, so nothing was asked. The frame says "No query yet" and not "No
 * data".
 */
export function unasked(widget: Widget): boolean {
  return !(widget.queries ?? []).some((q) => q.q.trim() !== "");
}

/**
 * Whether this widget has heard back: "No data" before that would call the service silent. An
 * [[unasked]] one counts, or it would wait for ever.
 */
function answered(
  widget: Widget,
  results: readonly (BatchResult | undefined)[],
): boolean {
  return results.some((r) => r !== undefined) || unasked(widget);
}

/**
 * The complaint about a reducer this build cannot apply, if any. An error and not a warning, so
 * that it suppresses "No data": the service is reporting. The wording must hold for a toplist, a
 * table and a query_value.
 */
function reducerProblem(widget: Widget): string | undefined {
  const unknown = new Set<string>();
  for (const q of widget.queries ?? []) {
    if (q.reducer !== undefined && !isReducer(q.reducer))
      unknown.add(q.reducer);
  }
  if (unknown.size === 0) return undefined;
  const names = [...unknown].map((r) => `"${r}"`).join(", ");
  return `This build cannot apply ${unknown.size === 1 ? "a" : "the"} ${names} reducer${unknown.size === 1 ? "" : "s"}, so nothing is shown for ${unknown.size === 1 ? "that query" : "those queries"}.`;
}

/** Every warning across a widget's queries, deduplicated, less the hoisted ones. */
function allWarnings(
  results: readonly (BatchResult | undefined)[],
  hidden: ReadonlySet<string> | undefined,
): string[] {
  return [...new Set(results.flatMap((r) => r?.warnings ?? []))].filter(
    (w) => !hidden?.has(w),
  );
}

/** A row of one query's answer: the series, labelled the way a legend wants. */
export interface Line extends LegendLine {
  label: string;
  series: Series;
  query: DashboardQuery;
}

/**
 * Flattens a widget's results into lines. A group is labelled by its tags, and a lone ungrouped
 * series by the author's `name`.
 */
export function linesOf(
  widget: Widget,
  results: readonly (BatchResult | undefined)[],
): Line[] {
  const lines: Line[] = [];
  (widget.queries ?? []).forEach((query, i) => {
    const result = results[i];
    if (!result || result.status !== "ok") return;
    const single =
      result.series.length === 1 &&
      Object.keys(result.series[0]?.tags ?? {}).length === 0;
    for (const series of result.series) {
      lines.push({
        label: single && query.name ? query.name : seriesLabel(series),
        metric: series.metric,
        tags: series.tags,
        name: single ? query.name : undefined,
        series,
        query,
      });
    }
  });
  return lines;
}

/** A line chart of every series the widget's queries returned. */
export function TimeseriesWidget({
  widget,
  results,
  xRange,
  syncKey,
  hiddenWarnings,
  markers,
  colorMap,
}: WidgetProps) {
  const lines = useMemo(() => linesOf(widget, results), [widget, results]);
  const annotations = useMemo(() => (markers ? { markers } : undefined), [markers]);
  const data = useMemo(() => alignSeries(lines.map((l) => l.series)), [lines]);
  const error = firstError(results);
  return (
    <WidgetFrame
      title={widget.title}
      error={error}
      warnings={allWarnings(results, hiddenWarnings)}
      empty={answered(widget, results) && lines.length === 0}
      unasked={unasked(widget)}
    >
      <TimeseriesChart
        data={data}
        labels={lines.map((l) => l.label)}
        names={shortNames(lines)}
        colors={lineColors(lines, colorMap)}
        unit={widget.yaxis?.unit}
        yPin={widget.yaxis}
        legend={widget.layout.w >= 6 && widget.layout.h >= 5 ? "table" : "inline"}
        xRange={xRange}
        syncKey={syncKey}
        annotations={annotations}
      />
    </WidgetFrame>
  );
}

/**
 * The colours a conditional format may name, mapped to this build's palette.
 * `satisfies` so a palette name added to [[FORMAT_COLORS]] must be drawn here.
 */
const FORMAT_CLASSES = {
  red: "text-bad",
  yellow: "text-warn",
  green: "text-ok",
  blue: "text-info",
  grey: "text-mute",
  gray: "text-mute",
} satisfies Record<FormatColor, string>;

/**
 * The class for a value under a widget's conditional formats, or undefined. A colour this build
 * does not know draws in the default one.
 */
function formatClass(value: number | null, widget: Widget): string | undefined {
  const format = matchConditionalFormat(value, widget.conditional_formats);
  if (!format) return undefined;
  return Object.hasOwn(FORMAT_CLASSES, format.color) ? FORMAT_CLASSES[format.color as FormatColor] : undefined;
}

/**
 * Formats one reduced number with the widget's `precision`; 0 counts, and undefined uses the
 * charts' formatter. A precision that `toFixed` would throw on is ignored: an unsaved import can
 * carry one, and the RangeError would unmount the editor with the draft.
 */
export function formatWidgetValue(
  value: number | null,
  precision: number | undefined,
): string {
  if (value === null) return "—";
  if (precision === undefined || !toFixedAccepts(precision)) return formatValue(value);
  return value.toLocaleString("en-US", { minimumFractionDigits: precision, maximumFractionDigits: precision });
}

function toFixedAccepts(precision: number): boolean {
  return Number.isInteger(precision) && precision >= 0 && precision <= 100;
}

/** One number, reduced from one query's line. */
export function QueryValueWidget({
  widget,
  results,
  hiddenWarnings,
}: WidgetProps) {
  const error = firstError(results) ?? reducerProblem(widget);
  const lines = linesOf(widget, results);
  // By the line's own query: queries[0] may have failed or selected nothing.
  const first = lines[0];
  const value = first?.query.reducer
    ? reduceSeries(
        first.series.points.map((p) => p[1]),
        first.query.reducer,
      )
    : null;
  const color = formatClass(value, widget) ?? "text-ink";
  return (
    <WidgetFrame
      title={widget.title}
      error={error}
      warnings={allWarnings(results, hiddenWarnings)}
      empty={answered(widget, results) && lines.length === 0}
      unasked={unasked(widget)}
    >
      <div className="flex h-full flex-col">
        <span className={`text-[1.625rem] leading-tight font-semibold tabular-nums ${color}`}>
          {formatWidgetValue(value, widget.precision)}
        </span>
        {lines.length > 1 ? (
          <span className="text-xs text-mute">
            of {lines.length} series
          </span>
        ) : null}
        {first ? <Trend values={first.series.points.map((p) => p[1])} /> : null}
      </div>
    </WidgetFrame>
  );
}

/** The line behind a single value, as a shape to read it against. Decoration: the number is the answer. */
function Trend({ values }: { values: readonly (number | null)[] }) {
  const points = sparkPoints(values.filter((v) => v !== null), 300, 60);
  if (!points) return null;
  return (
    <svg aria-hidden viewBox="0 0 300 60" preserveAspectRatio="none" className="mt-1 max-h-40 min-h-0 w-full flex-1 text-series-1">
      <polyline points={points} fill="none" stroke="currentColor" strokeWidth={1.5} vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

/** Rows ranked by their reduced value, biggest first. */
export function ToplistWidget({
  widget,
  results,
  hiddenWarnings,
}: WidgetProps) {
  const error = firstError(results) ?? reducerProblem(widget);
  // Each line by its own query's reducer.
  const lines = linesOf(widget, results);
  const names = shortNames(lines);
  const rows = lines
    .map((l, i) => ({
      key: `${i}:${l.label}`,
      label: l.label,
      name: names[i]!,
      value: reduceSeries(
        l.series.points.map((p) => p[1]),
        l.query.reducer ?? "last",
      ),
    }))
    .filter(
      (r): r is { key: string; label: string; name: string; value: number } =>
        r.value !== null,
    )
    .sort((a, b) => b.value - a.value)
    .slice(0, widget.limit && widget.limit > 0 ? widget.limit : 10);
  const longest = Math.max(...rows.map((r) => Math.abs(r.value)), 0);
  return (
    <WidgetFrame
      title={widget.title}
      error={error}
      warnings={allWarnings(results, hiddenWarnings)}
      empty={answered(widget, results) && rows.length === 0}
      unasked={unasked(widget)}
    >
      <ol className="h-full overflow-auto text-sm">
        {rows.map((row) => (
          // Two queries can return the same group.
          <li
            key={row.key}
            className="pb-2"
          >
            <div className="flex items-baseline justify-between gap-2">
            <span
              className="truncate text-dim"
              title={row.label}
            >
              {row.name || row.label}
            </span>
            <span className="shrink-0 tabular-nums">
              {formatWidgetValue(row.value, widget.precision)}
            </span>
            </div>
            <div aria-hidden className="mt-0.5 h-1.5 bg-raised">
              <div className="h-full bg-series-1" style={{ width: `${longest ? (100 * Math.abs(row.value)) / longest : 0}%` }} />
            </div>
          </li>
        ))}
      </ol>
    </WidgetFrame>
  );
}

/**
 * One row per group, one column per query, matched on the group's tags and not on the order they
 * came in.
 */
export function TableWidget({
  widget,
  results,
  hiddenWarnings,
}: WidgetProps) {
  const error = firstError(results) ?? reducerProblem(widget);
  const queries = widget.queries ?? [];
  const rows = new Map<string, (number | null)[]>();
  queries.forEach((query, i) => {
    const result = results[i];
    if (!result || result.status !== "ok") return;
    for (const series of result.series) {
      const label = seriesLabel(series);
      let row = rows.get(label);
      if (!row) {
        row = queries.map(() => null);
        rows.set(label, row);
      }
      row[i] = reduceSeries(
        series.points.map((p) => p[1]),
        query.reducer ?? "last",
      );
    }
  });
  return (
    <WidgetFrame
      title={widget.title}
      error={error}
      warnings={allWarnings(results, hiddenWarnings)}
      empty={answered(widget, results) && rows.size === 0}
      unasked={unasked(widget)}
    >
      <div className="h-full overflow-auto">
        <table className="w-full text-left text-sm">
          <thead className="text-xs text-mute">
            <tr>
              <th scope="col" className="py-1 pr-2 font-medium">
                Group
              </th>
              {queries.map((q, i) => (
                <th
                  key={i}
                  scope="col"
                  className="py-1 pl-2 text-right font-medium"
                >
                  {q.name ?? q.q}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {[...rows].map(([label, cells]) => (
              <tr
                key={label}
                className="border-t border-line"
              >
                <th
                  scope="row"
                  className="max-w-0 truncate py-1 pr-2 font-normal text-dim"
                  title={label}
                >
                  {label}
                </th>
                {cells.map((cell, i) => (
                  <td key={i} className={`py-1 pl-2 text-right tabular-nums ${formatClass(cell, widget) ?? ""}`}>
                    {formatWidgetValue(cell, widget.precision)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </WidgetFrame>
  );
}

/**
 * A note: the author's markdown as plain text. *Not* HTML: anyone who can POST a dashboard could
 * run script in an operator's browser.
 */
export function NoteWidget({ widget }: WidgetProps) {
  return (
    <WidgetFrame title={widget.title}>
      <div className="h-full overflow-auto whitespace-pre-wrap text-sm text-dim">
        {widget.markdown}
      </div>
    </WidgetFrame>
  );
}
