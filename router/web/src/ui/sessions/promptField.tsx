import { useLayoutEffect, type RefObject } from "react";
import { D } from "../../contract.ts";
import { nearLimit } from "../../state/prompt.ts";
import { cn } from "@/lib/utils";

// What a field for a prompt does wherever it stands: in an open session (Composer.tsx) and in a new one (StartForm.tsx).
// "@" and "/" are in useSuggest.tsx, photos and files in Attach.tsx. Enter sends with a mouse at hand (ui/device.ts); on
// a phone it makes a new line, and the button sends.

/** The field is as high as its words, as far as its styles let it: measured before the paint, so no frame shows another height. */
export function useWordsHeight(field: RefObject<HTMLTextAreaElement | null>, words: string): void {
  useLayoutEffect(() => {
    const el = field.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [field, words]);
}

/** Near the hub's limit how much of it is used, and past it why the button is off. */
export function SizeLine({ words, className }: { words: string; className?: string }) {
  const near = nearLimit(words);
  if (!near) return null;
  return (
    <p role={near.over ? "alert" : undefined} data-slot="prompt-size" className={cn("type-label", near.over ? "text-destructive" : "text-muted-foreground", className)}>
      {near.over ? "This is too long to send: " : ""}
      {Math.ceil(near.bytes / 1024)} KB of {D.promptMaxBytes / 1024} KB
    </p>
  );
}
