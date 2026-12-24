import { useRef, type ReactNode } from "react";
import { ChevronLeft } from "lucide-react";
import { BackLink } from "../shared/BackLink.tsx";
import { OfflineLine } from "../shared/Lines.tsx";
import { usePageName } from "./pageName.ts";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * The size of an icon button of the top bar: 44 px on a phone, for a thumb, as every other control there; 40 px from
 * 768 px. Give it to a button of size "icon-lg" in a ScreenHeader.
 */
export const HEADER_ICON = "max-md:size-11 rounded-full [&_svg:not([class*='size-'])]:size-5";

/** The column of a page and the margins at its sides, for its top bar and for what scrolls under it. */
export const COLUMN_WIDTH = "mx-auto w-full max-w-[calc(var(--column)+2*var(--gutter))] pr-[calc(var(--edge-right)+var(--gutter))] pl-[calc(var(--edge-left)+var(--gutter))]";

/** The arrow back at the start of a top bar: on a phone at one place, whatever the screen. */
export function Back({ href, className }: { href: string; className?: string }) {
  return (
    <BackLink href={href} className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON, "-ml-1.5 shrink-0 text-foreground", className)}>
      <ChevronLeft className="size-5" strokeWidth={1.8} />
    </BackLink>
  );
}

/**
 * The top bar of a screen: title, a line under it and actions on the right. It has no ground and no line: it stands in the
 * thin light at the top edge, and what scrolls fades out under it. On a phone the title is in the middle, between the back
 * arrow (`backHref`) or the gear of a place (`lead`) and the actions; from 768 px it stands at the left edge of the
 * screen's column, and the arrow goes, unless the page has no other way up in view (`up`). `width` is the column's, where
 * it is not the usual one.
 *
 * A `sub` that comes with the screen's data waits as a SkeletonSub, so that the title does not move. Under the bar is the
 * one line that says when the hub cannot be reached. The title takes the focus when the screen before it went with the
 * focus in it (AppShell.tsx).
 */
export function ScreenHeader({
  title,
  sub,
  backHref,
  up = false,
  lead,
  width,
  children,
  className,
}: {
  title: ReactNode;
  sub?: ReactNode;
  backHref?: string;
  up?: boolean;
  lead?: ReactNode;
  width?: string;
  children?: ReactNode;
  className?: string;
}) {
  const heading = useRef<HTMLHeadingElement>(null);
  usePageName(heading);
  return (
    <>
      <header data-slot="screen-header" className={cn("relative z-[2] shrink-0 pt-[env(safe-area-inset-top)]", className)}>
        <div
          className={cn(
            COLUMN_WIDTH,
            // Both sides are as wide as the wider one while there is room for it, so that the title is in the middle.
            "grid grid-cols-[minmax(min-content,1fr)_minmax(0,auto)_minmax(min-content,1fr)] items-center gap-x-2 pt-2 pb-1.5",
            "md:flex md:min-h-[69px] md:gap-x-3 md:pt-[19px]",
            width,
          )}
        >
          <div className={cn("flex min-h-11 min-w-11 items-center md:min-w-0", !(backHref && up) && "md:hidden")}>
            {backHref ? <Back href={backHref} className="md:-ml-3" /> : lead}
          </div>
          <div className={cn("min-w-0 max-md:text-center md:flex-1", backHref && up && "md:-ml-3")}>
            <h1 ref={heading} tabIndex={-1} className="truncate type-title tracking-[-0.008em] outline-none md:type-big">
              {title}
            </h1>
            {sub ? <div className="flex min-h-4 min-w-0 items-center gap-1.5 type-label text-muted-foreground max-md:justify-center md:min-h-5 md:type-quiet">{sub}</div> : null}
          </div>
          <div className="flex min-w-0 shrink-0 items-center justify-end gap-1 md:gap-2">{children}</div>
        </div>
      </header>
      <OfflineLine />
    </>
  );
}
