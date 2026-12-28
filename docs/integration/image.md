# Integration phase 3: image (`machine/`, `deploy/`, `providers/`, `.github/workflows/image.yml`, runner container code)

## Plan

1. Apply the phase 2 requests that target machine/, deploy/, providers/ or image.yml. Done.
2. Build the linux binaries (`make binaries`) and the image with the real runner (`lunafold-machine:dev`, linux/arm64;
   check that linux/amd64 builds), run machine/test/run.sh with the real binary (entrypoint, root runner and luna
   agents, /data layout and modes, /.fly, health, idle exit, npm global prefix and config for agent tools), fix what
   fails, with tests. Done; one failure is an app bug outside these paths (Found 1).
3. Own machine end to end: router under `wrangler dev` on 18960 through the e2e harness library (bootstrap, passkey,
   enrollment code), `deploy/install.sh` (compose) with the real image, the runner enrolls and serves a session with
   the fake ACP agent, no network for tool installs, teardown. Done (TestOwnMachineInstall).
4. Image size and cold start with the real runner. Done (below).

## Status

Agent id: image. Ports 18960-18961 used (router fixture and its inspector). Docker names `lunafold-int-image-*`, all
removed; only `lunafold-machine:dev` is kept. Scratch: `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/image/`.

Status (2026-12-17): DONE, with one open bug outside these paths (materialized files are root's on the machine, see
"Found"). The image tests now run the real runner; 19 of 20 pass (run.sh with `-race`), the failing one is that bug.

## Requests from phase 2 applied

1. **app-core → machine (`/work`, `/Users` root-owned 0755):** already in machine/Dockerfile (phase 2). Verified with
   the real runner: TestUsersAndPaths (`/work root root 755`, `/Users root root 755`), TestSpaceRootsCannotBeSwapped,
   and TestRunnerRootAgentLuna / TestPathModeMirror (`/work`, `/Users` root's, space roots and mirror HOME luna's).
2. **setup → machine (DOM-only `RequestInfo`):** `providers/src/local.ts:67` and `providers/src/fly/provider.ts:83`
   now type the default fetch `(input: string | URL | Request, init?: RequestInit)`. Test: `providers/tsconfig.node.json`
   type-checks `src` as Node consumers compile it (lib es2023 + `@types/node`, no DOM); `npm run typecheck` (and so
   `npm test`, `make providers`) runs it. On a scratch copy with the old line it fails with
   `src/local.ts(67,43): error TS2552: Cannot find name 'RequestInfo'` while the DOM config passes. Added devDependency
   `@types/node` 22.20.8 (the version setup and e2e pin). Setup can now delete `setup/src/request-info.d.ts`.

No other phase 2 request targets these paths (app-runtime, router, web: none; machine.md's own requests are for
contracts, app-runtime and the docs).

## Image with the real runner

- `make binaries VERSION=0.0.0-dev`: linux/arm64 and linux/amd64 (`machine/dist`), darwin/arm64 and darwin/amd64
  (`dist/`), `bin/fake-acp-agent`. No file in app/cmd/lunafold carries `lunafold_wire` any more, so no tag is passed.
- `make image VERSION=0.0.0-dev IMAGE=lunafold-machine:dev LUNAFOLD_TEST_PREFIX=lunafold-int-image-`: image
  `1f8feb08d3f2`, linux/arm64, label `org.opencontainers.image.version` and `lunafold version` both `0.0.0-dev`. Kept.
- linux/amd64: `docker buildx build -f machine/Dockerfile --platform linux/amd64 --build-arg LUNAFOLD_VERSION=0.0.0-dev
  --load -t lunafold-int-image-machine:amd64 .` builds (2 min 5 s, emulated) with `machine/dist/linux-amd64/lunafold`;
  under emulation `lunafold version` = `lunafold 0.0.0-dev`, `dpkg --print-architecture` = amd64, `claude --version` =
  `2.1.347 (Claude Code)`, the binary is an x86-64 ELF. Image removed afterwards.

### machine/test now tests the real runner

The stand-in runner (`machine/test/standin`) is gone. machine/test/run.sh builds the image from the real binary and
the tests start its entrypoint:

