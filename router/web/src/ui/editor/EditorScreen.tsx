import { useEffect, useRef, useState } from "react";
import type { Entry } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import type { EditorHandle } from "../../editor/codemirror.ts";
import { decodeText, editability } from "../../files/editorDoc.ts";
import { EditingLock, saveDoc, saveDocAsCopy, type OpenDoc, type SaveResult } from "../../files/editorSave.ts";
import { isProtectedAt, isProtectedPath } from "../../files/pathRules.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { drafts } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { choose, confirm } from "../dialogs.tsx";
import { ActionButton, Button, Notice, reportError, Spinner } from "../kit.tsx";
import { useSpaces } from "../hooks.ts";
import { href, navigate } from "../router.ts";
import { Problem, ProtectedNote, ROW_BUTTON, Screen } from "../files/parts.tsx";
import { webDeviceName } from "../files/UploadSheet.tsx";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { cn } from "@/lib/utils";

// The in-browser editor (files-api.md §11.2): base = ETag of the loaded content, informational editing lock, drafts in
// IndexedDB, 409 → merge (unified view) / overwrite / conflict copy, `current: null` → save as a new file.
//
// The screen is the top bar with the file's state and its two buttons, what the owner has to know or decide in
// notices under it, and the editor in all the room that is left, at every width.

type Phase =
  | { kind: "loading" }
  | { kind: "failed"; error: unknown }
  | { kind: "ready"; readOnly: string | null }
  | { kind: "merge"; theirsEtag: string; theirs: Entry }
  | { kind: "gone" };

const READ_ONLY_TEXT = { too_large: "This file is too large to edit here (more than 2 MiB).", not_utf8: "This file is not UTF-8 text." } as const;

const NOTICE_ROW = "flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between";
const NOTICE_ACTIONS = "flex shrink-0 flex-wrap gap-2";
/** The dot before the file's state in the top bar: gold while there is something to save. */
const STATE_DOT = { dirty: "bg-amber-500 dark:bg-brand-gold", saved: "bg-emerald-600 dark:bg-emerald-400", fixed: "bg-muted-foreground/60" };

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

  const readOnly = phase.kind === "ready" ? phase.readOnly : null;
  const state = dirty ? "dirty" : readOnly ? "fixed" : "saved";
  const where = [spaces.find((s) => s.spaceId === ns)?.name ?? "", parentOf(path)].filter(Boolean).join("/");
  const protectedPath = isProtectedAt(spaces, ns, path);
  const notices = protectedPath || !!readOnly || phase.kind === "failed" || phase.kind === "merge" || phase.kind === "gone";
  return (
    <Screen slot="editor-screen">
      <ScreenHeader
        title={<RemoteText text={baseName(path)} />}
        sub={
          <>
            <span data-slot="editor-state" data-state={state} className="flex shrink-0 items-center gap-1.5">
              <span aria-hidden="true" className={cn("size-1.5 rounded-full", STATE_DOT[state])} />
              {dirty ? "unsaved changes" : readOnly ? "read only" : "saved"}
            </span>
            {where ? (
              <span className="min-w-0 truncate">
                {"· "}
                <RemoteText text={where} />
              </span>
            ) : null}
          </>
        }
      >
        <Button variant="outline" size="sm" className={cn(ROW_BUTTON, "shrink-0")} onClick={() => void leave()}>
          Close
        </Button>
        {phase.kind === "ready" && !phase.readOnly ? (
          // With nothing to save the button is dimmed and does nothing, but it is not disabled: a save that ends
          // leaves the focus where it was, on this button.
          <Button size="sm" className={cn(ROW_BUTTON, "shrink-0")} busy={saving} aria-disabled={saving || !dirty || undefined} onClick={() => dirty && void save()}>
            {saving ? <Spinner label="Saving" /> : null}
            Save
          </Button>
        ) : null}
      </ScreenHeader>
      {notices ? (
        <div data-slot="editor-notices" className="flex shrink-0 flex-col gap-2 border-b px-3 py-3 pr-[calc(env(safe-area-inset-right)+0.75rem)] pl-[calc(env(safe-area-inset-left)+0.75rem)] md:px-4">
          {protectedPath ? <ProtectedNote>This file can change how tools or the agent behave. Saving asks for your passkey.</ProtectedNote> : null}
          {readOnly ? <Notice tone="warn">{readOnly}</Notice> : null}
          {phase.kind === "failed" ? <Problem error={describeError(phase.error)} /> : null}
          {phase.kind === "merge" ? (
            <Notice tone="warn" role="alert" className={NOTICE_ROW}>
              <div className="min-w-0">
                <strong className="font-semibold">
                  <RemoteText text={phase.theirs.deviceName} /> changed this file {relativeTime(phase.theirs.committedAt)}.
                </strong>{" "}
                Their text is marked; keep or reject each change, then save.
              </div>
              <div className={NOTICE_ACTIONS}>
                <ActionButton variant="default" size="sm" className={ROW_BUTTON} onClick={() => save({ etag: phase.theirsEtag })}>
                  Save merged
                </ActionButton>
                <ActionButton variant="outline" size="sm" className={cn(ROW_BUTTON, "bg-background/60")} onClick={saveCopy}>
                  Save mine as a copy
                </ActionButton>
                <ActionButton variant="danger" size="sm" className={cn(ROW_BUTTON, "bg-background/60")} onClick={() => takeTheirs(phase)}>
                  Discard mine
                </ActionButton>
              </div>
            </Notice>
          ) : null}
          {phase.kind === "gone" ? (
            <Notice tone="warn" role="alert" className={NOTICE_ROW}>
              <div className="min-w-0">This file was deleted or moved while you edited it.</div>
              <div className={NOTICE_ACTIONS}>
                <ActionButton variant="default" size="sm" className={ROW_BUTTON} onClick={() => save({ absent: true })}>
                  Save as a new file
                </ActionButton>
                <ActionButton variant="outline" size="sm" className={cn(ROW_BUTTON, "bg-background/60")} onClick={saveCopy}>
                  Save as a conflict copy
                </ActionButton>
              </div>
            </Notice>
          ) : null}
        </div>
      ) : null}
      <div className="relative flex min-h-0 flex-1 flex-col">
        {phase.kind === "loading" ? (
          <div className="absolute inset-0 z-10 grid place-items-center">
            <Spinner label="Opening" />
          </div>
        ) : null}
        {/* 16 px text under 768 px keeps iOS from zooming into the editor when it gets the focus. */}
        <div data-slot="editor" ref={host} className="flex min-h-0 flex-1 flex-col overflow-hidden text-base md:text-sm [&_.cm-editor]:min-h-0 [&_.cm-editor]:flex-1" />
      </div>
    </Screen>
  );
}
