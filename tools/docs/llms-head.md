# Lunafold

> Lunafold keeps a developer's Claude Code folder, conversation and context in sync across their computers, servers and phone. `CLAUDE.md` files and Claude's context are synced too. So every machine is set up and ready, and the developer continues a session on any of them. In the planned beta, they pick the machine for each session, and nothing moves by itself. In today's early version, the default mode Auto moves a running session to their server while the Mac sleeps, and they switch it back later. Open source, Apache 2.0. Status: an early version for Macs exists today, built from source; the public beta is planned for early 2027, and what the docs mark as planned does not work yet.

Status in full: Lunafold is being built in the open for a public beta planned for early 2027. The code on `main` of `github.com/hazemdawahi/lunafold` is an early version for Macs (0.1.3), built from source. On npm, `lunafold` only holds the name until the beta: `npx lunafold` prints a short notice and sets nothing up.

How to read these docs:

- To help a person use Lunafold, start with [For coding agents](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md): which commands exist, how to check a setup, and what an agent must never do.
- Every docs page is also served as plain Markdown at its address plus `.md`.
- Right under its title, each page has one status line in one of two forms. "Works today" means the page describes the early version. "Planned for the beta" means nothing on the page works yet, except its section "Today".
- On a page that works today, a planned thing is marked in these places: a page title, a heading or a row of the map that ends with "(beta)"; a heading, a table column or the start of a sentence that says "In the beta"; a code block whose first line is a comment `# beta: ...`. Never present a planned thing as working.
- The steps that run the early version today, on a Mac, are on the page "Try the early version".
- The pages use these names: a "computer" is a machine you work at, a "server" is a Linux machine with Docker that you connected, a "machine" is either, the "hub" is the part that runs in your own Cloudflare account, a "workspace" is a linked folder with its conversation and context, a "project" is a git repository or a folder where a session ran, inside a workspace (planned for the beta), a "session" is one conversation with the agent, and a "handoff" is a session moving to another machine.
