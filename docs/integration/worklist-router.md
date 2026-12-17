# Worklist: router domain (from docs/integration/decisions-router.md)

Each item gives the change, file hints, and the test that proves it: the test fails without the change. "Done in
contract" means the contract file and the contract fake already carry the behaviour, so the code must follow them.

## router (router/src, router/src/webdav)

**R1. Compile fix: `appPasswordTouchIntervalMs` (B1-20).**
- Change: `router/src/control/app.ts:559-560` uses `DEFAULTS.appPasswordTouchIntervalMs` (3600000) instead of the
  removed `DEFAULTS.appPasswordCacheTtlMs`; fix the comment too.
- Test (router/test/auth.test.ts):
  - two WebDAV verifications 1 min apart write `lastUsedAt` once;
  - after the clock moves 3600000 ms, the next one writes it again.

**R2. Compile fix and `userCode` hiding (B1-22).**
- Background: `AdminTokenRequest.userCode` is now optional, which makes `routes-auth.ts:605` fail to compile.
- Change:
  - Type the stored row as `type AtrRow = AdminTokenRequest & { userCode: string }`, in `loadAtr`, `saveAtr` and
    `createAtr`.
  - The web-facing responses send the row without `userCode`: approve, deny, and R3's web GET.
  - The laptop's `POST` and `GET` keep it.
- Test:
  - the approve and deny response bodies have no `userCode` key;
  - the laptop's `POST` returns `userCode` matching `^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$`.

**R3. Web read of an admin-token request (SHOULD; B2-2).**
- Change:
  - `route("GET", "/v1/admin-token-requests/{id}", ["laptop", "web"], getAtr)`.
  - For a `web_session`:
    - run `expireAtr`;
    - never deliver: an `approved` request stays `approved` and no token is minted;
    - reply `200` with the row minus `userCode`, `token` and `tokenExpiresAt`.
  - A laptop that is not the requester still gets `404`.
- Test:
  - The web GET of a pending request returns purpose, deviceId and expiresAt, and no userCode.
  - After approval, the web GET leaves the state at `approved`; the laptop's next GET then delivers the token once.

**R4. Recovery admin token may delete passkeys (C2-3, seam S2).**
- Change:
  - `recoverDeployment` (`routes-auth.ts:200`) issues its admin token with a `recovery: true` flag in the credential
    store. `app.auth.issueAdminToken` gets an option; the flag is stored with the token hash.
  - `route("DELETE", "/v1/passkeys/{id}", ["web", "admin"], deletePasskey)`.
  - For admin: allowed only when the token carries `recovery`, else `403 forbidden {required: ["web"]}`.
  - Web keeps `requireStepUp`. Both keep `force=1` for the last passkey (`409 invalid_state`).
- Test (router/test/auth.test.ts):
  - recovery admin token deletes a passkey → `204`;
  - the same token on the last passkey without `force` → `409 invalid_state`; with `force=1` → `204`;
  - a bootstrap (non-recovery) admin token → `403 forbidden`.

**R5. Protected members of subtree changes (B3-3, seam S3; state.md §10.4 text pending).**
- Scope: `router/src/control/files/commit.ts` `checkSpaceRules`. For `web_session` and `app_password` principals
  (devices are exempt), the protected check covers more than the change's own paths:
  - `delete`: every entry of `w.subtree(c.path)`;
  - `move`: every entry of `w.subtree(c.from)`, every mapped destination path `c.to + e.path.slice(c.from.length)`,
    and, unless the move is case-only, every entry of `w.subtree(c.to)` (the replaced destination);
  - `copy`: the mapped destination paths and the replaced destination; `c.from` stays checked as today (B3-9).
- Error and permissions:
  - The first protected path in code-point order goes in `403 protected_path {path}`.
  - A web session passes with `allowProtected` plus a fresh step-up, or through restore with a step-up.
- Reference implementation: `InMemoryFilesService.checkPathRules` in `contracts/ts/src/files-service.ts`.
- Test (router/test/files-service.test.ts): port the cases of the contract test "checks every protected entry a
  subtree change removes or creates":
  - recursive delete, move, copy, and a move over a destination holding `proj/.mcp.json` → `protected_path` with that
    path;
  - a move of `proj/src` → ok;
  - a stepped-up web session with `allowProtected` → ok.

