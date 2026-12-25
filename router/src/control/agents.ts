// The agents that the owner added (agents.md §3.12, files-api.md §12.1): which there are, what a device says about each,
// and the routes that add one, remove one, and open its sign-in. What a session does with its agent is in sessions/.
import { AGENT_LIST, listedAgent } from "../../../contracts/ts/src/agent-list.ts";
import { AGENT_PROFILES } from "../../../contracts/ts/src/agent-profiles.ts";
import { DEFAULTS, NEVER_REMOTE_SESSION_MODES, type AgentAuthStatus, type AgentKind } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { Db } from "./db.ts";
import type { Devices, StoredDevice } from "./devices.ts";
import { bodyOf, invalid, notFound, reply, requireStepUp, route, str, type Req, type Route } from "./http.ts";
import { asksFirst, modeAllowed } from "./owner-yes.ts";
import { FIRST_AGENT, isAdded, isOwn } from "./settings.ts";

/** The kinds that the owner can add. One that is known and passes its test nowhere now is not among them. */
const ADDABLE: ReadonlySet<AgentKind> = new Set([...AGENT_PROFILES.filter((p) => p.shown && p.kind !== FIRST_AGENT), ...AGENT_LIST].map((a) => a.kind));

const statusOf = (d: StoredDevice, kind: AgentKind): AgentAuthStatus | undefined => d.agents.find((a) => a.agent === kind);

/** Why a session of an agent cannot start on a device: `details.reason` of `agent_not_available`, or `signed_out`. */
export type AgentLack = NonNullable<AgentAuthStatus["state"]> | "not_added" | "device_outdated" | "signed_out";

/**
 * D-735: what `d` lacks for a session of `kind`; null when it can start one. Any device runs Claude. `change`: the session
 * goes on with another one's conversation, which needs a device that knows of agents, for Claude too.
 */
export function agentLack(d: StoredDevice, kind: AgentKind, added: readonly AgentKind[] | undefined, change = false): AgentLack | null {
  const status = statusOf(d, kind);
  if (kind !== FIRST_AGENT || change) {
    if (!isAdded(kind, added)) return "not_added";
    if (!d.capabilities.includes("agents")) return d.instanceId === null ? "installing" : "device_outdated"; // it never came yet
  }
  if (kind === FIRST_AGENT) return status?.kind === "none" ? "signed_out" : null;
  if (status === undefined) return isOwn(kind) ? "not_added" : "installing"; // it has not said anything about it yet
  if (status.state === "sign_in" && status.kind === "none") return "signed_out"; // refused in a reply, it runs again on a retry, as Claude does (modes.md §3.2)
  if (status.state !== "ready" && status.state !== "sign_in") return status.state ?? "failed";
  return status.phoneModes?.length === 0 ? "unsupported" : null; // it has no mode for a page
}

/** The refusal of a request for which `d` lacks the agent. */
export function lacks(d: StoredDevice, lack: AgentLack): FilesError {
  if (lack === "signed_out") return new FilesError("agent_not_signed_in", "the agent is not signed in on that device", { deviceId: d.deviceId });
  return new FilesError("agent_not_available", "that device cannot start the agent now", { deviceId: d.deviceId, reason: lack });
}

/**
 * The modes in which a page may start `kind` on `d`, the first one first (agents.md §3.12); undefined when the device names
 * none: then the lists of modes.md §6 count, as always for Claude. A mode whose id says that nobody asks is never one.
 */
export function phoneModes(d: StoredDevice | null, kind: AgentKind): string[] | undefined {
  const modes = kind === FIRST_AGENT || d === null ? undefined : statusOf(d, kind)?.phoneModes;
  return modes?.filter((m) => !(NEVER_REMOTE_SESSION_MODES as readonly string[]).includes(m));
}

/** Whether a page may start `kind` in `mode`, on `d` or, without one, on some device. */
export function startsIn(host: { readonly db: Db; readonly devices: Devices }, d: StoredDevice | null, kind: AgentKind, mode: string): boolean {
  const lists = (d === null ? host.devices.active() : [d]).map((x) => phoneModes(x, kind)).filter((modes) => modes !== undefined);
  return lists.length === 0 ? modeAllowed(host, kind, mode) : lists.some((modes) => modes.includes(mode));
}

/**
 * Whether the agent asks the owner in `mode` before every change, so that it grants nothing (auth.md §4.4, D-735). Of a mode
 * that `d` starts for a page the profile or the list says so. Where they know no more than its name, only the one that a
 * session starts in counts: the owner's yes for the project is for that. A person's own file names only such modes.
 */
export function ownerAnswers(d: StoredDevice | null, kind: AgentKind, mode: string | null): boolean {
  const modes = phoneModes(d, kind);
  if (asksFirst(mode) || mode === null || modes?.includes(mode) !== true) return asksFirst(mode);
  const of: readonly { id: string; asks?: string }[] | undefined = (AGENT_PROFILES.find((p) => p.kind === kind) ?? listedAgent(kind))?.modes;
  const asks = of?.find((m) => m.id === mode)?.asks;
  return asks === undefined ? isOwn(kind) || modes[0] === mode : asks === "changes" || asks === "plan";
}

// -- routes (files-api.md §12.1) ---------------------------------------------------------------------------

