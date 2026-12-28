# Modes, presence, session states, leases, prompt queue

Implemented by: B1 (the state machine lives in the `Control` Durable Object), A3 (device side: leases, self-fencing,
prompt delivery), B2 (shows states and reasons). Message shapes are in stream.md; HTTP routes in files-api.md; sequences
in handoff.md. Timers and limits are config.md §9 names (§10 lists the ones used here).

## 1. Where a session runs

**Nothing moves a session by itself** (D-450). A session has one **place**: its home laptop (§2) or the machine. It runs
there until the owner picks another. When its place cannot run it (the laptop sleeps, the machine is off, a limit is
reached), it waits there, saved, as `paused(<reason>)` (§3.2), and goes on when the place can run it again.

| The owner's pick | The session's place from then on |
|---|---|
| a new session (`POST /v1/sessions`, files-api.md §10.3) | its `deviceId`; with none, what the stored mode says (below) |
| `POST /v1/sessions/{id}/run-on` (files-api.md §10.7, §4.1) | the named device |
| "Switch to laptop" (`bring-back`, handoff.md §6) | its home laptop |
| `claude` started, or a prompt typed, in a terminal of a laptop, for a session whose place is a laptop (`lease.request`, §6) | that laptop |

A session a laptop registers (a `claude` started there) has its place there. Sleep, a wake, a lost connection, an
expired lease, a crash, the machine's idle exit, a stop or resize of the machine, a limit and the stored mode never
change a place.

**The stored mode** (`settings.mode`, config.md §6) stays for protocol v1 and moves nothing (D-451). It only says where a
new session starts that names no device, as an older page or a script sends it:

| Mode | A new session with no `deviceId` starts |
|---|---|
| `laptop` (default) | on the primary laptop, and waits while that one is away |
| `cloud` | on the machine |
| `auto` | as `laptop`: the router reads a stored or sent `auto` as `laptop` and never answers `auto` |

`PUT /v1/mode` (files-api.md §14; CLI `lunafold mode`) stores the value and sends `settings.changed`; no lease, grant,
place or machine changes.

## 2. Presence

- **online** (any device): it has an open device socket seen within `offlineAfterMs`; after a close it stays online for
  `wsCloseGraceMs` unless it reconnects (stream.md §3).
- **awake** (laptops): `false` after `presence.sleeping`, `true` after `hello` or `presence.awake`. A laptop sends
  `presence.awake` only after a full wake (display on or user activity, not a maintenance/dark wake; the detection API
  is an open question, DECISIONS.md); during a dark wake it may sync but does not claim presence (CR-36). Linux has no
  dark wake: logind's `PrepareForSleep(false)` is a full wake (D-184). On Windows every resume starts as a dark wake
  (`PBT_APMRESUMEAUTOMATIC`); full wakes are `PBT_APMRESUMESUSPEND`, the display on after a sleep notice, the lid open
  after a lid notice, and a closed lid that no suspend follows within `windowsLidSuspendWaitMs` (D-429). A Linux or
  Windows computer's freeze watch reads the
  monotonic, boot and wall clocks every second; a tick `freezeDetectMs` late, or a boot or wall clock that ran that much
  further than the monotonic one, is a wake nobody announced (D-186): the device closes its socket, which is dead after
  such a pause, suspends its leases and reconnects at once. It cannot see a pause after which none of the three clocks
  moved, which WSL 2 can do: the dead socket ends the stale leases then (§5.5), and until it does the agent on the woken
  computer can go on for seconds beside the server, its edits committed as ordinary edits.
- **Instances** (CR-4, D-403): every daemon/runner process start sends a new `hello.instanceId`, and a `hello.bootId` that
  all processes of one running system share. The router records the instance of the connection that acked each grant,
  and per device the `bootId` of its last welcomed `hello`. A device has one welcomed connection, the one whose
  upgrade began last: a `hello` that arrives after the one of a newer connection is closed with `4409`. What a `hello`
  from another instance does:
  - **Same `bootId`, or one of the two has none:** the earlier process has ended (one process runs on a state folder).
    The newest connection wins: the router closes the older one with `4409`, and ends the other instance's leases with
    the expiry actions of §5.5. Nobody waits for them. When the instance that was closed says `hello` again while the
    newer one was seen within `offlineAfterMs`, two processes run: the router raises warning `duplicate_instance`
    (D-1134).
  - **Another `bootId`, and no older connection or one that was silent for `duplicateCheckMs`:** the system started
    again, or another computer has this identity while the first cannot reach the router. The newest wins as above, but
    without the warning, since a system that started again runs once. The old leases may still run somewhere, so their
    sessions go to nobody, this process included, before their time ran out (§5.6). A computer that takes over the
    identity of another one, after a recovery (auth.md §6) or with an ordinary enrollment code (files-api.md §12), counts
    as another system also when the old one never sent a `bootId`.
  - **Another `bootId`, and the older connection was seen within `duplicateCheckMs`:** the router answers `error
    unavailable {retryAfterMs: duplicateCheckMs}` and closes the new connection with `4429`; the older one goes on. When
    the same process says `hello` again and the older connection was seen since its first `hello`, two computers share
    one identity, such as a server made from another one's disk. The first keeps it, with everything it runs. The second
    gets `device.copied` and `4403` (stream.md §5): a server enrolls as a new device (auth.md §3, machine.md §1.4), a
    laptop stops and reports `duplicate_instance`. A server that enrolled for this device with an ordinary code is no
    copy: the exchange has closed the older connection (files-api.md §12).

  A process closed with `4409` treats every lease it holds as lost at once, without waiting for a welcome (the
  lost-lease actions of §5.5: the turn is cancelled, the agent stopped, space edits after the last acknowledged renew
  go through `Syncer.OnLeaseLost`); it waits `reconnectMaxMs` before it reconnects (no wake or reconnect request shortens
  the wait) and stops after 3 consecutive `4409` closes (stream.md §4.3).
- **Clocks** (CR-31): every deadline the router stores is in router time; devices compute their own deadlines with a
  monotonic clock plus the wall clock (§5.5) and use the router's `serverTime` (welcome, pong) for anything they send as
  a timestamp the router compares (ULID times, `lastActivityAt` is always router time). Entry `mtimeMs` more than 24 h in
  the future is clamped to router time at commit.
- **present** (laptops) = online ∧ awake. A laptop that is not present is **away**. Whether somebody sits at it
  (`presence.owner`, push.md §4) is something else: it decides about push notifications and never about a runner.
- The machine is **available** when `machine.state = ready` (§8).
- Device record fields shown in status: `presence` = `online` \| `sleeping` (online, not awake) \| `offline`; `lastSeenAt`;
  `asleep`, for a laptop that fell asleep, also once it is `offline` (files-api.md §12).
- **Home laptop** of a session = the laptop the owner picked for it or used it on last (its last lease there, §6), else the
  one that registered it first; for sessions created on the web page with no pick of a laptop, the **primary laptop** (the
  laptop enrolled by setup, `device.primary = true`; exactly one). A revoked home laptop is replaced by the primary
  laptop: so recovery, which gives the laptop a new device, keeps its sessions. In a session whose laptop was removed, a
  message that waits goes on at that one by itself. A reply that was cut waits there until a person asks for it, since
  nobody asked for it on that computer (D-877). A deployment has as many laptops as the
  owner adds (auth.md §4.7). Another laptop takes a session only when he says so (`lease.request`, §6; `run-on`, §4.1),
  and shares Claude's setup with the others (state.md §13.7).

## 3. Session states

### 3.1 Definitions

`SessionSummary.state` (stream.md §7.1) is derived by the router from its registry on every change:

| State | Condition (first match wins) |
|---|---|
| `error` | `session.errorReason` is set (sticky until the owner retries, §3.3, or a new grant is acked and the holder reports a state) |
| `handoff` | a pick (§4.1) moves it and its old place still holds the lease (a pending revoke with reason `bring_back` or `owner`), or the start of the picked machine waits for what another device sends first (§8.1) |
| `paused` | waits for the owner to trust its folder while it has work (`trust_needed`, §3.2), or needs a runner (§4) and `desiredRunner` returns `paused(reason)` |
| `handoff` | needs a runner and either no lease is `active`, or the lease is `granted`/`revoking`, or the `active` holder has not yet sent a `session.state` for this epoch |
| `awaiting_permission` | the holder's last `session.state` is `awaiting_permission` (≥ 1 unresolved permission or elicitation) |
| `running` | the holder's last `session.state` is `running` |
| `idle` | otherwise |

`where` = `laptop` or `cloud` from the kind of the lease holder, else the session's place (§1); `none` for a session whose
place is a laptop and that never ran under Lunafold. `kind` = the lease kind (`tui`/`acp`), else the last one. While
`paused`, `continueOn` (stream.md §7.1) names the other device that would take the session now (§4.1).

### 3.2 PausedReason and ErrorReason

Each is also cleared by a pick of another device (§4.1).

