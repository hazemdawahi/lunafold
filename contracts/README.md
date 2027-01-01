# Lunafold contracts

The shared interfaces of Lunafold, protocol v1. Eight builders implement them in parallel without talking to each
other: A1 sync, A2 state + Claude adapter + fake ACP agent, A3 runtime, B1 router, B2 web page, B3 WebDAV endpoint,
C1 machine image + providers + deploy, C2 setup. The schema agent turns these files into JSON Schemas, examples and
Go/TypeScript types. Scope comes from the owner's plan, which is private; decisions and deviations are in DECISIONS.md.

## 1. Index

| File | Defines | Main readers |
|---|---|---|
| architecture.md | components, trust boundaries, data flows, repo layout and ownership, code seams | all |
| stream.md | WebSocket protocol: envelope, heartbeats, device and viewer messages, shapes, session events, replay, approvals | A3, B1, B2 |
| state.md | namespaces, blobs and chunks, index entries, commits, paths, change feed, history, conflicts, guard, ignore rules, locks, `.git`, agent namespace, sanitization, path tokens, `enc`, projects | A1, A2, B1, B3 |
| modes.md | where a session runs, presence, session states, desired runner, leases and fencing, prompt queue, machine lifecycle | A3, B1, B2 |
| handoff.md | release and acquire procedures, every handoff scenario, continuation, idempotency | A3, A2, B1 |
| jobs.md | commands that outlive what started them: the keeper, the folder, the list, reading and stopping from outside; the wrapper and what a session is told (not switched on) | A2, A3, B1, B2 |
| files-api.md | HTTP API: conventions, route index, error catalog, every route and shape | all |
| webdav.md | the WebDAV endpoint and the `FilesService` interface | B3, B1 |
| auth.md | principals, passkeys, codes, tokens, web sessions, bootstrap, app passwords, CSRF, headers, rate limits, rotation, scope matrix | B1, B2, B3, A3, C2 |
| push.md | push notifications: what rings and when it stays quiet, what a push says, key, addresses, sending, routes | B1, B2, A2, A3 |
| agent-profiles.md | every agent as data: the profiles, the two levels, sessions and moves of an agent without an adapter of its own, an agent the person adds, the list of agents | A2, A3, B1, B2, C2 |
| whole-folder.md | what a server gets: the whole folder without the private projects, the yes to it, a server that waits for it, room, a server that was removed | B1, A3, A1, C2 |
| server-projects.md | asleep (whole-folder.md §1): the projects that a server has: its list and the rule for it, how a job brings a project, what is written beside one, what a server never deletes | A1, A3, B1 |
| machine.md | machine image, `MachineProvider`, Fly provider, local provider, own machine, a server's GPU | C1, A3, B1, C2 |
| power.md | stopping and starting an own machine: where its host runs, each provider's commands, the helper on the host, Wake-on-LAN, the start key, a stop and a start step by step | A3, B1 |
| data.md | big files: which files are data, manifests, versions and deletes, the bytes on a disk, room and trash, the data pipe between a laptop and an own machine | A1, A3 |
| data-moves.md | big files between devices: the router's records and who holds what, the messages, who gets what and what waits, the view for the page, a file that becomes a big one or an ordinary one, a device's loop, the key on a server | B1, A3, B2 |
| values.md | environment files: the seal, a machine's and a computer's key, names and copies at the router, the owner's yes, writing them on a machine and on a new computer, the owner's key, what it stops | A3, B1, B2, C2 |
| environment.md | a project's environment on a machine: what it needs, its tools, packages and databases, when they are made ready, what the chat, the card and the agent are told; the same on a person's computer, with his Homebrew tools | A3, A2, C1 |
| agents.md | `AgentAdapter`, the Claude adapter, TUI hooks and wrapper, tool setup, fake ACP agent, the Codex adapter | A2, A3 |
| config.md | laptop config, Keychain, control socket, Worker config, machine env, settings, setup outputs, caps, **all defaults** | all |
| trust.md | who is believed: the keys of a machine, what is signed and how, the list of machines, joining, the recovery code, the yes on the own computer, every message of the hub with what a machine does with it | all |
| keep-here.md | keep a project on one computer only: what is private, the list and the marks, the click, the closed folders at the router, sync again | all |
| launch.md | what this version has and what sleeps: the list, who refuses it and how, awake for tests | all |
| copies.md | own copies: several sessions on one project, the check, the merge, undo, what is kept (not switched on) | A3 |
| DECISIONS.md | decisions `D-n`, deviations from DESIGN and PLAN, open questions | all |

Each file starts with who implements it and its sources. Every timer, threshold and limit is a name from config.md §9;
no other file holds a number for it. Every error is a code from files-api.md §3.2 (WebSocket close codes: stream.md
§11).

## 2. Versioning

