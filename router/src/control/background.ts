// Without sessions of our own (config.md §3, D-1082 to D-1086): what this router refuses while they are off, and what stays.
// Each of its routes and messages stands in exactly one list. A route that stands in none is refused.
import type { GuardConfirmation, MessageType } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { Route } from "./http.ts";
import type { Principal } from "./types.ts";

/** files-api.md §2.1. `POST /v1/auth/login/options` with `ownerYes` is refused where that is read (routes-auth.ts). */
export const ROUTES = {
  refused: [
    "PUT /v1/mode", "POST /v1/sessions", "PATCH /v1/sessions/{id}", "GET /v1/session-requests/{requestId}",
    "DELETE /v1/session-requests/{requestId}", "POST /v1/session-requests/{requestId}/trust", "GET /v1/sessions/{id}/events",
    "GET /v1/sessions/{id}/event-keys", "POST /v1/sessions/{id}/trust", "POST /v1/sessions/{id}/resume", "POST /v1/sessions/{id}/prompt",
    "DELETE /v1/sessions/{id}/queue/{promptId}", "POST /v1/sessions/{id}/cancel", "POST /v1/sessions/{id}/bring-back",
    "POST /v1/sessions/{id}/run-on", "POST /v1/sessions/{id}/retry", "POST /v1/sessions/{id}/agent", "POST /v1/sessions/{id}/agent/cancel",
    "POST /v1/sessions/{id}/agent-mode", "POST /v1/sessions/{id}/permissions/{requestId}", "POST /v1/sessions/{id}/elicitations/{requestId}",
    "POST /v1/agents", "DELETE /v1/agents/{kind}", "POST /v1/devices/{id}/agents/{kind}/sign-in",
    "POST /v1/devices/{id}/agents/{kind}/sign-in/cancel",
  ],
  /** Only a computer: it settles there what became of the leases of its own terminals. */
  laptop: ["GET /v1/sessions", "GET /v1/sessions/{id}"],
  stays: [
    "GET /v1/health", "GET /v1/status", "GET /v1/settings", "PATCH /v1/settings", "GET /v1/mode", "GET /v1/devices", "POST /v1/devices",
    "PATCH /v1/devices/{id}", "DELETE /v1/devices/{id}", "POST /v1/devices/{id}/rotate-token", "POST /v1/devices/{id}/whole-folder", "POST /v1/enrollment-codes", "POST /v1/enroll",
    "POST /v1/enroll/check", "POST /v1/adds/{id}/answer", "POST /v1/adds/{id}/stopped", "DELETE /v1/adds/{id}", "GET /v1/machine",
    "GET /v1/machine/sizes", "POST /v1/machine/start", "POST /v1/machine/stop", "POST /v1/machine/resize",
    "POST /v1/bootstrap", "POST /v1/setup-codes", "POST /v1/admin/rotate-token", "POST /v1/auth/register/options", "POST /v1/auth/register/verify",
    "POST /v1/auth/login/options", "POST /v1/auth/login/verify", "POST /v1/auth/logout", "GET /v1/auth/me", "GET /v1/passkeys",
    "PATCH /v1/passkeys/{id}", "DELETE /v1/passkeys/{id}", "DELETE /v1/owner-yes", "GET /v1/web-sessions", "DELETE /v1/web-sessions/{id}",
    "GET /v1/app-passwords", "POST /v1/app-passwords", "DELETE /v1/app-passwords/{id}", "POST /v1/admin-token-requests",
    "GET /v1/admin-token-requests/{id}", "POST /v1/admin-token-requests/{id}/approve", "POST /v1/admin-token-requests/{id}/deny",
    "GET /v1/spaces", "POST /v1/spaces", "PATCH /v1/spaces/{spaceId}", "GET /v1/projects", "PATCH /v1/projects/{projectId}", "GET /v1/ns/{ns}/index",
    "GET /v1/ns/{ns}/entries", "GET /v1/ns/{ns}/entry", "POST /v1/ns/{ns}/commit", "GET /v1/ns/{ns}/changes", "GET /v1/ns/{ns}/history",
    "POST /v1/ns/{ns}/restore", "GET /v1/ns/{ns}/deleted", "GET /v1/ns/{ns}/locks", "POST /v1/ns/{ns}/locks",
    "POST /v1/ns/{ns}/locks/{lockId}/refresh", "DELETE /v1/ns/{ns}/locks/{lockId}", "GET /v1/ns/{ns}/conflicts", "GET /v1/guards",
    "POST /v1/guards/{id}/confirm", "POST /v1/guards/{id}/reject", "POST /v1/ns/{ns}/purge", "POST /v1/blobs/missing", "PUT /v1/blobs/{sha256}",
    "POST /v1/blobs/batch", "GET /v1/blobs/{sha256}", "POST /v1/blobs/batch-get", "GET /v1/ns/{ns}/file", "GET /v1/ns/{ns}/zip",
    "DELETE /v1/sessions/{id}",
    "GET /v1/push", "PATCH /v1/push", "POST /v1/push/addresses", "DELETE /v1/push/addresses/{pushId}", "POST /v1/push/test",
    "PUT /v1/devices/{id}/start-key", "GET /v1/devices/{id}/start-key", "DELETE /v1/devices/{id}/start-key",
    "GET /v1/values", "PUT /v1/values/files", "DELETE /v1/values/files", "POST /v1/values/again", "GET /v1/values/mine", "GET /v1/values/mine/copy", "GET /v1/values/recovery",
    "POST /v1/values/yes/options", "POST /v1/values/yes", "DELETE /v1/values/yes/{id}", "POST /v1/values/mine/have", "POST /v1/values/hold/end",
    "POST /v1/values/refused", "GET /v1/values/owner/copies", "POST /v1/values/owner/copies",
    "POST /v1/join-doors", "POST /v1/join-requests", "PUT /v1/join-requests/{id}/steps/{step}",
    "GET /v1/join-requests/{id}/trust", "PUT /v1/join-requests/{id}/trust/{n}", "GET /v1/join-requests/{id}", "POST /v1/join-requests/{id}/again",
    "POST /v1/join-requests/{id}/device", "POST /v1/join-requests/{id}/withdraw", "POST /v1/join-requests/{id}/yes/options",
    "POST /v1/join-requests/{id}/yes", "POST /v1/join-requests/{id}/deny",
    "POST /v1/machines/{id}/stop", "POST /v1/machines/{id}/start", "POST /v1/machines/{id}/restart", "POST /v1/machines/{id}/start-key",
    "GET /v1/ports", "POST /v1/forwards", "DELETE /v1/forwards/{id}",
    "GET /v1/data", "GET /v1/data/only", "GET /v1/data/missing", "POST /v1/data/bring", "POST /v1/data/forget",
    "GET /v1/jobs", "PUT /v1/devices/{deviceId}/jobs/{jobId}", "GET /v1/devices/{deviceId}/jobs/{jobId}/output",
    "POST /v1/devices/{deviceId}/jobs/{jobId}/stop", "POST /v1/devices/{deviceId}/compare",
    "GET /v1/trust", "PUT /v1/trust/{n}", "POST /v1/trust/token", "POST /v1/trust/new",
    "PUT /v1/ns/{ns}/keep/{id}", "DELETE /v1/ns/{ns}/keep/{id}", "POST /v1/projects/{projectId}/keep",
  ],
};

