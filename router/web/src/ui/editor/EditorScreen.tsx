import { useEffect, useRef, useState } from "preact/hooks";
import type { Entry } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import type { EditorHandle } from "../../editor/codemirror.ts";
import { decodeText, editability } from "../../files/editorDoc.ts";
import { EditingLock, saveDoc, saveDocAsCopy, type OpenDoc, type SaveResult } from "../../files/editorSave.ts";
import { isProtectedAt, isProtectedPath } from "../../files/pathRules.ts";
import { baseName } from "../../files/paths.ts";
import { drafts } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { choose, confirm } from "../dialogs.tsx";
import { ActionButton, ErrorBanner, Pill, reportError, Spinner, TopBar } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";
import { href, navigate } from "../router.ts";
import { webDeviceName } from "../files/UploadSheet.tsx";

// The in-browser editor (files-api.md §11.2): base = ETag of the loaded content, informational editing lock, drafts in
// IndexedDB, 409 → merge (unified view) / overwrite / conflict copy, `current: null` → save as a new file.

type Phase =
  | { kind: "loading" }
  | { kind: "failed"; error: unknown }
  | { kind: "ready"; readOnly: string | null }
  | { kind: "merge"; theirsEtag: string; theirs: Entry }
  | { kind: "gone" };

const READ_ONLY_TEXT = { too_large: "This file is too large to edit here (more than 2 MiB).", not_utf8: "This file is not UTF-8 text." } as const;

