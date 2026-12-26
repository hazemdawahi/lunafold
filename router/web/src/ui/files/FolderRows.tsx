import { useRef, type ComponentProps } from "react";
import { Lock as LockIcon, ShieldCheck } from "lucide-react";
import { isProtectedIn } from "../../contract.ts";
import { changedTwice, lockWords } from "../../files/fileWords.ts";
import { pathOf, type ListRow } from "../../files/bigRows.ts";
import type { FolderRow } from "../../files/folder.ts";
import { baseName } from "../../files/paths.ts";
import { DOT, formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { useMachines } from "../../state/machines.ts";
import { SOON, useGlide } from "../home/motion.tsx";
import { BY, CHANGED, ColumnNames, SIZE } from "../projects/columns.tsx";
import { PRESS_ROW, QUIET, ROW_SIDES, ROW_TEXT, ROWS } from "../projects/look.ts";
import { href } from "../router.ts";
import { Sentence } from "../shared/Lines.tsx";
import { bigHref, BigRowInside } from "./BigFile.tsx";
import { entryIcon } from "./parts.tsx";
import { cn } from "@/lib/utils";

// The rows of a folder. Where there is little room (a phone, or the folder beside an open file) a row says a file's
// size, its age and its machine under the name; with 672 px these are columns, as in a file manager, and all of a row
// stands on the line of its name.

function Cell({ className, ...props }: ComponentProps<"span">) {
  return <span className={cn(QUIET, "truncate group-aria-[current=true]:text-foreground/75", className)} {...props} />;
}

/** What every row is: one link, as high as its lines or its columns need. */
const ROW = cn(
  PRESS_ROW,
  ROW_SIDES,
  "group flex min-h-[58px] items-center gap-3 py-2 aria-[current=true]:bg-accent @2xl/page:min-h-11 @2xl/page:flex-wrap @2xl/page:content-center @2xl/page:items-baseline",
);

/**
 * The rows of a longer folder that are out of sight are drawn when they come near: a way in or back is one short frame
 * then. Each keeps the height it will have, which is what stands in it beside its air above and below: a file's two
 * lines are 43 px, and a row of one line is as high as its least height.
 */
const UNSEEN = "[content-visibility:auto] [contain-intrinsic-block-size:auto_28px]";
const UNSEEN_FILE = "[content-visibility:auto] [contain-intrinsic-block-size:auto_43px] @2xl/page:[contain-intrinsic-block-size:auto_28px]";

function Row({ ns, row: { entry: e, copies, lock }, now, caseInsensitive, open, fresh, glides }: { ns: string; row: FolderRow; now: number; caseInsensitive: boolean; open: boolean; fresh: boolean; glides: boolean }) {
  const isDir = e.kind === "dir";
  const Icon = entryIcon(e);
  // `now` ticks every 30 s: a file written since the last tick was written just now.
  const changed = relativeTime(e.mtimeMs, Math.max(now, e.mtimeMs));
  return (
    <a
      data-slot="file-row"
      data-kind={e.kind}
      data-part={glides ? e.path : undefined}
      href={isDir ? href(["files", ns], { path: e.path }) : href(["file", ns], { path: e.path })}
      aria-current={open ? "true" : undefined}
      className={cn(ROW, fresh && SOON, !glides && (isDir ? UNSEEN : UNSEEN_FILE))}
    >
      <Icon aria-hidden="true" strokeWidth={1.8} className={cn("size-5 shrink-0 self-center", isDir ? "fill-accent text-foreground/85" : "text-muted-foreground")} />
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-baseline gap-2.5">
          <span data-slot="file-name" className={cn(ROW_TEXT, "min-w-0 truncate font-medium")}>
            <RemoteText text={baseName(e.path)} />
          </span>
          {copies.length > 0 ? (
            <span data-slot="file-mark" className={cn(QUIET, "shrink-0 text-brand-text")}>
              {changedTwice(copies.length)}
            </span>
          ) : null}
          {isProtectedIn(e.path, caseInsensitive) ? (
            <Cell data-slot="file-mark" className="inline-flex shrink-0 items-center gap-1">
              <ShieldCheck aria-hidden="true" strokeWidth={1.8} className="size-4" />
              <span className="self-baseline">protected</span>
            </Cell>
          ) : null}
          {lock ? (
            <Cell data-slot="file-lock" className="hidden min-w-0 items-center gap-1 @2xl/page:inline-flex">
              <LockIcon aria-hidden="true" strokeWidth={1.8} className="size-3.5 shrink-0" />
              <span className="self-baseline truncate">
                <Sentence text={lockWords(lock)} />
              </span>
            </Cell>
          ) : null}
        </span>
        {/* A folder is its name: the icon says what it is, and the row stays as high as a file's. */}
        {isDir && !lock ? null : (
          <Cell className={cn("mt-px block", e.kind !== "symlink" && "@2xl/page:hidden")}>
            {e.kind === "symlink" ? (
              <>
                link to <RemoteText text={e.target ?? ""} />
              </>
            ) : isDir ? (
              <Sentence text={lockWords(lock!)} />
            ) : (
              <>
                {formatBytes(e.size)}
                {DOT}
                {lock ? (
                  <Sentence text={lockWords(lock)} />
                ) : (
                  <>
                    {changed}
                    {DOT}
                    <RemoteText text={e.deviceName} />
                  </>
                )}
              </>
            )}
          </Cell>
        )}
      </span>
      <Cell className={SIZE}>{e.kind === "file" ? formatBytes(e.size) : ""}</Cell>
      <Cell className={CHANGED}>{isDir ? "" : changed}</Cell>
      <Cell className={BY}>{isDir ? null : <RemoteText text={e.deviceName} />}</Cell>
    </a>
  );
}

/** Which of `keys` were not there when the list showed first: they came while one looks, and fade in. */
function useFresh(keys: readonly string[]): ReadonlySet<string> {
  const known = useRef<Set<string> | null>(null);
  const fresh = useRef(new Set<string>());
  if (known.current) for (const k of keys) if (!known.current.has(k)) fresh.current.add(k);
  known.current = new Set([...(known.current ?? []), ...keys]);
  return fresh.current;
}

/** The rows of a longer folder stand at their new places at once: so many at the same time are no smooth motion. */
const GLIDE_MAX = 80;

export function FolderRows({ ns, rows, now, caseInsensitive, openPath }: { ns: string; rows: readonly ListRow[]; now: number; caseInsensitive: boolean; openPath: string | null }) {
  const fresh = useFresh(rows.map(pathOf));
  // A file that comes or goes while one looks: the others make room for it, or close up.
  const { list } = useGlide<HTMLDivElement>();
  const machines = useMachines();
  const glides = rows.length <= GLIDE_MAX;
  return (
    <div data-slot="file-list" className={ROWS}>
      <ColumnNames />
      <div ref={list} data-slot="file-rows" className="relative flex flex-col">
        {rows.map((row) =>
          "entry" in row ? (
            <Row
              key={row.entry.path}
              ns={ns}
              row={row}
              now={now}
              caseInsensitive={caseInsensitive}
              open={row.entry.path === openPath || row.copies.some((c) => c.path === openPath)}
              fresh={fresh.has(row.entry.path)}
              glides={glides}
            />
          ) : (
            <a
              key={row.path}
              data-slot="file-row"
              data-kind={row.folder ? "dir" : "file"}
              data-part={glides ? row.path : undefined}
              href={bigHref(ns, row)}
              aria-current={row.path === openPath ? "true" : undefined}
              className={cn(ROW, fresh.has(row.path) && SOON, !glides && (row.line ? UNSEEN_FILE : UNSEEN))}
            >
              <BigRowInside row={row} machines={machines} />
            </a>
          ),
        )}
      </div>
    </div>
  );
}
