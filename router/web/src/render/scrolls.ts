// Code, a table or the look at a text can be wider than its place, and then scrolls in it. Chrome makes such a thing a
// stop of the keyboard by itself and Safari does not, and neither says what it is: here it gets a stop and a name while
// it has more than it shows. It is asked after the browser has measured, so a long conversation is not laid out for it.

const names = new WeakMap<Element, string>();

const sizes =
  typeof ResizeObserver === "undefined"
    ? null
    : new ResizeObserver((entries) => {
        for (const { target: el } of entries) {
          const more = el.scrollWidth > el.clientWidth + 1 || el.scrollHeight > el.clientHeight + 1;
          if (more === el.hasAttribute("tabindex")) continue;
          if (!more) for (const name of ["tabindex", "role", "aria-label"]) el.removeAttribute(name);
          else for (const [name, value] of Object.entries({ tabindex: "0", role: "group", "aria-label": names.get(el) ?? "" })) el.setAttribute(name, value);
        }
      });

/** The `ref` of what may scroll in its place, by its name. Made once for each name, outside the component. */
export function scrolls(name: string): (el: HTMLElement | null) => (() => void) | undefined {
  return (el) => {
    if (!el || !sizes) return undefined;
    names.set(el, name);
    sizes.observe(el);
    return () => sizes.unobserve(el);
  };
}
