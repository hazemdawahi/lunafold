# Troubleshooting

> **Status.** Early version (0.1.3 for Macs, built from source): every check and command on this page is in the code. Beta: checks of the server in `lunafold doctor`, one log file for bug reports, a full uninstall, and the right-hand column of the last table.

This page answers what to run when something does not work, what each result means, and which limits are known.

Command output uses the code's words: "router" for the hub, the part of Lunafold in your own Cloudflare account,
"space" for a workspace, a folder you linked, and "cloud machine" for a server, a Linux machine with Docker.

## Run these first

Run them on your computer. If the shell does not find `lunafold`, the program is at `~/.lunafold/bin/lunafold`.
`doctor` checks the install and prints a fix under each failed check. `status` shows the connection to the hub, the
mode and each workspace's sync state. `sessions` lists your sessions, and `machine` shows your server.

```sh
lunafold doctor
lunafold status
lunafold sessions
lunafold machine
```

Add `--json` to any of the four for JSON. In `lunafold doctor --json`, each item of the list `checks` has the fields
`id`, `ok`, `severity`, `message` and `fix`, and the command exits with 1 when a check of severity `error` fails.
`lunafold status --json` has `version`, `deviceId`, `router`, `mode`, `awake`, `spaces`, `leases` and `guards`.

## What `lunafold doctor` checks

| Check id | What must be true | The fix that `lunafold doctor` prints |
| --- | --- | --- |
| `config` | `~/.lunafold/config.json` is valid | Run setup again. That is safe: setup records each finished step and continues where the last run stopped |
| `config.overrides` | A warning: a key under `overrides` in that file cannot be set on a computer | None: the key is ignored |
| `keychain` | This computer's token is in the macOS Keychain | `lunafold keychain set device-token`, which reads a token on standard input. Only setup ever held that token, so in practice run setup again with `--recover` |
| `claude_settings_json`, `claude_hooks_installed` | Claude Code's settings file is valid JSON, and Lunafold's hooks are in it and point at this `lunafold` | Fix the JSON, then `lunafold hooks install` |
| `claude_hooks_disabled`, `claude_managed_hooks_only` | Claude Code may run hooks | Remove `disableAllHooks` from the settings, or ask the computer's administrator to allow user hooks |
| `claude_version`, `node_version` | Claude Code 2.1.327 or later and Node.js 22.19.0 or later are installed | `claude update`, or install Node.js 22.19.0 or later |
| `claude_agent_acp` | Claude's ACP adapter 0.118.1 is installed | `lunafold setup --adapter`, which a build from source refuses. In the early version, run `node setup/dist/cli.js init --dev "$PWD" --adapter` in your checkout |
| `npm_globals_left_out` | A note, not a failure: it names global npm packages that are linked on this computer, which a server does not install | None |
| `agent_auth` | Claude Code is signed in on this computer. A failure is a warning, not an error | Run `claude` and sign in |
| `daemon`, `router` | Lunafold's background service runs, and the hub answers | `lunafold daemon`, or log out and in again. For the hub: check the network, and `routerUrl` in `~/.lunafold/config.json` |

## Read `lunafold status`

| Line | Meaning |
| --- | --- |
| `router: connected` | This computer reaches the hub. Otherwise the line reads `router: not connected: <message> (<code>)` |
| `space <workspace id>: idle (0 up, 0 down)` | One line per workspace: the sync state, then the uploads and downloads that wait. The state is `idle`, `syncing` or `error`. A known gap: the line can read `idle (0 up, 0 down)` during an upload or a download, while syncing is paused and while this computer is behind, so `idle` does not prove that everything is synced |
| `guard <workspace id>: root_missing, 12 deletes held` | The workspace's folder is missing, unmounted, unreadable or suddenly empty. Lunafold syncs no deletes until the folder is back |
| `guard <workspace id>: <reason>, 75 deletes held` | A mass delete waits for your decision. The next line gives its confirmation id |

The `space` lines count workspace files, which include a project's `CLAUDE.md` files. The conversation and Claude's
context are synced too, by themselves, and have no `space` line.

- `error`: the last sync round failed, and the status gives no reason. Lunafold tries most failures again by itself.
  One cause is Cloudflare's free daily limit: the hub then refuses changes (`platform_quota_exceeded`) until 00:00 UTC.
- `root_missing`: put the folder back first, then run `lunafold sync rescan`. A rescan of a folder that is still
  empty treats its files as deleted.
- A mass delete: more files than the larger of 50 and 30% of the workspace's files were deleted within 10 minutes.
  `lunafold sync confirm <confirmationId>` applies the deletes after you approve the request in the web app, and
  `lunafold sync reject <confirmationId>` drops them. Until then the files stay everywhere.
