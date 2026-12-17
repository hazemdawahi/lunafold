# Worklist: machine domain (settle-machine)

Status: done (phase 1). Decisions and their sources: docs/integration/decisions-machine.md (row numbers in brackets).
Contract: contracts/machine.md, architecture.md §4.2, contracts/ts/src/machine-provider.ts, app/internal/contract/machine.go.
Every item names the test that must fail without it.

## app-runtime (app/cmd/lunafold, app/internal/runtime)

1. npm flags of the Claude Code install [3, 99]: `runner/claude.go:171-172` uses `contract.MachineNpmConfigArgs()`
   instead of `"--userconfig", "/dev/null", "--globalconfig", "/dev/null"`. Command environment: the runner's `PATH`,
   `HOME=/root`, `npm_config_cache=<LUNAFOLD_DATA>/cache/npm`, nothing else (no credential, no `LUNAFOLD_*`). Extract
   the command construction (e.g. `npmInstallCmd(ctx, version, prefix, dataDir) *exec.Cmd`). Test: its `Args` contain
   `--globalconfig /opt/lunafold/empty.npmrc` and not `--globalconfig /dev/null`; its `Env` holds no
   `CLAUDE_CODE_OAUTH_TOKEN`/`ANTHROPIC_API_KEY` while the runner's environment has one.
2. `/data` layout [8, 100, 117]: `runner.makeDataDirs` (`runner/runner.go:122`) creates and resets, at every start
   before anything reads `/data`: `/data` 0755, `state` 0700, `cache` 0700 (today 0755), `cache/npm` 0700, `claude`
   0755, `logs` 0700, `logs/agents` 0700, all root:root, and `npm-global` 0755 owned by `LunaUID:LunaGID` (new). When
   `r.chown()` is false (tests, local provider) owners are left alone. A layout path that is a symlink is an error
   (`os.Lstat`). Add an injectable `lchown func(path string, uid, gid int) error` to the options. Test: with a temp
   data dir holding `cache` at 0755, after start `cache` is 0700 and `npm-global` exists at 0755; with chown on, the
   recorded calls are (each root dir, 0, 0) and (`npm-global`, 1000, 1000); a symlinked `state` fails the start.
