# Integration phase 2: app-core (A1 sync, A2 agent state, Claude adapter, fake ACP agent)

Owner: integration agent `app-core`. Paths: `app/internal/sync/`, `app/internal/agentstate/`,
`app/internal/agents/claude/`, `app/cmd/fake-acp-agent/`, this report. Ports 18100–18299 (none used). Scratch:
`/private/tmp/claude-501/s/853416228596/scratchpad/integrate/app-core/`.

Status: DONE except the items marked deferred.

## Plan

1. Compile against the phase-1 seams first (the app-runtime agent wires against them).
2. worklist-device.md app-core 1–12, worklist-router.md C1–C3, worklist-machine.md app-core 1–2.
3. security-device.md F1–F6: confirm each with a failing test, then fix.
4. harness.md "Needs from components" for app-core (read at start and end: only B0).
5. Conformance (README §6.9), gofmt, vet, race tests, `make app`.

Every new test below was checked to fail without its change: the agentstate, claude and sync changes were reverted
one by one in a copy of `app/` (`scratchpad/integrate/app-core/verify/`), and the F2/F5 tests were run against the
pre-fix tree of the security phase (`verify2/`). All of them failed there. Two tests only fail to compile without
their change: `TestRootMissingGuardOnTheSeam` (needs `Guards()`) and the seam compile checks.

## Items

### worklist-device.md, app-core

