import { useCallback, useEffect, useId, useRef, useState } from "react";
import { FilePen, PencilOff, RefreshCw, ShieldCheck } from "lucide-react";
import type { Base, Entry } from "../../contract.ts";
import { filesApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import type { EditorHandle } from "../../editor/codemirror.ts";
import { decodeText, editability } from "../../files/editorDoc.ts";
import { EditingLock, saveDoc, saveDocAsCopy, type OpenDoc, type SaveResult } from "../../files/editorSave.ts";
import { isProtectedAt, isProtectedPath } from "../../files/pathRules.ts";
import { baseName } from "../../files/paths.ts";
import { readContents } from "../../files/readFile.ts";
import { drafts, type Draft } from "../../files/records.ts";
import { DOT, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { toastWithUndo } from "../../state/optimistic.ts";
import { hasLeft } from "../../state/signOut.ts";
import { choose } from "../dialogs.tsx";
import { useAwake, useNow, useSpaces } from "../hooks.ts";
import { Button, reportError } from "../kit.tsx";
import { PLAIN_BUTTON, QUIET } from "../projects/look.ts";
import { Coming, SkeletonContent, useSeen } from "../projects/skeletons.tsx";
import { EditorWaiting } from "../projects/waiting.tsx";
import { atAddress, href, navigate } from "../router.ts";
import { ASK } from "../shared/Ask.tsx";
import { AnswerButton, Answers, AskWords } from "../shared/Answers.tsx";
import { COLUMN, Failed, SCREEN } from "../shared/Page.tsx";
import { COLUMN_WIDTH, ScreenHeader } from "../shell/ScreenHeader.tsx";
import { QuietLine } from "../files/parts.tsx";
import { webDeviceName } from "../files/UploadSheet.tsx";
import { useLiveEntry } from "../files/useEntry.ts";
import { WhereIs } from "../files/WhereIs.tsx";
import "../../look.css";
import { cn } from "@/lib/utils";

// The editor (files-api.md §11.2). A save is based on the ETag of what was loaded, so what another machine wrote
// meanwhile is never lost: the owner chooses, change by change. What is typed and not saved is kept in this browser as a
// draft, at once when the page goes, so leaving needs no question, and the editor opens with it the next time.
//
// While nothing is typed the text follows the file, as its page does: the agent may be writing it.

type Phase = { kind: "loading" } | { kind: "failed"; error: unknown } | { kind: "open" } | { kind: "merge"; etag: string; theirs: Entry } | { kind: "gone" };

const READ_ONLY = { too_large: "This file is too large to edit here (more than 2 MiB).", not_utf8: "This file is not UTF-8 text." } as const;

/** A draft is written so long after the last letter. */
const KEEP_AFTER_MS = 600;
/** "Saved" stands so long in the top bar. */
const SAID_MS = 2000;

/** What the hub has of the file, as this page read or saved it last. */
interface AtHub {
  text: string;
  etag: string;
  /** Its commit; 0 while it is not known. */
  version: number;
}

function Editor({ ns, path }: { ns: string; path: string }) {
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<EditorHandle | null>(null);
  const doc = useRef<OpenDoc | null>(null);
  const hub = useRef<AtHub>({ text: "", etag: "", version: 0 });
  const timer = useRef<number | undefined>(undefined);
  const [phase, setPhase] = useState<Phase>({ kind: "loading" });
  const [readOnly, setReadOnly] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState<"no" | "going" | "said">("no");
  /** The draft that the editor opened with. */
  const [draft, setDraft] = useState<Draft | null>(null);
  /** What another machine wrote while there are changes here. */
  const [newer, setNewer] = useState<Entry | null>(null);
  const [tries, setTries] = useState(0);
  const keys = useId();
  const waited = useSeen(phase.kind === "loading");
  const now = useNow();
  const spaces = useSpaces();
  const back = href(["file", ns], { path });

  const keep = useCallback(async () => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
    const d = doc.current;
    const text = editor.current?.getText();
    // Signed out in another tab, which has asked and deleted them all (ui/more/signOut.tsx).
    if (!d || text === undefined || hasLeft()) return;
    // A browser that keeps nothing (private mode) keeps no draft either.
    const kept = text === hub.current.text ? drafts.remove(ns, path) : drafts.put({ ns, path, text, baseEtag: d.etag, bom: d.meta.bom, eol: d.meta.eol, savedAt: Date.now() });
    await kept.catch(() => undefined);
  }, [ns, path]);

  useEffect(() => {
    let live = true;
    let lock: EditingLock | null = null;
    const open = async () => {
      const [{ bytes, etag }, entry, cm, language, own] = await Promise.all([
        filesApi.readFile(ns, path),
        filesApi.entry(ns, path),
        import("../../editor/codemirror.ts"),
        import("../../editor/codemirror.ts").then((m) => m.languageFor(baseName(path))),
        drafts.get(ns, path).catch(() => undefined),
      ]);
      if (!live || !host.current) return;
      const decoded = decodeText(bytes);
      const can = editability(bytes.length, decoded);
      hub.current = { text: decoded?.text ?? "", etag: etag ?? entry.etag ?? "", version: etag === null || etag === entry.etag ? entry.version : 0 };
      const { text } = hub.current;
      const mine = can.editable && own && own.text !== text ? own : null;
      doc.current = {
        ns,
        path,
        // Changes to an earlier version keep their own base, so saving them asks what to keep.
        etag: mine?.baseEtag ?? hub.current.etag,
        exec: entry.exec,
        meta: decoded ? { bom: decoded.bom, eol: decoded.eol, mixedEol: decoded.mixedEol } : { bom: false, eol: "\n", mixedEol: false },
      };
      editor.current = cm.createEditor(host.current, {
        doc: mine?.text ?? text,
        language,
        readOnly: !can.editable,
        describedBy: keys,
        onChange: (t) => {
          setDirty(t !== hub.current.text);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(() => void keep(), KEEP_AFTER_MS);
        },
      });
      setDirty(mine !== null);
      setDraft(mine);
      setReadOnly(can.editable ? null : READ_ONLY[can.reason]);
      setPhase({ kind: "open" });
      if (!can.editable) return;
      lock = new EditingLock(ns, path);
      // It only tells the others that the file is open here.
      lock.acquire().catch(() => undefined);
    };
    open().catch((error: unknown) => live && setPhase({ kind: "failed", error }));
    const keepNow = () => void (timer.current !== undefined && keep());
    const onHide = () => {
      keepNow();
      lock?.release(true);
    };
    window.addEventListener("pagehide", onHide);
    // A phone may end a page that is out of sight without a word.
    document.addEventListener("visibilitychange", keepNow);
    return () => {
      live = false;
      window.removeEventListener("pagehide", onHide);
      document.removeEventListener("visibilitychange", keepNow);
      onHide();
      editor.current?.destroy();
      editor.current = null;
    };
  }, [ns, path, tries, keep]);

  // The file as it is now. With nothing typed the text follows it; else one line says that it has changed.
  const newest = useLiveEntry(ns, path).data;
  const following = phase.kind === "open" && saving !== "going";
  useEffect(() => {
    if (!following || !newest?.etag || newest.version <= hub.current.version || newest.etag === hub.current.etag) return;
    let live = true;
    readContents({ ns, entry: newest }).then(
      (bytes) => {
        const decoded = decodeText(bytes);
        if (!live || !editor.current || !doc.current) return;
        if (!decoded || editor.current.getText() !== hub.current.text) return setNewer(newest);
        hub.current = { text: decoded.text, etag: newest.etag!, version: newest.version };
        doc.current = { ...doc.current, etag: newest.etag!, exec: newest.exec, meta: { bom: decoded.bom, eol: decoded.eol, mixedEol: decoded.mixedEol } };
        editor.current.follow(decoded.text);
      },
      // It is asked for again when it changes again, and a save finds out by itself.
      () => undefined,
    );
    return () => void (live = false);
  }, [ns, newest, following]);

  useEffect(() => {
    if (saving !== "said") return;
    const t = window.setTimeout(() => setSaving("no"), SAID_MS);
    return () => window.clearTimeout(t);
  }, [saving]);

  const settled = () => {
    editor.current?.hideMerge();
    setDraft(null);
    setNewer(null);
    setPhase({ kind: "open" });
  };

  const afterSave = async (r: SaveResult, text: string) => {
    if (r.kind === "saved") {
      doc.current = { ...doc.current!, etag: r.etag };
      hub.current = { text, etag: r.etag, version: r.version ?? hub.current.version };
      settled();
      // What was typed during the save is a change to the saved text.
      setDirty(editor.current?.getText() !== text);
      setSaving("said");
      await keep();
    } else if (r.kind === "copy") {
      window.clearTimeout(timer.current);
      timer.current = undefined;
      await drafts.remove(ns, path).catch(() => undefined);
      toast("Both are kept. Choose here which one stays.", "success");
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
    const etag = theirs.etag ?? current.etag ?? "";
    const decoded = decodeText(theirs.bytes);
    if (decoded) {
      editor.current?.showMerge(decoded.text);
      setNewer(null);
      setPhase({ kind: "merge", etag, theirs: current });
      return;
    }
    const choice = await choose("The file changed", "What is there now is not text any more.", [
      { id: "copy", label: "Keep both, choose later", kind: "primary" },
      { id: "overwrite", label: "Replace it with mine", kind: "danger" },
    ]);
    if (choice === "copy") await saveCopy();
    else if (choice === "overwrite") await save({ etag });
  };

  const run = async (how: (d: OpenDoc, text: string) => Promise<SaveResult>) => {
    const ed = editor.current;
    const d = doc.current;
    if (!ed || !d) return;
    const text = ed.getText();
    setSaving("going");
    try {
      await afterSave(await guarded(() => how(d, text)), text);
    } catch (e) {
      reportError(e);
    } finally {
      setSaving((s) => (s === "going" ? "no" : s));
    }
  };
  const save = (base?: Base) => run((d, text) => saveDoc(d, text, base));
  const saveCopy = () => run((d, text) => saveDocAsCopy(d, text, webDeviceName()));

  /** Lets go of the changes here for what the hub has. One tap on the toast has them back. */
  const letGo = (theirs: AtHub) => {
    const ed = editor.current;
    const d = doc.current;
    if (!ed || !d) return;
    const mine = ed.getText();
    ed.hideMerge();
    hub.current = theirs;
    doc.current = { ...d, etag: theirs.etag };
    ed.setText(theirs.text);
    settled();
    setDirty(false);
    void keep();
    const undo = async () => {
      if (editor.current === ed) ed.setText(mine);
      // The editor is closed: it opens with them.
      else await drafts.put({ ns, path, text: mine, baseEtag: theirs.etag, bom: d.meta.bom, eol: d.meta.eol, savedAt: Date.now() });
    };
    toastWithUndo("Your changes are gone.", undo, "info");
  };

  const canSave = phase.kind === "open" && !readOnly;
  const press = useRef<() => void>(() => undefined);
  press.current = () => void (canSave && dirty && saving !== "going" && save());
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // Chrome's autofill sends one without a key.
      if (e.key?.toLowerCase() !== "s" || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return;
      // Never the browser's own "save this page".
      e.preventDefault();
      press.current();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const state = saving === "going" ? "saving" : dirty ? "dirty" : readOnly ? "fixed" : "saved";
  const word = { saving: "Saving…", dirty: "Unsaved changes", fixed: "Read only", saved: saving === "said" ? "Saved" : "" }[state];
  const guardedPath = isProtectedAt(spaces, ns, path);
  const behind = dirty && phase.kind === "open" && newer !== null;
  const says = guardedPath || !!readOnly || phase.kind === "failed" || phase.kind === "merge" || phase.kind === "gone" || (phase.kind === "open" && draft !== null) || behind;
  return (
    <div data-slot="editor-screen" className={SCREEN}>
      <ScreenHeader
        title={<RemoteText text={baseName(path)} />}
        backHref={back}
        up
        sub={
          <span className="flex min-w-0 items-center">
            <span data-slot="editor-state" data-state={state} role="status" className={cn("shrink-0", state === "dirty" && "text-foreground")}>
              {word}
            </span>
            {word ? <span className="shrink-0 whitespace-pre">{DOT}</span> : null}
            <WhereIs ns={ns} path={path} />
          </span>
        }
      >
        {canSave || phase.kind === "loading" ? (
          // With nothing to save the button is dimmed and does nothing, but it is not disabled: a save that ends leaves the
          // focus where it was, on this button.
          <Button className="shrink-0 max-md:min-h-11" aria-disabled={saving === "going" || !dirty || undefined} onClick={() => press.current()}>
            Save
          </Button>
        ) : null}
      </ScreenHeader>
      {says ? (
        <div data-slot="editor-notices" className={cn(COLUMN, "shrink-0 gap-3 pb-3 md:gap-3 md:pb-3")}>
          {guardedPath ? <QuietLine icon={ShieldCheck}>Protected: it can make tools run code. Saving it asks for {unlockName()}.</QuietLine> : null}
          {readOnly ? <QuietLine icon={PencilOff}>{readOnly}</QuietLine> : null}
          {phase.kind === "failed" ? (
            <Failed
              error={phase.error}
              onRetry={() => {
                setPhase({ kind: "loading" });
                setTries((n) => n + 1);
              }}
            />
          ) : null}
          {phase.kind === "open" && draft ? (
            <QuietLine
              icon={FilePen}
              data-slot="draft-line"
              action={
                <button type="button" className={PLAIN_BUTTON} onClick={() => letGo(hub.current)}>
                  Drop them
                </button>
              }
            >
              These are your changes from {relativeTime(draft.savedAt, Math.max(now, draft.savedAt))}, not saved yet.
              {draft.baseEtag !== hub.current.etag ? " The file has changed since: when you save, you choose what stays." : null}
            </QuietLine>
          ) : null}
          {behind ? (
            <QuietLine icon={RefreshCw} role="status" data-slot="newer-line">
              <RemoteText text={newer.deviceName} /> changed this file {relativeTime(newer.committedAt, Math.max(now, newer.committedAt))}. When you save, you choose what stays.
            </QuietLine>
          ) : null}
          {phase.kind === "merge" ? (
            <section role="alert" data-slot="editor-merge" className={cn(ASK, "flex flex-col gap-4 rounded-(--radius-panel) p-5 @2xl/page:pl-7")}>
              <AskWords
                title={
                  <>
                    <RemoteText text={phase.theirs.deviceName} /> changed this file {relativeTime(phase.theirs.committedAt, Math.max(now, phase.theirs.committedAt))}
                  </>
                }
              >
                <p className={cn(QUIET, "mt-1.5 text-pretty")}>Their lines are marked. Keep yours or use theirs, one by one, then save.</p>
              </AskWords>
              <Answers>
                <AnswerButton look="main" onClick={() => save({ etag: phase.etag })}>
                  Save merged
                </AnswerButton>
                <AnswerButton onClick={saveCopy}>Keep both files</AnswerButton>
                <AnswerButton
                  onClick={() => {
                    const text = editor.current?.mergeOriginal() ?? null;
                    if (text !== null) letGo({ text, etag: phase.etag, version: phase.theirs.version });
                  }}
                >
                  Drop my changes
                </AnswerButton>
              </Answers>
            </section>
          ) : null}
          {phase.kind === "gone" ? (
            <section role="alert" data-slot="editor-gone" className={cn(ASK, "flex flex-col gap-4 rounded-(--radius-panel) p-5 @2xl/page:pl-7")}>
              <AskWords title="This file was deleted or moved while you edited it">
                <p className={cn(QUIET, "mt-1.5 text-pretty")}>Your text is still here.</p>
              </AskWords>
              <Answers>
                <AnswerButton look="main" onClick={() => save({ absent: true })}>
                  Save as a new file
                </AnswerButton>
              </Answers>
            </section>
          ) : null}
        </div>
      ) : null}
      <div className="relative flex min-h-0 flex-1 flex-col">
        {phase.kind === "loading" ? (
          <div className={cn(COLUMN, "absolute inset-x-0 top-0 z-10")}>
            <Coming>
              <SkeletonContent kind="editor" />
            </Coming>
          </div>
        ) : null}
        {/* 16 px text under 768 px keeps iOS from zooming into the editor when it gets the focus. */}
        <div
          data-slot="editor"
          ref={host}
          className={cn(
            "flex min-h-0 flex-1 flex-col overflow-hidden text-base leading-6 [--editor-hang:12px] md:text-[13px] md:leading-[22px] md:[--editor-hang:9px] [&_.cm-editor]:min-h-0 [&_.cm-editor]:flex-1",
            phase.kind === "failed" && "hidden",
            waited && phase.kind !== "loading" && "appear",
          )}
        />
        {/* Tab writes in the text, as in every editor: whoever has only the keyboard is told how to go on. */}
        {!readOnly && phase.kind !== "failed" ? (
          <p id={keys} data-slot="editor-keys" className={cn(COLUMN_WIDTH, "shrink-0 pt-2 pb-3 type-label text-muted-foreground max-md:sr-only")}>
            Tab indents. To leave the text, press Escape, then Tab.
          </p>
        ) : null}
      </div>
    </div>
  );
}

/** Another file is another editor: nothing of the one before it shows. */
export function EditorScreen({ ns, path }: { ns: string; path: string }) {
  // While it sleeps (contracts/launch.md) its address leads to the file. Until the hub has said it, what stands in for the editor stays.
  const awake = useAwake("page_files");
  useEffect(() => {
    if (awake === false && atAddress()) navigate(href(["file", ns], { path }), true);
  }, [awake, ns, path]);
  if (awake) return <Editor key={`${ns}:${path}`} ns={ns} path={path} />;
  return awake === false ? null : <EditorWaiting ns={ns} path={path} />;
}
