import { cn } from "@/lib/utils";

/**
 * The one count of the app, on Home: how many things need the owner. Its link says it to a screen reader. While Home itself
 * is open the things stand there, and the count is not drawn (`shown`).
 */
export function NavCount({ n, shown, className }: { n: number; shown: boolean; className?: string }) {
  return (
    <span aria-hidden="true" data-slot="nav-count" className={cn("grid h-5 min-w-5 place-items-center rounded-full bg-count px-1.5 type-label font-semibold text-primary-foreground tabular-nums", !shown && "hidden", className)}>
      {n}
    </span>
  );
}
