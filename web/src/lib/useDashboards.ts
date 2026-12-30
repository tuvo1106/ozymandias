/**
 * TanStack Query hooks for the dashboard pages. A key holds what is being asked, never a resolved
 * timestamp, so that a relative range moves with the clock.
 */
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useMemo } from "react";
import type { Dashboard, StoredDashboard } from "./dashboard";
import {
  mergeWidgetResults,
  pairResults,
  type Answer,
  requestsKey,
  type DashboardRequests,
} from "./dashboardQueries";
import { bindVars, type DashboardViewState } from "./dashboardState";
import {
  fetchBatch,
  fetchDashboard,
  fetchDashboards,
  fetchServiceDashboards,
  fetchServices,
  fetchSketch,
  type BatchResult,
  type DashboardList,
  type ServiceDashboard,
  type ServiceList,
  type SketchResponse,
} from "./dashboardsApi";
import { resolveTimeRange } from "./timeRange";
import { fetchTagValues } from "./metricsApi";
import {
  rangeKey,
  REFRESH_INTERVAL_MS,
  SUGGESTION_LIMIT,
} from "./useMetricsApi";

/** Every stored dashboard, for the picker. */
export function useDashboardList(): UseQueryResult<DashboardList> {
  return useQuery({
    queryKey: ["dashboards", "list"],
    queryFn: ({ signal }) => fetchDashboards(fetch, signal),
  });
}

/** One stored dashboard by id. */
export function useDashboard(
  id: number | undefined,
): UseQueryResult<StoredDashboard> {
  return useQuery({
    queryKey: ["dashboards", "one", id],
    queryFn: ({ signal }) => fetchDashboard(id as number, fetch, signal),
    enabled: id !== undefined,
  });
}

/** The services any template covers. */
export function useServices(): UseQueryResult<ServiceList> {
  return useQuery({
    queryKey: ["dashboards", "services"],
    queryFn: ({ signal }) => fetchServices(fetch, signal),
  });
}

/** Every template instantiated for one service. */
export function useServiceDashboards(
  service: string,
): UseQueryResult<ServiceDashboard[]> {
  return useQuery({
    queryKey: ["dashboards", "service", service],
    queryFn: ({ signal }) => fetchServiceDashboards(service, fetch, signal),
    enabled: service !== "",
  });
}

/** One heatmap's answer: the sketch, or why there isn't one. */
export interface SketchState {
  /** The trimmed query text this answers; see [[Answer]]. */
  asked: string;
  data?: SketchResponse;
  /**
   * The server's own sentence. A string rather than an Error because a widget draws a message and
   * nothing else, and `/api/v1/query/sketch` answers a bad query with a 400 whose body explains it.
   */
  error?: string;
}

/** What a dashboard's widgets need to draw themselves. */
export interface DashboardData {
  /** Results by widget id, then by the query's index within that widget. */
  byWidget: Map<string, Map<number, Answer<BatchResult>>>;
  /** Sketches by widget id; only heatmap widgets have an entry. */
  sketches: Map<string, SketchState>;

  /**
   * True while the answer on screen belongs to a previous window or variable binding. Not set by an
   * auto-refresh.
   */
  isRefreshing: boolean;
  /** Set when a request failed — a widget-level failure is in its result. */
  error: Error | null;
  /** The window the server actually evaluated, for the charts' x-axis. */
  range: { from: number; to: number } | undefined;
}

/**
 * Runs a dashboard's queries and hands each widget its own answers.
 *
 * One `useQuery` for all chunks, not `useQueries`: only there does `keepPreviousData` survive a key
 * change (measured with 5.103.1), and without it every widget blanks when the range changes.
 *
 * A failed chunk does not take the others with it. `error` is set only when all failed; a failed
 * query is in its own widget's result (ADR-0017).
 */
