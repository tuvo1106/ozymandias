/**
 * The public integration protocol. An integration uses only the public tracer API, so a third
 * party's can do whatever a built-in one can.
 *
 * @module
 */

/** A patch for one library or framework seam. */
export interface Integration {
  /** Unique name; `init({integrations: [name]})` selects it. */
  readonly name: string;
  /** Whether the target is present and patchable. Must not throw. */
  isAvailable(): boolean;
  /** Installs the instrumentation. Idempotent. */
  patch(): void;
  /** Removes it, restoring the original behaviour. */
  unpatch(): void;
}
