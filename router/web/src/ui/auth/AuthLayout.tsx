import type { ReactNode } from "react";
import { Logo, Spinner } from "../kit.tsx";
import { cn } from "@/lib/utils";

// The frame of the screens before the app: the first moment of a start, sign-in, setup, and the approval of a
// command-line request. A phone shows one column in the middle of its screen; from 640 px the column is a card in
// the middle of the window, over the landing page's violet glow.

export function AuthLayout({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <main
      data-slot="auth-screen"
      className="relative isolate flex min-h-dvh flex-col items-center justify-center overflow-x-clip bg-background px-5 pt-[calc(env(safe-area-inset-top)+2rem)] pb-[calc(env(safe-area-inset-bottom)+2rem)] text-foreground"
    >
      <div
        aria-hidden="true"
        className="pointer-events-none absolute inset-x-0 top-0 -z-10 h-[34rem] bg-[radial-gradient(ellipse_70%_65%_at_50%_0%,rgb(107_75_216/0.1),transparent_70%)] dark:bg-[radial-gradient(ellipse_70%_65%_at_50%_0%,rgb(126_96_238/0.26),transparent_70%)]"
      />
      <div
        data-slot="auth-card"
        className={cn("flex w-full max-w-[26rem] flex-col gap-6 sm:rounded-3xl sm:border sm:bg-card sm:p-10 sm:shadow-[0_30px_80px_-40px_rgb(107_75_216/0.55)] dark:sm:shadow-[0_30px_90px_-40px_rgb(126_96_238/0.5)]", className)}
      >
        {children}
      </div>
    </main>
  );
}

/** The name as the sidebar writes it; on a light page in the deeper violet, which reads at 4.5 to 1. */
export function Wordmark() {
  return (
    <>
      Luna<span className="text-brand-violet-deep dark:text-brand-lilac">fold</span>
    </>
  );
}

/** Logo, the screen's heading and a line under it. */
export function AuthHeader({ title, logo = 64, children }: { title: ReactNode; logo?: number; children?: ReactNode }) {
  return (
    <div data-slot="auth-header" className="flex flex-col items-center gap-3 text-center">
      <Logo size={logo} />
      <h1 className="text-[26px] leading-8 font-bold tracking-tight">{title}</h1>
      {children ? <p className="text-[15px] leading-6 text-balance text-muted-foreground">{children}</p> : null}
    </div>
  );
}

/** What a failed step says, under the button that started it. */
export function AuthMessage({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="text-center text-sm leading-6 text-muted-foreground">
      {children}
    </p>
  );
}

/** The small print at the foot of a screen. */
export function AuthNote({ children }: { children: ReactNode }) {
  return (
    <p className="text-center text-[13px] leading-5 text-balance text-muted-foreground [&_code]:rounded-md [&_code]:bg-muted [&_code]:px-1.5 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-xs [&_code]:whitespace-nowrap [&_code]:text-foreground">
      {children}
    </p>
  );
}

/** The first moment of a start, while the page asks the router who is signed in. */
export function Splash() {
  return (
    <AuthLayout className="items-center gap-5 text-muted-foreground sm:border-transparent sm:bg-transparent sm:shadow-none dark:sm:shadow-none">
      <Logo size={64} />
      <Spinner />
    </AuthLayout>
  );
}
