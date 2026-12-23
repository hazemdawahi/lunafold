# Architecture

See in one picture how your computers, servers, phone and agents talk to each other.

![Your phone, your computers and your servers each connect to your hub, in your own Cloudflare account. Your agents run on your computers and servers, and talk to their makers from there.](https://lunafold-snowy.vercel.app/docs/img/architecture.svg)

- **Your hub** is a small program in your own Cloudflare account. It keeps your files with their history, knows which
  machine runs each session, and serves the web app. No agent runs there.
- **Your computers** run Lunafold in the background. Each one keeps your whole workspace, and agents work right in it.
- **Your servers** run the same program in one Docker container, with only the projects you use there.
- **Your phone** opens the web app. What you type goes to your hub, then to the machine that runs the session.
- **Your agents** talk to their makers from the machine they run on, as Claude Code does with Anthropic. That never goes
  through your hub.

Every machine calls your hub, over an encrypted connection. So a server opens no port, and your machines don't have to
reach each other.

## When you change the machine

1. The first machine finishes the agent's current step and sends its last changes to your hub.
2. Your hub gives the session to the next machine. Only one machine has it at a time.
3. That machine fetches what it doesn't have yet, and the agent goes on there.

[Jobs](https://lunafold-snowy.vercel.app/docs/jobs.md) stay where they run.

## When you change the agent

The machine starts the next agent in the same folder, and gives it the conversation. Your files don't move at all.

## Details

The exact rules are in the repository: [who runs what](https://github.com/hazemdawahi/lunafold/blob/main/contracts/architecture.md),
[how files sync](https://github.com/hazemdawahi/lunafold/blob/main/contracts/state.md) and [how a session moves](https://github.com/hazemdawahi/lunafold/blob/main/contracts/handoff.md).

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): how each part signs in, and who can read your files.
- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): what happens when one of the parts is gone.
