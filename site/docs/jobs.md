# Run a command on another machine

Start a command on your desktop or your server, with your files as they are now. No commit, no push, no copy.

## Start it

1. In a terminal, go to the project's folder in your synced folder.
2. Name the machine, and put your command after `--`:

   ```sh
   lunafold run gpu-box -- npm test
   ```

3. Lunafold brings the latest files there first. Then it says where the command runs, and when you can close this computer.

`lunafold machines` lists the names. Put a name with a space in quotes, such as `"My PC"`. Nothing installs your packages
there by itself, so on a new machine put that in front: `lunafold run gpu-box -- "npm ci && npm test"`.

## Look at it later

```sh
lunafold jobs
lunafold jobs read "npm test"
```

The first line lists your jobs on all machines. The second one shows what a job printed. To end one, run
`lunafold jobs stop "npm test"`. A job and its output are kept for 7 days.

## Get the results

What a command writes comes into your folder like any other change, unless `.gitignore` skips it. For a folder that Git
ignores, name it:

```sh
lunafold run "My PC" --results checkpoints/ -- python train.py
```

It comes home when the command has ended, also when it failed. Use `--results` once for each file or folder, up to 8 times.
Did you forget it? `lunafold run "My PC" --results checkpoints/ -- echo` brings what's there.

## Ask your agent

Say "Run the tests on gpu-box" to Claude Code, Codex or any other agent. It types the same command, or uses
[Lunafold's MCP tools](https://lunafold-snowy.vercel.app/docs/for-coding-agents.md#give-your-agent-the-tools).

## Details

- **A job keeps the files it started with.** Your later edits wait on that machine until it ends. A dev server that should
  see each edit needs `--live`, before the `--`.
- **It ends when its machine restarts,** and nobody starts it again. Let a long training save checkpoints.
- **It pauses while its machine sleeps.** A closed laptop sleeps, a server doesn't.
- **On your own computer** it runs with your rights. `lunafold jobs off` there stops other machines from starting any.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): which files the other machine has.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): what a command can do there.
