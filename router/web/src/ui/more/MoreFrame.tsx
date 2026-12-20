import { useEffect, useRef, type ReactNode } from "react";
import { ChevronRight, Fingerprint, Globe, KeyRound, Laptop, SlidersHorizontal, SquareArrowOutUpRight, type LucideIcon } from "lucide-react";
import { ScreenHeader } from "../shell/ScreenHeader.tsx";
import { COLUMN, FOCUS, ROW, SCREEN, Tile } from "./page.tsx";
import { cn } from "@/lib/utils";

// The frame of the More place. On a phone it is one screen at a time: the menu (MoreScreen.tsx), and each screen
// with a back arrow to it. Where the screen is 672 px wide or more (beside the sidebar, from a 768 px window) the
// menu stands beside the open screen as a rail, so the way to the other screens and back is always in view.

export type MoreSection = "settings" | "app-passwords" | "opened" | "devices" | "passkeys" | "web-sessions";

export const MORE_SECTIONS: ReadonlyArray<{ id: MoreSection; href: string; icon: LucideIcon; title: string; meta: string }> = [
  { id: "settings", href: "#/more/settings", icon: SlidersHorizontal, title: "Settings", meta: "Daily cloud budget, time limits, file history" },
  { id: "app-passwords", href: "#/more/app-passwords", icon: KeyRound, title: "Connect a file app", meta: "App passwords for WebDAV" },
  { id: "opened", href: "#/more/opened", icon: SquareArrowOutUpRight, title: "Opened in other apps", meta: "Replace files with your edited versions" },
  { id: "devices", href: "#/more/devices", icon: Laptop, title: "Devices", meta: "Laptops and the cloud machine" },
  { id: "passkeys", href: "#/more/passkeys", icon: Fingerprint, title: "Passkeys", meta: "Add, rename or delete" },
  { id: "web-sessions", href: "#/more/web-sessions", icon: Globe, title: "Signed-in browsers", meta: "Sign out other browsers" },
];

/**
 * The rail is built again with every screen of the place. A link of it that was just used hands the focus to its
 * successor in the next screen's rail, so the keyboard stays where it was instead of going back to the page's start.
 */
let handOver: { to: MoreSection; at: number } | null = null;
const HAND_OVER_MS = 3000;

function Rail({ active }: { active: MoreSection | null }) {
  const current = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    const h = handOver;
    handOver = null;
    if (h && h.to === active && performance.now() - h.at < HAND_OVER_MS) current.current?.focus({ preventScroll: true });
  }, [active]);
  return (
    <nav aria-label="More" data-slot="more-rail" className="hidden w-56 shrink-0 flex-col gap-0.5 overflow-y-auto border-r px-2 py-3 @2xl/page:flex @5xl/page:w-64 @5xl/page:px-3">
      {MORE_SECTIONS.map((s) => (
        <a
          key={s.id}
          ref={s.id === active ? current : undefined}
          href={s.href}
          aria-current={s.id === active ? "page" : undefined}
          onClick={() => {
            handOver = s.id === active ? null : { to: s.id, at: performance.now() };
          }}
          className={cn(
            "flex min-h-10 items-center gap-2.5 rounded-xl px-2.5 py-2 text-sm leading-5 font-medium text-foreground/80 transition-colors hover:bg-accent/60 hover:text-foreground aria-[current=page]:bg-accent aria-[current=page]:text-accent-foreground",
            FOCUS,
          )}
        >
          <s.icon aria-hidden="true" className="size-[18px] shrink-0 text-muted-foreground" />
          <span className="min-w-0 truncate">{s.title}</span>
        </a>
      ))}
    </nav>
  );
}

/** The menu as the phone shows it, one row for each screen of the place. Hidden where the rail shows. */
export function MoreMenu() {
  return (
    <nav aria-label="More" data-slot="more-menu" className="flex flex-col gap-2 @2xl/page:hidden">
      {MORE_SECTIONS.map((s) => (
        <a key={s.id} href={s.href} className={cn(ROW, "min-h-16 flex-nowrap transition-colors hover:bg-accent/60 active:bg-accent", FOCUS)}>
          <Tile icon={s.icon} />
          <span className="min-w-0 flex-1">
            <span className="block truncate text-[15px] leading-5 font-semibold">{s.title}</span>
            <span className="mt-0.5 block truncate text-[13px] leading-5 text-muted-foreground">{s.meta}</span>
          </span>
          <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        </a>
      ))}
    </nav>
  );
}

/**
 * A screen of the More place: the top bar, the rail where there is room for it, and the screen's content in a
 * scrolling column. The content is a size container named "pane": `@2xl/pane:` is a column of 672 px or more.
 */
export function MoreFrame({
  slot,
  title,
  active,
  actions,
  children,
}: {
  /** The screen's `data-slot`, for the tests. */
  slot: string;
  title: ReactNode;
  /** The open screen; null is the menu itself. */
  active: MoreSection | null;
  /** Buttons at the right of the top bar. */
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div data-slot={slot} className={SCREEN}>
      <ScreenHeader title={title} backHref={active ? "#/more" : undefined}>
        {actions}
      </ScreenHeader>
      <div className="flex min-h-0 flex-1">
        <Rail active={active} />
        <div className="@container/pane flex min-h-0 min-w-0 flex-1 flex-col">
          <div data-slot="page-scroll" className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
            <div className={cn(COLUMN, "max-w-4xl")}>{children}</div>
          </div>
        </div>
      </div>
    </div>
  );
}
