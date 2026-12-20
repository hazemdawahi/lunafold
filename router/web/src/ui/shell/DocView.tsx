import { useRef } from "react";
import { ChevronLeft, FolderOpen, Pencil, X } from "lucide-react";
import { D } from "../../contract.ts";
import { isApiError } from "../../api/errors.ts";
import { fileKind, maybeText } from "../../files/fileTypes.ts";
import { baseName, parentOf } from "../../files/paths.ts";
import { formatBytes, relativeTime } from "../../lib/format.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { isMarkdownPath, type DocRef } from "../../state/docLinks.ts";
import { Hint, Problem } from "../files/parts.tsx";
import { DocPage, Preview } from "../files/previews.tsx";
import { useLiveEntry } from "../files/useEntry.ts";
import { useSpaces } from "../hooks.ts";
import { Spinner } from "../kit.tsx";
import { href } from "../router.ts";
import { useReadingPlace } from "./readingPlace.ts";
import { HEADER_ICON } from "./ScreenHeader.tsx";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// A file or a Markdown document opened beside the screen, over it or as the whole page (DocLayer.tsx places it and
// closes it on Escape). Markdown renders as a document; every other type shows the files screen's preview.
//
// The document follows its file (ui/files/useEntry.ts): when the agent or another device writes the file while it is
// open, the new version takes the old one's place, with the place in the document kept. A new width keeps the place
// too: the paragraph at the top stays at the top (readingPlace.ts).

export interface DocViewProps {
  doc: DocRef;
  closeHref: string;
  linkTo: (ref: DocRef) => string;
  variant: "panel" | "screen";
}

/** One open file. Another file is another one of these: nothing of the file before it shows while the new one loads. */
function OpenFile({ doc, closeHref, linkTo, variant }: DocViewProps) {
  const spaces = useSpaces();
  const res = useLiveEntry(doc.ns, doc.path);
  const entry = res.data;
  // The file went away while it was open, or the link named one that is not there.
  const gone = isApiError(res.error, "not_found");
  const name = baseName(doc.path);
  const dir = parentOf(doc.path);
  const space = spaces.find((s) => s.spaceId === doc.ns)?.name ?? "";
  const editable = !gone && !!entry && entry.kind === "file" && (fileKind(name).preview === "text" || maybeText(name, entry.size)) && entry.size <= D.editorMaxBytes;
  const icon = cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON);
  const scroller = useRef<HTMLDivElement>(null);
  useReadingPlace(scroller);
  return (
    <section data-slot="doc-view" aria-label={`Document ${name}`} className="flex min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground">
      <header className="flex min-h-14 shrink-0 items-center gap-1 border-b px-2 pt-[env(safe-area-inset-top)] md:pr-2 md:pl-4">
        {variant === "screen" ? (
          <a href={closeHref} aria-label="Back" className={cn(icon, "shrink-0")}>
            <ChevronLeft className="size-5" />
          </a>
        ) : null}
        <div className={cn("min-w-0 flex-1 py-2", variant === "screen" && "pl-1")}>
          <h2 className="truncate text-[15px] leading-5 font-semibold">
            <RemoteText text={name} />
          </h2>
          <div className="truncate text-xs leading-4 text-muted-foreground">
            <RemoteText text={dir ? `${space}/${dir}` : space} />
            {entry && !gone && entry.kind === "file" ? ` · ${formatBytes(entry.size)} · ${relativeTime(entry.mtimeMs)}` : null}
          </div>
        </div>
        {editable ? (
          <a href={href(["edit", doc.ns], { path: doc.path })} aria-label="Edit" title="Edit" className={cn(icon, "shrink-0")}>
            <Pencil className="size-[18px]" />
          </a>
        ) : null}
        <a href={href(["file", doc.ns], { path: doc.path, full: 1 })} aria-label="Open in Files" title="Open in Files" className={cn(icon, "shrink-0")}>
          <FolderOpen className="size-[18px]" />
        </a>
        {variant === "panel" ? (
          <a href={closeHref} aria-label="Close" title="Close" className={cn(icon, "shrink-0")}>
            <X className="size-5" />
          </a>
        ) : null}
      </header>
      <div ref={scroller} data-slot="doc-scroll" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        {gone ? (
          <Hint>This file is not here anymore. It was deleted or moved.</Hint>
        ) : !entry ? (
          res.error ? (
            <Problem className="m-4" error={res.error} onRetry={res.reload} />
          ) : (
            <div className="p-8 text-center">
              <Spinner />
            </div>
          )
        ) : (
          <>
            {/* The last read failed: what was read before stays, with the way to ask again over it. */}
            <Problem className="m-4 mb-0" error={res.error} onRetry={res.reload} />
            {entry.kind === "dir" ? (
              <p className="p-6 text-sm text-muted-foreground">This is a folder. Open it in Files.</p>
            ) : isMarkdownPath(doc.path) ? (
              <DocPage ns={doc.ns} entry={entry} linkTo={linkTo} className="px-5 py-6 md:px-8" />
            ) : (
              <div className="p-4">
                <Preview ns={doc.ns} entry={entry} linkTo={linkTo} />
              </div>
            )}
          </>
        )}
      </div>
    </section>
  );
}

export function DocView(props: DocViewProps) {
  return <OpenFile key={`${props.doc.ns}:${props.doc.path}`} {...props} />;
}
