# Lunafold: plan

The owner's plan, verbatim. This file is the source of truth for scope.

Updated 2026-12-16 by the owner: "Live view" renamed to "Access everywhere"; added a WebDAV endpoint with per-device
app passwords, in-browser editing, open in app, setup step 7, and new safety, chaos-test and later items.

**Tagline:** Your files work while you sleep.

**Logo:** purple folder with a golden crescent moon and a small star, next to the "Lunafold" wordmark.

**License:** Apache 2.0, open source and free to self-host; an optional paid hosted version later.

## What it does

- Your folder and your agents' full state sync live to your own cloud.
- Laptop closes: your Claude Code session continues on your cloud machine, exactly where it was.
- Laptop opens: the session comes back. Nothing lost.
- Live view on your phone: watch, chat, approve, browse files, upload and download.
- Works on code and everyday files (Excel, PDF).
- Open and edit your folder from any app on any device.

## Three modes, switchable anytime

- Auto (default): laptop when on, cloud machine when off.
- Laptop: always the laptop; pauses instead of using the cloud.
- Cloud machine: always the cloud; resizable for heavy work.

## What syncs

- Project folder, including uncommitted work.
- CLAUDE.md files and memory.
- Session history, including compaction summaries.
- Settings, skills, plugins, slash commands, MCP config, to-dos and plans.
- Paths rewritten per machine; your tool setup copied to the cloud machine.
- Never synced: logins and secrets (each machine keeps its own, encrypted).

## Access everywhere

- A web page on your own Cloudflare account; add it to your phone's home screen.
- Passkey sign-in (Face ID or fingerprint), just you, no sign-up with us.
- Full chat history, then live streaming.
- Type to the agent, approve or deny actions.
- Session list: open or resume any past session.
- Files tab: browse, view (text, code, PDF, images, Excel as tables), upload, download files or a zip.
- Agent states, mode switch, cloud machine controls.
- WebDAV endpoint: connect from any WebDAV file app on your phone and open or save with any app.
- In-browser editing: text and code files in the Files tab.
- Open in app: open Office files and PDFs in the phone's own app and save them back.

Note: the iPhone Files app connects only to SMB servers, not WebDAV, and Android also needs a third-party app. So
WebDAV works on phones through an app like Documents or Solid Explorer. A truly native experience means a small native
app later.

## Agents

- Launch: Claude Code.
- Next: Codex, then Gemini CLI and OpenCode.
- Live chat through ACP; a small adapter per agent for history and resume.
- Sign-in: Claude Code via `claude setup-token` or an API key; others via their own sign-in or key. Stored as encrypted secrets, with a status check to avoid surprise bills.

## Hosting (user chooses)

- Cloud machine (v1): Fly.io (default, sleeps when idle) or your own Linux machine with Docker.
- Later: Cloudflare Containers, Daytona, E2B, Modal, Hetzner, AWS.
- Storage: Cloudflare R2 by default, or any S3-compatible service.

## Setup (about 5 minutes)

1. `npx lunafold init` and pick your folder.
2. Sign in to Cloudflare (router, storage, live view).
3. Choose the cloud machine: sign in to Fly.io or point to your own machine.
4. Connect your agents (tokens saved securely).
5. Set your passkey.
6. Scan the QR code on your phone and add it to the home screen.
7. Optional: create an app password and connect your phone's file app.

## Stack

- Laptop app: Go; sync, state capture, ACP adapters, tray.
- Router: Cloudflare Worker; mode routing, stream relay, live view, auth; WebDAV endpoint, with app passwords per
  device (WebDAV clients can't use passkeys).
- Storage: R2 with versioning.
- Cloud machine: Docker image with agents, ACP adapters, Python, Excel and PDF tools.

## Safety

Conflict copies, version history, per-file locks, a mass-delete guard, single-runner session locks, encrypted tokens, passkey-only access.
Per-device app passwords you can revoke, and WebDAV writes that go through the same locks and version history.

## Build: 2 hours, 3 agents

- 0:00–0:15: You write the contracts (stream messages, state layout, modes, handoff, file API).
- 0:15–1:30:
  - Agent A: laptop app.
  - Agent B: router and live view.
  - Agent C: cloud machine image, Fly.io and own-machine support, setup command.
- 1:30–2:00: You merge and test the full loop on your phone.

## Chaos test: 2 hours, 3 agents

- Agent 1: laptop closes mid-task, mid-sync, mid-handoff; mode switches.
- Agent 2: network drops, stream reconnects, expired tokens, machine fails to start.
- Agent 3: conflicts, mass deletes, big files, two sides running one session; compact on laptop, resume in cloud, context matches; a phone edit over WebDAV while the agent edits the same file.
- Fix, rerun, keep tests in CI, plus a security review.

## Use it yourself: 1 week

Replace your keep-awake app with Lunafold for real Claude Code work, and record the demo.

## Launch

- Brand: grab the GitHub org, npm name and domain first.
- README: demo video (Claude Code live on phone → close laptop → keeps going → open laptop → back), logo, tagline, setup, modes, what syncs, hosting choices, safety and cost.
- Where: Show HN, Reddit (r/ClaudeAI, r/ClaudeCode, r/selfhosted), X, plugin directories, AI newsletters and YouTubers.

## Later

Codex, Gemini CLI and OpenCode adapters; more hosting providers; a connector for Claude and ChatGPT apps; team folders; the optional paid hosted version; native iOS and Android apps, so the folder appears in the Files app with no third-party app.

## Competition

- Keep-awake apps: need the laptop on.
- Omnara: a platform you build agents on, with Git sync.
- Claude Code cloud and Codex Cloud: their cloud, manual pull back.
- Session-sync tools: manual.
- Nobody combines automatic two-way handoff of your own agents with full state, your own cloud, a live phone view, and open source.

## Risks

- Lost files or sessions: versioning, locks, chaos tests.
- Login or terms issues: official sign-in methods, your own account only.
- Big players adding handoff: launch fast and own "your cloud, any agent, nothing lost."
