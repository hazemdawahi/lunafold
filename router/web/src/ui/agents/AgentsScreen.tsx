import { useState } from "react";
import { Bot, UserRound } from "lucide-react";
import { agentInfo, everyAgent, fits, searchAgents, type AgentInfo } from "../../state/agentInfo.ts";
import { AGENTS_HREF, agentHref, isOwnAgent, ownedAgents } from "../../state/agents.ts";
import { stepLine } from "../../state/agentStates.ts";
import { app } from "../../state/app.ts";
import { useMachines } from "../../state/machines.ts";
import { useStore } from "../../state/store.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { PARTS } from "../machines/waiting.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, useRowPage } from "../shared/Rack.tsx";
import { SearchField } from "../shared/SearchField.tsx";
import { Section } from "../shared/Section.tsx";

/** One agent, one line. The whole row opens its page. */
function AgentRow({ a, line, mine = false }: { a: AgentInfo; line: string; mine?: boolean }) {
  return (
    <RackRow
      slot="agent-row"
      part={a.kind}
      icon={isOwnAgent(a.kind) ? UserRound : Bot}
      name={<RemoteText text={a.name} />}
      fact={mine ? (isOwnAgent(a.kind) && !a.name.endsWith("(added by you)") ? "added by you" : null) : a.maker}
      line={<RemoteText className="block truncate" text={line} />}
      href={agentHref(a.kind)}
      action={
        mine ? undefined : (
          <span aria-hidden="true" className="pointer-events-none type-row font-semibold text-brand-text">
            Add
          </span>
        )
      }
    />
  );
}

/**
 * The agents: those that the owner has, with the step each is at, then every other one that a machine of his can run, by
 * name. A search looks through both.
 */
export function AgentsScreen() {
  useRowPage(AGENTS_HREF);
  const [typed, setTyped] = useState("");
  const status = useStore(app, (s) => s.status);
  const stale = useStore(app, (s) => s.stale);
  const machines = useMachines();
  const owned = ownedAgents(status) ?? [];
  const known = machines.filter((m) => m.device !== null);
  const mine = searchAgents(owned.map(agentInfo), typed);
  const more = searchAgents(
    everyAgent().filter((a) => !owned.includes(a.kind) && (known.length === 0 || known.some((m) => fits(a, m)))),
    typed,
  );
  const none = mine.length + more.length === 0;
  return (
    <Page slot="agents-screen" title="Agents" backHref="#/settings" className={PARTS}>
      <SearchField label="Search agents" value={typed} onChange={setTyped} />
      {/* The copy of last time does not say which ones there are. */}
      <Loaded loading={status === null || stale} skeleton={<SkeletonRack rows={6} />} className={PARTS}>
        <p role="status" className={none ? QUIET_TEXT : "sr-only"}>
          {none ? "No agent has these words." : typed.trim() ? `${mine.length + more.length} found` : ""}
        </p>
        {mine.length > 0 ? (
          <Section title="Your agents" slot="your-agents">
            <Rack className="-my-1">
              {mine.map((a) => (
                <AgentRow key={a.kind} a={a} mine line={stepLine(a.kind, machines)} />
              ))}
            </Rack>
          </Section>
        ) : null}
        {more.length > 0 ? (
          <Section title="More agents" slot="more-agents">
            <Rack className="-my-1">
              {more.map((a) => (
                <AgentRow key={a.kind} a={a} line={a.note ?? a.about} />
              ))}
            </Rack>
          </Section>
        ) : null}
      </Loaded>
    </Page>
  );
}
