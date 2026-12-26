import { expect, test, type Locator, type Page } from "@playwright/test";

/**
 * Opens every dashboard the repo ships and fails on a widget that shows an error or has nothing
 * to draw. `make e2e` seeds what an app would send (scripts/seed-dashboards.py); ozymandias's own
 * metrics come from the ozyd and agent under test.
 */

/** Widgets with nothing to show on a healthy stack, and why. */
const MAY_BE_EMPTY: Record<string, string> = {
  "Refused by reason (auth on)": "make e2e runs with auth off, so nothing is refused",
};

/** Opens a shipped dashboard by its uid. */
async function open(page: Page, uid: string) {
  const res = await page.request.get("/api/v1/dashboards");
  const { dashboards } = (await res.json()) as { dashboards: { id: number; uid: string }[] };
  const found = dashboards.find((d) => d.uid === uid);
  expect(found, `the dashboard "${uid}" is provisioned`).toBeTruthy();
  await page.goto(`/dashboards/${found?.id}`);
}

/** Why a widget does not draw what it should, or "" if it does. */
async function problem(widget: Locator): Promise<string> {
  return widget.evaluate((el) => {
    const status = [...el.querySelectorAll('[role="status"], [role="alert"]')].map((s) => s.textContent?.trim()).join("; ");
    if (status) return status;
    if (el.textContent?.includes("resolved to no filter")) return "a warning about a selector set to All";
    const canvas = el.querySelector("canvas");
    if (canvas) {
      const share = canvas.getBoundingClientRect().height / el.getBoundingClientRect().height;
      if (share < 0.5) return `the chart has ${Math.round(share * 100)}% of the widget's height`;
      // Axes and grid are grey. A line or a heatmap cell is not.
      const { data } = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height);
      for (let i = 0; i < data.length; i += 4) {
        if (data[i + 3] > 128 && Math.max(data[i], data[i + 1], data[i + 2]) - Math.min(data[i], data[i + 1], data[i + 2]) > 60) return "";
      }
      return "a chart with no line";
    }
    const title = el.getAttribute("aria-label") ?? "";
    const body = (el.textContent ?? "").replace(title, "").trim();
    // A widget that is not a chart shows numbers. One with nothing to say uses words or a dash.
    const wordsAreFine = title === "Widget" || title === "Triggered monitors";
    return wordsAreFine ? (body ? "" : "an empty box") : /\d/.test(body) ? "" : `no value: "${body}"`;
  });
}

for (const [uid, count] of [["home", 9], ["self", 22], ["service", 6], ["app-python", 13]] as const) {
  test(`every widget of the ${uid} dashboard draws something`, async ({ page }) => {
    const errors: string[] = [];
    page.on("pageerror", (e) => errors.push(e.message));
    // ozymandias's own metrics take a few flushes to arrive after a start.
    await expect(async () => {
      await open(page, uid);
      const widgets = page.locator("main section[aria-label]");
      await expect(widgets).toHaveCount(count);
      await expect(async () => {
        const broken: Record<string, string> = {};
        for (const w of await widgets.all()) {
          const name = (await w.getAttribute("aria-label")) ?? "";
          const why = name in MAY_BE_EMPTY ? "" : await problem(w);
          if (why) broken[name] = why;
        }
        expect(broken).toEqual({});
      }).toPass({ timeout: 8_000 });
    }).toPass({ timeout: 60_000 });
    expect(errors).toEqual([]);
  });
}
