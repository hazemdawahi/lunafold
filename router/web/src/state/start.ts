import { useMemo } from "react";
import type { AgentKind, AgentState } from "../contract.ts";
import type { Route } from "../ui/addresses.ts";
import { agentName, agentsOf, FIRST_AGENT, isOwnAgent, isReady } from "./agents.ts";
import { app, whenSignedOut, type NewSessionAt } from "./app.ts";
import { machineOf, useMachines, type Machine } from "./machines.ts";
import { models, startModels, type ModelChoice } from "./models.ts";
import { canTake } from "./moves.ts";
import { projectAt, projectByAddress, projectName, projectOf, useProjects, type ProjectView } from "./projects.ts";
import { sortedSessions, type SessionMap } from "./sessions.ts";
import { createStore, useStore } from "./store.ts";

// What the next session starts with. Its project is the one the owner is looking at, else the one he used last. Its
// agent, its machine and its model are the ones used last in that project, until he picks others: on New session or at
// the top of the project's page, which show the same picks. A project without a session starts with what he set for all
// of them (Settings), else as the last session anywhere. The request names the machine, so that no session starts on one
// that the page has not said (files-api.md §10.3, D-452).

/** Where a session starts: a folder in a linked one. "" is the linked folder itself. */
export interface Place {
  spaceId: string;
  cwd: string;
}

/** What the owner has picked for the next session of a project; the rest is as last time. */
export interface StartPicks {
  agent?: AgentKind;
  deviceId?: string;
  modelId?: string;
}

/** In place of a model: the agent takes its own, whichever one was used last. */
export const DEFAULT_MODEL = "";

export interface StartWith {
  agent: AgentKind;
  /** The model by its name; null where the agent takes its own default. */
  model: string | null;
  /** The same for the request, where the hub starts a session with the model it is told. */
  modelId?: string;
  /** The session whose model this would be, while this browser has never seen it: the page asks (state/details.ts). */
  asks?: string;
  /**
   * Null while there is none, or while the owner has to pick one: the one used last is away. Where nothing else is on, it is
   * the one that is away all the same, and the session waits for it.
   */
  machine: Machine | null;
  /** The machine it would be, while that one cannot take a session. Nothing is picked in its place. */
  away?: Machine;
  /** The agent of the last session here. */
  last?: AgentKind;
}

export interface StartInput {
  sessions: SessionMap;
  projects: readonly ProjectView[];
  machines: readonly Machine[];
  /** The model last seen for each session (state/models.ts). */
  seen: Readonly<Record<string, string>>;
  picked?: StartPicks;
  /** What he set for every project that has had no session. */
  usual?: StartPicks;
}

/** How an agent stands on a machine: its own word (agents.md §3.12), or `update` for a Lunafold that knows only the first one. */
export type Standing = AgentState | "update";

export function standingOf(agent: AgentKind, m: Machine): Standing {
  const said = m.device?.agents ?? [];
  const a = said.find((x) => x.agent === agent);
  if (a) return isReady(a) ? "ready" : (a.state ?? "sign_in");
  // The file of an own agent is on its own computer alone.
  if (isOwnAgent(agent)) return "unsupported";
  // A machine that has not said which agents it has is taken at its best.
  if (said.length === 0) return "ready";
  if (agent === FIRST_AGENT) return "sign_in";
  return said.some((x) => x.state) ? "installing" : "update";
}

/** Whether an agent can work on a machine. */
export const worksOn = (agent: AgentKind, m: Machine): boolean => standingOf(agent, m) === "ready";

/** A machine installs nothing while it is off or away: an agent that it lacks comes once it is back. */
export const waitsFor = (m: Pick<Machine, "state">): boolean => m.state !== "online" && m.state !== "starting";

/** Why an agent cannot start on a machine: `there` is "there", or "on build-box". Remote text. */
export function standingWords(agent: AgentKind, m: Machine, there = "there"): string {
  const name = agentName(agent);
  switch (standingOf(agent, m)) {
    case "update":
      return `Update ${m.name} first.`;
    case "installing":
      return waitsFor(m) ? `${name} waits for ${m.name}.` : `${name} is being installed ${there}.`;
    case "sign_in":
      return `${name} is not signed in ${there}.`;
    case "unsupported":
      return `${name} does not run ${there}.`;
    default:
      return `${name} did not start ${there}.`;
  }
}

