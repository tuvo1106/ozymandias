/**
 * Shaping query results for the timeseries chart: uPlot wants one shared x array and a y array per
 * series. Holes become null, which is drawn as a gap; interpolating would invent data.
 */
import type { Series } from "./metricsApi";

/** uPlot's aligned data: x values (unix seconds) then one y array per series. */
export type AlignedData = [number[], ...(number | null)[][]];

/**
 * Aligns series onto the union of their timestamps, ascending. They arrive in milliseconds and
 * leave in seconds, uPlot's unit.
 */
export function alignSeries(series: readonly Series[]): AlignedData {
  const xsMs = [...new Set(series.flatMap((s) => s.points.map(([t]) => t)))].sort((a, b) => a - b);
  const index = new Map(xsMs.map((t, i) => [t, i]));
  const ys = series.map((s) => {
    const y: (number | null)[] = new Array<number | null>(xsMs.length).fill(null);
    for (const [t, v] of s.points) y[index.get(t) as number] = v;
    return y;
  });
  return [xsMs.map((t) => t / 1000), ...ys];
}

/**
 * Whether any value has null on both sides. A line has no segment for it, and uPlot hides point
 * markers on a wide window, so the chart would look empty.
 */
export function hasIsolatedValues(ys: readonly (number | null | undefined)[]): boolean {
  for (let i = 0; i < ys.length; i++) {
    if (ys[i] == null) continue;
    if (ys[i - 1] == null && ys[i + 1] == null) return true;
  }
  return false;
}

/** The legend label for a series: `metric{k:v,k2:v2}` with sorted keys, or `{*}` without tags. */
export function seriesLabel(series: Pick<Series, "metric" | "tags">): string {
  const tags = Object.keys(series.tags)
    .sort()
    .map((k) => `${k}:${series.tags[k]}`);
  return `${series.metric}{${tags.length ? tags.join(",") : "*"}}`;
}

/**
 * Formats a value for the legend and axis: up to 3 decimals for small numbers, fewer as magnitude
 * grows, with k/M/G/T suffixes past 10 000. Null (an empty bucket) is an em dash.
 */
export function formatValue(v: number | null | undefined): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return "—";
  const abs = Math.abs(v);
  if (abs >= 10_000) {
    const units: [number, string][] = [
      [1e12, "T"],
      [1e9, "G"],
      [1e6, "M"],
      [1e3, "k"],
    ];
    const [div, suffix] = units.find(([d]) => abs >= d) as [number, string];
    return `${trim((v / div).toFixed(2))}${suffix}`;
  }
  const text = trim(v.toFixed(abs >= 100 ? 1 : abs >= 1 ? 2 : 3));
  return abs >= 1000 ? text.replace(/^(-?\d+)(\d{3})(?!\d)/, "$1,$2") : text;
}

function trim(s: string): string {
  const t = s.includes(".") ? s.replace(/\.?0+$/, "") : s;
  return t === "-0" ? "0" : t;
}

/** How many series have a colour of their own. */
const SERIES_COLORS = 7;

/** Colour for the series past the palette. */
export const OVERFLOW_COLOR = "var(--color-series-rest)";

/**
 * The colour for the i-th series, as a CSS variable. Never cycled, since a repeated colour makes
 * two series indistinguishable: the rest are grey. The palette has no red, which means something is
 * wrong.
 */
export function seriesColor(i: number): string {
  return i < SERIES_COLORS ? `var(--color-series-${i + 1})` : OVERFLOW_COLOR;
}
