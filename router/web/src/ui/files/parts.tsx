import { Fragment, useLayoutEffect, useRef, type ComponentProps, type ReactNode } from "react";
import { ChevronRight, File as FileIcon, FileArchive, FileCode, FileImage, FileMusic, FileSpreadsheet, FileSymlink, FileText, FileVideo, Folder, type LucideIcon } from "lucide-react";
import type { Entry } from "../../contract.ts";
import { fileKind, isCode } from "../../files/fileTypes.ts";
import { baseName } from "../../files/paths.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { LABEL, QUIET, ROW_SIDES, ROW_TEXT } from "../projects/look.ts";
import { COVER, ROW } from "../shared/rows.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { cn } from "@/lib/utils";

// What the screens of a project's files are built from, beside the shared parts: the path, rows of things to act on, and
// one quiet line with something to say. All of it stands in a page (shared/Page.tsx), whose container "page" says how
// much room there is: a folder beside an open file is the narrow list.

export interface Crumb {
  name: ReactNode;
  /** Unset for what cannot be opened. */
  href?: string;
}

/** How far a path that is cut at an edge fades out there. */
const FADE = "24px";

/**
 * Where a folder is in its project. The last one is the folder itself. A path too deep for the line scrolls: its end is in
 * view, with the folders right above this one, and it fades out where it is cut.
 */
