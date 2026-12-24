import { Info } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import type { PlacedWarning } from "../../state/warnings.ts";
import { warningLine, warningWords } from "../../state/warningWords.ts";
import { Sentence } from "./Lines.tsx";
import { cn } from "@/lib/utils";

/**
 * The hub's warnings where they belong (contracts/DECISIONS.md D-414): on a machine, the hub, a project, a folder, a page
 * of Settings. One quiet line each, with the reason under it: nothing of it needs the owner now. `first` is for a row of a
 * list: the first one in short, and how many more its page has.
 */
export function Notices({ warnings, first = false, className }: { warnings: readonly PlacedWarning[]; first?: boolean; className?: string }) {
  if (warnings.length === 0) return null;
  const shown = first ? warnings.slice(0, 1) : warnings;
  const more = warnings.length - shown.length;
  return (
    <ul role="list" aria-label="Good to know" data-slot="notices" className={cn("flex min-w-0 flex-col gap-2 type-quiet", className)}>
      {shown.map((w) => {
        const words = warningWords(w);
        return (
          <li key={w.key} data-slot="warning" className="flex min-w-0 gap-2 [overflow-wrap:anywhere]">
            <Info aria-hidden="true" className="mt-[3px] size-3.5 shrink-0 text-muted-foreground" />
            <span className="min-w-0">
              <Sentence text={first ? `${words.title}.` : warningLine(words)} />
              {more > 0 ? (
                <>
                  {" "}
                  <span className="whitespace-nowrap text-muted-foreground">And {more} more.</span>
                </>
              ) : null}
              {words.detail && !first ? (
                <>
                  {" "}
                  <RemoteText className="block text-muted-foreground" text={words.detail} />
                </>
              ) : null}
            </span>
          </li>
        );
      })}
    </ul>
  );
}
