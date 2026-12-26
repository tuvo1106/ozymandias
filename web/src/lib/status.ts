/**
 * The one map from a monitor status to its colour, in the three forms the UI
 * needs. Every page reads these, so "OK" is the same green everywhere.
 */
import type { Status } from "./monitorsApi";

/** For charts, markers and inline styles. */
export const STATUS_COLOR: Record<Status, string> = {
  OK: "var(--color-ok)",
  WARN: "var(--color-warn)",
  ALERT: "var(--color-bad)",
  NO_DATA: "var(--color-nodata)",
};

/** The text class. */
export const STATUS_TEXT: Record<Status, string> = {
  OK: "text-ok",
  WARN: "text-warn",
  ALERT: "text-bad",
  NO_DATA: "text-nodata",
};

/** The class for a dot. */
export const STATUS_DOT: Record<Status, string> = {
  OK: "bg-ok",
  WARN: "bg-warn",
  ALERT: "bg-bad",
  NO_DATA: "bg-nodata",
};

/** The classes for a pill: the colour as text on a tint of itself. */
export const STATUS_PILL: Record<Status, string> = {
  OK: "bg-ok/10 text-ok",
  WARN: "bg-warn/10 text-warn",
  ALERT: "bg-bad/10 text-bad",
  NO_DATA: "bg-nodata/10 text-nodata",
};
