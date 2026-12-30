/**
 * Node HTTP server integration: one `http.request` span and the request metrics per request, as
 * Connect-style middleware (Express, Connect or plain `node:http`).
 *
 * - The span is active for everything `next()` runs, and ends on the response's `finish` or
 *   `close`. A connection closed before any header is a `499`, and not an error.
 * - The route is read at the end: Express's matched pattern, or `unmatched`, so a scanner is one
 *   series. Other frameworks pass `route: (req) => pattern`.
 * - Express keeps a mount's matched text, not its pattern, so values can survive in `route`. Past
 *   `maxRoutes` (200) a new one is reported as `other`: a tag is a series.
 * - Express hides a handler's error from the middleware; {@link traceErrors} records it.
 *
 * The metrics match the Python middlewares', so one dashboard reads both.
 *
 * @module
 */
import type { IncomingMessage, ServerResponse } from "node:http";
import { globalState, integrationOff, setIntegrationOn } from "../state.js";
import { NOOP_SPAN, type Span, tracer } from "../trace/tracer.js";
import { normalizePath } from "../trace/wire.js";
import type { Integration } from "./types.js";

/** The route tag of a request no route matched. */
export const UNMATCHED = "unmatched";
/** The route tag past the `maxRoutes` cap. */
export const OVERFLOW = "other";
const CLIENT_CLOSED = 499;
const SERVER_ERROR = 500;
const METHODS: ReadonlySet<string> = new Set([
  "GET",
  "POST",
  "PUT",
  "PATCH",
  "DELETE",
  "HEAD",
  "OPTIONS",
]);
/** Marks a request the outermost middleware has claimed, so a second one passes it through. */
const CLAIMED = Symbol.for("ozy.http.claimed");
/** Where {@link traceErrors} leaves the error for the span. */
const ERROR = Symbol.for("ozy.http.error");

/** `next` as Connect and Express call it. */
export type Next = (err?: unknown) => void;

/** Options for {@link traceRequests}. */
export interface TraceRequestsOptions {
  /** Exact paths (no query string) to leave untraced and uncounted: health checks. */
  excludePaths?: string | Iterable<string>;
  /**
   * The route pattern of a finished request, for frameworks that are not
   * Express. Return undefined for "no match". Default: Express's.
   */
  route?: (req: IncomingMessage) => string | undefined;
  /** Distinct routes reported before new ones become `other`. Default 200. */
  maxRoutes?: number;
  /** Metric name for the counter. Default `http.request.count`. */
  countName?: string;
  /** Metric name for the duration. Default `http.request.duration`. */
  durationName?: string;
}

/** The `http` integration: the middleware is explicit, so patch/unpatch switch it on and off. */
export const httpIntegration: Integration = {
  name: "http",
  isAvailable: () => true,
  patch() {
    setIntegrationOn("http", true);
  },
  unpatch() {
    setIntegrationOn("http", false);
  },
};

/** The slice of an Express request this module reads. */
interface ExpressFields {
  originalUrl?: unknown;
  baseUrl?: unknown;
  route?: { path?: unknown };
  params?: unknown;
  [CLAIMED]?: boolean;
  [ERROR]?: unknown;
}

function excludeKey(path: string): string {
  const lower = path.toLowerCase();
  return lower.length > 1 && lower.endsWith("/") ? lower.slice(0, -1) : lower;
}

