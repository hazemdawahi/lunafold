# Architecture: components, trust boundaries, data flows, repo layout, seams

Protocol v1. Owner: contracts phase. Wire formats live in the other contract files, limits in config.md §9. This file
says who runs what where, which credential crosses which boundary, how data moves, who owns which directory, and the
code seams between builders who share a process.

## 1. Components

| Component | Runs on | Builder | Talks to | Contract |
|---|---|---|---|---|
| `lunafold daemon` | owner's Mac (launchd agent, config.md §7) | A3 wiring; A1 sync; A2 agent state and Claude adapter | router (HTTPS, WSS), Claude Code (hooks, wrapper, ACP adapter), Keychain | stream.md, files-api.md, state.md, agents.md, config.md §1–§3 |
| `lunafold` CLI, `lunafold hook <Event>`, `lunafold claude` wrapper, tray | owner's Mac | A3 (hook logic: A2) | daemon over the control socket; router with a short-lived admin token from the device-authorization flow (CLI only, auth.md §4.1) | config.md §3, agents.md §4 |
| `lunafold runner` | cloud machine (image, machine.md §1) | same as the daemon | router (HTTPS, WSS), ACP adapter | as the daemon, plus machine.md §1 |
| ACP adapter `claude-agent-acp` + Claude Code CLI | child processes of the daemon or runner | upstream, pinned (agents.md §2.1) | runner over stdio (ACP v1); Anthropic API | agents.md §2 |
| Claude Code TUI | owner's terminal | upstream | daemon through hooks and the wrapper | agents.md §4 |
| Worker (router) | owner's Cloudflare account | B1 | DO, bucket, Fly API, every client | files-api.md, stream.md, auth.md, config.md §4 |
| DO `Control` (one per deployment, SQLite) | same | B1 | Worker, WebSockets (hibernation), bucket, machine provider, the push services of the browsers' makers | modes.md, state.md, stream.md, push.md |
| WebDAV endpoint `/dav/*` | inside the Worker | B3 | `FilesService` (implemented by B1) | webdav.md |
| Web page (PWA) | owner's browsers; Worker static assets | B2 | `/v1/*`, `/v1/ws/view`, `/share-target`; its service worker gets pushes | files-api.md, stream.md §6, auth.md, push.md |
| Bucket | R2 (binding) or S3-compatible | — | the Worker only | state.md §2 |
| DOs `Blobs` (`doShards` objects, SQLite), in place of a bucket, and beside one that came later | owner's Cloudflare account | B1 | the Worker and `Control` only | state.md §2.4 |
| Machine provider | inside the Worker (called by the DO) and in setup (the same `providers/` code) | C1 | Fly Machines API; nothing for an own machine | machine.md §2–§6 |
| Machine image | Fly Machine or the owner's Linux host (Docker) | C1 | — | machine.md §1 |
| Setup `npx lunafold init` | owner's Mac | C2 | Cloudflare (wrangler), Fly API (through `providers/`), own Linux host (SSH, `deploy/install.sh`), `POST /v1/bootstrap`, Keychain, laptop files, the `lunafold` CLI | config.md §7, auth.md §6, machine.md §3.3, §6 |
| Fake ACP agent `fake-acp-agent` | tests | A2 | runner over stdio | agents.md §6 |
| E2E harness and local provider server | tests | integration step | runner processes | machine.md §5 |

## 2. Trust boundaries

```mermaid
flowchart LR
  subgraph Mac["Owner's Mac"]
    TUI["Claude Code TUI"]
    D["lunafold daemon"]
    KC[("Keychain")]
    AL["ACP adapter + claude"]
  end
  subgraph Clients["Owner's browsers and phone apps"]
    PWA["Web page"]
    DAV["WebDAV app"]
  end
  subgraph CF["Owner's Cloudflare account"]
    W["Worker"]
    DO["DO Control"]
    B[("Bucket")]
  end
  subgraph Cloud["Owner's Fly org or Linux host"]
    R["lunafold runner"]
    AM["ACP adapter + claude"]
  end
  ANT["Anthropic API"]
  FLY["Fly Machines API"]
  PUSH["Push services of Apple, Google, Microsoft and Mozilla"]
  TUI -- "hooks, wrapper" --> D
  D --- KC
  D -- "device token" --> W
  R -- "device token" --> W
  PWA -- "web session cookie" --> W
  DAV -- "app password" --> W
  W --- DO
  W --- B
  DO -- "FLY_API_TOKEN" --> FLY
  DO -- "own key, encrypted text" --> PUSH
  PUSH -.-> PWA
  D -- "one-hour token, never stored: secrets only" --> FLY
  FLY -. "start, stop" .-> R
  D -- stdio --> AL
  R -- stdio --> AM
  AL --> ANT
  AM --> ANT
```

