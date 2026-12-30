import { useState } from "react";
import { Link } from "react-router";
import { useDashboardList } from "../../lib/useDashboards";

/** Props for SaveToDashboard. */
export interface SaveToDashboardProps {
  /** The charted query — what is saved; "" when nothing has been run. */
  q: string;
  /** Whether the box holds edits that have not been run. */
  edited: boolean;
}

const NEW = "new";

/**
 * "Save to dashboard": opens the chosen dashboard in the editor with an unsaved widget for the
 * charted query (`?add=`, ADR-0022), and writes nothing itself. The charted query, not the draft,
 * which may not parse.
 */
export function SaveToDashboard({ q, edited }: SaveToDashboardProps) {
  const list = useDashboardList();
  const [target, setTarget] = useState(NEW);
  const dashboards = list.data?.dashboards ?? [];
  const chosen = target === NEW ? undefined : dashboards.find((d) => String(d.id) === target);
  const href = chosen
    ? `/dashboards/${chosen.id}/edit?${new URLSearchParams({ add: q })}`
    : `/dashboards/new?${new URLSearchParams({ add: q })}`;

  return (
    <div className="flex flex-col gap-1 border-t border-line pt-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor="save-target" className="text-dim">
          Save to dashboard
        </label>
        <select
          id="save-target"
          value={chosen ? target : NEW}
          onChange={(e) => setTarget(e.target.value)}
          className="rounded-md border border-edge bg-panel px-2 py-1"
        >
          <option value={NEW}>A new dashboard</option>
          {dashboards.map((d) => (
            // A provisioned dashboard loses edits at the next restart. Shown, or it would look
            // missing.
            <option key={d.id} value={String(d.id)} disabled={d.provisioned}>
              {d.title}
              {d.provisioned ? " (from a file, edit the file)" : ""}
            </option>
          ))}
        </select>
        {q ? (
          <Link to={href} className="rounded-md border border-edge px-3 py-1 hover:bg-raised">
            Open in the editor
          </Link>
        ) : (
          <span className="text-xs text-mute">Run a query first; the one charted is the one saved.</span>
        )}
      </div>
      <ListNote list={list} />
      {q && edited ? (
        <p className="text-xs text-mute">
          Saves the charted query, <code className="font-mono">{q}</code>, not the unrun edit in the box.
        </p>
      ) : null}
    </div>
  );
}

function ListNote({ list }: { list: ReturnType<typeof useDashboardList> }) {
  if (list.data) {
    const n = list.data.unreadable.length;
    return n ? (
      <p className="text-xs text-mute">
        {n} stored dashboard{n === 1 ? "" : "s"} could not be read, so {n === 1 ? "it is" : "they are"} not offered.
      </p>
    ) : null;
  }
  if (list.error)
    return (
      <p role="alert" className="text-xs text-bad">
        Could not list the dashboards ({list.error.message}); a new one still works.
      </p>
    );
  return <p className="text-xs text-mute">Loading the dashboards…</p>;
}
