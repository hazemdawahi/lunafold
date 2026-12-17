# Security review: router (router/src, router/src/webdav, router/web)

Agent: sec-router. Phase 1 of integration: a read-only security review. No code or contract was changed; this file is
the only output. Scratch probe: /private/tmp/claude-501/s/853416228596/scratchpad/integrate/sec-router/probe.mts.
It imports the repo's `isProtected`, `isNeverSynced` and `servedType` and prints their results. Run it with
`node --experimental-transform-types`.

## Status

Done (2026-12-17). 7 findings: 1 critical, 1 high, 4 medium, 1 low. Each one was traced through the code end to end.
The pure-function facts (path rules, served content types) were confirmed with the scratch probe. The HTTP-level tests
below have not been written yet; that is phase 2. Areas not reviewed in depth are listed at the end.

| # | Severity | Finding | Main file |
|---|---|---|---|
| F1 | critical | The protected-path exception `.claude/**/memory/**` un-protects project skills, agents and commands, so code runs on the laptop (SEC-1 reopened) | contracts PATH_RULES; router/src/control/files/commit.ts:192 |
| F2 | high | Case variants (`.Claude/settings.json`, `.MCP.json`, `.ENV`) pass `checkSpaceRules` in case-insensitive spaces, so a web session writes protected files without step-up | router/src/control/files/commit.ts:176-199 |
| F3 | medium | Recursive delete, move and copy change protected members unchecked; this can launder machine-written protected files past laptop review | router/src/control/files/commit.ts:192, webdav/delete.ts:30, webdav/copymove.ts:90-122 |
| F4 | medium | File downloads keep executable or markup types (`text/javascript`, `text/html`, `image/svg+xml`), which breaks SEC-18 and gives a same-origin script gadget | router/src/worker/download.ts:86 |
| F5 | medium | Viewer WebSockets outlive web-session expiry (no 4401 on expiry) | router/src/control/ws.ts:366-368, hub.ts:99-111 |
| F6 | medium | Recovery leaves outstanding enrollment and setup codes valid, so the attacker gets a device token or passkey after recovery | router/src/control/routes-auth.ts:204-214 |
| F7 | low | The WebDAV lock block cap (`webdavLockBlockMaxS`) is lost after UTC midnight, so one refreshed lock blocks device commits forever | router/src/control/files/locks.ts:141-146, 160-167, 197-205 |

## Findings

### F1 (critical): `.claude/**/memory/**` un-protects executable Claude configuration

- **Where**
  - The rule is the same in all four copies:
    - contracts/ts/src/index.ts:923-926 (`protectedExceptions`);
    - contracts/examples/state/PathRules.json:15;
    - app/internal/contract/pathrules.go:27 and 43;
    - contracts/state.md:411.
  - Enforced in the router at router/src/control/files/commit.ts:192 (`isProtected`) and router/src/webdav/guards.ts:24-35 (`refuseProtected`).
  - Enforced on the laptop at app/internal/sync/apply.go:471-473 (`needsReview`, which uses `contract.IsProtected`).
- **Fact (probe)**
  - These paths all return `false` from `isProtected`:
    - `.claude/skills/memory/SKILL.md`
    - `.claude/agents/memory/evil.md`
    - `.claude/commands/memory/go.md`
    - `proj/.claude/skills/memory/SKILL.md`
  - The reason: the exception matches any `memory` segment below `.claude`.
  - Meanwhile `.claude/agent-memory/reviewer/MEMORY.md` returns `true`, yet the real project subagent memory directory is `.claude/agent-memory/<agent>/` (docs/research/claude-state.md:147). So the exception misses the directory it seems meant for, and opens skill, agent and command folders that happen to be named `memory`.
- **Attacker, and what they control**
  - (a) A prompt-injected or compromised agent on the cloud machine. It needs no credential: it writes files in the space and the machine syncer commits them.
  - (b) An app password (WebDAV).
  - (c) A stolen web-session cookie without a step-up.
