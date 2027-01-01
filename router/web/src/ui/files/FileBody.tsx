import { useState } from "react";
import { FilePen, ShieldCheck, SquareArrowOutUpRight } from "lucide-react";
import type { Entry } from "../../contract.ts";
import { unlockName } from "../../auth/unlock.ts";
import { holds } from "../../files/folder.ts";
import { isProtectedAt } from "../../files/pathRules.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { drafts } from "../../files/records.ts";
import { relativeTime } from "../../lib/format.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import type { DocRef } from "../../state/docLinks.ts";
import { useFocusKept } from "../focus.ts";
import { Leaves, useSlide } from "../home/motion.tsx";
import { useNow, useSpaces } from "../hooks.ts";
import { ActionButton } from "../kit.tsx";
import { PLAIN_BUTTON, QUIET, ROWS } from "../projects/look.ts";
import { Coming, SkeletonFile, StoodHere, useSeen } from "../projects/skeletons.tsx";
import { href } from "../router.ts";
import { Failed } from "../shared/Page.tsx";
import { BigPlace } from "./BigFile.tsx";
import { Compare } from "./Compare.tsx";
import { LockLine, useMe } from "./InUse.tsx";
import { useReplace } from "./OpenInApp.tsx";
import { QuietLine } from "./parts.tsx";
import { Preview } from "./previews.tsx";
import { copyOf, TwoVersions, type Seen } from "./TwoVersions.tsx";
import { Uploads } from "./Uploads.tsx";
import type { OpenFile } from "./useOpenFile.ts";
import { VersionBar, VersionList, Versions, type OldVersion } from "./Versions.tsx";
import { cn } from "@/lib/utils";

// Everything of an open file but its top bar: what the owner has to decide or know about it, one quiet line each, its
// versions behind one of them, and what is in it. The file's page and a document beside or over a screen show the same.

/** A file that is not there any more: what can be had back of it is in its versions. */
function Gone({ ns, path, now, onRestored }: { ns: string; path: string; now: number; onRestored: () => void }) {
  const [old, setOld] = useState<OldVersion | null>(null);
  return (
    <div data-slot="file-gone" className="flex min-w-0 flex-col gap-4">
      <p className={cn(QUIET, "text-foreground")}>This file is gone. It was deleted or moved.</p>
      <div className={ROWS}>
        <VersionList ns={ns} path={path} entry={null} shown={old?.seq ?? null} onShow={setOld} onRestored={onRestored} now={now} />
      </div>
      <VersionBar ns={ns} path={path} v={old} now={now} onBack={() => setOld(null)} onRestored={onRestored} />
      {old ? <Preview ns={ns} entry={old.entry} seq={old.seq} linkTo={() => href(["files", ns])} /> : null}
    </div>
  );
}

interface FileBodyProps {
  ns: string;
  file: OpenFile;
  /** Where a link in a document leads. */
  linkTo: (ref: DocRef) => string;
  /** Its versions are open from the start: the address asked for them. */
  versions?: boolean;
  /** The owner has chosen between two versions of it. */
  onSettled?: () => void;
}

/** First the shape of all of it. The lines come together, and where the contents are still on their way their shape stays. */
export function FileBody(props: FileBodyProps) {
  const { file } = props;
  const seen = useSeen(file.waiting);
  if (file.big) return <BigPlace ns={props.ns} line={file.big} path={file.path} />;
  if (!file.waiting) return <Known {...props} fade={seen} />;
  return (
    <Coming onAgain={file.reload}>
      <SkeletonFile path={file.path} />
    </Coming>
  );
}

