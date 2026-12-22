# For coding agents

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Help a person use Lunafold: check their setup with commands that only read, promise nothing that isn't there yet, and
never print a secret.

## What works today

- Only [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) describes what runs today: one Mac and one optional server, built from
  source. When you answer from another page, the README or the website, say it's planned.
- `lunafold help` lists the commands this install has. A command that isn't there isn't out yet.
- `npx lunafold` only prints a notice for now.
- Today's default mode, Auto, moves a running session to the server when the Mac sleeps. That mode goes away: the
  person will pick the machine, and nothing will move by itself.
- Every page is also Markdown at its address plus `.md`, and the code is the last word.

## Run freely

These only read. Their output says `router` for the hub, `space` for a workspace, `laptop` for a computer and
`cloud machine` for a server. If the shell can't find `lunafold`, use `~/.lunafold/bin/lunafold`.

- `lunafold doctor --json`: `checks`, each with `id`, `ok`, `severity`, `message` and `fix`.
- `lunafold status --json`: `router`, `mode`, `spaces`, `leases` and `guards` (a held delete or a missing folder).
- `lunafold sessions --json`: `sessions`. A paused one has a `pausedReason`, a failed one an `errorReason`.
- `lunafold machine`, `lunafold devices`, `lunafold mode` and `lunafold version`.
- On a server: `docker exec lunafold-machine lunafold runner health`.

Tell the person each failed check and its `fix`. `idle` doesn't prove that everything synced: ask them to check the
file in the web app. Pass on today's rules, such as committing on one machine at a time.

## Ask first

Every other command changes something. [Commands](https://lunafold-snowy.vercel.app/docs/cli.md) lists them, and [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) has
the ones that work only today. Explain it, and run it once the person agrees. Leave these to the person:
`lunafold sync confirm`, `lunafold review accept`, `lunafold devices revoke`, setup with `--recover` and uninstall
with `--purge`. With `lunafold agent login claude` the person signs in, and with `lunafold agent auth set` they type
the key.

## Never

- Print a token, a key or a password, such as an API key, setup's links and codes, or a server's `machine.env`.
- Edit `~/.lunafold`, Lunafold's hooks, or a server's `machine.env` and `compose.yaml` by hand.
  `lunafold hooks install` puts the hooks back. Only `~/.lunafold/machine-setup.sh` is the person's to edit.
- Promise a planned thing. Say it's planned, and give today's way.

## A prompt to paste

```text
Help me with Lunafold. Read https://lunafold-snowy.vercel.app/llms.txt first, then the pages that fit my question, as Markdown. Only the page "Try the early version" works today, on a Mac, built from source. The other pages describe what's planned, and "npx lunafold" sets nothing up yet. Tell me when something isn't there yet.
First run "lunafold doctor --json" and "lunafold status --json", tell me what they show, and ask me before you change anything. Never print a token, a key or a password, and never edit ~/.lunafold or Lunafold's hooks by hand.
My question:
```

## Next

- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): every command and what it does.
