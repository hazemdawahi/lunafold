import { useEffect, useRef, type ComponentProps, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import "../../look.css";
import { focusIsLost, useFocusKept } from "../focus.ts";
import { Late, SOON, useGlide, useJoined, useSlide } from "../home/motion.tsx";
import { ActionButton } from "../kit.tsx";
import { QUIET_TEXT } from "./RackWaiting.tsx";
import { cn } from "@/lib/utils";

export { BONE, QUIET_TEXT, SkeletonRack } from "./RackWaiting.tsx";

// Calm rows on the page's own ground, without a card, a tile or a line between them: the machines, the pages of
// Settings. Space keeps them apart. A row has a round mark, a name with one short fact, and what is to say about it now:
// under the name on a phone, in a column of its own where the screen has 672 px. The whole row is one link, and its one
// action is a word at the right.

/** Gold: something is being made there right now. */
const GOLD = "border-transparent bg-(--gold) text-(--gold-ink) ring-4 ring-[color-mix(in_srgb,var(--gold)_24%,transparent)]";

/** The round mark at the start of a row. `on` is gold; `empty` is the one of a row that adds something. */
export function Disc({ icon: Icon, on = false, empty = false, className }: { icon: LucideIcon; on?: boolean; empty?: boolean; className?: string }) {
  return (
    <span
      aria-hidden="true"
      data-slot="disc"
      data-on={on || undefined}
      className={cn("grid size-11 shrink-0 place-items-center rounded-full border transition-colors duration-(--motion-base)", on ? GOLD : empty ? "text-muted-foreground" : "bg-(--bar) text-muted-foreground", className)}
    >
      <Icon className="size-5" strokeWidth={1.8} />
    </span>
  );
}

/**
 * A list whose rows make room for each other: one that gets another place is seen to go there, and one that joins the
 * others fades in among them (home/motion.tsx). A row that can do so has a name of its own in the list, its `data-part`.
 */
export function Rows({ className, children, ...props }: ComponentProps<"ul">) {
  const { list, node } = useGlide<HTMLUListElement>();
  // A row that goes with the button that was pressed in it leaves the focus to the list.
  useFocusKept(undefined, node);
  const there = useRef(false);
  useEffect(() => void (there.current = true), []);
  return (
    <ul ref={list} role="list" className={cn("relative flex min-w-0 flex-col", className)} {...props}>
      <Late value={there.current}>{children}</Late>
    </ul>
  );
}

export function Rack({ label, ...props }: ComponentProps<"ul"> & { label?: string }) {
  return <Rows aria-label={label} data-slot="rack" {...props} />;
}

/** What stands under a list goes along with it: when a row comes or goes, it is seen to go to its new place too. */
export function UnderRows({ className, ...props }: ComponentProps<"div">) {
  return <div ref={useSlide<HTMLDivElement>()} data-slot="under-rows" className={cn("min-w-0", className)} {...props} />;
}

/** The page of a row that was open a moment ago: on the way back the row has the focus again. */
let left: { href: string; at: number } | null = null;
const JUST_LEFT_MS = 1000;

/** For a page that a row opens (`href` is the row's): whoever goes back with the keyboard goes on from that row. */
export function useRowPage(href: string): void {
  useEffect(() => () => void (left = { href, at: performance.now() }), [href]);
}

function useWayBack(href: string | undefined) {
  const link = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    if (!href || left?.href !== href) return;
    const fresh = performance.now() - left.at < JUST_LEFT_MS;
    left = null;
    if (fresh && focusIsLost()) link.current?.focus({ preventScroll: true });
  }, [href]);
  return link;
}

/** The link of a row's name covers the whole row, its words too, and only the row's own buttons stand over it. */
const ROW_LINK = "min-w-0 truncate rounded-sm text-left outline-none after:absolute after:inset-0 after:z-[1] after:rounded-2xl focus-visible:after:ring-[3px] focus-visible:after:ring-ring/50";

