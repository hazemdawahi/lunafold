import { useEffect, useMemo, useRef, useState, type ComponentType, type ReactNode } from "react";
import { Download, Eye, EyeOff, FolderPlus, FolderUp, Lock as LockIcon, Pencil, Upload } from "lucide-react";
import { downloadZip } from "../../files/download.ts";
import { commitOne } from "../../files/fileOps.ts";
import { bigIn, lineOf, withBigFiles } from "../../files/bigRows.ts";
import { folderRows, holds } from "../../files/folder.ts";
import { caseInsensitiveIn } from "../../files/pathRules.ts";
import { baseName, crumbs, joinPath, nameProblem, parentOf } from "../../files/paths.ts";
import { ruleText } from "../../files/ruleText.ts";
import { formatStored } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { useBigFiles } from "../../state/bigFiles.ts";
import { useMachines } from "../../state/machines.ts";
import { placeOf } from "../../state/places.ts";
import { projectAt, projectName, useListed, type ProjectView } from "../../state/projects.ts";
import { parseDocParam } from "../../state/docLinks.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { EMPTY, OLD_COPY } from "../../state/words.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { useSlide } from "../home/motion.tsx";
import { useNow, useSlow, useSpaces } from "../hooks.ts";
import { ActionButton, Button, buttonClass, Field, Input, Modal, ModalActions, reportError, useModalClose } from "../kit.tsx";
import { QUIET, ROWS } from "../projects/look.ts";
import { useProjectsLoaded } from "../projects/known.ts";
import { projectNotes } from "../projects/notes.ts";
import { KeepRows } from "../projects/KeepRows.tsx";
import { canRename, RenameSheet } from "../projects/Rename.tsx";
import { Arriving, SkeletonFiles } from "../projects/skeletons.tsx";
import { href, navigate, useRoute } from "../router.ts";
import { moveWithArrows } from "../shared/arrows.ts";
import { EmptyState } from "../shared/EmptyState.tsx";
import { LoneFiles } from "../shared/LoneFiles.tsx";
import { Menu } from "../shared/Menu.tsx";
import { MenuRow, MenuRule } from "../shared/MenuRow.tsx";
import { Notices } from "../shared/Notices.tsx";
import { Failed, Page } from "../shared/Page.tsx";
import { SkeletonSub } from "../shared/Skeletons.tsx";
import { useLayout } from "../shell/layout.ts";
import { HEADER_ICON } from "../shell/ScreenHeader.tsx";
import { BigPlace } from "./BigFile.tsx";
import { DeletedHere } from "./DeletedHere.tsx";
import { FolderRows } from "./FolderRows.tsx";
import { InUse, LockLine, useMe } from "./InUse.tsx";
import { Crumbs, FolderName } from "./parts.tsx";
import { itemsFromFiles, upload } from "./UploadSheet.tsx";
import { Uploads } from "./Uploads.tsx";
import { useFileDrop } from "./useFileDrop.ts";
import { useFolder } from "./useFolder.ts";
import { cn } from "@/lib/utils";

// The files of a project, folder by folder (files-api.md §7). Without sessions of our own its top folder is the project's
// page; with them it is the other side of that page, one tab away (ProjectTabs). What belongs to a
// folder is in it and not on a screen of its own: what is on its way into it, what an app has in use, what was deleted
// here. A file that two machines changed at once is one row with a word that says so.

function NewFolderForm({ ns, dir, onDone }: { ns: string; dir: string; onDone: () => void }) {
  const close = useModalClose();
  const [name, setName] = useState("");
  const problem = name ? nameProblem(name.normalize("NFC")) : null;
  const create = async () => {
    const path = joinPath(dir, name.trim().normalize("NFC"));
    // Through commitOne: a folder in a protected place (`.claude/hooks`) needs the unlock and `allowProtected`.
    await commitOne(ns, { op: "mkdir", path, base: { absent: true }, mtimeMs: Date.now() }, "web new folder");
    onDone();
    close();
  };
  return (
    <form className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()}>
      <Field label="Name" error={problem ? ruleText(problem, "name") : null}>
        <Input autoFocus value={name} onChange={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
      </Field>
      <ModalActions className="mt-1">
        <ActionButton type="submit" variant="default" onClick={create} disabled={!name.trim() || !!problem}>
          Create
        </ActionButton>
      </ModalActions>
    </form>
  );
}

