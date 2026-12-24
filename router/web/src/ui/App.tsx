import { useEffect, useLayoutEffect, type ReactNode } from "react";
import type { SetupLink } from "../auth/links.ts";
import { completeStepUp, stepUpState } from "../auth/stepUp.ts";
import { app, toast, type Theme } from "../state/app.ts";
import { joins, joinShown, watchJoins } from "../state/joins.ts";
import { useStore } from "../state/store.ts";
import { Splash } from "./auth/Splash.tsx";
import { DialogHost } from "./dialogs.tsx";
import { Toasts } from "./kit.tsx";
import { endOpening } from "./opening.ts";
import { AppShell } from "./shell/AppShell.tsx";
import { part } from "./shell/part.tsx";
import { ScreenBoundary } from "./shell/ScreenBoundary.tsx";
import { Button } from "@/components/ui/button";

// The page: the screen that signs in, or the signed-in app (shell/AppShell.tsx, which has the screens), and over
// either the toasts, the dialogs and the passkey sheet. Each of these parts has its own error boundary: an error
// thrown while one renders leaves the others working.

// Signing in, setting up and the unlock are one download of their own: a page that is signed in starts without it, and
// has it once it is idle (warmApp).
const auth = () => import("./shell/parts/auth.ts");
export const SignInScreen = part(auth, (m) => m.SignInScreen, Splash);
const SetupScreen = part(auth, (m) => m.SetupScreen, Splash);
const ApproveScreen = part(auth, (m) => m.ApproveScreen, Splash);
const StepUpSheet = part(auth, (m) => m.StepUpSheet, () => null);
const JoinCard = part(() => import("./machines/JoinCard.tsx"), (m) => m.JoinCard, () => null);

/** A toast that cannot be shown is dropped; the next change of the list shows the toasts again. */
function ToastsPart() {
  const shown = useStore(app, (s) => s.toasts.map((t) => t.id).join(" "));
  return (
    <ScreenBoundary resetKey={shown} fallback={null}>
      <Toasts />
    </ScreenBoundary>
  );
}

/** A dialog that cannot be shown says so at the foot of the page; whatever asked the question goes on waiting. */
function DialogsPart() {
  return (
    <ScreenBoundary
      resetKey=""
      fallback={(retry) => (
        <div
          data-slot="part-error"
          role="alert"
          className="fixed inset-x-3 bottom-[calc(env(safe-area-inset-bottom)+0.75rem)] z-[70] mx-auto flex max-w-md flex-wrap items-center gap-2 rounded-[20px] bg-popover px-4 py-3 type-quiet text-popover-foreground shadow-[var(--edge),var(--pop)]"
        >
          <p className="min-w-0 flex-1 basis-40">A dialog failed to show. The rest of the app still works.</p>
          <Button variant="outline" size="sm" onClick={retry}>
            Try again
          </Button>
          <Button size="sm" onClick={() => location.reload()}>
            Reload
          </Button>
        </div>
      )}
    >
      <DialogHost />
    </ScreenBoundary>
  );
}

/** A passkey sheet that cannot be shown cancels its request, so the action that asked ends instead of hanging. */
function StepUpPart() {
  const reason = useStore(stepUpState, (s) => s.request?.reason ?? "");
  const asked = useStore(stepUpState, (s) => s.request !== null);
  if (!asked) return null;
  return (
    <ScreenBoundary
      resetKey={reason}
      fallback={null}
      onError={() => {
        completeStepUp(false);
        toast("The unlock could not be shown. Try again.", "error");
      }}
    >
      <StepUpSheet />
    </ScreenBoundary>
  );
}

/** A computer that asks to join shows by itself, on every signed-in page. While the owner unlocks something it waits. */
function JoinPart() {
  useEffect(watchJoins, []);
  const join = useStore(joins, joinShown);
  const unlocks = useStore(stepUpState, (s) => s.request !== null);
  if (!join || unlocks) return null;
  return (
    <ScreenBoundary resetKey={join.requestId} fallback={null}>
      <JoinCard key={join.requestId} join={join} />
    </ScreenBoundary>
  );
}

function PageFailed() {
  return (
    <div data-slot="page-error" role="alert" className="flex min-h-dvh flex-col items-center justify-center gap-3 bg-background p-6 text-center type-row text-foreground">
      <p className="type-title">This page failed to show.</p>
      <p className="max-w-sm text-muted-foreground">A reload usually brings it back.</p>
      <Button onClick={() => location.reload()}>Reload</Button>
    </div>
  );
}

/** What colours the bar of the browser, or of the installed app, over the page: index.html has the ground's of both themes. */
const bars = [...document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')].map((bar) => ({ bar, theme: bar.media.includes("dark") ? "dark" : "light", color: bar.content }));

/** Puts the theme on the page: before the first render (main.tsx), so that nothing flashes, and at each change. */
export function applyTheme(theme: Theme): void {
  const root = document.documentElement;
  if (theme === "auto") delete root.dataset.theme;
  else root.dataset.theme = theme;
  // One that was chosen holds for the bar over the page too, whatever the system has.
  for (const { bar, color } of bars) bar.content = bars.find((b) => b.theme === theme)?.color ?? color;
}

export function App({ setup }: { setup: SetupLink | null }) {
  const state = useStore(app, (s) => s.auth);
  // The copy of last time is on the screen while the hub has not answered, and stays there while it cannot be reached.
  const stale = useStore(app, (s) => s.stale);
  const theme = useStore(app, (s) => s.theme);
  useEffect(() => applyTheme(theme), [theme]);
  // What index.html shows until a screen stands ends with the first one, before it is painted.
  useLayoutEffect(endOpening, []);
  // The screens before the app (auth/AuthLayout.tsx) stand alone; the signed-in app is the shell.
  let body: ReactNode;
  const shown = state === "signed_in" || (stale && state !== "signed_out");
  if (setup && state !== "signed_in") body = <SetupScreen link={setup} />;
  else if (location.pathname === "/approve" && state === "signed_in") body = <ApproveScreen />;
  else if (location.pathname !== "/approve" && shown) body = null;
  else if (state === "unknown") body = <Splash />;
  else body = <SignInScreen offline={state === "offline"} />;
  return (
    <>
      {/* Another sign-in state is another page: a page that failed gets a fresh start with it. The answer of the hub to
          a page that shows its copy of last time is not one. */}
      <ScreenBoundary resetKey={`${shown ? "signed_in" : state}:${setup ? "setup" : location.pathname}`} fallback={<PageFailed />}>
        {body ?? <AppShell />}
      </ScreenBoundary>
      <ToastsPart />
      <DialogsPart />
      <JoinPart />
      <StepUpPart />
    </>
  );
}
