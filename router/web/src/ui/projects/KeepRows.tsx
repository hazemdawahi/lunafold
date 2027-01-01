import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { FolderLock } from "lucide-react";
import { projectsApi } from "../../api/routes.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { answerWords, failWords, OTHER_COPIES, whyNot } from "../../state/keepWords.ts";
import { hasList } from "../../state/list.ts";
import type { Machine } from "../../state/machines.ts";
import { cameIn, canBeKept, serversOf } from "../../state/places.ts";
import { projectName, type ProjectView } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { focusPart } from "../focus.ts";
import { reportError } from "../kit.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { MenuRow } from "../shared/MenuRow.tsx";

// "Keep on MacBook Air only" in the menu of a project (contracts/keep-here.md §4). One tap: it only stops the sync, and the
// computer can take it back, so nothing is asked. The computer's answer comes as a toast, since the row of the project may
// be another one by then. While the computer still works on it the row of the project says the same.

/** An answer can be three sentences. */
const READ_MS = 12_000;

async function keepOn(p: ProjectView, m: Machine): Promise<void> {
  const [project, computer] = [escapeRemote(projectName(p)), escapeRemote(m.name)];
  try {
    const answer = await projectsApi.keep(p.hubId!, m.id);
    const words = answerWords(answer, project, computer);
    app.set((s) => {
      // The hub can have closed the folder before the answer is here.
      const waits = answer.state === "stopping" && !s.kept[p.spaceId]?.some((k) => k.path === p.root);
      return { keeping: { ...s.keeping, [`${p.spaceId}:${p.root}`]: waits ? words : "" } };
    });
    toast(words, answer.reason ? "error" : "success", READ_MS);
  } catch (e) {
    const words = failWords(e, computer, project);
    if (words === null) reportError(e);
    else toast(words, "error", READ_MS);
  }
}

function Computers({ machines, keep }: { machines: readonly Machine[]; keep: (m: Machine) => Promise<void> }) {
  const id = useId();
  const group = useRef<HTMLDivElement>(null);
  // The row that was pressed is gone: the keyboard goes on from here, and a screen reader says the question.
  useLayoutEffect(() => focusPart(group.current!), []);
  return (
    <div ref={group} role="group" aria-labelledby={id} data-slot="keep-on">
      <p id={id} className="px-3 py-2 type-quiet text-muted-foreground">
        Which computer keeps it?
      </p>
      {machines.map((m) => (
        <MenuRow key={m.id} icon={machineIcon(m)} waits off={whyNot(m, escapeRemote(m.name))} onClick={() => keep(m)}>
          <RemoteText text={m.name} />
        </MenuRow>
      ))}
    </div>
  );
}

/** The rows of a project's menu, and the one that keeps it on a computer after them. `before` runs right before the request. */
export function KeepRows({ project, machines, before, children }: { project: ProjectView; machines: readonly Machine[]; before?: () => void; children: ReactNode }) {
  const [choosing, setChoosing] = useState(false);
  // What a computer can do is not in the copy of last time, and with a list of machines it is a command there (contracts/keep-here.md §10).
  const stale = useStore(app, (s) => s.stale || hasList(s.status));
  const computers = machines.filter((m) => m.kind === "computer" && cameIn(m));
  const [one] = computers;
  if (stale || !one || !canBeKept(project)) return children;
  const keep = (m: Machine) => {
    before?.();
    return keepOn(project, m);
  };
  if (choosing) return <Computers machines={computers} keep={keep} />;
  const copies = computers.length + serversOf(project, machines).length > 1 ? OTHER_COPIES : undefined;
  const off = whyNot(one, escapeRemote(one.name));
  return (
    <>
      {children}
      {computers.length === 1 ? (
        <MenuRow icon={FolderLock} waits off={off} hint={off ?? copies} onClick={() => keep(one)}>
          Keep on <RemoteText text={one.name} /> only
        </MenuRow>
      ) : (
        <MenuRow
          icon={FolderLock}
          waits
          hint={copies}
          onClick={() => {
            setChoosing(true);
            return false;
          }}
        >
          Keep on one computer only
        </MenuRow>
      )}
    </>
  );
}
