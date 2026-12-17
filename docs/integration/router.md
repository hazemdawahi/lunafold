# Integration phase 2: router (router/ except router/web/)

Agent: router. Paths: `router/` except `router/web/` (`router/src/webdav/` included), this report. Ports: 18400-18499,
18600-18699. Scratch: /private/tmp/claude-501/s/853416228596/scratchpad/integrate/router/.
Status: DONE, with one open flaky test (see "Final test results").

## Baseline (before any change)

- `npm run typecheck`: 3 errors, all expected from phase 1 contract changes: `src/control/app.ts:560`
  (`appPasswordCacheTtlMs`, R1), `src/control/routes-auth.ts:605` (`userCode` optional, R2), `test/budgets.test.ts:19`
  (TS4114, machine worklist 4).
- `npx vitest run`: 29 files, 306 tests passed.

## Plan (order of work)

1. Compile fixes: R1, R2, machine worklist 4 (budgets.test.ts `ImageFake`).
2. R9 router version; R10 + machine worklist 1 (provider factory from `providers/`, `localProviderUrl`); machine
   worklist 2 (`sameImage`).
3. R12 (limit names), R13 (zip `Content-Disposition`), F4 (download types).
4. Path rules: R5 (F3), R6 (F2), R7 (device 8), R14, F1's router part (rules on `autoParents` parents), PathRules
   conformance test.
5. Auth: F6 (recovery deletes codes and ceremonies), R4 (S-1: recovery admin token deletes passkeys), R3 (web read of
   an admin-token request).
6. F5 (viewer sockets expire with 4401), F7 (lock block cap across UTC midnight).
7. Device worklist router items 1-7 (shutdown presence, metadata sessions, stale terminal pause, prompt delivery,
   snapshot marker, retry eligibility, space too large).
8. R8 (`historyMaxVersionsPerPath` bounds storage, MUST M8).
9. R11 (`test/webdav-real.test.ts`; litmus script against `wrangler dev --local-protocol https`).
10. Wiring job: assets config, share target, auth.md §9 headers, inline PDF framing, app-password hash parity with B3.
11. Full test run, `make router`, wrangler dev smoke run on 18400-18499 over https; re-read harness.md needs.

## Items

Status per item: done (with its test), refuted (with the reason) or deferred (with the reason). Test files are under
`router/`.

### Worklist router (docs/integration/worklist-router.md)

