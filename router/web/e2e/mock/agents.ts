import type { AgentAuthStatus, AgentKind, AgentSignInMethod, SessionDetail } from "../../src/contract.ts";
import { requireStepUp } from "./auth.ts";
import { later } from "./clock.ts";
import { pickStarts, powerAway, setPower, startPower } from "./power.ts";
import { emitEvent, runTurn, sessionChanged } from "./sessions.ts";
import type { State, WebSessionRec } from "./state.ts";
import { currentStatus } from "./status.ts";
import { configOptions } from "./story.ts";
import { fail, noContent, ok, ulid, type ApiReq, type Out } from "./util.ts";
import { summary, type Viewers } from "./viewer.ts";

// The owner's other agents (files-api.md §12.1) and the change of a session's agent (§10.10). A hub that was not told to
// know them (`addedAgents`) is an older one. What a machine does with an agent, step by step, is the test's to say
// (`agentOn`). No Node here: the hub in the page has these routes too.

type Detail = SessionDetail;

/** How the next changes end: the new agent answers, it fails with this code, or it goes on starting until the test says. */
export type Ending = { fails: string } | "answers" | "holds";
const endings = new WeakMap<State, Ending>();
export const endChanges = (st: State, how: Ending): void => void endings.set(st, how);

/** The ways to sign in that a machine names: a page on a computer, a line for a terminal on a server. */
const WAYS: Record<"laptop" | "machine", AgentSignInMethod[]> = {
  laptop: [{ id: "browser", name: "Sign in with a browser", where: "here" }],
  machine: [{ id: "code", name: "Sign in with a code", where: "terminal" }],
};

type On = State["devices"][number];
const wayOf = (d: On) => WAYS[d.kind === "machine" ? "machine" : "laptop"];

/** What a machine says of one agent from now on; null: nothing any more. */
export function agentOn(d: On, kind: AgentKind, patch: Partial<AgentAuthStatus> | null): void {
  const at = d.agents.findIndex((a) => a.agent === kind);
  if (patch === null) return void (d.agents = d.agents.filter((a) => a.agent !== kind));
  const before = d.agents[at] ?? { agent: kind, kind: null, method: null, ok: false, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt: 0, signIn: wayOf(d) };
  const next = { ...before, ...patch, checkedAt: Date.now() } as AgentAuthStatus;
  next.ok = next.state === "ready";
  if (next.state !== "failed" && next.state !== "sign_in") delete next.problem;
  d.agents = at < 0 ? [...d.agents, next] : d.agents.with(at, next);
}

/** A hub that knows other agents: the owner has added these, and each machine that is on has them ready, as it has Claude. */
export function addedAgents(st: State, kinds: AgentKind[]): void {
  st.status.settings.agents = [...kinds];
  for (const d of st.devices) {
    if (d.presence !== "online") continue;
    d.agents = [];
    for (const kind of ["claude", ...kinds]) agentOn(d, kind, { state: "ready" });
  }
}

const runs = (s: Detail) => s.currentTurn != null;
const placeOf = (st: State, s: Detail): On | undefined => st.devices.find((d) => d.deviceId === (s.runnerDeviceId ?? s.lastHolderDeviceId));
const standsOn = (d: On | undefined, kind: AgentKind) => d?.agents.find((a) => a.agent === kind)?.state;

/** The session as it is while no reply of the old agent runs: it waits for its server, or is on its way to the other agent. */
const between = (st: State, on: On | undefined): Partial<Detail> => {
  const waits = on?.kind === "machine" && powerAway(st) && st.status.machine.power?.state !== "starting";
  return waits ? { state: "paused", pausedReason: "machine_offline" } : { state: "handoff", pausedReason: null };
};

/**
 * The change of an open session goes one step on: it waits for the reply and for its server, that one gets the agent if it
 * lacks it, the new agent starts, and it answers or not.
 */
function step(st: State, viewers: Viewers, s: Detail, prompt: Detail["queue"][number]["content"] | null): void {
  const change = s.agentChange;
  if (!change || change.state === "failed") return;
  const again = (ms: number) => later(ms, () => s.agentChange?.at === change.at && step(st, viewers, s, prompt));
  if (change.state === "waiting") {
    if (runs(s) || s.pausedReason === "trust_needed") return again(100);
    const [on, now] = [placeOf(st, s), between(st, placeOf(st, s))];
    if (s.state !== now.state) sessionChanged(st, viewers, s, now);
    if ((on?.kind === "machine" && powerAway(st)) || standsOn(on, change.agent) === "installing") return again(100);
    sessionChanged(st, viewers, s, { agentChange: { ...change, state: "starting" } });
    return again(600);
  }
  const how = endings.get(st) ?? "answers";
  if (how === "holds") return again(100);
  if (how !== "answers") {
    const error = { code: how.fails, message: "The agent could not go on.", retryable: true } as NonNullable<typeof change.error>;
    return sessionChanged(st, viewers, s, { state: "idle", agentChange: { ...change, state: "failed", error } });
  }
  goesOn(st, viewers, s, change.agent, prompt);
}