3. `/.fly` lock [7]: before connecting, when `/.fly` exists and is a directory (`Lstat`), chown root:root and chmod
   0700; missing → nothing. Failure while running as root with `LUNAFOLD_PROVIDER=fly` → exit non-zero ("cannot lock
   /.fly"). Option `FlyDir` (default `/.fly`) for tests. Test: a temp dir at 0755 becomes 0700; an absent dir passes.
4. Tool setup [80, 101, 120]: in `runner/serve.go` after the first successful `n.Agent.SyncConfig(ctx)` of the
   process (`sync.Once`), when `r.env.TestAgentCommand == nil` and `n.Adapter.(contract.ToolSetup)` holds, run
   `SetupTools(ctx)` in a goroutine; store its warnings in a runner field that `runner.warnings()` (`runner.go:213`)
   appends, then refresh status (`n.Engine.RefreshStatus()`). Never delays `hello` or grants. Test: a fake adapter
   implementing `ToolSetup` returning a `tool_install_failed` warning: called exactly once over two reconnects, the
   warning appears in the next `device.status`, and it is never called with `TestAgentCommand` set.
5. Claude Code alignment under tests [102]: `claudeVersions.Prepare` (`runner/claude.go:50`) returns nil without
   calling `primary` or `install` when the runner's `TestAgentCommand` is set (pass a flag at construction). Test:
   `install` stub that fails the test when called.
6. Build tag [71]: delete `cmd/lunafold/wire_stub.go`, remove the `//go:build lunafold_wire` line of `wire.go`, fix
   `wire_test.go`. Test: in a default build (`go test ./cmd/lunafold`) the wiring returns real components (no
   "components are not wired" error).
7. `lunafold setup [args]` [112]: new command; runs `npx --yes lunafold@<main.version> init <args>` with inherited
   stdio and returns npx's exit code; with version `0.0.0-dev` it prints `lunafold setup: development build; run
   setup from the repository (setup/)` to stderr and exits 2 without running anything. Usage text lists it. Test (exec
   injected): argv `["npx","--yes","lunafold@1.2.3","init","--recover"]`; dev version → exit 2, no exec.
8. `agent auth set --ssh --now` [77, 119] (`cli/agentauth_own.go:63`): the restart line becomes `docker compose
   --project-directory "$dir" -f "$dir/compose.yaml" up -d --force-recreate` (machine.env changes must restart the
   runner whatever compose's change detection does), preceded by `docker compose version >/dev/null 2>&1 || { echo
   "lunafold: this host has no docker compose; re-run lunafold setup" >&2; exit 1; }`. Test: the generated script
   contains both lines, in that order.

## app-core (app/internal/agents/claude)

1. Tool setup npm [3, 91, 99, 104] (`tooling.go:182-184`): flags from `contract.MachineNpmConfigArgs()`; `cmd.Env` is
   no longer `a.opts.Environ()` but: `PATH=<runner PATH>:<ToolDataDir>/npm-global/bin`, `HOME=<luna home>` (default
   `/home/luna`, an option for tests), `npm_config_prefix=<ToolDataDir>/npm-global`, `npm_config_cache=<luna
   home>/.npm`, `LANG` when set; never a credential or `LUNAFOLD_*`. `runMachineSetup` uses the same environment
   without the two `npm_config_*`. Test (recording exec): args contain `--globalconfig /opt/lunafold/empty.npmrc`;
   env has `HOME=/home/luna` and no `ANTHROPIC_API_KEY` although the runner's environment has one.
2. Agents' `PATH` [9, 103] (`spawn.go` `AgentEnv`, machine role): after the allowlist, `PATH` = the allowed `PATH` +
   `:<ToolDataDir>/npm-global/bin`. Test: machine role, `PATH=/usr/bin`, ToolDataDir `/data` →
   `PATH=/usr/bin:/data/npm-global/bin`; laptop role unchanged.

## router (router/)

1. Provider factory [1, 83, 115] (`src/control/provider.ts`): `import { createProvider } from
   "../../../providers/src/index.ts"` and `setProviderFactory(createProvider)` at module load (tests may still replace
   it). `providerFor` passes `{kind, flyApiToken: env.FLY_API_TOKEN, flyApp: env.FLY_APP_NAME, flyMachineId:
   env.FLY_MACHINE_ID, flyPlan: env.FLY_PLAN, localProviderUrl: env.LOCAL_PROVIDER_URL}`; cache key
   `kind|app|machine|plan|localUrl`; kind `none` or a factory that throws → null (`machine_not_configured`). Test:
   with `LUNAFOLD_MACHINE_PROVIDER=local` and `LOCAL_PROVIDER_URL=http://127.0.0.1:18400` the real factory gives kind
   `local`; changing `FLY_PLAN` gives a new instance; `local` without URL → null.
2. Image check [39, 98] (`src/control/machine.ts:247`): replace `st.image !== expected` with `!sameImage(expected,
   st.image)` from `contracts/ts/src/machine-provider.ts` (keep the `st.image !== null` guard). Test: same digest with
   another registry spelling → no warning; another digest → `security_event` `machine_image_mismatch`; null → none.
3. Router version [50, 109] (`src/control/app.ts:58`): `declare const LUNAFOLD_ROUTER_VERSION: string | undefined;
   export const ROUTER_VERSION = typeof LUNAFOLD_ROUTER_VERSION === "string" ? LUNAFOLD_ROUTER_VERSION :
   "0.0.0-dev";`. Test: without a define `ROUTER_VERSION === "0.0.0-dev"` (fails today: "0.1.0"); the release check
   (setup item 6) proves the define.

4. Contract fake [116]: `FakeMachineProvider` now has `image` and reports it in `status()`, so `tsc` fails on
   `test/budgets.test.ts:19` (TS4114, `ImageFake.image` needs `override`). Delete the `ImageFake` subclass and set
   `image` on a plain `FakeMachineProvider`. Test: budgets.test.ts passes and `tsc --noEmit -p .` reports no TS4114.

## web (router/web)

None: texts naming `lunafold setup` become correct with app-runtime item 7.

## machine (machine/, providers/, deploy/, .github/workflows/image.yml)

1. Config type [1]: `createProvider(config: ProviderConfig)`; delete `LunafoldProviderConfig` (`src/index.ts:17`).
   Test: `createProvider({kind: "local"})` throws TypeError; with `localProviderUrl` returns a `LocalProvider`.
2. New `MachineProviderSetup` members on `FlyProvider` [28, 92, 105], per machine-provider.ts and machine.md §3.3
   (until they exist, `tsc` fails with TS2420 at `src/fly/provider.ts:58`):
   - `findApps(orgSlug)`: `GET /v1/apps?org_slug=<slug>` (page with `cursor`), names starting `lunafold-`.
   - `deleteVolume(volumeId)`: `DELETE /v1/apps/{app}/volumes/{id}`; 404 → success.
   - `findMachine()`: `GET /v1/apps/{app}/machines`; the bound id, else name `lunafold-runner`; returns `{machineId,
     region, image: config.image, volumeId: mount at /data, state: §3.2 mapping}` and binds; none → null.
   - `updateImage(image)`: TypeError unless `MACHINE_IMAGE_REF`; `invalid_state` unless stopped; lease, fresh GET,
     `config.image = image`, `metadata.lunafold_version = <tag>`, `POST …/{id} {config, current_version, skip_launch:
     true}` with `fly-machine-lease-nonce`, release the lease.
   - `updateForSecrets(version, image)`: same update path; `config.image = image`, `min_secrets_version: version`,
     `skip_launch` when stopped.
   - `orgs()` (`src/fly/setup.ts:29`): skip token entries with a non-empty `apps` array.
   Tests (test/helpers/fake-fly.ts recording requests): `updateImage` on a started machine → `invalid_state`, no POST;
   on a stopped one the body has the new image, the tag in metadata, `skip_launch: true` and the nonce header;
   `updateForSecrets(3, ref)` body has `min_secrets_version: 3` and `image: ref`; `deleteVolume` 404 resolves;
   `findApps` filters the prefix across two pages; `findMachine` maps state and volume; an app-scoped token → `orgs()`
   is `[]`.
3. `image.yml` version [25, 108]: build-args add `LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=${{ inputs.version }}`;
   the check step adds `test "$(docker run --rm --entrypoint lunafold "$ref" version)" = "lunafold $VERSION"` (fails
   today: `lunafold 0.0.0-dev`).
4. install.sh upgrade [93]: add a deploy test if missing: a first `--dry-run` install with every setting, then a
   second run with only `--image <new>`: machine.env unchanged, compose.yaml holds the new image, no credential prompt.

## setup (setup/, .github/workflows/release.yml)

1. One Fly client [28, 106]: delete `src/io/fly-api.ts` and its tests, `flyMachineConfig`, `FLY_REGION_MULTIPLIERS`,
   `FLY_CAPACITY_STATUSES`, `chooseRegion`; import `createFlyProvider` and `isSetupProvider` from
   `../../../providers/src/index.ts` (esbuild bundles it; providers has no runtime dependencies). Flow: `orgs()` (`[]`
   → the existing `fly_token_not_org` error); app name persisted before `createApp` (`invalid_state` → next name, 5
   tries); `regions()` first = default; `createVolume` → `createMachine({region, size: "small", image:
   machineImage(ctx), env: {LUNAFOLD_ROUTER_URL}, volumeId})`; `machine_insufficient_capacity` → `deleteVolume`, offer
   the next region; adopt: `findApps(org)` (owner picks among several), `createFlyProvider({..., flyApp})`,
   `findMachine()`; `mintDeployToken({expiryHours: flyTokenExpiryHours})`. Tests run against a fake implementing
   `MachineProvider & MachineProviderSetup` or providers' fake Fly via `FlyProviderOptions.fetch`.
2. Image before secrets [92]: before any `setSecrets`, `findMachine()`; when `!sameImage(machineImage(ctx), m.image)`:
   stop (router `POST /v1/machine/stop` with the admin token; on `409 machine_busy` or an unreachable router
   `provider.stop({timeoutS: machineStopTimeoutS})`), then `updateImage(machineImage(ctx))`; then `setSecrets` and
   `updateForSecrets(version, machineImage(ctx))`. The "done" check compares the live image. Test (sec-supply
   scratch/recover-image.test.ts): fake machine with a foreign image + `init --recover` → `updateImage` before
   `setSecrets` and `updateForSecrets` with `image === digests.image.reference`.
3. Expected image var [39, 110]: `src/lib/wrangler-config.ts` writes `LUNAFOLD_MACHINE_IMAGE = machineImage(ctx)` for
   `fly` and `own`. Test: fresh-fly.test.ts and the own variant expect it equal to `digests.image.reference`.
4. Own machine through install.sh [14, 41, 107, 111]: `scripts/package-assets.mjs` copies `deploy/install.sh` to
   `assets/deploy/install.sh`; `src/lib/remote-script.ts` drops its install scripts. SSH stream: `LUNAFOLD_INSTALL_DEFER=1`,
   the packaged install.sh verbatim, `lunafold_install --image '<ref>' --env-stdin <<'LUNAFOLD_ENV'`, the KEY=VALUE
   lines (`LUNAFOLD_ROUTER_URL`, `LUNAFOLD_ENROLL_CODE`, one credential, `LUNAFOLD_AGENT_CREDENTIAL_SET_AT`),
   `LUNAFOLD_ENV`, to `ssh -T -- <host> sh -s`. One-liner: exactly machine.md §6 with `v<package version>` and the
   SHA-256 of the packaged install.sh; `--dev` prints scp instructions instead. Tests: the stream contains install.sh
   byte-exact and never `docker rm -f`; the one-liner holds the right hash and URL and no credential.
5. Own machine upgrade [93]: when `state.own.image` differs from `machineImage(ctx)`: SSH → stream install.sh +
   `lunafold_install --image '<ref>'` (no secrets); one-liner mode → print it with only `--image`, wait for the owner;
   record the new image. Test (sec-supply S-3): installed at 1.2.3, publish 1.2.4, `init` → SSH stream with
   `--image '…:1.2.4@sha256:…'` and `state.own.image` updated.
6. release.yml [50, 55, 71, 111]: line 93 drops `-tags lunafold_wire`; darwin builds add `-tags lunafold_tray`; the
   router build is `wrangler deploy --dry-run --outdir dist --define "LUNAFOLD_ROUTER_VERSION:\"$VERSION\""` followed
   by `grep -qF "\"$VERSION\"" dist/worker.js`; the pack check list adds `package/assets/deploy/install.sh`.

## e2e harness (integration step, e2e/)

1. Local provider server [16, 21, 82, 118] per machine.md §5: endpoints, error envelope, status rules, the runner's
   environment; the deployment bootstraps with `machine.provider: "fly"` under `LUNAFOLD_MACHINE_PROVIDER=local` and
   `LOCAL_PROVIDER_URL`. Test: start → runner `hello` → stop → `stopped`; `/resize` while running → `409
   invalid_state`; a runner exit 1 → `failed` with `lastExit.exitCode` 1.
2. Makefile targets `providers`, `machine`, `setup` as C1/C2 wrote them [29].

## Owner decisions

1. Make `ghcr.io/hazemdawahi/lunafold-machine` public after the first push.
2. npm trusted publisher for `lunafold` (first version by hand if npm requires an existing package).
3. Minimum macOS for the darwin binaries (13.0 until decided).
4. Keep or revoke the org token setup mints with flyctl (DECISIONS q11).
5. Login item for `lunafold tray` (not in v1 unless decided).
6. Keep offering Fly's Free plan (machines stop after 5 minutes without a card).
7. Run the first real Fly and own-host deploy to settle the open questions in decisions-machine.md.
