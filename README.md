<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

<p align="center"><b>One workspace. Every machine you own.</b></p>

<p align="center">
  <a href="https://lunafold-snowy.vercel.app"><img src="https://img.shields.io/badge/website-lunafold-6b4bd8?style=for-the-badge" alt="Website"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache_2.0-6b4bd8?style=for-the-badge" alt="Apache 2.0"></a>
  <a href="https://github.com/hazemdawahi/lunafold"><img src="https://img.shields.io/github/stars/hazemdawahi/lunafold?style=for-the-badge&logo=github&logoColor=white&label=star&labelColor=6b4bd8&color=f2c14e" alt="Star Lunafold on GitHub"></a>
</p>

Lunafold keeps your Claude Code folder, conversation and context in sync across your laptop, your desktop, your
servers and your phone. Close the lid and Claude keeps working on the machine you choose. Open the laptop again,
or sit down at another computer, and everything is there.

> **Status.** Lunafold is being built in the open for a public beta planned for early 2027. The code on `main` is
> an early version for Macs (0.1.3) and is not on npm yet. Parts marked **beta** are planned for that beta and are
> not in the early version.

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: close the lid and your server takes over; open it and switch the session back.</sub></p>
-->

## Quick start

One command per machine. These are the commands of the public beta.

```sh
# on your first computer: signs in to Cloudflare, links your folder,
# and ends with a code to scan with your phone
npx lunafold init

# on another computer (Mac, Linux, or Windows through WSL2)
npx lunafold join

# connect a server: any Linux machine with Docker, with or without a GPU
lunafold add user@your-server
```

Setup checks everything before it creates anything, then walks you through your first handoff.

## How it works

1. **Start on your laptop.** Link a folder and use Claude Code as you do today.
2. **Continue on another computer (beta).** Add a Mac, a Linux PC or a Windows PC and download the folder there.
   It is a normal folder that stays in sync both ways, like a synced drive.
3. **Pick a server for the heavy work.** Close the lid and Claude keeps working there. In the beta you keep
   several machines connected, choose one per task, pause one or shut it down, and Claude can install what your
   project needs.
4. **Check in from your phone.** A passkey-protected web app, served from your own Cloudflare account, shows what
   Claude is doing and lets you answer its questions, send prompts and read your files.
5. **Come back with nothing lost.** Switch the session back to any computer. If two sides changed a file, both
   versions are kept, and every file can be restored for 30 days.

When you open your laptop, a session on a server stays there, in case Claude is still working, until you choose
**Switch to laptop**: right away, or once Claude finishes its reply.

## What syncs

More than your source code. Your `CLAUDE.md` files and Claude's context are synced too, so Claude continues with
everything it already knew.

| Direction | What |
| --- | --- |
| Both ways | Project files (uncommitted and untracked ones too), project `CLAUDE.md` files, the conversation, memory, plans and tasks |
| From your computer to your other machines | Your global `CLAUDE.md`, settings with secrets removed, skills, slash commands, agents, plugins, MCP configuration |
| Never | Logins, keys, `.env` files and files your `.gitignore` excludes, unless you allow them |

## Your machines

Lunafold doesn't rent you a machine and has no server of its own. It connects to the machines you bring.

| Machine | How you connect it | Available |
| --- | --- | --- |
| Your Mac | `npx lunafold init` | Early version |
| More computers: a Mac, a Linux PC, or a Windows PC through WSL2 | `npx lunafold join`, approved on your phone | Beta |
| Any Linux machine with Docker, with or without a GPU, at any provider or at home | `lunafold add user@host`, or one line pasted on the machine | Early version; tested on real machines for the beta |

A server connects out to your workspace, so you open no ports. To use a GPU it needs an NVIDIA card with its
driver and NVIDIA's Container Toolkit, and Lunafold tells you if one is missing.

Lunafold never creates, resizes or deletes a server. Pausing a server stops Lunafold's use of it. Shutting it down
powers it off, if you allowed that when you connected it, and you start it again at your provider. Some providers
keep billing a server that is powered off until you delete it, and Lunafold tells you when that is the case.

The early version can also create a machine at Fly.io. That path is being switched off: from the beta on, you
bring your own machine.

## Three ways to work

| Mode | Behavior |
| --- | --- |
| Auto (default) | Use your computer while it's awake and your server while it sleeps. A session on the server stays there until you switch it back. |
| Laptop | Always run locally. Sessions wait when your computer sleeps. |
| Cloud | Always run on your server, even when your computer is awake. |

```sh
lunafold mode auto
lunafold mode laptop
lunafold mode cloud
```

## FAQ

**How is this different from SSH or tmux?** Those keep the work on one machine. Lunafold moves the session itself,
with its files and context, so the machine you started on can be off.

**What happens to my git repo and uncommitted work?** It moves as it is. Lunafold syncs the working folder, so
there is nothing to commit or push first.

**Where does my code go?** Into your own Cloudflare account and onto your own machines. There is no Lunafold
server and no Lunafold account.

**Do I need an Anthropic API key?** Yes, for now. Signing in with a Claude subscription on a server is being
checked against Anthropic's terms.

**What does it cost?** Lunafold is free. You pay your own providers: your server for as long as it exists, and
Cloudflare, whose free plan covers typical use. By default, sessions on a server pause for the day after 12 hours
of run time or $25 of API spending.

**Can I use it today?** The early version runs on a Mac with macOS 13 or later, Node.js 22.19+ and Claude Code
2.1.327+, with a Cloudflare account with R2. It is not on npm, so there is no one-command install until the beta.
To work on Lunafold itself, clone the repository and run `make test`. It builds and tests every part.

## The phone page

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

## License

Apache 2.0. Open source and free to run on your own accounts and machines.

---

<p align="center"><b>Bring your own compute.</b></p>
