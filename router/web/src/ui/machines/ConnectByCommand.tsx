import { useRef } from "react";
import { CircleCheck, Laptop, Server } from "lucide-react";
import type { JoinRequest } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { joins } from "../../state/joins.ts";
import type { Machine } from "../../state/machines.ts";
import { useStore } from "../../state/store.ts";
import { buttonClass, Modal } from "../kit.tsx";
import { CommandLine, JoinAsks } from "../more/CopyLine.tsx";
import { href } from "../router.ts";
import { ASK } from "../shared/Ask.tsx";
import { QUIET_TEXT } from "../shared/Rack.tsx";
import { openInPlace, SheetLine, Way } from "./ConnectSheet.tsx";
import { ADD_COMMAND, joinCommand } from "./connects.ts";
import { cn } from "@/lib/utils";

/** A computer that asks to join, by its name: this page says so, and has nothing to press. */
function JoinOnComputer({ join }: { join: JoinRequest }) {
  return (
    <section data-slot="join-asks" className={cn(ASK, "appear flex min-w-0 flex-col gap-2 rounded-[26px] p-5")}>
      <h3 className="type-title [overflow-wrap:anywhere]">
        <RemoteText text={join.name} /> wants to join
      </h3>
      <JoinAsks />
    </section>
  );
}

/**
 * "Connect a machine" with a list of machines (contracts/trust.md §15, §17): two commands, and nothing to press. The yes is given
 * on one of the owner's computers, never here. The sheet stays open while a command runs, and says who asks and who is in.
 */
export function ConnectByCommand({ machines, onClose }: { machines: readonly Machine[]; onClose: () => void }) {
  const workspace = useStore(app, (s) => s.status?.spaces[0]?.name ?? "");
  const asking = useStore(joins, (s) => s.list);
  const seen = machines.filter((m) => m.device !== null && m.device.lastSeenAt !== null);
  const known = useRef(new Set(seen.map((m) => m.id)));
  const added = seen.filter((m) => !known.current.has(m.id));
  return (
    <Modal title="Connect a machine" description="One command in a terminal does it. Your files come along." slot="connect-sheet" onClose={onClose}>
      <div className="flex flex-col gap-8 pt-3">
        {asking.map((j) => (
          <JoinOnComputer key={j.requestId} join={j} />
        ))}
        <Way icon={Laptop} title="Add a computer" what="A Mac, a Windows PC or a Linux computer">
          <CommandLine label="Add a computer: command" where="On the new computer" text={joinCommand(workspace)} />
          <p className={QUIET_TEXT}>Sign in to Cloudflare there when it asks. Then say yes on one of your computers.</p>
        </Way>
        <Way icon={Server} title="Add a server" what="A Linux server with Docker">
          <CommandLine label="Add a server: command" where="On one of your computers" text={ADD_COMMAND} />
          <p className={QUIET_TEXT}>Put your server's user and address in. Your computer asks for your yes.</p>
        </Way>
        <div role="status" data-slot="connect-state" className={cn(QUIET_TEXT, "flex min-h-11 flex-col justify-center gap-2.5")}>
          {added.map((m) => (
            <SheetLine key={m.id} icon={CircleCheck}>
              <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
                <RemoteText text={m.name} className="font-semibold" /> {m.kind === "computer" ? "is in. Your folder is on its way." : "is connected."}
              </span>
              <a href={href(["machines", m.id])} onClick={openInPlace} className={buttonClass({ variant: "outline" })}>
                Open
              </a>
            </SheetLine>
          ))}
          {added.length === 0 ? "It shows up here as soon as it is connected." : null}
        </div>
      </div>
    </Modal>
  );
}
