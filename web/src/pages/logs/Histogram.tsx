import type { Histogram as HistogramData } from "../../lib/logsApi";
import { STATUS_ORDER, statusColor } from "../../lib/logsView";

/** Props for Histogram. */
export interface HistogramProps {
  data: HistogramData | undefined;
  /** Called with a bar's window (unix ms) when it is clicked: narrow to it. */
  onSelect: (from: number, to: number) => void;
}

/**
 * Bars of matching logs over time, each stacked by status and coloured by
 * severity so a spike of errors is visible before a single row is read. The
 * server's buckets are sparse (only bars that hold a log), so the bars are
 * placed by timestamp, not by index. Clicking a bar narrows the range to it.
 */
export function Histogram({ data, onSelect }: HistogramProps) {
  if (!data || data.buckets.length === 0) {
    return <div className="flex h-28 items-center justify-center rounded-lg border border-line bg-panel text-mute">{data?.truncated ? "No logs found before the scan budget ran out" : "No logs in this range"}</div>;
  }
  // The axis is the window that was queried: 40 logs in four seconds of "the last hour"
  // are one thin bar at the right edge, not a block as wide as the page. Bars are aligned
  // to multiples of the interval, so the first slot starts at the window's start rounded down.
  const first = Math.floor(data.from / data.interval_ms) * data.interval_ms;
  const slots = Math.max(1, Math.ceil((data.to + 1 - first) / data.interval_ms));
  const total = (c: Record<string, number>) => Object.values(c).reduce((a, b) => a + b, 0);
  const max = Math.max(...data.buckets.map((b) => total(b.counts)));
  const rank = (s: string) => {
    const i = (STATUS_ORDER as readonly string[]).indexOf(s);
    return i < 0 ? -1 : i;
  };
  return (
    <div className="rounded-lg border border-line bg-panel px-3 pt-2 pb-1.5">
      <div
        role="img"
        aria-label={`Histogram of ${data.buckets.length} time buckets`}
        className="relative flex h-20 items-end gap-px overflow-hidden"
        style={{ width: "100%" }}
      >
        {data.buckets.map((b) => {
          const left = (Math.max(0, b.ts - first) / data.interval_ms / slots) * 100;
          const n = total(b.counts);
          return (
            <button
              key={b.ts}
              type="button"
              title={`${new Date(b.ts).toLocaleString()}: ${n} logs`}
              aria-label={`${new Date(b.ts).toISOString()} ${n} logs`}
              onClick={() => onSelect(b.ts, b.ts + data.interval_ms - 1)}
              className="absolute bottom-0 flex flex-col-reverse justify-start hover:opacity-80"
              style={{ left: `${left}%`, width: `${Math.max(100 / slots - 0.1, 0.05)}%`, minWidth: 1, height: `${(n / max) * 100}%` }}
            >
              {Object.entries(b.counts)
                .sort(([a], [c]) => rank(a) - rank(c))
                .map(([status, count]) => (
                  <span key={status} className={statusColor(status)} style={{ height: `${(count / n) * 100}%` }} />
                ))}
            </button>
          );
        })}
      </div>
      <div className="mt-1 flex justify-between border-t border-line pt-1 text-xs text-mute tabular-nums">
        <span>{edge(data.from)}</span>
        <span>
          {data.truncated ? (
            <span className="text-warn">Counts cover only part of the range (scan budget)</span>
          ) : (
            `at most ${max.toLocaleString()} ${max === 1 ? "log" : "logs"} per ${barWidth(data.interval_ms)}`
          )}
        </span>
        <span>{edge(data.to)}</span>
      </div>
    </div>
  );
}

/** An end of the axis: the date too, because a range may span days. */
function edge(ms: number): string {
  return new Date(ms).toLocaleString([], { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

/** A bar's width in the largest unit that divides it: "30 s", "5 min", "3 h", "1 day". */
export function barWidth(ms: number): string {
  for (const [unit, size] of [["day", 86_400_000], ["h", 3_600_000], ["min", 60_000], ["s", 1000]] as const) {
    if (ms >= size && ms % size === 0) return `${ms / size} ${unit}${unit === "day" && ms > size ? "s" : ""}`;
  }
  return `${ms} ms`;
}
