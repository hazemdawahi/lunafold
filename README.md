<p align="center">
  <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-mark.svg" width="84" alt="">
</p>

<h1 align="center">Lunafold</h1>

<h3 align="center">One folder. Every&nbsp;computer. Any&nbsp;agent.</h3>

<p align="center">
  <img src="https://img.shields.io/badge/License-Apache_2.0-6b4bd8" alt="License: Apache 2.0">
  <img src="https://img.shields.io/badge/macOS,_Windows,_Linux-6b4bd8" alt="For macOS, Windows and Linux">
  <img src="https://img.shields.io/badge/Terminal_and_MCP-6b4bd8" alt="From the terminal and through MCP">
</p>

Your projects folder is the same on your laptop, your desktop and your servers. Run a command on any of them, from your
terminal or through your AI agent.

```text
MacBook Air   My PC         gpu-box
~/dev         C:\dev        ~/dev
demo          demo          demo
  login.tsx     login.tsx     login.tsx
search-model  search-model  search-model
shop          shop          shop
api           api           api
blog          blog          blog
```

**Save a file on one machine. It's on the others.** It works without Git and without AI, too.

## See it work

You start two jobs from your laptop, and close it. The output here is shortened:

```console
$ lunafold run gpu-box -- pytest
"pytest" runs on gpu-box since 22:12.

$ lunafold run "My PC" --results checkpoints/ -- python train.py
"python train.py" runs on My PC since 22:14.
You can close this computer.
```

The next morning, the results are in your folder:

```console
$ lunafold jobs
"python train.py" on My PC: ended after 3 h 12 min, done.
checkpoints/ is here: 3 files, 412 MB.
"pytest" on gpu-box: ended after 4 min, done.
```

## Quick start

You need Node.js 22.19 or later and your own free Cloudflare account. On each of your computers:

```sh
npx lunafold
```

For a Linux server, if you have one:

```sh
npx lunafold add user@server
```

A server gets your whole folder, but not your private projects. Lunafold asks you first. [All steps](https://lunafold-snowy.vercel.app/docs/setup).

<sub>Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version).</sub>

## Run a command from your terminal

```sh
# once: packages stay on each machine
lunafold run gpu-box -- npm ci
lunafold run gpu-box -- npm test
```

It uses your files as they are now. You don't push or copy anything first. Packages don't come along, and neither does
what Git ignores.

The job goes on while your laptop is closed. Only the machine that runs it has to stay on. A sleeping computer takes no
command, so set your PC to never sleep while it's plugged in.

For a folder that Git ignores, such as `checkpoints/`, add `--results`, and it comes home.
[Run a command](https://lunafold-snowy.vercel.app/docs/jobs).

## Or through your agent

> Run the tests on my server, and train the model on my desktop.

Your agent does the same through MCP. It works with any agent that can use MCP tools, such as Claude Code or Codex, also
in T3 Code. [Add Lunafold's tools with one line](https://lunafold-snowy.vercel.app/docs/your-agent).

## What comes along, and what stays

| In your folder | On your other machines |
| --- | --- |
| The change you didn't commit | Comes along |
| Your branches, also the ones you didn't push | Comes along |
| Any other ordinary file, with or without Git | Comes along |
| The values in `.env` files | Come encrypted. Change one later? Do it on each of your computers. A server gets them only when you say yes to it |
| What Git ignores, and what each machine makes for itself, such as `node_modules/` | Stays. Install packages once on each machine |
| Files that hold keys, such as `*.pem` | Stay. Lunafold names them |
| A private project | Stays on its one computer |

[What syncs, in full](https://lunafold-snowy.vercel.app/docs/what-syncs).

## What it saves you

| You want to | Today | With Lunafold |
| --- | --- | --- |
| Go on at your other computer | Commit, push, pull | Open the folder. Your uncommitted work is there |
| Use the big graphics card at home | rsync, ssh, tmux, rsync back | One command, or ask your agent |
| Set up a new laptop | Clone every repo, look for the .env files | One command, and a yes on the old one |
| Work on a rented server | Clone again, copy the rest, keep both sides the same | One command for the server |
| Get an older version back | Hope that you committed it | Bring it back, for 30 days |

## Good to know before you start

A small program on each machine sends what you change to your own Cloudflare account, and your other machines take it from
there. There's no Lunafold server and no Lunafold account.

- **Who can read your files.** Whoever gets into your Cloudflare account can read your files and commands, and delete the
  copy there. Protect it with two-factor sign-in.
- **Servers you trust.** A server gets the whole folder, but not your private projects. Add only servers you trust.
- **Keys in ordinary files** go along, such as a token in `.mcp.json`. Your hub and every server can read them. Only `.env`
  values travel encrypted.
- **Private projects** have no second copy, so back them up yourself.
- **30 days to get it back.** A delete reaches all your machines. Deleted files and older versions stay that long, but
  versions go earlier when the room is full. Lunafold is no backup.
- **A machine you remove** gets nothing new, but keeps the files and `.env` values it has. Stolen or hacked?
  [Change those keys](https://lunafold-snowy.vercel.app/docs/remove-a-machine).
- **About 3.5 GB for free.** That's everything together, older versions too, without a card. With a card at Cloudflare, it's
  9 GB, and up to 5 GB a file. [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs).
- **A file that doesn't fit.** Lunafold names it, with what you can do. Some files [stay on purpose](https://lunafold-snowy.vercel.app/docs/what-syncs), and it
  doesn't list all of those.

## How it's tested

At every change, tests cut the network, the power and Lunafold itself in the middle of its work. A test fails when a file
gets lost. They run on test machines, not on a real laptop with its lid closed.

## Links

[Docs](https://lunafold-snowy.vercel.app/docs) · [Security](https://lunafold-snowy.vercel.app/docs/security) · [Questions](https://lunafold-snowy.vercel.app/#questions) ·
[llms.txt for coding agents](https://lunafold-snowy.vercel.app/llms.txt) · [Work on Lunafold](AGENTS.md) ·
[Apache 2.0](LICENSE)

<sub>Lunafold is an independent project. All names belong to their makers.</sub>
