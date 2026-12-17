# Device-domain worklist (settle-device, integration phase 1)

Code changes that follow from [decisions-device.md](decisions-device.md). Each item names the decision (S#, report #),
the exact change and the test that proves it (the test fails without the change). The contract side (Go seams, fakes,
schemas, prose) is already done; the code below does not compile against the new seams until the app-core and
app-runtime items are done, so those two areas go first and together.

## app-core (A1 `app/internal/sync`, A2 `app/internal/agentstate`, `app/internal/agents/claude`)

1. **Flush first paths** (S9, A1 #5). `func (s *Syncer) Flush(ctx context.Context, ns string, first ...string) (int64,
   error)`: pending changes at or under a `first` path (namespace-relative) go out in the first commits, the rest after
   them in the usual phase order. Test `TestFlushCommitsFirstPathsFirst`: queue more than `commitMaxChanges` changes,
   flush with `first = [p]` where `p` sorts last; the first commit seen by the fake storage contains `p`.
2. **Warnings and guards** (S10, A1 #2, #6). `func (s *Syncer) Warnings() []contract.Warning` and `Guards()
   []contract.LocalGuard`, from the data `Report()` already holds; a router-held guard keeps its own reason
   (`server_threshold`, `client_batch_threshold`, `mass_change`, `recent_other_writer`), not `batch_threshold`. Test
   `TestWarningsAndGuardsOnTheSeam`: an `invalid_name` file and a router guard with reason `mass_change` appear in
   `Warnings()` and `Guards()` with that reason.
3. **Overrides** (S13, A1 #4). `New(deps)` takes `deps.Overrides` (`FileSyncDebounceMs`, `FullRescanIntervalS`,
   `UploadConcurrency`; downloads use `UploadConcurrency` too); nil fields keep the defaults. `NewWithOptions` stays for
   tests. Test `TestNewUsesOverrides`: `Overrides.FileSyncDebounceMs = 50` → a change is committed after 50 ms, not the
   default.
4. **`var _ contract.Syncer = (*Syncer)(nil)`** in `app/internal/sync` (compile check for 1–2 and the existing
   `PendingPaths`/`DownloadedBytes`).
5. **No space too large stall** (B1 #21). `Apply` and `WaitApplied` return `insufficient_storage` (details `{limitName:
   machineSpaceMaxPercent, spaceId}`) at once when a blob write fails with `ENOSPC`, instead of retrying until the stall
   timer. Test `TestApplyFailsFastOnENOSPC` (fault-injected writer).
6. **Unwrapped terminal registration** (S6, A3 #9/#26). `Registrations` (and the `open_in_terminal` result of
   `EnsureSingleWriter`) report a session whose `<cfg>/sessions/*.json` names a live pid as `attached {kind: tui, wrapped:
   false, pid}`. Test `TestRegistrationsReportUnwrappedTerminal`: a sessions file naming the test's own pid →
   `attached.wrapped == false`, `attached.pid == os.Getpid()`; a dead pid → `attached == nil`.
7. **`ContinuationPrompt(ctx, sessionID, c)`** (S12, A2 #7). Rename `ContinuationPromptForSession` to the seam method;
   `var _ contract.AgentAdapter = (*Adapter)(nil)`. Test: `TestContinuationPrompt` calls the seam method and finds the
   stopped-subagents sentence (handoff.md §11 rule 9) for a session with a stopped subagent.
8. **`PermissionRelay.Resolve(sessionID, toolCallID, by)`** (S11, A2 #5). The hook handler passes `by = "terminal"`.
   Test: `TestHookPermissionRelay` asserts the fake relay recorded `"<tool_use_id>:terminal"`.
9. **Agent overrides** (S13). `agentstate.New` takes `AgentDeps.Overrides.TranscriptSyncDebounceMs` and
   `UploadConcurrency`. Test `TestAgentStateUsesOverrides`: debounce 50 ms → transcript upload after 50 ms.
10. **Seam compile checks** (S14, S10, S15). `var _ contract.AgentStateSync = (*Sync)(nil)` (now includes `Stopped`,
    `Warnings`); `var _ contract.ToolSetup = (*Adapter)(nil)`.
11. **npm flags** (S16, C1 #3). `tooling.go:183`: replace `"--userconfig", "/dev/null", "--globalconfig", "/dev/null"`
    with `contract.MachineNpmConfigArgs()...`. Test: `TestSetupToolsOnTheMachine` asserts the argv contains
    `--globalconfig /opt/lunafold/empty.npmrc`.
12. **Stricter `fakes.Storage`** (A1 #11/#22, A2 #31). Once 1–11 compile, run every test that uses `fakes.Storage`
    (`internal/sync`, `internal/agentstate`, `internal/agents/claude`, `internal/runtime/...`): the fake now refuses
    invalid paths (§5.1), never-synced names in `agt_` namespaces, and commits over `commitMaxAffectedEntries`, and
    folds case only in spaces left case-insensitive (`SetCaseInsensitive`). Remove the A1 harness bridges
    (`harness_test.go`) for what the fake now models (`not_found` details, case-insensitive matching, affected cap).

## app-runtime (A3 `app/internal/runtime`, `app/cmd/lunafold`)

1. **Release ack result** (S3). `lease.release` accepts an ack with `result` missing, `null` or `{}` as not stale and
   `{stale: true}` as stale. Test `TestReleaseAcceptsEmptyResult`: fake router acks without result → release returns
   nil.
2. **Flush paths and pendingPaths** (S8, S9). `engine/handoff.go:260` and `:460` call `Flush(ctx, spaceID, touched...)`
   with the cut turn's touched space paths; `continuation.pendingPaths` = first 100 of (touched paths when the flush did
   not finish) ∪ `Syncer.PendingPaths(spaceID)`, sorted; `spaceComplete: false` only when the flush did not finish.
   Tests `TestReleaseFlushesTouchedPathsFirst` (`fakes.Syncer.FlushFirst`) and `TestReleasePendingPathsIncludeConflictCopies`
   (`SetPending` → paths in the continuation, `spaceComplete` absent).
3. **Stall check** (S7). In `waitSpace`, progress = growth of `AppliedSeq` or of `DownloadedBytes`; `sync_timeout` only
   after `handoffSyncStallMs` with neither. Test `TestSyncStallCountsDownloadedBytes`: applied seq fixed, downloaded
   bytes growing every half stall interval → no `sync_timeout`; both fixed → `sync_timeout`.
4. **Unwrapped terminal** (S6). On `open_in_terminal` from the adapter: send `session.register` with the `attached`
   from `Registrations`, then `lease.release` with the granted continuation. Test `TestOpenInTerminalRegistersBeforeRelease`:
   the fake router sees `session.register` (`attached.wrapped: false`) before `lease.release`.
5. **Status merge** (S10). `device.status` warnings and `DaemonStatus` include `Syncer.Warnings()` and
   `AgentStateSync.Warnings()`; `sync.guards` includes `Syncer.Guards()`. Test `TestDeviceStatusMergesComponentWarnings`
   (fakes `WarningsValue`, `GuardsValue`).
6. **Permission relay** (S11). `Resolve(sessionID, toolCallID, by)` matches the open `Ask` whose
   `toolCall.toolCallId` equals `toolCallID` (`""` = every open ask of the session) and emits `permission.resolved
   {requestId: <its per_ id>, outcome: {outcome: cancelled}, by}`; no match → `unknown_request`. Test
   `TestResolveMatchesToolCallID`.
7. **Continuation prompt** (S12). `engine/hooks.go:290`, `turns.go:163`, `turns.go:603` call
   `ContinuationPrompt(ctx, sessionID, c)`. Test: a stub adapter records the session id it was given.
8. **Wiring** (S13, S14, S15, A2 #6). `cmd/lunafold/wire.go`: `SyncDeps.Overrides` and `AgentDeps.Overrides` =
   `cfg.Overrides`; `SpawnOptions.LogName` = `agent-<sessionId>.log` (or `agent-<requestId>.log` for
   `session.create`); at shutdown cancel the agent-state ctx and wait on `Stopped()` (nil → skip); the runner calls
   `SetupTools` once after the first `SyncConfig` when the adapter implements `contract.ToolSetup` and adds its warnings
   to `device.status`. Tests: `TestShutdownWaitsForAgentState`, `TestRunnerSetsUpToolsOnce`, `TestSpawnLogName`.
9. **npm flags** (S16). `runner/claude.go:171-172` use `contract.MachineNpmConfigArgs()`. Test: the install argv
   contains `--globalconfig /opt/lunafold/empty.npmrc`.
10. **Dark wake** (S17). Replace the local `power.DarkWake` by `contract.PowerDarkWake`. Test: the existing dark-wake
    test asserts the contract constant.
11. **Space too large** (B1 #21). The machine runner, before materializing a space for a grant, compares the space's
    size with `machineSpaceMaxPercent` of the `/data` volume (statfs); over it, or on `insufficient_storage` from
    `Apply`, it emits `session.error {code: insufficient_storage, retryable: false, details: {limitName:
    machineSpaceMaxPercent, spaceId}}` and releases with the granted continuation. Test `TestSpaceTooLargeReleases`.
12. **Agent PATH** (C1 #9). Machine agents get `PATH` + `:/data/npm-global/bin`; the runner's own `PATH` is unchanged.
    Test: the spawn env of a machine agent ends with `:/data/npm-global/bin`.
13. **Remove the `lunafold_wire` tag** (A3 note) once 1–12 compile: delete `cmd/lunafold/wire_stub.go` and the build
    line of `wire.go`. Test: `go build ./cmd/lunafold` without tags, and a daemon start test that no longer fails with
    `invalid_state` "components are not wired".

## router (B1 `router/src/control`)

1. **Laptop shutdown** (S1). `ws.ts`: accept `presence.sleeping {reason: shutdown}` from a laptop and handle it like
   `system_sleep`. Test: laptop sends it → ack (no `forbidden`), the laptop is not awake, its sessions start
   laptop→cloud.
2. **Metadata sessions** (S5). In the desired-runner evaluation, a session with `stateSync = metadata` whose laptop is
   online gets `session.upload_request {scope: resume}` once per need and no machine grant (start the machine
   meanwhile) until that laptop registers the session with `stateSync ≠ metadata`; an `error` answer or the laptop
   offline → `paused(state_unavailable)`; retry re-sends. Tests: no `lease.granted` to the machine before the
   re-register, one after; error answer → `paused(state_unavailable)`; retry → a second `session.upload_request`.
3. **Stale terminal pause** (S6). Derive `paused(open_in_stale_terminal)` when the desired runner is the home laptop,
   `attached.wrapped = false`, and the laptop holds no `tui` lease of the session; re-evaluate when the attachment
   changes. Tests: register with `attached {wrapped: false}` + needs runner → paused, no grant; attachment cleared →
   grant to the laptop; retry → `409 invalid_state`.
4. **Prompt delivery** (S20). `session.prompt` only for an `active` `acp` lease (or `tui` with a wrapper capability
   `prompt_injection`). Test: a `tui` lease with a queued prompt → no `session.prompt` sent.
5. **Snapshot marker** (S19). `sessions.ts snapshot()`: every snapshot page carries `snapshot: {done: false}`, the last
   `{done: true}` (an empty snapshot is one page `{sessions: [], removed: [], snapshot: {done: true}}`); live changes
   carry none. Test: 2.5 pages of sessions → `done` false, false, true.
6. **Retry eligibility** (B2 #8). `retry()` accepts `error` and `paused` with `machine_start_failed`, `input_timeout`,
   `agent_auth_failed`, `space_too_large`, `state_unavailable` (the latter re-sends the upload request); other states
   → `409 invalid_state`. Test: table over all reasons.
7. **Space too large** (B1 #21). A holder's `session.error` with code `insufficient_storage` and `details.limitName =
   machineSpaceMaxPercent` sets the sticky `paused(space_too_large)` instead of `error`; owner retry or a mode change
   clears it. Test: event in → state `paused`, reason `space_too_large`; retry → `handoff`.
8. **Never-synced in agent namespaces** (A2 #31). The never-synced check of `files/commit.ts checkSpaceRules` also runs
   for `agt_` commits (no override there): `never_synced_path`. Test: commit `config/.env` to `agt_claude` → refused.
9. **Protected paths in recursive changes** (B3 #3). Check every entry of a recursive delete, move or copy against the
   protected rules, not just the change's path. Test: recursive delete of a directory holding a protected file →
   held for review / refused as for a direct delete.
10. **Case-insensitive rules** (B3 #10). In a space with `caseInsensitive: true` match never-synced and protected rules
    on the lower-cased path. Test: `.ENV` refused in such a space, accepted in a case-sensitive one.

## web (B2 `router/web`)

1. **Snapshot marker** (S19). Collect the ids of snapshot pages; on `snapshot.done = true` drop held sessions that no
   page listed. Test: a session held before reconnect and missing from the new snapshot disappears.
2. **Retry button** (B2 #8). Offer Retry only for `error` and the five paused reasons of router item 6. Test: no Retry
   for `paused(open_in_stale_terminal)` or `paused(laptop_away)`.

## machine (C1)

None: `/opt/lunafold/empty.npmrc` and `contract.MachineNpmConfigArgs()` exist (machine.md §1.2); the agent `PATH` is
app-runtime item 12.

## setup (C2)

None from this domain.

## Owner decisions

- Run the real-CLI check of A2 #4/#11 (hook matchers StopFailure, Interrupt, SessionEnd; mode record field names) with
  Claude Code 2.1.347.
- Token rotation trigger for the laptop daemon, and whether the laptop CLI rotates machine tokens (auth.md).
- iOS "Open in app" via the WebDAV File Provider; image prompts (COULD) in v1; admin-token request purpose on the
  approve screen.
