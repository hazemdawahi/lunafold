import { useEffect, useRef, useState, type MouseEvent, type ReactNode } from "react";
import { CircleCheck, Laptop, LoaderCircle, Server, type LucideIcon } from "lucide-react";
import type { EnrollmentCodeResponse, ServerAdd } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { asksOwner, createServerLine, getsReady, stoppedOnItsWay, unusedLine, useAdds } from "../../state/adds.ts";
import { joins, joinShown } from "../../state/joins.ts";
import type { Machine } from "../../state/machines.ts";
import { withSessions } from "../../state/side.ts";
import { useStore } from "../../state/store.ts";
import { useSettled } from "../hooks.ts";
import { buttonClass, Modal } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { href, navigate } from "../router.ts";
import { ASK } from "../shared/Ask.tsx";
import { Answers, AskWords } from "../shared/Answers.tsx";
import { Disc, QUIET_TEXT } from "../shared/Rack.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { AddComputer, useDoor } from "./AddComputer.tsx";
import { AddAnswers, AddMore, AddTitle } from "./AddWords.tsx";
import { ADD_COMMAND, connectWords, type Connectable } from "./connects.ts";
import { ServerLine } from "./ServerLine.tsx";
import { cn } from "@/lib/utils";

/** One way to add a machine, where the sheet has two: what it is for, and its line. */
export function Way({ icon, title, what, children }: { icon: LucideIcon; title: string; what: string; children: ReactNode }) {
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

const WHAT: Record<Connectable, string> = { computer: "A Mac or a Linux PC", server: "Any Linux server" };

/** Without sessions of our own no agent runs on a server, and no conversation goes there. Where those sleep, none goes anywhere. */
function comesAlong(to: readonly Connectable[]): string {
  if (!app.get().status?.awake?.includes("agent_state")) return "Your files come along.";
  if (withSessions() || !to.includes("server")) return "Your files and conversations come along.";
  return to.includes("computer") ? "Your files come along, to a computer your conversations too." : "Your files come along.";
}

/** The page of a machine takes the place of the sheet's address: the way back does not open the sheet again. */
export function openInPlace(e: MouseEvent<HTMLAnchorElement>): void {
  // A click that opens a tab or a window is the browser's.
  if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  navigate(e.currentTarget.hash, true);
}

/** `children`: the line for a server without SSH, where the hub can make one. */
function AddServer({ children }: { children: ReactNode }) {
  return (
    <>
      <CommandLine label="Add a server: command" where="On one of your computers" text={ADD_COMMAND} />
      <p className={QUIET_TEXT}>Put your server's user and address in. A key or a password works, and Docker comes along on Ubuntu and Debian.</p>
      {children}
    </>
  );
}

/**
 * A server that asks, or an add that stopped. Its answers take no tap in the moment in which it comes, or in which the card
 * of a computer that asks (JoinCard.tsx) goes from over it: until then nobody has seen it.
 */
function AddCard({ add, machines, gone, again }: { add: ServerAdd; machines: readonly Machine[]; gone: (done: Promise<boolean>) => unknown; again?: ReactNode }) {
  const covered = useStore(joins, (s) => joinShown(s) !== null);
  const settled = useSettled(covered ? "" : add.addId);
  const words = useRef<HTMLDivElement>(null);
  const asks = add.state === "asks" && !covered;
  // A question that comes while the sheet is open is read out, and the keyboard goes on at its answers. Not while the owner
  // types the number of a computer over it.
  useEffect(() => {
    if (asks) words.current?.querySelector<HTMLElement>("h3")?.focus({ preventScroll: true });
  }, [asks]);
  return (
    <section ref={words} data-slot="add-card" className={cn(ASK, "appear flex min-w-0 flex-col gap-4 rounded-[26px] p-5")}>
      <AskWords title={<AddTitle add={add} />}>
        <AddMore add={add} machines={machines} className="mt-2" />
      </AskWords>
      <Answers className={cn(!settled && "pointer-events-none")}>
        {again}
        <AddAnswers add={add} gone={gone} />
      </Answers>
    </section>
  );
}

/** What has happened since the sheet is open, in one line each. */
export function SheetLine({ icon: Icon, spins, children }: { icon: LucideIcon; spins?: boolean; children: ReactNode }) {
  return (
    <div className="flex items-center gap-3 text-foreground appear">
      <Icon aria-hidden="true" className={cn("size-5 shrink-0 text-brand-text", spins && "animate-spin motion-reduce:animate-none")} />
      {children}
    </div>
  );
}

/**
 * Add a computer, add a server: one line each to copy, and for a server without SSH one to paste there. The sheet stays
 * open while the line runs over there. A server that used the line asks here, a new computer's number is asked for over it
 * (JoinCard.tsx), and the sheet says when a machine is there.
 */
export function ConnectSheet({ kinds, line: offersLine, machines, onClose }: { kinds: readonly Connectable[]; line: boolean; machines: readonly Machine[]; onClose: () => void }) {
  const adds = useAdds();
  const seen = machines.filter((m) => m.device !== null && m.device.lastSeenAt !== null);
  const known = useRef(new Set(seen.map((m) => m.id)));
  const added = seen.filter((m) => !known.current.has(m.id));
  // The line lives here and nowhere else: it goes with the sheet. Used, over or taken away, the hub's list says so.
  const [line, setLine] = useState<EnrollmentCodeResponse | null>(null);
  const listed = useRef<string | null>(null);
  const ofLine = line ? adds.find((a) => a.addId === line.addId) : undefined;
  if (ofLine) listed.current = ofLine.addId;
  const waits = line !== null && (ofLine ? unusedLine(ofLine) : listed.current !== line.addId);
  const [lineOpen, setLineOpen] = useState(false);
  const door = useDoor();
  const [refused, setRefused] = useState(false);
  const make = async () => {
    setLine(await createServerLine());
    setLineOpen(true);
    setRefused(false);
  };
  const asks = adds.find(asksOwner);
  const ready = adds.filter(getsReady);
  // Once a server is let in here, the way to add another stays away, unless it stops on its way: the sheet is about this one,
  // and opens for the next. A computer can come in all the time.
  const before = useRef(new Set(ready.map((a) => a.addId)));
  const letIn = useRef(false);
  letIn.current = ready.some((a) => a.via === "line" && !before.current.has(a.addId)) || (letIn.current && !adds.some(stoppedOnItsWay));
  const ways = letIn.current ? kinds.filter((kind) => kind !== "server") : kinds;
  // What the sheet is about only grows. A server on its way can be the last that the hub takes, and the title stays as it is.
  const about = useRef(new Set<Connectable>());
  for (const kind of kinds) about.current.add(kind);
  if (adds.length > 0) for (const kind of ["computer", "server"] as const) about.current.add(kind);
  const kindsHere: readonly Connectable[] = about.current.size === 0 ? ["computer", "server"] : [...about.current];
  const title = connectWords(kindsHere);
  // The one way that the title names already has no heading of its own.
  const alone = ways.length === 1 && connectWords(ways) === title;
  const answered = async (done: Promise<boolean>) => {
    if (!(await done)) return;
    setRefused(true);
    setLineOpen(true);
  };
  const came = added.map((m) => (
    <SheetLine key={m.id} icon={CircleCheck}>
      <span className="min-w-0 flex-1">
        <span className="block [overflow-wrap:anywhere]">
          <RemoteText text={m.name} className="font-semibold" /> {m.kind === "computer" ? "is in. Your folder is on its way." : "is connected."}
        </span>
        {withSessions() && m.device?.addedVia === "line" && !m.device.agents.some((a) => a.ok) ? "Its console now opens the sign-in." : null}
      </span>
      <a href={href(["machines", m.id])} onClick={openInPlace} className={buttonClass({ variant: "outline" })}>
        Open
      </a>
    </SheetLine>
  ));
  if (asks) {
    return (
      <Modal title={title} slot="connect-sheet" onClose={onClose}>
        <div className={cn("flex flex-col pt-2", came.length > 0 && "gap-5")}>
          {/* Over the question, whose answers stay where they are on a phone. */}
          <div role="status" className={cn(QUIET_TEXT, "flex flex-col gap-2.5")}>
            {came}
          </div>
          <AddCard key={asks.addId} add={asks} machines={machines} gone={answered} />
        </div>
      </Modal>
    );
  }
  return (
    <Modal title={title} description={`${alone ? `${WHAT[ways[0]!]}. ` : ""}One line in a terminal does it. ${comesAlong(kindsHere)}`} slot="connect-sheet" onClose={onClose}>
      <div className={cn("flex flex-col pt-3", alone ? "gap-5" : "gap-8")}>
        {adds.filter(stoppedOnItsWay).map((a) => (
          <AddCard
            key={a.addId}
            add={a}
            machines={machines}
            gone={(done) => done}
            again={a.via === "line" && offersLine ? <UnlockButton verb="Try again" reason="Make a line for a new server" run={make} /> : null}
          />
        ))}
        {ways.map((kind) => {
          const way =
            kind === "computer" ? (
              <AddComputer key={kind} line={door} />
            ) : (
              <AddServer key={kind}>
                {offersLine ? <ServerLine line={waits ? line : null} out={adds.find(unusedLine)} open={lineOpen} onOpen={setLineOpen} make={make} /> : null}
              </AddServer>
            );
          return alone ? (
            way
          ) : (
            <Way key={kind} icon={kind === "computer" ? Laptop : Server} title={connectWords([kind])} what={WHAT[kind]}>
              {way}
            </Way>
          );
        })}
        <div role="status" data-slot="connect-state" className={cn(QUIET_TEXT, "flex min-h-11 flex-col justify-center gap-2.5")}>
          {refused && ready.length === 0 ? <p>It was not let in. Make a new line.</p> : null}
          {ready.map((a) => (
            <SheetLine key={a.addId} icon={LoaderCircle} spins>
              <span className="min-w-0 flex-1 truncate">
                <RemoteText text={a.name} className="font-semibold" /> is getting ready.
              </span>
            </SheetLine>
          ))}
          {came}
          {!refused && ready.length + added.length === 0 ? "It shows up here as soon as it is connected." : null}
        </div>
      </div>
    </Modal>
  );
}
