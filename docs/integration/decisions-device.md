# Device-domain decisions (settle-device, integration phase 1)

Scope: `contracts/state.md`, `agents.md`, `handoff.md`, `modes.md`, `stream.md`; schemas `state.json`, `agents.json`,
`stream.json` and their examples; Go `app/internal/contract/{state,agents,stream,events,messages,seams,deps}.go` and
`fakes/`; the declarations of those schemas in `contracts/ts/src/index.ts`. Code work follows in
[worklist-device.md](worklist-device.md).

Rule used: the contract's intent decides. A builder's choice that is implemented and tested is kept and written into the
contract; where two components disagree, one side is named to change. Product, money, account and legal questions are
listed as owner decisions, not decided.

## Status

- Done: seam audit; every decision below; Go seams (`seams.go`, `deps.go`), Go types (`stream.go`, `messages.go`), fakes
  (`fakes/agents.go` for the changed seams, `fakes/storage.go` for A1 #11/#22 and A2 #31, test
  `fakes/storage_gaps_test.go`); `stream.json`, TS declarations, 5 new examples (`SessionsChangedMsg.snapshot`,
  `LeaseReleaseResult.current`, `CanonicalEvent.space-too-large`, `CanonicalEvent.permission-resolved-terminal`);
  prose of `modes.md`, `stream.md`, `agents.md`, `handoff.md`, `state.md`.
- Checks (2026-12-17): `make contracts-go` ok; `go test -race -count=1 ./internal/contract/...` ok; gofmt and go vet
  of `internal/contract` clean; `make contracts-ts` ok (371 tests).
- Expected break: the components do not compile against the new seams until worklist app-core 1–11 and app-runtime
  1–13 are done (`go build ./...` fails in `internal/sync`, `internal/agents/claude`, `internal/runtime/engine` and
  their dependents: `Flush`, `ContinuationPrompt`, `PermissionRelay.Resolve`, `Warnings`/`Guards`). Their tests, which
  use the stricter `fakes.Storage`, can run again only then.

## Seam audit

Both sides of every seam were read (Go seams vs. A1/A2/A3 code; router `src/control` vs. `app/internal/runtime`;
`router/web` vs. the viewer protocol).

