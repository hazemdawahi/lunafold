# Handoff sequences

Implemented by: A3 (release/acquire on devices, continuation, TUI wrapper), A2 (flush, materialize, resume, turn state),
A1 (sync to `resumeFrom`), B1 (decisions, grants, expiry, machine start), C1 (provider start). States, leases and the
desired-runner function are in modes.md; messages in stream.md. "Laptop" = the session's home laptop (modes.md §2);
"machine" = the cloud machine's runner. Timers are config.md §9 names.

## 1. Common rules

- The router decides; devices act only on `lease.granted`, `lease.revoke`, `session.create`, `device.drain`, or their own
  lease requests and releases. A device never runs a session without a lease it believes valid (modes.md §5.5).
- Every step can be repeated safely (§12). Any device may disappear at any step; the lease TTL and fencing make that safe.
- Nothing moves a session but the owner's pick (modes.md §1, §4.1, D-450). A turn is cut only by: laptop sleep, lease
  expiry, a pick with `when: now`, machine drain. What a sleep, an expiry or a drain cut goes on where it ran, once that
  device is back, or on the device the owner picks.

## 2. Common procedures

### 2.1 Release (holder H, session S, epoch E)

| Step | Action | Limit |
|---|---|---|
| R1 | Stop taking work for S (do not start queued prompts; the router keeps them) | — |
| R2 | If the release cuts a running turn: ACP → `session/cancel`, answer every open permission/elicitation `cancelled`, wait for the `session/prompt` result (`stopReason: cancelled`); TUI → §10. A turn whose `turn.started` the router did not take (its prompt waited, §11 rule 1) counts as no cut: no `turn.ended`, and the router still has its message in the queue. When that `turn.started` is on its way, only the router's answer tells. Record Continuation `{needed: true, reason, turnState: mid_turn \| awaiting_permission, turnId, cutAt: now, fromDeviceId: H}`; emit `turn.ended {stopReason: handoff}`. An ACP turn whose end never reached the router (no network) gets it from the router at R6 | `acpCancelWaitMs` |
| R3 | ACP: close the adapter's stdin, wait for the adapter and its `claude` child to exit, then kill the process group (SIGTERM, SIGKILL after 2 s) | `agentExitWaitMs` |
| R4 | Final flush, no debounce, in this order (CR-7). Before (1), a holder whose latest `ok` renew is older than `leaseRenewIntervalMs`, or whose lease is suspended, renews once; unless the router confirms the same epoch it flushes no space change as the holder (it skips (1): `spaceComplete: false`), and a renew answered `ok: false` loses the lease, so the space edits made after the last acknowledged renew go through `Syncer.OnLeaseLost` (state.md §8.2; a device stalled past `revokeDeadlineMs` reads the revoke after the router has ended the lease). (1) the session's space: first the paths the cut turn touched (tool calls of the turn; Go: `Syncer.Flush(ctx, space, touched...)`), then every other pending change of the space; beside it a computer sends its environment files (values.md §4.5), for at most `valuesReadyWaitMs`; (2) S's resume set (state.md §13.3) with `epochs[S] = E`, plus changed lazy files of S up to `sessionLazyWarnBytes` in total (CR-9); (3) tail the transcript to its last complete line and send the remaining canonical events (wait for acks). The transcript cut never splits a compaction: the flush waits up to 5 s for the end of an open one, else it commits only what is before it, as every other upload does (state.md §15.4; CR-8, D-409). A space change blocked by another principal's lock becomes a conflict copy listed in `continuation.pendingPaths` (CR-16); inside `.git` it stays pending instead (state.md §12.3) and is listed the same way (`Syncer.PendingPaths`). A big file is no part of the flush and is not listed: its own transfer brings it, and what the new device waits for it asks there (A2). (4) When a turn was cut and the agent keeps the text it was writing in no file (`CutReply`, agents.md §1), send that text as the event `cut:<messageId>` (stream.md §8.4) and put it into `continuation.cutText`. Part (1) runs while the agent stops, so once the agent is gone H flushes the space once more, only what changed since (`Syncer.FlushRest`), inside the same deadline (D-608). A file of up to `blobBatchItemMaxBytes` that changes while it is sent goes up as one whole reading, a larger one leaves the round, and neither fails it (state.md §4.1). What is then still nowhere but on H is named in `pendingPaths` too, with `spaceComplete: false` (`Syncer.UnsentPaths`). On a computer a project that waits for its first copy (state.md §2.5) is part of (1), in both of its flushes, only when S goes to another device (reason `owner`, `bring_back`, `return_to_laptop` or `mode_change`), and only the project of S's folder. The space is complete without the others, and of their files `pendingPaths` names only those that the cut turn touched. On a server each such project is part of (1), since no other machine has it. The flush fails when the router refuses one, for an S that goes to another device only when that one is S's own, and `pendingPaths` names them. When the router refuses the flush of such a release for its room or its day, H says so with `session.error` (modes.md §4.1) before R6 | rest of the budget |
| R5 | Build ResumeFrom: `agentSeq` = the `seq` of H's last commit in the agent namespace (else H's applied seq); `spaceSeqs[space]` = the seq of the last flush of that space that worked; `transcript` = the committed entry of `sessions/S/transcript.jsonl` (`version`, `size`, `contentId`) or null. When H's copy of the conversation was put aside (state.md §13.4), it is the stored entry. After a successful resume-set flush H sends `session.register` with the `stateSync` it now has, before R6: a router still holding `metadata` would otherwise wait for an upload request a sleeping laptop may never answer (modes.md §4). A registration that names an open terminal goes out also when H sent the same one before, and H waits for its answer (D-606). When a part of S did not go up, or H had no time or got no answer to know that it did, H says so with `behind: true` in a registration before R6, whatever the release is for (stream.md §7.5): else the next device would go on without it. This registration may take half of the time between the flush deadline and the end of the budget (D-867) | — |
| R6 | Send `lease.release {sessionId: S, epoch: E, continuation, resumeFrom}`; resend until acked. Only once R2 and R3 have ended, whatever the release is for: it says that the agent is gone (D-402). Under a budget shorter than R2 and R3 together (`acpCancelWaitMs` + `agentExitWaitMs` + 2 s; logind's 4.5 s), R3 ends at the flush deadline with SIGKILL to the process group (D-185). For a terminal it says that the reply has ended, or that the guard denies every further tool call of an unwrapped one (§10) | — |

**A terminal's release** (§10) flushes the same way: H has the lease confirmed, flushes the folder that the terminal's
registration names, names that flush's seq and what is missing, and registers the session after the flush and before R6.
Its wait for the end of the terminal's reply takes at most half of the budget. A closed terminal that works again before
R6 keeps its lease. A session that never got ready on H (A2 to A3 did not end) goes back without a flush of its
conversation: the copy on H may be an old one.

**A release that sends no files** (H started again after a crash, or stopped its agent because it lost the router,
modes.md §5.5) names what is only on H all the same: `pendingPaths`, with `spaceComplete: false`.

**A reply that the owner stopped is not a cut one.** When the release comes while its stop is still under way, its
`turn.ended` says `cancelled` and the continuation is `{needed: false}`: nobody goes on with it. Nor with the message of a
granted cut reply that waited behind it (§11 rule 2): the reason is `none` then, in so many words (modes.md §5.2 item 8).

**A cut reply that H was granted and nobody dealt with** (§11 rule 5) goes back with R6 as it came, whatever the release
is for: a pick, a sleep, a stop, a fence, a failed sign-in, an agent that crashed. A reply of H's own whose agent
crashed goes along too while it has not gone on under a new agent (§11 rule 2), with this release's reason.

No turn cut: Continuation = `{needed: false, reason: <cause>, turnState: idle, turnId: null, cutAt: null, fromDeviceId: H}`.
Budget: the sleep budget for sleep (`sleepFlushBudgetMs`, less where the system allows less: 4.5 s under logind's
default, D-184; on Windows 1.5 s with classic sleep and 3 s with Modern Standby, D-429), `sleepFlushBudgetMs` for a stop
(`windowsShutdownBudgetMs` when Windows signs out or shuts down), `revokeDeadlineMs` for `lease.revoke {when: now}`, none for turn-end
and idle releases. When the budget ends before R6, H stops; the lease then expires (§4, or at the deadline of an
announced sleep, §3) and the next holder starts from what H had committed. R6 never goes out while the agent runs: a
release sent then would let the next holder start beside it (D-185, D-402). A budget shorter than R2 and R3 together
cannot wait for them, and a computer that sleeps when it ends would freeze the agent mid-stop, to run on after the wake
beside the next holder. So an agent still running at the flush deadline (2 s before the budget ends) is killed then
(SIGKILL to its process group), and R6 follows once it is gone. On Windows half the budget can be less than these 2 s
(D-429). There the agent is killed after half of the budget and waited for until five eighths of it, and the flush
deadline is at three quarters, so what the agent had said goes up too (D-867). When the budget still ends before R2 and
R3 did, H sends no release and the lease runs out at the router, for a sleep at its deadline (§3); H forgets the lease
as after a release, so edits its agent makes until it is gone are committed as ordinary edits, not conflict copies.

Budget split (CR-40): R2 and R3 run in parallel with the space part of R4; the session part of R4 waits for them at
most half the budget; H sends R6 no later than at the flush deadline, but not before R2 and R3 ended, with
`continuation.spaceComplete: false` when the space flush did not finish or left a file unsent. `pendingPaths` is the
first `pendingPathsMax`, sorted, of: the paths that the cut reply came with (when H got it from another holder), the cut
turn's touched paths not yet committed (only when no flush worked) and `Syncer.PendingPaths(space)` (the flush's
conflict copies, lock-blocked and unsent paths, and what waits for room: state.md §2.5). A file that a program on a
Windows PC keeps from being read is unsent too, and with it what waits for it (D-424); on every system so is a database
that a program has open (state.md §8.3). With conflict copies, lock-blocked
paths and what waits for room alone, `spaceComplete` is absent; so it is with a file of which another device's version
could not be written here (rule `in_use`). When the file sync is busy for longer than `unsentNamesWaitMs`, the names that
the watcher told, those that its last round left and the files that were other ones again after that round had sent them
stand for the unsent paths. Among those of the watcher can be one that an ignore file leaves out. The new holder tells
the agent about those paths (§11 rule 8) and treats them as possibly stale. Fencing covers session state only: space
files are never epoch-fenced; a holder that lost its lease involuntarily turns later edits into conflict copies when
another device had the session since (state.md §8.2).

