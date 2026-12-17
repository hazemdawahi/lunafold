# Decisions: router domain (settle-router, integration phase 1)

Status: **done**. Every item of B1, B2, B3 and router-scaffold, the files-API/auth/config items of A1, A3 and C2,
and the items of A2 and C1 that touch the router contract files are decided below. Code changes for the builders are in
`docs/integration/worklist-router.md`.

Checks after the changes:

- `gofmt -l app/internal/contract`: no output.
- `go vet ./internal/contract/`: clean.
- `go test -race ./internal/contract/`: ok.
- `make contracts-go`: ok, `fakes` included.
- `make contracts-ts`: 371 tests pass.
- `npx vitest run src/webdav` (router, B3's suite against the updated fake): 179 pass.
- Router `tsc` is not green:
  - `app.ts:560` and `routes-auth.ts:605` fail by design: they follow from my contract changes and are worklist items
    R1 and R2.
  - `test/budgets.test.ts:19` fails because of another agent's machine-provider change.

## Contract files changed

- **contracts/config.md**:
  - §1: a writer keeps unknown fields.
  - §3:
    - `controlBodyMaxBytes`;
    - wrapper `sessionId` semantics;
    - `POST /v1/sync/reject`;
    - `GET`/`POST /v1/review` and their shapes;
    - the test hooks;
    - doctor's exit status;
    - `LocalGuard.reason`.
  - §4:
    - `LUNAFOLD_MACHINE_IMAGE`;
    - the provider kind comes from `LUNAFOLD_MACHINE_PROVIDER` only;
    - `FLY_PLAN` unset means paid;
    - `LOCAL_PROVIDER_URL` becomes `ProviderConfig.localProviderUrl`;
    - `find_additional_modules: false`;
    - version through `--define LUNAFOLD_ROUTER_VERSION`;
    - how the development config differs;
    - `CLOUDFLARE_AUTH_USE_KEYRING=true` and the keyring migration.
  - §6: `machineRegion` comes from `FLY_REGION`.
  - §7: the launchd PATH.
  - §9:
    - `appPasswordCacheTtlMs` is replaced by `appPasswordTouchIntervalMs`;
    - 19 new names;
    - the `revokeDeadlineMs`, `uploadConcurrency` and `historyMaxVersionsPerPath` notes.
- **contracts/files-api.md**:
  - §1: `jsonBodyMaxBytes`.
  - §2: route index (purge, devices, admin-token requests, passkeys).
  - §3.1: `retryable` client rule.
  - §3.2: `invalid_name` and `security_event` details.
  - §3.3: history cap.
  - §6: `davName` `s` prefix.
  - §7.2: root version.
  - §8.9: live lease.
  - §9.1: unsafe inline types.
  - §10.4: `hasMoreBefore`.
  - §10.7: retry.
  - §11.1: web conflict-copy device name and CR-39.
  - §11.2: line endings.
  - §12: devices list, machine `409`, rotation callers, enroll.
  - §13: own-machine errors and setup's Fly stop.
  - §14.2: version.
  - §15:
    - bootstrap provider;
    - register from a session;
    - admin-token request web read, `userCode` hidden, deny without step-up;
    - recovery passkey delete.
- **contracts/auth.md**:
  - §3: runner credential order; non-string code.
  - §4.1: `cliPollIntervalMs`, web read, deny.
  - §4.2: recovery passkey delete.
  - §4.4: no web device rotation.
  - §6: recovery re-tokening and the recovery admin token.
  - §7: no app-password cache, normalization, `appPasswordTouchIntervalMs`, no CLI create.
  - §9: markdown rendering; `sheet*` names.
  - §11: rotation table.
  - §12: scope matrix.
- **contracts/webdav.md**:
  - §1: protected subtree members, folded rules, COPY from protected, LOCK.
  - §3: OPTIONS over `http:`, `Origin`.
  - §6: base order 1–8 with pinned bases.
  - §7.2: `Destination`.
  - §7.4: lock-null DELETE.
  - §9:
    - weak `If-None-Match`;
    - `If` limits and truncation;
    - XML depth;
    - details B3 chose.
  - §10: mapping additions.
  - §12.4: what the fake enforces.
- **contracts/schema/config.json**:
  - `LocalGuard.reason` gets the four `GuardReason` values.
  - `machineDailyRunMaxS` is `0` or `600..86400` (in `Settings` and `SettingsPatch`).
- **contracts/schema/files-api.json**: `AdminTokenRequest.userCode` is optional (never in web reads).
- **Examples**:
  - `examples/config/invalid-SettingsPatch.daily-run-below-600.json`;
  - `examples/files-api/AdminTokenRequest.web.json`.
- **app/internal/contract**:
  - `defaults.go`: renamed constant and 19 new constants.
  - `config.go`: `LocalGuard` reasons and the constants `LocalGuardRootMissing` and `LocalGuardBatchThreshold`.
  - `filesapi.go`: `AdminTokenRequest.UserCode` is `omitempty`.
  - `pathrules.go`:
    - `IsNeverSyncedIn` and `IsProtectedIn`, folded in case-insensitive spaces;
    - rules compiled once, so matching does not allocate (A1-18).
  - New `pathrules_test.go`: `TestPathRulesIn`, `TestPathRulesDoNotAllocate`.
- **contracts/ts/src/index.ts** (my declarations only):
  - DEFAULTS: the same rename and the same new names;
  - `LocalGuard.reason`;
  - `AdminTokenRequest.userCode?`.
- **contracts/ts/src/files-service.ts**:
  - `isNeverSyncedIn` and `isProtectedIn`.
  - The fake (`InMemoryFilesService.checkPathRules`):
    - checks folded rules in case-insensitive spaces;
    - checks protected members of subtree changes;
    - checks never-synced paths in agent namespaces, without override.
  - Tests in `contracts/ts/test/files-service.test.ts`.

## Seam audit (step 2)

| # | Seam | Finding | Decision (side that changes) |
|---|---|---|---|
| S1 | setup recovery (`setup/src/steps/bootstrap.ts` `recoverDeployment`) ↔ router `POST /v1/devices` | Setup creates a new machine device. The router answers `409 already_exists` while one exists, and recovery keeps the device rows. | **Setup changes** (worklist S1): re-token the existing machine device with `POST /v1/devices/{id}/rotate-token` (admin). auth.md §6 and files-api.md §12 now say so. |
| S2 | setup `reviewPasskeys` ↔ router `DELETE /v1/passkeys/{id}` | Setup uses the admin token. The router allows web only (`403`). Setup falls back to telling the owner. | **Router changes** (R4): the admin token minted by a recovery may delete passkeys. auth.md §4.2, §6, §11 and §12 and files-api.md §2 and §15 are updated. |
| S3 | WebDAV (B3) ↔ FilesService (B1): recursive DELETE/MOVE/COPY | `checkSpaceRules` checks only the change's own paths, so protected members inside a subtree change pass. | **Router (B1) changes** (R5). The fake is changed and tested. webdav.md §1 is updated. |
| S4 | WebDAV/router ↔ path rules in case-insensitive spaces | The router and the fake compare as spelled; B3's guard folds to the rule spelling. | One definition: fold(path) against the folded lists (`IsProtectedIn`/`isProtectedIn`). **The router (R6) and A1 (C1) change**; B3's stricter pre-check may stay. |
| S5 | A1 `HTTPStorage` ↔ router files API | Routes, query booleans (`0`/`1`), `since`/`limit`/`compact`, `force`, `state=pending\|all`, `201`/`200`, batch framing and `Range` → `206` match. | No change. |
| S6 | Web (`router/web/src/api/routes.ts`) ↔ router routes | Every call exists with a matching method and scope. Rename sends no step-up, and the router asks for none. | No change. Index fixed: device PATCH has no step-up. |
| S7 | CLI/daemon/runner ↔ router | `enroll` (no auth), `rotate-token` (runner self-rotation), the admin flow (polls 2 s; delivered/denied/expired) and the runner's credential order all match. | No change; `cliPollIntervalMs` names the 2 s. |
| S8 | App-password hashing and lookup | `router/src/lib/crypto.ts` and `router/src/webdav/auth.ts` normalize the same way (trim, strip `lfp-`, lowercase, `[a-z0-9]`, i/l→1, o→0, 28 characters) and hash with SHA-256 hex. | No change; auth.md §7 now states the normalization. |
| S9 | Router provider factory ↔ providers/ | `setProviderFactory` is called only in tests, so a deployed router has no provider (`409 machine_not_configured`). | **Router changes** (R10): register `createProvider` and pass `localProviderUrl`. |

## Decisions (step 3)

"Kept" means the builder's implemented and tested behaviour is now the contract. "Deferred" items sit in contract
files of another domain; my recommendation is given for that owner.

### B1 (router core)

| ID | Item | Decision | Contract change |
|---|---|---|---|
| B1-1 | Machine image reference has no source | Keep the optional var `LUNAFOLD_MACHINE_IMAGE`. Setup sets it to release-digests.json `image.reference` (worklist S2). A mismatch → `security_event {event: "machine_image_mismatch", expected, actual}`. | config.md §4 (var and template); files-api.md §3.2 |
| B1-2 | `ProviderConfig` lacks `LOCAL_PROVIDER_URL` | The router passes `localProviderUrl` (R10). The `ProviderConfig` field goes into machine-provider.ts (another domain's file, below). | config.md §4; "Changes needed" 4 |
| B1-3 | Deny and step-up | Deny needs no step-up (it grants nothing); approve does. | files-api.md §2, §15; auth.md §4.1 |
| B1-4 | Second live device instance | Deferred to stream.md (owner of §1 close codes). Recommend keeping B1's behaviour. | none |
| B1-5 | `budget_exceeded` revoke reason | Deferred (stream.json `RevokeReason`). Recommend keeping `stop`. | none |
| B1-6 | Local grants use `prompt` | Deferred (stream.json `GrantReason`). Recommend keeping it. | none |
| B1-7 | `nextGrantReason` after bring-back | Deferred (modes.md). Recommend keeping it. | none |
| B1-8 | First-grant handoff event | Deferred (modes.md §5.2). Recommend keeping it. | none |
| B1-9 | Session registered without an ack | Deferred (stream.md). Recommend keeping it. | none |
| B1-10 | Deleting a session with a live lease | Keep: `409 invalid_state`. | files-api.md §8.9 |
| B1-11 | Missing `epochs` entry → `stale_epoch` | Deferred (state.md §13.4). Recommend keeping it. | none |
| B1-12 / B1 M8 | `historyMaxVersionsPerPath` only caps the listing | The cap must bound storage (MUST M8). Versions older than the newest N of a path are not listed, not restorable and not readable with `atSeq` (`404`), and GC does not keep their blobs alive (R8). | config.md §9 note; files-api.md §3.3 |
| B1-13 | Root entry version | Keep: the root's `version` is `headSeq`. | files-api.md §7.2 |
| B1-14 | Confirmed guard commits are not in the guard window | Deferred (state.md §9). Recommend keeping it. | none |
| B1-15 | Enrollment reuses the machine device | Keep: one machine device per deployment; its other tokens are revoked. | files-api.md §12 |
| B1-16 | Registering from a signed-in session | Keep: that session, no new cookie. | files-api.md §15 |
| B1-17 | Unsafe "text" types inline | Keep: html, htm, svg, xml, js and mjs are always `attachment`. The zip `Content-Disposition` must also carry the ASCII fallback (auth.md §9; R13). | files-api.md §9.1 |
| B1-18 | 1 MiB JSON cap has no name | `jsonBodyMaxBytes` = 1048576. | config.md §9; files-api.md §1 |
| B1-19 | Wrong WS subprotocol → `400 unsupported_version` before the upgrade | Already consistent with files-api.md §3.2. | none |
| B1-20 | App-password verification is not cached | Keep: no cache, so revocation is immediate. `lastUsedAt` is written at most once per `appPasswordTouchIntervalMs` (3600000; R1). | config.md §9; auth.md §7, §11 |
| B1-21 | `space_too_large` never emitted by the router | Deferred (state.md; a device warning). Recommend keeping it. | none |
| B1-22 | AdminTokenRequest responses carry the full type | Keep, except that web responses never carry `userCode` (R2). | files-api.json (userCode optional); files-api.md §15 |
| B1-23 | `revokeDeadlineMs` wording | modes.md §5.6 wins: the DO treats the lease as expired. | config.md §9 |
| B1-24 | Provider kind source | `LUNAFOLD_MACHINE_PROVIDER` only. Bootstrap's `machine.provider` selects what is minted. | config.md §4; files-api.md §15 |
| B1-25 | Enrollment code types | Keep: non-string → `422 invalid_request`; an invalid string → `401 code_invalid`. | files-api.md §12; auth.md §3 |
| B1-26 | `davName` start | Keep the `s` prefix. | files-api.md §6 |
| B1-Q1 | Who records the image digest | Setup, as Worker var `LUNAFOLD_MACHINE_IMAGE` (B1-1). | as B1-1 |
| B1-Q2 | Should deny require step-up? | No (B1-3). | as B1-3 |
| B1-Q3 | Local provider URL | `ProviderConfig.localProviderUrl` (B1-2). | as B1-2 |

### router-scaffold

| ID | Item | Decision | Contract change |
|---|---|---|---|
| RS-1 | WebDAV handler authenticates itself | Keep: `handleWebDav` authenticates through B1's `AppPasswordAuth`. | auth.md §7 |
| RS-2 | `appPasswordCacheTtlMs` owner | Replaced by B1's `appPasswordTouchIntervalMs`; there is no cache. | config.md §9 |
| RS-3 | Settings passed to WebDAV | Keep. | none |
| RS-4 | Dev config differs from the template | Keep; documented. | config.md §4 |
| RS-Q1 | litmus over HTTPS | Use `wrangler dev --local-protocol https` and `litmus --insecure` (R11). | none |
| RS-Q2 | B3 harness before B1's FilesService | Keep `src/webdav/dev`; R11 adds the run against the real FilesService. | none |

### B3 (WebDAV)

| ID | Item | Decision | Contract change |
|---|---|---|---|
| B3-1 | Base 5 (`seen`) on an absent path | Kept (B3): an absent path → `{absent: true}` before `seen`. | webdav.md §6 (base 5) |
| B3-2 | `If` truncated by a fixed client buffer | Kept: the cut last list is dropped; any other malformed header → `400`. | webdav.md §9 |
| B3-3 | Protected members in recursive subtrees | FilesService checks every entry a subtree change removes or creates (R5). Done in the fake. | webdav.md §1, §12.4; state.md text in "Changes needed" 1–3 |
| B3-4 | `appPasswordCacheTtlMs` owner | As RS-2. | config.md §9 |
| B3-5 | OPTIONS over `http:` | Kept: `403` (SEC-23 wins). | webdav.md §3 |
| B3-6 | §10 mapping gaps | Added `step_up_required` → 403, `dir_not_empty` → 409 and `method_not_allowed` → 405 (with `Allow`); `too_large` on COPY/MOVE/DELETE/LOCK → 403 with text. | webdav.md §10 |
| B3-7 | Details B3 chose | All kept: path-absolute `Destination`, either origin, GET 304 records `seen`, lock-null DELETE, LOCK on protected → 403, symlink PUT → 409, root `supportedlock`, href spelling, 64 `If` conditions, password trim, `Origin` → 403. | webdav.md §1, §3, §7.2, §7.4, §9 |
| B3-8 | Per-space dead-property cap is FilesService's | Kept. | none |
| B3-9 | COPY from a protected path refused for app passwords | Kept. | webdav.md §1 |
| B3-10 | Path rules in case-insensitive spaces | Folded comparison everywhere (S4; R6, C1). | webdav.md §1; pathrules.go; files-service.ts; "Changes needed" 2–3 |
| B3-11 | Base 6 `{any: true}` could overwrite | Kept: bases are pinned; own version → `{etag}`. | webdav.md §6 |
| B3-12 | Own-version rule before `seen` | Kept. | webdav.md §6 (bases 6 and 7) |
| B3-13 | Weak `If-None-Match`; unnamed parser bounds | Weak comparison kept. Named `webdavXmlDepthMax` = 64 and `webdavIfConditionsMax` = 64; B3 uses the names (R12). | config.md §9; webdav.md §9 |
| B3-Q1 | Base 5 on absent paths | As B3-1. | as B3-1 |
| B3-Q2 | Edge strips `#fragment`? | Deploy smoke only (not decidable locally); no contract change. | none |
| B3-Q3 | 8 MiB hash within Free's 10 ms CPU | Deploy smoke test (IM-22). If it does not fit, lower the Free `webdavPutMaxBytes`. | none |
| B3-Q4 | DO calls against the 1000-subrequest cap | Open research for the deploy smoke; B3's breadth-first listing stays bounded by `webdavPropfindMaxEntries`. | none |
| B3-Q5 | Issues 10–12 | As B3-10, B3-11, B3-12. | as above |
| B3-V | Still missing after verification | Free CPU smoke (deploy) and a live Finder mount (owner GUI) are outside local work. Protected subtree members: R5. | none |

### B2 (web page)

| ID | Item | Decision | Contract change |
|---|---|---|---|
| B2-1 | SheetJS caps have no names | `sheetInputMaxBytes`, `sheetDecompressedMaxBytes`, `sheetZipEntriesMax`, `sheetParseTimeoutMs`, `sheetRowsMax`, `sheetColumnsMax` (W1). | config.md §9; auth.md §9 |
| B2-2 | No web read of an admin-token request | SHOULD: web `GET /v1/admin-token-requests/{id}`, read only, never `userCode` or the token, never delivers (R3, W2). | files-api.md §2, §15; auth.md §4.1, §12; files-api.json |
| B2-3 | `subscribe reset: true` | Deferred (stream.md). Recommend keeping it. | none |
| B2-4 | Viewer close `4409` | Deferred (stream.md). | none |
| B2-5 | Page cannot read allowed agent modes | Kept: the page offers all modes; a refusal arrives as `mode_not_allowed`. | none |
| B2-6 | Mixed line endings | Most frequent ending. | files-api.md §11.2 |
| B2-7 | `hello.topics` unused | Deferred (stream.md). | none |
| B2-8 | Retry eligibility | The router's rule wins: `error` or any `paused` reason, then re-evaluate (W5). | files-api.md §10.7 |
| B2-9 | Web device name in conflict copies | Kept: the browser device type (passkey-name guess), reduced to `deviceName` characters. | files-api.md §11.1 |
| B2-10 | Inline PDFs | Kept (router `lib/http.ts:23-31` matches auth.md §9). | none |
| B2-11 | Zip pre-flight | Kept. | none |
| B2-12 | "Sanitizer" wording | Token-to-element rendering is allowed. | auth.md §9 |
| B2-13 | Device rename step-up | No step-up (router and page agree). | files-api.md §2 |
| B2-14 | `hasMoreBefore` with purged events | Router logic (`sessions/events.ts:105`): counts retained events only. | files-api.md §10.4 |
| B2-15 | `machine_busy` retryable | Keep `retryable`; clients resend only GETs and idem routes. | files-api.md §3.1 |
| B2-16 | Router requests to viewers | Deferred (stream.md §2). | none |
| B2-17 | CR-39 scope | Kept as the page does it. | files-api.md §11.1 |
| B2-18 | `machineDailyRunMaxS` range | Schema fixed: `0` or `600..86400`, matching config.md §6 and router `settings.ts`. | config.json, invalid example |
| B2-19 | `machineRegion` | From `FLY_REGION`; setup sets it (already in `setup/src/lib/wrangler-config.ts:46`). | config.md §6 |
| B2-20 | Sessions snapshot end marker | Deferred (stream.md §6). | none |
| B2-N1–N9 | Integration notes: build, share target, Worker security headers, inline PDF framing, `/sw.js` revalidation, env, RP ID, ports, mock cookie | All checked in the router. `index.ts:35` and `wrangler.json` `run_worker_first` handle the share target. `lib/http.ts` sets the headers and the PDF exception. `web/public/_headers` gives `/sw.js` `no-cache`. `env.ts` has `LUNAFOLD_RP_ID`. | none |
| B2-Q1 | iOS in-place editing through the WebDAV File Provider | **Owner decision** (product). | none |
| B2-Q2 | Image prompts (COULD) | Stays COULD; no v1 change. | none |
| B2-Q3 | Approve screen shows purpose | Yes, via B2-2. | as B2-2 |

### A1, A2, A3, C1, C2 (items on my contract files)

| ID | Item | Decision | Contract change |
|---|---|---|---|
| A1-6 | `LocalGuard.reason` lacks router guard reasons | The reason is `root_missing` or `batch_threshold`, or a `GuardReason` (with `confirmationId` set) (C2). | config.json; config.go; index.ts; config.md §3 |
| A1-9 | No download concurrency | Downloads use `uploadConcurrency`. | config.md §9 |
| A1-10 | `invalid_name` coverage | details `{path, rule}`; `rule` is a state.md §5 rule, `maxFileBytes`, or the router's error code. | files-api.md §3.2 |
| A1-11 | fakes.Storage gaps vs the router | The router already keeps the override, folds only when case-insensitive, and returns `not_found.details.path`. The fakes are not mine ("Changes needed" 5). | none |
| A1-18 | `IsNeverSynced` allocates | Fixed in pathrules.go; `TestPathRulesDoNotAllocate`. | pathrules.go |
| A1-Q | Writers include revoked devices? | `GET /v1/devices` lists revoked devices too; A1's default stays. | files-api.md §12 |
| A2-31 | Never-synced in agent namespaces | Yes: the router refuses never-synced paths in every namespace, with no override in agent namespaces (R7). Done in the fake. | webdav.md §12.4; "Changes needed" 1–2, 5 |
| A3-1 | `lunafold review` routes | Documented (`ReviewList`, `ReviewDecision`). | config.md §3 |
| A3-2 | Test hooks | Documented (`LUNAFOLD_TEST_HOOKS=1`). | config.md §3 |
| A3-4 | No user `PausedReason` | Internal to the laptop; no change. | none |
| A3-13 | Wrapper `local_resume` | `POST /v1/wrapper {sessionId}` semantics documented. | config.md §3 |
| A3-15 | `WrapperStopEvent` has no device name | Kept. | none |
| A3-16 | Bring-back wait | `wrapperBringBackPollMs` = 1000, `wrapperBringBackWaitMs` = 120000 (T2). | config.md §9 |
| A3-17 | `agent auth set` needs Fly ids | Kept: flags. | none |
| A3-24 | Control-socket body limit | `controlBodyMaxBytes` = 16777216 → `413 too_large` (T2). | config.md §3, §9 |
| A3-Q | Who rotates machine tokens | The runner rotates its own token. Admin rotation is setup's recovery path. The laptop CLI does not rotate in v1. | auth.md §11; files-api.md §12 |
| A3-x | `lunafold sync reject`, `app-passwords create` | `sync reject` is SHOULD (T1). The CLI has no `app-passwords create`; it is dropped from auth.md §7. | config.md §3; auth.md §7 |
| C1-1 | `localProviderUrl` | As B1-2. | as B1-2 |
| C1-2 | Own provider: start/stop/resize errors | Already consistent: start and stop → `409 machine_always_on`, resize → `501 not_supported`. | files-api.md §13 |
| C1-20 | `FLY_PLAN` unset → paid | Kept. | config.md §4 |
| C1-21 | Local provider poll interval | `localProviderPollMs` = 1000 (M1). | config.md §9 |
| C2-1 | `find_additional_modules` | Added to the template. | config.md §4 |
| C2-2 | release-digests.json format and writers | Deferred to the architecture owner. Recommend C2's format with release.yml as the only writer. | none |
| C2-3 | Passkey deletion in recovery | The recovery admin token may delete passkeys (S2, R4). | auth.md §4.2, §6, §11, §12; files-api.md §2, §15 |
| C2-4 | `MachineProviderSetup` too small | Deferred (machine domain). | none |
| C2-5 | No var for the expected image | `LUNAFOLD_MACHINE_IMAGE` (B1-1; S2). | config.md §4 |
| C2-6 | `machineRegion` cannot be set | Through the `FLY_REGION` var (already written by setup). | config.md §6 |
| C2-7 | Install script interface | Deferred (machine.md). | none |
| C2-8 | Numbers the contract lacks | `setupRouterHealthWaitMs`, `setupHttpAttempts`, `setupHttpTimeoutMs`, `setupArchiveMaxBytes`, `setupFlyAppNameAttempts`, `cliPollIntervalMs` (S4). `MACOSX_DEPLOYMENT_TARGET` is an **owner decision**. | config.md §9 |
| C2-9 | CLI behaviour setup relies on | Doctor's exit status is documented; the keychain read from stdin was already documented. | config.md §3 |
| C2-10 | Re-enrollment precedence | Runner order: stored token, then env token, then code; a `401` moves on. After recovery the new env token or code wins. | auth.md §3 |
| C2-11 | Keyring value | `CLOUDFLARE_AUTH_USE_KEYRING=true` (only true/false accepted). | config.md §4 |
| C2-12 | launchd PATH | `~/.lunafold/bin` plus the owner's PATH at setup, plus `CLAUDE_CONFIG_DIR` when set. | config.md §7 |
| C2-13 | Orphaned deploy token | Accepted: it expires after `flyTokenExpiryHours`. | none |
| C2-14 | No first-sync progress | Kept. | none |
| C2-15 | Unknown config fields | Readers ignore them; writers keep them. Both are already implemented (A3 `config.Update`, setup `mergeLaptopConfig`). | config.md §1 |
| C2-16 | How the version reaches the bundle | `--define LUNAFOLD_ROUTER_VERSION:'"<version>"'`, falling back to `0.0.0-dev` (R9, S3). | config.md §4; files-api.md §14.2 |
| C2-17 | Keyring migration | `npx wrangler auth keyring enable` note. | config.md §4 |
| C2-18 | `machine_busy` on stop | Kept: setup stops through Fly after `409`; the runner's SIGTERM path makes continuations. | files-api.md §13 |
| C2-19 | Fly org token left valid | **Owner decision** (DECISIONS.md open question 11). | none |

## Changes needed in other contract files

Exact text for the owners of these files. I did not edit them.

1. **contracts/state.md §4.2, step 2.** Replace the whole step with:

   > 2. Namespace exists (`404 not_found`); paths valid (`400 invalid_path`); never-synced check in every namespace
   >    (`422 never_synced_path`, §10.3; overrides only in spaces); in spaces the protected-path check (`403
   >    protected_path`, `403 step_up_required`, §10.4) on every entry a change removes or creates (the members of a
   >    recursive delete, of a move's source and of a replaced destination, and the copies a copy creates), in agent
   >    namespaces the layout check (`422 invalid_agent_path`, `403 forbidden` for class rules, §13.2). In a
   >    case-insensitive namespace both lists compare folded (§10.3).

2. **contracts/state.md §10.3.** After "Patterns use gitignore syntax and match at any depth.", insert:

   > In a namespace with `caseInsensitive: true` the list compares fold(path) (§5.3) with the folded patterns and
   > exceptions (Go `contract.IsNeverSyncedIn`, TS `isNeverSyncedIn` in files-service.ts), so `.ENV` is never synced
   > there. Agent namespaces apply the list too, with no override.

3. **contracts/state.md §10.4.** After "The router applies the check to commits, restores and WebDAV writes (§4.2
   step 2):", insert before the table:

   > In a case-insensitive space the list compares folded like §10.3 (`contract.IsProtectedIn`, `isProtectedIn`). A
   > recursive delete, a move or a copy is checked on every entry it removes or creates, not only on its own paths.

4. **contracts/ts/src/machine-provider.ts**, in `ProviderConfig`, add:

   ```ts
   /** `LOCAL_PROVIDER_URL` (config.md §4): base URL of the local provider's server; kind `local` only. */
   localProviderUrl?: string;
   ```

   **contracts/machine.md §5**: add "The router passes `LOCAL_PROVIDER_URL` as `ProviderConfig.localProviderUrl`.
   While it waits for a state, the local provider polls `GET /status` every `localProviderPollMs`."

5. **app/internal/contract/fakes/storage.go** (around line 529), to mirror `InMemoryFilesService.checkPathRules`:
   - Use `contract.IsNeverSyncedIn(target, <namespace caseInsensitive>)` and apply it in agent namespaces too, with no
     override.
   - For non-device principals in spaces, apply `contract.IsProtectedIn` to every member a recursive delete, move or
     copy removes or creates.

6. **stream.md, modes.md, state.md owners** (B1-4–9, B1-11, B1-14, B1-21, B2-3, B2-4, B2-7, B2-16, B2-20):
   recommendation only. Make the contract match the router's implemented and tested behaviour (B1.md and B2.md describe
   each item).

7. **architecture.md, machine.md** (C2-2, C2-4, C2-7): recommendation only. release.yml is the only writer of
   release-digests.json, in C2's format. Define `MachineProviderSetup` (region list, nearest region) and the install
   script's arguments in machine.md.

8. **conformance_test.go**: nothing. I added no root defs; the new examples use existing defs.

## Owner decisions

- iOS "Open in app" through the WebDAV File Provider (B2-Q1).
- Minimum macOS version (`MACOSX_DEPLOYMENT_TARGET`, C2 chose 13.0; C2-8).
- Fly org token left valid after setup (C2-19, DECISIONS.md open question 11).
- npm trusted publisher configured before the first release (C2 release notes).
