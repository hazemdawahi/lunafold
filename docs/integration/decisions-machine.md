# Decisions: machine domain (settle-machine)

Status: done (phase 1). Owner of this file and of worklist-machine.md: settle-machine.

Scope: C1 and C2 (all sections); the machine, provider, runner, release and setup items of A3 and B1; A2 #28;
security-supply.md (sec-supply) S-1 to S-4 and its open items; the seam audit below. Code changes: worklist-machine.md.

Counts: 108 rows (ids are not contiguous; an item named by several reports has one row): C1 35, C2 30, A3 10, B1 6,
A2 1, sec-supply 3, seam audit 23. Settled here: 96; handed to the owner of the contract file (marked "→ settle-router"):
6; owner decisions or first-deploy measurements: 6. Exact text for other contract files: "Changes needed" below.

Contract files changed (mine): contracts/machine.md (rewritten, section numbers kept), contracts/architecture.md (§1,
§4.1, §4.2, §5.9), contracts/README.md (§5, §6.3, §6.4, §6.7, §6.8), contracts/schema/machine.json (ProviderStatus.image
description), contracts/examples/machine/ProviderStatus.json, ProviderStatus.own.json (new), SizeOption.unavailable.json,
contracts/ts/src/machine-provider.ts (+ test/machine-provider.test.ts), app/internal/contract/machine.go (+ machine_test.go).
`make contracts-go` and `make contracts-ts` pass.

## Decisions

