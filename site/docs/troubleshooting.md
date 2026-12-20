# Fix a problem

> **Status.** Works today in the early version. The beta adds server checks and a log for bug reports.

Run `lunafold doctor` on your computer first: it checks your setup and prints a fix under each failed check.

Run these on your computer. Add `--json` to any of them for output that a script can read. If your shell does not
find `lunafold`, open a new terminal, or use its full path: `~/.lunafold/bin/lunafold`.

```sh
# checks your setup, prints fixes
lunafold doctor
# your hub, the mode, the sync
lunafold status
# your sessions and their state
lunafold sessions
```

In the output, `router` is your hub, the part of Lunafold in your Cloudflare account, and `space` is a workspace, a
folder you linked. Your computer shows as `laptop`, your server as `cloud machine` or `own machine`, and any machine
as `device`.

## A session did not move to your server

1. Check the mode: `lunafold mode` prints it. In Laptop mode, a session pauses while your computer sleeps.
2. Check that the session was running. An idle session stays where it is when you close the lid, and a prompt from
   the web app then runs it on your server.

## A session is paused

The web app says why, and has **Retry**: no command retries. `lunafold sessions --json` gives the same reason, in
`pausedReason`.

| The web app says | What to do | `pausedReason` |
| --- | --- | --- |
| "Laptop mode: waiting for your laptop to wake up." | Wake your computer, or choose Auto mode | `laptop_away` |
| "No cloud machine is set up." | You set up without a server, and setup cannot add one later. Wake your computer, or leave Cloud mode | `machine_not_configured` |
| "Your own machine is not connected." | Check your server, as "The server takes no sessions" says | `machine_offline` |
| "The runner has no Claude credential." or "Claude rejected the credential." | Set Claude's sign-in on your server with the command after this table, then choose Retry | `agent_auth_missing`, `agent_auth_failed` |
| "Today's cloud budget is used up" | Wait for 00:00 UTC, or raise "API spend" in the settings: see [What it costs](https://lunafold-snowy.vercel.app/docs/hosting.md) | `budget_exceeded` |
| "A question went unanswered for too long." | Send a prompt: Claude's question was cancelled after 1 hour | `input_timeout` |
| "Open in a terminal on your laptop that Lunafold cannot drive." | Close that terminal, and start Claude with `lunafold claude` next time | `open_in_stale_terminal` |
| "The folder is too large for the cloud machine's disk." | It needs over 40% of the server's free disk. Free space there, then choose Retry | `space_too_large` |
| "This session's state is only on your laptop" | Wake that computer or connect it, then choose Retry | `state_unavailable` |

```sh
# Claude's sign-in on your server
lunafold agent auth set \
  --ssh user@host --now
```

It asks for Claude's sign-in, such as your Anthropic API key, and writes it to the server over SSH, at `user@host`.

## Nothing syncs, or a file is missing

Caches and secret files never sync: see [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md). Open a file in the web app to see what your hub
holds, then read `lunafold status`:

| What you see | What to do |
| --- | --- |
| `router: not connected: <message> (<code>)` | Check the network. `lunafold doctor` checks your hub too |
| A `space` line that reads `error` | Wait: Lunafold tries most failures again. Past Cloudflare's free daily limit, sync waits until 00:00 UTC |
| `guard <id>: root_missing, 12 deletes held` | Your linked folder is missing or empty. Put it back, then run `lunafold sync rescan`. A rescan of an empty folder deletes its files |
| `guard <id>: <reason>, 75 deletes held` | A mass delete waits for you. Decide in the web app, or run a command that the next line prints |
| `idle (0 up, 0 down)`, and nothing moves | Syncing may be paused, which no line shows. Run `lunafold sync resume`, then `lunafold sync flush` |
| `syncing (1 up, 0 down)` that never changes | Your hub refused that upload and will not take it. No line says why. Check the file in the web app |
| Nothing moves, in a company network that inspects connections | Run `lunafold daemon stop`, then `lunafold daemon start`. Running sessions move, as when you close the lid |

## You cannot sign in to the web app

- **A new phone or browser:** on one that is signed in, open More, then Passkeys, and choose Get a setup link. Open
  that link on the new one. It works once.
- **Every passkey lost:** run setup again with `--recover`, as [Security](https://lunafold-snowy.vercel.app/docs/security.md) shows.

## The server takes no sessions

1. On your computer, run `lunafold machine`. It prints your server's state, such as `cloud machine: offline`.
2. If the server is offline, run these on the server. Lunafold's container there is `lunafold-machine`. If your user
   may not run Docker there, put `sudo` before each `docker`.

   ```sh
   # is the container up?
   docker ps --filter name=lunafold-machine
   # its last 100 log lines, in JSON
   docker logs --tail 100 lunafold-machine
   # healthy, or unhealthy: and why
   docker exec lunafold-machine \
     lunafold runner health
   ```

At its first start, a server installs Claude Code from npm. While npm cannot be reached, it tries again.

## In the beta

`lunafold doctor` also checks your server. One log file for bug reports leaves out keys, tokens, environment values,
chats and file contents.

## Details

Two fixes that `lunafold doctor` prints work differently in the early version:

- **`keychain`:** the printed fix needs a token that only setup had. Run setup again with `--recover` instead.
- **`claude_agent_acp`,** the adapter through which Lunafold runs Claude Code: a build from source refuses the
  printed fix. In the folder where you cloned Lunafold, reinstall the adapter:

  ```sh
  # reinstall only the adapter
  node setup/dist/cli.js init --dev "$PWD" --adapter
  ```

Your computer's log is `~/.lunafold/logs/daemon.log`. The sync writes there too, without file paths at the default
log level. The log holds no prompts, tokens or request bodies. Read a log before you share it.

## Next

- [Reliability and known gaps](https://lunafold-snowy.vercel.app/docs/reliability.md): what is safe today, and the rules to follow.
- [Questions](https://lunafold-snowy.vercel.app/docs/faq.md): short answers to common questions.
