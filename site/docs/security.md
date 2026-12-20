# Security

> **Status.** Early version (0.1.3 for Macs, built from source): the security model on this page is in the code, for one Mac and one server. Beta: approving another computer on your phone, a Linux PC's own secret store, and admin rights for Claude on a server.

This page answers who can reach your code and your machines when you use Lunafold, where each secret is kept, and
what Lunafold does not protect you from.

The names on this page: a computer is a machine you work at, a server is a Linux machine with Docker that you
connected, and a machine is either. The hub is the part of Lunafold that runs in your own Cloudflare account.

## Where your data lives

Everything is in accounts and on machines that are yours. There is no Lunafold server and no Lunafold account.
Computers, servers and browsers never get the bucket's credentials: every byte passes through the hub.

| What | Where it is | Who can read it |
| --- | --- | --- |
| Your project files, your `CLAUDE.md` files, the conversation and Claude's context | A private R2 bucket in your Cloudflare account, and every machine you connected | You, and whoever controls that Cloudflare account or one of those machines |
| The hub (the code calls it the router) | A Worker in your Cloudflare account | Only you. The hub has one owner and no sign-up |
| Logins, keys and `.env` files | Only on the machine they are on. A login is never synced. Today a key or a `.env` file reaches your other computers only when you allow that file. In the beta, values you pick go to the server you pick, sealed so the hub cannot read them | That machine, and the servers you gave a value to |

## Who signs in with what

Each machine, browser and app signs in with a credential of its own. The hub stores only a SHA-256 hash of each
token and app password, and only the public key of a passkey.

| Who | Signs in with | Where the secret is kept | When it ends |
| --- | --- | --- | --- |
| A computer | Its own device token | The macOS Keychain. On a Linux PC (beta): the system's secret store | When you revoke the computer |
| A server | Its own device token | A file only root can read, in Lunafold's Docker container on the server | When you revoke the server |
| You, in the web app | A passkey. There is no password | Your phone or your password manager | A web session ends after 7 days without use, and after 30 days at the latest |
| The `lunafold` command, for owner actions | A token you approve in the web app | Memory only, never a file | After one hour |
| A WebDAV file app | An app password, one per app | That app | When you delete the app password |

Setup pairs your first passkey and your server with single-use codes. The code for the passkey is valid for
10 minutes, and setup then shows the new passkey and asks "Is this you?". The code for a server is valid for one
hour. Every machine connects out to the hub over TLS. Another computer is approved on your phone (beta).

Wrong attempts are limited. After 20 failed sign-ins, 10 wrong codes or 10 wrong app passwords from one address in
15 minutes, the hub refuses more wrong attempts from that address. A correct attempt still passes.

## Fresh passkey checks

Being signed in is not enough for the actions that matter most. The web app asks for your passkey again, unless you
used your passkey in the last 5 minutes, before you add or delete a passkey, create an app password, change a
setting, revoke a machine, sign another browser out, confirm a held mass delete, erase a file with its history,
change a protected file such as `.mcp.json`, or approve a request from the `lunafold` command. Allowing a tool call
from the web app, for a session that runs on your computer, needs a passkey check from the last 15 minutes. Each of
these actions shows up as a security event among the warnings in the web app.

## What a server can and cannot do

- **No open ports.** A server connects out to the hub. Nothing connects in to the server.
- **Claude's sign-in never passes through the hub.** Each machine keeps its own Claude sign-in, and the bucket never
  holds one. For a server, setup sends the sign-in from your computer over SSH, or you type the sign-in at a prompt
  on the server. The server keeps the sign-in in the file `~/.lunafold/machine.env`, in plain text, readable only
  by the user who installed Lunafold there.
- **Claude is not root.** On a server Claude runs as the normal user `luna`, and only root can read Lunafold's own
  token. Admin rights for Claude inside a box, with the server's keys outside the box, are planned (beta).
