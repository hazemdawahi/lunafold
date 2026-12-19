# Chaos: power (laptop closes mid-task, mid-sync, mid-handoff; mode switches)

Agent id: chaos-power. Ports 19000-19099 (stack base 19000). State directory `e2e/.chaos/pw`. Scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/chaos-power/`. Test file `e2e/chaos/power.test.ts`, helpers
`e2e/chaos/lib/power-faults.ts` (SIGSTOP/SIGCONT/SIGKILL by process group) and `e2e/chaos/lib/power-world.ts`
(session, tick-turn, tree and transcript checks).

Status: DONE. Ten scenarios pass; six bugs fixed (router 1, app 5) with tests; one open gap (prompt copy across
devices, "Not covered").

## How to run

```sh
cd e2e && LUNAFOLD_E2E_PORT_BASE=19000 LUNAFOLD_E2E_STATE_DIR=$PWD/.chaos/pw LUNAFOLD_E2E_REQUIRE_SCENARIOS=1 \
  npx vitest run --config vitest.chaos.config.ts chaos/power.test.ts
```

## Faults and how they are injected

- Clean sleep: `POST /v1/test/power {will_sleep}` then `{did_wake}` (A3 test hook), plus `/v1/test/network`.
- Frozen laptop (lid closed without a will-sleep): SIGSTOP to the daemon's process group **and** the ACP agent's
  process group (the daemon starts the agent with `Setpgid`, so freezing the daemon alone would leave the agent
  running, which a closed lid never does); SIGCONT to both at once.
- Power loss or crash: SIGKILL to both groups, then `lunafold daemon` again on the same HOME (same config, secrets,
  state dir).
- Processes are found by PID (the harness's daemon PID and its descendants from `ps`), never by name.

## Scenarios (plan)

Every scenario waits for a proven point (router session `running` with the laptop as holder and the turn's first files
on disk; or daemon `pendingUploads > 0` with the router missing the files), injects the fault, then asserts from the
router's events or the daemon log that the fault landed there.

| # | Fault and point | Expected (contract) | Invariants checked |
|---|---|---|---|
| P1 | Auto; clean sleep (power hook) during a turn that writes a file every 300 ms | laptop releases with a cut turn (`turn.ended {handoff}`), machine continues (`handoff` laptop→cloud `continued: true`); on wake the session stays on the machine (`canSwitchToLaptop`, no revoke) and Switch to laptop brings it back (handoff.md §3, §6; modes.md §4.1, D-129) | written ticks on all 3 sides with the same hashes; no tick after the cut anywhere; transcript once, in order; no conflict copy, branch or warning |
| P2 | Auto; SIGSTOP laptop (daemon + agent) mid-turn, held until the router expired the lease and the machine holds the session; then SIGCONT | lease expiry → `turn.ended {lease_lost}`, continuation `lease_expired`, machine continues (handoff.md §4); the woken laptop self-fences (modes.md §5.5), never finishes the turn; the session stays on the machine until Switch to laptop brings it back (D-129) | no tick written after the freeze is a regular file in the router or on the machine (only conflict copies, state.md §8.2); the laptop's turn never ends `end_turn`; one runner; files converge; transcript seen by the phone: each turn once, in order |
| P3 | Auto; SIGKILL laptop (daemon + agent) mid-turn; restart on the same HOME before the lease expires | the new instance's `hello` ends the old lease with the expiry actions (modes.md §2 Instances, §5.5); the laptop, present in Auto, gets it back (epoch+1) with a continuation; A3 commits the local tail (handoff.md §2.2) | files written before the kill survive; nothing doubled; continuation on the laptop; converge; one runner |
| P4 | Laptop mode; clean sleep mid-turn | `paused(laptop_away)`, machine not started for it (modes.md §3.2, handoff.md §3); on wake the laptop continues | no machine grant; files and transcript intact |
| P5 | Laptop mode; SIGKILL mid-turn, restart after `wsCloseGraceMs` | `paused(laptop_away)` while dead; on restart the new instance ends the old lease and the laptop continues | as P4 |
| P6 | Mid-sync upload: many files + one big file written on the laptop; SIGKILL while daemon `pendingUploads > 0`; restart | uploads resume (state.md §4), nothing partial is committed | router entry of the big file absent or complete (size + hash) at every observation; converge on 3 sides with equal hashes; nothing doubled (no conflict copies) |
| P7 | Mid-sync download: phone PUTs (WebDAV) a big file + many small files; SIGKILL the laptop while it downloads; restart | download resumes; temp files never at the final path | no partial file on the laptop at any observation; converge |
| P8 | Mid-handoff: (a) SIGKILL during the release flush of a cut turn (big touched file in flight); (b) machine runner SIGKILLed mid-turn while the session stays on it after the wake (SIGSTOP of the runner: not done) | (a) lease ends by expiry or new instance, next holder starts from what was committed; (b) socket loss → lease expiry → the machine starts again and continues the session there (a crash does not end the stay, D-129); then Switch to laptop brings it back | nothing lost or partial; one runner; converge |
| P9 | Mode switches during a running turn, while the laptop sleeps, and rapidly, from the phone and the CLI | the session ends in the last mode, on its side (modes.md §9); in Auto the session the machine ran stays there after the wake until Switch to laptop | nothing lost; never two runners; converge |

## Results

All ten scenarios are in `e2e/chaos/power.test.ts`, run in this order on one stack: P1, P4, P9, P6, P7, P3, P5, P8a,
P8b, P2. Each waits for its proven point, asserts there that the fault landed (router lease holder and state, blob
count, temp files, `turn.ended` stop reason), then checks hashes on the laptop, the machine and the router, the
transcript (each turn once, in order, the render map equals the last holder's transcript, no unmatched viewer
prompt), one device per epoch, and conflict copies, branches, guards and warnings only where the contract puts them.

| Run | Code | Result | Time |
|---|---|---|---|
| 1-4 | before fixes | P1, P5, P7, P9, P8b, P2 failed: bugs 1-3, test fixes | |
| 5 | bugs 1-4 fixed | 8/10; P8b (test: revoking state is `handoff`), P2 (bug 5) | 251 s |
| 6 | + bug 5 | 8/10; P8b (test: the killed runner's transcript tail), P2 (test: the prompt quotes the "finished" text) | 283 s |
| 7 | + test fixes | 9/10; P5 (bug 6) | 345 s |
| 8 | + bug 6 | 10/10 | 315 s |
| 9 | same | 8/10; P8b (open gap: the runner died before its tailer sent the tick prompt's copy, so the laptop's copy has no `promptId`), P2 (`lease_lost_edits` not yet on the phone: device warnings travel with the next `device.status`, up to 60 s; and conflict copies of conflict copies, see below) | 352 s |
| 10 | + P8b point, P2 wait, another agent's `leaselost.go` change | 10/10 | 322 s |
| 11 | same | 10/10 | 318 s |
| 12 | same (another agent changed `upload.go` meanwhile) | 10/10 | 292 s |

Runs 10, 11 and 12 are three green runs in a row on the final code (logs `logs/run10.log` … `run12.log` in the
scratch directory).

Test fixes on the way (each a wrong expectation, not a weaker one): P9 rewritten so every switch hits a running turn
(an idle session is not moved, modes.md §9); P8b waits for `revoking` on the machine with its turn not ended (the
state is `handoff` then, §3.1); a runner killed mid-turn keeps an unsynced transcript tail that is no part of the
session (`checkSession(..., { killedMachine: true })`: none of its tail records may appear in the session); P2 looks
for the "finished" text only in assistant records (the prompt itself quotes it); P1 now waits for the machine's
continuation turn (the can-it-fail check showed the `handoff` event alone does not prove it); P3, P4, P5, P8a start
the machine themselves (`machineUp`), as P6 and P7 do, so each runs alone.

## Bugs found and fixed

1. **Router: an idle session the machine holds never went back to the laptop (found by P1, P9).** Component `router`.
   `Sessions.evaluate()` returned early when the session needed no runner, so in Auto a session whose continuation
   ended on the machine stayed `where: cloud` after the laptop woke, against handoff.md §5 ("The return grant is made
   even when the session needs no runner") and modes.md §4. Fix: `router/src/control/sessions/sessions.ts`
   `evaluate()`: for an idle session (no runner needed), an active, unrevoked machine lease in Auto with the home laptop
   present is revoked now with `return_to_laptop`. Test: `router/test/chaos-power.test.ts` (2 tests: the return after
   wake; none in Cloud mode, one after the switch to Auto).
2. **Leases: a restarted daemon was not the last holder of the leases it held when it crashed (found by P5, P3).**
   Component `app/internal/runtime/leases`. The manager persisted only released epochs, so after SIGKILL `LastHolder`
   was false, A3 (handoff.md §2.2) did not commit the strictly-extending local transcript tail: the cut turn's last
   `tool_use` went to a conflict branch `conflicts/sessions/<sid>/…` instead of the transcript. Fix: `manager.go`
   persists `held` (session → epoch) on every change and `load()` counts it as last held; `Rekey` saves. Test:
   `TestLeasesHeldAtACrashMakeTheNextProcessTheLastHolder`.
3. **Engine: `welcome.heads` was ignored (found by P7).** Component `app/internal/runtime/engine`. Commits that land
   while a device is away (crash mid-download, socket down) send it no `sync.head`; the node never compared the
   welcome's heads with its applied seqs, so the restarted laptop stayed at `applied 3` with the router at 34 until
   someone committed again (60 s+ in the run). Fix: `presence.go` `OnWelcome` routes every `welcome.heads` entry
   through the `sync.head` path (`onHead`: agent namespace to the agent state, spaces to the syncer). Test:
   `TestWelcomeHeadsHintEveryNamespace`.
4. **Sync: a download temp file of a killed process stayed forever (found by P7).** Component `app/internal/sync`.
   SIGKILL between writing `.lunafold-tmp-<random>` and the rename left a 13.9 MB partial file in the space
   (ignored, so never synced, but never removed: manual repair). Fix: `scan.go` `dropStaleTemp` removes, during a
   scan, a `.lunafold-tmp-*` file last modified before this syncer was made (`syncer.go` `born`, wall time); this
   process's temps are newer or exist only while a download runs, never during a scan. Test:
   `TestScanRemovesTempFilesOfAnEarlierProcess` (a newer temp is kept, temps never reach the router).
5. **Sync: a laptop woken from SIGSTOP committed its late edits normally before its overdue fence ran (found by
   P2).** Component `app/internal/sync`. After SIGCONT every expired timer fires at once: the syncer's debounce (long
   due) and the lease manager's deadline check race. In run 5 the syncer won: one commit (seq 49, 37 ms after the
   thaw) carried `t001`–`t003` (written before the freeze, after `lastAck`) and `t004` (written by the woken agent
   after the thaw) as regular files, so state.md §8.2 (edits after `lastAck` of a lost lease become conflict copies,
   the new holder's versions stay current) did not hold; had the machine written those paths, the woken laptop would
   have overwritten them. Fix: `upload.go` `commitBatch` asks `leaseLostPending` before each commit
   (`leaselost.go`): it has the lease oracle fence every overdue lease first (`CheckDeadlines`, implemented by
   `leases.Manager`; its watchers run `Syncer.OnLeaseLost` synchronously, which now counts the pending loss per
   session folder, `syncer.go`), and a batch with a path under a folder whose loss is still pending is not sent: the
   round ends (`errLeaseLostPending`, no backoff), the queued loss makes its conflict copies, and the next round
   scans everything again. Test: `TestCommitWaitsForAnOverdueFence` (`fence_sync_test.go`; `withLeases` in the sync
   harness).
6. **Events: after a crash the cut turn's prompt showed twice (found by P5, run 7).** Component
   `app/internal/runtime/events`. The sink fills the `promptId` of a viewer prompt's transcript copy from the prompts
   it delivered (IM-20), but kept them in memory only. Killed before its tailer sent the tick prompt's user record,
   the laptop's next process sent that record (epoch 2, seq 8) with `promptId: null`, so the viewer showed the
   `turn.started` prompt and the copy (`unmatchedViewerPrompts` named `prm_01ma2rpzkad1759cx3jcdyt8y7`). Fix:
   `sink.go` keeps the pending prompts in `<stateDir>/prompts.json` (written on every change, temp file and rename)
   and loads them at start; `node.go` passes `StateDir`. Test: `TestPromptIDSurvivesARestart` (`prompts_test.go`).

## Can-it-fail checks

E2E scenarios: each break is a copy of `app/` under the scratch directory (`mut/m<n>`) with one change, built into
`mut/bin<n>` and run with `LUNAFOLD_E2E_BIN_DIR`, ports 19030+ and state dir `e2e/.chaos/pw/mut` (the repo is never
broken, so other agents' runs are not affected). Logs: `logs/mut<n>-<scenario>.log` in the scratch directory.

| Scenario | Break | Result |
|---|---|---|
| P1 | m7: `continueAfter` drops `sleep` continuations | fails at "P1: the machine continues the session": no continuation turn on the machine in 90 s. (First try passed: P1 only checked the `handoff` event, so the step now waits for the continuation turn.) Before the router fix P1 failed at the return step (`where: cloud`). |
| P4 | m7 | fails at "P4: on wake the laptop continues the cut turn": no continuation turn on the laptop after epoch 1 |
| P9 | m6: the daemon ignores `lease.revoke {mode_change}` | fails at the first switch: the turn ended `lease_lost` (router deadline) instead of `handoff` |
| P6 | m4: no full scan when the space root opens (`engine.go` init and `root.go` ensureRoot) | fails at convergence: the router has nothing under `chaos/p6` after 120 s. (First try changed only `init`, which `ensureRoot` overrides: P6 passed, so the break was redone.) |
| P7 | m2: `OnWelcome` ignores `welcome.heads` | fails at "the restarted laptop converges": `have: 0`, space `idle` for 60 s |
| P7 | m3: `dropStaleTemp` off | fails at "no sync temp file left in the laptop's space" |
| P8b | m8: `continueAfter` drops `lease_expired` continuations | fails at "the lease expires and the laptop continues": no continuation on the laptop |
| P2 | m5: `CheckDeadlines` never fences | fails at "the woken laptop stops": no `lease self-fenced` in the daemon log. Before the sync fix (run 5) it failed at `t.regular == atExpiry.regular` ([1,2,3,4] vs []) |
| P3 | m8 | fails at "the new instance ends the old lease; the laptop continues": no continuation turn on the laptop after epoch 1 |
| P5 | m8 | fails at the laptop's continuation after the restart (none in 90 s). m1 (held leases not loaded) did not fail it in isolation: that kill landed with no unsynced transcript tail; in run 2, before the leases fix, P5 failed with the transcript's writes `[1,2]` vs ticks `[1,2,3]`. Run 7 (bug 6) also failed it for its own reason |
| P8a | m1; m4; m11 (m4 plus no space flush in `releaseBare`) | **not achieved**: P8a passed with each. The big file still reached the router through a path I did not find in the time (not the start scan, not `releaseBare`'s flush); the kill point itself is asserted (lease still the laptop's, big file not committed). Open item |

Unit tests, each run before its fix (or with the fix disabled) and seen failing for the right reason:
`router/test/chaos-power.test.ts` (revoke replaced by `void 0`: both tests time out waiting for `lease.revoke`),
`TestLeasesHeldAtACrashMakeTheNextProcessTheLastHolder` (load loop off: "LastHolder(s1) = 0, false after a crash"),
`TestWelcomeHeadsHintEveryNamespace` ("syncer heads map[] after the welcome"),
`TestScanRemovesTempFilesOfAnEarlierProcess` (".lunafold-tmp-00000000000000aa left by an earlier process is still
there"), `TestCommitWaitsForAnOverdueFence` ("remote entry "proj/late.txt" exists"), `TestPromptIDSurvivesARestart`
(`loadPrompts` off in a scratch copy: "prompt id <nil> after a restart; want prm_1").

## Contract changes

Proposed exact text (for DECISIONS.md from D-99):

- **welcome.heads is a head hint** (stream.md §5 `welcome` row, state.md §6): append to the `welcome` row: "Each
  `heads` entry is handled like a `sync.head` for that namespace: a device pulls a namespace whose head is beyond its
  applied seq (commits made while it was away sent it no `sync.head`)."
- **Held leases survive a crash** (handoff.md §2.2 A3): add: "A device persists the leases it holds (session, epoch)
  on every grant, re-key and release, so a process restarted on the same state directory is the last holder of the
  leases it held when the earlier process died."
- **Stale temp files** (state.md §5.4, after the temp-file rule): add: "A scan removes a `.lunafold-tmp-*` file last
  modified before the device's sync process started: an earlier process left it when it died between writing and
  renaming. Nothing else ever deletes or syncs these names."
- **Overdue fence before a space commit** (modes.md §5.5 Self-fence, and architecture.md's LeaseOracle row): add to
  §5.5: "A device fences every lease whose `fenceAt` passed before it commits space changes; a commit never carries a
  path under the cwd of a lease whose loss `Syncer.OnLeaseLost` has not handled yet (a process stopped past
  `fenceAt` wakes with its uploads due)." LeaseOracle (architecture.md): "`CheckDeadlines()`: fences, before it
  returns, every lease whose fence deadline passed; the Syncer calls it before each commit." (In the code the Syncer
  uses it when the oracle has the method; `leases.Manager` has it.)
- **Delivered prompts survive a crash** (stream.md §8 `acp.update` row, IM-20): after "fills it in from a prompt it
  delivered whose transcript copy it has not sent yet, oldest first" add: "; the device keeps these prompts in its
  state directory, so a process restarted on it still fills them in".
- **Auto return of an idle session** (modes.md §4, the return table): add: "The return is evaluated whether or not the
  session needs a runner: an idle session the machine holds in Auto is revoked now (`return_to_laptop`) once its home
  laptop is present (handoff.md §5)."

## Component suites

- router: `npx vitest run` in `router/`: 40 files, 362 tests pass.
- app: `gofmt -l` clean on the changed packages; `go vet ./...` clean; `go test -race -count=1 ./...` passes.
- e2e: `tsc -p tsconfig.json` passes; `vitest run` (the e2e suite) with `LUNAFOLD_E2E_PORT_BASE=19060`,
  `LUNAFOLD_E2E_STATE_DIR=e2e/.chaos/pw/suite`: 9 files passed, 1 skipped; 34 tests passed, 2 skipped (36.5 s).

Files changed: `router/src/control/sessions/sessions.ts`, `router/test/chaos-power.test.ts` (new);
`app/internal/runtime/leases/manager.go`, `manager_test.go`; `app/internal/runtime/engine/presence.go`,
`presence_test.go`; `app/internal/sync/scan.go`, `syncer.go`, `engine.go`, `leaselost.go`, `upload.go`,
`harness_test.go` (`withLeases`), `temp_sync_test.go` and `fence_sync_test.go` (new);
`app/internal/runtime/events/sink.go`, `prompts_test.go` (new); `app/internal/runtime/node/node.go`;
`e2e/chaos/power.test.ts`, `e2e/chaos/lib/power-faults.ts`, `e2e/chaos/lib/power-world.ts` (new).

## Flakes and timing notes

- Run 9, P2: the committed copies were `t001 (conflict from e2e-laptop …) (conflict from e2e-laptop …).md`: the
  fence and the later `lease.lost` each called `OnLeaseLost`, and with the commit gate (bug 5) the second scan ran
  before the first copies were committed, so it copied the copies. Another agent's change to `leaselost.go` (skip a
  change with `conflictOf`, "a conflict copy not committed yet (an earlier report of this loss) stays one") landed
  during run 9; runs from 10 on include it. Not my fix; noted because bug 5 makes that order certain.
- P2 waits up to 90 s for `lease_lost_edits` on the phone: the laptop sends device warnings only with
  `device.status`, on a lease change or every 60 s (engine `StatusEvery`), so a warning raised after the last kick
  arrives with the tick.
- P8b kills the runner only once the router holds the tick prompt's transcript copy (see "Not covered").
- Scenario times: P2 ~63 s and P8b ~63 s are mostly `leaseTtlMs` (60 s; no test switch shortens it, and adding one
  was not needed); P5 waits ~20 s for `laptop_away`. A full file run is 5-6 minutes.

## Not covered, and why

- **Prompt copy after the holder dies before sending it, across devices (open bug, contract gap).** If the device
  that delivered a viewer prompt dies before its tailer sends the prompt's transcript copy, the next holder (another
  device) sends that copy with `promptId: null` (IM-20: it did not deliver the prompt), and nothing earlier carries the
  id for stream.md §8.5's dedupe, so the phone shows the prompt twice. Seen in run 9 (P8b, seq of the copy in epoch 3).
  Same-device restarts are fixed (bug 6). Proposed fix and contract text (stream.md §8.5, after the null-`promptId`
  rule): "When an `acp.update` user message with a null `promptId` arrives and the session's oldest viewer
  `turn.started` whose copy has not arrived has the same text, the router stores it with that `promptId`." P8b now
  waits for the copy before the kill, so this case is not exercised.
- **Device warnings reach the phone late** (gap): `device.status` goes out on lease changes and every 60 s, not when
  the syncer raises a warning; stream.md §6 only bounds it from below (`deviceStatusMinIntervalMs`). Proposed:
  "A device sends `device.status` when its warnings change, at most one per `deviceStatusMinIntervalMs`."
- **Mid-handoff steps not separately faulted:** after the state upload but before the release (R5–R6), while the
  machine starts, and after the machine holds the lease but before its first turn. P8a covers the laptop dying in the
  release flush (R4) and P8b the runner dying while handing back; the machine side is only killed, never frozen.
- **P8a's can-it-fail check** was not achieved (see above).
- **Unchecked observation:** in an early P2 run the laptop's transcript conflict branch was named
  `conflicts/sessions/<sid>/device-<UTC>/` although the laptop's device name is `e2e-laptop` (state.md §13.4 names it
  `<deviceName>-<UTC>`). Not investigated.
- **Mode switches while a handoff is in flight** are covered only by P9's rapid switches (each switch while the
  previous one may still be handing off), not at a proven handoff step.
- **Lease timers** are the production ones (no switch exists for `leaseTtlMs`); SIGSTOP scenarios hold the fault
  past the 60 s TTL.

## Check

Checker id: check-power. Ports 19000-19099 (stack base 19000; mutants at 19030, 19060). State directory
`e2e/.chaos/pw`. Scratch `/private/tmp/claude-501/s/853416228596/scratchpad/chaos/check-power/` (logs in `logs/`,
mutant copies of `app/` in `mut/`).

Plan (in order; status kept current below):
1. Baseline: one full run of `power.test.ts` on the current code (other agents keep changing it).
2. Read each scenario's proven point and assertions against the invariants; list the weak ones.
3. Redo can-it-fail on at least half the scenarios, weakest first: P8a (not achieved by chaos-power), P6, P9, P8b,
   P2; mutants are copies of `app/` in the scratch directory run with `LUNAFOLD_E2E_BIN_DIR`, never the repo.
4. Read each of the six fixes for root cause versus symptom; run each component's suite.
5. Fix what is found (tests first, then code at the root, with tests), then three green runs in a row.

Status: DONE. Three tests strengthened (P3, P5, P9), one test flake fixed (P2), can-it-fail redone on five scenarios
(P8a achieved), no new product bug; gaps listed under "Still missing".

### What held up

- Proven points: every scenario waits for an observable in-flight state and asserts after the fault that it landed
  there (lease holder and epoch, `turn.ended` stop reason, blob count with the entry absent, temp file present with the
  final file absent). Read for all ten; no scenario injects blind.
- Fixes 2-6 are root fixes: each changes the mechanism (persisted held leases, welcome heads routed as `sync.head`,
  stale temp removal by mtime against the process start, the fence before a commit, persisted delivered prompts), none
  is a retry, sleep or longer timeout. Each unit test fails on a scratch copy with only its fix reverted (seen by me):
  `TestLeasesHeldAtACrashMakeTheNextProcessTheLastHolder` ("LastHolder(s1) = 0, false after a crash"),
  `TestPromptIDSurvivesARestart` ("prompt id <nil> after a restart"), `TestWelcomeHeadsHintEveryNamespace` ("syncer
  heads map[] after the welcome"), `TestScanRemovesTempFilesOfAnEarlierProcess` (".lunafold-tmp-00000000000000aa
  ... still there"), `TestCommitWaitsForAnOverdueFence` ("remote entry "proj/late.txt" exists"). Fix 1 (router
  `evaluate()` idle return) read against handoff.md §5 and modes.md §4: it revokes only an active, unrevoked machine
  lease in Auto with the home laptop present, the case §5 names; its test was not re-run against a revert by me.
- Callers read: `leaseLostPending` runs on the engine goroutine before each commit; `lostPending` is decremented in the
  posted task whatever `leaseLost` returns (the queue is unbounded), so a failed conflict-copy pass cannot block the
  folder forever. `errLeaseLostPending` skips backoff but sets `fullDue`; the next round runs after the queued loss.

### Weak spots found and fixed (tests only; no product bug found beyond chaos-power's six)

1. **P3 and P5 passed without the mechanism they name.** Break r1 (router copy: `onHello` no longer ends another
   instance's leases, run with `LUNAFOLD_E2E_ROUTER_SRC`): both passed, P3 in 60.7 s, because the dead lease simply
   expired at `leaseTtlMs` and the laptop got the session back anyway. Now P3 records the dead lease's `expiresAt`
   right after the kill (P5 right before the restart, asserting the old lease still stands there) and asserts the
   router's `turn.ended {lease_lost}` `ts` is before it. With r1 both fail for the right reason ("lease_lost before the
   old lease's expiresAt: expected 1797539684891 to be less than 1797539684889"; P5 "expected 1797539746077 to be less
   than 1797539746073"); on the real code P3's step takes ~2 s.
2. **P2 flaked in my baseline run** (`ENOENT ... chaos/p2/t002.md` in "the woken laptop stops"): the test listed the
   folder while the woken laptop renamed `t002.md` to its conflict copy (state.md §8.2). An observation race in the
   test, not the product. `localUnder` (power-world.ts) now reads the folder again when a listed file vanished before
   it was read (one consistent listing; bounded at 20 reads).
3. **P9 could not see a second runner.** Its tick checks were gap-free only, and a runner that kept writing after its
   cut writes the next ticks in order, so it passed them. P9 now records each folder's ticks at its cut (`a` on the
   laptop, `b` and `d` on the machine, right after the router has the cut's `turn.ended {handoff}`; `c` on both sides
   once the session settled after the rapid switches) and asserts the converged ticks equal them.

### Can-it-fail, redone (5 of 10 scenarios; mutants are scratch copies, never the repo)

| Scenario | Break | Result |
|---|---|---|
| P3 | r1 (above) | before the fix: passed (wrong reason); after: fails at the `expiresAt` check |
| P5 | r1 | as P3 |
| P8a | a1: a restarted process never runs a full scan (sync `init` sets `noFull` when its store has an applied seq; `step` then skips every full scan, flushes included) | fails at convergence after 120 s: router `t001, t002`, laptop `big.bin, t001, t002`. This is the check chaos-power could not get: its breaks left the full scans of flushes (`kind != stepBackground`: the acquire and turn-end flushes of the restarted laptop), each of which finds `big.bin` again. A first a1 (no full scan in any flush) failed at P8a's proven point instead (the release flush then skipped `big.bin`, the release finished early): not counted. |
| P2 | a2: fix 5 off (`commitBatch` without `leaseLostPending`) | fails: `expected [ 1, 2, 3, 4 ] to deeply equal [ 1 ]` (the woken laptop committed its late ticks as regular files) |
| P9 | a3: R2 neither cancels the turn nor stops the agent (`handoff.go`) | fails at "nothing to resolve": conflict branches `e2e-laptop-…` and `e2e-machine-…` of the session and two `conflict_branch` warnings (the unstopped agents' transcripts diverged). The new tick-at-cut check was not what caught it: under a3 no tick was written after a cut, so that check stands on its construction only. |

Fix 2-6 unit tests (above) were also each seen failing with only their fix reverted, so with chaos-power's own table
every scenario has a recorded failing break; P3, P5 and P8a only since this check.

### Still missing (not covered by any scenario; nothing added for them, the file already runs ~285-320 s)

- Scope 1: SIGSTOP in Laptop mode (P2 is Auto only); clean sleep (P1, P4) and SIGKILL (P3, P5) are covered in both.
- Scope 2: mid-sync under a clean sleep or SIGSTOP: P6 and P7 use SIGKILL only.
- Scope 3: as chaos-power lists: after the state upload before the release (R5-R6), while the machine starts, after
  the machine holds the lease before its first turn, and a frozen runner.
- Scope 4: switches at a proven handoff step (only P9's rapid switches overlap handoffs).
- P6's point proves an upload in flight (blobs in R2, no entry committed), not that `big.bin`'s own blobs were: every
  space file is a blob, so the 3 blobs may be small files.
- Fix 5 leaves a narrow window: a freeze landing after `CheckDeadlines` and before the commit is sent still commits
  edits made after `lastAck` normally (space commits carry no lease epoch for the router to refuse). Not changed.
- chaos-power's open bug (a prompt's transcript copy sent by another device without `promptId`) stays open; P8b
  still waits for the copy before its kill.

### Files changed by this check

`e2e/chaos/power.test.ts` (P3, P5: `expiresAt` proof; P9: ticks at each cut), `e2e/chaos/lib/power-world.ts`
(`LeaseView.expiresAt`; `localUnder` reads the folder again after an ENOENT). No product code; no contract changes.
`npx tsc -p tsconfig.json` in `e2e/` passes.

### Runs

| Run | Code | Result | Time |
|---|---|---|---|
| base1 | chaos-power's tests | 9/10: P2 ENOENT (weak spot 2) | 315 s |
| run1 | + P3/P5 proof, `localUnder` (P9 change not yet in) | 10/10 | 288 s |
| run2 | final (base 19030) | 10/10 | 285 s |
| run3 | final (base 19060, alongside run2) | 10/10 | 316 s |
| run4 | final (base 19000, alone) | 10/10 | 319 s |

Runs 2, 3 and 4 are three green runs of the final code (2 and 3 at the same time on separate stacks).

Logs: `logs/run*.log`, mutant logs `logs/r1*-p3p5.log`, `logs/a1*-p8a.log`, `logs/a2-p2.log`, `logs/a3-p9.log` in the
scratch directory. No process of this check is left running.

## 0.1.1: Switch to laptop (D-129)

In Auto a session the machine ran now stays on it when the laptop wakes (contracts/modes.md §4.1); the owner's Switch
to laptop moves it. Changed in `e2e/chaos/power.test.ts` and `lib/power-world.ts` (`staysOnMachine`, `switchBack`):

- P1, P2 and P9's last wake: the session stays on the machine (`canSwitchToLaptop`, held 3 s with no move and no
  revoke), then Switch to laptop (`when: turn_end`) brings it back.
- P8b rewritten: after the wake the session stays on the busy machine (lease `active`, no revoke), then the runner is
  SIGKILLed mid-turn. A crash does not end the stay: the lease expires (`lease_lost`), the router starts the machine
  again and it continues the session there, with no handoff to the laptop; then Switch to laptop (`bring_back`).
- P2, a test fix: P2 wanted no tick of the fenced laptop to become a regular file unless the router had it at the
  expiry. state.md §8.2 makes conflict copies only of edits written after the last acknowledged renew; earlier edits
  not uploaded at the freeze commit normally. With the new P8b's timing the laptop's renew (every 20 s) fell inside
  P2's tick window, so t001 and t002 became regular files and P2 failed twice in a row on the same assertion. P2 now
  reads the router's last accepted renew of the frozen lease (`expiresAt - leaseTtlMs`, which the laptop's last
  acknowledged renew does not pass) and allows a regular tick only if it was written before it; every later tick must
  be a conflict copy, and none may be lost. Seen in the passing run: ticks written 1.2 s and 2.7 s, the renew at 3.6 s,
  tick 3 at 4.2 s (a conflict copy).

`make chaos` (all seven chaos files, `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`): exit 0, 63 passed and 1 expected fail, 841 s.
