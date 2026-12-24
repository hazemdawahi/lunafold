import type { AgentAuthStatus, AgentKind, SessionDetail, SessionSummary } from "../contract.ts";
import { agentName } from "./agents.ts";
import { whenSignedOut } from "./app.ts";
import type { Machine } from "./machines.ts";
import { createStore, useStore } from "./store.ts";

// The model of a session. An open session's `configOptions` name it (ACP, category "model"); the list of sessions does
// not carry it yet, so the name last seen for a session is kept (state/remember.ts) and a session that was never open
// shows its agent. What a new session can start with is what a newer hub says of each agent on a machine. A model's name
// is the hub's, with its version ("Opus 5.6"), and every place shows it whole.

interface Choice {
  value: string;
  name: string;
  description?: string | null;
}

export interface ModelChoice {
  id: string;
  name: string;
  note: string | null;
  current: boolean;
}

export interface ModelGroup {
  agent: string;
  name: string;
  models: ModelChoice[];
}

type Detail = Pick<SessionDetail, "agent" | "configOptions">;

/** The model last seen for each session, by its name. */
export const models = createStore<{ seen: Readonly<Record<string, string>> }>({ seen: {} });
whenSignedOut(() => models.set({ seen: {} }));

/** Notes the model of a session whose detail has come, for the rows that have only its summary. */
export function noteModel(detail: Pick<SessionDetail, "sessionId" | "agent" | "configOptions">): void {
  const { label, known } = modelOf(detail, detail);
  const { seen } = models.get();
  if (known && seen[detail.sessionId] !== label) models.set({ seen: { ...seen, [detail.sessionId]: label } });
}

/** The model of a session, from its detail where that is there, else as last seen. */
export function useModel(session: Pick<SessionSummary, "sessionId" | "agent">, detail?: Detail | null): ReturnType<typeof modelOf> {
  return modelOf(session, detail, useStore(models, (s) => s.seen));
}

const text = (v: unknown): v is string => typeof v === "string" && v !== "";

/** The model option of a session and its choices; options may stand in groups. Anything unexpected is no option. */
function modelOption(detail: Detail | null | undefined): { id: string; current: string | null; choices: Choice[] } | null {
  const list = Array.isArray(detail?.configOptions) ? detail.configOptions : [];
  const o = list.find((x) => x && typeof x === "object" && (x.category === "model" || x.id === "model"));
  if (!o || !Array.isArray(o.options)) return null;
  const flat = (o.options as unknown[]).flatMap((x) => {
    const inner = (x as { options?: unknown } | null)?.options;
    return Array.isArray(inner) ? (inner as unknown[]) : [x];
  });
  const choices = flat.filter((x): x is Choice => !!x && typeof x === "object" && text((x as Choice).value) && text((x as Choice).name));
  return { id: o.id, current: text(o.currentValue) ? o.currentValue : null, choices };
}

/** The model a session runs with. `known` is false when only its agent is known: the label is then the agent's name. */
export function modelOf(session: Pick<SessionSummary, "sessionId" | "agent">, detail?: Detail | null, seen?: Readonly<Record<string, string>>): { agent: string; label: string; known: boolean } {
  const agent = agentName(session.agent);
  const option = modelOption(detail);
  const name = option?.choices.find((c) => c.value === option.current)?.name ?? seen?.[session.sessionId];
  return name ? { agent, label: name, known: true } : { agent, label: agent, known: false };
}

/** "Claude Opus 5.6": the agent and its model in one name, for a place with no room for both. */
export function agentAndModel({ agent, label, known }: ReturnType<typeof modelOf>): string {
  return known && !label.toLowerCase().startsWith(agent.toLowerCase()) ? `${agent} ${label}` : label;
}

/**
 * The models of an open session by agent, its own first; empty while the session does not say. What another agent
 * offers is not known before it has run, so the group of each other one in `agents` has no models.
 */
export function modelGroups(detail: Detail | null | undefined, agents: readonly AgentKind[] = []): ModelGroup[] {
  if (!detail) return [];
  const option = modelOption(detail);
  const models = (option?.choices ?? []).map((c) => ({ id: c.value, name: c.name, note: text(c.description) ? c.description : null, current: c.value === option!.current }));
  const others = agents.filter((a) => a !== detail.agent).map((a) => ({ agent: a, name: agentName(a), models: [] }));
  return models.length + others.length === 0 ? [] : [{ agent: detail.agent, name: agentName(detail.agent), models }, ...others];
}

/** What a newer hub says of an agent on a machine: the models it can start with there. Today's says nothing of them. */
type Offering = AgentAuthStatus & { models?: unknown };

function offeredOn(m: Machine, agent: AgentKind): ModelChoice[] {
  return (m.device?.agents ?? []).flatMap((a) => {
    const { models: list } = a as Offering;
    if (a.agent !== agent || !a.ok || !Array.isArray(list)) return [];
    return (list as Array<{ id?: unknown; name?: unknown; description?: unknown } | null>).flatMap((x) => (x && text(x.id) && text(x.name) ? [{ id: x.id, name: x.name, note: text(x.description) ? x.description : null, current: false }] : []));
  });
}

/**
 * The models a new session can start with, by agent: those of the machine it starts on, else of any other one. Empty for
 * a hub that does not say: the agent then takes its own default, and there is nothing to choose.
 */
export function startModels(agents: readonly AgentKind[], machines: readonly Machine[], on: Machine | null = null): ModelGroup[] {
  return agents.flatMap((agent) => {
    const list = [...(on ? [on] : []), ...machines].map((m) => offeredOn(m, agent)).find((x) => x.length > 0);
    return list ? [{ agent, name: agentName(agent), models: list }] : [];
  });
}

/**
 * Changes the model of a session. Today's hub has no route for it, so this is null and the model is a label; the build
 * that brings the route puts the call here, and every model chip opens its list.
 */
export const setModel: ((session: SessionSummary, modelId: string) => Promise<void>) | null = null;

/** Goes on with another agent in the same session: null, and the agent a label, until the hub has a route for it. */
export const setAgent: ((session: SessionSummary, agent: AgentKind) => Promise<void>) | null = null;
