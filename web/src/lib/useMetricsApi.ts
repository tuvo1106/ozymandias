/**
 * TanStack Query hooks over metricsApi.ts. A key holds what is being asked, never a resolved
 * timestamp: a refetch must ask for the window ending now.
 */
import { keepPreviousData, useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { ExplorerState } from "./explorerState";
import { fetchLegacyQuery, fetchQuery, type QueryResult } from "./metricsApi";
import { resolveTimeRange, type TimeRange } from "./timeRange";

/** How often a live view re-queries. */
export const REFRESH_INTERVAL_MS = 10_000;

/** How many suggestions an autocomplete asks the server for. */
export const SUGGESTION_LIMIT = 50;

/** A stable cache-key fragment for a range: the preset name, or both bounds. */
export function rangeKey(range: TimeRange): string {
  return range.kind === "relative" ? range.preset : `${range.from}-${range.to}`;
}

/**
 * Whether a view should poll: only a live, relative range changes over time. An absolute window's
 * answer is fixed (bar late-arriving data), so polling it would only cost requests.
 */
export function shouldAutoRefresh(state: Pick<ExplorerState, "live" | "range">): boolean {
  return state.live && state.range.kind === "relative";
}

/**
 * An answer, with the query text it answers. `keepPreviousData` hands the previous query's answer
 * to a new one while it loads, and `asked` tells the two apart.
 */
export interface ExplorerAnswer {
  asked: string;
  result: QueryResult;
}

/** The cache key of the explorer's answer to `q` over `range`. */
export function explorerKey(q: string, range: TimeRange): readonly unknown[] {
  return ["metrics", "query", q, rangeKey(range)];
}

/** The cache key of the server's translation of an M1 link over `range`. */
export function legacyKey(legacy: string, range: TimeRange): readonly unknown[] {
  return ["metrics", "legacy", legacy, rangeKey(range)];
}

/**
 * The explorer's chart query, idle without one. Refetches while shouldAutoRefresh holds and the tab
 * is visible. Not retried: a 400 will not change, and a 503 is out of time.
 */
export function useExplorerQuery(
  state: ExplorerState,
  now: () => number = Date.now,
): UseQueryResult<ExplorerAnswer> {
  return useQuery({
    queryKey: explorerKey(state.q, state.range),
    queryFn: async ({ signal }) => ({
      asked: state.q,
      result: await fetchQuery(state.q, resolveTimeRange(state.range, now()), fetch, signal),
    }),
    enabled: state.q !== "",
    retry: false,
    refetchInterval: shouldAutoRefresh(state) ? REFRESH_INTERVAL_MS : false,
    placeholderData: keepPreviousData,
  });
}

/**
 * The server's translation of an older link's structured parameters. Neither retried nor refetched:
 * the page replaces them with the answer.
 */
export function useLegacyTranslation(
  state: ExplorerState,
  now: () => number = Date.now,
): UseQueryResult<QueryResult> {
  return useQuery({
    queryKey: legacyKey(state.legacy, state.range),
    queryFn: ({ signal }) => fetchLegacyQuery(state.legacy, resolveTimeRange(state.range, now()), fetch, signal),
    enabled: state.q === "" && state.legacy !== "",
    retry: false,
    staleTime: Infinity,
  });
}
