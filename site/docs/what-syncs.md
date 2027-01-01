# What syncs

Every ordinary file in your folder is the same on all your machines. Save it on one, and it's on the others.

## What comes along

- **Your files,** of any kind. One can have up to 5 GB, if there's [room for it](https://lunafold-snowy.vercel.app/docs/costs.md). Git isn't needed.
- **Your unfinished work:** changes you didn't commit, and files that Git doesn't know yet.
- **Your Git repositories:** commits, branches, worktrees and submodules, also what you never pushed.

It works in both directions. Changes you make offline sync when you're back online.

## What stays where it is

- **What Git is told to ignore,** in a `.gitignore` file. No Git? Then you probably have none. The
  [results of a job](https://lunafold-snowy.vercel.app/docs/jobs.md#get-the-results) come when you name them.
- **What each machine makes for itself,** such as `node_modules/`, `.venv/` and `__pycache__/`, and an editor's own `*.swp` and `*~` files.
- **Files that hold keys,** by their name, such as `*.pem`, `*.key`, `credentials.json` and `*.tfstate`. Copy them yourself.
  A Keynote talk ends in `.key` too: export it as PDF or PowerPoint. `.env` files have [their own way](https://lunafold-snowy.vercel.app/docs/env-files.md).
- **Git hooks,** because they run programs. Sockets and pipes stay too: they aren't files.
- **Your agents' settings, sign-ins and conversations.** A `CLAUDE.md` or `AGENTS.md` in a project is a file, so it syncs.

`lunafold status` doesn't list what a rule skips, but it names the files that hold keys, and how to sync one anyway. Is
a file too big, or is there no room? It names that one too, says why, and what you can do.

## Skip more, or less

Add a `.lunafoldignore` file. It works like `.gitignore`, and a `!` line syncs a file that `.gitignore` skips:

```text
# stays on this machine
exports/
# syncs all the same
!notes.local.md
```

Your global gitignore doesn't count.

## Keep a project private

A private project stays on this computer. **What you change in it has no second copy and no older versions, so back it up
yourself.** Name it before the first sync, when setup asks, or at any time:

```sh
lunafold projects --keep-here diary
```

Copies that other machines have already stay there, and so does the one in your hub. They only stop syncing. To sync it
again, use `--sync-again` with its name.

## Next

- [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md): how much fits, and what a card changes.
- [Get a file back](https://lunafold-snowy.vercel.app/docs/recovery.md): older versions, deleted files, and a file changed on two machines.
