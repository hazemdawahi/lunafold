# Commands

Most days you need two commands: `lunafold claude` to start Claude, and `lunafold status` to see the sync.

## Every day

| Command | What it does |
| --- | --- |
| `lunafold claude` | Starts Claude Code here, with `claude`'s arguments. `--resume <sessionId>` opens a session |
| `lunafold status` | Your hub, the mode, each workspace's sync and held deletes. `--watch` prints each change |
| `lunafold sessions` | Your sessions: id, state, where each runs, and title |
| `lunafold mode` | Prints the mode. `lunafold mode auto`, `lunafold mode laptop` or `lunafold mode cloud` sets it |
| `lunafold bring-back <sessionId>` | Moves a session from your server to this Mac when its reply ends. `--now` moves it right away. Not in Cloud mode |
| `lunafold doctor` | Checks this Mac, and prints a fix under each failed check |
| `lunafold machine` | Your server's state, its Claude Code version and today's API cost |
| `lunafold devices` | Your machines, with their ids and whether each is online |
| `lunafold version`, `lunafold help` | The version, or every command |

## Sync and access

| Command | What it does |
| --- | --- |
| `lunafold sync flush`, `lunafold sync pause`, `lunafold sync resume`, `lunafold sync rescan` | Uploads now, stops or restarts file sync here, or scans the folder again |
| `lunafold sync confirm <confirmationId>`, `lunafold sync reject <confirmationId>` | Applies or drops a held delete. A confirm prints a link: approve it with your passkey |
| `lunafold review` | Asks you to accept or reject each change a server made to a protected file |
| `lunafold spaces allow-secret <workspace> <pattern>` | Lets matching secret files sync to your computers. It asks first |
| `lunafold devices revoke <deviceId>` | Ends a machine's access. It prints a link: approve it with your passkey |
| `lunafold agent auth set --ssh user@host` | Asks for Claude's API key and writes it to your server. `--now` restarts its container |

## In the beta

| Command | What it does |
| --- | --- |
| `npx lunafold join <hub-address>` | Adds another computer. Your phone shows this line |
| `lunafold add user@your-server` | Connects a server over SSH, with your SSH keys |
| `lunafold machines` | Lists your machines with their CPU, memory, disk, GPU and state |
| `lunafold use <name>` | Picks a machine, for one session or as the default |
| `lunafold ports` | Lists a server's listening ports. `lunafold ports open 3000` opens one at `localhost:3000` |

## Details

For a script, add `--json` to `status`, `sessions`, `doctor`, `machine` or `version`. Exit codes: 0 when it works,
1 when it fails, 2 on wrong usage. `lunafold claude` passes on Claude Code's own exit code.

You rarely type these: `lunafold daemon start` and `lunafold daemon stop`, `lunafold runner health` on a server, and
`lunafold hooks install` or `lunafold hooks uninstall`. `lunafold setup` and `lunafold tray` don't work in a build
from source. Setup's own commands are on [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to do when a check fails.
- [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): which commands an agent may run.
