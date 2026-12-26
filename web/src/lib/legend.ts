/**
 * What a chart's legend says: a short name for each line, its colour, and the
 * numbers beside it.
 *
 * A line's full label is its whole query, and in a chart of one metric by
 * route every label repeats everything but the route. The legend keeps what
 * tells the lines apart; the full label stays in the tooltip.
 */
import { formatValue, OVERFLOW_COLOR, seriesColor, seriesLabel } from "./chartData";

/** A line, as far as naming it goes. */
export interface LegendLine {
  metric: string;
  tags: Record<string, string>;
  /** The author's name for the query, when the query returned one line. */
  name?: string;
}

/** The tag keys whose values differ between lines, or every key of a lone line. */
function tellingKeys(lines: readonly LegendLine[]): string[] {
  const keys = [...new Set(lines.flatMap((l) => Object.keys(l.tags)))].sort();
  if (lines.length < 2) return keys;
  return keys.filter((k) => new Set(lines.map((l) => l.tags[k])).size > 1);
}

/**
 * A short name per line; empty for a lone line without tags or a name, where
 * there is nothing to tell apart. If two short names come out equal, every line
 * without a name of its own gets its full label: a legend with two identical entries identifies neither.
 */
export function shortNames(lines: readonly LegendLine[]): string[] {
  const keys = tellingKeys(lines);
  const metrics = new Set(lines.map((l) => l.metric)).size;
  const names = lines.map((l) => {
    if (l.name) return l.name;
    const own = keys.filter((k) => l.tags[k] !== undefined);
    if (keys.length > 0 && own.length === 0 && metrics === 1) return `(no ${keys.join(", ")})`;
    const tags = own.length === 1 ? l.tags[own[0]!]! || "(empty)" : own.map((k) => `${k}:${l.tags[k]}`).join(" ");
    if (metrics > 1) return tags ? `${l.metric} ${tags}` : l.metric;
    return tags || (lines.length === 1 ? "" : seriesLabel(l));
  });
  return new Set(names).size === names.length ? names : lines.map((l) => l.name ?? seriesLabel(l));
}

const STATUS_KEYS = new Set(["status", "status_class", "level"]);
const STATUS_ROLES: [RegExp, string][] = [
  [/^(5(\d\d|xx)|error|critical)$/i, "var(--color-bad)"],
  [/^(4(\d\d|xx)|warn|warning)$/i, "var(--color-warn)"],
  [/^2(\d\d|xx)$/i, "var(--color-ok)"],
];

/** The colour of a status, or undefined for anything else. */
function statusColor(value: string): string | undefined {
  return STATUS_ROLES.find(([re]) => re.test(value))?.[1];
}

/** The status colour of a tag that is a status, or undefined. */
export function statusTagColor(key: string, value: string): string | undefined {
  return STATUS_KEYS.has(key) ? statusColor(value) : undefined;
}

/** Tag key, then tag value, to its place in the palette. See {@link assignColors}. */
export type ColorMap = ReadonlyMap<string, ReadonlyMap<string, number>>;

/**
 * Gives each tag value one colour for a whole dashboard, in the order the
 * charts are read, so `/api/orders` looks the same in every chart. Only charts
 * split by one tag take part; a line with several tags has no one value to go by.
 */
export function assignColors(charts: readonly (readonly LegendLine[])[]): ColorMap {
  const out = new Map<string, Map<string, number>>();
  for (const lines of charts) {
    const keys = tellingKeys(lines);
    if (keys.length !== 1) continue;
    const key = keys[0]!;
    const places = out.get(key) ?? new Map<string, number>();
    out.set(key, places);
    for (const l of lines) {
      const value = l.tags[key];
      if (value === undefined || places.has(value) || statusTagColor(key, value)) continue;
      places.set(value, places.size);
    }
  }
  return out;
}

/**
 * A colour per line: a status its own (a query named "5xx" counts as one), any
 * other tag value the dashboard's, and grey for the line without the tag.
 * Falls back to the line's position when that would draw two lines alike.
 */
export function lineColors(lines: readonly LegendLine[], map?: ColorMap): string[] {
  const byPosition = lines.map((_, i) => seriesColor(i));
  const named = lines.map((l, i) => statusColor(l.name ?? "") ?? byPosition[i]!);
  const keys = tellingKeys(lines);
  if (keys.length !== 1) return new Set(named).size === named.length ? named : byPosition;
  const key = keys[0]!;
  const colors = lines.map((l, i) => {
    const value = l.tags[key];
    if (value === undefined) return OVERFLOW_COLOR;
    return statusTagColor(key, value) ?? seriesColor(map?.get(key)?.get(value) ?? i);
  });
  return new Set(colors).size === colors.length ? colors : byPosition;
}

