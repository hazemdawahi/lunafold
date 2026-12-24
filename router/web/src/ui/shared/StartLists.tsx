import type { AgentKind } from "../../contract.ts";
import { agentName, agentsOf } from "../../state/agents.ts";
import type { NewSessionAt } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { startModels } from "../../state/models.ts";
import { useProjects } from "../../state/projects.ts";
import { canStartOn, DEFAULT_MODEL, pickNext, useStartWith } from "../../state/start.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { PickRow } from "./Pick.tsx";
import { AgentOptions, MachineOptions, ModelOptions, noteBeside } from "./PickLists.tsx";

// What the next session in a folder can start with (Choices.tsx): the same lists as an open session has, and a tap is a
// pick for the next one (state/start.ts). Nothing goes to the hub before the session starts.

type At = { at: Partial<NewSessionAt> | null };

export function StartAgents({ at }: At) {
  const start = useStartWith(at);
  const projects = useProjects();
  const pick = (agent: AgentKind) => {
    // Another agent has other models.
    if (agent !== start.agent) pickNext(at, projects, { agent, modelId: null });
  };
  return <AgentOptions agents={agentsOf(useMachines())} current={start.agent} onPick={pick} />;
}

/** Every machine: one tap where it can start there; asleep, off or offline is said, and so is an agent that is missing. */
export function StartMachines({ at }: At) {
  const start = useStartWith(at);
  const projects = useProjects();
  return (
    <MachineOptions
      options={useMachines().map((m) => {
        const { can, why } = canStartOn(m, start.agent);
        return { m, current: m.id === start.machine?.id, pick: can ? () => pickNext(at, projects, { deviceId: m.id }) : null, line: can && m.state === "off" ? "It starts first." : why };
      })}
    />
  );
}

/** The agent's own default, then the models of every agent that works here: a model picks its agent too. */
export function StartModels({ at }: At) {
  const start = useStartWith(at);
  const projects = useProjects();
  const machines = useMachines();
  const groups = startModels(agentsOf(machines), machines, start.machine).map((g) => ({
    ...g,
    models: g.models.map((m) => ({ ...m, current: g.agent === start.agent && m.id === start.modelId })),
  }));
  const beside = noteBeside(groups);
  const note = (
    <>
      <RemoteText text={agentName(start.agent)} /> picks
    </>
  );
  return (
    <>
      <PickRow
        slot="model-option"
        title="Default"
        note={beside ? note : null}
        line={beside ? null : note}
        current={!start.modelId}
        onPick={() => pickNext(at, projects, { modelId: DEFAULT_MODEL })}
      />
      <ModelOptions groups={groups} current={start.agent} onPick={(agent, model) => pickNext(at, projects, { agent, modelId: model?.id ?? null })} />
    </>
  );
}
