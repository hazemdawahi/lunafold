# Chaos: sessions (two sides running one session; compaction across a handoff; phone edits against the agent)

Agent id: chaos-sessions. Ports 19300-19399 (stack base 19300). State directory `e2e/.chaos/ss`. Scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/chaos-sessions/`. Test file `e2e/chaos/sessions.test.ts`,
helpers `e2e/chaos/lib/sessions-*.ts`. Scope: docs/PLAN.md "Chaos test", Agent 3 second half.

Status: DONE.
- Ten scenarios (S1a–S1c, S2a–S2b, S3a–S3e) pass: three full-file runs in a row on the final code (final-3..5).
- The e2e suite is green on ports 19300+ (34 passed, 2 skipped).
- Eight product bugs were fixed at the root, each with a unit or component test that fails without its fix.
- The suites of every changed component are green: `go test -race ./...` and `go vet` for the whole app module,
  gofmt clean; router `vitest run` (40 files, 362 tests) and `tsc`; e2e `tsc`.

## How to run

```sh
cd e2e && LUNAFOLD_E2E_PORT_BASE=19300 LUNAFOLD_E2E_STATE_DIR=$PWD/.chaos/ss \
  npx vitest run --config vitest.chaos.config.ts chaos/sessions.test.ts
```

`LUNAFOLD_E2E_KEEP=1` keeps the run directories; `-t "S1b|S1c"` selects scenarios; `LUNAFOLD_E2E_BIN_DIR=<dir>` runs
prebuilt binaries (how the can-it-fail checks ran broken builds without touching the shared tree).

## Faults and how they are injected

- Frozen laptop or machine (lid closed, VM paused): SIGSTOP to the daemon's (or runner's) process group and to the
  process group of each ACP agent it started (the agent runs with `Setpgid`), SIGCONT to all of them at once. Processes
  are found by PID from `ps` (the harness's process and its descendants), never by name.
- A second runner process for the machine device (a cloned volume: its own `LUNAFOLD_DATA` with the first runner's
  rotated `state/device-token`), started by the harness while the first one holds a lease.
- Owner actions through the phone (Switch to laptop, prompts), WebDAV (`PUT` with and without `If-Match`, `LOCK`/`If`),
  the files API as the page's editor saves it (blob `PUT`, then `POST /v1/ns/{ns}/commit` with `base {etag}`).
- Fake agent (app/cmd/fake-acp-agent) additions, all additive: `fake:read <path>` (Read tool, the file's text as the
  result), `fake:ls <dir>` (the directory's names), `fake:context` (the conversation the agent would send to the model:
  the parentUuid chain from the transcript's leaf back to the first record or the last `compact_boundary`, as Claude
  Code loads a resumed session), `fake:compact <ms>` (the summary record follows the boundary after `<ms>`; a cut turn
  abandons it, leaving a boundary without summary). Tests: `app/cmd/fake-acp-agent/inspect_test.go`.

## Scenarios

Every scenario waits for a proven point, injects the fault, and checks afterwards from the router's events, the
daemon's or runner's log and the files that the fault landed there. Invariants after recovery: every acknowledged or
agent-made write survives (final tree, conflict copy or history; hashes compared on laptop, machine and router); the
phone's render map has every transcript record once and in order, each viewer prompt once; per epoch all
device-emitted events come from one device, and no device event of an epoch is accepted after the router's
`turn.ended {lease_lost}` for it (CR-28); files and transcripts converge; conflict copies, conflict branches and
warnings appear exactly where the contracts say.

| # | Fault and proven point | Expected (contract) | Invariants checked | Status |
|---|---|---|---|---|
| S1a | Auto. The laptop runs a turn (`before.md` written and in the router, the turn sleeps before writing `late.md` and `shared.md`); SIGSTOP daemon + agent; held until the router expired the lease (`turn.ended {lease_lost}` epoch E), granted the machine E+1 and the machine continued, and the phone made the machine edit `shared.md`; then SIGCONT | lease expiry and continuation `lease_expired` (handoff.md §4, modes.md §5.5); the woken laptop self-fences or learns the loss from welcome/renew; its later session writes are refused (`stale_epoch`, CR-28), its edits after the last acked renew become conflict copies with `lease_lost_edits` (state.md §8.2), its divergent transcript a conflict branch (state.md §13.4); the session stays on the machine until Switch to laptop moves it to the laptop (D-129, handoff.md §6) | `shared.md` = the machine's edit on 3 sides; no regular `late.md` anywhere; "laptop turn finished" never reaches the router; one device per epoch; the laptop's agent for the session exits; the next laptop turn reads the machine's `shared.md` | pass (after B6) |
| S1b | The machine runs a long turn (its first file in the router); the laptop wakes and the session stays on the machine (`running`, lease `active`, `canSwitchToLaptop`, no revoke, D-129); SIGSTOP runner + agent; owner "Switch to laptop" now; SIGCONT after the laptop took the session | revoke `now` unanswered → at `revokeDeadlineMs` the router ends the lease (`lease.lost superseded`), and once the lease's time ran out it grants the laptop with the continuation (D-401); the thawed runner stops driving, its late writes do not land as current versions | `s1b/m-late.md` never a regular file (only a conflict copy); `shared.md` = the laptop's v2 everywhere; the machine's agent exits; one device per epoch; each record once | pass (after B1, B4) |
| S1c | The machine holds a session mid-turn (laptop asleep); a second runner process with the same machine identity connects | the newest connection wins: old connection `4409`, its leases end with the expiry actions, warning `duplicate_instance` (modes.md §2 Instances, CR-4); the new runner gets epoch+1 and continues the cut turn; the old process stops driving at once and never gets a write accepted for the session | no event of the epoch after `lease_lost`; "runner one finished" never reaches the router; runner #1's agent exits within 15 s; its late `a-late.md` never written; `shared.md` = the new runner's v2 on 3 sides; any conflict copy holds only runner #1's late text; runner #1 reconnects after `reconnectMaxMs` and serves the next turn; converged; branch names carry the device name | pass (after B2, B3, B7) |
| S2a | Compact on the laptop (`fake:compact`), more turns, the laptop sleeps with a prompt queued → the machine resumes; then compact on the machine, the laptop wakes and Switch to laptop takes it back | the resumed agent starts from the compacted transcript (handoff.md §2.2 A3/A5, state.md §13) | `fake:context` on the machine = the laptop's context (boundary, summary, every record after it; nothing before, nothing missing), then the same back on the laptop; each record once on the phone, each viewer prompt once | pass (after B8) |
| S2b | `fake:compact 60000`: the laptop's transcript has a boundary without its summary; the laptop sleeps | the release flush waits ≤ 5 s, then commits only the prefix before the boundary (CR-8); the machine continues from the prefix; the phone shows no abandoned compaction (handoff.md §11 rule 11); the laptop's cut compaction is gone on its return, since nothing of the conversation is in it (state.md §15.4, D-409) | the boundary never reaches the machine; the machine's context = the prefix; the laptop's context after the return = the machine's; no conflict branch and no warning | pass |
| S3a | The agent writes `doc.md` on the laptop while its upload is held (proven: laptop file new, router entry old); the phone PUTs `doc.md` over WebDAV with no lock and no condition | the phone's PUT commits (`204`); the laptop's commit loses the CAS → conflict copy of the agent's version (state.md §8) | both versions on 3 sides; the agent's next turn reads the phone's text and lists the copy | pass (after B5) |
| S3b | Just after the agent's write committed, the phone PUTs with its stale implied base | `201` with `Location` of the phone's conflict copy (webdav.md §6) | both versions; the agent's version stays at the path | pass |
| S3c | Phone LOCKs `doc.md`; the agent writes it (laptop commit `423`, stays pending); PUT with `If: (<token>)`, UNLOCK | `200` LOCK, `204` PUT, `204` UNLOCK; the laptop's pending change then loses the CAS → conflict copy (state.md §11.3) | both versions; the agent's next turn sees the phone's text | pass |
| S3d | Phone GET (etag e1); the agent's write commits; PUT `If-Match: e1` | `412`, no conflict copy, nothing overwritten (webdav.md §6, §10) | the agent's version current; a re-GET + `If-Match` save then lands | pass |
| S3e | The page's editor opened `doc.md` (etag e1); (i) the agent's write commits first, the editor saves with `base {etag: e1}`; (ii) the editor saves while the agent's write is held | (i) `409 conflict` with `details.conflicts[].current` (files-api.md §11.2), merge, save with the current etag; (ii) the save commits, the laptop's change becomes a conflict copy | no silent overwrite either way; the agent's next turn reads the result | pass |

## Bugs found and fixed

B1. app runtime, release R4 (S1b). A device that read a `revoke {now}` after the router's revoke deadline committed
its later space edits as the holder's.
- Root cause: the machine was frozen past `revokeDeadlineMs`; thawed, it handled the buffered revoke before the
  `lease.lost`, and the release's R4 space flush (`Syncer.Flush`) committed the agent's post-deadline edits as normal
  commits. Space files are not epoch-fenced (handoff.md §2.1), so the router took them: `s1b/m-late.md` landed as a
  regular file and could replace the new holder's versions.
- Fix: `leases.Manager.Confirm(ctx, sid, epoch)` (app/internal/runtime/leases/manager.go): true when the last ok
  renew is at most `leaseRenewIntervalMs` old (wall and monotonic) and the lease is not suspended, else one renew now
  and true only if the router confirmed the same epoch. `engine/handoff.go` calls it before the R4 space flush; an
  unconfirmed lease flushes nothing as the holder's, the lease is lost and the edits go through
  `Syncer.OnLeaseLost` (conflict copies, state.md §8.2).
- Tests: `leases.TestConfirmRenewsWhenTheLastAckIsOld`; `engine.TestRevokeReadAfterTheDeadlineCommitsNoSpaceEdits`
  (fails without the fix: "the space was flushed as the holder's commits").

B2. app runtime, wsclient (S1c). A stale wake token cut the `4409` wait short.
- Root cause: `Reconnect()` and `SetOnline(true)` put a token in the buffered `wake` channel; the connection attempt
  that served it left it there, so the next `sleep(reconnectMaxMs)` after a `4409` returned at once. Runner #1 came
  back 31 ms after its `4409` and took the session back from the new runner (stream.md §4.3 says wait
  `reconnectMaxMs`).
- Fix: `wsclient.Client.Run` drains `wake` before each connection attempt (app/internal/runtime/wsclient/client.go).
- Test: `wsclient.TestReplacedAfterAManualReconnectStillWaits` (fails on the old code).

B3. app runtime, wsclient + node + engine (S1c). A process closed with `4409` kept driving its sessions until its next
welcome, at least `reconnectMaxMs` later.
- Root cause: `4409` means a newer instance's hello already ended this instance's leases (modes.md §2 Instances,
  CR-4), but the old process handled it like any disconnect: leases suspended, agent still running, and its space
  edits committed normally (space files are not fenced; HTTP still worked with the device token). Run 9 showed
  runner #1's `a-late.md` current and `shared.md` = runner #1's late edit, with the new holder's v2 demoted to a
  conflict copy.
- Fix:
  - `wsclient.Config.OnReplaced` is called on every `4409` close.
  - `node` wires it to `Engine.OnReplaced`.
  - `Engine.OnReplaced` calls the new `leases.Manager.LoseAll()`: every lease is lost at once, so the agent is
    cancelled and stopped, and edits after the last ack go through `Syncer.OnLeaseLost`.
- Tests: `wsclient.TestReplacedCallsOnReplaced`; `engine.TestReplacedLosesEveryLeaseAtOnce` (fails with a no-op
  `OnReplaced`).

B4. router, machine lifecycle (found when S1c followed S1b). A runner silent past `offlineAfterMs` (frozen process or
VM) and then heard again on its still-open welcomed socket stayed `stopped`/`starting` for good.
- Root cause: `tick` moves `ready` → `starting`/`stopped` while the runner is not online. Only a runner `hello` moved
  it back to `ready`, and a thawed runner sends no new hello on the socket it never lost. Sessions that needed the
  machine then hung in `handoff` with an idle runner (120 s in run full-1).
- Fix: at the top of `MachineLifecycle.tick` (router/src/control/machine.ts), a machine in `starting`, `stopped` or
  `failed` whose runner is seen within `offlineAfterMs` on an open welcomed socket (no close grace; new
  `MachineHost.runnerSeen`, router/src/control/app.ts) goes `ready` as after a hello.
- Test: `router/test/chaos-sessions.test.ts` (fails without the fix: "expected 'stopped' to be 'ready'").

B5. app agentstate (S3, after S3a's network off/on). A suspended lease made A2 branch the holder's own unuploaded
transcript tail.
- Root cause: `Held` is false while a lease is suspended (reconnect window), and `LastHolder` is false while the
  record exists. `writerEpoch` therefore said "not a writer", and `syncLocalSession` took the "another device holds
  it" path: it committed the tail as a conflict branch (`conflict_branch` warning, named `device-<UTC>` because the
  welcome had not come yet). Once the welcome confirmed the lease, the same lines were uploaded again as the
  holder's. modes.md §5.5 says a suspended device sends no session-state commit, and the lines become a branch only
  if the lease is lost.
- Fix: `syncLocalSession` (app/internal/agentstate/session_sync.go) returns without uploading or branching while the
  lease manager reports the session suspended (optional `Suspended(sessionID)` of the lease oracle, upload.go).
  - Confirmed: the lines go up as the holder's.
  - Lost: `LastHolder` → `stale_epoch` → conflict branch, as before.
- Test: `agentstate.TestASuspendedLeaseNeitherUploadsNorBranches` (fails without the fix: "the holder's own lines went
  to a conflict branch while suspended").

B6. app sync, lease-lost edits (S1a, run final-1). One loss reported twice made a conflict copy of the conflict copy.
- What happened: `s1a/late (conflict from e2e-laptop …) (conflict from e2e-laptop …).md`.
- Root cause: the laptop self-fenced, then learned the loss, and the engine calls `Syncer.OnLeaseLost` for both.
  Each call queues one `leaseLost` scan. The second scan found the first scan's copy: a new local file with the
  edit's mtime, after `lastAck`, not committed yet. It renamed that copy again, and the first copy's `ConflictOf`
  record was left pointing at nothing.
- Fix: `leaseLost` (app/internal/sync/leaselost.go) skips puts that carry `conflictOf`, i.e. conflict copies waiting
  for their commit.
- Test: `sync.TestSyncLeaseLostTwiceCopiesOnce` (fails without the fix with the doubled name). The e2e `converged()`
  check now fails any scenario whose tree holds a copy of a copy.

B7. app agentstate, conflict branch name (S1c). A branch made while the socket was down was named `device-<UTC>`.
- Root cause: `deviceName()` read the name only from the current welcome, and `Welcome()` is not ok between
  connections. Runner #1 branches its cut turn after its `4409`, so the branch did not get the device name that
  state.md §13.4 requires.
- Fix: agentstate keeps the last welcome's name, noted on every pass and every use (app/internal/agentstate/config.go,
  sync.go).
- Test: `agentstate.TestABranchMadeWhileTheSocketIsDownKeepsTheDeviceName` (fails without the fix: `device-…`).
  S1c now checks that branch names carry the device name.

B8. app agentstate, takeover (S2a: about 1 run in 3; seen in final-2 and in an S2 loop). The page showed two viewer
prompts twice after the session came back to the laptop.
- Evidence from the router's event log: right after `handoff:3`, the laptop sent a `retract`
  (`transcript_truncated`) of the machine's last six transcript keys. It then re-inserted them as new events, with
  `promptId: null` on the two user messages.
- Root cause: on a grant, the engine waits for the space sync and only then calls `PrepareSession` (A2–A3). In
  between, A2's background pass already saw the lease as held and drove the session from the laptop's local copy.
  That copy had been materialized before the machine's last two turns, so the pass, reconciling with the router's
  keys, retracted those turns' events as never stored. Once materialized, the records went out again as new events.
  The new holder never delivered those prompts, so it could not set their `promptId`, and the router's
  null-`promptId` rule (stream.md §8.5) does not apply to a retracted key.
- Fix: a held session waits (no upload, no events) while a transcript is stored and the device's copy has not become
  its basis under the held epoch. The new `PreparedEpoch` is set by `PrepareSession`, or by a pass of the device's
  own that uploaded while nothing else was stored (a session it created). Files: app/internal/agentstate/
  session_sync.go, api.go, store.go.
- Test: `agentstate.TestAGrantedSessionWaitsForItsPreparation` (fails without the fix: "events sent before the
  preparation: [retract:…]").

Test bugs fixed along the way (in `e2e/chaos/sessions.test.ts`):
- S1b accepted session state `handoff` while the revoked turn ran (modes.md: a lease revoked at turn end shows
  `handoff`) and uses the runner's real log file. Since 0.1.1 (D-129) the session stays on the machine after the
  wake, so S1b expects `running` with the lease `active`, `canSwitchToLaptop` and no revoke.
- S1a and S1b check that the stopped side's agent process exits, not that a self-fence line is logged. Thawed, a
  device may read `lease.lost` or a stale release before its fence tick, and all three stop the session.
- S1c snapshots agent PIDs before setup and wakes the laptop before checking convergence.

Files changed (all under the allowed paths; nothing committed):
- app/internal/runtime: `leases/manager.go` (+test), `engine/handoff.go`, `engine/presence.go` (+`release_test.go`,
  `leases_test.go`), `wsclient/client.go` (+test), `node/node.go`.
- app/internal/agentstate: `session_sync.go`, `upload.go`, `api.go`, `store.go`, `config.go`, `sync.go`
  (+`suspended_test.go`, `granted_test.go`).
- app/internal/sync: `leaselost.go` (+`leaselost_again_test.go`).
- app/cmd/fake-acp-agent: `turn.go`, `inspect.go` (+`inspect_test.go`).
- router: `src/control/machine.ts`, `src/control/app.ts` (+`test/chaos-sessions.test.ts`).
- e2e: `chaos/sessions.test.ts`, `chaos/lib/sessions-faults.ts`, `chaos/lib/sessions-checks.ts`.

## Can-it-fail checks

Each check broke the mechanism once and confirmed the test failed for the right reason. Go-side breaks were made in a
scratch copy of `app/` (`.../chaos-sessions/cif/app-*`) and run with `LUNAFOLD_E2E_BIN_DIR`, or by disabling the fix
in place for a unit test and then restoring it.

| Scenario / test | Break | Failure seen |
|---|---|---|
| S1a | scratch build: the engine never calls `Syncer.OnLeaseLost` (lost or fenced) | "the fenced laptop's late write landed as a regular file: … s1a/late.md" |
| S2a | scratch build: `openCompaction` ignores the summary (every compaction counts as open, so the release flush cuts before it) | "the machine: labels: expected [ …(6) ] to deeply equal [ 'boundary', 'summary', …(3) ]" (the machine resumed from before the compaction) |
| S2b | scratch build: the release flush mirrors past an open compaction at the deadline | "the machine's transcript has a boundary without summary" |
| S3 | scratch build: the laptop applies the phone's version over its unsynced edit without a conflict copy | S3a "one conflict copy: s3/doc.md: expected +0 to be 1" (the agent's version silently replaced) |
| S3 | scratch build: a commit that loses the CAS overwrites with base `any` | S3 still passed: in S3a/S3e(ii) the laptop pulls the phone's version before uploading, so the copy comes from the apply-side check, not the CAS loser (the step label now names both paths) |
| S1b | before B1's fix | `s1b/m-late.md` a regular file at the path (the thawed machine's flush committed it) |
| S1c | before B2's fix | runner #1 got two `4409`s 31 ms apart (no `reconnectMaxMs` wait) |
| S1c | before B3's fix | `a-late.md` current and `shared.md` = runner #1's late edit; the new runner's v2 only a conflict copy |
| S3 | before B5's fix | unexpected `conflict_branch` warning for the laptop's own session after S3a's reconnect |
| engine release test | `Confirm` check disabled | "the space was flushed as the holder's commits" |
| wsclient 4409 test | drain removed; separately, a stale kick injected | reconnect within 300 ms of the `4409` |
| engine `OnReplaced` test | `OnReplaced` a no-op | the session still running after `4409` |
| router lifecycle test | `runnerSeen` branch disabled | "expected 'stopped' to be 'ready'" |
| agentstate suspended test | guard disabled | "the holder's own lines went to a conflict branch while suspended" |
| S1a (B6) | before B6's fix (run final-1) | `s1a/late (conflict …) (conflict …).md` in the tree; `converged()` now fails on it |
| sync lease-lost test | before B6's fix | "a conflict copy of a conflict copy: proj/a (conflict from Alpha …) (conflict from Alpha …).txt" |
| agentstate device-name test | old `deviceName()` | "conflict branch = [conflicts/sessions/…/device-20261201T100000Z/transcript.jsonl]" |
| S2a (B8) | before B8's fix (final-2; s2loop-2) | "viewer prompts the page shows twice: expected [ …(2) ] to deeply equal []" |
| agentstate grant test | before B8's fix | "events sent before the preparation: [retract:…]" |

## Run timings

Full file, one stack, scenarios in file order S3, S1a, S2, S1b, S1c. Per scenario: the sum of its steps, in seconds.

| Run | Result | Total | S1a | S1b | S1c | S2 | S3 |
|---|---|---|---|---|---|---|---|
| final-1 (before B6–B8) | 5/5 | 178.8 s | 69.0 | 41.2 | 36.8 | 13.9 | 15.7 |
| final-2 (before B7, B8) | 4/5, S2a B8 | 197.9 s | — | — | — | — | — |
| final-3 | 5/5 | 178.1 s | 70.0 | 39.9 | 38.0 | 11.0 | 15.6 |
| final-4 | 5/5 | 178.5 s | 69.9 | 39.8 | 38.0 | 13.1 | 15.6 |
| final-5 | 5/5 | 177.4 s | 68.8 | 40.0 | 37.5 | 12.0 | 16.7 |

- S1a is mostly the frozen laptop waiting for lease expiry (`leaseTtlMs` 60 s): a fault held for a set time, as
  allowed.
- S1b holds the freeze past `revokeDeadlineMs` (30 s).
- In every final run the laptop self-fenced in S1a. The machine in S1b did not: it read the router's `lease.lost`
  first.
- e2e suite on base 19300: 34 passed, 2 skipped, 34.5 s.

## Flakes

- S2a's prompt shown twice (about 1 run in 3 before the fix) was B8, a product race, not a test flake.
- S3's laptop `conflict_branch` warning (consistent for a while) was B5.
- `engine.TestLeaseLostStopsSession` ("turn not cancelled") failed once inside a full parallel `go test -race ./...`.
  It passed 5 times in isolation, the engine package passed 4 more times, and two more full-module runs passed. It
  is an existing test of code these fixes do not touch (the lease.lost path), so it is recorded here, not changed.
- After the fixes, no flake was seen in the chaos file: final-3..5 all passed, and so did the S2 loop's first run.

Kept run directories (`e2e/.chaos/ss/mxrz*`) are the failing runs quoted above, kept as evidence. The router's event
log behind B8 is in `mxrzy9445edf/router/state` (table `ev`). They can be deleted.

## Contract changes

Not edited in contracts/; for the final agent to fold in (DECISIONS.md from D-99). Exact text:

1. agents.md §6, fake agent table: add four rows, and give `fake:compact` an optional delay.
   - `fake:compact [<ms>]`: append `compact_boundary` + summary records and `compaction_update`. With `<ms>`, the
     summary follows the boundary after `<ms>`, and a turn cut meanwhile abandons it, leaving a boundary without a
     summary.
   - `fake:read <relpath>`: a `Read` tool call whose result is the file's text.
   - `fake:ls <relpath>`: a `Bash` tool call `ls -1A <relpath>` whose result is the directory's names, one per line.
   - `fake:context`: say `context {"chain": [...]}`, the messages the agent would send to the model. Like Claude Code
     loading a session, it follows `parentUuid` from the transcript's last message back to the first record or the
     last `compact_boundary`. Tool blocks are named, not quoted.
2. handoff.md §2.1 R4, after "in this order (CR-7):", insert: "Before (1), a device whose latest `ok` renew is older
   than `leaseRenewIntervalMs`, or whose lease is suspended, renews once. Unless the router confirms the same epoch,
   the device commits nothing as the holder: the lease is lost (expiry actions, modes.md §5.5) and the space edits
   made after the last acknowledged renew go through `Syncer.OnLeaseLost` (state.md §8.2). A device stalled past
   `revokeDeadlineMs` reads the revoke after the router has already ended the lease."
3. modes.md §2 Instances, after "A process closed with `4409` waits `reconnectMaxMs` before it reconnects": insert
   "; it treats every lease it holds as lost at once (expiry actions of §5.5: the turn cancelled, space edits after
   the last acknowledged renew through `Syncer.OnLeaseLost`), without waiting for a welcome". stream.md §4.3,
   row 4409, device action: "device: its leases are lost at once (modes.md §2 Instances); wait `reconnectMaxMs`,
   then reconnect (a reconnect requested before the close does not shorten the wait); after 3 consecutive 4409s
   stop and report `duplicate_instance`."
4. modes.md §8 machine table, row "`starting`, `stopped`, `failed` | runner `hello` …": the event becomes "runner
   `hello` (it started by itself, restart policy, own machine), or the runner seen again within `offlineAfterMs` on
   its open welcomed socket (a stalled process or paused VM sends no new `hello`)".
5. modes.md §5.5 **Suspended**, after "output of a running agent is buffered locally": insert "; agent-state sync
   neither commits nor branches the session's transcript while suspended".
6. state.md §8.2, append: "A loss reported more than once (a self-fence, then `lease.lost` or a welcome without the
   lease) makes one conflict copy per edit: conflict copies not yet committed are not copied again."
7. state.md §13.4: "`<deviceName>` is the name of the device's latest welcome, also while it is disconnected."
8. handoff.md §2.2, after A3: "Until A2–A3 are done for the granted epoch, the device's background agent-state sync
   neither commits the session's state nor sends its events, unless nothing of the session is stored yet (a session
   it created). Its copy may still lag the previous holder's release flush."

## Not covered, and why

- Three consecutive `4409`s ending in a stop are not driven end to end: in S1c the clone stops before runner #1
  reconnects, so runner #1 gets one `4409`. The stop after three is covered by the wsclient unit tests; the
  wait-before-reconnect is checked end to end.
- TUI (terminal) sessions: every scenario uses ACP sessions with the fake agent. TUI fencing goes through the hook
  guard and banner, which other suites cover.
- The page's editor UI (router/web) is not driven. S3e makes the same files-API calls the editor makes (blob `PUT`,
  then commit with `base {etag}`) and checks the `409` body the editor merges from.
- A freeze in the middle of the release flush itself (between R4's space and transcript steps) is not injected: no
  proven point in the release is observable from outside without new test hooks.
- Residual window, analysed but not provoked: an agent write landing between `OnLeaseLost`'s scan and the agent's
  exit. The scan runs when the loss is detected, and the agent is stopped at the same moment. The sync engine's
  queued `lostPending` round re-scans before any commit under the session folder, which narrows this window to a
  write that finishes after both the scan and the re-scan.
- Edits committed while a lease is suspended and later lost: the self-fence (45 s) comes before the router's expiry
  (60 s), the revoke-deadline case is B1, and the `4409` case is B3. So no suspended device commits after its lease
  ended in the scenarios run. A suspension that ends lost without any of these was not found.

## Check

Checker id: check-sessions. Ports 19300-19399 (parallel stacks on 19300, 19330, 19360; state directories
`e2e/.chaos/ss`, `ss/c1`, `ss/c2`). Scratch `/private/tmp/claude-501/s/853416228596/scratchpad/chaos/check-sessions/`
(`cif/app-*` broken copies, `cif/bin-*` their builds, `runs/*.log` every run quoted here).

Status: DONE.
- The file passed four full runs on the strengthened test, with no failure between them: `runs/final-1..4.log`,
  5/5 each, 175–180 s. `final-2..4` ran on the final code, the C1 fix included; `final-4` ran on ports 19330 at the
  same time as `final-2/3`.
- The e2e suite on ports 19360: 34 passed, 2 skipped (`runs/e2e-suite.log`).
- `go test -race ./internal/runtime/...` passed. e2e `tsc` is clean.
- Nothing was edited in contracts/. The only product change is C1 (wsclient).
- Processes: every stack was stopped by its harness, and no listener is left on 19300-19399.

Plan (as followed):
1. Read every scenario for its proven point and its invariants; strengthen what passes without exercising its fault.
2. Redo can-it-fail on at least half the scenarios in scratch builds (`LUNAFOLD_E2E_BIN_DIR`), weakest first.
3. Review each fix (B1–B8) for root cause, run its unit test without the fix, run the changed components' suites.
4. Finish with three green runs of the file in a row.

Findings:
- Baseline: the file as delivered passed once (`runs/base-1.log`, 177 s).
- Weakness found: S1a and S1b never asserted that the frozen side's late writes happen. At SIGCONT the device and
  its agent race; when the device's cancel wins, `fake:sleep` returns and the late writes never happen, and the scenario
  passes without the device ever handling them. In the baseline only the first late write happened (`late.md`,
  `m-late.md`); the late edit of `shared.md` (the file the new holder changed) never happened in any run, so that path
  was never exercised.
- Strengthened (e2e/chaos/lib/sessions-faults.ts `thawAgentsFirst`, e2e/chaos/sessions.test.ts):
  - S1a and S1b thaw the agents first and the device only once both late edits are on the frozen side's disk (a
    proven point).
  - Each now asserts exactly one conflict copy of the late new file and one of the late `shared.md` edit (the new
    holder's version stays current), and the device's `lease_lost_edits` warning listing the late new file.
  - S2's context check also compares each record's text, so "the same summary" covers content, not only uuids.
- The strengthened file passed on the current code (`runs/strong-1.log`, 5/5).
- The `lease_lost_edits` check first read the router's status once, right after convergence. That raced with the
  device's status report (`runs/cif-s1b-2.log`), so it now waits for the warning (up to 30 s).

Can-it-fail, redone in scratch builds (`cif/app-A`, `app-B`, `app-C`; nothing in the shared tree was broken):

| Scenario | Break | Result |
|---|---|---|
| S1a | the engine never calls `Syncer.OnLeaseLost` (lost or fenced) | fails: "the fenced laptop's late write landed as a regular file: … s1a/late.md" (`runs/cif-s1a.log`). The late `shared.md` edit still became a copy, through the CAS/apply side. |
| S1b | B1 reverted (`Confirm` skipped before the release flush) | does **not** fail for the right reason. The thawed runner read the buffered `lease.lost` before its release flush committed, so `OnLeaseLost` made the copies anyway. The run failed only on the racy warning check, since fixed (`runs/cif-s1b.log`, `cif-s1b-2.log`). |
| S1c | B3 reverted (`Engine.OnReplaced` a no-op) | fails: "timed out … waiting for runner #1 stopped the session's agent" (`runs/cif-s1c.log`) |
| S2b | conflict branches dropped (`agentstate.Sync.branch` commits nothing) | fails: "the laptop's abandoned compaction is kept in a conflict branch: expected false to be true" (`runs/cif-s2.log`). S2a passed, as expected. |
| S3c | only the agent's write C is never copied: the apply side (`prepare`), the CAS loser (`resolveConflict`, base `any`) and the diff-time unobserved-record path (`diff`) all overwrite instead | fails at S3c: "one new conflict copy: … expected +0 to be 1"; `s3/doc.md` holds the phone's text (`runs/cif-s3c-2.log`) |
| S3e (ii) | the same, for the agent's write F | fails at S3e: "one new conflict copy: … expected +0 to be 1" (`runs/cif-s3e-2.log`) |
| engine unit tests | B1 and B3 reverted (`cif/app-A`) | `TestRevokeReadAfterTheDeadlineCommitsNoSpaceEdits` fails: "the space was flushed as the holder's commits after the router ended the lease"; `TestReplacedLosesEveryLeaseAtOnce` fails: "session … still running" |

- A first S3c/S3e attempt broke only `prepare` and `resolveConflict`. Its helper read the file through
  `os.ReadFile` on the engine's root-relative name, so it never fired. Those runs (`runs/cif-s3c.log`,
  `cif-s3e.log`) are void.
- Three sync paths make this conflict copy. The author's S3 break showed S3a's copy comes from `prepare`. The
  author's checks did not cover S3c and S3e (ii) on their own: S3 is one test, so S3a failed first and the later
  steps never ran.
- B1 is guarded end to end only by chance. Whether a thawed runner reads the revoke's release flush before or after
  `lease.lost` is a race (`hub.connected` sends `lease.lost` to a frozen socket too). B1's guarantee rests on its
  engine unit test.

Fix review:
- B1 is a root fix. The router answers a renew of a `revoking` lease `ok` (`router/src/control/sessions/device.ts`
  `onRenew`), so a normal revoke release still flushes as the holder. When `Confirm` gets no answer (offline), the
  release goes on with `spaceComplete: false` and the touched paths pending. The edits are then committed later as
  ordinary commits, not conflict copies. That is the same as a flush that ran out of budget.
- B2 was incomplete: see "Bug found" below.
- B3 and B5–B8 are root fixes. B6 skips puts that carry `conflictOf`, so a second report of the same loss copies
  nothing. B8's wait ends at `PrepareSession`, which the engine calls on every grant (`engine/handoff.go`,
  `session.go`, `hooks.go`).
- These unit tests fail with their fix reverted in `cif/app-C`:
  - B5 `TestASuspendedLeaseNeitherUploadsNorBranches`: "the holder's own lines went to a conflict branch while
    suspended".
  - B6 `TestSyncLeaseLostTwiceCopiesOnce`: "a conflict copy of a conflict copy".
  - B8 `TestAGrantedSessionWaitsForItsPreparation`: "events sent before the preparation: [retract:…]".
- Not re-run without their fix: B7's test and the router test of B4.
- B4 (router): a machine in `stopped` or `failed` whose runner is still seen on an open welcomed socket goes back to
  `ready`. This was analysed, not run. A half-open socket at the moment a provider stop resolves would flip a stopped
  machine back to `ready` until `offlineAfterMs` passes. It then goes `stopped`, or restarts if a session wants it.
- `go test -race ./internal/runtime/...`: 17 packages ok (`runs/go-runtime.log`).

Bug found and fixed:
- C1. wsclient: a wake cut the `4409` wait short.
  - What happened: B2 drained `wake` only before each connection attempt. `Engine.Wake(true)` (did-wake) calls
    `SetOnline(true)` even while the socket is up, so it left a token during the connection. A `4409` that followed
    then reconnected at once. A wake during the wait cut it too.
  - Fix: the `4409` wait is not wakeable: `Client.sleep(ctx, d, wakeable)`, with `wakeable` false after
    `CloseReplaced` (app/internal/runtime/wsclient/client.go).
  - Test: `wsclient.TestReplacedWaitIgnoresWakes`, which fails without the fix: "a wake from before the 4409 cut its
    wait". The wsclient and node packages pass with `-race`; gofmt and vet are clean.
  - Contract change (stream.md §4.3, row 4409, replacing the author's parenthesis in item 3 above): "wait
    `reconnectMaxMs`, then reconnect; no wake or reconnect request, before the close or during the wait, shortens
    it".

Left over (not fixed):
- The window after `OnLeaseLost`'s scan, noted above, is still open. An agent that keeps writing until it is killed
  (`agentExitWaitMs` + `killGraceMs` after the cancel), or a process it started, writes after the scan. Those writes
  are committed as ordinary commits: new files land as regular files, and edits of existing files are saved only by
  the CAS. No fake agent command writes after a cancel, so this was not provoked.
- No scenario drives a device commit that is in flight at the router when the phone's PUT lands (the CAS-loser path
  end to end). It is covered only at the unit level, and by the S3c/S3e break above.
- Run directories kept by the check can be deleted: `e2e/.chaos/ss/mxs0v2bg3cab`, `mxs163zp9c81`, `mxs1a5b6addf`
  and everything under `e2e/.chaos/ss/c1` and `ss/c2` (the can-it-fail runs).

Files changed by the check (nothing committed):
- e2e/chaos/lib/sessions-faults.ts: `thawAgentsFirst`.
- e2e/chaos/sessions.test.ts: S1a and S1b late-edit proof and assertions, `expectLeaseLostEdit`, S2 text check.

## 0.1.1: Switch to laptop (D-129)

In Auto a session the machine ran now stays on it when the laptop comes back (contracts/modes.md §4.1). In
`e2e/chaos/sessions.test.ts` S1a, S2a and S2b wait for `canSwitchToLaptop` and use Switch to laptop before the prompt
that runs on the laptop; S1b expects the session `running` on the machine after the wake (lease `active`, no revoke)
and uses Switch to laptop now (`when: now`) while the machine is frozen; its handoff to the laptop carries reason
`bring_back`. All five passed in `make chaos` (exit 0, 841 s).
- app/internal/runtime/wsclient/client.go and client_test.go: C1.
- This section.