/** A server that is off, or on its way, gets an agent that it lacks once it is on: a session waits for both (files-api.md §10.3). */
export const installsFirst = (agent: AgentKind, m: Machine): boolean => m.state !== "online" && canTake(m) && standingOf(agent, m) === "installing";

/** Whether a session with this agent can start there, and why not where its state does not say it. */
export function canStartOn(m: Machine, agent: AgentKind): { can: boolean; why: string | null } {
  if (!canTake(m)) return { can: false, why: null };
  const can = worksOn(agent, m) || installsFirst(agent, m);
  return { can, why: can ? null : standingWords(agent, m) };
}

/** What a server that is off does before the session begins there; null for a machine that is on. Remote text. */
export function startsFirst(agent: AgentKind, m: Machine): string | null {
  if (m.state !== "off" || !canStartOn(m, agent).can) return null;
  return `It starts first${installsFirst(agent, m) ? ` and installs ${agentName(agent)}` : ""}.`;
}

/**
 * Whether a session can only wait for a machine that is away: no other one is on, and it is the one where the hub starts a
 * session whose request names none (modes.md §1). One that names a machine that is away is refused.
 */
const waitsForIt = (m: Machine, agent: AgentKind, machines: readonly Machine[]): boolean =>
  m.startsNew && m.device !== null && !canTake(m) && worksOn(agent, m) && !machines.some((x) => canStartOn(x, agent).can);

/**
 * The model by the owner's pick, else the one seen last. Where the hub says which models there are, the page says what
 * the request will ask for; today's hub takes none, and the page says the last one.
 */
function modelFor(picked: string | undefined, last: string | null, offered: readonly ModelChoice[]): Pick<StartWith, "model" | "modelId"> {
  if (offered.length === 0) return { model: last };
  const m = offered.find((x) => (picked === undefined ? x.name === last : x.id === picked));
  return m ? { model: m.name, modelId: m.id } : { model: null };
}

export function startsWith(at: Partial<NewSessionAt> | null, { sessions, projects, machines, seen, picked = {}, usual = {} }: StartInput): StartWith {
  const project = at?.spaceId ? projectAt(at.spaceId, at.cwd ?? "", projects) : null;
  const all = sortedSessions(sessions);
  const own = project ? all.filter((s) => projectOf(s, projects)?.id === project.id) : [];
  const before = own.length > 0 ? own : all;
  const pick = own.length > 0 ? picked : { ...usual, ...picked };
  const agent = pick.agent ?? before[0]?.agent ?? FIRST_AGENT;
  const first = machines.find((m) => m.startsNew) ?? null;
  const wanted = machines.find((m) => m.id === pick.deviceId) ?? before.map((s) => machineOf(s, machines)).find((m) => m !== null) ?? first;
  const machine = wanted && (canStartOn(wanted, agent).can || waitsForIt(wanted, agent, machines)) ? wanted : null;
  const away = wanted && !machine ? wanted : undefined;
  const same = before.filter((s) => s.agent === agent);
  const known = same.find((s) => seen[s.sessionId]);
  const model = modelFor(pick.modelId, known ? seen[known.sessionId]! : null, startModels([agent], machines, machine)[0]?.models ?? []);
  const asks = pick.modelId === undefined && same[0] && known !== same[0] ? { asks: same[0].sessionId } : {};
  return { agent, ...model, ...asks, machine, ...(away ? { away } : {}), ...(before[0] ? { last: before[0].agent } : {}) };
}

/** Under this key stand the picks of no project in particular: what he set for all that have had no session. */
const ANY = "";
const USUAL_KEY = "lunafold.startWith";

/** Those picks from the last visit: text from outside, and what is not as expected is left out. */
function keptPicks(): StartPicks {
  try {
    const kept = JSON.parse(localStorage.getItem(USUAL_KEY) ?? "null") as Record<string, unknown> | null;
    return Object.fromEntries((["agent", "deviceId", "modelId"] as const).flatMap((k) => (typeof kept?.[k] === "string" ? [[k, kept[k]]] : [])));
  } catch {
    return {};
  }
}

function keepPicks(picks: StartPicks | null): void {
  try {
    if (picks) localStorage.setItem(USUAL_KEY, JSON.stringify(picks));
    else localStorage.removeItem(USUAL_KEY);
  } catch {
    // private mode
  }
}

/**
 * The picks for the next session, by project. They last until that session starts, or the web session ends; the ones for
 * no project in particular are a setting, and stay in this browser until it is signed out.
 */
