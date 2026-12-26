/**
 * A React wrapper around uPlot for line charts.
 *
 * uPlot is an imperative canvas library: you build a chart once with options
 * and then push data into it. React wants to re-render declaratively. The
 * bridge is the usual one for imperative widgets:
 *
 * - the uPlot instance lives in a ref, created in an effect on mount and
 *   destroyed in that effect's cleanup;
 * - new data for the *same* set of series goes through `setData`, which
 *   redraws without rebuilding the DOM, legend or cursor — so a 10-second
 *   auto-refresh doesn't flicker or lose the hover position;
 * - anything uPlot cannot change after construction (the number and labels
 *   of series, their colours, the theme) is part of the effect's key, so a
 *   change rebuilds the chart;
 * - a ResizeObserver keeps the canvas as wide as its container.
 *
 * The legend is ours (Legend.tsx) and shows the values under the cursor as you
 * hover, else each line's last. Nulls in the data are drawn as gaps.
 *
 * `syncKey` is how a dashboard gets one crosshair across a dozen charts:
 * uPlot's own `cursor.sync` puts every chart sharing a key in one group and
 * moves their cursors together, matching on the x *value*. Doing it through
 * React state instead would re-render the grid on every mouse move, which is
 * the thing that makes a dashboard feel broken — and this is a library feature,
 * so there is nothing to hand-roll. Synced on x only: the charts share a time
 * axis and nothing else, and syncing y would drag unrelated scales around.
 */
import { resolveColor } from "../lib/color";
import { useEffect, useMemo, useRef, useState, useSyncExternalStore, type RefObject } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { clipBand, inXRange, yRangeIncluding, type ChartAnnotations } from "../lib/annotations";
import { hasIsolatedValues, seriesColor, type AlignedData } from "../lib/chartData";
import { axisLabels, timeTicks } from "../lib/legend";
import { Legend, lineIds } from "./Legend";

/** Fixed ends of a y axis; a missing one follows the data. */
export interface YPin {
  min?: number;
  max?: number;
}

/** What the lines and the axis look like. */
export interface ChartStyle {
  colors: readonly string[];
  unit?: string;
  yPin?: YPin;
  hidden?: ReadonlySet<string>;
}

/** Props for TimeseriesChart. */
export interface TimeseriesChartProps {
  /** Aligned columns: x in unix seconds, then one y array per label. */
  data: AlignedData;
  /** Full series labels, in the same order as `data`'s y arrays. */
  labels: string[];
  /** What the legend shows for each line; the full label by default. */
  names?: readonly string[];
  /** A colour per line; by position by default. */
  colors?: readonly string[];
  /** The y axis's unit, as a dashboard spells it. */
  unit?: string;
  /** Pins an end of the y axis. */
  yPin?: YPin;
  /** See Legend. */
  legend?: "table" | "full" | "inline";
  /**
   * The x extent in unix seconds, normally the query window. Without it
   * the axis would shrink to the first and last point, hiding the fact that
   * a series has no data at the start or end of the range.
   */
  xRange?: [number, number];
  /**
   * Canvas height in CSS pixels. **Omit it to fill the container**, which then
   * has to have a definite height of its own — a dashboard widget does, a
   * page that grows with its content does not, and auto-fitting inside one
   * that does not is a resize loop.
   */
  height?: number;
  /**
   * Charts sharing a key share a cursor. Undefined leaves the chart out of
   * every group, which is what a standalone chart like the explorer's wants.
   */
  syncKey?: string;
  /**
   * Bands, lines, spans and markers drawn with the series (lib/annotations.ts).
   * Changing them redraws without rebuilding, like data.
   */
  annotations?: ChartAnnotations;
}

/** Shortest canvas worth drawing on; below this an axis has no room for a tick. */
const MIN_HEIGHT = 40;

/** Canvas height when the container cannot say, e.g. before the first layout. */
const FALLBACK_HEIGHT = 320;

const DARK_QUERY = "(prefers-color-scheme: dark)";

function subscribeDark(onChange: () => void): () => void {
  const mql = window.matchMedia?.(DARK_QUERY);
  mql?.addEventListener("change", onChange);
  return () => mql?.removeEventListener("change", onChange);
}

function prefersDark(): boolean {
  return window.matchMedia?.(DARK_QUERY).matches ?? false;
}

/**
 * Draws the annotations in canvas pixels. Bands and spans go under the series
 * (the drawAxes hook runs before them), lines and markers over them (draw runs
 * after), so a threshold line is never hidden by the series it judges.
 */
