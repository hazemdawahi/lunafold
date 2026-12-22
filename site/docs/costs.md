# What it costs

This guide is for the public beta, coming in early 2027. Today, [try the early version](https://lunafold-snowy.vercel.app/docs/early-version.md).

Lunafold is free. You pay your server's provider. Claude there uses your Claude plan, or an API key that Anthropic bills
by use. Cloudflare bills only past its free plan.

## Cloudflare's free plan

- Past its daily limits, sync waits until midnight UTC, and nothing is billed. The web app warns you first.
- A first sync of about 100,000 files fits in one day. A bigger one continues the next day.
- Up to about 3.5 GB in all, you need no card. Past that, your newest work syncs first. For the rest, the web app asks
  you to turn on R2, Cloudflare's file storage, with a card at Cloudflare.
- R2 is free up to 10 GB, then $0.0185 per GB a month. If you subscribed before 2027, it's $0.015 until March 15, 2027.
- File history counts too. The web app shows the total, and warns you before 10 GB.
- The Workers Paid plan costs at least $5 a month, and has no daily limits.
- These are Cloudflare's prices as of December 2026. Check its pages for
  [Workers](https://developers.cloudflare.com/workers/platform/limits/),
  [Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/) and
  [R2](https://developers.cloudflare.com/r2/pricing/).

## The daily limit on API use

On a server with an API key, sessions pause after $25 of use in a day by default, as Claude Code reports it. A running
reply ends first. The sessions continue at midnight UTC, or when you raise the limit.

The web app shows today's cost. To change the limit, set **API spend** in its settings: whole dollars up to 10,000,
or 0 for no limit.

## Your storage budget

By default, the **Storage budget** in the web app's settings is 100 GiB. You get a warning at 80%. Past it, uploads
from the web app, file apps and servers stop.

## Next

- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): stop a server you don't need.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when a session is paused.
