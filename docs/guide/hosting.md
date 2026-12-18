# Hosting and costs

Everything runs in your own accounts, and you pay the providers directly. Prices are USD list prices checked on
2026-12-16 ([docs/research](../research)); check the providers' pages.

## Cloudflare: router, web page, WebDAV, storage

| | Workers Free | Workers Paid |
|---|---|---|
| Price | $0; over a limit, requests fail until 00:00 UTC instead of costing money | $5/month minimum, Durable Objects usage included up to its allotments |
| Requests | 100,000 per day | 10 million per month included, then $0.30 per million |
| CPU time per request | 10 ms | 60 s (Lunafold's setting) |
| Durable Object rows written | 100,000 per day | 50 million per month included |
| WebDAV upload | 8 MiB per file | 100 MB per file |
| Download or zip | 900 chunks per request | 45,000 chunks per request |

A chunk is a file of up to 1 MiB, or 4 MiB of a larger one. The first sync of a folder with tens of thousands of files
can use up a day of the Free allowance. Workers Paid is recommended above about 10,000 files.

### Storage

Storage is an R2 bucket. It holds 30 days of history next to the current files.

- Free each month: 10 GB-month, 1 million Class A and 10 million Class B operations.
- Then: $0.015 per GB-month, $4.50 per million Class A and $0.36 per million Class B operations. Storage rises to
  $0.0185 per GB-month for pay-as-you-go subscriptions started on or after 2027-01-01, and for existing ones from
  2027-03-15.
- No egress fees.

`--storage s3` uses R2 through its S3 API with a bucket-scoped token instead of the Worker binding.

## Cloud machine

### Fly.io (default)

The machine starts when a session needs it and stops after 10 minutes without work. Fly bills a running machine per
second.

| Size | Fly machine | Per running hour | Always on, per month |
|---|---|---|---|
| `small` (default) | shared, 2 CPUs, 4 GB | $0.0353 | $25.39 |
| `medium` | performance, 2 CPUs, 4 GB | $0.0917 | $66.00 |
| `large` | performance, 4 CPUs, 8 GB | $0.1833 | $132.01 |

- These are `iad` prices. The other regions setup picks from cost up to 1.308 times as much (`nrt`).
- A stopped machine costs only storage, at $0.15 per GB-month: the 10 GB volume ($1.50 a month) and the image's root
  filesystem (about 1.5 GB, about $0.23 a month).
- Example: the `small` machine running 2 hours a day in `iad` costs about 60 × $0.0353 ≈ $2.12 a month, plus $1.50 for
  the volume and up to $0.23 while stopped: under $4 a month.
- The image does not include Claude Code. Setup starts the machine once at its end, and that first start downloads
  Claude Code and Claude's ACP adapter from npm (about 170 MB, about a minute) onto the volume. When your laptop runs
  another Claude Code version than the one Lunafold pins, it downloads that version too (about 170 MB and a minute
  more). Together they use 600 to 900 MB of the volume. The machine then stops by itself after 10 minutes without
  sessions, so this start bills about 11 minutes (under a cent on `small`), and your first session does not wait for
  it. Later starts reuse the downloads. A Lunafold update that pins other versions starts the machine once again to
  download them, and a new Claude Code version on your laptop is downloaded by the first session that needs it.
- Fly's Free plan has no `medium` or `large` machines and allows volumes up to 5 GB. Without a card on file, Fly stops
  every machine after 5 minutes of runtime.

### Your own Linux machine with Docker

No hosting fees beyond the machine. The container is always on, so sessions never wait for a start. Its first start
downloads Claude Code and Claude's ACP adapter from npm onto the Docker volume, as on Fly, while setup finishes.
Start, stop and resize are
not available from the page. Anyone in the host's `docker` group can read the agent credential, so treat
the host as sensitive.

### No cloud machine

Free. Sessions pause while the Mac sleeps.

More hosting providers are planned ([status](development.md#status)).

## Agent usage and budgets

- Anthropic bills Claude usage to your subscription or API key.
- Lunafold pauses cloud sessions for the rest of the (UTC) day after 12 hours of machine time, or after $25 of API
  cost as reported by the agent (API keys only). Both are settings, and 0 turns a limit off.
- A storage budget (100 GiB by default) warns at 80% and then refuses new uploads from the web page, WebDAV and the
  cloud machine. Laptops are never refused.
- Setup also points you to Cloudflare's spending limits and Fly's spend alerts.
