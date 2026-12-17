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

## What works end to end, and how it was tested

- **The demo loop** (`e2e/test/demo-loop.test.ts`): a phone starts a session on the laptop; the laptop sleeps and loses
  its network; the session moves to the cloud machine; the phone prompts it there; the laptop wakes and takes the
  session back. This runs the real `lunafold` daemon and runner, built from `app/` (local processes,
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

Run with a scratch HOME and `CLAUDE_CONFIG_DIR`, the existing Go, npm and Playwright caches, and
`LUNAFOLD_TEST_IMAGE=lunafold-int-final-machine:test`, `LUNAFOLD_TEST_PREFIX=lunafold-int-final-`,
`LUNAFOLD_TEST_ROUTER_PORT=18960`, `LUNAFOLD_E2E_PORT_BASE=18900`, `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`,
`LF_MOCK_PORT=18970`.

| Target | Result | Tests |
|---|---|---|
| `contracts` | pass | Go `internal/contract`, `internal/contract/fakes` (26 test functions); contracts/ts 3 files, 375 tests |
| `app` | pass | gofmt; vet for darwin and linux, with and without `lunafold_tray`; `go test -race` on 24 packages (438 test functions, the 26 above included); build |
| `router` | pass | 38 files, 359 tests; typecheck |
| `web` | pass | check:xlsx; typecheck; vitest 14 files, 208 tests; build; Playwright 134 tests (130 passed, 4 skipped by design: screenshots run on WebKit only, Web Share Target on Chromium only) |
| `providers` | pass | 7 files, 165 tests; typecheck (DOM and Node configs) |
| `machine` | pass | image build with the real linux runner; `machine/test/imagetest` 20 tests; `deploy/test` 12 test functions, `TestLiveInstall` included |
| `setup` | pass | tsc; 13 files, 187 tests; `dist/cli.js` build |
| `e2e` | pass | 10 files (9 passed, 1 skipped: the opt-in page run), 36 tests (34 passed, 2 skipped) |

The final run took 237 s. Every target passed with `make -k test` exit 0, after the router and web fixes below.
Earlier full runs in this phase failed only on the router's eviction test and on the WebKit sheet tests, both fixed
below. E2E ran four times in this phase (two runs before the last fixes, then two after), passing each time in about
35 s.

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
2. Watch the first CI run on GitHub: it has never run there. The `web` job may still flake on Linux WebKit (see
   "Known gaps"), and the `machine` job's switch to the containerd image store is untested on GitHub.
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

- License: none chosen. There is no LICENSE file, and `setup/package.json` has no `license` field.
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
the scenarios, what each proves, the 20 bugs it found and fixed, run timings, flakes and its own gaps. The suite lives
in `e2e/chaos/` on the same harness, runs with `make chaos` (not part of `make test`, about 17 minutes) and has its own
CI job (`chaos`). Its contract changes are DECISIONS.md D-99 to D-106.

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
  shows twice when its holder dies before sending the transcript copy and another device sends it; device warnings
  reach the phone with the next `device.status` (up to 60 s); timer-driven expiries (tokens, step-up, machine start
  timeout) and a machine out of space need test switches the binaries and the router do not have.
- **Never run**:
  - the CI, release and image workflows on GitHub;
  - a real deployment (Cloudflare, Fly, own host);
  - the E2E and chaos suites on Linux (both ran only on macOS; CI runs them on ubuntu-24.04).
- CI `web` job: B2's WebKit tests raced on Linux (ci.md lists three). The sheet fix (bug 3) should cover two of them;
  the screenshot test's detached element is not addressed. CI adds no retries, so watch the first runs.
- Cosmetic: the stop marker can show above its turn's late records on the page (e2e.md).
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
