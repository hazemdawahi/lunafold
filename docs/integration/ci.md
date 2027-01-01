# Integration: Makefile, .gitignore and CI (`ci`)

Owner of: `Makefile`, `.gitignore`, `.github/workflows/ci.yml`, this report. Scratch:
`/private/tmp/claude-501/s/853416228596/scratchpad/integrate/ci/`.

## Status

Phase 1 done. Makefile targets, `.gitignore` and `ci.yml` are written; actionlint and shellcheck report nothing. Every
target ran here at least once. Each target passed in at least one run, except `e2e`, which fails on router needs.
Other agents were editing contracts and component code during these runs, so the latest run of `app`, `binaries`,
`web` and `setup` failed on half-done edits (see "Results"). Left for the final step: "Notes for the final step" below.

First GitHub run (run 50180244913, commit 62d91dc): 6 of 10 jobs passed; `app (linux)`, `machine`, `web` and `chaos`
failed. The causes, fixes and tests are in REPORT.md "First GitHub CI run". Each failing job's command then passed in
an Ubuntu 24.04 copy of the runner (user `runner`, uid 1001, passwordless sudo, dash as `/bin/sh`, Go 1.27.5, Node
22.22.1; linux/arm64 under Docker Desktop, where GitHub's runner is x86_64), so the next GitHub run is the real check.

## The positions

A push tests Lunafold as people get it: without sessions of its own (contracts/config.md §3), and without what else sleeps
in this version (contracts/launch.md). All that needs `LUNAFOLD_SESSIONS=on` or is only about what sleeps waits for the
night ([nightly.md](nightly.md)), so `ci.yml` never names that switch. A fault that shows only there is found the night
after. A file that uses a sleeping feature as a tool wakes it by its line in `WAKES` (`e2e/src/position.ts`) and stays.
The same holds for `LUNAFOLD_BIG_FILES=on`, the separate way for very large files.

| Job | On every push | At night, with these sessions |
|---|---|---|
| `e2e` | thirteen rows, three of them share what no other one names | three lanes, and four for what sleeps. One more on a Mac: the two cases of `new-computer-ready` that only a Mac has |
| `chaos` | eight rows: files, commands in three, a computer's links, the storm, and a project kept on one computer in two | ten lanes on Linux, three on a Mac. Four on Linux and one on a Mac for what sleeps: a server's stop and start, and typed conversations. One lane plays more rounds of the storm, as people get it. One Mac runs the suite as people get it |
| `machine` | the image, the own servers, `lunafold add` | the same four with `LUNAFOLD_TEST_SESSIONS=on` |
| `windows.yml`, `day` | the day of a PC, a typed reply cut by its sleep | the day, with a reply that the phone asked for |

How long a row takes is an estimate until GitHub has run it: 11 to 17 minutes for one of `e2e`, 5 to 21 for one of
`chaos`. That is what its tests took on a Mac, most of them in a Linux container, and about 2 minutes to install. A row
is stopped after 25 (`e2e`) or 30 (`chaos`).

`e2e/test/unit/position.test.ts` holds the way from a row to its tests. It reads the rows of the workflows, and make tells
it what a row of the night would run (`make -n`, which starts nothing). It is red when

- a case runs nowhere in a position that it has: as people get it on a push, with these sessions or with what sleeps
  awake at night, and for the chaos suite all three on a Mac too;
- a row names a file that is not there or a word that finds no case, also in `proof.yml`;
- `ci.yml` turns these sessions on, or the Makefile does not hand on what a row says.

So a renamed case turns that test red, and not a row that runs nothing and is green: vitest ends well when `-t` finds
nothing.

Locally: `LUNAFOLD_E2E_SESSIONS=on npm test -- test/live-session.test.ts` in `e2e/`, `make e2e-part` for a part that
`E2E_TESTS` names, `make chaos`, both with `SESSIONS=on` for these sessions or `SESSIONS=awake` for what sleeps, and
`LUNAFOLD_TEST_SESSIONS=on sh machine/test/run.sh`. Without the word each of them runs as people get it.

## Plan

1. Makefile: replace the placeholders with real targets taken from the build reports' test commands
   (docs/build/*.md).
2. `.gitignore`: build outputs and local state.
3. `.github/workflows/ci.yml`: one job per component, a macOS job for the darwin cgo parts, caches, Playwright
   browsers, Docker, an e2e job; Actions pinned by commit SHA; actionlint and shellcheck; never run on GitHub.
4. Run every target here once; record results and durations.

## Makefile targets

`make test` = `contracts app router web providers machine setup e2e`. GNU Make 3.81 (macOS) and 4.x (Linux) both
work: no `.ONESHELL`, `!=`, `$(file)` or other post-3.81 features.

| Target | Runs | Source |
|---|---|---|
| `contracts` | `contracts-go` (`go vet` + `go test ./internal/contract/...`), `contracts-ts` (`npm test` in contracts/ts) | kept from the scaffold Makefile |
| `app` | `app-fmt`: `gofmt -l .` must print nothing. `app-vet`: `go vet ./...` for `GOOS=darwin` and `GOOS=linux`, each again with `-tags 'lunafold_wire lunafold_tray'` (on a Linux host the darwin pass drops `lunafold_tray`: fyne.io/systray needs cgo on darwin, and cross-OS vet runs without cgo). `app-vet-windows` (D-420): `go vet ./...` for `GOOS=windows`, on `amd64` and `arm64`, each again with the tray tag; nothing runs on Windows. `app-test`: `go test -race -count=1 ./...`, then `go test -race -count=1 -tags lunafold_wire ./cmd/lunafold/` (wire_test.go). `app-build`: `go build -tags lunafold_wire ./...` | A1 §Test commands, A2 §2, A3 §Commands |
| `router` | `npm run typecheck && npm test` in router/ (vitest includes `test/**` and B3's `src/**`) | router-scaffold §Notes, B1, B3 |
| `web` | in router/web: `npm run check:xlsx`, `npm run typecheck`, `npm test`, `npm run build`, `playwright install chromium webkit`, `npm run e2e` (Playwright, both projects) | B2 §Commands (same order as its `npm run check`) |
| `providers` | `npm test` in providers/ (tsc + vitest) | C1 §Commands |
| `machine` | `machine-image-test`: `sh machine/test/run.sh` (as people get it, `LUNAFOLD_TEST_SESSIONS=on` for sessions of our own; stand-in binaries, image build for the host arch as `$LUNAFOLD_TEST_IMAGE`, 11 image tests). `deploy-test`: gofmt and vet of deploy/test, then `go test -race -count=1 ./...` with `DEPLOY_TEST_SHELL_IMAGE=$LUNAFOLD_TEST_IMAGE` (dash variants) and `DEPLOY_TEST_LIVE_IMAGE=$LUNAFOLD_TEST_IMAGE@<image id>` when `docker image inspect` resolves that reference (containerd image store), else a printed note and TestLiveInstall skips | C1 §Commands, §Final commands |
| `setup` | `npm test && npm run build` in setup/ (`npm ci --ignore-scripts` there) | C2 §Tests, §Integration notes |
| `e2e` | `npm test` in e2e/, once in each position (`e2e-part`: the tests that `E2E_TESTS` names, in one), after router/'s npm deps (the harness runs `router/node_modules/.bin/wrangler`) and `web-build` (the router's assets). The harness builds its own `lunafold` and fake agent unless `LUNAFOLD_E2E_BIN_DIR` is set | harness.md (no command named yet), e2e/src/paths.ts, e2e/src/router.ts |
| `binaries` | `binaries-linux`: `CGO_ENABLED=0 GOOS=linux GOARCH={arm64,amd64} go build -trimpath -tags lunafold_wire -ldflags '-s -w -X main.version=$(VERSION)' -o machine/dist/linux-<arch>/lunafold ./cmd/lunafold`. `binaries-darwin` (macOS host only; on Linux `binaries` prints a note and `binaries-darwin` fails): the same with `CGO_ENABLED=1 GOOS=darwin MACOSX_DEPLOYMENT_TARGET=13.0 -tags 'lunafold_wire lunafold_tray'` into `dist/darwin-<arch>/lunafold` (the tray tag per decisions-machine.md #55). `fake-acp-agent`: `go build -trimpath -o bin/fake-acp-agent ./cmd/fake-acp-agent` (host) | release.yml `binaries` job (flags, deployment target), decisions-machine.md #55, C1 §Notes (paths), A2 §5 |
| `web-build` | `npm run build` in router/web (router/web/dist) | B2 §Notes 1 |
| `demo`, `demo-check` | in router/web: `node demo/build.mjs`, `node demo/check.mjs`; `demo-check` builds into router/web/dist-demo and then runs `demo/playwright.config.ts` (Chromium at two sizes, WebKit). CI runs `demo-check` in the first part of the web job | DECISIONS.md D-882 to D-885 |
| `image` | `binaries-linux`, then `docker buildx build -f machine/Dockerfile --platform linux/<docker server arch> --build-arg LUNAFOLD_VERSION=$(VERSION) --load -t $(IMAGE) .` (default `LUNAFOLD_BINARY=context`, binaries from machine/dist), then `docker run --rm --entrypoint lunafold $(IMAGE) version` must print `lunafold $(VERSION)` | C1 §Notes |

Shared rules:

- `npm ci` (with `--ignore-scripts` for setup/) runs only when `<pkg>/node_modules/.package-lock.json` is missing or
  older than `<pkg>/package-lock.json` (static pattern rule over contracts/ts, router, router/web, providers, setup,
  e2e). Checked with `make -n -W <lockfile>`: npm ci appears only then.
- The wire tag is detected, not hard-coded: `WIRE_TAG` is `lunafold_wire` while a file in app/cmd/lunafold has the
  line `//go:build lunafold_wire`; when A3's wiring loses the tag, every target builds and tests without it.
- Variables: `VERSION` (default `0.0.0-dev`, A3's default), `IMAGE` (default `lunafold-machine:dev`),
  `LUNAFOLD_TEST_IMAGE` (default `lunafold-machine:test`) and `LUNAFOLD_TEST_PREFIX` (default `lunafold-test-`;
  exported, read by run.sh, imagetest, deploy/test and the image check container), `GO`, `GOFMT`, `NPM`, `DOCKER`.
- No `router-bundle` target. wrangler 4.175.0 bundles only through `deploy --dry-run`: its hidden `wrangler build`
  command is `createCLIParser(["deploy", "--dry-run", "--outdir=dist", ...])` (router/node_modules/wrangler/
  wrangler-dist/cli.js, `buildCommand`), and research cloudflare.md §5 names only `wrangler deploy --outdir bundled/
  --dry-run`. The deploy banner also runs an npm update check unless `WRANGLER_HIDE_BANNER` is set. The safety rules
  forbid `wrangler deploy`, so release.yml's `package` job stays the only place that builds `router/dist/index.js`.
- Every recipe was checked with shellcheck 0.12.0 (`-s sh -S style`) on the `make -n -B` output for a macOS host, a
  Linux host (`HOST_OS=Linux`) and a tree without the wire tag (`WIRE_TAG=`): clean.

## .gitignore

Added: `/app/lunafold` and `/app/fake-acp-agent` (output of `go build ./cmd/...` inside app/; an untracked 13 MB
`app/lunafold` was in the tree), `e2e/.state/` (also in e2e/.gitignore), `.dev.vars` (wrangler dev secrets;
router-scaffold.md noted it was not listed). Already covered: `dist/` (dist/darwin-*, machine/dist, router/web/dist,
setup/dist, router/dist), `bin/`, `.wrangler/`, `node_modules/`; machine/test/.gitignore (`.out/`),
router/web/.gitignore (`test-results/`, `playwright-report/`), setup/.gitignore (`/assets/`, release files).
`git check-ignore` confirms the new entries match and no source file (app/cmd/*, machine/Dockerfile, e2e/package.json,
app/go.mod) is ignored.

## CI (.github/workflows/ci.yml)

- Triggers: `push` to any branch (`branches: ["**"]`, so release tags stay with release.yml) and `pull_request`.
  `permissions: contents: read` for the whole workflow; no secrets; checkout with `persist-credentials: false`.
  Concurrency group `${{ github.workflow }}-${{ github.event.pull_request.number || github.ref }}` with
  `cancel-in-progress: true`. Every job has `timeout-minutes`.
- Jobs (each runs its Makefile target): `contracts`, `app-linux` on four machines (`make app
  binaries` for all but the file sync, `make app-test` for that on three), `app-macos` on seven
  `macos-26-intel` machines (`make app-test` with `APP_PART`, and on one of them `app-fmt app-vet app-build
  binaries-darwin`: FSEvents, IOKit and tray cgo code, darwin vet with the tray tag, darwin/amd64 cgo cross build;
  `app-vet-windows` says the same on every host, so only Linux runs it), `router`, `web`, `providers`, `machine`
  (`make machine image`), `setup`, `e2e` (with
  `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`, so the demo loop scenarios fail instead of skipping when the binaries miss a
  need; e2e/src/paths.ts reads it).
- The file sync's tests share their machines evenly: with `LUNAFOLD_TEST_SHARE=2/5` the test program of `sync` runs every
  fifth test, from the second on (`app/internal/sync/share_test.go`). `make app-test APP_PART=files-2 APP_SHARES=5` says
  the same. A new test needs no place in a list: it is in one share by itself.
- Caches: setup-go `cache` (default true) on `app/go.sum`; setup-node `cache: npm` on each job's lockfiles; Playwright
  browsers in `~/.cache/ms-playwright` via actions/cache keyed on runner OS/arch and router/web/package-lock.json, then
  `playwright install --with-deps chromium webkit` for the system packages.
- Docker (machine job): the runner image has Docker 28.0.4 (runner-images Ubuntu2404-Readme, image 20261129.29.1)
  with the classic image store, where `<name>:<tag>@<image id>` does not resolve; a step merges
  `features.containerd-snapshotter: true` into /etc/docker/daemon.json with jq, restarts Docker and checks
  `DriverStatus` for `io.containerd.snapshotter`, so TestLiveInstall runs.
- Versions: Node `22.22.1` (the Node every component was verified with here; engines `>=22.19`); Go from
  `app/go.mod` (1.27.5) with `GOTOOLCHAIN=local`; `WRANGLER_SEND_METRICS=false`.
- Actions, each pinned by commit SHA looked up with `gh api repos/<repo>/commits/<tag>` (all four tags are
  lightweight tags on those commits; each is the repo's latest release on 2026-12-17):

  | Action | Version | SHA |
  |---|---|---|
  | actions/checkout | v7.0.1 | 3d3c42e5aac5ba805825da76410c181273ba90b1 |
  | actions/setup-go | v7.1.0 | d8cbb8045d7f43706b9177cceb36c1f91a6644d5 |
  | actions/setup-node | v7.2.0 | 8fccf151e3ba8038c300f83b40c8fd1e94f9c5ce |
  | actions/cache | v6.1.0 | 55cc8345863c7cc4c66a329aec7e433d2d1c52a9 |
  | actions/upload-artifact | v7.0.2 | cf430e030ddbb5b0abf93d22962f4752f3646cd9 (as in image.yml and release.yml) |

  Inputs used were read from each action.yml at that SHA (`go-version-file`, `cache-dependency-path`, `cache`,
  `node-version`, `path`, `key`, `persist-credentials`; upload-artifact's `name`, `path`, `include-hidden-files`,
  `if-no-files-found`, `retention-days`).
- Artifacts, only when a job fails, times out or is cancelled, kept 7 days: `web-test-results` (router/web/test-results:
  the Playwright trace and screenshot of each failed test, playwright.config.ts `trace: retain-on-failure`,
  `screenshot: only-on-failure`; no video), `e2e-logs` and `chaos-logs` (the logs and run.json of the run directories
  the harness keeps for failed tests; hidden files included, since they lie under `e2e/.state`). The upload steps run
  `if: failure() || cancelled()`: `timeout-minutes` cancels the job, and after that `failure()` is false and
  `cancelled()` true, so `failure()` alone missed a timed-out job. A run cancelled by a newer push
  (`cancel-in-progress`) uploads too. Under CI (`CI=true`) the harness prunes no run directory (e2e/src/paths.ts;
  locally it keeps the newest 5), so a later test's run cannot delete a failed run's logs before the upload.
- Lint: actionlint 1.7.12 (`rhysd/actionlint@sha256:b1934ee5…9315667`, which runs its bundled shellcheck 0.11.0 on
  every `run:` script): no findings (again after the upload conditions and the chaos upload, 2026-12-18, run offline
  from the local image). Never run on GitHub.

## Windows (.github/workflows/windows.yml)

- Triggers, permissions and concurrency as in ci.yml; 80 minutes at most; no secrets. It stays a workflow of its own, so
  that a red Windows test does not hide in a long run, and it needs no branch rule.
- Two kinds of machines: `windows-latest` (Windows Server 2025 on x64, with `-race`) and `windows-11-arm` (Windows 11 on
  Arm64, for which Go has no race detector). The first step writes down the build number, the disks, Defender, Developer
  Mode, the sleep states and `%TEMP%`.
- `tests`: the Go packages. Those of `sync` take far longer than all others together: twelve machines share them
  (`LUNAFOLD_TEST_PART`). `tools/windows/tests.ps1` builds one test program for each package, runs them as the machine's
  administrator, then switches Developer Mode off, makes an ordinary user and runs the same programs as that user
  (DECISIONS.md D-430). A second account is there for the tests that need a stranger at the daemon's socket. Each round
  ends with a list of the failed and of the skipped tests, with the reason of each skip, of what the tests measured, and
  of each time that Windows set its clock meanwhile. It is red too when it runs as the wrong user, when a package has no
  test that passed, and when a test is skipped that only this round can run. The artifact
  `windows-tests-<machine>-<part>` keeps the output, plain and as `go test -json` gives it, for 7 days, also when a test
  fails.
- `setup`: the build from source of `docs/guide/early-version.md`, a dry run of `init`, and setup's own tests.
- `day`: one whole day of a PC (`e2e/windows`) for the user who is signed in and for an ordinary one, with the program as
  a release has it, the hub beside it and a stand-in for `claude`. A schedule runs this job once a night with
  `LUNAFOLD_E2E_SESSIONS=on`, and no other job of the file. `on-linux` then opens the PC's repository on Linux.
- What it does not show is in D-430. The tests with the build tag `!windows` are not in the lists.
- The checkout turns `core.autocrlf` off for itself. The tests run with Git for Windows as it comes.

## The launch on Windows (.github/workflows/launch-windows.yml)

- By hand (`gh workflow run launch-windows.yml`, with `-f seed=<n>` for the numbers of an earlier run) or with a push to
  a branch `test/launch-windows*`. No secrets, and no job runs for longer than 45 minutes (DECISIONS.md D-1435).
- `package` and `server` make the packed release and the server's image on Linux. `three` puts both on one Windows
  machine, x64 only: a computer with that release, a Linux server from that image in WSL2, and the hub. One machine runs
  `e2e/windows/launch.test.ts`, three run `e2e/windows/stories.test.ts` with other seeds. The end of the stories says how
  many texts were only an older version at the hub, after two saves within two seconds: look at each of them.
- One machine of `three` sets up the first computer from the package, as a new user and without the server
  (`tests.ps1 first`, D-1564). A Mac does the same in `proof.yml`, job `whole-setup`.
- `sync` runs the random Go tests of the file sync with new numbers for 15 minutes, on x64 and on Arm64. A red run prints
  its number.
- On 2027-01-01 it ran there: the launch with its 16 tests and a file of 1 GB, the first computer, and one of the three
  machines with stories. The other two and `sync` have not run there yet.

## Results

Runs on 2026-12-17, this Mac (macOS 27 arm64, Go 1.27.5, Node 22.22.1, Docker 29.9.2 with the containerd store),
shared with other agents (timings are wall times under that load). Every run used a scratch HOME and
`CLAUDE_CONFIG_DIR`, the existing Go/npm/Playwright caches, `DOCKER_CONFIG=~/.docker`,
`LUNAFOLD_TEST_IMAGE=lunafold-int-ci-machine:test`, `LUNAFOLD_TEST_PREFIX=lunafold-int-ci-`,
`IMAGE=lunafold-int-ci-machine:dev` (runner: scratch `run_target.py`; logs in scratch `logs/`).

Second round (07:15–07:35, after the components were updated for the new seams):

| Target | Result | Time |
|---|---|---|
| `contracts` | pass: contracts/ts 3 files, 371 tests | 1.0 s |
| `app` | pass: gofmt clean; vet darwin + linux, with and without `lunafold_wire lunafold_tray`; 23 test packages ok with `-race`, `cmd/lunafold` ok with the wire tag; build ok. TestReleaseGivesUpAtBudgetEnd (failed in round 1) then passed 20 of 20 (`-race -count=20`) | 31.3 s |
| `binaries` | pass: dist/darwin-arm64 (arm64 Mach-O) and dist/darwin-amd64 (x86_64, `minos 13.0`), both `CGO_ENABLED=1`, `-tags=lunafold_wire,lunafold_tray`, linking IOKit, CoreServices and Cocoa; machine/dist/linux-{arm64,amd64} static ELF, `CGO_ENABLED=0`, `-tags=lunafold_wire`; bin/fake-acp-agent; `lunafold version` prints `lunafold 0.0.0-dev`. A third run at 07:33 failed: `cmd/lunafold/main.go:34: unknown field Guards in struct literal of type cli.Env` (an edit in progress) | 15.0 s |
| `image` | pass with `VERSION=0.1.0-ci`: real linux/arm64 binaries rebuilt, image `lunafold-int-ci-machine:dev` built, its `lunafold version` printed `lunafold 0.1.0-ci` (so `-X main.version` reaches the binary), label `org.opencontainers.image.version` 0.1.0-ci | 2.6 s (warm cache) |
| `router` | pass: 31 files, 320 tests | 6.7 s |
| `providers` | pass: 7 files, 165 tests | 0.5 s |
| `machine` | pass: standin ok, imagetest 11/11, deploy/test ok | 23.9 s |
| `setup` | FAIL (an edit in progress): typecheck, `src/io/fly-api.ts` imports `FlyApi`, `FlyMachine`, `FlyRegion`, `FlyVolume` that `./types.ts` does not export yet; `../providers/src/*.ts`: `RequestInfo` unknown | 0.2 s |
| `web` | FAIL (an edit in progress): check:xlsx ok; typecheck, `src/files/uploadFlow.ts` (`isProtected` missing, argument counts) and tests/files, upload.test.ts | 0.4 s |
| `e2e` (`make e2e`, the command harness.md now names) | FAIL: 7 files: 4 passed, 1 failed, 2 skipped; 27 tests: 21 passed, 2 failed, 4 skipped. Both failures are in test/router.test.ts: "starts and stops the machine through the local provider [waits for router need R1]": the router answered 202 to `/v1/machine/start`, and the provider got no `POST /start` within 30 s. "streams a file to a WebDAV GET [router need R2]": workerd cancelled a hung request and restarted. Overlap: the harness agent started a run (e2e/.state/mxrpcpdv52dc, 07:16:37) on the same ports 18900–18902 during this one (07:16:05–07:16:55, state in scratch `e/`). The R1 failure may come from that overlap; R2 matches harness.md | 50.5 s |

First round (06:41–06:50, while the contract files were being edited):

| Target | Result | Time |
|---|---|---|
| `contracts` | pass: contract Go packages (cached), contracts/ts 3 files, 355 tests | 1.6 s |
| `app` | FAIL (concurrent contract changes): gofmt clean; vet darwin and linux, with and without tags, clean; tests: 21 packages ok, `internal/contract` TestDefaultsMatchConfigTable failed (config.md §9 had 170 rows, Defaults 169: config.md was edited at 06:41, defaults.go at 06:42, during the run) and `internal/runtime/engine` TestReleaseGivesUpAtBudgetEnd failed once; a re-run of the engine test no longer compiled (contract/fakes: `*Syncer` missing `DownloadedBytes`) | 25.6 s |
| `router` | pass: 29 files, 306 tests (B1 + B3) | 9.1 s |
| `web` | pass: check:xlsx ok; typecheck; vitest 11 files, 193 tests; build 85.8 KB gzip (budget 110); Playwright 116 passed, 4 skipped (by design) | 87.5 s |
| `providers` | pass: 6 files, 149 tests | 0.7 s |
| `machine` | pass: run.sh (standin ok, image built, imagetest 11/11), deploy/test ok with dash and TestLiveInstall (confirmed with `-run TestLiveInstall -v`: PASS) | 23.6 s (warm build cache) |
| `deploy-test` fallback | with a stand-in `docker` whose `image inspect <ref>@sha256:…` fails (classic store): the note is printed, TestLiveInstall SKIPs, every dash case passes | 9.0 s |
| `setup` | pass: 12 files, 160 tests; dist/cli.js 150.8 kb | 1.6 s |
| `e2e` | FAIL (harness in progress): `tsc` errors in e2e/src/http.ts, phone.ts, webdav.ts (exactOptionalPropertyTypes); the only test file is test/unit/webauthn.test.ts | 0.6 s |
| `binaries` | FAIL (concurrent contract changes): app does not compile (contract.AgentAdapter.ContinuationPrompt now takes ctx and a string; contract.Syncer.Flush is variadic) | 3.5 s |
| `web-build` | pass (router/web/dist) | 0.4 s |
| `image` | not run with the real binary (`binaries-linux` fails, above). Mechanics checked in a scratch copy of the repo with a stand-in `lunafold` that prints `lunafold <version>` in machine/dist: `make -o binaries-linux image VERSION=9.9.9-ci` built the image (warm cache) and passed the version check; with `VERSION=1.0.0` (binary still 9.9.9-ci) it failed with `image: … printed 'lunafold 9.9.9-ci', want 'lunafold 1.0.0'` | 0.6 s / 0.4 s |

Linux host branches (container `golang:1.27.5`, linux/arm64, GNU Make 4.4.1, scratch copy): `uname -s` gives
`Linux`; `make -n binaries` lists the two linux builds, the fake agent and the darwin note; `make -n app-vet` drops
`lunafold_tray` from the darwin pass only; `make binaries-darwin` fails with "needs a macOS host (cgo)"; `make app-fmt`
passes.

Parts checked separately on this Mac:

- darwin/amd64 cgo cross build from arm64: `CGO_ENABLED=1 GOOS=darwin GOARCH=amd64 MACOSX_DEPLOYMENT_TARGET=13.0`
  on `internal/runtime/power` (IOKit cgo) gives an x86_64 Mach-O with `minos 13.0`; `fyne.io/systray` (the tray
  tag's dependency) builds for darwin/arm64 and darwin/amd64 with cgo and for linux without cgo.
- The gofmt check's failure path: on a scratch module with a misformatted file the expanded recipe prints
  `gofmt: not formatted:` and the file, and exits 1.

Linux Go runs run as uid 1000, like CI's non-root runner, on a fresh scratch copy each time (rsync without
node_modules, dist, .git):

```sh
docker run --rm --name lunafold-int-ci-linux-go --user 1000:1000 -v <copy>:/repo -v ~/go/pkg/mod:/gomod:ro \
  -e GOMODCACHE=/gomod -e GOFLAGS=-mod=readonly -e GOPROXY=off -e GOTOOLCHAIN=local -e HOME=/tmp/home \
  -e GOCACHE=/tmp/gocache -w /repo golang:1.27.5 make app binaries
```

Three attempts at 07:27–07:35 each hit a half-done edit in the copied tree. First `GOOS=darwin go vet`:
`internal/sync/apply.go:934: e.noSpace undefined`. Then `gofmt -l` listed `internal/runtime/engine/seams_test.go`,
`internal/sync/engine.go` and `internal/sync/integrate_sync_test.go`. Last, vet:
`cmd/lunafold/main.go:34: unknown field Guards in struct literal of type cli.Env`. Each time the Makefile stopped at
the first failing step with the tool's message. No Linux app test result yet.

Linux (container `node:22.22.1-bookworm`, linux/arm64, GNU Make 4.3, a scratch copy of the repo without
node_modules, so every `npm ci` ran through the sentinel rule):

| Target | Result |
|---|---|
| `contracts-ts` | pass: npm ci, 3 files, 363 tests (contracts/ts had changed since the Mac run) |
| `router` | npm ci ok; FAIL typecheck from the contract changes (`appPasswordCacheTtlMs` no longer in the contract constants; `FakeMachineProvider` override) |
| `providers` | npm ci ok; FAIL typecheck from the contract changes (`MachineProviderSetup`, `ProviderConfig`) |
| `setup` | pass: npm ci --ignore-scripts, 12 files, 160 tests, dist/cli.js 151.3 kb |
| `web-build` | pass |
| `web` (the CI job's steps: npm ci, `playwright install --with-deps chromium webkit`, `make web`) | install ok; check:xlsx, typecheck, vitest 193, build ok; Playwright 114 passed, 4 skipped, 2 FAILED, both WebKit: `more.spec.ts` "creates an app password once…" (30 s timeout, the "New app password" sheet still open) and `screenshots.spec.ts` "main screens (light)" (`scrollIntoViewIfNeeded`: element not attached). A re-run of more.spec.ts and screenshots.spec.ts with `--repeat-each=3`: WebKit 36 passed, 3 failed (passkeys rename test 2 of 3, screenshots light 1 of 3; the app password test passed 3 of 3); Chromium more.spec.ts 33 of 33 passed. So Linux WebKit is flaky in B2's suite (timing races), and CI's `web` job will fail intermittently until B2's tests wait for a stable element |

## Notes for the final step

- Once the component edits settle, run `make -k test binaries image` on the Mac. `make app`, `make setup` and
  `make web` failed only on half-done edits. `make e2e` needs router R1 and R2 (harness.md) and must run while the
  harness agent is not running: both use ports 18900–18929.
- Done after the first CI run: `make app binaries` as a non-root user (uid 1001) on Ubuntu 24.04 passes, after the
  fix of the engine race CI's `app (linux)` job hit (REPORT.md "First GitHub CI run").
- Fixed after the first CI run: the Linux WebKit races. The sheet fix (REPORT.md bug 3) covers the passkeys rename
  and app password tests; `screenshots.spec.ts` "main screens" failed on CI because the chat mounted an open
  request's card twice (once before the history rendered), now once; `auth.spec.ts`'s expired-session test no longer
  clicks a tab the page may already have removed. `npm run e2e` (both projects) passed 6 full runs in a row on Linux
  (Playwright's 1.66.0 Ubuntu 24.04 image), and again in the final check.
- machine/dist/linux-{arm64,amd64}/lunafold are left from `make image VERSION=0.1.0-ci` (07:18) and print that
  version. `make image` and `make binaries` rebuild them; a manual `docker buildx build` would ship them as they are.
- setup's dev mode (`setup/src/io/tools.ts`) runs `go build -o <out> ./cmd/lunafold` without `-tags lunafold_wire`,
  so while the tag exists `npx lunafold init --dev` installs the unwired stub binary (C2's file).
- `machine/Dockerfile`'s `LUNAFOLD_BINARY=source` stage (image.yml, release) builds `./cmd/lunafold` without
  `-tags lunafold_wire`: the same stub while the tag exists (C1's file).
- release.yml still builds the darwin binaries with `-tags lunafold_wire` only; decisions-machine.md #55 and
  worklist-machine.md (release.yml item) add `-tags lunafold_tray`, which `make binaries-darwin` already passes.
- Running `make web` rewrites router/web/screenshots/*.png (e2e/screenshots.spec.ts saves them on every WebKit run).
