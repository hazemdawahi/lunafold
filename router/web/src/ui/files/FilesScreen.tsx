import { useEffect, useRef, useState } from "react";
import { ChevronRight, Copy, Download, Ellipsis, Eye, EyeOff, Folder, FolderPlus, FolderUp, Lock as LockIcon, Trash2, Upload } from "lucide-react";
import { isProtectedIn, type EntriesPage, type Entry, type Lock } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { downloadZip } from "../../files/download.ts";
import { caseInsensitiveIn } from "../../files/pathRules.ts";
import { baseName, crumbs, isHiddenLitter, joinPath, nameProblem, ruleText } from "../../files/paths.ts";
import { commitOne } from "../../files/fileOps.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { filesChanged, retainTopic, toast } from "../../state/app.ts";
import { parseDocParam } from "../../state/docLinks.ts";
import { ActionButton, Button, Field, Input, Modal, ModalActions, reportError, Spinner } from "../kit.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { href, navigate, useRoute } from "../router.ts";
import { Chip } from "../sessions/SessionChip.tsx";
import { HEADER_ICON, HeaderAction, ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Body, Cell, Crumbs, entryIcon, HeadCell, Hint, ListHead, LOCK_REASON, MENU_ROW, Problem, ROW_LINK, ROW_META, ROW_TITLE, Rows, Screen, TABLE, TABLE_ROW, Tile } from "./parts.tsx";
import { itemsFromFiles, useUploader } from "./UploadSheet.tsx";
import { cn } from "@/lib/utils";

// Browse a space (files-api.md §7): listing with locks, conflict copies, symlinks and protected paths.
//
// The list is a column of rows. In a narrow screen (a phone, or the folder beside an open file) a row says a file's
// size, age and device on its second line; with 768 px of room or more these are columns, as in a file manager.

export function locksFor(path: string, locks: Lock[]): Lock[] {
  return locks.filter((l) => l.path === path || (l.depth === "infinity" && (l.path === "" || path.startsWith(`${l.path}/`))));
}

// The columns of the wide list: the same widths in the head and in every row.
const COL_SIZE = "w-20 text-right tabular-nums";
const COL_CHANGED = "w-24";
const COL_BY = "w-44";

function EntryRow({ ns, e, locks, now, caseInsensitive, open }: { ns: string; e: Entry; locks: Lock[]; now: number; caseInsensitive: boolean; open: boolean }) {
  const name = baseName(e.path);
  const isDir = e.kind === "dir";
  const target = isDir ? href(["files", ns], { path: e.path }) : href(["file", ns], { path: e.path });
  const lock = locks[0];
  const Kind = entryIcon(e);
  const changed = relativeTime(e.mtimeMs, now);
  return (
    <a
      data-slot="file-row"
      data-kind={e.kind}
      href={target}
      aria-current={open ? "true" : undefined}
      className={cn(
        ROW_LINK,
        TABLE_ROW,
        "aria-[current=true]:border-brand-violet/45 aria-[current=true]:bg-accent dark:aria-[current=true]:border-brand-lilac/40 @3xl/body:min-h-14 @3xl/body:py-2",
        // The marked row lies on the accent: in the light theme its quiet text and its violet chip take a darker shade
        // there, to stay at 4.5 to 1 (the theme's own read 4.48 and 4.25 on it).
        "aria-[current=true]:[--color-brand-violet-deep:#5b3dc6] aria-[current=true]:[--muted-foreground:#5f5b6b] dark:aria-[current=true]:[--muted-foreground:#aaa4c4]",
      )}
    >
      <Tile tone={isDir ? "violet" : "plain"}>
        <Kind />
      </Tile>
      <span className="min-w-0 flex-1">
        {/* A chip stands right after the name it is about, not out in the row among the columns. */}
        <span className="flex min-w-0 items-center gap-2">
          <span data-slot="file-name" className={cn(ROW_TITLE, "min-w-0")}>
            <RemoteText text={name} />
          </span>
          {e.conflictOf ? (
            <Chip tone="gold" className="shrink-0">
              conflict
            </Chip>
          ) : null}
          {isProtectedIn(e.path, caseInsensitive) ? (
            <Chip tone="violet" className="shrink-0">
              protected
            </Chip>
          ) : null}
        </span>
        <span className={cn(ROW_META, e.kind !== "symlink" && "@3xl/body:hidden")}>
          {e.kind === "symlink" ? (
            <>
              link to <RemoteText text={e.target ?? ""} />
            </>
          ) : isDir ? (
            "folder"
          ) : (
            `${formatBytes(e.size)} · ${changed}`
          )}
          {!isDir ? (
            <span className={cn(e.kind === "symlink" && "@3xl/body:hidden")}>
              {" · "}
              <RemoteText text={e.deviceName} />
            </span>
          ) : null}
        </span>
        {lock ? (
          <span className="mt-0.5 flex items-center gap-1 text-[13px] leading-5 text-muted-foreground">
            <LockIcon aria-hidden="true" className="size-3.5 shrink-0" />
            <span className="truncate">
              {LOCK_REASON[lock.reason] ?? lock.reason} by <RemoteText text={lock.holder.name} />
            </span>
          </span>
        ) : null}
      </span>
      <Cell className={COL_SIZE}>{isDir ? "" : e.kind === "symlink" ? "link" : formatBytes(e.size)}</Cell>
      <Cell className={COL_CHANGED}>{isDir ? "" : changed}</Cell>
      <Cell late className={COL_BY}>
        {isDir ? null : <RemoteText text={e.deviceName} />}
      </Cell>
    </a>
  );
}

