/**
 * A React wrapper around uPlot for heatmaps. uPlot supplies the axes, the sizing and the shared
 * cursor, and the cells are painted in its `draw` hook. Its one series is empty and hidden: a scale
 * needs a series to belong to. Same lifecycle as [[TimeseriesChart]].
 */
import { resolveColor } from "../lib/color";
import { useEffect, useRef, useSyncExternalStore } from "react";
import uPlot from "uplot";
import "uplot/dist/uPlot.min.css";
import { axisLabels, formatUnit, timeTicks } from "../lib/legend";
import { cellsFor, heatColor } from "../lib/heatmap";
import type { SketchBucket } from "../lib/dashboardsApi";

/** Props for HeatmapChart. */
export interface HeatmapChartProps {
  /** The y axis's unit, as a dashboard spells it. */
  unit?: string;
  /** The buckets to draw, in time order; an absent bucket is a gap. */
  buckets: readonly SketchBucket[];
  /** Bucket width in seconds, as the response reported it. */
  interval: number;
  /** The x extent in unix seconds — the window asked for, not the data's. */
  xRange: [number, number];
  /** The y extent in the metric's own units. */
  yRange: [number, number];
  /** Whether the value axis is logarithmic. */
  log?: boolean;
  /**
   * Canvas height in CSS pixels. Omit it to fill the container, which then has
   * to have a definite height — see [[TimeseriesChart]] for why.
   */
  height?: number;
  /** Charts sharing this key share a cursor. */
  syncKey?: string;
}

/** Shortest canvas worth drawing on. */
const MIN_HEIGHT = 40;

/** Canvas height when the container cannot say. */
const FALLBACK_HEIGHT = 240;

const DARK_QUERY = "(prefers-color-scheme: dark)";

function subscribeDark(onChange: () => void): () => void {
  const mql = window.matchMedia?.(DARK_QUERY);
  mql?.addEventListener("change", onChange);
  return () => mql?.removeEventListener("change", onChange);
}

function prefersDark(): boolean {
  return window.matchMedia?.(DARK_QUERY).matches ?? false;
}

/** Everything the draw hook needs, read fresh on every paint. */
interface DrawState {
  buckets: readonly SketchBucket[];
  interval: number;
}

function buildOptions(
  width: number,
  height: number,
  ranges: React.RefObject<{ x: [number, number]; y: [number, number] }>,
  log: boolean,
  unit: string | undefined,
  syncKey: string | undefined,
  state: React.RefObject<DrawState>,
): uPlot.Options {
  const ink = resolveColor("var(--color-mute)");
  const grid = resolveColor("var(--color-line)");
  const axis: uPlot.Axis = { stroke: ink, grid: { stroke: grid, width: 1 }, ticks: { stroke: grid, width: 1 } };
  return {
    width,
    height,
    scales: {
      x: { time: true, range: () => ranges.current.x },
      // A log axis has no position for zero, and a distribution's zero bin is real: the caller
      // decides.
      y: { distr: log ? 3 : 1, range: () => ranges.current.y },
    },
    axes: [{ ...axis, size: 28, space: 68, values: (_u, splits, _i, _s, incr) => timeTicks(splits, incr) }, { ...axis, size: 60, values: (_u, splits) => (log ? splits.map((v) => (v === null ? "" : formatUnit(v, unit))) : axisLabels(splits, unit)) }],
    series: [{}, { show: false, scale: "y" }],
    legend: { show: false },
    cursor: {
      drag: { x: false, y: false },
      ...(syncKey ? { sync: { key: syncKey, scales: ["x", null] as [string | null, string | null] } } : {}),
    },
    hooks: {
      draw: [
        (u) => {
          const { buckets, interval } = state.current;
          const ctx = u.ctx;
          const { left, top, width: w, height: h } = u.bbox;
          ctx.save();
          // uPlot gives a bin outside a pinned axis a position in the margin.
          ctx.beginPath();
          ctx.rect(left, top, w, h);
          ctx.clip();
          // true: canvas pixels, like u.bbox. The default is CSS pixels.
          const { cells, max } = cellsFor(
            buckets,
            interval * 1000,
            (tMs) => u.valToPos(tMs / 1000, "x", true),
            (v) => u.valToPos(v, "y", true),
          );
          for (const cell of cells) {
            ctx.fillStyle = heatColor(cell.count, max);
            ctx.fillRect(cell.x, cell.y, cell.w, cell.h);
          }
          ctx.restore();
        },
      ],
    },
  };
}

/**
 * Draws a distribution over time. A bucket with no observations stays empty. What the axis cannot
 * show is [[offAxisCount]]'s to report: React state written from inside a paint would loop.
 */
export function HeatmapChart({ buckets, interval, xRange, yRange, log = false, unit, height, syncKey }: HeatmapChartProps) {
  const containerRef = useRef<HTMLDivElement>(null);
  const plotRef = useRef<uPlot | null>(null);
  const rangesRef = useRef({ x: xRange, y: yRange });
  const stateRef = useRef<DrawState>({ buckets, interval });
  const dark = useSyncExternalStore(subscribeDark, prefersDark, () => false);

  useEffect(() => {
    rangesRef.current = { x: xRange, y: yRange };
    stateRef.current = { buckets, interval };
  });

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const opts = buildOptions(el.clientWidth || 600, height ?? FALLBACK_HEIGHT, rangesRef, log, unit, syncKey, stateRef);
    // The nulls give uPlot an axis to draw; the hook paints the cells.
    const plot = new uPlot(opts, [rangesRef.current.x, [null, null]] as uPlot.AlignedData, el);
    plotRef.current = plot;
    const fit = () => {
      const box = Math.floor(el.clientHeight);
      plot.setSize({
        width: Math.floor(el.clientWidth) || 600,
        height: height ?? (box > 0 ? Math.max(box, MIN_HEIGHT) : FALLBACK_HEIGHT),
      });
    };
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(el);
    return () => {
      ro.disconnect();
      plot.destroy();
      plotRef.current = null;
    };
  }, [dark, height, log, unit, syncKey]);

  useEffect(() => {
    plotRef.current?.setData([xRange, [null, null]] as uPlot.AlignedData, true);
  }, [buckets, interval, xRange, yRange]);

  return <div ref={containerRef} className="h-full w-full" data-testid="heatmap-chart" />;
}
