# Integration phase 2: app-runtime (A3 `app/internal/runtime`, `app/cmd/lunafold`)

Agent id: app-runtime. Paths: `app/cmd/lunafold/`, `app/internal/runtime/`, `app/go.mod`, `app/go.sum`,
`app/internal/contract` (additive only, each change recorded below). Ports 18300-18399. Scratch:
`/private/tmp/claude-501/s/853416228596/scratchpad/integrate/app-runtime/`.

Status: DONE. One item deferred (app-core request "tool setup HOME", see below). Nothing of mine is left running.

## Items

Each "done" item has a test that fails without its change. A mutation run checked this: every change was removed
in a copy of `app/` and the named test run. 41 + 13 mutations, all killed. Two first-run survivors were fixed by
stronger tests (the `pendingPaths` sort/dedupe check, and a `Run`-level `/.fly` check). Two first-run mutations
only broke the build; they were redone as compiling changes.

### Device worklist (worklist-device.md, app-runtime 1-13)

| Item | Status | Test |
|---|---|---|
| 1 Release ack result | done | engine `TestReleaseAcceptsEmptyResult` |
| 2 Flush first paths, `pendingPaths` | done: touched paths are flushed first; `pendingPaths` = touched (when the flush failed) ∪ `Syncer.PendingPaths`, sorted, deduped, first 100 | engine `TestReleaseFlushesTouchedPathsFirst`, `TestReleasePendingPathsIncludeConflictCopies`, `TestPendingPathsAreTheFirstHundredSorted` |
| 3 Stall check | done: `DownloadedBytes` growth counts as progress | engine `TestSyncStallCountsDownloadedBytes` |
| 4 Unwrapped terminal | done: `session.register` (attached) before the release | engine `TestOpenInTerminalRegistersBeforeRelease` |
| 5 Status merge | done: `device.status` and `DaemonStatus` carry `Syncer`/agent-state warnings and `Guards()` | engine `TestDeviceStatusMergesComponentWarnings`, node `TestStatusCarriesSyncGuards` |
| 6 Permission relay | done: `Resolve(sessionID, toolCallID, by)` | engine `TestResolveMatchesToolCallID` |
| 7 Continuation prompt | done: `ContinuationPrompt(ctx, sessionID, c)` at all three call sites | engine `TestContinuationPromptAfterDetectWindow`, `TestTUIGrantRestartsWrapper` |
| 8 Wiring | done: overrides to A1/A2, `Stopped()` wait at shutdown, `SetupTools` once. `LogName` was already right; the test documents it | node `TestOverridesAndSyncSpacesReachTheComponents`, `TestShutdownWaitsForAgentState`; daemon `TestConfigOverridesReachTheComponents`; runner `TestRunnerSetsUpToolsOnce`; engine `TestSpawnLogName` |
| 9 npm flags | done | runner `TestNpmInstallCommand` |
| 10 Dark wake | done: `contract.PowerDarkWake` | power `TestWakeEventsHaveNoAllowAndCompleteAtOnce` |
| 11 Space too large | done (decision 1) | engine `TestSpaceTooLargeReleases` (space check, paused while waiting, full disk); runner `TestSpaceTooLargeReleases` |
| 12 Agent PATH | done: A2 appends `<ToolDataDir>/npm-global/bin`; the wiring passes `LUNAFOLD_DATA` as `ToolDataDir` | cmd `TestMachineAgentPathHasTheNpmGlobals` (`/data` and a custom data dir; the runner's PATH is unchanged) |
| 13 Remove the `lunafold_wire` tag | done: `wire_stub.go` deleted, build line gone, real A1/A2 constructors | cmd `TestComponentsAreWired` in a tagless build; the smoke run |

### Machine worklist (worklist-machine.md, app-runtime 1-8)

| Item | Status | Test |
|---|---|---|
| 1 npm install command | done: `npmInstallCmd`. Env is exactly `PATH`, `HOME=/root`, `npm_config_cache=<data>/cache/npm` | runner `TestNpmInstallCommand` |
| 2 `/data` layout | done: reset at every start; `npm-global` luna 0755; a symlink fails the start; `Options.Lchown` | runner `TestDataLayoutIsResetAtStart` |
| 3 `/.fly` lock | done: root 0700; failure as root on Fly stops the start; `Options.FlyDir` | runner `TestFlyDirIsLocked` (direct and through `Run`) |
| 4 Tool setup | done: once per process, after the first `SyncConfig`, in the background; warnings go into `device.status` | runner `TestRunnerSetsUpToolsOnce` |
| 5 No Claude Code alignment under the test agent | done | runner `TestClaudeAlignmentSkippedForTestAgent` |
| 6 Build tag | done (= device 13) | cmd `TestComponentsAreWired` |
| 7 `lunafold setup [args]` | done | cli `TestSetupRunsTheWizardOfThisVersion` |
| 8 `agent auth set --ssh --now` | done: compose check line, then `up -d --force-recreate` | cli `TestOwnScriptChecksComposeFirst`, `TestOwnScriptRestartsWithCompose` |

### Router worklist (worklist-router.md)

| Item | Status | Test |
|---|---|---|
| T1 `lunafold sync reject <confirmationId>` | done: control `POST /v1/sync/reject` → router `POST /v1/guards/{id}/reject`; errors passed through | control `TestSyncRejectRoute`; cli `TestDaemonCommandsEndToEnd` (httptest router: prints the guard; unknown id → exit 1, `not_found`) |
| T2 Contract names for limits | done: `ControlBodyMaxBytes` (413 `too_large`, `limitName: controlBodyMaxBytes`); `WrapperBringBackPollMs`/`WaitMs`; admin poll `CliPollIntervalMs` | control `TestBodyLimit`; wrapper `TestBringBackWaitUsesContractLimits`. The admin poll rename has no test: the value stays 2000 ms, so no test can tell old from new |

### Harness needs (harness.md)

| Item | Status | Test |
|---|---|---|
| B0 `app/` builds | done | `make app` |
| N1 test secret store | done: `LUNAFOLD_TEST_SECRETS_DIR` (absolute) → file store | cmd `TestTestSecretsDir` |
| N2 test CA | done: `LUNAFOLD_TEST_CA_FILE` → system pool plus the PEM; a missing, relative or empty file is refused | cmd `TestTestCAFile` |
| N3 no IOKit under hooks | done | daemon `TestNoPowerSourceUnderTestHooks` |
| N4(a) no alignment or tool setup under the test agent | done | runner `TestClaudeAlignmentSkippedForTestAgent`, `TestRunnerSetsUpToolsOnce` |
| N4(b) local temp root | done: `$CLAUDE_CODE_TMPDIR/claude-<uid>`, else `<data>/tmp/claude-<uid>` | runner `TestComputeLayout`, `TestParseEnv` |
| N5 `version --json` | done: `{"version","testHooks"}`; hooks are listed only under `LUNAFOLD_TEST_HOOKS=1` | cli `TestVersionJSON` |
| N6 release wiring | done (= device 13) | cmd `TestComponentsAreWired` |
| N7 full network loss (SHOULD) | done: under test hooks the daemon's HTTP client goes through a switch. `POST /v1/test/network {online:false}` fails every router HTTP call (routerapi, A1/A2 transfers) with `dial tcp: network is unreachable` until online | daemon `TestNetworkHookCutsHTTP` |

### Security findings in my paths

| Finding | Status | Test |
|---|---|---|
| device F1, runner part (`runner/paths.go` `mkdirOwned`) | confirmed: the old code chowned every directory it created to luna and accepted a symlinked component. Fixed: mirror parents the runner creates stay root's 0755; only HOME, the config dir and the space roots go to luna; as root, an existing symlink on the path is refused. A1's no-follow root (app-core) and the root-owned `/work` and `/Users` (machine) close the rest | runner `TestMirrorParentsStayRoot`; as root on Linux `TestMirrorDirsBelongToLuna` |
| device F6, runner part (Claude Code install) | confirmed (the install passed the root runner's whole env). Fixed by machine 1; tool setup's env is A2's, fixed by app-core | runner `TestNpmInstallCommand` |
| supply open item `/.fly` lockdown | done (= machine 3) | runner `TestFlyDirIsLocked` |
| supply open item: the image ships stub wiring | done: the stub and the tag are gone, so every build is wired | cmd `TestComponentsAreWired` |

### Requests from other areas to app-runtime

| Request | Status | Test |
|---|---|---|
| app-core: blob upload concurrency | done: `node.StorageOptions.UploadConcurrency` from `overrides.uploadConcurrency` (positive only; 0 = A1's default 4), passed to `lfsync.StorageOptions` | node `TestOverridesAndSyncSpacesReachTheComponents`; cmd `TestStorageUploadsAtTheConfiguredConcurrency` (at most 2 PUTs at a time) |
| app-core: F1 remainder, `mkdirOwned` refuses a symlink | done (see F1) | runner `TestMirrorParentsStayRoot` |
| app-core: tool setup HOME under `LUNAFOLD_PROVIDER=local` | deferred. It only matters for a local runner with the real agent (developer runs); the harness runs the test agent and skips tool setup (N4a). A2 has no accessor for `AgentHome`, so the wiring cannot be tested yet (request 2 below) | none |
| machine: `mkdirOwned` must leave existing parents alone | already true: it chowns only HOME, the config dir and the space roots | runner `TestMirrorParentsStayRoot` |

### Found in this phase

| Item | Status | Test |
|---|---|---|
| `DaemonStatus.spaces[].lastSyncAt` was always null. decisions-device A1 #2 has it come from A1's `Report` (found by the smoke run) | done: `node.Components.LastSyncAt`, wired to `(*lfsync.Syncer).Report` | node `TestStatusCarriesLastSyncAt`; cmd `TestLastSyncAtComesFromTheSyncReport` (real A1 Syncer); the smoke test checks the field is non-null |
| `TestSpawnLogName` flaked: TempDir cleanup ran while the create still wrote its record | fixed in the test: it waits for the session's `session.register` | 30 runs at `-race` |
| CLI message "build with -tags lunafold_wire" | removed. Message only, no behaviour change, so no test (a string-equality test would be tautological) | none |

## Decisions

1. Space too large on the machine. A1 decides on its initial listing: it pauses the space with `space_too_large`
   and reports `LastError` code `insufficient_storage`. The runner's `SpaceCheck` maps that status to
   `engine.SpaceTooLarge`. The engine checks it at acquire and again while it waits for the space, because A1 may
   decide only after the grant. Result: `session.error` (`insufficient_storage`, `limitName`
   `machineSpaceMaxPercent`, `spaceId`) and a release with the granted continuation.
2. Agent paths on the machine. A2's adapter takes HOME, config dir and temp root when it is built. On the first
   mirror welcome the runner rebuilds the node with the agent's paths. After set-up, the HOME stays the same until
   the next start, because agent state lives there.
3. A `/.fly` lock failure is fatal only as root with `LUNAFOLD_PROVIDER=fly`. Elsewhere it is a warning.
4. `lunafold version` skips the test-hook validation: the harness probes the binary before its environment is
   complete.
5. `lastSyncAt` is passed as an optional component (`node.Components.LastSyncAt`), not a seam change, as
   decisions-device A1 #2 says.
6. N7: only a daemon started with `LUNAFOLD_TEST_HOOKS=1` gets the switch. The HTTP side flips before the socket in
   both directions, so the reconnect dial goes through.

## Requests to other areas

1. contracts: `GuardRejectRequest` exists in Go (`app/internal/contract/config.go`) and in config.md §3 (line 89).
   It is missing from the schema and TypeScript:
   - add `"GuardRejectRequest": { "type": "object", "required": ["confirmationId"], "properties": {
     "confirmationId": { "type": "string", "minLength": 1 } }, "unevaluatedProperties": false }` to
     `contracts/schema/config.json` `$defs`;
   - add the matching `GuardRejectRequest` interface to `contracts/ts/src`;
   - add `"config/GuardRejectRequest": ctor[GuardRejectRequest](),` to `app/internal/contract/conformance_test.go`.
     Do it in the same change as the schema: it fails until the def exists.
2. app-core (A2 `internal/agents/claude`): add `func (a *Adapter) AgentHome() string { return a.opts.AgentHome }`.
   Then app-runtime (phase 3):
   - add `AgentHome string` to `node.AdapterOptions` and `node.Config`;
   - the runner sets it to the layout's `Profile.Home` when `LUNAFOLD_PROVIDER=local`, "" otherwise (A2 default
     `/home/luna`);
   - `cmd/lunafold/wire.go` passes it as `claude.Options.AgentHome`.

   Tests: cmd, via the accessor; runner, via `recordAdapters` on the local rig.
3. ci (Makefile):
   - lines 28-30 (the comment and the `WIRE_TAG` grep) are dead: no file in `app/cmd/lunafold` carries
     `//go:build lunafold_wire` any more. Drop them and the `$(if $(WIRE_TAG),...)` line of `app-test`, or leave them
     as a harmless no-op.
   - The machine's request 1d to contracts (machine.md §1.1 "with `-tags lunafold_wire` while a file ... carries
     that constraint") is moot for the same reason.

## Contract changes beyond phase 1

- `app/internal/contract/config.go`: added `GuardRejectRequest { ConfirmationID string json:"confirmationId" }`.
  Additive; it is the body of control `POST /v1/sync/reject` (config.md §3).

## Test results (final, 2026-12-17 08:12)

- `make app`: exit 0. That is fmt, vet (darwin, darwin + `lunafold_tray`, linux, linux + `lunafold_tray`),
  `go test -race -count=1 ./...` (24 packages ok, `internal/sync` included) and `go build ./...`.
- `go test -race -count=1 ./internal/runtime/... ./cmd/lunafold/... ./internal/contract/...`: all ok.
- Repeated runs, all ok:
  - `go test -race -count=5 ./internal/runtime/runner ./internal/runtime/wrapper`;
  - the tests of this phase at `-count=10`;
  - `TestSpawnLogName` at `-count=30`.
- Linux arm64 test binaries of all 18 packages: all PASS, run as root (uid 0) in `golang:1.27.5`
  (`docker run --rm --network none`, container `lunafold-int-app-runtime-verify`; removed, no image built). This
  includes the root-only `TestNotDumpable` and `TestMirrorDirsBelongToLuna`.
- `gofmt -l`: clean. `go vet` (darwin, darwin + tray, linux, linux + tray, `-tags lunafold_wire`): clean.
  `go mod tidy -diff`: no change.
- Builds:
  - darwin/arm64 and darwin/amd64: `CGO_ENABLED=1 -tags lunafold_tray`;
  - linux/arm64 and linux/amd64: `CGO_ENABLED=0`;
  - all four ok.
- Smoke run: `<scratch>/smoke/smoke.test.ts`, run with `e2e/node_modules/.bin/vitest run --root <scratch>/smoke`.
  It uses the e2e harness library read-only and writes nothing under `e2e/`. Steps:
  - the router runs under `wrangler dev`: local mode, https with the harness test CA, `127.0.0.1:18310`, inspector
    18311, `--persist-to` under scratch;
  - bootstrap, setup code and passkey registration through the phone client;
  - `lunafold daemon` (this tree's binary) starts in a temporary HOME, with the test secret store and test CA hooks
    and the fake ACP agent;
  - hello/welcome: `GET /v1/ws/device` 101, the daemon reports the router connected, the router shows the laptop
    `online`;
  - one sync round: a file written into the space → `blobs/missing`, PUT blob, commit; the phone's tree lists it and
    its download matches; the daemon reports `lastSyncAt`;
  - graceful shutdown: the daemon exits 0, the router stops; nothing is left on ports 18300-18399 and no
    workerd/wrangler/lunafold process remains.

  Result: passed (3.5 s).
