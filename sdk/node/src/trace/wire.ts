/**
 * The pure parts of the trace wire protocol (docs/wire-protocol.md §B): span shape, limits, head
 * sampling, path normalizing and propagation. A port of `pkg/wire/traces.go`, checked against the
 * same vectors as Go and Python: services that decide differently make a bug no single one can see.
 *
 * @module
 */

/** One span on the wire (§B). `parent_id` is null for a trace root. */
export interface WireSpan {
  trace_id: string;
  span_id: string;
  parent_id: string | null;
  service: string;
  name: string;
  resource: string;
  type: string;
  /** Unix microseconds. */
  start: number;
  /** Microseconds, never negative. */
  duration: number;
  error: 0 | 1;
  meta: Record<string, string>;
  metrics: Record<string, number>;
}

/** Limits from wire-protocol.md §B; the agent refuses or truncates beyond them. */
export const LIMITS = {
  maxServiceBytes: 100,
  maxNameBytes: 100,
  maxResourceBytes: 5000,
  maxMetaValueBytes: 5000,
  maxMetaKeyBytes: 100,
  maxMetaEntries: 100,
  maxMetricEntries: 50,
  maxChunksPerRequest: 1000,
  maxSpansPerChunk: 5000,
} as const;

/** The span types the agent accepts; anything else becomes `custom`. */
export const SPAN_TYPES: ReadonlySet<string> = new Set(["web", "db", "cache", "queue", "http", "worker", "custom"]);

/** Knuth's multiplicative hash constant, the same one `wire.SamplingMultiplier` uses. */
const SAMPLING_MULTIPLIER = 1111111111111111111n;
const MASK64 = (1n << 64n) - 1n;
const TWO_POW_64 = 2 ** 64;
const LOWER_HEX = /^[0-9a-f]+$/;

/**
 * Whether to keep a trace at `rate`: `(low64(trace_id) * 1111111111111111111 mod 2^64) < rate *
 * 2^64`, so that every service reaches the same verdict. BigInt, because doubles would lose the low
 * bits and disagree with Go and Python on some ids.
 */
export function sampleKeep(traceId: string, rate: number): boolean {
  if (!(rate > 0)) return false;
  if (rate >= 1) return true;
  if (traceId.length !== 32) return false;
  const lowHex = traceId.slice(16);
  if (!LOWER_HEX.test(lowHex)) return false;
  const low = BigInt("0x" + lowHex);
  const threshold = BigInt(Math.floor(rate * TWO_POW_64));
  return ((low * SAMPLING_MULTIPLIER) & MASK64) < threshold;
}

function isDigit(c: number): boolean {
  return c >= 48 && c <= 57;
}
function isHexLetter(c: number): boolean {
  return (c >= 97 && c <= 102) || (c >= 65 && c <= 70);
}
function isAlpha(c: number): boolean {
  return (c >= 97 && c <= 122) || (c >= 65 && c <= 90);
}

function isUUID(s: string): boolean {
  if (s.length !== 36) return false;
  for (let i = 0; i < 36; i++) {
    const c = s.charCodeAt(i);
    if (i === 8 || i === 13 || i === 18 || i === 23) {
      if (c !== 45) return false;
    } else if (!isDigit(c) && !isHexLetter(c)) {
      return false;
    }
  }
  return true;
}

function isIDSegment(s: string): boolean {
  if (s === "") return false;
  let digits = true;
  let hex = true;
  let nano = true;
  let hasDigit = false;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    const d = isDigit(c);
    if (d) hasDigit = true;
    else digits = false;
    if (!d && !isHexLetter(c)) hex = false;
    if (!d && !isAlpha(c) && c !== 95 && c !== 45) nano = false;
  }
  return digits || isUUID(s) || (hex && s.length >= 12) || (nano && s.length >= 16 && hasDigit);
}

/**
 * Turns a URL path into a low-cardinality route (§B): ids become `:id`, the query and fragment go,
 * and at most 8 segments stay. Identical to `wire.NormalizePath`.
 */
