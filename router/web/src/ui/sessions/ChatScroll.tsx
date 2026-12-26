import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { ArrowDown } from "lucide-react";
import { lessMotion, motionMs, SOFT } from "../motion.ts";

// The scroll of a session. It opens at the newest message and stays there while text comes, while the prompt box grows
// and while the keyboard opens. Who scrolls up is left where he reads: nothing that is loaded above, no picture and no
// new width moves the line under his eyes. A passage that is out of sight costs nothing: its layout and paint are left
// out, and its height is known because it was drawn once.
//
// The place is a mark: an element at the top of what is in view, and how far it stands from the edge. It is put back
// before each paint in which something changed, so no frame shows another place.
//
// At the newest message the words never go down either: room that the box gives back (a reply has ended, a line was
// taken out) stays empty over it, and the next words fill it first. What asks something and is taller than the room is
// read from its beginning: there the page stops, and the reader goes on. A line that opens is brought up with what comes
// out of it, as far as that takes to be seen, and goes back down when it is closed.

interface Mark {
  el: Element;
  /** Finds the element again when it was drawn anew. */
  key: string | null;
  /** From the top of the scroller to the top of the element, when it was marked. */
  top: number;
  height: number;
  /** It grows at its foot because the reader opened it: its top is what stays, however tall it gets. */
  opens?: boolean;
  /** The reader closed it. */
  closes?: boolean;
}

/** Closer than this to the end counts as there, for one who scrolls down. */
const NEAR_END_PX = 48;
/** The words fade out so far under the head: what is there is not read. */
const TOP_PX = 24;
/** So many screens before the top, older messages are asked for. */
const OLDER_WITHIN = 1.5;
/** The last passages change while a reply is written: they are always drawn. */
const ALWAYS_DRAWN = 3;
/** A turn of the wheel or a touch counts as the reader's for so long. */
const HAND_MS = 700;
/** What comes in at the end moves the page by no more than this with one frame, also when the frames are late. */
const STEP_PX = 44;
/** Farther from the end than this, the way there is a movement of its own. */
const FAR_PX = 420;
/** The most room that stays empty; more than this at once is the keyboard, and the words come back down. */
const HOLD_MAX_PX = 96;
/** Farther from the end than this part of the room, a button leads back. */
const AWAY_PART = 0.6;
/** So long after its messages first stand there a session still opens: what comes late is at its place at once. */
const OPENING_MS = 600;
/** What comes out of a line that was opened may be a download: so long after the tap it is still brought into sight. */
const SHOWS_MS = 1500;

/** The open request at the end of the conversation: in its last passage, or after all of them. One that has its answer is kept, and hidden. */
function askAt(list: Element): Element | null {
  const inIt = (el: Element | null | undefined) => (el ? [el, ...el.querySelectorAll("[data-asks]")].find((x) => x.matches("[data-asks]") && !x.closest("[hidden]")) : null) ?? null;
  let found = inIt(list.lastElementChild);
  for (let next = list.nextElementSibling; !found && next; next = next.nextElementSibling) found = inIt(next);
  return found;
}

/** The deepest block that the line at `edge` goes through: a paragraph keeps its place when lines wrap anew. */
function blockAt(el: Element, edge: number): Element {
  let at = el;
  for (let depth = 0; depth < 8; depth++) {
    let next: Element | null = null;
    for (const child of at.children) {
      const box = child.getBoundingClientRect();
      if (box.height > 0 && box.bottom > edge) {
        next = getComputedStyle(child).display.startsWith("inline") || child.tagName === "TR" ? null : child;
        break;
      }
    }
    if (!next) return at;
    at = next;
  }
  return at;
}

export interface ChatScrollControl {
  /** Goes to the newest message, as a movement where it is near. */
  toEnd(): void;
  /** Ends when no finger and no swing moves the page any more, or when its top is near. */
  calm(): Promise<void>;
}

