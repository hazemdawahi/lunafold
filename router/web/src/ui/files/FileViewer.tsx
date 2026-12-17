import { useState } from "preact/hooks";
import type { Entry } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { downloadFile, downloadRefusal } from "../../files/download.ts";
import { commitOne, deleteChange, moveChange, resolveWithCopy } from "../../files/fileOps.ts";
import { fileKind, maybeText } from "../../files/fileTypes.ts";
import { isProtectedAt, isProtectedPath } from "../../files/pathRules.ts";
import { baseName, joinPath, nameProblem, parentOf } from "../../files/paths.ts";
import { D } from "../../contract.ts";
import { formatBytes, formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, ErrorBanner, Icon, Pill, reportError, Sheet, Spinner, TopBar, useAsync } from "../kit.tsx";
import { href, navigate } from "../router.ts";
import { OpenInAppSheet, ReplaceButton } from "./OpenInApp.tsx";
import { ImagePreview, MediaPreview, PdfPreview, SheetPreview, TextPreview } from "./previews.tsx";

function Preview({ ns, entry }: { ns: string; entry: Entry }) {
  const kind = fileKind(baseName(entry.path));
  switch (kind.preview) {
    case "text":
      return <TextPreview ns={ns} path={entry.path} entry={entry} />;
    case "image":
    case "svg":
      return <ImagePreview ns={ns} path={entry.path} kind={kind} entry={entry} />;
    case "pdf":
      return <PdfPreview ns={ns} path={entry.path} />;
    case "audio":
    case "video":
      return <MediaPreview ns={ns} path={entry.path} kind={kind} />;
    case "sheet":
      return <SheetPreview ns={ns} path={entry.path} entry={entry} />;
    default:
      return maybeText(baseName(entry.path), entry.size) ? <TextPreview ns={ns} path={entry.path} entry={entry} /> : <p class="muted">No preview for this type.</p>;
  }
}

