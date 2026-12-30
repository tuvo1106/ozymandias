/**
 * Client for ozyd's metrics query API. Every function checks the response's shape, so a drifted
 * server is a readable error and not a crash inside the chart. The fetch implementation is an
 * argument, for tests.
 */
import { type FetchLike, getJSON, postJSON, unexpected } from "./http";
import { isRecord } from "./json";
import type { ResolvedRange } from "./timeRange";

/** One series of a query result. */
export interface Series {
  metric: string;
  /** The group-by tag values identifying this series; empty without `by`. */
  tags: Record<string, string>;
  /** `[unix ms, value]`, ascending; a null value is an empty bucket. */
  points: [number, number | null][];
}

/** The body of a successful `/api/v1/query`. */
export interface QueryResult {
  status: "ok";
  /** The canonical spelling of what was evaluated (api.md). */
  query: string;
  /** Window actually evaluated, unix seconds. */
  from: number;
  to: number;
  /** Bucket width the server chose (or was given), seconds. */
  interval: number;
  series: Series[];
  /** Sentences for a human about the answer; always present, often empty. */
  warnings: string[];
}

function isStringArray(v: unknown): v is string[] {
  return Array.isArray(v) && v.every((x) => typeof x === "string");
}

function stringList(body: unknown, field: string, endpoint: string): string[] {
  const v = isRecord(body) ? body[field] : undefined;
  if (!isStringArray(v)) throw unexpected(endpoint);
  return v;
}

/** Lists metric names starting with `prefix` (all names when empty). */
export async function fetchMetricNames(
  prefix: string,
  limit: number,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<string[]> {
  const q = new URLSearchParams({ prefix, limit: String(limit) });
  return stringList(await getJSON(`/api/v1/metrics?${q}`, fetchImpl, signal), "metrics", "/api/v1/metrics");
}

/** Lists the tag keys seen on a metric. */
export async function fetchTagKeys(metric: string, fetchImpl: FetchLike = fetch, signal?: AbortSignal): Promise<string[]> {
  const q = new URLSearchParams({ metric });
  return stringList(await getJSON(`/api/v1/tags?${q}`, fetchImpl, signal), "keys", "/api/v1/tags");
}

/** Lists values seen for one tag key on a metric. */
export async function fetchTagValues(
  metric: string,
  key: string,
  limit: number,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<string[]> {
  const q = new URLSearchParams({ metric, key, limit: String(limit) });
  return stringList(await getJSON(`/api/v1/tags/values?${q}`, fetchImpl, signal), "values", "/api/v1/tags/values");
}

/** The `POST /api/v1/query` body the Explorer sends. */
export interface QueryBody {
  q: string;
  from: number;
  to: number;
}

/** The body for a query and a resolved window. The server chooses the interval. */
export function queryBody(q: string, range: ResolvedRange): QueryBody {
  return { q, from: range.from, to: range.to };
}

function isPoint(v: unknown): v is [number, number | null] {
  return (
    Array.isArray(v) && v.length === 2 && typeof v[0] === "number" && (typeof v[1] === "number" || v[1] === null)
  );
}

/** Whether a value is a well-formed Series. */
export function isSeries(v: unknown): v is Series {
  return (
    isRecord(v) &&
    typeof v.metric === "string" &&
    isRecord(v.tags) &&
    Object.values(v.tags).every((t) => typeof t === "string") &&
    Array.isArray(v.points) &&
    v.points.every(isPoint)
  );
}

/** Reports whether a value is a well-formed QueryResult. */
export function isQueryResult(v: unknown): v is QueryResult {
  return (
    isRecord(v) &&
    v.status === "ok" &&
    typeof v.query === "string" &&
    typeof v.from === "number" &&
    typeof v.to === "number" &&
    typeof v.interval === "number" &&
    Array.isArray(v.series) &&
    v.series.every(isSeries) &&
    isStringArray(v.warnings)
  );
}

/**
 * Runs an older link's structured parameters. The result's `query` is the server's translation.
 * GET, the only verb that takes them.
 */
export async function fetchLegacyQuery(
  legacy: string,
  range: ResolvedRange,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<QueryResult> {
  const p = new URLSearchParams(legacy);
  p.set("from", String(range.from));
  p.set("to", String(range.to));
  const body = await getJSON(`/api/v1/query?${p}`, fetchImpl, signal);
  if (!isQueryResult(body)) throw unexpected("/api/v1/query");
  return body;
}

/** Runs a query and validates the result. */
export async function fetchQuery(
  q: string,
  range: ResolvedRange,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<QueryResult> {
  const body = await postJSON("/api/v1/query", queryBody(q, range), fetchImpl, signal);
  if (!isQueryResult(body)) throw unexpected("/api/v1/query");
  return body;
}
