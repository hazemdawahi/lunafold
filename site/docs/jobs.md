# Run a command on another machine

Start a command on your desktop or your server, with your files as they are now. You don't push or copy anything first.

## Start it

1. In a terminal, go to the project's folder in your synced folder.
2. Name the machine, and put your command after `--`. The machine has to be on.

   ```sh
   lunafold run gpu-box -- npm test
   ```

3. Lunafold brings the latest files there first. Then it says where the command runs, and when you can close this computer.

`lunafold machines` lists the names. Put a name with a space in quotes, such as `"My PC"`. Nothing installs your packages
there by itself, so on a new machine put that in front, all in quotes: `lunafold run gpu-box -- "npm ci && npm test"`.

## Look at it later

```sh
lunafold jobs
lunafold jobs read "npm test"
```

The first line lists your jobs on all machines. The second one shows what a job printed. To end one, run
`lunafold jobs stop "npm test"`. A job and its output are kept for 7 days. Its name is the start of its command, as
`lunafold jobs` shows it: `npm ci && npm test` is called `npm ci`.

## Get the results

What a command writes comes into your folder like any other change, unless `.gitignore` skips it. For a folder that Git
ignores, name it:

```sh
lunafold run "My PC" --results checkpoints/ -- python train.py
```

It comes to all your computers when the command has ended, also when it failed, and takes room in your hub. Name up to 8
files or folders, each with its own `--results`. [Files that hold keys](https://lunafold-snowy.vercel.app/docs/what-syncs.md#what-stays-where-it-is) stay there.
Did you forget it? `lunafold run "My PC" --results checkpoints/ -- echo` brings what's there.

## Ask your agent

Say "Run the tests on gpu-box" to Claude Code, Codex or any other agent. It types the same command, or uses
[Lunafold's MCP tools](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md#give-your-agent-the-tools).

## Details

- **A job keeps the files it started with.** Your later edits wait on that machine until it ends. A dev server that should
  see each edit needs `--live`, before the `--`.
- **It ends when its machine restarts,** also for an update at night. Nobody starts it again, so save checkpoints.
- **It pauses while its machine sleeps.** A closed laptop sleeps, a server doesn't.
- **On your own computer** it runs with your rights. `lunafold jobs off` there stops other machines from starting any.
- **On a Windows PC** it runs in cmd.exe: type `python`, not `python3`, and use double quotes.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): which files the other machine has.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): what a command can do there.
