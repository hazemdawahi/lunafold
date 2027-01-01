<p align="center">
  <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-mark.svg" width="84" alt="">
</p>

<h1 align="center">Lunafold</h1>

<h3 align="center">One folder. Every&nbsp;machine.</h3>

<p align="center">Keep your projects in sync across laptops, desktops and servers. Run&nbsp;work&nbsp;anywhere.</p>

<picture>
  <source media="(max-width: 600px) and (prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/demo-narrow.svg#still">
  <source media="(prefers-reduced-motion: reduce)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/demo.svg#still">
  <source media="(max-width: 600px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/demo-narrow.svg">
  <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/demo.svg" width="100%" alt="A MacBook, a Desktop and a Server with the same folders: demo, website and model. A file saved on the MacBook appears on the other two. Then somebody types: Run the tests on my server and train the model on my desktop. The Server says 42 tests passed, the Desktop trains, and the MacBook closes. When it opens again, the model is in its folder.">
</picture>

## Quick start

You need Node.js 22.19 or later and your own free Cloudflare account. Before you install, read
[Security and storage](#security-and-storage).

On each of your computers, with macOS, Windows or Linux:

```sh
npx lunafold
```

For a Linux server with Docker:

```sh
npx lunafold add user@server
```

[Setup guide](https://lunafold-snowy.vercel.app/docs/setup)

<sub>Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version).</sub>

## Work on any machine

Run the tests on your server, from your project's folder:

```sh
lunafold run server -- npm test
```

Train a model on your desktop GPU. Results sync back automatically. Name a folder that Git ignores, such as `checkpoints/`:

```sh
lunafold run desktop --results checkpoints/ -- python train.py
```

`lunafold machines` lists the names of your machines.

Or ask your AI agent, such as Claude Code or Codex:

> Run the tests on my server and train the model on my desktop.

When Lunafold says you can close your laptop, close it. The job goes on. The remote machine must be running, with your
project's packages installed.

[Run a command](https://lunafold-snowy.vercel.app/docs/jobs) · [Use it from your agent](https://lunafold-snowy.vercel.app/docs/your-agent)

## Security and storage

Your computers sync through your own Cloudflare account. No Lunafold account required.

- **Who can read your files.** Standard files are readable in your Cloudflare account, so turn on two-factor sign-in there.
  Only `.env` values are end-to-end encrypted.
- **Servers.** A server gets your whole folder, except private projects, after you approve it. Add only servers you trust.
- **Storage limits.** You have about 3.5 GB without a payment method. Older versions count too.
- **30-day version history, subject to storage.** Lunafold isn't a backup.
- **What syncs.** Your files, with or without Git. What Git ignores stays on its machine, and so do packages and files
  that hold keys, such as `*.pem`.
- **Device removal.** A removed device gets nothing new, but keeps what it has.

[Security](https://lunafold-snowy.vercel.app/docs/security) · [Storage & limits](https://lunafold-snowy.vercel.app/docs/costs) ·
[What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs)

## Documentation and contributing

[Docs](https://lunafold-snowy.vercel.app/docs) · [For coding agents](https://lunafold-snowy.vercel.app/llms.txt) ·
[Work on Lunafold](AGENTS.md) · [Apache 2.0](LICENSE)

<sub>Lunafold is an independent project. All names belong to their makers.</sub>
