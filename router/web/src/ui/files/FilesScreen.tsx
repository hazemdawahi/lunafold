import { useEffect, useRef, useState } from "preact/hooks";
import { isProtectedIn, type EntriesPage, type Entry, type Lock } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { downloadZip } from "../../files/download.ts";
import { caseInsensitiveIn } from "../../files/pathRules.ts";
import { baseName, crumbs, isHiddenLitter, joinPath, nameProblem } from "../../files/paths.ts";
import { commitOne } from "../../files/fileOps.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { filesChanged, retainTopic, toast } from "../../state/app.ts";
import { ActionButton, Empty, ErrorBanner, Icon, Pill, reportError, Sheet, Spinner, TopBar } from "../kit.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { href, navigate } from "../router.ts";
import { itemsFromFiles, useUploader } from "./UploadSheet.tsx";

// Browse a space (files-api.md §7): listing with locks, conflict copies, symlinks and protected paths.

export function locksFor(path: string, locks: Lock[]): Lock[] {
  return locks.filter((l) => l.path === path || (l.depth === "infinity" && (l.path === "" || path.startsWith(`${l.path}/`))));
}

const LOCK_TEXT: Record<string, string> = {
  open_in_app: "open in an app",
  uploading: "uploading",
  agent_writing: "agent writing",
  user: "locked",
  editing: "being edited",
  webdav: "locked over WebDAV",
};

