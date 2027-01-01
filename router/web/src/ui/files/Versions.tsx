import { useEffect, useId, useRef } from "react";
import { ChevronDown, Download, History as HistoryIcon, RotateCcw } from "lucide-react";
import type { Entry, HistoryPage, HistoryVersion } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { filesApi } from "../../api/routes.ts";
import { triggerDownload } from "../../files/download.ts";
import { dayAndTime, inSentence, versionNote, versionOp } from "../../files/fileWords.ts";
import { baseName } from "../../files/paths.ts";
import { restoreVersion } from "../../files/versions.ts";
import { DOT, formatBytes } from "../../lib/format.ts";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { useKept } from "../../state/kept.ts";
import { commandWord } from "../../state/listCommands.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useFocusKept } from "../focus.ts";
import { ActionButton, Button } from "../kit.tsx";
import { PLAIN_BUTTON, QUIET, ROW_SIDES, ROWS } from "../projects/look.ts";
import { Arriving, SkeletonFiles } from "../projects/skeletons.tsx";
import { href } from "../router.ts";
import { Sentence } from "../shared/Lines.tsx";
import { Failed } from "../shared/Page.tsx";
import { ItemRow, Items } from "./parts.tsx";
import { BRING_BACK } from "./restored.ts";
import { Collapsible, CollapsibleContent } from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";

// The versions of a file (state.md §7.1) are part of it: one quiet line over its contents says when it was changed last
// and by which machine, and opens the others in its place. A tap on one shows it, Restore makes it the current one.

/** A version that can be looked at: its file as it was right after a commit. */
export interface OldVersion {
  seq: number;
  entry: Entry;
  committedAt: number;
}

/**
 * Stands in a list of rows (look.ts ROWS). `entry` is the file as it is now, or null for one that is gone; `shown` the
 * version that is looked at.
 */
export function VersionList({ ns, path, entry, shown, onShow, onRestored, now }: { ns: string; path: string; entry: Entry | null; shown: number | null; onShow: (v: OldVersion | null) => void; onRestored: () => void; now: number }) {
  const res = useKept<HistoryPage>(`history:${ns}:${path}`, () => filesApi.history(ns, path));
  const { reload, setData } = res;
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  // Another commit on the file is another version of it.
  const version = entry?.version ?? null;
  const read = useRef(version);
  useEffect(() => {
    if (read.current !== version) reload();
    read.current = version;
  }, [version, reload]);
  const versions = res.data?.versions ?? [];
  const next = res.data?.nextBeforeSeq ?? null;
  const more = async () => {
    const page = await filesApi.history(ns, path, next);
    setData({ versions: [...versions, ...page.versions], nextBeforeSeq: page.nextBeforeSeq });
  };
  const restore = async (v: HistoryVersion) => {
    if (await restoreVersion(ns, path, v, now)) onRestored();
    onShow(null);
    reload();
  };
  // A path that never was one, or whose versions are older than the hub keeps them.
  if (isApiError(res.error, "not_found")) return null;
  if (res.error && !res.data) return <Failed error={res.error} onRetry={reload} />;
  return (
    <Arriving waiting={!res.data} shape={<SkeletonFiles rows={2} inList />} onAgain={reload} className="gap-1">
      <Items label="Versions">
        {versions.map((v, i) => {
          const current = i === 0 && entry !== null;
          const op = versionOp(v);
          const note = versionNote(v);
          const old = v.entry && v.entry.kind !== "dir" ? { seq: v.seq, entry: v.entry, committedAt: v.committedAt } : null;
          return (
            <ItemRow
              key={v.seq}
              slot="version"
              title={current ? "Now" : dayAndTime(v.committedAt, now)}
              meta={
                <>
                  {current ? `${dayAndTime(v.committedAt, now)}${DOT}` : ""}
                  {op ? `${op} by ` : ""}
                  <RemoteText text={v.deviceName} />
                  {v.entry?.kind === "file" ? `${DOT}${formatBytes(v.entry.size)}` : ""}
                  {note ? (
                    <>
                      {DOT}
                      <RemoteText text={note} />
                    </>
                  ) : null}
                </>
              }
              current={current ? shown === null : shown === v.seq}
              onOpen={current ? () => onShow(null) : old ? () => onShow(old) : undefined}
            >
              {!awake ? null : !current && old ? (
                <ActionButton className={PLAIN_BUTTON} label={`Restore the version of ${inSentence(v.committedAt, now)}`} onClick={() => restore(v)}>
                  Restore
                </ActionButton>
              ) : (
                // Where the rows have columns, one without the button keeps its room: each column stands under the one above.
                <span aria-hidden="true" className={cn(PLAIN_BUTTON, "invisible hidden @2xl/page:block")}>
                  Restore
                </span>
              )}
            </ItemRow>
          );
        })}
      </Items>
      {next !== null ? (
        <ActionButton className={cn(PLAIN_BUTTON, "self-start @2xl/page:ml-1.5")} onClick={more}>
          Older versions
        </ActionButton>
      ) : null}
      <p className={cn(QUIET, ROW_SIDES, "pt-1.5 text-pretty")}>
        {entry === null
          ? `Tap a version to look at it.${awake ? " The one you restore is the file again." : ""}`
          : versions.length > 1
            ? `Tap a version to look at it.${awake ? " Restore keeps the others." : ""}`
            : "This is its only version so far."}
        {awake || (entry !== null && versions.length < 2) ? null : (
          <>
            {" "}
            <Sentence text={`${BRING_BACK}\`lunafold ${entry === null ? "restore" : "history"} ${commandWord(path) ?? "<path>"}\`${entry === null ? "" : ". It lists them and says how."}`} />
          </>
        )}
      </p>
    </Arriving>
  );
}

