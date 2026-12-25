import { useState, type ReactNode } from "react";
import type { AgentKind } from "../../contract.ts";
import { agentsApi } from "../../api/agents.ts";
import { agentInfo, everyAgent, fits } from "../../state/agentInfo.ts";
import { AGENTS_HREF, agentHref, FIRST_AGENT, isOwnAgent, ownedAgents } from "../../state/agents.ts";
import { agentProblem, listed, machinesFor, problemWords, statusOn, STEPS } from "../../state/agentStates.ts";
import { app, openNewSession, toast } from "../../state/app.ts";
import { useMachines, type Machine } from "../../state/machines.ts";
import { useProjects, type ProjectView } from "../../state/projects.ts";
import { canStartOn, pickNext, standingOf, startPlace, waitsFor } from "../../state/start.ts";
import { lastDraft } from "../../state/startDraft.ts";
import { useStore } from "../../state/store.ts";
import { escapeRemote, RemoteText } from "../../render/remoteText.tsx";
import { Button } from "../kit.tsx";
import { UnlockQuestion, useQuestions } from "../machines/questions.ts";
import { PARTS } from "../machines/waiting.tsx";
import { currentRoute } from "../router.ts";
import { answerLook } from "../shared/Ask.tsx";
import { Sentence } from "../shared/Lines.tsx";
import { machineIcon } from "../shared/machineIcon.ts";
import { LINK, Page } from "../shared/Page.tsx";
import { QUIET_TEXT, Rack, RackRow, SkeletonRack, UnderRows, useRowPage, WordButton } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { UnlockButton } from "../shared/UnlockButton.tsx";
import { SignIn } from "./SignIn.tsx";

/** The hub's answer to a change of the list: the page has it before the next status. */
const keep = (agents: AgentKind[]) => app.set((s) => ({ status: s.status && { ...s.status, settings: { ...s.status.settings, agents } } }));

/** The agent on one machine: the step it is at, and under it why it does not go on, or how to sign in. */
function OnMachine({ kind, m, machines, again }: { kind: AgentKind; m: Machine; machines: readonly Machine[]; /** Where another try can help. */ again: ReactNode }) {
  const standing = standingOf(kind, m);
  const problem = statusOn(kind, m)?.problem;
  const why = problem && (standing === "failed" || standing === "unsupported") ? problemWords(problem, kind, m) : null;
  return (
    <RackRow
      slot="agent-machine"
      part={m.id}
      icon={machineIcon(m)}
      on={standing === "ready"}
      name={<RemoteText text={m.name} />}
      line={<span className={standing === "failed" ? "text-destructive" : undefined}>{standing === "installing" && waitsFor(m) ? "Waits until it is on" : STEPS[standing]}</span>}
      below={
        standing === "sign_in" ? (
          <SignIn kind={kind} m={m} machines={machines} />
        ) : why ? (
          <div className="flex flex-col items-start gap-3">
            <Sentence text={why} className={QUIET_TEXT} />
            {standing === "failed" ? again : null}
          </div>
        ) : null
      }
    />
  );
}

/** New session, with this agent in it: in the folder that he had picked there, else the usual one, and where only one machine has the agent, on that one. */
function startWith(kind: AgentKind, machines: readonly Machine[], projects: readonly ProjectView[]): void {
  const at = lastDraft()?.place ?? startPlace(null, currentRoute(), projects, app.get().sessions);
  const [on, ...others] = machines.filter((m) => canStartOn(m, kind).can);
  pickNext(at, projects, { agent: kind, modelId: null, ...(on && others.length === 0 ? { deviceId: on.id } : {}) });
  openNewSession(at ?? undefined);
}

