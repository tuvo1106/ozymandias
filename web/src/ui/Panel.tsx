import type { ReactNode } from "react";

/** Props for Panel. */
export interface PanelProps {
  title: string;
  /** Accessible name, when it should differ from the title. */
  label?: string;
  /** Rendered at the right end of the title row. */
  aside?: ReactNode;
  children?: ReactNode;
}

/** A titled box, the same as a dashboard widget's, for a page's own sections. */
export function Panel({ title, label = title, aside, children }: PanelProps) {
  return (
    <section aria-label={label} className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-line bg-panel px-3 py-2">
      <div className="flex items-baseline justify-between gap-2">
        <h2 className="font-semibold">{title}</h2>
        {aside}
      </div>
      {children}
    </section>
  );
}

/** Class of a link in a section's tab row. */
export const tabClass = ({ isActive }: { isActive: boolean }) =>
  `rounded-md px-3 py-1 ${isActive ? "bg-accent/10 font-medium text-ink" : "text-dim hover:bg-raised"}`;