| Boundary | Credential | Rules |
|---|---|---|
| Device ↔ router | device token `lfd_…` (Keychain on a Mac; `~/.lunafold/secrets/device-token`, 0600, on a Linux computer, D-189; Credential Manager on a Windows PC, D-427; Fly secret or `/data/state/device-token` on the machine) | TLS only; the DO stores hashes; revocation closes the socket with `4401` (auth.md §4, §11) |
| CLI, setup ↔ router | admin token `lfa_…`, minted per command through the device-authorization flow, valid `adminTokenTtlMs`, never written to disk or Keychain | HTTP only, never WebSockets; no space-file access; step-up routes refuse it (auth.md §4, §12) |
| Browser ↔ router | passkey sign-in → cookie `__Host-lf_session` | Origin check and `Lunafold-Request: 1` on non-GET; CSP; user content only as an attachment or sandboxed inline (auth.md §8–§9) |
| Owner ↔ device | one passkey signature, the owner's yes, checked with a public key the device kept at its first contact | the one word of the owner that a device does not take from the router: it opens Auto mode and Bypass permissions (auth.md §4.5). Every other passkey check is the router's |
| WebDAV app ↔ router | app password `lfp-…` (HTTP Basic) | per-space scope, optional read-only, revocable, failures rate-limited (auth.md §7, §10) |
| Router ↔ bucket | R2 binding (or S3 keys as Worker secrets) | devices and browsers never get bucket credentials; every byte passes the Worker |
| Laptop programs ↔ a machine's port, through the router | the two device tokens, and a forward the owner opened | the laptop listens on loopback only; the machine connects to loopback only, to a program of the agents' user; the router joins the two sockets and reads nothing in them; neither end opens a port to a network (stream.md §12) |
| Router ↔ Fly | app-scoped deploy token `FLY_API_TOKEN` with expiry `flyTokenExpiryHours` (attenuation SHOULD, machine.md §3.1) | status, start, stop, resize only; setup's org token is never stored (machine.md §3.1) |
| Router → push services | a P-256 key pair the DO makes for itself (RFC 8292) | only the hosts of `PUSH_HOSTS`; the text is encrypted for one browser and says a fixed sentence, the project and the machine (push.md §5, §6); the service sees the browser's address, the time, the size, which pushes belong together (`Topic`), how urgent one is and how long it may wait (`Urgency`, `TTL`: so roughly its kind), and the router's zone (`CF-Worker`, D-360) |
| Laptop ↔ Fly | a one-hour deploy token the owner pastes or the CLI mints with the owner's `fly` login, used once and never stored | only to write the agent credential and machine token into Fly secrets (auth.md §11, machine.md §3.1) |
| Laptop ↔ an own machine's provider (power.md §5) | the owner's own sign-in in the provider's own tool; Lunafold reads and stores none of it | start and stop of a server that carries this machine's tag, from argument lists the laptop builds itself; never a create, a resize or a delete; no machine runs such a tool |
| Router ↔ AWS, Azure (power.md §8) | a start key: one server, start and stop only | sealed in the DO under a Worker secret, checked every day, refused when it may do more, never returned |
| Runner ↔ its host (power.md §6) | a file in a folder that only root can enter | a root script on the host powers it off only where its own copy says so, and does nothing else |
| Daemon, runner ↔ Anthropic | each device's own Claude login, made there with Claude Code (agents.md §3.10), or a server's API key | never leaves its device: not in the bucket, not through the router, not in the agent namespace (state.md §14.5) |
| Computer → machine, through the router | the machine's own seal key; a yes that the owner's passkey signed | environment files are sealed on the computer for one machine's key; the router keeps names and sealed bytes, never a value (values.md) |
| Computer → another computer, through the router | that computer's own seal key, named in the statement that the owner's passkey signed at its join | each computer that is on checks the signature itself and seals the environment files of the linked folder; the router can hold them back, never read them (values.md §10) |
| Agent ↔ files | the OS user | Claude runs as the device user (on the machine the runner runs as root and agents as `luna`, machine.md §1.2); Lunafold adds no sandbox beyond Claude's permission modes. Protected paths (state.md §10.4) keep web and app-password writers away from hooks, settings and git config; `CLAUDE.md` and memory stay writable, a residual prompt-injection risk |
| CLI, hooks, wrapper ↔ daemon | Unix socket, mode 0600 in a 0700 directory; on Windows in a folder only its user and the system may open | same OS user only (config.md §3) |
| Laptop → own machine's runner (the data pipe, data.md §6) | an SSH key of the laptop's own, one for each machine, which the host allows to run `lunafold runner data-pipe` and nothing else; then a proof of the transfer's secret, the machine first | big files only; `ssh` reads one config file of Lunafold's and nothing of the owner's; a machine never holds a key; each side checks every path and every piece it receives |

Never stored outside its home: agent credentials and logins, Lunafold tokens (only SHA-256 hashes in the DO), passkey
private keys, app passwords (only hashes), start keys (only sealed, in the DO), the private half of a machine's seal key.

## 3. Data flows

### 3.1 Files (space namespaces)

```mermaid
sequenceDiagram
  participant L as Laptop syncer (A1)
  participant W as Worker + DO (B1)
  participant B as Bucket
  participant M as Machine syncer (A1)
  participant V as Web page (B2)
  L->>W: POST /v1/blobs/missing
  W->>B: head each hash
  W-->>L: missing hashes
  L->>W: PUT /v1/blobs/{sha256} or POST /v1/blobs/batch
  W->>B: put with sha256 check
  L->>W: POST /v1/ns/{ns}/commit
  W-->>L: CommitResult with seq
  W-)M: sync.head {namespace, seq}
  W-)V: files.changed {namespace, seq}
  M->>W: GET /v1/ns/{ns}/changes?since=
  M->>W: GET /v1/blobs/{sha256}
```

Web uploads and editor saves take the same path (files-api.md §11). WebDAV writes are cut into `workerChunkBytes`
chunks and hashed inside the Worker, then committed through `FilesService` with the implied base (webdav.md §6, §8);
devices apply them like any remote change.

### 3.2 Agent state (namespace `agt_claude`)

The device maps Claude's files to logical paths (state.md §13.2), sanitizes the config class (state.md §14), replaces device
paths with tokens (state.md §15) and commits through the same blob and commit routes. Session files carry
`epochs[<sid>]` and are accepted only from the lease holder or last holder (state.md §13.4). The receiving device
replaces tokens with its own paths and materializes the files (state.md §13.3).

### 3.3 Live session, prompts and approvals

```mermaid
sequenceDiagram
  participant V as Web page
  participant W as Worker + DO
  participant R as Runner (lease holder)
  participant A as ACP adapter
  V->>W: POST /v1/sessions/{id}/prompt
  W-)R: session.prompt {epoch, prompt}
  R->>A: session/prompt
  A--)R: session/update notifications
  R-)W: session.ephemeral (chunks)
  R->>W: session.events (canonical, acked)
  W-)V: session.ephemeral, session.events
  A->>R: session/request_permission
  R->>W: session.events [permission.requested]
  V->>W: POST /v1/sessions/{id}/permissions/{requestId}
  W-)R: session.permission_response
  R->>A: permission outcome
```

When no device holds the lease, the DO picks the runner (modes.md §4), starts the machine if needed and grants the
lease before it delivers the prompt (modes.md §7).

### 3.4 Handoff and machine lifecycle

A session runs where the owner put it (modes.md §1). The DO alone gives it to a device: it grants, revokes and fences
leases (modes.md §5); devices release with a
final flush and acquire after syncing up to `resumeFrom` (handoff.md §2). When the desired runner is the machine and
the machine is not `ready`, the DO calls `MachineProvider.start` and waits for the runner's `hello`
(`machineStartTimeoutMs`) and then for its set-up (`presence.awake`, modes.md §8). An idle runner sends
`presence.sleeping {reason: shutdown}` and exits 0, which stops a Fly Machine (machine.md §1.6).

### 3.5 Setup

`npx lunafold@<exact version>`, with `init` or without (C2, D-642), asks nothing. Its order, where each arrow waits for
what stands before it:

1. **This computer:** the system, the lock, the program (downloaded and checked), then `lunafold first-look` → the agents,
   with the own sign-in of one that is signed out, and the folder (config.md §7).
2. **Cloudflare:** setup's own sign-in, the account and what is in it → the folder's size (config.md §7) → bucket,
   address, Worker with secrets and vars → `GET /v1/health` → `POST /v1/bootstrap` → this computer's token, the folder
   when it is new, `config.json`. Nothing is made in the account before the first two have looked at it.
3. **The dashboard:** the link, in this computer's browser or with a code for the phone (auth.md §3), until a passkey exists.
4. **After the passkey:** the program in the background, the line in the shell's profile, a server that was named with a
   flag or is there from before (machine.md §3.3, §6), the end of the Cloudflare sign-in, and the last lines.

Without sessions of our own (config.md §3) the agents' sign-ins and Claude's adapter are left out (config.md §7).

