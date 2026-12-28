import { Gauge } from "lucide-react";
import type { ComponentProps } from "react";
import type { SessionSummary } from "../../contract.ts";
import { RemoteText } from "../../render/remoteText.tsx";
import { agentHref, FIRST_AGENT } from "../../state/agents.ts";
import { app } from "../../state/app.ts";
import { hasServer, machineOf, type Machine } from "../../state/machines.ts";
import { projectName, projectOf, type ProjectView } from "../../state/projects.ts";
import { sessionTitle } from "../../state/sessions.ts";
import { useStore } from "../../state/store.ts";
import { EMPTY, signInWords } from "../../state/words.ts";
import { SOON, useJoined } from "../home/motion.tsx";
import { COVER, ROW } from "../home/Tree.tsx";
import { goesOn, nowWords } from "../home/words.ts";
import { inOrder } from "../projects/nowWords.ts";
import { useSteady } from "../projects/steady.ts";
import { href } from "../router.ts";
import { Sentence } from "../shared/Lines.tsx";
import { Loaded } from "../shared/Loaded.tsx";
import { Notices } from "../shared/Notices.tsx";
import { LINK } from "../shared/Page.tsx";
import { QUIET_TEXT, RackRow, Rows } from "../shared/Rack.tsx";
import { Section } from "../shared/Section.tsx";
import { SkeletonValue } from "../shared/Skeletons.tsx";
import { agentWords } from "./agentWords.ts";
import { limitsWords } from "./limits.ts";
import { LimitsSheet } from "./LimitsSheet.tsx";
import { MachinePage, type MachineParts } from "./MachinePage.tsx";
import { MachinesScreen, type ListParts } from "./MachinesScreen.tsx";
import { cn } from "@/lib/utils";

// Machines on the page with sessions of our own: the list with what they may cost a day, and a machine's page with the
// sessions that are there and the agents that run them. The rest of both is the same on either side of the page.

/** So many sessions that are done stand under the ones that go on. */
const DONE_SHOWN = 3;

/**
 * One session on this machine: its title, what it does now in Home's words, and its project, where Home's own row has the
 * machine. The row opens it.
 */
function SessionLine({ s, machines, project, now }: { s: SessionSummary; machines: readonly Machine[]; project: ProjectView | null; now: number }) {
  const words = nowWords(s, machines, now);
  const joined = useJoined();
  return (
    <li
      data-slot="session-row"
      data-session={s.sessionId}
      data-part={s.sessionId}
      className={cn(ROW, joined && SOON, "-mx-2 grid min-h-11 grid-cols-[minmax(0,1fr)_auto] content-center items-baseline gap-x-3.5 px-2 py-2 md:-mx-3 md:px-3 @2xl/page:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)_minmax(0,9.5em)]")}
    >
      <a href={href(["s", s.sessionId])} data-row-link className={cn(COVER, "col-span-full line-clamp-2 type-row font-medium [overflow-wrap:anywhere] @2xl/page:col-span-1")}>
        <RemoteText text={sessionTitle(s)} />
      </a>
      <span className={cn(QUIET_TEXT, "min-w-0 truncate tabular-nums", words.needsYou && "text-brand-text")}>
        <Sentence text={words.text} />
      </span>
      <span className={cn(QUIET_TEXT, "max-w-[9.5em] min-w-0 justify-self-end truncate")}>{project ? <RemoteText text={projectName(project)} /> : null}</span>
    </li>
  );
}

const Sessions: MachineParts["Sessions"] = ({ m, sessions, machines, projects, now }) => {
  const keep = useSteady();
  // What needs the owner first, then what works or waits, then what was done last; each row where it was seen.
  const here = inOrder(
    sessions.filter((x) => machineOf(x, machines)?.id === m.id),
    keep,
  );
  const shown = [...here.filter(goesOn), ...here.filter((x) => !goesOn(x)).slice(0, DONE_SHOWN)];
  if (shown.length === 0) return null;
  return (
    <Section title="Sessions here" slot="machine-sessions">
      <Rows>
        {shown.map((x) => (
          <SessionLine key={x.sessionId} s={x} machines={machines} project={projectOf(x, projects)} now={now} />
        ))}
      </Rows>
    </Section>
  );
};

const Agents: MachineParts["Agents"] = ({ m, warnings, now }) => {
  const agents = (m.device?.agents ?? []).map((a) => ({ a, words: agentWords(a, now) }));
  if (agents.length + warnings.length === 0) return null;
  return (
    <Section title="Agents and tools" slot="machine-agents" className="gap-3">
      <div className="flex flex-col gap-3.5">
        {agents.map(({ a, words }) => (
          <div key={a.agent} data-slot="agent" className="flex flex-wrap items-baseline gap-x-2.5">
            <RemoteText className="type-row font-medium" text={words.name} />
            {a.cliVersion ? <RemoteText className={QUIET_TEXT} text={a.cliVersion} /> : null}
            <span className="w-full type-quiet text-muted-foreground">
              <Sentence text={`${words.line}.`} className={words.out ? "text-destructive" : undefined} />
              {a.state && a.state !== "ready" && a.agent !== FIRST_AGENT ? (
                <>
                  {" "}
                  <a href={agentHref(a.agent)} className={LINK}>
                    {a.state === "sign_in" ? "Sign in" : "See more"}
                  </a>
                </>
              ) : words.out ? (
                <Sentence text={` ${signInWords(m, a.agent)}.`} />
              ) : null}
            </span>
          </div>
        ))}
        <Notices warnings={warnings} />
      </div>
    </Section>
  );
};

const NoServer: ListParts["NoServer"] = () => (
  <p data-slot="no-server" className={QUIET_TEXT}>
    {EMPTY.server}
  </p>
);

const LimitsRow: ListParts["LimitsRow"] = ({ status, onOpen }) => {
  const stale = useStore(app, (s) => s.stale);
  if (!hasServer(status.machine)) return null;
  return (
    <RackRow
      slot="limits-row"
      part="limits"
      icon={Gauge}
      name="Daily limits"
      heading
      line={
        <Loaded loading={stale} skeleton={<SkeletonValue className="w-40" />}>
          {/* A limit is never cut: where it has no room on one line, it takes two. */}
          <span className="block text-balance">{limitsWords(status.settings)}</span>
        </Loaded>
      }
      onOpen={onOpen}
      action={null}
    />
  );
};

const PAGE: MachineParts = { Sessions, Agents };
const LIST: ListParts = { NoServer, LimitsRow, LimitsSheet };

export const OurMachinePage = (props: Omit<ComponentProps<typeof MachinePage>, "ours">) => <MachinePage {...props} ours={PAGE} />;
export const OurMachinesScreen = () => <MachinesScreen ours={LIST} />;
