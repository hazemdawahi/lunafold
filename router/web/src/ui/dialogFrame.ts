import { useCallback, useState } from "react";
import { atHand, focusIsLost, focusPart } from "./focus.ts";
import { cn } from "@/lib/utils";

// Sheets and dialogs (kitDialogs.tsx, and what looks like them) have one frame: a sheet from the bottom of a phone, a
// dialog in the middle of a wider window. The two looks are the same element under different class names, so a phone
// turned on its side keeps what was typed. Beside the frame, where the focus goes when one closes.

/** Both looks end where the phone's keyboard begins (keyboard.ts sets --app-height and --app-top while it is open). */
export const FRAME = cn(
  "fixed inset-x-0 bottom-[calc(100%-var(--app-top,0px)-var(--app-height,100%))] z-50 flex max-h-[calc(var(--app-height,100dvh)*0.88)] flex-col rounded-t-[30px] bg-popover text-popover-foreground shadow-[inset_0_1px_0_var(--border),var(--pop)] outline-none sheet-motion",
  "md:top-(--app-top,0px) md:m-auto md:h-fit md:max-h-[min(calc(var(--app-height,100dvh)*0.88),46rem)] md:w-[calc(100%-2rem)] md:max-w-[496px] md:rounded-(--radius-panel) md:shadow-[var(--edge),var(--pop)]",
);

/** What had the focus when each dialog opened, by the dialog's element, which stays readable once it is gone. */
const openers = new WeakMap<Element, Element | null>();
const DIALOG = '[role="dialog"], [role="alertdialog"]';
/** The parts of the page around each opener, from the inside out: a row that was deleted leaves the focus to its list. */
const around = new WeakMap<Element, HTMLElement[]>();
const PART = "ul, form, section, main";
function partsAround(el: Element): HTMLElement[] {
  const parts: HTMLElement[] = [];
  for (let at = el.parentElement?.closest<HTMLElement>(PART); at; at = at.parentElement?.closest<HTMLElement>(PART)) parts.push(at);
  return parts;
}
/**
 * The dialog that went last: its opener, and when. A dialog that its answer opens at once (a confirm, then the passkey
 * sheet) finds the focus on nothing, because the button that was answered went with the confirm. It takes the
 * confirm's opener as its own.
 */
let lastGone: { opener: Element | null; at: number } | null = null;
const HANDOFF_MS = 500;

/**
 * Radix gives the focus back only to a trigger of its own, and these dialogs have none: a screen shows them. So a
 * dialog keeps what had the focus when it was first drawn (`opener`), and `frame`, the ref of its element, notes it
 * there for a dialog opened from inside this one, and notes when the dialog goes.
 */
export function useOpener(): { opener: Element | null; frame: (el: HTMLElement | null) => void } {
  const [opener] = useState<Element | null>(() => {
    const at = atHand();
    const from = (at === null || at === document.body) && lastGone !== null && performance.now() - lastGone.at < HANDOFF_MS ? lastGone.opener : at;
    if (from) around.set(from, around.get(from) ?? partsAround(from));
    return from;
  });
  const frame = useCallback(
    (el: HTMLElement | null) => {
      if (el) openers.set(el, opener);
      else lastGone = { opener, at: performance.now() };
    },
    [opener],
  );
  return { opener, frame };
}

/**
 * Gives the focus back to `opener`. When the opener went with a dialog of its own (the answer of a confirm that opened
 * the passkey sheet), the focus goes where that dialog would have given it back; when it went with its row, to the list.
 */
export function focusBack(opener: Element | null): void {
  let at = opener;
  for (let hops = 0; at && hops < 8; hops++) {
    if (at.isConnected) {
      if (at instanceof HTMLElement && at !== document.body) at.focus({ preventScroll: true });
      return;
    }
    const dialog = at.closest(DIALOG);
    if (!dialog) {
      const part = around.get(at)?.find((p) => p.isConnected);
      if (part) focusPart(part);
      return;
    }
    at = openers.get(dialog) ?? null;
  }
}

/** For a dialog that goes. One that came in its place may have the focus already, in a field of its own: it stays there. */
export function useGiveFocusBack(): { frame: (el: HTMLElement | null) => void; giveBack: (e: Event) => void } {
  const { opener, frame } = useOpener();
  const giveBack = useCallback(
    (e: Event) => {
      e.preventDefault();
      if (focusIsLost()) focusBack(opener);
    },
    [opener],
  );
  return { frame, giveBack };
}