- Everything here is **protocol v1**: `protocol: 1` in `hello`/`welcome`, `"v": 1` in WebSocket envelopes, `/v1/` in
  HTTP paths, `version: 1` in local files.
- Changes inside v1 are **additive only**: new optional fields, message types, event types, error codes, warning codes,
  enum values, routes. Nothing is renamed, removed, retyped or made required.
- Readers **ignore unknown fields and unknown message and event types**, and treat an unknown enum value as the
  fallback the field documents (`unknown`, or "ignore"). Writers never send a field they were not asked for with a
  meaning that changes old readers.
- The JSON Schemas in `contracts/schema/` describe what v1 writers send and are closed (`unevaluatedProperties:
  false`), so a writer's test fails on an unknown or misspelled field. Readers do not reject what the schemas would
  (D-65).
- A breaking change needs protocol v2: new `/v2/` routes and `protocol: 2`, with v1 kept until every component speaks v2.
- Component versions (one semver for binary, image, npm package and router bundle, architecture.md §4.2) are separate
  from the protocol version; any v1 component works with any other v1 component.

## 3. Glossary

| Term | Meaning |
|---|---|
| Deployment | One owner's installation: one router, one bucket (or the router's own storage, state.md §2.4), zero or one cloud machine, one or more laptops (`dep_…`). |
| Owner | The one person who uses the deployment; signs in with passkeys. |
| Owner's yes | One passkey signature, given once, that opens Auto mode and Bypass permissions; every device checks it itself (auth.md §4.5). |
| Pick of a mode | The agent mode the owner chose for a session, in the picker or in New session; modes.md §6.1 and agents.md call it a pick, too. |
| Router | The Cloudflare Worker plus its one Durable Object `Control`, and the objects that hold the files (`Blobs`) of a deployment that has, or had, no bucket. |
| Device | A laptop or the machine; has a device token (`dev_…`). |
| Laptop / home laptop / primary laptop | A Mac, or a PC with Linux or Windows (D-420), running the daemon; the session's laptop that may take it back; the laptop enrolled by setup (modes.md §2). |
| Machine | The cloud machine running `lunafold runner` (Fly Machine or own Linux host). |
| Viewer | A web page connection (`/v1/ws/view`). |
| Space, linked folder | A synced folder root (`spc_…`); also the id of its namespace. The owner links one folder on a computer. |
| Namespace | A versioned file tree in the router: a space, or the agent namespace `agt_claude`. |
| Project | A git repository or worktree in the linked folder, or a folder there in which a session was started (`prj_…`, state.md §17). |
| Session | One agent conversation; for Claude, the Claude session UUID. |
| Turn | One prompt and the agent's work on it, until `turn.ended` (`trn_…`). |
| Runner / holder | The device that holds a session's lease and drives it. |
| Lease, epoch | Permission to drive one session; the epoch grows by 1 with every grant (modes.md §5). |
| Last holder | The device that held the lease most recently (`lastHolderDeviceId`). |
| Fencing | Refusing writes from anyone but the current holder (or last holder, D-14) of an epoch. |
| Handoff | Moving a session between devices: release, then acquire (handoff.md). |
| Job, keeper, run | A command that Lunafold keeps / the process that owns it / one agent process (jobs.md §1). |
| ResumeFrom | What the new holder must have synced before resuming (stream.md §7.3). |
| Continuation | Whether and how to continue a cut turn after a handoff (handoff.md §11). |
| Ring | One push about one thing that waits or ended, to every browser with an address (push.md §1). |
| Place | Where a session runs: its home laptop or the machine, until the owner picks another (modes.md §1). |
| Pick | The owner's choice of the device a session runs on, the only thing that moves it (modes.md §4.1). |
| Mode | `laptop` or `cloud` (a stored `auto` reads as `laptop`): where a new session starts that names no device (modes.md §1). |
| Present | A laptop that is online and awake (modes.md §2). |
| Canonical / ephemeral event | Stored session event with a stable key and `seq` / streaming chunk relayed live only (stream.md §8). |
| Commit, seq | An atomic change of a namespace; `seq` orders commits per namespace (state.md §4). |
| Base | The version a change was made against: `version`, `etag`, `absent` or `any` (state.md §4). |
| Blob, chunk, content id | Stored bytes keyed by sha256; a file is a list of chunks; `contentId` identifies that list (state.md §2). |
| Conflict copy / conflict branch | A file saved next to the original when bases disagree / session files from a stale device (state.md §8, §13.4). |
| Guard | A stored mass-delete commit waiting for the owner (`cnf_…`, state.md §9). |
| Lock | Advisory, editing or WebDAV lock record (`lck_…`, state.md §11). |
| Forward | One port of a machine that the owner opened on one laptop, at `localhost` there (`fwd_…`, stream.md §12). |
| Tunnel | The two sockets, one of the laptop and one of the machine, that carry the forwards between them (stream.md §12.2). |
| App password | A per-app WebDAV password (`apw_…` record, secret `lfp-…`, auth.md §7). |
| Path token, PathProfile | `@@LF_…@@` placeholders for device paths; a device's paths (state.md §15, stream.md §7.7). |
| Path mode | `mirror` or `rewrite`: how the machine lays out paths (machine.md §1.3). |
| Data, data set, pack | A big file that moves as pieces instead of through the router's index; what has a version and moves as one; the small files of one data folder as one data set (data.md §1). |
| Manifest | The text that lists a data set's files and their pieces; its id names the version (data.md §3). |
| Data pipe | The straight path between a laptop and an own machine, over SSH with a key that can do nothing else (data.md §6). |
| Own copy, target | A git worktree that Lunafold makes for one session, on a branch of its own (`cpy_…`) / the branch it merges into (copies.md §1). |
| Resume set / lazy set | Session files needed to resume / the rest (state.md §13.3). |
| Host, HostFacts | The Linux server an own machine's container runs on; what is known about it (power.md §1). |
| Power plan | What a laptop has to know to stop and start one own machine: which server it is, and what a stop does there (`PowerPlan`, power.md §4). |
| Start key | A key that can start and stop one server at AWS or Azure and nothing else, sealed in the router (power.md §8). |
| Caps | Plan-dependent limits in effect (config.md §8). |

