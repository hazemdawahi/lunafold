import { useEffect, type KeyboardEvent as ReactKeyboardEvent, type RefObject } from "react";

/** What a list's rows are to the arrow keys: the link or the button of each row, not what else can be pressed in it. */
const ROWS = '[data-row-link], [data-slot="file-row"], [data-slot="menu-row"], [data-slot="collapsible-trigger"]';

type Key = Pick<KeyboardEvent, "key" | "altKey" | "ctrlKey" | "metaKey" | "shiftKey" | "defaultPrevented" | "preventDefault">;

/** Up and down through the rows of `list`; from something that is no row the arrow down goes to the first one. */
function move(e: Key, list: HTMLElement): void {
  if ((e.key !== "ArrowDown" && e.key !== "ArrowUp") || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || e.defaultPrevented) return;
  const rows = [...list.querySelectorAll<HTMLElement>(ROWS)].filter((el) => el.getClientRects().length > 0);
  const at = rows.indexOf(document.activeElement as HTMLElement);
  if (at < 0 && e.key === "ArrowUp") return;
  const to = rows[at < 0 ? 0 : at + (e.key === "ArrowDown" ? 1 : -1)];
  if (!to) return;
  e.preventDefault();
  to.focus({ focusVisible: true });
}

/**
 * The arrow keys of a list, as `onKeyDown` of what holds it; Tab goes on as always. The rows are the ones in it, or in
 * the part of it that is marked with `data-rows` (a search field stands over the list).
 */
export function moveWithArrows(e: ReactKeyboardEvent<HTMLElement>): void {
  move(e, e.currentTarget.querySelector<HTMLElement>("[data-rows]") ?? e.currentTarget);
}

/** The arrow keys of a menu in a dialog, whose frame has the focus when it opens. `list` holds the rows. */
export function useMenuArrows(list: RefObject<HTMLElement | null>): void {
  useEffect(() => {
    const dialog = list.current?.closest<HTMLElement>('[role="dialog"]');
    if (!dialog) return;
    const onKey = (e: KeyboardEvent) => void (list.current && move(e, list.current));
    dialog.addEventListener("keydown", onKey);
    return () => dialog.removeEventListener("keydown", onKey);
  }, [list]);
}
