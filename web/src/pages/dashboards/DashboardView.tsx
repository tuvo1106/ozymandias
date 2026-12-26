/**
 * One dashboard, drawn.
 *
 * The page owns three things and delegates the rest: the URL (which holds the
 * time range, the live flag and every variable), the one batch request its
 * widgets are drawn from, and the chrome around the grid. It is the only
 * place that fetches *metric* data — a query widget that fetched for itself
 * would defeat the shared selection the batch endpoint exists for (ADR-0018),
 * and twelve widgets polling independently is twelve times the load for the
 * same picture.
 *
 * The feed widgets (monitor_summary, alert_value, service_summary) are the
 * exception: they draw from the monitor and APM APIs, which the batch does not
 * serve, so they fetch for themselves on their own poll (FeedWidgets.tsx). The
 * page's refresh, live toggle and dimming do not reach them.
 */
import { useMemo } from "react";
import { useSearchParams } from "react-router";
import type { Dashboard } from "../../lib/dashboard";
import { firstMetric } from "../../lib/dashboard";
import {
  collectRequests,
  sharedWarnings,
  unsetVariableWarnings,
} from "../../lib/dashboardQueries";
import {
  parseViewState,
  serializeViewState,
  type DashboardViewState,
} from "../../lib/dashboardState";
import { useDashboardData } from "../../lib/useDashboards";
import { useEventMarkers } from "../../lib/useMonitors";
import type { TimeRange } from "../../lib/timeRange";
import { REFRESH_INTERVAL_MS } from "../../lib/useMetricsApi";
import { TimeRangePicker } from "../metrics/TimeRangePicker";
import { DashboardGrid } from "./DashboardGrid";
import { VariableBar } from "./VariableBar";

/** Props for DashboardView. */
export interface DashboardViewProps {
  dashboard: Dashboard;
  /**
   * Distinguishes this dashboard's cursor group and its cache entries — one
   * dashboard's charts share a crosshair, and one dashboard's answers are
   * filed under its own widget ids.
   */
  syncKey: string;
  /** Rendered at the end of the header: an edit link, a copy link. */
  actions?: React.ReactNode;
  /** Where the dashboard comes from; shown with its description. */
  about?: string;
}

/** Draws a dashboard and the controls that scope it. */
export function DashboardView({
  dashboard,
  syncKey,
  actions,
  about,
}: DashboardViewProps) {
  const [params, setParams] = useSearchParams();
  const state = useMemo(() => parseViewState(params), [params]);
  const update = (patch: Partial<DashboardViewState>) =>
    setParams(serializeViewState({ ...state, ...patch }));
  const requests = useMemo(
    () => collectRequests(dashboard.widgets),
    [dashboard.widgets],
  );
  // syncKey identifies this dashboard, so it is what keeps two dashboards with
  // the same queries from sharing a cache entry keyed by widget id.
  const data = useDashboardData(
    requests,
    state,
    dashboard.template_vars,
    syncKey,
  );
  const { shared, hidden } = useMemo(() => {
    const quiet = new Set(unsetVariableWarnings(dashboard.template_vars));
    const loud = sharedWarnings(dashboard.widgets, data.byWidget, data.sketches).filter((w) => !quiet.has(w));
    return { shared: loud, hidden: new Set([...loud, ...quiet]) };
  }, [dashboard.widgets, dashboard.template_vars, data.byWidget, data.sketches]);

  // The x-axis covers the window the *server evaluated*, not the one the data
  // happens to span — otherwise a series that stopped reporting an hour ago
  // would draw as though it were still current, with the axis shrunk around
  // it.
  //
  // From the answer rather than from the clock: resolving a relative range
  // here would be reading the time during a render, which makes the axis a
  // different number on every re-render and is what `react-hooks/purity`
  // objects to. Until the first answer lands there is no axis and no data to
  // put on one, so undefined is the honest value.
  const xRange: [number, number] | undefined = useMemo(
    () => (data.range ? [data.range.from, data.range.to] : undefined),
    [data.range],
  );
  const markers = useEventMarkers(xRange, state.events);

  return (
    <div className="flex flex-col gap-2">
      <header className="flex flex-wrap items-center gap-2">
        <h1 className="text-lg font-semibold">{dashboard.title}</h1>
        <About text={dashboard.description} note={about} />
        <DashboardControls
          dashboard={dashboard}
          state={state}
          onChange={update}
          eventsToggle
        />
        {actions}
      </header>

      {/* A failed *request* is the only thing that blanks the page: a failed
          query is one widget's problem and is drawn inside it (ADR-0017). */}
      {data.error ? (
        <p
          role="alert"
          className="rounded-md border border-bad/40 p-3 text-sm text-bad"
        >
          {data.error.message}
        </p>
      ) : null}

      {dashboard.widgets.length === 0 ? (
        <p className="text-sm text-mute">
          This dashboard has no widgets yet.
        </p>
      ) : (
        <div
          // Dimmed while what is on screen answers the *previous* window: the
          // page keeps the old picture rather than emptying, and this is what
          // says so. Not on an auto-refresh, which asks the same question
          // again and would otherwise blink every ten seconds.
          className={
            data.isRefreshing
              ? "opacity-50 transition-opacity"
              : "transition-opacity"
          }
        >
          <SharedWarnings warnings={shared} />
          <DashboardGrid
            widgets={dashboard.widgets}
            byWidget={data.byWidget}
            sketches={data.sketches}
            xRange={xRange}
            range={state.range}
            markers={markers}
            syncKey={syncKey}
            hiddenWarnings={hidden}
          />
        </div>
      )}
    </div>
  );
}

