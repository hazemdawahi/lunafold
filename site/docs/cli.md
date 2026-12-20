# Commands

> **Status.** Works today in the early version. The beta adds `join`, `add`, `machines`, `use`, `ports` and
> `link`.

Most days you need four commands: `lunafold claude`, `lunafold status`, `lunafold mode` and `lunafold bring-back`.
Setup installs `lunafold` in `~/.lunafold/bin` on your computer, and the same program runs on your server.

## How to read a command

- **`<sessionId>`, `<name>`:** a placeholder. Type your own value, without the angle brackets.
- **`user@host`:** your server's SSH address, such as `root@203.0.113.7`.
- **`--json`:** JSON output for a script or an agent, from `status`, `sessions`, `doctor`, `machine` and `version`.
- **Words in the output,** such as `router` for your hub: [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md) explains them.
- **Exit codes:** 0 on success, 1 on failure, 2 on wrong usage. The exceptions: `lunafold claude` passes on Claude
  Code's own exit code, and `lunafold daemon` exits with 3 when another one already runs.

## Every day

| Command | What it does |
| --- | --- |
| `lunafold claude` | Starts Claude Code in this terminal, with `claude`'s arguments. Lunafold can then stop and resume it when the session moves |
| `lunafold claude --resume <sessionId>` | Opens a session in this terminal. If it runs on your server, Lunafold asks to switch it here |
| `lunafold status` | Shows the hub connection, the mode, the sync state of each workspace, and held deletes. `--watch` prints it at each change |
| `lunafold mode` | Prints the mode. `lunafold mode auto`, `lunafold mode laptop` or `lunafold mode cloud` sets it |
| `lunafold sessions` | Lists your sessions: id, state, where each one runs (`laptop`, `cloud` or `none`), and title |
| `lunafold bring-back <sessionId>` | Moves a session from your server to this computer when its reply ends. `--now` moves it at once |
| `lunafold doctor` | Checks the setup of this computer, and prints a fix under each failed check. It exits with 1 on an error |
| `lunafold version`, `lunafold help` | Prints the version, or the list of commands |

A workspace is the folder that you linked. Its sync state can read `idle (0 up, 0 down)` while files still move, or
while syncing is paused. To check a file, open it in the web app: it shows what your hub holds.

## Sync and safety

Lunafold syncs by itself: your files, your `CLAUDE.md` files, the conversation and Claude's context. These commands
act on the files of your workspace.

| Command | What it does |
| --- | --- |
| `lunafold sync flush` | Uploads every pending change now |
| `lunafold sync pause`, `lunafold sync resume` | Stops syncing files here, then starts again. A restart of Lunafold's service also ends a pause, and nothing shows a pause |
| `lunafold sync rescan` | Scans the folders again now |
| `lunafold sync confirm <confirmationId>` | Applies a held delete, after you approve it with your passkey |
| `lunafold sync reject <confirmationId>` | Drops a held delete, and the files come back |
| `lunafold review` | Lists the changes a server made to protected files, and asks you to accept or reject each one |
| `lunafold spaces allow-secret <workspace> <pattern>` | Lets files sync that look like secrets. `<pattern>` is one `.gitignore` line. It lists the matches and asks; `--yes` answers yes |

- **A held delete** is a delete of more than 50 files, and of more than 30% of the workspace, within 10 minutes. Its
  confirmation id is in `lunafold status`. Unanswered for 7 days, the delete is dropped, and the files come back.
- **A workspace's id** is in `lunafold status`. Add it to `pause`, `resume` or `rescan` for that workspace only,
  and use it or the workspace's name as `<workspace>`.
- **Protected files,** such as `.claude/` and `.mcp.json`, can make tools run code. From a script, answer one change
  with `lunafold review accept <namespace> <path>` or `lunafold review reject <namespace> <path>`. `<namespace>` and
  `<path>` are the first two columns that `lunafold review` prints.

## Your server and your machines

| Command | What it does |
| --- | --- |
| `lunafold machine` | Shows your server: its state, the Claude Code version there, and today's API cost |
| `lunafold devices` | Lists your machines: id, kind (`laptop` or `machine`), name, and `online`, `sleeping` or `offline` |
| `lunafold devices revoke <deviceId>` | Ends a machine's access, after you approve it with your passkey |
| `lunafold agent auth set --ssh user@host` | Sets Claude's sign-in on your server over SSH, and asks for the key. `--now` also restarts the server's container |

`--now` needs Docker's Compose plugin on the server. Without `--now` or without Compose, the server uses the new key
from its next restart. Add `--dir <dir>` when the server keeps `machine.env` outside `~/.lunafold`. To approve
`lunafold devices revoke` or `lunafold sync confirm`, open the link it prints in the web app. Type the code it
prints, and confirm with your passkey. That approval covers one command.

## Setup, from your copy of the repository

Today you run setup in your copy of the Lunafold repository. Keep `--dev "$PWD"` on every `init`: it builds
`lunafold` from your copy. [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) has every step.

| Command | What it does |
| --- | --- |
| `node setup/dist/cli.js init --dev "$PWD"` | Sets up this computer, with `--folder <folder>` and `--machine none` or `--machine own`. Running it again is safe: it continues where it stopped |
| `node setup/dist/cli.js init --dev "$PWD" --recover` | After you lost every passkey. Every earlier sign-in stops working, and your files stay |
| `node setup/dist/cli.js init --dev "$PWD" --adapter` | Reinstalls only the adapter that runs Claude |
| `node setup/dist/cli.js uninstall` | Removes Lunafold from this computer. `--purge` also removes the rest of `~/.lunafold` |
| `node setup/dist/cli.js --help` | Lists every option, such as `--dry-run`, which changes nothing, and `--worker-name`, `--domain` and `--no-modify-path`. `--version` prints setup's version |

## In the beta

| Command | What it does |
| --- | --- |
| `npx lunafold init` | Installs Lunafold with one command |
| `npx lunafold join <hub-address>` | Adds another computer. Your phone shows this command under Settings, "Add a computer" |
| `lunafold add user@host` | Connects a server over SSH, with your SSH keys |
| `lunafold machines` | Lists your machines with their name, CPU, memory, disk, GPU and state |
| `lunafold use <name>` | Chooses a server, for one session or as the default |
| `lunafold ports` | Lists the ports that Claude's programs listen on. `lunafold ports open 3000` opens one at `localhost:3000` on your computer |
| `lunafold link` | Links one more folder, which can hold many projects |

`lunafold doctor` also checks your server. You pause, stop and start a server too: see
[Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md).

## Details

You rarely type these: setup, Lunafold's service and Claude Code's hooks run them.

| Command | What it does |
| --- | --- |
| `lunafold daemon` | Lunafold's background service on your computer. It starts when you log in |
| `lunafold daemon start` | Starts the service when it does not run. With `--quiet`, it prints only a failure |
| `lunafold daemon stop` | Uploads pending changes and stops the service. Running sessions move, as when you close the lid |
| `lunafold runner` | The service in your server's container. `lunafold runner health` prints `healthy`, or `unhealthy:` and why |
| `lunafold hooks install` | Adds Lunafold's hooks to Claude Code's settings. `lunafold hooks uninstall` removes them |
| `lunafold setup`, `lunafold tray` | Not available in a build from source |

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when something does not work.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): which commands an agent may run.