**R6. Folded path rules in case-insensitive spaces (B3-10, seam S4).**
- Change:
  - `checkSpaceRules` uses `isNeverSyncedIn(written, ci)` and `isProtectedIn(t, ci)` from
    `contracts/ts/src/files-service.ts`, with `ci = n.case_insensitive === 1`. Pass `ci` in, or read it from the
    `Working`.
  - The git-authority check at `commit.ts:297` uses `isProtectedIn(path, ci)`.
- Test:
  - In a case-insensitive space:
    - an app password writing `.VSCODE/tasks.json` → `403 protected_path`;
    - an app password writing `app/.ENV` → `422 never_synced_path`;
    - an app password writing `.git/Objects/ab` (autoParents) → accepted.
  - In a case-insensitive space, a laptop writing `.ENV` without override → `422`.
  - In a case-sensitive space, an app password writing `.VSCODE/tasks.json` and `app/.ENV` → accepted.

**R7. Never-synced paths in agent namespaces (A2-31).**
- Change: in `evaluateCommit`, for agent namespaces (`!isSpace`), refuse every non-delete change whose written path
  (`c.to` for move/copy, else `c.path`) is never-synced (`isNeverSyncedIn(path, false)`) with
  `422 never_synced_path {path, pattern}`. `neverSyncOverride` is never honoured there.
- Test:
  - a laptop device put of `config/skills/deploy/id_rsa` in `agt_…` → `422`, with `neverSyncOverride: true` too;
  - `config/skills/deploy/SKILL.md` → ok (the agent layout has no top-level `skills/`; agent skills live under
    `config/skills/`, state.md §13.2).
- The contract fake has the same test.

**R8. `historyMaxVersionsPerPath` bounds storage (B1-12, MUST M8).**
- Rule: let N = `historyMaxVersionsPerPath`. For a path, the versions older than its newest N (the current version
  included) are hidden and dead:
  - `GET history` never lists them (already true);
  - `POST restore` of such a version → `404 not_found {path}`;
  - `GET entry?atSeq=` and `GET file?atSeq=` that resolve to such a version → `404 not_found`;
  - GC does not count their blob references as live, so a blob referenced only by over-cap versions is collected
    after `gcGraceDays`.
- File hints: `router/src/control/files/` history and restore readers, and the GC marking step. Rank versions per path
  by seq when marking.
- Test, with N lowered via the test config or a fixture:
  - write N+2 versions of a path;
  - restore of the oldest → `404`;
  - `entry?atSeq=<oldest seq>` → `404`;
  - after GC with the grace elapsed, the blob of the oldest version is gone and the blobs of the newest N remain.

**R9. Router version from the build (C2-16).**
- Change:
  - Replace `ROUTER_VERSION = "0.1.0"` (`router/src/control/app.ts:58`) with
    `declare const LUNAFOLD_ROUTER_VERSION: string | undefined;` and
    `const ROUTER_VERSION = typeof LUNAFOLD_ROUTER_VERSION === "string" ? LUNAFOLD_ROUTER_VERSION : "0.0.0-dev";`.
  - Use it for `routerVersion` and `/v1/health` `version`.
- Test:
  - `GET /v1/health` with a device credential → `version: "0.0.0-dev"` in vitest (no define);
  - the release check in S3 proves the defined value.

**R10. Register the providers factory and pass `localProviderUrl` (B1-2, C1-1, seam S9).**
- Change:
  - In the Worker entry module (the one exporting the DO class), import
    `createProvider` from `../../providers/src/index.ts` (relative path) and call `setProviderFactory(createProvider)`
    at module load.
  - In `router/src/control/provider.ts` `providerFor`: add
    `if (env.LOCAL_PROVIDER_URL !== undefined) config.localProviderUrl = env.LOCAL_PROVIDER_URL;`, with the type
    `LunafoldProviderConfig` until machine-provider.ts has the field ("Changes needed" 4). Add `LOCAL_PROVIDER_URL`
    to the cache key.
