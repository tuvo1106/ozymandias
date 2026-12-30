/**
 * The dashboard editor's model. Every edit is a pure function from one definition to the next, and
 * what it does not touch survives, including fields and values this build does not know. Those must
 * be shown ([[readEnum]], [[unusedFields]], [[unknownKeys]]): dropping one loses it on save, and a
 * `<select>` would display its first option instead.
 *
 * The rules mirror `internal/dashboard/validate.go`, to inform and never to correct. The server
 * refuses.
 */
import {
  COLUMNS,
  type ConditionalFormat,
  type Dashboard,
  type DashboardQuery,
  type Layout,
  type Widget,
  type WidgetType,
} from "./dashboard";
import { clampLayout, newWidgetLayout, pushDown } from "./gridLayout";

/** What a widget type uses. One entry per type, which the compiler requires. */
export interface TypeRules {
  /** A person's name for the type. */
  label: string;
  /** How many queries: none (a note), exactly one (a heatmap), or 1…10. */
  queries: "none" | "one" | "many";
  /** Whether each query needs a reducer, or must not have one. */
  reducer: "required" | "refused";
  /** Per-query `display` (line, area, …). */
  display: boolean;
  yaxis: boolean;
  precision: boolean;
  conditionalFormats: boolean;
  limit: boolean;
  markdown: boolean;
  /**
   * The one field a feed widget draws from instead of queries: the monitor filter, the monitor's
   * uid, or the services' environment. None for the query widgets and a note.
   */
  feed: "monitor_filter" | "monitor_uid" | "env" | "none";
  /** The aggregator the query must, or must not, use. */
  dist: "required" | "refused" | "n/a";
  /** The size a new widget of this type starts at. */
  size: { w: number; h: number };
}

/**
 * Every type's rules. `satisfies` makes a new widget type fail to compile here until someone
 * decides what it uses.
 */
export const TYPE_RULES = {
  timeseries: {
    label: "Timeseries",
    queries: "many",
    reducer: "refused",
    display: true,
    yaxis: true,
    precision: false,
    conditionalFormats: false,
    limit: false,
    markdown: false,
    feed: "none",
    dist: "refused",
    size: { w: 6, h: 3 },
  },
  query_value: {
    label: "Query value",
    queries: "many",
    reducer: "required",
    display: false,
    yaxis: false,
    precision: true,
    conditionalFormats: true,
    limit: false,
    markdown: false,
    feed: "none",
    dist: "refused",
    size: { w: 3, h: 2 },
  },
  toplist: {
    label: "Toplist",
    queries: "many",
    reducer: "required",
    display: false,
    yaxis: false,
    precision: false,
    conditionalFormats: false,
    limit: true,
    markdown: false,
    feed: "none",
    dist: "refused",
    size: { w: 4, h: 3 },
  },
  table: {
    label: "Table",
    queries: "many",
    reducer: "required",
    display: false,
    yaxis: false,
    precision: true,
    conditionalFormats: true,
    limit: false,
    markdown: false,
    feed: "none",
    dist: "refused",
    size: { w: 6, h: 3 },
  },
  heatmap: {
    label: "Heatmap",
    queries: "one",
    reducer: "refused",
    display: false,
    yaxis: true,
    precision: false,
    conditionalFormats: false,
    limit: false,
    markdown: false,
    feed: "none",
    dist: "required",
    size: { w: 6, h: 3 },
  },
  note: {
    label: "Note",
    queries: "none",
    reducer: "refused",
    display: false,
    yaxis: false,
    precision: false,
    conditionalFormats: false,
    limit: false,
    markdown: true,
    feed: "none",
    dist: "n/a",
    size: { w: 4, h: 2 },
  },
  monitor_summary: {
    label: "Monitor summary",
    queries: "none",
    reducer: "refused",
    display: false,
    yaxis: false,
    precision: false,
    conditionalFormats: false,
    limit: true,
    markdown: false,
    feed: "monitor_filter",
    dist: "n/a",
    size: { w: 6, h: 3 },
  },
  alert_value: {
    label: "Alert value",
    queries: "none",
    reducer: "refused",
    display: false,
    yaxis: false,
    precision: false,
    conditionalFormats: false,
    limit: false,
    markdown: false,
    feed: "monitor_uid",
    dist: "n/a",
    size: { w: 3, h: 2 },
  },
  service_summary: {
    label: "Service summary",
    queries: "none",
    reducer: "refused",
    display: false,
    yaxis: false,
    precision: false,
    conditionalFormats: false,
    limit: true,
    markdown: false,
    feed: "env",
    dist: "n/a",
    size: { w: 12, h: 3 },
  },
} as const satisfies Record<WidgetType, TypeRules>;

