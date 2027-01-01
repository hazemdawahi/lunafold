# Storage & limits

Lunafold is free and open source, and about 3.5 GB fits in your own Cloudflare account without a payment method. You pay only for
more storage, and for the servers you rent.

## Storage limits

| | Without a payment method | With a payment method at Cloudflare (R2) |
| --- | --- | --- |
| Everything together | About 3.5 GB | 9 GB |
| One file | As big as the space that's left | Up to 5 GB |
| You pay | Nothing | Nothing up to 10 GB, then $0.0185 per GB a month |

The first upload takes up to 3.0 GB of the free 3.5 GB. The rest stays free for your changes.

"Everything together" is your folder **and** the older versions of your files. When it gets full, the oldest versions are deleted
first, even before their 30 days are over. Other apps in your Cloudflare account that use R2 share the free 10 GB.

## If you run out of space

A file that doesn't fit stays on its machine, and `lunafold status` names it. Everything else keeps syncing.

**Don't delete files to free space.** Your hub keeps a deleted file for 30 days, so you can bring it back. Until then, it takes the
same space. This helps:

- **Get more storage.** Add a payment method at Cloudflare, turn on R2 there, then run `npx lunafold --storage r2`. Your files move
  there, and they can't move back. For more than 9 GB, raise the **Storage limit** on your hub's page: `lunafold open`.
- **Keep older versions for fewer days.** On the same page, lower **Keep file history**. Older versions and deleted files
  from before that are gone for good.
- **Skip the file that doesn't fit,** with a line in [`.lunafoldignore`](https://lunafold-snowy.vercel.app/docs/what-syncs.md#skip-more-or-less). It then has no second
  copy. What's already in your hub stays there, so this frees no space.

A file over 5 GB doesn't sync at all. Git keeps a repository's history in a few large files. If one of those is over 5 GB or doesn't
fit, your files sync, but the newest commits stay on that machine. For one over 5 GB, `lunafold status` shows the command that
splits it.

## Cloudflare's daily limits

The free plan also has daily limits. When they're used up, your hub rests until midnight UTC. Changes wait on your machines,
and nothing is billed. A first sync of more than about 50,000 files can take more than a day. The Workers Paid plan has no daily limits, and costs at
least $5 a month.

We checked these prices in December 2026, and the one for R2 starts in January 2027. See Cloudflare's pages for
[Workers](https://developers.cloudflare.com/workers/platform/limits/),
[Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/) and
[R2](https://developers.cloudflare.com/r2/pricing/).

## Your servers

You pay your provider. Lunafold never creates, starts, stops or deletes a server, so one that you forget keeps costing you money.

## Next

- [What syncs](https://lunafold-snowy.vercel.app/docs/what-syncs.md): leave out what you don't need elsewhere.
- [Get your work back](https://lunafold-snowy.vercel.app/docs/recovery.md): how the 30-day version history works.
