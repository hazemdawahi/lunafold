import { useCallback, useRef, type PointerEvent, type RefObject } from "react";
import { lessMotion } from "./device.ts";

// A sheet that a finger pulls down by its top (kit.tsx Modal): it follows the finger, and goes away past a quarter of
// its height or on a flick. Let go before that, it comes back. Only a touch or a pen pulls it, and only under 768 px,
// where the dialog is a sheet; its buttons keep their taps.

/** How far a finger moves before it pulls: a tap on the title is not a pull. */
const START_PX = 4;
/** Faster than this at the end is a flick (px for each ms). */
const FLICK = 0.5;

export interface Pull {
  y: number;
  at: number;
}

/** Whether a sheet that was pulled goes away: far enough, or fast enough at the end. */
export function goesAway(pulled: number, height: number, speed: number): boolean {
  return pulled > 0 && (pulled > height / 4 || speed > FLICK);
}

type Handlers = Pick<Required<Record<"onPointerDown" | "onPointerMove" | "onPointerUp" | "onPointerCancel", (e: PointerEvent<HTMLElement>) => void>>, "onPointerDown" | "onPointerMove" | "onPointerUp" | "onPointerCancel">;

export function useSheetDrag(sheet: RefObject<HTMLElement | null>, { off, onAway }: { off: boolean; onAway: () => void }): Handlers {
  const pull = useRef<{ id: number; from: number; last: Pull; speed: number; on: boolean } | null>(null);
  const settle = useCallback(
    (away: boolean) => {
      const el = sheet.current;
      pull.current = null;
      if (!el) return;
      if (away) return onAway();
      // Back to its place, from where it is; with less motion at once.
      el.style.transition = lessMotion() ? "" : "translate var(--motion-base) var(--ease-out-soft)";
      el.style.translate = "";
      if (lessMotion()) return;
      const done = () => {
        el.style.transition = "";
        el.removeEventListener("transitionend", done);
      };
      el.addEventListener("transitionend", done);
    },
    [sheet, onAway],
  );
  return {
    onPointerDown: (e) => {
      if (off || e.pointerType === "mouse" || !e.isPrimary || window.matchMedia("(min-width: 768px)").matches) return;
      if (e.target instanceof Element && e.target.closest("button, a, input, textarea, select")) return;
      pull.current = { id: e.pointerId, from: e.clientY, last: { y: e.clientY, at: e.timeStamp }, speed: 0, on: false };
    },
    onPointerMove: (e) => {
      const p = pull.current;
      const el = sheet.current;
      if (!p || !el || e.pointerId !== p.id) return;
      const by = e.clientY - p.from;
      if (!p.on) {
        if (Math.abs(by) < START_PX) return;
        p.on = true;
        // From here the finger has the sheet, also when it leaves the sheet's top.
        e.currentTarget.setPointerCapture?.(e.pointerId);
        el.style.transition = "none";
      }
      const dt = Math.max(1, e.timeStamp - p.last.at);
      p.speed = (e.clientY - p.last.y) / dt;
      p.last = { y: e.clientY, at: e.timeStamp };
      // Up there is no room: it gives a little and holds.
      el.style.translate = `0 ${by > 0 ? by : -Math.sqrt(-by)}px`;
    },
    onPointerUp: (e) => {
      const p = pull.current;
      if (!p || e.pointerId !== p.id) return;
      if (!p.on) return void (pull.current = null);
      settle(goesAway(e.clientY - p.from, sheet.current?.offsetHeight ?? 0, p.speed));
    },
    onPointerCancel: (e) => {
      if (pull.current?.id === e.pointerId) settle(false);
    },
  };
}
