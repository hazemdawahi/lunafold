# What it costs

Lunafold is free, and setup never asks for a card. You pay for the servers you rent and for your agents, as you do now.

## Your hub

It runs in your own Cloudflare account, on the free plan. Up to about 3.5 GB, you need no card. Older versions of your
files count too. If you delete the hub there, its files go with it. Your machines keep theirs.

More than that? Your newest work syncs first, and you choose where the rest goes:

| | Cloudflare's R2 | Your own computers |
| --- | --- | --- |
| You pay | Nothing up to 10 GB, then $0.0185 per GB a month | Nothing |
| You need | A payment method at Cloudflare, such as a card or PayPal | One tap |
| Good to know | Lunafold stays under 10 GB until you allow more. Your other Cloudflare apps share those 10 GB | If that computer is lost, so is the work that only it has |

Past Cloudflare's daily limits, your hub rests until midnight UTC. Your changes wait on your machines, and nothing is
billed. A very big first sync can take more than a day, because it leaves room for your daily work. The Workers Paid
plan has no daily limits, and costs at least $5 a month.

We checked these prices in December 2026. The one for R2 starts in January 2027. Cloudflare's own pages:
[Workers](https://developers.cloudflare.com/workers/platform/limits/),
[Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/) and
[R2](https://developers.cloudflare.com/r2/pricing/).

## Your agents

An agent uses your own plan, or an API key that its maker bills by use, on a server too. Lunafold adds nothing to that.

On a server with an API key, sessions pause after $25 of use in a day by default, as Claude Code reports it. A running
reply ends first. The sessions continue at midnight UTC, or when you raise the limit. It's called **API spend**, on
**Machines** under **Daily limits**, and 0 means no limit.

## Your servers

You pay your provider. Lunafold never creates, resizes or deletes a server. [Stop the ones](https://lunafold-snowy.vercel.app/docs/machines.md) you don't need.
Some providers go on billing a stopped server until you delete it.

## Next

- [Add your machines](https://lunafold-snowy.vercel.app/docs/machines.md): how to stop a server, and who bills it then.
- [Set up](https://lunafold-snowy.vercel.app/docs/setup.md): one command, no card.
