import { useCallback, useId, useState } from "react";
import { Download, FilePen, History as HistoryIcon, Pencil, SquareArrowOutUpRight, Trash2 } from "lucide-react";
import { D, type Entry } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { downloadFile, downloadRefusal } from "../../files/download.ts";
import { commitOne, deleteChange, moveChange, resolveWithCopy } from "../../files/fileOps.ts";
import { fileKind, maybeText } from "../../files/fileTypes.ts";
import { isProtectedAt, isProtectedPath } from "../../files/pathRules.ts";
import { baseName, crumbs, joinPath, nameProblem, parentOf, ruleText } from "../../files/paths.ts";
import { formatBytes, formatDateTime, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { isMarkdownPath, type DocRef } from "../../state/docLinks.ts";
import { useStore } from "../../state/store.ts";
import { confirm } from "../dialogs.tsx";
import { useSpaces } from "../hooks.ts";
import { ActionButton, Button, buttonClass, Field, Input, Modal, ModalActions, Notice, reportError, Spinner } from "../kit.tsx";
import { href, navigate, useRoute } from "../router.ts";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { OpenInAppSheet, ReplaceButton } from "./OpenInApp.tsx";
import { Body, Crumbs, Hint, Problem, ProtectedNote, ROW_BUTTON, Screen } from "./parts.tsx";
import { Preview } from "./previews.tsx";
import { useLiveEntry } from "./useEntry.ts";
import { cn } from "@/lib/utils";

// The file screen: what a file is, its preview and everything that can be done with it. On a phone a file opens
// here; from 768 px it opens as a document beside or over its folder (ui/shell/DocView.tsx), and "Open in Files"
// there leads here (`full=1`). With enough room the preview stands left and the details beside it.

function RenameSheet({ ns, entry, hrefOf, onClose }: { ns: string; entry: Entry; hrefOf: (path: string) => string; onClose(): void }) {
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
    navigate(hrefOf(to), true);
  };
  return (
    <Modal title="Rename or move" onClose={onClose}>
      <form className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()}>
        <Field label="Name" error={problem ? ruleText(problem, "name") : null}>
          <Input value={name} onChange={(e) => setName(e.currentTarget.value)} autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        </Field>
        <Field label="Folder" hint="A folder inside the space. Empty is the space itself.">
          <Input value={dir} onChange={(e) => setDir(e.currentTarget.value)} placeholder="Space root" autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        </Field>
        <ModalActions className="mt-1">
          <ActionButton type="submit" variant="default" onClick={save} disabled={!!problem || to === entry.path}>
            Save
          </ActionButton>
        </ModalActions>
      </form>
    </Modal>
  );
}

const NOTICE_ROW = "flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between";
const NOTICE_BUTTON = { variant: "outline", size: "sm", className: `${ROW_BUTTON} bg-background/60` } as const;

/** The cards beside the preview (under it on a phone): the details, and the list of what else can be done. */
const SIDE_CARD = "rounded-2xl border bg-card text-card-foreground shadow-xs dark:shadow-none";
/** A row of that list: 48 px, its icon first. The card clips what stands out of it, so the ring is drawn inside. */
const MANAGE_ROW = cn(
  "flex min-h-12 w-full items-center gap-3 px-4 text-left text-[15px] leading-5 font-medium transition-colors hover:bg-accent/60 active:bg-accent dark:hover:bg-input/40 dark:active:bg-input/40",
  "[&>svg]:size-[18px] [&>svg]:shrink-0 [&>svg]:text-muted-foreground",
  "outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset",
);
const MANAGE_DANGER = "text-destructive hover:bg-destructive/10 active:bg-destructive/10 dark:hover:bg-destructive/10 dark:active:bg-destructive/10 [&>svg]:text-destructive";

