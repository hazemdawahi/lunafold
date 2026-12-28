import { CircleAlert, CircleCheck, RefreshCw } from "lucide-react";
import { RemoteSentence } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { useStore } from "../../state/store.ts";
import type { WorkspaceLine } from "../../state/upToDate.ts";
import { SlowLine } from "../shared/Lines.tsx";
import { useWorkspaceLine } from "./line.ts";
import { cn } from "@/lib/utils";

const ICONS: Record<WorkspaceLine["tone"], typeof CircleCheck> = { fine: CircleCheck, moves: RefreshCw, person: CircleAlert };

/**
 * The one sentence about the files of all machines (state/upToDate.ts). It has its room from the start: when nobody knows,
 * the room is empty, and nothing under it moves. The copy of last time says nothing here.
 */
export function StateLine({ machines }: { machines: readonly Machine[] }) {
  const first = useStore(app, (s) => s.status === null);
  const { line } = useWorkspaceLine(machines);
  const Icon = line && ICONS[line.tone];
  return (
    // Beside the moon, not over it.
    <div data-slot="workspace-state" data-tone={line?.tone} className="relative z-[1] mt-3 min-h-[1lh] pl-1 type-row font-medium min-[350px]:max-w-[calc(100%-104px)] md:mt-4 md:max-w-[calc(100%-180px)] md:pl-0">
      {line && Icon ? (
        <p className="flex appear gap-2">
          <span className="flex h-[1lh] shrink-0 items-center">
            <Icon aria-hidden="true" strokeWidth={1.8} className={cn("size-5", line.tone === "moves" ? "text-muted-foreground" : "text-brand-text")} />
          </span>
          {line.href ? (
            <a href={line.href} className="relative min-w-0 rounded-sm text-pretty underline decoration-current/40 underline-offset-[3px] outline-none [overflow-wrap:anywhere] after:absolute after:-inset-x-2 after:-inset-y-3 hover:decoration-current focus-visible:ring-[3px] focus-visible:ring-ring/60">
              <RemoteSentence text={line.text} />
            </a>
          ) : (
            <span className="min-w-0 text-pretty [overflow-wrap:anywhere]">
              <RemoteSentence text={line.text} />
            </span>
          )}
        </p>
      ) : (
        <SlowLine active={first} className="justify-start text-left" />
      )}
    </div>
  );
}
