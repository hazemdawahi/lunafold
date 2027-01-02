# Configuration, local control socket, Worker config, and the defaults table

Protocol v1. Owner: contracts phase. Implemented by: A3 (laptop config, control socket, Keychain), A1/A2 (read their
values), B1 (Worker config, settings), C1 (machine env), C2 (writes everything at setup). Every timer, threshold, cap and
limit used anywhere in Lunafold is defined in **§9 Defaults** and nowhere else; other files refer to these names.

## 1. Laptop config file `~/.lunafold/config.json`

- Directory `~/.lunafold/` mode 0700; file mode 0600; UTF-8 JSON; written atomically (temp file + rename) by `npx lunafold
  init` (C2) and by `lunafold` CLI subcommands (A3). Readers ignore unknown fields; a writer that rewrites the file keeps
  the unknown fields it read (a newer version may have written them).
- Holds **no secrets**. The device token lives in the macOS Keychain on a Mac, in `secrets/device-token` on a Linux
  computer and in Credential Manager on a Windows PC (§2).
- On Windows `~` is `%USERPROFILE%`. File modes say nothing there: `~/.lunafold/` and its `run/`, `state/` and `logs/`
  have an access list of their own that names the user and the system only, and what they hold inherits it (D-427).

| Field | Type | Req | Allowed values / format | Notes |
|---|---|---|---|---|
| `version` | integer | yes | `1` | File format version. |
| `routerUrl` | string | yes | `https://<host>` (no trailing `/`) | The router origin (workers.dev or custom domain). |
| `deploymentId` | string | yes | `dep_<ulid>` | From `POST /v1/bootstrap`. |
| `deviceId` | string | yes | `dev_<ulid>` | This laptop's device id. |
| `deviceName` | string | yes | 1–32 chars `[A-Za-z0-9 _-]` | Used in conflict-copy names. |
| `spaces` | array of LocalSpace | yes | 1+ entries (v1 creates one) | |
| `spaces[].spaceId` | string | yes | `spc_<ulid>` | |
| `spaces[].path` | string | yes | absolute path, as typed by the user (not resolved) | The device also records `realpath` at runtime. On Linux the daemon does not sync a folder whose real path is on a Windows drive (`9p`, `drvfs`), a network or FUSE file system, a virtual machine's shared folder, FAT, exFAT or NTFS; its log and `lunafold doctor` (`space_fs`) say why (D-190). On Windows, where the path starts with a drive letter (`C:\Users\sam\dev`), the same goes for a network drive, a folder in WSL, FAT, exFAT, a cloud sync program's folder, a whole drive and the user's profile folder or one above it (D-426). It checks at its start and when this file changes; a folder that does not exist then is checked at the next start. |
| `spaces[].name` | string | yes | 1–64 chars | Display name; equals the router's `Space.name`. |
| `spaces[].neverSyncOverrides` | array of string | no | ≤ 100 gitignore patterns | Paths on the never-synced list (state.md §10.3) this laptop uploads anyway, as puts with `neverSyncOverride: true`. Changed only by `lunafold spaces allow-secret <space> <pattern>`, which lists the matching files and asks for the owner's yes (trust.md §5.1; SEC-7). Never a router setting. |
| `agents` | object | yes | keys: agent kinds (`claude`) | |
| `agents.claude.enabled` | boolean | yes | | |
| `agents.claude.executable` | string \| null | no | absolute path | Override for the `claude` CLI; default: first `claude` on `PATH`; on Windows the program that agent-profiles.md §2.2 finds, never a `.cmd` (D-866). Exported to the ACP adapter as `CLAUDE_CODE_EXECUTABLE`. |
| `agents.claude.configDir` | string \| null | no | absolute path | Mirrors `CLAUDE_CONFIG_DIR` if the user sets it; default `~/.claude`. |
| `agents.claude.acpAdapter` | string | yes | `@agentclientprotocol/claude-agent-acp@0.118.1` | Exact pinned npm spec (see agents.md §2). |
| `plan` | string | yes | `free` \| `paid` | Cloudflare Workers plan; selects plan caps (§9). |
| `logLevel` | string | no | `debug` \| `info` \| `warn` \| `error`; default `info` | |
| `hooks.installed` | boolean | no | | Set by `lunafold hooks install`. |
| `remoteSessionModes` | array of string | no | agent mode ids; default `DEFAULT_REMOTE_SESSION_MODES` = `["default", "acceptEdits", "plan"]` | Modes this laptop takes for sessions created or switched from the web (`session.create`, `session.set_mode`); other modes are refused with `mode_not_allowed` (modes.md §6, SEC-6). `DEFAULT_SESSION_MODE` (`default`) is always taken; a mode of `NEVER_REMOTE_SESSION_MODES` (`auto`, `bypassPermissions`, `dontAsk`) is left out, with no warning (D-342). `auto` and `bypassPermissions` need the owner's yes (auth.md §4.5): with this field absent the laptop then takes both, with a list of its own only the ones the list names, so a list without them, an empty one too, keeps them off this laptop (D-374). The daemon reads the list again at every `session.create`, `session.set_mode`, grant and prompt: one that is written while it runs counts from the next of these on and ends the picks it no longer names (modes.md §6.1). A machine takes `DEFAULT_REMOTE_SESSION_MODES`, and both with the yes. Changed only on the laptop. |
| `overrides` | object | no | keys = defaults names from §9 marked "laptop-overridable" | Local overrides; unknown keys ignored with a warning. |
| `npmTools` | boolean | no | default `true` | `false`: this laptop installs no npm tool of the owner's other laptops (agents.md §5.1). It is read again before each look, so a change needs no restart. |
| `getReady` | boolean | no | default `true` | `false`: this laptop installs neither Homebrew's tools nor projects' tools and packages (environment.md §11). It is read every `computerLookMs`, and a change to `false` ends what runs. `lunafold back --off` writes it, and `lunafold back --on` takes it away. |
| `runJobs` | boolean | no | default `true`; on a computer that a company manages, or that another person administers, `false` | `false`: this computer takes no command from the owner's other computers (jobs.md §13). It is read again at each start, before each step of one that waits and right before its command, so a change needs no restart; a file that cannot be read counts as `false`. `lunafold jobs on`, after the owner's yes (trust.md §5.1), and `lunafold jobs off` write it, and only here: the hub can neither read nor change it. |

Other files in `~/.lunafold/` (all 0600 unless noted):

