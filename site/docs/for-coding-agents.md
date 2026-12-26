# For coding agents

Help a person use Lunafold: check their setup with commands that only read, promise nothing that this install can't do,
and never print a secret.

## Know what this install can do

- `lunafold help` lists the commands it has. A command that isn't there isn't out yet: say so, and give the way that
  works now.
- [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) says what runs today, and what doesn't. Read it before you tell a person to
  run anything.
- Nothing moves a session by itself. One on a sleeping computer waits, and goes on when the computer wakes.
- Every page is also Markdown at its address plus `.md`, and the code is the last word.

## Run freely

These only read. Their output says `router` for the hub, `space` for a workspace, `laptop` for a computer and
`cloud machine` for a server. If the shell can't find `lunafold`, use `~/.lunafold/bin/lunafold`.

- `lunafold doctor --json`: `checks`, each with `id`, `ok`, `severity`, `message` and `fix`.
- `lunafold status --json`: `router`, `mode`, `spaces`, `leases`, `guards` (a held delete or a missing folder), `warnings`
  and `agentFiles`. A space has its `problems`: files the hub refused. It names files that don't sync: take the names
  out before you post it anywhere.
- `lunafold sessions --json`: `sessions`. A paused one has a `pausedReason`, a failed one an `errorReason`.
- `lunafold machine`, `lunafold devices`, `lunafold mode` and `lunafold version`.
- On a server: `docker exec lunafold-machine lunafold runner health`.

Tell the person each failed check and its `fix`. In `status --json`, a space is in sync when it says `idle`, has no
`waiting`, no `warnings` name a file, and `router.connected` is true. On the early version, pass on its rules, such as
deleting a folder only while no other machine changes files in it.

## Ask first

Every other command changes something. [Commands](https://lunafold-snowy.vercel.app/docs/cli.md) lists them, and [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md) has
the ones that work only today. Explain it, and run it once the person agrees. Leave these to the person:
`lunafold sync confirm`, `lunafold review accept`, `lunafold devices revoke`, setup with `--recover` and uninstall
with `--purge`. With `lunafold agent login claude` the person signs in, and with `lunafold agent auth set` they type
the key.

## Never

- Print a token, a key or a password, such as an API key, setup's links and codes, or a server's `machine.env`.
- Edit `~/.lunafold`, Lunafold's hooks, or a server's `machine.env` and `compose.yaml` by hand. `lunafold hooks install`
  puts the hooks back. In `~/.lunafold`, only `machine-setup.sh` and the person's own agent files are theirs to edit.
- Promise what this install doesn't have.

## A prompt to paste

```text
Help me with Lunafold. Read https://lunafold-snowy.vercel.app/llms.txt first, then the pages that fit my question, as Markdown. Read the page "Try the early version" too: it says what runs today and what doesn't. Tell me when something isn't there yet.
First run "lunafold doctor --json" and "lunafold status --json", tell me what they show, and ask me before you change anything. Never print a token, a key or a password, and never edit ~/.lunafold or Lunafold's hooks by hand.
My question:
```

## Next

- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): what each command does.