/** The widget types this build knows, in the order the editor offers them. */
export const WIDGET_TYPES = Object.keys(TYPE_RULES) as WidgetType[];

/** Whether this build knows a widget type. */
export function isWidgetType(v: unknown): v is WidgetType {
  return typeof v === "string" && Object.hasOwn(TYPE_RULES, v);
}

/** The rules for a type, or undefined for one this build does not know. */
export function rulesFor(type: string): TypeRules | undefined {
  return isWidgetType(type) ? TYPE_RULES[type] : undefined;
}

/**
 * A field's value: `absent`, which often has a meaning of its own; `known`; or `unknown`, whose
 * `raw` text the control shows as it is.
 */
export type EnumReading<T extends string> =
  | { kind: "absent" }
  | { kind: "known"; value: T }
  | { kind: "unknown"; raw: string };

/**
 * Reads an enum-valued field. Anything present that is not a known value is `unknown`, because
 * saving will send it.
 */
export function readEnum<T extends string>(
  value: unknown,
  known: readonly T[],
): EnumReading<T> {
  if (value === undefined) return { kind: "absent" };
  if (typeof value === "string" && (known as readonly string[]).includes(value))
    return { kind: "known", value: value as T };
  return { kind: "unknown", raw: typeof value === "string" ? value : JSON.stringify(value) };
}

/** How a timeseries query may be drawn; absent means `line`. */
export const DISPLAYS = ["line", "area", "bars", "points"] as const;
/** How a line reduces to one number, as `isReducer` accepts. */
export const REDUCER_OPTIONS = ["last", "avg", "sum", "min", "max"] as const;
/** A conditional format's comparisons. */
export const OPS = [">", ">=", "<", "<=", "=", "!="] as const;
/** A y-axis scale; absent means `linear`. */
export const SCALES = ["linear", "log"] as const;
/**
 * The palette names a conditional format may use. `gray` and `grey` are both
 * drawn; the editor offers one spelling and accepts either.
 */
export const FORMAT_COLORS = ["red", "yellow", "green", "blue", "grey", "gray"] as const;
/** One of [[FORMAT_COLORS]]. */
export type FormatColor = (typeof FORMAT_COLORS)[number];

/**
 * A number typed into a field whose absence means something: "" is absent, "0" is zero, and a
 * half-typed `-` is neither, and is not written: `JSON.stringify` saves NaN as null.
 */
export type NumberReading =
  | { kind: "absent" }
  | { kind: "number"; value: number }
  | { kind: "invalid"; reason: string };

/** Reads an optional numeric input. */
export function readNumber(
  text: string,
  opts: { integer?: boolean; min?: number; max?: number } = {},
): NumberReading {
  const t = text.trim();
  if (t === "") return { kind: "absent" };
  const v = Number(t);
  if (!Number.isFinite(v)) return { kind: "invalid", reason: "a number" };
  if (opts.integer && !Number.isInteger(v))
    return { kind: "invalid", reason: "a whole number" };
  if (opts.min !== undefined && v < opts.min)
    return { kind: "invalid", reason: `at least ${opts.min}` };
  if (opts.max !== undefined && v > opts.max)
    return { kind: "invalid", reason: `at most ${opts.max}` };
  return { kind: "number", value: v };
}

/** A field a widget carries that its type does not use. */
export interface UnusedField {
  /** Where it is: a widget field, or one query's field. */
  field:
    | "queries"
    | "markdown"
    | "limit"
    | "precision"
    | "yaxis"
    | "conditional_formats"
    | "display"
    | "reducer"
    | "monitor_filter"
    | "monitor_uid"
    | "env";
  /** The query it belongs to, for a per-query field. */
  query?: number;
  /** Why the server will refuse it. */
  message: string;
}

/**
 * Every field a widget carries that its type does not use, usually left by a type change. The
 * server refuses them, so the editor lists each with a Remove button. By key, not truthiness:
 * `precision: 0` is present.
 */
