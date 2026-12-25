import { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { D, type SessionDetail, type SessionSummary } from "../../contract.ts";
import { sessionsApi } from "../../api/routes.ts";
import { withOwnerYes, withStepUp } from "../../auth/stepUp.ts";
import { unlockName } from "../../auth/unlock.ts";
import { BYPASS, canSetAgentMode, currentModeId, modeLabel, modeNeedsStepUp, modesOf, needsYes, offeredModes, shownModeId, startMode, yesStands } from "../../state/agentMode.ts";
import { modeChangeProblem } from "../../state/modeProblem.ts";
import { agentName, FIRST_AGENT } from "../../state/agents.ts";
import { machineOf, useMachines } from "../../state/machines.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { app, toast } from "../../state/app.ts";
import { isTurnRunning } from "../../state/sessionActions.ts";
import { useStore } from "../../state/store.ts";
import { reportError } from "../kit.tsx";
import { Pick as PickList } from "../shared/Pick.tsx";
import { useLayout } from "../shell/layout.ts";
import { ModeRows, ModeWords } from "./modeLook.tsx";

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
  return s.lease !== null && isTurnRunning(s) ? `applies at ${agentName(s.agent)}'s next question or when this reply ends` : "applies with the next message";
}

/**
 * The agent's permission mode in the prompt box (files-api.md §10.9, D-143). It is a picker for a session the router
 * takes a change for now (`canSetAgentMode`); otherwise it names the mode and changes nothing. The chosen mode is the
 * owner's pick that no agent runs in yet, else the agent's. The first pick ever of Auto mode or Bypass permissions
 * opens a card first (auth.md §4.5). `refusal` is the chat's newest "Mode not changed" notice, the device's word when
 * it refused a pick.
 */
export function ModePicker({ session, refusal = null }: { session: Session; refusal?: { key: string; text: string } | null }) {
  const yes = useStore(app, (s) => yesStands(s.status, session.agent));
  const startsIn = useStore(app, (s) => startMode(s.status?.settings));
  const wide = useLayout() !== "phone";
  /** The yes for all devices and the default for new sessions are the first agent's; another's modes are its own. */
  const first = session.agent === FIRST_AGENT;
  const machine = machineOf(session, useMachines());
  const offered = offeredModes(session, machine);
  const modeName = (id: string | null) => modeLabel(id, modesOf(session));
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
      toast(when ? `${escapeRemote(modeLabel(pending.mode, modesOf(s)) ?? "")} ${when}.` : "The mode has not changed yet. The session's machine may be busy or away.");
    }, needsYes(pending.mode) ? D.modeKeptWaitMs : D.modeChangeWaitMs);
    return () => window.clearTimeout(t);
  }, [pending]);

  const shown = shownModeId(session);
  // Another agent's mode that it has not named is no word for anybody: one without modes shows none.
  const label = first || modesOf(session).some((m) => m.id === shown) ? modeName(shown) : null;
  // Also while the owner has picked another mode and the machine that holds the session has not left Bypass permissions yet.
  const bypass = shown === BYPASS || (current === BYPASS && session.lease !== null);
  // A list of one mode is no choice, but for a session that is in another one.
  if (!canSetAgentMode(session) || offered.length === 0 || (offered.length === 1 && offered[0]!.id === shown)) {
    return label ? (
      <span data-slot="mode-label" data-tone={bypass ? "gold" : undefined} title="Permission mode of this session">
        <ModeWords mode={shown} said="Mode: ">
          {label}
        </ModeWords>
      </span>
    ) : null;
  }

  const choose = async (mode: string) => {
    if (mode === (pending?.mode ?? shown)) return;
    // Two picks in a row end in the second: the router applies them in order, and only the newest answer counts here.
    const n = ++picks.current;
    const send = () => {
      setPending({ mode, since: null, held: true, refusalBefore: refusal?.key ?? null });
      return withStepUp(() => sessionsApi.setAgentMode(session.sessionId, mode), {
        reason: "Change the mode of a session on your computer",
        maxAgeMs: D.stepUpApproveMaxAgeMs,
        precheck: first && modeNeedsStepUp(mode, session, yesStands(app.get().status, session.agent)), // of another agent's modes the hub knows more
      });
    };
    try {
      const res = await (first ? withOwnerYes(mode, send) : send());
      if (n !== picks.current) return;
      const held = res.session.lease !== null;
      // No device holds the session: the router keeps the pick and the next one takes it before the prompt.
      if (!held && res.session.agentModeId !== mode) toast(`${escapeRemote(modeName(mode) ?? mode)} applies with the next message.`);
      setPending({ mode, since: res.session.updatedAt, held, refusalBefore: refusal?.key ?? null });
    } catch (e) {
      if (n !== picks.current) return;
      setPending(null);
      const problem = modeChangeProblem(e);
      if (problem) toast(problem, "error");
      else reportError(e);
    }
  };

  const busy = pending !== null;
  const waits = !busy && wanted !== null && wanted !== current;
  const when = waits ? applies(session, wanted) : null;
  const note = !waits ? null : when ? `${label ?? wanted} ${when}.` : `Waiting for the session's machine to switch to ${label ?? wanted}.`;
  const unlock = unlockName();
  const name = busy
    ? `Mode: changing to ${modeName(pending.mode) ?? pending.mode}. Change mode`
    : `Mode: ${label ?? "not set"}${waits ? `, ${when ?? "not applied yet"}` : ""}. Change mode`;

  return (
    <PickList
      name={name}
      title="Permission mode"
      // The popover has no title of its own to the eye: its first line says what it is about.
      description={wide ? "The permission mode of this session, from now on." : "For this session, from now on."}
      slot="mode"
      side="top"
      width="w-[384px]"
      marks={{ "data-slot": "mode-picker", "data-state-change": busy ? "changing" : waits ? "waiting" : undefined, "data-tone": bypass && !busy ? "gold" : undefined, "aria-busy": busy }}
      chip={
        busy ? (
          <span className="mode-words">
            <LoaderCircle aria-hidden="true" className="motion-safe:animate-spin" />
            <span>Changing…</span>
          </span>
        ) : (
          <ModeWords mode={shown}>{label ?? "Mode"}</ModeWords>
        )
      }
    >
      <ModeRows modes={offered} current={pending?.mode ?? shown} startsIn={first ? startsIn : undefined} onPick={(mode) => void choose(mode)} />
      {note ? (
        <p data-slot="mode-note" className="px-3 pt-2 type-quiet font-medium text-pretty">
          {note}
        </p>
      ) : null}
      <p className="px-3 pt-2 pb-1.5 type-label leading-[18px] text-pretty text-muted-foreground">
        {yes || !first ? null : `Auto mode and Bypass permissions ask for ${unlock} the first time. After that, each is one tap on any machine. `}
        {first && modeNeedsStepUp("acceptEdits", session, yes) ? `On your computer, Accept edits asks for ${unlock} too. ` : null}
        {agentName(session.agent)} can still ask you a question of its own.
      </p>
    </PickList>
  );
}