| PausedReason | When | Cleared by |
|---|---|---|
| `laptop_away` | the session's place is its home laptop, which is away: it sleeps, is off or has no connection | laptop becomes present |
| `machine_not_configured` | the session's place is the machine, and there is none (yet, or any more) | a server is added (auth.md §3.1) |
| `machine_start_failed` | start retries exhausted (§8) | owner retry (`POST /v1/machine/start` or `POST /v1/sessions/{id}/retry`) |
| `machine_offline` | own machine not connected, or one that stops, is off or starts (§8.1), or a machine the owner stopped and nobody started since (§8) | the runner connects; for a stopped one, the owner starts it, or, where a provider of the router's own starts it, sends a prompt to a session there |
| `agent_auth_missing` | the target device reports no usable credential for the session's agent (`AgentAuthStatus.kind = none`, agents.md §3.6) | the device reports a credential or a login (agents.md §3.10) |
| `state_unavailable` | the conversation is not stored, and the device that has it is offline, or answered `session.upload_request` with an error (§4). Also when the device that is to run it is another one than the device that is `behind` with it (stream.md §7.5), and that one is offline | that device uploads (`session.upload_request`); an owner retry sends the request again |
| `open_in_stale_terminal` | derived at each §4 evaluation: the desired runner is the home laptop, which reports the session open in an unwrapped terminal (`attached {kind: tui, wrapped: false}`) and holds no `tui` lease for it (CR-5, §6) | the attachment clears (the terminal exits), the terminal takes a `tui` lease, or the laptop stops being the desired runner; an owner retry does not clear it |
| `space_too_large` | the machine holder reported that the session's space exceeds `machineSpaceMaxPercent` of its volume (CR-15): `session.error {code: insufficient_storage, details: {limitName: machineSpaceMaxPercent, spaceId}}`, then a release with the granted continuation | owner retry (after resizing the volume) |
| `agent_auth_failed` | the agent rejected its credential during a turn (CR-18) | that device, or the one that is to run the session now, reports `AgentAuthStatus.ok: true` (on a machine after `lunafold agent login claude`, agents.md §3.10, or a new key with `lunafold agent auth set`). Another device's report changes nothing. In a session that is open in a terminal, a reply that starts there |
| `input_timeout` | a permission or elicitation stayed unanswered `awaitingInputMaxS` (§11) | owner retry or a new prompt |
| `budget_exceeded` | `machineDailyRunMaxS` or `apiSpendDailyMaxUsd` reached for the UTC day (§11) | next UTC day, or the owner raises the limit |
| `trust_needed` | the device that would run it started no agent, or ended it before its first message, since the folder lists something of its own that nobody trusted (agents.md §3.9): a session request (`trust_required`, D-344), or a session with a prompt waiting (`session.trust_needed`, D-348). It is granted to no one meanwhile | the owner's tap with a step-up (files-api.md §10.3), or a record that covers the list; a new prompt, or another device that is to run it, as after a pick: that one lists the folder on its own disk; the request's cancel. An owner retry does not clear it |
| `agent_not_available` | the device that is to run it cannot start the session's agent: it is still being set up there, its setup failed, it has no build for that system, the owner removed it, or the device is too old to run it (no capability `agents`) (agents.md §3.12) | that device reports the agent as `ready`, or the owner picks another device |

| ErrorReason | When | Set by |
|---|---|---|
| `resume_failed` | the agent could not resume the session after `resumeRetryCount` attempts (agents.md §3.2) | holder (`session.error`), then release |
| `session_not_found` | the agent reports the session unknown (ACP `-32002`) after the retries | holder |
| `sync_timeout` | the new holder made no download progress towards `resumeFrom` for `handoffSyncStallMs` (handoff.md §2.2) | holder |
| `agent_start_failed` | the agent process failed to start or exited during initialize (a `tui` grant that finds no wrapper registered for the session is no error: handoff.md §2.2 A5) | holder |
| `agent_crashed` | the agent process exited during a turn and restarting it failed | holder |
| `install_failed` | the machine could not install the ACP adapter or a usable Claude Code version (machine.md §1.7) | machine |
| `create_failed` | a web `session.create` failed (`session.create_failed`) | router |
| `internal` | anything else | router or holder |

A holder sets an error with a `session.error` canonical event whose `data.error.code` is the ErrorReason, then releases
the lease with `continuation` unchanged (still pending). `errorMessage` holds the human text. A failure whose code is
not an ErrorReason is sent as `internal` with `details.cause = <code>`. Two exceptions. A `session.error` with code
`insufficient_storage` and `details.limitName = machineSpaceMaxPercent` sets `paused(space_too_large)` instead of
`error`; that pause stays until an owner retry or a pick (§4.1). One that says that the router has no room or no day
left (`insufficient_storage` with `storageBudgetBytes` or `doStorage`, or the cause `platform_quota_exceeded`) sets
neither, when it ends a pick: the session is whole on the device that sent it, and stays there (§4.1).

### 3.3 Transitions

| From | Event | To | Router actions |
|---|---|---|---|
| `idle` | prompt queued, `session.create`, or a pending continuation | `handoff` or `paused` | evaluate §4; grant (§5.2) or start the machine (§8) |
| `idle` | holder sends `session.state running` (terminal prompt, wrapped TUI) | `running` | — |
| `handoff` | grant acked and holder sends `session.state` | that state | emit `handoff` event at grant; deliver queued prompt if `idle` (§7) |
| `handoff` | grant not acked within `leaseGrantAckTimeoutMs` | `handoff`/`paused` | §5.4 |
| `handoff` | machine start failed after retries | `paused(machine_start_failed)` | §8 |
| `running` | holder sends `awaiting_permission` | `awaiting_permission` | — |
| `awaiting_permission` | all inputs resolved; holder sends `running` | `running` | — |
| `running`, `awaiting_permission` | holder sends `idle` (turn ended) | `idle` (or `handoff` if a prompt is queued and the holder must change) | deliver next prompt (§7) or carry out a pending `turn_end` revoke |
| `running`, `awaiting_permission` | `lease.release` with `continuation.needed` | `handoff` or `paused` | store continuation; §4 |
| `running`, `awaiting_permission` | lease expired (§5.5) | `handoff` or `paused` | emit `turn.ended {stopReason: lease_lost}`; resolve open inputs as cancelled (`by: router`); continuation `{needed: true, reason: lease_expired}` |
| any but `error` | presence change, machine change | per §4 | §4 |
| any | the owner picks another device (§4.1) | `handoff` or `paused`; `idle` when nothing waits | clear `errorReason` and the pause; revoke a held lease (§5.6), else §4 |
| any | holder `session.error` | `error` | — |
| `error`; `paused` with reason `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large` or `state_unavailable` | owner retry (`POST /v1/sessions/{id}/retry`; any other state or reason answers `409 invalid_state`) | `handoff` | clear `errorReason` and the pause; reset machine retries; for `state_unavailable` send `session.upload_request` again; §4 |
| `paused` | reason cleared (table above) | `handoff` | §4 |
| `running`, `awaiting_permission` | owner cancel (`POST /v1/sessions/{id}/cancel`) | `idle` after the holder reports it | `session.cancel {reason: owner}`; the queue is kept |
| `paused`, `handoff` with no lease | owner cancel while a cut reply waits to go on | `idle`, or as before while a prompt waits too | the reply does not go on: the pending continuation is dropped; the queue is kept |
| `handoff` with an `acp` lease whose holder reported nothing yet | the same, while the reply waits there for its project | `idle` after the holder reports it | the pending continuation is dropped; `session.cancel {reason: owner}` ends the wait (environment.md §10.1); the queue is kept |

## 4. Needs-runner and the desired-runner function

**needsRunner(s)** is true when any of: `s.queue` non-empty; a continuation with `needed: true` is pending; a web
`session.create` request is pending; an active lease's holder last reported `running` or `awaiting_permission`; the owner
picked the laptop (`bring_back`) and the laptop has not acked a grant for it yet: it gets the session also when nothing
waits, so that an open terminal has it again (handoff.md §5). While it waits for folder trust (`trust_needed`, §3.2) only
the last one counts.
Sessions that do not need a runner hold no lease (§5.7) and never start the machine. A machine in `draining` or
`stopping` is not available to `machineTarget()` (CR-23).

**desiredRunner(s)** (evaluated only when needsRunner(s)):

```
if the place of s (§1) is the machine: return machineTarget()
L = homeLaptop(s)
if not present(L): return paused(laptop_away)
if s.attached on L, not wrapped, and L holds no tui lease of s: return paused(open_in_stale_terminal)   # CR-5
if L reported agent auth none for s.agent: return paused(agent_auth_missing)
if W = lacks(L): return W
return L

machineTarget():                                  # M = the machine (or null)
  if M is null: return paused(machine_not_configured)
  if M.state == failed: return paused(machine_start_failed)
  if M is own and M.state == offline, or the owner stopped M (§8): return paused(machine_offline)
  if M is own and stops, is off or starts, and s runs no reply there: return paused(machine_offline)   # §8.1
  if W = lacks(M): return W
  if today's limit is reached (§11): return paused(budget_exceeded)
  if M reported agent auth none for s.agent: return paused(agent_auth_missing)
  return M  (start it if not ready, §8)

lacks(D):                                         # nothing when D can have all of the session (D-605, D-811)
  if a device B other than D is behind with s (stream.md §7.5): return askFor(B)
  if D is the last holder of s, or the device that registered s: return nothing
  O = the device that registered s, else the home laptop
  if s.stateSync == metadata and online(O): return askFor(O)      # its copy may be newer than what is stored
  if the index has sessions/<sid>/transcript.jsonl: return nothing
  return askFor(O)

askFor(X):
  if not online(X): return paused(state_unavailable)
  send session.upload_request {scope: resume} to X (once per need)
  return wait  (start D when it is the machine and not ready, §8)
```

**The index says whether a conversation is there** (D-605). `stateSync` is what a device reported, and says neither yes
nor no by itself: a new session registers as `full` before anything is up. `continueOn` and the refusal of a pick (§4.1)
follow the same rule. A session in `paused(state_unavailable)` goes on by itself as soon as the entry arrives, or when a
device that may always have it is back. When that device has no conversation either, its agent finds none to resume:
`session.error {session_not_found}`, and the messages that wait stay where they are.

**What only one device has goes up first** (D-811). `behind` is the word of one device, the last that ran the session: the
registration of another one changes nothing about it, and it goes when that device is removed, or answers that it has no
conversation of the session. A `lease.request` of another laptop meets it like a lease (`lease_held`, §6). An own machine
that stops, is off or starts is `online` here only while it is connected (D-765): `wsCloseGraceMs` is for a line that
dropped.

**Another agent that starts on the device that ran the session last** reads the conversation in the router, so it needs
the end of it there, and no more (handoff.md §13): files of the project that only this device has (`filesOnly`, stream.md
§7.5) are where it starts. An agent that starts on another device needs all of the session, as above.

