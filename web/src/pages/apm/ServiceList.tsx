import { useServiceTable } from "../../lib/useApmQueries";
import { ApmHeader, BTN, ErrorNote, useApmState } from "./ApmShell";
import { RedTable } from "./RedTable";

/**
 * The APM landing page: one RED row per service and entry-span kind.
 * Computed from the agent's `trace.*` metrics, which count every span before
 * sampling, so the table is exact even when the trace store keeps one trace
 * in ten (docs/api.md, "Tracing (APM)").
 */
export function ServiceList() {
  const { state, update } = useApmState();
  const q = useServiceTable(state.env, state.range);
  return (
    <div className="flex flex-col gap-2">
      <ApmHeader title="APM" state={state} update={update}>
        <button type="button" className={BTN} onClick={() => void q.refetch()}>
          Refresh
        </button>
      </ApmHeader>
      {q.error && <ErrorNote error={q.error} />}
      {q.isPending && !q.error ? (
        <p className="p-6 text-center text-mute">Loading services…</p>
      ) : q.data && q.data.services.length === 0 ? (
        <p className="p-6 text-center text-mute">
          No requests in this window{state.env ? ` for env “${state.env}”` : ""}. Services appear here once an instrumented app handles a request.
        </p>
      ) : q.data ? (
        <>
          <div className="overflow-x-auto rounded-lg border border-line bg-panel px-1 py-1">
            <RedTable rows={q.data.services} mode="service" state={state} />
          </div>
          <p className="text-xs text-mute">Counted from every request before trace sampling. “—” means no latency was recorded in the window, not zero.</p>
        </>
      ) : null}
    </div>
  );
}
