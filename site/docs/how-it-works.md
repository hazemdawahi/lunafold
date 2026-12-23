# How it works

You have one workspace with all your projects, and you pick the agent and the machine that work in it. Change them at
any time: your work stays.

![Lunafold in a browser, with the projects demo and search-model on the left. In the open session, Codex trains the search model on gpu-box.](https://lunafold-snowy.vercel.app/docs/img/how-it-works.webp "One session: Codex trains a model on the server gpu-box.")

The agent is the AI that does the work, such as Claude Code or Codex. A machine is any computer or server you added.

## An example: a search page

1. On your laptop, ask Claude to build a page with a search.
2. Claude reaches its usage limit? [Switch from Claude to Codex](https://lunafold-snowy.vercel.app/docs/agents.md). It has the conversation and your files.
3. The search needs an AI model. Start a second session on your PC, and ask Codex to train it.
4. The model needs 40 GB, and your PC's card has 24. [Pick a bigger machine](https://lunafold-snowy.vercel.app/docs/sessions.md#change-the-machine), such as
   the server gpu-box. The training starts there.
5. Close your laptop. [The server keeps working](https://lunafold-snowy.vercel.app/docs/jobs.md), and you follow it on your phone.
6. Open your laptop. The model is there.

## What's behind it

- **Your workspace** is one folder on your computer, such as `~/dev`, with all your projects in it. Your files,
  uncommitted changes, settings and conversations [come along](https://lunafold-snowy.vercel.app/docs/what-syncs.md) to every machine.
- **Your hub** keeps that folder in sync. It runs in your own Cloudflare account.
- **A session** is one conversation with an agent. It runs on the machine you pick.
- **A job** is what an agent started: tests, a render, a build. It goes on without the agent.
- **A new machine** [gets your projects ready](https://lunafold-snowy.vercel.app/docs/environments.md) by itself.

You work in the browser, on your phone or any computer, or in a terminal. Your phone needs no app.
[One picture](https://lunafold-snowy.vercel.app/docs/architecture.md) shows how it all fits together.

## Next

- [Set up](https://lunafold-snowy.vercel.app/docs/setup.md): one command on your first computer.
- [Examples](https://lunafold-snowy.vercel.app/docs/examples.md): five ways to use more than one machine.
