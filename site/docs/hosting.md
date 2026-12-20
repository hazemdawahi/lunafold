# What it costs

> **Status.** Works today in the early version. The beta adds stopping a server and a storage warning.

Lunafold is free: you pay your server's provider, Cloudflare for your hub, and Anthropic for Claude on your server.
Lunafold has no server of its own. Your hub is the part of Lunafold that runs in your own Cloudflare account.

## Who bills what

| What | Who bills it |
| --- | --- |
| Your server | Its provider, for as long as the server exists, whether Lunafold uses it or not |
| Your hub and its storage | Cloudflare. The free plan has daily limits, and the first 10 GB of storage are free |
| Claude on your server | Anthropic, through the API key you gave that server |
| Claude on your computer | Anthropic, through that computer's own Claude sign-in |

Your hub keeps your files, `CLAUDE.md` files, the conversation, Claude's context and the file history in R2,
Cloudflare's file storage. Today your server is always on: Lunafold never starts or stops it.

## Stay inside Cloudflare's free plan

Setup asks whether your Cloudflare account has the Workers Free or Paid plan. On the Free plan:

- **Past the daily limits, sync stops until 00:00 UTC,** and nothing is billed. Your hub refuses changes with
  `platform_quota_exceeded`, and your files wait on your machines. A handoff then can hang, or continue without the
  latest conversation. The web app warns you when the limit is near.
- **A first sync of about 100,000 files** fits in one day. A larger one goes on the next day.
- **Keep free disk space on every machine.** A machine with a full disk asks your hub for the same data again and
  again, and can use up a day's limit by itself.
- **Not measured yet:** whether a normal day of use stays inside the free limits.

The Workers Paid plan costs at least $5 a month, has no daily limits, and bills use past its included amounts.

Storage is free for the first 10 GB, then $0.015 per GB a month, and downloads cost nothing. From January 1, 2027,
new pay-as-you-go subscriptions pay $0.0185 per GB. Existing ones pay it from March 15, 2027. These are
Cloudflare's prices as of December 2026.

Your hub keeps the file history beside your files, so storage grows larger than your folder. Lunafold's storage
budget is 100 GiB by default, far more than the 10 GB that Cloudflare stores for free. Nothing warns you yet when
storage starts to bill, so check the stored size on the web app's **Status** tab. The Cloudflare dashboard shows
what R2 bills.

## The daily limit on API spending

By default, sessions on your server pause for the day after $25 of API spending. So they cannot spend without end
while you are away.

- **What counts:** the cost that Claude Code reports for replies on your server billed to an API key, per UTC day.
  It is Claude Code's own figure, not Anthropic's bill.
- **What does not count:** sessions on your computer, and a server signed in with a subscription token.
- **At the limit:** a running reply finishes. Then each session that needs your server pauses. In Auto mode, an
  awake computer runs it instead.
- **When it clears:** at 00:00 UTC, or when you raise the limit. In Laptop mode it never stops your sessions,
  because they run on your computer.
- **To change it:** set "API spend" in the web app's settings: whole dollars from 1 to 10,000, or 0 for no limit.

The web app shows today's API cost on your server. `lunafold machine` prints it once it is above $0.

```sh
# today's API cost on your server
lunafold machine
# run sessions on your computer
lunafold mode laptop
```

## Other limits

A limit in quotes is a setting in the web app. The web app asks for your passkey before you change one.

| Limit | Default | At the limit |
| --- | --- | --- |
| "Wait for an answer": a question or approval from Claude | 1 hour | It is cancelled, and the session waits for your next prompt |
| "Longest cloud turn": one reply on a server | 4 hours | The reply is cancelled |
| "Storage budget" | 100 GiB | A warning at 80%. At 100%, uploads from the web app, file apps and servers are refused, never from your computer |
| "Keep file history" | 30 days, at most 500 versions of a file | Older versions can no longer be restored |
| Uploads from the web app | 10 GiB a UTC day | More are refused until 00:00 UTC |
| Uploads through one app password | 5 GiB a UTC day | More are refused until 00:00 UTC |
| One upload from a file app | 8 MiB on Workers Free, 100 MB on Paid | A larger one fails |
| One file | 5 GiB | It does not sync, and a warning names it |

Today the web app cannot lower "Keep file history" when that would delete older versions. The setting "Machine run
time" does nothing for a server you connected.

## In the beta

- **Stop and start.** You can pause, stop and start any server you connected. Stop powers it off. Pause stops
  Lunafold's use of a server while it keeps running, so its provider's bill goes on.
- **What stopping saves.** Lunafold tells you whether stopping saves money at your provider. AWS and Google Cloud
  stop billing the computer, and Hetzner and DigitalOcean bill until you delete the server.
- **Your servers stay yours.** Lunafold never creates, resizes or deletes a server:
  [Manage your servers (beta)](https://lunafold-snowy.vercel.app/docs/manage-servers.md).
- **A storage warning** comes before your storage passes Cloudflare's free 10 GB.
- **A measured day.** The beta's release test measures whether a normal day of use stays inside the free limits.

## Details

Cloudflare's free allowances, as of December 2026. Check Cloudflare's pages for
[Workers](https://developers.cloudflare.com/workers/platform/limits/),
[Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/) and
[R2](https://developers.cloudflare.com/r2/pricing/) before you rely on them.

| What | Free | Past it |
| --- | --- | --- |
| Requests to your hub | 100,000 a day | They fail until 00:00 UTC, and nothing is billed |
| Requests to your hub's database, a Durable Object | 100,000 a day | They can fail until 00:00 UTC, and nothing is billed |
| Rows that this database writes | 100,000 a day | Your hub refuses changes until 00:00 UTC |
| R2 writes and lists (Class A) | 1 million a month | $4.50 per million |
| R2 reads (Class B) | 10 million a month | $0.36 per million |

## Next

- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when a session is paused.
- [Choose where sessions run](https://lunafold-snowy.vercel.app/docs/modes.md): keep sessions on your computer, so nothing is spent on a server.
