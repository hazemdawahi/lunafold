import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import { byFinger } from "../device.ts";
import { focusIsLost } from "../focus.ts";
import { focusBack, useOpener } from "../dialogFrame.ts";
import { LEAVE_MAX_MS, lessMotion } from "../motion.ts";
import { useLayout } from "../shell/layout.ts";
import { useColumnLeft } from "./columnLeft.ts";
import { ROOM, RoomLight, shownFor } from "./NewSessionWaiting.tsx";
import "./newSession.css";

// The room New session stands in: the whole screen of a phone, and from 768 px the main column beside the sidebar. It
// is a page to the eye and a dialog to a screen reader: what is under it cannot be used, Escape and a phone's own way
// back close it, and the focus goes back to the button that opened it. The shell keeps it (shell/AppShell.tsx), so it
// belongs to no screen and stays when the window gets another width. Until its code is there its stand-in shows
// (NewSessionWaiting.tsx), with the same shapes.

/** What is under the room cannot be used while it is there. The sidebar beside it can: it leads away, and closes it. */
function useAlone(room: RefObject<HTMLElement | null>): void {
  useLayoutEffect(() => {
    const el = room.current;
    const under = [...(el?.parentElement?.children ?? [])].filter((x) => x !== el && !/^sidebar/.test(x.getAttribute("data-slot") ?? "") && !x.hasAttribute("inert"));
    for (const x of under) x.setAttribute("inert", "");
    return () => under.forEach((x) => x.removeAttribute("inert"));
  }, [room]);
}

const OWN = "lunafold.newSession";
/** Whether the page is at the room's own entry of the history. */
const isOwn = () => (history.state as Record<string, unknown> | null)?.[OWN] === true;

/** The session that has started takes the room's place in the history. False where the room has no entry of its own. */
export function giveEntry(): boolean {
  if (!isOwn()) return false;
  // Safari keeps the state of an entry whose address is replaced: the room would take the session out with itself.
  history.replaceState(null, "");
  return true;
}
/** The room's entry is on its way out of the history; the next one waits until it has gone. */
let going: Promise<void> | null = null;

function takeOut(): void {
  going = new Promise<void>((done) => {
    const gone = () => {
      window.removeEventListener("popstate", gone);
      clearTimeout(late);
      going = null;
      done();
    };
    const late = setTimeout(gone, 1000);
    window.addEventListener("popstate", gone);
  });
  history.back();
}

/**
 * On a phone the room covers the whole page, so the way back that a phone has (a button, a swipe from the edge) closes
 * it: it has an entry of its own in the history, with the address of the page under it.
 */
function useWayBack(on: boolean, onBack: () => void): void {
  const back = useRef(onBack);
  back.current = onBack;
  useEffect(() => {
    if (!on) return;
    let here = true;
    const enter = () => {
      if (here && !isOwn()) history.pushState({ [OWN]: true }, "");
    };
    if (going) void going.then(enter);
    else enter();
    const onPop = () => {
      if (!isOwn()) back.current();
    };
    window.addEventListener("popstate", onPop);
    return () => {
      here = false;
      window.removeEventListener("popstate", onPop);
      // Closed some other way: its entry goes too, unless another page has taken its place.
      if (isOwn()) takeOut();
    };
  }, [on]);
}