| # | Seam | Mismatch | Decision (side that changes) | Contract change |
|---|---|---|---|---|
| S1 | device protocol | router refuses a laptop's `presence.sleeping {reason: shutdown}` with `forbidden` (`router/src/control/ws.ts`); A3 sends it on will_shutdown and SIGTERM | router changes: accept every reason from a laptop, `shutdown` handled like `system_sleep` | stream.md §5 `presence.sleeping` row |
| S2 | device protocol | late `lease.granted` ack: router sends a connection-level `error stale_epoch` without `replyTo`, details `{sessionId, currentEpoch, holderDeviceId}`; contract did not describe it; A3 handles it in `OnConnError` | keep both sides | stream.md §2 (error without `replyTo`), §11 (`holderDeviceId`); modes.md §5.4 |
| S3 | device protocol | `lease.release` ack: router sends `result: {}` (or `{stale: true}`); contract said "no result" for a normal release; A3's `CallResult` fails on a null result | router kept; contract follows it; A3 also treats a missing result as `{}` | `stream.json` `LeaseReleaseResult` (`stale` optional), Go `Stale bool omitempty`, TS `stale?: true`, example `LeaseReleaseResult.current.json`, stream.md §5 |
| S4 | device protocol | `deadlineMs` of `lease.revoke`/`device.drain`: router sends a budget (`revokeDeadlineMs` = 30000); contract wording unclear | budget in ms counted from receipt (as both sides do) | stream.md §5 rows |
| S5 | device protocol | `metadata` session: router grants the machine and sends `session.upload_request` at the same moment; the laptop's upload is then fenced (rule (c) needs `lease = null`) | router changes: send `session.upload_request {scope: resume}` first, grant no runner until the laptop re-registers with `stateSync ≠ metadata`; an error answer or the laptop offline → `paused(state_unavailable)`; owner retry re-sends | modes.md §3.2, §3.3, §4 (`wait`); stream.md §5 `session.upload_request` |
| S6 | runtime↔agent state, device protocol | CR-5 loop: A2/A3 release on `open_in_terminal`, the router never derives `open_in_stale_terminal` and grants the laptop again | A2 registers the live unwrapped terminal as `attached {kind: tui, wrapped: false, pid}`; A3 sends `session.register` before the release; router derives `paused(open_in_stale_terminal)` (desired runner = home laptop, `wrapped: false`, no `tui` lease); cleared by the attachment ending, a `tui` lease or the laptop no longer desired; not by owner retry | modes.md §3.2, §4 pseudo-code, §6 CR-5; agents.md §3.1 |
| S7 | runtime↔sync | handoff stall check counts only the applied seq: a big download looks stalled (`sync_timeout`) | seam gains `Syncer.DownloadedBytes` (A1 has it); A3 counts growth of either as progress | `seams.go` `Syncer.DownloadedBytes`, `Apply` doc |
| S8 | runtime↔sync | conflict copies and lock-blocked paths of the release flush never reach `continuation.pendingPaths` | seam gains `Syncer.PendingPaths` (A1 has it); A3 sends first 100 of (touched paths when the flush did not finish) ∪ `PendingPaths(space)`; `spaceComplete: false` only when the flush did not finish | `seams.go`; `stream.json`/Go/TS `pendingPaths` description; stream.md §7.3 |
| S9 | runtime↔sync | `Flush(ns)` cannot put the cut turn's paths first (handoff R4, CR-7; A1 #5) | `Flush(ctx, ns, first ...string)`; A1 implements, A3 passes the turn's touched paths | `seams.go` `Syncer.Flush`; fake records `FlushFirst` |
| S10 | runtime↔sync, runtime↔agent state | `device.status` lacks A1/A2 warnings and local guards (A1 #2) | `Syncer.Warnings()`, `Syncer.Guards()`, `AgentStateSync.Warnings()`; A3 merges them into `device.status` and `DaemonStatus` | `seams.go`; fakes |
| S11 | `PermissionRelay` | A2 calls `Resolve` with the toolCallId, A3 matches its own `per_` id: terminal answers never resolve (A2 #5) | `Resolve(sessionID, toolCallID, by)` matches the open `Ask` by `toolCall.toolCallId` (`""` = all of the session); A3 changes | `deps.go` `PermissionRelay`; fake; agents.md §4.3 |
| S12 | `AgentAdapter` | `ContinuationPrompt` has no session id, so the subagents sentence is missing (A2 #7) | `ContinuationPrompt(ctx, sessionID, c)`; A2 renames `ContinuationPromptForSession`; A3 updates 3 call sites | `seams.go`; fake; agents.md §3.7 |
| S13 | `SyncDeps`, `AgentDeps` | config overrides do not reach A1/A2 (A1 #4) | both gain `Overrides`; A3 passes `cfg.Overrides` | `deps.go` |
| S14 | `AgentStateSync` | no way to wait for the loop to end (A2 #34) | `Stopped() <-chan struct{}` (nil before `Start`); A3 waits on it at shutdown | `seams.go`; fake |
| S15 | runner↔adapter | tool setup has no seam (A3 open question) | optional `contract.ToolSetup{SetupTools(ctx) []Warning}`; A2's adapter has it; A3's runner calls it after the first `SyncConfig` | `seams.go`; agents.md §5 |
| S16 | machine npm | A2 `tooling.go:183` and A3 `runner/claude.go:171-172` pass `--globalconfig /dev/null`, which npm refuses (C1 #3) | both use `contract.MachineNpmConfigArgs()` (`/opt/lunafold/empty.npmrc`, already in machine.md and the image) | agents.md §5 |
| S17 | `PowerEvents` | no dark wake kind (A3 #3) | `PowerDarkWake = "dark_wake"`; A3 uses it | `seams.go` |
| S18 | `Syncer.Pause` | owner pause reason undocumented (A3 #4) | reason `user` | `seams.go` |
| S19 | viewer protocol | sessions snapshot has no end marker: archived/purged sessions stay listed after a reconnect (B2 #20) | `sessions.changed` gains optional `snapshot: ReplayInfo {done}` on snapshot pages; router sets it; page drops sessions a completed snapshot did not list | `stream.json`, Go `SessionsChangedMsg.Snapshot`, TS, example `SessionsChangedMsg.snapshot.json`, stream.md §6 |
| S20 | device protocol | router delivers `session.prompt` to `tui` leases; the device refuses (`open_in_terminal`), the router re-delivers forever | router delivers only to `acp` leases (or a wrapper with `prompt_injection`) | modes.md §7; stream.md §5 |

Other seams checked without mismatch: `Tokenizer`, `LeaseOracle`, `EventSink`, `EventKeyInfo`, `RouterClient`,
`SecretStore`, `Clock`, `LeaseRequester`, `HookHandler` (pid via ctx, A3 #8), the A1 extras `Report`, `Reviews`,
`AcceptReview`, `RejectReview`, `NewWithOptions` (laptop-only, reached through the concrete `*sync.Syncer` in
`cmd/lunafold/wire.go`; no seam needed), `OnLeaseLost` (A1 #1), close codes 4000–4503/1001, viewer messages and acks.

## A1 (sync engine)

| Item | Decision | Contract change |
|---|---|---|
| A1 #1 `OnLeaseLost` has no session id | keep: warning `lease_lost_edits {spaceId, cwd, paths}` | `seams.go` doc; files-api.md warning details (other file) |
| A1 #2 no seam output for warnings, guards, reviews, `lastSyncAt` | S10; reviews and `lastSyncAt` stay A1 extras (`Report`, `Reviews`) used by the laptop control routes | `seams.go` |
| A1 #3 pending paths, download bytes | S7, S8 | `seams.go` |
| A1 #4 overrides not in `SyncDeps` | S13; downloads use `uploadConcurrency` | `deps.go` |
| A1 #5 R4 first paths | S9 | `seams.go` |
| A1 #6 `LocalGuard.reason` lacks router guards | the enum already has `server_threshold`, `client_batch_threshold`, `mass_change`, `recent_other_writer`: A1 reports the router guard's own reason, not `batch_threshold` | none (config.json already right) |
| A1 #7 conflict refs keep the full refname | keep | state.md §12.3 |
| A1 #8 force-includes stop below an ignored parent (as git) | keep | none (state.md §10.1 already says so) |
| A1 #9 no download concurrency | keep: `uploadConcurrency` caps downloads too | config.md (other file) |
| A1 #10 `invalid_name` details `{rule}` | keep: `{rule: "maxFileBytes"}`, `{rule: <error code>}` | files-api.md warning table (other file) |
| A1 #11 `fakes.Storage` gaps | fixed: path syntax (§5.1), `not_found` with `details.path`, `neverSyncOverride` kept on entries, `SetCaseInsensitive` (default true) with case-insensitive never-synced matching, fold check on auto-created parents, never-synced names refused in agent namespaces; still not modelled: `not_git_authority`, `feed_expired` (A1's harness keeps bridging them) | `fakes/storage.go`; test `TestStorageContractGaps` |
| A1 #12 relist after `feed_expired` cannot attribute deletes | keep: such deletes of protected paths apply without review (rare; versions stay in history) | none |
| A1 #13 index objects checked for SHA-1 repos only | keep | state.md §12.3 |
| A1 #14 rule files at the first materialization | keep: trust on first use | none |
| A1 #15 updates keep `neverSyncOverride` | keep; the fake keeps the flag too | state.md §10.3; fake |
| A1 #16 sharded rows | no conflict: §1 describes the router DO | none |
| A1 #17 space commits not epoch-fenced | keep: `SyncDeps.Leases` may be ignored | `deps.go` doc |
| A1 #18 `IsNeverSynced` allocates | settle-router's file | `pathrules.go` (other file) |
| A1 #19 §8.2 vs §12.3 in `.git` | §12.3 wins inside `.git` | `seams.go` `OnLeaseLost` doc; state.md §8.2 |
| A1 #20 content-addressed objects | keep: loose objects and `objects/pack/pack-<hash>.*`; other `objects/**` follow the authority rule | state.md §12.3 |
| A1 #21 CR-16 inside `.git` | keep: lock-blocked `.git` puts stay pending, listed by `PendingPaths`, committed after `lock.changed` | `seams.go` `Flush`/`PendingPaths` docs |
| A1 #22 fake lacks `commitMaxAffectedEntries` | fix the fake (413 `too_large`) | fake |
| A1 open questions | writers missing from `GET /v1/devices` count as machines (keep); guard reasons (#6); `feed_expired` deletes (#12); trust on first use (#14); `Flush` paths (S9) | as above |

## A2 (agent adapter and agent state)

| Item | Decision | Contract change |
|---|---|---|
| A2 #1 tokenizer keeps foreign tokens, uses own paths | keep | none |
| A2 #2 secret minimum lengths (8 / 16 bytes) | keep | state.md §15.1 |
| A2 #3 detector names | keep: names are the implementation's, not part of the contract | none |
| A2 #4, #11 hook matchers and mode record fields unverified | open check against a real Claude Code release: owner action (needs the real CLI) | none |
| A2 #5 `Ask` returns no request id | S11 | `deps.go` |
| A2 #6 log name | A3 passes `LogName` | `seams.go`; agents.md §2.2 |
| A2 #7 `ContinuationPrompt` session id | S12 | `seams.go`; agents.md §3.7 |
| A2 #8 plugin JSON redactions not listed | keep | none |
| A2 #9 registration kind | keep: `tui` when attached or entrypoint `cli`, else `acp` | agents.md §3.1 |
| A2 #10 laptop env strips never-set variables | keep | agents.md §2.2 |
| A2 #12 hook handler fails open; stale detection by own epochs | keep | `deps.go` `HookHandler`; agents.md §4.3 |
| A2 #13 doctor check ids | keep (implementation's) | none |
| A2 #14 absolute `lunafold` executable | keep | `seams.go` `HookInstaller.Install` |
| A2 #15 `Start` returns at once | keep | `seams.go` |
| A2 #16 displaced transcript copies path | keep | state.md §13.4 |
| A2 #17 never-synced tool calls | keep (ACP array shape stays valid) | stream.md §8.7 |
| A2 #18 oversize event data | keep: halve previews to 256 bytes, then scalars only | stream.md §8.7 |
| A2 #19 retracts ≤ 1000 keys; no epoch in `EventKeyInfo` | keep: retract every transcript-derived key the new holder did not produce | handoff.md §11 |
| A2 #20 "no other device holds the lease" approximated | keep; no seam change (fencing protects) | none |
| A2 #21 `FlushResult.AgentSeq` | keep: this device's last commit seq, else the applied seq | `seams.go` doc |
| A2 #22 shared-class conflict copy written by the device | keep | none (state.md §8: the writer makes the copy) |
| A2 #23 unparsable config file not uploaded | keep | state.md §14 |
| A2 #24 events reconciled under the new epoch first | keep | handoff.md §11 rule 11 |
| A2 #25 lazy files after a handoff not materialized here | keep | state.md §13.3 |
| A2 #26 `Upload` for a session not written here | keep: `not_lease_holder` | `seams.go` doc |
| A2 #27 manifest through an optional generator | keep | agents.md §5 |
| A2 #28 npm prefix by `npm_config_prefix` | keep | agents.md §5 |
| A2 #29 fake agent resume path | keep | agents.md §6 |
| A2 #30 tool results: no path tokens, secret tokens yes | keep | state.md §13.2 |
| A2 #31 never-synced in agent namespaces | router and `fakes.Storage` refuse never-synced names in agent namespaces too (README §7 intent) | state.md §4.2; fake |
| A2 #32 `<deviceName>` path safety | keep: §8 reduction | state.md §13.4 |
| A2 #33 CR-30 on release and epoch change | keep | modes.md §5.5 |
| A2 #34 no Stop/Wait | S14 | `seams.go` |
| A2 open questions | lease visibility: no (A2 #20); request id and session ids: S11, S12, A2 #6; real-CLI checks: owner action | — |

## A3 (runtime)

| Item | Decision | Contract change |
|---|---|---|
| A3 #1 review control routes | keep | config.md §3 (other file) |
| A3 #2 test-only control routes | keep | config.md §3 (other file) |
| A3 #3 dark wake | S17 | `seams.go` |
| A3 #4 user sync pause | S18 | `seams.go` |
| A3 #5, #6 machine first hello, local provider variables | machine.md (third settler) | — |
| A3 #7 no uid in `SpawnOptions` | keep: fixed at adapter construction | `seams.go`; agents.md §2.2 |
| A3 #8 TUI pid | keep: `claude.WithHookCaller` | `deps.go`; agents.md §4.3 |
| A3 #9, #26 unwrapped TUIs | S6 | as S6 |
| A3 #10 auth failure in a turn | modes.md wins (no `session.error`) | agents.md §3.6 |
| A3 #11 terminal permission answer | keep: `{outcome: cancelled}`, `by: terminal` | stream.md §8.3; example `CanonicalEvent.permission-resolved-terminal.json` |
| A3 #12 notice key | keep: `notice:<turnId>` | stream.md §8.4; modes.md §11 |
| A3 #13 wrapper `local_resume` route | keep | config.md §3 (other file) |
| A3 #14 interrupt before `lease_lost` | keep | none |
| A3 #15 guard text device name | keep | none |
| A3 #16 bring-back wait | keep; name it `bringBackWaitMs` = 120000 | config.md §9 (other file) |
| A3 #17 `agent auth set --app/--machine` | keep | config.md CLI (other file) |
| A3 #18 late grant ack | S2 | as S2 |
| A3 #19 non-ErrorReason codes | keep: `internal` with `details.cause` | modes.md §3.2 |
| A3 #20 `tui` grant without a wrapper | keep: `agent_start_failed` | modes.md §3.2 |
| A3 #21 CR-3 "last turn.started" | keep: highest seq of a non-retracted `turn:*:start` key; unreadable → the prompt runs | handoff.md §11 |
| A3 #22 CR-18 continuation | keep: the granted continuation until a turn of the epoch ran to its end | modes.md §7 |
| A3 #23 oversize ephemeral | keep: dropped | stream.md §8.6 |
| A3 #24 control body limit | keep; name it `controlBodyMaxBytes` = 16777216 | config.md §9 (other file) |
| A3 #25 continuation turn ends before the first state | keep: first state `idle` still consumes it | modes.md §5.2 |
| A3 MUST CR-5 partial | completed by S6 | as S6 |
| A3 open questions | token rotation trigger: auth.md (settle-router) and owner; tool setup: S15; `inject_prompt` stays COULD | — |

## B1 (router), B2 (web page), B3 (WebDAV), C1 (image): items touching these contracts

| Item | Decision | Contract change |
|---|---|---|
| B1 #4 second device instance | newest wins + `duplicate_instance` (router) and stop after 3 consecutive `4409` (A3): both kept | modes.md §2; stream.md §1 |
| B1 #5 budget revoke reason | keep: `stop` (`turn_end` while busy, else `now`) | modes.md §11 |
| B1 #6 local grant reason | keep: `prompt` | modes.md §6 |
| B1 #7 `needsRunner` after bring-back | keep: stays true until the grant | modes.md §4 |
| B1 #8 first-grant handoff event | keep: `from: null` | modes.md §5.2 step 3 |
| B1 #9 register before the create ack | keep: activates the lease | stream.md §5 `session.create` |
| B1 #11 missing `epochs` entry | keep: `stale_epoch` | state.md §4.2 |
| B1 #12 `historyMaxVersionsPerPath` | keep: caps the listing, no pruning | state.md §7.2; config.md (other file) |
| B1 #13 root entry version | keep: `headSeq` | none (router detail) |
| B1 #14 confirmed guard commits | keep: not counted in the window | state.md §9 |
| B1 #21 `space_too_large` has no signal | machine A3 sends `session.error {code: insufficient_storage, details: {limitName: machineSpaceMaxPercent, spaceId}}` and releases with the granted continuation; router maps it to sticky `paused(space_too_large)` | modes.md §3.2; stream.md §8.3; example `CanonicalEvent.space-too-large.json` |
| B1 #23 `revokeDeadlineMs` | modes.md wins (lease treated as expired) | config.md §9 (other file) |
| B2 #3 `reset: true` | keep | none |
| B2 #4 viewer `4409` | keep: wait `reconnectMaxMs`, stop after 3 without `welcome` | stream.md §4.3 |
| B2 #5 allowed agent modes | keep: agent default + `DEFAULT_REMOTE_SESSION_MODES`, device refuses others | modes.md §6 |
| B2 #7 `hello.topics` unused | keep (both valid) | none |
| B2 #8 retry eligibility | `error`, and `paused` with `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large`, `state_unavailable`; else `409 invalid_state`; router and page change | modes.md §3.2, §3.3; files-api.md §10.7 (other file) |
| B2 #9 web writer device name | keep: the browser's device type | state.md §8 |
| B2 #16 router→viewer ids | none carry an `id` | stream.md §2 |
| B2 #17 CR-39 scope | keep: any `409 conflict` whose `current` equals the change | state.md §4.2 |
| B2 #20 snapshot end marker | S19 | as S19 |
| B3 #3 protected paths in recursive changes | router checks every entry of a recursive delete/move/copy | state.md §10.4 |
| B3 #10 path rules in case-insensitive spaces | rules match case-insensitively there | state.md §10.3–§10.4; `pathrules.go` (other file) |
| C1 #3 npm config flags | S16 | agents.md §5 |
| C1 #9 agent `PATH` | `:/data/npm-global/bin` for agents only | agents.md §2.2 |

Not in this domain (settle-router or the machine settler): B1 #1–#3, #10, #15–#20, #22, #24–#26; B2 #1, #2, #6,
#10–#15, #18, #19; B3 other items; C1 other items; C2; router-scaffold.

## Changes needed in other contract files

1. **files-api.md §10.7** (retry), replace the eligibility sentence with: "Retry is accepted for state `error` and for
   `paused` with reason `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large` or
   `state_unavailable` (modes.md §3.3; `state_unavailable` sends `session.upload_request` again). Any other state or
   reason answers `409 invalid_state`."
2. **files-api.md, warning table** (§3.2): `lease_lost_edits` details `{spaceId, cwd, paths}`; `invalid_name` details
   add `{rule: "maxFileBytes"}` for a file over `maxFileBytes` and `{rule: <error code>}` for a path the router refused.
3. **config.md §3** (control socket), add rows: "`GET /v1/review` → the review items of every space; `POST /v1/review
   {namespace, path, accept: bool}` → accept or reject one (`lunafold review`)"; "`POST /v1/test/power {event:
   will_sleep|will_shutdown|did_wake|dark_wake}` and `POST /v1/test/network {online: bool}`: only when the daemon runs
   with `LUNAFOLD_TEST_HOOKS=1` (e2e)"; "`POST /v1/wrapper` with `sessionId`: the daemon asks `lease.request {reason:
   local_resume}`; `lease_held`/`mode_forbids` come back as the error body; `session_not_found` lets the wrapper start".
4. **config.md §9** (limits), add: "`controlBodyMaxBytes` = 16777216: control socket request body cap (hooks fail open
   above it)"; "`bringBackWaitMs` = 120000: how long `lunafold claude` waits (polling the lease every 1 s) for a
   bring-back to hand the session to the laptop". Change: "`revokeDeadlineMs`: budget in ms from the receipt of
   `lease.revoke {when: now}`; when it runs out the router treats the lease as expired (modes.md §5.6)";
   "`historyMaxVersionsPerPath`: caps the versions listed per path; stored versions are not pruned by it";
   "`uploadConcurrency`: also caps parallel blob downloads".
5. **config.md CLI**: "`lunafold agent auth set` for Fly takes `--app <app> --machine <id>` (`--mint` runs `fly tokens
   create deploy -a <app> --expiry 1h`); for an own machine `--ssh [user@]host [--dir DIR]`; `--now` restarts".
6. **`app/internal/contract/pathrules.go`**: in a space with `caseInsensitive: true`, `IsNeverSynced` and the protected
   rules match on the lower-cased path (never-synced patterns are lower-case ASCII); `IsNeverSynced` walks segments
   without `strings.Split` (no allocation per call; A1 #18).

## Owner decisions

- A2 #4, #11: check hook matchers (StopFailure, Interrupt, SessionEnd) and mode record field names against a real
  Claude Code 2.1.347 run; this needs the real CLI, which only the owner may run.
- A3 open question: when the laptop daemon rotates its own device token, and whether the laptop CLI rotates machine
  tokens and writes the Fly secret (security policy; auth.md is settle-router's).
- B2 open questions: iOS "Open in app" through the WebDAV File Provider; image prompts (COULD) in v1; showing the
  admin-token request purpose (auth.md).

## Not done (left on purpose)

- `fakes.Storage` still does not model `not_git_authority`, `feed_expired`, protected paths, or a fold index (fold
  checks scan all entries; tests with many entries use a case-sensitive space).
- The "Changes needed in other contract files" above are for their owners to apply.
