# Integration phase 2: setup (`setup/`, `.github/workflows/release.yml`)

Agent id: setup. Ports 18800-18899: none used. Scratch: `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/setup/`.
Status: DONE. No process left running, no Docker object created, nothing committed.

Baseline before any change: `cd setup && npm test` → tsc clean, 12 files, 160 tests passed.

## Final test results

- `cd setup && npm test` (`tsc -p tsconfig.json && vitest run`): tsc clean, **13 files, 187 tests passed**, 0 failed.
- `cd setup && npm run build`: `dist/cli.js` 199.7 kb; its only runtime imports are `node:*` and `uqr` (providers/
  and contracts/ts are bundled in). `node dist/cli.js --version` → `0.1.0`; `--help` prints the usage.
- `make setup` (repo root): same 13 files / 187 tests passed, then the build. Exit 0.

## Items

Machine worklist (worklist-machine.md, "setup"):

| Item | Status | Change | Test |
| --- | --- | --- | --- |
| M1 One Fly client | done | `src/io/fly.ts` wraps providers/ `createFlyProvider` + `isSetupProvider` (`SetupFly = MachineProvider & MachineProviderSetup`); `src/steps/fly.ts` rewritten on it: `orgs()` (`[]` → `fly_token_not_org`), app name persisted before `createApp` (`invalid_state` → next name, `DEFAULTS.setupFlyAppNameAttempts`), `regions()` first = default, `createVolume` → `createMachine({region, size: DEFAULT_SIZE, image, env: {LUNAFOLD_ROUTER_URL}, volumeId})`, `machine_insufficient_capacity` → `deleteVolume` + next region, adopt via `findApps` (owner picks) + `findMachine`, `mintDeployToken`. Deleted `src/io/fly-api.ts`, `src/lib/region.ts`, `idempotencyKey`, `appIdempotencyKey` and the duplicated constants. | unit `http-clients.test.ts` "builds the provider with the org token, app, machine and fetch, with its setup members"; failures "no capacity in the region…", "an app name owned by someone else gets a new name", "the first region regions() lists is the default", "refuses an app-scoped Fly token before creating anything", "a second Mac taking over a Fly deployment adopts its app (owner picks) and machine; nothing new is created"; `contract-defaults.test.ts` "setupFlyAppNameAttempts…". Fake: `test/helpers/fake-fly.ts` implements the provider semantics. |
| M2 Image before secrets | done | `flySecrets`/`flyResources`: `findMachine()` first; `!sameImage` → stop (router `POST /v1/machine/stop` with the admin token, else/after `machine_busy` or an unreachable router `fly.stop({timeoutS: machineStopTimeoutS})`, wait stopped) → `updateImage`; then `setSecrets` → `updateForSecrets(version, image)`. The done check reads the live image. | fresh-fly "a machine whose image was swapped gets the pinned image back before anything else (SEC-12)", "is idempotent on re-run…; the live machine is read"; failures "init --recover puts the pinned image back before the new secrets reach the machine (S-2)", "a router that answers machine_busy…". |
| M3 Expected image var | done | `src/lib/wrangler-config.ts`: `LUNAFOLD_MACHINE_IMAGE = machineImage(ctx)` for `fly` and `own`. | `wrangler-config.test.ts` "LUNAFOLD_MACHINE_IMAGE: the pinned reference for fly and own, absent without a machine (SEC-12)"; fresh-fly "creates every output of config.md §7"; variants own tests. |
| M4 Own machine through install.sh | done | `scripts/package-assets.mjs` packs `deploy/install.sh` as `assets/deploy/install.sh`; `src/lib/remote-script.ts` (own scripts dropped): SSH stream `LUNAFOLD_INSTALL_DEFER=1` + install.sh verbatim + `lunafold_install --image '<ref>' --env-stdin <<'LUNAFOLD_ENV'` … `LUNAFOLD_ENV`; one-liner exactly machine.md §6 (`v<version>`, SHA-256 of the packaged install.sh); `--dev` prints scp + hash-check instructions. Values install.sh would refuse are refused first. | `lib.test.ts` describe "own machine through install.sh (machine.md §6)" (byte-exact stream, refusals, exact one-liner, dev instructions, the real install.sh run under `sh -s` with a stub docker: 0600 env file, no `docker rm -f`; one-liner run with a curl stub: right hash runs, wrong hash runs nothing); variants "over SSH: …", "with the one-liner: …", "dev mode with an own machine prints copy instructions…"; scripts "package-assets…" tests. |
| M5 Own machine upgrade | done | `src/steps/own-machine.ts` `upgradeOwnMachine`: `state.own.image !== machineImage(ctx)` → SSH stream with only `--image`, or the one-liner with only `--image` + wait; records the image. | variants "a new release updates the machine over SSH with only --image, no secrets (S-3)", "a new release prints the update one-liner with only --image and waits for the owner". |
| M6 release.yml | done | No `lunafold_wire`; matrix `tags` (darwin `lunafold_tray`), `go build -trimpath -tags "$TAGS"`; router `wrangler deploy --dry-run --outdir dist --define "LUNAFOLD_ROUTER_VERSION:\"$VERSION\""` + `grep -qF "\"$VERSION\"" dist/index.js`; `npm pkg set version="$VERSION"`; pack list adds `package/assets/deploy/install.sh`. Deviation: the worklist says `dist/worker.js`; wrangler names the output after `main` (`src/index.ts` → `entryNames: parse(entry).name`, wrangler 4.175.0 `bundleWorker`), so it is `dist/index.js` (router worklist S3: `dist/<main>.js`); package-assets copies it to `assets/router/worker.js`. | scripts "builds the binaries without lunafold_wire…", "defines the router version in the bundle and checks it", "sets the package version from the tag and checks install.sh is packed", "npm pack packs every file the pack step checks for, the shrinkwrap included". |

