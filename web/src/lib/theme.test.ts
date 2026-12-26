/**
 * Checks the colours in index.css by reading the file: contrast of every text
 * role on every surface, in both themes.
 */
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { DIM_ALPHA, serviceColor } from "./flame";

const css = readFileSync(resolve(process.cwd(), "src/index.css"), "utf8");
const vars = (block: string) => Object.fromEntries([...block.matchAll(/--color-([\w-]+):\s*(#[0-9a-f]{6});/g)].map((m) => [m[1]!, m[2]!]));
const [lightCss, darkCss] = css.split("@media (prefers-color-scheme: dark)") as [string, string];
const light = vars(lightCss);
const themes: Record<string, Record<string, string>> = { light, dark: { ...light, ...vars(darkCss) } };

type Rgb = [number, number, number];
const rgb = (hex: string) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16)) as Rgb;
const over = (top: Rgb, under: Rgb, alpha: number) => top.map((c, i) => c * alpha + under[i]! * (1 - alpha)) as Rgb;
function luminance(c: Rgb): number {
  const [r, g, b] = c.map((v) => (v / 255 <= 0.04045 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)) as Rgb;
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
function contrast(a: Rgb, b: Rgb): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number];
  return (hi + 0.05) / (lo + 0.05);
}
function hsl(h: number, s: number, l: number): Rgb {
  const f = (n: number) => {
    const k = (n + h / 30) % 12;
    return 255 * (l - s * Math.min(l, 1 - l) * Math.max(-1, Math.min(k - 3, 9 - k, 1)));
  };
  return [f(0), f(8), f(4)];
}

describe.each(Object.entries(themes))("the %s theme", (_name, t) => {
  const c = (role: string) => rgb(t[role]!);
  const statuses = ["ok", "warn", "bad", "info", "critical", "nodata"];

  it("keeps text readable on every surface", () => {
    const low: string[] = [];
    const check = (what: string, fg: Rgb, bg: Rgb) => {
      const r = contrast(fg, bg);
      if (r < 4.5) low.push(`${what} ${r.toFixed(2)}`);
    };
    for (const surface of ["page", "panel", "raised"])
      for (const role of ["ink", "dim", "mute", "accent", ...statuses]) check(`${role} on ${surface}`, c(role), c(surface));
    for (const role of ["accent", ...statuses])
      for (const surface of ["page", "panel"]) check(`${role} on its tint on ${surface}`, c(role), over(c(role), c(surface), 0.1));
    check("on-accent on accent", c("on-accent"), c("accent"));
    check("panel on bad", c("panel"), c("bad"));
    check("nav-dim on nav", c("nav-dim"), c("nav"));
    check("nav-ink on nav-on", c("nav-ink"), c("nav-on"));
    check("a label on a dimmed error", c("ink"), over(c("bad"), c("panel"), DIM_ALPHA));
    for (let i = 0; i < 300; i++) {
      const [h, s, l] = /hsl\((\d+) (\d+)% (\d+)%\)/.exec(serviceColor(`svc-${i}`))!.slice(1).map(Number) as Rgb;
      const bar = hsl(h, s / 100, l / 100);
      check(`a label on service hue ${h}`, c("on-service"), bar);
      check(`a label on dimmed service hue ${h}`, c("ink"), over(bar, c("panel"), DIM_ALPHA));
    }
    expect(low).toEqual([]);
  });

  it("gives every status its own colour, and none of them to a series", () => {
    const colours = [...statuses.filter((s) => s !== "nodata"), ...[1, 2, 3, 4, 5, 6, 7].map((n) => `series-${n}`)].map((r) => t[r]);
    expect(new Set(colours).size).toBe(colours.length);
  });
});

it("overrides every role in the dark theme except the ones that are the same in both", () => {
  const same = Object.keys(light).filter((k) => !(k in vars(darkCss)));
  expect(same.sort()).toEqual(["nav", "nav-dim", "nav-ink", "nav-on", "on-service"]);
});
