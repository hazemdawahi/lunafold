# Contracts implementability review (builders' view)

Date: 2026-12-17. Scope: everything under `contracts/` (markdown, JSON Schemas, examples, `contracts/ts`, and
`app/internal/contract` with its fakes). I read it against docs/PLAN.md, docs/DESIGN.md (§13 ownership, §15 defaults,
§16 decisions) and docs/research/*. I did not edit `contracts/`.

Findings are numbered IM-n. Severities:

- **Blocker**: the system cannot work as written, or a builder cannot build its part.
- **Major**: either builders will build incompatible or broken parts, or a builder cannot work or test in parallel.
- **Minor**: a local ambiguity, a wording problem or a missing test aid.

## 1. Conformance tests

| Command | Result |
|---|---|
| `cd contracts/ts && npm test` (tsc, then vitest 5.1.2) | pass: 2 test files, 305 tests |
| `cd app && go vet ./...` | pass, no output |
| `cd app && go test ./...` | pass: `internal/contract` ok, `internal/contract/fakes` ok |

There were no failures. The tests have a coverage gap: neither the TS nor the Go conformance test compares interface or
struct fields with the schema `properties`.

To cover it, I compared every schema `$defs` property list with three things: the markdown tables, the TS interfaces and
the Go structs. The schemas checked were stream, state, config, machine, agents, auth, common and files-api. That
comparison found no mismatch. Two differences are not mismatches: Go message structs leave out `id` on non-request
messages, which is what stream.md specifies, and the TS generic envelope aliases were artifacts of my parser.

## 2. Summary

| Severity | Count | Findings |
|---|---|---|
| blocker | 1 | IM-1 |
| major | 8 | IM-2 … IM-9 |
| minor | 19 | IM-10 … IM-28 |

## 3. Builders

### A1 sync (`app/internal/sync/`)

- **Implements**:
  - `Storage`: the Go client of files-api.md §5–§9. It covers blobs, `blobs/missing`, `blobs/batch`, index, changes,
    commit, locks, history, restore and deleted.
  - `Syncer` (state.md §3–§12), which does all of the following:
    - scans and watches the space folders;
    - chunks files with the single, cdc and fixed profiles;
    - computes contentId and crc32;
    - applies the ignore rules and the never-synced list;
    - makes CAS commits and conflict copies;
    - runs the client side of the mass-delete guard;
    - enforces locks;
    - handles `.git`.
- **Consumes**:
  - from A3 (state.md §9): `RouterClient` hints (`sync.head`, `lock.changed`, `guard.resolved`), `SecretStore` (the
    device token), `Clock`, and `LocalSpace`/`PathProfile`;
  - Settings and Caps (config.md §6 and §8);
  - the limit names in config.md §9.
- **Definitions**: the shapes it uses (Entry, Chunk, CommitRequest/Result, ChangeRecord, Lock, GuardConfirmation,
  NamespaceSyncStatus) match across markdown, schema, TS, Go and examples.
- **Problems**:
  - IM-2: a false ETag invariant.
  - IM-3: the git authority cannot be decided.
  - IM-19: enums with values no one writes.
- **Parallel work**: blocked in part by IM-4 (no constructor or dependencies) and IM-5 (no pause, resume, rescan or
  settings path).
- **Test alone**: partly. `fakes.Storage` acts as a single device and leaves out fencing, the guard and case folding
  (IM-8).

### A2 state + Claude adapter + fake ACP agent (`app/internal/agentstate/`, `app/internal/agents/claude/`, `app/cmd/fake-acp-agent/`)

- **Implements**:
  - `AgentAdapter` (agents.md §2–§5):
    - spawn environment;
    - `ListLocal`, `Locate`, `StateMap`, `SharedAndConfigMap`;
    - `Sanitize` (state.md §14);
    - `ProjectDirName` (`enc`, state.md §16);
    - the transcript tailer (`Tail`);
    - `TurnState`, `Title`, `AuthStatus`;
    - continuation;
    - `TUIResumeArgv`;
    - `HookInstaller`.
  - `AgentStateSync` (state.md §13): resume and lazy sets, fenced uploads, materialization, the conflict branch.
  - `Tokenizer` (state.md §15).
  - The TUI hook logic (architecture.md §2: "A3 (hook logic: A2)").
  - `fake-acp-agent` (agents.md §6).
- **Consumes**:
  - `Storage` (A1) for `agt_claude`;
  - `LeaseOracle` and `EventSink` (A3);
  - `Clock`;
  - the vendored ACP schema v1.39.0.
- **Definitions**: consistent. CanonicalEventInput, the EphemeralEvent kinds, SessionRegistration, ResumeFrom,
  FlushResult and AgentAuthStatus match everywhere.
- **Problems**:
  - IM-1: never-leased sessions cannot be uploaded.
  - IM-18: the test vectors have no expected outputs.
  - IM-20: the tailer cannot know `promptId`.
  - IM-21: non-user `UserPromptSubmit` sources are not covered.
- **Parallel work**: blocked by:
  - IM-4: no constructor;
  - IM-6: `SpawnOptions` too thin;
  - IM-7: no hook seam.
- **Test alone**: partly. The fakes for Storage, Leases, Events and Tokenizer exist, but the Storage fake has no fencing
  (IM-8).

### A3 runtime (`app/cmd/lunafold/`, `app/internal/runtime/`)

- **Implements**:
  - the CLI, the daemon (launchd) and the runner (machine.md §1.4–§1.8);
  - `RouterClient` (the device side of stream.md);
  - `ACPClient` and `ACPHandler`;
  - `LeaseOracle` and `EventSink` (the device side of modes.md §5–§6 and of handoff.md);
  - `PowerEvents` and `SecretStore`;
  - the control socket (config.md §3);
  - the hook transport (`lunafold hook`);
  - the wrapper (`lunafold claude`);
  - the tray.
- **Consumes**: `Syncer` (A1), then `AgentAdapter`, `AgentStateSync`, `Tokenizer` and `fake-acp-agent` (A2).
- **Definitions**: consistent for every stream message and field.
- **Problems**:
  - IM-10: what happens after a self-fence is unclear.
  - IM-11: `hello.paths` is sent before the paths are known.
  - IM-23: the meaning of `ackTimeoutMs` is ambiguous.
- **Parallel work**: blocked by IM-4, IM-5, IM-6 and IM-7.
- **Test alone**: partly.
  - Fakes exist for Syncer, AgentState, Adapter, Process, Router, Leases, Events, Power, Secrets and Clock.
  - There is no ACP peer, so A3 waits for A2's binary (IM-9).
  - There is no fake HookInstaller (IM-17).

### B1 router Worker + DO (`router/`)

- **Implements**:
  - Worker routing (`run_worker_first`);
  - the `Control` DO:
    - the device and viewer sockets with hibernation (stream.md);
    - leases and modes (modes.md, handoff.md);
    - storage, commits, history, guards, locks and fencing (state.md §2–§11, §13.4);
    - the files API (files-api.md);
    - auth (auth.md);
    - settings;
    - machine control through `MachineProvider` (machine.md §4);
    - GC and checkpoints on alarms;
  - `FilesService` (webdav.md §12).
- **Consumes**:
  - `MachineProvider` (C1);
  - the platform: DO SQLite, R2 and the WebSocket hibernation API;
  - the bindings in config.md §4.
- **Definitions**: consistent, except:
  - IM-12: the return grant;
  - IM-13: the bring-back response shape;
  - IM-19: enums with values no one writes.
- **Platform**: these limits are respected:
  - DO row size: `doSqlRowMaxBytes` is 8 MB;
  - auto-response string: well under 2,048 characters;
  - tags: 2 per socket (limit 10);
  - R2 `sha256` + `onlyIf` `If-None-Match: *`, and the 10058 handling;
  - `limits.cpu_ms`/`subrequests`: Paid only, and omitted on Free (config.md §4).
- **Platform problems**:
  - IM-27: on Free, the presence alarm keeps the DO awake;
  - IM-28: the size of viewer subscriptions has no cap.
- **Test alone**: yes for most of it, with the Workers vitest pool (cloudflare.md). There is no fake `MachineProvider`
  (IM-14).

### B2 web page (`router/web/`)

- **Implements**:
  - the SPA and passkey sign-in;
  - the viewer socket (stream.md §6);
  - sessions: prompts, the queue, permissions and elicitations;
  - the Files tab:
    - browse, view and upload, hashing in the browser with fixed 4 MiB chunks;
    - the CodeMirror 6 editor with the editing lock and the merge view;
    - open in app;
    - the share target;
    - history, restore and recently deleted;
  - settings, devices, passkeys and app passwords.
- **Consumes**: the files-api.md HTTP routes, the stream.md viewer messages, auth.md §5 and §8–§9.
- **Definitions**: consistent. Every request and response has a schema def and an example to mock with.
- **Problems**:
  - IM-2: ETags differ for the same bytes;
  - IM-13: the bring-back response shape;
  - IM-26: the CSP forbids framing a file;
  - PDF preview under `sandbox` is already tracked as open question 9 in DECISIONS.md.
- **Test alone**: yes. The examples are enough to mock the HTTP and viewer-socket payloads.

### B3 WebDAV endpoint (`router/src/webdav/`)

- **Implements**: the `/dav/*` handler (webdav.md §1–§11):
  - PROPFIND, GET and PUT, with the implied base;
  - MKCOL, COPY and MOVE;
  - LOCK and UNLOCK;
  - PROPPATCH;
  - XML parsing;
  - the error mapping.
- **Consumes**:
  - `FilesService` (B1);
  - app-password auth (auth.md);
  - Caps.
- **Definitions**: `files-service.ts` matches webdav.md §12. Every type and method is there and async, and `FilesError`
  takes its status from `ERROR_CODES`.
- **Problems**:
  - IM-2: ETags differ for the same bytes;
  - IM-22: hashing on Free is unverified;
  - IM-24: which requests record `seen` is unclear;
  - IM-25: gaps in the status mapping.
- **Test alone**: yes, with `InMemoryFilesService` and its test (`contracts/ts/test/files-service.test.ts`).

### C1 machine image + providers + deploy (`machine/`, `providers/`, `deploy/`)

- **Implements**:
  - the image (machine.md §1);
  - the `fly`, `own` and `local` provider clients (`MachineProvider`, machine.md §2–§5);
  - `MachineProviderSetup`;
  - `compose.yaml` and `install.sh` (machine.md §6);
  - the image workflow.
- **Consumes**:
  - the runner binary (A3);
  - the adapter install rules (agents.md §2.1);
  - the Fly Machines API. Every call it needs matches fly.md: apps, volumes, machines with `skip_launch`, `wait`,
    lease and nonce, `stop`, secrets with `min_secrets_version`, and the deploy token.
- **Problems**:
  - IM-14: no provider factory and no fake;
  - IM-15: the `unavailableReason` text differs;
  - IM-16: the fake agent cannot be selected.
- **Test alone**: yes, against a Fly API mock built from fly.md.

### C2 setup (`setup/`, npm `lunafold`)

- **Implements**:
  - the outputs in config.md §7;
  - generating `wrangler.json` (config.md §4), the bucket and the deploy;
  - the bootstrap, the passkey link and the QR (auth.md §3, §6);
  - creating the Fly app, volume and machine;
  - the machine secrets;
  - the Keychain items and the launchd agent;
  - `lunafold hooks install`;
  - the app password;
  - the release workflow.
- **Consumes**: `MachineProviderSetup` (C1), `POST /v1/bootstrap` (B1) and the Go binary's `hooks install` (A2/A3).
- **Platform**: research confirms the wrangler flags in use: `--secrets-file`, `--durable-objects-code-update-mode
  immediate`, the `run_worker_first` array and `new_sqlite_classes`.
- **Problems**: IM-14 (there is no org or region lookup in `MachineProviderSetup`).
- **Test alone**: yes, with a mock of wrangler and Fly. No fake `MachineProviderSetup` is defined (IM-14).

## 4. Findings

### IM-1 (blocker): sessions that were never leased can never be uploaded

- **Builders**: A2, B1 (A3 `LeaseOracle`, B2 resume).
- **Location**:
  - modes.md §5.3;
  - state.md §13.3–§13.4;
  - files-api.md §10.5;
  - stream.md §7 Session (`epoch` "0 = never leased", `lastHolderDeviceId` null);
  - seams.go `LeaseOracle`.
- **Problem**: the router accepts a session write only from the lease holder, or, while no lease is held, from
  `lastHolderDeviceId`. A session that has never run under Lunafold has `epoch` 0 and `lastHolderDeviceId` null, so
  every commit to `sessions/<sid>/**` gets `409 stale_epoch` and goes to the conflict branch. Two things the contracts
  require therefore always fail:
  - uploading the resume set of recent sessions on the first sync (state.md §13.3), and every session created before
    install is in that set;
  - `session.upload_request` after `POST /v1/sessions/{id}/resume` (files-api.md §10.5).

  "Continue an existing session in the cloud" cannot work.
- **Fix**:
  1. modes.md §5.3: add rule "(c) the write is a commit or `session.events`, `session.epoch = 0`, `lease = null` and
     D = `session.registeredByDeviceId`".
  2. Session (stream.md §7, `stream.json`, TS, Go): add `registeredByDeviceId: DeviceId|null`. It is set when a
     `session.register` creates the record (ack `created: true`) and never changes.
  3. state.md §13.4: add "or, while `epoch = 0`, the registering device, with `epochs[sid] = 0`".
  4. files-api.md §10.5: "the laptop that registered it" means `registeredByDeviceId`.
  5. seams.go `LeaseOracle`: add `Registrar(sessionID string) bool`, which A3 answers from the register ack. Add the
     same to `fakes.Leases`.

### IM-2 (major): "Same bytes ⇒ same ETag" is false across chunk profiles

- **Builders**: A1, B2, B3.
- **Location**: state.md §2.3 (the profile table and the etag bullet); webdav.md §6 (base 4, `seen`).
- **Problem**: contentId hashes the chunk list, and the profiles cut the same bytes differently:
  - A1 uses `cdc` for files between 1 MiB and 256 MiB;
  - B2 and B3 always use `fixed` 4 MiB chunks.

  So a file larger than 1 MiB gets a different ETag depending on who wrote it, which contradicts "Same bytes ⇒ same ETag
  on any path". Suppose a device rescans a file uploaded by the web page or by WebDAV after an mtime-only change (a
  touch, a save with no change, a git checkout). Three things follow:
  - the device commits a new version with the same bytes;
  - the WebDAV client's `seen` etag goes stale, so its next PUT writes a conflict copy although nobody changed the
    content;
  - any A1 logic that compares contentIds writes spurious conflict copies.
- **Fix**:
  1. state.md §2.3: replace the sentence with "Same chunk list ⇒ same ETag; the same bytes written with different
     profiles get different ETags".
  2. state.md §8 (A1): add "before committing a rescanned file and before writing a conflict copy, hash the local bytes
     along the remote entry's chunk sizes; if every chunk hash matches, the content is unchanged: adopt the remote
     entry, with no commit and no conflict copy".
  3. Simpler alternative: every writer uses `fixed` 4 MiB chunks above `singleChunkMaxBytes`. Appends still re-upload
     only the tail.

### IM-3 (major): devices cannot decide who is the git authority

- **Builders**: A1, A3, B1.
- **Location**: state.md §12.3; stream.md §5 (R→D messages); seams.go `Syncer.Start`.
- **Problem**: the authority is "the device holding a lease of any session whose cwd is inside that repository's
  worktree; when no such lease exists, the laptop". A device only learns its own leases (`welcome.leases`,
  `lease.granted`), and no message carries other devices' leases or session cwds. `Syncer` also gets no lease input. The
  laptop therefore cannot see that the machine holds a lease in the repo and acts as the authority too. While a cloud
  turn runs, both re-commit `.git/**` with `base: {any: true}` and overwrite each other's index and refs.
- **Fix**:
  1. stream.md §5: add R→D `leases.summary` with `leases: [{sessionId, spaceId, cwd, holderDeviceId}]`, no ack, sent
     after `welcome` and on every grant, release and expiry. Add it to the schema, TS and Go.
  2. seams.go: add `type GitAuthority func(spaceID, repoRelPath string) bool`, which A3 implements and passes to the
     Syncer. It returns true when this device holds a lease of a session inside the repo, or when no device does and
     this device is the primary laptop.
  3. state.md §12.3: refer to `GitAuthority`.

### IM-4 (major): no constructors or dependency structs for the A1/A2 implementations

- **Builders**: A1, A2, A3.
- **Location**: architecture.md §5.1 ("`cmd/lunafold` (A3) builds everything: Storage → Syncer → Tokenizer →
  AgentAdapter → AgentStateSync"); seams.go.
- **Problem**: the order of construction is given, but no signatures. The implementations need inputs that no interface
  delivers:
  - the router URL, and the device token from `SecretStore`;
  - `deviceId`/`deviceName` (conflict-copy names, state.md §8) and the device kind;
  - Caps (for example Free `blobMissingQueryMax` 900) and Settings;
  - `Clock`;
  - the state dir, the Claude config dir, the temp root and the log dir.

  A1 and A2 will each invent signatures, and A3 cannot write the wiring until both finish.
- **Fix**: add `app/internal/contract/deps.go` with:
  - `SyncDeps{Router RouterClient; Secrets SecretStore; Clock Clock; RouterURL, StateDir, DeviceID, DeviceName string;
    Kind DeviceKind; Settings Settings; Caps Caps; GitAuthority GitAuthority}`;
  - `AgentDeps{Storage Storage; Router RouterClient; Clock Clock; StateDir, ConfigDir, TmpRoot, LogDir, DeviceName
    string; Kind DeviceKind; Settings Settings; Caps Caps}`;
  - the constructors to export:
    - `sync.NewStorage(SyncDeps) contract.Storage`;
    - `sync.New(SyncDeps, contract.Storage) contract.Syncer`;
    - `agentstate.NewTokenizer(contract.PathProfile) contract.Tokenizer`;
    - `claude.New(AgentDeps) contract.AgentAdapter`;
    - `agentstate.New(AgentDeps) contract.AgentStateSync`.

### IM-5 (major): Syncer and AgentStateSync cannot be controlled or updated at runtime

- **Builders**: A1, A2, A3.
- **Location**:
  - config.md §3 (`POST /v1/sync/pause|resume|rescan`);
  - state.md §9 ("runs `lunafold sync rescan`");
  - stream.md `settings.changed`;
  - seams.go `Syncer`, `AgentStateSync`, `RouterClient.Handle` ("one per type").
- **Problem**:
  - `Syncer` has no Pause, Resume or Rescan.
  - `settings.changed` (thresholds, `neverSyncOverrides`, `sessionRecentDays`) and a new `welcome` (settings, caps,
    spaces) have no way into either seam.
  - Only one handler per message type is allowed.
  - A second `Start` fails with `invalid_state`.

  So control-socket routes and live settings cannot be implemented without each builder inventing an API.
- **Fix**:
  1. `Syncer`: add `Pause(spaceID string) error`, `Resume(spaceID string) error`, `Rescan(ctx, spaceID string) error`
     ("" = all) and `Apply(s Settings, c Caps, spaces []LocalSpace) error`.
  2. `AgentStateSync`: add `Apply(s Settings, c Caps)`.
  3. seams.go doc: "A3 owns the `settings.changed` and `welcome` handlers and calls `Apply` on both".

### IM-6 (major): SpawnOptions cannot carry what the runtime chooses

- **Builders**: A2, A3.
- **Location**: seams.go `SpawnOptions{Cwd, Credential, LogDir}`; agents.md §2.1–§2.2; machine.md §1.3, §1.7.
- **Problem**: some values are picked by A3 at runtime but must reach the spawn:
  - the `claude` executable: `/data/claude/<version>/…` after version alignment, or the laptop's
    `agents.claude.executable`;
  - the agent `HOME` (in mirror mode, the laptop's home);
  - `CLAUDE_CODE_TMPDIR` and `CLAUDE_CONFIG_DIR`;
  - the extra env from `ContinuationEnv()`;
  - the stderr log name `agent-<sessionId>.log`, although the session id is not known before `session/new`.
- **Fix**:
  1. Add to `SpawnOptions`: `Executable, Home, ConfigDir, TmpDir, LogName string; ExtraEnv []string`.
  2. agents.md §2.2: A3 fills these, and A2 builds the env table from them.
  3. stderr goes to `<LogDir>/<LogName>`. A3 names it `agent-<requestId or sessionId>.log`.

### IM-7 (major): the TUI hook logic has no seam between A2 and A3

- **Builders**: A2, A3.
- **Location**: architecture.md §2 ("A3 (hook logic: A2)"); agents.md §4.1, §4.3; seams.go (`HookInstaller` only).
- **Problem**: the logic in agents.md §4.1 needs four things it cannot get today:
  - **Lease requests** (`tui_started`, `tui_prompt`): `LeaseOracle` is read-only, and a lease obtained through a raw
    `RouterClient.Call` would not be renewed or released by A3.
  - **Permission relay**: it must relay `PermissionRequest`, then wait for `session.permission_response`, but A3 owns
    that handler (one per type).
  - **Wrapper and attachment state**, which lives in A3.
  - **A defined entry point** for A3's control socket to call.
- **Fix**: add to seams.go:
  1. `HookHandler interface { Handle(ctx, event string, input json.RawMessage, att HookAttachment) (HookReply, error) }`:
     A2 implements it, and `AgentAdapter.HookHandler()` returns it.
  2. `LeaseRequester interface { Request(ctx, sessionID, reason string) (LeaseRequestResult, error) }`: A3 implements
     it, and granted leases join the renew set.
  3. `PermissionRelay interface { Ask(ctx, sessionID string, req PermissionRequestedData) (PermissionOutcome, error) }`:
     A3 implements it and routes responses with `source: tui_hook` to the waiting call.
  4. Fakes for all three.

### IM-8 (major): the Go Storage fake is single-device and leaves out the rules builders must test

- **Builders**: A1, A2.
- **Location**: `app/internal/contract/fakes/storage.go`. `NewStorage(deviceID, deviceName, now)` fixes the holder;
  `checkLocks` skips the device's own locks; the header comment lists what is not modelled.
- **Problem**:
  - Every commit and lock is made by one writer, and two instances share no state.
  - Epoch fencing, the mass-delete guard, never-synced paths, agent-layout paths and case folding are not modelled.

  A1 cannot test pulls of another device's commits, `423` lock blocking, conflict copies from a concurrent writer,
  `case_conflict`, or the guard flow. A2 cannot test `stale_epoch` and the conflict branch, except by injecting errors
  with `FailNext`.
- **Fix**:
  1. `(*Storage).As(deviceID, deviceName string) *Storage`: shared state, written as another device.
  2. `SetSessionLease(sessionID string, epoch int64, holder, lastHolder, registrar string)`, which gives `409
     stale_epoch` per modes.md §5.3.
  3. The guard threshold: `409 mass_delete_guard`, plus a helper that resolves it.
  4. Case folding for `caseInsensitive` spaces (`409 case_conflict`), `422 never_synced_path` and `422
     invalid_agent_path`.

### IM-9 (major): A3's ACP client tests wait for A2's binary

- **Builders**: A3 (A2).
- **Location**: architecture.md §5.10 (fakes exist "except `ACPClient`/`ACPHandler`, which A3 tests against the fake
  agent"); agents.md §6; `fakes.Process` (raw pipes only).
- **Problem**: A3 cannot test its ACP client until A2 ships `fake-acp-agent`. That covers the runner prompt loop, cancel,
  handoff cuts, permissions and elicitations. It contradicts architecture.md §5.1 "no builder waits for another".
- **Fix**: add `fakes.ACPAgent` to `app/internal/contract/fakes`, written in the contracts step:
  - an in-process ACP v1.39.0 peer over `fakes.Process` pipes;
  - methods `initialize` and `session/new|resume|prompt|cancel|set_mode|close`;
  - it emits `session/update`, `session/request_permission` and `elicitation/create`;
  - it is scripted with the agents.md §6 `fake:` commands, without transcript writing.

  A2's binary reuses it and adds the transcripts.

### IM-10 (minor): it is undefined what follows when a self-fenced lease is confirmed later

- **Builders**: A3, B1.
- **Location**: modes.md §5.5; handoff.md §9; seams.go `LeaseChangeResumed`.
- **Problem**: at `fenceAt` the device cancels the turn and marks the lease lost. The contracts do not say what to do if
  `welcome.leases` or a late `ok` renew still lists that lease: resume it or release it.
- **Fix**: modes.md §5.5 says the following:
  - a self-fenced lease is never resumed;
  - after its final flush the device sends `lease.release {epoch, continuation: {needed: <turn was cut>, reason:
    self_fence}, resumeFrom}`;
  - `LeaseChangeResumed` never follows a self-fence.

### IM-11 (minor): the machine sends `hello.paths` before it can know them

- **Builders**: A3, B1.
- **Location**: stream.md §5 (`hello.paths` required, `welcome.laptopPaths`); machine.md §1.5 step 1.
- **Problem**: in mirror mode, the runner's profile depends on `welcome.laptopPaths` and `welcome.spaces`, which only
  arrive after `hello`. No message updates the paths afterwards.
- **Fix**:
  1. stream.md §5: a machine sends the profile built from the last persisted `welcome`, or the rewrite profile on its
     first start, and the router uses machine `paths` for display only.
  2. machine.md §1.5: the runner persists `laptopPaths` and reconnects once if its profile changed.

### IM-12 (minor): the return grant contradicts needsRunner

- **Builders**: B1.
- **Location**: handoff.md §5 ("The return grant is made even when the session needs no runner") versus modes.md §4
  ("Sessions that do not need a runner hold no lease").
- **Fix**: modes.md §4 says needsRunner(s) is also true while a return to the home laptop is pending (handoff.md §5), with
  desiredRunner = the home laptop. The idle release of §5.7 follows.

### IM-13 (minor): the bring-back response shape differs

- **Builders**: B1, B2.
- **Location**: handoff.md §6 diagram says `202 {state: handoff}`; files-api.md §10.7 and the schema say `202 {session}`
  (`SessionActionResponse`).
- **Fix**: change the handoff.md §6 diagram to `202 {session}`.

### IM-14 (minor): C1's provider seam has no factory, no fake and no org/region lookup

- **Builders**: C1, B1, C2.
- **Location**: machine.md §4 (bindings); `contracts/ts/src/machine-provider.ts`.
- **Problem**:
  - Nothing says how B1 gets a `MachineProvider` from `LUNAFOLD_MACHINE_PROVIDER`, `FLY_*` or `LOCAL_PROVIDER_URL`.
  - B1 and C2 have no fake.
  - `MachineProviderSetup.createApp` needs `orgSlug`, but there is no lookup for it (`GET /v1/tokens/current`) or for
    regions (`GET /v1/platform/regions`), both in fly.md.
- **Fix**: add to `machine-provider.ts`:
  1. `export type CreateProvider = (env: ProviderEnv, fetcher?: typeof fetch) => MachineProvider | null` (C1 implements
     it in `providers/index.ts`; B1 calls it);
  2. `MachineProviderSetup.orgs(): Promise<{slug: string}[]>` and `regions(): Promise<{code: string, name: string}[]>`;
  3. `FakeMachineProvider`, with scripted states and injectable `ProviderError`.

### IM-15 (minor): the `unavailableReason` text differs

- **Builders**: C1, B2.
- **Location**: machine.md §3.5 says "needs a paid Fly plan"; `machine-provider.ts` line 107 says "The Fly Free plan has
  no performance machines".
- **Fix**: use the machine.md text in `flySizeOptions`, and assert it in the conformance test.

### IM-16 (minor): there is no way to run `lunafold runner` with the fake ACP agent

- **Builders**: A2, A3, integration step.
- **Location**: machine.md §5 (the local provider starts the runner "with … the fake ACP agent"); agents.md §2.2, §6;
  config.md §5.
- **Fix**:
  1. Add `LUNAFOLD_ACP_AGENT_COMMAND`, for tests only: a JSON array of argv that replaces the adapter command. Put it in
     config.md §5 and machine.md §1.4.
  2. The Claude adapter honours it, and the local provider sets it to `fake-acp-agent`.

### IM-17 (minor): there is no fake HookInstaller

- **Builders**: A3.
- **Location**: `fakes/agents.go` (`Adapter.Installer` is nil by default).
- **Fix**: add a `fakes.HookInstaller` that records Install, Uninstall and Check, and make it the default of
  `NewAdapter`.

### IM-18 (minor): the `enc` and token "test vectors" have no expected outputs

- **Builders**: A2.
- **Location**: state.md §15–§16 ("Test vectors (A2 MUST): …" lists categories only); architecture.md §5.8.
- **Fix**: add `contracts/examples/state/enc-vectors.json` (input → `enc`, including the −2³¹ case) and token
  before/after line pairs. Compute them once with the claude-state.md algorithm, and add them to both conformance tests.

### IM-19 (minor): enum values no one produces

- **Builders**: B1, A1, B2.
- **Location**:
  - state.md §11.1: lock `reason: agent_writing`, which nobody writes, and holder `kind: admin`, which can never happen
    (admin principals get `forbidden` for files, D-71, webdav.md §12);
  - files-api.md §2: guard reject by the "writing device", but no device flow or `Storage` method uses it.
- **Fix**: remove those values now, since nothing has shipped, and drop "writing device" from guard reject.
  Alternatively, mark them "reserved, never sent in v1".

### IM-20 (minor): the tailer cannot set `promptId`

- **Builders**: A2, A3.
- **Location**: agents.md §3.3 (`data.promptId` "set when the holder delivered a prompt with the same text"); stream.md §8
  `acp.update.promptId`; seams.go `Tail` (pure: reader + checkpoint).
- **Fix**: agents.md §3.3 says the tailer leaves `promptId` null, and A3's `EventSink.Canonical` sets it on the first
  `user_message_chunk` whose text equals the prompt delivered in the current turn.

### IM-21 (minor): non-user `UserPromptSubmit` sources are not covered

- **Builders**: A2.
- **Location**: agents.md §4.1.
- **Problem**: docs/research/claude-state.md (event-specific hook input) lists `source` values `user`, `sdk`, `system`, `loop_wakeup`, `schedule_wakeup`
  and `poll_event`.
- **Fix**: agents.md §4.1 says every source requests the lease and emits `turn.started {source: terminal}`, and that a
  refusal blocks every source.

### IM-22 (minor): Worker-side hashing on the Free plan is unverified

- **Builders**: B3, C2.
- **Location**: webdav.md §8 (`node:zlib` `crc32` with `nodejs_compat`); config.md §4 and §9 (`webdavPutMaxBytes` Free 8
  MiB); DESIGN §16.1.
- **Problem**: docs/research verifies neither of these:
  - that `node:zlib` `crc32` exists under workerd 1.20261210.1;
  - that SHA-256 plus CRC-32 of 8 MiB fits in Free's 10 ms CPU.
- **Fix**:
  1. webdav.md §8: use `node:zlib` `crc32` when present, else the `crc32` exported by `files-service.ts`.
  2. B3 adds a `wrangler dev` test and a deployed Free smoke test that measures CPU for 8 MiB.
  3. If it exceeds 10 ms, lower the Free cap in config.md §9.

### IM-23 (minor): the meaning of `ackTimeoutMs` is ambiguous

- **Builders**: A3, B1.
- **Location**: config.md §9 ("no ack → resend after reconnect") versus seams.go `RouterClient.Call` ("waits for the ack
  (AckTimeoutMs, then unavailable)").
- **Fix**: stream.md §4 states three things:
  - a timeout closes the socket and reconnects;
  - `Call` returns `unavailable`;
  - who resends: the client re-sends the same `id` after the reconnect, and the router dedupes by `id`.

### IM-24 (minor): which requests record `seen` is inconsistent

- **Builders**: B3.
- **Location**: D-41 ("recorded on GET and LOCK, not PROPFIND"); webdav.md §5 ("GET/HEAD … records"); webdav.md §7.3
  (LOCK: nothing).
- **Fix**:
  1. webdav.md §5: GET only, since HEAD gives no content.
  2. §7.3: LOCK records `seen` with the entry's etag (or remove LOCK from D-41, because `baseEtag` already covers it).

### IM-25 (minor): gaps in the WebDAV status mapping

- **Builders**: B3.
- **Location**: webdav.md §5 (more than `downloadMaxChunkReads` → `403`), §10 (`too_large` → `413`), §12.2 (`openRead`
  throws `too_large` and `invalid_request`).
- **Problem**:
  - `invalid_request` and symlinks are not mapped: GET on a symlink becomes `500`.
  - Nothing says how symlinks appear in PROPFIND.
- **Fix**: webdav.md §10:
  - `too_large` → `413` for PUT and `403` with a text body for GET/HEAD;
  - `invalid_request` → `403` with a text body;
  - symlinks are left out of PROPFIND.

### IM-26 (minor): the CSP forbids framing what `frame-src 'self'` allows

- **Builders**: B2, B1.
- **Location**: auth.md §9 (every Worker response has `frame-ancestors 'none'` and `X-Frame-Options: DENY`, while the app
  CSP has `frame-src 'self'`); files-api.md §9.1 (`disposition=inline` for PDF and media).
- **Problem**: the page cannot embed an inline file in an `<iframe>`. Only `<img>`, `<audio>` and `<video>`, or a new
  tab, work.
- **Fix**: choose one in auth.md §9:
  - for `/v1/ns/{ns}/file?disposition=inline`, send `frame-ancestors 'self'` with no `X-Frame-Options` (keeping
    `sandbox`);
  - or remove `frame-src 'self'` and say that inline PDFs open in a new tab.

### IM-27 (minor): on Free, the presence alarm keeps the DO awake

- **Builders**: B1.
- **Location**: config.md §9 `presenceCheckIntervalMs` 10000; stream.md §3.
- **Problem**: cloudflare.md gives three facts:
  - an object hibernates after 10 s idle;
  - Free duration is 13,000 GB-s/day;
  - an object that never hibernates uses about 11,059 GB-s/day.

  A 10 s alarm "while any lease exists" therefore uses about 85% of the Free daily duration for as long as leases exist,
  and every `setAlarm` writes a row.
- **Fix**: stream.md §3: set the alarm at the next deadline instead of a fixed cadence. The deadline is the earliest of
  three: lease `expiresAt`, the holder's last seen + `offlineAfterMs`, and the end of the close grace. Alternatively,
  set the Free value to 30000.

### IM-28 (minor): viewer subscriptions have no size cap

- **Builders**: B1, B2.
- **Location**: stream.md §6 (`subscribe`, `session.subscribe`); research: socket attachment ≤ 16,384 bytes.
- **Problem**: the contracts do not say where subscriptions live across hibernation, and set no cap.
- **Fix**:
  1. config.md §9: add `viewerMaxSessionSubscriptions` (for example 64).
  2. Keep subscriptions in the socket attachment.
  3. Above the cap, answer `invalid_request {field: "sessionId", reason: "too_many_subscriptions"}`.

## 5. Checked and consistent

- **Messages and shapes**:
  - every stream message, with its fields, direction, ack and `MESSAGE_TYPES`, is consistent across stream.md,
    `stream.json`, TS and Go;
  - the state, config, machine, agents, auth, common and files-api defs match their markdown tables;
  - every root def has an example; valid examples pass and invalid ones fail;
  - DEFAULTS matches the config.md §9 table, and the enums match the TS constants.
- **ACP**: everything Lunafold uses is stable in schema v1.39.0 and in claude-agent-acp 0.118.1, per acp.md:
  - `session/new|resume|prompt|cancel|set_mode|close`;
  - `session/update`, `session/request_permission`, `elicitation/create`;
  - `messageId`;
  - `usage_update.cost`;
  - `-32002`;
  - the modes.
- **Claude**: research confirms these:
  - hooks `args` (exec form);
  - `Interrupt`, `StopFailure` and `PermissionRequest`;
  - hot reload;
  - the 1.5 s budget for `SessionEnd`;
  - `CLAUDE_CODE_RESUME_INTERRUPTED_TURN` and `CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS`.
- **Cloudflare**: these match research:
  - the auto-response heartbeat with `getWebSocketAutoResponseTimestamp`;
  - the 8 MB row limit;
  - the Paid-only `limits.cpu_ms`/`subrequests`;
  - the R2 `sha256` + `onlyIf`, and 10037/10058;
  - `run_worker_first`;
  - the wrangler deploy flags.
- **Fly**: these match fly.md:
  - the deploy token;
  - secrets and `min_secrets_version`;
  - `wait`;
  - the lease nonce;
  - `stop`;
  - the region multipliers.
- **Writer IDs**: `WriterId` covers `apw_`/`wss_`/`router` writers, so WebDAV commits (`deviceId` = `apw_…`) are valid.
- **Env vars**: every `LUNAFOLD_*` variable is defined in config.md §4/§5 or machine.md §1.4.

## 6. Not verifiable from docs/research

- Whether `node:zlib` `crc32` exists in workerd, and the CPU cost of hashing 8 MiB on Free (IM-22).
- The CPU limit for a Free-plan DO (cloudflare.md calls it ambiguous).
- Whether incoming WebSocket messages count 1:1 or 20:1 against Free's 100,000 DO requests a day.
- Whether browsers render a PDF inline under `Content-Security-Policy: sandbox` (DECISIONS.md open question 9).
- Which WebDAV user agents the workers.dev Browser Integrity Check blocks (webdav.md §11 smoke test).
