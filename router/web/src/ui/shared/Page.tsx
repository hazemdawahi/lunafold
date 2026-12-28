import { useId, useState, type ComponentProps, type ReactNode } from "react";
import { Plus, Settings } from "lucide-react";
import { describeError } from "../../api/errors.ts";
import { openNewSession, type NewSessionAt } from "../../state/app.ts";
import { useKeptScroll } from "../hooks.ts";
import { Button, Notice } from "../kit.tsx";
import { currentRoute, screenKey } from "../router.ts";
import { COLUMN_WIDTH, ScreenHeader } from "../shell/ScreenHeader.tsx";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";

// What the screens are built from: a page with its top bar and one scrolling column, a panel, and what could not be loaded,
// on shadcn/ui's Card and Button. Rows stand on the page's own ground: space keeps them apart, no card, no line and no
// tile. The page has no ground either: the shell draws what it stands on (index.css).
//
// Each screen is a size container named "page": what is in it lays itself out by the width the screen has, beside
// the sidebar or an open document, not by the window's width. `@3xl/page:` is a screen of 768 px or more.

/** The ring a control shows while the keyboard is on it. */
export const FOCUS = "outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50";

/** A small button in a row or a notice (36 px): `<Button variant="outline" size="sm" className={SMALL}>`. */
export const SMALL = "min-h-9 rounded-full px-3.5 font-semibold press";

/** A link in running text. */
export const LINK = cn("rounded-sm font-medium text-(--lf-link) underline decoration-current/40 underline-offset-[3px] hover:decoration-current", FOCUS);

/** The root of a screen: the size container "page" and the column the shell expects of a screen. */
export const SCREEN = "@container/page flex min-h-0 min-w-0 flex-1 flex-col text-foreground";

/** The column a screen's content sits in, with the margins of its top bar: 760 px, and room for the tabs at its end. */
export const COLUMN = cn(COLUMN_WIDTH, "flex flex-col gap-4 pt-2 pb-[calc(var(--tabs-room,0px)+2.5rem)] md:gap-5 md:pb-[60px]");

/** A round button at the top of a phone's place: a quiet ground and a thin edge. */
export const ROUND = "grid size-11 shrink-0 place-items-center rounded-full bg-(--bar) text-foreground shadow-[inset_0_0_0_1px_var(--border)] press outline-none focus-visible:ring-[3px] focus-visible:ring-ring/60 [&_svg]:size-5";

/** The gear: what is set once. The page with sessions has it in its sidebar from 768 px; the first screen of the other one shows it at every width (`wide`). */
export function Gear({ wide = false }: { wide?: boolean }) {
  return (
    <a href="#/settings" aria-label="Settings" data-slot="gear" className={cn(ROUND, !wide && "md:hidden")}>
      <Settings aria-hidden="true" strokeWidth={1.8} />
    </a>
  );
}

/** New session on a phone: the round violet button at the right of a place's top bar. The sidebar has it from 768 px. */
export function PlusButton({ at }: { at?: Partial<NewSessionAt> }) {
  return (
    <button
      type="button"
      aria-label="New session"
      data-slot="new-session"
      onClick={() => openNewSession(at)}
      className={cn(ROUND, "bg-primary text-primary-foreground shadow-none hover:bg-(--primary-hover) md:hidden")}
    >
      <Plus aria-hidden="true" strokeWidth={1.8} />
    </button>
  );
}

/**
 * The top bar of a place (Projects, Machines): on a phone the gear at the left, the title in the middle and New session at
 * the right. `children` are the place's own buttons, which show at every width.
 */
export function PlaceHead({ title, sub, plus = true, at, width, children }: { title: ReactNode; sub?: ReactNode; plus?: boolean; at?: Partial<NewSessionAt>; width?: string; children?: ReactNode }) {
  return (
    <ScreenHeader title={title} sub={sub} lead={<Gear />} width={width}>
      {children}
      {plus ? <PlusButton at={at} /> : null}
    </ScreenHeader>
  );
}

/** A screen: the top bar, then one scrolling column. Both are 760 px wide at most, unless `width` says something else. */
export function Page({
  slot,
  title,
  sub,
  place = false,
  plus,
  backHref,
  actions,
  width,
  className,
  children,
}: {
  /** The screen's `data-slot`, for the tests. */
  slot: string;
  title: ReactNode;
  sub?: ReactNode;
  /** One of the three places: its top bar has the gear and New session. */
  place?: boolean;
  /** A place without New session in its top bar. */
  plus?: boolean;
  backHref?: string;
  /** Buttons at the right of the top bar. */
  actions?: ReactNode;
  /** For a page that needs more room than its lines: a class for its widest, "max-w-6xl". */
  width?: string;
  className?: string;
  children: ReactNode;
}) {
  // The list opens where it was left, by the address it had when it showed.
  const [address] = useState(() => screenKey(currentRoute()));
  const scroller = useKeptScroll(address);
  return (
    <div data-slot={slot} className={SCREEN}>
      {place ? (
        <PlaceHead title={title} sub={sub} plus={plus} width={width}>
          {actions}
        </PlaceHead>
      ) : (
        <ScreenHeader title={title} sub={sub} backHref={backHref} up width={width}>
          {actions}
        </ScreenHeader>
      )}
      <div ref={scroller} data-slot="page-scroll" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        {/* What shines over the column's sides (the moon of an empty page) makes the page no wider. */}
        <div className="overflow-x-clip">
          <div data-slot="page-column" className={cn(COLUMN, width, className)}>
            {children}
          </div>
        </div>
      </div>
    </div>
  );
}

/** The surface of a panel of these screens: shadcn/ui's Card in the app's rounding, with an edge that catches the light. */
export const CARD = "min-w-0 gap-3 rounded-(--radius-panel) border-0 p-5 shadow-[shadow:var(--edge)]";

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
          <h2 id={id} className="min-w-0 flex-1 type-title">
            {title}
          </h2>
          {aside}
        </div>
        {children}
      </Card>
    </section>
  );
}

/** What could not be loaded, with a way to ask again. */
export function Failed({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null;
  return (
    <Notice tone="error" role="alert" className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5">
      <div className="min-w-0 flex-1 basis-56">{typeof error === "string" ? error : describeError(error)}</div>
      {onRetry ? (
        <Button variant="outline" size="sm" className={SMALL} onClick={onRetry}>
          Try again
        </Button>
      ) : null}
    </Notice>
  );
}
