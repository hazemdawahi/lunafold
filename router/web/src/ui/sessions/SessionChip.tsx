import type { ReactNode } from "react";
import type { SessionSummary } from "../../contract.ts";
import { STATE_LABEL } from "../../state/sessions.ts";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";

// Small status chips of the new screens, in the landing page's tones: gold for what needs the owner, violet for work
// in progress, red for trouble.

export type Tone = "gold" | "violet" | "red" | "green" | "muted";

export const TONES: Record<Tone, string> = {
  gold: "border-amber-600/35 bg-amber-500/10 text-amber-800 dark:border-brand-gold/40 dark:bg-brand-gold/10 dark:text-brand-gold",
  violet: "border-brand-violet/35 bg-brand-violet/10 text-brand-violet-deep dark:border-brand-lilac/45 dark:bg-brand-violet/20 dark:text-[#cfc3ff]",
  // A shade darker than the light theme's red, which reads at 4.45 to 1 on its own tint.
  red: "border-destructive/40 bg-destructive/10 text-[#b02a42] dark:text-destructive",
  green: "border-emerald-600/35 bg-emerald-500/10 text-emerald-700 dark:border-emerald-400/40 dark:text-emerald-300",
  muted: "border-border bg-muted text-muted-foreground",
};

export function Chip({ tone = "muted", pulse = false, className, children }: { tone?: Tone; pulse?: boolean; className?: string; children: ReactNode }) {
  return (
    <Badge variant="outline" data-tone={tone} className={cn("gap-1.5 text-[11.5px] leading-4 font-semibold", TONES[tone], className)}>
      {pulse ? <span aria-hidden="true" className="size-1.5 rounded-full bg-current motion-safe:animate-pulse" /> : null}
      {children}
    </Badge>
  );
}

const STATE_TONE: Record<string, Tone> = { running: "violet", awaiting_permission: "gold", handoff: "violet", paused: "muted", error: "red", idle: "muted" };

/** A chip that fits a line of small text: 18 px high, as in the sidebar under a session's title. */
export const COMPACT_CHIP = "py-0 px-1.5 text-[11px] leading-4";

/** The session's state; in lists an idle session shows no chip, and open requests count first. */
export function SessionChip({
  s,
  showIdle = false,
  countWaiting = false,
  className,
}: {
  s: Pick<SessionSummary, "state" | "pendingInputs"> & Partial<Pick<SessionSummary, "pausedReason" | "wantedAgentModeId">>;
  showIdle?: boolean;
  countWaiting?: boolean;
  className?: string;
}) {
  if (countWaiting && s.pendingInputs > 0)
    return (
      <Chip tone="gold" className={className}>
        {s.pendingInputs} waiting
      </Chip>
    );
  if (s.pausedReason === "trust_needed")
    return (
      <Chip tone="gold" className={className}>
        {STATE_LABEL.awaiting_permission}
      </Chip>
    );
  if (s.state === "idle" && !showIdle) return null;
  return (
    <Chip tone={STATE_TONE[s.state] ?? "muted"} pulse={s.state === "running"} className={className}>
      {/* A session that gets an agent for the mode the owner picked goes nowhere else (modes.md §6.1). */}
      {s.state === "handoff" && s.wantedAgentModeId ? "Changing mode" : (STATE_LABEL[s.state] ?? s.state)}
    </Chip>
  );
}
