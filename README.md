<p align="center">
  <picture>
    <source media="(max-width: 540px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/hero-narrow.svg">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/hero.svg" width="100%" alt="Lunafold. One workspace. Every machine you own. A crescent moon with a laptop, a phone, a desktop and a server circling it.">
  </picture>
</p>

<p align="center">
  <a href="https://lunafold-snowy.vercel.app"><picture><img src="https://img.shields.io/badge/website-lunafold-6b4bd8?style=flat&labelColor=1d1533&logo=data:image/svg%2bxml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI%2BPHBhdGggZmlsbD0iI2YyYzE0ZSIgZD0iTTEwLjQ3IDIuMTJBMTAgMTAgMCAxIDAgMjEuNDUgMTUuMjkgOC42NCA4LjY0IDAgMCAxIDEwLjQ3IDIuMTJaIi8%2BPC9zdmc%2B" alt="Website"></picture></a>
  <a href="LICENSE"><picture><img src="https://img.shields.io/badge/license-Apache_2.0-6b4bd8?style=flat&labelColor=1d1533" alt="Apache 2.0"></picture></a>
  <a href="https://github.com/hazemdawahi/lunafold"><picture><img src="https://img.shields.io/badge/star-f2c14e?style=flat&logo=github&logoColor=1d1533" alt="Star Lunafold on GitHub"></picture></a>
</p>

<p align="center"><b>Your coding agent, set up and ready on all your machines.</b><br>
For Claude Code first. More agents are coming.</p>

Until the public beta in early 2027, `npx lunafold` only prints a notice.
[Try the early version](https://lunafold-snowy.vercel.app/docs/early-version) on a Mac, built from source.

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-1-new.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;How it works

<p align="center">
  <picture>
    <source media="(max-width: 540px)" srcset="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/how-it-works-narrow.gif">
    <img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/how-it-works.gif" width="100%" alt="You start a session on your laptop and tap Move to build-box, one of your servers. You close the laptop and follow the session on your phone. Back at the laptop, you tap Move to this laptop, and the session continues there.">
  </picture>
</p>

1. **Pick your agent** and sign in.
2. **Continue with Cloudflare.** Your hub, which links your machines, runs in your own account.
3. **Add your machines:** laptops, desktops and servers.
4. **Start a session:** pick the project, agent, model and machine.
5. **Continue on any machine.** Your code, your `CLAUDE.md` files and the whole conversation are already there.

You choose where each session runs, and one tap moves it. Nothing moves by itself.

<!-- Demo video (docs/PLAN.md "Launch"): put its https://github.com/user-attachments/assets/<id> link on its own line
here, and under it:
<p align="center"><sub><a href="https://github.com/user-attachments/assets/<id>">Watch the demo</a>: start a session on the machine you pick, then continue on another one.</sub></p>
-->

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-2-waxing-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Get started

On your first computer, a Mac, a Linux PC or a Windows PC, run one command:

```sh
npx lunafold init
```

It finds your projects folder by itself. Sign in to Cloudflare, scan the QR code with your phone, and use Face ID.
Your phone needs no app: Lunafold opens in the browser. More in [Set up](https://lunafold-snowy.vercel.app/docs/setup).

Add other machines later, with one line from your phone. On another computer, it looks like this:

```sh
npx lunafold join lunafold-abc123.you.workers.dev
```

Your phone approves each new computer. For a server (any Linux machine with Docker), paste your phone's line on it.
Or add it from your computer, over SSH: `lunafold add user@your-server`. More in
[Add your machines](https://lunafold-snowy.vercel.app/docs/machines).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-3-first-quarter.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;What syncs

Your files, your `CLAUDE.md` files and the whole conversation sync both ways, uncommitted work too. All your machines
get your Claude Code setup, without secrets. Logins, `.env` files and keys stay on each machine. Each file keeps 30
days of history, up to its newest 500 versions. More in [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs).

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-5-full.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Questions

<details><summary><b>How is this different from SSH or tmux?</b></summary>

They keep you on one machine. Lunafold puts your work and the whole conversation on all of them, so you can close one
and continue on another.
</details>
<details><summary><b>Do I need to commit or push first?</b></summary>

No. Uncommitted and untracked files sync as they are.
</details>
<details><summary><b>Where does my code go?</b></summary>

Only to your own Cloudflare account and your own machines. There's no Lunafold server and no Lunafold account. Claude
Code still sends what it reads to Anthropic, as it does now.
</details>
<details><summary><b>What does it cost?</b></summary>

Lunafold is free, and up to about 3.5 GB you need no card. You pay for your servers, for Claude on a server (an API
key, for now), and for Cloudflare past its free plan. More in
[What it costs](https://lunafold-snowy.vercel.app/docs/costs).
</details>

## <picture><img src="https://raw.githubusercontent.com/hazemdawahi/lunafold/main/docs/brand/readme/phase-8-waning-crescent.svg" width="24" height="24" align="absmiddle" alt=""></picture>&nbsp;Docs

[Read the docs](https://lunafold-snowy.vercel.app/docs). Coding agents: [llms.txt](https://lunafold-snowy.vercel.app/llms.txt).
To work on Lunafold itself, read [AGENTS.md](AGENTS.md).