/** The dashboard's description, behind a button: worth reading once, not on every visit. */
function About({ text, note }: { text?: string; note?: string }) {
  if (!text && !note) return null;
  return (
    <details className="relative">
      <summary className="flex h-6 w-6 cursor-pointer list-none items-center justify-center rounded-full border border-edge text-xs text-mute hover:text-ink [&::-webkit-details-marker]:hidden">
        <span aria-hidden>i</span>
        <span className="sr-only">About this dashboard</span>
      </summary>
      <div className="absolute top-8 left-0 z-20 flex w-96 max-w-[70vw] flex-col gap-2 rounded-md border border-edge bg-panel p-3 text-dim shadow-lg">
        {text ? <p>{text}</p> : null}
        {note ? <p className="text-xs text-mute">{note}</p> : null}
      </div>
    </details>
  );
}

/** Props for DashboardControls. */
export interface DashboardControlsProps {
  dashboard: Dashboard;
  state: DashboardViewState;
  onChange: (patch: Partial<DashboardViewState>) => void;
  /** Offer the monitor-events overlay (the view does; the editor does not draw it). */
  eventsToggle?: boolean;
}

/**
 * The bar above a dashboard: its variables, the time picker and auto-refresh.
 * Shared by the view and the editor, because the editor's preview answers the
 * same question the view does and should be scoped the same way.
 */
export function DashboardControls({
  dashboard,
  state,
  onChange: update,
  eventsToggle = false,
}: DashboardControlsProps) {
  const metric = useMemo(
    () => firstMetric(dashboard.widgets) ?? "",
    [dashboard.widgets],
  );
  const canRefresh = state.range.kind === "relative";
  return (
    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2 max-md:order-last max-md:basis-full">
      <VariableBar
        variables={dashboard.template_vars ?? []}
        state={state}
        metric={metric}
        onChange={(name, value) =>
          update({ vars: { ...state.vars, [name]: value } })
        }
      />
      <span className="flex-1 max-md:hidden" />
      <TimeRangePicker
        key={JSON.stringify(state.range)}
        range={state.range}
        onChange={(range: TimeRange) => update({ range })}
      />
      <label
        className="flex h-7.5 items-center gap-1.5 px-1"
        title={
          canRefresh
            ? `Auto-refresh every ${REFRESH_INTERVAL_MS / 1000}s`
            : "A fixed time window doesn't change, so there is nothing to refresh."
        }
      >
        <input
          type="checkbox"
          checked={state.live && canRefresh}
          disabled={!canRefresh}
          onChange={(e) => update({ live: e.target.checked })}
        />
        <span aria-hidden>Live</span>
        <span className="sr-only">Auto-refresh every {REFRESH_INTERVAL_MS / 1000}s</span>
      </label>
      {eventsToggle ? (
        <label
          className="flex h-7.5 items-center gap-1.5 px-1"
          title="A vertical line on every timeseries where any monitor changed status in this window, coloured by the status it entered."
        >
          <input
            type="checkbox"
            checked={state.events}
            onChange={(e) => update({ events: e.target.checked })}
          />
          Monitor events
        </label>
      ) : null}
    </div>
  );
}

/**
 * The warnings every answering widget shares, said once above the grid. See
 * [[sharedWarnings]] for when a warning qualifies — and why nothing does
 * while any widget is still waiting.
 */
export function SharedWarnings({ warnings }: { warnings: readonly string[] }) {
  if (warnings.length === 0) return null;
  return (
    <ul
      aria-label="Warnings on every widget"
      className="mb-3 space-y-0.5 rounded-md border border-warn/40 px-3 py-2 text-xs text-warn"
    >
      {warnings.map((w) => (
        <li key={w}>Every widget: {w}</li>
      ))}
    </ul>
  );
}
