/**
 * Client for ozyd's metrics query API. Every function checks the response's shape, so a drifted
 * server is a readable error and not a crash inside the chart. The fetch implementation is an
 * argument, for tests.
 */
import type { ResolvedRange } from "./timeRange";

/**
 * An error the UI can show as it is. `status` is undefined when the server could not be reached.
 */
export class ApiError extends Error {
  readonly status: number | undefined;

  /** Creates an error carrying the HTTP status, if there was one. */
  constructor(message: string, status?: number, options?: ErrorOptions) {
    super(message, options);
    this.name = "ApiError";
    this.status = status;
  }
}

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

type FetchLike = typeof fetch;

/**
 * Issues a request and turns every failure into an ApiError: the server's own `{"error": …}` text
 * if it sent one. Aborts pass through, for TanStack Query to recognize.
 */
async function requestJSON(url: string, init: RequestInit, fetchImpl: FetchLike): Promise<unknown> {
  let res: Response;
  try {
    res = await fetchImpl(url, init);
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") throw err;
    throw new ApiError(`ozyd is unreachable: ${err instanceof Error ? err.message : String(err)}`, undefined, {
      cause: err,
    });
  }
  const body: unknown = await res.json().catch(() => undefined);
  if (!res.ok) {
    const msg = isRecord(body) && typeof body.error === "string" && body.error ? body.error : undefined;
    throw new ApiError(msg ?? `ozyd answered ${res.status} ${res.statusText}`.trim(), res.status);
  }
  return body;
}

/** GETs a JSON document. See [[requestJSON]] for how failures are reported. */
export async function getJSON(url: string, fetchImpl: FetchLike = fetch, signal?: AbortSignal): Promise<unknown> {
  return requestJSON(url, { signal, headers: { Accept: "application/json" } }, fetchImpl);
}

/**
 * POSTs a JSON document and reads the answer. Queries go this way because a long filter in a GET
 * can hit a proxy's URL limit.
 */
export async function postJSON(url: string, body: unknown, fetchImpl: FetchLike = fetch, signal?: AbortSignal): Promise<unknown> {
  return requestJSON(
    url,
    { method: "POST", signal, headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify(body) },
    fetchImpl,
  );
}

/**
 * PUTs a JSON document and reads the JSON answer. Same failure reporting as
 * [[postJSON]]: the server's own sentence when it sent one.
 */
export async function putJSON(url: string, body: unknown, fetchImpl: FetchLike = fetch, signal?: AbortSignal): Promise<unknown> {
  return requestJSON(
    url,
    { method: "PUT", signal, headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify(body) },
    fetchImpl,
  );
}

/**
 * DELETEs a resource. The answer is usually empty (204), so this resolves to
 * undefined then; failures are reported as for [[getJSON]].
 */
export async function deleteJSON(url: string, fetchImpl: FetchLike = fetch, signal?: AbortSignal): Promise<unknown> {
  return requestJSON(url, { method: "DELETE", signal, headers: { Accept: "application/json" } }, fetchImpl);
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function isStringArray(v: unknown): v is string[] {
  return Array.isArray(v) && v.every((x) => typeof x === "string");
}

function stringList(body: unknown, field: string, endpoint: string): string[] {
  const v = isRecord(body) ? body[field] : undefined;
  if (!isStringArray(v)) throw new ApiError(`ozyd sent an unexpected ${endpoint} response`);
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

function isSeries(v: unknown): v is Series {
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
  if (!isQueryResult(body)) throw new ApiError("ozyd sent an unexpected /api/v1/query response");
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
  if (!isQueryResult(body)) throw new ApiError("ozyd sent an unexpected /api/v1/query response");
  return body;
}
