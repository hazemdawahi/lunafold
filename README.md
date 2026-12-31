<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-dark.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/lunafold-logo-light.svg" height="40" alt="Lunafold">
  </picture>
</p>

# One folder. Every&nbsp;computer. Any&nbsp;agent.

Lunafold keeps your projects folder the same on your laptop, your desktop and your servers. Run a command on any of
them, from your terminal or through your agent. It works without Git and without AI, too.

On each of your computers:

```sh
npx lunafold
```

For a Linux server, if you have one:

```sh
npx lunafold add user@server
```

<sub>Launching early 2027. Until then, you can [build it from source](https://lunafold-snowy.vercel.app/docs/early-version).</sub>

## What you can do with it

- **[Save here, open there](https://lunafold-snowy.vercel.app/docs/what-syncs).** Edit a file on your laptop, and it's on
  your PC. Changes you didn't commit come along, and so do your branches.
- **[Run a command on any machine](https://lunafold-snowy.vercel.app/docs/jobs).** Run your tests on the server, with
  your files as they are now. You don't push or copy anything first.
- **[Close the laptop](https://lunafold-snowy.vercel.app/docs/jobs).** Train on your desktop overnight. The job goes on
  without the laptop. Name the folder with the results, and it comes home.
- **[Ask your agent](https://lunafold-snowy.vercel.app/docs/jobs#ask-your-agent).** "Run the tests on gpu-box." Your agent does it
  through MCP, or types the same command as you.
- **[Keep both versions](https://lunafold-snowy.vercel.app/docs/recovery).** Two computers changed the same file? Both
  versions stay. You can get older ones back for 30 days.
- **[Keep things private](https://lunafold-snowy.vercel.app/docs/security).** A private project stays on one computer. The
  values in your `.env` files travel encrypted, and a server gets them only after your yes.

## What it looks like

You train on the PC at home, from your laptop:

```console
$ lunafold run "My PC" --results checkpoints/ -- python train.py
"python train.py" runs on My PC since 22:14. You can close this computer.
```

The next morning:

```console
$ lunafold jobs
"python train.py" on My PC: ended after 3 h 12 min, done.
checkpoints/ is here: 3 files, 412 MB.
```

## How it works

Your files sync through your own Cloudflare account. There's no Lunafold server and no Lunafold account.

| Your computers | ⇄ Your Cloudflare account ⇄ | Your servers |
| :---: | :---: | :---: |
| Mac, Windows, Linux | The free plan works | Linux with Docker |

## Good to know before you start

- **A server gets the whole folder,** but not your private projects. Lunafold asks you first. Add only servers you trust.
- **A machine that you remove keeps the files and `.env` values it has.** It gets nothing new. If it was stolen or
  hacked, [change those keys and passwords](https://lunafold-snowy.vercel.app/docs/remove-a-machine) where they come from.
- **Whoever gets into your Cloudflare account can read your files and commands,** and delete the copy there. Protect it with
  two-factor sign-in.
- **Without a card, about 3.5 GB fit in total.** With a card at Cloudflare, it's 9 GB, and one file can have up to 5 GB.
  Older versions count too.
- **A file that's too big or has no room is named,** with what you can do. Some files
  [stay on their machine on purpose](https://lunafold-snowy.vercel.app/docs/what-syncs), and Lunafold doesn't list all of those.
- **Lunafold is no backup.** Older versions and deleted files go after 30 days, and versions go earlier when the room
  is full. A private project has no second copy.
- **A key in an ordinary file goes along,** such as a token in `.mcp.json`. Your hub and every server can read it. Only `.env`
  values are encrypted.
- **A later change to a `.env` value** doesn't reach your other computers. Change it on each one.
- **A sleeping computer takes no command.** Set your PC to never sleep while it's plugged in. While a job runs, it stays awake
  by itself, unless it's a laptop with its lid closed.

## How it's tested

At every change, tests cut the network, the power and Lunafold itself in the middle of its work. A test fails when a file
gets lost. They run on test machines, not on a real laptop with its lid closed.

## Questions

<details><summary><b>What do I need?</b></summary>

A Mac with macOS 13 or later, a PC with Windows 11, or a Linux computer. It needs Node.js 22.19 or later, and you need your
own free Cloudflare account. A server needs Linux, Docker and SSH. [All steps](https://lunafold-snowy.vercel.app/docs/setup).
</details>
<details><summary><b>How does a new computer get in?</b></summary>

Run `npx lunafold` on it, and [say yes](https://lunafold-snowy.vercel.app/docs/computers) on a computer that's in already. Is none of them on? Use your recovery code. You get
it when you set up the first one.
</details>
<details><summary><b>Do I need Git or an AI agent?</b></summary>

No. Any folder with ordinary files works, and you type commands yourself. If you use Git, your branches, worktrees and
submodules come along.
</details>
<details><summary><b>Which agents work?</b></summary>

Any agent that can use MCP tools, such as Claude Code or Codex, also in T3 Code: you
[add them with one line](https://lunafold-snowy.vercel.app/docs/your-agent). An agent that can type a command works too. You
start your agent as you do now. What it keeps in your home folder stays on each computer:
its settings, sign-in and conversations.
</details>
<details><summary><b>What stays on its machine?</b></summary>

Files that hold keys, by their name, such as `*.pem`, folders such as `node_modules`, and what `.gitignore` skips. Your agent's
files in a project, such as `.mcp.json`, sync all the same. The results of a job come to you when you name their folder.
[What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs).
</details>
<details><summary><b>What can a command do on my server?</b></summary>

It runs in [Lunafold's own container](https://lunafold-snowy.vercel.app/docs/servers), and can install packages for its own
user. It can't use Docker, install a driver or start a system service. A graphics card that already works on the server can
be used.
</details>
<details><summary><b>How is this different from Git, Syncthing or SSH?</b></summary>

Keep Git for your history and your team. Lunafold also brings what you didn't commit. Syncthing syncs files, but runs no commands. With SSH,
your files have to be there first.
</details>
<details><summary><b>What does it cost?</b></summary>

Lunafold is free. Cloudflare is free up to about 3.5 GB, without a card. You pay for the servers you rent, and for
Cloudflare past [its free limits](https://lunafold-snowy.vercel.app/docs/costs).
</details>

## Docs

[Read the docs](https://lunafold-snowy.vercel.app/docs). Coding agents:
[llms.txt](https://lunafold-snowy.vercel.app/llms.txt). To work on Lunafold itself, read [AGENTS.md](AGENTS.md).

[Open source](LICENSE), Apache 2.0.

<sub>Lunafold is an independent project. All names belong to their makers.</sub>
