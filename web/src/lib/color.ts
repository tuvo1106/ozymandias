/**
 * Colours for code that cannot use a class: inline styles take the `var(...)`
 * string as it is, and canvas code passes it through {@link resolveColor}.
 * The values are in index.css and nowhere else.
 */

/** Tints a colour: `alpha` of it (0..1), the rest transparent. */
export function tint(color: string, alpha: number): string {
  return `color-mix(in srgb, ${color} ${Math.round(alpha * 100)}%, transparent)`;
}

/**
 * The colour with its variables replaced by their values in the current theme.
 * A canvas does not know CSS variables and ignores a colour that has one, so
 * it would draw in whatever colour came before. An unknown variable is left
 * in place (jsdom has no stylesheet).
 */
export function resolveColor(color: string): string {
  const root = getComputedStyle(document.documentElement);
  return color.replace(/var\((--[\w-]+)\)/g, (whole, name: string) => root.getPropertyValue(name).trim() || whole);
}
