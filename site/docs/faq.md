# Questions

> **Status.** Works today in the early version. The beta adds one-command setup, more computers and several
> servers.

Find quick answers about what Lunafold does, what it costs and what works today, each with a link to more.

## Before you try it

**What is Lunafold?** Lunafold keeps your Claude Code folder, conversation and context in sync across your
computers, your servers and your phone. Every machine is set up and ready, so you continue on any of them. In the
beta, you choose where each session runs, and nothing moves by itself. [How it works](https://lunafold-snowy.vercel.app/docs/how-it-works.md)

**How is this different from SSH or tmux?** Those keep the work on one machine. Lunafold keeps your files and the
agent's context on all your machines, so you continue on the one you pick, and the machine you started on can be off.

**What happens to my git repo and uncommitted work?** It moves as it is. Lunafold syncs the working folder, so
there is nothing to commit or push first. For now, commit on one machine at a time.

**Where does my code go?** Into your own Cloudflare account and onto your own machines. There is no Lunafold server
and no Lunafold account. [Security](https://lunafold-snowy.vercel.app/docs/security.md)

**Do I need an Anthropic API key?** Yes, for now, for Claude on your server. Signing in there with a Claude
subscription is being checked against Anthropic's terms, so choose the API key when setup asks.

**What does it cost?** Lunafold is free. You pay your server's provider, for as long as the server exists,
Cloudflare, and Anthropic for Claude on your server. Cloudflare's free plan has daily limits: past them, sync stops
until midnight UTC. Whether a normal day stays inside them is being measured for the beta. By default, sessions on
a server pause for the day after $25 of API spending. [What it costs](https://lunafold-snowy.vercel.app/docs/hosting.md)

**Can I use it today?** Yes, as the early version, on a Mac with macOS 13 or later. You also need Node.js 22.19 or
later, Claude Code 2.1.327 or later, and a Cloudflare account with R2, Cloudflare's file storage. You build Lunafold
from source until the beta. [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md)

**What do I need for a handoff?** A handoff moves a session to another machine. Today, it needs a server, which is
any Linux machine with Docker, and an Anthropic API key for Claude there. Without a server, sessions pause while
your computer sleeps. In the beta, a session can also move to another of your computers.
[Continue on another machine](https://lunafold-snowy.vercel.app/docs/handoff.md)

## Your work

**What syncs?** Both ways: your files, uncommitted and untracked ones too, your project's `CLAUDE.md` files, and
Claude's context: the conversation, memory, plans and tasks. From your computer to your server: your global
`CLAUDE.md`, settings without secrets, skills, slash commands, agents, plugins and MCP configuration. In the beta, a
change to these on any of your computers also reaches your other computers. [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md)

**What never syncs?** Your logins: Claude, Cloudflare and SSH. `.env` files and keys stay on each machine, unless
you allow one. Files that your `.gitignore` excludes do not sync either, except `CLAUDE.md`, `CLAUDE.local.md`,
`.claude/` and `.mcp.json`. In the beta, Claude finds the secret values a project needs on a server. You approve
them once for that server, or turn on full auto.

**What if two machines change the same file?** Lunafold keeps both versions: the second one becomes a conflict copy
beside the first. Earlier versions are kept for 30 days. [Reliability and known gaps](https://lunafold-snowy.vercel.app/docs/reliability.md)

**What happens when I close the lid?** In the beta, nothing moves by itself: a session on your computer waits, and
goes on when you open the lid. In the beta, to keep your agent working, start the session on a server, or move it
there from your phone with one tap. Today the default mode Auto moves a running session to your server, and
**Switch to laptop** brings it back.
[Continue on another machine](https://lunafold-snowy.vercel.app/docs/handoff.md)

**Can two machines run one session at once?** Your hub, the part of Lunafold in your Cloudflare account, lets one
machine at a time run a session. A Claude Code that you start with `claude` instead of `lunafold claude` can still
act for some seconds after its session moved. So start Claude with `lunafold claude`. In the beta, such a `claude`
also stops when its session moves.

**How do I choose where Claude runs?** In the beta, you pick the machine when you start a session, with the project,
the agent and its model, and there are no modes to learn. Today a mode decides: Auto, the default, uses your computer
while it is awake and your server while it sleeps. Laptop always uses your computer, and Cloud your server.
[Choose where sessions run](https://lunafold-snowy.vercel.app/docs/modes.md)

**Can I work on many projects, with several sessions at once?** Today you link one folder, and every session works
in it, on the same files. In the beta, one linked folder such as `~/dev` holds all your projects. In the beta, each
extra session on a project gets its own copy, on its own git branch.
[Projects and parallel sessions (beta)](https://lunafold-snowy.vercel.app/docs/projects.md)

## Your machines

**Which servers work?** Any Linux machine with Docker, at any provider or at home, on x86 or ARM. A server connects
out to your hub, so you open no ports. Today you connect one server during setup. It is tested only with a test
server in Docker, not yet on a real one. [Connect a server](https://lunafold-snowy.vercel.app/docs/machines.md)

**Can I pause, stop or start a server?** Not today: your server is always on, and Lunafold never starts or stops
it. In the beta, you pause, stop and start any server you connected. Lunafold never creates, resizes or deletes a
server. [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md)

**Can I use a machine with a GPU?** Not today: the early version gives your server no GPU access. In the beta, a
machine with an NVIDIA card and its driver connects like any other server. In the beta, Lunafold also sets up
NVIDIA's Container Toolkit for you, or tells you what is missing.

**Can I open an app that Claude runs on a server?** Not with Lunafold today. In the beta, `lunafold ports` lists
the ports that Claude's programs listen on, and `lunafold ports open 3000` opens one at `localhost:3000` on your
computer.

**Can I use several computers or servers?** Today you use one Mac and one server. In the beta, you add a Mac, a
Linux PC or a Windows PC through WSL2 with `npx lunafold join`. In the beta, you also keep several servers
connected, and choose one for each session. [Add another computer (beta)](https://lunafold-snowy.vercel.app/docs/computers.md)

**Can I check on Claude from my phone?** Yes. A web app in your own Cloudflare account shows each session's chat,
and you sign in with a passkey: your face, your fingerprint or your screen lock. You answer Claude, send prompts and
read your files there. [Follow Claude from your phone](https://lunafold-snowy.vercel.app/docs/access.md)

**Does Lunafold work with other agents?** Today, Lunafold works with Claude Code only. More agents are coming. In the
beta, you pick the agent when you start a session.

## Cloudflare, removal and the code

**Is Cloudflare required?** Yes. Your hub runs in your own Cloudflare account, and it connects your machines. In the
beta, the hub still runs on Cloudflare.

**How do I remove Lunafold?** Run setup's `uninstall` on your computer, from your copy of the repository. It
removes Lunafold there and prints the commands that remove the rest, such as your hub. Your folder stays. In the
beta, one command removes everything. [Remove Lunafold](https://lunafold-snowy.vercel.app/docs/remove.md)

**Is Lunafold open source?** Yes, under Apache 2.0. To work on Lunafold itself, clone the repository and run
`make test`: it builds and tests every part. [Contribute](https://lunafold-snowy.vercel.app/docs/development.md)

## Next

- [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md): run Lunafold on your Mac today.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when something does not work.