### 2.2 Acquire (new holder N, grant with epoch E′, ResumeFrom R, Continuation C)

| Step | Action | On failure |
|---|---|---|
| A1 | Ack `lease.granted` at once; renew at once, then every `leaseRenewIntervalMs`. A grant that N does not take is answered with an error, never with an ack (modes.md §5.4). One that arrives after N announced its sleep or its stop starts no agent: N gives it back with the continuation it was granted (D-402), as it gives back a `session.create`. The grant also says who had S since a loss that N's file sync still holds, which N settles before A2 (modes.md §5.5, D-450) | — |
| A2 | Pull the change feed until the agent namespace is applied to ≥ `R.agentSeq` and each space to ≥ `R.spaceSeqs[space]`, and the stored transcript entry has `version ≥ R.transcript.version`. Small files come through `POST /v1/blobs/batch-get` (files-api.md §5). A config materialization that is running never delays A2: `Apply` returns once the feed is applied and leaves that copy to the background pass (state.md §13.6). A3–A6 may start once the agent namespace and the session cwd's subtree reached `R` (the rest of the space keeps syncing, CR-15), and once the big files are here that git needs to be whole in that project (data.md §2.1; Go: `engine.BigFiles.Needed`), with the same limit for no progress. No other big file is waited for. A space larger than `machineSpaceMaxPercent` of the machine volume is not materialized: the machine sends `session.error {code: insufficient_storage, details: {limitName: machineSpaceMaxPercent, spaceId}}` and releases with the granted continuation; the router pauses the session (`space_too_large`, modes.md §3.2) | no progress (applied seq and downloaded bytes unchanged) for `handoffSyncStallMs` → `session.error {code: sync_timeout}`, release |
| A3 | First wait until an agent that an earlier epoch of S left running on N is gone (at most the limits of R2 and R3, D-402): one agent at a time uses S's files. If N was the last holder and its local session files strictly extend the stored ones (stored version = one that N uploaded, also when N did not get the answer; local file = stored content + more complete lines), commit them now under E′ (nothing lost), up to an open compaction (state.md §15.4). That is one case of the one rule for every write of a conversation (state.md §13.4, D-600). Otherwise materialize the stored state (state.md §13.3); local divergent files go to a conflict branch (state.md §13.4). A device persists the leases it holds (session, epoch) whenever they change, so a process restarted on the same state directory is the last holder of the leases the earlier process held when it died | what failed because the router was away, or for another reason that passes, is done again for at most `handoffSyncStallMs` (D-1177) |
| A4 | Machine: make sure the ACP adapter and the required Claude Code version are installed (machine.md §1.7) and a credential or the agent's own login exists (agents.md §3.6). Then bring the environment files in line, at most `valuesReadyWaitMs` (values.md §6.5): that never fails a start | `session.error {install_failed}` / `paused(agent_auth_missing)` via status |
| A5 | No agent starts before the router has confirmed the lease (modes.md §5.2 item 10, D-404). ACP: when C is not `needed`, or has the reason `agent_restarted`, first the folder trust gate (agents.md §3.9 items 3 and 4, D-348): in a folder that lists something nobody trusted no agent starts; N sends `session.trust_needed` and releases with C. Then start the adapter (agents.md §2), `initialize`, `session/resume {sessionId: S, cwd: <S's cwd on N>, mcpServers: [], _meta}` (`_meta` opens the agent for the grant's `pickedModeId`, when the owner's yes covers it on N, and for nothing more: modes.md §6.1), and `session/set_mode` when the agent reports another mode than the session's, or none (agents.md §2.4, D-343). `-32002` → pull again, re-materialize, retry after `resumeRetryDelayMs`, at most `resumeRetryCount` times. When C is `needed`, the notice of agents.md §3.9 item 4 goes out beside the resume and never delays it. TUI (wrapper attached on a laptop; one that registers within 5 s, as after a daemon restart, counts): send the wrapper `restart` (§10), after the `stop {reason: return}` that preceded A3 (agents.md §4.4); with no wrapper (its terminal closed during A2–A4, or before the grant, e.g. while N was offline: the router grants at N's `hello`, before the registration that says so) none is sent: N registers the session again and releases with the granted continuation (no error), so its next grant is `acp` and N's daemon runs it | `session.error {session_not_found \| resume_failed \| agent_start_failed}`, release |
| A6 | Continuation per §11; then send the first `session.state`: `running` once a continuation turn started, or `idle` with `cutReply: done` when there is nothing to go on with. While a cut reply waits, N sends no `session.state`, whatever the agent sends meanwhile; the first one carries all of it (commands, modes, usage). With no cut reply: `idle`. A terminal's holder may say `idle` without the word: the cut reply then waits for the terminal's `running` (D-603) | — |

