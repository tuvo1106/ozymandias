/**
 * Next.js App Router integration, by explicit wrapping: Next bundles server code, so a `require`
 * hook would miss most modules.
 *
 * @module
 */
import { NOOP_SPAN, type Span, type SpanContext, tracer } from "../trace/tracer.js";
import { integrationOff, setIntegrationOn } from "../state.js";
import { normalizePath } from "../trace/wire.js";
import type { Integration } from "./types.js";

/** The slice of `Request` this integration reads. */
export interface RequestLike {
  url: string;
  method?: string;
  headers: { get(name: string): string | null | undefined };
}

/** The `next` integration: wrapping is explicit, so patch/unpatch just switch tracing on and off. */
export const nextIntegration: Integration = {
  name: "next",
  isAvailable: () => true,
  patch() {
    setIntegrationOn("next", true);
  },
  unpatch() {
    setIntegrationOn("next", false);
  },
};

function pathOf(url: string): { path: string; clean: string } {
  try {
    const u = new URL(url, "http://localhost");
    const absolute = /^[a-z][a-z0-9+.-]*:/i.test(url);
    return { path: u.pathname, clean: absolute ? `${u.origin}${u.pathname}` : u.pathname };
  } catch {
    return { path: "/", clean: "/" };
  }
}

/**
 * Runs `fn` inside an `http.request` span, continuing the caller's trace if there is one.
 *
 * The resource is `<METHOD> <route>`: `routeHint` if given, else the normalized path, never the
 * query string. A status of 500 or more, or a thrown error, marks the span failed; the error is
 * rethrown. If span setup fails, `fn` still runs.
 */
export function traceRoute<T>(req: RequestLike, routeHint: string | undefined, fn: (span: Span) => T): T {
  let method = "GET";
  let resource = "";
  let route = "";
  let url = "";
  let parent: SpanContext | null = null;
  let ok = false;
  try {
    if (!integrationOff("next")) {
      method = String(req.method ?? "GET").toUpperCase();
      const p = pathOf(req.url);
      route = routeHint || normalizePath(p.path);
      url = p.clean;
      resource = `${method} ${route}`;
      parent = tracer.extract(req.headers ? { get: (n: string) => req.headers.get(n) } : null);
      ok = true;
    }
  } catch {
    ok = false;
  }
  // Outside the try, or a handler's error would run it twice.
  if (!ok) return fn(NOOP_SPAN);
  const out = tracer.trace(
    "http.request",
    {
      resource,
      type: "web",
      childOf: parent,
      tags: { "http.method": method, "http.route": route, "http.url": url, "span.kind": "server" },
    },
    (span) => {
      // redirect() and notFound() are answers, and tracer.trace marks anything thrown through it as
      // an error.
      const settle = (err: unknown): unknown => {
        const status = controlFlowStatus(err);
        span.setTag("http.status_code", status ?? 500);
        if (status !== undefined) return new ControlFlow(err);
        throw err;
      };
      let result: T;
      try {
        result = fn(span);
      } catch (err) {
        return settle(err) as T;
      }
      if (result && typeof (result as { then?: unknown }).then === "function") {
        return (result as unknown as Promise<unknown>).then((res) => {
          recordStatus(span, res);
          return res;
        }, settle) as T;
      }
      recordStatus(span, result);
      return result;
    },
  );
  if (out instanceof ControlFlow) throw out.error;
  if (out && typeof (out as { then?: unknown }).then === "function") {
    return (out as unknown as Promise<unknown>).then((v) => {
      if (v instanceof ControlFlow) throw v.error;
      return v;
    }) as T;
  }
  return out;
}

/** What traceRoute passes out of the span for a thrown redirect or not-found. */
class ControlFlow {
  constructor(readonly error: unknown) {}
}

/**
 * The status of a Next.js control-flow error, or undefined for a real one. redirect() and
 * notFound() throw, and `digest` names them: `NEXT_REDIRECT;replace;/to;307;`, `NEXT_NOT_FOUND`,
 * `NEXT_HTTP_ERROR_FALLBACK;404`.
 */
export function controlFlowStatus(err: unknown): number | undefined {
  const digest = (err as { digest?: unknown } | null)?.digest;
  if (typeof digest !== "string") return undefined;
  if (digest.startsWith("NEXT_REDIRECT")) {
    const code = Number(digest.split(";")[3]);
    return Number.isInteger(code) && code >= 300 && code < 400 ? code : 307;
  }
  if (digest === "NEXT_NOT_FOUND") return 404;
  if (digest.startsWith("NEXT_HTTP_ERROR_FALLBACK;")) {
    const code = Number(digest.split(";")[1]);
    return Number.isInteger(code) && code >= 100 && code < 600 ? code : undefined;
  }
  return undefined;
}

function recordStatus(span: Span, res: unknown): void {
  try {
    const status = (res as { status?: unknown } | null)?.status;
    if (typeof status !== "number") return;
    span.setTag("http.status_code", status);
    if (status >= 500) span.setError(new Error(`HTTP ${status}`));
  } catch {
    // Status capture is best-effort.
  }
}

/** Options for {@link withTelemetry}. */
export interface WithTelemetryOptions {
  /** The route pattern, for example `/api/comics/[id]`. Default: the normalized path. */
  route?: string;
}

/** Wraps a route handler with {@link traceRoute}. Its arguments and result pass through. */
export function withTelemetry<A extends [RequestLike, ...unknown[]], R>(
  handler: (...args: A) => R,
  opts: WithTelemetryOptions = {},
): (...args: A) => R {
  return (...args: A): R => traceRoute(args[0], opts.route, () => handler(...args));
}
