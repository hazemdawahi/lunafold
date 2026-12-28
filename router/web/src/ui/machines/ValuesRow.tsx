import { useEffect, useMemo, useRef, useState } from "react";
import { D, type SessionSummary } from "../../contract.ts";
import type { ValuesView } from "../../../../../contracts/ts/src/values.ts";
import { isApiError } from "../../api/errors.ts";
import { valuesApi } from "../../api/values.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { machineOf, useMachines, type Machine } from "../../state/machines.ts";
import { projectOf, useProjects } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { canRead, countOfValues } from "../../state/trustCard.ts";
import { startedIn, takeBackText, valuesAskedFor, valuesOn, valuesProjectName, type ServerValues } from "../../state/values.ts";
import { ActionButton, Modal, ModalActions } from "../kit.tsx";
import { QUIET_TEXT, Rows, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { useValuesYes, ValueNames, YesButton, YesNotes } from "../shared/ValuesYes.tsx";
import { useAsync } from "../useAsync.ts";
import { Question } from "./questions.ts";
import { cn } from "@/lib/utils";

// The values of the projects on a server (values.md §5.4, §5.6, §6.6): the owner takes them back, gives them to a project
// that was started without them, or has the computer's written once more. Nothing stands here where no project has any.

/** What a machine's page needs to know of the values. `coming` while the hub has not said it. */
export function useValuesView(m: Machine) {
  const machines = useMachines();
  const sealKey = m.device?.sealKey || (m.kind === "computer" && machines.filter((x) => x.kind === "computer").length > 1 ? "none" : null);
  // Another key, or a computer that woke up or left, changes what is there.
  const awake = machines.filter((x) => x.kind === "computer" && x.state === "online").map((x) => x.id);
  const view = useAsync<ValuesView | null>(() => (sealKey ? valuesApi.view() : Promise.resolve(null)), [m.id, sealKey, awake.join()]);
  return { view: view.data ?? null, coming: sealKey !== null && view.data === undefined && view.error === null, reload: view.reload };
}

export function ValuesRow({ m, sessions, view, reload }: { m: Machine; sessions: readonly SessionSummary[]; view: ValuesView | null; reload: () => void }) {
  const projects = useProjects();
  const machines = useMachines();
  const jobs = useStore(app, (s) => s.status?.jobs);
  const [open, setOpen] = useState<{ what: "names" | "give" | "back"; of: ServerValues } | null>(null);
  const sealKey = m.kind === "server" && m.device?.sealKey;
  const all = useMemo(() => {
    if (!view || !sealKey) return [];
    const worked = [...sessions.filter((s) => machineOf(s, machines)?.id === m.id).flatMap((s) => projectOf(s, projects) ?? []), ...startedIn(jobs ?? [], m.id, projects)];
    return valuesOn(view, { deviceId: m.id, sealKey }, worked, (id) => machines.some((x) => x.id === id && x.state === "online"));
  }, [view, sealKey, sessions, jobs, machines, projects, m.id]);
  useEffect(() => {
    const of = valuesAskedFor(all, m.id, projects);
    if (of) setOpen({ what: "give", of });
  }, [all, m.id, projects]);
  // A computer that is awake sends them within seconds of the yes: the page looks again until then, each time later.
  const looks = useRef(0);
  const coming = all.some((v) => v.waitsFor?.awake === true);
  useEffect(() => {
    if (!coming) {
      looks.current = 0;
      return;
    }
    const t = setTimeout(reload, D.webStartReadEveryMs * 2 ** looks.current++);
    return () => clearTimeout(t);
  }, [coming, view, reload]);
  if (all.length === 0) return null;
  const close = () => setOpen(null);
  const nameOf = (v: ServerValues) => escapeRemote(valuesProjectName(v.project, projects));
  const machine = escapeRemote(m.name);
  return (
    <Section title="Values" slot="machine-values">
      <Rows>
        {all.map((v) => {
          const key = `${v.project.spaceId}/${v.project.root}`;
          const given = v.yeses.length > 0;
          const { waitsFor } = v;
          const from = machines.find((x) => x.id === waitsFor?.computer)?.name ?? "the computer that has them";
          return (
            <li key={key} data-part={key} data-slot="values-row" className="flex min-h-11 items-center gap-x-3 py-1">
              <div className="min-w-0 flex-1">
                <RemoteText className="block type-row font-medium [overflow-wrap:anywhere]" text={nameOf(v)} />
                <button
                  type="button"
                  onClick={() => setOpen({ what: "names", of: v })}
                  className={cn(QUIET_TEXT, "relative rounded-sm text-left underline underline-offset-[3px] outline-none after:absolute after:-inset-x-2 after:-inset-y-2.5 hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50")}
                >
                  {countOfValues(v.names)}
                </button>
                <span className={QUIET_TEXT}>
                  {!given ? (
                    ", not given"
                  ) : waitsFor === null ? null : waitsFor.awake ? (
                    ", not there yet"
                  ) : (
                    <>
                      , waiting until <RemoteText text={from} /> is awake
                    </>
                  )}
                </span>
              </div>
              <WordButton tone={given ? "quiet" : "main"} label={`${given ? "Take back" : "Give"} the values of ${nameOf(v)}`} onClick={() => setOpen({ what: given ? "back" : "give", of: v })}>
                {given ? "Take back" : "Give"}
              </WordButton>
            </li>
          );
        })}
      </Rows>
      {open?.what === "names" ? <Names v={open.of} name={nameOf(open.of)} m={m} onClose={close} /> : null}
      {open?.what === "give" ? <Give v={open.of} name={nameOf(open.of)} m={m} onClose={close} onGiven={reload} /> : null}
      {open?.what === "back" ? (
        <Question
          title={`Take back the values of ${nameOf(open.of)}?`}
          onClose={close}
          action={
            <ActionButton
              variant="danger"
              onClick={async () => {
                try {
                  // One that another device took back first is what was asked for.
                  for (const y of open.of.yeses) await valuesApi.takeBack(y.yesId).catch((e: unknown) => (isApiError(e, "not_found") ? undefined : Promise.reject(e)));
                } finally {
                  reload();
                }
                close();
              }}
            >
              Take back
            </ActionButton>
          }
        >
          {takeBackText(open.of, nameOf(open.of), machine)}
        </Question>
      ) : null}
    </Section>
  );
}

/** The yes that a start without the values left out. */
function Give({ v, name, m, onClose, onGiven }: { v: ServerValues; name: string; m: Machine; onClose: () => void; onGiven: () => void }) {
  const yes = useValuesYes(v.project, m.id);
  const give = async () => {
    onGiven();
    onClose();
  };
  return (
    <Question title={`Give ${name} its ${countOfValues(v.names)}?`} onClose={onClose} action={<YesButton verb="Give" yes={yes} then={give} />}>
      {canRead(v.names, escapeRemote(m.name))}
      <YesNotes yes={yes} />
    </Question>
  );
}

/** The names, and the way back to the computer's values where the server has its own (values.md §6.6). */
function Names({ v, name, m, onClose }: { v: ServerValues; name: string; m: Machine; onClose: () => void }) {
  const machine = escapeRemote(m.name);
  const again = async () => {
    await valuesApi.again({ deviceId: m.id, spaceId: v.project.spaceId, root: v.project.root });
    toast(`${machine} takes your computer's values.`, "success");
    onClose();
  };
  return (
    <Modal title={`The values of ${name}`} onClose={onClose}>
      <ValueNames files={v.files} />
      {v.yeses.length > 0 && v.files.some((f) => f.copies.some((c) => c.to === m.id)) ? (
        <>
          <p className={cn(QUIET_TEXT, "mt-4")}>A value that was changed on {machine} stays as it is there.</p>
          <ModalActions>
            <ActionButton variant="outline" onClick={again}>
              Use my computer's values
            </ActionButton>
          </ModalActions>
        </>
      ) : null}
    </Modal>
  );
}
