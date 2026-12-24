import { Moon, Plus, Power, Unplug, type LucideIcon } from "lucide-react";
import type { AgentKind, SessionDetail, SessionSummary } from "../../contract.ts";
import { agentName } from "../../state/agents.ts";
import type { Machine, MachineStateName } from "../../state/machines.ts";
import { modelGroups, models, setAgent, setModel, type ModelGroup } from "../../state/models.ts";
import { chosenMachine, moveTo, offersFor, startsFor, type MoveOffer } from "../../state/moves.ts";
import { optimistic, patchSession } from "../../state/optimistic.ts";
import { usePlacedWarnings } from "../../state/warnings.ts";
import { warningLine, warningWords } from "../../state/warningWords.ts";
import { machineChip } from "../../state/words.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { useNow } from "../hooks.ts";
import { CONNECT_HREF, connectWords, useConnects } from "../machines/connects.ts";
import { Sentence } from "./Lines.tsx";
import { machineIcon } from "./machineIcon.ts";
import { PickRow } from "./Pick.tsx";
import { PickGroup, PickMore } from "./PickParts.tsx";
import { useUnlock } from "./useUnlock.ts";
import { cn } from "@/lib/utils";

// The lists that every choice opens: the machines, the agents, and the models by agent. The first half draws them from
// what they are given; the second half is for an open session, where a tap changes it. They load with the first list
// that opens (shell/parts/picks.ts), or before it once the page is idle.

const AWAY: Partial<Record<MachineStateName, LucideIcon>> = { asleep: Moon, off: Power, offline: Unplug, failed: Unplug, not_set_up: Unplug };

/** The state of a machine in a word, where it is not simply there. */
function MachineState({ m }: { m: Machine }) {
  if (m.state === "online") return null;
  const Icon = AWAY[m.state];
  const { text, tone } = machineChip(m);
  return (
    <span data-slot="machine-state" className={cn("flex items-center gap-1.5 [&>svg]:size-[15px]", tone === "red" && "text-destructive")}>
      {Icon ? <Icon aria-hidden="true" strokeWidth={1.8} /> : null}
      {text}
    </span>
  );
}

export interface MachineOption {
  m: Machine;
  current: boolean;
  /** One tap on the row; null where this machine cannot be chosen: its state says why, or `line` does. */
  pick: (() => void) | null;
  line?: string | null;
}

/** The machines, in the order of every list (state/machines.ts). Each says what it is good at, and its state if it is away. */
export function MachineOptions({ options }: { options: readonly MachineOption[] }) {
  const connects = useConnects();
  return (
    <>
      {options.map(({ m, current, pick, line }) => (
        <PickRow
          key={m.id}
          slot="machine-option"
          icon={machineIcon(m)}
          title={<RemoteText text={m.name} />}
          note={m.fact === null ? null : <RemoteText text={m.fact} />}
          line={line ? <Sentence text={line} /> : null}
          aside={m.state === "online" ? null : <MachineState m={m} />}
          current={current}
          onPick={pick ?? undefined}
        />
      ))}
      {connects.length > 0 ? (
        <PickMore icon={Plus} href={CONNECT_HREF} slot="connect-machine">
          {connectWords(connects)}
        </PickMore>
      ) : null}
    </>
  );
}

/** The agents that work here, one tap each. */
export function AgentOptions({ agents, current, onPick }: { agents: readonly AgentKind[]; current: AgentKind; onPick: (agent: AgentKind) => void }) {
  return (
    <>
      {agents.map((a) => (
        <PickRow key={a} slot="agent-option" title={<RemoteText text={agentName(a)} />} current={a === current} onPick={() => onPick(a)} />
      ))}
    </>
  );
}

/** So many characters of a model's name and its note stand in one line of the narrowest list. */
const NOTE_BESIDE_MAX = 32;

/**
 * Where the notes of a list of models stand: beside the names when every one fits there, else under them. One way for all
 * rows of a list, as an agent writes its notes as long as it likes.
 */
export const noteBeside = (groups: readonly ModelGroup[]): boolean => groups.every((g) => g.models.every((m) => m.name.length + (m.note?.length ?? 0) <= NOTE_BESIDE_MAX));

/**
 * The models by agent, one tap each: a model picks its agent too. An agent that has not said which models it has is one
 * line, which goes on with it. With one agent its name over the list would say nothing new.
 */
