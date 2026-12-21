# For coding agents

Help a person use Lunafold: check their setup with commands that only read, promise nothing planned, and never print
a secret. Today Lunafold is an early version for one Mac and one optional server, built from source, and
`npx lunafold` only prints a notice. Its default mode, Auto, moves a running session to the server when the Mac sleeps.

## Today or planned

Unmarked means it works today. A planned thing has a title, heading or map line ending with "(beta)", or a heading
starting with "In the beta". A planned code block starts with `# beta: ...`. On a page whose status line says
"Planned for the beta", only the section "Today" works now. The README and the website describe the beta, and say so
once at the top. Every page is also Markdown at its address plus `.md`, and the code is the last word.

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

Every other command changes something: [Commands](https://lunafold-snowy.vercel.app/docs/cli.md) lists them. Explain it, and run it once the person agrees.
Leave these to the person: `lunafold sync confirm`, `lunafold review accept`, `lunafold devices revoke`, setup with
`--recover` and uninstall with `--purge`. For `lunafold agent auth set`, the person types the key.

## Never

- Print a token, a key or a password, such as an API key, setup's links and codes, or a server's `machine.env`.
- Edit `~/.lunafold`, Lunafold's hooks, or a server's `machine.env` and `compose.yaml` by hand.
  `lunafold hooks install` puts the hooks back. Only `~/.lunafold/machine-setup.sh` is the person's to edit.
- Promise a planned thing. Say it's planned, and give today's way.

## In the beta

There's no Auto mode that moves sessions: the person picks the machine for each session, and nothing moves by itself.

## A prompt to paste

```text
Help me with Lunafold. Read https://lunafold-snowy.vercel.app/llms.txt first, then the pages that fit my question, as Markdown. Lunafold is an early version for Macs, built from source, and "npx lunafold" sets nothing up until the beta. If the docs mark something as planned, tell me it doesn't work yet.
First run "lunafold doctor --json" and "lunafold status --json", tell me what they show, and ask me before you change anything. Never print a token, a key or a password, and never edit ~/.lunafold or Lunafold's hooks by hand.
My question:
```

## Next

- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): every command and what it does.
