import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { routes } from "../../app/routes";

vi.mock("../../charts/TimeseriesChart", () => ({
  TimeseriesChart: ({ labels, unit }: { labels: string[]; unit?: string }) => <p>{`chart of ${labels.join(", ")} in ${unit ?? "numbers"}`}</p>,
}));

const none = { requests_per_sec: 0, bytes_per_sec: 0, spans_per_sec: 0, log_bytes_per_day: 0, max_series_per_metric: 0, max_active_series: 0 };
const KEYS = [
  { id: 1, name: "old", created_at: "2026-11-01T00:00:00Z", last_used_at: "2026-11-02T00:00:00Z", revoked_at: "2026-11-03T00:00:00Z" },
  {
    id: 2, name: "shop", created_at: "2026-11-01T00:00:00Z", last_used_at: "2026-12-26T00:00:00Z", revoked_at: null,
    effective_limits: { ...none, requests_per_sec: 50, log_bytes_per_day: 5_000_000, max_active_series: 100 },
    position: { log_bytes_today: 4_200_000, active_series: 100 },
  },
  { id: 3, name: "agent", created_at: "2026-11-01T00:00:00Z", last_used_at: null, revoked_at: null, effective_limits: none, position: { log_bytes_today: null, active_series: null } },
];
const USAGE: Record<string, Record<string, number[]>> = {
  requests: { "1": [4], "2": [10, 5], "3": [0] },
  bytes: { "2": [1_500_000, 500_000] },
  spans: {},
  log_bytes: {},
  refused: { "2": [3], "3": [0] },
  invalid: { "2": [7] },
};

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

function serve(keys: () => Response, session: () => Response = () => json({ enabled: true, authenticated: true }), query?: () => Response | Promise<Response>) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/v1/auth/session") return session();
      if (url === "/api/v1/keys") return keys();
      if (url === "/api/v1/query") {
        if (query) return query();
        const q = (JSON.parse(String(init?.body)) as { q: string }).q;
        const id = /key\.(\w+)\{/.exec(q)![1]!;
        const series = Object.entries(USAGE[id]!).map(([key_id, vs]) => ({ metric: "m", tags: { key_id }, points: vs.map((v, i) => [i * 1000, v]) }));
        return json({ status: "ok", query: q, from: 0, to: 60, interval: 10, series, warnings: [] });
      }
      return json({ status: "error", error: "no" }, 404);
    }),
  );
  render(<RouterProvider router={createMemoryRouter(routes, { initialEntries: ["/keys"] })} />);
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const row = async (name: string) => {
  const cell = await screen.findByRole("cell", { name: new RegExp(`^${name} #`) });
  return within(cell.closest("tr")!).getAllByRole("cell").map((c) => c.textContent);
};

describe("KeysPage", () => {
  it("shows what each key sent, live keys first", async () => {
    serve(() => json({ keys: KEYS }));
    await waitFor(async () => expect((await row("shop"))[2]).toBe("15"));
    expect((await row("shop")).slice(2, 8)).toEqual(["15", "2 MB", "—", "—", "3", "7"]);
    expect((await row("agent")).slice(1, 8)).toEqual(["Never", "0", "—", "—", "—", "0", "—"]);
    expect((await row("old"))[1]).toMatch(/^Revoked /);
    expect(screen.getAllByRole("row").map((r) => r.textContent?.split(" #")[0])).toEqual([expect.stringMatching(/^Key/), "agent", "shop", "old"]);
  });

  it("shows how full a limit is, and warns by colour as it fills", async () => {
    serve(() => json({ keys: KEYS }));
    const [, , , , , , , , limits] = await row("shop");
    expect(limits).toBe("4.2 MB of 5 MB logs today100 of 100 active series50 requests/s");
    expect(screen.getByText(/logs today/).className).toContain("text-warn");
    expect(screen.getByText(/active series/).className).toContain("text-bad");
    expect((await row("agent"))[8]).toBe("None");
  });

  it("charts the chosen measure under the keys' names", async () => {
    serve(() => json({ keys: KEYS }));
    expect(await screen.findByText("chart of old, shop, agent in numbers")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Data" }));
    expect(screen.getByText("chart of shop in bytes")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Spans" }));
    expect(screen.getByText("No usage was recorded in this window.")).toBeInTheDocument();
  });

  it("says that auth is off, rather than that there are no keys, and stays out of the navigation", async () => {
    serve(() => json({ status: "error", error: "not found" }, 404), () => json({}, 404));
    expect(await screen.findByText(/has auth off/)).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "API keys" })).toBeNull();
  });

  it("is in the navigation when auth is on", async () => {
    serve(() => json({ keys: [] }));
    expect(await screen.findByRole("link", { name: "API keys" })).toBeInTheDocument();
    expect(await screen.findByText(/No keys yet/)).toBeInTheDocument();
  });

  it("reports a failure to list the keys", async () => {
    serve(() => json({ status: "error", error: "disk on fire" }, 500));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not list the keys: disk on fire");
  });

  it("keeps the keys when only the usage fails", async () => {
    serve(() => json({ keys: KEYS }), undefined, () => json({ status: "error", error: "too slow" }, 503));
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not read the usage: too slow");
    expect((await row("shop"))[2]).toBe("?");
    expect(screen.getByText("This could not be read.")).toBeInTheDocument();
  });

  it("does not say that nothing was recorded while it is still asking", async () => {
    serve(() => json({ keys: KEYS }), undefined, () => new Promise<Response>(() => {}));
    expect((await row("shop")).slice(2, 8)).toEqual(["…", "…", "…", "…", "…", "…"]);
  });
});