| # | Source | Item | Decision | Contract change |
|---|---|---|---|---|
| 1 | C1 #1, B1 #2, B1 open q 2 | no `ProviderConfig` field for `LOCAL_PROVIDER_URL` | contract field `ProviderConfig.localProviderUrl` (C1's name); providers drop `LunafoldProviderConfig`; router passes `env.LOCAL_PROVIDER_URL` | machine-provider.ts `ProviderConfig`, `CreateProvider` doc; machine.md §2, §4 (config.md row already matches) |
| 2 | C1 #2 | no `machine_always_on`/`not_supported` provider codes | keep: for kind `own` the router answers `409 machine_always_on` and `501 not_supported` itself and never calls start/stop/resize; `OwnProvider.stop/resize` throw `invalid_state` as a guard | machine.md §4, §6 |
| 3 | C1 #3 | npm refuses `/dev/null` as both configs | every npm call on the machine passes `--userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc`; Go `contract.MachineEmptyNpmrc`, `contract.MachineNpmConfigArgs()` | machine.go + machine_test.go; machine.md §1.1, §1.2, §1.7; agents.md §5 → settle-device (text below) |
| 4 | C1 #4 | Claude Code by `npm install -g` vs SEC-13 | keep C1: `npm ci --ignore-scripts` from a lockfile, then only `install.cjs`, symlink `/usr/local/bin/claude` | machine.md §1.1 |
| 5 | C1 #5 | binary from a Go stage or the context | keep both (`LUNAFOLD_BINARY=source` for releases, `context` default for local builds) | machine.md §1.1 |
| 6 | C1 #6 | how the digest reaches `release-digests.json` | `image.yml` is reusable only (outputs `digest`, `reference`); `release.yml` is the only writer, through `setup/scripts/write-release-digests.mjs` | machine.md §1.1; architecture.md §4.2 |
| 7 | C1 #7, sec-supply open item 1 | nobody locks `/.fly` | the runner sets `/.fly` root:root 0700 at start when it exists (A3) | machine.md §1.2, §1.5 |
| 8 | C1 #8 | a Fly volume starts empty | the runner recreates the `/data` layout with owner and mode at every start, before reading `/data`; adds `npm-global` (luna 0755); `cache` becomes root 0700 | machine.md §1.2 table |
| 9 | C1 #9 | `PATH` and `npm-global/bin` | keep: image `PATH` root-only; agents and the tool setup get `:<LUNAFOLD_DATA>/npm-global/bin` appended (A2 `AgentEnv`), never the runner; `/usr/local/lib/node` symlink kept | machine.md §1.1, §1.2; agents.md §2.2 → settle-device |
| 10 | C1 #10 | no "recommended region" | keep: nearest first, first = default | machine-provider.ts `regions` doc; machine.md §3.3 |
| 11 | C1 #11 | capacity in 409 host phrases | keep | machine.md §3.4 |
| 12 | C1 #12 | 408 wait timeouts; deadlines | keep: 408 = wait timeout, every request abandoned at its operation's deadline | machine.md §3.2, §3.4 |
| 13 | C1 #13 | npm 10 lockfiles lack `libc` | keep: lockfiles written by the image's npm major | machine.md §1.1 |
| 14 | C1 #14 | secrets after `sh -s` stdin | keep C1: `LUNAFOLD_INSTALL_DEFER=1` + install.sh + heredoc; setup streams the packaged install.sh | machine.md §6 |
| 15 | C1 #15 | no `compute` hint for volumes | keep | machine.md §3.3 |
| 16 | C1 #16 | stop that never stops; local `/stop` body | keep: `provider_error`; local `/stop` has no body | machine.md §3.4, §5 |
| 17 | C1 #17 | BuildKit `COPY --chmod` parent dirs | note only | none |
| 18 | C1 #18 | compose cannot hold the digest | keep `${LUNAFOLD_IMAGE:?…}`; install.sh writes the literal reference | machine.md §6 |
| 19 | C1 #19 | `machine.env` location | keep `$HOME/.lunafold` (`--dir`), also `agent auth set --ssh`'s default | machine.md §6 |
| 20 | C1 #20 | `FLY_PLAN` unset | `paid` | machine-provider.ts `flyPlan` doc; machine.md §3.3 |
| 21 | C1 #21 | local `starting`/`stopping` answers | keep: follow with `GET /status` at 1/`flyActionRateLimitPerS` until the deadline | machine.md §5 |
| 22 | C1 #22 | rate-limit waits vs deadlines | keep: never past the deadline → `provider_rate_limited` + `retryAfterMs` | machine.md §3.1 |
| 23 | C1 #23 | `--name` and compose project names | keep: lowercase letters, digits, `_`, `-` | machine.md §6 |
| 24 | C1 note 1 | static binaries in `machine/dist` | keep (local builds and tests) | none |
| 25 | C1 note 2, sec-supply open item 2 | version inside the image's binary | `image.yml` passes `LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=<version>` and checks `lunafold version` | machine.md §1.1; architecture.md §4.2 |
| 26 | C1 note 3 | what the image expects of the runner | adopted as contract (root, not dumpable, layout, `/.fly`, health, logs) | machine.md §1.2–§1.8 |
| 27 | C1 note 4 | `release.yml` ↔ `image.yml` wiring | keep: job `image` uses `image.yml`; the digests job reads `needs.image.outputs.digest` | architecture.md §4.2 |
| 28 | C1 note 5, C2 #4 | two Fly clients, two installers | providers/ `FlyProvider` is the only Fly client (setup uses `createFlyProvider`); `deploy/install.sh` the only installer (packaged by setup). setup deletes `src/io/fly-api.ts`, `flyMachineConfig`, `FLY_REGION_MULTIPLIERS`, `FLY_CAPACITY_STATUSES`, `chooseRegion` and its install scripts | machine-provider.ts `MachineProviderSetup` (+`findApps`, `deleteVolume`, `findMachine`, `updateImage`, `SetupMachine`; `updateForSecrets(version, image)`); machine.md §2, §3.3, §6; architecture.md §1, §4.1; README §5, §6.7, §6.8 |
| 29 | C1 note 6, C2 note 4 | Makefile targets `providers`, `machine`, `setup` | adopt as the reports wrote them (Makefile: integration/ci) | none |
| 30 | C1 note 7 | `LUNAFOLD_TEST_PREFIX` | keep (test only) | none |
| 31 | C1 note 8 | `destroy()` loses data | setup calls it only after explicit owner confirmation; uninstall prints commands | machine-provider.ts doc; machine.md §3.3 |
| 32 | C1 open q 1 | Fly cold start vs `machineStartTimeoutMs` | open: measured at the first real deploy (owner; DECISIONS q12) | none |
| 33 | C1 open q 2 | Fly and the attested OCI index | open: checked at the first real Fly deploy | none |
| 34 | C1 open q 3 | manual rebuild moves `:<version>` | keep; published digests are never deleted from GHCR | machine.md §1.1 |
| 35 | C1 verification | GHCR package public | owner action (one-time) | machine.md §1.1 |
| 36 | C2 #1 | `find_additional_modules: false` | adopt; config.md template already has it (settle-router) and setup writes it | none (config.md: settle-router) |
| 37 | C2 #2 | `release-digests.json` format and writers | C2's format (`schemaVersion` 1) and one writer (release job); defined in prose, not a JSON Schema (a new root definition needs a Go conformance registry entry outside my files) | architecture.md §4.2 |
| 38 | C2 #3, sec-supply S-1 | recovery cannot delete a stranger's passkey | → settle-router (auth.md): recommended text below; without it recovery cannot remove an attacker's passkey | none here |
| 39 | C2 #5, C2 open q 2, B1 #1, B1 open q 1 | no var for the expected image | B1's optional var `LUNAFOLD_MACHINE_IMAGE`, set by setup for `fly` and `own` (config.md row by settle-router); the router compares with `sameImage` (digest equality) at each runner `hello`; `security_event {event: "machine_image_mismatch"}` | machine-provider.ts `MACHINE_IMAGE_REF`, `imageDigestOf`, `sameImage` + tests; examples ProviderStatus(.own).json; machine.json description; machine.md §1.1, §4 |
| 40 | C2 #6 | `settings.machineRegion` | keep: setup sets `FLY_REGION`, the router seeds `machineRegion` from it | machine.md §3.3 |
| 41 | C2 #7 | install script interface | `deploy/install.sh` options and layout are the interface; setup's own script (`docker rm -f`, no compose) goes | machine.md §6 |
| 42 | C2 #8 | numbers the contract does not give | setup-private constants stay; "release.yml waits 60 min" is gone (image.yml is called); macOS minimum → owner | none |
| 43 | C2 #9, C2 still-missing 2 | CLI behaviour setup relies on | verified in app/cmd/lunafold: `keychain set device-token` (stdin, newline optional), `hooks install/uninstall`, `doctor` exit 1/2, `version` → `lunafold <v>`, `-X main.version`; `-tags lunafold_wire` goes (A3) | architecture.md §4.2 |
| 44 | C2 #10 | re-enrollment precedence | stored token → `LUNAFOLD_MACHINE_TOKEN` → `LUNAFOLD_ENROLL_CODE`, moving on `401`/`4401` (A3's code) | machine.md §1.4 |
| 45 | C2 #11 | keyring value | `true` (config.md already says so, settle-router) | none |
| 46 | C2 #12 | launchd `PATH` | C2's choice (config.md §7 already says so, settle-router) | none |
| 47 | C2 #13 | orphaned deploy token | keep; documented | machine.md §3.1 |
| 48 | C2 #14 | no first-sync progress | keep (`lunafold doctor` at the end; not a MUST) | none |
| 49 | C2 #15 | unknown config fields | → settle-router (config.md §1); C2's "keep unknown fields" matches README §2 | none here |
| 50 | C2 #16 | router version | `wrangler deploy --dry-run --outdir dist --define 'LUNAFOLD_ROUTER_VERSION:"<v>"'`; router falls back to `0.0.0-dev` | architecture.md §4.2 |
| 51 | C2 #17 | keyring migration | config.md §4 already covers it (settle-router) | none |
| 52 | C2 #18 | `409 machine_busy` on stop | keep C2: then `provider.stop()` (SIGTERM; the runner hands turns back) | machine.md §3.3 |
| 53 | C2 #19 | org token left valid | owner decision (DECISIONS q11) | none |
| 54 | C2 note 1 | package build | keep + `--define` + `assets/deploy/install.sh` + pack check | architecture.md §4.2 |
| 55 | C2 note 2 | release.yml jobs | keep; no `lunafold_wire` tag; darwin builds add `-tags lunafold_tray` | architecture.md §4.2 |
| 56 | C2 note 3, C2 open q 1 | npm trusted publisher, GHCR access | owner actions | none |
| 57 | C2 note 5 | Worker vars | plus `LUNAFOLD_MACHINE_IMAGE` (row 39) | none |
| 58 | C2 note 6 | router endpoints setup calls | `POST /v1/machine/stop` (admin token) before image and secrets updates; the rest → settle-router | machine.md §3.3 |
| 59 | C2 note 7 | machine environment | matches | none |
| 60 | C2 note 8 | environment read by setup | keep | none |
| 61 | C2 note 9 | laptop files | → settle-router (config.md §7) | none |
| 62 | C2 open q 3 | minimum macOS | owner decision; 13.0 until then | none |
| 63 | C2 still-missing 1 | COULD `registry.fly.io` push | not in v1 | none |
| 64 | C2 still-missing 3 | `history.replaceState` | B2 (settle-router) | none |
| 65 | C2 still-missing 4 | `init --dry-run` never run | the E2E harness runs it with temporary HOME and fake tools, never against the owner's login | none |
| 71 | A3 note 1, sec-supply open item 2 | `lunafold_wire` build tag | remove it (delete `wire_stub.go`, the build line of `wire.go`); release.yml drops `-tags lunafold_wire`; the image's binary is then wired too | none |
| 72 | A3 note 2 | version ldflags | `-X main.version=<v>` everywhere | architecture.md §4.2 |
| 73 | A3 note 3 | tray build tag | darwin release builds add `-tags lunafold_tray`; launching it at login → owner | none |
| 74 | A3 note 5 | runner environment | matches; `HOME` required for `local` | machine.md §1.4 |
| 75 | A3 note 6, A3 #6 | local provider layout | keep: `$HOME`, `<LUNAFOLD_DATA>/work/<davName>`, own uid | machine.md §1.3, §5 |
| 76 | A3 note 7 | token rotation after enrollment or env start | keep (route: settle-router) | machine.md §1.4 |
| 77 | A3 note 8, A3 #17 | `agent auth set` flags, `--ssh`, `--now` | keep flags; `--now` runs `docker compose … up -d --force-recreate`; with no compose on the host → error naming `lunafold setup` | machine.md §6 |
| 78 | A3 #5 | IM-11 profile at first hello | keep | machine.md §1.3 |
| 79 | A3 open q 1 | laptop rotating machine tokens | → settle-router (auth.md §11) | none |
| 80 | A3 open q 2 | tool setup has no seam in the runner | `contract.ToolSetup` (seams.go) exists; the runner calls it once per start in the background after the first `SyncConfig`, never with `LUNAFOLD_ACP_AGENT_COMMAND`; seams.go comment and agents.md §5 → settle-device | machine.md §1.5 |
| 81 | B1 #15 | enrollment reuses the machine device | keep | machine.md §1.4 |
| 82 | B1 #24 | lifecycle kind from `LUNAFOLD_MACHINE_PROVIDER` | keep; E2E bootstraps with `machine.provider: "fly"` | machine.md §4, §5 |
| 83 | B1 note "Provider" | factory not wired | `setProviderFactory(createProvider)` from providers/; cache key adds `FLY_PLAN`, `LOCAL_PROVIDER_URL` | machine.md §4 |
| 84 | B1 note "Env" | typed env | keep | none |
| 85 | B1 note "Tests" | miniflare bindings | keep | none |
| 86 | B1 note "Dev" | `wrangler.json` provider `none` | keep for dev; E2E sets `local` + `LOCAL_PROVIDER_URL` | none |
| 91 | A2 #28 | tool setup prefix and user | keep `npm_config_prefix`; its environment is fixed (row 104) | machine.md §1.2 |
| 92 | sec-supply S-2 | image not enforced after creation; recovery gives secrets to a swapped image | setup reads the live machine before any secrets change; not `sameImage` → stop, `updateImage`; `updateForSecrets(version, image)` sets image and `min_secrets_version` in one update; "done" check uses the live image; plus row 39 | machine-provider.ts `updateForSecrets`; machine.md §3.3 |
| 93 | sec-supply S-3 | own machine never updated | setup re-runs install.sh with only `--image` (SSH, no secrets; or the printed one-liner) and records the image | machine.md §6 |
| 94 | sec-supply S-4 | keyring useless on macOS | → settle-router (config.md §4) | none here |
| 98 | seam audit | router compares images with `!==` | `sameImage` (row 39) | machine-provider.ts |
| 99 | seam audit | runner npm flags (`runner/claude.go:171`) and A2's (`tooling.go:182`) use `/dev/null` twice | `contract.MachineNpmConfigArgs()` (row 3) | machine.go |
| 100 | seam audit | `makeDataDirs` lacks `npm-global`, `cache` 0755 | row 8 | machine.md §1.2 |
| 101 | seam audit | runner never calls `ToolSetup` | row 80 | machine.md §1.5 |
| 102 | seam audit | runner aligns Claude Code under `LUNAFOLD_ACP_AGENT_COMMAND` (E2E would `npm install`) | skip alignment and tool setup while it is set | machine.md §1.4, §1.7 |
| 103 | seam audit | agents' `PATH` lacks `npm-global/bin` | row 9 | machine.md §1.2 |
| 104 | seam audit | A2 runs npm as `luna` with the runner's environment (`HOME=/root`, the credential) | environment: `PATH` + `npm-global/bin`, `HOME=/home/luna`, `npm_config_prefix`, `npm_config_cache=/home/luna/.npm`, no credential, no `LUNAFOLD_*` | machine.md §1.2 |
| 105 | seam audit | providers `orgs()` counts app-scoped token entries | only entries without non-empty `apps` (research fly.md §1: `apps?` if app-restricted) | machine-provider.ts `orgs` doc |
| 106 | seam audit | setup's machine config differs from `machineCreateBody` (metadata) | only providers/ builds the body; `metadata.lunafold_version` = image tag | machine.md §3.3 |
| 107 | seam audit | setup's own-machine script uses `docker rm -f`, no compose (breaks `agent auth set --ssh --now`) | row 41 | machine.md §6 |
| 108 | seam audit | `image.yml` sets no version | row 25 | — |
| 109 | seam audit | `ROUTER_VERSION = "0.1.0"` hard-coded (`router/src/control/app.ts:58`) | row 50 | — |
| 110 | seam audit | setup sets no `LUNAFOLD_MACHINE_IMAGE` | row 39 | — |
| 111 | seam audit | pack check lacks `assets/deploy/install.sh` | add it; `package-assets.mjs` copies `deploy/install.sh` | architecture.md §4.2 |
| 112 | seam audit | `lunafold setup` named by modes.md §8, `CAPACITY_FIX`, doctor fixes, web texts, but no such command | add `lunafold setup [args]` = `npx --yes lunafold@<binary version> init [args]`; dev build → exit 2 | architecture.md §4.2; machine.md §3.5 |
| 113 | seam audit | example `SizeOption.unavailable` reason ≠ `FLY_PAID_PLAN_REASON` | example fixed, test added | examples/machine |
| 114 | seam audit | example image without digest; no own-machine example | fixed; `ProviderStatus.own.json` added | examples/machine |
| 115 | seam audit | router provider cache key ignores plan and local URL | row 83 | — |
| 116 | seam audit | `FakeMachineProvider` cannot script an image | field `image` | machine-provider.ts + test |
| 117 | seam audit | runner `/.fly` and `/data` owners not reset | rows 7, 8 | — |
| 118 | seam audit | local provider server unspecified (errors, runner env, bootstrap) | specified | machine.md §5 |
| 119 | seam audit | `agent auth set --ssh` relies on compose; install.sh may fall back to `docker run` | row 77 | machine.md §6 |
| 120 | seam audit | tool setup timing: seams.go "before it reports capabilities ready" vs a 15-minute script and a 90 s start budget | background, never delays `hello` or grants (row 80) | machine.md §1.5 |