function RenameSheet({ ns, entry, onClose }: { ns: string; entry: Entry; onClose(): void }) {
  const [name, setName] = useState(baseName(entry.path));
  const [dir, setDir] = useState(parentOf(entry.path));
  const clean = name.trim().normalize("NFC");
  const problem = nameProblem(clean);
  const to = joinPath(dir.trim().replace(/^\/+|\/+$/g, ""), clean);
  const save = async () => {
    if ((await isProtectedPath(ns, to)) || (await isProtectedPath(ns, entry.path))) {
      if (!(await confirm("Change a protected file?", "This path can make tools run code. Your passkey is needed.", "Continue", true))) return;
    }
    await commitOne(ns, moveChange(entry, to), "web move");
    toast("Moved.", "success");
    onClose();
    navigate(href(["file", ns], { path: to }), true);
  };
  return (
    <Sheet title="Rename or move" onClose={onClose}>
      <label class="field">
        <span>Name</span>
        <input value={name} onInput={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" />
        {problem ? <div class="hint">Not a valid name ({problem}).</div> : null}
      </label>
      <label class="field">
        <span>Folder</span>
        <input value={dir} onInput={(e) => setDir(e.currentTarget.value)} placeholder="Space root" autoCapitalize="off" autoCorrect="off" />
      </label>
      <div class="actions">
        <ActionButton class="btn primary block" onClick={save} disabled={!!problem || to === entry.path}>
          Save
        </ActionButton>
      </div>
    </Sheet>
  );
}

export function FileViewer({ ns, path }: { ns: string; path: string }) {
  const caps = useStore(app, (s) => s.status?.caps ?? null);
  const res = useAsync(() => filesApi.entry(ns, path), [ns, path]);
  const spaces = useSpaces();
  const [sheet, setSheet] = useState<"open" | "rename" | null>(null);
  const entry = res.data;
  const name = baseName(path);
  const kind = fileKind(name);
  const back = href(["files", ns], { path: parentOf(path) });

  const remove = async (e: Entry) => {
    if (!(await confirm("Delete this file?", "It stays in history and in Recently deleted.", "Delete", true))) return;
    await commitOne(ns, deleteChange(e), "web delete");
    toast("Deleted.", "success");
    navigate(back, true);
  };
  const useCopy = async (e: Entry) => {
    let original: Entry | null = null;
    try {
      original = await filesApi.entry(ns, e.conflictOf!.path);
    } catch (err) {
      if (!isApiError(err, "not_found")) throw err;
    }
    if (!(await confirm("Use this version?", "The conflict copy replaces the original file. The original stays in history.", "Use this version"))) return;
    await commitOne(ns, resolveWithCopy(e, original), "web resolve conflict");
    toast("Conflict resolved.", "success");
    navigate(href(["file", ns], { path: e.conflictOf!.path }), true);
  };

  return (
    <div class="screen">
      <TopBar backHref={back} title={<RemoteText text={name} />} sub={entry ? `${formatBytes(entry.size)} · ${relativeTime(entry.mtimeMs)}` : null} />
      <div class="content">
        <ErrorBanner error={res.error} onRetry={res.reload} />
        {!entry && res.loading ? <Spinner /> : null}
        {entry ? (
          <>
            {entry.conflictOf ? (
              <div class="banner" role="status">
                Conflict copy of <RemoteText text={entry.conflictOf.path} /> from <RemoteText text={entry.conflictOf.deviceName} />, {formatDateTime(entry.conflictOf.at)}.
                <div class="actions">
                  <ActionButton class="btn small" onClick={() => useCopy(entry)}>
                    Use this version
                  </ActionButton>
                  <a class="btn small" href={href(["file", ns], { path: entry.conflictOf.path })}>
                    Open original
                  </a>
                </div>
              </div>
            ) : null}
            {isProtectedAt(spaces, ns, path) ? (
              <div class="banner info">
                <Pill kind="accent">protected</Pill> Changing this file asks for your passkey.
              </div>
            ) : null}
            <div class="row-actions">
              <ActionButton class="btn primary" onClick={() => downloadFile(ns, path, name, entry.size, caps)} disabled={!!downloadRefusal(entry.size, caps)}>
                <Icon name="download" size={18} /> Download
              </ActionButton>
              {(kind.preview === "text" || maybeText(name, entry.size)) && entry.size <= D.editorMaxBytes ? (
                <a class="btn" href={href(["edit", ns], { path })}>
                  <Icon name="edit" size={18} /> Edit
                </a>
              ) : null}
              <button class="btn" onClick={() => setSheet("open")}>
                <Icon name="open" size={18} /> Open in app
              </button>
              <ReplaceButton ns={ns} entry={entry} onDone={res.reload} />
            </div>
            {downloadRefusal(entry.size, caps) ? <p class="muted small-text">{downloadRefusal(entry.size, caps)}</p> : null}
            <Preview ns={ns} entry={entry} />
            <div class="section-title">Details</div>
            <dl class="kv card">
              <dt>Changed by</dt>
              <dd>
                <RemoteText text={entry.deviceName} />, {formatDateTime(entry.committedAt)}
              </dd>
              <dt>Version</dt>
              <dd>{entry.version}</dd>
              {entry.exec ? (
                <>
                  <dt>Executable</dt>
                  <dd>yes</dd>
                </>
              ) : null}
            </dl>
            <div class="row-actions">
              <a class="btn" href={href(["history", ns], { path })}>
                <Icon name="history" size={18} /> History
              </a>
              <button class="btn" onClick={() => setSheet("rename")}>
                Rename or move
              </button>
              <ActionButton class="btn danger" onClick={() => remove(entry).catch(reportError)}>
                <Icon name="trash" size={18} /> Delete
              </ActionButton>
            </div>
          </>
        ) : null}
      </div>
      {sheet === "open" && entry ? <OpenInAppSheet ns={ns} entry={entry} kind={kind} onClose={() => setSheet(null)} /> : null}
      {sheet === "rename" && entry ? <RenameSheet ns={ns} entry={entry} onClose={() => setSheet(null)} /> : null}
    </div>
  );
}