Behind the screen, and silent, go Cloudflare's tool, from the first moment of a run that needs it (config.md §7),
Claude's adapter, right after it and Lunafold's program, and the agent's hooks, once `config.json` is there:
`lunafold hooks install` reads and writes it, and a hook does nothing until the program in the background runs. Until
step 4 the program that sends files does not run, so no file has left this computer, only the folder's name as that of
the workspace, and the owner can still take another folder (config.md §7).

- **A run after a cut** goes through the same order; what is there already is not made again. When the hub says that a
  passkey exists, step 3 is over. When there is none, step 2 gets new tokens by the recovery of auth.md §6.
- **A computer that is set up** (D-645): 1, then what is missing or old here is put right. Step 2 comes only when the hub
  needs an upload, because the package is newer or the hub does not answer. A package that is older than what is here
  changes nothing and says so. `lunafold setup` starts the same (§4.2).
- **Without a terminal** and without an option setup prints its commands, changes nothing and exits 2.
- **A deployment with a server from before** keeps the steps of that server, a Fly one with its questions too. In a first
  setup `--machine own`, `--own-host` and `--own-one-liner` install one as before, `--machine fly` does nothing but say
  so, and the help names none of them (D-647).

Setup's other commands are parts of their own: the first word `add` goes to `setup/src/add/` and `join` to
`setup/src/join/`, each with its own options. A version without one of them answers it with one line and exit 2, and
names it nowhere else (`setup/src/commands.ts`).

`npx lunafold join [<workspace> | <address> | <address>/<code>]` (C2) puts another computer into a deployment that is
there (auth.md §4.7): what this computer has already → which hub, by the line's address or, with setup's own Cloudflare
sign-in, in the account (config.md §7, "The hub in the account") → the proof as a Worker secret, and that sign-in ends →
the request, the number, the owner's yes, checked here → the device's token into the Keychain → the folder (config.md
§7, "The linked folder") → laptop binary, Claude's part, config, hooks and the background program with `init`'s own
steps. With a line it never opens Cloudflare and never loads or starts wrangler. Before the yes it writes nothing of the
workspace, and the file sync sends nothing from the folder before its first download is through (state.md §9).

### 3.6 Forwarded ports

```mermaid
sequenceDiagram
  participant P as Browser on the laptop
  participant L as Laptop daemon
  participant W as DO Control
  participant R as Runner
  participant S as Dev server (agents' user)
  R-)W: device.status {ports}
  L->>W: POST /v1/forwards {port}
  W-)L: forwards.changed
  W-)R: forwards.changed
  L->>W: GET /v1/ws/tunnel
  R->>W: GET /v1/ws/tunnel
  P->>L: http://localhost:3000
  L-)R: CONNECT localhost:3000, through the DO
  R->>S: 127.0.0.1:3000
```

The runner reports what listens on the machine (machine.md §1.9), the owner opens a port, and from then on the laptop's
port follows the program (stream.md §12).

## 4. Repo layout and ownership

### 4.1 Directories

Each path has exactly one owner. Builders change only their own paths; contract changes go through the integration
step.

