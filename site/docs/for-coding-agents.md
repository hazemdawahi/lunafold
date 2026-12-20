# For coding agents

> **Status.** Works today in the early version. The beta adds `join`, `add`, `machines`, `use`, `ports` and `link`.

Help a person use Lunafold: check their setup with read-only commands, promise nothing planned, and never print a
secret. Here "you" is the coding agent, and "the person" is the developer you help.

## What Lunafold does

Lunafold keeps the person's Claude Code folder, conversation and context in sync across their computers, their
servers and their phone, `CLAUDE.md` files included. Today the default mode, Auto, moves a running session to the
server when the Mac sleeps, and the person switches it back later. In the beta, they pick the machine for each
session, and nothing moves by itself. The hub is the part of Lunafold in their own Cloudflare account. A workspace
is a folder they linked. A computer is a machine they work at, and a server is a Linux machine with Docker that they
connected. Command output says `router` for the hub, `space` for a workspace, `laptop` for a computer and
`cloud machine` for a server.

<https://lunafold-snowy.vercel.app/llms.txt> links every page, and `llms-full.txt` beside it holds them all. Any
docs address plus `.md` gives that page as Markdown. The code is the last word on what exists today.

## Today and in the beta

| Part | Today, in the early version | In the beta |
| --- | --- | --- |
| Install | A build from source on a Mac, with setup run as `node setup/dist/cli.js`: [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) | `npx lunafold init`. Until then, the npm package only holds the name |
| Computers | One Mac with macOS 13 or later | More with `npx lunafold join <hub-address>`: a Mac, a Linux PC, or a Windows PC through WSL2 |
| Servers | One, connected during the first setup | `lunafold add user@host` at any time, several servers, and pause, stop and start |
| Projects | One linked folder, and every session works in it | One folder with many projects. `lunafold link` links more folders |
| Ports | No command | `lunafold ports` lists them, and `lunafold ports open 3000` opens one on the computer |

A planned thing has "(beta)" at the end of its title, heading or row of the map. Or "In the beta" starts its
heading, its table column or its sentence. Or its code block starts with `# beta: ...`. Everything else works today.

## Commands that only read

Run these on the person's computer without asking. If the shell does not find `lunafold`, use its full path,
`~/.lunafold/bin/lunafold`.

| Command | What it shows |
| --- | --- |
| `lunafold doctor` | The setup of this computer, with a fix under each failed check |
| `lunafold status` | The hub connection, the mode, each workspace's sync state and held changes. `idle` does not prove that all synced |
| `lunafold sessions` | Each session's id, state, place and title |
| `lunafold machine` | The server's state and today's API cost |
| `lunafold devices` | The person's machines: id, kind, name and whether each is online |
| `lunafold mode`, `lunafold version` | The mode (`auto`, `laptop` or `cloud`), or the version |

## Commands that change something: ask first

| Command | What it does |
| --- | --- |
| `lunafold mode auto`, `lunafold mode laptop`, `lunafold mode cloud` | Sets where sessions run |
| `lunafold claude` | Runs Claude Code so that a handoff can stop and resume it. `--resume <sessionId>` continues a session |
| `lunafold bring-back <sessionId>` | Switches a session back to this computer when its reply ends, or at once with `--now` |
| `lunafold sync flush`, `lunafold sync rescan`, `lunafold sync pause`, `lunafold sync resume` | Uploads now, scans again, or pauses or resumes the sync of workspace files |
| `lunafold sync confirm <confirmationId>`, `lunafold sync reject <confirmationId>` | Applies or drops held changes, such as a mass delete. The person approves a confirm in the web app |
| `lunafold review` | Lists a server's changes to protected files. The person accepts or rejects each |
| `lunafold spaces allow-secret <workspace> <pattern>` | Lets files that look like secrets sync, to computers only |
| `lunafold devices revoke <deviceId>` | Ends a machine's access. The person approves in the web app |
| `lunafold agent auth set --ssh user@host` | Sets Claude's sign-in on the server. The person types the key at its prompt, not you |

In the beta, `lunafold machines` and `lunafold use <name>` come too. All options: [Commands](https://lunafold-snowy.vercel.app/docs/cli.md).

## Check a setup

Run the read-only commands with `--json`, and read these fields:

- `lunafold doctor --json` holds a list `checks`, each with `id`, `ok`, `severity`, `message` and `fix`. Tell the
  person each failed check and its `fix`, and run a fix only when they agree.
- `lunafold status --json` holds `version`, `deviceId`, `router`, `mode`, `awake`, `spaces`, `leases` (the
  sessions that this computer runs now) and `guards`. A `guard` means that a mass delete or a missing folder waits
  for the person.
- `lunafold sessions --json` holds a list `sessions`. A paused one has a `pausedReason`. One in the state `error` has
  an `errorMessage` and an `errorReason`, such as `sync_timeout` or `agent_crashed`. Retry is in the web app.
- On a server, `docker exec lunafold-machine lunafold runner health` prints `healthy`, or `unhealthy:` and why.

## What you must never do

- **Never print a token, a key or a password.** That covers the computer's token in the Keychain, app passwords,
  API keys, `claude setup-token` tokens, `CLOUDFLARE_API_TOKEN`, and setup's links and codes. It also covers
  `~/.lunafold/machine.env` on a server, which holds Claude's sign-in in plain text.
- **Never edit Lunafold's own files by hand:** `~/.lunafold` on a computer, Lunafold's hooks in Claude Code's
  settings, and `machine.env` and `compose.yaml` on a server. `lunafold hooks install` puts the hooks back. One file
  there is the person's: `~/.lunafold/machine-setup.sh`, the script that their server runs at every start.
- **Never promise a planned thing.** Say that it is planned, and give today's way.
- **Pass on today's rules.** Until the known gaps close, the person commits in a synced repository on one machine
  at a time. To check a file, ask the person to open it in the web app, rather than trust `idle`.
- **Never decide for the person.** `lunafold sync confirm`, `lunafold review accept`, `lunafold devices revoke`,
  setup with `--recover` and uninstall with `--purge` delete files, accept risky changes or end access. Explain
  each, and let the person run it.

## A prompt to paste

The person can paste this prompt into their coding agent, and add a question on the last line.

```text
Help me with Lunafold. Read https://lunafold-snowy.vercel.app/llms.txt
first, then the pages it links that fit my question, as Markdown.
Lunafold is an early version for Macs, built from source, and
"npx lunafold" sets nothing up until the beta. What the docs mark as
planned does not work yet: tell me so, and do not promise it.
First run "lunafold doctor --json" and "lunafold status --json", tell
me what they show, and ask me before you change anything. Never print
a token, a key or a password. Never edit ~/.lunafold or Lunafold's
hooks by hand.
My question:
```

## Next

- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): every command and its options.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what each check and each paused reason means.