function EntryRow({ ns, e, locks, now, caseInsensitive }: { ns: string; e: Entry; locks: Lock[]; now: number; caseInsensitive: boolean }) {
  const name = baseName(e.path);
  const isDir = e.kind === "dir";
  const target = isDir ? href(["files", ns], { path: e.path }) : href(["file", ns], { path: e.path });
  const lock = locks[0];
  return (
    <a class="list-item" href={target}>
      <span class="file-icon" aria-hidden="true">
        <Icon name={isDir ? "folder" : "file"} size={20} />
      </span>
      <span class="main">
        <span class="title">
          <RemoteText text={name} />
        </span>
        <span class="meta">
          {e.kind === "symlink" ? (
            <>
              link to <RemoteText text={e.target ?? ""} />
            </>
          ) : isDir ? (
            "folder"
          ) : (
            `${formatBytes(e.size)} · ${relativeTime(e.mtimeMs, now)}`
          )}
          {!isDir ? (
            <>
              {" · "}
              <RemoteText text={e.deviceName} />
            </>
          ) : null}
        </span>
        {lock ? (
          <span class="meta">
            <Icon name="lock" size={12} /> {LOCK_TEXT[lock.reason] ?? lock.reason} by <RemoteText text={lock.holder.name} />
          </span>
        ) : null}
      </span>
      {e.conflictOf ? <Pill kind="warn">conflict</Pill> : null}
      {isProtectedIn(e.path, caseInsensitive) ? <Pill kind="accent">protected</Pill> : null}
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
    <Sheet title="New folder" onClose={onClose}>
      <label class="field">
        <span>Name</span>
        <input value={name} onInput={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" />
        {problem ? <div class="hint">Not a valid name ({problem}).</div> : null}
      </label>
      <div class="actions">
        <ActionButton class="btn primary block" onClick={create} disabled={!name.trim() || !!problem}>
          Create
        </ActionButton>
      </div>
    </Sheet>
  );
}

export function SpacePicker() {
  const spaces = useSpaces();
  useEffect(() => {
    if (spaces.length === 1) navigate(href(["files", spaces[0]!.spaceId]), true);
  }, [spaces]);
  return (
    <div class="screen">
      <TopBar title="Files" />
      <div class="content">
        {spaces.length === 0 ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : (
          <div class="list">
            {spaces.map((s) => (
              <a key={s.spaceId} class="list-item" href={href(["files", s.spaceId])}>
                <span class="file-icon" aria-hidden="true">
                  <Icon name="folder" size={20} />
                </span>
                <span class="main">
                  <span class="title">
                    <RemoteText text={s.name} />
                  </span>
                  <span class="meta">
                    {s.trackedFiles} files · {formatBytes(s.totalBytes)}
                  </span>
                </span>
              </a>
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

export function FilesScreen({ ns, dir }: { ns: string; dir: string }) {
  const spaces = useSpaces();
  const space = spaces.find((s) => s.spaceId === ns);
  const now = useNow();
  const [page, setPage] = useState<EntriesPage | null>(null);
  const [more, setMore] = useState<Entry[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [loading, setLoading] = useState(true);
  const [showHidden, setShowHidden] = useState(false);
  const [menu, setMenu] = useState(false);
  const [newFolder, setNewFolder] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const gen = useRef(0);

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

  return (
    <div class="screen">
      <TopBar
        title={<RemoteText text={title} />}
        backHref={dir ? href(["files", ns], { path: dir.includes("/") ? dir.slice(0, dir.lastIndexOf("/")) : "" }) : spaces.length > 1 ? "#/files" : undefined}
        right={
          <>
            <button class="icon-btn" aria-label="Upload files" onClick={() => fileInput.current?.click()} disabled={uploader.busy}>
              <Icon name="upload" />
            </button>
            <button class="icon-btn" aria-label="More file actions" onClick={() => setMenu(true)}>
              <Icon name="more" />
            </button>
          </>
        }
      />
      <input
        ref={fileInput}
        type="file"
        multiple
        hidden
        onChange={(e) => {
          const list = e.currentTarget.files;
          if (list) void uploader.start(itemsFromFiles(dir, list));
          e.currentTarget.value = "";
        }}
      />
      <input
        ref={folderInput}
        type="file"
        hidden
        {...{ webkitdirectory: "" }}
        onChange={(e) => {
          const list = e.currentTarget.files;
          if (list) void uploader.start(itemsFromFiles(dir, list));
          e.currentTarget.value = "";
        }}
      />
      <div class="content">
        <nav class="crumbs" aria-label="Folder path">
          <a href={href(["files", ns])}>
            <RemoteText text={space?.name ?? "Space"} />
          </a>
          {crumbs(dir).map((c) => (
            <span key={c.path}>
              {" / "}
              <a href={href(["files", ns], { path: c.path })}>
                <RemoteText text={c.name} />
              </a>
            </span>
          ))}
        </nav>
        <ErrorBanner error={error} onRetry={() => void load()} />
        {loading && !page ? (
          <Empty>
            <Spinner />
          </Empty>
        ) : entries.length === 0 && !error ? (
          <Empty>This folder is empty.</Empty>
        ) : (
          <div class="list">
            {[...dirs, ...files].map((e) => (
              <EntryRow key={e.path} ns={ns} e={e} locks={locksFor(e.path, page?.locks ?? [])} now={now} caseInsensitive={caseInsensitiveIn(spaces, ns)} />
            ))}
          </div>
        )}
        {page?.nextCursor ? (
          <ActionButton class="btn block" onClick={loadMore}>
            Show more
          </ActionButton>
        ) : null}
      </div>
      {menu ? (
        <Sheet title="Folder" onClose={() => setMenu(false)}>
          <div class="actions">
            <button
              class="btn block"
              onClick={() => {
                setMenu(false);
                fileInput.current?.click();
              }}
            >
              <Icon name="upload" size={18} /> Upload files
            </button>
            <button
              class="btn block"
              onClick={() => {
                setMenu(false);
                folderInput.current?.click();
              }}
            >
              <Icon name="upload" size={18} /> Upload a folder
            </button>
            <button
              class="btn block"
              onClick={() => {
                setMenu(false);
                setNewFolder(true);
              }}
            >
              <Icon name="plus" size={18} /> New folder
            </button>
            <ActionButton
              class="btn block"
              onClick={async () => {
                await downloadZip(ns, dir, dir ? baseName(dir) : (space?.davName ?? "space"));
                setMenu(false);
              }}
            >
              <Icon name="download" size={18} /> Download as zip
            </ActionButton>
            <a class="btn block" href={href(["conflicts", ns])}>
              Conflict copies
            </a>
            <a class="btn block" href={href(["deleted", ns], { prefix: dir })}>
              Recently deleted
            </a>
            <a class="btn block" href={href(["locks", ns], { prefix: dir })}>
              Locks
            </a>
            <button class="btn block" onClick={() => setShowHidden((v) => !v)}>
              {showHidden ? "Hide system files" : "Show system files"}
            </button>
          </div>
        </Sheet>
      ) : null}
      {newFolder ? (
        <NewFolderSheet
          ns={ns}
          dir={dir}
          onClose={() => {
            setNewFolder(false);
            void load().catch(reportError);
          }}
        />
      ) : null}
      {uploader.sheet}
    </div>
  );
}
