import { useEffect, useRef } from "react";
import { ChevronLeft, FolderOpen, Pencil, X, type LucideIcon } from "lucide-react";
import { isEditable } from "../../files/fileTypes.ts";
import { baseName } from "../../files/paths.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { app } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import type { DocRef } from "../../state/docLinks.ts";
import { FileBody } from "../files/FileBody.tsx";
import { useOpenFile } from "../files/useOpenFile.ts";
import { onTheWay, warmEditor } from "../files/warm.ts";
import { FileLine } from "../files/WhereIs.tsx";
import { watchEdges } from "../hooks.ts";
import { QUIET } from "../projects/look.ts";
import { href, navigate } from "../router.ts";
import { Light } from "../shared/Ground.tsx";
import { COLUMN } from "../shared/Page.tsx";
import { SkeletonSub } from "../shared/Skeletons.tsx";
import { useReadingPlace } from "./readingPlace.ts";
import { COLUMN_WIDTH, HEADER_ICON } from "./ScreenHeader.tsx";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// A file opened beside the screen, over it or as the whole page (DocLayer.tsx places it and closes it on Escape): what
// is in it, with everything that belongs to it over its contents, as on the file's own page (ui/files/FileBody.tsx).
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

/** One of the links at the right of the head: an icon, with its name for a screen reader and under the pointer. */
function HeadLink({ to, label, icon: Icon, ...on }: { to: string; label: string; icon: LucideIcon } & Partial<ReturnType<typeof onTheWay>>) {
  return (
    <a href={to} aria-label={label} title={label} className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON, "shrink-0 text-foreground press")} {...on}>
      <Icon aria-hidden="true" strokeWidth={1.8} />
    </a>
  );
}

/** One open file. Another file is another one of these: nothing of the file before it shows while the new one loads. */
function OpenedFile({ doc, closeHref, linkTo, variant }: DocViewProps) {
  const file = useOpenFile(doc.ns, doc.path);
  const { path, entry: there } = file;
  const awake = useStore(app, (s) => s.status?.awake?.includes("page_files") === true);
  const scroller = useRef<HTMLDivElement>(null);
  useReadingPlace(scroller);
  // What scrolls fades out under the head, as on a page (index.css).
  useEffect(() => (scroller.current ? watchEdges(scroller.current) : undefined), []);
  const name = baseName(path);
  const screen = variant === "screen";
  return (
    // As wide as it is itself, not as the screen beside it: what is in it lays itself out by that (`@2xl/page:`). Its
    // ground is the layer's (DocLayer.tsx). Beside a screen the light at the top edge of the window goes on over that
    // ground, and the words stand on both; a document that is the whole page of a phone brings the light itself.
    <section data-slot="doc-view" aria-label={`Document ${name}`} className="@container/page relative flex min-h-0 min-w-0 flex-1 flex-col text-foreground">
      {screen ? <Light /> : null}
      <header className="relative shrink-0 pt-[env(safe-area-inset-top)]">
        {/* The bar of a page (ScreenHeader.tsx): the name in the middle of a phone, else at the left edge of the column. */}
        <div className={cn(COLUMN_WIDTH, "items-center gap-x-2 pt-2 pb-1.5", screen ? "grid grid-cols-[minmax(min-content,1fr)_minmax(0,auto)_minmax(min-content,1fr)]" : "flex min-h-[69px] pt-[19px]")}>
          {screen ? (
            <div className="-ml-1.5 flex min-h-11 min-w-11 items-center">
              <a href={closeHref} aria-label="Back" className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON, "shrink-0 text-foreground")}>
                <ChevronLeft className="size-5" strokeWidth={1.8} />
              </a>
            </div>
          ) : null}
          <div className={cn("min-w-0", screen ? "text-center" : "flex-1")}>
            <h2 className={cn("truncate tracking-[-0.008em]", screen ? "type-title" : "type-big font-semibold")}>
              <RemoteText text={name} />
            </h2>
            <div className={cn("flex min-w-0 items-center text-muted-foreground", screen ? "min-h-4 justify-center type-label" : "min-h-5 type-quiet")}>
              {file.waiting ? <SkeletonSub /> : <FileLine ns={doc.ns} path={path} entry={there} big={file.big} />}
            </div>
          </div>
          <div className="flex shrink-0 items-center justify-end">
            {awake && isEditable(there) ?<HeadLink to={href(["edit", doc.ns], { path })} label="Edit" icon={Pencil} {...onTheWay(warmEditor)} /> : null}
            <HeadLink to={href(["file", doc.ns], { path, full: 1 })} label="Open in Files" icon={FolderOpen} />
            {screen ? null : <HeadLink to={closeHref} label="Close" icon={X} />}
          </div>
        </div>
      </header>
      <div ref={scroller} data-slot="doc-scroll" className="relative min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className={COLUMN}>
          {there?.kind === "dir" ? (
            <p className={cn(QUIET, "py-6")}>This is a folder. Open it in Files.</p>
          ) : (
            <FileBody ns={doc.ns} file={file} linkTo={linkTo} onSettled={() => path !== doc.path && navigate(linkTo({ ns: doc.ns, path }), true)} />
          )}
        </div>
      </div>
    </section>
  );
}

export function DocView(props: DocViewProps) {
  return <OpenedFile key={`${props.doc.ns}:${props.doc.path}`} {...props} />;
}
