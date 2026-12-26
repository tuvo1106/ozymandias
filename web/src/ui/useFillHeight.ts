import { useEffect, useState } from "react";

/**
 * The height that takes an element down to the bottom of the window, less
 * `below` for what follows it. For virtual lists, which need a number: a fixed
 * one leaves half of a tall screen empty.
 *
 * Takes the element, not a ref, so that a list that starts empty is measured
 * when its box appears. Watches every ancestor because the body is at least as
 * tall as the window: a banner that goes away above the list changes the
 * page's own box and not the body's.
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
