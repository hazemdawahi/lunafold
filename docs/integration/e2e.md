# Integration phase 3: end-to-end (`e2e`)

Agent id: e2e. Paths: the repo except `machine/`, `deploy/`, `providers/`, `.github/workflows/image.yml` (the image
agent's); the runner's container code in `app/internal/runtime` is shared with the image agent. Ports 18900-18959.
Scratch: `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/e2e/` (run logs, mutant copies).

Status (2026-12-17): done. Both MUST scenarios pass on the real binaries with the fake ACP agent, 10 runs in a row
each since the last fix (15 for WebDAV), and `make e2e` is green headless. SHOULD done: the demo loop with the phone on
the real page in Chromium (Pixel 7 profile, virtual authenticator), video `docs/integration/demo/demo-loop-phone.webm`.

The demo loop is about a session that Lunafold starts itself. It runs with `LUNAFOLD_E2E_SESSIONS=on`, and without it
Vitest says so and stops ([harness.md](harness.md), "The positions"). WebDAV runs with `LUNAFOLD_E2E_SESSIONS=awake`.

## Result

| Scenario (contracts/README.md §6.9) | Runs | Result |
|---|---|---|
| Demo loop (`e2e/test/demo-loop.test.ts`) | batch final1 | 4/5: run 5 failed on the transcript check (bugs 5-7) |
| | r7 (after bugs 5-7), final2, final3 | 1/1, 5/5, 5/5 |
| WebDAV edit (`e2e/test/webdav-edit.test.ts`) | final1, final2, final3 | 5/5, 5/5, 5/5 |
| Demo loop on the page (`e2e/test/demo-page.test.ts`, `LUNAFOLD_E2E_PAGE=1`) | page4, page5, page6 (after its own fixes), plus one run with `ignoreHTTPSErrors` instead of the key pin | 4/4: 15.90 s, 16.43 s, 16.18 s; the video is page6's (14.6 s) |
| `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1 make e2e` | after all fixes; again at the end | exit 0: 8 files, 26 tests, 34.89 s; final: 9 files passed and 1 skipped (the page run, opt-in), 34 tests passed and 2 skipped, 35.56 s |

Batches ran `loop.sh <label> 5` (scratch): each scenario 5 times in a row with `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`,
summaries in `<scratch>/final{1,2,3}/summary.txt`, one log per run next to them.

## Bugs found and fixed

Each test below failed on a scratch copy of the component without the fix (mutation check) and passes with it; for
bug 2 that is the first test, and the second guards that a registration still raises `stateSync`.

| # | Component | Symptom in E2E | Root cause | Fix | Test |
|---|---|---|---|---|---|
| 1 | app-runtime `app/cmd/lunafold/testhooks.go` | the runner, started as machine.md §5 says plus the test switches, exited 2 at start | under `LUNAFOLD_TEST_HOOKS=1` every command needed `LUNAFOLD_TEST_SECRETS_DIR` (N1), but the runner reads no secret (its token is `LUNAFOLD_MACHINE_TOKEN`) | `secretFreeCommand` (`runner`) gets the `noSecrets` store: every Get/Set/Delete fails, never the Keychain; a relative directory is still refused; the daemon still needs the directory | `TestRunnerNeedsNoTestSecretsDir` (`testhooks_test.go`) |
| 2 | router `router/src/control/sessions/device.ts` | the move to the cloud timed out (90 s): the session paused `state_unavailable` instead of running its continuation on the machine | `onRegister` stored whatever `stateSync` a registration carried; the machine registers its materialized copy as `metadata`, which overwrote the laptop's `full` (modes.md §4) | `STATE_SYNC_RANK` (metadata < partial < full): a registration never lowers `stateSync`; raising still clears the upload request | `router/test/integration-e2e.test.ts` "a machine registering its materialized copy as metadata does not undo the laptop's upload", "a registration still raises stateSync (metadata → full) and clears the upload request" |
| 3 | app-runtime `app/internal/runtime/engine/handoff.go` | found while chasing 2 (not its cause) | `doRelease` flushed the resume set but the router learned the new `stateSync` only at a later registration, so a session it held as `metadata` waited for an upload request a sleeping laptop may never answer | `registerSession` after a successful `FlushSession`, before the release | `TestReleaseRegistersTheFlushedStateFirst` (`engine/release_test.go`) |
| 4 | app-core A2 `app/internal/agentstate/session_sync.go` `transcriptPut` | after the laptop took the session back, the machine (last holder) made a conflict branch and a `conflict_branch` warning (new clean-path check; kept run `mxrsjjvrf29a`) | the machine's mirror still equalled the copy it last synced (`RemoteCID`) while the laptop had moved the stored transcript on under epoch 3; `transcriptPut` uploaded the unchanged mirror under epoch 2, got `stale_epoch` (state.md §13.4) and branched | mirror == `RemoteCID` and stored version != `RemoteVersion`: nothing local to upload (materializing the newer one is `materializeRecent`'s job) | `TestLastHolderDoesNotResendItsSyncedCopy` (`agentstate/sync_test.go`; failed with "RunOnce: stale_epoch") |
| 5 | app-runtime `app/internal/runtime/events/sink.go`, `engine/turns.go` | final1 demo run 5 (kept run `mxrt55iv41fc`): the router held the transcript copies of viewer prompts (seq 3, 21, 28) with `promptId` null, so the page, which hides a copy only by `promptId`, shows those prompts twice | the sink filled `promptId` (IM-20) only while the turn ran, for one prompt per session, and `endTurn` cleared it; the tailer often reads the record after the turn ended | the sink keeps up to 8 delivered prompts per session, oldest first; `takePrompt` consumes the first whose raw or redacted text matches; `endTurn` no longer clears them (dropping the session does) | `TestPromptIDFillAfterTheTurn` (`events/sink_test.go`), `TestPromptCopyAfterTheTurnKeepsItsPromptID` (`engine/turns_test.go`) |
| 6 | router `router/src/control/sessions/events.ts` `insert` | same run: record `c2ca8335…` stored at seq 8 (laptop, with `promptId`) and seq 14 (machine, `promptId` null) | a later holder's reconcile re-sends records whose hash differs from its known keys; it cannot know the `promptId` another device delivered, and its null-`promptId` copy replaced the laptop's (stream.md §8.5) | `dropsOnlyPromptId`: an `acp.update` equal to the latest for its key apart from a null `promptId` where the latest has one is a duplicate (same `lastSeq`); any other change still replaces | `integration-e2e.test.ts` "keeps the event that carries the promptId; other changes still replace it" |
| 7 | web `router/web/src/state/chatView.ts` `buildChat` | found reading the same run's events | a continuation prompt (`turn.started {source: continuation}`, no `promptId`) has a transcript copy without `promptId`; the page showed its text twice | one `promptId`-less `user_message_chunk` per continuation text is hidden | `router/web/test/timeline.test.ts` "hides the transcript copy of a continuation prompt (same text, once)" |

