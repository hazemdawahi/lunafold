# Lunafold

> Lunafold keeps a developer's Claude Code folder, conversation and context in sync across their computers, servers and phone, `CLAUDE.md` files included. Every machine is set up and ready, and a session continues on any of them. Open source, Apache 2.0.

- **The docs describe the public beta, coming in early 2027,** and so do the README and the website. Only [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) describes what runs today. Never present the rest as working: say it's planned, and give today's way.
- **Today.** The early version is the code on `main` of `github.com/hazemdawahi/lunafold` (0.1.3). It runs on one Mac and, if wanted, one server, with setup run from a checkout as `node setup/dist/cli.js`. By default (the mode Auto), a running session moves to the server while the Mac sleeps. In the beta, the person picks the machine for each session, and nothing moves by itself.
- **On npm**, `lunafold` only holds the name until the beta: `npx lunafold` prints a notice and sets nothing up.
- **Start here.** To help a person use Lunafold, read [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md) first: the commands, how to check a setup, and what an agent must never do. Every page is also plain Markdown at its address plus `.md`.
- **Names.** A "computer" is a machine you work at, a "server" is a Linux machine with Docker that you connected, and a "machine" is either. The "hub" runs in the developer's own Cloudflare account. A "workspace" is the linked folder with its conversation and context. A "project" is a git repository, or a folder where a session ran, inside the workspace. A "session" is one conversation with the agent.
