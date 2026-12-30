import { sparkPoints } from "../../lib/apmView";

/** Props for Sparkline. */
export interface SparklineProps {
  values: readonly number[];
  width?: number;
  height?: number;
  /** Accessible description, e.g. "shop requests". */
  label: string;
}

/**
 * A tiny trend line without axes. Fewer than two points is a dash: a flat line would claim steady
 * traffic.
 */
export function Sparkline({ values, width = 96, height = 22, label }: SparklineProps) {
  const points = sparkPoints(values, width, height);
  if (!points) {
    return (
      <span role="img" aria-label={`${label}: no data`} className="text-mute">
        —
      </span>
    );
  }
  return (
    <svg role="img" aria-label={label} width={width} height={height} viewBox={`0 0 ${width} ${height}`} className="text-series-1">
      <polyline points={points} fill="none" stroke="currentColor" strokeWidth={1.5} strokeLinejoin="round" strokeLinecap="round" />
    </svg>
  );
}
