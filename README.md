<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

## Work locally. Continue anywhere. Never lose your context.

Lunafold lets you move Claude Code between your Mac and your own cloud without losing your files, session history or
context.

Work locally as usual. Close your laptop and Claude keeps working in the cloud. Continue from your phone while you're
away. Open your laptop again and switch the session back when you're ready.

Need more CPU or RAM? Switch to a more powerful cloud machine, get the work done and continue locally.

Same workspace. Different machines.

**Open source. Self-hosted. Your infrastructure.**

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: close the lid and the cloud machine takes over; open it and switch the session back to the Mac.</sub></p>
-->

## Why Lunafold?

I prefer working locally, but I don't always want to be tied to my laptop.

When I'm away or traveling, I want to continue working from my phone. When I get back, I want everything I worked on
to already be on my Mac.

Sometimes a project also needs more computing power than my laptop has available. I want to use a more powerful
machine without manually transferring files, pushing commits or restarting conversations.

Lunafold is designed to make local and cloud development feel like one continuous workspace.

## How it works

1. Link a local project folder to your own cloud machine or Linux server.
2. Work with Claude Code on your Mac as usual.
3. Close your laptop or manually switch to the cloud.
4. Continue working from your phone while your Mac is asleep.
5. Open your Mac. The session stays on the cloud machine, in case Claude is still working there, until you choose
   **Switch to laptop** on your phone or in the terminal: right away, or once Claude finishes its current reply. When
   the cloud machine stops after 10 idle minutes, the session comes back to your Mac by itself.

Your files, uncommitted changes and Claude's conversation history move with you.

## Three ways to work

| Mode | Behavior |
| --- | --- |
| Auto (default) | Use your Mac while it's awake and the cloud while it sleeps. A session in the cloud stays there until you switch it back. |
| Laptop | Always run locally. Sessions wait when your Mac sleeps. |
| Cloud | Always run on your cloud machine, even when your Mac is awake. |

Switch modes from your phone or terminal:

```sh
lunafold mode auto
lunafold mode laptop
lunafold mode cloud
```

## More power when you need it

Your laptop doesn't have to be your computing limit.

Switch to a more powerful cloud machine whenever a project requires more CPU or memory. When you're done, switch back
to your Mac with your work synchronized.

On Fly.io, you can resize your machine directly from your phone, or with `lunafold machine size small|medium|large`.

| Size | CPUs | Memory | Estimated hourly cost |
| --- | --- | --- | --- |
| Small (default) | 2 shared | 4 GB | $0.035 |
| Medium | 2 dedicated | 4 GB | $0.092 |
| Large | 4 dedicated | 8 GB | $0.18 |

If Claude is working, Lunafold asks for confirmation before resizing. The machine restarts at the new size and Claude
resumes its session.

You can also connect your own Linux server and use its available computing resources.

## Your workspace goes with you

Lunafold synchronizes more than your source code.

**Both directions:**

- Project files and uncommitted changes
- Project-level `CLAUDE.md` files
- Claude conversation history
- Memory
- To-dos and plans

**From Mac to cloud:**

- Global `CLAUDE.md`
- Settings, with secrets removed
- Skills and slash commands
- Agents and plugins
- MCP configuration

Logins never sync. Secret files, keys, `.env` files and files excluded by `.gitignore` stay local unless explicitly
allowed.

Previous file versions are retained for 30 days. Synchronization conflicts create copies instead of silently
overwriting your work.

## Your phone is another way to work

You don't need to carry your laptop everywhere.

Lunafold provides a passkey-protected web interface running in your own Cloudflare account.

From your phone, you can:

- Follow Claude sessions live.
- Send messages and continue conversations.
- Approve or reject tool calls.
- Start new sessions.
- Edit project files.
- Switch between local and cloud execution.
- Resize your cloud machine.

Files are also accessible through WebDAV-compatible applications.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/dark-02-sessions.png">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/light-02-sessions.png" width="260" alt="The phone page's session list: three sessions wait for an answer, each marked laptop or cloud">
  </picture>
  &nbsp;
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/dark-03-chat-permission.png">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/router/web/screenshots/light-03-chat-permission.png" width="260" alt="A session on the cloud machine asks to run go test, with Allow, Always allow and Reject">
  </picture>
</p>
<p align="center"><sub>The phone page, shown with sample data.</sub></p>

## Your infrastructure. Your rules.

There is no central Lunafold service, mandatory account or subscription.

Everything runs in your own accounts:

- Your Mac for local execution.
- Your Fly.io machine or Linux server for cloud execution.
- Your Cloudflare account for file synchronization and the mobile interface.
- Your Claude subscription or API key for AI usage.

No GitHub repository is required.

## Costs

Lunafold is free and open source. You only pay for the infrastructure and Claude usage you consume.

| Service | Estimated cost |
| --- | --- |
| Lunafold | Free |
| Cloudflare | Free tier available |
| Fly.io compute | From $0.035/hour |
| Fly.io disk | Under $2/month for the described configuration |
| Your own Linux server | No additional Lunafold fees |
| Claude | Your existing eligible subscription or API usage |

Fly.io machines stop after 10 idle minutes.

By default, cloud sessions pause for the day after 12 machine hours or $25 of API spending.

Infrastructure prices may vary by region and usage. Check Anthropic's terms before using your Claude subscription on a
cloud machine.

## Getting started

Requirements:

- A Mac with macOS 13 or later (Apple silicon or Intel); Linux and Windows laptops come later
- Node.js 22.19+
- Claude Code 2.1.327+
- Cloudflare account with R2
- Fly.io account with a card, or a Linux server with Docker

Initialize Lunafold inside your project folder:

```sh
npx lunafold@0.1.2 init
```

The setup connects your infrastructure, configures Claude and creates a passkey for mobile access.

Setup adds `~/.lunafold/bin` to your `PATH` with one marked line in your shell profile, which uninstall removes (pass
`--no-modify-path` to skip it). Open a new terminal to use the `lunafold` command.

## Project status

Lunafold 0.1.2 is the first published release, for Mac laptops. Each release is tried on real Cloudflare, Fly.io and Claude Code
accounts before it is published. Expect rough edges, and report what breaks in GitHub issues.

## License

Apache 2.0. Open source and free to self-host.

---

<p align="center"><b>Work locally. Continue anywhere. Never lose your context.</b></p>

<br>

<p align="center">
  <a href="https://github.com/hazemdawahi/lunafold"><img src="https://img.shields.io/github/stars/hazemdawahi/lunafold?style=for-the-badge&logo=github&logoColor=white&label=Star&labelColor=6b4bd8&color=f2c14e" alt="Star Lunafold on GitHub"></a>
</p>
<p align="center"><sub>Found Lunafold useful? A star helps others find it.</sub></p>