| # | Item | Status | Test |
|---|---|---|---|
| 1 | Flush first paths | done. `Flush(ctx, ns, first...)`: changes at, under or above a first path (whole `.git` when the path is inside it; folded in case-insensitive spaces) go out first, the rest after in the usual phase order. Paths are cleaned; `..`, absolute and invalid ones are ignored | `TestFlushCommitsFirstPathsFirst` (sync/integrate_sync_test.go) |
| 2 | Warnings and guards | done. `Syncer.Warnings()` (adds `spaceId` to details when absent), `Syncer.Guards()`; a held router guard keeps its own reason | `TestWarningsAndGuardsOnTheSeam` (all four reasons, schema check of `LocalGuard`), `TestRootMissingGuardOnTheSeam` |
| 3 | Sync overrides | done. `New` applies `deps.Overrides` (`fileSyncDebounceMs`, `fullRescanIntervalS`, `uploadConcurrency`, also for downloads); explicit `NewWithOptions` options win | `TestNewUsesOverrides` |
| 4 | `var _ contract.Syncer` | done (sync/syncer.go) | compile |
| 5 | No space-too-large stall | done. ENOSPC/EDQUOT on a blob write: `Apply` and `WaitApplied` return `insufficient_storage` `{spaceId, limitName: machineSpaceMaxPercent}` (limitName on machines) at once; the next apply retries | `TestApplyFailsFastOnENOSPC` |
| 6 | Unwrapped terminal registration | done. `Adapter.Attachment` falls back to the live registry: a live pid whose entry is not an SDK process (`entrypoint` `sdk-*`, which includes Lunafold's own ACP agent) → `{kind: tui, wrapped: false, pid}`; the runtime's wrapper registry still marks wrapped TUIs. This is the state in which `EnsureSingleWriter` answers `open_in_terminal` | `TestRegistrationsReportUnwrappedTerminal` (agentstate/registrations_test.go: own pid, SDK entrypoint, dead pid) |
| 7 | `ContinuationPrompt(ctx, sessionID, c)` | done; `ContinuationPromptForSession` removed | `TestContinuationPrompt` (through the seam) |
| 8 | `Resolve(sessionID, toolCallID, "terminal")` | already done in A2 code | `TestHookPermissionRelay` asserts `toolu_7:terminal` |
| 9 | Agent overrides | done. `transcriptSyncDebounceMs` drives the background loop and the handoff wait's re-pull; `uploadConcurrency` bounds parallel chunk downloads (`download`). Blob uploads go through `Storage.PutBlobs`, whose concurrency is the storage client's (request below) | `TestAgentStateUsesOverrides` (agentstate/overrides_test.go: loop, handoff wait, downloads) |
| 10 | Seam compile checks | done (`_ contract.AgentStateSync`, `_ contract.ToolSetup`) | compile |
| 11 | npm flags | done, with worklist-machine 1 | `TestSetupToolsOnTheMachine` |
| 12 | Stricter `fakes.Storage` | done. All sync, agentstate and claude tests pass against it. Removed from the sync harness: the `neverSyncOverride` bridge and the `not_found` message fallback (the fake sends `details.path`). `TestSyncRefusesUnsafeRemotePaths` now has the harness serve hostile paths in `changes`/`index`, since the fake refuses them at commit | sync, agentstate, claude suites |

### worklist-router.md, app-core

| # | Status | Test |
|---|---|---|
| C1 folded rules | done. Never-synced, protected and settings-secret checks fold case when the space is `caseInsensitive` or the local filesystem folds (APFS default, F3) | `TestFoldedNeverSyncedRules`, `TestFoldedProtectedPathsNeedReview`, `TestFoldedSettingsSecretCheck` |
| C2 guard reasons | done | `TestSyncMassDeleteGuardConfirmed` (`client_batch_threshold`), `TestWarningsAndGuardsOnTheSeam` |
| C3 fakes parity | not mine (fakes owner); my suites run against the result | — |

### worklist-machine.md, app-core

| # | Status | Test |
|---|---|---|
| 1 tool setup | done. npm gets `contract.MachineNpmConfigArgs()`. The environment of npm and of `machine-setup.sh` is only `PATH=<runner PATH>:<ToolDataDir>/npm-global/bin`, `HOME=<AgentHome>`, `LANG` when set and the proxy and CA variables `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` (each in either case) and `NODE_EXTRA_CA_CERTS` when set (`contract.NpmPassthrough`), plus for npm `npm_config_prefix` and `npm_config_cache=<AgentHome>/.npm`. New option `claude.Options.AgentHome` (default `/home/luna`) | `TestSetupToolsOnTheMachine` (argv; env of both; no `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `LUNAFOLD_*`, `FLY_*`, `HOME=/root`) |
| 2 agents' PATH | done (machine role only) | `TestAgentEnvMachine` (`/usr/bin:/data/npm-global/bin`), `TestAgentEnvLaptop` unchanged |

### security-device.md

| ID | Status | Test |
|---|---|---|
| F1 | confirmed (the scratch tests and mine fail on the old code), fixed in sync. Machine roots open strictly: per component with `O_NOFOLLOW`, following only a symlink owned by root in a root-owned directory that group and others cannot write. A swapped root pauses the space (`paused_root_missing`) with `unsafe_path`; nothing is read or written there | `TestMachineDoesNotFollowASymlinkedRoot`, `TestMachineDoesNotWriteThroughASymlinkedParent` |
| F2 | confirmed (both tests fail on the pre-fix tree), fixed. Every agentstate read, write, delete and rename of a device path goes through `sync.ConfinedDir`, rooted at the adapter's `DeviceRoots()` (config dir, temp root, `~/.lunafold`, the global config's directory). It opens per component without following symlinks (strict roots on the machine) and replaces files by temp file + rename (0600/0700, dirs 0700). A refused path is skipped with `unsafe_path {path: <tokenized device path>}`. Shared deletes run before puts, and a file or symlink that became a remote directory is deleted first. The transcript append stays in place as state.md §15.4 says, but the file is opened `O_NOFOLLOW` below a no-follow parent and refused when it has other hard links (contract question below) | `TestSharedSymlinkCannotEscapeConfigDir`, `TestMachineSkipsSymlinkedAgentDirs` (agentstate/security_test.go) |
| F3 | confirmed, fixed with C1 | C1 tests |
| F4 | confirmed, fixed. A laptop that loses the git-authority race still holds a machine's protected `.git` file (`config`, `info/**`) for review | `TestGitAuthorityLoserStillReviewsProtectedFiles` |
| F5 | confirmed, fixed. Tokenize escapes every `@@LF_` (§15.2 step 1). Stored bytes the device did not change are carried by the transcript mirror. `TestTokenizeStringRules` now expects unknown tokens escaped | `TestTokenizeEscapesEveryMarker` |
| F6 | confirmed by the test (the old env passed credentials, `LUNAFOLD_*`, `FLY_*`, `HOME=/root`), fixed by worklist-machine 1 | `TestSetupToolsOnTheMachine` |
| Phase-2 note: chown to luna | deferred. It is not a worklist item, and it touches every entry the root runner creates, in sync and in agentstate. Design for whoever takes it: when euid is 0, give new entries the owner of the confined root (space root, luna's config dir) with `fchown` on the temp fd and `fchownat(AT_SYMLINK_NOFOLLOW)` on the parent handle, in `localFS.writeFile`/`writeSymlink`/`openDir(create)`. The hook is one place, so both packages get it. Today, files the root runner materializes stay root-owned (pre-existing) | — |

Also fixed, found by the new test of item 12: with a guard held, a directory delete went out in the free commit while
its children waited. The commit then failed with `dir_not_empty` and the whole tree was re-downloaded. Now a directory
delete waits while a held guard covers paths below it. Test: `TestHugeDirectoryDeleteThroughTheStore` (10,005 files;
skipped with `-short`).

### harness.md

- B0 (`app/` builds): see test results.

### Conformance (README §6.9)

- Sync path rules call `contract.IsNeverSyncedIn`/`IsProtectedIn` (PathRules conformance in contract/pathrules_test.go).
- Agent state: `TestNeverSyncedToolCallsFollowPathRules` (PathRules.json) and `TestEncVectors` (EncVectors.json) pass.

## Requests to other areas

- **app-runtime**
  - Blob upload concurrency: add `UploadConcurrency int` to `node.StorageOptions`, set from
    `cfg.Overrides.UploadConcurrency`, and pass it in `cmd/lunafold/wire.go` to
    `lfsync.StorageOptions.UploadConcurrency`. A1's `New` covers downloads; PUTs run in the storage client.
  - F1 remainder: `runner/paths.go` `mkdirOwned` must `Lstat` a space root and refuse a symlink. It does today
    `os.Mkdir` + `os.Lchown`, and an existing symlink passes.
  - Tool setup HOME: the machine adapter is built with `claude.NewAdapter`, so `AgentHome` is `/home/luna`. Under
    `LUNAFOLD_PROVIDER=local`, build it through `Components.AgentAdapter` with `claude.Options{AgentHome: <profile
    home>, ...}` (N4 already skips tool setup under `LUNAFOLD_ACP_AGENT_COMMAND`).
  - Already consumable: `Syncer.Warnings()`/`Guards()`, `Flush(ctx, ns, first...)`, and `insufficient_storage`
    `{limitName: machineSpaceMaxPercent, spaceId}` from `Apply`/`WaitApplied` (pause `space_too_large`).
    `Registrations` reports the unwrapped terminal for the S6 register-then-release step.
- **machine**: Dockerfile:92 creates `/work` and `/Users` luna-owned. Make them root-owned 0755 (only space roots
  luna's), so the agent cannot rename a space root's directory entry (F1 precondition).
- **contracts**
  - state.md §15.4 (materialize: append only the new lines in place) conflicts with §5.4 (devices never open an
    existing path for writing), which applies to the runner. I kept §15.4 with a no-follow, single-link open. Please
    pick one rule.
  - C1 folds on the space flag only; F3 needs the local filesystem's folding too (a case-sensitive space on APFS).
    Implemented as "space caseInsensitive OR filesystem folds". Please state it in state.md §5.
  - Note in files-api.md §warnings: sync warnings carry `details.spaceId`; agent-state `unsafe_path` carries the
    tokenized device path.
- **fakes owner (C3)**: nothing further.

## Contract changes beyond phase 1

None: contracts and `app/internal/contract` were not edited. The worklists changed these exported signatures:
`Syncer.Flush`, `Adapter.ContinuationPrompt`, and `ContinuationPromptForSession` was removed. New exported API in my
packages:

- sync: `ConfinedDir`, `OpenConfinedDir`, `IsUnsafePath`
- agentstate: `DeviceRooter`
- claude: `Options.AgentHome`, `LiveSession.Entrypoint`, `Adapter.DeviceRoots`

## Test results

Final run, 2026-12-17:

- `make app`: exit 0. That is gofmt, vet for darwin and linux with and without `lunafold_tray`,
  `go test -race -count=1 ./...` (24 packages ok, among them `internal/sync` 37.4 s, `internal/agentstate` 20.0 s,
  `internal/agents/claude` 8.9 s, `cmd/fake-acp-agent` 3.1 s, and the `internal/runtime/...` packages that use
  `fakes.Storage`), and `go build ./...`.
- `FAKE_ACP_TEST_BUILD_FLAGS=-race go test -race -count=1 ./cmd/fake-acp-agent/`: ok.
- `go vet -tags 'lunafold_wire lunafold_tray'` of my packages for darwin and linux: clean.
- `CGO_ENABLED=0 GOOS=linux go build ./...`: ok.
- A data race in my first version of `TestApplyFailsFastOnENOSPC` (it swapped the package writer while engines ran) is
  fixed: the writer is wrapped once in `init` and toggled atomically.