`wait` grants nobody and keeps the session in `handoff`: the router grants the session only after the device that was
asked has registered it again, without `behind` and with a `stateSync` other than `metadata` (its upload is done), so
that upload is never fenced by another lease (§5.3 (c)), and the next device starts with all of it. The wait for a
conversation does not last for ever: a device without it answers `error session_not_found`, and when nothing is stored
`handoffSyncStallMs` after the request the session is `paused(state_unavailable)` too. An upload that ends later still
lets it go on by itself. The project of the session's folder goes up after its conversation, and can take hours. So a
device registers in between, with `behind: true`, and the router waits on, as long as that device is there. When it
answers the request with another error, the session is `paused(state_unavailable)` until an owner retry. When the device
that registered the session was removed, the next one that registers it takes its place, but a machine never that of a
laptop: it could write that laptop's conversations then (D-877). A registration never lowers the
session's `stateSync` (`metadata` < `partial` < `full`): the machine registers its materialized copy as `metadata`,
which must not undo the laptop's `full`; a registration after which nothing is missing ends the upload request.

**When a holder gives a session up:**

| Cause | Holder busy (`running`/`awaiting_permission`) | Holder idle | Then |
|---|---|---|---|
| the owner picks another device (§4.1) | revoke as asked, `when: turn_end` or `now`; reason `bring_back` to a laptop, `owner` to the machine | revoke `now` | the picked device runs it |
| the owner picks another agent (handoff.md §13) | revoke as asked, `when: turn_end` or `now`; reason `stop`, since nothing moves, or that of a pick of another device which still waits | revoke `now` | the new agent's session starts at the place of this one |
| laptop going to sleep | the laptop releases on its own (handoff.md §3) | same | it waits, and goes on there after the wake |
| machine stop or resize by the owner | `device.drain` (§8) | same | it waits there until the machine is started; after a resize it goes on there |
| a limit is reached (§11) | revoke `when: turn_end`, reason `stop` | revoke `now` | it waits there |

What else ends a lease (a crash, an expiry, an unacked grant, §5.4, §5.5) is followed by a grant to the same place.

### 4.1 Picks (D-452)

`POST /v1/sessions/{id}/run-on {deviceId, when?}` (files-api.md §10.7) makes `deviceId`, the machine or a laptop, the
session's place. "Switch to laptop" (`bring-back`, handoff.md §6) is the same pick of the home laptop, for older pages
and the laptop's own commands.

- **Refused before anything changes** when the device cannot take the session now: a laptop that is not present (`409
  laptop_not_present`), a laptop when only another laptop has the conversation, also while that one is there (§4, D-605:
  `409 state_unavailable`; a resume, files-api.md §10.5, uploads it first; a machine that has it is asked, and the
  session waits), a machine for which `machineTarget()` pauses (`409 machine_unavailable`, its `reason` the
  PausedReason). A machine that is stopped, by the owner too, takes it: the router starts it. On an own machine that costs
  money, so the pick is his Start and needs its unlock (§8.1). Only the machine of §8 and the laptops can be picked: a
  copied server (§2) is `422 invalid_request`. A session whose folder moved goes to no other device (`409 folder_moved`,
  state.md §17.4). One that another device is `behind` with (stream.md §7.5) goes to none while that device is away. One
  that still has something to upload goes to none while the router refuses even an upload that cannot wait (files-api.md
  §3.3): the pick answers as that upload would, `507 insufficient_storage` or `503 platform_quota_exceeded`, and starts no
  machine. It has something to upload while another device than the picked one holds its lease or is `behind` with it, and
  while its conversation has to come from another device (§4).
- **What a pick does**: the place changes at once. An error or a pause of the session ends, as after an owner retry:
  what stopped it elsewhere need not hold here. A lease another device holds is revoked: `now`, or with `turn_end` once
  the running reply has ended there. A reply counts from the prompt's delivery and from its `turn.started`, before its
  holder reports `running`; with none, `turn_end` acts as `now`. A later `now` replaces a pending `turn_end`.
- **To a laptop**: the next grant carries reason `bring_back` and is made even when nothing waits (§4, handoff.md §5). One
  that the laptop does not ack (§5.4) is made again.
- **To the machine**: nothing is granted or started until the session needs a runner. Its next prompt runs there. A
  conversation that is only on a laptop (§4) is asked for at the pick, while that laptop is there.
- **What another device is `behind` with** (stream.md §7.5) is asked for at the pick too, when no device holds the lease.
  An own machine that is off starts only after it (§8.1).
- **A pick stands.** When the picked laptop sleeps before the session has come to it, the session waits for it like any
  other. Picking the device that still holds the lease takes a pending `turn_end` back (`lease.revoke_cancel`).
- **A pick that the router's room or day ends** (D-811). The device that gives the session away, or was asked for it
  (`session.upload_request`), is refused after all. It says so with a `session.error` (§3.2), before its release when it
  holds the lease. The session's place is that device again, and a cut reply and queued prompts go on there. A laptop
  that held the lease is granted it as for a pick of the laptop, so that its terminal has it back.
- **What a page may offer**: `canSwitchToLaptop` (stream.md §7.1) is true while the session's place is the machine and
  its home laptop is present. While the session is `paused`, `continueOn` names the other device that would take it now:
  the machine for a session whose laptop sleeps ("Continue on build-box"), also an own machine that is off and that a
  pick starts, the present home laptop for one that waits for the machine. `moveAtTurnEnd` names the picked device while
  a pick waits for the reply to end; for a pick of the laptop `switchAtTurnEnd` is true too, for older pages.
- **Terminals**: a `lease.request` for a session whose place is the other kind of device is refused with `lease_held`
  naming that device, also while no device holds the lease (§6). A `lunafold claude` terminal asks whether to switch the
  session to its laptop (agents.md §4.5).

The router keeps the place as `staysInCloud` (§5.1), which a pick and the creation of a session set. A machine that
reports a `session.state` under its own lease with no revoke pending sets it too: only a session that an older router
gave the machine needs that.

## 5. Leases and epochs

### 5.1 Lease record (DO)

