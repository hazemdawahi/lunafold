# Run a command on another machine

Start a command on your desktop or your server, with your files as they are now. You don't push or copy anything first.

## Start it

1. In a terminal, go to the project's folder in your synced folder.
2. Name the machine, which has to be on, and put your command after `--`.

   ```sh
   lunafold run gpu-box -- npm test
   ```

3. Lunafold brings the latest files there first. You can close this computer when `lunafold jobs` says so.

`lunafold machines` lists the names. Put a name with a space in quotes, such as `"My PC"`. Nothing installs your packages
there by itself, so on a new machine put that in front, all in quotes: `lunafold run gpu-box -- "npm ci && npm test"`.

## Look at it later

```sh
lunafold jobs
lunafold jobs read "npm test"
```

The first line lists your jobs of the last 7 days, on all machines. The second one shows what a job printed. To end one, run
`lunafold jobs stop "npm test"`. Its name is the start of its command: `npm ci && npm test` is called `npm ci`.

## Get the results

What a command writes comes into your folder like any other change. A folder that Git ignores comes only when you name it:

```sh
lunafold run "My PC" --results checkpoints/ -- python train.py
```

It comes to all your computers when the command has ended, also when it failed. Name up to 8 files or folders. Did you
forget it? `lunafold run "My PC" --results checkpoints/ -- echo` brings what's there.

**Look at `lunafold jobs` before you delete a server.** A result that your hub has no room for waits there, and is named. So is
a file that looks like a key. To bring that one, name the file itself, such as `--results out/gcp-key.json`.

## Ask your agent

Say "Run the tests on gpu-box" to Claude Code, Codex or any other agent. It types the same command, or uses
[Lunafold's MCP tools](https://lunafold-snowy.vercel.app/docs/your-agent.md), which you add with one line.

## Details

- **A job keeps the files it started with.** Later edits wait until it ends. For a dev server, put `--live` before the `--`.
- **It ends when its machine restarts,** and nobody starts it again, so save checkpoints. After that, a Mac or a PC syncs and
  takes commands only once somebody signs in there.
- **It pauses while its machine sleeps.** A closed laptop sleeps, a server doesn't.
- **On your own computer** it runs with your rights. `lunafold jobs off` there stops other machines from starting any.
- **On a Windows PC** it runs in cmd.exe: type `python`, not `python3`, and use double quotes.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): which files the other machine has.
- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): what a command can do there.
