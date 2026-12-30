/**
 * Turning a sketch into rectangles, with no canvas and no React.
 *
 * - Bins thinner than a pixel are merged and their counts added, or the last one drawn would hide
 *   the rest.
 * - A log axis has no place for zero or negatives. They are counted, so that the widget can say so.
 * - The colour scale is logarithmic: a linear one would paint everything but the mode alike.
 */
import type { SketchBucket, SketchSeries } from "./dashboardsApi";
import type { YAxis } from "./dashboard";

/**
 * The shortest a cell can be. Not two pixels: contiguous bins would overlap, [[cellsFor]] would
 * merge them, and a hundred bins would become one.
 */
export const MIN_CELL_HEIGHT = 1;

/** One rectangle to fill, in CSS pixels, with the count that coloured it. */
export interface HeatCell {
  x: number;
  y: number;
  w: number;
  h: number;
  /** Observations in this band — the sum where bins were merged into it. */
  count: number;
}

/** What [[cellsFor]] produced, and what it could not place. */
export interface HeatCells {
  cells: HeatCell[];
  /**
   * Observations the axis has no room for: "no requests were that fast" and "the axis cannot show a
   * zero" look alike on the canvas.
   */
  offAxis: number;
  /** The largest count in any cell, which is the top of the colour scale. */
  max: number;
}

/**
 * The lowest and highest value any bin covers, or undefined for none. `positiveOnly` is for a log
 * axis: one zero would ruin it.
 */
export function valueExtent(
  buckets: readonly SketchBucket[],
  positiveOnly = false,
): { lo: number; hi: number } | undefined {
  let lo = Infinity;
  let hi = -Infinity;
  for (const bucket of buckets) {
    for (const [lower, upper, count] of bucket.bins) {
      if (!(count > 0)) continue;
      if (positiveOnly && lower <= 0) continue;
      // A bound the server could not write arrives as NaN, which both tests reject.
      if (lower < lo) lo = lower;
      if (upper > hi) hi = upper;
    }
  }
  return Number.isFinite(lo) && Number.isFinite(hi) ? { lo, hi } : undefined;
}

/**
 * The axis range: the author's `min` and `max`, else the data's extent. One value alone is widened
 * around itself.
 */
export function axisRange(
  buckets: readonly SketchBucket[],
  yaxis: YAxis | undefined,
  log = false,
): { lo: number; hi: number } | undefined {
  const extent = valueExtent(buckets, log);
  const lo = yaxis?.min ?? extent?.lo;
  const hi = yaxis?.max ?? extent?.hi;
  if (lo === undefined || hi === undefined) return undefined;
  if (hi > lo) return { lo, hi };
  const pad = Math.abs(lo) * 0.1 || 1;
  return { lo: lo - pad, hi: hi + pad };
}

/**
 * Whether the value axis is logarithmic: the author's `scale` decides, never the data. Only a `min`
 * at or below zero turns it off.
 */
export function wantsLogAxis(yaxis: YAxis | undefined): boolean {
  return yaxis?.scale === "log" && (yaxis.min === undefined || yaxis.min > 0);
}

/**
 * Lays a series' buckets out as rectangles, in the pixels that `toX` (unix ms) and `toY` return.
 * `intervalMs` is the response's, since the gap between buckets is larger where nothing was
 * recorded.
 */
