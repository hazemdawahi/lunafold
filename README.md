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

Lunafold keeps your Claude Code folder, conversation and context in sync across your laptop, your desktop, your
servers and your phone. Close the lid and Claude keeps working on the machine you choose. Open the laptop again,
or sit down at another computer, and your work is there.

> [!IMPORTANT]
> Lunafold is being built in the open for a public beta planned for early 2027. The code on `main` is an early
> version for Macs (0.1.3). On npm, `lunafold` only holds the name for now. Parts marked <kbd>beta</kbd> are
> planned for that beta and are not in the early version.

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: close the lid and your server takes over; open it and switch the session back.</sub></p>
-->

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-1-new.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Quick start

Your Lunafold is yours alone: a hub in your own Cloudflare account. Every computer and server you add joins it,
and your phone approves each one. There is no account to make. These are the commands of the public beta; until
then `npx lunafold` prints a short notice and changes nothing.

1. **Your first computer.** Creates your Lunafold, links the folder that holds your projects, such as `~/dev`, as
   your workspace, and ends with a code you scan with your phone to make your passkey.

   ```sh
   npx lunafold init
   ```

2. **Another computer:** a Mac, a Linux PC, or a Windows PC through WSL2. Your phone shows this command with your
   Lunafold's address, under Settings, "Add a computer". Type the code it prints on your phone, and your folder
   downloads and stays in sync both ways.

   ```sh
   npx lunafold join lunafold-abc123.you.workers.dev
   ```

3. **A server:** any Linux machine with Docker, with or without a GPU, from any of your computers. It checks the
   server over SSH, installs Lunafold there, asks your OK on your phone, and gives the server its own Claude
   sign-in over SSH. A server you can't reach over SSH gets one line from your phone to paste on it.

   ```sh
   lunafold add user@your-server
   ```

4. **See it all.** On your phone or laptop, the web app shows each linked folder, the projects in it and their
   sessions with the machine each one runs on, and your machines with their state: online, sleeping or paused.
   In a terminal, `lunafold machines` lists your machines.

Setup checks everything before it creates anything, then walks you through your first handoff.

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-2-waxing-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;How it works

<p align="center">
  <picture>
    <source media="(max-width: 540px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/handoff-narrow.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/handoff.svg" width="100%" alt="Animation: you work on your laptop and close the lid. The session moves to your server, and Claude keeps working there. You open the lid and switch the session back.">
  </picture>
</p>

1. <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-1-new.svg" width="20" height="20" align="absmiddle" alt="New moon"></picture> **Start on your laptop.** Link a folder and use Claude Code as you do today.
2. <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-2-waxing-crescent.svg" width="20" height="20" align="absmiddle" alt="Waxing crescent"></picture> **Continue on another computer.** <kbd>beta</kbd> Add a Mac, a Linux PC or a Windows PC and download the folder there.
   It is a normal folder that stays in sync both ways, like a synced drive.
3. <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-3-first-quarter.svg" width="20" height="20" align="absmiddle" alt="First quarter"></picture> **Pick a server for the heavy work.** Close the lid and Claude keeps working there. In the beta you keep
   several machines connected, choose one per task, and pause, stop or start one. The first time a project
   runs on a server, Claude makes it ready to work: it installs what the project needs, starts its database, and
   puts in the secrets you picked for that server. It writes the steps into the project, so the next server is
   ready with one tap.
4. <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-4-waxing-gibbous.svg" width="20" height="20" align="absmiddle" alt="Waxing gibbous"></picture> **Check in from your phone.** A passkey-protected web app, served from your own Cloudflare account, shows each
   session's chat and lets you answer Claude's questions, send prompts and read your files.
5. <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-5-full.svg" width="20" height="20" align="absmiddle" alt="Full moon"></picture> **Come back to your work.** Switch the session back to any computer. If two sides changed the same file, both
   versions are kept, and earlier versions of a synced file are kept for 30 days.

When you open your laptop, a session on a server stays there, in case Claude is still working, until you choose
**Switch to laptop**: right away, or once Claude finishes its reply. In a terminal, start Claude with
`lunafold claude`, so that a handoff can interrupt a running reply cleanly.

### One folder, many projects <kbd>beta</kbd>

You set up each computer once. Link the folder that holds your projects, such as `~/dev`, or a single repository,
and link more folders later if you like. Lunafold finds the projects in it by itself: every git repository, and
every folder where a session ran. Nothing is set up per project.

A session works on the folder you start it in, as Claude Code does. On your phone, **New session** asks which
project, and a project's page has **New session here**. Several sessions can work on one project at the same time,
even on different machines. One session at a time works in the project's folder itself. Every other session on
that project gets its own copy, on its own git branch, so no session changes files under another. When one is
done, you review its changes and the results of its checks, then merge it into the project.

Your computers keep the whole folder. A server gets only the projects you use there, with the `CLAUDE.md` files
above them, and Claude makes each project ready once per server.

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-3-first-quarter.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;What syncs

More than your source code. Your `CLAUDE.md` files and Claude's context are synced too, so Claude picks the
conversation up where it was last saved.

| Direction | What |
| --- | --- |
| **Both ways** | Project files (uncommitted and untracked ones too), project `CLAUDE.md` files, the conversation, memory, plans and tasks |
| **From your computers to your servers** | Your global `CLAUDE.md`, settings with secrets removed, skills, slash commands, agents, plugins, MCP configuration. In the beta a change on any of your computers also reaches your other computers, merged |
| **Your project's secrets** | `.env` files and keys never sync as plain files. When a project runs on a server, Claude finds the values it needs and you approve them once for that server <kbd>beta</kbd>, or turn on full auto. They go to that server only, sealed so the hub can't read them |
| **Made on each machine** | What can't be copied is made where it runs <kbd>beta</kbd>: Claude installs the dependencies, and a database it starts on a server gets its own password and port, written only into that server's copy of `.env` |
| **Never** | Your logins: Claude, Cloudflare and SSH. Each machine signs in on its own |

