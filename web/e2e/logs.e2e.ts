import { expect, test, type Page } from "@playwright/test";

/** How far the log list's box ends above the bottom of the window. */
const gap = (page: Page) =>
  page.getByRole("list", { name: "Logs" }).evaluate((el) => window.innerHeight - el.getBoundingClientRect().bottom);

/**
 * The list is sized from what is above it, which only a real layout can show:
 * it has to grow when it starts empty, and again when an error above it clears.
 */
test("the log list fills the window after starting empty and after an error clears", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1300 });
  let logs: "empty" | "real" = "empty";
  let histogram: "real" | "fails" = "real";
  await page.route(/\/api\/v1\/logs\?/, (r) => (logs === "empty" ? r.fulfill({ json: { logs: [] } }) : r.continue()));
  await page.route(/\/api\/v1\/logs\/aggregate/, (r) =>
    histogram === "fails" ? r.fulfill({ status: 500, json: { error: "made to fail" } }) : r.continue(),
  );
  await page.goto("/logs?range=1h");
  await expect(page.getByText("No logs match.")).toBeVisible();

  logs = "real";
  await page.getByRole("button", { name: "Refresh" }).click();
  await expect.poll(() => gap(page)).toBeLessThan(60);

  histogram = "fails";
  await page.getByRole("button", { name: "Refresh" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  histogram = "real";
  await page.getByRole("button", { name: "Refresh" }).click();
  await expect(page.getByRole("alert")).toBeHidden();
  await expect.poll(() => gap(page)).toBeLessThan(60);
});
