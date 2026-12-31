import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Check, CircleAlert } from "lucide-react";
import type { Base } from "../../contract.ts";
import { blobUrlFor } from "../../files/blobPolicy.ts";
import { fileKind } from "../../files/fileTypes.ts";
import { baseName, joinPath, parentOf, pathProblem } from "../../files/paths.ts";
import { ruleText } from "../../files/ruleText.ts";
import { matchByName, openInApp, type OpenInAppRecord } from "../../files/records.ts";
import { discardShare, loadShare, type ShareDrop, type SharedFile } from "../../files/share.ts";
import type { UploadItem } from "../../files/uploadFlow.ts";
import { dropUpload, uploads } from "../../files/uploads.ts";
import { DOT, formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText, Escaped } from "../../render/remoteText.tsx";
import { scrolls } from "../../render/scrolls.ts";
import { useAwake, useNow, useObjectUrl, useSpaces } from "../hooks.ts";
import { ActionButton, buttonClass, Field, Notice, Select, Tick } from "../kit.tsx";
import { useAsync } from "../useAsync.ts";
import { PLAIN_BUTTON, PRESS_ROW, QUIET, ROW_SIDES, ROW_TEXT, ROWS } from "../projects/look.ts";
import { SkeletonFiles } from "../projects/skeletons.tsx";
import { ShareWaiting } from "../projects/waiting.tsx";
import { href, navigate } from "../router.ts";
import { Failed, Page } from "../shared/Page.tsx";
import { cleanFolder, FolderField } from "./FolderField.tsx";
import { cameBack } from "./OpenInApp.tsx";
import { entryIcon } from "./parts.tsx";
import { Uploads } from "./Uploads.tsx";
import { upload } from "./UploadSheet.tsx";
import { cn } from "@/lib/utils";

// Files that another app shares with Lunafold (Web Share Target, files-api.md §11.4, SEC-20): what they are and where
// each one goes. Nothing is saved without the tap on Save, and nothing is let go before it is saved or discarded.

const ERRORS: Record<string, string> = {
  no_service_worker: "The app was not ready to receive files. Open Lunafold once, then share again.",
  too_many_files: "Too many files at once (at most 20).",
  // A no-break space: the number stays with its unit on a phone.
  too_large: "The files are too large to share (at most 100\u00a0MB together).",
  no_files: "Nothing to save: the share had no files.",
  bad_request: "The share could not be read.",
};

/** So many files that were opened in another app are offered at once; one tap shows the others. */
const OFFER_MAX = 3;

/** Where one file goes: in the place of a file that was opened in another app, or into a folder under its own name. */
type Choice = { replace: OpenInAppRecord } | { ns: string; folder: string };

interface Target {
  ns: string;
  path: string;
  base: Base;
  replaces: OpenInAppRecord | null;
}

function targetOf(f: SharedFile, c: Choice, linked: string | undefined): Target | null {
  if ("replace" in c) return { ns: c.replace.namespace, path: c.replace.path, base: { version: c.replace.version }, replaces: c.replace };
  const ns = c.ns || linked;
  const path = joinPath(cleanFolder(c.folder), f.name);
  return ns && !pathProblem(path) ? { ns, path, base: { absent: true }, replaces: null } : null;
}

const lookScrolls = scrolls("The beginning of the file");

/** The first look at a file: a picture, or the beginning of a text. */
function Look({ f }: { f: SharedFile }) {
  const kind = fileKind(f.name);
  const picture = useObjectUrl(kind.preview === "image" ? () => blobUrlFor(f.blob, kind.mime) : null, [f.blob]);
  const text = useAsync(async () => (kind.preview === "text" ? (await f.blob.slice(0, 4096).text()) : null), [f.blob]);
  if (picture) return <img data-slot="image-view" className="block h-auto max-h-[30dvh] max-w-full self-start rounded-2xl" src={picture} alt={f.name} />;
  if (text.data) {
    return (
      <pre ref={lookScrolls} data-slot="text-view" className="max-h-[22dvh] overflow-auto rounded-2xl bg-(--code-bg) px-4 py-3 font-mono text-[13px] leading-[22px] whitespace-pre outline-none focus-visible:ring-[3px] focus-visible:ring-ring focus-visible:ring-inset">
        <Escaped text={text.data} />
      </pre>
    );
  }
  return null;
}

