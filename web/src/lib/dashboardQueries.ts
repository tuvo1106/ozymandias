/**
 * Turning a dashboard into requests, and the answers back into widgets. Queries go to
 * `/api/v1/query/batch` together, because those that share a selector share work (ADR-0018), in
 * chunks of the 50 a request may hold. A heatmap's `dist:` query has its own endpoint (ADR-0019).
 */
import type { Widget } from "./dashboard";
import { rulesFor } from "./dashboardEditor";
import { MAX_QUERIES_PER_BATCH } from "./dashboardsApi";

/** Where one query in a flattened batch came from. */
export interface QuerySlot {
  widgetId: string;
  /** Index within that widget's own `queries` array. */
  queryIndex: number;
  q: string;
}

/** What a dashboard needs to ask for. */
export interface DashboardRequests {
  /** Queries for `/api/v1/query/batch`, already split into legal chunks. */
  chunks: QuerySlot[][];
  /** Heatmap widgets, each needing its own `/api/v1/query/sketch`. */
  heatmaps: { widgetId: string; q: string }[];
}

/**
 * Whether a widget's type takes no queries, by its rules rather than by name, so a new query-less
 * type is covered. An unknown type's queries are still sent: whether it takes them is unknown.
 */
function takesNoQueries(w: Widget): boolean {
  return rulesFor(w.type)?.queries === "none";
}

/**
 * Everything a dashboard's widgets ask for. Skipped are blank queries, and those left on a type
 * that takes none.
 */
export function collectRequests(widgets: readonly Widget[]): DashboardRequests {
  const slots: QuerySlot[] = [];
  const heatmaps: { widgetId: string; q: string }[] = [];
  for (const w of widgets) {
    if (takesNoQueries(w)) continue;
    (w.queries ?? []).forEach((query, queryIndex) => {
      const q = query.q.trim();
      if (q === "") return;
      if (w.type === "heatmap") heatmaps.push({ widgetId: w.id, q });
      else slots.push({ widgetId: w.id, queryIndex, q });
    });
  }
  const chunks: QuerySlot[][] = [];
  for (let i = 0; i < slots.length; i += MAX_QUERIES_PER_BATCH) {
    chunks.push(slots.slice(i, i + MAX_QUERIES_PER_BATCH));
  }
  return { chunks, heatmaps };
}

/**
 * A stable cache key for a dashboard's batch: the queries themselves, in order, so that an edit is
 * a new entry.
 */
export function requestsKey(requests: DashboardRequests): string {
  return JSON.stringify([requests.chunks.map((c) => c.map((s) => s.q)), requests.heatmaps.map((h) => h.q)]);
}

/**
 * One answer, and the query text it answers. Answers outlive the definition that asked, so paired
 * by position alone, deleting a query would draw a line under another query's name.
 */
export interface Answer<T> {
  /** The trimmed text that was sent for this slot. */
  asked: string;
  result: T;
}

/**
 * Puts a chunk's results back against the slots that asked, by the result's own `index` and not its
 * position.
 */
export function pairResults<T extends { index: number }>(
  slots: readonly QuerySlot[],
  results: readonly T[],
): Map<string, Map<number, Answer<T>>> {
  const byWidget = new Map<string, Map<number, Answer<T>>>();
  for (const result of results) {
    const slot = slots[result.index];
    if (!slot) continue;
    let widget = byWidget.get(slot.widgetId);
    if (!widget) {
      widget = new Map<number, Answer<T>>();
      byWidget.set(slot.widgetId, widget);
    }
    widget.set(slot.queryIndex, { asked: slot.q, result });
  }
  return byWidget;
}

/** Merges the per-chunk maps into one, so a widget's results are in one place. */
export function mergeWidgetResults<T>(maps: readonly Map<string, Map<number, T>>[]): Map<string, Map<number, T>> {
  const out = new Map<string, Map<number, T>>();
  for (const m of maps) {
    for (const [widgetId, byIndex] of m) {
      const existing = out.get(widgetId);
      if (!existing) out.set(widgetId, new Map(byIndex));
      else for (const [i, v] of byIndex) existing.set(i, v);
    }
  }
  return out;
}

/**
 * One widget's results in the order its queries are written, with a hole where there is no answer
 * to the text a query now has.
 */
export function widgetResults<T>(
  widget: Widget,
  byWidget: Map<string, Map<number, Answer<T>>>,
): (T | undefined)[] {
  const byIndex = byWidget.get(widget.id);
  return (widget.queries ?? []).map((query, i) => {
    const answer = byIndex?.get(i);
    return answer && answer.asked === query.q.trim() ? answer.result : undefined;
  });
}

/**
 * A heatmap's sketch, if it answers one of the widget's queries as written now — the same rule as
 * [[widgetResults]], for the one widget that is not in the batch.
 */
export function widgetSketch<S extends { asked: string }>(
  widget: Widget,
  sketches: Map<string, S>,
): S | undefined {
  const sketch = sketches.get(widget.id);
  if (!sketch) return undefined;
  return (widget.queries ?? []).some((q) => q.q.trim() === sketch.asked) ? sketch : undefined;
}

/** What a widget said, as far as warnings go. */
type Said =
  /** Nothing asked: a note, or a widget whose every query is blank. */
  | { kind: "nothing asked" }
  /** Asked, and nothing has come back for its current text yet. */
  | { kind: "waiting" }
  /** Every answer was a refusal, which carries no warnings either way. */
  | { kind: "refused" }
  | { kind: "answered"; warnings: Set<string> };

/**
 * The warnings that every answering widget carries, to be said once above the grid. Only once all
 * have answered, or a sentence would jump; without the widgets whose every query was refused; and
 * only if at least two share it.
 */
export function sharedWarnings<
  R extends { status: string; warnings: readonly string[] },
  S extends { asked: string; data?: { warnings: readonly string[] }; error?: string },
>(
  widgets: readonly Widget[],
  byWidget: Map<string, Map<number, Answer<R>>>,
  sketches: Map<string, S>,
): string[] {
  const said: Said[] = widgets.map((w): Said => {
    if (takesNoQueries(w) || !(w.queries ?? []).some((q) => q.q.trim() !== "")) return { kind: "nothing asked" };
    if (w.type === "heatmap") {
      const s = widgetSketch(w, sketches);
      if (!s) return { kind: "waiting" };
      if (!s.data) return { kind: "refused" };
      return { kind: "answered", warnings: new Set(s.data.warnings) };
    }
    const results = widgetResults(w, byWidget);
    const asked = (w.queries ?? []).map((q) => q.q.trim() !== "");
    if (results.some((r, i) => asked[i] && r === undefined)) return { kind: "waiting" };
    const ok = results.filter((r): r is R => r !== undefined && r.status === "ok");
    if (ok.length === 0) return { kind: "refused" };
    return { kind: "answered", warnings: new Set(ok.flatMap((r) => r.warnings)) };
  });
  if (said.some((s) => s.kind === "waiting")) return [];
  const answered = said.flatMap((s) => (s.kind === "answered" ? [s.warnings] : []));
  if (answered.length < 2) return [];
  const [first, ...rest] = answered as [Set<string>, ...Set<string>[]];
  return [...first].filter((w) => rest.every((s) => s.has(w)));
}

/**
 * The server's sentence for a variable bound to nothing. On a dashboard that is the "All" its own
 * selector shows, so the page leaves it out.
 */
export function unsetVariableWarnings(vars: readonly { name: string }[] | undefined): string[] {
  return (vars ?? [])
    .flatMap((v) => [v.name, v.name.toLowerCase()])
    .map((name) => `$${name} resolved to no filter, so every value of it is included`);
}
