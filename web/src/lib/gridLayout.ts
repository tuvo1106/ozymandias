/**
 * The arithmetic behind dragging and resizing widgets, in **cells**, never pixels: only
 * [[cellDelta]] converts. The server's rules are applied while dragging, so a drag cannot produce a
 * layout it refuses.
 *
 * A drop onto another widget pushes that one down, and never sideways or up.
 */
import { COLUMNS, type Layout, type Widget } from "./dashboard";

const clamp = (v: number, lo: number, hi: number) =>
  Math.min(Math.max(Math.round(v), lo), hi);

/** A layout forced onto the grid. x yields before the width does: the author chose the width. */
export function clampLayout(l: Layout): Layout {
  const w = clamp(l.w, 1, COLUMNS);
  return {
    x: clamp(l.x, 0, COLUMNS - w),
    y: Math.max(Math.round(l.y), 0),
    w,
    h: Math.max(Math.round(l.h), 1),
  };
}

/** A layout moved by whole cells, kept on the grid. Size never changes. */
export function moveBy(l: Layout, dx: number, dy: number): Layout {
  return clampLayout({ ...clampLayout(l), x: l.x + dx, y: l.y + dy });
}

/**
 * A layout resized from its bottom-right corner by whole cells. The top-left never moves, so a
 * resize that would cross the right edge stops at it rather than sliding the widget left.
 */
export function resizeBy(l: Layout, dw: number, dh: number): Layout {
  const base = clampLayout(l);
  return {
    ...base,
    w: clamp(base.w + dw, 1, COLUMNS - base.x),
    h: Math.max(Math.round(base.h + dh), 1),
  };
}

/** Whether two layouts share at least one cell. */
export function overlaps(a: Layout, b: Layout): boolean {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
}

/**
 * The widgets with every collision resolved by moving widgets down, `fixed` never moving. They are
 * placed in reading order, so a push cascades. They come back in their original order, which is the
 * author's.
 */
export function pushDown(widgets: readonly Widget[], fixed: string | undefined): Widget[] {
  const placed: Layout[] = [];
  const next = new Map<string, Layout>();
  const anchor = widgets.find((w) => w.id === fixed);
  if (anchor) {
    const l = clampLayout(anchor.layout);
    placed.push(l);
    next.set(anchor.id, l);
  }
  const rest = widgets
    .filter((w) => w !== anchor)
    .map((w) => ({ w, l: clampLayout(w.layout) }))
    .sort((a, b) => a.l.y - b.l.y || a.l.x - b.l.x || a.w.id.localeCompare(b.w.id));
  for (const { w, l } of rest) {
    let y = l.y;
    // Terminates: y strictly increases, and each obstacle stops it at most once.
    for (;;) {
      const hit = placed.find((p) => overlaps(p, { ...l, y }));
      if (!hit) break;
      y = hit.y + hit.h;
    }
    const moved = { ...l, y };
    placed.push(moved);
    next.set(w.id, moved);
  }
  return widgets.map((w) => {
    const l = next.get(w.id);
    if (!l) return w;
    const same = l.x === w.layout.x && l.y === w.layout.y && l.w === w.layout.w && l.h === w.layout.h;
    return same ? w : { ...w, layout: l };
  });
}

/**
 * Rounds half away from zero, or a drag up and the same drag down would differ. `+ 0` turns -0 into
 * 0.
 */
function roundHalfAway(v: number): number {
  return Math.sign(v) * Math.round(Math.abs(v)) + 0;
}

/**
 * A pointer movement in pixels as whole cells. Twelve columns have eleven gaps, so the pitch is
 * `(width + gap) / 12`.
 */
export function cellDelta(
  dxPx: number,
  dyPx: number,
  grid: { width: number; gap: number; rowHeight: number },
): { dx: number; dy: number } {
  const colPitch = (grid.width + grid.gap) / COLUMNS;
  const rowPitch = grid.rowHeight + grid.gap;
  // Width 0 (not laid out yet) would divide into an Infinity.
  const dx = colPitch > 0 ? roundHalfAway(dxPx / colPitch) : 0;
  const dy = rowPitch > 0 ? roundHalfAway(dyPx / rowPitch) : 0;
  return { dx, dy };
}

/** Where a new widget goes: the left edge, below everything else. */
export function newWidgetLayout(widgets: readonly Widget[], w: number, h: number): Layout {
  const bottom = widgets.reduce((b, x) => Math.max(b, clampLayout(x.layout).y + clampLayout(x.layout).h), 0);
  return clampLayout({ x: 0, y: bottom, w, h });
}