## 4. Naming conventions

- **Ids**: `<prefix>_<ulid>`, where `<ulid>` is a 26-character ULID in lowercase Crockford base32, generated by whoever
  creates the object.

| Prefix | Object | Prefix | Object |
|---|---|---|---|
| `dep_` | deployment | `prm_` | queued prompt |
| `dev_` | device | `per_` | permission request |
| `spc_` | space and its namespace | `eli_` | elicitation request |
| `apw_` | app password | `trn_` | turn |
| `psk_` | passkey | `req_` | new-session request |
| `wss_` | web session | `wrp_` | terminal wrapper |
| `job_` | command that Lunafold keeps | `run_` | one agent process |
| `cnf_` | guard confirmation | `cer_` | WebAuthn ceremony |
| `lck_` | lock | `psh_` | push address |
| `dtr_` | data transfer | `prj_` | project |
| `yes_` | yes for environment values | `add_` | add of a new server |
| `fwd_` | forward | `cpy_` | own copy of a project |
| `kep_` | folder kept on one computer | | |

  Not ULIDs: agent namespaces `agt_<agent>` (`agt_claude`); session ids are the agent's own (Claude: UUID), for a basic
  agent a UUID of Lunafold's (agent-profiles.md §6.1); WebDAV lock tokens `urn:uuid:<uuid>`; secrets use the formats of
  auth.md §1.
- **Time**: integer milliseconds since the Unix epoch, UTC, in fields named `…At`; durations and sizes carry their
  unit in the name (`…Ms`, `…S`, `…Days`, `…Bytes`); dates inside names (conflict copies) are UTC.
- **JSON**: camelCase keys; enum values, error and warning codes snake_case; message and event types are dotted
  lowercase (`lease.granted`, `turn.started`); absent optional fields are omitted, `null` only where a shape says so.
