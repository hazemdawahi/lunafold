# How it works

> **Status.** Works today in the early version, on one Mac. The beta adds more computers and several servers.

Lunafold keeps one folder, its Claude Code conversation and Claude's context in sync on all your machines, and moves
a running session between them.

## The idea

1. **Start on your computer.** Link a folder, and use Claude Code as you do today.
2. **Close the lid.** The session moves to your server, and Claude keeps working there.
3. **Follow on your phone.** The web app shows the chat. You answer Claude's questions and send prompts.
4. **Switch the session back.** Open the lid and choose **Switch to laptop** in the web app, right away or when
   Claude's reply ends.

In a terminal, start Claude with `lunafold claude`, so that a handoff can interrupt a running reply cleanly.

Lunafold syncs your files and Claude Code's own files: the conversation, memory, plans, tasks, your `CLAUDE.md` files
and your Claude Code setup. So Claude's context is synced too, and Claude continues where it was last saved.

One machine at a time runs a session. When two machines change the same file, Lunafold keeps both versions. Earlier
versions stay 30 days in your hub: the part of Lunafold in your own Cloudflare account.

Auto is the default mode: a session runs on your computer while it is awake, and on your server while it sleeps. When
you close the lid, your computer has up to 20 seconds to upload what changed. Your server then resumes the same
conversation. When you open the lid, the session stays on the server until you switch it back.
[Close the lid and come back](https://lunafold-snowy.vercel.app/docs/handoff.md) shows each step.

## What you need

- A computer. Today that is a Mac, and you build Lunafold from source: see [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).
- A Cloudflare account with R2, Cloudflare's file storage, turned on. Your hub runs there.
- Your phone, to follow and answer Claude.
- For a handoff: a server and an Anthropic API key. Without a server, sessions pause while your computer sleeps.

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

## Names

| Name | What it means |
| --- | --- |
| computer | A machine you work at. Today that is a Mac |
| server | A Linux machine with Docker that you connected |
| machine | A computer or a server |
| hub | The part of Lunafold in your own Cloudflare account. Every machine connects to it |
| workspace | A folder you linked, with its conversation and context |
| project | In the beta: a folder inside a workspace, such as a git repository or a folder where you started a session |
| session | One conversation with Claude Code |
| handoff | A session moving to another machine |
| web app | The page your hub serves. You open it on your phone |
| passkey | How you sign in to the web app: your face, your fingerprint or your screen lock |
| early version | What you can run today: one Mac and, if you want, one server, built from source |
| beta | The public release planned for early 2027 |

## In the beta

- **More computers:** a Mac, a Linux PC or a Windows PC through WSL2. Your folder downloads there and stays in sync
  both ways: [Add another computer (beta)](https://lunafold-snowy.vercel.app/docs/computers.md).
- **Several servers:** you choose one per task, and pause, stop or start each one. Lunafold never creates, resizes or
  deletes a server: [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md).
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
