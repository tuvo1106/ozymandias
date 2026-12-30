/**
 * Process-wide state, on `globalThis[Symbol.for("ozy")]`. A module is not a singleton: Next.js can
 * evaluate a package twice, and ESM and CJS builds load side by side. Every copy must share one
 * client, or `init()` in one leaves the other silently disabled.
 *
 * `version` records the layout, so that a later one can detect an older.
 *
 * @module
 */
import type { AsyncLocalStorage } from "node:async_hooks";
import type { StatsdClient } from "./client.js";
import type { Integration } from "./integrations/types.js";
import type { Span, TraceRuntime } from "./trace/tracer.js";

/** The layout version of {@link GlobalState}. */
export const STATE_VERSION = 2;

/** Everything the SDK keeps per process. Later milestones add the tracer here. */
export interface GlobalState {
  /** Layout version, see {@link STATE_VERSION}. */
  version: number;
  /** The active statsd client, or null when the SDK is disabled / not initialized. */
  statsd: StatsdClient | null;
  /** Whether the process exit hooks have been installed (at most once). */
  exitHooksInstalled: boolean;
  /** The tracer runtime (config, writer, agent-provided rates), or null when tracing is off. */
  trace: TraceRuntime | null;
  /**
   * The active span's async context. Here, so that a span started through one copy of the package
   * is the parent of one started through another.
   */
  als: AsyncLocalStorage<Span> | null;
  /** Integrations registered by third parties through `registerIntegration()`. */
  integrations: Map<string, Integration>;
  /** Hosts the fetch integration injects propagation headers for (default none). */
  fetchAllow: string[];
  /**
   * Explicit-wrapping integrations switched off with `unpatch()`. May be missing on a state made by
   * an older copy: read it through {@link integrationOff}.
   */
  off?: Set<string>;
}

const KEY = Symbol.for("ozy");

/** The shared state, created on first use. */
export function globalState(): GlobalState {
  const holder = globalThis as unknown as Record<symbol, GlobalState | undefined>;
  let state = holder[KEY];
  if (!state) {
    state = {
      version: STATE_VERSION,
      statsd: null,
      exitHooksInstalled: false,
      trace: null,
      als: null,
      integrations: new Map(),
      fetchAllow: [],
    };
    holder[KEY] = state;
  } else if (state.version < STATE_VERSION) {
    // An older copy of the package may have created it.
    state.trace ??= null;
    state.als ??= null;
    state.integrations ??= new Map();
    state.fetchAllow ??= [];
    state.version = STATE_VERSION;
  }
  return state;
}

/**
 * Installs the exit hooks once, and only when a client is enabled.
 *
 * A flush on `beforeExit` keeps the loop alive until it is sent. On `exit` no callback runs any
 * more, so only a send on a connected socket gets out. Signals fire neither: an app that handles
 * them should call `statsd.close()`.
 *
 * The hooks read the client at exit time, so another `init()` adds no listeners.
 */
export function installExitHooks(state: GlobalState): void {
  if (state.exitHooksInstalled) return;
  state.exitHooksInstalled = true;
  const flush = () => {
    try {
      globalState().statsd?.flush();
    } catch {
      // Exit paths must never throw.
    }
  };
  // HTTP needs the event loop, so only `beforeExit` can deliver.
  const flushTraces = () => {
    try {
      void globalState().trace?.writer.flushOnExit();
    } catch {
      // Exit paths must never throw.
    }
  };
  process.on("beforeExit", () => {
    flush();
    flushTraces();
  });
  process.on("exit", flush);
}

/** Whether an integration was switched off by `unpatch()`, in any copy of the package. */
export function integrationOff(name: string): boolean {
  return globalState().off?.has(name) ?? false;
}

/** Switches an integration on or off for every copy of the package. */
export function setIntegrationOn(name: string, on: boolean): void {
  const state = globalState();
  const off = (state.off ??= new Set<string>());
  if (on) off.delete(name);
  else off.add(name);
}
