/**
 * Pieces the monitor pages share: the status pill, the group counts and the
 * status timeline. The chart is in MonitorChart.tsx, so the list page does
 * not load uPlot.
 */
import { STATUS_COLOR, STATUS_PILL } from "../../lib/status";
import { STATUSES, type Status, type StoredMonitor } from "../../lib/monitorsApi";
import type { Segment } from "../../lib/monitorView";

/**
 * A status as a pill. A null status is shown, never hidden, and never as OK:
 * the reason it is null is what the person needs to know.
 */
export function StatusPill({ status, monitor }: { status: Status | null; monitor?: StoredMonitor }) {
  const base = "inline-block rounded px-1.5 py-0.5 text-xs font-medium";
  if (status) return <span className={`${base} ${STATUS_PILL[status]}`}>{status.replace("_", " ")}</span>;
  const why = monitor?.problem
    ? { label: "not running", title: `Skipped by the scheduler: ${monitor.problem}` }
    : monitor && !monitor.enabled
      ? { label: "disabled", title: "Disabled: not evaluated" }
      : { label: "no data yet", title: "No group has had data yet, so there is nothing to judge" };
  return (
    <span title={why.title} className={`${base} border border-dashed border-edge text-mute`}>
      {why.label}
    </span>
  );
}

/** How many groups are in each status, worst first; nothing for none. */
export function GroupCounts({ groups }: { groups: StoredMonitor["groups"] }) {
  const shown = [...STATUSES].reverse().filter((s) => (groups[s] ?? 0) > 0);
  if (shown.length === 0) return null;
  return (
    <span className="flex gap-1 text-xs" aria-label="groups by status">
      {shown.map((s) => (
        <span key={s} className={`rounded px-1 ${STATUS_PILL[s]}`} title={`${groups[s]} group(s) ${s}`}>
          {groups[s]} {s.replace("_", " ")}
        </span>
      ))}
    </span>
  );
}

/** One group's status over a range, as coloured stretches. */
export function TimelineBar({ segments, from, to }: { segments: Segment[]; from: number; to: number }) {
  const span = to - from || 1;
  return (
    <div className="relative h-4 w-full overflow-hidden rounded bg-raised" role="img"
      aria-label={segments.map((s) => s.status ?? "unknown").join(", ")}>
      {segments.map((s) => (
        <div
          key={s.from}
          className="absolute top-0 h-full"
          title={`${s.status ?? "unknown"}: ${new Date(s.from * 1000).toLocaleString()} – ${new Date(s.to * 1000).toLocaleString()}`}
          style={{
            left: `${((s.from - from) / span) * 100}%`,
            width: `${((s.to - s.from) / span) * 100}%`,
            background: s.status ? STATUS_COLOR[s.status] : "transparent",
          }}
        />
      ))}
    </div>
  );
}

/** The editor's small secondary button. */
export const button =
  "rounded-md border border-edge bg-panel px-2 py-1 text-xs hover:bg-raised disabled:opacity-50";

/** The primary button. */
export const primary =
  "rounded-md bg-accent px-3 py-1 text-sm font-medium text-on-accent hover:bg-accent/85 disabled:opacity-50";

/** Text inputs. */
export const input = "rounded-md border border-edge bg-panel px-2 py-1 text-sm";

/** An error sentence from the server, shown as is. */
export function ErrorText({ children }: { children: React.ReactNode }) {
  return (
    <p role="alert" className="text-sm text-bad">
      {children}
    </p>
  );
}
