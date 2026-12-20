# Install (beta)

> **Status.** Planned for the beta, early 2027. Today: build [the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) from source, on
> a Mac.

One command installs Lunafold on your first computer and links the folder that holds your projects, such as
`~/dev`. That folder is your workspace.

Setup also creates your hub: the part of Lunafold that runs in your own Cloudflare account. Every machine you add
connects to it. From then on, Lunafold syncs your workspace to your other machines, with your `CLAUDE.md` files and
Claude's context.

## What you need

- A computer: a Mac, a Linux PC, or a Windows PC through WSL2.
- Node.js and your coding agent, such as Claude Code, on that computer.
- A Cloudflare account with R2 turned on. R2 is Cloudflare's file storage, and it keeps your files. Cloudflare may
  ask for a payment method when you turn it on.
- Your phone. You sign in to Lunafold with a passkey: your face, your fingerprint or your screen lock.
- To keep working while your computer sleeps: a server. A server is any Linux machine with Docker. You can add one
  later.
- For Claude on that server: an Anthropic API key. Signing in there with a Claude subscription is being checked
  against Anthropic's terms.

## Install

1. Go to the folder that holds your projects, and run setup:

   ```sh
   # beta: install, and link ~/dev
   cd ~/dev && npx lunafold init
   ```

2. Answer setup's questions. Have these answers ready:
   - **Your agent:** the agent you use, such as Claude Code. Setup then opens that agent's own sign-in.
   - **The folder:** Enter keeps the folder you are in.
   - **Cloudflare:** your browser opens, and you sign in.
   - **Your server:** its SSH address, `user@host`, or Enter to add a server later.
   - **Claude on your server:** your Anthropic API key.

   Setup checks everything before it creates anything. When your server has no Docker, setup offers to install it
   on Debian and Ubuntu.

3. Scan the QR code that setup shows with your phone, and make your passkey. Setup then asks whether that passkey
   is yours.
4. Follow your phone. The web app walks you through your first handoff: one move to your server, and back.

## What setup creates

| Where | What setup creates |
| --- | --- |
| Your Cloudflare account | Your hub, at an address such as `lunafold-abc123.you.workers.dev`, and the storage for your files and their history |
| This computer | The `lunafold` command, Lunafold's hooks in Claude Code's settings, and a background program that syncs your workspace |
| Your server, if you gave one | One Docker container |
| Your phone | Nothing to install. You open the web app at your hub's address. |

The background program starts when you log in. Setup also adds one marked line to your shell profile, so that your
shell finds `lunafold`.

## Add more later

- [Connect a server](https://lunafold-snowy.vercel.app/docs/machines.md), so that Claude keeps working while your computer sleeps.
- [Add another computer](https://lunafold-snowy.vercel.app/docs/computers.md): a Mac, a Linux PC or a Windows PC through WSL2.
- [Link more folders](https://lunafold-snowy.vercel.app/docs/projects.md): one folder can hold many projects.

## Run setup again

Running setup again is safe: it continues where the last run stopped. To update, run setup again: a newer version
updates the `lunafold` command, your hub and your server.

```sh
# beta: run setup again, or update
npx lunafold init
# beta: after you lost every passkey
npx lunafold init --recover
```

With `--recover`, every earlier sign-in stops working: your machines, browsers and file apps must sign in again.
Your files stay. To remove Lunafold, see [Remove Lunafold](https://lunafold-snowy.vercel.app/docs/remove.md).

## Today

Today `npx lunafold` prints a short notice and changes nothing: the package on npm only holds the name until the
beta. The early version runs on a Mac, and you build it from source. [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) has
every step, from the build to your first handoff.

## Next

- [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md): run Lunafold on your Mac today.
- [Continue on another machine](https://lunafold-snowy.vercel.app/docs/handoff.md): what a handoff does, step by step.
