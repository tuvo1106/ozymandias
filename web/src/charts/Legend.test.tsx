import { fireEvent, render, screen, within } from "@testing-library/react";
import { Legend, lineIds, type LegendProps } from "./Legend";

const props: LegendProps = {
  data: [[0, 60, 120], [1, 2, 3], [10, null, 30]],
  labels: ["m{r:a}", "m{r:b}"],
  names: ["a", "b"],
  colors: ["red", "blue"],
  unit: "ms",
  layout: "table",
  cursor: null,
  hidden: new Set(),
  onToggle: () => {},
};
const row = (name: string) => within(screen.getByRole("row", { name: new RegExp(`^${name} `) })).getAllByRole("cell").map((c) => c.textContent);

describe("Legend", () => {
  it("shows avg, max and the last value of each line, and the full label as a tooltip", () => {
    render(<Legend {...props} />);
    expect(row("a")).toEqual(["2 ms", "3 ms", "3 ms"]);
    expect(row("b")).toEqual(["20 ms", "30 ms", "30 ms"]);
    expect(screen.getByRole("button", { name: "a" })).toHaveAttribute("title", "m{r:a}");
  });

  it("shows the value under the cursor instead of the last, a dash in a gap", () => {
    render(<Legend {...props} cursor={1} />);
    expect(row("a")[2]).toBe("2 ms");
    expect(row("b")[2]).toBe("—");
    expect(screen.queryByRole("columnheader", { name: "last" })).not.toBeInTheDocument();
  });

  it("toggles a line and shows which are off, in both layouts", () => {
    const onToggle = vi.fn();
    for (const layout of ["table", "inline"] as const) {
      const { unmount } = render(<Legend {...props} layout={layout} hidden={new Set([lineIds(props.labels)[1]!])} onToggle={onToggle} />);
      expect(screen.getByRole("button", { name: "a" })).toHaveAttribute("aria-pressed", "true");
      expect(screen.getByRole("button", { name: "b" })).toHaveAttribute("aria-pressed", "false");
      fireEvent.click(screen.getByRole("button", { name: "b" }));
      expect(onToggle).toHaveBeenLastCalledWith(1);
      unmount();
    }
  });

  it("shows a lone unnamed line as numbers, with no name to repeat the title", () => {
    render(<Legend {...props} data={[[0, 60], [1, 3]]} labels={["m{*}"]} names={[""]} layout="inline" />);
    expect(screen.getAllByRole("definition").map((d) => d.textContent)).toEqual(["2 ms", "3 ms", "3 ms"]);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("identifies a line the same way when another one appears before it", () => {
    expect(lineIds(["a", "b", "c"])[2]).toBe(lineIds(["a", "c"])[1]);
    expect(new Set(lineIds(["a", "a", "b"])).size).toBe(3);
  });

  it("adds the minimum in the full layout", () => {
    render(<Legend {...props} layout="full" />);
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Series", "avg", "min", "max", "last"]);
    expect(row("b")).toEqual(["20 ms", "10 ms", "30 ms", "30 ms"]);
  });

  // Nothing was measured, which is not the same as measuring nothing.
  it("shows dashes, not zeros, for a line with no values", () => {
    render(<Legend {...props} data={[[0], [null], [null]]} layout="full" />);
    expect(row("a")).toEqual(["—", "—", "—", "—"]);
  });
});