export function unusedFields(w: Widget): UnusedField[] {
  const rules = rulesFor(w.type);
  if (!rules) return []; // an unknown type's rules are unknown too
  const name = rules.label.toLowerCase();
  const aName = `${/^[aeiou]/.test(name) ? "an" : "a"} ${name}`;
  const AName = aName[0]!.toUpperCase() + aName.slice(1);
  const out: UnusedField[] = [];
  const has = (k: keyof Widget) => Object.hasOwn(w, k) && w[k] !== undefined;
  if (rules.queries === "none" && (w.queries?.length ?? 0) > 0)
    out.push({ field: "queries", message: `${AName} has no queries.` });
  if (!rules.markdown && has("markdown") && w.markdown !== "")
    out.push({ field: "markdown", message: `Markdown belongs to a note, not ${aName}.` });
  if (!rules.limit && has("limit") && w.limit !== 0)
    out.push({ field: "limit", message: `A limit belongs to a toplist, a monitor summary or a service summary, not ${aName}.` });
  if (rules.feed !== "monitor_filter" && has("monitor_filter"))
    out.push({ field: "monitor_filter", message: `A monitor filter belongs to a monitor summary, not ${aName}.` });
  if (rules.feed !== "monitor_uid" && has("monitor_uid") && w.monitor_uid !== "")
    out.push({ field: "monitor_uid", message: `A monitor belongs to an alert value, not ${aName}.` });
  if (rules.feed !== "env" && has("env") && w.env !== "")
    out.push({ field: "env", message: `An environment belongs to a service summary, not ${aName}.` });
  if (!rules.precision && has("precision"))
    out.push({ field: "precision", message: `Precision belongs to a query value or a table, not ${aName}.` });
  if (!rules.yaxis && has("yaxis"))
    out.push({ field: "yaxis", message: `A y-axis belongs to a timeseries or a heatmap, not ${aName}.` });
  if (!rules.conditionalFormats && (w.conditional_formats?.length ?? 0) > 0)
    out.push({
      field: "conditional_formats",
      message: `Conditional formats belong to a query value or a table, not ${aName}.`,
    });
  if (rules.queries !== "none") {
    (w.queries ?? []).forEach((q, i) => {
      if (!rules.display && q.display !== undefined)
        out.push({ field: "display", query: i, message: `Display belongs to a timeseries, not ${aName}.` });
      if (rules.reducer === "refused" && q.reducer !== undefined)
        out.push({
          field: "reducer",
          query: i,
          message: `${AName} draws every bucket, so a reducer would be ignored.`,
        });
    });
  }
  return out;
}

/** The fields this build reads on each object of a definition. */
const KNOWN_KEYS = {
  dashboard: ["uid", "title", "description", "template", "template_vars", "widgets"],
  widget: [
    "id",
    "type",
    "title",
    "layout",
    "queries",
    "yaxis",
    "precision",
    "conditional_formats",
    "limit",
    "markdown",
    "monitor_filter",
    "monitor_uid",
    "env",
  ],
  query: ["q", "name", "display", "reducer"],
} as const;

/**
 * Keys on an object that this build does not read. The editor keeps them through every save, and
 * lists them.
 */
export function unknownKeys(obj: object, kind: keyof typeof KNOWN_KEYS): string[] {
  const known: readonly string[] = KNOWN_KEYS[kind];
  return Object.keys(obj).filter((k) => !known.includes(k));
}

/**
 * The aggregator a query starts with, read off its text, only to hint at the heatmap's `dist:`
 * rule.
 */
export function leadingAggregator(q: string): string | undefined {
  return /^\s*([A-Za-z][A-Za-z0-9]*)\s*:/.exec(q)?.[1]?.toLowerCase();
}

/** An object with `patch` applied, and every key the patch sets to undefined removed. */
function withFields<T extends object>(obj: T, patch: Partial<T>): T {
  const out = { ...obj } as Record<string, unknown>;
  for (const [k, v] of Object.entries(patch)) {
    if (v === undefined) delete out[k];
    else out[k] = v;
  }
  return out as T;
}

/** An id no widget on the dashboard has: `w1`, `w2`, … */
export function nextWidgetId(widgets: readonly Widget[]): string {
  const taken = new Set(widgets.map((w) => w.id));
  for (let n = widgets.length + 1; ; n++) if (!taken.has(`w${n}`)) return `w${n}`;
}

