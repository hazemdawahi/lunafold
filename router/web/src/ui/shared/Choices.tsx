import { agentChoice, agentName, agentsOf } from "../../state/agents.ts";
import { app, type NewSessionAt } from "../../state/app.ts";
import { useModelComing } from "../../state/modelComing.ts";
import { useMachines } from "../../state/machines.ts";
import { startModels } from "../../state/models.ts";
import { useStartWith } from "../../state/start.ts";
import { useStore } from "../../state/store.ts";
import { Bar, BarField } from "./Bar.tsx";
import { StartAgents, StartMachines, StartModels } from "./Pick.tsx";

// Agent, Machine, Model: what the next session starts with, always in this order. They stand on New session, after its
// project, and at the top of a project's page. What is picked in one place shows in the other (state/start.ts).

/**
 * The three fields of a bar for a folder, or for no folder in particular. One with something to choose opens its list:
 * the agent where two work here, the machine where there are two or none is picked, the model where an agent says which it
 * has. The others are quiet labels.
 */
export function StartFields({ at }: { at: Partial<NewSessionAt> | null }) {
  const start = useStartWith(at);
  const machines = useMachines();
  const status = useStore(app, (s) => s.status);
  const waiting = status === null;
  const agents = agentsOf(machines);
  const choice = agentChoice(status, machines);
  const coming = useModelComing(waiting ? undefined : start.asks);
  return (
    <>
      <BarField label="Agent" value={agentName(start.agent)} waiting={waiting} slot="choose-agent">
        {choice.adds || choice.agents.length > 1 ? <StartAgents at={at} /> : null}
      </BarField>
      <BarField label="Machine" value={start.machine?.name ?? null} none={machines.length > 0 ? "Pick one" : "None yet"} waiting={waiting} slot="choose-machine">
        {machines.length > 1 || (machines.length > 0 && !start.machine) ? <StartMachines at={at} /> : null}
      </BarField>
      <BarField label="Model" value={start.model ?? "Default"} waiting={waiting || coming} slot="choose-model" align="end">
        {startModels(agents, machines).length > 0 ? <StartModels at={at} /> : null}
      </BarField>
    </>
  );
}

/** The three in a row: at the top of a project, for the next session there. */
export function Choices({ at = null, className }: { at?: Partial<NewSessionAt> | null; className?: string }) {
  return (
    <Bar label="What the next session starts with" slot="choices" className={className}>
      <StartFields at={at} />
    </Bar>
  );
}