export function RackRow({
  slot = "rack-row",
  part,
  region,
  icon,
  on = false,
  empty = false,
  name,
  heading = false,
  dim = false,
  beside,
  fact,
  line,
  below,
  href,
  onOpen,
  action,
  className,
  ...props
}: Omit<ComponentProps<"li">, "onClick"> & {
  slot?: string;
  /** Its name among the rows of its list, for one that can come, go or get another place. */
  part?: string;
  /** The row is a part of the page under this name: a machine. */
  region?: string;
  icon: LucideIcon;
  on?: boolean;
  empty?: boolean;
  name: ReactNode;
  /** The name is a heading of the page. */
  heading?: boolean;
  /** The name steps back: what it names is not there. */
  dim?: boolean;
  /** A small button right after the name, that changes the name. */
  beside?: ReactNode;
  /** One short fact beside the name. */
  fact?: ReactNode;
  /** What is to say about it now. */
  line?: ReactNode;
  /** Under both, as wide as the row from the name on: a notice. */
  below?: ReactNode;
  href?: string;
  /** For a row that opens a sheet. */
  onOpen?: () => void;
  /** The row's own button; null keeps its place, so that the lines of a list stand under each other. */
  action?: ReactNode;
}) {
  const back = useWayBack(href);
  // Its own button can go when it is pressed, as "Stop" does with a server: a keyboard's place in the list stays in this row.
  const row = useFocusKept<HTMLLIElement>((el) => el.querySelector<HTMLElement>("[data-row-link]"));
  const joined = useJoined();
  const Name = heading ? "h2" : "span";
  const Row = region ? "section" : "div";
  return (
    <li ref={row} data-slot={slot} data-part={part} className={cn(joined && SOON, className)} {...props}>
      <Row aria-label={region} className={cn("relative isolate -mx-2 rounded-2xl px-2 py-3 press-row md:-mx-3 md:px-3", (href || onOpen) && "hover:bg-accent")}>
        {/* The mark, the words and the button stand on one line, whatever hangs under them. */}
        <div className="flex min-h-[52px] items-center gap-4">
          <Disc icon={icon} on={on} empty={empty} />
          {/* Side by side the words stand on the line of the name. */}
          <div className="min-w-0 flex-1 @2xl/page:grid @2xl/page:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)] @2xl/page:items-baseline @2xl/page:gap-x-4">
            {/* A fact that does not fit beside the name goes under it: a card's name is long, and its last letters tell it from the next one. */}
            <div className={cn("flex min-w-0 items-baseline gap-x-2.5", fact && "flex-wrap")}>
              <Name data-slot="row-name" className={cn("flex min-w-0 transition-colors duration-(--motion-fast)", empty ? "type-row font-medium" : "type-title", dim && "text-muted-foreground")}>
                {href ? (
                  <a ref={back} href={href} data-row-link className={ROW_LINK}>
                    {name}
                  </a>
                ) : onOpen ? (
                  <button type="button" data-row-link onClick={onOpen} className={ROW_LINK}>
                    {name}
                  </button>
                ) : (
                  <span className="min-w-0 truncate">{name}</span>
                )}
              </Name>
              {beside ? <span className="relative z-[2] flex shrink-0 self-center">{beside}</span> : null}
              {fact ? <span className={cn(QUIET_TEXT, "max-w-full truncate")}>{fact}</span> : null}
            </div>
            {line ? (
              <div data-slot="row-line" className={cn(QUIET_TEXT, "relative min-w-0 tabular-nums")}>
                {line}
              </div>
            ) : null}
          </div>
          {action === undefined ? null : <div className={cn("relative z-[2] shrink-0 justify-end @2xl/page:flex @2xl/page:min-w-16", action ? "flex" : "hidden")}>{action}</div>}
        </div>
        {/* Under the words, from where the name starts to the row's end; the gold line, which comes and goes, has its room. */}
        {below ? (
          <div data-slot="row-below" className="mt-3 pl-[60px] @2xl/page:mt-1.5">
            {below}
          </div>
        ) : null}
      </Row>
    </li>
  );
}

const WORD = "-mr-3 type-row inline-flex min-h-11 shrink-0 items-center justify-center gap-2 rounded-full px-3 font-semibold outline-none press hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/50 disabled:opacity-55 md:min-h-10";
const WORD_TONES = { quiet: "text-muted-foreground hover:text-foreground", main: "text-brand-text", danger: "text-destructive" };

/** An action that is a word: "Stop", "Sign out". It runs once at a time and says when it fails, as ActionButton does. */
export function WordButton({ tone = "quiet", className, ...props }: Omit<ComponentProps<typeof ActionButton>, "variant" | "size" | "block"> & { tone?: keyof typeof WORD_TONES }) {
  return <ActionButton className={cn(WORD, WORD_TONES[tone], className)} {...props} />;
}
