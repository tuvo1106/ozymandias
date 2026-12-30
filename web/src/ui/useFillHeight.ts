import { useEffect, useState } from "react";

/**
 * The height that takes an element to the bottom of the window, less `below`. It takes the element,
 * not a ref, so that a box that appears later is measured, and watches every ancestor, because the
 * body does not shrink when a banner above the list goes away.
 */
export function useFillHeight(el: HTMLElement | null, below: number, min = 240): number {
  const [height, setHeight] = useState(min);
  useEffect(() => {
    if (!el) return;
    const measure = () =>
      setHeight(Math.max(min, Math.floor(window.innerHeight - (el.getBoundingClientRect().top + window.scrollY) - below)));
    measure();
    window.addEventListener("resize", measure);
    const ro = new ResizeObserver(measure);
    for (let p = el.parentElement; p; p = p.parentElement) ro.observe(p);
    return () => {
      window.removeEventListener("resize", measure);
      ro.disconnect();
    };
  }, [el, below, min]);
  return height;
}
