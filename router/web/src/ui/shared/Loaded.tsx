import { useEffect, useRef, type ReactNode } from "react";
import { useFocusKept } from "../focus.ts";
import { cn } from "@/lib/utils";

/** A skeleton shows itself this long after it took its room (index.css --motion-fast): before that nobody saw one. */
const SEEN_AFTER_MS = 120;

/**
 * Shows `skeleton` while something is on its way, then what came. What replaces a skeleton that was seen fades in; what
 * was there from the start, or came at once, just stands there. `className` is for the wrapper of what came.
 */
export function Loaded({ loading, skeleton, className, children }: { loading: boolean; skeleton: ReactNode; className?: string; children: ReactNode }) {
  const seen = useRef(false);
  useEffect(() => {
    if (!loading) return;
    const t = setTimeout(() => void (seen.current = true), SEEN_AFTER_MS);
    return () => clearTimeout(t);
  }, [loading]);
  // A list that goes with its last row leaves the focus to the words over it.
  const kept = useFocusKept<HTMLDivElement>((el) => el.closest("section")?.querySelector("h2"));
  if (loading) return skeleton;
  return (
    <div ref={kept} data-slot="loaded" className={cn("flex min-w-0 flex-col gap-4", seen.current && "appear", className)}>
      {children}
    </div>
  );
}