- Test (router/test/provider.test.ts):
  - with `LUNAFOLD_MACHINE_PROVIDER=local` and `LOCAL_PROVIDER_URL=http://127.0.0.1:8790`, a spy factory receives
    `localProviderUrl`;
  - after importing the entry module, `providerFor({LUNAFOLD_MACHINE_PROVIDER: "own"})` returns a provider, not null.

**R11. WebDAV against the real FilesService.**
- Change:
  - Add `router/test/webdav-real.test.ts`. It runs B3's client scenarios (Finder sequence, rclone sequence, PUT base
    rules 1–8, LOCK/UNLOCK, recursive MOVE/COPY/DELETE with protected members) through
    `handleWebDav(request, davContext(env))` in the vitest workers pool (real DO, SQLite and R2 under miniflare).
  - Add an e2e script that runs litmus against `wrangler dev --local-protocol https` with `litmus --insecure`, on
    127.0.0.1 and a port in the integration range.
- Test: the new file passes, and litmus basic, copymove, props, locks and http pass.

**R12. Use the contract names for limits (B1-18, B3-13).**
- Change:
  - The router's JSON body cap uses `DEFAULTS.jsonBodyMaxBytes`, with `limitName: "jsonBodyMaxBytes"`.
  - `router/src/webdav/xml.ts` uses `DEFAULTS.webdavXmlDepthMax`.
  - `router/src/webdav/ifheader.ts` uses `DEFAULTS.webdavIfConditionsMax` in place of the literal 64s.
- Test:
  - a JSON body of `jsonBodyMaxBytes + 1` bytes → `413 too_large {limitName: "jsonBodyMaxBytes"}`;
  - an `If` header with 65 conditions → `400`;
  - XML nested 65 deep → `400`.

**R13. Zip `Content-Disposition` ASCII fallback (B1-17, auth.md §9).**
- Change: `GET /v1/ns/{ns}/zip` sends `attachment; filename="<ASCII fallback>"; filename*=UTF-8''<name>`, with the
  fallback built by the same helper as `/file`.
- Test: a zip of a folder named `Fotos – 2026` gets `filename="Fotos _ 2026.zip"` and the `filename*` form.

**R14 (COULD). B3's pre-check uses the contract helpers.**
- Change: `router/src/webdav/guards.ts` `hits` uses `isProtectedIn` and `isNeverSyncedIn` (keeping the PROBE member
  check) instead of `ruleSpelling`. App passwords may then write case variants of exception paths
  (`.git/Objects/…`) like FilesService allows.
- Test: in a case-insensitive space, `PUT .git/Objects/ab/cd` → `201`.

## web (router/web)

**W1. SheetJS caps from the contract (B2-1).**
- Change: replace `SHEET_LIMITS` in `router/web/src/contract.ts:12-22` with `DEFAULTS.sheetInputMaxBytes`,
  `sheetDecompressedMaxBytes`, `sheetZipEntriesMax`, `sheetParseTimeoutMs`, `sheetRowsMax` and `sheetColumnsMax`.
- Test: `checkSheetInput` refuses `DEFAULTS.sheetInputMaxBytes + 1` bytes and accepts `DEFAULTS.sheetInputMaxBytes`.

**W2. Approve screen details (SHOULD; needs R3).**
- Change:
  - `GET /v1/admin-token-requests/{id}`, then show the purpose, the device name (`deviceId` looked up in
    `GET /v1/devices`) and the expiry.
  - The owner still types the user code.
  - On `404`/`403`, fall back to the current code-only screen.
- Test (component test with mocked routes): the purpose and device name are shown; a 404 shows the code-only form.

**W3. Protected members inside a folder (needs R5).**
- Change: `router/web/src/files/fileOps.ts` `commitOne`.
  - Trigger: a commit without `allowProtected` fails with `protected_path`, and the change is a recursive delete, move
    or copy whose own paths are not protected.
  - Then retry through
    `withStepUp(() => commit(ns, [change], {message, autoParents: true, allowProtected: true}), {reason: "Change
    protected files inside this folder"})`.
  - Show `details.path` in the step-up reason text.