- **Your permission rules come along.** A command that you allowed in Claude Code on your computer runs on the
  server without asking, and your own Claude Code hooks run there too. A known gap: a rule that you remove on your
  computer stays allowed on a server that already has it.
- **Risky changes wait for you.** Files that can run code or steer Claude are protected: `.claude/`, `.mcp.json`,
  `.git/config`, `.vscode/` and a few more. A change that a server makes to a protected file is not applied on your
  computer until you accept it: `lunafold review`, run on your computer, lists each waiting change and asks.
- **Allowed secrets stay off servers.** A never-synced file that you allowed is written to your computers only.
- **Treat a server as sensitive.** Anyone in the server's `docker` group is root on that server and can read
  Claude's sign-in there. Claude can also read the sign-in that Claude runs with.
- **Pinned software.** The server image is pinned by its digest and holds no Anthropic software. A server installs
  Claude Code from npm at its first start. The pinned version comes from a lockfile with a hash for each package.

## What Lunafold does not protect you from

- **No sandbox.** Claude runs with its user's rights and Claude Code's permission modes. Lunafold adds nothing on top.
- **Text that steers Claude.** `CLAUDE.md` files and Claude's memory stay writable from the web app and from
  servers, because Claude needs them on every machine. Text placed there can steer later replies.
- **Secrets inside a conversation.** If Claude prints a secret, for example the output of `cat .env`, the secret is
  in the conversation, and the conversation syncs as it is.
- **Your Cloudflare account is the root of trust.** Whoever controls that account can read the bucket and take over
  the hub. Lunafold does not encrypt your files with a key of your own before upload.
- **Other programs on your computer.** Any program that runs as your user can read the device token in the Keychain.

## If a machine or a passkey is lost

Revoke a lost machine in the web app's settings, or with the two commands below. The hub closes that machine's
connection at once. If you lost every passkey, or think someone else got in, run setup again with `--recover`.
Recovery takes your Cloudflare sign-in as the proof that you are the owner. Recovery ends every device token, web
session, app password and unused code, gives your computer a new token, and asks which passkeys are yours. Your
workspaces, their file history and your sessions stay, and a server needs a new code to connect again.

```sh
# lists your machines with their ids
lunafold devices
# <deviceId> is an id from that list; you approve the request in the web app
lunafold devices revoke <deviceId>
# early version, from a checkout (beta: npx lunafold init --recover)
node setup/dist/cli.js init --dev "$PWD" --recover
```

## What was reviewed

| Review | Date | Findings |
| --- | --- | --- |
| Security of the contracts: [`docs/reviews/contracts-security.md`](https://github.com/hazemdawahi/lunafold/blob/main/docs/reviews/contracts-security.md) | 2026-12-16 | 27: 2 blockers, 13 major, 12 minor |
| Correctness and data safety of the contracts: [`docs/reviews/contracts-correctness.md`](https://github.com/hazemdawahi/lunafold/blob/main/docs/reviews/contracts-correctness.md) | 2026-12-17 | 40: 1 blocker, 17 major, 22 minor |
| Whether the contracts can be built: [`docs/reviews/contracts-implementability.md`](https://github.com/hazemdawahi/lunafold/blob/main/docs/reviews/contracts-implementability.md) | 2026-12-17 | 28: 1 blocker, 8 major, 19 minor |
| Security of the code on machines, in the hub and in releases: `docs/integration/security-*.md` | 2026-12-17 | 17: 16 fixed, 1 reduced |

The contracts are Lunafold's specification, in the repository's folder `contracts/`. Every blocker and major
finding of the three contract reviews was applied, and so was every minor one except the parts that section 11.2 of
[`contracts/DECISIONS.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/DECISIONS.md) rejects with a reason. All four reviews are the project's
own, written while Lunafold was built. The repository holds no audit by an outside party. The exact security rules
are in [`contracts/auth.md`](https://github.com/hazemdawahi/lunafold/blob/main/contracts/auth.md).

## Next

- [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md): what is proven about overwrites, file history and handoffs, and the known gaps.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what is synced, and what never leaves a machine.
