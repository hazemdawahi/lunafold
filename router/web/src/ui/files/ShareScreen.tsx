import { useEffect, useId, useState, type ReactNode } from "react";
import { CircleAlert } from "lucide-react";
import type { Base } from "../../contract.ts";
import { blobUrlFor } from "../../files/blobPolicy.ts";
import { fileKind } from "../../files/fileTypes.ts";
import { joinPath, pathProblem } from "../../files/paths.ts";
import { matchByName, openInApp, type OpenInAppRecord } from "../../files/records.ts";
import { discardShare, loadShare, type ShareDrop, type SharedFile } from "../../files/share.ts";
import { formatBytes } from "../../lib/format.ts";
import { RemoteText, Escaped } from "../../render/remoteText.tsx";
import { ActionButton, buttonClass, Input, Notice, Select, Spinner, useAsync } from "../kit.tsx";
import { useObjectUrl, useSpaces } from "../hooks.ts";
import { navigate } from "../router.ts";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Body, Hint, Screen } from "./parts.tsx";
import { useUploader } from "./UploadSheet.tsx";

// Web Share Target (files-api.md §11.4, SEC-20): nothing is committed without the explicit confirmation below.

const ERRORS: Record<string, string> = {
  no_service_worker: "The app was not ready to receive files. Open Lunafold once, then share again.",
  too_many_files: "Too many files at once (at most 20).",
  // A no-break space: the number stays with its unit on a phone.
  too_large: "The files are too large to share (at most 100 MB together).",
  no_files: "Nothing to save: the share had no files.",
  bad_request: "The share could not be read.",
};

interface Target {
  ns: string;
  path: string;
  base: Base;
  record: OpenInAppRecord | null;
}

function Preview({ f }: { f: SharedFile }) {
  const kind = fileKind(f.name);
  const imgUrl = useObjectUrl(kind.preview === "image" ? () => blobUrlFor(f.blob, kind.mime) : null, [f.blob]);
  const text = useAsync(async () => (kind.preview === "text" ? (await f.blob.slice(0, 4096).text()) : null), [f.blob]);
  if (imgUrl) return <img data-slot="image-view" className="mx-auto block h-auto max-h-[30dvh] max-w-full rounded-xl border" src={imgUrl} alt={f.name} />;
  if (text.data) {
    return (
      <pre data-slot="text-view" className="max-h-[30dvh] overflow-auto rounded-xl border bg-muted/50 px-3.5 py-3 font-mono text-[13px] leading-[1.6] whitespace-pre">
        <Escaped text={text.data} />
      </pre>
    );
  }
  return null;
}

/** One of the ways a file can be saved; the ways of one file are a group, so the arrow keys move between them. */
function Way({ name, checked, onChange, children }: { name: string; checked: boolean; onChange(): void; children: ReactNode }) {
  return (
    <label className="flex min-h-11 items-center gap-3 text-[15px] leading-5 sm:min-h-10 sm:text-sm">
      <input type="radio" name={name} checked={checked} onChange={onChange} className="size-5 shrink-0 rounded-full accent-primary outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50" />
      <span className="min-w-0">{children}</span>
    </label>
  );
}

