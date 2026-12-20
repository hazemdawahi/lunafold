# What syncs

> **Status.** Works today in the early version. The beta adds secrets for your servers, approved once.

Lunafold syncs your whole linked folder both ways, uncommitted work and `.git` included, with your `CLAUDE.md` files
and Claude's context. That folder is your workspace. Today it syncs between your Mac, your hub and your server, all
the time while a machine is connected. Your hub is the part of Lunafold in your own Cloudflare account. Changes you
make offline sync when the machine connects again.

## Both ways

- **Your files.** Every file in the folder, uncommitted and untracked files too, and the `.git` folder with its
  history. Empty folders, the executable bit and symlinks are kept, and a symlink is never followed.
- **Claude's project files:** `CLAUDE.md`, `CLAUDE.local.md`, the `.claude/` folder and `.mcp.json`, even when a
  `.gitignore` excludes them.
- **The conversation** of every session that works in the workspace: its transcript, compaction summaries, tool
  results, file checkpoints, and subagent and workflow files.
- **Claude's context:** project memory, agent memory, plans and task lists.

## From your computer to your server

- **Your Claude Code setup:** your global `CLAUDE.md`, settings with secrets removed, rules, skills, slash commands,
  agents, output styles, workflows, plugins and MCP server configuration.
- **Your tools.** The server installs your global npm packages from their list. It also runs a script you can
  write, `~/.lunafold/machine-setup.sh`, at every start.

When it sends your Claude Code setup to a server, Lunafold skips `.git` folders, Mac programs and files over 16 MiB.
A warning names them. What Claude changes in its own setup on a server stays there, and is replaced when your
computer's copy changes. Permission rules are the exception: see [Security](https://lunafold-snowy.vercel.app/docs/security.md).

## What is skipped

A skipped file stays on its machine: Lunafold neither uploads nor downloads it.

- **Files a `.gitignore` excludes,** in any folder, and files in `.git/info/exclude`. Your global gitignore does
  not count.
- **Caches and system files,** such as `node_modules/`, `.venv/`, `venv/`, `__pycache__/`, `.next/cache/`,
  `.DS_Store` and editor swap files.
- **Files a `.lunafoldignore` excludes.** It has the syntax of `.gitignore`, in any folder. A line that starts with
  `!` syncs a file again that a `.gitignore` excluded, unless the file's folder is excluded.
- **A file larger than 5 GiB.** Lunafold skips it and shows a warning.

```gitignore
# skip this folder
data/raw/
# sync this file again
!notes.log
```

Because caches are skipped, a server starts without your `node_modules/` or your virtual environment. Install them
there again, for example by asking Claude in a session on the server.

## What never syncs

- **Your logins:** Claude, Cloudflare and SSH. Each machine signs in on its own and keeps its own Lunafold token.
- **Secret files,** in every folder, and your hub refuses them too. They include `.env` and `.env.*` but not
  `.env.example`, `.env.sample` or `.env.template`. Keys such as `*.pem` and `id_rsa*`, credential files such as
  `.npmrc` and `credentials.json`, and folders such as `.aws/` and `.ssh/` never sync either.
- **Git hooks:** the folder `.git/hooks/`.
- **Secrets in your settings.** Before upload, Lunafold removes each `env` entry that looks like a secret from your
  Claude Code settings and your MCP servers. A project's `.claude/settings.json` or `.claude/settings.local.json`
  that holds one stays on its machine, and you get a warning.

## Allow a secret file

Run this on your computer, with your workspace's name and the file's pattern in `.gitignore` syntax. `spaces` is the
command's word for workspaces. The command lists the files that match and asks first. `--yes` answers yes for you.

```sh
# allow .env.local in my-app
lunafold spaces allow-secret \
  my-app .env.local
```

The workspace's id works too: `lunafold status` prints it, and it starts with `spc_`. An allowed file goes to your
computers only, never to a server. With one Mac today, it goes only to your hub, with its file history. So today no
`.env` value reaches a server.

## Secrets in a conversation

A conversation syncs as it is, because resuming a session needs the exact transcript. So a secret that Claude
printed, for example with `cat .env`, syncs with it. To erase a file that synced by mistake, with all its history,
delete it, then choose Erase for it under Recently deleted, in the web app.

## In the beta

- **More machines.** Several computers and servers. A change to your Claude Code setup on any computer reaches your
  other computers, merged.
- **Every session on every machine.** Every session syncs, not only recent ones: recent sessions at once, older ones
  in the background, newest first and within the daily limits. The setting "Recent sessions" goes away.
- **Your tools on a new computer.** A new computer is offered your global npm packages, your own setup script and
  the project's setup steps, as a server is. Lunafold asks before it installs anything, and says what cannot run
  there.
- **Many projects, one folder.** A server gets only the projects you use there, with the `CLAUDE.md` files above
  them: [Projects and parallel sessions (beta)](https://lunafold-snowy.vercel.app/docs/projects.md).
- **Large data stays put.** Datasets and model weights sync only when you allow their folder.
- **Secrets for a server.** When a project runs on a server, Claude finds the values it needs, and you approve them
  once for that server. Or you turn on full auto, a setting in which nothing asks you, off by default. The values
  go to that server only, sealed: your hub stores them but cannot read them.
- **Made on the server.** Claude installs the dependencies there. A database it starts there gets its own password
  and port, written only into that server's copy of `.env`.
- **What is missing.** The web app and the terminal list the values a machine still lacks. The web app also shows
  what is synced, what is skipped, and why.

## Details

- **Older sessions.** Sessions you used in the last 14 days sync at once. An older one uploads when it is needed, if
  the computer that has it is online. The setting "Recent sessions" in the web app changes the 14 days.
- **Files that stay on each machine:** Claude Code's caches, shell snapshots, IDE files, telemetry, and every file
  that Lunafold does not know.
- **Before upload,** each machine replaces its own Lunafold token and Claude sign-in in the conversation with
  placeholders. The web app shows text that looks like a known secret as `[redacted:...]`.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): where each login and token is kept.
- [Reliability and known gaps](https://lunafold-snowy.vercel.app/docs/reliability.md): what happens when two machines change one file.
