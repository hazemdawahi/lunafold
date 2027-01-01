# Commands

Most days you need three: `lunafold run`, `lunafold jobs` and `lunafold status`.

## Every day

| Command | What it does |
| --- | --- |
| `lunafold run <machine> -- <command>` | Starts a command on another machine, in this project. Before the `--` you can add `--results <path>`, `--live`, `--without-env` or `--older-files` |
| `lunafold jobs` | Your jobs on all machines. `read <name>` shows what one printed, `stop <name>` ends it |
| `lunafold status` | Shows whether your folder is in sync. If not, it names what waits, and why. `--watch` prints each change |
| `lunafold history [path]` | What changed lately in this folder, or the older versions of a file. `--all` lists everything |
| `lunafold restore <path> [version]` | Brings a version back, or a deleted file or folder. `--yes` skips the question |

## Your machines

| Command | What it does |
| --- | --- |
| `npx lunafold` | Sets up this computer, updates it, or goes on where setup stopped. `init` and `join` are older names for it |
| `npx lunafold add user@server` | Connects a server over SSH. If it stops halfway, run it again |
| `lunafold machines` | Lists your machines, with their CPU, memory, disk and graphics card |
| `lunafold remove <name>` | Removes a machine. The files it has stay on it |
| `lunafold yes` | Shows what waits for your approval. `--new-code` makes a new recovery code, `--new-key` a new Lunafold password or passkey |
| `lunafold open` | Opens your hub's page in your browser, with your machines and jobs. `--new` lets in a browser that is new there |
| `lunafold jobs off`, `lunafold jobs on` | Stops your other computers from starting commands on this one, or allows it again |
| `npx lunafold uninstall` | Takes Lunafold off this computer. Your folder and your hub stay |

## Sync

| Command | What it does |
| --- | --- |
| `lunafold projects` | Your projects. `--keep-here <name>` keeps one on this computer only, `--sync-again <name>` ends that |
| `lunafold sync pause`, `lunafold sync resume` | Pauses sync on this computer for 2 hours, or as long as you say, up to 24, such as `--for 30m` |
| `lunafold sync flush`, `lunafold sync rescan` | Sends your changes now, or looks at the whole folder again |
| `lunafold sync confirm` | After a big delete: **deletes the files on all your machines**. After many changes by a server: takes them |
| `lunafold sync reject` | Brings the deleted files back, or keeps your text instead of the server's changes |
| `lunafold review` | Shows changes from a server that could run a program here. You accept or reject each one |
| `lunafold values allow <server>` | Lets a server use your `.env` values. `take-back <server>` ends that |
| `lunafold values bring` | Brings your `.env` values to a computer that a company manages |

## When something is wrong

| Command | What it does |
| --- | --- |
| `lunafold doctor` | Checks this computer, and prints a fix under each failed check |
| `lunafold daemon stop`, `lunafold daemon start` | Stops Lunafold on this computer, or starts it again |
| `lunafold version`, `lunafold help` | The version, or the commands you need. `help --all` lists every command |

## Details

For a script, add `--json` to `status`, `jobs`, `machines`, `projects`, `history`, `restore`, `doctor` or `version`. Exit codes:
0 when it works, 1 when it fails, 2 on wrong usage. `npx lunafold` also ends with 2 when it needs a person.

`lunafold run` doesn't wait for the end. It returns 1 if your command doesn't start or fails in its first 10 seconds, else 0.
With `--without-env` it starts without your `.env` values, with `--older-files` without [edits that still wait](https://lunafold-snowy.vercel.app/docs/jobs.md#details).

## Next

- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): `lunafold run`, step by step.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to do when a check fails.