export function ModelOptions({ groups, current, onPick }: { groups: readonly ModelGroup[]; current: AgentKind; onPick: (agent: AgentKind, model: { id: string; name: string } | null) => void }) {
  const beside = noteBeside(groups);
  const rows = (g: ModelGroup) =>
    g.models.length === 0 ? (
      <PickRow slot="agent-option" title={g.agent === current ? "In use now" : `Go on with ${escapeRemote(g.name)}`} current={g.agent === current} onPick={() => onPick(g.agent, null)} />
    ) : (
      g.models.map((m) => {
        const note = m.note ? <RemoteText text={m.note} /> : null;
        return <PickRow key={m.id} slot="model-option" title={<RemoteText text={m.name} />} note={beside ? note : null} line={beside ? null : note} current={m.current} onPick={() => onPick(g.agent, m)} />;
      })
    );
  if (groups.length === 1) return <>{rows(groups[0]!)}</>;
  return (
    <>
      {groups.map((g) => (
        <PickGroup key={g.agent} title={<RemoteText text={g.name} />}>
          {rows(g)}
        </PickGroup>
      ))}
    </>
  );
}

// For an open session: a tap changes it at once on the page, and it is put back when the hub refuses.

/** One tap on a machine moves a session there: a running reply ends first (state/moves.ts). */
export const takeOffer = (s: SessionSummary, offer: MoveOffer, confirm?: () => Promise<void>): Promise<boolean> =>
  moveTo(s, offer.to, offer.when.includes("after_reply") ? "after_reply" : "now", confirm);

const nothing = () => undefined;

/**
 * Where a session runs: the machine it is on, and the ones it can move to with one tap (state/moves.ts). The tap is the
 * decision, and no question follows: a running reply ends first, and the session's own page says so. The check stands at
 * the one that was chosen from the tap on, and another tap on it cuts nothing: "Move now" is a button of that page.
 */
export function MachineList({ s, machines }: { s: SessionSummary; machines: readonly Machine[] }) {
  const now = useNow();
  const large = usePlacedWarnings(now).find((w) => w.place.at === "session" && w.place.id === s.sessionId && w.place.part === "machine_sheet");
  const chosen = chosenMachine(s, machines);
  const offers = offersFor(s, machines);
  // A pick of a server that is off starts it.
  const off = offers.find((o) => startsFor(o.to))?.to;
  const { confirm } = useUnlock(`Start ${escapeRemote(off?.name ?? "")}`, off !== undefined);
  return (
    <>
      <MachineOptions
        options={offers.map((o) => {
          const current = o.to.id === chosen?.id;
          const can = current || o.when.length > 0;
          // The one it is on says until when; for one that is away the state says it already.
          const why = o.current || (!can && (o.to.state === "online" || o.to.state === "starting")) ? o.why : null;
          return { m: o.to, current, pick: current ? nothing : can ? () => void takeOffer(s, o, confirm) : null, line: why };
        })}
      />
      {large ? (
        <p className="px-3 pt-2 pb-1 type-label leading-[18px] text-muted-foreground">
          <Sentence text={warningLine(warningWords(large))} />
        </p>
      ) : null}
    </>
  );
}

/** Goes on with another agent in the same session: at once on the page, and back when the hub refuses. */
function goOnWith(s: SessionSummary, agent: AgentKind): void {
  if (agent === s.agent || !setAgent) return;
  const change = setAgent;
  void optimistic(
    () => patchSession(s.sessionId, { agent }),
    () => change(s, agent),
    "The agent did not change.",
  );
}

export function AgentList({ s, agents }: { s: SessionSummary; agents: readonly AgentKind[] }) {
  return <AgentOptions agents={agents} current={s.agent} onPick={(a) => goOnWith(s, a)} />;
}

export function ModelList({ s, detail, agents = [] }: { s: SessionSummary; detail: SessionDetail; agents?: readonly AgentKind[] }) {
  return (
    <ModelOptions
      groups={modelGroups(detail, agents)}
      current={s.agent}
      onPick={(agent, model) => {
        if (!model) return goOnWith(s, agent);
        if (!setModel || modelGroups(detail).some((g) => g.models.some((m) => m.current && m.id === model.id))) return;
        const change = setModel;
        const before = models.get().seen;
        void optimistic(
          () => {
            models.set({ seen: { ...before, [s.sessionId]: model.name } });
            return () => models.set({ seen: before });
          },
          () => change(s, model.id),
          "The model did not change.",
        );
      }}
    />
  );
}
