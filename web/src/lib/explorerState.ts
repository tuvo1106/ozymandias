/**
 * The Metrics Explorer's state and its URL encoding. The URL holds the query that was last run,
 * never the draft, so a link is always the question its chart answers (ADR-0022). Parameters of the
 * older structured form are carried in `legacy` for the server to translate. Bad values degrade to
 * defaults, which are omitted.
 */
import { isRangePreset, type RangePreset, type TimeRange } from "./timeRange";

/** Everything that determines the explorer's view. */
export interface ExplorerState {
  /** The metricql query that is charted; "" means none has been run. */
  q: string;
  /**
   * M1's structured parameters, as a query string, when the link has them
   * and no `q`: "" otherwise. The page asks the server to translate them.
   */
  legacy: string;
  range: TimeRange;
  /** Whether a relative range re-queries every 10 s. */
  live: boolean;
}

const DEFAULT_PRESET: RangePreset = "1h";

/** The state of a fresh explorer: no query, last hour, live. */
export const DEFAULT_EXPLORER_STATE: ExplorerState = {
  q: "",
  legacy: "",
  range: { kind: "relative", preset: DEFAULT_PRESET },
  live: true,
};

/** The M1 parameters, in the order M1 wrote them. */
const LEGACY_PARAMS = ["metric", "filter", "by", "agg"] as const;

/**
 * An M1 link's parameters, exactly as sent, or "" when it has none. Not trimmed or checked: the
 * server refuses what it refuses, and the page says so in the server's words.
 */
export function legacyParams(params: URLSearchParams): string {
  const out = new URLSearchParams();
  for (const k of LEGACY_PARAMS) {
    const v = params.get(k);
    if (v !== null && v !== "") out.set(k, v);
  }
  return out.toString();
}

function parseRange(params: URLSearchParams): TimeRange {
  // Number("") is 0, so a blank ?from= would be 1970.
  const int = (name: string): number => {
    const raw = params.get(name);
    return raw === null || raw.trim() === "" ? NaN : Number(raw);
  };
  const from = int("from");
  const to = int("to");
  if (Number.isInteger(from) && Number.isInteger(to) && from < to) {
    return { kind: "absolute", from, to };
  }
  const preset = params.get("range") ?? "";
  return isRangePreset(preset) ? { kind: "relative", preset } : DEFAULT_EXPLORER_STATE.range;
}

/**
 * Reads explorer state from URL search params. `q` wins over M1's parameters when a link carries
 * both: it is the newer spelling, and the only one this explorer writes.
 */
export function parseExplorerState(params: URLSearchParams): ExplorerState {
  const q = (params.get("q") ?? "").trim();
  return {
    q,
    legacy: q ? "" : legacyParams(params),
    range: parseRange(params),
    live: params.get("live") !== "0",
  };
}

/**
 * Writes explorer state as search params, without the defaults. Parsing them gives the same state.
 */
export function serializeExplorerState(state: ExplorerState): URLSearchParams {
  const p = new URLSearchParams();
  if (state.q) p.set("q", state.q);
  // Kept until the server has translated them.
  else for (const [k, v] of new URLSearchParams(state.legacy)) p.set(k, v);
  if (state.range.kind === "absolute") {
    p.set("from", String(state.range.from));
    p.set("to", String(state.range.to));
  } else if (state.range.preset !== DEFAULT_PRESET) {
    p.set("range", state.range.preset);
  }
  if (!state.live) p.set("live", "0");
  return p;
}
