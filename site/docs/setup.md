# Setup

> **Status.** Early version: setup runs on a Mac, from a build from source, and asks six things. Beta: `npx lunafold init` from npm, four questions, on a Mac, a Linux PC or a Windows PC through WSL2, ending with a guided first handoff.

This page answers how you install Lunafold on your first computer: what you need, what setup asks, what setup
creates, and how you run setup again, recover or remove Lunafold.

Setup links one folder as your first workspace: the folder with its conversation and context. From then on Lunafold
syncs that folder, its conversation, your `CLAUDE.md` files and Claude's context to your other machines. Setup also
creates the hub in your own Cloudflare account. The hub is the part of Lunafold that every machine connects to.

## Run the early version today

The code on `main` is an early version (0.1.3) for testers and contributors. It has no one-command install. You
clone the repository, build the web app, the hub and the setup program, and run setup from that checkout:

```sh
# early version, from a checkout: run the three build commands first
node setup/dist/cli.js init --dev "$PWD"
```

The three build commands are on the [development](https://lunafold-snowy.vercel.app/docs/development.md#run-the-early-version-from-a-checkout) page.
Lunafold's tests run this path against fakes only, never against a real account, so treat it as a contributor's path.

`npx lunafold` sets nothing up yet. The package on npm (version 0.0.1) only holds the name until the public beta: its
command prints a short notice that the beta is planned for early 2027, and changes nothing on your computer.

The early version needs:

- a Mac with macOS 13 or later, Apple silicon or Intel
- Node.js 22.19 or later, Claude Code 2.1.327 or later, and Go 1.27.5 for the build
- a Cloudflare account with R2 enabled (Cloudflare may ask for a payment method when you enable R2)
- optional: a server, which is any Linux machine with Docker ([machines](https://lunafold-snowy.vercel.app/docs/machines.md))

Decide two things before the first run, because the early version's setup refuses to change them later. One install
links one folder (error `folder_change_unsupported`). A server is connected only in the first setup: setup refuses
to add one later, or to switch to no server (error `machine_change_unsupported`).

## Setup in the beta: four questions

In the beta you run one command in the folder you want to link:

```sh
# beta: until then this prints a short notice and changes nothing
npx lunafold init
```

Setup asks four things (beta). Everything else has a default.

| Question | Your answer |
| --- | --- |
| 1. Cloudflare | Sign in. Your browser opens. |
| 2. Your server | Type its SSH address as `user@host`, or press Enter to connect a server later. |
| 3. How Claude signs in on the server | An Anthropic API key or a subscription token. |
| 4. The folder to link | Press Enter for the current folder. |

Before setup creates anything (beta), it checks the server (SSH, Linux, Docker, free disk, HTTPS going out), the
storage in your Cloudflare account and Claude Code's sign-in, and offers to install Docker when Docker is missing.
Setup ends with a code to scan with your phone: the web app then walks you through your first handoff (beta).

The beta needs Node.js, a signed-in Claude Code, a Cloudflare account, your phone, and a server for a handoff.

## What setup creates

Everything is in your own accounts and on your own machines. The table shows what the early version creates.

| Where | What setup creates |
| --- | --- |
| Your Cloudflare account | The hub (a Cloudflare Worker) and a private R2 bucket that holds your files and their history. |
| Your computer | The `lunafold` program in `~/.lunafold/bin`, Claude's ACP adapter in `~/.lunafold/agents` (about 80 MB), a background service that syncs and starts at login, hooks in Claude Code's settings, and this computer's own token in the macOS Keychain. |
| Your shell profile | One marked line that puts `~/.lunafold/bin` on your `PATH`, for zsh and bash. With `--no-modify-path`, setup prints the line and leaves the profile alone. |
| Your server, if you gave one | One Docker container named `lunafold-machine` with one Docker volume ([machines](https://lunafold-snowy.vercel.app/docs/machines.md)). |
| Your phone | Nothing is installed. You create a passkey and open the web app that your hub serves. |

## What the early version asks

| Step | What setup asks |
| --- | --- |
| 1. Folder | The folder to link and a name for the workspace. Setup refuses your home folder and the disk root. It warns about a folder in iCloud Drive, because iCloud can replace files with placeholders, which breaks the sync. |
| 2. Cloudflare | Your Workers plan (Free or Paid), then sign-in in the browser, or a token in `CLOUDFLARE_API_TOKEN`. Then the hub's address: a `workers.dev` address or a custom domain of yours. Setup signs in with wrangler, Cloudflare's own tool, and asks at the end whether to stay signed in: a sign-in that setup made ends unless you answer yes. |
| 3. Server | Your own Linux machine with Docker, a machine that setup creates at Fly.io, or no server. With no server, sessions pause while your computer sleeps. For your own server, setup installs over SSH or prints what to run on the server ([machines](https://lunafold-snowy.vercel.app/docs/machines.md)). |
| 4. Claude's sign-in on the server | An Anthropic API key, or a token from `claude setup-token`. |
| 5. Passkey | Setup prints a link and a QR code. Scan the QR code with your phone and create a passkey. The link works once, for 10 minutes. Setup then shows the new passkey and asks "Is this you?". |
| 6. App password (optional) | A password for a file app that uses WebDAV ([access](https://lunafold-snowy.vercel.app/docs/access.md)). |

Do not press Enter at steps 3 and 4. Their defaults are still the Fly.io machine, a path that is being switched off,
and the subscription token. Pass `--machine own` or `--machine none`, and choose the API key: signing in with a
Claude subscription on a server is being checked against Anthropic's terms. Every option of setup is on the
[commands](https://lunafold-snowy.vercel.app/docs/cli.md#setup) page.

## Run setup again, recover, remove

In the early version these commands run from your checkout. In the beta, `npx lunafold` takes the place of
`node setup/dist/cli.js`, and `--dev "$PWD"` goes away.

| Command (early version, from a checkout) | What it does |
| --- | --- |
| `node setup/dist/cli.js init --dev "$PWD"` | Running setup again is safe. Setup continues where the last run stopped: each finished step is recorded in `~/.lunafold/setup-state.json` and is not repeated. Running a newer released version of setup is also the update: setup installs that version's `lunafold` program, deploys its hub, and updates the server's image (beta, from npm). |
| `node setup/dist/cli.js init --dev "$PWD" --recover` | Takes your install back after you lost every passkey or suspect a takeover. Every earlier token, web session and app password stops working. |
| `node setup/dist/cli.js uninstall` | Removes Lunafold from this computer: the background service, the hooks, the program, Claude's ACP adapter and the `PATH` line. Your folder and the copy in your Cloudflare account stay. With `--purge`, uninstall also removes the rest of `~/.lunafold`: your settings, the background service's state and its logs. |

Uninstall leaves the things below and prints the lines that remove them, with your own names filled in. In the
beta, uninstall removes them itself and warns first when changes have not synced (beta).

```sh
# this computer's token in the macOS Keychain
security delete-generic-password -s lunafold -a device-token
# the hub, with your synced files and their history. Then empty and delete
# the bucket, named lunafold-<id>, in the Cloudflare dashboard under R2
npx wrangler delete --name <worker name>
# on the server: the container, then its data and its settings
docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down
docker volume rm lunafold-data
rm ~/.lunafold/machine.env ~/.lunafold/compose.yaml
```

## Next

- [Machines](https://lunafold-snowy.vercel.app/docs/machines.md): connect a server.
- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): every command of setup and of the `lunafold` program.