Per session: `lease` = {`holderDeviceId`, `epoch`, `kind`, `status`, `grantedAt`, `expiresAt`, `revoke`: {`reason`,
`when`, `sentAt`, `heardAt`? (the holder's ack), `to`? (the picked device)}|null} or null; `epoch` (integer, 0 before the
first grant, never decreases); `lastHolderDeviceId`
(the last device whose grant became `active`); `pendingContinuation` (Continuation|null); `resumeFrom` (ResumeFrom|null);
`holderReported` (the holder sent `session.state` in this epoch); `holderInstanceId` (the `hello.instanceId` of the
connection that acked the grant, CR-4); `registeredByDeviceId` (§5.3 rule c); `staysInCloud` (the session's place, §1:
true is the machine, false or absent its home laptop); `mayStillRun` ({`deviceId`, `instanceId`, `bootId`, `epoch`,
`until`}|null, §5.6: the holder of a lease that ended without its word; absent means null). Every deadline (`expiresAt`, `mayStillRun.until`,
revoke deadline, grant-ack deadline, machine start deadline, guard expiry, step-up and request expiries) is a stored
column; the DO alarm is set to the earliest of them, never later than `presenceCheckIntervalMs` while any lease exists
or a session needs a runner, and alarms closer than that spacing are merged (CR-27, IM-27). A session that waits for a
laptop that sleeps, or for a device with no open socket, sets no alarm: the device's `hello` or `presence.awake`, or the
owner, ends that wait (D-453). Nor does one in `error`, in a pause that the owner or a device's report ends, or open in a
plain `claude` (`open_in_stale_terminal`).

| `status` | Meaning |
|---|---|
| `granted` | `lease.granted` (or `session.create`) sent, not yet acked |
| `active` | acked (or granted through a `lease.request` reply) |
| `revoking` | `lease.revoke` sent; waiting for `lease.release` |

### 5.2 Grant

1. `epoch += 1`; `lease = {holder, epoch, kind, status: granted, grantedAt: now, expiresAt: now +
   leaseGrantAckTimeoutMs}`; `resumeFrom` = what the previous holder released, or (after expiry or for a first grant) the
   current heads: `{agentSeq: head(agt_<agent>), spaceSeqs: {spaceId: head}, transcript: the current entry of
   sessions/<sid>/transcript.jsonl or null}`.
2. Send `lease.granted {lease, reason, resumeFrom, continuation: pendingContinuation, session}` (or `session.create`).
3. Emit the canonical `handoff` event (key `handoff:<epoch>`) when the holder's device differs from
   `lastHolderDeviceId` (a first grant, `lastHolderDeviceId = null`, included: `from: null`) or a continuation is pending.
   A device that gets a session again which it just gave back (item 8, the brake) makes no second one for the same cut
   reply.
4. On the device's ack: `status = active`, `expiresAt = ackReceivedAt + leaseTtlMs`, `lastHolderDeviceId = holder`.
5. The holder syncs to `resumeFrom`, materializes, resumes, deals with the continuation and then sends `session.state`
   (handoff.md §2.2 A6). **When a cut reply is dealt with** (D-603): the router clears `pendingContinuation` at
   `running`, at `awaiting_permission`, or at `idle` with `cutReply: done`. `idle` alone does not clear it: until then the
   session is `handoff`, no message of the queue is delivered, and an expiry or a release keeps the cut reply. A
   continuation turn that ends before the first `session.state` goes out makes that first state `idle` with `cutReply:
   done`. A device from before D-603 says `idle` without the word right after its resume. Its cut reply waits for its
   `running`, or for its idle release (item 8), which comes after `leaseIdleReleaseMs` at the latest.
6. A grant to a device other than the one in `session.attached` clears `attached` (that terminal is now stale, CR-6).
7. **Kind switch** (CR-5): a request or grant that would change the lease `kind` (`tui` ↔ `acp`) for the current holder
   device is refused with `lease_held` while the session is busy; when idle the router ends the old lease and grants a
   new epoch with the new kind (a running TUI gets the wrapper `stop` event).
8. **Release handling** (CR-2): `continuation` and `resumeFrom` of a `lease.release` are ignored when the releasing
   holder never sent `session.state` in that epoch (`holderReported = false`); the router keeps the previous
   `pendingContinuation` and uses the componentwise maximum of the stored `resumeFrom` and the current heads. A holder
   that never got to `session.state` releases with the continuation and `resumeFrom` it was granted. So does one that
   sent a state but did not deal with the cut reply (item 5): the router keeps its own `pendingContinuation` whenever it
   still has one. Only a release with `needed: false` and the reason `none`, in so many words, from a holder that sent a
   state and was granted that cut reply ends it: a device from before D-603 gives an idle session back that way, while its
   release for a sleep or a move says `needed: false` about a cut reply that it had not started yet. A `reason` or a
   `turnState` that the router does not know counts as `none` or `unknown` for whoever reads it (D-607).
   When the release names files that did not go up (`spaceComplete: false`), they join those that the waiting cut reply
   already names, up to `pendingPathsMax`: the files of two machines can be missing.
   **The brake** (D-606): a device that gives a session back without any `session.state` gets it again only after
   `giveBackDelaysMs`, by how often it did so in a row; a release after a revoke does not count. A `session.register` of
   the session while its sender does not hold it, a `hello` from that device, a `session.state`, a pick, a new message, a
   retry or the owner's answer about a folder's trust sets the count back to nothing. The router sets an alarm for the
   wait only while a message or a cut reply waits.
9. **Revoking a `granted` lease** (CR-20) withdraws it as in §5.4 (no wait for a release) and sends `lease.lost
   {reason: superseded}` to the target if connected. A pick treats a lease in `granted` as held.
10. **No agent on a lease the router has not confirmed** (D-404). A device starts an agent for a grant or a
    `session.create`, a terminal's `restart` included, only once the router has answered a renew of that epoch with
    `ok`, sent at most `leaseRenewIntervalMs` before the start. The reply to a `lease.request` and a `welcome` that lists
    the lease count as such an answer. A device renews as soon as it takes a grant, so the answer is there long before
    the session is. `ok: false` is a lost lease: nothing starts. With no answer the device asks again until it gets one
    or fences itself (§5.5). So a grant that the router withdrew (§5.4) never runs anywhere.
11. **A terminal's lease means that a reply runs** (D-1097). While Lunafold's own sessions are off (config.md §3), a
    terminal has the lease from its prompt until its reply rests: then the conversation goes up, the state becomes
    `idle`, and after `terminalRestMs` without a new prompt the lease goes back (§5.7). An open terminal at rest holds
    nothing, so the session is whoever's types next. A lease whose holder already said `idle` refuses nobody: the router
    ends it (`lease.lost {reason: superseded}`) and grants to the computer that asks.

### 5.3 Fencing

The router accepts a session-scoped write carrying epoch E from device D only if **E = session.epoch** and either
(a) `lease ≠ null` and `lease.holderDeviceId = D` and `lease.status ∈ {active, revoking}` and the write arrives on a
connection of `holderInstanceId` (HTTP commits carry no instance and are checked by device only), or (b) the write is a
commit or `session.events` and `lease = null` and `lastHolderDeviceId = D` (late writes after a release: final metadata
re-stamps, the flush that follows a release), or (c) **E = 0**, `lease = null`, the session was never leased, and
`registeredByDeviceId = D` (the registering laptop uploads a terminal session's state before any lease exists, IM-1).
Events of epoch E are refused after the router emitted `turn.ended {stopReason: lease_lost}` for E (CR-28).
While Lunafold's own sessions are off (config.md §3), a commit of a computer for a session that nobody holds may name
the stored version it goes on from (`seen`) in the place of an epoch: then only that version counts (state.md §13.4,
D-1095). It is no way around a lease: while a reply runs, `lease ≠ null`.
Otherwise:

| Write | Rejection |
|---|---|
| commit touching `sessions/<sid>/**` | `409 stale_epoch` (state.md §13.4: conflict branch) |
| `session.events`, `session.state` | WS `error stale_epoch` |
| `session.ephemeral` | dropped silently |
| `lease.renew` entry | `ok: false` |
| `lease.release` | ack with `result: {stale: true}`; its only effect is the end of a wait for that epoch (§5.6) |

Router-generated events skip the check. Devices never write session state without a lease they believe valid (§5.5).

### 5.4 Grant acknowledgement timeout

If a grant is not acked within `leaseGrantAckTimeoutMs`: the lease is cleared (`lease = null`; `epoch` keeps its value,
`lastHolderDeviceId` unchanged), and §4 is evaluated again; a new grant uses `epoch + 1`. A late ack for the old epoch gets
`error stale_epoch` (a connection-level error without `replyTo`, details `{sessionId, currentEpoch, holderDeviceId}`,
stream.md §2), and the device drops that grant. If the same device is still the desired runner and online, the
router grants it again at once (new epoch). A session request whose lease ends in any way before its session is
registered is `pending` again, so that it waits, and can be cancelled, like any other. A device that gave such a lease
back while its agent started ends that start without a session, and starts again only on a new `session.create`.

An ack means that the device has the lease (D-404). A device that does not take a grant, because it ended that epoch
already, answers `error stale_epoch` with the highest epoch it knows of the session as `details.currentEpoch`. The
router withdraws the grant and evaluates §4 at once; the next grant is above that epoch. The same answer to a
`session.create` keeps the request pending. A device that took a grant just before its connection dropped names it in
`hello.held` (a new process holds nothing). The router takes that as the ack: the lease is `active`, `welcome.leases`
lists it, and the grant is not sent again.

### 5.5 Renewal, expiry, self-fencing

- The holder sends `lease.renew` every `leaseRenewIntervalMs` while it holds any lease (`active` or `revoking`). The router
  sets `expiresAt = receivedAt + leaseTtlMs` for each valid entry and replies `ok` per lease.
- **Expiry** (router, DO alarm): `expiresAt < now` → `lease = null`; if `holderReported` state was `running` or
  `awaiting_permission`, or an `acp` holder sent a `turn.started` and no end of it: emit `turn.ended {turnId,
  stopReason: lease_lost}`, resolve open permissions/elicitations as cancelled (`by: router`), set `pendingContinuation =
  {needed: true, reason: lease_expired, turnState: mid_turn | awaiting_permission, turnId, cutAt: now, fromDeviceId}`,
  with the reply's message (§7); a cut reply that nobody dealt with (§5.2 item 5) stays as it is instead, and a reply
  that the holder had only announced still gets its end. A reply whose prompt still waited for its project (§7) leaves
  none: the next holder gets the prompt itself;
  `resumeFrom` = current heads; send `lease.lost {reason: expired}` if the device is connected; evaluate §4.
- **A reply that the owner stopped is no cut one.** When the holder never reports the end of a reply after the owner's
  `cancel`, because it went away, the expiry or the release ends it: `turn.ended {stopReason: cancelled}`, no
  continuation, no notification, and nobody goes on with it. A prompt that still waited for its project (§7) leaves the
  queue with it.
- **Announced sleep** (D-185): `presence.sleeping` from a laptop lowers `expiresAt` of each of its leases to
  `receivedAt + max(min(flushBudgetMs, sleepFlushBudgetMs), acpCancelWaitMs + agentExitWaitMs + 2000) +
  sleepReleaseGraceMs`, the laptop's sleep deadline. Until `presence.awake` or a `hello` from it, a renew is answered
  `ok` but sets `expiresAt` to no later than that deadline. A machine's `presence.sleeping` changes no lease. Expiry
  then follows the bullet above. The laptop sends no release while its agent runs, and under a sleep budget shorter
  than the agent's stop it kills the agent at the flush deadline, on Windows sooner, rather than let the sleep freeze it
  mid-stop (handoff.md §2.1), so no agent the daemon runs is left to run on after the wake.
- **Self-fence** (device): `fenceAt = sentAt + leaseTtlMs − selfFenceMarginMs`, where `sentAt` is when the device sent the
  latest renew (or grant ack) that the router answered `ok`. Deadlines use a clock that keeps running during system sleep
  (wall clock, with the monotonic clock as a sanity check: fence if either says the deadline passed). At `fenceAt` the
  device stops driving the session at once: cancel the ACP turn, answer open requests `cancelled` and end the agent;
  wrapped TUI: interrupt a running reply (D-402), and the hook guard blocks, with a banner when another device has the
  session or a reply was cut (agents.md §4.4, D-454); unwrapped TUI: the guard; no more session-state commits or events
  under that epoch, unless the router lists the lease again (below); mark the lease lost locally. The time that a
  `welcome` or the reply to a `lease.request` leaves a lease counts from when the device sent the `hello` or the
  request: the answer can take `ackTimeoutMs`. A device renews as soon as a new connection is ready.
  `selfFenceMarginMs` holds an agent's longest stop (`acpCancelWaitMs` + `agentExitWaitMs` + 2 s), so the agent is gone
  before the router ends the lease at `expiresAt`. Before it commits space changes, a device fences every lease whose
  `fenceAt` passed, and a commit never carries a path under the cwd of a lease whose loss the file sync still holds: a
  process stopped past `fenceAt` (SIGSTOP, a paused VM) wakes with its uploads long due, and its late edits must become
  conflict copies when another device had the session since (state.md §8.2).
- **What the file sync hears of a loss** (D-407, D-408): a self-fence, an involuntary loss, or a fence and the loss that
  follows it are one loss. When a turn runs, the device calls `Syncer.OnLeaseLost` with a zero `until` at once, before
  any space commit, and again with the time once the turn's agent is gone. When the last turn ended before the loss but
  after the last acknowledged renew, it calls once, with that end as `until`. When no turn ran since that renew, it
  does not call: every change is a person's. A terminal session counts like any other. Its space and folder are those of
  its registration, and `until` is the end of its turn, or `acpCancelWaitMs` after the loss when the turn goes on.
- **Who had the session since** (D-450): the device then says it with `Syncer.SettleLoss`, for every loss that the file
  sync still holds (`Syncer.OpenLosses`), those that an earlier process left included. `kept` is true when no other
  device had the session after the lost lease. The first of these answers counts:
  - the device's next lease of the session, from `lease.granted`, `lease.request` (§6) or a repeated `session.create`: its
    epoch is the lost one plus 1, so no grant was made in between, or `session.lastHolderDeviceId` of the
    `lease.granted` names this device;
  - `GET /v1/sessions/{id}`, read after a `welcome`, after a loss while connected, and once the file sync runs: the
    session's `lastHolderDeviceId` names this device, and no other one holds its lease. The device asks again until the
    router answers; `404 session_not_found` means not kept.

  A process closed with `4409`, or one that stops for good (below), settles every loss as not kept: the router cannot
  tell the first from the process that replaced it, and answers the second no more.
- After `did-wake`, a wake found afterwards (§2) or any reconnect, a device treats all its leases as suspended until `welcome.leases` (or an `ok` renew
  sent after the wake or reconnect; one sent before answers for a time before it) confirms them; leases missing from
  `welcome.leases` are lost (handoff.md §9). A listed lease whose `expiresAt` is at most `selfFenceMarginMs` after
  the welcome's `serverTime` has reached its `fenceAt`: the welcome does not confirm it, the device self-fences it at
  once and releases it (IM-10). **Suspended** (CR-21): the device sends no
  session-state commit, `session.events`, `session.state` or ephemeral events for that session and starts no new turn;
  output of a running agent is buffered locally; agent-state sync neither commits nor branches the session's
  transcript while suspended. Confirmed (same epoch) → the buffer is sent in order; lost → the
  buffer is dropped (the transcript stays on disk and becomes a conflict branch if it diverges, state.md §13.4), the turn
  is cancelled as at self-fence, and space edits made after the last acknowledged renew go through
  `Syncer.OnLeaseLost` (state.md §8.2). A confirmed `tui` lease whose terminal closed while it was suspended (no
  wrapper has the session open, no known terminal turn) is given back then as at a close while held (§5.7, D-120): once the
  socket is ready, the session is registered without the terminal, then released (`continuation {needed: false}`).
- A lease listed in `hello.held` that the device has already self-fenced is released at once, but not before the agent
  that the fence stops is gone (D-402), with `continuation {needed: true, reason: self_fence}` when a turn was cut
  (IM-10). Since the router still has the lease, the device first sends what it did not get since the last answer: the
  session's conversation and its events (handoff.md §2.1 R4 (2) and (3)), not the space. One that the welcome does not
  list is lost, and its session ends on the device like any lost one.
- **Device deletion** (CR-24): `DELETE /v1/devices/{id}` applies the expiry actions above to every lease of the device.
  Its sessions go to another device once the leases' time ran out (§5.6). A recovery with `passkeys: "delete"` (auth.md §6)
  does it to every lease there is, and leaves nothing that waits: no request, prompt, continuation or mode.
- **Stopped for good** (D-406): a device that the router will not serve again (stream.md §4.3: close `4001`, `4401` or
  `4403`, the third `4409` in a row, `device.copied`, or the same refusals of the upgrade) loses every lease at once. It
  cancels every turn, also one that an agent began by itself after a resume, interrupts wrapped terminals and ends its
  agents. Only then do its lease clock and its file sync stop.
- **A terminal on a computer while Lunafold's own sessions are off** (D-1098, D-1099). The bullets above hold for its
  lease, but for this:
  - **Nobody goes on with its reply.** Its lease ends in the middle of a reply when it runs out, when the daemon comes
    back as another process, or when the computer goes to sleep and gives it back with `needed: true`. Then the router
    notes no `pendingContinuation` and grants nobody. It sets `behind` for the holder, without `filesOnly`: that computer
    has words that are not up yet. Not when the device was removed.
  - **`behind` ends** in one of three ways: that computer commits `sessions/<sid>/transcript.jsonl`, or registers the
    session without it (stream.md §7.5), or the person sends the message again on another computer (`anyway`, §6). A
    commit of another computer ends nothing: it also sends lines that nobody said, as when a window closes there. After
    such an end of a lease the computer always sends its registration once more, also when nothing in it changed: else a
    mark that the router set last would stay.
  - **The terminal is never stopped.** Neither a lost lease nor a hub that is away interrupts a reply, blocks a tool or ends
    the program, and the self-fence only ends the use of the epoch. The daemon does not call `Syncer.OnLeaseLost` for it:
    what a person's terminal edits is ordinary work (state.md §8.2).
  - **A running reply asks again.** When its lease ran out, or never came since the connection was away, the next
    `PreToolUse` or the next `welcome` asks for one (`tui_prompt`). A refusal ends that for this reply.
  - **Only the router's own word counts** (D-1103). An answer that is no error of the router's, such as the page of a hotel's or a
    company's network, is a connection that failed, whatever its status: the device tries again and never stops for good.
- The holder restarting the agent process mid-turn (crash recovery) keeps the lease and continues with a continuation
  of reason `agent_restarted` (CR-24). A machine whose space folder moves releases the sessions it holds there with
  the same reason, cutting a running turn (stream.md §4.1, D-337).
- **Inputs on lease changes** (CR-30, D-607): on revoke `now`, `presence.sleeping`, release, expiry or the removal of
  the device the router closes every open permission and elicitation of the session, and answers arriving afterwards get
  `409 input_closed`. Every question gets its end, once: the holder emits `permission.resolved`/`elicitation.resolved
  {by: runner, outcome: cancelled}` for the ones it cancels itself, and the router emits the end `by: router` for each
  that has none when it closes them. An end that comes for a question that has one is a duplicate (stream.md §8.5).
- **A question of a plain terminal** (`PermissionRequest` hook, D-685) waits on while the lease is only suspended, that is
  while the connection is away and the holder has not fenced itself yet: the router still has the question, and an answer
  that came meanwhile reaches the hook after the next `welcome`. A question that is asked in that time goes out once the
  connection is back, if the terminal has not answered it by then: the computer then asks for the lease of a session
  whose terminal still waits. A message that somebody types there without the connection begins a reply with its name like
  any other, so that a question of it, and a Stop, find it afterwards. When the lease really ends (self-fence, loss, release,
  sleep, another epoch) and no other device has the session, the hook gives **no decision**: the agent asks in its own
  terminal. Once this computer has a lease for the session again and the terminal still waits, the session says so (state
  `awaiting_permission` with `terminalAsk: permission`). When another device has the session, the hook refuses and names
  that device. A session can have several open questions of its terminal; each has its own request and its own end, and the
  session is `running` again only after the last one.

### 5.6 Revocation and release

- `lease.revoke {when: now}`: holder acks, cancels the turn (ACP `session/cancel`; wrapped TUI: interrupt; unwrapped TUI:
  the guard denies further tool calls), answers open inputs `cancelled`, emits `turn.ended {stopReason: handoff}`, runs the
  final flush (handoff.md §2), then sends `lease.release` with `continuation.needed = true` if a turn was cut. Router:
  if no release within `revokeDeadlineMs` of the holder's ack, it treats the lease as expired (§5.5), the old holder is
  fenced by the next grant's epoch, and that grant waits as the next bullet says. A holder that has not acked, since it
  or the router was out of reach, has not heard that it must stop: its lease ends only at its `expiresAt`, when that
  holder has fenced itself (§5.5).
- **The next machine waits for the old one** (D-401). A lease that the router ends before its `expiresAt` and without its
  holder's release (a revoke or drain deadline, device deletion, a `hello` from another system, §2) may still be driven
  by that holder. The router keeps `mayStillRun` with that `expiresAt` as `until`, and before
  `until` it grants the session to no process but that holder's own. All else goes on as §4 says: the state is `handoff`
  and the machine is started meanwhile. `lease.request` answers `lease_held` with the old holder. The wait ends early
  when the old holder's `lease.release` for that epoch arrives (still answered `{stale: true}`), or when a new process
  with its `bootId` says `hello`, since the old one is gone then (§2). A lease that runs out by itself leaves nothing to
  wait for: its holder has fenced itself and ended its agent by then (§5.5).
- `lease.revoke {when: turn_end}`: holder acks and lets the turn finish; at turn end it does not start queued work, runs
  the final flush and releases with `continuation.needed = false`. No deadline while the holder keeps renewing.
- `lease.release {epoch, continuation, resumeFrom}` (holder-initiated or answering a revoke) says that the session's
  agent is gone (handoff.md §2.1 R6, D-402): router validates the epoch
  (§5.3), stores `pendingContinuation` (if `needed`) and `resumeFrom`, sets `lease = null`, keeps
  `lastHolderDeviceId`, and evaluates §4.
- `lease.lost {reason: superseded}` is sent when the router clears a lease while the holder is connected (revoke deadline
  passed, device revoked: `device_revoked`).
- `lease.revoke_cancel {sessionId, epoch}` (CR-19, acked): the router withdraws a pending `turn_end` revoke (the owner
  picked the holder again, §4.1); the holder continues normally, including starting queued work.
- A holder ignores `lease.revoke`, `session.prompt` and `session.cancel` whose `epoch` is not its current epoch for that
  session (acks them with no effect, CR-29). After an `ok` renew of a new epoch E′ the device commits only under E′.

### 5.7 Idle release

A holder whose session is `idle` with no queued prompt delivered to it and no pending continuation releases the lease
after `leaseIdleReleaseMs` (`continuation: {needed: false, reason: none, turnState: idle}`). Terminals do not hold leases
while idle; a terminal prompt requests one (§6). A terminal's lease goes back when its terminal closes and no wrapper
has the session open, no terminal turn runs and no `tui` grant is bringing it back: at the close of the last wrapper,
and after an unwrapped `claude`'s `SessionEnd` once its process is gone and no other process has the session open
(D-128). The session is registered without the terminal first, then released as above after the final flush
(handoff.md §10); a lease suspended at that moment goes back once confirmed (§5.5, D-120).

**While Lunafold's own sessions are off** (D-1097) a terminal's lease goes back `terminalRestMs` after its reply rested,
also while the terminal stays open. A reply rests when it ended, was interrupted, failed, or its process is gone, and also
when a prompt never became a reply, since another hook of the person stopped it. Before it says `idle` the computer
uploads the conversation alone, for at most `terminalFlushMs`: not the lazy set, and it does not wait for files. A file
that changed after that upload goes up once more before the lease goes back: Claude Code can write a line late, and the
other computer would go on without it. When that did not work in time it releases with `needed: true`, which sets
`behind` (§5.5).

## 6. Device lease requests (`lease.request`)

| `reason` | Sent by | Router decision (first match) |
|---|---|---|
| `tui_prompt` | laptop daemon, from the `UserPromptSubmit` hook | lease held by another device, a wait for another process (§5.6 `mayStillRun`), or the session's place is the machine (§1, details name it) → `lease_held`; else grant (`kind: tui`) |
| `tui_started` | laptop daemon, from `SessionStart` (source `startup`/`resume`) | as `tui_prompt`, but a refusal only produces a warning (the session start cannot be blocked) |
| `local_new` | daemon or runner starting a new ACP session itself (CLI) | held by another device, a wait for another process (§5.6), or its place is the other kind of device (§1) → `lease_held`; else grant |
| `local_resume` | `lunafold claude --resume`, CLI resume | as `local_new` |

A request for the lease the device holds already is answered with it. The place counts for every other one, also while a
pick takes the session away from the device that asks (§4.1). Only a laptop has terminals: `tui_prompt` or `tui_started`
from a machine is `forbidden`. A laptop takes a session of another laptop that no device holds: the owner sits at it. It
does not while the other one is `behind` with it (stream.md §7.5): `lease_held` names that one. The router never answers
`mode_forbids` (D-451); an older one does, in its cloud mode, and a device then prints agents.md §4.4's text for it.
Unregistered sessions must be registered first (`session.register`); unknown → `session_not_found`. A grant through a
request is `active` at once (the ack is the reply) and emits the `handoff` event (reason `prompt`, the GrantReason of every
request grant) when the device changes. A device never
takes a lease the router did not give it. Kind switches follow §5.2 item 7.

**While Lunafold's own sessions are off** (config.md §3; D-1097, D-1100), `tui_prompt` and `tui_started` of a computer are
refused for two reasons only, and `lease_held` says which one in `why`:

| `why` | When |
|---|---|
| `running` | another computer holds the lease and its reply runs: `running` or `awaiting_permission`, or it said no state yet under this lease |
| `behind` | nobody holds it, and another computer has messages of the session that the router lacks (`behind` without `filesOnly`) |

A person who sends the message again goes on without what is missing: the request then says `anyway: true`, only with
`tui_prompt`, and the router grants and forgets `behind`. A reply that runs refuses with `anyway` too.

The place of the session, a wait for another process (`mayStillRun`) and files that wait (`filesOnly`) refuse nobody: the
text of the conversation decides which copy is newer (state.md §13.4). A grant comes with `transcript`, the stored
conversation and the device that wrote it last, so that the hook knows at once whether its terminal is old (agents.md
§4.1). The router does not compare: it grants also to an old terminal.

- **Terminal attachment** (CR-6): `409 open_in_terminal` (prompts, §7) applies only while the attaching laptop is
  present and either holds the lease or is the desired runner; otherwise the attachment is stale and ignored.
- **Unwrapped stale TUI** (CR-5): when a laptop loses the lease of a session that is open in an unwrapped terminal and
  a terminal prompt arrives there, the hook guard blocks it. When the laptop is granted a session that is open in a live
  unwrapped terminal there (the agent's session file names a live pid), it registers the session again with `attached
  {kind: tui, wrapped: false, pid}` (`session.register`), then releases with the granted continuation; the router then
  derives `paused(open_in_stale_terminal)` (§3.2, §4) instead of granting the laptop again.
- **Remote modes** (SEC-6, D-341, D-342, D-343): every device, a machine too, refuses `session.create` and
  `session.set_mode` (stream.md §5) with an `agentModeId` outside its list: a laptop's `remoteSessionModes` (config.md
  §1), a machine's `DEFAULT_REMOTE_SESSION_MODES`. `DEFAULT_SESSION_MODE` (`default`) is on every list, and a mode of
  `NEVER_REMOTE_SESSION_MODES` (`auto`, `bypassPermissions`, `dontAsk`: a model or nothing answers a permission
  question) on none; two of them are taken with the owner's yes (§6.1). The router refuses the others, and the two
  without the yes, already (`422 not_allowed`, files-api.md §10.3, §10.9). A refusal is
  `session.create_failed {code: mode_not_allowed}`, and for `session.set_mode` the answer `error mode_not_allowed`
  after a canonical `notice` with title `Mode not changed` (D-143). A session the web starts with no mode starts in
  `DEFAULT_SESSION_MODE`. After every `session/resume`, before any prompt, the device puts the agent into the
  session's mode; inside the agent it turns off Auto and Bypass permissions, but for the owner's pick (§6.1), and leaves
  the options into a mode it does not take out of a question (agents.md §2.4). The web page cannot read a laptop's
  setting: it offers the modes of §6.1, starting a new session on the owner's default (`newSessionModes`, config.md §6),
  else on `DEFAULT_SESSION_MODE`, and shows the device's refusal.
- **Folder trust** (D-344 to D-346, D-348): next to its mode list, every device checks the session's folder on its own
  disk before it starts an agent, for `session.create` and for a `lease.granted`, unless that one goes on with a reply
  that a move cut (agents.md §3.9). A folder whose own files can run commands or let the agent act without asking starts
  only when the `trust` it got covers them, or where the agent itself trusts the folder (on a laptop always; on a machine
  while the router holds no record). Else the request or session waits as `paused(trust_needed)` for the owner's tap
  (files-api.md §10.3). A reply that a move cut never waits: it shows one `notice` for what is new. One that was cut for
  another agent (`agent_restarted`, §6.1) waits like a prompt at rest, since no agent ran the folder's files as they are
  now.

### 6.1 The permission modes, and the two that need the owner's yes (D-370, D-374 to D-377)

| Mode of Claude | Name on every screen (`SESSION_MODE_NAMES`) | What a pick on the web needs |
|---|---|---|
| `default` | Ask me; every new session's mode until the owner sets another default | nothing |
| `acceptEdits` | Accept edits | on a laptop a step-up or the owner's yes (auth.md §4.4) |
| `plan` | Plan | nothing |
| `auto` | Auto mode: a second model checks each action | the owner's yes (auth.md §4.5) |
| `bypassPermissions` | Bypass permissions: nothing asks | the owner's yes (auth.md §4.5) |

The last two are `OWNER_YES_MODES`. `dontAsk` is never offered. The few actions that Claude Code asks about in every mode
reach the owner as any question does: Lunafold answers none. The modes are Claude's: another agent brings its own, and a
mode never carries over from one agent to another.

- **Only a pick leads into them** (D-374). A **pick** is the owner's choice in the picker (files-api.md §10.9) or in New
  session (§10.3), where the page names the mode, also when it is his default. A request or a message that names no
  mode means `default`, never one of these. The router keeps the pick with the session and sends it as
  `pickedModeId` of `lease.granted` while the session is in that mode, waits for it, or is in `plan`. The pick ends with
  the next one, when the device refuses it, when a terminal takes the session, when the yes ends, and when the session
  goes to another mode in any other way (the answer to a question, a mode the agent went to by itself). What a device
  reports can end a pick, never make one, and a request that a machine answers with a session that ran before, or that
  another device registered, is refused (stream.md §5).
- **Plan ends no pick** (D-376), whoever goes there: the agent by itself, or the owner in a session that is in its picked
  mode. The agent stays open for the pick, and its plan-exit question offers the way back into it. Out of a Plan that the
  owner picked only his answer or his next pick leads: an agent that goes to the picked mode by itself is put back. The
  router does not take such a report for the session's mode, so when the device goes away before it put the agent back
  the next grant names `plan`. His answer is an `allow_` option of a question whose tool call has the kind
  `switch_mode`. A device whose own list leaves `plan` out goes on with such a session in `default`, not in the pick.
- **Where a pick goes along** (D-374). The router keeps the kind of device that a pick of a mode was made for. After the
  cloud machine ran the session, a laptop gets one that was made for the machine only once the owner picked that laptop
  himself (`run-on` or `bring-back`, §4.1): the machine's programs could write into the conversation that the laptop goes
  on with. Else the grant names no pick, and `default` as the wish, or `plan` for a session in Plan, which asks first
  too. So a laptop that gets the session in any other way asks, such as one that an older router gave it by itself.
- **What a session shows** while no device runs it: one of these modes only as the owner's pick, and only where that goes
  along. Without one, as after a terminal that had the session in such a mode closed, `agentModeId` is for viewers the
  mode in which the next reply from the web runs: `default`, or on the cloud machine `acceptEdits` (agents.md §2.4).
  `lease.granted` names the mode the router saw last. While a device runs the session for the web, only the modes that
  its runner reports count, not a record of the transcript, which the agent can write.
- **Each device decides.** It takes one of these modes, from `session.create`, `session.set_mode` or `pickedModeId`,
  only while the yes that it checked itself covers the mode for that agent (auth.md §4.5), and on a laptop with a
  `remoteSessionModes` of its own only when that list names the mode (config.md §1). After a resume the pick comes
  first; without one, a mode that the agent, a transcript or the router's snapshot names is taken only when it needs no
  yes (agents.md §2.4).
- **An agent is opened for one pick** (D-375). The start of an agent (`_meta`, agents.md §2.4) turns off both modes, or
  all but the owner's pick, for the life of that process: in the order of `OWNER_YES_MODES` an agent opened for one mode
  serves the ones before it too. When the owner picks a mode that the running agent was not opened for, the device
  answers `session.set_mode` with `invalid_state`, so that the router keeps the wish, and gives the session back: at
  once when it is idle; during a reply at the agent's next permission question, which is not shown (one that is open is
  cancelled), with the reply cut and continued (`agent_restarted`); else when the reply ends. An elicitation is never
  cut. The next grant names the pick, and its agent is opened for it, once the folder's files are trusted (§6). A
  session in which no prompt ran yet has no transcript to resume from, so it keeps its agent as during a reply. A pick
  of a mode that the agent does serve takes effect at once, also during a reply; only a pick of one of the two at an
  open permission question, as after Plan, cuts the reply there all the same, since no change of the mode answers that
  question. When the agent is open for more than the new mode, the device gives the session back once the reply ended.
- **When the yes ends**, or a laptop's own list stops naming the picked mode, a device puts every session with that pick
  into `default` at once, during a reply too, records it as a mode it set, and gives the session back when the reply
  ended; an agent that does not go is stopped with its reply. When the yes ends the router keeps `default` as the wish
  for every session that had a pick (files-api.md §10.9), for one that a device runs from its next lease on, and starts
  a request that waits for a device in `default`.
- **Terminals** keep their own mode. The command that starts Claude again in a wrapped terminal (handoff.md §5) names the
  mode, since nobody types it (`TUIResumeArgv`, agents.md §2.4): the one that this device's own hooks saw in a terminal
  last, never Bypass permissions, and never Auto mode on the word of a transcript, which the router can write.
- **Older parts.** The router gives these modes only to a device that announces the capability `owner_yes` (stream.md
  §5): it refuses a pick for another one (`device_outdated`, files-api.md §10.3, §10.9) and grants it such a session
  with no pick and that same wish. A laptop that does not know `owner` takes only the modes of its own list, by
  default neither of these; a machine of version 0.1.3 or older takes any mode that the router names, so it must be
  updated. A router that does not know them
  sends no `owner`, so a device takes neither. A page that does not know them offers the other three.

## 7. Prompt queue

- Per session, FIFO, at most `promptQueueMax` entries (`409 queue_full` beyond). Created by `POST
  /v1/sessions/{id}/prompt` (files-api.md §10.6): content ≤ `promptMaxBytes` serialized; `text` blocks MUST be supported;
  `image` blocks with `lunafold-blob:` URIs COULD. Prompts to a session attached to a terminal get `409 open_in_terminal`
  unless the attached wrapper has capability `prompt_injection` (COULD; delivered through the wrapper).
- **Delivery**: the router sends `session.prompt` for the head of the queue when the session has an `active` lease of kind
  `acp` (a `tui` lease only when the attached wrapper has `prompt_injection`), the
  holder reported `idle` in the current epoch, there is no pending revoke, no `session.set_mode` of the epoch waits
  for its answer (files-api.md §10.9: the prompt runs in the picked mode), and the holder is the desired runner. The
  entry becomes `delivering`; the holder's ack sets `deliveredEpoch` and `deliveredAt`. The entry leaves the queue
  only when the router accepts a canonical `turn.started` carrying its `promptId` (CR-3); the router then keeps it with
  that reply (next bullet). One that names it as `waits` (environment.md §10.1) leaves it there: it is the running reply's
  prompt, so no viewer sees it as queued and `queueLength` leaves it out. While a cut reply waits (§5.2 item 5) nothing is
  delivered. No ack within
  `promptDeliveryAckTimeoutMs` (or the socket closes) → back to `queued`, delivered again (at-least-once; holders dedupe
  by `promptId` against the `turn.started` events of the session). When the epoch ends (release, expiry, revoke)
  every `delivering` entry returns to the head of the queue in its original order; if the lease expired after a
  delivery without a `turn.ended`, the pending continuation is `needed: true` so the next holder checks the transcript
  for that prompt before re-running it (handoff.md §11 rule 7).
- **A message stays with the router until its reply has ended and the conversation that has it is stored** (D-604). It is in
  one place at a time: the queue, a reply, or a cut reply.
  - A reply ends by itself with every `turn.ended` but `handoff` and `lease_lost`. When a person stopped it, or it ended in
    an error, its message is done: it is not sent again.
  - After any other end the message stays with its reply until its copy comes, an `acp.update` with its `promptId`, which a
    device sends only of a conversation that it stored (state.md §13.4). Until then it counts as not stored while
    `sessions/<sid>/transcript.jsonl` is not newer than at the reply's end. A release whose `resumeFrom.transcript` names
    one comes after all of that. The start of the next reply keeps only the last message that is not stored, so there are
    at most two.
  - A lease that ends before that makes it the message of a cut reply with `turnState: unknown`: the next holder looks for
    it, and nothing is said when it is there (handoff.md §11 rule 2). Its reply was not cut, so no notification goes out.
    After a release that holds only for a message that is not stored. After an expiry it holds for a stored one too: only a
    holder sends the lines of a conversation, and the last ones are still missing at the pages (D-987). A reply that was
    cut after a message that is not stored has the second message, which goes to the head of the queue as one that was
    delivered before (handoff.md §11 rule 7).
  - When the reply is cut, by a release or an expiry, the message goes into `pendingContinuation.prompt`, and `turnId`
    there is the reply that first began with it, or that first waited with it (`waits`): the conversation can have it
    since then (D-966). The router takes no `prompt` from a release.
  - When the next holder says `running` or `awaiting_permission`, the message belongs to the reply that runs now, also
    when that one's `turn.started` does not name it (a terminal, a device from before D-604). So machines can die one
    after the other, and it is still there.
  - When a reply of the source `continuation` that does not name the message ends by itself, the message may still have
    to be sent (handoff.md §11 rule 2). The router keeps it until the holder says `idle`, which is the end of its reply
    too, or starts another reply; it stays with that one when its `turn.started` names it, and goes otherwise.
  - Where a release ends the cut reply (§5.2 item 8), its message goes too: the holder says that nothing is left.
  - `agent_auth_failed` puts it back into the queue (below), and the whole cut reply that it belonged to ends with that.
  - `agent_crashed` is no end for the message: the holder starts its agent again and looks for it, or gives it back.
  - A `delivering` message without a `turn.started` stays in the queue, not in the cut reply. The first message of a new
    session comes with `session.create` and is held the same way from its register on.
- **Agent auth failure** (CR-18): when a turn fails because the agent rejected its credential, the holder emits
  `turn.ended {stopReason: error, error: {code: agent_auth_failed}}` (no `session.error`), reports `AgentAuthStatus.ok:
  false` with warning `agent_auth_failed`, and releases with its continuation (the one it was granted until a turn of
  the epoch has run to its end); the router puts the turn's prompt (from
  its `turn.started`) back at the head of the queue and the session becomes `paused(agent_auth_failed)`.
- **Outbox** (CR-26): the router keeps, per device, every unacked R→D message that has an `id` and re-sends them in send
  order after the next `welcome` (stale ones are dropped by epoch checks). Devices re-read locks
  (`GET /v1/ns/{ns}/locks`) after every `welcome`.
- A queued prompt on a session without a runner makes it need one (§4): the router grants and delivers after the grant.
- A prompt for a session whose laptop sleeps stays queued, with the session `paused(laptop_away)`, so a page says that it
  waits and offers `continueOn`. It runs once the laptop is back, or on the device the owner picks (D-453). A plain
  `claude` that has the session open on that laptop keeps it waiting until it closes (`open_in_stale_terminal`, §3.2).
- Prompts are never delivered while a turn runs; the next one goes out after `turn.ended`.
- A session whose cut reply has a message with anything but text is granted as `acp`, also where a wrapped terminal has it
  open: as for a queued message that a terminal cannot take (handoff.md §10).
- The owner can delete a `queued` (not `delivering`) entry: `DELETE /v1/sessions/{id}/queue/{promptId}`.
- The continuation prompt is not part of the queue (handoff.md §11).

## 8. Machine lifecycle (router view)

`machine.state`: `not_configured` \| `stopped` \| `starting` \| `ready` \| `draining` \| `stopping` \| `failed` \|
`offline` (own machine only).

| From | Event | To | Action |
|---|---|---|---|
| `stopped` | some session's desired runner is the machine (never by itself after an owner stop, below) | `starting` | `provider.start()` (machine.md §2) |
| `starting` | runner `hello` within `machineStartTimeoutMs`, without `setup: "running"` (an older runner, or one whose set-up has ended) | `ready` | grant pending sessions |
| `starting` | runner `hello` within `machineStartTimeoutMs`, with `setup: "running"` | `starting`, setting up (`MachineStatus.settingUp`) | nothing is granted; the start deadline ends; the retry count and the last error stay |
| `starting`, setting up | the runner's `presence.awake` | `ready` | reset retries; clear `machine_setup_slow`; grant pending sessions |
| `starting`, setting up | `machineSetupTimeoutMs` after the runner's first such `hello`, the runner still connected | `ready` | warning `machine_setup_slow`; grant pending sessions (state.md §13.6 keeps a grant from waiting behind the sync); a later `hello` of that process does not start the set-up time again |
| `starting`, setting up | runner socket lost past `wsCloseGraceMs` | `starting` (retry) / `failed`; `stopped` when no session wants the machine | a failed start attempt: `machine_start_timeout`, then as for a `start()` error (D-134) |
| `ready`, `stopping` | a new runner process says `hello` with `setup: "running"` | `starting`, setting up | as above; the old process's leases end (§2 Instances) |
| `draining` | runner `hello` (its connection came back, or a new process) | `draining` | the owner's stop or resize goes on |
| `starting` | `start()` error or no `hello` in time | `starting` (retry) / `failed` | retry after each delay in `machineStartRetryDelaysMs`; after the last → `failed`, sessions needing it → `paused(machine_start_failed)` |
| `ready` | owner stop or resize | `draining` | `device.drain {reason}`; machine releases all leases (continuations as needed) |
| `draining` | all leases released, or `revokeDeadlineMs` passed | `stopping` | `provider.stop()`; resize: `provider.resize()` then `start()` if still needed; leases still held at the deadline get the expiry actions of §5.5 with continuation reason `resize` or `shutdown` (CR-23) |
| `starting`, `stopped`, `failed` | runner `hello` (it started by itself, restart policy, own machine), or the runner seen again within `offlineAfterMs` on its open welcomed socket (a stalled process or paused VM sends no new `hello`) | `ready` (a runner that is still setting up gives `starting`, setting up) | reset retries (CR-22) |
| `ready` | runner sends `presence.sleeping {reason: shutdown}` (idle exit) | `stopping` | ack only if no grant is in flight to it and no session wants it; otherwise `error machine_busy` and it stays |
| `stopping` | runner socket closed, provider reports stopped | `stopped` | — |
| `ready` | runner socket lost (not graceful) | `starting` or `stopped` | if a session wants it: poll `provider.status()`; restart per §8 rules; else `stopped` |
| `failed` | owner retry (`POST /v1/machine/start`, session retry) | `starting` | reset retries |
| any (own machine) | runner connects / disconnects | `starting` while it sets up, then `ready` / `offline` | while its power is `on` or `not_stopped` (§8.1). Without a plan, or without a way to stop it and one to start it again, start/stop requests answer `409 machine_always_on` |
| any (own machine) | its power changes (power.md §11, §12) | `stopping`, `stopped`, `starting`, `failed` (power.md §14) | §8.1; the router never calls `provider` |

Neither an owner stop nor an idle exit changes the place of a session (§1): the machine's sessions wait there. After an
idle exit the next prompt starts the machine. After an owner stop (`POST /v1/machine/stop`) nothing starts it by itself:
a session there that needs a runner, such as one whose reply the stop cut, is `paused(machine_offline)` until a person
acts (`POST /v1/machine/start`; a prompt to a session there, or the retry of one in `error`; a new session or a pick,
§4.1, for the machine) or its runner connects again after the stop (D-453).
The runner exits by itself after `idleExitS` without leases and pending work (machine.md §1.6); own machines use
`idleExitS = 0` (never). A runner that cannot reach the router for `idleExitS` while holding no lease also exits (no
router contact needed, CR-22). A lost runner socket waits `wsCloseGraceMs` before the `ready` → `starting`/`stopped`
transition (CR-22). `machine_insufficient_capacity` after the last retry shows the fix "re-run `lunafold setup` to
recreate the machine in another region" in status (CR-38; automatic recreation is not done, DECISIONS.md).

The machine of this section is the oldest `machine` device that is not revoked and has said `hello`, or the oldest of
all when none has. Every other own machine, also a copied server that enrolled (§2, D-403), syncs the spaces and is in
the list of devices. It gets no session, and no row of the table on sessions, leases or `provider` is about it.

**The state of each own machine is its own** (D-619), in `DeploymentStatus.machines` (files-api.md §14.1). The two rows
"any (own machine)" hold for each one by itself: its own connection says `ready` or `offline`, its own power §8.1. So
does the set-up. A `hello` with `setup: "running"` makes that machine `starting`, setting up, and its own
`presence.awake`, or `machineSetupTimeoutMs`, ends that. `machine_setup_slow` is one warning for each machine, names it
(`{deviceId, name}`), and goes with that machine's next `hello` or the end of its set-up. Nothing that one machine says
changes the state of another one.

### 8.1 An own machine that stops, is off or starts (D-758, D-759)

The owner stops and starts an own machine (power.md §11, §12), and nobody else does. It is as with a machine that he
stopped (above), but for one thing: a start costs money and needs his unlock, so **a prompt alone never starts one**. In
§4, `machineTarget()` returns `paused(machine_offline)` for it while it stops, is off, starts or is not connected. A
session that runs a reply there is not asked again: it keeps its lease until the reply ends.

| Power | A session whose reply runs there | Any other session there | A pick, a new session with this `deviceId` |
|---|---|---|---|
| `on`, `not_stopped` | goes on | runs, or `paused(machine_offline)` without a connection | taken; without a connection `409 machine_unavailable` |
| `stopping`, `reply` | stays `running` or `awaiting_permission` until the reply ends; nothing new is delivered to it | keeps its state while it needs no runner; a prompt is taken, stays queued, and the session is `paused(machine_offline)` | `409 machine_unavailable`, reason `machine_offline` |
| `stopping`, `saving` or `going_off` | the machine cut it (`now`) and released it: `paused(machine_offline)` with a continuation | the same | the same; taken when the machine starts again after this (`next`) |
| `off`, `not_started` | none | the same | with a way that works now: it starts the machine and is taken, `403 step_up_required` without the unlock. Else `409 machine_unavailable` |
| `starting` | none; in a restart as in `off` | the same | taken; nothing starts twice |

- **Everything waits in its place.** After the machine's next `hello` the queued prompts and the cut replies go on by
  themselves, oldest first as always. The owner can pick another device for a session instead (§4.1).
- **A cut reply that the machine has** and did not deal with yet (§5.2 item 5) is a reply that runs there: the stop waits
  until it went on and ended. One that no device has, or that `now` cuts once more, stays with the router and its message
  until the next start.
- **A message that only waits for its project** (`waits`, §7) is none. The stop does not wait for it: the router revokes
  that lease at once (`stop`, `now`), also when the wait shows only after the Stop. The message is back in the queue, and the
  session waits like any other there.
- **A change of the agent** (handoff.md §13) waits like the session: `paused(machine_offline)` until the machine is there
  again, however long that takes. A new agent that runs there and has not answered yet is a reply that runs there. The
  stop waits for it, and names the session that the owner sees. When `now` cuts it, or the machine goes off by itself,
  another one starts after the next start.
- **A pick is his Start,** and so is a change of the agent there. The router checks the unlock and the start first and
  changes nothing when one is refused, so a
  session never moves to a machine that stays off. An admin's token needs no unlock (auth.md §4.4). A new session without
  a `deviceId` waits and starts nothing.
- **The start waits for what has to come first** (D-763). While another device than the machine has to send something of
  the session (`lacks()`, §4), the pick takes the unlock and orders no start: the router may have no room for it, and the
  session then stays where it is (§4.1). It orders the start once it has all of the session and no other device holds the
  lease. Until then the session is in `handoff`. The wait ends without a start when the session's place changes, by a pick
  or by such a refusal, when the session is archived, in a recovery, and when somebody starts the machine meanwhile. Where
  no way works at that moment, the machine stays off, as for any other session there.
- A page offers "Start and send" for a prompt to such a session: `POST .../start`, then the prompt, which goes like any
  other from then on (files-api.md §10.8). When the start is refused, nothing is sent and the text stays in the box.
- **A session in a terminal there.** Only a laptop's terminal can hold a lease (§6), so somebody works in it by himself:
  an ssh session with `docker exec`, and an agent in it. The router does not know it. The machine reports it as a
  program, by its own name (power.md §11.5), and the Stop asks before it ends it. What it wrote is saved like everything
  else (power.md §11.3).
- The machine ends its sessions itself in the step `save`, with the continuation reason `shutdown`; no `device.drain` is
  sent.

## 9. Mode changes

`PUT /v1/mode` changes no lease, no grant and no session (§1, D-451). A router older than D-450 moves sessions on it and
when a laptop wakes: it revokes with reason `mode_change` or `return_to_laptop`, which a device handles like any other
revoke (§5.6).

## 10. Timers and limits used here (values in config.md §9)

`deviceHeartbeatIntervalMs`, `offlineAfterMs`, `duplicateCheckMs`, `newcomersMax`, `wsCloseGraceMs`, `presenceCheckIntervalMs`, `leaseTtlMs`,
`leaseRenewIntervalMs`, `selfFenceMarginMs`, `leaseGrantAckTimeoutMs`, `leaseIdleReleaseMs`, `giveBackDelaysMs`, `revokeDeadlineMs`,
`sleepFlushBudgetMs`, `sleepReleaseGraceMs`, `freezeDetectMs`, `handoffSyncStallMs`, `resumeRetryCount`, `resumeRetryDelayMs`, `machineStartTimeoutMs`,
`machineStartRetryDelaysMs`, `machineSetupTimeoutMs`, `idleExitS`, `promptQueueMax`, `promptMaxBytes`,
`promptDeliveryAckTimeoutMs`,
`awaitingInputMaxS`, `turnMaxDurationS`, `machineDailyRunMaxS`, `apiSpendDailyMaxUsd`, `machineSpaceMaxPercent`.

## 11. Runtime limits (SEC-11)

- `awaitingInputMaxS` (setting): a permission or elicitation unanswered this long is cancelled by the holder; the turn is
  cancelled, and the session becomes `paused(input_timeout)` with continuation reason `input_timeout` (the next prompt or
  an owner retry continues it).
- `turnMaxDurationS` (setting, cloud turns only): the runner cancels a longer turn (`turn.ended {stopReason: cancelled}`,
  notice "Turn time limit reached", event key `notice:<turnId>`).
- `machineDailyRunMaxS` and `apiSpendDailyMaxUsd` (settings; 0 = no limit): the router sums machine run time (from
  the runner's `hello` to `stopped`) and the reported API cost (`usage_update` cost of turns billed to an API key,
  agents.md §3.6) per UTC day in `MachineStatus.usageToday`. When either is reached: sessions that would need the machine become
  `paused(budget_exceeded)`, the machine's leases are revoked with reason `stop` (`turn_end` while a turn runs, else
  `now`), and the machine idles out. Laptop runs are not
  limited. The API cost figure is the agent's own report, not a bill (DECISIONS.md open questions).
