import type { ReactNode } from "react";
import "../../look.css";
import { Sentence } from "./Lines.tsx";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { cn } from "@/lib/utils";

/**
 * What an empty list says: one line (EMPTY in state/words.ts) and the one next step, as a button. `hint` is a second
 * way that no button does ("Or type claude in a folder on your computer."). A screen that has nothing else (`whole`) has that
 * line in the serif and the moon at its end, where Home and New session have theirs: from one to the other the line and
 * the moon stay. A part of a screen says it in plain words. No icon: the moon is the app's one ornament.
 */
export function EmptyState({ title, hint, action, whole = false, className }: { title: string; hint?: string; action?: ReactNode; whole?: boolean; className?: string }) {
  return (
    <Empty data-slot="empty-state" className={cn("flex-none items-start justify-start rounded-none p-0 text-left text-pretty md:p-0", whole ? "gap-7 pt-3.5 md:pt-[15px]" : "gap-5 py-4 appear", className)}>
      <EmptyHeader className="w-full max-w-none items-start gap-2 text-left">
        {whole ? (
          // As MoonLine draws it (Ground.tsx); the screen's heading is in its top bar already.
          <div className="relative w-full">
            <EmptyTitle className="lf-line">
              <Sentence text={title} />
            </EmptyTitle>
            <div aria-hidden="true" data-slot="moon" className="lf-moon" />
          </div>
        ) : (
          <EmptyTitle className="type-big font-semibold tracking-[-0.008em]">
            <Sentence text={title} />
          </EmptyTitle>
        )}
        {hint ? (
          <EmptyDescription className={cn("type-read", whole ? "relative z-[1] mt-2.5 ml-1 max-w-[min(32em,calc(100%-118px))] text-foreground md:mt-3.5 md:ml-0" : "max-w-[34em]")}>
            <Sentence text={hint} />
          </EmptyDescription>
        ) : null}
      </EmptyHeader>
      {action ? <EmptyContent className={cn("relative z-[1] w-auto max-w-none items-start", whole && "ml-1 md:ml-0")}>{action}</EmptyContent> : null}
    </Empty>
  );
}
