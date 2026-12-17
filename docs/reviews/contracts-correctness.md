# Contracts review: correctness and data safety

Date: 2026-12-17 (the brief's working date is 2026-12-16). Reviewer: adversarial review agent (workflow step "contracts correctness").

Scope: `contracts/*.md`, `contracts/schema/*.json` (message and type shapes), `contracts/ts/src/files-service.ts` (commit path of
the in-memory fake) and `app/internal/contract/seams.go`, checked against `docs/PLAN.md`, `docs/DESIGN.md` and `docs/research/*`.
Not read: `contracts/examples/*`, the conformance tests, the other TS and Go type files, `docs/research/acp-schema.json`.
`contracts/` was not edited.

Method: each of the 26 scenarios is walked through the messages, state transitions, timers and commits the contracts define.
Every gap points to a finding. A finding gives the contract text, the failure and the exact contract change. Timer values are the
config.md §9 defaults. Text in quotes is copied from the contracts. "Unverified" marks claims that could not be checked against a
primary source; they are listed at the end.

## Summary

| Severity | Count | Findings |
|---|---|---|
| blocker | 1 | CR-1 |
| major | 17 | CR-2 to CR-18 |
| minor | 22 | CR-19 to CR-40 |

- CR-1 (blocker): a cold-started cloud runner (Fly resets the rootfs, the sync database on `/data/state` survives) can turn files it has not re-materialized yet into deletes that reach the laptop, or stall in `paused_root_missing`.
- CR-2: an acquirer that releases before its first `session.state` drops the pending continuation and moves resumeFrom backwards.
- CR-3: prompts leave the queue on delivery ack: lost if the holder dies before `turn.started` lands, run twice after some handoffs.
- CR-4: leases bind to the device id, not the process: a restarted runner keeps a lease with no agent, self-fenced leases are listed again, two processes with one token both pass the fence.
- CR-5: one local writer per session is not enforced: a TUI/ACP kind switch forks the transcript; a stale TUI stalls A3, which has no timeout.
- CR-6: a stale attached terminal makes phone prompts `409 open_in_terminal` after the session moved to the cloud.
- CR-7: project edits of a cut turn are flushed last and are unfenced: missing in the cloud, or merged silently after a lease loss.
- CR-8: a flush can end between `compact_boundary` and its summary record, so the cloud resumes with almost no context.
- CR-9: lazy files of a cut turn (subagents, uploads, workflows) always land in a conflict branch.
- CR-10: `guard.resolved` has no id and no welcome state; a device offline at resolution never restores rejected deletes.
- CR-11: the mass-delete guard counts per commit and ignores overwrites: chunked deletes and MOVE/COPY onto folders bypass it.
- CR-12: applying a remote change can overwrite an unsynced local edit; no re-check rule exists for space files.
- CR-13: `.git` conflicts keep the losing ref only as an unsynced file, allow two authorities, and can publish refs before objects.
- CR-14: blob GC can delete a deduplicated old blob that a pending commit refers to.
- CR-15: big spaces (one 5 GB file, 100k files) cannot cold-start on Fly within 300 s or within the Free request quota; packed index rows exceed 8 MiB.
- CR-16: WebDAV base `{any: true}` and the post-conflict `seen` record overwrite agent edits silently; phone locks block the agent's flush.
- CR-17: a WebDAV save after its lock expired fails with `412`.
- CR-18: failing Claude credentials are not detected; turns fail and consume queued prompts and the continuation.

## Timers used below (config.md §9 defaults)

| Area | Values |
|---|---|
| Presence | `deviceHeartbeatIntervalMs` 10 s, `offlineAfterMs` 30 s, `wsCloseGraceMs` 20 s |
| Lease | `leaseTtlMs` 60 s, `leaseRenewIntervalMs` 20 s, `selfFenceMarginMs` 15 s (the device fences 45 s after sending its last acked renew), `leaseGrantAckTimeoutMs` 10 s, `leaseIdleReleaseMs` 30 s, `revokeDeadlineMs` 30 s |
| Handoff | `sleepFlushBudgetMs` 20 s, `acpCancelWaitMs` 5 s, `agentExitWaitMs` 5 s (+2 s to SIGKILL), continuation detection 5 s, resume retry 3 × 2 s, `handoffSyncTimeoutMs` 300 s |
| Machine | `machineStartTimeoutMs` 90 s, `machineStartRetryDelaysMs` 5/15/45 s, `idleExitS` 600, `machineStopTimeoutS` 30 |
| Sync | `fileSyncDebounceMs` 2 s, `transcriptSyncDebounceMs` 1 s, `massDeleteMinFiles` 50, `massDeletePercent` 30, `guardConfirmationTtlDays` 7, `gitLockRetryMs` 2 s, `gitLockMaxWaitMs` 600 s |
| Sizes | `maxFileBytes` 5 GiB, `chunkMaxBytes` 4 MiB, `commitMaxChanges` 1000, `commitMaxAffectedEntries` 10000, commit body 8 MiB, `sessionLazyWarnBytes` 500 MiB, `blobBatchMaxCount` 256, `blobBatchMaxBytes` 8 MiB |
| Retention | idempotency keys 24 h, `blobRecheckAfterMs` 3 days, `gcGraceDays` 7, `historyRetentionDays` 30, `sessionEventRetentionDays` 90 |
| Other | `downloadMaxChunkReads` 45000 (Free 900), `webdavSeenTtlMs` 24 h, WebDAV lock 600 s default and 3600 s max, `replayPageMaxBytes` 512 KiB, `replayMaxEvents` 2000, `promptQueueMax` 20, `promptDeliveryAckTimeoutMs` 10 s, `tokenRotationOverlapMs` 5 min |

## Fencing argument (used by S2, S8 and S15)

modes.md §5.3 accepts a session-state write (an agent-namespace commit with `epochs[S] = E`, or `session.events`) from device D only
when E equals the session's epoch and either (a) D holds the lease with status `active` or `revoking`, or (b) the lease is null and
`lastHolderDeviceId` = D.

1. The epoch only grows, and only at a grant; a grant needs `lease = null` (modes.md §5.2).
2. `lease = null` is set only by a release (the holder stopped first, R1 to R6), a grant-ack timeout (the epoch has already moved,
   §5.4), expiry (§5.5), the revoke-now deadline (treated as expiry, §5.6) and device deletion (files-api.md §12).
3. Expiry fires 60 s after the router received the last renew; the holder fences 45 s after it sent that renew. Receive time ≥ send
   time, so the router expires at least 15 s after the device stopped, provided both measure elapsed time at the same rate,
   including across sleep (DECISIONS OQ 2, unverified for Go on macOS).
4. After the next grant, writes tagged E fail with `stale_epoch`; before it, only the last holder passes rule (b).

For session state this gives one device id per epoch. The holes are where the premises fail: one device id can be two processes
(CR-4), one process can run two local writers for a session (CR-5), project files and `.git` are outside the fence (CR-7, CR-13),
and devices do not check the epoch of the pushes they receive (CR-29).

## Scenario walkthroughs

### S1. Lid closes mid-turn (graceful sleep)

Defined: will-sleep → `presence.sleeping {system_sleep, budget}`; the router marks the laptop away and, in auto mode with a busy
lease, pre-starts the machine (modes.md §8). The daemon runs handoff.md §2.1 within `sleepFlushBudgetMs`: R1 stops taking prompts;
R2 sends `session/cancel`, answers open inputs `cancelled`, waits for `stopReason: cancelled` (5 s) and records Continuation
`{needed: true, reason: sleep, turnState: mid_turn}`; R3 stops the adapter (5 s, then SIGTERM, SIGKILL after 2 s); R4 flushes
(events, the resume set with `epochs[S] = E`, then the space); R5 builds resumeFrom; R6 sends `lease.release`. The router stores the
continuation and resumeFrom, sets `lease = null` and keeps `lastHolderDeviceId` (modes.md §5.6). When the runner says hello (≤ 90 s)
the router grants E+1; the machine acks (A1), pulls to resumeFrom (A2, ≤ 300 s), materializes (A3), checks version and credential
(A4), resumes (A5), sends the continuation unless the built-in one is detected within 5 s (A6); its first `session.state` consumes
the continuation (handoff.md §11 rule 5). If the budget ends before R6, the laptop stops and the lease expires (§5.5).

Gaps: a prompt acked just before sleep is lost (CR-3); the frozen TUI keeps the session `attached`, so phone prompts get 409 (CR-6);
the space is flushed last and can miss the turn's edits (CR-7); an unwrapped TUI cannot be stopped and the flush can split a
compaction group (CR-8); the cut turn's subagent and upload files land in a conflict branch (CR-9); stop steps use 12 of the 20 s
and a missed budget costs up to 60 s more (CR-40); a dark wake can pull the session back (CR-36).

### S2. Laptop dies or loses network mid-turn (handoff.md §4)

Defined: the router marks the laptop offline at socket close + `wsCloseGraceMs` or last message + `offlineAfterMs`, and pre-starts
the machine. The laptop, if alive, fences 45 s after sending its last acked renew. The DO alarm expires the lease 60 s after
receiving that renew: `lease = null`; if `holderReported` was `running` or `awaiting_permission`, `turn.ended {lease_lost}`, open
inputs cancelled and continuation `{reason: lease_expired}`; resumeFrom = current heads; the machine is granted E+1. When the laptop
returns, `welcome.leases` omits S, the laptop stops driving S, its unsynced session files fail with `stale_epoch` and go to a
conflict branch (state.md §13.4), and its project files commit by CAS.

Gaps: a delivered prompt with no reported turn is dropped and no continuation is made (CR-3); a crashed and restarted daemon is
handed back a lease it cannot drive (CR-4); the old agent's project edits of its last 45 s merge silently into the cloud's tree
(CR-7); its late events extend a turn the router already ended (CR-28).

### S3. Sleep in the middle of a file-sync batch

Defined: blobs are uploaded first (content-addressed), then one commit with an `idempotencyKey` (kept 24 h); after wake the daemon
retries the same commit with the same key and gets the stored result; a stale base gives `409` and the loser makes a conflict copy
(state.md §8); batches above `commitMaxChanges` are split; a writer re-runs the missing check for uploads older than
`blobRecheckAfterMs` (state.md §2.2).

Gaps: a deduplicated old blob is not protected from GC between check and commit (CR-14); remote changes applied after wake can
overwrite local edits not yet committed (CR-12); a split `.git` batch can publish refs before objects (CR-13); after more than 24 h
offline the retry turns the device's own change into a conflict copy (CR-39); on the machine, a restart mid-batch meets CR-1.

### S4. Sleep in the middle of a handoff, both directions

Laptop → cloud: the release is the handoff. Sleep after R6 is harmless. If the budget ends before R6 the lease expires and the
machine gets resumeFrom = current heads and, if the laptop had reported a turn, continuation `lease_expired`.

Cloud → laptop (return at turn end, or bring back): the laptop acks E+1, starts A2, then sleeps. As a holder going to sleep it
releases; it has no turn, so it uses "No turn cut: Continuation = `{needed: false, …}`", and R5 gives its own applied seqs and a
null transcript. The router stores these (CR-2): a `bring_back` continuation of the machine's cut turn is dropped and resumeFrom
moves backwards. If the laptop does not release, expiry keeps the continuation (§11 rule 5) and only costs time.

Machine side: a machine stopping or restarting during A2 to A5 meets CR-4 (lease listed to a fresh process), CR-1 (fresh rootfs)
and CR-23 (drain while sessions are in handoff).

### S5. Laptop wakes while the cloud is mid-turn

Defined: did-wake → the laptop's leases are suspended until welcome (it holds none); hello → present → desiredRunner = laptop in
auto mode → `lease.revoke {when: turn_end, reason: return_to_laptop}` to the machine; the machine releases when its turn ends (no
cut); the laptop is granted kind `tui` if a wrapper is attached, else `acp`; A1 to A6; the wrapper restarts the TUI at A5.

Gaps: the laptop's stale TUI keeps the session open, so A3 can neither adopt nor materialize, and A3 has no timeout (CR-5); prompts
sent from the phone meanwhile get 409 while the stale TUI is attached (CR-6); if the laptop sleeps again before the turn ends the
revoke cannot be withdrawn (CR-19); a dark wake starts the whole cycle (CR-36).

### S6. Bring back now

Defined: cloud mode → `409 mode_forbids`; laptop not present → `409 laptop_not_present`; machine not holding the lease →
`200 {changed: false}`; otherwise `lease.revoke {when: now, reason: bring_back}` with `revokeDeadlineMs` and `202`; the machine
cuts the turn (continuation `bring_back`) and releases; the laptop is granted and continues the turn.

Gaps: a laptop that sleeps or drops during its acquire drops the continuation (CR-2); an open terminal on the laptop blocks A3
(CR-5); a machine lease that is only `granted` counts as "not held", so the request answers `changed: false` while the machine is
about to resume (CR-20); an approval tapped on the phone during the cut is shown as accepted but never runs (CR-30); the request
cannot be undone if the laptop sleeps again (CR-19).

### S7. Every mode switch while idle, running and during a handoff

Defined (modes.md §9 and §4):

| Switch | Idle sessions | Running on the laptop | Running on the machine |
|---|---|---|---|
| auto → cloud, laptop → cloud | idle laptop leases revoked now | `revoke now {mode_change}`: cut, continue on the machine | unchanged |
| auto → laptop, cloud → laptop | idle machine leases revoked now | unchanged | `revoke now {mode_change}`: cut, continue on the laptop if present, else `paused(laptop_away)` |
| cloud → auto | unchanged | (none) | `revoke turn_end {return_to_laptop}` if the laptop is present |
| laptop → auto | `paused` sessions go to the machine | unchanged | (none) |

Sessions in `handoff` are not in the table; the §4 re-evaluation applies to them.

Gaps: an acquirer revoked during A1 to A6 drops the continuation (CR-2); a pending `turn_end` revoke is not withdrawn when a switch
reverses it (CR-19); a lease that is still `granted` has no revoke rule (CR-20); a TUI kind switch can race a cut (CR-5); the cut
turn's project edits are not tied to the handoff (CR-7).

### S8. Network drops of 10 s, 45 s and 5 min

| Drop | Laptop | Machine |
|---|---|---|
| 10 s | No offline mark (30 s); a closed socket reconnects within `wsCloseGraceMs`; at most one renew is missed (TTL 60 s); welcome lists the lease. What a "suspended" lease allows until then is undefined (CR-21). | Same lease outcome, but modes.md §8 acts on "runner socket lost (not graceful)" at once: `provider.status()` and possibly `start()` on a running machine (CR-22). |
| 45 s | Offline at 30 s, machine pre-started; the device fences 45 s after its last acked renew was sent; the router keeps the lease until about 60 s. A reconnect between fence and expiry gets the fenced lease listed again: undefined, and the `self_fence` continuation is never produced (CR-4). | As for the laptop, plus CR-22. |
| 5 min | The lease expires at about 60 s; the machine runs the turn from continuation `lease_expired`; on return: no lease, conflict branch for session files, CAS merge of the old agent's project edits (CR-7), then return at turn end. | The lease expires; sessions that need the machine trigger status and restart; after the retries the machine is `failed` and sessions are `paused(machine_start_failed)`; the runner's later `hello` has no transition out of `failed`, and an idle runner that cannot reach the router cannot idle-exit (CR-22). |

### S9. WebSocket reconnect with missed events, for viewers and devices

Viewers: `session.subscribe {sinceSeq}` → replay in pages of at most `replayPageMaxBytes`, up to `replayMaxEvents` (more than that:
HTTP paging), then live; frames are ordered (stream.md §8.8); a seq gap makes the viewer re-subscribe from its last contiguous seq.
Devices: `hello {held, heads}` → `welcome {leases, heads, …}`, which is authoritative (stream.md §4.3) → the router pushes
"`lease.granted` for grants not yet acked, `session.prompt`, `session.permission_response`, `session.elicitation_response`,
`lease.revoke` in that order" (stream.md §4.1 step 4) → the device re-sends its on-disk event queue, deduplicated by `eventKey` and
`contentHash`.

Gaps: `guard.resolved` has no id and no welcome field (CR-10); other acked pushes (`session.cancel`, `session.upload_request`,
`device.drain`, and `session.create` unless it counts as a grant) and `lock.changed` are never re-sent (CR-26); a viewer `sinceSeq`
beyond the head after a restore, and the size of the first `sessions.changed`, are undefined (CR-27); devices do not drop pushes
from an older epoch (CR-29).

### S10. Expired or revoked tokens

Device token: `DELETE /v1/devices/{id}` closes the socket with `4401` and clears the device's leases without the expiry actions
(CR-24); rotation keeps the old token for `tokenRotationOverlapMs`, which is too short for a stopped machine and unsafe against a
crash before the Keychain write (CR-25). Web session: `401` or `4401`, sign in again; drafts stay in the browser (defined). Fly
token: `provider_auth_failed`, retries, then `failed` with `lastError`; sessions needing the machine pause; the owner re-runs setup
(defined). Claude token: checked only by `claude auth status` at runner start and hourly; an expired or revoked token makes turns
fail without pausing the session (CR-18). App password: deleting it deletes its `seen` records but not its locks (CR-25).

### S11. Machine fails to start, crashes mid-turn, or is resized mid-turn

Start failure: retries after 5, 15 and 45 s, then `failed`, sessions `paused(machine_start_failed)`; an owner retry resets the
count (defined). Crash mid-turn: socket lost → status → restart (Fly's on-failure policy restarts it too); the new runner process
says hello with `held: []` but welcome lists its lease (CR-4); its rootfs is fresh while `/data/state` remembers the old tree (CR-1);
a restarted adapter has no continuation rule (CR-24). Resize mid-turn: `ready → draining` with `device.drain`, the machine releases
every lease (continuation `resize`), `stopping`, `provider.resize()`, `start()`; desiredRunner still returns the draining machine
(CR-23). A host without capacity: the volume pins the machine to it (CR-38). Large spaces: cold-start time (CR-15).

### S12. The same file edited on both sides

Defined: both commit `put` with base `{version}`; the second gets `409 conflict`; "the writer whose change lost a CAS race" saves
its content as `name (conflict from <device> YYYY-MM-DD HHMMSS).ext` and applies the remote version (state.md §8); `files.conflict`
is broadcast.

Gaps: a side that receives the winning version first can overwrite its own edit still inside the 2 s debounce, with no copy and no
history (CR-12); the clock that dates the copy's name is not stated (CR-31).

### S13. Laptop folder unmounted or emptied (mass delete)

Defined (state.md §9): a root that is missing, unmounted, unreadable or "suddenly empty" → `paused_root_missing`, no deletes; a
batch over the device threshold is committed with `clientGuard`; the router holds any commit whose deletes exceed
max(`massDeleteMinFiles`, ceil(`massDeletePercent`/100 × `trackedFiles`)) as a pending confirmation (`409` to devices, `403` with a
text body to WebDAV) for up to 7 days; the owner confirms or rejects; `guard.resolved` tells the device.

Gaps: the cloud runner's own reset tree (CR-1); `guard.resolved` lost while the device is offline (CR-10); deletes spread over
several commits, and overwrites by move or copy, are never counted (CR-11); renaming a big folder trips the guard or fails (CR-35).

### S14. One 5 GB file and 100k small files

Defined: a 5 GB file is 1,193 chunks of 4 MiB (a 5 GiB file: 1,280), one commit of about 110 KB of JSON (estimate; under the 8 MiB
body limit); uploads resume chunk by chunk through the missing check; a file download through the Worker reads at most
`downloadMaxChunkReads` chunks (Free: 900, about 3.5 GiB, so larger files get `413` on Free). 100k files: 100 commits of at most
1000 changes; PROPFIND and zip downloads stop at 10000 entries.

Gaps: a Fly cold start cannot materialize a 5 GB file within `handoffSyncTimeoutMs` at 16 MiB/s, 100k single-chunk GETs exceed the
Free daily request quota, and one directory of 100k entries does not fit an 8 MiB row (CR-15); the 100k-file folder cannot be
renamed in one commit (CR-35).

### S15. Two devices both believing they run one session

Session state is fenced by epoch, holder and last holder (see "Fencing argument"). Holes: a restarted or cloned process shares the
device id and passes the fence (CR-4); a TUI and the daemon's ACP agent on one device both write the transcript under one valid
lease (CR-5); project files and `.git` are not fenced, so both agents' edits land (CR-7, CR-13); a late push from an older epoch can
make a device act (CR-29).

### S16. Compact on the laptop, then resume in the cloud

Defined: compaction writes a `compact_boundary` record, attachments, then a user record with `isCompactSummary`
(docs/research/claude-state.md); the JSONL syncs byte for byte apart from path tokens; the machine runs the laptop's Claude Code
version (agents.md §3.8); `session/resume` rebuilds the context from the last boundary. The context matches, except that
`@@LF_TMP@@` resolves to another directory (a prompt-cache miss, not a change of meaning) and MCP servers that are redacted or absent
on the machine change the tool list (documented in agents.md).

Gaps: a flush that ends between the boundary and the summary record resumes the cloud with almost no context (CR-8); synced
settings can carry transcript-trimming settings to the machine (CR-32).

### S17. A transcript appended by both sides

Defined: only the holder uploads session files (`epochs[S]`); a non-holder's upload fails with `stale_epoch` and goes to
`conflicts/sessions/<sid>/<deviceName>-<UTC>/…` (state.md §13.4); A3 adopts local lines only when they "strictly extend" the stored
file; materialization appends only new lines, else writes a temp file and renames it, never while a local process has the session
open (state.md §15.4).

Gaps: a kind switch lets a TUI and the ACP agent of one device both append under the valid lease (CR-5); canonical events can show
lines that end in a conflict branch (CR-28); the cut turn's lazy files (CR-9).

### S18. DO restart or eviction mid-handoff; duplicated, out-of-order or late messages

Defined: lease, session, queue and guard state live in the DO's SQLite; sockets reconnect; every lease message carries the epoch;
commits dedupe by `idempotencyKey`, events by `eventKey` and `contentHash`, prompts by `promptId`; grants are re-sent until acked
(handoff.md §12).

Gaps: no rule requires every deadline to be a stored column driven by the one alarm, and `delivering` prompts carry no timestamp
(CR-27); a prompt can run twice or not at all (CR-3); late events of an expired epoch are accepted after `turn.ended {lease_lost}`
(CR-28); late pushes from an older epoch (CR-29).

### S19. Clock skew between devices

Defined: lease timing uses each side's own elapsed time (the device: send time + 45 s; the router: receive time + 60 s), so clock
offsets do not matter; ETags and versions come from the router.

Gaps: which clock dates conflict-copy names, `lastActivityAt` and history is not stated, and future `mtimeMs` values are accepted
(CR-31); clock rate across sleep is open (DECISIONS OQ 2).

### S20. Phone sends a prompt while the laptop sleeps, in each mode

Defined: auto → desiredRunner = machine (laptop not present): start, grant, A1 to A6, the prompt is delivered; laptop mode →
`paused(laptop_away)`, the prompt waits in the queue (at most 20); cloud mode → the machine.

Gaps: an attached, frozen TUI makes the prompt `409 open_in_terminal` in every mode (CR-6); the prompt is acked by the machine and
lost if the machine restarts before `turn.started` lands (CR-3); an expired machine credential consumes it in a failing turn (CR-18).

### S21. A permission request pending during a handoff

Defined: R2 answers every open permission or elicitation `cancelled`; viewers see it resolved; the continuation tells the next agent
that the turn was cut.

Gap: a phone answer that crosses the cut is recorded as the viewer's decision; `by: runner` has no emitter (DECISIONS OQ 16); a TUI's
PermissionRequest hook keeps waiting across sleep (CR-30).

### S22. Subagents running during a handoff

Defined: R2 cancels the turn and its subagents; R3 stops the adapter; the resume set carries the main transcript; subagent
transcripts, workflows, uploads and the scratchpad are lazy and "follow later under the same epoch only while H still is the last
holder; otherwise they go to a conflict branch" (handoff.md §2.3).

Gap: by the time H uploads them, H is usually no longer the last holder, so the cut turn's subagent results go to a conflict branch
(CR-9).

### S23. .git changes on both sides

Defined (state.md §12): `.git` syncs as files; remote `.git` changes apply only while no `index.lock` exists (re-check every 2 s,
`git_locked` after 600 s), in the order objects, packed-refs, refs, HEAD, index "within a commit"; conflicts make no conflict
copies: the git authority wins and the loser's file is moved to `.git/lunafold-conflicts/<UTC>/` (never synced, pruned after 30
days).

Gap: the losing branch's commits survive only as a file, not as a ref, and nobody is told; two devices can both be the authority;
refs can arrive before their objects across split commits; `git gc` trips the mass-delete guard; the lock wait outlasts the handoff
timeout (CR-13).

### S24. A phone edit over WebDAV while the agent edits the same file

Defined (webdav.md §6): the PUT base is `If-Match`, else `If-None-Match: *`, else the submitted lock's `baseEtag`, else the etag
this app password saw within 24 h, else `{any: true}`; with a lock or seen base a mismatch makes a conflict copy; the agent's
changes commit with real bases.

Gaps: base `{any: true}` silently overwrites the agent's edit, the next save after a conflict copy can overwrite silently, and a
phone lock blocks the agent's flush at a handoff (CR-16); the remote apply on the agent's side can drop the agent's unsynced write
(CR-12).

### S25. WebDAV MOVE, COPY and DELETE of folders, an expired lock, a client that ignores ETags

Defined: MOVE and COPY become `move` and `copy` commits; `Overwrite: F` onto an existing destination → `412`; `Overwrite: T`
replaces it (`toBase {any: true}`); DELETE uses `If-Match`/`If`, else `{any: true}`, folders recursively; a guard trip answers `403`
with text; locks last 600 s by default, 3600 s at most; a refresh with an unknown token → `412`; a client that ignores ETags falls
back to its `seen` etag or `{any: true}`.

Gaps: replaced destination subtrees are not counted by the guard (CR-11); `{any: true}` writes (CR-16); a save after the lock
expired fails with `412` (CR-17); a recursive delete or overwrite removes a fresh agent edit without CAS (CR-34); folders over 10000
entries cannot be moved (CR-35).

### S26. An in-browser edit saved after the file changed underneath

Defined (files-api.md §11.2): the editor opens with `GET entry` and `GET file` and saves with base `{version: <opened version>}`; a
change underneath gives `409` and a merge view; drafts survive reloads.

Gap: the two GETs are not bound to one version, so content older than the base can be saved over newer content silently; a save
after the file was deleted or moved is undefined (CR-33).

## Findings

### CR-1 (blocker): a cold-started cloud runner can infer deletes for files it has not re-materialized

- Scenarios: 11, 13, 3, 4, 8.
- Contract: machine.md §1.2 (`/data/state/` holds the "runner sync database, tailer checkpoints, …"); machine.md §1.3 ("On Fly the
  rootfs is reset at every start, so a cold start re-materializes from `/data/cache/blobs` plus the change feed, the granted
  session's space first"); state.md §9 (no deletes for a root that is "missing, unmounted, unreadable or suddenly empty");
  architecture.md §5.3 (`Syncer`).
- Gap: the sync database that remembers every file as synced survives a restart; the files do not. Nothing defines how the runner
  reconciles the two. Read literally, either the missing root pauses the space (`paused_root_missing` needs the owner, so every cold
  start stalls), or, once materialization has created the root and part of the tree, a scan sees every path not yet written as a
  local delete. "Suddenly empty" is not defined, and a partial tree is not empty. Deletes up to max(50, 30 % of tracked files)
  commit with no guard and reach the laptop folder (recoverable only from history, and nobody is told); larger sets raise a bogus
  confirmation that deletes real files if the owner confirms it. Restarts are routine: crash, Fly's restart policy, idle exit then
  start, resize. The same holds for an own machine whose space directory does not survive a container re-creation.
- Fix:
  - state.md §9, add: "A device's sync database records, for each space root, a tree identity (filesystem id, root inode, root
    birth time) taken when the device first materialized or adopted the root. When the identity differs, the device discards its
    per-path state for that space and re-materializes from the index. It never infers deletes across a change of tree identity."
  - state.md §9, add: "A device infers a delete only for a path it has observed on disk under the current tree identity."
  - machine.md §1.3, add: "The runner scans a space for local changes only after the initial materialization of that space has
    reached the index head it read at start."
  - state.md §9, define: "suddenly empty = the previous scan saw at least one tracked file and the root now has no entries."

### CR-2 (major): an acquirer that releases before its first session.state drops the continuation and moves resumeFrom backwards

- Scenarios: 4, 6, 7.
- Contract: handoff.md §2.1 ("No turn cut: Continuation = `{needed: false, reason: <cause>, turnState: idle, …}`"; R5 "`agentSeq` =
  the `seq` of H's last commit in the agent namespace (else H's applied seq) … `transcript` = the committed entry …"); handoff.md
  §11 rule 5 ("If the new holder fails before that, the next grant carries it again"); modes.md §5.6 (the router "stores
  pendingContinuation (if needed) and resumeFrom").
- Gap: rule 5 covers expiry, not a release. A new holder told to release during A1 to A6 (sleep, `revoke now` for a mode change or
  a bring back, `device.drain`) has no turn of its own, so it sends `needed: false`, its own applied seqs and `transcript: null`.
  Whether "if needed" keeps or clears the stored continuation is not said; if it clears it, the previous holder's cut turn is never
  continued. resumeFrom is overwritten with lower values, so the next acquirer's A2 can finish before the real head is applied.
- Fix:
  - modes.md §5.6: "If `holderReported` is false for the releasing epoch, the router ignores the release's continuation and
    resumeFrom and keeps the stored ones. Otherwise it stores the release's continuation when `needed`, clears it when not, and sets
    resumeFrom to the componentwise maximum of the stored and released values (`agentSeq`, each `spaceSeqs` entry, `transcript` by
    version)."
  - handoff.md §2.1: "A holder that has not sent `session.state` in this epoch releases with the continuation and resumeFrom it was
    granted."

### CR-3 (major): prompts leave the queue on delivery ack, before any durable trace

- Scenarios: 1, 2, 18, 20.
- Contract: modes.md §7 ("it leaves the queue when the holder acks, or when a `turn.started` event carries its `promptId`";
  "holders dedupe by promptId against the turn.started events of the session"); stream.md §5 `session.prompt` ("Device acks after
  it wrote ACP `session/prompt` (or terminal input) for it"); modes.md §5.5 (a continuation only if `holderReported` state was
  `running` or `awaiting_permission`); schema `QueuedPrompt.state` is `queued` or `delivering`, with no time.
- Gap: Loss: the holder acks, then dies, sleeps past its budget or loses the lease before its `session.state running` or
  `turn.started` reaches the router. The prompt is gone from the queue, the router last saw `idle`, so expiry makes no continuation.
  The phone showed it as delivered and nobody runs it. Duplicate: when the ack is lost and the prompt is re-delivered to a new holder
  after a handoff, the new holder dedupes only against `turn.started` events, which the old holder may have written to the
  transcript but not yet sent; the prompt runs twice.
- Fix:
  - `QueuedPrompt`: `state` adds `started`; add `deliveredEpoch` and `deliveredAt`.
  - modes.md §7: "An entry leaves the queue only when a canonical `turn.started` with its `promptId` is accepted. When the delivering
    epoch ends (release, expiry, revoke, device deletion), its `delivering` entries return to the head of the queue as `queued`."
  - modes.md §5.5: "Expiry also makes a continuation when a prompt was delivered in the epoch and no `turn.ended` followed."
  - handoff.md A6: "Before delivering a re-queued prompt, the new holder looks in the materialized transcript for a user record with
    the same text after the last turn boundary; if found, the prompt counts as started."

### CR-4 (major): leases bind to a device id, not to the process that holds them

- Scenarios: 8, 11, 15, 4.
- Contract: schemas `HeldLease {sessionId, epoch}` and `Lease` (no process identity); stream.md §4.3 ("After reconnecting, a device
  sends `hello` with the leases it believes it holds (`held`); the `welcome.leases` list is authoritative"); handoff.md §9 (the
  device "stops driving every session not listed … and keeps the listed ones"); ContinuationReason `self_fence` (no procedure
  produces it).
- Gap: (a) A runner or daemon that crashed and restarted says hello with `held: []`; welcome lists its old lease; it keeps a lease
  it has no agent for and renews it. The session stays `running`, never expires, and the cut turn is never continued. (b) A device
  that self-fenced at 45 s and reconnects before the router's 60 s expiry gets the lease listed again; what it must do is undefined.
  (c) Two processes with one token (a second daemon, a copied volume, a cloned machine) take turns on the socket and both pass the
  fence for the same epoch.
- Fix:
  - stream.md `hello`: add `instanceId` (a ULID per process start). modes.md §5.1: the lease records `holderInstanceId` when the
    grant is acked. modes.md §5.3: fencing compares (deviceId, instanceId).
  - stream.md §4.1: "At hello, the device's leases held by another `instanceId` get the §5.5 expiry actions (continuation reason
    `lease_expired`); `welcome.leases` lists only this instance's leases."
  - handoff.md §9: "A listed lease that the device already self-fenced is released at once, with continuation
    `{needed: true, reason: self_fence}` if a turn was cut."

### CR-5 (major): one local writer per session is not enforced

- Scenarios: 5, 6, 15, 17.
- Contract: handoff.md §10 ("A `lease.request` from the device that already holds the lease returns that lease with the requested
  `kind`; the device switches internally (stops its ACP agent for S before the TUI starts)"); handoff.md A3 ("If N was the last
  holder and its local session files strictly extend the stored ones … Otherwise materialize the stored state"); state.md §13.3
  and §15.4 (no materialization while a local process has the session open); config.md §3 WrapperEvent `lease_lost` ("send
  interrupt … do not kill the child"); A5 sends `restart`; agents.md hook table (`SessionStart` sends `lease.request {reason:
  tui_started}`).
- Gap: (a) `tui_started` comes from the SessionStart hook of a TUI process that is already running, so "before the TUI starts"
  cannot hold. The daemon stops its ACP agent mid-turn with no `turn.ended` and no continuation, and the TUI, which never reloads its
  transcript, appends from its own copy: the JSONL forks and is committed under the valid lease. (b) On a return to the laptop, a
  stale TUI still has the session open (the wrapper keeps the child; an unwrapped TUI was never stopped). A3 can neither adopt nor
  materialize, has no timeout and no failure outcome, and `restart` only comes at A5. The handoff stalls while the lease is renewed;
  with an unwrapped TUI, until someone closes it.
- Fix:
  - handoff.md §10: "A kind switch on the holding device is refused with `lease_held {holderKind}` while the holder reports
    `running`, `awaiting_permission` or open inputs; when idle it is granted as a new epoch."
  - handoff.md A3: "A wrapped TUI with the session open gets WrapperEvent `stop` (new: end the child, keep the terminal) and is
    waited for up to `agentExitWaitMs`; A3 then proceeds and A5 sends `restart`. With an unwrapped TUI open (a live pid in
    `<cfg>/sessions/*.json`), the device releases with the granted continuation and resumeFrom (CR-2) and the session is
    `paused(open_in_stale_terminal)` (new PausedReason) until that pid exits."
  - handoff.md A2 and A3 are bounded together by `handoffSyncTimeoutMs`; on timeout the device releases as above and reports
    `session.error {sync_timeout}`.

### CR-6 (major): a stale attached terminal blocks phone prompts after the session moved

- Scenarios: 20, 1, 5.
- Contract: modes.md §7 ("Prompts to a session attached to a terminal get `409 open_in_terminal`" unless the wrapper can inject
  prompts); modes.md §4 (`if s.attached and present(L) and mode != cloud: return L`).
- Gap: desiredRunner ignores a terminal on an absent laptop; the prompt route does not. A TUI frozen by sleep, or left open after the
  cloud took over, keeps `attached`, so the phone cannot queue the prompt the machine would run. This blocks the main "continue from
  the phone" flow in every mode.
- Fix: modes.md §7: "`409 open_in_terminal` applies only while the attaching device is present and holds the session's lease or is
  its desired runner; otherwise the prompt is queued." modes.md §5.2: "A grant to another device clears `attached`; the daemon marks
  the attached TUI stale (agents.md §4.4)."

### CR-7 (major): project edits of a cut turn are not tied to the handoff and are not fenced

- Scenarios: 1, 2, 3, 8, 15.
- Contract: handoff.md §2.1 R4 (events, then the resume set with `epochs[S] = E`, then "every pending change of the session's
  space"); the budget rule ("When the budget ends before R6, H stops; the lease then expires"); modes.md §5.3 (fencing covers session
  state); state.md §8 (plain CAS for space files).
- Gap: (1) R2 and R3 can take 12 of the 20 s; R4 commits the transcript before the space, so an overrun leaves a cloud transcript
  that says "edited X" while X is missing or old in the cloud space, and the continuation does not say so. (2) After an involuntary
  loss the old agent keeps writing project files until it self-fences (up to 45 s after its last acked renew; after a missed revoke
  deadline, until its next renew returns `ok: false`). Those edits commit later by plain CAS and merge into files the new holder did
  not touch, without telling either agent: two agents' work interleaves in one tree. (3) No contract says project files are outside
  the fence.
- Fix:
  - handoff.md R4: order (i) the session's space, paths written during the cut turn first; (ii) the resume set; (iii) events.
    `LeaseReleaseMsg` adds `spaceComplete: bool` and `pendingPaths` (at most 100); when incomplete, the continuation prompt lists them.
  - state.md §8, add: "Changes a device made under a session's cwd while that session's agent ran, after the device's last
    acknowledged commit, and discovered after an involuntary loss of that session's lease, are committed only as conflict copies and
    reported with warning `lease_lost_edits`."
  - modes.md §5.3, add: "Fencing covers session state only; space files, including `.git`, are not fenced (state.md §8, §12)."

### CR-8 (major): a flush can end inside a compaction group, and an unwrapped TUI keeps writing after it

- Scenarios: 16, 1.
- Contract: handoff.md R4 ("tail the transcript to its last complete line"); handoff.md §10 (an unwrapped TUI "cannot be
  interrupted"; the daemon releases with `turnState: mid_turn`); docs/research/claude-state.md (compaction writes
  `compact_boundary`, then attachments, then the `isCompactSummary` user record; the writer buffers "up to 256 KiB per write").
- Gap: the last complete line can be the boundary or an attachment, before the summary record. The cloud then resumes from a
  boundary with no summary and continues with almost no context, silently. A TUI that is unwrapped, or not yet stopped, keeps
  appending after R4, so the cloud gets whatever was on disk at that instant.
- Fix:
  - handoff.md R4 and state.md §15: "A flush never commits a prefix that ends between a `compact_boundary` record and the next
    `isCompactSummary` user record. It waits up to 5 s for the group to complete, else commits only the prefix before the boundary."
  - handoff.md §10: "Wrapped TUI: after the interrupt, wait for the Stop or Interrupt hook, then for the transcript size to stay
    unchanged for `transcriptSyncDebounceMs` (at most 5 s), before R4. Unwrapped TUI mid-turn: release with `turnState: unknown`."

### CR-9 (major): the cut turn's lazy files always go to a conflict branch

- Scenarios: 22, 1, 4, 17.
- Contract: handoff.md §2.3 ("Lazy files (subagents, workflows, uploads, scratchpad) follow later under the same epoch only while H
  still is the last holder; otherwise they go to a conflict branch"); modes.md §5.2 step 4 (`lastHolderDeviceId` changes when the
  next grant is acked) and §5.4 (an unacked grant still moves the epoch).
- Gap: H uploads lazy files after its release, and by then the new holder has usually acked (after a sleep, H uploads only once it
  wakes). Subagent transcripts, workflow state, uploaded images the transcript refers to by path, and the scratchpad of the cut turn
  therefore land in `conflicts/sessions/<sid>/…`. The cloud resumes without the subagent results and with dangling upload paths.
- Fix:
  - handoff.md R4: "Commit with the resume set every lazy-set file changed since its last upload, up to `sessionLazyWarnBytes`; list
    the rest in the continuation."
  - state.md §13.4: "A commit with `epochs[S] = E` older than the current epoch is accepted for lazy-set paths whose current entry
    was not written in a later epoch (path-level fence); otherwise it goes to the conflict branch."
  - handoff.md §11: the continuation prompt names the subagents and background tasks that were stopped.

### CR-10 (major): guard.resolved can be lost

- Scenarios: 9, 13.
- Contract: stream.md §5 `guard.resolved` (R→D, not acked; schema `id: false`); `DeviceWelcomeMsg` (no guard state); state.md §9.
- Gap: a device that is offline when the owner confirms or rejects, or when the guard expires or fails, never learns it. After a
  rejection it does not restore the files, so the folder keeps missing them and the next scan raises another guard (one wrong click
  then deletes them); after a confirmation it keeps the held commit pending.
- Fix: `guard.resolved` gets an `id`, is acked, and joins the re-send list of stream.md §4.1 step 4; `welcome` adds
  `guards: [{confirmationId, namespace, state, decision, seq}]` for this device's pending guards and those resolved within
  `guardConfirmationTtlDays`; state.md §9: "While a guard is pending the device keeps syncing every path outside the held commit."

### CR-11 (major): the mass-delete guard counts per commit and skips overwrites

- Scenarios: 13, 25.
- Contract: state.md §9 ("… moves and overwrites not counted). Trip when count > max(`massDeleteMinFiles`,
  ceil(`massDeletePercent`/100 × `trackedFiles`))"); webdav.md §7.2 (`Overwrite: T` replaces the destination).
- Gap: deletes spread over commits never trip it: a slow `rm -rf` seen across several 2 s debounce windows, a WebDAV client that
  deletes file by file, a tool deleting in small batches. A MOVE or COPY with `Overwrite: T` onto an existing folder, or a `move`
  with `toBase {any: true}`, removes the whole destination subtree uncounted.
- Fix: state.md §9: "count = file and symlink entries that no longer exist at their path, including entries of a destination
  subtree replaced by a move or copy, and excluding entries moved to a new path"; add `massDeleteWindowMs` (default 600000): router
  and device sum the counts over the window per (namespace, principal) and trip on the sum.

### CR-12 (major): applying a remote change can overwrite an unsynced local edit

- Scenarios: 12, 24, 3.
- Contract: state.md §8 (conflict copies are made only by "the writer whose change lost a CAS race"); state.md §15.4 covers
  transcripts only; nothing covers applying space files.
- Gap: a remote version can arrive for a path the device changed within the 2 s debounce, or while its scanner is still behind
  after a wake. No rule makes the receiver check the local file before replacing or deleting it, so the local edit, never committed
  and therefore not in history, is lost. CAS only protects the side that commits second.
- Fix: state.md §8, add an apply rule: "Before replacing or deleting a local path, the device compares the file with its
  last-synced record (size, mtimeMs, inode). On a mismatch it first commits the local content as a conflict copy, then applies. It
  writes to a temp file and renames it, re-checking the record immediately before the rename. A remote delete of a locally changed
  file keeps the file and commits it again with base `{absent: true}`."

### CR-13 (major): .git conflicts drop commits, can loop, and can break the repository

- Scenarios: 23, 3, 4.
- Contract: state.md §12 (the git authority is "the device holding a lease of any session whose cwd is inside that repository's
  worktree; when no such lease exists, the laptop"; the loser's file goes to `.git/lunafold-conflicts/<UTC>/`, never synced, pruned
  after 30 days; the apply order holds "within a commit"; `gitLockMaxWaitMs`).
- Gap: (a) The losing side's ref is kept only as a file: its commits are unreachable, `git gc` can prune them (git's default for
  unreachable objects is two weeks per git's documentation, not re-checked) and nobody is told. (b) Leases of two sessions in one
  worktree held by different devices make both of them authorities; their base-any writes overwrite each other's refs and index
  indefinitely. (c) The order holds only within a commit; a large change split over several commits can publish refs before their
  objects ("bad object" errors, for good if the objects' commit is held by a guard). (d) `git gc` removes more than 50 loose
  objects, trips the guard and holds the batch that contains the new pack. (e) The 600 s lock wait exceeds the 300 s handoff
  timeout.
- Fix:
  - state.md §12: "The loser also writes its ref value to `refs/lunafold/conflicts/<deviceName>/<UTC>/<refname>` (synced), and the
    router sends `files.conflict`."
  - "The router names one git authority per repository: the device whose lease in that worktree was granted last; with no lease,
    the laptop. Base-any `.git` writes from another device get `409 not_git_authority`."
  - "Writers commit `objects/**` first, then refs, packed-refs and HEAD, then index, in that order across commits; receivers apply a
    ref only when its object exists locally."
  - "`.git/**` deletes do not count for the mass-delete guard."
  - "A2 waits for `index.lock` at most `handoffSyncTimeoutMs`/2, then continues with warning `git_locked`."

### CR-14 (major): blob GC can delete a blob that a pending commit refers to

- Scenarios: 3, 14.
- Contract: state.md §2.2 ("The router does not verify at commit time that referenced chunks exist (cost); writers guarantee it";
  re-check after `blobRecheckAfterMs`); state.md §7.4 (a blob is live if referenced, or uploaded "less than `gcGraceDays` ago (R2
  `uploaded`)"); files-api.md §5 (`/blobs/missing`; `PUT` answers `existed: true`).
- Gap: a dedupe hit on an old blob that is no longer referenced (an old file restored, a branch checked out again after its versions
  aged out) gets no protection, because its R2 `uploaded` time is old. GC can delete it between the check and the commit (a sleep in
  between widens the window; the re-check runs only after 3 days). The commit is accepted and points at a missing blob: other
  devices and history get `blob_missing`.
- Fix: state.md §2.2: "`/blobs/missing` and `PUT /blobs` record `touchedAt` for each present or existing hash (DO table
  `blob_touch`, written at most once per hash per day)"; state.md §7.4: "A blob touched less than `gcGraceDays` ago is live."

### CR-15 (major): large spaces cannot cold-start on Fly in time, and large directories overflow a row

- Scenarios: 14, 11.
- Contract: machine.md §1.3 (rootfs reset at every start; "Space size on Fly is bounded by the 8 GB rootfs minus the image (1.5–2
  GB)"; "16 MiB/s on shared-cpu-2x, rootfs and volume alike"); handoff.md A2 (`handoffSyncTimeoutMs`); files-api.md §5 (one chunk
  per `GET /v1/blobs/{sha256}`, no batch download); state.md §1 ("index entries packed per directory (or similar)"); Cloudflare
  limits in docs/research/cloudflare.md (Free plan 100,000 Worker requests per day; 8 MiB per DO SQLite row, `doSqlRowMaxBytes`).
- Gap: (1) At 16 MiB/s one 5 GB file alone takes 298 s to write (about twice that if reading `/data/cache/blobs` shares the cap),
  so a cold handoff of its space hits the 300 s timeout, and the file leaves only 1 to 1.5 GB of the rootfs free. (2) 100k small
  files need 100k blob GETs on a cold start: the whole Free daily request quota in one start (other traffic then fails for the rest
  of the day); on Paid, minutes to tens of minutes (estimate). (3) 100k entries in one directory at an estimated 300 to 450 bytes
  each is 30 to 45 MB, far over an 8 MiB row, and each commit there rewrites the row.
- Fix: files-api.md §5: add `POST /v1/blobs/batch-get` (`{sha256s}` up to `blobBatchMaxCount`, answered in the framing of
  `POST /v1/blobs/batch` up to `blobBatchMaxBytes`); handoff.md A2: replace the fixed timeout with "no progress for
  `handoffSyncStallMs`" and start A3 to A6 once the session's cwd subtree is complete (the rest continues in the background);
  machine.md §1.3: "A space larger than the rootfs budget makes its Fly sessions `paused(space_too_large)` (new PausedReason)";
  state.md §1: "Packed index rows hold at most 512 KiB; larger directories split into `(dir, shard)` rows."

### CR-16 (major): WebDAV's implied base overwrites agent edits silently, and phone locks block the agent's flush

- Scenarios: 24, 25, 1.
- Contract: webdav.md §6 (base order `If-Match`, `If-None-Match: *`, lock token → `lock.baseEtag`, "`seen.get(principal, path)`
  within `webdavSeenTtlMs`", else `{any: true}`; conflict copies only for the lock and seen bases; step 7 "Successful PUT records the
  new etag with `seen.record`"); state.md §11 (an enforced lock blocks other writers with `423 locked`; "The syncer keeps a blocked
  change" pending); `CreateLockRequest.reason` `agent_writing`.
- Gap: (1) With no `If-Match` and no read in the last 24 h (an editor kept open for a day, an app with its own cache), the PUT uses
  `{any: true}` and overwrites the agent's newer content with no copy. (2) After a PUT that made a conflict copy, step 7 does not say
  which path's etag is recorded; if it is the original path, the client's next save there overwrites the agent's version silently.
  (3) A phone's enforced lock (up to 3600 s) blocks the agent's writes to that file; at a handoff R4 cannot commit them and the next
  holder resumes without them. (4) No contract says who takes an `agent_writing` lock.
- Fix: webdav.md §6: "`{any: true}` only when the path is absent or its current version was written by the same principal;
  otherwise base `{absent: true}` with `onConflict: conflict_copy` (`201` with the copy's `Location`)"; step 7: "After a conflict
  copy, `seen.record` only for the copy's path"; handoff.md R4: "A change blocked by another principal's lock is committed at once
  under a conflict-copy name and listed in the continuation"; state.md §11.1: define the taker of `agent_writing` (the holder, for
  each path its agent writes during a turn, released at turn end) or remove the value.

### CR-17 (major): a WebDAV save after the lock expired fails with 412

- Scenarios: 25.
- Contract: webdav.md §7.3 (a refresh with an unknown token → `412`); webdav.md §9 (an `If` header whose lists are all false →
  `412`); state.md §11 ("Expired locks are ignored and removed by the alarm").
- Gap: a phone app suspended in the background keeps its token past the 600 s default (whether iOS and Android File Provider apps
  refresh locks while suspended is unverified); its save sends `If: (<token>)`, the lock is gone, the PUT gets `412`, and the
  user's edit stays only in the app (what apps do on `412` is unverified; some drop the save).
- Fix: webdav.md §7.3: "An expired lock leaves a tombstone (token, principal, path, baseEtag) for `webdavSeenTtlMs`. An `If` list
  naming a tombstoned token of the same principal and path is true, and the PUT uses base `{etag: baseEtag}` with
  `onConflict: conflict_copy`. UNLOCK of a tombstoned token → `204`."

### CR-18 (major): failing agent credentials are invisible to the router

- Scenarios: 10, 20.
- Contract: agents.md §3.6 ("`claude auth status` … run at runner start and hourly"); PausedReason has only `agent_auth_missing`;
  ErrorReason has no authentication reason; handoff.md A4 (`paused(agent_auth_missing)`).
- Gap: `auth status` reports that a credential exists, not that the API accepts it (for env tokens this is unverified). An expired
  or revoked long-lived token or API key makes every turn fail: queued prompts are delivered and consumed, the first `session.state`
  consumes the continuation, and the session looks idle or errors with no cause. The laptop's credential is never checked.
- Fix: agents.md §3.6: "An authentication failure inside a turn (API 401 or 403, or the ACP authentication error) sets
  `AgentAuthStatus {ok: false, warning: agent_auth_failed}` at once"; PausedReason adds `agent_auth_failed`, used for laptop and
  machine targets; the failing prompt returns to the head of the queue and the continuation is kept until a turn starts.

### CR-19 (minor): a turn_end revoke cannot be withdrawn

- Scenarios: 5, 6, 7. Contract: modes.md §5.6; stream.md `lease.revoke`.
- Gap: after `revoke {turn_end, return_to_laptop}` the laptop sleeps again or the mode flips back; the machine still releases at
  turn end, and the session goes through a needless release, grant and resume (or `paused(laptop_away)` in laptop mode).
- Fix: add R→D `lease.revoke_cancel {sessionId, epoch}` (acked, re-sent): "The router sends it when desiredRunner returns to the
  holder before the release arrives; a release that crosses it is answered by granting the lease to the same holder again."

### CR-20 (minor): revoking a lease that is only granted

- Scenarios: 6, 7. Contract: modes.md §5.4, §5.6; the bring-back route.
- Gap: a mode change or bring back while the target's grant is not yet acked: the revoke goes to a device that may not have the
  grant; bring back answers `200 {changed: false}` because the machine does not "hold" the lease, then the machine resumes.
- Fix: "Revoking a `granted` lease withdraws the grant as in §5.4 (`lease = null`, epoch kept, continuation and resumeFrom kept)
  and sends `lease.lost {superseded}`; bring back treats a machine grant as held."

### CR-21 (minor): "suspended" leases are undefined

- Scenarios: 8, 5. Contract: modes.md §5.5 ("a device treats all its leases as suspended until `welcome.leases` (or an `ok` renew)
  confirms them").
- Gap: whether a suspended holder may keep its agent running, commit, send events or start a queued prompt, and how suspension ends
  without a welcome, is not stated.
- Fix: "While suspended the agent keeps running; commits and `session.events` queue locally; no new turn starts; the self-fence
  deadline still applies; a welcome without the lease means the lease is lost."

### CR-22 (minor): machine partitions

- Scenarios: 8, 11. Contract: modes.md §8 rows "`ready` | runner socket lost (not graceful) | `starting` or `stopped`", "`starting`
  | `start()` error or no `hello` in time", "`failed` | owner retry"; machine.md §1.6 (idle exit needs the router's ack).
- Gap: the socket-lost row acts at once, so a 10 s blip leads to `provider.status()` and maybe `start()` on a running machine; no row
  handles a runner `hello` in `failed`, `stopped` or `starting`, so after a long partition sessions stay
  `paused(machine_start_failed)` although the runner is back; an idle runner that cannot reach the router cannot idle-exit and keeps
  billing.
- Fix: add rows "`ready` | socket lost | stays `ready` until `wsCloseGraceMs` passes without a hello, then the existing row" and
  "`starting`, `stopped` or `failed` | runner `hello` | `ready` | reset retries, grant pending sessions"; machine.md §1.6: "A runner
  with no leases and no router contact for `idleExitS` exits on its own."

### CR-23 (minor): drain and resize while sessions want the machine

- Scenarios: 11, 4. Contract: modes.md §8 (`ready → draining → stopping`), modes.md §4.
- Gap: desiredRunner still returns a `draining` or `stopping` machine, so a session released during the drain can be granted to it
  again; turns still running at the drain deadline have no defined outcome.
- Fix: "desiredRunner treats a `draining` or `stopping` machine as unavailable; its sessions wait in `handoff` until it is `ready`;
  at the drain deadline the router applies the §5.5 expiry actions with continuation reason `resize` or `shutdown`."

### CR-24 (minor): agent crash and device revocation skip the continuation

- Scenarios: 11, 10. Contract: modes.md §3.2 (`agent_crashed`: "the agent process exited during a turn and restarting it failed");
  files-api.md §12 (device deletion clears leases; "`lease.lost {device_revoked}` is not deliverable; the next grant fences it").
- Gap: when the restart succeeds, whether and how the interrupted turn is continued is not defined; device deletion clears leases
  without `turn.ended`, cancelled inputs or a continuation.
- Fix: ContinuationReason adds `agent_restarted`: "After restarting a crashed agent mid-turn the holder continues per handoff.md
  §11"; "Device deletion applies the §5.5 expiry actions to the device's leases."

### CR-25 (minor): credential lifecycle

- Scenarios: 10. Contract: auth.md §11 (device token: "old token valid `tokenRotationOverlapMs`"; the laptop CLI writes the
  machine's Fly secret); webdav.md §12.3 ("deleting an app password deletes its records").
- Gap: a stopped machine that boots after the 5 min overlap starts with a revoked token (`4401`) until someone redeploys it; a daemon
  that crashes between the rotate response and the Keychain write is locked out; a deleted app password's locks remain until they
  time out.
- Fix: "`rotate-token` returns a pending token; the old one stays valid until the new one is first used (at most 7 days)";
  "Deleting an app password deletes its locks."

### CR-26 (minor): only five push types are re-sent after welcome

- Scenarios: 9. Contract: stream.md §4.1 step 4 (`lease.granted`, `session.prompt`, `session.permission_response`,
  `session.elicitation_response`, `lease.revoke`), stream.md §8.8.
- Gap: `session.cancel`, `session.upload_request`, `device.drain` (and `session.create`, unless it counts as a grant) are acked pushes
  outside the list; `lock.changed` has no id. A reconnecting device misses a cancel (the turn keeps running), a drain (the resize
  waits for the deadline) or lock changes.
- Fix: step 4: "every unacked push with an id, in send order"; `welcome` lists the current locks of the device's spaces.

### CR-27 (minor): DO restarts and resubscribe edge cases

- Scenarios: 18, 9. Contract: modes.md §5 and §7 (`QueuedPrompt` has no delivery time); stream.md §6; docs/research/cloudflare.md
  (hibernation drops memory; one alarm per object).
- Gap: no rule requires every deadline (grant ack, lease expiry, revoke deadline, delivery ack, guard TTL, presence) to be a stored
  column with the alarm armed for the earliest one at construction; `delivering` has no timestamp; a viewer `sinceSeq` above
  `lastSeq` (after a checkpoint restore) or below the oldest kept seq has no defined answer; the first `sessions.changed` is
  unbounded against the frame size limit.
- Fix: "All deadlines are stored columns; the DO arms its alarm for the earliest one at construction and after each change";
  `QueuedPrompt` adds `deliveredAt`; stream.md §6: "`sinceSeq` above `lastSeq` or below the oldest kept seq → `subscribed
  {reset: true}`, and the viewer reloads over HTTP"; page `sessions.changed` (at most 200 sessions per frame).

### CR-28 (minor): canonical events can disagree with the transcript

- Scenarios: 2, 17, 18. Contract: stream.md canonical events; modes.md §5.3 rule (b) and §5.5 (`turn.ended {lease_lost}`); state.md
  §13.4.
- Gap: events are sent for lines that may never be committed, so after an ungraceful handoff the live view shows history the cloud
  agent never saw; between expiry and the next grant the last holder's late events are accepted after the router's
  `turn.ended {lease_lost}`; conflict branches are created without telling anyone.
- Fix: "Events for transcript lines are sent after the line's commit is acknowledged, or the new holder retracts events beyond
  `resumeFrom.transcript` at A3"; "After `turn.ended {lease_lost}` of epoch E, events of E are rejected"; "A conflict-branch commit
  raises warning `conflict_branch` on the session."

### CR-29 (minor): stale pushes and early commits

- Scenarios: 15, 18. Contract: stream.md §5 (pushes carry `epoch`); handoff.md A1 and A3; modes.md §5.4.
- Gap: devices are not told to ignore a push whose epoch differs from the lease they hold, so a late `session.prompt` or permission
  answer of an older epoch can act; A3 may commit under E′ before the router recorded the ack (the grant may have been withdrawn
  after 10 s), which makes a needless conflict branch.
- Fix: "Devices ack but ignore session pushes whose epoch is not their current lease epoch"; "A3 commits only after an `ok` renew of
  E′."

### CR-30 (minor): permission requests across a handoff

- Scenarios: 21, 6. Contract: handoff.md R2; stream.md `permission.resolved`; DECISIONS.md OQ 16 ("`permission.resolved` with
  `by: runner` … has no listed emitter in stream.md").
- Gap: a phone answer that crosses the cut is recorded as the viewer's decision and pushed to a holder that no longer runs the tool
  (the UI shows "allowed", the tool never ran); a TUI's PermissionRequest hook on a sleeping laptop is still waiting after wake.
- Fix: "The router closes a session's open inputs when it processes a revoke now, the holder's `presence.sleeping`, a release or an
  expiry; later answers get `409 input_closed`"; "The holder emits `permission.resolved {by: runner}` for each input it cancels,
  before R6"; "The daemon answers waiting PermissionRequest hooks with deny when its lease is lost or suspended."

### CR-31 (minor): clock rules are incomplete

- Scenarios: 19, 12. Contract: state.md §8 (conflict-copy name format), state.md §3 (`mtimeMs` is "writer-reported").
- Gap: which clock dates conflict-copy names, history and `lastActivityAt` is not stated; a device minutes off names copies wrongly;
  future `mtimeMs` values put files first in newest-first views.
- Fix: "Devices date conflict-copy names in UTC from `welcome.serverTime` plus monotonic elapsed time; `mtimeMs` more than 24 h in
  the future is clamped to router time; `lastActivityAt` uses the router's receive time."

### CR-32 (minor): synced settings can trim transcripts on the machine

- Scenarios: 16. Contract: state.md §14.1 (the drop list covers credential env vars and secret-looking names);
  docs/research/claude-state.md (`CLAUDE_CODE_TRANSCRIPT_LOCAL_GC` trims records after compaction; "never set
  `CLAUDE_CODE_SKIP_PROMPT_HISTORY` …" on runners; `cleanupPeriodDays` default 30, minimum 1).
- Gap: a laptop `settings.json` `env` with these keys, or a small `cleanupPeriodDays`, is synced and applied on the machine, where it
  trims or deletes the transcripts Lunafold syncs.
- Fix: the §14.1 drop list adds `CLAUDE_CODE_TRANSCRIPT_LOCAL_GC` and `CLAUDE_CODE_SKIP_PROMPT_HISTORY`; the runner sets
  `cleanupPeriodDays` to at least `historyRetentionDays`.

### CR-33 (minor): the browser editor's base is not bound to its content

- Scenarios: 26. Contract: files-api.md §11.2 (open with `GET entry` and `GET file`; save with base `{version: <opened version>}`).
- Gap: if a commit lands between the two GETs with the file read first, the editor shows old content with a newer base and a save
  silently reverts the change; the other order gives a needless `409`; a save after the file was deleted or moved is undefined.
- Fix: "The editor's base is the `ETag` of its `GET file` response (`{etag}`)"; "A `409` with `current: null` offers saving as a new
  file (base `{absent: true}`)."

### CR-34 (minor): WebDAV recursive DELETE and Overwrite: T bypass CAS

- Scenarios: 25, 24. Contract: webdav.md §7.2; webdav.md §7.4 ("base from `If-Match`/`If`, else `{any: true}`").
- Gap: a folder delete or overwrite from a phone removes files the agent wrote seconds earlier, below the guard threshold and without
  a copy (recoverable only from history).
- Fix: "If any entry in the subtree was written by another principal since this principal last saw it (or within
  `webdavSeenTtlMs`), the request is stored as a pending guard (`403` with text, as §7.4)."

### CR-35 (minor): large folder renames

- Scenarios: 13, 14, 25. Contract: state.md §4.1 (`move` of a whole subtree); state.md §4 ("affected entries >
  `commitMaxAffectedEntries` → `413 too_large`").
- Gap: renaming a folder with more than 10000 entries is refused; a device that then commits it as deletes plus puts trips the guard
  and the rename waits for the owner; a WebDAV MOVE of such a folder fails.
- Fix: "A writer splits a move above the cap into moves of child subtrees, each under the cap, in consecutive commits"; "The guard
  counts a delete paired with a put of the same `contentId` in the window as a move."

### CR-36 (minor): dark wakes look like a laptop that is back

- Scenarios: 5, 1. Contract: presence (modes.md), handoff.md §9; DECISIONS OQ 1.
- Gap: macOS maintenance or Power Nap wakes can run the daemon for seconds (how the daemon sees them is unverified); its `hello`
  makes the laptop present and starts a return to the laptop that cannot finish.
- Fix: "The daemon reports present only after a full wake (display awake or user activity); during other wakes it stays away."

### CR-37 (minor): session.create crash window

- Scenarios: 18. Contract: stream.md `session.create`, `session.register` (`SessionRequestId`).
- Gap: a device that crashes after ACP `session/new` and before registering loses the requestId to sessionId mapping; the re-sent
  `session.create` creates a second session and the first is orphaned.
- Fix: "The device stores the requestId before `session/new` and the new sessionId before `session.register`; a re-sent
  `session.create` with a known requestId registers the existing session."

### CR-38 (minor): Fly host capacity has no fallback

- Scenarios: 11. Contract: machine.md §3; docs/research/fly.md (a volume pins its machine to one host).
- Gap: if the host lacks capacity every start fails until it frees up; nothing falls back.
- Fix: "After the start retries fail with a capacity error, the provider creates a new volume and machine in the same region, then
  in the next configured one; `/data` is rebuilt from the index (needs CR-1's tree identity) and the token comes from the Fly
  secret."

### CR-39 (minor): the idempotency TTL is shorter than plausible offline periods

- Scenarios: 3. Contract: state.md §4 (`idempotencyKey` kept 24 h).
- Gap: a device offline for more than 24 h retries a commit whose response it never got; the key is gone, the bases now point at its
  own earlier result, and it gets `409`: its own change becomes a conflict copy, and deletes and moves fail.
- Fix: "On `409` for a retried commit, the writer treats a change whose intended result is already current as done: a put whose
  current `contentId` equals its own, a delete of an absent path, a move whose target has the `contentId` and whose source is
  absent."

### CR-40 (minor): the sleep budget is not split

- Scenarios: 1, 4. Contract: handoff.md §2.1 (budget; R2 `acpCancelWaitMs`; R3 `agentExitWaitMs` plus 2 s); DECISIONS OQ 1 (how long
  macOS lets the daemon delay sleep, unverified).
- Gap: one session's stop steps can take 12 of the 20 s; with several sessions, serial or parallel is not said; when the budget
  runs out the holder stops silently and the machine waits up to 60 s for expiry.
- Fix: "Sessions are released in parallel; R2 and R3 together get at most half the budget; 2 s before the budget ends the holder
  sends `lease.release` with what it has committed (`spaceComplete: false`, CR-7) instead of stopping silently."

## Not verified

- How long macOS lets a daemon delay sleep after will-sleep, so whether 20 s is available (DECISIONS OQ 1).
- Whether Go's monotonic clock advances during macOS sleep; the fencing argument needs elapsed time that includes sleep (DECISIONS
  OQ 2).
- Whether Fly's 16 MiB/s cap is one budget shared by rootfs and volume, which would halve cold-start throughput.
- Whether iOS and Android File Provider WebDAV clients refresh locks while suspended, and what they do on `412`.
- How the daemon can tell a dark wake from a full wake.
- Whether `claude auth status` checks an env-provided token against the API.
- Whether Claude's SessionStart hook (source `resume`) runs before or after the TUI reads the transcript (CR-5 holds either way).
- git's default prune expiry for unreachable objects (two weeks per git's documentation, not re-checked here).
- The time to fetch 100k blobs one GET at a time, the bytes per packed index entry, and the size of a 1,193-chunk commit
  (estimates).
