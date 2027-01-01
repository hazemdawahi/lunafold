# Run a command on another machine

Start a command on your desktop or your server, with your files as they are now. You don't push or copy anything first.

## Start it

1. In a terminal, go to the project's folder in your synced folder. Name the machine, which has to be on, and put your command
   after `--`:

   ```sh
   lunafold run gpu-box -- npm test
   ```

2. Lunafold brings the latest files there first. Wait until it prints "You can close this computer."

`lunafold machines` lists the names. Put a name with a space in quotes, such as `"My PC"`. Nothing installs your packages
there, so on a new machine put that in front, all in quotes: `lunafold run gpu-box -- "npm ci && npm test"`.

## Look at it later

```sh
lunafold jobs
lunafold jobs read "npm test"
```

They list your jobs of the last 7 days on all machines, and show what one printed. To end one, type `lunafold jobs stop "npm test"`.
A job is named by the start of its command. Python shows its output late, so type `python -u train.py`.

## Get the results

What a command writes comes into your folder like any other change. A folder that Git ignores comes only when you name it:

```sh
lunafold run "My PC" --results checkpoints/ -- python train.py
```

It comes to all your computers when the command has ended, also when it failed. It comes once: what you change in it later
stays on that computer. Name up to 8 files or folders. Did you forget it? Run the line again with `echo` as the command.

**Look at `lunafold jobs` before you delete a server.** A result that your hub has no room for waits there, and is named. So is
a file with a key in it: to bring it, name the file itself. One with a key's name, such as `credentials.json`, never comes.

## Ask your agent

Tell your agent "Run the tests on gpu-box". It types the same command, or uses [Lunafold's MCP tools](https://lunafold-snowy.vercel.app/docs/your-agent.md).

## Details

- **A job keeps the files it started with.** Later edits wait until it ends, and then a second command in that project doesn't
  start. Stop the first one, or add `--older-files` to run without the edits. `--live` lets edits in at once, for a dev server.
- **It ends when its machine restarts,** and nobody starts it again, so save checkpoints. Signing out ends it too on Windows, and
  the last log-out on a Linux computer, unless you ran `loginctl enable-linger`.
- **A computer that's plugged in stays awake for a job,** unless its lid is closed. One that sleeps takes no command, so set your
  PC to never sleep while it's plugged in. After a restart, somebody has to sign in first.
- **On your own computer** it runs with your rights. `lunafold jobs off` there stops other machines from starting any.
- **On a Windows PC** it runs in cmd.exe: type `python`, not `python3`, and use double quotes.

## Next

- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): what a command can do there.