/** The new agent has answered: its session is the current one, with the queue, the title and the pin (stream.md §7.1). */
function goesOn(st: State, viewers: Viewers, s: Detail, agent: AgentKind, prompt: Detail["queue"][number]["content"] | null): void {
  const now = Date.now();
  const { agentChange: _, continuedBy: _by, currentTurn: _turn, ...rest } = structuredClone(s);
  const conversationId = s.conversationId ?? s.sessionId;
  const next = { ...rest, sessionId: crypto.randomUUID(), agent, conversationId, continues: s.sessionId, configOptions: configOptions(agent), currentTurn: null, permissions: [], elicitations: [], queue: [], queueLength: 0, lastSeq: 0, state: "idle", createdAt: now, updatedAt: now, lastActivityAt: now } as unknown as Detail;
  const waits = s.queue;
  st.sessions.set(next.sessionId, next);
  st.events.set(next.sessionId, []);
  sessionChanged(st, viewers, s, { state: "idle", agentChange: undefined, conversationId, continuedBy: next.sessionId, queue: [] });
  emitEvent(st, viewers, next.sessionId, "notice", `sys:${crypto.randomUUID()}`, { level: "info", title: "Conversation handed over as text", description: null });
  sessionChanged(st, viewers, next, { queue: waits.slice(1) });
  const first = prompt ?? waits[0]?.content;
  if (first) runTurn(st, viewers, next, waits[0]?.promptId ?? `prm_${ulid()}`, first as never);
}

export function agentsRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  const body = (r.body ?? {}) as Record<string, unknown>;
  const { settings } = st.status;
  const told = () => viewers.statusChanged(currentStatus(st));
  if (r.path === "/v1/agents" && r.method === "POST") {
    requireStepUp(ws);
    const kind = String(body.kind ?? "");
    const have = settings.agents ?? [];
    if (!/^[a-z][a-z0-9-]*$/.test(kind)) fail(422, "invalid_request", { field: "kind" });
    if (!have.includes(kind) && have.length >= 10) fail(413, "too_large", { limitName: "addedAgentsMax", limit: 10 });
    if (!have.includes(kind)) {
      settings.agents = [...have, kind];
      for (const d of st.devices) if (d.presence === "online") agentOn(d, kind, { state: "installing" });
      told();
    }
    return ok({ agents: settings.agents });
  }
  let m = /^\/v1\/agents\/([^/]+)$/.exec(r.path);
  if (m && r.method === "DELETE") {
    requireStepUp(ws);
    const kind = decodeURIComponent(m[1]!);
    if ([...st.sessions.values()].some((s) => s.agent === kind && runs(s))) fail(409, "invalid_state", { state: "in_use" });
    settings.agents = (settings.agents ?? []).filter((k) => k !== kind);
    for (const d of st.devices) agentOn(d, kind, null);
    told();
    return ok({ agents: settings.agents });
  }
  m = /^\/v1\/devices\/([^/]+)\/agents\/([^/]+)\/sign-in(\/cancel)?$/.exec(r.path);
  if (m && r.method === "POST") {
    const d = st.devices.find((x) => x.deviceId === decodeURIComponent(m![1]!)) ?? fail(404, "not_found");
    const kind = decodeURIComponent(m[2]!);
    if (m[3]) {
      agentOn(d, kind, { signingIn: undefined });
      told();
      return noContent();
    }
    requireStepUp(ws);
    // The page of a server opens on the computer that added it, or on the first one.
    const on = d.kind === "laptop" ? d : (st.devices.find((x) => x.deviceId === d.addedBy) ?? st.devices.find((x) => x.kind === "laptop"));
    if (on?.presence !== "online") fail(409, "laptop_not_present");
    const has = d.agents.find((a) => a.agent === kind);
    if (!has?.signIn?.some((w) => w.id === body.methodId)) fail(409, "agent_not_available", { deviceId: d.deviceId, reason: has?.state ?? "not_added" });
    agentOn(d, kind, { signingIn: true });
    told();
    return ok({ opensOn: on!.deviceId }, 202);
  }
  m = /^\/v1\/sessions\/([^/]+)\/agent(\/cancel)?$/.exec(r.path);
  if (!m || r.method !== "POST") return null;
  const s = (st.sessions.get(decodeURIComponent(m[1]!)) ?? fail(404, "session_not_found")) as Detail;
  if (m[2]) {
    if (!s.agentChange || s.agentChange.state === "failed") fail(409, "invalid_state");
    sessionChanged(st, viewers, s, { agentChange: undefined, pausedReason: null, ...(runs(s) ? {} : { state: "idle" }) });
    return ok({ session: summary(s) }, 202);
  }
  const agent = String(body.agent ?? "");
  if (s.continuedBy) fail(409, "invalid_state", { state: "not_current", sessionId: s.continuedBy });
  if (agent === s.agent) return ok({ changed: false });
  if (s.agentChange && s.agentChange.state !== "failed") {
    // The same tap, sent again.
    if (s.agentChange.agent === agent) return ok({ session: summary(s) }, 202);
    fail(409, "invalid_state", { state: "agent_change" });
  }
  const on = placeOf(st, s);
  const state = standsOn(on, agent);
  if (state === "sign_in") fail(409, "agent_not_signed_in", { deviceId: on!.deviceId });
  // A server that is off gets what it lacks once it is on, and the tap is the owner's Start (modes.md §8.1).
  const off = on?.kind === "machine" && powerAway(st);
  if (state !== "ready" && !(off && state === "installing")) fail(409, "agent_not_available", { deviceId: on?.deviceId ?? null, reason: state ?? "not_added" });
  if (pickStarts(st, on?.deviceId)) {
    startPower(st, ws, (patch) => setPower(st, patch, (_, x, p) => sessionChanged(st, viewers, x, p)));
    told();
  }
  if (body.when === "now" && runs(s)) {
    const { turnId } = s.currentTurn!;
    s.currentTurn = null;
    s.state = "idle";
    emitEvent(st, viewers, s.sessionId, "turn.ended", `turn:${turnId}:end`, { turnId, stopReason: "cancelled", error: null });
  }
  sessionChanged(st, viewers, s, { agentChange: { agent, state: "waiting", at: Date.now() } });
  const prompt = Array.isArray(body.prompt) ? (body.prompt as Detail["queue"][number]["content"]) : null;
  later(runs(s) ? 100 : 0, () => step(st, viewers, s, prompt));
  return ok({ session: summary(s) }, 202);
}