- **HTTP and env**: Lunafold headers `Lunafold-*`; environment variables `LUNAFOLD_*` (plus the agents' own names);
  WebSocket topics `sessions`, `status`, `files:<namespace>`.
- **Hashes**: lowercase hex SHA-256; CRC-32 as 8 lowercase hex characters; ETags are the quoted `contentId`.
- **Paths**: inside namespaces, relative, `/`-separated, NFC, no leading slash (state.md §5); absolute device paths
  appear only in PathProfile, local config and logs.
- **Versions**: semver strings; Claude Code versions as Claude prints them (`2.1.347`).

## 5. Ownership map

Paths: architecture.md §4.1. A builder changes only its own paths and asks the integration step for contract changes.

| Builder | Owns | Implements |
|---|---|---|
| A1 sync | `app/internal/sync/` | `Storage`, `Syncer`; state.md §2–§12 device side; files-api.md §5–§9 client side |
| A2 state + agents | `app/internal/agentstate/`, `app/internal/agents/claude/`, `app/cmd/fake-acp-agent/` | `AgentAdapter`, `AgentStateSync`, `Tokenizer`; state.md §13–§16; agents.md |
| A3 runtime | `app/cmd/lunafold/`, `app/internal/runtime/`, `app/internal/proc/`, `app/internal/ownfile/`, `app/internal/copies/`, `app/internal/envfile/` | `LeaseOracle`, `EventSink`, `Copies`; stream.md device side; modes.md §5–§6 device side; handoff.md; config.md §1–§3; machine.md §1.2–§1.8 runner side; values.md device side; the CLI commands setup calls (architecture.md §4.2); copies.md |
| A3 jobs | `app/internal/jobs/` | `JobStore`; jobs.md §2 to §8, §11: the wrapper, the keeper, the store, the tools |
| B1 router | `router/` except below | files-api.md; stream.md router side; modes.md; state.md router side; auth.md; config.md §4, §6, §8; values.md §4, §5; `FilesService` |
| B2 web page | `router/web/` | stream.md §6 viewer side; files-api.md client side; auth.md browser side; values.md §2 in the browser |
| B3 WebDAV | `router/src/webdav/` | webdav.md |
| C1 machine | `machine/`, `providers/`, `deploy/`, `.github/workflows/image.yml` | machine.md; `MachineProvider` and `MachineProviderSetup` (the one Fly client); `deploy/install.sh` (the one installer) |
| C2 setup | `setup/`, `.github/workflows/release.yml` | config.md §7; auth.md §3, §6 setup side; machine.md §3.3, §6 setup side (through `providers/` and `deploy/install.sh`); architecture.md §4.2 |
| Integration | `e2e/`, `.github/workflows/ci.yml` | E2E harness, local provider server (machine.md §5), conformance runs |
| Schema agent | `contracts/schema/`, `contracts/examples/`, `contracts/ts/`, `app/internal/contract/` | types, schemas and examples of every shape here |

## 6. Checklists

The lists also name what sleeps in this version (launch.md). Who builds the signed parts stands in trust.md §9.

MUST = needed for the v1 demo loop (prompt from the phone → laptop sleeps → the owner taps Continue and the machine goes
on → laptop wakes → he picks the laptop and the session comes back, files and history intact) and for safety. SHOULD =
v1, but the loop works without it.
COULD = only if time remains. Every item names the section that defines it; test each against your own fakes.

### 6.1 A1 sync

- MUST `Storage` client with retries and stable idempotency keys (architecture.md §5.2; files-api.md §1, §3, §5, §7, §8).
- MUST the single and fixed chunk profiles, `contentId`, CRC-32 (state.md §2.3, D-76); blob missing check and uploads
  (files-api.md §5).
- MUST scanner and watcher (FSEvents on macOS, inotify on Linux, `ReadDirectoryChangesW` on Windows, D-426),
  `fileSyncDebounceMs`, rescan every `fullRescanIntervalS`.
- MUST ignore rules and the never-synced list (state.md §10); path syntax, NFC, case collisions (state.md §5).
- MUST commits with bases, conflict handling and conflict copies (state.md §4, §8); change feed and `feed_expired`
  recovery (state.md §6); atomic local writes (temp file + rename).
- MUST mass-delete guard handling, local restore unless `confirmed` (state.md §9); lock checks (state.md §11).
- MUST `.git` rules: objects before refs, refs deferred until their objects arrive, the git authority, a losing branch
  kept as a branch beside it (state.md §12, D-77, D-400); `Syncer` seam (architecture.md §5.3) incl. `Flush`,
  `WaitApplied`, `Pause`/`Resume`, `Rescan`, `Apply`, `OnLeaseLost`, built by `contract.NewSyncer(SyncDeps)`.
- MUST safe local writes: no follow of symlinked parents (`openat2`/`O_NOFOLLOW`; Windows: D-421), temp file + rename,
  `unsafe_path` (state.md §5.4); re-check size, mtime and inode before replacing a file, re-commit deleted-but-changed
  files (state.md §8.1); what a lost run wrote after its lease becomes conflict copies when another device had the
  session since, what a person changed does not (state.md §8.2).
- MUST tree identity: infer deletes only for paths seen under the current identity and never before the initial
  materialization (state.md §9); the windowed guard client side (state.md §9, D-85).
- MUST `movedFrom` for the folders that were renamed or moved on the disk, all in one commit (state.md §4.1, D-382).
- MUST the extended never-synced list, laptop-only `neverSyncOverrides`, `project_file_contains_secret` scans
  (state.md §10.3); protected paths: hold machine-made changes for `lunafold review` (state.md §10.4); rule files from
  the laptop's own copy (state.md §10.1). Shared constants: `contract.IsNeverSynced`/`IsProtected` (D-83).
- MUST test against `fakes.Storage` with `As`, `SetSessionLease`, `Guards`/`ResolveGuard` (architecture.md §5.10).
- SHOULD batch uploads (`blobBatchMaxBytes`), `uploadConcurrency`, `lock.changed`, CLI history/restore/deleted; sharded
  index rows for large directories (state.md §1).
- COULD per-file progress for the tray.
- Big files: `app/internal/data/` and `app/internal/data/disk/` (data.md §2 to §5), behind `DataStore`,
  `DataKeeper` and `DataRecords` of `dataseams.go`.

### 6.2 A2 state + Claude adapter + fake agent

- MUST `AgentAdapter` for Claude (agents.md §1–§3): finding sessions, resume, tailer → canonical events with stable
  keys and `retract` (stream.md §8.4), turn state, titles, auth status; `AgentSignIn` (agents.md §3.10).
- MUST `AgentStateSync` (architecture.md §5.4): classes and layout, resume and lazy sets, lease-fenced uploads,
  conflict branches, materialization rules (state.md §13).
- MUST sanitization, `redactions.json`, never-synced items, every config string scanned, URL userinfo stripped, the
  extended detectors (state.md §14); file-history backups of never-synced paths stay local (state.md §13.2); the
  device's own secrets become `@@LF_SECRET:…@@` (state.md §15.1); `Tokenizer` and `enc` against
  `examples/state/EncVectors.json` (state.md §15–§16).
- MUST `AgentStateSync.Apply`, built by `contract.NewAgentStateSync(AgentDeps)`; never-leased sessions upload with
  epoch 0 when `LeaseOracle.Registrar` says so (modes.md §5.3).
- MUST hook install/uninstall without clobbering, `HookHandler` (`deps.go`) with `LeaseRequester` and
  `PermissionRelay`, every `UserPromptSubmit` source, one local writer per session (wrapper `stop`,
  `paused(open_in_stale_terminal)`), stale-terminal guard texts (agents.md §4.1–§4.5).
- MUST what a plain terminal waits for (`terminalAsk`), `scheduled` replies, exact failures (agents.md §3.4, §4.1).
- MUST fake ACP agent binary with every scripted command; it may reuse `fakes.ACPAgent` (agents.md §6).
- SHOULD tool setup and `machine-setup.sh` (agents.md §5: linked packages left out, `--ignore-scripts`, as `luna`);
  doctor checks (agents.md §4.6); size warnings.
- COULD adapters for other agents (agents.md §7).

### 6.3 A3 runtime

- MUST CLI (`daemon`, `runner`, `status`, `mode`, `machines`, `sessions`, `projects`, `hooks`, `doctor`, `agent login`,
  `agent logout`, `agent auth set`, `keychain set`, `review`, `spaces allow-secret`), config and Keychain with only
  `device-token` (config.md §1–§2), control socket (config.md §3), and `first-look` for setup alone (architecture.md
  §4.2).
- MUST admin tokens only through the device-authorization flow and only in memory (auth.md §4.1); bring-back with the
  laptop's device token (auth.md §4.3); `lunafold agent auth set` with a one-hour Fly token, never stored (auth.md §11).
- MUST device WebSocket: hello, acks, in-flight limit, heartbeats, reconnect with backoff, close codes, User-Agent
  (stream.md §1–§5, §8.8, §11).
- MUST leases: ack grants, `lease.renew`, self-fencing, revoke, release, idle release, `lease.request` (modes.md §5–§6).
- MUST the owner's yes: `owner.json`, keys only from the first contact, every check of the signature, its end (auth.md
  §4.5); agent modes only from a pick, one agent for one pick (modes.md §6.1).