export function Crumbs({ items, label = "Path" }: { items: Crumb[]; label?: string }) {
  const line = useRef<HTMLElement>(null);
  // Another folder, or another project around it than the page had thought.
  const what = `${items.length} ${items[0]?.href ?? ""}`;
  useLayoutEffect(() => {
    const el = line.current;
    if (!el) return;
    const edges = () => {
      el.style.setProperty("--cut", el.scrollLeft > 1 ? FADE : "0px");
      el.style.setProperty("--more", el.scrollLeft + el.clientWidth < el.scrollWidth - 1 ? FADE : "0px");
    };
    const toItsEnd = () => {
      el.scrollLeft = el.scrollWidth;
      edges();
    };
    toItsEnd();
    const width = new ResizeObserver(toItsEnd);
    width.observe(el);
    el.addEventListener("scroll", edges, { passive: true });
    return () => {
      width.disconnect();
      el.removeEventListener("scroll", edges);
    };
  }, [what]);
  return (
    <nav
      ref={line}
      aria-label={label}
      data-slot="crumbs"
      // A browser leaves a link that it focuses where it is when a part of it is in view.
      onFocus={(e) => e.target.scrollIntoView({ block: "nearest", inline: "nearest" })}
      className="-ml-1.5 flex min-h-11 min-w-0 flex-1 items-center overflow-x-auto [mask-image:linear-gradient(90deg,transparent,#000_var(--cut,0px),#000_calc(100%_-_var(--more,0px)),transparent)] [scrollbar-width:none] md:min-h-10 [&::-webkit-scrollbar]:hidden"
    >
      {items.map((c, i) => {
        const here = i === items.length - 1;
        // The path starts at the edge of the column, also with a name that is shorter than a finger is wide.
        const look = cn(ROW_TEXT, "flex min-h-11 shrink-0 items-center rounded-full px-1.5 whitespace-nowrap md:min-h-9", here ? "max-w-full font-semibold" : cn("min-w-11 font-medium text-muted-foreground md:min-w-0", i > 0 && "justify-center"));
        return (
          <Fragment key={i}>
            {i > 0 ? <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground/70" /> : null}
            {c.href && !here ? (
              <a href={c.href} className={cn(look, "outline-none press hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset")}>
                {c.name}
              </a>
            ) : (
              <span aria-current={here ? "page" : undefined} className={look}>
                <span className="truncate">{c.name}</span>
              </span>
            )}
          </Fragment>
        );
      })}
    </nav>
  );
}

/** The linked folder that a path begins with: its name, or its place in the line until the hub has said it. */
export function FolderName({ space }: { space: { name: string } | undefined }) {
  return space ? <RemoteText text={space.name} /> : <SkeletonValue className="w-10" />;
}

/** A list of things to act on. It stands in a list of rows (look.ts ROWS), whose sides it shares. */
export function Items({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ul role="list" aria-label={label} data-slot="items" className="flex min-w-0 flex-col">
      {children}
    </ul>
  );
}

/**
 * One of them: a name, a quiet line that has a place of its own where there is room, and its actions at the right. With
 * `onOpen` its name is a button that covers the row, and `current` marks the one that shows.
 */
export function ItemRow({
  icon: Icon,
  title,
  meta,
  current = false,
  onOpen,
  children,
  slot = "item",
}: {
  icon?: LucideIcon;
  title: ReactNode;
  meta?: ReactNode;
  current?: boolean;
  onOpen?: () => void;
  children?: ReactNode;
  slot?: string;
}) {
  return (
    // With columns all of it stands on the line of the name, the words of its buttons too.
    <li data-slot={slot} data-current={current || undefined} className={cn("flex items-center rounded-2xl @2xl/page:min-h-11 @2xl/page:flex-wrap @2xl/page:content-center @2xl/page:items-baseline", onOpen && ROW, current && "bg-accent")}>
      <div className={cn("flex min-h-[58px] min-w-0 flex-1 items-center gap-3 py-2 @2xl/page:min-h-0 @2xl/page:items-baseline", ROW_SIDES)}>
        {Icon ? <Icon aria-hidden="true" strokeWidth={1.8} className="size-5 shrink-0 self-center text-muted-foreground" /> : null}
        <div className="min-w-0 flex-1 @2xl/page:grid @2xl/page:grid-cols-[minmax(0,1fr)_minmax(0,1fr)] @2xl/page:items-baseline @2xl/page:gap-4">
          <div data-slot="item-name" className={cn(ROW_TEXT, "truncate font-medium")}>
            {onOpen ? (
              <button type="button" data-row-link aria-pressed={current} onClick={onOpen} className={cn(COVER, "max-w-full truncate text-left")}>
                {title}
              </button>
            ) : (
              title
            )}
          </div>
          {meta ? (
            <div data-slot="item-meta" className={cn(QUIET, "truncate", current && "text-foreground/75")}>
              {meta}
            </div>
          ) : null}
        </div>
      </div>
      {children ? <div className="relative z-[1] flex shrink-0 items-center gap-0.5 @2xl/page:pr-1.5">{children}</div> : null}
    </li>
  );
}

/** One quiet line about a file or a folder: who has it in use, that it is protected, that a draft waits. */
export function QuietLine({ icon: Icon, action, children, className, ...props }: ComponentProps<"div"> & { icon: LucideIcon; action?: ReactNode }) {
  return (
    <div data-slot="quiet-line" className={cn(QUIET, "flex min-w-0 items-start gap-2.5", className)} {...props}>
      <Icon aria-hidden="true" strokeWidth={1.8} className="mt-px size-[18px] shrink-0" />
      <p className="min-w-0 flex-1 text-pretty [overflow-wrap:anywhere]">{children}</p>
      {/* The last word ends where the column does. */}
      {action ? <div className="-my-1.5 -mr-3 flex shrink-0">{action}</div> : null}
    </div>
  );
}

/** A note in the place of something that cannot be shown. */
export function Note({ children }: { children: ReactNode }) {
  return (
    <p data-slot="note" className={cn(QUIET, "rounded-2xl bg-muted/60 px-5 py-10 text-center text-balance")}>
      {children}
    </p>
  );
}

/** Names and values: a small word over each value. */
export function Values({ items }: { items: ReadonlyArray<{ name: string; value: ReactNode }> }) {
  return (
    <dl data-slot="values" className="grid grid-cols-2 gap-x-4 gap-y-3">
      {items.map((it) => (
        <div key={it.name} className="min-w-0">
          <dt className={LABEL}>{it.name}</dt>
          <dd className={cn(ROW_TEXT, "mt-0.5 font-medium [overflow-wrap:anywhere]")}>{it.value}</dd>
        </div>
      ))}
    </dl>
  );
}

/** The icon for an entry of a folder: by its kind, and for a file by what its name says it holds. */
export function entryIcon(e: Pick<Entry, "kind" | "path">): LucideIcon {
  if (e.kind === "dir") return Folder;
  if (e.kind === "symlink") return FileSymlink;
  const name = baseName(e.path);
  const kind = fileKind(name);
  switch (kind.preview) {
    case "image":
    case "svg":
      return FileImage;
    case "sheet":
      return FileSpreadsheet;
    case "audio":
      return FileMusic;
    case "video":
      return FileVideo;
    case "text":
      return isCode(name) ? FileCode : FileText;
    case "pdf":
      return FileText;
    default:
      return kind.mime === "application/zip" ? FileArchive : FileIcon;
  }
}
