import { useRef, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { Late } from "../home/motion.tsx";
import { lessMotion } from "../motion.ts";
import { UNDER } from "../shared/rows.tsx";
import { PRESS_ROW, ROW_SIDES, ROW_TEXT } from "./look.ts";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { cn } from "@/lib/utils";

/**
 * A last row of a list that opens more of it in its place (shadcn/ui's Collapsible): "12 more projects", "Archived
 * sessions", "Deleted here". What it opens is drawn only while it is open.
 */
export function Fold({
  title,
  open,
  onOpen,
  slot,
  indent = false,
  children,
}: {
  title: ReactNode;
  open: boolean;
  onOpen: (open: boolean) => void;
  slot?: string;
  /** Its words stand where the names of the list do, after their icons. */
  indent?: boolean;
  children: ReactNode;
}) {
  const root = useRef<HTMLDivElement>(null);
  // A last row opens downwards, out of the window: what it opened comes into view.
  const show = () => {
    if (open) root.current?.scrollIntoView({ block: "nearest", behavior: lessMotion() ? "auto" : "smooth" });
  };
  return (
    <Collapsible ref={root} open={open} onOpenChange={onOpen} data-slot={slot} className="flex min-w-0 flex-col">
      <CollapsibleTrigger className={cn(PRESS_ROW, ROW_TEXT, "group flex min-h-[46px] items-center gap-3 text-left font-medium text-muted-foreground @2xl/page:min-h-11", indent ? UNDER : ROW_SIDES)}>
        <span className="min-w-0 truncate">{title}</span>
        <ChevronDown aria-hidden="true" className="size-4 shrink-0 transition-transform duration-(--motion-base) ease-out-soft group-data-[state=open]:rotate-180" />
      </CollapsibleTrigger>
      <CollapsibleContent onAnimationEnd={(e) => e.target === e.currentTarget && show()} className="overflow-hidden ease-out-soft data-[state=closed]:animate-collapsible-up data-[state=closed]:duration-(--motion-fast) data-[state=open]:animate-collapsible-down data-[state=open]:duration-(--motion-base)">
        {/* They come with the motion of their list, not each by itself. */}
        <Late value={false}>{children}</Late>
      </CollapsibleContent>
    </Collapsible>
  );
}
