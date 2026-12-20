# Lunafold docs

> **Status.** Early version (works today): one Mac, one server and the web app on your phone, built from source (0.1.3). Beta (planned for early 2027): install with one command, more computers, several servers. Every page marks which is which.

This page is the map of the Lunafold docs: which page answers which question, how a page marks what works today, and
what each name means.

Lunafold keeps your Claude Code folder, conversation and context in sync across your laptop, your desktop, your
servers and your phone. Your `CLAUDE.md` files and Claude's context are synced too. Close the laptop lid and Claude
keeps working on a server you chose. Open the laptop and switch the session back.

## Find your page

| You want to | Read |
| --- | --- |
| Install Lunafold and link your first folder | [Setup](https://lunafold-snowy.vercel.app/docs/setup.md) |
| Connect a server. In the beta: several servers, and a machine with a GPU | [Machines](https://lunafold-snowy.vercel.app/docs/machines.md) |
| Work in the same folder on another computer (beta) | [Computers](https://lunafold-snowy.vercel.app/docs/computers.md) |
| Look up a command | [Commands](https://lunafold-snowy.vercel.app/docs/cli.md) |
| Understand the parts and what happens when a session moves between machines | [How it works](https://lunafold-snowy.vercel.app/docs/how-it-works.md) |
| Know which files sync, in which direction, and which never leave a machine | [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md) |
| Choose which machine runs your sessions (Auto, Laptop or Cloud) and switch a session back | [Modes](https://lunafold-snowy.vercel.app/docs/modes.md) |
| Follow and steer a session, and open your files, from your phone | [Access](https://lunafold-snowy.vercel.app/docs/access.md) |
| Know what is proven when two sides change a file, the network drops or a machine is offline, and which gaps are known | [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md) |
| Know who can reach your code and where each secret is kept | [Security](https://lunafold-snowy.vercel.app/docs/security.md) |
| Know who bills you for what, and which limits stop a surprise bill | [Costs and limits](https://lunafold-snowy.vercel.app/docs/hosting.md) |
| Build and test Lunafold from source | [Development](https://lunafold-snowy.vercel.app/docs/development.md) |
| Find what to run when something does not work | [Troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md) |
| Get short answers before you try Lunafold | [FAQ](https://lunafold-snowy.vercel.app/docs/faq.md) |
| Start here if you are a coding agent | [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md) |

## How a page marks status

Right under its title, each page has one status line. It says what on that page works in the early version and what
is planned for the beta. In the text, a planned thing carries the mark "(beta)" or the words "in the beta".

| Mark | Meaning |
| --- | --- |
| Early version | It is in the code on `main` today, the code of tag v0.1.3. It runs on a Mac, and you build it from source: the package on npm only holds the name until the beta. A build from source does not carry the number: `lunafold version` prints `0.0.0-dev` and setup prints `0.1.0`. |
| (beta), in the beta | It is planned for the public beta of early 2027. It is not built yet or not released yet. Do not rely on it today. |
| After the beta | It is planned for a release after the beta's launch. |

Every command, flag, number and limit on a page comes from the code, from the contracts in the repository's
`contracts/` folder, or from the plan in `docs/LAUNCH.md`. The code is the last word on what exists today.

## Names

Every page uses these names in the same way.

| Name | Meaning | Word in the code and in command output |
| --- | --- | --- |
| computer | A machine you work at: a Mac in the early version. In the beta also a Linux PC, or a Windows PC through WSL2. | laptop |
| server | A Linux machine with Docker that you connected. | cloud machine, own machine |
| machine | A computer or a server. | device |
| hub | The part that runs in your own Cloudflare account. Every machine connects to the hub. | router |
| workspace | A linked folder with its conversation and context. | space |
| session | One conversation with the agent, Claude Code. | session |
| handoff | A session moving to another machine. | handoff |
| web app | The page your hub serves. You open it on your phone and sign in with a passkey. | web page |

## How commands are written

- A fenced block holds complete commands. A comment line above a command, starting with `#`, says what the command
  does. The comment says "beta" when the command is planned and does not work yet, and "early version, from a
  checkout" when the command runs only in a build from source.
- `npx lunafold ...` is the beta's way to run setup. Until then the package on npm only holds the name: the command
  prints a short notice and changes nothing.
- A word in angle brackets, such as `<name>`, is a placeholder. Replace it with your own value.
- Square brackets, such as `[--json]`, mark a part you may leave out.
- `user@host` is the SSH address of your server, for example the user `root` at the server's IP address.

## Next

- [Setup](https://lunafold-snowy.vercel.app/docs/setup.md): install Lunafold on your first computer.
- [How it works](https://lunafold-snowy.vercel.app/docs/how-it-works.md): the parts and how a session moves.