- MUST handoff steps R1–R6 and A1–A6 and every scenario (handoff.md); continuation (handoff.md §11, agents.md §3.7).
- MUST ACP client and process lifecycle (agents.md §2.3–§2.4), tested against `fakes.ACPAgent`; prompt delivery,
  cancel, permission and elicitation relay (stream.md §5, §10); auth failures inside a turn pause the session and
  re-queue the prompt (agents.md §3.6).
- MUST macOS will-sleep/did-wake, Linux's logind `PrepareForSleep` with a delay lock (D-184) and Windows' power notices
  (D-429) → `presence.sleeping`/`presence.awake` within the sleep budget, with the split budget and no release while the
  agent runs (handoff.md §2.1, §3; D-185); presence only after a full wake, not a dark wake; on Linux and Windows the
  freeze watch for a wake nobody announced (modes.md §2; D-186).
- MUST runner mode: env, enrollment, SIGTERM, idle exit, Claude version install, health file (machine.md §1.4–§1.8);
  runner as root and agents as `luna`, not dumpable, device token in root-only `/data/state` (machine.md §1.2, D-81);
  the `/data` layout with owners and modes recreated at every start, `/.fly` locked, npm flags
  `contract.MachineNpmConfigArgs()`, device token sources in order (machine.md §1.2, §1.4); logging rules (machine.md
  §1.8); `LUNAFOLD_ACP_AGENT_COMMAND` for tests (config.md §5); `lunafold setup` (architecture.md §4.2).
- MUST jobs: the keeper, the store and `lunafold jobs` (jobs.md §4 to §6, §8, §11); the list, `job.read`, `job.stop` and
  `job.ended` of a server and of a computer (§10, §12); a server's outer process (machine.md §1.5). Not switched on: the
  wrapper, the tools and the text for a session (§3, §7, §9).
