import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { WORKING_TEXT, type Working } from "../../state/working.ts";
import { useDisplay } from "./content.tsx";
import { cn } from "@/lib/utils";

function DeviceName({ id }: { id: string | null }) {
  const name = useStore(app, (s) => s.status?.devices.find((d) => d.deviceId === id)?.name);
  return <RemoteText className="font-medium text-foreground" text={name ?? "your computer"} />;
}

/**
 * One line under the last message: what the agent is doing now (state/working.ts). It is a status region, so a screen
 * reader says it when it changes; the dot stands still when the system asks for less motion. `runner` is the device
 * that runs the session.
 */
export function WorkingLine({ working, runner }: { working: Working | null; runner: string | null }) {
  const show = useDisplay();
  const waits = working?.kind === "waiting" || working?.kind === "waiting_in_terminal";
  return (
    <div data-slot="working-line" data-kind={working?.kind} role="status" className={cn("flex items-start gap-2.5 px-1 text-sm leading-6 text-muted-foreground", working ? "min-h-6" : "h-0 overflow-hidden")}>
      {working ? (
        <>
          <span aria-hidden="true" className="relative mt-[7px] flex size-2.5 shrink-0">
            <span className={cn("absolute inline-flex size-full rounded-full opacity-60 motion-safe:animate-ping", waits ? "bg-brand-gold" : "bg-brand-violet")} />
            <span className={cn("relative inline-flex size-2.5 rounded-full", waits ? "bg-brand-gold" : "bg-brand-violet dark:bg-brand-lilac")} />
          </span>
          <span className="min-w-0">
            {WORKING_TEXT[working.kind]}
            {working.kind === "tool" ? (
              <>
                {": "}
                <RemoteText className="font-medium text-foreground" text={show(working.title)} />
              </>
            ) : null}
            {working.kind === "waiting_in_terminal" ? (
              <>
                {" "}
                <DeviceName key={runner} id={runner} />.
              </>
            ) : null}
          </span>
        </>
      ) : null}
    </div>
  );
}