/** Every edit the editor can make. */
export type EditorAction =
  | { type: "replace"; dashboard: Dashboard }
  | { type: "setMeta"; patch: Partial<Pick<Dashboard, "title" | "description" | "uid" | "template_vars">> }
  | { type: "addWidget"; widgetType: WidgetType }
  | { type: "duplicateWidget"; id: string }
  | { type: "removeWidget"; id: string }
  | { type: "setWidget"; id: string; patch: Partial<Widget> }
  | { type: "setType"; id: string; to: WidgetType }
  | { type: "setLayout"; id: string; layout: Layout; settle: boolean }
  | { type: "removeUnused"; id: string; field: UnusedField }
  | { type: "addQuery"; id: string }
  | { type: "removeQuery"; id: string; index: number }
  | { type: "setQuery"; id: string; index: number; patch: Partial<DashboardQuery> }
  | { type: "addFormat"; id: string }
  | { type: "removeFormat"; id: string; index: number }
  | { type: "setFormat"; id: string; index: number; patch: Partial<ConditionalFormat> };

/** A new widget of a type, with nothing chosen on its behalf. */
function newWidget(type: WidgetType, widgets: readonly Widget[]): Widget {
  const rules = TYPE_RULES[type];
  const base: Widget = {
    id: nextWidgetId(widgets),
    type,
    title: `New ${rules.label.toLowerCase()}`,
    layout: newWidgetLayout(widgets, rules.size.w, rules.size.h),
  };
  // No default reducer: which number a toplist ranks by is the author's to say.
  if (rules.markdown) return { ...base, markdown: "" };
  if (rules.feed === "monitor_uid") return { ...base, monitor_uid: "" };
  return rules.queries === "none" ? base : { ...base, queries: [{ q: "" }] };
}

function mapWidget(d: Dashboard, id: string, f: (w: Widget) => Widget): Dashboard {
  return { ...d, widgets: d.widgets.map((w) => (w.id === id ? f(w) : w)) };
}

/**
 * Applies one edit. Pure; an edit naming a widget or query that does not exist changes nothing
 * rather than throwing, because the UI that sent it can be one render behind a removal.
 */
export function editDashboard(d: Dashboard, a: EditorAction): Dashboard {
  switch (a.type) {
    case "replace":
      return a.dashboard;
    case "setMeta":
      return withFields(d, a.patch as Partial<Dashboard>);
    case "addWidget":
      return { ...d, widgets: [...d.widgets, newWidget(a.widgetType, d.widgets)] };
    case "duplicateWidget": {
      const src = d.widgets.find((w) => w.id === a.id);
      if (!src) return d;
      const copy: Widget = {
        ...structuredClone(src),
        id: nextWidgetId(d.widgets),
        layout: newWidgetLayout(d.widgets, src.layout.w, src.layout.h),
      };
      return { ...d, widgets: [...d.widgets, copy] };
    }
    case "removeWidget":
      return { ...d, widgets: d.widgets.filter((w) => w.id !== a.id) };
    case "setWidget":
      return mapWidget(d, a.id, (w) => withFields(w, a.patch));
    case "setType":
      // What the new type does not use stays, for the author to remove (see [[unusedFields]]).
      return mapWidget(d, a.id, (w) => {
        const next: Widget = { ...w, type: a.to };
        const rules = TYPE_RULES[a.to];
        if (rules.queries !== "none" && (next.queries?.length ?? 0) === 0) next.queries = [{ q: "" }];
        if (rules.markdown && next.markdown === undefined) next.markdown = "";
        if (rules.feed === "monitor_uid" && next.monitor_uid === undefined) next.monitor_uid = "";
        return next;
      });
    case "setLayout": {
      const moved = mapWidget(d, a.id, (w) => ({ ...w, layout: clampLayout(a.layout) }));
      return a.settle ? { ...moved, widgets: pushDown(moved.widgets, a.id) } : moved;
    }
    case "removeUnused":
      return mapWidget(d, a.id, (w) => {
        const f = a.field;
        if (f.query !== undefined) {
          const queries = (w.queries ?? []).map((q, i) =>
            i === f.query ? withFields(q, { [f.field]: undefined } as Partial<DashboardQuery>) : q,
          );
          return { ...w, queries };
        }
        return withFields(w, { [f.field]: undefined } as Partial<Widget>);
      });
    case "addQuery":
      return mapWidget(d, a.id, (w) => ({ ...w, queries: [...(w.queries ?? []), { q: "" }] }));
    case "removeQuery":
      return mapWidget(d, a.id, (w) => ({ ...w, queries: (w.queries ?? []).filter((_, i) => i !== a.index) }));
    case "setQuery":
      return mapWidget(d, a.id, (w) => ({
        ...w,
        queries: (w.queries ?? []).map((q, i) => (i === a.index ? withFields(q, a.patch) : q)),
      }));
    case "addFormat":
      return mapWidget(d, a.id, (w) => ({
        ...w,
        conditional_formats: [...(w.conditional_formats ?? []), { op: ">", value: 0, color: "red" }],
      }));
    case "removeFormat":
      return mapWidget(d, a.id, (w) => {
        const rest = (w.conditional_formats ?? []).filter((_, i) => i !== a.index);
        return withFields(w, { conditional_formats: rest.length ? rest : undefined });
      });
    case "setFormat":
      return mapWidget(d, a.id, (w) => ({
        ...w,
        conditional_formats: (w.conditional_formats ?? []).map((f, i) =>
          i === a.index ? withFields(f, a.patch) : f,
        ),
      }));
  }
}