/** A line's numbers over the window; null where it has no value at all. */
export interface LineStats {
  avg: number | null;
  min: number | null;
  max: number | null;
  last: number | null;
}

/** Summarises one line, skipping its gaps. */
export function lineStats(ys: readonly (number | null | undefined)[]): LineStats {
  const values = ys.filter((v): v is number => v !== null && v !== undefined);
  if (values.length === 0) return { avg: null, min: null, max: null, last: null };
  return {
    avg: values.reduce((a, b) => a + b, 0) / values.length,
    min: values.reduce((a, b) => Math.min(a, b)),
    max: values.reduce((a, b) => Math.max(a, b)),
    last: values[values.length - 1]!,
  };
}

const BYTES: [number, string][] = [
  [1e12, "TB"],
  [1e9, "GB"],
  [1e6, "MB"],
  [1e3, "kB"],
];

/**
 * A value with its unit, scaled for the units with a natural ladder (time,
 * bytes). A rate shows as `/s`; a unit that is a noun ("jobs") is left to the
 * chart's title, where it is said once.
 */
export function formatUnit(v: number | null | undefined, unit?: string): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return "—";
  const abs = Math.abs(v);
  switch (unit) {
    case "ms":
      return abs >= 1000 ? `${formatValue(v / 1000)} s` : `${formatValue(v)} ms`;
    case "s":
    case "seconds":
      if (abs >= 7200) return `${formatValue(v / 3600)} h`;
      return abs > 0 && abs < 1 ? `${formatValue(v * 1000)} ms` : `${formatValue(v)} s`;
    case "bytes": {
      const step = BYTES.find(([size]) => abs >= size);
      return step ? `${formatValue(v / step[0])} ${step[1]}` : `${formatValue(v)} B`;
    }
    case "%":
      return `${formatValue(v)}%`;
    default:
      return unit?.endsWith("/s") ? `${formatValue(v)}/s` : formatValue(v);
  }
}

/** The size a whole axis is written in: what to divide by, and the suffix. */
function axisScale(max: number, step: number, unit?: string): [number, string] {
  switch (unit) {
    case "ms":
      return max >= 1000 ? [1000, " s"] : [1, " ms"];
    case "s":
    case "seconds":
      if (max < 1) return [1e-3, " ms"];
      return max >= 7200 && step % 900 === 0 ? [3600, " h"] : [1, " s"];
    case "bytes": {
      const found = BYTES.find(([size]) => max >= size);
      return found ? [found[0], ` ${found[1]}`] : [1, " B"];
    }
    default: {
      const suffix = unit === "%" ? "%" : unit?.endsWith("/s") ? "/s" : "";
      const found = max >= 10_000 ? ([[1e12, "T"], [1e9, "G"], [1e6, "M"], [1e3, "k"]] as const).find(([size]) => max >= size) : undefined;
      return found ? [found[0], found[1] + suffix] : [1, suffix];
    }
  }
}

/**
 * Labels for a linear y axis. One scale for all of it, and as many decimals as
 * the step between ticks needs: formatted one by one, 1000 and 1002 ms would
 * both read "1 s".
 */
export function axisLabels(splits: readonly number[], unit?: string): string[] {
  const step = splits.length > 1 ? Math.abs(splits[1]! - splits[0]!) : Math.abs(splits[0] ?? 1) || 1;
  const [div, suffix] = axisScale(Math.max(...splits.map(Math.abs), 0), step, unit);
  const scaled = step / div;
  let decimals = Math.max(0, Math.floor(-Math.log10(scaled)));
  while (decimals < 12 && Math.abs(Number(scaled.toFixed(decimals)) / scaled - 1) > 1e-6) decimals++;
  return splits.map((v) => {
    const n = Number((v / div).toFixed(decimals));
    return `${(n || 0).toLocaleString("en-US", { maximumFractionDigits: decimals })}${suffix}`;
  });
}

/**
 * Labels for a time axis, one line high: the time of day, or the date where a
 * new day starts. `incr` is the seconds between ticks.
 */
export function timeTicks(splits: readonly number[], incr: number): string[] {
  return splits.map((s) => {
    const t = new Date(s * 1000);
    if (incr >= 86_400 || (t.getHours() === 0 && t.getMinutes() === 0 && t.getSeconds() === 0))
      return t.toLocaleDateString([], { month: "short", day: "numeric" });
    return t.toLocaleTimeString([], { hour: "numeric", minute: "2-digit", second: incr < 60 ? "2-digit" : undefined });
  });
}