function NewFolderSheet({ ns, dir, onClose }: { ns: string; dir: string; onClose(): void }) {
  const [name, setName] = useState("");
  const problem = name ? nameProblem(name.normalize("NFC")) : null;
  const create = async () => {
    const path = joinPath(dir, name.trim().normalize("NFC"));
    // Through commitOne: a folder in a protected place (`.claude/hooks`) needs the passkey and `allowProtected`.
    await commitOne(ns, { op: "mkdir", path, base: { absent: true }, mtimeMs: Date.now() }, "web new folder");
    toast("Folder created.", "success");
    onClose();
  };
  return (
    <Modal title="New folder" onClose={onClose}>
      <form className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()}>
        <Field label="Name" error={problem ? ruleText(problem, "name") : null}>
          <Input value={name} onChange={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        </Field>
        <ModalActions className="mt-1">
          <ActionButton type="submit" variant="default" onClick={create} disabled={!name.trim() || !!problem}>
            Create
          </ActionButton>
        </ModalActions>
      </form>
    </Modal>
  );
}

/** What can be done with the folder, and the ways to its conflict copies, deleted files and locks. */
function FolderMenu({
  ns,
  dir,
  zipName,
  showHidden,
  onUploadFiles,
  onUploadFolder,
  onNewFolder,
  onToggleHidden,
  onClose,
}: {
  ns: string;
  dir: string;
  zipName: string;
  showHidden: boolean;
  onUploadFiles(): void;
  onUploadFolder(): void;
  onNewFolder(): void;
  onToggleHidden(): void;
  onClose(): void;
}) {
  const rule = <div role="separator" className="mx-3 my-1.5 h-px bg-border" />;
  const more = <ChevronRight aria-hidden="true" />;
  return (
    <Modal title="Folder" onClose={onClose} className="md:max-w-sm">
      <div data-slot="menu" className="-mx-3 flex flex-col">
        <button type="button" className={MENU_ROW} onClick={onUploadFiles}>
          <Upload aria-hidden="true" />
          Upload files
        </button>
        <button type="button" className={MENU_ROW} onClick={onUploadFolder}>
          <FolderUp aria-hidden="true" />
          Upload a folder
        </button>
        <button type="button" className={MENU_ROW} onClick={onNewFolder}>
          <FolderPlus aria-hidden="true" />
          New folder
        </button>
        <ActionButton
          className={MENU_ROW}
          onClick={async () => {
            await downloadZip(ns, dir, zipName);
            onClose();
          }}
        >
          <Download aria-hidden="true" />
          Download as zip
        </ActionButton>
        {rule}
        <a className={MENU_ROW} href={href(["conflicts", ns])}>
          <Copy aria-hidden="true" />
          <span className="flex-1">Conflict copies</span>
          {more}
        </a>
        <a className={MENU_ROW} href={href(["deleted", ns], { prefix: dir })}>
          <Trash2 aria-hidden="true" />
          <span className="flex-1">Recently deleted</span>
          {more}
        </a>
        <a className={MENU_ROW} href={href(["locks", ns], { prefix: dir })}>
          <LockIcon aria-hidden="true" />
          <span className="flex-1">Locks</span>
          {more}
        </a>
        {rule}
        <button type="button" className={MENU_ROW} onClick={onToggleHidden}>
          {showHidden ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
          {showHidden ? "Hide system files" : "Show system files"}
        </button>
      </div>
    </Modal>
  );
}

export function SpacePicker() {
  const spaces = useSpaces();
  useEffect(() => {
    if (spaces.length === 1) navigate(href(["files", spaces[0]!.spaceId]), true);
  }, [spaces]);
  return (
    <Screen slot="spaces-screen">
      <ScreenHeader title="Files" />
      <Body>
        {spaces.length === 0 ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : (
          <div data-slot="space-list" className="grid grid-cols-1 gap-2 @2xl/body:grid-cols-2 @5xl/body:grid-cols-3">
            {spaces.map((s) => (
              <a key={s.spaceId} data-slot="space-row" className={ROW_LINK} href={href(["files", s.spaceId])}>
                <Tile tone="violet">
                  <Folder />
                </Tile>
                <span className="min-w-0 flex-1">
                  <span className={ROW_TITLE}>
                    <RemoteText text={s.name} />
                  </span>
                  <span className={ROW_META}>
                    {s.trackedFiles} files · {formatBytes(s.totalBytes)}
                  </span>
                </span>
                <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
              </a>
            ))}
          </div>
        )}
      </Body>
    </Screen>
  );
}

export function FilesScreen({ ns, dir }: { ns: string; dir: string }) {
  const spaces = useSpaces();
  const space = spaces.find((s) => s.spaceId === ns);
  const now = useNow();
  const route = useRoute();
  const [page, setPage] = useState<EntriesPage | null>(null);
  const [more, setMore] = useState<Entry[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const [showHidden, setShowHidden] = useState(false);
  const [menu, setMenu] = useState(false);
  const [newFolder, setNewFolder] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const menuButton = useRef<HTMLButtonElement>(null);
  const gen = useRef(0);
  /**
   * A sheet the menu opened gives the focus back to the menu's button: the menu item that opened it is gone. Run
   * after the sheet's own attempt (kit.tsx Modal), and only where that found nothing to go back to.
   */
  const focusMenuButton = () =>
    window.setTimeout(() => {
      const at = document.activeElement;
      if (!at || at === document.body) menuButton.current?.focus({ preventScroll: true });
    }, 0);

  const load = async () => {
    const my = ++gen.current;
    setLoading(true);
    try {
      const p = await filesApi.entries(ns, dir);
      if (my !== gen.current) return;
      setPage(p);
      setMore([]);
      setError(null);
    } catch (e) {
      if (my === gen.current) setError(e);
    } finally {
      if (my === gen.current) setLoading(false);
    }
  };

  const loadMore = async () => {
    if (!page?.nextCursor) return;
    const next = await filesApi.entries(ns, dir, page.nextCursor);
    setMore((m) => [...m, ...next.entries]);
    setPage({ ...page, nextCursor: next.nextCursor, locks: [...page.locks, ...next.locks] });
  };

  useEffect(() => {
    setPage(null);
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ns, dir]);

  // Live refresh while the folder is shown (topic files:<ns>, stream.md §6).
  useEffect(() => {
    const release = retainTopic(`files:${ns}`);
    let timer: number | undefined;
    const off = filesChanged.on((e) => {
      if (e.namespace !== ns) return;
      window.clearTimeout(timer);
      timer = window.setTimeout(() => void load(), 400);
    });
    return () => {
      release();
      off();
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ns, dir]);

  const uploader = useUploader(ns, () => void load());
  const entries = [...(page?.entries ?? []), ...more].filter((e) => showHidden || !isHiddenLitter(baseName(e.path)));
  const dirs = entries.filter((e) => e.kind === "dir");
  const files = entries.filter((e) => e.kind !== "dir");
  const title = dir ? baseName(dir) : (space?.name ?? "Files");
  // The file open beside or over this folder (the shell shows a file's own route that way from 768 px): its row is
  // marked, so the list and the open file read as one.
  const doc = parseDocParam(route.query.get("doc"));
  const openPath = route.parts[0] === "file" && route.parts[1] === ns ? route.query.get("path") : doc?.ns === ns ? doc.path : null;
  const pickFiles = (e: React.ChangeEvent<HTMLInputElement>) => {
    const list = e.currentTarget.files;
    if (list) void uploader.start(itemsFromFiles(dir, list));
    e.currentTarget.value = "";
  };

  return (
    <Screen slot="files-screen">
      <ScreenHeader
        title={<RemoteText text={title} />}
        sub={page && entries.length > 0 ? `${entries.length}${page.nextCursor ? "+" : ""} ${entries.length === 1 && !page.nextCursor ? "item" : "items"}` : null}
        backHref={dir ? href(["files", ns], { path: dir.includes("/") ? dir.slice(0, dir.lastIndexOf("/")) : "" }) : spaces.length > 1 ? "#/files" : undefined}
      >
        <Button ref={menuButton} variant="ghost" size="icon-lg" className={cn(HEADER_ICON, "shrink-0")} aria-label="More file actions" onClick={() => setMenu(true)}>
          <Ellipsis className="size-5" />
        </Button>
        <HeaderAction primary icon={Upload} label="Upload files" word="Upload" onClick={() => fileInput.current?.click()} />
      </ScreenHeader>
      <input ref={fileInput} type="file" multiple hidden onChange={pickFiles} />
      <input ref={folderInput} type="file" hidden {...{ webkitdirectory: "" }} onChange={pickFiles} />
      <Body>
        <Crumbs
          label="Folder path"
          items={[
            { name: <RemoteText text={space?.name ?? "Space"} />, href: href(["files", ns]) },
            ...crumbs(dir).map((c) => ({ name: <RemoteText text={c.name} />, href: href(["files", ns], { path: c.path }) })),
          ]}
        />
        <Problem error={error} onRetry={() => void load()} />
        {loading && !page ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : entries.length === 0 && !error ? (
          <Hint>This folder is empty.</Hint>
        ) : entries.length > 0 ? (
          <Rows data-slot="file-list" className="@3xl/body:gap-1.5">
            <ListHead>
              <span className="w-10 shrink-0" />
              <span className="min-w-0 flex-1">Name</span>
              <HeadCell className={COL_SIZE}>Size</HeadCell>
              <HeadCell className={COL_CHANGED}>Changed</HeadCell>
              <HeadCell late className={COL_BY}>
                Changed by
              </HeadCell>
            </ListHead>
            <Rows data-slot="file-rows" className={TABLE}>
              {[...dirs, ...files].map((e) => (
                <EntryRow key={e.path} ns={ns} e={e} locks={locksFor(e.path, page?.locks ?? [])} now={now} caseInsensitive={caseInsensitiveIn(spaces, ns)} open={e.path === openPath} />
              ))}
            </Rows>
          </Rows>
        ) : null}
        {page?.nextCursor ? (
          <ActionButton variant="outline" block onClick={loadMore}>
            Show more
          </ActionButton>
        ) : null}
      </Body>
      {menu ? (
        <FolderMenu
          ns={ns}
          dir={dir}
          zipName={dir ? baseName(dir) : (space?.davName ?? "space")}
          showHidden={showHidden}
          onUploadFiles={() => {
            setMenu(false);
            fileInput.current?.click();
          }}
          onUploadFolder={() => {
            setMenu(false);
            folderInput.current?.click();
          }}
          onNewFolder={() => {
            setMenu(false);
            setNewFolder(true);
          }}
          onToggleHidden={() => setShowHidden((v) => !v)}
          onClose={() => setMenu(false)}
        />
      ) : null}
      {newFolder ? (
        <NewFolderSheet
          ns={ns}
          dir={dir}
          onClose={() => {
            setNewFolder(false);
            focusMenuButton();
            void load().catch(reportError);
          }}
        />
      ) : null}
      {uploader.sheet}
    </Screen>
  );
}
