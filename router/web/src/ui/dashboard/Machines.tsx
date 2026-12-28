import { Plus } from "lucide-react";
import type { ServerAdd } from "../../contract.ts";
import { RemoteSentence, RemoteText } from "../../render/remoteText.tsx";
import { addOf, addWords, useAdds } from "../../state/adds.ts";
import type { Machine } from "../../state/machines.ts";
import type { ProjectView } from "../../state/projects.ts";
import { syncAlert } from "../../state/syncAlert.ts";
import { NO_PROJECT_ON, ON, stateWords } from "../../state/words.ts";
import { useNow } from "../hooks.ts";
import { useEmptyServer } from "../projects/known.ts";
import { href } from "../router.ts";
import { machineIcon } from "../shared/machineIcon.ts";
import { COVER, HEAD, LIST, NAME, QUIET } from "../shared/rows.tsx";
import { Waiting } from "../shared/Skeletons.tsx";
import { Head } from "./Head.tsx";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

const ROW = cn(HEAD, "@2xl/page:min-h-[54px]");

/** Its state in one word, or what stays wrong with its files while it is on. Null: a computer on its way to its first word. */
export function machineWord(m: Machine, now: number, adds: readonly ServerAdd[] = []): string | null {
  if (m.power?.state === "not_stopped") return "Not stopped";
  const add = addOf(m, adds);
  if (add) return addWords(add);
  const word = stateWords(m);
  if (word === ON) return syncAlert(m, now) ?? ON;
  return m.kind === "computer" && m.since === null ? null : word;
}

function MachineRow({ m, empty, now }: { m: Machine; empty: boolean; now: number }) {
  const Icon = machineIcon(m);
  const word = machineWord(m, now, useAdds());
  const on = m.device?.presence === "online";
  return (
    <li data-slot="machine-row" data-machine={m.id} className={ROW}>
      <Icon aria-hidden="true" strokeWidth={1.8} className="size-5 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1 py-1.5">
        {/* What does not fit beside the name goes under it: its fact, and what is to say about it. A name is cut only where it is alone. */}
        <span className="flex flex-wrap items-baseline justify-between gap-x-4">
          <span className="flex min-w-0 flex-[1_1_9rem] flex-wrap items-baseline gap-x-2.5">
            <a href={href(["machines", m.id])} data-row-link className={cn(COVER, NAME, !on && "text-muted-foreground")}>
              <RemoteText text={m.name} />
            </a>
            {m.fact ? (
              <span data-slot="machine-fact" className={cn(QUIET, "truncate")}>
                <RemoteText text={m.fact} />
              </span>
            ) : null}
          </span>
          {word ? (
            <span data-slot="machine-word" className={cn(QUIET, "max-w-full", on && "text-foreground", (m.state === "failed" || m.power?.state === "not_stopped") && "text-destructive")}>
              <RemoteSentence text={word} />
            </span>
          ) : null}
        </span>
        {empty ? (
          <span data-slot="machine-empty" className={cn(QUIET, "block")}>
            {NO_PROJECT_ON}
          </span>
        ) : null}
      </span>
    </li>
  );
}

function Add() {
  return (
    <a href="#/machines?connect" aria-label="Add a machine" className="relative inline-flex items-center gap-1 rounded-full font-semibold text-brand-text outline-none press after:absolute after:-inset-x-3 after:-inset-y-3 focus-visible:ring-[3px] focus-visible:ring-ring/60">
      <Plus aria-hidden="true" className="size-4" strokeWidth={2} />
      Add
    </a>
  );
}

export function Machines({ machines, projects, loading }: { machines: readonly Machine[]; projects: readonly ProjectView[]; loading: boolean }) {
  const now = useNow();
  const empty = useEmptyServer(projects);
  return (
    <section data-slot="workspace-machines" aria-labelledby="workspace-machines" className="min-w-0">
      <Head id="workspace-machines" to="#/machines" aside={<Add />}>
        Machines
      </Head>
      {loading ? (
        <div className={LIST}>
          <Waiting>
            {["w-28", "w-20"].map((w) => (
              <div key={w} className="flex h-[46px] items-center gap-3 px-3 @2xl/page:h-[54px] @2xl/page:px-[18px]">
                <Skeleton className="size-5 rounded-md" />
                <Skeleton className={cn("h-3.5", w)} />
              </div>
            ))}
          </Waiting>
        </div>
      ) : machines.length > 0 ? (
        <ul role="list" className={LIST}>
          {machines.map((m) => (
            <MachineRow key={m.id} m={m} empty={empty(m)} now={now} />
          ))}
        </ul>
      ) : null}
    </section>
  );
}
