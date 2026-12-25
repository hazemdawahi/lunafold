import { useEffect } from "react";
import type { AgentKind, SessionDetail, SessionSummary } from "../../contract.ts";
import { agentChoice, agentName } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import type { Machine } from "../../state/machines.ts";
import { agentAndModel, modelGroups, noteModel, setModel, useModel } from "../../state/models.ts";
import { chosenMachine } from "../../state/moves.ts";
import { useStore } from "../../state/store.ts";
import { useLayout } from "../shell/layout.ts";
import { Bar, BarField } from "./Bar.tsx";
import { AgentList, MachineList, ModelList } from "./Pick.tsx";

// The bar of an open session: what it runs with, one tap each. A field opens its list (PickLists.tsx). Where there is
// nothing to choose, or the hub cannot change it (state/models.ts), it only says what it is.

interface Shown {
  s: SessionSummary;
  machines: readonly Machine[];
}

/** The agents that can go on with a session; none where the hub knows no others: the agent is a label there. */
function useOthers(machines: readonly Machine[]): AgentKind[] {
  const { agents, adds } = agentChoice(useStore(app, (x) => x.status), machines);
  return adds ? agents : [];
}

function AgentField({ s, machines }: Shown) {
  const agents = useOthers(machines);
  const list = agents.length > 0 ? <AgentList s={s} machines={machines} agents={agents} /> : null;
  return (
    <BarField label="Agent" value={agentName(s.agent)} slot={list ? "agent-pick" : "agent"}>
      {list}
    </BarField>
  );
}

/** Where a session runs. It opens every machine, and one tap moves the session. */
function MachineField({ s, machines }: Shown) {
  const stale = useStore(app, (x) => x.stale);
  const list = machines.length < 2 ? null : <MachineList s={s} machines={machines} />;
  return (
    <BarField label="Machine" value={chosenMachine(s, machines)?.name ?? null} slot={list ? "machine-pick" : "machine"} align="end" disabled={stale}>
      {list}
    </BarField>
  );
}

/** The model of a session. `withAgent` puts its agent in front of it ("Claude Opus 5.6"), where the two share one field. */
function ModelField({ s, detail, machines, withAgent = false }: Shown & { detail: SessionDetail | null; withAgent?: boolean }) {
  const model = useModel(s, detail);
  // The list of sessions does not say it, and the next session of the project starts with it (state/start.ts).
  useEffect(() => {
    if (detail) noteModel(detail);
  }, [detail]);
  const others = useOthers(machines);
  const agents = withAgent ? others : [];
  const opens = agents.length > 0 || (setModel !== null && modelGroups(detail).length > 0);
  const list = opens && detail ? <ModelList s={s} detail={detail} machines={machines} agents={agents} /> : null;
  return (
    <BarField
      label={withAgent ? "Agent" : "Model"}
      value={withAgent ? agentAndModel(model) : model.known ? model.label : "Default"}
      waiting={detail === null && !model.known}
      slot={list ? "model-pick" : "model"}
      title={withAgent ? "Agent and model" : "Model"}
      align={withAgent ? "start" : "end"}
    >
      {list}
    </BarField>
  );
}

/** From 768 px agent, machine and model, each as wide as its value; on a phone agent and model share a field. */
export function SessionBar({ s, detail, machines }: Shown & { detail: SessionDetail | null }) {
  const phone = useLayout() === "phone";
  return (
    <Bar label="This session runs with" fit slot="session-bar">
      {phone ? <ModelField withAgent s={s} detail={detail} machines={machines} /> : <AgentField s={s} machines={machines} />}
      <MachineField s={s} machines={machines} />
      {phone ? null : <ModelField s={s} detail={detail} machines={machines} />}
    </Bar>
  );
}
