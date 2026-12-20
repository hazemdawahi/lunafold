# FAQ

> **Status.** Early version (0.1.3 for Macs, built from source): one Mac, one server and the web app; an answer without a mark describes it. Beta (planned for early 2027): install with one command, Linux and Windows computers, several servers and GPU access; those answers are marked (beta).

This page answers the questions developers ask before they try Lunafold, each in two or three sentences.

The names on this page: a computer is a machine you work at, a server is a Linux machine with Docker that you
connected, and a machine is either. The hub is the part of Lunafold that runs in your own Cloudflare account.

## The idea

**What is Lunafold?** Lunafold keeps your Claude Code folder, conversation and context in sync across your laptop,
your desktop, your servers and your phone, and moves a running session between them. Close the lid and Claude keeps
working on a server you chose. Open the lid and switch the session back.

**How is Lunafold different from SSH or tmux?** SSH and tmux keep the work on one machine. Lunafold moves the
session itself, with its files and context, so the machine you started on can be off.

**Can I use Lunafold today?** The early version runs on a Mac with macOS 13 or later, Node.js 22.19 or later and
Claude Code 2.1.327 or later, with a Cloudflare account with R2. The package on npm only holds the name, so there is
no one-command install until the beta: you build the early version from source and run setup from that checkout
([setup](https://lunafold-snowy.vercel.app/docs/setup.md)). The public beta is planned for early 2027.

**What do I need for a handoff?** A server: any Linux machine with Docker. You also need an Anthropic API key for
Claude on that server. Without a server, sessions pause while your computer sleeps.

## What moves and what stays

**What syncs?** More than your source code: project files (uncommitted and untracked ones too), project `CLAUDE.md`
files, the conversation, memory, plans and tasks sync both ways. Your global `CLAUDE.md`, settings with secrets
removed, skills, slash commands, agents, plugins and MCP configuration go from your main computer to your other
machines. [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md) has the full list.

**What never syncs?** Logins, ever. Keys and `.env` files never sync as plain files: today an allowed file reaches
your other computers only, and in the beta you pick which values a server gets, sent to it sealed. Files your
`.gitignore` excludes do not sync either, with one exception: `CLAUDE.md`, `CLAUDE.local.md`, `.claude/` and
`.mcp.json` always sync.

**What happens to my git repo and uncommitted work?** The repo moves as it is. Lunafold syncs the working folder,
so there is nothing to commit or push first. For now, commit on one machine at a time.

**What if two machines change the same file?** Both versions are kept, and earlier versions of a synced file are kept
for 30 days. Changes you make while a computer is offline sync when the computer reconnects.
[Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md) says what is proven and lists the known gaps.

**Can two machines run the same session at once?** The hub lets one machine at a time hold a session, and takes the
session's conversation from that machine only. A second Claude can still act for a while in known cases, such as a
plain `claude` in a terminal after its session moved ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)).

**What happens when I open my laptop again?** A session on a server stays on the server, in case Claude is still
working, until you choose **Switch to laptop**. The switch happens right away, or once Claude finishes its reply. In
a terminal, start Claude with `lunafold claude`, so that a handoff can interrupt a running reply cleanly.

**How do I choose where Claude runs?** With a mode: Auto, the default, uses your computer while it is awake and your
server while your computer sleeps. Laptop always runs on your computer, and Cloud always runs on your server.
[Modes](https://lunafold-snowy.vercel.app/docs/modes.md) has the details.

```sh
lunafold mode auto
lunafold mode laptop
lunafold mode cloud
```

## Machines

**Which servers work?** Any Linux machine with Docker, at any provider or at home, on x86 or ARM. A server connects
out to your hub, so you open no ports, and Lunafold never creates, resizes, deletes or switches off a server.
[Machines](https://lunafold-snowy.vercel.app/docs/machines.md) explains how to connect one.

**Can I use a machine with a GPU?** In the beta a machine with a GPU connects like any other machine with Docker
(beta). The machine needs an NVIDIA card with its driver and NVIDIA's Container Toolkit, and Lunafold tells you if
one is missing. The early version has no GPU support.

**Does Lunafold work on Linux or Windows?** A server is always a Linux machine. The computer you work at must be a
Mac in the early version. In the beta the computer can also be a Linux PC, or a Windows PC through WSL2 (beta).

**Can I use several computers or several servers?** In the beta you add a computer with `npx lunafold join`,
approved on your phone, and you keep several servers connected, choose one per task, and pause and resume one
(beta). The early version has one computer and one server: no command adds a second computer.

**Can I check on Claude from my phone?** Yes: a passkey-protected web app, served from your own Cloudflare account,
shows each session's chat as messages arrive and lets you answer Claude's questions, send prompts and read your
files. Text that appears while Claude writes is planned (beta), with a redesign. [Access](https://lunafold-snowy.vercel.app/docs/access.md) has the details.

**Does Lunafold work with other agents, such as Codex?** Not today. Only Claude Code is built. Support for other
agents is being designed, and that design decides whether other agents are in the beta or come after it.

## Cost, privacy and safety

**Where does my code go?** Into your own Cloudflare account and onto your own machines. There is no Lunafold server
and no Lunafold account. [Security](https://lunafold-snowy.vercel.app/docs/security.md) says who can read what.

**Do I need an Anthropic API key?** Yes, for now. The early version's setup also accepts a subscription token, but
signing in with a Claude subscription on a server is being checked against Anthropic's terms.

**What does Lunafold cost?** Lunafold is free, and you pay your own providers: your server for as long as it
exists, and Cloudflare. Its free plan has daily limits, and past them sync stops until midnight UTC. Whether a normal
day stays inside them is being measured for the beta. By default, sessions on a server pause for the day after $25 of
API spending. [Costs and limits](https://lunafold-snowy.vercel.app/docs/hosting.md) has every number.

**Is Cloudflare required?** Yes, in the early version and in the beta. The hub, the part that connects your
machines, runs in your own Cloudflare account. Running the hub on your own server is on the roadmap after launch.

**How do I remove Lunafold?** The command below removes Lunafold from your computer and prints how to delete the
rest: the token in the Keychain, the hub, the bucket and the server's container ([setup](https://lunafold-snowy.vercel.app/docs/setup.md) lists the
lines). Your folder stays. An uninstall that removes the rest too is planned (beta).

```sh
# early version, from a checkout (beta: npx lunafold uninstall)
node setup/dist/cli.js uninstall
```

**Is Lunafold open source?** Yes, under Apache 2.0. To work on Lunafold itself, clone the repository and run
`make test`, which builds and tests every part. [Development](https://lunafold-snowy.vercel.app/docs/development.md) has the details.

## Next

- [Setup](https://lunafold-snowy.vercel.app/docs/setup.md): install Lunafold and make your first handoff.
- [Troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to run when something does not work.
