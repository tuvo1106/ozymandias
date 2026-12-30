/**
 * Integration registry. Built-in and third-party integrations use the same {@link
 * registerIntegration}.
 *
 * @module
 */
import { globalState } from "../state.js";
import { fetchIntegration } from "./fetch.js";
import { httpIntegration } from "./http.js";
import { nextIntegration } from "./next.js";
import { sqliteIntegration } from "./sqlite.js";
import type { Integration } from "./types.js";
import { winstonIntegration } from "./winston.js";

export type { Integration } from "./types.js";

const BUILTIN: Integration[] = [fetchIntegration, sqliteIntegration, nextIntegration, httpIntegration, winstonIntegration];

/** Registers an integration under its `name`, replacing one of the same name. It does not patch. */
export function registerIntegration(integration: Integration): void {
  try {
    globalState().integrations.set(integration.name, integration);
  } catch {
    // Registration is best-effort.
  }
}

/** The available integrations, by name. */
export function listIntegrations(): string[] {
  const names = new Set(BUILTIN.map((i) => i.name));
  for (const n of globalState().integrations.keys()) names.add(n);
  return [...names];
}

function find(name: string): Integration | undefined {
  return globalState().integrations.get(name) ?? BUILTIN.find((i) => i.name === name);
}

/**
 * Patches the named integrations, or all, and returns those that were. An unknown name or a
 * throwing `patch()` skips that one and never reaches the caller.
 */
export function patchIntegrations(names?: string[]): string[] {
  const patched: string[] = [];
  for (const name of names ?? listIntegrations()) {
    try {
      const i = find(name);
      if (!i || !i.isAvailable()) continue;
      i.patch();
      patched.push(name);
    } catch {
      // A broken integration must not break startup or its siblings.
    }
  }
  return patched;
}

/** Unpatches the named integrations, or all. Never throws. */
export function unpatchIntegrations(names?: string[]): void {
  for (const name of names ?? listIntegrations()) {
    try {
      find(name)?.unpatch();
    } catch {
      // ignore
    }
  }
}
