import { useRef, type ReactNode } from "react";
import { CircleCheck, Laptop, Server, type LucideIcon } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import type { Machine } from "../../state/machines.ts";
import { buttonClass, Modal } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { href } from "../router.ts";
import { Disc, QUIET_TEXT } from "../shared/Rack.tsx";
import { AddComputer } from "./AddComputer.tsx";
import { ADD_COMMAND, connectWords, type Connectable } from "./connects.ts";
import { cn } from "@/lib/utils";

/** One way to add a machine, where the sheet has two: what it is for, and its line. */
function Way({ icon, title, what, children }: { icon: LucideIcon; title: string; what: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-3">
      <div className="flex items-center gap-4">
        <Disc icon={icon} />
        <div className="min-w-0">
          <h3 className="type-title">{title}</h3>
          <p className={QUIET_TEXT}>{what}</p>
        </div>
      </div>
      {children}
    </section>
  );
}

const WHAT: Record<Connectable, string> = { computer: "A Mac or a Linux PC", server: "Any Linux machine with Docker" };

function AddServer() {
  return (
    <>
      <CommandLine label="Add a server: command" where="On one of your computers" text={ADD_COMMAND} />
      <p className={QUIET_TEXT}>Put your server's user and address in. It uses your SSH keys.</p>
    </>
  );
}

/**
 * Add a computer, add a server: one line each to copy. The sheet stays open while the line runs over there, and says so
 * as soon as the new machine is connected. A new computer's number is asked for over it (JoinCard.tsx).
 */
export function ConnectSheet({ kinds, machines, onClose }: { kinds: readonly Connectable[]; machines: readonly Machine[]; onClose: () => void }) {
  const known = useRef(new Set(machines.map((m) => m.id)));
  const both = kinds.length > 1;
  const added = machines.filter((m) => m.device !== null && !known.current.has(m.id));
  return (
    <Modal title={connectWords(kinds)} description={`${both ? "" : `${WHAT[kinds[0]!]}. `}One line in a terminal does it. Your files and conversations come along.`} slot="connect-sheet" onClose={onClose}>
      <div className={cn("flex flex-col pt-3", both ? "gap-8" : "gap-5")}>
        {kinds.map((kind) => {
          const line = kind === "computer" ? <AddComputer key={kind} /> : <AddServer key={kind} />;
          return both ? (
            <Way key={kind} icon={kind === "computer" ? Laptop : Server} title={connectWords([kind])} what={WHAT[kind]}>
              {line}
            </Way>
          ) : (
            line
          );
        })}
        <div role="status" data-slot="connect-state" className={cn(QUIET_TEXT, "flex min-h-11 flex-col justify-center gap-2.5")}>
          {added.length === 0
            ? "It shows up here as soon as it is connected."
            : added.map((m) => (
                <div key={m.id} className="flex items-center gap-3 text-foreground appear">
                  <CircleCheck aria-hidden="true" className="size-5 shrink-0 text-brand-text" />
                  <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                    <RemoteText text={m.name} className="font-semibold" /> {m.kind === "computer" ? "is in. Your folder is on its way." : "is connected."}
                  </span>
                  <a href={href(["machines", m.id])} className={buttonClass({ variant: "outline" })}>
                    Open
                  </a>
                </div>
              ))}
        </div>
      </div>
    </Modal>
  );
}
