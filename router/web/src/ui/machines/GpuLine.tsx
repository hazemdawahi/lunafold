import { RemoteText } from "../../render/remoteText.tsx";
import { useAdds } from "../../state/adds.ts";
import { app } from "../../state/app.ts";
import { gpuCard } from "../../state/gpuWords.ts";
import type { Machine } from "../../state/machines.ts";
import { useStore } from "../../state/store.ts";
import { useSettled } from "../hooks.ts";
import { Button } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { QUIET_TEXT } from "../shared/Rack.tsx";
import { addCommand } from "./connects.ts";
import type { PowerControl } from "./power.ts";
import { cn } from "@/lib/utils";

/** How far a server's graphics card is, with the one thing that helps (state/gpuWords.ts has the words). */
export function GpuLine({ m, control }: { m: Machine; control: PowerControl | null }) {
  const stale = useStore(app, (s) => s.stale);
  const address = useAdds().find((a) => a.deviceId === m.id)?.address;
  const card = gpuCard(m);
  // Where Lunafold sets up no driver, it says how the card is and offers nothing (contracts/launch.md).
  const setsUp = useStore(app, (s) => s.status?.awake?.includes("gpu_driver") === true);
  // The button comes by itself: a tap that was meant for what stood there before is not one on it.
  const settled = useSettled(card?.restart ? "restart" : "", true);
  if (!card) return null;
  return (
    <section data-slot="gpu" aria-label="Graphics card" className="flex flex-col gap-3 sm:flex-row sm:items-center sm:gap-4">
      <div className="min-w-0 flex-1">
        <p data-slot="gpu-title" className="type-row font-semibold [overflow-wrap:anywhere]">
          <RemoteText text={card.title} />
        </p>
        {card.note ? <p className={cn(QUIET_TEXT, "mt-0.5")}>{card.note}</p> : null}
        {card.line && setsUp ? (
          <p data-slot="gpu-says" className={cn(QUIET_TEXT, "mt-0.5 [overflow-wrap:anywhere]")}>
            <RemoteText text={card.line} />
          </p>
        ) : null}
        {card.off && setsUp ? <CommandLine label="The command that sets up the GPU" where="Run this on your computer" text={`${addCommand(address)} --gpu`} className="mt-3 max-w-xl" /> : null}
      </div>
      {card.restart && control ? (
        <Button
          variant="outline"
          disabled={stale}
          busy={control.busy}
          onClick={() => settled && control.press({ words: "Restart now", action: "restart" })}
          className={cn("shrink-0 max-sm:w-full", !settled && "pointer-events-none")}
        >
          Restart now
        </Button>
      ) : null}
    </section>
  );
}