| Item | Status | Change | Test |
|---|---|---|---|
| R1 | done | `app.ts` `verifyAppPassword` writes `lastUsedAt` at most once per `DEFAULTS.appPasswordTouchIntervalMs` | `test/integration-auth.test.ts` "app-password lastUsedAt (R1)" |
| R2 | done | `routes-auth.ts`: `type AtrRow = AdminTokenRequest & {userCode: string}` in load/save/create; approve and deny answer `webAtrView(r)` (no `userCode`, `token`, `tokenExpiresAt`); the laptop's POST and GET keep the code | `integration-auth.test.ts` "gives the user code only to the requesting laptop…" (code matches `^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$`) |
| R3 | done | `GET /v1/admin-token-requests/{id}` allows `["laptop", "web"]`; a web read runs `expireAtr` (saved only when it expired), never delivers, answers `webAtrView`; another laptop still gets 404 | `integration-auth.test.ts` "lets the web page read a request…", "still answers 404 to a laptop that did not make the request" |
| R4 | done | `auth.issueAdminToken(issuer, at, expiresAt?, {recovery})` stores state `recovery` in `cred`; `fromToken` sets `principal.recovery = true`; recovery mints with it; `POST /v1/admin/rotate-token` carries it; `DELETE /v1/passkeys/{id}` allows `["web", "admin"]`, admin only with `recovery` (else `403 forbidden {required: ["web"]}`); `force=1` rule unchanged | `integration-auth.test.ts` "refuses passkey deletion to an admin token that no recovery minted", "lets the recovery admin token delete passkeys, the last one only with force=1, also after rotation", "does not give the recovery right to … a delivered admin token" |
| R5 | done | `files/commit.ts` `checkSpaceRules`: for non-device principals the protected check covers `[c.path, ...subtree]` for delete; for move/copy `[from, to, source members (move), mapped copies, replaced destination members unless case-only move]`, in the contract fake's order; restore keeps its step-up path | `test/integration-files.test.ts` "protected members of subtree changes (R5, F3)" (contract cases ported: delete, move, copy, move over `proj/.mcp.json`, `proj/src` move ok, web without and with step-up + `allowProtected`) |
| R6 | done | `checkSpaceRules` uses `isNeverSyncedIn`/`isProtectedIn` with `ci = n.case_insensitive === 1`; the git-authority skip uses `isProtectedIn(path, ci)` | `integration-files.test.ts` "folded path rules in case-insensitive spaces (R6, F2)" |
| R8 | done | `files/log.ts` `hidden(ns, head, e)`: a version with `historyMaxVersionsPerPath` newer commits of its path (counted from `e.version`; skipped when `head - e.version < N`) is hidden; `engine.stat` (entry/file `atSeq`) and restore answer `404 not_found {path}` for it, recursive restore leaves such paths at their current entry; GC marking (`Log.liveRefs`, newest first per path) counts `e` of the newest N commits and `v` of the newest N-1 | `test/integration-history.test.ts` (real N = 500: N+2 versions; restore, `entry?atSeq`, `file?atSeq` of the two oldest → 404; the oldest of the newest N readable and restorable; after `gcGraceDays` the two oldest blobs are gone, the shared newer one stays) |
| R7 | done | `evaluateCommit`: agent namespaces refuse every non-delete change whose written path is never-synced (`isNeverSyncedIn(path, false)`), `422 never_synced_path {path, pattern}`, no override; checked before the layout | `integration-files.test.ts` "never-synced paths in agent namespaces (R7)" (uses `config/skills/deploy/…`: the router's agent layout has no top-level `skills/`, see "Contract changes" below) |
| R9 | done | `app.ts`: `declare const LUNAFOLD_ROUTER_VERSION`; `ROUTER_VERSION` = the define or `"0.0.0-dev"`; used by `/v1/health` and `routerVersion` | `test/integration-machine.test.ts` "reports version 0.0.0-dev without the release define…" |
| R10 | done | `src/control/provider.ts` imports `createProvider` from `../../../providers/src/index.ts` and registers it at module load; passes `localProviderUrl`; cache key `kind|app|machine|plan|localUrl`; kind `none` or a factory that throws → null (`machine_not_configured`) | `integration-machine.test.ts` "provider factory (R10…)" (3 tests: real factory without test setup gives `own`, `local`, `fly`; none/local-without-URL → null; spy receives `localProviderUrl` and Fly vars, a changed URL or `FLY_PLAN` builds a new instance) |
| R11 | done | `test/webdav-real.test.ts` runs B3's client scenarios through the whole Worker (`exports.default.fetch`, `https://` URLs, the API-made app password): Finder (lock, refresh, chunked PUT, AppleDouble, GET and ranged GET), rclone (MKCOL, `X-OC-Mtime`, PROPFIND, MOVE, DELETE), PUT bases (If-Match, If-None-Match, another writer's version → conflict copy), locks (423 for another app password, holder writes, unlock, blind save → conflict copy), recursive DELETE/MOVE/COPY of a folder with protected members → 403 (not the CR-16 hold), app-password hash parity (5 spellings → 207, a changed character → 401); `scripts/litmus-real.sh [PORT]` runs litmus (Docker, `-i`) against `wrangler dev --local-protocol https` on 127.0.0.1 with a throwaway certificate | 6 tests pass; `sh scripts/litmus-real.sh 18410`: basic 16/16, copymove 13/13, props 33/33, locks 40/40, http 3/3 (one litmus warning: `delete_fragment`) |
| R12 | done | `worker/api.ts` uses `DEFAULTS.jsonBodyMaxBytes` (`limitName: "jsonBodyMaxBytes"`); `webdav/xml.ts` `DEFAULTS.webdavXmlDepthMax`; `webdav/ifheader.ts` `DEFAULTS.webdavIfConditionsMax` | `integration-files.test.ts` "JSON body limit (R12)"; `src/webdav/test/parsing.test.ts` "accepts webdavXmlDepthMax levels…", "accepts webdavIfConditionsMax conditions…" |
| R13 | done | `worker/zip.ts` builds `Content-Disposition` with `contentDisposition()` (ASCII fallback + `filename*`) | `integration-files.test.ts` "names a zip with an ASCII fallback and the UTF-8 form" (`Fotos – 2026`); `test/files.test.ts` zip header assertion updated |
| R14 | done | `webdav/guards.ts` `hits` uses `isProtectedIn`/`isNeverSyncedIn` with the space's flag, keeping the probe member check (no `ruleSpelling`) | `src/webdav/test/edge.test.ts` "allow case variants of exception paths, as FilesService does (R14)" |

