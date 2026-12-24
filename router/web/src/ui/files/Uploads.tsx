import { useEffect } from "react";
import { RotateCw, Upload as UploadIcon, X, type LucideIcon } from "lucide-react";
import { D } from "../../contract.ts";
import { dropUpload, folderInView, retryUpload, shareOf, shareOfBatch, stopUpload, uploads, type UploadBatch, type UploadingFile } from "../../files/uploads.ts";
import { baseName } from "../../files/paths.ts";
import { DOT, formatBytes } from "../../lib/format.ts";
import { useStore } from "../../state/store.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { reportError } from "../kit.tsx";
import { QUIET, ROW_SIDES, ROW_TEXT, ROWS } from "../projects/look.ts";
import { Making } from "../shared/Making.tsx";
import "../../look.css";
import { cn } from "@/lib/utils";

// The files on their way into a folder, over its rows: how far they are, and one tap to stop them. The gold line is the
// one line of the screen that moves. What did not get there stays, with why, until the owner sends it again or lets go.

/** Of the files that did not get there so many say why; the rest is a number. */
const SAY_MAX = 3;

const percent = (share: number) => `${Math.floor(share * 100)}%`;

function IconButton({ label, icon: Icon, onClick }: { label: string; icon: LucideIcon; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={onClick}
      className="grid size-11 shrink-0 place-items-center rounded-full text-muted-foreground outline-none press hover:bg-accent/60 hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 md:size-10"
    >
      <Icon aria-hidden="true" className="size-[18px]" />
    </button>
  );
}

const ROW = cn("flex min-h-[58px] items-center gap-3 py-2 md:min-h-12", ROW_SIDES);

function Going({ b }: { b: UploadBatch }) {
  const single = b.files.length === 1 ? b.files[0]! : null;
  const share = single ? shareOf(single) : shareOfBatch(b.files);
  // Saving is the last step, one for all of them: from there it cannot be stopped.
  const saving = b.files.every((f) => f.status !== "waiting" && f.status !== "hashing" && f.status !== "uploading");
  const there = b.files.filter((f) => f.status !== "waiting" && f.status !== "hashing" && (f.status !== "uploading" || f.doneBytes >= f.totalBytes)).length;
  const size = b.files.reduce((n, f) => n + f.size, 0);
  // A question about one of them is open: until the owner has answered nothing goes on, and the line stands still.
  const asks = b.files.some((f) => f.asks);
  // A small file goes in one piece, which does not say how far it is: the line then only goes along.
  const known = !saving && (!single || single.size > D.workerChunkBytes);
  const name = single ? escapeRemote(baseName(single.path)) : `${b.files.length} files`;
  return (
    <li data-slot="upload" className={ROW}>
      <UploadIcon aria-hidden="true" strokeWidth={1.8} className="size-5 shrink-0 text-muted-foreground" />
      <div className="min-w-0 flex-1">
        <p className={cn(ROW_TEXT, "truncate font-medium")}>{single ? <RemoteText text={baseName(single.path)} /> : name}</p>
        <p className={cn(QUIET, "truncate tabular-nums")}>
          {asks ? "Waits for your answer" : saving ? "Saving…" : single ? (known ? percent(share) : "Uploading…") : `${there} of ${b.files.length} sent`}
          {DOT}
          {formatBytes(size)}
        </p>
        <Making done={known || asks ? share : undefined} label={`Uploading ${name}`} className="mt-1.5" />
      </div>
      {saving ? null : <IconButton label="Stop the upload" icon={X} onClick={() => stopUpload(b.id)} />}
    </li>
  );
}

function WhyNot({ f }: { f: UploadingFile }) {
  return (
    <li data-slot="upload-failed" className="min-w-0">
      <p className={cn(ROW_TEXT, "truncate font-medium")}>
        <RemoteText text={baseName(f.path)} />
      </p>
      {f.detail ? (
        <p className={cn(QUIET, "text-pretty text-destructive [overflow-wrap:anywhere]")}>
          <RemoteText text={f.detail} />
        </p>
      ) : null}
    </li>
  );
}

function NotSent({ b, onAgain }: { b: UploadBatch; onAgain: () => Promise<unknown> }) {
  const n = b.files.length;
  return (
    <li data-slot="upload" data-ended="" className={cn(ROW, "items-start")}>
      <UploadIcon aria-hidden="true" strokeWidth={1.8} className="mt-0.5 size-5 shrink-0 text-destructive" />
      <div role="alert" className="min-w-0 flex-1">
        <p className={QUIET}>{n === 1 ? "Not uploaded" : `${n} files not uploaded`}</p>
        <ul role="list" className="mt-1 flex flex-col gap-1.5">
          {b.files.slice(0, SAY_MAX).map((f) => (
            <WhyNot key={f.path} f={f} />
          ))}
        </ul>
        {n > SAY_MAX ? <p className={cn(QUIET, "mt-1.5")}>and {n - SAY_MAX} more</p> : null}
      </div>
      <div className="flex shrink-0">
        {/* Only where another try can end another way. */}
        {b.files.some((f) => !f.never) ? <IconButton label="Upload again" icon={RotateCw} onClick={() => void onAgain().catch(reportError)} /> : null}
        <IconButton label="Dismiss" icon={X} onClick={() => dropUpload(b.id)} />
      </div>
    </li>
  );
}

/**
 * The uploads that go into a folder, or, with `path`, the one that replaces this file. Nothing while there are none.
 * `onAgain` stands for a screen that sends its files again by itself.
 */
export function Uploads({ ns, dir, path, onAgain }: { ns: string; dir: string; path?: string; onAgain?: () => Promise<unknown> }) {
  const batches = useStore(uploads, (s) => s.batches);
  useEffect(() => folderInView(ns, dir), [ns, dir]);
  const own = batches.filter((b) => b.ns === ns && b.dir === dir && (path === undefined || b.files.some((f) => f.path === path)));
  if (own.length === 0) return null;
  return (
    <ul role="list" aria-label="Uploads" data-slot="uploads" className={cn(ROWS, "appear")}>
      {own.map((b) => (b.ended ? <NotSent key={b.id} b={b} onAgain={onAgain ?? (() => retryUpload(b.id))} /> : <Going key={b.id} b={b} />))}
    </ul>
  );
}