export function normalizePath(path: string): string {
  const cut = path.search(/[?#]/);
  if (cut >= 0) path = path.slice(0, cut);
  if (path === "" || path === "/") return "/";
  let segs = (path.startsWith("/") ? path.slice(1) : path).split("/");
  if (segs.length > 8) segs = segs.slice(0, 8);
  return "/" + segs.map((s) => (isIDSegment(s) ? ":id" : s)).join("/");
}

/** Propagation header carrying the trace id (§B). */
export const HEADER_TRACE_ID = "x-ozy-trace-id";
/** Propagation header carrying the caller's span id. */
export const HEADER_PARENT_ID = "x-ozy-parent-id";
/** Propagation header carrying the sampling priority. */
export const HEADER_PRIORITY = "x-ozy-sampling-priority";

/** W3C Trace Context: what OpenTelemetry services send and read. */
export const HEADER_TRACEPARENT = "traceparent";
/** Vendor data next to `traceparent`; ours is the sampling priority, `ozy=p:1`. */
export const HEADER_TRACESTATE = "tracestate";

/** What the headers of an inbound call say: the caller's span and its priority. */
export interface ParsedPropagation {
  traceId: string;
  parentId: string;
  priority: number;
}

function validId(id: string, len: number): boolean {
  return id.length === len && LOWER_HEX.test(id) && !/^0+$/.test(id);
}

/**
 * Reads the three propagation headers (§B). Anything malformed is null: the receiver starts a new
 * trace rather than continue a corrupt one. Never throws.
 */
export function parsePropagation(traceId: unknown, parentId: unknown, priority: unknown): ParsedPropagation | null {
  if (typeof traceId !== "string" || typeof parentId !== "string") return null;
  const tid = traceId.trim().toLowerCase();
  const pid = parentId.trim().toLowerCase();
  if (!validId(tid, 32) || !validId(pid, 16)) return null;
  let prio = 1;
  if (priority !== undefined && priority !== null) {
    const p = String(priority).trim();
    if (p !== "") {
      if (p !== "-1" && p !== "0" && p !== "1" && p !== "2") return null;
      prio = Number(p);
    }
  }
  return { traceId: tid, parentId: pid, priority: prio };
}

const TRACEPARENT = /^([0-9a-f]{2})-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}(-.*)?$/;

/**
 * Reads W3C `traceparent` and `tracestate`; null if malformed. The priority is null unless one of
 * our SDKs put it in `tracestate`. The sampled flag is not used in its place: proxies commonly send
 * it unset, and believing them would drop every trace.
 */
export function parseTraceparent(header: unknown, state: unknown): { traceId: string; parentId: string; priority: number | null } | null {
  const m = typeof header === "string" ? TRACEPARENT.exec(header.trim()) : null;
  if (!m) return null;
  const [, version, traceId, parentId, more] = m as unknown as [string, string, string, string, string | undefined];
  if (version === "ff" || (version === "00" && more !== undefined)) return null;
  if (!validId(traceId, 32) || !validId(parentId, 16)) return null;
  return { traceId, parentId, priority: tracestatePriority(typeof state === "string" ? state : "") };
}

function tracestatePriority(state: string): number | null {
  const ours = state.split(",").map((e) => e.trim()).find((e) => e.startsWith("ozy="));
  const field = ours?.slice(4).split(";").find((f) => /^p:(-1|0|1|2)$/.test(f));
  // Anyone can send this header, so it cannot ask for failures to be hidden.
  return field ? Math.max(Number(field.slice(2)), 0) : null;
}

/** Cuts `s` to at most `n` UTF-8 bytes without splitting a code point. */
export function truncBytes(s: string, n: number): string {
  if (s.length * 3 <= n) return s;
  const buf = Buffer.from(s, "utf8");
  if (buf.length <= n) return s;
  let cut = n;
  while (cut > 0 && (buf[cut]! & 0xc0) === 0x80) cut--;
  return buf.subarray(0, cut).toString("utf8");
}

/** The metrics that tell the agent what to do with a span: never the ones dropped for room. */
const RESERVED_METRICS = ["_sampling_priority", "_top_level", "_measured"];

function limitRecord<V>(
  src: Record<string, V>,
  maxEntries: number,
  fix: (v: V) => V | undefined,
  reserved: readonly string[] = [],
): Record<string, V> {
  const keys = Object.keys(src).filter((k) => k !== "" && Buffer.byteLength(k) <= LIMITS.maxMetaKeyBytes);
  keys.sort((a, b) => Number(reserved.includes(b)) - Number(reserved.includes(a)) || (a < b ? -1 : 1));
  const out: Record<string, V> = {};
  let n = 0;
  for (const k of keys) {
    if (n >= maxEntries) break;
    const v = fix(src[k] as V);
    if (v === undefined) continue;
    out[k] = v;
    n++;
  }
  return out;
}

/**
 * Applies the agent's rules for a span here, in place, so that the agent never refuses one whole.
 * Over-long names are cut, and surplus entries dropped in sorted key order, as the agent does.
 */
export function normalizeWireSpan(sp: WireSpan): WireSpan {
  if (!SPAN_TYPES.has(sp.type)) sp.type = "custom";
  sp.service = truncBytes(String(sp.service), LIMITS.maxServiceBytes);
  sp.name = truncBytes(String(sp.name), LIMITS.maxNameBytes);
  if (sp.service === "") sp.service = "unknown";
  if (sp.name === "") sp.name = "unnamed";
  sp.resource = truncBytes(String(sp.resource), LIMITS.maxResourceBytes);
  if (sp.error !== 1) sp.error = 0;
  if (!(sp.duration >= 0)) sp.duration = 0;
  if (Object.keys(sp.meta).length > 0) {
    sp.meta = limitRecord(sp.meta, LIMITS.maxMetaEntries, (v) => truncBytes(String(v), LIMITS.maxMetaValueBytes));
  }
  if (Object.keys(sp.metrics).length > 0) {
    sp.metrics = limitRecord(sp.metrics, LIMITS.maxMetricEntries, (v) => (Number.isFinite(v) ? v : undefined), RESERVED_METRICS);
  }
  return sp;
}
