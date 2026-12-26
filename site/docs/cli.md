# Commands

Most days you need two commands: `lunafold claude` to start Claude, and `lunafold status` to see the sync.

## Every day

| Command | What it does |
| --- | --- |
| `lunafold claude` | Starts Claude Code here, with `claude`'s arguments. `--resume <sessionId>` opens a session |
| `lunafold use <name>` | Picks a machine, for one session or as the default |
| `lunafold status` | Says if your folder is in sync. If not, it names what waits, and why. `--watch` prints each change |
| `lunafold sessions` | Your sessions: id, state, where each runs, and title |
| `lunafold jobs` | The jobs on this computer. Add `read <name>` to see what one printed, or `stop <name>` to end it |
| `lunafold projects` | The projects in your linked folder, the last used first. `--all` adds those you haven't used for 30 days |
| `lunafold doctor` | Checks this computer, and prints a fix under each failed check |
| `lunafold version`, `lunafold help` | The version, or every command |

## Machines

| Command | What it does |
| --- | --- |
| `npx lunafold join my-workspace` | Adds another computer, by your workspace's name. Your phone shows the whole line |
| `lunafold back` | On a new computer, counts what is back. `--watch` stays, and Enter opens your last session. `--undo` puts setup files back that another computer replaced |
| `npx lunafold add user@server` | Adds a server over SSH. Did it stop half way? Run it again, and it goes on |
| `lunafold machines` | Lists your machines with their CPU, memory, disk, GPU and state |
| `lunafold machine` | Your server's state, its Claude Code version and today's API cost |
| `lunafold stop <name>`, `lunafold start <name>` | Saves everything and powers a server off, or starts it again. A computer may ask you once if that's your server |
| `lunafold ssh <name>` | Opens a terminal on a machine, in your project's folder |
| `lunafold ports` | Lists a server's listening ports. `lunafold ports open 3000` opens one at `localhost:3000` |
| `lunafold agent list` | Your agents on this computer, and what each one still needs |
| `lunafold agent login claude --on user@host` | Signs an agent in on your server, here Claude with your plan, for the first time or again. You finish it on its maker's page |
| `lunafold agent auth set --ssh user@host --now` | Asks for an Anthropic API key for your server, and restarts its container. Without `--now`, the key counts from the next update |
| `lunafold devices`, `lunafold devices revoke <deviceId>` | Your machines, with their ids and whether each is online. `revoke` ends a machine's access: approve it at the link it prints |

## Sync

| Command | What it does |
| --- | --- |
| `lunafold sync flush` | Uploads your changes now |
| `lunafold sync pause`, `lunafold sync resume` | Pauses file sync on this computer for 2 hours, or as long as you say, such as `--for 30m`. `resume` ends the pause now |
| `lunafold sync rescan` | Scans your folder again for changes |
| `lunafold sync confirm <confirmationId>`, `lunafold sync reject <confirmationId>` | Applies or drops a big delete that waits for your OK. A confirm prints a link: approve it there |
| `lunafold review` | Asks you to accept or reject each change a server made to a protected file, such as `.mcp.json` |
| `lunafold spaces allow-secret <name> <pattern>` | Lets matching secret files sync to your computers. `<name>` is your linked folder's name. It asks first |

## Details

For a script, add `--json` to `status`, `sessions`, `projects`, `doctor`, `machine`, `machines` or `version`. Exit codes: 0
when it works, 1 when it fails, 2 on wrong usage. `lunafold claude` passes on Claude Code's own exit code.

`lunafold daemon stop`, then `lunafold daemon start`, restarts Lunafold on this computer. `lunafold hooks install` puts
its Claude Code hooks back, and `lunafold hooks uninstall` takes them out. Setup's commands are on [Set up](https://lunafold-snowy.vercel.app/docs/setup.md).

Two commands run on a server itself, after `docker exec -it lunafold-machine`: `lunafold runner health` checks its
container and says what waits there, and `lunafold agent login claude` signs Claude in.

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to do when a check fails.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): which commands an agent may run.