| Path | Owner | Content |
|---|---|---|
| `run/daemon.sock` (dir `run/` 0700) | A3 | Control socket (§3). |
| `run/daemon.lock` | A3 | Empty. `lunafold daemon` holds an exclusive `flock` on it for its whole life, taken before it touches the socket or the state; a second daemon that finds it taken exits with status 3 (§7, D-187). On Windows the lock is `LockFileEx`, waited for at most `daemonLockRetryMs` (D-427). |
| `run/supervisor.lock` | A3 | Windows: the same lock, held by the one supervisor that runs (`lunafold daemon --supervise`, D-427); a second one exits with status 3. |
| `run/supervisor.stop` | A3, C2 | Windows: empty, and there only while the supervisor is told to end: by `lunafold daemon stop`, or by an uninstall whose program is gone. A supervisor that waits to start its daemon again looks for it every `supervisorRestartMinMs` and ends. The next one deletes a mark that was left (D-869). |
| `run/supervisor.icon` | A3 | Windows: empty, and there only while `lunafold tray` has asked for the icon that somebody quit (§7): the daemon writes it, and the supervisor looks for it every `supervisorRestartMinMs`, but only after its icon was quit. |
| `secrets/device-token` (dir `secrets/` 0700) | A3 | Linux: the device token (§2, D-189). |
| `secrets/data/<machine's deviceId>/` (0700) | A3 | The data pipe to that machine: its key, host key and ssh config (data.md §6.2). |
| `data/` (0700) | A1 | Big files that are not in place: kept copies, versions on their way, the trash (data.md §5.1). |
| `logs/daemon.out.log` | A3 | Output of a daemon that `lunafold daemon start` started itself (§7); on Windows, of what the supervisor started. |
| `state/` (0700) | A1/A2 | Local sync databases (index mirror, upload queues, tailer checkpoints). Format private to A1/A2. |
| `state/keep-sessions.json` | A2 | That Lunafold told the agent to keep old conversations, and the number that stood there before (agents.md §4.7). |
| `state/back.json` | A3 | How far this laptop is with getting everything back: `new`, `coming` or `done` (state.md §13.8). A laptop that had a state before this file came is `done`. |
| `state/tools.json` | A3 | The npm tools that were on this laptop, so that one its owner removes does not come back, and the tries of those that are not here yet (agents.md §5.1). |
| `state/ready.json` | A3 | On a laptop that joined: its projects, their databases and Homebrew's tools, how far each is, the tries, which kinds of database the owner had here before, and his yes or no to what waited, by its digest (environment.md §11). Without this file nothing is installed or started. |
| `keep-here.json` | A1 | The folders that are kept on one computer (keep-here.md §3). `lunafold uninstall` keeps it, unless with `--purge`. A machine has it in its state folder. Losing it loses the former places of these folders; the marks in the folders hold. |
| `state/installed.json` | A3 | The proofs of installs on this laptop, with the size and time of what was read, so that only a change is read again, and the databases of its projects that ran in Docker (environment.md §11.1, §11.2). Losing it costs one more look, and the notes of databases that do not run any more. |
| `state/project/` (0700), `logs/project/` (0700) | A3 | Records, locks and logs of the projects that this laptop got ready (environment.md §3.1, §11.4). |
| `ready/<random>/<project>` (0700) | A3 | The copy of a project that an install works in, deleted after it (environment.md §11.3). The folder is emptied at each start. |
| `tools/<name>/<version>/`, `tools/path/<project>/<tool>` | A3 | Node, Python, Go, uv and the managers for those projects, and the links that a `PATH` names (environment.md §11.4). |
| `state/asked/<jobId>.json` (dir 0700) | A3 | A start of this computer that can wait on its server for the owner's yes to `.env` values (trust.md §12): `{ "v": 1, "jobId", "deviceId", "project": ValuesProject, "name", "agent"?, "at" }`, never the command. The program that signs the start writes it before it sends it. It goes when the start waits no more, and after a no. |
| `state/icon` | A3 | Empty: the program that shows Lunafold's icon holds an exclusive lock on it, so that others name the icon only where it is (trust.md §12). |
| `state/starts/<jobId>.json` (dir 0700) | A3 | A start on this computer that waits, that began or that ended without a command (jobs.md §13.3), for `jobKeepDays`. Its command goes once it began. |
| `state/sending/<jobId>.json` (dir 0700) | A3 | A start that this computer still sends (jobs.md §14.7), for the other programs of Lunafold here: `{ "v": 1, "jobId", "deviceId", "machine", "name", "spaceId", "since" }`, with the short name and never the command. The program that sends it holds a lock on the file (`flock`, on Windows `LockFileEx`) and removes the file at the end. One that nobody holds, older than `daemonLockRetryMs`, is of a program that was killed: whoever reads it removes it. |
| `state/unanswered/<jobId>.json` (dir 0700) | A3 | A start that this computer sent, for as long as nobody knows what became of it (jobs.md §14.5): `{ "v": 1, "jobId", "deviceId", "machine", "name", "since", "until" }`, with the short name and never the command. It is written right before the first `PUT`. The program that sent it removes it at the target's word, and any program of Lunafold here once the router's list has the job, once the target said that it never got it, and after `jobKeepDays`. |
| `state/agent-tools.json` | A3 | In which agents Lunafold wrote its tools (jobs.md §14), so that an entry that the person deleted does not come back: `{ "entries": [ { "agent", "file", "made"?, "deleted"? } ] }`. |
| `kept/<agent>/` (0700) | A2 | The files of the setup that another laptop's version replaced or removed here, for `setupKeptDays`: a folder for each time, and an index (state.md §13.7). Never synced. |
| `kept/files/<UTC time>/<path>` (0700) | A1 | What was here before a change that could not be compared with it, before git's index replaced or deleted a file with a key's name (state.md §12), and before `lunafold restore`: until the person saw the line about it, and then for `setupKeptDays` (state.md §18.5, §18.9). On a server `/data/state/kept/files/`. Never synced. No uninstall takes it, also not `--purge` (§7). |
| `tooling/devices/<deviceId>.json` | A2 | The tool lists of the owner's other laptops (state.md §13.7). |
| `state/power.json` | A3 | The servers this laptop may stop and start with a provider's own tool: ids, the tool's path, the name of its sign-in; never a credential (power.md §5.2). |
| `state/power-orders.json` | A3 | The orders for servers that this laptop got in the last `powerOrderKeptMs` (0600): each id, when it came and its answer; never a key (power.md §10.2). |
| `state/owner.json` | A3 | The owner's passkeys (public keys) that this device trusts, and his yes to Auto mode and Bypass permissions (auth.md §4.5). A machine keeps it as `/data/state/owner.json`. Read again at every `welcome`. |
| `state/values.json` | A3 | What this computer last sent or saw of environment files: places, versions, hashes and the public keys that it sealed for, never a value, and the projects that were ever sent (values.md §4.4). The daemon and `lunafold values send` write it, one at a time. Losing it only makes the computer look again. |
| `state/values.lock` | A3 | Empty: a process holds an exclusive `flock` on it while it reads environment files and changes `state/values.json` (values.md §4.5). |
| `seal-keys.json` | A3 | From before the lists of machines: nothing reads or writes it any more (values.md §12.1). |
| `state/values/key` | C2, A3 | The private half of this computer's seal key (values.md §10.1), in a folder 0700. `lunafold join-check` writes it at a join, the daemon at its first start without one. It never leaves the computer. Losing it makes a new key: the values of other computers come again only after a new yes. |
| `state/values-here.json` | A3 | What came from the owner's other computers: places, versions, the names whose value here is another one, and the owner's word that a managed or shared computer may have them (values.md §10.4, §10.5). Never a value. |
| `state/copies/` (0700) | A3 | Own copies (copies.md): `<copyId>.json` for each copy, with what an operation was about to change (copies.md §11); `<copyId>.log`, the output of its newest check; the scripts the owner approved; the hook that holds a branch (copies.md §8), in `hooks/`; lock files. Format private to `app/internal/copies/`. Losing it loses no work: each copy stays a git worktree on its branch, whose lock names the copy. |
| `logs/daemon.log` | A3 | JSON lines, rotated at `logMaxBytes`, `logFilesKept` files kept. Every part of the daemon logs here under its `component` (`router`, `leases`, `events`, `engine`, `claude`, `control`, `power`), since D-324 also the file sync (`sync`, with the space's `namespace`) and the agent state sync (`agentstate`). No file path at `info` or above (machine.md §1.8). |
| `bin/lunafold` (0755) | C2 | The laptop binary from GitHub Releases (architecture.md §4.2); dev mode builds it from the repo. On Windows `bin\lunafold.exe`, and `bin\lunafoldw.exe`, the same program without a console, which starts it at sign-in (§7, D-427). |
| `agents/claude-agent-acp/<claudeAgentAcpVersion>/` (0755) | C2 | Claude's ACP adapter, which the daemon starts; setup installs it from the pinned lockfile (agents.md §2.1). |
| `tools/wrangler/<wranglerVersion>/` (0755) | C2 | Cloudflare's tool, which only setup starts (§7, "Cloudflare's tool"). |
| `agents/<name>.json` | owner | An agent the owner added himself (agent-profiles.md §8). The daemon looks for it every `agentScanMs`. Never synced; an uninstall without `--purge` keeps it. |
| `agents/codex-acp/<codexAcpVersion>/` (0755) | C2 | Codex's ACP adapter, in the same way (agents.md §8.1). Setup does not install it yet. |
| `setup-state.json` | C2 | Non-secret progress of `npx lunafold init` and `npx lunafold join` for idempotent re-runs (setup.md not needed: fields are private to C2). |
| `jobs/` (0700), `runs/` (0700) | A3 | A folder for each command that Lunafold keeps; a file for each agent process (jobs.md §2). `jobs/` comes with the first job; no session of Lunafold's keeps its commands yet, so there is no `runs/`. |
| `machine-setup.sh` | owner | Optional script run on the cloud machine at every start, so it must be safe to run again (agents.md §5, machine.md §1.5). |
| `machine.env` | C2 | Own-machine mode only, on the remote host, mode 0600 (machine.md §6). Never on the laptop. |

## 2. Keychain items (macOS, laptop)

Generic passwords, service `lunafold`, read and written by A3 through zalando/go-keyring, which runs
`/usr/bin/security`. macOS trusts the application that created an item, here `/usr/bin/security`, so **any process
of the user can read these items without a prompt** (SEC-4; verified in go-keyring v0.2.9 and `man security`). The
laptop's same-user boundary is not a security boundary (any such process can also drive the control socket, §3).
Therefore the Keychain holds only the laptop's device token and the keys that its owner gave an added agent: admin
tokens live only in memory (auth.md §4) and Fly tokens are never stored on the laptop (machine.md §3). C2 never touches the Keychain itself: it runs
`lunafold keychain set device-token` with the secret on stdin (never as an argument). That command also deletes
`state/owner.json`, on Linux too: a token that was set by hand makes the laptop trust the owner's passkeys afresh
(auth.md §4.5, D-372). The daemon's own token rotation does not. Restricting the item to the
code-signed `lunafold` binary (Security framework trusted-application list) is an open question: it needs a stable code
signature (DECISIONS.md open questions).

| Account | Content | Written by | Read by |
|---|---|---|---|
| `device-token` | this laptop's device token `lfd_…` | C2 (bootstrap, through `lunafold keychain set`), A3 (rotation) | A3 daemon and CLI |
| `agent-key-<kind>-<ENV>` | a key that the owner gave the agent `<kind>`, whose profile takes it in the variable `<ENV>` (agent-profiles.md §2.1), such as `agent-key-gemini-GEMINI_API_KEY` | A3 (`lunafold agent key` and `agent login`, on the owner's terminal) | A3: the daemon gives it to that agent alone, at its start. `lunafold agent logout <kind>` deletes it |

A server keeps such keys as files of the same names in `/data/keys` (machine.md §1.2), which only root reads.

**Linux (D-189).** A Linux computer (a Windows PC through WSL 2 too) keeps the device token in the file
`~/.lunafold/secrets/device-token`, mode 0600 in a folder of mode 0700, never in a keyring: no prompt, no D-Bus session
bus started (the system keyring comes later). `lunafold keychain set device-token` writes it the same way, atomically,
and says where. Every reader refuses the file unless it and its folder are the user's own, are not links and open for
no one else (as ssh treats its keys); the refusal says to treat the token as leaked. Where only the rights are wrong `npx lunafold` puts them right
and goes on. It says that a `chmod` does not undo a copy: whoever does not trust the other users removes the computer on another one
(`lunafold remove`) and types `npx lunafold` once more. A link or another user's file it leaves alone. The file is what the machine keeps
(`/data/state/device-token`) and what Claude Code keeps for its own login on Linux; it adds two exposures over the
Keychain, backups and an unencrypted disk, and in WSL 2 every Windows program of the owner can read it through
`\\wsl.localhost`.

**Windows (D-427).** A Windows PC keeps the device token in Windows Credential Manager, as the generic credential
`lunafold:device-token` of this user on this PC, through go-keyring; never in a file. It is open to all of his programs,
as with the Keychain. Who signs in to the PC over SSH has no credentials there: a `lunafold` command says so.

## 3. Local daemon control socket

- Transport: HTTP/1.1 over the Unix socket `~/.lunafold/run/daemon.sock` (0600, dir 0700). The daemon checks the peer uid
  (`getpeereid`/`SO_PEERCRED`) equals its own uid, else closes the connection. No other auth. On Windows it is a Unix
  socket too, in a folder that only the user and the system may open, and the daemon checks that the process at the
  other end runs as its own user (D-427).
- JSON bodies (`Content-Type: application/json`, at most `controlBodyMaxBytes`, else `413 too_large`), errors use the
  router error body (files-api.md §3) with codes from the same catalog. Paths start with `/v1`. Readers ignore unknown
  fields.
- Callers: the CLI (`lunafold …`), `lunafold hook <Event>` (Claude Code hooks), the PTY wrapper (`lunafold claude`), the
  tray. All are the same binary.

| Method and path | Caller | Request | Response | Semantics |
|---|---|---|---|---|
| `GET /v1/status` | CLI, tray | — | `DaemonStatus` (below) | Snapshot. |
| `GET /v1/events` | tray, CLI `status --watch` | — | `text/event-stream`; events `status` (data = DaemonStatus) | Pushed on change, at most every `deviceStatusMinIntervalMs`. |
| `PUT /v1/mode` | CLI | `{ "mode": "auto"\|"laptop"\|"cloud" }` | `ModeResponse` `{ "mode", "changedAt" }` (the router's answer, files-api.md §14) | Forwards `PUT /v1/mode` to the router with the device token. It moves no session (modes.md §1); `lunafold mode` says so in one line. |
| `GET /v1/back` | CLI `lunafold back`, `lunafold status` | — | `{ "restore": RestoreReport\|null, "facts"?, "tools"?: string, "values"?: [string], "notes"?: [{ "text", "fix"?, "how"?, "extra"? }], "told"?: [like `notes`], "terminal"?: Terminal, "terminals"?: [Terminal], "now"?: [{ "what", "since": ms }] }` | What is back on a laptop that joined (state.md §13.8): the report of stream.md §7.6, the facts that `lunafold back` draws from (`app/internal/runtime/restore`, private to the binary), and one line on the npm tools that are not here. `restore` is null, without `facts`, when everything was back before this daemon started, and on a laptop that did not join; then `values` has the lines of values.md §10.6 where there are any. `notes` are the lines of environment.md §11.6 and `told` its quiet lines; `how` are the words before `fix`, where they are not the usual ones. `terminal` = `{ "project", "tool", "line", "dir" }` the line for a terminal, `terminals` those of all projects, and `now` what installs; all of them also then. It answers within `restoreAskWaitMs` and a moment, also with the router away. |
| `GET /v1/back/look` | CLI `lunafold back --look` | — | `{ "items": [{ "id", "project", "why", "command"?, "yours"?: bool, "scripts"?: [{ "name", "line" }], "hosts"?: [string], "files"?: [string], "more"?: int }] }` | What waits for the owner's Enter or failed, one item for each project or tool (environment.md §11.6). `id` is the digest of all that the item shows and of the bytes that would run. `yours`: a yes runs nothing here, the command is for his own terminal. `hosts`: where packages come from beside the usual registries. |
| `POST /v1/back/look` | CLI `lunafold back --look` | `{ "id", "not"?: bool }` | `{ "ok": true }` | His yes to that item: it runs now. With `not` his no: it is not said again until something of it changes. `409 conflict` when something of it changed since, and nothing runs. |
| `POST /v1/values/bring` | CLI `lunafold values bring` | — | `{ "files": [ValuesFileRef] }`, those that were written | Takes the environment values that wait for this laptop now (values.md §10.5), after it took them into the list that stays out of chats. An older daemon answers `404 not_found`, and the command takes them itself. |
| `GET /v1/sessions` | CLI | — | `{ "sessions": [SessionSummary] }` (stream.md §7.1) | Router view merged with local attachment info. |
| `POST /v1/hooks/{Event}` | `lunafold hook <Event>` | the raw hook input JSON Claude Code wrote to the hook's stdin | `HookReply` (below) | `Event` is the Claude hook event name (agents.md §4). |
| `POST /v1/wrapper` | `lunafold claude` | `WrapperHello` (below) | `{ "wrapperId": "wrp_<ulid>" }` | Registers a PTY wrapper. With a `sessionId` (`--resume`), the daemon first asks the router for the lease (`lease.request {local_resume}`): `409 lease_held` (and `409 mode_forbids` from an older router) come back as the error body (the wrapper then offers "Switch to laptop", agents.md §4.5); `404 session_not_found` registers the wrapper anyway (a session the router does not know yet). With `stopped` (a wrapper registering again) it asks no lease. |
| `GET /v1/wrapper/{wrapperId}/events` | wrapper | — | `text/event-stream` of WrapperEvent (below) | Long-lived; the wrapper reconnects on EOF. |
| `POST /v1/wrapper/{wrapperId}/state` | wrapper | `{ "sessionId": string\|null, "childPid": int, "state": "started"\|"exited", "exitCode": int\|null }` | `204` | Child `claude` lifecycle. |
| `DELETE /v1/wrapper/{wrapperId}` | wrapper | — | `204` | Wrapper exiting. |
| `POST /v1/sync/flush` | CLI, `lunafold mcp`, A3 internal tests | `{ "namespace": string\|null, "folder"?: string, "data"?: true, "for"?: string }` | `{ "heads": { "<ns>": seq }, "applied"?: { "<spaceId>": seq }, "pending"?: { "count": int, "files": [ { "path", "size"?, "data"?, "changedAt"?, "input"? } ] }, "databases"?: { "count": int, "files": [ { "path", "router"?, "unfinished"? } ] }, "bigDatabases"?: [string], "secretSettings"?: [string], "data"?: true, "conflicts"?: [ { "path", "copy", "kept"? } ], "conflictsMore"?: int, "stays"?: [HomeFiles], "values"?: [string], "valuesGone"?: [string] }` | Uploads everything pending, returns the reached commit seqs. `applied` is, for each space, the later of this computer's last commit and what it has applied: `heads` alone can be older than what the person sees in the folder. "What a flush leaves behind" below. |
| `GET /v1/sync/applied?namespace=<spaceId>&folder=<path>` | CLI, `lunafold mcp` | — | `{ "seq": int, "holds"?: string, "refused"?: { "path", "rule", "database"? }, "notHere"?: { "count": int, "files": [ { "path", "rule"?, "link"? } ] } }` | What has arrived here of the project of `folder`: the last commit of which every file is on this disk, and in `holds` the first file that waits. It counts no commit of this computer, as `applied` of a flush does: an own commit 100 does not prove that another device's commit 90 is here. `refused` is the first file of the project whose version of the router could not be written, so an older one is here, with the `rule` of its warning (files-api.md §3.2): such a file is not waited for. With `database: true` it is a SQLite database that a program here has open while a version of another device waits for it (state.md §8.3), which is only named when there is no other file. `notHere` are the files of the project that the router has and this computer does not, although nothing of them is on its way, the first `flushPendingMax` of `count`: a name that Windows does not allow, one of two names that this disk takes for one, a link in the place, or a change that waits for the owner's yes here (`rule: "review"`). `seq` counts them as applied. `404 not_found` for a space that is not linked here. |
| `POST /v1/sync/results` | CLI, `lunafold mcp` | `{ "namespace": string, "folder": string, "paths": [string], "check"?: true }` | `{ "refused"?: { "path", "why" }, "missing"?: { "count": int, "path", "size": int, "rule"? }, "here"?: int }` | About the files and folders that a command on another machine brings home (jobs.md §13.12); `folder` is where it runs. With `check`: the first of `paths` that can be no result, and why; when each one can, those that landed here and were deleted come again. Without it: what the hub has at or below `paths` and this disk has not, as far as this computer read the feed, with the `rule` that keeps the first one away: `busy` while a command runs in the project here, `deleted` for one that landed here and was deleted, or that of its warning (files-api.md §3.2). `here` is how many the disk has, by a look at each. Those that wait are tried again at once. `404 not_found` for a space that is not linked here. |
| `POST /v1/sync/pause` | CLI, tray | `SyncPauseRequest { "spaceId": string\|null, "forMs"?: int }` | `204` | Pause syncing (all spaces when null) until `forMs` from now; the end is in `pausedUntil` (below). `422 invalid_request` (`field: forMs`) under 1 or over `syncPauseMaxMs`. |
| `POST /v1/sync/resume` | CLI, tray | `{ "spaceId": string\|null }` | `204` | Resume syncing (all spaces when null). |
| `POST /v1/sync/rescan` | CLI | `{ "spaceId": string\|null }` | `204` | Full rescan now. |
| `POST /v1/sync/read` | CLI `lunafold remove` | `{ "spaceId": string\|null }` | `204` | Reads what the router has of the spaces (all when null) to its head, the changes and their signatures without the pieces. What checks out counts here from then on, also when its machine leaves the list (state.md §18.8, 1). An error: not all of it was read. |
| `POST /v1/sync/seen` | CLI `lunafold status` in a terminal | `{ "spaceId": null }` | `204` | A person has seen what the status said. The files that a change took from the folder are kept for `setupKeptDays` from then on, and until then without an end (state.md §18.5). A command whose input or output is no terminal, or that prints JSON, never says it. |
| `POST /v1/sync/reject` (SHOULD) | CLI `lunafold sync reject <confirmationId>` | `GuardRejectRequest { "confirmationId" }` | `GuardRejectResponse { "guard" }` (files-api.md §8.8) | Rejects a guard held for this laptop's own commit (`POST /v1/guards/{id}/reject` with the device token); the syncer then restores the paths. |
| `GET /v1/sync/deletes` | CLI `lunafold sync confirm`, `lunafold sync reject` | — | `HeldDeletesResponse { "deletes": [{ "text": HeldDeletesText, "place", "folders"?, "folderCount"?, "paths" }] }`: `place` is the one folder that has all the files, or `""`, and then `folders` has the first two folders right in the space that have some, of `folderCount` | The deletes that wait on this computer for its owner (state.md §18.7), one for each space where some wait. |
| `POST /v1/sync/deletes` | the same | `HeldDeletesAnswer { "spaceId", "yes"?: Signed }` | `{ "files": int }` | With `yes`, signed for exactly those that wait, they go out signed. Without it their files come back, and `files` says how many. |
| `GET /v1/review` | CLI `lunafold review` | — | `ReviewList { "items": [ReviewItem] }` | Remote changes held for review on this laptop (state.md §10.1, §10.4). `ReviewItem` = `{ "namespace", "path", "kind": "protected"\|"rules", "writer": string (device id or name of the writing principal), "seq": int, "deleted": bool, "contentId"?, "stamp"?, "waits"?: string }`: `contentId` and `stamp` are what a yes names (trust.md §5.1). `waits`: why a yes is refused now, in a whole sentence, while a command keeps the files of that project (state.md §8.4). |
| `GET /v1/review/change?namespace&path` | CLI `lunafold review` | none | `ReviewItem` with `"old"?`, `"new"?` (base64), `"size": int`, `"whole": bool` | What a held change does to its file (state.md §10.4): the text here and the one that waits, read from the hub and checked. `whole` false: one of them is too long to read. `404 not_found` when nothing is held for the path |
| `POST /v1/review` | CLI `lunafold review accept\|reject <namespace> <path>` | `ReviewDecision { "namespace", "path", "accept": bool, "yes"?: Signed }` | `204` | `accept` applies the held change, with a list of machines only with `yes` (trust.md §5.1), else `403 forbidden`, `rule: needs_yes`; otherwise this laptop's version is committed over it. `404 not_found` when nothing is held for the path. `409 conflict` to an `accept` while a command keeps the files of that project (state.md §8.4). |
| `POST /v1/here` | CLI, tray | `HereAsk { "kind", "spaceId"?, "path"?, "pattern"? }` | `{ "text": string }` | Makes the question for the owner's yes, whose `text` is signed (trust.md §5.1), and has it wait. Asked again it is the same text. `404 not_found`: there is nothing to allow. `409 queue_full`: `hereWaitsMax` wait already |
| `GET /v1/here` | CLI `lunafold yes` | none | `{ "waits": [HereText] }` | The questions that were asked and not answered |
| `POST /v1/here/no` | CLI | `HereAsk` | `204` | The question goes, and nothing is done |
| `GET /v1/servers/{id}/whose` | CLI `lunafold start\|stop <name>` | — | `{ "name": string, "place": string }`: the name that the server has at its provider (its id where it has none) and where it is; both empty when this laptop has adopted it | Adopts the server when this laptop can show that it is the owner's (power.md §13), else the command asks with these two. `404 not_found`: no server of that id has a plan. `501 not_supported`: a Windows PC (D-762). A PowerError comes as `422 invalid_request` with it in `details` |
| `POST /v1/servers/{id}/whose` | the same | `{ "name": string, "place": string }`, the two that the owner saw and said yes to | `204` once the router has the report with it | The owner's yes on this laptop. A server that has another name or place by now is class `not_adopted`. Errors as above |
| `GET /v1/projects` | tray, CLI `lunafold projects` | none | `LocalProjects` `{ "projects": [LocalProject] }` | The projects on this computer, last used first, each with its place (keep-here.md §8), and those that another computer keeps. Never asks the router: it answers from the last list that came |
| `POST /v1/projects/keep` | tray, CLI `lunafold projects --keep-here` | `LocalProjectRequest { "spaceId", "path" }` | `KeepAnswer` (files-api.md §6.2) | The click of keep-here.md §4; one on a worktree is about its repository. Answers at its end, or after `keepHereWaitMs` with `stopping`. `400 invalid_request` (`path`): the folder is a part of a repository. `404 not_found`: it is not on this computer; the text says when another computer keeps it. The same again goes on with the click that is there |
| `POST /v1/projects/sync-again` | tray, CLI `lunafold projects --sync-again` | `LocalProjectRequest` | `204` | keep-here.md §7. With a list of machines only with the owner's yes to it in the field `yes` (trust.md §5.1), else `403 forbidden`, `rule: needs_yes`. Answers at its end, or after `keepHereWaitMs`: from the router's yes on the rest follows by itself. `503 unavailable`: the router has to open the folder and gave no yes; nothing changed. `404 not_found`: not a kept folder |
| `GET /v1/ports` | CLI `lunafold ports` | none | `PortsStatus` (stream.md §7.8) | The router's `GET /v1/ports`, asked with the device token. `501 not_supported` when the router has no such route yet. |
| `POST /v1/ports/open` | CLI `lunafold ports open <port>` | `PortRequest { "port": 1–65535 }` | `Forward` (stream.md §7.8) | Creates the forward for this laptop (`POST /v1/forwards`) and answers once the laptop listens for it, at the latest after `ackTimeoutMs`; at once when its state is `waiting` (while forwarding is paused it listens as ever). The one that exists is answered the same way, after it moved to the machine's own port number if that is free here by now. `501 not_supported` when the router has no such route yet. |
| `POST /v1/ports/close` | CLI `lunafold ports close <port>` | `PortRequest` | `204` | Ends this laptop's forward to that port (`DELETE /v1/forwards/{id}`). `404 not_found` when there is none. |
| `POST /v1/doctor` | CLI `lunafold doctor` | — | `{ "checks": [ { "id": string, "ok": bool, "severity": "info"\|"warn"\|"error", "message": string, "fix": string\|null } ] }` | See agents.md §4.6 for hook checks. `lunafold doctor` exits 1 when a check with `ok: false` has severity `error`, else 0 (setup reads the exit status). |
| `POST /v1/test/power`, `POST /v1/test/network` | E2E tests only | `{ "event": "will_sleep"\|"will_shutdown"\|"did_wake"\|"dark_wake"\|"display_off" }` (`display_off`: Windows, D-429) / `{ "online": bool }` | `204` | Simulated power and network events. Served only when the daemon runs with `LUNAFOLD_TEST_HOOKS=1` (never set by setup); otherwise `404 not_found`. |
| `POST /v1/icon` | CLI `lunafold tray` | none | `204` | Brings back Lunafold's icon after somebody quit it (§7, "The icon"). One that is there stays as it is. `501 not_supported` where this daemon has none. |
| `POST /v1/shutdown` | CLI `lunafold daemon stop` | — | `202` | Graceful: flush, release leases (`continue` per handoff.md §3), exit 0. |

**What a flush leaves behind.** With `folder`, a folder of the space `namespace`, the flush sends its project whole (the
innermost folder with `.git` around it, else the folder itself), also when that is a first copy that would wait, and does not
wait for the first copies of other projects (state.md §2.5). When the router has no room for it, the call fails with the
router's error. The answer names in `pending` the files of the project that the router does not have as they are here: how
many, and at most `flushPendingMax` of them. A path with `/` at its end is a folder of which nobody can say what is in it.

- **Ordinary files** stand first. One of `dataMinBytes` or more that is on its way has its `size`, since it can take
  many minutes, and stands behind those that have none. A file that is gone here while its delete waits for the owner's yes
  (state.md §18.7) is one of them, without `size`: everybody else has it still (D-1661). So does each file of a new folder that can be a copy of a
  private project: it goes once nobody has written there for a moment (keep-here.md §3). One that needs the owner, such
  as one that nobody can read, has no `size`, and neither has one that waits for a command of another machine that runs
  here (jobs.md §13.11).
- **An ordinary file that waits, or never goes, for a reason that the daemon knows** stands before all others with `why`
  (`no_room`, `day` or `too_large`, jobs.md §13.12) and `bytes`, its size. It has no `size`, which means that it is on its way. What
  waits in a `.git` is one entry, its folder. `older: true`: the router has an older version of it, and with that so do the others.
- **Big files** follow with `data: true`, when the call asks with `data: true`. The daemon looks at the project's big
  files after the flush and tells the router (data-moves.md §9, "Said"), so the answer can take as long as a look through
  the folder. Those that the router was not told yet have the time of their last change in `changedAt`, or 0 when they do
  not go by themselves, since nobody can read them or their name does not sync (data-moves.md §11). `input: true`: a start
  cannot do without it, since it is in an input folder or a big file by itself. Those stand before the rest. The answer
  has `data: true` when this computer looked at its big files. A Windows PC looks at none for this (data.md §5.2) and
  leaves it out. When the look cannot be finished, the whole call is an error, never an empty list: `503 unavailable`,
  with `details.reason: "big_files"` when that is a matter of this computer, such as a folder that cannot be read, and
  without a reason when the router is away.
- Inside these groups the newest stands first.
- **`databases`** are in none of these groups, and nothing waits for them (D-1170): the SQLite databases of the project
  that a program here has open, a big one too, each once under its own name also when only its `-wal` waits. `router` says
  which version the others have: `older`, the one from before what changed here, or `other`, one that another device made
  and that waits here for the program. Without it they have none. When one is open that changed here, the daemon sends and
  looks once more after `runFollowMs`, and names only what is open then: its program can be about to end. Behind them stand
  those with `unfinished: true`, which no program has open: one was killed or never closed them, and they go after the next
  one that opens them. Last are the folders of database servers, which end in `/` and never go. `bigDatabases` has the paths
  of the big ones among them that the hub has an older version of, for the start (jobs.md §13.2): at most `pendingPathsMax`,
  and none that is a file of a data folder.
- **`secretSettings`** are in none of these groups either, and nothing waits for them (D-1178): the Claude settings
  files of the project that hold a secret and so never leave this computer (state.md §10.3), sorted by name, at most
  `pendingPathsMax`. One that does not parse is an ordinary file without `size`: somebody can put it right.
- **`conflicts`:** another device was first with a new version of a file, so that one has the name now (`path`), and this
  computer's own lies beside it as a conflict copy (`copy`, state.md §8). For a commit that lost its branch the two are
  the branches' files below `.git` (state.md §12.3). With `kept: true` it is the other way round: this computer's own
  version kept the name, and `copy` is the other device's. That is a database, of which a command that was started from
  here made that one (state.md §8.3). `flushPendingMax` of the project are named, those that lost their name first and then the
  newest, and `conflictsMore` is how many more there are. Each one is told once, by its name or in that number: to every call
  that began before the first answer with it, and only while the copy is there. The daemon remembers them since it began (D-1660).

- **`stays`** are the files of the project that never leave this computer by a rule or by what the disk makes of them (D-1500). Nothing
  waits for them. `HomeFiles` = `{ "why", "count": int, "files": [string] }`, one for each reason, in this order, with at most
  `flushPendingMax` names, the nearest to the folder first. A path with `/` at its end is a folder that stays as a whole.
  - `private`: its name says that it can hold a key or a password (state.md §10.3), and it is not exactly what git's index has.
  - `values`: an environment file whose values do not travel, such as one that git tracks (values.md §3), or that goes with a folder inside this
    project for which that device has no yes (values.md §4.5), only with `for`.
  - `link`: a link that syncs as a link and leads out of the linked folder, names a whole path, or leads to something in the folder that
    stays here itself, and something is behind it here. Not one with a name that Lunafold leaves out by itself, such as `.venv`.
  - `elsewhere`: a junction, a mounted disk or a file that OneDrive keeps in the cloud, on Windows (state.md §8.1, `not_syncable`).
  - `left`: git ignored it in a folder that another machine renamed or deleted (state.md §8.1, D-1665).
  - `server`: the folder of a database server (state.md §8.3). It is only in `stays` of `GET /v1/status`, since `databases` has it here.
  - `ignored`: left out by an ignore file, or a project inside of this one that is kept on one computer.

  Git's own files and what every project can make again, such as `node_modules/`, are not in it. A reader leaves out a `why` that it
  does not know.
- **`values`**, only with `for`: the environment files whose newest text the router did not take for that device (D-1501), at most
  `flushPendingMax`. With `for` the daemon sends them after the files, without the wait of values.md §4.5, within `valuesReadyWaitMs`.
- **`valuesGone`**, only with `for`: the environment files that that device got from here and that are gone here (D-1664), at most
  `flushPendingMax`. They stay there (values.md §4.4), so a command finds them.

`for`, only with `folder`, is the device on which a command of the project starts after this flush. The file sync saves it: what
that device makes of a database takes no name from one that changed here (state.md §8.3).

One flush of a project follows the other, each with its list. When a file was saved meanwhile, or another flush of the daemon
came in between, it sends and looks once more. When the folder, or its big files, do not come to rest, the call is `503
unavailable` with `details.reason: "changed"`.

**A project on this computer** (keep-here.md §8). `LocalProject` = `{ "spaceId", "path", "name", "place": "all"\|"coming"\|"here"\|
"elsewhere", "lastActivityAt": int\|null, "servers"?: [string], "deviceName"?: string, "stopping"?: true, "reason"?:
KeepReason, "reasonDevice"?: string, "hubCopy"?: true, "sameName"?: true, "missing"?: true }`. `servers`: the names of the
servers that have it, with `all`. `deviceName`: the computer that keeps it, with `elsewhere`. `stopping`: the click is not at
its end; `reason` and `reasonDevice` say why, when the router said no. `hubCopy`: the router has something of it. `sameName`:
another computer syncs a project of this path. `missing`: its folder is not on this disk: another computer keeps it, or it
is a former name of a kept folder (keep-here.md §3) at which the router has a project; the second has no place to say.

Test hooks (the E2E harness only; setup never sets them): with `LUNAFOLD_TEST_HOOKS=1` the binary keeps its secrets in
files under the absolute directory `LUNAFOLD_TEST_SECRETS_DIR` instead of the login Keychain (the runner reads no secret
store and may run without it; its store then refuses every access), trusts the PEM certificates in
`LUNAFOLD_TEST_CA_FILE` besides the system roots, serves the test routes above, starts no power source (IOKit, logind,
the freeze watch) and claims `sleep_events` as a Mac does, and lets `POST /v1/test/network {online: false}` fail every
router HTTP call; `lunafold version --json` lists `testHooks` only then. Without `LUNAFOLD_TEST_HOOKS=1` the other two
variables are ignored with a warning. Eight more count only with it: `LUNAFOLD_TEST_SERVER_LISTS=1`, which wakes the list of
projects on a server for its tests (whole-folder.md §1), `LUNAFOLD_TEST_BOOT_ID` (stream.md §4.1),
`LUNAFOLD_TEST_SLOW_INSTALL_MS`, how long a runner's install of agent software takes where it installs none (a slow
install, machine.md §1.7), `LUNAFOLD_TEST_IDLE_PULL_MS`, which replaces both gaps between the pulls of a machine without
work (stream.md §7.6) by its milliseconds, `LUNAFOLD_TEST_PROJECT_URL`, with which a runner that is no server makes
projects ready (environment.md §10) and gets each `https://<host>/<path>` from `<url>/<host>/<path>`, and which does the
same for a laptop's daemon and environment.md §11, and three for that daemon: `LUNAFOLD_TEST_HOMEBREW`, the folder of a
Homebrew (without it there is none), `LUNAFOLD_TEST_DOCKER`, a program that stands for Docker (without it there is none,
whatever the `PATH` says), and `LUNAFOLD_TEST_PROJECT_DISK`, as how many bytes each one of the disk counts. With the hooks
that daemon also finds nobody at the usual ports of databases, and does not ask there.

**Sessions of our own.** A session of our own is one that Lunafold starts and shows itself: its agent runs under the
daemon or the runner, and a page writes to it. One variable says whether there are any: `LUNAFOLD_SESSIONS`. Exactly
`on` turns them on; any other value, or none, means off. It is for tests and no setting: no screen, command or route
changes it, and setup never writes it into the service of the background program. A daemon that a command or a hook
starts does not get it from there either, except in a test. The program, setup and `install.sh` read it only with
`LUNAFOLD_TEST_HOOKS=1` beside it (D-1396). The router (§4), the program on a computer or a machine (the daemon, the runner and every command) and setup
each read it once, from their own environment. None of them follows another one's word (D-1080). Our own end to end tests
run without it, as people get Lunafold, unless a test is about these sessions (D-1130).

**What else sleeps in this version** is in launch.md, with the variable that wakes it in a test: `LUNAFOLD_AWAKE`. The
program and setup read it only with `LUNAFOLD_TEST_HOOKS=1` (D-1391).

**While it is off** Lunafold is the program in the background alone: files, settings and the conversations of an agent
that a person runs in his own window. Everything else in these contracts about a session of our own holds only with `on`:

- The router refuses the routes and messages of such sessions and gives no device an order for one (files-api.md §2.1,
  stream.md §5.1, §6). It names itself without `agentSessions` (files-api.md §14.1).
- The daemon starts no agent, installs no adapter and asks no agent whether it is signed in. It says so in its `hello`,
  and it refuses such an order from any router (stream.md §5.1). A conversation typed on one computer goes on on the
  next as with `on`: its files, its lease and its registration (agents.md §4).
- A machine has nothing of an agent: no program, sign-in, conversation, memory or setting (machine.md §1.10).
- `lunafold mode`, `sessions`, `agent` and `bring-back` stand in no help and end with status 1 and one line: "This
  version runs no sessions of its own. Use your agent in its own window." `lunafold claude` starts `claude` itself, with
  the same arguments (agents.md §4.5). What setup leaves out is in §7.
- `lunafold first-look` still names the agents that it finds, but asks none whether it is signed in: `state` is
  `unknown` or `too_old`, and `signIn` is absent (architecture.md §4.2).
- A change of the variable clears nothing up, in no part (D-1084).

**The separate way for very large files.** data.md and data-moves.md describe a second way, on which a file goes straight from
machine to machine. One variable says whether there is one: `LUNAFOLD_BIG_FILES`. Exactly `on` wakes it; any other value,
or none, means asleep, and so do all programs that people get (D-1375). It is for tests and no setting: no screen, command,
route or message changes it, and setup never writes it anywhere. The daemon, the runner and the commands follow it only
with `LUNAFOLD_TEST_HOOKS=1`; the router (§4) reads it once at its start. None of them follows another one's word: a
router that says `data: true` wakes nothing on a device, and a device that says `data` wakes nothing at the router. What
holds while it is asleep is data-moves.md §2.1.

`DaemonStatus`: `{ "version": string, "deviceId": string, "router": { "connected": bool, "lastConnectedAt": int\|null,
"lastError": ErrorBody\|null }, "mode": "auto"\|"laptop"\|"cloud"\|null, "awake": bool, "spaces": [ { "spaceId", "path",
"state": SyncState, "pendingUploads": int, "pendingDownloads": int, "lastSyncAt": int\|null, "counting"?: true, "waiting"?: SyncWaiting
(stream.md §7.6), "lastError"?: ErrorBody, "coming"?: { "path", "bytes": int }, "stays"?: [HomeFiles], "copies"?: { "count": int, "files": [FlushConflict] }, "values"?: int, and the fields of SyncDetails } ], "leases": [ { "sessionId", "epoch": int,
"expiresAt": int } ], "guards": [LocalGuard], "warnings"?: [Warning], "agentFiles"?: [NamespaceSyncStatus], "staying"?: [ { "agent": string, "sessions"?: int, "tooOld"?: true } ], "hub"?: { "usedBytes": int, "limitBytes": int }, "unsigned"?: [string], "yes"?: [WaitingYes] }` where `SyncState` = `idle`\|`syncing`\|`paused`\|
`paused_root_missing`\|`guard_pending`\|`error` and `LocalGuard` = `{ "spaceId", "reason": "root_missing"\|"batch_threshold"\|
GuardReason, "deleteCount": int, "confirmationId": string\|null, "changeCount"?: int }`: `root_missing` and `batch_threshold` are held on this
laptop (`confirmationId` null); a guard the router holds for this laptop's commit carries the router's `GuardReason`
(`server_threshold`, `client_batch_threshold`, `mass_change`, `recent_other_writer`, state.md §9) and its
`confirmationId`, with `mass_change` also its `changeCount`.

**A folder that Lunafold may not read** (D-1644) has the state `paused_root_missing` too, and its `lastError` is `forbidden` with `details.noRight`:
`system` when the system itself keeps it back, as macOS does with Documents, Desktop and Downloads until the person allows it, `user` when the rights of the
folder do. `lunafold status`, the icon and `lunafold doctor` say `macOS does not let Lunafold read ~/Documents/dev. Allow it: System Settings, Privacy & Security, Files and
Folders.`, or `Lunafold may not read the folder ~/dev. Give your user the right to read and change it, and it goes on by itself.` Without `noRight` the folder is missing.

**A hub that is gone** (D-1644). `404` and `530` without the hub's own error are Cloudflare's words: nobody is at that address. A deploy or an outage gives
them for minutes. Once nothing else has come for `hubGoneAfterMs`, the `lastError` of `router` has `details.gone: true`. `lunafold status` and `lunafold
doctor` then say `Your hub does not answer at its address any more. If you deleted it at Cloudflare: npx lunafold uninstall, then npx lunafold. Your files
stay.`, and the icon says the first sentence. The program goes on trying as before. An answer of the hub, or a try without any answer, begins the time anew.

`stays` is that of a flush for the whole folder, without `values` and `ignored`, and without `elsewhere`, which has a warning of
its own, and with `server`. `lunafold status` says one line for each reason, with the way out, and the folder is in sync all the same. Of a private name it
says also how one that holds no secret, such as `Talk.key`, goes to the owner's other computers: `lunafold spaces allow-secret` (§1).
**Every line about a file that is not level has its name, the reason and a way out** (D-1560), and it is gone once the reason is.
`copies` are the conflict copies that lie on this computer beside the file that each is of (state.md §8, D-1601): how many files have one, and the
first three by name, with at most three copies of each and with `versions` when there are more than two. They come from the names in the index, so every machine that has such
a copy says it, after a restart too, and it ends when the copy or the file is deleted or renamed. The folder is in sync all the same. Only the copy that a result leaves of a file that git ignores
(state.md §10.5) is on one computer alone, which notes it and looks for it on the disk. What lies beside a database has no line of its own (`with`): deleting a `-wal` takes the last rows. A name that was too long
for the mark has `cut`. A copy in a project that is kept on one computer is not named, since nothing syncs there.
`values` counts the environment files in the folder whose values the hub does not have yet (values.md §4.5, D-1744). Such a folder is not in sync as a whole, and `unsigned` names the first of them.
`warnings` are those of `device.status`, and `agentFiles` has the agents' own files, one entry for each agent namespace.
`hub` is how full the router is: `usedBytes` of `limitBytes` (`storageBudgetBytes`). `lunafold status` asks the router for it
itself, and leaves it out when it is not connected or gives no answer in time (D-1408). It says it in one line when
something waits or `storageWarnPercent` is reached. What has no room has a line with its name each, from the warning `no_room`,
and what waits for the next free day is named in the line of that day.
`staying` has an entry for each agent of which sessions stay on this computer: `sessions` of them were edited or forked,
or the agent's program here is `tooOld` for any (agents.md §8.5). `lunafold status` says one line for each, else nothing.
`unsigned` has whole sentences, which `lunafold status` shows as they are: what came that none of the owner's machines
signed, and what is wrong with their list (trust.md §15.3, state.md §18.13).
`yes` is what waits for the person at this computer (trust.md §12), the oldest first: `WaitingYes` = `{ "kind": "join"\|"values"\|"deletes"\|
"again"\|"here"\|"news", "id"?: string, "since": int, "text": string }`. The daemon makes it here and asks nobody for it. `lunafold status`
says each on a line of its own, with `lunafold yes` behind it, and Lunafold's icon has one line for all of them. Absent: nothing waits.
`router` has `"stopped": true` once the connection ended for good (modes.md §5.5), and the `code` of its `lastError` says
why: `unauthorized`, `forbidden`, `unsupported_version` or `duplicate_instance`. The three are absent from an older daemon.

This answer, which `lunafold status --json` prints, names a file only where it says that the file does not sync: in
`warnings`, `guards`, `problems`, `stays` and `lastError`. `lunafold doctor` names none.

**A used-up day has its name** (D-1121). While the hub is not connected and the `lastError` of `router` is
`platform_quota_exceeded` for the day, `lunafold status` and the menu bar say "Your hub rests: Cloudflare's limit for today
is reached. It goes on at 16:00." in place of "Not connected". A command that the hub refuses for the day
says the same sentence, and the message of an `AddFailure` (machine.md §6.7) is that sentence without "Your hub rests:".
After the hub's own end of the day (files-api.md §3.3) the hub is connected, and the line of a folder, of an agent's files
or of the first copies that wait for the day names that time. `lunafold doctor` says either in its check `router`, and
that nothing has to be done. Where the hub's certificate is not valid yet, or no more, by this device's clock, that check
names the clock. None of them sends the person to his network for these.

The time is `resetAt` by this device's clock, and with its day when that is not today: "tomorrow, 16:00". A `resetAt` that
is missing, 0, no number, or further ahead than a day and `restsClockSlackMs` counts as none: then it is the next 00:00
UTC. Once the time has passed, "It tries again." stands in its place, since the program does that by itself. The answer to
a command, which does not, then ends without a time. The web app has the same rule, with "tomorrow at 4:00 PM", but it
still names a time that passed at most `restsClockSlackMs` ago: the clock of its device can be ahead. A spending limit
(`quota: "spendingCap"`) does not end with the day, so it has no time: "Your hub rests: the spending limit that you set at
Cloudflare is reached."

**What the state of a folder says** (D-680). It is worked out in one place, the file sync, by this rule; an agent
namespace follows the same one, and everybody else passes the answer on.

- `idle` holds only when all of this does: not paused, the folder is there, no delete is held, there is no last error,
  nothing is left to send or to fetch, no big file goes out or comes in (data-moves.md), the applied position is the newest one heard of, this device's own commits aside,
  and the first full look since the start has ended. Until that look has ended the state is `syncing`. First copies that
  wait for room or for the day (`waiting`) are the one thing beside `idle`: they can wait for days, and `waiting` says so.
- Of several reasons the first counts: `paused_root_missing`, `paused`, `guard_pending`, `error`, `syncing`. When the disk
  does not give a place in the folder, `lastError` names it in `details.path`.
- `pendingUploads` counts each local change that is not in the router, by its path, from the moment it is found until its
  commit was answered: also while its bytes move, while it waits for a lock, during a pause, and after a refusal. A look at
  one folder says nothing of the others. `pendingDownloads` counts each change of others that is not on this disk yet, from
  the listing on, and is at least 1 while a newer position of others is known than the applied one. `counting` says that this 1 is only the least and
  that nobody has counted yet, so the line has no number: `~/dev: files are coming.` (D-1757). `coming` is the largest file of
  `dataMinBytes` or more that comes down at this moment: the changes after it come once it is here (state.md §2.5).
- An agent namespace counts its files alike, also one that waits for the end of a reply. Each older conversation that still
  goes up in the background counts as one file, and so does each stored one that still comes (state.md §13.3). None counts
  that lies in a folder that is not linked here, nor a lazy set for which the router has no room.
- `lastSyncAt` is the last moment this device was connected and the folder level. Without the router it does not move.

`SyncDetails` = `{ "oldestPendingAt"?: int, "pausedUntil"?: int, "pausedReason"?: "user"\|"space_too_large", "problems"?:
[SyncProblem], "problemCount"?: int }`, each field absent when there is nothing to say. `oldestPendingAt` is when the oldest
change of `pendingUploads` was found. `SyncProblem` = `{ "path", "code": string, "since": int, "retryAt"?: int }` is an
upload that the router refused, with an error that is not retryable or for want of room or of the day's requests. This
version of the file is only on this device: it stays in `pendingUploads`, its error is the `lastError`, and it ends when
the change is in the router or no longer there. A refusal for room or for the day is tried again as state.md §2.5 says,
every other one after `uploadRefusedRetryMs`, then after twice as long each time, up to `fullRescanIntervalS`, and at once
after a new connection, a rescan, a change of the file or a raised limit. Each try asks first which pieces the router has.
`problems` has the oldest `syncProblemsMax`, `problemCount` counts all. First copies that wait, and files that wait alone (state.md §2.5), are `waiting` and no
problem; a warning `invalid_name` with the rule `no_room` names them, and they count in `pendingUploads`. What stays on this device until its owner does something, and is named by a warning, is no problem as well, and
does not count: `invalid_name` with its `rule`, `settings_contains_secret`, `protected_change_pending` and
`stays_on_server`.

**The owner's pause** has an end (D-681): `forMs` after the call, at most `syncPauseMaxMs`, without it `syncPauseMs`. It
outlives a restart, ends by itself also when the computer slept over its end, and changes are found and counted while it
lasts, but nothing is sent and nothing applied. Pausing again sets a new end.

`HookReply`: `{ "exitCode": 0\|2, "stdout": string\|null, "stderr": string\|null }`. `lunafold hook` writes `stdout`
verbatim (must be one JSON object or empty), writes `stderr`, and exits with `exitCode`. If the daemon is unreachable or
does not answer within the event's budget (agents.md §4.3), `lunafold hook` exits 0 with no output (**fail-open**).

`WrapperHello`: `{ "pid": int, "tty": string\|null, "cwd": string (absolute), "argv": [string], "sessionId": string\|null, "stopped"?: "kind_switch"\|"lease_lost"\|"stale"\|"return"\|"in_cloud" }`
(`sessionId` known when started with `--resume <id>`). A wrapper whose event stream answers `404` (its daemon
restarted) registers again; while a `stop` has ended its `claude` it sends the session it has open as `sessionId` and
that stop's reason as `stopped`. The daemon asks no lease for it and takes the terminal as having the session open.
After `return` (the daemon restarted between a return's `stop` and its `restart`) a `tui` grant that brings the
session here restarts it; when none has come and none is running 5 s after the router connection is ready (offline:
35 s after the registration, 30 s waiting for the connection, then those 5 s), the daemon sends it `stop {reason:
stale}`; a `tui` grant that comes later still restarts it (agents.md §4.4, DECISIONS.md D-122). After `in_cloud` the
terminal still asks whether to switch the session to this laptop or waits for it (agents.md §4.5): the daemon sends it
no new question, and a `tui` grant that brings the session here restarts it.

`WrapperEvent` (SSE `event:` name → `data:` JSON):

| Event | Data | Wrapper action |
|---|---|---|
| `session` | `{ "sessionId": string }` | The daemon matched the child's session (from SessionStart hook). |
| `lease_lost` | `{ "sessionId", "holder"?: "laptop"\|"machine", "holderName": string, "reason": string, "agent"?: string }` | Show banner; if a turn is running, interrupt it (`interrupt`, below); do not kill the child. `agent`: another agent goes on with the conversation, and the banner says which (agents.md §4.4). `holder`, `holderName`: the device that has the session now: the router names it as the runner, or the session's place is the cloud machine. `holder` absent and `holderName` `""`: no other device has it, so it goes on here by itself; sent only when a reply was cut (agents.md §4.4, D-454). |
| `restart` | `{ "sessionId", "args": [string], "prompt": string\|null }` | Terminate the child (SIGTERM, wait `agentExitWaitMs`, SIGKILL) and start `claude` with `args` (always `--permission-mode <mode> -r <id>`, agents.md §2.4), passing `prompt` as the trailing positional argument when non-null (`claude --permission-mode <mode> -r <id> "<prompt>"`, CC cli-reference). |
| `interrupt` | `{ "sessionId" }` | Interrupt the running turn (a sleep, a pick of another device, a lost lease): type Esc. Never a signal: SIGINT ends `claude`, and its terminal has to live to get the session back (D-454). |
| `stop` | `WrapperStopEvent { "sessionId", "reason": "kind_switch"\|"lease_lost"\|"stale"\|"return"\|"in_cloud", "holderName"?: string, "busy"?: true }` | End the child (SIGTERM to its process group, SIGKILL after `agentExitWaitMs`), print the guard text, keep the terminal; a later `restart` starts it again (CR-5, agents.md §4.4). `return`: the session comes back into this terminal and a `restart` follows, so the text is the returning one, not one that says to exit. `holderName` (`return`, `stale`): the device the text names; `""` when no other device ran the session since this terminal had it (after a sleep), and the text names none; absent: the device the last `lease_lost` named. `in_cloud` (D-129): the owner put the session on the cloud machine (modes.md §1), so the terminal asks whether to switch it to this laptop (agents.md §4.5); `busy`: the cloud machine is working on a reply. The daemon sends it to a wrapper whose `claude` runs a session this laptop holds no lease of and that `GET /v1/sessions` lists with `canSwitchToLaptop`: after each welcome, and when such a `claude` starts or is matched to its session. Until a later `stop` or `restart` the daemon registers the session as open in a wrapped terminal with `pid: null`, so a switch is granted into it (`tui`). |
| `banner` | `{ "text": string, "level": "info"\|"warn" }` | Print above the TUI (between child output frames). |
| `inject_prompt` | `{ "sessionId", "promptId", "text": string }` | COULD: type the prompt into an idle TUI, then POST state. |

## 4. Worker bindings, vars and secrets (router, B1)

Names are exact. B1 reads them; C2 writes them; B3 and B2 never read env directly (B3 gets plan caps through
`FilesService`, B2 through `GET /v1/status`).

| Name | Kind | Type / values | Req | Meaning |
|---|---|---|---|---|
| `CONTROL` | Durable Object namespace binding | class `Control`, SQLite-backed | yes | The single DO; always addressed as `env.CONTROL.getByName("control")`. |
| `BLOBS` | Durable Object namespace binding | class `Blobs`, SQLite-backed | when `LUNAFOLD_STORAGE=do`, and from then on for good | The router's own storage (state.md §2.4): `doShards` objects. A deployment that never had it gets neither the binding nor the class. |
| `BUCKET` | R2 bucket binding | | when `LUNAFOLD_STORAGE=r2` | Blob storage. |
| `ASSETS` | static assets binding | | yes | The web page build (B2). |
| `LUNAFOLD_PLAN` | var | `free` \| `paid` | yes | Selects plan caps (§9). |
| `LUNAFOLD_ORIGIN` | var | `https://<host>` | yes | Expected `Origin`; WebAuthn `expectedOrigin`. |
| `LUNAFOLD_RP_ID` | var | the router host name | yes | WebAuthn RP ID (auth.md §2). |
| `LUNAFOLD_STORAGE` | var | `do` \| `r2` \| `s3` | yes | Where the contents of files are: the router's own storage for a deployment without a bucket (`do`, state.md §2.4, D-500), the bucket `BUCKET` (`r2`), or a bucket behind its S3 API (`s3`). A deploy from `do` to a bucket moves the files, and one back to `do` is refused (state.md §2.4). The router does not notice another bucket (another name, or `r2` to `s3`): copy the files there first. |
| `LUNAFOLD_MACHINE_PROVIDER` | var | `fly` \| `own` \| `local` \| `none` | yes | `local`: E2E tests only (machine.md §5). The machine lifecycle takes the provider kind from this var only; the bootstrap body's `machine.provider` decides only which machine device, token or enrollment code bootstrap creates. `none` means none yet: once a server was added, the router treats it as `own` (machine.md §4, D-631). |
| `LUNAFOLD_MACHINE_IMAGE` | var | image reference with digest, `<repository>:<version>@sha256:<64 hex>` | if provider `fly`, `own` or `none` | The expected machine image (SEC-12, machine.md §1.1): `image.reference` of `release-digests.json` (dev mode: the `--image` value; with `none` it may be missing there). At every runner `hello` the router compares it with `ProviderStatus.image` by digest (`sameImage`, contracts/ts/src/machine-provider.ts); a mismatch raises status warning `security_event {event: "machine_image_mismatch", expected, actual}`. Unset, or a provider that reports no image (an own machine), → no comparison. With `none` it is the image that a server added later gets. |
| `LUNAFOLD_WORKSPACE` | var | the workspace's name, 1 to 64 characters | no | The router does not read this one and the next: they and `LUNAFOLD_INSTALL_SHA256` are for the setup program of another computer, which reads them in the Cloudflare account (§7, "The hub in the account"; D-637). The workspace's name at the last deploy. |
| `LUNAFOLD_MADE_ON` | var | a device name | no | The computer that made this deployment. A deploy replaces every plain variable, so setup reads this one before each and writes it again. One that was made before this variable gets the name of the computer that deploys it next. |
| `LUNAFOLD_INSTALL_SHA256` | var | 64 lowercase hex | no | SHA-256 of the `deploy/install.sh` in the npm package that was deployed: the installer of a server added later has to be this one. The router puts it into the line to paste (machine.md §6.6), and offers none without it. |
| `LUNAFOLD_HUB_VERSION` | var | a version, `x.y.z` or `x.y.z-word` | no | The version of the package that was deployed (D-1657). The router does not read it. Setup reads it in the Cloudflare account before each upload of a hub that is there (§7, "Two at once"). A hub without it is from before this variable, and counts as older: no other computer joins it or takes it back (trust.md §20, D-1762). |
| `LUNAFOLD_SESSIONS` | var | `on` | no | For tests, no setting: whether Lunafold runs sessions of its own (§3, "Sessions of our own"; D-1080). Setup writes it only when `LUNAFOLD_SESSIONS=on` and `LUNAFOLD_TEST_HOOKS=1` are in its own environment, so the next deploy without it takes it away. The router reads it once at its start and says it as `agentSessions` (files-api.md §14.1). |
| `LUNAFOLD_BIG_FILES` | var | `on` | no | For tests, no setting: whether there is a separate way for very large files (§3, D-1375). Setup never writes it. The router reads it once at its start. |
| `LUNAFOLD_AWAKE` | var | names of launch.md §1 with commas, or `all` | no | For tests, no setting: what is awake of what sleeps in this version. Only the test harness gives it, to `wrangler dev`; setup never writes it, so no deployment has it (D-1391). |
| `LUNAFOLD_ZONE_BODY_LIMIT_BYTES` | var | integer string | no | Zone request-body limit when on a Business/Enterprise custom domain; default `100000000`. |
| `LUNAFOLD_WEBDAV_PUT_MAX_BYTES` | var | integer string | no | Overrides `webdavPutMaxBytes`; must be ≤ the zone body limit. |
| `FLY_APP_NAME` | var | Fly app name | if provider `fly` | |
| `FLY_MACHINE_ID` | var | Fly machine id | if provider `fly` | |
| `FLY_REGION` | var | region code | if provider `fly` | Informational. |
| `FLY_PLAN` | var | `free` \| `paid` | if provider `fly` | Asked at setup; `free` makes `medium`/`large` unavailable (machine.md §3.5). Unset → `paid`. |
| `LOCAL_PROVIDER_URL` | var | `http://127.0.0.1:<port>` | if provider `local` | E2E only (machine.md §5); the router passes it to `createProvider` as `ProviderConfig.localProviderUrl`. |
| `LOCAL_PUSH_URL` | var | `http://127.0.0.1:<port>` | no | Tests only (push.md §9): every push goes to this fake push service. Any other form is ignored with a log line, so that no deployment can send pushes elsewhere; setup never writes it. |
| `S3_ENDPOINT`, `S3_BUCKET`, `S3_REGION` | vars | | if storage `s3` | aws4fetch target (`region` `auto` for R2's S3 API). |
| `LUNAFOLD_BOOTSTRAP_SHA256` | secret | 64 lowercase hex | yes | SHA-256 of the one-time bootstrap token (auth.md §6). |
| `LUNAFOLD_JOIN_SHA256` | secret | 64 lowercase hex | no | SHA-256 of the newest proof that a new computer's owner holds this account (auth.md §4.7). Only `lunafold join` writes it. The router takes each value once, so an old one opens nothing. |
| `FLY_API_TOKEN` | secret | `FlyV1 fm2_…` app-scoped deploy token | if provider `fly` | Sent verbatim as `Authorization`. |
| `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` | secrets | | if storage `s3` | |
| `LUNAFOLD_START_KEY_SECRET` | secret | 43 base64url characters (32 random bytes) | no | Seals the start keys of servers at AWS and Azure (power.md §8.2). While it is unset the router takes none (`409 start_key_unavailable`); setup makes it with the first deploy that finds none, an update included, and never replaces it. Losing or changing it loses the start keys, nothing else. |

Wrangler config template (C2 generates `wrangler.json` from it; `<…>` are filled in; Paid-only keys are omitted on Free):

```jsonc
{
  "name": "<workerName>",                       // default "lunafold-<rand6>" (§7); ≤ 63 chars [a-z0-9-]
  "main": "worker.js",                          // prebuilt bundle shipped in the npm package
  "no_bundle": true,
  "find_additional_modules": false,             // with no_bundle, never upload the files next to main as modules
  "compatibility_date": "2026-12-10",
  "compatibility_flags": ["nodejs_compat"],     // node:zlib crc32 for WebDAV ingest (webdav.md §8)
  "account_id": "<accountId>",
  "workers_dev": true,
  "preview_urls": false,
  "routes": [],                                  // custom domain: [{ "pattern": "<host>", "custom_domain": true }]
  "durable_objects": { "bindings": [{ "name": "CONTROL", "class_name": "Control" }] },
  "migrations": [{ "tag": "v1", "new_sqlite_classes": ["Control"] }],
  "r2_buckets": [{ "binding": "BUCKET", "bucket_name": "<bucketName>" }],
  "assets": {
    "directory": "./web",
    "binding": "ASSETS",
    "not_found_handling": "none",                // a name without a file goes to the Worker, see below
    "run_worker_first": ["/v1/*", "/dav", "/dav/*", "/share-target"]
  },
  "vars": {
    "LUNAFOLD_PLAN": "<free|paid>",
    "LUNAFOLD_ORIGIN": "https://<host>",
    "LUNAFOLD_RP_ID": "<host>",
    "LUNAFOLD_STORAGE": "r2",
    "LUNAFOLD_MACHINE_PROVIDER": "<fly|own|none>",
    "FLY_APP_NAME": "<app>", "FLY_MACHINE_ID": "<machineId>", "FLY_REGION": "<region>", "FLY_PLAN": "<free|paid>",
    "LUNAFOLD_MACHINE_IMAGE": "<repository>:<version>@sha256:<digest>",
    "LUNAFOLD_WORKSPACE": "<name>", "LUNAFOLD_MADE_ON": "<device name>", "LUNAFOLD_INSTALL_SHA256": "<hex>",
    "LUNAFOLD_HUB_VERSION": "<version>"
  },
  "secrets": { "required": ["LUNAFOLD_BOOTSTRAP_SHA256"] },   // + "FLY_API_TOKEN" when provider is fly
  "limits": { "cpu_ms": 60000, "subrequests": 50000 },        // Paid only (§9 workerCpuMs, workerSubrequests)
  // SEC-24: no URLs or headers in Workers Logs; no traces, which record every address the Worker calls (D-360)
  "observability": { "enabled": true, "logs": { "invocation_logs": false }, "traces": { "enabled": false } }
}
```

Deploy: `wrangler deploy --config <file> --secrets-file <temp JSON>`; upgrades add
`--durable-objects-code-update-mode immediate`. `_headers` in the assets directory sets the app-shell security headers
(auth.md §9); Worker responses set the same headers in code.

**A name without a file** (D-1128). Cloudflare serves every file that is there without the Worker, and hands it the rest. A
path under `/assets/`, `/fonts/` or `/icons/`, and `/theme.js`, that has no file is `404` with `Cache-Control: no-store`,
never the page; every other path gets the page. For some seconds of an update a new script's name is such a one. So the
web app's service worker never keeps a page under a file's name either, uses none that it finds there, and asks once more
past the browser's own copy before it answers with an error.

- **Bundle and version**: the release job builds `worker.js` in `router/` with `wrangler deploy --dry-run --outdir dist
  --define LUNAFOLD_ROUTER_VERSION:'"<version>"'` (the one semver of architecture.md §4.2); the router reports that
  global as `routerVersion` and `HealthResponse.version`, and `0.0.0-dev` when it is not defined (tests, `wrangler dev`).
- **Development config**: `router/wrangler.json` (development and tests only) differs from the template on purpose:
  `main: "src/index.ts"` with wrangler's bundling, `assets.directory: "./web/dist"` (B2's build output), no
  `account_id`, local bucket name, vars for `localhost`.
- **Which storage** (D-802, D-803). A new router gets a bucket when R2 is on in the account (Cloudflare answers setup's
  list of buckets) and its own storage in every other case, on both plans. Setup asks nothing, opens no page and names
  no card. A router that exists keeps the storage it has. Before an upload setup reads it from Cloudflare (the settings
  call below: `LUNAFOLD_STORAGE`, the bindings `BUCKET` and `BLOBS`, `S3_BUCKET`) and from the router (`storage` in `GET
  /v1/status`, files-api.md §14.1), and only then from its own record; `--recover` does not ask the router, whose code
  can be somebody else's. When nobody can tell, or `do` is asked for over a bucket, it stops before it changes anything.
- **A bucket that was added stays** (D-803). After a rollback in Cloudflare's dashboard to the version before it, that
  version says `do`, and right after the deploy the router can still say it. So where only one of the two says `do` and
  the other is silent, a record of the added bucket wins. A run with nothing to upload asks Cloudflare nothing (D-645), so
  the router says itself that its files are not where its deploy looks (`wrongDeploy`, files-api.md §14.1). The next run
  of setup then deploys the bucket again, also when the version and the configuration are those of its last deploy. So
  does a run that uploads for another reason while Cloudflare is silent about such a router.
- **Add storage** (D-804): `init --storage r2` over a router with its own storage. When R2 is off, setup opens the account's
  R2 page once, asks again every `setupR2PollMs` and goes on by itself; after `setupR2WaitMs` it stops. Then it makes the
  bucket and deploys with both bindings, and the router moves its files by itself (state.md §2.4). Until that deploy
  worked, nothing of the router has changed, and setup's record says `do`, with the bucket's name written down before the
  bucket is made. So the same command finishes a run that was cut anywhere, and makes no second bucket. A computer that
  joined the router can do it too, and `--plan` (§7, "Who looks after the hub").
- **Own storage** (`LUNAFOLD_STORAGE=do`, D-500): no `r2_buckets`, the second binding
  `{ "name": "BLOBS", "class_name": "Blobs" }`, and after `v1` the migration
  `{ "tag": "v2", "new_sqlite_classes": ["Blobs"] }`. Both stay when the deployment gets a bucket, which then comes
  beside them. No other deployment gets them: a class goes only together with its data, and Cloudflare rolls no Worker
  back to a version from before a class change.

- **Secrets file** (SEC-25): it lives in a fresh mode-0700 `mkdtemp` directory outside the repo, mode 0600, is deleted
  in `finally`, and setup removes stale `lunafold-secrets-*` directories at start. B1 logs per the logging rule of
  machine.md §1.8.
- **Cloudflare credential** (SEC-14, D-635): each run of setup signs in for itself, and ends that sign-in. wrangler gets
  a fresh folder `~/.lunafold/lunafold-cf-<random>` (mode 0700) as its `HOME` and `XDG_CONFIG_HOME`, with
  `CLOUDFLARE_AUTH_USE_KEYRING=false`, so its login is one file in there, and `WRANGLER_SEND_ERROR_REPORTS=false`; no
  other program gets that `HOME`. So setup never reads, moves or ends the login of the owner's own wrangler, and asks
  nothing about it. The folder is not in the temporary one: that can lie inside the linked folder, and setups of two
  home folders can share it. It is `wrangler login --browser=false` with `--scopes`: the permissions stand in one
  constant and never hold `billing:write`. Setup opens the link; over SSH or without a display it is `login --device`.
  While wrangler waits for the owner it ends when setup does, also when setup was killed. On every way out of the run, a
  signal too, setup runs `wrangler logout` for at most `setupSignOutTimeoutMs` and then deletes the folder, whatever the
  answer. The next run, or an uninstall, does the same with one that a killed run left behind, and only with a real
  folder of this user and mode 0700. It loads no wrangler for that: without one of this version it only deletes the
  folder (§7, D-920). `CLOUDFLARE_API_TOKEN` takes the place of the sign-in: it is held only in memory,
  and there is nothing to end; wrangler's home is then a temporary folder. The credential never enters
  `setup-state.json`, an argument or another program's environment. Every wrangler runs beside a config of setup's own,
  so no `wrangler.json` in a folder above it counts.
- **The bucket's access** (SEC-14): setup asserts that the bucket has no public access (no r2.dev URL, no custom domain)
  and, in `s3` storage mode, uses an R2 API token limited to object read and write on that one bucket.
- **R2 is off** in every new Cloudflare account: error 10042. An answer that stays an error after the retries is not known,
  and for a new router that counts as off, a 403 too: a router needs no R2. When R2 says no only as the bucket is made
  (10042 or 403), it is the same, and no form opens. A sign-in that ran out (401) stops setup, as in every call.
- **The bucket of a router that exists** (D-353): before it deploys again, setup reads the bucket's name from Cloudflare
  (`GET /accounts/{account_id}/workers/scripts/{script_name}/settings`, `bindings`: the `r2_bucket` named `BUCKET`, or
  the variable `S3_BUCKET`), and that name wins over the one this computer recorded. A computer that takes the router
  over knows none, and its recovery deploys the router too (auth.md §6); one that recorded another name would bind that
  one again. When Cloudflare does not say and none is recorded, setup stops before it changes anything: with another
  bucket the router would not find its own files.
- **Spending limits** (SEC-10, SEC-11): Workers Free, setup's default, has no usage billing. With `--plan paid` setup
  prints one line with Cloudflare's page for a spending limit; it asks nothing (whether a limit can be set through an
  API is not verified). For Fly it prints the page for a spending alert and asks for a confirmation.
- **HTTPS** (SEC-23): with a custom domain, setup turns on the zone's "Always Use HTTPS".

## 5. Cloud machine environment

Defined in machine.md §1.4 (names, types, required, secret or not). Summary of names: `LUNAFOLD_ROUTER_URL`,
`LUNAFOLD_MACHINE_TOKEN` (secret) or `LUNAFOLD_ENROLL_CODE`, `ANTHROPIC_API_KEY` (secret, optional: without it Claude
Code signs in by itself, agents.md §3.10; `CLAUDE_CODE_OAUTH_TOKEN` only on a machine from before D-355),
`LUNAFOLD_AGENT_CREDENTIAL_SET_AT`, `LUNAFOLD_PROVIDER`, `LUNAFOLD_IDLE_EXIT`, `LUNAFOLD_DATA`,
`LUNAFOLD_PATH_MODE`, `LUNAFOLD_LOG_LEVEL`, `LUNAFOLD_HOST_NAME` (the server's own name), and for tests only
`LUNAFOLD_ACP_AGENT_COMMAND` (IM-16) and, with `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_SESSIONS`, `LUNAFOLD_BIG_FILES` (§3)
and `LUNAFOLD_AWAKE` (launch.md §2).

## 6. Deployment settings (router, owner-editable)

Stored in the DO; read with `GET /v1/settings`, changed with `PATCH /v1/settings` (files-api.md §14). Sent to devices in
`welcome` and `settings.changed` (stream.md §6).

| Field | Type | Default | Allowed |
|---|---|---|---|
| `mode` | string | `laptop` | `laptop` \| `cloud`: where a new session starts that names no device; a stored `auto` reads as `laptop` (modes.md §1; changed through `PUT /v1/mode`, not PATCH) |
| `pathMode` | string | `mirror` | `mirror` \| `rewrite` (applies at the next machine start) |
| `sessionRecentDays` | integer | §9 | 1–365; kept for older clients, no device reads it (state.md §13.3, D-877) |
| `massDeleteMinFiles` | integer | §9 | 1–100000 |
| `massDeletePercent` | integer | §9 | 1–100 |
| `historyRetentionDays` | integer | §9 | 1–365; a lower value needs a confirmation (below) |
| `webdavLockTimeoutDefaultS` | integer | §9 | 1–`webdavLockTimeoutMaxS` |
| `storageBudgetBytes` | integer | §9 | 1073741824–1099511627776; the most that stored files may take (files-api.md §3.3). On the router's own storage (state.md §2.4) at most `doRoomBytes`: a higher stored value counts and reads as that, and a PATCH above it answers `422 invalid_request` (`reason: "range"`). A stored `storageBudgetOldBytes` counts and reads as the default, unless a PATCH that names this field stored it from D-807 on: every PATCH before stored all settings, the default too. When the record of a deployment with a storage of its own leaves `own` (state.md §2.4), the value goes back to the default in the same transaction |
| `awaitingInputMaxS` | integer | §9 | 60–86400; an unanswered permission/elicitation is cancelled after this (modes.md §11) |
| `turnMaxDurationS` | integer | §9 | 300–86400; a cloud turn running longer is cancelled (modes.md §11) |
| `machineDailyRunMaxS` | integer | §9 | 0 (no limit) or 600–86400; machine run time per UTC day (modes.md §11) |
| `apiSpendDailyMaxUsd` | integer | §9 | 0 (no limit) or 1–10000; reported API cost per UTC day, only for `api_key` billing (modes.md §11) |
| `machineSize` | string | `small` | a `SizeOption.id` (machine.md §2) (changed through `POST /v1/machine/resize`) |
| `machineRegion` | string \| null | the Worker var `FLY_REGION`, else null | Fly region code (informational; setup sets it through `FLY_REGION`, an admin token cannot PATCH settings); null without a Fly machine |
| `newSessionModes` | object: agent kind → agent mode id | absent | the permission mode the page starts New session on, by agent (D-377); an agent that is not named starts on its mode that asks (`default` for Claude). A PATCH changes the agents it names, and `default` removes the entry; an agent that `POST /v1/sessions` does not start is ignored, as an unknown field is. A mode of `NEVER_REMOTE_SESSION_MODES` is refused, but for `OWNER_YES_MODES` while the owner's yes covers them (auth.md §4.5); when it ends, the router removes such an entry. It fills nothing in: a session starts in the mode the page names (files-api.md §10.3) |
| `olderWork` | string | absent (not chosen) | `machines`: what the router has no room for stays on the owner's computers, and the page does not ask about it again (D-809). Each computer, never a server, then stops its agents from deleting old conversations there (agents.md §4.7). A PATCH sets it and cannot take it back; it goes in the transaction in which the record of state.md §2.4 leaves `own` |
| `agents` | [agent kind] | `[]` | the agents that the owner added, the first added first, at most `addedAgentsMax` (D-734). A router from before this decision leaves it out, and nothing can be added there. Claude Code is always there and never in it, and an agent of the person's own file (agent-profiles.md §8) neither. Every device with the capability `agents` installs and runs them (agents.md §3.12). Only `POST` and `DELETE /v1/agents` change it (files-api.md §12.1): a PATCH that names it is refused, since that route asks for no passkey |

**Lowering `historyRetentionDays`** (D-334). With a lower value the next hourly prune deletes every log record older
than the new value, in every namespace (state.md §7.2). The earlier versions and the deleted files of that time cannot
be restored afterwards, and raising the value again brings nothing back. So the router does not save such a change
until the owner has seen what goes:

- When the new value is lower than the stored one and a space holds log records older than the new value,
  `PATCH /v1/settings` saves nothing of the request (no other field either) and answers `422 invalid_request` with
  these `details`:

  | Field | Meaning |
  |---|---|
  | `field`, `reason` | `"historyRetentionDays"`, `"confirmation_required"` |
  | `from`, `to` | the stored and the asked value, in days |
  | `cutoffAt` | records committed before this time go (the time of the request minus `to` days) |
  | `versions` | history entries of the spaces older than `cutoffAt`: one for each path a commit changed |
  | `deletedPaths` | rows of the spaces' deleted lists whose delete is older than `cutoffAt`: they leave the list for good |
  | `oldestAt` | the commit time of the oldest of those records |

- The same request with the query `confirmHistoryRetentionDays=<to>`, the new value once more, is saved. Another
  number there confirms nothing.
- The web page asks before it sends the confirmation. Its question names the two values, `versions`, `deletedPaths`
  and the date of `cutoffAt`, and says that this is deleted for good within the hour and cannot be undone. The button
  that confirms names the act ("Delete older history"), and the other one keeps the stored value.
- A lower value that deletes nothing (no record of a space is older than it) is saved without a question, like a
  higher one. The numbers count the spaces only: the history of the agent namespace is pruned by the same value, and
  no client restores from it.
- The prune runs up to an hour later and deletes what is older than the new value at that time, so slightly more than
  the numbers of the answer.

## 7. Setup outputs (C2 writes, everyone else reads)

| Output | Where | Notes |
|---|---|---|
| R2 bucket `lunafold-<rand6>` | Cloudflare account | `<rand6>` = 6 chars `[a-z0-9]`. None with `LUNAFOLD_STORAGE=do` (§4). |
| Worker `<workerName>` + DO `Control` + assets | Cloudflare | `lunafold-<rand6>` (`--worker-name` for another; the first deployments are called `lunafold`). URL `https://<workerName>.<subdomain>.workers.dev` or custom domain. "The hub in the account" below. |
| The account's `workers.dev` subdomain, only when it has none | Cloudflare | `lunafold-<rand4>` (`--subdomain` for another). All Workers of the account share it, so uninstall leaves it. |
| Worker secrets/vars | Cloudflare | §4. |
| Bootstrap result | router | `deploymentId`, laptop device + token, machine device + token or enrollment code, admin token, the first space. |
| Fly app `lunafold-<rand6>`, machine `lunafold-runner`, volume `lunafold_data` (`flyVolumeSizeGb`) | Fly | machine.md §3; machine created with `skip_launch: true`, then started once per deployed image after its secrets (D-110). |
| Fly app secrets | Fly | `LUNAFOLD_MACHINE_TOKEN`, `ANTHROPIC_API_KEY`, `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`. |
| Own machine: container `lunafold-machine`, volumes `lunafold-data`, `lunafold-home`, `lunafold-users` and `lunafold-work` | owner's Linux host | machine.md §6. |
| `~/.lunafold/config.json` | laptop | §1. |
| ACP adapter `~/.lunafold/agents/claude-agent-acp/<claudeAgentAcpVersion>/` | laptop | agents.md §2.1 (D-111); about 80 MB. |
| Cloudflare's tool `~/.lunafold/tools/wrangler/<wranglerVersion>/`, only by a run that needs Cloudflare | laptop | "Cloudflare's tool" below; about 110 MB. |
| Keychain items (Mac), `~/.lunafold/secrets/device-token` (Linux), Credential Manager (Windows) | laptop | §2. |
| launchd agent `~/Library/LaunchAgents/com.github.hazemdawahi.lunafold.plist` | laptop | Label `com.github.hazemdawahi.lunafold`; runs `lunafold daemon`; `KeepAlive` with `SuccessfulExit` false: launchd starts it again after a crash, and not after `lunafold daemon stop`, which ends with 0 (D-1581). Such a one is still loaded, so setup takes it for running only when `launchctl print` names its `pid`. Before setup starts it anew, and before it takes the agent away, it ends also a program that launchd did not start, with `lunafold daemon stop` (D-1582); logs to `~/.lunafold/logs/`; `EnvironmentVariables`: `PATH` = `~/.lunafold/bin` followed by the owner's clean `PATH` at setup time ("The PATH that stays" below; the daemon finds `claude` and `node` through it), and for each agent whose profile is shown its `home.dirEnv` when the owner has it set (`CLAUDE_CONFIG_DIR`). |
| Lunafold's icon, `lunafold tray --until-eof` | Mac | The daemon starts it and keeps it: "The icon" below. |
| systemd user unit `${XDG_CONFIG_HOME:-~/.config}/systemd/user/lunafold.service` (0644) | Linux computer with a systemd user manager (`systemctl --user show-environment` exits 0 within `setupUserManagerMs`; asked once more with `XDG_RUNTIME_DIR=/run/user/<uid>` when that folder is there and the variable does not name it) | D-187. The text below; then `systemctl --user daemon-reload` and `enable --now lunafold.service`, `restart` when the unit, the binary or the token changed. A daemon that runs without the unit is stopped first, since it holds the lock, and `lunafold daemon start` then waits until the new one answers. `systemctl --user reset-failed lunafold.service` comes before each `enable --now`: after five starts within two minutes systemd starts it no more until then, and `enable --now` ends with 0 all the same (systemd 255). `Restart=on-failure`, as launchd's `SuccessfulExit` false: `lunafold daemon stop` stays stopped, and every text that says "stop" names `lunafold daemon start`. `Environment=PATH=` is quoted, every `%` doubled, and in WSL 2 the `/mnt/*` entries are left out. Each `home.dirEnv` that the launchd agent would carry gets a line of its own. |
| Shell line (Linux without a systemd user manager) | `~/.bashrc` for bash, `${ZDOTDIR:-~}/.zshrc` for zsh; printed for other shells and under `--no-modify-path` | D-187: `case $- in *i*) [ -x "$HOME/.lunafold/bin/lunafold" ] && "$HOME/.lunafold/bin/lunafold" daemon start --quiet >/dev/null 2>&1;; esac # lunafold daemon start (added by lunafold setup)`. Only an interactive shell runs it (bash reads `~/.bashrc` for `ssh host command`, scp and rsync too), both outputs go to `/dev/null`, and its marker is its own, not D-126's PATH marker; uninstall removes it by that marker. Nothing restarts a daemon that crashed until the next terminal opens. D-126's PATH line goes into the same file on every Linux computer: a terminal there opens no login shell. |
| `Run` value `Lunafold` in `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` | Windows PC | D-427: `"<absolute path>\.lunafold\bin\lunafoldw.exe" daemon --supervise`, at most 260 characters (Windows' limit). It starts the supervisor when the user signs in. |
| Scheduled task `Lunafold-<the user's SID>` | Windows PC | D-427: the same command with no trigger, run as the user while signed in, on battery too and with no time limit. Setup runs it once for the first start. When Windows refuses it, there is none and the daemon starts directly (D-860). |
| `Path` in `HKCU\Environment` | Windows PC | D-861: `<absolute path>\.lunafold\bin` first, unless an entry names it already or `--no-modify-path` is given; everything else in it stays. `lunafold startup add` writes this row and the two above, `lunafold startup remove` takes them away, and with the `Run` value what Windows noted when the user switched it off or on (the value `Lunafold` in `HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`). |
| Claude Code hooks | `~/.claude/settings.json` | agents.md §4.2. |
| Passkey registration link + QR | this computer's browser; the terminal where none opens, or on Enter | `https://<host>/setup#code=<setupCode>` (auth.md §3). |

**The icon** (D-1615). On a PC the supervisor starts `lunafold tray --until-eof`, on a Mac the daemon does, since launchd starts nothing but the daemon. Linux has none.

- **When:** the program has the icon in it, and the daemon was not started over SSH. A daemon that starts looks once.
- **How long:** as long as the daemon. The daemon (on a PC the supervisor) holds the icon's input, and `--until-eof` ends the icon at the end of it: also after `kill -9` of the daemon, at an
  update, and with its menu open. So no icon of an older version stays.
- **Never two:** the icon holds a lock on `state/icon` (§1). A second one says `Lunafold's icon is there already.` and exits 3, which nobody takes for
  a person who quit it: it is tried again as after a crash.
- **After a crash** it starts again after `supervisorRestartMinMs`, doubled up to `supervisorRestartMaxMs`. After exit 0 somebody quit it: it stays away until somebody
  types `lunafold tray`, or until the next daemon. The item says so: `Quit (lunafold tray brings it back)`.
- **`lunafold tray`** shows no icon of its own in that terminal. It asks the daemon (`POST /v1/icon`), says `Lunafold brings its icon back.` or `Lunafold's icon is
  there already.`, and ends. So the icon always has the environment and the version of its daemon, and ends with it. Without a daemon it says how to start one. A daemon that was not started at the
  computer's screen has no icon, and the command says that, with the way out.
- **Its environment** is made anew: `HOME`, a `PATH` of the system's own folders, and the user's name, `TMPDIR` and language. A command that an agent typed can have started
  the daemon, and the icon opens the page of the hub with a code.

The unit (D-187):

```ini
[Unit]
Description=Lunafold daemon
Documentation=https://github.com/hazemdawahi/lunafold
StartLimitIntervalSec=120
StartLimitBurst=5

[Service]
Type=simple
ExecStart=%h/.lunafold/bin/lunafold daemon
WorkingDirectory=%h
Environment="PATH=<~/.lunafold/bin, then the owner's clean PATH at setup time>"
Restart=on-failure
RestartSec=5
RestartPreventExitStatus=3
KillMode=process
TimeoutStopSec=45

[Install]
WantedBy=default.target
```

`lunafold daemon` exits with status 3 when another daemon holds `run/daemon.lock`: the unit does not restart it then.
`lunafold daemon start [--quiet]` returns at once when the control socket answers; else it asks the service manager
(macOS: `launchctl kickstart gui/<uid>/com.github.hazemdawahi.lunafold` when the agent's plist is installed; Linux:
`systemctl --user start lunafold.service` when the unit is; Windows: the scheduled task when it is registered, D-427;
when no daemon answers `windowsTaskWaitMs` after that, as if there were no task, D-869),
else it starts `lunafold daemon` itself, in a session of its own, input from `/dev/null`, output appended to
`logs/daemon.out.log`. It waits up to 10 s for the socket; a daemon
that exits with status 3 means one already runs. `--quiet` prints nothing unless the start fails. The user manager
starts with the owner's first session and stops after the last; `loginctl enable-linger` keeps the daemon running
without one. Setup prints that line once, when it writes the unit in a session over SSH and `loginctl show-user <uid>
--property=Linger` says `Linger=no`. Every text that says the daemon is not running names `lunafold daemon start`
(D-187).

**Linux watches only so many folders.** When the linked folder holds more than `fs.inotify.max_user_watches`, setup
prints the one line that raises it, `echo fs.inotify.max_user_watches=<n> | sudo tee /etc/sysctl.d/60-lunafold.conf &&
sudo sysctl --system`, with `setupInotifyWatches` or the next power of two that is enough. It never asks for root itself. A `join` does the same (D-1648).
Of a folder that is still empty it knows only how many files the hub has: with more files than the limit it says `This computer
watches 8,192 folders at most, and ~/dev gets 412,000 files. If they lie in more folders than that, some changes show up late.`

**On a Mac** (D-1648) macOS asks the person before a program may read Documents, Desktop or Downloads. When the linked folder is one of
them or lies in one, `init` and `join` say right before the background program starts: `macOS asks now if Lunafold may open
your Documents folder. Choose Allow, or nothing syncs.` For any other folder they say nothing.

**On Windows** setup puts both programs into `~\.lunafold\bin` (§1), starts the new one once (`lunafold version`), and
later runs `lunafold startup add` and `lunafold daemon start`; the rows above say what they write. An update names a
running program `<name>.old-<n>` and puts the new one in its place; the next supervisor deletes the old one. Uninstall
stops the supervisor and the daemon (`lunafold daemon stop`), has the program take away the hooks and the start
(`lunafold startup remove`), deletes the credential with `cmdkey.exe`, with `--purge` also the keys of agents, and deletes
both programs last, once nothing runs them any more: it waits up to `setupProgramsEndMs`. When one still runs, it names
that, exits with an error, and the same command finishes the rest later. An agent that is open runs `lunafold.exe` too when it has
the tools, so the error says to close every agent. When the program is gone, or Windows does not let
it start, setup takes the start and the `Path` entry away with `reg.exe`, `schtasks.exe` and PowerShell, and names what
stays all the same (D-869).

**An uninstall while a command of another computer runs here** (jobs.md §13) stops before it changes anything, on every system:
`"train.py" still runs on this PC.`, with the way on: `wait for it, or stop it: lunafold stop job_... Then run the same command
again.`, where no line breaks inside `lunafold stop job_...` (code `program_runs`; on a Mac and on Linux `this computer`).
Else the command would end, or go on where nobody could stop it or bring its results home. It asks `lunafold __running`
before its question and once more after the yes, since a start
that waited can begin in between; a program that is gone or does not answer holds nothing up.

### The PATH that stays

`npx` puts the programs of a project first in the `PATH`, and whoever writes that project chose them. So setup leaves
out every `node_modules/.bin`, npx's own cache, npm's `node-gyp-bin`, every entry that is empty or relative, and every
folder inside the linked one: in the `PATH` it writes for the daemon, and when it looks for a program itself (`gh`,
`git`, `ssh`, `npm`, `open`, `systemctl`). D-641.

### The environment of the owner's shell

A command that another computer started here (jobs.md §13.7) runs with the environment of the owner's own terminal. The
daemon has only the `PATH` of setup time, so conda, nvm and `CUDA_HOME` are not in it. The daemon runs, once:

```sh
"$SHELL" -i -l -c '"<~/.lunafold/bin/lunafold>" __env <marker>'
```

- The shell is `SHELL`, else the one of the user's account. `-i`, because the start files of many systems stop in a shell that
  is not interactive. It has a session of its own and no terminal, its input is `/dev/null`, and it and what it started end
  after `runShellEnvMs`.
- `__env` prints its environment as one JSON text between two lines with `<marker>`, which is new each time. Everything else
  that comes, a greeting too, is thrown away and logged nowhere.
- **Kept in memory only,** never in a file, a log or a message. Taken again when a start file of the shell (zsh, bash, fish, and
  those in `/etc`) changed, or after `runShellEnvKeepMs`.
- `LUNAFOLD_*` goes out of it, and what a kept command never gets (jobs.md §4).
- **What looks like a secret in it is masked** in the output of every job of this computer (jobs.md §6), such as `HF_TOKEN`: a
  command that prints its environment must not send the owner's keys to the router and to an agent. A new daemon asks the
  shell at once when such a command still runs.
- When it fails the daemon's own environment is taken, and the job's output says so in its first line.

**On Windows** no shell and no profile is started. For each start the daemon asks Windows for the environment that a new terminal
of the signed-in person gets (`CreateEnvironmentBlock` with the daemon's own token, nothing inherited), so a program that he
installed a minute ago is found. It is kept nowhere. What goes out of it and what happens when it fails is as above; the
names of variables count in any letters. What Lunafold starts there for a command: `lunafold.exe` of `~\.lunafold\bin`, by
the name `lunafold-sh`, as its keeper (jobs.md §4), and below it `%SystemRoot%\System32\cmd.exe`, both without a window (D-1141).

### Lunafold's tools in an agent

`lunafold hooks install`, which `init` and `join` run, writes the entry `lunafold` (the full path of `~/.lunafold/bin/lunafold`,
argument `mcp`) into the settings of an agent that is there: `mcpServers` in `~/.claude.json` or the one of
`CLAUDE_CONFIG_DIR`, `[mcp_servers.lunafold]` in `~/.codex/config.toml` or the one of `CODEX_HOME`. **Only an agent that a
person saw ask before `run`,** with the machine and the command in the question, gets it: `app/internal/agents/toolentry` has the
one list. An agent that is not in the list has its file neither opened nor written. Only this key changes: comments, order,
indent, line ends and mode stay, by a new file and a rename. A file that does not parse, and an entry `lunafold` whose command
is not Lunafold's, stay with one line. `hooks uninstall` takes out only Lunafold's own. No permission is ever written.

**The line that a person types.** The list is empty, so no agent gets the entry by itself. The agent's own command writes it
(`toolServer` in its profile, D-1498):

| Agent | Its command | To add the tools | To take them away |
|---|---|---|---|
| Claude Code | `claude` | `claude mcp add --scope user lunafold -- <program> mcp` | `claude mcp remove --scope user lunafold` |
| Codex | `codex` | `codex mcp add lunafold -- <program> mcp` | `codex mcp remove lunafold` |

`<program>` is the whole path, as it is typed: `~/.lunafold/bin/lunafold`, and on a Windows PC the full path of
`lunafold.exe`, in quotes where it holds more than plain letters. An agent that an editor or the Dock starts can have
another `PATH`, so the bare name is not enough. Setup's last lines, the end of an uninstall and `lunafold help` say the line
of each of these agents whose command is on the `PATH`, one line for each. They only look for the program: they start no
agent, and neither read nor write its settings. `lunafold help` says them only where `<program>` is there. In WSL2 the `PATH`
also has the folders of Windows, `/mnt/<letter>/...`. An agent that is there does not count: its settings lie in Windows, where
`<program>` leads nowhere.

### Cloudflare's tool

wrangler is not in the npm package (D-917). The package holds its exact version with a lockfile, `assets/wrangler/`, and
a run that needs Cloudflare installs it from there and starts it from `~/.lunafold/tools/wrangler/<wranglerVersion>/`.

- **What is installed** (D-918): `npm ci --omit=dev --ignore-scripts` of that lockfile, checked by npm against its
  hashes. Two packages that only `wrangler dev` needs, `workerd` and `sharp`, are small stand-ins that lie beside the
  lockfile. esbuild's program for this computer comes with it: `wrangler deploy` does not start without it. npm is the
  one on the `PATH`, else the one whose `npx` started setup (`npm_execpath`), for Claude's adapter too. Both installs
  give npm `UV_THREADPOOL_SIZE=<setupNpmThreads>` (D-1124).
- **The owner's npm settings** (D-919): from npm's user and global settings files and the `npm_config_*` variables hold
  `registry`, `proxy`, `https-proxy`, `noproxy`, `cafile`, `ca` and `strict-ssl`, and, for a registry that is not npm's
  own, its sign-in lines (`//<host>/<path>/:...`), also those of the project that he stands in: npx hands on a project's
  registry, but not its sign-in. They go to npm in a file of mode 0600 in a temporary folder that is deleted with it,
  with the variables that these lines name. The variables for a proxy and for certificates hold as for Claude's adapter
  (agents.md §2.1), for the tool itself too. Nothing else of the owner's npm reaches this install.
- **When** (D-920): behind the screen, as soon as a run knows that it needs Cloudflare: at once when the record holds no
  hub of this computer or with `--recover`, at once in a `join` without a line, else when the hub needs an upload. The
  sign-in waits for it before it says that the browser opens, and the line says how much it loads: "Getting Cloudflare's
  sign-in ready (17 MB)". That is the size of this `wranglerVersion` (D-918), and a new version brings its own.
  Claude's adapter loads after it and after Lunafold's program, so it takes nothing of a slow line from what the person
  waits for. A computer that is set up and up to date, `add`, `join` with a line, `init --adapter`, `uninstall` and
  `--dry-run` load nothing.
- **A registry that fails or is silent** (D-920): npm's pauses between its tries are `reconnectBaseMs` and
  `reconnectFactor`. While npm waits for the registry and nothing comes, the line says from `setupHelpAfterMs` on which
  registry does not answer, and after `setupHttpTimeoutMs` setup ends that npm. An install that takes longer than
  `setupToolTimeoutMs` has failed. A second try comes by itself; then the run stops with one line that says why and what
  helps.
- **Once for each version** (D-921): it is built beside its place, marked with the hash of its files and renamed. A run
  that needs it asks the one that is there, and its esbuild, for their version, and installs it again when one of them
  does not answer right. Older versions go once the new one answers. When a call of the tool fails and neither
  Cloudflare nor the network was the reason, the mark goes, so the next run installs it again.
- **Uninstall** removes `~/.lunafold/tools/`. So does a `join` whose request gets no yes, when that run brought it, once
  its sign-in has ended. A `join` that stops before its request keeps it for the next try and says nothing of it.

### The hub in the account

Setup asks nothing about the Cloudflare account, the names or the hub (D-636, D-637).

- **The account:** `--account-id`; else the one of this computer's record; else the only one that the sign-in opens;
  else the one that Cloudflare named after the sign-in's email (`<email>'s Account`); else the first. When there are
  several, the line that names it also names `--account-id`. The last two are a guess until something is made there.
- **A Worker is a hub** only when its variables hold `LUNAFOLD_ORIGIN` with an address, `https://<host>` (`GET
  /accounts/{account_id}/workers/workers` lists all, `.../workers/scripts/{script_name}/settings` gives one's
  variables). Any other Worker is never touched, whatever its name: a name that is taken is drawn again.
- **Where setup looks for hubs:** at every Worker of the account it took. When that account was a guess, `init` looks in
  the others that the sign-in opens too, at the Workers with a name that setup gives (`lunafold`, `lunafold-<rand6>`),
  and `--recover` at all of theirs. Of an account that it may not look into it says nothing.
- **A hub that this computer's record does not know:** setup stops before it makes anything. It says the workspace, the
  computer that made it (`LUNAFOLD_WORKSPACE`, `LUNAFOLD_MADE_ON`; without them the address) and the day, and the ways
  on. `init --recover` takes the hub back: its name, address and storage come from the Worker, every token is new, no
  passkey is left, and every other device has to be connected again (auth.md §6). `init --new` makes a second, separate
  hub. Setup never does either by itself. When Cloudflare does not say what a Worker with a name of Lunafold's is, setup
  stops too: "run the same command again. Only if you know that it is no hub of yours: `npx lunafold init --new`". A hub from
  before the lists of machines is said after all of these (trust.md §20, D-1768). It looks a second time right before the first upload, at the Workers that are new since: two computers that
  are set up at the same time would make two hubs.
  Both can still find nothing, because an upload takes some seconds (D-1120). So a run that has just made its first hub looks a
  third time, after the upload and before `POST /v1/bootstrap` (D-1658). The hub that Cloudflare made first stays; in the same moment
  the one with the smaller name. The run of the other one deletes its own hub, which nobody can have begun with, and joins the first
  in the same run. It waits for one that is still filled, a few times `setupRouterHealthAskMs`. When Cloudflare does not say when they were made, when there are
  more than two, or when the hub is there after the deletion, nothing is deleted: `two_hubs`, "There are two hubs in your account now", with
  `npx lunafold join <address>`. With `--new` it does not look.
- **A name with nothing in it** (Cloudflare's code 10222, "This Worker has no versions") is what an upload leaves that
  was cut before its end. It is no hub. Setup fills only one that this computer began itself: its record keeps the name
  and the account of each first upload (`begun`), from right before the upload until the hub is found whole. They stay
  there also when the computer then joins a hub, takes another account or is given another name. `init` takes a drawn one
  of its account again before it draws a new name, and no look stops at one of them.
  Every other one with a name that setup gives, and younger than `setupUploadMs`, can be another computer's upload that
  runs right now. That is a stop with words of its own, for `join` only when no hub fits: "Another computer may be
  making a hub in this account right now.", why: "<name> is there with nothing in it yet.", and the way on: "wait <n>
  minutes, then run the same command again.", where `n` is what is left of `setupUploadMs`, at least 1. An older one is
  passed. `init --new` does not wait for it.
  **A name that `--worker-name` gives** somebody else can have given too, on another computer or to a Worker of his own. So
  setup asks for it by itself, before it makes anything and again right before the upload, with `--new` too. When it is
  there with nothing in it and was not begun here, that is the same stop while it is young. An older one, or one with
  something in it, is taken: "Your Cloudflare account has something else named <name>." Setup fills neither.
- **A new address** (D-1122): setup asks a new hub's address for the first time `setupNewAddressMs` after it gave the
  account its name at workers.dev, then at least every `setupRouterHealthAskMs`.
- **After Allow** (D-1122) setup asks who is signed in up to `setupHttpAttempts` times. A call that fails costs no second
  Allow. After the last one it says "Cloudflare did not answer.", with the words of Cloudflare's tool, and "look at your
  network, then press Enter.". Enter asks again, and Cloudflare's page opens only when nobody is signed in any more. An
  error with a code of Cloudflare's is an answer: "The Cloudflare sign-in did not work.", and Enter opens the page.
- **A used-up day** (files-api.md §3.3, D-1121) ends every wait of setup, also the one for the yes of a `join` and the one
  for the first passkey, with one line: "Your hub rests: Cloudflare's limit for today is reached.", and "after 16:00, run
  the same command again.", with `resetAt` by this computer's clock, and its day where that is not today: "after 01:00
  tomorrow". A `resetAt` that is more than `restsClockSlackMs` ago, or further ahead than a day and that, counts as none:
  then it is the next 00:00 UTC. A spending limit has no time: "The spending limit that you set at Cloudflare is
  reached.", and "raise it there, then run the same command again. It goes on from here." The line of a `join` is over
  when its hub goes on, so there both end with "make a new line on your dashboard, under Add a computer." Setup makes no
  new upload for either.
- **Which hub `--recover` takes:** the one that `--worker-name` names, else the only one. When the account was a guess,
  it is the only one of all these accounts, and it lies in the one named after the sign-in's email. Else setup stops
  with the command for each: a hub in another account can be somebody else's, and a recovery signs its devices out.
- **A hub is this computer's** by a name that setup drew: the one of its bucket, or without a bucket its own. A name that
  `--worker-name` gave proves nothing. So a run that was cut goes on with the hub it uploaded only when that one has the
  recorded bucket, or its own storage and a drawn name; setup deploys no other one, and uninstall names only a hub that
  this computer uploaded or took back. A hub of its record that names no version, while the record has no list, is from before
  the lists: no run uploads to it, whatever it asks for (trust.md §20, D-1768). Any other one, such as a hub that got another bucket by hand (D-353), has to
  answer `GET /v1/status` to this computer's token. A cut first run with `--worker-name` and without a bucket goes on
  with `--recover`: a router that was never set up has nothing to recover, so setup finishes it as a new one.
- **A hub that is gone** (its Worker was deleted, or is another one now): setup stops, and never makes a new one in its
  place while this computer still syncs with it. After an uninstall `init` says so and makes a new one. A computer that joined
  the hub hears it once the hub counts as gone (§3): `Your hub does not answer at its address any more: https://<host>`, with `if you
  deleted it at Cloudflare: npx lunafold uninstall, then npx lunafold. Your files stay.` After that uninstall `npx lunafold` finds no
  hub in the account, forgets the old one, and names `npx lunafold init`, which makes a new one: the sign-in can be in another account.
- **`--new` where this computer has a hub** is a stop until an uninstall. A cut run of `--new` goes on with its own.
- **A bucket that is gone** under a hub that is there held its files: setup stops, says so, and never makes an empty one
  in its place. The way on is an uninstall, then `init --new`.
- **A deployment that exists** keeps its name, its address, its storage and its plan.
- **Which hub `join` takes:** the one whose `LUNAFOLD_WORKSPACE` is the name it was given, whatever its case, spaces
  and dashes, or whose `LUNAFOLD_ORIGIN` is the address; without either the only one. When none fits, or several do, it
  stops and names each with its computer, its day and its command. It asks nothing, takes no second best, and changes no
  hub. It writes one secret there, `LUNAFOLD_JOIN_SHA256`, and Cloudflare starts the Worker anew for it: a page or a
  computer may lose its connection for a moment and takes it up by itself.

### What `npx lunafold` does when the program cannot ask the hub

On a computer that is set up or joined, setup asks `lunafold first-look --hub` (architecture.md §4.2) first. It does the same with
each answer on the computer that made the hub and on one that joined (D-1646), and also after an uninstall:

| Exit | What it means | What setup does |
| --- | --- | --- |
| 0 | the hub answered; a token that was lost is made anew | goes on without a word. Where the hub does not see this computer, the background program is started again |
| 1 | no answer | goes on, and says so where the run needs the hub |
| 3 | the hub or this computer does not know it any more: it was removed, or its day key or its list is gone | `This computer was signed out of <workspace>. It joins again.`, and the join in the same run (trust.md §15): another computer's yes, or the recovery code |
| 4 | the place of the key is locked or refuses | `key_locked`: a stop that makes nothing anew and deletes nothing. A Mac over SSH: "the Keychain is locked, as it is over SSH.", and the same command in a window on the computer itself. A Mac else: open Keychain Access and unlock the keychain `login`, with the old password after a new one. Else `lunafold doctor`. On Linux setup first takes the rights of other users off the file of the key and its folder, and says so with `lunafold remove`, for whoever does not trust them |
| 5 | this disk is a copy of a machine that goes on | `Another computer with this one's key is connected as <name>. This Mac joins as a computer of its own, and the other one stays as it is. Not yours? Type on another computer: lunafold remove "<name>"`, and the join in the same run |
| 6 | the hub is gone (§3) | "A hub that is gone" above |

A join from here keeps the linked folder and every file in it, and makes no second device when it is cut and run again. None of these
names `--recover`: that is for a person with neither another computer nor the recovery code, and only the stop for a hub that the
record does not know says so ("Neither another computer in it nor your recovery code?"). When the hub answers setup but the program could
not ask it twice, that is `hub_unasked`, with `lunafold doctor`.

**The record stays as it was until the computer is in** (D-1656). The join works on a copy of `setup-state.json`, and only the program and Cloudflare's
tool are noted before, and right before the program asks that it does (`comesIn`): after a cut in or behind the yes the record still names the machine that this
computer was, so the next run asks once more, and the program has it in without a second yes. So after a cut, a no or a wrong account the next run asks the same hub again, and never makes a second one. An
account without the hub is `hub_not_found`, with the name of that account and the address of the hub. An agent that types the command (§7, trust.md §19) gets
no join and no page of Cloudflare: exit 2, and the command for a terminal of the person's own.

**The folder of a hub that this computer left** stands in the record after an uninstall without `--purge`. When the computer comes into another hub, and that very folder
is still there, setup asks once: "Use ~/dev again, the folder that was linked here before? Nothing in it is deleted, and files that differ
are kept twice." After a yes, and with `--folder ~/dev`, it is linked with all that is in it. After a no the workspace gets a new folder, and setup says "~/dev is
not linked any more. It stays as it is."

### Who looks after the hub

Any computer of the list (D-1645): the one that made it can be sold, lost or broken. On a computer that joined, `npx lunafold` first
puts the computer itself in order. Then it looks at the hub's own answer:

- **When it has something to do:** the hub runs an older version than this package, or does not find its files (`wrongDeploy`), or the
  run has a `--storage` or `--plan` that the hub does not have. `--domain` with another address is a stop, as on the first computer.
- **It says so and asks once:** "Your hub runs Lunafold 0.4.0, and this computer runs 0.5.0.", "Update it now? You sign in to Cloudflare."
  After a no: "It stays as it is. To update it later, run `npx lunafold`." Without a terminal, or typed by an agent: "To update
  your hub, run `npx lunafold` in a terminal of your own." Both exit 0, and the folder goes on syncing.
- **A build from source** (`--dev`, D-1768) does not ask that because of its version: it knows no image for the hub's servers. It says "Your hub
  runs Lunafold 0.4.0, and it stays so: a build from source updates it only on the computer that made it." and leaves the hub alone, also with
  `--storage` or `--plan`, since every upload brings its version (D-1764). A hub that does not find its files is offered one all the same. Its own version is the one of
  the newest release tag before its code, which `setup/scripts/from-source.mjs` notes in `setup/source-version`; without one, or
  when setup/package.json is ahead of it, it is that of setup/package.json.
- **Which Worker:** after the sign-in, the one whose `LUNAFOLD_ORIGIN` is this computer's `router_url` and that is served there: at
  `<worker>.<name>.workers.dev` with the name of that account, or at a domain whose zone is in it. The hub also has to name the same
  `deploymentId` to this computer's own token. Else nothing is touched: `hub_not_here`, "This Cloudflare account does not have your hub:
  https://<host>". Two that seem to be served there, as at a domain of one's own, are `hub_twice`, with both names.
- **The upload** is the one of the computer that made the hub, and every secret stays. What it needs is read each time and not kept here:

  | Of the record | From |
  | --- | --- |
  | account, the Worker's name | the look into the account |
  | plan, servers of the hub's own, the workspace's name, `LUNAFOLD_MADE_ON` | the Worker's variables |
  | storage and bucket | its bindings and the hub's `GET /v1/status` |
  | secrets, S3 keys too | they stay in the Worker; an upload does not name them |
  | the image and the sum of the installer | this package |

  Only the name of a bucket that this run began is written down (`bucket`), until the upload is there.
- **Two at once:** the hub is asked again after the sign-in. Right before each upload of a hub that is there, on every computer and with `--recover` too, setup
  reads `LUNAFOLD_HUB_VERSION` at Cloudflare (D-1657). The same version is nothing to do. When it is newer than the package by then, setup stops with
  `package_older`; with `--recover` it names the line that deletes the hub as well. Only where Cloudflare gives no settings the hub's own answer counts, and when that is silent too,
  or the record has no list yet, setup stops with `hub_silent`; with `--recover` only the list counts then (D-1764). What `package_older` names is `npx lunafold@latest`; for a version with a `-`, which npm
  does not have, the page with the releases; and for a build from source `git pull` and `from-source.mjs` in its folder. `--recover` never asks the hub: it can be in wrong hands. Of what a hub says as its version only a whole version is shown.

### A command that setup does not have

After `npm install -g` the package's own `lunafold` can stand on the PATH before the program's, as with nvm. So a first word that is no
command of setup (`init`, `join`, `add`, `uninstall`, or an address with `@`) goes to the installed program, by its full path, with the same words,
the same terminal and its exit status (D-1768). `help` goes there too where a program is installed: that page lists what a person types
every day, and setup's own is `npx lunafold --help`. Ctrl-C is the program's: setup waits for its end. A stop from outside is handed on. A signal that ended the
program is 128 and its number. Where no program is installed it is a wrong command line (exit 2): "Setup has no command status, and Lunafold
is not set up on this computer yet.", with `npx lunafold`. `help` with more words, such as `help run`, says only the second half there.

### What uninstall says

`npx lunafold uninstall` changes nothing in the cloud and does not tell the hub. So it says what stays (D-1123):

- **Before the question,** when the hub answers: each command of this computer that still runs on another machine, and each whose results
  are only there, by name, and that `lunafold jobs` shows how they come home. The person can go on. With `--purge` on the only computer of the
  hub also: "This is the only computer of your hub. Afterwards only your recovery code opens it again, with the .env values in it."
- **The access.** Where the hub made this computer a device: "Your hub still lets this Mac in. To end that, run this on another computer of yours:
  `lunafold remove "<its name>"`". Where `--purge` took all of its keys away (Windows) it begins with "Your hub still lists this PC." Without
  `--purge` the keys in `state/trust/` stay, and with them it gets a new token (trust.md §10.2): "Until then the keys that stay in ~/.lunafold are
  enough to get in. `npx lunafold uninstall --purge` removes them." A hub that is gone (exit 6) or does not know this computer (exit 3) gets neither this line nor "Your hub stays".
- **Another account.** Without `--purge` the record stays, and `npx lunafold` goes back into the same hub: "To set up in another Cloudflare account
  instead: `npx lunafold init --new`."
- **A server's lines** begin with what is only there, before the first one that takes something away: "some files are only there, such as results that
  Git ignores, and they are gone after these lines. Copy what you need first:", with `docker cp` for `/Users` and `/work`.
- **The hooks.** It asks the program to take them out only where some can be: the settings or the record say so, or the
  program ran in the background. Else it says nothing of hooks.
- **The tools that a person gave an agent** (D-1499). For each agent whose command is on the `PATH`: "If you gave Claude Code
  Lunafold's tools, take them away: `claude mcp remove --scope user lunafold`". Without the program the entry leads nowhere.
- **A cut upload.** Each name that the record keeps because its upload began here and was never heard to end (`begun`,
  above), also on a computer that joined a hub since: "The upload of your hub was cut. Its name can still be in your
  Cloudflare account. If no other computer uses it, delete it:", with the line that deletes it, in the account of that
  upload. One that `--worker-name` gave can be somebody else's by now, so it has no such line: "The upload of your hub was
  cut. The name <name> can still be in your Cloudflare account. Look at what it is before you delete it."
- **Texts that a change of another machine replaced** (D-1647). `~/.lunafold/kept/files` can hold the only copy of a text, so `--purge`
  leaves it when a file is in it. The question says so: "and all of ~/.lunafold but the 3 files in ~/.lunafold/kept/files?" After it: "The 3
  files in ~/.lunafold/kept/files stay: another machine's version took their place, and the text may stand nowhere else. Look at them,
  then delete that folder by hand." An uninstall without `--purge` that names it says "but not the 3 files in ~/.lunafold/kept/files".
- **A link.** Uninstall looks at each step from `~/.lunafold` down before it deletes. A link that it was to delete goes by itself. What lies behind a link stays, also when
  `~/.lunafold`, `kept` or `kept/files` is the link: "~/.lunafold is a link to another folder, so what is in it stays."
- **The line that deletes the hub** comes after one sentence: "Cloudflare asks you to sign in again for it. It may warn of
  containers: Lunafold made none."
- **The address.** "Your account keeps its address <name>.workers.dev. It is free.", only where setup gave the account that
  name.

### The last lines

Setup says "Full moon: setup is done." only when all of this is true (D-646): a passkey exists, the linked folder is
there, an agent is here and signed in or does not say whether it is, Claude's adapter and the hooks are in place, and the
hub shows this computer online within `setupHelloWaitMs` after the program was started. Else it says "Almost done:" with
the first of these that is missing and its one way on, and never the word done. It exits 1 when no passkey exists, else
0. The line below names what setup added on this computer, and that `npx lunafold uninstall` removes it; the last one
says what comes next: after `init` "Next: work in ~/dev as always. It syncs by itself.", after `join` "Next: `cd ~/dev`
and go on where you stopped.", each with the linked folder. With sessions of our own (§3) the last one of `init` says how
the first message is sent.

For each agent of "Lunafold's tools in an agent" whose command is on the `PATH`, and that has no entry from setup, `init` and
`join` say one line before the last one: "Let Claude Code use your other machines: `claude mcp add --scope user lunafold --
~/.lunafold/bin/lunafold mcp`" (D-1498).

Where other computers may start commands here (§1, `runJobs`), one line says `Your other computers can run commands here.` On a
Windows PC two sentences more: `While this PC sleeps they cannot. Set it to never sleep while plugged in: Settings, System,
Power.` Lunafold neither reads nor changes that setting.

**Without sessions of our own** (§3, D-1090) setup leaves the agent's steps out, in `init`, `join`, `add` and in a run
on a computer that is set up: it installs no adapter, asks for no sign-in, here or on a server, and takes no key of an
agent. `init --adapter` and `add --key` are unknown options. An agent that is missing, too old or signed out then keeps
the moon from nothing, but the folder, the hooks, the passkey and the hub's sight of this computer still do. The hooks
are installed also where Claude Code is not there yet. An own server that `init` looks after is set up and updated as
ever, without its sign-in.

`join` follows the same rule (D-1123): "Full moon: this computer is in <workspace>." when every part is in place and the hub
shows this computer online within `setupHelloWaitMs`. Else it says "Almost done:" with what is missing and its way on. For
the hub that is the line of `init`.

On a used-up day (D-1121) the last lines of both are "Almost done: your hub rests: Cloudflare's limit for today is
reached.", and "Next: wait until 16:00. It goes on by itself then."

A `join` on a computer that is in already looks at the hub too: "This computer is in <workspace> already. Nothing to do."
only when the hub shows it online, for which it waits as long. Else the same "Almost done:" and "Next:" follow the first
sentence, and it exits 0. A hub that gives no answer for another reason "does not answer right now".

The record keeps that these lines are due from the moment the program in the background starts until they are said. When
a run was cut in between, the next one says them. After that a run on this computer says in one line that Lunafold is set
up here, or what is missing. A dry run says that nothing was changed, in place of all this.

### The linked folder

A workspace is one folder, and setup can find it without a question (D-638). `--folder` wins, then the folder of the
deployment that this computer set up, then this rule, which `lunafold first-look` answers (architecture.md §4.2):

1. **In a repository** that may be linked: the folder strictly below the home folder that holds it and at least one more
   project where the owner used an agent. Of several the one with the most such projects, of equal ones the deepest.
   When there is none: the repository.
2. **In any other folder** that may be linked: that folder.
3. **In the home folder**, or in one that may not be linked, the first of these that is there:
   - The folder that holds the most projects where the owner used an agent; of those that hold the same projects the
     deepest, of others with as many the one used last. One of these projects has to be a repository, or the folder has
     to lie in one of the next point: where an agent only answered questions, they can have been about private things.
   - The one with the most repositories: of `~/dev`, `~/code`, `~/projects`, `~/src`, `~/Developer`, `~/repos`, `~/git`
     and `~/work`, in large letters too, and of the folder that a Linux desktop made for projects (`XDG_PROJECTS_DIR`).
   - The one of the first point without its last condition.
   - `~/my-workspace`, which setup makes when it is not there (`~/my-workspace-2` and so on, when that one may not be
     linked).

A project here is a repository, or a folder outside of one where a session was started. A submodule counts with the
repository around it, and a worktree with its own: when the two lie beside each other, the folder that holds both stands
for the repository, since git needs both. A repository whose root is the home folder counts as none. When it is not the
folder the owner is in, the line that names the folder also says why. The number in that line counts what syncs as one,
plain folders too (`first-look --projects`, architecture.md §4.2).

**Another folder** (D-642). In a terminal the key `f` takes another path, from that line on until a passkey exists: the
program that sends files does not run before (architecture.md §3.5). When the hub is there already, setup gives its
workspace the new folder's name (`PATCH /v1/spaces/{spaceId}`), writes the new path into `config.json` and uploads the
hub's `LUNAFOLD_WORKSPACE` again. A folder that setup had made goes away again when it is empty. The next run after a cut
takes `--folder` and `f` as long as no passkey was made and the program in the background has never run here. After that
the folder stays, and both say how another folder gets a hub of its own: an uninstall, then `init --new --folder`.

**On a computer that joins** (D-725) the folder lies at the same place below the home folder as on the computer that
made the deployment (`JoinDeviceResponse.place`), else at `~/<workspace's name>`. `--folder` wins.

- What is there stays as it is. Where a folder holds anything or cannot be read, or something is no folder, the
  workspace goes beside it (`~/dev-2`, `~/dev-3`). Where iCloud Drive has the place, or the rule below refuses it, it
  goes to `~/<workspace's name>`. One line says the first reason and where it goes. With `--folder` each of these is a
  stop.
- An empty folder is taken, and so is one with the Finder's `.DS_Store` alone. A folder is made first and asked about
  then, and taken away again when it is refused.
- A run that was cut, and a computer that was taken off this workspace and joins it again, get back the folder they had.
  It is known by its path, its inode and the time it was made: another folder at that path is one that holds something.
  A computer that joins another deployment does not get it.
- A computer that is in already hears that from `join`, in one line. When its folder is gone the line says so, and the
  way out: an empty folder at that path gets the files again (state.md §9).

**Never linked**, asked of the path and of the place a link leads to (`FolderRefusal`):

| Why | Which |
|---|---|
| `home` | the home folder and every folder above it: it holds the owner's keys and sign-ins |
| `agent_settings` | a folder that is, holds or lies in the settings folder of an agent (`home` in its profile) |
| `hidden` | a hidden folder of the home folder, `~/.lunafold` too |
| `library` | macOS: `~/Library`, but for a folder inside iCloud Drive |
| `whole` | a folder with a person's things of all kinds; a folder inside it may be linked. `~/Documents`, `~/Desktop`, `~/Downloads`, `~/Pictures`, `~/Music`, `~/Movies`, `~/Videos` and `~/Public`; every folder that a Linux desktop names in `${XDG_CONFIG_HOME:-~/.config}/user-dirs.dirs`, but for `XDG_PROJECTS_DIR`; and one that a cloud's program syncs, by its name in the home folder: Dropbox, OneDrive, Google Drive, My Drive (in one of these too), Nextcloud, ownCloud, Sync, MEGA, pCloudDrive, Insync, Proton Drive, Box, also with a word behind it (`OneDrive - Acme`) |
| `temporary` | the system's temporary folders and all in them |
| `disk` | a file system that D-190 refuses |
| `not_yours` | a folder that this user may not read and write |
| `not_a_folder`, `missing` | |

**iCloud Drive** syncs the same files and can take them off the disk. A folder in it is linked only when the owner names
it, and one line says so.

**The size** does not matter for the choice of the folder: nothing goes up past `storageBudgetBytes` without the owner's own
change of it, and what has no room waits on the computer, project by project, the one used last first (state.md §2.5,
D-807). Before the first upload setup says what fits, and asks when not everything does (state.md §2.6). Where nobody can
be asked, `--keep-here <name>` and `--send-what-fits` are the answers, for `init` and for `join`. On Linux setup counts
the folders that would sync, since the system watches each by itself, and says when its limit is lower.

## 8. Naming of plan caps

`plan` = `free` or `paid` (Cloudflare Workers plan). Rows in §9 with a value in the "Free" column use that value when
`LUNAFOLD_PLAN=free`. The router reports the effective caps as `Caps` in `GET /v1/status` and `welcome`:
`{ "plan": "free"|"paid", "webdavPutMaxBytes": int, "downloadMaxChunkReads": int, "zipMaxChunkReads": int,
"blobBatchMaxCount": int, "blobMissingQueryMax": int, "workerCpuMs": int }`.
On the router's own storage (state.md §2.4) a chunk takes `chunkMaxBytes / doPieceMaxBytes` calls, so
`downloadMaxChunkReads` is reported and enforced divided by that number: 225 on Free. While the files are in both places
a chunk takes one call more, for the bucket: 180 on Free, 9000 on Paid. Devices hear the change with `settings.changed`.
A zip is counted by the calls it takes (files-api.md §9.2).

## 9. Defaults (the one table)

"Kind": **L** = Lunafold default (code constant), **S** = owner setting (§6), **O** = laptop-overridable (§1
`overrides`), **P** = platform limit (fact, not configurable; source cited). Units are in the name suffix: `Ms`
milliseconds, `S` seconds, `Days`, `Hours`, `Bytes`, `Mb` (MiB), `Gb` (decimal GB for Fly volumes). Where "Free" is empty,
the value is the same on both plans. "Used by" names who builds with it: A1 to C2 are the parts of README.md §5, and S2 to S5
and B those of trust.md §9.

| Group | Name | Value | Free | Kind | Used by | Source / note |
|---|---|---|---|---|---|---|
| presence | `deviceHeartbeatIntervalMs` | 10000 | | L | A3 | DESIGN §15 |
| presence | `viewerHeartbeatIntervalMs` | 25000 | | L | B2 | auto-response, costs nothing |
| presence | `offlineAfterMs` | 30000 | | L | B1 | DESIGN §15 |
| presence | `duplicateCheckMs` | 15000 | | L | B1 | a `hello` from another system than the device's connected one waits this long for a sign of life of the older connection: a heartbeat and a half (modes.md §2, D-403) |
| presence | `newcomersMax` | 8 | | L | B1 | how many processes of other systems the router remembers per device while two computers may share its identity: the servers made from one disk at a time (modes.md §2, D-403) |
| presence | `wsCloseGraceMs` | 20000 | | L | B1 | DESIGN §15 |
| presence | `presenceCheckIntervalMs` | 10000 | | L | B1 | minimum spacing of DO alarms; the alarm is set to the earliest stored deadline (stream.md §2.6), never later than this while any lease exists or any session needs a runner, the waits apart that modes.md §5.1 names (D-453) |
| presence | `deviceStatusMinIntervalMs` | 5000 | | L | A3 | min gap between `device.status` messages |
| presence | `deviceStatusIdleIntervalMs` | 300000 | | L | A3 | `device.status` of a machine without a lease (stream.md §7.6, D-612) |
| presence | `deviceCountsIntervalMs` | 15000 | | L | A3 | min gap between reports in which only counts moved (stream.md §7.6, D-683) |
| presence | `deviceReportStaleMs` | 90000 | | L | B1 | a report this old no longer says that a device is in sync; for a machine without a lease this comes on top of `deviceStatusIdleIntervalMs` (files-api.md §12, D-682) |
| presence | `deviceReportSaveIntervalMs` | 60000 | | L | B1 | the router stores a report in which only counts moved at most this often (stream.md §7.6, D-683) |
| presence | `deviceSeenSaveIntervalMs` | 3600000 | | L | B1 | and one without anything new at most this often, for the time the device was last seen (D-683) |
| presence | `deviceAgentsMax` | 16 | | L | B1 | agents that the router keeps of a device's `hello` or `device.status` (files-api.md §12, D-611) |
| presence | `deviceWarningsMaxBytes` | 32768 | | L | B1 | the warnings of one device that the router keeps and shows, as JSON (files-api.md §12, D-611) |
| websocket | `wsMessageMaxBytes` | 1048576 | | L | all | DESIGN §8 (platform max 33554432) |
| websocket | `wsMaxInFlight` | 8 | | L | A3 | unacked device→router messages |
| websocket | `ackTimeoutMs` | 15000 | | L | A3, B1 | no ack → resend after reconnect |
| websocket | `reconnectBaseMs` | 1000 | | L | A1, A3, B2 | full-jitter backoff (A1's retry of a failed sync round: no jitter) |
| websocket | `reconnectFactor` | 2 | | L | A1, A3, B2 | |
| websocket | `reconnectMaxMs` | 30000 | | L | A1, A3, B2 | |
| websocket | `hubGoneAfterMs` | 600000 | | L | A3 | 10 minutes: only Cloudflare answers at the hub's address for this long, then the hub counts as gone (§3) |
| websocket | `reconnectResetAfterMs` | 60000 | | L | A3, B2 | a connection that lived this long resets the backoff |
| websocket | `viewerSocketsMax` | 32 | | L | B1 | per deployment; oldest closed with 4409 |
| websocket | `viewerMaxSessionSubscriptions` | 64 | | L | B1 | `session.subscribe` per viewer socket; more → `rate_limited` |
| websocket | `sessionsChangedPageMax` | 200 | | L | B1 | summaries per `sessions.changed` message; more are split |
| websocket | `closeReasonMaxBytes` | 123 | | P | B1 | Cloudflare WebSockets |
| lease | `leaseTtlMs` | 60000 | | L | B1, A3 | DESIGN §15 |
| lease | `leaseRenewIntervalMs` | 20000 | | L | A3 | explicit `lease.renew` (D-11) |
| lease | `selfFenceMarginMs` | 15000 | | L | A3 | self-fence at `leaseTtlMs − selfFenceMarginMs` = 45000 after the last acknowledged renew was sent; more than an agent's longest stop, `acpCancelWaitMs` + `agentExitWaitMs` + 2 s, so that the agent is gone when the lease ends (modes.md §5.5) |
| lease | `leaseGrantAckTimeoutMs` | 10000 | | L | B1 | grant not acked → re-evaluate |
| lease | `leaseIdleReleaseMs` | 30000 | | L | A3 | holder releases an idle session with an empty queue |
| lease | `giveBackDelaysMs` | [0, 0, 5000, 15000, 60000] | | L | B1 | the wait before a device that gave a session back without any `session.state` gets it again, by how often it did so in a row; the last one repeats (modes.md §5.2, D-606) |
| lease | `revokeDeadlineMs` | 30000 | | L | B1 | after the holder's ack of `lease.revoke {when: now}`, the DO waits this long, then treats the lease as expired; the next device still waits until that lease's `expiresAt` (modes.md §5.6, D-401) |
| handoff | `sleepFlushBudgetMs` | 20000 | | L | A3 | DESIGN §15; the most a sleep may be held, less where the system allows less (`sleepBudgetMarginMs`), and the whole budget of a stop (D-184) |
| handoff | `sleepBudgetMarginMs` | 500 | | L | A3 | Linux: the sleep budget is `min(sleepFlushBudgetMs, InhibitDelayMaxUSec − sleepBudgetMarginMs)`, at least 1 s: 4500 with logind's default of 5 s (D-184) |
| handoff | `sleepReleaseGraceMs` | 3000 | | L | B1 | a laptop's leases end at `presence.sleeping` + `max(min(flushBudgetMs, sleepFlushBudgetMs), acpCancelWaitMs + agentExitWaitMs + 2000)` + this, unless `presence.awake` or a `hello` comes first (modes.md §5.5, D-185) |
| handoff | `windowsSuspendNoticeMs` | 2000 | | P | A3 | Windows with classic sleep: how long a program has after `PBT_APMSUSPEND` ("approximately two seconds"); the sleep budget is this less `sleepBudgetMarginMs` (D-429) |
| handoff | `windowsStandbyNoticeMs` | 3500 | | L | A3 | the same with Modern Standby, whose page says "a few seconds": a guess until it is measured on a laptop (D-429) |
| handoff | `windowsLidSuspendWaitMs` | 10000 | | L | A3 | Windows: a lid that closed and no `PBT_APMSUSPEND` for this long afterwards means that the PC stays on, which counts as a wake; what Windows does before that notice typically takes less than seven seconds (D-429) |
| handoff | `windowsShutdownBudgetMs` | 5000 | | L | A3 | the budget of a sign-out or shutdown on Windows, which after five seconds names the programs that hold it up (D-429) |
| presence | `freezeDetectMs` | 5000 | | L | A3 | Linux and Windows: a computer that did not run this long by the tick, the boot clock or the wall clock had a wake nobody announced (modes.md §2, D-186) |
| handoff | `acpCancelWaitMs` | 5000 | | L | A3 | wait for `stopReason: cancelled`; a basic agent whose reply still runs then is ended with its process group (agents.md §3.12) |
| handoff | `agentExitWaitMs` | 5000 | | L | A3 | then SIGKILL the process group (acp.md #1011); also the longest one piece (at most 64 KiB) of a write to the adapter's stdin may take, so a reader slower than about 13 KB/s counts as stuck (agents.md §2.3); on Windows also how long the output of a program that ran out of time is still waited for, and twice this for a console that was closed (D-428) |
| handoff | `continuationDetectMs` | 5000 | | L | A3 | wait for a built-in continuation before sending Lunafold's prompt |
| handoff | `cutTextMaxBytes` | 32768 | | L | A2, A3 | the most a continuation carries of a message that was cut and is in no file: its end (stream.md §7.3, handoff.md §11 rule 12) |
| handoff | `resumeRetryCount` | 3 | | L | A3 | ACP `-32002` → sync, retry |
| handoff | `resumeRetryDelayMs` | 2000 | | L | A3 | |
| handoff | `pendingPathsMax` | 100 | | L | A1, A3, B1 | paths that a continuation names (handoff.md §2.1, stream.json) |
| handoff | `handoffSyncStallMs` | 60000 | | L | A1, A2, A3 | new holder: no download progress towards `resumeFrom` for this long → `sync_timeout` (handoff.md §2.2); also the longest wait for `.git/index.lock` during a handoff flush |
| machine | `machineStartTimeoutMs` | 90000 | | L | B1 | start → runner `hello` |
| machine | `machineStartRetryDelaysMs` | [5000, 15000, 45000] | | L | B1 | then `paused(machine_start_failed)` |
| machine | `machineSetupTimeoutMs` | 120000 | | L | B1 | from a runner's first `hello` with `setup: "running"` to its `presence.awake`; past it the router calls the machine ready anyway and raises `machine_setup_slow` (modes.md §8) |
| machine | `idleExitS` | 600 | | L | C1, A3 | own machine: 0 (no idle exit) |
| machine | `machineStopTimeoutS` | 30 | | L | C1 | Fly `stop_config` SIGTERM timeout (max 300) |
| machine | `flyRestartMaxRetries` | 3 | | L | C1 | restart policy `on-failure` |
| machine | `flyWaitTimeoutS` | 60 | | P | C1 | Fly `wait` max |
| machine | `flyActionRateLimitPerS` | 1 | | P | C1 | Fly: 1 req/s per action per machine (burst 3) |
| machine | `flyVolumeSizeGb` | 10 | | L | C2 | DESIGN §16.13 |
| machine | `flyFreeVolumeMaxGb` | 5 | | P | C2 | Fly Free plan volume limit (research fly.md §1.8); applies when `FLY_PLAN` is `free` |
| machine | `runnerHealthIntervalMs` | 10000 | | L | A3 | health file refresh |
| machine | `claudeInstallTimeoutMs` | 300000 | | L | A3, C2 | each install of agent software on the machine (the ACP adapter, the pinned or the laptop's Claude Code version), and separately its wait for another install's lock (machine.md §1.7); on the laptop, setup's install of the ACP adapter (agents.md §2.1) |
| machine | `claudeVersionsKept` | 3 | | L | A3 | newest Claude Code versions kept under `/data/claude`, plus the primary laptop's and the pinned one |
| machine | `machineSpaceMaxPercent` | 40 | | L | A1, A3 | a space whose size exceeds this share of the free space of the filesystem holding the trees (the `/data` volume on Fly, D-132) is not materialized: its sessions get `paused(space_too_large)` (machine.md §1.3). A first copy that was cut is measured by what is still missing (D-1617). On a server that has only the projects used on it, the same share for each project that comes (server-projects.md §3) |
| machine | `serverProjectsMaxChars` | 8000 | | L | A1 | the length of a server's list of projects in an address, percent-encoded; what a job writes beside its project fills at most half of it (server-projects.md §1, §4); twice as much for the lists of all spaces in the question for environment values (values.md §6.1) |
| machine | `flyTokenExpiryHours` | 8760 | | L | C2 | explicit expiry of the Fly token stored in the Worker (machine.md §3) |
| machine | `logMaxBytes` | 10485760 | | L | A2, A3 | log file rotation size (daemon and runner); also what is kept of what one process of an agent at the basic level prints as errors (agent-profiles.md §6) |
| machine | `logFilesKept` | 5 | | L | A3 | rotated files kept per log |
| machine | `machineSpaceIdlePullIntervalMs` | 60000 | | L | A3 | a machine without a lease in a space: min gap between two pulls that a hint of that space starts (stream.md §7.6, D-612) |
| machine | `machineIdlePullIntervalMs` | 300000 | | L | A3 | a machine without any lease: min gap between two pulls that a hint of the agent state starts (stream.md §7.6, D-612) |
| machine | `hardwareTextMaxChars` | 64 | | L | A3, B1 | a text of Hardware (stream.md §7.6, D-610), in Unicode code points |
| machine | `hardwareGpusMax` | 16 | | L | A3, B1 | graphics cards in Hardware; the largest servers for rent have 8 or 16 |
| machine | `hardwareCardMinBytes` | 3221225472 | | L | A3 | a graphics card of AMD or Intel whose own memory is known and less than this is not named: 3 GiB. A card sold with 4 GB says a little less than 4 GiB, and the graphics built into a processor has 128 MB to 2 GB (stream.md §7.6, D-1165) |
| machine | `hardwareCpusMax` | 8192 | | L | A3, B1 | `cpus` in Hardware; the most that a Linux kernel for x86 can be built for (`NR_CPUS`) |
| machine | `hardwareBytesMax` | 1125899906842624 | | L | A3, B1 | each number of bytes in Hardware, and the free disk in Device: 1 PiB; a network disk can report 8 EiB, which no JSON number holds exactly |
| machine | `hardwareReadTimeoutMs` | 60000 | | L | A3 | `nvidia-smi`, then it and its children are ended: a card that no program keeps awake takes it 1 to 3 s, and there can be `hardwareGpusMax`; with a broken driver it can hang; the system's own lists of cards get the same time, beside it (stream.md §7.6, D-610) |
| machine | `diskReadTimeoutMs` | 5000 | | L | A3 | a disk's answer about its size and what is free; a network disk that is away can keep a call for ever (stream.md §7.6) |
| machine | `diskFreeChangeBytes` | 1073741824 | | L | B1 | free disk that moved less than this, or than the next line, counts as unchanged (files-api.md §12, D-611) |
| machine | `diskFreeChangePercent` | 2 | | L | B1 | the same, in percent of the free disk that is shown; the larger of the two counts |
| machine | `localProviderPollMs` | 1000 | | L | C1 | the local provider follows `starting`/`stopping` with `GET /status` at this interval, within the operation's deadline (machine.md §5) |
| power | `hostFactsTimeoutMs` | 2000 | | L | A3 | `lunafold runner facts`: each request to a provider's metadata service, on the host's own network (power.md §1) |
| power | `powerReadTimeoutMs` | 30000 | | L | A3 | a provider's tool on a laptop: a read, a tag, a list of sign-ins (power.md §5.3) |
| power | `powerCommandTimeoutMs` | 180000 | | L | A3 | a provider's tool on a laptop: a start, which waits for the provider's answer, a stop, and each command that makes a start key (power.md §5.3, §8.1); and a laptop asks for this long whether the router has the key that it sent (power.md §8.5) |
| power | `powerKillGraceMs` | 2000 | | L | A3 | from SIGTERM to SIGKILL for a tool that ran over its limit |
| power | `powerOutputMaxBytes` | 1048576 | | L | A3, B1 | read of each output of a provider's tool (more is `failed`), of each answer of a metadata service, and of each answer of AWS or Azure to the router (power.md §1, §5.3, §8.3) |
| power | `powerMessageMaxChars` | 300 | | L | A3, B1 | the provider's own words in a `PowerError` or `PowerResult` (power.md §3) |
| power | `powerSignInsMax` | 10 | | L | A3 | sign-ins of a provider's tool that a laptop tries until one sees the server (power.md §5.2) |
| power | `hostAnswerMs` | 10000 | | L | A3 | the runner waits this long for the helper's answer; the helper acts on no request older than this less 2 s, and its service ends a run that takes longer (power.md §6.3) |
| power | `hostBusyLoadHundredths` | 50 | | L | A3 | hundredths of a load average (0.50): from here on the host counts as busy (power.md §6.3) |
| power | `hostBusyGpuPercent` | 5 | | L | A3 | a GPU busier than this makes the host count as busy (power.md §6.3) |
| power | `wakePackets` | 3 | | L | A3 | magic packets per start, since UDP may lose one (power.md §7) |
| power | `wakePacketGapMs` | 1000 | | L | A3 | between two of them |
| power | `startKeyCallTimeoutMs` | 20000 | | L | B1 | each call of the router to AWS or Azure (power.md §8.3) |
| power | `startKeyCheckMs` | 86400000 | | L | B1 | a start key is checked once a day (power.md §8.4) |
| power | `startKeyRetryMs` | 15000 | | L | A3, B1 | between two checks of a new key, before a failed check counts, and before the same start or stop goes out again (power.md §8.3, §8.4); a laptop that makes a key asks this often whether its new role is there (Azure), and whether the router has the key (power.md §8.5) |
| power | `startKeySettleMs` | 900000 | | L | A3, B1 | a new key may take this long to work, and a laptop that makes one waits this long for its new role at Azure, which gives up to 10 minutes for one (power.md §8.4) |
| power | `startKeyAzureYears` | 1 | | L | A3 | lifetime of the client secret of an Azure start key (power.md §8.1) |
| power | `powerOrderTtlMs` | 60000 | | L | B1 | an order for a laptop may begin this long after the router wrote it, then it is `timeout` there and nothing runs (power.md §10.2) |
| power | `powerOrderKeptMs` | 86400000 | | L | A3 | a laptop keeps an order's id and its answer for this long, so that none runs twice (power.md §10.2) |
| power | `powerSaveStallMs` | 60000 | | L | A3, B1 | a stop: files whose upload made no progress for this long have stalled, and while files keep changing the last round of saving is one that began this long after the first one ended; the server says how far it is at least this often, and after its `saved` it goes off only within this time; the router stores how much is left at most once in this time (power.md §10.3, §11.1, §11.3) |
| power | `powerOffWaitMs` | 300000 | | L | A3, B1 | a stop: the server may take this long to go off after everything is saved, and the router waits this long for a word from a server that has gone silent before that, and the server for the router (power.md §11.1, §11.3); an `off` that no provider confirmed is read after this (§11.4); a start: the state is read once more after this (power.md §12.2) |
| power | `powerStartMaxMs` | 900000 | | L | B1 | a start without the server's `hello` for this long is `not_started` (power.md §12.2) |
| power | `powerReadEveryMs` | 15000 | | L | B1 | between two reads of a server's state at its provider while it stops or starts (power.md §11.4, §12.2) |
| power | `powerProgressMinMs` | 2000 | | L | A3 | a server that saves says how far it is at most this often (power.md §10.3) |
| power | `powerLockRetryMs` | 5000 | | L | A3 | the helper is asked again after this while something on the host holds the power-off back (power.md §11.4) |
| power | `powerLeftNamesMax` | 20 | | L | A3 | names of files in a `PowerLeft`; its digest covers all (power.md §11.3) |
| power | `powerProgramsMax` | 20 | | L | A3 | programs that a server reports (power.md §11.5) |
| power | `powerProgramsEveryMs` | 60000 | | L | A3 | a server looks this often for what an agent left running (power.md §11.5) |
| power | `powerPlansMax` | 100 | | L | A3, B1 | machines in each list of `machine.plans`, and in the `powers` of a laptop (power.md §10.1) |
| power | `powerTellMs` | 2000 | | L | A3 | the `device.status` of a laptop that has just adopted a server is with the router after this; until then the laptop asks ten times whether the router shows it (power.md §13) |
| power | `powerAdoptRetryMs` | 3600000 | | L | A3 | a laptop looks again at a server that it could not adopt by itself (power.md §13) |
| power | `startKeyTapMs` | 600000 | | L | B1 | one yes to a start key is good for this long, for one laptop and one key (power.md §8.6) |
| power | `startKeyRenewMs` | 2592000000 | | L | B1 | 30 days before it ends, a start key is made anew without a new yes (power.md §8.6) |
| power | `hostPieceTimeoutS` | 900 | | L | C1 | seconds: one run of one host piece at an install (machine.md §6.9) |
| power | `hostPieceOutputMaxBytes` | 65536 | | L | C1 | read of a host piece's output; one that says more counts as failed (machine.md §6.9). Also what is kept of the words of the call that stops a server's jobs (machine.md §1.5) |
| power | `hostPieceDockerTimeoutS` | 120 | | L | C1 | seconds: one command of Docker for the host pieces, such as a look at the server out of the image (machine.md §6.9) |
| power | `hostPiecesMax` | 100 | | L | C1 | host pieces of one image; what is more is left out (machine.md §6.9) |
| sync | `fileSyncDebounceMs` | 2000 | | O | A1 | DESIGN §15; also how long a changed rule file stands still before it counts alone, and a settings file with a typo before it is named (state.md §10.1, §10.3) |
| sync | `transcriptSyncDebounceMs` | 1000 | | O | A2 | immediate at turn end and before a handoff |
| sync | `fullRescanIntervalS` | 3600 | | O | A1 | catches missed FS events |
| sync | `hubBackAgainMax` | 10 | | L | A1 | how often within `fullRescanIntervalS` a hub that went back gets at once what had gone up again for it (state.md §18.3, D-1713) |
| sync | `watchLimitedRescanS` | 120 | | L | A1 | seconds between two looks at the whole folder while the system has no watch for each folder in it (state.md §8.1, D-700) |
| sync | `swapLookMs` | 10 | | L | A1 | an entry that a new version took out of its place, or a file that another device deleted, stays this long before it is looked at once more and goes (state.md §5.4, D-701, D-1640) |
| sync | `arrivalOrderMaxS` | 60 | | L | A1 | files of one page that take the place of others keep the order in which they were written; none gets a time further before the present than this (state.md §5.4, D-707) |
| sync | `massDeleteMinFiles` | 50 | | S | A1, B1 | DESIGN §15 |
| sync | `massDeletePercent` | 30 | | S | A1, B1 | threshold = max(`massDeleteMinFiles`, ceil(`massDeletePercent` % of the files outside `.git/**`)) (state.md §9) |
| sync | `massDeleteWindowMs` | 600000 | | L | B1 | sliding window of the server guard per (namespace, principal) (state.md §9) |
| sync | `massChangeWindowMs` | 600000 | | L | B1 | sliding window of the overwrite guard for web, app-password and machine writers (state.md §9) |
| sync | `guardConfirmationTtlDays` | 7 | | L | B1 | |
| sync | `uploadConcurrency` | 4 | | O | A1, B2 | parallel blob PUTs; devices also use it for parallel blob downloads |
| sync | `busyFileSyncMs` | 60000 | | L | A1 | files that never stand still: one that went up less than this long ago waits for a later round, never in a flush (state.md §4.1, D-608) |
| sync | `goneLookMs` | 250 | | L | A1 | a file that went less than this long ago gets that long to come back before its delete goes: programs that save take the old one away first. So does one that was emptied less than this long ago, to have a text again (state.md §4.1, D-1570, D-1611) |
| sync | `syncCallGiveUpMs` | 120000 | | L | A1, A2 | calls to the router that only fail: a round or a pass ends this long after the first one (state.md §13.6, D-602) |
| sync | `toolListTimeoutMs` | 20000 | | L | A2 | each call that lists the owner's npm tools (agents.md §5, D-602) |
| sync | `blobSendTries` | 3 | | L | A1 | in one round: how often bytes that broke on their way (`digest_mismatch`) are sent, and how often a small file that is written while it is read is read (state.md §4.1) |
| sync | `watcherCatchUpMs` | 1000 | | L | A1 | the second flush of a release waits this long for the watcher, then it looks at the whole folder (state.md §4.1, D-608) |
| sync | `unsentNamesWaitMs` | 300 | | L | A1 | a release waits this long for the file sync's word on what is not up, then the names that the watcher told stand for it (handoff.md §2.1, D-608) |
| sync | `gitLockRetryMs` | 2000 | | L | A1 | re-check `index.lock` |
| sync | `gitLockStartSlackMs` | 2000 | | L | A1 | two readings of the start of one process may lie this far apart; a lock of git's that names another start is one of a process that is gone (state.md §12.2, D-709) |
| sync | `gitLockMaxWaitMs` | 600000 | | L | A1 | then report `git_locked`; also how long the old rules of an empty or missing rule file still count (state.md §10.1) |
| sync | `movedLooksMax` | 5 | | L | A1 | how often one scan looks at the whole space while folders in it keep moving (state.md §4.1) |
| sync | `sessionRecentDays` | 14 | | S | A2 | a session with activity within this many days goes up at once, and a server takes it; a computer sends and takes older ones too (state.md §13.3) |
| sync | `keepSessionsDays` | 3650 | | L | A2 | how long an agent on a laptop keeps its old conversations once the owner keeps older work on the machines (agents.md §4.7): ten years, as good as never |
| sync | `sessionLazyWarnBytes` | 524288000 | | L | A2 | warn before uploading a session's lazy set above this |
| sync | `sessionBackfillDayBytes` | 4294967296 | | L | A2 | a computer sends at most this much of its older sessions a UTC day (state.md §13.3, D-877) |
| sync | `sessionBackfillIdleMs` | 5000 | | L | A2 | an older session goes up only after nothing else of the agent state went up for this long (state.md §13.3) |
| sync | `sessionStepBytes` | 67108864 | | L | A2 | how much of an older session comes or goes in one step, and how much goes up before the count of the day is on the disk (state.md §13.3) |
| sync | `sessionStepRetryMaxMs` | 300000 | | L | A2 | the longest wait after steps of older sessions that failed one after the other |
| sync | `sessionStepSkipMs` | 3600000 | | L | A2 | how long an older session is left alone after a step of it that failed on this computer |
| sync | `uploadHoldRetryMs` | 600000 | | L | A1, A2 | after a refusal for room or for the day, how long before a device asks again (state.md §2.5) |
| sync | `uploadRefusedRetryMs` | 900000 | | L | A1 | how long before an upload that was refused for another reason is tried again, then twice as long each time, up to `fullRescanIntervalS` (§3, D-680) |
| sync | `syncProblemsMax` | 20 | | L | A1, B1 | refused uploads that a status names; the others are only counted (§3, D-680) |
| sync | `syncTellIntervalMs` | 1000 | | L | A1 | on the device: how often counts that change are passed on; a change of the state is passed on at once (§3) |
| sync | `rootLookIntervalMs` | 60000 | | L | A1 | an idle device looks this often whether its folder is still there: a disk that is taken out may tell nobody (§3). In a project that stands still for a command nothing is tried again sooner (state.md §8.4). A server that had no room for the folder looks this often at its disk (machine.md §1.3) |
| sync | `trayLookIntervalMs` | 300000 | | L | A3 | the icon asks the hub this often what the servers have to say (files-api.md §12), while the computer is connected |
| sync | `syncPauseMs` | 7200000 | | L | A3 | how long the owner's pause lasts when he names no time (§3, D-681) |
| sync | `syncPauseMaxMs` | 86400000 | | L | A3 | the longest pause (§3, D-681) |
| sync | `historyListRows` | 20 | | L | A3 | rows that `lunafold history` prints without `--all` (files-api.md §8.11) |
| sync | `restoreGapMs` | 600000 | | L | A3 | deletes in a folder with no longer pause between them count as one: `lunafold restore` brings that one back (files-api.md §8.11) |
| sync | `uploadHoldSpreadMs` | 60000 | | L | A1, A2 | after the end of a used-up day each device waits up to this much longer, so that they do not all ask in one second |
| sync | `configFileMaxBytes` | 16777216 | | L | A2 | a file of the Claude config trees larger than this is not synced (state.md §13.5); 16 MiB is four chunks |
| sync | `configDeleteWaitMs` | 300000 | | O | A2 | a laptop deletes a stored setup file once its own has been gone this long: removing a big Claude folder takes a while, and what is gone with the folder is never deleted (state.md §13.7) |
| sync | `configLostResendHours` | 24 | | L | A2 | how often a laptop sends again a setup file of its own that a laptop from before D-390 deleted (state.md §13.7) |
| sync | `configCommitsPerHourMax` | 30 | | L | A2 | commits of a laptop to the config class, an hour: one for the passes that send something, one for the two files that a machine joins; those of a quiet hour are saved up (state.md §13.7) |
| sync | `setupKeptDays` | 30 | | L | A2 | a setup file that another laptop's version replaced or removed stays this long in `~/.lunafold/kept/` (state.md §13.7), and a file in `kept/files/` from when the person saw the line about it (state.md §18.5) |
| sync | `setupTextMergeMaxBytes` | 1048576 | | L | A2 | a larger text file of the setup is merged as one value, not by lines (state.md §13.7) |
| sync | `setupTextMergeMaxLines` | 20000 | | L | A2 | the same for one with more lines |
| sync | `setupLastValuesMax` | 2 | | L | A2 | when nothing else of a setup file is left, a person took out at most this many values at once; more, and a program made the file again (state.md §13.7) |
| sync | `setupHeldMs` | 86400000 | | L | A2 | a laptop from before D-874 that was heard within this time holds the setup of the others up (state.md §13.7, D-875) |
| sync | `setupDevicesMs` | 3600000 | | L | A2 | how often a laptop asks which devices take the setup of each other (state.md §13.7) |
| sync | `setupAskAgainMs` | 60000 | | L | A2 | how soon it asks again when the router could not tell yet |
| sync | `setupMergeRetriesMax` | 3 | | L | A2 | how often a merge that lost to another laptop's commit is made again at once, and how often one program's older copy of a file is taken for no change (state.md §13.7) |
| sync | `setupOldCopyMs` | 60000 | | L | A2 | a program that ran while a laptop wrote its file can put its older copy back: within this time that is no change (state.md §13.7) |
| sync | `setupConflictShownMs` | 86400000 | | L | A2 | how long a laptop tells that another one's version stands in place of its own (`setup_conflict`, files-api.md §3.2) |
| sync | `setupWritesTogether` | 128 | | L | A2 | files of the setup that a laptop writes side by side: each waits for the disk, and many together wait hardly longer than one |
| sync | `restoreAskMs` | 30000 | | L | A3 | how often a laptop asks the router for its sessions, devices and environment files while the owner's work comes; later every `deviceStatusIdleIntervalMs` (state.md §13.8) |
| sync | `restoreAskWaitMs` | 2000 | | L | A3 | a view waits this long for that answer, then it shows what is known |
| sync | `restoreSpeedMs` | 30000 | | L | A3 | a time left is shown once bytes came in each half of this time |
| sync | `restoreScreenMs` | 1000 | | L | A3 | how often `lunafold back --watch` asks the daemon |
| sync | `daemonStartingMs` | 5000 | | L | A3 | how long it waits for a daemon that was just started, as at the end of `npx lunafold join`; the tray says "Starting..." for this long before it says that no daemon runs |
| sync | `daemonGoneMs` | 30000 | | L | A3 | how long it waits for one that stopped, as during an update |
| sync | `restoredShownMs` | 86400000 | | L | B1 | the router shows this long that everything is back on a laptop, which says it once (stream.md §7.6) |
| sync | `windowsWatchBufferBytes` | 65536 | | L | A1 | Windows: the buffer of the space's one watch; when it overflows, the whole space is scanned (D-426) |
| sync | `windowsPathWarnChars` | 260 | | P | A3 | Windows' `MAX_PATH`: doctor warns of a synced path this long on a PC that has long paths off (D-426) |
| laptop | `windowsReplaceRetryMs` | 10 | | L | A2, A3, C2 | Windows: the first wait before a file of Lunafold's own, or an agent's settings file, that another program holds is read or replaced again; doubled each time (D-433). Setup deletes a held file again up to 10 times, each time after this much longer |
| laptop | `windowsReplaceWaitMs` | 2000 | | L | A2, A3 | no such try starts later than this; then the read or the save fails as on every other error (D-433) |
| laptop | `windowsSettingNoticeMs` | 1000 | | L | A3 | Windows: how long one open window may take to hear that the user's `Path` changed (D-861) |
| laptop | `windowsTaskWaitMs` | 5000 | | L | A3 | Windows: `lunafold daemon start` waits this long for a daemon from the scheduled task, then starts one itself (§7, D-869) |
| laptop | `windowsTaskbarWaitMs` | 10000 | | L | A3 | Windows: a tray that found no taskbar within this ends, and the supervisor starts it again: at sign-in the taskbar comes later (D-427) |
| storage | `maxFileBytes` | 5368709120 | | L | A1, B1, B2 | DESIGN §15 |
| storage | `chunkMaxBytes` | 4194304 | | L | all writers, B1 | also the blob size cap |
| storage | `singleChunkMaxBytes` | 1048576 | | L | all writers | files ≤ this are one chunk; larger files use fixed `workerChunkBytes` chunks (state.md §2.3, D-76) |
| storage | `workerChunkBytes` | 4194304 | | L | all writers | fixed-size chunking (the only chunking profile) |
| storage | `commitMaxChanges` | 1000 | | L | B1 | per commit |
| storage | `commitMaxAffectedEntries` | 10000 | | L | B1 | incl. recursive move/copy/delete/restore |
| storage | `commitBodyMaxBytes` | 8388608 | | L | B1 | |
| storage | `commitContentMaxBytes` | 1073741824 | | L | A1 | a commit of the file sync holds at most this much file content, and a larger file goes alone (state.md §2.2) |
| storage | `jsonBodyMaxBytes` | 1048576 | | L | B1 | every other JSON request body (files-api.md §1); above → `413 too_large` |
| storage | `idempotencyTtlMs` | 86400000 | | L | B1 | |
| storage | `blobMissingQueryMax` | 1000 | 900 | L | B1 | hashes per `POST /v1/blobs/missing` (one R2 `head` each, and a second one in the DO for a stored blob that GC deleted before, state.md §2.2; Free subrequests 1000) |
| storage | `blobBatchMaxBytes` | 8388608 | | L | A1, B1 | |
| storage | `blobBatchMaxCount` | 256 | | L | A1, B1 | |
| storage | `blobBatchItemMaxBytes` | 1048576 | | L | A1, B1 | |
| storage | `blobRecheckAfterMs` | 259200000 | | L | A1, A2, B2 | re-run the missing check when it is older than this at the commit (state.md §2.2) |
| storage | `downloadRequestMaxS` | 3600 | | L | A1 | one request for contents ends after this long, also while bytes still come (files-api.md §1, D-1512). Four requests of `blobBatchMaxBytes` at a time end in it from about 10 KB a second on |
| storage | `downloadPartKeepS` | 259200 | | L | A1 | a scan removes what a cut download left once no download worked on it for this long (state.md §5.5, D-1511) |
| storage | `uploadAnswerExtraMaxMs` | 120000 | | L | A1 | once 4 MiB of a request body are handed to the system, the next progress or the answer may take `offlineAfterMs` and this much more for each request with a body that goes up at that moment, less before that in proportion (files-api.md §1, D-1514) |
| storage | `pageMax` | 1000 | | L | B1 | index, entries, changes pages |
| storage | `historyPageMax` | 100 | | L | B1 | |
| storage | `historyRetentionDays` | 30 | | S | B1 | DESIGN §15 |
| storage | `historyGivePercent` | 85 | | L | B1 | from this share of `storageBudgetBytes` on, earlier versions of files give way, the oldest first (state.md §7.2) |
| storage | `historyGiveUntilPercent` | 75 | | L | B1 | until what is still named would be under this share |
| storage | `historyGiveMinDays` | 1 | | L | B1 | versions replaced in the last this many days never give way |
| storage | `gcGraceDays` | 7 | | L | B1 | DESIGN §15; counted from an upload that no commit has named since, and from a touch (state.md §7.4) |
| storage | `blobTouchAfterDays` | 3 | | L | B1 | a writer that meets a stored blob touches it when its last touch is older than this (state.md §2.2); `gcGraceDays` less this leaves more than `blobRecheckAfterMs` |
| storage | `gcIntervalHours` | 24 | | L | B1 | |
| storage | `gcEarlyPercent` | 90 | | L | B1 | GC does not wait for `gcIntervalHours` when the stored bytes reach this share of `storageBudgetBytes` (state.md §7.4) |
| storage | `gcEarlyIntervalHours` | 1 | | L | B1 | the least time between the last GC run and such an early one |
| storage | `gcEarlyStepPercent` | 5 | | L | B1 | an early run also needs this share of `storageBudgetBytes` in stored bytes on top of what the last run left |
| storage | `gcStepBlobs` | 20000 | | L | B1 | blobs that one GC step decides about, with one reading of the index, the log and the session events (state.md §7.4) |
| storage | `indexCheckpointIntervalHours` | 24 | | L | B1 | DR checkpoint to the bucket |
| storage | `maintenanceLookIntervalMs` | 1000 | | L | B1 | while GC or a checkpoint waits for the bucket, its alarm looks this often for what else is due (state.md §7.4) |
| storage | `s3TimeoutMs` | 120000 | | L | B1, B3 | one call of an S3 API, with its retries and its whole answer; then it failed. Not for the bytes of a blob, up or down (state.md §7.4) |
| storage | `pathMaxBytes` | 1024 | | L | all | UTF-8 bytes of a relative path |
| storage | `segmentMaxBytes` | 255 | | L | all | UTF-8 bytes of one name |
| storage | `deviceNameMaxChars` | 32 | | L | all | conflict-copy names |
| storage | `deviceCapabilitiesMax` | 64 | | L | B1 | capabilities of a `hello` that the router keeps, the first ones; it was 16 before D-995, so a device names `setup_sync` first |
| storage | `displayNameMaxChars` | 64 | | L | A3, B1, C2 | the name of a workspace, a passkey or an app password; also an agent's, and those of its modes and its ways to sign in (agents.md §3.12) |
| storage | `storageBudgetBytes` | 9000000000 | | S | B1 | the most that stored files may take, by the estimate of files-api.md §3.3; above → `507 insufficient_storage`. R2 is free up to 10 GB, so this leaves a margin (D-807) |
| storage | `bigFilesPercent` | 50 | | L | B1 | contents of big files go up while everything stored stays under this share of `storageBudgetBytes`, so the rest is for code, settings and conversations (`roomBig`, files-api.md §5) |
| storage | `storageBudgetOldBytes` | 107374182400 | | L | B1 | that default until D-807: a stored one that no owner is known to have set counts as not chosen |
| storage | `storageWarnPercent` | 80 | | L | B1 | status warning `storage_over_budget` at this share of `storageBudgetBytes` |
| storage | `appPasswordDailyUploadBytes` | 5368709120 | | L | B1, B3 | new blob bytes per app password per UTC day → `429 upload_budget_exceeded` |
| storage | `webDailyUploadBytes` | 10737418240 | | L | B1, B2 | new blob bytes from web sessions per UTC day → `429 upload_budget_exceeded` |
| storage | `historyMaxVersionsPerPath` | 500 | | L | B1 | versions of one path beyond the newest this many are not listed or restorable and do not keep blobs alive, before `historyRetentionDays` (files-api.md §3.3) |
| storage | `sessionEventsMaxBytes` | 268435456 | | L | B1 | stored canonical event bytes per session; above → oldest events purged first (`events_purged`) |
| data | `dataMinBytes` | 67108864 | | L | A1 | a file of this size or more goes up by itself and can wait, so nothing else waits for it (state.md §2.5). Where devices exchange big files: one that git neither tracks nor ignores is data when the router has no room for it (data.md §2.1) |
| data | `dataPackMinFiles` | 20 | | L | A1 | a data folder with more small files than this keeps them as one data set, a pack (data.md §2.3) |
| data | `dataSettleMs` | 120000 | | L | A1 | a change of a data file counts once its size and time stayed the same this long (data.md §2.4) |
| data | `dataBatchBytes` | 67108864 | | L | A1, A3 | pieces of a data set asked for in one go, and forced to disk before they count; two file systems of one size whose free bytes differ by less are one disk (data.md §5.3, §5.5, §6.6) |
| data | `dataBatchPieces` | 4096 | | L | A1, A3 | and at most this many pieces in one go: small files (data.md §6.6); after changes at more paths than this a look goes through the whole workspace (data-moves.md §9) |
| data | `dataShortLivedMs` | 86400000 | | L | A1 | a day, for what is short-lived: of the versions of a path that lived less than this, only the newest waits in the trash, and one look at the clock ages the trash by no more (data.md §5.6); a file that never settles holds a dataset back this long (§2.4); a version that brought nothing for this long loses the room promised to it (§5.5) |
| data | `diskReservePercent` | 15 | | L | A1 | writing data never leaves less than this share of a disk free, but for `diskReserveMaxBytes`, nor of the files it can have where their number is fixed; the trash gives way below it (data.md §5.5, §5.6) |
| data | `diskReserveMaxBytes` | 10737418240 | | L | A1, A2, A3, C2 | the most that Lunafold ever leaves free of a disk, however big that is: 15 % of 1 TB would be 150 GB (data.md §5.5, D-944) |
| data | `dataPipeOpenMs` | 15000 | | L | A3 | from starting ssh to the machine's right proof; past it the data pipe is down (data.md §6.6) |
| data | `dataBackgroundStartMs` | 1000 | | L | A3 | a Mac that does not start a program in the background state within this has too much to do for it: this `ssh` runs as any other program (data.md §6.2) |
| data | `dataPipeIdleMs` | 60000 | | L | A3 | either side closes a data pipe after this long without a transfer, and a receiver one on which no byte of what it asked for comes (data.md §6.6) |
| data | `dataPipeFirstFrameMaxBytes` | 1024 | | L | A3 | the longest frame that a side of the data pipe reads before the other side has proven itself (data.md §6.5) |
| data | `dataPipeUnprovenMax` | 4 | | L | A3 | connections to a machine's data pipe that have proven nothing yet; one more is closed at once (data.md §6.5) |
| data | `dataSayMax` | 100 | | L | A3, B1 | changes, copies or records in one message about big files (data-moves.md §3) |
| data | `dataAnswerMs` | 10000 | | L | B1 | a device answers the router's word about a transfer within this long, or there is none (data-moves.md §3.5) |
| data | `dataProgressMs` | 30000 | | L | A3, B1 | a receiver says how a transfer goes this often, and that it still works; a page hears of progress at most this often; a computer that stays awake looks at its power this often (data-moves.md §3, §3.5, §9) |
| data | `dataPlanEveryMs` | 1000 | | L | B1 | the router plans at most this often, but for the plan after a transfer that ended, and a page hears of what is new at most this often (data-moves.md §3, §5) |
| data | `dataStandstillMs` | 600000 | | L | B1 | a transfer whose receiver is connected and says nothing for this long has ended; it speaks every `dataProgressMs`, also while it only reads its own disk (data-moves.md §3.5) |
| data | `dataLookAfterEventMs` | 120000 | | L | A3 | a device looks for changes of big files this long after the first change that no look saw yet (data-moves.md §9) |
| data | `dataLookEveryMs` | 3600000 | | L | A3 | and at least this often (data-moves.md §9) |
| data | `dataRetryMs` | 60000 | | L | A3, B1 | first wait after a transfer that failed or a version that could not be placed; it doubles (data-moves.md §5.4, §9) |
| data | `dataRetryMaxMs` | 3600000 | | L | A3, B1 | and is never longer than this |
| data | `dataResendMinMs` | 86400000 | | L | B1 | while something works in a project on a server, its big results come home at most this often (data-moves.md §5.6) |
| data | `dataRefusedKeyMs` | 86400000 | | L | B1 | a computer whose key a server refused tries it again after this long, or after the next `lunafold add`: a server that counts failed sign-ins would lock its owner out (data-moves.md §10) |
| data | `dataResultsDayBytes` | 1073741824 | | L | B1 | and its small results come home with at most this many bytes a day, to each computer (data-moves.md §5.6) |
| data | `dataAutoOutboundMonthlyBytes` | 107374182400 | | L | B1 | bytes out of one server in a month (UTC) after which nothing leaves it that nobody asked for, where its provider may bill them (data-moves.md §5.7) |
| data | `dataOutboundKeptPercent` | 20 | | L | B1 | the part of it that is kept for what a project has when its work ends: while something works there, its results stop before it (data-moves.md §5.7) |
| data | `dataSpeedWindowMs` | 300000 | | L | B1 | the time left of a transfer comes from the bytes of this last while (data-moves.md §7) |
| data | `dataViewMax` | 1000 | | L | B1, B2 | lines of big files in one answer to the page (data-moves.md §7) |
| data | `dataVersionMax` | 1000000000 | | L | B1 | a version number of the router's that only a device knows counts up to this, so no device can use the numbers up (data-moves.md §4.4) |
| data | `dataPageMaxChars` | 600000 | | L | B1 | text of one page of records: a row of a Durable Object can have 2 MB, and a character three bytes (data-moves.md §4.1) |
| data | `dataLogMaxRows` | 100 | | L | B1 | messages that changed records since the pages were written; then they are written anew (data-moves.md §4.1) |
| data | `dataDeletedMax` | 10000 | | L | B1 | deleted data sets without any copy that the router keeps in a workspace (data-moves.md §4.1) |
| data | `dataMovedToMax` | 10 | | L | B1 | new paths of data sets that were moved away from one path, the last ones: a training can name each checkpoint `last.pt` first (data-moves.md §4.1) |
| data | `dataLeftMax` | 20 | | L | A3 | files and folders of a workspace that a device names because they stay there (data.md §3) |
| data | `dataUseMaxMs` | 10000 | | L | A3 | how long a device waits for the system to say who uses the files of a folder. After that they count as in use where a version would take the place of a file (data.md §5.7) |
| data | `dataSaveAfterMs` | 5000 | | L | B1 | a transfer that runs this long gets a row, before the router can sleep and forget it (data-moves.md §3.5) |
| data | `dataOutSaveBytes` | 4294967296 | | L | B1 | bytes out of a server that only the memory of the router counts (data-moves.md §5.7) |
| data | `dataEndedMax` | 200 | | L | B1 | transfers that ended and whose last word still counts when it comes late (data-moves.md §3.5) |
| data | `dataRelayBatchBytes` | 8388608 | | L | A3 | in one `want` between two computers, in the place of `dataBatchBytes`: the router closes a tunnel behind which more than `tunnelBufferBytes` wait (data-moves.md §5.8) |
| storage | `doShards` | 8 | | L | B1 | objects of the router's own storage (state.md §2.4); fixed for good once a deployment holds files there |
| storage | `doPieceMaxBytes` | 1048576 | | L | B1 | the most contents in one row of that storage and in one call to one of its objects (D-501); 4194304 would save three of four rows and calls of a large file, once a Free account has shown that an object may use the CPU for it |
| storage | `doRoomBytes` | 3500000000 | | L | B1 | the room of that storage, for every writer (files-api.md §3.3): what a Free account's 5 GB leave beside `Control` (up to 1 GB) and a margin |
| storage | `doRoomReserveBytes` | 500000000 | | L | B1 | the last part of the room that uploads which cannot wait have for themselves: inside `storageBudgetBytes` on that storage, above it on a bucket (files-api.md §3.3) |
| storage | `blobOverheadBytes` | 1100 | | L | A1, B2 | what a stored content takes in the router's list beside its own bytes: a device and the page count it for each file that waits (state.md §2.5) |
| storage | `r2GbMonthMicrodollars` | 18500 | | L | B2 | what a GB costs a month on R2 past the free 10, in millionths of a dollar: the page says it before the owner sets `storageBudgetBytes` above its default (D-807) |
| storage | `doRowsReservePercent` | 10 | | L | B1 | uploads of the page and of file apps to that storage, and the move out of it, stop when this share of `doRowsWrittenPerDay` or `doRequestsPerDay` is left (files-api.md §3.3) |
| storage | `doWaitReservePercent` | 40 | | L | B1 | uploads of devices that can wait stop there already when this share is left: a day of work after a first copy needs about a third of the free day (D-805) |
| storage | `doNowReservePercent` | 5 | | L | B1 | uploads of devices that cannot wait stop there when this share is left: sign-in, leases, prompts and events live on it |
| storage | `doDayMarginPercent` | 10 | | L | B1 | this share of `doRowsWrittenPerDay` and of `doRequestsPerDay` is left when the hub ends its own day; the three reserves above count from there (files-api.md §3.3, D-1126) |
| storage | `restsClockSlackMs` | 3600000 | | L | A3, B2, C2 | how wrong a device's clock may be where it reads the end of a used-up day: a `resetAt` that is further ahead than a day and this counts as none, and in setup and the app one that passed longer ago than this (§3, §7) |
| storage | `doMoveStepMaxBytes` | 16777216 | | L | B1 | one step of the move to a bucket ends after this many bytes (state.md §2.4) |
| storage | `doMoveOverlapMs` | 3600000 | | L | B1 | how far before a refusal of the bucket the next pass of the move begins: longer than any request takes, and any difference between two clocks |
| storage | `doBucketAnswerMs` | 15000 | | L | B1 | beside that storage a bucket that does not answer a call for this long has refused it, and is asked nothing for as long again (state.md §2.4) |
| storage | `doKeepPercent` | 50 | | L | B1 | the share of its room that this storage fills with work the bucket has too; the rest is for what comes while the bucket refuses |
| storage | `doDropRowsPercent` | 50 | | L | B1 | nothing is dropped there to make room once this share of a free day is used: a drop costs as many rows as a store |
| storage | `doDropStepPercent` | 10 | | L | B1 | how far above `doKeepPercent` an object goes before it drops down to that share again, so that a drop comes once in a while and not each hour |
| storage | `doMoveListMaxCount` | 1000 | | L | B1 | objects that one step of the move lists |
| storage | `doLeftoverMaxAgeMs` | 86400000 | | L | B1 | rows of an upload that broke off go after this long (state.md §2.4) |
| storage | `doSessionVersionsMax` | 3 | | L | B1 | stored versions of one session file on a router that has this storage, in place of `historyMaxVersionsPerPath` (state.md §7.2) |
| locks | `fileLockDefaultTtlS` | 600 | | L | A1, B1 | advisory locks |
| locks | `fileLockMaxTtlS` | 3600 | | L | B1 | |
| locks | `locksPerPrincipalMax` | 500 | | L | B1, B3 | live locks per principal; more → `429 rate_limited` |
| locks | `editingLockTtlS` | 120 | | L | B2 | informational |
| locks | `editingLockRefreshS` | 60 | | L | B2 | |
| locks | `webdavLockTimeoutDefaultS` | 600 | | S | B3 | DESIGN §15 |
| locks | `webdavLockTimeoutMaxS` | 3600 | | L | B3 | `Infinite` is clamped to this |
| locks | `webdavLockInfinityMaxEntries` | 1000 | | L | B3 | `LOCK` Depth: infinity on a collection with more entries (or on a space root) → 403 |
| locks | `webdavLockBlockMaxS` | 900 | | L | B1, B3 | a WebDAV lock blocks device commits at most this long per (app password, path, UTC day); refreshes and re-locks do not restart it (state.md §11.3) |
| web | `editorMaxBytes` | 2097152 | | L | B2 | larger or non-UTF-8 files are read-only |
| web | `downloadPrefetchChunks` | 4 | | L | B1 | ≤ 6 connections waiting for headers (platform) |
| web | `downloadMaxChunkReads` | 45000 | 900 | L | B1 | chunk reads per download request; Free subrequests 1000 |
| web | `zipMaxChunkReads` | 45000 | 900 | L | B1 | per zip request |
| web | `zipMaxEntries` | 10000 | | L | B1 | |
| web | `shareMaxFiles` | 20 | | L | B2 | files per share-target drop |
| web | `shareMaxBytes` | 104857600 | | L | B2 | bytes per share-target drop |
| web | `shareHoldMs` | 600000 | | L | B2 | an unconfirmed share-target drop is discarded after this |
| web | `sheetInputMaxBytes` | 20971520 | | L | B2 | spreadsheet file size the SheetJS worker parses (auth.md §9) |
| web | `sheetDecompressedMaxBytes` | 209715200 | | L | B2 | total decompressed bytes of a spreadsheet's zip entries |
| web | `sheetZipEntriesMax` | 10000 | | L | B2 | zip entries in one spreadsheet |
| web | `sheetParseTimeoutMs` | 20000 | | L | B2 | the SheetJS worker is terminated after this |
| web | `sheetRowsMax` | 2000 | | L | B2 | rows rendered per sheet |
| web | `sheetColumnsMax` | 200 | | L | B2 | columns rendered per sheet |
| web | `modeChangeWaitMs` | 15000 | | L | B2 | the mode picker says "Changing…" at most this long, then that the session's machine has not changed the mode yet (D-143) |
| web | `modeKeptWaitMs` | 3000 | | L | B2 | the same for a pick of `OWNER_YES_MODES`: a machine that neither went to the mode nor refused it by then keeps it for its next agent (modes.md §6.1), and the picker says when it applies |
| web | `webLastLookMaxBytes` | 204800 | | L | B2 | the page's copy of its last look in the browser (auth.md §9, D-412); older sessions are left out until it fits |
| web | `webLastLookMaxAgeMs` | 604800000 | | L | B2 | the copy is gone after this, or when the web session ends if that is sooner |
| web | `webLastLookSessionsMax` | 60 | | L | B2 | the newest sessions that the copy holds |
| web | `leaveSendMaxBytes` | 60000 | | L | B2 | a page that closes during "Start and send" still sends a message up to this size (modes.md §8.1): a browser gives such requests of a page 64 KB in all |
| web | `leaveWaitMs` | 1000 | | L | B2 | a page that closes loses its open requests a moment before it hears that it closes: for this long a start without an answer still counts as one that was cut off so |
| web | `webLastLookWriteAfterMs` | 2000 | | L | B2 | the copy is written this long after a change, and at once when the page is hidden |
| web | `webRecordsWaitMs` | 30000 | | L | B2 | what was written live of a reply that has ended stays at most this long without its records (stream.md §8.6, D-916) |
| web | `webShellFallbackMs` | 300 | | L | B2 | the service worker shows the page it has when the network has not answered after this |
| web | `webSlowAfterMs` | 2000 | | L | B2 | a wait longer than this says what the page waits for |
| web | `webOfflineAfterMs` | 8000 | | L | B2 | without the live connection the page says "Offline" after this, or after `webSlowAfterMs` when a request has failed too |
| web | `webUndoMs` | 10000 | | L | B2 | "Undo" stays this long after an action that can be taken back |
| web | `webSentLostAfterMs` | 6000 | | L | B2 | a sent message that is in neither the queue nor the conversation for this long was taken out elsewhere |
| web | `webStartReadFirstMs` | 700 | | L | B2 | a session that starts is first read this long after the hub took the request |
| web | `webStartReadEveryMs` | 1500 | | L | B2 | and then every so often |
| web | `webStartReadLongAfter` | 30 | | L | B2 | after so many reads it is a long wait |
| web | `webStartReadLongMs` | 5000 | | L | B2 | how often a long wait is read |
| web | `webPhotoMaxEdgePx` | 2576 | | L | B2 | a photo for a message is made smaller until its long side is at most this |
| web | `webRequestTimeoutMs` | 15000 | | L | B2 | the page gives up a request without an answer and a socket that does not open after this, and tries again; uploads and downloads of files have no such limit (files-api.md §10.8, D-687) |
| web | `webTapWaitMinMs` | 500 | | L | B2 | between two tries of a message or an answer is at least this long (files-api.md §10.8, D-687) |
| web | `webTapRefusedMax` | 4 | | L | B2 | an error of the router's that may pass by itself: the page asks this often in all, then it says why (D-687) |
| web | `webTapSmallMaxBytes` | 8000 | | L | B2 | while the page is seen, only a body up to this goes out in a way that a closed page does not cut: `leaveSendMaxBytes` is for all such requests of a page together (D-687) |
| web | `webTapLookPagesMax` | 5 | | L | B2 | so many pages of `eventsPageMax` records the page looks through for a message that is a day old, before its words come back (D-687) |
| web | `webMachineFilesMax` | 5 | | L | B2 | files that a machine's or a project's page names, one line each; then it counts the rest |
| web | `webRefusedShowAfterMs` | 3600000 | | L | B2 | the list of machines and Home speak of refused uploads only after this, and a machine whose files move says after this when it was in sync last |
| webdav | `webdavPutMaxBytes` | 100000000 | 8388608 | L | B3 | DESIGN §16.1; Paid value = zone body limit (workers.dev/Free/Pro: 100 MB) |
| webdav | `webdavXmlBodyMaxBytes` | 65536 | | L | B3 | |
| webdav | `webdavXmlDepthMax` | 64 | | L | B3 | element nesting of an XML request body; deeper → `400` |
| webdav | `webdavIfConditionsMax` | 64 | | L | B3 | conditions (lock tokens and ETags) in one `If` header; more → `400` (each can cost a lookup) |
| webdav | `webdavDeadPropsMax` | 32 | | L | B1, B3 | per resource |
| webdav | `webdavDeadPropValueMaxBytes` | 4096 | | L | B1, B3 | |
| webdav | `webdavDeadPropsTotalMaxBytes` | 16384 | | L | B1, B3 | per resource |
| webdav | `webdavDeadPropsSpaceMaxBytes` | 16777216 | | L | B1, B3 | dead-property bytes per space; more → `507` for the property (SEC-10) |
| webdav | `webdavSeenTtlMs` | 86400000 | | L | B1, B3 | implied-base record lifetime |
| webdav | `webdavPropfindMaxEntries` | 10000 | | L | B3 | Depth-1 members; above → 403 `too_many_entries` |
| webdav | `webdavQuotaAvailableBytes` | 1099511627776 | | L | B3 | reported `quota-available-bytes` |
| events | `eventPayloadMaxBytes` | 262144 | | L | A2, A3, B1 | DESIGN §15; serialized `data` |
| events | `eventTextPreviewBytes` | 65536 | | L | A2 | text kept inline before offloading |
| events | `titleSecretMinBytes` | 4 | | L | A3 | from how many bytes on the end of a cut title counts as the beginning of a secret (stream.md §8.7) |
| events | `ephemeralEventTtlMs` | 3600000 | | L | B1 | in-memory ring only |
| events | `ephemeralFlushIntervalMs` | 100 | | L | A3 | runner coalesces chunks |
| events | `ephemeralBufferMaxEvents` | 2000 | | L | B1 | per session ring |
| events | `liveOutputMaxBytes` | 8192 | | L | A2 | the end of a running command's output that one live update carries, for an agent that sends the output in pieces (agents.md §8.3) |
| events | `eventsPageMax` | 200 | | L | B1 | HTTP pages and WS replay pages |
| events | `replayPageMaxBytes` | 524288 | | L | B1 | |
| events | `replayMaxEvents` | 2000 | | L | B1 | most events one `session.subscribe` replays over WS; more → `replay_too_large` (stream.md §6) |
| events | `sessionEventRetentionDays` | 90 | | L | B1 | after last activity |
| prompts | `promptQueueMax` | 20 | | L | B1 | per session |
| prompts | `promptMaxBytes` | 65536 | | L | B1, B2 | serialized `content` |
| prompts | `promptDeliveryAckTimeoutMs` | 10000 | | L | B1 | |
| auth | `setupCodeTtlMs` | 600000 | | L | B1 | DESIGN §15 |
| auth | `enrollmentCodeTtlMs` | 3600000 | | L | B1 | own-machine one-liner |
| auth | `webauthnChallengeTtlMs` | 300000 | | L | B1 | |
| auth | `webauthnTimeoutMs` | 120000 | | L | B1, B2 | |
| auth | `webSessionTtlDays` | 7 | | L | B1 | sliding idle expiry (DESIGN §15 says 30; D-82) |
| auth | `webSessionMaxAgeDays` | 30 | | L | B1 | absolute web session lifetime |
| auth | `webSessionTouchIntervalMs` | 3600000 | | L | B1 | at most one expiry write per hour |
| auth | `stepUpMaxAgeMs` | 300000 | | L | B1, B2 | a step-up passkey assertion authorizes sensitive actions this long (auth.md §4.4) |
| auth | `tokenRotationOverlapMs` | 604800000 | | L | B1 | old device token stays valid until the new one is first used, at most this long |
| auth | `adminTokenTtlMs` | 3600000 | | L | B1 | admin token lifetime, also for the bootstrap admin token; rotation keeps the expiry (auth.md §4) |
| auth | `stepUpApproveMaxAgeMs` | 900000 | | L | B1, B2 | answering an `allow_*` permission option of a session running on a laptop needs a step-up this recent (auth.md §4.4) |
| auth | `ownerYesAheadMaxMs` | 86400000 | | L | A3 | a device takes no yes of the owner, and no `endedAt`, that is dated further ahead of its own clock than this (auth.md §4.5) |
| auth | `webauthnOpenCeremoniesMax` | 1000 | | L | B1 | open challenges per deployment; oldest dropped |
| auth | `authFailuresWarnPerWindow` | 200 | | L | B1 | failed auth attempts per `rateWindowMs` (all IPs) → status warning `auth_failures_high` |
| auth | `appPasswordFailuresMax` | 10 | | L | B1, B3 | per IP per window |
| auth | `loginFailuresMax` | 20 | | L | B1 | passkey sign-in, per IP per window |
| auth | `codeFailuresMax` | 10 | | L | B1 | setup/enrollment/bootstrap code attempts, per IP per window |
| auth | `rateWindowMs` | 900000 | | L | B1 | the window for the three rows above |
| auth | `appPasswordTouchIntervalMs` | 3600000 | | L | B1 | an app password's `lastUsedAt` is written at most once per this interval; nothing caches app passwords, so a revocation takes effect at once (auth.md §7) |
| auth | `cliPollIntervalMs` | 2000 | | L | A3, C2 | the CLI and setup poll for an owner's approval at this interval: admin-token requests (auth.md §4.1), a new passkey after a setup link (auth.md §3) |
| auth | `agentTokenWarnAfterDays` | 335 | | L | B1, B2 | setup-token lasts one year |
| auth | `agentLoginWaitMs` | 900000 | | L | A2 | an agent's own sign-in on a machine, from when its screen opens (agents.md §3.10) |
| auth | `agentLoginWarnBeforeDays` | 10 | | L | A2 | warning `agent_login_expiring` this long before a login's latest end date (agents.md §3.6); Claude Code warns at the same distance |
| auth | `agentAuthCheckIntervalMs` | 3600000 | | L | A2 | a machine asks `claude auth status` again after this, or when the login or `claude` changed (agents.md §3.6); a device asks an added agent again after it, while the last answer was yes (agents.md §3.12) |
| auth | `agentAuthCheckTimeoutMs` | 60000 | | L | A2 | then such a check is given up, on every device; its caller never cuts it short (agents.md §3.6) |
| add | `enrollmentCodesOpenMax` | 5 | | L | B1 | codes for new servers that one computer, or the web app, has open at once; one more ends its oldest (auth.md §3.1) |
| add | `enrollAskIntervalMs` | 3000 | | L | B1, A3, C1 | how often a server that waits for the owner's answer asks the router, and install.sh its runner (auth.md §3.1, machine.md §6.5) |
| add | `addQuietMs` | 1800000 | | L | B1 | an add whose server used the code and was not heard for so long is `stopped`; a server that was let in and never said hello stays for so long, and a yes counts for so long (auth.md §3.1) |
| add | `machinesMax` | 16 | | L | B1 | servers that one router has at once, all that are not removed; a copied server comes in beyond it (auth.md §3, §3.1, D-616) |
| add | `addListedMs` | 604800000 | | L | B1 | 7 days: then an add that came to nothing leaves the list |
| add | `agreementWordsMax` | 40 | | L | C2, B2 | words of the one agreement of an add (machine.md §6.8) |
| add | `serverDiskMinMb` | 8192 | | L | C1 | MiB free where Docker keeps its data; with less, an add stops before the download: the image takes 2 GB, and the workspace comes after it |
| add | `serverDiskLowMb` | 15360 | | L | C1 | with less, an add says so in one line and goes on |
| add | `serverMemoryLowMb` | 3072 | | L | C1 | with less, an add says so in one line and goes on. Claude Code asks for 4 GB (code.claude.com/docs/en/setup); a server sold with 4 GB shows a little less than that, and one sold with 3 GB less than this |
| add | `serverCheckTimeoutS` | 10 | | L | C1 | each question of the look: the router, the image's registry, Docker (machine.md §6.2) |
| add | `serverClockOffMaxS` | 300 | | L | C1 | a clock that is further off is named as the reason when a secure connection fails |
| add | `serverTextMaxChars` | 160 | | L | C1, C2 | the longest text that a server says and somebody reads: a value of the look, a reason |
| add | `dockerStartWaitS` | 60 | | L | C1, C2 | longest wait until a Docker that was started answers, by install.sh or by the command that the owner runs |
| add | `dockerAgainS` | 2 | | L | C1 | between two questions to a Docker that was started, and how long a new container has to run before an add believes in it |
| add | `aptWaitS` | 900 | | L | C1, C2 | longest wait for another package job: a new server runs one at its first start; and the longest call of an install over ssh, after which the next one reads along (machine.md §6.7) |
| add | `aptAgainS` | 5 | | L | C1 | between two tries while another package job holds the lists |
| add | `serverJoinWaitS` | 30 | | L | C1 | how long install.sh waits until the hub let a server in, before it tells the program that reads along what the runner says (machine.md §6.1) |
| add | `installFollowS` | 1 | | L | C1 | how often an add that reads along with another one looks for its next lines, how often a run of `init` that waits for its turn asks for the lock, and how often an add that waits for the hub asks the runner |
| add | `installLockTries` | 10 | | L | C1 | tries to take the lock of a run of install.sh whose process has ended |
| add | `sudoAgainS` | 60 | | L | C1 | how often an add renews the answer that sudo remembers |
| add | `addConnectTimeoutMs` | 15000 | | L | C2 | ssh's `ConnectTimeout` and `ServerAliveInterval` in an add (machine.md §6.7) |
| add | `addReconnectMax` | 3 | | L | C2 | how often an add tries to reach a server again after a lost connection, looks again at one that has only just started, and begins again when the server is not as it looked; and unanswered keep-alives until a connection counts as lost (`ServerAliveCountMax`) |
| add | `addShareIdleMs` | 600000 | | L | C2 | then the shared connection of an add that was killed ends by itself (`ControlPersist`) |
| add | `addLookTimeoutMs` | 90000 | | L | C2 | one look at a server: six questions of `serverCheckTimeoutS` at most, and the connection |
| add | `addLookAgainMs` | 5000 | | L | C2 | between two looks, while the owner installs Docker himself or another add works there, and between two tries to reach a server; and how long a new server is only waited for before an add also looks at it |
| add | `addReplyMaxBytes` | 65536 | | L | C2 | the most that an add keeps of a look; the rest is dropped |
| add | `addLineMaxChars` | 1024 | | L | C2 | a longer line of a server loses its end |
| add | `addErrorsMaxBytes` | 4096 | | L | C2 | the most that an add keeps of what ssh itself says |
| add | `addSignInSeenMs` | 20000 | | L | C2 | how long an add waits after a sign-in until the hub knows of it (machine.md §6.7) |
| add | `addGpuWaitMs` | 900000 | | L | C2 | how long an add follows the setup of a server's GPU, a restart included (machine.md §6.7) |
| add | `addCallEndMs` | 2000 | | L | C2 | after its last word a call of ssh has this long to end by itself, and after a signal before it gets the next one |
| join | `joinDoorTtlMs` | 600000 | | L | B1, C2 | 10 minutes: the line for a new computer, and how far the time in an account's proof may be from the router's clock (auth.md §4.7) |
| join | `joinDoorMaxTries` | 5 | | L | B1 | so many wrong codes close a door |
| join | `joinRequestTtlMs` | 600000 | | L | B1, C2 | 10 minutes for the owner to answer, then as long to ask again; and how long a yes counts |
| join | `joinRequestsOpenMax` | 3 | | L | B1 | computers that ask at one time |
| join | `joinNumberDigits` | 3 | | L | B1, B2, C2 | a guess is right once in 1000, and each needs the owner's passkey |
| join | `joinNumbersMax` | 3 | | L | B1, C2 | numbers for one request, each after a wrong one or a time that ran out |
| join | `joinPollMs` | 2000 | | L | C2 | how often the new computer asks how its request stands |
| join | `joinDiskFreePercent` | 15 | | L | C2 | of the new computer's disk stays free after the folder is there, at most `diskReserveMaxBytes` |
| trust | `trustListMaxBytes` | 262144 | | L | S2, B1 | the text of a list of machines (trust.md §3.1) |
| trust | `trustNumberDigits` | 6 | | L | B | the number that both computers show in a join: 1 in 1,000,000 for each join (trust.md §4.2) |
| trust | `trustClockSlackMs` | 300000 | | L | S3 | 5 minutes: how far the clocks of two machines may be apart for a signed start (jobs.md §15.4) |
| trust | `orderValidMs` | 300000 | | L | S3 | a signed start may be taken this long after it was signed (jobs.md §15.2) |
| trust | `yesPageTtlMs` | 600000 | | L | S5 | 10 minutes: the local page for a yes, then it closes and the question stays (trust.md §5.2) |
| trust | `hereWaitsMax` | 20 | | L | S5 | questions of purpose `here` that wait on a computer; one more is refused, and those that wait stay (trust.md §12) |
| trust | `reviewLinesMax` | 60 | | L | S5 | lines of a held change that `lunafold review` shows; it says how many more there are (state.md §10.4) |
| trust | `reviewLineMaxChars` | 200 | | L | S5 | characters of one of these lines; it says how many more there are |
| trust | `reviewAroundLines` | 2 | | L | S5 | lines without a difference that it shows before and after |
| trust | `yesPasswordMinChars` | 8 | | L | S5 | the password of a yes key (trust.md §5.3) |
| trust | `yesArgonPasses` | 3 | | L | S5 | Argon2id for that password: the second recommended option of RFC 9106 §4 |
| trust | `yesArgonMemoryKib` | 65536 | | L | S5 | the same: 64 MiB |
| trust | `yesArgonLanes` | 4 | | L | S5 | the same |
| trust | `bringBackLookMs` | 2000 | | L | A3 | a server looks this often whether `lunafold sync reject` was run there (state.md §18.7) |
| trust | `trustRetriesMax` | 3 | | L | S2 | how often a computer begins a list again because another one was quicker (trust.md §11.3) |
| trust | `trustAnswerMaxBytes` | 1048576 | | L | S2, B1 | the lists in one answer, and always one (trust.md §11.1) |
| trust | `trustAskAgainMs` | 3600000 | | L | S2 | 1 hour: a machine that the hub gives no token asks again (trust.md §10.2) |
| trust | `removePullMaxMs` | 30000 | | L | B | how long a computer takes what a machine sent before it removes it (trust.md §18) |
| trust | `stampClockMaxMs` | 7258118400000 | | L | S2, S4 | the start of the year 2200: the most that a clock counts for in a stamp, and a server's stamp is at most twice that (state.md §18.1) |
| trust | `stampPlaces` | 64 | | L | S4 | the rest of a stamp divided by it is its machine's place, which it keeps for good, so two machines never give one number (state.md §18.1) |
| trust | `signAgainWaitMs` | 600000 | | L | S4 | 10 minutes after a computer took a list without a machine it signs what is left of that machine's changes, those that it took itself (state.md §18.8) |
| trust | `stateCompareMax` | 5000 | | L | S4 | lines in one answer about what a machine knows of its files (state.md §18.10) |
| trust | `changeNotesMax` | 10000 | | L | S4 | the paths that a device notes because a change of them was not used; beyond that they are only counted (state.md §18.4) |
| limits | `awaitingInputMaxS` | 3600 | | S | B1, A3 | then `paused(input_timeout)` (modes.md §11) |
| limits | `turnMaxDurationS` | 14400 | | S | A3 | cloud turns only |
| limits | `machineDailyRunMaxS` | 43200 | | S | B1 | then `paused(budget_exceeded)` |
| limits | `apiSpendDailyMaxUsd` | 25 | | S | B1, A3 | then `paused(budget_exceeded)` |
| starts | `runAskMs` | 10000 | | L | B1 | a device answers `job.start` within this long, after it wrote the start on its disk (files-api.md §12.2) |
| starts | `runSendMaxMs` | 60000 | | L | A3 | for this long a computer sends the `PUT` of a start again after a lost answer, with the same id (jobs.md §13.2) |
| starts | `runDataFreshMaxMs` | 600000 | | L | A3 | a start waits this long for a big file here that goes on changing (jobs.md §14.3) |
| starts | `runAnswerMs` | 45000 | | L | A3 | the longest answer of a tool: some agents end a call after 60 s (jobs.md §14) |
| starts | `runFirstLookMs` | 10000 | | L | A3 | `run` looks this long at a command that began, so an error at its start is told at once (jobs.md §14.4) |
| starts | `runSayMs` | 2000 | | L | A3 | a person in a terminal reads of a state of a start only when it lasts this long, so a quick command shows its end alone (jobs.md §14.6) |
| starts | `runHeldLookMs` | 5000 | | L | A3 | at the end of a command `run` looks at most this long whether the hub holds what it changed, while the server still sends it (files-api.md §12) |
| starts | `runCommandMaxChars` | 8000 | | L | A3, B1 | of the command of a start (jobs.md §13.2) |
| starts | `runsWaitingMax` | 8 | | L | A3 | starts that wait on one device (jobs.md §13.2) |
| starts | `runWaitMaxMs` | 86400000 | | L | A3 | a start ends when nothing moved for this long (jobs.md §13.6) |
| starts | `runSetupWaitMs` | 900000 | | L | A3 | a start on a computer waits at most this long for an install that runs there or is next (jobs.md §13.4) |
| starts | `runDataAskMs` | 300000 | | L | A3 | how often a start that waits asks again what is missing: at first after 2 s, then twice as long each time, up to this (jobs.md §13.4) |
| starts | `runShellEnvMs` | 10000 | | L | A3 | the owner's shell has this long to give its environment (§7) |
| starts | `runShellEnvKeepMs` | 3600000 | | L | A3 | then it is asked again (§7) |
| starts | `runResultsAwakeMs` | 43200000 | | L | A3 | a computer stays awake at most this long after a job's end, for its results (jobs.md §13.8) |
| starts | `flushPendingMax` | 3 | | L | A3 | files that the answer of a flush names (§3) |
| starts | `runLookMs` | 1000 | | L | A3 | between two looks of a start that waits: at its files, its big files and `runJobs`; also the first pause before a step is tried again (jobs.md §13.4) |
| starts | `runRetryMaxMs` | 30000 | | L | A3 | that pause doubles up to this (jobs.md §13.4) |
| starts | `runNoWayMs` | 30000 | | L | A3 | `no_path`, `no_room` and `month_limit` end a start only when they were the answer for this long without a break (jobs.md §13.4) |
| starts | `runLaunchMs` | 30000 | | L | A3 | `lunafold-sh` has this long to say whether the command began (jobs.md §13.5) |
| starts | `runLaunchLeaveMs` | 5000 | | L | A3 | and this long of it the end of Lunafold's program waits for that word |
| starts | `runFollowMs` | 5000 | | L | A3 | between two looks at the jobs that starts made (jobs.md §13.5), and before the second look at a database that a program has open, at a start (§3) and at an end (jobs.md §13.9) |
| starts | `runUnknownLookMs` | 600000 | | L | A3 | a start of which nobody knows whether it began is looked at every `runFollowMs` for this long, since its command can begin late (jobs.md §13.5) |
| starts | `runResultsSendMs` | 60000 | | L | A3 | the longest that one flush of a target may take: after the end of a job, before it is tried again (jobs.md §13.9), and once for a file that it could not write (jobs.md §13.4) |
| starts | `runResultsMax` | 8 | | L | A3, B1 | files and folders that a start can name to come home (jobs.md §13.12) |
| starts | `runResultKeyBytes` | 4194304 | | L | A3 | so much of a result is looked at for a key, when only the folder around it was named (jobs.md §13.12) |
| starts | `runSmallAskMs` | 2000 | | L | A3 | what the caller asks git and the project's files for a start; without an answer it goes on without it (jobs.md §14.3). `lunafold status` waits as long for the hub's list of jobs (jobs.md §13.11) |
| starts | `runApartAskMs` | 86400000 | | L | A3 | how often a computer looks whether a company or another person looks after it, which decides `runJobs` when it is absent (§1) |
| starts | `toolFileMaxBytes` | 5242880 | | L | A3 | the largest settings file of an agent into which Lunafold writes its tools (jobs.md §14) |
| starts | `databaseOfCommandHours` | 24 | | L | A1 | so long after a start its device's versions of a database count as the command's (state.md §8.3) |
| starts | `toolFileTries` | 5 | | L | A3 | so often that file is read anew when another program writes it meanwhile |
| jobs | `jobMinMs` | 10000 | | L | A3 | a shorter command that was followed to its end leaves nothing (jobs.md §4) |
| jobs | `jobStopGraceMs` | 10000 | | L | A3 | SIGTERM, then SIGKILL (jobs.md §4); whoever waits for the end gives up so long after the job's time is over (jobs.md §8) |
| jobs | `machineJobsStopS` | 15 | | L | A3 | what jobs get when their machine stops; `jobStopGraceMs` more until whoever asked gives up, which is inside `jobsStopMaxMs` (jobs.md §8) |
| jobs | `jobLastWordsMs` | 1200 | | L | A3 | after a Stop a reader waits so long for the command's last output; Claude Code kills the reader 1.5 s after its first signal (jobs.md §8) |
| jobs | `jobSignalWaitMs` | 500 | | L | A3 | before a keeper writes an end down it waits so long for the machine's own signal; macOS gives 3 s between SIGTERM and SIGKILL when it goes down (jobs.md §4) |
| jobs | `jobCheckMs` | 2000 | | L | A3 | the trial of `lunafold-sh` before an agent starts (agents.md §2.4) |
| jobs | `agentCommandMaxMs` | 7200000 | | L | A2 | Claude Code's own limit for a background command, the most it takes without a longer one for the foreground too (agents.md §2.4) |
| jobs | `jobOutputMaxBytes` | 67108864 | | L | A3 | of one job on the disk, and of the agent's copy (jobs.md §3, §4) |
| jobs | `jobOutputHeadBytes` | 1048576 | | L | A3 | the first part, which always stays (jobs.md §4) |
| jobs | `jobRecordMaxBytes` | 1048576 | | L | A3 | one record of a job's folder; a command line of Linux's most, 128 KiB, stands in it twice (jobs.md §2.1) |
| jobs | `jobsDiskMaxBytes` | 2147483648 | | L | A3 | all jobs of one jobs folder (jobs.md §11) |
| jobs | `jobKeepDays` | 7 | | L | A3 | after the end (jobs.md §11) |
| jobs | `jobCleanMs` | 3600000 | | L | A3 | how often the store cleans up, and the age at which a leftover goes (jobs.md §2.1, §11) |
| jobs | `jobsRunningMax` | 64 | | L | A3 | above it a command runs without a keeper (jobs.md §3) |
| jobs | `jobProcessesMax` | 12288 | | L | A3 | on a machine: a command may start more until the agents' user has so many more processes and threads than when the command started, so that a Stop can still start; less where the container has less room (jobs.md §4) |
| jobs | `jobMemoryScore` | 500 | | L | A3 | `oom_score_adj` of a command: when the memory runs out it goes before the agents and its keeper (jobs.md §4) |
| jobs | `jobWorkedMs` | 60000 | | L | A3 | a keeper notes at most this often that its job works (jobs.md §2.1) |
| jobs | `jobWorkCpuMs` | 1000 | | L | A3 | processor time that counts as work (jobs.md §5) |
| jobs | `jobQuietMs` | 600000 | | L | A3 | without output and processor time for so long a job is quiet (jobs.md §5) |
| jobs | `jobMaskMarginBytes` | 16384 | | L | A3 | how far a read looks back for the beginning of a key (jobs.md §6) |
| jobs | `jobMaskMinChars` | 8 | | L | A3 | a shorter value of an environment file is not masked (jobs.md §6) |
| jobs | `jobToolChars` | 10000 | | L | A3 | output in one answer to an agent (jobs.md §7), and in one part of an output that somebody follows (§12) |
| jobs | `jobWaitMaxS` | 3600 | | L | A3 | one `jobs_wait` (jobs.md §7) |
| jobs | `jobWaitGatherMs` | 60000 | | L | A3 | failures after an answer are gathered for so long (jobs.md §7) |
| jobs | `jobWaitsMax` | 3 | | L | A3 | waits that ran out, in one reply (jobs.md §7) |
| jobs | `jobProgressMs` | 5000 | | L | A3 | a sign of life while `jobs_wait` waits (jobs.md §7) |
| jobs | `jobNoteMax` | 5 | | L | A3 | jobs in the text in front of a prompt (jobs.md §9) |
| jobs | `jobNameMaxChars` | 60 | | L | A3 | a command's name in that text is cut at so many characters (jobs.md §9) |
| jobs | `jobResumeMaxPerHour` | 3 | | L | A3 | prompts of Lunafold's own after a restart, for one session (jobs.md §9.1) |
| jobs | `jobResumeMaxAgeMs` | 86400000 | | L | A3 | a job that was cut off longer ago is only named (jobs.md §9.1) |
| jobs | `jobScanMs` | 1000 | | L | A3 | how often the store looks at the folders (`JobStore.Watch`) |
| jobs | `jobsReportMax` | 50 | | L | A3, B1 | jobs in a device's status (jobs.md §10) |
| jobs | `jobReportMs` | 86400000 | | L | A3, B1 | how long an ended job of a session stays in it, and any ended job in `DeploymentStatus.jobs` (jobs.md §10) |
| jobs | `runnerRestartDelaysMs` | [1000, 5000, 15000, 60000] | | L | A3 | while a job runs: the waits before the inner process of a server's runner starts again; the last one repeats (machine.md §1.5) |
| jobs | `runnerCalmMs` | 600000 | | L | A3 | an inner process that ran for so long begins those waits anew |
| jobs | `runnerLeaveMs` | 2000 | | L | A3 | what an inner process left of its agents has so long to end by itself |
| jobs | `runnerAskMs` | 10000 | | L | A3 | the longest that the outer process waits to hear whether a job runs |
| jobs | `runnerToldMs` | 1000 | | L | A3 | between two looks of a server that waits for its list, or that the hub refused for good: did a computer of the owner's let it in (trust.md §17, machine.md §1.5) |
| jobs | `jobsStopMaxMs` | 28000 | | L | A3 | from a stop signal on, the longest that all calls together which stop the jobs may take, inside `machineStopTimeoutS` (jobs.md §8) |
| jobs | `jobReadMaxBytes` | 65536 | | L | A3, B1 | output in one answer to `job.read` (jobs.md §12) |
| jobs | `jobFindMaxChars` | 100 | | L | B1 | the text that a `job.read` looks for (jobs.md §12) |
| jobs | `jobEndKeepBytes` | 65536 | | L | A3, B1 | the end of an output that the router keeps for `jobKeepDays` (jobs.md §12) |
| jobs | `jobAnswerMs` | 10000 | | L | A3, B1 | a device has so long to answer, and leaves out an older question (jobs.md §12) |
| jobs | `jobRemoteWaitMs` | 20000 | | L | A3, B1 | the longest wait for news in one `job.read` (jobs.md §12) |
| jobs | `jobFormsMax` | 16 | | L | A3 | kinds of counts that are followed in one output (jobs.md §6.4) |
| jobs | `jobAsksMax` | 8 | | L | B1 | open questions to one device; a Stop is none of them (jobs.md §12) |
| agents | `hookFastPathMs` | 1000 | | L | A2, A3 | UserPromptSubmit and PreToolUse answer budget |
| agents | `hookPermissionTimeoutS` | 3600 | | L | A2 | `timeout` written into the PermissionRequest hook |
| agents | `hookSessionEndBudgetMs` | 500 | | L | A2 | fire-and-forget |
| agents | `hookPromptMs` | 8000 | | L | A2, A3 | while Lunafold's own sessions are off: all steps of UserPromptSubmit together, below the 10 s after which Claude Code gives the hook up (agents.md §4.3) |
| agents | `hookComeBackMs` | 6000 | | L | A2 | how long prompts wait for the connection after a sleep, once and inside `hookPromptMs`; after any other break `hookFastPathMs` (agents.md §4.1) |
| agents | `terminalRestMs` | 5000 | | L | A2, A3 | how long a terminal's session rests after a reply before its lease goes back, so that a prompt typed at once finds it (modes.md §5.7) |
| agents | `terminalFlushMs` | 10000 | | L | A3 | how long the upload of the conversation at that rest may take; past it the lease goes back with `needed: true` (modes.md §5.7) |
| agents | `hookAgainMs` | 1000 | | L | A2 | the least time between the first time a prompt is held back and a prompt that counts as sent again (agents.md §4.4) |
| agents | `terminalWatchMs` | 1000 | | L | A2, A3 | how often the lease of a terminal's session is looked after, and asked for again while a reply runs without one (modes.md §5.7) |
| agents | `conversationKeepBytes` | 67108864 | | L | A2 | pieces of conversations that were fetched and are not in place yet, all together; past it the oldest go first (state.md §13.4) |
| agents | `claudeCodeMinVersion` | 2.1.327 | | P | A2, C1 | `CLAUDE_CODE_EXECUTABLE` floor (acp.md §2) |
| agents | `acpProtocolVersion` | 1 | | L | A3 | `CLAUDE_AGENT_ACP_PROTOCOL=v1` |
| agents | `claudeAgentAcpVersion` | 0.118.1 | | L | A2, C1 | exact pin |
| agents | `setModeWaitMs` | 30000 | | L | A3 | how long a runner waits for the agent's answer to ACP `session/set_mode`: a mode change, a new session, a resume, which tries once more (agents.md §2.4, §3.2, D-343) |
| agents | `agentFollowUpMs` | 5000 | | L | A3 | how long a runner waits for what the agent does right after an answer: its report that it left plan mode (agents.md §2.4), the allow rule it writes (agents.md §3.9) |
| agents | `promptSetupWaitMs` | 5000 | | L | A3 | how long a machine holds a prompt or a new session back while it takes the stored setup, so that a removed permission no longer counts (state.md §14.6, D-908) |
| agents | `trustItemsMax` | 256 | | L | A2, A3, B1 | items a device lists for a session folder's own commands, and the router keeps in one record of a folder; those past it are folded into one item of group `more` (agents.md §3.9, D-344) |
| agents | `trustNameMaxChars` | 64 | | L | A2, B1, B2 | a folder trust item's name is cut at this many characters (agents.md §3.9) |
| agents | `trustNamesShown` | 2 | | L | A3, B2 | names the trust card and the "New in this folder" line show per group before "..." (agents.md §3.9) |
| agents | `trustFileMaxBytes` | 1048576 | | L | A2 | a file of a session folder up to this size is listed by what stands in it; a larger one is one item named by the file, and its digest covers all of it (agents.md §3.9) |
| agents | `trustReadMaxBytes` | 268435456 | | L | A2 | what a device reads of all files of one list together; those that no longer fit are one item, by name, size and time (agents.md §3.9, D-888) |
| agents | `trustTreeMaxEntries` | 100000 | | L | A2 | entries a device reads of one `commands`, `agents` or skill plugin folder, and of the skill folders of Codex's; those past it are one item, by name, size and time, and three times as many start nothing (agents.md §3.9, §8.9, D-888) |
| agents | `trustGrantItemsMax` | 4096 | | L | B1 | digests of a `trust` in `session.create` and `lease.granted`: the folder's and its parents' records first, then the newest others of the space (files-api.md §10.3) |
| agents | `trustListMaxPercent` | 1 | | L | A3 | the most of a laptop's time that listing the folders Claude trusts there may take (agents.md §3.9) |
| agents | `npmMinReleaseAgeDays` | 1 | | L | A3 | a laptop installs a version of an npm tool, and of what it pulls in, only when it is at least this old (agents.md §5.1) |
| agents | `npmInstallTimeoutMs` | 300000 | | L | A3 | the most that the checks of one npm tool may take on a laptop, and then its install (agents.md §5.1) |
| agents | `npmKillGraceMs` | 2000 | | L | A3 | an npm that ran out of time gets this long between the first signal and the last one (agents.md §5.1) |
| agents | `npmRetryHours` | [1, 24] | | L | A3 | hours until a laptop tries an npm tool again after the first failure, and after each later one (agents.md §5.1) |
| agents | `agentScanMs` | 60000 | | L | A3 | a laptop looks for the programs of the agent profiles at most this often (agent-profiles.md §2) |
| agents | `ownAgentsMax` | 16 | | L | A3 | files of agents the person added that count, in the order of their names (agent-profiles.md §8) |
| agents | `ownAgentFileMaxBytes` | 16384 | | L | A3 | the size of one such file; a larger one counts as wrong (agent-profiles.md §8) |
| agents | `agentProbeTimeoutMs` | 30000 | | L | A2, A3 | how long a device waits for one short command of an agent's own (its version, its sign-in status, the check of the settings); then it ends the command and what it started (agent-profiles.md §2.2). `claude auth status` has a limit of its own, `agentAuthCheckTimeoutMs` |
| agents | `agentHelloTimeoutMs` | 60000 | | L | A2, A3 | how long an agent of the list may take from its start to its answer to a first session (agent-profiles.md §11.4) |
| agents | `agentHelloNoiseMaxBytes` | 65536 | | L | A3 | what an agent of the list may print at its hello or its sign-in that is no answer, such as a banner; past it the agent is ended (agent-profiles.md §11.4). Also how much of a sign-in's screen on a server a computer keeps, to find the address in it to which the maker's page comes back (agents.md §3.12) |
| agents | `agentHelloMaxBytes` | 16777216 | | L | A3 | all that it may print then, so also a line without an end (agent-profiles.md §11.4) |
| agents | `agentFamilyLookMs` | 500 | | L | A3 | how often a device looks meanwhile at what the agent started: what it started and left in between is not found (agent-profiles.md §11.4) |
| agents | `agentPackageMinAgeMs` | 604800000 | | L | tools/agents | an npm package, and each one that it brings, comes into the list only when npm has had it for this long: most bad ones are found and gone by then (agent-profiles.md §11.6). Only `tools/agents/refresh.mjs` reads it |
| agents | `agentSignInTimeoutMs` | 900000 | | L | A2 | an agent's own sign-in, from the person's tap until the agent says that it worked (agent-profiles.md §11.5); as `agentLoginWaitMs` |
| agents | `agentSignInOpenWaitMs` | 2000 | | L | B1 | how long the router waits for a computer to say that it opened no window for a sign-in (files-api.md §12.1); a computer says so at once |
| agents | `agentSignInLineMaxBytes` | 65536 | | L | A2, C2 | one line between the two halves of a sign-in on a machine, without its end; a longer one ends the sign-in (agents.md §3.11) |
| agents | `agentDownloadMaxBytes` | 1073741824 | | L | A3 | an agent's download stops past this; the largest of the list was 603 MB on 2026-12-23, Muse Code for an Intel Mac (agent-profiles.md §11.2) |
| agents | `addedAgentsMax` | 10 | | L | A3 | agents that the owner can add (`settings.agents`, D-734) |
| agents | `deviceAgentModesMax` | 16 | | L | B1 | names of modes, and ways to sign in, that the router keeps of one agent of a device (files-api.md §12) |
| agents | `agentStartTimeoutMs` | 60000 | | L | A2 | an added agent has this long to answer its first ACP request (agents.md §3.12) |
| agents | `agentChangeTimeoutMs` | 300000 | | L | B1 | from the `session.create` of a change of the agent until the new agent has answered (handoff.md §13), without the waits for the folder's trust, for the old agent's files and for the project; also how long a change waits for an agent that its device still sets up |
| agents | `agentInstallDelaysMs` | [60000, 300000, 1800000, 7200000] | | L | A3 | the pauses after a failed install of an added agent; the last one repeats (agents.md §3.12) |
| agents | `agentSetUpWaitMs` | 300000 | | L | A3 | how long `lunafold agent login` and `agent key` wait until the daemon or the runner has the agent ready to sign in to (agents.md §3.12) |
| agents | `agentSlowMs` | 10000 | | L | B2 | a page says that an agent has not answered yet once its start took this long (agents.md §3.12) |
| agents | `agentLineMaxBytes` | 33554432 | | L | A2 | one line that an agent at the basic level sends, and one message that it sends in parts; past it the agent is ended. A picture makes a line of many megabytes (agent-profiles.md §6) |
| agents | `agentErrorMaxChars` | 300 | | L | A3 | what an error says in an agent's own words (agents.md §3.12) |
| agents | `handoverEarlierMax` | 16 | | L | B1 | earlier sessions of a conversation that a `handoverFrom` names, the newest ones (handoff.md §13) |
| agents | `handoverReadMaxMs` | 120000 | | L | A3 | how long a prompt waits while the sessions before its own are read for a handover (agent-profiles.md §7) |
| agents | `handoverSweepMs` | 86400000 | | L | A3 | a device looks this often whether the sessions of its handover files still exist (agent-profiles.md §7) |
| agents | `agentUnpackedMaxBytes` | 3221225472 | | L | A3 | what an archive may hold when it is unpacked (agent-profiles.md §11.2) |
| agents | `agentFilesMax` | 100000 | | L | A3 | files and folders an archive may hold (agent-profiles.md §11.2) |
| agents | `handoverWholeMaxBytes` | 131072 | | L | A2 | a conversation whose text is at most this long is handed over whole, a longer one as a digest (agent-profiles.md §7) |
| agents | `handoverRecentMaxBytes` | 49152 | | L | A2 | the latest part of a digest; one message there takes at most about half (agent-profiles.md §7) |
| agents | `handoverPromptsMaxBytes` | 16384 | | L | A2 | the user's earlier messages in a digest, the first at most half; also its summary, and its plan (agent-profiles.md §7) |
| agents | `handoverRecentTurns` | 3 | | L | A2 | the latest turns whose tool results are in a handover (agent-profiles.md §7) |
| agents | `handoverResultMaxBytes` | 2000 | | L | A2 | one such tool result: its first and its last half of this; in a digest also one earlier message of the user, and the list of changed files (agent-profiles.md §7) |
| agents | `handoverLineMaxBytes` | 300 | | L | A2 | the line of a tool call in a handover (agent-profiles.md §7) |
| projects | `projectsPerSpaceMax` | 1000 | | L | B1 | projects of a space, those whose folder is gone too; past it the router adds none (state.md §17.5) |
| projects | `projectListMaxBytes` | 1048576 | | L | B1 | the stored list of a space's projects, one row; past it, as past `projectsPerSpaceMax`, the router adds none (state.md §17.5) |
| projects | `keepHereFoldersMax` | 200 | | L | A1, B1 | folders kept on one computer: in the list of a device, and closed at the router (keep-here.md) |
| projects | `keepHereWaitMs` | 10000 | | L | A3 | how long a click waits for its end before it says that the rest follows (keep-here.md §4) |
| projects | `keepHereAskMs` | 15000 | | L | B1 | how long the router waits for the computer that a page asked (files-api.md §6.2) |
| projects | `keepHereAgainMs` | 60000 | | L | A3 | a click that is not at its end is tried again after this long |
| projects | `keepHereLookMs` | 1000 | | L | A3 | and this often while it only waits for something that is on its way here |
| projects | `trayProjectsMax` | 15 | | L | A3 | projects in the menu bar, last used first |
| projects | `trayProjectsLookMs` | 5000 | | L | A3 | the menu asks for the projects at most this often: a status comes far more often than they change |
| projects | `trayProjectsOrderMs` | 600000 | | L | A3 | and puts them in order again this often on a system that does not say when its menu opens |
| projects | `projectFormerRootsMax` | 5 | | L | B1 | former places kept per project, newest first, each with the time it was left, for the sessions that were started there; an older one stays too while such a session is there (state.md §17.4) |
| projects | `projectActiveDays` | 30 | | L | A3, B2 | lists show the projects used this recently first, and only count the others until asked |
| projects | `gitFileMaxBytes` | 4096 | | L | B1 | the router reads at most this much of a `.git` file (state.md §17.3) |
| values | `sealPadBytes` | 256 | | L | A3, B2 | a value is padded to a multiple of this before it is sealed, so that the length shows little (values.md §2.3) |
| values | `valueFileMaxBytes` | 65536 | | L | A3, B1 | the largest environment file that is sealed; a larger one is left out and named (values.md §4.1) |
| values | `valueNamesMax` | 500 | | L | A3, B1 | names of values the router keeps for one file; those past it are sealed all the same (values.md §4.1) |
| values | `valueNameMaxChars` | 64 | | L | A3, B1 | a longer name never reaches the router (values.md §4.1) |
| values | `valueFilesPerProjectMax` | 50 | | L | A3 | environment files found in one project; those past it are left out and named (values.md §4.1) |
| values | `valueScanEntriesMax` | 50000 | | L | A3 | files and folders a computer looks at in one project to find them (values.md §4.1), and in all folders outside every repository together (§4.5) |
| values | `valueFilesMax` | 2000 | | L | B1 | environment files the router keeps in all; a new one past it → `413 too_large` (values.md §4.2) |
| values | `valueCopiesPerRequestMax` | 8 | | L | A3, B1 | copies in one `PUT /v1/values/files`, which keeps its body under `jsonBodyMaxBytes`; a computer sends the others in further requests (values.md §4.2) |
| values | `valuesPassIntervalMs` | 30000 | | L | A3 | how often a machine compares its environment files with what it was given, and how long an empty one makes a new text wait (values.md §6.2) |
| agents | `codexMinVersion` | 0.171.0 | | P | A2, C1 | the oldest Codex that Lunafold starts (agents.md §8.1), and whose sessions a computer syncs (§8.5) |
| agents | `codexOldQuietMs` | 3600000 | | L | A2 | a file of Codex that a version below `codexMinVersion` made counts as open until nothing was written to it for this long: that version takes no lock (agents.md §8.4) |
| agents | `codexAcpVersion` | 2.16.1 | | L | A2, C1 | exact pin of `@agentclientprotocol/codex-acp` (agents.md §8.1) |
| agents | `agentLockWaitMs` | 5000 | | L | A2 | how long a device waits for the lock that an agent's programs take before they open a session; they hold it for milliseconds (agents.md §8.4) |
| agents | `codexInstallTimeoutMs` | 1200000 | | L | A3 | each install of Codex or its adapter on a machine and, separately, its wait for another one: Codex is one download of 164 MB, and one that is cut starts from the beginning (machine.md §1.7) |
| agents | `agentSandboxCheckMs` | 30000 | | L | A3 | the longest a machine waits for an agent's own word on its sandbox, which takes milliseconds; no answer is no yes, and the machine asks again (agents.md §8.10) |
| agents | `agentNamesMaxBytes` | 4194304 | | L | A2 | a device reads at most this much of the file in which an agent keeps its sessions' names, from the end, where the newest are (agents.md §8.5) |
| agents | `codexTrustMaxBytes` | 16777216 | | L | A2 | what the files of one folder trust list of Codex's may have together; past it nothing starts (agents.md §8.9) |
| agents | `trustParseMaxBytes` | 134217728 | | L | A2 | the memory that reading one `config.toml` of a project may take, counted from its marks before it is parsed; past it the file is one item (agents.md §8.9) |
| values | `valuesReadyWaitMs` | 10000 | | L | A3 | the longest that a machine asks for a project's values and waits for them before an agent starts (values.md §6.5) |
| values | `valuesLookIntervalMs` | 15000 | | L | A3, B1 | how often a computer asks its disk for the size and time of the environment files it knows (values.md §4.5); and how far off the time of one edit can be when it is sent again (§4.2); and how much older than a look at `lunafold status` something is that the look has shown for sure (state.md §18.5) |
| values | `valuesSearchIntervalMs` | 1800000 | | L | A3 | how often a computer searches its projects, without a question to the router, for an environment file that no time on the disk tells it of: the first one of a folder, or one that a rule file or git lets go by now, and the folders outside every repository for one that holds such a file (values.md §4.5) |
| values | `valuesForgetAfterMs` | 86400000 | | L | A3 | how long a project's folder is gone before its computer lets the router forget its environment files (values.md §4.6) |
| values | `valuesLockPollMs` | 50 | | L | A3 | how often a process asks for a lock on the values' files that another one holds (values.md §4.5) |
| values | `valueSecretMinBytes` | 8 | | L | A3 | a shorter value stays in chats as it is; also the shortest run of letters and digits that makes a value look like a secret (values.md §6.7) |
| values | `valueSecretPlainMinBytes` | 16 | | L | A3 | a word of lower case letters, and a value whose name does not say that it is a secret, is replaced in chats from this length on (values.md §6.7) |
| values | `valueSecretLineMinBytes` | 24 | | L | A3 | one line of a value on several lines is replaced in chats from this length on; also the shortest base64 text that starts with `/` and is no path (values.md §6.7) |
| values | `valueHaveFilesMax` | 500 | | L | A3, B1 | the files that a computer says it has, in one request (values.md §10.5) |
| values | `valuesNewPlaceWaitMs` | 3600000 | | L | B1 | the hour that the values of a new computer wait at a place that is new to the owner's computers; also how long a computer is in before its place counts and it can end that wait (values.md §10.3) |
| values | `ownerPlacesDays` | 90 | | L | B1 | how long a place counts after that one of the owner's computers was last there (values.md §10.3) |
| values | `ownerPlacesMax` | 32 | | L | B1 | places that the router keeps for each of the owner's computers; the one that was not used longest goes first (values.md §10.3) |
| values | `ownerPlaceNoteMs` | 86400000 | | L | B1 | a known place is written again at most this often (values.md §10.3) |
| values | `ownerKeysMax` | 0 | | L | B1 | passkeys that can have an owner's key at one time. 0 keeps the whole part switched off, until a passkey was tried on real devices; then 4 (values.md §11.1) |
| values | `ownerKeyAfterMs` | 10000 | | L | B2 | how long the page lets the owner's computers send before it opens the owner's copies, while one that has them is on (values.md §11.4) |
| copies | `copyChangesMaxBytes` | 1048576 | | L | A3 | the whole list of what a commit changes, as JSON; also, a larger file is not compared line by line (D-827) |
| copies | `copyChangesFileMaxBytes` | 131072 | | L | A3 | the text of one file's changes in it; past it the first whole hunks stay (D-827) |
| copies | `copyChangesFilesMax` | 500 | | L | A3 | the files in it; the others are only counted (D-827) |
| copies | `copyChangesNamesMaxBytes` | 16384 | | L | A3 | the names of files that one git command gets, half of what a command may have on Windows; more files take more commands (D-827) |
| copies | `copyCloneMaxMs` | 60000 | | L | A3 | the most that cloning one package folder may take; past it the folder is left out. 60,000 small files took 4 to 23 s on a busy Mac on 2026-12-24 (D-829) |
| project | `projectReadyWaitMs` | 300000 | | L | A3, B1 | the longest that a message waits until its project is ready on a machine (environment.md §10.1); as long the new agent of a change needs no answer for that (handoff.md §13) |
| project | `projectReadyShowMs` | 1000 | | L | A3 | a wait shorter than this shows no line in the chat (environment.md §10.3) |
| project | `projectReadyPollMs` | 200 | | L | A3 | how often such a wait looks whether the session leaves or the owner pressed Stop (environment.md §10.1) |
| project | `projectLooksMax` | 3 | | L | A3 | looks at a project's files in one wait: files that change all the time do not hold the message back (environment.md §10.2) |
| project | `projectRetryMaxMs` | 86400000 | | L | A3 | the longest pause before what failed is tried again: it begins with `projectReadyWaitMs` and doubles with each failure (environment.md §10.2) |
| project | `projectJobsMax` | 2 | | L | A3 | projects that one machine makes ready at the same time (environment.md §10.2) |
| project | `projectJobMemoryBytes` | 2147483648 | | L | A3 | a second one only on a machine with this much memory for each (environment.md §10.2) |
| project | `projectOomScoreAdj` | 500 | | L | A3 | `oom_score_adj` of the programs that make a project ready: without memory they end first, not the runner or an agent (environment.md §10.2) |
| project | `projectUnitsMax` | 8 | | L | A3 | folders with packages of their own that are made ready in one project (environment.md §2) |
| project | `projectServicesMax` | 8 | | L | A3 | databases of one project (environment.md §2.3) |
| project | `projectFolderDepth` | 2 | | L | A3 | how deep below a project's folder its units are looked for (environment.md §2) |
| project | `projectFolderEntriesMax` | 10000 | | L | A3 | files and folders that are looked at to find them (environment.md §2) |
| project | `projectFileReadMaxBytes` | 2097152 | | L | A3 | a larger file of a project is not read (environment.md §2) |
| project | `projectLockReadMaxBytes` | 67108864 | | L | A3 | a lock file, looked through while packages are installed (environment.md §5) |
| project | `projectYamlLineMaxBytes` | 16384 | | L | A3 | no YAML with a longer line is read (environment.md §2.4) |
| project | `projectAskedMaxBytes` | 256 | | L | A3 | the longest range of versions that is read (environment.md §2.1) |
| project | `projectNamesMax` | 100 | | L | A3 | names of values that are reported missing (environment.md §2.4) |
| project | `projectNamesShownMax` | 10 | | L | A3 | names in one sentence (environment.md §2.4) |
| project | `projectNameLookupsMax` | 2000 | | L | A3 | names of a project that are looked up (environment.md §2.4) |
| project | `projectComposeServicesMax` | 500 | | L | A3 | services of a Compose file that are read (environment.md §2.4) |
| project | `projectRequirementsMax` | 32 | | L | A3 | requirements files that are read (environment.md §2.4) |
| project | `projectToolLimitMs` | 600000 | | L | A3 | the longest that getting a tool takes (environment.md §4) |
| project | `projectPackagesLimitMs` | 1800000 | | L | A3 | the longest that an install of packages takes (environment.md §5) |
| project | `projectSetupLimitMs` | 1800000 | | L | A3 | the longest that `.lunafold/setup.sh` runs (environment.md §6) |
| project | `projectSetupTriesMax` | 3 | | L | A3 | how often a `.lunafold/setup.sh` that fails is tried, for one content (environment.md §6) |
| project | `projectAskLimitMs` | 60000 | | L | A3 | a program that is only asked something (environment.md §3) |
| project | `projectAnswerMaxBytes` | 16777216 | | L | A3 | what is kept of its answer (environment.md §3) |
| project | `projectCleanLimitMs` | 600000 | | L | A3 | taking away what a failed step left (environment.md §3) |
| project | `projectKillGraceMs` | 2000 | | L | A3 | between SIGTERM and SIGKILL for a program that is ended (environment.md §3) |
| project | `projectWordsMax` | 300 | | L | A3 | characters of the line that says why a step failed (environment.md §3) |
| project | `projectTailBytes` | 65536 | | L | A3 | the end of a program's output, where that reason is looked for (environment.md §3) |
| project | `projectIdleMs` | 180000 | | L | A3 | an install that does nothing for this long is ended (environment.md §3) |
| project | `projectIdleCpuMs` | 50 | | L | A3 | processor time in `projectIdleMs` that still counts as nothing (environment.md §3) |
| project | `projectRoomCheckMs` | 1000 | | L | A3 | how often the free room is looked at while a program runs (environment.md §3) |
| project | `projectToolRoomBytes` | 1073741824 | | L | A3 | room that a tool may need beside the reserve of the disk (data.md §5.5, environment.md §3) |
| project | `projectPackagesRoomBytes` | 1073741824 | | L | A3 | the same for packages (environment.md §3) |
| project | `projectServiceRoomBytes` | 268435456 | | L | A3 | the same for a new database (environment.md §3) |
| project | `projectArchiveMaxBytes` | 536870912 | | L | A3 | the largest archive of a tool (environment.md §4) |
| project | `projectArchiveUnpackedBytes` | 2147483648 | | L | A3 | the same, unpacked (environment.md §4) |
| project | `projectVersionsMaxBytes` | 33554432 | | L | A3 | the largest list of versions of a tool's maker (environment.md §4) |
| project | `projectFetchIdleMs` | 30000 | | L | A3 | a download without a byte for this long starts again where it stopped (environment.md §4) |
| project | `projectFetchTries` | 4 | | L | A3 | tries in a row that bring nothing until it fails (environment.md §4) |
| project | `projectServiceStartMs` | 60000 | | L | A3 | the longest that a database takes to answer after its start (environment.md §7) |
| project | `projectServiceAskMs` | 5000 | | L | A3 | one answer of a database (environment.md §7) |
| project | `projectServicesStopMs` | 5000 | | L | A3 | the end of all databases when the runner stops (environment.md §7) |
| project | `postgresSharedBuffers` | 32MB | | L | A3 | `shared_buffers` of a Postgres (environment.md §7) |
| project | `redisDatabaseMax` | 9999 | | L | A3 | the highest number of a database in a Redis address (environment.md §7) |
| project | `projectPython` | 3.13 | | P | A3 | the Python of a project that names none (environment.md §4) |
| project | `projectPythonOldest` | 3.10 | | P | A3 | the oldest that is tried when packages do not install (environment.md §4) |
| project | `projectPnpm` | 10.34.10 | | P | A3 | pnpm for `lockfileVersion` 9.0 and for no lock file (environment.md §4) |
| project | `projectPnpmLock6` | 8.15.9 | | P | A3 | pnpm for `lockfileVersion` 6 (environment.md §4) |
| project | `projectPnpmLock5` | 7.33.5 | | P | A3 | pnpm for `lockfileVersion` 5 (environment.md §4) |
| project | `projectYarnClassic` | 1.22.22 | | P | A3 | yarn for a lock file of yarn 1 (environment.md §4) |
| project | `projectYarn` | 4.19.0 | | P | A3 | yarn for a `yarn.lock` of version 10 or later (environment.md §4) |
| project | `projectYarnLock4` | 3.0.2 | | P | A3 | yarn for a `yarn.lock` of version 4 (environment.md §4) |
| project | `projectYarnLock5` | 3.1.1 | | P | A3 | of version 5 |
| project | `projectYarnLock6` | 3.8.7 | | P | A3 | of version 6 |
| project | `projectYarnLock8` | 4.13.0 | | P | A3 | of version 8 |
| project | `projectYarnLock9` | 4.14.1 | | P | A3 | of version 9 |
| project | `projectBun` | 1.5.0 | | P | A3 | bun of a project that names no version (environment.md §4) |
| project | `projectPoetry` | 2.5.3 | | P | A3 | poetry of a project without a `poetry.lock` (environment.md §4) |
| project | `projectPoetryLock1` | 1.8.5 | | P | A3 | poetry for a `poetry.lock` that does not say who wrote it (environment.md §4) |
| project | `projectPackaging` | 26.3 | | P | A3 | poetry's own `packaging` is older than this (environment.md §4) |
| project | `projectSetuptools` | 82.0.0 | | P | A3 | the setuptools in a `.venv` up to Python 3.11 is older than this (environment.md §5) |
| project | `projectPipenv` | 2024.4.1 | | P | A3 | pipenv (environment.md §4) |
| project | `gitAuthorMaxBytes` | 256 | | L | A2, A3 | a longer name or address of git's author is left out (agents.md §5) |
| project | `projectUv` | 0.14.0 | | P | A3 | the uv that a computer fetches (environment.md §11.4); the image has the same one |
| project | `computerProjectDays` | 14 | | L | A3 | a new computer gets the projects ready that had a session or a change within this many days (environment.md §11.5) |
| project | `computerListMs` | 300000 | | L | A3 | how often a computer looks at the times of Homebrew's folders, of the runtimes and of what its managers wrote last (environment.md §11.1) |
| project | `computerLookMs` | 10000 | | L | A3 | how often a new computer looks while files or lists are on their way, and whether something changed that it reads, such as `getReady` (environment.md §11.5) |
| project | `computerInstallQuietMs` | 60000 | | L | A3 | a computer looks at the packages of a project once nothing changed them for so long (environment.md §11.2), and says of a half install that it did not end no sooner (§11.3) |
| project | `computerListNamesMax` | 500 | | L | A3 | formulae, casks, taps and runtimes in a computer's list, of each (environment.md §11.1) |
| project | `computerRecordsMax` | 200 | | L | A3 | installed lock files in it, the newest installs first (environment.md §11.2), and as many databases (§11.1) |
| project | `computerInstallRoomPercent` | 150 | | L | A3 | the room that an install needs, as a share of its size on the computer that has it (environment.md §11.5) |
| project | `computerInstallsMax` | 2 | | L | A3 | installs at the same time on a computer with at least `computerInstallsCpus` processors and `computerInstallsMemory` of memory; else one (environment.md §11.5) |
| project | `computerInstallsCpus` | 8 | | L | A3 | see `computerInstallsMax` |
| project | `computerInstallsMemory` | 16000000000 | | L | A3 | bytes; see `computerInstallsMax` |
| project | `computerCopyFileMaxBytes` | 52428800 | | L | A3 | a larger file of a project is left out of the copy that an install works in (environment.md §11.4) |
| project | `homebrewInstallTimeoutMs` | 1800000 | | L | A3 | the longest that one call of `brew install` may take (environment.md §11.5) |
| project | `homebrewIdleMs` | 600000 | | L | A3 | a call of `brew` that writes nothing and hardly uses a processor for so long is ended (environment.md §11.5) |
| project | `databaseFilesMax` | 4 | | L | A3 | Compose files of one database in a computer's list: one with more is not noted (environment.md §11.1) |
| project | `databaseReadMs` | 5000 | | L | A3 | the longest that Docker Compose may take to read a project's Compose file on a computer (environment.md §11.7) |
| project | `databaseReadTries` | 3 | | L | A3 | so many looks ask it about the same files while it takes longer than that; then a line says that Docker cannot read them (environment.md §11.7) |
| project | `databaseRoomBytes` | 2500000000 | | L | A3 | the room that fetching the image of one database needs beside the reserve (environment.md §11.7) |
| copies | `copyGitMinVersion` | 2.38.0 | | L | A3 | the git that own copies need: `git merge-tree --write-tree` came with it (copies.md §4) |
| copies | `copyNameMaxChars` | 40 | | L | A3 | a copy's name, in its folder and its branch (copies.md §2) |
| copies | `copyIncludeFileMaxBytes` | 1048576 | | L | A3 | the largest value file, such as `.env`, that a new copy gets without a `.worktreeinclude` (copies.md §3) |
| copies | `copyCommitFileMaxBytes` | 104857600 | | L | A3 | a larger untracked file is not committed: GitHub does not take it (copies.md §5) |
| copies | `copyPortBase` | 20000 | | L | A3 | the first port of the first block (copies.md §2): above the usual ports of dev servers, below those that macOS and Linux give out by themselves |
| copies | `copyPortBlockSize` | 10 | | L | A3 | ports of one copy, and of one running check |
| copies | `copyScriptTimeoutMs` | 3600000 | | L | A3 | the longest run of a project's `check.sh` or `copy.sh` (copies.md §6) |
| copies | `copyMergeRoundsMax` | 3 | | L | A3 | checks in one merge while the target goes on (copies.md §8) |
| copies | `copySavedDays` | 30 | | L | A3 | how long a copy that went can come back (copies.md §10), as `historyRetentionDays` |
| copies | `copyLogLinesShown` | 40 | | L | A3 | last lines of a failed check that `lunafold copies` prints (copies.md §13) |
| laptop | `controlBodyMaxBytes` | 16777216 | | L | A3 | control socket request body (§3); larger → `413 too_large` (hooks fail open) |
| laptop | `wrapperBringBackPollMs` | 1000 | | L | A3 | after a bring-back, `lunafold claude` polls the session's lease at this interval |
| laptop | `wrapperBringBackWaitMs` | 120000 | | L | A3 | then gives up and reports the session still on the machine; no limit while the switch waits for the cloud machine's reply to end (`switchAtTurnEnd`, D-129): the wait counts from that reply's end |
| laptop | `wrapperResizePollMs` | 250 | | L | A3 | Windows: `lunafold claude` reads its console's size this often, since no signal tells of a change (D-428) |
| laptop | `daemonLockRetryMs` | 2000 | | L | A3 | Windows: a daemon waits this long for `run/daemon.lock`, which Windows frees a moment after its holder ended (D-427) |
| laptop | `supervisorRestartMinMs` | 1000 | | L | A3 | Windows: the supervisor starts a daemon or tray that crashed again after this, doubled with every crash (D-427). A Mac: the daemon its icon (§7) |
| laptop | `supervisorRestartMaxMs` | 60000 | | L | A3 | the most it waits |
| ports | `portScanIntervalMs` | 3000 | | L | A3 | the runner reads its listening sockets at this interval; a port counts once two reads in a row show it (machine.md §1.9) |
| ports | `portGoneAfterMs` | 10000 | | L | A3 | a port that no read showed for this long is gone: a dev server that restarts stays listed |
| ports | `portsListMax` | 64 | | L | A3, B1 | ports in one `device.status`: those of a program in a space first, then the lowest numbers; a forwarded one is never cut |
| ports | `portReportsMax` | 6 | | L | A3 | changes of a forwarded port, or of a program in a space on a port below `portSystemFirst`, that send a `device.status` ahead of the regular one, per `portReportWindowMs`; later ones wait for room or for it |
| ports | `portReportWindowMs` | 300000 | | L | A3 | |
| ports | `portSystemFirst` | 32768 | | L | A3 | where Linux begins to give out ports to programs that ask for any: a change there sends no status early, and `lunafold ports` names such a port in its last line |
| ports | `portLabelTimeoutMs` | 5000 | | L | A3 | one run of the helper that names the programs (machine.md §1.9) |
| ports | `portLabelTries` | 3 | | L | A3 | how often the helper is asked about one socket: its program can end before the helper looked |
| ports | `portLabelAnswerMaxBytes` | 1048576 | | L | A3 | longest answer of the helper, far more than an honest one takes; longer → no names |
| ports | `forwardsMax` | 32 | | L | B1 | forwards per deployment; more → `413 too_large` |
| ports | `forwardIdleCloseHours` | 24 | | L | A3 | a laptop deletes a forward of its own that carried no connection for this long |
| ports | `forwardFirstBytesWaitMs` | 50 | | L | A3 | a new local connection waits this long for its program's first bytes before it asks the machine, so a refused request costs no message; without a limit once the port answered a request as a web server does (stream.md §12.4) |
| ports | `forwardRequestHeadMaxBytes` | 65536 | | L | A3 | longest request head the laptop reads to check it; longer → `431` and closed |
| ports | `forwardAnswerLingerMs` | 1000 | | L | A3 | after an answer of its own the laptop reads on this long before it closes: closed with unread bytes the answer would be lost |
| ports | `forwardAcceptRetryMs` | 100 | | L | A3 | a listener that cannot take a connection, as without a free file descriptor, tries again after this |
| ports | `forwardPortCheckMs` | 2000 | | L | A3 | macOS: a laptop looks at this interval whether a program of its own took the port (stream.md §12.4) |
| ports | `portProcessStopMs` | 2000 | | L | A3 | the daemon waits this long for the process that holds the forwarded ports to take a message, or to end; after that it ends it (stream.md §12.4) |
| ports | `forwardDaySharePercent` | 60 | | L | B1 | forwarding stops until 00:00 UTC once the router's requests of the day, all kinds together, reach this share of `doRequestsPerDay` (stream.md §12.5); no effect on Paid |
| ports | `dayCountSaveMs` | 300000 | | L | B1 | Free: the router saves the count of the tunnels' messages, which is in their sockets' attachments, with the first one this long after the last save, at most 288 rows a day, and when such a socket closed; the most that a restart of the router loses of it |
| ports | `tunnelStreamsMax` | 256 | | L | A3 | connections at a time in one tunnel, idle ones included; more wait |
| ports | `tunnelStreamBufferBytes` | 524288 | | L | A3 | bytes of one connection on their way or not read yet, each way: about 5.5 MB/s at a round trip of 70 ms |
| ports | `tunnelBufferBytes` | 33554432 | | L | A3, B1 | the same for all connections of a tunnel together, each way; more waits in the router for a side that does not read → close `4429` |
| ports | `tunnelPieceBytes` | 65536 | | L | A3 | longest piece of one connection that goes out before another one gets its turn |
| ports | `tunnelGoneCheckMs` | 15000 | | L | A3 | a laptop looks this often whether a program that closed its side is still there for the answer (stream.md §12.2) |
| ports | `tunnelMessageMaxBytes` | 262144 | | L | A3, B1 | one binary message of a tunnel; larger → close `1009` |
| ports | `tunnelGatherMs` | 1 | | L | A3 | an end sends what it has this long after the first byte |
| ports | `tunnelMessageGapMs` | 10 | | L | A3 | least time between two messages of one end, unless the message is full: a page load of 3 s takes 40 to 50 % fewer messages and 0.1 to 0.2 s longer, at a round trip of 70 ms |
| ports | `tunnelMessagesPerSecondMax` | 400 | | L | B1 | from one end, measured over 10 s; more → close `4429` |
| ports | `tunnelPingIntervalMs` | 20000 | | L | A3 | WebSocket protocol ping of each end; the runtime answers it, it wakes and costs nothing |
| ports | `tunnelDialTimeoutMs` | 5000 | | L | A3 | the machine's connect to the program, and a laptop's wait for its tunnel |
| setup | `setupRouterHealthWaitMs` | 300000 | | L | C2 | after a deploy, setup waits this long for `GET /v1/health` |
| setup | `setupNewAddressMs` | 15000 | | L | C2 | setup asks an address no sooner after it gave the account its workers.dev name: "no such name" is an answer that a home router may keep for 30 minutes |
| setup | `setupRouterHealthAskMs` | 5000 | | L | C2 | in that wait setup asks at least this often: a new address answers from one second to the next |
| setup | `setupHttpAttempts` | 5 | | L | C2 | attempts per HTTP call, with the `reconnect*` backoff between them |
| setup | `setupHttpTimeoutMs` | 60000 | | L | C2, A3 | per HTTP request; for downloads, npm's of Cloudflare's tool too (§7), the longest time without data; for `lunafold add --hub` and `--code` the whole answer, with what is asked again |
| setup | `setupArchiveMaxBytes` | 209715200 | | L | C2 | release archive download cap |
| setup | `setupFlyAppNameAttempts` | 5 | | L | C2 | random `lunafold-<rand6>` Fly app names tried before giving up |
| setup | `setupFlyLoginTimeoutMs` | 600000 | | L | C2 | setup's `fly auth login` in the browser; then the owner pastes a Fly token (machine.md §3.3, D-130) |
| setup | `setupFlyOrgTokenHours` | 24 | | L | C2 | expiry of the Fly org token flyctl makes in a setup run that mints no deploy token (machine.md §3.3) |
| setup | `setupOwnMachineOnlineMs` | 120000 | | L | C1, C2 | after it installs or updates an own machine, setup waits this long for the router to show it online (machine.md §6, D-339); after the same time without a word install.sh says on the console that the hub does not answer (machine.md §6.5) |
| setup | `setupLookMs` | 2000 | | L | A3, C2 | all of `lunafold first-look` but the size of a folder (architecture.md §4.2, D-640): what was not seen by then does not count, and the answer says so; setup waits twice as long for the answer, then goes on without it |
| setup | `setupLookSessions` | 500 | | L | A3 | the newest session files of all agents that the first look opens, for the folder a session was started in |
| setup | `setupLookHeadBytes` | 65536 | | L | A3 | it reads the first this many bytes of each |
| setup | `setupNamesShown` | 4 | | L | C2 | names of projects that setup shows before the first upload; the others are a number (keep-here.md §9) |
| setup | `setupNamesWaitMs` | 1000 | | L | C2 | the step after the folder waits at most this long for these names, so that they stand on the screen before a browser covers it (keep-here.md §9) |
| setup | `setupRoomCheckMs` | 300000 | | L | C2 | setup waits at most this long for `lunafold first-look --room` (state.md §2.6), which looks at every file of the folder; no answer by then counts as one that nobody knows |
| setup | `setupKeepListMax` | 40 | | L | A3, C2 | projects in setup's list to choose from, last used first (keep-here.md §9) |
| setup | `setupSignOutTimeoutMs` | 10000 | | L | C2 | the end of setup's own Cloudflare sign-in waits this long for `wrangler logout`; then its folder goes (§4, D-635) |
| setup | `setupR2PollMs` | 5000 | | L | C2 | while R2 is off, setup asks Cloudflare this often whether it is on (§4) |
| setup | `setupR2WaitMs` | 1200000 | | L | C2 | and stops after this long |
| setup | `setupCodesMax` | 3 | | L | C2 | setup codes for the first passkey that one run makes, each for `setupCodeTtlMs`, before it stops |
| setup | `setupLookAtOnce` | 16 | | L | A3 | folders, files and agents that the first look looks at side by side |
| setup | `setupHelpAfterMs` | 8000 | | L | C2 | while the person is at Cloudflare's page, the waiting line says from then on what Enter does; while Cloudflare's tool loads and nothing comes, it says from then on which registry does not answer (§7) |
| setup | `wranglerVersion` | 4.175.0 | | L | C2 | exact pin of Cloudflare's tool (§7); the same as in `router/package.json` |
| setup | `setupToolTimeoutMs` | 900000 | | L | C2 | one install of Cloudflare's tool while something still comes (§7): 17 MB in that time are 0.15 Mbit/s |
| setup | `setupLinkHoldMs` | 300 | | L | C2 | the link of a sign-in is shown when `wrangler login` still runs this long after it printed it: it prints the link before it knows that its port is in use |
| setup | `setupHelloWaitMs` | 20000 | | L | C2 | after it started the program in the background, setup waits this long until the hub shows this computer online; the last line says so when it does not (§7, D-646) |
| setup | `setupWorkersAtOnce` | 8 | | L | C2 | Workers whose settings setup reads at the same time (§7) |
| setup | `setupUploadAttempts` | 2 | | L | C2 | uploads of the hub in one run, with the `reconnect*` backoff between them (§4) |
| setup | `setupNpmThreads` | 16 | | L | C2 | threads of the npm that installs Cloudflare's tool and Claude's adapter (`UV_THREADPOOL_SIZE`; Node's own number is 4): it looks up names and writes files on them (§7, D-1124) |
| setup | `setupUploadMs` | 300000 | | L | C2 | an upload makes the hub's name first. A name with nothing in it that is younger than this can be one that another computer fills right now, an older one was cut (§7) |
| setup | `setupProgramStopMs` | 2000 | | L | C2 | a program that setup ends gets this long after SIGTERM, then SIGKILL |
| setup | `setupSameSignalMs` | 500 | | L | C2 | a second stop this soon after the first is npm's copy of it; a later one does not wait until everything is cleaned up |
| setup | `setupUserManagerMs` | 5000 | | L | C2 | on Linux the systemd user manager has this long to answer, else there is none (§7) |
| setup | `setupWindowsAskMs` | 10000 | | L | C2 | on Windows setup waits this long for each of Windows' own programs that it asks (`reg.exe`, PowerShell, `cmdkey.exe`, `schtasks.exe`, `whoami.exe`), and for the first start of a new `lunafold.exe`; no answer counts as "no" (D-862, D-869) |
| setup | `setupProgramsEndMs` | 15000 | | L | C2 | on Windows an uninstall waits this long for Lunafold's programs to end before it deletes them (§7, D-869) |
| setup | `setupLinkOpenerMs` | 3000 | | L | C2 | on Linux and Windows setup waits this long for the program that opens a link: `xdg-open` can be the browser itself |
| setup | `setupInotifyWatches` | 524288 | | L | C2 | on Linux, the watch limit that setup's fix sets at least (§7) |
| push | `notifyDelayMs` | 6000 | | L | B1 | a push goes out this long after its cause came; an answer before that, given anywhere, keeps it silent (push.md §2) |
| push | `notifyTouchedMs` | 120000 | | L | B1, A3 | a page or a computer used this recently counts as looked at (push.md §2, §4) |
| push | `notifyLongReplyMs` | 300000 | | L | B1 | the end of a longer reply rings (push.md §1) |
| push | `notifySleepAfterMs` | 60000 | | L | B1 | a computer that fell asleep in the middle of a reply rings this much later, unless it woke (push.md §3) |
| push | `viewerScreenIntervalMs` | 30000 | | L | B2 | min gap between two `viewer.screen` that tell only a new touch |
| push | `ownerCheckIntervalMs` | 15000 | | L | A3 | how often a laptop looks whether somebody uses it, while a session is open in a terminal there |
| push | `pushTtlS` | 86400 | | L | B1 | the longest a push service keeps a push for a browser that is offline (`TTL`, RFC 8030) |
| push | `pushTokenTtlS` | 43200 | | L | B1 | life of the signed token for one push service (RFC 8292 allows 86400) |
| push | `pushTokenRenewBeforeS` | 3600 | | L | B1 | a token with less than this left is signed anew |
| push | `pushTimeoutMs` | 10000 | | L | B1 | one request to a push service |
| push | `pushRetryDelaysMs` | [10000, 60000, 300000] | | L | B1 | after `429`, `406`, `5xx` or no answer; then the push is given up |
| push | `pushSendsPerRun` | 40 | | L | B1 | requests to push services in one run of the alarm; Workers Free allows 50 external subrequests per invocation, and in the same run the daily check of a start key takes 6 at AWS and 5 at Azure (power.md §8.4) |
| push | `pushPadBytes` | 1024 | | L | B1 | the text of a push is padded to this length before it is encrypted |
| push | `pushNameMaxChars` | 40 | | L | B1 | a project's or a machine's name in a push is cut at this many characters |
| push | `pushAddressesMax` | 20 | | L | B1 | browsers that get pushes; one more replaces the one seen the longest ago |
| push | `pushAddressIdleDays` | 90 | | L | B1 | a browser that did not open Lunafold for this long gets no more pushes |
| push | `pushSeenIntervalMs` | 86400000 | | L | B1 | min gap between two writes of when a browser last opened Lunafold (`seenAt`) |
| push | `pushEndpointMaxChars` | 2048 | | L | B1 | longest address of a browser |
| gpu | `gpuDriverBranches` | [580, 620] | | L | C1 | the NVIDIA driver branches gpu.sh installs, tried in this order: long-term ones only, 580 until June 2028, 620 until September 2029 (machine.md §7.4, D-531) |
| gpu | `gpuPciIdMin` | 7680 | | P | C1 | 0x1E00, the first PCI device id of NVIDIA's Turing cards: the open kernel module drives these and newer ones |
| gpu | `gpuFabricMinCount` | 8 | | L | C1 | with this many NVIDIA GPUs a server counts as one that needs NVIDIA's Fabric Manager (machine.md §7.4) |
| gpu | `gpuToolkitVersion` | 1.20.3-1 | | L | C1 | exact pin of the four packages of NVIDIA's Container Toolkit (machine.md §7.5) |
| gpu | `gpuDiskMinMb` | 2048 | | L | C1 | free room on `/` that installing a driver needs, its downloads and a kernel included (1.7 GB at most, measured in December 2026) |
| gpu | `gpuBootDiskMinMb` | 300 | | L | C1 | free room on `/boot` that installing a driver needs, for the kernel that can come with it |
| gpu | `gpuAptLockWaitS` | 1800 | | L | C1 | longest wait for another package job, which a new server runs at its first start, and for another run of gpu.sh |
| gpu | `gpuQueryTimeoutS` | 60 | | L | C1 | each `nvidia-smi` call: 1 to 3 s for each card that sleeps, on servers with up to 16 |
| gpu | `gpuDockerWaitS` | 60 | | L | C1 | longest wait for Docker: each call of it, and until it lists the GPU once the toolkit wrote its files or a reload gave it the runtime |
| gpu | `gpuCheckTimeoutS` | 120 | | L | C1 | the small run in a container (machine.md §7.6) |
| gpu | `gpuCheckBytes` | 16777216 | | L | C1 | memory that the small run has each NVIDIA GPU fill |
| gpu | `gpuNewServerMaxS` | 3600 | | L | C1 | a server that has been up for longer is not new (machine.md §7.3, D-533) |
| gpu | `gpuTextMaxChars` | 160 | | L | C1 | gpu.sh cuts each piece of text that the server or a tool gave it to this length |
| gpu | `gpuLineMaxChars` | 700 | | L | A3, B1 | the owner's line in a `GpuReport`: the longest of machine.md §7.2 with its texts at `gpuTextMaxChars` |
| gpu | `gpuUnitMinGapMs` | 3600000 | | L | C1 | the unit runs `setup` by itself at most this often (machine.md §7.9, D-971) |
| gpu | `gpuQuietEveryS` | 10 | | L | C1 | the unit asks this often whether the server is quiet (machine.md §7.9) |
| gpu | `gpuLookAgainTimeoutS` | 5 | | L | C1, A3 | the look right before a restart; the helper acts on no request older than `hostAnswerMs` less 2 s (machine.md §7.10) |
| gpu | `gpuLateMaxS` | 600 | | L | C1 | a card that worked is looked at every `gpuQuietEveryS` for this long before the container goes on without it (machine.md §7.9, D-977) |
| gpu | `gpuTriesMax` | 2 | | L | C1 | after so many setups in a row that were cut off, or so many failed starts with the card, the unit leaves the card alone until the next install (machine.md §7.9) |
| gpu | `gpuSharedMemoryPercent` | 50 | | L | C1 | `/dev/shm` of a container with a card, of the server's memory: Linux's own default for it (machine.md §7.5, D-978) |
| gpu | `gpuStatusIntervalMs` | 300000 | | L | A3 | a server looks this often whether its ready card still answers (machine.md §7.11) |
| gpu | `gpuStateMaxBytes` | 4096 | | L | A3 | read of the file in which the unit says how far it is (machine.md §7.11) |
| platform | `workerRequestBodyMaxBytes` | 100000000 | | P | B1, B3 | workers.dev, Free/Pro zones (Business 200 MB, Enterprise ≤ 5 GB) |
| platform | `workerCpuMs` | 60000 | 10 | P/L | B1 | Free: 10 ms fixed; Paid: set by `limits.cpu_ms` |
| platform | `workerSubrequests` | 50000 | 1000 | P/L | B1 | Free internal-service limit 1000; Paid set by `limits.subrequests` |
| platform | `workerConcurrentFetches` | 6 | | P | B1 | connections waiting for headers |
| platform | `doRowsWrittenPerDay` | — | 100000 | P | B1 | Free daily quota (Paid: 50 M/month included) |
| platform | `doRequestsPerDay` | — | 100000 | P | B1 | Free daily quota |
| platform | `r2WritesPerKeyPerS` | 1 | | P | B1 | error 10058 |
| platform | `r2KeyMaxBytes` | 1024 | | P | B1 | |
| platform | `doSqlRowMaxBytes` | 8388608 | | P | B1 | |
| platform | `wsReceiveMaxBytes` | 33554432 | | P | B1 | |
| platform | `doAutoResponseMaxChars` | 2048 | | P | B1 | |
| platform | `doTagsPerSocket` | 10 | | P | B1 | ≤ 256 chars each |
| platform | `doAttachmentMaxBytes` | 16384 | | P | B1 | `serializeAttachment` |
| platform | `windowsWebdavFileMaxBytes` | 50000000 | | P | docs | Windows WebClient default |