function pathOnly(url: unknown): string {
  if (typeof url !== "string" || url === "") return "/";
  const cut = url.search(/[?#]/);
  return cut >= 0 ? url.slice(0, cut) || "/" : url;
}

/**
 * Express's route for a finished request, with parameter values put back as `:name`, or undefined
 * if nothing matched.
 *
 * They are put back by value, so under `/users/:user` the request `/users/users/42` names the first
 * segment `:user` too.
 */
export function expressRoute(req: IncomingMessage): string | undefined {
  const r = req as IncomingMessage & ExpressFields;
  const pattern = r.route?.path;
  if (typeof pattern !== "string") return undefined;
  const base = typeof r.baseUrl === "string" ? r.baseUrl : "";
  if (base === "") return pattern;
  const params =
    r.params && typeof r.params === "object"
      ? (r.params as Record<string, unknown>)
      : {};
  const byValue = new Map<string, string>();
  for (const [name, value] of Object.entries(params)) {
    if (typeof value === "string" && value !== "" && !byValue.has(value))
      byValue.set(value, name);
  }
  const segs = base.split("/").map((seg) => {
    const name = byValue.get(seg);
    return name === undefined ? seg : `:${name}`;
  });
  const prefix = normalizePath(segs.join("/"));
  return pattern === "/" ? prefix : prefix + pattern;
}

function statusOf(res: ServerResponse): number {
  const code = res.statusCode;
  return Number.isInteger(code) && code >= 100 && code <= 599
    ? code
    : SERVER_ERROR;
}

/**
 * Middleware that traces and counts every request it sees. Add it first, so that it times
 * everything after it:
 *
 * ```ts
 * app.use(traceRequests({ excludePaths: ["/healthz"] }));
 * // ...routes...
 * app.use(traceErrors());
 * ```
 *
 * For plain `node:http`: `(req, res) => mw(req, res, () => handler(req, res))`.
 */
export function traceRequests(
  opts: TraceRequestsOptions = {},
): (req: IncomingMessage, res: ServerResponse, next: Next) => void {
  const excluded = opts.excludePaths ?? [];
  // As Express routes: ignoring case and a trailing slash.
  const exclude = new Set(
    [...(typeof excluded === "string" ? [excluded] : excluded)].map(excludeKey),
  );
  const routeOf = opts.route ?? expressRoute;
  const maxRoutes = opts.maxRoutes ?? 200;
  const countName = opts.countName ?? "http.request.count";
  const durationName = opts.durationName ?? "http.request.duration";
  const seen = new Set<string>();

  const bounded = (route: string | undefined): string => {
    if (typeof route !== "string" || route === "") return UNMATCHED;
    if (seen.has(route)) return route;
    if (seen.size >= maxRoutes) return OVERFLOW;
    seen.add(route);
    return route;
  };

  return function ozyTraceRequests(
    req: IncomingMessage,
    res: ServerResponse,
    next: Next,
  ): void {
    let span: Span = NOOP_SPAN;
    let path = "/";
    let method = "OTHER";
    let started = 0;
    // Never inside the try: a handler that throws would run twice.
    let passThrough = false;
    try {
      const r = req as IncomingMessage & ExpressFields;
      const statsd = globalState().statsd;
      path = pathOnly(
        typeof r.originalUrl === "string" ? r.originalUrl : req.url,
      );
      if (integrationOff("http") || r[CLAIMED]) {
        passThrough = true;
      } else if (exclude.has(excludeKey(path))) {
        r[CLAIMED] = true; // excluded here is excluded for any middleware further in
        passThrough = true;
      } else {
        span = tracer.startSpan("http.request", {
          type: "web",
          childOf: tracer.extract(req.headers as Record<string, unknown>),
          tags: { "span.kind": "server" },
        });
        if (span === NOOP_SPAN && !statsd) passThrough = true;
      }
      if (!passThrough) {
        r[CLAIMED] = true;
        method =
          typeof req.method === "string" && METHODS.has(req.method)
            ? req.method
            : "OTHER";
        started = performance.now();
        let done = false;
        const finish = (): void => {
          if (done) return;
          done = true;
          try {
            end(r, res, span, path, method, performance.now() - started);
          } catch {
            // Recording is best-effort.
          }
        };
        res.once("finish", finish);
        res.once("close", finish);
      }
    } catch {
      passThrough = true;
    }
    if (passThrough || span === NOOP_SPAN) {
      next();
      return;
    }
    try {
      tracer.scope().activate(span, () => next());
    } catch (err) {
      // Express catches its handlers' errors; a plain handler's goes on unchanged.
      (req as IncomingMessage & ExpressFields)[ERROR] = err;
      throw err;
    }
  };

  function end(
    r: IncomingMessage & ExpressFields,
    res: ServerResponse,
    span: Span,
    path: string,
    method: string,
    elapsedMs: number,
  ): void {
    // No headers went out: the client left.
    const status =
      !res.writableFinished && !res.headersSent ? CLIENT_CLOSED : statusOf(res);
    let route: string;
    try {
      route = bounded(routeOf(r));
    } catch {
      route = UNMATCHED;
    }
    if (span !== NOOP_SPAN) {
      try {
        const known = route !== UNMATCHED && route !== OVERFLOW;
        span.setResource(`${method} ${known ? route : normalizePath(path)}`);
        span.setTag("http.method", method);
        span.setTag("http.url", path);
        if (known) span.setTag("http.route", route);
        span.setTag("http.status_code", status);
        const swallowed = r[ERROR];
        if (status >= SERVER_ERROR) {
          span.setError(
            swallowed instanceof Error
              ? swallowed
              : new Error(`HTTP ${status}`),
          );
        }
      } catch {
        // Tagging is best-effort; the span is still finished below.
      }
      span.finish();
    }
    const statsd = globalState().statsd;
    if (!statsd) return;
    try {
      const tags = [
        `route:${route}`,
        `method:${method}`,
        `status:${status}`,
        `status_class:${Math.floor(status / 100)}xx`,
      ];
      statsd.metric("c", countName, 1, { tags });
      statsd.metric("d", durationName, elapsedMs, { tags });
    } catch (err) {
      statsd.recordError(err);
    }
  }
}

/**
 * An Express error handler that records the error on the request's span and passes it on. Add it
 * after the routes, before your own error handlers. Express recognizes it by its four parameters.
 */
export function traceErrors(): (
  err: unknown,
  req: IncomingMessage,
  res: ServerResponse,
  next: Next,
) => void {
  return function ozyTraceErrors(
    err: unknown,
    req: IncomingMessage,
    _res: ServerResponse,
    next: Next,
  ): void {
    try {
      (req as IncomingMessage & ExpressFields)[ERROR] = err;
    } catch {
      // A frozen request is not our problem to fix.
    }
    next(err);
  };
}
