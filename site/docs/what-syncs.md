# What syncs

Save a file on one machine, and it's on the others. Changes you make offline sync later. A few kinds of files don't sync.

## Synced

- **Your files,** of any kind. Each can be up to 5 GB, if there's [room for it](https://lunafold-snowy.vercel.app/docs/costs.md). You don't need Git.
- **Your unfinished work:** changes you didn't commit, and files that Git doesn't track yet.
- **Your Git repositories:** commits, branches, worktrees and submodules, even unpushed. Keep using Git for your history and team.
- **Your agent's files in a project,** such as `CLAUDE.md`, `.claude/` and `.mcp.json`, unless Git ignores them.

## Not synced

- **What Git ignores,** in a `.gitignore` file. Without Git, you probably have none. The
  [results of a job](https://lunafold-snowy.vercel.app/docs/jobs.md#get-the-results) sync back when you name them.
- **What each machine makes for itself,** such as `node_modules/`, `.venv/`, `__pycache__/`, and an editor's `*.swp` and `*~`.
  Install packages on each machine.
- **Files that hold keys,** by their name, such as `*.pem`, `*.key`, `credentials.json` and `*.tfstate`. If you committed
  one, every machine has it as Git has it. `.env` files have [their own way](https://lunafold-snowy.vercel.app/docs/env-files.md).
- **Databases in use.** An open SQLite file waits until its program closes it. The folder of a database server, such as Postgres,
  never syncs: save a dump instead.
- **What a link points to,** if that's outside your folder. Only the link syncs.
- **Git hooks,** because they run programs. Sockets and pipes don't sync either.
- **What your agent keeps in your home folder:** its settings, sign-in and conversations.

**These files have no second copy.** You copy them and back them up yourself. `lunafold status` names files that hold keys, are too
big or don't fit. If a `.key` file is just a Keynote talk, it prints the command that syncs it to your computers.

**A key inside any other file does sync,** to your hub and every server. Only `.mcp.json`, your agent's settings and the address of a
Git remote are searched: `lunafold status` names a key there. Keep keys in `.env` files.

## Skip more, or less

Add a `.lunafoldignore` file. It works like `.gitignore`, and a `!` line syncs what `.gitignore` skips:

```text
# stays on this machine
exports/
# syncs all the same
!notes.local.md
```

**A new line doesn't remove copies** from your hub and your other machines. For that, delete the file first, and let that sync.
What you change after the new line has no second copy. Your global gitignore doesn't count.

## Keep a project private

A private project stays on this computer. **What you change in it has no second copy and no older versions, so back it up
yourself.** Name it before the first sync, when setup asks, or at any time:

```sh
lunafold projects --keep-here diary
```

Copies that are already on other machines and in your hub stay there. They just stop syncing. A server that you add later never gets
its files, but can see its name. To sync it again, use `--sync-again` with its name: every machine gets all of it.

## Next

- [Get a file back](https://lunafold-snowy.vercel.app/docs/recovery.md): older versions, deleted files, and a file changed on two machines.
