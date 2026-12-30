/**
 * Colours for code that cannot use a class: inline styles take the `var(...)` string as it is, and
 * canvas code passes it through {@link resolveColor}. The values are in index.css and nowhere else.
 */

/** Tints a colour: `alpha` of it (0..1), the rest transparent. */
export function tint(color: string, alpha: number): string {
  return `color-mix(in srgb, ${color} ${Math.round(alpha * 100)}%, transparent)`;
}

/**
 * The colour with its CSS variables resolved. A canvas ignores a colour that has one, and would
 * keep the colour before it.
 */
export function resolveColor(color: string): string {
  const root = getComputedStyle(document.documentElement);
  return color.replace(/var\((--[\w-]+)\)/g, (whole, name: string) => root.getPropertyValue(name).trim() || whole);
}
