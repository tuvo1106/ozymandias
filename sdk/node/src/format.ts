/**
 * extended StatsD line formatting (docs/wire-protocol.md §A): the only part of the SDK that decides
 * bytes. Pure functions, checked against goldens the Go parser and the Python SDK load too.
 *
 * The agent normalizes names and tags. The client only keeps a bad value from corrupting the
 * framing: `|`, `,`, `:` and newline.
 *
 * @module
 */

/** The extended StatsD metric types this SDK emits (wire-protocol §A table). */
export type MetricType = "c" | "g" | "h" | "d" | "ms" | "s";

/**
 * Formats a number in the canonical form of wire-protocol §A: the shortest digits that round-trip,
 * positional for exponents in `[-4, 16)`. Null for NaN and ±Infinity.
 *
 * Not `String(value)`, whose thresholds differ: the two SDKs promise the same bytes for the same
 * call.
 */
export function formatNumber(value: number): string | null {
  if (!Number.isFinite(value)) return null;
  if (value === 0) return "0"; // normalizes -0, which String would print as "0" anyway
  const [mantissa, exponent] = value.toExponential().split("e");
  const exp = Number(exponent);
  if (exp >= -4 && exp < 16) {
    // String is positional from 1e-6 up to 1e21.
    return String(value);
  }
  const abs = Math.abs(exp);
  return `${mantissa}e${exp < 0 ? "-" : "+"}${abs < 10 ? `0${abs}` : abs}`;
}

const NAME_UNSAFE = /[|:,\n]/g;
const TAG_UNSAFE = /[|,\n]/g;

/** Replaces `|`, `:`, `,` and newline in a metric name with `_`. A colon ends the name. */
export function sanitizeName(name: string): string {
  return name.replace(NAME_UNSAFE, "_");
}

/**
 * Replaces `|`, `,` and newline in a tag or set member with `_`. A colon separates key and value,
 * and stays.
 */
export function sanitizeTag(tag: string): string {
  return tag.replace(TAG_UNSAFE, "_");
}

/**
 * The tags appended to every message: the configured ones, then `service:`, `env:` and `version:`
 * where set, in that order (wire-protocol §A). Computed once, at `init()`.
 */
export function globalTags(
  tags: readonly string[],
  service: string | undefined,
  env: string | undefined,
  version: string | undefined,
): string[] {
  const out = tags.map(sanitizeTag);
  if (service) out.push(`service:${sanitizeTag(service)}`);
  if (env) out.push(`env:${sanitizeTag(env)}`);
  if (version) out.push(`version:${sanitizeTag(version)}`);
  return out;
}

/**
 * Assembles one line: `name:value|type`, `|@rate` below 1, `|#tags`, call tags first. `value` is
 * already formatted and `global` already sanitized. The caller has made the sampling decision; the
 * rate is only recorded.
 */
export function formatLine(
  name: string,
  value: string,
  type: MetricType,
  sampleRate: number,
  callTags: readonly string[] | undefined,
  global: readonly string[],
): string {
  let line = `${sanitizeName(name)}:${value}|${type}`;
  if (sampleRate < 1) line += `|@${formatNumber(sampleRate)}`;
  // An untyped caller may pass one bare string.
  const call = typeof callTags === "string" ? [callTags] : Array.isArray(callTags) ? callTags : [];
  const tags = call.length > 0 ? call.map((t) => sanitizeTag(String(t))).concat(global) : global;
  if (tags.length > 0) line += `|#${tags.join(",")}`;
  return line;
}