function FileTarget({ f, records, value, onChange }: { f: SharedFile; records: OpenInAppRecord[]; value: Target | null; onChange(t: Target | null): void }) {
  const spaces = useSpaces();
  const group = useId();
  const { match, candidates } = matchByName(f.name, records);
  const [mode, setMode] = useState<"record" | "folder">(match ? "record" : "folder");
  const [recordKey, setRecordKey] = useState(match ? `${match.namespace}:${match.path}` : "");
  const [ns, setNs] = useState(spaces[0]?.spaceId ?? "");
  const [dir, setDir] = useState("");
  // The spaces may arrive after this mounts (a cold start from the share sheet): default to the first one then.
  useEffect(() => {
    if (!ns && spaces[0]) setNs(spaces[0].spaceId);
  }, [ns, spaces]);

  useEffect(() => {
    if (mode === "record") {
      const r = candidates.find((c) => `${c.namespace}:${c.path}` === recordKey) ?? null;
      onChange(r ? { ns: r.namespace, path: r.path, base: { version: r.version }, record: r } : null);
    } else {
      const path = joinPath(dir.trim().replace(/^\/+|\/+$/g, ""), f.name);
      onChange(ns && !pathProblem(path) ? { ns, path, base: { absent: true }, record: null } : null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, recordKey, ns, dir]);

  return (
    <section data-slot="share-file" className="flex flex-col gap-3 rounded-2xl border bg-card p-4 shadow-xs dark:shadow-none">
      <h2 className="flex flex-wrap items-baseline gap-x-2 text-[15px] leading-5 font-semibold [overflow-wrap:anywhere]">
        <RemoteText text={f.name} /> <span className="text-[13px] font-normal text-muted-foreground">{formatBytes(f.size)}</span>
      </h2>
      <Preview f={f} />
      <div role="radiogroup" aria-label="How to save it" className="flex flex-col gap-1">
        {candidates.length ? (
          <Way name={group} checked={mode === "record"} onChange={() => setMode("record")}>
            Replace a file I opened in another app
          </Way>
        ) : null}
        {mode === "record" && candidates.length ? (
          <div className="pb-1 pl-8">
            <Select value={recordKey} onChange={(e) => setRecordKey(e.currentTarget.value)} aria-label="Which file">
              <option value="">Choose…</option>
              {candidates.map((c) => (
                <option key={`${c.namespace}:${c.path}`} value={`${c.namespace}:${c.path}`}>
                  {c.path}
                </option>
              ))}
            </Select>
          </div>
        ) : null}
        <Way name={group} checked={mode === "folder"} onChange={() => setMode("folder")}>
          Save as a new file
        </Way>
        {mode === "folder" ? (
          <div className="flex flex-col gap-2 pl-8 @md/body:flex-row">
            {spaces.length > 1 ? (
              <div className="@md/body:w-44 @md/body:shrink-0">
                <Select value={ns} onChange={(e) => setNs(e.currentTarget.value)} aria-label="Space">
                  {spaces.map((s) => (
                    <option key={s.spaceId} value={s.spaceId}>
                      {s.name}
                    </option>
                  ))}
                </Select>
              </div>
            ) : null}
            <Input value={dir} onChange={(e) => setDir(e.currentTarget.value)} placeholder="Folder (space root)" aria-label="Folder" autoCapitalize="off" autoCorrect="off" spellCheck={false} className="min-w-0 @md/body:flex-1" />
          </div>
        ) : null}
      </div>
      {value ? (
        <p className="text-[13px] leading-5 [overflow-wrap:anywhere]">
          Target: <RemoteText text={value.path} /> <span className="text-muted-foreground">{value.record ? `(based on version ${value.record.version})` : "(new file)"}</span>
        </p>
      ) : (
        <p className="text-[13px] leading-5 text-muted-foreground">Choose where to save it.</p>
      )}
    </section>
  );
}

function Frame({ children }: { children: ReactNode }) {
  return (
    <Screen slot="share-screen">
      <ScreenHeader backHref="#/" title="Save shared files" />
      {/* A form's width, starting at the left as the other screens do. */}
      <Body className="max-w-3xl md:mx-0">{children}</Body>
    </Screen>
  );
}

export function ShareScreen({ id, error }: { id: string | null; error: string | null }) {
  const drop = useAsync<{ drop: ShareDrop | null; records: OpenInAppRecord[] }>(
    async () => ({ drop: id ? await loadShare(id) : null, records: await openInApp.list() }),
    [id],
  );
  const [targets, setTargets] = useState<Array<Target | null>>([]);
  const firstNs = targets.find((t) => t)?.ns ?? "";
  const uploader = useUploader(firstNs, () => undefined);

  if (error) {
    // Not a dead end: the way on is the Files place.
    return (
      <Frame>
        <Notice tone="error" role="alert" className="flex items-start gap-2.5">
          <CircleAlert aria-hidden="true" className="mt-0.5 size-[18px] shrink-0 text-destructive" />
          <p className="min-w-0 [overflow-wrap:anywhere]">{ERRORS[error] ?? "The share could not be received."}</p>
        </Notice>
        <a className={buttonClass({ variant: "outline", className: "self-start" })} href="#/files">
          Back to Files
        </a>
      </Frame>
    );
  }
  if (drop.loading && !drop.data) {
    return (
      <Frame>
        <Hint>
          <Spinner />
        </Hint>
      </Frame>
    );
  }
  const d = drop.data?.drop ?? null;
  if (!d) {
    return (
      <Frame>
        <Hint>This share has expired. Share the files again.</Hint>
      </Frame>
    );
  }
  const allChosen = d.files.every((_, i) => targets[i]);
  const sameSpace = new Set(targets.filter(Boolean).map((t) => t!.ns)).size <= 1;

  const save = async () => {
    const items = d.files.map((f, i) => ({ blob: f.blob, path: targets[i]!.path, base: targets[i]!.base }));
    const res = await uploader.start(items);
    if (!res || res.failed > 0) return; // keep the share so the owner can try again
    for (const t of targets) if (t?.record) await openInApp.remove(t.record.namespace, t.record.path);
    await discardShare(d.id);
    navigate("#/files", true);
  };

  return (
    <Frame>
      <p className="px-1 text-sm leading-6 text-muted-foreground">Check each file and where it goes. Nothing is saved until you tap Save.</p>
      {d.files.map((f, i) => (
        <FileTarget
          key={`${f.name}-${i}`}
          f={f}
          records={drop.data!.records}
          value={targets[i] ?? null}
          onChange={(t) =>
            setTargets((prev) => {
              const next = [...prev];
              next[i] = t;
              return next;
            })
          }
        />
      ))}
      {!sameSpace ? (
        <Notice tone="warn" role="status">
          Save files of one space at a time.
        </Notice>
      ) : null}
      <div className="flex flex-wrap gap-2">
        <ActionButton variant="default" onClick={save} disabled={!allChosen || !sameSpace || uploader.busy}>
          Save {d.files.length === 1 ? "file" : `${d.files.length} files`}
        </ActionButton>
        <ActionButton
          variant="outline"
          onClick={async () => {
            await discardShare(d.id);
            navigate("#/", true);
          }}
        >
          Discard
        </ActionButton>
      </div>
      {uploader.sheet}
    </Frame>
  );
}
