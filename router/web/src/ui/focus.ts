import { useLayoutEffect, useRef, type KeyboardEvent, type RefObject } from "react";

// Where Tab goes inside what keeps the focus: the dialogs of kit.tsx (Modal, ChoiceDialog), a question with a button of
// its own (machines/QuestionDialog.tsx) and the document over the page (shell/DocLayer.tsx).

/** Nothing has the focus: what had it is gone. Whoever gives it back asks this first, as something new may have it. */
export const focusIsLost = (): boolean => document.activeElement === null || document.activeElement === document.body;

/** It has the focus, and is out of sight or takes none any more: the browser lets go of it a moment later. */
const letsGo = (el: Element | null): boolean => el instanceof HTMLElement && (el.getClientRects().length === 0 || el.matches(":disabled"));

/**
 * Gives the focus to a part of the page. One that takes none by itself (a list, a form, a whole screen) has it until it
 * moves on: the keyboard goes on from there, and nothing is drawn around what nobody can press. A part that is no box of
 * its own (`contents`) can have none: the one around it has it then.
 */
export function focusPart(part: HTMLElement): void {
  let el = part;
  while (el.parentElement && getComputedStyle(el).display === "contents") el = el.parentElement;
  if (el.tabIndex < 0 && !el.hasAttribute("tabindex")) {
    el.tabIndex = -1;
    el.style.outline = "none";
    const over = () => {
      el.removeAttribute("tabindex");
      el.style.outline = "";
    };
    el.addEventListener("blur", over, { once: true });
  }
  el.focus({ preventScroll: true });
}

/**
 * For a part of the page whose own buttons go when one is pressed: a question that is answered, a row that is removed, a
 * form that is saved. The focus would fall to the start of the page with them. It goes to what `next` finds instead, or to
 * the part itself, so that a keyboard goes on from there and a screen reader says what stands there now: give the part a
 * name. Whoever pressed with a finger or a mouse keeps the page as it is: it only takes the focus from a button of its
 * own. The component that calls it is the one that draws the part anew. `given`: the ref that the part has already.
 */
export function useFocusKept<T extends HTMLElement>(next?: (part: T) => HTMLElement | null | undefined, given?: RefObject<T | null>): RefObject<T | null> {
  const own = useRef<T>(null);
  const part = given ?? own;
  const find = useRef(next);
  find.current = next;
  // While React draws anew, what goes is still there and has the focus.
  const had = part.current?.contains(document.activeElement) === true;
  useLayoutEffect(() => {
    const el = part.current;
    if (!had || !el || !(focusIsLost() || letsGo(document.activeElement))) return;
    focusPart(find.current?.(el) ?? el);
  });
  return part;
}

const CONTROL = 'a[href], button, input, select, textarea, summary, [role="button"], [tabindex]:not([tabindex="-1"])';
/**
 * The control that was pressed last, until a key is pressed. Safari gives a pressed button no focus: the page has it, or
 * a part around the button, and nothing else says what opened a dialog.
 */
let pressed: HTMLElement | null = null;
if (typeof document !== "undefined") {
  document.addEventListener("click", (e) => void (pressed = e.target instanceof Element ? e.target.closest<HTMLElement>(CONTROL) : null), true);
  document.addEventListener("keydown", () => void (pressed = null), true);
}

/** What the owner is at: what has the focus, or what he has just pressed where that got none. */
export function atHand(): Element | null {
  const at = document.activeElement;
  return pressed && (focusIsLost() || at?.contains(pressed)) ? pressed : at;
}

/** The question that waits next in a session: for whoever has just answered the one before it with the keyboard. */
export function nextAsk(answered: HTMLElement): HTMLElement | undefined {
  const all = answered.closest(".session")?.querySelectorAll<HTMLElement>('[data-slot="card"][data-asks] h3') ?? [];
  return [...all].find((title) => !title.closest("[hidden]"));
}

const TAB_STOPS = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex="-1"])';

/**
 * The controls Tab stops at, in the order of the page. Links count in every browser (Safari's own Tab passes them by).
 * A group of radio buttons is one stop, as the browser makes it: the chosen one, or the first while none is.
 */
export function tabStops(root: HTMLElement): HTMLElement[] {
  const shown = (el: HTMLElement) => el.tabIndex >= 0 && el.getClientRects().length > 0 && getComputedStyle(el).visibility === "visible" && !el.closest("[inert]");
  const all = [...root.querySelectorAll<HTMLElement>(TAB_STOPS)].filter(shown);
  return all.filter((el) => {
    if (!(el instanceof HTMLInputElement) || el.type !== "radio" || !el.name) return true;
    const group = all.filter((o): o is HTMLInputElement => o instanceof HTMLInputElement && o.type === "radio" && o.name === el.name);
    return el.checked || (!group.some((o) => o.checked) && group[0] === el);
  });
}

/** Where Tab goes from `at`: the next stop after it in the page's order (before it with Shift), round the ends. */
export function nextStop(stops: HTMLElement[], at: Element | null, back: boolean): HTMLElement | undefined {
  const here = at ? stops.indexOf(at as HTMLElement) : -1;
  if (here >= 0) return stops[(here + (back ? stops.length - 1 : 1)) % stops.length];
  // The focus is on something that is no stop (the dialog itself, a piece of text): go by its place in the page.
  if (!back) {
    const after = at ? stops.findIndex((s) => at.compareDocumentPosition(s) & Node.DOCUMENT_POSITION_FOLLOWING) : 0;
    return stops[after < 0 ? 0 : after];
  }
  const before = at ? stops.filter((s) => s.compareDocumentPosition(at) & Node.DOCUMENT_POSITION_FOLLOWING && !s.contains(at)) : [];
  return before[before.length - 1] ?? stops[stops.length - 1];
}

/** Tab as the keyboard means it: with Option (Safari's Tab to buttons and links), not with Control or Command. */
export function isTab(e: { key: string; ctrlKey: boolean; metaKey: boolean }): boolean {
  return e.key === "Tab" && !e.ctrlKey && !e.metaKey;
}

/**
 * For a dialog's element, as `onKeyDownCapture`: Option+Tab goes round inside it, as Tab does. Safari moves the
 * focus to buttons and links with Option+Tab (Tab alone stops at fields), and Radix's focus trap hears Tab only
 * without Option: without this the focus leaves a dialog at its last button, and the buttons before the one it opens
 * on are out of reach going forward.
 */
export function optionTabInside(e: KeyboardEvent<HTMLElement>): void {
  if (!isTab(e) || !e.altKey) return;
  const to = nextStop(tabStops(e.currentTarget), document.activeElement, e.shiftKey);
  if (!to) return;
  e.preventDefault();
  // Moved by the keyboard, so it shows its ring: Safari would take a script's focus as not visible when the focus
  // came into the dialog without the keyboard (the dialog's first focus after a click).
  to.focus({ focusVisible: true });
}
