<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

<p align="center"><b>Link a folder to your own cloud or server. Switch any time.</b></p>

Lunafold lets Claude Code keep working when you close your laptop.

You work in a folder on your Mac as usual. Lunafold links that folder to a cloud machine you own, on Fly.io or your
own Linux server. Close the lid in the middle of a task, and the same Claude session moves to the cloud machine and
keeps working there. Open the lid, and once Claude finishes its current reply, the session moves back to your Mac.

Your files, your `CLAUDE.md` files and Claude's context move with it, so Claude picks up the task with its full
history. While the Mac sleeps, you can follow it on your phone, answer it and approve what it wants to do. Need more
power for a project? Pick a bigger cloud machine from your phone, up to 4 CPUs and 8 GB of memory on Fly.io.

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: close the lid and the cloud machine takes over; open it and the session comes back to the Mac.</sub></p>
-->

> [!NOTE]
> **Pre-release:** not yet published or run with the real Claude Code.

## What syncs

- **Both ways:** the folder, including uncommitted work and its `CLAUDE.md` files, and Claude's context: the sessions
  started in the folder, memory, to-dos and plans.
- **Mac to cloud machine only:** `~/.claude/CLAUDE.md`, settings (secrets removed), skills, slash commands, agents,
  plugins and MCP config.

Logins never sync. Secret files such as `.env` and keys, and files that `.gitignore` skips, stay out unless you allow
them. Old versions are kept for 30 days, and conflicts become copies instead of overwrites.

## Modes

- **Auto** (default): your Mac while it's awake, the cloud machine while the Mac sleeps.
- **Laptop:** always your Mac. Sessions wait while the Mac sleeps.
- **Cloud:** always the cloud machine.

Switch from your phone or with `lunafold mode auto|laptop|cloud`.

On Fly.io you can switch the cloud machine to a bigger or smaller size any time, from your phone or with
`lunafold machine size small|medium|large`:

| Size | CPUs | Memory | While it runs |
|---|---|---|---|
| Small (default) | 2 shared | 4 GB | $0.035 an hour |
| Medium | 2 dedicated | 4 GB | $0.092 an hour |
| Large | 4 dedicated | 8 GB | $0.18 an hour |

If Claude is working, Lunafold asks first; then the machine restarts at the new size and Claude carries on. Prices
are Fly's US East prices. On your own Linux server, Claude can use the whole server.

## Your phone

A passkey-protected web page in your Cloudflare account: watch sessions live, approve tool calls, start new sessions
and edit files. WebDAV file apps can open and save the files too.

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
<p align="center"><sub>The phone page, shown with sample data.</sub></p>

## Costs

Everything runs in your own accounts; there is no Lunafold service and no sign-up.

- **Cloudflare** holds the files: free up to about 10,000 files and 10 GB.
- **Fly.io** runs the cloud machine from about $0.035 an hour and stops it after 10 idle minutes. Its disk costs under
  $2 a month. Your own Linux server with Docker costs nothing extra.
- **Claude** usage goes on your own subscription or API key. Check that using your subscription on your own cloud
  machine fits Anthropic's terms for your plan; an API key avoids the question. By default, cloud sessions pause for
  the day after 12 machine hours or $25 of API spend.

## Setup

You need a Mac with Node.js 22.19+ and Claude Code 2.1.327+, a Cloudflare account with R2, and a Fly.io account with
a card or a Linux server with Docker. In the folder, run:

```sh
npx lunafold@<version> init
```

Setup signs you in to Cloudflare, takes a Fly token or sets up your server, connects Claude and has you create a
passkey on your phone. At the end it offers to put the `lunafold` command on your `PATH` with one line in your shell
profile (`~/.zprofile` for zsh); open a new terminal to use it. No version is published yet.

License: Apache 2.0. Open source and free to self-host.

<br>

<p align="center">
  <a href="https://github.com/hazemdawahi/lunafold"><img src="https://img.shields.io/github/stars/hazemdawahi/lunafold?style=for-the-badge&logo=github&logoColor=white&label=Star&labelColor=6b4bd8&color=f2c14e" alt="Star Lunafold on GitHub"></a>
</p>
<p align="center"><sub>Found Lunafold useful? A star helps others find it.</sub></p>
