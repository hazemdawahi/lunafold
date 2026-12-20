# Lunafold

> Lunafold keeps a developer's Claude Code folder, conversation and context in sync across their laptop, desktop, servers and phone. `CLAUDE.md` files and Claude's context are synced too. It also moves a running session between machines: close the laptop lid and Claude keeps working on a server the developer chose, then open the laptop and switch the session back. Open source, Apache 2.0. Status: an early version for Macs exists today, built from source; the public beta is planned for early 2027, and what the docs mark "(beta)" does not work yet.

Status in full: Lunafold is being built in the open for a public beta planned for early 2027. The code on `main` of `github.com/hazemdawahi/lunafold` is an early version for Macs (0.1.3), built from source. On npm, `lunafold` only holds the name until the beta: `npx lunafold` prints a short notice and sets nothing up.

How to read these docs:

- To help a person use Lunafold, start with [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): which commands exist, how to check a setup, and what an agent must never do.
- Every docs page is also served as plain Markdown at its address plus `.md`.
- Right under its title, each page has one status line. It says what on that page works in the early version and what is planned for the beta.
- A thing marked "(beta)" or "in the beta" is planned. It does not work in the early version, so never present it as working.
- The pages use these names: a "computer" is a machine you work at, a "server" is a Linux machine with Docker that you connected, a "machine" is either, the "hub" is the part that runs in your own Cloudflare account, a "workspace" is a linked folder with its conversation and context, a "session" is one conversation with the agent, and a "handoff" is a session moving to another machine.