Harness fixes (`e2e/`, not product bugs):
- The transcript check compared raw event lists; viewers render by `eventKey` (stream.md §8.5). Now `renderMap`, plus
  `unmatchedViewerPrompts` (each viewer prompt has exactly one transcript copy carrying its `promptId`).
- The clean-path check read `agt_claude` with the phone's session: `403 forbidden: only devices reach agent namespaces`
  (run `mxrsip71bddf`, log `<scratch>/r4-demo.log`). It now uses the laptop's device token (`Laptop.deviceToken()`,
  the test secret store).
- `e2e/vitest.config.ts` `silent: false`: vitest 5.1.2 picks the minimal reporter in agent environments, which hides
  passing tests' output (`silent: "passed-only"`), so the step timings were lost.
- `e2e/test/unit/scenario.test.ts` (8 tests): each check helper flags what it looks for.

## The page run (SHOULD)

`e2e/test/demo-page.test.ts`, opt-in with `LUNAFOLD_E2E_PAGE=1` (it needs `router/web/dist`, which `make e2e` builds,
and Playwright's Chromium; `make e2e` skips it). `playwright-core` 1.66.0 is pinned in `e2e/package.json`, the version
router/web uses, whose Chromium 1259 and ffmpeg 1013 are in the Playwright cache.
- Same stack as the demo loop; the harness router serves `router/web/dist`. Chromium headless with
  `devices["Pixel 7"]`, a CDP virtual authenticator (ctap2, internal, resident key, user verified), and
  `--ignore-certificate-errors-spki-list` set to the run's server key: the browser trusts that key only (the per-run
  CA is in no trust store). A check run with Playwright's `ignoreHTTPSErrors` instead also passed, so the choice is
  strictness, not a WebAuthn requirement.