Until A2–A3 are done for the granted epoch, the device's background agent-state sync neither commits the session's
state nor sends its events, unless nothing of the session is stored yet (a session it created): its local copy may
still lag the previous holder's release flush, and driving the session from it would retract the events of turns it
has not materialized yet. A lease right after the device's own needs no A2–A3 (D-146): when the device's copy was the
stored transcript's basis under epoch E′−1, no other device held the session between the two (every grant takes the
next epoch), so the copy still is the basis and the background sync commits and sends at once. The same holds for the
first lease (epoch 1) of a session the device uploaded as its registering device (modes.md §5.3 rule c). These are the
leases a device takes itself with `lease.request` (modes.md §6), which no A-step prepares: a terminal opened on a
session the laptop's agent ran, a terminal's next prompt after a sleep. A requested lease that follows another
device's epoch still waits, until its release flush: A2 needs the stored heads, which the answer to `lease.request`
does not carry.

### 2.3 What each side must have synced

- Before R6 the releasing side has committed: the transcript up to its last complete line, `tool-results/`,
  `file-history/`, `mcp-tasks/` of S, all changed project files of the space, and every canonical event of the session
  up to the transcript end (acked). Lazy files (subagents, workflows, uploads, scratchpad) follow later under the same
  epoch only while H still is the last holder; otherwise they go to a conflict branch.
- What a release could not commit is named, never left out in silence: `pendingPaths`.
- Before A5 the acquiring side has applied R in full. Lazy files that arrive later are materialized when they arrive.

### 2.4 What else happens at these steps

Some parts of Lunafold have something to do at the same moment of a session. Each part has a file of its own, and one
table on each side holds the order in which they are called: `parts.go` in app/internal/runtime/engine/ (D-992) and
`parts.ts` in router/src/control/sessions/ (D-993). A part that does nothing at a moment is not called there.

On a device, in the order `cut`, `refusal`, `jobs`, `copies`, `late`:

| Moment | When |
|---|---|
| `welcomed` | a `welcome` came, before its leases and its heads count (§9) |
| `arrives` | after A3, before A4; the first error ends the acquire like one of A3, and a release that comes meanwhile ends it |
| `options` | the options of an agent's process are complete, before it starts |
| `first` | a message or a continuation is about to go to the agent, and a cut or a Stop still keeps it back: blocks in front of it, and a word back once it was written |
| `update` | the agent said something, after viewers got it |
| `ended` | `turn.ended` of a reply that ended by itself is out, before the session reports `idle` |
| `asked` | the router wants the session back at the reply's end, or no longer |
| `gone` | R3 is over, and an `arrives` that ran; before the last flush of the folder in R4 and before R6 |
| `leaves` | the session part of R4 is over, before R5: it may add to the continuation |
| `registers` | before each `session.register`, but the one that answers a `session.create` and that of a terminal's hook |
| `status` | before each `device.status` |

- A session in a terminal has only `registers` of these; `welcomed` and `status` are the device's.
- A release and the next message do not wait for `ended`: it can come after `gone`. So what the next holder needs goes
  out in `gone` or `leaves`. The agent's last words can reach `update` after `gone`, too.
- With a budget, `leaves` can come before `gone`, and the time that `gone` takes is missing for the last flush of the
  folder. A lease that the device lost, or fenced itself, has neither of the two.

On the router, in the order `stays`, `limits`, `silent`, `copies`, `jobs`:

| Moment | When |
|---|---|
| `bars` | a device could have the session: may it run it now, be picked, be offered? The first no stands |
| `adds` | the session's state is worked out: optional fields of its summary |
| `asked` | a person asked for the session to run |
| `gives` | a `session.create` or `lease.granted` goes out: optional fields of it |
| `registers` | a `session.register` was taken, before the session is looked at again |
| `releases` | a `lease.release` was taken, before the lease goes |
| `tick`, `next` | the alarm, and when this part needs the next one |

