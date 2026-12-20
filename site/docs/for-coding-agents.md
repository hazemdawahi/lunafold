# For coding agents

> **Status.** Early version (0.1.3 for Macs, built from source): every command in the two tables of commands on this page is in the code. Beta: `npx lunafold init` from npm is planned, and `npx lunafold join`, `lunafold add`, `lunafold machines` and `lunafold use` are planned and are not in the code.

This page answers what a coding agent needs to help a person use Lunafold: what works today, where the facts are,
which commands exist, how to check a setup, and what an agent must never do. On this page "you" is the coding
agent, and "the person" is the developer you help. A person can paste the prompt at the end into their agent.

## What works today and what is planned

Lunafold keeps the person's Claude Code folder, conversation and context in sync across their laptop, their desktop,
their servers and their phone. Their `CLAUDE.md` files and Claude's context are synced too. When the laptop lid
closes, a running session can move to a server, and the person switches the session back later.

| Part | Early version: in the code today | Beta: planned for early 2027 |
| --- | --- | --- |
| Install | A build from source on a Mac. The package on npm only holds the name | `npx lunafold init` |
| Computers | One Mac with macOS 13 or later | More computers with `npx lunafold join`: a Mac, a Linux PC, or a Windows PC through WSL2 |
| Servers | One server, which is a Linux machine with Docker, connected in the first setup only | `lunafold add user@host` at any time, several servers with pick, pause and resume, and GPU access |
| Web app | Sessions and files on a phone, behind a passkey | A redesign that also fits a laptop screen |

`npx lunafold` sets nothing up today: the package on npm only holds the name until the beta, prints a short notice and
changes nothing. The early version's setup runs from a checkout, as `node setup/dist/cli.js` ([setup](https://lunafold-snowy.vercel.app/docs/setup.md)).

## Where the facts are

| Address | What it holds |
| --- | --- |
| <https://lunafold-snowy.vercel.app/llms.txt>, <https://lunafold-snowy.vercel.app/llms-full.txt> | The list of the pages, with one link and one line for each page, and every page in one file |
| <https://lunafold-snowy.vercel.app/docs/cli.md> | One page as Markdown. The address of any docs page plus `.md` gives that page as Markdown |

Read the docs as Markdown: no page depends on a picture. The same pages are in the repository, in `docs/guide/`. The
code is the last word on what exists today. The contracts in `contracts/` say how the built parts work, and the plan
in `docs/LAUNCH.md` says what is planned. To work on Lunafold's own code, read `AGENTS.md` first.

## The commands that exist

Run these commands on the person's computer. If the shell does not find `lunafold`, the program is at
`~/.lunafold/bin/lunafold`. Each command exits with 0 on success, 1 on failure and 2 on wrong usage.

These commands only read. You can run them without asking:

| Command | What it is for |
| --- | --- |
| `lunafold doctor` | Checks the install on this computer and prints a fix under each failed check |
| `lunafold status` | The connection to the hub, the mode, each workspace's sync state, and changes that wait for confirmation. A known gap: the state `idle` does not prove that everything is synced |
| `lunafold sessions` | Every session: its id, its state, where it runs and its title |
| `lunafold machine` | The server's state and today's API cost. The run time it prints stays at 0 for a server the person connected |
| `lunafold devices` | The person's machines: id, kind, name and whether each one is online |
| `lunafold mode`, `lunafold version` | Prints the mode (`auto`, `laptop` or `cloud`), or the version |

These commands change something. Ask the person first:

| Command | What it is for |
| --- | --- |
| `lunafold mode auto`, `lunafold mode laptop`, `lunafold mode cloud` | Sets on which machine sessions run ([modes](https://lunafold-snowy.vercel.app/docs/modes.md)) |
| `lunafold claude` | Runs Claude Code in a terminal so that a handoff can stop it and resume it. `lunafold claude --resume <sessionId>` continues a session |
| `lunafold bring-back <sessionId>` | Switches a session from the server back to this computer when its reply ends. With `--now` the reply stops on the server and continues here |
| `lunafold sync rescan`, `lunafold sync pause`, `lunafold sync resume`, `lunafold sync flush` | Scans the folders again, pauses or resumes the syncing of workspace files, or uploads what is pending now |
| `lunafold sync confirm <confirmationId>`, `lunafold sync reject <confirmationId>` | Applies or drops changes that Lunafold holds back, such as a mass delete. The person approves a confirm in the web app |
| `lunafold review` | Lists changes that a server made to protected files such as `.claude/` and `.mcp.json`. The person accepts or rejects each change |
| `lunafold spaces allow-secret <space> <pattern>` | Lets files sync that Lunafold skips because they look like secrets |
| `lunafold devices revoke <deviceId>` | Ends a machine's access. The person approves in the web app |
| `lunafold agent auth set --ssh <user@host>` | Sets Claude's sign-in on the server over SSH. The command asks for the key at a prompt: the person types it, not you |

Every command with its options is on the [commands](https://lunafold-snowy.vercel.app/docs/cli.md) page. These commands are planned and do not exist yet
(beta): `npx lunafold join`, `lunafold add user@host`, `lunafold machines` and `lunafold use <name>`.

## Check a setup

Run the first three commands on the person's computer. With `--json` you can parse the output.

```sh
# a list "checks": each check has "id", "ok", "severity", "message", "fix"
lunafold doctor --json
# "router", "mode", "awake", "spaces" with each "state", "leases", "guards"
lunafold status --json
# a list "sessions": "pausedReason" or "errorReason" says why one does not run
lunafold sessions --json
# on a server: prints "healthy", or "unhealthy:" and why
docker exec lunafold-machine lunafold runner health
```

`lunafold doctor` exits with 1 when a check of severity `error` fails. Tell the person each failed check and its
`fix`, and run a fix only when the person agrees. In the plain output of `lunafold status`, a `guard` line means a
mass delete or a missing folder waits for the person. Every check and reason: [troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md).

## What you must never do

- **Never print a token, a key or a password.** That covers the computer's device token in the macOS Keychain, an
  app password, an Anthropic API key, a token from `claude setup-token`, the value of `CLOUDFLARE_API_TOKEN`, the
  links and codes that setup prints, and the file `~/.lunafold/machine.env` on a server, which holds Claude's
  sign-in in plain text. Keep these out of your output, out of files and out of commits.
- **Never edit Lunafold's own files by hand**: everything in `~/.lunafold` on a computer, Lunafold's hooks in
  Claude Code's settings, and `machine.env` and `compose.yaml` in `~/.lunafold` on a server. Use the commands
  instead: `lunafold hooks install` puts the hooks back. One file in `~/.lunafold` is the person's:
  `machine-setup.sh`, their own script that the server runs at every start.
- **Never promise more than the docs do.** A thing marked "(beta)" is planned for early 2027 and does not work yet.
  [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps) lists the known gaps. Until they are closed, commit in a synced repository
  on one machine at a time, and do not read `idle` in `lunafold status` as proof that everything is synced.
- **Never decide for the person.** Some commands delete files, accept changes to files that can run code, or end
  access: `lunafold sync confirm`, `lunafold review accept`, `lunafold devices revoke`, setup with `--recover` and
  uninstall with `--purge`. Say what the command does, and let the person run it or approve it.

## A prompt to paste

A person can paste this prompt into their coding agent and add their question on the last line.

```text
Help me with Lunafold. First read https://lunafold-snowy.vercel.app/llms.txt and then, as Markdown, the pages it links that fit my question.
Lunafold is an early version for Macs, built from source. The package on npm only holds the name until the beta, so "npx lunafold" sets nothing up. A thing the docs mark "(beta)" is planned and does not work yet: tell me so, and do not promise it.
Before you change anything, run "lunafold doctor --json" and "lunafold status --json" and tell me what they show. Ask me before you run a command that changes something.
Never print a token, a key or a password, and do not edit the files in ~/.lunafold or Lunafold's hooks by hand.
My question:
```

## Next

- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): every command and every option.
- [Troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what each check and each paused reason means.