export function FileViewer({ ns, path }: { ns: string; path: string }) {
  const caps = useStore(app, (s) => s.status?.caps ?? null);
  const res = useLiveEntry(ns, path);
  const spaces = useSpaces();
  const space = spaces.find((s) => s.spaceId === ns);
  const [sheet, setSheet] = useState<"open" | "rename" | null>(null);
  const detailsId = useId();
  // Asked for at any width (`full=1`): the links of this screen to other files keep it, so they lead to this screen.
  const full = useRoute().query.get("full") === "1";
  const fileHref = useCallback((p: string) => href(["file", ns], { path: p, full: full ? 1 : undefined }), [ns, full]);
  const linkTo = useCallback((ref: DocRef) => href(["file", ref.ns], { path: ref.path, full: full ? 1 : undefined }), [full]);
  const entry = res.data;
  const gone = isApiError(res.error, "not_found");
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
    // The copy is gone and the original has its content: on to the original, where the layout shows a file by itself.
    navigate(href(["file", ns], { path: e.conflictOf!.path }), true);
  };

  const refusal = entry ? downloadRefusal(entry.size, caps) : null;
  const editable = !!entry && (kind.preview === "text" || maybeText(name, entry.size)) && entry.size <= D.editorMaxBytes;
  return (
    <Screen slot="file-screen">
      <ScreenHeader backHref={back} title={<RemoteText text={name} />} sub={entry && !gone ? `${formatBytes(entry.size)} · ${relativeTime(entry.mtimeMs)}` : null} />
      <Body>
        <Crumbs
          items={[
            { name: <RemoteText text={space?.name ?? "Space"} />, href: href(["files", ns]) },
            ...crumbs(parentOf(path)).map((c) => ({ name: <RemoteText text={c.name} />, href: href(["files", ns], { path: c.path }) })),
            { name: <RemoteText text={name} /> },
          ]}
        />
        {gone ? <Hint>This file is not here anymore. It was deleted or moved.</Hint> : <Problem error={res.error} onRetry={res.reload} />}
        {!entry && res.loading ? (
          <Hint>
            <Spinner />
          </Hint>
        ) : null}
        {entry && !gone ? (
          <>
            {entry.conflictOf ? (
              <Notice tone="warn" role="status" className={NOTICE_ROW}>
                <div className="min-w-0 [overflow-wrap:anywhere]">
                  Conflict copy of <RemoteText text={entry.conflictOf.path} /> from <RemoteText text={entry.conflictOf.deviceName} />, {formatDateTime(entry.conflictOf.at)}.
                </div>
                <div className="flex shrink-0 flex-wrap gap-2">
                  <ActionButton {...NOTICE_BUTTON} onClick={() => useCopy(entry)}>
                    Use this version
                  </ActionButton>
                  <a className={buttonClass(NOTICE_BUTTON)} href={fileHref(entry.conflictOf.path)}>
                    Open original
                  </a>
                </div>
              </Notice>
            ) : null}
            {isProtectedAt(spaces, ns, path) ? <ProtectedNote>Changing this file asks for your passkey.</ProtectedNote> : null}
            <div className="grid grid-cols-1 gap-4 @4xl/body:grid-cols-[minmax(0,1fr)_20rem] @4xl/body:items-start @4xl/body:gap-x-6">
              <div data-slot="file-actions" className="flex flex-wrap gap-2 @4xl/body:col-span-2">
                <ActionButton variant="default" onClick={() => downloadFile(ns, path, name, entry.size, caps)} disabled={!!refusal}>
                  <Download aria-hidden="true" className="size-[18px]" />
                  Download
                </ActionButton>
                {editable ? (
                  <a className={buttonClass({ variant: "outline" })} href={href(["edit", ns], { path })}>
                    <Pencil aria-hidden="true" className="size-[18px]" />
                    Edit
                  </a>
                ) : null}
                <Button variant="outline" onClick={() => setSheet("open")}>
                  <SquareArrowOutUpRight aria-hidden="true" className="size-[18px]" />
                  Open in app
                </Button>
              </div>
              {refusal ? <p className="-mt-1.5 px-1 text-[13px] leading-5 text-muted-foreground @4xl/body:col-span-2">{refusal}</p> : null}
              {/* A Markdown document stands 20 px from a phone's edges, as it does when a link in the chat opens it. */}
              <div data-slot="file-preview" className={cn("min-w-0", isMarkdownPath(path) && "px-2 pt-2 md:px-0")}>
                <Preview ns={ns} entry={entry} linkTo={linkTo} />
              </div>
              <aside data-slot="file-side" aria-label="About this file" className="flex min-w-0 flex-col gap-4">
                {/* The card's top is the preview's: its title is inside it. */}
                <section data-slot="file-details" aria-labelledby={detailsId} className={cn(SIDE_CARD, "px-4 py-3.5")}>
                  <h2 id={detailsId} className="text-[15px] leading-5 font-semibold">
                    Details
                  </h2>
                  <dl className="mt-2.5 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm leading-5 [&_dd]:[overflow-wrap:anywhere] [&_dt]:text-muted-foreground">
                    <dt>Changed by</dt>
                    <dd>
                      <RemoteText text={entry.deviceName} />
                    </dd>
                    <dt>Changed</dt>
                    <dd>{formatDateTime(entry.committedAt)}</dd>
                    <dt>Version</dt>
                    <dd>{entry.version}</dd>
                    {entry.exec ? (
                      <>
                        <dt>Executable</dt>
                        <dd>yes</dd>
                      </>
                    ) : null}
                  </dl>
                </section>
                {/* What else can be done with the file: one list of rows at every width, Delete last and in red. */}
                <div data-slot="file-manage" className={cn(SIDE_CARD, "flex flex-col divide-y overflow-hidden")}>
                  <a className={MANAGE_ROW} href={href(["history", ns], { path })}>
                    <HistoryIcon aria-hidden="true" />
                    History
                  </a>
                  <ReplaceButton ns={ns} entry={entry} onDone={res.reload} className={MANAGE_ROW} />
                  <button type="button" className={MANAGE_ROW} onClick={() => setSheet("rename")}>
                    <FilePen aria-hidden="true" />
                    Rename or move
                  </button>
                  <ActionButton className={cn(MANAGE_ROW, MANAGE_DANGER)} onClick={() => remove(entry).catch(reportError)}>
                    <Trash2 aria-hidden="true" />
                    Delete
                  </ActionButton>
                </div>
              </aside>
            </div>
          </>
        ) : null}
      </Body>
      {sheet === "open" && entry ? <OpenInAppSheet ns={ns} entry={entry} kind={kind} onClose={() => setSheet(null)} /> : null}
      {sheet === "rename" && entry ? <RenameSheet ns={ns} entry={entry} hrefOf={fileHref} onClose={() => setSheet(null)} /> : null}
    </Screen>
  );
}
