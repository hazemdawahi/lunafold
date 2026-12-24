import { useEffect, useLayoutEffect } from "react";
import { Plus, X } from "lucide-react";
import type { SessionRequest } from "../../contract.ts";
import type { NewSessionAt } from "../../state/app.ts";
import { ASK_TO_BUILD, WAIT } from "../../state/words.ts";
import { Button } from "../kit.tsx";
import { Bar, BarField } from "../shared/Bar.tsx";
import { Light, MoonLine, PANEL } from "../shared/Ground.tsx";
import { OfflineLine, SlowLine } from "../shared/Lines.tsx";
import { ROUND } from "../shared/Page.tsx";
import { COLUMN_WIDTH } from "../shell/ScreenHeader.tsx";
import { useColumnLeft } from "./columnLeft.ts";
import { cn } from "@/lib/utils";

// New session while its code is on its way (shell/part.tsx): the tap is answered at once with the room, the moon, the
// question and the panel in the shape they will have. It is in the first download, so it uses nothing that the first
// screen has not. The room itself (StartRoom.tsx, StartForm.tsx) draws with the same shapes, which are here for both,
// and goes on where this one was: nothing comes in twice.

/** The room: over the main column, from its left edge to the window's right one. */
export const ROOM = "lf-room @container/page absolute inset-y-0 right-0 z-40 flex flex-col overflow-hidden bg-background text-foreground outline-none";
/** What scrolls in the room: the question and the panel. */
export const SCROLLS = "absolute inset-0 overflow-y-auto overscroll-contain";
/** The column of the question and the panel. With a phone's keyboard open, or a phone on its side, it starts higher. */
export const PAGE = cn(
  COLUMN_WIDTH,
  "pt-[calc(env(safe-area-inset-top)+5rem)] pb-12 md:pt-[92px]",
  "[@media(height<=480px)]:pt-[calc(env(safe-area-inset-top)+4rem)] [@media(height<=480px)]:pb-4",
  "[html[data-keyboard=open]_&]:pt-[calc(env(safe-area-inset-top)+4rem)] [html[data-keyboard=open]_&]:pb-4",
);
export const LINE = "mb-7 md:mb-11";
export const FORM = cn(PANEL, "lf-rise p-2.5 md:p-3");
/** The four fields of the bar, in their order. */
export const FIELDS = ["Project", "Agent", "Machine", "Model"] as const;
/** The text field, and what stands in it before the first word. How high it gets is in look.css (`lf-words`). */
export const WORDS = "lf-words block w-full resize-none overflow-y-auto bg-transparent px-3.5 pt-4 pb-3 type-big caret-ring outline-none placeholder:text-muted-foreground md:pt-5 md:pb-7";
export const HINT = "Fix the failing checkout test";
export const FOOT = "flex items-center";
/** The permission mode in the foot: a field of the bar's kind, smaller and quieter. */
export const MODE = "min-h-12 w-auto max-w-full px-3 py-[3.5px] [--arrow:25px] md:py-1 [&_[data-slot=field-value]]:font-medium";
/** Under the panel and out of its way: the line of a wait that takes long. */
export const UNDER = "absolute inset-x-0 top-full flex justify-center pt-3";
export const UNDER_LINE = "rounded-full bg-(--panel) px-4 py-1.5";
/** The way out: at the start of the top row on a phone, at its end from 768 px. */
export const CLOSE = cn(
  ROUND,
  "absolute top-[calc(env(safe-area-inset-top)+0.5rem)] left-[calc(var(--edge-left)+1rem)] z-[2]",
  "md:top-[calc(env(safe-area-inset-top)+1rem)] md:right-[calc(var(--edge-right)+1.25rem)] md:left-auto md:bg-transparent md:shadow-none md:hover:bg-accent",
);
/** In the same row, on a ground of its own: that the hub is out of reach. Nothing moves when it comes or goes. */
export const AWAY = cn(
  "pointer-events-none absolute top-[calc(env(safe-area-inset-top)+0.5rem)] right-4 left-[calc(var(--edge-left)+4.5rem)] z-[2] flex min-h-11 items-center justify-center empty:hidden",
  "md:top-[calc(env(safe-area-inset-top)+1rem)] md:right-20 md:left-20 *:pointer-events-auto *:shrink *:rounded-[1.375rem] *:bg-(--panel) *:px-3.5 *:text-left max-[22.5rem]:[&_svg]:hidden",
);

/** The light of the ground goes on in the room as the shell draws it: as wide as the window, moved back by the sidebar. */
export function RoomLight({ left }: { left: number }) {
  return (
    <div aria-hidden="true" className="pointer-events-none absolute inset-y-0" style={{ left: -left, width: "100vw" }}>
      <Light />
    </div>
  );
}

/** When the stand-in that shows now came, on the clock of performance.now(). */
let since: number | null = null;

/**
 * How long the stand-in has shown, in ms; null without one. The room that takes its place asks while it is first drawn,
 * and begins its way in that far along (look.css `--lf-since`).
 */
export const shownFor = (): number | null => (since === null ? null : Math.max(0, performance.now() - since));

/** The props are the ones of New session itself (NewSessionSheet.tsx). */
export function NewSessionWaiting({ onClose, asked }: { onClose(): void; at?: NewSessionAt; asked?: SessionRequest }) {
  // A question that opened by itself has no picture before its code: nobody tapped, so nothing waits for an answer.
  return asked ? null : <Waiting onClose={onClose} />;
}

function Waiting({ onClose }: { onClose(): void }) {
  const left = useColumnLeft();
  useLayoutEffect(() => {
    since = performance.now();
    return () => {
      since = null;
    };
  }, []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      e.preventDefault();
      onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
  return (
    // The button that opened it keeps the focus, also under a click: the room gives it back to that one when it closes.
    <div data-slot="new-session-room" data-waiting="" aria-busy="true" style={{ left }} className={ROOM} onMouseDown={(e) => e.preventDefault()}>
      <RoomLight left={left} />
      <div className="relative min-h-0 flex-1">
        <div data-slot="page-scroll" className={SCROLLS}>
          <div className="overflow-x-clip">
            <div className={PAGE}>
              <MoonLine className={LINE}>{ASK_TO_BUILD}</MoonLine>
              <div data-slot="new-session-waiting" className={FORM}>
                <div inert>
                  <Bar label="What the session starts with" square>
                    {FIELDS.map((label) => (
                      <BarField key={label} label={label} value={null} waiting />
                    ))}
                  </Bar>
                  <textarea rows={3} readOnly tabIndex={-1} placeholder={HINT} className={WORDS} />
                  <div className={FOOT}>
                    <span className="grid size-11 flex-none place-items-center">
                      <Plus aria-hidden="true" className="size-[22px]" strokeWidth={1.8} />
                    </span>
                    <BarField label="Permissions" value={null} waiting className={MODE} />
                    <Button disabled className="ml-auto shrink-0">
                      Start
                    </Button>
                  </div>
                </div>
                <div className={UNDER}>
                  <SlowLine active wait={WAIT.hub} className={UNDER_LINE} />
                </div>
              </div>
            </div>
          </div>
        </div>
        <button type="button" aria-label="Close" onClick={onClose} className={CLOSE}>
          <X aria-hidden="true" />
        </button>
        <div className={AWAY}>
          <OfflineLine />
        </div>
      </div>
    </div>
  );
}