Router worklist (worklist-router.md, "setup"):

| Item | Status | Change | Test |
| --- | --- | --- | --- |
| S1 Recovery re-tokens the machine device | done | `src/steps/bootstrap.ts` `recoverDeployment` (Fly): `listDevices` → unrevoked `kind: machine` → `rotateDeviceToken` → Fly secret; `createDevice` only when none. FakeRouter: 409 `already_exists` for a second machine device, `rotate-token`. | failures "a Keychain failure after bootstrap is repaired on the re-run through recovery" (one machine device, same id, secret = rotated token), "a second Mac taking over a Fly deployment…" (secret = live machine token); `http-clients.test.ts` "health version, device list and machine token rotation…". |
| S2 `LUNAFOLD_MACHINE_IMAGE` | done | = M3. | = M3. |
| S3 Version in the bundle | done | release.yml define + grep (M6); `src/steps/deploy.ts` `checkRouterVersion` after bootstrap/recovery: `/v1/health` `version` with the admin token vs the package version, polled for `setupRouterHealthWaitMs`, then `router_version_mismatch`. | failures "stops when the router keeps reporting another version than the one setup deployed (C2-16)"; scripts "defines the router version in the bundle and checks it". |
| S4 Contract names for setup limits | done | `DEFAULTS.setupRouterHealthWaitMs`, `setupHttpAttempts`, `setupHttpTimeoutMs`, `setupArchiveMaxBytes`, `setupFlyAppNameAttempts`, `cliPollIntervalMs` replace the local constants. | `contract-defaults.test.ts` (mocks DEFAULTS with other values; 6 tests: attempts, request + download timeout, health wait, archive limit, app-name attempts, passkey poll); `lib.test.ts` retry tests. |
| S5 Passkey deletion with the recovery token | done | `reviewPasskeys` and its fallback kept; FakeRouter follows the router rule (recovery admin token only, `force=1` for the last, 403 otherwise). | failures "recovery deletes a stranger's passkey with its recovery admin token, then shows a new setup link (S-1)", "prints what to delete when the router does not let an admin token delete passkeys". |

Device worklist: no setup items. Harness (harness.md "Needs from components"): "machine, web, setup: no needs".

Security (security-supply.md), each confirmed on the old code first with a failing test (scratch `confirm/`):

| Finding | Status | Test |
| --- | --- | --- |
| S-1 stranger's passkey survives recovery | fixed (S5 + fake follows the router rule) | failures "recovery deletes a stranger's passkey… (S-1)" and the fallback test. |
| S-2 image never enforced, recovery hands secrets to a swapped image | fixed (M2, M3) | failures "init --recover puts the pinned image back… (S-2)"; fresh-fly swapped-image test. |
| S-3 own machine never updated | fixed (M5) | variants "(S-3)" and the one-liner upgrade test. |
| S-4 keyring mitigation does nothing on macOS | fixed in setup's behavior and texts: sign-in and migration texts say the store's key is in the login keychain readable by any program running as the owner; at the end setup asks about a pre-existing login too (default stay, says who can read it) and about its own login (default sign out). | variants "asks about a wrangler login that existed before setup, says who can read it, and signs out on no (S-4)", "tells the owner when wrangler moved their own plaintext login…", "keeps the wrangler login when the owner asks to stay signed in". |

Also done in this phase: the own-machine uninstall text uses `docker compose … down` / `docker stop -t 30` (never `docker rm -f`): failures "own machine: the teardown stops the container with its grace period, never docker rm -f".

## Wiring check