/** The same page: the app starts at `/`, and its links to Home say `#/`. */
const plain = (url: string) => url.replace(/#\/?$/, "");

const nothingMoves = () => document.visibilityState !== "visible" || lessMotion();

/**
 * The room has gone and the session's own page is there: it has the focus from here on, its message box with a mouse and
 * its title under a finger. A focus that the owner has put somewhere else meanwhile stays there.
 */
function focusSession(): void {
  if (!focusIsLost()) return;
  const main = document.querySelector('[data-slot="app-main"]');
  const box = byFinger() ? null : main?.querySelector<HTMLElement>('[data-slot="composer"] textarea');
  (box ?? main?.querySelector<HTMLElement>('h1[tabindex="-1"]'))?.focus({ preventScroll: true });
}

/** Longer than anything that comes in with the room takes: it has all come. */
const LONG_AGO_MS = 1000;

/**
 * `handing`: the session's own page comes in under the room, so whatever closes it waits for that. `done`: that page is
 * there, and the room goes. `here`: it takes the place of a room that was there, and does not come in again. What is in it
 * gets the way to close it, with its way out.
 */
export function StartRoom({ onClose, handing, done, step, here = false, children }: { onClose: () => void; handing: boolean; done: boolean; step: string; here?: boolean; children: (leave: () => void) => ReactNode }) {
  const room = useRef<HTMLDivElement | null>(null);
  const left = useColumnLeft();
  // In the place of its stand-in it begins its way in as far along as that one was, so that nothing comes in twice:
  // `--lf-since` says how long ago that one came (look.css).
  const [since] = useState(() => (here ? LONG_AGO_MS : shownFor()));
  const wide = useLayout() !== "phone";
  // Settled when it opens: a phone that is turned keeps its way back.
  const [covers] = useState(!wide);
  const [leaving, setLeaving] = useState(false);
  const { opener, frame } = useOpener();
  const busy = useRef(handing);
  busy.current = handing;
  const close = useRef(onClose);
  close.current = onClose;

  const go = useCallback(() => (nothingMoves() ? close.current() : setLeaving(true)), []);
  const leave = useCallback(() => {
    if (!busy.current) go();
  }, [go]);
  useEffect(() => {
    if (done) go();
  }, [done, go]);
  useEffect(() => {
    if (!leaving) return;
    const t = setTimeout(() => close.current(), LEAVE_MAX_MS);
    return () => clearTimeout(t);
  }, [leaving]);

  useAlone(room);
  useWayBack(covers, () => {
    if (!busy.current) close.current();
  });

  const typing = step === "form";
  useEffect(() => {
    // A field that takes the focus raises a phone's keyboard over a page that nobody has seen yet. What had it goes with
    // the form when the session begins: the room has it then, and the keyboard of a phone goes down.
    const field = typing && wide && !byFinger() ? room.current?.querySelector("textarea") : null;
    (field ?? room.current)?.focus({ preventScroll: true });
    // When it opens, and when the form goes or comes back.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [typing]);
  useEffect(
    () => () => {
      if (busy.current) focusSession();
      else focusBack(opener);
    },
    [opener],
  );

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const at = document.activeElement;
      // A list, a sheet or a question over the room has an Escape of its own.
      if (e.key !== "Escape" || e.defaultPrevented || (at && at !== document.body && !room.current?.contains(at))) return;
      e.preventDefault();
      leave();
    };
    // A link to the page that is under the room changes no address, so nobody else would close it.
    const onClick = (e: MouseEvent) => {
      const a = e.target instanceof Element ? e.target.closest("a") : null;
      if (a?.href && !e.defaultPrevented && !room.current?.contains(a) && plain(a.href) === plain(location.href)) leave();
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener("click", onClick);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("click", onClick);
    };
  }, [leave]);

  const setRoom = useCallback(
    (el: HTMLDivElement | null) => {
      room.current = el;
      frame(el);
    },
    [frame],
  );
  return (
    <div
      ref={setRoom}
      role="dialog"
      aria-label="New session"
      aria-modal={!wide || undefined}
      tabIndex={-1}
      data-slot="new-session-room"
      data-step={step}
      data-leaving={leaving || undefined}
      style={{ left, ...(since === null ? null : { "--lf-since": `${-Math.round(since)}ms` }) } as CSSProperties}
      onAnimationEnd={(e) => {
        if (leaving && e.target === e.currentTarget) close.current();
      }}
      // A size container as every screen is (ui/shared/Page.tsx): what stands in it goes by the width of the room.
      className={ROOM}
    >
      <RoomLight left={left} />
      {children(leave)}
    </div>
  );
}
