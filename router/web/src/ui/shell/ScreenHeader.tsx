import type { ReactNode } from "react";
import { ChevronLeft, type LucideIcon } from "lucide-react";
import { Button, buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/**
 * The size of an icon button of the top bar: 44 px on a phone, for a thumb, as every other control there; 40 px from
 * 768 px. Give it to a button of size "icon-lg" in a ScreenHeader.
 */
export const HEADER_ICON = "max-md:size-11";

/**
 * The top bar of a new screen: title, a line under it and actions on the right. `backHref` shows a back arrow on a
 * phone only; wider layouts move between screens with the sidebar. From 768 px the actions end where the page's
 * cards do, 24 px from the edge.
 */
export function ScreenHeader({ title, sub, backHref, children, className }: { title: ReactNode; sub?: ReactNode; backHref?: string; children?: ReactNode; className?: string }) {
  return (
    <header
      data-slot="screen-header"
      className={cn(
        "flex min-h-14 shrink-0 items-center gap-1.5 border-b bg-background px-2 pt-[env(safe-area-inset-top)] pr-[calc(env(safe-area-inset-right)+0.5rem)] pl-[calc(env(safe-area-inset-left)+0.5rem)] md:gap-2 md:px-4 md:pr-6",
        className,
      )}
    >
      {backHref ? (
        <a href={backHref} aria-label="Back" className={cn(buttonVariants({ variant: "ghost", size: "icon-lg" }), HEADER_ICON, "shrink-0 md:hidden")}>
          <ChevronLeft className="size-5" />
        </a>
      ) : null}
      <div className={cn("min-w-0 flex-1 py-2", backHref ? "md:pl-1" : "pl-2 md:pl-1")}>
        <h1 className="truncate text-[17px] leading-6 font-semibold tracking-tight">{title}</h1>
        {sub ? <div className="mt-0.5 flex min-w-0 items-center gap-1.5 text-xs leading-4 text-muted-foreground">{sub}</div> : null}
      </div>
      {children}
    </header>
  );
}

/**
 * An action of the top bar that says what it does where there is room: its icon alone on a phone (`label` is its
 * name), the icon and `word` from 768 px. `primary` is the screen's main action, in violet; another has an outline
 * there, as the app's other plain buttons. With no `word` it is the icon alone at every width, in a circle from
 * 768 px: for an action a button of the page already names in words.
 */
export function HeaderAction({ icon: Icon, label, word, primary = false, onClick }: { icon: LucideIcon; label: string; word?: string; primary?: boolean; onClick: () => void }) {
  return (
    <Button
      data-slot="header-action"
      variant={primary ? "default" : "ghost"}
      size="icon-lg"
      aria-label={label}
      onClick={onClick}
      className={cn(
        HEADER_ICON,
        "shrink-0 md:rounded-full",
        word && "md:w-auto md:gap-2 md:px-4 md:font-semibold",
        primary ? "rounded-full" : "md:border md:bg-background md:shadow-xs dark:md:border-input dark:md:bg-input/30 dark:md:hover:bg-input/50",
      )}
    >
      <Icon className="size-5 md:size-[18px]" />
      {word ? <span className="max-md:hidden">{word}</span> : null}
    </Button>
  );
}