- MUST `LeaseOracle` and `EventSink` (architecture.md §5.6–§5.7); wiring of all seams (architecture.md §5.1).
- MUST own copies on one device: the engine behind `Copies` and the command `lunafold copies`, tested with the real git
  (copies.md).
- MUST `presence.owner` while a session is open in a terminal: how long the computer and that terminal were idle (push.md
  §4).
- MUST environment values: a machine's key, finding, sealing, asking, writing, making and taking out (values.md §2 to
  §7); a computer's key, sealing for the owner's other computers and writing here (§10), the owner's key (§11.3).
- SHOULD forwarded ports: the runner's list of listening ports and its end of the tunnel (machine.md §1.9, stream.md
  §12.2–§12.3); the laptop's listeners, their request check and `lunafold ports` (stream.md §12.4, files-api.md §13.1).
- SHOULD `lunafold claude` PTY wrapper (agents.md §4.5); tray (build-tagged) with status; token rotation.
- MUST stopping and starting an own machine (power.md §10 to §14): `runner facts` and `runner helper`, the
  provider's own tool on a laptop, Wake-on-LAN, making a start key (power.md §1, §5–§8.1).
- COULD prompt injection into an idle TUI (`inject_prompt`, config.md §3).
- Big files: the data pipe's two ends in `app/internal/runtime/datapipe/`, `lunafold runner data-pipe`
  and who uses a file in `app/internal/data/inuse/` (data.md §5.7, §6).

### 6.4 B1 router

- MUST routing order, `run_worker_first`, wrangler config (config.md §4); error catalog (files-api.md §3).
- MUST auth: passkeys, codes, tokens, web sessions (7-day idle, 30-day absolute), bootstrap and recovery
  (`bootstrap_disabled`, constant-time compare, recovery revokes everything), app-password verification, Origin/CSRF,
  security headers, rate limits (IPv6 /64, `auth_failures_high`, ceremony cap), scope matrix (auth.md §1–§12).
- MUST step-up (`stepUpAt`, `stepUpMaxAgeMs`, `stepUpApproveMaxAgeMs`, `403 step_up_required`), admin-token requests
  (device-authorization flow, `adminTokenTtlMs`), `security_event` warnings (auth.md §4, files-api.md §15).
- MUST the owner's yes: statement and challenge, one asked passkey, `owner` for every device, taking it back (auth.md
  §4.5); `pickedModeId` only from the owner's routes (modes.md §6.1).
- MUST DO `Control` with a compact SQLite schema; device and viewer WebSockets with hibernation and the auto-response
  heartbeat; presence (stream.md §1–§7; modes.md §2).
- MUST session registry and states, desired runner, picks, leases and fencing, prompt queue, machine lifecycle
  with the provider (modes.md; machine.md §4).
- MUST events: idempotent insert, ephemeral relay, replay, retention (stream.md §8–§9).
- MUST files: blobs, index, commit evaluation in the order of state.md §4.2 (idempotency per principal and
  `idempotency_expired`, never-synced and protected paths, `parent_not_dir`, git authority, budgets), change feed,
  history, restore, deleted, purge, GC with `touchedAt`, checkpoints, conflict copies, guards (windowed mass delete,
  mass change, recent other writer; `guard.resolved` through the outbox), locks (state.md §1–§12; files-api.md §5–§8);
  web blob reads only for referenced hashes (files-api.md §5); downloads and zip with `symlinks=1` (files-api.md §9).
- MUST projects: found in commits, `.git` files and registrations, ids that never change, the list, `projectId` of a
  session, `folder_moved` (state.md §17; files-api.md §6.1, §10.6; stream.md §6).
- MUST budgets and limits: bucket bytes, daily uploads, versions, events, dead properties, locks; machine time and API
  spend → `paused(budget_exceeded)` (files-api.md §3.3, modes.md §11, config.md §9); `LUNAFOLD_MACHINE_IMAGE` compared
  with `ProviderStatus.image` by `sameImage` at each runner hello (machine.md §1.1); the provider built with providers/
  `createProvider` (machine.md §4).
- MUST sessions, uploads, editor saves, devices, enrollment, machine, settings, status, health routes (files-api.md
  §10–§15); `FilesService` for B3 (webdav.md §12); Free caps and `platform_quota_exceeded` (config.md §8–§9).
- MUST push notifications: the rules, the key and addresses, sending with retries on the one alarm, the routes, and a
  test that decrypts every byte that goes out (push.md §1–§3, §5–§7, §9).
- MUST environment values: names, sealed copies with their versions, key changes, the owner's yes (values.md §3.2,
  §4.2, §4.3, §5), the owner's computers with the hour (§10), the owner's keys (§11).
- SHOULD `lock.changed`, `POST /v1/admin/rotate-token`, share target route, checkpoints to the bucket, DO storage
  warnings (files-api.md §3.2).
- MUST the order of a stop, a start and a restart, their routes, and what a session does meanwhile (power.md §10 to
  §14, modes.md §8.1).