/** The list goes to every device, also when nothing in it changed: one whose setup failed tries again then. */
function setAgents(req: Req, agents: AgentKind[]) {
  const { app, at } = req;
  const same = agents.join() === (app.settings().agents ?? []).join();
  app.run(() => {
    app.updateSettings({ agents }, at);
    if (!same) app.warnings.security("settings_changed", { fields: ["agents"] }, at);
  });
  return reply(200, { agents });
}

function add(req: Req) {
  const kind = str(bodyOf(req), "kind", { max: 32 });
  if (!ADDABLE.has(kind)) throw invalid("kind", "unknown");
  requireStepUp(req);
  const agents = req.app.settings().agents ?? [];
  if (agents.includes(kind)) return setAgents(req, agents);
  if (agents.length >= DEFAULTS.addedAgentsMax) throw new FilesError("too_large", "no more agents can be added", { limitName: "addedAgentsMax", limit: DEFAULTS.addedAgentsMax, actual: agents.length + 1 });
  return setAgents(req, [...agents, kind]);
}

function remove(req: Req) {
  const { app, at } = req;
  const kind = req.params["kind"]!;
  requireStepUp(req);
  const agents = app.settings().agents ?? [];
  if (!agents.includes(kind)) return reply(200, { agents });
  const sessions = app.sessions.usersOf(kind);
  if (sessions.length > 0) throw new FilesError("invalid_state", "a session of this agent is at work", { state: "in_use", sessions });
  const out = setAgents(req, agents.filter((a) => a !== kind));
  app.sessions.endIdle(kind, at);
  return out;
}

/** The device of the address, with what it says about the agent of the address. */
function signsIn(req: Req): { d: StoredDevice; kind: AgentKind; status: AgentAuthStatus | undefined } {
  const d = req.app.devices.get(req.params["id"]!);
  if (d === null || d.revokedAt !== null) notFound("no such device");
  const kind = req.params["kind"]!;
  return { d, kind, status: statusOf(d, kind) };
}

/**
 * The computer on which a sign-in for `d` can open: itself, or for a server the one that reaches it over SSH, which is the
 * one that added it. `init` names none, so there it is the main computer. A server that came by a line has none.
 */
function openerOf(req: Req, d: StoredDevice): StoredDevice | null {
  const { devices } = req.app;
  if (d.kind === "laptop") return d;
  const o = d.addedBy !== undefined ? devices.get(d.addedBy) : d.addedVia === "line" ? null : devices.primaryLaptop();
  return o?.kind === "laptop" ? o : null;
}

const forDevice = (d: StoredDevice) => (d.kind === "laptop" ? {} : { forDevice: { deviceId: d.deviceId, name: d.name } });

/** One sign-in for an agent and a device at a time: what is still on its way to `opener` goes. */
function dropSignIns(req: Req, opener: StoredDevice, d: StoredDevice, kind: AgentKind): void {
  req.app.hub.dropWhere(opener.deviceId, (m) => {
    const server = (m["forDevice"] as { deviceId?: string } | undefined)?.deviceId ?? opener.deviceId;
    return (m.type === "agent.sign_in" || m.type === "agent.sign_in_cancel") && m["agent"] === kind && server === d.deviceId;
  });
}

async function signIn(req: Req) {
  const { app, at } = req;
  const { d, kind, status } = signsIn(req);
  const methodId = str(bodyOf(req), "methodId", { max: 64 });
  requireStepUp(req);
  const lack = agentLack(d, kind, app.settings().agents, true);
  if (lack !== null && lack !== "signed_out") throw lacks(d, lack);
  if (status?.signIn?.some((way) => way.id === methodId) !== true) throw invalid("methodId", "unknown");
  if (d.kind === "machine" && !app.sessions.there(d, at)) throw new FilesError("machine_unavailable", "the server is not there now", { deviceId: d.deviceId, reason: "machine_offline" });
  const opener = openerOf(req, d);
  if (opener === null || !app.sessions.present(opener, at)) throw new FilesError("laptop_not_present", "no computer is there on which the sign-in can open");
  if (!opener.capabilities.includes("agents")) throw lacks(opener, "device_outdated");
  const id = app.run(() => {
    dropSignIns(req, opener, d, kind);
    return app.hub.push(opener.deviceId, { type: "agent.sign_in", agent: kind, methodId, ...forDevice(d) });
  });
  const no = await app.hub.refusal(id, DEFAULTS.agentSignInOpenWaitMs);
  // `invalid_state`: one runs there already, or the agent is just being set up. That is in the device's own `agents`.
  if (no !== null && no["code"] !== "invalid_state") throw new FilesError("invalid_state", "that computer opened no window", { state: "no_window", deviceId: opener.deviceId });
  return reply(202, { opensOn: opener.deviceId });
}

function cancelSignIn(req: Req) {
  const { app } = req;
  const { d, kind } = signsIn(req);
  const o = openerOf(req, d);
  if (o === null) return reply(204);
  app.run(() => {
    dropSignIns(req, o, d, kind);
    if (o.capabilities.includes("agents") && app.hub.connected(o.deviceId)) app.hub.push(o.deviceId, { type: "agent.sign_in_cancel", agent: kind, ...forDevice(d) });
  });
  return reply(204);
}

export function agentRoutes(): Route[] {
  return [
    route("POST", "/v1/agents", ["web"], add),
    route("DELETE", "/v1/agents/{kind}", ["web"], remove),
    route("POST", "/v1/devices/{id}/agents/{kind}/sign-in", ["web"], signIn),
    route("POST", "/v1/devices/{id}/agents/{kind}/sign-in/cancel", ["web"], cancelSignIn),
  ];
}
