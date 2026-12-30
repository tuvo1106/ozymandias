/**
 * A dashboard view's state and its URL encoding; the URL is the only copy.
 *
 * A variable is `var.<name>=<value>`. Absent means the definition's default, and empty means every
 * value: otherwise clearing a selector would snap back to the default.
 */
import type { TemplateVar } from "./dashboard";
import { isRangePreset, type RangePreset, type TimeRange } from "./timeRange";

const DEFAULT_PRESET: RangePreset = "1h";

/** Everything that determines what a dashboard view shows. */
export interface DashboardViewState {
  range: TimeRange;
  /** Whether a relative range re-queries on the refresh interval. */
  live: boolean;
  /**
   * The chosen value per variable name. A name absent from the map has not
   * been chosen; a name mapped to "" is explicitly "all".
   */
  vars: Record<string, string>;
  /** Whether timeseries widgets mark monitor transitions in the window. */
  events: boolean;
}

/** A fresh view: the last hour, live, nothing chosen, no event markers. */
export const DEFAULT_VIEW_STATE: DashboardViewState = {
  range: { kind: "relative", preset: DEFAULT_PRESET },
  live: true,
  vars: {},
  events: false,
};

/** The prefix a variable takes in the URL, matching the query API's own. */
export const VAR_PREFIX = "var.";

function parseRange(params: URLSearchParams): TimeRange {
  // Number("") is 0, so a blank ?from= would be 1970.
  const int = (name: string): number => {
    const raw = params.get(name);
    return raw === null || raw.trim() === "" ? NaN : Number(raw);
  };
  const from = int("from");
  const to = int("to");
  if (Number.isInteger(from) && Number.isInteger(to) && from < to) return { kind: "absolute", from, to };
  const preset = params.get("range") ?? "";
  return isRangePreset(preset) ? { kind: "relative", preset } : DEFAULT_VIEW_STATE.range;
}

/**
 * Reads view state from the URL. A malformed field falls back to its default. Variable names are
 * lower-cased, as the lexer does.
 */
export function parseViewState(params: URLSearchParams): DashboardViewState {
  const vars: Record<string, string> = {};
  for (const [key, value] of params) {
    if (key.startsWith(VAR_PREFIX) && key.length > VAR_PREFIX.length) {
      vars[key.slice(VAR_PREFIX.length).toLowerCase()] = value.trim();
    }
  }
  return { range: parseRange(params), live: params.get("live") !== "0", vars, events: params.get("events") === "1" };
}

/**
 * Writes view state as search params without the defaults. A cleared variable is kept: the empty
 * value says so.
 */
export function serializeViewState(state: DashboardViewState): URLSearchParams {
  const params = new URLSearchParams();
  if (state.range.kind === "absolute") {
    params.set("from", String(state.range.from));
    params.set("to", String(state.range.to));
  } else if (state.range.preset !== DEFAULT_PRESET) {
    params.set("range", state.range.preset);
  }
  if (!state.live) params.set("live", "0");
  if (state.events) params.set("events", "1");
  for (const name of Object.keys(state.vars).sort()) params.set(VAR_PREFIX + name, state.vars[name] ?? "");
  return params;
}

/** The keys [[serializeViewState]] owns: the range, `live`, `events`, and every `var.*`. */
function isViewStateKey(key: string): boolean {
  return key === "range" || key === "from" || key === "to" || key === "live" || key === "events" || key.startsWith(VAR_PREFIX);
}

/**
 * `params` with its view state replaced and every other parameter kept, such as the editor's
 * `?copy=`.
 */
export function withViewState(params: URLSearchParams, state: DashboardViewState): URLSearchParams {
  const next = new URLSearchParams();
  for (const [k, v] of params) if (!isViewStateKey(k)) next.append(k, v);
  for (const [k, v] of serializeViewState(state)) next.append(k, v);
  return next;
}

/**
 * The value a selector shows: the URL's, else the default, else all. A definition's "*" and "" both
 * become "".
 */
export function selectedValue(v: TemplateVar, state: DashboardViewState): string {
  const chosen = state.vars[v.name.toLowerCase()];
  if (chosen !== undefined) return chosen;
  const fallback = (v.default ?? "").trim();
  return fallback === "*" ? "" : fallback;
}

/**
 * Binds every declared variable to `key:value` tags. None means every value; an unbound `$var` is
 * an error on the server, so each is bound even when empty.
 */
export function bindVars(vars: readonly TemplateVar[] | undefined, state: DashboardViewState): Record<string, string[]> {
  const out: Record<string, string[]> = {};
  for (const v of vars ?? []) {
    const value = selectedValue(v, state);
    out[v.name.toLowerCase()] = value === "" ? [] : [`${v.tag}:${value}`];
  }
  return out;
}