function drawUnder(u: uPlot, a: ChartAnnotations | undefined) {
  if (!a) return;
  const { ctx } = u;
  const { left, top, width, height } = u.bbox;
  const ymin = u.scales.y?.min ?? 0;
  const ymax = u.scales.y?.max ?? 0;
  const xmin = u.scales.x?.min ?? 0;
  const xmax = u.scales.x?.max ?? 0;
  ctx.save();
  for (const b of a.bands ?? []) {
    const c = clipBand(b.from, b.to, ymin, ymax);
    if (!c) continue;
    const y0 = u.valToPos(c[1], "y", true);
    const y1 = u.valToPos(c[0], "y", true);
    ctx.fillStyle = resolveColor(b.color);
    ctx.fillRect(left, y0, width, y1 - y0);
  }
  for (const s of a.spans ?? []) {
    const c = clipBand(s.from, s.to, xmin, xmax);
    if (!c) continue;
    const x0 = u.valToPos(c[0], "x", true);
    const x1 = u.valToPos(c[1], "x", true);
    ctx.fillStyle = resolveColor(s.color);
    ctx.fillRect(x0, top, x1 - x0, height);
  }
  ctx.restore();
}

function drawOver(u: uPlot, a: ChartAnnotations | undefined) {
  if (!a) return;
  const { ctx } = u;
  const { left, top, width, height } = u.bbox;
  const ymin = u.scales.y?.min ?? 0;
  const ymax = u.scales.y?.max ?? 0;
  const xmin = u.scales.x?.min ?? 0;
  const xmax = u.scales.x?.max ?? 0;
  ctx.save();
  ctx.lineWidth = Math.max(1, devicePixelRatio);
  for (const l of a.hlines ?? []) {
    if (l.y < ymin || l.y > ymax) continue;
    const y = Math.round(u.valToPos(l.y, "y", true));
    ctx.strokeStyle = resolveColor(l.color);
    ctx.setLineDash(l.dash ? [6 * devicePixelRatio, 4 * devicePixelRatio] : []);
    ctx.beginPath();
    ctx.moveTo(left, y);
    ctx.lineTo(left + width, y);
    ctx.stroke();
  }
  ctx.setLineDash([]);
  for (const m of a.markers ?? []) {
    if (!inXRange(m.x, xmin, xmax)) continue;
    const x = Math.round(u.valToPos(m.x, "x", true));
    ctx.strokeStyle = resolveColor(m.color);
    ctx.beginPath();
    ctx.moveTo(x, top);
    ctx.lineTo(x, top + height);
    ctx.stroke();
    // A small flag at the top, so a marker on top of a line is still seen.
    ctx.fillStyle = resolveColor(m.color);
    ctx.beginPath();
    ctx.moveTo(x, top);
    ctx.lineTo(x + 6 * devicePixelRatio, top);
    ctx.lineTo(x, top + 6 * devicePixelRatio);
    ctx.fill();
  }
  ctx.restore();
}

/** Exported for tests: the options a chart is built with. */
export function buildOptions(
  labels: string[],
  style: ChartStyle,
  width: number,
  height: number,
  xRange: RefObject<[number, number] | undefined>,
  syncKey: string | undefined,
  annotations: RefObject<ChartAnnotations | undefined>,
  includesY: boolean,
  onCursor?: (index: number | null) => void,
): uPlot.Options {
  const pin = style.yPin;
  const ink = resolveColor("var(--color-mute)");
  const grid = resolveColor("var(--color-line)");
  const axis: uPlot.Axis = { stroke: ink, grid: { stroke: grid, width: 1 }, ticks: { stroke: grid, width: 1 } };
  return {
    width,
    height,
    scales: {
      x: {
        time: true,
        range: (_u, min, max) => xRange.current ?? [min, max],
      },
      // Only for a chart that asks to include values; every other chart
      // keeps uPlot's own auto-range, which the dashboards were tuned with.
      // Whether it asks is part of the chart's rebuild key.
      ...(includesY
        ? { y: { range: (_u: uPlot, min: number, max: number) => yRangeIncluding(min, max, annotations.current?.yInclude) } }
        : pin?.min !== undefined || pin?.max !== undefined
          ? { y: { range: (_u: uPlot, min: number | null, max: number | null) => pinnedRange(min, max, pin) } }
          : {}),
    },
    hooks: {
      drawAxes: [(u) => drawUnder(u, annotations.current)],
      draw: [(u) => drawOver(u, annotations.current)],
      setCursor: [(u) => onCursor?.(u.cursor.idx ?? null)],
    },
    axes: [{ ...axis, size: 28, space: 68, values: (_u, splits, _i, _s, incr) => timeTicks(splits, incr) }, { ...axis, size: 60, space: (u) => (u.height > 200 ? 40 : 24), values: (_u, splits) => axisLabels(splits, style.unit) }],
    series: [
      {},
      ...lineIds(labels).map((id, i) => ({
        label: labels[i],
        stroke: resolveColor(style.colors[i] ?? seriesColor(i)),
        width: 1.6,
        show: !style.hidden?.has(id),
        // Markers only where the line cannot draw the value on its own. Always
        // showing them clutters a dense chart; never showing them makes a
        // series of isolated samples look like no data at all.
        points: {
          show: (u: uPlot, seriesIdx: number) => hasIsolatedValues(u.data[seriesIdx] as (number | null)[]),
        },
      })),
    ],
    legend: { show: false },
    cursor: {
      drag: { x: false, y: false },
      // "x" and null: match the x scale by value, leave y alone. Two widgets
      // on one dashboard share a time axis and nothing else, so syncing y
      // would drag a percentage chart onto a byte chart's scale.
      ...(syncKey ? { sync: { key: syncKey, scales: ["x", null] as [string | null, string | null] } } : {}),
    },
  };
}