export function useDashboardData(
  requests: DashboardRequests,
  state: DashboardViewState,
  vars: Dashboard["template_vars"],
  id: string,
  now: () => number = Date.now,
): DashboardData {
  const key = requestsKey(requests);
  const bound = bindVars(vars, state);
  const live = state.live && state.range.kind === "relative";
  const chunks = requests.chunks;
  const batch = useQuery({
    // id: results are keyed by widget id, and two dashboards can hold the same queries under other
    // ids.
    queryKey: [
      "dashboards",
      "batch",
      id,
      key,
      rangeKey(state.range),
      JSON.stringify(bound),
    ],
    queryFn: async ({ signal }) => {
      const range = resolveTimeRange(state.range, now());
      const settled = await Promise.allSettled(
        // The slots travel with the answer, which can outlive the definition it was asked for.
        chunks.map(async (chunk) => ({
          slots: chunk,
          answer: await fetchBatch(
            chunk.map((s) => s.q),
            range,
            bound,
            fetch,
            signal,
          ),
        })),
      );
      const ok = settled.flatMap((r) =>
        r.status === "fulfilled" ? [r.value] : [],
      );
      const failed = settled.find((r) => r.status === "rejected");
      if (ok.length === 0 && failed) throw failed.reason;
      return { ok, error: failed ? (failed.reason as Error) : null };
    },
    enabled: chunks.length > 0,
    refetchInterval: live ? REFRESH_INTERVAL_MS : (false as const),
    // Only within one dashboard: the observer outlives a change of dashboard, and two made from one
    // template share widget ids, so one would show the other's numbers.
    placeholderData: (previous, previousQuery) =>
      previousQuery?.queryKey[ID_IN_KEY] === id ? previous : undefined,
  });
  const sketches = useDashboardSketches(
    requests.heatmaps,
    state,
    vars,
    id,
    now,
  );
  // Memoized, or every chart redraws on every render.
  const byWidget = useMemo(
    () =>
      mergeWidgetResults(
        (batch.data?.ok ?? []).map((a) =>
          pairResults(a.slots, a.answer.results),
        ),
      ),
    [batch.data],
  );
  const answered = batch.data?.ok[0]?.answer;
  // A dashboard of only heatmaps has no batch to take the window from.
  const fromSketch = [...sketches.sketches.values()].find((s) => s.data)?.data;
  return {
    byWidget,
    sketches: sketches.sketches,
    isRefreshing:
      (chunks.length > 0 && batch.isPlaceholderData) || sketches.isRefreshing,
    error: (batch.error as Error | undefined) ?? batch.data?.error ?? null,
    range: answered
      ? { from: answered.from, to: answered.to }
      : fromSketch
        ? { from: fromSketch.from, to: fromSketch.to }
        : undefined,
  };
}

/**
 * Runs every heatmap's `dist:` query, one request each, under one `useQuery` for the reason in
 * [[useDashboardData]]. A failure is kept per widget: it must not blank the others.
 */
export function useDashboardSketches(
  heatmaps: DashboardRequests["heatmaps"],
  state: DashboardViewState,
  vars: Dashboard["template_vars"],
  id: string,
  now: () => number = Date.now,
): { sketches: Map<string, SketchState>; isRefreshing: boolean } {
  const bound = bindVars(vars, state);
  const live = state.live && state.range.kind === "relative";
  const key = JSON.stringify(heatmaps.map((h) => h.q));
  const query = useQuery({
    // id: as for the batch.
    queryKey: [
      "dashboards",
      "sketches",
      id,
      key,
      rangeKey(state.range),
      JSON.stringify(bound),
    ],
    queryFn: async ({ signal }) => {
      const range = resolveTimeRange(state.range, now());
      const settled = await Promise.allSettled(
        heatmaps.map((h) => fetchSketch(h.q, range, bound, fetch, signal)),
      );
      const out = new Map<string, SketchState>();
      heatmaps.forEach((h, i) => {
        const r = settled[i];
        if (!r) return;
        out.set(
          h.widgetId,
          r.status === "fulfilled"
            ? { asked: h.q, data: r.value }
            : { asked: h.q, error: (r.reason as Error).message },
        );
      });
      return out;
    },
    enabled: heatmaps.length > 0,
    refetchInterval: live ? REFRESH_INTERVAL_MS : (false as const),
    // Only within one dashboard, as for the batch.
    placeholderData: (previous, previousQuery) =>
      previousQuery?.queryKey[ID_IN_KEY] === id ? previous : undefined,
  });
  return {
    sketches: query.data ?? EMPTY_SKETCHES,
    // A disabled query still computes a placeholder, which would leave the page dimmed for good.
    isRefreshing: heatmaps.length > 0 && query.isPlaceholderData,
  };
}

/** What a dashboard with no heatmaps, or one still waiting, hands the grid. */
const EMPTY_SKETCHES: Map<string, SketchState> = new Map();

/** Where the dashboard id sits in both query keys above. */
const ID_IN_KEY = 2;
/**
 * The values a template variable's tag takes. Falls back to `<metric>.count`, which carries a
 * distribution's tags (wire protocol §D).
 */
export function useVariableValues(metric: string, tag: string): string[] {
  const direct = useQuery({
    queryKey: ["metrics", "tagValues", metric, tag],
    queryFn: ({ signal }) =>
      fetchTagValues(metric, tag, SUGGESTION_LIMIT, fetch, signal),
    enabled: metric !== "" && tag !== "",
  });
  const viaCount = useQuery({
    queryKey: ["metrics", "tagValues", `${metric}.count`, tag],
    queryFn: ({ signal }) =>
      fetchTagValues(`${metric}.count`, tag, SUGGESTION_LIMIT, fetch, signal),
    enabled: metric !== "" && tag !== "" && direct.data?.length === 0,
  });
  return direct.data?.length ? direct.data : (viaCount.data ?? []);
}
