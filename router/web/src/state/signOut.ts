import { isApiError } from "../api/errors.ts";
import { authApi } from "../api/routes.ts";

// A sign-out that the owner asked for holds at once, here and in the other tabs of this browser (state/app.ts leave).
// The hub hears of it as soon as it can be reached; until then a mark in the browser says that it has not. While the mark
// is there the page opens on the sign-in, though the browser's cookie may still be good (contracts/auth.md §5).

/** The mark in `localStorage`. Every other tab sees it come. */
export const LEAVING_KEY = "lunafold.leaving";

let left = false;
/** He has signed this browser out: what he typed and never saved goes with that, and nobody writes it down again. */
export const hasLeft = (): boolean => left;

/** Whether the hub has yet to hear of a sign-out. */
export function hubWaits(): boolean {
  try {
    return localStorage.getItem(LEAVING_KEY) !== null;
  } catch {
    return false;
  }
}

function unmark(): void {
  try {
    localStorage.removeItem(LEAVING_KEY);
  } catch {
    // storage is blocked
  }
}

/** He signs out, in this tab or (`elsewhere`) in another one, which has set the mark. */
export function noteLeaving(elsewhere = false): void {
  left = true;
  if (elsewhere) return;
  try {
    localStorage.setItem(LEAVING_KEY, "1");
  } catch {
    // Storage is blocked: a hub that cannot be reached now is not told later.
  }
}

/** Somebody has signed in here again. */
export function noteBack(): void {
  left = false;
  unmark();
}

let first: () => Promise<void> = () => Promise.resolve();
/** What this browser ends before its sign-in does: its notifications, where the page has any (state/ours.ts). */
export function beforeLogout(end: () => Promise<void>): void {
  first = end;
}

let telling: Promise<boolean> | null = null;
/** Ends the sign-in at the hub, and before it this browser's notifications (push.md §8). False when the hub could not be reached. */
export function tellHub(): Promise<boolean> {
  telling ??= first()
    .then(() => authApi.logout())
    .then(
      () => true,
      // It has ended there already.
      (e: unknown) => isApiError(e, "unauthorized"),
    )
    .then((told) => {
      telling = null;
      if (told) unmark();
      return told;
    });
  return telling;
}

/** Before a new sign-in is asked for: the answer to an old sign-out would take the new cookie away. */
export async function oldSignInEnded(): Promise<void> {
  if (telling || hubWaits()) await tellHub();
}
