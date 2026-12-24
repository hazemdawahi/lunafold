import { useEffect, useRef, useState, type ReactNode } from "react";
import { useHubWay, useKeptScroll } from "../hooks.ts";
import { currentRoute, screenKey } from "../router.ts";
import { MoonLine } from "../shared/Ground.tsx";
import { OfflineLine } from "../shared/Lines.tsx";
import { Gear, PlusButton, SCREEN } from "../shared/Page.tsx";
import { usePageName } from "../shell/pageName.ts";
import { Back, COLUMN_WIDTH } from "../shell/ScreenHeader.tsx";
import { useSlide } from "./motion.tsx";
import { cn } from "@/lib/utils";

/** So far the page has gone under the phone's head: nothing under it takes a tap, and its title comes once the big line has gone. */
const UNDER_PX = 14;
const PAST_PX = 66;

/**
 * How high the head is (index.css: what has gone under it does not show): on a phone the row of buttons, and under it the
 * line that says the hub cannot be reached. A laptop has only that line.
 */
const HEAD = "[--head:calc(env(safe-area-inset-top)+58px)] group-data-offline/frame:[--head:calc(env(safe-area-inset-top)+92px)] md:[--head:0px] md:group-data-offline/frame:[--head:34px]";

/**
 * A screen that begins with the one big line and the moon, which scroll with the page. On a phone its buttons stay at the
 * top: the gear and New session on Home, the arrow back (`backHref`) elsewhere. From 768 px both are in the sidebar, and
 * there is no bar at all.
 */
export function MoonFrame({ slot, line, backHref, plus = false, children }: { slot: string; line: string; backHref?: string; plus?: boolean; children: ReactNode }) {
  const [address] = useState(() => screenKey(currentRoute()));
  const scroller = useKeptScroll(address);
  const frame = useRef<HTMLDivElement>(null);
  const page = useSlide<HTMLDivElement>();
  const says = useHubWay() !== "there";
  usePageName(line);
  useEffect(() => {
    const [el, box] = [scroller.current, frame.current];
    if (!el || !box) return;
    const note = () => {
      box.toggleAttribute("data-under", el.scrollTop > UNDER_PX);
      box.toggleAttribute("data-past", el.scrollTop > PAST_PX);
    };
    note();
    el.addEventListener("scroll", note, { passive: true });
    return () => el.removeEventListener("scroll", note);
  }, [scroller]);
  return (
    <div ref={frame} data-slot={slot} data-offline={says || undefined} className={cn(SCREEN, "group/frame relative overflow-hidden")}>
      <div data-slot="moon-head" className="pointer-events-none absolute inset-x-0 top-0 z-10 max-md:group-data-under/frame:pointer-events-auto">
        <div className="grid grid-cols-[44px_minmax(0,1fr)_44px] items-center gap-2 pt-[calc(env(safe-area-inset-top)+8px)] pr-[calc(var(--edge-right)+var(--gutter))] pb-1.5 pl-[calc(var(--edge-left)+var(--gutter))] md:hidden [&>a]:pointer-events-auto [&>button]:pointer-events-auto">
          {backHref ? <Back href={backHref} /> : <Gear />}
          <b aria-hidden="true" className="truncate text-center type-title opacity-0 transition-opacity duration-(--motion-base) group-data-past/frame:opacity-100">
            {line}
          </b>
          {plus ? <PlusButton /> : null}
        </div>
        <div className="pointer-events-auto">
          <OfflineLine />
        </div>
      </div>
      {/* What moves on Home moves by itself (motion.tsx): the browser must not move the page a second time. */}
      <div ref={scroller} data-slot="page-scroll" className={cn("relative min-h-0 flex-1 overflow-y-auto overscroll-contain [overflow-anchor:none]", HEAD)}>
        {/* The moon's light goes past the edge of a phone, and nothing scrolls sideways for it. */}
        <div className="overflow-x-clip">
          <div
            className={cn(
              COLUMN_WIDTH,
              "pt-[calc(env(safe-area-inset-top)+80px)] pb-[calc(var(--tabs-room,0px)+2.5rem)] group-data-offline/frame:pt-[calc(env(safe-area-inset-top)+114px)] md:pt-[92px] md:pb-[60px] md:group-data-offline/frame:pt-[92px] md:[@media(height<=640px)]:pt-12",
            )}
          >
            {/* All of it makes room for the line that says the hub cannot be reached. */}
            <div ref={page}>
              <header data-slot="screen-header">
                <MoonLine>{line}</MoonLine>
              </header>
              {children}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
