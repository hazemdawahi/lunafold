# Agents: adapter seam, Claude adapter, TUI integration, fake agent, Codex adapter

Implemented by: A2 (Claude adapter, transcript tailer, hooks, tool setup, fake ACP agent), A3 (ACP client, runner,
wrapper, hook transport). Sources: docs/research/acp.md, claude-state.md, the ACP schema `schema-v1.39.0`. Limits are
config.md §9 names.

## 1. AgentAdapter (Go seam `app/internal/contract`, agent-agnostic)

The runner (A3) is a generic ACP client; everything agent-specific sits behind `AgentAdapter`. Nothing outside the
adapter may assume Claude.

An adapter whose agent can run each of its commands through `lunafold-sh` (jobs.md §3) is a `CommandKeeper` too, an
optional interface that no adapter has yet. `KeepCommands(meta, run, cliVersion)` returns `_meta` with what does that and
offers the agent the tools (§2.4). `PutBehind(update)` is the agent's own id of a command that this `tool_call_update`
says went into the background, else empty. What every adapter has:

| Method | Returns | Semantics |
|---|---|---|
| `Kind()` | `"claude"` | agent id; namespace `agt_<kind>` |
| `Capabilities()` | `AgentCaps {acpResume, acpLoad, acpList, elicitationForm, tuiHooks, builtInContinuation: bool}` | Claude: all true |
| `Spawn(ctx, SpawnOptions{cwd, credential, logDir})` | process with stdin/stdout pipes, own process group | §2.1–§2.3 |
| `ClientCapabilities()` | ACP `ClientCapabilities` JSON | §2.4 |
| `ListLocal(ctx)` | `[]LocalSession{sessionId, cwdAbs, startAbs, transcriptPath, createdAt, updatedAt, title, stateBytes}` | sessions on this device's disk (§3.1) |
| `Locate(ctx, sessionId)` | `SessionFiles{transcript, sessionDir, fileHistoryDir, uploadsDir, scratchpadDir}` | device paths, by scanning (never by computing `enc`) |
| `StateMap(ctx, sessionId)` | `[]StateFile{logicalPath, devicePath, class, tokenize, set: resume\|lazy}` | state.md §13.2 rows for the session |
| `SharedAndConfigMap(ctx, spaces)` | same for `shared`/`config` classes | state.md §13.2. A folder, file or symlink of the config trees that a path rule skips (state.md §13.5) is listed once as a `StateFile` with `skip` set to the reason (`cache_dir`, `git_dir`) and is not entered; a `StateFile` with `skip` set is never uploaded |
| `Sanitize(logicalPath, bytes)` | sanitized bytes + `[]Redaction` | state.md §14 |
| `ProjectDirName(cwdAbs)` | string | state.md §16 |
| `Tail(r, checkpoint)` | `[]CanonicalEventInput`, new checkpoint, `rewritten bool` | §3.3 |
| `TurnState(ctx, sessionId)` | `idle \| mid_turn \| awaiting_permission \| unknown` | §3.4 |
| `Title(ctx, sessionId)` | string or empty | §3.5 |
| `AuthStatus(ctx)` | `AgentAuthStatus` | §3.6 |
| `ContinuationEnv()` | env pairs | §3.7 |
| `ContinuationPrompt(Continuation)` | string | handoff.md §11 |
| `TUIResumeArgv(sessionId, prompt)` | argv | `["claude", "--permission-mode", mode, "-r", id]` + prompt; the mode is the one that this device's hooks saw in a terminal last (§2.4) |
| `Hooks()` | `HookInstaller` or nil | §4.2 |
| `SessionMeta(picked)` | JSON or nil | `_meta` of every `session/new` and `session/resume`: it turns off, inside the agent, the modes in which a model or nothing answers, but for the owner's pick among `OWNER_YES_MODES` (empty: none; §2.4, D-347, D-375) |
| `SessionMode(ctx, sessionId)` | string or empty | the permission mode of the transcript's last prompt (§2.4) |
| `FolderTrust(ctx, rootAbs, cwdAbs, picked)` | `FolderTrust {items: [TrustItem {group, name, digest}], agentTrusted}` | what the session folder's own files can make the agent run, read from this device's disk only (never by running git), and whether the agent itself trusts the folder there (§3.9); `rootAbs` is the space's folder, which the digests are relative to, `picked` the owner's pick as in `SessionMeta`. Required: a device without it does not build |

An adapter also has these four, when its agent needs them (Go: `contract.CutReplier`, `contract.SessionGuard`,
`contract.TranscriptChecker`, `contract.SessionSplitter`; Claude's has only the last, Codex's has all, §8):

| Method | Returns | Semantics |
|---|---|---|
| `CutReply(sessionId)` | message id, text, ok | what the session's last reply said last and the agent keeps in no file: a message that was cut, or an answer that the agent gave by itself. The runner asks when a reply has ended and its transcript is sent, keeps the text as the event `cut:<messageId>` (stream.md §8.4), and hands it to the next agent when the reply goes on (`cutText`, handoff.md §11 rule 12). While the agent still runs the answer can take up to `agentExitWaitMs`: the agent's file has to hold the end of the reply first |
| `WhileClosed(sessionId, write)` | error | runs `write` while no program of the agent can open the session on this device; `open_in_terminal`, without running `write`, when one has it open |
| `CheckTranscript(sessionId, transcript, fromServer)` | error | whether a stored transcript, in this device's form, may be put on this device; asked before anything of the session is written. For an agent that takes more from the file than the conversation, such as programs that it starts or what it may do unasked. `invalid_state` with a sentence for the owner when it may not (§8.5). `fromServer`: a machine, or a device that nobody knows, wrote it last |
| `Split(sessionId, text, seed, suffix)` | new id, text | a second session out of a copy that went its own way (state.md §13.9): the whole session text, in this device's form, under a new id and with `suffix`, the computer's name, in its title. The same session and seed always give the same id, also for a longer text; no clock. `not_supported` for a session that cannot be split. **Claude:** the new id stands in the `sessionId` of every line, and one `custom-title` line at the end has the title; `forkedFrom` and every `thinking` block stay as they are. **Codex:** the new id stands wherever the file names its own session, always as a whole string: in the first line `id` and `session_id`, and further down `thread_id` and `session_id` of the events that repeat it. It is a UUIDv7, since the file's name and folder come from it, and its time is that of the old id, or of the first line when the old id has none. Codex keeps a session's name in no session file (§8.5), so `suffix` is not used and Codex's list shows the first words of the old session for both |

## 2. Claude adapter: process, environment, ACP

### 2.1 Pins and installation

- ACP adapter `@agentclientprotocol/claude-agent-acp@0.118.1` (exact; `claudeAgentAcpVersion`), bin `claude-agent-acp`
  → `dist/index.js`, Node ≥ 22 (Lunafold requires Node ≥ 22.19 everywhere). Its tree (the adapter,
  `@agentclientprotocol/sdk` 2.15.0, `@anthropic-ai/claude-agent-sdk` 0.3.347, `diff` 9.0.0, `zod` 4.6.7) declares no
  install scripts (`npm view`, 2026-12-16).
- Both sides install it from one committed lockfile, `machine/acp/` (`package.json` and `package-lock.json`: the
  pinned version and every package's integrity hash), with the same `npm ci --omit=dev --no-audit --no-fund
  --no-update-notifier --userconfig /dev/null --globalconfig <empty file> --ignore-scripts --omit=optional --prefix
  <tree>` (`--omit=optional` skips the SDK's own ~313 MB `claude` binaries; `--no-update-notifier`: no registry request
  for npm's own version, and no notice at the end of npm's output), into a temporary folder that gets the marker
  `.lunafold-install` (`lockfile sha256:<hex>`) last and is then renamed into place. A tree whose marker matches the
  lockfile is kept; any other is replaced.
  - Laptop (DECISIONS.md D-111): setup (`npx lunafold@<version> init`, which `lunafold setup` runs) installs it in
    every run, before the router step, into `~/.lunafold/agents/claude-agent-acp/0.118.1/` (about 80 MB), from the
    copy it ships as `assets/acp/` (dev mode: the checkout's `machine/acp/`), with the owner's `npm`, under setup's
    lock, within `claudeInstallTimeoutMs`; npm's environment is only `PATH`, `HOME`, a temporary cache and those of the
    proxy and CA variables `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` (each in either case) and `NODE_EXTRA_CA_CERTS` the
    owner set, with those that tell Node to take the system's certificates: `NODE_USE_SYSTEM_CA`, `SSL_CERT_FILE`,
    `SSL_CERT_DIR` and, of his `NODE_OPTIONS`, only `--use-system-ca` and `--use-openssl-ca` (D-919).
    Before the renames setup fsyncs every regular file and every folder of the new tree, marker included,
    each folder after what it holds and the tree last (8 at a time; 1.2 to 7.4 s for the 80 MB adapter tree of 9,731
    files and 844 folders on a busy Apple-silicon Mac), so a crash or a power loss after them cannot leave a tree of empty
    or partial files; a failed fsync counts as a failed install. After the renames setup fsyncs the folder, then
    deletes the old tree; when that fails, the install still counts and the old tree stays as a leftover. Without the
    lockfile, npm or the registry, or when a file cannot be read or written, it warns with a hint for the cause
    (network, permissions, disk space, or the error itself) and goes on. Doctor's fix is `lunafold setup --adapter`
    (`init --adapter`, D-119): this step alone, under setup's lock, with no question and no other step, which exits 1 while
    the adapter is not installed. The daemon needs no restart: it looks for the adapter at each session start, and
    doctor reads its version from disk (a daemon still running an older binary, after a setup that stopped before
    restarting it, looks for its own adapter version until it restarts). npm output without an error code counts as network (npm 10.9 prints only
    "Exit handler never called!" when it cannot reach the registry), and as npm's debug log goes with the temporary
    cache, the warning adds the last request that log says failed. A failed install keeps the tree that was there.
    Other versions go once no daemon may run them (D-116), since a daemon starts its own version and node loads the adapter's
    modules lazily: setup records the version it last started the daemon with and those of the binaries it installed
    since (launchd may have started one), with the last binary's SHA-256. A run that finds another binary (from a setup
    that keeps no such record, which may have restarted the daemon with it) drops the record, and no version goes until
    setup restarts the daemon. Each run removes the leftovers (`.<name>.partial`) of interrupted runs and failed
    removals, then the version folders the record does not name, each renamed to `.<version>.partial` first. Uninstall
    removes all of `~/.lunafold/agents/` but the owner's own files (agent-profiles.md §8).
  - Machine: the image carries only the lockfile (`/opt/lunafold/acp/`, D-110); the runner installs it from its first
    start on into `<LUNAFOLD_DATA>/acp/0.118.1/`, under the volume's install lock (machine.md §1.7). Every npm on the
    machine gets the same proxy and CA variables from the runner's environment, those set (Go:
    `contract.NpmPassthrough`, setup's `NPM_PASSTHROUGH`).
- The Claude CLI is never the SDK's bundled one: `CLAUDE_CODE_EXECUTABLE` always points at the installed `claude`
  (laptop: `agents.claude.executable` or the first `claude` on `PATH`, resolved with `realpath`; on Windows
  `agents.claude.executable` or the `claude.exe` that agent-profiles.md §2.2 finds, D-866; machine: machine.md §1.7).
  Its version must be ≥ `claudeCodeMinVersion` (adapter requirement) or the runner refuses to start it
  (`agent_start_failed`, details `{cliVersion}`).

### 2.2 Command and environment

Command: `node <prefix>/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`, cwd = the session's cwd on
this device (must exist), new process group, stdin/stdout = ACP, stderr → `<logs>/agent-<sessionId>.log` (the runtime
passes `SpawnOptions.LogName`: `agent-<requestId>.log` for a `session.create` before the session id exists; empty →
`agent-<ULID>.log`).

| Variable | Value |
|---|---|
| `CLAUDE_AGENT_ACP_PROTOCOL` | `v1` (`acpProtocolVersion`) |
| `CLAUDE_CODE_EXECUTABLE` | absolute path of `claude` (§2.1) |
| `CLAUDE_CODE_RESUME_INTERRUPTED_TURN`, `CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS` | `1` (§3.7) |
| `CLAUDE_CONFIG_DIR` | only when the user set it on the laptop (`agents.claude.configDir`); never on the machine |
| `DISABLE_AUTOUPDATER`, `DISABLE_UPDATES` | `1` on the machine |
| `CLAUDE_CODE_TMPDIR` | machine in `mirror` path mode: `/private/tmp` (temp paths then differ from the Mac's only in the uid, state.md §15) |
| `LUNAFOLD_ACP` | `1` on the laptop: the agent's `claude` runs the user's hooks too, and Lunafold's then do nothing (§4.3) |

- **Laptop**: the agent inherits the daemon's environment (the user's own login and settings) minus every `LUNAFOLD_*`
  variable but the table's and minus the "Never set" variables below.
- **Machine**: the environment is built from an allowlist: `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`, `LC_*`,
  `TZ`, `TERM`, `NODE_OPTIONS`, the table above, and at most **one** credential (DESIGN §16.12): `ANTHROPIC_API_KEY`, or
  `CLAUDE_CODE_OAUTH_TOKEN` on a machine set up with a pasted `claude setup-token` token before D-355. With none, Claude
  Code uses its own login in the agents' home (§3.10). **Of an API key and a login the newer one counts**: once the
  agent has signed in on the machine after the key was set (`LUNAFOLD_AGENT_CREDENTIAL_SET_AT`, machine.md §1.4;
  without that date it counts as older), the runner removes the key from its own environment and passes it to no
  agent it starts from then on; its value stays one of the device's own secrets (state.md §15.1). A token is dropped the
  same way after any sign-in, whatever its date: an older install.sh or CLI can still write one. Never passed:
  `LUNAFOLD_*`, `FLY_*`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`,
  `CLAUDE_CODE_USE_FOUNDRY`, `CLAUDE_CODE_OAUTH_REFRESH_TOKEN`, `ANTHROPIC_PROFILE`, `ANTHROPIC_FEDERATION_RULE_ID`,
  `ANTHROPIC_ORGANIZATION_ID`, `AWS_*`, `GOOGLE_*`. If both credentials are present, the runner keeps
  `CLAUDE_CODE_OAUTH_TOKEN`, drops `ANTHROPIC_API_KEY` (the API key would otherwise win and bill the API account) and
  reports warning `multiple_credentials`.
- Never set: `CLAUDE_CODE_SKIP_PROMPT_HISTORY`, `CLAUDE_CODE_TRANSCRIPT_LOCAL_GC`, `--bare`, `--no-session-persistence`.
  The synced `config/settings.json` drops both variables from `env` (state.md §14.1, CR-32), and the machine image sets
  `cleanupPeriodDays` ≥ `historyRetentionDays` in `/etc/claude-code/managed-settings.json` (machine.md §1.2), so synced
  settings can never trim the transcripts Lunafold syncs.
- **Tests only** (IM-16): `LUNAFOLD_ACP_AGENT_COMMAND` = a JSON array of argv that replaces the adapter command above
  (for example `["/path/fake-acp-agent"]`); the Claude adapter honours it on both device kinds, and the local machine
  provider (machine.md §5) sets it to `fake-acp-agent`. Never set in production images or by setup.
- **Machine user** (SEC-8): the runner runs as root and starts the agent as `luna` (uid 1000) with this environment;
  the agent can still read its own credential or login (residual risk, machine.md §1.2). The user is fixed when the
  adapter is built (`SpawnOptions` has no uid). The agent's `PATH` is the image `PATH` plus `:/data/npm-global/bin` (the
  tool setup prefix, §5), and in front of it the folders of the project's own tools (environment.md §10.5), which come in
  `SpawnOptions.ExtraEnv`; the runner's own `PATH` holds only root-owned directories.

### 2.3 Lifecycle

