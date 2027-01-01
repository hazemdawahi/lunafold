# Cloud machine: image, MachineProvider, Fly, own machine

Implemented by: C1 (image `machine/`, providers `providers/`, `deploy/`), A3 (the `lunafold runner` inside the image),
B1 (calls the provider from the DO), C2 (creates everything at setup, through `providers/` and `deploy/install.sh`).
Sources: docs/research/fly.md, docs/research/acp.md §2, DESIGN §16.13. Limits are config.md §9 names. Settled at
integration: docs/integration/decisions-machine.md.

## 1. Image contract (`ghcr.io/hazemdawahi/lunafold-machine`)

### 1.1 Base, packages, versions

- `FROM node:24-trixie-slim@sha256:<digest>` (Debian 13 + Node 24 LTS, pinned by digest at build; npm 11 bundled).
- apt (`--no-install-recommends`): `git ripgrep jq curl ca-certificates openssh-client zip unzip procps less tini
  python3 python3-venv libdrm-common pci.ids poppler-utils qpdf pandoc libreoffice-calc-nogui libreoffice-writer-nogui
  libreoffice-impress-nogui fonts-liberation2 fonts-dejavu-core`.
- Python venv `/opt/lunafold/venv` (first on `PATH`): `openpyxl==3.1.5 pandas==3.1.2 markitdown==0.1.10 pypdf==7.4.0
  pdfplumber==0.11.11 reportlab==5.1.3 pypdfium2==5.15.2 python-pptx==1.0.2 pillow==13.0.0 defusedxml==0.7.1 lxml==6.2.1
  xlsxwriter==3.3.6 python-docx==1.2.0` (PyPI latest on 2026-12-16; C1 may bump and must record versions in the image
  labels), installed from a committed requirements file with `pip install --require-hashes --only-binary=:all:`
  (SEC-13). npm globals `docx` and `pptxgenjs` (versions pinned and recorded by C1) from a committed lockfile, found by
  agents through a `/usr/local/lib/node` symlink (the agent environment drops `NODE_PATH`, agents.md §2.2). OCR is
  COULD.
- Supply chain (SEC-13): every npm install in the build, and the runner's installs from the image's lockfiles (§1.7),
  is `npm ci --ignore-scripts` from a committed lockfile written by the image's npm major (npm 11 records `libc`, so no
  musl builds are installed); GitHub Actions are pinned to commit SHAs; base-image digest bumps arrive by pull request.
