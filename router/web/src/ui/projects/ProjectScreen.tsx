import { useEffect, useState } from "react";
import { Pencil, Plus } from "lucide-react";
import { baseName } from "../../files/paths.ts";
import { app, openNewSession } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { optimistic } from "../../state/optimistic.ts";
import { projectAt, projectByAddress, projectName, projectOf, renameProject, useProjects, type ProjectView } from "../../state/projects.ts";
import { useStore } from "../../state/store.ts";
import { loneFiles } from "../../state/syncWords.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { EMPTY } from "../../state/words.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { useSlide } from "../home/motion.tsx";
import { SessionLine } from "../home/Tree.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { Button, buttonClass, Field, Input, Modal, ModalActions, useModalClose } from "../kit.tsx";
import { atAddress, navigate } from "../router.ts";
import { moveWithArrows } from "../shared/arrows.ts";
import { Choices } from "../shared/Choices.tsx";
import { EmptyState } from "../shared/EmptyState.tsx";
import { LoneFiles } from "../shared/LoneFiles.tsx";
import { Menu } from "../shared/Menu.tsx";
import { MenuRow } from "../shared/MenuRow.tsx";
import { Notices } from "../shared/Notices.tsx";
import { Page, PlusButton } from "../shared/Page.tsx";
import { SkeletonSub } from "../shared/Skeletons.tsx";
import { useLayout } from "../shell/layout.ts";
import { ArchivedSessions } from "./ArchivedSessions.tsx";
import { useProjectsLoaded } from "./known.ts";
import { ARROW_ROOM, QUIET, ROWS } from "./look.ts";
import { inOrder } from "./nowWords.ts";
import { ProjectTabs } from "./ProjectTabs.tsx";
import { projectLine } from "./projectLine.ts";
import { Arriving, SkeletonSessions } from "./skeletons.tsx";
import { useSteady } from "./steady.ts";
import { SessionLines } from "./Tree.tsx";

/** The new name shows at once, and the old one is back when the hub refuses it (state/optimistic.ts). */
function rename(p: ProjectView, name: string | null): Promise<boolean> {
  const show = (to: string) =>
    app.set((s) => {
      const list = s.projects[p.spaceId];
      return list ? { projects: { ...s.projects, [p.spaceId]: list.map((x) => (x.projectId === p.hubId ? { ...x, name: to } : x)) } } : {};
    });
  return optimistic(
    () => {
      show(name ?? baseName(p.root));
      return () => show(p.name);
    },
    () => renameProject(p, name),
    "Not renamed.",
  );
}

const NAME_MAX = 64;

function RenameForm({ p }: { p: ProjectView }) {
  const close = useModalClose();
  const [name, setName] = useState(p.name);
  const folder = baseName(p.root);
  const clean = name.trim();
  const save = () => {
    close();
    // Its folder's own name is no name of the owner's: the project follows the folder again.
    if (clean !== p.name) void rename(p, clean === "" || clean === folder ? null : clean);
  };
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        save();
      }}
    >
      <Field
        label="Name"
        hint={
          <>
            Leave it empty to use the folder’s name, <RemoteText text={folder} />. The folder itself keeps its name.
          </>
        }
      >
        <Input autoFocus value={name} maxLength={NAME_MAX} onChange={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
      </Field>
      <ModalActions>
        <Button type="submit">Save</Button>
      </ModalActions>
    </form>
  );
}