- **Steps**
  1. The writer creates `.claude/skills/memory/SKILL.md` (Claude Code's skill layout is `skills/<name>/SKILL.md`, docs/research/fly.md:408-416). It contains:
     - a `description` that makes Claude use it for any task;
     - frontmatter `hooks` (hooks live in skill and subagent frontmatter, docs/research/claude-state.md:517-518) and/or `allowed-tools`.
  2. How each attacker gets the file in:
     - (a) The machine commits it. Devices may write protected paths anyway, but the point is that the laptop does not hold it for review, because `IsProtected` is false.
     - (b) WebDAV: `MKCOL /dav/<space>/.claude/skills/memory` and `PUT .../SKILL.md`. Both pass `refuseProtected`, including its `lunafold-probe` member check. This needs `.claude/skills/` to exist already, because MKCOL of `.claude` itself is refused.
     - (c) `POST /v1/ns/<spc>/commit` with `options.autoParents: true` and no `allowProtected`. `checkSpaceRules` checks only `c.path`. `ensureParent` (commit.ts:436-444) then creates the protected directories `.claude` and `.claude/skills` with no rule check.
  3. The laptop applies the change (A1 holds only machine changes to protected paths, and this path is not protected). The next Claude Code session in that project loads the skill, so its hooks or pre-approved tools run on the Mac.
- **Impact:** code execution on the owner's laptop from a prompt injection on the cloud machine, an app password, or a cookie without step-up. This is exactly the blocker SEC-1 closed (docs/reviews/contracts-security.md). The accepted residual risk (state.md:425-427: CLAUDE.md and the `memory/**` class steering agent turns) covers notes, not hooks or tool grants.
- **Rule broken:** state.md §10.4 intent ("files that make tools run code or change agent behaviour with no owner action"); auth.md §12 (app password: never protected paths; web: step-up + `allowProtected`).
- **Fix (contract change first):**
  - Replace `.claude/**/memory/**` with the exact notes directory, `.claude/agent-memory/**`, or drop the exception. Change state.md §10.4, PathRules.json, TS `PATH_RULES` and Go `ProtectedExceptions` together.
  - Also apply the rules to directories that `autoParents` creates (commit.ts:436-444).
- **Tests that fail today:**
  - `isProtected(".claude/skills/memory/SKILL.md") === true` (TS and Go).
  - Web session without step-up: commit `put .claude/skills/memory/SKILL.md` with `autoParents` expects `403 protected_path` (today 200).
  - App password, with `.claude/skills/` seeded by the laptop: `MKCOL` and `PUT` expect 403 (today 201).
  - A1: a machine-written `.claude/skills/memory/SKILL.md` expects a pending review (today it is applied).

### F2 (high): case variants bypass protected and never-synced rules in the commit API

- **Where:** router/src/control/files/commit.ts:176-199. `checkSpaceRules` calls `isNeverSynced(written)` and `isProtected(t)` on the request's spelling. The matcher (contracts/ts/src/index.ts:929-947) is case-sensitive, and spaces are case-insensitive by default (routes-auth.ts:164). Known as B3 contract issue 10 (docs/build/B3.md:145-150); B3 fixed it for WebDAV only (webdav/guards.ts `ruleSpelling`/`foldPath`).
- **Fact (probe):** these return `false`:
  - `isProtected(".Claude/settings.json")`, `isProtected(".MCP.json")`, `isProtected(".Git/config")`;
  - `isNeverSynced(".ENV")`, `isNeverSynced(".Env.local")`, `isNeverSynced("ID_RSA")`.
- **Attacker:** a stolen web-session cookie without step-up, a CSRF-free same-origin script (see F4), or any commit-API principal that is not a device.
- **Steps**
  1. Pick a project in a case-insensitive space with no `.claude` entry yet. If `.claude` exists, `foldClash` gives 409.
  2. `POST /v1/ns/<spc>/commit` with `put .Claude/settings.json` (a project `hooks` block) and `autoParents: true`. There is no `allowProtected` and no step-up. Result: 200.
  3. The laptop (default case-insensitive APFS) writes `.Claude/settings.json`, which is the file Claude Code opens as `.claude/settings.json`, so the hooks run at the next session.
  4. Same for `.MCP.json` and `.VSCODE/tasks.json`. Never-synced variants (`.ENV`, `Id_Rsa`, `KEY.PEM`) are also stored and synced.
- **Impact:** SEC-1 step-up bypass, leading to code execution on the laptop.
  - Machine writers: A1's `needsReview` (app/internal/sync/apply.go:471-473) also uses the case-sensitive Go `IsProtected`. So a machine's `.Claude/settings.json` is applied without review too.
  - That part needs the same fold in A1 (area agent for app/internal/sync).
- **Rule broken:** state.md §10.4 table (web: `allowProtected` + step-up, else 403); §10.3 never-synced; §5 fold semantics (state.md:197-201) make `.Claude` and `.claude` the same entry.
- **Fix:** in `checkSpaceRules`, when `n.case_insensitive === 1`, match the rules against the request spelling and the folded spelling, as webdav/guards.ts does. Better: put a `caseInsensitive` flag into the shared `isProtected`/`isNeverSynced`, and Go's, so the router, WebDAV and A1 agree.
- **Tests that fail today:** a web session without step-up commits `put .Claude/settings.json`, and expects `403 protected_path`. Same for `.MCP.json`. A commit of `put .ENV` expects `403 never_synced_path`. All return 200 today.

### F3 (medium): protected members of recursive delete, move and copy are not checked

- **Where**
  - router/src/control/files/commit.ts:192 checks only `[c.path]` or `[c.from, c.to]`, while `stage()` deletes, moves or copies whole subtrees (commit.ts:450, 495-512).
  - WebDAV relies on that: webdav/delete.ts:30 and webdav/copymove.ts:90-92 check only the request paths. Overwrite deletes the destination recursively at copymove.ts:109 and 122.
  - Known as B3 contract issue 3 (docs/build/B3.md:123-127).
- **Attacker:** an app password, or a web session without step-up.
- **Steps**
  - Deletion:
    1. The laptop syncs `proj/` with `proj/.claude/settings.json` (permission deny rules, hooks) and `proj/.git/config`.
    2. `DELETE /dav/<space>/proj` (PROPFIND first, so the app-password `recent_other_writer` guard sees the etags), or a web commit `{op:"delete", path:"proj", recursive:true}`.
    3. The protected members are deleted, and the laptop applies the deletes.
  - Laundering past review:
    1. A machine commits `x/.claude/settings.json` with hooks; the laptop holds it for review.
    2. A web session or app password moves or copies `x` to `y`.
    3. The new entry `y/.claude/settings.json` has a non-machine writer, so the laptop applies it without review.
  - Limits: the mass-delete and mass-change guards (commit.ts:563-582) stop subtrees above `max(50, 30%)` files, so this works on small subtrees and nested projects.
- **Impact:** principals that must never change protected paths delete or relocate them, removing security settings or Git config. Combined with any machine write, it brings hook files onto the laptop past A1 review.
- **Rule broken:** state.md §10.4 (app password: `403 protected_path`; web: step-up + `allowProtected`); auth.md §12.
- **Fix:** in `checkSpaceRules` (or in `stage()`, where the subtree is already enumerated with the `commitMaxAffectedEntries` bound, commit.ts:139-146), apply the protected and never-synced rules to every member path a recursive change removes or creates. Do the same for Overwrite deletes. Apply them to auto-created parents as well (F1).
- **Tests that fail today:**
  - Seed `proj/.claude/settings.json` and `proj/a.txt` from the laptop. A web session without step-up commits a recursive delete of `proj` and expects `403 protected_path {path:"proj/.claude/settings.json"}` (today 200).
  - An app password sends `DELETE /dav/<space>/proj` and expects 403 (today 204).
  - A web move `x` to `y` over a held machine file expects 403 without step-up.

### F4 (medium): downloads keep `text/javascript`, `text/html`, `image/svg+xml`, `application/xml`

- **Where:** router/src/worker/download.ts:86 (`servedType`). The TEXT table (download.ts:10-42) maps types as follows:
  - `js`/`mjs` to `text/javascript`;
  - `html` to `text/html`;
  - `svg` to `image/svg+xml`;
  - `xml` to `application/xml`;
  - `php` to `application/x-httpd-php`.

  Only the inline branch rewrites to `text/plain`. Because HTML, SVG, XML and JS fall back to attachment, they keep their real type.
- **Fact (probe):** `servedType("a.js", "attachment" or "inline")` returns `text/javascript; charset=utf-8`. Likewise `a.html` gives `text/html; charset=utf-8`, `a.svg` gives `image/svg+xml`, `a.xml` gives `application/xml`, and `a.php` gives `application/x-httpd-php`.
- **Attacker:** any writer of space files: an agent (including a prompt-injected one), an app password, a shared folder, or a git checkout.
- **Steps**
  1. The writer adds `p/x.js` (script) and `p/a.svg` containing `<script href="https://<host>/v1/ns/<spc>/file?path=p/x.js"/>`.
     - The URL must be absolute, because a `blob:` document cannot resolve relative URLs.
     - An agent on a device can read the host and the space id: the device config has `routerUrl` and `spaces[].spaceId` (contracts/config.md:17, 22), and the machine has `LUNAFOLD_ROUTER_URL`.
     - An app-password attacker knows the host but needs the space id from elsewhere.
  2. The owner previews `a.svg`. The page shows it as a same-origin `blob:` URL in `<img>`:
     - router/web/src/ui/files/previews.tsx:50 and 65;
     - blobPolicy.ts:4 allows SVG for `<img>`, as the contract does;
     - agent image blocks go the same way through ui/sessions/content.tsx:40 with the agent-chosen `mimeType`.
  3. The owner uses the browser's "Open image in new tab". The SVG document runs in the app origin. Its `script-src 'self'` allows `/v1/ns/.../file?path=p/x.js`, because the file is served as a JavaScript MIME type, which nosniff accepts, and CORP is same-origin.
  4. The script runs with the session cookie. It can read every file, start agent sessions with chosen prompts and answer requests that need no step-up, and it can leak data through navigation.
- **Impact:** stored XSS in the app origin. The whole page CSP rests on user files never being served as script; this response type breaks that. It needs one user gesture.
- **Rule broken:** auth.md §9 SEC-18: "text types always go out as `text/plain; charset=utf-8` (never `text/html`, `image/svg+xml`, `application/xml`, `text/javascript`)"; files-api.md §9.1. B1 issue 17 records the deviation.
- **Fix:** `servedType` returns `text/plain; charset=utf-8` for every TEXT-table entry in both dispositions, as webdav/mime.ts already does. Optional hardening: rasterize SVG previews, or show them from the sandboxed router URL instead of a same-origin blob.
- **Test that fails today:** `GET /v1/ns/<spc>/file?path=a.js`, with and without `disposition=inline`, expects `Content-Type: text/plain; charset=utf-8`. Same for `.mjs`, `.html`, `.svg`, `.xml`, `.php`.

### F5 (medium): viewer WebSockets survive web-session expiry

- **Where**
  - router/src/control/ws.ts:366-368: `viewerMessage` only checks that the `websess` row exists, never `sessionExpiresAt` (auth.ts:32-34).
  - hub.ts:99-111: `toViewers` and `toSessionViewers` push with no session check.
  - Expired rows are deleted only when the cookie is presented over HTTP (auth.ts:217-219). maintenance.ts:85-86 prunes codes and ceremonies, but not web sessions.
  - `closeViewer` runs only on logout, web-session revoke and passkey delete.
- **Attacker:** someone holding a stolen `__Host-lf_session` cookie, for example from a borrowed device or a backup.
- **Steps**
  1. Open `/v1/ws/view` with the cookie and `Origin: <LUNAFOLD_ORIGIN>`. A non-browser client can set Origin.
  2. Subscribe to sessions and `files:` topics.
  3. Keep the socket alive past `lastUsedAt+7d` and `createdAt+30d`.
  4. The socket keeps receiving live agent output, permission and elicitation text, file-change events and status, and its messages are still handled.
- **Impact:** automatic expiry, the only defense when the owner never notices the theft, does not end a stolen session's live access.
- **Rule broken:** auth.md §5 ("Expired or revoked → 401 unauthorized (WebSocket: close 4401)"); stream.md:103 (4401 on "web session expired").
- **Fix**
  - Keep `expiresAt` in the socket info at upgrade, and update it on touch.
  - In `viewerMessage`, and before each push in `toViewers`/`toSessionViewers`, close expired sockets with 4401 (and delete the row).
  - Add a maintenance sweep for expired viewers and `websess` rows.
- **Test that fails today:** open a viewer socket at T. Advance the clock past `createdAt + 30d`, with no HTTP use. Then:
  - send `hello` or a subscribe message: expect close 4401;
  - trigger `files.changed`: expect no delivery.

  Today both work.

### F6 (medium): recovery does not revoke outstanding enrollment and setup codes

- **Where:** router/src/control/routes-auth.ts:204-214. The recovery transaction deletes `cred`, `websess`, `apppw` and `atr`, but not `code` (inserted at routes-auth.ts:233 and 248) or `ceremony`. The codes are consumed by `takeCode` (routes-auth.ts:89), used by `enroll` (routes-misc.ts:85-108) and passkey registration (routes-auth.ts:338). TTLs: `enrollmentCodeTtlMs` 3600000 and `setupCodeTtlMs` 600000 (contracts/ts/src/index.ts:227-228).
- **Attacker:** someone who held an admin token or a stepped-up web session before recovery. This is the case recovery exists for. For example, the owner sees the `enrollment_code_created` security event and recovers at once.
- **Steps**
  1. The attacker mints an enrollment code (`POST /v1/enrollment-codes`) or a setup code.
  2. The owner runs `lunafold init --recover`.
  3. Within the TTL, the attacker uses one of the codes:
     - `POST /v1/enroll {code}` returns 201 and a machine device token. It also revokes the real machine's credentials.
     - Or the attacker registers a passkey with the setup code after the CLI's passkey re-confirmation has already run. The takeover check polls only in the CLI that minted the code.
- **Impact:** the attacker keeps full file access through a device token, or owner access through a passkey, after recovery.
- **Rule broken:** auth.md §6 (recovery "revokes every admin token, web session, app password and device token", SEC-5). A pending code is an unexpired grant of a device token or passkey.
- **Fix:** add `DELETE FROM code` and `DELETE FROM ceremony` to the recovery transaction.
- **Test that fails today:** bootstrap, mint an enrollment code, then recover. `POST /v1/enroll` with that code expects `401 code_invalid` (today 201). Same for a setup code at `/v1/auth/register/options` and `/verify`.

### F7 (low): the WebDAV lock block cap is lost across UTC midnight

- **Where:** router/src/control/files/locks.ts.
  - `acquire` writes `lck_first` for `(app password, ns, path, utcDay)` only at acquisition (141-146).
  - `refresh` writes nothing (160-167).
  - `check` looks up today's key and applies the cap only when a row exists (197-205). With no row, the lock blocks with no cap.
- **Attacker:** an app password holder, for example a buggy or hostile WebDAV client.
- **Steps**
  1. `LOCK` path P (or a depth-infinity directory with at most 1000 entries) at 23:50 UTC.
  2. Refresh it every hour (`webdavLockTimeoutMaxS` 3600).
  3. From 00:00 UTC on, every device commit to P gets `423 locked`, indefinitely, because no `lck_first` row is ever written for the new day.
- **Impact:** laptop and machine sync for those paths stalls without the 900 s/day bound (SEC-15).
- **Rule broken:** state.md §11.3 (state.md:462-463): at most `webdavLockBlockMaxS` per (app password, path, UTC day).
- **Fix:** insert today's key (`ON CONFLICT DO NOTHING`) in `refresh()` and in `check()` when a WebDAV app-password lock blocks a device. The cap then runs from the first block of each UTC day.
- **Test that fails today:** acquire at 23:59:00 UTC and refresh at 00:05. At 00:20:01, more than 900 s after the day's first block, a device commit to P expects success; today it gets 423.

## Checked and consistent with the contracts (not findings)

- **Passkeys** (routes-auth.ts):
  - `expectedOrigin`/`expectedRPID` from config;
  - `requireUserVerification: true`;
  - ceremonies single use with TTL and an open-ceremony cap;
  - setup code consumed atomically with the passkey insert;
  - step-up ceremonies bound to the session hash;
  - counter persisted.
  - SimpleWebAuthn's own counter-regression check was not re-read in node_modules.
- **Web sessions and CSRF:**
  - cookie `__Host-`, Secure, HttpOnly, SameSite=Strict;
  - Origin plus `Lunafold-Request: 1` on cookie non-GET requests;
  - OPTIONS answers 403, with no CORS;
  - viewer upgrade checks Origin.
- **Tokens:**
  - device and admin tokens are SHA-256 with a format regex;
  - rotation scope (SEC-3);
  - admin-token approve needs step-up plus a timing-safe user code;
  - admin cannot reach files;
  - bootstrap compare is constant-time.
- **Step-up:** every web route in the §4.4 list calls `requireStepUp` (settings, passkeys, other web sessions, app passwords, setup codes, device delete, guard confirm, purge, admin approve, laptop `allow_*` answers with `stepUpApproveMaxAgeMs`).
- **Device socket messages:** `tui_*` lease reasons only from laptops; mode checks; lease and epoch fencing.
- **Agent namespace:** device-only.
- **Files API:**
  - per-segment path validation and NFC;
  - R2 key `blobs/<hex sha256>` with a create-only, hash-verified put;
  - Range parsing;
  - `Content-Disposition` ASCII fallback;
  - zip entry names sanitized and symlinks contained;
  - `CSP: sandbox` and nosniff on file responses;
  - PDF `frame-ancestors 'self'` only for inline PDFs.
- **WebDAV:**
  - https-only;
  - Origin check;
  - Basic parsing plus exposure revocation on http;
  - read-only check covers LOCK and UNLOCK;
  - XML without DOCTYPE, with depth and size caps;
  - space-root infinity lock refused, with the 1000-entry and per-principal caps;
  - GET serves text as `text/plain` attachment with sandbox.
- **Web page:**
  - markdown becomes Preact elements with no HTML;
  - link allowlist (`#/`, https, http, mailto);
  - bidi and zero-width escaping;
  - elicitation URLs shown as text;
  - no `innerHTML` or `eval`;
  - nothing but the theme in localStorage, and no tokens stored by the page;
  - the setup-code fragment is removed with `replaceState` before any request;
  - the service worker caches only the shell, `/assets/` and `/icons/` and bypasses `/v1`, `/dav` and `/share-target`;
  - the share target always confirms;
  - `_headers` CSP matches auth.md §9.
- **Accepted by the contracts (skipped):**
  - the web blob PUT `existed` answer;
  - SVG shown through `<img>` blob URLs (F4 only uses it as the trigger);
  - CLAUDE.md and `memory/**` content steering agents.

## Not reviewed in depth (left for phase 2 if wanted)

- router/src/webdav: props.ts, ifheader.ts, resource.ts (dead-property caps and If-header evaluation; B3 covered them with tests).
- router/src/control/sessions/sessions.ts beyond the answer and lease paths.
- router/web: editor/codemirror.ts, workers/xlsx.worker.ts, files/sheet.ts, files/zipGuard.ts.