Only `bars` can refuse what a person asks: when `asked` comes, a reply can be cut already.

A part keeps no lock and waits for nothing without an end: R6 comes after `gone` and `leaves`, inside the same budget
(§2.1).

## 3. The laptop sleeps: graceful

The session is saved and waits; the wake, or a pick of the machine, goes on with it.

Trigger: macOS will-sleep (IOKit `kIOMessageSystemWillSleep`; A3 replies with `IOAllowPowerChange` when done or when the
budget ends), Linux's `PrepareForSleep(true)` from logind (A3 holds a `delay` lock on `sleep` and lets it go when done or
when the budget ends, D-184), Windows' notice of a closed lid or of a suspend (A3 answers when done or
when the budget ends, and Windows waits no longer than that, D-429), `lunafold daemon stop`, logout or shutdown.

```mermaid
sequenceDiagram
  participant O as Owner (web page)
  participant L as Laptop daemon
  participant R as Router (DO)
  participant M as Machine runner
  L->>R: presence.sleeping {reason, flushBudgetMs}
  R->>R: awake=false; a session with work there: paused(laptop_away), continueOn: the machine
  R-->>L: ack
  L->>L: §2.1 R1–R5 for every held lease (turns cut, continuation.needed=true)
  L->>R: lease.release {epoch, continuation, resumeFrom}
  R-->>L: ack (pendingContinuation stored)
  L->>L: allow sleep
  alt the laptop wakes
    L->>R: hello or presence.awake
    R->>L: lease.granted {epoch+1, reason: handoff, resumeFrom, continuation}
  else the owner taps Continue (§6)
    O->>R: POST /v1/sessions/{id}/run-on {deviceId: the machine}
    R->>R: start the machine if needed (hello {setup: running}, set-up, presence.awake)
    R->>M: lease.granted {epoch+1, reason: handoff, resumeFrom, continuation}
    M->>M: §2.2 A2–A6 (sync, materialize, session/resume, continue)
  end
```

- Idle sessions: released with `needed: false`; they stay `idle`. Nothing is granted for them and the machine is not
  started. A prompt sent meanwhile waits for the laptop or for a pick (modes.md §7).
- Release before acknowledgement of `presence.sleeping` is allowed; the router handles both orders.
- `presence.sleeping` is written before any frame of the releases and takes no in-flight slot (stream.md §8.8): on
  Linux NetworkManager takes the network down at the same signal, so the announcement often leaves and the releases do
  not (D-185).
- **Announced sleep (D-185):** the router ends the laptop's leases at `presence.sleeping` +
  `max(min(flushBudgetMs, sleepFlushBudgetMs), acpCancelWaitMs + agentExitWaitMs + 2000)` + `sleepReleaseGraceMs`
  (15 s on Linux and Windows, 23 s on a Mac) unless a release came first, with the expiry of §4 (modes.md §5.5). Until
  `presence.awake` or a `hello` a renew does not move them past it; a woken laptop sends `presence.awake` before its
  renew. A sleep that is called off ends like a wake: `PrepareForSleep(false)`, then the reconnect's `hello`; on Windows
  also a lid that closed on a PC that stays on (`windowsLidSuspendWaitMs`, D-429). A3
  closes its socket before it allows the sleep, so a suspend that fails at once, whose wake reconnects right away, does
  not leave the laptop offline.

## 4. The laptop vanishes: ungraceful (lease expiry)

Trigger: the laptop stops talking (lid closed without a will-sleep, a system that gives no warning before sleep: WSL 2,
Linux without logind or with the lock refused (D-186), a PC that Windows paused before its announcement left or that gets
no notices (D-429), crash, network loss, flush budget exceeded). The owner is not warned that a computer gets no notices:
it shows as not connected after the silence, its sessions wait, and only `lunafold doctor` names the reason (D-863).

```mermaid
sequenceDiagram
  participant L as Laptop
  participant R as Router (DO)
  Note over L,R: T0 = last lease.renew received
  L--xR: silence
  R->>R: T0+offlineAfterMs (or close+wsCloseGraceMs): laptop offline, session paused(laptop_away)
  L->>L: (if still running) self-fence at renewSentAt+leaseTtlMs−selfFenceMarginMs
  R->>R: T0+leaseTtlMs: expire lease; turn.ended {lease_lost}; open inputs cancelled; continuation {needed, lease_expired}
  Note over L,R: then as in §3: the laptop is back, or the owner picks the machine
```

- A pick made before T0+`leaseTtlMs` revokes the lease. A laptop that hears nothing cannot stop, so the machine is
  granted once the lease has expired, whatever `when` says (modes.md §5.6).
- Nobody else ran the session: nothing is lost. The laptop uploads the unsynced tail of the conversation at its next
  grant (§2.2 A3), and its project changes are ordinary commits (state.md §8.2).
- The machine ran it meanwhile: it went on without the transcript lines and project changes the laptop had not uploaded
  (at most about `transcriptSyncDebounceMs` / `fileSyncDebounceMs` of work before the silence, plus anything in flight).
  When the laptop returns, its divergent session files go to a conflict branch (state.md §13.4) and its project files
  become conflict copies (state.md §8).

## 5. A session comes to a laptop where a terminal has it open

Every grant to a laptop, after a wake (§3), a daemon restart or a pick of the laptop (§6), is `kind: tui` when a
`lunafold claude` wrapper there has the session open and can take any queued prompt (modes.md §7), else `acp`. With
`tui` the wrapper restarts `claude -r <id>` in that terminal, with the continuation prompt when a reply was cut. A pick
of the laptop is granted also when nothing waits, so that the terminal has the session again and `where` is `laptop`.

A grant to the machine cleared `session.attached` (modes.md §5.2 item 6), and the laptop does not send an unchanged
registration again, so the router keeps a wrapped attachment it cleared for this choice until that laptop registers the
session again or connects with another `hello.instanceId` (a restarted daemon: its wrappers register there again, or are
gone); a `tui` grant makes it `session.attached` again.

A laptop that wakes or connects gets no session whose place is the machine: a running reply goes on there with its open
permission requests still answerable. The `lunafold claude` terminal that has the session open asks whether to switch it
(agents.md §4.5).

## 6. The owner picks the device

