# Integration: E2E harness (`e2e/`)

Owner: integration agent `harness`. Paths: `e2e/` and this report. Ports: 18900–18949 (a run uses base+0 … base+29).
Status (2026-12-17, end of phase 1): the harness, the router tests, the local provider server and both MUST scenarios
are written. The scenarios wait for the needs below. Section "What passes now" has the current results.

## How to run

```sh
make e2e                       # installs e2e/, router/ and setup/ npm deps, builds the web page, then: cd e2e && npm test
cd e2e && npm ci && npm test   # the same once router/node_modules and router/web/dist exist
```

### The positions

People get a Lunafold that runs no sessions of its own, so a run is without them too, and `LUNAFOLD_E2E_SESSIONS=on` makes
one with them. Any other value means off, and the run says so in one line. A test file runs in the first position, unless
`src/position.ts` lists it for the second one or for both. A server that nobody needs stays off without such sessions, so
a test starts one with `serverIsUp`. It holds the whole folder with the person's yes (contracts/whole-folder.md), which the
harness gives where it adds a server. The list of projects on a server is asleep: a file about it sets
`LUNAFOLD_TEST_SERVER_LISTS=1` for the server's program. `serverHolds` (`src/server-holds.ts`) starts a server and waits
until a project is there, and a job of the test itself comes from `src/job.ts`. What a person types in an agent comes from `src/typed.ts`.

What else sleeps in this version (contracts/launch.md) sleeps in a run too. Files that are only about it are in the list
`ASLEEP_ONLY`. They run in a third position, `LUNAFOLD_E2E_SESSIONS=awake`: all of it is awake, and there are no sessions
of our own. A file about something that people have, which uses a sleeping feature as a tool, stays in the first
position. Its line in `WAKES` says what is awake for it, with as few names as it needs. `src/wakes.ts` hands them to each
hub, daemon, server and setup of that file. With sessions of our own everything is awake.

```sh
cd e2e
# as people get it
npm test -- test/join.test.ts
# with sessions of our own
LUNAFOLD_E2E_SESSIONS=on npm test -- test/join.test.ts
# what sleeps in this version, awake
LUNAFOLD_E2E_SESSIONS=awake npm test -- test/ports.test.ts
```

The separate way for very large files is asleep in both (contracts/data-moves.md §2.1), and `LUNAFOLD_E2E_BIG_FILES=on` wakes it
for the hub, the daemons and the server of a run. Then only the files of `BIG_ONLY` and `BIG_TOO` in `src/position.ts` run.
The second list also runs without the word, and its cases about that way are left out there.
`test/big-files-asleep.test.ts` counts the calls into its packages: none in a whole day while it is asleep.

`make e2e` runs all three. `make e2e-part`, for the tests that `E2E_TESTS` names, and `make chaos` run the first, and with
`SESSIONS=on` or `SESSIONS=awake` one of the others. `BIG_FILES=on` wakes the way for very large files in each of them. The
image tests have the same switches as `LUNAFOLD_TEST_SESSIONS=on` and `LUNAFOLD_TEST_BIG_FILES=on`.
What GitHub runs of each is in [ci.md](ci.md) and [nightly.md](nightly.md): as people get it on every push, the others at
night.

No test here starts launchd or systemd, but one: `service/` installs the real service in the home folder of its user. It runs only at
GitHub (`proof.yml`), and refuses a machine that is not thrown away: `npx vitest run --config service/vitest.config.ts`.

