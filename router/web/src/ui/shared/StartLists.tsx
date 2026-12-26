import type { AgentKind } from "../../contract.ts";
import { agentChoice, agentHref, agentName, agentsOf } from "../../state/agents.ts";
import { app, type NewSessionAt } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { startModels } from "../../state/models.ts";
import { useProjects } from "../../state/projects.ts";
import { canStartOn, DEFAULT_MODEL, pickNext, startsFirst, useStartWith, worksOn } from "../../state/start.ts";
import { useStore } from "../../state/store.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { navigate } from "../router.ts";
import { PickRow } from "./PickRow.tsx";
import { usePickHint } from "./BigWords.tsx";
import { AgentOptions, MachineOptions, ModelOptions, noteBeside } from "./PickLists.tsx";

// What the next session in a folder can start with (Choices.tsx): the same lists as an open session has, and a tap is a
// pick for the next one (state/start.ts). Nothing goes to the hub before the session starts.

type At = { at: Partial<NewSessionAt> | null };

export function StartAgents({ at }: At) {
  const start = useStartWith(at);
  const projects = useProjects();
  const machines = useMachines();
  const { agents, adds } = agentChoice(useStore(app, (s) => s.status), machines);
  // The one used last here stands first.
  const listed = agents.toSorted((a, b) => Number(b === start.last) - Number(a === start.last));
  const pick = (agent: AgentKind) => {
    if (agent === start.agent) return;
    // One that is ready nowhere can only be made ready: its page has what it needs.
    if (!machines.some((m) => worksOn(agent, m) || canStartOn(m, agent).can)) return navigate(agentHref(agent));
    // Another agent has other models.
    pickNext(at, projects, { agent, modelId: null });
  };
  return <AgentOptions agents={listed} current={start.agent} on={start.machine ?? start.away ?? null} adds={adds} onPick={pick} />;
}

/** Every machine: one tap where it can start there; asleep, off or offline is said, and so is an agent that is missing. */
export function StartMachines({ at }: At) {
  const start = useStartWith(at);
  const projects = useProjects();
  const machines = useMachines();
  const hint = usePickHint(at?.spaceId ?? null, at?.cwd ?? "", machines);
  return (
    <MachineOptions
      options={machines.map((m) => {
        const { can, why } = canStartOn(m, start.agent);
        return { m, current: m.id === start.machine?.id, pick: can ? () => pickNext(at, projects, { deviceId: m.id }) : null, line: startsFirst(start.agent, m) ?? why, hint: hint(m) };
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