- Test: with mocked `commit`, `protected_path {path: "proj/.mcp.json"}` first, then success. `commitOne` calls step-up
  once and resends with `allowProtected: true`.

**W4. Folded pre-checks (B3-10).**
- Change: `touchesProtected` and `editorSave.ts` use `isProtectedIn(path, space.caseInsensitive)` from
  `contracts/ts/src/files-service.ts`. The space's flag comes from `GET /v1/spaces`.
- Test: in a case-insensitive space `.VSCODE/tasks.json` goes through step-up; in a case-sensitive space it does not.

**W5. Retry for every paused reason (B2-8).**
- Change: show "Retry" for `error` and for `paused` with any reason. The router re-evaluates; a cause that still holds
  pauses again.
- Test: session cards in state `paused` with `budget_exceeded` and with `machine_start_failed` both show Retry.

## app-core (app/internal/sync, app/internal/contract/fakes)

**C1. Folded path rules (B3-10, seam S4).**
- Change: let `ci := e.s.id.caseInsensitive(e.ns)`.
  - `app/internal/sync/ignore.go:153` uses `contract.IsNeverSyncedIn(p, ci)`.
  - `app/internal/sync/apply.go:472` `needsReview` uses `contract.IsProtectedIn(it.path, ci)`.
  - Other space-path callers in `app/internal/sync` do the same.
  - Agent-namespace callers (agentstate, agents/claude, events/redact) keep `IsNeverSynced`: agent namespaces are
    case-sensitive.
- Test:
  - A laptop file `.ENV` in a case-insensitive space is excluded with reason `never_synced`; in a case-sensitive space
    it uploads.
  - A machine's change to `.VSCODE/tasks.json` in a case-insensitive space waits for review.

**C2. `LocalGuard` reasons (A1-6).**
- Change: in `app/internal/sync/status.go:79-83`:
  - use `contract.LocalGuardRootMissing`;
  - store the `GuardConfirmation.reason` from the router's `409 mass_delete_guard` in `e.meta.Guards`;
  - report it as `LocalGuard.Reason`, with `ConfirmationID` set. It is a `GuardReason`, no longer `batch_threshold`.
  - `contract.LocalGuardBatchThreshold` is only for a guard held on the laptop without a confirmation.
- Test: a fake router answers `mass_delete_guard` with reason `server_threshold`. The status guard has
  `reason: "server_threshold"`, and the status JSON validates against `config.json#/$defs/LocalGuard`.

**C3. fakes.Storage parity (owner of app/internal/contract/fakes).**
- Change: as "Changes needed" 5 in the decisions file.
- Test: in `fakes` tests:
  - `.ENV` in a case-insensitive space → `never_synced_path`;
  - an agent namespace put of `x/id_rsa` → `never_synced_path`;
  - an app-password recursive delete over a protected member → `protected_path`.

## app-runtime (app/internal/runtime, app/cmd)

**T1. `lunafold sync reject <confirmationId>` (SHOULD; config.md §3).**
- Change:
  - The CLI command posts `GuardRejectRequest {confirmationId}` to the control socket `POST /v1/sync/reject`.
  - The daemon calls the router's `POST /v1/guards/{id}/reject` with the device token and returns
    `GuardRejectResponse {guard}`.
  - Errors are passed through.
- Test: with a control server test and an httptest router, the CLI prints the rejected guard; an unknown id → exit 1
  with `not_found`.

**T2. Contract names for limits (A3-16, A3-24; auth.md §4.1).**
- Change:
  - `app/internal/runtime/control/server.go:95` `maxBody` becomes `contract.ControlBodyMaxBytes`.
  - Over the limit → `413 too_large {limitName: "controlBodyMaxBytes"}`.
  - The wrapper's bring-back wait uses `contract.WrapperBringBackPollMs` and `contract.WrapperBringBackWaitMs`.
  - The admin-token poll uses `contract.CliPollIntervalMs`.
