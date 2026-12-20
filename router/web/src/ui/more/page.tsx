import { useId, type ComponentProps, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { describeError } from "../../api/errors.ts";
import { Button, Notice, Spinner } from "../kit.tsx";
import type { Tone } from "../sessions/SessionChip.tsx";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";

// What the screens of the Status and More places are built from, in the look of the chat and the list of sessions:
// one scrolling column under the top bar, shadcn/ui cards, rows, and small uppercase titles.
//
// Each screen is a size container named "page": what is in it lays itself out by the width the screen has, beside
// the sidebar or an open document, not by the window's width. `@3xl/page:` is a screen of 768 px or more.

/** The ring a control shows while the keyboard is on it. */
export const FOCUS = "outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50";

/** A small button in a row or a notice (36 px): `<Button variant="outline" size="sm" className={SMALL}>`. */
export const SMALL = "min-h-9 rounded-full px-3.5";

/**
 * The chip of a laptop's or a machine's presence: green while it is there, grey asleep or away. Neither is trouble:
 * gold is for what waits for the owner and red for what failed.
 */
export const PRESENCE_TONE: Record<string, Tone> = { online: "green", sleeping: "muted", offline: "muted" };

/** A link in running text. */
export const LINK = cn("rounded-sm font-medium text-(--lf-link) underline decoration-current/40 underline-offset-[3px] hover:decoration-current", FOCUS);

/** The root of a screen: the size container "page" and the column the shell expects of a screen. */
export const SCREEN = "@container/page flex min-h-0 min-w-0 flex-1 flex-col bg-background text-foreground";

/** The column a screen's content sits in; the screen says how wide it may get. */
export const COLUMN = "mx-auto flex w-full flex-col gap-4 px-3 pt-4 pb-8 pr-[calc(env(safe-area-inset-right)+0.75rem)] pl-[calc(env(safe-area-inset-left)+0.75rem)] md:px-6";

/** A screen with nothing beside its content: the top bar, then one scrolling column as wide as `width` allows. */
export function Page({
  slot,
  title,
  backHref,
  actions,
  width = "max-w-6xl",
  children,
}: {
  /** The screen's `data-slot`, for the tests. */
  slot: string;
  title: ReactNode;
  backHref?: string;
  /** Buttons at the right of the top bar. */
  actions?: ReactNode;
  width?: string;
  children: ReactNode;
}) {
  return (
    <div data-slot={slot} className={SCREEN}>
      <ScreenHeader title={title} backHref={backHref}>
        {actions}
      </ScreenHeader>
      <div data-slot="page-scroll" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className={cn(COLUMN, width)}>{children}</div>
      </div>
    </div>
  );
}

/** The small uppercase title over a group of cards or rows; gold for what waits for the owner. */
export function SectionTitle({ gold = false, className, ...props }: ComponentProps<"h2"> & { gold?: boolean }) {
  return <h2 className={cn("px-1 text-xs font-semibold tracking-[0.12em] uppercase", gold ? "text-amber-700 dark:text-brand-gold" : "text-muted-foreground", className)} {...props} />;
}

/** The surface of a card of these screens: shadcn/ui's Card in the app's rounding and padding. */
export const CARD = "min-w-0 gap-3 rounded-2xl p-3.5 shadow-xs sm:p-4 dark:shadow-none";

/**
 * A card with a heading. It is a region of the page under `label`, or under its heading where no label is given.
 * `aside` sits at the right of the heading.
 */
export function Panel({
  title,
  label,
  aside,
  className,
  children,
  ...props
}: Omit<ComponentProps<"section">, "title"> & { title: ReactNode; label?: string; aside?: ReactNode }) {
  const id = useId();
  return (
    <section aria-label={label} aria-labelledby={label ? undefined : id} className="min-w-0" {...props}>
      <Card className={cn(CARD, className)}>
        <div className="flex min-h-6 items-center gap-2">
          <h2 id={id} className="min-w-0 flex-1 text-[15px] leading-5 font-semibold">
            {title}
          </h2>
          {aside}
        </div>
        {children}
      </Card>
    </section>
  );
}

/** The square an icon sits in at the start of a row or a card, as in the list of sessions. */
export function Tile({ icon: Icon, tone = "violet" }: { icon: LucideIcon; tone?: "violet" | "gold" }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "grid size-10 shrink-0 place-items-center rounded-xl border",
        tone === "violet"
          ? "border-brand-violet/25 bg-brand-violet/10 text-brand-violet-deep dark:border-brand-lilac/30 dark:bg-brand-violet/15 dark:text-[#c3b4ff]"
          : "border-amber-600/30 bg-amber-500/10 text-amber-700 dark:border-brand-gold/35 dark:bg-brand-gold/10 dark:text-brand-gold",
      )}
    >
      <Icon className="size-5" />
    </span>
  );
}

/** The frame of a row: a card of one line, or of two on a phone. */
export const ROW = "flex flex-wrap items-center gap-x-3 gap-y-2.5 rounded-2xl border bg-card px-3.5 py-3 text-card-foreground shadow-xs dark:shadow-none";

