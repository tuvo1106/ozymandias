/**
 * winston log correlation: stamps the active span's `trace_id` and `span_id` on every entry. A
 * format is only an object with `transform`, so winston is not a dependency.
 *
 * @module
 */
import { tracer } from "../trace/tracer.js";

/** An entry flowing through a winston format pipeline. */
export type LogInfo = Record<string | symbol, unknown>;

/** The structural shape of a winston format. */
export interface LogFormat {
  transform(info: LogInfo, opts?: unknown): LogInfo | false;
}

/** winston's `format` factory: `format((info, opts) => info)(options?)` returns a {@link LogFormat}. */
export type FormatFactory = (fn: (info: LogInfo, opts?: unknown) => LogInfo | false) => (opts?: unknown) => LogFormat;

function addTrace(info: LogInfo): LogInfo {
  try {
    const span = tracer.scope().active();
    if (span) {
      info["trace_id"] = span.traceId;
      info["span_id"] = span.spanId;
    }
  } catch {
    // Logging must never fail because of tracing.
  }
  return info;
}

/**
 * A winston format that adds `trace_id` and `span_id` when a span is active. Pass `winston.format`
 * to have it build the result.
 */
export function traceFormat(formatFactory?: FormatFactory): LogFormat {
  if (formatFactory) return formatFactory((info) => addTrace(info))();
  return { transform: (info: LogInfo) => addTrace(info) };
}

/** The `winston` integration has nothing to patch: the format is added explicitly. */
export const winstonIntegration = {
  name: "winston",
  isAvailable: () => true,
  patch() {},
  unpatch() {},
};
