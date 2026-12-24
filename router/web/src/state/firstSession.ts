import { useLayoutEffect, useRef } from "react";
import type { DeploymentStatus } from "../contract.ts";
import { authApi } from "../api/routes.ts";
import { href, navigate, parseHash } from "../ui/router.ts";
import { app, whenSignedOut, type AppState } from "./app.ts";

// The first session of a workspace opens by itself (contracts/DECISIONS.md D-649): once, and only in the tab that made
// the workspace's first passkey and still shows what to type on the computer.

/** When that passkey was made, by the hub's clock. It lasts as long as the tab, also through the way from /setup to Home. */
const KEY = "lunafold.first-passkey";

function forget(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    // A private window keeps nothing: there the owner opens it with a tap.
  }
}
whenSignedOut(forget);

/** This tab has just made a passkey. While that is the only one, the first session is this tab's to show. */
export async function noteFirstPasskey(): Promise<void> {
  try {
    const { passkeys } = await authApi.passkeys();
    if (passkeys.length === 1) sessionStorage.setItem(KEY, String(passkeys[0]!.createdAt));
  } catch {
    // see above
  }
}

/**
 * The session that opens by itself, if the one that has just come is it. A computer tells the hub of its older sessions
 * too, so one counts only with something new in it. One that a page started has no computer that registered it: its own
 * page shows it.
 */
export function firstSession({ sessions }: Pick<AppState, "sessions">, devices: DeploymentStatus["devices"], since: number): string | null {
  const [only, second] = Object.values(sessions);
  if (!only || second || only.lastActivityAt < since) return null;
  return devices.some((d) => d.kind === "laptop" && d.deviceId === only.registeredByDeviceId) ? only.sessionId : null;
}

/** Whether the owner has something else open over Home, or beside it. */
function elsewhere(): boolean {
  const { newSession, openRequest } = app.get();
  // The address itself: a screen that slides in is not the page's route yet.
  const { parts, query } = parseHash(location.hash);
  return newSession !== null || openRequest !== null || parts.length > 0 || query.toString() !== "" || document.querySelector('[role="dialog"], [role="alertdialog"]') !== null;
}

function since(): number | null {
  try {
    return Number(sessionStorage.getItem(KEY)) || null;
  } catch {
    return null;
  }
}

/** For Home: `firstDay` while it says what to type on the computer, `any` once there is a session. */
export function useFirstSession(firstDay: boolean, any: boolean): void {
  const shown = useRef(false);
  useLayoutEffect(() => {
    const was = shown.current;
    shown.current = firstDay;
    if (!any) return;
    const from = since();
    forget();
    if (!was || from === null || elsewhere()) return;
    const id = firstSession(app.get(), app.get().status?.devices ?? [], from);
    if (id) navigate(href(["s", id]));
  }, [firstDay, any]);
}