/** The columns a stored dashboard has that a definition must not. */
export const DATABASE_FIELDS = ["id", "provisioned", "created_at", "updated_at"] as const;

/**
 * A definition without the columns the API adds when it serves one, and refuses when it is sent
 * back.
 */
export function definitionOf(d: Dashboard): { definition: Dashboard; dropped: string[] } {
  const out: Record<string, unknown> = { ...d };
  const dropped: string[] = [];
  for (const k of DATABASE_FIELDS) {
    if (Object.hasOwn(out, k)) {
      dropped.push(k);
      delete out[k];
    }
  }
  return { definition: out as unknown as Dashboard, dropped };
}

/** The JSON an export writes: the definition alone, two-space indented. */
export function exportDefinition(d: Dashboard): string {
  return JSON.stringify(definitionOf(d).definition, null, 2) + "\n";
}

/**
 * A copy to be saved as a new dashboard, without the `uid`, which would be a 409. A long title is
 * cut for " (copy)" and, for a template instance, keeps its `service`, which tells two apart.
 */
export function copyOf(d: Dashboard, service?: string): Dashboard {
  const { definition } = definitionOf(d);
  const rest: Record<string, unknown> = { ...definition };
  delete rest.uid;
  return { ...(rest as unknown as Dashboard), title: copyTitle(definition.title, service) };
}

function copyTitle(title: string, service: string | undefined): string {
  const tail = service === undefined ? "" : `: ${service}`;
  const enc = new TextEncoder();
  if (tail === "" || !title.endsWith(tail) || enc.encode(tail + COPY_SUFFIX).length > MAX_TITLE_BYTES)
    return withSuffix(title, COPY_SUFFIX, MAX_TITLE_BYTES);
  return withSuffix(title.slice(0, title.length - tail.length), tail + COPY_SUFFIX, MAX_TITLE_BYTES);
}

/**
 * The draft with a timeseries widget charting `q` added below everything else, and that widget's
 * id. Titled with the query until the author names it.
 */
export function withQueryWidget(d: Dashboard, q: string): { dashboard: Dashboard; id: string } {
  const widget: Widget = {
    ...newWidget("timeseries", d.widgets),
    title: withSuffix(q.replace(/\s+/g, " ").trim(), "", MAX_TITLE_BYTES),
    queries: [{ q }],
  };
  return { dashboard: { ...d, widgets: [...d.widgets, widget] }, id: widget.id };
}

/** The server's title limit, in UTF-8 bytes (`dashboard.MaxTitle`). */
export const MAX_TITLE_BYTES = 200;
const COPY_SUFFIX = " (copy)";

/** `text + suffix`, with `text` cut on a code point so that the whole fits in `max` UTF-8 bytes. */
export function withSuffix(text: string, suffix: string, max: number): string {
  const enc = new TextEncoder();
  const room = max - enc.encode(suffix).length;
  let out = "";
  let used = 0;
  for (const ch of text) {
    const n = enc.encode(ch).length;
    if (used + n > room) break;
    out += ch;
    used += n;
  }
  return out + suffix;
}

