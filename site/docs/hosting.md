# Costs and limits

> **Status.** Early version (0.1.3 for Macs, built from source): every limit on this page is in the code, and the daily limit on API spending works. Beta: a warning before Cloudflare's free 10 GB of storage is used, pausing a server, and a test that a day of use stays inside Cloudflare's free limits.

This page answers what runs where, who bills you for it, what Cloudflare's free plan allows, and which limits stop
a surprise bill.

The names on this page: a computer is a machine you work at, a server is a Linux machine with Docker that you
connected, and a machine is either. The hub is the part of Lunafold that runs in your own Cloudflare account.

## What runs where

Lunafold is free and has no server of its own. You pay your own providers.

| Part | Where it runs | Who bills it |
| --- | --- | --- |
| The hub (the code calls it the router): a Cloudflare Worker, which is the hub's program, with a Durable Object, which is the hub's database. The hub also serves the web app | Your Cloudflare account | Cloudflare. Its free plan has daily limits, and past them sync stops until 00:00 UTC |
| Storage: an R2 bucket with your project files, your `CLAUDE.md` files, the conversation, Claude's context and the file history | Your Cloudflare account | Cloudflare. The first 10 GB are free |
| `lunafold daemon`, the background service | Each computer | Nobody |
| `lunafold runner`, in a Docker container | Each server | The server's provider |
| Claude Code | The machine a session runs on | Anthropic. On a server: the API key you gave that server. On your computer: that computer's own Claude sign-in |

## Your server

Your provider bills a server for as long as the server exists, whether Lunafold uses it or not. Lunafold never
creates, resizes, deletes or switches off a server, so Lunafold cannot run up a bill there. In the beta you can
pause a server. Pausing stops Lunafold's use of the server, and the provider's bill goes on (beta).

The early version can also create a machine at Fly.io, which Fly.io bills. That path is being switched off.

## Cloudflare's free limits

The numbers in this section are Cloudflare's at the time of writing, December 2026. Check Cloudflare's pages for
[Workers](https://developers.cloudflare.com/workers/platform/limits/),
[Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/) and
[R2](https://developers.cloudflare.com/r2/pricing/) before you rely on them.

| What | Free allowance | Past the allowance |
| --- | --- | --- |
| Requests to the Worker | 100,000 a day | Requests fail until 00:00 UTC. Nothing is billed |
| Requests to the Durable Object | 100,000 a day | Calls can fail until 00:00 UTC. Nothing is billed |
| Rows the Durable Object writes | 100,000 a day | Calls can fail until 00:00 UTC. Nothing is billed |
| R2 storage | 10 GB | Billed: $0.015 per GB a month |
| R2 Class A operations (writes and lists) | 1 million a month | Billed: $4.50 per million |
| R2 Class B operations (reads) | 10 million a month | Billed: $0.36 per million |

R2 has no fee for downloads. The storage price rises to $0.0185 per GB a month for pay-as-you-go subscriptions
started on or after January 1, 2027, and on March 15, 2027 for existing ones.

Setup asks which Workers plan your account has, Free or Paid. On the Free plan:

- The hub counts the rows it writes. At 80% of the day's allowance of rows the hub shows a warning. At 100% the hub
  refuses changes with the error `platform_quota_exceeded` and a retry time. The hub keeps answering reads, except a
  machine's download of small files, which is sent as a batch. The hub accepts changes again at 00:00 UTC. Your files
  stay on your machines meanwhile, and their changes sync afterwards.
- The hub is designed so that a first sync of about 100,000 files fits in one day's allowance of rows. A larger
  first sync can use the allowance up: the hub then refuses changes until 00:00 UTC, and the sync goes on afterwards.
  The Paid plan costs at least $5 a month, has no daily limits, and bills use past its included amounts.
- One WebDAV upload is at most 8 MiB. On the Paid plan one WebDAV upload is at most 100 MB.

Whether a normal day of use stays inside the free limits is not measured yet: that test is part of the beta's release
test (beta). One known gap can use up a day's limit by itself: a machine with a full disk asks the hub for the same
data again and again ([reliability](https://lunafold-snowy.vercel.app/docs/reliability.md#known-gaps)).

## Lunafold's own limits

A limit marked "setting" can be changed in the web app's settings, after a fresh passkey check.

| Limit | Default | What happens at the limit |
| --- | --- | --- |
| API spending on servers in one UTC day (setting `apiSpendDailyMaxUsd`) | $25 | Sessions stop running on servers for the rest of the day. The section after this one explains the limit |
| One reply on a server (setting `turnMaxDurationS`) | 4 hours | The reply is cancelled |
| A question from Claude that nobody answers (setting `awaitingInputMaxS`) | 1 hour | The question is cancelled, and the session pauses until your next prompt |
| Bytes stored in the bucket (setting `storageBudgetBytes`) | 100 GiB | A warning at 80%. At 100% uploads from the web app, WebDAV apps and servers are refused. Computers are never refused |
| File history (setting `historyRetentionDays`) | 30 days, and 500 versions of one file | Older versions can no longer be restored. Lowering the number of days deletes the older history within the hour, and the web app does not ask first |
| Uploads from the web app in one UTC day | 10 GiB | More uploads are refused until 00:00 UTC |
| Uploads through one app password in one UTC day | 5 GiB | More uploads are refused until 00:00 UTC |
| One file | 5 GiB | A larger file is not synced, and a warning names it |

The early version also has a limit on a server's run time in one UTC day: 12 hours, the setting
`machineDailyRunMaxS`. That limit counts only for a machine created at Fly.io. A server you connected is always on,
and its run time is not counted.

## The daily limit on API spending

The limit stops sessions on a server from spending without end while you are away.

- **What it counts.** The cost that Claude Code reports for replies that run on a server and are billed to an API
  key, added up per UTC day. The figure is Claude Code's own report, not Anthropic's bill.
- **What it does not count.** Sessions that run on your computer, and a server that is signed in with a
  subscription token instead of an API key.
- **At the limit.** A reply that is running finishes. Then each session that would need a server pauses with the
  reason `budget_exceeded`. If the mode is Auto and your computer is awake, your computer runs the session instead.
- **How it clears.** At 00:00 UTC, when you raise the limit, or when you switch to Laptop mode.
- **How to change it.** In the web app's settings: whole dollars from 1 to 10,000, or 0 for no limit.

The web app shows today's API cost for your server. This command on your computer prints the same figure once the
figure is above $0:

```sh
lunafold machine
```

This command runs every session on your computer from now on, so nothing is spent on a server:

```sh
lunafold mode laptop
```

## Storage and Cloudflare's free 10 GB

The bucket holds the file history next to your current files, so the bucket grows larger than your folder.
Lunafold's storage budget is 100 GiB by default, far above Cloudflare's free 10 GB. In the early version nothing
warns you when R2 starts to bill. The web app shows the stored size next to the storage budget, and the Cloudflare
dashboard shows what R2 bills. A warning before 10 GB is planned (beta).

## Next

- [Machines](https://lunafold-snowy.vercel.app/docs/machines.md): which server fits which work, and how to connect one.
- [Troubleshooting](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when a session is paused.
