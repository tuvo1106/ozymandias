/**
 * API keys: what each one sent over a window, what it was refused, and how near it is to its
 * limits. Read only: keys are made and revoked with the API, whose answer shows the secret once.
 *
 * With auth off there are no keys, and the page is not in the navigation; someone who follows a
 * link here is told why it is empty.
 */
import { useQueries, useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { TimeseriesChart } from "../../charts/TimeseriesChart";
import { alignSeries } from "../../lib/chartData";
import { fetchKeys, keyNames, totals, USAGE_METRICS, usageQuery, type ApiKey, type UsageMetric } from "../../lib/keysApi";
import { formatUnit } from "../../lib/legend";
import { ApiError, fetchQuery, type QueryResult } from "../../lib/metricsApi";
import { resolveTimeRange, type TimeRange } from "../../lib/timeRange";
import { rangeKey, REFRESH_INTERVAL_MS } from "../../lib/useMetricsApi";
import { Panel } from "../../ui/Panel";
import { TimeRangePicker } from "../metrics/TimeRangePicker";

const code = "rounded bg-raised px-1 font-mono text-xs";

/** See the module comment. */
export function KeysPage() {
  const [range, setRange] = useState<TimeRange>({ kind: "relative", preset: "1d" });
  const [shown, setShown] = useState<UsageMetric>(USAGE_METRICS[0]!);
  const refetchInterval = range.kind === "relative" ? REFRESH_INTERVAL_MS * 3 : false;
  const keys = useQuery({ queryKey: ["keys"], queryFn: ({ signal }) => fetchKeys(fetch, signal), retry: false, refetchInterval });
  const usage = useQueries({
    queries: USAGE_METRICS.map((m) => ({
      queryKey: ["keys", "usage", m.id, rangeKey(range)],
      queryFn: ({ signal }: { signal: AbortSignal }) => fetchQuery(usageQuery(m.id), resolveTimeRange(range, Date.now()), fetch, signal),
      enabled: keys.data !== undefined,
      retry: false,
      refetchInterval,
    })),
  });

  if (keys.error instanceof ApiError && keys.error.status === 404)
    return (
      <Frame>
        <p className="max-w-2xl text-mute">
          This ozyd has auth off, so it takes data from anyone and has no keys. To turn it on, set{" "}
          <code className={code}>OZY_AUTH_ENABLED=true</code> and <code className={code}>OZYMANDIAS_ADMIN_PASSWORD</code>.
        </p>
      </Frame>
    );
  if (keys.error && !keys.data)
    return (
      <Frame>
        <p role="alert" className="text-bad">
          Could not list the keys: {keys.error.message}
        </p>
      </Frame>
    );
  if (!keys.data) return <Frame><p role="status" className="text-mute">Loading…</p></Frame>;
  if (keys.data.length === 0)
    return (
      <Frame>
        <p className="text-mute">
          No keys yet, so nothing can send data. Make one with <code className={code}>POST /api/v1/keys</code>.
        </p>
      </Frame>
    );

  const failed = usage.find((u) => u.error)?.error;
  return (
    <Frame aside={<TimeRangePicker range={range} onChange={setRange} />}>
      {failed ? (
        <p role="alert" className="text-bad">
          Could not read the usage: {failed.message}
        </p>
      ) : null}
      <Panel title={shown.label} label={`${shown.label} per key`} aside={<MetricTabs shown={shown} onChange={setShown} />}>
        <UsageChart keys={keys.data} metric={shown} {...pick(usage[USAGE_METRICS.indexOf(shown)])} />
      </Panel>
      <Panel title="Keys">
        <KeyTable keys={keys.data} results={usage.map(pick)} />
      </Panel>
      <p className="text-xs text-mute">
        A request ozyd asked to have sent again is counted when it succeeds. “Refused” is requests and series turned away by a limit;
        “Invalid” is requests that made no sense, such as malformed JSON. “—” means nothing was recorded, which is not the same as 0. The day of the log limit starts at midnight UTC.
      </p>
    </Frame>
  );
}

/** One measure's answer. Loading, failed and empty are three different things to say. */
interface Answer {
  result: QueryResult | undefined;
  failed: boolean;
}

const pick = (q: { data?: QueryResult; error: unknown } | undefined): Answer => ({ result: q?.data, failed: q?.data === undefined && Boolean(q?.error) });

function Frame({ aside, children }: { aside?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-lg font-semibold">API keys</h1>
        {aside}
      </div>
      {children}
    </div>
  );
}

function MetricTabs({ shown, onChange }: { shown: UsageMetric; onChange: (m: UsageMetric) => void }) {
  return (
    <div role="group" aria-label="Chart" className="flex flex-wrap gap-1">
      {USAGE_METRICS.map((m) => (
        <button
          key={m.id}
          type="button"
          aria-pressed={m === shown}
          onClick={() => onChange(m)}
          className={`rounded-md px-2 py-0.5 text-xs ${m === shown ? "bg-accent text-on-accent" : "text-dim hover:bg-raised"}`}
        >
          {m.label}
        </button>
      ))}
    </div>
  );
}

function UsageChart({ keys, metric, result, failed }: { keys: readonly ApiKey[]; metric: UsageMetric } & Answer) {
  const data = useMemo(() => alignSeries(result?.series ?? []), [result]);
  const labels = useMemo(() => {
    const name = keyNames(keys);
    return (result?.series ?? []).map((s) => name(s.tags.key_id ?? "?"));
  }, [result, keys]);
  if (failed) return <p className="p-4 text-center text-mute">This could not be read.</p>;
  if (!result) return <p className="p-4 text-mute">Loading…</p>;
  if (result.series.length === 0) return <p className="p-4 text-center text-mute">No usage was recorded in this window.</p>;
  return (
    <TimeseriesChart data={data} labels={labels} names={labels} unit={metric.unit} legend="inline" xRange={[result.from, result.to]} height={200} />
  );
}

function KeyTable({ keys, results }: { keys: readonly ApiKey[]; results: readonly Answer[] }) {
  const sums = useMemo(() => results.map((r) => (r.result ? totals(r.result.series) : undefined)), [results]);
  const rows = [...keys].sort((a, b) => Number(a.revoked_at !== null) - Number(b.revoked_at !== null) || a.name.localeCompare(b.name) || a.id - b.id);
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-left">
        <thead className="text-xs text-mute">
          <tr>
            <th className="py-1 pr-3 font-normal">Key</th>
            <th className="py-1 pr-3 font-normal">Last used</th>
            {USAGE_METRICS.map((m) => (
              <th key={m.id} className="py-1 pr-3 text-right font-normal">
                {m.label}
              </th>
            ))}
            <th className="py-1 font-normal">Limits</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((k) => (
            <tr key={k.id} className={`border-t border-line align-top ${k.revoked_at ? "text-mute" : ""}`}>
              <td className="py-1.5 pr-3">
                {k.name} <span className="text-xs text-mute">#{k.id}</span>
              </td>
              <td className="py-1.5 pr-3 whitespace-nowrap">
                {k.revoked_at ? `Revoked ${when(k.revoked_at)}` : k.last_used_at ? when(k.last_used_at) : "Never"}
              </td>
              {USAGE_METRICS.map((m, i) => {
                const n = sums[i]?.get(k.id);
                return (
                  <td key={m.id} className={`py-1.5 pr-3 text-right tabular-nums ${(m.id === "refused" || m.id === "invalid") && n ? "font-medium text-bad" : ""}`}>
                    {sums[i] ? formatUnit(n, m.unit) : <span className="text-mute">{results[i]?.failed ? "?" : "…"}</span>}
                  </td>
                );
              })}
              <td className="py-1.5">
                <Limits k={k} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const when = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

/** The limits a key has. The two that fill up show how full they are; the rest refill by the second. */
function Limits({ k }: { k: ApiKey }) {
  const l = k.effective_limits;
  if (!l) return null;
  const rates = [
    l.requests_per_sec > 0 && `${l.requests_per_sec} requests/s`,
    l.bytes_per_sec > 0 && `${formatUnit(l.bytes_per_sec, "bytes")}/s`,
    l.spans_per_sec > 0 && `${l.spans_per_sec} spans/s`,
    l.max_series_per_metric > 0 && `${l.max_series_per_metric} series per metric`,
  ].filter((s): s is string => s !== false);
  const logs = k.position?.log_bytes_today;
  const series = k.position?.active_series;
  const hasLogs = l.log_bytes_per_day > 0 && typeof logs === "number";
  const hasSeries = l.max_active_series > 0 && typeof series === "number";
  if (rates.length === 0 && !hasLogs && !hasSeries) return <span className="text-mute">None</span>;
  return (
    <div className="flex flex-col gap-0.5 text-xs">
      {hasLogs ? <Fill used={logs} limit={l.log_bytes_per_day} unit="bytes" what="logs today" /> : null}
      {hasSeries ? <Fill used={series} limit={l.max_active_series} what="active series" /> : null}
      {rates.length > 0 ? <span className="text-mute">{rates.join(" · ")}</span> : null}
    </div>
  );
}

function Fill({ used, limit, unit, what }: { used: number; limit: number; unit?: string; what: string }) {
  const share = used / limit;
  const [text, bar] = share >= 1 ? ["text-bad", "bg-bad"] : share >= 0.8 ? ["text-warn", "bg-warn"] : ["text-dim", "bg-accent"];
  return (
    <span className={`flex items-center gap-2 whitespace-nowrap ${text}`}>
      <span aria-hidden className="h-1.5 w-16 overflow-hidden rounded bg-raised">
        <span className={`block h-full ${bar}`} style={{ width: `${Math.min(100, share * 100)}%` }} />
      </span>
      {formatUnit(used, unit)} of {formatUnit(limit, unit)} {what}
    </span>
  );
}
