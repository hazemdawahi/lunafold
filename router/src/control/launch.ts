// What sleeps in this version (contracts/launch.md): each route of this router stands in exactly one list, and one that
// stands in none is refused. The routes of sessions of our own have lists and an answer of their own (background.ts).
import { asleep, SLEEPING_SETTINGS, type Awake, type SleepingFeature } from "../../../contracts/ts/src/launch.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { ROUTES } from "./background.ts";
import { mayWithList, type Who } from "./doors.ts";
import { checkAllowed, type Route } from "./http.ts";
import type { Principal } from "./types.ts";

/** launch.md §6, for everybody. */
export const ASLEEP: Partial<Record<SleepingFeature, string[]>> = {
  sessions: ROUTES.refused,
  agent_state: ["GET /v1/sessions", "GET /v1/sessions/{id}", "DELETE /v1/sessions/{id}"],
  power: [
    "GET /v1/machine/sizes", "POST /v1/machine/start", "POST /v1/machine/stop", "POST /v1/machine/resize",
    "POST /v1/machines/{id}/stop", "POST /v1/machines/{id}/start", "POST /v1/machines/{id}/restart", "POST /v1/machines/{id}/start-key",
    "PUT /v1/devices/{id}/start-key",
  ],
  ports: ["GET /v1/ports", "POST /v1/forwards", "DELETE /v1/forwards/{id}"],
  file_apps: ["POST /v1/app-passwords"],
  push: ["GET /v1/push", "PATCH /v1/push", "POST /v1/push/addresses", "POST /v1/push/test"],
};

/** `page_files`: refused for a page alone. A device needs them for its files. */
export const PAGE_WRITES = [
  "POST /v1/ns/{ns}/commit", "POST /v1/ns/{ns}/restore", "POST /v1/ns/{ns}/purge", "POST /v1/ns/{ns}/locks",
  "POST /v1/ns/{ns}/locks/{lockId}/refresh", "PUT /v1/blobs/{sha256}", "POST /v1/blobs/batch", "POST /v1/blobs/missing",
];

/** In this version. */
export const HERE = [
  "GET /v1/health", "GET /v1/status", "GET /v1/settings", "PATCH /v1/settings", "GET /v1/mode", "GET /v1/devices", "POST /v1/devices",
  "PATCH /v1/devices/{id}", "DELETE /v1/devices/{id}", "POST /v1/devices/{id}/rotate-token", "POST /v1/devices/{id}/whole-folder",
  "POST /v1/enrollment-codes", "POST /v1/enroll",
  "POST /v1/enroll/check", "POST /v1/adds/{id}/answer", "POST /v1/adds/{id}/stopped", "DELETE /v1/adds/{id}", "GET /v1/machine",
  "POST /v1/bootstrap", "POST /v1/setup-codes", "POST /v1/admin/rotate-token", "POST /v1/auth/register/options", "POST /v1/auth/register/verify",
  "POST /v1/auth/login/options", "POST /v1/auth/login/verify", "POST /v1/auth/logout", "GET /v1/auth/me", "GET /v1/passkeys",
  "PATCH /v1/passkeys/{id}", "DELETE /v1/passkeys/{id}", "GET /v1/web-sessions", "DELETE /v1/web-sessions/{id}",
  "POST /v1/admin-token-requests", "GET /v1/admin-token-requests/{id}", "POST /v1/admin-token-requests/{id}/approve",
  "POST /v1/admin-token-requests/{id}/deny", "GET /v1/spaces", "POST /v1/spaces", "PATCH /v1/spaces/{spaceId}", "GET /v1/projects",
  "PATCH /v1/projects/{projectId}", "POST /v1/projects/{projectId}/keep", "PUT /v1/ns/{ns}/keep/{id}", "DELETE /v1/ns/{ns}/keep/{id}",
  "GET /v1/ns/{ns}/index", "GET /v1/ns/{ns}/entries", "GET /v1/ns/{ns}/entry", "GET /v1/ns/{ns}/changes", "GET /v1/ns/{ns}/history",
  "GET /v1/ns/{ns}/deleted", "GET /v1/ns/{ns}/locks", "GET /v1/ns/{ns}/conflicts", "GET /v1/ns/{ns}/file", "GET /v1/ns/{ns}/zip",
  "GET /v1/guards", "POST /v1/guards/{id}/confirm", "POST /v1/guards/{id}/reject", "GET /v1/blobs/{sha256}", "POST /v1/blobs/batch-get",
  "GET /v1/values", "PUT /v1/values/files", "DELETE /v1/values/files", "POST /v1/values/again", "GET /v1/values/mine", "GET /v1/values/mine/copy",
  "POST /v1/values/yes/options", "POST /v1/values/yes", "DELETE /v1/values/yes/{id}", "POST /v1/values/mine/have", "POST /v1/values/hold/end",
  "POST /v1/values/refused", "GET /v1/values/owner/copies", "POST /v1/values/owner/copies", "GET /v1/values/recovery",
  "GET /v1/trust", "PUT /v1/trust/{n}", "POST /v1/trust/token", "POST /v1/trust/new",
  "POST /v1/join-doors", "POST /v1/join-requests", "GET /v1/join-requests/{id}", "POST /v1/join-requests/{id}/again",
  "POST /v1/join-requests/{id}/device", "POST /v1/join-requests/{id}/withdraw", "POST /v1/join-requests/{id}/yes/options",
  "POST /v1/join-requests/{id}/yes", "POST /v1/join-requests/{id}/deny", "PUT /v1/join-requests/{id}/steps/{step}",
  "GET /v1/join-requests/{id}/trust", "PUT /v1/join-requests/{id}/trust/{n}",
  "GET /v1/jobs", "PUT /v1/devices/{deviceId}/jobs/{jobId}", "GET /v1/devices/{deviceId}/jobs/{jobId}/output",
  "POST /v1/devices/{deviceId}/jobs/{jobId}/stop", "POST /v1/devices/{deviceId}/compare",
  // Big files have a switch of their own (data-moves.md).
  "GET /v1/data", "GET /v1/data/only", "GET /v1/data/missing", "POST /v1/data/bring", "POST /v1/data/forget",
  // They only show or take back what an earlier version gave: an access, or the lock of an editor (launch.md §3).
  "DELETE /v1/ns/{ns}/locks/{lockId}", "DELETE /v1/owner-yes", "GET /v1/app-passwords", "DELETE /v1/app-passwords/{id}", "DELETE /v1/push/addresses/{pushId}",
  "GET /v1/devices/{id}/start-key", "DELETE /v1/devices/{id}/start-key",
];

