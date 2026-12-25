import { useEffect, useState } from "react";
import { D, type AgentKind } from "../../contract.ts";
import { agentsApi } from "../../api/agents.ts";
import { isApiError } from "../../api/errors.ts";
import { agentName, FIRST_AGENT } from "../../state/agents.ts";
import { agentProblem, byLine, signInOn, statusOn } from "../../state/agentStates.ts";
import { toast } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { canTake } from "../../state/moves.ts";
import { awayWords, signInWords } from "../../state/words.ts";
import { escapeRemote } from "../../render/remoteText.tsx";
import { ActionButton } from "../kit.tsx";
import { CommandLine } from "../more/CopyLine.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";

/** A machine says that a sign-in runs within this, or it was over before that: closed at once, or refused. */
const SAYS_MS = 3 * D.deviceStatusMinIntervalMs;

/** What the owner's tap on "Sign in" has opened: from the hub's answer until the machine says that it is over. */
function useOpened(kind: AgentKind, m: Machine) {
  const running = statusOn(kind, m)?.signingIn === true;
  const [opened, setOpened] = useState<{ on: string; ran: boolean } | null>(null);
  if (opened && running && !opened.ran) setOpened({ ...opened, ran: true });
  if (opened?.ran && !running) setOpened(null);
  useEffect(() => {
    if (!opened) return;
    const t = setTimeout(() => setOpened(null), opened.ran ? D.agentSignInTimeoutMs : SAYS_MS);
    return () => clearTimeout(t);
  }, [opened]);
  return { on: opened?.on ?? null, open: running || opened !== null, setOpened };
}

/**
 * Signing in to an agent on a machine (contracts/agents.md §3.12). One tap opens the maker's page on that computer, or for a
 * server on the one that added it. Where that opens a window, or nothing opens, there is a line to type. Nothing of the
 * sign-in comes here: when the machine says that it worked, what shows this shows "Ready".
 */
export function SignIn({ kind, m, machines }: { kind: AgentKind; m: Machine; machines: readonly Machine[] }) {
  const { on, open, setOpened } = useOpened(kind, m);
  const { way, opensOn, command } = signInOn(kind, m, machines);
  const name = agentName(kind);
  /** The computer that opened no window for this. */
  const [shut, setShut] = useState<string | null>(null);
  const say = (e: unknown) => {
    const at = isApiError(e) ? machines.find((x) => x.device?.deviceId === e.details.deviceId) : undefined;
    if (isApiError(e, "invalid_state") && e.details.state === "no_window") setShut((at ?? m).name);
    else toast(agentProblem(e, kind, at ?? m), "error");
  };
  const start = async (methodId: string) => {
    const res = await agentsApi.signIn(m.id, kind, methodId);
    setOpened({ on: res.opensOn, ran: false });
  };
  if (open) {
    const where = machines.find((x) => x.device?.deviceId === on)?.name ?? opensOn?.name ?? m.name;
    return (
      <div data-slot="sign-in" data-open="" className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2.5">
        <p role="status" className="min-w-0 flex-1 basis-52 type-quiet">
          <Sentence text={`Look at your ${where}.`} className="font-semibold" /> <Sentence text={`${name}'s sign-in is open there.`} className="text-muted-foreground" />
        </p>
        <ActionButton
          variant="secondary"
          onClick={async () => {
            await agentsApi.cancelSignIn(m.id, kind);
            setOpened(null);
          }}
        >
          Cancel
        </ActionButton>
      </div>
    );
  }
  if (kind === FIRST_AGENT && !way) {
    return (
      <p data-slot="sign-in" className="type-quiet text-muted-foreground">
        <Sentence text={`${signInWords(m, kind)}.`} />
      </p>
    );
  }
  const server = m.kind === "server";
  const away = server ? m.state !== "online" : !canTake(m);
  const tap = way && opensOn && shut === null;
  // Also under the button where it opens a window: Lunafold may know none on that computer.
  const byHand = tap ? way.where === "terminal" : !away;
  const where = !server || byLine(m) ? `On ${escapeRemote(m.name)}` : "On your computer";
  return (
    <div data-slot="sign-in" className="flex flex-col items-start gap-3">
      {statusOn(kind, m)?.problem === "sign_in_failed" ? (
        <p role="alert" className="type-quiet text-destructive">
          The sign-in did not work. Try it again.
        </p>
      ) : null}
      {tap ? (
        <UnlockButton reason={`Sign in to ${name}`} run={() => start(way.id)} onError={say}>
          <Sentence text={server ? `Sign in for ${m.name}` : `Sign in on ${m.name}`} />
        </UnlockButton>
      ) : away ? (
        <p className="type-quiet text-muted-foreground">
          <Sentence text={`${m.name} ${awayWords(m.state)}. Sign in once it is on.`} />
        </p>
      ) : shut !== null ? (
        <p role="alert" className="type-quiet">
          <Sentence text={`No window opens on ${shut}. Type this instead.`} />
        </p>
      ) : null}
      {byHand ? <CommandLine label="Command to sign in" where={tap ? `Or type this. ${where}` : where} text={command} className="self-stretch" /> : null}
    </div>
  );
}
