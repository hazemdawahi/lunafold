# Stream protocol: WebSockets for devices and viewers (protocol v1)

Implemented by: B1 (router side of both sockets), A3 (device client), B2 (viewer client). Event content is produced by
A2 (transcript tailer) and A3 (live ACP relay). Shapes marked "ACP" are the stable shapes of the Agent Client Protocol
schema release **`schema-v1.39.0`** (`docs/research/acp-schema.json`, vendored unchanged as
`contracts/schema/vendor/acp-schema-v1.39.0.json`, D-66); only stable definitions are used (no unstable `token_usage`,
cursors, fork, rewind, quota). Timers and limits are names from config.md §9. Every message and shape here is a def in
`contracts/schema/stream.json` (names: files-api.md §16).

## 1. Endpoints and authentication

| Endpoint | Client | Auth (checked before the upgrade) | Subprotocol |
|---|---|---|---|
| `GET /v1/ws/device` (Upgrade: websocket) | laptop daemon, cloud runner | `Authorization: Bearer lfd_…` device token (auth.md §4) | `Sec-WebSocket-Protocol: lunafold.v1` |
| `GET /v1/ws/view` (Upgrade: websocket) | web page | `__Host-lf_session` cookie (auth.md §5) **and** `Origin` equal to `LUNAFOLD_ORIGIN` | `lunafold.v1` |
| `GET /v1/ws/tunnel?peer=<deviceId>` (Upgrade: websocket) | laptop daemon, cloud runner, for forwarded ports (§12) | device token, as `/v1/ws/device` | `lunafold.tunnel.v1` |

- The Worker routes these paths to `env.CONTROL.getByName("control").fetch(request)` before any framework or
  header-changing middleware; the DO accepts with `ctx.acceptWebSocket(server, tags)` (hibernation API). Tags:
  `kind:laptop` \| `kind:machine` \| `kind:view`, and `device:<deviceId>` or `wss:<webSessionId>`. A tunnel's socket is
  not its device's connection: it has the tags of §12.2 and none of these.
- Upgrade failures are plain HTTP responses with the error body of files-api.md §3: `400 unsupported_version` (missing or
  unknown subprotocol), `401 unauthorized`, `403 origin_mismatch`, `426 upgrade_required` (not a WebSocket request),
  `429 rate_limited`.
- Every Go client sends `User-Agent: lunafold/<version> (<os>/<arch>; <laptop|machine>) +https://github.com/hazemdawahi/lunafold`
  (workers.dev Browser Integrity Check blocks some default library agents; cloudflare.md §9).
- One welcomed device connection per device: the `hello` of a new `/v1/ws/device` connection makes the router close the
  older one with `4409`, or refuse the new one when two computers use one identity (modes.md §2; the client's stop
  rule: §4.3).

## 2. Envelope

Every frame is one UTF-8 JSON text frame (binary frames → close `4000`; the tunnel's messages are §12.2). Fields of the
envelope sit at the top level next to the type-specific fields.

| Field | Type | Req | Format / values | Meaning |
|---|---|---|---|---|
| `v` | integer | yes | `1` | Protocol version. |
| `type` | string | yes | `^[a-z][a-z_]*(\.[a-z][a-z_]*)*$` | Message type (catalog §5, §6). |
| `id` | string | in request messages (Id = yes in §5, §6); never in the others | 1–64 chars `[A-Za-z0-9_-]`, unique per connection and direction | Present → the receiver MUST answer with exactly one `ack` or `error` whose `replyTo` equals it (or `welcome` for `hello`). Router → viewer messages never carry an `id`. |
| `ts` | integer | yes, except `ping`/`pong` | Unix epoch milliseconds, sender clock | |
| `replyTo` | string | in `ack`, `error`, `welcome`, `device.copied` | an `id` from the other side | |

Rules:

- **Readers ignore unknown fields and unknown message types** (an unknown type with an `id` is answered with `ack` and
  no `result`, so senders never block on it).
- Frame size ≤ `wsMessageMaxBytes` (1 MiB). Larger frames get `error {code: "too_large"}` and are dropped (frames above
  the platform limit 32 MiB are closed by the platform with 1009).
- `ack`: `{ "v": 1, "type": "ack", "ts", "replyTo", "result": object? }`.
- `error`: `{ "v": 1, "type": "error", "ts", "replyTo": string?, "code": string, "message": string, "retryable": bool,
  "retryAfterMs": int?, "details": object? }`; `code` from files-api.md §3 or §11 below. An `error` without `replyTo` is
  connection-level: it answers a message that had no `id`. The defined case is `stale_epoch` for a late ack of
  `lease.granted` (modes.md §5.4); the device matches it by `details.sessionId` and drops that grant.

## 3. Heartbeats and presence

- Heartbeat = the constant text frame `{"v":1,"type":"ping"}`, answered by the constant `{"v":1,"type":"pong"}`. The DO
  registers this pair with `ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair(ping, pong))`, so heartbeats
  never wake the DO, write no rows and cost no duration. The bytes must match exactly: no spaces, no `ts`, no `id`.
- Devices send `ping` every `deviceHeartbeatIntervalMs`; viewers every `viewerHeartbeatIntervalMs`. A client that gets no
  `pong` (or any frame) for `offlineAfterMs` closes the socket and reconnects (§4.3).
- The DO computes a socket's **last seen** = max(`ctx.getWebSocketAutoResponseTimestamp(ws)`, time of the last message
  received on it, kept in the socket attachment). A device is **online** while it has an open socket whose last seen is
  within `offlineAfterMs`. On `webSocketClose`/`webSocketError` the device stays online for `wsCloseGraceMs` unless it
  reconnects (network blips). One that fell silent before that is offline already and stays so: the platform can give up
  such a connection hours later, and `lastSeenAt` is then its last sign of life. Presence evaluation runs in the DO
  alarm (modes.md §5.1 says when that is due), at every `device.status` of any device, and on demand when status is
  read. The first two compare it with what the last such look found, and pages hear of a change (`status.changed`): a
  device whose connection broke without a close says nothing, and a hub without work has no alarm that would find it.
- A laptop is **present** = online and awake. `presence.sleeping` sets awake = false immediately; `hello` and
  `presence.awake` set it true.

## 4. Connection lifecycle

### 4.1 Device

1. Upgrade with the device token. 2. Device sends `hello` (with `id`). 3. Router answers `welcome` (or `error` or
`device.copied` + close). 4. Router then pushes any pending work: `lease.granted` for grants not yet acked (one that
`held` names counts as acked, modes.md §5.4), `session.prompt`,
`session.permission_response`, `session.elicitation_response`, `lease.revoke` in that order, then every other unacked
message of the device's outbox in send order (`guard.resolved`, `lease.revoke_cancel`, modes.md §7). 5. Device starts
heartbeats and `lease.renew`, and re-reads the locks of its namespaces (`GET /v1/ns/{ns}/locks`; `lock.changed` pushes
missed while offline are not replayed).

- **Instance** (CR-4, D-403): `hello.instanceId` is a new ULID per process start, and `hello.bootId` is the same for
  every process of one running system (modes.md §2). It is opaque to the router: the first 32 hex digits of the SHA-256
  of the kernel's boot id (Linux `/proc/sys/kernel/random/boot_id`, macOS `kern.bootsessionuuid`), on a machine
  followed by the container's host name. A device that cannot read one leaves the field out.
- **Machine paths** (IM-11): the runner's first `hello` sends the `PathProfile` it persisted from its last `welcome`
  (`/data/state/welcome.json`), or its own rewrite-mode profile on the very first start; the router only displays it.
  When `welcome.laptopPaths` differs from what the runner persisted (mirror mode), the runner stores it, re-creates its
  mirror paths and reconnects once.
- **Space folders that move** (D-337): when a `welcome` moves a space's folder on a machine that has started file
  sync (laptop paths that arrive after its set-up, as after a first `init`; a space renamed, added or removed), the
  runner accepts that `welcome` and moves file sync before it runs anything there. With its old paths still in
  effect it releases every session it holds in a moved or removed space as at a handoff (handoff.md §2.1; a running
  turn is cut with continuation reason `agent_restarted` and goes on at the next grant; a `session.create` that has
  read the old folder is waited for until its session is registered, then released without running its prompt, which
  goes back to the queue) and commits what is still pending in the old folder. Then it puts the new paths into effect,
  starts file sync again on the new folders, where the space is materialized from the index (state.md §9), and
  reconnects so that its next `hello` carries them. A grant or `session.create` that arrives meanwhile waits for the
  move. A transcript on the machine laid out for an old folder is not used again: the next grant materializes the
  committed one for the new folder (state.md §13.3). Nothing is written in an old folder afterwards; it stays on disk.
  When file sync cannot start again the runner stops as at a shutdown and exits with an error, so that the provider
  starts it again with the new paths. The agent's `HOME` and config dir keep their paths until the runner's next start.
- **Request timeouts** (IM-23): a device request without an ack or error within `ackTimeoutMs` closes the socket
  (code 4000); the seam call returns `unavailable`; the caller re-sends after reconnect with a new `id`. Router-side
  dedupe is by each message's own keys (epoch, `eventKey`, `promptId`, `requestId`), never by `id`.

Before `welcome`, any other device message gets `error {code: "invalid_message"}`; after 3 such errors the router closes
with `4000`.

### 4.2 Viewer

1. Upgrade with cookie + Origin. 2. `hello` → `welcome`. 3. `subscribe` topics; `session.subscribe` per open session.

### 4.3 Close codes and reconnect

| Code | Name | Sent when | Client action |
|---|---|---|---|
| 1000 | normal | clean close | reconnect only if still needed |
| 1001 | going_away | deploy, DO reset, runtime update; on a tunnel also reason `peer_gone` (§12.2) | reconnect after `random(0, reconnectBaseMs)` |
| 1009 | too_big | platform: frame > 32 MiB | fix sender; reconnect with backoff |
| 1011 | internal | unexpected router error | backoff |
| 4000 | invalid_message | protocol violation (binary frame, messages before `welcome`) | backoff; report a bug |
| 4001 | unsupported_version | client protocol not supported | do not reconnect; tell the user to upgrade |
| 4401 | unauthorized | token revoked/rotated out, web session expired | do not reconnect; device: status `unauthorized`; viewer: go to sign-in |
| 4403 | forbidden | Origin mismatch, device kind mismatch with `hello.role`, after `device.copied` | do not reconnect; after `device.copied` a machine enrolls and connects as the new device (§5) |
| 4409 | replaced | a newer connection for the same device (or the viewer cap `viewerSocketsMax`) | device: its leases are lost at once (modes.md §2 Instances); wait `reconnectMaxMs`, then reconnect; no wake or reconnect request, before the close or during the wait, shortens it; after 3 consecutive 4409s stop and report `duplicate_instance`. Viewer: the same wait; after 3 consecutive 4409s without a `welcome` stop and tell the user the page is open in too many tabs or devices |
| 4429 | rate_limited | sustained message rate too high; a `hello` that must wait for `duplicateCheckMs` (modes.md §2) | backoff ≥ `retryAfterMs` from the last `error` |
| 4500 | server_error | DO failed to process state | backoff |
| 4503 | unavailable | platform quota exhausted (Free), maintenance | backoff with a floor of 60000 ms |

Backoff: attempt *n* (0-based) waits `random(0, min(reconnectMaxMs, reconnectBaseMs × reconnectFactor^n))` (full
jitter); a connection that lived `reconnectResetAfterMs` resets *n*. A viewer tries at once, and starts *n* over, when
its browser is online again, when its page comes to the front, and when one of its HTTP requests reaches the router again
after one that did not. Close reasons are ≤ `closeReasonMaxBytes` UTF-8 bytes and carry the code name.

After reconnecting, a device sends `hello` with the leases it believes it holds (`held`); the `welcome.leases` list is
authoritative: the device stops driving any session not in it (handoff.md §9). A viewer re-sends `session.subscribe` with
`sinceSeq` = the last seq it rendered for each open session.

## 5. Device messages

D→R = device to router, R→D = router to device. "Id" = the message carries `id` and expects a reply.
What is signed in the messages of commands, and which messages a device refuses, is in §13.

