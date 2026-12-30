/**
 * Client for ozyd's dashboard endpoints and the batch query. Every response is checked. **A failed
 * query is not a failed request**: the batch answers 200 with a status per query (ADR-0017), so
 * `fetchBatch` rejects only when the request failed.
 */
import { ApiError, getJSON, postJSON, putJSON, type Series } from "./metricsApi";
import type { Dashboard, StoredDashboard } from "./dashboard";
import type { ResolvedRange } from "./timeRange";

type FetchLike = typeof fetch;

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function isPoint(v: unknown): v is [number, number | null] {
  return (
    Array.isArray(v) &&
    v.length === 2 &&
    typeof v[0] === "number" &&
    (typeof v[1] === "number" || v[1] === null)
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

/**
 * Checks a definition only as far as the renderer depends on it. The server has validated the rest.
 */
function isDashboardish(v: unknown): v is Dashboard {
  return (
    isRecord(v) &&
    typeof v.title === "string" &&
    Array.isArray(v.widgets) &&
    v.widgets.every(
      (w) =>
        isRecord(w) &&
        typeof w.id === "string" &&
        typeof w.type === "string" &&
        isRecord(w.layout),
    )
  );
}

function isStoredDashboard(v: unknown): v is StoredDashboard {
  return (
    isDashboardish(v) &&
    isRecord(v) &&
    typeof v.id === "number" &&
    typeof v.provisioned === "boolean"
  );
}

/** The dashboard list, with the rows whose definitions could not be read. */
export interface DashboardList {
  dashboards: StoredDashboard[];
  /** Ids of rows the server could not encode; always present, often empty. */
  unreadable: number[];
}

/** Lists every stored dashboard, definitions included. */
export async function fetchDashboards(
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<DashboardList> {
  const body = await getJSON("/api/v1/dashboards", fetchImpl, signal);
  if (
    !isRecord(body) ||
    !Array.isArray(body.dashboards) ||
    !body.dashboards.every(isStoredDashboard)
  ) {
    throw new ApiError("ozyd sent an unexpected /api/v1/dashboards response");
  }
  const unreadable = Array.isArray(body.unreadable)
    ? body.unreadable.filter((x): x is number => typeof x === "number")
    : [];
  return { dashboards: body.dashboards, unreadable };
}

/** Fetches one stored dashboard by id. */
export async function fetchDashboard(
  id: number,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<StoredDashboard> {
  const body = await getJSON(`/api/v1/dashboards/${id}`, fetchImpl, signal);
  if (!isStoredDashboard(body))
    throw new ApiError(
      `ozyd sent an unexpected /api/v1/dashboards/${id} response`,
    );
  return body;
}

/**
 * What a successful save answered with. `unreadable` is a success: the row is written, and calling
 * it a failure would invite a second save.
 */
export type Saved =
  | { kind: "stored"; dashboard: StoredDashboard }
  | { kind: "unreadable" };

/** Creates a dashboard. Rejects with an ApiError when the server refused. */
export async function createDashboard(
  definition: Dashboard,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<Saved> {
  const body = await postJSON("/api/v1/dashboards", definition, fetchImpl, signal);
  return isStoredDashboard(body) ? { kind: "stored", dashboard: body } : { kind: "unreadable" };
}

/** Replaces a stored dashboard's definition. Rejects with an ApiError when refused. */
export async function updateDashboard(
  id: number,
  definition: Dashboard,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<Saved> {
  const body = await putJSON(`/api/v1/dashboards/${id}`, definition, fetchImpl, signal);
  return isStoredDashboard(body) ? { kind: "stored", dashboard: body } : { kind: "unreadable" };
}

/** The services a template dashboard can be instantiated for. */
export interface ServiceList {
  services: string[];
  /** True when the server stopped before covering everything. */
  truncated: boolean;
}

/** Lists the services any template dashboard covers. */
export async function fetchServices(
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<ServiceList> {
  const body = await getJSON("/api/v1/dashboards/services", fetchImpl, signal);
  if (
    !isRecord(body) ||
    !Array.isArray(body.services) ||
    !body.services.every((s) => typeof s === "string")
  ) {
    throw new ApiError(
      "ozyd sent an unexpected /api/v1/dashboards/services response",
    );
  }
  return {
    services: body.services as string[],
    truncated: body.truncated === true,
  };
}

/** One template instantiated for one service. */
export interface ServiceDashboard {
  template_id: number;
  template_uid?: string;
  service: string;
  dashboard: Dashboard;
}

/** Every template instantiated for one service. A list, because a deployment can have several. */
export async function fetchServiceDashboards(
  service: string,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<ServiceDashboard[]> {
  const body = await getJSON(
    `/api/v1/dashboards/service/${encodeURIComponent(service)}`,
    fetchImpl,
    signal,
  );
  if (!isRecord(body) || !Array.isArray(body.dashboards)) {
    throw new ApiError(
      "ozyd sent an unexpected /api/v1/dashboards/service response",
    );
  }
  const out: ServiceDashboard[] = [];
  for (const entry of body.dashboards) {
    if (
      !isRecord(entry) ||
      typeof entry.template_id !== "number" ||
      !isDashboardish(entry.dashboard)
    ) {
      throw new ApiError(
        "ozyd sent an unexpected /api/v1/dashboards/service response",
      );
    }
    out.push({
      template_id: entry.template_id,
      template_uid:
        typeof entry.template_uid === "string" ? entry.template_uid : undefined,
      service,
      dashboard: entry.dashboard,
    });
  }
  return out;
}

/** One query's answer inside a batch: ok with series, or its own failure. */
export interface BatchResult {
  index: number;
  status: "ok" | "error";
  query: string;
  /** Bucket width this result was evaluated on; 0 on a failure. */
  interval: number;
  series: Series[];
  warnings: string[];
  /** Present only on a failure: the status the same query would have had alone. */
  code?: number;
  error?: string;
}

/** The body of a successful `/api/v1/query/batch`. */
export interface BatchResponse {
  from: number;
  to: number;
  results: BatchResult[];
}

function isBatchResult(v: unknown): v is BatchResult {
  return (
    isRecord(v) &&
    typeof v.index === "number" &&
    (v.status === "ok" || v.status === "error") &&
    typeof v.query === "string" &&
    typeof v.interval === "number" &&
    Array.isArray(v.series) &&
    v.series.every(isSeries) &&
    Array.isArray(v.warnings)
  );
}

/** How many queries one batch may carry, as the server's limit says. */
export const MAX_QUERIES_PER_BATCH = 50;

/**
 * Runs a batch of queries over one window. `vars` binds each variable to `key:value` tags, none
 * meaning every value.
 */
export async function fetchBatch(
  queries: readonly string[],
  range: ResolvedRange,
  vars: Record<string, string[]>,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<BatchResponse> {
  const body = {
    queries: queries.map((q) => ({ q })),
    from: range.from,
    to: range.to,
    vars,
  };
  const parsed = await postJSON("/api/v1/query/batch", body, fetchImpl, signal);
  if (
    !isRecord(parsed) ||
    typeof parsed.from !== "number" ||
    typeof parsed.to !== "number" ||
    !Array.isArray(parsed.results) ||
    !parsed.results.every(isBatchResult)
  ) {
    throw new ApiError("ozyd sent an unexpected /api/v1/query/batch response");
  }
  return { from: parsed.from, to: parsed.to, results: parsed.results };
}

/**
 * One bin of a sketch: how many observations fell in `(lower, upper]`. A tuple, because an answer
 * can hold 200000.
 */
export type SketchBin = [lower: number, upper: number, count: number];

/**
 * A bound past what a float64 can say arrives as null and is read as NaN: the bin then declines to
 * be plotted, and [[unboundedCount]] says so. ±Inf would drag the axis with it.
 */
function binBound(v: unknown): number {
  return typeof v === "number" ? v : NaN;
}

/** One time bucket's distribution. */
export interface SketchBucket {
  /** Bucket start, unix **milliseconds** — unlike the window, which is seconds. */
  t: number;
  /**
   * The ratio between this bucket's bin bounds: the relative accuracy of the sketches that merged
   * into it is α = (γ-1)/(γ+1). Per bucket, not per response — two buckets need not agree (api.md).
   */
  gamma: number;
  /** Exact, not estimated. Null where the server could not encode the number. */
  count: number | null;
  sum: number | null;
  min: number | null;
  max: number | null;
  /** Value order, negatives first; zero is its own bin `[0, 0, n]`. */
  bins: SketchBin[];
}

/** One group's distribution over time. */
export interface SketchSeries {
  metric: string;
  tags: Record<string, string>;
  scope: string;
  /** Only the buckets something landed in: an absent bucket is a gap. */
  buckets: SketchBucket[];
}

/** The body of a successful `/api/v1/query/sketch`. */
export interface SketchResponse {
  from: number;
  to: number;
  /** Bucket width in seconds, which is how wide one column of a heatmap is. */
  interval: number;
  /** Total bins across every series, so a caller can see the limit coming. */
  bins: number;
  series: SketchSeries[];
  warnings: string[];
}

function isSketchBin(v: unknown): v is [unknown, unknown, number] {
  return (
    Array.isArray(v) &&
    v.length === 3 &&
    typeof v[2] === "number" &&
    v.every((x) => typeof x === "number" || x === null)
  );
}

/**
 * Null for a value that is not finite: an empty sketch's min is +Inf. Read as a number it would
 * become zero.
 */
function nullableNumber(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}

function isSketchBucket(v: unknown): v is SketchBucket {
  return (
    isRecord(v) &&
    typeof v.t === "number" &&
    typeof v.gamma === "number" &&
    Array.isArray(v.bins) &&
    v.bins.every(isSketchBin)
  );
}

function isSketchSeries(v: unknown): v is SketchSeries {
  return (
    isRecord(v) &&
    typeof v.metric === "string" &&
    isRecord(v.tags) &&
    Array.isArray(v.buckets) &&
    v.buckets.every(isSketchBucket)
  );
}

/**
 * Runs one `dist:` query and returns the sketch behind it. **A refused query here is a refused
 * request**, as the endpoint answers only one.
 */
export async function fetchSketch(
  q: string,
  range: ResolvedRange,
  vars: Record<string, string[]>,
  fetchImpl: FetchLike = fetch,
  signal?: AbortSignal,
): Promise<SketchResponse> {
  const parsed = await postJSON(
    "/api/v1/query/sketch",
    { q, from: range.from, to: range.to, vars },
    fetchImpl,
    signal,
  );
  if (
    !isRecord(parsed) ||
    typeof parsed.from !== "number" ||
    typeof parsed.to !== "number" ||
    typeof parsed.interval !== "number" ||
    !Array.isArray(parsed.series) ||
    !parsed.series.every(isSketchSeries)
  ) {
    throw new ApiError("ozyd sent an unexpected /api/v1/query/sketch response");
  }
  return {
    from: parsed.from,
    to: parsed.to,
    interval: parsed.interval,
    bins: typeof parsed.bins === "number" ? parsed.bins : 0,
    series: (parsed.series as SketchSeries[]).map((s) => ({
      metric: s.metric,
      tags: s.tags,
      scope: typeof s.scope === "string" ? s.scope : "",
      buckets: s.buckets.map((b) => ({
        t: b.t,
        gamma: b.gamma,
        count: nullableNumber(b.count),
        sum: nullableNumber(b.sum),
        min: nullableNumber(b.min),
        max: nullableNumber(b.max),
        bins: b.bins.map(
          ([lower, upper, count]) =>
            [binBound(lower), binBound(upper), count] as SketchBin,
        ),
      })),
    })),
    warnings: Array.isArray(parsed.warnings)
      ? parsed.warnings.filter((w): w is string => typeof w === "string")
      : [],
  };
}