const FEATURE = new Map(Object.entries(ASLEEP).flatMap(([feature, routes]) => routes.map((r) => [r, feature as SleepingFeature] as const)));
export const refusal = (feature: SleepingFeature): FilesError => {
  const { code, message, details } = asleep(feature);
  return new FilesError(code, message, details);
};

/** Throws for a route of a feature that sleeps; background.ts does it for those of `sessions`. */
export function refuseAsleep(route: Pick<Route, "method" | "pattern">, principal: Principal | null, awake: Awake): void {
  const name = `${route.method} /${route.pattern.join("/")}`;
  const feature = FEATURE.get(name) ?? (PAGE_WRITES.includes(name) ? (principal?.kind === "web_session" ? "page_files" : null) : undefined);
  if (feature === null || feature === "sessions") return;
  if (feature !== undefined && !awake(feature)) throw refusal(feature);
  if (feature === undefined && !HERE.includes(name)) throw new FilesError("not_supported", `${name} stands in no list of launch.ts`);
}

const whoIs = (p: Principal | null): Who | null => {
  if (p === null) return "join";
  if (p.kind === "device") return p.deviceKind === "laptop" ? "computer" : "server";
  return p.kind === "web_session" ? "page" : p.kind === "admin" ? "admin" : null;
};

/**
 * Who may use a route. With a signed list of machines the table of auth.md §13.2 says it (doors.ts), and a route without a row
 * is closed. The routes of a feature that sleeps answer for themselves, awake too, and so do a page's changes to a file.
 */
export function checkDoor(route: Route, principal: Principal | null, listed: boolean): void {
  const name = `${route.method} /${route.pattern.join("/")}`;
  if (!listed || FEATURE.has(name) || (principal?.kind === "web_session" && PAGE_WRITES.includes(name))) return checkAllowed(route.allow, principal);
  const who = whoIs(principal);
  if (who !== null && mayWithList(name, who)) return;
  if (principal === null) checkAllowed(route.allow, principal); // 401 where only a credential is missing
  throw new FilesError("forbidden", "with a list of machines this is not for this credential", { reason: "list" });
}

/** Throws for a field of `PATCH /v1/settings` of a feature that sleeps. */
export function refuseSettings(patch: object, awake: Awake): void {
  for (const [field, feature] of Object.entries(SLEEPING_SETTINGS)) if (field in patch && !awake(feature)) throw refusal(feature);
}