### Worklist machine, router section (docs/integration/worklist-machine.md)

| Item | Status | Change | Test |
|---|---|---|---|
| 1 Provider factory | done | as R10 | as R10 |
| 2 Image check | done | `machine.ts` `refreshStatus`: `!sameImage(expected, st.image)` (guard `st.image !== null` kept); `vitest.config.ts` `LUNAFOLD_MACHINE_IMAGE` is now a digest-pinned reference | `integration-machine.test.ts` "accepts the same digest under another registry spelling, and a provider that reports no image", "raises machine_image_mismatch for another digest" |
| 3 Router version | done | as R9 | as R9 |
| 4 Contract fake | done | `test/budgets.test.ts`: `ImageFake` removed, `fake.image` set on a plain `FakeMachineProvider` | budgets.test.ts passes; no TS4114 |

### Harness needs (docs/integration/harness.md "Needs from components")

| Need | Status | Change | Test |
|---|---|---|---|
| R1 provider factory | done | as R10 | as R10; the harness's own router.test.ts |
| R2 WebDAV GET hangs the Worker | confirmed (`test/webdav-real.test.ts` failed with "The Workers runtime canceled this request because it detected that your Worker's code had hung") and done | `webdav/get.ts`: the body of `openRead` goes into the Response as is (`withLength`, the second `FixedLengthStream` behind an unawaited `pipeTo`, removed); Content-Length stays set from the result | `webdav-real.test.ts` Finder test (GET, ranged GET, then more requests); B3's 182 WebDAV tests still pass |

### Wiring job

| Item | Status | Evidence |
|---|---|---|
| `setProviderFactory(createProvider)` by relative path, `LOCAL_PROVIDER_URL` | done | R10; bundles under wrangler dev (the litmus run starts the real Worker), vitest and tsc |
| assets: `./web/dist`, SPA, `run_worker_first` for `/v1/*`, `/dav`, `/dav/*`, `/share-target` | already in `wrangler.json` (B1/B2) | litmus run: `GET /some/client/route` serves index.html; `/v1/*` and `/dav/*` reach the Worker |
| `POST /share-target` → 303 `/#/share?error=no_service_worker` without reading the body | already in `src/index.ts` (B1) | `test/smoke.test.ts` "bounces the share target…"; litmus run checks the 303 under wrangler dev |
| auth.md §9 headers on Worker responses | already in `lib/http.ts` (B1) | `smoke.test.ts` (X-Frame-Options); litmus run checks X-Frame-Options, CSP and HSTS on `/v1/health` |
| inline PDF framable | already in `worker/download.ts` + `lib/http.ts` | `integration-files.test.ts` "lets the page frame an inline PDF only…" (inline: no X-Frame-Options, `sandbox; frame-ancestors 'self'`; attachment: DENY, `sandbox`) |
| PathRules conformance | done | `test/integration-pathrules.test.ts`: a sample of every pattern of `contracts/examples/state/PathRules.json` through the commit API (never-synced refused to the laptop, protected refused to a web session, exceptions accepted); `tsconfig.json` gains `resolveJsonModule` |
| B3 known gaps (protected members, case-insensitive rules) | done | R5, R6 |
| `historyMaxVersionsPerPath` on stored versions (B1 M8) | done | R8 |
| app-password hashing identical to B3 | refuted as a gap: `lib/crypto.ts` and `webdav/auth.ts` normalize the same way (trim, drop `lfp-`, lower-case, keep `[a-z0-9]`, `i`/`l`→`1`, `o`→`0`, 28 characters) then SHA-256 | `webdav-real.test.ts` "accepts the API's app password in every spelling…" |
| https for local runs; wrangler dev smoke on my ports | done | `scripts/litmus-real.sh 18410` (`--local-protocol https`, 127.0.0.1:18410, inspector 18411, `--persist-to` in scratch); process stopped, image removed |

### Worklist device, router section (docs/integration/worklist-device.md)

