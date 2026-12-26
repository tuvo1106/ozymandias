import { describe, expect, it, vi } from "vitest";

// uPlot reads matchMedia when it loads; jsdom has none.
vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
const { buildOptions, pinnedRange } = await import("./TimeseriesChart");

const opts = (yInclude?: number[]) =>
  buildOptions(["a"], { colors: [] }, 600, 300, { current: undefined }, undefined, { current: { yInclude } }, (yInclude?.length ?? 0) > 0);

describe("buildOptions", () => {
  // Every other chart keeps uPlot's own y range; only one that asks to
  // include a value gets the widened one.
  it("overrides the y range only for a chart that includes values", () => {
    expect(opts().scales?.y).toBeUndefined();
    const range = opts([20]).scales?.y?.range as (u: unknown, min: number, max: number) => [number, number];
    expect(range(undefined, 4, 6)[1]).toBeGreaterThan(20);
  });
});

describe("pinnedRange", () => {
  it("keeps the pinned end and rounds the free one out", () => {
    const [lo, hi] = pinnedRange(4, 6, { min: 0 });
    expect(lo).toBe(0);
    expect(hi).toBeGreaterThanOrEqual(6);
    expect(pinnedRange(4, 6, { max: 100 })[1]).toBe(100);
  });

  it("is a drawable range with no values, a flat zero, or values under the pin", () => {
    for (const [min, max] of [[null, null], [0, 0], [-5, -2]] as const) {
      const [lo, hi] = pinnedRange(min, max, { min: 0 });
      expect(lo).toBe(0);
      expect(hi).toBeGreaterThan(0);
    }
  });

  it("keeps a pinned top when the data is flat at it or above it", () => {
    expect(pinnedRange(100, 100, { max: 100 })).toEqual([99, 100]);
    expect(pinnedRange(150, 150, { max: 100 })).toEqual([99, 100]);
  });
});
