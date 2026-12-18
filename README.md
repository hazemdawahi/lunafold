<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/lunafold-logo-dark.svg">
    <img src="docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

<p align="center"><b>Your files work while you sleep.</b></p>

Close your laptop and your Claude Code session keeps going on your own cloud machine. Open it, and the session comes
back.

<!-- Demo video goes here (docs/PLAN.md "Launch"). -->

- **Your own cloud.** Your folder and Claude Code's full state sync live to your Cloudflare account. No Lunafold
  service, no sign-up.
- **Your phone.** Watch and chat live, approve tool calls and edit files on a passkey-protected
  [web page](docs/guide/access.md#web-page).
- **Any file app.** [WebDAV apps](docs/guide/access.md#webdav) open and save your files, Excel and PDF included.

v1 is for one owner with one Mac and Claude Code. Codex, Gemini CLI and OpenCode are planned.

> [!NOTE]
> **Pre-release.** Built and tested locally; not yet published, deployed or run with the real Claude Code
> ([status](docs/guide/development.md#status)).

## Setup

You need:

- a Mac with Node.js 22.19+ and Claude Code 2.1.327+
- a Cloudflare account with R2 enabled
- for the optional cloud machine: a Fly.io account or a Linux machine with Docker, plus a Claude subscription or
  Anthropic API key

In the folder you want to sync, run:

```sh
npx lunafold@<version> init
```

It takes about 5 minutes and is safe to re-run. `<version>` is a release version; none is published yet
([setup guide](docs/guide/setup.md)).

## Three modes

- **Auto** (default): the Mac while it is awake, the cloud machine otherwise.
- **Laptop:** always the Mac; sessions pause while it sleeps.
- **Cloud machine:** always the cloud machine, resizable on Fly.io.

Switch on the web page or with `lunafold mode auto|laptop|cloud` ([modes guide](docs/guide/modes.md)).

## What syncs

| Syncs | Never syncs |
|---|---|
| your folder, uncommitted work and `.git` included | logins and tokens |
| Claude Code sessions, `CLAUDE.md` files, memory, to-dos, plans | secret files such as `.env` and keys |
| settings, skills, slash commands, agents, plugins, MCP config | secret-looking settings and caches |

Secrets are never synced as files; agent transcripts can contain secrets an agent displayed
([what syncs](docs/guide/what-syncs.md)).

## Hosting and costs

USD list prices, checked 2026-12-16:

| Part | Cost |
|---|---|
| Cloudflare Workers | Free plan $0; Paid $5/month, recommended above about 10,000 files |
| R2 storage | 10 GB-month free, then $0.015 per GB-month ($0.0185 from 2027) |
| Fly.io (default) | `small`: $0.0353 per running hour in `iad`; stops after 10 idle minutes |
| Your Linux machine with Docker | no extra fees |
| No cloud machine | free; sessions pause while the Mac sleeps |

At 2 hours a day, `small` in `iad` costs under $4 a month, Fly storage included. Claude usage goes on your
subscription or API key; by default, cloud sessions pause for the rest of the UTC day after 12 machine hours or $25 of
API cost ([hosting guide](docs/guide/hosting.md)).

## Safety

- **Version history** for 30 days, and **conflict copies** instead of overwrites.
- **Mass-delete guard:** large bursts of deletes wait for your confirmation.
- **One runner per session:** two devices never run the same session.
- **Protected files:** cloud edits to `.claude/`, `.mcp.json` or `.git/config` wait for `lunafold review` on the Mac.
- **Passkeys only** on the web page; the router keeps only token hashes.
- **No sandbox:** agents run with your user's rights ([security guide](docs/guide/security.md)).

## How it works

Your Mac, phone and cloud machine connect to a Worker in your Cloudflare account; files live in an R2 bucket. A
Durable Object decides which device runs each session, from the mode and whether the Mac is awake
([how it works](docs/guide/how-it-works.md)).

## Development

```sh
make test    # every component's tests, end-to-end included
make chaos   # fault-injection suite, about 17 minutes
```

You need Go 1.27.5, Node.js 22.19+, Docker and `openssl`. Tests use fakes, never real accounts
([development guide](docs/guide/development.md)).

## License

License: to be decided. The plan is open source and free to self-host, with an optional paid hosted version later
([docs/PLAN.md](docs/PLAN.md)).