/** Sizes the plot to its container. A container with no layout yet gets the fallback, and the next resize corrects it. */
function fit(plot: uPlot, el: HTMLElement, explicit: number | undefined) {
  const box = Math.floor(el.clientHeight);
  plot.setSize({
    width: Math.floor(el.clientWidth) || 600,
    height: explicit ?? (box > 0 ? Math.max(box, MIN_HEIGHT) : FALLBACK_HEIGHT),
  });
}

/**
 * The y range when the axis has a pinned end. Only the free end is rounded
 * out; a window with no values still needs a range to draw the axis on.
 */
export function pinnedRange(min: number | null, max: number | null, pin: YPin): [number, number] {
  const lo = pin.min ?? min ?? 0;
  const hi = pin.max ?? max ?? lo;
  if (hi <= lo) return pin.max !== undefined && pin.min === undefined ? [hi - 1, hi] : [lo, lo + 1];
  const [niceLo, niceHi] = uPlot.rangeNum(lo, hi, 0.1, true) as [number, number];
  const low = pin.min ?? niceLo;
  const high = pin.max ?? niceHi;
  return [low, high];
}

/** A uPlot line chart that follows its container's size. */
export function TimeseriesChart({ data, labels, names, colors, unit, yPin, legend = "inline", xRange, height, syncKey, annotations }: TimeseriesChartProps) {
  const [cursor, setCursor] = useState<number | null>(null);
  const [hidden, setHidden] = useState<ReadonlySet<string>>(new Set());
  const hiddenRef = useRef(hidden);
  const containerRef = useRef<HTMLDivElement>(null);
  const plotRef = useRef<uPlot | null>(null);
  const xRangeRef = useRef(xRange);
  const dataRef = useRef(data);
  const annotationsRef = useRef(annotations);
  const dark = useSyncExternalStore(subscribeDark, prefersDark, () => false);
  const palette = useMemo(() => colors ?? labels.map((_, i) => seriesColor(i)), [colors, labels]);
  const buildKey = JSON.stringify([labels, { colors: palette, unit, yPin }]);
  const includesY = (annotations?.yInclude?.length ?? 0) > 0;

  useEffect(() => {
    xRangeRef.current = xRange;
    dataRef.current = data;
    annotationsRef.current = annotations;
    hiddenRef.current = hidden;
  });

  // Build (and rebuild) the chart whenever something uPlot can't change in
  // place does. The latest data is read from a ref so this effect doesn't
  // depend on it; the effect below handles data-only updates.
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const [built, style] = JSON.parse(buildKey) as [string[], ChartStyle];
    const opts = buildOptions(built, { ...style, hidden: hiddenRef.current }, el.clientWidth || 600, height ?? FALLBACK_HEIGHT, xRangeRef, syncKey, annotationsRef, includesY, setCursor);
    const plot = new uPlot(opts, dataRef.current as uPlot.AlignedData, el);
    plotRef.current = plot;
    fit(plot, el, height);
    const ro = new ResizeObserver(() => fit(plot, el, height));
    ro.observe(el);
    return () => {
      ro.disconnect();
      plot.destroy();
      plotRef.current = null;
    };
  }, [buildKey, dark, height, syncKey, includesY]);

  useEffect(() => {
    plotRef.current?.setData(data as uPlot.AlignedData, true);
  }, [data, xRange]);

  // New annotations. Only a change to the values the y axis must include
  // needs a rescale (setData); new markers or bands only need a redraw, and
  // the first run is the chart just built, which has drawn them already.
  const yKey = JSON.stringify(annotations?.yInclude ?? []);
  const drawnY = useRef(yKey);
  const firstAnnotations = useRef(true);
  useEffect(() => {
    if (firstAnnotations.current) {
      firstAnnotations.current = false;
      return;
    }
    const plot = plotRef.current;
    if (!plot) return;
    if (drawnY.current !== yKey) {
      drawnY.current = yKey;
      plot.setData(dataRef.current as uPlot.AlignedData, true);
    } else {
      // true: without it uPlot drops a layout that is still pending, and the draw throws on axes not measured yet.
      plot.redraw(false, true);
    }
  }, [annotations, yKey]);

  const toggle = (i: number) => {
    const id = lineIds(labels)[i]!;
    const show = hidden.has(id);
    const next = new Set(hidden);
    if (show) next.delete(id);
    else next.add(id);
    setHidden(next);
    plotRef.current?.setSeries(i + 1, { show });
  };

  return (
    <div className={`flex w-full flex-col ${height === undefined ? "h-full" : ""}`} data-testid="timeseries-chart">
      <div ref={containerRef} className={height === undefined ? "min-h-0 flex-1 overflow-hidden" : ""} />
      <Legend
        data={data}
        labels={labels}
        names={names ?? labels}
        colors={palette}
        unit={unit}
        layout={legend}
        cursor={cursor}
        hidden={hidden}
        onToggle={toggle}
      />
    </div>
  );
}
