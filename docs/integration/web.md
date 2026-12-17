# Integration: web page (`web`, phase 2)

Owner: integration agent `web`. Paths: `router/web/`, this report. Ports: 18500–18599 (mock router 18510, vite dev
18500). Scratch: /private/tmp/claude-501/s/853416228596/scratchpad/integrate/web/.

Status: DONE. Every item below is done, refuted or superseded; nothing is left in progress. No process is left on
18500–18599.

## Plan (kept)

1. Read the web items: worklist-device.md "web" (1–2), worklist-router.md "web" (W1–W5), worklist-machine.md (none for
   web), security-router.md (F4 uses the page as its trigger), harness.md "Needs from components", B2.md.
2. Adapt to the phase 1 contract changes, then implement every item with a test that fails without it.
3. Security: confirm F4's page side, then fix or refute it.
4. Wiring: keep the mock router (`router/web/e2e/mock/`) in step with the contracts, switch to the readme agent's
   icon, build `router/web/dist` (served by the Worker: `router/wrangler.json` `assets.directory: ./web/dist`).
5. Run check:xlsx, typecheck, vitest, build and the full Playwright suite; refresh the screenshots.

## Items

### Device worklist (web)

1. **Snapshot marker (S19): done.**
   - `src/state/sessions.ts` `SessionsSnapshot` collects the ids of snapshot pages. On `snapshot.done: true` it drops
     held sessions that no page listed. Live changes (no `snapshot`) never drop.
   - `src/state/app.ts`: `onViewerMessage` applies it; `onViewerState` resets a half-received snapshot on any state
     other than open.
   - Tests:
     - test/state.test.ts "sessions snapshot marker (stream.md §6)" (2 tests: drop after a reconnect; no drop on live
       changes, and a snapshot cut by a reconnect does not count).
     - e2e sessions.spec.ts "after a reconnect, sessions the new snapshot does not list leave the list".
2. **Retry button: done.**
   - `RETRY_PAUSED_REASONS` = `machine_start_failed`, `input_timeout`, `agent_auth_failed`, `space_too_large`,
     `state_unavailable`. `canRetry` = `error` or `paused` with one of these. This is the same set as
     router/src/control/routes-sessions.ts:22.
   - The paused texts say what clears each reason. `open_in_stale_terminal`: close that terminal. `laptop_away`: wait
     for the laptop.
   - Tests:
     - test/state.test.ts "offers Retry only for the paused reasons an owner retry clears (modes.md §3.3), and the
       text says so".
     - e2e sessions.spec.ts "Retry is offered only for the paused reasons a retry clears" (no Retry for
       `open_in_stale_terminal` or `laptop_away`; `space_too_large` retries).
     - e2e sessions.spec.ts "paused and error reasons are explained" (`state_unavailable` shows Retry).

### Router worklist (web)

- **W1 SheetJS caps: done.**
  - `SHEET_LIMITS` is removed. `src/files/sheet.ts`, `src/files/zipGuard.ts` and `src/ui/files/previews.tsx` use
    `D.sheetInputMaxBytes`, `sheetDecompressedMaxBytes`, `sheetZipEntriesMax`, `sheetParseTimeoutMs`, `sheetRowsMax`
    and `sheetColumnsMax`.
  - Test: test/sheet.test.ts "takes its caps from the config.md §9 sheet* names" (accepts `sheetInputMaxBytes`, refuses
    one byte more, follows DEFAULTS), plus a decompressed-size boundary.
- **W2 Approve screen details: done.**
  - `src/api/routes.ts` `adminTokenRequest`. `src/ui/auth/ApproveScreen.tsx` `loadApproveDetails` shows Command
    (purpose), From (device name from `GET /v1/devices`, else the id) and Expires. The code is still typed. On 404/403
    the screen falls back to the code-only form.
  - Tests:
    - test/approve.test.tsx (2 tests: details shown and code still asked, the only requests are the read and
      `/v1/devices`; 404 and 403 give the code-only form).
    - e2e auth.spec.ts "approves with the user code after a step-up" checks purpose, device, expiry, and that the code
      is not shown.
- **W3 Protected members inside a folder: done.**
  - `src/files/fileOps.ts` `commitOne`: on `403 protected_path` it asks for the passkey and sends the same change once
    more with `allowProtected: true` and a new idempotency key. The reason is "Change protected files inside this
    folder (<details.path>)" for a move, copy or recursive delete, otherwise "Change a protected file (<path>)".
  - The same gap existed in two more places, fixed the same way:
    - New folder (`FilesScreen.tsx`) now goes through `commitOne`. Before, a folder inside `.claude` always failed.
    - Restoring a deleted folder (`DeletedScreen.tsx` `restoreDeleted`): on `step_up_required` it asks and restores
      once more ("Restore protected files inside this folder").
  - Tests:
    - test/upload.test.ts: "a protected file inside a folder: step-up once, then the same change again with
      allowProtected"; "a protected_path refusal is not retried when the owner cancels the passkey"; "restoring a
      folder with protected members asks for the passkey on step_up_required and restores again".
    - e2e files.spec.ts: "a protected folder that a move would create: the router refuses, the page steps up and sends
      it again" (router F1: `.claude/projects`); "a new folder inside a protected folder steps up and sends
      allowProtected".
