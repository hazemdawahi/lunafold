// Who may use which route once this hub has a signed list of machines: the table of auth.md §13.2, one row for each route of
// this version (launch.ts). It takes the place of a route's own `allow` then. Without a list it counts for nothing.

/** `join`: whoever has no credential, for a sign-in, a setup, a request to join or a token by a signature. */
export type Who = "computer" | "server" | "page" | "admin" | "join";

const row = (who: string, routes: string[]): [string, Who[]][] => routes.map((name) => [name, who.split(" ").filter((w) => w !== "") as Who[]]);

/** The routes of the features that sleep are not here: launch.ts refuses them for everybody. A row with nobody is closed. */
const ROWS: [string, Who[]][] = [
  ...row("computer server page admin join", ["GET /v1/health"]),
  ...row("computer server page admin", [
    "GET /v1/status", "GET /v1/settings", "GET /v1/mode", "GET /v1/devices", "GET /v1/machine", "GET /v1/spaces", "GET /v1/projects", "GET /v1/guards",
    "GET /v1/trust",
  ]),
  // Files.
  ...row("computer server page", [
    "GET /v1/ns/{ns}/entries", "GET /v1/ns/{ns}/entry", "GET /v1/ns/{ns}/changes", "GET /v1/ns/{ns}/history", "GET /v1/ns/{ns}/deleted",
    "GET /v1/ns/{ns}/locks", "GET /v1/ns/{ns}/conflicts", "GET /v1/ns/{ns}/file", "GET /v1/ns/{ns}/zip", "GET /v1/blobs/{sha256}",
  ]),
  ...row("computer server", [
    "GET /v1/ns/{ns}/index", "POST /v1/blobs/batch-get", "POST /v1/ns/{ns}/commit", "PUT /v1/blobs/{sha256}", "POST /v1/blobs/batch", "POST /v1/blobs/missing",
  ]),
  ...row("", ["POST /v1/ns/{ns}/restore", "POST /v1/ns/{ns}/purge", "POST /v1/ns/{ns}/locks", "POST /v1/ns/{ns}/locks/{lockId}/refresh"]),
  ...row("computer", ["POST /v1/guards/{id}/confirm", "POST /v1/guards/{id}/reject", "PUT /v1/ns/{ns}/keep/{id}", "DELETE /v1/ns/{ns}/keep/{id}"]),
  // The list, a token, a join.
  ...row("computer", ["PUT /v1/trust/{n}"]),
  ...row("admin", ["POST /v1/trust/new", "POST /v1/admin/rotate-token"]),
  ...row("join", ["POST /v1/trust/token", "POST /v1/bootstrap", "POST /v1/join-requests", "GET /v1/join-requests/{id}/trust", "PUT /v1/join-requests/{id}/trust/{n}"]),
  ...row("computer join", ["GET /v1/join-requests/{id}", "PUT /v1/join-requests/{id}/steps/{step}"]),
  // Commands and jobs.
  ...row("computer", ["PUT /v1/devices/{deviceId}/jobs/{jobId}", "POST /v1/devices/{deviceId}/jobs/{jobId}/stop", "POST /v1/devices/{deviceId}/compare"]),
  ...row("computer server page", ["GET /v1/jobs", "GET /v1/devices/{deviceId}/jobs/{jobId}/output"]),
  // The sealed copies of `.env` values.
  ...row("computer page", ["GET /v1/values"]),
  ...row("computer server", ["GET /v1/values/mine", "GET /v1/values/mine/copy"]),
  ...row("computer", ["PUT /v1/values/files", "DELETE /v1/values/files", "POST /v1/values/mine/have", "GET /v1/values/recovery"]),
  // Big files sleep behind a switch of their own: then these say 501 to everybody, but for what a computer reads (data-moves.md §2.1).
  ...row("computer page", ["GET /v1/data", "GET /v1/data/only"]),
  ...row("computer server", ["GET /v1/data/missing"]),
  ...row("computer server page", ["POST /v1/data/bring"]),
  ...row("computer page", ["POST /v1/data/forget"]),
  // The page's own sign-ins and the hub's own settings.
  ...row("page", ["PATCH /v1/settings", "POST /v1/auth/logout", "GET /v1/auth/me", "PATCH /v1/passkeys/{id}"]),
  ...row("page join", ["POST /v1/auth/register/options", "POST /v1/auth/register/verify", "POST /v1/auth/login/options", "POST /v1/auth/login/verify"]),
  ...row("computer page", ["POST /v1/setup-codes"]),
  ...row("computer page admin", ["GET /v1/passkeys", "DELETE /v1/passkeys/{id}", "GET /v1/web-sessions", "DELETE /v1/web-sessions/{id}"]),
  // What an earlier version gave, to see it and to take it back (launch.md §3).
  ...row("page", [
    "GET /v1/app-passwords", "DELETE /v1/app-passwords/{id}", "DELETE /v1/push/addresses/{pushId}", "GET /v1/devices/{id}/start-key",
    "DELETE /v1/devices/{id}/start-key", "DELETE /v1/owner-yes", "DELETE /v1/ns/{ns}/locks/{lockId}",
  ]),
  // What a signed list or a yes on a computer took the place of.
  ...row("", [
    "POST /v1/devices", "PATCH /v1/devices/{id}", "DELETE /v1/devices/{id}", "POST /v1/devices/{id}/rotate-token", "POST /v1/devices/{id}/whole-folder",
    "POST /v1/enrollment-codes", "POST /v1/enroll", "POST /v1/enroll/check", "POST /v1/adds/{id}/answer", "POST /v1/adds/{id}/stopped", "DELETE /v1/adds/{id}",
    "POST /v1/admin-token-requests", "GET /v1/admin-token-requests/{id}", "POST /v1/admin-token-requests/{id}/approve", "POST /v1/admin-token-requests/{id}/deny",
    "POST /v1/spaces", "PATCH /v1/spaces/{spaceId}", "PATCH /v1/projects/{projectId}", "POST /v1/projects/{projectId}/keep",
    "POST /v1/join-doors", "POST /v1/join-requests/{id}/again", "POST /v1/join-requests/{id}/device", "POST /v1/join-requests/{id}/withdraw",
    "POST /v1/join-requests/{id}/yes/options", "POST /v1/join-requests/{id}/yes", "POST /v1/join-requests/{id}/deny",
    "POST /v1/values/again", "POST /v1/values/yes/options", "POST /v1/values/yes", "DELETE /v1/values/yes/{id}", "POST /v1/values/hold/end",
    "POST /v1/values/refused", "GET /v1/values/owner/copies", "POST /v1/values/owner/copies",
  ]),
];

export const WITH_LIST: ReadonlyMap<string, readonly Who[]> = new Map(ROWS);

/** Whether `who` may use the route with this name, `<METHOD> /v1/…` with its placeholders, at a hub with a list. */
export const mayWithList = (name: string, who: Who): boolean => WITH_LIST.get(name)?.includes(who) ?? false;
