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

<p align="center"><b>Your coding agent, set up and ready on all your machines.</b><br>
Works with Claude Code today. More agents are coming.</p>

<kbd>beta</kbd> You use Lunafold in five steps:

1. **Pick your agent** and sign in.
2. **Continue with Cloudflare.** Your hub, which connects your machines, runs in your own Cloudflare account.
3. **Add your machines:** your computers and your servers, such as a Mac with Xcode or a server with a GPU.
4. **Start a session:** pick the project, the agent and its model, and the machine.
5. **Continue on any machine.** Your files, workflow, plans, skills, `CLAUDE.md` files and the agent's context are
   the same and ready on every machine. You choose where a session runs, and nothing moves by itself.

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: start a session on the machine you pick, then continue on another one.</sub></p>
-->

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-1-new.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Get started

**Your first computer.** <kbd>beta</kbd> It can be a Mac, a Linux PC or a Windows PC through WSL2. Run setup there:

```sh
npx lunafold init
```

> **Status.** This command is for the public beta, planned for early 2027. Until then, it only prints a notice.
> Parts marked <kbd>beta</kbd> are planned. Today you can [try the early version](docs/guide/early-version.md) on a
> Mac. In the early version, by default, a running session moves to your server when the Mac sleeps.

**Another computer.** <kbd>beta</kbd> Your phone shows this line with your own address. Run it on the new computer:

```sh
npx lunafold join lunafold-abc123.you.workers.dev
```

**A server.** <kbd>beta</kbd> It can be any Linux machine with Docker, at any provider or at home. Add it from any
of your computers:

```sh
lunafold add user@your-server
```

Read more: [Install (beta)](docs/guide/setup.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-2-waxing-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;How it works

1. **Pick your agent and sign in.** <kbd>beta</kbd> Setup asks which agent you use, then opens that agent's own
   sign-in.
2. **Continue with Cloudflare.** Your browser opens for Cloudflare, and setup creates your hub there. It connects
   your machines and serves a web app for your phone, with nothing to install. Setup also links the folder that
   holds your projects, such as `~/dev`. That folder is your workspace.
3. **Add your machines.** <kbd>beta</kbd> Add your computers and servers with the commands above. Your phone
   approves each one.
4. **Start a session.** <kbd>beta</kbd> Start it in the web app or in a terminal, and follow it on your phone: read
   the chat, answer the agent and send prompts.
5. **Continue on any machine.** <kbd>beta</kbd> A session stays on the machine you started it on until you pick
   another. Then it moves when the agent's current step ends, or right away if you choose, with everything synced.
   On a computer that sleeps, a session waits for it to wake. To keep working with the lid closed, start the
   session on a server.

Read more: [How it works](docs/guide/how-it-works.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-3-first-quarter.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;What is the same everywhere

- **Both ways, between your machines:** your project files, uncommitted and untracked ones too, your project
  `CLAUDE.md` files and the agent's context: the conversation, memory, plans and tasks. <kbd>beta</kbd> Every
  session syncs, older ones too.
- **Your workflow:** your global `CLAUDE.md`, settings without secrets, skills, slash commands, agents, plugins and
  MCP configuration. Your servers get it, and <kbd>beta</kbd> a change on one computer reaches the others.
- **Your tools:** each server installs your global npm packages and runs your own setup script, and <kbd>beta</kbd>
  a new computer does too, once you say yes.
- **The project's environment.** <kbd>beta</kbd> The first time a project runs on a server, the agent installs what
  it needs there. The next server is ready with one tap.
- **Not synced:** your logins, because each machine signs in on its own. Your `.env` files and keys stay on each
  machine too, unless you allow a file to sync.

Read more: [What syncs](docs/guide/what-syncs.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-4-waxing-gibbous.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Your machines

- **A computer** keeps the whole workspace as a normal folder, like a synced drive.
- **A server** connects out to your hub, so you open no port on it. <kbd>beta</kbd> It gets only the projects you
  use there, and a machine with an NVIDIA GPU connects like any other.
- **Pause, stop or start each server.** <kbd>beta</kbd> Start is one button: a machine of yours that is on starts
  the server. When all your machines are off, your phone can still start it, with a key from your provider that
  can only start and stop servers. Not every provider offers such a key.
- **Stop when idle.** <kbd>beta</kbd> Lunafold can stop a server when nothing has run on it for a time you choose.
  This is off until you turn it on. Lunafold never creates, resizes or deletes a server.

Read more: [Manage your servers (beta)](docs/guide/manage-servers.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-5-full.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Questions

<details><summary><b>How is this different from SSH or tmux?</b></summary>

SSH and tmux keep your work on one machine. Lunafold keeps it on all your machines, with the agent's context, so
you continue on the one you pick, and the others can sleep or be off.

</details>

<details><summary><b>What happens to my git repo and uncommitted work?</b></summary>

They sync as they are, so you don't need to commit or push first. For now, commit on one machine at a time. If two
machines commit on one branch at once, one commit can drop off the branch.

</details>

<details><summary><b>Where does my code go?</b></summary>

Only into your own Cloudflare account and onto your own machines. There is no Lunafold server and no Lunafold
account.

</details>

<details><summary><b>What does it cost?</b></summary>

Lunafold is free. You pay your server's provider as usual. For now, Claude Code on a server needs an Anthropic API
key, so you also pay Anthropic. Cloudflare's free plan has daily limits: past them, sync stops until midnight UTC.

</details>

More answers: [Questions](docs/guide/faq.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-8-waning-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Docs

The guide is in [docs/guide](docs/guide/README.md) and on the website at <https://lunafold-snowy.vercel.app/docs>. A
coding agent that helps you use Lunafold can read <https://lunafold-snowy.vercel.app/llms.txt>. To work on Lunafold
itself, start with [AGENTS.md](AGENTS.md). Lunafold is open source under [Apache 2.0](LICENSE).
