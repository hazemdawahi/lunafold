import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

const RING = "rounded-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/60";

/** The heading of a part of the first screen. With `to` its words lead to the page with all of it. */
export function Head({ id, to, aside, children }: { id: string; to?: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-4 px-1 pb-2 type-quiet text-muted-foreground md:pb-2.5">
      <h2 id={id} className="font-medium text-foreground">
        {to ? (
          <a href={to} className={cn("relative after:absolute after:-inset-x-2 after:-inset-y-3 hover:underline hover:underline-offset-[3px]", RING)}>
            {children}
          </a>
        ) : (
          children
        )}
      </h2>
      {aside}
    </div>
  );
}