/** Held over the page: where it goes when one lets go. */
function DropHere({ name }: { name: ReactNode }) {
  return (
    <div data-slot="drop-here" aria-hidden="true" className="pointer-events-none absolute inset-0 z-20 grid place-items-center bg-background/85 p-4 appear">
      <div className="grid size-full place-items-center rounded-[26px] border-2 border-dashed border-ring/60">
        <p className="flex items-center gap-3 type-title">
          <Upload className="size-5" strokeWidth={1.8} />
          <span>Drop to add to {name}</span>
        </p>
      </div>
    </div>
  );
}

/** So long at the most the rows wait for the big files that stand among them. */
const BIG_WAIT_MS = 600;
/** So many of a folder's big files show at once, and so many more with each "Show more". */
const BIG_ROWS = 200;

/** What the page with sessions of our own has at the top of a project's folder: the way to its sessions (OurFiles.tsx). */
export type FolderTabs = ComponentType<{ p: ProjectView | null; active: "files"; className?: string }>;

/** `show` is a list of the folder that opens with it, by its address: the files in use, or what was deleted here. */
export function FilesScreen({ ns, dir, show = null, Tabs }: { ns: string; dir: string; show?: "locks" | "deleted" | null; Tabs?: FolderTabs }) {
  const spaces = useSpaces();
  const space = spaces.find((s) => s.spaceId === ns);
  const projects = useListed();
  const phone = useLayout() === "phone";
  const machines = useMachines();
  const now = useNow();
  const route = useRoute();
  const me = useMe();
  const folder = useFolder(ns, dir);
  const [all, setAll] = useState(false);
  const [newFolder, setNewFolder] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);

  // The two lists open in their place, with one tap; an address of an earlier version, or a card on Home, has one open.
  const [inUse, setInUse] = useState(show === "locks");
  const [deleted, setDeleted] = useState(show === "deleted");

  const project = projectAt(ns, dir, projects);
  // Until the hub has said which folders are projects, one right in the linked folder is taken for one: most are.
  const atTop = project ? project.root === dir : !dir.includes("/");
  /** The project whose page this folder is. */
  const top = !Tabs && atTop && project?.root ? project : null;
  /** One computer keeps it for itself: the hub has the old copy, which nobody can change. */
  const closed = project?.keptOn !== undefined;
  /** Whether files are added and folders made here: where that sleeps the folder is only read (contracts/launch.md). */
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const takes = awake && !closed;
  const projectsLoaded = useProjectsLoaded();
  const outer = atTop && dir !== "" ? projectAt(ns, parentOf(dir), projects) : null;
  const up = dir === "" || (atTop && (outer === null || outer.root === "")) ? "#/projects" : href(["files", ns], { path: parentOf(dir) || undefined });
  const own = atTop && project ? <RemoteText text={projectName(project)} /> : dir ? <RemoteText text={baseName(dir)} /> : <FolderName space={space} />;
  /** What the folder around this one is called: a project goes by its name. */
  const around = project && project.root !== "" && project.root === parentOf(dir) ? projectName(project) : baseName(parentOf(dir)) || (space?.name ?? "the folder around it");

  const view = useBigFiles(ns);
  const bigKnown = !useSlow(view === undefined, BIG_WAIT_MS) ? view !== undefined : true;
  const big = useMemo(() => bigIn(view, dir), [view, dir]);
  const ownLine = lineOf(view, dir);
  const [bigMax, setBigMax] = useState(BIG_ROWS);
  // The hub has no entry for a folder that nothing but big files is in.
  const onlyBig = folder.gone && (big.size > 0 || ownLine !== null);
  const gone = folder.gone && bigKnown && !onlyBig;
  const { page } = folder;
  const locks = (page?.locks ?? []).filter((l) => holds(l, now, me));
  const listed =
    bigKnown && (page || onlyBig)
      ? withBigFiles(folderRows(page?.entries ?? [], locks.filter((l) => l.path !== dir), all, !awake), big, { whole: !!view && !view.more, upTo: page?.nextCursor ? (page.entries.at(-1)?.path ?? null) : null, max: bigMax })
      : null;
  const rows = listed?.rows ?? null;
  const more = listed?.more ? () => setBigMax((n) => n + BIG_ROWS) : page?.nextCursor ? folder.more : null;
  const onFolder = locks.find((l) => l.path === dir) ?? null;
  const placed = usePlacedWarnings(now);
  const notes = projectNotes(top, projects, machines, placed, now);
  const warnings = [...notes.said, ...placed.filter((w) => w.place.at === "folder" && w.place.ns === ns && (w.place.path === dir || parentOf(w.place.path) === dir))];

  // Something went from the folder while it shows: the list of what was deleted here has one more.
  const [went, setWent] = useState(0);
  const had = useRef<ReadonlySet<string> | null>(null);
  useEffect(() => {
    if (!page) return;
    const paths = new Set(page.entries.map((e) => e.path));
    if (had.current && [...had.current].some((p) => !paths.has(p))) setWent((n) => n + 1);
    had.current = paths;
  }, [page]);

  // The file open beside or over this folder (the shell shows a file's own route that way from 768 px): its row is
  // marked, so the list and the open file read as one.
  const doc = parseDocParam(route.query.get("doc"));
  const openPath = route.parts[0] === "file" && route.parts[1] === ns ? route.query.get("path") : doc?.ns === ns ? doc.path : null;

  const slide = useSlide<HTMLDivElement>();
  const dropped = useFileDrop(dir, (items) => void (awake && items.then((list) => upload(ns, dir, list)).catch(reportError)));
  const over = dropped && awake;
  const pick = (e: React.ChangeEvent<HTMLInputElement>) => {
    const list = e.currentTarget.files;
    if (list) void upload(ns, dir, itemsFromFiles(dir, list)).catch(reportError);
    e.currentTarget.value = "";
  };

  const menuRows = (
    <>
      {!takes ? null : (
        <>
          <MenuRow icon={Upload} onClick={() => fileInput.current?.click()}>
            Upload files
          </MenuRow>
          <MenuRow icon={FolderUp} onClick={() => folderInput.current?.click()}>
            Upload a folder
          </MenuRow>
          <MenuRow icon={FolderPlus} opens onClick={() => setNewFolder(true)}>
            New folder
          </MenuRow>
        </>
      )}
      {onlyBig ? null : (
        <MenuRow icon={Download} waits onClick={() => downloadZip(ns, dir, dir ? baseName(dir) : (space?.davName ?? "files"))}>
          Download as zip
        </MenuRow>
      )}
      <MenuRule />
      {top && canRename(top) ? (
        <MenuRow icon={Pencil} opens onClick={() => setRenaming(true)}>
          Rename
        </MenuRow>
      ) : null}
      <MenuRow icon={LockIcon} onClick={() => setInUse(true)}>
        Files in use
      </MenuRow>
      <MenuRow icon={all ? EyeOff : Eye} onClick={() => setAll((v) => !v)}>
        {all ? "Hide system files" : "Show system files"}
      </MenuRow>
    </>
  );
  const menu = (
    <Menu label="Folder actions" title={escapeRemote((atTop && project ? projectName(project) : baseName(dir)) || (space?.name ?? "Folder"))} disabled={gone}>
      {top ? (
        // A project that is closed is in no list by its number any more: its page goes on at the address of its folder.
        <KeepRows project={top} machines={machines} before={() => route.parts[0] === "p" && navigate(href(["files", ns], { path: dir }), true)}>
          {menuRows}
        </KeepRows>
      ) : (
        menuRows
      )}
    </Menu>
  );
  const uploadButton = phone ? (
    <Button variant="ghost" size="icon-lg" aria-label="Upload files" disabled={gone} className={cn(HEADER_ICON, "shrink-0")} onClick={() => fileInput.current?.click()}>
      <Upload aria-hidden="true" strokeWidth={1.8} />
    </Button>
  ) : (
    <Button variant="outline" aria-label="Upload files" disabled={gone} onClick={() => fileInput.current?.click()}>
      <Upload aria-hidden="true" className="size-[18px]" />
      Upload
    </Button>
  );
  // With tabs the path starts at the project: its own top is where its files begin, and the title says that already.
  // Without them it starts at the linked folder and is there at the top too: it says where in that folder the project is.
  const start = Tabs && project && project.root !== "" ? project : null;
  const below = start ? crumbs(dir).filter((c) => c.path.length > start.root.length) : crumbs(dir);
  const path = (
    <Crumbs
      label="Folder path"
      items={[
        { name: start ? <RemoteText text={projectName(start)} /> : <FolderName space={space} />, href: href(["files", ns], { path: start?.root }) },
        ...below.map((c) => ({ name: <RemoteText text={c.name} />, href: href(["files", ns], { path: c.path }) })),
      ]}
    />
  );
  const n = rows?.length ?? 0;
  // Nothing stands in for a number that is not on its way: a folder that is gone or could not be read has none. In a
  // folder that is one line the page has not got all the files, so it says its size and counts none.
  const count = rows && ownLine ? formatStored(ownLine.size) : rows ? `${n.toLocaleString()}${more ? "+" : ""} ${n === 1 && !more ? "item" : "items"}` : gone || folder.error ? null : <SkeletonSub />;
  // On its page a project says where it is. Until the hub has said what is a project, nothing stands there that would go.
  const place = !Tabs && atTop && dir !== "" && !projectsLoaded ? <SkeletonSub /> : top && !gone ? <RemoteText className={top.note ? "text-pretty" : "truncate"} text={placeOf(top, machines)} /> : null;
  return (
    <Page
      slot="files-screen"
      title={own}
      sub={place ?? count}
      backHref={up}
      actions={
        <>
          {takes ? uploadButton : null}
          {menu}
        </>
      }
    >
      {awake ? (
        <>
          <input ref={fileInput} type="file" multiple hidden onChange={pick} />
          <input ref={folderInput} type="file" hidden {...{ webkitdirectory: "" }} onChange={pick} />
        </>
      ) : null}
      {over ? <DropHere name={own} /> : null}
      {/* A phone has the tabs at the top of a project and its path below that, as high; a wider window has both in one row.
          So the rows under them start at the same place in every folder. */}
      <div data-slot="folder-nav" className="flex min-w-0 items-center gap-4">
        {!Tabs || (phone && !atTop) ? null : <Tabs p={project} active="files" className="max-md:flex-1" />}
        {Tabs && atTop ? null : (
          <div data-slot="folder-path" className={cn("flex min-w-0 flex-1", Tabs && "min-h-13 md:min-h-0")}>
            {path}
          </div>
        )}
      </div>
      {closed ? <p className={QUIET}>{OLD_COPY}</p> : null}
      <Notices warnings={warnings} />
      {onFolder ? <LockLine ns={ns} lock={onFolder} now={now} whole={onFolder.depth === "infinity"} onReleased={folder.reload} /> : null}
      {inUse ? <InUse ns={ns} dir={dir} now={now} onClose={() => setInUse(false)} onReleased={folder.reload} /> : null}
      <Uploads ns={ns} dir={dir} />
      {/* A line over the rows comes or goes (an upload, a lock): they are seen to make room for it, and to close up. */}
      <div ref={slide} className="flex min-w-0 flex-col gap-4 md:gap-5">
        {gone ? (
          <EmptyState
            title="This folder is gone."
            action={
              <a href={up} className={buttonClass({ variant: "outline", className: "max-w-full" })}>
                {up === "#/projects" ? (
                  "All projects"
                ) : (
                  <span className="truncate">
                    Back to <RemoteText text={around} />
                  </span>
                )}
              </a>
            }
          />
        ) : (
          <Arriving waiting={!rows && !folder.error} shape={<SkeletonFiles />} onAgain={folder.reload} className="gap-4 md:gap-5">
            {folder.error ? <Failed error={folder.error} onRetry={folder.reload} /> : null}
            {rows && ownLine ? <BigPlace ns={ns} line={ownLine} /> : null}
            {!rows || (n === 0 && ownLine) ? null : n === 0 ? (
              <EmptyState
                title={EMPTY.folder}
                action={
                  !takes ? null : (
                    <Button variant="outline" onClick={() => fileInput.current?.click()}>
                      <Upload aria-hidden="true" className="size-[18px]" />
                      Add files
                    </Button>
                  )
                }
              />
            ) : (
              <div onKeyDown={moveWithArrows}>
                <FolderRows ns={ns} rows={rows} now={now} caseInsensitive={caseInsensitiveIn(spaces, ns)} openPath={openPath} />
              </div>
            )}
            {more ? (
              <ActionButton variant="outline" block onClick={more}>
                Show more
              </ActionButton>
            ) : null}
          </Arriving>
        )}
        {/* A folder that is gone too: what was in it can still be had back. */}
        {rows || gone ? (
          <div className={ROWS}>
            <DeletedHere ns={ns} dir={dir} now={now} gone={went} open={deleted} onOpen={setDeleted} />
          </div>
        ) : null}
        <LoneFiles files={notes.lone} />
      </div>
      {over ? <p role="status" className={cn(QUIET, "sr-only")}>Drop the files to add them here</p> : null}
      {newFolder ? (
        <Modal title="New folder" onClose={() => setNewFolder(false)}>
          <NewFolderForm ns={ns} dir={dir} onDone={folder.reload} />
        </Modal>
      ) : null}
      {renaming && top ? <RenameSheet p={top} onClose={() => setRenaming(false)} /> : null}
    </Page>
  );
}
