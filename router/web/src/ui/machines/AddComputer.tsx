import { useEffect, useRef, useState } from "react";
import { D, type JoinDoorResponse } from "../../contract.ts";
import { joinsApi } from "../../api/routes.ts";
import { stepUpFresh } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { serverClock } from "../../lib/clock.ts";
import { app } from "../../state/app.ts";
import { joins } from "../../state/joins.ts";
import { useStore } from "../../state/store.ts";
import { CommandLine } from "../more/CopyLine.tsx";
import { timeWords } from "../more/words.ts";
import { QUIET_TEXT } from "../shared/Rack.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { joinCommand } from "./connects.ts";

/** Whether the line opens the hub no more: it lives for some minutes, and the first computer that asks with it uses it up. */
function useEnded(door: JoinDoorResponse | null): boolean {
  const asking = useStore(joins, (s) => s.list);
  const [over, setOver] = useState<JoinDoorResponse | null>(null);
  const used = door !== null && asking.some((j) => j.via === "line" && j.createdAt >= door.expiresAt - D.joinDoorTtlMs);
  useEffect(() => {
    if (!door) return;
    const t = setTimeout(() => setOver(door), used ? 0 : Math.max(0, door.expiresAt - serverClock.now()));
    return () => clearTimeout(t);
  }, [door, used]);
  return used || (door !== null && over === door);
}

/** The line with a code. The sheet keeps it, as a server's question can stand in the place of `AddComputer` for a while. */
export function useDoor() {
  const [door, setDoor] = useState<JoinDoorResponse | null>(null);
  return { door, ended: useEnded(door), make: async () => setDoor(await joinsApi.openDoor()) };
}

/**
 * The line for a new computer (contracts/auth.md §4.7): the workspace's name, for whoever signs in to Cloudflare there. For
 * a computer without that sign-in the hub makes a line with a code, after the owner's unlock. That one is in this sheet
 * alone, and goes with it: it is in no address and in no storage.
 */
export function AddComputer({ line: { door, ended, make } }: { line: ReturnType<typeof useDoor> }) {
  const workspace = useStore(app, (s) => s.status?.spaces[0]?.name ?? "");
  // Whether the button asks for the unlock changes with it.
  useStore(app, (s) => s.stepUpAt);
  const open = door !== null && !ended;
  const part = useRef<HTMLDivElement>(null);
  // The button goes when its line is there: the focus goes on to the line's own.
  useEffect(() => {
    if (door) part.current?.querySelector<HTMLElement>('[data-slot="copy-button"]')?.focus({ preventScroll: true });
  }, [door]);
  return (
    <>
      <CommandLine label="Add a computer: command" where="On the new computer" text={joinCommand(workspace)} />
      <p className={QUIET_TEXT}>Sign in to Cloudflare there when it asks.</p>
      <div ref={part} data-slot="join-door" className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2.5">
        {open ? <CommandLine label="Line without Cloudflare" where="On the new computer" text={door.command} className="w-full appear" /> : null}
        <p role="status" className="min-w-0 type-quiet">
          {open ? `Works once, until ${timeWords(door.expiresAt)}.` : ended ? "This line has ended." : "No Cloudflare sign-in on that computer?"}
          {open || stepUpFresh() ? null : <span className="block text-muted-foreground">Asks for {unlockName()}.</span>}
        </p>
        {open ? null : (
          <UnlockButton variant="outline" reason="Make a line for a new computer" run={make}>
            {ended ? "New line" : "Use this line"}
          </UnlockButton>
        )}
      </div>
    </>
  );
}