Files your `.gitignore` excludes, such as `node_modules`, don't sync; `CLAUDE.md`, `CLAUDE.local.md`, `.claude/` and
`.mcp.json` sync even when it excludes them. In the early version a `.env` file you allow with
`lunafold spaces allow-secret` reaches your other computers only, never a server. What Claude changes in its own
setup files on a server stays on that server, and is replaced when your computer's copy changes.

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-4-waxing-gibbous.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Your machines

Lunafold doesn't rent you a machine and has no server of its own. It connects to the machines you bring.

<table>
  <tr>
    <td align="center" valign="top" width="55"><picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/machine-laptop.svg" width="28" height="28" alt="A laptop"></picture></td>
    <td><b>Your Mac.</b> <kbd>early version</kbd> Setup runs from a build of the source.<br><code>npx lunafold init</code> <kbd>beta</kbd></td>
  </tr>
  <tr>
    <td align="center" valign="top" width="55"><picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/machine-desktop.svg" width="28" height="28" alt="A desktop computer"></picture></td>
    <td><b>More computers:</b> a Mac, a Linux PC, or a Windows PC through WSL2. <kbd>beta</kbd><br><code>npx lunafold join</code>, approved on your phone.</td>
  </tr>
  <tr>
    <td align="center" valign="top" width="55"><picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/machine-server.svg" width="28" height="28" alt="A server"></picture></td>
    <td><b>Any Linux machine with Docker,</b> with or without a GPU, at any provider or at home. <kbd>early version</kbd> One server, connected during setup, without GPU access, tested in Docker only.<br><code>lunafold add user@host</code> or one line pasted on the machine, several servers, GPU access and pause. <kbd>beta</kbd></td>
  </tr>
</table>

A server connects out to your workspace, so you open no ports. To use a GPU <kbd>beta</kbd> it needs an NVIDIA card
with its driver and NVIDIA's Container Toolkit, and Lunafold sets the toolkit up for you or tells you what is
missing.

To see what Claude runs on a server <kbd>beta</kbd>, `lunafold ports` lists the ports its programs listen on, and
`lunafold ports open 3000` makes one reachable at `localhost:3000` on your computer, for you only, through your
workspace.

You can pause, stop and start any server you connected <kbd>beta</kbd>. Pause stops Lunafold's use of it while it
keeps running. Stop powers it off. Start runs your provider's own command on your computer (Lunafold fills it in
when you connect the server, and your provider's tool keeps the sign-in), or wakes a machine at home over your
network. Lunafold tells you whether stopping saves money at your provider: AWS and Google Cloud stop billing the
computer, Hetzner and DigitalOcean bill until you delete the server. Lunafold never creates, resizes or deletes a
server.

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-5-full.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Three ways to work

| Mode | Behavior |
| --- | --- |
| **Auto** (default) | Use your computer while it's awake and your server while it sleeps. A session on the server stays there until you switch it back. |
| **Laptop** | Always run locally. Sessions wait when your computer sleeps. |
| **Cloud** | Always run on your server, even when your computer is awake. |

```sh
lunafold mode auto
lunafold mode laptop
lunafold mode cloud
```

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-6-waning-gibbous.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Questions

<details>
<summary><b>How is this different from SSH or tmux?</b></summary>

Those keep the work on one machine. Lunafold moves the session itself, with its files and context, so the machine
you started on can be off.

</details>

<details>
<summary><b>What happens to my git repo and uncommitted work?</b></summary>

It moves as it is. Lunafold syncs the working folder, so there is nothing to commit or push first. For now, commit
on one machine at a time.

</details>

<details>
<summary><b>Where does my code go?</b></summary>

Into your own Cloudflare account and onto your own machines. There is no Lunafold server and no Lunafold account.

</details>

<details>
<summary><b>Do I need an Anthropic API key?</b></summary>

Yes, for now. Signing in with a Claude subscription on a server is being checked against Anthropic's terms.

</details>

<details>
<summary><b>What does it cost?</b></summary>

Lunafold is free. You pay your own providers: your server for as long as it exists, and Cloudflare. Its free plan
has daily limits, and past them sync stops until midnight UTC; whether a normal day stays inside them is being
measured for the beta. By default, sessions on a server pause for the day after $25 of API spending.

</details>

<details>
<summary><b>Can I use it today?</b></summary>

The early version runs on a Mac with macOS 13 or later, Node.js 22.19+ and Claude Code 2.1.327+, with a Cloudflare
account with R2. The package on npm only holds the name, so there is no one-command install until the beta. To work
on Lunafold itself, clone the repository and run `make test`. It builds and tests every part.

</details>

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-6-waning-gibbous.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Docs

The guide is in [docs/guide](docs/guide), with its map at [docs/guide/README.md](docs/guide/README.md). The same pages
are on the website at <https://lunafold-snowy.vercel.app/docs>, each also as Markdown, with
<https://lunafold-snowy.vercel.app/llms.txt> for coding agents. An agent that works on the code starts with
[AGENTS.md](AGENTS.md).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-8-waning-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;License

[Apache 2.0](LICENSE). Open source and free to run on your own accounts and machines.

<p align="center">
  <picture>
    <source media="(max-width: 540px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/closing-narrow.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/closing.svg" width="100%" alt="Bring your own compute. The moon's eight phases in a row, from new moon to waning crescent.">
  </picture>
</p>