| Path | Owner | Content |
|---|---|---|
| `docs/` | owner | plan, design, research (read-only for builders) |
| `contracts/*.md` | contracts phase | this specification |
| `contracts/schema/`, `contracts/examples/` | schema agent | JSON Schema 2020-12 and examples generated from these files |
| `contracts/agent-profiles/` | contracts phase | one JSON file per agent kind (agent-profiles.md); `app/internal/contract/agentprofiles/` holds byte copies |
| `contracts/agent-list.json` | contracts phase | the list of agents (agent-profiles.md §11); `app/internal/contract/agentlist/` holds a byte copy, `app/internal/agents/agentlist/locks/` its npm lockfiles |
| `contracts/ts/` | schema agent | TypeScript wire types, `src/files-service.ts`, `src/machine-provider.ts`, conformance tests |
| `app/internal/contract/` | schema agent | Go wire types and the seam interfaces of §5 |
| `app/cmd/lunafold/` | A3 | `main`, CLI wiring |
| `app/cmd/fake-acp-agent/` | A2 | fake agent (agents.md §6) |
| `app/internal/sync/` | A1 | storage client, chunker, scanner, watcher, index and commits, conflicts, guards, locks, ignore rules |
| `app/internal/pace/` | A1, A2 | which first copies go now, which wait, and when to ask again (state.md §2.5) |
| `app/internal/data/` | A1; `inuse/`: A3 | big files (data.md): what is data, versions and records; `disk/` its bytes, room and trash; `inuse/` who uses a file |
| `app/internal/agentstate/` | A2 | state capture, sanitizer, tokenizer, agent-state sync |
| `app/internal/jobs/` | A3 | the wrapper, the keeper, the store and the tools of jobs.md |
| `app/internal/agents/claude/` | A2 | Claude adapter, transcript tailer, hooks, tool setup |
| `app/internal/proc/` | A3 | how each system starts, asks about and ends other programs; A2 uses it too |
| `app/internal/runtime/` | A3 | router client, ACP client, session runner, leases, handoff, power events, control socket, wrapper, tray, Keychain, config, the data pipe, environment values (`values/`), listening ports (`ports/`), the port tunnel (`tunnel/`), forwards (`forwards/`) and the process that holds them on a computer (`portproc/`) |
| `app/internal/envfile/` | A3 | environment files: finding, reading and merging them (values.md §4.1, §6.2) |
| `app/internal/agents/codex/` | A2 | Codex adapter (agents.md §8) |
| `app/internal/copies/` | A3 | own copies of a project: making, checking, merging, undoing, keeping (copies.md) |
| `router/` (except below) | B1 | Worker, DO, `wrangler.json`, router tests |
| `router/src/webdav/` | B3 | WebDAV endpoint |
| `router/web/` | B2 | web page (own `package.json`; build output becomes Worker assets) |
| `providers/` | C1 | `fly`, `own`, `local` providers; the only Fly Machines API client in TypeScript (router and setup) |
| `machine/` | C1 | Dockerfile, managed settings, image tests |
| `deploy/` | C1 | `compose.yaml`, `install.sh` (the only own-machine installer, machine.md §6), `gpu.sh` and `gpu-check.py` (a server's GPU, machine.md §7) |
| `setup/` | C2 | npm package `lunafold` (imports `providers/` by relative path; ships `deploy/install.sh`) |
| `e2e/` | integration step | E2E harness, local provider server |
| `e2e/codex/` | A2 | the scripted model and the pinned packages of the nightly test with the published Codex (D-581) |
| `e2e/agents/` | integration | Lunafold's tools in the published Claude Code and Codex, every night on three systems (D-1495) |
| `.github/workflows/` | C1 `image.yml`; C2 `release.yml`; integration `ci.yml`, `agent-tools.yml`; A2 `codex.yml` | |

### 4.2 Release artifacts and versions

- One semver for the Go binary, the image, the npm package and the router bundle (`appVersion`, `routerVersion` in
  `hello`/`welcome`). Compatibility between versions comes from the protocol rule (README.md §2), not from lockstep.
- The version is the tag without `v`, set only at build time: Go `-ldflags "-X main.version=<version>"` (`lunafold
  version` prints `lunafold <version>`; unset: `0.0.0-dev`); image build args `LUNAFOLD_VERSION` (label) and
  `LUNAFOLD_GO_LDFLAGS` (the binary inside, machine.md §1.1); router `wrangler deploy --dry-run --outdir dist --define
  'LUNAFOLD_ROUTER_VERSION:"<version>"'` (the bundle's `routerVersion`; unset: `0.0.0-dev`); npm: the release job sets
  `setup/package.json` `version`.
- One workflow per tag `v<version>`: `release.yml` builds the archives and the router bundle, calls the reusable
  `image.yml` (build, test, push, attest; outputs `digest`, the index digest, and `reference`), writes
  `release-digests.json` with `setup/scripts/write-release-digests.mjs` (its only writer), creates the GitHub Release
  and publishes npm when the repository variable `NPM_TRUSTED_PUBLISHING` is `true` (npm trusts the workflow only for
  a package that exists, so the first version is published by hand from the release's `lunafold-<version>.tgz`;
  docs/RELEASING.md). `release-digests.json`: `{"schemaVersion": 1, "version": "<version>", "repository":
  "hazemdawahi/lunafold", "archives": {"lunafold-<version>-<os>-<arch>.tar.gz": "<sha256 hex>", …the archives},
  "image": {"repository": "ghcr.io/hazemdawahi/lunafold-machine", "tag": "<version>", "digest": "sha256:<hex>",
  "reference": "ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<hex>"}}`; setup refuses a file whose
  `schemaVersion` or `version` differs from its own. The archives for macOS and Linux are all in it; the two for Windows
  only when they were signed (D-864).
- npm package `lunafold@<version>`: `dist/cli.js` (what `npx` starts: it says when Node is too old, so it is ES2018 and
  imports nothing but `./main.js`), `dist/main.js` (setup, with `providers/` and `uqr` bundled; uqr's license is
  `assets/licenses/uqr.txt`), `assets/router/worker.js` and
  `assets/router/web/` (the prebuilt router bundle and web assets), `assets/deploy/install.sh` (machine.md §6),
  `assets/acp/package.json` and `assets/acp/package-lock.json` (`machine/acp/`, the ACP adapter's lockfile; agents.md
  §2.1), `assets/wrangler/` (`setup/wrangler/`: Cloudflare's tool as a `package.json`, its lockfile and two stand-ins;
  config.md §7), `release-digests.json`, and the repository's `README.md` and `LICENSE` as they are at the tag (copied in
  when packing); the release job checks that each is in the packed tarball. It has no dependency and no
  `npm-shrinkwrap.json`, so npm loads this one file before the first line: what else setup needs of npm it installs
  itself, after that line (D-917).
- The `lunafold` CLI commands setup calls (C2 ↔ A3): `lunafold version` (prints `lunafold <version>`), `lunafold
  keychain set device-token` (the token on stdin), `lunafold hooks install|uninstall`, `lunafold machine status --json`
  (D-339), `lunafold add --hub` and `lunafold add --code` (one JSON object each, machine.md §6.7),
  `lunafold at-home <ip/prefix> <gateway mac>` (one word, `yes`, `maybe` or `no`, exit 0; power.md §1.3),
  `lunafold agent login claude --on <host> [--if-needed]` (on the owner's terminal; exit 0 when Claude can work
  on the server, machine.md §6), `lunafold doctor` (exit 1 when a check with severity error fails, 2 on usage errors) and
  the launchd agent's `lunafold daemon`; on Linux `lunafold daemon start` (exit 0 once it answers), `lunafold daemon stop`
  (exit 0 also when none runs) and `lunafold status --json` (exit 0 when it runs); on Windows the same three, `lunafold
  version` once for each new program (does Windows let it start? D-869), and `lunafold startup add [--no-modify-path]` and
  `lunafold startup remove` (exit 0 when what they write is there, or gone; config.md §7, D-860, D-861), which the help
  does not list. `lunafold setup [args]` runs `npx --yes lunafold@<its own version> init [args]`, and `lunafold add
  <[user@]host> [options]` the same with `add` (a dev build refuses both, exit 2).
- `lunafold first-look` (C2 ↔ A3, D-640) tells setup what this computer knows before there is a hub. It is internal, so
  the help does not list it. It prints one JSON document and exits 0; a wrong command line is exit 2, anything else
  exit 1 with nothing on stdout. It writes nothing, but for a new token (`--hub`), and needs no config, no token and no hub, but for `--hub` and
  `--room`:
  - `--cwd <dir> [--folder <dir>]` → `FirstLook` (schema config.json): the agents on this computer that work without an
    Add (agent-profiles.md §1), each with its sign-in, and the folders that setup may link, best first (config.md §7,
    "The linked folder"); with `--folder` only
    that one. It ends within `setupLookMs`: an agent that hangs is `unknown`, and `complete: false` says that not
    everything was seen, that agent too. The check of its sign-in is not cut short, since it can renew the sign-in: it
    runs in a process of its own and ends by itself or after `agentProbeTimeoutMs` (agent-profiles.md §2.2). A disk that
    does not answer at all is exit 1. Where the owner used an agent comes from the first `setupLookHeadBytes` of the
    newest `setupLookSessions` session files. Of each only the folder counts that the session was started in, and that
    only when it exists, belongs to this user, lies below the home folder on the same disk and may be linked.
  - `--size <dir> --max-bytes <n>` → `FolderSize`: the files, folders and bytes that would sync (state.md §10), by names
    and sizes alone. It stops at the first byte over `n` (`over`).
  - `--hub` → `DeploymentStatus`: `GET /v1/status` with this computer's token, for a setup run that holds none. **A token that is not
    there, or that the router refuses, is no word to the person:** while the day key stands in the newest list, the program signs for a new
    one (trust.md §10.2), keeps it and goes on (D-1641). Every other answer is an exit status, with nothing on stdout but for 5:

    | Exit | What it says | What setup does |
    |---|---|---|
    | 1 | the router does not answer | says so |
    | 3 | this computer comes in again as a new one: it was removed, its day key or its list is gone while the router has a list, or the router has another list (trust.md §10.1, §11.5) | goes into the join |
    | 4 | the token cannot be read, or a new one cannot be kept, as over SSH, where a Mac's Keychain is locked. Nothing was made anew | stops, and names no recovery |
    | 5 | it is a copy of a computer that is on or asleep (trust.md §1): `{"copyOf":string}`, the name from its own list | says it in one sentence and goes into the join |
    | 6 | nobody is at the router's address any more (config.md §3, "A hub that is gone") | says so |
  - `--projects <dir>` → `FolderProjects`: what syncs as one in a folder that setup may link, the last used first. That is
    each repository, a worktree with its own, and each folder directly below `dir` with a file or a session outside of a
    repository: plain folders of papers too. In a `dir` that is a repository itself it is nothing. `path` is relative to
    `dir`, `name` its last part, `lastUsedAt` when an agent last worked there, else when the folder itself last changed.
    At most `setupKeepListMax`; `more` counts the rest, and without `complete: true` the time was over before all of the
    folder was seen. The number of `FirstLook` counts the same, and `dir` when it is a repository. Setup shows them before
    the first upload (keep-here.md §9). It ends within `setupLookMs`.
  - `--room <dir>` → `RoomCheck`: what of the linked folder `dir` goes up for the first time, and whether the router has
    room for it (state.md §2.6). It needs the config and the token, reads `GET /v1/status`, asks `POST /v1/blobs/missing`
    for one blob, and reads the index only when not everything fits. A `dir` that is not linked is exit 2, a router that does
    not answer, or whose bucket does not, exit 1. It has no time limit of
    its own: setup waits at most `setupRoomCheckMs`.
- `lunafold join-check` (C2 ↔ A3, D-722) checks the owner's yes for a new computer (auth.md §4.7). It is internal, so
  the help does not list it. It reads one JSON object on stdin, never on a terminal: `yes`, `passkeys`, `host`,
  `requestId`, `claim`, `name`, `number` and, when setup knows it, the router's time `now`. It prints `{result: "ok" |
  "wrong_number" | "false", reason?, oldTokenSha256?}` and exits 0 for `ok` alone, else 1; a wrong command line or input
  is exit 2, and a record that cannot be read or written exit 1 with nothing on stdout. On `ok` it keeps the passkeys in
  `owner.json` when no record is there (auth.md §4.5). `oldTokenSha256` comes with `ok` when this computer still has a
  device token from before: the hash alone, for `JoinDeviceRequest`.
- GitHub Release `v<version>` on `github.com/hazemdawahi/lunafold`: `lunafold-<version>-darwin-arm64.tar.gz`,
  `lunafold-<version>-darwin-amd64.tar.gz`, `lunafold-<version>-linux-amd64.tar.gz`,
  `lunafold-<version>-linux-arm64.tar.gz` (each holds one file, `lunafold`), signed `lunafold-<version>-windows-amd64.tar.gz`
  and `lunafold-<version>-windows-arm64.tar.gz` (each holds `lunafold.exe` and `lunafoldw.exe`), `SHA256SUMS` (`sha256sum`
  format), `release-digests.json` and `lunafold-<version>.tgz` (the npm package as the release job packed it).
  Darwin builds use cgo (IOKit power events, tray) and are built on macOS runners. The Windows programs are built without
  cgo in every release. A job of its own signs them and checks the signatures; without it, neither archive is published,
  signed or not (D-864).
- Setup downloads the archive for the computer's system and architecture (the PC's own, also when Node.js is a build for
  another one), checks its SHA-256 against `release-digests.json`
  (written by the release job and shipped inside the npm package, so a replaced release asset cannot match; SEC-13),
  runs `gh attestation verify <archive> --repo hazemdawahi/lunafold` when `gh` is installed, and installs
  `~/.lunafold/bin/lunafold` (0755), on Windows both programs. When the file names no archive for this PC, setup says that
  this version is not there for Windows yet and changes nothing. `SHA256SUMS` stays for manual checks. Dev mode builds
  from the repo.
- Image `ghcr.io/hazemdawahi/lunafold-machine:<version>` (machine.md §1.1), always deployed as
  `:<version>@sha256:<digest>` from `release-digests.json`; setup records it in the Worker var `LUNAFOLD_MACHINE_IMAGE`
  (config.md §4) for the router's image check (machine.md §1.1). Docs pin the exact version (`npx lunafold@<version> init`).
- Supply chain (SEC-13): npm publishes with trusted publishing and provenance, except the first version (by hand,
  with 2FA); release archives and the image carry GitHub artifact attestations (`gh attestation verify`); workflows
  pin Actions by commit SHA; builds use lockfiles (`npm ci`, `go.sum`, pip `--require-hashes`).

## 5. Seams

### 5.1 Rules for the Go seams (`app/internal/contract`)

- Methods that block take a `context.Context` first. Errors are `*contract.Error {Code, Status, Retryable,
  RetryAfterMs, Details}` carrying a files-api.md §3.2 code (router errors verbatim; local failures use the closest
  code, else `internal`).
- Parameter and result shapes are the generated Go types of the named contract shapes (`CommitRequest`, `Lock`,
  `PathProfile`, `ResumeFrom`, `CanonicalEventInput`, …).
- `cmd/lunafold` (A3) builds everything: `Storage` → `Syncer` → `Tokenizer` → `AgentAdapter` → `AgentStateSync`, then
  the runtime, which implements `LeaseOracle` and `EventSink`.
- Consumers test against their own fakes of these interfaces; no builder waits for another.

### 5.2 `Storage` (A1 implements; A1, A2 and A3 use)

The device's HTTP client for files and blobs: auth header, retries of `retryable` errors after `retryAfterMs` (or
backoff), the same `idempotencyKey` on every retry.

| Method | Semantics | Contract |
|---|---|---|
| `MissingBlobs(ctx, hashes []string) ([]string, error)` | splits into calls of at most `blobMissingQueryMax` | files-api.md §5 |
| `PutBlobs(ctx, blobs []BlobSource) error` | single PUTs or batches, `uploadConcurrency` in parallel | files-api.md §5 |
| `GetBlob(ctx, sha256 string, r *ByteRange) (io.ReadCloser, error)` | whole-blob reads are checked against the hash | files-api.md §5 |
| `Index(ctx, ns string, opts IndexOptions{Prefix, Cursor, Limit}) (IndexPage, error)` | one page | files-api.md §7.1 |
| `Changes(ctx, ns string, since int64, opts ChangesOptions{Limit, Compact}) (ChangesPage, error)` | pages by `since`/`nextSince` (the feed has no cursor); `feed_expired`: caller re-reads the index | state.md §6 |
| `Commit(ctx, ns string, req CommitRequest) (CommitResult, error)` | | state.md §4 |
| `Locks(ctx, ns, prefix string) ([]Lock, error)`, `AcquireLock(ctx, ns, CreateLockRequest)`, `RefreshLock(ctx, ns, lockId, RefreshLockRequest)`, `ReleaseLock(ctx, ns, lockId, force bool)` | `force` needs the owner: devices get `403 forbidden` | files-api.md §8.6 |
| `History`, `Restore`, `Deleted` | CLI use, and the versions of a rules file (state.md §10.4) | files-api.md §8.3–§8.5 |
| `EntryAt(ctx, ns, path string, atSeq int64) (Entry, error)` | the entry with its chunks as it was right after a commit | files-api.md §7.3 |

### 5.3 `Syncer` (A1 implements; A3 uses)

| Method | Semantics | Contract |
|---|---|---|
| `Start(ctx, spaces []LocalSpace, profile PathProfile) error` | scan, watch, pull, upload; after `Stop` it starts again with the spaces and profile given then (space folders that moved, D-337); while running, or before a `Stop` has ended, `invalid_state` | state.md §3–§12 |
| `Stop(ctx) error` | stop watching; pending work stays queued on disk; the spaces are unknown (`not_found`) until the next `Start`; a `Stop` cut short by `ctx` is finished by the next | |
| `OnHead(ns string, seq int64)` | `sync.head` hint: pull now | stream.md §5 |
| `Flush(ctx, ns string, first ...string) (seq int64, err error)` | commit every pending local change now, no debounce, changes at or under the `first` paths (the cut turn's) in the first commits; returns this device's last committed seq | handoff.md §2.1 R4–R5 (CR-7) |
| `FlushRest(ctx, ns string) (seq int64, err error)` | the second flush of a release, once the agent is gone: what changed since the last `Flush`, where a watcher runs without a look at the whole folder | handoff.md §2.1 R4, state.md §4.1 |
| `PendingPaths(ns string) []string` | sorted paths whose latest change is not committed at its path (lock-blocked `.git` puts, refused paths, conflict copies of the latest `Flush`, what waits for room: state.md §2.5, and those of `UnsentPaths`); feeds `continuation.pendingPaths` | handoff.md §2.1, §11 |
| `UnsentPaths(ns string) []string` | those of them whose latest bytes are only on this device: files that changed since they were read, and on Windows files that another program holds (state.md §8.1); any of them makes `continuation.spaceComplete` false. `Unsent` marks what belongs to a SQLite database that a program has open (`Database`, state.md §8.3) | handoff.md §2.1 R4, state.md §4.1 |
| `WaitApplied(ctx, ns string, seq int64) error` | returns once the local tree reflects ≥ `seq` | handoff.md §2.2 A2 |
| `AppliedSeq(ns string) int64` | | |
| `DownloadedBytes(ns string) int64` | blob bytes that came since `Start`, over the line or from this disk (state.md §5.5); growth counts as handoff progress like `AppliedSeq` | handoff.md §2.2 A2 |
| `Status() []NamespaceSyncStatus` | for `device.status` and the control socket | config.md §3, stream.md §7.6 |
| `Warnings() []Warning`, `Guards() []LocalGuard` | the spaces' sync warnings (with `details.spaceId`) and local guards, merged into `device.status` and `DaemonStatus` | files-api.md §3.2, config.md §3 |
| `OnGuardResolved(GuardResolvedMsg)` | restore local files unless `confirmed` | state.md §9 |
| `OnLockChanged(LockChangedMsg)` | refresh the lock view | state.md §11 |
| `Pause(ns, reason string, until time.Time)`, `Resume(ns string)` | stop and restart uploads and applies of `ns` (e.g. `protected_review`); a pause ends by itself at `until`, unless that is zero, and one for `user` outlives a restart; never block | state.md §10.4, config.md §3 |
| `SettingsChanged()` | the router's settings changed: try refused uploads again now; never blocks | config.md §3 |
| `Use(ctx, ns, folder string) error` | bring the project of `folder` to a server that has only the projects used on it, whole or not at all; returns once it looked at the disk and all of it is there, and at once on every other device | server-projects.md §3 |
| `Rescan(ctx, ns string) error` | full scan now (after a wake, `lunafold sync rescan`) | state.md §9 |
| `Apply(ctx, ns string) (appliedSeq int64, err error)` | pull to the router head now; the new holder loops on it and reports `sync_timeout` after `handoffSyncStallMs` without progress | handoff.md §2.2 A2 |
| `OnLeaseLost(l LostLease)` | the lease `l` (session, epoch, space, `cwd`, `LastAck`, `Until`) was lost while a turn ran. Zero `Until`: its agent may still write. Called again with `Until` once the agent is gone. Nothing below `cwd` is committed until `SettleLoss`. Never blocks | state.md §8.2, modes.md §5.5 |
| `OpenLosses() []LostLease` | the reported losses that no `SettleLoss` named yet, those that an earlier process left too. Never blocks | modes.md §5.5 |
| `SettleLoss(sessionID string, epoch int64, kept bool)` | `kept`: no other device had the session since that lease, so every change below `cwd` is ordinary. Else what changed after `LastAck` and up to `Until` becomes conflict copies (`lease_lost_edits`); later edits and deletes are ordinary. Never blocks | state.md §8.2, modes.md §5.5 |

The Syncer also has `SyncerHold` (`jobstart.go`), found by a type assertion, for a project that stands still while a command
keeps its files (state.md §8.4, jobs.md §13.11):

| Method | Semantics |
|---|---|
| `Hold(ctx, ns, folder string, upTo int64, begin func()) (read int64, err error)` | between two rounds: asks `SyncDeps.Held`, and what waited for a command that is not named any more comes in with the next round, at once. Then, when the project of `folder` stands still already, or nothing of it waits (as `AppliedIn` means it) and the feed is read up to the commit `upTo`, it calls `begin`, after which `Held` names `folder`, and answers nil: from then on nothing that changed elsewhere gets into that project. Else an error, and `begin` was not called: the caller asks again. The first question of a start has `upTo` 0, for every commit that the router told of by then, and each later one gives the `read` of the answer before (D-1636). `begin` does nothing when the caller went away meanwhile |
| `AppliedPast(ns, folder string) (seq int64, holds string)` | `AppliedIn` without what waits for a command, and for the whole project around `folder` (state.md §8.4), as `Hold` looks at it: how far a start has to wait |
| `WaitsIn(ns, folder string) string` | the first name that waits for a command in the project around `folder` that stands still, the whole one (state.md §8.4) and not only the closest repository; an index of git's is not named (D-1638); empty with none |

And two more (`nothere.go`), found in the same way:

| Method | Semantics |
|---|---|
| `SyncerWaiting.WaitingIn(ns, folder string) []string` | all the names of which `WaitsIn` gives the first |
| `SyncerHome.AtHome(ns, folder string) []HomeFiles` | the files at and below `folder`, with "" the whole space, that never leave this device, by reason (config.md §3, `stays`) |
| `SyncerNotHere.NotHereIn(ns, folder string) []NotHere` | the files at, below and above `folder` that this device does not have, or has in an older version, although nothing of them is on its way: each with its path, its rule and the link above it (state.md §8.1). Sorted by path; what is below a named folder is left out |

`SyncDeps.Held(ns) []string` gives the folders in which commands run that keep their files. The Syncer asks at the beginning of
each round, under no lock of its own. A3 answers from the notes, which it read before `Start` (jobs.md §13.3), and calls the
Syncer under no lock that `Held` or `begin` needs. When it names a folder no more, what waited comes in: the end needs no call.

A3 builds it with `contract.NewSyncer(SyncDeps{Storage, Router, Clock, Leases, Role, StateDir, Settings, Spaces,
OnlyUsed, Overrides, Owner, Rules, Held, Logger, OnStatus})` (`deps.go`). `OnStatus(ns)` is called, outside every lock, after what
`Status`, `Warnings` or `Guards` says of `ns` has changed; `AgentDeps` has the same one. `Owner` (`FileOwner{UID, GID}`) is set by a root machine runner to the
agent user: A1 and A2 give every file, symlink and directory they create that owner, on the new entry's own descriptor
(machine.md §1.2). `Rules` (`RuleFiles`) is the adapter of an agent that keeps what its owner allows it in files of a
project (state.md §10.4). `OnlyUsed` is set for a machine without sessions of Lunafold's own while `ServerProjectLists` is on, which it is not
(server-projects.md, asleep).
`Logger` is A3's own log (`logs/daemon.log` on a laptop, the runner's log on a machine) with
`component` set to `sync` for A1 and `agentstate` for A2 (`AgentDeps.Logger`): what they log reaches the one log a bug
report carries (D-324). A1 and A2 log codes, namespaces and paths, never file contents or tokens. A3's log loses every
path and every list at `info` and above, in its own lines too (machine.md §1.8, SEC-24, D-563, on laptops too), so a path
shows at `debug` only, and an error of A1 or A2 shows as its operation and cause or its code.

### 5.4 `AgentStateSync` (A2 implements; A3 uses)

| Method | Semantics | Contract |
|---|---|---|
| `Start(ctx, adapter AgentAdapter, tok Tokenizer, leases LeaseOracle, events EventSink) error` | find, tail and upload sessions by class rules | state.md §13 |
| `Stopped() <-chan struct{}` | closed once the loop of `Start` ended and saved its state (nil before `Start`); the runtime waits for it at shutdown | |
| `Registrations(ctx) ([]SessionRegistration, error)` | what A3 sends as `session.register` | stream.md §7.5 |
| `SyncConfig(ctx) error` | pull and materialize the `config` and `shared` classes (machine at start); a laptop uploads its own changes of the `config` class (state.md §13.7) and syncs `shared` both ways. It holds the agent state lock only for short steps, waits for a config materialization that is already running, and when ctx ends returns within 5 s, its records saved by then or as soon as its pass has the lock again (D-140) | state.md §13.1, §13.6, §14 |
| `FlushSession(ctx, sessionId string, epoch int64) (FlushResult, error)` | tail to the last complete line, send remaining canonical events, commit the resume set with `epochs[sid]`, and on a laptop what changed in the two files that a machine joins (state.md §14.6); `FlushResult {AgentSeq int64, Transcript *TranscriptRef}` feeds ResumeFrom | handoff.md §2.1 R4–R5 |
| `PrepareSession(ctx, sessionId string, epoch int64, from ResumeFrom, lastHolder bool) error` | wait for `from.agentSeq` and the transcript version; commit a strictly appended local tail when `lastHolder`, else materialize; divergent files go to a conflict branch | handoff.md §2.2 A2–A3, state.md §13.3–§13.4 |
| `Apply(ctx) (appliedSeq int64, err error)` | pull the agent namespace to the head now and materialize the shared class and at most the first group of the config class (handoffs); it never waits for a config materialization: while one runs it takes of the config class only the two files that a machine joins (D-140, D-908) | state.md §13.3, §13.6, §14.6 |
| `Upload(ctx, sessionId, scope string) error` | `session.upload_request` (`resume` or `full`) | state.md §13.3 |
| `OnStaleEpoch(ctx, sessionId string, currentEpoch int64) error` | conflict branch, then re-materialize | state.md §13.4 |
| `OnHead(ns string, seq int64)` | `sync.head` for the agent namespace (A3 routes `agt_*` heads here, space heads to `Syncer`); never blocks | stream.md §5 |
| `Status() []NamespaceSyncStatus` | the agent namespace's sync state for `device.status` | stream.md §7.6 |
| `Warnings() []Warning` | agent-state warnings (`session_large`, `conflict_branch`, `unsafe_path`, …) for `device.status` | files-api.md §3.2 |

A3 builds it with `contract.NewAgentStateSync(AgentDeps{…})` and the adapter with `contract.NewAgentAdapter` (`deps.go`).
`deps.go` also holds `HookHandler` (A2 implements, A3 serves `lunafold hook`), `LeaseRequester` and `PermissionRelay`
(A3 implements, A2's hook handler and the wrapper use them; agents.md §4).

### 5.5 `AgentAdapter` (A2 implements; A3 and `AgentStateSync` use)

Method table in agents.md §1.

### 5.6 `LeaseOracle` (A3 implements; A2 uses)

| Method | Semantics | Contract |
|---|---|---|
| `Held(sessionId string) (epoch int64, ok bool)` | ok only while the lease is granted or active here and not self-fenced | modes.md §5 |
| `LastHolder(sessionId string) (epoch int64, ok bool)` | this device released or lost the lease at `epoch` and has seen no higher grant; the router has the final word (`409 stale_epoch`) | modes.md §5.3 |
| `Registrar(sessionId string) bool` | this device registered the never-leased session (epoch 0 uploads, rule c) | modes.md §5.3 |
| `Watch(fn func(LeaseChange)) (cancel func())` | `granted`, `released`, `lost`, `fenced`, `resumed` | modes.md §5.5 |
| `CheckDeadlines()` (optional; A3's `leases.Manager` has it) | fences every lease whose fence deadline passed and returns once `Syncer.OnLeaseLost` is queued for each, and for every self-fence and loss another goroutine is handling, whether the lease is still held or not (the manager's loss hook queues it; the hooks of all the losses decided together run before any watcher that stops a session, and it does not wait for the watchers another goroutine runs); A1 calls it before each space commit | modes.md §5.5 |
| `Suspended(sessionId string) bool` (optional; `leases.Manager` has it) | true while the lease waits for `welcome.leases` or an `ok` renew after a wake or reconnect; A2 neither uploads nor branches the session meanwhile | modes.md §5.5 |

### 5.7 `EventSink` (A3 implements; A2 and the ACP client use)

| Method | Semantics | Contract |
|---|---|---|
| `Canonical(ctx, sessionId string, epoch int64, events []CanonicalEventInput) ([]int64, error)` | `session.events` in order, at most 200 per message; returns seqs after the ack; `stale_epoch` → error | stream.md §8 |
| `Ephemeral(sessionId string, epoch int64, events []EphemeralEvent)` | never blocks; coalesced every `ephemeralFlushIntervalMs`; dropped while offline | stream.md §8.6 |
| `State(ctx, msg SessionStateMsg) error` | `session.state` | stream.md §5 |
| `KnownKeys(ctx, sessionId string) (map[string]EventKeyInfo, error)` | `GET /v1/sessions/{id}/event-keys`: `{Seq, ContentHash, Retracted}` per key the router already has, so a new holder's tailer skips known events and re-sends changed ones | files-api.md §10.4 |

### 5.8 `Tokenizer` (A2 implements and uses)

| Method | Semantics | Contract |
|---|---|---|
| `Profile() PathProfile` | this device's paths | stream.md §7.7 |
| `TokenizeFile(logicalPath string, data []byte) ([]byte, error)` | JSONL and JSON line by line, lossless; other text by string transform; binary untouched | state.md §15.2–§15.3 |
| `DetokenizeFile(logicalPath string, data []byte) ([]byte, error)` | the inverse with this device's profile | state.md §15 |
| `TokenizeString(s string) string`, `DetokenizeString(s string) string` | | state.md §15.2 |

Property tests: `DetokenizeFile(TokenizeFile(x)) == x` on one device; the state.md §15–§16 vectors pass.

### 5.9 TypeScript seams

| Interface | File | Implements | Uses | Contract |
|---|---|---|---|---|
| `FilesService` (incl. `locks.tombstone`) | `contracts/ts/src/files-service.ts` | B1 | B3 (tests against the in-memory fake) | webdav.md §12 |
| `MachineProvider`, `MachineProviderSetup`, `CreateProvider`, `FakeMachineProvider`, `MACHINE_IMAGE_REF`, `sameImage` | `contracts/ts/src/machine-provider.ts` | C1 (`providers/`) | B1 (`createProvider`), C2 (`createFlyProvider`; setup members) | machine.md §2, §3.3 |
| `PATH_RULES`, `isNeverSynced`, `isProtected` | `contracts/ts/src/index.ts` (Go: `contract.IsNeverSynced`, `contract.IsProtected`; both checked against `examples/state/PathRules.json`) | — | A1, B1, B3 | state.md §10.3–§10.4 |
| `ownerYesStatement`, `OWNER_YES_MODES`, `SESSION_MODE_NAMES` | `contracts/ts/src/index.ts` (Go: `contract.OwnerYesStatement.Text`, `ParseOwnerYesStatement`, `OwnerYesModes`, `SessionModeName`; the statement is checked against `examples/auth/OwnerProof.json`) | shared code | B1 (writes the statement), A3 (checks it), B2 (names) | auth.md §4.5, modes.md §6.1 |
| `agreement`, `pastedLine`, `isPrivateAddress` | `contracts/ts/src/server-add.ts` | shared code | C2 and B2 (the agreement), B1 (the line) | machine.md §6.6, §6.8 |

### 5.10 Other Go seams

`app/internal/contract/seams.go` holds every interface of §5.2–§5.8 (Go signatures are authoritative for argument
types; D-74) and these, each with semantics, concurrency and errors in doc comments:

| Interface | Implements | Uses |
|---|---|---|
| `RouterClient` (`Call`, `Send`, `Handle`, `Welcome`, `State`, `OnState`): the device WebSocket, stream.md §4–§5 | A3 | A1, A2, A3 |
| `ACPClient` and `ACPHandler`: the hand-written ACP client and the callbacks it makes (agents.md §2) | A3 | A3 |
| `AgentProcess` (`Stdin`, `Stdout`, `Pid`, `Wait`, `Signal`, `Kill`): what `AgentAdapter.Spawn` returns | A2 | A3 |
| `AgentSignIn` (`SignIn`, `SignOut`), optional: an adapter whose agent signs in by itself on a machine (agents.md §3.10) | A2 | A3 |
| `CutReplier` (`CutReply`), `SessionGuard` (`WhileClosed`), `TranscriptChecker` (`CheckTranscript`), `SessionSplitter` (`Split`): what an adapter also has when its agent needs it (agents.md §1), found by a type assertion; each in a file of its own | A2 | A2, A3 |
| `StoredAhead` (`StoredAhead`), `SessionPlaced` (`PlacedAt`, `GoesOwnWay`), `SessionResting` (`FlushConversation`): what the agent state sync also has for a person's own terminals (agents.md §4.1, modes.md §5.7), found by a type assertion | A2 | A2, A3 |
| `WakeTeller` (`WokeAt`): what the engine's `LeaseRequester` also has for them (agents.md §4.1), found by a type assertion | A3 | A2 |
| `PortTunnel` (`Connect`) and `PortConn`: a laptop's connections to a machine's ports, stream.md §12.2 | A3 | A3 |
| `PowerEvents` (`will_sleep`, `did_wake`, `will_shutdown`) | A3 | A3 |
| `SecretStore` (Keychain accounts, config.md §2) | A3 | A1, A3 |
| `Clock` (`Now`, timers, tickers; `contract.SystemClock` is the real one) | — | all |

`app/internal/contract/dataseams.go` holds those of the data layer (data.md), and the two by which
it and the Syncer hand a file over (data-moves.md §4.5), `SyncData` and `SyncerData`:

| Interface | Implements | Uses |
|---|---|---|
| `DataStore` (`Source`, `Sink`), `DataSource`, `DataSink`: this device's end of a transfer, on any path | A1 (`data/disk`) | A3 (`datapipe`) |
| `DataKeeper` (`Keep`, `SaveManifest`, `ReadManifest`, `Past`): hash and keep a settled file | A1 (`data/disk`) | A1 (`data`) |
| `DataRecords` (`InTree`, `Here`, `Held`, `Stat`, `Begin`, `End`, `Steps`): the copies of this device and Lunafold's own changes of them | A1 (`data`) | A1 (`data/disk`) |
| `DataUse`: what processes hold below a folder | A3 (`data/inuse`) | A1 (`data`, `data/disk`) |

`Copies` (own copies of a project, copies.md §14) stands in `app/internal/contract/copies.go`, with its shapes and
`CopiesDeps`: A3 implements and uses it. It has no fake: its tests run the real git in temporary folders.

`app/internal/contract/fakes` has a fake of every other seam except `ACPClient`/`ACPHandler`; A3 tests its ACP client against
`fakes.ACPAgent`, an in-process ACP v1 agent on a `fakes.Process` that runs the agents.md §6 `fake:` commands without
transcripts (IM-9), and end to end against A2's `app/cmd/fake-acp-agent`. The storage fake enforces the commit order of
state.md §4.2 (`As`, `SetSessionLease`, `Guards`, `ResolveGuard`).

Three more seams are for jobs (jobs.md). In `app/internal/contract/jobs.go`: `CommandKeeper`, an optional interface of an
`AgentAdapter` (A2 implements, A3 uses; agents.md §1; not switched on), and `JobStore`, the jobs of one device (A3
implements and uses). In `app/internal/contract/jobstarts.go`: `JobStarts`, the starts of one device that wait or ended
without a command. `app/internal/runtime/jobhost` brings the two together for the daemon and for the runner.
