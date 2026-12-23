import { useEffect, useRef, useState } from "react";
import { ChevronDown, LoaderCircle } from "lucide-react";
import { D, type SessionDetail, type SessionSummary } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { unlockName } from "../../auth/passkeys.ts";
import { withOwnerYes, withStepUp } from "../../auth/stepUp.ts";
import { BYPASS, canSetAgentMode, currentModeId, modeChangeProblem, modeLabel, modeNeedsStepUp, needsYes, offeredModes, shownModeId, startMode, yesStands } from "../../state/agentMode.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { useStore } from "../../state/store.ts";
import { reportError } from "../kit.tsx";
import { ModeMark, ModeTile } from "./modeLook.tsx";
import { isTurnRunning } from "./SessionActions.tsx";
import { TONES } from "./SessionChip.tsx";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";

type Session = SessionSummary & Partial<Pick<SessionDetail, "agentModes">>;

interface Pending {
  mode: string;
  /** `updatedAt` of the session in the router's answer; null until the answer is in. */
  since: number | null;
  /** True when a device held the session at the answer: it applies the mode now. */
  held: boolean;
  /** The newest "Mode not changed" notice of the chat when the pick was made. */
  refusalBefore: string | null;
}

/**
 * When a pick that no agent runs in yet applies; null when the session's machine changes the mode of its agent now. An
 * agent serves Auto mode and Bypass permissions only when it was opened for them, so a pick of one can wait for the
 * next agent (modes.md §6.1).
 */
function applies(s: Session, mode: string): string | null {
  if (s.lease !== null && !needsYes(mode)) return null;
  return s.lease !== null && isTurnRunning(s) ? "applies at Claude's next question or when this reply ends" : "applies with the next message";
}

/** The chip in gold: this session runs in Bypass permissions, where nothing asks. */
const GOLD = cn(TONES.gold, "font-semibold hover:bg-amber-500/20 hover:text-amber-800 dark:hover:bg-brand-gold/20 dark:hover:text-brand-gold");

/**
 * The agent's permission mode in the chat header (files-api.md §10.9, D-143). It is a picker for a session the router
 * takes a change for now (`canSetAgentMode`); otherwise it names the mode and changes nothing. The chosen mode is the
 * owner's pick that no agent runs in yet, else the agent's. The first pick ever of Auto mode or Bypass permissions
 * opens a card first (auth.md §4.5). `refusal` is the chat's newest "Mode not changed" notice, the device's word when
 * it refused a pick.
 */