/** stream.md §5.1 and §6, by type in every direction. */
export const MESSAGES = {
  /** No device and no page sends one, and no page gets one. */
  refused: ["session.events", "session.create_failed", "session.trust_needed", "session.subscribe", "session.changed"],
  /** It has no id to answer. */
  dropped: ["session.ephemeral"],
  /** Only from a computer, for its terminals. */
  laptop: ["lease.request", "lease.renew", "lease.release", "session.state", "session.register"],
  /** What would start, tell or sign in an agent on a device. */
  orders: [
    "session.create", "lease.granted", "session.prompt", "session.set_mode", "session.permission_response", "session.elicitation_response", "session.cancel",
    "agent.sign_in", "agent.sign_in_cancel",
  ],
  stays: [
    "ping", "pong", "ack", "error", "hello", "welcome", "device.copied", "presence.sleeping", "presence.awake", "presence.owner", "device.status", "settings.changed",
    "sync.head", "lock.changed", "guard.resolved", "lease.revoke", "lease.revoke_cancel", "lease.lost", "session.upload_request", "device.drain", "values.changed", "trust.changed", "joins.changed",
    "machine.plans", "machine.power", "machine.power_result", "machine.key", "machine.key_result", "device.poweroff", "device.poweroff_state",
    "forwards.changed", "forward.listening", "folder.kept", "folder.keep",
    "data.say", "data.hold", "data.report", "data.only", "data.moved", "data.changed", "data.transfer", "data.cancel", "data.view_changed",
    "job.start", "job.read", "job.stop", "job.ended", "state.compare",
    "subscribe", "unsubscribe", "session.unsubscribe", "viewer.screen", "sessions.changed", "projects.changed", "status.changed", "files.changed", "files.conflict",
  ],
} satisfies Record<string, MessageType[]>;

const has = (list: string[], word: string): boolean => list.includes(word);

export const sessionsOff = (): FilesError =>
  new FilesError("forbidden", "Lunafold runs no sessions of its own here. Use your agent in its own window.", { reason: "sessions_off" });

/** Throws for a route that this caller may not use while the sessions are off. */
export function refuseWhileOff(route: Pick<Route, "method" | "pattern">, principal: Principal | null): void {
  const name = `${route.method} /${route.pattern.join("/")}`;
  const laptop = principal?.kind === "device" && principal.deviceKind === "laptop";
  if (!has(ROUTES.stays, name) && !(laptop && has(ROUTES.laptop, name))) throw sessionsOff();
}

/** Whether a message of a device or a page is looked at while the sessions are off; throws for one that is refused. */
export function takenWhileOff(from: "laptop" | "machine" | "view", m: Record<string, unknown>): boolean {
  const type = m["type"] as string;
  const terminal = from === "laptop" && !(type === "lease.request" && m["kind"] === "acp");
  if (has(MESSAGES.refused, type) || (has(MESSAGES.laptop, type) && !terminal)) throw sessionsOff();
  return !has(MESSAGES.dropped, type);
}

export const ORDERS: ReadonlySet<string> = new Set(MESSAGES.orders);

/** Whether a message to a device may be stored and sent while the sessions are off. */
export const mayOrder = (type: string): boolean => !ORDERS.has(type);

/** An agent's namespace, which no server reaches or hears of while the sessions are off (auth.md §12). */
export const isAgentNs = (ns: unknown): boolean => typeof ns === "string" && ns.startsWith("agt_");

/** A delete that waits for the owner names files: a server hears of none in an agent's namespace. */
export const guardsWhileOff = (guards: GuardConfirmation[], to: Principal | null): GuardConfirmation[] =>
  to?.kind === "device" && to.deviceKind === "machine" ? guards.filter((g) => !isAgentNs(g.namespace)) : guards;
