import { useEffect, type ReactNode } from "react";
import type { SetupLink } from "../auth/links.ts";
import { completeStepUp, stepUpState } from "../auth/stepUp.ts";
import { app, toast } from "../state/app.ts";
import { useStore } from "../state/store.ts";
import { ApproveScreen } from "./auth/ApproveScreen.tsx";
import { Splash } from "./auth/AuthLayout.tsx";
import { SetupScreen } from "./auth/SetupScreen.tsx";
import { SignInScreen } from "./auth/SignInScreen.tsx";
import { StepUpSheet } from "./auth/StepUpSheet.tsx";
import { DialogHost } from "./dialogs.tsx";
import { Toasts } from "./kit.tsx";
import { AppShell } from "./shell/AppShell.tsx";
import { ScreenBoundary } from "./shell/ScreenBoundary.tsx";
import { Button } from "@/components/ui/button";

// The page: the screen that signs in, or the signed-in app (shell/AppShell.tsx, which has the screens), and over
// either the toasts, the dialogs and the passkey sheet. Each of these parts has its own error boundary: an error
// thrown while one renders leaves the others working.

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
          className="fixed inset-x-3 bottom-[calc(env(safe-area-inset-bottom)+0.75rem)] z-[70] mx-auto flex max-w-md flex-wrap items-center gap-2 rounded-2xl border border-destructive/40 bg-card px-4 py-3 text-sm text-card-foreground shadow-lg"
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
  return (
    <ScreenBoundary
      resetKey={reason}
      fallback={null}
      onError={() => {
        completeStepUp(false);
        toast("The passkey confirmation could not be shown. Try again.", "error", 7000);
      }}
    >
      <StepUpSheet />
    </ScreenBoundary>
  );
}

function PageFailed() {
  return (
    <div data-slot="page-error" role="alert" className="flex min-h-dvh flex-col items-center justify-center gap-3 bg-background p-6 text-center text-sm text-foreground">
      <p className="text-base font-semibold">This page failed to show.</p>
      <p className="max-w-sm text-muted-foreground">A reload usually brings it back.</p>
      <Button onClick={() => location.reload()}>Reload</Button>
    </div>
  );
}

function useThemeAttribute(): void {
  const theme = useStore(app, (s) => s.theme);
  useEffect(() => {
    const root = document.documentElement;
    if (theme === "auto") delete root.dataset.theme;
    else root.dataset.theme = theme;
    const dark = theme === "dark" || (theme === "auto" && window.matchMedia("(prefers-color-scheme: dark)").matches);
    document.querySelector('meta[name="theme-color"]')?.setAttribute("content", dark ? "#0c0919" : "#f6f5fa");
  }, [theme]);
}

export function App({ setup }: { setup: SetupLink | null }) {
  const auth = useStore(app, (s) => s.auth);
  useThemeAttribute();
  // The screens before the app (auth/AuthLayout.tsx) stand alone; the signed-in app is the shell.
  let body: ReactNode;
  if (setup && auth !== "signed_in") body = <SetupScreen link={setup} />;
  else if (auth === "unknown") body = <Splash />;
  else if (auth !== "signed_in") body = <SignInScreen offline={auth === "offline"} />;
  else if (location.pathname === "/approve") body = <ApproveScreen />;
  else body = null;
  return (
    <>
      {/* Another sign-in state is another page: a page that failed gets a fresh start with it. */}
      <ScreenBoundary resetKey={`${auth}:${setup ? "setup" : location.pathname}`} fallback={<PageFailed />}>
        {body ?? <AppShell />}
      </ScreenBoundary>
      <ToastsPart />
      <DialogsPart />
      <StepUpPart />
    </>
  );
}
