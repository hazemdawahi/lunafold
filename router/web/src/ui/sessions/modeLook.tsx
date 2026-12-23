import { List, Pencil, Shield, ShieldCheck, Zap, type LucideIcon } from "lucide-react";
import { BYPASS } from "../../state/agentMode.ts";
import { TONES } from "./SessionChip.tsx";
import { cn } from "@/lib/utils";

// How the permission modes look: a mark for each, and gold for Bypass permissions, in which nothing asks.

const MARKS = new Map<string | null, LucideIcon>([
  ["acceptEdits", Pencil],
  ["plan", List],
  ["auto", ShieldCheck],
  [BYPASS, Zap],
]);

/** The mode's mark; a mode this page does not know has the shield of the mode that asks. */
export function ModeMark({ mode, className }: { mode: string | null; className?: string }) {
  const Mark = MARKS.get(mode) ?? Shield;
  return <Mark aria-hidden="true" className={className} />;
}

/** The mark in a square of its own, in a list of modes and on the card of one. */
export function ModeTile({ mode, className }: { mode: string; className?: string }) {
  return (
    <span aria-hidden="true" data-slot="mode-tile" className={cn("grid size-8 shrink-0 place-items-center rounded-lg border [&>svg]:size-4", mode === BYPASS ? TONES.gold : TONES.violet, className)}>
      <ModeMark mode={mode} />
    </span>
  );
}