- SHOULD the start key of a server at AWS or Azure: sealed, checked every day, its four routes (power.md §8.2–§8.6).
- SHOULD forwarded ports: the records, states and routes (files-api.md §13.1, stream.md §12.1), the tunnel's two sockets
  (stream.md §12.2) and the count of the free day (stream.md §12.5).
- COULD `image` prompt blocks with `lunafold-blob:` URIs (modes.md §7).

### 6.5 B2 web page

- MUST PWA shell and Home Screen install; passkey registration from the setup link and sign-in; `Lunafold-Request: 1`
  on every non-GET (auth.md §2–§5, §8).
- MUST viewer WebSocket with topics, `session.subscribe` replay, live events, reconnect (stream.md §1, §3–§4, §6, §9).
- MUST session list and chat: render canonical and ephemeral events, prompt, queue, cancel, pick the device, retry,
  approve/deny, elicitation forms (stream.md §8, §10; files-api.md §10).
- MUST status, machine controls and sizes, paused and error reasons (files-api.md §13–§14; modes.md §3).
- MUST Files tab: browse, view (text, code, PDF, images, Excel as tables), upload with WebCrypto hashing, download file
  and zip (files-api.md §7, §9, §11.1); conflicts and guard confirmations (files-api.md §8.7–§8.8).
- MUST app passwords: create (shown once), list, revoke, with the WebDAV URL and suggested apps (files-api.md §15;
  webdav.md §11).
- MUST CodeMirror 6 editor with the editing lock, base = ETag of the loaded content, `409` with `current: null` → save
  as new (files-api.md §11.2); open in app by download and "replace with new version" (files-api.md §11.3).
- MUST step-up passkey prompts for the actions of auth.md §4.4; approving admin-token requests with the user code;
  protected-path writes with `allowProtected` (state.md §10.4); guard confirmations with step-up.
- MUST the five permission modes by the names of `SESSION_MODE_NAMES`, one card for the owner's yes, and the default for
  new sessions (modes.md §6.1, auth.md §4.5, config.md §6).
- MUST rendering rules of auth.md §9: inline types, PDF framing, blob URLs, links, bidi and zero-width characters,
  permission and elicitation display; SheetJS 0.20.3 from the CDN tarball, not npm (SEC-19).
- MUST push notifications: turning them on, the switches, "Send a test", the Home Screen step on an iPhone, the service
  worker, `viewer.screen`, and showing what rang on opening (push.md §4, §8).
- MUST the browser's half of the seal, loaded only where it is used, tested in Chromium and WebKit (values.md §2);
  the lines of a computer's page (§10.6) and the owner's key (§11), in a part of their own.
- SHOULD share target with caps, hold and an explicit confirm (files-api.md §11.4); history, restore, recently
  deleted, purge; devices, passkeys, web sessions and WebDAV lock screens.
- COULD offline shell, image prompts.

### 6.6 B3 WebDAV

- MUST everything in webdav.md §1–§10 against the in-memory `FilesService` fake (webdav.md §12.4), in particular:
  HTTPS only and `app_password_exposed` (§1); read-only and protected-path refusals (§1); dead-property caps and
  text-only rendering (§4.2); symlinks omitted, only GET records `seen` (§5); implied bases 4–6 and conflict copies
  (§6); Overwrite guard, MOVE split with `movedFrom`, recursive DELETE guard (§7.2, §7.4); LOCK limits,
  `locksPerPrincipalMax`, `webdavLockBlockMaxS`, expired-lock tombstones (`locks.tombstone`, §7.3); the status mapping
  (§10).
- MUST litmus `basic copymove props locks` passing against `wrangler dev`; Finder and rclone behaviour (webdav.md §11).
- SHOULD Windows quirks, `X-OC-Mtime`, quota properties.
- COULD anything beyond class 1 and 2.

### 6.7 C1 machine image, providers, deploy

- MUST image per machine.md §1.1–§1.3 with the entrypoint (machine.md §1.5) and health command (machine.md §1.8), for
  `linux/amd64` and `linux/arm64`, public on GHCR; pip `--require-hashes`, `npm ci` from committed lockfiles, Actions
  pinned by SHA, `image.yml` outputs the index digest for `release-digests.json` (machine.md §1.1, architecture.md
  §4.2); root runner, agents as `luna`, `/opt/lunafold/empty.npmrc`, the `/.fly/api` test (machine.md §1.2);
  `MachineProvider` with `CreateProvider` and every `MachineProviderSetup` member (`orgs`, `regions`, `findApps`,
  `createApp`, `createVolume`, `deleteVolume`, `createMachine`, `findMachine`, `updateImage`, `setSecrets`,
  `updateForSecrets`, `mintDeployToken`, `destroy`), so setup needs no Fly client of its own (machine.md §2, §3.3).
