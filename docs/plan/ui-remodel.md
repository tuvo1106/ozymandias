# UI remodel

Between M7 and M8. Restyles the whole UI to one design, "Dense": compact, dark or light, a lot of data on one
screen. The owner picked it from three mockups on 2026-12-26 and asked for one consistent colour scheme.
It changes how pages look and how charts are labelled. It adds no page and changes no API.

## 1. What is wrong today

Measured on the four shipped dashboards at 1440 × 900, and by counting the classes in `web/src`:

- **Colour has no single source.** 113 different palette classes, 4 separate maps from a status to a colour, and about
  25 hard-coded hex values. "OK" is `green` on the monitor pages and `emerald` on the dashboards. An error is a
  different red in the flame graph, the waterfall and the trace list. Red is also the eighth chart colour.
- **Legends cost more than they give.** Each entry is a whole query (`http.request.count{route:/api/items}`), and the
  legend takes up to half of a widget, so some charts are a strip a few pixels tall.
- **The same warning on every widget.** An unset variable prints an orange line on each chart.
- **Space.** Notes and half-empty widgets push the data below the fold.

## 2. Colour

One file, `web/src/index.css`, defines every colour as a CSS variable with a light and a dark value, exposed to Tailwind
as a theme. Canvas code reads the same variables through one helper. Components name a **role**, never a colour.

| Role | Dark | Light | Used for |
|---|---|---|---|
| `bg` | `#15171c` | `#f5f6f8` | behind everything |
| `panel` | `#1d2026` | `#ffffff` | widgets, tables, toolbars |
| `raised` | `#272b33` | `#eceef2` | hover, selection, popovers |
| `line` | `#2f343d` | `#dcdfe5` | borders and dividers |
| `text` / `dim` / `mute` | `#e6e8ec` / `#b3b9c4` / `#969eac` | `#16181d` / `#454b56` / `#626977` | main, secondary and label text |
| `accent` | `#a78bfa` | `#6340c8` | links, focus, the current page, the main action |
| `ok` | `#3fb68b` | `#0f7a55` | OK |
| `warn` | `#e0a63a` | `#8a5a00` | WARN, `warn` logs |
| `bad` | `#ef6f6c` | `#c2322e` | ALERT, errors, `error` logs, 5xx |
| `info` | `#5b9df0` | `#1f66c1` | `info` logs |
| `nodata` | `#969eac` | `#626977` | NO_DATA, `debug` logs |

Rules:

1. **A colour means one thing.** The status roles say how something is doing and nothing else. `accent` marks what can be
   acted on and never carries data.
2. **Chart colours are separate.** Series keep the existing colour-blind-checked palette in its fixed order. Its red leaves,
   because red means bad: seven colours, then grey.
3. **A series that is a status takes the status colour**: `status:5xx`, a verdict, a log level.
4. **The same tag value has the same colour in every chart of a dashboard**, so `/api/orders` does not change colour from
   one chart to the next.
5. **Colour is never the only sign.** A status also has a word or a shape.
6. Text is at least 4.5:1 against every surface it is used on. A unit test computes it from the variables.

A lint rule rejects palette classes (`text-zinc-500`) and hex values in `web/src` outside the colour file (ADR-0068's
template: enforce, do not instruct).

## 3. Layout

- **Navigation**: a 196 px sidebar with an icon and a label for each section.
- **Page bar**: title, filters, time range and actions in one row. A description or a provisioning note goes behind an
  info button.
- **Type**: 13 px body, 12 px labels, 26 px for the number in a single-value widget. Tabular figures wherever numbers line up.
- **Spacing**: 8 px between widgets, 12 px inside them, 4 px corners.
- **Narrow windows**: the grid stacks into one column and wide tables scroll in their own box.

## 4. Widgets

- **Legend**: only the tag values that differ (`/api/items`), with avg, max and now for each. The full query is in the
  tooltip and to a screen reader. A small widget shows names only.
- **Axes** use the metric's unit (`1.2 s`, `340 MB`) and round steps.
- **Single value**: with a sparkline of the same query.
- **An unset variable** is said once, by its filter reading "All". Warnings that concern one widget stay on that widget.
- **Monitor alerts** that overlap the window are shaded on the charts when monitor events are on, as today.
- A widget says "No data" as today; the reason for it (ADR-0017) does not change.

## 5. Order of work

One pull request each. The browser test of every shipped dashboard (`make e2e`) passes after each one.

1. **Colour and shell**: the variables, the lint rule, the sidebar and page bar, the shared buttons, inputs, tables and status labels, on every page.
2. **Dashboards**: widget frame, legends, units, single values, warnings; the shipped dashboards re-laid out. A tile and a
   monitor for a store that was set aside (`ozy.store.quarantined`, `ozy.tsdb.blocks_quarantined`), which nothing shipped watches.
3. **Explorer and logs.**
4. **APM and monitors.**

## 6. Not in scope

New pages (Infrastructure is not built, and its entry, which still says M3, leaves the navigation), new widget types, drag-to-zoom, a theme switch (the UI
follows the system setting, as today), and a component library.

## 7. Acceptance

- [ ] No palette class and no hex value outside the colour file; the lint rule fails on one.
- [ ] Every status is the same colour on the dashboards, monitors, logs and APM pages, from one map.
- [ ] Text contrast is at least 4.5:1 in both themes, by test.
- [ ] In each shipped dashboard, every chart's plot area is at least half the height of its widget, by browser test.
- [ ] No legend entry of a shipped dashboard repeats the metric name when all its series share it.
- [ ] Every main page has before and after screenshots in both themes in `docs/ui.md`.
- [ ] `make e2e` and `make web-check` pass.
