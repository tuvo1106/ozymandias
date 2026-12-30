/**
 * The statsd client: sampling, formatting, buffering and flushing.
 *
 * A metric call appends one line to a buffer and returns. The buffer is sent when the next line
 * would push it past `maxPayloadBytes`, `flushIntervalMs` after its first line, or on `flush()`,
 * `close()` and exit. The timer is one-shot and unref'd, so an idle process holds none and a
 * finished script is not kept alive.
 *
 * @module
 */
import { type ResolvedConfig } from "./config.js";
import { type MetricType, formatLine, formatNumber, globalTags, sanitizeTag } from "./format.js";
import {
  type Counters,
  type Lookup,
  type SocketFactory,
  type TimerFns,
  type TimerHandle,
  UdpTransport,
  defaultCreateSocket,
  defaultLookup,
  defaultTimers,
} from "./transport.js";

/** Per-call options accepted by every metric method. */
export interface MetricOptions {
  /** Tags for this call, `key:value` or bare `key`; sent before global tags. */
  tags?: string[];
  /**
   * Fraction of calls to send, in (0, 1]. Below 1 the line carries `|@rate`, and the agent scales
   * counts back up. 0, negative and NaN mean "never send".
   */
  sampleRate?: number;
}

/** Snapshot of the client's counters, returned by `statsd.stats()`. */
export interface StatsdStats {
  /** Messages handed to the kernel successfully. */
  sent: number;
  /** Datagrams handed to the kernel successfully. */
  packets: number;
  /**
   * Messages the SDK knows it did not send: no agent yet, a full queue, a failed send, NaN or ±Inf.
   *
   * `sent` means handed to the kernel, not delivered: with the agent's port closed, messages count
   * as `sent` and the failure shows in `errors`.
   */
  dropped: number;
  /**
   * Internal errors swallowed, including those that arrive after a send appeared to succeed.
   * Non-zero when the agent is not listening.
   */
  errors: number;
}

/**
 * Seams for tests and unusual embeddings. Applications never need these;
 * every field defaults to the real implementation.
 */
export interface ClientHooks {
  /** Random source for sampling, returning [0, 1). Default `Math.random`. */
  random?: () => number;
  /** Monotonic clock in ms for `timed()` and the DNS cache. Default `performance.now`. */
  now?: () => number;
  /** UDP socket factory. Default `dgram.createSocket`. */
  createSocket?: SocketFactory;
  /** Hostname resolver. Default `dns.lookup`, IPv4 preferred. */
  lookup?: Lookup;
  /** Timer functions. Default global `setTimeout` / `clearTimeout`. */
  timers?: TimerFns;
  /** Debug log sink. Default: a `[ozy]` line on stderr. */
  log?: (msg: string) => void;
}

const encoder = new TextEncoder();
const NEWLINE_BYTES = 1;

/**
 * An enabled statsd client bound to one agent address, created by `init()`. Every public method is
 * non-throwing and returns at once.
 */
export class StatsdClient {
  private readonly config: ResolvedConfig;
  private readonly global: string[];
  private readonly random: () => number;
  private readonly now: () => number;
  private readonly timers: TimerFns;
  private readonly transport: UdpTransport;
  private readonly log: (msg: string) => void;
  private readonly counters: Counters = { sent: 0, packets: 0, dropped: 0, errors: 0 };
  private buffer: string[] = [];
  private bufferBytes = 0;
  private bufferMessages = 0;
  private timer: TimerHandle | null = null;
  private closed = false;

