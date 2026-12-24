import { useState } from "react";
import { ChevronLeft } from "lucide-react";
import type { SessionDetail, SessionSummary } from "../../contract.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { projectOf, useProjects } from "../../state/projects.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { Modal } from "../kit.tsx";
import { BackLink } from "../shared/BackLink.tsx";
import { Bar, BarField } from "../shared/Bar.tsx";
import { OfflineLine } from "../shared/Lines.tsx";
import { Menu } from "../shared/Menu.tsx";
import { PickWaiting } from "../shared/Pick.tsx";
import { SessionBar } from "../shared/SessionBar.tsx";
import { useLayout } from "../shell/layout.ts";
import { usePageName } from "../shell/pageName.ts";
import { part } from "../shell/part.tsx";
import { Skeleton } from "@/components/ui/skeleton";

// The head of a session: its title and its project, and the bar with what it runs with. On a phone the title stands in
// the middle and the bar under it, as wide as the screen; from 640 px of its own width all of it is one line.

const actions = () => import("./SessionActions.tsx");
const SessionMenuRows = part(actions, (m) => m.SessionMenuRows, () => <PickWaiting />);
const RenameForm = part(actions, (m) => m.RenameForm, () => null);

/** The bar before the session is known: the fields it will have, so that nothing moves when their values come. */
function BarWaiting() {
  const phone = useLayout() === "phone";
  return (
    <Bar label="This session runs with" fit slot="session-bar">
      <BarField label="Agent" value={null} waiting />
      <BarField label="Machine" value={null} waiting />
      {phone ? null : <BarField label="Model" value={null} waiting />}
    </Bar>
  );
}

export function SessionHeader({ session, detail, machines }: { session: SessionSummary | null; detail: SessionDetail | null; machines: readonly Machine[] }) {
  const [renaming, setRenaming] = useState(false);
  const projects = useProjects();
  const project = session ? projectOf(session, projects) : null;
  // Until the page knows if there is one its line is kept: the title stays where it is.
  const unsure = useStore(app, (s) => s.status === null) || !session;
  usePageName(session ? escapeRemote(sessionTitle(session)) : null);
  return (
    <>
      <header data-slot="screen-header" className="session-head">
        <BackLink href="#/" className="outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/60">
          <ChevronLeft aria-hidden="true" className="size-5" strokeWidth={1.8} />
        </BackLink>
        <div className="session-name">
          <h1 tabIndex={-1}>{session ? <RemoteText text={sessionTitle(session)} /> : <Skeleton className="mx-auto my-1 h-4 w-44 rounded-full @[40rem]/session:mx-0" />}</h1>
          {project ? (
            <p>
              <a href={project.href}>
                <RemoteText text={project.name} />
              </a>
            </p>
          ) : unsure ? (
            <p aria-hidden="true">{"\u00a0"}</p>
          ) : null}
        </div>
        {session ? (
          // The bar beside the dots is taller than they are: the menu keeps clear of it.
          <Menu label="Session actions" title="Session" description={escapeRemote(sessionTitle(session))} slot="session-menu" gap={15} className="session-menu" onNear={SessionMenuRows.preload}>
            <SessionMenuRows s={session} onRename={() => setRenaming(true)} />
          </Menu>
        ) : null}
        <div className="session-bar-place">{session ? <SessionBar s={session} detail={detail} machines={machines} /> : <BarWaiting />}</div>
      </header>
      <OfflineLine />
      {renaming && session ? (
        <Modal title="Rename this session" onClose={() => setRenaming(false)}>
          <RenameForm s={session} />
        </Modal>
      ) : null}
    </>
  );
}
