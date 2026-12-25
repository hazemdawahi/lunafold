import { Moon } from "lucide-react";
import { Sentence } from "../shared/Lines.tsx";
import { Making } from "../shared/Making.tsx";
import type { Now } from "./now.ts";
import { cn } from "@/lib/utils";

/**
 * What a machine does now, with the gold line under it while something is being made there. Its parent is `relative`.
 * In a row of a list it is one line, and a long title ends in "…". `whole` is for the head of the machine's own page:
 * there it has the room, and says all of it on two lines, as a line that `wraps` does everywhere.
 */
export function NowLine({ now, whole = now.wraps ?? false }: { now: Now; whole?: boolean }) {
  return (
    <>
      <span className={cn(whole ? "block [overflow-wrap:anywhere]" : "flex min-w-0 items-center", now.wraps && "text-balance", now.failed && "text-destructive")}>
        {now.asleep ? <Moon aria-hidden="true" className={cn("mr-1.5 size-[15px] shrink-0", whole && "mb-0.5 inline-block align-middle")} /> : null}
        {/* Drawn anew when the words change, so that the new ones fade in. The line of the row is theirs, not the moon's. */}
        <span key={now.text} className={cn("appear", !whole && "min-w-0 self-baseline truncate")}>
          <Sentence text={now.text} />
        </span>
        {/* On two lines the break is at the space before it: "needs you" stays together. */}
        {now.needs && whole ? " " : null}
        {now.needs ? (
          <span data-slot="needs-you" className={cn("text-brand-text", whole ? "whitespace-nowrap" : "shrink-0 whitespace-pre")}>
            {whole ? now.needs : ` ${now.needs}`}
          </span>
        ) : null}
      </span>
      {now.making ? <Making className="absolute inset-x-0 top-full mt-[7px]" /> : null}
    </>
  );
}