## Changes needed in other contract files

settle-device (agents.md, app/internal/contract/seams.go):

1. agents.md §5, SHOULD row, replace `--userconfig /dev/null --globalconfig /dev/null <name>@<version>` into
   `/data/npm-global` (on `PATH`) with: `--userconfig /dev/null --globalconfig /opt/lunafold/empty.npmrc
   <name>@<version>` (Go `contract.MachineNpmConfigArgs()`; npm refuses one file for both) into
   `<LUNAFOLD_DATA>/npm-global` (`npm_config_prefix`; agents get its `bin` at the end of `PATH`, machine.md §1.2), with
   `HOME=/home/luna`, `npm_config_cache=/home/luna/.npm` and no agent credential in its environment.
2. agents.md §5, last sentence, replace "The setup script runs after the first config sync and before the runner
   reports `hello` capabilities ready." with "The runner runs the tool setup once per start, in the background after
   the first config sync (machine.md §1.5): it never delays `hello` or grants, and it is skipped while
   `LUNAFOLD_ACP_AGENT_COMMAND` is set."
3. agents.md §2.2, **Machine** bullet, append: "`PATH` is the runner's `PATH` followed by
   `:<LUNAFOLD_DATA>/npm-global/bin` (machine.md §1.2)." and in "Never set" bullet change "(machine.md §1.2)" after
   managed-settings.json to "(machine.md §1.1)".
