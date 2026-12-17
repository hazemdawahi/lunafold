<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/lunafold-logo-dark.svg">
    <img src="docs/brand/lunafold-logo-light.svg" alt="Lunafold" width="340">
  </picture>
</p>

<p align="center"><b>Your files work while you sleep.</b></p>

Lunafold syncs a folder and Claude Code's full state to your own cloud, hands your agent sessions between your Mac and a
cloud machine when you close or open the laptop, and puts your sessions and files on your phone.

> [!NOTE]
> **Pre-release.** The components are wired together and pass the end-to-end tests locally (real binaries, a local
> Cloudflare runtime, a fake agent). No version is published and no real deployment has run yet. See [Status](#status).

<!-- Demo video: recorded by the owner (docs/PLAN.md "Launch"). Replace this placeholder with the video. -->
> **Demo video: coming soon.** Claude Code live on a phone → close the laptop → the session keeps going in the cloud →
> open the laptop → it is back.

## What it does

- **Your folder and your agent's state, in your own cloud.** The folder (code and everyday files such as Excel and PDF)
  and Claude Code's sessions, memory and settings sync live to a bucket in your Cloudflare account. There is no
  Lunafold service and no sign-up.
- **Close the laptop: the session continues.** When your Mac goes to sleep, a running Claude Code session moves to your
  cloud machine (a Fly.io machine or your own Linux machine with Docker) and continues from where it was. A turn that
  was cut off is resumed.
- **Open the laptop: the session comes back**, at the end of the current turn or at once with "Bring back now".
- **Your phone sees it all.** A web page on your Cloudflare account, signed in with a passkey: watch live, chat, approve
  or deny tool calls, browse, view, edit, upload and download files.
- **Any app on any device.** A WebDAV endpoint with per-device app passwords lets file apps open and save the folder's
  files.

v1 is built for one owner with one Mac, running Claude Code. Other agents are [planned](#status).

## Setup

About 5 minutes. You need:

- A Mac (Apple silicon or Intel) with Node.js 22.19 or later and Claude Code 2.1.327 or later.
- A Claude subscription or an Anthropic API key for the cloud machine. With a subscription, setup can run
  `claude setup-token` for you.
- A Cloudflare account with R2 enabled (dashboard: Storage & databases → R2; the checkout may ask for a payment method).
- For the cloud machine, one of: a Fly.io account, or your own Linux machine with Docker. You can also run without a
  cloud machine; sessions then pause while the Mac sleeps.
- Optional: the GitHub CLI (`gh`), signed in, so setup also verifies the release's GitHub attestation.

Then, on the Mac:

```sh
npx lunafold@<version> init
```

`<version>` is the exact version of a release (no release is published yet). Run it in the folder you want to sync, or
pass `--folder <path>`. Setup goes through these steps:

1. **Pick your folder.**
2. **Cloudflare.** Sign in through Wrangler (kept in the macOS keyring) or with a scoped token in
   `CLOUDFLARE_API_TOKEN`. Choose Workers Free or Paid (on Paid, setup asks you to set spending limits in the
   dashboard), the address (your `workers.dev` subdomain or a custom domain), and setup creates a private R2 bucket.
3. **Cloud machine.** Fly.io: paste an org token, or let setup create one with `fly` if it is installed and signed in.
   Setup creates the app, an encrypted volume and the machine in the nearest region, and gives the router one
   app-scoped Fly token with an expiry. Your own machine: setup installs the container over SSH, or prints a command to
   paste on the host.
4. **Connect your agent.** A token from `claude setup-token` or an API key goes from memory straight into the cloud
   machine's secrets; it is not stored on the Mac. Setup then installs the `lunafold` app on the Mac (checked against
   the SHA-256 digests shipped in the npm package, and with `gh attestation verify` when `gh` is available), deploys
   the router, keeps the Mac's device token in the Keychain, and installs the Claude Code hooks and a launchd agent.
5. **Set your passkey.** Setup prints a link and a QR code. Scan it with your phone and create a passkey (Face ID,
   Touch ID or fingerprint). Setup then shows the new passkey and asks "Is this you?".
6. **Add the page to your phone's Home Screen** and sign in there with the passkey.
7. **Optional: an app password** for a WebDAV file app: setup shows the address, the user name `lunafold` and the
   password (once).

At the end, setup signs out of the Wrangler login it made unless you choose to stay signed in, and runs
`lunafold doctor`.

Re-running `init` is safe: each step is recorded, so a re-run continues where a run stopped and repeats nothing that is
done. Useful options: `--dry-run` (print every step, change nothing), `--machine fly|own|none`, `--plan free|paid`,
`--domain <host>`, `--region <code>`; `npx lunafold@<version> --help` lists them all. `init --recover` takes the
deployment back after lost passkeys or a suspected takeover (every earlier device token, web session and app password
stops working). `uninstall [--purge]` removes Lunafold from the Mac.

## Three modes

| Mode | Sessions run on |
|---|---|
| **Auto** (default) | the laptop while it is on and awake, the cloud machine otherwise |
| **Laptop** | always the laptop; while it sleeps, sessions pause instead of using the cloud |
| **Cloud machine** | always the cloud machine (on Fly you can resize it for heavy work); prompts typed into `claude` on the laptop are blocked with a message |

Switch at any time on the web page or with `lunafold mode auto`, `lunafold mode laptop` or `lunafold mode cloud`. The
mode never changes by itself.

In Auto:

- **The Mac goes to sleep** (lid closed, sleep, shutdown or logout): the daemon has up to 20 seconds to upload the
  folder's changes and the session's state, then releases the session. The router starts the cloud machine, which
  syncs up to that point and resumes the session. A turn that was cut off is continued.
- **The Mac wakes up**: a session running in the cloud comes back at the end of its current turn. "Bring back now" on
  the web page, `lunafold bring-back <sessionId>` or `lunafold claude --resume <sessionId>` brings it back at once.
- **The Mac drops off without sleeping** (crash, network loss): its hold on the session expires after a minute and the
  cloud machine takes over. Edits the Mac makes in that session's folder after that become conflict copies.

In a terminal, `lunafold claude` runs Claude Code so that a handoff can stop and restart it cleanly. Plain `claude`
works too: Lunafold follows it through hooks, and a terminal whose session moved elsewhere tells you to resume with
`lunafold claude --resume <sessionId>`.

Other commands on the Mac: `lunafold status` (connection, mode, sync, held deletes), `lunafold sessions`,
`lunafold review` (see [Safety](#safety)), `lunafold doctor`.

## What syncs

| What | Details |
|---|---|
| Your folder | every file, including uncommitted work and the `.git` directory; `.gitignore` and `.lunafoldignore` apply; caches such as `node_modules/`, `.venv/` and `__pycache__/` are skipped |
| Session history | each Claude Code session whose working directory is inside the folder: transcript (including compaction summaries), tool results, file checkpoints, subagent and workflow files; sessions active in the last 14 days first, older ones on demand |
| Instructions and memory | `CLAUDE.md` files, project and agent memory |
| To-dos and plans | Claude Code's task lists and plans |
| Your Claude Code setup | copied from the Mac to the cloud machine: settings (secrets removed), skills, slash commands, agents, output styles, rules, plugins, MCP server configuration |
| Your tools | the list of your global npm packages and your own `~/.lunafold/machine-setup.sh`, installed and run on the cloud machine |

Paths are rewritten per machine: the Mac's paths are stored as placeholders, and each device puts back its own.

**Never synced:**

- **Logins and secrets as files.** Claude Code's credentials, Lunafold's own tokens, and secret files in your folder:
  `.env` and `.env.*` (except `.env.example`, `.env.sample` and `.env.template`), keys and certificates (`*.pem`,
  `*.key`, `*.p12`, `id_rsa*` and others), `.npmrc`, `.netrc`, `.aws/`, `.ssh/`, `credentials.json`, Terraform state
  and variables, and the rest of the list in [contracts/state.md §10.3](contracts/state.md#103-never-synced-project-files).
  The router refuses these paths too, and `.git/hooks/` never syncs.
- **Each machine keeps its own login:** the Mac in the Keychain, a Fly machine in Fly's encrypted app secrets, your
  own machine in an env file only its owner can read (mode 0600).
- **Secret-looking settings.** Environment entries in Claude Code settings, and MCP server environment entries and
  headers, whose name or value looks like a secret are removed before upload. The web page lists them by name as
  "needs a secret on the cloud machine".
- **Device-local Claude Code state**: caches, shell snapshots, IDE files, telemetry, and anything Lunafold does not know.

> [!IMPORTANT]
> Secrets are never synced as files, but **agent transcripts can contain secrets an agent displayed** (for example the
> output of `cat .env`). Transcripts are uploaded byte for byte, because resuming a session needs them exact. Two things
> narrow this: each device replaces its own secrets (its Lunafold token, its Claude credential) with placeholders before
> upload, and the chat shown on the web page is redacted before it leaves the device. There, text that matches known
> secret patterns (API keys such as `sk-ant-…` or `ghp_…`, AWS keys, private keys, JWTs and others) becomes
> `[redacted:…]`, and tool calls on never-synced files show `[never-synced file]`. A file that synced by mistake can be
> purged from its history on the web page.

To sync a file from the never-synced list anyway, run `lunafold spaces allow-secret <space> <pattern>` on the Mac.
Such files are stored in your bucket but written only to laptops, never to the cloud machine.

## Access everywhere

### Web page

A web app served by your Worker at `https://lunafold.<your subdomain>.workers.dev` or your own domain. Add it to your
phone's Home Screen and sign in with a passkey. Only you can sign in: there are no accounts and no sign-up.

- **Sessions**: every session with its full chat history, then live streaming. Type prompts (they queue while the agent
  works), cancel, approve or deny tool calls, answer the agent's questions, start new sessions, open or resume past ones.
- **Files**: browse; view text, code, PDF, images and Excel (as tables); upload; download a file or a zip; version
  history, restore and recently deleted; conflict copies and delete confirmations.
- **Edit in the browser**: text and code files up to 2 MiB. Saving checks the version you opened: if the agent changed
  the file meanwhile, you get a merge view (overwrite, merge, or save as a conflict copy) instead of a silent overwrite.
- **Open in app**: open Office files and PDFs in the phone's own apps (the iOS share sheet; share or download on
  Android), then save back with "Replace with new version". On Android the installed page also receives files shared
  to it. Saving back is checked against the version you opened, the same way.
- **Status**: agent states, the mode switch, cloud machine start, stop and size, warnings such as security events and
  budgets.
- **Settings**: devices, passkeys, web sessions and app passwords.

### WebDAV

Connect to `https://<your host>/dav/` with the user name `lunafold` and an app password. Create one app password per
device or app (on the web page, or in setup step 7). It is shown once, can be read-only or limited to chosen folders,
and can be revoked at any time. WebDAV writes go through the same version history, locks, conflict copies and
mass-delete guard as every other change. App passwords cannot change protected files (such as `.claude/`,
`.git/config`, `.mcp.json` or `.vscode/`), and one sent over plain `http://` is revoked at once.

The iPhone Files app's own "Connect to Server" speaks SMB, not WebDAV, and Android has no built-in WebDAV client, so a
phone needs one of these apps (from [contracts/webdav.md §11](contracts/webdav.md#11-client-compatibility-and-what-phones-need)
and [docs/research/webdav-mobile.md](docs/research/webdav-mobile.md); not all are tested with Lunafold yet):

| Device | App | What you get |
|---|---|---|
| iPhone, iPad | Owlfiles (free tier), WebDAV Manager (Premium), FE File Explorer | the folder appears in the Files app, so Office, iWork and Preview can open and save in place |
| iPhone, iPad | Documents (Readdle) | browse and edit inside the app only |
| Android | Owlfiles | open and save from other apps |
| Android | DAVx⁵ (WebDAV mount) | open and save from other apps; apps that open files read-write fail (a DAVx⁵ limit) |
| Android | Solid Explorer | browse and edit inside the app only |
| Mac | Finder (Go → Connect to Server) | read and write |
| Any computer | rclone, Cyberduck | read and write; recommended on Windows, where Explorer's WebDAV support is deprecated |

On Workers Free, one WebDAV upload is at most 8 MiB (Paid: 100 MB). If an app fails with Cloudflare error 1010 on
`workers.dev`, serve Lunafold on a custom domain (setup offers it) and add a configuration rule to that zone that turns
off the Browser Integrity Check for paths starting with `/dav/`; passkeys are then registered again for the new
address. A native phone app is [planned](#status).

## Hosting and costs

Everything runs in your own accounts and you pay the providers directly. Prices are USD list prices checked on
2026-12-16 ([docs/research](docs/research)); check the providers' pages.

### Cloudflare: router, web page, WebDAV, storage

| | Workers Free | Workers Paid |
|---|---|---|
| Price | $0; over a limit, requests fail until 00:00 UTC instead of costing money | $5/month minimum, Durable Objects usage included up to its allotments |
| Requests | 100,000 per day | 10 million per month included, then $0.30 per million |
| CPU time per request | 10 ms | 60 s (Lunafold's setting) |
| Durable Object rows written | 100,000 per day | 50 million per month included |
| WebDAV upload | 8 MiB per file | 100 MB per file |
| Download or zip | 900 chunks per request | 45,000 chunks per request |

A chunk is a file of up to 1 MiB, or 4 MiB of a larger one. The first sync of a folder with tens of thousands of files
can use up a day of the Free allowance; Workers Paid is recommended above about 10,000 files.

Storage is an R2 bucket: 10 GB-month, 1 million Class A and 10 million Class B operations per month are free, then
$0.015 per GB-month ($0.0185 for pay-as-you-go subscriptions started on or after 2027-01-01), $4.50 per million Class
A and $0.36 per million Class B operations, and no egress fees. The bucket holds 30 days of history next to the current
files. `--storage s3` uses R2 through its S3 API with a bucket-scoped token instead of the Worker binding.

### Cloud machine

**Fly.io** (default). The machine starts when a session needs it and stops after 10 minutes without work; Fly bills a
running machine per second.

| Size | Fly machine | Per running hour | Always on, per month |
|---|---|---|---|
| `small` (default) | shared, 2 CPUs, 4 GB | $0.0353 | $25.39 |
| `medium` | performance, 2 CPUs, 4 GB | $0.0917 | $66.00 |
| `large` | performance, 4 CPUs, 8 GB | $0.1833 | $132.01 |

These are `iad` prices; the other regions setup picks from cost up to 1.308 times as much (`nrt`). A stopped machine
costs only storage at $0.15 per GB-month: the 10 GB volume ($1.50 a month) and the image's root filesystem (about
2 GB, about $0.29 a month). For example, the `small` machine running 2 hours a day in `iad` costs about 60 × $0.0353
≈ $2.12 a month, plus $1.50 for the volume and up to $0.29 while stopped: under $4 a month. Fly's Free plan has no
`medium` or `large` machines and allows volumes up to 5 GB, and without a card on file Fly stops every machine after
5 minutes of runtime.

**Your own Linux machine with Docker.** No hosting fees beyond the machine. The container is always on, so sessions
never wait for a start; start, stop and resize are not available from the page. Anyone in the host's `docker` group
can read the agent credential, so treat the host as sensitive.

**No cloud machine.** Free; sessions pause while the Mac sleeps.

### Agent usage and budgets

Claude usage is billed by Anthropic to your subscription or API key. Lunafold pauses cloud sessions for the rest of
the (UTC) day after 12 hours of machine time or $25 of API cost as reported by the agent (API keys only); both are
settings, and 0 turns a limit off. A storage budget (100 GiB by default) warns at 80 % and then refuses new uploads
from the web page, WebDAV and the cloud machine; laptops are never refused. Setup also points you to Cloudflare's
spending limits and Fly's spend alerts.

## Safety

- **Version history.** Every change is recorded with its device and time, and older versions are kept for 30 days (a
  setting; at most 500 versions per file). Restore any version, or a recently deleted file, from the web page; a
  restore is a new change.
- **Conflict copies.** When two devices change the same file, nothing is overwritten: the other version is saved next
  to it, for example `report (conflict from MacBook 2026-12-16 143005).xlsx`. Inside `.git`, one device is the
  authority per repository, and the other device's refs are kept under `refs/lunafold/conflicts/`.
- **Per-file locks.** A file being edited in the browser, open in Office or LibreOffice, or locked by a WebDAV app is
  shown to every device; a WebDAV lock holds back device changes to a file for at most 15 minutes a day.
- **Mass-delete guard.** A folder that suddenly vanishes or empties never syncs its deletes. When one device or app
  deletes more than 50 files or 30 % of the folder (whichever is more) within 10 minutes, the deletes wait for your
  confirmation on the web page, with a passkey check; until then the files stay everywhere. The same guard holds back
  mass overwrites from the web page, WebDAV apps and the cloud machine.
- **One runner per session.** The router lets exactly one device at a time run a session and refuses the session's
  uploads from any other device, so two sides never run one session.
- **Protected files.** Changes the cloud machine makes to files that make tools run code or change agent behaviour
  (`.claude/`, `.mcp.json`, `.git/config`, `.vscode/` and others) wait on the Mac until you accept them with
  `lunafold review`.
- **Credentials.** Each token stays on its device: in the Keychain on the Mac, in Fly's encrypted secrets or a
  root-only file on the cloud machine; the router keeps only hashes. The web page signs in with passkeys only, and app
  passwords are per device and revocable.

## How it works

```mermaid
flowchart LR
  subgraph mac["Your Mac"]
    cc["Claude Code"]
    daemon["lunafold daemon"]
  end
  subgraph cf["Your Cloudflare account"]
    worker["Worker: router, web page, WebDAV"]
    control["Durable Object: modes, leases, file index, history"]
    bucket[("R2 bucket")]
  end
  subgraph cloud["Your Fly.io app or Linux host"]
    runner["lunafold runner"]
    agent["Claude Code"]
  end
  phone["Phone: web page, WebDAV app"]
  cc -- "hooks, ACP" --> daemon
  daemon -- "files, agent state, live events" --> worker
  runner -- "files, agent state, live events" --> worker
  phone -- "passkey, app password" --> worker
  worker --- control
  worker --- bucket
  control -. "start, stop (Fly)" .-> runner
  runner -- "ACP" --> agent
```

1. The daemon on the Mac watches the folder and Claude Code's files. It uploads changed chunks to the bucket through
   the Worker and commits each change to the Durable Object, which keeps the file index and the history and tells the
   other devices.
2. The Durable Object decides which device runs each session, from the mode and whether the Mac is awake. Only the
   holder of a session's lease may run it or upload its state.
3. When the Mac sleeps, the daemon finishes uploading and releases its sessions. The router starts the machine, which
   downloads up to the point the Mac reached and resumes each session through the Claude Code adapter for the
   [Agent Client Protocol](https://github.com/agentclientprotocol/agent-client-protocol) (ACP).
4. Live chat events go from the device running the session, through the router, to the web page; prompts and
   approvals from the phone go back the same way.
5. Paths differ per machine: devices store their paths as placeholders, and each device puts back its own.

The full specification is in [contracts/](contracts/README.md); the design is in [docs/DESIGN.md](docs/DESIGN.md).

## Security model

- **Your accounts only.** The router, bucket and machine run in your Cloudflare account and your Fly organization or
  host. One deployment has exactly one owner.
- **One credential per boundary.** Devices use a device token (on the Mac in the Keychain; on the machine in a root-only
  file or a Fly secret). The browser uses passkeys only; web sessions end after 7 days idle or 30 days. WebDAV apps use
  app passwords. The `lunafold` CLI uses one-hour admin tokens that you approve on the web page and that are never
  written to disk. The router stores only SHA-256 hashes of tokens and passwords.
- **Fresh passkey checks.** Adding or removing passkeys, creating app passwords, changing settings, confirming mass
  deletes, purging, writing protected files, and allowing a tool call in a session running on the laptop need a recent
  passkey check, and each one shows up as a security event.
- **A private bucket.** Devices and browsers never get bucket credentials; every byte passes through the Worker.
- **Narrow cloud access.** The Worker holds one app-scoped Fly token with an expiry. Setup's Fly org token and the Fly
  token the CLI uses to update machine secrets are never stored.
- **Claude credentials never leave their device**: not in the bucket, not through the router.
- **No inbound connections to the cloud machine.** The runner dials out to the router. Agents run as an unprivileged
  user (`luna`); the runner and its token are root-only.
- **Hardened web page.** A content security policy, user files served as downloads or in sandboxed frames, and hidden
  characters (such as right-to-left overrides) shown visibly in file names and permission prompts.
- **Supply chain.** Release archives are checked against SHA-256 digests shipped inside the npm package and against
  GitHub artifact attestations; the machine image is deployed by digest; npm releases use trusted publishing with
  provenance; workflows pin Actions by commit SHA; builds use lockfiles.
- **Limits.** Agents run with your user's rights and Claude Code's permission modes; Lunafold adds no sandbox.
  `CLAUDE.md` and memory files stay writable from the phone and the cloud machine, so text placed there can steer later
  agent turns. Transcripts can contain secrets an agent displayed ([What syncs](#what-syncs)).

Details: [contracts/auth.md](contracts/auth.md) and [contracts/architecture.md §2](contracts/architecture.md#2-trust-boundaries).

## Development

| Path | Component | Tests | Or directly |
|---|---|---|---|
| `app/` | Go module: sync, agent state and Claude adapter, runtime and CLI, fake ACP agent, contract types | `make app` | `cd app && go vet ./... && go test -race ./...` |
| `router/` | Cloudflare Worker and Durable Object; WebDAV in `router/src/webdav/` | `make router` | `cd router && npm ci && npm run typecheck && npm test` |
| `router/web/` | web page | `make web` | `cd router/web && npm ci && npm run check` |
| `providers/` | Fly, own-machine and local machine providers | `make providers` | `cd providers && npm ci && npm test` |
| `machine/`, `deploy/` | machine image, `compose.yaml`, `install.sh` | `make machine` | `npm ci` in `router/` and `e2e/`, then `sh machine/test/run.sh`, then `cd deploy/test && go test ./...` |
| `setup/` | npm package `lunafold` (the setup CLI) | `make setup` | `cd setup && npm ci --ignore-scripts && npm test` |
| `contracts/` | specification, JSON Schemas, examples, TypeScript types | `make contracts` | `cd contracts/ts && npm ci && npm test` |
| `e2e/` | end-to-end harness: the real `lunafold` daemon and runner, the router under `wrangler dev`, the fake ACP agent | `make e2e` | `make web-build`, `npm ci` in `router/`, then `cd e2e && npm ci && npm test` |

`make test` runs them all. `make chaos` runs the chaos suite, which `make test` leaves out (`e2e/chaos/`, about 17
minutes): the E2E harness with faults injected (sleep, network loss, frozen and killed processes, a TCP fault proxy,
failed machine starts); [docs/chaos/REPORT.md](docs/chaos/REPORT.md) says what it covers. You need Go 1.27.5, Node.js
22.19 or later, `openssl` (the E2E and image tests make a throwaway CA), Docker for the machine image tests, and
Playwright's Chromium and WebKit for the web page tests (`make web` installs them; directly:
`cd router/web && npx playwright install chromium webkit`). The tests listen on 127.0.0.1 only: the web page tests'
mock router on 18510 (`LF_MOCK_PORT`), the E2E runs on 18900–18929 (`LUNAFOLD_E2E_PORT_BASE`; the chaos suite also
uses 18930–18932 and 18950–18951), the image tests' router on 18960–18961 (`LUNAFOLD_TEST_ROUTER_PORT`).
Tests never touch real accounts or your own Claude Code: they use fakes, temporary home directories, and the fake ACP
agent in `app/cmd/fake-acp-agent` instead of `claude`.

Start with [contracts/README.md](contracts/README.md) (index, ownership, checklists); each component's build report is
in [docs/build/](docs/build).

## Status

**Pre-release.**

- Done: the contracts (protocol v1) and the eight components (sync, agent state and Claude adapter, runtime and CLI,
  router, web page, WebDAV, machine image and providers, setup), wired together. The end-to-end tests pass locally:
  the demo loop (phone → laptop → sleep → cloud machine → wake → laptop) and a WebDAV edit from the phone, with the
  real binaries, the router under `wrangler dev` and the fake ACP agent; the machine image runs the real runner in its
  tests, an own-machine install included. The chaos tests of docs/PLAN.md pass locally too (`make chaos`: sleep,
  power loss and frozen processes mid-turn, mid-sync and mid-handoff, network faults, failed machine starts,
  conflicts, mass deletes, big files, two runners for one session; [docs/chaos/REPORT.md](docs/chaos/REPORT.md)).
  CI is written (`.github/workflows/ci.yml`) but has not run on GitHub yet.
- Not yet: a release (npm package, Mac binaries, machine image), a first real deployment on Cloudflare, Fly.io and an
  own host, and a run with the real Claude Code.

Planned ([docs/PLAN.md](docs/PLAN.md) "Later"): Codex, Gemini CLI and OpenCode adapters; more hosting providers
(Cloudflare Containers, Daytona, E2B, Modal, Hetzner, AWS); a connector for Claude and ChatGPT apps; team folders; an
optional paid hosted version; native iOS and Android apps, so the folder appears in the Files app with no third-party
app.

## License

License: to be decided. The plan is open source and free to self-host, with an optional paid hosted version later
([docs/PLAN.md](docs/PLAN.md)).
