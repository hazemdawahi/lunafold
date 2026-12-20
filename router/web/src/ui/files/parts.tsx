import { Fragment, type ComponentProps, type ReactNode } from "react";
import { ChevronRight, File as FileIcon, FileArchive, FileCode, FileImage, FileMusic, FileSpreadsheet, FileSymlink, FileText, FileVideo, Folder, ShieldCheck } from "lucide-react";
import type { Entry } from "../../contract.ts";
import { describeError } from "../../api/errors.ts";
import { fileKind } from "../../files/fileTypes.ts";
import { baseName, extOf } from "../../files/paths.ts";
import { Button, Notice } from "../kit.tsx";
import { cn } from "@/lib/utils";

// What the screens of the Files place and the editor are built from, in the look of the list of sessions and the
// chat: a body that scrolls, rows that are cards, small titles, hints and notices.
//
// A screen starts with <Screen>, has ScreenHeader on top and <Body> under it. Body is a size container named "body":
// what depends on the room (a list's columns, the file screen's side column) asks the container (`@3xl/body:`), not
// the window, so a folder beside an open file is the narrow list and the same folder alone on a laptop the wide one.

/** The ring a link or a button shows when the keyboard reaches it. */
export const FOCUS = "outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50";

/** The root of a screen, as the shell expects it (ui/shell/screens.tsx). */
export function Screen({ slot, children }: { slot: string; children: ReactNode }) {
  return (
    <div data-slot={slot} className="flex min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground">
      {children}
    </div>
  );
}

/** The part of a screen that scrolls. `className` sets another width than a list's (a form, a document). */
export function Body({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div data-slot="screen-body" className="@container/body min-h-0 flex-1 overflow-y-auto overscroll-contain">
      <div
        className={cn(
          "mx-auto flex w-full max-w-6xl flex-col gap-4 px-3 pt-4 pr-[calc(env(safe-area-inset-right)+0.75rem)] pb-[calc(env(safe-area-inset-bottom)+2rem)] pl-[calc(env(safe-area-inset-left)+0.75rem)] md:px-6",
          className,
        )}
      >
        {children}
      </div>
    </div>
  );
}

export interface Crumb {
  name: ReactNode;
  /** Unset for what cannot be opened: the last crumb of a screen that is no folder. */
  href?: string;
}

/**
 * Where a screen is: the space, the folders down to it, and last the screen itself. On a phone the header's back
 * arrow leads up one step; from 768 px there is no arrow and these links are the way up. A long last name ends in
 * "…" (its whole name is the screen's title); a path too deep for the line scrolls.
 */
