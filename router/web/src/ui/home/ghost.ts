import { useCallback, useLayoutEffect, useRef, type RefCallback } from "react";
import { lessMotion, motionMs } from "../motion.ts";

/**
 * The ref of a part that goes at once, while others take its place: a copy of it fades out where it stood, under them.
 * The copy says nothing, takes no tap, and has no name that somebody could look for.
 */
export function useGhost<T extends HTMLElement>(): RefCallback<T> {
  const node = useRef<T>(null);
  const place = useRef({ top: "0px", height: "0px" });
  // Where it stands, before anything is put over it.
  useLayoutEffect(() => {
    const el = node.current;
    let top = 0;
    for (let n: Element | null = el; n instanceof HTMLElement && !n.hasAttribute("data-ghosts"); n = n.offsetParent) top += n.offsetTop;
    if (el) place.current = { top: `${top}px`, height: `${el.offsetHeight}px` };
  });
  return useCallback((el: T | null) => {
    node.current = el;
    if (!el) return;
    return () => {
      const room = el.closest("[data-ghosts]");
      if (!room || lessMotion() || typeof el.animate !== "function") return;
      const ghost = el.cloneNode(true) as HTMLElement;
      for (const part of [ghost, ...ghost.querySelectorAll("*")]) for (const name of ["id", "data-slot", "tabindex"]) part.removeAttribute(name);
      ghost.inert = true;
      ghost.setAttribute("aria-hidden", "true");
      Object.assign(ghost.style, { ...place.current, position: "absolute", insetInline: "0", zIndex: "-1", animation: "none" });
      room.append(ghost);
      ghost.animate([{ opacity: 1 }, { opacity: 0 }], { duration: motionMs("--motion-press"), fill: "forwards" }).onfinish = () => ghost.remove();
    };
  }, []);
}
