/**
 * The row of selectors above a dashboard, one per `template_vars` entry, each offering the values
 * its tag takes on the dashboard's first metric. "All" comes first: an empty value, meaning no
 * filter.
 */
import type { TemplateVar } from "../../lib/dashboard";
import { selectedValue, type DashboardViewState } from "../../lib/dashboardState";
import { useVariableValues } from "../../lib/useDashboards";

/** Props for one selector. */
interface VariableSelectProps {
  variable: TemplateVar;
  metric: string;
  value: string;
  onChange: (value: string) => void;
}

function VariableSelect({ variable, metric, value, onChange }: VariableSelectProps) {
  const values = useVariableValues(metric, variable.tag);
  // The chosen value stays on offer, or a pinned link would widen to every service.
  const options = [...new Set([...values, ...(value ? [value] : [])])].sort();
  return (
    <label className="flex h-7.5 items-center rounded-md border border-edge bg-panel pl-2.5 focus-within:border-accent">
      <span className="text-mute">{variable.name}</span>
      <select
        aria-label={`${variable.name} (${variable.tag})`}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="max-w-48 bg-transparent px-1.5 outline-none"
      >
        <option value="">All</option>
        {options.map((v) => (
          <option key={v} value={v}>
            {v}
          </option>
        ))}
      </select>
    </label>
  );
}

/** Props for VariableBar. */
export interface VariableBarProps {
  variables: readonly TemplateVar[];
  state: DashboardViewState;
  /** The metric whose tag values the selectors offer. */
  metric: string;
  onChange: (name: string, value: string) => void;
}

/** Draws one selector per declared variable, or nothing if there are none. */
export function VariableBar({ variables, state, metric, onChange }: VariableBarProps) {
  if (variables.length === 0) return null;
  return (
    <div aria-label="Template variables" className="flex flex-wrap items-center gap-2">
      {variables.map((variable) => (
        <VariableSelect
          key={variable.name}
          variable={variable}
          metric={metric}
          value={selectedValue(variable, state)}
          onChange={(value) => onChange(variable.name.toLowerCase(), value)}
        />
      ))}
    </div>
  );
}
