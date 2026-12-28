# Lunafold chaos tests: final report

Agent id: final. Date: 2026-12-17. Ports 18900-19399. Scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/final/` (runner `run_target.py`, logs in `logs/`). Nothing is
committed.

Status: DONE. `make test` passes on every target; `make chaos` passed twice in a row (59 of 59 tests, 950 s and
1005 s). After the first GitHub CI run, whose `chaos` job failed six tests of `files.test.ts` (see "First CI run"),
`make chaos` passed again on the Mac (7 files, 62 tests and 1 expected failure, 896 s). The second CI run's `chaos`
job failed S1b alone: the router dropped the `device.status` that carried the thawed machine's `lease_lost_edits`
(bug 23, see "Second CI run"). After its fix and bug 22's (a failed upload round is tried again), `sessions.test.ts`
passed 5 times in a row in an Ubuntu 24.04 copy of the runner, `files.test.ts` and `network.test.ts` once each there,
and S1b 3 times in a row on the Mac.

The chaos work ran in four areas, each by a chaos agent and then an independent checker: power
([chaos-power.md](chaos-power.md)), network ([chaos-network.md](chaos-network.md)), files
([chaos-files.md](chaos-files.md)) and sessions ([chaos-sessions.md](chaos-sessions.md)). Those reports keep the
detail (every run, every can-it-fail break and the failure it caused); this one is the summary for the owner.

## Plan (status kept current)

1. Wire the suite in: Makefile target `chaos`, a `chaos` job in `.github/workflows/ci.yml`, README.md's development
   section. Status: done (actionlint: 0 errors in ci.yml, release.yml, image.yml).
2. Fold the four reports' "Contract changes" into contracts/ (DECISIONS.md D-99 to D-106); `make contracts` green.
   Status: done; `make contracts` passes.
3. `make test` green on every target; `make chaos` green two runs in a row; fix failures at their root, with tests.
   Status: done. `make test` passed before and after the chaos runs (245.7 s, then 240.1 s: contracts 375, router
   362, web 208 and Playwright 130 with 4 skipped, providers 165, setup 187 tests, every Go package with `-race`, the
   image and deploy tests, E2E 34 passed and 2 skipped). The second `make chaos` run failed in P6 on a test-helper race
   (see "Flakes"); after its fix `make chaos` passed twice in a row (chaos4, chaos5).
4. This report, plus a "Chaos tests" section and the known gaps in docs/integration/REPORT.md. Status: done.

## How every scenario works

Each scenario runs on the real binaries (the `lunafold` daemon and runner built from `app/`, the router under
`wrangler dev`, the local machine provider, the fake ACP agent), through the E2E harness in `e2e/src`. It:

1. waits for a **proven point**: an observable sign that the operation is in flight (a turn started and not ended, an
   upload with chunks stored and no entry committed, a temp file growing with the target absent, a lease `revoking`
   with its turn still running);
2. injects the fault: the test hooks (`/v1/test/power` sleep and wake, `/v1/test/network`), SIGSTOP/SIGCONT or
   SIGKILL of a process group (found by PID, never by name) and a restart on the same HOME, a second runner process
   for the machine, the TCP fault proxy `e2e/chaos/lib/proxy.ts` (drop, reset, half-open, stall, slow, refuse), or the
   local provider refusing or crashing starts;
3. asserts from the router's, daemon's or runner's state, events or logs that the fault landed at that point;
4. after recovery checks the invariants: every acknowledged or agent-made write survives (final tree, conflict copy
   or history; sha256 on the laptop, the machine and the router, never a partial file); the phone's transcript has
   every turn once and in order; one device per epoch and no event of an epoch accepted after its `lease_lost`; files
   and agent state converge; conflict copies, conflict branches, guards and warnings appear exactly where the
   contracts put them.

Each scenario's mechanism was also broken once on purpose (in a scratch copy of `app/` or the router, never the
shared tree) and the scenario seen failing for the right reason, except the few listed under "Not covered"; the area
reports give each break and its failure message.

## The chaos list of docs/PLAN.md, scenario by scenario

### Agent 1: the laptop closes mid-task, mid-sync, mid-handoff; the owner's picks (`e2e/chaos/power.test.ts`)

| # | Fault and point | What it proves |
|---|---|---|
| P1 | Clean sleep (power hook) during a turn, then one Continue | the laptop cuts the turn and releases (`turn.ended {handoff}`), the session waits for it, and after the tap the machine continues it; on wake the session stays on the machine until Switch to laptop brings it back (D-450); every file once on three sides, nothing written after the cut |
| P4 | A night: clean sleep mid-turn, the laptop frozen for longer than `leaseTtlMs`, two prompts from the phone, the hub started again from its storage, a maintenance wake | `paused(laptop_away)` all night, the machine is never granted; in the morning the laptop continues the cut turn, then runs both prompts, each once and in order |
| P10 | Two phones tap Continue at once while the laptop sleeps; the machine's first start fails, and the laptop wakes before it is up | one tap moves the session, the other finds it there; one handoff; the laptop takes nothing back; the machine continues the cut turn, then runs the waiting prompt, each once |
| P2 | Laptop frozen (SIGSTOP of daemon and agent) mid-turn past `leaseTtlMs`, one Continue, then SIGCONT | lease expiry, `turn.ended {lease_lost}`, the session waits, and after the tap the machine continues; the woken laptop stops, by its own fence or the buffered `lease.lost`, whichever it reads first, and never finishes the turn; its late edits become conflict copies (state.md §8.2) with `lease_lost_edits`, never current files; the session stays on the machine until Switch to laptop |
| P3 | SIGKILL mid-turn, restart on the same HOME before the lease expires | the new instance's `hello` ends the old lease at once (asserted before its `expiresAt`), the laptop gets it back with a continuation, the local transcript tail is committed (A3) |
| P5 | SIGKILL mid-turn, restart after `wsCloseGraceMs` | `paused(laptop_away)` while dead; the restarted laptop ends its old lease and continues; the cut turn's prompt shows once |
| P6 | Mid-sync upload: many files and a big one; SIGKILL once some of the big file's chunks are stored | the kill lands with the big file partly stored and nothing committed; the router never lists a partial file (absent or complete at every poll); the restart finishes the upload; equal hashes on three sides |
| P7 | Mid-sync download: the phone uploads a big file and many small ones; SIGKILL while the laptop downloads | no partial file at the final path at any poll; the stale temp file is removed; the restarted laptop catches up without a new commit |
| P8a | Mid-handoff: SIGKILL during the release flush of a cut turn, once some chunks of a big file are stored and the laptop still holds the lease | the next holder starts from what was committed, the restarted laptop finishes the upload; nothing partial or lost |
| P8b | The machine's runner SIGKILLed mid-turn while the session stays on it after the wake (D-450) | lease expiry; the crash moves nothing: the machine starts again and continues the session there, then Switch to laptop brings it back; the killed runner's unsynced transcript tail is no part of the session |
| P9 | Picks of the other device during a running turn, right before the laptop sleeps, and rapidly, from the phone and the CLI | a pick `now` cuts and continues the turn on the picked side; the session ends on the last pick's side; a pick of the laptop stands while it sleeps, until Continue; the ticks at each cut equal the converged ticks (no second runner kept writing) |

### Agent 2: network drops, stream reconnects, expired tokens, machine fails to start (`e2e/chaos/network.test.ts`)

| # | Fault and point | What it proves |
|---|---|---|
| N1 | Laptop network off 5 s (test hook) mid-turn | only delay: same lease and epoch, no handoff, no machine start, events buffered and sent once |
| N2 | Laptop network off longer than `leaseTtlMs` mid-turn; one Continue while its lease still stands | self-fence before the router's expiry; the machine continues once the lease has run out; the cut turn's last write never happens anywhere; back online the laptop holds no lease of that epoch; the session stays on the machine until Switch to laptop, then the next prompt runs on the laptop |
| N3 | RST on the laptop's links while the router's acks are held | the laptop re-sends the unacked events and the router dedupes them (stream.md §8.5): no event stored twice |
| N4 | The laptop's links go half-open (no FIN, no RST) mid-turn | the daemon notices by `ackTimeoutMs` or the `offlineAfterMs` watchdog and reconnects before the self-fence; same lease; the agent-state loop is not stuck on a dead HTTP connection (bug B1) |
| N5 | The phone's viewer socket reset, stalled 5 s, half-open; a prompt POST whose answer is cut | the viewer re-subscribes from its last contiguous seq (no gap, no duplicate); the stalled socket carries on; the retried prompt (same `idempotencyKey`) is one prompt and one turn |
| N6 | RST on the machine's links mid-turn | an event the machine made after the reset arrives through a new link; same lease; no handoff |
| N7 | The laptop's link breaks mid-upload (24 MB) and mid-download (12 MB) | no partial version on the router, no partial file on the laptop (polled every 100 ms), equal hashes |
| N8 | The runner crashes while booting; then the provider refuses every start | retry after `machineStartRetryDelaysMs`, the prompt runs once; after the last retry `failed`, `paused(machine_start_failed)` with the reason on the phone; the owner's retry runs the prompt once |
| N9 | App password deleted mid-PUT (holding a LOCK); web logout mid-stream; device token rotated while connected; admin token rotated | the PUT is whole or absent, then `401`; the viewer is closed `4401` and resumes from its cursor after signing in; the old device token works until the new one is used; the old admin token is refused at once |
| N10a | RST on the machine's links while its lease is `revoking` for Switch to laptop when the reply ends | the reply ends once on the machine under its epoch; the session moves at its end (`bring_back`, not continued), not by the idle release |
| N10b | RST on the machine's links right after Switch to laptop now | the reply is cut once; one `bring_back` handoff, continued on the laptop; the cut reply's last write never happens |

Expired tokens: the router has no test switch for its token and session lifetimes, so N9 drives the same fail-closed
paths (`401`, close `4401`) by revocation and rotation; expiry by time is not run (see "Not covered").

### Agent 3, first half: conflicts, mass deletes, big files (`e2e/chaos/files.test.ts`)

| # | Fault and point | What it proves |
|---|---|---|
| C1 | Text and binary files: laptop offline with an unsynced edit, machine frozen with one, the phone saves over WebDAV and the files API | the first committed version stays at the path, each later writer's version becomes a conflict copy with `conflictOf`; the page's stale save gets `409 conflict`; every version on three sides |
| C2 | Edit against delete, both ways | the edit survives at its path, the delete stays in history |
| C3 | Rename (WebDAV MOVE) against edit, both ways | the moved bytes and the edit both survive |
| C4 | Case-only renames on the case-insensitive laptop while the phone edits the old spelling (macOS only) | at most one entry per fold, nothing lost |
| C5 | A folder against a file at one path, both ways | the later writer's side becomes a conflict copy; every file kept |
| C6 | Two machines commit on one branch while cut off, with real git (`e2e/chaos/git.test.ts`) | both commits stay on a branch that `git branch` lists on both, and a warning names it; ordinary work leaves none (D-400) |
| D0 | The laptop renames a folder of 51 files and back | moves are not deletes (CR-35): no guard, and the moves leave nothing in the delete window (bug 3) |
| D1 | The agent on the laptop deletes 51 files | client guard: held for confirmation, the turn ends normally, reject restores all 51 |
| D2 | The laptop deletes 50 (at the threshold) | applied without a guard; history restores them |
| D3 | One more delete inside `massDeleteWindowMs` | held by the window sum; confirm applies it |
| D4 | The web page deletes 51, then 50 | `409 mass_delete_guard` (`server_threshold`), confirm with step-up applies; 50 applied |
| D5 | WebDAV deletes a folder of 51; then 50 single files | `403`, held, reject keeps them; 50 single DELETEs `204` |
| D6 | The agent on the machine deletes 51, then 50 | held and rejected (restored); 50 applied and restored from history |
| B1 | Sizes at the chunk caps (0, 1 MiB ±1, 4 MiB ±1, 8 MiB+1) from the laptop and over WebDAV | same bytes and contentId (state.md §2.3) on every side |
| B2 | `webdavPutMaxBytes`: at the cap, one byte over (declared and chunked) | stored at the cap; `413` and nothing stored over it |
| B3 | A file of `maxFileBytes` + 1 (sparse) | skipped with `invalid_name {rule: maxFileBytes}`, nothing uploaded |
| B4 | A 200 MiB file rewritten while it uploads (daemon frozen mid-upload) | the router never holds a mix: every version's chunks read back match; history is exactly the new version when the old one could not have finished |
| B5 | Daemon SIGKILLed mid-upload (chunks stored, nothing committed), restarted | the file lands once, whole |
| B6 | Runner SIGKILLed mid-download (temp file growing), machine started again | no partial file at the path; the restarted machine catches up without a new commit (bug 2) |
| B7 | A WebDAV PUT body cut mid-stream (first chunk stored), then sent again | nothing from the cut PUT; the retry lands on both devices |
| B8 | 1,100 small files and 10 × 1 MiB at once (over the batch and commit caps) | all committed and materialized on the machine |

### Agent 3, second half: two sides running one session; compaction across a handoff; phone edits against the agent (`e2e/chaos/sessions.test.ts`)

| # | Fault and point | What it proves |
|---|---|---|
| S1a | The laptop frozen mid-turn past its lease while the machine continues after one Continue and edits a shared file; thawed agents first, then the daemon | the woken laptop stops; its late new file and its late edit of the shared file are each one conflict copy, the machine's version stays current, `lease_lost_edits` lists them; one device per epoch; after Switch to laptop the next laptop turn reads the machine's version |
| S1b | The machine frozen mid-turn while the session stays on it after the wake; owner "Switch to laptop" now; thawed after the laptop took over | the revoke deadline ends the lease, the laptop continues; the thawed runner's late writes land only as conflict copies |
| S1c | A second runner process with the same machine identity while the first runs a turn | the newest connection wins (`4409`, `duplicate_instance`); the new runner continues; the old process stops at once, waits `reconnectMaxMs`, never gets a write accepted, and later serves the next turn |
| S1d | The machine cut off from the router while its agent works on; owner "Switch to laptop" now (`e2e/chaos/one-machine.test.ts`) | the laptop is granted the session only after the machine's last write (D-401) |
| S1e | A copy of the machine's data starts while the first one runs a reply (same file) | the first keeps the reply and its lease; the copy joins as `<name> 2` and starts no agent (D-403) |
| S1f | The laptop removed from the deployment while it is cut off and its agent works on, and the machine picked (same file) | the machine is granted the session only after the laptop's last write (D-401) |
| S4 | A new session whose laptop closes while its agent starts (same file) | the request waits for the laptop, not `failed`, and runs there once it is open; one that the owner starts on the machine meanwhile runs there (D-405, D-453) |
| S5 | A running session moves to the machine (the lid, then one Continue) and back; each time the network of the one that gets it fails for a second right after the grant (same file) | the grant that its next `hello` names counts as acked, so the reply goes on there at once, not when the lease has run out (D-404) |
| T2 | The laptop offline past its leases in a terminal's reply and two from the phone, a person's edits after all three, one Continue for the terminal's session and one of the others (`e2e/chaos/terminal.test.ts`) | each late file of the two is one conflict copy that `lease_lost_edits` names; the person's edits, new files and deletes are ordinary (D-407, D-408); in the session that waited for the laptop the late file is ordinary too (D-450) |
| T4 | The laptop offline for 3 s and for 70 s while a question of its terminal is open, with an Allow from the phone in the first cut (`e2e/chaos/terminal.test.ts`) | after the short cut the command runs once and the question has one end; in the long one the hook decides nothing at the self-fence, so the terminal asks alone, a late Allow is refused, and once the network is back the session says by itself that its terminal asks (D-685) |
| S2a | Compact on the laptop, sleep with a prompt queued, resume on the machine; compact there, Switch to laptop | the resumed agent's context (`fake:context`) equals the other side's: boundary, summary, every record after it, nothing before, same text |
| S2b | A compaction cut by sleep (boundary without summary) | the release commits only the prefix before the boundary (CR-8); the machine continues from it; the laptop's abandoned compaction is gone, with no conflict branch and no warning (D-409) |
| S2c | The agent killed in the middle of a compaction; the same computer starts the next one | the next agent has the whole conversation from before it (D-409) |
| S3a | The agent writes `doc.md` on the laptop while its upload is held; the phone PUTs over WebDAV | the phone's PUT commits; the agent's version becomes a conflict copy; the agent's next turn reads the phone's text |
| S3b | The phone PUTs with a stale implied base just after the agent's write committed | `201` with the phone's conflict copy; the agent's version stays |
| S3c | The phone LOCKs `doc.md`, the agent writes it, the phone saves with the lock and UNLOCKs | the laptop's commit waits (`423`), then loses the CAS: conflict copy |
| S3d | GET, the agent's write commits, PUT `If-Match` the old etag | `412`, no copy, nothing overwritten |
| S3e | The page's editor saves with a stale `base {etag}`, and while the agent's write is held | `409 conflict` with the current version to merge; the held write becomes a conflict copy |

### Fix, rerun, keep tests in CI, plus a security review

- Fixes: the 23 product bugs below, each at its root with a unit or component test that fails without it.
- Rerun: see "Runs and timings".
- CI: `make chaos` and the `chaos` job in `.github/workflows/ci.yml` (see "How to run").
- Security review: see "Security review of the chaos fixes".

## Bugs found and fixed

Twenty-three product bugs, each fixed in the component where it lives, with a unit or component test that fails
without the fix (seen by the agent that fixed it and, for most, again by the checker; the area reports name the
failure messages). None of bugs 1-21 is a retry, a sleep or a longer timeout; bug 22 adds the device's retry of a
failed commit that handoff.md §12 and state.md §4.1 describe, and bug 23 a 1 s margin over the router's
`device.status` gap. Bug 21 came from the first GitHub CI run, bug 23 from the second, and bug 22 was found while
fixing bug 21 (see "First CI run" and "Second CI run").

| # | Component | Bug (found by) | Root cause and fix | Test |
|---|---|---|---|---|
| 1 | router `control/sessions/sessions.ts` | An idle session the machine held never went back to the laptop in Auto (P1, P9) | `evaluate()` returned early for a session needing no runner; it now revokes an active, unrevoked machine lease `now` with `return_to_laptop` once the home laptop is present (handoff.md §5) | `router/test/chaos-power.test.ts` (2) |
| 2 | router `control/machine.ts`, `app.ts` | A runner frozen past `offlineAfterMs`, then heard again on its open socket, stayed `stopped`/`starting` for good; sessions hung in `handoff` (S1b→S1c) | only a `hello` moved the machine back to `ready`, and a thawed runner sends none on the socket it never lost; `tick` now treats the runner seen again on its welcomed socket as a `hello` (`runnerSeen`) | `router/test/chaos-sessions.test.ts` |
| 3 | A3 `runtime/leases` | After SIGKILL the restarted daemon was not the last holder of its own leases; the cut turn's tail went to a conflict branch (P5, P3) | only released epochs were persisted; `leases.json` now keeps the held leases too, loaded as last held | `TestLeasesHeldAtACrashMakeTheNextProcessTheLastHolder` |
| 4 | A3 `runtime/engine` | A laptop back after a crash stayed behind the router until someone committed again (P7) | `welcome.heads` was ignored; `OnWelcome` routes every entry through the `sync.head` path | `TestWelcomeHeadsHintEveryNamespace` |
| 5 | A3 `runtime/events` | After a crash the cut turn's prompt showed twice on the phone (P5) | the delivered prompts that fill `promptId` lived in memory only; the sink keeps them in `<stateDir>/prompts.json` | `TestPromptIDSurvivesARestart` |
| 6 | A3 `runtime/engine`, `leases` | A machine thawed past `revokeDeadlineMs` flushed its late edits as the holder's when it read the revoke (S1b) | the R4 space flush trusted a lease the router had already ended; `Confirm` renews once when the last `ok` is old or the lease suspended, and an unconfirmed lease flushes nothing as the holder's | `TestConfirmRenewsWhenTheLastAckIsOld`, `TestRevokeReadAfterTheDeadlineCommitsNoSpaceEdits` |
| 7 | A3 `runtime/wsclient` | A stale wake token cut the `4409` wait short: a replaced runner came back 31 ms later and took the session back (S1c) | the buffered `wake` token outlived the attempt that served it; `Run` drains it before each attempt | `TestReplacedAfterAManualReconnectStillWaits` |
| 8 | A3 `runtime/wsclient` (checker) | A wake during or just before the `4409` wait still shortened it (S1c check) | `Engine.Wake(true)` calls `SetOnline(true)` while connected; the `4409` wait is now not wakeable | `TestReplacedWaitIgnoresWakes` |
| 9 | A3 `runtime/wsclient`, `node`, `engine`, `leases` | A process closed with `4409` kept driving its sessions and committing edits until its next welcome (S1c) | `4409` was handled like any disconnect (leases suspended); `OnReplaced` → `Engine.OnReplaced` → `leases.Manager.LoseAll()` loses every lease at once | `TestReplacedCallsOnReplaced`, `TestReplacedLosesEveryLeaseAtOnce` |
| 10 | A1 `sync` | A laptop woken from SIGSTOP committed its late edits normally before its overdue fence ran (P2) | after SIGCONT the debounce and the fence timer race; `commitBatch` now asks the lease oracle to fence every overdue lease first (`CheckDeadlines`) and holds paths under a loss not yet handled | `TestCommitWaitsForAnOverdueFence` |
| 11 | A1 `sync` | A download temp file of a killed process stayed in the space for good (P7) | nothing removed `.lunafold-tmp-*` left between write and rename; a scan removes one older than the syncer's start | `TestScanRemovesTempFilesOfAnEarlierProcess` |
| 12 | A1 `sync` | An HTTP call to the router waited forever on a half-open keep-alive connection, holding the agent-state loop (N4) | the client had no bound and the callers' contexts live as long as the daemon; a stall watch abandons an attempt with no progress for `offlineAfterMs` and retries it | `TestStorageAbandonsASilentRequestAndRetries`, `TestStorageAbandonsASilentResponseBody`, `TestStorageKeepsAProgressingResponse` |
| 13 | A1 `sync` (checker) | On HTTP/2 (devices to Cloudflare's edge) bug 12's retry went back onto the same dead connection | a cancelled HTTP/2 request leaves its connection open; the watch now closes the connection it saw in `GotConn` | `TestStorageDropsTheConnectionOfAStalledRequest` |
| 14 | A1 `sync` | A folder deleted while the watcher runs was put back, and the mass-delete guard never tripped (D1-D3, D6) | a partial scan saw the folder's own record but not those below it, so `diff` sent a plain delete (`409 dir_not_empty`, then a full restore); a folder missing from its listed parent now marks its whole recorded subtree seen | `TestSyncFolderDeletesSeenByTheWatcher` |
| 15 | A1 `sync` | A restarted machine did not catch up with commits it missed until another commit landed (B6) | the runner starts its syncer after the first welcome, so the welcome's head hint was dropped; `engine.init` takes the head from the latest welcome | `TestSyncPullsTheWelcomeHeadsAtStart` |
| 16 | A1 `sync` (checker) | After renaming a folder of 51 files and back, 50 deletes were held for confirmation (D0, D2) | `committed` counted a move's deletes into the guard window although `needGuard` left them out; one `guardDeletes` count serves both (the Go fake pairs moves too) | `TestSyncMovesStayOutOfTheDeleteWindow` |
| 17 | A1 `sync` | One lease loss reported twice made a conflict copy of the conflict copy (S1a; also P2) | the second `leaseLost` scan found the first one's copy not yet committed; puts carrying `conflictOf` are skipped | `TestSyncLeaseLostTwiceCopiesOnce` |
| 18 | A2 `agentstate` | A suspended lease made A2 branch the holder's own unuploaded transcript tail, then upload it again (S3) | `Held` and `LastHolder` are both false while suspended; A2 now waits while the oracle reports the session suspended | `TestASuspendedLeaseNeitherUploadsNorBranches` |
| 19 | A2 `agentstate` | A conflict branch made while the socket was down was named `device-<UTC>` (S1c) | the device name came only from the current welcome; A2 keeps the last one | `TestABranchMadeWhileTheSocketIsDownKeepsTheDeviceName` |
| 20 | A2 `agentstate` | After a handoff back, the page showed two prompts twice (S2a, about 1 run in 3) | between the grant and `PrepareSession` A2 drove the session from a stale local copy and retracted the previous holder's last turns; a granted session now waits until it is prepared for that epoch | `TestAGrantedSessionWaitsForItsPreparation` |
| 21 | A1 `sync` | A restarted laptop committed a file it found at start only after another local write (B5 on CI and once on the Mac; B6 then saw two downloads at once) | the syncer starts before the router's welcome; when its first scan finished first, `upload()` parked the changes (`errNoWelcome`) after the scan had taken its triggers, and the welcome wakes no engine. Now no rescan runs while the welcome is missing, and one full scan runs once it comes (`welcomeScan`) | `TestSyncCommitsWhatItFoundBeforeTheWelcome` |
| 22 | A1 `sync` | A failed upload round was not tried again until another local write or the hourly rescan (found while fixing bug 21: a commit answered `unavailable` stayed uncommitted) | a round takes its triggers (the watcher's paths, the due full scan) before it uploads, and a failed MissingBlobs, PutBlobs or Commit only listed the changes as pending, so the round after the backoff had nothing to scan. A failure a later round may get past (the catalog's `retryable` flag except `locked`, a timeout, or a Flush whose caller's budget ended: the runtime's budgets end with a cancel), in the scan or the upload, now gives the round's triggers back: the round after the `reconnect*` backoff scans again what the failed one scanned and the paths of the changes it left uncommitted, once the paths the watcher reported meanwhile passed their debounce; the socket's next `ready` ends the backoff (not `retryAfterMs`); a commit sent again unchanged keeps its `idempotencyKey` (state.md §4.1) until the pull reads further; the give-up error after `maxCommitRounds` is final; during a backoff, and while paused, the loop no longer wakes for nothing (it spun); a failed forced pull stays forced. After a second review: the failed round's paths wait the watcher's debounce again; a Flush or Rescan that fails before its scan leaves its full scan due; a failed upload backs off its retry, not the pulls; a running retry round gives way to Flush, Rescan, Apply, a review decision, a lease loss and a reconnect, and to `WaitApplied` for a seq its pull did not read; a `sync.head` ends the storage client's waits between the failed attempts of a retry's upload. After a third review: a round that fails after one of its commits went through (a new git repository, over `commitMaxChanges`) also gives back the paths of what it left uncommitted, as that commit made the new folders it walked known; the acquire's `WaitApplied`, repeated every second, no longer ends a retry round whose pull read its seq while a waiting remote change holds the applied seq back | `retry_sync_test.go`: `TestSyncRetriesWhatAPartlyCommittedRoundLeft`, `TestSyncRetryRoundOutlastsTheAcquiresWaits`, `TestSyncRetryRoundGivesWay`, `TestSyncPullsWhileARetryWaits`, `TestSyncPullsWhileARetryRoundRuns`, `TestSyncRetriesAFlushThatFailedBeforeItsScan`, `TestSyncRetryOfALateEditWaitsForTheDebounce`, `storage_test.go`: `TestStorageRetryRoundStopsWaitingForAPull`, and `TestSyncRetriesAFailedRound` (5 failures, as laptop and as machine), `TestSyncRetriesAFailedFlush`, `TestSyncRetriedCommitKeepsItsKey`, `TestSyncRetryBacksOff`, `TestSyncRetryGivesWay`, `TestSyncRetryAfterTheWelcome`, `TestSyncRetriesAFlushCutOffByItsBudget`, `TestSyncRetriesAFlushThatRanOutWhileScanning`, `TestSyncForgetsTheLostCommitsKeyOnceThePullMovedOn`, `TestSyncRetryWaitsForTheWatchersDebounce`, `TestSyncRetriesWhenTheRouterIsBack`, `TestSyncRetryScansWhatTheRoundScanned`, `TestSyncPausedSpaceSleeps`, `TestSyncRetriesAFailedForcedPull`, `TestSyncApplyCutOffByItsCaller`; `TestSyncDoesNotRetryFinalErrors` guards the final codes |
| 23 | A3 `runtime/engine` | The thawed machine's `lease_lost_edits` reached the router only with the 60 s status tick, after S1b's 30 s wait (second CI run) | A1 raises the warning after the lease change kicked `device.status`, so it rode on the next one, sent exactly `deviceStatusMinIntervalMs` after the first; the router drops a status it reads sooner than that after the last one it took (`control/ws.ts`), and it had read the first a few ms late. A kick handled before the socket was ready, or a warning raised after the last kick, also waited for the tick. Two statuses are now at least 6 s apart (`statusGapMargin`), and every `deviceStatusMinIntervalMs` the engine sends one when the warnings differ from those last sent | `status_test.go`: `TestDeviceStatusKeepsAMarginOverTheRoutersGap`, `TestDeviceStatusSendsAWarningRaisedAfterTheLeaseLoss`, `TestDeviceStatusSendsAWarningWhoseKicksFoundNoSocket` |

Test-side additions (additive, test-only): fake agent commands `fake:rm`, `fake:read`, `fake:ls`, `fake:context` and a
delay for `fake:compact` (agents.md §6, `app/cmd/fake-acp-agent/inspect_test.go`); harness options
`laptopRouterUrl`, `runnerRouterUrl`, `routerVars` (`e2e/src/stack.ts`), `refuseStart`, `crashNextStarts`
(`e2e/src/provider-server.ts`), `lastFrameAt` (`e2e/src/viewer.ts`), stream bodies in `DavClient.request`
(`e2e/src/webdav.ts`), and `LUNAFOLD_E2E_ROUTER_SRC` (`e2e/src/router.ts`: run a scratch copy of the router, for
can-it-fail checks). No production default and no timer was changed; no test switch was added to the binaries.

## Contract changes (folded)

Folded into contracts/ so they describe the code as it is: stream.md (§4.3 `4409`, §5 `welcome.heads`, §8.3
`acp.update` prompts kept across a restart), state.md (§5.4 stale temp files, §6 head hints, §8.2 losses reported
twice and the fence before a commit, §13.4 branch names), handoff.md (§2.1 R4 confirm before the space flush, §2.2 A3
held leases persisted, the wait until A2-A3), modes.md (§2 Instances `4409`, §4 the auto return of an idle session,
§5.5 the fence before a commit and the suspended agent-state sync, §8 the runner seen again), architecture.md (§5.6
optional `CheckDeadlines` and `Suspended`), files-api.md (§1 stalled device requests), agents.md (§6 fake agent
commands), contracts/README.md (§6.9), and DECISIONS.md §13 (D-99 to D-106). chaos-files proposed none (its fixes
follow state.md §9 and §6 as written). `make contracts` passes.

Proposals not folded: the router matching a `promptId`-less transcript copy to the oldest viewer prompt with the same
text (chaos-power; the code does not do it, see the open items below), and `device.status` on every warning change
(chaos-power). Bug 23's fix now does the latter, within stream.md §5's "at most one per `deviceStatusMinIntervalMs`";
no contract says when a device sends `device.status`, so none changed. The second CI run's fixes changed no contract
rule: bug 22 does what handoff.md §12, state.md §4.1 and files-api.md §1 and §3 already say (config.md §9 now also
names A1 among the users of `reconnect*`, and notes that its retry of a failed round has no jitter).

## Security review of the chaos fixes

The integration phase reviewed the components (docs/integration/security-*.md). This review covers what the chaos
phase changed, read against architecture.md §2 (trust boundaries) and machine.md §1.2 (the agent runs as `luna`, the
runner as root):

- **New state files** (`leases.json` with the held leases, `prompts.json` with delivered prompt texts): written 0600
  through a temp file and rename in the state directory (0700). On the machine that is `/data/state`, root-owned, so
  the agent cannot plant a lease or a prompt id; on the laptop the agent already runs as the owner. `prompts.json`
  holds prompt text the transcript already holds, at most 8 per session (`maxPendingPrompts`, `events/sink.go`).
- **Stale temp removal** (bug 11): `unlinkat` on the directory handle the scan already holds (a symlink is removed,
  never followed), non-directories only, names starting `.lunafold-tmp-` only, last modified before the syncer
  started. A user file with that reserved prefix (never synced, state.md §10.2) would be removed; recorded, not
  changed.
- **Stall watch** (bugs 12, 13): it only cancels and retries the device's own requests and closes the connection it
  saw; retries keep the body and `idempotencyKey`, so a retried commit cannot apply twice. A network attacker who can
  stall a connection could already stall it.
- **Router** (bugs 1, 2): the idle return acts only for the home laptop's own presence (device-token sockets); the
  machine is marked `ready` only from its own welcomed, device-token socket. No new route, no new principal.
- **Fences** (bugs 6, 9, 10, 17, 18, 20): each makes a device commit less, never more; the router's epoch checks
  (`stale_epoch`) are unchanged.
- **Test-only code**: the fake agent's new commands (`fake:read`, `fake:ls`, `fake:rm` refuse paths outside the
  working directory) are in a binary no release ships; `LUNAFOLD_E2E_ROUTER_SRC` and the other harness options exist
  only in `e2e/`. No switch was added to the binaries, so `lunafold version --json` reports the same test hooks.

No finding needs a change.

## Runs and timings

This phase, on this Mac (Apple silicon, macOS 27), with `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1` (logs `logs/<run>.log` in
the scratch directory):

| Run | How | Result | Total | power | network | files | sessions |
|---|---|---|---|---|---|---|---|
| pre1 | `npm run test:chaos`, base 19000, state `e2e/.chaos/fi`, beside a `make test` run for its first 4 minutes | 5 files, 59 tests passed | 999 s | | | | |
| chaos1 | `make chaos`, base 18900, state `e2e/.state` | 5 files, 59 tests passed | 998 s | 314 s | 315 s | 177 s | 189 s |
| chaos2 | `make chaos`, the same | 58 passed, P6 failed (a test helper race, fixed below) | 961 s | | | | |
| p6p8a-final-1 | P6 and P8a alone (`-t "P6\|P8a"`), base 19000, on the final code | 2 passed; 4 and 7 of 16 chunks stored at the kills | 20 s | | | | |
| chaos4 | `make chaos`, base 18900, state `e2e/.state`, on the final code | 5 files, 59 tests passed; P6 and P8a killed at 4 of 16 chunks | 950 s | 282 s | 301 s | 172 s | 191 s |
| chaos5 | `make chaos`, the same, right after chaos4 | 5 files, 59 tests passed; P6 and P8a killed at 4 of 16 chunks | 1005 s | 314 s | 319 s | 178 s | 190 s |
| ci-final | `make chaos` after the first CI run's fixes, base 18900, state `e2e/.chaos/fn`, beside Linux container runs (2 CPUs each) | 7 files (the 5 above plus `lib/files-world.test.ts` and `lib/recover.test.ts`): 62 passed, 1 expected failure (recover.test.ts's `it.fails`) | 896 s | | | | |
| ci2-linux | after the second CI run's fixes, in an Ubuntu 24.04 copy of the runner (linux/arm64, 2 CPUs, uid 1001, dash, Go 1.27.5, Node 22.22.1), each file its own vitest run and state directory | `sessions.test.ts` 5 times in a row, 5 of 5 tests each; then `files.test.ts` 22 passed, C4 skipped (B3 3.7 s); then `network.test.ts` 12 of 12 | | | 300 s | 107 s | 174-186 s |
| ci2-mac | S1b alone (`-t S1b`) 3 times in a row on the Mac, base 19300, beside ci2-linux | 3 passed | | | | | 41-47 s |
| ci2-final | `make chaos` after the third review of bug 22's fix, base 24300, state `e2e/.state/fcc`, beside ci2-final-linux | 7 files: 62 passed, 1 expected failure | 848 s | | | | |
| ci2-final-linux | the same code in the Ubuntu 24.04 copy of the runner (2 CPUs), each file its own vitest run | `sessions.test.ts` 3 times in a row, 5 of 5 tests each; `files.test.ts` 22 passed, C4 skipped; `network.test.ts` 12 of 12 | | | 308 s | 112 s | 180-182 s |
| 0.1.1-1, 0.1.1-2 | `make chaos` with the 0.1.1 Switch to laptop changes (D-129), base 21630 | 62 passed, 1 expected failure; P2 failed both times on its tick check (a test fix, see "0.1.1" below) | 838 s, 834 s | | | | |
| 0.1.1-3 | `make chaos` after the P2 fix, the same | 7 files: 63 passed (N10b new), 1 expected failure | 841 s | | | | |

Per-file times run from the end of the previous file (the first includes `tsc` and the vitest start) and include
each file's stack starts; the proxy unit test (`chaos/lib/proxy.test.ts`, 9 tests) takes under a second. Most of the
time is the contracts' own timers, held on purpose: `leaseTtlMs` (P2, P8b, N2, S1a: about 60 s each),
`revokeDeadlineMs` (S1b), `machineStartRetryDelaysMs` (N8: 5 + 15 + 45 s), `offlineAfterMs` and `ackTimeoutMs` (N4,
N5's half-open). The area agents' and checkers' green runs took 285-322 s (power), 301-319 s (network), 178-190 s
(files) and 175-180 s (sessions) per file, each with at least three green runs in a row.

## First CI run

CI's `chaos` job (GitHub ubuntu-24.04, run 50180244913) ran the suite on Linux for the first time: 25 minutes, 52
passed, 6 failed, 1 skipped (C4). power, network and sessions passed; `files.test.ts` failed D6, B4, B5, B6, B7 and
B8. Causes and fixes (docs/integration/REPORT.md "First GitHub CI run" has the other jobs):

- **B4, a stale keep-alive connection (harness).** Making B4's two 160 MiB files (one SHA-256 per 32 bytes) blocked
  Node's event loop for about 19 s on the runner. `wrangler dev` closes an idle keep-alive connection 15 s after a
  response, and undici's own 4 s idle timer cannot fire while the loop is blocked, so B4's next request went out on a
  closed connection: "fetch failed", "other side closed" (reproduced in a Linux container with a 16 s busy wait).
  `bytesOf` (`e2e/chaos/lib/files-world.ts`) now uses an AES-256-CTR keystream, 2 × 160 MiB in about 0.15 s;
  `chaos/lib/files-world.test.ts` holds it under 2 s (5.45 s before). The devices need nothing: Go's HTTP client sees
  a closed idle connection and retries replayable requests.
- **B5, and B6's two temp files: bug 21** (A1 sync), not B4's fallout: B4's leftover upload had finished before B5
  timed out, and B5 also failed on the Mac with B4 passing. B6's two temp files were b5's and b6's downloads running
  at once.
- **B7 and B8, a cascade (harness).** B6 failed after freezing the runner (SIGSTOP), and nothing resumed it. New
  `e2e/chaos/lib/recover.ts` `recoverAfterFailure`, registered in every chaos file (`files.test.ts`,
  `power.test.ts`, `sessions.test.ts`, and `lib/network-stack.ts` for `network.test.ts`): after a failed test it
  sends SIGCONT to every process group of the run, heals the fault proxies, resets the provider's `refuseStart` and
  `crashNextStarts`, starts the laptop daemon again if it died or else turns its network on and wakes it, and waits
  for it to connect; `files.test.ts` then waits for the machine and for all sides to match. `chaos/lib/recover.test.ts`
  proves it: an `it.fails` test freezes a process and throws, and the next test finds it running.
- **D6, a walk race (harness).** `Phone.tree` listed a folder the machine was deleting (`fake:rm m/b`) and got 404,
  which files-api.md §7.2 allows (the walk is not a snapshot). It now skips a folder's 404 only when GET entry
  (§7.3) shows the folder is gone (`e2e/src/phone.ts`; `e2e/test/unit/phone-tree.test.ts`).

Runs after the fixes: the fix agent's `files.test.ts` 3 times in a row on the Mac, and in an Ubuntu 24.04 container
(user `runner`, uid 1001, dash, Node 22.22.1, Go 1.27.5) with 2 CPUs and with 1 CPU; its power, network, sessions and
proxy files on the Mac (36 passed). Then `make chaos` on the Mac (ci-final in "Runs and timings"), and
`files.test.ts` with the two new lib tests in an Ubuntu 24.04 copy of the runner (linux/arm64), with 2 CPUs and again
with 1 CPU: each time 25 passed, 1 expected failure, C4 skipped; `files.test.ts` took 159 s and 165 s (B4 8.1 s and
9.4 s, B5 5.4 s and 6.8 s, B6 25.1 s and 25.7 s).

## Second CI run

CI's `chaos` job on 3d8b059 (run 50208712256, with the first run's fixes): 978 s, 60 passed, 1 failed, 1 expected
failure, 1 skipped (C4). Only S1b failed, at its last step: "timed out after 30000 ms waiting for the machine's
lease_lost_edits warning lists s1b/m-late.md; last seen: []". The steps before it passed and the conflict copies were
in the router; S1c's tree print a minute later listed the warning, so it was on the machine and reached the router
more than 30 s late. S1b passed in the first CI run and passes on the Mac.

- **Cause: bug 23 (A3), not a regression.** The same drop happened on 62d91dc, before the CI fixes (once in 12 Linux
  runs of S1b), and bug 21's `welcomeScan` plays no part: the machine knows its identity from its first welcome on,
  and no machine round waited for a welcome in the instrumented runs. The thawed machine kicks `device.status` as
  soon as it learns that its lease is gone, but A1 raises `lease_lost_edits` only after the sync round the welcome
  started, so the warning rides on the next status, which the device sent exactly 5000 ms after the first. The router
  drops a `device.status` it reads less than 5000 ms after the last one it took (`router/src/control/ws.ts`; the
  message has no ack), and it can read the first a few ms late. Nothing sent the warning again until the runner's
  60 s status tick. Seen directly in an instrumented copy with 4 busy processes on the container's 2 CPUs: the first
  status went out at +0.758 s, A1 raised the warning at +0.858 s, the next status went out at +5.760 s and the router
  logged it as `sinceLast=4998 … DROPPED`; the warning came with the tick at +22.1 s. In 61 instrumented S1b runs the
  router dropped it twice, and in 10 more the second status got through with 1-9 ms to spare. When S1b runs alone,
  the runner's tick falls about 22 s after the thaw, inside the 30 s wait; in the whole file, as on CI, it can fall
  anywhere.
- **Fix** (`app/internal/runtime/engine/presence.go`, `engine.go`): two statuses are at least 6 s apart
  (`statusGapMargin`, 1 s over `deviceStatusMinIntervalMs`), and every `deviceStatusMinIntervalMs` the status loop
  sends one when the socket is ready and the warnings differ from those of the last status sent. That also covers a
  warning raised after the last kick, and kicks handled before the socket was ready (`OnWelcome` runs first).
- **Tests** (`app/internal/runtime/engine/status_test.go`, fake clock): without the fix the next status goes out 5 s
  after the last one, and the warning does not reach the router within 7 s of fake time, neither after a lease loss
  nor after kicks that found no ready socket. `runner.TestRunnerSetsUpToolsOnce` waited 5 s for a warning that comes
  with the second status; each run already took 5.15-5.18 s without the fix, and the fix moves that status to 6 s,
  so the test now waits 10 s.
- **Side effect**: B3 waits up to 90 s for the laptop's `invalid_name` warning, which used to come with the 60 s tick
  (B3 took 53.6-58.3 s in the earlier Linux container runs and 56.5 s on CI); it now takes 3.7 s.
- **Also after the second run**: bug 22, and a data race in the unit test `TestWatcherReportsChanges` that failed the
  `app (linux)` job (docs/integration/REPORT.md "Second GitHub CI run"). Bug 22 changes what S1b's thawed runner does
  after a request that failed: after the backoff it scans again what the failed round scanned and what it left
  uncommitted, but not before the failed round's paths (reported again when it failed) and those the watcher
  reported meanwhile passed the watcher's debounce, so the agent's late edits keep at least the 2 s they had before
  for `lease.lost` or the welcome to come first (the first version of the fix retried the failed round's own paths
  after the 1 s backoff alone). A lease loss
  now ends a running retry round and goes before it; otherwise the lease-loss path is unchanged: a commit held for a
  loss not yet handled is not a failure to retry, and every retried commit still asks the lease oracle first
  (`CheckDeadlines`).

Runs after the fixes (ci2-linux and ci2-mac in "Runs and timings"): in the Ubuntu 24.04 copy of the runner,
`sessions.test.ts` passed 5 times in a row; S1b's last step took 392-397 ms in three runs (the first status carried
the warning) and 6180 and 6187 ms in two (the second did, 6 s later, and the router took it). Then `files.test.ts`
and `network.test.ts` passed. On the Mac S1b passed 3 times in a row (534, 6133 and 461 ms). After the third review
of bug 22's fix (ci2-final and ci2-final-linux): `make chaos` passed on the Mac (S1b's last step 560 ms), and in the
Linux copy `sessions.test.ts` passed 3 times in a row (S1b's last step 5975, 5154 and 5988 ms), then
`files.test.ts` and `network.test.ts`.

## Flakes

After the first CI run: none in the runs above; the second CI run's S1b failure was a product race (bug 23, "Second CI
run"). Before the first CI run, one in the final phase, in the test, fixed:

- **chaos2, P6** failed at its proven point with `ENOENT ... router/state/v3/r2/lunafold-dev/blobs/.<id>.tmp`. The
  helper that counted the router's stored blobs (`r2ObjectCount`, power-world.ts) walked the local R2 directory while
  miniflare wrote a blob to a temp file and renamed it, so `stat` found the temp file gone. That count was also a weak
  proof (chaos-power check: any three blobs, small files included, met it), and P8a used it the same way. Fix
  (`e2e/chaos/power.test.ts`): P6 and P8a wait until some of the 16 chunks of the big file itself are stored, through
  the router's own `POST /v1/blobs/missing` with the laptop's token (a device's query asks the bucket), and assert
  after the kill that not all of them are stored and nothing is committed; each logs the count at its kill. Made to
  kill only once every chunk was stored, P6 failed with `the kill landed before every chunk of the big file was stored:
  expected 16 to be less than 16`. `r2ObjectCount` is gone. P6 and P8a passed in every run since (p6p8a-final-1,
  chaos4, chaos5), killed at 4 to 7 of 16 chunks.

No other failure in this phase's runs: chaos4 and chaos5 passed 59 of 59 in a row.

In the area runs, every intermittent failure had a cause that was fixed:

- product races, fixed: S2a showed two prompts twice in about 1 run in 3 (bug 20); P2 once made a conflict copy of a
  conflict copy (bug 17);
- test races, fixed: P2 listed a folder while the woken laptop renamed a file in it (`localUnder` reads it again);
  S1a/S1b read the `lease_lost_edits` warning once instead of waiting for the device's status report; N1 read the
  daemon log before the tailer's records came; N3's held acks raced its own check (restructured);
- one failure outside the chaos files, unexplained then: `engine.TestLeaseLostStopsSession` ("turn not cancelled")
  failed once in a full parallel `go test -race ./...` during the sessions work (chaos-sessions.md "Flakes"). The
  first CI run hit its sibling `TestReplacedLosesEveryLeaseAtOnce`: a lost lease sent the agent two
  `session/cancel`s when the turn's prompt call also cancelled on its context's end. Fixed in `acp.Client` (one
  cancel per prompt, `TestAbandonedPromptGetsOneCancel`); docs/integration/REPORT.md "First GitHub CI run".

Timing variance seen, within the waits: N2's return to the laptop took 5.8-24 s (its wait is 60 s).

## Not covered, and why

Open bugs (found, not fixed; nothing is lost):

- **A viewer prompt shows twice when its holder dies before sending the transcript copy and another device sends it.**
  The next holder did not deliver the prompt, so its copy has `promptId: null` (IM-20) and the phone shows the
  `turn.started` prompt and the copy. Same-device restarts are fixed (bug 5). chaos-power proposed a router rule:
  store a `promptId`-less user message with the `promptId` of the session's oldest viewer prompt whose copy has not
  arrived and whose text is the same. P8b waits for the copy before its kill, so no scenario hits it.
- **A restart on the same device can still show a prompt twice,** when the device died while it sent that copy. The
  sink strikes the prompt from `prompts.json` when it begins to send the copy, not at the router's ack. P3 hits it now
  and then on a computer whose disk is busy.

The two other open bugs listed after the first CI run are fixed: device warnings that reached the phone only with the
60 s status tick (bug 23) and a failed upload round that lost its trigger (bug 22).

Not driven, with the reason:

- **Timer-driven expiries**: token and session lifetimes (`adminTokenTtlMs`, `tokenRotationOverlapMs`, web sessions),
  `stepUpMaxAgeMs`, and a machine never ready or slower than `machineStartTimeoutMs` (about 7 minutes of retries): the
  router has no test switch for its timers. N9 and N8 drive the same fail-closed and pause paths by revocation,
  rotation, crashes and refusals.
- **A machine out of space** (`insufficient_storage`, `paused(space_too_large)`): A1 compares with the real free bytes
  of the volume; it needs a free-space switch under `LUNAFOLD_TEST_HOOKS=1`, which was not added.
- **Lease timers are the production ones** (`leaseTtlMs` 60 s, `revokeDeadlineMs` 30 s): the scenarios hold their
  faults past them, which is most of the suite's time.
- **Fault points not hit**: the release between the state upload and `lease.release` (R5-R6); the machine starting;
  the machine holding a lease before its first turn; a runner frozen (rather than killed) mid-handoff; the laptop
  dropping its network while it releases or acquires, and the machine while it acquires; a mode switch at a proven
  handoff step (P9's rapid switches only overlap handoffs); SIGSTOP in Laptop mode; a clean sleep or a freeze in the
  middle of a sync (P6, P7 use SIGKILL); a download cut on the laptop and an upload cut from the machine; a freeze in
  the middle of the release flush; a device commit in flight at the router when the phone's PUT lands (unit level
  only); three `4409`s in a row ending in a stop (unit level only).
- **Size caps at full size**: `maxFileBytes` at and just under the cap (5 GiB per run), and the Paid
  `webdavPutMaxBytes` (100 MB): B3 tests one byte over with a sparse file, B2 the Free cap set through the documented
  router var.
- **Residual windows, analysed but not provoked**: a freeze between bug 10's fence check and the commit it guards; an
  agent write after `Syncer.OnLeaseLost`'s scan and before the agent exits (committed as an ordinary commit; the storm's
  agent writes after a cancel, and only a storm meets that moment); a `sync.head` that arrives between the first welcome and the runner's
  `Syncer.Start` (dropped until the next commit); a half-open runner socket when a provider stop resolves (bug 2's
  rule keeps the machine `ready` until `offlineAfterMs` passes); a `device.status` the router reads more than 1 s
  late, so that the next one comes less than `deviceStatusMinIntervalMs` after it (bug 23's margin; `device.status`
  has no ack): the router drops the next one, and a warning it carried waits for the next warning change or the 60 s
  tick (the router keeping the newest status and storing it once the gap has passed was not done); bug 22's key
  reuse lives in memory and ends once the pull reads further, so after a restart or a pull a resent commit gets a
  new key (CR-39 covers it); a frozen runner's late space edits still commit at their paths when the loss notice
  comes after the watcher's debounce and before the fence deadline (space files are not epoch-fenced, state.md §8.2;
  bug 22's retry does not widen that window: a retried edit waits the watcher's debounce again from the failure).
- **Can-it-fail not shown** for S1b against bug 6 (with `Confirm` skipped the thawed runner still read `lease.lost`
  before its release flush, so the copies came anyway; bug 6 rests on its engine unit test; S1b did fail before that
  fix), B1, B2 and B8 (their assertions are direct: contentIds, `413`s, the final tree), B5 (no break found that loses
  the upload), S3b and S3d (router-side `conflict_copy` and `If-Match`, not broken), and D0 on its own (its mechanism,
  moves kept out of the delete window, made D2 fail).
- **Elsewhere**: the page's editor UI (S3e makes the same API calls), real sleep and IOKit, the real Claude Code. A
  terminal is played by its hooks and its conversation file (`e2e/chaos/lib/terminal.ts`).
- **Linux**: CI's `chaos` job ran twice on ubuntu-24.04 ("First CI run", "Second CI run"); power passed both times.
  After the second run's fixes, `sessions.test.ts` (5 times in a row), `files.test.ts` and `network.test.ts` passed
  in an Ubuntu 24.04 copy of the runner (linux/arm64, 2 CPUs). C4 needs a case-insensitive laptop filesystem and is
  skipped elsewhere.

Observations recorded by the area agents (no rule broken; owner's call): a recursive WebDAV DELETE of a folder another
principal wrote within `webdavSeenTtlMs` is always held as `recent_other_writer` (folders get no `seen` record), so a
Finder delete of a recently synced folder needs the web page; an offline laptop reports `idle` with no pending upload
while an edit waits; the syncer's logs are discarded in production (`sync.Options.Logger` defaults to a discard
handler), so bugs 14 and 15 left no trace in `daemon.log`; state.md §9 does not say what a guard's `deleteCount` is
(the router gives the window sum for `server_threshold` and the commit's own deletes for the other reasons, while the
Go fake `fakes.Storage` gives the window sum for a client guard too).

## 0.1.1: Switch to laptop (D-129)

In Auto a session the machine ran now stays on it when the laptop comes back; `cloud → auto` moves nothing; the
owner's Switch to laptop (now, or when the reply ends), laptop mode, the owner's machine stop and the machine's idle
exit end the stay; a machine crash does not (contracts/modes.md §4.1). The scenarios that expected the session to come
back by itself now wait for `canSwitchToLaptop` and switch: P1, P2, P9 and P8b (chaos-power.md "0.1.1"), N2, N10a and
the new N10b (chaos-network.md "0.1.1"), S1a, S1b, S2a and S2b (chaos-sessions.md "0.1.1"). P8b now kills the machine
while the session stays on it, and the restarted machine continues it there. P2's tick check was wrong whenever the
laptop's renew fell inside its tick window (state.md §8.2 commits edits written before the last acknowledged renew
normally); it now compares each tick's write time with the router's last accepted renew.

## You pick the machine (D-450 to D-454)

Nothing moves a session by itself any more (contracts/modes.md §1), so a scenario that relied on a move makes it. After a
sleep, a freeze, a power loss or a network loss it waits until the session waits for the laptop and offers the machine
(`paused(laptop_away)`, `continueOn`), then taps Continue (`run-on`): P1, P2, P8b, N2, S1a, S1b, S2a, S2b, S5, T2, T3, M2
and M3. Where one switched the mode it picks the device: P9, N6, N8, N10a, N10b, S1c, D6 and M4. A new session names the
machine in S1d, S1e and S4, and in S1f the owner picks it once the laptop is removed. P4 is a whole night now, P10 is new.
The area reports keep the words of their day: "Auto", "Laptop mode" and "`cloud → auto`" are gone.

S2b also covers a background pass that waited behind the sleep's flush: it would have stored the open compaction that
the flush left out (CR-8) before the release, and the machine would have resumed with an almost empty context. No pass
stores half a compaction (D-409; `TestFlushNeverSplitsACompaction`). N11 now removes its 200 MiB file, which every later
case downloaded at each look.

P4 and P5 found another old one, on a computer whose disk was busy. A prompt that comes while the end of the reply before
it is still on its way to the router starts at once. The older reply's `idle` then took the place of its `running`, and
the phone showed the session at rest until that prompt had ended. `running` now stays
(`app/internal/runtime/engine/session.go`, `TestPromptAtTheEndOfATurnStaysRunning`).

## A cut reply, an old terminal, the last flush, and the storm (D-600 to D-609)

The stand-in agent now speaks after every opening, as the real one does: its list of commands comes about 30 ms after a
session is opened or resumed. Until then it stayed silent, and a check that took "the agent spoke" for "the agent goes
on" passed every test. New are also two programs of an agent that end late (`fake:append`, `fake:work`,
contracts/agents.md §6).

Each case was seen failing on the code from before these repairs:

| File | Cases |
|---|---|
| `cut-reply.test.ts` | R1: the lid cuts a reply while a message waits, and the reply goes on before that message. R2: the same, and the machine dies before it goes on. R3: the laptop dies right after a message, before its conversation was sent: the message is sent again, once |
| `old-terminal.test.ts` | Nine sessions that went on elsewhere while an old terminal of the laptop still knows them. The terminal types, or closes, or its note comes late; a second computer does the same; nobody picks anything. No conversation gets shorter, none goes back and forth, and an untouched terminal changes nothing |
| `last-flush.test.ts` | F1: a program rewrites four files all the time, and the other files still go up. F2: what a program writes while its reply is cut is on the machine, or the next agent is told that it is not. F3: a terminal's session goes to the machine with the last text of its folder |
| `early-session.test.ts` | Y1: a session whose conversation was never stored stays with its laptop instead of starting empty on the machine |

`checkSession` counts what the agent did: a message stands once in the conversation, and its reply starts a second time
only as a `continuation` after a cut (`expectPromptsRanOnce`).

**The storm** (`e2e/stress/storm.test.ts`) lets a seed choose. Four sessions work in one project and move by picks, now
and at the end of the reply, in both directions. A person and a phone write files, some of them the same ones, and a
program rewrites four files all the time. Meanwhile the hub, the laptop and the machine are killed, the two sides freeze
or sleep, and their networks are cut, slow, stalled, half open or reset. Then everything is well again, and this must
hold:

- every byte that anybody wrote is at its path, in a copy or in the file's history;
- the laptop, the machine and the hub have the same files;
- every message ran once, or once more for each time it was sent again (`turn.started` with the source `continuation`);
- never two agents on one session. The agents' work notes every step with its time, outside the workspace;
- every cut reply went on, before the next message;
- no session bounced (at most 8 grants in 20 s), and every session is at rest;
- no agent ran in a mode that allows more than the picked one, also after a kill.

A round that had too little in it proves nothing, so it fails too: 12 messages that ran, 120 steps of the agents and
1 move in a minute are the least, and 1 cut reply in the fixed round.

The checker itself was seen failing: a made-up second run of a message at the same time, in a looser mode, a step that
was never saved and twelve grants in twelve seconds each gave their own line. On the code from before these repairs the
seeds 1, 2, 4 and 5 failed (messages gone, cut replies forgotten); after them all four pass. A machine that wakes from a
freeze without its lease may take one more step before it stops its agent, so under a second together is only a note.
What a frozen side had not sent yet becomes conflict copies; the storm counts them and does not fail on them.

The storm found a fault that no fixed case had: an agent went on with its cut reply right after the resume, before the
engine watched for that, and the reply had no beginning at the hub (`TestTheAgentGoesOnBeforeAnybodyLooks`).

It prints its list of faults first, and a failure prints the seed and the command that runs it again. The seed fixes the
faults and the work, not what meets what: a seed that failed once may need a few tries. A fault that a storm finds gets
a fixed case of its own.

## Stop and Start of a server (D-758 to D-761)

`e2e/chaos/server-power.test.ts` runs a server of the owner's own, a stand-in at a stand-in for AWS with a start key
(docs/integration/harness.md). Every case starts from calm, and ends with the card held against the server itself, both
messages answered once, one machine at a time for the session, and the same files everywhere.

- **Twelve cases, one stop and one start each:** the hub, the laptop, the server's runner or the whole network goes away
  in each step of the stop (`reply`, `saving`, `going_off`), then in the start (just asked, booting, back). The stop ends
  in `off`, or says why the server is still on and one more tap does it. A message for a server that is off waits and
  starts nothing. One Start is one start at the provider.
- **The laptop falls asleep with the order in its hand.** Nothing begins late there, and the key stops the server.
  That takes about four and a half minutes, when the laptop could not even say that it sleeps: only then can its order no
  longer arrive (contracts/power.md §10.2).
- **1,500 files on a slow line:** the card counts what is left, and the server goes off with all of them saved.
- **The server loses its power while it saves:** nobody can say what it had left, so the card never says `off`. It says
  that there is no answer and offers Start, and the start brings the rest.
- **The line dies while it saves:** the server stays on and the card says so. Stop works once the line is back.

## A project that stays on one computer (D-1035 to D-1049)

`e2e/chaos/keep-here.test.ts` has two computers and a server. "Keep on this computer only" and "Sync again" are done to
twenty projects, and each time the hub, one of the computers or the server's runner is killed: within 0.4 seconds of
"Keep", which is through that fast, or within four seconds of "Sync again", while files come and go. It stays away for
longer than a click waits for its end. A seed picks the moment, and who syncs the project again; a run prints it.
Whatever the moment, this must hold:

- the click ends by itself, or a second one ends it, and it changes no file on any disk;
- what is written then on the three machines gets to no hub: its words are in no request, no table, no blob and no log;
- after "Sync again" the three have the same files, with every edit, and no conflict copy of a file that one side changed;
- after "Sync again" on the other computer the folder of the first one is as it was, and still private.

One thing depends on the moment. A file that was deleted in the kept folder is there again when the hub or that computer
died in "Sync again": nobody knows any more that this very click opened the folder, so the file is no delete (D-1041).

## How to run

```sh
make chaos                       # npm ci when needed, the web page build, then npm run test:chaos in e2e/
cd e2e && npm run test:chaos     # the same without the Makefile
cd e2e && npx vitest run --config vitest.chaos.config.ts chaos/power.test.ts    # one file
cd e2e && npx vitest run --config vitest.chaos.config.ts chaos/network.test.ts -t "setup: the phone|N3:"  # one scenario
cd e2e && LUNAFOLD_STORM_SEED=7 npm run test:chaos -- stress/storm.test.ts      # the storm with another seed
```

- Files run one after another (`fileParallelism: false`); each starts its own stacks.
- Ports: `LUNAFOLD_E2E_PORT_BASE` (default 18900): a stack uses base to base+29, the fault proxies base+30 to base+32,
  the proxy's unit test base+50 and base+51. Two runs at once need bases at least 52 apart and separate
  `LUNAFOLD_E2E_STATE_DIR`s.
- `LUNAFOLD_E2E_STATE_DIR` (default `e2e/.state`): run directories (failed runs are kept for their logs, the newest
  five in all), and binaries built from the current source. Keep it short: the daemon's socket path must fit 103 bytes
  on macOS.
- The storm: `LUNAFOLD_STORM_SEED` (default: the fixed seed of `make chaos`), `LUNAFOLD_STORM_ROUNDS` (default 1) and
  `LUNAFOLD_STORM_ROUND_S`, the seconds of work and faults in a round (default 60; a round takes two to three minutes
  with its rest and its checks).
- `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1` (CI sets it): fail instead of skip when the binaries miss a test hook;
  `LUNAFOLD_E2E_KEEP=1` keeps passing runs; `LUNAFOLD_E2E_BIN_DIR` runs prebuilt binaries and `LUNAFOLD_E2E_ROUTER_SRC`
  a copy of the router (both for can-it-fail checks).
- Needs what `make e2e` needs (Go, Node, `openssl`); no Docker, no account, no real `claude`.
