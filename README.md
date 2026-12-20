<p align="center">
  <picture>
    <source media="(max-width: 540px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/hero-narrow.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/hero.svg" width="100%" alt="Lunafold. One workspace. Every machine you own. A crescent moon with a laptop, a phone, a desktop and a server circling it.">
  </picture>
</p>

<p align="center">
  <a href="https://lunafold-snowy.vercel.app"><picture><img src="https://img.shields.io/badge/website-lunafold-6b4bd8?style=flat&labelColor=1d1533&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI%2BPHBhdGggZmlsbD0iI2YyYzE0ZSIgZD0iTTEwLjQ3IDIuMTJBMTAgMTAgMCAxIDAgMjEuNDUgMTUuMjkgOC42NCA4LjY0IDAgMCAxIDEwLjQ3IDIuMTJaIi8%2BPC9zdmc%2B" alt="Website"></picture></a>
  <a href="LICENSE"><picture><img src="https://img.shields.io/badge/license-Apache_2.0-6b4bd8?style=flat&labelColor=1d1533" alt="Apache 2.0"></picture></a>
  <a href="https://github.com/hazemdawahi/lunafold"><picture><img src="https://img.shields.io/badge/star-f2c14e?style=flat&logo=github&logoColor=1d1533" alt="Star Lunafold on GitHub"></picture></a>
</p>

<p align="center"><b>Your coding agent keeps working on a machine you choose.</b></p>

<p align="center">Start on your laptop. Continue on your server, or&nbsp;<kbd>beta</kbd> on your desktop, a server with a GPU or a Mac with Xcode.<br>
Your files, your <code>CLAUDE.md</code> files and the agent's context stay in sync.<br>
Works with Claude Code today. More agents are coming.</p>

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: close the lid and your server takes over; open it and switch the session back.</sub></p>
-->

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-1-new.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Get started

**Your first computer.** <kbd>beta</kbd> It can be a Mac, a Linux PC or a Windows PC through WSL2. You also need a
Cloudflare account.

```sh
npx lunafold init
```

> **Status.** This command is for the public beta, planned for early 2027. Until then, it only prints a notice.
> Parts marked <kbd>beta</kbd> are planned. Today you can [try the early version](docs/guide/early-version.md) on a Mac.

Setup links the folder that holds your projects, such as `~/dev`. That folder is your workspace. Setup also creates
your hub in your Cloudflare account. The hub connects your machines. On your phone, you open the hub's web app.
There is nothing to install.

**Another computer.** <kbd>beta</kbd> Your phone shows this line with your own address. Run it on the new computer:

```sh
npx lunafold join lunafold-abc123.you.workers.dev
```

**A server.** <kbd>beta</kbd> It can be any Linux machine with Docker, at any provider or at home. Add it from any
of your computers:

```sh
lunafold add user@your-server
```

Your phone approves each new computer and server.

Read more: [Install (beta)](docs/guide/setup.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-2-waxing-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;How it works

<p align="center">
  <picture>
    <source media="(max-width: 540px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/handoff-narrow.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/handoff.svg" width="100%" alt="Animation: a laptop closes, and the session moves to a server. Then the laptop opens, and you switch the session back.">
  </picture>
</p>

1. **Work on your laptop.** Use your coding agent in your workspace as you do today.
2. **Close your laptop.** The session continues on your server. Follow it on your phone: read the chat, answer the
   agent's questions and send prompts.
3. **Come back.** Open your laptop. The session stays on the server. To bring it back, choose **Switch to laptop**.
   You can switch right away, or when the agent finishes its reply.

Read more: [How it works](docs/guide/how-it-works.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-3-first-quarter.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;What syncs

- **Both ways, between your machines:** your project files, your project `CLAUDE.md` files and the agent's
  context (the conversation, memory, plans and tasks).
- **From your computers to your servers:** your Claude Code setup, such as your global `CLAUDE.md`, settings
  without secrets, skills, plugins and MCP configuration.
- **Not synced:** your logins, because each machine signs in on its own. Your `.env` files and keys stay on each
  machine too, unless you allow a file to sync.

Read more: [What syncs](docs/guide/what-syncs.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-4-waxing-gibbous.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Your machines

Lunafold never creates, resizes or deletes a server.

- **Pick the machine for each session.** <kbd>beta</kbd>
- **Pause, stop or start each server.** <kbd>beta</kbd> Start is one button. One of your machines that is on starts
  the server. When all your machines are off, your phone can still start it. It uses a key from your provider that
  can only start and stop servers. Not every provider offers such a key.
- **Stop when idle.** <kbd>beta</kbd> Lunafold can stop a server when nothing has run on it for a time you choose.
  This is off until you turn it on.

Read more: [Manage your servers (beta)](docs/guide/manage-servers.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-5-full.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Questions

<details><summary><b>How is this different from SSH or tmux?</b></summary>

SSH and tmux keep your work on one machine. Lunafold moves the session to another machine. Then the machine you
started on can sleep or be off.

</details>

<details><summary><b>What happens to my git repo and uncommitted work?</b></summary>

They move as they are, untracked files too. You don't need to commit or push first. For now, commit on one machine
at a time. If two machines commit on one branch at once, one commit can drop off the branch.

</details>

<details><summary><b>Where does my code go?</b></summary>

Only into your own Cloudflare account and onto your own machines. There is no Lunafold server and no Lunafold
account.

</details>

<details><summary><b>What does it cost?</b></summary>

Lunafold is free. You pay your server's provider as usual. For now, Claude Code on a server needs an Anthropic API
key, so you also pay Anthropic for it. Cloudflare's free plan has daily limits. If you reach one, sync stops until
midnight UTC.

</details>

More answers: [Questions](docs/guide/faq.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-8-waning-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Docs and license

The guide is in [docs/guide](docs/guide/README.md) and on the website at <https://lunafold-snowy.vercel.app/docs>. A
coding agent that helps you use Lunafold can read <https://lunafold-snowy.vercel.app/llms.txt>. To work on Lunafold
itself, start with [AGENTS.md](AGENTS.md). Lunafold is open source under [Apache 2.0](LICENSE).