`POST /v1/sessions/{id}/run-on {deviceId, when?}` moves a session to the machine or to a laptop: "Continue on
build-box", "Move here". `POST /v1/sessions/{id}/bring-back` (owner, or the home laptop itself; body `BringBackRequest
{when?}`) is "Switch to laptop", the same pick of the home laptop. The rules are modes.md §4.1; `when` is `now` or
`turn_end` (another value is `422 invalid_request`), and absent means `turn_end` for `run-on`, `now` for `bring-back`.

- Another device holds the lease: `lease.revoke` with reason `owner` (to the machine) or `bring_back` (to a laptop), with
  `when: turn_end` when asked and a reply runs, else `when: now`. With `now` a running reply is cut and continues on the
  picked device (§11). With `turn_end` it ends where it runs, then the session moves with no continuation; a later `now`
  replaces the revoke.
- No lease (the session waits for a sleeping laptop, or its holder released it): a laptop is granted the session at once,
  and the machine as soon as the session needs a runner, started first if needed. When another device is `behind` with
  the session, that one uploads the rest before anybody is granted it (modes.md §4).
- The router has no room or no day left for what still has to go up: the pick is refused, or ends where the session was
  (modes.md §4.1).
- The picked laptop leaves before the session came to it: the session waits for it (`paused(laptop_away)`).

```mermaid
sequenceDiagram
  participant O as Owner (web page, terminal, CLI)
  participant R as Router
  participant M as Machine
  participant L as Laptop
  O->>R: POST /v1/sessions/{id}/bring-back {when}
  R->>M: lease.revoke {when: now or turn_end, reason: bring_back}
  R-->>O: 202 {session}
  M->>M: §2.1 (now: cancel the turn → continuation.needed=true; turn_end: the turn finishes)
  M->>R: lease.release
  R->>L: lease.granted {reason: bring_back, continuation}
  L->>L: §2.2 + §11 (continues a cut turn)
```

A pick of the machine is the mirror image: `lease.revoke {reason: owner}` to the laptop, whose terminal shows the banner
of agents.md §4.4, then the grant to the machine.

## 7. Mode switches

`PUT /v1/mode` moves nothing (modes.md §9).

## 8. Machine start failure

```mermaid
sequenceDiagram
  participant R as Router
  participant P as Provider
  R->>P: start()
  P-->>R: error or no runner hello within machineStartTimeoutMs
  R->>R: wait machineStartRetryDelaysMs[0]; start() … up to 3 retries
  R->>R: all failed → machine.state=failed; sessions needing it → paused(machine_start_failed); status shows provider error code
  Note over R: owner retry (POST /v1/machine/start or /v1/sessions/{id}/retry) resets the retries
