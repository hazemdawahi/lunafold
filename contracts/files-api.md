# HTTP API (router, `/v1`)

Implemented by: B1. Clients: A1/A2/A3 (devices), B2 (web page), C2 (setup), B3 (shares the `FilesService` behind these
routes, webdav.md §12). Shapes from state.md, stream.md, modes.md, auth.md are referenced, not repeated. Limits are
config.md §9 names. WebDAV (`/dav/…`) is in webdav.md.

## 1. Conventions

- Base URL `https://<host>/v1` (`LUNAFOLD_ORIGIN`). JSON in UTF-8 with `Content-Type: application/json` unless a route
  says otherwise; JSON request bodies ≤ `jsonBodyMaxBytes` (1 MiB) except commits (`commitBodyMaxBytes`), else
  `413 too_large`. Unknown request fields are ignored; readers ignore unknown response fields.
- **Auth kinds** (auth.md §1): `laptop` / `machine` = device token `Authorization: Bearer lfd_…` of that device kind;
  `device` = either; `admin` = `Bearer lfa_…`; `web` = cookie `__Host-lf_session` + `Origin` = `LUNAFOLD_ORIGIN` +
  header `Lunafold-Request: 1` on every non-GET; `owner` = `web` or `admin`; `code` = a one-time code in the body;
  `bootstrap` = `Bearer` bootstrap token; `none` = public. App passwords are accepted only under `/dav/`.
- Ids and timestamps follow README §4. Durations end in `Ms`/`S`. Booleans in query strings are `0`/`1`.
- File paths travel in the `path` query parameter (percent-encoded UTF-8, NFC, state.md §5), never in the URL path.
- **Idempotency**: routes marked "idem" take a body field `idempotencyKey` (16–128 chars `[A-Za-z0-9_-]`, a ULID per
  logical action, reused verbatim on retries). The router stores (principal kind, principal id, route, key → request
  hash, status, body) for `idempotencyTtlMs`; a repeat returns the stored response; the same key with another body →
  `422 idempotency_mismatch`. A key that is a ULID whose time is older than `idempotencyTtlMs` (router clock) →
  `422 idempotency_expired`: the stored record may be gone, so the client rebuilds the request from current state (for
  a commit: re-read the entries, drop changes that are already current, new key). Devices derive ULID time from the
  router's clock (`welcome.serverTime`), not their own. What passed since the welcome is the longer of what their wall
  clock and their monotonic clock say, so a clock that is put right makes no key old (D-1134).
- **Stalled requests (devices).** A device abandons an HTTP request to the router that waits on the network for
  `offlineAfterMs` without progress (no request body bytes taken by the connection, no response headers, no response
  body bytes while it waits for them), closes the connection the request went out on (on HTTP/2 too, where cancelling
  a request leaves its connection open; other requests on it fail and are retried the same way), and retries it as a
  network failure (`unavailable`, the same body and `idempotencyKey`, the `reconnect*` backoff). Time the device
  spends between its reads of a response body does not count. What the system took of a request body can still wait
  there for a slow line, a whole piece and more, and the bodies that go up at the same time share that line. So once
  4 MiB of a body are handed over, the next progress or the answer may take `uploadAnswerExtraMaxMs` more for each request
  with a body that this device sent beside it at one moment since then, itself included, and less before that in proportion (D-1514). That extra
  time ends when nothing came on the device's socket for `offlineAfterMs` (stream.md §3) since the body last moved: the line is dead then, not slow (D-1491). A connection that goes silent without a FIN or an RST
  (a half-open path) would otherwise hold the request, and whatever waits on it, for as long as the operating system
  keeps the socket; stream.md §3 applies the same limit to device sockets.
- **No overall time limit for transfers (devices).** A device that bounds a router operation in time (the file sync:
  2 minutes for one operation with its retries) does not put the blob uploads of a commit under one such limit: every
  `PUT /v1/blobs/…` and blob batch of the upload gets the no-progress limit above and nothing shorter, so a large
  file on a slow link lands in one pass (D-99, D-322). The missing check before them is one operation. An upload
  request that keeps failing is given up 2 minutes after its first failed attempt, which ends the sync round with
  that error; a request that makes progress is never given up. A missing check that is older than `blobRecheckAfterMs`
  by the wall clock once its uploads end (a device that slept in the middle of either) runs again before the commit
  (§5).
  A download has the same rule (D-1512). A request for contents (`GET /v1/blobs/…`, `batch-get`) gets the no-progress
  limit, is given up 2 minutes after its first failed attempt, and ends after `downloadRequestMaxS` in any case: a
  router that sends one byte now and then would hold the round, and all that waits for it, for ever. What had arrived
  whole by then is used, each file of a `batch-get` and each piece of a larger file, and a piece that was cut in the middle
  goes on there with a `Range` (state.md §5.5).
- **A day that is used up (devices, web app, setup).** `platform_quota_exceeded` holds until the next UTC day
  (`resetAt`), so they do not send that request again within the same call. The caller gets the answer at once and tries
  again later (§3.3): a call that waited for the next day would hold up everything that waits for it.
- **Pagination**: list routes take `limit` (default and max `pageMax` unless stated) and `cursor` (opaque string) and
  return `nextCursor` (null at the end). Feed-like routes use their own position fields (`since`, `beforeSeq`, `afterSeq`).
- Every response carries `Cache-Control: no-store` unless stated, and the security headers of auth.md §9. No CORS
  headers are ever sent. Rate-limited answers are `429 rate_limited` with `Retry-After` (seconds).

## 2. Route index

