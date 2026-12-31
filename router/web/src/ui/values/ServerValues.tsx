import { useMemo, useState } from "react";
import type { ValuesView } from "../../../../../contracts/ts/src/values.ts";
import { formatDateTime } from "../../lib/format.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { needsYes } from "../../state/jobs.ts";
import { allowValuesCommand } from "../../state/listCommands.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { useProjects } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { countOfValues } from "../../state/trustCard.ts";
import { sentTo, startedIn, valuesProjectName, valuesSentTo, type SentValues } from "../../state/values.ts";
import { Modal } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { QUIET_TEXT, Rows } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { cn } from "@/lib/utils";

/**
 * The values on a server, with a list of machines (contracts/values.md §12): which projects have theirs there, with names,
 * versions and times, and never a value. The yes is given on a computer: a project whose job waits for it has the command.
 */
export function ServerValues({ m, view }: { m: Machine; view: ValuesView | null }) {
  const projects = useProjects();
  const machines = useMachines();
  const jobs = useStore(app, (s) => s.status?.jobs);
  const [open, setOpen] = useState<SentValues | null>(null);
  const there = useMemo(() => (view && m.kind === "server" ? valuesSentTo(view, m.id) : []), [view, m.kind, m.id]);
  const waiting = useMemo(() => {
    const all = m.kind === "server" ? startedIn((jobs ?? []).filter(needsYes), m.id, projects) : [];
    return all.filter((p, i) => all.findIndex((q) => q.spaceId === p.spaceId && q.root === p.root) === i && !there.some((v) => v.project.spaceId === p.spaceId && v.project.root === p.root));
  }, [jobs, m.kind, m.id, projects, there]);
  if (there.length + waiting.length === 0) return null;
  const nameOf = (id: string) => machines.find((x) => x.id === id)?.name ?? "a computer that is gone";
  return (
    <Section title="Values" slot="machine-values">
      {there.length > 0 ? (
        <Rows>
          {there.map((v) => {
            const key = `${v.project.spaceId}/${v.project.root}`;
            return (
              <li key={key} data-part={key} data-slot="values-row" className="flex min-h-11 flex-col justify-center py-1">
                <RemoteText className="type-row font-medium [overflow-wrap:anywhere]" text={escapeRemote(valuesProjectName(v.project, projects))} />
                <span className={QUIET_TEXT}>
                  <button
                    type="button"
                    onClick={() => setOpen(v)}
                    className="relative rounded-sm text-left underline underline-offset-[3px] outline-none after:absolute after:-inset-x-2 after:-inset-y-2.5 hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
                  >
                    {countOfValues(v.names)}
                  </button>
                  , sent {formatDateTime(v.at)}
                </span>
              </li>
            );
          })}
        </Rows>
      ) : null}
      {waiting.map((p) => {
        const name = valuesProjectName(p, projects);
        return (
          <div key={`${p.spaceId}/${p.root}`} data-slot="values-wait" className="mt-1.5 max-w-xl">
            <CommandLine
              label={`Give ${escapeRemote(name)} its values: command`}
              where={
                <>
                  To give <RemoteText text={name} /> its values, on one of your computers
                </>
              }
              text={allowValuesCommand(m, p.root)}
            />
          </div>
        );
      })}
      {open ? (
        <Modal title={`The values of ${escapeRemote(valuesProjectName(open.project, projects))}`} onClose={() => setOpen(null)}>
          <ul data-slot="value-names" className="flex flex-col gap-3 type-quiet">
            {open.files.map((f) => {
              const copy = sentTo(f, m.id)!;
              return (
                <li key={f.name} className="[overflow-wrap:anywhere]">
                  <RemoteText className="font-semibold" text={f.name} />: <RemoteText text={f.names.join(", ")} />
                  <span className={cn(QUIET_TEXT, "block")}>
                    Version {copy.version.toLocaleString()} from <RemoteText text={nameOf(copy.by)} />, {formatDateTime(copy.at)}
                  </span>
                </li>
              );
            })}
          </ul>
        </Modal>
      ) : null}
    </Section>
  );
}
