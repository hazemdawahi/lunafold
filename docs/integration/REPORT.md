# Lunafold integration: final report

Agent id: final (phase 4, the last). Date: 2026-12-17. Ports 18900-18999. Docker names `lunafold-int-final-*` (all
removed). Scratch: `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/final/` (runner `run_target.py`, logs in
`logs/`). Nothing is committed: the repository has no commits yet.

## Status

Done. `make test` passes on every target (`contracts app router web providers machine setup e2e`). The `e2e` target
ran four times in this phase and passed each time; the opt-in page run passed too. The phase 2 and 3 requests are
applied or recorded below with the reason. The contracts describe the code as it is now (D-87 to D-98), and
`make contracts` passes. The Makefile and `.github/workflows/ci.yml` agree, actionlint reports nothing, and README.md
is checked.

After the first GitHub CI run, its four failing jobs and three issues on the phone page were fixed (next section);
`make test` and `make chaos` pass again on the Mac, and each failing job's command passes in an Ubuntu 24.04 copy of
the runner.

The second CI run failed two jobs: `app (linux)`, on a data race in a sync unit test, and `chaos`, on S1b, a product
race in how a device's warnings reach the router. Both are fixed, and so is a sync bug found while fixing the first
run: a failed upload round was not tried again. See "Second GitHub CI run".

## First GitHub CI run (2026-12-17)

The first push (commit 62d91dc) ran `.github/workflows/ci.yml` on GitHub, run 50180244913. `contracts`, `router`,
`providers`, `setup`, `e2e` and `app (macos)` passed; `app (linux)`, `machine`, `web` and `chaos` failed. Each failure
was reproduced, fixed at its root with a test that fails without the fix, and checked on the Mac and in an Ubuntu
24.04 copy of the runner: user `runner` (uid 1001) with passwordless sudo, dash as `/bin/sh`, Go 1.27.5, Node 22.22.1,
2 CPUs. The copies ran linux/arm64 under Docker Desktop; GitHub's runner is x86_64. No contract changed for the CI
fixes; nothing was retried, slept or given a longer timeout.

