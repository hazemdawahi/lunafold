# Commands

Most days you need three: `lunafold run`, `lunafold jobs` and `lunafold status`.

## Every day

| Command | What it does |
| --- | --- |
| `lunafold run <machine> -- <command>` | Starts a command on another machine, in this project. Before the `--` you can add `--results <path>`, `--live` or `--without-env` |
| `lunafold jobs` | Your jobs on all machines. `read <name>` shows what one printed, `stop <name>` ends it |
| `lunafold status` | Says if your folder is in sync. If not, it names what waits, and why. `--watch` prints each change |
| `lunafold history <path>` | The older versions of a file, or what changed in a folder |
| `lunafold restore <path> [version]` | Brings a version back, or a deleted file or folder |

## Your machines

| Command | What it does |
| --- | --- |
| `npx lunafold` | Sets up this computer, updates it, or goes on where setup stopped. `init` and `join` are older names for it |
| `npx lunafold add user@server` | Connects a server over SSH. Did it stop half way? Run it again |
| `lunafold machines` | Lists your machines, with their CPU, memory, disk and graphics card |
| `lunafold remove <name>` | Removes a machine. The files it has stay on it |
| `lunafold yes` | Shows what waits for your yes. `--new-code` makes a new recovery code |
| `lunafold open` | Opens your hub's page in your browser, with your machines and jobs. `--new` lets in a browser that is new there |
| `lunafold jobs off`, `lunafold jobs on` | Stops other machines from starting commands on this computer, or allows it again |
| `npx lunafold uninstall` | Takes Lunafold off this computer. Your folder and your hub stay |

## Sync

| Command | What it does |
| --- | --- |
| `lunafold projects` | Your projects. `--keep-here <name>` keeps one on this computer only, `--sync-again <name>` ends that |
| `lunafold sync pause`, `lunafold sync resume` | Pauses sync on this computer for 2 hours, or as long as you say, such as `--for 30m` |
| `lunafold sync flush`, `lunafold sync rescan` | Sends your changes now, or looks at the whole folder again |
| `lunafold sync confirm` | After a big delete: **deletes the files on all your machines** |
| `lunafold sync reject` | After a big delete: keeps the files, and brings them back |
| `lunafold review` | Shows changes from a server that could run a program here. You accept or reject each one |
| `lunafold values bring` | Brings your `.env` values to a computer that a company manages |

## When something is wrong

| Command | What it does |
| --- | --- |
| `lunafold doctor` | Checks this computer, and prints a fix under each failed check |
| `lunafold daemon stop`, `lunafold daemon start` | Stops Lunafold on this computer, or starts it again |
| `lunafold version`, `lunafold help` | The version, or every command |

## Details

For a script, add `--json` to `status`, `jobs`, `machines`, `projects`, `history`, `restore`, `doctor` or `version`. Exit codes:
0 when it works, 1 when it fails, 2 on wrong usage.

`lunafold run` ends with 0 as soon as your command runs there. It doesn't pass on the command's own exit code.

## Next

- [Run a command on another machine](https://lunafold-snowy.vercel.app/docs/jobs.md): `lunafold run`, step by step.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to do when a check fails.
