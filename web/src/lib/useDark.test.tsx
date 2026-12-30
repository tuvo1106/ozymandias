import { act, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useDark } from "./useDark";

afterEach(() => vi.unstubAllGlobals());

function Probe() {
  return <p>{useDark() ? "dark" : "light"}</p>;
}

it("follows a theme that changes while the page is open", () => {
  let matches = false;
  const listeners = new Set<() => void>();
  vi.stubGlobal("matchMedia", () => ({
    get matches() {
      return matches;
    },
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }));
  const { unmount } = render(<Probe />);
  expect(screen.getByText("light")).toBeTruthy();
  act(() => {
    matches = true;
    listeners.forEach((f) => f());
  });
  expect(screen.getByText("dark")).toBeTruthy();
  unmount();
  expect(listeners.size).toBe(0);
});
