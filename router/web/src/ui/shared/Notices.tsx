import { Info } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import type { PlacedWarning } from "../../state/warnings.ts";
import { warningLine, warningWords } from "../../state/warningWords.ts";
import { Sentence } from "./Lines.tsx";
import { cn } from "@/lib/utils";

const LINE = "flex min-w-0 gap-2 [overflow-wrap:anywhere]";
const Mark = () => <Info aria-hidden="true" className="mt-[3px] size-3.5 shrink-0 text-muted-foreground" />;
const More = ({ n }: { n: number }) => (
  <>
    {" "}
    <span className="whitespace-nowrap text-muted-foreground">And {n} more.</span>
  </>
);

/**
 * The hub's warnings where they belong (contracts/DECISIONS.md D-414): on a machine, the hub, a project, a folder, a page
 * of Settings. One quiet line each, with the reason under it: nothing of it needs the owner now. `first` is for a row of a
 * list: the first one in short, and how many more its page has. `lead` is a line of the row's own that comes before them.
 */
export function Notices({ warnings, first = false, lead = null, className }: { warnings: readonly PlacedWarning[]; first?: boolean; lead?: string | null; className?: string }) {
  if (warnings.length === 0 && !lead) return null;
  const shown = first ? warnings.slice(0, lead ? 0 : 1) : warnings;
  const more = warnings.length - shown.length;
  return (
    <ul role="list" aria-label="Good to know" data-slot="notices" className={cn("flex min-w-0 flex-col gap-2 type-quiet", className)}>
      {lead ? (
        <li data-slot="notice-lead" className={LINE}>
          <Mark />
          <span className="min-w-0">
            <Sentence text={`${lead}.`} />
            {first && more > 0 ? <More n={more} /> : null}
          </span>
        </li>
      ) : null}
      {shown.map((w) => {
        const words = warningWords(w);
        return (
          <li key={w.key} data-slot="warning" className={LINE}>
            <Mark />
            <span className="min-w-0">
              <Sentence text={first ? `${words.title}.` : warningLine(words)} />
              {more > 0 ? <More n={more} /> : null}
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
