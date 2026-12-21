# What it costs

> **Status.** Works today in the early version. The beta adds stopping a server and a warning before 10 GB.

Lunafold is free. You pay your server's provider, and Anthropic for Claude on a server. Cloudflare bills only past
its free plan.

## Cloudflare's free plan

- Past its daily limits, sync waits until midnight UTC, and nothing is billed. The web app warns you first.
- A first sync of about 100,000 files fits in one day. A bigger one continues the next day.
- Storage is free up to 10 GB, then $0.015 per GB a month. From January 1, 2027, new pay-as-you-go
  subscriptions pay $0.0185, and existing ones from March 15.
- File history counts too: see the total on the web app's **Status** tab.
- The Workers Paid plan costs at least $5 a month, and has no daily limits.
- These are Cloudflare's prices as of December 2026. Check its pages for
  [Workers](https://developers.cloudflare.com/workers/platform/limits/),
  [Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/) and
  [R2](https://developers.cloudflare.com/r2/pricing/).

## The daily limit on API use

By default, a server's sessions pause for the day after $25 of API use, as Claude Code reports it. The web app
shows today's cost.

- At the limit, a running reply finishes. Then the server's sessions pause until midnight UTC, or until you raise the
  limit.
- To change it, set **API spend** in the web app's settings: whole dollars up to 10,000, or 0 for no limit.

## Your storage budget

By default, the **Storage budget** in the web app's settings is 100 GiB. You get a warning at 80%. Past it, uploads
from the web app, file apps and servers stop.

## Next

- [Add your machines (beta)](https://lunafold-snowy.vercel.app/docs/machines.md): stop a server you don't need.
- [Fix a problem](https://lunafold-snowy.vercel.app/docs/troubleshooting.md): what to check when a session is paused.