/** A list of rows. */
export function List({ className, ...props }: ComponentProps<"ul">) {
  return <ul role="list" data-slot="list" className={cn("flex flex-col gap-2", className)} {...props} />;
}

/**
 * One row of a list: an icon, a title with its chips and a line under it, and the row's buttons. The buttons stand at
 * the right of the row where they fit beside the text in a column of 512 px or more, and on a line of their own under
 * the text in a narrower one, every row alike (as the lists of the Files place), so that the text keeps the row's
 * width on a phone.
 */
export function ListRow({
  icon,
  title,
  meta,
  chips,
  children,
  className,
  ...props
}: Omit<ComponentProps<"li">, "title"> & { icon?: LucideIcon; title: ReactNode; meta?: ReactNode; chips?: ReactNode; children?: ReactNode }) {
  return (
    <li data-slot="list-row" className={cn(ROW, className)} {...props}>
      <div className="flex min-w-0 flex-1 basis-full items-start gap-3 @lg/pane:basis-56">
        {icon ? <Tile icon={icon} /> : null}
        <div className="min-w-0 flex-1 self-center">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span data-slot="list-row-title" className="min-w-0 text-[15px] leading-5 font-semibold [overflow-wrap:anywhere]">
              {title}
            </span>
            {chips}
          </div>
          {meta ? (
            <div data-slot="list-row-meta" className="mt-0.5 text-[13px] leading-5 text-muted-foreground [overflow-wrap:anywhere]">
              {meta}
            </div>
          ) : null}
        </div>
      </div>
      {children ? <div className="ml-auto flex shrink-0 flex-wrap items-center justify-end gap-2">{children}</div> : null}
    </li>
  );
}

/** Names and their values, in two columns. */
export function Facts({ className, ...props }: ComponentProps<"dl">) {
  return <dl data-slot="facts" className={cn("grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm leading-5 [&_dd]:[overflow-wrap:anywhere] [&_dt]:text-muted-foreground", className)} {...props} />;
}

/** The round mark over the words of an empty list. */
const EMPTY_MARK = "grid size-10 shrink-0 place-items-center rounded-full bg-brand-violet/10 text-brand-violet-deep dark:bg-brand-violet/15 dark:text-[#c3b4ff] [&>svg]:size-5";
/**
 * The frame of an empty list, dashed as the note of the Sessions screen when nothing waits. Its edge is darker than a
 * card's: a dashed edge with no fill inside it would all but vanish on the night background in the theme's border.
 */
const EMPTY_FRAME = "flex flex-col items-center gap-3 rounded-2xl border border-dashed border-foreground/20 px-6 py-10";

/**
 * The line in the middle of an empty or a loading list. With an `icon` it is an empty list's note: the icon in a round
 * mark over the words, in a dashed frame.
 */
export function Hint({ icon: Icon, className, children, ...props }: ComponentProps<"div"> & { icon?: LucideIcon }) {
  return (
    <div data-slot="hint" className={cn("px-4 py-12 text-center text-[15px] leading-6 text-balance text-muted-foreground", Icon && EMPTY_FRAME, className)} {...props}>
      {Icon ? (
        <>
          <span aria-hidden="true" className={EMPTY_MARK}>
            <Icon />
          </span>
          <p className="max-w-md">{children}</p>
        </>
      ) : (
        children
      )}
    </div>
  );
}

export function Loading() {
  return (
    <Hint>
      <Spinner />
    </Hint>
  );
}

/** What could not be loaded, with a way to ask again. */
export function Failed({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null;
  return (
    <Notice tone="error" role="alert" className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5">
      <div className="min-w-0 flex-1 basis-56">{typeof error === "string" ? error : describeError(error)}</div>
      {onRetry ? (
        <Button variant="outline" size="sm" className={cn(SMALL, "bg-background/60")} onClick={onRetry}>
          Try again
        </Button>
      ) : null}
    </Notice>
  );
}

/** A choice between a few values that are all in view: one of the buttons is pressed. */
export function Segmented<T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: T;
  options: ReadonlyArray<{ id: T; label: string; icon?: LucideIcon }>;
  onChange: (id: T) => void;
}) {
  return (
    <div role="group" aria-label={label} data-slot="segmented" className="grid auto-cols-fr grid-flow-col gap-1 rounded-2xl bg-muted p-1">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          aria-pressed={value === o.id}
          onClick={() => onChange(o.id)}
          className={cn(
            "flex min-h-10 min-w-0 items-center justify-center gap-2 rounded-xl px-2 text-sm font-semibold text-muted-foreground transition-colors aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm",
            FOCUS,
          )}
        >
          {o.icon ? <o.icon aria-hidden="true" className="size-4 shrink-0" /> : null}
          <span className="truncate">{o.label}</span>
        </button>
      ))}
    </div>
  );
}

/** A value to copy by hand: an address, a password, a link. It is selected as a whole with one tap. */
export function Secret({ label, className, children }: { label: string; className?: string; children: ReactNode }) {
  return (
    <div role="group" aria-label={label} data-slot="secret" className={cn("rounded-xl border bg-muted px-3.5 py-3 font-mono text-[13.5px] leading-6 [overflow-wrap:anywhere] select-all", className)}>
      {children}
    </div>
  );
}