- The phone side runs on the page: passkey setup from `/setup#code=` (the code is minted by the signed-in API phone
  with a step-up: admin tokens may only while no passkey exists, auth.md §4.2), New session with the first prompt,
  then the three prompts through the composer, waiting for each answer on the page. The harness still drives the
  laptop (sleep, network, wake) and checks where the session runs through the API.
- Checks: every prompt and answer, and the machine's continuation prompt (handoff.md §11), appear once below the top
  bar (the top bar titles the session with the first prompt), which covers bugs 5-7 on the page; files match on the
  three sides.
- Its own fixes while writing it: the admin-token setup code (403), then the count including the top bar's title.
  Frames from the saved video (re-recorded after the first CI run, 13.0 s): from 0:03 "Moving the session to the
  cloud machine…" over the cut turn's tool call, "Stopped for the move" and "Moved to the cloud machine"; at 0:08 the
  closed note "▸ Lunafold asked the agent to continue"; at the end "hello from the cloud", "Moved to your laptop",
  "hello again from the laptop", status Idle, laptop. The step "each move reads as one move" checks this order.
- Fixed after the first CI run (D-107, stream.md §8.5): the page showed the cut as "Interrupted [Request interrupted
  by user]", two markers for one move ("Moved to another runner" from `turn.ended {stopReason: handoff}`, above that
  turn's late records, then "Moved to the cloud machine and continued"), and the continuation prompt as the owner's
  message. The router holds the events in that order (kept run `mxru7egkd2c2`: `turn.ended` seq 8, the turn's
  records seq 9-12, then the grant's `handoff`), so the page now shows the cut turn's end after its records, hides
  the cut's interrupt marker, keeps the `handoff` event as the one marker and shows the continuation prompt as a
  note that opens to its text.
- Still seen (runtime, cosmetic): the continuation's answer ("Done.") shows below the next prompt. A turn's transcript
  records often reach the router after the next `turn.started` (the tailer sends on the transcript sync, after the
  turn); the fix belongs in the runtime (send a turn's records before its `turn.ended`), not in the page.

| Page step (page5) | ms |
|---|---|
| laptop online, mode auto | 7 |
| passkey from a setup link | 196 |
| session started on the page, runs on the laptop | 1673 |
| long task from the page | 251 |
| laptop sleeps, session moves to the cloud | 5402 |
| prompt on the cloud from the page, answer shown | 1041 |
| laptop wakes, session stays on the cloud machine, Switch to laptop, next prompt on the laptop (0.1.1 run) | 1564 |
| each prompt and answer once | 17 |
| files match | 2092 |

Contract text for bugs 5 and 6: stream.md §8.3 (`acp.update` `promptId`: filled from a delivered prompt whose copy was
not sent yet, oldest first) and §8.5 rule 1 (the null-`promptId` re-send is a duplicate, IM-20); agents.md `data.promptId`.

## Checks the demo implies (added)

- Transcripts: the phone's render map has one event per transcript record, in record order, equal to the laptop's
  transcript; the laptop's transcript starts with the machine's; each message event's text equals the record's on
  both devices once its path tokens are resolved for that device; the cloud turn is in the machine's transcript;
  each viewer prompt shows once. The viewer got every event the router holds, in order.
- Files: laptop, machine and router trees are identical (sha256 of every file) and hold exactly the expected files.
- Clean path (both scenarios): no conflicts in the space or `agt_claude`, no live conflict branch, no conflict copy
  in any tree, no router guard, no daemon guard, no device holding guards, no warning among `lease_lost_edits`,
  `conflict_branch`, `protected_change_pending`, `unsafe_path`, `duplicate_instance`.
- End state: the session is `idle`, `where: laptop`, last holder the laptop; each device's transcript has only its own
  `cwd`, names no path of the other device and keeps no `@@LF_` token (`LUNAFOLD_PATH_MODE=rewrite`).
- No `npm install` and no `claude` call other than `--version`/`auth status` (stand-ins on `PATH`).

## Timings

Per run (vitest Duration): demo loop 12.5-13.0 s (once 15.8 s, final1 run 1, cold imports), WebDAV 3.4-3.6 s.

| Demo step (final2 run 3) | ms | WebDAV step (final2 run 1) | ms |
|---|---|---|---|
| laptop online, mode auto | 9 | machine runs and is online | 218 |
| session starts on the laptop | 227 | laptop file reaches router and machine | 769 |
| long task on the laptop | 215 | phone creates a file | 267 |
| sleep, then network off | 56 | phone edits (GET, PUT If-Match) | 281 |
| session moves to the cloud | 5328 | phone renames (MOVE) | 270 |
| phone prompts on the cloud | 818 | files match | 29 |
| laptop wakes | 1281 | clean path | 31 |
| session stays on the cloud machine (5 s hold; 0.1.1 run) | 5119 | no tools | 1 |
| Switch to laptop, next prompt on the laptop (0.1.1 run) | 1046 | | |
| files match | 2105 | | |
| transcripts and events | 6 | | |
| end state, rewrite paths | 6 | | |
| clean path | 38 | | |
| no tools | 0 | | |

The default run is far under harness.md's 5 minutes and the demo under its 1-minute budget, so the step timeouts
stay as they were (`testTimeout` 180 s).

0.1.1, Switch to laptop (D-129): in auto mode the wake no longer brings a session back from the cloud machine. The
demo loop and the page run now check that the session stays there (`canSwitchToLaptop`, no move for 5 s), then use
Switch to laptop before the prompt that runs on the laptop (handoff `bring_back`); the page run taps the banner's
Switch to laptop and confirms, and its video was recorded again. `e2e/test/tui-return.test.ts` waits for the
terminal's "stays on the cloud machine" lines at each wake and switches from the phone; its rounds 4 and 6 end the
stay with the owner's machine stop. The new `e2e/test/stay-in-cloud.test.ts` (idle exit 10 s) covers a wake during a
reply (the terminal says so, no revoke), Switch to laptop when the reply ends (the reply ends `end_turn` on the cloud
machine, one `bring_back` handoff, no continuation, back into the same terminal) and the machine's idle exit, which
ends the stay and brings the session back into the terminal by itself. `make test` with these: 13 files passed and 1
skipped (the page run, opt-in), 41 tests passed and 2 skipped, 334 s.

## Phase 2 requests and harness needs

| Request | Status |
|---|---|
| app-runtime 1: `GuardRejectRequest` in schema, TS, conformance | done (`contracts/schema/config.json`, `contracts/examples/config/GuardRejectRequest.json`, `contracts/ts/src/index.ts`, `conformance_test.go`); `confirmationId` is a `ConfirmationId` ref (the existing def) instead of a bare `minLength: 1` string |
| app-runtime 2 = app-core "tool setup HOME": `AgentHome` | done: `claude.Adapter.AgentHome()`, `node.AdapterOptions`/`Config.AgentHome`, runner sets `Profile.Home` under `LUNAFOLD_PROVIDER=local`, `wire.go` passes it; tests `TestAgentAdapterGetsTheToolSetupHome`, `TestLocalProviderToolSetupHome` |
| app-runtime 3: Makefile `WIRE_TAG` | left as the harmless no-op the request allows (it evaluates to ""; removing it changes no behavior and no test could see it); machine 1d is moot for the same reason |
| app-core: `UploadConcurrency`, `mkdirOwned` | already done in phase 2 |
| app-core machine (Dockerfile `/work`, `/Users`) | image agent's path |
| app-core contracts: §15.4 vs §5.4, §5.3 folding, files-api warnings note | done: §5.4 exception for the §15.4 append (no-follow, single-link, else temp+rename with `unsafe_path`); §5.3 folds when the space is `caseInsensitive` or the filesystem folds; files-api.md warnings note |
| router 1 (F1): `.claude/**/memory/**` → `.claude/agent-memory/**` | done in index.ts, PathRules.json, pathrules.go, state.md §10.4; vectors in `enc_test.go`, `pathrules_test.go`, `conformance.test.ts`, `files-service.test.ts`; followers updated: `router/test/integration-files.test.ts`, `app/internal/sync/rules_sync_test.go` |
| router 2 = web 1: files-api.md §10.7 retry row | done |
| router 3: web Retry button | done by web in phase 2 |
| router 4: state.md §4.2 step 2 and the contract fake | done; `InMemoryFilesService.checkPathRules` checks the ancestors `autoParents` creates; test "checks the directories autoParents would create, and protects all of .claude but agent memory" |
| router 5: §11.3 lock block window | done |
| router 6: R7 test path | done (`config/skills/…` in worklist-router.md R7 and the contract tests) |
| web 2: icon | owner's decision |
| machine 1a, 1b, 1c, 1e | done in contracts/machine.md |
| machine 2, 3, 4 | nothing to do |
| machine 5: docs/build/C1.md | done (historical note) |
| setup 1: config.md SEC-14 | done |
| setup 2: `providers/` fetch type | not done: image agent's path |
| setup 3: machine.md §6 one-liner | done in the contract and `setup/src/lib/remote-script.ts` (mismatch prints `install.sh: checksum mismatch` on stderr); tests in `setup/test/unit/lib.test.ts`, `setup/test/e2e/variants.test.ts` |
| setup 4 | already done |
| harness N1-N7, R1, R2 | done in phase 2 (app-runtime.md, router.md); N4(b) contract sentence done (machine 1c); bugs 1-3 were what the real runs still showed |

## Test suites after the changes

- Go: `gofmt -l .` and `go vet ./...` clean; `go test -race -count=1 ./...` all ok.
- contracts/ts 375 passed; router/web 207 passed; setup 187 passed; e2e `tsc` clean, e2e unit tests 24 passed
  (6 files, `npx vitest run test/unit`).
- router: 358 passed, 1 failed: "survives eviction mid-operation…" (`test/sessions.test.ts`), the flaky test router.md
  already lists as open; it passes alone. `integration-e2e.test.ts` 3 passed; typecheck clean.

## What the harness covers

Real `lunafold` binaries (daemon and runner as local processes, `LUNAFOLD_PROVIDER=local`), the router under
`wrangler dev` (local, https, per-run CA), the harness's local provider, the fake ACP agent; bootstrap, passkey
(software WebAuthn), app password, WebDAV; the demo loop (phone start, laptop sleep and network loss, move to the
cloud, phone prompt on the cloud, wake, take back) and the WebDAV create, edit, rename; the checks above.

With `LUNAFOLD_E2E_PAGE=1`, also the real page for passkey setup, starting a session, prompting and watching it.

Not covered: the page's files, editor, settings and passkey sign-in screens; WebKit and iOS Safari; the real Claude
Code; the Docker or Fly image (the runner runs as a local process); mirror mode; terminal sessions; permission
requests and elicitations; crashes and involuntary lease loss; more than one laptop; real sleep and IOKit (test hooks).

## Left

- Nothing on the MUST or SHOULD paths.
- web (cosmetic, optional): the stop marker shown above its turn's late records, see "The page run".
- Router flaky test above (router's open item).
- Makefile `WIRE_TAG`, setup request 2 (`providers/`), web request 2 (owner): see the requests table.
- Failed runs in `e2e/.state/` (gitignored; the harness keeps only the newest 5 run directories, so later runs prune
  them): `mxrsjjvrf29a` (bug 4), `mxrt55iv41fc` (bugs 5-6, also copied to `<scratch>/kept/`), the page run's own
  fixes `mxrtzthk2072`, `mxru040c0640`, `mxru0zhg273d`, and `mxru7egkd2c2` (a passing demo kept for the event order
  above). The harness-403 run `mxrsip71bddf` is already pruned; its log is `<scratch>/r4-demo.log`.

## How to run

`make e2e` (installs the e2e and router packages, builds the page, then `cd e2e && npm test`, which type-checks and
runs vitest; the harness builds the Go binaries into `e2e/.state/bin`). One scenario:
`cd e2e && LUNAFOLD_E2E_REQUIRE_SCENARIOS=1 npx vitest run test/demo-loop.test.ts`; `LUNAFOLD_E2E_KEEP=1` keeps a
passing run's directory. The page run: `make web-build`, then
`cd e2e && LUNAFOLD_E2E_PAGE=1 npx vitest run test/demo-page.test.ts` (rewrites the video).
