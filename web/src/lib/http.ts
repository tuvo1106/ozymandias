/**
 * How the UI talks to ozyd: JSON in and out, and every failure an [[ApiError]].
 */
import { isRecord } from "./json";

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

/** The error for an answer of the wrong shape, from a server that has drifted from the UI. */
export function unexpected(endpoint: string): ApiError {
  return new ApiError(`ozyd sent an unexpected ${endpoint} response`);
}

/** The fetch implementation, which every client takes as an argument for tests. */
export type FetchLike = typeof fetch;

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
