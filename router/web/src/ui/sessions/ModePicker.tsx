import { useEffect, useRef, useState } from "react";
import { ChevronDown, LoaderCircle, ShieldCheck } from "lucide-react";
import { D, type SessionDetail, type SessionSummary } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withStepUp } from "../../auth/stepUp.ts";
import { canSetAgentMode, currentModeId, modeChangeProblem, modeLabel, modeNeedsStepUp, offeredModes, shownModeId } from "../../state/agentMode.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { toast } from "../../state/app.ts";
import { reportError } from "../kit.tsx";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";

/** How long "Changing…" waits for the session's machine before it says the mode has not changed yet. */
export const MODE_CHANGE_WAIT_MS = 15_000;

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
 * The agent's permission mode in the chat header (files-api.md §10.9, D-143). It is a picker for a session the router
 * takes a change for now (`canSetAgentMode`); otherwise it names the mode and changes nothing. The chosen mode is the
 * owner's pick that no agent runs in yet, else the agent's. `refusal` is the chat's newest "Mode not changed" notice,
 * the device's word when it refused a pick.
 */
export function ModePicker({ session, refusal = null }: { session: Session; refusal?: { key: string; text: string } | null }) {
  const current = currentModeId(session);
  const wanted = session.wantedAgentModeId ?? null;
  const [pending, setPending] = useState<Pending | null>(null);
  const picks = useRef(0);
  const refusalNow = useRef(refusal);
  refusalNow.current = refusal;

  // "Changing…" ends when the agent runs in the pick. With no device holding the session it ends when the router shows
  // the kept pick. It also ends when, in a session newer than the router's answer, the router no longer wants the
  // pick: the device refused it (its notice is in the chat) or the session moved where it does not apply.
  useEffect(() => {
    if (pending === null || pending.since === null) return;
    if (current === pending.mode || (!pending.held && wanted === pending.mode)) {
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
  }, [pending, current, wanted, session.updatedAt]);
  useEffect(() => {
    if (pending === null || pending.since === null) return;
    const t = window.setTimeout(() => {
      setPending(null);
      // A kept pick waits for the next message by design; only a device that holds the session is late.
      if (pending.held) toast("The mode has not changed yet. The session's machine may be busy or away.");
    }, MODE_CHANGE_WAIT_MS);
    return () => window.clearTimeout(t);
  }, [pending]);

  const shown = shownModeId(session);
  const label = modeLabel(shown);
  if (!canSetAgentMode(session)) {
    if (!label) return null;
    // Not a control: a phone's header has no room for it, wider screens name the mode.
    return (
      <Badge variant="outline" data-slot="mode-label" title="Permission mode of this session" className="h-8 gap-1.5 px-2.5 text-[13px] text-muted-foreground max-sm:hidden [&>svg]:size-4">
        <ShieldCheck aria-hidden="true" />
        <span className="sr-only">Mode: </span>
        {label}
      </Badge>
    );
  }

  const choose = async (mode: string) => {
    if (mode === (pending?.mode ?? shown)) return;
    // Two picks in a row end in the second: the router applies them in order, and only the newest answer counts here.
    const n = ++picks.current;
    setPending({ mode, since: null, held: true, refusalBefore: refusal?.key ?? null });
    try {
      const res = await withStepUp(() => sessionsApi.setAgentMode(session.sessionId, mode), {
        reason: "Change the mode of a session on your laptop",
        maxAgeMs: D.stepUpApproveMaxAgeMs,
        precheck: modeNeedsStepUp(mode, session),
      });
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
  const note = waits
    ? session.lease === null
      ? `${label ?? wanted} applies with the next message.`
      : `Waiting for the session's machine to switch to ${label ?? wanted}.`
    : null;
  const modes = offeredModes(session);
  const askOnLaptop = session.where === "laptop" ? modes.filter((m) => modeNeedsStepUp(m.id, session)).map((m) => m.label) : [];
  const name = busy
    ? `Mode: changing to ${modeLabel(pending.mode) ?? pending.mode}. Change mode`
    : `Mode: ${label ?? "not set"}${waits ? (session.lease === null ? ", applies with the next message" : ", not applied yet") : ""}. Change mode`;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button data-slot="mode-picker" data-state-change={busy ? "changing" : waits ? "waiting" : undefined} variant="outline" size="sm" aria-busy={busy} aria-label={name} className="h-9 shrink-0 gap-1.5 rounded-full px-2.5 text-[13px] sm:px-3">
          {busy ? <LoaderCircle aria-hidden="true" className="size-4 text-brand-violet motion-safe:animate-spin dark:text-brand-lilac" /> : <ShieldCheck aria-hidden="true" className="size-4 text-brand-violet dark:text-brand-lilac" />}
          <span className="max-sm:sr-only">{busy ? "Changing…" : (label ?? "Mode")}</span>
          <ChevronDown aria-hidden="true" className="size-3.5 opacity-70" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-80 max-w-[calc(100vw-1.5rem)] rounded-xl p-1.5">
        <DropdownMenuLabel className="text-xs font-semibold tracking-[0.1em] text-muted-foreground uppercase">Mode for this session</DropdownMenuLabel>
        <DropdownMenuRadioGroup value={pending?.mode ?? shown ?? ""} onValueChange={(id) => void choose(id)}>
          {modes.map((m) => (
            // The chosen mode has a violet check and a violet fill, so that it shows at a glance.
            <DropdownMenuRadioItem key={m.id} value={m.id} className="group/mode items-start rounded-lg py-2.5 data-[state=checked]:bg-accent dark:data-[state=checked]:bg-brand-violet/20 [&>span:first-child]:top-3.5">
              <span className="grid gap-0.5">
                <span className="font-medium">{m.label}</span>
                {/* On the tint of the highlighted or the chosen row the muted grey falls under 4.5 to 1. */}
                <span className="text-[13px] leading-snug text-muted-foreground group-data-[highlighted]/mode:text-foreground/80 group-data-[state=checked]/mode:text-foreground/80">{m.hint}</span>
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
        <p className="px-2 py-1.5 text-xs leading-snug text-muted-foreground">
          In every mode Claude can stop and ask you.
          {askOnLaptop.length ? ` On your laptop, ${askOnLaptop.join(" and ")} asks for your passkey first.` : null}
        </p>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