- `run.sh`: gofmt, vet (host and linux), type-check of the router fixture (e2e's tsc), `app/cmd/lunafold` for
  linux/amd64 and linux/arm64 into `machine/test/.out` (`-X main.version=0.0.0-test`, the wire tag while a file carries
  it), the test tools for linux/<host arch> into `machine/test/.tools` (`probe`, `fake-acp-agent`), the image for the
  host arch as `$LUNAFOLD_TEST_IMAGE`, then `go test -race ./imagetest/` with `LUNAFOLD_TEST_TOOLS` (`-race` as the
  Makefile tests app/ and deploy/test). Needs node ≥ 22.18, openssl and `npm ci` in router/ and e2e/ (it stops with a
  message when their node_modules are missing).
- `machine/test/probe` (test tool, mounted read-only at `/opt/lunafold-test`, never in the image): the former
  stand-in's agent probe and `fly-api-server`, plus `probe --exec <argv>`: report to stderr, then exec argv in the
  same process. As `LUNAFOLD_ACP_AGENT_COMMAND=["/opt/lunafold-test/probe","--exec","/opt/lunafold-test/fake-acp-agent"]`
  the runner starts it as the agent of a real session; the report lands in `/data/logs/agents/<log>` and the fake ACP
  agent serves the turn. With that variable set the runner skips Claude Code alignment and tool setup (§1.4), so no
  image test installs anything.
- `machine/test/router/fixture.ts` (+ tsconfig): the real router under `wrangler dev` (local mode, https) through the
  e2e harness library (`startRouter`, `Phone`: bootstrap with an own machine, setup code, passkey; `deviceHello` for a
  laptop's PathProfile), with its own CA and a certificate for `localhost` and `host.docker.internal`. JSON-line
  commands on stdin (enrollmentCode, machineToken, setMode, laptopHello, createSession, sessionRequest, session, events,
  machine, devices, files); EOF stops wrangler. `machine/test/routerfixture` is the Go side (start, call, close;
  `ForContainers`: `https://host.docker.internal:<port>` on Docker Desktop, `--network host` + `https://localhost:<port>`
  on Linux engines). The runner trusts the CA through `LUNAFOLD_TEST_HOOKS=1` + `LUNAFOLD_TEST_CA_FILE` (N2).

Image tests (`machine/test/imagetest`, last full run.sh run with `-race`, 2026-12-17):

| Test | What it checks with the real runner | Result |
|---|---|---|
| TestImageConfig, TestToolsForAgents, TestUsersAndPaths, TestSpaceRootsCannotBeSwapped, TestBinaryVersionIsTheImageVersion | unchanged image checks | pass |
| TestAgentNpmGlobals (new) | the tool setup's npm call as luna (env and flags of `tooling.go`, offline local tarball, `--network none`): installs into `/data/npm-global`, the command runs from the agents' PATH; `~/.npmrc` and `/data/npm-global/etc/npmrc` (both luna's, both `bin-links=false`) are ignored; a control install without the pinned config files gets no bin link | pass |
| TestRunnerRootAgentLuna | PID 1 `tini -s -g -- lunafold runner`, runner root; not dumpable (root without CAP_SYS_PTRACE reads a dumpable root process's environ, not the runner's); enrolls with a code; a Cloud-mode session's agent: uid/gid 1000, no groups, cwd `/work/Demo`, HOME `/home/luna`, PATH ends `:/data/npm-global/bin`, no `LUNAFOLD_*`/`FLY_*`, only the OAuth token (both set), denied: device token, health file, state and log dirs, runner and PID 1 environ; writable/denied dirs; turn ended, where cloud; the agent's file reaches the router and is luna's on the machine; device token root 0600, unreadable to luna; no secret in the logs | pass |
| TestPathModeMirror (new) | laptop hello with `/Users/alice`, `LUNAFOLD_PATH_MODE=mirror`: agent cwd `/Users/alice/Demo`, HOME `/Users/alice`, `CLAUDE_CODE_TMPDIR=/private/tmp`; `/Users` root 755, HOME, `.claude`, space root luna 755; no `/work/Demo`; the file syncs up | pass |
| TestMaterializedFilesBelongToLuna (new) | a second machine materializes the first one's space file and session transcript: they must be luna's and the agent must write into the materialized directory | **FAIL** (bug below) |
| TestEmptyDataVolume | tmpfs `/data`: the full layout incl. `cache/npm` and `logs/agents`; luna's view | pass |
| TestFlyAPIIsRootOnly | emulated `/.fly/api`: reachable by uid 1000 without the runner; with it, `/.fly` root 700, luna denied, root ok | pass |
| TestHealthCommand, TestDockerHealthcheck | healthy once connected to the router, unhealthy without; missing/stale/fresh file | pass |
| TestIdleExit | `LUNAFOLD_IDLE_EXIT=2`: router acks `presence.sleeping`, exit 0, ≥ 2 s after ready (runner log times) | pass (also 3/3 alone after the fix below) |
| TestStopSignal | `docker stop`: exit 0 in < 10 s, `runner stopping` reason shutdown | pass |
| TestAServerKeepsItsJobs (new, 2026-12-26) | a server's two processes (machine.md §1.5) and one job: without a job it stops as before; the inner one killed: the container and the job go on, also behind a proxy that says 403; `docker stop` gives a job its time (3 s of saving; 15 s for one that ignores the signal), also while no runner is there; `docker kill`: the job is lost; a server that was removed stops its jobs and asks nobody | pass (107.6 s) |
| TestRunnerNeedsItsEnvironment | no router URL / provider / idle exit / token or code, a non-`lfd_` token, an http router: exit 1 | pass |
| TestOwnMachineInstall (new) | step 3 below | pass |
| TestSourceBuildWiring, TestWorkflowsAgreeOnTheImageDigest, TestReleaseSmokeStep | unchanged | pass |

Run: `LUNAFOLD_TEST_IMAGE=lunafold-int-image-machine:test LUNAFOLD_TEST_PREFIX=lunafold-int-image-
LUNAFOLD_TEST_ROUTER_PORT=18960 sh machine/test/run.sh` (40.8 s with a warm build cache, the tests 37.4 s). Fixed on the way: the
first TestIdleExit measured from when the test saw the ready line (up to a poll late) and failed once at 1.99 s; it now
compares the runner's own log times.

deploy/test against the real-runner image (`DEPLOY_TEST_SHELL_IMAGE` and `DEPLOY_TEST_LIVE_IMAGE=<image>@<id>`):
`go test -race -count=1 ./...` passes, TestLiveInstall and TestLiveUpdate included. Two changes for the real runner:
the fake router URL is `https://lunafold-router.invalid` (was `lunafold-router.example.workers.dev`, a real Cloudflare
domain the real runner would post the fake enrollment code to), and `checkContainer` waits for `runner starting` and
accepts `running` or `restarting` (the real runner cannot enroll there, exits 1, Docker restarts it).

Lint: actionlint 1.7.12 on image.yml, shellcheck (`-s sh -S style`) on run.sh and install.sh: clean. gofmt and go vet
clean in machine/test and deploy/test. `make providers`: tsc (DOM and Node configs) and 165 vitest tests pass.

image.yml: the build job sets up Node 22.22.1 (actions/setup-node v7.2.0, same pin as ci.yml), runs `npm ci` in
router/ and e2e/, then "Test the image with the real runner" (run.sh). On GitHub's Linux runners the router tests use
`--network host`; TestOwnMachineInstall skips there (it needs Docker Desktop's host.docker.internal).

## Own machine end to end (TestOwnMachineInstall)

Router: fixture on 127.0.0.1:18960 (bootstrap with `machine.provider: "own"`, passkey, `POST /v1/enrollment-codes`).
Install: `deploy/install.sh` streamed to `sh -s` as setup does over SSH (`LUNAFOLD_INSTALL_DEFER=1`, the script,
`lunafold_install --image 'lunafold-int-image-machine:test@sha256:<id>' --env-stdin --no-pull --dir <tmp> --name
lunafold-int-image-own --volume lunafold-int-image-own-data` with router URL, enrollment code, a fake API key and
`LUNAFOLD_PATH_MODE=rewrite` on stdin), compose path. Test-only parts, none in install.sh:
- a `docker()` shell function in the stream appends `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_CA_FILE=/data/test/ca.pem`
  and `LUNAFOLD_ACP_AGENT_COMMAND='["/data/test/fake-acp-agent"]'` to machine.env right before `docker compose up`;
- the CA and the fake ACP agent are put into the named volume first;
- the compose project's network `lunafold-int-image-own_default` is created `--internal` with compose's labels, and a
  forwarder container (node from the image) on it answers to `host.docker.internal` and relays to the router. The
  machine container reaches nothing else: no tool install could reach the network.

Checked: compose project, `unless-stopped`, only the internal network; runner ready; router `GET /v1/machine` = own,
ready, always on; Docker health `healthy`; a Cloud-mode session runs on that device, `turn.ended`, the agent's file
(26 bytes, luna's) reaches the router; device token root 0600; machine.env has `LUNAFOLD_PROVIDER=own`,
`LUNAFOLD_IDLE_EXIT=0`; `/data/npm-global` and `/data/claude` empty, no machine-setup.log, `curl
https://registry.npmjs.org/` fails, no `tool_install_failed`/`machine_setup_failed`/`claude_version_skew`; install.sh
printed no secret. Teardown: `docker compose down --volumes`, forwarder, network and volume removed (checked: no
`lunafold-int-image-*` container, network or volume left).

## Size and cold start (lunafold-machine:dev, linux/arm64, real runner)

- Uncompressed: 1,951,150,080 bytes (1.95 GB; sum of `docker history` layer sizes; contract expects 1.5–2 GB).
  Compressed: 660,252,731 bytes (0.66 GB, the 20 gzip layers of the arm64 manifest in `docker save`). `docker image
  inspect` Size (containerd store): 2,611,423,426 bytes. Largest layers: apt 850 MB, Python venv 352 MB, Claude Code 338 MB, node base 162 MB + Debian 110 MB,
  ACP adapter 87 MB, npm globals 33 MB, lunafold 11 MB (amd64 binary 11.5 MB).
- Cold start, local (router on the same host, fake agent, small space; 5 runs, medians): `docker run -d` 0.10 s;
  container start → `runner ready` (enrolled, connected, welcomed, config synced, token rotated) 0.17 s; `docker run`
  → ready 0.22 s; phone asks → first turn ended on the fresh machine 0.08 s. Own-machine install runs: start → ready
  0.33–0.34 s, Docker health `healthy` 5 s after start (Docker's 5 s start interval), first turn 0.55 s. Fly adds machine
  boot and image pull, not measured here.

## Found

1. **Materialized files are root's on the machine (MUST, breaks cloud continuation). Owner: app-core / e2e (A1
   `internal/sync`, A2 `internal/agentstate`), contract machine.md §1.2 "Files the runner materializes are chowned to
   `luna`".** Nothing but the runner's layout code chowns (`grep -rn Chown app/internal` → only runner.go). On a second
   machine (fresh rootfs, as every Fly start):
   - A1: the space's materialized directory and file are `root 755` / `root 644`; the agent's Write into that
     directory fails with permission denied (seen in the fake agent's transcript), the turn still ends.
   - A2: `/home/luna/.claude/projects` and `projects/-work-Demo` are `root 700`, the transcript `root 600`: Claude as
     luna cannot read the session it should continue nor create its own project directory.
   Reproduced by TestMaterializedFilesBelongToLuna (fails today). Suggested fix: on a machine whose runner is root,
   A1's localFS (`writeFile`, `writeSymlink`, `mkdir`, `openDir(create)`) and A2's `materializeFile`,
   `materializeConfig` (and the directories they create) set the agent's owner (uid/gid 1000) on what they create,
   e.g. `fchown`/`fchownat(AT_SYMLINK_NOFOLLOW)` before the rename, with the owner passed in `contract.SyncDeps` /
   `AgentDeps` by the runner (`runner.LunaUID`/`LunaGID` when euid is 0, unset under `LUNAFOLD_PROVIDER=local`).
2. Observation (no change): with an enrollment code and the router unreachable, `lunafold runner` exits 1 at once
   (`runner: enrollment failed: router unreachable`); Docker's `unless-stopped` restarts it with back-off; the code is not
   used up and stays valid for `enrollmentCodeTtlMs` (auth.md), so an own machine recovers within that time. Fly
   machines get `LUNAFOLD_MACHINE_TOKEN` (a Fly secret, machine.md's runner environment table), not a code, so this
   path does not run there.

## Requests to other areas

1. **app-core / e2e:** Found 1 (A1 and A2 ownership); TestMaterializedFilesBelongToLuna is the acceptance test.
2. **ci:** `make machine` now needs node and `router/node_modules`, `e2e/node_modules`: make `machine-image-test`
   depend on `router/node_modules/.package-lock.json e2e/node_modules/.package-lock.json`, add setup-node to ci.yml's
   `machine` job, and update the Makefile comment (line 101, "stand-in runner") and ci.md's `machine` row.
3. **setup:** delete `setup/src/request-info.d.ts` (providers no longer name `RequestInfo`).
4. **e2e:** machine/test/router/fixture.ts imports `e2e/src/{router,phone,device-probe,http,tls}.ts`
   (`startRouter`, `Phone`, `newBootstrapToken`, `deviceHello`, `requestJson`, `trustCa`); run.sh type-checks it, so an
   API change there shows up in `make machine`.
5. **contracts:** machine.md says "Expected size 1.5–2 GB uncompressed (measured 1.83 GB …)"; the image now measures
   1.95 GB (still in range): update the measured figure.

## Changed files

machine/test/run.sh, machine/test/.gitignore, machine/test/probe/{main,probe}.go (new), machine/test/router/{fixture.ts,
tsconfig.json} (new), machine/test/routerfixture/fixture.go (new), machine/test/imagetest/{main_test,docker_test,
runner_test,ownmachine_test}.go (main and ownmachine new), machine/test/imagetest/image_test.go (TestAgentNpmGlobals),
machine/test/standin/ (deleted), deploy/test/{helpers_test,compose_test}.go, providers/src/local.ts,
providers/src/fly/provider.ts, providers/tsconfig.node.json (new), providers/package.json and package-lock.json,
.github/workflows/image.yml. Not changed: machine/Dockerfile, deploy/install.sh, deploy/compose.yaml, app/.
