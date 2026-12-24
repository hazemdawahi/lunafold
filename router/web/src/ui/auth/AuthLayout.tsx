import type { ReactNode } from "react";
import { Light, PANEL } from "../shared/Ground.tsx";
import { usePageName } from "../shell/pageName.ts";
import { cn } from "@/lib/utils";

// The frame of the screens before the app: sign-in, setup, and the approval of a command-line request. The moon, the
// screen's title, and one violet button. What has to be read or filled in stands on a panel.

/**
 * The moon stands where the opening's does, so that it stays there when the sign-in comes. On a screen with a panel under
 * it (`tall`) it goes up, and moon and panel are in the middle of the window together.
 */
export function AuthLayout({ tall = false, children, className }: { tall?: boolean; children: ReactNode; className?: string }) {
  return (
    <main data-slot="auth-screen" className="fixed inset-x-0 top-(--app-top,0px) h-(--app-height,100dvh) overflow-hidden bg-background text-foreground">
      <Light />
      <div data-slot="page-scroll" className="relative h-full overflow-y-auto overscroll-contain">
        {/* The moon's light makes a narrow page no wider. */}
        <div className="overflow-x-clip">
          <div
            data-slot="auth-card"
            className={cn(
              "mx-auto flex w-full max-w-[26.5rem] flex-col items-center gap-6 px-(--gutter) pb-[calc(env(safe-area-inset-bottom)+2.5rem)] [@media(height<=640px)]:gap-5 [@media(height<=640px)]:pt-[calc(env(safe-area-inset-top)+3.5rem)]",
              tall ? "pt-[calc(env(safe-area-inset-top)+max(4rem,50dvh-20rem))]" : "pt-[calc(env(safe-area-inset-top)+max(5.5rem,41dvh-9.5rem))]",
              className,
            )}
          >
            {children}
          </div>
        </div>
      </div>
    </main>
  );
}

/**
 * The moon, and under it the screen's title and a line. The opening's moon goes to this place (ui/opening.ts). `page` is
 * what the browser's tab says, where the title is the app's own name.
 */
export function AuthHeader({ title, page = title, children }: { title: string; page?: string; children?: ReactNode }) {
  usePageName(page);
  return (
    <div data-slot="auth-header" className="flex flex-col items-center text-center">
      <div aria-hidden="true" data-slot="moon" className="lf-moon mb-14 [@media(height<=640px)]:mb-9 md:mb-16" style={{ position: "relative", inset: "auto" }} />
      <h1 tabIndex={-1} className="relative z-[1] type-big font-semibold tracking-[-0.008em] outline-none">
        {title}
      </h1>
      {children ? <p className="relative z-[1] mt-1.5 max-w-[24em] type-read text-balance">{children}</p> : null}
    </div>
  );
}

/** What has to be read, filled in or answered: a panel. */
export function AuthPanel({ className, children }: { className?: string; children: ReactNode }) {
  return <div className={cn(PANEL, "flex w-full flex-col gap-4 p-5", className)}>{children}</div>;
}

/** What a failed step says, under the button that started it. */
export function AuthMessage({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="relative z-[1] text-center type-quiet text-balance">
      {children}
    </p>
  );
}

/** The small print at the foot of a screen. */
export function AuthNote({ children }: { children: ReactNode }) {
  return <p className="relative z-[1] max-w-[26em] text-center type-quiet text-balance [&_code]:font-mono [&_code]:text-[0.92em] [&_code]:font-medium [&_code]:whitespace-nowrap">{children}</p>;
}
