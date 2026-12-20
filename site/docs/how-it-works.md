# How it works

> **Status.** Early version (0.1.3 for Macs, built from source): one Mac as your computer, the hub in your Cloudflare account, one server and the web app. Beta: more computers (another Mac, a Linux PC, a Windows PC through WSL2) and several servers at once.

This page answers which parts Lunafold has, where each part runs, and what happens when a session moves from one
machine to another.

## The parts

Lunafold has no server and no account of its own. Every part runs on a machine or in an account that is yours.

| Part | Where the part runs | What the part does | Word in the code |
| --- | --- | --- | --- |
| Computer | The machine you work at: a Mac in the early version, also a Linux PC or a Windows PC through WSL2 (beta) | Runs Claude Code and the background program `lunafold daemon`, which syncs your workspace and Claude Code's own files | laptop |
| Hub | Your own Cloudflare account: a Worker (the hub's program), a Durable Object (its database) and an R2 bucket (the file storage) | Stores every file and its history, decides which machine runs each session, relays the live chat and serves the web app | router |
| Server | A Linux machine with Docker that you connected: one in the early version, several (beta) | Runs the program `lunafold runner` in a container, and Claude Code when a session runs on the server | cloud machine, own machine |
| Web app | The browser on your phone or your laptop | Shows your sessions, sends prompts, answers Claude's questions and opens your files | web page |

Four more names appear on every page. A **machine** is a computer or a server. A **workspace** is a folder you
linked, together with its conversation and context (the code calls a workspace a space). A **session** is one
conversation with Claude. A **handoff** is a session moving to another machine.

## What happens while you work

1. **Sync.** `lunafold daemon` notices each change in your workspace and in Claude Code's own files, and uploads the
   changed parts to the hub. Claude Code's own files are the conversation, memory, plans, tasks, your `CLAUDE.md`
   files and your Claude Code setup, so Claude's context is synced too. The hub records each change as a new version
   and tells your other machines, which download the change. [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md) has the full list.
2. **One place at a time.** For each session, the hub lets one machine at a time hold the session. The code calls
   this permission a lease. The machine renews its lease every 20 seconds, and a lease that is not renewed ends
   after 60 seconds. The hub numbers each lease, takes the session's conversation only from the machine that holds
   it, and refuses an upload that carries an old number. A plain `claude` in a terminal can still act for a while
   after its session moved ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)).
3. **Handoff when your computer sleeps.** Auto is the default mode: a session runs on your computer while your
   computer is awake, and on your server while your computer sleeps. In Auto mode, when you close the lid,
   `lunafold daemon` has up to 20 seconds to upload what changed and to give the session back to the hub. The hub
   gives the session to your server. The server downloads what your computer uploaded and resumes the same
   conversation where it was last saved. A reply that was cut off is continued on the server.
4. **Coming back.** When you open the lid, the session stays on the server, because Claude may still be working
   there. You choose **Switch to laptop** in the web app or in your terminal, right away or when the current reply
   ends. The server then uploads its work and gives the session back, and your computer downloads that work and
   resumes the session.
5. **Live view.** The machine that runs a session sends the chat to the hub, and the hub passes the chat on to the
   web app. Prompts and answers that you type in the web app travel back the same way.
6. **Paths.** A workspace can have a different path on each machine. Lunafold stores the paths inside a conversation
   as placeholders, and each machine fills in its own paths. By default a server uses the same paths as your
   computer, so Claude sees the same paths on both.

[Modes](https://lunafold-snowy.vercel.app/docs/modes.md) explains steps 3 and 4 in detail. [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md) says what happens when a step is
interrupted.

## How Lunafold runs Claude Code

- **In your terminal.** You start Claude Code yourself, with `lunafold claude` or with plain `claude`. Lunafold
  follows the session through Claude Code's hooks. Start Claude with `lunafold claude`, so that a handoff can
  interrupt a running reply cleanly.
- **Everywhere else.** On a server, and on your computer for a session that no terminal has open, Lunafold starts
  Claude Code itself and talks to Claude Code through the
  [Agent Client Protocol](https://github.com/agentclientprotocol/agent-client-protocol) (ACP).

Both ways continue the same Claude Code session, with the same session id and the same transcript. That is why a
session can move between a terminal, `lunafold daemon` and a server.

## What stays on each machine

- **Logins.** Each machine keeps its own Claude sign-in, and Claude's sign-in never passes through the hub. Keys and
  `.env` files never sync as plain files; in the beta you pick which values a server gets
  ([what syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md)).
- **No open ports.** A server connects out to the hub, so you open no port on the server.
- **No storage keys.** Machines and the web app never get credentials for the R2 bucket. Every read and every write
  goes through the hub.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): the files that sync, and the files that never leave a machine.
- [Modes](https://lunafold-snowy.vercel.app/docs/modes.md): where a session runs, and how you switch a session back.
