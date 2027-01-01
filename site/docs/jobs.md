# Run a command on another machine

Run tests on your server or use your desktop GPU, with your files as they are now. There's nothing to push or copy first.

## Start it

1. In a terminal, go to your project in the synced folder. Type the machine's name, then your command after `--`:

   ```sh
   lunafold run gpu-box -- npm test
   ```

2. Lunafold syncs the latest files there first. Once it prints "You can close this computer.", the job goes on even with the
   laptop closed. The remote machine must be running, and stay on.

`lunafold machines` lists the names. Put a name with a space in quotes, such as `"My PC"`. Packages don't sync, so on a new machine,
install them first, all in quotes: `lunafold run gpu-box -- "npm ci && npm test"`.

## Look at it later

```sh
lunafold jobs
lunafold jobs read "npm test"
```

They list your jobs of the last 7 days on all machines, and show what one printed. To end one, type `lunafold jobs stop "npm test"`.
A job is named by the start of its command. Python shows its output late, so type `python -u train.py`.

## Get the results

Results sync back automatically, like any other change. A folder that Git ignores syncs back only when you name it:

```sh
lunafold run "My PC" --results checkpoints/ -- python train.py
```

It syncs to all your computers when the command ends, even if it failed. That happens once: what you change in it later stays on
that computer. You can name up to 8 files or folders. If you forgot, run the line again with `echo` as the command.

**Check `lunafold jobs` before you delete a server.** It names results that wait there because your hub is full, and files with a
key in them. To get a file with a key in it, name the file itself. One with a key's name, such as `credentials.json`, never syncs.

## Ask your agent

Tell your agent "Run the tests on gpu-box". It types the same command, or uses [Lunafold's MCP tools](https://lunafold-snowy.vercel.app/docs/your-agent.md).

## Details

- **A job keeps the files it started with.** Later edits wait until it ends. While edits wait, no second command starts in that project.
  Stop the first one, or add `--older-files` to run without the edits. `--live` lets edits in at once, for a dev server.
- **It ends when its machine restarts,** and doesn't start again by itself, so save checkpoints. On Windows, signing out ends it
  too. On a Linux computer, the last log-out does, unless you ran `loginctl enable-linger`.
- **A computer that's plugged in stays awake for a job,** unless its lid is closed. A sleeping computer can't start one, so set your
  PC to never sleep while it's plugged in. After a restart, somebody has to sign in first.
- **On your own computer** it runs with your rights. `lunafold jobs off` there stops your other computers from starting any.
- **On a Windows PC** it runs in cmd.exe: type `python`, not `python3`, and use double quotes.

## Next

- [Connect a server](https://lunafold-snowy.vercel.app/docs/servers.md): what a command can do there.
