# Integration phase 2: machine (C1: `machine/`, `providers/`, `deploy/`, `.github/workflows/image.yml`)

Agent id: machine. Ports 18700-18799: none used, no server started. Docker names `lunafold-int-machine-*`, all
removed at the end. Scratch: `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/machine/`.

Status (2026-12-17): DONE for phase 2. Every worklist, harness and security item in these paths is done or handed
over below. The image is tested with the stand-in runner; phase 3 builds it with the real binary (section "Phase 3").

## Items

### worklist-machine.md, machine

1. **Config type: done.** `createProvider(config: ProviderConfig)`; `LunafoldProviderConfig` deleted
   (`providers/src/index.ts`). Tests: own-local.test.ts "is the contract's CreateProvider and builds each kind"
   (`{kind: "local"}` → TypeError, with `localProviderUrl` → `LocalProvider`); a `@ts-expect-error` import of
   `LunafoldProviderConfig` in own-local.test.ts makes `tsc` fail (TS2578) if the type comes back.
2. **`MachineProviderSetup` members on `FlyProvider`: done** (`src/fly/provider.ts`, `src/fly/setup.ts`; fake Fly
   gained `GET /apps` with `org_slug`, `limit` 1–5000, `cursor`, app-scoped tokens). Tests in fly-setup.test.ts:
   - `findApps`: "lists the organization's lunafold- apps across pages" (5001 apps, two pages, `limit=5000` as fly-go's
     ListApps), "refuses a repeated page cursor and a malformed answer";
   - `deleteVolume`: "deletes a volume of the app; one already gone is success", "needs an app and a volume id";
   - `findMachine`: "finds lunafold-runner, maps its state, image and volume, and binds the provider to it", "prefers
     the bound machine, skips destroyed ones and other names, and is null without a runner", "needs an app";
   - `updateImage`: "refuses a running machine with invalid_state and changes nothing" (one GET, no POST), "sets the
     image and its tag on a stopped machine under a lease with skip_launch" (nonce header, lease released, a repeat
     sends no second update), "takes only <repository>:<version>@sha256:<digest>, checked before any request";
   - `updateForSecrets(version, image)`: "sets min_secrets_version and the pinned image in one update";
   - `orgs()`: "leaves out entries limited to apps, so an app-scoped token has no organization".
