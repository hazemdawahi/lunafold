# Fix a problem

Run `lunafold doctor` first: it checks your Mac and prints a fix under each failed check. Shell can't find it? Open a
new terminal, or use `~/.lunafold/bin/lunafold`.

```sh
lunafold doctor
```

## A session is paused

The web app says why. Fix the cause, then tap **Retry**.

| The web app says | Do this |
| --- | --- |
| "Laptop mode: waiting for your laptop to wake up." | Wake your Mac, or pick **Auto** under Where sessions run, on the web app's **Status** tab |
| "No cloud machine is set up." | Pick **Laptop** under Where sessions run, on the web app's **Status** tab |
| "Your own machine is not connected." | Check your server, as below |
| "The runner has no Claude credential." or "Claude rejected the credential." | Run `lunafold agent auth set --ssh user@host --now` |
| "Today's cloud budget is used up" | Wait until midnight UTC, or raise **API spend** in the web app's settings |
| "The folder is too large for the cloud machine's disk." | Free space on the server: the folder may fill 40% of its free disk |

To check your server, run `lunafold machine` on your Mac. If it's offline, look on the server, with `sudo` if needed:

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
- In a company network that inspects connections: run `lunafold daemon stop`, then `lunafold daemon start`.

## You can't sign in

On a signed-in phone, choose **Get a setup link** under **Passkeys**. Lost every passkey? See [Security](https://lunafold-snowy.vercel.app/docs/security.md).

## Report a bug

Your Mac's log is `~/.lunafold/logs/daemon.log`. It holds no prompts or tokens, but read it before you share it.

## Next

- [Try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md): today's rules, and how to repair setup.
