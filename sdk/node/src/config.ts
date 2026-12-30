/**
 * Configuration: `init()` arguments over `OZY_*` environment variables over defaults, as in the
 * Python SDK. An empty string counts as unset, since orchestrators render `FOO=` for a missing
 * value.
 *
 * Without an agent host the SDK is inert ({@link ResolvedConfig.enabled}): no socket, timer or exit
 * hook is ever created.
 *
 * @module
 */
import type { ClientHooks } from "./client.js";
import { parseSampleRate } from "./trace/rate.js";

/** Default extended StatsD port (wire-protocol hop A). */
export const DEFAULT_STATSD_PORT = 8125;
/** Default agent trace-intake port (wire-protocol hop B). */
export const DEFAULT_TRACE_PORT = 8126;
/**
 * One Ethernet MTU (1500) minus the IPv4 (20) and UDP (8) headers and 40 bytes of slack. A bigger
 * datagram is fragmented, and losing one fragment loses it all.
 */
export const DEFAULT_MAX_PAYLOAD_BYTES = 1432;
/** Default upper bound on how long a message sits in the buffer. */
export const DEFAULT_FLUSH_INTERVAL_MS = 100;

/**
 * Options accepted by `init()`. Every field is optional; unset fields fall
 * back to the matching `OZY_*` environment variable, then the default.
 */
export interface InitOptions {
  /** Service name, sent as the `service:` tag. Env: `OZY_SERVICE`. */
  service?: string;
  /** Environment (`dev`, `prod`…), sent as `env:`. Env: `OZY_ENV`. */
  env?: string;
  /** Service version, sent as `version:`. Env: `OZY_VERSION`. */
  version?: string;
  /**
   * Tags added to every message, after the call's own tags. Replaces (does
   * not merge with) `OZY_TAGS`, a comma-separated list.
   */
  tags?: string[];
  /**
   * Hostname or IP of the ozymandias agent. Env: `OZY_AGENT_HOST`.
   * **Unset means the SDK is a no-op.**
   */
  agentHost?: string;
  /** Agent extended StatsD UDP port. Env: `OZY_STATSD_PORT`. Default 8125. */
  statsdPort?: number;
  /** Enables tracing (needs an agent host). Env: `OZY_TRACE_ENABLED`. Default true. */
  traceEnabled?: boolean;
  /** Agent trace-intake HTTP port. Env: `OZY_TRACE_PORT`. Default 8126. */
  tracePort?: number;
  /**
   * Default head-sampling rate in [0, 1]. Env: `OZY_TRACE_SAMPLE_RATE`.
   * Default 1. The agent's per-service rates override it once it has answered.
   */
  traceSampleRate?: number;
  /** Names of registered integrations to patch at init (see `registerIntegration`). */
  integrations?: string[];
  /** Log SDK-internal events to stderr. Env: `OZY_DEBUG` (`1`/`true`). */
  debug?: boolean;
  /**
   * Maximum bytes per datagram, 1432 by default. The agent reads up to 8192, which is safe on
   * loopback.
   */
  maxPayloadBytes?: number;
  /** Maximum time a message waits in the buffer, in ms. Default 100. */
  flushIntervalMs?: number;
  /**
   * Test and embedding seams (random source, clock, socket factory, resolver,
   * timers, log sink). Applications leave this unset.
   */
  hooks?: ClientHooks;
}

/** The fully resolved configuration a client is built from. */
export interface ResolvedConfig {
  /** False when no agent host is configured: the SDK then does nothing. */
  enabled: boolean;
  agentHost: string;
  statsdPort: number;
  traceEnabled: boolean;
  tracePort: number;
  traceSampleRate: number;
  service: string | undefined;
  env: string | undefined;
  version: string | undefined;
  tags: string[];
  debug: boolean;
  maxPayloadBytes: number;
  flushIntervalMs: number;
}

/** The environment shape read by {@link resolveConfig}; `process.env` fits. */
export type Env = Readonly<Record<string, string | undefined>>;

function str(arg: string | undefined, envValue: string | undefined): string | undefined {
  if (typeof arg === "string" && arg !== "") return arg;
  if (typeof envValue === "string" && envValue !== "") return envValue;
  return undefined;
}

function positiveInt(arg: number | undefined, envValue: string | undefined, fallback: number, max: number): number {
  const valid = (n: number) => Number.isInteger(n) && n > 0 && n <= max;
  if (typeof arg === "number" && valid(arg)) return arg;
  if (envValue !== undefined && envValue.trim() !== "") {
    const n = Number(envValue);
    if (valid(n)) return n;
  }
  return fallback;
}

/** True for `1`, `true`, `yes`, `on` in any case, so a typo leaves a flag off. */
export function parseBool(value: string | undefined): boolean {
  return value !== undefined && /^(1|true|yes|on)$/i.test(value.trim());
}

/** Parses `OZY_TAGS`: comma-separated, trimmed, without empty entries. */
export function parseTags(value: string | undefined): string[] {
  if (!value) return [];
  return value
    .split(",")
    .map((t) => t.trim())
    .filter((t) => t !== "");
}

/**
 * Layers `init()` options over the environment over defaults. An invalid number falls back to its
 * default: a configuration mistake must not crash the host app.
 */
export function resolveConfig(options: InitOptions, env: Env): ResolvedConfig {
  // An explicit "" means off, and must not fall through to the environment.
  const agentHost =
    typeof options.agentHost === "string" ? options.agentHost : (str(undefined, env.OZY_AGENT_HOST) ?? "");
  return {
    enabled: agentHost !== "",
    agentHost,
    statsdPort: positiveInt(options.statsdPort, env.OZY_STATSD_PORT, DEFAULT_STATSD_PORT, 65535),
    // A mistyped value must not silently turn traces off.
    traceEnabled:
      typeof options.traceEnabled === "boolean"
        ? options.traceEnabled
        : !(env.OZY_TRACE_ENABLED !== undefined && /^(0|false|no|off)$/i.test(env.OZY_TRACE_ENABLED.trim())),
    tracePort: positiveInt(options.tracePort, env.OZY_TRACE_PORT, DEFAULT_TRACE_PORT, 65535),
    traceSampleRate: parseSampleRate(options.traceSampleRate, env.OZY_TRACE_SAMPLE_RATE),
    service: str(options.service, env.OZY_SERVICE),
    env: str(options.env, env.OZY_ENV),
    version: str(options.version, env.OZY_VERSION),
    tags: Array.isArray(options.tags) ? options.tags.filter((t) => typeof t === "string" && t !== "") : parseTags(env.OZY_TAGS),
    debug: typeof options.debug === "boolean" ? options.debug : parseBool(env.OZY_DEBUG),
    maxPayloadBytes: positiveInt(options.maxPayloadBytes, undefined, DEFAULT_MAX_PAYLOAD_BYTES, 65507),
    flushIntervalMs: positiveInt(options.flushIntervalMs, undefined, DEFAULT_FLUSH_INTERVAL_MS, 60_000),
  };
}
