# Fix a problem

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Run `lunafold doctor` first: it checks your computer and prints a fix under each failed check. Shell can't find it?
Open a new terminal, or use `~/.lunafold/bin/lunafold`.

```sh
lunafold doctor
```

## A session is paused

The web app says why. Fix the cause, then tap **Retry**.

| The web app says | Do this |
| --- | --- |
| "Your own machine is not connected." | Check your server, as below |
| "Claude is not signed in" or "Claude could not sign in" on this session's machine | For a server, run `lunafold agent login claude --on user@host` on your computer. On a computer, run `claude` there |
| "Anthropic refused the API key on this session's machine." | Run `lunafold agent auth set --ssh user@host --now` on your computer, and paste a new key |
| "Today's cloud budget is used up" | Wait until midnight UTC, or raise **API spend** in the web app's settings |
| "The folder is too large for the cloud machine's disk." | Free up disk space on the server: your folder may use at most 40% of what's free |
| "Trust what is new in my-app?", with your folder's name | Read what it lists, then tap **Trust with passkey** |

No SSH to your server? Sign Claude in on the server itself: `docker exec -it lunafold-machine lunafold agent login claude`.

To check your server, run `lunafold machine` on your computer. If it's offline, look on the server, with `sudo` if
needed:

```sh
docker ps --filter name=lunafold-machine
docker logs --tail 100 lunafold-machine
docker exec lunafold-machine lunafold runner health
```

## Nothing syncs

Open the file in the web app: it shows what your hub holds. Then check `lunafold status`:

- `error`: wait, as Lunafold retries. Past Cloudflare's free daily limit, sync waits until midnight UTC.
- `root_missing`: your folder is missing or empty. Put it back before you run `lunafold sync rescan`, or the rescan
  deletes its files.
- `deletes held`: a big delete waits for your OK in the web app.
- `idle`, but nothing moves: run `lunafold sync resume`, then `lunafold sync flush`.
- On a company network, restart Lunafold: run `lunafold daemon stop`, then `lunafold daemon start`. Some of these
  networks inspect connections, and that can stop the sync.

## You can't sign in

On a phone that's signed in, choose **Get a setup link** in the web app's settings, and open the link on the other
one. Can't sign in anywhere? See [Security](https://lunafold-snowy.vercel.app/docs/security.md).

## Report a bug

Your computer's log is `~/.lunafold/logs/daemon.log`. It holds no prompts or tokens, but read it before you share it.

## Next

- [Security](https://lunafold-snowy.vercel.app/docs/security.md): get back in, or end a lost machine's access.
- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): every command and what it does.
