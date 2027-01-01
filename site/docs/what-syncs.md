# What syncs

Save a file on one machine, and it's on the others. A few kinds of files stay where they are, and this page names them.
What you change offline syncs when you're back online.

## What comes along

- **Your files,** of any kind. One can have up to 5 GB, if there's [room for it](https://lunafold-snowy.vercel.app/docs/costs.md). Git isn't needed.
- **Your unfinished work:** changes you didn't commit, and files that Git doesn't know yet.
- **Your Git repositories:** commits, branches, worktrees and submodules, also what you never pushed.
- **Your agent's files in a project,** such as `CLAUDE.md`, `.claude/` and `.mcp.json`, unless Git ignores them.

## What stays where it is

- **What Git is told to ignore,** in a `.gitignore` file. No Git? Then you probably have none. The
  [results of a job](https://lunafold-snowy.vercel.app/docs/jobs.md#get-the-results) come when you name them.
- **What each machine makes for itself,** such as `node_modules/`, `.venv/` and `__pycache__/`, and an editor's own `*.swp` and `*~` files.
- **Files that hold keys,** by their name, such as `*.pem`, `*.key`, `credentials.json` and `*.tfstate`. `.env` files
  have [their own way](https://lunafold-snowy.vercel.app/docs/env-files.md). Did you commit such a file? On your other machines, Git calls it deleted. Don't commit that.
- **Databases in use.** An open SQLite file waits until its program closes it. The folder of a database server, such as
  Postgres, never syncs: save a dump in your folder instead.
- **What a link leads to,** when that's outside your folder. Only the link syncs.
- **Git hooks,** because they run programs. Sockets and pipes stay too: they aren't files.
- **What your agent keeps in your home folder:** its settings, sign-in and conversations.

**What stays here has no second copy.** Back it up yourself. `lunafold status` names files that hold keys, are too big or have
no room. Is a `.key` file just a Keynote talk? The status prints the command that lets it go to your computers.

**A key inside any other file goes along,** to your hub and every server. Two examples are a token in `.mcp.json` and one in the
address of a Git remote. `lunafold status` names such a file. Keep keys in `.env` files.

## Skip more, or less

Add a `.lunafoldignore` file. It works like `.gitignore`, and a `!` line syncs a file that `.gitignore` skips:

```text
# stays on this machine
exports/
# syncs all the same
!notes.local.md
```

**A new line takes nothing back.** Your hub and your other machines keep the copy they have. What you change after that has no
second copy. Your global gitignore doesn't count.

## Keep a project private

A private project stays on this computer. **What you change in it has no second copy and no older versions, so back it up
yourself.** Name it before the first sync, when setup asks, or at any time:

```sh
lunafold projects --keep-here diary
```

Copies that other machines have already stay there, and so does the one in your hub. They only stop syncing. A server that you
add later never gets its files, but can see its name. To sync it again, use `--sync-again` with its name: every machine gets it whole.

## Next

- [Get a file back](https://lunafold-snowy.vercel.app/docs/recovery.md): older versions, deleted files, and a file changed on two machines.