- **lunafold CLI** (app/internal/runtime/cli): setup runs `keychain set device-token` (token on stdin without a newline; `secret()` accepts EOF after a value), `hooks install`, `hooks uninstall`, `doctor` (exit code only, output to the terminal) and the LaunchAgent runs `daemon`. All exist with those arguments. `lunafold setup` now exists and runs `npx --yes lunafold@<version> init <args>`, which matches setup's CLI. Nothing requested.
- **Packaging against real builds** (scratch `wiring/`, script `tools/wiring.sh`):
  - router/web copied and built for real (`npm ci --ignore-scripts && npm run build`, check-build ok): 24 files with `index.html` and `_headers`.
  - Router bundle: not made with `wrangler deploy --dry-run`, because the safety rules forbid running wrangler deploy. `tools/bundle-router.mjs` runs esbuild 0.28.2 (wrangler 4.175.0's own) with wrangler's `bundleWorker` options read from its source (entryNames from main, esm, es2024, workerd/worker/browser conditions, keepNames, source map, NODE_ENV production, the define). Output `dist/index.js` + `index.js.map`; `grep -qF '"1.2.3"' dist/index.js` passes (`ROUTER_VERSION = true ? "1.2.3" : "0.0.0-dev"`). The README.md wrangler adds with `--outdir` (wrangler source `buildWorker`) is accepted by package-assets (unit test). release.yml runs the real command.
  - `package-assets.mjs --router-dist … --web-dist … --out …`: worker.js, web and install.sh byte-identical to their sources.
  - `npm pack --dry-run` (after `npm pkg set version=1.2.3` and `npm shrinkwrap`, as the release does): **found that `npm-shrinkwrap.json` was not packed** (npm 10.9.4 and 11.7.0: npm-packlist has no rule for it, so a `files` list must name it); the release's pack check would have failed. Fixed: `files` adds `npm-shrinkwrap.json`; test "npm pack packs every file the pack step checks for, the shrinkwrap included" (fails without the fix). Now 29 entries: `package.json`, `npm-shrinkwrap.json`, `dist/cli.js`, `assets/router/worker.js`, 24 web files, `assets/deploy/install.sh`; no tests, sources, maps or env files. `release-digests.json` comes from the digests job.
- **Duplicate Fly client and install script**: resolved (M1, M4).

## Behavior changes to know

- A Fly re-run asks for the Fly org token every time: the done check reads the live machine (S-2), and setup never stores that token.
- The router version check needs an admin token, so it runs after bootstrap or recovery in the same run.

## Requests to other areas

1. **contracts (config.md, "Cloudflare credential" bullet, SEC-14):** S-4 showed the keyring store does not protect the login from same-user programs on macOS. Replace "if setup ran `wrangler login` itself, it ends with `wrangler logout` unless the owner chooses to stay logged in;" with: "on macOS the store's key is in the login keychain, readable without a prompt by any program running as the owner (security-supply S-4), so at the end setup asks whether to stay signed in, for a login it made (default: `wrangler logout`) and for one that existed before (default: stay), and says who can read it;".
2. **machine (providers/src/local.ts:67, providers/src/fly/provider.ts:83):** the default fetch is typed `(input: RequestInfo | URL, …)`, a DOM-lib name that setup's tsc (lib es2023 + @types/node) lacks when it type-checks the imported source; setup carries `setup/src/request-info.d.ts` for it. Change both to `(input: string | URL | Request, init?: RequestInit)`; setup then deletes the shim.
3. **contracts (machine.md §6 one-liner), low:** on a hash mismatch the one-liner prints nothing and exits 0 (the status is `rm`'s). Proposed form: `f=$(mktemp) && curl -fsSL <url> -o "$f" && if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "<sha256>" ]; then sh "$f" <args>; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`. Setup's `oneLiner` follows once the contract changes.
4. **sec-supply (security-supply.md "Checked and sound", npm package):** the shrinkwrap was not in the package before this phase (see Wiring); fixed in setup/package.json.

## Contract changes beyond phase 1 that setup now uses

- contracts/ts `machine-provider.ts`: `MachineProviderSetup` (orgs, regions, findApps, createApp, createVolume, deleteVolume, createMachine, findMachine, updateImage, setSecrets, `updateForSecrets(version, image)`, mintDeployToken), `SetupMachine`, `sameImage`, `MACHINE_IMAGE_REF`, `FLY_SIZES`/`DEFAULT_SIZE`, `ProviderError.retryAfterMs`; providers/ `createFlyProvider`/`isSetupProvider`.
- `DEFAULTS.setupRouterHealthWaitMs`, `setupHttpAttempts`, `setupHttpTimeoutMs`, `setupArchiveMaxBytes`, `setupFlyAppNameAttempts`, `cliPollIntervalMs`.
- machine.md §3.3 (image before secrets, stop through the router) and §6 (install.sh stream, one-liner, upgrade with only `--image`).
- config.md §4: `LUNAFOLD_MACHINE_IMAGE` for fly and own; the router bundle's `--define LUNAFOLD_ROUTER_VERSION`.
- Router API: `GET /v1/devices`, `POST /v1/devices/{id}/rotate-token`, 409 for a second machine device, passkey deletion only with a recovery admin token (`force=1` for the last), `/v1/health` `version` with a credential.

Setup made no contract change itself.

## Owner decisions (unchanged, not setup's to make)

- Keep or revoke the Fly org token setup mints with flyctl (DECISIONS q11).
