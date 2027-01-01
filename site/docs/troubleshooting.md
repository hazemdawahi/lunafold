# Fix a problem

Two commands tell you what's wrong. The first names what doesn't sync, and why. The second checks this computer, with a fix under
each failed check.

```sh
lunafold status
lunafold doctor
```

If your terminal can't find `lunafold`, open a new one, or use `~/.lunafold/bin/lunafold`, on Windows in PowerShell.

## Something doesn't sync

| `lunafold status` says | Do this |
| --- | --- |
| Not connected | Check your internet. Lunafold tries again by itself, and your changes wait here |
| Your hub rests: Cloudflare's limit for today is reached | Wait until the time it names. Nothing is lost, and nothing is billed |
| Your hub is full | Don't delete files: that frees no space for 30 days. [Get more storage](https://lunafold-snowy.vercel.app/docs/costs.md#if-you-run-out-of-space) |
| The disk is full | Free some space on this machine. The files come by themselves |
| The folder ~/dev is missing | Connect its disk, or put the folder back. Don't run `lunafold sync rescan` before: the missing files can then count as deleted |
| A big delete waits | Read first which command keeps the files: [many files vanished](https://lunafold-snowy.vercel.app/docs/recovery.md#many-files-vanished-at-once) |
| A file has two versions | Compare both, keep one, and [delete the other](https://lunafold-snowy.vercel.app/docs/recovery.md#two-machines-changed-the-same-file) |
| Your hub sent changes that no machine of yours signed | They weren't used. Somebody may be in your Cloudflare account: change its password, and sign everybody else out there |

Do the same when your hub holds back the list of your machines, or a machine has newer files than your hub gave.
A file that isn't named there is probably left out on purpose, and exists only on its machine: [what syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md).

## A command doesn't start

`lunafold jobs` says what a command waits for. Common reasons:

- **The machine is off or asleep.** It must be running. If Lunafold said that nothing was started, wake it and try again.
- **The files are still syncing.** Keep this computer on until `lunafold jobs` says that you can close it.
- **A file is too big for your hub.** The answer names it. Leave it out with a line in `.lunafoldignore`.
- **Another command there keeps older files.** Stop it, or [start yours with `--older-files`](https://lunafold-snowy.vercel.app/docs/jobs.md#details).
- **You haven't approved the folder for a server.** Run `npx lunafold add user@server` again, and agree.
- **You haven't approved `.env` values for a server.** Click Lunafold's icon, or run `lunafold yes`.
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