One adapter process per running session. Start → `initialize` → `session/new` or `session/resume` → prompts. Stop:
`session/cancel` if a turn runs, answer open requests `cancelled`, close stdin, wait `agentExitWaitMs`, then SIGTERM and
SIGKILL the process group (orphaned `claude` children, adapter issue #1011). The agent has ended only once its whole
process group has: the adapter ends at once when its stdin does, and its `claude` can work on (D-402). An adapter that
ended in order has told its `claude` to end, which gets 2 s for it. After that, or at once when the adapter crashed, the
group gets SIGTERM, then SIGKILL after 2 s. On Windows the group is a job object that no signal reaches: it ends at once
where this file says SIGTERM (D-428). The runner reads stdout continuously even with no viewer (adapter issue #1269)
and keeps no line-length limit (transcript-sized lines exist). Writes to the adapter's stdin (requests,
`session/cancel`, answers) go out one frame at a time, each in pieces of at most 64 KiB, and each piece must go through
within `agentExitWaitMs`: when one does not (the adapter stopped reading and the pipe is full, or it reads less than 64
KiB per `agentExitWaitMs`, about 13 KB/s at the default, although it reads), the adapter counts as crashed, so its calls
fail with `agent_crashed`, `session/cancel` and the stop wait for it no longer, and its process group gets SIGTERM, then
SIGKILL after 2 s, as at the end of a stop (DECISIONS.md D-117). A write waits without a bound of its own for the frame
before it while that frame's pieces go through, so a `session/cancel` behind a large prompt (an inlined image of up to
32 MiB) waits as long as the adapter keeps reading that prompt. A turn that ends `agent_crashed` once the runner began
to send `session/cancel` for it (the owner's `session.cancel` or the turn limit), whether that write got stuck or the
adapter crashed after reading it, or once the owner cancelled it after its adapter ended, ends `cancelled` instead, as
the cancel asked (the turn limit's notice included, D-124): a new adapter replaces the old one, with no continuation
prompt. It resumes with `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` and may continue the turn by itself: a turn it starts
within `continuationDetectMs` is reported as a continuation (`turn.started {source: continuation, prompt: null}`,
handoff.md §11 rule 2), gets `session/cancel` right after that `turn.started` and ends `cancelled` once the transcript
shows its end (§3.4), or at once when its adapter ends first, and then another new adapter replaces that one in the same
way. Replacements count as crash restarts do: after 3 in a row with no turn that ends otherwise, the runner replaces no
more, the session goes idle with no adapter (the next prompt starts one), and a handoff then hands on `{needed: false}`,
as the owner cancelled. So does a release that comes while such a built-in continuation, or its cancel, still runs. Then
the session goes idle; a `lease.revoke {turn_end}` that comes meanwhile, from the cancelled turn's end on (while its
`turn.ended` waits for the router's ack too), waits for this. Any other crash during a turn restarts the adapter and
continues the turn (CR-24), a built-in continuation's too: it ends `agent_crashed` as soon as its adapter ends, unless
the transcript already shows the turn's end: then it ended by itself (`end_turn`, or `cancelled` when cancelled), and
the session goes idle with no adapter.

### 2.4 ACP client contract (hand-written Go JSON-RPC client, DESIGN §16.11)

- Newline-delimited JSON-RPC 2.0 over stdio; no line limit; unknown fields kept as raw JSON when relaying.
- `initialize`: `{protocolVersion: 1, clientInfo: {name: "lunafold", title: "Lunafold", version}, clientCapabilities:
  {fs: {readTextFile: false, writeTextFile: false}, terminal: false, auth: {terminal: false}, elicitation: {form: {}},
  session: {compaction: {}, notices: {}}}}`. Not advertised: `plan` (the adapter then sends whole-plan `plan` updates),
  `subagents`, URL elicitation, unstable features (cursors, `token_usage`, fork, rewind, quota, `_session/*`).
- Methods used: `session/new {cwd, mcpServers: [], _meta}`, `session/resume {sessionId, cwd, mcpServers: [], _meta}`,
  `session/prompt`, `session/cancel` (notification), `session/set_mode`, `session/close`; served: `session/update`
  (notification), `session/request_permission`, `elicitation/create` (form mode). `fs/*` and `terminal/*` requests are
  answered with JSON-RPC "method not found".
- `session/load` is not used in v1 (replay is slow on long sessions, adapter issue #1721); history comes from the
  transcript tailer.
- Prompt content: `text` blocks as given; `image` blocks with a `lunafold-blob:` URI are fetched (`GET /v1/blobs`)
  before `turn.started`, so that a session that is moved meanwhile leaves the prompt in the router's queue, and are sent
  with base64 `data`. One that cannot be read at the moment is asked for again (handoff.md §11 rule 7).
- Updates: every `session/update` goes to (1) the ephemeral relay (allowed variants, stream.md §8.6), (2) the
  SessionSnapshot (`available_commands_update`, `config_option_update`, `current_mode_update`, `usage_update`,
  `session_info_update`), and (3) canonical events only for the turn-end `usage_update` (key `usage:<turnId>`) and
  `current_mode_update`; all other canonical events come from the transcript (§3.3).
- Commands that outlive the agent (jobs.md; not switched on: `KeepCommands` is not written for Claude yet, and no session
  gets any of this). `_meta.claudeCode.options` (below) also gets `disallowedTools: ["Monitor"]`; `mcpServers: {lunafold:
  {type: "stdio", command: <lunafold>, args: ["mcp"], env: {LUNAFOLD_RUN: <run file>}, alwaysLoad: true}}`; in
  `settings.permissions.allow` the four names `mcp__lunafold__jobs_list`, `…_read`, `…_wait`, `…_stop`; and `settings.env`
  with `CLAUDE_CODE_SHELL_PREFIX: <lunafold-sh>`, `LUNAFOLD_RUN: <run file>`, `LUNAFOLD_JOB: ""`,
  `BASH_DEFAULT_BACKGROUND_TIMEOUT_MS` (`agentCommandMaxMs`) and `CLAUDE_CODE_DISABLE_BG_SHELL_PRESSURE_REAP: "1"`. They
  stand in `settings.env` because that wins over a project's settings files, which the process's environment does not.
  - All of it goes in together or not at all: before each start the device runs `lunafold-sh __check <jobs>` as the
    agents' user, for at most `jobCheckMs`. It keeps the command `true` once and asks the kernel who holds the lock.
    Without its `ok` (no right to write, a full disk, a network disk without such locks) the session starts without this
    point, and the log says why. So it does when the path of `lunafold-sh` holds a space followed by a dash: Claude Code
    cuts it there, and every command would fail (measured; a space alone is fine).
  - A `CLAUDE_CODE_SHELL_PREFIX` of the owner's own user settings or environment goes along as `LUNAFOLD_OWN_PREFIX`,
    and his program still gets every line; one of a project's file counts for nothing. The variable is always set, empty
    where he has none, so that a project's file cannot set it either, and it never names a `lunafold-sh`.
  - `limitMs` of the run (jobs.md §2.2) is 10 s less than Claude Code's own limit, so that a signal at that limit is never
    taken for a Stop: `agentCommandMaxMs` − 10000, or 1790000 for a Claude Code before 2.1.336, which does not know the
    variable.
  - `PutBehind` reads `_meta.claudeCode.toolResponse.backgroundTaskId`, which the adapter sends for a command started in
    the background and for one that was moved there; a reader knows its own id from the name of the file it writes into
    (`<id>.output`). While a tool call of the reply is open (`tool_call` came, neither `completed` nor `failed`) the
    run's word is `tool`.
- The runner emits `turn.started` (with the prompt) itself: a live v1 prompt is not echoed back by the adapter.
- Modes (D-143, D-341, D-343): the `modes` of the `session/new` and `session/resume` results go into the
  SessionSnapshot (`agentModes`). `session/set_mode` always follows `session/new`, with the mode of `session.create`
  (`default` when it names none), and is sent for `session.set_mode` (stream.md §5). The runner waits
  `setModeWaitMs` for each answer; after a `session/new` or `session/resume`, when the agent may still be starting,
  it asks once more. The adapter (0.118.1) answers a mode it set as asked with no `current_mode_update` (only a
  `config_option_update`), so the runner records that mode itself. An adapter that went to another mode instead names
  it in either update: the runner then refuses the change (`invalid_request`), and a new session in a mode the device
  does not take does not start. Mode changes of a session are applied one at a time, in the order they arrived. The
  records of its modes go out in the order of the changes, also of those that the agent made by itself: the router
  takes the last one for the mode.
- After every `session/resume` (a grant, a handoff, an agent that starts again after a crash), before any prompt, the
  runner puts the agent into the session's mode: an adapter resumes in the mode of the transcript's last reply, not
  in one set after it (adapter issue #1842). That mode is the one picked under this lease, or the grant's
  `pickedModeId` when the owner's yes covers it here (modes.md §6.1); else the mode the agent reports, when the device
  takes it from the web (modes.md §6); else the mode the router knew at the grant, when this device ran the session
  last; else, on a machine, `acceptEdits` when the transcript's last prompt ran in `auto` or `bypassPermissions`
  (`SessionMode`), whose edits needed no question either; else `default`. After the pick, none of these leads into
  `OWNER_YES_MODES` (D-374). An agent that reports another mode, or none, gets `session/set_mode`; a set to a mode other
  than the lease's is recorded as a `session.set_mode` is (key stream.md §8.4). A failed set stops that agent with
  `resume_failed`, so no prompt runs in a mode the device does not take. A pick of `OWNER_YES_MODES` that the agent
  refuses stops nothing, since a settings file or a policy can turn the mode off there: the session goes on as without a
  pick, and a `session.set_mode` that waits is refused there with the notice (D-375). Once the agent changed its mode by
  itself (an approved plan ends plan mode), that mode is the one set again, when the device takes it; an agent that went
  to one the device does not take, or that left the owner's Plan for his pick with no answer of his (modes.md §6.1), is
  put back, or stopped with its reply. A runner starts one agent at a time for a session: a mode change that finds an
  agent starting waits for it. A question that a resumed agent asks during the start waits for the start's end; only the
  owner answers it. A mode in which the agent asks first counts as picked under this lease when the grant names it
  (`wantedAgentModeId`, or `plan` beside a `pickedModeId`: stream.md §5), whatever the transcript says; for a `plan` that
  the device does not take it is `default`.
- `_meta` (D-347): `{claudeCode: {options: {allowDangerouslySkipPermissions: false, settings: {disableAutoMode:
  "disable", permissions: {disableBypassPermissionsMode: "disable"}}}}}`. The adapter hands `settings` to Claude Code
  as its own settings, above a project's, and offers no Bypass permissions. So Claude Code never runs in Auto or Bypass
  permissions there, whatever a transcript, a settings file, a hook or a subagent names, not even in the moment
  between the start and the `session/set_mode`, and in Plan mode it asks for the commands that Auto would decide.
- `_meta` for the owner's pick (D-375): for `auto` the same without `disableAutoMode`; for `bypassPermissions`
  `{claudeCode: {options: {allowDangerouslySkipPermissions: true}}}`, with Auto on too. The adapter decides both once, at
  `session/new` or `session/resume`, and refuses a mode it was not opened for, so a device starts another agent for
  another pick (modes.md §6.1). With a model that has no Auto the adapter goes to `acceptEdits` instead, a mode the
  agent went to by itself. Claude Code refuses Bypass permissions as root; a machine's agent never runs as root
  (machine.md §1.2).
- Plan-exit options (D-342): the options of Claude's plan-exit question that switch the mode (`exit-plan-auto` →
  `auto`, `exit-plan-bypass` → `bypassPermissions`, `exit-plan-accept-edits` → `acceptEdits`, `exit-plan-default` →
  `default`), and "allow all edits" of an edit question (`allow-with-updates` → `acceptEdits`), are left out of
  `permission.requested` when the device does not take that mode from the web; the owner's yes changes nothing here,
  but the option back into the session's own pick stays (modes.md §6.1, D-376). An answer that names an option which the
  question did not offer, one left out or one it never had, is refused with `error mode_not_allowed` and the question
  stays open: the runner answers nothing itself, and the owner picks from what is left. The agent gets an answer that the
  runner builds from the option it checked, never the router's own text: of a key that is there twice, or in another
  case, two JSON readers take different values. In the place of a plan-exit option it left out, the runner offers "Yes,
  and accept edits" (`exit-plan-accept-edits`, kind `allow_always`) where the device takes that mode, since the adapter
  offers it only when it knows neither Auto nor Bypass permissions: that answer goes to the agent as
  `exit-plan-default`, and once the agent reports that it left plan mode, at most `agentFollowUpMs` later, the runner
  sets `acceptEdits`.
- Terminals: the command that starts Claude again in a wrapped terminal (`TUIResumeArgv`, §4.5) names the permission
  mode. Nobody types it, and without a mode Claude resumes in the one of the transcript's last prompt, which the router
  can write. The mode is the one that a hook of a terminal's Claude named last for the session on this device
  (`permission_mode` of the hook's input, §4.3), when that is `default`, `acceptEdits`, `auto` or `dontAsk`, else
  `default`; a transcript whose last prompt ran in `plan` or `default` narrows it to that one. So a session that ran in
  Auto in a terminal and went on in Accept edits on a server opens in Auto again there (D-343), and no transcript leads
  into it. The daemon keeps what the hooks named in memory: after it starts again, a terminal comes back in `default`.

## 3. Claude adapter: sessions

### 3.1 Finding and registering sessions

- Transcripts are `<cfg>/projects/*/<uuid>.jsonl` (UUID names only, state.md §13.2). A session is located by scanning
  for `<sid>.jsonl`, never by computing `enc`.
- Session cwd = the `cwd` of the last record that has one (sessions moved with `/cd` follow the move). It also follows
  every `cd` that Claude runs, so the `cwd` of the first record that has one goes along as `startCwd` when the session is
  in a folder below it now: that is where it was started, and names its project (state.md §17.4). A first folder that is
  not around the present one says nothing there, and may be one that never syncs, so it is not sent.
  Only sessions whose cwd is inside a space are registered (`session.register`, stream.md §7.5), with `cwd` relative to
  the space root.
  `kind` is `tui` when the session is attached to a terminal or the transcript's `entrypoint` is `cli`, else `acp`. A
  session open in a live unwrapped terminal (its `<cfg>/sessions/*.json` names a live pid) registers with `attached
  {kind: tui, wrapped: false, pid}` (modes.md §6 CR-5).
- On a machine the adapter ignores a `<cfg>/sessions/<pid>.json` file that was last modified more than 2 s before the
  adapter was built (D-141, state.md §13.3): the config dir survives a restart, and the pid such a file names can be
  alive again as another process. Every agent of a start is started after the adapter exists. A laptop counts every
  such file, since its terminals outlive the daemon.
- `createdAt` = first record `timestamp`; `updatedAt` = transcript mtime; `stateBytes` = sum of the session's files.

### 3.2 Starting and resuming

- New (web page): first the folder trust gate (§3.9): a folder whose own files list something nobody trusted answers
  `session.create_failed {trust_required}` before any agent starts. Then `session/new {cwd, mcpServers: [], _meta}`; the
  returned `sessionId` is the Claude session UUID and the transcript stem. The gate looks once more now, also after the
  `session/resume` below: a file that came meanwhile was not in the list. Then always `session/set_mode` with
  `agentModeId`, `default` when it is null (§2.4, D-341).
- Resume: first the same gate, unless the grant goes on with a cut reply (§3.9 item 4). Then `session/resume
  {sessionId, cwd, mcpServers: [], _meta}` (no replay).
  `-32002` → pull and re-materialize, retry after `resumeRetryDelayMs`, at most `resumeRetryCount` times, then
  `session.error {session_not_found}`. Other errors → `resume_failed`. Then `session/set_mode` when the agent reports
  another mode than the session's, or none; a failed set → `resume_failed` (§2.4, D-343).
- Same-version rule: the machine runs the laptop's Claude Code version (§3.8): known adapter issues #1019 (history lost
  on resume) and #1319 (user settings dropped) come from version skew; E2E tests must resume a TUI-created session and
  check that the model knows its history.
- `allow_always` options (`allow-with-updates`, `allow-skill-exact`, `allow-skill-prefix`, `exit-plan-auto`,
  `exit-plan-bypass`, `exit-plan-accept-edits`) are relayed unchanged, except one into a mode the device does not take
  from the web, which is left out (§2.4, D-342); rules they write on the machine stay there and are joined with the
  laptop's on config sync (state.md §14.6).

### 3.3 Transcript tailer: records → canonical events

The lease holder tails `sessions/<sid>/transcript.jsonl` in its logical (tokenized) form (state.md §15) from a checkpoint,
reading complete lines only, and emits `CanonicalEventInput`s with keys from stream.md §8.4. Strings stay in logical
form; viewers display tokens as: `@@LF_SPACE:<id>@@` → the space name, `@@LF_HOME@@` → `~`, `@@LF_CLAUDE_CONFIG@@` →
`~/.claude`, `@@LF_TMP@@` → `$TMPDIR`, `@@LF_ESC@@` → `@@LF_`. Records with `isSidechain: true` are skipped. Unknown
record types are skipped (and kept byte-exact in sync).

| Record | Condition | `acp.update` (`data.update`) | Key |
|---|---|---|---|
| `user` | prompt (not `isMeta`, not `isCompactSummary`, content text/image) | `user_message_chunk {content, messageId: uuid}` per text/image block; image → offloaded (`lunafold-blob:`); `data.promptId` set when the holder delivered a prompt with the same text whose copy it has not sent yet (stream.md §8.3 `acp.update`) | `msg:<uuid>:<n>` |
| `user` | `tool_result` blocks | `tool_call_update {toolCallId: tool_use_id, status: completed \| failed (is_error), content: [{type: "content", content: {type: "text", text}}]}` | `tool:<tool_use_id>:result` |
| `user` | `isCompactSummary: true` | `compaction_summary_chunk {compactionId: <boundary uuid>, content: text}` | `compact:<boundary uuid>:summary` |
| `user` | `isMeta: true` | none | — |
| `assistant` | `text` block | `agent_message_chunk {content: text, messageId: message.id}` | `msg:<message.id>:<n>` |
| `assistant` | `thinking` block (`redacted_thinking` skipped) | `agent_thought_chunk {content: text, messageId}` | `msg:<message.id>:<n>` |
| `assistant` | `tool_use` block | `tool_call {toolCallId: id, title, kind, status: in_progress, rawInput: input, locations, content}` (Edit/Write/MultiEdit: a `diff` content item when old/new text is in the input) | `tool:<id>` |
| `assistant` | `tool_use` named `TodoWrite` | additionally `plan {entries: [{content: activeForm if status = in_progress else content, status, priority: "medium"}]}` | `plan:<id>` |
| `system` | `compact_boundary` | `compaction_update {compactionId: uuid, status: completed}` | `compact:<uuid>` |
| `system` | `informational`, `api_error`, `local_command` | `notice {severity: info \| error, title, description}` | `sys:<uuid>` |
| `user` | interrupt marker (`interruptedByCancel`, or a text block starting `[Request interrupted by user`) | `notice {severity: info, title: "Interrupted", description: its first text block}` (viewers know it by this title, stream.md §8.5) | `sys:<uuid>` |
| `ai-title`, `custom-title` | — | `session_info_update {title}` | `title:<sha256(line)[0:16]>` |
| `permission-mode` (not `mode`, which says `normal` or `coordinator`: no permission mode) | — | `current_mode_update {currentModeId}` | `mode:<sha256(line)[0:16]>` |
| everything else (`attachment`, `file-history-*`, `queue-operation`, `last-prompt`, `api-request*`, `cost-state`, …) | — | none | — |

- Tool kinds (as claude-agent-acp 0.118.1 reports them): `Agent`/`Task` → `think`; `Bash`/`PowerShell` → `execute`;
  `Read` → `read`; `Write`/`Edit`/`MultiEdit`/`NotebookEdit` → `edit`; `Glob`/`Grep` → `search`; `WebFetch`/`WebSearch` →
  `fetch`; `TodoWrite` and `Task*` task tools → `think`; anything else (`mcp__*`) → `other`.
- Titles: `Bash` → the command's first line; `Read`/`Write`/`Edit` → `<Tool> <file_path>`; `Glob`/`Grep` → the pattern;
  `WebFetch` → URL; `WebSearch` → query; `Agent`/`Task` → `description`; `TodoWrite` → `Update plan`;
  `AskUserQuestion` → its first question; else the tool name. At most 200 characters. `locations` = `[{path:
  file_path}]` when the input has `file_path`/`notebook_path`. `ExitPlanMode` has its `plan` as a text content item.
  Both are answered in the terminal only (§4.1), so this is where a phone that rang shows what is asked.
- `<n>` counts blocks per message id in file order (stream.md §8.4); one API message spans several records.
- `ts` = record `timestamp`. Oversized `data` is offloaded (stream.md §8.7).
- **Rewrites** (shrink or changed tail hash, state.md §15.4): recompute keys from the whole file, compare with
  `GET /v1/sessions/{id}/event-keys`, emit one `retract` for keys that vanished, re-emit changed ones.

### 3.4 Turn-state detection

| Signal | State |
|---|---|
| ACP: a `session/prompt` is in flight | `running`; with an open permission/elicitation: `awaiting_permission` |
| TUI hooks: `UserPromptSubmit` | `running` |
| TUI hooks: `PermissionRequest`, or `Notification` of type `permission_prompt`, `elicitation_dialog` or `elicitation_url_dialog` | `awaiting_permission`, with `terminalAsk` for what only the terminal can answer (§4.1) |
| TUI hooks: the terminal took the answer. Claude Code's list of live sessions (`<cfg>/sessions/<pid>.json`, what `claude agents --json` prints) said `status: waiting` for its process after the ask and says something else now; or the result of the tool that asked is in the transcript (the next result, when the ask named no tool), which for a long command comes only when it ends; or `Notification` of type `elicitation_response` or `elicitation_complete` | `running`; `idle` when that list says `idle` or the process is gone |
| TUI hooks: `PreToolUse` gets a lease in the middle of a turn, since a sleep gave the one before back | `running`; the turn's `turn.ended` goes out under the new epoch |
| TUI hooks: `Stop`, `StopFailure`, `Interrupt` | `idle`, after the final assistant record is in the transcript (hooks fire before the file catches up: wait until the transcript is quiet for `transcriptSyncDebounceMs`, at most 5 s) |
| Transcript only (`turnState: unknown` at a handoff) | leaf = latest non-sidechain record (cross-check the last `last-prompt.leafUuid`); leaf is an assistant record with `stop_reason` ∈ {`end_turn`, `stop_sequence`, `max_tokens`, `refusal`} and no unanswered `tool_use`, or an interrupt marker, or a `system api_error` → **ended**; a `user` record (prompt or tool result) or an assistant `tool_use` without result → **mid_turn** |

### 3.5 Titles

Display title = Lunafold title (`PATCH /v1/sessions/{id}`) > last `custom-title` record > last `ai-title` record > the
first prompt's text cut to 80 characters > null.

### 3.6 Auth status and billing check

`AgentAuthStatus` = `{ "agent": "claude", "kind": "subscription"|"api_key"|"cloud_provider"|"other"|"none", "method":
string|null, "ok": bool, "cliVersion": string|null, "adapterVersion": string|null, "credentialSetAt": int|null,
"loginExpiresAt": int|null, "warnings": [string], "checkedAt": int }`.

- Source: `claude auth status --json` (exit 0 = logged in, 1 = not) with the agent's environment; `method` = its
  `authMethod` (`none`, `claude.ai`, `oauth_token`, `api_key`, `api_key_helper`, `third_party`); `kind`:
  `claude.ai`/`oauth_token` → `subscription`, `api_key`/`api_key_helper` → `api_key`, `third_party` →
  `cloud_provider`, `none` → `none`. `cliVersion` = the first semver in `claude --version`. `loginExpiresAt` = the field
  of that name, a stored login's latest expected end, so a screen says "at the latest": RFC 3339 text, or a number,
  which is seconds below 10^11 and milliseconds from there on. Anything else is null.
- **A check can renew the login, so no caller cuts one short** (D-357). It ends by itself or after
  `agentAuthCheckTimeoutMs`, never with its caller. A caller that cannot wait (`hello`) gets the last answer, or none
  while there is none, as before the first install.
- **On a machine** the check runs as the agent user, in the agents' home. Its answer holds for
  `agentAuthCheckIntervalMs`, or until `<cfg>/.credentials.json`, the `claude` file (both by `lstat`: the login is never
  opened) or the credential of the runner's environment (§2.2) changed. A laptop asks for each `hello` and
  `device.status`.
- Warnings: `api_key_billing` (kind `api_key`: usage is billed to the API account), `agent_token_expiring`
  (`credentialSetAt` older than `agentTokenWarnAfterDays`; setup-tokens last one year; `credentialSetAt` comes from the
  machine secret `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`, machine.md §1.4, and counts only next to a credential),
  `agent_login_expiring` (on a machine: `loginExpiresAt` is at most `agentLoginWarnBeforeDays` away, or past),
  `multiple_credentials`, `claude_version_skew`.
- Sent in `hello.agents` and `device.status`. The page says each of these codes in words at its machine (D-414). A
  machine puts `agent_login_expiring` among its own warnings too (`device.status.warnings`), with details `{agent,
  loginExpiresAt}` and a message that names the date and the command of §3.10: the page shows the two as one.
- A machine with `kind: none` makes sessions `paused(agent_auth_missing)`.
- **Failures inside a turn** (CR-18): `auth status` shows that a credential exists, not that the API accepts it. An
  authentication failure inside a turn (an API 401 or 403 in the turn's error, or the ACP authentication error) sets
  `AgentAuthStatus {ok: false}` with warning `agent_auth_failed` at once, on laptops and the machine alike; the session
  becomes `paused(agent_auth_failed)`, the failing prompt goes back to the head of the queue (`deliveredEpoch` cleared)
  and the continuation is kept until a turn starts (modes.md §7). The failed turn ends with `turn.ended {stopReason:
  error, error: {code: agent_auth_failed}}`; no `session.error` is emitted. An agent that started before the machine's
  last sign-in (§3.10) failed with the credential it had then, which the owner may have deleted since: its failure sets
  nothing, the device sends its status at once, and the prompt runs again with a new agent. The state ends with the
  machine's next sign-in (§3.10), with a restart, and on every device with a reply that began after the failure and
  ended by itself, in a terminal too: nothing else tells that the owner signed in again on his computer. What the agent
  goes on with by itself after a resume does not count: in the transcript a refusal ends a reply as an answer does.

### 3.7 Continuation

Rules and the exact prompt: handoff.md §11. ACP: `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` and
`CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS=1` on every agent start; detection window `continuationDetectMs`; fallback
prompt. When the grant names the cut reply's message, the holder looks for it first (handoff.md §11 rule 2), and nothing
that the agent sends after a resume counts as the end of the cut reply (D-603): the adapter always sends its commands
then. TUI wrapper: always the Lunafold prompt. Whether the adapter surfaces the built-in continuation as updates
without a prompt is unverified: the fallback guarantees progress, and E2E tests must check no turn runs twice.
`AgentAdapter.ContinuationPrompt(ctx, sessionID, c)` builds the prompt; with the session id it adds the stopped
subagents sentence (handoff.md §11 rule 9).

### 3.8 Claude Code version alignment (DESIGN §16.10)

- The laptop reports `cliVersion`; the machine reads the primary laptop's `Device.claudeCodeVersion` (files-api.md §12)
  before starting an agent and uses that exact version (machine.md §1.7). If it cannot be installed, the runner uses
  the version the image's lockfile pins when ≥ `claudeCodeMinVersion` and reports `claude_version_skew`; below that,
  or when the pinned version cannot be installed either → `install_failed`.

### 3.9 Folder trust (D-344 to D-346, D-348, D-349, D-886 to D-889)

In an SDK session, which the adapter runs, Claude Code shows no trust dialog: it runs the hooks, `env` block and helper
commands of a folder's settings files and a project skill's hooks and `allowed-tools`, uses a subagent's
`permissionMode` and an untracked `settings.local.json`'s allow rules, and connects the servers of `.mcp.json`,
approved or not. So an agent that the web asks for starts in a folder whose own files can do that only when the owner
trusted them. The device decides, before it starts the agent, from its own disk.

1. **What the device lists** (`AgentAdapter.FolderTrust`), each item `{group, name, digest}`:
   - from `<cwd>/.claude/settings.json`, and `.claude/settings.local.json` in `<cwd>`, the repository root, a folder
     on the way up to it whose `.git` is no repository (below) and a worktree's main checkout: each `hooks` handler
     (`hooks`, named by its event); each `env` key (`env`, named by the key, never the value), but for the ones that
     only set a time or size limit or turn telemetry off; each helper command that is set (`helpers`: `apiKeyHelper`,
     `awsAuthRefresh`, `awsCredentialExport`, `gcpAuthRefresh`, `otelHeadersHelper`, `proxyAuthHelper`,
     `customHeadersHelper`); each `enabledPlugins` entry that is on (`plugins`); `autoMemoryDirectory` (`approvals`), a
     folder where Claude may write unasked;
   - from the same files, where Claude itself trusts the folder on this device and from `settings.local.json`
     everywhere: the `permissions.allow` rules (`approvals`, named by the tool, or `rule` when no tool's name starts
     it), `additionalDirectories` (`approvals`, `folder`), a `sandbox` with `autoAllowBashIfSandboxed` (`approvals`)
     and the entries of `extraKnownMarketplaces` and its alias `additionalMarketplaces` (`plugins`);
   - from `.mcp.json` in `<cwd>` and every folder above it, home and `/` included: each server (`mcp`, named by the
     server; its `headersHelper` is in its digest);
   - from `.claude/skills/*/SKILL.md` and `.claude/commands/**/*.md`: each file whose front matter has `hooks` or
     `allowed-tools` (`skills`); its injected commands (`` !`cmd` `` and ```` ```! ```` blocks) are part of its digest;
   - from `.claude/agents/**/*.md` in `<cwd>` and its parents: each subagent with a `permissionMode` other than
     `default`, `manual`, `plan` and `dontAsk`, and where Claude trusts the folder each with `hooks` or `mcpServers`
     (`agents`);
   - where Claude trusts the folder, each `.claude/skills/<name>/.claude-plugin/plugin.json` in `<cwd>` and its
     parents (`plugins`, `<name>@skills-dir`), with a digest of every file of that folder;
   - for a session that the owner picked for Auto mode, where Claude does not trust the folder: its standing
     instructions, `CLAUDE.md`, `CLAUDE.local.md` and `AGENTS.md` in `<cwd>`, its parents and their `.claude`, and the
     Markdown files of `.claude/rules`. They are one item for the repository (`instructions`, named by the first file
     found): the second model of Auto mode reads them as the owner's word, so a clone's file could allow a command.
     The digest is of the place alone, so a later edit asks nothing, as with Claude's own trust of a folder.

   Skills and commands count in `<cwd>`, its parents and its subfolders, as Claude Code loads them. "Parents" end at
   the repository root, found by reading `.git` upwards (Claude Code runs git only once a folder is trusted); outside a
   repository they end below the home folder. A worktree that lacks one of `.claude/{skills,commands,agents}` uses its
   main checkout's; a `.git` file counts as a worktree's only when its entry is a direct child of the main checkout's
   `.git/worktrees` and points back to it. For a worktree of a bare repository the main checkout is that repository's
   folder. Links are followed, each real folder once; one that leaves the space and the repository is read for its own
   `.claude` only. `.git` is left out, and a `node_modules` that the session folder's own repository ignores and tracks
   nothing in: where git may fail, as in no repository, in a submodule and above a `.git` that it cannot open, Claude
   Code loads what a package brings. On a laptop a repository below that Claude trusts there is left out too, with its
   packages. A `.claude` folder that is Claude's own config folder (`CLAUDE_CONFIG_DIR`, or `~/.claude`) is the owner's
   and never listed. Not listed either: `permissions.defaultMode` (§2.4 sets the mode), `enableAllProjectMcpServers`
   and `enabledMcpjsonServers` (the servers are listed themselves), `disableAllHooks`, the commands that draw a
   terminal's screen (`statusLine`, `subagentStatusLine`, `fileSuggestion`), `CLAUDE.md` and its like in every other
   mode (text, no command), and the script that a command names: the command is listed, not the script's contents.

   A `.git` ends the parents where git ends its own look (D-887): a folder that git takes for a repository (its `HEAD`
   names a ref or a commit, and `objects` and `refs` are folders), and any `.git` file, since git fails at one that
   leads to no repository. The look goes on past every other, as git does past an empty folder, so what stands above it
   is listed too. Claude's own trust (item 2) goes by the nearest `.git` of any kind, as in Claude Code. What hides
   something else has to be there for every program. So the look goes on past a `.git` behind more links than a system
   follows, or by a link that Claude Code does not follow (one with two slashes at its start, as a name of another
   computer has); a worktree with such a link as its `.claude/skills` has those of its main checkout too; and Claude's
   trust must hold with that `.git` and without it. A session folder that is a link has the parents of its written path
   and those of its real one, where Claude starts. A line of a `.gitignore` hides a `node_modules` only when it can be
   read in one way. One with a backslash, a character outside printable ASCII, a class of more than letters, digits and
   `_`, or beside a `/` a `**` that is only part of a name, ignores nothing here, and with `!` it takes back all that
   stands above it. A linked `.gitignore` ignores nothing, as for git. A folder whose name is not in printable ASCII is
   not ignored, nor is one with a `.gitignore` on its way that is larger than `trustFileMaxBytes`, is no file, or
   stands in git's index alone.

   A link, of a file or a folder, leads where it leads the agent (D-886): `/proc/self/cwd` is the session folder,
   `/proc/self/root` is `/`, and a chain is followed to its end. Where only the running agent could tell, the link is
   one item (`helpers`, named by it) and nothing is read behind it: a link into the folder, the root or an open file of
   a process (`/proc/<n>/cwd`; `/proc/self/fd/<n>` and `/dev/fd/<n>` from 3 up), and one through `/proc/thread-self`.
   Files 0 to 2 are the streams that Lunafold gives the agent, so a link to `/dev/stdout` is no such item. A circle and
   a chain of more than 255 links lead to nothing: no system opens them. A server's runner is root and its agent is not,
   so it makes the list with the rights of the agent's user: what is closed to the agent leads to nothing.

   The digest is SHA-256 of `[group, folder, name, value]` as JSON with sorted keys and no spaces, `folder` being the
   one that holds the file, relative to the space's folder (a worktree's folder is its main checkout's), and `value` a
   front matter's lines of the keys above. Front matter is read by Claude Code's own rule; a block with a line that is
   no plain key, its continuation or a comment is one value whole when it could hold one of the keys. A file that is
   not JSON, no regular file or larger than `trustFileMaxBytes` is one item named by the file, whose digest covers the
   whole file (D-888). A list reads at most `trustReadMaxBytes`: the files that no longer fit, by name, size and time,
   those whose path is too long to open and the folders that the agent may enter and not list are one item more
   (`helpers`, `files that Lunafold did not read`). Of a folder with more than `trustTreeMaxEntries` entries those past
   it are one item, named by the folder and the same words, by each one's name, size and time. A time counts to the
   millisecond, as the sync keeps it. Where the value is no text of a file but tells of one (its size and digest, a
   pipe, what was not read), the digest starts with `<group> file` instead of the group, and with `helpers link` for a
   link: so no file can hold a text that has another one's digest. Names are cut at `trustNameMaxChars`, and one with a
   bracket, a comma, a quotation mark or a character that does not print is in quotes (D-889); the list is sorted, has no
   repeats and holds at most `trustItemsMax` items: those past it are one item of group `more`, named by their count,
   whose digest covers them. A list that cannot be read whole starts nothing: with a file that fails to open though it
   is there and not closed to the agent, or with three times `trustTreeMaxEntries` entries in one folder.

   **What a machine adds** (D-782): the runner, not the adapter, puts an item of group `values` first when the folder's
   project has values that the owner has not decided for this machine (values.md §5.6). It is there for every agent, and
   while it is in the list `agentTrusted` is false. In the same way it adds an item of group `setup` when it would make the
   folder's project ready, which runs code of the folder (D-791, environment.md §10.4), but only where the agent itself
   does not trust the folder. A yes to it counts for every agent too.
2. **Claude's own trust** (`agentTrusted`): `projects[<key>].hasTrustDialogAccepted === true` in the global config
   (`~/.claude.json`, `<CLAUDE_CONFIG_DIR>/.claude.json`, a machine's `<parent of its config dir>/.claude.json`).
   `<key>` is the repository root (a worktree's main checkout), else the folder or a parent; the home folder never
   counts. A machine sees the laptop's flag through the config sync (state.md §14.2).
3. **The gate**, after the folder exists and before any agent. The device starts:
   - when the folder lists nothing;
   - on a laptop, where Claude trusts the folder;
   - on a machine, where the synced flag trusts it and the `trust` it got is absent or has `known: false` (the first
     time only: from then on the router has a record);
   - when `trust.items` holds every digest it lists, or an answer the owner gave on this device wrote the rule: after
     an `allow_always` answer the runner looks for the allow rules that appear in the folder's settings within
     `agentFollowUpMs` and keeps their digests (`own-rules.json` in its state folder, at most `trustGrantItemsMax`).

   The device looks twice: before any agent, and when the agent has opened the session, before its first message
   (D-889). What came in between, by a sync or a build, was in no list yet: when nobody trusted it, that agent ends.

   Else no agent starts. A `session.create` answers `session.create_failed {code: trust_required, details:
   FolderTrust}`; the registration of one that started carries the list as `trust`, an empty one too. A `lease.granted`
   answers `session.trust_needed` and releases the lease (D-348).
4. **A reply that a move cut never waits**: a grant whose `continuation` is needed goes on at once, since its files ran
   with it where it was cut. Beside the resume, a holder that lists an item that would have waited emits one canonical
   `notice` (key stream.md §8.4, severity `info`): "New in this folder: 1 hook (PostToolUse)." It records nothing. For an
   item of group `values` the notice says that the values are not there (values.md §6.5), and the holder gives the session
   back when that reply has ended, so that the next prompt asks; so it does for one of group `setup`, whose project it
   leaves as it is until then. A reply that was cut for another agent (reason `agent_restarted`: the owner's pick at a question above all, modes.md
   §6.1) passes the gate of item 3: a file that the reply itself brought, as by an allowed `git checkout`, ran in no
   agent yet, and the owner is there.
5. **A laptop's lists**: a laptop lists the folders of its sessions that Claude trusts there and sends each list with
   the registration of the newest session of that folder (stream.md §7.5), so the router's record follows what the
   owner changes in his own terminal, and a machine asks only about what a machine or the web changed. Listing takes
   at most `trustListMaxPercent` of its time.
6. **Never**: Lunafold's tap never writes `hasTrustDialogAccepted` (it would switch on what waits for Claude's own
   trust); only the config sync copies the laptop's own flag to a machine (state.md §14.2). No agent starts with
   `settingSources: ["user"]`: the project's `CLAUDE.md` and skills would be gone.

### 3.10 The agent's own sign-in on a machine (D-355)

A machine uses the agent's own login when its environment holds no credential, or an older one (§2.2). The owner makes
that login with the agent's own program: Lunafold passes it a terminal and reads nothing it shows. `lunafold agent login
claude` signs in, `lunafold agent logout claude` signs out. Go: an adapter that can do both implements the optional
`contract.AgentSignIn`.

- **In the container**, where `LUNAFOLD_PROVIDER` is set: `lunafold agent login claude [--as <name>] [--if-needed]`, run
  with `docker exec -it lunafold-machine`.
  1. It waits until `health.json` says `ready` with a `ts` within 3 intervals (machine.md §1.8), since the agents' home
     can still move before that, and until the pinned `claude` is complete (machine.md §1.7), at most
     `claudeInstallTimeoutMs`. On an own machine whose agents' home is on no volume (a `compose.yaml` from before D-356)
     it refuses then: the login would end with the container, while the credential it replaced stays out of use.
  2. It runs `claude auth login` by its root-owned path, as the agent user, in `health.json`'s `agentHome`, with the
     agent's environment of §2.2 but **no credential in it**, on the given terminal, at most `agentLoginWaitMs`. When
     that ends with status 0 it asks `claude auth status --json` in the same environment: only exit 0 with `authMethod`
     `claude.ai` counts as signed in. What the program shows is never read and never logged. With `--if-needed` it asks
     for that status first, and a server that is signed in skips the sign-in. A server whose agents use an API key (§2.2:
     set after the last sign-in, if there was one) skips all three steps then: a key that the owner set later stays.
  3. Signed in, it writes `<LUNAFOLD_DATA>/state/agent-sign-in.json` (`{"claude": <ms>}`, 0600: the time now, and in any
     case after `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`). The runner reads that file at its start and every
     `runnerHealthIntervalMs`. A newer time makes the login count (§2.2), ends the state "the last turn failed to sign
     in" and sends `device.status` at once, so the router runs the prompt that waited (modes.md §3.2). Nothing restarts:
     programs that run on the machine go on, and an agent that is running keeps what it started with.
  - Exit status: 0 signed in; 1 not signed in, and what the server had goes on; 2 wrong usage, which is also what a
    Lunafold from before this command answers; 3, only with `--if-needed`, an API key is in use and nothing changed.
    `--as <name>` is the server's name in the words it prints, "this server" without it.
  - `lunafold agent logout claude` runs `claude auth logout` the same way, but waits for nothing, and exits 0 once the
    agent has no login of its own. It leaves `agent-sign-in.json`, so an older credential does not come back into use.
    The runner does the same by itself when it starts with an API key that counts before the login (machine.md §3.1).
- **On a computer**: `lunafold agent login claude --on <[user@]host> [--dir <dir>] [--if-needed]`, with the address as
  ssh takes it, runs that command on an own machine over SSH and then takes the credential that the server had out of
  its settings (machine.md §6). It ends with 0 when Claude can work there: signed in, or with a key that stays.

### 3.11 A sign-in in two halves (D-750)

An agent whose own program can say as data how its sign-in goes signs in on a machine without a terminal: one half runs
in the machine's container and starts that program there, the other one runs where the person is, on his computer or,
later, behind a web page. Between them go lines, over SSH and `docker exec -i`. The two can be two versions of
Lunafold. Nothing calls this yet. Schema and Go: `AgentSignInLine`; which agent it is, the command that starts the half
in the container says.

**One JSON object a line**, at most `agentSignInLineMaxBytes`. A line that is no JSON object, or whose `t` a half does
not know, is left out: a server can greet before the first one. New types and fields may come, and a half goes on with a
higher `v`.

| `t` | From | Fields | Meaning |
|---|---|---|---|
| `hello` | computer | `v`: 1, `way`: `browser`\|`code` | the first line. A later one starts over in the way that it names, and what ran is given up: so a computer whose browser does not open, or whose port is taken, goes on with `code` |
| `answer` | computer | `query` | what stood behind the `?` when the browser came back from the maker's page |
| `cancel` | computer | | the person left. An input that ends says the same |
| `open` | container | `url` | the maker's page, for `browser` |
| `code` | container | `url`, `code`, `endsAt` | the maker's page and what to type there, for `code`. `endsAt` is by the machine's clock and only for a screen: when it is over, the container says |
| `answered` | container | `status` | what the agent's program answered to the browser's answer, as an HTTP status. It is no yes: a program can refuse with 200 |
| `done` | container | `ok`, `why` | the last line. `why` only without `ok` |

- **`browser`.** The computer takes `url` only when it is the page that it knows itself as the maker's for a sign-in, over
  https, with each parameter once and none that it does not know: a server could ask for more there. The `redirect_uri`
  in it has to be a loopback address with a port. The computer listens there, on its own loopback only, and opens an
  address of that listener with a random path. The first browser that asks for it gets a cookie and is sent on to `url`.
  So `url` is in no program's arguments: every user of the computer can read those, and with it he could sign the machine
  in to an account of his own. Beside that address the computer takes one path, that of `redirect_uri`, believes only an
  answer that brings the cookie, and passes on only the query. When a second browser asks, or an answer comes without the
  cookie, it goes on with `code`. The browser gets its page from Lunafold, after `done`.
- **The container** asks the agent's program with that query, on its loopback and at the port of the same
  `redirect_uri`, through no proxy. When the program answers with a redirect to itself, the container follows it:
  some end the sign-in only then, and the address can hold tokens. So the status goes out and the address never does.
  An answer with a status from 400 on ends nothing: it can come from another page than the maker's.
- **`code`.** The computer shows the code only beside an address that it knows itself as the maker's page for codes, and
  says to type it only if the person started this sign-in: whoever types somebody else's code signs that one in.
- **The end.** The agent's own status decides (§3.10), not what its program says of the sign-in: that can call one failed
  that is stored. A login from before is no yes to a new one that failed. After `done`, `cancel` or the end of its
  input the half in the container ends the program and itself, so nothing waits on for a code. It does the same after
  the time that its caller gives it. A computer that sees the lines end without `done` knows nothing, and asks the
  agent's status.
- `why` is one of these, and an unknown word counts as `failed`:

  | `why` | When |
  |---|---|
  | `left` | the person left, or the connection ended |
  | `refused` | the maker said no, or the person did on his page |
  | `ran_out` | nobody finished it in time |
  | `no_network` | the machine did not reach the maker |
  | `code_off` | the maker gives this machine no code |
  | `not_installed` | the agent's program is not there |
  | `failed` | anything else |

- **No line holds** a token, a name of an account, or text of the agent's: that can hold both. It is in no log and no
  error either.

### 3.12 Agents that the owner added (D-734 to D-738)

The owner adds an agent once, and every device with the capability `agents` sets it up. Claude is always there and stays
as sections 2 and 3 say. An agent's profile, copy, modes and sign-in are in agent-profiles.md; this section says what a
device does with `settings.agents`, and what it reports.

- **Which agents a device has:** Claude, the kinds of `settings.agents` (in `welcome` and `settings.changed`), and those
  of the person's own files on this device (agent-profiles.md §8). The file is the person's yes: its kind starts with
  `my`, so it never takes the place of another, and it shows on its own computer alone.
- **Setting one up.** In the background, one at a time: the copy (agent-profiles.md §11.2), then a first start whose
  answer to `initialize` has to come within `agentStartTimeoutMs`. Sessions and the other agents go on meanwhile. After
  a failure the device tries again after the pauses of `agentInstallDelaysMs`, and at once when `settings.changed` comes
  after the owner's tap on Add. An agent with a profile runs from the program that the computer has when its version
  fits, else from Lunafold's own copy. A server that is being stopped (power.md §11) begins none. On Windows every agent
  but Claude is `unsupported` with `no_build` (D-434), and nothing is downloaded for it.
- **Where the copies are.** On a computer in `~/.lunafold/agents/list/<kind>`: never synced, and gone with the
  uninstall. On a server in `/data/agents/<kind>`, owned by root, so that no agent can change another's program.
  Claude's copies stay where they are.
- **At every start** the copy is checked against its pins, and nothing changes it until the agent has ended. Its first
  answer and the start of its session have to come within `agentStartTimeoutMs` each. One that says nothing is stopped
  and started once more. After that its session has the error `agent_crashed`, with a sentence that says so. A page says
  after `agentSlowMs` that the agent has not started yet, and its Cancel ends the start (files-api.md §10.3).
- **What an error says** is Lunafold's sentence, or one line of the agent's own words: at most `agentErrorMaxChars`,
  without a key, a control character or an escape code.
- **A stop** asks the agent as §2.3 says. A basic agent that does not end the reply within `acpCancelWaitMs` is ended
  with its process group: its next reply starts it again. Claude stays, since its background commands live in its process.
- **What it leaves behind.** The end of an agent is the end of its process group. The device also writes down each
  process that it started for a basic agent, and ends the ones of an earlier run before it starts any (agent-profiles.md
  §6.1). A program that an agent's command put into a session of its own is in no such list and can run on, also after
  the agent was removed. On a server one Unix user for each agent would close this; every agent runs as `luna` today.
- **A removed agent** is stopped, its copy is deleted and nothing is asked of the router for it. Its own settings and
  sign-in stay on the device, and its conversations in the workspace.
- **The status** is one `AgentAuthStatus` per agent: Claude first, then the added ones, then those of own files, since
  the router keeps the first `deviceAgentsMax`. A reader looks at `state` before `ok`:

| `state` | It means |
|---|---|
| `installing` | the device sets it up, or waits for its turn |
| `ready` | a session can start |
| `sign_in` | set up, and the owner has to sign in: `signIn` has the ways |
| `failed` | setting it up or starting it failed, and is tried again: `problem` says why |
| `unsupported` | it cannot run on this device: `problem` says why. Nothing is tried again before a new version of Lunafold |

- **`problem` is a code** and never a text of the agent, which could hold a key or a path: `no_build` (none for this
  system), `outdated` (this Lunafold does not know the agent), `node_missing`, `disk_full`, `download_failed`,
  `no_answer` (nothing within `agentStartTimeoutMs`), `wrong_version` (it says that it is another one than the pins),
  `program_too_old` and `program_too_new` (the person's own program), `no_mode` (no mode that a page may start),
  `own_file_wrong`, `sign_in_failed`, `other`. The page has one sentence for each.
- **Modes.** `modes` are those that the agent named, `phoneModes` those in which a page may start it, the first one
  first (agent-profiles.md §5, §11.3). The device checks a mode from a page against its own list, whatever the router
  let through. Go: `contract.PhoneModes`; without it, the lists of modes.md §6 count, which are Claude's.
- **Signing in.** Each entry of `signIn` is a way that works here. Its `id` is the agent's own for an agent of the list,
  else `own_login` for the agent's own command, or the name of the variable that takes a key. Claude's status on a
  server has `own_login`, too.
  - `here` runs with no terminal, and the maker's page opens in the browser of this computer. `terminal` opens a window
    with `lunafold agent login <kind>`. For a server the window opens on the computer that added it, with
    `--on <server>`. A server that a line brought in has no such computer: a page shows the line for its own console,
    `docker exec -it lunafold-machine lunafold agent login <kind>`.
  - The command waits at most `agentSetUpWaitMs` while the device still sets the agent up. Then it runs the agent's own
    sign-in in a terminal, as the user that the agent runs as, with no key or token of this device. While it runs, at
    most `agentSignInTimeoutMs`, `signingIn` is true. Of a maker's sign-in Lunafold reads no token and no code. A key
    that the owner gives an agent is asked for in the same window and stays on that device (agent-profiles.md §2.1).
  - **The way back to a server's agent.** Many makers send the browser back to `http://localhost:<port>`. When such an
    address stands in the output of a sign-in with `--on`, the computer opens this one port, on 127.0.0.1 and ::1 alone,
    and leads each connection to the agent over the sign-in's own SSH connection. It ends with the sign-in.
  - Afterwards the device asks the agent. An agent that is signed out is asked again after the pauses of
    `agentInstallDelaysMs`, so that a sign-in without Lunafold is seen, too; one that said yes, after
    `agentAuthCheckIntervalMs`. An agent that answers ACP's `-32000` at `session/new` or at a resume is signed out: its
    `state` becomes `sign_in`.
  - With `kind: none` the router starts nothing (`agent_not_signed_in`). With another `kind` the agent holds a sign-in
    and only a reply was refused (§3.6): then a new session and an owner's retry run it again, as with Claude. He may
    have signed in without Lunafold, and only a reply that works can tell.
- **State.** Each agent has its own namespace `agt_<kind>` and its own local state folder. The hourly look at a
  namespace (state.md) is Claude's alone: of another agent the heads in `welcome`, `sync.head` and the grant say when
  there is news. An added agent that nobody uses costs no request.
- **Keys.** An agent's process gets no other agent's credential and no address of Lunafold's. The keys of all added
  agents are secrets of the device from its start on: it replaces them in all that it sends, whichever agent wrote them.

A session whose agent its device cannot start waits with `agent_not_available` (modes.md §3.2). It can be read all the
time.

### 3.13 Model names (D-742)

A person sees the exact model with its version, in the model's own name: "Opus 5.6", never "opus" or "Default" alone.

- The device writes the names, in the config option of the category `model`, before the option goes into the snapshot. A
  page shows them as they are and knows no model.
- Go: an adapter that knows its maker's ids implements `contract.ModelNamer`. `ModelName` names an entry of the
  agent's list, and `LastModel` is the model of the session's last reply. Without it, the agent's own words are shown.
- **Claude.** `claude-opus-5-6` is "Opus 5.6". A date at the end, `[1m]` and what a gateway adds in front or behind are
  left out: `us.anthropic.claude-opus-5-6-v1:0` is "Opus 5.6" as well, and `claude-sonnet-5-6@20261001` "Sonnet 5.6".
  An id in another form keeps its own word: nothing is guessed.
- **The entry `default`** reads "Default (Opus 5.6)": from the last reply while it is the chosen entry, else from the
  entry's description, which names the model it stands for; "Default" when neither says it.
- The newest word counts: a list with another choice after the last reply, or a reply in another model than the choice.
  The list in the answer to the start of a session counts like one that comes later.

## 4. TUI integration (plain `claude` in a laptop terminal)

### 4.1 Hooks

**Seven or ten** (D-1087). Without sessions of our own (config.md §3) Lunafold installs seven of these events:
`SessionStart`, `UserPromptSubmit`, `PreToolUse`, `Stop`, `StopFailure`, `Interrupt` and `SessionEnd`. They register a
conversation, take and give back the right to write it, and say that a reply runs. `PermissionRequest`, `Notification`
and `MessageDisplay` tell a page what a terminal asks and shows, so they come only with `on`. Whoever calls one of the
three all the same gets exit 0 and no output at once, before anything is asked or waited for: no question of an agent
waits for a person at a page. `PreToolUse` runs before a question as before any tool, within its limit of §4.3. Of a
reply the daemon then sends no event and no live text, only `session.state`.

| Event | Daemon action | Reply (`HookReply`, config.md §3) |
|---|---|---|
| `SessionStart` (`source` startup/resume/clear/compact/fork) | register the session, record the attachment (TUI pid = the hook's parent pid; matched to a wrapper by child pid), `lease.request {reason: tui_started}` | exit 0; if the lease is elsewhere: `{"systemMessage": <guard text>}` |
| `UserPromptSubmit` | `lease.request {reason: tui_prompt}`; on success emit `turn.started {source: terminal}`, with `scheduled: true` for the sources `loop_wakeup`, `schedule_wakeup`, `poll_event` and `system`, state `running` | allowed: exit 0, no output; refused: `{"decision": "block", "reason": <guard>, "hookSpecificOutput": {"hookEventName": "UserPromptSubmit", "suppressOriginalPrompt": true}}` |
| `PreToolUse` | lease held here and the TUI not stale? | allowed: exit 0, no output; else `{"continue": false, "stopReason": <guard>, "hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": <guard>}}` |
| `PermissionRequest` (SHOULD) | emit `permission.requested {source: tui_hook}` with options `allow-once` (allow_once), `allow-always` (allow_always, only if `permission_suggestions` is non-empty), `reject` (reject_once); wait for an answer, also while the connection is away and the lease only suspended (modes.md §5.5, D-685). Several at once are several requests | `{"hookSpecificOutput": {"hookEventName": "PermissionRequest", "decision": {"behavior": "allow"}}}` (+ `"updatedPermissions": <permission_suggestions>` for allow-always) or `{"behavior": "deny", "message": "Denied in Lunafold"}`; the lease ended and no other device has the session: exit 0, no output, and the terminal shows its own dialog; another device has it: `deny` with `<guard>` |
| `PermissionRequest` of the tools `ExitPlanMode` and `AskUserQuestion` (D-367) | not relayed, since only the terminal takes the answer: state `awaiting_permission` with `terminalAsk` `plan` or `question`, then `running` (§3.4) | exit 0, no output, at once: the terminal shows its own dialog |
| `Stop` | turn ended (`end_turn`) after the transcript catches up (§3.4) | exit 0 |
| `StopFailure` | `turn.ended {stopReason: error, error}`; the code follows the hook's `error` type: `authentication_failed`, `oauth_org_not_allowed`, `account_on_hold` and `cloud_credential_error` → `agent_auth_failed`; `rate_limit` and `server_error` → `unavailable`; any other known type → `internal`; only for a type it does not know the daemon reads the words of the message | exit 0 |
| `Interrupt` | `turn.ended {stopReason: interrupted}` | exit 0 |
| `SessionEnd` | detach; an unwrapped `claude` then gives the lease back as at a terminal's close once its process is gone and no other process has the session open (modes.md §5.7, D-128) | fire-and-forget |
| `Notification` (matcher `permission_prompt\|elicitation_dialog\|elicitation_url_dialog\|elicitation_response\|elicitation_complete`, D-367) | `permission_prompt` → state `awaiting_permission` with `terminalAsk: permission`, unless an ask of `PermissionRequest` is open, or the list of live sessions (§3.4) says `busy` or `idle`: then it comes after its answer; the two dialogs (a form or a page that an MCP server asks for) → the same with `terminalAsk: question`; the last two → `running` (§3.4) | exit 0 |
| `MessageDisplay` (D-145) | Claude Code runs it for each batch of completed lines of an assistant message it is about to show (input `message_id`, `index`, `final`, `delta`). While this laptop holds the session's lease the daemon relays `delta` as live text: an ephemeral `terminal_message_chunk {messageId: <message_id>}` (stream.md §8.6). A batch with an empty `delta` (the last one of a message that ends on a newline) sends nothing | exit 0, no output: the terminal shows the text unchanged |

**While Lunafold's own sessions are off** (config.md §3; D-1097, D-1100), seven of these hooks do this instead:

| Event | Daemon action | Reply |
|---|---|---|
| `SessionStart` | register the session with its attachment, which the answer does not wait for, and ask for no lease; is this terminal old (steps 4 and 5), by what this device knows, within `hookFastPathMs`? | exit 0; when it is: `{"systemMessage": <old text>}`, without its last sentence |
| `UserPromptSubmit` | the steps below, at most `hookPromptMs` together | allowed: exit 0, no output; held back: `{"decision": "block", "reason": <text>, "hookSpecificOutput": {"hookEventName": "UserPromptSubmit"}}`, which leaves the words of the prompt on the screen |
| `PreToolUse` | when this terminal's reply runs without a lease, since it ran out or never came: `lease.request {reason: tui_prompt}`, not again in this reply once it was refused | always exit 0, no output, at once: it stops no tool |
| `Stop`, `StopFailure`, `Interrupt` | the reply ends as above; the conversation goes up, then `idle`, then the lease goes back (modes.md §5.7) | exit 0 |
| `SessionEnd` | detach; once the process is gone and no other one has the session open, also without a lease: the lease goes back, and a pass of the agent state runs at once, which puts a newer conversation in place | fire-and-forget |

**A prompt** (`UserPromptSubmit`) goes these steps:

1. A terminal that goes its own way (§4.4) takes the same steps, but where they would hold the prompt back it is allowed,
   and a lease that it got goes back at once. It waits for no connection, and its steps take at most `hookFastPathMs`.
2. The connection is away: after a sleep wait for it at most `hookComeBackMs`, after any other break at most
   `hookFastPathMs`, once for each break. Away for more than `reconnectMaxMs`: wait for nothing. A hub that is away holds
   nobody back.
3. `lease.request {reason: tui_prompt}`, with `anyway` when the message is sent again after the text for `behind` (§4.4).
   Refused: held back with the text for its `why`. `session_not_found`: register the session and ask once more. No answer
   within `hookFastPathMs` over a connection that is there: held back with the old text when this device knows itself that
   the terminal is old, as at `SessionStart`, else allowed. A grant that comes later is the reply's all the same, and goes
   back when none runs.
4. Granted: is the `transcript` of the answer the version that the copy here goes on from, or is none stored: allowed at
   once, without waiting for the state sync. Else the two texts are compared, and only lines that somebody said count
   (state.md §13.4). The stored one is not ahead: allowed. It is ahead: the lease goes back at once, and the prompt is
   held back with the old text. No time left to compare: held back when another device wrote the stored one last, else
   allowed.
5. **A window older than its file** (D-1109) is held back with the old text too, whatever the comparison says and also
   while the hub is away, since the newer messages are here. Claude Code reads the file of a session before its list of
   live sessions names it, so newer messages can take the file's place in between: the file has every word, and the window
   shows the text from before. So it is when they were put in place after this `claude` began, and after the last hook
   that it ran before it opened the session (`/resume`). They are in place once the file has them, also while a busy disk
   still takes its time to save them. The time that passed in between counts, not what the wall clock said: one that is
   put right makes no window old (D-1134). When the system does not tell when it began, nothing is said. What such a
   window writes after its message was sent again becomes a session of its own (state.md §13.9).

A device that has no connection, a daemon that is down or late, and an error that is not named here all let the prompt
through: the text decides later, and no word is lost (state.md §13.4, §13.9).

`UserPromptSubmit` fires with `source` `user`, `sdk`, `system`, `loop_wakeup`, `schedule_wakeup` or `poll_event`
(claude-state.md): in a terminal's `claude` every source requests the lease and emits `turn.started {source:
terminal}`, and a refusal blocks every source the same way (IM-21), but for the prompts that nobody typed while Lunafold's
own sessions are off (§4.4). In the `claude` an ACP adapter runs, the hooks do nothing (§4.3).

If the terminal answers a relayed permission first ("whichever decides first applies"), the daemon resolves the pending
request with `by: terminal` as soon as §3.4 shows it, or at `Stop`, and sends the state of §3.4. A hook that is gone
takes no answer (Claude Code ends its hooks at a "no" or Esc in the terminal): its request is resolved at once with `by:
terminal`, and with `by: runner` when it waited `hookPermissionTimeoutS`. Whether the terminal dialog stays usable while
the hook waits must be tested before "approve from phone" is promised for terminals (claude-state.md risk 2).

### 4.2 Install and uninstall without clobbering

- `lunafold hooks install` edits only `<cfg>/settings.json` (user settings), read-modify-write, preserving every other
  key. Invalid JSON → refuse and report (`lunafold doctor`).
- Per event it appends one matcher group: `{"matcher": "*", "hooks": [{"type": "command", "command":
  "<absolute path of lunafold>", "args": ["hook", "<Event>"], "timeout": <s>}]}` (no `matcher` for events without one,
  the types of §4.1 for `Notification`). Timeouts (s): `PermissionRequest` `hookPermissionTimeoutS`; `SessionEnd` and
  `MessageDisplay` 1; all others 10. No `onFailure` (fail-open). An older install can lack the `MessageDisplay` group or
  have another `Notification` matcher: `lunafold doctor` says so, and `lunafold hooks install` puts it right.
- Lunafold's groups are recognised by `args[0] == "hook"` and a `command` whose basename is `lunafold`. Re-install
  replaces them (also after the binary moved); uninstall removes only them (an event array left empty is removed). On every
  system `lunafold.exe` in any case, behind `/` or `\`, counts as that name too: such a file can come from a PC. Claude Code
  starts a hook with `args` itself, without a shell, so it needs no Git Bash there.
- Write a temp file in the same directory, fsync, rename; keep `settings.json.lunafold-backup-<UTC YYYYMMDDTHHMMSSZ>`
  (newest 3). Running terminals pick the change up (hooks are hot-reloaded).
- Never written into project settings; stripped from the synced config (state.md §14.1).
- Only this command writes the hooks, and setup runs it in every run. The daemon never does. Since a re-install takes
  every group of Lunafold's out first, a run with fewer events (§4.1) leaves none of the others behind.

### 4.3 Hook handler `lunafold hook <Event>`

Reads the hook input from stdin, `POST /v1/hooks/<Event>` to the daemon (config.md §3), writes `HookReply`. Budgets:
`UserPromptSubmit`, `PreToolUse` `hookFastPathMs` (the daemon answers from memory; a lease request that needs the router
waits at most this long, then fails open), but `UserPromptSubmit` `hookPromptMs` while Lunafold's own sessions are off;
`PermissionRequest` up to `hookPermissionTimeoutS`; `SessionEnd`
`hookSessionEndBudgetMs`, no reply awaited; `MessageDisplay` 200 ms (Claude Code shows each batch of lines only once
the hook returned, so the terminal never waits longer; when the daemon is late the lines are shown and not relayed);
others 2000 ms. Daemon down or late → exit 0, no output (fail-open); malformed
input fails open too. The handler sends the caller's (the `claude` process's) pid as `tuiPID`; in Go it reaches
`HookHandler.Handle` through `claude.WithHookCaller(ctx, …)`. A `PermissionRequest` goes through `PermissionRelay.Ask`
with `toolCall.toolCallId` = the hook's `tool_use_id` (else `lf_perm_<ULID>`); an answer typed in the terminal is
reported with `Resolve(sessionId, toolCallId, "terminal")` (stream.md §8.3: outcome `cancelled`, `by: terminal`). The real
guard against stale writers is syncer fencing (state.md §13.4).

The `claude` an ACP adapter runs (§2) loads the same user settings, so it runs these hooks too. Its environment has
`LUNAFOLD_ACP=1` (§2.2), which the adapter and Claude Code pass on to hooks: `lunafold hook` then exits 0 with no
output and does not call the daemon. That session's runner already holds its lease and reports its turns and
permission requests (§3). A `tui` lease request there is the kind switch of §4.4: refused while the agent runs the
session, which blocked the agent's own prompt, and granted while it is idle, which stops the agent (DECISIONS.md
D-131).

### 4.4 Stale terminals and guard messages

**While Lunafold's own sessions are off** (D-1100) there are three reasons to hold a prompt back, with these texts and no
other. Each has the same way on, so nobody is ever stuck, also when the other computer is off (`<device>` = its name,
`<id>` = the session id):

| When | Text |
|---|---|
| running: `lease_held` with `why: running` | `Lunafold: <device> is still answering in this session, or waits for your answer there. When it is done, close the session here and open it again: claude --resume <id>. To go on here now, send your message again.` |
| behind: `lease_held` with `why: behind` | `Lunafold: the newest messages of this session are still on <device>. They come by themselves once it is on and online. Then close the session here and open it again: claude --resume <id>. To go on without them, send your message again.` |
| old: the stored conversation is ahead of this terminal's, or the window is older than its file (§4.1) | `Lunafold: this session has newer messages from <device>. Close it here and open it again: claude --resume <id>. To go on without them, send your message again.` |
| old, and another `claude` of this computer has the session open too: no file is replaced while one has it open | `Lunafold: this session has newer messages from <device>. It is open in another window on this computer too. Close both, then open it again: claude --resume <id>. To go on without them, send your message again.` |

- **Each reason holds back once.** A prompt that a person sends at least `hookAgainMs` after its reason held one back for
  the first time is sent again, and goes through, whatever held prompts back in between. One that goes through because
  nothing holds it back ends that: the next reason is a first one.
- **Whose count that is.** Each terminal has its own, a new one each time that it opens the session (`SessionStart` with
  any `source` but `compact`). A program that starts a `claude` for each message has no window that a person could close
  and open again: its entry in the list of live sessions has an `entrypoint` that begins with `sdk-`, or there is none.
  There the session has one count for all of them, also for what the next two points say.
- **After `running` and old the terminal goes its own way.** It keeps no lease, so it holds no other computer up, and none
  of its prompts is held back any more. That ends when its text is the session's again: a prompt gets the lease, and the
  stored conversation is not ahead. What it says becomes a session of its own once it is closed (state.md §13.9).
- **After `behind`** the message asks with `anyway` (modes.md §6) and gets the lease as in any terminal: nobody waits for
  what is missing any more.
- **A prompt that nobody typed** (`source` `loop_wakeup`, `schedule_wakeup`, `poll_event` or `system`) is never held back,
  since nobody reads the text there and a loop or a helper would end without a word. Where a typed one would be held back
  its reply runs without a lease, and what a person sends after it is held back all the same.
- The start of a session shows only the old text, as a notice, without its last sentence.
- Without a name for the device the text says `another computer`.
- No terminal is interrupted and no tool is denied. The rest of this section is for sessions with Lunafold's own agents.

With them on:

- Each attached TUI process has `attachEpoch` (the session epoch when it attached or last held the lease). It is
  **stale** when the session's lease moved to another device after `attachEpoch` (DESIGN §16.9).
- Exact texts (`<id>` = session id, `<device>` = device name):
  - elsewhere: `Lunafold: this session is running on <device>. Exit, then run "lunafold claude --resume <id>" to continue here.`
  - stale: `Lunafold: this session continued on <device> while this terminal was open, so this copy is out of date. Exit, then run "lunafold claude --resume <id>".`
  - returning: `Lunafold: this session continued on <device>; continuing here with its work.`
  - returning, when no other device ran the session since this terminal had it (after a sleep; the wrapper's `stop`
    carries `holderName: ""`, D-123): `Lunafold: continuing this session here.`
  - stale, in that case: `Lunafold: this terminal no longer runs this session. Exit, then run "lunafold claude --resume <id>".`
  - another agent has the conversation (`lease_held` and `lease.revoke` name it in `agent`, handoff.md §13; instead of every
    other text, in the hooks' guard, at `--resume` and in the banner): `Lunafold: you picked <agent> for this session. To
    write with Claude again, pick it in the app.` It says no more, since the change can still fail. When that is Claude again: `Lunafold: this session goes on in another one. Exit,
    then run "lunafold claude --resume <that id>" to continue here.` The device remembers it while it runs, so it also stands
    without a network.
  - cloud mode (`mode_forbids`, only from a router older than D-451): `Lunafold is in cloud mode, so sessions run on the
    cloud machine. Use the web page, or run "lunafold mode laptop".`
  - on the cloud machine (the hooks' guard when `lease_held` names `holderKind: "machine"`, which includes a session whose
    place it is with no lease held, modes.md §1; instead of elsewhere): `Lunafold: this session is on the cloud machine. To switch
    it to this laptop, use "Switch to laptop" on the web page, or exit and run "lunafold claude --resume <id>".`
  - wrapper `stop {reason: in_cloud}` (§4.5): `Lunafold: this session is on the cloud machine. It stays there until you
    switch it to this laptop.`; with `busy`: `Lunafold: this session is on the cloud machine, which is working on a
    reply. It stays there until you switch it to this laptop.`
  - kept there (Enter, or no terminal to ask on): `Lunafold: the session stays on the cloud machine. "Switch to laptop"
    on the web page brings it back into this terminal.`
  - wrapper banner at `lease_lost`: `Lunafold: this session moved to <device>; this terminal no longer runs it.`; when no
    other device has the session and a reply was cut (the event has no `holder`): `Lunafold: the reply stopped. This
    session goes on here by itself.`, and the texts after it name no device unless a `stop` names one. An idle terminal
    keeps its session over a sleep, a lost connection or a restart of the daemon, so it is told nothing (D-454).
- The stale text is for a TUI that nothing restarts (DECISIONS.md D-115). While a `tui` grant brings the session back into its wrapped TUIs
  (handoff.md §2.2 A5), their wrappers restart `claude` by themselves, so the returning text replaces it: in the
  wrapper's `stop {reason: return}` and in the hooks of a stale `claude` that a wrapper of that session runs, which
  block prompts and deny tools with it. The return owns its lease (that epoch, D-121): no hook releases it, whichever
  `claude` runs the hook (an unwrapped one, or one the return just stopped, gets the stale text); a lease of another
  epoch a hook gets (after a failed return gave its lease back) is the hook's as usual. A return that fails after
  its `stop` restarts nothing and sends `stop {reason: stale}`. A daemon restart between that `stop` and the `restart`
  leaves the terminal to the new daemon: the wrapper registers again with `stopped: "return"` (config.md §3, D-122), and a
  `tui` grant that brings the session here restarts it, else the daemon sends `stop {reason: stale}`.
- `lease.lost`, a self-fence or a device stopped for good (modes.md §5.5) for a wrapped TUI → a running reply is
  interrupted, and the banner above says which device has the session or that the reply stopped (D-454), once per loss
  (a self-fence and the loss that follows it are one). An idle terminal whose session nobody has is told nothing.
  Unwrapped: the guards above.
- **One local writer** (CR-5): before a handoff step A3 (handoff.md) adopts or materializes a session, a wrapped TUI
  that has it open gets WrapperEvent `stop {sessionId, reason}` (end the child, keep the terminal; reasons
  `kind_switch`, `lease_lost`, `stale`, and `return` when A5 restarts it) and is waited for up to `agentExitWaitMs`; A5
  later sends `restart`. A wrapper that asks after `stop {reason: in_cloud}` (§4.5) gets that `stop` too, which ends its
  question; it has no `claude` to wait for. With an unwrapped TUI open (a live pid in `<cfg>/sessions/*.json`) the
  device releases with the granted continuation and the session is `paused(open_in_stale_terminal)` until that pid
  exits. The registration that goes before that release names the process, also one that is no terminal, such as a
  Claude of another app: the router then waits for it instead of granting the session again and again (D-606). A kind
  switch on the holding device (`tui_*` while its ACP agent runs the session) is refused with `lease_held {holderKind}`
  while the session is `running`, `awaiting_permission` or has open inputs; when idle it is granted as a new epoch
  (modes.md §5.2).

### 4.5 `lunafold claude [args]` (PTY wrapper, SHOULD)

Without sessions of our own (config.md §3) there is no wrapper: the command starts `claude`, the program that a typed one
would be, with the same arguments on the same terminal, and ends with its status. On macOS and Linux `claude` takes the
command's place, so Ctrl+Z and every signal are its own. It stands in no help. The hooks do the rest, as for a typed
`claude`. What follows holds with `on`.

- Runs `claude` with the same args in a PTY (raw mode, `SIGWINCH` forwarding, exit code passthrough), registers with
  `POST /v1/wrapper`, follows `WrapperEvent`s (config.md §3). On Windows the PTY is a pseudoconsole, the console's size
  is read every `wrapperResizePollMs`, and a Ctrl+C that a person types goes to `claude` (D-428).
- `--resume <id>` (or `-r <id>`): first `lease.request {local_resume}` through the daemon; when another laptop holds
  the session (`lease_held` with `holderKind: laptop`), print the elsewhere text (§4.4) naming it (`GET /v1/devices`;
  unknown: `another device`), ask nothing and exit 1. If the machine has the session (`holderKind: machine`, also with
  no lease held, modes.md §1), read it (`GET /v1/sessions/{id}`) and ask "Switch to laptop". While the cloud
  machine works on no reply: `This session is on the cloud machine. Switch to laptop? [Y/n] ` (y or Enter: `turn_end`,
  which moves an idle session at once). While it works on a reply (`state` `running` or `awaiting_permission`):
  `This session is on the cloud machine, which is working on a reply.`, then `Switch to laptop? 1 = when this reply
  ends, 2 = now (stops the reply there and continues it here), Enter = keep it on the cloud machine: ` (1: `turn_end`,
  2: `now`). Then call `POST /v1/sessions/{id}/bring-back {when}` with the laptop's device token (auth.md §4.3; no
  admin token), wait for the grant and materialization, then start `claude -r <id>`. The wait polls the lease every
  `wrapperBringBackPollMs` for up to `wrapperBringBackWaitMs`, with no limit while the session's `switchAtTurnEnd`
  says the switch waits for the reply to end (read every 5 polls): the limit counts from that reply's end. Texts: kept
  there: `Lunafold: the session stays on the cloud machine. To switch it to this laptop, use "Switch to laptop" on the
  web page or run "lunafold claude --resume <id>" again.`; after the switch: `Lunafold: switching the session to this
  laptop...`, or while it waits for the reply: `Lunafold: switching the session to this laptop when the reply on the
  cloud machine ends; waiting for it...`, or after `now` during a reply: `Lunafold: switching the session to this
  laptop; the reply stops on the cloud machine and continues here...`, also after `1` when the session read showed a
  reply and neither `canSwitchToLaptop` nor `switchAtTurnEnd` (a router before 0.1.1, which ignores `when` and stops
  the reply). Ctrl-C ends the wait and the wrapper.
- `stop` event → end the child (SIGTERM to its process group, SIGKILL after `agentExitWaitMs`), print the event's guard
  text and keep the terminal open.
- `stop {reason: in_cloud, busy?}` (D-129): the owner put the session on the cloud machine. After the in_cloud text (§4.4) the
  wrapper asks on its terminal: without `busy` `Switch to laptop now? [y/N] ` (y: `turn_end`), with `busy` the 1 / 2 /
  Enter question above. Its own terminal reader reads the answer (the only reader). A failed bring-back prints
  `Lunafold: could not switch the session: <message>` and asks again; Enter prints the kept-there text of §4.4. After
  a switch it waits as above: the daemon's `stop {reason: return}` and `restart` bring the session back into this
  terminal, and any `stop` or `restart` ends the question or the wait. When the session does not come back: `Lunafold:
  the session did not come back. Exit, then try again with "lunafold claude --resume <id>".` Without a terminal
  (stdin not a terminal) it prints the kept-there text and asks nothing.
- `lunafold bring-back <id> [--now]`: `POST /v1/sessions/{id}/bring-back` with `turn_end` (a running reply ends on the
  cloud machine first), `--now` with `now`; prints `switching <id> to this laptop when its reply ends`, `switching <id>
  to this laptop now; its reply stops on the cloud machine and continues here`, `switching <id> to this laptop`, or
  `<id> is not on the cloud machine` (`changed: false`). It reads the session first (`GET /v1/sessions/{id}`): when it
  shows a reply and neither `canSwitchToLaptop` nor `switchAtTurnEnd` (a router before 0.1.1 ignores `when`), the
  default prints the `now` text, since that router stops the reply.
- `restart` event → terminate the child, start `claude --permission-mode <mode> -r <id> ["<prompt>"]` (§2.4). A prompt
  that begins with `-` gets `--` before it, so that `claude` takes it for no option. Daemon unreachable → run `claude`
  directly with a warning.

### 4.6 `lunafold doctor` checks (agent part)

Hooks installed, with the matchers of §4.1 and pointing at the current binary; `disableAllHooks` set (error); managed
`allowManagedHooksOnly` (error); `settings.json` parses; `claude` found, version ≥ `claudeCodeMinVersion`; adapter
installed at the pin; Node ≥ 22.19; Keychain items present; daemon and router reachable with the Lunafold User-Agent (BIC
check); `server_key`: a machine with another seal key than the one that this computer read over SSH, or one that the
router called removed and lists again (warning), and each machine that gets values only because a yes names its key
(values.md §3.3); `gpu`: the line of each server's graphics card (machine.md §7.11), a warning with the states
`restart` and `unavailable`; on Windows, that the daemon gets the notices of sleep (`power`, D-429), that Git for Windows
is there (`git`), that Lunafold's scheduled task is (`startup`, D-860), and, by name, the files that this PC cannot hold
(`names`, D-423) and the scripts with CRLF that fail on Linux (`line_ends`, D-859): warnings, each with one step that
helps. For each added agent `agent.<kind>` says where it stands (§3.12): fine when it is ready or being set up, else a
warning, with the command when it needs a sign-in. Without sessions of our own (config.md §3) doctor looks at neither the
adapter, Node, a sign-in nor added agents, and wants the seven hooks of §4.1. `agent_file` is a file in
`~/.lunafold/agents` that Lunafold cannot take, with the reason (warning, agent-profiles.md §8).

### 4.7 Old conversations stay on a computer (D-809)

An agent can delete old conversations by itself; Claude Code does so after 30 days. While the setting `olderWork` is
`machines` (config.md §6), what the router has no room for is on the computers alone. So each computer, never a server,
asks every agent adapter that has the seam `SessionKeeper` to stop that. For Claude it is `cleanupPeriodDays` in
`<cfg>/settings.json`, set to `keepSessionsDays` (3650) the way of §4.2: the order and all other keys stay, and a file
that does not parse is left alone, with a warning, and tried again at the next start.

- A number that is higher already stays. A computer where managed settings name the key is left alone.
- It is written once for each choice of the owner. Whoever sets another number afterwards keeps it.
- Lunafold remembers what stood there (`~/.lunafold/state/keep-sessions.json`). `lunafold hooks uninstall`, which
  `uninstall` runs, puts it back when the file still says 3650.
- The key goes to the servers with the other settings (state.md §14.1), and to another computer only where it is longer
  than there (state.md §13.7). A file that has it already, by the owner's hand, from another computer or by a sync of
  his own, is left alone, and nothing is put back.

## 5. Tool setup on the cloud machine (DESIGN §5 "tool setup")

Without sessions of our own (config.md §3) none of this runs: it all comes through the agents' namespaces, which a
machine does not have then (machine.md §1.10). So there the npm tools, `machine-setup.sh` and git's author are missing.

| Level | What | How |
|---|---|---|
| MUST | Claude Code version alignment (§3.8) and the synced user config (`config` class) | runner |
| SHOULD | the tool list of each laptop, `config/devices/<deviceId>/manifest.json` (state.md §13.7): `{generatedAt, claudeCodeVersion, node: {version}, npmGlobals: [{name, version, source?}], homebrew?, runtimes?, installed?, databases?}` (the last four are for the next computer, environment.md §11; no machine reads them) (`npm ls -g --depth=0 --json --no-update-notifier`, excluding `npm`, `corepack`, `lunafold`, `@anthropic-ai/claude-code`) | each of the laptop's calls ends after `toolListTimeoutMs`, and when one fails the last list stays (state.md §13.6); the laptop leaves out linked packages (a symlink under `npm root -g`); the origin of other globals cannot be checked (verified: `npm ls -g --json --long` on npm 10.9.4 reports no `resolved` for global packages), so the runner installs missing globals as `luna` with `npm_config_prefix=/data/npm-global npm install -g --ignore-scripts --registry=https://registry.npmjs.org/ --no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc <name>@<version>` (Go: `contract.MachineNpmConfigArgs()`; npm refuses `/dev/null` for both) into `/data/npm-global` (on the agent's `PATH`, §2.2); the manifest is written through the laptop adapter's optional generator, the runner reads the lists of all laptops together and installs each tool at its highest version; it leaves out one whose `source` is `other` (§5.1), with the same warning, since by its name the registry would give what somebody else published; it reads `tooling/manifest.json` while no laptop has a list of its own; what its laptop cannot say stays as it stood in its own list (state.md §13.7); a package that needs install scripts belongs in the owner's `machine-setup.sh` (SEC-13); failures → warning `tool_install_failed {name}`; `lunafold doctor` lists the left-out names |
| SHOULD | `tooling/machine-setup.sh` (the owner's `~/.lunafold/machine-setup.sh`) | runs once at every runner start (D-118), after the npm globals, as user `luna`, cwd `/data`, in a process group of its own, timeout 15 min (at the timeout or the runner's stop the group gets SIGTERM, then what is left of it SIGKILL after 2 s, or after 4 s when the shell itself ignores SIGTERM; a process that leaves the group, with `setsid` or `set -m`, is not stopped), log `/data/logs/machine-setup.log` (each run starts with a line `=== machine-setup.sh start <UTC time, RFC 3339> sha256:<hex of the script>`; a log over `logMaxBytes` becomes `machine-setup.log.1`, replacing the one before, when the script next starts). What it installs under `/home/luna` stays (the home folder is on a volume, machine.md §1.3); what it installs elsewhere on the root filesystem is gone at every start of a Fly machine and at every image update of an own machine (machine.md §6). So the script must be safe to run again (check before installing), and no marker skips it (older runners' `/data/state/machine-setup.<sha256>.done` files are ignored); failure → warning `machine_setup_failed`, the runner continues |
| COULD | Python tools (`pipx`/`uv tool` lists) | same pattern |
| MUST | git's author (D-795): `git: {name, email}` in the same manifest, from `git config --global` `user.name` and `user.email` | the computer leaves `git` out when one of them is not set, is longer than `gitAuthorMaxBytes` or is not one line of printable text. A computer without npm still sends the manifest for it. What a computer cannot say stays as another one stored it (state.md §13.7): `npmGlobals` without npm, `node` without Node, `git` without an author. When nothing is stored, `npmGlobals` is empty and `node` is version `0.0.0`. After each config sync that brought another manifest, not only at its start, the runner writes the author as root to `/run/lunafold/gitconfig` (0644), which the image's `/etc/gitconfig` includes. With several computers the manifest that changed last counts (state.md §13.7). Without `git` the file is left out and git's own message stands. The owner's or a repository's own setting on the machine still wins, by git's order of files |

The runner runs the tool setup once per start, in the background after the first config sync and the start's first
agent software install attempt (machine.md §1.5, §1.7: `claude` is on `PATH` once installed): it never delays `hello`
or grants, and it is skipped while `LUNAFOLD_ACP_AGENT_COMMAND` is set. Its npm calls and
`machine-setup.sh` get only `PATH` (the runner's, then `<LUNAFOLD_DATA>/npm-global/bin`), `HOME=/home/luna`, `LANG`
when set, the runner's proxy and CA variables `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` (each in either case) and
`NODE_EXTRA_CA_CERTS` when set (Go: `contract.NpmPassthrough`), and for npm also `npm_config_prefix` and
`npm_config_cache=/home/luna/.npm`: no agent credential, no `LUNAFOLD_*` or `FLY_*` (sec-device F6). Go: an adapter
that does tool setup implements the optional `contract.ToolSetup`; the runner calls `SetupTools` once per start and
adds the returned warnings to `device.status`.

### 5.1 npm tools on a laptop (D-872, D-881)

`app/internal/runtime/localtools` holds these rules. The daemon runs it once the owner can go on (state.md §13.8), and
again when a list of another laptop changes or a tool that waits is due. A laptop gets the npm tools that the owner's
other laptops have, removed ones included, since a new laptop often takes the place of one. It asks nothing, removes
nothing and changes no tool that is here at another version. `lunafold status` says in one line what is not here and
why. `npmTools: false` in the laptop's config.json switches all of it off (config.md §1). On a Windows PC nothing is
installed.

- **What is missing.** The lists of the other laptops are read together: of each name the highest release, a prerelease
  only when no laptop has a release. A tool that was on this laptop and is gone was removed here by its owner: it does
  not come back. An npm folder of another Node version starts anew. Never a tool: `npm`, `corepack`, `lunafold`, and a
  package that an agent profile installs (an agent comes from its maker's own installer).
- **Where a tool came from** is in the list: `source` is `public` or `other`. npm does not say it (§5), so the laptop
  that writes the list looks once for each version: `public` when its own npm takes the name from the public registry
  and that registry's record of the version has the same commands and dependencies as the package on this disk, else
  `other`. While it cannot ask, the list has no `source` for the tool, and it asks again with the next one.
- **The checks,** in this order, before anything is installed. The first one that fails decides:

| Check | Else |
|---|---|
| the name and the version have the form that §5's manifest allows | cannot |
| the list says that the tool came from npm's public registry, `https://registry.npmjs.org/`; this laptop's npm takes the name from there too (a scope can have a registry of its own, and the setting `scope` makes that one count for every name); the registry has that version | cannot |
| its `os` and `cpu` allow this laptop | cannot |
| its own `package.json`, read from the package file after the registry's `integrity` matched it, says the same name, version, `bin`, `os`, `cpu` and install scripts as the registry, and its commands in a form that npm describes. Keys count by their exact letters, and of two the last one, as for npm | cannot |
| it adds no command of this list: `sudo`, `su`, `git`, `ssh`, `sh`, `bash`, `zsh`, `node`, `npm`, `npx`, `python`, `python3`, `pip`, `pip3`, `docker`, `make`, `curl`, `lunafold`, and the commands of every agent that has a profile; and none that this laptop's `PATH` has from elsewhere | held |
| every version that npm picks, for it and for all it pulls in, is at least `npmMinReleaseAgeDays` old, by npm's own `--before` | wait |
| everything it pulls in comes from that registry too: nothing from git, another address or a folder | cannot |

- **The states.** *Install* runs by itself. *Wait* is tried again after a day. *Held* and *cannot* are never installed
  by Lunafold: the laptop's list names them with one plain reason, and the owner can run npm himself. They are looked
  at again after a day, or when the version changes. None is a question or a warning. A list that does not say where a
  tool came from counts as one from elsewhere.
- **npm's own plan comes first.** `--ignore-scripts` is not enough: npm 10 runs the scripts of a dependency from git
  all the same, and links its commands. So the same npm, with the same options and date, first writes down what it
  would take (`install --package-lock-only`, in an empty folder that is deleted again). When a package in it does not
  come from the registry itself, nothing is installed. Neither run gets git or a shell.
- **The command:** `<npm> install -g --ignore-scripts --git=/usr/bin/false --script-shell=/usr/bin/false
  --registry=https://registry.npmjs.org/ --before=<date> --no-update-notifier <name>@<version>`, with the owner's own
  npm by its real path and his npm settings, so the tool lands where his own `npm install -g` puts it. When those
  settings hold a stricter `before` or `min-release-age`, the stricter one counts. When they hold `min-release-age`,
  the command has `--min-release-age=<days>`, the higher of the two, in place of `--before`: npm 11.10 to at least
  11.14 stops when it gets both. Never as root or with `sudo`, one tool at a time and by one daemon at a time, in a
  process group that a stop ends, at most `npmInstallTimeoutMs`, and only while the disk's reserve (data.md §5.5)
  stays free. It gets no credential and no `LUNAFOLD_*` variable.
- **Which npm.** The first one on the owner's `PATH`. A folder counts only when it is an absolute path that others
  cannot change: not one that everyone may write, not one in a folder where everyone may put another in its place, no
  project's `node_modules/.bin`.
- **When it fails.** An npm folder that needs an administrator: nothing is installed, and one line gives npm's own advice,
  a Node version manager. Every other failure is tried again after the first of `npmRetryHours`, then after the second,
  each time. The output goes to `~/.lunafold/logs/tools.log`, without tokens. A laptop without npm gets one line.

## 6. Fake ACP agent (`app/cmd/fake-acp-agent`, A2)

A Go binary speaking ACP v1 over stdio that behaves like claude-agent-acp 0.118.1 for tests (no model calls).
`fakes.ACPAgent` (`app/internal/contract/fakes/acp.go`, IM-9) is the in-process version on a `fakes.Process`: same
methods and `fake:` commands but `fake:append`, `fake:work`, `fake:run`, `fake:limit` and `fake:mcp`, no transcripts
(`fake:truncate` is a no-op, no continuation on resume), `AddSession` stands in for an existing transcript. A3 tests its
ACP client against it; A2's binary may reuse it and adds the transcripts.

- `initialize` → `{protocolVersion: 1, agentCapabilities: {loadSession: true, sessionCapabilities: {resume: {}, list:
  {}, close: {}}, promptCapabilities: {image: true, embeddedContext: true}}, agentInfo: {name: "fake-acp-agent",
  version}}`.
- `session/new` → a random UUID; `session/resume` → `-32002` if no transcript; `session/load` replays; `session/list`;
  `session/set_mode` (modes `default`, `acceptEdits`, `plan`, and `auto` and `bypassPermissions` where `_meta` opens them,
  §2.4); `session/close`; `session/cancel` ends the running turn with `stopReason: cancelled`.
- `session/resume` and `session/load` look only at `<cfg>/projects/<enc(realpath(cwd))>/<sid>.jsonl` (no scan). A new
  process goes on in the mode of the transcript's last prompt, where the session offers it, else in `default`.
- Writes Claude-format transcripts at `<CLAUDE_CONFIG_DIR or ~/.claude>/projects/<enc(realpath(cwd))>/<sid>.jsonl`:
  `user` records (uuid, parentUuid, cwd, timestamp, sessionId, a prompt's `permissionMode`), `assistant` records sharing
  `message.id` across blocks, `tool_use`/`tool_result`, `ai-title`, `last-prompt`, `system compact_boundary` +
  `isCompactSummary`; live updates use the same ids (`messageId` = `message.id`, `toolCallId` = `tool_use.id`).
- Like the real adapter it sends `available_commands_update` a moment (about 30 ms) after every `session/new`,
  `session/load` and `session/resume`, always: no switch turns it off (D-609). At a cancel the tool call that runs ends
  with an error result. It notes a prompt of several text blocks block by block.
- Scripted by the prompt text: each line of a prompt starting with `fake:` is a command, run in order:

| Command | Behaviour |
|---|---|
| `fake:echo <text>` | stream `<text>` as `agent_message_chunk`s, end turn |
| `fake:stream <n> <ms>` | n chunks, `<ms>` apart |
| `fake:tool <Name> <json input>` | `tool_call` then `tool_call_update completed` (Claude tool names and kinds, §3.3) |
| `fake:write <relpath> <text>` | write a file under cwd (as a `Write` tool call) |
| `fake:rm <relpath>...` | remove files or whole folders under cwd, like `rm -rf` (as a `Bash` tool call) |
| `fake:read <relpath>` | a `Read` tool call whose result is the file's text |
| `fake:ls <relpath>` | a `Bash` tool call `ls -1A <relpath>` whose result is the directory's names, one per line |
| `fake:context` | say `context {"chain": [...]}`: the messages the agent would send to the model. Like Claude Code loading a session, it follows `parentUuid` from the transcript's last message back to the first record or the last `compact_boundary`; tool blocks are named, not quoted |
| `fake:permission` | `session/request_permission` with the adapter's options (`allow-once`, `allow-with-updates`, `reject`); records the outcome as a tool result. In `auto` and `bypassPermissions` the tool runs unasked, and its result says so |
| `fake:bash <command>` | as `fake:permission`, for that command; it also runs unasked when `permissions.allow` of the config dir's `settings.json` has exactly `Bash(<command>)`. The file is read at each question, as Claude Code takes a change of its settings |
| `fake:elicit <json schema>` | `elicitation/create` (form) and echo the answer |
| `fake:plan <item>;<item>` | `TodoWrite` tool call + `plan` update |
| `fake:sleep <ms>` | keep the turn running (cancel and handoff tests) |
| `fake:append <relpath> <everyMs> <afterCancelMs>` | a `Bash` tool call of a program that adds `row <n>` to the file every `<everyMs>`; after a cancel it needs `<afterCancelMs>` more for its last rows and `END` |
| `fake:work <file> <label> <n> <ms> <afterCancelMs>` | `n` steps, `<ms>` apart: each writes `work/<label>/t<nnn>.md` under cwd (a `Write` tool call) and one JSON line `{t, run, pid, sid, cwd, label, i, what}` into `<file>`, outside every space; the line has the permission `mode` too. `what` is `start`, `wrote`, `late`, `cut` or `done`; after a cancel it goes on for up to `<afterCancelMs>`: every 100 ms a `late` line and a file `work/<label>/l<nnn>.md` |
| `fake:compact [<ms>]` | append `compact_boundary` + summary records and `compaction_update`. With `<ms>`, the summary follows the boundary after `<ms>`; a turn cut meanwhile abandons it, leaving a boundary without a summary |
| `fake:title <text>` | `ai-title` record + `session_info_update` |
| `fake:truncate <n>` | remove the last n transcript lines (rewrite tests) |
| `fake:run [bg] [timeout=<ms>] <command>` | really run a command, as Claude Code does: the shell line of jobs.md §3 step 2, through the `CLAUDE_CODE_SHELL_PREFIX` of `_meta.claudeCode.options.settings.env` when that is set, in a session of its own, output and errors into one file, `…/tasks/<id>.output`. The result is the output, with `Exit code <n>` in front for a code other than 0. `bg` returns at once, and a command that reaches `timeout` goes on behind; both name the id in `_meta.claudeCode.toolResponse.backgroundTaskId`. The end of one behind is told with the result of the next tool call; when none runs, the agent starts a reply by itself. `session/cancel` sends SIGTERM, 1.5 s later SIGKILL, to the group of the one that the reply waits for; the end of the agent's input to every one. A here-document goes on in the next lines of the prompt, up to its end word |
| `fake:limit` | the reply ends with the error of a plan's limit (`-32003`, `data.errorKind: "rate_limit"`) |
| `fake:mcp <tool> <json>` | call a tool of the stdio servers of `_meta.claudeCode.options.mcpServers`, each started at its first call, and say the answer |
| `fake:crash` | exit 1 mid-turn |
| `fake:hang` | stop responding |

- With `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1`, a `session/resume` of a transcript whose last turn did not end starts a
  continuation turn without a prompt (unless `FAKE_ACP_NO_AUTO_CONTINUE=1`), so both continuation paths are testable.
- **Agents that are not Claude** (agent-profiles.md §9): `FAKE_ACP_PROFILE` = `opencode`, `gemini`, `plain` (only what
  ACP asks for), `options` (its modes are a config option and nothing else), `asks-never` (a mode that no profile has) or
  `signed-out`. Each has its own modes, ids and updates, keeps its chats in `<home>/.fake-agent/`, and has no hooks and
  no continuation. `gemini` writes its context and its tools' answers into its chat as messages of the user. `plain` asks
  for a permission before it announces the call, and then says only how the call ended. They run the `fake:` commands of
  a prompt's last text block, so a handover in front is read and not run. `fake:work` writes to the same file as
  Claude's, so a test sees when two agents work at once. They also know `fake:notice <title>` and `fake:retry
  <error>` (a request failed, and it tries again; without an error: the next try began). They answer `--version` and
  `debug agents --standalone`. `FAKE_ACP_VERSION`, `FAKE_ACP_MODEL`, `FAKE_ACP_IGNORES_SETTINGS=1` and
  `FAKE_ACP_READS_PROJECT=1` change what they say.

## 7. Other agents

agent-profiles.md: what Lunafold knows about each agent as data, and how one without an adapter of its own runs, keeps
its record and moves. An agent at the full level needs its own `AgentAdapter`, namespace `agt_<kind>`, layout table and
allowlist, as Claude has here.

## 8. Codex adapter (`app/internal/agents/codex`)

Implemented by: A2. Sources: OpenAI's pages on `learn.chatgpt.com` (settings, rules, hooks, sandbox, sign-in), the
published packages `@openai/codex` 0.171.0, 0.178.0 and 0.179.0 and `@agentclientprotocol/codex-acp` 2.16.1, and Codex's
source at the tags of those versions. What this section says Codex does was seen in runs of those packages with a
scripted model, or read in that source. Decisions: DECISIONS.md §59.

Two parts use this adapter. A computer syncs the conversations that a person types with Codex, and adds the adapter by
itself where Codex is (§8.5): that part starts no program of Codex but `codex --version`. Sessions that Lunafold runs with
Codex exist only while its own sessions are on (config.md §3). What is not said here is as for Claude (§2, §3).

### 8.1 Programs

- **Codex** (`codex`): the owner's own on a computer, Lunafold's pinned copy on a machine. Below `codexMinVersion` it is
  not started (`agent_start_failed`, details `{cliVersion}`). `codex --version` prints `codex-cli 0.171.0`. Devices need
  not have the same version (no rule like §3.8): 0.171.0, 0.178.0 and 0.179.0 went on with each other's sessions.
- **`codex-acp`** at `codexAcpVersion`: the ACP adapter that starts Codex, installed as Claude's is (§2.1), on a
  computer at `~/.lunafold/agents/codex-acp/<codexAcpVersion>`, on a machine at `/data/codex-acp/<codexAcpVersion>`.
  Command: `node <prefix>/node_modules/@agentclientprotocol/codex-acp/dist/index.js`, with cwd, log and process group as
  §2.2.
- **On a machine** Codex comes from a committed lockfile with `npm ci --ignore-scripts`, without `--omit=optional`: the
  program is in an optional package per processor. Lunafold starts that program itself
  (`vendor/<triple>/bin/codex`), never the package's `codex.js`, which can update itself. An install is whole when
  `codex`, `codex-code-mode-host` and `codex-resources/bwrap` are there.

### 8.2 Environment and settings

| Variable | Value |
|---|---|
| `CODEX_PATH` | absolute path of `codex` |
| `CODEX_HOME` | on a computer only when the owner set it; on a machine `<LUNAFOLD_DATA>/codex-home`, never below `/tmp`, where Codex refuses to make its helper links |
| `CODEX_CONFIG` | the settings below as JSON. `codex-acp` gives them to Codex with each session, above the owner's and the project's files, and no file is changed |
| `NO_BROWSER` | `1`: no sign-in page opens by itself |
| `LUNAFOLD_ACP` | `1` on a computer, as §2.2 |
| `CODEX_API_KEY`, `DEFAULT_AUTH_REQUEST` | only on a machine that has a key: the key and `{"methodId":"api-key"}`; the key alone signs nobody in. Never on a computer: `codex-acp` would store the key in the owner's own `auth.json` |

Never passed on: `APP_SERVER_LOGS` (it writes every prompt, answer and key into a file that others can read),
`INITIAL_AGENT_MODE`, `MODEL_PROVIDER` and a `CODEX_CONFIG` or `DEFAULT_AUTH_REQUEST` of the daemon's own environment.
The rest is inherited as §2.2 says for each kind of device, and `LUNAFOLD_ACP_AGENT_COMMAND` replaces the command here
too.

| Setting | Value | Why |
|---|---|---|
| `features.goals` | `false` | after `/goal` Codex starts turns by itself when the reply has ended, and again after a resume |
| `check_for_update_on_startup` | `false` | |
| `project_doc_fallback_filenames` | the names of the nearest `.codex/config.toml` of the project that has some, else those of the owner's `config.toml`; then `CLAUDE.md` | a folder without `AGENTS.md` gives Codex its `CLAUDE.md`; a list here replaces every other one |
| `projects.<folder>.trust_level`, for the session's folder and for the project's root (§8.9), each also by its real path | `"trusted"` | the gate of §8.9 came before, for every folder between the two. Codex decides for each folder with a `.codex/` by itself: without the root it leaves out the root's. In a folder that counts as untrusted it leaves out `AGENTS.md` too |
| `shell_environment_policy` | `{"inherit": "core", "ignore_default_excludes": false}`, only with a key | else every command that Codex runs gets the key |

### 8.3 Between the runner and Codex

`Spawn` returns a process whose stdin and stdout pass through the adapter, so the runner stays a client that knows no
agent. Every message goes on unchanged, but for these:

| When | What the adapter does |
|---|---|
| after `session/new` | `session/set_title` with `New session`, and the runner's answer waits for it. The name alone gives the session its file, so one that never got a prompt stays (D-579). It is on no screen |
| the first prompt of a new session that is none of `codex-acp`'s commands | sends `session/set_title` before it, with the first line of the prompt's own text, cut to 80 characters. A text that is for the agent alone (`annotations.audience` `["assistant"]`) is not it. Without a title `codex-acp` asks a model for one, on the owner's subscription |
| `session/resume` | looks for the session's file first and answers `-32002` without one: `codex-acp` can answer that all is well and fail at the prompt. An error that says `no rollout found for thread id` or `thread not found:` becomes `-32002` too (over ACP v1 Codex sends `-32603`). A session that stays on its device (§8.5) is refused with the reason |
| after a resume | `session/set_mode` with the mode that `codex-acp` reports: it can report `workspace-write` for a session that still never asks. `session/set_title` when this device has no name for the session, or only `New session`, since names do not move |
| a prompt whose first block is `/goal`, `/logout`, `/review`, `/review-branch` or `/review-commit` as `codex-acp` reads it: in any case, and with spaces (JavaScript's `\s`) before and after the `/` | Codex never gets it, and the adapter answers in one line. `/logout` would sign the device out, `/goal` would work on after the reply. A review would ignore the mode that the owner picked: `codex-acp` sends none with it, and Codex runs it without a question, in the sandbox of the prompt before. All of them are left out of `available_commands_update` |
| output of a running command (`_meta.terminal_output_delta`) | becomes the text content of its live `tool_call_update`: the end of the output so far, at most `liveOutputMaxBytes`, at most once per `ephemeralFlushIntervalMs`. A `terminal` in the content of a `tool_call` is taken out: nobody can look into it |
| `_meta.codex.error` that Codex retries | a live `notice` with its text |
| an error whose message is only `Internal error` | gets the reason from its data (`details`, else `message`): over ACP v1 every error of Codex's comes like that |
| a message chunk without `messageId` | gets an id of the adapter's; those that follow each other are one message and get the same |
| `session_info_update` without a title | is not passed on |
| `session/cancel` while a tool call of that reply, other than an edit, has no end | Codex answers at once and lets a command run on. The adapter keeps that answer back, ends the command at once and then Codex with all else that it started, and then answers the prompt `cancelled`: a queued prompt that comes right after it must find no agent that is ending. That prompt starts Codex again. A command that an earlier reply left running, such as a dev server, is no reason to end Codex |

`Signal` and `Kill` reach every process below the adapter: on macOS a command of Codex's is in a process group of its
own and outlives the others. The adapter starts in a session of its own, so that nothing below it can join a group of
the runner's. `Wait` returns when nothing is left of what `codex-acp` started, so that the last lines are in the file
and the session's lock (§8.4) is free. Codex itself gets `agentExitWaitMs` for that; a command or a server that it
leaves behind is ended.

### 8.4 Codex's own lock

A Codex that has a session open (a terminal, the app, an IDE, `codex-acp`) holds
`<CODEX_HOME>/thread-writer-locks/<session id>.lock`. While it opens one it also holds `.coordination.lock` in that
folder, as a shared lock. Lunafold takes `.coordination.lock` **for itself alone** (`flock`, on Windows `LockFileEx`),
for at most `agentLockWaitMs`: then no Codex is about to open a session. After that it tries the session's lock, once
and without waiting, and lets go of both. Codex does the same when it replaces a session's file itself. With a shared
first lock the try alone could make a Codex fail that opens the session at that moment.

- **Open** means that another process holds the session's lock; without a lock file of the session nobody has it open.
  An open session is registered with `attached {kind: tui, wrapped: false, pid: null}` (stream.md §7.5), so a plain
  `codex` needs no hook for it. A session that this adapter itself runs is not reported as open. The background server
  of a plain `codex` keeps a session for up to about a minute after its terminal closed.
- **`WhileClosed`** keeps `.coordination.lock` while it writes, and makes it when it is missing. A Codex that starts
  meanwhile waits for it (up to 30 s) and then reads the whole file. When a file is replaced under an open Codex, all
  that is typed there later is lost, so an open session is never written, one of this adapter's own either. When it is
  one of its own that is just ending, `WhileClosed` waits for that, at most `agentExitWaitMs`: it is no terminal.
- When `.coordination.lock` cannot be had in time, `WhileClosed` fails with `unavailable` and writes nothing, and the
  session is not reported as open: that report guards no file.
- **A Codex that takes no lock** (D-1105). A version below `codexMinVersion` locks nothing, and an editor can bring one
  along. So a session whose first line names such a version counts as open until its file was not written for
  `codexOldQuietMs`. An old Codex that goes on with a session that a newer one made cannot be told from a closed one.
- **No lease** (D-1097). Codex has no hook of Lunafold's, so nobody asks for a lease when a person types in it. A session
  that nobody holds goes up with the version it goes on from (`seen`, state.md §13.4), and two copies that both went on
  become two sessions (§13.9 there). While Codex has a session open its file is not replaced: the newer words are placed
  once it is closed, up to about a minute later for the background server of a terminal.
- The folder and the lock files that a machine's runner makes belong to the agent's user.

### 8.5 Sessions and their files

- **Its conversations need no Add on a computer** (D-1104). Where Codex is, those that people type with it go to the hub
  and come from there as Claude's do, on a Mac, on Linux and on a Windows PC. Nobody turns it on, and no sign-in,
  adapter or setup is needed for it.
- **Where Codex is.** A computer syncs Codex's sessions when a `codex` of at least `codexMinVersion` is on it, or, with
  no `codex` that a terminal finds, when `<CODEX_HOME>/thread-writer-locks` exists: then an app or an editor brought one
  that locks. An older `codex` locks nothing, so nothing here could tell whether a session is open: such a computer
  reads and writes none, and `lunafold status` says `Codex on this computer is too old, so its sessions stay here. Update
  Codex.` On a Windows PC nobody starts npm's `codex.cmd` (D-866): the `package.json` of its package says the version.
  It looks again every `agentScanMs`. No `<CODEX_HOME>` is ever made on a computer.
- **Whoever made it.** A session counts the same when a terminal made it, `codex exec`, the Codex app, an editor, or
  another program that runs Codex: `originator` and `source` leave nothing out. On the other computer `codex resume`
  lists it when the person typed it in a terminal, an app or an editor. Codex itself leaves out those of `codex exec`
  (`--include-non-interactive` shows them) and those that another ChatGPT account made, and `codex resume <id>` opens
  each one. `codex resume --last` takes the newest that Codex has listed on that computer before, so there the list
  comes first.
- **Archived is per computer.** `codex archive` moves the file out of `sessions/`. The session stays in the hub and on
  the other computers, nothing is written on the one that archived it, and `codex unarchive` takes up from there.
- A session is one file, `<CODEX_HOME>/sessions/<YYYY>/<MM>/<DD>/rollout-<YYYY-MM-DDTHH-MM-SS>-<id>.jsonl`, and `<id>`,
  a UUID, is the session id. Its first line (`session_meta`) holds the id, the cwd, the version, the program that made
  it (`originator`) and the model provider; a later `session_meta` counts for nothing. `archived_sessions/` and `*.zst`
  are not read.
- **A session has its file from the start**, because the adapter names it (§8.3). A first prompt that Codex never gets
  is not in it.
- **On a device that has the file its name stays.** On another one the name comes from the id, which holds its time
  (UUIDv7), in UTC; for an id of another version it is 1970-01-01T00-00-00. Codex finds a session by this name. A
  computer that once had the session and lost its file still looks for the old name: there the session cannot go on.
- **Nothing is written** for a session that was edited on the device, or whose only file there is one that Codex has
  compressed (`.jsonl.zst`; off by default in all three versions). The files of an edited session lean on each other,
  and Codex reads a plain file before a compressed one, so turns would be out of sight without a word.
- **These stay on their device**, are left out of `ListLocal`, and are refused at a resume with the reason: a helper's
  session (`parent_thread_id`, or a `source` that is `subagent` or `internal`); one that needs more than one file, which
  is an edited or forked one (`history_base` in the first line, or a second file `rollout-<time>-<id>_<other
  id>.jsonl`); and one that starts servers of its own (`selected_capability_roots`), which Codex does with no question.
  What the hub had of a session before the owner edited it stays there, and another device goes on from that point:
  that changes nothing on the computer where it was edited. `lunafold status` counts the edited and forked ones, only
  when there are some: `2 Codex sessions stay on this computer. They were edited or forked.` (`1 Codex session stays on
  this computer. It was edited or forked.`)
- **A file from another device** is put in place only when it is this session's and none of those above
  (`CheckTranscript`, D-583). `codex resume` in a terminal names no limits of its own: it goes on with the approval, the
  reviewer, the sandbox and the writable folders of the file. So a computer takes one that a machine wrote last only
  while Codex asks there: in its last `thread_settings_applied` and its last `turn_context` the approval is
  `on-request`, `untrusted` or `on-failure`, the reviewer is the user, the network is closed, and only the session's
  folder and the temporary folders are open for writing. Else nothing is written, and the answer is `invalid_state` with
  what helps: one message from the app, after which the session asks again. What another computer wrote is put in place
  as it is: that was the owner's own choice. A session that Lunafold runs gets its mode with each prompt, whatever the
  file says.
- Title: the last name in the last `agentNamesMaxBytes` of `<CODEX_HOME>/session_index.jsonl` (`{id, thread_name}`), but
  not `New session`, else the first prompt's first line; cut to 80 characters. What an editor's extension puts in front
  of the prompt does not count: the title is then the first line after the heading `## My request for Codex:`, as in
  Codex's own list.
- `TurnState`: `mid_turn` when the last `task_started` has no later `task_complete` or `turn_aborted` of the same
  `turn_id`, or without one, as older versions write, and the user's words came after it; all else is `idle`. A turn
  that a crash cut never gets an end, and counts no more once a later one has begun. Codex writes the words up to
  seconds after the turn began: a turn that was cut before that left nothing that a reply could go on with.
- `kind` of a registration: `tui` while another program has the session open, or when Codex's terminal made it
  (`originator` `codex-tui`, or `source` `cli`), else `acp`.
- `SessionMode`: from the last `turn_context` line, where no `approvals_reviewer` (older versions) means the user; ""
  for any other combination.

  | Mode | On screens | `approval_policy` | `approvals_reviewer` | `sandbox_policy.type` |
  |---|---|---|---|---|
  | `read-only` | Read-only | `on-request` | `user` | `read-only` |
  | `workspace-write` | Workspace access | `on-request` | `user` | `workspace-write` |
  | `agent` | Auto review | `on-request` | `auto_review` | `workspace-write` |
  | `agent-full-access` | Full access | `never` | `user` | `danger-full-access` |

  In `read-only` Codex reads freely, asks before each edit, and refuses a command that writes until it has asked. In
  `workspace-write` it edits and runs commands inside the folder and the temporary folders, and asks before it leaves
  them. A web page offers these two, `read-only` first. In `agent` a model answers instead of the owner, in
  `agent-full-access` nothing asks: never from a web page (modes.md §6).

### 8.6 Records → canonical events

Rules as §3.3. A line is `{timestamp, type, payload}`, an item is the payload of an `event_msg` with type
`item_completed`. The id of an item in the file is the id that `codex-acp` sends live.

| Line | `acp.update` (`data.update`) | Key |
|---|---|---|
| `UserMessage` | `user_message_chunk` per text and image part; an image that is not in the file is the text `[image]` | `msg:<id>:<n>` |
| `AgentMessage`, `Plan` | `agent_message_chunk` per text part (a `Plan` is a text, no list) | `msg:<id>:<n>` |
| `Reasoning` | `agent_thought_chunk` per part of its summary, else of its raw text | `msg:<id>:<n>` |
| `CommandExecution` | `tool_call`, `tool_call_update` with `aggregated_output` | `tool:<id>`, `tool:<id>:result` |
| `FileChange` | `tool_call` with a `diff` per file, for a changed file one per hunk; `tool_call_update` without content when it worked, else with the diffs and the text of the error, since viewers show it in place of the call's | the same |
| `McpToolCall`, `DynamicToolCall`, `WebSearch`, `ImageView`, `ImageGeneration`, `Extension` of the kinds `web.search` and `image_gen.generation`, `CollabAgentToolCall`, `SubAgentActivity` | `tool_call`, `tool_call_update` with the text and the images of its result; of a web search title, address and text of each hit | the same |
| `ContextCompaction` | `compaction_update` (the file holds no summary that can be read) | `compact:<id>` |
| `EnteredReviewMode`, `ExitedReviewMode` | `notice` `Review started`, `Review ended` | `sys:<id>` |
| `turn_aborted` with reason `interrupted` | `notice` `Interrupted` | `sys:<turn_id>:aborted` |
| `task_complete` with an `error` | `notice` with severity `error`: the first line of its message, and all of it as the description when there is more | `sys:<turn_id>:error` |
| `thread_rolled_back` (`num_turns`): the owner took turns back in the terminal | `notice` `The last <n> turns were taken back` (`The last turn was taken back`) | `sys:<the first 16 hex digits of the line's SHA-256>` |
| all else (`response_item`, `turn_context`, `token_count`, `compacted`, `world_state`, ...) | none | |

- **What has nothing to show** (a skill, a mention or a sound in a prompt) gives no event and is not counted in `<n>`.
  An id that no event key can hold (a space, more than 200 characters) counts as none.
- **Kinds and titles** are those that `codex-acp` sends live, so nothing changes on a screen when the file's event takes
  the place of the live one. What a record does not name is left out (`List files`, `Search in '<path>'`, `Web search`).
  At most 200 characters.

  | Record | `kind` | `title` |
  |---|---|---|
  | a command whose `parsed_cmd` is one action: `read`; `list_files`; `search` | `read`; `read`; `search` | `Read file '<path>'`; `List files in '<path>'`; `Search for '<query>' in <path>` |
  | any other command | `execute` | the command without its shell |
  | `McpToolCall`, `DynamicToolCall` | `execute` | `<server>: <tool>`; `<tool>` |
  | `FileChange` | `edit` | `Editing files` |
  | a web search | `search` | `Web search: <query>`, `Open page: <url>` or `Find in page for '<pattern>' in <url>` |
  | `ImageView`, `ImageGeneration` | `read`; `other` | `View Image <path>`; `Image generation` |
  | `SubAgentActivity`, `CollabAgentToolCall` | `other` | `Start`, `Interact with`, `Interrupt` or `Complete subagent <name>`; `<tool>` as `codex-acp` writes it (`spawnAgent`, in the file `spawn_agent`) |

- `rawInput` of a command is `{command, cwd}`, the command without its shell and the folder as a path; of an MCP call
  `{server, tool, arguments}`, of a `DynamicToolCall` `{arguments}`, of a `CollabAgentToolCall` `{prompt}`. The others
  have none: their title says it all. `locations` are the file that a command reads and the files of a `FileChange`; a
  relative path is below the command's folder. Status `failed` and `declined` → `failed`.
- The mode of a `turn_context` gives no event: the runner records the modes it sets (stream.md §8.4).
- **Older sessions** (`history_mode` `legacy` or none) hold events instead of items: `user_message`, `agent_message`,
  `agent_reasoning`, `agent_reasoning_raw_content` (shown when there is no `agent_reasoning`), `patch_apply_end`,
  `mcp_tool_call_end`, `web_search_end`, `image_generation_end`, `sub_agent_activity`, `context_compacted`,
  `entered_review_mode` and `exited_review_mode`; a `Plan` is an item there too. They give the same events.
  - A command is only in the model's own calls (`function_call`, `local_shell_call`, `custom_tool_call`). Such a call is
    shown once its output is there, unless an event with its `call_id` came before; one that is no command is shown like
    a `DynamicToolCall`. Of the output only what the tool printed is shown, without the lines that Codex puts in front
    for the model (`Wall time`, `Exit code` and others, up to `Output:`). An exit code other than 0 and `aborted by
    user` are `failed`.
  - The id of a message or of reasoning is that of the model's own line beside it: right before a `user_message`, right
    after an `agent_message` or an `agent_reasoning`, so these two wait until a line of another kind is there: a text in
    several parts has a line for each. The id of a call is its `call_id`. Where there is none, the first 16 hex digits
    of the line's SHA-256.

### 8.7 The end of a cut reply

Codex writes a message to its file when it is complete. A message that a Stop, a move or a crash cut is in no file, and
neither is an answer that `codex-acp` gives by itself (`/status`, `/skills`, `/mcp`) or the adapter's own line of §8.3.
So the adapter keeps the text of the last message that it sent live.

- `CutReply` returns it as long as the file does not hold that message; while the reply still runs it is the text so
  far. Of a reply that ended with an error only the message that Codex was writing counts: texts of `codex-acp` about
  the error are left out.
- The file can be a moment behind, and a message that is kept although its line still comes would be on the screen
  twice. So after a reply that ended well only a message without an id of Codex's counts, since Codex writes every other
  one. After one that was cut or failed the file is read once it holds the end of the turn (`turn_aborted`,
  `task_complete`) or Codex has ended, at most `agentExitWaitMs` later.
- It is forgotten at the next prompt. It lives in memory: when the daemon dies too, or the device vanishes, the text is
  lost, and the next prompt says only that the reply was interrupted.

### 8.8 Sign-in

- **While Lunafold's own sessions are off** (config.md §3) nobody asks for it: conversations need no sign-in. `AuthStatus`
  answers with `not_supported` and runs no program, so `hello` and `device.status` leave Codex out of `agentAuth`.
- `codex login status`, with the environment of §8.2: exit 0 is signed in, any other is not, unless a machine has a key
  for Codex. It says that a sign-in is stored, not that it works. Its text can show a part of a key: it is never kept or
  logged. `kind` (`subscription`, `api_key`) and `method` (`chatgpt`, `api_key`) come from `auth_mode` in
  `<CODEX_HOME>/auth.json`. A word there that Lunafold does not know is `other` without a method: on a machine a command
  of the agent's can write that file.
- ACP error `-32000` at a start or a prompt is a sign-in that was refused (§3.6).
- `auth.json` never leaves its device. The key and the tokens in it are this device's own secrets (state.md §15.1).
  Codex renews them, so the adapter reads the file again when it has changed.
- **What a command can still read.** Codex's sandbox limits writing and the network, not reading. So in every mode a
  command, and a server of the project's, can read `auth.json` with no question. A command outside of the sandbox and a
  server can also read the key in the environment of the program that started them, although their own does not have it
  (§8.2). In a session's file the exact values are replaced, but not one that was turned into another form, such as
  base64: that goes where the session goes.

### 8.9 Folder trust

The gate, the digests and the limits of §3.9, with this list for Codex. It is read in the session's folder and in every
folder above it up to the project's root: the nearest one with a root marker, which is `.git`, or what
`project_root_markers` in the owner's `config.toml` or in `/etc/codex/config.toml` names. A `.git` folder without a
`HEAD` is none. Without a root only the session's folder counts. Where the session's folder is a link, the folders above
its real path count too.

- `.codex/config.toml`: each entry of `mcp_servers` (`mcp`, by its name), but for one that only says `enabled = false`;
  each tool of a server with `approval_mode = "approve"` (`approvals`, `<server>/<tool>`), which is no part of the
  server's digest: Codex writes that line there when the owner answers "always", and the runner learns it as a rule
  (§3.9). Every other top-level key is one item of group `approvals`, named by the key, so that a key of a later version
  is never missed. Left out are the keys that Codex ignores in a project's file: `openai_base_url`, `chatgpt_base_url`,
  `apps_mcp_product_sku`, `responses_api_metadata`, `model_provider`, `model_providers`, `notify`, `profile`,
  `profiles`, `experimental_realtime_webrtc_call_base_url`, `experimental_realtime_ws_base_url`, `otel`. And those that
  can neither run nor allow anything: `model`, `review_model`, `model_reasoning_effort`, `plan_mode_reasoning_effort`,
  `model_reasoning_summary`, `model_verbosity`, `model_context_window`, `model_auto_compact_token_limit`,
  `model_auto_compact_token_limit_scope`, `personality`, `service_tier`, `hide_agent_reasoning`,
  `show_raw_agent_reasoning`, `file_opener`, `project_doc_max_bytes`, `tool_output_token_limit`,
  `background_terminal_max_timeout`, `tui`, `check_for_update_on_startup`, and `project_doc_fallback_filenames` as long
  as it names only `.md` files of the folder: what it names goes into the prompt and into the session's file, and it
  could name `.env`;
- each `*.rules` file below `.codex/rules/` that is not empty (`approvals`, by its path): a rule can let a command run
  outside the sandbox with no question;
- a skill of `.agents/skills/` or `.codex/skills/` whose `agents/openai.yaml` names `dependencies` (`skills`, by its
  folder): those are servers. Skills are looked for as Codex does it: links followed, each real folder once, hidden
  folders and hidden links left out, the nearest first. Codex stops after 2,000 folders, the list after
  `trustTreeMaxEntries`.

Not listed: `AGENTS.md` and plain skills (text), subagents (they run with the session's mode and servers), and hooks, in
`hooks.json` or under `hooks`: Codex runs no hook of a project before the owner has reviewed that very text in Codex.
But under `hooks` a key that is no event, such as `state`, which holds those reviews, is an item (`hooks`). A `.codex`
that is `CODEX_HOME` and the skills of the home folder are the owner's own and not listed either.

A `config.toml` that cannot be read as TOML, is no regular file, is larger than `trustFileMaxBytes`, has an empty key,
or could make the parser take more than `trustParseMaxBytes` of memory is one item of group `mcp`, named by the file. A
rule or a skill's file of that kind is one item under its own name. The digest covers the whole file. A name with other
characters than letters, digits and `_ . @ / -` stands in quotes in the list, with its odd characters spelled out.

Two things start nothing, and no yes helps (D-584): files of one list that are more than `codexTrustMaxBytes` together,
and a link whose way leads through `/proc` or `/dev/fd`. `/proc/self/cwd` is another folder for each program, so what
the device reads there is not what Codex would read.

`agentTrusted`: on a computer, what the owner's `config.toml` says in `[projects."<folder>"] trust_level`. For each
folder of the list the first entry among the folder itself, the project's root and a worktree's main checkout counts, as
in Codex, and every one must be `"trusted"`. On a machine it is always false: none of the owner's settings arrive there,
and a command of an agent can write that file. Lunafold never writes it.

### 8.10 On a machine: Codex needs its sandbox

Without its sandbox Codex on Linux does not ask reliably: a command fails, and the model decides whether it asks, gives
up, or says that the work is done. So:

- **The probe** is `codex sandbox -P :read-only -- /bin/true`, as the agent's user with the machine's `CODEX_HOME` and
  nothing of the runner's environment, for at most `agentSandboxCheckMs`: exit 0 is `ok`. `-P` stands above every
  settings file: with `default_permissions` set to full access Codex would run the command without a sandbox and say
  yes. The probe runs at every start of the runner and after an install. Where it fails, no web page can start a Codex
  session there.
- **What the container needs**, and no capability: Docker's own seccomp filter plus five calls, each no wider than Codex
  needs it: `clone` with a new user namespace, `unshare` of exactly one, `umount2` with `MNT_DETACH`, `mount` and
  `pivot_root`. Where Docker uses AppArmor (Ubuntu, Debian) also a profile: Docker's own with `mount` and `pivot_root`.
  Both files are in `deploy/`, each rule with its reason. They hold for the whole container, so its other programs may
  do the same (D-585).
- **`/etc/codex/`** belongs to root. `config.toml`: no plugins (else Codex loads a list of them from the network at its
  first start). `requirements.toml`, which no other settings file can change: no updates, and on a machine with a key
  `cli_auth_credentials_store = "ephemeral"`, so that the key is in no file; the runner writes that line. It holds no
  `deny_read`: one such rule stops every session where the sandbox cannot start.

### 8.11 The fake Codex

`fake-acp-agent` plays Codex when it runs under the name `codex` or finds `CODEX_PATH` in its environment. It has the
`fake:` commands of §6 and `fake:run`, `fake:leave`, `fake:think`, `fake:retry` and `fake:fail`, writes the files of
§8.5, takes the locks of §8.4 and offers the modes above. It does what hurts, as Codex does: no file before a name or a
prompt, nothing of a message that was cut, a `session/resume` that says OK without a file, a command that runs on after
`session/cancel`, a "No" that ends the reply, a review that asks nobody. As `codex` it answers `--version`, `login
status` and `sandbox [-P <profile>] -- <command>`. What a test can set is in `<CODEX_HOME>/fake.json`: `Version`, `Mode`
(of a new session), `Legacy` (the older form of a file) and `NoSandbox`. It is a file because a machine passes only its
own list of variables on to an agent.

**A typed Codex.** `fake-acp-agent codex-typed --home <CODEX_HOME> --cwd <folder> [--resume <id>]` plays a person's own
Codex in a terminal: no ACP, no hook, no hub. It takes the session's lock like Codex and keeps it until it closes. It
reads one command a line from its input and answers each with one JSON line, `{"ok": true, "sessionId", "file",
"known"}`, or `{"ok": false, "error"}`. `known` has every text of the conversation, the person's and the agent's, in
order, as Codex would give it to the model. The first such line comes before any command, once the session is open.
`Version` and `Legacy` of `fake.json` count for it too.

| Line | What it does |
|---|---|
| `say <text>` | one whole turn: the person's `<text>`, and the reply `heard <text>` |
| `leave open` | a turn that began and does not end: the person's words are in the file, the reply is not |
| `close` | the lock goes, and the program ends with 0; the end of the input does the same |
| `close <ms>` | answers at once and keeps the session's lock for that long, as the background server of a real Codex does (§8.4); then as `close` |

Killed, it leaves what a killed Codex leaves: the file as it is, and a lock file that nobody holds. `--resume` of a
session without a file answers `{"ok": false}` and ends with 1.
