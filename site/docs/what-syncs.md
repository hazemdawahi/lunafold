# What syncs

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Your linked folder syncs both ways, uncommitted work included, with your `CLAUDE.md` files and Claude's conversations.
Changes you make offline sync when you're back online.

## Both ways

- Every file in the folder, untracked ones and `.git` too.
- `CLAUDE.md`, `CLAUDE.local.md`, `.claude/` and `.mcp.json`, even when `.gitignore` skips them.
- Claude's memory, plans and tasks, and every session's conversation. A secret Claude printed there syncs too.

## Your Claude Code setup

Your global `CLAUDE.md`, skills, plugins and the rest go to all your machines, without secrets. A change on one
computer reaches the others. On a server your computers' copy wins: a change made there lasts until that file
changes on a computer.

A server also installs your global npm packages. If you write `~/.lunafold/machine-setup.sh` on your computer, your
server runs it at every start.

## What stays on each machine

- Your logins to Claude, Cloudflare and SSH. Each machine signs in on its own.
- Secret files, such as `.env`, `*.pem` and `.aws/`, and the secrets in your Claude Code settings.
- What `.gitignore` skips, caches such as `node_modules/`, datasets and model weights unless you allow their folder, and
  any file over 5 GiB.

When Claude sets up a project on a server, it installs what's missing, such as `node_modules/`. It also finds the
secrets the project needs. You approve them once for that server, on your phone, and your hub can't read them.

Your global gitignore doesn't count. To skip more, add a `.lunafoldignore`. It works like `.gitignore`, and a `!` line
syncs a file that `.gitignore` skips. To let a secret file sync to your computers, never to a server:

```sh
# dev is the name of your linked folder
lunafold spaces allow-secret dev my-app/.env.local
```

## Conflicts and history

- A file changed on two machines? You keep both. The second is saved next to it as a conflict copy, such as
  `report (conflict from MacBook 2026-12-16 143005).xlsx`. Keep the one you want.
- Each change is kept as a version for 30 days, up to the newest 500 of a file. Restore one from the file's
  **History** in the web app.
- A deleted file waits under **Recently deleted**. Choose **Erase** there to remove it forever, history included.
- A big delete, over 50 files and 30% of the folder, waits for your OK. If you don't answer within 7 days, the files
  come back.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): where your files and logins live, and who can read them.