export function Crumbs({ items, label = "Path" }: { items: Crumb[]; label?: string }) {
  return (
    <nav aria-label={label} data-slot="crumbs" className="-mx-2.5 -my-1 flex min-h-10 shrink-0 items-center overflow-x-auto px-1 py-1 text-sm">
      {items.map((c, i) => {
        const here = i === items.length - 1;
        const fit = here ? "min-w-0 truncate" : "shrink-0";
        return (
          <Fragment key={i}>
            {i > 0 ? <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" /> : null}
            {c.href ? (
              <a
                href={c.href}
                aria-current={here ? "page" : undefined}
                className={cn(fit, "rounded-md px-1.5 py-1 font-medium whitespace-nowrap text-muted-foreground transition-colors hover:bg-accent hover:text-foreground aria-[current=page]:text-foreground", FOCUS)}
              >
                {c.name}
              </a>
            ) : (
              <span aria-current={here ? "page" : undefined} className={cn(fit, "px-1.5 py-1 font-medium whitespace-nowrap")}>
                {c.name}
              </span>
            )}
          </Fragment>
        );
      })}
    </nav>
  );
}

// Rows. A list is a column of cards; a row that leads somewhere is a link and lights up under the pointer.

export const ROW = "flex min-h-16 items-center gap-3 rounded-2xl border bg-card px-3.5 py-3 shadow-xs dark:shadow-none";
export const ROW_LINK = cn(ROW, "transition-colors hover:bg-accent/60 active:bg-accent", FOCUS);
export const ROW_TITLE = "block truncate text-[15px] leading-5 font-semibold";
export const ROW_META = "mt-0.5 block truncate text-[13px] leading-5 text-muted-foreground";

export function Rows({ className, ...props }: ComponentProps<"div">) {
  return <div className={cn("flex flex-col gap-2", className)} {...props} />;
}

/**
 * A list of rows that is one card with lines between them where its columns show (768 px of room, as the table of the
 * Sessions screen), and a column of cards in a narrower one. Give TABLE to the rows' parent and TABLE_ROW to each row;
 * the card clips what stands out of it, so a row's ring is drawn inside.
 */
export const TABLE = "@3xl/body:gap-0 @3xl/body:overflow-hidden @3xl/body:rounded-2xl @3xl/body:border @3xl/body:bg-card @3xl/body:shadow-xs dark:@3xl/body:shadow-none";
export const TABLE_ROW = "@3xl/body:rounded-none @3xl/body:border-0 @3xl/body:border-b @3xl/body:bg-transparent @3xl/body:shadow-none @3xl/body:last:border-b-0 @3xl/body:focus-visible:ring-inset";

const TILE_TONE = {
  violet: "border-brand-violet/25 bg-brand-violet/10 text-brand-violet-deep dark:border-brand-lilac/30 dark:bg-brand-violet/15 dark:text-[#c3b4ff]",
  plain: "border-border bg-muted/70 text-muted-foreground",
  gold: "border-amber-600/30 bg-amber-500/10 text-amber-700 dark:border-brand-gold/35 dark:bg-brand-gold/10 dark:text-brand-gold",
  red: "border-destructive/30 bg-destructive/10 text-destructive",
};

/** The square with an icon at the start of a row. */
export function Tile({ tone = "plain", children }: { tone?: keyof typeof TILE_TONE; children: ReactNode }) {
  return (
    <span aria-hidden="true" data-tone={tone} className={cn("grid size-10 shrink-0 place-items-center rounded-xl border [&>svg]:size-5", TILE_TONE[tone])}>
      {children}
    </span>
  );
}

/** The look of a row's button: small, and round like the chat's. Give it to Button or ActionButton with size "sm". */
export const ROW_BUTTON = "min-h-9 rounded-full px-3.5";

/**
 * A row of a list of things to act on: an icon, a title with its chips and a line under it, columns (Cell) and the
 * row's buttons. The buttons stand at the right end of the row in a list with 576 px of room, and on a line of their own
 * under the text in a narrower one, every row alike, so that the title keeps the row's width on a phone.
 */
export function ListRow({
  icon,
  tone,
  title,
  meta,
  chips,
  cells,
  children,
  className,
  ...props
}: Omit<ComponentProps<"li">, "title"> & { icon: ReactNode; tone?: keyof typeof TILE_TONE; title: ReactNode; meta?: ReactNode; chips?: ReactNode; cells?: ReactNode; children?: ReactNode }) {
  return (
    <li data-slot="list-row" className={cn("flex flex-wrap items-center gap-x-3 gap-y-2.5 rounded-2xl border bg-card px-3.5 py-3 text-card-foreground shadow-xs dark:shadow-none", className)} {...props}>
      <div className="flex min-w-0 flex-1 basis-full items-center gap-3 @xl/body:basis-64">
        <Tile tone={tone}>{icon}</Tile>
        <div className="min-w-0 flex-1">
          {/* The chips follow the title, on its line where they fit, so the line under it keeps the row's width. */}
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <div data-slot="list-row-title" className="min-w-0 text-[15px] leading-5 font-semibold [overflow-wrap:anywhere]">
              {title}
            </div>
            {chips}
          </div>
          {meta ? (
            <div data-slot="list-row-meta" className="mt-0.5 text-[13px] leading-5 text-muted-foreground [overflow-wrap:anywhere]">
              {meta}
            </div>
          ) : null}
        </div>
        {cells}
      </div>
      {children ? (
        <div data-slot="list-row-actions" className="ml-auto flex shrink-0 flex-wrap items-center justify-end gap-2">
          {children}
        </div>
      ) : null}
    </li>
  );
}

/** A list of rows. */
export function List({ className, ...props }: ComponentProps<"ul">) {
  return <ul role="list" data-slot="list" className={cn("flex flex-col gap-2", className)} {...props} />;
}

/** When a column shows: with 768 px of room for the list, or (`late`) only with 1024 px. */
const COLUMN_FROM = { soon: "hidden shrink-0 @3xl/body:block", late: "hidden shrink-0 @5xl/body:block" };

/**
 * A column of a wide list; `className` gives its width. A narrow list has no columns: there the row's second line
 * says the same.
 */
export function Cell({ late = false, className, ...props }: ComponentProps<"span"> & { late?: boolean }) {
  return <span className={cn(late ? COLUMN_FROM.late : COLUMN_FROM.soon, "truncate text-[13px] leading-5 text-muted-foreground", className)} {...props} />;
}

/** The name of a column, in the head of a wide list; the same `late` and width as the column's cells. */
export function HeadCell({ late = false, className, ...props }: ComponentProps<"span"> & { late?: boolean }) {
  return <span className={cn(late ? COLUMN_FROM.late : COLUMN_FROM.soon, className)} {...props} />;
}

/** The names of a wide list's columns, over its rows. For the eye only: each row reads well without them. */
export function ListHead({ children }: { children: ReactNode }) {
  return (
    <div aria-hidden="true" data-slot="list-head" className="hidden items-center gap-3 border border-transparent px-3.5 text-xs font-semibold tracking-[0.12em] text-muted-foreground uppercase @3xl/body:flex">
      {children}
    </div>
  );
}

export function SectionTitle({ className, ...props }: ComponentProps<"h2">) {
  return <h2 className={cn("px-1 text-xs font-semibold tracking-[0.12em] text-muted-foreground uppercase", className)} {...props} />;
}

/**
 * The round mark over the words of an empty list, and the dashed frame around both (as Hint in more/page.tsx). A
 * dashed edge has gaps and no fill inside it, so it is darker than a card's edge: the theme's border would all but
 * vanish on the night background. Note and the Sessions screen's note have the same edge.
 */
const EMPTY_MARK = "grid size-10 shrink-0 place-items-center rounded-full bg-brand-violet/10 text-brand-violet-deep dark:bg-brand-violet/15 dark:text-[#c3b4ff] [&>svg]:size-5";
const EMPTY_FRAME = "flex flex-col items-center gap-3 rounded-2xl border border-dashed border-foreground/20 px-6 py-10";

/**
 * What a list says when it has nothing to show, and where its spinner stands. With an `icon` it is an empty list's
 * note, as under More: the icon in a round mark over the words, in a dashed frame.
 */
export function Hint({ icon, children }: { icon?: ReactNode; children: ReactNode }) {
  return (
    <div data-slot="hint" className={cn("px-4 py-12 text-center text-[15px] leading-6 text-balance text-muted-foreground", icon != null && EMPTY_FRAME)}>
      {icon != null ? (
        <>
          <span aria-hidden="true" className={EMPTY_MARK}>
            {icon}
          </span>
          <p className="max-w-md">{children}</p>
        </>
      ) : (
        children
      )}
    </div>
  );
}

/** One line under a screen's path that says what the screen is for. */
export function Purpose({ children }: { children: ReactNode }) {
  return (
    <p data-slot="purpose" className="-mt-1 max-w-2xl text-[13px] leading-5 text-muted-foreground">
      {children}
    </p>
  );
}

/** A note in the place of something that cannot be shown: a preview of a type the page does not draw. */
export function Note({ children }: { children: ReactNode }) {
  return (
    <p data-slot="note" className="rounded-2xl border border-dashed border-foreground/20 px-4 py-8 text-center text-sm leading-6 text-muted-foreground">
      {children}
    </p>
  );
}

/** A failed request, with a way to ask again. */
export function Problem({ error, onRetry, className }: { error: unknown; onRetry?: () => void; className?: string }) {
  if (!error) return null;
  return (
    <Notice tone="error" role="alert" className={cn("flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between", className)}>
      <div className="min-w-0 [overflow-wrap:anywhere]">{typeof error === "string" ? error : describeError(error)}</div>
      {onRetry ? (
        <Button variant="outline" size="sm" className="min-h-9 shrink-0 rounded-full bg-background/60 px-3.5" onClick={onRetry}>
          Try again
        </Button>
      ) : null}
    </Notice>
  );
}

/**
 * The note over a protected file (state.md §10.4), on the file screen and in the editor. Its words stand on the
 * note's own tint, with no chip of the same tint over it (a violet chip on the violet note reads at 4.4 to 1).
 */
export function ProtectedNote({ children }: { children: ReactNode }) {
  return (
    <Notice tone="info" data-slot="protected-note" className="flex items-start gap-2.5">
      <ShieldCheck aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-brand-violet-deep dark:text-brand-lilac" />
      <p className="min-w-0">
        <strong className="font-semibold">Protected.</strong> {children}
      </p>
    </Notice>
  );
}

/** A line of a menu in a sheet: an action or a link, with its icon first. */
export const MENU_ROW = cn(
  "flex min-h-11 w-full items-center gap-3 rounded-xl px-3 text-left text-[15px] leading-5 font-medium transition-colors hover:bg-accent active:bg-accent dark:hover:bg-input/40 dark:active:bg-input/40",
  "[&>svg]:size-[18px] [&>svg]:shrink-0 [&>svg]:text-muted-foreground",
  FOCUS,
);

/** Why a path is locked, in words (files-api.md §8.6). */
export const LOCK_REASON: Record<string, string> = {
  open_in_app: "open in an app",
  uploading: "uploading",
  agent_writing: "agent writing",
  user: "locked",
  editing: "being edited",
  webdav: "locked over WebDAV",
};

/** Who holds a lock, in words. */
export const LOCK_HOLDER: Record<string, string> = {
  device: "device",
  app_password: "app password",
  web_session: "browser",
  admin: "admin",
};

const CODE = new Set("json yaml yml toml ini xml html htm css js mjs ts tsx jsx py go rs java c h cpp sh rb php sql".split(" "));

/** The icon for an entry of a folder: by its kind, and for a file by what its name says it holds. */
export function entryIcon(e: Pick<Entry, "kind" | "path">): typeof FileIcon {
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
      return CODE.has(extOf(name)) ? FileCode : FileText;
    case "pdf":
      return FileText;
    default:
      return kind.mime === "application/zip" ? FileArchive : FileIcon;
  }
}
