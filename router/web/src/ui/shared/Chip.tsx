import type { ComponentProps, ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import type { ChipWords, Tone } from "../../state/words.ts";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

// Small words. A Chip says something in a word and does nothing: no frame, no ground, no dot. A ChipButton opens
// something: a word with an arrow, 44 px high to a finger.

export type { Tone } from "../../state/words.ts";

/** The colour of a word: violet where it needs the owner, red where something failed. Every other state is quiet. */
export const TONES: Record<Tone, string> = {
  gold: "text-brand-text",
  violet: "text-muted-foreground",
  red: "text-destructive",
  green: "text-muted-foreground",
  muted: "text-muted-foreground",
};

export function Chip({ tone = "muted", className, children }: { tone?: Tone; className?: string; children: ReactNode }) {
  return (
    <Badge variant="ghost" data-tone={tone} className={cn("rounded-sm border-0 px-0 py-0 type-quiet font-normal transition-colors duration-(--motion-fast)", TONES[tone], className)}>
      {children}
    </Badge>
  );
}

/** A chip from its words (state/words.ts); nothing for none. */
export function WordsChip({ words, className }: { words: ChipWords | null; className?: string }) {
  if (!words) return null;
  return (
    <Chip tone={words.tone} className={className}>
      {words.text}
    </Chip>
  );
}

/** A word that opens a list (Pick.tsx). `aria-expanded` shows it open. */
export function ChipButton({ className, children, ...props }: ComponentProps<"button">) {
  return (
    <button
      type="button"
      data-slot="chip-button"
      className={cn(
        "relative inline-flex h-10 max-w-full min-w-0 items-center gap-[7px] rounded-full px-3 type-row font-medium text-muted-foreground outline-none press after:absolute after:inset-x-0 after:-inset-y-0.5 hover:bg-accent hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/60 disabled:opacity-60 aria-expanded:bg-accent aria-expanded:text-foreground max-md:h-11 [&>svg]:size-[18px] [&>svg]:shrink-0",
        className,
      )}
      {...props}
    >
      <span className="truncate">{children}</span>
      <ChevronDown aria-hidden="true" className="size-4!" />
    </button>
  );
}
