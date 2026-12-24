import { useRef } from "react";
import { CircleCheck, Laptop, Server, type LucideIcon } from "lucide-react";
import { RemoteText } from "../../render/remoteText.tsx";
import type { Machine } from "../../state/machines.ts";
import { buttonClass, Modal } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { href } from "../router.ts";
import { Disc, QUIET_TEXT } from "../shared/Rack.tsx";
import { ADD_COMMAND, joinCommand, type Connectable } from "./connects.ts";
import { cn } from "@/lib/utils";

/** One way to add a machine: what it is for, the line itself, and where to type it. */
function Way({ icon, title, what, where, command, note }: { icon: LucideIcon; title: string; what: string; where: string; command: string; note?: string }) {
  return (
    <section aria-label={title} className="flex min-w-0 flex-col gap-3">
      <div className="flex items-center gap-4">
        <Disc icon={icon} />
        <div className="min-w-0">
          <h3 className="type-title">{title}</h3>
          <p className={QUIET_TEXT}>{what}</p>
        </div>
      </div>
      <CommandLine label={`${title}: command`} where={where} text={command} />
      {note ? <p className={QUIET_TEXT}>{note}</p> : null}
    </section>
  );
}

/**
 * Add a computer, add a server: one line each to copy. The sheet stays open while the line runs over there, and says so
 * as soon as the new machine is connected.
 */
export function ConnectSheet({ kinds, machines, onClose }: { kinds: readonly Connectable[]; machines: readonly Machine[]; onClose: () => void }) {
  const known = useRef(new Set(machines.map((m) => m.id)));
  const added = machines.filter((m) => m.device !== null && !known.current.has(m.id));
  return (
    <Modal title="Connect a machine" description="One line in a terminal does it. Your folders, your sessions and your setup come along." slot="connect-sheet" onClose={onClose}>
      <div className="flex flex-col gap-8 pt-3">
        {kinds.includes("computer") ? <Way icon={Laptop} title="Add a computer" what="A Mac, a Linux PC or a Windows PC" where="On the new computer" command={joinCommand()} /> : null}
        {kinds.includes("server") ? (
          <Way icon={Server} title="Add a server" what="Any Linux machine with Docker" where="On one of your computers" command={ADD_COMMAND} note="Put your server's user and address in. It uses your SSH keys." />
        ) : null}
        <div role="status" data-slot="connect-state" className={cn(QUIET_TEXT, "flex min-h-11 flex-col justify-center gap-2.5")}>
          {added.length === 0
            ? "It shows up here as soon as it is connected."
            : added.map((m) => (
                <div key={m.id} className="flex items-center gap-3 text-foreground appear">
                  <CircleCheck aria-hidden="true" className="size-5 shrink-0 text-brand-text" />
                  <span className="min-w-0 flex-1 truncate">
                    <RemoteText text={m.name} className="font-semibold" /> is connected.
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