function Known({ ns, file, linkTo, versions = false, onSettled, fade }: FileBodyProps & { fade: boolean }) {
  const { path, entry, copies } = file;
  const now = useNow();
  const spaces = useSpaces();
  const me = useMe();
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const [list, setList] = useState(versions);
  const [old, setOld] = useState<OldVersion | null>(null);
  // Which of its two versions shows. An address can ask for another machine's: that one is first then.
  const [asked, setSeen] = useState<Seen>("file");
  const [came, setCame] = useState(false);
  const slide = useSlide<HTMLDivElement>();
  // The lines over the contents go when their button is pressed: the focus stays with the file.
  const body = useFocusKept<HTMLDivElement>();
  if (file.asked && !came) {
    setCame(true);
    setSeen({ copy: file.asked.path });
  }
  const replace = useReplace(ns, entry, file.opened, () => {
    file.reload();
    file.recheck();
  });

  const other = typeof asked === "object" ? (copies.find((c) => c.path === asked.copy) ?? null) : null;
  // A version that was chosen or dropped since, here or on another machine, is not one to look at any more.
  const seen: Seen = copies.length === 0 || (typeof asked === "object" && !other) ? "file" : asked;
  const copy = copyOf(copies, seen);
  // Its own file is gone, and this version of it is left.
  const alone: Entry | null = file.gone ? (copies[0] ?? null) : null;
  if (!entry && !alone) {
    if (file.gone) return <Gone key={path} ns={ns} path={path} now={now} onRestored={file.reload} />;
    return <Failed error={file.error} onRetry={file.reload} />;
  }
  const settled = () => {
    setSeen("file");
    file.reload();
    onSettled?.();
  };
  const shown = old?.entry ?? other ?? alone ?? entry!;
  const lock = file.lock && holds(file.lock, now, me) ? file.lock : null;
  return (
    <div ref={body} tabIndex={-1} role="group" aria-label={escapeRemote(baseName(path))} data-slot="file-body" className="relative flex min-w-0 flex-col outline-none">
      {/* Answered, the question goes, and the file is seen to come up to its place. */}
      <Leaves show={copies.length > 0} onFocus={() => body.current?.focus({ preventScroll: true })} className={cn("pb-3", fade && "appear")}>
        <TwoVersions
          ns={ns}
          entry={entry}
          copies={copies}
          seen={seen}
          now={now}
          onSee={(what) => {
            setOld(null);
            setSeen(what);
          }}
          onSettled={settled}
        />
      </Leaves>
      {replace.field}
      <div ref={slide} className="relative flex min-w-0 flex-col gap-3">
        <div className={cn("flex min-w-0 flex-col gap-3 empty:hidden", fade && "appear")}>
          {isProtectedAt(spaces, ns, path) ? (
            <QuietLine icon={ShieldCheck} data-slot="protected-line">
              Protected: it can make tools run code. Changing it asks for {unlockName()}.
            </QuietLine>
          ) : null}
          {lock ? <LockLine ns={ns} lock={lock} now={now} onReleased={file.reload} /> : null}
          {file.draft && entry ? (
            <QuietLine
              icon={FilePen}
              data-slot="draft-line"
              action={
                <>
                  {awake ? (
                    <a className={PLAIN_BUTTON} href={href(["edit", ns], { path })}>
                      Go on
                    </a>
                  ) : (
                    // They are nowhere but in this browser, and nothing here goes on with them: out of it they are safe.
                    <ActionButton className={PLAIN_BUTTON} onClick={() => navigator.clipboard.writeText(file.draft!.text).then(() => toast("Copied.", "success"))}>
                      Copy them
                    </ActionButton>
                  )}
                  <ActionButton className={cn(PLAIN_BUTTON, "text-muted-foreground")} onClick={() => drafts.remove(ns, path).then(file.recheck)}>
                    Drop them
                  </ActionButton>
                </>
              }
            >
              You have changes here that are not saved, from {relativeTime(file.draft.savedAt, Math.max(now, file.draft.savedAt))}.
            </QuietLine>
          ) : null}
          {file.opened && entry && awake ? (
            <QuietLine
              icon={SquareArrowOutUpRight}
              data-slot="opened-line"
              action={
                <button type="button" className={PLAIN_BUTTON} onClick={replace.choose}>
                  Replace it
                </button>
              }
            >
              You opened it in another app {relativeTime(file.opened.openedAt, Math.max(now, file.opened.openedAt))}. Put its new version here when you are done.
            </QuietLine>
          ) : null}
          <Uploads ns={ns} dir={parentOf(path)} path={path} />
          {file.error ? <Failed error={file.error} onRetry={file.reload} /> : null}
          {entry ? (
            <Versions
              ns={ns}
              path={path}
              entry={entry}
              open={list}
              onOpen={(open) => {
                setList(open);
                if (!open) setOld(null);
              }}
              shown={old?.seq ?? null}
              onShow={(v) => {
                setSeen("file");
                setOld(v);
              }}
              onRestored={file.reload}
              now={now}
            />
          ) : null}
        </div>
        {/* Beside the contents and not among the lines: it stays in view as long as they do. */}
        <VersionBar ns={ns} path={path} v={old} now={now} onBack={() => setOld(null)} onRestored={file.reload} />
        <div data-slot="file-preview" className="min-w-0 pt-1">
          <StoodHere.Provider value={fade}>
            {seen === "both" && entry && copy && !old ? <Compare ns={ns} entry={entry} copy={copy} /> : <Preview ns={ns} entry={shown} seq={old?.seq} linkTo={linkTo} />}
          </StoodHere.Provider>
        </div>
      </div>
    </div>
  );
}
