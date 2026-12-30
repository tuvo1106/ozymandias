/**
 * What the editor says about a save, one value per outcome. A 400 names every problem and is shown
 * whole. A 409 is a provisioned dashboard or a taken `uid`, and the server says which. On a 404 the
 * draft can be saved as new. No status does not mean that nothing was written: retrying a POST may
 * create it twice.
 */
import { ApiError } from "./metricsApi";
import type { StoredDashboard } from "./dashboard";

/** The editor's save state. */
export type SaveState =
  | { kind: "idle" }
  | { kind: "saving" }
  | { kind: "saved"; dashboard: StoredDashboard }
  /**
   * Saved, but the answer could not be read. `created` says whether the request was a create,
   * whatever the page had before.
   */
  | { kind: "savedUnreadable"; created: boolean }
  | { kind: "refused"; message: string }
  | { kind: "conflict"; message: string }
  | { kind: "gone" }
  /** No answer arrived. `created` as for savedUnreadable. */
  | { kind: "unreachable"; message: string; created: boolean }
  | { kind: "failed"; status: number | undefined; message: string };

/**
 * The state a failed save leaves the editor in. `created` is whether the
 * request was a create (POST), which decides what retrying risks.
 */
export function saveFailure(e: unknown, created: boolean): SaveState {
  if (!(e instanceof ApiError)) {
    return { kind: "failed", status: undefined, message: e instanceof Error ? e.message : String(e) };
  }
  switch (e.status) {
    case 400:
      return { kind: "refused", message: e.message };
    case 409:
      return { kind: "conflict", message: e.message };
    case 404:
      return { kind: "gone" };
    case undefined:
      return { kind: "unreachable", message: e.message, created };
    default:
      return { kind: "failed", status: e.status, message: e.message };
  }
}

/**
 * The server's 400 message as a list: Go's `errors.Join` separates problems by newlines, each with
 * the prefix "invalid dashboard: ".
 */
export function problemsOf(message: string): string[] {
  return message
    .split("\n")
    .map((l) => l.replace(/^invalid dashboard:\s*/, "").trim())
    .filter((l) => l !== "");
}
