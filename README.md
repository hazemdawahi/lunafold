<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

## One workspace. Every machine you own.

Lunafold keeps your Claude Code folder, conversation and context in sync across your laptop, your desktop, your
servers and your phone. Close the lid and Claude keeps working on the machine you choose. Open the laptop again,
or sit down at another computer, and everything is there.

**Bring your own compute.** Open source. Your accounts, your machines.

Website: https://lunafold-snowy.vercel.app

> **Status.** Lunafold is being built in the open for a public beta planned for early 2027. The code on `main` is
> an early version for Macs (0.1.3) and is not on npm yet. Parts marked **beta** below are planned for that beta
> and are not in the early version.

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: close the lid and your server takes over; open it and switch the session back to the Mac.</sub></p>
-->

## Why Lunafold?

I prefer working locally, but I don't always want to be tied to my laptop.

When I'm away, I want to continue from my phone. When I get back, I want everything I worked on to already be on
my Mac. And when a project needs more power than my laptop has, I want to use a stronger machine without moving
files by hand, pushing commits or restarting conversations.

Lunafold makes your computers and your servers feel like one continuous workspace.

## What it does

- **Close the lid and Claude keeps working.** The session moves to your own server and continues there. When you
  open your Mac, the session stays on the server, in case Claude is still working, until you choose **Switch to
  laptop**: right away, or once Claude finishes its reply.
- **The same folder on every computer (beta).** Add another Mac, download your folder there and work on it. It is
  a normal folder that stays in sync both ways, like a synced drive, with or without Claude.
- **Pick the machine for the job (beta).** Keep several machines connected and choose where each session runs: a
  small server for everyday work, a bigger one for builds, a machine with a GPU for training. Claude can install
  what a project needs there.
- **Follow it from your phone.** A passkey-protected web app, served from your own Cloudflare account, shows what
  Claude is doing. You can answer its questions, send prompts, start sessions and read or edit your files.
- **Nothing gets lost.** When two sides change the same file, both versions are kept, and earlier versions of
  every file can be restored for 30 days.

## What syncs

Lunafold syncs more than your source code. Your `CLAUDE.md` files and Claude's context are synced too, so Claude
continues with everything it already knew.

**Both ways:**

- Project files, with uncommitted and untracked ones
- Project-level `CLAUDE.md` files
- Claude's conversation history
- Memory, plans and tasks

**From your Mac to your other machines:**

- Your global `CLAUDE.md`
- Settings, with secrets removed
- Skills, slash commands, agents and plugins
- MCP configuration

Logins never sync. Secret files, keys, `.env` files and files excluded by `.gitignore` stay local unless you allow
them.

## Bring your own machines

Lunafold doesn't rent you a machine and has no server of its own. It connects to the machines you bring.

| Machine | How you connect it | Available |
| --- | --- | --- |
| Your Mac | Setup, once | Early version |
| More Macs | `npx lunafold join` on the new Mac, approved on your phone | Beta |
| Any Linux machine with Docker, with or without a GPU, at any provider or at home | One command from your Mac, or one line pasted on the machine | Early version; tested on real machines for the beta |
| A Linux or Windows PC as the computer you work at | | Planned, after the beta |

A machine with a GPU connects like any other. To use the GPU, it needs an NVIDIA card with its driver and NVIDIA's
Container Toolkit, and Lunafold tells you if one of them is missing.

Why Macs first: Lunafold's engine already runs on Linux, which is how it runs on your servers. What a computer
you work at needs on top is specific to each system: noticing that the lid closed, running in the background,
watching files and keeping tokens safe. That part exists for macOS today. Until it exists for Linux and Windows, a
Linux PC with Docker can still join as a machine Claude runs on.

**Use, pause, shut down (beta).** From your phone or terminal you pick the machine a session runs on. Pausing a
server stops Lunafold's use of it: its sessions move back to your Mac or wait. Shutting it down powers the server
off, if you allowed that when you connected it, and you start it again at your provider.

Lunafold never creates, resizes or deletes a server. Some providers keep billing a server that is powered off
until you delete it, and Lunafold tells you when that is the case.

The early version can also create a machine at Fly.io. That path is being switched off: from the beta on, you
bring your own server.

## Three ways to work

| Mode | Behavior |
| --- | --- |
| Auto (default) | Use your Mac while it's awake and your server while it sleeps. A session on the server stays there until you switch it back. |
| Laptop | Always run locally. Sessions wait when your Mac sleeps. |
| Cloud | Always run on your server, even when your Mac is awake. |

Switch modes from your phone or terminal:

```sh
lunafold mode auto
lunafold mode laptop
lunafold mode cloud
```

## Your phone is another way to work

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/dark-02-sessions.png">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/light-02-sessions.png" width="260" alt="The phone page's session list: three sessions wait for an answer, each marked laptop or cloud">
  </picture>
  &nbsp;
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/dark-03-chat-permission.png">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/light-03-chat-permission.png" width="260" alt="A session on the cloud machine asks to run go test, with Allow, Always allow and Reject">
  </picture>
</p>
<p align="center"><sub>The phone page of the early version, shown with sample data. The beta brings a new design for phones and laptops.</sub></p>

## Your infrastructure. Your rules.

There is no central Lunafold service, mandatory account or subscription. Everything runs in your own accounts:

- Your computers, for local work.
- Your own Linux servers, for work while you're away or work that needs more power.
- Your Cloudflare account, for file sync and the web app.
- Your Claude API key or subscription, for AI usage.

No GitHub repository is required.

## Costs

Lunafold is free and open source. You pay your own providers:

| What | Cost |
| --- | --- |
| Lunafold | Free |
| Your server | What your provider charges, for as long as the server exists |
| Cloudflare | Its free plan covers typical use |
| Claude | Your API usage, or your eligible subscription |

By default, sessions on a server pause for the day after 12 hours of run time or $25 of API spending. Check
Anthropic's terms before using your Claude subscription on a server.

## Getting started

There is no installable release yet: Lunafold is not on npm, and the public beta will be the first version you
install with one command.

The beta's setup is one command on your Mac, `npx lunafold init`. It asks four things: to sign in to Cloudflare,
your server's address, how Claude signs in on that server, and which folder to link. It checks everything before
it creates anything, and ends with a code you scan to open your workspace on your phone.

What you will need:

- A Mac with macOS 13 or later; Linux and Windows computers come later
- Node.js 22.19+ and Claude Code 2.1.327+
- A Cloudflare account with R2
- A Linux server with Docker, at any provider

To work on Lunafold itself, clone the repository and run `make test`. It builds and tests every part.

## Project status

Early version 0.1.3 for Macs, tried on real accounts but not yet published. The public beta is planned for early
2027. Expect rough edges, and report what breaks in GitHub issues.

## License

Apache 2.0. Open source and free to run on your own accounts and machines.

---

<p align="center"><b>One workspace. Every machine you own.</b></p>

<br>

<p align="center">
  <a href="https://github.com/hazemdawahi/lunafold"><img src="https://img.shields.io/github/stars/hazemdawahi/lunafold?style=for-the-badge&logo=github&logoColor=white&label=Star&labelColor=6b4bd8&color=f2c14e" alt="Star Lunafold on GitHub"></a>
</p>
<p align="center"><sub>Found Lunafold useful? A star helps others find it.</sub></p>