- **No Anthropic software in the image** (DECISIONS.md D-110): neither Claude Code nor the ACP adapter, whose tree
  holds the Claude Agent SDK (both "SEE LICENSE IN README.md"), and no `claude` (the runner links
  `/usr/local/bin/claude` once it has installed one, §1.7). The image carries only their
  committed `package.json` and lockfile (root, 0644, in root 0755 directories), from which the runner installs them
  onto the volume from its first start on (§1.7): `/opt/lunafold/claude-code/` pins Claude Code 2.1.347 (the version
  paired with the adapter's SDK; ≥ `claudeCodeMinVersion`), `/opt/lunafold/acp/` the ACP adapter
  `@agentclientprotocol/claude-agent-acp@0.118.1` (agents.md §2.1). `/opt/lunafold/gemini/` has the lockfile of Gemini
  CLI, which is installed from it only where the owner adds it (agents.md §3.12).
  `ENV DISABLE_UPDATES=1 DISABLE_AUTOUPDATER=1`.
- `lunafold` binary at `/usr/local/bin/lunafold` (0755), a static `CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH` build of
  `app/cmd/lunafold` with `-trimpath -ldflags "-s -w -X main.version=<version>"`: build arg `LUNAFOLD_BINARY=source`
  compiles it in a `--platform=$BUILDPLATFORM` Go 1.27.5 stage (release builds, `image.yml`; flags in
  `LUNAFOLD_GO_LDFLAGS`), `LUNAFOLD_BINARY=context` (default) copies `machine/dist/linux-<arch>/lunafold` from the build
  context (local builds and tests). `lunafold version` in the image prints `lunafold <version>`, the image tag.
- `/usr/local/bin/lunafold-sh`: a link to `lunafold`. Under that name it is the keeper of a job (jobs.md §3).
- `/opt/lunafold/empty.npmrc`: an empty file, root, 0444 (the global npm config of every npm call, §1.2).
- `/etc/claude-code/managed-settings.json` (0644 in a 0755 directory): `cleanupPeriodDays: 3650` (Claude's own sweep
  must not delete synced state on the machine), and what guards a login or key there (D-358):
  - `allowedProviders: ["anthropic"]`: Claude Code starts no session whose requests would go to an LLM gateway or a
    cloud provider, whatever a project's or the owner's settings say, so the login goes to Anthropic's own host only.
  - `disableClaudeAiConnectors: true`: a login on a server opens no claude.ai connector there.
  - the deny rules `Read(~/.claude/.credentials.json)`, `Edit(~/.claude/.credentials.json)` and
    `Read(//proc/**/environ)`: Claude's file tools, and the shell commands and redirects it can analyse, neither open
    nor replace the login, and open no other process's environment. They stop no other program (§1.2).
- `/opt/lunafold/host/` (root, 0644 files): the pieces that run on a server's host (§6.9), and beside them the files
  that the piece `20-gpu.sh` needs: `gpu.sh`, `gpu-check.py` (§7) and `gpu-unit.sh` (§7.9).
- `/etc/gitconfig` and `/etc/lunafold/gitignore`, root, 0644: git's ignore list for the whole machine, so that a project's
  environment files stay out of a commit (values.md §6.8). `/etc/gitconfig` also includes `/run/lunafold/gitconfig`, the
  owner's git author, which the runner writes (agents.md §5); git passes over it while it is not there.
- For a project's environment (environment.md): the packages `build-essential pkg-config libpq-dev postgresql-17
  postgresql-17-pgvector redis-server`, without a first Postgres cluster (`create_main_cluster = false`), without LLVM,
  `lto-dump` and the sanitizers' libraries, and without the key pair that Debian makes at the install; and `uv` in the venv.
  No database starts by itself. They add 108 MB packed and 312 MB unpacked (measured for linux/arm64); more than 120 MB
  packed is too much.
- `/etc/claude-code/CLAUDE.md` (root, 0644), at most 25 lines: what the agent should know of a server (environment.md §10.6).
  Claude Code reads it as its managed instructions in every session. Any other agent gets it with its first message.
- Labels: `org.opencontainers.image.source=https://github.com/hazemdawahi/lunafold`, `org.opencontainers.image.version`
  (build arg `LUNAFOLD_VERSION`), `org.opencontainers.image.revision` (`LUNAFOLD_REVISION`),
  `dev.lunafold.claude-code-version`, `dev.lunafold.acp-adapter-version` (the versions the runner installs, §1.7).
- Platforms `linux/amd64` (required by Fly) and `linux/arm64` (own machines, local E2E). Expected size about 1.9 GB
  uncompressed (measured 1.79 GB for linux/arm64 with the real runner, 0.59 GB compressed; before the packages for projects
  1.48 GB and 0.49 GB; Fly rootfs limit 8 GB). Tags: `:<lunafold version>` (semver, same as the npm
  package and the Go binary) on the multi-arch index, plus the digest. Setup always deploys an exact version **and its
  index digest**: Fly config and compose reference `ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>`
  (`MACHINE_IMAGE_REF`, `contracts/ts/src/machine-provider.ts`), with the digest taken from the npm package's
  `release-digests.json` (architecture.md §4.2, SEC-13). `image.yml` builds, tests, pushes and attests the image and
  outputs the index digest; `release.yml` is the only writer of `release-digests.json`. A manual rebuild
  (`workflow_dispatch`) may move the `:<version>` tag; digests pinned by published packages must stay in GHCR.
- SEC-12 image check: setup records the reference it deployed in the Worker var `LUNAFOLD_MACHINE_IMAGE` (Fly and own;
  config.md §4). At every runner `hello` the router reads `ProviderStatus.image` and, when `sameImage(expected, actual)`
  is false (different `@sha256:` digest, or different strings when the expected reference has no digest), raises the
  status warning `security_event` with details `{event: "machine_image_mismatch", expected, actual}`. Own machines
  report no image and are not checked.
- The GHCR package must be **public** (Fly cannot be given registry credentials): a one-time owner action after the
  first push.

### 1.2 User and paths

- **Users (SEC-8, supersedes D-61's single user)**: the container starts as root; tini and the runner run as root. The
  runner sets `PR_SET_DUMPABLE` to 0 (so `luna` cannot read its `/proc/<pid>/environ` or memory) and its core limit to 0,
  which every agent inherits and cannot raise: one that crashes leaves no core file, which would hold its login or key
  and lie in a folder that syncs (D-358). It keeps the device token and the agent credential out of every agent
  environment except the one credential agents.md §2.2 passes, and starts agents as `luna` (uid 1000, gid 1000, no
  supplementary groups, home `/home/luna`, shell `/bin/bash`; `WORKDIR /home/luna`; the base image's own uid-1000 user
  is removed). Claude never runs as root (it refuses bypass mode as root
  and the adapter clamps it). Files the runner materializes belong to `luna`: the runner passes `luna`
  (`contract.FileOwner{UID: 1000, GID: 1000}`) as `SyncDeps.Owner` and `AgentDeps.Owner`, and A1 and A2 give every
  file, symlink and directory they create (space files, materialized agent state, missing parents) that owner on the new
  entry's own descriptor: `fchown` of the temp file before its rename and of the new directory's handle, a symlink
  through a descriptor of the link itself checked to be that lone link. Never by path, since `luna` controls the tree;
  entries that exist already keep their owner.
- npm: every npm call on the machine, as root (§1.7) or as `luna` (tool setup, agents.md §5), passes
  `--no-update-notifier --userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc` (Go:
  `contract.MachineNpmConfigArgs()`; npm refuses one file for both, "double-loading config"), so files `luna` controls
  (`~/.npmrc`) cannot steer it and npm makes no request for its own version; root's npm uses the root-owned cache
  `<LUNAFOLD_DATA>/cache/npm`. Of the runner's environment, npm gets `PATH` (as `luna` also `LANG` when set,
  agents.md §5) and those of the proxy and CA variables `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` (each in either case)
  and `NODE_EXTRA_CA_CERTS` that are set (Go: `contract.NpmPassthrough`; setup's npm on the laptop gets these and a few
  more, agents.md §2.1); the owner's `machine-setup.sh` gets them too (agents.md §5). Residual risks, stated: the agent, and
  every program it runs as `luna`, can read its own Claude credential (it is in its environment) or login (it is a
  file in its home, D-358); a login printed into a session goes up as a secret token (state.md §15.1) only where it has
  its known form, and encoded or cut in pieces it reaches the owner's router with the transcript, because the runner
  does not know the value; proxy credentials in `HTTPS_PROXY` or `HTTP_PROXY`
  (`http://user:password@host`) reach `machine-setup.sh` and whatever it leaves running as `luna`, and any process of
  `luna`, agents included, can read them from that process's `/proc/<pid>/environ`, as from npm's calls as `luna`.
- `PATH`: the image `PATH` holds only root-owned directories (`/opt/lunafold/venv/bin:/usr/local/sbin:/usr/local/bin:
  /usr/sbin:/usr/bin:/sbin:/bin`), and the runner never adds a `luna`-writable one to its own. Agents (and the tool
  setup as `luna`) get that `PATH` plus `:<LUNAFOLD_DATA>/npm-global/bin` at the end, and an agent the folders of its
  project's tools in front (environment.md §10.5).
- `/run/lunafold/`, root 0755, made at each start of the runner: `project.md`, `gitconfig` and `path/`, all for `luna` to
  read (environment.md §10.5, §10.6; agents.md §5). It goes with the container.
- **The graphics card's device files.** At each start, before the first agent, the runner opens the ones that its
  container has to everyone, as §7.6 does: `/dev/nvidia*`, `/dev/kfd` and `/dev/dri/renderD*`, character devices only,
  never through a link. The server's own files stay as they are. A file that cannot be opened is a line in the log and
  holds up nothing. `nvidia-smi` and the driver's libraries come with the mode of §7.5.
- `/.fly` (Fly's machine API socket `/.fly/api`, created by Fly's init): at start, when it exists, the runner sets it to
  root:root 0700, so `luna` cannot call the machine API (verified against an emulated socket only).
- Writable for `luna`: `/home/luna`, the space roots and mirror directories the runner creates for it (owned by `luna`,
  0755; one that was only a parent before, and root's, is given to `luna` once it is a space root or the agents' home),
  `<LUNAFOLD_DATA>/npm-global`, `/private/tmp` (created with mode 1777 for `CLAUDE_CODE_TMPDIR=/private/tmp` in
  mirror mode, agents.md §2.2). `/work` and `/Users` are created in the image root:root 0755, so an agent cannot replace
  a space root below them (sec-device F1). On Fly `/Users`, `/work` and `/home/luna` are the volume's directories of
  §1.3, with the same owners and modes, and `/data/trees` above them is root 0700.
- `/data` layout (a disposable cache: losing it costs only a re-sync, a new install of the agent software, §1.7, and a
  new seal key, values.md §3.4). A Fly volume starts empty (Docker named volumes copy the image's `/data` once), so the
  runner creates every directory below and resets its owner and mode at every start, before it reads anything from
  `/data`:

| Path | Owner, mode | Content |
|---|---|---|
| `/data/` | root 0755 | |
| `/data/state/` | root 0700 | runner sync database, tailer checkpoints, `device-token` (0600, after enrollment or rotation), `health.json` (0600), `welcome.json`, `agentstate/` (the agent state sync's records, and in `base/` what the machine last took of the laptops' permissions, state.md §14.6), `agent-sign-in.json` (0600: when an agent last signed in here, `{"<agent>": <ms>}`, agents.md §3.10), `owner.json` (0600: the owner's passkeys and yes, auth.md §4.5; one that is not root's is never read); `claim` and `who` (0600: a new server's claim and how far it came, §6.5); for big files `data/`, `data.db` and the socket `data.sock` of the data pipe (data.md §5.1, §6.3; not switched on) |
| `/data/status.json` | root 0644 | what `lunafold status` on the server prints (§1.8) |
| `/data/state/values/` | root 0700 | `key` (0600): the private half of the machine's seal key; `<deploymentId>/`: what it was given of each environment file, in the clear (values.md §3.1, §6.2) |
| `/data/cache/` | root 0700 | `npm/claude-code/`, `npm/acp/` root's npm caches of the agent software installs, emptied after each install that succeeded (§1.7) |
| `/data/claude/` | root 0755 | `<version>/`: Claude Code, the pinned version and laptop versions (§1.7; the newest `claudeVersionsKept`, the laptop's and the pinned one kept); `.lock`; readable and executable by `luna` |
| `/data/acp/` | root 0755 | `<claudeAgentAcpVersion>/`: the ACP adapter (§1.7); `.lock`; readable by `luna` |
| `/data/agents/` | root 0755 | `<kind>/`: Lunafold's copy of an agent that the owner added, checked against its pins at each start; readable and executable by `luna`, who cannot change it (agents.md §3.12) |
| `/data/agent-records/` | root 0711 | `<kind>/`: the records of that agent's sessions, the settings and the trust list that Lunafold gives it, and which of its processes run (agent-profiles.md §5, §6) |
| `/data/keys/` | root 0700 | `agent-key-<kind>-<ENV>` (0600): a key that the owner gave an agent of this server (config.md §2). It is in that agent's environment alone |
| `/data/handovers/` | root 0711 | the whole text of a conversation that another agent goes on with, when it was too long to send (agent-profiles.md §7): 0600, of the user that the agent runs as |
| `/data/npm-global/` | luna 0755 | npm globals from the tool manifest (agents.md §5) |
| `/data/tools/` | luna 0755 | tools of projects and the stores of their managers (environment.md §3.1) |
| `/data/jobs/` | root 0755 | `luna/` (luna 0700): the commands that Lunafold keeps for this server, one folder each (jobs.md §2.1). Root never opens anything in it: a helper that runs as `luna` does (jobs.md §6) |
| `/data/services/` | luna 0700 | the data of projects' databases (environment.md §3.1, §7). It is not in the hub: losing `/data` loses it |
| `/data/trees/` | root 0700 | Fly only (§1.3, D-132): `Users/` and `work/` (root 0755), `home/` (root 0755) with `home/luna/` (luna 0700, as the image's `/home/luna`), bind-mounted at `/Users`, `/work` and `/home/luna`: the agent's HOME, Claude config dir and space files; `luna` cannot enter it through `/data` |
| `/data/logs/` | root 0700 | runner and agent logs (JSON lines, rotated at `logMaxBytes`, `logFilesKept` files kept); `agents/` (root 0700) agent stderr; `machine-setup.log` and the one before it, `machine-setup.log.1` (agents.md §5) |

### 1.3 Path modes

| | `mirror` (default, DESIGN §5) | `rewrite` (E2E tests use it) |
|---|---|---|
| Agent `HOME` | the primary laptop's `PathProfile.home` (e.g. `/Users/<name>`), created by the runner | `/home/luna` |
| Space roots | the laptop's absolute space paths | `/work/<davName>` |
| Claude config dir | `<HOME>/.claude` | `/home/luna/.claude` |
| Claude temp root | `/private/tmp/claude-1000` (`CLAUDE_CODE_TMPDIR=/private/tmp`) | `/tmp/claude-1000` |
| Path tokens | identity, except `@@LF_TMP@@` (the uid differs: the Mac user's uid there, 1000 here) | every token rewritten |

- The mode comes from `settings.pathMode` (env `LUNAFOLD_PATH_MODE` overrides, for tests) and applies at runner start:
  the first start uses `welcome.settings.pathMode`; later starts the mode and laptop paths kept in
  `/data/state/welcome.json`, so the first `hello` already carries the right profile (IM-11); a `welcome` whose
  `laptopPaths` differ makes the runner reconnect with the new profile. After set-up, space folders that move take
  file sync and the sessions in them along (stream.md §4.1, D-337).
- A space's folder is always directly below `/work`, or the laptop's path in `mirror`: its `davName` when that is one safe
  path element, else its `spaceId`. A space for which neither is one (empty, `.`, `..`, or with `/`, `\` or NUL in it) is
  left out, with a log line: both names come from the router, and the runner writes there as root.
- Mirror works per path: only laptop paths under `/Users/` are recreated. Any other path (a space on `/Volumes/…`, a
  HOME elsewhere) gets its rewrite location instead, and the runner reports warning `mirror_unavailable` naming it. A
  path with a drive letter is a Windows PC's: no server can have it, so it gets the rewrite location without a warning.
- **A home that holds a login stays the home** (D-356). A login is a file in the agents' home, and the home can move
  between two starts: a server that enrolled before the laptop said hello has its agents in `/home/luna` first, and
  another primary laptop has another home. So a start on a cloud or own machine keeps the home of the run before it
  (`agentHome` in the `health.json` it finds) while that home holds `.claude/.credentials.json` and the new one does not
  (both looked at with `lstat`, never opened), and reports `mirror_unavailable` for the home it did not take. Nothing
  moves or copies the login. It keeps that home too while an added agent (agents.md §3.12) works there: one that has
  answered on this server and did not ask for a sign-in the last time (`manager.json`, D-985).
- `LUNAFOLD_PROVIDER=local` (§5): rewrite locations are `$HOME` (absolute, required) and `<LUNAFOLD_DATA>/work/<davName>`,
  and the uid is the runner's own (no `luna`, no chown). The Claude temp root is `$CLAUDE_CODE_TMPDIR/claude-<uid>` when
  the runner's environment sets an absolute `CLAUDE_CODE_TMPDIR`, else `<LUNAFOLD_DATA>/tmp/claude-<uid>`; it is
  `PathProfile.tmpRoot`, the `@@LF_TMP@@` target and where lazy temp files are materialized, and agents get
  `CLAUDE_CODE_TMPDIR` set to its parent. Tool setup runs with the agents' `HOME`, not `/home/luna`.
- Trees never live behind a symlink (Linux `getcwd`, Node's `process.cwd` and git return the path without symlinks, so
  a symlinked tree would change the cwd Claude records, state.md §16; D-132). **Fly:** the root filesystem is reset at
  every start, so the trees live on the volume. At every start, after the `/data` layout and before it creates or reads
  anything below them, the runner bind-mounts `/data/trees/Users` on `/Users`, `/data/trees/work` on `/work` and
  `/data/trees/home/luna` on `/home/luna` (mount(2) with `MS_BIND`; a target that already is that directory is left
  alone; what the image holds in `/home/luna`, the shell's default dotfiles, is hidden below the mount). The paths are
  the same in both path modes, and a restart finds the trees and the sync databases of `/data/state` together, so the
  syncers fetch only what changed (state.md §9, §13.6). When a mount fails the runner undoes the ones it made, runs
  with the trees on the root filesystem, reports warning `trees_not_persistent {reason}` and renames `/data/trees` to
  `/data/trees.old-<ms>`: trees that missed a run's changes are never mounted again, or their files would come back as
  conflict copies. Every start deletes the `/data/trees.old-*` it finds, in the background (a start that could not undo
  a mount leaves them to the next one, since that tree is still in use). **Own machine:** no mount by the runner
  (Docker's default capabilities refuse it): the container starts with Docker volumes at `/home/luna` and `/Users`
  (§6, D-356), so the agents' homes with their login, and the space folders under `/Users`, stay when install.sh
  recreates the container. So does `/work`, which has a volume too (D-621). **Local:** unchanged. Space size on Fly is
  bounded by the volume (`flyVolumeSizeGb`, at most `flyFreeVolumeMaxGb` on Fly's Free plan), which also holds the agent
  software, the state and the logs. A space of which more than `machineSpaceMaxPercent` of the free space of
  the filesystem holding the trees is missing there, private projects aside, is not materialized (D-1666): its sessions become
  `paused(space_too_large)` (CR-15). When a first copy was cut, only what is still missing counts, since the rest has its room
  already (D-1617). The machine looks at its own disk every `rootLookIntervalMs`, and takes the space by itself once there is
  room (D-1653). A server that
  has only the projects used on it (server-projects.md §3) counts each project that comes, by what of it is missing here,
  and never the whole folder: one that is too big does not start, and nothing else waits. Fly caps
  disk throughput (16 MiB/s on shared-cpu-2x, rootfs and volume alike), so cold-start materialization time is an open
  measurement (DECISIONS.md); handoffs wait on progress, not a fixed time (`handoffSyncStallMs`, handoff.md A2).
- After a start the runner scans a space for local changes only after the initial materialization of that space has
  reached the index head it read at start; a changed tree identity never yields deletes (state.md §9, CR-1).

### 1.4 Environment

| Name | Secret | Req | Value |
|---|---|---|---|
| `LUNAFOLD_ROUTER_URL` | no | yes | `https://<host>` (an origin: no path, no trailing slash); `http://` only for a loopback host (local provider) |
| `LUNAFOLD_MACHINE_TOKEN` | yes | one of these two | device token `lfd_…` (Fly secret) |
| `LUNAFOLD_ENROLL_CODE` | yes | | own machine first start: `lfe_…`; exchanged once, token kept in `/data/state/device-token` |
| `ANTHROPIC_API_KEY` | yes | no | an Anthropic API key. Without it, or once the agent has signed in later (agents.md §2.2), the agents use Claude Code's own login in their home (agents.md §3.10). A new key is `sk-ant-api` and then at least 10 letters, digits, `-` and `_`: setup, install.sh and `lunafold agent auth set` check that (D-359), the runner takes what is there |
| `CLAUDE_CODE_OAUTH_TOKEN` | yes | no | a `claude setup-token` token of a machine set up before D-355: nothing writes it any more, and one that is there is used only until the agent has signed in by itself, whatever its date; with both set it wins and warning `multiple_credentials` is raised |
| `LUNAFOLD_AGENT_CREDENTIAL_SET_AT` | no (stored with the secrets) | no | epoch ms when the credential was set: for the expiry warning, and for which is newer, an API key or the agent's own sign-in (agents.md §2.2), so an own machine takes it from its own clock. It counts only next to one of the two |
| `LUNAFOLD_PROVIDER` | no | yes | `fly` \| `own` \| `local` |
| `LUNAFOLD_IDLE_EXIT` | no | yes | whole seconds: `idleExitS` on Fly, `0` (never) on an own machine |
| `LUNAFOLD_DATA` | no | no | absolute; default `/data` |
| `LUNAFOLD_PATH_MODE` | no | no | `mirror` \| `rewrite` (overrides the setting) |
| `LUNAFOLD_LOG_LEVEL` | no | no | `debug` \| `info` (default) \| `warn` \| `error` |
| `LUNAFOLD_HOST_NAME` | no | no | own machine: the server's own name, cut to a device name (`hostname` in §6.2). An add writes it (§6.1), an update keeps it, and the runner sends it as `hostname` with a code for a new server (auth.md §3.1) |
| `HOME` | no | `local` only | absolute; the rewrite HOME of a local-provider runner (§1.3) |
| `FLY_APP_NAME`, `FLY_MACHINE_ID`, `FLY_REGION` | no | — | injected by Fly; logged only |
| `LUNAFOLD_ACP_AGENT_COMMAND` | no | no | **tests only** (IM-16): JSON argv replacing the adapter command (agents.md §2.2); the local provider sets it to the fake ACP agent. While it is set the runner skips the Claude Code alignment (§1.7) and the tool setup (agents.md §5) |
| `LUNAFOLD_SESSIONS` | no | no | **tests only**, and only with `LUNAFOLD_TEST_HOOKS=1`: `on` = sessions of our own; anything else, or none = off (config.md §3, D-1080), and then §1.10 holds. Neither setup nor install.sh writes it |
| `LUNAFOLD_BIG_FILES` | no | no | **tests only**, and only with `LUNAFOLD_TEST_HOOKS=1`: `on` = the separate way for very large files (config.md §3, D-1375). Neither setup nor install.sh writes it |

- Device token sources, in order: `/data/state/device-token` (enrolled or rotated earlier), then
  `LUNAFOLD_MACHINE_TOKEN`, then `LUNAFOLD_ENROLL_CODE` (exchanged once with `POST /v1/enroll`, the token kept in
  `/data/state/device-token`). A `401` or close `4401` moves to the next source: a rejected stored token is deleted, then
  the environment token is tried, then the enrollment code (once). So a new enrollment code or Fly secret takes effect
  as soon as the old token is revoked (recovery revokes every device token, auth.md §6). The runner asks
  again with its claim until a code gives a token or is refused for good (auth.md §3.1). Then it stays up and asks
  nothing more until it is started with another code, or a computer of the owner's lets it in (§1.5, status 3; §6.5).
- Without a list of machines the runner rotates a token that came from the environment or an enrollment once after it connects and
  keeps the new one only in `/data/state/device-token` (auth.md §11). With one it asks for a token with its key (trust.md §10.2), and
  the router exchanges none (auth.md §13.2).
- **A copied server** (D-403): a runner that gets `device.copied` runs on a copy of another server's `/data`, while that
  server is connected. With a list of machines (trust.md §3) that is only the router's word: the server ends all it runs, stops,
  notes what it is, and changes nothing else on its disk. From then on it waits, also when that server is off, until a computer adds it
  as a server of its own (trust.md §17), and that list says what it may have (values.md §12.5). Without a list it ends all it runs (modes.md §5.5), deletes `/data/state/leases.json` (the leases of the
  first server), exchanges the code it got with `POST /v1/enroll`, keeps the new token in
  `/data/state/device-token` and starts again as the new device. Its files are checked
  against the index as at any start. A start after a cut hears again that it is a copy, and goes on here. `claim` and
  `who` (§6.5) go with the leases: they are the first server's.
- **Another hub** (D-634): `welcome.json` names the deployment that this state is of. When a code brings a token of
  another one, as after a hub that was made new under the same address, all of `/data/state` but `claim`, `who`,
  `values/` and `kept/` is deleted before anything reads it, as if that volume were new. A text in `kept/` may be nowhere else, so
  it stays its 30 days (state.md §18.5, D-1699). A server that has a list of machines uses no code: its key gets it a token
  (trust.md §10.2), so no answer of a hub to an old code takes its lists and keys away (D-1704). Also deleted are `/data/agents`,
  `/data/agent-records`, `/data/keys` and `/data/handovers`: the last owner's agents, their keys and his conversations.
  So no position in the old hub's feeds meets the new hub. The folders and the agents' homes stay, and their files are compared with the index as at a first start. A
  runner that is at work already deletes the same, keeps the new token and ends at once; Docker starts it again.
  **When the owner's list brings it there** (trust.md §17), as a server that was removed before, nothing is deleted. It has new keys, a new id
  and a new token. The index and the position in the feed are those of a workspace's own id, so the new one begins with none, and the files in
  the folder are compared as at a first start: what only this server had goes to the new workspace, and of two texts at one path both stay. A
  command that still waited never begins, since nobody on the new list asked for it (jobs.md §15.2). Only the agents' conversations have one name in every
  hub, and they sleep (launch.md §1).
- `owner.json` holds the SHA-256 of `<LUNAFOLD_MACHINE_TOKEN>\n<LUNAFOLD_ENROLL_CODE>` (an unset one empty) of the start
  that made it. A start with other values deletes the file, so the machine trusts the owner's passkeys afresh (auth.md
  §4.5, D-372); one with neither value set changes nothing. The router can refuse a token, but it cannot change an own
  machine's environment. On Fly it can: its deploy token changes the machine itself.
- After reading them, the runner removes `LUNAFOLD_MACHINE_TOKEN` and `LUNAFOLD_ENROLL_CODE` from its own environment;
  it passes agents only what agents.md §2.2 allows and never logs a secret. Invalid values make `lunafold runner` exit
  non-zero before it connects.

### 1.5 Entrypoint and runner lifecycle

`ENTRYPOINT ["/usr/bin/tini", "-s", "-g", "--", "lunafold", "runner"]` (`-s`: Fly's init is PID 1; `-g`: signals reach
the agents' process groups). No `CMD`.

**Two processes** (D-850). `lunafold runner` is the outer one. It starts the inner one, `lunafold runner work`, which does
all of the steps below, and waits. It has no connection, runs no agent and starts nothing else but the helper that says
whether a job runs and the call that stops the jobs. It marks itself not dumpable before anything else, as the inner one
does, and keeps `LUNAFOLD_MACHINE_TOKEN` and `LUNAFOLD_ENROLL_CODE` for the next start; every variable of the container
reaches the inner one as it is.

- **The inner one ended and no job runs:** the outer one ends what is left of the agents, for `runnerLeaveMs`, and then
  ends itself with the same exit status, 128 + n after signal n. Docker or Fly starts a clean container, as ever.
- **It ended while a job runs,** or nobody could say within `runnerAskMs` and a keeper is there: the container stays. The
  outer one ends what is left of the agents, never a keeper or what a keeper started, and starts the inner one again
  after the next of `runnerRestartDelaysMs`; one that ran for `runnerCalmMs` begins them anew.
- **It ended with status 3:** the router itself refused this server for good, by close `4401`, or by a `401` with the
  router's own error body when no token is left to try. A server that finds no token at its start, and whose code is over
  or refused, was refused for good too: the owner can have removed it in the moment in which its inner process died, with
  a job at work. A `401` or `403` of a proxy in between is not that. The outer one asks every job to stop, again and
  again until that worked, starts nothing more and stays, since its end would make Docker start it all again. **Until the owner lets
  the server in:** once `lunafold runner trust` went well (trust.md §17, 5), also with the list that is there already, it starts
  the inner one again, at most `runnerToldMs` later (D-1697).
- **SIGTERM/SIGINT:** both hear it. The outer one asks every job to stop at once (jobs.md §8), waits for the inner one,
  asks once more, and ends with 0 at the latest `jobsStopMaxMs` after the signal, or when the inner one ends, whichever is
  later.

The steps of the inner one:

1. Mark itself not dumpable, recreate the `/data` layout, mount the trees (Fly, §1.3) and lock `/.fly` (§1.2), read
   env, resolve the device token (§1.4; enroll if needed), read or make the seal key (values.md §3.1; its public half
   goes into every `hello` as `sealKey`), open the graphics card's device files (§1.2) and write what agents are told
   about the card (§7.12), start installing the agent software in the background
   (§1.7: it does not delay `hello`; at a first start step 2 waits for it, so the router grants once it is installed
   or `machineSetupTimeoutMs` after the `hello`, modes.md §8), open `/v1/ws/device`, `hello {role: machine, pathMode,
   paths, capabilities: ["acp"], agents, setup: "running"}`.
2. Sync the agent namespace's `config` and `shared` classes and materialize the Claude config; then start the tool
   setup (agents.md §5) in the background, once per start, after the start's first agent software install attempt
   (so `machine-setup.sh` finds `claude`): it does not delay grants, and its warnings (`tool_install_failed`,
   `machine_setup_failed`) go into `device.status`. Align the Claude Code version (§1.7; at a first start this waits
   for the install), then rotate the token. The agent software is checked and the Claude Code version aligned before
   each agent start, new sessions included (§1.7). When this step has ended, with or without errors, the runner writes
   health state `ready` and sends `presence.awake` until one is acked (stream.md §5); from then on its `hello` says
   `setup: "done"`. Only then does the router grant it sessions (modes.md §8, D-133).
3. Serve grants (handoff.md §2.2), `device.drain`, renewals, prompts.
4. SIGTERM/SIGINT: release every lease within `machineStopTimeoutS` − 5 s (turns cut → continuation `{needed: true,
   reason: shutdown}`), then exit 0. While jobs end (jobs.md §8) it stays connected within the same time and sends their
   ends (`job.ended`, jobs.md §12) and its last list; without a job it waits for nothing. An agent software install in progress stops at once (its npm run is killed and
   nothing half installed is kept); a runner still in step 2 ends its start-up sync at once: the calls of step 2 run
   under a context the signal ends and return within 5 s, and what they wrote is recorded in `/data/state` (state.md
   §13.6 says when); it starts no install and no tool setup, does not rotate its token and sends no `presence.awake`
   (D-135).

### 1.6 Idle exit

With `LUNAFOLD_IDLE_EXIT` > 0: when the runner has held no lease, run no agent, had no job that runs or waits (jobs.md
§10) and had no grant or drain for that many seconds, it sends `presence.sleeping {reason: shutdown}`; on `ack` it exits 0 (Fly `restart.policy: on-failure` → the
machine stops and bills only storage); on `error machine_busy` it stays and starts counting again. Crashes (non-zero
exit) are restarted by Fly up to `flyRestartMaxRetries` times.

### 1.7 Agent software on the machine: the ACP adapter and Claude Code

The runner installs both from npm onto the volume, as root (SEC-13), with the environment `PATH`, `HOME=/root`,
`npm_config_cache=<LUNAFOLD_DATA>/cache/npm/<claude-code|acp>` (one cache per package, used only under that package's
lock and emptied after each install that succeeded) and never a secret. Each install is bounded by
`claudeInstallTimeoutMs`, and so, separately, is its wait for the lock. Nothing is installed while
`LUNAFOLD_ACP_AGENT_COMMAND` is set (§1.4).

- **From the image's lockfiles** (§1.1): the runner copies `package.json` and the lockfile into the new tree and runs
  `npm ci --omit=dev --no-audit --no-fund --no-update-notifier --userconfig /dev/null --globalconfig
  /opt/lunafold/empty.npmrc --ignore-scripts [--omit=optional] --prefix <tree>` (setup's install on the laptop uses the
  same flags, agents.md §2.1), which checks every package against the lockfile's integrity hash: the adapter with
  `--omit=optional` (it skips the Agent SDK's own `claude` binaries) into `/data/acp/<claudeAgentAcpVersion>/` (entry
  `node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js`), and the pinned Claude Code into
  `/data/claude/<version>/`, after which only the package's own `install.cjs` runs (it links this architecture's
  native binary).
- **Complete trees**: a Claude Code tree's `node_modules/.bin/claude` must be a file over 1 MB (when npm skips the
  native platform package, for a full disk, a failed download or an unsupported architecture, it still exits 0 and
  leaves the package's stub of about 1 KB); an adapter tree must hold its entry.
- **At start**: from step 1 of §1.5, in the background, without waiting for the router or a session, the runner
  installs the adapter, then the pinned Claude Code; complete trees are kept, so later starts only look. While an
  install fails (npm unreachable) it logs warning lines and tries again after 10 s, 30 s, 1 min, 2 min, then every
  5 min, until both are in place or it stops. Then it removes other adapter versions, links `/usr/local/bin/claude` to
  the pinned `claude` (as root on a cloud or own machine, so agents' hooks and scripts and `machine-setup.sh` find
  `claude` on `PATH` as when the image carried it) and refreshes `device.status` (auth status, agents.md §3.6). On a
  Fly machine setup starts the machine once for each image it deploys, so this first install happens during setup
  (§3.3).
- **Atomic and locked**: an install into `/data/claude` or `/data/acp` holds an exclusive `flock` on that directory's
  `.lock` (root 0600), so the start, setup step 2, grants and new sessions of one runner, and runners sharing the
  volume, wait for each other; it builds the tree in `.<name>.partial`, checks it (complete trees above), writes the
  marker `.lunafold-install` last (`lockfile sha256:<hex>` of the lockfile, or `npm <package>@<version>`), and renames
  the tree into place. Only a complete tree with its marker is used: leftovers of interrupted installs and deletes
  (every `.<name>.partial`, removed whenever the lock is taken), trees without a marker (an older runner's) or with
  missing files are removed and installed again, and so is a tree installed from another lockfile (a new image). A
  tree is deleted by renaming it to its `.<name>.partial` first, so a kill during the delete leaves no tree.
- **Before an agent starts** (handoff step A4, and a new session on the machine): the adapter must be installed. The
  runner then reads the primary laptop's `Device.claudeCodeVersion` (agents.md §3.8). None, or the pinned version →
  the pinned tree. Another version → a complete `/data/claude/<version>/`, or `npm install --prefix <tree>
  --registry=https://registry.npmjs.org/ --no-update-notifier --userconfig /dev/null --globalconfig
  /opt/lunafold/empty.npmrc @anthropic-ai/claude-code@<version>` (install scripts allowed for `@anthropic-ai/claude-code` only, with
  `--allow-scripts=@anthropic-ai/claude-code` on npm ≥ 12; atomic and locked as above). Failure → the pinned version
  if ≥ `claudeCodeMinVersion`, with warning `claude_version_skew`; else, or when the adapter or the pinned version
  cannot be installed either, `session.error {install_failed}` (`session.create_failed` with `install_failed` for a
  new session). Once it knows the laptop's version (a device list without it leaves the trees alone) the runner
  prunes `/data/claude`, unless an install holds the lock: the newest `claudeVersionsKept` versions, the laptop's and
  the pinned one stay; earlier images' pins and older laptop versions go.
- `CLAUDE_CODE_EXECUTABLE` is `/data/claude/<version>/node_modules/.bin/claude`; the machine adapter's own `claude`
  (auth status and sign-in, agents.md §3.6, §3.10) is the pinned one, so until it is installed the runner reports no
  agent auth status rather than `kind: none`. Install failures are logged at `warn` without paths; npm's output only at
  `debug` (§1.8).
- **Codex** (agents.md §8.1, §8.10; the runner does not install it yet) goes the same way, from two lockfiles of its own:
  `codex-acp` into `<LUNAFOLD_DATA>/codex-acp/<codexAcpVersion>/`, and Codex into `<LUNAFOLD_DATA>/codex/<version>/`, without
  `--omit=optional` (its program is an optional package per processor) and without a script. A Codex tree is whole when
  `codex`, `codex-code-mode-host` and `codex-resources/bwrap` are in it. Each install, and its wait for the lock, is bounded
  by `codexInstallTimeoutMs`. What an npm that was cut left in its cache goes before the next one, and after an install the
  versions of earlier images go. Its home is `<LUNAFOLD_DATA>/codex-home/` (`luna`, 0700), and `/etc/codex/config.toml` and
  `/etc/codex/requirements.toml` are root's files in the image; the runner writes one line into the second one on a machine
  with a key (agents.md §8.10).

### 1.8 Health and logs

- `/data/state/health.json` = `{ "ts": int, "state": "starting"|"ready"|"draining"|"error", "routerConnected": bool,
  "leases": int, "version": string, "agentHome"?: string, "quiet"?: true, "sync"?: RunnerSync }` (0600), rewritten
  every `runnerHealthIntervalMs` and at every state change. `RunnerSync` = the `spaces`, `guards`, `warnings`,
  `agentFiles` and `unsigned` (when there is any) of DaemonStatus (config.md §3), which `lunafold runner health` prints as `lunafold status` does on a
  computer. It is absent before anything runs. `quiet`: §7.9; `lunafold runner quiet` ends with 0 when it is there and
  `ts` is within 3 intervals, else with 1. `routerConnected` is true while the hub answers this runner, also while it
  waits for the owner's yes (§6.5), and a start begins with `false`. `agentHome` is the home the agents run in: the
  next start (§1.3) and the agent's sign-in (agents.md §3.10) read it. `lunafold runner health` reads
  `<LUNAFOLD_DATA>/state/health.json` and exits 0 when `ts` is within 3 intervals and `routerConnected` is true, else 1
  (no health file, unreadable, stale or disconnected). The Dockerfile uses it as `HEALTHCHECK --interval=10s
  --start-period=90s` (`runnerHealthIntervalMs`, `machineStartTimeoutMs`; own machines).
- `/data/status.json` (0644) has four of these fields: `ts`, `routerConnected`, `agentHome` and `sync`. A command
  on the server cannot look into `/data/state`, and `lunafold status` there prints it, so `lunafold run gpu-box -- lunafold status` names what does not
  sync on a server.
- Logs: JSON lines on stdout/stderr (Fly log capture, `docker logs`), agent stderr under `/data/logs/agents/`. Agent
  software (§1.7): `info` "installed from the image's lockfile" and "claude code installed" `{package?, version,
  durationMs}`, "agent software ready" `{durationMs}`, "install stopped" `{package, version}` (the runner stops);
  `warn` "install failed" `{package, version, reason}` (the step and its cause) and "agent software not installed;
  trying again" `{code, retryInMs}`.
- **Logging rule** (SEC-24, also for B1): log the route or message id, status, timing and principal kind; never request
  bodies, prompt text, tokens or file paths at `info` (paths only at `debug`). `/data/logs` is root-owned 0700, and
  `machine-setup.log` never syncs.

### 1.9 Listening ports

The runner reports what listens on the machine and answers forwarded connections to it (stream.md §7.6, §12.3). It
announces capability `ports`. For this it listens on nothing itself, and the container publishes no port (§6).

- **What it reads** (D-526): every `portScanIntervalMs`, `/proc/net/tcp` and `/proc/net/tcp6`, the sockets in state
  `0A` (listening) with their address, uid and inode. A port is listed when the socket that takes a connection to
  `127.0.0.1` or `::1` on it (one on that address, on `0.0.0.0` or on `::`) belongs to the user agents run as (`luna`,
  §1.2; under the local provider the runner's own user, and there Lunafold's own program is left out). So a program of
  root is neither listed nor reached, and neither is one that listens on another address only.
- **Steady**: a port is listed once two reads in a row show it, and stays until none showed it for `portGoneAfterMs`.
- **Labels**: the program's name and folder. Root in the container may not read them (it has no `CAP_SYS_PTRACE`, and
  does not get it), so when a new socket appears the runner starts `lunafold runner port-labels` as the agents' user, for
  at most `portLabelTimeoutMs`. The helper finds the process that holds the socket in `/proc/<pid>/fd` and prints the
  name of its program file and its folder; it is asked at most `portLabelTries` times about one socket. Any program of
  that user can tamper with it, so its output is checked against stream.md §7.8 and decides nothing: a folder counts only
  inside a space of this machine, the one with the longest root.
- **Reporting**: `ports` in `device.status`, at most `portsListMax`: those with a folder first, then the lowest numbers;
  a cut never takes one that is forwarded. The status goes out ahead of the regular one when the last one does not show a
  change of a forwarded port, or of a program in a space on a port below `portSystemFirst`: at most `portReportsMax` times
  per `portReportWindowMs`, which bounds what a server that crashes in a loop costs. Every other change waits for the
  regular one: tests and tools open ports without end and would use up what an app needs.
- Without `/proc` (the local provider on a Mac, tests only) the runner reads the same from `lsof`.

### 1.10 A machine without sessions of our own

While its runner has none (config.md §3, D-1091), a machine has nothing of an agent, and what §1.4 to §1.7 say of one does
not run:

- **It does not install or start:** no Claude Code, adapter or other agent, no link `/usr/local/bin/claude`, no tool
  setup (agents.md §5), no sign-in and no look at one. A key of an agent in its environment is used for nothing. Neither
  `npm` nor `claude` is ever called.
- **It does not sync:** no `agt_*` namespace is read or written, so no conversation, memory, history or setting reaches
  the machine; the router would refuse it (auth.md §12). `hello` and `device.status` name no such namespace: one that is
  listed and never read would look for ever as if it were behind.
- **Ready** (`setup: "done"`, `presence.awake`) comes after the token's rotation, and waits for no install.
- **The rest is as ever:** the container, the user `luna`, whom jobs and environments run as, files, values (values.md),
  environments of projects (environment.md), the graphics card, power, big files, ports, health and the rotation of its
  token.
- **A stop** (§1.5 step 4, power.md §10.3) saves the workspaces alone. No agent is asked whether it saved, so the end is
  `saved` once the files are.
- **What a job misses there:** the author of a `git commit` and the owner's `machine-setup.sh`, which both came with the
  agent's files (agents.md §5).

## 2. MachineProvider (TypeScript, `providers/`)

Used by the router (status, start, stop, resize, sizes) and by setup (every Fly call, §3.3). Every method is async and
throws `ProviderError {code (§3.4), retryable, providerStatus?: number, retryAfterMs?: number, message}`.

| Member | Semantics |
|---|---|
| `kind` | `"fly"` \| `"own"` \| `"local"` |
| `status(): ProviderStatus` | `{state: "stopped" \| "starting" \| "started" \| "stopping" \| "failed" \| "destroyed" \| "always_on" \| "unknown", providerState: string, region: string \| null, size: SizeOption \| null, image: string \| null, updatedAt: number, lastExit: {exitCode: number, oomKilled: boolean, at: number} \| null}`; `image` is the reference the provider runs (Fly `config.image` verbatim) |
| `start(): void` | idempotent (already started = success); resolves when the provider reports `started` (the router then waits for the runner's `hello`, `machineStartTimeoutMs` in total, and after it for the runner's set-up, modes.md §8) |
| `stop(opts: {timeoutS?: number}): void` | idempotent; SIGTERM, SIGKILL after `timeoutS` (default `machineStopTimeoutS`, a whole number 1–300, else RangeError) |
| `resize(sizeId): void` | only on a stopped machine (the router drains and stops first, modes.md §8); else `invalid_state` |
| `sizes(): SizeOption[]` | Fly: the §3.5 table priced for the machine's region; own and local: `[]` |
| Setup only (`MachineProviderSetup`): `orgs`, `regions`, `findApps`, `createApp`, `createVolume`, `deleteVolume`, `createMachine`, `findMachine`, `updateImage`, `setSecrets(values) → {version}`, `updateForSecrets(version)`, `mintDeployToken({expiryHours})`, `destroy` | never called by the router; signatures and semantics in `contracts/ts/src/machine-provider.ts`; only `FlyProvider` has them |

`machine-provider.ts` also exports the factory `CreateProvider = (config: ProviderConfig) => MachineProvider` (the
router and setup build providers only through providers/ `createProvider`/`createFlyProvider`; `ProviderConfig` holds
`localProviderUrl` for kind `local`), `FakeMachineProvider` (records calls, scripted state and `image`, `failNext`) for
B1 and C2 tests (IM-14), `MACHINE_IMAGE_REF`, `imageDigestOf` and `sameImage` (§1.1).

`SizeOption` = `{ "id": "small"|"medium"|"large", "label": string, "cpuKind": "shared"|"performance", "cpus": int,
"memoryMb": int, "regionMultiplier": number, "pricePerHourUsd": number, "pricePerMonthUsd": number, "available": bool,
"unavailableReason": string|null }`. Prices are the §3.5 `iad` prices × `regionMultiplier` of the machine's region,
rounded to 4 decimals (hour) and 2 decimals (month, always on). `available: false` with a reason when the Fly plan
cannot run the size (§3.5).

## 3. Fly provider

### 3.1 API and tokens

- Base `https://api.machines.dev/v1`; header `Authorization: <token verbatim>` (tokens start with `FlyV1 `).
  providers/ `FlyProvider` is the only Fly Machines API client in TypeScript (router and setup); the laptop CLI's
  `lunafold agent auth set` (Go, auth.md §11) makes its own three calls.
- The router holds an **app-scoped deploy token** (`FLY_API_TOKEN`, Worker secret) minted by setup with
  `POST /v1/apps/{app}/deploy_token` and an explicit expiry of `flyTokenExpiryHours` (the default is 20 years, research
  fly.md §2); setup records the expiry, and setup and `lunafold doctor` warn 30 days before it (SEC-12). A token minted
  by a setup run that fails before the Worker is deployed stays valid until it expires; the next run mints another.
- SHOULD (SEC-12): setup attenuates the Worker's token (`fly tokens attenuate`: `Apps` read on the app, `Machines`
  read, write and control on the one machine, no `FeatureSet` grant, a `ValidityWindow`), but only after it has checked
  that status, start, stop and update succeed and that machine create and secrets updates are refused with the
  attenuated token; which API calls map to which macaroon actions is not verified (open question). If update cannot be
  separated from image changes, resize moves to the laptop CLI and the Worker keeps read and control.
- **No Fly token is stored on the laptop.** `lunafold agent auth set` (auth.md §11) asks for a token or mints a one-hour
  one with the owner's `fly` login (`fly tokens create deploy -a <app> --expiry 1h`), uses it once and discards it. The
  org token used during setup is never stored. Usage: `lunafold agent auth set (--app <fly app> --machine <machine id>
  [--mint] | --ssh <[user@]host> [--dir <dir>]) [--now]`: `--app`/`--machine` (Fly) or `--ssh` (an own machine's
  `machine.env` in `--dir`, default `$HOME/.lunafold`, §6, with the server's own time as the key's date). It takes an
  API key only and refuses a `claude setup-token` token with the reason (D-355). Without `--now` a running machine picks
  the key up at its next start (Fly) or its next update (own: Docker starts a container again with the environment it
  was made with); for an own machine the command then says that Claude stays signed in there until that, and prints the
  `docker compose` line that uses the key at once. With `--now` it restarts (Fly: an update with `min_secrets_version`;
  own: `docker compose … up -d --force-recreate`, run as install.sh runs docker (D-338), after `lunafold agent logout
  claude` in the container; an error naming `lunafold setup` when the host has no compose install).
- **A machine has a key or a login, never both for long** (D-355). When a runner starts with an API key that counts
  before the agent's own login (agents.md §2.2), and the agents' home still holds that login, it signs the agent out
  once its set-up has installed `claude`, however the key came to the machine. A sign-out that fails is logged and tried
  again at the next start.
- Rate limits (`flyActionRateLimitPerS`): 1 request/s per action per machine, bursts to 3; Get Machine 5/s, bursts to
  10. The provider serializes calls and waits with `wait`, never tight polling, and honours `Retry-After`. A call never
  waits for a rate-limit token past its operation's deadline (start: `machineStartTimeoutMs`; stop: `timeoutS` +
  `flyWaitTimeoutS`): it fails with `provider_rate_limited` and `retryAfterMs` instead; calls without a deadline
  (`status`, `sizes`, setup members) wait for the `Retry-After`. Never call Fly inside `blockConcurrencyWhile`; re-read
  DO state after every `await`.

### 3.2 Calls per method

| Method | Calls |
|---|---|
| `status` | `GET /apps/{app}/machines/{id}` → `state`: `created`, `stopped`, `suspended`, `archived` → `stopped`; `creating`, `pending`, `starting`, `restarting`, `updating`, `replacing`, `replaced`, `migrating`, `migrated` → `starting`; `started` → `started`; `stopping`, `suspending` → `stopping`; `failed`, `launch_failed` → `failed`; `destroying`, `destroyed` → `destroyed`; anything else → `unknown`. `config: null` (the host is not reachable, `host_status` not `ok`) reads as no config: `size` and `image` are `null`. `lastExit` from the newest `exit` event (`request.exit_event`) of `GET …/events?limit=20` |
| `start` | `status`; if not started: `POST …/{id}/start`, then `GET …/{id}/wait?state=started&timeout=60` (`flyWaitTimeoutS`), repeated until `machineStartTimeoutMs`; a `408` answer, or another 4xx whose error starts with `deadline_exceeded` (the spec documents only 200 and 400), is a wait timeout (repeat) |
| `stop` | `POST …/{id}/stop {"signal": "SIGTERM", "timeout": "<timeoutS>s"}`, then `GET …/{id}/wait?state=stopped&version=<Machine.version>&timeout=60` (always pass the version: the older guide requires it), until `timeoutS` + `flyWaitTimeoutS` |
| `resize` | `POST …/{id}/lease {"ttl": 60}`; fresh `GET` of the machine; replace `config.guest`; `POST …/{id} {config, current_version, skip_launch: true}` with header `fly-machine-lease-nonce`; `DELETE …/lease` |
| `sizes` | static table (§3.5) |

Every request is abandoned at its operation's deadline. Concurrent `start`/`stop` calls share one in-flight operation
per kind and run in the order they were asked for.

### 3.3 Created resources (setup, C2, through `FlyProvider`)

- The org token (memory only, §3.1), asked in each run: the owner pastes it, or flyctl makes it (`fly tokens create
  org --expiry <h>h`, stopped after `setupHttpTimeoutMs`): `flyTokenExpiryHours` in a run that mints the app's deploy
  token, which is made from it, else `setupFlyOrgTokenHours`; setup never revokes it. In a run at a terminal flyctl
  is the default (DECISIONS.md D-130): setup first runs `brew install flyctl` when flyctl is missing and Homebrew is
  installed (`brew` on PATH, or in /opt/homebrew/bin or /usr/local/bin; a flyctl then off PATH runs from Homebrew's
  bin), then `fly auth login` in the browser unless `fly auth whoami` exits 0 (a failure other than flyctl's "No
  access token" is tried once more), for at most `setupFlyLoginTimeoutMs`, showing only the sign-in address of its
  output; any failure falls back to a pasted token. At the end, a login setup made where flyctl had none ends with
  `fly auth logout` unless the owner keeps it, and a login from before setup that setup used stays unless the owner
  signs out. `--dry-run` and a run without a terminal never install or sign in.
- Setup takes an org token, reads its organization with `orgs()` (`GET /v1/tokens/current`; an app-scoped token has
  none and is refused), then creates the app `lunafold-<rand6>` (`createApp`: `POST /v1/apps` with `Idempotency-Key`,
  then `GET /v1/apps/{name}` until Fly serves the app, for about 30 s at most; setup persists the name before the call;
  on a `409` or `422` (the spec answers a taken name with `422 name_taken`) the app is the organization's when
  `organization.slug` is the slug setup uses or the list `GET /v1/apps?org_slug=<slug>` has it, since Fly takes
  "personal" for the personal organization and may answer either spelling; a `name_taken` of another organization makes
  it pick another), the volume `lunafold_data` (`createVolume`:
  `size_gb: flyVolumeSizeGb`, at most `flyFreeVolumeMaxGb` on the Free plan; `encrypted: true`; same region; no
  `compute` hint; an earlier run's volume is reused only when unattached and neither failed nor being destroyed) and the
  machine `lunafold-runner` (`createMachine`, size `small`):
  `{name, region, skip_launch: true, config: {image: "ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>",
  guest: {cpu_kind, cpus, memory_mb}, env: {LUNAFOLD_ROUTER_URL, LUNAFOLD_PROVIDER: "fly", LUNAFOLD_IDLE_EXIT:
  "<idleExitS>", LUNAFOLD_DATA: "/data", LUNAFOLD_LOG_LEVEL: "info"}, restart: {policy: "on-failure", max_retries:
  <flyRestartMaxRetries>}, stop_config: {signal: "SIGTERM", timeout: "<machineStopTimeoutS>s"}, auto_destroy: false,
  mounts: [{volume, path: "/data"}], metadata: {lunafold_role: "runner", lunafold_version: "<image tag>"}}}`. No
  `services`, no IP addresses, no suspend, never a secret or `LUNAFOLD_ACP_AGENT_COMMAND` in `env`. The body is built
  only by providers/ (`machineCreateBody`).
- When `createVolume`/`createMachine` fail with `machine_insufficient_capacity`, setup deletes the volume it made
  (`deleteVolume`) and offers the next region.
- Recovery or a takeover (a Mac without setup state) adopts the existing app (`findApps`, the owner picks when there
  are several) and machine (`findMachine`); nothing new is created.
- A new version: setup stops a running machine (below), then `updateImage(<new reference>)`.
- App secrets: `LUNAFOLD_MACHINE_TOKEN`, `ANTHROPIC_API_KEY` (setting it deletes a `CLAUDE_CODE_OAUTH_TOKEN` an earlier
  setup stored; setup asks for a key only, D-355), `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`. Fly gives app secrets to every
  machine start, so before any secrets change setup reads the live machine (`findMachine`, also when adopting) and,
  when its image is not `sameImage` as the pinned reference, stops it and runs `updateImage(<pinned>)` first (SEC-12).
  Then `setSecrets` (`GET /v1/apps/{app}/secrets`, then `POST /v1/apps/{app}/secrets {values}` → `version`; the other
  credential is sent as `null` only when the app has it, since the spec says only that `null` deletes a secret) and
  `updateForSecrets(version, <pinned>)` (fresh config, `min_secrets_version: version` and `image` in one update,
  `skip_launch: true` when stopped). Setup's "already done" check compares the live machine's image, not its own state
  file.
- First start (DECISIONS.md D-110): once the machine has its secrets and the laptop's LaunchAgent runs, setup calls
  `start()` once for each image it deploys (new machine or new version; it records the image), so the machine's first
  start installs the agent software (§1.7) during setup and not in the owner's first session. The runner stops the
  machine after `idleExitS` without sessions (§1.6). A failed start is a warning; the next setup run tries again.
- Stopping a running machine (image or secrets update): setup asks the router (`POST /v1/machine/stop` with its admin
  token: drain, then stop); when the router answers `409 machine_busy` or cannot be reached it calls the provider's
  `stop()` (SIGTERM: the runner hands running turns back with continuations, §1.5 step 4); then it waits for `stopped`.
- Region: `regions()` lists the non-deprecated regions (today `fra iad lhr nrt sin sjc`) nearest first; the first is
  the default and the owner can override. Setup stores it as the Worker var `FLY_REGION`, from which the router seeds
  `settings.machineRegion` (informational; the admin token cannot PATCH settings).
- Tokens: setup mints one app-scoped deploy token with `mintDeployToken({expiryHours: flyTokenExpiryHours})` (`POST
  /v1/apps/{app}/deploy_token {expiry: "<flyTokenExpiryHours>h"}`): the Worker secret `FLY_API_TOKEN` (§3.1). Before
  storing it setup reads the machine's `status()` with it, as the router does, and stops when Fly refuses it (401 or
  403). A token without a scheme, this one or a pasted org token, gets `FlyV1 ` when it is a macaroon (`fm1_`, `fm2_`)
  and `Bearer ` otherwise. The machine image is referenced by version and digest (§1.1) and recorded in
  `LUNAFOLD_MACHINE_IMAGE`.
- Plan: the Machines API exposes no plan, so setup asks the owner (`free` or `paid`) and stores it as `FLY_PLAN`
  (config.md §4; unset = `paid`). On `free`, setup warns that without a card on file Fly stops every machine after 5
  minutes of runtime, creates a volume of at most `flyFreeVolumeMaxGb`, and the router reports `medium` and `large` as
  unavailable (Free orgs get no performance machines).
- `destroy()` deletes the machine, the volume (data loss) and the app; setup never calls it without the owner's
  explicit confirmation (uninstall prints the commands instead).

### 3.4 Failure codes

| Fly answer | Code (files-api.md §3.2) |
|---|---|
| 401, 403 (unknown, expired, revoked or app-scoped token) | `provider_auth_failed` |
| 429 | `provider_rate_limited` (`retryAfterMs` from `Retry-After`) |
| `status: insufficient_capacity` or `volume_placement_capacity`, or a 409 whose error is one of fly-go's host-capacity phrases (`insufficient CPUs/memory/IPs/resources available to fulfill request`) | `machine_insufficient_capacity` (message ends with the capacity fix) |
| 404 for the machine or app | `machine_not_found` |
| 409 lease held by someone else; 412 from `POST …/lease` (the machine or its lease changed during acquisition) | `machine_lease_conflict` |
| `wait` timeouts (408, or a 4xx `deadline_exceeded`) until `machineStartTimeoutMs`, or no runner `hello` in time, or the runner went away during its set-up (D-134) | `machine_start_timeout` |
| last `exit` event with non-zero `exit_code` or `oom_killed` | `machine_crashed` |
| 5xx, network errors, a request abandoned at its deadline; an update (resize, image, secrets) while the machine's host is not reachable (`config: null`; `incomplete_config` is never sent back) | `provider_unavailable` |
| resize of a running machine; a size or volume the Free plan cannot have; an app name of another organization; `lunafold-runner` in another region | `invalid_state` |
| a stop that does not reach `stopped` within `timeoutS` + `flyWaitTimeoutS`; anything else | `provider_error` |

### 3.5 Sizes (iad prices, USD; other regions multiply CPU and RAM by the region factor)

| id | Fly guest | Per hour | Per month always on |
|---|---|---|---|
| `small` (default) | `shared`, 2 CPUs, 4096 MB | 0.0353 | 25.39 |
| `medium` | `performance`, 2 CPUs, 4096 MB | 0.0917 | 66.00 |
| `large` | `performance`, 4 CPUs, 8192 MB | 0.1833 | 132.01 |

Claude Code needs at least 4 GB RAM, hence 4096 MB for `small` (DESIGN §16.13). Stopped machines cost only storage
(rootfs and the volume at $0.15/GB-month). Region multipliers (CPU and RAM, so the whole machine price): `iad` 1.000,
`lhr` 1.135, `fra` 1.154, `sjc` 1.192, `sin` 1.269, `nrt` 1.308; deprecated regions use providers/ `REGION_MULTIPLIERS`
(research fly.md §4), unknown regions 1. With `FLY_PLAN=free`, `medium` and `large` have `available: false`,
`unavailableReason` = `FLY_PAID_PLAN_REASON` (`machine-provider.ts`: "Needs a paid Fly plan (the Free plan has no
performance machines)", IM-15).

After the start retries end with `machine_insufficient_capacity` (the volume pins the machine to one host), the router
shows the fix of modes.md §8 (providers/ `CAPACITY_FIX`: "re-run `lunafold setup` to recreate the machine in another
region"; `lunafold setup` is the CLI's launcher of `npx lunafold@<its version> init`); automatic re-creation of the
volume and machine elsewhere is not done in v1 (CR-38, DECISIONS.md).

## 4. Router side (B1)

- Bindings and secrets (config.md §4): `LUNAFOLD_MACHINE_PROVIDER` (`fly` \| `own` \| `local` \| `none`; the machine
  lifecycle's kind), `FLY_API_TOKEN`, `FLY_APP_NAME`, `FLY_MACHINE_ID`, `FLY_REGION`, `FLY_PLAN`, optional
  `LUNAFOLD_MACHINE_IMAGE` (§1.1); for tests `LOCAL_PROVIDER_URL`.
- `router/src/control/provider.ts` builds the provider with providers/ `createProvider` from those bindings
  (`localProviderUrl` = `LOCAL_PROVIDER_URL`), once per Durable Object instance and again only when a binding it uses
  changes. Kind `none` (or a failed build) → no provider: machine actions answer `409 machine_not_configured` and
  sessions that need the machine are `paused(machine_not_configured)`.
- Kind `own`: the router never calls the provider. Start and stop follow power.md §14 (`409 machine_always_on` without a
  way for both), resize → `501 not_supported`, sizes `[]`, `machine.state` as in §6.
- Kind `none` means that there is no server yet. Once a server came in with a code for a new one (auth.md §3.1), the
  router treats it as kind `own` in all of this, in `MachineStatus.provider` too, and as `none` again when it is
  removed (D-631).
- The DO owns `machine.state` (modes.md §8), calls the provider from requests and alarms, records `lastError`, applies
  `machineStartRetryDelaysMs`, and runs the image check of §1.1 at every runner `hello`.

## 5. Local provider (E2E, integration step)

`kind: "local"` (providers/ `LocalProvider`) talks HTTP to a small Node server in `e2e/` at `LOCAL_PROVIDER_URL`
(`http://127.0.0.1:<port>`), which runs one `lunafold runner` process as the test user.

- Endpoints, all answering `200` with `ProviderStatus` JSON (machine.json): `GET /status`; `POST /start` (spawns the
  runner if it is not running; answers `started` once the process runs, or `starting`); `POST /stop` (no body: SIGTERM,
  SIGKILL after `machineStopTimeoutS`; answers `stopped`, or `stopping`); `POST /resize {"size"}`
  (`LocalProviderResizeRequest`; only when stopped). `LocalProvider` follows a `starting`/`stopping` answer with
  `GET /status` every `localProviderPollMs` (config.md §9) until `machineStartTimeoutMs`
  (start → `machine_start_timeout`) or `timeoutS` + `flyWaitTimeoutS` (stop → `provider_error`), and abandons any
  request at its operation's deadline (`provider_unavailable`). `sizes()` is `[]`, so the router never calls
  `/resize`.
- Errors: the files-api.md error envelope `{"error": {"code", "message", "retryAfterMs"?}}` with a §3.4 code (e.g.
  `409 invalid_state` for a resize while running); any other non-2xx answer is mapped by HTTP status as for Fly.
- Status: `state` `stopped` before the first start and after an exit 0 (idle exit, SIGTERM); `failed` after a non-zero
  exit, with `lastExit {exitCode, oomKilled: false, at}`; `providerState` = `state`; `region` and `image` may be null;
  `size` null or the SizeOption last resized to; `updatedAt` = now.
- The runner's environment: `LUNAFOLD_ROUTER_URL` (the `wrangler dev` origin), `LUNAFOLD_MACHINE_TOKEN` (the harness
  bootstraps with `machine.provider: "fly"`, which returns a machine device token; the lifecycle kind comes from the
  Worker's `LUNAFOLD_MACHINE_PROVIDER=local`), `LUNAFOLD_PROVIDER=local`, `LUNAFOLD_IDLE_EXIT` (seconds, `0` = never),
  `LUNAFOLD_DATA` and `HOME` (absolute directories of the run), `LUNAFOLD_PATH_MODE=rewrite`,
  `LUNAFOLD_ACP_AGENT_COMMAND` (the fake ACP agent's argv), `LUNAFOLD_SESSIONS=on`, one fake agent credential (`ANTHROPIC_API_KEY`; none where a
  test signs the agent in, agents.md §3.10), and `PATH`.

## 6. Own Linux machine (Docker)

- Anyone in the host's `docker` group is root on the host and can read the container's environment (`docker inspect`),
  its volumes with the agents' login, and `machine.env`, which keeps an API key at rest (SEC-8). The agents run with
  user id 1000, which is also the id of the host's first user: a program of that user may read what an agent's process
  holds, through `/proc`. The owner should treat the host accordingly: the head of `compose.yaml` says both, and
  install.sh prints nothing about it between its question and Claude's sign-in.
- `deploy/install.sh` (POSIX sh, `umask 077`) is the only installer: setup and the docs use it, `lunafold agent auth
  set --ssh` relies on its layout. It pulls the image first. Then it writes into `--dir` (default `$HOME/.lunafold`, made
  0700) atomically, mode 0600: `machine.env` and `compose.yaml` (deploy/compose.yaml with the image, container and volume
  filled in), and starts the container with `docker compose --project-directory <dir> -f <dir>/compose.yaml up -d` (or the
  equivalent `docker run -d --name lunafold-machine --restart unless-stopped --env-file <dir>/machine.env -v
  lunafold-data:/data -v lunafold-home:/home/luna -v lunafold-users:/Users -v lunafold-work:/work --stop-timeout 30
  --ulimit core=0 --log-driver json-file --log-opt max-size=10m --log-opt max-file=5 <image>`
  when compose is missing or with `--no-compose`). A container of the same name that compose does not manage gets
  `docker stop -t 30` first, never `docker rm -f` (the runner must get its SIGTERM grace, §1.5).
- Who runs docker (D-338): install.sh looks for Docker before it asks for anything. When `docker info` works for the
  user it runs docker as the user. When the daemon refuses the user (not root, not in the `docker` group: the default
  user of the big clouds' images), it runs every docker command with sudo, `sudo -n` where there is no terminal (setup's
  SSH stream) and `sudo` at a terminal, where sudo may ask for the user's password, and says so on stderr; the logs
  command it prints then starts with `sudo`. It never adds the user to the `docker` group. When neither works it stops
  before writing anything and says what to do: run the install as root, or at a terminal where sudo can ask (sudo
  needs a password), or as a user who may use Docker (no sudo); a daemon that does not answer at all: start it.
- Options: `--router-url`, `--enroll-code`, `--image` (required, `MACHINE_IMAGE_REF`), `--env-stdin` (KEY=VALUE lines:
  `LUNAFOLD_ROUTER_URL`, `LUNAFOLD_ENROLL_CODE` or `LUNAFOLD_MACHINE_TOKEN`, `ANTHROPIC_API_KEY`,
  `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`, `LUNAFOLD_PATH_MODE`, `LUNAFOLD_LOG_LEVEL`), `--dir`,
  `--name` (container and compose project name, default `lunafold-machine`; lowercase letters, digits, `_`, `-`),
  `--volume` (default `lunafold-data`), `--no-pull`, `--no-compose`, `--dry-run`, `--help`; `--check` looks and changes
  nothing (§6.2), `--install-docker`, `--report` and `--sign-in` are for an add (§6.1). The code may also come in the
  environment as `LUNAFOLD_ENROLL_CODE`, where a list of processes does not show it: install.sh takes it out of its
  environment before it starts another program. Settings not given are kept from an earlier install in `--dir` (`--name`
  and `--volume` are read back from `<dir>/compose.yaml`).
- Claude's sign-in in install.sh (D-355), only with sessions of our own (§6.1): a server without an API key signs in to
  Claude itself (agents.md §3.10), so
  install.sh never stops for a missing credential, and then writes neither a credential line nor
  `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`. At a terminal, on a first install (no container of that name) with no key on
  stdin or in `--dir`, it asks on `/dev/tty`, after it found Docker: Enter for the owner's Claude plan, or a pasted API
  key. An add asks nothing: it opens the sign-in by itself at its end (§6.1). Anything else gets the reason and the
  question again. The echo is off before the question shows, so a key typed
  or pasted at once is never printed (D-340), and Ctrl-C there ends the install before it wrote anything. After Enter it
  opens `docker exec -it <name> lunafold agent login claude` once the container has started, on `/dev/tty` alone and
  without `--if-needed`: the owner chose his plan just now, so a login that an earlier container left on the volumes
  does not count. When that does not sign in, the install still counts and one line names the command. A `claude
  setup-token` token is refused, on stdin and at the question, with the reason; one that an earlier install left in
  `--dir` is kept, with its date, and a credential without a date gets none.
- `deploy/compose.yaml`: project and service `lunafold-machine`, `container_name: lunafold-machine`, image
  `${LUNAFOLD_IMAGE:?…}` (install.sh writes the literal `<repository>:<version>@sha256:<digest>`), `restart:
  unless-stopped`, `env_file: ./machine.env`, volumes `lunafold-data:/data`, `lunafold-home:/home/luna`,
  `lunafold-users:/Users` and `lunafold-work:/work` (each named so), `stop_grace_period: 30s`, `ulimits: core: 0`
  (Docker's own service unit allows core files, and a `docker exec` has its container's limit, D-358), no `init` (tini
  is in the image), json-file logs `max-size: 10m`, `max-file: "5"` (`logMaxBytes`, `logFilesKept`). install.sh names
  the last three volumes after `--volume`: its name without a trailing `-data`, then `-home`, `-users` and `-work`. They
  hold the agents' homes (D-356): the login of Claude Code, its state, and the space folders under `/Users`; and in
  `/work` the space folders of a computer whose own are not under `/Users`, with what git ignores there, results and
  packages (D-621). A new volume takes the owner and mode of the image's folder.
- `machine.env`: `LUNAFOLD_ROUTER_URL`, `LUNAFOLD_ENROLL_CODE` (first start) or `LUNAFOLD_MACHINE_TOKEN`,
  `ANTHROPIC_API_KEY` with `LUNAFOLD_AGENT_CREDENTIAL_SET_AT` when the server uses a key, `LUNAFOLD_PROVIDER=own`,
  `LUNAFOLD_IDLE_EXIT=0` (with `unless-stopped`, an idle exit would only restart the container), optional
  `LUNAFOLD_PATH_MODE`, `LUNAFOLD_LOG_LEVEL`, and from an add `LUNAFOLD_HOST_NAME` (§1.4).
- Install from setup, two ways; secrets never on a command line:
  - over SSH: setup asks one question first, Enter for the owner's Claude plan (its sign-in opens at the end, below) or
    a pasted API key (D-355). It asks once per server: Enter is kept in its state, so neither a run after an install that
    failed nor a recovery asks again, and install.sh keeps a key that the server has. It streams
    `LUNAFOLD_INSTALL_DEFER=1`, install.sh (its packaged copy), then `printf '%s\n'` with each KEY=VALUE line in single
    quotes, piped into `lunafold_install --image '<reference>' --env-stdin`, to `ssh -T -a -k -x -o
    ClearAllForwardings=yes -- <host> sh -s` (dash reads a script ahead, so the secrets must be part of the script text;
    `printf` is a builtin of the shell, while a here-document can become a file in `/tmp`, D-359). A key goes without a
    date: install.sh takes it from the server's clock;
  - a printed one-liner holding only the router URL, the single-use enrollment code, the image reference and the
    script's SHA-256; it downloads install.sh of that version, checks the hash and runs it, and the owner signs in to
    Claude, or pastes a key, at the script's question on the host:
    `f=$(mktemp) && curl -fsSL https://raw.githubusercontent.com/hazemdawahi/lunafold/v<version>/deploy/install.sh -o "$f" && if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "<sha256>" ]; then sh "$f" --router-url https://<host> --enroll-code lfe_… --image '<reference>'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`
    (on a mismatch it says so on stderr; the line's status is that of the cleanup).
  - Over SSH, an `ssh` exit status 255 is ssh's own failure (no connection, no login): setup says it could not connect
    and to check that `ssh <host> true` works; any other non-zero status is install.sh's (D-340). In a recovery a 255
    stops nothing (D-761, auth.md §6). Nor does it in an update while the router does not show the server `ready`, as one
    that somebody switched off by hand: setup says that it gets this version the next time setup runs while it is on,
    keeps the older image in its record and goes on.
- Online check (D-339): after an install or an update, over SSH or after the owner's Enter for the one-liner, setup
  asks the router (`GET /v1/status`, with the laptop's device token) every 2 s until it shows the machine `ready`, for
  at most `setupOwnMachineOnlineMs`. It takes the state of the server that it installed, by its id in `machines`
  (files-api.md §14.1): that another server is online says nothing about this one. The server tells that id over SSH
  (§6.2). Where nothing can tell it, as after a pasted line or where ssh would have to ask something, it is the only
  server without `addedVia` (files-api.md §12), and setup writes its id down. That holds only for a server that a code of
  setup itself brought in, which the record says: every add leaves an `addedVia`, and one that was cut leaves a record
  without an id. No key ever goes by that (auth.md §6). Where none or several could be it the wait ends at once, and
  setup says so, but not in the run that has just used the code: there the server can be on its way in. A
  runner the install replaced counts as online for `wsCloseGraceMs` after it left, so after an update, or an install
  while a runner was online, only a `ready` seen once that grace has passed counts. Only then does setup say the
  machine is installed (or updated) and online and record when it saw it (`own.onlineAt` in its state). Otherwise it
  says what the router shows (not enrolled, offline) and the one thing to do: on the server, read the last lines of
  `docker logs lunafold-machine` and fix what they say, most often a server that cannot reach the router over HTTPS
  (for a one-liner that left no machine: fix what the line said and run it again); the machine comes online by
  itself once it can, while its enrollment code lasts. Setup goes on with its other steps, and the next run looks
  again while `own.onlineAt` is unset.
- The server's keys come over the SSH of the add (§6.7) and stand in the signed list (trust.md §17), so this computer seals for a key
  that the router had no part in. Setup reads none by itself (values.md §12.1).
- Upgrade: when the image setup recorded for an own machine differs from the release's, setup runs install.sh again
  with only `--image '<new reference>'` (over SSH, with no secrets in the stream; or printed as the one-liner without
  `--router-url` and `--enroll-code`, and waits for the owner to confirm). install.sh keeps `machine.env` and the
  other settings from `--dir`, pulls, recreates the container, and setup records the new image. An upgrade asks nothing
  about Claude and never stops for a missing credential. The agents' homes and `/work` are on volumes (§1.3,
  D-356, D-621), so a login stays, and every file in the space folders. While a job runs or waits there the update waits
  (`job_runs`, §6.3): setup goes on with its other steps, keeps the older image in its record, so that its next run
  tries again, and says so in one line. After a printed one-liner setup records the new image only once the router shows
  the server with this version. An update of one server touches no other one. For each other server that this computer
  added and that runs an older version setup prints the `npx lunafold add` that updates it. Where the router does not have
  the recorded id any more, setup first asks that address over SSH, since the owner can have added the server again on
  another computer: an id that the router has, and that setup did not record for another address, takes its place. Else
  setup forgets that server and installs nothing there (auth.md §6). The id of a server that is still on its way in (`who`
  is `connecting`, §6.2) counts only when the router has it: it can be the one of its last hub.
- Sign-in from a computer (D-355): `lunafold agent login claude --on <[user@]host> [--dir <dir>] [--if-needed]`; `--on`
  takes every address that setup takes, an alias of the ssh configuration too.
  1. Over `ssh -T` it reads the container's name, whether `compose.yaml` declares both home volumes, which credential
     names `machine.env` holds (never a value), and how this user runs docker (D-338). Without the volumes it stops
     before anything, since a login there would end with the container, and says to update the server first, or to give
     it an API key, which every server takes. Where this user's own folder has no Lunafold, and `--dir` names no other
     one, another user of the server set it up: then a container `lunafold-machine` that runs is enough, and that user's
     files stay as they are.
  2. Over `ssh -tt` it runs `docker exec -it <name> lunafold agent login claude --as <host>` on the owner's terminal
     (agents.md §3.10), with `-o LogLevel=ERROR`, so that ssh adds no line to Claude's screen. A container whose Lunafold
     does not know the command (exit 2) gets the words of step 1. With `--if-needed` a server that uses an API key keeps
     it (exit 3 there): the command says how to sign in with the plan instead and ends with 0, without step 3. Every ssh
     call has `RemoteCommand=none`, and docker is the server's own, as in an add (D-626), whatever context this user chose.
  3. Only after a confirmed sign-in, a credential's lines go from `machine.env`, `LUNAFOLD_AGENT_CREDENTIAL_SET_AT` with
     them (temporary file, 0600, rename). The container is not recreated, since that would end the programs that run in
     it: the login counts already (agents.md §2.2), and the old value leaves the container's environment at the
     server's next update. When this step fails the server works on the login all the same, and running the command
     again finishes it.

  On a server that was set up with the printed line, and signed in with the command in the container, nothing takes the
  lines out: every update puts the old value into the container's environment again, where the runner drops it at its
  start, until the owner deletes the lines himself, as that command tells him.

  With sessions of our own (config.md §3) setup runs the command at the end of `init`, once a passkey exists, for a
  server over SSH whose owner chose the plan: when this run installed or updated the server, and as long as no sign-in was confirmed. It passes `--if-needed`,
  except in the run in which the owner chose the plan: then a key that an earlier install left on the server does not
  count. For a server that still has a pasted token it asks once per run, at a terminal, whether to sign in now. It opens
  nothing while the router does not show the server online. A sign-in that did not happen never fails setup: the summary
  at its end names the command.
- `init` installs an own machine after it started the laptop's daemon, so that the router knows the laptop's paths and
  the agents' home is right from the machine's first start (D-356).
- Uninstall prints the commands for the server and runs none there: with sessions of our own (config.md §3) `lunafold
  agent logout claude` in the container first, which another server refuses (§1.10); then what takes the pieces of §6.9
  off the host, as root, with their lines in `<dir>/host.lines`, then the container's removal and its four volumes. So
  it does on a computer that joined and added one (§6.7), where it names nothing else to delete. It names the address
  of each server that this computer knows. On the one that set the hub up it also names, for a server at AWS or Azure,
  what its start key left there (power.md §8.1). The key can be another computer's work: then the hub's word counts,
  while it answers.
- Big files (data.md §6): a laptop's data pipe is `ssh` to this host with a key that may only run
  `docker exec -i <container> lunafold runner data-pipe`. The laptop that adds the server writes that key's line over the
  owner's own SSH session, once install.sh is done (data-moves.md §10). `uninstall` on that laptop takes it away. When
  the owner removes the server on the page, the laptop deletes its half of the key, and the line stays and opens nothing.
  A server added with the pasted line has none, and what the hub cannot carry stays where it is.
- Router view: the owner stops and starts it (power.md §11, §12, §14, modes.md §8.1), where there is a way for both.
  Without one it is always on: `409 machine_always_on`. Resize → `501 not_supported`; `machine.state` follows its power,
  and while that is `on` it is `starting` while the connected runner is setting up, `ready` after, else `offline`
  (modes.md §8); sizes = `[]`.
- **An update and a stop** (D-761). Before setup touches a server that is there, over SSH or with a printed line, it reads
  that server's `MachineStatus.power`. While that is `stopping`, `off` or `not_started` it changes nothing on the
  server, says in one line that gpu-box gets this version the next time setup runs while it is on, and goes on with
  everything else. It waits for one that is `starting`, for at most `setupOwnMachineOnlineMs`. Setup and an update never
  start or stop a server. A recovery ends the server's key first and then goes over SSH, where one that is off does not
  answer: auth.md §6. An update that the owner runs on the server himself during a stop is safe too: a new process of
  the runner has saved nothing, so it does not power the host off before it has saved again (power.md §10.3).

§6.1 to §6.8 are the add: one command, or one pasted line, that looks at a server, sets up what is missing and opens the
agents' sign-ins (D-633). `init` with `--own-host` or `--own-one-liner` still installs a server as above.

### 6.1 The steps of install.sh, and an add

One short main function calls one function for each step, in this order:

| Step | What it does |
|---|---|
| `look` | looks at the server (§6.2) and stops where §6.3, or §6 above, says so |
| `docker` | only with `--install-docker`, which is not in this version: installs Docker, or starts one that stands still (§6.4) |
| `image` | pulls the image. An add keeps an image that is there, and a newer version that is there |
| `files` | writes `machine.env` and `compose.yaml`; an add also writes the server's name (`LUNAFOLD_HOST_NAME`, §1.4) |
| `start` | starts the container. An add leaves one alone that runs with these settings and this image |
| `join` | only with `--report`: waits until the hub let this server in or will not, for at most `serverJoinWaitS`, and tells what the runner says then (`who=` and `device=` below) |
| `word` | only in an add without `--report`, which is a pasted line (§6.6): shows the word and waits for the owner's answer (§6.5) |
| `sign-in` | opens the agents' sign-ins (today Claude's, §6 above); only with sessions of our own (below) |

- The host's own pieces (§6.9) run right before `files`, since both files hold what they say, and right after `start`.
  When a line changed there (`again`), `files`, `start` and the pieces run once more.
- The numbers that it needs (config.md §9, area `add`) stand in it once each, as `<name>=<value>` at the start of a
  line, and a test compares them.
- A step that fails ends the run. A run that the look stops has written nothing. `machine.env` and `compose.yaml` come
  only after the image, so after a download that stopped an older server runs on as it was, with its old settings.
- The question about the sign-in (a first install at a terminal, without a key) comes right after the look and before
  the first change. An add has no such question: nobody is needed until the word or the sign-in.
- **Without sessions of our own** (config.md §3; install.sh reads `LUNAFOLD_SESSIONS` and `LUNAFOLD_TEST_HOOKS` from its own environment) the
  question about the sign-in is left out, and so are the sign-ins at the end of a pasted line: it asks nothing at all.
  `--sign-in` works as below in both cases, since only an `add` with such sessions passes it, and ssh takes no variable
  along.
- **An add** is a run with `--install-docker` or `--report`. Only an add stops at the outcomes of §6.3 and keeps a log.
  Every other run, which is an install or an update by `init`, stops only where §6 above says so, and at `old_work` and
  `job_runs` (§6.3). It takes the same lock and waits for it.
- `--install-docker`: the owner agreed to the change of his server (§6.8). Where Docker answers it does nothing.
- `--report`: a program runs install.sh and reads along (§6.7). Nothing is asked and no sign-in opens but that of
  `--sign-in`, and stdout has only these lines:

  | Line | Meaning |
  |---|---|
  | `step=<name>` | the step begins; a step with nothing to do has no line, and `join` never has one. `step=password` stands right before sudo asks on the terminal |
  | `device=<id>` | the `device` of §6.2, once Docker answers: a look cannot tell it where sudo asks for a password. It stands once more after `who=`, and the last one counts |
  | `who=<state>` | right before the end of a run that started Lunafold, or found it started: the `state` of §6.5 |
  | `> <text>` | a line of another program, such as apt-get or docker, cut like a value of §6.2 |
  | `reason=<text>` | why a step failed, in that program's words: one line, without `E: `, `docker: ` or `Error response from daemon: ` in front, cut like a value of §6.2; `it did not say why` where it said nothing |
  | `outcome=<word>` | how the run ended (§6.3): the last line but the next one |
  | `sign_in=<agent>` | after `--sign-in <agent>` alone: from here to the end the terminal belongs to that sign-in |

- Without `--report` an add says the same on the console. Behind `ok`: "{hostname}: {system}, {cpus} CPUs, {memory} GB
  memory. {line}", with the line of §6.3. Plain: "Looking at this server.", "Setting up Docker. This takes about a
  minute.", "Downloading Lunafold. This can take a few minutes.", "Starting Lunafold.", "Now answer on your dashboard.
  It asks about this word:", at the end, after any sign-ins, "It is on your dashboard now. For your projects, type this on your
  computer:" with `npx lunafold add user@server` under it (whole-folder.md §2), and after Ctrl-C (status 130) "The setup goes on here. Paste the same line again to see how it ended."
  Behind `x`, where the work
  did not go on, also after Ctrl-C: "The setup stopped in the middle. Paste the same line again to go on." Behind `!`:
  "That sign-in did not finish. This opens it again:", with `sudo docker exec -it {container} lunafold agent login
  <agent>`.
- **A lost connection ends nothing, and Ctrl-C neither.** From `docker` to `join` the work runs in a process that goes
  on without its terminal and its caller. Docker and apt-get take Ctrl-C back for themselves, so they start through
  `setsid`, without a terminal, where it is there. The process writes the same lines to `<dir>/install.log` (0600, no
  secret in it), and the run that was called reads along.
- **One run at a time.** In the folder `<dir>/install.lock` the file `process` holds the id and the start of the process
  that works, and `log` says that install.log is its own. While that process lives, another add starts nothing (`busy`):
  it tells the lines of that log from the first one, and their outcome is its own. But one that waited for an add of
  another hub ends with `other_hub`, and one that waited for `init`, which has no log, or whose API key that add did not
  bring, goes on with a start of its own. `init` waits for either, says so once on stderr, `install.sh: another setup is
  at work on this server, so this one waits for it`, and does its own work then. Without that, two at the same moment take
  each other's container away. A lock whose process has ended counts for nothing, also when another process has its number
  by now. A dry run takes none.
- **A container without its name.** Compose makes a new container as `<id>_{container}`, takes the old one away and gives
  the new one the name last. An update that was cut in between leaves one that no question by the name finds, also none
  for a job. So right after `docker` install.sh looks for the containers of this compose project: one whose name ends in
  `_{container}` gets the name back where nothing else has it. One that never ran, beside the old one, goes, and compose
  makes it again.
- **The server's own Docker.** Where `DOCKER_HOST` or a context leads this user's `docker` to another machine, an add
  calls it with `-H unix:///var/run/docker.sock`. Its container is a compose project of its own: `-p {container}` wins
  over a `COMPOSE_PROJECT_NAME` of the owner's. Where the registry refuses the image to the sign-in that this user has
  there, an add pulls it once more without one (`docker --config` with a folder that is not there).
- **A password for sudo** (`root` is `password`, §6.2): sudo asks for it once, itself, on the terminal, and `sudo -n -v`
  keeps the answer alive while the run lasts. Lunafold never sees the password. sudo remembers it for that terminal
  alone, so here a lost connection and Ctrl-C do end the work, and the next run goes on from what is there. A sudo that
  remembers nothing (`timestamp_timeout=0`) would ask for each command, so the add ends before anything has changed
  (`sudo_again`).
- `--sign-in <agent>` (with `--report`): where sudo asked for its password, the sign-in of that agent opens at the end of
  the run, on the same terminal, once the server is connected. It does not where the server has an API key. The status of
  the run is then the one of the sign-in.
- After `docker` an add looks at the image and at Lunafold once more, since only a Docker that answers shows them, and
  stops by the same table.
- Status 0 for `done`, for `connected` and for a finished `--check`, else 1; the run of `init` has one more (§6.3).

### 6.2 The look

`install.sh --check --router-url <url> --image <reference> [--dir DIR] [--name NAME] [--volume NAME]` says what is so
and changes nothing. It needs no terminal and works for every user.

- It finds out by trying and never by the words of a message, which differ between systems. Each question to the
  network, to Docker or to sudo ends after `serverCheckTimeoutS`; a Docker that left one open is asked nothing more. Of
  `machine.env` and of the container's settings it takes the hub's address and nothing else.
- Where systemd holds `docker.socket` open, one question starts a Docker that its owner stopped, with all its containers.
  So systemd is asked first: `docker.socket` active and `docker.service` not is a Docker that does not run.
- On stdout stands every key of this table, in this order, as `key=value` on a line of its own, empty where nothing is
  known. A value has only letters, digits, spaces and `._()/+:@-`, and at most `serverTextMaxChars` characters; a longer
  one loses its middle (` ... `), since an error names its cause at the end. So it cannot start a line, steer a terminal
  or carry a command. A `name` has only letters, digits, `_` and `-`, at most `deviceNameMaxChars`, and an `address`
  only letters, digits and `._:/-`: these two stand in a sentence of Lunafold's.
- A reader starts at `check=1`, since a login may print text of its own. Without `check=1`, without `end=1`, or with a
  value that this table does not allow, there was no answer. It skips a key that it does not know, and of a key that
  comes twice it takes the first.

| Key | Values | What it says |
|---|---|---|
| `check` | `1` | the first line, and the number of this table |
| `os` | text | `uname -s` in small letters: `linux`, or something else |
| `arch` | `amd64` \| `arm64` \| `other` | what the programs of this system run on; a 32 bit system is `other`, on a 64 bit processor too |
| `system` | text | name and version in `/etc/os-release`, without `GNU/Linux`: `Ubuntu 24.04`, `Debian 13` |
| `family` | `apt` \| `fedora` \| `amazon` \| `redhat` \| `suse` \| `arch` \| `alpine` \| `other` | how this system gets Docker (§6.4): `apt` where `apt-get` and `dpkg` are, else by `ID` in `/etc/os-release`, else by the first word of its `ID_LIKE` that names one |
| `hostname` | name | the server's own name as a device name: up to the first dot, `-` for any other character, at most `deviceNameMaxChars` |
| `cpus` | number | its processors |
| `memory_mb` | number | its memory, in MiB |
| `disk_free_mb` | number | what is free where Docker keeps its data, or will keep it, in MiB; the smaller of two disks where it keeps the images in `/var/lib/containerd`, as `DriverStatus` in `docker info` says and a new Docker does |
| `root` | `yes` \| `sudo` \| `password` \| `no` | this user is root; or sudo works without a password; or sudo is there and does not; or there is none |
| `docker` | `ok` \| `sudo` \| `refused` \| `stopped` \| `missing` \| `impossible` \| `snap` \| `rootless` \| `podman` \| `desktop` | Docker answers this user; or only through sudo; or neither; or it is there and does not run; or it is not there, and the command `docker` without `dockerd` is none; or it does not run and cannot, since the server is itself a container without CAP_SYS_ADMIN (`CapBnd` in `/proc/self/status`); or it is a snap; or runs without root; or the command is Podman's; or it is Docker Desktop |
| `hub` | `yes` \| `no` \| `unknown` | the hub answers `/v1/health` with 200; or nothing answers, over plain http neither; or nobody can tell: only the secure connection fails, as with a wrong clock or without `ca-certificates`, or there is neither curl nor wget |
| `registry` | `yes` \| `no` \| `unknown` | the same for the image's registry, where any HTTP answer of `https://<registry>/v2/` is a `yes` |
| `clock_off_s` | number | how many seconds this clock is away from the `Date` of the hub's answer, taken over plain http where https failed |
| `image` | `yes` \| `no` \| `unknown` | whether the image is here; `unknown` where Docker does not answer |
| `container` | `running` \| `older` \| `stopped` \| `none` \| `unknown` | Lunafold's container runs, with this image or a newer version; or it runs with another image (of two versions for testers, `2.0.0-rc.1` and `2.0.0-rc.2`, the number at the end says which is newer, and where the words before it differ what is there stays, D-1768); or it is there and does not run, or is paused or starts again and again; or there is none |
| `files` | `yes` \| `no` | whether `<dir>/machine.env` is there |
| `volumes` | `yes` \| `no` \| `unknown` | whether one of its four volumes is there |
| `version` | text | the version of the Lunafold that is here: the tag of its container's image |
| `hub_there` | address | the hub of the Lunafold that is here: its address without `https://` |
| `who` | `connecting` \| `waits` \| `asks` \| `connected` \| `refused` \| `expired` | what its runner says (§6.5); empty for an image that does not know the question |
| `device` | text | its id in that hub, or the last one that it had |
| `busy` | `yes` \| `no` | whether another add is at work here now (§6.1) |
| `home_ip` | address | the server's own IPv4 address with its prefix length on the card of its default route, `192.168.1.20/24`; only a private one (RFC 1918), else empty |
| `home_gateway` | address | the MAC address of the gateway of that route, from `/proc/net/arp`; empty when it is not there |
| `at_home` | `yes` \| `no` | whether an install here was told `--at-home` (§6.9) |
| `notes` | text | the notes of §6.3 that apply, with a space between them |
| `outcome` | text | one outcome of §6.3 |
| `end` | `1` | the last line |

### 6.3 What follows from it

The first row that applies is the outcome of the look. An outcome has one line, word for word as below, and some have a
command, which stands alone on the line under it.

- In a line `{hub}` and `{hub_there}` are addresses without `https://`, `{registry}` is the image's registry, `{disk}`
  is `disk_free_mb` / 1024 rounded down, `{min}` is `serverDiskMinMb` / 1024, `{memory}` is `memory_mb` / 1024 rounded
  up, `{reason}` is the `reason` of §6.1, and `{dir}`, `{container}` and `{volumes}` are this install's folder, container
  and four volumes.
- A command is written for a user who needs sudo. `sudo ` goes for root, and before `docker` where Docker answers this
  user.
- **Next** is what an add from a computer does (§6.7): `stop` ends it with status 1; `wait` looks again every
  `addLookAgainMs` and goes on by itself, for at most `enrollmentCodeTtlMs`; `install` goes on with the install;
  `sign-in` has nothing to install and goes on with the sign-ins, but for a server at home that no computer of its
  network has told so (`noPlan` is `not_seen`): from that network it is installed once more, with `--at-home` (D-760).
  A word that this table does not have is no answer (§6.2). A command stands there as `ssh -t <address> '<command>'`,
  for the terminal that the owner is at; a link stays a link, and `lunafold jobs`, which is for his computer, as it is.
- On the server's own console install.sh does the same in plain ASCII: `ok`, `!` (a note) or `x` before the line, folded
  at blanks to 80 columns, and the command never folded. Who pasted a line does that again, so there "add the server
  again" and "add it again" are "paste the same line again", "Add the server with" is "Paste the same line as", and ", or
  with a user" is ", or as a user". There `busy` reads along (§6.1), `connected` opens the sign-ins
  with `--if-needed`, and `docker_by_hand` cannot wait: it ends after one more line, "Then paste the same line again. It
  works until its hour is over."

| Outcome | When | Line | Command | Next |
|---|---|---|---|---|
| `not_linux` | `os` is not `linux` | This is not a Linux server. Take one with Linux and a 64 bit x86 or ARM processor. | | stop |
| `wrong_cpu` | `arch` is `other` | This system is not a 64 bit x86 or ARM one. Put a 64 bit system on the server, or take another server. | | stop |
| `busy` | `busy` is `yes` | A setup is still at work on this server. This one waits for it. | | wait |
| `other_hub` | `hub_there` is another hub | This server belongs to another hub, {hub_there}. To move it to yours, run this first. It deletes the Lunafold there, with its files and sign-ins: | `sudo docker stop -t 30 {container}; sudo docker rm {container}; sudo docker volume rm -f {volumes}; rm {dir}/machine.env {dir}/compose.yaml` | stop |
| `connected` | `container` is `running`, `who` is `connected`, `hub` is not `no`; in an install only without another code or API key than the one that is here, since a new start alone hands them over, and without a new `--at-home`, or `--gpu` or `--no-gpu` from an add on a computer, which its pieces have to hear (§6.9; `not_connected` then) | Lunafold runs here and is connected to your hub. | | sign-in |
| `docker_impossible` | `docker` is `impossible` | This server shares its system with others, so Docker cannot run on it. Take a server with a Linux system of its own. | | stop |
| `docker_snap` | `docker` is `snap` | Docker is here as a snap, which cannot read Lunafold's settings. Add the server again after this, which removes that Docker and everything in it: | `sudo snap remove docker` | stop |
| `docker_rootless` | `docker` is `rootless` | This user's Docker runs without root and can end when the user signs out. Add the server with another user, such as root. | | stop |
| `docker_podman` | `docker` is `podman` | The docker command here is Podman's, which does not start Lunafold again after a restart. Remove the package podman-docker, then add the server again. | | stop |
| `docker_desktop` | `docker` is `desktop` | Docker Desktop ends when its user signs out. Put Docker Engine on this server instead, then add it again: | https://docs.docker.com/engine/install/ | stop |
| `no_root` | `docker` is `missing` or `stopped` and `root` is `no`, or `docker` is `refused` and `root` is not `password` | This user may not use Docker here and cannot become root. Add the server with root, or with a user who may use sudo. | | stop |
| `clock_wrong` | `hub` or `registry` is not `yes`, and `clock_off_s` is over `serverClockOffMaxS` | This server's clock is wrong, so its secure connections fail. Set it with this, then add the server again: | `sudo timedatectl set-ntp true` | stop |
| `no_hub` | `hub` is `no` | This server cannot reach your hub, {hub}. Let it open connections to port 443, then add it again. | | stop |
| `no_registry` | `registry` is `no`, `image` is not `yes` | This server cannot reach {registry}, where Lunafold comes from. It needs an IPv4 address and port 443. | | stop |
| `disk_full` | `disk_free_mb` is under `serverDiskMinMb`, `image` is not `yes`, `container` is not `older` | Only {disk} GB are free on this server, and Lunafold needs {min}. Free some space or take a bigger disk, then add it again. | | stop |
| `other_user` | `container` is `running`, `older` or `stopped`, `files` is `no` | Another user of this server set up Lunafold here. Add the server with that user. | | stop |
| `leftover` | `volumes` is `yes`, `container` is `none`, `files` is `no` | This server has the files and sign-ins of an earlier Lunafold, and nothing says of which hub. Add the server again after this, which deletes them: | `sudo docker volume rm -f {volumes}` | stop |
| `docker_missing` | `docker` is `missing`, `family` is `apt` | Docker is missing. | | install |
| `docker_by_hand` | `docker` is `missing`, another `family`; while `gpu_driver` sleeps (launch.md) every `family`, and also when `docker` is `stopped` | Docker is missing. This installs it: | the one of §6.4 | wait |
| `docker_stopped` | `docker` is `stopped` | Docker is here but does not run. | | install |
| `docker_password` | `docker` is `refused` | Docker is here. sudo asks for your password to use it. | | install |
| `older` | `container` is `older` | Lunafold here is an older version. | | install |
| `stopped` | `container` is `stopped` | Lunafold is here but does not run. | | install |
| `not_connected` | `container` is `running`, or `files` is `yes` | Lunafold is here. This connects it to your hub. | | install |
| `ready` | nothing of the above | Ready for Lunafold. | | install |

A note stops nothing. It is told once, before an install:

| Note | When | Line |
|---|---|---|
| `low_disk` | `disk_free_mb` is under `serverDiskLowMb`, `image` is not `yes`, `container` is not `older` | {disk} GB are free. That is enough to start, but little for big projects. |
| `low_memory` | `memory_mb` is under `serverMemoryLowMb` | This server has {memory} GB of memory. Big jobs may need more. |
| `sudo_password` | `root` is `password`, `docker` is `missing` or `stopped` | sudo on this server asks for your password. |
| `docker_at_boot` | `docker` is `ok`, `sudo` or `refused`, systemd runs, `systemctl is-enabled docker.service` says `disabled`, and `power` sleeps (launch.md): awake, its helper has Docker start with the server | Docker does not start with this server, so Lunafold is away after a restart. As root, systemctl enable docker changes that. |

A run that started to work ends with one of these. `no_root` ends it too, when sudo says no on the terminal, and
`line_over` ends a pasted line before its first change:

| Outcome | When | Line | Command |
|---|---|---|---|
| `done` | the container runs | Lunafold runs on this server. | |
| `sudo_again` | sudo took the password and wants it again right after it (§6.1) | sudo on this server asks for the password each time, which this setup cannot answer. Add the server with root. | |
| `docker_conflict` | §6.4 | Installing Docker would change other packages here, so nothing was installed. Install Docker yourself, then add the server again: | https://docs.docker.com/engine/install/ |
| `docker_failed` | apt-get failed | Docker could not be installed: {reason}. Try it yourself, then add the server again: | `sudo apt-get install docker.io` |
| `docker_dead` | Docker does not answer within `dockerStartWaitS` | Docker is installed but does not start. This shows why: | `sudo journalctl -u docker -n 20 --no-pager` |
| `image_failed` | the image did not come: `{reason}` is the last part of the `reason` here, such as `connection refused` | The download of Lunafold stopped: {reason}. Add the server again to go on. | |
| `files_failed` | the folder or a file cannot be written | Lunafold cannot write its settings to {dir}: {reason}. Repair that, then add the server again. | |
| `start_failed` | the container does not start, or does not run `dockerAgainS` later: `{reason}` is the last error in its log then, or the last line that is none of the runner's own | Lunafold did not start: {reason}. This shows more: | `sudo docker logs --tail 20 {container}` |
| `line_over` | §6.6 | This line does not work any more. To add this server, type on your computer: | `npx lunafold add user@server` |
| `refused` | §6.5 | This server was not let in. To try again, type on your computer: | `npx lunafold add user@server` |
| `expired` | §6.5 | The hour of this line is over. To add this server, type on your computer: | `npx lunafold add user@server` |
| `job_runs` | a job runs in the container, or a start waits there (below) | A job runs or waits on this server, and an update would end it. Add the server again when it has ended. This shows your jobs, on your computer: | `lunafold jobs` |
| `old_work` | the container has nothing mounted at `/work` (below) | This server has the early version of Lunafold, and an update would delete its folder /work. Nothing changed. Add the server again after this, which saves that folder and takes the early version away: | `sudo docker stop -t 30 {container} && sudo docker cp {container}:/work old-work && sudo docker rm {container}` |

- **`old_work`** (D-621) is asked right after `docker` (§6.1), before the image and before anything has changed. A
  container of this name, running or not, that has no mount at `/work` keeps that folder in itself, so a new one would
  delete it. install.sh saves and deletes nothing there itself. Its command stops the container before it copies: what is
  written there during a copy would go with the container. `--dry-run` does not ask.
- **`job_runs`** (D-622) is asked in `start`, right before the container would be stopped, and only where one would be:
  whether the keeper of a job (jobs.md §4) runs in it, or a start waits there (its note is in `waits`, jobs.md §13.3).
  Both are one question, so that little time passes before the stop:
  `sh -c 'pgrep -f " [_]_keep "; [ $? != 1 ] || cat /data/state/starts/*.json | grep "\"state\":\"waits\""'` in the
  container. 1 means none, and any other answer of a container that runs counts as a job. Then nothing is stopped, and
  the job and the Lunafold that is here go on. The image and the files are new by then, so the next run only has the start
  left. A container that is paused (`docker pause`) keeps what runs in it, so it counts as a job. One that does not run has
  none, whatever its notes say. A job whose keeper hangs keeps the update away too: `sudo docker stop -t 30 {container}` on
  the server ends what runs there, and the next run goes on.
- **The run of `init`**, without `--report` and without `--install-docker`, says the line and the command of these two on
  stderr. Its status is 3 for `job_runs`, so that setup can go on, and 1 for `old_work`.

### 6.4 Docker on the server

- **Not in this version** (launch.md, `gpu_driver`; D-1397): `--install-docker` is refused, and an add installs and starts
  no Docker. `docker_by_hand` names the command for the person instead, on every system: the table below, and with `apt`
  `sudo apt-get update && sudo apt-get install -y docker.io`. With a Docker that stands still its line is "Docker is here
  but does not run. This starts it:" and its command `sudo systemctl enable --now docker`, on Alpine `sudo rc-update add
  docker default && sudo rc-service docker start`. The add waits for it and goes on by itself. All else up to that table holds while it is awake.
- Only with `--install-docker`, as root or through sudo, install.sh installs Docker or starts one that stands still. One
  that answers it never touches. No user joins the `docker` group (D-338). Docker stays when Lunafold goes.
- It installs with apt-get alone, and only the system's own packages: no script, key or repository from elsewhere. It
  takes each of these that the system has, so a release that nobody tried yet works by the same rule:

  | Package | When |
  |---|---|
  | `docker.io` | always |
  | `ca-certificates` | where it is missing: Docker checks the registry's certificate with them. Named where it is here, apt-get would renew it, and stop where the owner holds it |
  | `docker-cli` | where it is a package of its own: the command `docker` is in it then |
  | `docker-compose-v2`, else `docker-compose` | where its version is 2 or later. Without it the container starts with `docker run` (§6) |
  | `apparmor` | where the kernel uses AppArmor (`/sys/module/apparmor/parameters/enabled` is `Y`) and `apparmor_parser` is missing: Docker starts no container then |

- On 2026-12-23 that gave, on amd64 and arm64, beside `ca-certificates`:

  | System | Packages |
  |---|---|
  | Ubuntu 22.04, 24.04 and 26.04 | `docker.io` `docker-compose-v2` |
  | Debian 12 | `docker.io` |
  | Debian 13 | `docker.io` `docker-cli` `docker-compose` |

- The order: when `docker-ce`, `docker-ce-cli`, `containerd.io` or `moby-engine` is there, nothing is installed
  (`docker_conflict`). After an install of its own that was cut off, `dpkg --force-confold --configure -a` comes first.
  Then `apt-get update` with `-o APT::Update::Error-Mode=any`, tried again for at most `aptWaitS` while another package
  job holds the lists or the downloads. When it fails, the lists that are here are used, and its reason is told where
  they do not do. Then the install with `-s`: when it would remove a package, nothing is installed (`docker_conflict`).
  Then the install itself, with `-y`, `--no-install-recommends`, `-o Dpkg::Options::=--force-confold`,
  `-o DPkg::Lock::Timeout=<aptWaitS>`, `DEBIAN_FRONTEND=noninteractive` and `NEEDRESTART_SUSPEND=1`, so that it asks
  nothing and restarts no other service. What runs as root has the umask 022.
- The start, also of a Docker that stands still, on every system: `systemctl enable --now --no-block docker`, since
  Docker's unit has no limit for its start; or, where systemd does not run, `rc-update add docker default` where OpenRC
  is and `service docker start`. Then `docker info` until it answers, for at most `dockerStartWaitS`; a question that it
  leaves open counts with its `serverCheckTimeoutS`.
- For `docker_by_hand` Lunafold shows the command that the system's own pages, or Docker's, give for Docker and its
  start at every boot. The names are those of `ID` and `ID_LIKE` in `/etc/os-release`:

  | Family | Names | Command |
  |---|---|---|
  | `fedora` | `fedora` | `sudo dnf install -y moby-engine && sudo systemctl enable --now docker` |
  | `amazon` | `amzn` | `sudo yum install -y docker && sudo systemctl enable --now docker` |
  | `redhat` | `rhel` `centos` `rocky` `almalinux` `ol` | `sudo dnf install -y dnf-plugins-core && sudo dnf config-manager --add-repo https://download.docker.com/linux/rhel/docker-ce.repo && sudo dnf install -y docker-ce && sudo systemctl enable --now docker` |
  | `suse` | `suse` `opensuse` `sles` | `sudo zypper --non-interactive install docker && sudo systemctl enable --now docker` |
  | `arch` | `arch` | `sudo pacman -S --noconfirm docker && sudo systemctl enable --now docker` |
  | `alpine` | `alpine` | `sudo setup-apkrepos -o; sudo apk add docker && sudo rc-update add docker default && sudo rc-service docker start` |
  | `other` | any other | https://docs.docker.com/engine/install/ |

  Awake, a server of the family `apt` gets Docker from install.sh and never sees its command. Its Docker starts at every
  boot by itself. Alpine has Docker in its community repository, which a new system has switched off: `setup-apkrepos -o` switches it on.
  Before Alpine 3.20 it does not know `-o`, so what follows it runs in any case.

### 6.5 The word on the server

The runner keeps its claim (auth.md §3.1) in `/data/state/claim`, and in `/data/state/who` how far it came and with
which code, as its SHA-256. `docker exec <container> lunafold runner who` tells it: `state=`, `word=` and `device=`, a
line each, empty where there is nothing to say, and `online=yes` or `online=no`: whether it is connected to the hub now
(§1.8). Status 0, or 1 before there is anything. An image from before answers with status 2 and starts nothing.

| `state` | While |
|---|---|
| `connecting` | the hub has given no final answer yet |
| `waits` | this server is on no list of machines yet, was taken off it, or runs on a copy of another one's disk (trust.md §17). It asks the hub nothing. An add goes on with its keys |
| `asks` | the hub waits for the owner's answer. Only now there is a `word`, the hub's |
| `connected` | the hub let this server in |
| `refused` | the owner said no, or the hub does not know this one any more |
| `expired` | the hour of the code is over |

- While the hub has no room for one more server (`too_many`, auth.md §3.1) the state stays `connecting`: the runner asks
  again with the same code, with a pause that grows, so the server comes in once there is room. A hub with a list takes
  no code, and it asks there too, until `add` brings the list that names it: then it asks with no code any more, and its key gets it
  a token (trust.md §10.2).
- The answer is about the code that this container was started with. While `who` is still about another one, as right
  after a start with a new line, the state is `connecting`.
- `device` is this server's id in the hub, or the last one that it had, whatever the state. A server without one was
  never let in.
- The hub answers a no and the end of the hour with the same `401`. `expired` is that answer after `asks`, once the time
  in its `Date` header is past `expiresAt`; any other is `refused`. The server's own clock decides only for a hub that
  sends no `Date`.
- install.sh asks every `enrollAskIntervalMs`, for as long as the code can live (`enrollmentCodeTtlMs`). In `asks` the
  word stands alone on the console's last line, and nothing comes after it until the owner has answered, but another
  word. With an image from before, install.sh goes on without a word.
- After `setupOwnMachineOnlineMs` without a word one note says so, and the wait goes on: "Lunafold runs here but does not
  reach your hub yet. This shows why:", with `sudo docker logs --tail 20 {container}`.
- After `connected` the sign-ins open, where there are any (§6.1). After `refused` and `expired` there is one line, and
  what a pasted line made on
  this server goes again: the container, the volumes, `machine.env` and `compose.yaml`, and the folder where nothing else
  is in it. Before it makes them it notes them in `<dir>/install.lock/made`, so the line that is pasted again after a
  console closed knows them too. The note goes once the hub let the server in. A server with a `device` loses nothing,
  and Docker and the image stay.
- When the console closes, the container waits on, and the owner's yes counts all the same. The runner of a server that
  was refused stays up and asks the hub nothing more, also after a restart, until it is started with another code or an
  `npx lunafold add` lets it in. Jobs that still run there end (§1.5, status 3).

### 6.6 The line for a server without SSH

The router makes it with `pastedLine` (contracts/ts/src/server-add.ts) from its own release version, its address, the
code (auth.md §3.1, `via: "line"`), `LUNAFOLD_MACHINE_IMAGE` and `LUNAFOLD_INSTALL_SHA256` (config.md §4). A router that
lacks one of them, or that is no release, offers no line. This is its form:

`LUNAFOLD_ENROLL_CODE=lfe_… sh -c 'c=$LUNAFOLD_ENROLL_CODE; unset LUNAFOLD_ENROLL_CODE; f=$(mktemp) && u=https://raw.githubusercontent.com/hazemdawahi/lunafold/v<version>/deploy/install.sh && { curl -fsSL "$u" -o "$f" || wget -qO "$f" "$u"; } 2>/dev/null; if [ "$(sha256sum "$f" | cut -d" " -f1)" = "<sha256>" ]; then trap : 1 2; LUNAFOLD_ENROLL_CODE=$c sh "$f" --router-url https://<host> --image "<reference>" --install-docker --gpu; else echo "x   install.sh did not arrive whole. This server needs curl and the internet." >&2; fi; rm -f "$f"'`

- The code stands in the environment and not in the arguments, so no list of processes shows it, and of what the line
  starts only install.sh gets it.
- `sh -c` runs it, since the owner's own shell can be fish, which has no `f=…`. With `trap : 1 2` the downloaded file goes
  also after Ctrl-C and when the console closes.
- The agreement (§6.8) stands above the line in the web app, so the line has `--install-docker` and `--gpu` (§7.9) and
  asks nothing about either.
- **A line that is over changes nothing.** Before the first change install.sh asks the hub whether the line still counts
  (`POST /v1/enroll/check`, auth.md §3.1), with the code in the body alone. On `401` and `409` the line ends with
  `line_over`; on a server that is connected to this hub it only opens the sign-ins. Any other answer, or none, holds
  nothing back. A line whose code is here already is not asked about: it goes on from what is here.
- The line can be pasted again while its hour lasts: the look finds what is there, and the same runner with the same
  code has the same word.

### 6.7 The add from a computer

`npx lunafold add <[user@]host>` adds the server; `lunafold add` is the same command and only starts it.

While `gpu_driver` sleeps (launch.md) an add installs nothing on the server but Lunafold: it asks for no agreement (§6.8) and
passes no `--install-docker`. One without `--no-gpu` passes `--gpu`, also where the hub shows the card as `off`: it takes
back an earlier no, and is a yes to no driver (D-1398).

1. `lunafold add --hub`: what the hub has now.
2. One SSH connection, and the look over it (§6.2), with the install.sh of add's own package.
3. One line, `<name>: <system>, <cpus> CPUs, <memory> GB memory.` An outcome that goes on stands behind it in the same
   line, any other on lines of its own. Then what §6.3 says is next.
4. The GPU's look: `gpu.sh look` (§7.1), from add's own package, over the same connection, before an install and never
   where nothing else is missing, unless the hub shows the GPU as `off` and `--gpu` was typed. Then the agreement
   (§6.8). It names what changes there where Docker is installed or started, or where `gpu_needs` has `driver`. Before it, for a
   server without files of Lunafold, the folder is compared with the free room (whole-folder.md §3). Where `--gpu` was typed and the
   look gave no answer, the agreement names the driver all the same.
5. For a server that the hub does not have ("Which server is this one?" below), a hub without room (`connects` has no
   `server`) says so before the owner is asked anything. No code is made: the server comes in by the list of machines.
6. The install: `KEY=VALUE` lines and the script go through ssh's stdin as in §6, with `--env-stdin --report`, and
   `--install-docker` after the agreement. `--gpu` too when the driver was part of it or he typed it; `--no-gpu` when the
   owner said no to the driver or typed it. Else neither, also after a look at the GPU that gave no answer: the server
   looks again by itself, and installs nothing that needs a yes (§7.9).
7. Where the server says `waits` (§6.5) it reads the server's keys over the same connection, asks for the owner's yes and brings the
   server the list (trust.md §17). Then it waits until the hub shows the server `ready`, as setup does (D-339), and the server says so too.
8. With sessions of our own (config.md §3): the sign-in of each agent that is on (`agentsOn`, contracts/ts/src/agent-profiles.ts: those that every machine has
   without an Add, today Claude) and that the hub does not show as signed in there (`signedIn`), one after the other:
   `lunafold agent login <agent> --on <address> --if-needed`. An agent that the owner added is set up on the new server
   by itself, and he signs in to it from its page (agents.md §3.12). Then
   it waits until the hub knows of them, for at most `addSignInSeenMs`, so that its last line is true: the server can be
   picked. Only with `--key` the server gets an API key instead, and no sign-in opens. A `claude setup-token` token is
   refused as in §6.
9. Where the hub shows a GPU of this server that is `setting_up`, `restarting`, or `restart` with `now` (`gpu` in
   `AddHubAnswer`), it follows that, for at most `addGpuWaitMs`: one line that changes, and at the end the state's own
   line. After an install that went to its end, for a GPU that the look found, it waits up to `addLookTimeoutMs` for the
   hub's first word on it. A server that is away for the restart is waited for within the whole time. Ctrl-C and a lost
   connection end only the words. The GPU never changes the status of an add.
10. The last lines, after an add that connected the server: "Your projects are on their way there." and "To see all your
   computers and servers:" with the command `lunafold machines`.

- **The yes to the whole folder** is the program's own question, after the install and before the server gets any file
  (trust.md §17): `lunafold trust server` asks and signs the list that names the server. A no leaves Lunafold there, waiting
  and without a file, and the next add asks again.

- **No to the driver alone** is no end of the add: where only the driver needs the yes, the server is added without it.
- **No saved progress.** Every run looks again and does the first thing that is missing. Where nothing is missing it
  says so in one line and asks nothing. Of a server it records what `init` records (`machine`, `own` and
  `done.machineSecrets` in setup's state) and its id in the hub, so that an update, `--recover` and uninstall know it.
  `own` is the server that this computer set up or added last. `servers` there has the address and the id of each one
  that it added, so a second add does not make it forget the first. No sign-in is left out because of that record: the
  server can have been made new since. A later `init` keeps the recorded name, and `--machine none` there means only that
  `init` adds none: the server that was added stays.
  `init --own-host` on a hub that was made without a server names `npx lunafold add` and changes nothing. So it does on a
  computer that updates another server than the named one (`server_by_add`). Only `--recover` takes the named one there.
- **The sign-in**, only with sessions of our own (config.md §3; else `--key` is an unknown option and none opens), **goes
  through the same connection.** `add` hands its `ControlPath` to `lunafold agent login` in the
  variable `LUNAFOLD_SSH_SOCKET`. That command then uses it, and opens a connection of its own where nothing answers
  there. A program from before does not know the variable and connects by itself. `sudo` remembers a password for one
  terminal only. So where it asked for one, the first sign-in opens in the call of the install (`--sign-in`, §6.1), and
  sudo asks once in all: on a server that came in with the code of this add, or that told the id of the hub's server.
  What comes after `sign_in=` goes to the terminal as it is.
- **The status** is 0 once the hub shows the server, also when a sign-in is left to do, which the last line then names;
  1 where the add stopped; 2 for wrong arguments; 130 after Ctrl-C.
- **The name** is `--name`, else the address's own name, else, for an IP address, the look's `hostname`.
- **The address** has the form of `ServerAddress` (schema files-api.json) and stands after `--`, so that ssh never reads
  it as an option. Another port, a key or a jump host comes from the owner's ssh configuration.
- **Which server is this one?** (D-620) Only an id says so, and never that the hub has one server alone. The first of
  these that applies:
  1. The server tells an id (`device`, in the look or at the end of an install, §6.1) that the hub has: it is that one.
  2. It tells none, as where sudo asks for a password, the container stands still or the server is empty, and this
     computer has recorded an id for this address that the hub still has: it is that one. A record without an id says
     nothing.
  3. It tells none and nothing is recorded, but it has a Lunafold whose settings name this hub (`hub_there`): that
     proves nothing, since the look itself names the hub to the server. It gets an install without a
     key, has to tell its id, and is looked at again.
  4. Anything else is a new server: it is empty, or the hub does not have the id that it tells. It waits for the list.

  A server of 1 or 2 that is empty, or whose key the hub refused or let expire, has lost its key (`key_lost`). But while
  the hub shows that server `ready`, it works at another address, and what answers here is a new machine: a new server as
  in 4, and the record forgets the old id for this address. The hub shows one as `ready` for `wsCloseGraceMs` after its
  connection ended, so the add looks at the hub again for that long. One that is `starting` it waits for, at most
  `setupOwnMachineOnlineMs`.

  Nothing else leads to a sign-in, to a key or to `key_lost`. From then on the add follows that one server by its id. An
  install that tells another id than the one that was expected writes nothing down, and the add looks again. Where sudo
  asks for a password no look can tell the id, so what that install told counts: a key that the hub refused, or an id
  that it does not have, makes it a new server. What the hub shows wins over `who`: a server that the hub does not have
  is not connected. A Lunafold that runs, is not known yet and says `connecting` or nothing has
  only just started: it is looked at up to `addReconnectMax` times more before anything is done to it.
- **After an install the server has to say so too:** `who` is `connected`, and `device` is an id that the hub has.
  install.sh tells both, also behind a password for sudo. Then the hub's `ready` is enough at once, and nothing waits
  for the runner that was replaced. When the server says something else, such as `refused` because somebody else's code
  ended this one, or nothing, the add looks again from the start, at most `addReconnectMax` times. The hub's `ready`
  alone never ends an add: while a server stays silent, the one that came in can be another computer's.
- **A server that was made new** and is added from another computer than before is a new server for the hub, which gives
  it the next free name (auth.md §3.1). When the hub has an offline server of the name that was wished, the add says so
  in one line: "Your hub has gpu-box already, and it is offline. This one is gpu-box 2."
- **When an add ends well** and had made a code, it says that to the hub too, as below: another computer may have been
  quicker with the same server, and then nobody uses this code any more. A `404` is right as well.
- **When an add stops** and it had made a code, it says so to the hub (`lunafold add --stopped <addId>`, auth.md §3.1), so
  the web app shows it at once, with Try again. It does not after Ctrl-C, `lost` and `not_online`: there the work goes on.
- **One SSH connection.** The first call opens it, with `ControlMaster=auto`, `ControlPersist` of `addShareIdleMs` and an
  absolute `ControlPath` below `~/.lunafold/ssh` (0700). It asks nothing (`BatchMode=yes`), so the screen can go on.
  Only after `Permission denied`, or where ssh ends without a word, as behind a jump host, it is made once more at a
  terminal, and ssh may ask there for a password or a passphrase. Each later call has `BatchMode=yes`. ssh adds 17
  characters to that path while it makes the socket: where it gets too long for the system, each call has a connection
  of its own, and none can ask.
- **What each call has:** `-a -k -x`, `ClearAllForwardings=yes`, `RemoteCommand=none`, `StrictHostKeyChecking=accept-new`,
  `ConnectTimeout` and `ServerAliveInterval` of `addConnectTimeoutMs`, `ServerAliveCountMax` of `addReconnectMax`,
  `LogLevel=ERROR`, and `EscapeChar=none`, without which a password for sudo that starts with `~` does not arrive. So the
  server gets no agent, key or port of this computer, a new server's key is saved without a question, and a changed one
  ends the add (`other_key`). Where the owner's own configuration says `StrictHostKeyChecking yes`, that counts: an
  unknown key ends the add (`no_ssh`). The connection is closed at every end.
- **Docker by hand.** The command that `docker_by_hand` shows installs Docker first and starts it a moment later, so after
  it a `docker_stopped` gets `dockerStartWaitS` before the agreement asks.
- **Lost in the middle.** `add` tries `addReconnectMax` times to reach the server again, `addLookAgainMs` apart. Reached
  again, it sends the same install, which tells the lines of the one that is at work (§6.1). Else it ends with `lost`. An
  install that ends without an `outcome=` counts as lost too. One call of an install lasts at most `aptWaitS`, then the
  next one follows it, and a call that ran into its limit counts for two tries. `step=look` is no work that goes on there.
- **A password for sudo.** A plain call puts install.sh and the `KEY=VALUE` lines into `<dir>` (`install.sh` and
  `install.env`, 0600). Then this runs with `ssh -tt` on the owner's terminal, through `sh -c`: `{ rm -f
  <dir>/install.env; sh <dir>/install.sh --image <reference> --env-stdin --report …; } < <dir>/install.env`. So the file
  with the code is gone before anything is asked. From `step=password` to the next `step=` everything goes to the
  terminal as it comes, without escape codes. When this connection is lost, or at Ctrl-C, which goes to the server there,
  the work ends with it, and the add with `half_way`.
- **A stream that was cut off runs nothing:** install.sh only defines itself then (`LUNAFOLD_INSTALL_DEFER`, §6), and the
  one line that starts it comes last, in `{ …; }`.
- What a server says reaches the screen only through §6.2 and as `{reason}`, which the add too cuts to the characters of
  §6.2, with `--verbose` also as the `> ` lines of §6.1 without control characters. It never becomes part of a command. An
  answer to the look has `addLookTimeoutMs` to come, and `add` keeps at most `addReplyMaxBytes` of it.

The npm package holds no token, so it asks the program that `init` installed. `lunafold add --hub` prints an
`AddHubAnswer`: in `servers` each server of the hub, in the order of `machines` (files-api.md §14.1), with its own state
and why it has no Stop (`noPlan`, power.md §4). `server` in it is the one that `machine` is, and setup does not read it.
`lunafold add --code --name <name> --address <address>` prints the hub's `EnrollmentCodeResponse` (files-api.md §12).
Each is one JSON object on stdout, with status 0.
`lunafold add --stopped <addId>` prints `{}`. When they cannot, it is an `AddFailure` and status 1: what is not JSON,
such as the page of a hotel's network or Cloudflare's own, is no answer of the hub (`no_hub`); a `401` is `not_set_up`,
since the owner removed this computer; and a `403` is `hub_too_old`. With wrong arguments, or with a terminal as stdout,
one line on stderr says so, stdout stays empty and the status is 2: so no code ever stands on a screen, and none goes
into a log. The help lists none of them.

An add ends with one of these where no outcome of §6.3 says more. `{name}` is the server's name, `{address}` what the
owner typed, `{typed}` the host in it, `{user}` and `{host}` what `ssh -G` names for them (`[host]:port` for another port
than 22), and `{server}` the server that the hub has, `{quoted}` the same in a command (jobs.md §14.8). `{env}`, `{maker}` and `{prefix}` are the variable, the maker and the first letters of the agent's API
key (contracts/ts/src/agent-profiles.ts):

| Stop | When | Line | Command |
|---|---|---|---|
| `not_set_up` | no installed program, or it answers `not_set_up` | This computer is not connected to a hub yet. Run this first: | `npx lunafold init` |
| `old_program` | the installed program does not know `add --hub`, or its answer has no `folder` | Lunafold on this computer is an older version. Run this, then add the server again: | `npx lunafold init` |
| `hub_too_old` | `hub_too_old`: the hub's status has no `connects` or no `folder`, or none with `server` while it has no server and its provider is `own` or `none` | Your hub is an older version. Run this, then add the server again: | `npx lunafold init` |
| `hub_away` | `no_hub`: the hub does not answer this computer | This computer cannot reach your hub. Check its internet, then add the server again. | |
| `hub_refused` | the hub's own code, such as `invalid_state` where it has `machinesMax` servers: {reason} is its message | Your hub did not take this server: {reason}. | |
| `key_lost` | the hub has this server, and the look finds no volume or no Docker here, or no `machine.env` where Docker tells it nothing; or its `who` is `refused` or `expired`, also after an install; and the hub does not show it `ready` | Your hub knows {server}, but this server lost its key. Remove it with `lunafold remove {quoted}`, then add it again. | |
| `no_name` | ssh finds no address for the name | There is no server named {typed}. Check the name, then add the server again. | |
| `no_reply` | ssh waits in vain or finds no way there | {typed} does not answer. Check that it is on and lets SSH in, then add it again. | |
| `ssh_closed` | ssh's `Connection refused` | {typed} is on, but SSH does not run there. When this works, add the server again: | `ssh {address}` |
| `not_let_in` | ssh's `Permission denied` | {typed} does not let {user} in. When this works, add the server again: | `ssh {address}` |
| `no_ssh` | ssh ends with 255 for another reason before the look, or before the install began a step | This computer cannot connect to {address}. When this works, add the server again: | `ssh {address}` |
| `other_key` | the server's key is not the one that this computer knows | {address} shows another key than last time. If you made this server new, run this, then add it again: | `ssh-keygen -R '{host}'` |
| `no_answer` | no answer to the look (§6.2), or an install that ends without a step | {address} answers, but not as a server does. This must print Linux: | `ssh {address} uname` |
| `lost` | the connection does not come back | The connection to {name} was lost. The setup goes on there. Add the server again to see how it ended. | |
| `no_room` | the folder is larger than `machineSpaceMaxPercent` of the free room (whole-folder.md §3) | {name} has too little room: your projects are {size}, and it has {free} free, of which Lunafold fills at most {most} %. Free some space or take a bigger disk, then add it again. | |
| `not_online` | the hub does not show the server within `setupOwnMachineOnlineMs` | {name} is set up, but your hub does not show it yet. This shows why: | `ssh -t {address} 'sudo docker logs --tail 20 {container}'` |
| `not_agreed` | the owner did not agree | Nothing changed on {name}. | |
| `needs_yes` | nobody can answer, and there is no `--yes` | This needs your yes, and there is no terminal to say it on. Add --yes to the command. | |
| `setup_running` | another setup holds setup's lock on this computer | Another setup is at work in another window. Let it finish, then add the server again. | |
| `no_password` | `root` is `password`, Docker does not answer this user, and there is no terminal | sudo on {name} asks for a password, and there is no terminal to type it on. Run this in a terminal, or add the server with root. | |
| `half_way` | an install on the owner's terminal ended without an `outcome=`, or a server was `addReconnectMax` times not as the look had said | The setup on {name} stopped half way. Add the server again to go on from there. | |
| `waited_long` | `enrollmentCodeTtlMs` went by while this computer was awake: for Docker by hand, for another add, or for this install | This add waited an hour for {name} and ends here. Add the server again to go on from there. | |
| `no_key` | `--key`, no key in the environment and no terminal | There is no key in {env}, and no terminal to paste one on. Set {env}, then add the server again. | |
| `bad_key` | `--key`, and the environment has something else than an API key | {env} is not an API key from {maker}, which starts with {prefix}. Lunafold takes no token of a sign-in. | |
| `failed_here` | something on this computer failed, such as a file that cannot be read | This computer could not go on: {reason}. Repair that, then add the server again. | |

After Ctrl-C the last line says what is so on the server then:

| Ctrl-C came | Line |
|---|---|
| before the install | Stopped. Nothing changed on {name}. The same command starts again. |
| during it | Stopped here. What has begun on {name} goes on there. The same command shows how it ended. |
| after it | Stopped. Lunafold runs on {name} and connects to your hub by itself. The same command goes on from there. |
| once the hub shows the server | Stopped. {name} is connected to your hub. The same command does the rest. |

### 6.8 The agreement

While `gpu_driver` sleeps (launch.md) there is no agreement, since nothing of the server itself changes.

One sentence of at most `agreementWordsMax` words stands before the first change of the server itself, and only there:
Docker is installed, a Docker that stands still is started, or NVIDIA's driver is installed (`gpu_driver`), which comes
under NVIDIA's license and can need one restart. The line of the web app names all three, since nobody has looked at
that server yet. For Lunafold's own folder, container and volumes nobody is asked. `agreement` (contracts/ts/src/server-add.ts) makes it for setup and for the web app from the
parts that apply: "Lunafold sets up Docker on build-box. Your provider bills this server." The bill is left out for an
address in a private network, taken from the host that `ssh -G` names for an alias. `?` shows every change, a line each.
At a terminal Enter agrees; `--yes` agrees without one.

**What the server gets** is a question of its own, which the program asks after the install (trust.md §13.6, §17). So an add that
installs Docker asks twice: about the server, then about the folder.

### 6.9 Pieces that run on the host

Some things can only be done on the host itself: power it off (power.md §6), give the container the graphics card, give
the agents admin rights. Each of these is a **piece**: one POSIX sh script `NN-<name>.sh` in the image, in
`/opt/lunafold/host/` (in the repository `deploy/host/`). install.sh knows none of them. It holds one hook (`lf_root`
and `lf_pieces`), which takes the folder out of the image that it just pulled and runs it. So a new piece needs a new
image and no other installer, and the pieces are always as old as the image they came with.

**Where they lie.** `/var/lib/lunafold/<name>/pieces`, root 0700, with `<name>` the container's. At each install and
update root copies the folder out of the image (a container that is created and never started, `docker cp`) into a new
folder and renames it into place. Only regular files with a name of `[A-Za-z0-9._-]` are taken, never a link, at most
`hostPiecesMax` of them. Only `NN-<name>.sh`, two digits first, is run, in the order of the names; the others are data
for them. A command of Docker for this ends after `hostPieceDockerTimeoutS`. An image without the folder runs no piece
and keeps no line; root's `again` (below) goes, and the older pieces stay for `remove`.

**How they run.** As root, one after the other, with nothing on standard input, a fresh `PATH` of the system's own
folders, and no secret in the environment or in an argument:

```text
sh FILE before --name N --image REF [options]    before the settings and the container are written
sh FILE after  --name N --image REF [options]    once the container runs
sh FILE remove --name N                          at an uninstall, in the opposite order
```

The names give the order, and each number is given once (D-989):

| Piece | What it is for |
|---|---|
| `10-power.sh` | stop and start (power.md §6.4) |
| `20-gpu.sh` | the graphics card (§7.9) |
| `30-admin.sh` | admin rights |
| `40-codex.sh` | what Codex's own sandbox needs of the host |

A piece that does nothing prints nothing and ends with 0.

- **A piece never ends an install.** One that fails, runs longer than `hostPieceTimeoutS`, or writes more than
  `hostPieceOutputMaxBytes` is ended, its lines of this run are left out, one line on standard error names it, and the
  install goes on. Each piece must stand being run again after it was cut off at any place. What ran longer is ended
  with everything that it started, also when it ignores the first word: it would run on as root.
- **Root** is the user who runs install.sh, or `sudo` in the way that install.sh found for Docker (`-n`, or at a
  terminal). A user who may use Docker by himself gets one silent try with `sudo -n`. install.sh never asks for a
  password for the pieces alone. Without root no piece runs, one line says what the server goes without, and
  everything else is as before. The same when root's Docker is another one than install.sh uses (`docker info`, the
  `ID`), as with a user's own, rootless Docker.
- Whoever may run install.sh already has root on this host through Docker (the first line of §6). The pieces give nobody
  more than that, and an image is pinned by its digest, so they are the release's own.

**What a piece says.** Standard output holds one line for each thing that install.sh should do. Only these forms count,
each exactly, with single spaces. Any other line is left out, and one line on standard error says how many were:

| Line | What install.sh does |
|---|---|
| `env KEY=VALUE` | writes it into `machine.env`; only the keys of the next table |
| `volume /var/lib/lunafold/<name>/control:/run/lunafold-host` | mounts it, with the container's own name; no other path |
| `device nvidia.com/gpu=all`, `device /dev/kfd`, `device /dev/dri` | gives it to the container |
| `runtime nvidia` | runs the container with it |
| `cap SYS_ADMIN` | adds this capability; no other |
| `security seccomp=unconfined`, `security apparmor=unconfined`, `security label=disable`, `security seccomp=/etc/lunafold/seccomp-<name>.json` | adds this security option |
| `shm-size BYTES` | gives the container that much `/dev/shm`; 1 to 15 digits, no 0 in front |
| `say TEXT` | prints TEXT to the owner, printable ASCII, at most 200 characters; also in `after` and `remove` |
| `again` | in `after` only: runs all `before` once more and makes the container again when a line changed; once per install |

All others count in `before` alone. A key has one value, the first one that a piece says. So has each kind of `security`
(`seccomp`, `apparmor`, `label`): what a later piece says of the same kind is left out without a word (D-990).

| Key | Value | Piece |
|---|---|---|
| `LUNAFOLD_HOST_FACTS` | `[A-Za-z0-9_-]{1,8192}` | power |
| `LUNAFOLD_HOST_POWEROFF` | `no`, `yes`, `wakes:<card>` with the card's pattern (power.md §4.1) | power |
| `LUNAFOLD_HOST_RESTART` | `yes` | power |
| `LUNAFOLD_GPU` | `nvidia`, `amd`: whose card the container was given; what it can use, only its device files say | graphics card |
| `NVIDIA_VISIBLE_DEVICES` | `all`, `void` | graphics card |
| `NVIDIA_DRIVER_CAPABILITIES` | `all`, or words of `[a-z]` with commas between them | graphics card |
| `LUNAFOLD_ADMIN` | `yes`, `no` | admin rights |

**Options.** install.sh takes them and hands them to every piece as they are; a piece leaves out what it does not know:
`--at-home` (power.md §1.3), `--gpu` and `--no-gpu`, `--admin` and `--no-admin`. The last one said counts for the next
updates too: root keeps them in `/var/lib/lunafold/<name>/options`, where only root can write, so that no file of the
user's can say `--admin`.

**What is kept.** `<dir>/host.lines`, 0600, beside `machine.env`: every accepted line of the last run, and no option.
With root the pieces' new lines replace it. An update without root reads it back and checks each line by the same
rules, so a server keeps what it had. Facts that did not change keep their first `at` (power.md §1.4), so an install
that changes nothing leaves the container as it is. The lines are for the container only, and never run as a command.

**A container that does not start with them.** When Docker refuses the start with a `device`, `runtime`, `cap` or
`security` line, install.sh makes the container once more without these four, and one line says so. A server without its
graphics card is better than none.

**Making the container again without install.sh.** A piece may have to do so later, as after a new driver at a boot.
Root then runs its own `/var/lib/lunafold/<name>/again` (root 0700), which the hook writes with the image, the lines and
the way of starting. The environment and the labels come from the container that it replaces, by way of two files of
root's own that are gone at its end. No file that somebody else than root can write has a say in it, `machine.env`
included: a changed value there counts from the next install on. The graphics card's unit (§7.9) puts the words of the
card's mode into this script, or takes them out, before it runs it: right before the image, which is the last word. It
also writes the container's own image there, which can be newer after an update without root, and has the two files
synced to the disk before the container goes. The script always uses `docker run`, and compose and the next install.sh
take that container over. It makes nothing when the container is another install's or was taken away.

## 7. A server's GPU (`deploy/gpu.sh`, `deploy/gpu-check.py`)

`deploy/gpu.sh` finds the GPU of an own machine's server (§6), sets up what is missing and proves the GPU with a small
run in a container (D-530 to D-534). The piece `20-gpu.sh` runs it at each install and update, and a unit of root's
finishes what it began (§7.9 to §7.12, D-970 to D-979). gpu.sh is POSIX sh in one file and also runs as a stream (`sh -s
-- look < deploy/gpu.sh`); `deploy/gpu-check.py` is the small run. Their numbers are the `gpu…` names of config.md §9,
each set once, on a line of its own, under the same name. Tests only: `LUNAFOLD_TEST_ROOT` names a folder that stands in
for `/` wherever gpu.sh reads or writes a file.

### 7.1 Commands and output

- `gpu.sh look [--server NAME] [--container NAME] [--login ID]`: as any user, without Docker, an image or the network.
  It changes nothing and says what `setup` would do.
- `gpu.sh setup --image REF [--check FILE] [--server NAME] [--container NAME] [--login ID]`: as root (else `needs_root`,
  where there is a GPU). It works step by step from what the server shows, so it can always run again: after a restart
  or a failure it goes on, and where the GPU is ready it changes nothing. One run at a time: a second one waits for the
  first, for at most `gpuAptLockWaitS`, then looks for itself.
- `--image` is the machine image (§1), on the server already. `--check` is gpu-check.py (default: next to gpu.sh).
  `--server` is the name in the lines (default: the host name). `--container` is Lunafold's own container (default
  `lunafold-machine`), which does not count as other work; with an empty value it does, for a caller whose sessions run
  in it. `--login` is a session of logind that does not count as a login either: the one that an install came through
  (§7.10). Names have letters, digits, `.`, `_` and `-`, an image reference also `:`, `/` and `@`; other characters are
  wrong arguments.
- It asks nothing. Whoever runs `setup` has shown the owner before that NVIDIA's driver comes under NVIDIA's license, as
  the line of `look` says.
- Exit status 0 for every outcome, 2 for wrong arguments: a GPU never stops an install. On stderr: one line before each
  step that takes longer than a moment. On stdout, at the end: every key of this table, in this order, as `key=value`,
  empty where it has no value.

| Key | Value |
|---|---|
| `gpu_state`, `gpu_reason` | the outcome (§7.2) |
| `gpu_maker` | `nvidia` \| `amd` |
| `gpu_card`, `gpu_count`, `gpu_memory_mb` | the first GPU's name (`NVIDIA L4`), how many there are, the first one's memory in MiB |
| `gpu_driver`, `gpu_cuda` | the NVIDIA driver's version, and the newest major version of CUDA it runs (`13`) |
| `gpu_needs` | with `found`: what `setup` will add, of `driver` and `toolkit`; empty when nothing |
| `gpu_mode` | with `ready`: how a container gets the GPU (§7.5) |
| `gpu_kernel` | the Linux kernel that starts next, where it is not the running one; with `next_kernel_incomplete` always, and in a container never |
| `gpu_restart`, `gpu_seen` | with `found` and `restart`: who may restart the server, `now` (Lunafold itself) or `owner`, and what speaks against `now` (§7.3); without root always `owner` and `not known without root` |
| `gpu_detail` | what a tool said, or what is missing |
| `gpu_line` | the one line for the owner (§7.2) |

What the server or a tool gave (names, versions, error lines) is cut to letters, digits, spaces and `._()/+:-`, and to
`gpuTextMaxChars`, so it cannot start a line or carry a command.

### 7.2 Outcomes

Each outcome has one line, word for word as below. `{name}` is `--server`; `{card}` is `gpu_card`, as `2 x NVIDIA L4`
when there are several; `{memory}` is `gpu_memory_mb` / 1024 rounded up, as `23 GB`, or `23 GB each`, and is left out
with its comma where the size is not known; `{driver}`, `{cuda}`, `{kernel}`, `{seen}` and `{detail}` are the keys. Text
in square brackets is there only where it applies. A reader takes a state or reason it does not know as `unavailable`.
`ready` has the reason `in_use` where its line ends with the sentence about other programs.

| State | Line |
|---|---|
| `none` | {name} has no NVIDIA or AMD GPU. |
| `found`, needs `driver` | Found on {name}: {card}. Lunafold installs NVIDIA's driver from Ubuntu[ and NVIDIA's Container Toolkit], with a newer Ubuntu kernel and one restart if the driver needs them. Using NVIDIA's driver means you accept NVIDIA's license for it. |
| `found`, needs `toolkit` | Found on {name}: {card}. Its driver works. Lunafold adds NVIDIA's Container Toolkit, so that containers can use it. |
| `found`, needs nothing | Found on {name}: {card}. Its driver works. Lunafold tries it in a container. |
| `ready` | The GPU on {name} is ready: {card}, {memory}[, driver {driver}, runs CUDA {cuda} and older].[ Other programs use it now.] |
| `restart`, `now` | NVIDIA's driver is installed on {name} and starts with a restart. {name} is new and nothing else runs there, so Lunafold can restart it now. |
| `restart`, `owner` | NVIDIA's driver is installed on {name} and starts at its next restart. Lunafold does not restart a server in use ({seen}). When it suits you, on {name}: sudo reboot |
| `unavailable` | the line of its reason: |

| Reason | Line |
|---|---|
| `needs_root` | Setting up the GPU on {name} needs root: run it as root or with sudo. |
| `in_container` | Found on {name}: {card}. {name} runs inside another system, and a GPU's driver belongs on that one. |
| `system_unsupported` | Found on {name}: {card}, without a driver. Lunafold installs NVIDIA's driver on Ubuntu 22.04, 24.04 and 26.04 with one of Ubuntu's kernels. Elsewhere follow NVIDIA's guide: https://docs.nvidia.com/datacenter/tesla/driver-installation-guide/ |
| `passed_through` | Found on {name}: {card}, set aside for a virtual machine. Lunafold leaves it alone. |
| `shared_gpu` | Found on {name}: {card}, shared with others. A shared GPU needs the driver of your provider (NVIDIA GRID or vGPU), which Lunafold does not install. |
| `needs_fabric_manager` | Found on {name}: {card}, without a driver. So many GPUs, or GPUs linked by a switch, can also need NVIDIA's Fabric Manager, which Lunafold does not set up: start {name} from your provider's image for GPUs, which has both. |
| `card_unsupported` | Found on {name}: {card}. The drivers that Lunafold installs do not support it. |
| `has_desktop` | Found on {name}: {card}, without NVIDIA's driver. {name} has a desktop, which a new driver would change, so Lunafold leaves it alone. On {name}: sudo ubuntu-drivers install |
| `low_disk` | Found on {name}: {card}, without a driver. There is too little free disk space to install it: {detail}. |
| `packages_conflict` | Ubuntu cannot install what the GPU on {name} needs without changing something that Lunafold leaves alone: {detail}. |
| `no_network` | {name} could not download what its GPU needs: {detail}. |
| `install_failed` | Installing what the GPU on {name} needs stopped: {detail}. |
| `driver_broken` | {name} has an NVIDIA driver that does not answer, and Lunafold never changes a driver that is there: {detail}. |
| `driver_failed` | NVIDIA's driver is installed on {name} and does not start: {detail}. |
| `next_kernel_incomplete` | Do not restart {name} yet: Linux {kernel}, which starts next, lacks {detail}. Until that is repaired, the GPU waits. |
| `toolkit_unsupported` | Found on {name}: {card}. Its driver works, but containers need NVIDIA's Container Toolkit too, which Lunafold installs on Ubuntu 22.04, 24.04 and 26.04. Elsewhere follow NVIDIA's guide: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html |
| `docker_missing` | Docker on {name} does not answer, so no container can use the GPU: {detail}. |
| `docker_unsupported` | Docker on {name} cannot use the GPU as it is, and Lunafold does not change this kind of Docker: {detail}. |
| `docker_failed` | Docker on {name} did not take the GPU's settings, so its old ones are back: {detail}. |
| `check_failed` | A small run in a container on {name} could not use the GPU: {detail}. |
| `amd_driver_missing` | Found on {name}: {card}. Linux's driver for it, amdgpu, does not run: {detail}. |
| `amd_no_compute` | Found on {name}: {card}. Linux drives it for pictures only, so programs cannot compute on it. |

While `gpu_driver` sleeps (launch.md) nothing is installed for a card and Docker's settings stay as they are. `found`, needs
`toolkit`, has the line of `found`, needs nothing. Two more lines are others then, and each ends the setup:

| While it sleeps | Line |
|---|---|
| no driver that works: `unavailable`, `system_unsupported` | Found on {name}: {card}, without a driver that works. Lunafold uses a card once its driver works, and this version installs none. |
| containers cannot use it: `unavailable`, `toolkit_unsupported` | Found on {name}: {card}. Its driver works, but containers cannot use it yet, and this version changes nothing for that. NVIDIA's guide does: https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html |

### 7.3 What it looks at

- **The GPU.** A PCI function under `/sys/bus/pci/devices` of vendor `0x10de` (NVIDIA) and class `0x03…`, or of vendor
  `0x1002` (AMD) and class `0x03…` or `0x1200…`; where none shows, a GPU that `nvidia-smi` lists. With both makers,
  NVIDIA's counts. AMD's do not where no program computes on them: the small graphics inside a Ryzen 7000 or 9000
  (`0x164e`, `0x13c0`), and a card that the old driver `radeon` holds. The name comes from `nvidia-smi`, else from
  `lspci` where it is there, else it is `NVIDIA GPU` or `AMD GPU`.
- **NVIDIA's driver** *works* when `nvidia-smi` lists a GPU within `gpuQueryTimeoutS`. On a card that is dead no signal
  ends that program, and it keeps its output open: gpu.sh goes on all the same. The driver *waits for a restart* when `nvidia-smi` says "version
  mismatch" and the next kernel has another version of the module (`modinfo`) than the one that runs
  (`/sys/module/nvidia/version`); where both are the same, a restart changes nothing. It *is there* when one of these
  shows: a package of it, installed or half installed (`nvidia-driver`, `nvidia-headless`, `nvidia-utils`,
  `nvidia-kernel`, `nvidia-dkms`, `nvidia-open`, `libnvidia-compute`, `linux-modules-nvidia`, `linux-objects-nvidia`,
  `cuda-drivers`, whatever follows the name); a file `nvidia.ko*` under `/lib/modules`; `/proc/driver/nvidia/version`;
  `nvidia-smi`, `nvidia-installer` or `nvidia-uninstall` on `PATH`. The Container Toolkit and `nvidia-cuda-…` are no
  driver. It is *Lunafold's* when an earlier `setup` noted its packages (§7.8). Else it is *missing*.
- **New and unused**, which makes `gpu_restart` `now`. New: up for at most `gpuNewServerMaxS`, and the journal, kept on
  disk, knows one start. Unused: no running container but Lunafold's; no login but the one this run came through (of
  logind's sessions of a user, one that closed and left a program running counts too); no program listening on a TCP
  port but sshd, systemd's own, containerd and Docker; no process left of the server's startup script (in the control
  groups of `cloud-final.service`, `cloud-init-main.service` and `google-startup-scripts.service`). Anything else makes
  it `owner`, a look that fails included, and `gpu_seen` names it, each thing once with commas between: `up 12 days`,
  `restarted before`, `container postgres`, `login ubuntu`, `nginx on port 80`, `startup script`, `not known: logins`.
  On another system than the three of §7.4 it is always `owner`, `not known: what starts next`. It holds for the moment
  of the look: whoever restarts the server looks again right before (§7.10).

### 7.4 NVIDIA's driver

It is installed only where it is missing and none of these holds; the first that does is the reason, and `look` finds
each that needs no fresh package lists:

| Reason | When |
|---|---|
| `in_container` | `systemd-detect-virt --container` names one, or the kernel is WSL2's |
| `system_unsupported` | another system than Ubuntu 22.04, 24.04 and 26.04 on amd64 and arm64, or a kernel that none of Ubuntu's kernel packages brought (step 3) |
| `passed_through` | a driver for virtual machines holds a GPU (`vfio…`, `pci-stub`, `pciback`), or settings name one for a machine that is off now: its address in `/etc/libvirt/qemu/*.xml`, or `vfio` with an id of NVIDIA's in `/etc/modprobe.d` or on the kernel's command line |
| `shared_gpu` | a GPU is a part of one: NVIDIA marks it with `VF` in a vendor's capability (`09`) of its PCI configuration, which only root can read |
| `needs_fabric_manager` | an NVIDIA function of class `0x0680…` that no other driver holds (a switch between GPUs), or `gpuFabricMinCount` GPUs |
| `card_unsupported` | a GPU with a device id below `gpuPciIdMin`, or one that no branch lists |
| `has_desktop` | `/etc/X11/default-display-manager` or `/etc/systemd/system/display-manager.service` is there |
| `low_disk` | less than `gpuDiskMinMb` free on `/`, or than `gpuBootDiskMinMb` on `/boot` |

1. **Lists:** `apt-get update`. A source of the owner's that fails does not stop it; the plan of step 5 decides. A
   driver that another job of the server brings during a wait counts as one that is there: setup looks again after this
   step, and apt itself, by a hook, once it has dpkg's lock.
2. **Branch:** the first of `gpuDriverBranches` whose package `nvidia-driver-<branch>-server-open` lists every NVIDIA
   GPU of the server in its `Modaliases`. The T4G (`10de:1eb4`), which that list forgets, counts as the T4
   (`10de:1eb8`), the same chip. Where apt knows no such package at all: `no_network` when the lists did not come, else
   `packages_conflict`.
3. **Flavour:** the installed package `linux-image-<flavour>` that depends on the newest installed kernel of the running
   one's kind (what follows the last `-` of `uname -r`). `virtual…` takes the modules of `generic…`.
4. **Set:** `nvidia-headless-no-dkms-<branch>-server-open`, `nvidia-utils-<branch>-server` and
   `linux-modules-nvidia-<branch>-server-open-<flavour>`, which follows the kernel. That one comes in the version for
   the newest kernel that is installed, so that no other kernel comes, and in its newest version where the archive has
   none for that kernel or only one for an older driver. Where apt can plan it too, the running kernel's own
   `linux-modules-nvidia-<branch>-server-open-$(uname -r)` joins: then the driver starts without a restart.
5. **Plan:** `apt-get -s -y install --no-install-recommends <set>` changes nothing and shows every package. When a newer
   kernel comes, the installed ones of `linux-<flavour>`, `linux-image-<flavour>` and `linux-headers-<flavour>` join the
   set and apt plans again, so that a kernel comes as in any update of the system, never alone. `packages_conflict`, and
   nothing is installed, when apt refuses the plan (as for a held or an unknown package), when it would remove a
   package, when a package of it does not come from Ubuntu or is an unsigned kernel, when it brings an older kernel than
   the installed one, or when a package of somebody else's is only half installed, which apt would finish too. One
   removal is allowed: Lunafold's own module package for a kernel that is neither running nor next.
6. **A newer kernel** is downloaded first and installed only when its packages have every module that the server needs
   now, else `packages_conflict`. Needed is a loaded module that a program or a device uses, or that was built outside
   Linux, and each module that dkms built for the running kernel. Not needed are helpers of other modules, those that
   the running kernel keeps under `arch`, `crypto` or `lib`, the drivers of the server's own screen and floppy disk,
   `nouveau`, `nova_core`, `nft_counter` (newer kernels have it inside `nf_tables`) and live patches.
7. **Install:** the same command without `-s`, one transaction: `no_network` when a download fails, else
   `install_failed`, or `next_kernel_incomplete` where the newer kernel came by half (step 9). The next `setup` finishes
   one that was cut off, with the same packages. Before that it installs a package again that dpkg does not finish by
   itself (`reinstreq` and `unpacked`), because every other package job of the server fails until then. `apt-mark auto`
   gives the running kernel's own module package the mark that it has when Ubuntu brings it, so that it goes when its
   kernel goes.
8. **Start:** with a module for the running kernel, `nouveau` and `nova_core` are unloaded, `nvidia` and `nvidia_uvm`
   loaded, and `nvidia-smi` lists the GPU: no restart. modprobe reads no settings for the unloading (`-C /dev/null`):
   Ubuntu's driver package names both modules `off` there, and then `modprobe -r` ends with 0 and unloads nothing. Where
   the driver does not run: `driver_failed`, except after `nouveau` had the card, which can need the reset that only a
   restart gives. "Key was rejected" is `driver_failed` always.
9. **Else a restart:** without such a module, when they do not let go, or for that reset. The toolkit's packages come
   first (§7.5, step 2). Then the kernel that starts next must have its `vmlinuz` and `initrd.img` in `/boot`, the
   module `nvidia`, and every module that the server needs now (step 6); else `next_kernel_incomplete`. Then `restart`.
   So it is for a driver that is not Lunafold's too, when that one waits for a restart.

- Every apt call has `DEBIAN_FRONTEND=noninteractive`, `NEEDRESTART_SUSPEND=1`, `--force-confdef`, `--force-confold` and
  `DPkg::Lock::Timeout` at `gpuAptLockWaitS`. That wait covers dpkg's lock only: while another job holds the one of
  apt's lists or downloads, or dpkg's when gpu.sh calls dpkg itself, the job is tried again each second, for as long.
  Nothing ends a package job half way: no time limit, no lost connection. An apt that still waits for the lock when
  gpu.sh has ended begins nothing any more.
- One restart per install: when the server has started again since and Lunafold's driver still does not run, the outcome
  is `driver_failed`.
- Ubuntu writes `/var/run/reboot-required` for a driver's module as it does for a new kernel, and some servers then
  restart by themselves at night. One that came during this run goes again when it names only the kernel that runs (and
  `linux-base`, which stands there for any kernel), and with `next_kernel_incomplete`. It stays with `restart`, for a
  new kernel that is whole, and for any other package.
- An update of Ubuntu's can bring a kernel without Lunafold's driver (D-531). Once the server runs one, and the kernel
  that starts next has none either, `look` says `found` and `setup` installs the driver again, from step 1 on.
- A driver that is there and is not Lunafold's is used when it works, gives `restart` when it waits for one, and else
  gives `driver_broken`: nothing is installed over it, removed, loaded or changed.
- Secure Boot needs no look: Canonical signs these modules, and gpu.sh never installs others.

### 7.5 The toolkit and Docker

| `gpu_mode` | `docker run` | Compose, in the service |
|---|---|---|
| `nvidia-cdi` | `--device nvidia.com/gpu=all` | `devices: ["nvidia.com/gpu=all"]` |
| `nvidia-runtime` | `--runtime nvidia -e NVIDIA_VISIBLE_DEVICES=all -e NVIDIA_DRIVER_CAPABILITIES=compute,utility,video,graphics` | `runtime: nvidia` and the two variables under `environment:` |
| `amd-devices` | `--device /dev/kfd --device /dev/dri` | `devices: ["/dev/kfd", "/dev/dri"]` |

Lunafold's own container also gets `--shm-size` with `gpuSharedMemoryPercent` of the server's memory (D-978): programs
that load training data in several processes, or train on several cards, share it, and stop with an error at Docker's own
64 MB. It is a limit, not memory that is taken.

With an NVIDIA driver that works:

1. **No change first:** each NVIDIA mode that Docker lists (the device `nvidia.com/gpu=all`, then the runtime `nvidia`)
   gets the small run (§7.6). The first that passes is the mode, and nothing was changed. A run that started and found
   the GPU unusable is `check_failed`; one that Docker could not start leads to the next step.
   While `gpu_driver` sleeps (launch.md) this is all: where `nvidia-ctk` is there it waits up to `gpuDockerWaitS` for Docker
   to list the device, and else the card is `toolkit_unsupported` with the line of §7.2.
2. **Toolkit,** when `nvidia-ctk` is missing (`toolkit_unsupported` on another system than the three of §7.4): NVIDIA's
   repository in `/etc/apt/sources.list.d/nvidia-container-toolkit.list` with its key in
   `/usr/share/keyrings/nvidia-container-toolkit-keyring.gpg`, the file names of NVIDIA's own guide, unless an apt
   source names that repository already; then `nvidia-container-toolkit`, `nvidia-container-toolkit-base`,
   `libnvidia-container-tools` and `libnvidia-container1`, each at `gpuToolkitVersion`. The key is part of gpu.sh. A
   list or a key of that name that is there is the owner's: it is used and never written or removed. When the packages
   do not come, the files that this run added go again. A toolkit that is there stays as it is; one whose install an
   earlier `setup` did not finish is finished first. `packages_conflict` where a package of somebody else's is half
   installed.
3. **Device file:** `systemctl restart nvidia-cdi-refresh.service` writes `/var/run/cdi/nvidia.yaml`, and Docker (28.2
   and newer) lists the device by itself: no change to its settings, no reload, no restart.
4. **An older Docker,** or one with CDI off: a copy of `/etc/docker/daemon.json` is kept, and another copy gets the
   runtime by `nvidia-ctk runtime configure --runtime=docker`. `dockerd --validate`, with the options of the Docker that
   runs, checks that copy, and only then it takes the file's place. `systemctl reload docker` makes it known while every
   container keeps running. Settings that Docker refuses, or does not know within `gpuDockerWaitS`, go again
   (`docker_failed`). Docker is never restarted.

After step 3 or 4 the small run decides: `ready`, or `check_failed`. Docker from snap, rootless Docker, Docker Desktop
and Podman get step 1 only, then `docker_unsupported`; a Docker that does not answer is `docker_missing`.

### 7.6 The small run

- gpu.sh runs `docker run --rm -i --pull never --network none --name lunafold-gpu-check <the mode's options>
  --entrypoint /usr/bin/python3 <image> -I - <maker> [light] < gpu-check.py`, for at most `gpuCheckTimeoutS`, and
  removes a container that is still there after it. gpu-check.py uses Python's standard library only.
- It starts as root, opens the GPU's device files in the container's own `/dev` to everyone (`/dev/nvidia*`, `/dev/kfd`,
  `/dev/dri/renderD*`; the server's own files stay as they are), then becomes the agents' user (1000:1000, no
  supplementary groups, §1.2) before it touches the GPU. A container that gets a mode needs the same opening before an
  agent starts in it.
- NVIDIA: through `libcuda.so.1`, which is part of the driver, it counts the GPUs and has each fill `gpuCheckBytes` of
  its memory with two patterns, copies them back and compares. No download, no CUDA toolkit. Where a program computes on
  a GPU already (`nvidia-smi --query-compute-apps`), `light` leaves the filling out. A GPU with no free memory, or that
  one program holds for itself, passes as `busy`.
- AMD: it opens `/dev/kfd` and each render node and asks the driver for its version. The card computes nothing here,
  since AMD's compute library is not in the image.
- It prints `check=ok|busy|failed`, `card`, `count`, `memory_mb`, `cuda` and `detail` as `key=value` lines, always all
  six in this order, cleaned as in §7.1. It exits 0 for `ok` and `busy`, 1 for `failed`, 2 for wrong arguments. `busy`
  is `ready` with "Other programs use it now."
- The unit of §7.9 has the same program look from inside Lunafold's own container too, always with `light`: the card
  that a new container gets says nothing of one that runs already.

### 7.7 AMD

The driver, `amdgpu`, is part of Linux; gpu.sh installs nothing for AMD. `in_container` when `systemd-detect-virt` names
one and it has no `/dev/kfd`. `amd_driver_missing` when another driver or none holds the card, with what is missing in
`gpu_detail` (the module, its loading, or the card's firmware). `amd_no_compute` when `/dev/kfd` is missing or every
`gpu_id` under `/sys/class/kfd/kfd/topology/nodes` is 0. Else the small run in mode `amd-devices`: a container needs the
two device files and no package. On Ubuntu they belong to the group `render` with mode 0660, which is why §7.6 opens
them.

### 7.8 What it leaves, and what it never does

- `/var/lib/lunafold/gpu/` (root 0755): `state` (the driver's packages, whether they are in, until the driver runs the
  start of the server, `/proc/sys/kernel/random/boot_id`, at which it asked for a restart or `nouveau` gave up the card,
  whether the toolkit's install is unfinished, and whether Docker still has to take new settings), `changes.txt` (each
  change with its date and the command that undoes it), `setup.log` (what the package tools said) and
  `daemon.json.before`. No secrets.
- Where `state` says that an install was cut off, `setup` runs `dpkg --configure -a` before anything else: until then
  apt refuses every package job on the server, the owner's too.
- It never restarts or stops the server or Docker: `restart` is a word to the caller. It never makes `nvidia` Docker's
  default runtime, never builds a kernel module, never enrolls a Secure Boot key, and installs no package from outside
  Ubuntu but the toolkit's four.

### 7.9 From the install to a ready card

The container starts first and without the card, so the server is in the hub after a minute, whatever the card does.
Then a unit of root's sets the card up and makes the container again with it. Nothing here ends or delays an install.

**The piece `20-gpu.sh`** (§6.9). Its files lie in `/var/lib/lunafold/<name>`, root 0700. Without a GPU, without
systemd, or for a container called `gpu`, whose folder is the one of §7.8, it does nothing.

- `before`: holds the unit back from the container until `after`, or for `hostPieceTimeoutS`. A unit that is just making
  the container again is waited for. Where an earlier setup ended with `ready` and `look` finds a GPU of the same maker
  that needs nothing, it prints the lines of that mode: `device`, `runtime` and `env NVIDIA_...` as in §7.5, and
  `env LUNAFOLD_GPU=<maker>`. So an update keeps the card from its first moment. It always prints the `volume` line of
  the control folder, which `10-power.sh` prints too. What `look` said is kept for `after`: a slow card is asked once.
- `after`: writes and enables the unit `lunafold-gpu-<name>.service`, asks it for a setup, starts it with `--no-block`
  and ends. It does not wait: a piece's lines are shown when it ends, and the install would stand still for minutes. It
  says the line of `look`, in parts of at most 200 characters that are cut between words, but nothing with `--no-gpu` or
  where the container has the card already. Where the driver needs a yes that nobody gave, it adds "Nothing is installed
  for it without your yes: --gpu says it."
- `remove`: the unit, its timer and its files go. The driver and the toolkit stay, and so does all of
  `/var/lib/lunafold/gpu`: undoing a change can need what lies there. One line names `changes.txt` (§7.8).

**Who agreed.** Only NVIDIA's driver needs a yes, since it comes under NVIDIA's license. The line of `look` says so.

| | Then |
|---|---|
| `--gpu` | the owner has read that line, or the agreement of an add (§6.8). Kept for the next updates |
| `--no-gpu` | no setup and no card for the container, also at every update, until somebody says `--gpu` |
| neither, at a terminal of the server (`/dev/tty` opens) | the piece says the line and goes on, as after `--gpu` |
| neither, and no terminal | nothing is installed where `gpu_needs` has `driver`: state `off`, reason `not_agreed` |

Where the driver works already, no yes is needed: the toolkit is added, or nothing.

While `gpu_driver` sleeps (launch.md) no yes is asked for or kept. `--gpu` of install.sh reaches the piece as `--any-gpu`, which only takes
back a kept `--no-gpu`.

**The unit** runs `gpu-unit.sh run --name <name>` out of the pieces, after `docker.service`, and is wanted by
`multi-user.target` and `docker.service`: it runs at each boot and at each start of Docker. It is `Type=simple`, since the
server's start would wait for a `oneshot`. A start that comes while it runs is dropped, so its `ExecStopPost=` starts it
once more when an install asked in its last moment. It asks Docker nothing while the owner has Docker stopped: that would
start it, and Docker's own start runs the unit again. A stop waits for a package job of the unit's own, never for one of
somebody else's, which can be waiting for this stop, and never longer than `hostPieceTimeoutS`: a server whose card is
dead has to go down too. In this order:

1. **The server first.** While Docker can start no container at all, the unit tries it again every `gpuQuietEveryS`, does
   nothing else, and keeps what `again` (§6.9) works with. A container that Docker could not start (its `State.Error` is
   not empty) is started once more, where it has an NVIDIA card after `nvidia-cdi-refresh.service` had `gpuQuietEveryS`
   to write its list anew, and is then made again without the card. One that somebody stopped stays stopped.
2. `look`. With `found`, nothing in `gpu_needs`, and a container that has the card already, the small run (§7.6) looks
   from inside that container, with `light`. When it passes, the card is `ready`: nothing else runs. The runtime
   `nvidia` alone is no card: it can be Docker's default.
3. Else `setup`, when the owner's yes is there or not needed. Where packages are missing it runs by itself at most once
   in `gpuUnitMinGapMs`, but always after an install or an update, and once at each start of the server; a timer starts
   the unit again when that time is over. After `gpuTriesMax` in a row that the server went down with, no other comes
   until the next install: `unavailable`, `install_failed`, "it was cut off 2 times".
4. `ready`: the mode is kept, and the container is made again with it once, by way of `again` (§6.9), as soon as the
   server is **quiet**. Then the small run looks from inside. A container that has the card already is made again only
   where that look failed (a `daemon-reload` takes the card from a container that runs, with a toolkit before 1.18), or
   where its `/dev/shm` still has Docker's own size, as after an install.sh that did not know `shm-size`. One that does not start with the card, or cannot
   use it, is made again without it: `unavailable`, reason `start_failed`. After `gpuUnitMinGapMs` a timer has it tried
   once more, and after `gpuTriesMax` of these in a row the unit leaves it so until the next install.
5. **`unavailable` for a card that worked before.** It can be late at a start, as many cards or a slow one are. So at a
   start of the server or of Docker the container keeps it for `gpuLateMaxS`, nobody hears of it, and the unit looks
   every `gpuQuietEveryS`. That time is not given after an install, which wants an answer, nor for
   `next_kernel_incomplete` and `docker_missing`, which no wait repairs. After it:
   - a card that worked since this start of the server, and now does not answer, is `lost` (§7.11), and the container
     keeps it: a new start brings it back, or the server's restart;
   - else the container is made again without it, when quiet.

   Either way the unit looks again once in `gpuUnitMinGapMs`, by a timer, and gives the card back when it works. It does
   not where `nvidia-smi` gave no answer at all: each look would leave one more program behind that nothing can end, and
   only a restart of the server ends that.
6. With `off`, or without a card, the container is made again without it, when quiet. With `restart` it keeps it. A card
   of the other maker that works stays when it is NVIDIA's driver that is missing.

**Quiet** means both: `docker exec <container> lunafold runner quiet` ends with 0, and nobody has a command open in the
container (`docker container inspect`, `ExecIDs`), as the sign-in of an agent has. `runner quiet` reads `quiet` in
`health.json`: no reply runs, no session starts, no job runs or waits (jobs.md §10), no program of an agent is left
(power.md §11.5), and no added agent is being installed or taken away (agents.md §3.12). It ends with 1 where that is
not so, or not known. The unit asks every `gpuQuietEveryS`, for as long as it takes, and starts from the top when an
install asks for a setup meanwhile. The runner's SIGTERM handling (§1.5) keeps a reply that begins in the last moment.

The container that is made again has the image, the ports, the volumes, the environment and the labels of the one
before. `compose.yaml` and `host.lines` get the card's lines at the next install.

### 7.10 The restart

A new driver can need one restart (§7.4, step 9). It always goes the way of power.md §12.3: replies end, everything is
saved, and then the helper restarts the server.

- **`now`:** the unit waits until the server is quiet and no package job runs, looks once more, and only then reports
  `restart` with `now`. The router begins the restart by itself (power.md §12.3), and the helper hears that nobody
  tapped it (`idle`). Right before it, the helper runs `gpu-unit.sh restarts --name <name> idle [<reason>...]`: `look`,
  for at most `gpuLookAgainTimeoutS`, still says `now`, no other job holds dpkg's lock, and Docker and the unit start at
  boot. Else nothing restarts, and the unit's state becomes `restart` with `owner`. So it does when the helper has a
  reason of its own, and when it is `late`.
- **One login does not count:** the one that the install came through. The piece hands its session to the unit.
- **`owner`:** the page shows "Restart now" where the server may restart (`can.restart`), else the line's own command.
  It is `owner` too where nobody agreed to a driver (§7.9), where the helper may not restart this server (power.md §6.1),
  and after the one restart that nobody tapped.
- **Whoever asks,** and however old the offer is, the helper has the unit look first while its state is `restart` or
  `next_kernel_incomplete` (`... restarts --name <name> any`): the packages may have changed since. The owner's own
  restart is held back only by `next_kernel_incomplete`.
- The unit has words of its own for `gpu_seen`: `nobody agreed to it`, `package job`, `not known: what runs there` and
  `not known: whether it starts again`.
- **One restart for each install.** gpu.sh asks for no second one (§7.4). After the restart the unit goes on at step 2.
- **`next_kernel_incomplete`:** nothing offers a restart, and Lunafold's own Stop of that server says the line before
  its yes, since a start after it boots that kernel.

### 7.11 The state that travels

Root's unit writes the file `gpu` into the control folder (`/run/lunafold-host/gpu` in the container), by a rename,
0600: `key=value` lines, each of these once and in this order, empty where it has no value: `boot` (the server's boot
id), `at` (Unix milliseconds: since when it is so), `state`, `reason`, `maker`, `card`, `count`, `memory_mb`, `driver`,
`cuda`, `restart`, `line`. Without a GPU there is no file. The unit itself reads its own copy, never this one: root in the
container can write there.

| `state` | When | `reason` |
|---|---|---|
| `setting_up` | a setup runs or is about to; or the card waits for a quiet moment | `waits_for_quiet` for the second |
| `restarting` | the helper restarts the server for the driver now | |
| `ready` | the small run passed, and the container has the card | `in_use`: other programs computed on it then |
| `restart` | §7.10, with `restart` | `lost`: see below |
| `unavailable` | as §7.2 | as §7.2, `start_failed` |
| `off` | nobody agreed, or `--no-gpu` | `not_agreed`, `turned_off` |

The line is the one of §7.2, and of `look` for `setting_up` and `not_agreed`. These are new:

| Reason | Line |
|---|---|
| `waits_for_quiet` | The GPU on {name} works: {card}. Jobs get it as soon as nothing runs there. |
| `start_failed` | Lunafold did not start on {name} with the GPU, so it runs without it: {detail}. |
| `turned_off` | Found on {name}: {card}. Lunafold leaves it alone, as you asked. |
| `lost` | The GPU on {name} does not answer any more: {card}. A restart of {name} can bring it back. |

`{name}` is `LUNAFOLD_HOST_NAME` (§1.4), else the host name.

- **The runner** reads the file at each health tick: a regular file of root's, at most `gpuStateMaxBytes`. One with
  another boot id than the kernel's is older than the last start and counts as not known, like one that it cannot read.
  It goes into `device.status` as `gpu` (stream.md §7.6), at once when it changed.
- **A ready card is looked at** every `gpuStatusIntervalMs`: the container still has its device files (for NVIDIA also
  `/dev/nvidia-uvm`, without which no program computes; in WSL2 it is `/dev/dxg` alone), and for NVIDIA `nvidia-smi`
  lists a card (`hardware`, stream.md §7.6). Twice in a row not so, and the runner has the unit look (the helper's `gpu`,
  power.md §6.3): often a new container is enough. Once more not so, and it is `restart`, `owner`, `lost`, until the card
  answers or the file changes. The unit says `lost` itself too, for a card that worked since this start of the server.

### 7.12 What a session gets

The device files (§1.2), and one sentence, so that an agent uses the card without being told: "This machine has a
graphics card that programs can use: {card}, {memory}[, CUDA {cuda} and older]. Use it for training, rendering and other
heavy computing." The runner writes it at its start when the container has a card, and takes it away otherwise, in the
file that an agent reads for the whole machine. What the image says there stays in front of it (§1.1, D-983). The file is
the container's own, belongs to root and never syncs. Which one it is stands with each agent: for Claude Code
`/etc/claude-code/CLAUDE.md`. An agent without such a file gets the same text with its first message (environment.md
§10.6).
