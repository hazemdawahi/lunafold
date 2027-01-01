import { useEffect, useState } from "react";
import { Cloud } from "lucide-react";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { hubRoom, keepOnMachines, useHubRoom } from "../../state/hubRoom.ts";
import { useMachines } from "../../state/machines.ts";
import { Modal } from "../kit.tsx";
import { useSettled } from "../hooks.ts";
import { waitersLine, workWaits } from "../machines/hub.ts";
import { CommandLine } from "../more/CopyLine.tsx";
import { navigate } from "../router.ts";
import { AnswerChoice, AnswerChoices } from "../shared/AnswerChoices.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { RemoteSentence } from "../../render/remoteText.tsx";
import { QUIET_TEXT } from "../shared/RackWaiting.tsx";
import { ASK_PANEL } from "./skeletons.tsx";
import { cn } from "@/lib/utils";

// The one question about storage, on Home and only there (state/hubRoom.ts says when): some work has no place in the hub.
// He adds Cloudflare's storage, or keeps that work on his machines with one tap.

const ADD_STORAGE = "npx lunafold --storage r2";

const TITLE = { waits: "Not all your work fits in the hub", almost: "Your hub is almost full", full: "Your hub is full" };
const LINE = { waits: null, almost: "New work needs a place soon.", full: "New work stays on your machines until it has room." };

/**
 * The line that adds storage, for the computer that set the hub up: a phone cannot sign in to Cloudflare for it. The
 * sheet goes when the hub has the storage, and says so.
 */
export function AddStorageSheet({ onClose }: { onClose: () => void }) {
  const computer = useMachines().find((m) => m.kind === "computer");
  useEffect(
    () => () => {
      if (hubRoom(app.get().status).show === "move") toast("Storage added. Your files move there by themselves.", "success");
    },
    [],
  );
  return (
    <Modal title="Add storage" description="Cloudflare's R2 is free up to 10 GB. This line opens its form in the browser there." slot="storage-sheet" onClose={onClose}>
      <div className="flex flex-col gap-3 pt-3">
        <CommandLine label="Add storage: command" where={computer ? `On ${computer.name}` : "On your computer"} text={ADD_STORAGE} />
        <p className={QUIET_TEXT}>Your files move there by themselves, and you go on working. They cannot move back.</p>
      </div>
    </Modal>
  );
}

export function StorageCard() {
  const room = useHubRoom();
  const machines = useMachines();
  const status = useStore(app, (s) => s.status);
  const [adding, setAdding] = useState(false);
  // The setting behind that answer sleeps with the conversations it was made for (contracts/launch.md).
  const keeps = useStore(app, (s) => s.status?.awake?.includes("agent_state") === true);
  // One tap decides, so none counts that was meant for what stood here a moment ago.
  const settled = useSettled(room.show);
  if (room.show !== "ask") return null;
  const { why, bytes, deviceId, more } = room;
  const computers = machines.filter((m) => m.kind === "computer");
  const on = machines.find((m) => m.id === deviceId) ?? (computers.length === 1 ? computers[0] : undefined);
  return (
    <section aria-labelledby="storage-card" data-slot="storage-card" className={cn(ASK_PANEL, "flex flex-col gap-2 px-5 pt-4 pb-5 type-read @2xl/page:px-7")}>
      <div className="flex items-center gap-2.5">
        <Cloud aria-hidden="true" className="size-5 shrink-0 text-brand-text" />
        <h2 id="storage-card" className="min-w-0 flex-1 type-title">
          {TITLE[why]}
        </h2>
      </div>
      <p>{LINE[why] ?? workWaits(bytes)}</p>
      <p className={cn(QUIET_TEXT, "[overflow-wrap:anywhere]")}>
        <RemoteSentence text={waitersLine(status!)} />
      </p>
      <AnswerChoices className={cn("mt-2", !settled && "pointer-events-none")}>
        {more === "add" ? (
          <AnswerChoice label="Add storage" note="Cloudflare's R2, free up to 10 GB. One form with a payment method." onClick={() => setAdding(true)} />
        ) : (
          <AnswerChoice label="Raise the storage limit" note="On your hub's page. It says what more costs." onClick={() => navigate("#/machines/hub")} />
        )}
        {why === "full" || !keeps ? null : (
          <AnswerChoice
            label="Keep it on my machines"
            note={<Sentence text={on ? `Free. Only ${on.name} has it, so a lost ${on.name} loses it.` : "Free. Only your machines have it, so a lost machine loses it."} />}
            onClick={async () => void (await keepOnMachines())}
          />
        )}
      </AnswerChoices>
      {adding ? <AddStorageSheet onClose={() => setAdding(false)} /> : null}
    </section>
  );
}
