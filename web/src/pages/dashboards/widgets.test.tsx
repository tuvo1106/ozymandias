import { render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { DashboardQuery, Widget } from "../../lib/dashboard";
import type { BatchResult } from "../../lib/dashboardsApi";
import { DashboardGrid } from "./DashboardGrid";
import { QueryValueWidget, TableWidget, TimeseriesWidget, ToplistWidget } from "./widgets";

// Both chart wrappers, because uPlot calls matchMedia when its module loads
// and jsdom has none. They are exercised in the browser; what these tests are
// about is which widget draws what.
vi.mock("../../charts/TimeseriesChart", () => ({
  TimeseriesChart: ({ labels }: { labels: string[] }) => <div data-testid="chart">{labels.join(" | ")}</div>,
}));

vi.mock("../../charts/HeatmapChart", () => ({
  HeatmapChart: () => <div data-testid="heatmap" />,
}));

const ok = (index: number, series: BatchResult["series"], query = "sum:x{*}"): BatchResult => ({
  index,
  status: "ok",
  query,
  interval: 60,
  series,
  warnings: [],
});

const failed = (index: number, error: string): BatchResult => ({
  index,
  status: "error",
  query: "bad",
  interval: 0,
  series: [],
  warnings: [],
  code: 400,
  error,
});

const line = (tags: Record<string, string>, values: number[]) => ({
  metric: "x",
  tags,
  points: values.map((v, i) => [1_790_000_000_000 + i * 60_000, v] as [number, number | null]),
});

const widget = (over: Partial<Widget> = {}): Widget => ({
  id: "w",
  type: "timeseries",
  title: "W",
  layout: { x: 0, y: 0, w: 6, h: 3 },
  queries: [{ q: "sum:x{*}" }],
  ...over,
});

describe("a widget that has not heard back", () => {
  it.each([
    ["timeseries", TimeseriesWidget],
    ["query_value", QueryValueWidget],
    ["toplist", ToplistWidget],
    ["table", TableWidget],
  ])("says nothing rather than No data (%s)", (type, Renderer) => {
    render(<Renderer widget={widget({ type: type as Widget["type"], queries: [{ q: "sum:x{*}", reducer: "last" }] })} results={[undefined]} />);
    expect(screen.queryByText("No data")).not.toBeInTheDocument();
  });

  it("says No data once an answer with no series arrives", () => {
    render(<TimeseriesWidget widget={widget()} results={[ok(0, [])]} />);
    expect(screen.getByText("No data")).toBeInTheDocument();
  });

  it.each([
    ["timeseries", TimeseriesWidget],
    ["query_value", QueryValueWidget],
    ["toplist", ToplistWidget],
    ["table", TableWidget],
  ] as const)("says there is no query yet on a %s whose queries are all blank", (type, Widget) => {
    render(<Widget widget={widget({ type, queries: [{ q: "  " }, { q: "" }] })} results={[undefined, undefined]} />);
    expect(screen.getByText("No query yet")).toBeInTheDocument();
    expect(screen.queryByText("No data")).not.toBeInTheDocument();
  });

  it("says nothing about a blank query when another one asked", () => {
    render(<TimeseriesWidget widget={widget({ queries: [{ q: "" }, { q: "sum:x{*}" }] })} results={[undefined, ok(1, [])]} />);
    expect(screen.getByText("No data")).toBeInTheDocument();
    expect(screen.queryByText("No query yet")).not.toBeInTheDocument();
  });
});

describe("a widget with one refused query", () => {
  it("still draws the query that answered", () => {
    const w = widget({ queries: [{ q: "sum:x{*}" }, { q: "bad" }] });
    render(<TimeseriesWidget widget={w} results={[ok(0, [line({}, [1, 2])]), failed(1, "unknown aggregator")]} />);
    expect(screen.getByTestId("chart")).toBeInTheDocument();
    expect(screen.getByText("unknown aggregator")).toBeInTheDocument();
  });

  it("does not also say No data, which would read as a second problem", () => {
    render(<TimeseriesWidget widget={widget({ queries: [{ q: "bad" }] })} results={[failed(0, "unknown aggregator")]} />);
    expect(screen.getByText("unknown aggregator")).toBeInTheDocument();
    expect(screen.queryByText("No data")).not.toBeInTheDocument();
  });
});

describe("reducers", () => {
  it("reduces each toplist row by its own query's reducer", () => {
    const w = widget({
      type: "toplist",
      queries: [
        { q: "sum:a{*} by {r}", reducer: "max" },
        { q: "sum:b{*} by {r}", reducer: "sum" },
      ],
    });
    const { container } = render(<ToplistWidget widget={w} results={[ok(0, [line({ r: "a" }, [1, 9])]), ok(1, [line({ r: "b" }, [1, 9])])]} />);
    const rows = [...container.querySelectorAll("ol > li")].map((li) => li.textContent);
    expect(rows).toEqual(["b10", "a9"]);
  });

  it("reduces a query_value by the reducer of the query the line came from", () => {
    const w = widget({
      type: "query_value",
      queries: [
        { q: "bad", reducer: "last" },
        { q: "sum:b{*}", reducer: "sum" },
      ],
    });
    render(<QueryValueWidget widget={w} results={[failed(0, "nope"), ok(1, [line({}, [1, 2, 3])])]} />);
    expect(screen.getByText("6")).toBeInTheDocument();
  });

  // React renders both rows either way, and only complains to the console.
  it("gives two rows for the same group two different keys", () => {
    const complain = vi.spyOn(console, "error").mockImplementation(() => {});
    const w = widget({
      type: "toplist",
      queries: [
        { q: "sum:a{*} by {r}", reducer: "last" },
        { q: "sum:b{*} by {r}", reducer: "last" },
      ],
    });
    const { container } = render(<ToplistWidget widget={w} results={[ok(0, [line({ r: "same" }, [1])]), ok(1, [line({ r: "same" }, [2])])]} />);
    expect(container.querySelectorAll("ol > li")).toHaveLength(2);
    expect(complain.mock.calls.flat().join(" ")).not.toMatch(/same key/i);
    complain.mockRestore();
  });
});

describe("a precision toFixed would throw on", () => {
  it.each([101, -1, 2.5])("draws %s as if it were absent", (precision) => {
    const results = [ok(0, [line({}, [1, 2, 1234.5678])])];
    const q = [{ q: "sum:x{*}", reducer: "last" as const }];
    const shown = (w: Widget) => {
      const { container, unmount } = render(<QueryValueWidget widget={w} results={results} />);
      const text = container.querySelector(".tabular-nums")?.textContent;
      unmount();
      return text;
    };
    const automatic = shown(widget({ type: "query_value", queries: q }));
    expect(automatic).toMatch(/\d/);
    expect(shown(widget({ type: "query_value", queries: q, precision }))).toBe(automatic);
  });
});

describe("a reducer this build does not know", () => {
  it("draws a dash rather than taking the page down", () => {
    const w = widget({
      type: "query_value",
      queries: [{ q: "sum:x{*}", reducer: "median" as DashboardQuery["reducer"] }],
      precision: 2,
    });
    render(<QueryValueWidget widget={w} results={[ok(0, [line({}, [1, 2, 3])])]} />);
    expect(screen.getByText("—")).toBeInTheDocument();
    expect(screen.getByText(/cannot apply a "median" reducer/)).toBeInTheDocument();
  });

  it("does not also say No data when nothing could be reduced", () => {
    const w = widget({
      type: "toplist",
      queries: [{ q: "sum:a{*} by {r}", reducer: "median" as DashboardQuery["reducer"] }],
    });
    render(<ToplistWidget widget={w} results={[ok(0, [line({ r: "a" }, [5])])]} />);
    expect(screen.getByText(/cannot apply a "median" reducer/)).toBeInTheDocument();
    expect(screen.queryByText("No data")).not.toBeInTheDocument();
  });

  it("does not claim a table's query was left out when its column is still there", () => {
    const w = widget({
      type: "table",
      queries: [
        { q: "sum:a{*} by {r}", reducer: "median" as DashboardQuery["reducer"] },
        { q: "sum:b{*} by {r}", reducer: "sum" },
      ],
    });
    render(<TableWidget widget={w} results={[ok(0, [line({ r: "a" }, [5])]), ok(1, [line({ r: "a" }, [1, 2])])]} />);
    expect(screen.getAllByRole("columnheader")).toHaveLength(3);
    expect(screen.getByText(/nothing is shown for that query/)).toBeInTheDocument();
  });

  it("colours a table's cells by its conditional formats, first match wins", () => {
    const w = widget({
      type: "table",
      queries: [{ q: "sum:a{*} by {r}", reducer: "last" }],
      conditional_formats: [
        { op: ">", value: 10, color: "red" },
        { op: ">", value: 1, color: "yellow" },
        { op: ">", value: 0, color: "chartreuse" },
      ],
    });
    render(
      <TableWidget
        widget={w}
        results={[ok(0, [line({ r: "hot" }, [50]), line({ r: "warm" }, [5]), line({ r: "odd" }, [0.5]), line({ r: "cold" }, [0])])]}
      />,
    );
    const cell = (group: string) => within(screen.getByRole("row", { name: new RegExp(group) })).getByRole("cell");
    expect(cell("hot").className).toMatch(/text-bad/);
    expect(cell("warm").className).toMatch(/text-warn/);
    expect(cell("odd")).toHaveTextContent("0.5");
    expect(cell("odd").className).not.toMatch(/text-(red|amber|emerald|sky)/);
    expect(cell("cold").className).not.toMatch(/text-(red|amber)/);
  });

  it("says so rather than quietly shortening a toplist", () => {
    const w = widget({
      type: "toplist",
      queries: [
        { q: "sum:a{*} by {r}", reducer: "median" as DashboardQuery["reducer"] },
        { q: "sum:b{*} by {r}", reducer: "sum" },
      ],
    });
    const { container } = render(<ToplistWidget widget={w} results={[ok(0, [line({ r: "a" }, [5])]), ok(1, [line({ r: "b" }, [1, 2])])]} />);
    expect([...container.querySelectorAll("ol > li")].map((li) => li.textContent)).toEqual(["b3"]);
    expect(screen.getByText(/cannot apply a "median" reducer/)).toBeInTheDocument();
  });
});

describe("a widget type this build does not know", () => {
  it("says so in its own frame and leaves its neighbours alone", () => {
    const widgets = [
      widget({ id: "known", title: "Known" }),
      { ...widget({ id: "future", title: "Future" }), type: "flamegraph" as Widget["type"] },
    ];
    render(
      <DashboardGrid
        widgets={widgets}
        byWidget={new Map([["known", new Map([[0, { asked: widgets[0]!.queries![0]!.q.trim(), result: ok(0, [line({}, [1, 2])]) }]])]])}
        sketches={new Map()}
        syncKey="k"
      />,
    );
    expect(within(screen.getByRole("region", { name: "Future" })).getByText(/cannot draw a "flamegraph" widget/)).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Known" })).getByTestId("chart")).toBeInTheDocument();
  });
});

it("labels a toplist's only row even when nothing tells it apart", () => {
  const q = [{ q: "sum:x{*}", reducer: "last" as const }];
  const { container } = render(<ToplistWidget widget={widget({ type: "toplist", queries: q })} results={[ok(0, [line({}, [3])])]} />);
  expect(container.querySelector("ol > li")?.textContent).toBe("x{*}3");
});