1. **`app (linux)`**: `engine.TestReplacedLosesEveryLeaseAtOnce` failed with "turn not cancelled".
   - Cause, a product race: on a lost lease `stopDriving` sends `session/cancel`, stops the agent in the background
     (closing its stdin) and ends the session's context at once. The turn's `acp.Client.PromptNotify` then saw the
     context end and sent `session/cancel` again, and that second cancel reached the agent whenever it ran before
     stdin was closed. agents.md §2.3 says one cancel. With `-race` it failed about 1 run in 100 on the Mac and 1 in
     10 on Linux, also in `TestLeaseLostStopsSession` (the chaos report's one unexplained flake).
   - Fix (`app/internal/runtime/acp/client.go`): the client records each session's prompt once it is written;
     `Cancel` marks it, and `PromptNotify` sends its own cancel only if `Cancel` has not. A cancel sent before the
     prompt was written does not count, so no cancel is lost.
   - Test: `acp.TestAbandonedPromptGetsOneCancel` (without the fix the agent reads two cancels, every run). Both
     lease tests then passed 500 of 500 with `-race` on the Mac and on Linux arm64, and 100 of 100 on emulated amd64.
2. **`machine`**: 7 dash subtests of `deploy/test` failed with `open …/install/machine.env: permission denied`, and the
   temp directory could not be removed.
   - Cause, the test harness: `dockerDash` ran dash in the machine image without `--user`, so install.sh ran as root
     and wrote its 0700 directory and 0600 files root-owned into the bind-mounted temp root, which the test user
     (uid 1001) could neither read nor remove. Docker Desktop shows such files as the Mac user's, which hid it.
     install.sh is fine: every plain `sh` subtest (dash on ubuntu-24.04) passed on CI.
   - Fix (`deploy/test/helpers_test.go`): dash runs as the test's uid:gid, as an owner runs install.sh.
   - Test: `TestEveryShellRunsAsTheTestUser` (without the fix dash prints uid 0 and gid 0).
3. **`web`**: `screenshots.spec.ts` "main screens" (light and dark) on WebKit: `scrollIntoViewIfNeeded`, "Element is
   not attached to the DOM".
   - Cause, a page bug: opening a chat drew an open permission request's card from the session's open requests,
     then, a frame later, replaced it with the same card drawn from the history (the history renders one animation
     frame after the session). On a phone the card under the finger could be replaced and a half-filled form
     mounted again.
   - Fix (`router/web/src/ui/sessions/SessionScreen.tsx`, `state/sessionController.ts` `loadedRequestIds()`): open
     requests whose event is in the loaded history are drawn by the history only, and none is drawn while the newest
     history page loads.
   - Test: `router/web/test/sessionScreen.test.tsx` (2 mounts instead of 1 and 4 instead of 2 without the fix; a
     third test keeps a request older than the loaded page shown). The screenshot test passed 20 of 20 on Linux
     WebKit (3 of 20 failed before).
   - Found in the Linux runs, not on CI: `auth.spec.ts`'s expired-session test (1 in 6 WebKit runs) clicked the Files
     tab while the page was rightly switching to the sign-in screen. It now opens Files by its address and still
     expects the sign-in screen.
4. **`chaos`**: `files.test.ts` failed D6, B4, B5, B6, B7 and B8 (52 passed, 1 skipped); power, network and sessions
   passed.
   - B4, the test harness: `bytesOf` (one SHA-256 per 32 bytes) blocked Node's event loop for about 19 s on the
     runner, longer than `wrangler dev` keeps an idle keep-alive connection (15 s), so the next request went out on a
     connection the router had closed ("other side closed"). Fix: `e2e/chaos/lib/files-world.ts` makes the bytes
     with an AES-256-CTR keystream. Test: `chaos/lib/files-world.test.ts` (B4's two 160 MiB files in under 2 s; 5.45
     s before).
   - B5, and B6's two temp files, a product bug in A1 sync: a laptop starts syncing before the router's welcome.
     When its first scan finished first, `upload()` held the changes back (`errNoWelcome`) and nothing scanned again
     until another local write. Fix (`app/internal/sync/upload.go`, `engine.go`, `welcomeScan`): no rescan while the
     welcome is missing, then one full scan once it comes. Test: `TestSyncCommitsWhatItFoundBeforeTheWelcome` (times
     out without the fix). It failed on the Mac too, with B4 passing.
   - B7 and B8, a cascade: B6 failed with the runner frozen (SIGSTOP), and nothing resumed it. Fix:
     `e2e/chaos/lib/recover.ts` `recoverAfterFailure` runs after each failed chaos test in all four files: it
     resumes stopped processes, heals the fault proxies, resets the provider's faults, and restarts or wakes and
     reconnects the laptop; in `files.test.ts` it then waits for the machine and for all sides to match. Test:
     `chaos/lib/recover.test.ts` (a frozen process stays frozen without it).
   - D6, a test-helper race: `Phone.tree` walked a folder the machine was deleting; files-api.md §7.2 allows that
     404 (the walk is not a snapshot). Fix (`e2e/src/phone.ts`): a folder's 404 is skipped only when its entry shows
     it is gone. Test: `e2e/test/unit/phone-tree.test.ts` (CI's exact error without the fix).

The phone page, before the owner records the demo (D-107; stream.md §8.5, agents.md §3.3): a move showed the cut turn
as "Interrupted [Request interrupted by user]", two markers ("Moved to another runner" above the cut turn's late
records, then "Moved to the cloud machine and continued"), and Lunafold's continuation prompt as the owner's
message. The events already tell these apart, so only the page changed (`router/web/src/state/chatView.ts`
`moveCuts`, `ui/sessions/ChatBlock.tsx`, `styles.css`): the cut turn ends with "Stopped for the move" after its last
record, the `handoff` event is the move's one marker ("Moved to the cloud machine", "Moved to your laptop"), and the
continuation prompt is a closed note, "Lunafold asked the agent to continue", that opens to its text. Tests: 4 cases in
`router/web/test/timeline.test.ts`, `router/web/test/chatBlock.test.tsx` (7 of the new tests fail on the old page), a
Playwright test on the mock router's real move events (`sessions.spec.ts`), and a step in
`e2e/test/demo-page.test.ts`.

Checks after the fixes (2026-12-17):

- Mac: `make test` passed (248 s; "`make test` results" below) and `make chaos` passed (7 files: 62 tests and 1
  expected failure, 896 s). The page run (`LUNAFOLD_E2E_PAGE=1`) passed with its new step and re-recorded
  `docs/integration/demo/demo-loop-phone.webm` (13.0 s). Its frames show the cut turn's tool call, then "Stopped for
  the move" and "Moved to the cloud machine" (no "Interrupted", no second marker), the closed note "▸ Lunafold asked
  the agent to continue", and "Moved to your laptop" once, after the cloud's answer.
- Linux, the Ubuntu 24.04 runner copies above (linux/arm64, 2 CPUs), on a copy of the tree as it will be committed:
  - `app (linux)`: `make app binaries` exit 0 in 124 s (24 packages with `-race`, the linux binaries, the fake
    agent); then both lease tests 300 times each and `TestAbandonedPromptGetsOneCancel` 100 times with `-race`: all
    passed.
  - `machine`: `make machine image` with Docker 28.0.4 inside (containerd image store) exit 0 in 533 s: the image
    tests (`TestOwnMachineInstall` skips on Linux by design, as on CI), `deploy/test` (13 tests, 40 dash subtests,
    `TestLiveInstall` and `TestLiveUpdate`; no temp directory or container left) and the `image` target.
  - `web`: in Playwright's 1.66.0 Ubuntu 24.04 image with Node 22.22.1, as uid 1001: check:xlsx, typecheck, vitest
    16 files and 220 tests, build, then three full `npm run e2e` runs (Chromium and WebKit), each 132 passed and 4
    skipped. Before, the fix agents' 6 full runs in a row and the screenshot test 20 of 20 on WebKit.
  - `chaos`: `files.test.ts` with the two new lib tests, with 2 CPUs and again with 1 CPU: 25 passed, 1 expected
    failure, C4 skipped, both times.
- Not checked: the `machine`, `web` and `chaos` jobs on x86_64 (Docker Desktop here runs arm64; `make app binaries`
  also passed under emulated amd64 while the race was fixed). The next GitHub run is the real check.

## Second GitHub CI run (2026-12-17)

The push of 3d8b059 (the first run's fixes) ran run 50208712256. Two jobs failed, `app (linux)` and `chaos`. Each
cause was found, fixed at its root with a test that fails without the fix, and checked on the Mac and in the Ubuntu
24.04 runner copy (linux/arm64, uid 1001, dash, Go 1.27.5, Node 22.22.1, 2 CPUs). The third fix below closes the sync
gap found while fixing the first run. The only contract change is in config.md §9: A1 is now listed among the users
of `reconnect*`, with a note that its retry of a failed sync round waits that schedule without jitter.

1. **`app (linux)`**: `sync.TestWatcherReportsChanges` failed with `WARNING: DATA RACE`: the watcher's callback
   (`fsnotifyWatcher.loop`, `watch.go:109`) wrote the test's map of reported paths (`localfs_test.go:283`) while the
   test read it without its lock (`:316`).
   - Cause, the test: inotify goes on reporting `f.txt` (its write and close) after the create the test waited for.
     The callback's blocking wake-up send could also hold the watcher's loop and hang `Close`.
   - Fix (`app/internal/sync/localfs_test.go`): the wake-up send no longer blocks; the test closes the watcher first
     (`Close` returns after the last callback; once, through `sync.Once`, also on the failure path), then reads the
     map under the lock. It checks the same things, over every reported path.
   - Proof: before the fix, 2 races in 200 `-race` runs in the Linux copy, with CI's stack (0 in 200 on the Mac,
     FSEvents); after it, 200 of 200 on both.
2. **`chaos`**: S1b failed at its last step, "timed out after 30000 ms waiting for the machine's lease_lost_edits
   warning lists s1b/m-late.md; last seen: []" (60 passed, 1 expected failure, 1 skipped).
   - Cause, a product race in A3, there before the CI fixes too (chaos bug 23; docs/chaos/REPORT.md "Second CI run"
     has the evidence): the machine kicks `device.status` when it learns that its lease is lost, but A1 raises
     `lease_lost_edits` later, so the warning rode on the next status, sent exactly `deviceStatusMinIntervalMs`
     (5000 ms) after the first. The router drops a `device.status` it reads sooner than that after the last one it
     took (`control/ws.ts`; the message has no ack), and it had read the first a few ms late. Nothing sent the
     warning again until the runner's 60 s status tick, after the test's 30 s wait.
   - Fix (`app/internal/runtime/engine/presence.go`, `engine.go`): two statuses are at least 6 s apart
     (`statusGapMargin`), and every `deviceStatusMinIntervalMs` the engine sends one when the socket is ready and the
     warnings differ from those of the last status sent (the chaos report's proposal, within stream.md §5's limit).
   - Tests: `engine/status_test.go`, three tests (the gap; a warning raised after the lease loss; kicks that found no
     ready socket), all three failing without the fix. `runner.TestRunnerSetsUpToolsOnce` waited 5 s for a warning
     that comes with the second status; each run already took 5.15-5.18 s, the fix moves that status to 6 s, and the
     test now waits 10 s.
3. **A failed upload round was not tried again** (A1 sync, chaos bug 22).
   - Cause: a round takes its triggers (the watcher's paths, the due full scan) before it uploads. A failed
     MissingBlobs, PutBlobs or Commit only listed the changes as pending, and the round after the backoff found
     nothing to scan, so they waited for another local write or the hourly rescan. The storage client retries for up
     to 2 minutes with the same key, so it showed after a longer router outage, or after a flush whose caller's
     deadline ran out (the sleep budget): a machine's last edits could sit unsynced while it stops when idle, and a
     laptop's edits from just before sleep could miss the handoff. Also, a commit sent again got a new
     `idempotencyKey` (state.md §4.1 keeps it), and during a backoff the loop woke for a debounce that had passed
     (313 wakes in 400 ms).
   - Fix (`app/internal/sync/engine.go`, `upload.go`, `apply.go`, `syncer.go`, `storage.go`, `review.go`): a round that
     fails in its scan or its upload in a way a later round may get past gives back the triggers it took (`scanRound`):
     the catalog's `retryable` flag except `locked`, a timeout, or a Flush or Rescan whose caller gave up while the
     engine runs on (the runtime's release and sleep budgets end with a cancel, not a deadline). The round after the
     `reconnect*` backoff (1, 2, 4 … 30 s, or `retryAfterMs`) scans again what the failed round scanned (everything
     after a full round, the watcher's and the urgent paths otherwise) and the paths of the changes it left
     uncommitted, and commits what is left: a round that commits in several requests (a new git repository, over
     `commitMaxChanges`) can fail after one went through, which made the new folders it walked known, and a scan of
     its own paths would not go into them again. The failed round's paths come back as the watcher reports them, so
     that round also waits for their debounce, and for that of paths the watcher reported meanwhile, which it takes
     along: an edit in the failed round or made right after a wake waits the
     debounce a reported edit waits (time for a lease-loss notice to come first, state.md §8.2). A Flush or Rescan that
     fails before its scan (in its pull, say) leaves its full scan due. A Flush, Rescan or hourly rescan meanwhile does
     that round's work, and the socket's next `ready` ends the backoff (one of `retryAfterMs` runs on). A commit sent
     again with the same changes keeps its key until the pull reads further (in memory; after a restart, or once the
     pull moved on, CR-39 covers the new key). The give-up error after `maxCommitRounds` is final, so it is not resent
     on every backoff. During a backoff, and while a space is paused, the loop sleeps. A forced pull that fails stays
     forced. `Syncer.Flush` and `Apply` no longer share their result with the engine goroutine (a data race when the
     caller gave up while the call ran on, found with `-race`).
   - A batch the router keeps failing (a 5xx on one commit, a blob store down while the feed works) is retried
     round after round, and each round can wait in the storage client, which sends a failing request again for up
     to 2 minutes. The retry does not hold the engine: a failed upload backs off its retry, not the pulls (a
     `sync.head` or `WaitApplied` during the backoff pulls at once when the failed round's pull worked); a running
     retry round gives way to Flush, Rescan, Apply, a review decision, `OnLeaseLost` and a reconnect, which end it
     and go first (it runs again right after, its backoff unchanged), and to a `WaitApplied` for a seq its pull did
     not read (not for one a waiting remote change holds back, which the acquire asks for every second); a
     `sync.head` ends the storage client's waits between the failed attempts of its upload (an attempt in
     progress, a slow upload, runs on). So the release flush commits the cut turn's paths first within its budget,
     and the acquire's pull does not wait for the retry. A round that is not a retry (no failure before it) still
     runs to its end, as before the fix.
   - Tests: `app/internal/sync/retry_sync_test.go` on a fake clock (`withClock` in `harness_test.go`):
     `TestSyncRetriesAFailedRound` (Commit `unavailable`, 500 and timeout, a MissingBlobs and a PutBlobs network
     error, each as laptop and as machine), `TestSyncRetriesAFailedFlush`, `TestSyncRetriedCommitKeepsItsKey`,
     `TestSyncRetryBacksOff`, `TestSyncRetryGivesWay`, `TestSyncRetryAfterTheWelcome`: without the fix 17 cases time
     out. `TestSyncDoesNotRetryFinalErrors` (`invalid_request`, `forbidden`, `insufficient_storage`, the used-up
     commit rounds) and two cases of `TestSyncRetryGivesWay` pass either way and guard the edges. Taking out the key
     reuse, the backoff wake or the final give-up error alone makes a test fail. After a review of the fix, each
     failing without its part: `TestSyncRetriesAFlushCutOffByItsBudget` (the sleep and release budgets),
     `TestSyncRetriesAFlushThatRanOutWhileScanning`, `TestSyncForgetsTheLostCommitsKeyOnceThePullMovedOn`,
     `TestSyncRetryWaitsForTheWatchersDebounce`, `TestSyncRetriesWhenTheRouterIsBack`,
     `TestSyncRetryScansWhatTheRoundScanned`, `TestSyncPausedSpaceSleeps`, `TestSyncRetriesAFailedForcedPull` and
     `TestSyncApplyCutOffByItsCaller` (the last and the first report the data race under `-race` without its fix).
     After a second review, each failing without its part: `TestSyncRetryRoundGivesWay` (the release flush, a
     reconnect, a lease loss), `TestSyncPullsWhileARetryWaits` (a `sync.head`, `WaitApplied`),
     `TestSyncPullsWhileARetryRoundRuns` (a `sync.head`, `WaitApplied`, a `sync.head` during the retry's pull),
     `TestSyncRetriesAFlushThatFailedBeforeItsScan`, `TestSyncRetryOfALateEditWaitsForTheDebounce` and, in
     `storage_test.go`, `TestStorageRetryRoundStopsWaitingForAPull`. After a third review, each failing without its
     part: `TestSyncRetriesWhatAPartlyCommittedRoundLeft` (over `commitMaxChanges`, a new git repository; its rule
     change case passes either way, as a rule change leaves a full scan due) and
     `TestSyncRetryRoundOutlastsTheAcquiresWaits`.

Checks after the fixes, on this tree:

- Mac: `make app-fmt app-vet app-test` exit 0 (24 packages with `-race`); `make e2e` with
  `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1` exit 0 (10 files passed and 1 skipped, the opt-in page run; 38 tests passed and
  2 skipped); chaos S1b alone 3 times in a row, all passed.
- Linux copy: chaos `sessions.test.ts` 5 times in a row (5 of 5 tests each), then `files.test.ts` (22 passed, C4
  skipped) and `network.test.ts` (12 of 12); `go test -race ./...` in app/ (24 packages ok); the three new engine
  tests and `TestRunnerSetsUpToolsOnce` 20 times each with `-race`.
- Final check, after the third review's fixes: on the Mac `make test` exit 0 (contracts 375 TypeScript tests, app 24
  packages with `-race`, router 362, web 220 and 132 browser tests with 4 skipped, providers 165, machine image and
  deploy tests ok, setup 187, e2e 38 passed and 2 skipped), then `make chaos` exit 0 (7 files: 62 passed, 1 expected
  failure). In the Linux copy (2 CPUs, uid 1001): `go test -race ./...` in app/ (24 packages ok, no data race),
  `sessions.test.ts` 3 times in a row (5 of 5 each), `files.test.ts` (22 passed, C4 skipped) and `network.test.ts`
  (12 of 12).
- Not run: anything on x86_64. The next GitHub run is the real check.

## What works end to end, and how it was tested

- **The demo loop** (`e2e/test/demo-loop.test.ts`): a phone starts a session on the laptop; the laptop sleeps and loses
  its network; the session waits until the phone's Continue moves it to the cloud machine; the phone prompts it there;
  the laptop wakes and the session stays on the cloud machine until the phone's "Switch to laptop" (D-450), then its next
  prompt runs on the laptop. This runs the real `lunafold` daemon and runner, built from `app/` (local processes,
  `LUNAFOLD_PROVIDER=local`). The router runs under `wrangler dev` (local mode, https with a per-run CA), behind the
  harness's local machine provider, with the fake ACP agent (`app/cmd/fake-acp-agent`). Setup also goes through the
  real flow: bootstrap, a passkey (software WebAuthn), an app password and WebDAV. The checks cover:
  - one rendered copy of each prompt, and every viewer prompt's transcript copy carries its `promptId`;
  - no turn runs twice;
  - a clean path: no conflict branch and no warning;
  - the timings. Phase 3 ran it 5 times in a row in each of two batches (5/5, 5/5).
- **WebDAV edit** (`e2e/test/webdav-edit.test.ts`): create, edit and rename files through WebDAV with an app password;
  each change reaches the laptop's space folder and the cloud machine's space root. Phase 3: 5/5 in each of three
  batches.
- **The demo loop on the real web page** (`e2e/test/demo-page.test.ts`, opt-in with `LUNAFOLD_E2E_PAGE=1`; SHOULD).
  Chromium with a phone profile and a virtual authenticator sets up the passkey, starts the session, prompts and
  watches it. It passed 4/4 in phase 3 and again in this phase, after the web fix (16.6 s). This phase's run
  re-recorded the video, `docs/integration/demo/demo-loop-phone.webm`.
- **The machine image with the real runner** (`machine/test`, 20 tests). They cover:
  - the image layout and users, and `/work` and `/Users` owned by root;
  - space roots that cannot be swapped, and mirror mode;
  - materialized files and agent state owned by `luna` (`TestMaterializedFilesBelongToLuna`, fixed in this phase);
  - an own-machine install end to end (`TestOwnMachineInstall`: install.sh, compose, enrollment, first turn).

  The router fixture runs `wrangler dev` through the e2e harness library. `deploy/test` runs install.sh under dash,
  plus `TestLiveInstall`.
- **Linux**: the new ownership tests ran in `golang:1.27.5` (linux/arm64, no network), as root and as uid 1000 with a
  supplementary group, and all passed. Phase 2 ran the 18 runtime test packages as root on Linux.
- **The router through the whole Worker**: `router/test/webdav-real.test.ts` runs the Finder and rclone sequences.
  Phase 2 also ran litmus against `wrangler dev` (basic, copymove, props, locks, http).

## `make test` results (final run)

Run after the first CI run's fixes (2026-12-17, 17:36) with a scratch HOME and `CLAUDE_CONFIG_DIR`, the existing Go,
npm and Playwright caches, and `LUNAFOLD_TEST_IMAGE=lunafold-ci-fn-machine:test`, `LUNAFOLD_TEST_PREFIX=lunafold-ci-fn-`,
`LUNAFOLD_TEST_ROUTER_PORT=18960`, `LUNAFOLD_E2E_PORT_BASE=18900`, `LUNAFOLD_E2E_STATE_DIR=e2e/.chaos/fn`,
`LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`, `LF_MOCK_PORT=18970`.

| Target | Result | Tests |
|---|---|---|
| `contracts` | pass | Go `internal/contract`, `internal/contract/fakes`; contracts/ts 3 files, 375 tests |
| `app` | pass | gofmt; vet for darwin and linux, with and without `lunafold_tray`; `go test -race` on 24 packages; build |
| `router` | pass | 40 files, 362 tests; typecheck |
| `web` | pass | check:xlsx; typecheck; vitest 16 files, 220 tests; build; Playwright 136 tests (132 passed, 4 skipped by design: screenshots run on WebKit only, Web Share Target on Chromium only) |
| `providers` | pass | 7 files, 165 tests; typecheck (DOM and Node configs) |
| `machine` | pass | image build with the real linux runner; `machine/test/imagetest` 20 tests; `deploy/test` 13 test functions, `TestLiveInstall` included |
| `setup` | pass | tsc; 13 files, 187 tests; `dist/cli.js` build |
| `e2e` | pass | 11 files (10 passed, 1 skipped: the opt-in page run), 40 tests (38 passed, 2 skipped) |

The run took 248 s, `make -k test` exit 0. The phase 4 run before the CI fixes took 237 s with the same targets
passing (router 38 files, 359 tests; web vitest 14 files, 208 tests and Playwright 130 passed; deploy/test 12
functions; e2e 34 passed).

## Bugs found and fixed

### This phase

| # | Where | Bug | Fix | Test |
|---|---|---|---|---|
| 1 | A1 `app/internal/sync`, A2 `app/internal/agentstate`, runner (image.md Found 1; MUST, it broke cloud continuation) | On the machine, the root runner materialized space files and agent state as root: the agent (`luna`) could not write into materialized folders, nor read the transcript it should continue | New seam `contract.FileOwner` in `SyncDeps` and `AgentDeps` (`Owner`). A root runner sets it to `luna` (1000:1000). A1's `localFS` gives every directory, file and symlink it creates that owner on the new entry's own descriptor (`fchown`; symlinks: `O_PATH\|O_NOFOLLOW` + `fchownat(AT_EMPTY_PATH)` on Linux, `O_SYMLINK` on macOS) and checks first that the entry is the one it made (a symlink, one link, its own uid). `OpenConfinedDir` creates missing roots through handles with the owner. A2's device writes use it through `ConfinedDir` | `sync/owner_test.go` (4 tests), `agentstate/owner_test.go`, `node/wiring_test.go` `TestOwnerReachesTheComponents`, `runner/owner_test.go`; image `TestMaterializedFilesBelongToLuna`. 9 mutations of the fix, all caught; passes on Linux as root and as uid 1000 |
| 2 | router test `test/sessions.test.ts` (the flaky test router.md and e2e.md left open) | "survives eviction mid-operation" hung until the timeout in about half of the full-suite runs | Root cause: the first test read only the status of five refused upgrades. Those responses come from the Durable Object itself, and an unread body keeps its request open until garbage collection. `evictDurableObject` waits until the object is idle (workerd: at most 30 s, then "it still has active references"). Proven in a scratch copy: holding one unread response blocks the eviction, and reading it lets the eviction finish 6 ms later. Fix: the test reads every body through `fails()`, which also asserts each error code | full suite 25 runs in a row, 0 failures (before: 4 failures in 10 recorded full-suite runs) |
| 3 | web `router/web/src/ui/kit.tsx` `Sheet` (B2) | WebKit Playwright tests that type into a sheet failed at random: "a move to .VSCODE" in 2 of 4 full runs here, and "a new folder inside a protected folder" once. The field kept its old value and Save stayed disabled until the 30 s timeout. On a phone, the same bug moved the focus out of a field being typed in whenever the screen behind re-rendered (each status update does) | The sheet focused itself in an effect, which runs a frame after the sheet shows, and again on every render, because screens pass a new `onClose` each time. Now a layout effect focuses it once as it opens, and Escape calls the latest `onClose` through a ref | `router/web/test/kit.test.tsx` (each of 3 mutations is caught); `files.spec.ts` and `more.spec.ts` on WebKit, 4 repeats: 104 passed |
| 4 | web `router/web/e2e/files.spec.ts` | A test relied on the `.claude/**/memory/**` exception, which the sec-router F1 contract change removed | The test uses the `.git/logs/**` exception | that test, Chromium and WebKit |
| 5 | web `router/web/playwright.config.ts`, `e2e/more.spec.ts`, `e2e/status.spec.ts` | The mock router's port 18510 was hard-coded in the config and in two specs (the mock server already read `LF_MOCK_PORT`) | The config reads `LF_MOCK_PORT`; the specs use `baseURL` | `make web` with `LF_MOCK_PORT=18970` |
| 6 | Makefile, ci.yml (image.md request 2) | `make machine` needs Node with `router/` and `e2e/` installed (the image tests' router fixture) | `machine-image-test` depends on both lockfile sentinels; CI's `machine` job sets up Node; the Makefile comments are corrected | `make machine` |
| 7 | setup (image.md request 3) | `setup/src/request-info.d.ts` declared `RequestInfo` for providers' old fetch typing; its comment was false | Deleted; setup's tsc passes without it | `make setup` |
| 8 | README.md | The image size and its storage cost, the pre-release note, the Status section, the `machine` and `e2e` rows of the development table, the missing `openssl` prerequisite and test ports, and the WebDAV lock limit (per file and day) were out of date | Corrected against the code and contracts | the README check below |

### Phase 3 (e2e, image)

- e2e.md bugs 1–7, each with a test that failed without the fix:
  1. the runner needed a test secrets directory;
  2. a machine registration lowered `stateSync`;
  3. a release did not register the flushed state first;
  4. the last holder re-sent its synced transcript (`stale_epoch` and a conflict branch);
  5. prompt ids were lost after the turn ended;
  6. a later holder's copy without `promptId` replaced the event;
  7. the page showed a continuation prompt twice.
- image.md:
  - the image tests now run the real runner;
  - providers' default fetch no longer names the DOM type `RequestInfo`;
  - the image was measured (1.95 GB uncompressed, 0.66 GB compressed, linux/arm64).

### Phase 2 (wiring the components)

- **app-core**: sec-device F1, F2, F4 and F5 fixed. Also, a directory delete went out while a held guard covered its
  children (`dir_not_empty`, then a full re-download).
- **app-runtime**:
  - `lastSyncAt` was always null;
  - the stub wiring and its build tag are gone;
  - harness needs N1–N7 are in place;
  - `GuardRejectRequest` was added.
- **router**:
  - R1: machine start through the local provider;
  - R2: a WebDAV GET hung the Worker;
  - sec-router F1–F7 fixed, plus the router parts of S-1 and S-2.
- **web**:
  - the setup-link hints named a command that did not exist;
  - the mock router is in step with the contracts;
  - the Retry button follows modes.md §3.3.
- **machine**:
  - S-2 (pinned image put back) and S-3;
  - the image's source build shipped the stub runner;
  - `/work` and `/Users` were writable by the agent.
- **setup**:
  - one Fly client, through providers/;
  - the image before secrets;
  - own machines through install.sh, and their upgrades;
  - the release workflow;
  - `npm-shrinkwrap.json` was not in the package (npm pack leaves it out unless `files` names it);
  - S-1 to S-4.
- **ci**: the Makefile and the CI workflow. CI's `machine` job switches Docker to the containerd image store.

## Security findings and their status

| Finding | Severity | Status | Where, test |
|---|---|---|---|
| device F1: the root runner follows a symlinked space root | critical | fixed | A1 strict roots (`TestMachineDoesNotFollowASymlinkedRoot`, `TestMachineDoesNotWriteThroughASymlinkedParent`); runner `mkdirOwned` refuses symlinks (`TestMirrorParentsStayRoot`); image `/work`, `/Users` root:root 0755 (`TestSpaceRootsCannotBeSwapped`) |
| device F2: agent-state materialization follows symlinks | critical | fixed | `sync.ConfinedDir` (`TestSharedSymlinkCannotEscapeConfigDir`, `TestMachineSkipsSymlinkedAgentDirs`) |
| device F3: case variants skip the laptop's review | high | fixed | folding = space flag or the local filesystem's folding |
| device F4: the git-authority loser applies protected `.git` files | medium | fixed | `TestGitAuthorityLoserStillReviewsProtectedFiles` |
| device F5: the tokenizer escapes only the markers it knows | low | fixed | `TestTokenizeEscapesEveryMarker` |
| device F6: tool setup gets the root runner's environment | low | fixed | `TestSetupToolsOnTheMachine`, `TestNpmInstallCommand` |
| device note: materialized files root-owned | (MUST bug) | fixed in this phase | bug 1 above |
| router F1: `.claude/**/memory/**` un-protects skills and commands | critical | fixed | exception is now `.claude/agent-memory/**` (state.md §10.4, D-91); non-device principals cannot create protected folders through `autoParents` |
| router F2: case variants bypass protected rules | high | fixed | router R6 tests |
| router F3: subtree members of delete, move and copy unchecked | medium | fixed | router R5 tests |
| router F4: downloads served as script or markup | medium | fixed | every text type is served as `text/plain`; html, svg, xml, js and mjs are always attachments; SVG previews are built from the bytes. Deferred, optional: rasterized SVG previews |
| router F5: viewer sockets outlive the web session | medium | fixed | close 4401 on expiry (`integration-expiry.test.ts`) |
| router F6: recovery keeps enrollment and setup codes | medium | fixed | recovery deletes codes and open ceremonies (auth.md §6, D-93) |
| router F7: the WebDAV lock cap resets at UTC midnight | low | fixed | per-day window at acquisition, refresh and first blocked commit (state.md §11.3) |
| supply S-1: a stranger's passkey survives recovery | high | fixed | `DELETE /v1/passkeys` with the recovery admin token; setup review (S5) |
| supply S-2: the image digest is never enforced | medium | fixed | setup puts the pinned image back before secrets; providers send `config.image` with every secrets update; router compares `LUNAFOLD_MACHINE_IMAGE` by digest and raises `machine_image_mismatch` (D-94) |
| supply S-3: own machines never updated | low | fixed | setup upgrades with `--image` only (install.sh) |
| supply S-4: the keyring store does not protect the Wrangler login on macOS | low | mitigated | setup says who can read the login and asks whether to stay signed in (default: sign out of a login it made). The macOS login keychain itself cannot do better |
| supply open item: `/.fly` lockdown | — | done | runner locks `/.fly` (root 0700, fatal as root on Fly; `TestFlyDirIsLocked`). What uid 1000 could reach on real Fly is unverified (open question 26) |
| supply open item: the image ships stub wiring | — | fixed | stub and tag removed (`TestComponentsAreWired`, `TestSourceBuildWiring`) |

Known residual risk, as the contracts say (machine.md §1.2): the agent can read its own credential on the machine.

## Requests and needs from the reports

| Request | Disposition |
|---|---|
| image 1 (Found 1, ownership) | applied: bug 1 |
| image 2 (ci: machine needs Node) | applied: bug 6 |
| image 3 (delete setup's `RequestInfo` shim) | applied: bug 7 |
| image 4 (fixture imports e2e/src) | information only: `run.sh` type-checks the fixture, so an e2e API change shows in `make machine` |
| image 5, machine 1a–1c, 1e, setup 1 and 3, router 2, 4, 5, web 1, app-core contract notes | in the contracts (see "Contracts") |
| machine 1d (source build tag), app-runtime 3 (dead `WIRE_TAG`) | No file carries `lunafold_wire` now, so the contract text is moot. `WIRE_TAG` is left as a harmless no-op, with its comment corrected: removing it means changing the Makefile, `machine/Dockerfile` and `machine/test/run.sh` together, with no change in behaviour |
| machine 5 (`docs/build/C1.md` names `LunafoldProviderConfig`) | not changed: the build records are history; the contracts and `providers/` have the current name |
| router 6 (agent skills path) | already right: agent skills live under `config/skills/**` (state.md §13.2), with no top-level `skills/` |
| router 1 (F1 rule) | applied in phase 3; the contract text is in state.md §10.4 (D-91) |
| app-runtime 1 (`GuardRejectRequest` in schema and TS) | present in `contracts/schema/config.json`, contracts/ts and the conformance test |
| app-runtime 2, app-core (agent home for local runners) | done: `claude.Adapter.AgentHome()`, `node.Config.AgentHome`, the runner passes the profile home under `LUNAFOLD_PROVIDER=local` |
| setup 2 (providers fetch typing) | done in phase 3 (image.md) |
| web 2 (keep the new icon?) | owner decision (below) |
| e2e "Left": router flaky test | fixed: bug 2 |
| e2e "Left": web stop marker above its turn's late records | not fixed: cosmetic and optional (e2e.md "The page run"); no contract rule is broken |
| ci.md: Linux WebKit races in B2's Playwright suite | Partly fixed. The same class of race showed on macOS WebKit in this phase: the sheet took the focus a frame late and again on every re-render (bug 3). That fix should cover the sheet tests ci.md lists ("passkeys rename", "creates an app password once"), but it is unverified on Linux, which needs a Linux WebKit run. Not addressed: `screenshots.spec.ts` "main screens (light)" (`scrollIntoViewIfNeeded` on a detached element) |
| ci.md: setup dev mode, Dockerfile source stage and release.yml without the wire tag | moot: the tag is gone; release.yml builds darwin with `lunafold_tray` (setup M6) |
| decisions-device "Not done": `fakes.Storage` lacks `not_git_authority`, `feed_expired`, protected paths and a fold index | left as is: no current test needs them; the router and the contract's TS fake implement them |
| decisions-router change 5 (fakes check the `autoParents` ancestors) | the TS contract fake does (`files-service.ts` `checkPathRules`). The Go `fakes.Storage` serves device principals only, which have no protected check, so there is nothing to mirror |
| harness.md needs N1–N7, R1, R2 | all done (app-runtime.md, router.md) |

## Contracts

Folded into `contracts/`: decisions-device.md, decisions-machine.md and decisions-router.md (with their "Changes
needed in other contract files"), and every contract-changes section of the phase 2 and 3 reports. Files changed:
architecture.md (§5.3 and §5.4 seams), machine.md, agents.md, modes.md, stream.md, files-api.md, config.md, state.md,
handoff.md, auth.md, DECISIONS.md. Text that was already right was left alone.

New decisions in DECISIONS.md §12 "Integration":

- D-87 seam additions;
- D-88 metadata sessions;
- D-89 unwrapped terminals;
- D-90 retry and space too large;
- D-91 path rules, folding and `agent-memory`;
- D-92 the history cap bounds storage;
- D-93 recovery revokes codes;
- D-94 the pinned image is enforced;
- D-95 machine confinement, `FileOwner` included;
- D-96 prompt identity across holders;
- D-97 build and release;
- D-98 test hooks.

After the first CI run, DECISIONS.md §14: D-107, how the page shows a move (stream.md §8.5 viewer rule; agents.md §3.3
names the tailer's interrupt marker notice, which viewers know by its title). The fixes after either CI run changed
no contract.

`make contracts` passes.

## Makefile, CI, README

- The `test` target and the CI jobs cover the same targets: `contracts`, `app` (`app-linux`, `app-macos`), `router`,
  `web`, `providers`, `machine` (plus `image`), `setup`, `e2e`. The `machine` job now sets up Node with the npm cache
  of `router/` and `e2e/`. actionlint (`rhysd/actionlint`, run in a throwaway container) found 0 errors in ci.yml,
  release.yml and image.yml.
- README.md: every command, flag, path and number was checked against the code, config.md §9, the CLI usage strings,
  `e2e/package.json` and the Makefile, and the stale ones were corrected (bug 8). The readme agent's link and
  subcommand check passes.

## Owner actions (only the owner can do these)

1. Review and commit the tree, then create `github.com/hazemdawahi/lunafold` and push. The workflows, the image name
   `ghcr.io/hazemdawahi/lunafold-machine` and the attestation checks (`--repo hazemdawahi/lunafold`) assume that repo.
2. Watch the next CI run on GitHub. The first one failed `app (linux)`, `machine`, `web` and `chaos`; all four are
   fixed ("First GitHub CI run"), but the Linux checks here ran on arm64 and GitHub's runner is x86_64. The
   `machine` job's switch to the containerd image store worked there (the pinned live reference resolved). The second
   run failed `app (linux)` and `chaos`; both are fixed ("Second GitHub CI run").
3. npm:
   - register or confirm the name `lunafold`;
   - add the trusted publisher (GitHub Actions, `hazemdawahi/lunafold`, workflow `release.yml`, environment `npm`);
   - the publish job runs in the GitHub environment `npm`: set its protection rules (for example, required reviewers)
     if wanted;
   - if npm requires an existing package before a trusted publisher, publish the first version by hand.
4. GHCR: after the first release pushes the image, make `ghcr.io/hazemdawahi/lunafold-machine` public. Fly cannot pull
   private images.
5. Names: the GitHub org and the domain (open question 21).
6. Accounts for the first real deployment: Cloudflare, Fly.io (an org token; without a card on file Fly stops machines
   after 5 minutes), and an own Linux host with Docker. Then run setup to answer decisions-machine.md's open questions:
   - Fly cold start against `machineStartTimeoutMs`;
   - whether Fly pulls the attested index by digest;
   - whether `GET /machines/{id}` echoes `config.image` with its digest (if not, every `hello` raises
     `machine_image_mismatch`);
   - what uid 1000 reaches through `/.fly/api`;
   - which macaroon actions the Worker token needs.
7. No repository secrets are needed: the workflows use `GITHUB_TOKEN` and OIDC only. Setup writes the Worker secrets
   (`LUNAFOLD_BOOTSTRAP_SHA256`, `FLY_API_TOKEN`, S3 keys) at deploy time.
8. Run the real Claude Code (2.1.347 or later; agents may not) to check:
   - the hook matchers `StopFailure`, `Interrupt` and `SessionEnd`;
   - the mode record field names (A2 #4, #11);
   - that a resumed TUI session keeps its history.
9. On a deployed router, run the Free-plan CPU smoke test and mount WebDAV in Finder (B3-V).
10. Record the demo video (README placeholder).

## Owner decisions

- License: Apache-2.0, chosen by the owner. LICENSE is at the repo root and in setup/, and `setup/package.json` has
  `"license": "Apache-2.0"`.
- The first release version (README says `npx lunafold@<version> init`; `setup/package.json` is 0.1.0).
- Brand: adopt the new mark, wordmark and app icon. The web page already uses them; web.md request 2 says how to
  revert.
- Minimum macOS for the darwin binaries (`MACOSX_DEPLOYMENT_TARGET` 13.0 until decided).
- The Fly org token setup mints (`lunafold-setup`, 8760 h): keep it, or have setup revoke it (open question 11).
- Whether setup installs a login item for `lunafold tray`.
- Whether to keep offering Fly's Free plan.
- Token rotation:
  - when the laptop daemon rotates its own device token;
  - whether the laptop CLI rotates machine tokens and writes the Fly secret.
- B2 open questions: iOS "Open in app" through the WebDAV File Provider; image prompts (COULD) in v1; showing the
  admin-token request's purpose.
- PLAN's "never synced: logins and secrets" wording (open question 20).

## Chaos tests

The chaos phase (docs/PLAN.md "Chaos test") came after this report: [docs/chaos/REPORT.md](../chaos/REPORT.md) has
the scenarios, what each proves, the bugs it found and fixed (23, with those from the CI runs), run timings, flakes
and its own gaps. The suite lives in `e2e/chaos/` on the same harness, runs with `make chaos` (not part of
`make test`, about 17 minutes) and has its own CI job (`chaos`). Its contract changes are DECISIONS.md D-99 to D-106.
That job's first run on GitHub failed six tests of `files.test.ts`, its second S1b; the causes and fixes are in
"First GitHub CI run" and "Second GitHub CI run" above and in the chaos report.

## Known gaps and deferred items

- **Not covered end to end**:
  - the page's files, editor, settings and passkey sign-in screens;
  - WebKit and iOS Safari (Playwright covers WebKit against the mock router only);
  - the real Claude Code;
  - Fly and the image inside the E2E loop (the image has its own tests);
  - mirror mode end to end;
  - terminal sessions, permission requests and elicitations across devices;
  - more than one laptop;
  - real sleep and IOKit (test hooks stand in; the chaos suite adds frozen and killed processes, see below).
- **Covered since by the chaos suite** (docs/chaos/REPORT.md): crashes and power loss, frozen processes, involuntary
  lease loss, network drops and half-open links, failed machine starts, revoked and rotated credentials, conflicts,
  mass deletes, big files, two runners for one session, compaction across a handoff. Its open items: a viewer prompt
  shows twice when its holder dies before sending the transcript copy and another device sends it; timer-driven
  expiries (tokens, step-up, machine start timeout) and a machine out of space need test switches the binaries and
  the router do not have.
- **Never run**:
  - CI on GitHub after the second run's fixes, and the release and image workflows;
  - a real deployment (Cloudflare, Fly, own host);
  - the Linux checks on x86_64: the runner copies here are linux/arm64 (the app race was also checked under
    emulated amd64). CI's two runs did run E2E (passed both times) and the chaos suite on ubuntu-24.04.
- CI `web` job: the Linux WebKit races are fixed (bug 3, then the screenshot and expired-session tests after the first
  CI run); `npm run e2e` passed every full run on Linux since (ci.md "Notes for the final step").
- Page, after D-107: the continuation's answer can show below the next prompt, because a turn's transcript records
  often reach the router after the next `turn.started` (the fix belongs in the runtime: send a turn's records before
  its `turn.ended`). The page cannot tell Lunafold's continuation prompt from the owner's on the terminal wrapper's
  restart (`lunafold claude`) or the engine's re-runs (CR-3, agent restart), and a wrapped terminal turn cut by a
  move still reads "Interrupted"; that needs a marker from app/. If the old holder's final flush misses the cut
  turn's records, the next holder sends them after the `handoff` event and that interrupt marker shows as the
  owner's.
- `device.status` has no ack: one the router reads more than 1 s late makes it drop the next, and a warning that one
  carried waits for the next warning change or the 60 s status tick (docs/chaos/REPORT.md, residual windows).
- `deploy/test`'s dash variants run as the test's uid:gid, which assumes container uids are host uids (not rootless
  Docker or userns-remap; nothing here uses them).
- Test doubles: `fakes.Storage` does not model `not_git_authority`, `feed_expired`, protected paths or a fold index.
- Deferred hardening: rasterized SVG previews (router F4; neither the contract nor the finding needs them).
- `deploy/test`'s `TestLiveInstall` needs Docker's containerd image store; with the classic store it is skipped, with
  a note.

## How to run everything locally

Prerequisites:

- Go 1.27.5 and Node.js 22.19 or later (CI uses 22.22.1);
- `openssl`;
- Docker; Docker Desktop's containerd image store for `TestLiveInstall`;
- Playwright's Chromium and WebKit (`make web` installs them).

Targets:

- `make test`: everything. One target at a time: `make contracts`, `make app`, `make router`, `make web`,
  `make providers`, `make machine`, `make setup`, `make e2e`.
- `make chaos`: the chaos suite (not in `make test`; docs/chaos/REPORT.md "How to run").
- `make binaries`: lunafold for darwin (cgo, tray) and linux, plus the fake agent.
- `make image VERSION=<v>`: the machine image `IMAGE` (default `lunafold-machine:dev`). Use it instead of a manual
  `docker buildx build`: it rebuilds the binaries in `machine/dist/`.
- `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1 make e2e`: E2E fails instead of skipping when the binaries miss a test hook (CI
  sets it).
- The page run: `make web-build`, then `cd e2e && LUNAFOLD_E2E_PAGE=1 npx vitest run test/demo-page.test.ts`. It
  rewrites `docs/integration/demo/demo-loop-phone.webm`.
- One scenario: `cd e2e && LUNAFOLD_E2E_REQUIRE_SCENARIOS=1 npx vitest run test/demo-loop.test.ts`.
  `LUNAFOLD_E2E_KEEP=1` keeps a passing run's directory under `e2e/.state/`.

Ports and names, all on 127.0.0.1, for running beside other work:

| Variable | Default | Used by |
|---|---|---|
| `LF_MOCK_PORT` | 18510 | the web page tests' mock router |
| `LUNAFOLD_E2E_PORT_BASE` | 18900 | E2E, base to base+29; the chaos suite also base+30 to base+32 (fault proxies) and base+50, base+51 (the proxy's unit test) |
| `LUNAFOLD_TEST_ROUTER_PORT` | 18960 | the image tests' router and its inspector (the next port) |
| `LUNAFOLD_TEST_IMAGE` | `lunafold-machine:test` | Docker name of the image the machine and deploy tests build |
| `LUNAFOLD_TEST_PREFIX` | `lunafold-test-` | Docker name prefix of their containers |

The tests use temporary HOME directories, a test secret store and a test CA; they never start the real `claude`.
`make web` rewrites `router/web/screenshots/*.png` (the WebKit screenshot test saves them).

## Files changed in this phase

- app:
  - `app/internal/contract/deps.go`, `seams.go` (comment);
  - `app/internal/sync/localfs.go`, `localfs_linux.go`, `localfs_darwin.go`, `confined.go`, `root.go`, `owner_test.go`
    (new), `harness_test.go`;
  - `app/internal/agentstate/devfs.go`, `rig_test.go`, `owner_test.go` (new);
  - `app/internal/runtime/node/node.go`, `wiring_test.go`;
  - `app/internal/runtime/runner/runner.go`, `owner_test.go` (new).
- router:
  - `router/test/sessions.test.ts`;
  - `router/web/src/ui/kit.tsx`, `router/web/test/kit.test.tsx` (new);
  - `router/web/playwright.config.ts`, `router/web/e2e/more.spec.ts`, `status.spec.ts`, `files.spec.ts`;
  - `router/web/screenshots/*.png` (rewritten by every `make web`).
- setup: `setup/src/request-info.d.ts` (deleted).
- `docs/integration/demo/demo-loop-phone.webm` (re-recorded by the page run).
- `Makefile`, `.github/workflows/ci.yml`, `README.md`.
- contracts: architecture.md, machine.md, agents.md, modes.md, stream.md, files-api.md, config.md, state.md,
  handoff.md, auth.md, DECISIONS.md.
- This report.

After the first CI run:

- app: `app/internal/runtime/acp/client.go`, `client_test.go`; `app/internal/sync/engine.go`, `upload.go`,
  `syncer_test.go`.
- deploy: `deploy/test/helpers_test.go`, `install_test.go`.
- web: `router/web/src/state/chatView.ts`, `sessionController.ts`, `src/styles.css`,
  `src/ui/sessions/ChatBlock.tsx`, `SessionScreen.tsx`; `router/web/test/chatBlock.test.tsx` and
  `sessionScreen.test.tsx` (new), `timeline.test.ts`, `helpers/events.ts`; `router/web/e2e/auth.spec.ts`,
  `sessions.spec.ts`, `mock/sessions.ts`.
- e2e: `e2e/chaos/files.test.ts`, `power.test.ts`, `sessions.test.ts`, `lib/files-world.ts`, `lib/network-stack.ts`;
  `e2e/chaos/lib/recover.ts`, `recover.test.ts`, `files-world.test.ts` (new); `e2e/src/phone.ts`;
  `e2e/test/demo-page.test.ts`; `e2e/test/unit/phone-tree.test.ts` (new).
- contracts: stream.md, agents.md, DECISIONS.md.
- docs: this report, ci.md, e2e.md, `docs/integration/demo/demo-loop-phone.webm` (re-recorded), docs/chaos/REPORT.md.

After the second CI run:

- app: `app/internal/sync/engine.go`, `upload.go`, `apply.go`, `syncer.go`, `storage.go`, `review.go`,
  `harness_test.go`, `localfs_test.go`, `storage_test.go`, `retry_sync_test.go` (new);
  `app/internal/runtime/engine/engine.go`, `presence.go`, `status_test.go` (new);
  `app/internal/runtime/runner/setup_test.go`.
- contracts: config.md §9 lists A1 among the users of `reconnect*` (its request retries, files-api.md §1, with full
  jitter; its retry of a failed sync round, without).
- docs: this report, docs/chaos/REPORT.md.