- Test:
  - a body of `ControlBodyMaxBytes + 1` → `413` with that `limitName`;
  - the wrapper test with a fake clock polls at 1000 ms and gives up at 120000 ms.

## machine (providers/)

**M1. Local provider poll interval (C1-21).**
- Change: `providers/src/local.ts` polls `GET /status` every `DEFAULTS.localProviderPollMs`, not a literal.
- Test: with a fake clock, `start()` after a `starting` answer polls at 1000 ms steps.

**M2. After "Changes needed" 4 lands.** Drop `LunafoldProviderConfig` in favour of `ProviderConfig.localProviderUrl`.
- Test: typecheck plus the existing local-provider tests.

## setup (setup/, .github/workflows/release.yml)

**S1. Recovery re-tokens the existing machine device (seam S1).**
- Change: `setup/src/steps/bootstrap.ts` `recoverDeployment`, for Fly:
  - `GET /v1/devices` with the recovery admin token;
  - pick the device with `kind: "machine"` and `revokedAt: null`;
  - `POST /v1/devices/{id}/rotate-token`;
  - write the token as Fly secret `LUNAFOLD_MACHINE_TOKEN`;
  - only when no such device exists, `POST /v1/devices {kind: "machine", name}`.
- FakeRouter (setup tests):
  - `POST /v1/devices` with `kind: "machine"` → `409 already_exists` while an unrevoked machine device exists;
  - implement `rotate-token`.
- Test: recovery with an existing machine device rotates its token (no `409`) and sets the Fly secret to the rotated
  value.

**S2. `LUNAFOLD_MACHINE_IMAGE` (B1-1, C2-5).**
- Change: `setup/src/lib/wrangler-config.ts` `buildWranglerConfig` sets
  `vars.LUNAFOLD_MACHINE_IMAGE = <image reference with digest>` for providers `fly` and `own`. The reference comes
  from the same helper as `steps/common.ts:36`, release-digests.json `image.reference`.
- Test:
  - for `fly`, the built config's `vars.LUNAFOLD_MACHINE_IMAGE` equals `ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>`;
  - for `none` it is absent.

**S3. Version in the bundle (C2-16).**
- Change:
  - In `.github/workflows/release.yml`, the package job builds with
    `./node_modules/.bin/wrangler deploy --dry-run --outdir dist --define LUNAFOLD_ROUTER_VERSION:'"<version>"'`
    (the version from the tag).
  - Then it checks `grep -q '"<version>"' dist/<main>.js`.
  - Setup's health wait (`setupRouterHealthWaitMs`) compares `/v1/health` `version` (read with the admin token) to the
    package version and stops with an error on a mismatch.
- Test:
  - the setup test with FakeRouter reporting another version → the error;
  - the CI grep step proves the define.

**S4. Contract names for setup limits (C2-8).**
- Change: replace setup's local constants with:
  - `DEFAULTS.setupRouterHealthWaitMs`, `setupHttpAttempts`, `setupHttpTimeoutMs`, `setupArchiveMaxBytes`,
    `setupFlyAppNameAttempts`;
  - `cliPollIntervalMs` (the passkey poll).
- Test: the existing retry and archive tests import the DEFAULTS values (a cap test at
  `DEFAULTS.setupArchiveMaxBytes + 1` → refused).

**S5. Passkey deletion with the recovery token (C2-3; needs R4).**
- Change: keep `reviewPasskeys` and its fallback.
- FakeRouter:
  - accepts `DELETE /v1/passkeys/{id}` with the recovery admin token (`force=1` for the last one);
  - answers `403 forbidden` with any other admin token.
- Test: recovery deletes an unconfirmed passkey through the router; a non-recovery token falls back to the "delete
  them on the web page" path.

## Owner decisions

- iOS "Open in app" through the WebDAV File Provider (B2 open question 1).
- Minimum macOS version (`MACOSX_DEPLOYMENT_TARGET`; C2 chose 13.0).
- Fly org token (`lunafold-setup`, 8760 h) left valid after setup (C2-19; DECISIONS.md open question 11).
- npm trusted publisher set up before the first release.
