# What syncs

Your linked folder syncs both ways, uncommitted work included, with your `CLAUDE.md` files and the agent's context.
Changes you make offline sync when you're back online.

## Both ways

- Every file in the folder, untracked ones and `.git` too.
- `CLAUDE.md`, `CLAUDE.local.md`, `.claude/` and `.mcp.json`, even when `.gitignore` skips them.
- Claude's memory, plans and tasks, and each session's conversation. A secret Claude printed there syncs too.
- To open a session older than 14 days on another machine, keep its computer online.

## To your servers

Your Claude Code setup goes to your servers, without secrets: your global `CLAUDE.md`, skills, plugins and the rest.
Your computer's copy wins: a change made on a server lasts until that file changes on your computer. A server also
installs your global npm packages. If you write `~/.lunafold/machine-setup.sh` on your computer, your server runs it
at every start.

## What stays on each machine

- Your logins to Claude, Cloudflare and SSH. Each machine signs in on its own.
- Secret files, such as `.env`, `*.pem` and `.aws/`, and the secrets in your Claude Code settings.
- What `.gitignore` skips, caches such as `node_modules/`, and any file over 5 GiB.

So a new server has no `node_modules/`: ask Claude to install them there. Your global gitignore doesn't count. To
skip more, add a `.lunafoldignore`. It works like `.gitignore`, and a `!` line syncs a file that `.gitignore` skips.

To let a secret file sync to your computers, never to a server:

```sh
# let .env.local sync in the workspace my-app
lunafold spaces allow-secret my-app .env.local
```

## Conflicts and history

- A file changed on two machines? You keep both. The second is saved next to it as a conflict copy, such as
  `report (conflict from MacBook 2026-12-16 143005).xlsx`. Keep the one you want.
- Each change is kept as a version for 30 days, up to the newest 500 of a file. Restore one from the file's
  **History** in the web app.
- A deleted file waits under **Recently deleted**. Choose **Erase** there to remove it forever, history included.
- A big delete, over 50 files and 30% of the folder, waits for your OK. If you don't answer within 7 days, the files
  come back.

## In the beta

- Every session syncs, older ones too. A change to your setup on one computer reaches the others.
- On a server, Claude finds the secrets a project needs. You approve them once for that server, and your hub can't
  read them.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): where your files and logins live, and who can read them.
