import { useMemo } from "react";
import type { AlignedData } from "../lib/chartData";
import { formatUnit, lineStats } from "../lib/legend";

/** Props for Legend. */
export interface LegendProps {
  data: AlignedData;
  /** Full labels, for the tooltip. */
  labels: readonly string[];
  /** What is shown. */
  names: readonly string[];
  colors: readonly string[];
  unit?: string;
  /** A row per line with avg, max and last ("full" adds min); or names with one value, for a small chart. */
  layout: "table" | "full" | "inline";
  /** The column of data under the cursor, or null: then the last value is shown. */
  cursor: number | null;
  /** Ids of the lines that are switched off. */
  hidden: ReadonlySet<string>;
  onToggle: (index: number) => void;
}

/**
 * An id per line that survives a refresh: its label, and which one of that
 * label it is, since two queries may return the same one. Not its position,
 * which changes when another line appears.
 */
export function lineIds(labels: readonly string[]): string[] {
  const seen = new Map<string, number>();
  return labels.map((label) => {
    const n = seen.get(label) ?? 0;
    seen.set(label, n + 1);
    return `${n}:${label}`;
  });
}

/** The names, colours and values of a chart's lines. Clicking one hides or shows it. */
export function Legend({ data, labels, names, colors, unit, layout, cursor, hidden, onToggle }: LegendProps) {
  const stats = useMemo(() => labels.map((_, i) => lineStats(data[i + 1] ?? [])), [data, labels]);
  const ids = useMemo(() => lineIds(labels), [labels]);
  const at = cursor === null ? undefined : data[0][cursor];
  const current = (i: number) => formatUnit(at === undefined ? stats[i]!.last : (data[i + 1]?.[cursor!] ?? null), unit);
  const entry = (i: number) => (
    <button
      type="button"
      title={labels[i]}
      aria-pressed={!hidden.has(ids[i]!)}
      onClick={() => onToggle(i)}
      className={`flex max-w-full min-w-0 items-center gap-2 text-left ${hidden.has(ids[i]!) ? "text-mute line-through" : ""}`}
    >
      <span aria-hidden className="h-0.75 w-2.5 shrink-0 rounded-sm" style={{ background: colors[i] }} />
      <span className="truncate">{names[i] || "all"}</span>
    </button>
  );

  if (layout === "inline" && labels.length === 1 && !names[0]) {
    const numbers = [["avg", formatUnit(stats[0]!.avg, unit)], ["max", formatUnit(stats[0]!.max, unit)], [at === undefined ? "last" : "at cursor", current(0)]];
    return (
      <dl aria-label="Legend" title={labels[0]} className="mt-1.5 flex shrink-0 gap-4 text-xs text-mute">
        {numbers.map(([name, value]) => (
          <div key={name} className="flex gap-1.5">
            <dt>{name}</dt>
            <dd className="text-ink tabular-nums">{value}</dd>
          </div>
        ))}
      </dl>
    );
  }
  if (layout === "inline") {
    return (
      <ul aria-label="Legend" className="mt-1.5 flex max-h-[30%] shrink-0 flex-wrap gap-x-4 gap-y-0.5 overflow-auto text-xs text-dim">
        {labels.map((_, i) => (
          <li key={ids[i]} className="flex max-w-full min-w-0 gap-1.5">
            {entry(i)}
            <span className="shrink-0 text-ink tabular-nums">{current(i)}</span>
          </li>
        ))}
      </ul>
    );
  }
  const num = "border-t border-line py-0.5 text-right tabular-nums";
  const head = "sticky top-0 bg-panel py-0.5 text-right font-medium";
  return (
    <div className="mt-1.5 max-h-[40%] shrink-0 overflow-auto">
      <table aria-label="Legend" className="w-full table-fixed border-separate border-spacing-0 text-xs">
        <thead className="text-mute">
          <tr>
            <th scope="col" className="sticky top-0 w-[46%] bg-panel py-0.5 text-left font-medium">Series</th>
            <th scope="col" className={head}>avg</th>
            {layout === "full" ? <th scope="col" className={head}>min</th> : null}
            <th scope="col" className={head}>max</th>
            <th scope="col" className={head}>
              {at === undefined ? "last" : new Date(at * 1000).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })}
            </th>
          </tr>
        </thead>
        <tbody>
          {labels.map((_, i) => (
            <tr key={ids[i]}>
              <th scope="row" className="border-t border-line py-0.5 text-left font-normal">{entry(i)}</th>
              <td className={num}>{formatUnit(stats[i]!.avg, unit)}</td>
              {layout === "full" ? <td className={num}>{formatUnit(stats[i]!.min, unit)}</td> : null}
              <td className={num}>{formatUnit(stats[i]!.max, unit)}</td>
              <td className={num}>{current(i)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
