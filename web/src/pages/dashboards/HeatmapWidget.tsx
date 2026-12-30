/**
 * The heatmap: a distribution's shape over time, from its own endpoint (ADR-0019), so a refused
 * query is a refused request. Beside the canvas it says what the picture cannot: the accuracy, the
 * groups left out, and the observations off the axis.
 */
import { useMemo } from "react";
import { HeatmapChart } from "../../charts/HeatmapChart";
import {
  axisRange,
  offAxisCount,
  primarySeries,
  relativeAccuracy,
  unboundedCount,
  wantsLogAxis,
} from "../../lib/heatmap";
import { WidgetFrame } from "./WidgetFrame";
import { unasked, type WidgetProps } from "./widgets";

/** A count as a sentence fragment, pluralised. */
function plural(n: number, one: string, many: string): string {
  return `${n.toLocaleString()} ${n === 1 ? one : many}`;
}

/** How to name the group being drawn, when a `by` produced several. */
function groupLabel(tags: Record<string, string> | undefined): string {
  const pairs = Object.entries(tags ?? {}).map(([k, v]) => `${k}:${v}`);
  return pairs.length ? pairs.join(", ") : "the first group";
}

/** Draws a distribution over time. */
export function HeatmapWidget({
  widget,
  sketch,
  xRange,
  syncKey,
  hiddenWarnings,
}: WidgetProps) {
  const { series, others } = useMemo(
    () => primarySeries(sketch?.data?.series ?? []),
    [sketch?.data?.series],
  );
  const buckets = series?.buckets ?? [];
  const log = wantsLogAxis(widget.yaxis);
  const range = axisRange(buckets, widget.yaxis, log);

  const notes = (sketch?.data?.warnings ?? []).filter(
    (w) => !hiddenWarnings?.has(w),
  );
  const alpha = relativeAccuracy(buckets);
  if (others > 0) {
    notes.push(
      `Showing ${groupLabel(series?.tags)} only — ${plural(others, "other group", "other groups")} matched. Two distributions drawn over each other are unreadable; use one widget each.`,
    );
  }
  const offAxis = offAxisCount(buckets, log);
  if (offAxis > 0)
    notes.push(
      `${plural(offAxis, "observation", "observations")} at or below zero, which a log axis cannot show`,
    );
  const unbounded = unboundedCount(buckets);
  if (unbounded > 0) {
    notes.push(
      `${plural(unbounded, "observation is", "observations are")} in a bin whose bounds are past what a number can hold, so they are not drawn`,
    );
  }

  // "No data" before an answer would read as an outage.
  const answered = sketch?.data !== undefined;
  const drawable =
    answered &&
    range !== undefined &&
    buckets.length > 0 &&
    xRange !== undefined;

  return (
    <WidgetFrame
      title={widget.title}
      error={sketch?.error}
      warnings={notes}
      note={drawable && alpha > 0 ? `bands ±${(alpha * 100).toFixed(1)}%` : undefined}
      empty={answered && !drawable && !sketch?.error}
      unasked={unasked(widget)}
    >
      {drawable && range && xRange && sketch?.data ? (
        <HeatmapChart
          buckets={buckets}
          interval={sketch.data.interval}
          xRange={xRange}
          yRange={[range.lo, range.hi]}
          log={log}
          unit={widget.yaxis?.unit}
          syncKey={syncKey}
        />
      ) : null}
    </WidgetFrame>
  );
}