/** One of the ways a file can be saved; the ways of one file are a group, so the arrow keys move between them. */
function Way({ name, checked, onChange, note, children }: { name: string; checked: boolean; onChange: () => void; note?: ReactNode; children: ReactNode }) {
  return (
    <label className={cn(PRESS_ROW, ROW_SIDES, "flex min-h-12 cursor-pointer items-center gap-3 py-2 has-focus-visible:ring-[3px] has-focus-visible:ring-ring/50 has-focus-visible:ring-inset md:min-h-11")}>
      <Tick type="radio" name={name} checked={checked} onChange={onChange} />
      <span className="min-w-0 flex-1">
        <span className={cn(ROW_TEXT, "block truncate", checked && "font-medium")}>{children}</span>
        {note ? <span className={cn(QUIET, "block truncate")}>{note}</span> : null}
      </span>
    </label>
  );
}

function SharedOne({
  f,
  records,
  choice,
  target,
  saved,
  onChoose,
}: {
  f: SharedFile;
  records: readonly OpenInAppRecord[];
  choice: Choice;
  target: Target | null;
  /** An attempt before this one has saved it already. */
  saved: boolean;
  onChoose: (c: Choice) => void;
}) {
  const spaces = useSpaces();
  const now = useNow();
  const group = useId();
  const [all, setAll] = useState(false);
  const chosen = "replace" in choice ? choice.replace : null;
  const folder = "replace" in choice ? { ns: "", folder: "" } : choice;
  const ns = folder.ns || spaces[0]?.spaceId;
  const problem = pathProblem(joinPath(cleanFolder(folder.folder), f.name));
  const Icon = entryIcon({ kind: "file", path: f.name });
  return (
    <section data-slot="share-file" aria-label={f.name} className="flex min-w-0 flex-col gap-3">
      <div className="flex min-w-0 items-baseline gap-3">
        <Icon aria-hidden="true" strokeWidth={1.8} className="size-5 shrink-0 self-start text-muted-foreground" />
        <h2 className={cn(ROW_TEXT, "min-w-0 flex-1 font-semibold [overflow-wrap:anywhere]")}>
          <RemoteText text={f.name} />
        </h2>
        <span className={cn(QUIET, "shrink-0 tabular-nums")}>{formatBytes(f.size)}</span>
      </div>
      {saved ? (
        <p className={cn(QUIET, "flex items-center gap-2")}>
          <Check aria-hidden="true" className="size-[18px] shrink-0" />
          Saved
        </p>
      ) : (
        <>
          <Look f={f} />
          {records.length > 0 ? (
            <div role="radiogroup" aria-label="How to save it" className={ROWS}>
              {(all ? records : records.slice(0, OFFER_MAX)).map((r) => (
                <Way
                  key={`${r.namespace}:${r.path}`}
                  name={group}
                  checked={chosen === r}
                  onChange={() => onChoose({ replace: r })}
                  note={
                    <>
                      <RemoteText text={parentOf(r.path) || (spaces.find((s) => s.spaceId === r.namespace)?.name ?? "")} />
                      {DOT}you opened it in another app {relativeTime(r.openedAt, Math.max(now, r.openedAt))}
                    </>
                  }
                >
                  Replace <RemoteText text={baseName(r.path)} />
                </Way>
              ))}
              <Way name={group} checked={chosen === null} onChange={() => onChoose({ ns: "", folder: "" })}>
                Save as a new file
              </Way>
              {!all && records.length > OFFER_MAX ? (
                <button type="button" className={cn(PLAIN_BUTTON, "ml-6 self-start")} onClick={() => setAll(true)}>
                  {records.length - OFFER_MAX} more that you opened in another app
                </button>
              ) : null}
            </div>
          ) : null}
          {chosen === null ? (
            <div className="flex flex-col gap-3">
              {spaces.length > 1 ? (
                <Field label="Linked folder">
                  <Select value={ns ?? ""} onChange={(e) => onChoose({ ns: e.currentTarget.value, folder: "" })}>
                    {spaces.map((s) => (
                      <option key={s.spaceId} value={s.spaceId}>
                        {s.name}
                      </option>
                    ))}
                  </Select>
                </Field>
              ) : null}
              {ns ? <FolderField ns={ns} value={folder.folder} onChange={(v) => onChoose({ ns: folder.ns, folder: v })} error={problem ? ruleText(problem, "path") : null} /> : null}
            </div>
          ) : null}
          {target ? (
            <p className={cn(QUIET, "[overflow-wrap:anywhere]")}>
              Goes to <RemoteText className="text-foreground" text={target.path} /> {target.replaces ? "(its new version)" : "(new file)"}
            </p>
          ) : null}
        </>
      )}
    </section>
  );
}