/** One agent: what it is, who makes it, where it works, and the one tap that adds it. For one the owner has: how it stands. */
export function AgentPage({ kind }: { kind: AgentKind }) {
  useRowPage(agentHref(kind));
  useQuestions();
  const [removing, setRemoving] = useState(false);
  const status = useStore(app, (s) => s.status);
  const stale = useStore(app, (s) => s.stale);
  const machines = useMachines();
  const a = agentInfo(kind);
  const owned = ownedAgents(status);
  const has = owned?.includes(kind) ?? false;
  const known = has || everyAgent().some((x) => x.kind === kind);
  const own = isOwnAgent(kind);
  const there = machines.filter((m) => m.device !== null);
  const works = there.filter((m) => fits(a, m));
  const say = (e: unknown) => toast(agentProblem(e, kind, null), "error");
  const names = (list: readonly Machine[]) => listed(list.map((m) => m.name));
  const add = async () => keep((await agentsApi.add(kind)).agents);
  const projects = useProjects();
  return (
    <Page slot="agent-page" title={<RemoteText text={a.name} />} backHref={AGENTS_HREF} className={PARTS}>
      {status === null || stale ? (
        <SkeletonRack rows={2} />
      ) : !known ? (
        <p className="type-row">
          This agent is not in the list.{" "}
          <a href={AGENTS_HREF} className={LINK}>
            See all agents
          </a>
        </p>
      ) : (
        <>
          <div className="flex flex-col gap-1">
            <p className="type-row text-pretty">{a.about}.</p>
            {a.maker || a.page ? (
              <p className={QUIET_TEXT}>
                {a.maker ? <>Made by {a.maker}. </> : null}
                {a.page ? (
                  <a href={a.page} target="_blank" rel="noreferrer" className={LINK}>
                    {new URL(a.page).hostname.replace(/^www\./, "")}
                  </a>
                ) : null}
              </p>
            ) : null}
            {a.note ? <p className={QUIET_TEXT}>{a.note}</p> : null}
          </div>
          {has ? (
            <>
              <UnderRows>
                <Section title="On your machines" slot="agent-machines">
                  <Rack className="-my-1">
                    {machinesFor(kind, machines).map((m) => (
                      <OnMachine
                        key={m.id}
                        kind={kind}
                        m={m}
                        machines={machines}
                        again={
                          own || kind === FIRST_AGENT ? null : (
                            <UnlockButton variant="secondary" reason={`Add ${a.name}`} run={add} onError={say}>
                              Try again
                            </UnlockButton>
                          )
                        }
                      />
                    ))}
                  </Rack>
                </Section>
              </UnderRows>
              {there.some((m) => canStartOn(m, kind).can) ? (
                <Button {...answerLook("main")} className="sm:self-start" onClick={() => startWith(kind, machines, projects)}>
                  <Sentence text={`New session with ${a.name}`} />
                </Button>
              ) : null}
            </>
          ) : (
            <>
              <p data-slot="agent-works" className="type-row text-pretty">
                <Sentence text={there.length === 0 ? "It goes on every machine that you add." : works.length === 0 ? "None of your machines can run it." : `Works on ${names(works)}.`} />
              </p>
              {owned === null ? (
                <p className={QUIET_TEXT}>Update your hub to add it.</p>
              ) : there.length === 0 || works.length > 0 ? (
                <>
                  <p className={QUIET_TEXT}>Like every program that you run, it can read your files, and the sign-ins of your other agents.</p>
                  <UnlockButton {...answerLook("main")} className="sm:self-start" verb="Add" reason={`Add ${a.name}`} run={add} onError={say} />
                </>
              ) : null}
            </>
          )}
          {has && kind !== FIRST_AGENT ? (
            own ? (
              <p className={QUIET_TEXT}>You added it with a file on that computer. Delete the file there to remove it.</p>
            ) : (
              <div>
                <WordButton tone="danger" className="-ml-3" onClick={() => setRemoving(true)}>
                  Remove
                </WordButton>
              </div>
            )
          ) : null}
        </>
      )}
      {removing ? (
        <UnlockQuestion
          title={`Remove ${escapeRemote(a.name)}?`}
          verb="Remove"
          reason={`Remove ${a.name}`}
          onClose={() => setRemoving(false)}
          onError={say}
          run={async () => {
            keep((await agentsApi.remove(kind)).agents);
            setRemoving(false);
            toast("Removed.", "success");
          }}
        >
          <p>It goes from all your machines. Your sessions stay, and so does its sign-in or key on each machine.</p>
        </UnlockQuestion>
      ) : null}
    </Page>
  );
}
