# How it works

> **Status.** Works today in the early version, on one Mac. The beta adds more computers and servers, and you pick
> one for each session.

Lunafold keeps your linked folder, its sessions and your agent's context the same on all your machines, so you can
continue a session on any of them.

## The idea (beta)

In the beta, you use Lunafold in five steps:

1. **Pick your agent and sign in.** Setup asks which agent you use, then opens that agent's own sign-in. Today that
   is Claude Code, and more agents are coming.
2. **Continue with Cloudflare.** You sign in once, in your browser, and setup creates your hub in your own
   Cloudflare account. The hub connects your machines and serves the web app.
3. **Add your machines.** Your computers: a Mac, a Linux PC or a Windows PC through WSL2. Your servers: any Linux
   machine with Docker, at any provider or at home.
4. **Start a session.** Pick the project, the agent and its model, and the machine, in the web app or in a terminal.
5. **Continue on any machine.** Your files, workflow, plans, skills, `CLAUDE.md` files and the agent's context are
   the same and ready on every machine. You choose where a session runs, and nothing moves by itself.

In the beta, a session on a computer that sleeps waits, and goes on when the computer wakes. To keep your agent
working while your computer sleeps, start the session on a server. [Continue on another machine](https://lunafold-snowy.vercel.app/docs/handoff.md) has the
details.

## The same on every machine

Lunafold syncs your files and Claude Code's own files: the conversation, memory, plans, tasks, your `CLAUDE.md` files
and your Claude Code setup. So Claude's context is synced too, and Claude continues where it was last saved.

One machine at a time runs a session. When two machines change the same file, Lunafold keeps both versions. Earlier
versions stay 30 days in your hub: the part of Lunafold in your own Cloudflare account.

## What you need

- A computer. Today that is a Mac, and you build Lunafold from source: see [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).
- A Cloudflare account with R2, Cloudflare's file storage, turned on. Your hub runs there.
- Your phone, to follow and answer Claude.
- To keep working while your computer sleeps: a server, and an Anthropic API key for Claude there. Without a server,
  sessions pause while your computer sleeps.

## The parts

Lunafold runs no service of its own, and you make no Lunafold account. Every part runs on your machines or in your
own accounts.

| Part | Where it runs | What it does |
| --- | --- | --- |
| Computer | The machine you work at | Runs Claude Code, and a background program that syncs your workspace |
| Hub | Your own Cloudflare account | Keeps every file and its history, decides which machine runs each session, and serves the web app |
| Server | A Linux machine with Docker that you connected | Runs Lunafold in one container, and Claude Code when a session runs there |
| Web app | The browser on your phone | Shows your sessions, sends your prompts and answers, and opens your files |

The hub keeps your files in R2. A server connects out to your hub, so you open no port on it. Each machine keeps its
own Claude sign-in, and that sign-in never passes through the hub. Keys and `.env` files stay on each machine,
unless you allow one to sync.

## Today, in the early version

The early version runs on one Mac, and you build it from source: see [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

- **Your agent** is Claude Code, signed in on your Mac. A server needs an Anthropic API key.
- **Your machines** are your Mac and, if you want, one server, connected during setup.
- **A session** starts in your linked folder, with `lunafold claude` in a terminal or **New session** in the web
  app. With `lunafold claude`, a handoff can interrupt a running reply cleanly.
- **A mode decides where sessions run.** Auto is the default: a session runs on your computer while it is awake, and
  on your server while it sleeps.

When you close the lid in Auto mode, your computer has up to 20 seconds to upload what changed. Your server then
resumes the same conversation. When you open the lid, the session stays on the server until you switch it back.
[Choose where sessions run](https://lunafold-snowy.vercel.app/docs/modes.md) has the three modes.

## Names

| Name | What it means |
| --- | --- |
| computer | A machine you work at. Today that is a Mac |
| server | A Linux machine with Docker that you connected |
| machine | A computer or a server |
| hub | The part of Lunafold in your own Cloudflare account. Every machine connects to it |
| workspace | A folder you linked, with its conversation and context |
| project | In the beta: a folder inside a workspace, such as a git repository or a folder where you started a session |
| session | One conversation with your agent (today, Claude Code) |
| handoff | A session moving to another machine |
| web app | The page your hub serves. You open it on your phone |
| passkey | How you sign in to the web app: your face, your fingerprint or your screen lock |
| early version | What you can run today: one Mac and, if you want, one server, built from source |
| beta | The public release planned for early 2027 |

## In the beta

- **More computers:** a Mac, a Linux PC or a Windows PC through WSL2. Your folder downloads there and stays in sync
  both ways: [Add another computer (beta)](https://lunafold-snowy.vercel.app/docs/computers.md).
- **Several servers:** you choose one for each session, and pause, stop or start each one. Lunafold never creates,
  resizes or deletes a server: [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md).
- **Many projects:** link one folder, such as `~/dev`, and Lunafold finds the projects in it by itself. Several
  sessions can work on one project at once, each extra one in its own copy, on its own git branch:
  [Projects and parallel sessions (beta)](https://lunafold-snowy.vercel.app/docs/projects.md).
- **A project ready on a server:** the first time a project runs on a server, Claude installs what it needs and starts
  its database. It writes the steps into the project, so the next server is ready with one tap.
- **Secrets for a server:** Claude finds the values a project needs, and you approve them once for that server. Or you
  turn on full auto, a mode in which nothing asks. The values go to that server only, sealed so the hub cannot read
  them.

## Next

- [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md): run Lunafold on your Mac today.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what is copied between your machines, and what never is.
