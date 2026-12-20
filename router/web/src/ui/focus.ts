import type { KeyboardEvent } from "react";

// Where Tab goes inside what keeps the focus: the dialogs of kit.tsx (Modal, ChoiceDialog), the history question
// (more/historyLoss.tsx) and the document over the page (shell/DocLayer.tsx).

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
