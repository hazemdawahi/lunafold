# What syncs

> **Status.** Early version (0.1.3 for Macs, built from source): everything in the table on this page syncs between one Mac, your hub and one server, and the `.lunafoldignore` file and the command that allows a secret file work. Beta: the same sync between several computers and several servers, and large data files that stay where they are.

This page answers which files Lunafold copies between your machines, in which direction, and which files never
leave a machine.

Lunafold syncs more than your source code. Your `CLAUDE.md` files and Claude's context are synced too, so Claude
picks the conversation up on another machine where it was last saved. Syncing runs all the time while a machine is
connected, and changes you make offline sync when the machine reconnects.

The names on this page: a workspace is a folder you linked with Lunafold. A computer is a machine you work at, and
a server is a Linux machine with Docker that you connected. The hub is the part of Lunafold that runs in your own
Cloudflare account and stores what is synced.

## What syncs, and in which direction

| Direction | What | Details |
| --- | --- | --- |
| Both ways | Workspace files | Every file in the linked folder, uncommitted and untracked files too, and the `.git` folder with the repository's history. Empty folders, the executable bit and symlinks (kept as links, never followed) are kept. |
| Both ways | Project instructions | `CLAUDE.md`, `CLAUDE.local.md`, the `.claude/` folder and `.mcp.json` in the workspace. These files sync even when a `.gitignore` excludes them. |
| Both ways | The conversation | Every Claude Code session whose working folder is inside the workspace: the transcript with its compaction summaries, tool results and file checkpoints, then subagent and workflow files. |
| Both ways | Memory, plans and tasks | Claude's project memory, agent memory, plans and task lists. |
| From your main computer to your other machines | Your Claude Code setup | Your global `CLAUDE.md`, settings with secrets removed, rules, skills, slash commands, agents, output styles, workflows, plugins and MCP server configuration. |
| From your main computer to your server | Your tools | The list of your global npm packages, which the server installs, and your own script `~/.lunafold/machine-setup.sh`, which the server runs at every start. |

Your main computer is the one computer of the early version. Which computer is the main one when you have several is
being decided for the beta. What Claude changes in its own setup files on a server stays on that server, and is
replaced when your computer's copy changes.

Sessions that you used in the last 14 days sync right away. An older session is listed, and its conversation
uploads when the session is needed, as long as the computer that has the conversation is online.

## What is skipped

A skipped file stays on the machine where it is. Lunafold neither uploads nor downloads a skipped file.

- **Files your `.gitignore` excludes.** Every `.gitignore` in the workspace counts, and so does `.git/info/exclude`.
  Your global gitignore does not count.
- **Caches and system files.** For example `node_modules/`, `.venv/`, `venv/`, `__pycache__/`, `.next/cache/`,
  `.DS_Store` and editor swap files.
- **Anything a `.lunafoldignore` file excludes.** A `.lunafoldignore` file uses the syntax of `.gitignore` and can
  sit in any folder of the workspace. A line that starts with `!` syncs a file again that a `.gitignore` excluded.
  As in git, a file cannot be synced again while its parent folder is excluded.
- **A file larger than 5 GiB.** Lunafold skips the file and shows a warning.
- **Datasets and model weights (beta).** In the beta, large data files do not sync by default, and you allow a
  folder when you want its files synced.

```gitignore
# .lunafoldignore in the workspace root
# Do not sync this folder:
data/raw/
# Sync this file although a .gitignore line such as *.log excludes it:
!notes.log
```

Because caches are skipped, a server starts without your `node_modules/` or your virtual environment, and the
project's dependencies have to be installed on the server again. In the beta, Claude can install what your project
needs on a server, and the web app shows what is synced, what is skipped, and why.

## What never syncs

- **Logins.** Each machine keeps its own Claude sign-in. Claude Code's credentials and Lunafold's own tokens never
  sync.
- **Secret files in the workspace.** `.env` and `.env.*` (except `.env.example`, `.env.sample` and
  `.env.template`); key and certificate files such as `*.pem`, `*.key`, `*.p12`, `id_rsa*` and `id_ed25519*`;
  credential files such as `.npmrc`, `.netrc`, `.git-credentials`, `credentials.json` and `service-account*.json`;
  the folders `.aws/`, `.ssh/`, `.gnupg/`, `.kube/` and `.terraform/`; Terraform state and variables (`*.tfstate`,
  `*.tfvars`); and `secrets.yml`, `secrets.yaml` and `secrets.json`. The patterns match in every folder of the
  workspace, and the hub refuses these files too. The complete list is `NeverSyncedPatterns` in
  [`pathrules.go`](https://github.com/hazemdawahi/lunafold/blob/main/app/internal/contract/pathrules.go).
- **Git hooks.** The folder `.git/hooks/` never syncs.
- **Secrets inside settings.** Before upload, Lunafold removes every entry whose name or value looks like a secret
  from the `env` part of your Claude Code settings and from the `env` and headers of your MCP servers. A project's
  `.claude/settings.json` or `.claude/settings.local.json` is not uploaded while its `env` part holds such an entry,
  and Lunafold shows a warning. A hook or an MCP server that needs a removed value does not get it on a server.
- **Machine-local Claude Code files.** Caches, shell snapshots, IDE files, telemetry, and every file that Lunafold
  does not know.

## Allow a secret file

To sync a file from the never-synced list anyway, run this command on your computer:

```sh
# form: lunafold spaces allow-secret <workspace> <pattern> [--yes]
lunafold spaces allow-secret my-app .env.local
```

`my-app` stands for your workspace's name. The workspace's id works too: `lunafold status` prints the id, which
starts with `spc_`. The pattern is one line in `.gitignore` syntax. The command lists the files that match and asks
before the command changes anything, and `--yes` answers yes. An allowed file is stored in your hub and written to
your computers only, never to a server. So today Lunafold brings no `.env` value to a server, and a session there
runs without that file.

## Secrets and the environment on a server (beta)

- **Claude finds what a server needs, you approve once.** When it prepares a project on a server, Claude works out
  which values the project needs, and your phone asks once for that project and server. The values go to that
  server only, sealed so that the hub stores bytes it cannot read. With full auto on, they go without asking.
- **Made on the server.** Claude installs the project's dependencies there, and a database it starts there gets
  its own password and port. Those go into that server's copy of `.env` only: your computer's file never changes.
- **What is missing.** The web app and the terminal list the values a machine still lacks.

## Secrets inside a conversation

A conversation can contain a secret that Claude displayed, for example the output of `cat .env`. The transcript
syncs as it is, because resuming a session needs the exact transcript. Two things limit the exposure:

- Each machine replaces its own secrets (its Lunafold token and its Claude sign-in) with placeholders before upload.
- The chat that the web app shows is redacted before the chat leaves the machine. Text that matches a known secret
  pattern becomes `[redacted:...]`, and a tool call on a never-synced file shows `[never-synced file]`.

A file that synced by mistake can be erased from your hub together with its whole history: delete the file, then
erase the file in the web app's list of recently deleted files.

## Next

- [Reliability](https://lunafold-snowy.vercel.app/docs/reliability.md): what is proven when two machines change the same file, and the known gaps.
- [Security](https://lunafold-snowy.vercel.app/docs/security.md): where each login and token is kept.