export function ChatScroll({
  passages,
  ready,
  live,
  waits,
  control,
  onOlder,
  fill,
  label,
  before,
  after,
}: {
  /** Each is an element with `data-key`, in order; `data-rest` marks one whose beginning is not loaded. */
  passages: ReactNode;
  /** The messages are there. */
  ready: boolean;
  /** Text comes right now: the page follows it line by line, and not in jumps. */
  live: boolean;
  /** The reply waits for the owner: nothing is written until he has answered. */
  waits: boolean;
  control: { current: ChatScrollControl | null };
  /** Asks for older messages, when there are any. */
  onOlder: (() => void) | null;
  /** They come by themselves while the page is not full: one that is shorter than its room cannot be scrolled up. */
  fill: boolean;
  label: string;
  before?: ReactNode;
  after?: ReactNode;
}) {
  const scroller = useRef<HTMLDivElement>(null);
  const inside = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLDivElement>(null);
  /** Null: the reader is at the newest message. */
  const mark = useRef<Mark | null>(null);
  const state = useRef({ top: 0, set: -1, hand: -HAND_MS, moved: 0, touch: false, glide: 0, view: 0, width: 0, edge: 0, window: 0, content: 0, held: 0, since: -1, live, waits, ready, opened: null as { el: Element; until: number } | null, slide: null as Animation | null });
  state.current.live = live;
  state.current.waits = waits;
  state.current.ready = ready;
  const older = useRef(onOlder);
  older.current = onOlder;
  const [away, setAway] = useState(false);
  const [fresh, setFresh] = useState(false);

  /** What asks something at the end, if anything does. */
  const asks = useRef<Element | null>(null);

  /** Where the newest message is read: at the end, or at the beginning of what asks when that is taller than the room. */
  const endOf = useCallback((el: HTMLElement): number => {
    const end = el.scrollHeight - el.clientHeight;
    if (!asks.current?.isConnected) return end;
    return Math.max(0, Math.min(end, asks.current.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop - TOP_PX));
  }, []);
  /** How far it is to there; less than nothing for one who reads on below it. */
  const gapOf = useCallback((el: HTMLElement): number => endOf(el) - el.scrollTop, [endOf]);
  /** The reader is there. Who reads on in something that asks is at a place of his own, not at the end. */
  const isThere = useCallback(
    (el: HTMLElement, within: number): boolean => {
      const end = endOf(el);
      const gap = end - el.scrollTop;
      return gap <= within && (gap >= -within || end >= el.scrollHeight - el.clientHeight - 1);
    },
    [endOf],
  );

  const put = useCallback((el: HTMLElement, top: number) => {
    el.scrollTop = top;
    state.current.set = state.current.top = el.scrollTop;
  }, []);

  const hold = useCallback((px: number) => {
    const s = state.current;
    const held = Math.max(0, Math.round(px));
    if (held === s.held) return;
    s.held = held;
    if (inside.current) inside.current.style.marginBottom = held > 0 ? `${held}px` : "";
  }, []);

  const markAt = useCallback((el: HTMLElement, at: Element, opens = false, closes = false): void => {
    const box = at.getBoundingClientRect();
    mark.current = { el: at, key: at.closest("[data-block], [data-key]")?.getAttribute("data-block") ?? at.closest("[data-key]")?.getAttribute("data-key") ?? null, top: box.top - el.getBoundingClientRect().top, height: box.height, opens, closes };
  }, []);

  const place = useCallback(
    (el: HTMLElement): void => {
      const edge = el.getBoundingClientRect().top + TOP_PX;
      let passage: Element | null = null;
      // The first passage that ends under the edge; they stand in order, so half of them are left out at each step.
      const all = list.current!.children;
      let [from, to] = [0, all.length - 1];
      while (from <= to) {
        const mid = (from + to) >> 1;
        if (all[mid]!.getBoundingClientRect().bottom > edge) {
          passage = all[mid]!;
          to = mid - 1;
        } else from = mid + 1;
      }
      if (!passage) return;
      // The rest of a passage joins its beginning when older messages come, and is another element then.
      const next = passage.hasAttribute("data-rest") ? passage.nextElementSibling : null;
      markAt(el, next ?? blockAt(passage, edge));
    },
    [markAt],
  );

  /** Goes a part of the way to the end with each frame, so that a new line comes in and does not jump in. */
  const glide = useCallback(() => {
    const s = state.current;
    if (s.glide) return;
    let last = performance.now();
    const step = (now: number) => {
      s.glide = 0;
      const el = scroller.current;
      if (!el || mark.current || s.touch) return;
      const gap = gapOf(el);
      if (gap <= 0.5) return;
      const way = Math.max(1, gap * (1 - Math.exp(-Math.max(1, now - last) / 70)));
      last = now;
      put(el, gap < 1.5 ? endOf(el) : el.scrollTop + (gap > FAR_PX ? way : Math.min(way, STEP_PX)));
      s.glide = requestAnimationFrame(step);
    };
    s.glide = requestAnimationFrame(step);
  }, [put, endOf, gapOf]);

  /** A line that was closed near the end has nothing under it that could hold it where it is: it goes down in one movement. */
  const lower = useCallback((m: Mark, by: number): void => {
    m.closes = false;
    m.top += by;
    if (lessMotion()) return;
    state.current.slide = inside.current!.animate?.([{ transform: `translateY(${-by}px)` }, { transform: "none" }], { duration: motionMs("--motion-enter"), easing: SOFT }) ?? null;
  }, []);

  /** The reader is at the newest message again: what comes next is followed. */
  const atEnd = useCallback(
    (el: HTMLElement): void => {
      if (state.current.opened || !isThere(el, 1)) return;
      mark.current = null;
      setAway(false);
    },
    [isThere],
  );

  /** Goes up so far that what was just opened is seen, and never past its own line. */
  const bring = useCallback(
    (el: HTMLElement, m: Mark): void => {
      const s = state.current;
      const { opened } = s;
      if (!opened) return;
      if (!opened.el.isConnected || performance.now() > opened.until) return void (s.opened = null);
      // What comes out of it is on its way still.
      if (s.glide || opened.el.getBoundingClientRect().height < m.height + 4) return;
      const left = (): number => {
        const box = el.getBoundingClientRect();
        return Math.min(opened.el.getBoundingClientRect().bottom - (box.bottom - TOP_PX), m.top - TOP_PX, el.scrollHeight - el.clientHeight - el.scrollTop);
      };
      const go = (by: number): void => {
        put(el, el.scrollTop + by);
        m.top = m.el.getBoundingClientRect().top - el.getBoundingClientRect().top;
      };
      if (lessMotion() && left() >= 1) go(left());
      if (left() < 1) return void (s.opened = null);
      let last = performance.now();
      const step = (now: number) => {
        s.glide = 0;
        if (mark.current !== m || s.opened !== opened || s.touch) return;
        const way = left();
        if (way < 1 || !opened.el.isConnected) {
          s.opened = null;
          return atEnd(el);
        }
        go(way < 2 ? way : Math.max(1, way * (1 - Math.exp(-Math.max(1, now - last) / 85))));
        last = now;
        s.glide = requestAnimationFrame(step);
      };
      s.glide = requestAnimationFrame(step);
    },
    [put, atEnd],
  );

  const putBack = useCallback(() => {
    const el = scroller.current;
    // Under an open file the page is out of sight, or it has no size at all: the place is put back when it has.
    if (!el || !list.current || !inside.current || el.clientHeight === 0) return;
    const s = state.current;
    // The browser tells of a scroll with the next frame. What comes before that finds the reader where he went, and not at
    // the newest message. A place that got nearer to the end, or that the browser had to move there, is not his doing.
    const went = s.top - el.scrollTop;
    if (!mark.current && s.since >= 0 && went > (performance.now() - s.hand < HAND_MS ? 1 : el.clientHeight / 2) && el.scrollTop < el.scrollHeight - el.clientHeight - 1) {
      place(el);
      setAway(gapOf(el) > el.clientHeight * AWAY_PART);
    }
    const m = mark.current;
    const edge = el.getBoundingClientRect().top;
    const [view, width, content] = [el.clientHeight, el.clientWidth, inside.current.offsetHeight];
    const [taller, longer] = [s.view === 0 ? 0 : view - s.view, s.content === 0 ? 0 : content - s.content];
    // Another width, another head over it or another window: the page has a new shape, and no room of the old one is kept.
    const reshaped = s.view !== 0 && (width !== s.width || Math.abs(edge - s.edge) >= 0.5 || window.innerHeight !== s.window);
    [s.view, s.width, s.edge, s.window] = [view, width, edge, window.innerHeight];
    // What stands in for the messages before they are there is no content that something could come after.
    s.content = s.ready ? content : 0;
    if (s.ready && s.since < 0) s.since = performance.now();
    const asked = asks.current;
    asks.current = askAt(list.current);
    if (!m) {
      if (reshaped || s.since < 0) {
        hold(0);
        if (!s.touch) put(el, endOf(el));
        return;
      }
      // While a session opens, what still comes (a card and its answers, the first line of the box) is at its place at
      // once. A reply that is being written is no part of that: its lines come in as they always do.
      const opening = (!s.live || s.waits) && performance.now() - s.since < OPENING_MS;
      const smooth = !opening && !lessMotion() && document.visibilityState === "visible";
      // Room that came is kept empty, and what comes takes of it first.
      let held = s.held;
      if (longer !== 0) held -= longer;
      if (taller !== 0) held = taller > HOLD_MAX_PX ? 0 : held + taller;
      hold(Math.min(held, HOLD_MAX_PX));
      // The end came nearer for a moment, and the browser has moved the words down with it.
      if ((taller > 0 || longer < 0) && el.scrollTop < s.top) put(el, s.top);
      if (s.touch) return;
      // The keyboard, or another window: the words are at their new place at once.
      if (Math.abs(taller) > HOLD_MAX_PX) return put(el, endOf(el));
      const gap = gapOf(el);
      // What asks has just come: it is read from its beginning, also where the end of what stood in its place was lower.
      if (gap < -0.5 && asks.current && asks.current !== asked) return put(el, endOf(el));
      if (gap <= 0.5) return;
      // New lines come in smoothly, and a box that grows takes the words along with its edge.
      if (smooth && gap < FAR_PX && (longer > 0 || taller !== 0) && (s.live || s.glide !== 0 || gap < 160)) glide();
      else if (!s.glide) put(el, endOf(el));
      return;
    }
    let at: Element | null = m.el;
    if (!at.isConnected) {
      at = m.key ? inside.current.querySelector(`[data-block="${CSS.escape(m.key)}"], [data-key="${CSS.escape(m.key)}"]`) : null;
      if (!at) return;
      m.el = at;
    }
    const box = at.getBoundingClientRect();
    const now = box.top - el.getBoundingClientRect().top;
    // The same words are taller in a narrower column: the line that was at the edge stays there, not its paragraph's top.
    const wanted = m.opens || m.top >= TOP_PX || m.height === 0 || Math.abs(box.height - m.height) < 0.5 ? m.top : TOP_PX - ((TOP_PX - m.top) / m.height) * box.height;
    if (Math.abs(now - wanted) >= 0.5) put(el, el.scrollTop + now - wanted);
    if (m.opens) bring(el, m);
    if (m.closes) {
      const by = at.getBoundingClientRect().top - el.getBoundingClientRect().top - m.top;
      if (by >= 1) lower(m, by);
    }
    atEnd(el);
  }, [glide, bring, lower, hold, put, place, endOf, gapOf, atEnd]);

  /** The place is put back. Words that a line under the head has moved, the one that says "Offline", slide there. */
  const restore = useCallback(() => {
    const s = state.current;
    const el = scroller.current;
    // Everything is measured where it stands, and not on its way there.
    s.slide?.cancel();
    s.slide = null;
    const was = { edge: s.edge, top: s.top, width: s.width, window: s.window, seen: s.view > 0 };
    putBack();
    if (!el || !was.seen || s.width !== was.width || s.window !== was.window || Math.abs(s.edge - was.edge) < 0.5) return;
    const by = s.edge - el.scrollTop - (was.edge - was.top);
    if (Math.abs(by) < 1 || lessMotion() || document.visibilityState !== "visible") return;
    s.slide = inside.current?.animate?.([{ transform: `translateY(${-by}px)` }, { transform: "none" }], { duration: motionMs("--motion-base"), easing: SOFT }) ?? null;
  }, [putBack]);

  const onScroll = useCallback(() => {
    const el = scroller.current!;
    if (el.clientHeight === 0) return;
    const s = state.current;
    const now = performance.now();
    s.moved = now;
    const gap = gapOf(el);
    // Its own doing, not the reader's.
    if (Math.abs(el.scrollTop - s.set) < 1) {
      s.top = el.scrollTop;
      return;
    }
    // The page has become shorter than the place it was at, and the browser moved it: not the reader's doing either.
    const last = el.scrollHeight - el.clientHeight;
    if (s.top > last + 1 && el.scrollTop > last - 1) {
      restore();
      s.top = el.scrollTop;
      return;
    }
    const up = el.scrollTop < s.top - 0.5;
    s.top = el.scrollTop;
    s.set = -1;
    s.opened = null;
    // The swing after a flick goes on without a finger.
    if (now - s.hand < HAND_MS) s.hand = now;
    if (isThere(el, 2) || (!up && gap > 0 && gap <= NEAR_END_PX)) {
      mark.current = null;
      setAway(false);
      setFresh(false);
      return;
    }
    cancelAnimationFrame(s.glide);
    s.glide = 0;
    place(el);
    setAway(gap > el.clientHeight * AWAY_PART);
    if (gap < 0) setFresh(false);
    if (up && el.scrollTop < el.clientHeight * OLDER_WITHIN && s.hand === now) older.current?.();
  }, [place, restore, gapOf, isThere]);

  // Whatever React has just drawn: before it is painted, the place is the one it was.
  useLayoutEffect(restore);
  useEffect(() => {
    const el = scroller.current!;
    if (fill && el.clientHeight > 0 && el.scrollHeight <= el.clientHeight + 1) older.current?.();
  });

  useEffect(() => {
    const el = scroller.current!;
    const s = state.current;
    const hand = () => void (s.hand = performance.now());
    const down = () => {
      hand();
      s.touch = true;
    };
    const lift = () => {
      s.touch = false;
      restore();
    };
    // A row that opens grows downwards, also at the end: the row stays under the finger. The button for the rest of a
    // text goes away with the tap, so there it is the text that stays.
    const opens = (e: MouseEvent) => {
      const row = (e.target as Element).closest?.("summary, [data-grows]");
      if (!row) return;
      const line = row.matches("summary") ? (row.parentElement as HTMLDetailsElement) : null;
      // The movement of a line that was tapped before ends here.
      cancelAnimationFrame(s.glide);
      s.glide = 0;
      s.opened = line && !line.open ? { el: line, until: performance.now() + SHOWS_MS } : null;
      if (line || !mark.current) markAt(el, line ? row : row.parentElement!, true, line?.open);
    };
    const listeners: Array<[keyof HTMLElementEventMap, EventListener]> = [
      ["wheel", hand],
      ["keydown", hand],
      ["pointerdown", hand],
      ["touchstart", down],
      ["touchmove", hand],
      ["touchend", lift],
      ["touchcancel", lift],
      ["click", opens as EventListener],
    ];
    for (const [type, fn] of listeners) el.addEventListener(type, fn, { passive: true, capture: type === "click" });
    const sizes = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(restore);
    sizes?.observe(el);
    sizes?.observe(inside.current!);
    return () => {
      sizes?.disconnect();
      cancelAnimationFrame(s.glide);
      s.glide = 0;
      for (const [type, fn] of listeners) el.removeEventListener(type, fn, { capture: type === "click" });
    };
  }, [restore, markAt]);

  // A passage that has been drawn once may leave its layout out while it is out of sight: the browser knows its height.
  // The attribute is the scroller's alone, so React does not draw for it.
  useEffect(() => {
    const all = list.current!.children;
    if (typeof ResizeObserver === "undefined" || typeof CSS === "undefined" || !CSS.supports?.("content-visibility", "auto")) return;
    const seen = new WeakSet<Element>();
    // Not while the page is being drawn or moved: a little later, when it rests.
    let timer: ReturnType<typeof setTimeout> | undefined;
    const soon = () => {
      clearTimeout(timer);
      timer = setTimeout(settle, 400);
    };
    const drawn = new ResizeObserver((entries) => {
      let first = false;
      for (const { target, contentRect } of entries) {
        const p = target as HTMLElement;
        const { height } = contentRect;
        if (height <= 0 || p.dataset.calm !== undefined) continue;
        first ||= p.style.getPropertyValue("contain-intrinsic-block-size") === "";
        // Its own air comes to that, and nothing is rounded: a browser that did not remember the height takes this one.
        p.style.setProperty("contain-intrinsic-block-size", `auto ${height}px`);
      }
      // One that is measured for the first time can rest from now on.
      if (first) soon();
    });
    const settle = () => {
      for (let i = 0; i < all.length; i++) {
        const p = all[i] as HTMLElement;
        if (!seen.has(p)) {
          seen.add(p);
          drawn.observe(p);
        }
        const calm = i < all.length - ALWAYS_DRAWN && p.style.getPropertyValue("contain-intrinsic-block-size") !== "";
        if (calm && p.dataset.calm === undefined) p.dataset.calm = "";
        else if (!calm && p.dataset.calm !== undefined) delete p.dataset.calm;
      }
    };
    const changes = new MutationObserver(soon);
    changes.observe(list.current!, { childList: true });
    soon();
    return () => {
      clearTimeout(timer);
      changes.disconnect();
      drawn.disconnect();
    };
  }, []);

  // Something new came while the reader is further up: the button says so.
  const last = useRef<Element | null>(null);
  useEffect(() => {
    const end = list.current?.lastElementChild ?? null;
    if (last.current && end !== last.current && mark.current) setFresh(true);
    last.current = end;
  });

  const toEnd = useCallback(() => {
    const el = scroller.current;
    if (!el) return;
    cancelAnimationFrame(state.current.glide);
    state.current.glide = 0;
    state.current.opened = null;
    mark.current = null;
    setAway(false);
    setFresh(false);
    if (lessMotion()) return put(el, endOf(el));
    // From far away only the last part is a movement.
    if (gapOf(el) > el.clientHeight * 2.5) put(el, endOf(el) - el.clientHeight * 1.2);
    glide();
  }, [glide, put, endOf, gapOf]);

  const calm = useCallback(
    () =>
      new Promise<void>((resolve) => {
        const look = () => {
          const el = scroller.current;
          const s = state.current;
          if (!el || (!s.touch && performance.now() - s.moved > 120) || el.scrollTop < 40) resolve();
          else setTimeout(look, 50);
        };
        look();
      }),
    [],
  );
  useLayoutEffect(() => {
    control.current = { toEnd, calm };
    return () => void (control.current = null);
  }, [control, toEnd, calm]);

  return (
    <div className="chat-room">
      {/* A keyboard reads a long conversation too: it stops here, and the arrow keys move the words. */}
      <div ref={scroller} data-slot="chat-scroll" role="region" aria-label={label} tabIndex={0} className="chat-scroll" onScroll={onScroll}>
        <div className="chat-column">
          <div ref={inside} className="chat-inside">
            {before}
            <div ref={list} data-slot="chat" className="chat-list">
              {passages}
            </div>
            {after}
          </div>
        </div>
      </div>
      {away ? (
        <button type="button" data-slot="to-newest" data-fresh={fresh || undefined} aria-label={fresh ? "Something new below. Go to the end" : "Go to the end"} className="to-newest" onClick={toEnd}>
          <ArrowDown aria-hidden="true" className="size-5" />
        </button>
      ) : null}
    </div>
  );
}
