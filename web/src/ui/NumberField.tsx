/**
 * A number input for a field where absent and zero differ. Blank writes "absent", a number in range
 * is written, and anything else stays in the box with the reason: `JSON.stringify` would save a NaN
 * as null, which the server reads as zero.
 */
import { useId, useState } from "react";
import { readNumber } from "../lib/dashboardEditor";

/** Props for NumberField. */
export interface NumberFieldProps {
  label: string;
  value: number | undefined;
  onChange: (v: number | undefined) => void;
  integer?: boolean;
  min?: number;
  max?: number;
  /** What blank means for this field, shown as the placeholder. */
  placeholder?: string;
  className?: string;
}

const show = (v: number | undefined) => (v === undefined ? "" : String(v));

/** A labelled numeric input that never writes what it cannot read. */
export function NumberField({ label, value, onChange, integer, min, max, placeholder, className = "" }: NumberFieldProps) {
  const id = useId();
  // The text and the value it was in step with, so that an outside change replaces it and typing
  // does not.
  const [state, setState] = useState({ text: show(value), synced: value });
  let text = state.text;
  if (state.synced !== value) {
    text = show(value);
    setState({ text, synced: value });
  }
  const reading = readNumber(text, { integer, min, max });
  return (
    <div className={`flex flex-col gap-0.5 text-sm ${className}`}>
      <label htmlFor={id} className="text-xs text-mute">
        {label}
      </label>
      <input
        id={id}
        type="text"
        inputMode="decimal"
        value={text}
        placeholder={placeholder}
        aria-invalid={reading.kind === "invalid"}
        onChange={(e) => {
          const next = e.target.value;
          const r = readNumber(next, { integer, min, max });
          const written = r.kind === "number" ? r.value : r.kind === "absent" ? undefined : value;
          setState({ text: next, synced: written });
          if (r.kind !== "invalid" && written !== value) onChange(written);
        }}
        className="w-full rounded-md border border-edge bg-panel px-2 py-1"
      />
      {reading.kind === "invalid" ? (
        <p role="note" className="text-xs text-bad">
          Must be {reading.reason}. Until it is, the dashboard keeps {value === undefined ? "no value here" : value}.
        </p>
      ) : null}
    </div>
  );
}
