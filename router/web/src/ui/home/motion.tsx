import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefCallback, type RefObject } from "react";
import { LEAVE_MAX_MS, lessMotion, motionMs, SOFT } from "../motion.ts";
import { cn } from "@/lib/utils";

// How the parts of Home make room for each other. When a card is answered, opened or comes in, what stands under it is
// at its new place at once, and is seen to go there: only a transform moves (contracts/DECISIONS.md D-411).

/** How far a running slide still has to go. */
function wayLeft(el: HTMLElement): number {
  const { transform } = getComputedStyle(el);
  return transform && transform !== "none" ? new DOMMatrix(transform).m42 : 0;
}

const running = new WeakMap<Element, Animation>();

/** A smaller step is no way to go: a line that is a hair higher than the bar that stood in its place. */
const STEP_PX = 2;

/** Shows `el`, which stands at its place already, as it comes there from `from` px lower. */
function glide(el: HTMLElement, from: number): Animation {
  running.get(el)?.cancel();
  const run = el.animate([{ transform: `translateY(${from}px)` }, { transform: "none" }], { duration: motionMs("--motion-sheet-in"), easing: SOFT });
  running.set(el, run);
  return run;
}

/** The lower edge of a panel (`edge`), and the room it needs over it to cover the edge the panel has already. */
const EDGE_ROOM = 60;

interface Seen {
  tops: ReadonlyMap<string, number>;
  width: number;
  height: number;
}
const NOTHING: Seen = { tops: new Map(), width: 0, height: 0 };

/**
 * For a list whose parts make room for each other: a card opens, a line goes, two rows change places. `list` is its ref,
 * and a part is an element right in it with a name of its own (`data-part`). Each is at its new place at once, and is
 * seen to go there from where it was. When a panel gets shorter by it, its `edge` goes up with what stands under it.
 */
export function useGlide<T extends HTMLElement>(): { list: RefCallback<T>; node: RefObject<T | null>; edge: RefObject<HTMLElement | null> } {
  const node = useRef<T>(null);
  const edge = useRef<HTMLElement>(null);
  const seen = useRef(NOTHING);
  const settle = useCallback(() => {
    const el = node.current;
    if (!el) return;
    const was = seen.current;
    const tops = new Map<string, number>();
    const [width, height] = [el.offsetWidth, el.offsetHeight];
    // Another width is another layout, not a part that went.
    const moves = was.width === width && typeof el.animate === "function" && !lessMotion();
    for (const part of el.children) {
      if (!(part instanceof HTMLElement) || !part.dataset.part) continue;
      const before = was.tops.get(part.dataset.part);
      tops.set(part.dataset.part, part.offsetTop);
      if (moves && before !== undefined && Math.abs(before - part.offsetTop) >= STEP_PX) glide(part, before - part.offsetTop + wayLeft(part));
    }
    const by = was.height - height;
    const lower = edge.current;
    if (moves && lower && by >= STEP_PX) {
      Object.assign(lower.style, { display: "block", height: `${by + EDGE_ROOM}px` });
      glide(lower, by).onfinish = () => void (lower.style.display = "");
    }
    seen.current = { tops, width, height };
  }, []);
  // After every change of its own, and when something in it changes its height by itself.
  useLayoutEffect(settle);
  const list = useCallback(
    (el: T | null) => {
      node.current = el;
      if (!el || typeof ResizeObserver !== "function") return;
      const watch = new ResizeObserver(settle);
      watch.observe(el);
      return () => {
        watch.disconnect();
        node.current = null;
        seen.current = NOTHING;
      };
    },
    [settle],
  );
  return { list, node, edge };
}

/** The class of the `edge` of a panel: a copy of the panel's lower end, behind what stands on it, only while it moves. */
export const EDGE = "pointer-events-none absolute inset-x-0 bottom-0 -z-1 hidden rounded-[inherit] bg-inherit [box-shadow:inherit] [clip-path:inset(28px_-60px_-80px)]";

/** Whether a list was there before: what comes into it now joins the others. */
export const Late = createContext(false);

/** Whether this part joined a list that was there before, for as long as it stays. */
export function useJoined(): boolean {
  const late = useContext(Late);
  return useState(late)[0];
}

/** What joins a list fades in a moment later than the others begin to make room for it. */
export const SOON = "animate-[lf-appear_var(--motion-base)_var(--ease-out-soft)_var(--motion-press)_backwards]";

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

/**
 * The ref of what stands under something that changes its height. It slides to its new place from where it was seen. When
 * the reader has scrolled past what changed, nothing moves for him: the page scrolls along instead.
 */
export function useSlide<T extends HTMLElement>(): RefCallback<T> {
  return useCallback((el: T | null) => {
    const column = el?.parentElement;
    if (!el || !column || typeof ResizeObserver !== "function") return;
    const page = el.closest<HTMLElement>('[data-slot="page-scroll"]');
    let [top, width] = [el.offsetTop, el.offsetWidth];
    const watch = new ResizeObserver(() => {
      const by = top - el.offsetTop;
      const turned = width !== el.offsetWidth;
      [top, width] = [el.offsetTop, el.offsetWidth];
      // Another width is another layout, not a card that went.
      if (by === 0 || turned) return;
      // What changed ends over the top edge of the page: `by` lower or higher, he reads on at the same line.
      if (page && el.getBoundingClientRect().top + by < page.getBoundingClientRect().top) return void (page.scrollTop -= by);
      if (Math.abs(by) < STEP_PX || lessMotion() || typeof el.animate !== "function") return;
      glide(el, by + wayLeft(el));
    });
    // With its padding: the line that says the page is offline makes room there.
    watch.observe(column, { box: "border-box" });
    return () => {
      watch.disconnect();
      running.get(el)?.cancel();
    };
  }, []);
}

/**
 * What fades out when it goes, in the place it had, while what stands under it comes up over it. `children` are drawn as
 * they were when it last showed, and nothing in them can be used any more. A focus that was in it goes to `onFocus`.
 */
export function Leaves({ show, onFocus, className, children }: { show: boolean; onFocus?: () => void; className?: string; children: ReactNode }) {
  const last = useRef<ReactNode>(null);
  if (show) last.current = children;
  const [here, setHere] = useState(show);
  if (show && !here) setHere(true);
  const part = useRef<HTMLDivElement>(null);
  const focus = useRef(onFocus);
  focus.current = onFocus;
  useLayoutEffect(() => {
    if (!show && part.current?.contains(document.activeElement)) focus.current?.();
  }, [show]);
  useEffect(() => {
    if (show) return;
    const t = setTimeout(() => setHere(false), LEAVE_MAX_MS);
    return () => clearTimeout(t);
  }, [show]);
  if (!show && !here) return null;
  return (
    <div
      ref={part}
      inert={!show}
      aria-hidden={show ? undefined : true}
      data-slot="leaves"
      data-leaving={show ? undefined : true}
      onAnimationEnd={(e) => !show && e.target === e.currentTarget && setHere(false)}
      className={cn("data-leaving:pointer-events-none data-leaving:absolute data-leaving:inset-x-0 data-leaving:top-0 data-leaving:animate-[lf-leave_var(--motion-base)_linear_both]", className)}
    >
      {show ? children : last.current}
    </div>
  );
}