/** The result of reading pasted or uploaded JSON as a definition. */
export type ImportReading =
  | { kind: "empty" }
  | { kind: "notJson"; message: string }
  | { kind: "notDashboard"; problems: string[] }
  | { kind: "ok"; dashboard: Dashboard; dropped: string[] };

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/**
 * Reads imported text, naming every problem. It checks the shapes that the editor and preview read
 * without checking, since a wrong one is a TypeError in a render. Wrong values are left to the
 * editor's fields and the server.
 */
export function readImport(text: string): ImportReading {
  if (text.trim() === "") return { kind: "empty" };
  let body: unknown;
  try {
    body = JSON.parse(text);
  } catch (e) {
    return { kind: "notJson", message: e instanceof Error ? e.message : String(e) };
  }
  if (!isRecord(body)) return { kind: "notDashboard", problems: ["It is not a JSON object."] };
  const problems: string[] = [];
  if (typeof body.title !== "string") problems.push("title is missing or not a string.");
  if (!Array.isArray(body.widgets)) problems.push("widgets is missing or not a list.");
  else
    body.widgets.forEach((w: unknown, i) => {
      if (!isRecord(w)) return problems.push(`widgets[${i}] is not an object.`);
      if (typeof w.id !== "string") problems.push(`widgets[${i}]: id is missing or not a string.`);
      if (typeof w.type !== "string") problems.push(`widgets[${i}]: type is missing or not a string.`);
      const l = w.layout;
      if (!isRecord(l) || !["x", "y", "w", "h"].every((k) => typeof l[k] === "number" && Number.isFinite(l[k])))
        problems.push(`widgets[${i}]: layout needs numeric x, y, w and h.`);
      if (w.queries !== undefined && (!Array.isArray(w.queries) || !w.queries.every((q) => isRecord(q) && typeof q.q === "string")))
        problems.push(`widgets[${i}]: queries must be a list of {"q": "…"}.`);
      // The editor calls string methods on these.
      for (const k of ["title", "markdown"] as const)
        if (w[k] !== undefined && typeof w[k] !== "string") problems.push(`widgets[${i}]: ${k} is not a string.`);
      if (w.yaxis !== undefined && !isRecord(w.yaxis)) problems.push(`widgets[${i}]: yaxis is not an object.`);
      if (w.conditional_formats !== undefined && (!Array.isArray(w.conditional_formats) || !w.conditional_formats.every(isRecord)))
        problems.push(`widgets[${i}]: conditional_formats must be a list of objects.`);
    });
  if (body.description !== undefined && typeof body.description !== "string") problems.push("description is not a string.");
  if (body.template_vars !== undefined) {
    if (!Array.isArray(body.template_vars)) problems.push("template_vars is not a list.");
    else
      body.template_vars.forEach((v: unknown, i) => {
        if (!isRecord(v)) return problems.push(`template_vars[${i}] is not an object.`);
        if (typeof v.name !== "string") problems.push(`template_vars[${i}]: name is missing or not a string.`);
        if (typeof v.tag !== "string") problems.push(`template_vars[${i}]: tag is missing or not a string.`);
        if (v.default !== undefined && typeof v.default !== "string") problems.push(`template_vars[${i}]: default is not a string.`);
      });
  }
  if (problems.length) return { kind: "notDashboard", problems };
  const { definition, dropped } = definitionOf(body as unknown as Dashboard);
  return { kind: "ok", dashboard: definition, dropped };
}

/**
 * Whether two drafts are the same definition, whatever the order of their keys: removing a field
 * and typing it back is not a change. Array order counts.
 */
export function sameDefinition(a: Dashboard, b: Dashboard): boolean {
  return canonical(a) === canonical(b);
}

/** JSON with every object's keys sorted, equal when two definitions are the same. */
export function canonical(v: unknown): string {
  return JSON.stringify(v, (_k, value: unknown) =>
    isRecord(value)
      ? Object.fromEntries(Object.keys(value).sort().map((k) => [k, value[k]]))
      : value,
  );
}

/** Whether a layout is on the grid as the server counts it. */
export function layoutProblem(l: Layout): string | undefined {
  if (!(l.w > 0 && l.h > 0)) return "width and height must be positive";
  if (l.x < 0 || l.y < 0) return "position cannot be negative";
  if (l.x + l.w > COLUMNS) return `extends past column ${COLUMNS}`;
  return undefined;
}
