# Commands

> **Status.** Early version: every command marked "Early version" is in the code on `main` (0.1.3, for Macs, built from source), and setup's commands run from a checkout. Beta: setup from npm as `npx lunafold` is planned, and `npx lunafold join`, `lunafold add`, `lunafold machines` and `lunafold use` are planned and are not in the code.

This page lists every Lunafold command, says what each one does, and marks each one as early version or beta.

Lunafold has two programs. **Setup** is the npm package `lunafold`. **The `lunafold` program** is what setup
installs in `~/.lunafold/bin` on your computer, and the same program runs inside the container on a server.

The names on this page: a computer is a machine you work at, a server is a Linux machine with Docker that you
connected, and a machine is either. The hub is the part of Lunafold that runs in your own Cloudflare account. A
workspace is a linked folder with its conversation and context. Command output uses the code's words: "router" for
the hub, "space" for a workspace, "laptop" for a computer, "cloud machine" for a server, "device" for a machine.

Both programs exit with 0 on success, 1 on failure and 2 on wrong usage. `lunafold claude` exits with Claude Code's
own exit code.

## Setup

In the beta you run setup as `npx lunafold <command>`. Until then the package on npm (0.0.1) only holds the name:
`npx lunafold` prints a short notice and changes nothing. With no arguments, `--help` or `--version` it exits with 0,
and with a real command such as `init` it exits with 1. In the early version you run setup from a checkout, and every
`init` keeps `--dev "$PWD"` ([setup](https://lunafold-snowy.vercel.app/docs/setup.md)):

```sh
# early version, from a checkout
node setup/dist/cli.js init --dev "$PWD"
# beta: until then this prints a short notice and changes nothing
npx lunafold init
```

| Command of setup | What it does | Works |
| --- | --- | --- |
| `init` | Sets up this computer: signs in to Cloudflare, creates the hub, links your folder and installs the `lunafold` program. Running it again is safe. | Early version, from a checkout, on a Mac. Beta: from npm, four questions, also Linux and WSL2 |
| `init --recover` | Takes your install back after you lost every passkey or suspect a takeover. Every earlier token, web session and app password stops working. | Early version, from a checkout |
| `init --adapter` | Installs or repairs only Claude's ACP adapter on this computer. | Early version, from a checkout |
| `uninstall` | Removes Lunafold from this computer. With `--purge` it also removes the rest of `~/.lunafold`. | Early version, from a checkout: this computer only. Beta: the hub, the bucket and the server's container too |
| `join` | Pairs another computer and downloads a workspace ([computers](https://lunafold-snowy.vercel.app/docs/computers.md)). | Beta |
| `--help`, `--version` | Prints the usage, or the version. | Early version, from a checkout |

The options of `init` in the early version:

| Option | Meaning |
| --- | --- |
| `--folder <path>`, `--space-name <name>`, `--device-name <name>` | The folder to link, the workspace's name and this computer's name. Defaults: the current folder, the folder's name and the host name. |
| `--dry-run` | Print every step and change nothing. |
| `--plan free` or `--plan paid`, `--account-id <id>`, `--worker-name <name>`, `--domain <host>` | Your Cloudflare Workers plan, the account to use when you have several, the name of the hub's Worker (default `lunafold`), and a custom domain of yours for the hub. |
| `--storage r2` or `--storage s3` | Reach R2 through the Worker's binding (default) or through R2's S3 API. |
| `--machine own`, `--machine none` or `--machine fly` | Your own server, no server, or a machine at Fly.io (being switched off, with `--fly-plan` and `--region`). |
| `--own-host <user@host>` or `--own-one-liner` | Install on your server over SSH (an alias from `~/.ssh/config` works too), or print what to run on the server. |
| `--no-modify-path` | Leave your shell profile alone. Setup prints the line that puts `lunafold` on your `PATH`. |
| `--dev <repo>`, `--image <ref>` | Build the `lunafold` program from the checkout at `<repo>`, and name the server image, which works only with `--dev` ([development](https://lunafold-snowy.vercel.app/docs/development.md)). |

## Every day

| Command | What it does | Works |
| --- | --- | --- |
| `lunafold status` | Shows the connection to the hub, the mode, whether this computer is awake, each workspace's sync state with its pending uploads and downloads, and changes that wait for your confirmation. A known gap: the sync state can read `idle (0 up, 0 down)` while files still move or while syncing is paused ([troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md#read-lunafold-status)). `--watch` prints again at a change, but not yet at a change of the sync state alone. `--json` prints JSON. | Early version |
| `lunafold mode` | Prints the mode. `lunafold mode auto`, `lunafold mode laptop` and `lunafold mode cloud` set it. Auto runs sessions on your computer while it is awake and on your server while it sleeps. Laptop always uses your computer, and Cloud always uses your server ([modes](https://lunafold-snowy.vercel.app/docs/modes.md)). | Early version |
| `lunafold sessions` | Lists your sessions: id, state, where each one runs (`laptop`, `cloud` or `none`) and title. `--json` prints JSON. | Early version |
| `lunafold claude` | Runs Claude Code in this terminal so that a handoff can stop it and resume it cleanly. Arguments go to Claude Code. `lunafold claude --resume <sessionId>` continues a session here. | Early version |
| `lunafold bring-back <sessionId>` | Switches a session from your server to this computer when its reply ends. With `--now` the reply stops on the server and continues here. | Early version |
| `lunafold doctor` | Checks the install on this computer: settings, token, Claude Code and its sign-in, the hooks, Claude's ACP adapter, Node.js, the background service and the hub. It prints a fix for each failed check and exits with 1 when a check fails with an error. `--json` prints JSON. In the beta it also checks your server. | Early version |
| `lunafold version`, `lunafold help` | Prints the version (`--json` prints JSON), or the list of commands. | Early version |

## Sync and safety

Lunafold syncs by itself: workspace files, the conversation, your `CLAUDE.md` files and Claude's context. The
`lunafold sync` commands act on workspace files, which include a project's `CLAUDE.md` files.

| Command | What it does | Works |
| --- | --- | --- |
| `lunafold sync flush` | Uploads every pending change to workspace files, now. | Early version |
| `lunafold sync pause`, `lunafold sync resume` | Pauses or resumes the syncing of workspace files on this computer. Add a workspace id, which `lunafold status` shows, to act on one workspace only. A known gap: nothing shows a pause, `lunafold status` still reads `idle`, and a restart of the background service ends the pause. | Early version |
| `lunafold sync rescan` | Scans the folders again, now. Add a workspace id to scan one workspace only. | Early version |
| `lunafold sync confirm <confirmationId>` | Applies changes that Lunafold holds back, such as a mass delete, after you approve in the web app. `lunafold status` shows the id. | Early version |
| `lunafold sync reject <confirmationId>` | Drops the held changes. The files come back. | Early version |
| `lunafold review` | Lists changes that a server made to protected files, and asks you to accept or reject each change. Protected files can make tools run code or change how the agent behaves, for example `.claude/` and `.mcp.json` ([security](https://lunafold-snowy.vercel.app/docs/security.md)). Without a terminal, use `lunafold review accept <namespace> <path>` or `lunafold review reject <namespace> <path>`. | Early version |
| `lunafold spaces allow-secret <space> <pattern>` | Lets files sync that Lunafold skips because they look like secrets. `<space>` is the workspace's name and `<pattern>` is one `.gitignore` line. The command lists the matching files and asks first. `--yes` answers yes. | Early version |

## Machines

| Command | What it does | Works |
| --- | --- | --- |
| `lunafold machine` | Shows your server: its state, the Claude Code version there and today's API cost. The run time it prints stays at 0 for a server you connected, because that run time is not counted. `--json` prints JSON. | Early version |
| `lunafold machine start`, `lunafold machine stop`, `lunafold machine size` | Only for a machine that the early version created at Fly.io, a path that is being switched off. For your own server these commands answer that the server is always on and has no sizes. | Early version, being switched off |
| `lunafold devices` | Lists your machines: id, kind (`laptop` or `machine`), name and presence. | Early version |
| `lunafold devices revoke <deviceId>` | Ends a machine's access, after you approve in the web app. | Early version |
| `lunafold agent auth set --ssh <user@host>` | Sets Claude's sign-in on your server over SSH. The command asks for the key at a prompt. With `--now` the container restarts with the new key, which needs Docker Compose on the server. Without `--now` the server uses the key from its next restart. `--dir <dir>` names the folder on the server that holds `machine.env`, when that folder is not `~/.lunafold`. The form with `--app` and `--machine` is for Fly.io and is being switched off. | Early version |
| `lunafold add user@host` | Connects a server over SSH with your SSH keys ([machines](https://lunafold-snowy.vercel.app/docs/machines.md)). | Beta |
| `lunafold machines` | Lists your servers with name, CPU, memory, disk, GPU and state. Pause and resume are planned for the web app and the terminal, and the plan names no command for them yet. | Beta |
| `lunafold use <name>` | Picks a server, for one session or as the default. | Beta |

## Commands that Lunafold runs itself

You rarely type these. Setup, the background service and Claude Code's hooks run them.

| Command | What it does | Works |
| --- | --- | --- |
| `lunafold daemon` | The background service on your computer. Setup makes it start at login. `lunafold daemon stop` uploads pending changes and stops it. Like a lid close, the stop gives running sessions up: in Auto mode a running reply continues on your server. | Early version |
| `lunafold runner` | The service inside the container on a server. `lunafold runner health` reports whether that service is healthy. | Early version |
| `lunafold hooks install`, `lunafold hooks uninstall` | Adds or removes Lunafold's hooks in Claude Code's settings. | Early version |
| `lunafold hook <Event>` | Called by those hooks. When Lunafold itself fails or cannot ask the hub, the hook exits with 0 and Claude Code goes on. That is why a plain `claude` can go on for a while after its session moved ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)). The hook blocks a prompt on purpose when the session runs on another machine or the mode is Cloud. | Early version |
| `lunafold keychain set device-token` | Stores this computer's token in the Keychain. The command reads the token from standard input. | Early version |
| `lunafold setup` | Runs setup of the same version from npm, as `npx lunafold@<version> init`. A build from source refuses this command and tells you to run setup from the repository. | Beta |
| `lunafold tray` | Shows a menu bar item on a Mac. Only release builds and `make binaries` builds have it. The build that setup makes from a checkout answers that it was built without the tray. Setup does not start it. | Early version, in a `make binaries` build |

## Commands that ask for your approval

`lunafold devices revoke`, `lunafold sync confirm`, `lunafold machine start`, `lunafold machine stop` and a resize
with `lunafold machine size` change things that only you may change. Each one prints a link and a code. Open the
link in the web app where you are signed in, type the code and approve with your passkey. The approval covers that
one command.

## Next

- [Setup](https://lunafold-snowy.vercel.app/docs/setup.md): what setup asks and what setup creates.
- [Modes](https://lunafold-snowy.vercel.app/docs/modes.md): what `lunafold mode` changes.
