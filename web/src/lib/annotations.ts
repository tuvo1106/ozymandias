/**
 * Things drawn on a chart that are not series: threshold bands, recovery lines, a shaded span,
 * event markers. The geometry is here as pure functions; TimeseriesChart.tsx draws it.
 */

/** A horizontal band in y units. ±Infinity runs to the plot's edge. */
export interface Band {
  from: number;
  to: number;
  color: string;
}

/** A horizontal line in y units. */
export interface HLine {
  y: number;
  color: string;
  dash?: boolean;
}

/** A shaded span of time, unix seconds. */
export interface Span {
  from: number;
  to: number;
  color: string;
}

/** A vertical line at a time, unix seconds. */
export interface Marker {
  x: number;
  color: string;
}

/** Everything a chart may draw besides its series. */
export interface ChartAnnotations {
  bands?: Band[];
  hlines?: HLine[];
  spans?: Span[];
  markers?: Marker[];
  /**
   * Values the y axis must include. A threshold of 20 over a line at 5 is the picture a monitor
   * editor exists to show ("nowhere near"), and uPlot's auto-range would crop the threshold away.
   */
  yInclude?: number[];
}

/**
 * The part of a band inside the visible range [min, max], or null when none
 * of it is. Infinite edges clamp to the range.
 */
export function clipBand(from: number, to: number, min: number, max: number): [number, number] | null {
  const lo = Math.max(Math.min(from, to), min);
  const hi = Math.min(Math.max(from, to), max);
  return hi > lo ? [lo, hi] : null;
}

/**
 * The y range covering the data and every finite value in `include`, padded by 5%. A single value,
 * or nothing, is widened by 1 so that it has height.
 */
export function yRangeIncluding(
  min: number | null | undefined,
  max: number | null | undefined,
  include: readonly number[] = [],
): [number, number] {
  const vals = [min, max, ...include].filter((v): v is number => typeof v === "number" && Number.isFinite(v));
  if (vals.length === 0) return [0, 1];
  let lo = Math.min(...vals);
  let hi = Math.max(...vals);
  if (hi === lo) {
    lo -= 1;
    hi += 1;
  }
  const pad = (hi - lo) * 0.05;
  return [lo - pad, hi + pad];
}

/** Whether x (unix seconds) is inside [from, to], for culling markers. */
export function inXRange(x: number, from: number, to: number): boolean {
  return x >= from && x <= to;
}