export function EditorScreen({ ns, path }: { ns: string; path: string }) {
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<EditorHandle | null>(null);
  const doc = useRef<OpenDoc | null>(null);
  const saved = useRef("");
  const lock = useRef<EditingLock | null>(null);
  const draftTimer = useRef<number | undefined>(undefined);
  const [phase, setPhase] = useState<Phase>({ kind: "loading" });
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const spaces = useSpaces();
  const back = href(["file", ns], { path });

  useEffect(() => {
    let live = true;
    const open = async () => {
      const [{ bytes, etag }, entry, cm] = await Promise.all([filesApi.readFile(ns, path), filesApi.entry(ns, path), import("../../editor/codemirror.ts")]);
      const decoded = decodeText(bytes);
      const ed = editability(bytes.length, decoded);
      const text = decoded?.text ?? "";
      doc.current = {
        ns,
        path,
        etag: etag ?? entry.etag ?? "",
        exec: entry.exec,
        meta: decoded ? { bom: decoded.bom, eol: decoded.eol, mixedEol: decoded.mixedEol } : { bom: false, eol: "\n", mixedEol: false },
      };
      saved.current = text;
      let start = text;
      const draft = ed.editable ? await drafts.get(ns, path) : undefined;
      if (draft && draft.text !== text) {
        const sameBase = draft.baseEtag === doc.current.etag;
        const restore = await confirm(
          "Restore unsaved changes?",
          sameBase
            ? `You left unsaved changes ${relativeTime(draft.savedAt)}.`
            : `You left unsaved changes ${relativeTime(draft.savedAt)}, but the file changed since. Saving them will ask what to keep.`,
          "Restore",
        );
        if (restore) {
          start = draft.text;
          // A draft of an older version keeps its own base, so saving it runs into the conflict flow.
          if (!sameBase) doc.current = { ...doc.current, etag: draft.baseEtag };
        } else await drafts.remove(ns, path);
      }
      if (!live || !host.current) return;
      const language = await cm.languageFor(baseName(path));
      editor.current = cm.createEditor(host.current, {
        doc: start,
        language,
        readOnly: !ed.editable,
        onChange: (t) => {
          setDirty(t !== saved.current);
          window.clearTimeout(draftTimer.current);
          draftTimer.current = window.setTimeout(() => {
            const d = doc.current;
            if (!d) return;
            if (t === saved.current) void drafts.remove(ns, path);
            else void drafts.put({ ns, path, text: t, baseEtag: d.etag, bom: d.meta.bom, eol: d.meta.eol, savedAt: Date.now() });
          }, 600);
        },
      });
      setDirty(start !== text);
      setPhase({ kind: "ready", readOnly: ed.editable ? null : READ_ONLY_TEXT[ed.reason] });
      if (ed.editable) {
        lock.current = new EditingLock(ns, path);
        await lock.current.acquire();
      }
    };
    open().catch((error: unknown) => live && setPhase({ kind: "failed", error }));
    const onHide = () => lock.current?.release(true);
    window.addEventListener("pagehide", onHide);
    return () => {
      live = false;
      window.removeEventListener("pagehide", onHide);
      window.clearTimeout(draftTimer.current);
      lock.current?.release(true);
      lock.current = null;
      editor.current?.destroy();
      editor.current = null;
    };
  }, [ns, path]);

  const afterSave = async (r: SaveResult, text: string) => {
    if (r.kind === "saved") {
      doc.current = { ...doc.current!, etag: r.etag };
      saved.current = text;
      setDirty(editor.current?.getText() !== text);
      await drafts.remove(ns, path);
      editor.current?.hideMerge();
      setPhase({ kind: "ready", readOnly: null });
      toast("Saved.", "success");
    } else if (r.kind === "copy") {
      await drafts.remove(ns, path);
      toast("Saved as a conflict copy.", "success");
      navigate(href(["file", ns], { path: r.path }), true);
    } else if (r.current === null) {
      setPhase({ kind: "gone" });
    } else {
      await enterMerge(r.current);
    }
  };

  const guarded = async <T,>(fn: () => Promise<T>) => ((await isProtectedPath(ns, path)) ? withStepUp(fn, { reason: "Save a protected file" }) : fn());

  const enterMerge = async (current: Entry) => {
    const theirs = await filesApi.readFile(ns, path);
    const decoded = decodeText(theirs.bytes);
    if (!decoded) {
      const choice = await choose("The file changed", "The current version is not text anymore.", [
        { id: "copy", label: "Save mine as a conflict copy", kind: "primary" },
        { id: "overwrite", label: "Replace it with mine", kind: "danger" },
      ]);
      const text = editor.current!.getText();
      if (choice === "copy") await afterSave(await guarded(() => saveDocAsCopy(doc.current!, text, webDeviceName())), text);
      else if (choice === "overwrite") await afterSave(await guarded(() => saveDoc(doc.current!, text, { etag: theirs.etag ?? current.etag! })), text);
      return;
    }
    editor.current?.showMerge(decoded.text);
    setPhase({ kind: "merge", theirsEtag: theirs.etag ?? current.etag ?? "", theirs: current });
  };

  const save = async (base?: { etag: string } | { absent: true }) => {
    const ed = editor.current;
    const d = doc.current;
    if (!ed || !d) return;
    const text = ed.getText();
    setSaving(true);
    try {
      await afterSave(await guarded(() => saveDoc(d, text, base)), text);
    } catch (e) {
      reportError(e);
    } finally {
      setSaving(false);
    }
  };

  const saveCopy = async () => {
    const ed = editor.current;
    if (!ed || !doc.current) return;
    const text = ed.getText();
    await afterSave(await guarded(() => saveDocAsCopy(doc.current!, text, webDeviceName())), text);
  };

  const takeTheirs = async (p: Extract<Phase, { kind: "merge" }>) => {
    const original = editor.current?.mergeOriginal() ?? null;
    if (original === null) return;
    editor.current!.hideMerge();
    editor.current!.setText(original);
    doc.current = { ...doc.current!, etag: p.theirsEtag };
    saved.current = original;
    setDirty(false);
    await drafts.remove(ns, path);
    setPhase({ kind: "ready", readOnly: null });
  };

  const leave = async () => {
    if (dirty && !(await confirm("Leave the editor?", "Your changes stay as a draft on this device until you save them.", "Leave"))) return;
    navigate(back);
  };

  return (
    <div class="screen">
      <TopBar
        title={<RemoteText text={baseName(path)} />}
        sub={dirty ? "unsaved changes" : phase.kind === "ready" && phase.readOnly ? "read only" : "saved"}
        right={
          <>
            <button class="btn small" onClick={() => void leave()}>
              Close
            </button>
            {phase.kind === "ready" && !phase.readOnly ? (
              <button class="btn small primary" disabled={!dirty || saving} onClick={() => void save()}>
                {saving ? <Spinner label="Saving" /> : null}
                Save
              </button>
            ) : null}
          </>
        }
      />
      {isProtectedAt(spaces, ns, path) ? (
        <div class="banner info" style={{ margin: "8px 12px 0" }}>
          <Pill kind="accent">protected</Pill> This file can change how tools or the agent behave. Saving asks for your passkey.
        </div>
      ) : null}
      {phase.kind === "ready" && phase.readOnly ? <div class="banner" style={{ margin: "8px 12px 0" }}>{phase.readOnly}</div> : null}
      {phase.kind === "failed" ? (
        <div class="content">
          <ErrorBanner error={describeError(phase.error)} />
        </div>
      ) : null}
      {phase.kind === "merge" ? (
        <div class="banner" role="alert" style={{ margin: "8px 12px 0" }}>
          <strong>
            <RemoteText text={phase.theirs.deviceName} /> changed this file {relativeTime(phase.theirs.committedAt)}.
          </strong>{" "}
          Their text is marked; keep or reject each change, then save.
          <div class="actions">
            <ActionButton class="btn small primary" onClick={() => save({ etag: phase.theirsEtag })}>
              Save merged
            </ActionButton>
            <ActionButton class="btn small" onClick={saveCopy}>
              Save mine as a copy
            </ActionButton>
            <ActionButton class="btn small danger" onClick={() => takeTheirs(phase)}>
              Discard mine
            </ActionButton>
          </div>
        </div>
      ) : null}
      {phase.kind === "gone" ? (
        <div class="banner" role="alert" style={{ margin: "8px 12px 0" }}>
          This file was deleted or moved while you edited it.
          <div class="actions">
            <ActionButton class="btn small primary" onClick={() => save({ absent: true })}>
              Save as a new file
            </ActionButton>
            <ActionButton class="btn small" onClick={saveCopy}>
              Save as a conflict copy
            </ActionButton>
          </div>
        </div>
      ) : null}
      {phase.kind === "loading" ? (
        <div class="empty">
          <Spinner label="Opening" />
        </div>
      ) : null}
      <div class="editor-wrap" ref={host} />
    </div>
  );
}