4. seams.go `ToolSetup` comment, replace "the runner calls SetupTools once after the first AgentStateSync.SyncConfig
   and before it reports capabilities ready" with "the runner calls SetupTools once per start, in the background after
   the first AgentStateSync.SyncConfig (machine.md §1.5), never while LUNAFOLD_ACP_AGENT_COMMAND is set".

settle-router (files-api.md, auth.md, config.md):

5. files-api.md §3.2, `security_event` description, after "was created, approved or rotated, auth.md §11" insert
   "; or the machine runs another image than setup recorded: details `{event: "machine_image_mismatch", expected,
   actual}`, machine.md §1.1".
6. config.md §4, `LUNAFOLD_MACHINE_IMAGE` row, append: "Compared by digest (`sameImage`,
   contracts/ts/src/machine-provider.ts); an own machine reports no image, so nothing is compared for it."
7. auth.md §4.2 scope matrix and §6 (C2 #3, sec-supply S-1), recommended: "The admin token that `POST /v1/bootstrap
   {recover: true}` returns may delete passkeys (`DELETE /v1/passkeys/{id}`, no step-up) for its lifetime
   (`adminTokenTtlMs`); other admin tokens may not." and in §6 "deletes every one the owner does not re-confirm" →
   "deletes, with the recovery admin token, every one the owner does not re-confirm".
8. config.md §4 "Cloudflare credential" (sec-supply S-4): settle-router decides; setup code follows config.md.

## Open questions (unverified; answered by the owner's first real deploy, which agents may not run)

- Fly cold start on a fresh host against `machineStartTimeoutMs` (DECISIONS q12).
- Whether Fly pulls the attested OCI index by `:<version>@sha256:<index>`.
- Whether `GET /machines/{id}` echoes `config.image` with its digest; if it drops it, every `hello` raises
  `machine_image_mismatch` (fails closed) and the comparison must move to `image_ref.digest`.
- What uid 1000 could reach through `/.fly/api` on real Fly (DECISIONS q26); locked anyway (row 7).
- Which macaroon actions the attenuated Worker token needs (SHOULD, machine.md §3.1).

## Owner decisions

1. Make `ghcr.io/hazemdawahi/lunafold-machine` public after the first push (Fly cannot pull private images).
2. Add the npm trusted publisher for `lunafold` (GitHub Actions, `hazemdawahi/lunafold`, `release.yml`, environment
   `npm`); if npm needs an existing package, publish the first version by hand.
3. Minimum macOS for the darwin binaries (`MACOSX_DEPLOYMENT_TARGET`, 13.0 until decided).
4. The org token setup mints with flyctl (`lunafold-setup`, 8760 h): keep it (today) or have setup revoke it at the end
   (DECISIONS q11).
5. Whether setup installs a login item for `lunafold tray` (not in v1 unless decided).
6. Whether Fly's Free plan stays offered (setup warns that Fly stops machines after 5 minutes without a card).
7. Run the first real deploy (Fly and an own host) to answer the open questions above.
