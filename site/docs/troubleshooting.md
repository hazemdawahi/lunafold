# Fix a problem

Two commands say what's wrong. The first one names what doesn't sync, and why. The second one checks this computer, with a fix
under each failed check.

```sh
lunafold status
lunafold doctor
```

Shell can't find `lunafold`? Open a new terminal, or use `~/.lunafold/bin/lunafold`, on Windows in PowerShell.

## Something doesn't sync

| `lunafold status` says | Do this |
| --- | --- |
| Your hub does not answer | Check your internet. Lunafold tries again by itself, and your changes wait here |
| Today's free limit is used up | Wait until midnight UTC. Nothing is lost, and nothing is billed |
| Your hub is full | Make room, or add a card: [Limits and costs](https://lunafold-snowy.vercel.app/docs/costs.md) |
| The disk is full | Free some space on this machine. The files come by themselves |
| The folder is missing | Connect its disk, or put the folder back. Don't run `lunafold sync rescan` before: the missing files can then count as deleted |
| Deletions wait for your answer | Read first which command keeps the files: [many files vanished](https://lunafold-snowy.vercel.app/docs/recovery.md#many-files-vanished-at-once) |
| Sync is paused | Run `lunafold sync resume` |
| Git is busy in a project | Let Git finish there, or close the program that holds it |

A file that isn't named there is probably left out on purpose, and exists only on its machine. [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md) has the
rules.

## A command doesn't start

`lunafold jobs` says what a command waits for. Common reasons:

- **The machine is off or asleep.** Did Lunafold say that nothing was started? Wake it, and run the command again.
- **The files aren't there yet.** Keep this computer on until Lunafold says that you can close it.
- **A server waits for your yes to the folder.** Run `npx lunafold add user@server` again, and agree.
- **A server waits for your yes to `.env` values.** Click Lunafold's icon, or run `lunafold yes`.
- **A tool or a package is missing there.** Install it [in front of your command](https://lunafold-snowy.vercel.app/docs/jobs.md#start-it).

## A server doesn't answer

Look on the server itself, with `sudo` if needed:

```sh
docker ps --filter name=lunafold-machine
docker logs --tail 100 lunafold-machine
```

If the container is gone, run `npx lunafold add user@server` again on your computer.

## Report a bug

Write [on GitHub](https://github.com/hazemdawahi/lunafold/issues). The log is `~/.lunafold/logs/daemon.log`. It has no keys in
it, but it can have names of files: read it before you share it.

## Next

- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): a file is wrong, deleted, or there twice.
- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): what each command does.
