import { assignColors, formatUnit, lineColors, lineStats, shortNames, timeTicks, type LegendLine } from "./legend";
import { OVERFLOW_COLOR, seriesColor } from "./chartData";

const by = (key: string, ...values: string[]): LegendLine[] => values.map((v) => ({ metric: "m", tags: { env: "dev", [key]: v } }));

describe("shortNames", () => {
  it("shows only the tag that tells the lines apart", () => {
    expect(shortNames(by("route", "/a", "/b"))).toEqual(["/a", "/b"]);
  });

  it("names the keys when several differ, and leaves out one a line lacks", () => {
    const lines: LegendLine[] = [{ metric: "m", tags: { a: "1", b: "2" } }, { metric: "m", tags: { a: "2" } }];
    expect(shortNames(lines)).toEqual(["a:1 b:2", "2"]);
  });

  it("keeps the metric when the lines have different ones", () => {
    expect(shortNames([{ metric: "x", tags: {} }, { metric: "y", tags: {} }])).toEqual(["x", "y"]);
  });

  it("names a lone line by its query or its tags, and leaves it blank with neither", () => {
    expect(shortNames([{ metric: "m", tags: {}, name: "logs" }])).toEqual(["logs"]);
    expect(shortNames([{ metric: "m", tags: {} }])).toEqual([""]);
    expect(shortNames([{ metric: "m", tags: { host: "a" } }])).toEqual(["a"]);
  });

  it("says which tag a line lacks", () => {
    expect(shortNames([{ metric: "m", tags: {} }, ...by("svc", "api")])).toEqual(["(no env, svc)", "env:dev svc:api"]);
    expect(shortNames([{ metric: "m", tags: {} }, { metric: "m", tags: { svc: "api" } }])).toEqual(["(no svc)", "api"]);
  });

  it("falls back to full labels when two short names would be equal", () => {
    const same = [{ metric: "m", tags: { r: "a" } }, { metric: "m", tags: { r: "a" } }];
    expect(shortNames(same)).toEqual(["m{r:a}", "m{r:a}"]);
    const collide: LegendLine[] = [{ metric: "m", tags: { a: "1" } }, { metric: "m", tags: { b: "1" } }];
    expect(shortNames(collide)).toEqual(["m{a:1}", "m{b:1}"]);
  });

  it("shows an empty tag value as something", () => {
    expect(shortNames(by("route", "", "/b"))).toEqual(["(empty)", "/b"]);
  });
});

describe("colours", () => {
  it("gives a tag value the same colour in every chart, whatever its position", () => {
    const first = by("route", "/a", "/b", "/c");
    const second = by("route", "/c", "/a");
    const map = assignColors([first, second]);
    expect(lineColors(first, map)).toEqual([0, 1, 2].map(seriesColor));
    expect(lineColors(second, map)).toEqual([2, 0].map(seriesColor));
  });

  it("goes by position when the dashboard's colours would draw two lines alike", () => {
    const many = by("route", ..."abcdefghij");
    const last = by("route", "i", "j");
    const map = assignColors([many, last]);
    expect(lineColors(last, map)).toEqual([seriesColor(0), seriesColor(1)]);
  });

  it("gives a status its own colour, and not when two lines would share it", () => {
    const [ok, bad] = lineColors(by("status_class", "2xx", "5xx"));
    expect(ok).toBe("var(--color-ok)");
    expect(bad).toBe("var(--color-bad)");
    expect(lineColors(by("status", "500", "503"))).toEqual([seriesColor(0), seriesColor(1)]);
    expect(lineColors(by("route", "500", "/a"))[0]).toBe(seriesColor(0));
  });

  it("greys the line without the tag and keeps the others' colours", () => {
    const all: LegendLine[] = [{ metric: "m", tags: {} }, { metric: "m", tags: { svc: "api" } }, { metric: "m", tags: { svc: "db" } }];
    expect(lineColors(all, assignColors([all]))).toEqual([OVERFLOW_COLOR, seriesColor(0), seriesColor(1)]);
  });

  it("draws a query named after a status in its colour", () => {
    expect(lineColors([{ metric: "a / b", tags: {}, name: "5xx" }])).toEqual(["var(--color-bad)"]);
  });

  it("uses positions for lines with several tags", () => {
    const lines = [{ metric: "m", tags: { a: "1", b: "1" } }, { metric: "m", tags: { a: "2", b: "2" } }];
    expect(lineColors(lines, assignColors([lines]))).toEqual([seriesColor(0), seriesColor(1)]);
  });
});

describe("lineStats", () => {
  it("skips gaps, and says nothing about a line with no value", () => {
    expect(lineStats([null, 1, null, 5, 3, null])).toEqual({ avg: 3, max: 5, last: 3 });
    expect(lineStats([null, undefined])).toEqual({ avg: null, max: null, last: null });
    expect(lineStats([-4, -2]).max).toBe(-2);
  });
});

describe("formatUnit", () => {
  it.each([
    [265.12, "ms", "265.1 ms"],
    [1140, "ms", "1.14 s"],
    [0.25, "s", "250 ms"],
    [0, "s", "0 s"],
    [90, "seconds", "90 s"],
    [7200, "s", "2 h"],
    [296031, "bytes", "296 kB"],
    [12, "bytes", "12 B"],
    [16.1, "%", "16.1%"],
    [29.2, "req/s", "29.2/s"],
    [3, "jobs", "3"],
    [3, undefined, "3"],
    [null, "ms", "—"],
  ])("%s %s is %s", (v, unit, want) => expect(formatUnit(v, unit)).toBe(want));
});

describe("timeTicks", () => {
  const at = (h: number, m = 0, s = 0) => new Date(2026, 11, 26, h, m, s).getTime() / 1000;
  it("shows the time, the date at midnight, and seconds only when ticks are that close", () => {
    expect(timeTicks([at(0), at(13, 5)], 300)).toEqual([expect.stringMatching(/26/), expect.stringMatching(/05/)]);
    expect(timeTicks([at(13, 5, 7)], 300)[0]).not.toMatch(/07/);
    expect(timeTicks([at(13, 5, 7)], 1)[0]).toMatch(/07/);
    expect(timeTicks([at(13)], 86_400)[0]).toMatch(/26/);
  });
});