- MUST Fly provider: calls, state mapping, waits, rate limits, failure codes, sizes and prices, token expiry, the
  capacity fix (machine.md §3).
- MUST own-machine provider and `deploy/compose.yaml` with the image digest, `deploy/install.sh` (machine.md §6); local
  provider client (machine.md §5).
- SHOULD Docker `HEALTHCHECK` (machine.md §1.8); measured image size and cold-start time (DECISIONS.md open questions).
- COULD OCR packages; `rootfs.size_gb`.

### 6.8 C2 setup

- MUST `npx lunafold@<exact version>`, with `init` or without, producing every output of config.md §7 in the order of
  architecture.md §3.5, idempotent on re-run; npm publishing with trusted publishing and provenance (the first version
  by hand with 2FA, D-108), `release-digests.json` from the release job (architecture.md §4.2).
- MUST Cloudflare: bucket (not public, scoped R2 token), Worker deploy with vars and secrets from a 0700 temp file
  deleted in `finally`, invocation logs off, "Always Use HTTPS" with a custom domain (config.md §4), workers.dev URL;
  setup's own wrangler sign-in, ended on every way out; no question about the account, a name or the plan, no Worker
  touched that is not Lunafold's, and a hub that this computer does not know is never taken over (config.md §4, §7).
- MUST show the first line before anything but the package itself is loaded; Cloudflare's tool comes behind the screen,
  only in a run that needs Cloudflare, once for each version (config.md §7, D-917 to D-921).
- MUST, for a deployment that has a Fly server from before (D-647), Fly through providers/ `createFlyProvider`: org
  token, app, volume, machine, secrets, one deploy token with expiry `flyTokenExpiryHours`, region, plan, adoption and
  image updates (machine.md §3.3); `LUNAFOLD_MACHINE_IMAGE` (machine.md §1.1); no Fly token on the laptop; or own
  machine with an enrollment code through the packaged
  `deploy/install.sh`, over SSH or the hash-checked one-liner (machine.md §6; auth.md §3).
- MUST bootstrap (auth.md §6; files-api.md §15); binary install checked against `release-digests.json` and, with
  `gh`, `gh attestation verify` (architecture.md §4.2); config, `lunafold keychain set device-token` from stdin
  (config.md §2), launchd agent, `lunafold hooks install`; an API key straight into machine secrets (D-25), or Claude's
  own sign-in on the server (D-355).
- MUST passkey link and QR, fragment removed with `history.replaceState`, one line that names the device which made the
  passkey and how to shut it out (auth.md §3, D-643); nothing of the folder leaves this computer before that (D-642).
- MUST ask nothing in a first setup, a run after a cut, an update and a repair; every stop says what exists now, ends
  setup's Cloudflare sign-in and names one fix; without a terminal and without an option setup changes nothing (D-642,
  D-645; config.md §7).
- MUST say "Full moon: setup is done." only when that is true (config.md §7, D-646).
- SHOULD custom domain option (D-47); uninstall path.
- COULD pushing the image to `registry.fly.io/<app>` when GHCR is private.

### 6.9 Integration step

- MUST conformance: every example validates against its schema in Go and TypeScript; the PathRules, EncVectors,
  PowerProviders, PowerErrors and SealVectors examples match both languages' constants and functions.
- MUST E2E harness: router under `wrangler dev`, a laptop instance and a runner instance with different HOME and space
  paths (`rewrite`), the fake ACP agent, the local provider (machine.md §5; DESIGN §14).
- MUST the demo loop above, plus a phone edit over WebDAV at a hub without a list of machines (webdav.md §13).
- SHOULD deploy smoke test on a real workers.dev (WebDAV methods, BIC with client User-Agents); rclone scripted client.
- COULD the chaos list from PLAN ahead of its own phase. (Done in that phase: `e2e/chaos/`, `make chaos`, outside
  `make test`; docs/chaos/REPORT.md.)

## 7. What "never synced" covers (SEC-2)

The never-synced list (state.md §10.3) keeps matching files out of every namespace, and the router refuses their
paths. A file that synced before its name was listed stays where it is (state.md §10.3, D-562).
The list does not cover what an agent reads or prints: transcripts and `tool-results/` keep tool output byte for byte
(D-29), so a secret an agent displayed reaches the bucket and the owner's other devices. Lunafold narrows this:
events are redacted before they leave the device (stream.md §8.7), file-history backups of never-synced files stay
local (state.md §13.2), a device's own secrets and the tokens of a Claude login are replaced in uploads (state.md
§15.1). A secret that synced stays at the hub in this version, since nobody can purge it (files-api.md §8.10): it has to be
changed at its maker. User-facing text must therefore say "never synced as files; agent transcripts can contain secrets an agent displayed". Whether PLAN changes its wording is the owner's
decision (DECISIONS.md open questions).
