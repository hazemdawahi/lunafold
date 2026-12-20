# Computers

> **Status.** Early version: one Mac. Beta: a second computer with `npx lunafold join`, and Linux PCs and Windows PCs through WSL2 as computers you work at. Everything marked (beta) on this page is planned and does not work today.

This page answers how you get the same folder on another computer and work there: a Mac, a Linux PC, or a Windows PC
through WSL2.

A computer is a machine you work at. A workspace is a linked folder with its conversation and context. On every
computer the workspace is a normal folder that stays in sync both ways, like a synced drive. Your `CLAUDE.md` files
and Claude's context are synced too, so Claude on the second computer picks the conversation up where it was last
saved. A server is a Linux machine with Docker that you connected ([machines](https://lunafold-snowy.vercel.app/docs/machines.md)).

## Which computers

| Computer | As your first computer (setup) | As another computer (`npx lunafold join`) |
| --- | --- | --- |
| Mac with macOS 13 or later, Apple silicon or Intel | Early version | Beta |
| Linux PC, x86 or ARM | Beta | Beta |
| Windows PC through WSL2 | Beta | Beta |
| Windows PC without WSL2 | After the beta | After the beta |

The early version needs Node.js 22.19 or later and Claude Code 2.1.327 or later on the computer. Today, setup
refuses a computer that is not a Mac, and the early version has no command that pairs a second computer. Setup runs
from a build from source ([setup](https://lunafold-snowy.vercel.app/docs/setup.md)): the package on npm only holds the name until the beta.

## Pair another computer (beta)

1. On the new computer, run this command:

   ```sh
   # beta: pairs this computer with your install
   npx lunafold join
   ```

2. Approve the new computer on your phone, in Lunafold's web app, where you are signed in with your passkey.
3. Choose a workspace. `npx lunafold join` lists your workspaces. Download one into a new folder, or link a folder
   that is already on this computer to one.

From then on the folder syncs both ways. You can work in the folder with or without Claude, and what you change
shows up on your other computers.

Nothing on this page is tested with two computers yet, and one known gap must be closed first: two computers that are
connected at the same time write Claude's setup over each other ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)).

Each computer gets its own token, and a pairing code works once. To see or remove a computer:

| You want to | How | Works |
| --- | --- | --- |
| List your machines | `lunafold devices` | Early version |
| Remove a machine's access | `lunafold devices revoke <deviceId>`, then approve the request in the web app | Early version |
| List, rename or revoke a machine in the web app | The list of devices in the web app | Early version |

## What stays the same and what differs

| Topic | Rule |
| --- | --- |
| Folder path and user name | Each computer keeps its own. The folder can be `/Users/you/app` on a Mac and `/home/you/app` on a Linux PC. Lunafold rewrites the paths in the conversation for each machine. The early version does this between your Mac and your server. Between two computers it is part of the beta. |
| Logins | Each computer keeps its own. Logins, keys and `.env` files are never synced, so you sign in to Claude Code on each computer. |
| Where a session runs | In one place at a time: the hub takes a session's conversation from one machine only. In the beta you switch a session between your computers and your servers, from the web app or the terminal. |
| File names | Do not keep two names in one folder that differ only by upper and lower case, such as `Notes.md` and `notes.md`. A Mac's disk usually cannot hold both. By default Lunafold then keeps both files: it renames the second one as a conflict copy. |

Two things are still being designed for the beta: which computer runs a session that you start from your phone, and
what Auto mode does when two computers are awake ([modes](https://lunafold-snowy.vercel.app/docs/modes.md)).

## Linux (beta)

On a Linux PC, Lunafold learns about sleep and wake from the system's power service, runs as a user service that
starts at login, and keeps the computer's token in the system's secret store, with a safe fallback where the system
has none. Lunafold for Linux is built for x86 and ARM.

## Windows through WSL2 (beta)

On a Windows PC, Lunafold is the Linux build and runs inside WSL2.

- Keep your project inside the WSL file system, not on a Windows drive under `/mnt/c`. File watching is slow there.
- Windows gives WSL no warning before the PC sleeps. Lunafold treats a sleeping PC like a computer that went away:
  your server takes over the session after a short wait.

## Next

- [Machines](https://lunafold-snowy.vercel.app/docs/machines.md): connect a server, so a session continues while every computer sleeps.
- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): what reaches your other computers and what never does.