  /**
   * @param config - resolved configuration; must have `enabled: true`.
   * @param hooks - optional test seams.
   */
  constructor(config: ResolvedConfig, hooks: ClientHooks = {}) {
    this.config = config;
    this.global = globalTags(config.tags, config.service, config.env, config.version);
    this.random = hooks.random ?? Math.random;
    this.now = hooks.now ?? (() => performance.now());
    this.timers = hooks.timers ?? defaultTimers;
    this.log = config.debug ? (hooks.log ?? ((m) => process.stderr.write(`[ozy] ${m}\n`))) : () => {};
    this.transport = new UdpTransport({
      host: config.agentHost,
      port: config.statsdPort,
      counters: this.counters,
      now: this.now,
      createSocket: hooks.createSocket ?? defaultCreateSocket,
      lookup: hooks.lookup ?? defaultLookup,
      timers: this.timers,
      log: this.log,
    });
    this.log(
      `enabled: agent ${config.agentHost}:${config.statsdPort}, global tags [${this.global.join(",")}]`,
    );
  }

  /** Records a numeric metric. A value that is not a finite number is dropped and counted. */
  metric(type: MetricType, name: string, value: number, opts: MetricOptions | undefined): void {
    // Not Number(value): null and [] would become 0.
    const numeric = typeof value === "number" || typeof value === "bigint";
    const formatted = numeric ? formatNumber(Number(value)) : null;
    if (formatted === null) {
      this.counters.dropped++;
      this.log(`dropped ${name}: value ${String(value)} is not a finite number`);
      return;
    }
    this.emit(type, name, formatted, opts);
  }

  /** Records a set member. Numbers are sent in their string form. */
  set(name: string, member: string | number, opts: MetricOptions | undefined): void {
    this.emit("s", name, sanitizeTag(String(member)), opts);
  }

  /** A copy of the current counters. */
  stats(): StatsdStats {
    return { ...this.counters };
  }

  /** Counts an error swallowed by the public facade. */
  recordError(err: unknown): void {
    this.counters.errors++;
    this.log(`internal error: ${err instanceof Error ? err.message : String(err)}`);
  }

  /** The monotonic clock, shared with `timed()`. */
  clock(): number {
    return this.now();
  }

  /** Sends whatever is buffered now, as one datagram. */
  flush(): void {
    if (this.timer) {
      this.timers.clear(this.timer);
      this.timer = null;
    }
    if (this.bufferMessages === 0) return;
    const bytes = encoder.encode(this.buffer.join("\n"));
    const messages = this.bufferMessages;
    this.buffer = [];
    this.bufferBytes = 0;
    this.bufferMessages = 0;
    this.transport.send({ bytes, messages });
  }

  /**
   * Flushes, then releases the socket once in-flight datagrams reach the kernel (bounded wait).
   * Never rejects; later calls are ignored.
   */
  close(): Promise<void> {
    if (!this.closed) {
      this.flush();
      this.closed = true;
    }
    return this.transport.close();
  }

  private emit(type: MetricType, name: string, value: string, opts: MetricOptions | undefined): void {
    if (this.closed) return;
    const requested = opts?.sampleRate;
    const rate = typeof requested === "number" && !(requested >= 1) ? requested : 1;
    // Negated, so that NaN, 0 and negative rates never send.
    if (rate !== 1 && !(this.random() < rate)) return;
    const line = formatLine(String(name), value, type, rate, opts?.tags, this.global);
    this.append(line);
  }

  private append(line: string): void {
    const size = Buffer.byteLength(line);
    const added = this.bufferMessages === 0 ? size : size + NEWLINE_BYTES;
    if (this.bufferMessages > 0 && this.bufferBytes + added > this.config.maxPayloadBytes) {
      this.flush();
      this.append(line);
      return;
    }
    // Sent alone: truncating would corrupt it, and the agent reads datagrams up to 8192 bytes.
    this.buffer.push(line);
    this.bufferBytes += added;
    this.bufferMessages++;
    if (this.bufferBytes >= this.config.maxPayloadBytes) {
      this.flush();
      return;
    }
    if (!this.timer) {
      const timer = this.timers.set(() => {
        this.timer = null;
        try {
          this.flush();
        } catch (err) {
          // An exception escaping a timer is uncaught in the host app.
          this.recordError(err);
        }
      }, this.config.flushIntervalMs);
      timer.unref?.();
      this.timer = timer;
    }
  }
}