function Frame({ children }: { children: ReactNode }) {
  return (
    <Page slot="share-screen" title="Save shared files" backHref="#/projects" className="gap-6 md:gap-7">
      {children}
    </Page>
  );
}

function Shared({ drop, records }: { drop: ShareDrop; records: readonly OpenInAppRecord[] }) {
  const linked = useSpaces()[0]?.spaceId;
  const offers = drop.files.map((f) => matchByName(f.name, [...records]));
  const [choices, setChoices] = useState<readonly Choice[]>(() => offers.map(({ match }) => (match ? { replace: match } : { ns: "", folder: "" })));
  const [saved, setSaved] = useState<ReadonlySet<number>>(new Set());
  const targets = drop.files.map((f, i) => targetOf(f, choices[i]!, linked));
  const left = drop.files.length - saved.size;
  const here = useRef(true);
  useEffect(() => {
    here.current = true;
    return () => void (here.current = false);
  }, []);

  const placeOf = (t: Target) => ({ ns: t.ns, dir: parentOf(t.path) });
  const keyOf = (t: Target) => `${t.ns}:${parentOf(t.path)}`;
  const places = new Map(targets.flatMap((t, i) => (t && !saved.has(i) ? [[keyOf(t), placeOf(t)] as const] : [])));

  // One upload for each folder. What did not get there stays on the screen, with why; what did is not sent again.
  const sending = useRef(false);
  const save = async () => {
    if (sending.current) return;
    sending.current = true;
    try {
      await send();
    } finally {
      sending.current = false;
    }
  };
  const send = async () => {
    const there = new Set(saved);
    let stopped = false;
    for (const [key, { ns, dir }] of places) {
      for (const b of uploads.get().batches) if (b.ended && b.ns === ns && b.dir === dir) dropUpload(b.id);
      const at = targets.flatMap((t, i) => (t && !saved.has(i) && keyOf(t) === key ? [i] : []));
      const items = at.map((i): UploadItem => ({ blob: drop.files[i]!.blob, path: targets[i]!.path, base: targets[i]!.base }));
      const res = await upload(ns, dir, items);
      if (!res) {
        stopped = true;
        break;
      }
      const failed = new Set(uploads.get().batches.filter((b) => b.ended && b.ns === ns && b.dir === dir).flatMap((b) => b.files.map((f) => f.path)));
      for (const i of at) {
        const t = targets[i]!;
        if (failed.has(t.path)) continue;
        there.add(i);
        if (t.replaces && res.skipped === 0) await cameBack(t.replaces);
      }
      setSaved(new Set(there));
    }
    if (stopped || there.size < drop.files.length) return;
    await discardShare(drop.id);
    // The folder the first file went to, so what was saved is in sight.
    const first = placeOf(targets[0]!);
    if (here.current) navigate(href(["files", first.ns], { path: first.dir || undefined }), true);
  };

  return (
    <>
      <p className={QUIET}>Check where {drop.files.length === 1 ? "it" : "each file"} goes. Nothing is saved until you tap Save.</p>
      {drop.files.map((f, i) => (
        <SharedOne
          key={`${f.name}-${i}`}
          f={f}
          records={offers[i]!.candidates}
          choice={choices[i]!}
          target={targets[i]!}
          saved={saved.has(i)}
          onChoose={(c) => setChoices((was) => was.map((x, n) => (n === i ? c : x)))}
        />
      ))}
      {[...places].map(([key, p]) => (
        <Uploads key={key} ns={p.ns} dir={p.dir} onAgain={save} />
      ))}
      <div className="flex flex-wrap items-center gap-2">
        <ActionButton variant="default" className="px-6 max-sm:flex-1" onClick={save} disabled={targets.some((t, i) => !t && !saved.has(i))}>
          Save {left === 1 ? "file" : `${left} files`}
        </ActionButton>
        <ActionButton
          variant="ghost"
          className="max-sm:flex-1"
          onClick={async () => {
            await discardShare(drop.id);
            navigate("#/", true);
          }}
        >
          Discard
        </ActionButton>
      </div>
    </>
  );
}