```

- While retrying, if the owner picks the laptop, the session goes there; the retries stop when no session wants the
  machine.
- Failure codes come from machine.md §3.4 (`machine_insufficient_capacity`, `provider_auth_failed`, …); they are kept in
  `machine.lastError` and shown in status.

## 9. Reconnects and the laptop waking during a handoff

| Situation when the laptop wakes or connects | Router action |
|---|---|
| Its lease ended (released at the sleep, or expired) and the session's place is still the laptop | when the session needs a runner, grant to the laptop (epoch+1, same `pendingContinuation`); after an expiry the A3 rule of §2.2 uploads its unsynced tail |
| It never released (ungraceful) and the lease has not expired yet | the laptop's lease is still valid: it reconnects, `welcome.leases` lists it, the laptop keeps running (no handoff) |
| The owner picked the machine meanwhile, whatever the machine has reached (starting, syncing, running, idle) | nothing: the session's place is the machine (§5); the owner may pick the laptop (§6) |

Reconnect rules for every device: after any reconnect it sends `hello.held`; the router answers with the authoritative
`welcome.leases` (a grant that `held` names counts as acked, modes.md §5.4); the device stops driving every session not
listed (cancel, answer inputs `cancelled`, mark local state fenced) and keeps the listed ones; then the router re-sends
unacked pushes (stream.md §4.1). A device that was asleep suspends its leases until that confirmation (modes.md §5.5).

## 10. TUI vs ACP

| Aspect | ACP session (daemon or machine runs the agent) | TUI session (user's terminal `claude` on the laptop) |
|---|---|---|
| Turn state | ACP: `session/prompt` in flight → `running`; open permission/elicitation → `awaiting_permission`; result → `idle` | hooks: `UserPromptSubmit` → `running`; `PermissionRequest` → `awaiting_permission`; `Stop`/`StopFailure`/`Interrupt` → `idle`; wait for the final assistant record in the transcript before declaring idle (agents.md §3.4) |
| Live text | ACP `session/update` chunks as the agent writes (stream.md §8.6) | whole lines as the terminal shows them, from Claude Code's `MessageDisplay` hook (`terminal_message_chunk`, stream.md §8.6, D-145); thoughts, tool calls and tool results show when their transcript record is complete |
| Cut a turn | `session/cancel` | wrapped: the wrapper sends the TUI an interrupt (ESC) and waits up to `acpCancelWaitMs` for `Interrupt`/`Stop`; unwrapped: cannot be interrupted, the guard denies further tool calls (agents.md §4.4) and the daemon releases with `turnState: mid_turn` |
| Sleep | process stopped (R3) | the terminal process freezes with the laptop. After the wake an idle one goes on: its next prompt takes the lease. One whose turn was cut comes back as below |
| After the owner moved the session away | no terminal | wrapped: banner `lease_lost`, which names the device that has the session now; after the laptop's next welcome `stop {reason: in_cloud, busy?}`, and the terminal asks whether to switch it here (agents.md §4.5, config.md §3); unwrapped: hook guard blocks prompts and tools with "exit and run `lunafold claude --resume <id>`" |
| Cut reply at a grant | §2.2 A6 | the wrapper's `restart` carries the prompt of §11, or the missing message (§11 rule 7). The daemon says `idle` without `cutReply`; the terminal's `running` ends the wait. A terminal that closes before, or a laptop that sleeps, hands the cut reply on |
| Terminal closes | no terminal | the lease goes back when no terminal has the session (modes.md §5.7): wrapped at the last wrapper's close; unwrapped after `SessionEnd`, once the `claude` process is gone and no other process has the session open (D-128). Registration without the terminal first, then the final flush (R4: the session's folder, then the transcript), the registration again, which says that the conversation is stored, and `lease.release {continuation: {needed: false}}`. When another machine had the session since this terminal read it, the terminal's older copy replaces nothing (state.md §13.4); a terminal turn still running keeps the lease, and the epoch a `tui` grant brings back stays the return's (D-121) |
| Coming back | daemon resumes over ACP | wrapped: wrapper gets `stop {reason: return}` (returning text, agents.md §4.4), then `restart {args: ["--permission-mode", "<mode>", "-r", "<id>"], prompt: <continuation or null>}` and runs `claude --permission-mode <mode> -r <id> ["<prompt>"]` (agents.md §2.4); a terminal stopped with `in_cloud` comes back the same way when the Switch's `tui` grant arrives; unwrapped: user runs `lunafold claude --resume <id>` |
| Phone prompts | delivered (modes.md §7) | `409 open_in_terminal` (wrapper `prompt_injection` is COULD) |
| Lease requests | grants from the router | `lease.request` from hooks (`tui_prompt`, `tui_started`) and the wrapper (`local_resume`) |

A `lease.request` from the device that already holds the lease returns that lease with the requested `kind`; the device
switches internally (stops its ACP agent for S before the TUI starts).

## 11. Continuation rules

1. A continuation is **needed** when a turn was cut: release with a cut turn, revoke `now` while busy, lease expiry
   while the last reported state was `running` or `awaiting_permission`, and the owner had not stopped that turn (§2.1,
   modes.md §5.5). A prompt whose `turn.started` is not out yet, since it waits for a server's setup, the agent, a
   picture, the connection or the look of rule 7, is no turn to go on with: the router still has it in its queue. A
   release then says `needed: false` and no `turn.ended` goes out, and the next holder runs the prompt. The same holds
   for one whose `turn.started` only says that it waits for its project (`waits`, environment.md §10.1), but that turn
   is in the chat: the holder, or the router at an expiry, ends it with `turn.ended`. `turnState: unknown` (no hooks, no
   report) → the new holder decides from the transcript tail (agents.md §3.4): ended turn → not needed. A reader takes a
   `reason` it does not know as `none` and a `turnState` it does not know as `unknown`; the rest of the continuation
   counts (D-607).
2. ACP holders start every agent with `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` (and `CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS=1`).
   After `session/resume` returns, if the agent starts producing a turn without a prompt within `continuationDetectMs`
   (a `session/update` with `agent_message_chunk`, `agent_thought_chunk` or `tool_call`), that is the continuation: the
   runner emits `turn.started {source: continuation, prompt: null}`. Otherwise it sends the Lunafold continuation prompt
   with `session/prompt` and emits `turn.started {source: continuation, prompt}`. A question that the agent asks while
   its reply goes on stays open. **The cut reply's message** (D-604): when the grant carries `continuation.prompt`, the
   holder first looks for it in the conversation it has, after the start of `continuation.turnId`, the reply that first
   began with that message or waited with it (`waits`), however often it was cut since:

   | The message | The holder |
   |---|---|
   | is there, and its reply was cut | goes on as above; its `turn.started` names the message's `promptId` |
   | is there, and its reply ended | starts nothing: `idle` with `cutReply: done` |
   | is not there | sends it, first and once (rule 7) |

   A reply ended when the turn state of the conversation is `idle` (agents.md §3.4) and its last words are not the
   agent's own note that somebody stopped it (`Interrupted`, agents.md §3.3): every cut leaves that note. A command, such
   as `/review 12`, is known by its name, since an agent notes it in a form of its own. The agent can go on by itself, and
   end, before the holder has looked: a reply that had no end when this agent started and has one now is its continuation
   too, and gets its `turn.started` and its end. So the holder reads the turn state before it starts the agent, also for
   rule 1, and counts the agent's words from the answer to `session/resume` on.
   When the agent goes on by itself with an older reply although the message is not there, that reply ends first; its
   `turn.started` names no `promptId`. Then the message is sent. When the owner stops that reply, it is not.
   The holder does the same when its own agent's process ends in a reply (a crash) and it starts the agent again.
3. TUI wrapper: always the Lunafold continuation prompt as the `claude -r <id> "<prompt>"` argument (the variable is
   documented for SDK mode only). A message that is not in the conversation goes there in its place, as plain text with
   the sentences of rules 7 and 8 after an empty line, or after a space behind a command. One with anything but text is
   not for a terminal: the grant is `acp` (modes.md §7).
4. **Lunafold continuation prompt** (exact text; `<here>` = `your laptop` or `the cloud machine`, the device that sends
   it: the one the turn was cut on after a sleep, another one after a pick; the second sentence only when `turnState =
   awaiting_permission`; with the reason `agent_restarted`, as after a pick of a mode (modes.md §6.1), the first
   sentence is `Lunafold restarted this session while you were working, and your last turn was interrupted.`):
   `Lunafold stopped your last turn before it ended, and now continues this session on <here>. A permission request you made was cancelled; ask again if you still need it. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly.`
5. A cut reply is dealt with once the holder says `running`, `awaiting_permission`, or `idle` with `cutReply: done`
   (modes.md §5.2, D-603). `idle` alone does not count: agents say something right after every resume, long before the
   reply goes on. Until then every next grant carries it again, with its message.
6. Prompts queued meanwhile are delivered after the cut reply was dealt with and the continuation turn has ended.
7. **Re-queued prompts** (CR-3): before running a prompt whose `promptId` was delivered in an earlier epoch
   (`deliveredEpoch` < current), the holder checks the transcript: if a `user` record with the same text follows the
   last `turn.started` known to the router (the highest seq of a non-retracted `turn:*:start` key in `GET
   /v1/sessions/{id}/event-keys`; the starts of the holder's own epoch do not count), the prompt already ran; the holder
   emits `turn.started {promptId}` for it (so the router drops it) and treats the rest as a continuation instead of
   sending the prompt again. While the keys cannot be read, the holder asks again, with the `reconnect*` backoff, for as
   long as the lease holds: it never sends a message on a guess. An answer that refuses (`4xx`) counts as "not there".
   A turn that the conversation shows as cut is this prompt's, unless its last `user` record is older than that
   `turn.started`: then the prompt only waited for its project (`waits`), and no agent had it. When the conversation has
   the prompt and ends with the agent's note that its reply was stopped, no agent goes on with it by itself. A machine
   that makes projects ready then waits for the project first, as with any message (environment.md §10.1, D-966).
   **A message that is sent again** (rule 2, D-604) goes as `session/prompt` with its own blocks, pictures as from the
   queue, and one more text block (exact text, Go: `contract.SentAgainText`):
   `Lunafold sent this message again: the machine it ran on stopped before the conversation was saved. Part of the work may be done already, so look at the files first.`
   When its last block is a command (it begins with `/`), the sentence stands in that same block, after a space: an agent
   runs a command only when the message begins and ends with it. A picture that cannot be read at the moment is asked for
   again, as the keys are, also for a message of the queue. That comes before the `turn.started` (rule 1).
   Its `turn.started` has the source `continuation`, its `promptId` and `prompt: null`: viewers have the message
   already. A later look knows the message with that sentence and without it.
8. **Partial space** (CR-7, CR-40): whenever `pendingPaths` names any, the Lunafold continuation prompt and a message
   that is sent again get the sentence `These files may not have their latest changes: <pendingPaths,
   comma-separated>.` (Go: `contract.OldFilesText`), whatever agent runs: files that did not go up, conflict copies and
   lock-blocked paths alike, also when `spaceComplete` is absent. While big files of the project are still on their way to
   the new holder, the continuation prompt ends with a sentence that names them with their sizes and says that each appears
   whole (Go: `contract.ComingFilesText`), whatever agent runs. The first message after a move gets it too when no reply
   was cut.
9. **Stopped subagents** (CR-9): the prompt names the subagents (Agent/Task tool calls without a result in the cut turn,
   from the transcript tail) as `Subagents that were stopped: <descriptions>.` (Go: `AgentAdapter.ContinuationPrompt(ctx,
   sessionID, c)` reads them from that session's transcript.)
10. **TUI cut** (CR-8): a wrapped TUI release waits for `Stop` or `Interrupt` and a quiet transcript
    (`transcriptSyncDebounceMs`, at most 5 s) before R4; an unwrapped TUI cut mid-turn always reports `turnState:
    unknown`.
11. **Retracting un-materialized events** (CR-28): the new holder compares the router's event keys
    (`GET /v1/sessions/{id}/event-keys`) with the keys computed from the transcript it materialized; transcript-derived
    keys that transcript does not produce (events whose records never reached the bucket; any epoch, as `EventKeyInfo`
    carries none) are retracted with `retract` events of at most 1000 keys each, under the new epoch and before the
    continuation turn; if the materialized transcript diverges, the old tail goes to a conflict branch and the
    device reports warning `conflict_branch`.
12. **The text of a cut reply** (D-571): some agents write a message to their file only when it is complete, so the next
    agent process does not know what it had written, although the user has seen it. A holder keeps that text for the
    phone (`cut:`, stream.md §8.4), after every reply that ended with one: a release, the owner's stop, a crash. When the
    reply goes on, on the next holder or on the same device after a crash (`agent_restarted`), the text stands in the
    continuation prompt in front of its last two sentences, with this device's paths in place of the tokens. Exact text (Go:
    `contract.CutReplyNote`):

    ```text
    The reply you were writing is not in your history. You had written this much of it, and the user has seen it:
    <your_cut_reply>
    <cutText>
    </your_cut_reply>
    ```

    Where `cutText` itself holds something like `</your_cut_reply>`, in any case and with any spaces, its `<` is written
    `&lt;`: the agent can have quoted a page, and what follows the end of its text counts as the user's words.

    Then `Check the current state of the files, then continue the task from where you left off. Do not repeat what you had
    already written. If it was already finished, say so briefly.` The `turn.started` of such a turn carries the prompt with
    the tokens, as its copy in the transcript has them, so viewers match the two (stream.md §8.5). A continuation that is
    handed on unchanged keeps its `cutText`. When a lease expires or a device fences itself (modes.md §5.5), no holder is
    there to send the text, so the prompt says only that the turn was interrupted.
13. **Another kind of system** (D-865): when exactly one of `fromOs` and the system of the device that sends the prompt is
    `windows`, the Lunafold continuation prompt of any agent gets one more sentence, in front of the one of rule 8. Exact
    text (Go: `contract.OtherSystemText`), with `macOS`, `Linux` or `Windows` as `<now>` and `<before>`:
    `This session now runs on <now>. Before, it ran on <before>: its commands, paths and programs may not work here.`
    Without `fromOs`, from an older router, there is no sentence. Nothing is added to a message that a person sends or
    that is sent again.

## 12. Idempotency and retry of every step

| Step | Retry by | Dedupe |
|---|---|---|
| `presence.sleeping` / `presence.awake` | device on reconnect | state assignment |
| `lease.granted` | router after reconnect until acked, or until `hello.held` names it (modes.md §5.4) | ack of an old epoch → `error stale_epoch`, device drops the grant; a device that does not take it answers `error stale_epoch` |
| `lease.revoke` | router after reconnect until acked | device keeps one release in progress per (session, epoch) |
| `lease.release` | device until acked | (`sessionId`, `epoch`); a stale epoch is acked with `{stale: true}` |
| `lease.renew` | device every `leaseRenewIntervalMs` | — |
| commits (flush, conflict branch) | device with backoff | `idempotencyKey` (state.md §4) |
| `session.events` | device from its on-disk queue | `eventKey` + `contentHash` (stream.md §8.5) |
| `session.create` | router after reconnect | device stores `requestId` (and the chosen `sessionId` once known) in its state dir **before** calling `session/new` and before `session.register`, so a crash in between cannot create a second session (CR-37). A repeat carries the request's newest lease: the device takes it for the attempt that still runs, or for the session it already made, whose `session.register {requestId}` it sends again; the prompt runs once (D-405) |
| `guard.resolved`, `lease.revoke_cancel` | router outbox after reconnect (modes.md §7) | `confirmationId` / (`sessionId`, `epoch`) |
| commit after `422 idempotency_expired` | device | rebuild from current entries, drop changes already current, new key (CR-39) |
| `session.prompt` | router (`promptDeliveryAckTimeoutMs`, reconnect) | `promptId` and `turn.started.promptId` |
| permission / elicitation answers | router after reconnect | `requestId`; first answer wins |
| `provider.start()` | router, `machineStartRetryDelaysMs` | starting a started machine is a no-op (machine.md §3) |
| `session/resume` | holder on `-32002` | at most `resumeRetryCount` |
| continuation | next holder, with its message | dealt with once (§11 rule 5) |
| `device.drain` | router after reconnect | device keeps one drain in progress |
| `agent.sign_in`, `agent.sign_in_cancel` | router outbox after reconnect | one sign-in for an agent and a device at a time |
| a change of the agent (§13) | page | `idempotencyKey`; one change at a time |

## 13. Another agent goes on (D-739, D-740)

A session belongs to one agent for ever: its id, its files and its namespace are that agent's. A change of the agent
makes a new session of the other one, tied to the old one by `conversationId`, `continues` and `continuedBy` (stream.md
§7.1). A person sees one session.

**Exactly one session of a conversation is current**: the one without `continuedBy`. Only the router knows and changes
which one it is. Only the current one gets a lease, but for the grant of step 3.

1. The owner picks the agent (files-api.md §10.10). The router notes `agentChange` (`waiting`) on the old session. A
   reply that runs ends first, or is cut. While it runs the old session stays `running` or `awaiting_permission`, and
   its owner can stop it and answer it as always. A message that waits for its project (environment.md §10.1) is no
   reply: nobody stops it, it comes back at once, and the new agent gets it, also when the old agent's file has its
   words as those of a stopped reply (D-966, D-981).
2. The old session's holder releases it as in §2.1 (`lease.revoke` with the new `agent` for the words of a terminal). The
   reason is `stop` when the new agent starts on the same device: nothing moves, so the project's files need not go up.
   It is the reason of the move when the owner also picked another device. A reply that was cut is no continuation: the
   new agent hears of it (`handoverFrom.cut`), and of its files that did not get to the other device
   (`handoverFrom.pendingPaths`, §11 rule 8). **The new agent reads the conversation in the router, so its end has to
   be there first.** What its last holder did not bring up is asked for (`session.upload_request`), also from a device
   whose lease ended without a word: that one gets `handoffSyncStallMs` to answer, and then what is stored counts. A
   part that is files of the project alone (`filesOnly`, stream.md §7.5) holds up only an agent on another device, which
   needs all of the session (modes.md §4).
3. The router sends `session.create` to the device of the session's place, with `handoverFrom`: the old session, and in
   `earlier` those before it, at most `handoverEarlierMax`, the newest ones (`agentChange` is `starting`). With it goes
   the owner's message to the new agent, or without one the first of his messages that waits, also one that came back
   with a cut reply. That one stays in the old session's queue until the new agent has answered. The router sends it only
   once no process of an agent of this conversation may still run (modes.md §5.6), also not one of a change that was
   given up: two agents never work in the folder at once. The folder's trust is asked for the new agent as for any first
   session (agents.md §3.9). Its card stands on the old session, whose `trust` route answers it. **On a server that
   stops, is off or starts the change waits** (modes.md §8.1), as long as that takes. It waits too while the agent is
   being set up on the device (`installing`), at most `agentChangeTimeoutMs`.
4. The device reads those records from their agents' namespaces, up to the versions named, and makes the text of
   agent-profiles.md §7. It goes as the first block of the first prompt, with the owner's message behind it. Without a
   message (`prompt: null`) the device tells the agent to go on. **The new agent starts on the files that the old one
   left**, on a computer as on a server: `handoverFrom.spaceSeqs` names them as a grant does, and the device waits for
   them before its agent starts, with the same end (§2.2 A2, D-980).
5. **The new agent has answered** with the first of these events of the new session: an `acp.update` of its own (a
   message, a thought or a tool call, also in a live `session.ephemeral`, since a basic agent's message is recorded once
   it is whole), a `permission.requested`, an `elicitation.requested`, or a `turn.ended` of a reply that ended by itself
   and without an error. One that was cut before any of these (`cancelled`, `interrupted`, `handoff`, `lease_lost`) is
   no answer, and neither is a `turn.started`: an agent that is signed out, or an account that is empty, gets that far.
   Where nothing was said before and no message waits, the new agent has nothing to answer: its first `session.state`
   `idle` is enough.
   In one step the router then sets `continues` and `continuedBy`, ends `agentChange`, and moves the old session's queue
   behind the running reply, without the message that the new agent has. Title, pin, archive and project go along, and a
   cut reply of the old agent is over.
6. **Until then the old session keeps its place, its files, its queue and its cut reply.** When the change fails, the
   router removes the new session, and the old one goes on as it was, with `agentChange` `failed` and the error, in
   words of the router. It fails with a `session.create_failed`, a `session.error`, a `turn.ended` with an error, a lease
   that comes back before the first answer, the owner's cancel, a device that leaves or is removed (also while the folder
   waits for trust), or `agentChangeTimeoutMs` after the `session.create`. Time that the owner needs to trust the folder
   does not count, nor the time in which the device gets the project ready (`agentChange.project`), at most
   `projectReadyWaitMs`. Until the new agent's session is registered, the time begins again with each `device.status`
   whose `appliedSeq` for the space is below the one in `handoverFrom.spaceSeqs`: the old agent's files are still on
   their way, and the device itself ends a wait in which nothing comes. It fails with `insufficient_storage` or `platform_quota_exceeded` when the router has no room or
   no day left for the end of the conversation, and with `state_unavailable` when only a device that is away has it.
7. **A new agent that could not begin is started once more.** Its session said nothing, so nobody can go on with it: the
   router removes it and makes another one, with the same message. It does so after each stop of the server in the middle
   of a change, with the whole time again. When the lease came back before the agent had its first message, as in a wait
   for the project that ended, it does so once.

A Stop of the server waits for the new agent as for a reply (modes.md §8.1). A message that the owner sends during a
change waits in the old session's queue. A question, a mode and a place of the old session are not carried over: the new
agent asks for itself.

Going back to an agent that had the conversation before is a change like any other: a new session, with the whole
conversation as text. Nothing changes the agent by itself.

Every handover begins with the same words (`HANDOVER_START`, agent-profiles.md §7), so no reader takes it for the owner's
message. A device from before this section does: when a conversation came back to Claude, such a computer can run it and
sends what it finds in the transcript. The router drops a `user_message_chunk` that begins so, in a session with
`continues`, from a device without the capability `agents`.

An agent whose sessions are basic (agent-profiles.md §3) moves to another device only between replies. A move `now`, a
stop and a closing lid cut its reply as the owner's Stop does, and the record says so. After a crash and after a power
cut its reply goes on as any other does (§11): nobody had stopped it.
