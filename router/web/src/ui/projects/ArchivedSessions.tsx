import { useState } from "react";
import { sessionsApi } from "../../api/routes.ts";
import { useKept } from "../../state/kept.ts";
import { useMachines } from "../../state/machines.ts";
import { projectOf, useProjects } from "../../state/projects.ts";
import { mergeSessionsPage, sortedSessions } from "../../state/sessions.ts";
import { EMPTY } from "../../state/words.ts";
import { SessionLine } from "../home/Tree.tsx";
import { useNow } from "../hooks.ts";
import { Failed } from "../shared/Page.tsx";
import { Fold } from "./Fold.tsx";
import { ARROW_ROOM, QUIET, ROW_SIDES } from "./look.ts";
import { SkeletonSessions } from "./sessionSkeletons.tsx";
import { Arriving } from "./skeletons.tsx";
import { SessionLines } from "./Tree.tsx";
import { cn } from "@/lib/utils";

function List({ projectId }: { projectId?: string }) {
  const machines = useMachines();
  const projects = useProjects();
  const now = useNow();
  // The hub keeps archived sessions out of what it pushes: they are asked for when the list opens.
  const res = useKept("sessions:archived", () => sessionsApi.list({ archived: true, limit: 200 }));
  const list = res.data ? sortedSessions(mergeSessionsPage({}, res.data.sessions), { archived: true }).filter((s) => !projectId || projectOf(s, projects)?.id === projectId) : [];
  return (
    <Arriving waiting={!res.data && !res.error} shape={<SkeletonSessions rows={2} inList />} onAgain={res.reload}>
      {res.error ? (
        <Failed error={res.error} onRetry={res.reload} />
      ) : list.length === 0 ? (
        <p className={cn(QUIET, ROW_SIDES, "pb-3")}>{EMPTY.archived}</p>
      ) : (
        <SessionLines label="Archived sessions">
          {list.map((s) => (
            <SessionLine key={s.sessionId} s={s} machines={machines} now={now} under={false} project={projectId ? null : projectOf(s, projects)} className={ARROW_ROOM} />
          ))}
        </SessionLines>
      )}
    </Arriving>
  );
}

/** The archived sessions of a project, or of all of them: closed until someone looks for one. */
export function ArchivedSessions({ projectId }: { projectId?: string }) {
  const [open, setOpen] = useState(false);
  return (
    <Fold slot="archived-sessions" title="Archived sessions" open={open} onOpen={setOpen}>
      <List projectId={projectId} />
    </Fold>
  );
}