const nextPicks = createStore<{ byProject: Readonly<Record<string, StartPicks>> }>({ byProject: { [ANY]: keptPicks() } });
whenSignedOut(() => {
  keepPicks(null);
  nextPicks.set({ byProject: {} });
});

const keyOf = (at: Partial<NewSessionAt> | null, projects: readonly ProjectView[]): string => (at?.spaceId ? (projectAt(at.spaceId, at.cwd ?? "", projects)?.id ?? at.spaceId) : ANY);

/** Picks something for the next session of a project; `null` in place of a pick takes it back. */
export function pickNext(at: Partial<NewSessionAt> | null, projects: readonly ProjectView[], patch: { [K in keyof StartPicks]: StartPicks[K] | null }): void {
  const key = keyOf(at, projects);
  const picks = Object.fromEntries(Object.entries({ ...nextPicks.get().byProject[key], ...patch }).filter(([, v]) => v !== null)) as StartPicks;
  nextPicks.set((s) => ({ byProject: { ...s.byProject, [key]: picks } }));
  if (key === ANY) keepPicks(picks);
}

/** What was picked before for this project's next session. */
export function nextPicksOf(at: Partial<NewSessionAt> | null, projects: readonly ProjectView[]): StartPicks {
  return nextPicks.get().byProject[keyOf(at, projects)] ?? {};
}

/** The session has started: the next one there is as this one was. */
export function forgetNext(at: Partial<NewSessionAt> | null, projects: readonly ProjectView[]): void {
  const key = keyOf(at, projects);
  if (key !== ANY) nextPicks.set((s) => ({ byProject: Object.fromEntries(Object.entries(s.byProject).filter(([k]) => k !== key)) }));
}

export function useStartWith(at: Partial<NewSessionAt> | null): StartWith {
  const sessions = useStore(app, (s) => s.sessions);
  const seen = useStore(models, (s) => s.seen);
  const projects = useProjects();
  const machines = useMachines();
  const [spaceId, cwd] = [at?.spaceId ?? null, at?.cwd ?? null];
  const key = keyOf({ spaceId, cwd }, projects);
  const { [key]: picked, [ANY]: usual } = useStore(nextPicks, (s) => s.byProject);
  return useMemo(() => {
    const input = { sessions, projects, machines, seen, picked, usual };
    const start = startsWith({ spaceId, cwd }, input);
    // The agent used last may be gone from every machine: the first one that works takes its place.
    const works = agentsOf(machines);
    return machines.length === 0 || start.machine !== null || works.includes(start.agent) ? start : startsWith({ spaceId, cwd }, { ...input, picked: { ...picked, agent: works[0] } });
  }, [spaceId, cwd, sessions, projects, machines, seen, picked, usual]);
}

/** The project of the page the owner is on; null on one that belongs to no project. */
export function projectHere(r: Route, projects: readonly ProjectView[], sessions: SessionMap): ProjectView | null {
  const [a, b] = r.parts;
  if (!b) return null;
  const at = (k: string) => r.query.get(k) ?? "";
  switch (a) {
    case "p":
      return projectByAddress(b, at("root"), projects);
    case "files":
    case "file":
    case "edit":
      return projectAt(b, at("path"), projects);
    case "deleted":
      return projectAt(b, at("prefix"), projects);
    case "s":
      return sessions[b] ? projectOf(sessions[b], projects) : null;
    default:
      return null;
  }
}

/** Where New session opens: where it was asked for, else the project the owner looks at, else the one he used last. */
export function startPlace(at: Partial<NewSessionAt> | null, r: Route, projects: readonly ProjectView[], sessions: SessionMap): Place | null {
  if (at?.spaceId) return { spaceId: at.spaceId, cwd: at.cwd ?? "" };
  // Nothing starts in a folder that is gone.
  const there = (p: ProjectView | null): p is ProjectView => p !== null && !p.missing;
  const p = [projectHere(r, projects, sessions), ...sortedSessions(sessions).map((s) => projectOf(s, projects)), ...projects].find(there);
  return p ? { spaceId: p.spaceId, cwd: p.root } : null;
}

/** "shop", "shop/web" for a folder inside it, "All of dev" for the linked folder itself. Remote text. */
export function placeName(place: Place, projects: readonly ProjectView[]): string {
  const p = projectAt(place.spaceId, place.cwd, projects);
  if (!p) return place.cwd || "Your folder";
  if (p.root === place.cwd) return projectName(p);
  return p.root === "" ? place.cwd : `${projectName(p)}/${place.cwd.slice(p.root.length + 1)}`;
}