`npm test` = `tsc -p tsconfig.json && vitest run`. A run needs:
- Node ≥ 22.19 (CI: 22.22.1);
- Go (app/go.mod);
- `openssl` on PATH;
- `router/node_modules` (wrangler 4.175.0);
- `router/web/dist` (the router's assets);
- `setup/node_modules`, for `test/join.test.ts` alone.

The harness builds `lunafold` (`go build -tags lunafold_wire ./cmd/lunafold`; no file carries that tag any more, N6, so it changes nothing), `fake-acp-agent` and `fake-owner` from `app/` into `e2e/.state/bin/`.

| Variable | Default | Effect |
|---|---|---|
| `LUNAFOLD_E2E_PORT_BASE` | 18900 | Ports base+0 to base+29: router 0, router inspector 1, provider 2, push service 3, the stand-in for AWS 4, the stand-in for npm's registry 5, the slow line 6, the line that writes down what the devices send 7; the unit test provider 20, a spare router 21/22 |
| `LUNAFOLD_E2E_STATE_DIR` | `e2e/.state` | Run directories and built binaries. Keep it short: the daemon socket path must fit in 103 bytes on macOS |
| `LUNAFOLD_E2E_BIN_DIR` | — | Use prebuilt `lunafold` and `fake-acp-agent` instead of building them, and a `fake-owner` when it is there |
| `LUNAFOLD_E2E_RELEASE` | — | A folder with a packed release, `lunafold-<version>.tgz` and the archives of its programs, as `proof.yml` and `release.yml` make it. Every device then has the program out of its archive, and `npx lunafold join` is the setup out of the package (`src/release.ts`). The hub is the package's too, with its page; only a run that puts a part of the harness into the hub (a clock, places, other numbers, the stand-in for AWS) builds it from this checkout. `test/demonstration.test.ts` is made for it: what Lunafold promises, as one story |
| `LUNAFOLD_E2E_SERVER_IMAGE`, `LUNAFOLD_E2E_SERVER_NAME` | none | On a Mac or Linux: the server image, and a name for its container, for `windows/launch.test.ts` and `windows/stories.test.ts`. On Windows their server is the Linux `lunafold-server` in WSL2, which `tools/windows/tests.ps1 server` makes |
| `LUNAFOLD_STORY_MINUTES`, `LUNAFOLD_STORY_SEED` | 3, a random one | How long `windows/stories.test.ts` begins new random stories, and the seed of the first |
| `LUNAFOLD_E2E_GO_TAGS` | `lunafold_wire` | Build tags for `lunafold` |
| `LUNAFOLD_E2E_KEEP=1` | off | Keep run directories after a passing run. Failed runs are always kept; only the newest 5 run directories stay (none is pruned under `CI=true`: the CI job uploads every failed run's logs at its end) |
| `LUNAFOLD_E2E_SESSIONS=on` | off | The run is about sessions that Lunafold starts itself (contracts/config.md §3). Without it every hub, daemon, server and setup runs as people get it, no agent may start (`logs/agent-started.log` fails the run), and the files that are only about those sessions are left out; with it only those and the ones for both positions run. The lists are in `src/position.ts`, and a new file needs no line there. A file that is named in the wrong position ends the run with the line to type. With `awake` only the files run that are about what sleeps in this version |
| `LUNAFOLD_E2E_BIG_FILES=on` | off | The run is about the separate way for very large files, which only tests wake (contracts/config.md §3). The lists are in `src/position.ts` |
| `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1` | off | The scenarios fail instead of skipping when the binaries miss a need. CI sets it |
| `LUNAFOLD_STORM_SEED`, `LUNAFOLD_STORM_ROUNDS`, `LUNAFOLD_STORM_ROUND_S` | the fixed seed, 1, 60 | The storm of the chaos suite: its seed, its rounds, and the seconds of faults in a round (docs/chaos/REPORT.md) |
| `LUNAFOLD_E2E_PAGE=1` | off | Run `test/demo-page.test.ts`: the demo loop with the phone on the real page (needs `router/web/dist` and Playwright's Chromium); writes `docs/integration/demo/demo-loop-phone.webm` (phase 3, e2e.md) |

Each run gets a fresh directory `e2e/.state/<runId>/` with these files:
- `run.json`: ports and paths;
- `logs/`: `router.log`, `daemon.log`, `runner.log`, `standin-runner.log`, and `runner-2.log` and on for servers that `addServer` made;
- `tls/`: the run's CA and server certificate;
- `router/`: the derived `wrangler.json`, `.dev.vars`, the source snapshot `src/` and `assets/`, `state/` (`--persist-to`), the wrangler home and cache;
- `l/`: the laptop (`h` HOME, `space`, `t` temp, `k` secrets), and `l2/`, `l3/` for the owner's other computers (with `npm/`, the package that one of them joined with);
- `m/`: the machine (`h` HOME, `d` LUNAFOLD_DATA, `t` temp), and `m2/`, `m3/` for further servers (`addServer`);
- `stubs/`: the stand-ins and `stub-calls.log`.

A failed test keeps its run directory and prints its path (`[e2e] run … kept`).

## Design

The package is Node and TypeScript in strict mode, tested with vitest 5.1.2. Dependencies are pinned exactly: ws 8.23.3, saxes 6.0.0, and @simplewebauthn/server 14.2.1 (dev, same version as the router). `contracts/ts` and `providers/src` are imported by relative path.

| File | Role |
|---|---|
| `src/proc.ts` | Child processes. Each is detached in its own process group, with its log appended to a file. `stop()` sends SIGTERM, waits, then SIGKILLs the group. A process-exit hook SIGKILLs anything still alive |
| `src/tls.ts` | Per-run CA and a `localhost` server certificate (openssl). `trustCa` adds the CA to Node's default CA list (`tls.setDefaultCACertificates`) |
| `src/router.ts` | The router under `wrangler dev` in local mode (see below). `restart()` stops it in order; `kill()` is SIGKILL, and `start()` brings it back on the same storage |
| `src/provider-server.ts` | The local machine provider of machine.md §5 |
| `src/webauthn.ts`, `src/cbor.ts` | Software WebAuthn authenticator: ES256, "none" attestation, UP and UV, discoverable credentials. Checked against @simplewebauthn/server 14.2.1 |
| `src/phone.ts` | The owner's phone: bootstrap, setup code, passkey registration and sign-in, step-up, the owner's yes to Auto mode and Bypass permissions, app passwords, enrollment codes, and every HTTP route the web page uses (status, devices, mode, machine, sessions, prompts, events, file tree and download) |
| `src/viewer.ts` | Viewer socket `/v1/ws/view`: cookie and Origin, `lunafold.v1`, hello/welcome, subscriptions, `session.subscribe` replay and live events, 25 s ping |
| `src/webdav.ts` | WebDAV client: PROPFIND (multistatus parsed with saxes), GET, PUT with `If-Match`/`If-None-Match`/`If`, LOCK, UNLOCK, MOVE, DELETE, MKCOL |
| `src/push.ts` | The makers' push services and the browsers behind them (push.md §9): checks each push's token, decrypts it and keeps it for `test/push.test.ts` |
| `src/control.ts` | The laptop daemon's control API over its Unix socket, including `POST /v1/test/power` and `POST /v1/test/network` |
| `src/device-probe.ts` | A device-socket hello with a device token (checks machine tokens without a runner), and a laptop that stays and adopts every server (for the image tests) |
| `src/provider-tools.ts`, `src/own-server.ts` | A server of the owner's own with its provider, as a stand-in (see below), and what the tests of its Stop and Start wait for |
| `src/stubs.ts` | Stand-in `claude` and `npm` on the instances' PATH, each call logged |
| `src/instances.ts` | The laptop (`lunafold daemon`) and the runner (`lunafold runner`, started by the provider) |
| `src/typed.ts` | What a person types in Claude Code (the `Terminal` of `chaos/lib/terminal.ts`) or in Codex (`fake-acp-agent codex-typed`) on a computer, and every conversation that a computer or the hub holds |
| `src/binaries.ts`, `src/use-stack.ts` | Builds and probes the binaries, also those of an earlier release from its tag, gates the scenarios, and runs one stack per test file |
| `src/new-computer.ts`, `src/join-program.ts` | A computer that joins: setup's own `npx lunafold join` in a process of its own (see "A computer that joins") |
| `src/owner-list.ts`, `app/cmd/fake-owner` | The signed list of machines, as its owner makes it (see "The signed list") |
| `src/terminal.ts`, `src/terminal.py` | A terminal that a person sits at: a program runs in a pseudo-terminal of its own, the test waits for words on its screen and types a line |
| `src/old-laptop.ts`, `src/new-laptop.ts`, `src/coming-back.ts` | What somebody has on a laptop after months, how the next one gets it, and a checker that holds every word of `lunafold back` against the disk |
| `src/npm-stand-in.ts` | An npm of its own for a computer, and npm's public registry on 127.0.0.1. The programs find it through npm's own settings `https-proxy` and `cafile`, so they need no switch for tests |
| `src/disk-image.ts` | On a Mac, a small disk of its own for a computer. A test that fills a disk uses one under 100 MB. Every further computer also gets one when the Mac's own disk is nearly full (`roomFor`), since Lunafold keeps 10 GB of a big disk free and would take no session there. The first one gets it with `laptopRoom` |
| `src/slow-line.ts` | A TCP proxy whose connections share one speed and that counts their bytes, for `stress/new-computer-speed.test.ts` and `test/read-output.test.ts` |
| `src/stack.ts` | One run: certificates, provider, router, owner setup, laptop and runner, teardown. It follows the position of the run, and `sessions: "off"` makes one stack without sessions of our own in either. `addServer` adds a server of its own |
| `src/no-agent.sh` | Stands where an agent would start in a run without sessions of our own, and leaves a line for each start |
| `src/scenario.ts`, `src/wait.ts` | Named steps that say what they depend on; file trees and hashes per side; transcript comparison; polling with the last seen value in timeout errors |

**Router.** `wrangler dev` runs from a derived config in the run directory:
- the config is `router/wrangler.json` with absolute `main` and assets paths, plus vars:
  - `LUNAFOLD_ORIGIN=https://localhost:<port>`;
  - `LUNAFOLD_RP_ID=localhost`;
  - `LUNAFOLD_MACHINE_PROVIDER=local`;
  - `LOCAL_PROVIDER_URL=http://127.0.0.1:<port+2>` (with no provider: `none`);
  - in a run with sessions of our own `LUNAFOLD_SESSIONS=on` (config.md §3), as on every device below;
- `.dev.vars` (mode 0600) holds `LUNAFOLD_BOOTSTRAP_SHA256` of a fresh `lfb_` token;
- flags: `--ip 127.0.0.1 --port --inspector-ip 127.0.0.1 --inspector-port --local-protocol https --https-key-path --https-cert-path --persist-to <run>/router/state`;
- environment: HOME, XDG_CONFIG_HOME, the miniflare cache and the wrangler logs all point into the run directory; `CLOUDFLARE_CF_FETCH_ENABLED=false` and `WRANGLER_SEND_METRICS=false`. Nothing remote is called. `X_LOCAL_OBSERVABILITY=false` stops wrangler's own database of every span: on a busy disk each request waited for it.

`LUNAFOLD_ORIGIN` has the port: a machine signs the host of the hub's address when it asks for its token (trust.md §10.2), so both have to say the same.

`putSecret(name, value)` is `wrangler secret put` on the hub that runs. It writes `.dev.vars` and then the config again, whose `secrets.required` names every secret: `wrangler dev` starts the Worker anew only for a change of the config, and gives it only the secrets that the config names. It returns when wrangler's own log says that the new Worker is up.

The harness waits for `GET /v1/health` before going on. Both a Worker and a Durable Object under wrangler dev can reach the provider at `http://127.0.0.1` (checked with throwaway workers, awaited and in `ctx.waitUntil`).

The Worker is built from a snapshot taken at start (`snapshotRouter`), never from the live tree:
- `router/src`, `contracts/ts/src` and `providers/src` with their tsconfig.json files, keeping the repository layout, are copied to `<run>/router/src/`;
- `router/node_modules` is symlinked in;
- `router/web/dist` is copied to `<run>/router/assets`.

Reason: wrangler dev has no option to stop watching, and every change in a watched file reloads the Worker. A reload restarts the runtime and drops the Durable Object's pending provider calls. This was seen today: phase 2 edits in `router/` made machine starts vanish mid-run.

**Owner setup, all through the real flows with no bypass:**
1. `POST /v1/bootstrap` with the bootstrap token (laptop, space `Demo`, `machine.provider: "fly"`).
2. `POST /v1/setup-codes` with the admin token.
3. Passkey registration through the software authenticator, which sets the web session cookie.
4. Only where file apps are awake: step-up, then `POST /v1/app-passwords`, which gives the WebDAV password.
5. The signed list of machines, with the laptop and the server.

**The signed list** (trust.md §3). Without it no command starts, so every run has one, but for a run with a hub or a program of an earlier
release. `app/cmd/fake-owner` makes the keys of the machines that a test only needs to have, and signs with the recovery code, which it
makes with the first list. It writes the same files as a real join, so from then on every program signs, checks and asks as it does for
people. `Laptop.yesTo(words, ...args)` is the owner's yes to a command on a computer: it waits for the question with these words in a
terminal, chooses the first answer and types the password. The page for a yes and a passkey have tests of their own (`test/yes-page.test.ts`).

**Laptop instance.** The real `lunafold daemon` in the foreground with only this environment:
- `HOME=<run>/l/h`, so `~/.lunafold`, `config.json` and the control socket are all in the run;
- `PATH` = stubs, then `/usr/bin:/bin:/usr/sbin:/sbin`;
- `TMPDIR` and `CLAUDE_CODE_TMPDIR` = `<run>/l/t`;
- `CLAUDE_CONFIG_DIR=<run>/l/h/.claude`;
- `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_SECRETS_DIR=<run>/l/k`, `LUNAFOLD_TEST_CA_FILE`;
- `LUNAFOLD_ACP_AGENT_COMMAND=["<fake-acp-agent>"]` and `LUNAFOLD_SESSIONS=on`, or without sessions of our own
  `src/no-agent.sh` in the place of the agent and no switch.

The harness writes `config.json` as setup would (config.md §1, executable = the stand-in `claude`), with a short `configDeleteWaitMs`, and signs that `claude` in with a made-up login in `CLAUDE_CONFIG_DIR`. It stores the device token with `lunafold keychain set device-token`, giving the token on stdin, and then checks that the token landed in the test store. That check fails, naming N1, if the binary went elsewhere.

**A computer that joins** (`stack.newComputer(hostname)`, trust.md §15). It starts with a home folder that holds only the signed-in stand-in `claude`: no config, no key, no linked folder. `join(...args)` runs setup's own `main(["join", ...])` in a process of its own, with setup's real screen, files, requests and record. It downloads and checks a release that is packed from the program under test, and installs and starts that one.

`src/join-program.ts` replaces only what would leave this computer or reach the owner's own things. Those calls go over node's IPC to the test, which answers them:
- the Cloudflare account and wrangler: one account with one hub; `putSecrets` is `putSecret` of the running hub. `cloudflareCalls` has every call, so a test can say that there was none;
- launchd, systemd and `lunafold daemon start` and `stop`: the harness starts the installed program itself, with the laptop's environment. The real calls would act on the owner's own Lunafold, whose launchd label is the same;
- the release download, `npm ci` of Claude's adapter, `gh` and the browser;
- the free room of the disk, since a disk that is nearly full takes no workspace;
- questions: each one fails the join, because it asks none.

The program that setup installed asks for the yes in the terminal that the join runs in. `letInBy(computer)` compares the six digits on both screens and says yes on both, `byCode(code)` types the recovery code, and `letIn` takes the one that fits: the code when the other computer is off. On Windows there is no such terminal.

The file has a type check of its own (`tsconfig.setup.json`), because setup's code is written with other compiler settings.

**Runner instance.** It is two processes in one process group (machine.md §1.5), so a test that freezes or kills a server signals the group (`killGroup`), never one process. The local provider spawns `lunafold runner` with the environment of machine.md §5:
- `LUNAFOLD_ROUTER_URL`;
- `LUNAFOLD_MACHINE_TOKEN` from the bootstrap with `machine.provider: "fly"`;
- `LUNAFOLD_PROVIDER=local`;
- `LUNAFOLD_IDLE_EXIT=600`;
- `LUNAFOLD_DATA=<run>/m/d` and `HOME=<run>/m/h`;
- `LUNAFOLD_PATH_MODE=rewrite`;
- `LUNAFOLD_ACP_AGENT_COMMAND` and `LUNAFOLD_SESSIONS=on` as on the laptop;
- with sessions of our own one fake agent credential (`ANTHROPIC_API_KEY=lunafold-e2e-fake-api-key`), or another or none (`machineCredential` of `startStack`), as where a test signs Claude in;
- `PATH`.

With `slowInstallMs` (`startStack`), the runner waits that long where a real server installs Claude Code
(`LUNAFOLD_TEST_SLOW_INSTALL_MS`, read only with `LUNAFOLD_TEST_HOOKS=1`).

The harness adds `TMPDIR`, `CLAUDE_CODE_TMPDIR`, `LUNAFOLD_LOG_LEVEL=debug`, `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_CA_FILE` and `LUNAFOLD_TEST_IDLE_PULL_MS=1000`. The space root on the machine is `<run>/m/d/work/Demo`.

**Local provider server (machine.md §5), checked against `providers/src/local.ts`:**
- Routes: `GET /status`, `POST /start`, `POST /stop` and `POST /resize {"size"}`, each answering ProviderStatus.
- States:
  - `starting` until the process has lived 500 ms, then `started`;
  - `stopped` before the first start and after exit 0;
  - `failed` with `lastExit {exitCode, oomKilled: false, at}` after a non-zero exit (a signal counts as 128+n).
- Stop sends SIGTERM and waits `machineStopTimeoutS` (30 s) before SIGKILL. A start while stopping runs once the old process is gone.
- Resize only when `stopped` or `failed` (otherwise `409 invalid_state`). `size` reports the chosen SizeOption from `flySizeOptions(1, "paid")`.
- Errors use the files-api envelope with a §3.4 code. Every response sends `connection: close`, because undici reused pooled connections to a replaced server.

**A server of the owner's own (`ownServer` of `startStack`, contracts/power.md).** The router runs with
`LUNAFOLD_MACHINE_PROVIDER=own`, and `src/provider-tools.ts` stands for the server and its provider, `aws` or `hetzner`:
- The runner's processes are the server. "Off" ends them all; "on" starts the runner again on the same disk with another
  `LUNAFOLD_TEST_BOOT_ID`. A runner that dies while the server is on starts again, as Docker would start it.
- `app/cmd/fake-cloud` is the provider's tool, first on the daemon's PATH as `aws` and `hcloud`. The provider is the
  folder that this program lies in (`<run>/own/cloud`): state, tags, faults, and at AWS the start key's user. The server
  has Lunafold's tag from the start, so the laptop adopts it without a look into any SSH settings.
- The helper on the host answers in `<LUNAFOLD_DATA>/host`, where a runner with the provider `local` has its folder.
- `LUNAFOLD_TEST_HOST=<run>/own/host` (only with `LUNAFOLD_TEST_HOOKS=1`, `hoststop/testhost.go`) puts a folder in the
  place of `/sys` and `/proc`, and nobody asks a provider's metadata service.
- The start key's calls: the harness makes its own entry file beside the copy of the Worker. It hands every call for AWS
  to a stand-in on port base+4 and exports the real Worker unchanged. No variable of the Worker can send a key elsewhere.

**Further servers (`Stack.addServer(name, by)`, auth.md §3.1).** The computer `by` asks the hub for the code of a new
server, as `npx lunafold add` does. A runner comes in with it (`LUNAFOLD_ENROLL_CODE`), on a home, data folder and log of
its own. It returns once the hub calls that server ready, as the real add ends. Two calls may run at once. The answer, an
`AddedServer`, has no provider:
- `stop()` lets it say goodbye, `kill()` takes its power, and `start()` starts it again on the same disk.
- `says("connected" | "refused")` waits for what the runner notes of itself in `<LUNAFOLD_DATA>/state/who`. A runner that
  the hub refuses for good stays up and asks nothing more.
- The processes of its jobs end with it, and `Stack.stop` leaves none.

The server with a real systemd, a real Docker and today's install.sh is in the image tests (`TestOwnServerPower` in
`machine/test/imagetest/power_test.go`, part of `sh machine/test/run.sh --own-server`, Docker Desktop only).

`TestGPUServer` (`servergpu_test.go` beside it, `sh machine/test/run.sh --gpu`, Docker Desktop only) is that server with an
NVIDIA card that only needs the toolkit. Real are systemd, Docker, setup's code, `gpu.sh` and NVIDIA's signed packages,
which come from a source inside the test network. Played are the PCI card, `nvidia-smi`, the CDI file and
`libcuda.so.1` (`machine/test/serverbox/card.sh` and `deploy/test/testdata/gpu`). It never installs a driver, and no
real card is in it.

## Decisions

1. **HTTPS.** WebDAV refuses plain http (webdav.md §1, SEC-23), and `__Host-` cookies and WebAuthn need a secure origin, so the router runs with `wrangler dev --local-protocol https` and a certificate from a per-run CA (2-day validity; SAN `localhost`, `127.0.0.1`, `::1`).
   - The origin is `https://localhost:<port>` because WebAuthn RP IDs cannot be IP addresses. The listener stays on 127.0.0.1.
   - Node clients trust the CA per worker thread with `tls.setDefaultCACertificates` (fetch/undici, https) and `ca` for `ws`.
   - Nothing is added to any system trust store.
2. **Go trust.** Go on macOS ignores `SSL_CERT_FILE`/`SSL_CERT_DIR` (crypto/x509 reads them only on non-darwin Unix) and verifies through the platform verifier. The binaries therefore need an explicit switch, N2.
3. **Secrets, config and test switches (A3).**
   - Config and state follow `os.UserHomeDir()` (`$HOME/.lunafold`), so a temp HOME isolates them.
   - The daemon's secrets are the login Keychain (`cmd/lunafold/main.go`: `secrets.NewKeychain()`, go-keyring → `/usr/bin/security`; on Linux the Secret Service). That would touch the owner's Keychain, so it needs N1. Until N1 exists, the scenarios never start the daemon (gate below).
   - launchd: only `setup/` writes LaunchAgents. `lunafold daemon` runs in the foreground and nothing in `app/` calls `launchctl`.
   - The menu bar item is a separate command (`lunafold tray`, built only with `lunafold_tray`).
   - IOKit power events would follow the real machine's sleep, so they need N3.
   - Existing switches: `LUNAFOLD_TEST_HOOKS=1` enables `POST /v1/test/power {"event": "will_sleep"|"will_shutdown"|"did_wake"|"dark_wake"}` and `POST /v1/test/network {"online": bool}` on the control socket.
   - The gate: `LUNAFOLD_TEST_HOOKS=1 lunafold version --json` (N5) lists the switches a binary honours. The scenarios start binaries only when all six are present; otherwise they skip, naming the missing needs, or fail with `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`.
4. **Runner as a local process.**
   - `LUNAFOLD_PROVIDER=local` (machine.md §1.3) runs as the test user: rewrite HOME = `$HOME`, space roots `<LUNAFOLD_DATA>/work/<davName>`, the runner's own uid, no chown, no switch to `luna`.
   - `PR_SET_DUMPABLE` is a no-op off Linux.
   - The runner keeps its rotated device token in `<LUNAFOLD_DATA>/state/device-token`.
5. **npm never runs.**
   - The instances' PATH has a stand-in `npm` that always exits 1 and logs the call.
   - The stand-in `claude` answers only `--version` (`2.1.347`, the same on both sides, so the runner's version alignment never needs to install) and `auth` (`src/fake-claude-auth.sh`): `login` takes the code `fake-code` and writes a made-up login into the Claude folder, `status` reads it and its end date, `logout` deletes it.
   - machine.md §1.4/§1.7 (IM-16) says the runner skips Claude alignment and tool setup while `LUNAFOLD_ACP_AGENT_COMMAND` is set. The code does not yet (N4).
   - The scenarios assert that no `npm install` call was made.
6. **Bootstrap.** Per machine.md §5 (revised 2026-12-17 06:53), the harness bootstraps with `machine.provider: "fly"`. The router then only creates the machine device and token (`router/src/control/routes-auth.ts`: no Fly call), and `LUNAFOLD_MACHINE_PROVIDER=local` decides the lifecycle. The own-machine path (`POST /v1/enrollment-codes` then `POST /v1/enroll`) is covered by router.test.ts.
7. **The real claude never runs.** Sessions use `app/cmd/fake-acp-agent`. No test reads or writes `~/.claude`, `~/.lunafold`, `~/Library/LaunchAgents` or the login Keychain.
8. **Router snapshot.** Each run builds the Worker from a copy of the router sources taken at start (Design, Router), so concurrent edits to `router/` cannot reload it mid-run.
9. **Teardown.** Teardown happens also on failure. Order: viewers, then the daemon (`POST /v1/shutdown`, then SIGTERM/SIGKILL), then the provider (runner SIGTERM), then wrangler (process group), then anything still alive. Leftovers fail the run. Each test file starts its own stack; files run one at a time on the same ports.

## What passes now

`npm test` on 2026-12-17 07:23, about 20 s: 23 passed, 1 failed (R2). Both scenario files fail to load while `app/` is mid-edit (B0). In the table, ✓ means pass and ✗ fail.

| File | Result |
|---|---|
| `test/unit/webauthn.test.ts` (3) | ✓ CBOR round trip; registration and two sign-ins verified by @simplewebauthn/server 14.2.1 with UV required; excluded credential, foreign RP ID and insecure origin refused |
| `test/unit/provider-server.test.ts` (7) | ✓ Driven by the real `LocalProvider` with a stand-in process: environment and SIGTERM stop; idle exit gives `stopped`/0; crash gives `failed` and `machine_crashed`; a failed machine starts again; SIGKILL after the stop timeout gives `failed`/137; start while stopping; resize only when stopped, SizeOption reported, error envelope, 405 with `allow`, 404 |
| `test/unit/binaries.test.ts` (3) | ✓ `version --json` probe and the missing-needs list |
| `test/unit/instances.test.ts` (2) | ✓ The runner's environment is exactly machine.md §5 plus the test switches. The daemon's environment holds only run directories, and its `config.json` matches config.md §1 |
| `test/unit/router-snapshot.test.ts` (1) | ✓ The Worker is built from the copy; node_modules and assets are in place |
| `test/router.test.ts` (8) | ✓ 7, ✗ 1. Passing: bootstrap (and 409 on a second); passkey, and setup codes closed to admin; sign-in, `step_up_required`, `csrf_required`, `origin_mismatch`, logout; viewer socket (welcome, `status.changed`, `sessions.changed`, 403 bad Origin, 401 bad cookie); **machine start and stop through the router, `LocalProvider` and this provider server**; machine-token hello, enrollment code used once (401 `code_invalid` on reuse, old token revoked); WebDAV (OPTIONS `DAV: 1, 2`, 401 Basic, PROPFIND, MKCOL, PUT `If-None-Match`/`If-Match` 201/412/204, LOCK token, 423 without it, `If: (<token>)`, UNLOCK, MOVE, `files.changed` on the viewer, tree and download through the phone). Failing: WebDAV GET (R2) |
| `test/background.test.ts` (8) | ✓ On 2026-12-26, alone. Without sessions of our own (config.md §3), with two computers and an own server: files go both ways; a conversation typed on one computer goes on on the other, with every message; the server gets ready, holds the files and nothing of the conversation, and saves its last file at a stop; the hub refuses a page every session, message and mode; no agent was started or installed |
| `test/servers.test.ts` (5) | ✓ On 2026-12-26, alone. Three servers of one owner, without sessions of our own: two come in at the same moment from two computers; `lunafold machines --json` shows each name and state; a file goes to all, and one of a server to the computers; a server that dies is offline alone and comes back as the same one; a job runs only on the server it names; a removed server is refused, the others work on, and its name is free |
| `test/demo-loop.test.ts`, `test/webdav-edit.test.ts` | When `app/` builds (checked at 07:21), they skip with "waits for: N5 …; N1 …; N2 …; N3 …; N4 …". At 07:23 `go build` failed again mid-edit (`cmd/lunafold/main.go:34: unknown field Guards in struct literal of type cli.Env`), so both files fail to load |

## Scenarios

Each step runs through `step(name, dependsOn, fn)`. A failure names the step and what it depends on.

**Demo loop** (`test/demo-loop.test.ts`, timeout 240 s), once with the laptop built from `app/` and once with the laptop of the tag v0.1.3, an older laptop beside this hub (skipped in a clone without that tag):

| # | Step | Depends on |
|---|---|---|
| 1 | The laptop is online and present | N1, N2, N3, N5; router presence |
| 2 | The phone starts a session (`fake:write notes/a.md`, `fake:echo hello from the laptop`); request `created`; the session is idle on the laptop; the viewer sees the answer live | router session.create; daemon ACP with the fake agent |
| 3 | The phone prompts a long turn (write `before-sleep.md`, `sleep 120000`, write `never.md`); it runs on the laptop, also over `lunafold mode cloud` | router prompt queue; daemon |
| 4 | `will_sleep` mid-turn, then network off; the session waits (`paused(laptop_away)`) and nothing starts the machine | test hooks; handoff.md §3 R1–R6; modes.md §1 |
| 5 | The phone taps Continue (`run-on`); the router starts the machine (provider got `POST /start`); the machine is online; the session ran its continuation on the machine (`where: cloud`); `handoff` laptop→cloud with `continued: true`; `turn.started {source: continuation}` from the machine; `before-sleep.md` is on the machine and `never.md` is nowhere | R1, provider server, N2, N4, materialization, continuation |
| 6 | The phone prompts on the cloud (`cloud.md`, `hello from the cloud`) and sees it live | prompt delivery to the machine; runner; viewer |
| 7 | `did_wake`, network on, reconnect; `cloud.md` reaches the laptop | daemon reconnect and sync |
| 8 | The session stays on the machine; the phone taps Switch to laptop and prompts again; it runs on the laptop; the last `handoff` is cloud→laptop | bring-back (handoff.md §6), agent state |
| 9 | Laptop folder, machine folder and router hold the same 4 files | A1 on both; router index |
| 10 | Router events = viewer events; prompts ran on laptop, laptop, machine, laptop; the machine's normalized transcript is a prefix of the laptop's and holds the cloud turn | A2 tailer and state sync |
| 11 | No `npm install`; `claude` only asked `--version`/`auth status` | N4, stand-ins |

**WebDAV edit** (`test/webdav-edit.test.ts`):

| # | Step | Depends on |
|---|---|---|
| 1 | `POST /v1/machine/start` → 202; the machine device online | R1, N2, N4 |
| 2 | A file the laptop writes reaches the machine | A1 on both |
| 3 | WebDAV PUT `If-None-Match: *` → 201; it lands on both | router WebDAV; A1 |
| 4 | WebDAV GET of the laptop's file, then PUT `If-Match` → the edit lands on both | R2; A1 |
| 5 | MOVE → both devices drop the old name and have the new one | router MOVE; A1 moves |
| 6 | Laptop, machine and router hold the same files; no `npm install` | A1; N4 |

**Another computer joins** (`test/join.test.ts`, about 1 minute). The first computer has 300 files and 24 MB more in `~/dev`, a repository with uncommitted work, an `.env` file, a key, `node_modules`, a git hook, Claude's setup and a conversation.

| # | Step | Depends on |
|---|---|---|
| 1 | The second computer joins with the page's line and its number, without a call to Cloudflare. Before the yes it has no folder, no config and no name of the workspace | auth.md §4.7; setup's join |
| 2 | Its daemon is killed at the first file of the first download. Nothing went up. Started again it goes on, and a file that was written meanwhile goes up only after the whole download | state.md §9 |
| 3 | The same tree byte for byte, with links, empty folders and files that run; the same `git status` and log; none of what stays on its computer | state.md §10 |
| 4 | The first computer's files were never written; its conversation is on the second; the hub keeps its setup; its session did not move | D-390, D-450, D-725 |
| 5 | Edits and a delete go both ways; a session of the second one moves to the first and back, and each prompt runs on one computer | A1; run-on (modes.md §4.1) |
| 6 | Removed on the phone, nothing reaches it and nothing comes from it; it joins again as a new device in the same folder, and what was deleted there meanwhile is deleted nowhere and comes back | D-723, D-725; state.md §9 |
| 7 | With the first computer off, a third one with the same host name joins by the workspace's name. A wrong number lets nobody in. It becomes `MacBook-Air 2`, and its folder goes beside the one that is there | D-721 to D-725 |

**A new laptop gets everything back** (`test/new-computer.test.ts`). The first laptop has six projects with branches, a stash, a worktree and uncommitted work, twelve conversations of 1 to 200 days and one from the phone, Claude's setup with a key, and npm tools. All of it was on the disk before Lunafold came.

| # | Step | Depends on |
|---|---|---|
| 1 | A server writes a project's `.git/config` last. The hub gets every session, and no key or `.env` value is in its storage | D-877, D-878; state.md §10.4 |
| 2 | The laptop is gone. A new one with the same paths joins with one yes. `lunafold back` runs from the first moment, and each count and state that it prints is compared with the disk | D-881; state.md §13.8 |
| 3 | `git status`, branches, stash, remotes, log and worktrees say the same in each project; the server's change waits in the review | D-879 |
| 4 | Every session is there with its old time, and the page shows them in the same order. Two that told a key are without it | D-877, D-878 |
| 5 | The setup is there without its key, the npm tools too; the hub has the same versions as before, and only the new laptop's own lists are new | D-874, D-880, D-881 |
| 6 | The phone's session and one from a terminal go on there. The lost laptop is removed, and its oldest session goes on too | D-450; files-api.md §12 |
| 7 | Another story: the first laptop stays on while a second one joins, and none of its files is written. Then it is off for a week, both are used, and both end with everything | D-870 to D-876 |
| 8 | On a Mac: a new laptop with a disk of 90 MB keeps 15 % free, and the view says what waits | state.md §13.3 |

`chaos/new-computer.test.ts` does the same while the new laptop's daemon is killed twenty times, its line is cut for a minute and the hub starts again. `LUNAFOLD_E2E_MEASURE=1` with `stress/new-computer-speed.test.ts` measures it: 1 GB and 18 sessions at 50 Mbit/s, with the hub's requests and rows.

**A project that stays on one computer** (`test/keep-here.test.ts`, keep-here.md). Without sessions of our own. What the hub got and holds is searched for the words, names and hashes of the project.

| # | Step | Depends on |
|---|---|---|
| 1 | A project is kept with the command before the daemon starts for the first time, as setup does it. It gets files, commits, conversations of Claude and Codex, a plan, a task list, memory, a value and a port, and a second project gets the same. The hub has every word of the second one and none of the first | keep-here.md §1, §2, §9 |
| 2 | It gets another name while the daemon is off: still nothing. "Sync again": the hub has all of it | keep-here.md §3, §7 |
| 3 | Two computers and a server have a project, and one computer keeps it. No file changes on a disk or at the hub, and nobody sends what is written then | keep-here.md §4 to §6 |
| 4 | "Sync again" an hour later with edits on both sides, with one copy cleared away, on the other computer, with the other computer off, and with a server that was off for two days. Every file is there, and only what a person deleted is gone | keep-here.md §7; D-1041 |
| 5 | A folder without git: its mark is a folder that git leaves out of a repository made there later | keep-here.md §3 |
| 6 | A computer that was off when it happened, and two projects of one name on two computers | keep-here.md §6 |
| 7 | A computer that is removed, or where Lunafold is taken away, also with `--purge`, keeps it when it joins again | keep-here.md §3 |

`chaos/keep-here.test.ts` does the two clicks while the hub, a computer or the server's runner is killed.

## Needs from components

Each need has an owner and a test that shows it. N1–N5 are what the scenario gate checks (`lunafold version --json`).

**B0 (app-core, app-runtime): `app/` builds.** The scenarios build `lunafold` themselves, so any compile error fails both files at load time. At 07:04 the build failed on the contract change (`ContinuationPrompt(ctx, sessionID, c)`, `Syncer.Flush(ctx, space, touched...)`). At 07:21 it built. At 07:23 it failed mid-edit (`cmd/lunafold/main.go:34: unknown field Guards`).

Test: `make app`.

**N1 (app-runtime): test secret store.** When `LUNAFOLD_TEST_HOOKS=1`:
- `cli.Env.Secrets` (cmd/lunafold/main.go) is `secrets.FileStore{Dir: $LUNAFOLD_TEST_SECRETS_DIR}` for every command (`daemon`, `keychain set`, the CLI's `api()`). It is never `secrets.NewKeychain()`.
- The directory must be absolute. If it is unset or relative, the command exits 2 with an error before any secret access.
- Without `LUNAFOLD_TEST_HOOKS=1` the variable is ignored and a warning is logged.
- `testHooks` reports `secrets_dir`.

Test: a Go test with a Keychain fake that fails when called. With both variables set, `lunafold keychain set device-token` writes `<dir>/device-token` (0600) and `daemon` reads it there. With the hooks on and the directory unset, the exit is non-zero.

**N2 (app-runtime): test CA.** When `LUNAFOLD_TEST_HOOKS=1` and `LUNAFOLD_TEST_CA_FILE=<absolute PEM path>`:
- `cli.Env.HTTPClient` is an `http.Client` whose transport is `http.DefaultTransport` cloned with `TLSClientConfig.RootCAs` = `x509.SystemCertPool()` (an empty pool on error) plus every certificate in the file.
- It reaches routerapi, the wsclient upgrade and the A1/A2 components through `node.Config.HTTPClient`, for `daemon`, `runner` and every CLI command.
- An unreadable file, or one with no certificate, exits non-zero before connecting.
- Without the hooks the variable is ignored and a warning is logged.
- `testHooks` reports `ca_file`.

Test: an httptest TLS server signed by a test CA. It is reached with the variable set and refused (`x509: certificate signed by unknown authority`) without it.

**N3 (app-runtime): no IOKit under test hooks.**
- With `LUNAFOLD_TEST_HOOKS=1`, `lunafold daemon` does not call `StartPower` (`power.StartIOKit`), so only `POST /v1/test/power` drives sleep and wake. The real Mac's sleep neither moves the test laptop nor is held by it.
- `testHooks` reports `no_power_source`.

Test: a daemon option test showing `StartPower` is not called when `TestHooks` is true.

**N4 (app-runtime; machine for the contract row): local runner without installs or the owner's temp root.**
- (a) machine.md §1.4/§1.7 IM-16: while `LUNAFOLD_ACP_AGENT_COMMAND` is set, the runner skips `claudeVersions.Prepare` (no `npm install`, no `npm --version`) and never starts the tool setup (agents.md §5). Today `runner.go` only logs `testAgentCommand` and wires `Prepare: r.versions.Prepare` unconditionally.
- (b) With `LUNAFOLD_PROVIDER=local`, the rewrite Claude temp root is decided as follows. Today `internal/runtime/runner/paths.go:90` hard-codes `/tmp/claude-<uid>`, which on a developer Mac is the owner's own Claude Code temp root (for example `/private/tmp/claude-501`).
  - It is `$CLAUDE_CODE_TMPDIR/claude-<uid>` when the runner's environment sets an absolute `CLAUDE_CODE_TMPDIR`, else `<LUNAFOLD_DATA>/tmp/claude-<uid>`.
  - It covers `PathProfile.tmpRoot`, the `@@LF_TMP@@` target and where lazy temp files are materialized.
  - Agents get `CLAUDE_CODE_TMPDIR` set to its parent.
  - The machine.md §1.3 `local` bullet gains this sentence.
- `testHooks` reports `local_runner` once (a) and (b) are in.

Test: runner tests with an `InstallClaude` fake that fails when called while the primary laptop reports another version, and a layout test for the local temp root.

**N5 (app-runtime): `lunafold version --json`.**
- It prints one line `{"version": "<semver>", "testHooks": [...]}`.
- With `LUNAFOLD_TEST_HOOKS=1` in its environment, `testHooks` lists the switches this binary honours, out of `power`, `network`, `secrets_dir`, `ca_file`, `no_power_source`, `local_runner`, `boot_id`, `idle_pull`, `project_url`, `data`. Without the hooks it lists none.
- It reads no config, Keychain or network.
- `lunafold version` without the flag is unchanged.

Test: CLI test for both cases. The harness side is `test/unit/binaries.test.ts`.

**Boot id (app-runtime): two test runners on one computer.** With `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_BOOT_ID=<any text>` replaces the kernel's boot id in `hello.bootId` (stream.md §4.1), so that a second runner counts as another computer. A machine still adds its host name. `testHooks` reports `boot_id`.

**Idle pull (app-runtime): a test server without work.** With `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_IDLE_PULL_MS=<n>` replaces the minute and the 5 minutes between two pulls of a machine without a lease (stream.md §7.6, D-612). The scenarios set 1000, since they look many times whether an idle server has the newest files; the real gaps are tested in `app/internal/runtime/runner/quiet_test.go`. `testHooks` reports `idle_pull`.

**A project that gets ready (app-runtime).** With `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_PROJECT_URL=<url>` makes a runner get projects ready (environment.md §10) though it is no server and not root. Every download `https://<host>/<path>` comes from `<url>/<host>/<path>`, and the runner never looks at this computer's disk. `e2e/src/downloads.ts` is that stand-in, `e2e/test/project-ready.test.ts` uses it. `testHooks` reports `project_url`.

**Big files (app-runtime): a disk and a pace of the test's own.** With `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_DATA_DISK=<file>` names a file with `<free> <total>` in bytes: what the daemon or the runner believes of its disk each time it asks. So a disk is full, or takes 40 GB, and no real one fills up. `LUNAFOLD_TEST_DATA_QUIET_MS=<n>` replaces `dataLookAfterEventMs` and `dataSettleMs`. `e2e/src/big-files.ts` has the helpers, and the way to a server through the stand-in ssh. `testHooks` reports `data`.

**A start on another machine (app-runtime): a program that dies at a step of it.** With `LUNAFOLD_TEST_HOOKS=1`, `LUNAFOLD_TEST_START_KILL=<file>` names a file that can hold one step of a start (jobs.md §13): `noted`, `files`, `env`, `setup`, `data`, `last`, `launching`, `started` or `ended`. The daemon or the runner that comes to it renames the file to `<file>.hit` and kills itself, so the next one goes on. After `LUNAFOLD_TEST_DATA_QUIET_MS` the results of a job are looked at again too. `e2e/src/mcp-client.ts` stands in for the agent, `e2e/test/run-there.test.ts` uses them.

**A new computer that gets ready (app-runtime).** With `LUNAFOLD_TEST_HOOKS=1` the same variable switches environment.md §11 on for a laptop's daemon, with the same stand-in for every download of a tool. With the hooks alone it is off, so that no test fetches a tool or a package from the internet. Three more variables count only beside it, and one is for a Go test alone:

- `LUNAFOLD_TEST_HOMEBREW=<folder>` is the one place where the daemon looks for Homebrew (`e2e/src/homebrew-stand-in.ts`). With the hooks and without this variable there is no Homebrew at all, so that no test meets the real one of the computer that it runs on.
- `LUNAFOLD_TEST_DOCKER=<file>` is the one program that the daemon takes for Docker; `<file>.app` stands for Docker Desktop. With the hooks and without this variable there is no Docker at all, whatever the `PATH` says. With the hooks the daemon also finds nobody at the usual ports of databases (5432, 6379, 3306, 27017, 54322), and does not ask there: a test takes a free port. So no test meets the containers or the databases of the computer that it runs on. The Go tests of the daemon have the same switch, `databases.Apart`, and their stand-in is `databases/dockertest`.
- `LUNAFOLD_TEST_REAL_DOCKER=1` is the one way to the real Docker, for one Go test that a person starts by hand: `go test -run TestRealDocker ./internal/runtime/databases/` in `app/`. It needs a Docker that runs, sees and removes only containers, volumes and networks of its own (`lunafold-svctest-<number>`), and takes the images away again that it fetched. No other test and no nightly run sets it.
- `LUNAFOLD_TEST_PROJECT_DISK=<n>` makes each byte of the disk count as `n`, for the room that an install needs and leaves. A tool wants 1 GB of room, and a disk that a test fills has at most 100 MB.

uv needs no variable: `e2e/src/uv-stand-in.ts` lies where a computer keeps the uv that Lunafold brought, so none is fetched.
`e2e/test/new-computer-ready.test.ts` uses all of them.

**What a hub got and holds.** With `recorded` in `StackOptions` every device talks to the hub through a line that writes down each request and message (`Wire` in `e2e/src/markers.ts`). `find` looks for words in that, in every table, blob and checkpoint of the hub and in its logs, also inside of what git packs. With `clock` the hub can go on hours or days later (`router.later`): its clock alone moves, and its alarms with it. `e2e/test/keep-here.test.ts` uses both.

**N6 (app-runtime, not blocking E2E): release wiring.** Release binaries need A1/A2 wired. Remove `cmd/lunafold/wire_stub.go` and the `lunafold_wire` tag once they build, or build releases with the tag. The harness passes the tag by default (`LUNAFOLD_E2E_GO_TAGS`).

**N7 (app-runtime, SHOULD): full network loss.**
- `POST /v1/test/network {"online": false}` today only calls `Node.WS.SetOnline(false)` (daemon/backend.go). It should also fail the daemon's HTTP calls to the router (routerapi and A1/A2 transfers) with a network error until `online: true`, so a "network loss" in the demo loop is complete.

Test: a daemon test showing that a sync upload during offline fails and is retried after online.

**R1 (router): provider factory. DONE** (router phase 2, `router/src/control/provider.ts` at 07:13). It calls `setProviderFactory(createProvider)` at module load and passes `localProviderUrl` (also part of the cache key). Verified by router.test.ts "starts and stops the machine through the local provider": `POST /v1/machine/start` → `POST /start` → the stand-in runs; `POST /v1/machine/stop {force: true}` → `POST /stop` → `stopped`.

Note for the router: `start()` only calls the provider from `stopped` or `failed`. After a machine device socket has connected, a start answers 202 without a provider call, which is why the test runs before the enrollment test.

**R2 (router): WebDAV GET hangs the Worker.** Every WebDAV GET of a non-empty file:
- makes workerd log "The Workers runtime canceled this request because it detected that your Worker's code had hung and would never generate a response";
- restarts the runtime, which drops every open connection (clients see `other side closed`).

`GET /v1/ns/{ns}/file` and WebDAV HEAD of the same file work. The only difference in the body path is `router/src/webdav/get.ts:70` `withLength`. It pipes `openRead`'s body, which is already a `FixedLengthStream` of the same length fed in `waitUntil` (`router/src/worker/bytes.ts:103`), into a second `FixedLengthStream` through an unawaited `pipeTo(...).catch(() => undefined)`. Fix: return `result.body` as is when its length already matches (it always does for openRead), or hold the pipe with `waitUntil`.

Test: router.test.ts "streams a file to a WebDAV GET and keeps serving" under workerd (fails today), plus a router test of the same path.

machine, web, setup: no needs, apart from the machine.md sentence in N4(b).

## Notes

- CI runs the e2e job on ubuntu-24.04. There the daemon uses fsnotify and no IOKit; N1 still applies because go-keyring would use the Secret Service. The harness only uses portable `openssl`, `/bin/sh` and Node APIs.
- A runner run as a local process on macOS reports `os: linux` in its User-Agent (machine role). Harmless for E2E.
- Kept run directories contain only the run's own test tokens and keys, never real ones.
- Left for phase 3:
  - run both scenarios once B0, N1–N5 and R2 are in;
  - tune the step timeouts (the default run must stay under 5 minutes; the demo loop is budgeted at about 1 minute when passing);
  - fix what the logs show.
