# Set up

Every machine takes one command. Start on the computer that has your projects.

| Every machine | One command |
| --- | --- |
| Set up this computer | `npx lunafold init` |
| Add another computer | `npx lunafold join my-workspace` |
| Connect any server | `npx lunafold add user@server` |

Launching early 2027. [Build it from source](https://lunafold-snowy.vercel.app/docs/early-version.md) today, for your Mac, Linux and Windows computers and one server.

`my-workspace` is your workspace's name. Your phone and your first computer show the whole line, ready to copy.

## You need

- A Mac, a Linux PC or a Windows PC, with Node.js 22.19 or later.
- An agent you use already, such as Claude Code or Codex.
- A free Cloudflare account. Your work syncs through it, and setup never asks for a card.
- Your phone.

**On a Windows PC,** type `npx.cmd` instead of `npx`, in PowerShell or CMD: PowerShell may refuse the short one. Keep
your projects in a folder of the PC's own drive, not in OneDrive. Do your agent and your projects live in WSL2? Then run
the command there.

## Set up this computer

1. Open a terminal in your projects folder, such as `~/dev`, and run `npx lunafold init`. In your home folder, it finds
   the folder with your projects. It says which one it linked.
2. Sign in to Cloudflare, and choose **Allow** there. If your agent is signed out, its own sign-in opens too.
3. Scan the QR code with your phone, and confirm with your face, fingerprint or screen lock. That makes your passkey:
   it signs you in from then on, without a password.
4. Your phone now shows Lunafold, at an address of your own, such as `lunafold-abc123.you.workers.dev`. Open it on any
   computer too.
5. Pick a computer, pick an AI, start: choose a project, and ask something.

![A new session on a phone: project demo, agent Claude, machine MacBook Air, model Opus 5.6. The first message says: Build the demo page.](https://lunafold-snowy.vercel.app/docs/img/setup.webp "Your first session. Say what you want, and tap Start.")

## Let your phone ring

1. On an iPhone, tap **Share** in Safari, then **Add to Home Screen**. Open Lunafold from there, and sign in.
2. In the web app's settings, tap **Turn on notifications**, then **Allow**.
3. Tap **Send a test**.

Other phones and computers start with step 2. To add another phone, choose **Get a setup link** in the web app's
settings, and open that link on the phone.

## Update or remove

To update Lunafold, or to pick up where setup stopped, run `npx lunafold init` again.

To remove Lunafold, your hub and the container on your server, run `npx lunafold uninstall`. The folder on your
computers stays. Your hub's copy goes, with the history of your files.

## Next

- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): another computer or a server.
- [Sessions](https://lunafold-snowy.vercel.app/docs/sessions.md): start one, and change its machine or its agent.
