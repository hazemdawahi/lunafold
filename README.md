<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/lunafold-logo-dark.svg">
    <img src="docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

<p align="center"><b>Link a folder to your own cloud or server. Switch any time.</b></p>

Lunafold lets Claude Code keep working when you close your laptop.

You work in a folder on your Mac as usual. Lunafold links that folder to a cloud machine you own, on Fly.io or your
own Linux server. Close the lid in the middle of a task, and the same Claude session moves to the cloud machine and
keeps working there. Open the lid, and it moves back to your Mac.

Your files, your `CLAUDE.md` files and Claude's context move with it, so Claude never starts over. From your phone
you can watch it, answer it and approve what it wants to do. Need more power for a project? Pick a bigger cloud
machine from your phone, up to 4 CPUs and 8 GB of memory on Fly.io.

<!-- Demo video goes here (docs/PLAN.md "Launch"). -->

> [!NOTE]
> **Pre-release:** not yet published or run with the real Claude Code.

## What syncs

Your folder and Claude Code's context: `CLAUDE.md` files, sessions, memory, to-dos, plans, settings, skills, slash
commands, agents, plugins and MCP config.

Logins, tokens and secret files such as `.env` and keys never sync. Changes keep 30 days of history, and conflicts
become copies instead of overwrites.

## Modes

- **Auto** (default): your Mac while it's awake, the cloud machine while it sleeps.
- **Laptop:** always your Mac; sessions pause while it sleeps.
- **Cloud:** always the cloud machine, which you can resize on Fly.io.

Switch from your phone or with `lunafold mode auto|laptop|cloud`.

## Your phone

A passkey-protected web page to watch and chat live, approve tool calls and edit files. Any WebDAV app can open and
save the files too.

## Costs

Everything runs in your own accounts; there is no Lunafold service and no sign-up.

- **Cloudflare** holds the files: free up to about 10,000 files and 10 GB.
- **Fly.io** runs the cloud machine from about $0.035 an hour and stops it after 10 idle minutes, so you pay only
  while it runs. Your own Linux machine with Docker costs nothing extra.
- **Claude** usage goes on your own subscription or API key. By default, cloud sessions pause for the day after 12
  machine hours or $25 of API spend.

## Setup

You need a Mac with Node.js 22.19+ and Claude Code 2.1.327+, a Cloudflare account with R2, and a Fly.io account or a
Linux machine with Docker. In the folder, run:

```sh
npx lunafold@<version> init
```

In about 5 minutes you sign in to Cloudflare and Fly, connect Claude, and create a passkey on your phone. No version
is published yet.

License: Apache 2.0. Open source and free to self-host.

<br>

<p align="center">
  <a href="https://github.com/hazemdawahi/lunafold"><img src="https://img.shields.io/github/stars/hazemdawahi/lunafold?style=for-the-badge&logo=github&logoColor=white&label=Star&labelColor=6b4bd8&color=f2c14e" alt="Star Lunafold on GitHub"></a>
</p>
<p align="center"><sub>Found Lunafold useful? A star helps others find it.</sub></p>