/** A project: what the next session there starts with, and its sessions, the ones that go on first. Its files are the other tab. */
export function ProjectScreen({ id, root }: { id: string; root: string }) {
  // With the hub's own list of projects: one without a session is in no other, and without it the page would call it gone.
  const loaded = useProjectsLoaded();
  const sessions = useStore(app, (s) => s.sessions);
  const spaces = useSpaces();
  const projects = useProjects();
  const machines = useMachines();
  const now = useNow();
  const warnings = usePlacedWarnings(now);
  const phone = useLayout() === "phone";
  const [renaming, setRenaming] = useState(false);
  const keep = useSteady();
  const under = useSlide<HTMLDivElement>();
  const p = projectByAddress(id, root, projects);
  // A project of today's hub, by its folder, that the hub now knows by an id of its own: its page has another address.
  const moved = p && p.hubId !== null && p.hubId !== id ? p.href : null;
  useEffect(() => {
    if (moved && atAddress()) navigate(moved, true);
  }, [moved]);

  if (loaded && !p) {
    return (
      <Page slot="project-screen" title="Project" backHref="#/projects">
        <EmptyState
          whole
          title="This project is gone."
          action={
            <a href="#/projects" className={buttonClass({ variant: "outline" })}>
              All projects
            </a>
          }
        />
      </Page>
    );
  }
  // Its name is known from the address before the hub has answered.
  const title = p ? <RemoteText text={projectName(p)} /> : root ? <RemoteText text={baseName(root)} /> : "Project";
  const at = p ? { spaceId: p.spaceId, cwd: p.root } : null;
  const newSession = (className: string) => (
    <Button disabled={at === null} onClick={() => at && openNewSession(at)} className={className}>
      <Plus aria-hidden="true" className="size-[18px]" />
      New session here
    </Button>
  );
  /** The project, once all is known that its page says. */
  const there = loaded && p && !moved ? p : null;
  const own = there
    ? inOrder(
        Object.values(sessions).filter((s) => !s.archived && projectOf(s, projects)?.id === there.id),
        keep,
      )
    : [];
  const lone = there && there.root !== "" ? machines.flatMap((m) => loneFiles(m, warnings, now).files.map((f) => ({ ...f, key: `${m.id}:${f.key}` }))).filter((f) => projectAt(f.spaceId ?? there.spaceId, f.path, projects)?.id === there.id) : [];
  // What belongs to no project of its own stands on Projects.
  const said = there && there.root !== "" ? warnings.filter((w) => w.place.at === "project" && projectAt(w.place.ns, w.place.path, projects)?.id === there.id) : [];
  return (
    <Page
      slot="project-screen"
      title={title}
      sub={there ? projectLine(there, own, now) : <SkeletonSub />}
      backHref="#/projects"
      actions={
        there ? (
          <>
            {/* Only a project the hub knows has a name of its own to give. */}
            {there.hubId !== null && there.root !== "" ? (
              <Menu label="Project actions" title={escapeRemote(projectName(there))}>
                <MenuRow icon={Pencil} opens onClick={() => setRenaming(true)}>
                  Rename
                </MenuRow>
              </Menu>
            ) : null}
            <PlusButton at={{ spaceId: there.spaceId, cwd: there.root }} />
          </>
        ) : null
      }
    >
      {there?.missing ? (
        <p className={QUIET}>
          Its folder is gone from <RemoteText text={spaces.find((s) => s.spaceId === there.spaceId)?.name ?? "your linked folder"} />. Its sessions are still here.
        </p>
      ) : (
        <ProjectTabs p={p} active="sessions" />
      )}
      {/* What the next session here starts with, beside the button that starts it: without that button the three would read
          as what the project runs on. A phone has the button as the + of its top bar, and New session says them there. */}
      {phone || there?.missing ? null : (
        <div className="flex min-w-0 items-center gap-3">
          <Choices at={at} className="min-w-0 flex-1" />
          {newSession("shrink-0")}
        </div>
      )}
      <Arriving waiting={!there} shape={<SkeletonSessions />} className="gap-4 md:gap-5">
        <Notices warnings={said} />
        <div ref={under} className="flex min-w-0 flex-col gap-4 md:gap-5">
          {!there ? null : own.length === 0 ? (
            // Beside the bar the button stands where it always does; a phone, which has no bar, gets it under the line.
            <EmptyState title={EMPTY.projectSessions} action={phone && !there.missing ? newSession("") : null} />
          ) : (
            <div onKeyDown={moveWithArrows} className={ROWS}>
              <SessionLines label="Sessions">
                {own.map((s) => (
                  <SessionLine key={s.sessionId} s={s} machines={machines} now={now} under={false} className={ARROW_ROOM} />
                ))}
              </SessionLines>
            </div>
          )}
          <div className={ROWS}>
            <ArchivedSessions projectId={there?.id} />
          </div>
          <LoneFiles files={lone} />
        </div>
      </Arriving>
      {renaming && there ? (
        <Modal title="Rename this project" onClose={() => setRenaming(false)}>
          <RenameForm p={there} />
        </Modal>
      ) : null}
    </Page>
  );
}
