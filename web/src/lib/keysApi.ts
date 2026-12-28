/**
 * API keys and what each one sent (docs/api.md, "Auth and keys").
 *
 * Two sources: `/api/v1/keys` says what the keys are and where they stand against their limits
 * now, and ozyd's own `ozy.intake.key.*` metrics, tagged `key_id`, say what they sent over a
 * window. The metrics know a key only by id; the name is joined here.
 */
import { ApiError, getJSON, type Series } from "./metricsApi";

type FetchLike = typeof fetch;

/** Per-key ceilings; in `effective_limits`, 0 is unlimited. */
export interface KeyLimits {
  requests_per_sec: number;
  bytes_per_sec: number;
  spans_per_sec: number;
  log_bytes_per_day: number;
  max_series_per_metric: number;
  max_active_series: number;
}

/** One key. The secret is never listed. */
export interface ApiKey {
  id: number;
  name: string;
  created_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
  /** Absent once revoked. */
  effective_limits?: KeyLimits;
  /** Null where the key has no such limit: then nothing is counted. */
  position?: { log_bytes_today: number | null; active_series: number | null };
}

function isKey(v: unknown): v is ApiKey {
  if (typeof v !== "object" || v === null) return false;
  const k = v as Record<string, unknown>;
  return typeof k.id === "number" && typeof k.name === "string" && typeof k.created_at === "string";
}

/** Every key, oldest first, revoked ones included. */
export async function fetchKeys(fetchImpl: FetchLike = fetch, signal?: AbortSignal): Promise<ApiKey[]> {
  const body = (await getJSON("/api/v1/keys", fetchImpl, signal)) as { keys?: unknown } | null;
  if (!Array.isArray(body?.keys) || !body.keys.every(isKey)) throw new ApiError("Unexpected response from /api/v1/keys");
  return body.keys;
}

/** One column of the usage table, and one choice of chart. */
export interface UsageMetric {
  id: "requests" | "bytes" | "spans" | "log_bytes" | "refused" | "invalid";
  label: string;
  unit?: string;
}

/** What is counted per key, in column order. */
export const USAGE_METRICS: readonly UsageMetric[] = [
  { id: "requests", label: "Requests" },
  { id: "bytes", label: "Data", unit: "bytes" },
  { id: "spans", label: "Spans" },
  { id: "log_bytes", label: "Log data", unit: "bytes" },
  { id: "refused", label: "Refused" },
  { id: "invalid", label: "Invalid" },
];

/** The query behind a column. */
export function usageQuery(id: UsageMetric["id"]): string {
  return `sum:ozy.intake.key.${id}{*} by {key_id}.as_count()`;
}

/** Each key's total over the window, by id. A key with no points is absent, which is not 0. */
export function totals(series: readonly Series[]): Map<number, number> {
  const out = new Map<number, number>();
  for (const s of series) {
    const values = s.points.map((p) => p[1]).filter((v): v is number => v !== null);
    const id = Number(s.tags.key_id);
    if (values.length > 0 && Number.isInteger(id)) out.set(id, values.reduce((a, b) => a + b, 0));
  }
  return out;
}

/** The chart's name for a key: its own, with the id where two share it or it has gone. */
export function keyNames(keys: readonly ApiKey[]): (id: string) => string {
  const byId = new Map(keys.map((k) => [String(k.id), k]));
  return (id) => {
    const k = byId.get(id);
    if (!k) return `key ${id}`;
    return keys.some((o) => o.id !== k.id && o.name === k.name) ? `${k.name} (${id})` : k.name;
  };
}
