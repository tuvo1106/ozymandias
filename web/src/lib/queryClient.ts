import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query";
import { UNAUTHORIZED_EVENT } from "./authApi";
import { ApiError } from "./metricsApi";

/** Whether to retry a failed request: never a 4xx, whose answer will not change; else twice. */
export function shouldRetry(failureCount: number, error: unknown): boolean {
  if (error instanceof ApiError && error.status !== undefined && error.status >= 400 && error.status < 500) {
    return false;
  }
  return failureCount < 2;
}

function onUnauthorized(error: unknown): void {
  if (error instanceof ApiError && error.status === 401) window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
}

/**
 * Creates the QueryClient, which owns all server state. No refetch on window focus, as live views
 * already poll.
 */
export function createQueryClient(): QueryClient {
  return new QueryClient({
    // A 401 means the session is gone: the login gate asks again.
    queryCache: new QueryCache({ onError: onUnauthorized }),
    // Without this, a save after the session ended has no way back in.
    mutationCache: new MutationCache({ onError: onUnauthorized }),
    defaultOptions: {
      queries: { retry: shouldRetry, refetchOnWindowFocus: false, staleTime: 5_000 },
    },
  });
}
