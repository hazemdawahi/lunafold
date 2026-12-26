# What syncs

Your work comes along to every machine: your files, uncommitted changes, settings and conversations. You don't have to
commit or push first.

## On every machine

- **Your files:** everything in your linked folder, untracked files and `.git` too. If that's more than
  [your hub holds](https://lunafold-snowy.vercel.app/docs/costs.md), your newest work goes first.
- **Your conversations:** every session in your linked folder, however old, with Claude's memory, plans and tasks. The
  values in your `.env` files are taken out first, but not short or simple ones, such as `postgres`.
- **Keys in a conversation:** another secret that your agent printed can sync too. Only in sessions that were already
  two weeks old when you set up Lunafold, everything that looks like a key is taken out.
- **Your settings:** `CLAUDE.md` files, skills, plugins and the rest of your Claude Code setup, without secrets. A
  change on one computer reaches all your machines.
- **A list of your tools:** the names, versions and sizes of your npm and Homebrew tools. Your next computer installs
  them from it.

Two computers changed different settings? Both changes stay. What one replaces on the other is kept there for 30 days, and
`lunafold back --undo` puts it back.

A computer keeps the whole folder. A server gets only the projects you use there. Changes you make offline sync when
you're back online.

## Big files

- **Up to 5 GB** they sync like any other file, as long as your hub has room.
- **Larger ones** go straight between your computer and a server that you added from it. So do data folders that git
  ignores, such as `data/` and `checkpoints/`. Both machines need to be on.
- **You can always see where a file is.** If one can't come yet, the app says which machine has it and what it waits for.
- **Files with a private name** in a data folder, such as `credentials.json`, stay where they are.

## What stays where it is

- **Logins** to your agents, Cloudflare and SSH. You sign in once on each machine.
- **Secret files,** such as `.env` and `*.pem`. Your projects' `.env` values travel on their own, locked. A server gets
  them after your yes, and a computer [with the yes that lets it in](https://lunafold-snowy.vercel.app/docs/environments.md).
- **A skill or script with a key in it.** Take the key out, and it syncs. On a new computer, `lunafold back` names it.
- **What `.gitignore` skips,** and what each machine makes itself, such as `node_modules/`. Data folders are the
  exception (above).
- **Other changes to your settings on a server.** Text such as `CLAUDE.md` files comes back to you. Commands you allowed
  there stay there. The rest lasts until you change the same file on a computer.

## Skip more, or less

Add a `.lunafoldignore` file. It works like `.gitignore`, and a `!` line syncs a file that `.gitignore` skips:

```text
# stays on this machine
exports/
# syncs all the same
!notes.local.md
```

Your global gitignore doesn't count.

## Next

- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): older versions, deleted files, and a file changed on two machines.
- [Security](https://lunafold-snowy.vercel.app/docs/security.md): where your files and logins live, and who can read them.