| Type | Dir | Id | Fields (beyond the envelope) | Reply / semantics |
|---|---|---|---|---|
| `hello` | D→R | yes | `instanceId`: ULID per process start; `bootId`: string, optional (16–64 chars `[A-Za-z0-9_-]`, §4.1): the running system this process is on; `role`: `laptop`\|`machine`; `appVersion`: semver; `os`: `darwin`\|`linux`\|`windows` (D-420); `arch`: `arm64`\|`amd64`; `agents`: [AgentAuthStatus] (agents.md §3.6); `paths`: PathProfile; `pathMode`: `mirror`\|`rewrite` from machines, null from laptops; `capabilities`: [string] from {`acp`, `tui_hooks`, `wrapper`, `prompt_injection`, `sleep_events` (only from a laptop whose system announces sleep: IOKit on a Mac, logind on Linux; never in WSL 2, D-186), `agent_mode` (the device applies `session.set_mode`, D-143), `owner_yes` (the device checks the owner's yes itself, auth.md §4.5; the router gives a mode of `OWNER_YES_MODES` to no other, modes.md §6.1), `power` (it knows the messages of a stop and a start, power.md §10; a server without it stays always on), `agents` (the device runs the agents of `settings.agents` and says how each stands, agents.md §3.12; the router gives a session of an agent other than Claude to no other), `setup_sync` (a computer merges the setup of the others, and any device reads the lists of each computer, state.md §13.7), `ports` (a machine that reports its listening ports and answers forwarded connections, §12), `forwards` (a laptop that listens for forwards, §12; never on Windows, D-529), `data` (it keeps big files, data-moves.md §2), `values` (a laptop that seals environment files for the owner's other computers and takes them, values.md §10), `jobs` (it keeps commands, lists them and answers for them, jobs.md §12; never on Windows), `job_start` (it takes `job.start`, jobs.md §13; only beside `data`; it alone decides, never `os`), `keep_here` (it takes the list of closed folders, and a computer can keep a project, keep-here.md §6), `data_relay` (a computer that sends and takes big files through the router's tunnel, data-moves.md §5.8; only beside `data`)}; `held`: [{`sessionId`, `epoch`}]; `heads`: {namespace: seq}; `setup`: `running`\|`done`, from machines, optional (absent = `done`): `running` until the runner's start-up set-up has ended (machine.md §1.5); `sealKey`: string, optional: the public half of the device's seal key (values.md §3.1, §10.1); `valuesApart`: `managed`\|`shared`, from laptops, optional: why this computer takes no environment values by itself (values.md §10.4) | `welcome`; `device.copied` when another computer uses this identity; `error unavailable {retryAfterMs}` while the router finds that out (modes.md §2) |
| `device.copied` | R→D | — | `replyTo`; `deviceName`: the name of the device whose identity this is; `enrollmentCode`: `lfe_…`\|null; `expiresAt`: int\|null (null with no code) | In place of `welcome`, then close `4403` (D-403). This device is a copy of `deviceName`, which is connected and keeps the identity. It ends all it runs (modes.md §5.5). A machine exchanges the code with `POST /v1/enroll` for an identity of its own (machine.md §1.4); a laptop gets no code, stops and reports `duplicate_instance`. |
| `welcome` | R→D | — | `replyTo`; `deviceId`; `deviceName`; `kind`; `deploymentId`; `serverTime`: int; `protocol`: 1; `routerVersion`: string; `settings`: Settings (config.md §6); `caps`: Caps (config.md §8); `spaces`: [Space] (files-api.md §6); `leases`: [Lease] held by this device; `heads`: {namespace: seq}; `laptopPaths`: PathProfile\|null (sent to machines: the primary laptop's profile for `mirror`); `owner`?: OwnerProof (auth.md §4.5; absent from an older router); `data`?: `true` (this router keeps the records of big files, data-moves.md §2); `kept`?: {`rev`, `folders`: [KeptFolder]}, for a device with `keep_here` (below); `wholeFolder`?: `true`, only for a server: the person said yes to the whole folder there. Without it a server starts no sync and no command (whole-folder.md §2) | Device drops every lease not in `leases`. It checks `owner` before it handles anything the router sends next, and keeps what it holds when there is none. Each `heads` entry is handled like a `sync.head` for that namespace (a syncer that starts after the welcome takes it from the latest welcome): the device pulls a namespace whose head is beyond its applied seq, since commits made while it was away sent it no `sync.head` (state.md §6). |
| `presence.sleeping` | D→R | yes | `reason`: `system_sleep`\|`shutdown`\|`user`; `flushBudgetMs`: int | ack. Every reason is valid from a laptop; `shutdown` (the laptop shuts down or the daemon gets SIGTERM) is handled like `system_sleep`, but only `system_sleep` makes the laptop's `asleep` true (files-api.md §12). Router marks the laptop not awake; its sessions with work wait for it as `paused(laptop_away)` (handoff.md §3). `flushBudgetMs` also bounds a laptop's leases: they end at the sleep deadline of modes.md §5.5 (D-185). The laptop writes it before any frame of its releases, outside the in-flight limit (§8.8). |
| `presence.awake` | D→R | yes | — | ack. From a laptop: awake again. From a machine: its start-up set-up has ended; the router marks the machine ready (modes.md §8). A machine sends it again until it is acked. |
| `presence.owner` | D→R | yes | `active`: bool | ack. From laptops only: whether somebody used the computer within `notifyTouchedMs` (push.md §4). Sent while a session is open in a terminal there, when it changes, and after a `welcome` when `true`. It moves no session: only push notifications read it. |
| `device.status` | D→R | no | `status`: DeviceRuntimeStatus (§7.6) | Stored; what is right in it is shown in `status.changed` (files-api.md §12). The device sends at most one per `deviceStatusMinIntervalMs`; the router takes each one, and §7.6 says which are stored (D-683). For a machine without a lease one per `deviceStatusIdleIntervalMs` will do (§7.6). |
| `settings.changed` | R→D | no | `settings`: Settings; `caps`: Caps; `owner`?: OwnerProof, as in `welcome` | A setting changed; the files went to another storage, or began to (state.md §2.4); a passkey was added or deleted; the owner's yes was given or ended (auth.md §4.5). The device checks `owner` before it handles the next message, so a `session.set_mode` that follows a new yes finds it. |
| `sync.head` | R→D | no | `namespace`; `seq`: int | A commit landed; pull `changes?since=` (state.md §6); a machine without work may wait (§7.6). Also sent to viewers subscribed to `files:<namespace>` as `files.changed`. |
| `lease.request` | D→R | yes | `sessionId`; `kind`: `tui`\|`acp`; `reason`: `tui_prompt`\|`tui_started`\|`local_new`\|`local_resume`; `anyway`?: `true`, only with `tui_prompt`: the person sent the message again after `why: behind`, so the router waits no longer for the messages that it lacks (modes.md §6) | ack `result: {lease: Lease, transcript?: TranscriptRef}`, or `error` `lease_held` (details `{holderDeviceId, holderKind, why?}`; `why` is `running`, a reply runs there, or `behind`, that computer has messages of the session that the router lacks, and it comes only while Lunafold's own sessions are off; also when no device holds the session and its place is the other kind of device, naming that one, modes.md §1, and while another process may still run the session, §5.6 there; while another agent has the conversation, or is about to, also `agent` and `sessionId`: that agent and the session that goes on, handoff.md §13), `session_not_found`; from an older router also `mode_forbids` (details `{mode}`). modes.md §6. |
| `lease.granted` | R→D | yes | `lease`: Lease; `reason`: GrantReason; `resumeFrom`: ResumeFrom\|null; `continuation`: Continuation\|null; `session`: SessionSummary; `trust`?: TrustGrant (§7.5); `pickedModeId`?: string, the owner's pick for this session among `OWNER_YES_MODES` (modes.md §6.1) | Device acks when it has accepted the work (before syncing). One it does not take, for an epoch it has ended already, it answers with `error stale_epoch`: the router withdraws the grant (D-404). Not acked within `leaseGrantAckTimeoutMs` → the router re-evaluates (modes.md §5.4). A grant whose `continuation` is needed goes on with a cut reply and never waits for folder trust: the holder names what is new in the folder in one canonical `notice` (key §8.4; agents.md §3.9 item 4, D-345). Any other grant, and one whose continuation has the reason `agent_restarted`, starts a new agent, so the holder starts it only where a `session.create` would start (agents.md §3.9 item 3); else it sends `session.trust_needed` (D-348). A `pickedModeId` that the owner's yes does not cover there is ignored: the session goes on in a mode that needs no yes (agents.md §2.4), and the holder's `current_mode_update` says which. When `session.wantedAgentModeId` is a mode in which the agent asks first, the holder sets it before any reply goes on (auth.md §4.4); so it does for `plan` as the session's mode beside a `pickedModeId`. Where its own list leaves `plan` out it sets `default` instead. |
| `lease.renew` | D→R | yes | `leases`: [{`sessionId`, `epoch`}] (all leases held) | ack `result: {leases: [{sessionId, epoch, ok: bool, expiresAt: int\|null}]}`. `ok: false` → lease lost: stop driving at once. Sent every `leaseRenewIntervalMs` while holding ≥ 1 lease. |
| `lease.revoke` | R→D | yes | `sessionId` (of a session that still starts, once the owner cancelled it or a change of agent gave it up: its `requestId`); `epoch`; `reason`: RevokeReason; `when`: `now`\|`turn_end`; `deadlineMs`: int for `now` (a budget in ms counted from receipt: `revokeDeadlineMs`), null for `turn_end`; `agent`?: the agent that goes on with the conversation, for the words of a terminal (agents.md §4.4); the reason is then `stop` where that agent starts on the same device (handoff.md §13) | Ack at once; then (now: cancel the turn; turn_end: wait for it) flush and send `lease.release`. |
| `lease.release` | D→R | yes | `sessionId`; `epoch`; `continuation`: Continuation; `resumeFrom`: ResumeFrom | ack with `result` LeaseReleaseResult: `{}`, or `{stale: true}` when `epoch` is not current (its only effect: a session that waits for this holder waits no longer, modes.md §5.6); a client treats a missing result as `{}`. Idempotent on (`sessionId`, `epoch`). Only after the final flush, and once the session's agent is gone (handoff.md §2). |
| `lease.lost` | R→D | no | `sessionId`; `epoch`; `reason`: `expired`\|`superseded`\|`device_revoked` | Stop driving; stale-TUI handling (agents.md §4.4). |
| `lease.revoke_cancel` | R→D | yes | `sessionId`; `epoch` | A pending `lease.revoke {when: turn_end}` of that epoch is withdrawn; continue normally (modes.md §5.6). |
| `session.register` | D→R | yes | `session`: SessionRegistration (§7.5) | ack `result: {sessionId, created: bool}`. Upsert of metadata; never changes leases. One that answers a `session.create` the device holds (`requestId`) names a new session: for a session that had a lease before, or that another device registered, `error invalid_message` `{field: "session.sessionId", reason: "not_new"}`, since the request's mode and lease would go to it (D-374). The router hears of a new session first by this answer: until it took that, the device leaves the session out of what it says of its sessions by itself. One that the router heard of before all the same, unused and from this device, is the request's from the answer on (D-986). |
| `session.state` | D→R | yes | `sessionId`; `epoch`; `state`: `idle`\|`running`\|`awaiting_permission`; `turnId`: string\|null; `snapshot`: SessionSnapshot\|null (§7.4); `terminalAsk`?: `permission`\|`question`\|`plan`, only with `awaiting_permission`: what waits in the terminal and can be answered only there, for which the router has no request (push.md §4); `cutReply`?: `done`, only with `idle`: the holder looked, and there is nothing (more) to go on with (handoff.md §2.2 A6) | ack. While a cut reply waits, only `running`, `awaiting_permission` or `idle` with `cutReply: done` ends the wait (modes.md §5.2, D-603); a router from before D-603 ignores the word and takes any state. Only the lease holder (fencing, modes.md §5.3); else `error stale_epoch`. A later `session.state` without `terminalAsk` ends it. |
| `session.events` | D→R | yes | `sessionId`; `epoch`; `events`: [CanonicalEventInput] (1–200) | ack `result: {seqs: [int], lastSeq: int}` in input order (existing seq for duplicates). §8. |
| `session.ephemeral` | D→R | no | `sessionId`; `epoch`; `events`: [EphemeralEvent] (1–200) | Relayed to subscribed viewers; never persisted. Dropped silently on a stale epoch. |
| `session.create` | R→D | yes | `requestId`: `req_<ulid>`; `agent`; `spaceId`; `cwd` (relative); `agentModeId`: string\|null (from `POST /v1/sessions`; the router always names one, `default` when the request named none; `null`, from an older router, means `default`, D-341); `lease`: Lease (granted with this message; its `sessionId` is the `requestId` until the register below); `prompt`: QueuedPrompt\|null; `trust`?: TrustGrant (§7.5, D-344); `handoverFrom`?: {`agent`, `sessionId`, `transcript`: as in ResumeFrom, `spaceSeqs`?: as in ResumeFrom, `cut`?: bool, `pendingPaths`?: as in Continuation, `earlier`?: [{`agent`, `sessionId`, `transcript`}]}: the session goes on with that conversation (handoff.md §13); with `prompt: null` the device then tells the agent to go on | Device acks, starts the agent with ACP `session/new`, then ACP `session/set_mode` with that mode, then sends `session.register` with `requestId` and delivers `prompt`. That register re-keys the lease from `requestId` to the agent's `sessionId`, keeping `epoch` and `expiresAt`. Until the router acked it, the device names the lease by both ids in `hello.held` and `lease.renew`, since a dropped connection can take the register with it: the router answers `ok: false` for the id it does not know, and an `ok`, or a listed lease, for either id counts. A `session.register` with this `requestId` that arrives before the ack also activates the lease. Before it starts the agent, and before it delivers the prompt, the device has the request's lease confirmed (modes.md §5.2 item 10); without one, or with one that goes back while the agent starts (a sleep, a move, a stop), it starts nothing and answers nothing, since the request goes to another device (D-405). A message whose lease this device has ended already is answered with `error stale_epoch`, as a grant is (modes.md §5.4). A repeat with the same `requestId` carries the newest lease: the device goes on under that one, for the attempt that still runs or the session it already made, and the prompt runs once. On failure: `session.create_failed`. Refused before any agent starts: a mode the device does not take from the web (modes.md §6), with `mode_not_allowed`; a folder whose own files list something nobody trusted (agents.md §3.9 item 3), with `trust_required` (next row). |
| `job.start` | R→D | yes | `jobId`; `spaceId`; `cwd`: path relative to the space root; `command`: string; `seq`: int; `withoutEnv`?: `true`; `live`?: `true`, `olderFiles`?: `true` (jobs.md §13.11); `stays`?: [HomeFiles] (jobs.md §13.2); `git`?: {`name`, `email`}, only to a server; `results`?: 1 to `runResultsMax` space paths (jobs.md §13.12); `from`: {`deviceId`, `agent`?}, made by the router from the caller's token; `trust`?: TrustGrant (§7.5), only to a server | ack `result`: JobStartResult (jobs.md §13.2), within `runAskMs`. Sent once, on an open connection, to a device with the capability `job_start`, and never stored. A device that refuses answers with an `ack` too: `state: "refused"`. An `error` or no answer in time: the router says `503 unavailable` to the caller, who asks again with the same `jobId`. Neither side logs `command` or `git`. |
| `session.create_failed` | D→R | yes | `requestId`; `error`: ErrorBody | ack. Router marks the request failed (files-api.md §10.3). `trust_required` with `details`: FolderTrust `{items: [TrustItem {group, name, digest}], agentTrusted}` (agents.md §3.9) is no failure: the request stays `pending`, derived as `paused(trust_needed)`, until the owner trusts the folder (files-api.md §10.3). |
| `session.trust_needed` | D→R | yes | `sessionId`; `epoch`; `trust`: FolderTrust (agents.md §3.9) | ack `result: {paused: true}`. Only the lease holder; else `error stale_epoch`. The holder started no agent for a granted session, or ended it before its first message, since its folder lists something nobody trusted (D-348, D-889): the session waits as `paused(trust_needed)` for the owner (files-api.md §10.3), and the holder sends `lease.release` with the continuation it was granted. A router older than this message acks it with no `result`; the holder then emits `session.error` (`internal`, `details.cause: trust_required`), so that the session stops with the reason instead of being granted again. |
| `session.prompt` | R→D | yes | `sessionId`; `epoch`; `prompt`: QueuedPrompt | Device acks after it wrote ACP `session/prompt` (or terminal input) for it, or, for a message that waits until its project is ready, once its first `turn.started` (`waits`) is accepted (environment.md §10.1); dedupe by `promptId`. Sent only for an `acp` lease, or a `tui` lease whose wrapper has `prompt_injection` (modes.md §7). |
| `session.cancel` | R→D | yes | `sessionId`; `epoch`; `reason`: `owner`\|`bring_back`\|`mode_change`; `turnId`?: only that reply is meant, and a holder where it has ended, or where another one runs by then, acks and does nothing (D-684) | Ack; runner sends ACP `session/cancel` (or interrupts the TUI). One that the holder has not acked yet is not sent a second time for the same reply. |
| `session.set_mode` | R→D | yes | `sessionId`; `epoch`; `agentModeId`: string (1–64 chars) | The owner's mode change (files-api.md §10.9, D-143). Sent only for an `active` `acp` lease with no revoke pending whose holder announced capability `agent_mode`, after the holder's first `session.state` of the epoch; while it is unanswered the router delivers no `session.prompt`. The device applies the messages of a session one at a time, in the order they arrive, and acks after the agent's own ACP `session/set_mode` returned. Ahead of the ack it records the mode itself, since an adapter reports only a mode other than the one it was asked for: a canonical `current_mode_update` (key §8.4), then `agentModes.currentModeId` in its next `session.state`. `error invalid_state`: the session does not run there under that epoch, or is leaving, also because its agent was not opened for the picked mode or has a question open (modes.md §6.1); the router keeps the wish for the next holder. Any other `error` refuses the mode and ends the wish: `mode_not_allowed` (a mode the device does not take from the web: outside a laptop's `remoteSessionModes` or a machine's `DEFAULT_REMOTE_SESSION_MODES`, or one of `NEVER_REMOTE_SESSION_MODES` that the owner's yes does not cover there, modes.md §6, §6.1), `invalid_request` (the agent does not offer the mode, or went to another mode instead, which its own `current_mode_update` names), `unavailable` (the agent did not answer within `setModeWaitMs`), `open_in_terminal` (a `tui` lease). Ahead of such an answer, `open_in_terminal` apart, the device emits a canonical `notice` with title `Mode not changed` and the reason as `description` (key §8.4). |
| `session.permission_response` | R→D | yes | `sessionId`; `epoch`; `requestId`; `outcome`: RequestPermissionOutcome (ACP) | Ack after answering the agent (or the hook). Idempotent on `requestId`. `error mode_not_allowed`: the outcome names an option the device left out of the question (agents.md §2.4, D-342); the question stays open, and the router opens it again for every viewer (§10). Any other `error`: the question is over there, and the router writes its end again as cancelled (§10, D-607). |
| `session.elicitation_response` | R→D | yes | `sessionId`; `epoch`; `requestId`; `response`: CreateElicitationResponse (ACP: `action` `accept`\|`decline`\|`cancel`, `content`?) | Same as above. |
| `session.upload_request` | R→D | yes | `sessionId`; `scope`: `resume`\|`full` | Laptop uploads the session's state (state.md §13.3) and re-registers with the new `stateSync`. For a `metadata` session that needs the machine it goes out before any machine grant, and the machine is granted only after that re-register (modes.md §4); an `error` answer (`session_not_found`: the device has no conversation of it), or the laptop going offline first, → `paused(state_unavailable)`. The router asks the device that registered the session, a server too (D-605). The same holds for a session that another device is to run while this one, a machine too, is `behind` with it (§7.5). The device sends the project of the session's folder too, also one that waits for room (state.md §2.5), and re-registers after it; while that is on its way it registers once in between, with `behind: true`. When the router refuses the upload for its room or its day, the device says so with `session.error` (modes.md §4.1). |
| `device.drain` | R→D | yes | `reason`: `resize`\|`stop`\|`update`; `deadlineMs` (a budget in ms counted from receipt) | Machine: finish turns, release all leases (continuation `needed` when cut), then expect stop. |
| `guard.resolved` | R→D | yes (re-sent from the outbox until acked, CR-10) | `confirmationId`; `namespace`; `decision`: `confirmed`\|`rejected`\|`expired`\|`failed`; `seq`: int\|null | Confirmed → the router applied the stored commit at `seq`; any other decision → restore the deleted files locally from the index (state.md §9). |
| `lock.changed` | R→D | no | `namespace`; `path`; `lock`: Lock\|null (state.md §11) | SHOULD; syncer refreshes its lock view. |
| `values.changed` | R→D | no | none | Something about environment values changed for this device: it asks again (values.md §4.3). |
| `agent.sign_in` | R→D | yes | `agent`, `methodId`, `forDevice`?: {`deviceId`, `name`} | The owner tapped Sign in for this agent (files-api.md §12.1). The device starts that way of signing in: the maker's page opens here, or a terminal window with the command that signs in. With `forDevice` the window signs in on that server. A device that opened nothing answers with `error`, at once. How a sign-in that opened stands is in the `agents` of the device that it is for (`signingIn`, `problem`), never in an answer. |
| `agent.sign_in_cancel` | R→D | yes | `agent`, `forDevice`?: as above | The owner gave up: the device ends the sign-in that it started. Nothing to end is no error. |
| `forwards.changed` | R→D | no | `forwards`: [Forward] (§7.8), every forward that names this device; `pausedUntil`: int\|null (§12.5) | Sent after every `welcome` and whenever the list changes, only to a laptop with capability `forwards` or a machine with `ports`. It replaces the device's list: a forward that is not in it is gone, and its connections end. |
| `forward.listening` | D→R | yes | `forwardId`; `localPort`: int | ack. From the forward's laptop: it listens on `localPort` for this forward, sent for each forward that is `opening`, when the port changes, and when a list names another `localPort` than it listens on (§12.4), one at a time for a forward. Counts until this connection ends. `error not_found`: the forward is gone. |
| `machine.plans` | R→D | no | `servers`: [PowerServer] (at most 100); `removed`?: [deviceId] | To a laptop: all servers with a plan, and the machines among its `powers` that the owner removed. After its `hello` and on a change; the last one counts (power.md §10.1, §13). |
| `machine.power` | R→D | yes | `order`: PowerOrder | A laptop reads, starts or stops one server. Acked when the order is noted, before it runs (power.md §10.2). |
| `machine.power_result` | D→R | yes | `result`: PowerOrderResult | ack. Its end. One from another laptop than the one that was asked changes nothing. |
| `machine.key` | R→D | yes | `order`: KeyOrder | A laptop makes or deletes a start key. Acked as `machine.power` (power.md §8.6). |
| `machine.key_result` | D→R | yes | `result`: KeyOrderResult | ack. Its end. |
| `device.poweroff` | R→D | yes | `order`: OffOrder | One step of a server's own stop. Acked at once (power.md §10.3). |
| `device.poweroff_state` | D→R | yes | `state`: OffState | ack. How far that step is. `saving` may be dropped; the others go out again after a reconnect. |
| `data.say`, `data.hold` | D→R | yes | DataSay; DataHold | What changed in this device's big files, and what it holds. The `ack` has a DataSaid, a DataHoldResult (data-moves.md §3.2, §3.3). |
| `data.only` | D→R | yes | none | Which big files only this device has. The `ack` has a DataOnly (data-moves.md §7). |
| `data.report`, `data.moved` | D→R | yes | DataReport; DataMoved | ack. Its disks and paths; how a transfer goes (data-moves.md §3.4, §3.5). |
| `data.changed` | R→D | yes | DataChanged | Deletes and moves that this device's copies have not followed (data-moves.md §3.6). |
| `data.transfer` | R→D | yes | DataTransferOrder | A transfer that this device gives or takes. The `ack` has a DataTransferResult. It has a secret: never logged (data-moves.md §3.5). |
| `data.cancel` | R→D | yes | `transferId` | A transfer that nobody wants any more. |
| `job.read` | R→D | yes | `jobId`; `for`: `owner`\|session id; one of `tail`, `from`, `find`; `waitMs`?: int | ack `result`: JobReadResult: a part of the job's output, masked (jobs.md §12). |
| `state.compare` | R→D | yes | `spaceId`; `ask`; `after`? | ack `result`: `{answer: Signed}`: which stamps this device knows, for another machine (state.md §18.10). |
| `job.stop` | R→D | yes | `jobId`; `for`, as above | ack `result`: JobStopResult, once the job has ended or its time is over (jobs.md §12). |
| `job.ended` | D→R | yes | `jobId`; `sessionId`?; `from`; `size`; `text` | ack. The masked end of an output, for the time when nobody can ask this device (jobs.md §12). |

The `data.` messages go only to a device whose `hello` has the capability `data`, and come only from one whose `welcome` had
`data`. The router keeps none of them in the outbox either: each is said again from the facts after a reconnect.

`job.read` and `job.stop` go only to a device whose `hello` has the capability `jobs`, and `job.ended` comes only from
one. The first two are questions that somebody waits for: sent once, never in the outbox (D-853).

The seven from `machine.plans` on go only to a device whose `hello` has the capability `power`, and come only from one. The router never
keeps one in the outbox (§4.1): the record of the stop or start says what goes out again after a reconnect, so an old
order never arrives late (power.md §11.1).

Enumerations: `GrantReason` = `prompt`\|`new_session`\|`handoff`\|`return_to_laptop`\|`bring_back`\|`mode_change`\|
`tui_request`\|`retry`. `RevokeReason` = `mode_change`\|`bring_back`\|`return_to_laptop`\|`resize`\|`stop`\|`owner`.
`mode_change` and `return_to_laptop` come only from a router older than D-450.

**Folders that are kept on one computer** (keep-here.md). Both messages go only to a device whose `hello` has the capability
`keep_here`; neither is ever in the outbox.

| Type | Dir | Id | Fields | Reply / semantics |
|---|---|---|---|---|
| `folder.kept` | R→D | no | `rev`: int; `folders`: [KeptFolder] (files-api.md §6.2) | The whole list of the closed folders for this device, sent each time it changes. `welcome` has the same two fields in `kept`. A list whose `rev` is not greater than that of the last one of this connection changes nothing |
| `folder.keep` | R→D | yes | `spaceId`; `path`: the project's folder | A page asks this computer to keep the folder (files-api.md §6.2). ack `result`: KeepAnswer, within `keepHereAskMs`. A question that somebody waits for: sent once |

`welcome.kept` is handled before the device sends anything in this connection. It is absent for a device without the
capability, and there with an empty list when nothing is closed.

### 5.1 Without sessions of our own

A device without sessions of our own (config.md §3) says so in its `hello`, whatever the router has: `agents` is `[]`,
and `capabilities` names none of `acp`, `agent_mode`, `owner_yes`, `agents` and `prompt_injection`. A machine names no
position of an `agt_*` namespace, and `device.status` has none either (§7.6). What files need is there in both cases:
`setup_sync`, `data`, `ports`, `forwards`, `power`, `sleep_events`, and a laptop's `tui_hooks` and `wrapper`. A Windows PC
names `jobs`, `job_start`, `data` and `data_relay` all together or none of them (jobs.md §13.1), in both cases too. Of all
these, this version leaves out what launch.md §5 names, and refuses the messages of launch.md §4.

While the router runs none (D-1082, D-1083), it answers these messages with `error forbidden`, `details` `{ "reason":
"sessions_off" }` and the words of files-api.md §2.1, before anything of the session is read. The connection stays.

| Message | From a laptop | From a machine |
|---|---|---|
| `lease.request` | as ever with `kind: tui`; `acp` is refused | refused |
| `lease.renew`, `lease.release`, `session.state`, `session.register` | as ever | refused |
| `session.events`, `session.create_failed`, `session.trust_needed` | refused | refused |
| `session.ephemeral` | dropped, since it has no `id` | dropped |
| every other one | as ever | as ever |

- **A terminal's lease** comes in the `ack` of its `lease.request`. A session that another agent once went on with
  (handoff.md §13) does not hold it back: no such agent runs.
- **No order for a session leaves the router.** Its list is `session.create`, `lease.granted`, `session.prompt`,
  `session.set_mode`, `session.permission_response`, `session.elicitation_response`, `session.cancel`, `agent.sign_in`
  and `agent.sign_in_cancel`: it neither stores nor sends one, and one that is in a device's outbox already stays there
  after a `hello`. `lease.revoke`, `lease.revoke_cancel`, `lease.lost`, `session.upload_request` and `device.drain` go
  out as ever: a terminal's session needs them.
- **A device refuses these orders from any router**, a grant of `kind: tui` among them, with `error not_supported` and
  before anything on it changes: it stops, starts and signs in nothing. An `ack` would say that the work was accepted.
- **A machine hears nothing of an `agt_*` namespace:** no position in `welcome.heads`, no `sync.head` and no
  `lock.changed` (auth.md §12).

## 6. Viewer messages

| Type | Dir | Id | Fields | Semantics |
|---|---|---|---|---|
| `hello` | V→R | yes | `appVersion`; `topics`: [Topic]? | `welcome {replyTo, serverTime, protocol: 1, routerVersion, deploymentId, webSessionId, caps}` |
| `subscribe` | V→R | yes | `topics`: [Topic] | ack. Router immediately sends the current snapshot of each topic. |
| `unsubscribe` | V→R | yes | `topics` | ack |
| `session.subscribe` | V→R | yes | `sessionId`; `sinceSeq`: int ≥ 0 | ack `result: {lastSeq}`; then replay pages, then live events and `session.changed`. If `lastSeq − sinceSeq > replayMaxEvents` → `error replay_too_large` (load older pages over HTTP, files-api.md §10.4, then subscribe again). If `sinceSeq > lastSeq` or `sinceSeq` is below the oldest retained seq, the ack carries `reset: true`: the viewer drops its copy and replays from the oldest retained event (CR-27). At most `viewerMaxSessionSubscriptions` per socket (`error rate_limited`, IM-28). |
| `session.unsubscribe` | V→R | yes | `sessionId` | ack |
| `viewer.screen` | V→R | no | `sessionId`: string\|null, the session on the screen; `visible`: bool; `touchedAgoMs`: int, from the last touch of the page to this message | Kept with the socket and forgotten with it; no row, no answer. A push stays silent for what the owner looks at (push.md §2, §4). A router older than this message ignores it. |
| `sessions.changed` | R→V | no | `sessions`: [SessionSummary]; `removed`: [sessionId]; `requests`?: [SessionRequest], every session request that waits, for folder trust or for its device (files-api.md §10.3, D-453), or that failed and was not closed by its owner yet | Topic `sessions`. The first ones after subscribe = all non-archived sessions, split into messages of at most `sessionsChangedPageMax` summaries (CR-27). Snapshot pages carry `snapshot: {done}` (`done: true` on the last page); a client drops the sessions it holds that no page of a completed snapshot listed. Live changes carry no `snapshot`. `requests` is on the last snapshot page and on the live change of that list; absent, the list did not change. |
| `projects.changed` | R→V | no | `spaceId`; `projects`: [Project] (files-api.md §6.1); `kept`?: [KeptFolder], the closed folders of the space (files-api.md §6.2) | Topic `sessions` (D-386). All projects of one space, each time: for every space after subscribe, ahead of the sessions (not while the router cannot store a first list, state.md §17.3), and again whenever that list changed (a project found, moved, renamed, gone or back; not when only a `lastActivityAt` moved). It replaces what the client holds for that space. The sessions whose `projectId` changed with it follow in `sessions.changed`. |
| `status.changed` | R→V | no | `status`: DeploymentStatus (files-api.md §14.1) | Topic `status`; full snapshot each time. |
| `files.changed` | R→V | no | `namespace`; `seq` | Topic `files:<namespace>`. |
| `data.view_changed` | R→V | no | `spaceId` | Topic `files:<namespace>` of the workspace: `GET /v1/data` has something new (data-moves.md §3). |
| `files.conflict` | R→V | no | `namespace`; `path` (the conflict copy); `originalPath`; `deviceName`; `at`: int | Topic `status`. A commit created an entry with `conflictOf` (state.md §8); the page shows a notice. |
| `session.changed` | R→V | no | `session`: SessionDetail (§7.2) | For subscribed sessions, on any registry change. |
| `session.events` | R→V | no | `sessionId`; `events`: [CanonicalEvent]; `replay`: {`done`: bool}\|null | `replay` non-null for catch-up pages (≤ `eventsPageMax` events and ≤ `replayPageMaxBytes`); null for live events. |
| `session.ephemeral` | R→V | no | `sessionId`; `afterSeq`: int; `events`: [EphemeralEvent] | Live only. |

`Topic` = `sessions` \| `status` \| `files:<namespace>`. Viewers send no state-changing messages: prompts, approvals,
cancel, mode and machine actions use the HTTP API (files-api.md), which enforces Origin/CSRF.

**Without sessions of our own** (config.md §3) no title and no event of a session goes to a page. `session.subscribe` is
refused as in §5.1. The topic `sessions` still brings `projects.changed`, and after a subscribe one `sessions.changed`
with empty lists and `snapshot: {done: true}`, since a page waits for it; none comes after that. `session.changed`,
`session.events` and `session.ephemeral` never go out.

## 7. Shared shapes

Timestamps are integer epoch ms; ids per README §4.

### 7.1 SessionSummary

| Field | Type | Req | Values / notes |
|---|---|---|---|
| `sessionId` | string | yes | agent's session id; Claude: lowercase UUID; 1–128 chars `[A-Za-z0-9._:-]` |
| `agent` | string | yes | `claude` (future: `codex`, `gemini`, `opencode`) |
| `spaceId` | string | yes | |
| `cwd` | string | yes | session working directory relative to the space root (`""` = root), NFC |
| `title` | string\|null | yes | custom title > `ai-title` (agents.md §3.5) |
| `state` | SessionState | yes | `idle`\|`running`\|`awaiting_permission`\|`handoff`\|`paused`\|`error` (modes.md §3) |
| `pausedReason` | string\|null | yes | PausedReason (modes.md §3.2) when `state = paused` |
| `errorReason` | string\|null | yes | ErrorReason (modes.md §3.2) when `state = error` |
| `errorMessage` | string\|null | no | human text |
| `where` | string | yes | `laptop`\|`cloud`\|`none`: where it runs, or with no runner its place (modes.md §1, §3.1) |
| `kind` | string\|null | yes | `tui`\|`acp`: how the current/last runner drives it |
| `runnerDeviceId` | string\|null | yes | lease holder |
| `lease` | Lease\|null | yes | |
| `epoch` | integer | yes | current lease epoch; 0 = never leased |
| `lastHolderDeviceId` | string\|null | yes | holder of the latest epoch |
| `attached` | {`deviceId`, `kind`: `tui`, `wrapped`: bool, `since`: int}\|null | yes | a terminal has the session open |
| `queueLength` | integer | yes | queued prompts |
| `pendingInputs` | integer | yes | unresolved permissions + elicitations |
| `lastSeq` | integer | yes | last canonical event seq (0 = none) |
| `stateSync` | string | yes | `metadata`\|`partial`\|`full` (state.md §13.3); the session keeps the highest any registration reported (modes.md §4) |
| `stateBytes` | integer\|null | yes | local size of all session-state files (laptop report) |
| `pinned` | boolean | yes | opened or resumed through Lunafold (always synced) |
| `archived` | boolean | yes | hidden from the default list |
| `createdAt` | integer\|null | yes | |
| `updatedAt` | integer | yes | registry change time |
| `lastActivityAt` | integer | yes | latest transcript or event activity; of a session that is new to the router the `updatedAt` of its registration, so that an old one does not come before those of today (D-877) |
| `createdFrom` | string\|null | yes | `req_…` when created from the web page |
| `usage` | {`used`: int, `size`: int, `costUsd`: number\|null}\|null | yes | from ACP `usage_update` |
| `agentModeId` | string\|null | yes | ACP `currentModeId` (agent permission mode, not the deployment mode). While no device runs the session, viewers get a mode of `OWNER_YES_MODES` only as the owner's pick, else the mode in which the next reply from the web runs (modes.md §6.1); `lease.granted` always has the mode the router saw last |
| `registeredByDeviceId` | string | no | device whose `session.register` created the session; absent for web-created sessions (modes.md §5.3 rule c) |
| `canSwitchToLaptop` | boolean | no | `true` when the session's place is the cloud machine (modes.md §1), whatever keeps it from running there, and its home laptop is present: a bring-back ("Switch to laptop", files-api.md §10.7) would move it there now; absent means `false` (the router sends only `true`) |
| `continueOn` | string | no | while `state = paused`: the deviceId of the other device that would take the session now (modes.md §4.1): the machine for a session that waits for its sleeping laptop, the present home laptop for one that waits for the machine. A page offers "Continue on <its name>" (`POST /v1/sessions/{id}/run-on`, files-api.md §10.7). Absent when none would |
| `switchAtTurnEnd` | boolean | no | `true` while a move to the laptop waits for the running reply to end (a pending `turn_end` revoke with reason `bring_back`); absent means `false` (the router sends only `true`) |
| `moveAtTurnEnd` | string | no | the deviceId the owner picked, the machine or a laptop, while that move waits for the running reply to end (a pending `turn_end` revoke, modes.md §4.1); absent when none does |
| `canSetAgentMode` | boolean | no | `true` when `POST /v1/sessions/{id}/agent-mode` (files-api.md §10.9) would be taken now: the state is `idle`, `running` or `awaiting_permission`, and a device with capability `agent_mode` holds the session with an `active` `acp` lease and has reported in this epoch, or no device holds it and the device of its place (modes.md §1), asleep or not, has that capability and would run it over ACP; absent means `false` (the router sends only `true`). Changes of leases, places and capabilities push it |
| `wantedAgentModeId` | string | no | the mode the owner picked that no agent runs in yet (files-api.md §10.9); absent when none, and once `agentModeId` equals it. In `lease.granted` it is there until a reply started in the mode, also when `agentModeId` equals it, and for a laptop after a machine ran the session whenever the agent asks first in the session's mode (auth.md §4.4) |
| `terminalAsk` | string | no | `permission`\|`question`\|`plan`, only while the holder's last report is `awaiting_permission`, also when a move waits for the reply to end (`handoff` with `moveAtTurnEnd`): the holder's `terminalAsk` (§5). The answer can be given only in the terminal, on the device of `runnerDeviceId`, and a viewer says so; a value it does not know counts as `permission`; absent means none |
| `projectId` | string | no | the project of the folder the session was started in (state.md §17.4), which can be another one than the project around `cwd`; absent from a router older than projects, or one that could not store its first list yet (§17.3 there) |
| `conversationId` | string | no | the first session of the conversation, once its agent was changed (handoff.md §13), also on that first session itself; absent: the session is a conversation of its own |
| `continues` | string | no | the session before this one in the conversation |
| `continuedBy` | string | no | the session after this one: this one is not the current one, gets no lease and stands in no list. A viewer that opens it shows the current one. Only the router sets it |
| `agentChange` | object | no | `{agent, state: waiting\|starting\|failed, at, project?: true, error?: ErrorBody}`: a change of the agent that waits (for the running reply, for the owner to trust the folder, or for a server that stops, is off or starts), or that runs while the new agent has not answered (`project`: it gets the message once the project is ready there, environment.md §10.1); or the last one that failed, with its error, until the owner's next message, change or cancel |

### 7.2 SessionDetail

SessionSummary plus:

| Field | Type | Notes |
|---|---|---|
| `queue` | [QueuedPrompt] | in delivery order |
| `permissions` | [PendingPermission] | `{requestId, toolCall (ACP ToolCallUpdate), options ([ACP PermissionOption]), requestedAt, seq}` |
| `elicitations` | [PendingElicitation] | `{requestId, message, requestedSchema (ACP ElicitationSchema), toolCallId: string\|null, requestedAt, seq}` |
| `currentTurn` | {`turnId`, `startedAt`, `promptId`: string\|null}\|null | |
| `agentModes` | ACP SessionModeState\|null | `{currentModeId, availableModes}` |
| `availableCommands` | [ACP AvailableCommand]\|null | |
| `configOptions` | [ACP SessionConfigOption]\|null | |
| `trust` | TrustCard, optional | set while the session waits for the owner to trust its folder (`paused(trust_needed)`, files-api.md §10.3, D-348) |

### 7.3 Lease, ResumeFrom, Continuation, QueuedPrompt

| Shape | Field | Type | Req | Notes |
|---|---|---|---|---|
| Lease | `sessionId` | string | yes | |
| | `holderDeviceId` | string | yes | |
| | `epoch` | integer ≥ 1 | yes | +1 on every grant (modes.md §5) |
| | `kind` | `tui`\|`acp` | yes | |
| | `status` | `granted`\|`active`\|`revoking` | yes | modes.md §5.1 |
| | `grantedAt`, `expiresAt` | integer | yes | |
| ResumeFrom | `agentSeq` | integer | yes | commit seq of the agent namespace (`agt_claude`) the new runner must have applied |
| | `spaceSeqs` | {spaceId: integer} | yes | commit seqs of the space namespaces the runner must have applied |
| | `transcript` | {`version`: int, `size`: int, `contentId`: string}\|null | yes | entry of `sessions/<sid>/transcript.jsonl` at release; null = not in storage |
| TranscriptRef | `version`, `size`, `contentId` | int, int, string | yes | the stored `sessions/<sid>/transcript.jsonl`; the shape of `resumeFrom.transcript` too |
| | `deviceId` | string | no | who wrote this version. Only in the `transcript` of an answer to `lease.request`, which comes only to a computer, while Lunafold's own sessions are off and a conversation is stored (modes.md §6) |
| Continuation | `needed` | boolean | yes | true when a turn was cut and must continue |
| | `reason` | string | yes | `sleep`\|`lease_expired`\|`mode_change`\|`bring_back`\|`return_to_laptop`\|`self_fence`\|`resize`\|`shutdown`\|`owner`\|`agent_restarted`\|`input_timeout`\|`none` |
| | `turnState` | string | yes | `idle`\|`mid_turn`\|`awaiting_permission`\|`unknown` |
| | `turnId` | string\|null | yes | the cut turn |
| | `cutAt` | integer\|null | yes | |
| | `fromDeviceId` | string\|null | yes | |
| | `spaceComplete` | boolean | no | `false` when the releasing holder's space flush did not finish (handoff.md §2.1); absent = complete |
| | `pendingPaths` | [string] | no | first 100 of: the cut turn's touched space paths when the release flush did not finish, plus the paths the flush left as conflict copies, lock-blocked, without room or unsent (handoff.md §2.1 R4) |
| | `cutText` | string | no | only with `needed: true`: what the agent was writing when its reply was cut and keeps in no file (agents.md §1 `CutReply`), without secrets, its paths as tokens (state.md §15). At most `cutTextMaxBytes`: of a longer text the end, after `[...]`. The next holder gives it to the agent (handoff.md §11 rule 12). Routers pass it on and never read it |
| | `prompt` | QueuedPrompt | no | only with `needed`: the message whose reply was cut (D-604). The router fills it in for `lease.granted` and ignores one in a `lease.release`; `turnId` is then the reply that first began or waited with it (handoff.md §11 rule 2) |
| | `fromOs` | `darwin`\|`linux`\|`windows` | no | only with `needed: true`: the system of `fromDeviceId` (D-865). The router fills it in for `lease.granted` and ignores one in a `lease.release`; absent when it does not know that device any more (handoff.md §11 rule 13) |
| QueuedPrompt | `promptId` | string | yes | `prm_<ulid>` |
| | `deliveredEpoch`, `deliveredAt` | int | no (together) | set when a holder acked the delivery; the entry stays in the queue until a `turn.started` with its `promptId` is accepted; then the message stays with that reply (modes.md §7) |
| | `content` | [ACP ContentBlock] | yes | v1 viewers send `text` blocks; images as `image` with `uri: "lunafold-blob:<sha256>"` and `data: ""` (COULD) |
| | `from` | {`kind`: `web_session`\|`device`\|`admin`, `id`: string} | yes | |
| | `queuedAt` | integer | yes | |
| | `state` | `queued`\|`delivering` | yes | delivered prompts leave the queue |

### 7.4 SessionSnapshot (runner → router, last value wins)

`{ "usage": {used, size, costUsd}|null, "agentModes": ACP SessionModeState|null, "availableCommands": [ACP AvailableCommand]|null,
"configOptions": [ACP SessionConfigOption]|null, "title": string|null }`. Omitted fields are unchanged; `null` clears.
`agentModes` is the `modes` of the agent's `session/new` or `session/resume` result, with `currentModeId` kept current
by `current_mode_update` and by the modes the runner sets (`session.create`, `session.set_mode`, after a
`session/resume`: agents.md §2.4).

### 7.5 SessionRegistration (device → router)

| Field | Type | Req | Notes |
|---|---|---|---|
| `sessionId`, `agent`, `spaceId`, `cwd` | as SessionSummary | yes | `cwd` relative; sessions whose cwd is outside every space are never registered. The first one the router gets counts as the folder the session was started in, which names its project (state.md §17.4), unless `startCwd` says otherwise |
| `title` | string\|null | yes | |
| `createdAt` | integer\|null | yes | first record timestamp |
| `updatedAt` | integer | yes | transcript mtime |
| `kind` | `tui`\|`acp` | yes | how it was last driven on this device |
| `attached` | {`kind`: `tui`, `wrapped`: bool, `pid`: int\|null}\|null | yes | null clears attachment. After each `welcome` a device registers again every session that a terminal has open there, also when nothing changed, and only those (D-606): the router may have cleared the attachment since |
| `stateSync` | `metadata`\|`partial`\|`full` | yes | what this device has uploaded. A session it just made registers as `full` before anything is up; the router looks in its index before it relies on it (modes.md §4, D-605) |
| `stateBytes` | integer\|null | yes | |
| `behind` | boolean | no | only `true`: this device has a part of the session that the router lacks, the end of its conversation or files of its project (state.md §2.5). The router takes it from the device that ran the session last, or registered one that never ran, and asks that device before another one gets the session (modes.md §4). A registration of that device without it says that everything is there, and it says so only after it looked at the session's file: until a pass has looked, a file that is another one than at the last look is `behind` (after a start, a wake or a break in the connection). The router also sets it by itself when a terminal's lease ends in the middle of a reply. A commit of the conversation by that device ends it, and so does a person who sends the message again on another computer (`anyway`, modes.md §5.5, §6). A device does not say it of a session whose `stateSync` is `metadata`: that already says that the rest is on its computer alone |
| `filesOnly` | boolean | no | only `true`, and only beside `behind`: what the router lacks is files of the project alone, and it has the whole conversation. Another agent that starts on this device then reads the conversation at once (handoff.md §13); any other device waits as for `behind`. While Lunafold's own sessions are off it refuses no terminal (modes.md §6) |
| `requestId` | string\|null | no | answers `session.create` |
| `startCwd` | string | no | relative as `cwd`: the folder the session was started in, when `cwd` is in a folder below it (agents.md §3.1) |
| `trust` | FolderTrust | no | what the folder's own files can run (agents.md §3.9): the list that a `session.create` started with, an empty one too, on its `requestId`'s registration; on a laptop also the list of a folder the agent itself trusts there, on the newest session of that folder (D-345). The router takes no other list (files-api.md §10.3, D-349). |

`FolderTrust` = `{items: [TrustItem {group, name, digest, root?}] (≤ trustItemsMax), agentTrusted: bool}`; a router
counts an item of a group it does not know under `more`. `root` stands only on an item of group `values`: the project's
folder in the space (values.md §5.6). `TrustGrant` (`trust` of `session.create` and `lease.granted`) =
`{items: [sha256] (≤ trustGrantItemsMax), known: bool}`: the digests of the router's records that count for the
receiving device, and whether the session's folder or a parent has a record; absent when the space has none for that
device, which means neither (files-api.md §10.3).

### 7.6 DeviceRuntimeStatus

`{ "sync": { "state": SyncState (config.md §3), "namespaces": [ { "namespace", "appliedSeq": int, "pendingUploads": int,
"pendingDownloads": int, "lastError": ErrorBody|null, "waiting"?: SyncWaiting, "state"?: SyncState, "lastSyncAt"?: int, "projects"?: [path],
and the fields of SyncDetails (config.md §3) } ], "guards": [LocalGuard] }, "agents": [AgentAuthStatus], "diskFreeBytes":
int|null, "uptimeS": int, "warnings": [Warning] }`. `warnings` are the device's current warnings (files-api.md §3.2 codes,
§4 shape); `GET /v1/status` shows them. While a device makes its first copy of a space, as a computer that just joined
does, its state is `syncing`, `pendingDownloads` counts the files still to come, and `lastError` says nothing of the time
before the router answered.

What the states and the counts mean is in config.md §3 (D-680). `state`, `lastSyncAt` and SyncDetails are absent from a
device of before that rule: its `idle` proves nothing. `sync.state` is the first of its namespaces' states in the order of
config.md §3. A report stays 1 KiB under `eventPayloadMaxBytes`: a device leaves out `problems` before anything else, then
`warnings`, and `problemCount` stays. The times are on the router's clock: a device whose own clock is off moves them by
whole minutes, but for `waiting.until`, which the router had told it.

`projects` are the projects that a server has, sorted (server-projects.md §6). Absent: it has the whole linked folder, as
every computer does. Empty: it has none yet. A device never leaves it out for want of room. The router keeps it in the
device's row and not with the socket, and a report with another list is stored at once. A space that a report does not
name keeps its list.

**When a report goes out** (D-683). Within `deviceStatusMinIntervalMs` after a change of anything but a count: a state, an
error, a pause, a problem, a held delete, a warning, a sign-in, and also a folder that is level again at another
`appliedSeq`, or that has something to send after it had nothing. A change of counts alone (`pendingUploads`, `pendingDownloads`, `oldestPendingAt`, the numbers in `waiting`,
free disk) goes out at most every `deviceCountsIntervalMs`. The router takes the newest report always, however soon it
comes, and keeps it in memory. It stores the device's row at once when something but a count changed, where a change
between `idle` and `syncing`, `lastSyncAt` and `appliedSeq` are counts too; at most every `deviceReportSaveIntervalMs`
while only counts move; at most every `deviceSeenSaveIntervalMs` when nothing did; and when the socket closes. So a device
at rest costs at most one row an hour, and one that syncs without a break at most sixty. When the report came, and what
the router needs of it to say whether the device is level, stay with the socket, so they are still known after the object
slept. A report that counts nothing to fetch while its `appliedSeq` is behind the router's lost a hint: the router sends
that namespace's `sync.head` again, once for each report.

`SyncWaiting` = `{ "bytes": int, "files": int, "for": "room"|"day", "until"?: int, "names"?: [path], "more"?: int }`: the first copies that wait on this
device (state.md §2.5), with the size and the number of their files on its disk. `for` is why: the router has no room
for them, or its free day is used up; `until` is when that day ends, only with `day`. It is absent when nothing waits.
`names` are the largest of what waits, at most `syncProblemsMax`: a project by its folder, `""` for files directly in the
linked folder. `more` counts the others (D-1408).
What waits counts in `pendingUploads` too, and is no `lastError`. A router passes it on in `storage.waiting`
(files-api.md §14.1).

`"hardware"?: Hardware` is what the device is made of, computers too (D-610).

`"power"?: PowerReport` is a server's plan and what its host allows, `"powers"?: [PowerAdopted]` the servers that a laptop
has adopted, at most 100 and all of them each time (power.md §10.1). The router checks every field by its pattern in
`power.json`, and never cuts one: half an id is the id of another server. A report with a wrong field is dropped whole,
of `powers` only that entry. A `device.status` without `power` keeps the last report, since a runner that has just
started has not read its host yet, and so does one without `powers`: an empty list says that there is none.

`"restore"?: RestoreReport` is what is back on a computer that joined (state.md §13.8, D-881): `{ "state":
"coming"|"go_on"|"work_here"|"everything", "projects"?, "sessions"?, "setup"?, "tools"?, "ready"?: RestoreCount,
"restBytes"?: int, "leftMs"?: int, "last"?: { "sessionId", "here"?: true }, "cannot"?: true }` with `RestoreCount` = `{
"here": int, "all": int, "bytes": int }`, `bytes` those still to come. The counts are absent until the computer read the
router's lists, `leftMs` (the time of the downloads) while the speed is not steady and once only installs are left.
`ready` counts the projects whose tools and packages are here (D-905), and is absent where nothing is made ready.
`restBytes` are the subagent files, and `last` is the newest session that can come, `here` when what it needs to go on
is on the disk. `cannot` says that something stays away, which `lunafold back` names on that computer: `everything` is
then everything that can come. A computer sends the report with every `device.status` until everything was back once,
that one included, and never again; the first computer of a router never does. A router keeps the last one, and one that
says `everything` for `restoredShownMs`, drops a report with a wrong field
whole, and shows it on the device (files-api.md §12). It tells pages at most every `powerProgressMinMs` when only
a count moved, and at once when the state changed. An older router ignores the field.

`Hardware` = `{ "cpus"?: int, "cpuModel"?: string, "memoryBytes"?: int, "diskBytes"?: int, "gpus"?: [ { "model": string,
"vramBytes"?: int } ], "xcode"?: true }`. A field that is absent is not known, or there is none of it; with no field at
all there is no `hardware`.

| Field | What it says | Limit |
|---|---|---|
| `cpus` | the CPUs that programs here can use: a container's limit counts, half a CPU as a whole one | 1 to `hardwareCpusMax` |
| `cpuModel` | the processor's name | text |
| `memoryBytes` | the memory that programs here can use: a container's limit counts | 1 to `hardwareBytesMax` |
| `diskBytes`, `diskFreeBytes` | the size of the disk that holds the linked folder, and what is free on it for the agent's user; a full disk has 0 free | to `hardwareBytesMax` |
| `gpus` | each graphics card from NVIDIA, AMD or Intel that programs here can compute on (below), by its maker's own name (`NVIDIA GeForce RTX 4090`, `AMD Radeon RX 7900 XTX`), and its memory | at most `hardwareGpusMax`, NVIDIA's first, then the others with the most memory first, never an empty list; `vramBytes` as `memoryBytes` |
| `xcode` | Xcode is installed | only `true` |

**Which cards are named** (D-1165, D-1167). One that a program on this device can compute on now:

| Maker | Windows | Linux |
|---|---|---|
| NVIDIA | what `%SystemRoot%\System32\nvidia-smi.exe` lists | what `nvidia-smi` lists, from `/usr/bin` or, under WSL, `/usr/lib/wsl/lib` |
| AMD (PCI `1002`) | an adapter of Windows' display kernel that renders, is neither software nor an indirect display, and says its own memory | a PCI device of class `03` or `1200` with the driver `amdgpu`, where `/dev/kfd` and its render node below `/dev/dri` are there and the kernel lists the card as one that computes: a `/sys/class/kfd/kfd/topology/nodes/*/properties` that can be read and has the number of that node (`drm_render_minor`) |
| Intel (PCI `8086`) | as AMD | a PCI device of class `03` with the driver `i915` or `xe`, not on bus `0000:00`, where the built-in one sits, whose render node is below `/dev/dri` |

A card whose memory is known and less than `hardwareCardMinBytes` is not named: that is the graphics built into a
processor. One to which the owner gave more counts. An NVIDIA card that `nvidia-smi` does not list, any other maker and
every virtual display are not named. Linux has no file with the memory of an Intel card, so `vramBytes` is absent there.
A name of `nvidia-smi` without its maker, as older drivers write it, gets `NVIDIA` in front. Without a name from the
system a card is `AMD graphics card` or `Intel graphics card`. Whether this user may open the card is not looked at: on
Debian and Ubuntu that takes the group `render`. A Mac names no card: `cpuModel` says its chip. No card, or one that is
not named, keeps a computer from nothing.

**A card's short name** is the same in the tool `machines`, in `lunafold machines` and in the web app (D-1166).
`(R)`, `(TM)`, `®`, `™` and the word `GeForce` go, and so does `Graphics` at the end when a number stands before it. The
tool keeps the maker (`AMD Radeon RX 7900 XTX`), since that decides which packages a training needs. The other two leave
it out (`Radeon RX 7900 XTX`), but not where nothing else names the card (`Intel Graphics`). `contracts/card-names.json`
has the examples that every program is tested with: the model, the name with its maker, the name without.

`"gpu"?: GpuReport` is the setup of a server's graphics card (machine.md §7.11, D-974): `{ "state":
"setting_up"|"restarting"|"ready"|"restart"|"unavailable"|"off", "reason"?: string, "maker": "nvidia"|"amd", "card":
string, "count": int, "memoryMb"?: int, "driver"?: string, "cuda"?: int, "line": string, "restart"?: "now"|"owner",
"at": int }`. `hardware.gpus` says what programs can reach now, `gpu` how far the setup is. It is absent from a
computer, from a server without a GPU, and while nobody knows: a state from before the last start of the server counts
as not known. So a `device.status` without `gpu` takes the last one away. `restart` is there only with the state
`restart`. `line` is one of the lines of machine.md §7.2 and §7.11, at most `gpuLineMaxChars` printable ASCII
characters; `card`, `reason` and `driver` have the patterns of the schema. `at` is since when it is so. A reader takes a
state that it does not know as `unavailable`.

`"ports"?: [ListeningPort]` comes from a machine with capability `ports`: what listens there now, at most `portsListMax`
(§7.8, machine.md §1.9). It is absent while the runner has not read it yet, and as with `gpu` such a report takes the
last list away. The router lists a port with a wrong label without that label.

A text has 1 to `hardwareTextMaxChars` characters (Unicode code points), none of them a control or format character or a
line break (categories Cc, Cf, Cs, Zl, Zp): the device puts a blank for each, joins blanks and cuts the rest. A number
over its limit is left out, since some network disks report more than there is.

The device reads its hardware once for each process, in the background: nothing waits for it, and a `device.status`
before it is read goes without, so the router shows the last one. Nobody asks the owner for anything, and no program runs
for it but `nvidia-smi`, from a folder of the system, for at most `hardwareReadTimeoutMs`. All else comes from the
system's own lists; those of its cards get the same time, beside it. A disk has `diskReadTimeoutMs` to say its size, and
what is free. The router checks every field again (files-api.md §12).

A machine that holds no lease may send `device.status` every `deviceStatusIdleIntervalMs`, and at once when it finds other
warnings, sign-ins, leases, programs (power.md §11.5) or jobs (jobs.md §10), or another plan, when something begins or
ends to wait (`waiting`), and when its file sync has other news than a count (above): after a pull it is level again at
once. It goes on looking at the sign-ins as often as with a lease: a sign-out there tells it nothing.

**A machine without work** (D-612) may also let hints wait, `sync.head` and the entries of `welcome.heads`. A space's
hints lead to a pull at most every `machineSpaceIdlePullIntervalMs` while no session of that space has a lease or starts
there, and those of the agent state at most every `machineIdlePullIntervalMs` while no session at all does: a permission
that the owner takes back is for an agent that runs, too. The first hint after a quiet time passes at once, and so does
the first one of each namespace after a reconnect. The newest hint that waits always leads to a pull when its time comes.
**A session never starts on what waits:** before its agent starts, after a grant and after a `session.create`, the
machine lets the hints of its space and of the agent state go, and waits until the newest one it knows is applied. A
grant alone does not do that: it names the seqs of the last release, which can be older, as does the `handoverFrom` of a
`session.create` (handoff.md §13), and any other `session.create` names none. That wait ends after `handoffSyncStallMs`, and then the session starts with what is there. A new session in a
folder that its agent does not trust by itself waits on while files come, and only that time without any progress ends
its wait: the owner is asked about all of them, once (environment.md §10.4, D-968). What programs on the machine write
goes up at once, as always. Computers let no hint wait.

`"jobs"?: [JobRef]` comes from a device with the capability `jobs`: the whole list of the commands that it keeps, those
that wait or run and those that ended, at most `jobsReportMax` (jobs.md §10). An empty list says that there is none. It
is absent until the device read its jobs once: the router then keeps the last list and says that it is an old one.

`"keptHere"?: int` comes from a computer with the capability `keep_here`: how many folders it keeps that the router has no row
of. The number is all that the router learns of them (keep-here.md §5). Nothing else in the report names a kept folder, a
file, a session or a command of one. A report without it takes the last number away.

`jobs`: [JobElsewhere] in `lease.granted` (§5), those of the granted session on other devices, is not switched on: no
router sends it yet.

### 7.7 PathProfile

`{ "home": string, "spaces": {spaceId: absolute path}, "tmpRoot": string (Claude temp root, e.g. "/private/tmp/claude-501"),
"claudeConfigDir": string, "uid": int }` (state.md §15). On Windows the paths look like `C:\Users\sam\dev`, the temp
root has no uid (`…\Temp\claude`) and `uid` is 0 (D-420). The router keeps the one of a laptop's newest `hello`. From
the primary laptop's `home` and `spaces` it tells a new computer where the folder goes, below its home folder (auth.md
§4.7).

### 7.8 Ports and forwards

`ListeningPort` = `{ "port": 1–65535, "program": string|null, "spaceId": string|null, "cwd": string|null }`: a port of a
machine that a program of the agents' user listens on and a forward can reach. `program` is the name of the program's
file (`node`, `python3.13`), 1 to 32 characters of `[A-Za-z0-9._+-]` (a longer name is cut), null when unknown.
`spaceId` and `cwd` are the space and the folder in it that the program runs in, as in SessionSummary; both null outside
every space. So a page finds the ports of a session by its folder. All three are labels: nothing is decided by them.

| `Forward` field | Type | Notes |
|---|---|---|
| `forwardId` | string | `fwd_<ulid>` |
| `machineId`, `port` | string, 1–65535 | the machine and its port |
| `deviceId` | string | the laptop that listens; one forward per (laptop, machine, port) |
| `localPort` | 1–65535\|null | the port on that laptop, `http://localhost:<localPort>`; null until it listened once |
| `state` | `waiting`\|`opening`\|`open` | §12.1; a reader treats an unknown value as `waiting` |
| `createdAt` | int | |

`PortsStatus` = `{ "machines": [ { "deviceId", "name": string, "online": bool, "ports": [ListeningPort]|null } ],
"forwards": [Forward], "pausedUntil": int|null }`: every machine of the deployment, with `ports: null` while it is not
online (modes.md §2) or does not say (a runner without capability `ports`, or one that has not read them yet), every
forward, and the time until which forwarding is paused (§12.5).

## 8. Session events

### 8.1 Canonical vs ephemeral

- **Canonical events** are the session's history. They are persisted in the DO's per-session log, numbered by `seq`
  (integer, starts at 1, **gapless**: each newly inserted canonical event gets the next number; duplicates consume none),
  retained `sessionEventRetentionDays` after the session's last activity, served by replay and history pages.
  Only the **lease holder** (or the router itself) emits them, from the transcript tailer (agents.md §3.3) and the runner
  (turns, permissions, elicitations). Transcript changes that arrive by sync are never re-emitted by non-holders.
- **Ephemeral events** are the typing effect: ACP `session/update` notifications relayed live while the turn runs, and
  for a turn in a terminal the lines its Claude shows (§8.6 "Live text of a terminal turn"). They
  have no `seq`, are never written to SQLite, are kept only in a per-session in-memory ring (`ephemeralBufferMaxEvents`,
  `ephemeralEventTtlMs`, lost on DO hibernation) so a viewer that subscribes mid-turn sees the current partial message,
  and are superseded by canonical events (§8.6).

### 8.2 CanonicalEvent

| Field | Type | Req | Notes |
|---|---|---|---|
| `seq` | integer ≥ 1 | yes (router) | absent in CanonicalEventInput |
| `eventKey` | string | yes | ≤ 256 chars, `^[a-z]+:[^\s]{1,250}$` (§8.4) |
| `type` | EventType | yes | §8.3 |
| `ts` | integer | yes | transcript record `timestamp` (parsed to ms) or emit time |
| `deviceId` | string | yes | emitter; `router` for router-generated events |
| `epoch` | integer | yes | emitter's lease epoch (router events: the current epoch) |
| `contentHash` | string | yes | lowercase hex SHA-256 of the UTF-8 bytes of `data` as the emitter serialized it |
| `data` | object | yes | per type; serialized size ≤ `eventPayloadMaxBytes` (§8.7) |

`CanonicalEventInput` (what devices send in `session.events` and what the adapter's `Tail` returns) is CanonicalEvent
without `seq`, `deviceId` and `epoch`: the router assigns `seq`, takes `deviceId` from the connection and `epoch` from
the message.

### 8.3 Event types and `data`

| `type` | `data` fields | Emitted by |
|---|---|---|
| `acp.update` | `update`: ACP SessionUpdate (stable variants); `source`: `transcript`\|`runner`; `promptId`: string\|null (the Lunafold prompt this user message carries; the tailer always leaves it null and the `EventSink` fills it in from a prompt it delivered whose transcript copy it has not sent yet, oldest first (the tailer often reads the record after the turn ended; the device keeps these prompts in its state directory, so a process restarted on it still fills them in, and so does its next lease of the session when no other device had it since: a lost lease leaves copies behind, D-450), recomputing `contentHash`, IM-20); `recordUuid`: string\|null; `truncated`: Truncation\|null | tailer (most); runner promotes the turn-end `usage_update`, `current_mode_update` and the message that the agent keeps in no file (`cut:`, §8.4) |
| `turn.started` | `turnId`: `trn_<ulid>`; `promptId`: string\|null; `source`: `viewer`\|`terminal`\|`continuation`; `prompt`: [ACP ContentBlock]\|null (null for `terminal`). A reply that goes on with the message of a cut reply has the source `continuation` and names it in `promptId`; for a message that is sent again `prompt` is null, since viewers have it (handoff.md §11 rules 2 and 7); `scheduled`?: `true` when a schedule or a loop of the agent started the reply, not the owner (push.md §1); `waits`?: the prompt that waits until its project is ready (environment.md §10.1): `promptId` is null then, the prompt stays in the queue (modes.md §7), and the same event comes again with it as `promptId` and without `waits` once the agent gets it; `truncated`?: Truncation | runner / daemon (UserPromptSubmit hook) |
| `turn.ended` | `turnId`; `stopReason`: TurnEndReason; `error`: ErrorBody\|null | runner / daemon (Stop, StopFailure, Interrupt hooks) / router (`handoff`, `lease_lost`) |
| `permission.requested` | `requestId`: `per_<ulid>`; `toolCall`: ACP ToolCallUpdate; `options`: [ACP PermissionOption]; `source`: `acp`\|`tui_hook`; `truncated`?: Truncation | runner / daemon |
| `permission.resolved` | `requestId`; `outcome`: ACP RequestPermissionOutcome; `by`: `viewer`\|`terminal`\|`runner`\|`router`; `principal`: {`kind`, `id`}\|null | router (viewer answers, cancellations at handoff), daemon (`terminal`: the hook does not see the chosen option, so `outcome` is `{outcome: cancelled}`) |
| `elicitation.requested` | `requestId`: `eli_<ulid>`; `message`; `requestedSchema`: ACP ElicitationSchema; `toolCallId`: string\|null; `truncated`?: Truncation | runner |
| `elicitation.resolved` | `requestId`; `response`: ACP CreateElicitationResponse; `by`; `principal` | router |
| `handoff` | `from`: {`deviceId`, `where`}\|null; `to`: {`deviceId`, `where`}; `epoch`; `reason`: GrantReason; `continued`: bool | router at grant |
| `session.error` | `error`: ErrorBody (`code`: an ErrorReason; `insufficient_storage` with `details {limitName: machineSpaceMaxPercent, spaceId}` for a space too large for the machine, modes.md §3.2) | runner / router |
| `retract` | `eventKeys`: [string] (1–1000); `reason`: `transcript_rewritten`\|`transcript_truncated`\|`superseded` | tailer |

`TurnEndReason` = ACP StopReason (`end_turn`\|`max_tokens`\|`max_turn_requests`\|`refusal`\|`cancelled`) \| `error` \|
`interrupted` \| `handoff` \| `lease_lost` \| `unknown`. `Truncation` = `{ "originalBytes": int, "ref": { "sha256": string,
"size": int, "contentType": "application/json" } }`. `acp.update` always carries `truncated` (null when nothing was cut);
the other types carry it only after offloading (§8.7).

Allowed `update.sessionUpdate` values in canonical events: `user_message_chunk`, `agent_message_chunk`,
`agent_thought_chunk`, `tool_call`, `tool_call_update`, `plan`, `current_mode_update`, `session_info_update`,
`usage_update`, `compaction_update`, `compaction_summary_chunk`, `notice`. Others (e.g. `available_commands_update`,
`config_option_update`) go into SessionSnapshot, not the log. Viewers render unknown variants as nothing.

### 8.4 Event keys (stable, machine-independent)

Keys follow the ids the ACP adapter emits identically live and in replay (DESIGN §16 item 8; acp.md §2 "messageId"):
assistant `message.id`, user record `uuid`, `tool_use` id. All hashes below are lowercase hex SHA-256 over the UTF-8
bytes of the **logical** (tokenized, state.md §15) transcript line without its trailing newline, so every machine
computes the same key.

| Source | `eventKey` | ACP update |
|---|---|---|
| assistant `text` block | `msg:<message.id>:<n>` | `agent_message_chunk` {content text, messageId = message.id} |
| assistant `thinking` block | `msg:<message.id>:<n>` | `agent_thought_chunk` |
| user prompt record (not meta, not tool_result, not compact summary) | `msg:<record.uuid>:<n>` | `user_message_chunk` {messageId = record uuid} |
| assistant `tool_use` block | `tool:<tool_use.id>` | `tool_call` {toolCallId = tool_use.id} |
| user `tool_result` block | `tool:<tool_use_id>:result` | `tool_call_update` {status completed\|failed} |
| `TodoWrite` tool_use | `plan:<tool_use.id>` | `plan` {entries} (in addition to the `tool:` event) |
| `system` `compact_boundary` | `compact:<record.uuid>` | `compaction_update` {compactionId = uuid, status `completed`} |
| user record with `isCompactSummary` | `compact:<boundary uuid>:summary` | `compaction_summary_chunk` |
| `ai-title` / `custom-title` | `title:<sha256(line)[0:16]>` | `session_info_update` {title} |
| `permission-mode` record | `mode:<sha256(line)[0:16]>` | `current_mode_update`; the router takes the session's mode from it only while no `acp` lease is held |
| `system` subtypes `informational`, `api_error`, `local_command`, interrupt markers | `sys:<record.uuid>` | `notice` |
| turn-end usage (runner) | `usage:<turnId>` | `usage_update` |
| the last message of a reply, when the agent keeps it in no file (runner, agents.md §1 `CutReply`, D-571): it was cut, or the agent answered by itself | `cut:<messageId>`, the id of its live chunks. No transcript holds it, so no tailer retracts it | `agent_message_chunk` {content text, messageId} |
| turn start / end | `turn:<turnId>:start`, `turn:<turnId>:end` | — |
| permission | `perm:<requestId>`, `perm:<requestId>:resolved` | — |
| elicitation | `elic:<requestId>`, `elic:<requestId>:resolved` | — |
| handoff | `handoff:<epoch>` | — |
| turn time-limit notice (runner, modes.md §11) | `notice:<turnId>` | `notice` |
| mode set by `session.set_mode` (runner, §5) | `mode:<sha256("<message id>:<agentModeId>")[0:16]>`, the `id` of the `session.set_mode` message (for Accept edits after a plan, agents.md §2.4, the question's `requestId`): a message sent again gives the same key, each change its own | `current_mode_update` |
| mode set after `session/resume` (runner, agents.md §2.4, D-343), when it is not the lease's, or when the owner's yes ended (modes.md §6.1) | `mode:<sha256("resume:<ulid>:<agentModeId>")[0:16]>`, a new ULID for each set | `current_mode_update` |
| mode the agent changed by itself (runner) | `mode:<sha256(update JSON)[0:16]>` | `current_mode_update` |
| refused `session.set_mode` (runner, §5) | `notice:<message id>` | `notice` {severity `warning`, title `Mode not changed`, description} |
| a cut reply goes on in a folder that lists something nobody trusted there (runner, agents.md §3.9, D-345) | `notice:trust:<sha256(the new digests, sorted, one per line)[0:16]>`: a session says the same news once | `notice` {severity `info`, title `New in this folder`, description names it: "1 hook (PostToolUse)."} |
| an agent starts without the project's values (runner, values.md §6.5, D-784) | `notice:values:<sha256(the description)[0:16]>`: a session says the same news once | `notice` {severity `info`, title `This session is missing .env values`, description says why and what helps} |
| a machine makes the session's project ready before a message or a cut reply (runner, environment.md §10.3, D-790) | `notice:ready:<id>:begin`, `notice:ready:<id>:end`, `<id>` the turn's id, or `e<epoch>` for a cut reply | `notice` {severity `info`, title such as `Getting shop ready`, `shop is ready`, description} |
| error | `err:<ulid>` | — |
| retract | `retract:<ulid>` | — |

`<n>` = 0-based ordinal of the block among the blocks of the same kind group (`text`+`thinking` for assistant; `text`+
`image` for user) of that message id, counted in file order across all records sharing the id. Subagent and workflow
transcripts are not turned into events in v1 (their parent `Agent`/`Task` tool call is). The full record-to-update mapping
is agents.md §3.3.

### 8.5 Idempotent insert (router)

For each CanonicalEventInput with key K and hash H, under the fencing check (modes.md §5.3; router events skip it):

1. If K's latest event exists, is not retracted, and has hash H → duplicate: return its `seq`; nothing is broadcast.
   The same holds for an `acp.update` whose `data` equals the latest's apart from a null `promptId` where the latest
   has one: a later holder re-sending the record cannot know the prompt another device delivered (IM-20).
2. Otherwise append it with the next `seq` and broadcast. A same-key event with a different hash **replaces** the
   earlier one for rendering.
3. `retract` marks its `eventKeys` retracted (the earlier events stay in the log); a later insert of a retracted key is
   appended as new.
4. `permission.requested` / `elicitation.requested` add a pending entry; `*.resolved` (router-generated) removes it.
   `turn.started` / `turn.ended` maintain `currentTurn`. A `*.resolved` from a device for a question that has its end
   already is a duplicate: the answer is the seq of that end (D-607).

Viewers keep a render map keyed by `eventKey`: a later event with the same key replaces the earlier one; `retract`
removes keys; ordering on screen follows the seq of the **first** insert of a key, but for records that come late. The
tailer reads them after the reply has ended, and after the next message when that one waited in the queue. So a record
of the transcript (`source: transcript`) goes before the first `turn.started` or `turn.ended` that its device sent
before it and whose `ts` is later than its own (D-916). A prompt shows once: viewers show a `turn.started` prompt and
hide the transcript copy of a viewer prompt (the `acp.update` user message carrying its `promptId`) and, for a
`turn.started {source: continuation}` without a `promptId`, one `promptId`-less user message with the same text. A
message that is sent again shows no second time: its copy in the conversation, with the sentence of handoff.md §11 rule
7, carries the `promptId` too, and so does the copy of a continuation prompt whose `turn.started` names a message. A
`turn.started` with `waits` shows that prompt's words, and they stay where they stood first: a later turn with it as
`waits` or `promptId`, after a move above all, shows none (D-789). While the prompt waits for a machine in
`SessionDetail.queue` again, viewers show it there alone, with the other messages that wait. When neither the queue nor
`currentTurn` has it any more and its last turn only waited and ended with `handoff` or `lease_lost`, the owner took it
out: viewers show its words no more (D-967). Neither such an end nor the interrupt marker after it shows a line, as
there was no reply to stop. A move shows as one marker, the `handoff` event, which says where the session went. A turn
that a move, a sleep or a drain cut (`turn.ended {stopReason: handoff}`, sent right after the cancel, handoff.md §2.1
R2) shows its end once, after its last record: viewers place it just before the next `handoff` or `turn.started` (the
turn's remaining records come in the holder's final flush, R4, before the release, so before the grant's `handoff`). The
cut's interrupt marker, the newest interrupt notice (agents.md §3.3) since the cut turn's `turn.started`, is not shown;
an interrupt by the owner still is. A `turn.started {source: continuation}` prompt is Lunafold's, not the owner's:
viewers show it as a note that opens to its text. A `cut:` message comes after the records of its turn. When the
interrupt notice of the same turn stands right before it, viewers show the message first: the agent wrote it before the
owner stopped it.

### 8.6 EphemeralEvent and supersede rules

`EphemeralEvent` = `{ "n": int (per sender connection and session, starts at 1, +1 per event), "ts": int, "update": ACP SessionUpdate | TerminalLiveUpdate }`.
Allowed variants: `agent_message_chunk`, `agent_thought_chunk`, `tool_call`, `tool_call_update`, `plan`, `usage_update`,
`current_mode_update`, `session_info_update`, `notice`, `compaction_update`, `compaction_summary_chunk`.

Viewer rules: append chunks per (`messageId`, variant) into a live buffer; a canonical `acp.update` with the same
`messageId` and variant drops that buffer; a canonical `tool:<id>` / `tool:<id>:result` drops ephemeral state for that
`toolCallId`. After `turn.ended` the ephemeral state of the turn stays until its canonical events are there: all of it goes
2 s after the first of them, and after `webRecordsWaitMs` at the latest; 2 s after the end when no message and no tool
call waits. When the next turn starts before that, it stands above that turn's message, no longer as text being written
(D-916). The runner coalesces chunks and sends at most one `session.ephemeral` per session per
`ephemeralFlushIntervalMs`. The device's own secrets (§8.7) are replaced in the joined text, and an end that could be the
beginning of one waits for the next chunk of its message, whatever comes in between: the canonical event of a message that
is over has it. An ephemeral event that does not fit in one frame (`wsMessageMaxBytes`) is dropped.

**Live text of a terminal turn** (D-145). A plain `claude` in a terminal (lease kind `tui`) sends no ACP updates. Its
live text comes from Claude Code's `MessageDisplay` hook (agents.md §4.1), which gives the lines of an assistant
message as the terminal shows them, with an id of its own that is not the transcript's message id. `update` of such an
ephemeral event is one of two kinds that are Lunafold's, not ACP's (`TerminalLiveUpdate`):

- `{ "sessionUpdate": "terminal_message_chunk", "messageId": <hook message_id>, "content": { "type": "text", "text" } }`:
  viewers append `text` to a live buffer of that `messageId` and show it as the agent's message being written.
- `{ "sessionUpdate": "terminal_message_end", "messageId", "canonicalMessageId" }`: the canonical `agent_message_chunk`
  whose `messageId` is `canonicalMessageId` carries that live message. From then on the buffer counts as that
  message's: the canonical event drops it by the rule above, at once when it is already in. The device sends the end
  ahead of that canonical event and no later chunk of that `messageId`; a viewer ignores one that still arrives.

The device finds the pair by the text: a transcript `agent_message_chunk` ends the oldest live message whose text it
starts with, or that starts with its text (a message of several text blocks). The device remembers a bounded number
of live messages, the newest of the sessions that showed text last; one it no longer remembers gets no end. A live
message that no canonical event ended goes with the turn, like all ephemeral state. A viewer that
does not know these kinds ignores them and shows each message of a terminal turn when it is complete. Limits: the
text comes in whole lines, as the terminal shows them, not in tokens; a terminal turn's thoughts, tool calls and tool
results have no live form and show when their transcript record is complete; hooks installed before D-145 lack the
`MessageDisplay` group until `lunafold hooks install` runs again.

**Dropped live events are counted** (D-144). A dropped ephemeral event gets no answer, so a session that shows no
live text cannot be told from one that produces none. Each side counts its drops by reason, in memory, and writes a
debug log line with the reason, the count and the session id at the 1st, 10th, 100th... drop of a reason; no count
and no log line carries an update's content. Device reasons: `router_not_ready` (the socket is not welcomed),
`lease_suspended`, `lease_fenced` (modes.md §5.5), `buffer_full` (more than 2000 events of a session waiting),
`too_large`, `send_failed`. Router reasons: `bad_frame`, `unknown_session`, `stale_epoch`, `no_lease`, `not_holder`,
`lease_not_active`, `other_instance` (modes.md §5.3) and `bad_event` (a frame with an event it does not relay).

### 8.7 Size limits and offloading

- `data` serialized ≤ `eventPayloadMaxBytes`; a `session.events` frame ≤ `wsMessageMaxBytes`.
- Over the cap, the emitter (1) uploads the full original `data` JSON as a blob (`PUT /v1/blobs/{sha256}`), (2) cuts
  every text field longer than `eventTextPreviewBytes` to that many bytes on a UTF-8 boundary, and (3) sets
  `data.truncated` to the blob ref. `contentHash` is over the truncated `data`. Still over the cap: the previews are
  halved down to 256 bytes, then only the scalar fields of `update` stay.
- Images are always offloaded: an ACP `image` ContentBlock keeps `mimeType`, gets `data: ""` and
  `uri: "lunafold-blob:<sha256>"`; the blob holds the decoded image bytes. Viewers fetch `GET /v1/blobs/{sha256}`.
- An event waits for no room. When the router refuses the blob for `insufficient_storage` or `platform_quota_exceeded`
  (files-api.md §3.3), the emitter sends the event all the same: it may be a question of the agent. The blobs that the
  tailer's events name are stored once there is room, the others are not. Until then `GET /v1/blobs/{sha256}` answers
  `404 not_found`, and a viewer shows the rest of the event.
- Transcript lines of any size (24 MB+ seen) are handled this way; the tailer never drops a record for size.
- **Redaction before sending** (SEC-2): events are display copies, so the emitter redacts them before step (1); the
  byte-exact transcript (state.md §14) is unaffected. For a `tool_call` or `tool_call_update` whose `locations`,
  `diff.path` or tool input names a never-synced path (state.md §10.3), `rawInput`, `rawOutput` and
  `diff.oldText`/`diff.newText` become `"[never-synced file]"`, and `content` stays an ACP array whose text blocks read
  `[never-synced file]` (input path detection skips the prose keys `content`, `new_string`, `old_string`, `new_source`,
  `prompt`, `description`, `text`, `body`, `message`); in every text field, substrings matching a state.md §14.3 value
  detector become `[redacted:<detector>]`, and exact occurrences of the device's own secrets become their
  `@@LF_SECRET:<8 hex>@@` token (state.md §15.1). Redaction runs before `contentHash` is computed. A session's title
  leaves the device redacted in the same way (§7.5, `session.state`), and what stands in it beside a secret name goes
  too, as in an older session (state.md §13.3): it is often the first words that the owner typed. A title is cut
  (agents.md §3.5), so its end goes too when a secret of the device can begin with it, from `titleSecretMinBytes` on
  (D-1134).

### 8.8 Acks, ordering and backpressure

- Router → viewer: events of one session arrive in `seq` order on a connection. A viewer that sees a gap (seq jumps)
  re-sends `session.subscribe` with its last contiguous seq.
- Device → router: at most `wsMaxInFlight` messages with `id` outstanding, besides `presence.sleeping` and
  `presence.awake`, which a laptop writes at once, ahead of every frame it sends after them (D-185). Canonical events wait in the device's on-disk
  queue (they can always be regenerated from the transcript checkpoint); ephemeral events are coalesced and, under
  backpressure, dropped. A device that sends more than 50 messages per second for 10 s gets `error rate_limited` with
  `retryAfterMs`; a second violation closes with `4429`.
- `ack` for pushed router messages (`lease.granted`, `session.prompt`, …): not acked before the socket closes → the
  router re-sends after the device's next `welcome` (§4.1).

## 9. Replay and history

- WS catch-up: `session.subscribe {sinceSeq}` (§6), at most `replayMaxEvents` events.
- HTTP pages: `GET /v1/sessions/{id}/events?beforeSeq=&afterSeq=&limit=` (files-api.md §10.4). The web page loads the
  newest page over HTTP, renders, then subscribes with `sinceSeq` = the newest seq it has.
- Events older than `sessionEventRetentionDays` after last activity are purged; their pages return `410 events_purged`.

## 10. Permission requests and form elicitation (end to end)

1. Agent → runner: ACP `session/request_permission {sessionId, toolCall, options}` (or `elicitation/create` with
   `mode: "form"`). The runner assigns `per_<ulid>` / `eli_<ulid>`, keeps the JSON-RPC request open and emits a canonical
   `permission.requested` / `elicitation.requested`. Session state → `awaiting_permission`.
2. Viewers render options unchanged (`optionId`, `name`, `kind`) or the form from `requestedSchema` (string, number,
   integer, boolean, single-select `enum`/`oneOf`, multi-select `array`).
3. First answer wins: `POST /v1/sessions/{id}/permissions/{requestId}` or `…/elicitations/{requestId}`. The router
   resolves it (canonical `*.resolved`, `by: viewer`), sends `session.permission_response` / `session.elicitation_response`
   to the holder; later answers get `409 already_resolved`. A question that somebody has answered in the terminal in the
   meantime is over there: the holder refuses the answer from the web with `already_resolved` (step 6). So does one whose
   lease has run out.
4. The runner answers the agent `{"outcome":{"outcome":"selected","optionId":…}}` or `{action, content}`.
5. On cancel, handoff, self-fence or lease loss the runner answers every open request with
   `{"outcome":{"outcome":"cancelled"}}` / `{"action":"cancel"}` (ACP MUST) and the router resolves pending entries with
   `by: router`: each question that has no end yet gets one, at a revoke `now`, a release, an expiry, a sleep and the
   removal of a device, and rings no phone. Requests are persisted until resolved; nothing times out on its own.
6. An answer that the holder refuses did not count, so no viewer goes on showing it (D-607). When the question is over
   there, the router writes the end again: `cancelled`, `by: router`. When it is still open (`mode_not_allowed`), the
   router takes the end back with a `retract` of its key (`perm:<requestId>:resolved` or `elic:<requestId>:resolved`,
   reason `superseded`), and the question is pending again. When he had answered it before it could ring (push.md §1), it
   rings now, unless he answers again first.
7. An answer that the holder never acked counts as refused when the holder releases the session, or when it never went
   out. When the lease ran out after the answer went out, it stays: the holder may have taken it before it was gone.

## 11. WebSocket error codes

Codes in `error` frames, in addition to files-api.md §3:

| Code | Retryable | Meaning |
|---|---|---|
| `invalid_message` | no | envelope or fields invalid; the frame is dropped |
| `unsupported_version` | no | `v` ≠ 1 or subprotocol unknown |
| `not_lease_holder` | no | message requires the lease |
| `stale_epoch` | no | epoch older than current (details `{sessionId, currentEpoch, holderDeviceId}`; `holderDeviceId` null when no lease) |
| `lease_held` | yes | another device holds the lease, or has what the router lacks (`why`, §5) |
| `mode_forbids` | no | only from a router older than D-451: its deployment mode does not allow this device to run the session |
| `replay_too_large` | no | use HTTP pages |
| `too_large` | no | frame over `wsMessageMaxBytes` or `data` over `eventPayloadMaxBytes` |
| `rate_limited` | yes | with `retryAfterMs` |
| `unknown_request` | no | `replyTo`/`requestId`/`promptId` unknown |

## 12. Forwarded ports

A **forward** lets the programs of one laptop reach one TCP port of one machine at `localhost`: a dev server with its
hot reload, an API, a database. The owner opens it (`POST /v1/forwards`, files-api.md §13.1). Nothing is forwarded by
itself, no device opens a port to a network for it, and the bytes pass the router as every file does (architecture.md
§2, D-520, D-521).

### 12.1 States

The router works out each forward's `state` whenever a device connects, leaves, sleeps, wakes, reports or listens, and
sends the devices concerned their list (`forwards.changed`, §5).

| State | Means | What the devices do |
|---|---|---|
| `waiting` | the laptop is not present or the machine is not online (modes.md §2; one that stops, is off or starts only while it is connected, D-765), or the machine's last report does not list the port | the laptop listens on nothing for it and ends its connections |
| `opening` | both are there and the program listens; the laptop has not said yet that it does | both keep a tunnel to each other; the laptop listens and sends `forward.listening` |
| `open` | the laptop listens on `localPort` | the same |

So the laptop's port follows the program (D-523): when a dev server stops, `localhost` refuses connections as if the
server had run there, a page that polls for it costs the router nothing, and when it listens again the port is back with
no command. A device that loses its connection for less than `wsCloseGraceMs` closes no port: what connects meanwhile
waits for the tunnel (§12.4). When it was the router that restarted, which ends every connection and tells nobody, that
time begins when the router notices. A forward stays until it is deleted: by the owner or its laptop, after
`forwardIdleCloseHours` without a connection (§12.4), or with the revocation of either device (auth.md §11).

### 12.2 The tunnel

Two devices that share a forward which is not `waiting` keep **one tunnel**: each opens `GET /v1/ws/tunnel?peer=<the
other device>` and the DO joins the two sockets. All forwards between the two use it.

- **Refused** before the upgrade, in this order: `426 upgrade_required`; `400 unsupported_version` (subprotocol); `401
  unauthorized`; `403 forbidden` (no device token, or no forward between the caller and `peer`); `409 invalid_state`
  (the caller's `/v1/ws/device` connection is not welcomed); `503 platform_quota_exceeded` (paused, §12.5).
- **Ready**: a side sends nothing until it gets the text message `{"v":1,"type":"tunnel.ready"}`. The router sends it to
  both once both are there, however long that takes. From then on every message is binary, and the router passes it on
  unchanged.
- **What the messages carry** (D-522): one HTTP/2 connection (RFC 9113) with prior knowledge and no TLS of its own, a
  byte stream cut into messages at any place. The laptop is the client and the machine the server, so only a laptop
  opens streams. Each TCP connection is one `CONNECT` request (RFC 9113 §8.5) with `:authority` `localhost:<port>`.
  `200`: connected; `DATA` carries the bytes, `END_STREAM` a FIN, `RST_STREAM` a reset. After a FIN of the laptop's
  program the other direction goes on, and the laptop looks every `tunnelGoneCheckMs` whether that program is still
  there: a browser closes a tab's connection with a FIN too, and some servers hold such a one for ever. When it is gone the
  laptop resets the stream. A FIN of the machine's program ends the connection at once, on the laptop too. `403`: the
  laptop has no forward to that port. `502`: no program of the agents' user answers there. The machine takes
  `tunnelStreamsMax` streams at a time, and more wait. Each end holds at most `tunnelStreamBufferBytes` of a stream that
  its program has not read, and `tunnelBufferBytes` of all of them: a program that stops reading holds up its own
  connection only.
- **Few messages**: each one is an incoming message of the DO, so an end gathers what it writes. A message goes out
  `tunnelGatherMs` after its first byte and not sooner than `tunnelMessageGapMs` after the last one, or as soon as it
  holds `tunnelMessageMaxBytes`. An end sends at most `tunnelMessagesPerSecondMax`, full messages included.
- **Close codes** beside §4.3's: `1000` (the last forward between the two was deleted), `1001 peer_gone` (the other side
  left), `1001 going_away` (this device's own connection ended, or the `hello` of a newer one replaced it), `1009` (over
  `tunnelMessageMaxBytes`), `4000` (a text message, or a binary one before `tunnel.ready`), `4401` (revoked), `4409` (a
  newer socket of the same side), `4429` (over `tunnelMessagesPerSecondMax`; more than `tunnelBufferBytes` wait in the
  router for a side that does not read; or paused).
- **Life**: when one side ends, the router closes the other, and all streams end. A device's tunnels end with its
  `/v1/ws/device` connection, on both ends of it, so none outlives a rotated token, a sleep or a replaced process. While
  a forward needs the tunnel a device connects again, at once after a changed list, else with the backoff of §4.3. A
  refusal stops that: `403`, `409` and every other `4xx` but `429` until the next `forwards.changed`, `429` for its
  `retryAfterMs`, `503` until its `resetAt`, and then the backoff goes on where it was, so that a device with a wrong
  clock never asks in a loop.
- Each end sends a WebSocket ping every `tunnelPingIntervalMs`, and closes a tunnel on which it got nothing, no message
  and no pong, for `offlineAfterMs`. The runtime answers pings without waking the DO.
- Tags: `kind:tunnel`, `tdev:<deviceId>`, `tun:<laptop's id>.<machine's id>`.

**For big files between two computers** (data-moves.md §5.8) each opens `GET /v1/ws/tunnel?peer=<deviceId>&for=data`. It is the
same tunnel but for this:

- It is joined only while the router has told both of a transfer between them, with `relay: true`: else `403 forbidden`.
  Both are computers. When the transfer ends the router closes both sockets with `1000`.
- The bytes are the frames of data.md §6.4, no HTTP/2 connection. The receiver of the transfer begins.
- `tunnelBufferBytes`, `tunnelMessageMaxBytes`, the count of the day (§12.5) and every close code hold here too. Its tag is
  `rel:<receiver's id>.<giver's id>`, so it never meets a tunnel for forwards.
- Nobody comes back by himself: after a cut the router tells a new transfer, and what arrived stays (data-moves.md §3.5).

### 12.3 The machine's end

A `CONNECT` is answered with `200` only when all of this holds:

1. The machine's list has a forward of the tunnel's `peer` to that port, and the host is `localhost`.
2. A fresh read of the listening sockets (machine.md §1.9) shows that a connection to `127.0.0.1:<port>` or
   `[::1]:<port>` reaches a program of the agents' user, and the runner's connect to that literal address succeeds
   within `tunnelDialTimeoutMs`. It never looks a name up and never connects to another address.

When a forward leaves the list, its streams end at once. Logs, on both ends and in the router, carry ids, ports, byte
counts and times, never the bytes, a path or a header.

### 12.4 The laptop's end

- **Where it listens**: `127.0.0.1` and, where the system has it, `::1`. Never another address, and no option for one.
- **Which port** (D-524): the forward's `localPort`, else its `port`, else the next higher one that is free. A port is
  free when both binds succeed and no other program listens on it on every address. macOS lets the binds succeed beside
  such a program and then gives them its connections, so there the laptop also tries a bind of the unspecified addresses
  and gives it back at once. A program that starts later and listens on every address wins on macOS as well: the system
  lets it start and hides it behind the forward, so the laptop looks every `forwardPortCheckMs`, ends the forward's
  connections, moves it to the next free port and sends `forward.listening` again. The connections end because a browser
  keeps idle ones for each address and would send that program's requests through them. Any other later program is told
  that the port is in use, as beside every local server. The owner who makes room and runs `lunafold ports open` again
  gets the machine's own number: the forward moves back, and its connections end.
- **A process of its own** (D-524): with the first forward the daemon starts `lunafold daemon ports`, which has the
  listeners, their connections and the tunnels, and ends with the daemon. Whoever kills what has a port, to use the port
  himself, so ends forwarded connections only, never sync or a session. The forwards then take other numbers than before,
  each until `lunafold ports open` asks for it again. After an end that nobody caused they take the same ones. The two
  talk over the process's standard input and output, and the device token goes to it that way too, never as an argument
  or in the environment.
- **Each request is checked** (D-525). The first bytes of a connection decide, whenever they come. While they can be the
  start of an HTTP/1 request the laptop holds them, from the end of the first line on, until the head is complete, at most
  `forwardRequestHeadMaxBytes`; anything else passes at once, and so does all that follows it. Half a line goes on: no
  server answers one, and some protocols begin with a word and wait for its echo (JDWP). The body of a request passes by
  its `Content-Length`, and the bytes after it are held and checked like the first ones, because a browser sends the form
  that a page of another site posts through a connection that the app's own page opened. After a request whose body comes
  in chunks, or that asks for another protocol than WebSocket, the rest of the connection passes: no browser sends one
  over HTTP/1.1. The laptop refuses with `403` and one line of text when:
  - the `Host` is not `localhost`, a name under `.localhost`, `127.0.0.1` or `[::1]`, with any port: a page whose own
    name was pointed at this computer;
  - an `Origin` has another host than these, `null` included: a request or a WebSocket of a page on another site;
  - it has no `Origin` and `Sec-Fetch-Site` is `cross-site`, unless it is a `GET` with `Sec-Fetch-Mode: navigate` and
    `Sec-Fetch-Dest: document`: a link may open the app, but no page may embed or call it.

  A request without a `Host` passes, since every browser sends one, and so does the TLS of a program that speaks it
  itself: there the browser compares the certificate with the name.
- **The machine is asked late**: only once the first bytes passed, or after `forwardFirstBytesWaitMs` without any or with
  half a line only, for a protocol whose server speaks first. So a refused request costs no message. Once the port's
  program answered a request as a web server does, a connection there waits for its first bytes without a limit: browsers
  open some that they never use. What the machine sends is never held.
- **Without its router** a laptop keeps its last list and its listeners. A connection that finds no tunnel waits
  `tunnelDialTimeoutMs` for one and is then closed.
- **Idle**: a laptop deletes a forward of its own that had no connection for `forwardIdleCloseHours`, so that a
  forgotten one does not hold the port.

### 12.5 The free day

On the Free plan the router counts its requests of the UTC day (files-api.md §3.3), and those that forwarding takes with
them. Here every message of a socket is one request. Cloudflare bills incoming messages 20 to 1 and does not say whether
the free day counts them so: the warning `free_plan_quota` takes twenty as one, and forwarding gives way first. Pings and
heartbeats that the runtime answers are not counted. The messages of a tunnel are counted in its sockets' attachments, so
that the count survives hibernation. They move to the saved count when the tunnel ends and at the latest every
`dayCountSaveMs`, because a restart of the router loses the attachments; a pause is saved at once. When the day reaches
`forwardDaySharePercent` of `doRequestsPerDay`, forwarding is **paused** until 00:00 UTC, and sync and sessions keep the
rest (D-528):

- the router closes every tunnel with `4429`, refuses new ones, and sends `forwards.changed` and `status.changed` with
  `pausedUntil`;
- no device asks for a tunnel before `pausedUntil`. A laptop listens as before, answers an HTTP request itself with
  `503`, `Retry-After` and one line that says why and until when, and closes other connections;
- at `pausedUntil` the devices go on by themselves.

The Paid plan has no such limit.

## 13. Signed commands and answers

**State: a contract** (trust.md, DECISIONS.md §128). §2 to §12 say what the code does today. Where they say
something else about who is believed, this section is the one to build, and trust.md stands above it.

### 13.1 Rules for every message with `signed`

- `signed` is a `Signed` (trust.md §2.1). The place where it stands gives its purpose (§13.2): a text that was signed for
  another purpose does not check out there.
- **The hub passes it on as it came,** and keeps it so where it keeps it. It reads the text for its own work, and refuses
  early what an honest sender never sends: `422 invalid_request` when `by` is not the device of the token, or when `job` or
  `to` in the text are not those of the address; `403 forbidden` when `by` is no computer. It does not check the signature:
  that would prove nothing to anybody.
- **A device reads the text alone.** What stands beside it in the message is not read, but for `jobId` and `ask`. What such a
  message orders does not happen without a `signed` that checks out: the answer is `error forbidden` with `details.reason`.
- None of these messages is ever in the outbox (§4.1), as today.
- **`trust.changed`** `{n}` (trust.md §11.1) and **`joins.changed`** (§15.2) go to every device, the second to computers only, and to the pages, with no `id` and no
  `ack`. They only make a device ask. A device from before does not know them and drops them.
- No log, on a device or in the hub, holds a `text`. It holds the purpose, `by`, `list`, the id and what became of it.
- A device takes no order of the older form, whoever asks and whatever version the hub names.

| `details.reason` | Means |
|---|---|
| `unsigned` | no signature, a wrong one, or a text that has not the shape, the id or the target of the message |
| `signer` | `by` is on no list that this device could get, or this device has no list |
| `lists` | the text names a list that this device has not, a higher one or another one of the same number, and could not get now |
| `may_not` | `by` is on the list and may not send this: a server, or this device itself, whose signature counts only for a stop (jobs.md §15.5) |
| `update` | an unknown format or key number, or a field that this device does not know |

These errors are not signed, so they prove nothing to the one who asked. Why there is no signed one: jobs.md §15.2.

### 13.2 The messages

| Message | New | Answer |
|---|---|---|
| `job.start` | a second form: `jobId`, `signed` (purpose `start`: StartText), `ask` | ack `result`: `{answer: Signed}`, within `runAskMs` |
| `job.stop` | a second form: `jobId`, `signed` (purpose `stop`: StopText), `ask` | the same, once the job has ended or its time is over |
| `job.read` | `ask`?, passed on from a computer's request | with it ack `result`: `{answer: Signed}`; without it, for a page, the JobReadResult of §5 |
| `job.ended` | a second form: `jobId`, `signed` (purpose `jobs`: ReportText with `end`) | ack |
| `device.status` | `status.report`?: Signed (purpose `jobs`: ReportText), in the place of `status.jobs` | none |
| `state.compare` | new, to a device: `spaceId`, `ask`, `after`? (state.md §18.10) | ack `result`: `{answer: Signed}` |

StartText, StopText, AnswerText and ReportText are in jobs.md §15. `ask` is an Ask16 (jobs.md §15.1). The older forms stay in
the schema, and no device takes one.

```json
{"v":1,"type":"job.start","id":"r41","ts":1798600001000,"jobId":"job_01kdq0000000000000000000ff","ask":"q7mXv0yJb2n4T8sLwE1cRg",
 "signed":{"format":1,"key":0,"by":"dev_01kdq0000000000000000000ab","list":7,"chain":"1d3f9479e0934b37","with":"day","text":"{\"job\":\"job_…\",…}","sig":"…"}}
{"v":1,"type":"ack","ts":1798600001400,"replyTo":"r41",
 "result":{"answer":{"format":1,"key":0,"by":"dev_01kdq0000000000000000000bb","list":7,"chain":"1d3f9479e0934b37","with":"day","text":"{\"ask\":\"q7mX…\",…}","sig":"…"}}}
{"v":1,"type":"job.stop","id":"r42","ts":1798603600000,"jobId":"job_…","ask":"…","signed":{…}}
{"v":1,"type":"job.read","id":"r43","ts":1798603605000,"jobId":"job_…","for":"owner","tail":10000,"ask":"…"}
{"v":1,"type":"job.ended","id":"d17","ts":1798607200000,"jobId":"job_…","signed":{…}}
```

### 13.3 Messages of what this version does not have

trust.md §6.1 names them in one table: power and start keys, ports and the tunnel, the separate way for large files,
sessions, leases and the sign-in of agents. They have no signature, and **a device refuses each of them by itself, whatever
the hub says or offers.**

- With an `id` the answer is `error not_supported`; without one the message is dropped. Nothing changes before the answer,
  and nothing of it is written down. An `ack` would say that the work was taken.
- **An unknown message type** gets the same `error not_supported` when it has a `signed`, in the place of the empty `ack` of
  §2.
- The device's own build decides, never a setting or a capability that the hub sends. It names no capability of such a
  feature in its `hello`.
- **So no word of the hub ends a reply in a terminal.** `lease.revoke` with `now` and `device.drain` type Esc into `lunafold
  claude` today, also while Lunafold's own sessions are off. They are in the table, and so is a `welcome` with `leases`: that
  field is not read.
- When one of these features comes back, its orders get a signature first.

### 13.4 What a tester tries

With a hub that lies: a message of each row of §13.2 without `signed`, and with one of another purpose; each message of the
table in trust.md §6.1, with the hub's own settings and capabilities saying that the feature is on; an unknown type with
`signed`; a `lease.revoke` with `now`, a `device.drain` and a `4409` while a terminal answers. Nothing runs, nothing is
written, no port opens, and the reply goes on.