- Nothing syncs and no line says why: syncing may be paused, which no line shows. Run `lunafold sync resume`.

## A session is paused or in error

`lunafold sessions --json` gives the reason in the field `pausedReason`. The web app shows the reason in words.

| `pausedReason` | Meaning | What to do |
| --- | --- | --- |
| `laptop_away` | The mode is Laptop, and the computer sleeps | Wake the computer, or change the mode to Auto in the web app |
| `machine_not_configured` | No server is connected | The early version connects a server only in the first setup and refuses to add one later. In the beta: `lunafold add user@host` |
| `machine_offline` | Your server is not connected to the hub | Check the server, as "Check a server" below describes |
| `agent_auth_missing`, `agent_auth_failed` | Claude has no working sign-in on the server | On your computer, run `lunafold agent auth set --ssh user@host --now`, where `user@host` is your server's SSH address. The command asks for the sign-in and writes it to the server. `--now` restarts the container, which needs Docker Compose on the server |
| `budget_exceeded` | The daily limit on API spending is reached | Wait for 00:00 UTC, or raise the limit in the web app's settings |
| `input_timeout` | A question from Claude waited longer than one hour | Send a prompt |
| `open_in_stale_terminal` | The session is open in a plain `claude` terminal, which Lunafold cannot restart | Close that terminal. Starting Claude Code with `lunafold claude` avoids this |
| `space_too_large` | The workspace needs more than 40% of the free disk space on the server | Free disk space on the server, then retry the session in the web app |
| `state_unavailable` | The session's history is only on a computer that is offline | Bring that computer online |

A session in the state `error` has an `errorReason` in the same JSON, with a text in `errorMessage`: `resume_failed`
or `session_not_found` (Claude Code could not resume the session), `sync_timeout` (the machine that took the session
got no data for too long), `agent_start_failed` or `agent_crashed`, `install_failed` (the server could not install
Claude Code or its adapter), `create_failed` or `internal`. Choose Retry in the web app: no command retries.

## Check a server

`lunafold doctor` does not check a server yet (beta). Run these commands on the server. Lunafold's container is
named `lunafold-machine`, and its files are in `~/.lunafold`. The first command shows whether the container is up.
The second prints the last 100 log lines, in JSON. The third prints `healthy`, or `unhealthy:` and the reason.

```sh
docker ps --filter name=lunafold-machine
docker logs --tail 100 lunafold-machine
docker exec lunafold-machine lunafold runner health
```

`healthy` means the runner wrote its health file in the last 30 seconds and is connected to the hub. At its first
start a server installs Claude Code from npm, and tries again for as long as npm cannot be reached.

On your computer the log is `~/.lunafold/logs/daemon.log`: JSON lines, at most 10 MiB a file, 5 files kept. The sync
engine's own messages are not in the log yet. Logs hold no prompts, tokens or request bodies. Read a log before you
share it: a log file for bug reports, with secrets removed, is planned (beta).

## Known limits of the early version

| Limit today | In the beta |
| --- | --- |
| The package on npm only holds the name. Setup runs from a checkout as `node setup/dist/cli.js`, and `lunafold setup` refuses to run in a build from source ([setup](https://lunafold-snowy.vercel.app/docs/setup.md)) | `npx lunafold init` |
| One Mac, with macOS 13 or later, and one server. Setup refuses any other computer, and no command adds a second computer | Linux PCs, Windows PCs through WSL2, `npx lunafold join`, and several servers with pick, pause and resume |
| A server is connected only in the first setup, and that path is tested in Docker, not yet on a rented server | `lunafold add user@host` at any time, tested at real providers |
| No GPU access. Claude cannot install system packages on a server | A machine with a GPU connects like any other. Claude gets admin rights |
| Each start of a server copies all your skills and plugins file by file, so a big Claude setup makes a handoff slow | Only what changed is copied |
| In Cloud mode a session cannot be switched back. Run `lunafold mode auto` first | A handoff shows what it waits for |
| The web app is laid out for a phone, and text may not appear while Claude writes | A redesigned web app with live text |
| Uninstall removes Lunafold from this computer only, and prints how to delete the rest. Nothing warns you when the bucket passes Cloudflare's free 10 GB | Uninstall removes the hub, the bucket and the server's container too. A warning before 10 GB |
| The known gaps in reliability: commits on two machines at once, folder deletes, Restore, a plain `claude` in a terminal and the sync status ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)) | Closed before the public beta |

## Next

- [FAQ](https://lunafold-snowy.vercel.app/docs/faq.md): short answers to the common questions.
- [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md): what is proven when a machine sleeps, crashes or goes offline, and the known gaps.
