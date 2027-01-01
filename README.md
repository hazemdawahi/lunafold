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
  <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/demo.svg" width="100%" alt="A MacBook, a Desktop and a Server with the same folders: demo, website and model. A file saved on the MacBook appears on the other two. Then somebody asks an AI agent: Run the tests on my server, fix what fails, and train the model on my desktop. The Desktop starts to train. On the Server 2 tests fail, the agent fixes login.tsx on the MacBook, and 42 tests pass. The MacBook closes while the Desktop trains. When it opens again, the model is in its folder.">
</picture>

## Quick start

You need Node.js 22.19 or later and your own free Cloudflare account.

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

### Ask your agent

Tell it what to do, and where:

> Run the tests on my server and fix what fails.

> Train the model on my desktop. Try three learning rates and keep the best one.

> Build the app on my Windows PC and fix what breaks there.

> How far is the training?

Your agent sees all your machines. It starts the work there, reads the output, fixes the code and runs it again. Your files are
already there, and the results come back to your folder. Close your laptop while it trains, and ask again from another one.

It works over MCP with Claude Code, Codex, T3 Code and other agents. For Claude Code, type this once:

```sh
claude mcp add --scope user lunafold -- ~/.lunafold/bin/lunafold mcp
```

[Set up Codex, T3 Code or another agent](https://lunafold-snowy.vercel.app/docs/your-agent)

### Or type it yourself

```sh
lunafold run server -- npm test
```

```sh
lunafold run desktop --results checkpoints/ -- python train.py
```

[All about running commands](https://lunafold-snowy.vercel.app/docs/jobs)

## Security and storage

Your computers sync through your own Cloudflare account. No Lunafold account required.

- Your `.env` values are end-to-end encrypted.
- Nothing joins without your approval.
- A private project stays on one computer.
- Older versions stay for 30 days, while there's room.
- It's free up to about 3.5 GB.

[Security](https://lunafold-snowy.vercel.app/docs/security) · [Storage & limits](https://lunafold-snowy.vercel.app/docs/costs) · [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs)

## Documentation and contributing

[Docs](https://lunafold-snowy.vercel.app/docs) · [For coding agents](https://lunafold-snowy.vercel.app/llms.txt) ·
[Work on Lunafold](AGENTS.md) · [Apache 2.0](LICENSE)

<sub>Lunafold is an independent project. All names belong to their makers.</sub>