export function cellsFor(
  buckets: readonly SketchBucket[],
  intervalMs: number,
  toX: (tMs: number) => number,
  toY: (value: number) => number,
): HeatCells {
  const cells: HeatCell[] = [];
  let offAxis = 0;
  let max = 0;
  for (const bucket of buckets) {
    const left = Math.round(toX(bucket.t));
    const w = Math.max(Math.round(toX(bucket.t + intervalMs)) - left, 1);
    let open: HeatCell | undefined;
    for (const [lower, upper, count] of bucket.bins) {
      if (!(count > 0)) continue;
      const a = toY(upper);
      const b = toY(lower);
      if (!Number.isFinite(a) || !Number.isFinite(b)) {
        offAxis += count;
        continue;
      }
      // Bins ascend, so `top` walks up the canvas.
      const top = Math.round(Math.min(a, b));
      const bottom = Math.max(
        Math.round(Math.max(a, b)),
        top + MIN_CELL_HEIGHT,
      );
      // Strictly: neighbouring bins touch, and must not merge.
      if (open && bottom > open.y) {
        open.h = open.y + open.h - top;
        open.y = top;
        open.count += count;
        if (open.count > max) max = open.count;
        continue;
      }
      open = { x: left, y: top, w, h: bottom - top, count };
      if (count > max) max = count;
      cells.push(open);
    }
  }
  return { cells, offAxis, max };
}

/**
 * How many observations are at or below zero, for which a log axis has no room. The number
 * [[cellsFor]] reports, without a paint.
 */
export function offAxisCount(
  buckets: readonly SketchBucket[],
  log: boolean,
): number {
  if (!log) return 0;
  let total = 0;
  for (const bucket of buckets) {
    for (const [lower, , count] of bucket.bins) {
      // The lower edge is the one that reaches zero. A NaN is [[unboundedCount]]'s.
      if (count > 0 && lower <= 0) total += count;
    }
  }
  return total;
}

/**
 * How many observations sit in a bin whose bounds the server could not write as numbers. Off a
 * linear axis too.
 */
export function unboundedCount(buckets: readonly SketchBucket[]): number {
  let total = 0;
  for (const bucket of buckets) {
    for (const [lower, upper, count] of bucket.bins) {
      if (count > 0 && (!Number.isFinite(lower) || !Number.isFinite(upper)))
        total += count;
    }
  }
  return total;
}

/**
 * The colour ramp: viridis, monotonic in lightness, so it reads the same in both themes and for
 * colour-blind readers.
 */
type Rgb = readonly [number, number, number];

const RAMP: readonly Rgb[] = [
  [68, 1, 84],
  [59, 82, 139],
  [33, 145, 140],
  [94, 201, 98],
  [253, 231, 37],
];

/** The ramp's i-th anchor, clamped to its ends. */
function stop(i: number): Rgb {
  return RAMP[Math.min(Math.max(i, 0), RAMP.length - 1)] ?? [0, 0, 0];
}

/** The colour for a cell of `count` observations, where `max` is the fullest. Scaled by log1p. */
export function heatColor(count: number, max: number): string {
  const span = Math.log1p(Math.max(max, 1));
  const fraction = Math.min(
    Math.max(Math.log1p(Math.max(count, 0)) / span, 0),
    1,
  );
  const pos = fraction * (RAMP.length - 1);
  const i = Math.min(Math.floor(pos), RAMP.length - 2);
  const t = pos - i;
  const from = stop(i);
  const to = stop(i + 1);
  const mix = (k: 0 | 1 | 2) => Math.round(from[k] + (to[k] - from[k]) * t);
  return `rgb(${mix(0)}, ${mix(1)}, ${mix(2)})`;
}

/**
 * The least accurate bucket's α = (γ-1)/(γ+1): the honest answer to "how wrong can this be". Zero
 * when nothing said.
 */
export function relativeAccuracy(buckets: readonly SketchBucket[]): number {
  let worst = 0;
  for (const { gamma } of buckets) {
    if (!(gamma > 1)) continue;
    const alpha = (gamma - 1) / (gamma + 1);
    if (alpha > worst) worst = alpha;
  }
  return worst;
}

/**
 * The series a heatmap draws, and how many it leaves out: two distributions drawn over each other
 * are unreadable.
 */
export function primarySeries(series: readonly SketchSeries[]): {
  series: SketchSeries | undefined;
  others: number;
} {
  return { series: series[0], others: Math.max(series.length - 1, 0) };
}