/**
 * The line and what it opens. It is a link to the file with its versions open, so that it can be copied or opened in
 * another tab; a plain tap opens them right here.
 */
export function Versions({
  ns,
  path,
  entry,
  open,
  onOpen,
  ...list
}: {
  ns: string;
  path: string;
  /** Null for a file that is gone: its versions are still there. */
  entry: Entry | null;
  open: boolean;
  onOpen: (open: boolean) => void;
  shown: number | null;
  onShow: (v: OldVersion | null) => void;
  onRestored: () => void;
  now: number;
}) {
  const id = useId();
  const when = entry ? inSentence(entry.committedAt, list.now) : "";
  return (
    <Collapsible open={open} data-slot="versions" className={cn(ROWS, "min-w-0")}>
      <a
        href={href(["file", ns], { path, full: 1, show: "versions" })}
        data-slot="versions-line"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={(e) => {
          // A click that opens a tab or a window is the browser's.
          if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
          e.preventDefault();
          onOpen(!open);
        }}
        className={cn(QUIET, ROW_SIDES, "flex min-h-11 max-w-full items-center gap-2.5 self-start rounded-full outline-none press hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 md:min-h-9")}
      >
        <HistoryIcon aria-hidden="true" strokeWidth={1.8} className="size-[18px] shrink-0" />
        <span className="min-w-0 truncate">
          {entry ? (
            <>
              <span className="sr-only">Versions: </span>
              Changed {when} by <RemoteText text={entry.deviceName} />
            </>
          ) : (
            "Versions"
          )}
        </span>
        <ChevronDown aria-hidden="true" className={cn("size-4 shrink-0 transition-transform duration-(--motion-base) ease-out-soft", open && "rotate-180")} />
      </a>
      <CollapsibleContent
        id={id}
        className="overflow-hidden ease-out-soft data-[state=closed]:animate-collapsible-up data-[state=closed]:duration-(--motion-fast) data-[state=open]:animate-collapsible-down data-[state=open]:duration-(--motion-base)"
      >
        <div className="flex flex-col gap-1 pt-1 pb-3">
          <VersionList ns={ns} path={path} entry={entry} {...list} />
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

interface VersionBarProps {
  ns: string;
  path: string;
  now: number;
  onBack: () => void;
  onRestored: () => void;
}

/**
 * Over an earlier version (`v`) that shows in the file's place: which one it is, and what can be done with it. It stays in
 * view. Its buttons go with it: the focus then goes to the version that shows now, in the list.
 */
export function VersionBar({ v, ...props }: VersionBarProps & { v: OldVersion | null }) {
  const kept = useFocusKept<HTMLDivElement>((part) => part.closest('[data-slot="file-body"], [data-slot="file-gone"]')?.querySelector<HTMLElement>('[data-slot="version"] button'));
  return (
    <div ref={kept} className="contents">
      {v ? <Bar v={v} {...props} /> : null}
    </div>
  );
}

function Bar({ ns, path, v, now, onBack, onRestored }: VersionBarProps & { v: OldVersion }) {
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const restore = async () => {
    if (await restoreVersion(ns, path, v, now)) onRestored();
    onBack();
  };
  return (
    <div data-slot="version-bar" role="status" className={cn(ROWS, ROW_SIDES, "sticky top-0 z-10 flex-row flex-wrap items-center gap-x-2 gap-y-2 rounded-2xl bg-background bg-[linear-gradient(var(--accent),var(--accent))] py-2.5")}>
      <p className="min-w-0 flex-1 basis-52 type-quiet">
        The version of <strong className="font-semibold">{inSentence(v.committedAt, now)}</strong>, by <RemoteText text={v.entry.deviceName} />
      </p>
      {/* The three stand in one row on a phone too, 44 px high. */}
      <div className="flex flex-wrap items-center gap-1 *:min-h-11 *:px-4 md:*:min-h-9 [&_svg]:max-md:hidden">
        {awake ? (
          <ActionButton variant="default" onClick={restore}>
            <RotateCcw aria-hidden="true" className="size-4" />
            Restore
          </ActionButton>
        ) : null}
        {v.entry.kind === "file" ? (
          <Button variant="ghost" onClick={() => triggerDownload(filesApi.fileUrl(ns, path, { atSeq: v.seq }), baseName(path))}>
            <Download aria-hidden="true" className="size-4" />
            Download
          </Button>
        ) : null}
        <Button variant="ghost" onClick={onBack}>
          Back to now
        </Button>
      </div>
    </div>
  );
}
