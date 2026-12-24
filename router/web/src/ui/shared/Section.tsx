import { useId, type ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * A titled part of a screen: a small word over what it is about, "Needs you · 4" in violet, with one link at the right. The
 * title is a heading, and the part is a region of the page under it.
 */
export function Section({
  title,
  count = 0,
  gold = false,
  link,
  aside,
  slot,
  className,
  children,
}: {
  title: ReactNode;
  /** Shown after the title when there is one. */
  count?: number;
  /** For what needs the owner. */
  gold?: boolean;
  /** One link at the right of the title. */
  link?: { label: string; href: string };
  /** Something else at the right, in the link's place. */
  aside?: ReactNode;
  slot?: string;
  className?: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section data-slot={slot} aria-labelledby={id} className={cn("flex min-w-0 flex-col gap-1.5", className)}>
      <div className="flex min-h-6 items-center gap-3">
        <h2 id={id} className={cn("min-w-0 type-label font-semibold", gold ? "text-brand-text" : "text-muted-foreground")}>
          {title}
          {count > 0 ? ` · ${count}` : null}
        </h2>
        {link ? (
          <a href={link.href} className="relative ml-auto shrink-0 rounded-md type-quiet font-medium text-brand-text outline-none after:absolute after:-inset-x-2 after:-inset-y-3 hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50">
            {link.label}
          </a>
        ) : aside ? (
          <div className="ml-auto shrink-0">{aside}</div>
        ) : null}
      </div>
      {children}
    </section>
  );
}
