/**
 * Recognising a promise, whoever made it.
 *
 * @module
 */

/** Whether `value` can be awaited. False if its `then` throws when read. */
export function isThenable(value: unknown): value is PromiseLike<unknown> {
  try {
    return (
      value !== null &&
      (typeof value === "object" || typeof value === "function") &&
      typeof (value as { then?: unknown }).then === "function"
    );
  } catch {
    return false;
  }
}
