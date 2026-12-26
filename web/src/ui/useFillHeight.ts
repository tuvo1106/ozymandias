import { useEffect, useState, type RefObject } from "react";

/**
 * The height that takes an element down to the bottom of the window, less
 * `below` for what follows it. For virtual lists, which need a number: a fixed
 * one leaves half of a tall screen empty. Measured again whenever the page
 * changes size, since what is above the list loads later than the list.
 */
export function useFillHeight(ref: RefObject<HTMLElement | null>, below: number, min = 240): number {
  const [height, setHeight] = useState(min);
  useEffect(() => {
    const measure = () => {
      const el = ref.current;
      if (el) setHeight(Math.max(min, Math.floor(window.innerHeight - (el.getBoundingClientRect().top + window.scrollY) - below)));
    };
    measure();
    window.addEventListener("resize", measure);
    const ro = new ResizeObserver(measure);
    ro.observe(document.body);
    return () => {
      window.removeEventListener("resize", measure);
      ro.disconnect();
    };
  }, [ref, below, min]);
  return height;
}