| Item | Status | Change | Test (`test/integration-sessions.test.ts` unless named) |
|---|---|---|---|
| 1 Laptop shutdown | done | `ws.ts`: `presence.sleeping {reason: shutdown}` from a laptop is handled like `system_sleep` (no `forbidden`) | "1: handles a laptop's presence.sleeping {reason: shutdown}…" (ack, presence `sleeping`, machine pre-started, after the release the machine gets `lease.granted` with the continuation) |
| 2 Metadata sessions | done | `sessions.ts`: `machineTarget` returns `wait` for a `metadata` session whose laptop is online; `evaluate` sends `session.upload_request {scope: resume}` once per need (`SessionRec.uploadRequested`, reset when the need ends, on retry and on a re-register with full state) and starts the machine, no grant; `machineWanted` counts `wait`; the old upload request at machine grant time is gone; `device.ts onRefused`: an `error` answer → sticky `paused(state_unavailable)`; a re-register with `stateSync ≠ metadata` clears it | "2: asks the laptop for a metadata session's state once…", "2: an error answer to the upload request pauses…" |
| 3 Stale terminal | done | `desired()`: attached laptop present, `wrapped: false`, no `tui` lease of it → `paused(open_in_stale_terminal)`; `routes-sessions.ts attachedBlocks` still answers `409 open_in_terminal` in that state; `onRegister` re-evaluates on attachment changes (unchanged) | "3: pauses with open_in_stale_terminal…" |
| 4 Prompt delivery | done | `sessions.ts deliver`: a `tui` lease gets `session.prompt` only when the session is attached to the holder through a wrapper and the holder has capability `prompt_injection` | "4: sends no session.prompt to a tui lease…"; `test/sessions.test.ts` and `test/verify-sessions.test.ts` delivery tests now attach a `prompt_injection` wrapper |
| 5 Snapshot marker | done | `sessions.ts snapshot()`: every page carries `snapshot: {done}`, `true` on the last; an empty snapshot is one page; live `sessions.changed` unchanged | "sends an empty snapshot as one page…", "marks 2.5 pages done false, false, true; live changes carry no snapshot" |
| 6 Retry eligibility | done | `routes-sessions.ts retry`: fresh `derive`; `error` or `paused` with `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large`, `state_unavailable` (modes.md §3.3); else `409 invalid_state {state}`; resets `uploadRequested` so `state_unavailable` sends the request again | "6: retries error and the retryable pauses only…" (all 11 PausedReasons, typed as an exhaustive record) |
| 7 Space too large | done | `sessions.ts applyEvent`: `session.error` with `insufficient_storage` and `details.limitName = machineSpaceMaxPercent` sets sticky `space_too_large` (no `errorReason`); `app.changeMode` → `sessions.onModeChange` clears it | "7: insufficient_storage for machineSpaceMaxPercent pauses…" (retry → `handoff`; mode change clears) |
| 8 Never-synced in agent namespaces | done (R7) | as R7 | `integration-files.test.ts` R7 test, plus `config/.env` → `422 never_synced_path` |
| 9 Protected paths in recursive changes | done (R5) | as R5 | as R5 |
| 10 Case-insensitive rules | done (R6) | as R6 | as R6 |

### Security findings (docs/integration/security-router.md; security-supply.md S-1, S-2 router part)

| Finding | Confirmed | Status | Test |
|---|---|---|---|
| F1 `.claude/**/memory/**` | yes: `isProtected(".claude/skills/memory/SKILL.md")` is false in `contracts/ts/src/index.ts` (the rule is still in all four contract copies) | router part done: non-device principals may no longer create protected directories through `autoParents` (`checkSpaceRules` adds the missing ancestors of the written path), which closes path (c) when `.claude/skills/` does not exist yet; the rule itself is a contract change (request below); the router uses the contract's `PATH_RULES`, so it follows the change with no code change | `integration-files.test.ts` "protected directories autoParents would create (F1)" |
| F2 case variants | yes (worklist R6) | done (R6) | as R6, plus web session without step-up: `.Claude/settings.json`, `.MCP.json` → 403 |
| F3 subtree members | yes (worklist R5) | done (R5) | as R5 |
| F4 download types | yes: `servedType("a.js", …)` gave `text/javascript` | done: `worker/download.ts` serves every text-table extension as `text/plain; charset=utf-8` in both dispositions (html, htm, svg, xml, js, mjs still always attachment); the table is now a set of extensions | `integration-files.test.ts` "serves every text type as text/plain in both dispositions…"; `test/files.test.ts` html assertion updated |
| F5 viewer sockets outlive the session | yes: `hub.toViewers` and `viewerMessage` never looked at `websess` expiry | done: `hub.ts` caches each viewer's session expiry and re-reads the row when it passes (`viewerLive`: expired → row deleted, close 4401) before every push; `ws.ts viewerMessage` closes 4401 on an expired session; maintenance `prune` deletes expired `websess` rows and closes their viewers 4401 | `test/integration-expiry.test.ts` "closes viewers whose web session expired, on their next message and on the next push", "keeps a sliding session alive, then prune closes it at the absolute limit" |
| F6 recovery keeps codes | yes: `recoverDeployment` deleted no `code`/`ceremony` rows | done: the recovery transaction deletes `code` and `ceremony` | `integration-auth.test.ts` "revokes pending enrollment and setup codes and open ceremonies" |
| F7 lock block cap resets at UTC midnight | yes: the window started only at acquisition, keyed by acquisition day | done: `files/locks.ts` starts the per-day window (`startBlockClock`, key holder+ns+path+UTC day) at acquisition, at every refresh and at the first blocked device commit of the day | `integration-expiry.test.ts` "refresh after midnight starts a new window…", "a device blocked first after midnight…" |
| S-1 (supply) recovery passkeys | yes (`DELETE /v1/passkeys` was web-only) | done (R4) | as R4 |
| S-2 (supply) image digest, router part | yes | done (machine 2) | as machine 2 |