| Route | Auth | § |
|---|---|---|
| `GET /v1/health` | none | 14.2 |
| `GET /v1/status` | owner, device | 14.1 |
| `GET /v1/settings`, `PATCH /v1/settings` | GET owner, device; PATCH web (step-up; for `newSessionModes` or `olderWork` alone see §14; never admin, auth.md §4.2) | 14 |
| `GET /v1/mode`, `PUT /v1/mode` | GET owner, device; PUT owner, laptop | 14 |
| `POST /v1/blobs/missing`, `PUT /v1/blobs/{sha256}`, `POST /v1/blobs/batch`, `GET /v1/blobs/{sha256}` | device, web | 5 |
| `POST /v1/blobs/batch-get` | device | 5 |
| `POST /v1/ns/{ns}/purge`, `DELETE /v1/sessions/{id}?purge=1` | web (step-up; never admin) | 8.9 |
| `GET /v1/spaces`, `POST /v1/spaces`, `PATCH /v1/spaces/{spaceId}` | GET owner, device; else owner | 6 |
| `GET /v1/projects`, `PATCH /v1/projects/{projectId}` | GET owner, device; PATCH owner | 6.1 |
| `PUT /v1/ns/{ns}/keep/{id}`, `DELETE /v1/ns/{ns}/keep/{id}` | laptop | 6.2 |
| `POST /v1/projects/{projectId}/keep` | web | 6.2 |
| `GET /v1/ns/{ns}/index` | device | 7.1 |
| `GET /v1/ns/{ns}/entries`, `GET /v1/ns/{ns}/entry` | device, web | 7.2, 7.3 |
| `POST /v1/ns/{ns}/commit` | device, web (space namespaces only) | 8.1 |
| `GET /v1/ns/{ns}/changes` | device, web | 8.2 |
| `GET /v1/ns/{ns}/history`, `POST /v1/ns/{ns}/restore`, `GET /v1/ns/{ns}/deleted` | device, web | 8.3–8.5 |
| `GET/POST /v1/ns/{ns}/locks`, `POST /v1/ns/{ns}/locks/{lockId}/refresh`, `DELETE /v1/ns/{ns}/locks/{lockId}` | device, web | 8.6 |
| `GET /v1/ns/{ns}/conflicts` | device, web | 8.7 |
| `GET /v1/guards`, `POST /v1/guards/{id}/confirm`, `POST /v1/guards/{id}/reject` | GET owner, device; confirm owner (web: step-up); reject owner, writing device | 8.8 |
| `GET /v1/ns/{ns}/file`, `GET /v1/ns/{ns}/zip` | device, web | 9 |
| `GET /v1/data?spaceId=`, `GET /v1/data/only?deviceId=`, `POST /v1/data/bring`, `POST /v1/data/forget` | GET owner, laptop; bring owner, laptop, or a machine for itself; forget owner, laptop | data-moves.md §7, §8 |
| `GET /v1/data/missing?spaceId=&cwd=[&on=]` | device, for itself | data-moves.md §8.1 |
| `PUT /v1/devices/{deviceId}/jobs/{jobId}` | laptop, about another device | 12.2 |
| `GET /v1/sessions`, `GET /v1/sessions/{id}`, `PATCH /v1/sessions/{id}` | GET owner, device; PATCH owner | 10.1, 10.2 |
| `POST /v1/sessions`, `GET /v1/session-requests/{requestId}`, `DELETE /v1/session-requests/{requestId}` | owner (POST in a mode that approves by itself, for a session whose place is a laptop: web step-up within `stepUpApproveMaxAgeMs`, or the owner's yes) | 10.3 |
| `POST /v1/session-requests/{requestId}/trust`, `POST /v1/sessions/{id}/trust` | web (step-up) | 10.3 |
| `GET /v1/sessions/{id}/events` | owner, device | 10.4 |
| `GET /v1/sessions/{id}/event-keys` | device (lease holder) | 10.4 |
| `POST /v1/sessions/{id}/resume` | owner | 10.5 |
| `POST /v1/sessions/{id}/prompt`, `DELETE /v1/sessions/{id}/queue/{promptId}` | owner | 10.6 |
| `POST /v1/sessions/{id}/cancel`, `/bring-back`, `/run-on`, `/retry` | owner; bring-back also the session's home laptop device (auth.md §4.3) | 10.7 |
| `POST /v1/sessions/{id}/permissions/{requestId}`, `/elicitations/{requestId}` | owner (an `allow_*` answer for a session on a laptop: web step-up within `stepUpApproveMaxAgeMs`, or the owner's yes) | 10.8 |
| `POST /v1/sessions/{id}/agent-mode` | owner (a mode that approves by itself, for a session a laptop runs: web step-up within `stepUpApproveMaxAgeMs`, or the owner's yes) | 10.9 |
| `POST /v1/sessions/{id}/agent`, `POST /v1/sessions/{id}/agent/cancel` | owner | 10.10 |
| `POST /share-target` | none | 11.4 |
| `GET /v1/devices`, `POST /v1/devices`, `PATCH /v1/devices/{id}`, `DELETE /v1/devices/{id}`, `POST /v1/devices/{id}/rotate-token` | GET owner, device; POST admin; rotate: that device, or admin for a machine device (never web); PATCH owner; DELETE owner (web: step-up) | 12 |
| `POST /v1/agents`, `DELETE /v1/agents/{kind}` | web (step-up) | 12.1 |
| `POST /v1/devices/{id}/agents/{kind}/sign-in`, `POST /v1/devices/{id}/agents/{kind}/sign-in/cancel` | web (sign-in: step-up; cancel: none) | 12.1 |
| `POST /v1/devices/{id}/whole-folder` | laptop, admin (auth.md §12) | 12 |
| `POST /v1/enrollment-codes` | admin; for a new server also laptop and web (step-up) (auth.md §3.1) | 12 |
| `POST /v1/enroll` | code | 12 |
| `POST /v1/adds/{id}/answer`, `DELETE /v1/adds/{id}` | answer: web (a yes: step-up); DELETE owner | 12 |
| `POST /v1/join-doors` | web (step-up) (auth.md §4.7) | 12 |
| `POST /v1/join-requests`, `GET /v1/join-requests/{id}`, `POST /v1/join-requests/{id}/again`, `/device`, `/withdraw` | join: a door or a proof; GET: the id; the others: the claim | 12 |
| `POST /v1/join-requests/{id}/yes/options`, `/yes`, `/deny` | web (yes: the passkey signs it) | 12 |
| `PUT /v1/devices/{id}/start-key`, `GET /v1/devices/{id}/start-key`, `DELETE /v1/devices/{id}/start-key` | PUT admin, or a laptop with a permit; GET owner, laptop; DELETE owner (web: step-up) | power.md §8.5 |
| `GET /v1/values`, `PUT /v1/values/files`, `DELETE /v1/values/files` | GET and DELETE owner, laptop; PUT laptop | values.md §4.3, §4.6 |
| `POST /v1/values/again` | owner | values.md §6.6 |
| `GET /v1/values/mine`, `GET /v1/values/mine/copy` | machine, laptop | values.md §6.1, §10.5 |
| `GET /v1/values/recovery` | laptop | values.md §12.3 |
| `POST /v1/values/mine/have`, `POST /v1/values/refused`, `POST /v1/values/hold/end` | laptop | values.md §10.5, §10.2, §10.3 |
| `GET /v1/values/owner/copies`, `POST /v1/values/owner/copies` | web (fresh step-up with a passkey that has a key) | values.md §11.4 |
| `POST /v1/values/yes/options`, `POST /v1/values/yes`, `DELETE /v1/values/yes/{yesId}` | POST web (the passkey signs it); DELETE owner | values.md §5 |
| `GET /v1/machine`, `GET /v1/machine/sizes`, `POST /v1/machine/start`, `/stop`, `/resize` | GET owner, device; POST owner (start of an own machine: web step-up) | 13 |
| `POST /v1/machines/{id}/stop`, `/start` | owner, or a laptop that has adopted the server (start: web step-up) | 13, power.md §14 |
| `POST /v1/machines/{id}/restart`, `/start-key` | owner (start-key: web step-up) | 13, power.md §14 |
| `GET /v1/jobs` | owner, device | 13.2 |
| `GET /v1/devices/{deviceId}/jobs/{jobId}/output`, `POST /v1/devices/{deviceId}/jobs/{jobId}/stop` | output: device, web; stop: owner, device (auth.md §12) | 13.2 |
| `GET /v1/ports`, `POST /v1/forwards`, `DELETE /v1/forwards/{id}` | GET owner, device; POST laptop, web; DELETE owner, the forward's laptop | 13.1 |
| `POST /v1/bootstrap` | bootstrap | 15 |
| `POST /v1/setup-codes` | web (step-up); laptop with a list of machines (auth.md §13.1); admin only while no passkey exists | 15 |
| `POST /v1/admin/rotate-token` | admin (the new token keeps the old expiry) | 15 |
| `POST /v1/admin-token-requests`, `GET /v1/admin-token-requests/{id}` | POST laptop device; GET the requesting laptop, or web (SHOULD; read only, never the token) | 15 |
| `POST /v1/admin-token-requests/{id}/approve`, `/deny` | web (approve: step-up; deny: none) | 15 |
| `POST /v1/auth/register/options`, `/register/verify` | code (setup code) or web (step-up) | 15 |
| `POST /v1/auth/login/options`, `/login/verify` | none (with `stepUp`: web) | 15 |
| `DELETE /v1/owner-yes` | owner | 15 |
| `POST /v1/auth/logout`, `GET /v1/auth/me` | web | 15 |
| `GET /v1/passkeys`, `PATCH /v1/passkeys/{id}`, `DELETE /v1/passkeys/{id}` | GET, PATCH owner; DELETE web (step-up), or the admin token of a recovery (auth.md §6) | 15 |
| `GET /v1/web-sessions`, `DELETE /v1/web-sessions/{id}` | GET owner; DELETE web (step-up unless the current session) | 15 |
| `GET /v1/app-passwords`, `POST /v1/app-passwords`, `DELETE /v1/app-passwords/{id}` | owner (web POST: step-up) | 15 |
| `GET /v1/push`, `PATCH /v1/push`, `POST /v1/push/addresses`, `DELETE /v1/push/addresses/{pushId}`, `POST /v1/push/test` | web (no step-up) | push.md §7 |
| `GET /v1/ws/device`, `GET /v1/ws/view`, `GET /v1/ws/tunnel` | device / web / device | stream.md §1, §12.2 |

Some of these routes are about a feature that this version does not have. launch.md §6 names them, and launch.md §3 the
answer: `501 not_supported` with `reason: "not_in_this_version"`.

### 2.1 Without sessions of our own

While the router runs no sessions of our own (config.md §3, D-1082) it refuses the routes of this table with `403
forbidden`, `details` `{ "reason": "sessions_off" }` and the message "Lunafold runs no sessions of its own here. Use your
agent in its own window." The answer comes after the check of who asks: without a credential it stays `401`, and for one
that may not use the route anyway the plain `forbidden`.

| Refused | For whom |
|---|---|
| `POST /v1/sessions`, `PATCH /v1/sessions/{id}`; `GET`, `DELETE /v1/session-requests/{requestId}` and its `/trust` | everybody |
| below `/v1/sessions/{id}`: `/events`, `/event-keys`, `/trust`, `/resume`, `/prompt`, `/queue/{promptId}`, `/cancel`, `/bring-back`, `/run-on`, `/retry`, `/agent`, `/agent/cancel`, `/agent-mode`, `/permissions/{requestId}`, `/elicitations/{requestId}` | everybody |
| `POST /v1/agents`, `DELETE /v1/agents/{kind}`, `POST /v1/devices/{id}/agents/{kind}/sign-in` and its `/cancel` | everybody |
| `PUT /v1/mode` | everybody |
| `POST /v1/auth/login/options` with `ownerYes: true` (auth.md §4.5) | everybody |
| `GET /v1/sessions`, `GET /v1/sessions/{id}` | everybody but a laptop, which reads where the conversations of its own terminals stand |
| every route of a namespace `agt_*` | a machine (auth.md §12) |

- **Every other route of §2 stays as it is**, with who may use it. So do `DELETE /v1/sessions/{id}?purge=1` (§8.9), the
  one way to take a conversation out of the hub, `DELETE /v1/owner-yes`, which only takes something back, `GET /v1/mode`
  and `PATCH /v1/settings`: the settings that only sessions read then do nothing.
- **A held delete of a namespace `agt_*` is left out for a machine,** in `GET /v1/guards` and in `guards` of `GET
  /v1/status`: it names files.
- **The router keeps the two lists itself**, of its routes and of the messages of stream.md §5 and §6. A route that
  stands in neither is refused, so whoever adds one has to say which it is.
- **A blob is read by its hash alone** (§5), as ever. A machine hears no hash of such a namespace.

## 3. Errors

### 3.1 Error body

Every non-2xx response (except `304`, `206` and WebDAV, which maps codes per webdav.md §10) has
`Content-Type: application/json` and:

```json
{ "error": { "code": "conflict", "message": "human text", "retryable": false, "retryAfterMs": 1000, "details": {} } }
```

| Field | Type | Req | Notes |
|---|---|---|---|
| `code` | string | yes | from §3.2 (snake_case); clients switch on it, never on `message` |
| `message` | string | yes | English, for logs and UI fallback |
| `retryable` | boolean | yes | the same request may succeed later; clients resend automatically only GETs and "idem" routes, and offer other owner actions (approve, start, prompt…) for a manual retry |
| `retryAfterMs` | integer | no | hint for retryable errors |
| `details` | object | no | per code (§3.2) |

`ErrorBody` elsewhere (events, `session.create_failed`, statuses) means the inner object (`code`, `message`, `retryable`,
`retryAfterMs`, `details`).

An answer without this body is not the router's (D-687): the login page of a network, or something else on the way that
lets nothing through. A client counts it as no answer, and neither a session nor a request ends by it. Only `413`, `429`
and a `5xx` other than `511` are taken by their status, since Cloudflare can send those itself. A `2xx` without the field
that the route always answers with is no answer either.

### 3.2 Catalog

| Code | HTTP | Retry | Meaning | `details` |
|---|---|---|---|---|
| `bad_request` | 400 | no | malformed JSON, missing header (`Content-Length`) | `{field?}` |
| `upgrade_required` | 426 | no | a WebSocket route (stream.md §1) requested without `Upgrade: websocket` | — |
| `invalid_path` | 400 | no | path breaks state.md §5 | `{path, rule}` |
| `unsupported_version` | 400 | no | WS subprotocol or `v` unknown | `{supported: [1]}` |
| `unauthorized` | 401 | no | missing, invalid, expired or revoked credential | `{reason?: "expired"\|"revoked"\|"missing"}` |
| `code_invalid` | 401 | no | setup, enrollment or bootstrap code, or a new computer's door, proof or claim, unknown, used or expired | — |
| `forbidden` | 403 | no | the principal's scope does not allow this (auth.md §12), or it is about a session of our own and there are none (§2.1) | `{required?, reason?: "sessions_off"\|"waits_for_yes"}`; `waits_for_yes`: a server without the yes to the whole folder (whole-folder.md §2) |
| `origin_mismatch` | 403 | no | `Origin` missing or not `LUNAFOLD_ORIGIN` | — |
| `csrf_required` | 403 | no | cookie request without `Lunafold-Request: 1` | — |
| `space_not_allowed` | 403 | no | app password restricted to other spaces | `{spaceId}` |
| `read_only` | 403 | no | read-only app password | — |
| `too_many_entries` | 403 | no | WebDAV Depth-1 listing above `webdavPropfindMaxEntries` | `{limit}` |
| `protected_path` | 403 | no | change to a protected path by a principal that may not write it (state.md §10.4) | `{path}` |
| `step_up_required` | 403 | no | sensitive action needs a passkey assertion within `stepUpMaxAgeMs` (auth.md §4.4) | — |
| `bootstrap_disabled` | 403 | no | `POST /v1/bootstrap` while no bootstrap token is configured (auth.md §2) | — |
| `not_found` | 404 | no | unknown namespace, path, id, route | `{path?}` |
| `session_not_found` | 404 | no | unknown session (also agent `-32002` after retries) | `{sessionId}` |
| `method_not_allowed` | 405 | no | | `{allow: [string]}` |
| `conflict` | 409 | no | CAS base mismatch, or a file/dir kind clash | `{conflicts: [{path, expected: Base, current: Entry\|null, authorityDeviceId?}]}`; `authorityDeviceId` for a device's change inside `.git`, objects apart: the repository's git authority (state.md §12), or the device that asks when the repository has none. For `PUT /v1/ns/{ns}/keep/{id}` `{headSeq}` (§6.2) |
| `stale_epoch` | 409 | no | fencing (modes.md §5.3) | `{sessionId, currentEpoch, holderDeviceId}` |
| `lease_held` | 409 | yes | another device holds the lease, or may still run the session (modes.md §5.6), or another agent has the conversation (handoff.md §13) | `{holderDeviceId, holderKind, agent?, sessionId?, why?}`: `agent` and `sessionId` name that agent and the session that goes on; `why` is `running` or `behind` (stream.md §5, `lease.request`) |
| `mode_forbids` | 409 | no | only from a router older than D-451: the mode does not allow it | `{mode}` |
| `mass_delete_guard` | 409 | no | commit stored for confirmation (state.md §9) | GuardConfirmation |
| `case_conflict` | 409 | no | case-insensitive name collision (state.md §5.3) | `{path, existingPath}` |
| `dir_not_empty` | 409 | no | non-recursive delete of a non-empty dir | `{path}` |
| `parent_missing` | 409 | no | parent dir missing without `autoParents` | `{path}` |
| `parent_not_dir` | 409 | no | an ancestor of the path is a file or symlink, also with `autoParents` (state.md §5.4) | `{path, blockingPath}` |
| `not_git_authority` | 409 | no | change to `.git/` refs, `HEAD`, `index` or `packed-refs` by a device that is not the worktree's git authority (state.md §11) | `{path, authorityDeviceId}` |
| `input_closed` | 409 | no | the permission or elicitation was closed by a lease change (modes.md §7) | `{requestId}` |
| `already_exists` | 409 | no | target exists (space `davName`, MKCOL), or another device has this name (§12) | `{path?}`; `{name}`: the name that is taken |
| `already_bootstrapped` | 409 | no | `POST /v1/bootstrap` after success | — |
| `already_resolved` | 409 | no | permission/elicitation/guard, or a new server's word, already answered | `{resolvedBy?}`; for a permission or an elicitation `{same: bool}`, whether the answer that counted is the one of this request (§10.8) |
| `invalid_state` | 409 | no | action not allowed in the current state | `{state}`; with `too_many` also `{limit}` (§12); for a folder that cannot be closed also `deviceName` (§6.2) |
| `open_in_terminal` | 409 | no | session attached to an unwrapped (or non-injecting) terminal | `{deviceId}` |
| `folder_moved` | 409 | no | the session's folder was renamed or moved, so its agent would start in an empty folder (state.md §17.4) | `{projectId, from, to}`: the session's project, and the former and present root of the folder that moved, which is the project's or that of a folder in it |
| `queue_full` | 409 | no | `promptQueueMax` reached | `{limit}` |
| `start_key_unavailable` | 409 | no | the router cannot seal a start key: `LUNAFOLD_START_KEY_SECRET` is not set (power.md §8.2) | none |
| `laptop_not_present` | 409 | yes | a pick of a laptop (`bring-back`, `run-on`, a new session's `deviceId`), or a forward from the web page, needs it present | — |
| `machine_unavailable` | 409 | yes | a start on a device that is not there (§12.2), or a pick of the machine (`run-on`, a new session's `deviceId`) that it cannot take now; nothing changed | `{deviceId, reason: PausedReason}`; for a start (§12.2) `{deviceId, reason: "off"\|"offline"\|"stopping"\|"asleep", since?, asked: false}` |
| `state_unavailable` | 409 | yes | the conversation is not stored: it is only on an offline device, or on another one than the picked one (modes.md §4). Or a part of the session is only on an offline device (`behind`, stream.md §7.5) | `{deviceId}` (that device) |
| `machine_not_configured` | 409 | no | no provider set up | — |
| `machine_always_on` | 409 | no | own machine without a way to stop it and one to start it again (power.md §11.2) | — |
| `machine_busy` | 409 | yes | resize/stop without `force` while turns run; idle-exit refused; stop of an own machine without `endPrograms` while programs of an agent run there (its replies are waited for) | `{sessions: [sessionId]}`, or `{programs: [PowerProgram]}` |
| `would_erase` | 409 | no | a stop erases the machine's local disks, or may, and carries no `eraseOK` (power.md §11.2) | `{erases: "yes"\|"unknown"}` |
| `machine_lease_conflict` | 409 | yes | someone else holds the Fly machine lease | — |
| `agent_not_available` | 409 | yes | the device cannot start that agent now (agents.md §3.12); nothing changed | `{deviceId, reason: "not_added"\|"device_outdated"\|AgentState}` |
| `agent_not_signed_in` | 409 | yes | the agent has no sign-in on that device; nothing changed | `{deviceId}` |
| `feed_expired` | 410 | no | `since` older than the retained log | `{oldestSeq}` |
| `events_purged` | 410 | no | events older than `sessionEventRetentionDays` | `{oldestSeq}` |
| `expired` | 410 | no | guard confirmation, session request or a new server's code expired | — |
| `precondition_failed` | 412 | no | `If-Match`/`If-None-Match`/`If` header false | — |
| `too_large` | 413 | no | a size or count cap was exceeded | `{limitName, limit, actual?}` |
| `zip_too_large` | 413 | no | zip over `zipMaxEntries` or `zipMaxChunkReads` | `{limitName, limit, actual}` |
| `unsupported_media_type` | 415 | no | wrong `Content-Type`, MKCOL body | — |
| `range_not_satisfiable` | 416 | no | | `{size}` |
| `invalid_request` | 422 | no | semantically invalid field; also a lower `historyRetentionDays` without its confirmation (`reason: "confirmation_required"`, §14) | `{field, reason}`; with `confirmation_required` also `{from, to, cutoffAt, versions, deletedPaths, oldestAt}` |
| `idempotency_mismatch` | 422 | no | key reused with another body | — |
| `idempotency_expired` | 422 | no | `Idempotency-Key` ULID time older than `idempotencyTtlMs` (§1): rebuild the request against the current state | — |
| `digest_mismatch` | 422 | no | blob bytes do not hash to the name (R2 10037) | `{sha256}` |
| `never_synced_path` | 422 | no | state.md §10.3 | `{path, pattern}` |
| `invalid_agent_path` | 422 | no | outside the agent layout (state.md §13.2) | `{path}` |
| `start_key_refused` | 422 | no | the start key may do more than start and stop its server, or that server is not there; nothing is stored (power.md §8.4) | PowerError |
| `locked` | 423 | yes; no with `lock.kept` | an enforced lock covers the path. With `lock.kept` the folder stays on one computer (keep-here.md §5): the same request finds the same until its owner syncs it again | `{path, lock: Lock}` |
| `rate_limited` | 429 | yes | auth.md §10, stream.md §8.8, `locksPerPrincipalMax` | `{retryAfterMs}` |
| `upload_budget_exceeded` | 429 | no | daily upload budget of the principal used up (§3.3) | `{limitName, limit, resetAt}` |
| `internal` | 500 | yes | unexpected router error | `{ref}` |
| `blob_missing` | 500 | no | an entry references a blob that is not stored; a commit, a restore or a guard's confirmation that names a blob which GC deleted (nothing is applied; the writer checks its chunks, uploads and commits again under a new key, state.md §2.2) | `{sha256}` |
| `not_supported` | 501 | no | the agent or provider lacks the capability | `{capability}`; for a start also `reason: "windows"\|"update"` (§12.2); for a feature that this version does not have `{reason: "not_in_this_version", feature}` (launch.md §3) |
| `provider_error` | 502 | yes | unexpected provider answer | `{providerStatus, providerCode}` |
| `provider_auth_failed` | 502 | no | provider token invalid or revoked | — |
| `machine_not_found` | 502 | no | the provider machine no longer exists | — |
| `machine_crashed` | 502 | yes | runner exited non-zero or OOM (machine.md §3.4) | `{exitCode, oomKilled}` |
| `unavailable` | 503 | yes | DO overloaded, maintenance | — |
| `platform_quota_exceeded` | 503 | yes | Free daily quota (requests, rows written), or for an upload to the router's own storage the share of it that is kept back (§3.3). With `quota: "spendingCap"` it is the limit that the account's owner set for Durable Objects on a paid plan: Cloudflare does not say when it ends, so there is no `resetAt`, and a device asks again after `uploadHoldRetryMs` | `{quota, resetAt?}` |
| `provider_unavailable` | 503 | yes | provider API down | — |
| `provider_rate_limited` | 503 | yes | provider 429 | `{retryAfterMs}` |
| `machine_insufficient_capacity` | 503 | yes | no capacity in the region | `{region}` |
| `machine_start_timeout` | 504 | yes | no runner `hello` within `machineStartTimeoutMs`, or the runner went away during its set-up (modes.md §8, D-134) | — |
| `insufficient_storage` | 507 | no | DO storage full (`SQLITE_FULL`), or the limit of §3.3 for this upload is reached: then `limitName` is `storageBudgetBytes` or `doStorage`. Any other `limitName` is about a device's own disk | `{limitName?}` |

Codes that appear only inside events (`session.error`, `session.create_failed`) and statuses: `resume_failed`,
`sync_timeout`, `agent_start_failed`, `agent_crashed`, `install_failed`, `agent_install_failed` (an added agent could
not be set up on the device, agents.md §3.12), `create_failed`, `agent_auth_missing`,
`agent_auth_failed` (the agent rejected its credential during a turn, modes.md §3.2), `mode_not_allowed` (a device
refused an agent mode it does not take from the web, modes.md §6; also its `error` answer to `session.set_mode` and
`session.permission_response`, stream.md §5), `trust_required` (a device's `session.create_failed` for a folder that
lists something nobody trusted; the request waits for the owner, §10.3, agents.md §3.9). WebSocket-only codes: stream.md
§11. Warning codes (in `device.status` and `GET /v1/status` warnings, never HTTP errors): `invalid_name` (a local name
the space cannot hold; details `{path, rule}` with `rule` a state.md §5 rule, `maxFileBytes` (then with `bytes`, the size
of the file, and `limit`), `no_room` for what waits since the router has no room for it (state.md §2.5: `path` is a file, a project, or the
`.git` of one, `bytes` and `files` what waits of it, `limit` the `storageBudgetBytes`, on the router's own storage less `doRoomReserveBytes` for what never gets that part; at most `syncProblemsMax` of them). Both have `project`, the
folder of the repository, when its newest commits are not on the other machines for that. Further rules are `not_whole` for a file that changed each time that it was about to go up (state.md §2.5), `commits_left_out` for a ref whose commits a line in `.lunafoldignore` leaves out (state.md §2.5), `unreadable` for a file, a folder or an ignore file that this user may not read, `in_use` for a file that a program on a PC holds so that nobody can read it, `name_collision` with `existing` for one of two names that a Mac or a PC holds as one (all three state.md §8.1), `invalid_json` for a Claude settings file that does not parse (state.md §10.3), `case_conflict` with `existing` for a branch, or another path inside a `.git`, whose name differs only in capitals from the path `existing` at the router, `commit_missing` for a ref whose commit is nowhere (both state.md §12), or the error code the router answered), `git_locked`,
`settings_contains_secret`, `session_large`, `config_files_skipped` (files of the Claude setup that a device does not
sync, state.md §13.5; details `{count, bytes, reasons, paths}`), `duplicate_instance`, `hooks_disabled`,
`claude_version_skew`, `agent_token_expiring`, `agent_login_expiring` (an agent's own login on a machine ends within
`agentLoginWarnBeforeDays`, or has ended, agents.md §3.6; details `{agent, loginExpiresAt}`), `api_key_billing`,
`free_plan_quota`, `bic_blocked`, `multiple_credentials`, `mirror_unavailable`, `tool_install_failed`,
`machine_setup_failed`, `trees_not_persistent` (a Fly machine could not mount its trees from the volume, so its next
start copies them again, machine.md §1.3; details `{reason}`), `machine_setup_slow` (router: a runner's set-up took
longer than `machineSetupTimeoutMs`, so the machine was called ready before it ended, modes.md §8;
for an own machine details `{deviceId, name}`, and one warning for each), `lease_lost_edits`
(what a reply still wrote after an involuntary lease loss became conflict copies, state.md §8.2; details `{spaceId, cwd,
paths}`), `delete_kept` (a delete made on a device did not remove everything: entries that another writer added or
changed, or that the device does not sync, were kept and the folder is back, state.md §4.1; the message names the path,
up to five kept entries and why; details `{spaceId, path, kept, count, reason}` with `kept` at most 20 of the `count`
kept paths the device knows and `reason` `newer` (another device wrote them after the device last received changes),
`not_synced` (some are not on the device's disk: ignored or never synced there, waiting for review, or refused by its
disk) or `changed` (the deleted entry itself changed on another device and is back; one warning per entry, at most 20
for one answer of the router, the 20th naming the rest of that answer with their `count`)), `conflict_branch` (two
devices moved one git branch, and the losing commits are on a branch beside it, or another ref was kept under
`refs/lunafold/conflicts/`, state.md §12; the message names both, details `{path, conflictRef}` with the full name of
the kept ref; or another device took the branch of a linked worktree, which goes on as `conflictRef`: then also
`worktree`, its name, D-1071; or a session transcript diverged into a conflict branch, handoff.md §11), `agent_auth_failed`,
`protected_change_pending` (a protected-path change waits for review on a laptop, state.md §10.4),
`project_file_contains_secret` (`.mcp.json`, `.git/config` or a similar project file holds a credential, state.md §10.3;
names only, the file still syncs), `security_event` (router: a passkey, app password, admin token or device token was
created, approved or rotated, or a start key added or removed, auth.md §11; a code for a new server was made, its word
answered, or the server came in, auth.md §3.1; a browser got a push address, details `{event: "push_address_added",
pushId}`, push.md §6; or details `{event: "machine_image_mismatch", expected, actual}`: a runner `hello` reported a
`ProviderStatus.image` other than `LUNAFOLD_MACHINE_IMAGE`, config.md §4; or `{event: "seal_key_changed", deviceId}`: a
machine or a computer came with another seal key, values.md §3.2; or `{event: "values_allowed", deviceId, name}`: the
owner let a computer have the values of every project, values.md §5.2), `values_not_written` (a machine cannot write an
environment file that the owner allowed, values.md §6.2; details `{spaceId, path, reason}`), `setup_held` (a computer does not take the
setup of the others now, because one with an older version of Lunafold is at work, state.md §13.7; details `{reason:
"old_computer", deviceId, deviceName}`: that one needs the update, and the rest comes by itself), `setup_conflict` (this
computer and another one had changed the same part of the setup before they met: the version that was stored stands, and
the file as it was here is kept for `setupKeptDays`, state.md §13.7; details `{path, deviceName, places?, keptAt?}` with
the key paths or lines, never a value, and the folder of the kept files in tokenized form; it goes after
`setupConflictShownMs`), `unsafe_path` (materialization refused a path, state.md §5.4, or a remote change was not
written on the device, state.md §8.1; details `{path, rule}`: `rule` says why, such as `name_collision`, `kept_local`, of a result (state.md §10.5) `link` or `file_in_the_way`,
`disk_refused`, `no_permission`, `blob_missing`, `git_locked`, `write_failed`, `not_syncable`, `newer_elsewhere` (the router has an older
version only, and the machine `device`, by its name, has the newer one, data-moves.md §2.1), `big_files_closed` (a big
file ended there, and the records that say whether this device has it do not open, data-moves.md §4.5), `refused_folder` (the
linked folder itself was refused, so nothing of it syncs: without a path, and `lunafold doctor` says why there), `in_use`
(a program has the file open: on Windows any file, on every system a SQLite database, then with `database: true`,
state.md §8.3), `half` (the hub does not have both files of a SQLite database in one version, also with `database: true`, and the message says
which one and what to do, state.md §18.11), `only_git` (git tracks it, and the device leaves it to git, state.md §12), on a server `computers_only` (a private name that the owner let sync, state.md §10.3), on Windows `symlink_unsupported` or a `windows_…` name rule (state.md §8.1), or the path rule an invalid
remote path breaks, and is absent for a path under a symlink (`UNSAFE_PATH_RULES` in contracts/ts has all but the path rules, and the
page has a sentence for each); one warning per space has rule `disk_full`, the first path that waits for room and
`count`, the number of versions that wait, D-320), `gitdir_outside_space` (a `.git` file points outside the space,
state.md §12), `auth_failures_high` (router: failed authentications above `authFailuresWarnPerWindow`),
`app_password_exposed` (an app password was sent over plain HTTP and revoked, webdav.md §2), `storage_over_budget`
(router: bucket estimate above `storageWarnPercent` of `storageBudgetBytes`, details `{limitName: "storageBudgetBytes",
percent}`; or the DO's own database, `ctx.storage.sql.databaseSize`, above 50 % and again above 80 % of 10 GB, details
`{limitName: "doStorage", percent}`; SEC-10. Research cloudflare.md found 10 GB and 1 GB for Free on the same page, so
on Free the router also warns at 50 % and 80 % of 1 GB), `cleanup_failing` (router: the alarm's maintenance, that is the
hourly prune, blob GC, the index checkpoints or the move to a bucket, failed 3 times in a row; details `{part:
"prune"|"gc"|"checkpoints"|"move"| "state", failures, since, retryAt, error}` with the part that failed (`move`:
state.md §2.4; `state`: the router could not store the maintenance's own state), the times of the first failure and of
the next try and the error text of the last one; it goes when a run works again, state.md §7.4, D-336),
`start_key_failed` (router: the key that starts a server with every laptop off no longer works; details `{deviceId,
class}` with the machine and a `PowerClass`; it goes when a check passes again, when a new key works or when the key is
removed, power.md §8.4; a page says "Your phone cannot start gpu-box by itself any more" and that it still starts while
a computer is on; the reason stands on the server's card), `projects_too_many` (router: a space holds as many projects
as the router keeps, so new ones are not listed, state.md §17.5; details `{spaceId, limitName}`; it goes when one is
added again). A device's space sync warnings carry `details.spaceId` (equal warnings of two spaces stay apart); an
agent-state `unsafe_path` carries `details.path`, the device path in tokenized form (state.md §15.1).
`stays_on_server` (a server): a folder or file that a job wrote beside its project stays there, because its name is taken in
the owner's folder or the server's list has no room; details `{spaceId, path, reason: "taken"|"no_room", from?}`
(server-projects.md §4). `from`, only with `taken`: the folder of a project on this server that a job moved there; everywhere
else it stays where it was. The warning goes when the name is another one or nothing is left there.

### 3.3 Storage and upload budgets (B1)

- The router keeps an estimate of stored bytes (sum of `size` of blobs it accepted minus blobs it garbage-collected;
  exact R2 usage is not queryable cheaply). A Worker can die before it reports an upload, so the end of a GC run raises
  the estimate to the size of what it listed and kept, where that is more. At `storageWarnPercent` of the
  `storageBudgetBytes` setting the status gets warning `storage_over_budget`. From `historyGivePercent` on, earlier versions of files give way (state.md §7.2), and from
  `gcEarlyPercent` on, GC does not wait for its daily time (state.md §7.4). Deletes and history pruning always work.
- **A budget is a limit for everybody** (D-807), computers too. New blob uploads end with `507 insufficient_storage
  {limitName: "storageBudgetBytes"}`:

  | Who uploads | On a bucket | On the router's own storage |
  |---|---|---|
  | a device, what can wait: `Lunafold-Upload: wait` (§5) | at the budget | at the budget less `doRoomReserveBytes` |
  | a device, everything else | at the budget plus `doRoomReserveBytes` | at the budget |
  | a web session, an app password | at the budget | at the budget |

  A limit is the number of stored bytes at which the next upload is refused, whatever its size. A device's commit of
  blobs that are stored is never refused for the room; one that adds bytes from a web session or an app password is, at
  the budget. A device that was refused keeps what it has and sends it later (state.md §2.5).
- **Big files have a part of the budget,** `bigFilesPercent`, so the rest is for code, settings and conversations. `roomBig`
  tells what is left of it (§5).
- **A budget that comes to a full router.** The first start of a version with D-807 can find more stored than the budget
  that then holds, the default or one that the owner chose. Nothing is lost: earlier versions give way, and what can wait
  waits.
  What cannot wait goes on up to `doRoomReserveBytes` above what was stored at that start, also from a device that still
  runs the version before. That mark goes once the stored bytes are under the budget, or when the owner sets one.
- More than the default comes only from the owner's own PATCH, with a step-up (§14).
- New blob bytes per UTC day: `appPasswordDailyUploadBytes` per app password, `webDailyUploadBytes` for all web
  sessions together → `429 upload_budget_exceeded`. Devices have no daily cap.
- Row caps: live locks per principal ≤ `locksPerPrincipalMax`; history versions per path ≤ `historyMaxVersionsPerPath`,
  or `doSessionVersionsMax` for a session file on a router that has storage of its own (state.md §7.2; versions older
  than the newest N, current one included, are not listed, not restorable, not readable with `atSeq` (`404 not_found`)
  and keep no blob alive, even before `historyRetentionDays`; the rows may be pruned later); stored events per session ≤
  `sessionEventsMaxBytes` (oldest purged first, `410 events_purged` for reads below the new oldest seq).
- Cloudflare and Fly spending limits are the owner's backstop where usage is billed: setup names Cloudflare's page with
  `--plan paid` (config.md §4), and Fly's with a Fly machine (machine.md §3). The exact provider settings are not verified
  (DECISIONS.md open questions).
- **The router's own storage** (state.md §2.4) has a room that ends, `doRoomBytes`, so `storageBudgetBytes` is at most
  that (config.md §6, D-503). Reads, deletes and commits of blobs that are stored go on when it is full. The bytes are the
  estimate above, and the end of each GC run replaces it with the exact size of the objects (`databaseSize`, their
  overhead included).
- **The Free plan's day on that storage** (D-504). A stored or deleted blob takes one of the account's
  `doRowsWrittenPerDay` for each started `doPieceMaxBytes`, and the router counts them with its own. Uploads (`PUT
  /v1/blobs/…`, a batch, a WebDAV `PUT`) answer `503 platform_quota_exceeded` with `resetAt` as soon as only a part of the
  day is left (D-805): `doWaitReservePercent` for what a device can wait with, `doNowReservePercent` for what it cannot,
  and `doRowsReservePercent` for web sessions and app passwords. Sign-in, leases, prompts and events live on the rest.
  Sessions go on where they are. A commit takes a row for each entry that it changes, and a renamed or moved folder is one
  for each file in it: 10,000 files are a tenth of the day.
- **The router ends its day before Cloudflare does** (D-1126), on any storage. Its own day has `doDayMarginPercent` less
  than `doRowsWrittenPerDay` and `doRequestsPerDay`. The reserves above, the warning `free_plan_quota` and its `percent`
  count from there, so 100 is the end of the router's own day. After it every call that writes answers `503
  platform_quota_exceeded` with `resetAt`, and reading goes on until the next day: `GET`, `HEAD`, and `POST
  /v1/blobs/batch-get`, with which a device fetches files. Two reads only wait for what nobody can write any more, so they
  answer this error too: `GET /v1/join-requests/{id}` while the request `asks`, and `GET /v1/passkeys` with an admin token
  while there is none. What the router writes by itself (events, leases, alarms, the time of a report) lives on the margin.
- **What goes on after the router's own day** (D-1129), since it takes access away or stops something, for whoever may
  call it on any other day: `DELETE` of `/v1/devices/{id}`, `/v1/web-sessions/{id}`, `/v1/passkeys/{id}`,
  `/v1/app-passwords/{id}`, `/v1/owner-yes` and `/v1/values/yes/{id}`; `POST` to `/v1/auth/logout`, `/v1/bootstrap`,
  `/v1/trust/new`, `/v1/machine/stop`, `/v1/machines/{id}/stop`, `/v1/sessions/{id}/cancel` and
  `/v1/devices/{deviceId}/jobs/{jobId}/stop`; `PUT /v1/ns/{ns}/keep/{id}` and `POST /v1/projects/{projectId}/keep`,
  which close a folder (§6.2); `PUT /v1/trust/{n}`, which removes a machine; `POST /v1/trust/token` with a good
  signature of a machine on the list (a wrong one gets this error, and is not counted); `POST /v1/join-requests` with a good proof of the
  account, and with its claim or from the computer that answers it `PUT` to `/v1/join-requests/{id}/steps/{step}` and
  `/v1/join-requests/{id}/trust/{n}`, with which the recovery code takes a lost computer off (D-1716; without them this error, and nothing is
  counted or written); and `POST` to
  `/v1/auth/login/options` and `/v1/auth/login/verify` with a web session, whose unlock they are. Without one these two
  answer this error like every other write.
- **Past Cloudflare's own limit** nothing goes on, reading neither. Cloudflare starts no object of the account until 00:00
  UTC (developers.cloudflare.com/durable-objects/platform/pricing), and every route answers this error. The Worker makes
  it from Cloudflare's words, among them `Exceeded allowed rows read or written in Durable Objects free tier.`, which is
  `quota: "doRowsWrittenPerDay"`. The router cannot know when Cloudflare stops it: that came between one and two hours
  after the limit, and what other apps of the account use counts too.
- **Requests** (D-504). The same holds for `doRequestsPerDay`, whichever of the two ends first; `quota` names it, in the
  error and in `free_plan_quota`. The router counts every call to `Control`, an incoming WebSocket message as a
  twentieth, each alarm, and every call to the objects of its own storage, which a Worker reports with its next request.
  It is a count of its own: Cloudflare does not say how much is left, and other apps of the account use the same day.
- **Sessions on a router without room** (D-504). A pass of the agent-state sync runs every second. After
  `insufficient_storage` or `platform_quota_exceeded` it stores nothing for `uploadHoldRetryMs`, and on a used-up day not
  beyond the end of that day and the device's own part of `uploadHoldSpreadMs`. What needs no room goes on: pulls, the
  events of its sessions (stream.md §8.7), and commits that only delete while the day has something left. A session goes
  on where it is although its newest part is not stored, and the device says that it is `behind` with it (stream.md §7.5).
  One that is released, prepared or asked for (`session.upload_request`) does not wait for the next try.

## 4. Common shapes

- `Principal` = `{ "kind": "device"|"admin"|"web_session"|"app_password"|"router", "id": string, "name": string }`.
- `Warning` = `{ "code": string, "message": string, "details": object|null, "deviceId": string|null }`.
- `Entry`, `Change`, `Base`, `CommitRequest`, `CommitResult`, `Lock`, `GuardConfirmation`: state.md.
- `SessionSummary`, `SessionDetail`, `QueuedPrompt`, `CanonicalEvent`: stream.md §7–§8.

## 5. Blobs

| Route | Request | Response |
|---|---|---|
| `POST /v1/blobs/missing` | `{ "sha256s": [hex] }` (1..`blobMissingQueryMax`) | `200 { "missing": [hex], "room"?: int, "roomNow"?: int, "roomBig"?: int }` (subset, request order; the three numbers below). One R2 `head` per hash, and a second one for a stored blob that GC deleted before (state.md §2.2). |
| `PUT /v1/blobs/{sha256}` | raw bytes, `Content-Type: application/octet-stream`, `Content-Length` required (1..`chunkMaxBytes`) | `201 { "sha256", "size", "existed": false }` or `200 {…, "existed": true}`. Stored with R2 `sha256` verification and create-only `If-None-Match: *` (state.md §2.2). Errors: `400 bad_request` (no length), `413 too_large`, `422 digest_mismatch`. |
| `POST /v1/blobs/batch` | `Content-Type: application/vnd.lunafold.blob-batch`; body = 4-byte big-endian manifest length *N*, *N* bytes of JSON `{ "items": [ { "sha256", "size" } ] }`, then the item bytes concatenated in manifest order | `200 { "results": [ { "sha256", "status": "stored"\|"existed"\|"digest_mismatch" } ] }`. Limits: ≤ `blobBatchMaxCount` items, each ≤ `blobBatchItemMaxBytes`, body ≤ `blobBatchMaxBytes` (`413 too_large`). Not atomic: each item stands alone. |
| `GET /v1/blobs/{sha256}` | optional `Range` (one range); web sessions must add `?sessionId=<id>` | `200`/`206` bytes, `Content-Type: application/octet-stream`, `ETag: "<sha256>"`, `Cache-Control: private, max-age=31536000, immutable`, `Content-Security-Policy: sandbox`, `X-Content-Type-Options: nosniff`. `404 not_found`. Used for event offloads and images (stream.md §8.7). Web sessions get only blobs referenced by that session's events or queue (else `404`); file bytes are read through `/v1/ns/{ns}/file`. |
| `POST /v1/blobs/batch-get` | `{ "sha256s": [hex] }` (1..`blobBatchMaxCount`), `BlobBatchGetRequest` | `200`, `Content-Type: application/vnd.lunafold.blob-batch`, the batch framing of `POST /v1/blobs/batch` with the stored blobs in request order (absent ones left out of the manifest); total ≤ `blobBatchMaxBytes`: the server stops before the item that would exceed it, the client asks again for the rest. Devices fetch small files with it during initial sync and handoffs (CR-15). |

Rules:
- **What can wait** (D-805): a device sends `Lunafold-Upload: wait` with `PUT /v1/blobs/{sha256}`, `POST /v1/blobs/batch`
  and `POST /v1/blobs/missing` for what state.md §2.5 names. Without the header an upload cannot wait: a device from
  before it says nothing, and its edits and conversations go on beside a newer router. The router ignores any other
  value, and the header from anybody but a device. It decides at which limit of §3.3 an upload is refused; a check is
  never refused for the room.
- **`room`**, for devices only, is how many bytes uploads that can wait may still store now, never below 0, with or without
  the header, and **`roomNow`** is the same for uploads that cannot wait. They are the router's estimate, so an upload that
  fits can still be refused. A router from before them sends none. A device that was refused, or that knows more to be
  missing than there is room for, asks again with one hash: that tells the room as well, and on a bucket each hash is a
  read that counts.
- **`roomBig`**, for devices only, is how many bytes the contents of big files may still take: `bigFilesPercent` of the
  budget less all that is stored, never below 0. Every upload counts against it, also of small files. The router refuses nothing by
  it: a device keeps to it and gives what does not fit to its data layer (data.md §2.1). A router from before it sends none.
- **Web sessions and `blobs/missing`**: for web sessions the router answers every hash as missing without touching R2
  (no probing whether content exists); uploads of existing content then return `200 {existed: true}`.
- **Touch** (D-351): `blobs/missing` (devices), `PUT` and `batch` record `touchedAt = now` for the blobs they find already
  stored whose last `touchedAt` is older than `blobTouchAfterDays` days, whatever their upload time: at most one row per
  blob in that time. GC keeps a blob for `gcGraceDays` days from its last touch (state.md §2.2, §7.4). A client that
  commits more than `blobRecheckAfterMs` after its check re-runs it (existing rule).
- **The report** (D-351): a blob that one of these requests met or stored counts as stored only once the router has
  recorded it. When that fails, the request fails with the error of the report (a `503 platform_quota_exceeded`, say),
  also for a blob that the request itself stored, and the client sends it again.
- **A blob that GC deletes meanwhile** (D-352): when it goes between the router's look and the touch, `blobs/missing`
  lists it, and a `PUT` or `batch` that met it answers `503 unavailable`. The client sends the request again, and the
  blob is stored anew. When it goes later (a purge, or a client that waited too long), the commit that names it answers
  `500 blob_missing` (state.md §2.2).
- **Batch reads (devices)**: a device fetches a file of one chunk of at most `blobBatchItemMaxBytes` through
  `batch-get`, in groups of distinct hashes planned to fit one response (at most `blobBatchMaxCount` hashes and
  `blobBatchMaxBytes` with the framing), at most `uploadConcurrency` requests at a time; larger files use `GET
  /v1/blobs/{sha256}` per chunk. A hash missing from the manifest is absent: the file fails for that pass and is
  tried again with a wait that doubles, and after its fifth failure in a row reported and left to the full rescans (D-137,
  D-320, state.md §8.1). A `batch-get` that is refused with `platform_quota_exceeded` (past Cloudflare's own limit, §3.3)
  ends the device's round, which comes again after `retryAfterMs` (D-320). One
  `batch-get` is one Durable Object request and at most `blobBatchMaxCount` R2 reads, inside the Free plan's limits
  (config.md §9).
- **The router's own storage** (state.md §2.4): the routes and their answers are the same. In place of one R2 request
  for each hash, a check is one call for each object that holds some of the hashes, and a batch, written or read, one
  for each `doPieceMaxBytes` of an object.

## 6. Spaces

`Space` = `{ "spaceId": "spc_…", "name": string (1–64), "davName": string, "caseInsensitive": bool, "createdAt": int,
"headSeq": int, "trackedFiles": int, "totalBytes": int }`. `davName` matches `^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`, is
unique case-insensitively, and defaults to `name` with other characters replaced by `-` (prefixed with `s` when the
result would not start with a letter or digit).

| Route | Request | Response |
|---|---|---|
| `GET /v1/spaces` | — | `{ "spaces": [Space] }` |
| `POST /v1/spaces` | `{ "name", "davName"?, "caseInsensitive"?: true }` | `201 Space`; `409 already_exists` (davName) |
| `PATCH /v1/spaces/{spaceId}` | `{ "name"?, "davName"? }` | `200 Space` |

Deleting a space is not in v1. A device maps a space to a local folder in its own config (config.md §1).

### 6.1 Projects

The projects of a space (state.md §17). The router finds them; no route makes or deletes one.

`Project` = `{ "projectId": "prj_…", "spaceId": "spc_…", "root": string ("" = the linked folder itself), "kind":
"workspace"|"repository"|"worktree"|"folder", "name": string (1–255), "mainProjectId": string|null, "parentProjectId":
string|null, "state": "present"|"missing", "lastActivityAt": int|null, "servers"?: [deviceId] }`.

- `mainProjectId`: a worktree's repository; null for every other kind, and while that repository is not in the list.
- `parentProjectId`: the innermost project in the list around this one, other than the linked folder itself.
- `lastActivityAt`: the newest `lastActivityAt` of its sessions, archived ones too, when the answer was made; a client
  that holds the sessions takes theirs when it is newer.
- Without sessions of our own (§2.1) a project whose folder is gone is not in the list: it would stay for its sessions,
  and nobody could archive them. Its state and its rows stay as they are.
- `servers`: the servers that have this project or a part of it (server-projects.md §6), always there for a computer and a
  page, also when empty; absent in the answer to a server. One that waits for its yes (whole-folder.md §2) is none of them.

| Route | Request | Response |
|---|---|---|
| `GET /v1/projects?spaceId=` | — | `{ "projects": [Project], "kept"?: [KeptFolder] }`: the list of state.md §17.5, of one space or of all, ordered by space and root, in one answer; an unknown `spaceId` gives an empty list. `kept`: the closed folders (§6.2), in the same order |
| `PATCH /v1/projects/{projectId}` | `{ "name"?: string (1–64) \| null }` | `200 Project`; `null` gives the folder's name back; `404 not_found` for an id that is not in the list |

To start a session in a project, `POST /v1/sessions` (§10.3) takes its `spaceId` and its `root` as `cwd`.

On a computer, `lunafold projects [--all] [--json]` (A3) reads the list with the laptop's device token. It prints a line
per project with its name, its folder and when it was last used, the newest first, and under a project its worktrees and
the projects inside it. A project whose folder is gone says so, and the linked folder itself is there when a session was
started in it. Projects with nothing in the last `projectActiveDays` are one line with their number, unless `--all`, or
when that is all of them, as in a folder that was just linked. A router from before projects answers `404`: the command
then says that the hub needs an update. `--json` prints the `ProjectsResponse`. Each line also says where the project is
(keep-here.md §8), and the projects that this computer keeps are there too: those come from the daemon (config.md §3), and
`--json` leaves out the ones that the router never had. `--keep-here <name or path>` and `--sync-again <name or path>` are the
two clicks of keep-here.md §4 and §7; the second asks its question on a terminal and changes nothing without one.

### 6.2 Keep on one computer

What it means is in keep-here.md. `KeptFolder` = `{ "id": "kep_…", "spaceId": "spc_…", "path": string, "name": string, "deviceId":
"dev_…", "deviceName": string, "since": int }`: a folder that the router has closed for the computer `deviceId`.

| Route | Request | Response |
|---|---|---|
| `PUT /v1/ns/{ns}/keep/{id}` | `KeepRequest` `{ "path": string, "seenSeq": int }` | `200 KeepResponse` `{ "rev": int }`: the folder is closed. The same when it was closed already, and then the row that is there stays. One inside another closed folder gets a row of its own |
| `DELETE /v1/ns/{ns}/keep/{id}` | — | `200 KeepResponse`: the folder is open, also when there was no such row |
| `POST /v1/projects/{projectId}/keep` | `KeepProjectRequest` `{ "deviceId": "dev_…" }` | `200 KeepAnswer` |

- `rev` is the one of the list that every device gets with this change (stream.md §5, `folder.kept`).
- **`PUT`** takes a computer's token only, for the namespace of a space. Checked in this order: the shape, `422
  invalid_request {field}` (`path` for the linked folder itself or a path that breaks state.md §5; `id` with `reason: "taken"`
  when another folder has this id); `413 too_large {limitName: "keepHereFoldersMax", limit}` when so many folders are
  closed; `409 conflict {headSeq}` when something at or below the path is newer than `seenSeq`; `409 invalid_state {state:
  "session"|"command"|"results", deviceName}` (keep-here.md §5). `deviceName` of a row follows a new name of its computer.
- **`DELETE`** takes the token of any computer of the owner.
- **`POST`** is for a page. The router asks that computer with `folder.keep` and waits at most `keepHereAskMs`. `404 not_found` for
  a project that is not in the list or a device that is not there; `422 invalid_request {field}` for the linked folder itself
  (`projectId`) and for a server (`deviceId`), and without details when the folder is only a part of a repository on that
  computer (keep-here.md §1); `501 not_supported {capability: "keep_here"}` for a computer without it; `503 unavailable` when it
  is not connected or does not answer in time. No step-up: it only stops something, and the computer can take it back.
- **`KeepAnswer`** = `{ "state": "kept"|"stopping"|"refused", "reason"?: "session"|"command"|"results"|"review", "deviceName"?: string,
  "hubCopy"?: true, "others"?: true }`, the computer's own word. `reason` stands with `refused`, and with `stopping` when that
  is why it is not at its end; `deviceName` is the device of the reason. `hubCopy`: the router has something of the
  folder. `others`: another device of the owner has the space. Any other no of the computer is such an answer, never an error.

## 7. Index and entries

### 7.1 Full index (devices)

`GET /v1/ns/{ns}/index?prefix=&cursor=&limit=&within=` → `{ "asOfSeq": int, "entries": [Entry with chunks],
"nextCursor": string|null }`, ordered by path (byte order of UTF-8). `nextCursor` is the last path of its page, so each
one comes after the one before it in that order; a device takes any other answer for an error (D-1752). Pages are not a
snapshot: after the last page the device applies `changes?since=<asOfSeq of the first page>`; entry versions make
re-applying harmless. Used for first sync and after `410 feed_expired`.

`within` is a JSON list of paths of the namespace, percent-encoded like any other value: only the entries that belong to
them come (server-projects.md §1), in the same order and with `prefix` and `cursor` as without it. Absent: everything. `[]`:
only the rule files directly in the linked folder. `422 invalid_request {field: "within", reason}` when it is no such list.
The device keeps it under `serverProjectsMaxChars`.

`kept`, a list of paths, is in each page for a server while the space has closed folders (§6.2): these are all of them, and nothing
at or below one is in `entries` or `gone`. A server that does not know one of them yet does not use the page (keep-here.md §6). A
computer gets everything, and no `kept`. **For a server, a path at or below a closed folder is one that never was in every route of §7
to §9** (keep-here.md §5).

### 7.2 Directory listing (web page, devices)

`GET /v1/ns/{ns}/entries?path=<dir>&cursor=&limit=` → `{ "dir": Entry, "entries": [Entry without chunks], "locks":
[Lock] (locks on the dir and its direct children), "nextCursor", "asOfSeq": int }`; directories first, then by name
(code point order). `path=""` = root (the root has no stored version: its `Entry.version` is the namespace's
`headSeq`). `404 not_found` if `dir` is missing or not a directory. `asOfSeq` is the namespace head the page was read
at (absent from a router older than D-327). When the owner deletes a folder from a listing, the web page sends that
listing's `asOfSeq` as the delete's `seenSeq`, so whatever was written into the folder after the page loaded stays
(state.md §4.1); the page shows what the commit result's `kept` names.

### 7.3 One entry

`GET /v1/ns/{ns}/entry?path=&chunks=0|1&atSeq=` → `Entry` (with `chunks` when `chunks=1`; with `atSeq`, the entry as it
was right after that commit, from retained history, and never with `data`). `404 not_found`.

In every answer with entries of now, here and in §7.1, §7.2 and §8.2, `data: true` marks an entry whose file is a big one
(state.md §3). A page shows such a file by its line of `GET /v1/data`, and its entry only where there is none.

## 8. Commits, feed, history, locks, guards

### 8.1 Commit

`POST /v1/ns/{ns}/commit`, body `CommitRequest` (state.md §4.1), idem → `200 CommitResult` (state.md §4.3). Errors in
state.md §4.2 order. The web page may only commit to space namespaces (`403 forbidden` for agent namespaces). Machines
may not write the agent `config` class (state.md §13.1).

### 8.2 Change feed

`GET /v1/ns/{ns}/changes?since=&limit=&compact=0|1&within=` → `{ "head", "changes": [ChangeRecord], "nextSince", "hasMore" }`
(state.md §6). `410 feed_expired`. `within` is that of §7.1 (server-projects.md §2): with it `changes` can be empty while
`nextSince` moved on and `hasMore` is true. For a server the page has `kept` as an index page has it (§7.1): what happened in a
closed folder is left out, and `nextSince` counts it.

### 8.3 History

`GET /v1/ns/{ns}/history?path=&beforeSeq=&limit=` (limit ≤ `historyPageMax`) → state.md §7.1. The last row of the last
page is the version the path had before its oldest retained change: a file that was not touched for longer than
`historyRetentionDays` and was overwritten today lists two versions, not one (state.md §7.2).

### 8.4 Restore

`POST /v1/ns/{ns}/restore` `{ "idempotencyKey", "path", "seq", "to"?, "recursive"?: bool, "base"?: Base }`, idem →
`200 CommitResult`. Goes through the same checks as a commit (locks, guard does not apply: restores add files).
`results` holds one item for each entry the restore put back (state.md §7.3): a client says what came back from it,
not from the request it sent. `404 not_found` when the path did not exist at `seq`, or when `seq` is older than the
retained history and no retained record shows the entry (state.md §7.2). `500 blob_missing` when a chunk of `path` itself
is gone, after a look at the bucket; nothing is put back then. With `recursive`, a file below `path` whose chunk is gone
stays as it is, and `results` shows what came back (state.md §7.3).

### 8.5 Recently deleted

`GET /v1/ns/{ns}/deleted?prefix=&cursor=&limit=&chunks=0|1` → `{ "items": [ { "path", "deletedSeq", "deletedAt", "deviceName",
"lastEntry": Entry } ], "nextCursor" }` (within `historyRetentionDays` of the delete; `lastEntry` with `chunks` when
`chunks=1`, which a router from before D-1402 leaves out). To bring a row back as its delete
found it: `POST restore { path, seq: deletedSeq − 1, base: {absent: true}, recursive: true for a directory }`;
`seq: lastEntry.version` names the same state (state.md §7.3). A directory and each entry that was deleted with it are
rows of their own, and so is an entry that was deleted from the directory before: the directory's row brings back
what its own delete removed.

### 8.6 Locks

| Route | Request | Response |
|---|---|---|
| `GET /v1/ns/{ns}/locks?prefix=` | — | `{ "locks": [Lock] }` (`token` is null except for the caller's own locks) |
| `POST /v1/ns/{ns}/locks` | `{ "path", "depth"?: 0\|"infinity" (default 0), "scope"?: "exclusive"\|"shared" (default exclusive), "reason": "open_in_app"\|"uploading"\|"agent_writing"\|"user"\|"editing", "informational"?: bool (default false; `editing` is always informational), "timeoutS"? (default `fileLockDefaultTtlS`, ≤ `fileLockMaxTtlS`) }` | `201 Lock` (with `token`); `423 locked {lock}` |
| `POST /v1/ns/{ns}/locks/{lockId}/refresh` | `{ "timeoutS"? }` | `200 Lock`; holder only (`403 forbidden`) |
| `DELETE /v1/ns/{ns}/locks/{lockId}?force=0\|1` | — | `204`; holder, or owner with `force=1` |

The router sends `lock.changed` to devices on every lock change (stream.md §5).

### 8.7 Conflicts

`GET /v1/ns/{ns}/conflicts?cursor=&limit=` → `{ "items": [Entry] (entries with `conflictOf`), "nextCursor" }`. Resolving
is an ordinary commit (delete the copy, or move it over the original with a `base`).

### 8.8 Mass-delete guard confirmations

| Route | Request | Response |
|---|---|---|
| `GET /v1/guards?state=pending\|all` | — | `{ "guards": [GuardConfirmation] }` |
| `POST /v1/guards/{id}/confirm` | `{}` | `200 { "guard": GuardConfirmation, "result": CommitResult }` (`result.results[].kept` names what a held folder delete left because it was written while the delete waited, state.md §4.1, §9); `409 already_resolved`; `410 expired`; bases no longer hold → guard `failed` and `409 conflict` |
| `POST /v1/guards/{id}/reject` | `{}` | `200 { "guard" }` |

Deletes of big files that wait for the owner are in the same list and take the same answers. When one device deletes both
kinds in one workspace, they are one confirmation (data-moves.md §4.3).

`reject` by the writing device is used by `lunafold sync reject <confirmationId>` on that laptop (the CLI path for a
mistaken local mass delete); the device then re-downloads the affected paths. `confirm` from a laptop is
`lunafold sync confirm <confirmationId>`: it looks the guard up with the device token (`GET /v1/guards?state=all`)
and only for a `pending` one gets an admin token from the device-authorization flow (auth.md §4.1); it prints the
answer (confirmed, with a line per folder the confirmed delete left and the entries its `kept` names; confirmed also
for `409 already_resolved` with `resolvedBy: confirmed`, as when the answer to its own confirm was lost and the retry
got that; nothing to confirm for an unknown id, `404` or another `409 already_resolved`;
expired; not applied for `409 conflict`; or the router offline). Plain `lunafold status` shows the pending ids of this
laptop's guards. With a list of machines each computer confirms and rejects with its own token, whichever server wrote it, and the
page only shows (auth.md §13.2).

### 8.9 Purge (SEC-22)

| Route | Request | Response |
|---|---|---|
| `POST /v1/ns/{ns}/purge` | `PurgeRequest { "paths": [RelPath] (1..1000), "idempotencyKey" }` | `200 PurgeResponse { "purgedVersions", "seq" }`: deletes the current entries (one commit, `seq`, null when nothing was current), every history version and deleted-list row of those paths and their subtrees, and queues their blobs for GC with no grace (blobs still referenced elsewhere stay). Owner with a fresh step-up (auth.md §4.4) only. |
| `DELETE /v1/sessions/{id}?purge=1` | — | `204`: removes the session row, its events, queue and the agent-namespace paths of the session (state.md §13.2), with the same history purge. Owner with step-up. Without `purge=1` → `405`; a session whose lease is held →
`409 invalid_state` (bring it back or let it end first). |

**In this version nobody can purge** (launch.md §6, §8.10): a version with a leaked secret stays at the hub until its history ends by
itself (§8.3), and the secret has to be changed at its maker. Where the page may purge, that is the only way to remove a leaked secret from history, and the cards of
the `project_file_contains_secret` and `settings_contains_secret` warnings link it. The blobs leave the storage with the next GC
run. On the router's own storage (state.md §2.4) Cloudflare can still bring an object back as it was at any time of the
last 30 days, for whoever may deploy to the account, as it always could for the index in `Control` (D-507). A leaked key
has to be changed at its maker, purged or not.

### 8.10 With signed changes (D-1236 to D-1239)

**State: built** (trust.md §3.6; state.md §18). It adds to the routes above; nothing is taken out of a shape.

| Route | What is new |
|---|---|
| `GET /v1/ns/{ns}/index` | each `Entry` has `signed` (ChangeSigned); the page has `gone`: [SignedGone], the signed deletes of the paths that the page covers and that have no entry, or one of a machine that is not on the list any more, in the order of the paths (state.md §18.6). A page is full when both together have `limit` lines; a delete below an entry does not count |
| `GET /v1/ns/{ns}/changes`, `/entry`, `/history`, `/deleted` | `entry.signed`; the item of a delete has `signed` itself |
| `POST /v1/ns/{ns}/commit` | `signed` on each `put`, `mkdir` and `delete`, and the change `sign` (state.md §18.8). The answers are in state.md §18.2; an item of a `409 conflict` can have `gone`. `result` of a `put` is signed with the change (trust.md §2.3), so the entry keeps it as it came |
| `POST /v1/ns/{ns}/restore`, `POST /v1/ns/{ns}/purge`, a commit with an admin token | `403 forbidden {reason: "list"}` (auth.md §13.2). `lunafold restore` on a computer takes the place of the first (state.md §18.9). A purge has none in this version: history ends by itself (§8.3), and a key that leaked has to be changed at its maker, purged or not (§8.9) |
| index, feed, entries, pieces for a server without `files` in the list | `403 forbidden {reason: "waits_for_yes"}` (whole-folder.md §2) |
| `POST /v1/guards/{id}/confirm`, `/reject` | only for what the hub's own guard holds of a server (state.md §18.7) |
| `POST /v1/devices/{deviceId}/compare` | new: `{"spaceId", "ask", "after"?}` → `200 {"answer": Signed}` (state.md §18.10). For a computer's token alone |

The new shapes (`?`: may be absent; `Stamp`: an integer from 1 to 2^53 - 1; `Ask16`: jobs.md §15.1):

```ts
type SignedGone = { path: RelPath; signed: ChangeSigned }
type SignAgainChange = { op: "sign"; path: RelPath; base: { version: Seq } | { absent: true }; signed: ChangeSigned }
type CompareRequest = { spaceId: SpaceId; ask: Ask16; after?: RelPath }
type StateCompare = { v: 1; type: "state.compare"; id: string; ts: TimestampMs; spaceId: SpaceId; ask: Ask16; after?: RelPath }
type CompareResult = { lines: ([RelPath, Stamp] | [RelPath, Stamp, "gone"])[]; more: boolean }
type HeldDeletesText = { spaceId: SpaceId; count: number; sha256: Sha256 }   // purpose "deletes": it never leaves the computer
// Entry.signed?, ChangeItem.signed?, DeletedItem.signed?, the put, mkdir and delete of a commit: ChangeSigned
// IndexPage.gone?: SignedGone[]; an item of details.conflicts: gone?: SignedGone
```

```json
{"asOfSeq":4812,"entries":[],"gone":[{"path":"work/shop/old.txt","signed":{"format":1,"key":0,"by":"dev_…","list":7,"chain":"1d3f9479e0934b37","before":1798500000000,"stamp":1798560000000,"sig":"…"}}],"nextCursor":null}
{"v":1,"type":"state.compare","id":"r51","ts":1798603605000,"spaceId":"spc_…","ask":"q7mXv0yJb2n4T8sLwE1cRg"}
{"v":1,"type":"ack","ts":1798603605400,"replyTo":"r51","result":{"answer":{"format":1,"key":0,"by":"dev_…","list":7,"chain":"1d3f9479e0934b37","with":"day","text":"{…}","sig":"…"}}}
```

The page goes on reading the index, the history and files, and shows them. What it shows is the hub's word: no page can check a signature for the person, since the hub
makes the page.

### 8.11 An older version comes back on a computer

`lunafold history [path] [--all] [--json]` and `lunafold restore <path> [version | --all] [--yes] [--json]` (A3) run on a computer,
with its device token. They read §7.1, §7.3, §8.3, §8.5 and the blobs, and never call `POST restore` (§8.4): the computer
writes the old version into its own folder, as an editor would, and from there it is a change of that computer like any
other. They need no daemon; without one the change goes up when it runs again. Each version is checked by its signature
first (state.md §18.9), and the machine and the time that both commands print are those of the signature.

**`history` of a file** lists its versions, the newest first: the version (the `seq` of its commit), when, which device
wrote it, its size, or that it was deleted. A file that nobody changed within `historyRetentionDays` has the one of now. On
a disk that takes two spellings for one name, the versions of the spelling that was asked for come too.
**Of a folder** (without a path: the one of the terminal) it lists what was deleted in it, then the files in it that changed
last. A folder that was deleted is one row, with the number and the size of its files, and each row has the version of its
delete. What the router still has and this computer does not is counted under the list. Both print at most
`historyListRows` rows, and `--all` prints all.

**`restore` of a file.** Without a version it is for a path where nothing is on this computer, and brings the newest
version that has content: the last one before the delete. Where something is, it wants a version of the list, and ends with 2 without
one. The version of a delete stands for what that delete took away.

- Only the path that was asked for is written, as this disk spells it. An answer about another path is refused, and so is a
  path that never syncs (state.md §10.3).
- The content is checked against the hashes of its chunks, and those against the `contentId` that the list showed.
- What lies there now goes into `kept/files/` first when it is the router's current version. Anything else is copied beside it first,
  under the name of a conflict copy (state.md §8). So a rule that keeps the file here keeps the copy here too.
- The new content is written to a temporary file and takes the place in one step (state.md §5.4). What was saved there
  since the command looked stays, and so does a file that a program has open to write.
- A database and its `-wal` are one version (state.md §8.3): both come, and only where no part of it is. With a list of
  machines they belong together when one machine signed both with one stamp (state.md §18.11), else when both have one
  version. A database whose writer says that it has a `-wal` never comes without that one: the command says that the hub
  does not have its newest rows, and of a folder the other files come (D-1704). A `-wal` never
  comes beside a database that is here, and no list offers it: SQLite deleted it once its rows were in the database.

**`restore` of a folder** brings back one delete in it, and never over anything. That is the newest deleted path at or below
it, or the newest one of the version that was asked for, and every older one that has no pause longer than `restoreGapMs`
to the next. With `--all` it brings every deleted path in it that is still kept. Without a version, what the router still has there and this computer does not comes first: its delete has not
gone up, or waits for a yes (state.md §9). One question names the number of files, their size, when they were deleted and
where; `--yes` answers it, and without a terminal the command wants that. When more was deleted before that, one line says so.
One line names each file of which the hub shows an older version than the one that the delete had seen. A file that can run
programs is asked about when a server wrote it, or when the command cannot tell who signed it.

- All of it is fetched into a temporary folder in the workspace first. An error on the way leaves the workspace as it was.
  The daemon removes the folder of a command that was killed.
- Then it moves into place, whole folders at once, and takes the place of nothing: where something lies, that stays.
- A `.git` comes back only as a whole, where there is no repository. One without a `HEAD` is none: a repository that was
  deleted elsewhere leaves its hooks here, since those never sync. What git itself deleted in a repository that is here is
  no part of any delete, and no list names it. That repository is named among what did not come when files in its `.git`
  were deleted at that time: they can be those of an older one that was there before.
- Two spellings of one name both come where the disk tells them apart. Elsewhere the newest has the name, and the other one
  comes under the name of a conflict copy; inside a `.git` it is only named.
- A `-wal` comes only with the version of the database that it belongs to.
- A file whose content is gone, whose name this disk refuses, or that no machine of the list signed, is named, and the others come. So is an environment file
  that the router knows in a folder that came back (`GET /v1/values`): its values cannot come.
- A protected file (state.md §10.4) that a server wrote last is named before the question, since it can run programs
  here. With `--yes` alone it stays out and is named.

**One sentence and no change** for: a database with a `-wal` or a `-journal` beside it, a path in `.git` (git's own history
is the way there), a `.env` file (its values are not in the file history, so only another computer that has the file can
give it back), a path that never syncs, a folder that is kept on one computer (keep-here.md), a name that a folder has now,
a parent that is a file or a link, a file that a program has open to write (on Windows: open at all), a disk without room,
content that is gone, and a router that does not answer.

`--json` prints one object. Times are in ms, and paths are those of the space.

| Command | Object |
|---|---|
| `history` of a file | `{ "path", "versions": [ { "version", "at", "device", "size", "deleted", "current" } ], "more": bool }` |
| `history` of a folder | `{ "path", "deleted": [ { "path", "version", "at", "device", "folder": bool, "files", "size" } ], "changed": [ { "path", "version", "at", "device", "size" } ], "missing": files that the router has and this computer does not, "more": bool }` |
| `restore` | `{ "path", "version"?, "files", "size", "kept"?: path of the copy, absolute in `kept/files/`, "left": [ { "path", "why" } ], "earlier"?: true when more was deleted before }` |

`missing` counts only when `changed` was read: without `--all` that needs room under the deleted rows.
A refusal is a line on stderr with exit code 1. `restore` ends with 1 too when nothing came.

## 9. Downloads

### 9.1 One file

`GET /v1/ns/{ns}/file?path=&atSeq=&disposition=attachment|inline`

- `200` streams the chunks in order (prefetching ≤ `downloadPrefetchChunks` R2 reads). Headers: `Content-Type` (from the
  extension table below, else `application/octet-stream`), `Content-Length`, `ETag: "<contentId>"`, `Last-Modified`
  (from `mtimeMs`), `Accept-Ranges: bytes`, `Cache-Control: private, no-cache`,
  `Content-Disposition: attachment; filename="<ASCII fallback>"; filename*=UTF-8''<percent-encoded name>`,
  `X-Content-Type-Options: nosniff`, `Content-Security-Policy: sandbox`.
- `disposition=inline` is honoured only for `image/png`, `image/jpeg`, `image/gif`, `image/webp`, `image/avif`,
  `application/pdf`, `audio/*`, `video/*` and text types served as `text/plain; charset=utf-8`; everything else (HTML,
  SVG, XML, JS, unknown; extensions `html`, `htm`, `svg`, `xml`, `js`, `mjs` even where the table maps them to a text
  type) is always `attachment`. Inline responses keep `Content-Security-Policy: sandbox` (DESIGN §16.6).
  Whether browsers render PDFs inline under `sandbox` must be tested by B2; if not, PDFs use attachment and the page
  offers "open" via a blob URL.
- `Range` (one range) → `206` + `Content-Range`; several ranges → `200` full body; `416 range_not_satisfiable`.
  `If-None-Match` matching → `304`; `If-Match`/`If-Range` per RFC 9110.
- More than `downloadMaxChunkReads` chunks → `413 too_large {limitName: "downloadMaxChunkReads"}` before any byte is sent.
- Directories and symlinks → `422 invalid_request {field: "path", reason: "not_a_file"}` (use §9.2 for folders).
- A missing chunk aborts the stream (connection reset after headers) and is logged as `blob_missing`.

Extension table (lowercase): `txt md csv tsv log json yaml yml toml ini xml html htm css js mjs ts tsx jsx py go rs java
c h cpp sh rb php sql svg` → text types (text served inline as `text/plain`); `png jpg jpeg gif webp avif heic` → images
(`heic` attachment only); `pdf` → `application/pdf`; `xlsx` → `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`;
`docx`, `pptx` → their OOXML types; `zip` → `application/zip`; `mp3 m4a wav` → audio; `mp4 mov webm` → video.

### 9.2 Folder as zip

`GET /v1/ns/{ns}/zip?path=<dir>&name=<zip file name without .zip>[&symlinks=1]`

- Symlinks (SEC-9): by default no symlink entry is written; their paths and targets are listed in a text entry
  `LUNAFOLD-SYMLINKS.txt` at the zip root (`<path> -> <target>` per line, only when there is at least one). With
  `symlinks=1` the zip includes symlinks whose target is relative and resolves inside `path`; the others are still only
  listed.
- Pre-flight before any byte: entries under `path` (files, symlinks, directories; excluding names `.DS_Store` and
  `._*`) ≤ `zipMaxEntries` and total chunks ≤ `zipMaxChunkReads`, else `413 zip_too_large`. On the router's own storage
  a chunk counts once for each started `doPieceMaxBytes`, the calls that read it, and once more while the files move to
  a bucket, which is asked first.
- Format: PKZIP with every entry **stored** (method 0, no compression, so the Worker does no compression or hashing); the
  CRC-32 written for each file is `Entry.crc32`; sizes are known up front, so local headers carry final values (no data
  descriptors); names UTF-8 (general-purpose bit 11), relative to `path`, directories end with `/`; mtime as DOS time
  (UTC) plus the extended-timestamp extra field `0x5455`; external attributes carry Unix modes (`0100755` exec,
  `0100644` file, `040755` dir, `0120777` symlink with the target as content); ZIP64 extra fields and the ZIP64 end
  records when any size or offset ≥ `0xFFFFFFFF` or entries ≥ 65535.
- Headers: `Content-Type: application/zip`, `Content-Disposition: attachment; filename*=UTF-8''<name>.zip`,
  `Content-Length` (computed exactly from the entry list), `Accept-Ranges: none`.

## 10. Sessions

Without sessions of our own (config.md §3) only a laptop's `GET` of §10.1 and the delete of §8.9 answer here; the rest is
refused (§2.1).

### 10.1 List and read

- `GET /v1/sessions?spaceId=&archived=0|1&cursor=&limit=` → `{ "sessions": [SessionSummary], "nextCursor" }`, newest
  `lastActivityAt` first; `archived=0` (default) hides archived sessions.
- `GET /v1/sessions/{id}` → `SessionDetail`; `404 session_not_found`.

### 10.2 Update

`PATCH /v1/sessions/{id}` `{ "title"?: string (1–200) | null, "archived"?: bool, "pinned"?: bool }` → `SessionSummary`.
The title is a Lunafold display title stored in the router (it does not write the transcript); `null` restores the
agent's title.

### 10.3 New session

- `POST /v1/sessions` `{ "idempotencyKey", "agent": kind, "spaceId", "cwd": string (relative, `""` = space root,
  must be an existing directory), "prompt": [ContentBlock] | null, "agentModeId"?: string, "deviceId"?: string }`, idem →
  `202 SessionRequest`. A folder that the router does not have yet, such as that of a project that waits (state.md §2.5),
  is `422 invalid_request {field: "cwd", reason: "not_a_directory"}`: until it is there, a session starts on its computer.
- `deviceId` (D-452): the machine or the laptop the session starts on, its place from then on (modes.md §1). One that
  cannot take it now is refused, and nothing is stored: `409 laptop_not_present`, `409 machine_unavailable`; an unknown
  or revoked device is `422 invalid_request {field: "deviceId", reason: "unknown"}`. An own machine that is off starts
  with it (modes.md §8.1; web: step-up). Without it the session starts where the stored mode says and waits there with a
  `pausedReason` while that device is away; that starts no machine.
- `agent` (D-735): `claude`, one of `settings.agents`, or a kind that the picked device reports by itself, of the
  person's own file. Another one is `422 invalid_request {field: "agent", reason: "unknown"}`. A device that says that it
  cannot start the agent now is refused, and nothing is stored: `409 agent_not_available`, `409 agent_not_signed_in`. A
  laptop that is away is refused as above, before its agents are looked at. A server that is off is not refused for an
  agent that it has not set up yet: the request waits (`pending`) until the server is on and has the agent.
- The mode of an agent other than Claude is one of the `phoneModes` that its device reports (agents.md §3.12), and
  `not_allowed` else. When none is named, the device starts it in the first of them. The lists of the next two points
  are Claude's. Which of its modes need the step-up on a laptop is in auth.md §4.4.
- An absent `agentModeId` is `DEFAULT_SESSION_MODE` (`default`: the agent asks before it edits a file or runs a
  command), which the router stores and sends with `session.create` (D-341). `422 invalid_request {field:
  "agentModeId", reason}`: `format` (not a string of 1–64 characters), `not_allowed` for a mode of
  `NEVER_REMOTE_SESSION_MODES` (`auto`, `bypassPermissions`, `dontAsk`: a model or nothing answers, D-342), but for
  `OWNER_YES_MODES` while the owner's yes covers them for that agent (auth.md §4.5), or `device_outdated` for one of
  those two when the device of the session's place does not check the yes itself (it last connected without the
  capability `owner_yes`, D-379): it needs an update. A request that waited for a device that never connected before,
  and then turns out to be such a one, starts in `DEFAULT_SESSION_MODE`. The device that starts the session checks its
  own list, and the yes itself (modes.md §6, §6.1). The page always names the mode, also when it is the owner's default
  (`newSessionModes`, config.md §6): the router fills nothing in from that setting (D-377).
- A mode other than `ASK_FIRST_AGENT_MODES` needs what §10.9 asks for it (`403 step_up_required`, D-378) when the
  session's place is a laptop, also while that one is away: it runs the session later. The router keeps with the request
  whether it passed that check; one that did not (its place is the cloud machine) starts in `DEFAULT_SESSION_MODE` when
  a laptop is granted it all the same, as one that an older router let go to either.
- `SessionRequest` = `{ "requestId": "req_…", "state": "pending"|"starting"|"created"|"failed"|"cancelled",
  "pausedReason": string|null, "sessionId": string|null, "error": ErrorBody|null, "createdAt", "updatedAt",
  "spaceId"?: string, "cwd"?: string, "agent"?: string, "trust"?: TrustCard }`; a router from before `agent` leaves it out.
- The router treats a pending request as a session that needs a runner (modes.md §4), unless it waits for folder trust
  (below), grants with `session.create` (`starting`), and marks it `created` when the device's `session.register
  {requestId}` arrives (the `prompt` is then queued as the first QueuedPrompt) or `failed` on `session.create_failed`.
  A device that goes away before that register leaves it `pending` again (modes.md §5.4).
- **Folder trust** (D-344, D-348, agents.md §3.9). A device that starts no agent, since the folder lists something of
  its own that nobody trusted, says so with its list: `session.create_failed {trust_required}` for a request,
  `session.trust_needed` for a session (stream.md §5). The request stays `pending`, or the session waits with its
  prompt, both with `pausedReason: trust_needed`, and `trust` of the `SessionRequest` or `SessionDetail` is the TrustCard
  `{ "spaceId", "cwd", "listedAt", "groups": [{ "group", "count", "names": [string] }], "changes": [{ "group", "name",
  "change": "added"|"changed" }] }`: what of the list no record holds, by group, and when the folder or a parent has a
  record, what of that is new or changed since (`changes` is empty with none). Names and counts only, never digests or
  values. While the list has an item of group `values` whose `root` is the session's folder or one above it, and of which
  the router knows values, the card also has `values` (values.md §5.6), from the router's own rows: `{ "deviceId", "root", "files", "names" (both
  counts), "ready": bool, "signIns": [string] }`. An older page shows the item's `name` in its group. The router grants
  it again only after the tap, or when modes.md §3.2 ends the wait.
- **Records** (D-345, D-349) are kept per (space, folder, agent kind, kind of device that made the list): the newest
  `trustItemsMax` items, their hash, the source and the time of the last change. An item gets there by the owner's tap
  (`tap`), by the registration of a created session with the list it started with (`start`, or `claude` when the
  agent itself trusts the folder there), or by a laptop's registration with the list of a folder the agent trusts
  there (`claude`); a list merges into its folder's record, an empty one makes a record too, and the router takes no
  other list. `session.create` and `lease.granted` carry what counts for their device (`trust`, stream.md §7.5): the
  digests of the whole space, since a digest names its file's folder, those of the session's folder and its parents
  first, at most `trustGrantItemsMax`. A laptop gets only what laptops listed; a machine gets both. The digest of an
  item of group `values` or `setup` counts for every agent kind (D-782, D-791): it is about a project and a server, not
  about an agent.
- `POST /v1/session-requests/{requestId}/trust` → `200 SessionRequest` and `POST /v1/sessions/{id}/trust` → `202
  SessionActionResponse` (web only), body `{ "listedAt": int }`: the owner trusts the list whose card he read. Needs a
  step-up within `stepUpMaxAgeMs` (`403 step_up_required`, auth.md §4.4). `409 invalid_state` when it does not wait for
  trust or the card has another `listedAt`: the page reads it again. The router records the whole list and grants again,
  this one and every other request and session whose list is trusted now; each device checks its own list against the
  record before any agent starts. No warning follows: the owner knows what he tapped. On a list with an item of group
  `values` this tap alone means "Start without them": only the yes of values.md §5.2, given before it, sends any.
- `GET /v1/session-requests/{requestId}` → `SessionRequest`; `DELETE` (while `pending`, a request that waits for trust or
  for its device too, while `starting`, or `failed`) → `200` with `cancelled`; otherwise `409 invalid_state`. A page
  lists every request that waits (`sessions.changed.requests`, stream.md §6), so that the owner can cancel it (D-453). A
  `failed` request rings (push.md §1) and stays in that list until its owner has closed it this way: the sheet that
  asked for it can be closed long before it fails.
- A request cancelled while `starting` sends its device `lease.revoke` with the request's id, and the device ends the
  start. A session that it registers all the same is shown nowhere, and what it stored in the hub goes (as after a
  change that was given up, handoff.md §13).

### 10.4 Events and event keys

- `GET /v1/sessions/{id}/events?afterSeq=&beforeSeq=&limit=` (at most one of the two; neither = newest page; `limit` ≤
  `eventsPageMax`, body ≤ `replayPageMaxBytes`) → `{ "events": [CanonicalEvent] (ascending seq), "firstSeq", "lastSeq",
  "hasMoreBefore": bool, "hasMoreAfter": bool }` (`firstSeq` and `lastSeq` are 0 when `events` is empty;
  `hasMoreBefore` counts retained events only, so it is false when every older event was purged). Retracted
  events are included with their `retract` events; the
  client applies stream.md §8.5 rendering rules. `410 events_purged`.
- `GET /v1/sessions/{id}/event-keys?prefix=&cursor=&limit=` (lease holder only, else `403 forbidden`) →
  `{ "keys": [ { "eventKey", "seq", "contentHash", "retracted": bool } ], "nextCursor" }`; used after a transcript rewrite
  (state.md §15.4).

### 10.5 Resume (make a past session runnable)

`POST /v1/sessions/{id}/resume` `{}` → `200 { "session": SessionSummary, "uploadRequested": bool }`. Sets `pinned`; if
`stateSync = metadata`, sends `session.upload_request {scope: resume}` to the laptop that registered it (`409
state_unavailable` when it is offline). No agent starts until a prompt arrives (§10.6).

### 10.6 Prompts and the queue

- `POST /v1/sessions/{id}/prompt` `{ "idempotencyKey", "content": [ContentBlock] }`, idem → `202 { "prompt":
  QueuedPrompt, "position": int (0 = next) }`. Content: `text` blocks MUST; `image` blocks with `uri:
  "lunafold-blob:<sha256>"` and `data: ""` COULD (else `422 invalid_request`). Errors: `409 open_in_terminal`,
  `409 folder_moved` (state.md §17.4: a new session in the folder's new place goes on there), `409 queue_full`, `413
  too_large` (`promptMaxBytes`), `403 step_up_required` (below). A prompt to a session that waits for folder trust ends
  that wait: its runner lists the folder again (§10.3). A prompt to a session whose laptop sleeps is taken and waits
  (modes.md §7): the session's `state` is `paused`, its `pausedReason` `laptop_away`.
- A prompt with a text block that starts with `/plugin`, `/plugins`, `/marketplace`, `/config`, `/settings`,
  `/auto-mode-setup` or `/import`, here and in `POST /v1/sessions`, needs a step-up within `stepUpMaxAgeMs` from a web
  session (D-350). The adapter or Claude Code runs those itself, with no question, and they change what later runs
  unasked on that device: a plugin's code, the owner's settings (such as the mode of his next terminals), the rules of
  Auto mode's second model, MCP servers taken over from another tool.
- `DELETE /v1/sessions/{id}/queue/{promptId}` → `204`; `409 invalid_state` while `delivering`, also for the message that
  the new agent of a change was given (§10.10); `404 not_found`.

### 10.7 Cancel, pick the device, retry

| Route | Effect | Response |
|---|---|---|
| `POST /v1/sessions/{id}/cancel` | `session.cancel {reason: owner}` to the holder (wrapped TUI: interrupt). A cut reply that waits to go on is dropped instead, and its holder, if it has one already, gets the message too (modes.md §3.3). Body `{ "turnId"?: string }`: only that reply is meant, and when another one runs or waits by then nothing is stopped (D-684) | `202 { "sent": bool }` (false when no reply runs or waits to go on, or another than `turnId`); unwrapped terminal → `409 open_in_terminal` |
| `POST /v1/sessions/{id}/bring-back` | "Switch to laptop", handoff.md §6. Optional body `{ "when": "now" \| "turn_end" }` (no body or no `when`: `now`; `turn_end` lets a running reply finish on the cloud machine first and acts as `now` when none runs): the session's place becomes its home laptop (modes.md §4.1) | `202 { "session" }`; `200 { "changed": false }` if it is there already; `409 laptop_not_present`; `409 state_unavailable` (only another laptop has the conversation, or a device that is away has the rest of it, modes.md §4.1); `409 folder_moved` (state.md §17.4); `507 insufficient_storage` or `503 platform_quota_exceeded` (what still has to go up would be refused, modes.md §4.1); `422 invalid_request` (`field: when`) for another `when` |
| `POST /v1/sessions/{id}/run-on` | The owner picks the device, handoff.md §6: "Continue on build-box", "Move here". Body `{ "deviceId": string, "when"?: "now" \| "turn_end" }` (no `when`: `turn_end`): the session's place becomes that device, the machine or a laptop (modes.md §4.1). An error or a pause of the session ends, as with a retry. An own machine that is off starts with the pick (modes.md §8.1) | `202 { "session" }`; `200 { "changed": false }` if it is there already; `403 step_up_required` for a machine that has to start; `409 laptop_not_present`; `409 state_unavailable`; `409 machine_unavailable`; `409 folder_moved` (state.md §17.4); `507 insufficient_storage` or `503 platform_quota_exceeded` as for `bring-back`; `422 invalid_request` (`field: deviceId`, `reason: unknown`, or `field: when`) |
| `POST /v1/sessions/{id}/retry` | clears `error`, or `paused` with `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large` or `state_unavailable` (modes.md §3.3), resets machine retries, re-evaluates (a cause that still holds pauses it again). A session with `session_not_found` whose first message never reached an agent, since that ended while the message waited (environment.md §10.1), is taken away: a new request starts another one with all messages of its queue as the first prompt, and the page goes to it | `202 { "session", "request"? }`, `request` (`SessionRequest`) only for the new one; `409 invalid_state` otherwise |

### 10.8 Permission and elicitation answers

- `POST /v1/sessions/{id}/permissions/{requestId}` `{ "outcome": { "outcome": "selected", "optionId": string } }` →
  `200 { "resolved": true }`; `optionId` must be one of the request's options (`422 invalid_request`); `409
  already_resolved`; `404 not_found`. An `allow_*` option of a session on a laptop needs the step-up of auth.md §4.4
  (`403 step_up_required`), unless the owner's yes covers the session's agent (D-378).
- `POST /v1/sessions/{id}/elicitations/{requestId}` `{ "response": { "action": "accept", "content": object } |
  { "action": "decline" } | { "action": "cancel" } }` → `200 { "resolved": true }`; `content` is validated against
  `requestedSchema` (required properties, types, enum/oneOf values; `422 invalid_request {field}`).
- First answer wins (stream.md §10).
- **A tap counts once** (D-687). The web app keeps a message, with its idempotency key and the ids of its photos, and an
  answer until the router has answered, and sends them again by itself: after a new `viewer.welcome`, when the browser is
  online again, when the page comes to the front, and in between with a growing wait that each of these starts over. A
  repeated message has the same key. A repeated answer that finds `already_resolved` is no error, also when it was the
  browser itself that sent the request a second time: the page shows the answer that counted, and says that the request
  was already answered when `same` is false. Of two answers in two tabs the last one goes out. An answer is kept for
  `stepUpApproveMaxAgeMs`, and one that needs the owner's unlock only once that is done. The check of that unlock is sent
  again too, for as long as the page is open, so a cut asks for his face no second time (auth.md §4.4). A message is kept
  for `idempotencyTtlMs`, also when the router's free day is used up. After that it is not sent, and its words are back in
  the box, unless the queue or the newest `webTapLookPagesMax` pages of the conversation have it. A cancel is sent again only
  while the reply that it names runs; one that names none is not, and the page says that it did not stop. An error that
  may pass ends a tap after `webTapRefusedMax` of them, a try without an answer never does. What the page keeps, and what
  never, is in auth.md §9.

### 10.9 Agent mode of a running session (D-143)

`POST /v1/sessions/{id}/agent-mode` `{ "agentModeId": string (1–64) }` → `202 { "session": SessionSummary }`. The owner
picks the agent's permission mode (ACP `session/set_mode`), not the deployment mode.

- **Offered** when the session's `canSetAgentMode` is `true` (stream.md §7.1); otherwise `409 invalid_state {state}`:
  a session a terminal runs (it keeps its own mode), one that is `paused`, in `error` or in a `handoff`, one whose
  lease is being revoked, and one whose runner does not announce capability `agent_mode`.
- `422 invalid_request {field: "agentModeId", reason}`: `format` (not a string of 1–64 characters), `not_allowed` for
  a mode of `NEVER_REMOTE_SESSION_MODES` on any device, checked before the agent's modes (D-342), or `not_offered`
  when the session's `agentModes.availableModes` is known and does not list the mode. A mode of `OWNER_YES_MODES` is
  allowed while the owner's yes covers it for the session's agent (auth.md §4.5), and then never `not_offered`: an agent
  that was not opened for it does not list it (modes.md §6.1). It is `device_outdated` when the device that would apply
  it does not check the yes itself (no capability `owner_yes`, D-379): that one needs an update. A device's own list
  (`remoteSessionModes` on a laptop, config.md §1) is not known to the router: the device refuses there (below).
- **Right**: owner, as for answering a permission request. A mode other than `ASK_FIRST_AGENT_MODES` (`default`,
  `plan`: the agent asks before every change) for a session a laptop runs, or would run, needs a web step-up within
  `stepUpApproveMaxAgeMs` (`403 step_up_required`, auth.md §4.4), or the owner's yes for that agent (D-378). A mode the
  router does not know counts as one that approves by itself; which modes of an added agent ask first is said there,
  too. The router keeps with the wish whether the request passed
  that check (a mode in which the agent asks first, a step-up of that age, the owner's yes, or an admin token): a wish
  that did not is never sent to a laptop (below).
- **With a holder**: the router sends `session.set_mode` (stream.md §5). The holder's canonical
  `current_mode_update` (key `mode:…`) comes ahead of its ack, and the ack sets `agentModeId`. A refusal ends the wish
  and shows as a canonical `notice` with title `Mode not changed`; `agentModeId` keeps its value, or takes the mode
  the agent went to instead. When the holder's agent was not opened for a mode of `OWNER_YES_MODES`, or a question of it
  is open, the holder gives the session back and the next grant starts it in the mode (modes.md §6.1): at once for an
  idle session, in a reply at the agent's next question or at its end. Until then the wish is kept
  (`wantedAgentModeId`).
- **With no holder**: the wish is kept (`wantedAgentModeId`) and goes to the next holder, after its first
  `session.state` and before the prompt. A grant to a holder that cannot take it (a `tui` lease, no `agent_mode`)
  ends the wish. So does a grant to a laptop when the wish names a mode that approves by itself and was made without
  the laptop's step-up (the session ran, or would have run, on the cloud machine then): moving a session does not
  get around the step-up, not even once a reply ran in the mode on the machine (auth.md §4.4). The picker then shows the
  mode the agent is in.
- **Until a reply starts in the mode**, the router sends it again to every new holder: an adapter resumes with the
  mode of the last reply, not with one set after it. The wish ends when the router accepts a `turn.started` of an
  epoch in which the mode was applied. It also ends when the agent leaves the mode by itself during a reply (an
  approved plan ends plan mode): the holder's canonical `current_mode_update` with `source: runner` and another
  mode, accepted while a turn runs in an epoch in which the mode was applied. No later holder is then put back into
  the picked mode. Until then each grant names the mode too (stream.md §7.1): a cut reply goes on before the message
  comes.
- A later request replaces an earlier wish. The holder applies the changes in the order the router sent them, so two
  picks in a row end in the second.
- The route is not idempotent by key: sending the same mode again applies it again, with no other effect.

### 10.10 Another agent goes on (D-739)

`POST /v1/sessions/{id}/agent` `{ "idempotencyKey", "agent": kind, "when": "turn_end"|"now", "prompt"?: [ContentBlock] }`
→ `202 { "session": SessionSummary }`, the old session with its `agentChange`. The conversation goes on with the other
agent, at the place where the session is (modes.md §1). What happens then is handoff.md §13.

- `when` counts only while a reply runs: `turn_end` lets it end first, `now` cuts it as `POST /cancel` does.
- `prompt` is the owner's first message to the new agent. Without it the agent gets the first of his messages that waits,
  and is told to go on when there is none. From then on that message cannot be taken out of the queue any more (§10.6:
  `409 invalid_state {state: "delivering"}`).
- The agent the session has already: `200 { "changed": false }`.
- **On a server that is off it is his Start**, as a pick of it is (§10.7): with the unlock (`403 step_up_required`), and
  `409 machine_unavailable` when nobody can start it now, or while it stops. The change waits until the server is there,
  and the session shows `paused` with `machine_offline`.
- **Its conversation has to go up first** when a device holds its lease or has a part that the router lacks. While the
  router refuses even that (§3.3), the change answers as that upload would, `507 insufficient_storage` or `503
  platform_quota_exceeded`, and nothing changes.
- It starts in the owner's `newSessionModes` of that agent when the agent asks him in that mode (auth.md §4.4) or his yes
  covers it, else in the first of the `phoneModes` that its device reports. No step-up is asked, so none can be passed
  over: a mode that approves by itself is picked afterwards (§10.9).
- `run-on` works while the change waits, and the new agent then starts there. Once it starts, `run-on` is `409
  invalid_state {state: "agent_change"}` until it has answered.
- The folder's trust for the new agent is asked on the old session: its `trust` card, its `pausedReason` and its `trust`
  route (§10.3).
- Refused, and nothing changed: `409 agent_not_available {deviceId, reason}` with `reason` `not_added`,
  `device_outdated` (no capability `agents`), or the agent's `state` there; `409 agent_not_signed_in {deviceId}`;
  `409 open_in_terminal`; `409 state_unavailable {deviceId}`: the conversation is only on a computer that is away; `409
  laptop_not_present` and `409 machine_unavailable`, as for `run-on`; `409 invalid_state {state}` with `state`
  `agent_change` while a change waits or runs, or `not_current` for a session that has a `continuedBy`.
- `POST /v1/sessions/{id}/agent/cancel` `{}` → `202 { "session" }`: the old session is as before. `409 invalid_state`
  when no change waits or runs: the new agent has answered.
- A prompt, a pick of a device or a mode for a session that is not the current one: `409 invalid_state {state:
  "not_current", sessionId}`, which names the current one.

## 11. Web uploads, editing, open in app

### 11.1 Uploads (B2)

1. Read the file with `File.slice()`; chunk with the **fixed** profile (`workerChunkBytes`; one chunk if ≤
   `singleChunkMaxBytes`); hash each chunk with `crypto.subtle.digest("SHA-256")`; compute the CRC-32 (state.md §2.3) in
   the page; compute `contentId`.
2. `POST /v1/blobs/missing`, then `PUT /v1/blobs/{sha256}` for the missing ones (`uploadConcurrency` in parallel); many
   small files may use `POST /v1/blobs/batch`.
3. Commit `put` with `base: {absent: true}` (new file) or `{version: <the version being replaced>}` ("Replace with new
   version"), `autoParents: true`, `message: "web upload"`, a new `idempotencyKey`. Folder uploads: one commit per
   ≤ `commitMaxChanges` files. Files above `maxFileBytes` are refused in the page.
4. On `409 conflict`: offer **keep both** (commit to the conflict-copy name, state.md §8, `base {absent: true}`,
   `conflictOf`; the name's device part is the browser's device type, the name the page suggests for a passkey, e.g.
   `iPhone`, reduced to the `deviceName` characters of config.md §1), **overwrite** (`base {version: current}`), or
   cancel. After a retry, a conflict whose `current` already equals the change (same kind and `contentId`; `null` for
   a delete) counts as done (CR-39, state.md §4.2 step 3).

### 11.2 In-browser editor saves (CodeMirror 6)

1. Open: `GET file` (and `GET entry` for metadata); editable only if `size ≤ editorMaxBytes` and valid UTF-8; else
   read-only. The editor's base is the `ETag` of its `GET file` response (`{etag}`), so base and content always match
   (CR-33).
2. Take an informational lock `POST locks {reason: "editing", informational: true, timeoutS: editingLockTtlS}`; refresh
   every `editingLockRefreshS`; delete on close. It is shown to others and never blocks anything (DESIGN §16.5).
3. Save: keep the BOM and the original line ending (in a file that mixes them, the most frequent one); hash in the browser as in §11.1; commit `put` with
   `base: {etag: <ETag of the opened content>}`, `exec` and other fields unchanged, `mtimeMs = now`, `message: "web edit"`.
4. `409 conflict`: fetch the current text and show `@codemirror/merge` with **overwrite** (`base {etag: current}`),
   **merge then save** (same), or **save as conflict copy**. A `409` with `current: null` (the file was deleted or
   moved) offers **save as a new file** (base `{absent: true}`). Drafts persist in IndexedDB until saved, or until the
   owner signs this browser out: the page names those files in its question first (auth.md §5).

### 11.3 Open in app (DESIGN §16.5)

| Platform | Open | Save back |
|---|---|---|
| iOS | `navigator.share({files: [File]})` (the app gets a copy); or the WebDAV File Provider app (webdav.md §11) for in-place editing | "Replace with new version" (`<input type="file">`) → §11.1 step 3 with the recorded version |
| Android | `navigator.share({files})` or download | the installed web page is a Web Share Target (§11.4): the service worker receives the edited file and the page commits it against the recorded version; or Owlfiles/DAVx⁵ in place |
| Desktop (COULD) | `ms-word:ofe\|u\|https://<host>/dav/<davName>/<path>` (Office desktop over WebDAV with an app password) | Office saves through WebDAV |
| Everywhere | download (`attachment`, right name and type) | "Replace with new version" |

When "Open in app" starts, the page records `{namespace, path, version, contentId, name, openedAt}` in IndexedDB and
takes an informational lock `reason: "open_in_app"` (`fileLockDefaultTtlS`). The save-back commit always uses that
`version` as its base, so an agent edit made meanwhile produces a `409` (keep both / overwrite), never a silent loss.

### 11.4 Share target

While `page_files` sleeps (launch.md) the manifest has no `share_target`. A phone keeps the old one of an installed app
for a while: the page then says that this version takes no shared files, and they go when the owner closes that. The
Worker answers `303` to `/`. Awake, it is so:

Web manifest: `"share_target": { "action": "/share-target", "method": "POST", "enctype": "multipart/form-data",
"params": { "title": "title", "text": "text", "url": "url", "files": [ { "name": "file", "accept": ["*/*"] } ] } }`. The
service worker handles the POST: refuses payloads above `shareMaxFiles` files or `shareMaxBytes` in total, stores the
files in IndexedDB under a random id (dropped after `shareHoldMs`) and answers `303` to `/#/share?id=<id>`; the page
matches each file by name to a recorded open-in-app item (ask when several match or none) and **always** shows a
confirmation (name, size, target path, a preview for text and images) before it commits (§11.1); any site can send this
POST, so nothing is committed without that click (SEC-20). If the request reaches the Worker (no service worker), the
Worker answers `303` to `/#/share?error=no_service_worker` without reading the body.

## 12. Devices and enrollment

`Device` = `{ "deviceId", "kind": "laptop"|"machine", "name", "primary": bool, "createdAt", "lastSeenAt": int|null,
"presence": "online"|"sleeping"|"offline", "appVersion": string|null, "os": string|null, "arch": string|null,
"agents": [AgentAuthStatus], "claudeCodeVersion": string|null, "revokedAt": int|null, "sealKey"?: string, "hardware"?:
Hardware, "diskFreeBytes"?: int, "gpu"?: GpuReport, "addedBy"?: deviceId, "addedVia"?: "ssh"|"line", "capabilities"?: [string], "restore"?:
RestoreReport, "asleep"?: true, "fileSync"?: DeviceSync, "keptHere"?: int, "waitsForYes"?: { "address"? } }`; `keptHere` is the number of folders that this computer
keeps and the router never had (stream.md §7.6), absent for none; `sealKey` is the public half of the
device's seal key (values.md §3, §10.1), absent for one that has none. `addedVia` is how a new server came in (auth.md
§3.1), and `addedBy` the computer that let it in over SSH, also after that computer was removed; one that joins again is
there with its new id (auth.md §4.7). A server that came by a line has no computer that reaches it: its sign-in opens on
its own console.
`waitsForYes` is there for a server that has not the person's yes to the whole folder (whole-folder.md §2), with the
address that it was added at where one is known: for the eye, never for a command (D-1609). A server reads no address.
`os` is `darwin`, `linux` or, for a laptop, `windows` (D-420); a page shows a value it does not know as written.

`hardware` and `diskFreeBytes` are what the device said of itself in its last `device.status` (stream.md §7.6, D-611).
The router checks each field by itself: a wrong one, or a number over its limit, is left out and costs neither the others
nor the message; a text is cleaned and cut as there; of a list that is too long the first `hardwareGpusMax` cards stay. A
`device.status` without hardware keeps the last one, since a device that has just started has not read it yet; one
without free disk takes that away. A reader draws the texts as text from outside.

`capabilities` are those of the device's last `hello` (stream.md §5), at most `deviceCapabilitiesMax`, also ones that the router does not
know: other devices ask whether it has `setup_sync` (state.md §13.7). It is `[]` for a device that never connected and
absent from an older router. `restore` is what is back on a computer that joined (stream.md §7.6). It goes with the
report that no longer has it, one that says `everything` after `restoredShownMs`, and is absent for a removed computer.

`asleep` says of a computer that its last word was that it sleeps: `presence.sleeping` with the reason `system_sleep`
(stream.md §5). `presence` is `sleeping` only while its connection lives, which ends about half a minute later, and
`offline` from then on; `asleep` stays until its next `hello` or `presence.awake` (D-837). It is absent after a shutdown
and after a stop of Lunafold there, since neither ends when somebody opens the lid; and for a server, a removed computer
and from an older router.

`gpu` is the setup of a server's graphics card (stream.md §7.6). The router checks each field by the pattern of the
schema. A wrong optional field is left out, and with a wrong or missing required one there is no `gpu`; a state that it
does not know is `unavailable`. `restart` stays only with the state `restart`. A report without `gpu` takes the last one
away. A page says "NVIDIA L4, ready", with "Other programs use it now." for the reason `in_use`, and for every other
state its `line`, as text from outside. "Restart now" stands there with the state `restart` where `can.restart` holds
(power.md §12.3), and sends `POST /v1/machines/{id}/restart`. With `off` it shows the command that sets the card up,
`npx lunafold add <address> --gpu`.

**How far a device is behind** (D-682). `DeviceSync` = `{ "reportedAt": int, "state": "in_sync"|"moving"|"waiting"|"paused"|
"error"|"folder_missing"|"behind"|"unknown", "up": int, "down": int, "spaceId"?, "oldestUpAt"?: int, "behindSince"?: int,
"lastSyncAt"?: int, "pausedUntil"?: int, "pausedReason"?, "errorCode"?, "waiting"?: SyncWaiting, "problems"?: [SyncProblem
with "spaceId"], "problemCount"?: int, "agentFiles"?: [{ "agent", "state", "up", "down", "errorCode"? }], "noRoom"?: {
"spaceBytes": int, "freeBytes": int } }`. The router
works it out from the device's newest report, its connection and the router's own positions, and stores nothing for it. It
is absent for a device that never reported and for a removed one. A reader takes a `state` that it does not know as
`unknown`.

- `in_sync` holds only when all of this does: the device is connected and has reported on this connection; the report has
  at least one folder; it is younger than `deviceReportStaleMs`,
  for a machine without a lease than `deviceStatusIdleIntervalMs` and `deviceReportStaleMs` together; the report has the
  `state` of every namespace and each is `idle`; the position in each of them is the router's newest; and nothing waits
  (`waiting`). The agents' own files count like the folders. A file that cannot sync at all is a warning beside it.
- Of a connected device the state is the first that fits: `folder_missing`, `paused`, `waiting` (a held delete), `error`,
  `waiting` (first copies wait and all else is level), `moving` (something goes up or comes down, or its position is not
  the newest), `in_sync`. A report that is too old, or that has no `state`, gives `unknown` where this would be `in_sync`.
- A device that is away, `sleeping` or `offline`, is `behind` when it lacks something or has something that the router
  lacks, else `unknown`: nobody knows what changed on its disk since. `pausedUntil`, `problems` and the rest of its last
  report stay beside that, as the last thing known.
- `up` is the last report's sum of `pendingUploads`, `down` that of `pendingDownloads` and what changed since that
  report. The router counts the changes of each namespace in one running number, which each commit writes with the
  namespace's position, and never reads the change log's items for it. A commit of the device itself does not count as
  something that it lacks. `down` is at least 1 while the position is not the newest.
- `behindSince` is when the first change that the device lacks was committed, absent when the change log no longer
  reaches back to it.
- `spaceId` is the folder that `folder_missing`, `paused`, `waiting` or `error` is about, the first in the order of the
  report; `errorCode` is the code of its `lastError`.
- `noRoom` has both numbers of a server that stopped before a first copy that is too large for its disk (whole-folder.md
  §3).
- `problems` has names of files and goes only to a web session and an admin token. A device token gets `problemCount`, and
  of the devices' `warnings` only each `code` and `deviceId`. Of a server's warning it also gets three of the `details`, and only in these forms:
  `reason` and `rule`, a word of at most 40 letters, digits and `_`, and `count`, a whole number (D-1602).
- **What a server has to say reaches the person on a computer.** `lunafold status`, `lunafold machines` and the icon (every
  `trayLookIntervalMs`) make lines from these, from `problemCount` and from the pending `guards` of that server, at most three for each server and
  then a number. The end of `lunafold run` does so from the guards alone, and looks for `runHeldLookMs` while the server still sends what the command wrote. They name only servers of the signed list, by the names there (trust.md §3), and every word is the computer's own: a hub that
  somebody took over can send a wrong number, and no text. While one of these lines says that changes of a server wait for the person's yes, `lunafold status` begins with
  `Connected. Everything else in ~/dev is in sync.` (D-1757).
- A report that gets too old is news as well: while a page is open the router looks when the next one does.
- A reader says "in sync" only for `in_sync`, and nothing at all for `unknown` and for a device without `fileSync`. With
  `problems`, with a warning about a file that cannot sync, or both, it says so of everything else.

The agents and the warnings of a device are checked like that too, since every page and every device reads them. An agent
needs a right `agent` and has the fields of AgentAuthStatus alone: a `kind` that the router does not know is `other`, a
wrong text or time is null, and of its `warnings` the codes of §3.2 stay; at most `deviceAgentsMax` agents stay. Its
`state` is one of agents.md §3.12, or the agent has none and counts as before; a `problem` that the router does not know
is `other`; `name` and the names in `modes` and `signIn` are cleaned and cut as a text of the hardware, and each list
keeps its first `deviceAgentModesMax` right entries; a `phoneModes` entry that is not in `modes` is left out. A warning
needs a code in the form of §3.2, also one that the router does not know. Its `details` hold texts, numbers, yes or no,
and lists and records of those; what goes deeper is left out. The warnings of a device have `deviceWarningsMaxBytes`
together: one that does not fit loses the lists and records of its details, and is left out where that is not enough.

A page hears of a report (`status.changed`) when something in it is news, not of each one. Free disk is none while it is
less than `diskFreeChangeBytes` or `diskFreeChangePercent` percent, whichever is more, away from the value that the
router shows, and the router goes on showing that one; a disk that gets full, or is full no longer, is always news. The
time of an agent's check is none either. At every report of any device the router also looks at what only time changes
in the status: that a device went silent, or is heard again (stream.md §3), and that the day's quota is almost used, is
used up, or began anew. That is news too. While a page is open and `free_plan_quota` stands, the router looks at 00:00 UTC
by itself. So on an open page `lastSeenAt` says something only of a device that is away: the web
app's status screen shows it only there. Files that come in are no news either, so that screen asks for the status again
when it opens.

| Route | Request | Response |
|---|---|---|
| `GET /v1/devices` | — | `{ "devices": [Device] }`, revoked devices included (`revokedAt` set) |
| `POST /v1/devices` | `{ "kind", "name" }` | `201 { "device": Device, "token": "lfd_…" }` (token shown once); `409 already_exists` for `kind: "machine"` while an unrevoked machine device exists (re-token it with `rotate-token` instead) |
| `PATCH /v1/devices/{id}` | `{ "name"? }` | `200 Device`; `409 already_exists {name}` when another device has this name, in upper or lower case (D-618): a command such as `lunafold values allow` goes by it |
| `DELETE /v1/devices/{id}` | — | `204`; tokens revoked (from then on they answer `401 unauthorized {reason: "revoked"}`), socket closed `4401`, its leases cleared (`lease.lost {device_revoked}` is not deliverable; the next grant fences it, and waits until the lease's time ran out, modes.md §5.6), its start key forgotten (power.md §8.2), a stop or start that runs for it ended without another order (power.md §11.1), its sealed copies and the yeses that name only it deleted (values.md §3.4), the codes for a new server that it made ended, and the add that it came with too (auth.md §3.1) |
| `POST /v1/devices/{id}/rotate-token` | — | `200 { "token" }`: a pending new token. The old token stays valid until the new one is first used, at most `tokenRotationOverlapMs`; a second rotation before that replaces the pending token. Callers: the device itself (the runner rotates its own token, auth.md §11), or an admin token for a machine device (setup's recovery, which then writes the Fly secret `LUNAFOLD_MACHINE_TOKEN`, auth.md §6); never a web session (SEC-3). Router adds status warning `security_event`. |
| `POST /v1/enrollment-codes` | `{ "kind": "machine", "name", "deviceId"? }`, where `deviceId` is the server that gets a new token (auth.md §3, D-615). For a new server (auth.md §3.1) `{ "kind": "machine", "for": "new", "via": "ssh", "name", "address", "wholeFolder"?: true }` from a computer (`wholeFolder`: the person's yes, whole-folder.md §1), or `{ "kind": "machine", "for": "new", "via": "line", "name"? }` from the web app | `201 { "code": "lfe_…", "expiresAt", "deviceId"? }`, where `deviceId` is the server that an admin's code is for; absent for a code that makes a new one. For a new server also `"addId"`, and for a line `"command"`: the whole line to paste (machine.md §6.6), shown this once. `422 invalid_request {field: "deviceId", reason}`: `required` without one while the router has several servers, `unknown` for an id that is no server that is there. For a new server `409 invalid_state`: `{state: "too_many", limit}` while the router has `machinesMax` servers, `{state: "other_provider"}` where a provider runs its machine, `{state: "no_line"}` for a line while §14.1's `connects` has no `line` |
| `POST /v1/devices/{id}/whole-folder` | none (from a computer, or with an admin token) | `204`, also when the yes is there: the person said yes to the whole folder on this server (whole-folder.md §1). A server that waited is asked to connect again (`1001`), and its `welcome` says the yes. `404 not_found` for an id that is no server that is there |
| `POST /v1/enroll` | `{ "code", "appVersion" (≤ 64 chars), "os": "darwin"\|"linux", "arch": "arm64"\|"amd64", "claim"?, "hostname"? }` (the last two: auth.md §3.1; a router from before ignores them) | `201 { "deploymentId", "device": Device, "token" }`; for a line `202 { "waiting": true, "word", "retryAfterMs", "expiresAt" }` until the owner has answered; a code that makes a new server, but for one of `device.copied`, while the router has `machinesMax` → `409 invalid_state {state: "too_many", limit}`, which leaves the code good, and one of §3.1 where a provider runs its machine `409 invalid_state {state: "other_provider"}`; a string that is not a valid code → `401 code_invalid`; a `code` that is not a string or another invalid field → `422 invalid_request`. An admin's code that was made for a server re-tokens that device and no other, or answers `401 code_invalid` when it was removed since. It revokes its other tokens, forgets its start key (power.md §8.2) and its last report (`hardware`, `diskFreeBytes`, `gpu`, its warnings) and closes its open connection with `4401`: the computer that enrolls takes its place, and the one that had it stops for good (modes.md §5.5). An admin's code that was made for none, a code for a new server and one of `device.copied` (auth.md §3, D-403) make another machine device and leave every other one as it is |
| `POST /v1/enroll/check` | `{ "code" }`, one for a new server | `204`: a server that came with it now would get in, or its word. Asking changes nothing. Else as at `POST /v1/enroll`: `401 code_invalid`, `409 invalid_state {state: "too_many", limit}`, `422 invalid_request` |
| `POST /v1/adds/{id}/answer` | `{ "yes": bool }` (web; a yes: step-up) | `204`; `409 invalid_state {state}` while no server asks; `409 already_resolved`; `410 expired` once the code has ended; a yes while the router has `machinesMax` servers → `409 invalid_state {state: "too_many", limit}`, and the server goes on asking; `404 not_found` |
| `POST /v1/adds/{id}/stopped` | — (the computer that adds the server) | `204`: the add is `stopped` until its server asks again, or leaves the list when another computer was quicker with that server (auth.md §3.1); `404 not_found`, also for an add of another computer |
| `DELETE /v1/adds/{id}` | — | `204`: the add leaves the list and its code ends; a server that was let in stays among the devices; `404 not_found` |
| `POST /v1/join-doors` | `{}` (web with step-up; auth.md §4.7) | `201 { "code": "ABCD-EFGH", "command": "npx lunafold join <host>/ABCD-EFGH", "expiresAt" }`; an open door before it ends; `409 invalid_state {state: "no_passkey"}` |
| `POST /v1/join-requests` | `{ "name", "os", "arch", "appVersion", "claimSha256", "numberSha256", "sealKey"?: string, "roomBytes"?: int }` and one of `"door"` and `"accountProof"`; `name` in letters, digits, `-` and `_`; `os` `windows` too, which a router from before D-863 refuses (`422 invalid_request {field: "os"}`) | `201 { "requestId": "jrq_…", "host", "expiresAt" }`, again for the same body while the request asks; `401 code_invalid` for every door and proof that is not good; then `429 rate_limited` while `joinRequestsOpenMax` are open, `409 invalid_state` with `{state: "no_passkey"}` or `{state: "disk_too_small"}` |
| `GET /v1/join-requests/{id}` | — (no credential: the id) | `200 { "state": "asks"\|"approved"\|"denied"\|"ended", "expiresAt", "yes"?, "passkeys"? }`, the last two while `approved`, which it stays until the first `hello` of the device: `yes` = `{ "statement", "clientDataJSON", "authenticatorData", "signature" }`, `passkeys` = `[{ "passkeyId", "publicKey" }]` as in `OwnerProof`; `404 not_found` |
| `POST /v1/join-requests/{id}/again` | `{ "claim", "claimSha256", "numberSha256" }`: the claim before, the hashes of the new number | `200` as for a new request, again for the same body while it asks; `401 code_invalid` for another claim; `409 invalid_state {state}` while the number that it has still counts (`asks`), and when the right number was typed (`approved`), the owner said no (`denied`) or the device is made (`joined`); `410 expired` when the numbers are used up or it is too late; `429 rate_limited` as for a new request, when its time was over |
| `POST /v1/join-requests/{id}/device` | `{ "claim", "oldTokenSha256"? }`, the second of a device token that this computer still has from before | `201 { "deploymentId", "device": Device, "token": "lfd_…", "space": Space, "place": string\|null, "plan": "free"\|"paid", "madeOn": string, "madeAt": int }`, again for the same claim until the first `hello`; `401 code_invalid`; `409 invalid_state` with `{state: "asks"}`, `{state: "denied"}` or `{state: "wrong_number"}`; `410 expired` |
| `POST /v1/join-requests/{id}/withdraw` | `{ "claim" }`: the computer stops before it is in | `204`; `401 code_invalid`; `409 invalid_state {state: "joined"}` once the device is made |
| `POST /v1/join-requests/{id}/yes/options` | `{ "number": "482", "ownerKey"?: string }` (web) | `200` as `/v1/auth/login/options`, with `statement`, which is of version 2 when the request has a `sealKey` (auth.md §4.7); `409 invalid_state {state}` unless it asks; `410 expired`; `404 not_found` |
| `POST /v1/join-requests/{id}/yes` | `{ "ceremonyId", "response": AuthenticationResponseJSON }` (web) | `200 JoinRequest` (`approved`); errors as `/v1/auth/login/verify`, and those of its options; `409 invalid_state {state: "asks"}`, and not `401`, when the question is over or the computer shows a new number since |
| `POST /v1/join-requests/{id}/deny` | `{}` (web; no step-up) | `204`; `409 already_resolved` once the device is made; `404 not_found` |

On a computer, `lunafold machines [--json]` (A3, D-613) lists them with the laptop's device token, from `GET /v1/status`
and `GET /v1/sessions`. One line for each device that is not removed (without a server set up, not for a machine that
never connected), the main computer first, then the other computers by name, then the machines by age: its name, its
state in the web app's words (`Online`, `Starting`, `Stopping`, `Off`, `Asleep`, `Offline`, `Did not start`), its CPUs,
its memory, its graphics card by its short name (stream.md §7.6) or else `Xcode`, with one word where its setup is not
`ready` (`setting up`, `restarting`, `needs a restart`, `not usable`, `off`), its free disk, how many sessions run or
ask there, one that moves when its reply ends (`moveAtTurnEnd`) included, and `this computer`. What is not known is a
gap, and so is no session. Memory has the size it is sold with, as in the web app: 62.7 GB are `64 GB`. Of several
graphics cards the one with the most memory is named, with the number of its like, which have the same name and memory:
`2 × H100`. A terminal that is too narrow loses the free disk first, then the CPUs, then `this computer`, and then the
ends of long names. `--json` prints `{ "machines": [ { "deviceId", "name", "kind", "state":
"online"|"starting"|"stopping"|"off"|"asleep"|"offline"|"failed", "thisComputer": bool, "sessions": int, "hardware"?:
Hardware, "diskFreeBytes"?: int, "gpu"?: GpuReport } ] }` in the same order.

### 12.1 Agents (D-734, D-736)

What a device does with an added agent, and what it says about it, is in agents.md §3.12. Without sessions of our own all
of these routes are refused (§2.1).

| Route | Request | Response |
|---|---|---|
| `POST /v1/agents` | `{ "kind" }` (web; step-up) | `200 { "agents": [kind] }`, the list with it. Every connected device gets `settings.changed`. For a kind that is in the list already nothing in it changes, but the devices hear of it again: one whose install failed tries again at once. `422 invalid_request {field: "kind", reason: "unknown"}` for one that cannot be added; `413 too_large {limitName: "addedAgentsMax"}` |
| `DELETE /v1/agents/{kind}` | — (web; step-up) | `200 { "agents": [kind] }`, also when it was not in it. `409 invalid_state {state: "in_use", sessions: [sessionId]}` while a reply of one of its sessions runs or a change to it does. Its sessions stay and can be read; a prompt to one is `409 agent_not_available {reason: "not_added"}` |
| `POST /v1/devices/{id}/agents/{kind}/sign-in` | `{ "methodId" }`, one of the device's `signIn` (web; step-up) | `202 { "opensOn": deviceId }`: the computer on which the sign-in opens. For a server that is the computer that added it (`addedBy`), and no other one: only that one knows how to reach it. For a server without `addedBy`, which `init` set up, it is the main computer (D-982). `409 laptop_not_present` when that computer is away, or the server came by a line; `409 machine_unavailable` while the server itself is not there; `409 invalid_state {state: "no_window", deviceId}` when that computer says within `agentSignInOpenWaitMs` that it opened nothing: it has no screen, or does not know the server; `409 agent_not_available` when the agent is not set up there; `422 invalid_request {field: "methodId", reason: "unknown"}`; `404 not_found` |
| `POST /v1/devices/{id}/agents/{kind}/sign-in/cancel` | `{}` (web) | `204`, also when no sign-in runs |

**Which kinds can be added:** those of a profile that is switched on (`shown`, agent-profiles.md §1), but `claude`, which
is always there, and those of `agent-list.json` that have a system in `systems`. The router has that list from its own
release. A device from an older release that does not know a kind says `unsupported` with `outdated`.

A step-up here is one within `stepUpMaxAgeMs` (auth.md §4.4): an added agent is a program that runs on every machine of
the owner.

### 12.2 A start on another device

With signed commands the request is `{signed, ask}` and the answer `{answer}`, a stop has the same form, and only a computer sends
either: jobs.md §15.1 and §15.5. Without a list of machines:

`PUT /v1/devices/{deviceId}/jobs/{jobId}` (`JobStartRequest`), with the token of a computer → `200 JobStartResult`. What it
does, and what the answer means, is in jobs.md §13. `deviceId` is the target, `jobId` the id that the caller made. The router
checks in this order and asks the target once, for at most `runAskMs`:

| What | Error |
|---|---|
| the day is used up | `503 platform_quota_exceeded`, as every request that writes (§3.3) |
| the shape and the lengths; `results` has 1 to `runResultsMax` paths, each one once. A `git` that breaks its rule is left out, and so is a name in `databases` that is no path | `422 invalid_request {field}` |
| the target is the caller | `422 invalid_request {field: "deviceId", reason: "itself"}` |
| no such device of the owner, or a removed one; the target does not have the space | `404 not_found`; `409 invalid_state {state: "no_space"}` |
| a server that has not the yes to the whole folder (whole-folder.md §2) | `409 machine_unavailable {deviceId, reason: "waits_for_yes", address?}` |
| a server that is off, that stops, or that is not connected | `409 machine_unavailable {deviceId, reason: "off"\|"stopping"\|"offline", since?}` |
| a computer that sleeps, or that is not connected | `409 machine_unavailable {deviceId, reason: "asleep"\|"offline", since?}` |
| the folder is at or below one that is kept on one computer (keep-here.md §5) | `423 locked {path, lock}` |
| the target has no `job_start` | `501 not_supported {capability: "job_start", reason}`: `windows` when the computer's `os` is `windows`, else `update` |
| no answer in time, the connection ended, or the target answered with an `error` | `503 unavailable` |

- **A `200` is always the target's own word**, a refusal too (`state: "refused"`). The router never makes one.
- **What the router refuses before it asks has `asked: false` in its `details`:** every row of the table but the last. Then it
  is certain that nothing was started. An error without it says nothing of that, also `platform_quota_exceeded`: Cloudflare can
  end the router while it waits for the target.
- Before it asks, the router writes the row of `data_start` (data-moves.md §4.1). `from` is the caller, with `agent` of the
  request. `trust` is added for a server.
- The same `jobId` again is asked again: the target knows whether it has it. The router keeps no list of starts, and
  `command` and `git` stand in none of its tables, logs, events and error texts.
- The other routes of a job (`GET /v1/jobs`, its output, its stop) are in jobs.md §12.

## 13. Machine

`MachineStatus` = `{ "provider": "fly"|"own"|"local"|"none", "state": MachineState (modes.md §8), "size": SizeOption|null,
"region": string|null, "deviceId": string|null, "image": string|null, "claudeCodeVersion": string|null, "startedAt":
int|null, "lastError": ErrorBody|null, "retry": { "attempt": int, "nextAt": int }|null, "alwaysOn": bool,
"settingUp"?: true, "power"?: MachinePower }`. `settingUp` is there only while the state is `starting` because the
connected runner is still setting up (modes.md §8, D-133). `SizeOption`: machine.md §2. `power` is an own machine's Stop
and Start: what it does now, what works, what waits, which programs of an agent run there, and why the last order did
not end as asked (power.md §14). It is absent before the machine's first report, so from a machine without the
capability `power`: such a machine is `alwaysOn`. `state` and `alwaysOn` follow it, for a page that does not know it. The
router keeps nothing about a machine in it that a reader could take for a yes: a page shows it, and asks with it.

| Route | Request | Response |
|---|---|---|
| `GET /v1/machine` | — | `MachineStatus`; with several own machines the one that `machine` of §14.1 is |
| `GET /v1/machine/sizes` | — | `{ "sizes": [SizeOption], "current": string }` |
| `POST /v1/machine/start` | `{}` | `202 MachineStatus`; `409 machine_always_on`, `409 machine_not_configured`; for an own machine as `POST /v1/machines/{id}/start`, and `409 invalid_state {state: "several"}` while there are more (power.md §14) |
| `POST /v1/machine/stop` | `{ "force"?: bool }` | `202 MachineStatus` (drains first; its sessions wait there until a person starts it or moves them, modes.md §8); `409 machine_busy` when turns run and not `force`; for an own machine as `POST /v1/machines/{id}/stop`, where `force` counts as `now` and `endPrograms`, and `409 invalid_state {state: "several"}` while there are more |
| `POST /v1/machines/{id}/stop`, `/start`, `/restart`, `/start-key` | power.md §14 | `202 MachineStatus` and the refusals of power.md §14; `404 not_found` for an id that is no own machine that is there |
| `POST /v1/machine/resize` | `{ "size": string, "force"?: bool }` | `202 MachineStatus`; `409 machine_busy`; `422 invalid_request` (unknown or unavailable size); `501 not_supported` (own machine) |

On a computer, `lunafold stop <server> [--now] [--yes]` and `lunafold start [name]` (A3, D-761) stop and start an own
machine with the laptop's device token, so without an approval in a browser: this computer adopted the server with the
owner's own sign-in at its provider. Without a name `start` takes the only server. `stop` takes none then and changes
nothing (exit 2): `lunafold stop` with a job's id ends a command, and whoever forgets the id would turn the server off. It
says how to name a server and, while a command runs, how to end that one (jobs.md §14.6). Each follows what happens in one
line until its end, and Ctrl-C ends the line, not the order. They ask only what a page asks before a stop (power.md §14),
and once whose server it is, where only the owner knows (power.md §13). `--now` cuts the replies; `--yes` agrees to the
end of programs and of what is on local disks, never to the loss of files that could not be saved. Without a terminal
nothing is answered for the owner. Exit 0: it is off, or on; 1: it is not, and one line says why.

The laptop CLI has what the page's server card shows (A3). `lunafold machine [status] [--json]` and
`lunafold machine size [--json]` (every size with CPUs, memory, the router's prices, which include the region factor,
and why a size is unavailable) read with the laptop's device token. `lunafold machine start`, `stop [--yes]` and
`size small|medium|large [--yes]` are owner actions: each gets an admin token through the device-authorization flow
(auth.md §4.1), held in memory for that one command. Like the page, the CLI asks before it repeats a stop or a resize
with `force` after `409 machine_busy`; `--yes` answers yes, and without a terminal it forces only with `--yes`. It asks
for no approval when the device-token reads settle the command: no machine, an always-on machine (start, stop), the
machine already in that state or size, a size the list marks unavailable, or an empty size list (own and local
machines, whose resize the router refuses: `501 not_supported` for an own machine, `422 invalid_request` for a local
one).

Setup, which cannot wait for turns during an update, sends `stop` without `force` and on `409 machine_busy` stops the
Fly machine through the provider; the runner's SIGTERM handling turns running turns into continuations (machine.md
§1.5).

### 13.1 Ports and forwards

What a machine's programs listen on, and the ports the owner opened on a laptop (stream.md §7.8, §12).

| Route | Request | Response |
|---|---|---|
| `GET /v1/ports` | none | `PortsStatus` |
| `POST /v1/forwards` | `{ "port": 1–65535, "machineId"?, "deviceId"? }` | `201 Forward`, or `200` with the one that exists for the same laptop, machine and port; `403 forbidden` (a laptop that names another `deviceId`), `404 not_found` (unknown or revoked device), `403 step_up_required` (the web page), `409 machine_not_configured`, `409 laptop_not_present`, `413 too_large` (`forwardsMax`), `422 invalid_request {field: "port"}`, `501 not_supported {capability: "ports"\|"forwards"}` (the machine or the laptop runs a version without it, or the laptop is a Windows PC) |
| `DELETE /v1/forwards/{id}` | none | `204`; `404 not_found`; `403 forbidden` for another laptop's |

- **Which devices**: `machineId` absent is the deployment's machine. A laptop opens forwards for itself only. From the
  web page `deviceId` names the laptop that listens; absent, it is the primary laptop when that is present, else the
  present one seen last, of those with capability `forwards`. The page then opens `http://localhost:<localPort>` in the
  browser of that laptop once the forward is `open`.
- A forward to a port that nothing listens on yet is stored too: it is `waiting`, and opens when a program listens. While
  forwarding is paused (stream.md §12.5) the routes work as ever; `pausedUntil` says when the port answers.
- **Right** (D-529): a laptop needs nothing more for its own forwards, the web page a step-up (auth.md §4.4). An agent on
  the machine decides what listens there, and programs of a computer call fixed ports of `localhost` by themselves and
  trust what answers: a page that somebody else took over must not put a program of the machine in their way. Closing one
  needs none.
- Older versions: a router without these routes answers `404 not_found`; the CLI then says that the hub needs an update.

`lunafold ports [--json]` prints each machine with its listening ports, their program and folder, and beside each one the
address on this laptop or the command that opens it. Ports of programs outside the linked folder, of databases, and from
`portSystemFirst` on, which the system gives out, come in one line at the end, unless they are open on this laptop.
`lunafold ports open <port>` prints the address, and says so when it is another port than the machine's, when nothing
listens there yet, and until when forwarding is paused. A port that waits and is taken on this laptop now gets no address
yet, only the words that `lunafold ports` shows it then. `lunafold ports close <port>` ends it. They go through the daemon
(config.md §3), whose list and listeners they are.

### 13.2 Jobs

The commands that Lunafold keeps on the owner's devices (jobs.md §10, §12). A machine sees and reaches only jobs of the
sessions that it holds, and never one without a session.

| Route | Request | Response |
|---|---|---|
| `GET /v1/jobs?sessionId=&deviceId=` | none | `JobsResponse`, in the order of jobs.md §12; with a filter only those. With `ETag`; `If-None-Match` with it → `304` while nothing is new (jobs.md §12) |
| `GET /v1/devices/{deviceId}/jobs/{jobId}/output` | exactly one of `tail` (1 to `jobReadMaxBytes`), `from` (a byte), `find` (1 to `jobFindMaxChars` characters); `waitMs` (at most `jobRemoteWaitMs`) | `JobOutputResponse`, `Cache-Control: no-store`; `403 forbidden`, `404 not_found` (no such job; for a computer the device's own word, jobs.md §12), `422 invalid_request {field: "tail", reason: "one_of_tail_from_find"}`, `429 rate_limited {retryAfterMs}`, `501 not_supported` (the device keeps no jobs), `503 unavailable` (it did not answer, and no end is kept) |
| `POST /v1/devices/{deviceId}/jobs/{jobId}/stop` | none | `JobStopResponse`, once the job has ended or its time is over: then `endedAt` is null; `403 forbidden`, `404 not_found`, `501 not_supported`, `503 unavailable` (nothing was stopped, or the answer was lost: the next list says which) |

## 14. Settings, mode, status, health

- `GET /v1/settings` → `Settings` (config.md §6). `PATCH /v1/settings` (partial) → `Settings`; invalid values →
  `422 invalid_request {field}`; `mode`, `machineSize` and `agents` (§12.1) are not patchable here.
- A PATCH that lowers `historyRetentionDays` while a space holds history older than the new value changes nothing and
  answers `422 invalid_request` with `details` `{ "field": "historyRetentionDays", "reason": "confirmation_required",
  "from", "to", "cutoffAt", "versions", "deletedPaths", "oldestAt" }`, until it is sent again as
  `PATCH /v1/settings?confirmHistoryRetentionDays=<to>` (config.md §6, D-334).
- A PATCH of `newSessionModes` alone raises no `security_event` and needs no step-up for a mode in which the agent asks
  first (`ASK_FIRST_AGENT_MODES`, and the modes of an added agent in which it asks him, auth.md §4.4) or while the
  owner's yes covers the agent; any other mode needs one within `stepUpApproveMaxAgeMs` (D-377): the owner's later
  sessions start in it, also after the page that set it is signed out. A mode of `NEVER_REMOTE_SESSION_MODES` that no
  yes of the owner covers there answers `422 {field: "newSessionModes", reason: "not_allowed"}`.
- A PATCH of `olderWork` alone needs no step-up and raises no `security_event` (D-809): it costs nothing, deletes nothing
  and sends nothing anywhere. With any other field beside it the rules of that field hold.
- `GET /v1/mode` → `{ "mode", "changedAt" }`. `PUT /v1/mode` `{ "mode": "auto"|"laptop"|"cloud" }` → `{ "mode",
  "changedAt" }`. It moves no session: the owner picks the device of each (`deviceId` in §10.3, `run-on` in §10.7). The
  mode is only where a new session starts that names none; `auto` is stored and answered as `laptop` (modes.md §1).
  Without sessions of our own the `PUT` is refused (§2.1).

### 14.1 DeploymentStatus

`GET /v1/status` → `{ "deploymentId", "routerVersion", "protocol": 1, "serverTime", "mode", "settings": Settings,
"caps": Caps (config.md §8), "devices": [Device], "machine": MachineStatus,
"machines"?: [MachineStatus], "spaces": [Space], "sync": { "namespaces":
[ { "namespace", "headSeq", "trackedFiles", "totalBytes" } ] }, "guards": [GuardConfirmation] (pending),
"sessions": { "total", "running", "awaitingPermission", "paused", "error" }, "warnings": [Warning], "ownerYes"?: { "at":
int, "modes": { <agent kind>: [mode id] }, "refusedBy"?: [deviceId] }, "passkeys"?: { "newest": { "name", "createdAt" } |
null }, "connects"?: [string], "adds"?: [ServerAdd], "joins"?: [JoinRequest], "ports"?: PortsStatus (§13.1; absent from
an older router), "agentSessions"?: true, "awake"?: [string], "list"?: int, "jobs"?: [JobView], "folder"?: { "projects": int, "bytes": int } }`. Pushed to viewers as `status.changed`.
`ownerYes` is there while the owner's yes stands (auth.md §4.5); `refusedBy` names the devices that answered
`mode_not_allowed` to one of its modes since it was given and took none after: there the two modes are not on.

`machines` has one `MachineStatus` for each own machine that is not removed, in the order in which they came in, each
with its `deviceId`, its own state, `settingUp` and `power` (D-614). Absent while there is none, and where a provider
runs the machine (`fly`, `local`). `machine` stays: it is the oldest of them that has said `hello`, or the oldest of all
when none has. So a reader finds a machine by its `deviceId`, takes `machines` where it is there, and `machine` where it
is not. A machine that has not said `hello` yet is `offline`.

`folder` is what a server gets with the person's yes (whole-folder.md §1): the number of projects, and the bytes of all
files, both without the private projects. Absent: a router from before, which knows no such yes.

The token of a machine device gets neither `machines` nor `adds`: a machine needs to know nothing about the other ones,
and an add holds an address for SSH and the word that the owner compares.

`passkeys` says whether somebody can sign in with a passkey: `newest` is null while there is none, else the name and the
time of the one made last (auth.md §3, D-643). Absent: a router from before, which says nothing about it. The name is
text from the page that made the passkey. A passkey that is made, renamed or deleted pushes no `status.changed` of its
own: the web app lists its passkeys with `GET /v1/passkeys`.

`agentSessions` is `true` while the router runs sessions of our own (`LUNAFOLD_SESSIONS=on`, config.md §3) and absent
otherwise, never `false`. Absent means off, also from a router older than D-1081. It says nothing about the counts in
`sessions`, which are there in both cases. A page reads this field alone, and no route changes it. While it is absent the
router refuses what §2.1 names. Until the first answer a page shows the side that it showed last, and turns in place when
an answer says the other (D-1061).

`awake` names what is awake of the features that sleep in this version (launch.md §1), in that order. It is there only in
a test, never empty, and never names `sessions`. A page shows a door of such a feature only while it is named here.

`list` is the number of the newest signed list of machines (trust.md §3), absent while the hub has none. With it auth.md §13
counts: the page shows, and has no button for what is said on a computer.

`jobs` is what waits or runs on the devices, and what ended lately, ordered as in `GET /v1/jobs` (jobs.md §10): enough for
a page to show it, without a request of its own. Absent when there is none. A machine gets here too only those of the
sessions that it holds (§13.2).

`"storage": StorageStatus` (optional; absent from a router older than D-505, which has a bucket) says where the contents
of files are: `{ "kind": "do"|"r2"|"s3", "usedBytes", "own"?: true, "move"?: { "copiedBytes", "totalBytes" },
"waiting"?: StorageWaiting, "full"?: true, "historyFrom"?: int, "wrongDeploy"?: true }`. `usedBytes` is what §3.3 counts
against `storageBudgetBytes`.

- `kind` is where the files are by the record of state.md §2.4, also when the deploy names another storage: `do` while
  the record says `own`, else the kind of the bucket that they went to. So setup can tell where the files of a router
  are after its record was lost or an older version was put back (config.md §4).
- `own` is there when a deployment with a bucket has a storage of its own beside it.
- `wrongDeploy`: the deploy that runs does not fit that record, as after an older one was put back, so contents answer
  `503 unavailable` (state.md §2.4). Only another deploy ends it, and setup makes one when it reads this (config.md §4).
- `waiting` = SyncWaiting (stream.md §7.6) and `deviceId`: what waits on the device on which most of it waits, by
  `bytes`. It is that device's last word, also while it sleeps, and never a sum over devices: two of them can have the
  same folder. All namespaces of one device count together, and `room` stands before `day`. It goes when that device
  has nothing left that waits, or is removed. Its `names` and `more` are only for whom `problems` are (§12): the
  owner's page and an admin token, no device.
- `full`: the router refuses every upload of a device for its room now, also one that cannot wait (§3.3). So the newest
  work stays where it was made.
- `historyFrom`: earlier versions of files that were replaced before this time gave way (state.md §7.2).
- `move` is there while a deployment's own storage is copied to its bucket (state.md §2.4) and goes when the bucket has
  everything; `totalBytes` is its size when the move began, so `copiedBytes` can end a little below it. When the bucket
  refuses later and the own storage takes what comes, there is no `move`: `cleanup_failing` says it, with the part `gc`
  or `move`.

What a person can connect next (all are absent from a router older than D-633):

- `connects` says what the router takes on now: `computer` while it has a passkey, which lets a new computer in (auth.md
  §4.7); `server` while it has fewer than `machinesMax` servers (one that was let in and never said `hello` counts as in
  auth.md §3.1), and beside it `line` while it can offer the line to paste, which needs `LUNAFOLD_INSTALL_SHA256` and
  `LUNAFOLD_MACHINE_IMAGE` (config.md §4) and a release version. A router whose machine a provider runs (`fly`, `local`)
  takes no server. With a list of machines `computer` and `line` are never there (auth.md §13). An empty list: nothing. No list: a router from before. A reader skips a word that it does not know.
- `adds`, the newest first, are the new servers that are not there yet: `ServerAdd` = `{ "addId", "via":
  "ssh"|"line", "state": "waiting"|"asks"|"stopped", "name": string|null, "address"?, "by"?: deviceId, "deviceId"?,
  "word"?, "createdAt", "expiresAt" }` (auth.md §3.1). `deviceId` is the server itself among the devices, from when it was
  let in until its first `hello`.
- `joins`, the newest first, are the computers that ask to join: `JoinRequest` = `{ "requestId": "jrq_…", "via":
  "account"|"line", "state": "asks"|"approved"|"joined"|"wrong_number", "name", "os", "arch", "wrongNumbers"?: int,
  "lineUsedTwice"?: true, "values"?: true, "deviceId"?, "createdAt", "expiresAt" }` (auth.md §4.7). Absent when there is none.

### 14.2 Health

`GET /v1/health` → `200 { "ok": true }` without credentials, `200 { "ok": true, "version", "durableObject": "ok" }` (`version`
= `routerVersion`, the release semver built into the bundle, config.md §4) with
a valid device, admin or web credential; `503` with the error body when the DO is unreachable. No other details.

## 15. Auth routes (semantics in auth.md)

| Route | Request | Response |
|---|---|---|
| `POST /v1/bootstrap` | `{ "laptop": { "name", "appVersion", "os", "arch" }, "space": { "name", "caseInsensitive": bool }, "machine": { "provider": "fly"\|"own"\|"none", "name" }, "recover"?: bool, "passkeys"?: "none"\|"delete" }`; with `recover: true` only `laptop` is required (`space` and `machine` are ignored), and `passkeys` (read only then) says what the recovery does with those that exist: `none`: it goes through only while there is none, else `409 invalid_state {state: "passkey_exists"}` and nothing changed; `delete`: they go with it, and so does all that waits to run (auth.md §6); absent: they stay | `201 { "deploymentId", "laptop": { "device", "token" }, "admin": { "token" }, "machine": { "device", "token" } \| { "enrollmentCode", "expiresAt" } \| null, "space": Space }`; on recovery `machine` is null and `space` is the existing first space; `409 already_bootstrapped`; auth.md §6. `machine.provider` only selects what is minted (fly: a machine device and token; own: an enrollment code; none: nothing); the router's provider is `LUNAFOLD_MACHINE_PROVIDER` (config.md §4), which setup sets to the same value |
| `POST /v1/setup-codes` | `{}` | `201 { "code": "lfs_…", "url": "https://<host>/setup#code=lfs_…", "expiresAt" }` |
| `POST /v1/admin/rotate-token` (SHOULD) | `{}` | `200 { "token": "lfa_…" }`; the calling admin token is revoked at once; the new one keeps its `expiresAt` (auth.md §4) |
| `POST /v1/auth/register/options` | `{ "setupCode"? }` (or a web session) | `200 { "ceremonyId", "optionsJSON": PublicKeyCredentialCreationOptionsJSON }` |
| `POST /v1/auth/register/verify` | `{ "ceremonyId", "response": RegistrationResponseJSON, "name"?: string }` | `201 { "passkey": Passkey, "webSession": WebSession }` + `Set-Cookie`; registered from a signed-in session: that session, no new cookie |
| `POST /v1/admin-token-requests` | `AdminTokenRequestCreateRequest { "purpose": string (1–80) }` (laptop device token) | `201 AdminTokenRequest { "requestId": "atr_…", "userCode": "ABCD-EFGH", "verifyUrl": "https://<host>/approve#atr_…", "state": "pending", "expiresAt" }`; open requests per device ≤ 3 (`429 rate_limited`) |
| `GET /v1/admin-token-requests/{id}` | — (the requesting device; or a web session, SHOULD) | `200 AdminTokenRequest`; for the requesting device, once `approved`, the first read carries `token` (`lfa_…`) and `tokenExpiresAt` (`adminTokenTtlMs`) and moves the request to `delivered`; later reads never show the token. A web read (the approve screen shows purpose, device and expiry) never carries `userCode` or the token and never delivers; another device → `404 not_found` |
| `POST /v1/admin-token-requests/{id}/approve` | `AdminTokenRequestApproveRequest { "userCode" }` (web session with fresh step-up) | `200 AdminTokenRequest` (no token, no `userCode`); wrong code → `401 code_invalid` (counts towards `codeFailuresMax`); `410 expired` after `setupCodeTtlMs` |
| `POST /v1/admin-token-requests/{id}/deny` | `{}` (web session; no step-up: denying grants nothing) | `200 AdminTokenRequest` (`denied`; no `userCode`) |
| `POST /v1/auth/login/options` | `LoginOptionsRequest { "stepUp"?: true, "ownerYes"?: true, "ownerKey"?: string, "openOwnerKey"?: true }` | `200 { "ceremonyId", "optionsJSON": PublicKeyCredentialRequestOptionsJSON, "statement"?: string, "ownerKey"?: OwnerKeyAsk }`; with `stepUp` the caller must already have a web session and verification sets its `stepUpAt` (auth.md §4.4) instead of creating a new session; with `ownerYes`, only beside `stepUp` (else `422 {field: "ownerYes"}`), `statement` is what the passkey signs and verification records the owner's yes too (auth.md §4.5); `ownerKey` (a public key that the page made) and `openOwnerKey` count only beside `stepUp`, and never both (else `422`): values.md §11. While `ownerKeysMax` is 0 the router ignores them and answers no `ownerKey` |
| `POST /v1/auth/login/verify` | `{ "ceremonyId", "response": AuthenticationResponseJSON, "ownerKey"?: { "wrapped" } }`; `clientExtensionResults` is always `{}`: what `prf` gave never leaves the page (values.md §11.2) | `200 { "webSession": WebSession }` + `Set-Cookie` |
| `DELETE /v1/owner-yes` | no body (web or admin; no step-up, since it grants nothing) | `204`, also when none stands; the owner's yes ends on every device (auth.md §4.5) |
| `POST /v1/auth/logout` | `{}` | `204` + cookie cleared, with `Clear-Site-Data: "cache"` (auth.md §5) |
| `GET /v1/auth/me` | — | `200 { "webSession": WebSession, "passkeyId" }` |
| `GET /v1/passkeys` | — | `{ "passkeys": [Passkey] }` |
| `PATCH /v1/passkeys/{id}` | `{ "name" }` | `200 Passkey` |
| `DELETE /v1/passkeys/{id}?force=0\|1` | — (web with step-up, or the admin token minted by a recovery, auth.md §6) | `204`; the last passkey needs `force=1` (`409 invalid_state`); any other admin token → `403 forbidden` |
| `GET /v1/web-sessions`, `DELETE /v1/web-sessions/{id}` | — | `{ "webSessions": [WebSession] }` / `204` |
| `GET /v1/app-passwords` | — | `{ "appPasswords": [AppPassword] }` |
| `POST /v1/app-passwords` | `{ "name": string (1–64), "spaces": [spaceId] \| null, "readOnly"?: bool }` | `201 { "appPassword": AppPassword, "password": "lfp-…" }` (shown once) |
| `DELETE /v1/app-passwords/{id}` | — | `204` |

`Passkey`, `WebSession`, `AppPassword` shapes: auth.md §2, §5, §7.

## 16. Schema names

Every JSON body in this file is a def in `contracts/schema/files-api.json` unless another file is named (`state.json`,
`stream.json`, `config.json`, `auth.json`, `power.json`, `push.json`, `jobs.json`; `$id` base `https://schema.lunafold.invalid/v1/`, D-65). TypeScript
(`contracts/ts/src/index.ts`) and Go (`app/internal/contract`) use the same names (Go spells initialisms `ID`, `URL`).
The bodies of `/v1/data…` are defs in `data-moves.json`: `DataView`, `DataOnly`, `DataForgetRequest`, and `DataBringRequest` with a `DataLine`
as the answer. The bodies of `/v1/values…` are defs in `values.json` (values.md §4.3) and types in `contracts/ts/src/values.ts`.
Error bodies are `common.json` `ErrorResponse`; `{}` bodies are `common.json` `EmptyObject`; routes that answer only
`204` or bytes are not listed.

| Route | Request | Response |
|---|---|---|
| `GET /v1/health` | — | `HealthResponse` |
| `GET /v1/status` | — | `DeploymentStatus` |
| `GET`, `PATCH /v1/settings` | `config.json` `SettingsPatch` | `config.json` `Settings` |
| `GET`, `PUT /v1/mode` | `SetModeRequest` | `ModeResponse` |
| `POST /v1/blobs/missing` | `BlobsMissingRequest` | `BlobsMissingResponse` |
| `PUT /v1/blobs/{sha256}` | bytes | `BlobPutResponse` |
| `POST /v1/blobs/batch` | `BlobBatchManifest` (the JSON manifest inside the body) | `BlobBatchResponse` |
| `GET /v1/spaces` | — | `SpacesResponse` |
| `POST /v1/spaces`, `PATCH /v1/spaces/{spaceId}` | `CreateSpaceRequest`, `UpdateSpaceRequest` | `Space` |
| `GET /v1/projects` | — | `ProjectsResponse` |
| `PATCH /v1/projects/{projectId}` | `UpdateProjectRequest` | `Project` |
| `PUT`, `DELETE /v1/ns/{ns}/keep/{id}` | `KeepRequest` | `KeepResponse` |
| `POST /v1/projects/{projectId}/keep` | `KeepProjectRequest` | `KeepAnswer` |
| `GET /v1/ns/{ns}/index` | — | `IndexPage` |
| `GET /v1/ns/{ns}/entries` | — | `EntriesPage` |
| `GET /v1/ns/{ns}/entry` | — | `state.json` `Entry` |
| `POST /v1/ns/{ns}/commit` | `state.json` `CommitRequest` | `state.json` `CommitResult` |
| `GET /v1/ns/{ns}/changes` | — | `state.json` `ChangesPage` |
| `GET /v1/ns/{ns}/history` | — | `state.json` `HistoryPage` |
| `POST /v1/ns/{ns}/restore` | `state.json` `RestoreRequest` | `state.json` `CommitResult` |
| `GET /v1/ns/{ns}/deleted` | — | `state.json` `DeletedPage` |
| `GET /v1/ns/{ns}/locks` | — | `LocksResponse` |
| `POST /v1/ns/{ns}/locks`, `POST /v1/ns/{ns}/locks/{lockId}/refresh` | `CreateLockRequest`, `RefreshLockRequest` | `state.json` `Lock` |
| `GET /v1/ns/{ns}/conflicts` | — | `ConflictsPage` |
| `GET /v1/guards` | — | `GuardsResponse` |
| `POST /v1/guards/{id}/confirm`, `/reject` | `{}` | `GuardConfirmResponse`, `GuardRejectResponse` |
| `GET /v1/sessions` | — | `SessionsPage` |
| `GET /v1/sessions/{id}` | — | `stream.json` `SessionDetail` |
| `PATCH /v1/sessions/{id}` | `UpdateSessionRequest` | `stream.json` `SessionSummary` |
| `POST /v1/sessions`; `GET`, `DELETE /v1/session-requests/{requestId}` | `CreateSessionRequest` | `SessionRequest` |
| `POST /v1/session-requests/{requestId}/trust` | `TrustFolderRequest` | `SessionRequest` |
| `POST /v1/sessions/{id}/trust` | `TrustFolderRequest` | `SessionActionResponse` |
| `GET /v1/sessions/{id}/events` | — | `EventsPage` |
| `GET /v1/sessions/{id}/event-keys` | — | `EventKeysPage` |
| `POST /v1/sessions/{id}/resume` | `{}` | `ResumeSessionResponse` |
| `POST /v1/sessions/{id}/prompt` | `PromptRequest` | `PromptResponse` |
| `POST /v1/sessions/{id}/cancel` | `CancelRequest` | `CancelResponse` |
| `POST /v1/sessions/{id}/bring-back` | `BringBackRequest` | `202` `SessionActionResponse`; `200` `BringBackUnchangedResponse` |
| `POST /v1/sessions/{id}/run-on` | `RunOnRequest` | `202` `SessionActionResponse`; `200` `BringBackUnchangedResponse` |
| `POST /v1/sessions/{id}/retry` | `{}` | `202` `SessionActionResponse` |
| `POST /v1/sessions/{id}/agent-mode` | `SetAgentModeRequest` | `202` `SessionActionResponse` |
| `POST /v1/sessions/{id}/agent` | `ChangeAgentRequest` | `202` `SessionActionResponse`; `200` `BringBackUnchangedResponse` |
| `POST /v1/sessions/{id}/agent/cancel` | `{}` | `202` `SessionActionResponse` |
| `POST /v1/agents` | `AddAgentRequest` | `AgentsResponse` |
| `DELETE /v1/agents/{kind}` | — | `AgentsResponse` |
| `POST /v1/devices/{id}/agents/{kind}/sign-in` | `AgentSignInRequest` | `202` `AgentSignInResponse` |
| `POST /v1/devices/{id}/agents/{kind}/sign-in/cancel` | `{}` | — |
| `POST /v1/sessions/{id}/permissions/{requestId}` | `PermissionAnswerRequest` | `AnswerResponse` |
| `POST /v1/sessions/{id}/elicitations/{requestId}` | `ElicitationAnswerRequest` | `AnswerResponse` |
| `GET /v1/devices` | — | `DevicesResponse` |
| `POST /v1/devices` | `CreateDeviceRequest` | `DeviceTokenResponse` |
| `PATCH /v1/devices/{id}` | `UpdateDeviceRequest` | `Device` |
| `POST /v1/devices/{id}/rotate-token` | — | `TokenResponse` |
| `POST /v1/devices/{id}/whole-folder` | none | none |
| `POST /v1/enrollment-codes` | `CreateEnrollmentCodeRequest` | `EnrollmentCodeResponse` |
| `POST /v1/enroll` | `EnrollRequest` | `EnrollResponse`, `EnrollWaitingResponse` (`202`) |
| `POST /v1/adds/{id}/answer` | `AnswerAddRequest` | — |
| `POST /v1/join-doors` | — | `JoinDoorResponse` |
| `POST /v1/join-requests` | `CreateJoinRequest` | `JoinOpenResponse` |
| `GET /v1/join-requests/{id}` | — | `JoinWaitResponse` |
| `POST /v1/join-requests/{id}/again` | `JoinAgainRequest` | `JoinOpenResponse` |
| `POST /v1/join-requests/{id}/device` | `JoinDeviceRequest` | `JoinDeviceResponse` |
| `POST /v1/join-requests/{id}/withdraw` | `JoinWithdrawRequest` | — |
| `POST /v1/join-requests/{id}/yes/options` | `JoinYesOptionsRequest` | `LoginOptionsResponse` |
| `POST /v1/join-requests/{id}/yes` | `LoginVerifyRequest` | `JoinRequest` |
| `PUT`, `GET /v1/devices/{id}/start-key` | `power.json` `StartKeyRequest` (PUT) | `power.json` `StartKeyStatus` |
| `PUT /v1/devices/{id}/jobs/{jobId}` | `job-start.json` `JobStartRequest` | `job-start.json` `JobStartResult` |
| `GET /v1/data/missing` | — | `data-moves.json` `DataMissing` |
| `GET /v1/machine`, `POST /v1/machine/start` | — / `{}` | `MachineStatus` |
| `GET /v1/machine/sizes` | — | `MachineSizesResponse` |
| `POST /v1/machine/stop`, `/resize` | `MachineStopRequest`, `MachineResizeRequest` | `MachineStatus` |
| `POST /v1/machines/{id}/stop`, `/restart` | `power.json` `PowerStopRequest` | `MachineStatus` |
| `POST /v1/machines/{id}/start`, `/start-key` | `{}` | `MachineStatus` |
| `GET /v1/jobs` | none | `jobs.json` `JobsResponse` |
| `GET /v1/devices/{deviceId}/jobs/{jobId}/output` | none | `jobs.json` `JobOutputResponse` |
| `POST /v1/devices/{deviceId}/jobs/{jobId}/stop` | none | `jobs.json` `JobStopResponse` |
| `GET /v1/ports` | none | `PortsStatus` |
| `POST /v1/forwards` | `CreateForwardRequest` | `Forward` |
| `POST /v1/bootstrap` | `BootstrapRequest` | `BootstrapResponse` |
| `POST /v1/setup-codes` | `{}` | `SetupCodeResponse` |
| `POST /v1/admin/rotate-token` | `{}` | `AdminTokenResponse` |
| `POST /v1/auth/register/options` | `RegisterOptionsRequest` | `RegisterOptionsResponse` |
| `POST /v1/auth/register/verify` | `RegisterVerifyRequest` | `RegisterVerifyResponse` |
| `POST /v1/auth/login/options` | `LoginOptionsRequest` | `LoginOptionsResponse` |
| `POST /v1/admin-token-requests` | `AdminTokenRequestCreateRequest` | `AdminTokenRequest` |
| `GET /v1/admin-token-requests/{id}`, `POST …/approve`, `POST …/deny` | — / `AdminTokenRequestApproveRequest` / `{}` | `AdminTokenRequest` |
| `POST /v1/blobs/batch-get` | `BlobBatchGetRequest` | blob-batch framing (`BlobBatchManifest`) |
| `POST /v1/ns/{ns}/purge` | `PurgeRequest` | `PurgeResponse` |
| `POST /v1/auth/login/verify` | `LoginVerifyRequest` | `WebSessionResponse` |
| `GET /v1/auth/me` | — | `MeResponse` |
| `GET /v1/passkeys` | — | `PasskeysResponse` |
| `PATCH /v1/passkeys/{id}` | `UpdatePasskeyRequest` | `auth.json` `Passkey` |
| `GET /v1/web-sessions` | — | `WebSessionsResponse` |
| `GET /v1/app-passwords` | — | `AppPasswordsResponse` |
| `POST /v1/app-passwords` | `CreateAppPasswordRequest` | `CreateAppPasswordResponse` |
| `GET`, `PATCH /v1/push` | `push.json` `UpdatePushRequest` | `push.json` `PushStatus` |
| `POST /v1/push/addresses` | `push.json` `AddPushAddressRequest` | `push.json` `PushAddress` |
| `POST /v1/push/test` | `push.json` `PushTestRequest` | `push.json` `PushTestResponse` |

WebSocket messages (stream.md §5, §6) are `stream.json` defs named after their `type` in PascalCase plus `Msg`
(`lease.request` → `LeaseRequestMsg`). `hello` and `welcome` have one def per socket (`DeviceHelloMsg`,
`ViewerHelloMsg`, `DeviceWelcomeMsg`, `ViewerWelcomeMsg`); a type both sockets carry with different fields has a
`Viewer` variant (`SessionEventsViewerMsg`, `SessionEphemeralViewerMsg`); ack results are `<Name>Result`
(`LeaseRequestResult`). Local control-socket bodies (config.md §3) are `config.json` defs; provider shapes (machine.md)
are `machine.json` defs; agent shapes (agents.md) are `agents.json` defs; hosts, plans and start keys (power.md) are
`power.json` defs. Two defs of `files-api.json` travel on no route: `AddHubAnswer` and `AddFailure`, which `lunafold add`
prints for the npm package (machine.md §6.7).
