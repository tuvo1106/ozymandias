/**
 * The box every widget is drawn in, with what it could not draw: an error (this query was refused;
 * the others still show, ADR-0017), warnings beside the data, or "no data", so that a silent
 * service and a broken widget look different.
 */
import type { ReactNode } from "react";

/** Props for WidgetFrame. */
export interface WidgetFrameProps {
  title?: string;
  /** A message from the server; renders above the body. */
  error?: string;
  /** Messages from the server; render above the body. */
  warnings?: readonly string[];
  /** Facts about the picture that are not a problem; drawn quietly beside the title. */
  note?: string;
  /**
   * True when the widget answered and has nothing to draw. False while the answer is on its way:
   * "No data" then would call the service silent.
   */
  empty?: boolean;
  /**
   * True when every query is blank, as in a new widget: "No data" would be wrong, since nobody was
   * asked.
   */
  unasked?: boolean;
  children?: ReactNode;
}

/** Draws a widget's chrome, or its error. */
export function WidgetFrame({
  title,
  error,
  warnings,
  note,
  empty,
  unasked,
  children,
}: WidgetFrameProps) {
  return (
    <section
      aria-label={title ?? "Widget"}
      className="flex h-full min-h-0 flex-col overflow-hidden rounded-lg border border-line bg-panel px-3 py-2"
    >
      {title ? (
        <div className="mb-1.5 flex shrink-0 items-baseline justify-between gap-2">
          <h3 className="truncate text-sm font-semibold" title={title}>
            {title}
          </h3>
          {note ? <span className="shrink-0 text-xs text-mute">{note}</span> : null}
        </div>
      ) : null}
      {warnings?.length ? (
        <ul className="mb-2 shrink-0 space-y-0.5 text-xs text-warn">
          {warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      ) : null}
      {error ? (
        <p
          role="status"
          className="mb-2 shrink-0 text-xs text-bad"
        >
          {error}
        </p>
      ) : null}
      <div className="min-h-0 flex-1">
        {/* "No data" under an error would read as a second problem. */}
        {unasked ? (
          <p role="status" className="text-xs text-mute">
            No query yet
          </p>
        ) : empty ? (
          error ? null : (
            <p role="status" className="text-xs text-mute">
              No data
            </p>
          )
        ) : (
          children
        )}
      </div>
    </section>
  );
}
