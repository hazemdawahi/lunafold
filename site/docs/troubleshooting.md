# Fix a problem

Run `lunafold doctor` first: it checks your computer and prints a fix under each failed check. Shell can't find it?
Open a new terminal, or use `~/.lunafold/bin/lunafold`. On a new computer, `lunafold back` names what waits, and its
fix. No room? Finder also counts what macOS can delete.

```sh
lunafold doctor
```

## A session is paused

The web app says why, with the names of your machine and your folder. Fix the cause. If you see **Retry**, tap it.

| The web app says | Do this |
| --- | --- |
| "MacBook Air is asleep. This session waits." | Wake it: the session goes on by itself. Or tap **Continue on** your server. A Windows PC that sleeps can show as offline |
| "gpu-box is offline." | Check your server, as below |
| "gpu-box is off. This session waits." | Tap **Start** on the server's page, or write a message and tap **Start and send** |
| "Claude is not signed in on gpu-box." or "Claude's sign-in on gpu-box was refused." | For a server, run `lunafold agent login claude --on user@host` on your computer. On a computer, run `claude` there. Other agents: **Sign in** under **Agents** |
| "Anthropic refused the API key on gpu-box." | Run `lunafold agent auth set --ssh user@host --now` on your computer, and paste a new key |
| "Today's limit on servers is used up." | Wait until midnight UTC, or raise **API spend** on **Machines**, under **Daily limits** |
| "The folder is too big for gpu-box's disk." | Free up disk space on the server: your folder may use at most 40% of what's free |
| "Trust what is new in my-app?", with your folder's name | Read what it lists, then trust it with your face, fingerprint or screen lock |
| "First time on gpu-box" | Confirm, and your project gets its packages and `.env` values there. The other button starts without the values: the server's page can give them later |

No SSH to your server? Sign Claude in on the server itself: `docker exec -it lunafold-machine lunafold agent login claude`.

To check your server, run `lunafold machine` on your computer. Offline? Look on the server, with `sudo` if needed:

```sh
docker ps --filter name=lunafold-machine
docker logs --tail 100 lunafold-machine
docker exec lunafold-machine lunafold runner health
```

## Nothing syncs

Run `lunafold status`. It says what waits, and why:

- "your hub does not answer": wait, as Lunafold tries again. "Today's free limit" of Cloudflare ends at midnight UTC.
- "your hub is full": your newest work goes first. [What it costs](https://lunafold-snowy.vercel.app/docs/costs.md) says where the rest can go.
- "The folder ~/dev is missing.": put it back before you run `lunafold sync rescan`, which would delete its files.
- "75 deletions wait for your answer.": answer in the web app.
- "Sync is paused": it goes on at the time it says, or now with `lunafold sync resume`.
- On a company network that inspects connections, run `lunafold daemon stop`, then `lunafold daemon start`.

## You can't sign in

On a phone that's signed in, choose **Get a setup link** in the web app's settings, and open the link on the other
one. Can't sign in anywhere? [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md) has the way in.

## Report a bug

Your computer's log is `~/.lunafold/logs/daemon.log`. It holds no prompts or tokens, but read it before you share it.

## Next

- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): a machine is gone, or a file is wrong.
- [Commands](https://lunafold-snowy.vercel.app/docs/cli.md): what each command does.
