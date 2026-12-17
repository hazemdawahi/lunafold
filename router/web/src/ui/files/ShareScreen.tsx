import { useEffect, useState } from "preact/hooks";
import type { Base } from "../../contract.ts";
import { blobUrlFor } from "../../files/blobPolicy.ts";
import { fileKind } from "../../files/fileTypes.ts";
import { joinPath, pathProblem } from "../../files/paths.ts";
import { matchByName, openInApp, type OpenInAppRecord } from "../../files/records.ts";
import { discardShare, loadShare, type ShareDrop, type SharedFile } from "../../files/share.ts";
import { formatBytes } from "../../lib/format.ts";
import { RemoteText, Escaped } from "../../render/remoteText.tsx";
import { ActionButton, Empty, Spinner, TopBar, useAsync } from "../kit.tsx";
import { useObjectUrl, useSpaces } from "../hooks.ts";
import { navigate } from "../router.ts";
import { useUploader } from "./UploadSheet.tsx";

// Web Share Target (files-api.md §11.4, SEC-20): nothing is committed without the explicit confirmation below.

const ERRORS: Record<string, string> = {
  no_service_worker: "The app was not ready to receive files. Open Lunafold once, then share again.",
  too_many_files: "Too many files at once (at most 20).",
  too_large: "The files are too large to share (at most 100 MB together).",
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
  if (imgUrl) return <img class="viewer-img" src={imgUrl} alt={f.name} style={{ maxHeight: "30dvh" }} />;
  if (text.data) return <div class="text-view" style={{ maxHeight: "30dvh" }}>{<Escaped text={text.data} />}</div>;
  return null;
}

function FileTarget({ f, records, value, onChange }: { f: SharedFile; records: OpenInAppRecord[]; value: Target | null; onChange(t: Target | null): void }) {
  const spaces = useSpaces();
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
    <section class="card">
      <h2>
        <RemoteText text={f.name} /> <span class="muted small-text">{formatBytes(f.size)}</span>
      </h2>
      <Preview f={f} />
      {candidates.length ? (
        <label class="check">
          <input type="radio" checked={mode === "record"} onChange={() => setMode("record")} /> Replace a file I opened in another app
        </label>
      ) : null}
      {mode === "record" && candidates.length ? (
        <select value={recordKey} onChange={(e) => setRecordKey(e.currentTarget.value)} aria-label="Which file">
          <option value="">Choose…</option>
          {candidates.map((c) => (
            <option key={`${c.namespace}:${c.path}`} value={`${c.namespace}:${c.path}`}>
              {c.path}
            </option>
          ))}
        </select>
      ) : null}
      <label class="check">
        <input type="radio" checked={mode === "folder"} onChange={() => setMode("folder")} /> Save as a new file
      </label>
      {mode === "folder" ? (
        <>
          {spaces.length > 1 ? (
            <select value={ns} onChange={(e) => setNs(e.currentTarget.value)} aria-label="Space">
              {spaces.map((s) => (
                <option key={s.spaceId} value={s.spaceId}>
                  {s.name}
                </option>
              ))}
            </select>
          ) : null}
          <input value={dir} onInput={(e) => setDir(e.currentTarget.value)} placeholder="Folder (space root)" aria-label="Folder" style={{ marginTop: "8px" }} />
        </>
      ) : null}
      {value ? (
        <p class="small-text">
          Target: <RemoteText text={value.path} /> {value.record ? `(based on version ${value.record.version})` : "(new file)"}
        </p>
      ) : (
        <p class="small-text muted">Choose where to save it.</p>
      )}
    </section>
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
    return (
      <div class="screen">
        <TopBar backHref="#/" title="Save shared files" />
        <div class="content">
          <div class="banner error">{ERRORS[error] ?? "The share could not be received."}</div>
        </div>
      </div>
    );
  }
  if (drop.loading && !drop.data) return <Empty>{<Spinner />}</Empty>;
  const d = drop.data?.drop ?? null;
  if (!d) {
    return (
      <div class="screen">
        <TopBar backHref="#/" title="Save shared files" />
        <div class="content">
          <Empty>This share has expired. Share the files again.</Empty>
        </div>
      </div>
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
    <div class="screen">
      <TopBar backHref="#/" title="Save shared files" />
      <div class="content">
        <p class="small-text muted" style={{ marginTop: 0 }}>
          Check each file and where it goes. Nothing is saved until you tap Save.
        </p>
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
        {!sameSpace ? <div class="banner">Save files of one space at a time.</div> : null}
        <div class="row-actions">
          <ActionButton class="btn primary" onClick={save} disabled={!allChosen || !sameSpace || uploader.busy}>
            Save {d.files.length === 1 ? "file" : `${d.files.length} files`}
          </ActionButton>
          <ActionButton
            class="btn"
            onClick={async () => {
              await discardShare(d.id);
              navigate("#/", true);
            }}
          >
            Discard
          </ActionButton>
        </div>
      </div>
      {uploader.sheet}
    </div>
  );
}