export function ModePicker({ session, refusal = null }: { session: Session; refusal?: { key: string; text: string } | null }) {
  const yes = useStore(app, (s) => yesStands(s.status, session.agent));
  const startsIn = useStore(app, (s) => startMode(s.status?.settings));
  const current = currentModeId(session);
  const wanted = session.wantedAgentModeId ?? null;
  const [pending, setPending] = useState<Pending | null>(null);
  const picks = useRef(0);
  const refusalNow = useRef(refusal);
  refusalNow.current = refusal;
  const sessionNow = useRef(session);
  sessionNow.current = session;

  // "Changing…" ends when the agent runs in the pick. With no device holding the session, or none any more, it ends when
  // the router shows the kept pick. It also ends when, in a session newer than the router's answer, the router no longer
  // wants the pick: the device refused it (its notice is in the chat) or the session moved where it does not apply.
  useEffect(() => {
    if (pending === null || pending.since === null) return;
    if (current === pending.mode || (session.lease === null && wanted === pending.mode)) {
      setPending(null);
      return;
    }
    if (wanted !== pending.mode && session.updatedAt > pending.since) {
      setPending(null);
      const before = pending.refusalBefore;
      // The notice reaches the chat with the change, drawn at the next frame; it may be far below what is in view.
      window.setTimeout(() => {
        const r = refusalNow.current;
        toast(r && r.key !== before ? `Mode not changed. ${escapeRemote(r.text)}` : "The mode was not changed.", "info", 7000);
      }, 250);
    }
  }, [pending, current, wanted, session.lease, session.updatedAt]);
  useEffect(() => {
    if (pending === null || pending.since === null) return;
    const t = window.setTimeout(() => {
      setPending(null);
      const s = sessionNow.current;
      // A pick with no holder waits for the next message by design, and `choose` said so. A session on its way to its
      // next agent gets the mode there.
      if (!pending.held || s.state === "handoff") return;
      const when = applies(s, pending.mode);
      toast(when ? `${modeLabel(pending.mode)} ${when}.` : "The mode has not changed yet. The session's machine may be busy or away.");
    }, needsYes(pending.mode) ? D.modeKeptWaitMs : D.modeChangeWaitMs);
    return () => window.clearTimeout(t);
  }, [pending]);

  const shown = shownModeId(session);
  const label = modeLabel(shown);
  // Also while the owner has picked another mode and the machine that holds the session has not left Bypass permissions yet.
  const bypass = shown === BYPASS || (current === BYPASS && session.lease !== null);
  if (!canSetAgentMode(session)) {
    if (!label) return null;
    // Not a control: a phone's header has room for the mark alone, wider screens name the mode.
    return (
      <Badge variant="outline" data-slot="mode-label" title="Permission mode of this session" className={cn("h-8 gap-1.5 px-2.5 text-[13px] text-muted-foreground [&>svg]:size-4", bypass && TONES.gold)}>
        <ModeMark mode={shown} />
        <span className="sr-only">Mode: </span>
        <span className="max-sm:sr-only">{label}</span>
      </Badge>
    );
  }

  const choose = async (mode: string) => {
    if (mode === (pending?.mode ?? shown)) return;
    // Two picks in a row end in the second: the router applies them in order, and only the newest answer counts here.
    const n = ++picks.current;
    const send = () => {
      setPending({ mode, since: null, held: true, refusalBefore: refusal?.key ?? null });
      return withStepUp(() => sessionsApi.setAgentMode(session.sessionId, mode), {
        reason: "Change the mode of a session on your laptop",
        maxAgeMs: D.stepUpApproveMaxAgeMs,
        precheck: modeNeedsStepUp(mode, session, yesStands(app.get().status, session.agent)),
      });
    };
    try {
      const res = await withOwnerYes(mode, send);
      if (n !== picks.current) return;
      const held = res.session.lease !== null;
      // No device holds the session: the router keeps the pick and the next one takes it before the prompt.
      if (!held && res.session.agentModeId !== mode) toast(`${modeLabel(mode) ?? mode} applies with the next message.`);
      setPending({ mode, since: res.session.updatedAt, held, refusalBefore: refusal?.key ?? null });
    } catch (e) {
      if (n !== picks.current) return;
      setPending(null);
      const problem = modeChangeProblem(e);
      if (problem) toast(problem, "error", 7000);
      else reportError(e);
    }
  };

  const busy = pending !== null;
  const waits = !busy && wanted !== null && wanted !== current;
  const when = waits ? applies(session, wanted) : null;
  const note = !waits ? null : when ? `${label ?? wanted} ${when}.` : `Waiting for the session's machine to switch to ${label ?? wanted}.`;
  const gold = bypass && !busy;
  const unlock = unlockName();
  const name = busy
    ? `Mode: changing to ${modeLabel(pending.mode) ?? pending.mode}. Change mode`
    : `Mode: ${label ?? "not set"}${waits ? `, ${when ?? "not applied yet"}` : ""}. Change mode`;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          data-slot="mode-picker"
          data-state-change={busy ? "changing" : waits ? "waiting" : undefined}
          data-tone={gold ? "gold" : undefined}
          variant="outline"
          size="sm"
          aria-busy={busy}
          aria-label={name}
          className={cn("h-9 shrink-0 gap-1.5 rounded-full px-2.5 text-[13px] sm:px-3", gold && GOLD)}
        >
          {busy ? <LoaderCircle aria-hidden="true" className="size-4 text-brand-violet motion-safe:animate-spin dark:text-brand-lilac" /> : <ModeMark mode={shown} className={cn("size-4", !gold && "text-brand-violet dark:text-brand-lilac")} />}
          <span className="max-sm:sr-only">{busy ? "Changing…" : (label ?? "Mode")}</span>
          <ChevronDown aria-hidden="true" className="size-3.5 opacity-70" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" collisionPadding={12} className="w-96 max-w-[calc(100vw-1.5rem)] rounded-2xl p-1.5">
        <DropdownMenuLabel className="px-2.5 pt-2 pb-0 text-base leading-6 font-semibold">Permission mode</DropdownMenuLabel>
        <p className="px-2.5 pb-2 text-[13px] leading-5 text-muted-foreground">For this session, from now on.</p>
        <DropdownMenuRadioGroup value={pending?.mode ?? shown ?? ""} onValueChange={(id) => void choose(id)}>
          {offeredModes(session).map((m) => (
            // The chosen mode has a violet check, at the right, and a violet fill, so that it shows at a glance.
            <DropdownMenuRadioItem
              key={m.id}
              value={m.id}
              className="group/mode gap-3 rounded-xl py-2.5 pr-10 pl-2.5 data-[state=checked]:bg-accent dark:data-[state=checked]:bg-brand-violet/20 [&>span:first-child]:right-3 [&>span:first-child]:left-auto"
            >
              <ModeTile mode={m.id} />
              <span className="grid gap-0.5">
                <span className="font-medium">
                  {m.label}
                  {/* The mode new sessions start in: Ask me, until the owner sets another. */}
                  {m.id === startsIn ? (
                    <Badge variant="outline" className={cn("ml-2 px-1.5 py-0 text-[11px] leading-4", TONES.violet)}>
                      Default
                    </Badge>
                  ) : null}
                </span>
                {/* On the tint of the highlighted or the chosen row the muted grey falls under 4.5 to 1. */}
                <span className="text-[13px] leading-snug text-pretty text-muted-foreground group-data-[highlighted]/mode:text-foreground/80 group-data-[state=checked]/mode:text-foreground/80">{m.hint}</span>
              </span>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
        {note ? (
          <p data-slot="mode-note" className="mx-1 mt-1 rounded-lg bg-brand-violet/[0.08] px-2.5 py-2 text-[13px] leading-snug dark:bg-brand-violet/[0.16]">
            {note}
          </p>
        ) : null}
        <DropdownMenuSeparator />
        <p className="px-2.5 py-1.5 text-xs leading-relaxed text-muted-foreground">
          {yes ? null : `Auto mode and Bypass permissions ask for ${unlock} the first time. After that, each is one tap on any machine. `}
          {modeNeedsStepUp("acceptEdits", session, yes) ? `On your laptop, Accept edits asks for ${unlock} too. ` : null}
          Claude can still ask you a question of its own.
        </p>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