## Mutation check

`scratchpad/integrate/router/mutate.py` reverts one change at a time in a scratch copy of `router/` and runs the test
named for it; each run failed, as it must: D1, D2 (wait, error answer), D3, D4, D5, D6, D7 (event, mode change), R8
(stat, restore, GC), harness R2, F5 (push, message, prune), F6, F7 (refresh, first block), R1, R4, R5/F1, R6, R7, F4,
R13, machine 2. Not reverted one by one: R2/R3 (`webAtrView`, asserted with `toEqual` on the whole body), R9, R10,
R12, R14 (their tests assert the new names and values directly).

## Requests to other areas

1. **contracts (F1).** Replace the protected exception `.claude/**/memory/**` with `.claude/agent-memory/**` (or drop it)
   in `contracts/ts/src/index.ts` `PATH_RULES.protectedExceptions`, `contracts/examples/state/PathRules.json`,
   `app/internal/contract/pathrules.go` `ProtectedExceptions` and `contracts/state.md` §10.4. The router reads the
   contract's rules, and `test/integration-pathrules.test.ts` follows the JSON, so nothing changes in `router/`.
2. **contracts (retry).** `contracts/files-api.md` §10.7 row `POST /v1/sessions/{id}/retry` says "clears `error` or
   `paused` (any reason)"; modes.md §3.3 and worklist-device router 6 allow only `error` and `paused` with
   `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large`, `state_unavailable`. The router
   follows modes.md; change files-api.md §10.7 to the same list ("`409 invalid_state` for any other state or reason").
3. **web (retry button).** Show Retry only for those states (the router answers `409 invalid_state` to the others,
   e.g. `laptop_away`, `open_in_stale_terminal`, `budget_exceeded`).
4. **contracts (state.md §4.2 step 2, F1).** Add: "for principals other than devices, the protected check also covers
   the ancestors `autoParents` would create"; the contract fake `InMemoryFilesService.checkPathRules` should do the same
   (the router does).
5. **contracts (state.md §11.3, F7).** Say when a WebDAV lock's per-day block window starts: at acquisition, at each
   refresh, or at the first commit it blocks, whichever comes first in that UTC day.
6. **contracts (worklist R7 test path).** The router's agent layout has no top-level `skills/`; agent skills live under
   `config/skills/…` (the router test uses that).

## Contract changes beyond phase 1

None made: `contracts/` is read-only here. The behaviours above that the contract text does not state yet (requests
4 and 5, the F5 viewer close with 4401 when the web session expires, the order of protected checks taken from the
contract fake) are what the router implements.

## Final test results

- `npm run typecheck`: clean (the earlier `providers/src/fly/provider.ts` TS2420 is gone after the machine agent's change).
- `make router` / `npx vitest run`: 37 files, 356 tests; passed in 4 of the last 5 full runs. **Open:** in some full-suite
  schedules `test/sessions.test.ts` "survives eviction mid-operation: state reloads from SQLite and the outbox is resent"
  (a B1 test) hangs until the timeout (also with `--testTimeout 20000`); it takes 20 ms when it passes and passed 10 of 10
  runs alone and in every half of the suite. Cause not found; whether it predates phase 2 is not known.
- `npx vitest run src/webdav`: 12 files, 182 tests passed.
- `sh scripts/litmus-real.sh 18410` (wrangler dev, https, 127.0.0.1:18410/18411): health, §9 headers, share target, SPA
  fallback ok; litmus basic, copymove, props, locks, http all passed. The wrangler process was stopped; the Docker image
  `lunafold-int-router-litmus` was removed.