3. **image.yml version: done.** Build-args add `LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=${{ inputs.version }}`
   (docker/build-push-action v7.4.0 passes each `build-args` line as one `--build-arg`, spaces kept: read in its
   source, `getInputList('build-args', {ignoreComma: true})`). The smoke step checks `lunafold version` =
   `lunafold $VERSION`. Tests (machine/test/imagetest): TestWorkflowsAgreeOnTheImageDigest (static),
   TestReleaseSmokeStep (runs the step's own script through a `docker` shim against the local image: passes on the
   test image, fails on a copy labelled 9.9.9-smoke), TestBinaryVersionIsTheImageVersion. The stand-in now has
   `lunafold version` stamped with `-X main.version` (run.sh builds it with the image's version).
4. **install.sh upgrade: done, plus a bug fix.** A second run with only `--image` reset `--name` and `--volume` to the
   defaults: a new `lunafold-machine` container on an empty `lunafold-data` volume next to the old one. install.sh now
   reads both back from `<dir>/compose.yaml` (`lf_keep_previous_names`). Tests: deploy/test TestUpdateWithOnlyTheImage
   (sh and dash, direct and through the SSH stream: machine.env byte-identical, compose.yaml has the new image and the
   old name and volume, no credential prompt) and TestLiveUpdate (real `docker compose`: the container is recreated
   on the new image, machine.env unchanged).

### worklist-router.md, machine

- **M1: done.** `LocalProvider` polls every `DEFAULTS.localProviderPollMs` (1000 ms, the same as before at the
  defaults). Test: local-poll.test.ts (contracts mocked to 250 ms, so the old pace cannot pass): "follows a starting
  machine with GET /status every localProviderPollMs" and the same for stopping.
- **M2: done** (item 1 above).

### worklist-device.md, machine

None listed.

### harness.md "Needs from components" (read at start and again at the end)

"machine, web, setup: no needs, apart from the machine.md sentence in N4(b)". That sentence is contract text
(contracts/ is not mine): request 1c. R1 uses `createProvider` from providers/src/index.ts and `e2e` uses
`new LocalProvider({url})`; both unchanged by this work.

### Security findings in these paths

- **sec-supply S-2 (providers part): done.** Confirmed: `updateForSecrets` sent the machine's config back unchanged, so
  a swapped image kept running with fresh secrets. Now the same update carries `config.image` = the pinned reference
  and `metadata.lunafold_version`; `findMachine` reports the live `config.image`; `updateImage` puts a pinned image on
  a stopped machine. Tests: "puts the pinned image back on a machine whose image was swapped (sec-supply S-2)", "sets
  min_secrets_version and the pinned image in one update". Calling them before secrets is setup's item 2.
- **sec-supply S-3 (deploy part): done** (item 4). Calling install.sh on upgrade is setup's item 5.
- **sec-supply open item "the image ships stub wiring": confirmed and fixed.** The Dockerfile's source stage
  (image.yml) built without `-tags lunafold_wire`, so the release image's runner was the stub (refuses to start).
  TestSourceBuildWiring builds that stage from a small module in place of app/: on the old Dockerfile it printed
  `lunafold 1.2.3-source stub`. The stage now passes the tag while a file in `cmd/lunafold` carries the constraint
  (the Makefile's `WIRE_TAG` rule) and no tag once none does (case "untagged", which fails if the tag is hard-coded).
- **sec-supply open item `/.fly`: deferred to app-runtime** (runner code, in their plan). Nothing in the image:
  Fly creates `/.fly` at boot. TestFlyAPIIsRootOnly checks the stand-in's emulation only.
- **sec-device F1 (image part): done; contract change.** `/work` and `/Users` are root:root 0755 in the image (were
  luna's), so an agent cannot rename a space root below them and put a symlink in its place. Confirmed on the old
  image: TestSpaceRootsCannotBeSwapped failed (luna renamed `/work/space` and `/Users/alice` and linked them).
  TestUsersAndPaths and TestRunnerRootAgentLuna now expect both denied to luna. The runner part is app-runtime's.
- sec-supply S-1, S-4, sec-device F2–F6: not in these paths.

## Requests to other areas

1. **contracts** (text for whoever folds contract changes; contracts/ is not mine):
   a. machine.md §1.2, the "Writable for `luna`" bullet → "Writable for `luna`: `/home/luna`, the space roots and
      mirror directories the runner creates for it (owned by `luna`, 0755), `<LUNAFOLD_DATA>/npm-global`,
      `/private/tmp` (created with mode 1777 for `CLAUDE_CODE_TMPDIR=/private/tmp` in mirror mode, agents.md §2.2).
      `/work` and `/Users` are created in the image root:root 0755, so an agent cannot replace a space root below
      them (sec-device F1)."
   b. machine.md §5, `LocalProvider` sentence: replace "at the Fly action pace (one request per
      1/`flyActionRateLimitPerS` s)" with "every `localProviderPollMs` (config.md §9)".
   c. machine.md §1.3, `LUNAFOLD_PROVIDER=local` bullet (harness N4(b)), append: "The Claude temp root is
      `$CLAUDE_CODE_TMPDIR/claude-<uid>` when the runner's environment sets an absolute `CLAUDE_CODE_TMPDIR`, else
      `<LUNAFOLD_DATA>/tmp/claude-<uid>`; it is `PathProfile.tmpRoot`, the `@@LF_TMP@@` target and where lazy temp
      files are materialized, and agents get `CLAUDE_CODE_TMPDIR` set to its parent." (The code is app-runtime's N4.)
   d. machine.md §1.1, source build: add "with `-tags lunafold_wire` while a file in `app/cmd/lunafold` carries that
      constraint (as the Makefile and release.yml)".
   e. machine.md §6, after "Settings not given are kept from an earlier install in `--dir`": add "(`--name` and
      `--volume` are read back from `<dir>/compose.yaml`)".
2. **app-runtime:** the image's `/work` and `/Users` are now root's; `mkdirOwned` must keep leaving existing parents
   alone (it does: it chowns only what it creates). In mirror mode luna owns HOME `/Users/<name>`, so a space root
   inside HOME still has a luna-renamable ancestor: F1's no-follow open of the space root is what closes that.
   `/.fly` lock and the tag removal (N6) stay theirs; after the removal the image needs no change.
3. **setup:** none. image.yml's outputs `digest` (`sha256:<64 hex>`) and `reference` match
   `write-release-digests.mjs`; release.yml's `digests` job is the only writer of release-digests.json
   (`DIGEST: ${{ needs.image.outputs.digest }}` → `--image-digest "$DIGEST"`). TestWorkflowsAgreeOnTheImageDigest
   fails if image.yml writes the file, another workflow runs the script, or the output names change.
4. **router, ci, web:** none. Router already passes `ProviderConfig` with `localProviderUrl`; the Makefile's
   `providers` and `machine` targets pass as written.
5. **docs/build owner:** docs/build/C1.md lines 166-167 and 223 still show `LunafoldProviderConfig` (historical).

## Contract changes beyond phase 1

- machine.md §1.2: `/work` and `/Users` root:root 0755 (sec-device F1); done in machine/Dockerfile (request 1a).
- machine.md §1.1: source build passes the wire tag while it exists (request 1d).
- machine.md §5: poll text follows config.md §9 `localProviderPollMs`, which phase 1 already added (request 1b).
- providers public surface: `createProvider` keeps its name; its parameter is `ProviderConfig`;
  `LunafoldProviderConfig` is gone (decisions-machine.md #1). `createFlyProvider` and `isSetupProvider` unchanged.

## Phase 3: the image with the real binary

1. Build the context image and check its version (Makefile `image`: builds `machine/dist/linux-{arm64,amd64}/lunafold`
   with the wire tag while it exists and `-X main.version`, builds for the Docker host's arch, checks
   `lunafold version`):
   `make image VERSION=0.0.0-int IMAGE=lunafold-int-<id>-machine:real LUNAFOLD_TEST_PREFIX=lunafold-int-<id>-`
2. The release path (what image.yml builds), same check:
   `docker buildx build -f machine/Dockerfile --platform linux/arm64 --build-arg LUNAFOLD_BINARY=source --build-arg
   "LUNAFOLD_GO_LDFLAGS=-s -w -X main.version=0.0.0-int" --build-arg LUNAFOLD_VERSION=0.0.0-int --load -t
   lunafold-int-<id>-machine:source .`
3. For each image, the tests that do not depend on the stand-in:
   `cd machine/test && LUNAFOLD_TEST_IMAGE=<image> LUNAFOLD_TEST_PREFIX=lunafold-int-<id>- go test -count=1 -v -run
   '^(TestImageConfig|TestToolsForAgents|TestUsersAndPaths|TestSpaceRootsCannotBeSwapped|TestBinaryVersionIsTheImageVersion|TestSourceBuildWiring|TestWorkflowsAgreeOnTheImageDigest|TestReleaseSmokeStep)$'
   ./imagetest/`
4. The runner tests (TestRunnerRootAgentLuna, TestEmptyDataVolume, TestFlyAPIIsRootOnly, TestHealthCommand,
   TestDockerHealthcheck, TestIdleExit, TestStopSignal, TestRunnerNeedsItsEnvironment) need the stand-in (its probe
   agent and `STANDIN_*` switches); keep running them through `make machine`. The real runner inside the image
   (root runner with luna agents, `/data` layout, `/.fly` lock) is exercised by no automated test: E2E runs it as a
   local process. Remove the images afterwards.

## Test results (2026-12-17)

- `make providers`: tsc and vitest, 7 files, 165 tests passed.
- `make machine LUNAFOLD_TEST_IMAGE=lunafold-int-machine-machine:test LUNAFOLD_TEST_PREFIX=lunafold-int-machine-`:
  exit 0. run.sh: gofmt, go vet (host and linux), stand-in `go test -race` ok; 16 image tests passed (TestImageConfig,
  TestToolsForAgents, TestUsersAndPaths, TestSpaceRootsCannotBeSwapped, TestBinaryVersionIsTheImageVersion,
  TestRunnerRootAgentLuna, TestEmptyDataVolume, TestFlyAPIIsRootOnly, TestHealthCommand, TestDockerHealthcheck,
  TestIdleExit, TestStopSignal, TestRunnerNeedsItsEnvironment, TestSourceBuildWiring,
  TestWorkflowsAgreeOnTheImageDigest, TestReleaseSmokeStep). deploy/test: gofmt, vet, `go test -race -count=1` ok
  (TestLiveInstall, TestLiveUpdate and TestUpdateWithOnlyTheImage seen passing in a `-v` run).
- shellcheck 0.12.0 (`-s sh -S style` on deploy/install.sh, machine/test/run.sh) and actionlint 1.7.12 (image.yml):
  clean.
- Consumers: router `tsc -p .` clean; setup `tsc -p .` errors only in setup's own tests (mid-edit), none from
  providers.
- Each new test fails without its change (checked on scratch copies): providers (old `POLL_MS`, no app-scoped skip,
  secrets update without the image, `updateImage` without the state check, `LunafoldProviderConfig` back: 7 tests and
  tsc fail); deploy (no read-back: TestUpdateWithOnlyTheImage fails); image (old `/work`/`/Users` owner, unstamped
  stand-in, image.yml without the version check and LDFLAGS, Dockerfile without the tag: the tests named above fail).
  TestLiveUpdate was not run against the old install.sh, because that would create unprefixed
  `lunafold-machine`/`lunafold-data` objects; TestUpdateWithOnlyTheImage shows the same bug.
