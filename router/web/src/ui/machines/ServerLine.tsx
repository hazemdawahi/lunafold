import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { useState } from "react";
import { ChevronDown, CircleHelp } from "lucide-react";
import { agreement } from "../../../../../contracts/ts/src/server-add.ts";
import type { EnrollmentCodeResponse, ServerAdd } from "../../contract.ts";
import { Button } from "../kit.tsx";
import { CopyLine } from "../more/CopyLine.tsx";
import { timeWords } from "../more/words.ts";
import { QUIET_TEXT } from "../shared/Rack.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";

/** What the owner agrees to with the line: nobody has pasted it yet, so it names no server (contracts/machine.md §6.8). */
const agreed = (driver: boolean) => agreement(["docker_install", "docker_start", ...(driver ? (["gpu_driver"] as const) : [])], null)!;

/** What the agreement says, and every change of the server behind its "?". */
function Agreed() {
  const [all, setAll] = useState(false);
  const AGREED = agreed(useStore(app, (s) => s.status?.awake?.includes("gpu_driver") === true));
  return (
    <div>
      <div className="flex items-start gap-1">
        <p className="type-quiet flex-1 text-pretty">{AGREED.sentence}</p>
        <Button variant="ghost" size="icon" aria-label="What changes on the server" aria-expanded={all} onClick={() => setAll(!all)} className="-mt-2.5 -mr-2.5 size-11 min-h-0 shrink-0 p-0 text-muted-foreground md:min-h-0">
          <CircleHelp aria-hidden="true" className="size-5" strokeWidth={1.8} />
        </Button>
      </div>
      {all ? (
        <ul data-slot="agreed-changes" className={cn(QUIET_TEXT, "mt-2 flex list-disc flex-col gap-1.5 pl-5 appear")}>
          {AGREED.changes.map((change) => (
            <li key={change}>{change}</li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}

/**
 * The way for a server without SSH: what the owner agrees to, one unlock, and the line to paste in the server's console.
 * `line` is there from the hub's answer until a server has used it, the hour is over or the sheet closes: it has a code in
 * it, so the page keeps it nowhere else. `out` is one that was made before and still counts, as the hub lists it.
 */
export function ServerLine({ line, out, open, onOpen, make }: { line: EnrollmentCodeResponse | null; out: ServerAdd | undefined; open: boolean; onOpen: (open: boolean) => void; make: () => Promise<void> }) {
  return (
    <Collapsible open={open} onOpenChange={onOpen} data-slot="server-line" className="flex min-w-0 flex-col">
      <CollapsibleTrigger className="group -mx-3 flex min-h-11 items-center gap-2 rounded-2xl px-3 text-left type-quiet font-medium text-muted-foreground outline-none press-row hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60 focus-visible:ring-inset">
        <span className="min-w-0 flex-1">No SSH? One line for the server itself</span>
        <ChevronDown aria-hidden="true" className="size-4 shrink-0 transition-transform duration-(--motion-base) ease-out-soft group-data-[state=open]:rotate-180" />
      </CollapsibleTrigger>
      <CollapsibleContent className="appear">
        <div className="flex flex-col gap-3 pt-2">
          <Agreed />
          {line?.command ? (
            <div role="status" className="flex flex-col gap-2 appear">
              <CopyLine label="The line for the server" what="Line" text={line.command} cut />
              <p className={QUIET_TEXT}>Works until {timeWords(line.expiresAt)}. Paste it on the server.</p>
            </div>
          ) : (
            <>
              {out ? (
                <p data-slot="line-out" className={QUIET_TEXT}>
                  A line from {timeWords(out.createdAt)} still works, until {timeWords(out.expiresAt)}. A new one ends it.
                </p>
              ) : null}
              <UnlockButton verb="Make the line" reason="Make a line for a new server" run={make} className="self-start max-md:self-stretch" />
            </>
          )}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}