/** A share that cannot be saved. Not a dead end: the way on is Projects. */
function NoShare({ children }: { children: ReactNode }) {
  return (
    <Frame>
      {children}
      <a className={buttonClass({ variant: "outline", className: "self-start" })} href="#/projects">
        Projects
      </a>
    </Frame>
  );
}

export function ShareScreen(p: { id: string | null; error: string | null }) {
  // While it sleeps (contracts/launch.md) nothing is saved here. Until the hub has said it, what stands in for the page stays.
  const awake = useAwake("page_files");
  if (awake) return <Share {...p} />;
  return awake === false ? <NotTaken id={p.id} /> : <ShareWaiting />;
}

/** An app that was installed before can still be a place to share to. Files that came so stay until this is closed. */
function NotTaken({ id }: { id: string | null }) {
  return (
    <Frame>
      <p className={cn(QUIET, "text-foreground")}>This version of Lunafold takes no shared files. They are still in the app that they came from.</p>
      <ActionButton
        variant="outline"
        className="self-start"
        onClick={async () => {
          if (id) await discardShare(id);
          navigate("#/", true);
        }}
      >
        Close
      </ActionButton>
    </Frame>
  );
}

function Share({ id, error }: { id: string | null; error: string | null }) {
  const held = useAsync<{ drop: ShareDrop | null; records: OpenInAppRecord[] }>(async () => ({ drop: id ? await loadShare(id) : null, records: await openInApp.list() }), [id]);
  if (error) {
    return (
      <NoShare>
        <Notice tone="error" role="alert" className="flex items-start gap-2.5">
          <CircleAlert aria-hidden="true" className="mt-0.5 size-[18px] shrink-0 text-destructive" />
          <p className="min-w-0 [overflow-wrap:anywhere]">{ERRORS[error] ?? "The share could not be received."}</p>
        </Notice>
      </NoShare>
    );
  }
  if (!held.data) {
    return <Frame>{held.error ? <Failed error={held.error} onRetry={held.reload} /> : <SkeletonFiles rows={2} />}</Frame>;
  }
  if (!held.data.drop) {
    return (
      <NoShare>
        <p className={cn(QUIET, "text-foreground")}>This share has expired. Share the files again.</p>
      </NoShare>
    );
  }
  return (
    <Frame>
      <Shared key={held.data.drop.id} drop={held.data.drop} records={held.data.records} />
    </Frame>
  );
}