- **W4 Folded pre-checks: done.**
  - `src/files/pathRules.ts` (new) gives the space's `caseInsensitive` flag: from the status the page holds, else
    `GET /v1/spaces`, default true (files-api.md §6).
  - Every page-side rule check uses `isProtectedIn`/`isNeverSyncedIn` with that flag: `touchesProtected`, the editor
    save options and banner, the Files pill, the file viewer banner and rename confirm, restore from history and from
    Recently deleted, and the upload checks (never-synced and protected).
  - Tests:
    - test/upload.test.ts: "protected rules fold in a case-insensitive space: .VSCODE/tasks.json needs a step-up
      there, not elsewhere" (commitOne and editor save); "restoring a deleted protected path asks for the passkey
      first, folded in a case-insensitive space"; `uploadProblem` `.ENV` asserts.
    - test/files.test.ts: `touchesProtected` with `.Claude/settings.json`.
    - e2e files.spec.ts "in a case-insensitive space a move to .VSCODE is protected: asks, steps up, then one commit
      with allowProtected".
- **W5 Retry for every paused reason: superseded, not done as written.**
  - modes.md §3.3, decisions-device and the router (routes-sessions.ts:22) allow an owner retry only for `error` and
    the five reasons. Showing Retry for every paused reason would offer a button the router answers with
    `409 invalid_state`.
  - Device web item 2 is implemented instead. The contract text still differs (request 1).

### Harness

- harness.md "Needs from components": "machine, web, setup: no needs".
- The harness copies `router/web/dist` into the run's router assets. The build is current.

### Security

- **F4 (SEC-18) page side: refuted. The router part is fixed by the router agent.**
  - The exploit needs a same-origin URL that serves a user file as script. router/src/worker/download.ts `servedType`
    now gives `text/plain; charset=utf-8` for every text type in both dispositions, never inlines
    html/htm/svg/xml/js/mjs, and sends nosniff, so `script-src 'self'` has nothing to load.
  - Inline script in the SVG document is blocked by the inherited page CSP.
  - SVG in `<img>` through a blob URL is accepted by auth.md §9 (the review lists it under "Accepted by the
    contracts").
  - The page builds the blob from the bytes with the type from the extension, so SVG previews keep working.
  - Test: e2e files.spec.ts "an SVG previews from its bytes while the router serves it only as a text/plain
    attachment (files-api.md §9.1)".
  - Deferred: the optional hardening (rasterized SVG previews). Neither the contract nor the finding requires it once
    the router fix is in.
- No other finding in security-router.md, security-device.md or security-supply.md touches `router/web`.

### Other changes made while wiring (each with a test)

- **Setup command.** The setup-link hints named `lunafold setup`, which does not exist. Setup's CLI is
  `npx lunafold init` (setup/src/args.ts USAGE); further devices get links from Passkeys → "Get a setup link".
  - Files: `SignInScreen.tsx`, `SetupScreen.tsx`.
  - Tests: e2e auth.spec.ts "a used setup code tells the owner to make a new link" and "a damaged setup link is
    refused before any request".
- **Icon switch** (readme.md "Brand").
  - `public/icons/icon.svg` is `docs/brand/lunafold-app-icon.svg` with `rx="112"` on the background rect. The PNGs
    are regenerated with `node scripts/make-icons.mjs` and were checked visually.
  - `Logo` (`src/ui/kit.tsx`) draws the five paths of `docs/brand/lunafold-mark.svg`.
  - Test: test/brand.test.tsx (2 tests).
- **Mock router in step with the contracts** (`e2e/mock/`):
  - subscribe snapshots with `snapshot: {done}`, `status.changed` and `files.changed`;
  - `/__mock/forget-session`;
  - the retry set;
  - the admin-token web view (no `userCode`, `token` or `tokenExpiresAt`); the seeded request expires 10 min after
    start;
  - served file types as `servedType`;
  - commit rules folded per space, covering members, copies, replaced destinations and `autoParents` folders in the
    router's order; moves create missing parents;
  - `retryable` taken from the contract's `ERROR_CODES`.
  - Test of the last point: e2e files.spec.ts "a folder read refused with a code the contract marks retryable is
    retried (files-api.md §3.2)".
- **Screenshots** in `router/web/screenshots/`: all 22 refreshed (new logo, approve and paused texts).

### B2 contract issues

- Settled by phase 1 and used by the page: 1 (sheet names), 2 (web read), 8 (retry set), 20 (snapshot marker).
- 3–7 and 9–19 are in no worklist. The page keeps the behaviour B2.md describes.

## Requests to other areas

1. **contracts (phase 3).** files-api.md §10.7, row `POST /v1/sessions/{id}/retry`.
   - Replace "clears `error` or `paused` (any reason)" with "clears `error`, or `paused` with `machine_start_failed`,
     `input_timeout`, `agent_auth_failed`, `space_too_large` or `state_unavailable` (modes.md §3.3)".
   - Keep "`409 invalid_state` otherwise".
   - The router, the page and the mock already follow this.
2. **Owner (readme.md open question 4).** The page now uses the new mark and app icon. If the owner keeps the old
   icon, restore the old `public/icons/icon.svg` and `Logo`, re-run `make-icons.mjs`, and drop test/brand.test.tsx.

## Contract changes beyond phase 1

None.

## Test results (2026-12-17, `router/web`)

| Check | Result |
|---|---|
| `npm run check:xlsx` | ok (0.20.3 from the CDN tarball) |
| `npm run typecheck` | clean (page, worker and node configs) |
| `npx vitest run` | 13 files, 206 passed (baseline: 11 files, 193) |
| `npm run build` | ok; start-up 86.9 KB gzip of the 110 KB budget |
| `npx playwright test` | 134 tests: 130 passed, 4 skipped (baseline: 120 tests, 116 passed, 4 skipped) |

The 4 skips are by design: screenshots run only on WebKit, and Web Share Target runs only on Chromium.
