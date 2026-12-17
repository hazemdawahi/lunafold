# Security review of the Lunafold v1 contracts

Reviewed on 2026-12-16 against docs/PLAN.md (scope), docs/DESIGN.md, docs/research/{acp,claude-state,cloudflare,fly,webdav-mobile}.md
and everything under contracts/ (prose, the patterns and limits in contracts/schema, the contracts/ts seams). contracts/ was
not edited. "(verified)" marks a fact checked against a primary source during this review (list at the end); "not
verified" marks what could not be checked.

Severity: **blocker** = change the contracts before the build relies on them (a stated trust boundary or a PLAN promise
does not hold); **major** = fix before the first release; **minor** = hardening or a spec gap with limited impact.

## Summary

| Severity | Count |
|---|---|
| blocker | 2 |
| major | 13 |
| minor | 12 |

| ID | Severity | Title |
|---|---|---|
| SEC-1 | blocker | Executable configuration syncs from any writer into the laptop and the machine |
| SEC-2 | blocker | Secrets leave the "never synced" boundary through agent state, events and gaps in the lists |
| SEC-3 | major | A web session can mint device tokens (`rotate-token`) |
| SEC-4 | major | Keychain items are readable by any process of the user |
| SEC-5 | major | Admin token: near-owner power, at rest, unrevocable from the web; recovery leaves an attacker in |
| SEC-6 | major | Stolen or unlocked phone: remote shell on the Mac, no step-up, sessions never end |
| SEC-7 | major | Remote writers decide what the laptop uploads |
| SEC-8 | major | The agent on the machine can read the machine's device token |
| SEC-9 | major | Writes can escape the space through symlinked parents; zip ships arbitrary symlinks |
| SEC-10 | major | No storage, upload or metadata budget (bills, and the single DO can fill up) |
| SEC-11 | major | The machine and API spend have no upper bound |
| SEC-12 | major | Fly tokens are broader and longer-lived than needed |
| SEC-13 | major | Supply chain: unregistered npm name, self-attested releases, tag-pinned image, unlocked installs |
| SEC-14 | major | Setup leaves a Cloudflare account credential in plaintext on the Mac |
| SEC-15 | major | WebDAV locks and properties can stall all sync |
| SEC-16 | minor | Passkey registration takeover during setup goes unnoticed |
| SEC-17 | minor | Leaked router URL: unauthenticated surface and rate-limit design |
| SEC-18 | minor | Live-view rendering rules have gaps |
| SEC-19 | minor | SheetJS: the npm package is the vulnerable one |
| SEC-20 | minor | Share target commits after a cross-site POST |
| SEC-21 | minor | Blob routes ignore namespace scope |
| SEC-22 | minor | No way to purge a secret that was synced |
| SEC-23 | minor | HTTPS is assumed, not enforced |
| SEC-24 | minor | Logs keep file paths; logging rules are missing |
| SEC-25 | minor | Bootstrap and deploy-secret handling unspecified |
| SEC-26 | minor | Idempotency records are not scoped to the principal |
| SEC-27 | minor | Mass modification is not guarded |

## Threat coverage

| Threat | Assessment | Findings |
|---|---|---|
| Stolen or unlocked phone | In `auto` mode (default) a web-created session runs on the present laptop; the phone picks the permission mode (`agentModeId`) and answers permission requests, so a web session is a remote shell on the Mac. It can also add passkeys, app passwords and device tokens and change what the laptop uploads, all without re-verification. | SEC-6, SEC-3, SEC-7 |
| Leaked router URL | Brute force is infeasible: codes and tokens carry about 256 bits, app passwords 140 bits, passkeys need signatures. Left: version fingerprinting, anonymous DO writes, IP-keyed lockouts. | SEC-17 |
| Brute force on setup codes and passkey endpoints | Not feasible (see above); rate limits matter only for cost and lockout. | SEC-17 |
| Stolen laptop or device token | The laptop device token can be revoked from the web; the admin token and Fly token cannot, and any same-user process can read all three from the Keychain. | SEC-4, SEC-5, SEC-12 |
| Compromised cloud machine | With the machine token (readable by the agent): reads every space and transcript, writes every space including executable config that the laptop runs, writes `memory/**` that the laptop agent loads, holds locks, emits events the phone renders, spends the Claude credential. It cannot change settings, devices or the config class. | SEC-1, SEC-8, SEC-9, SEC-11, SEC-15, SEC-18 |
| Malicious files or agent output in the live view | Strong base: `CSP: sandbox` and nosniff on every file response, attachment by default, markdown with raw HTML off, SVG only through `<img>`, strict page CSP. Gaps: PDF framing, blob URLs, names with bidi controls, SheetJS, share target, zip symlinks. | SEC-18, SEC-19, SEC-20, SEC-9 |
| Path traversal, zip-slip, symlink escape | `RelPath` and WebDAV decoding block `..`, absolute paths, `\` and controls. Symlinked parents and zip symlinks are open. | SEC-9 |
| CSRF and cross-site WebSocket hijacking | Covered: `__Host-` cookie with `SameSite=Strict`, `Origin` plus `Lunafold-Request: 1` on every cookie write, `Origin` checked on the `/v1/ws/view` upgrade, no CORS, `/dav` refuses a foreign `Origin`. Exception: the share target. | SEC-20 |
| Replay of setup codes, commits, messages | Codes are single use and consumed atomically with the passkey insert; commits, restores, prompts are idempotent; WebAuthn challenges are single use. Only the scoping of idempotency records is missing. | SEC-26 |
| Passkey registration takeover during setup | The first redeemer of the setup URL wins and the owner is not told. | SEC-16 |
| Secrets in storage, transcripts, events, logs, URLs | The setup code stays in the URL fragment (good). The never-synced list is bypassed through agent state and events, the lists and detectors have gaps, remote principals can override them, logs keep paths. | SEC-2, SEC-7, SEC-22, SEC-24 |
| Fly token scope | App deploy tokens cover the whole app plus org WireGuard and builders and last 20 years by default. | SEC-12 |
| Worker secrets | `FLY_API_TOKEN` is over-scoped; fail-closed bootstrap and secrets-file cleanup are unspecified; the Cloudflare login that can read every Worker secret stays on the Mac. | SEC-12, SEC-25, SEC-14 |
| Supply chain | Unregistered npm name behind `npx lunafold`, release sums from the same release, image by tag, installs without lockfiles or hashes, dependency confusion in tool setup, SheetJS. | SEC-13, SEC-19 |
| DoS and surprise bills | No storage or row budget, the machine can run forever, API-key spend unbounded, WebDAV locks stall sync, anonymous DO writes. | SEC-10, SEC-11, SEC-15, SEC-17 |
| Privacy of owner data in R2 | Data sits in the owner's bucket with Cloudflare-managed encryption at rest; client-side encryption is not recorded as an open decision; no purge; bucket exposure is not asserted by setup. | SEC-2, SEC-14, SEC-22, SEC-24 |
| WebDAV and app passwords | Basic over HTTPS with 140-bit secrets and a SHA-256 lookup is sound. "Files only" is not true (SEC-1); HTTP is not refused; locks and properties can be abused. XML handling is right: DOCTYPE/ENTITY rejected, 64 KiB cap, SAX parser choice, PROPFIND `infinity` refused. | SEC-1, SEC-15, SEC-23, SEC-10 |

## Findings

### SEC-1 Executable configuration syncs from any writer into the laptop and the machine (blocker)

- **Location:** state.md §10.1 item 3 (force-includes `.claude/**`, `.mcp.json`), §12 items 1 and 3 (`.git/` synced
  including `hooks/` and `config`; the lease holder is git authority and re-commits with `base: {any: true}`); auth.md
  §7 ("Scope: files only") and §12 row "Space files" (app password: `/dav`); webdav.md §1; architecture.md §2 row
  "Agent ↔ files" ("Lunafold adds no sandbox beyond Claude's permission modes").
- **Problem:** every principal that can write a space (an app password meant to be files only, a web session, the cloud
  machine after one prompt injection, the laptop) can write files that the other side executes with no owner action:
  - `.claude/settings.json` and `.claude/settings.local.json` hooks and `statusLine.command`; hooks in
    `.claude/skills/**` and `.claude/agents/**` frontmatter; scripts under `.claude/` that existing hooks call. Claude
    Code docs, hooks "Workspace trust" (verified): a "`-p` or SDK session … treats the folder as trusted, so hooks
    committed in a repository's `.claude/settings.json` run" (that is the machine's ACP adapter); on the laptop the
    owner's folder is already trusted, and "Direct edits to hooks in settings files are normally picked up
    automatically by the file watcher".
  - `.mcp.json` stdio servers: a server name the owner approved (`enabledMcpjsonServers`, synced per state.md §14.2)
    keeps its approval when its `command` changes.
  - `.git/hooks/*` (the exec bit syncs) and `.git/config`: `core.fsmonitor` may hold "the pathname of the 'fsmonitor'
    hook command" (git-config(1), verified) and runs on every `git status`, which Claude Code and editors run
    constantly; also `core.hooksPath`, `core.sshCommand`, `core.pager`, `alias.*` starting with `!`,
    `filter.*.clean/smudge`, `diff.*.textconv`, `credential.helper`, `include.path`.
  - Folder-open executors: `.envrc` (direnv), `.vscode/tasks.json` (`runOn: folderOpen`), `.devcontainer/**`,
    `.husky/**`.

  A leaked app password from a phone's WebDAV app, a stolen web session or one prompt injection on the machine becomes
  code execution as the owner on the Mac, where SEC-4 then hands over the admin, device and Fly tokens. Build scripts
  and tests that the owner runs later are inherently influenced by any writer (that is what file sync is); the
  zero-click executors above are not inherent and can be stopped. Prompt injection through `CLAUDE.md`,
  `CLAUDE.local.md` and the shared `memory/**` class remains a residual risk to document.
- **Fix:**
  1. state.md new §10.4 "Protected paths" (gitignore syntax, any depth): `.git/**` except `objects/**`, `refs/**`,
     `packed-refs`, `HEAD`, `index`, `logs/**`, `ORIG_HEAD`, `FETCH_HEAD`, `MERGE_HEAD`; `.claude/**` except
     `.claude/**/memory/**`; `.mcp.json`; `.envrc`; `.vscode/**`; `.idea/**`; `.devcontainer/**`; `.husky/**`.
  2. Router (state.md §4.2, new step after 5): a commit, restore or WebDAV write that touches a protected path from an
     `app_password` principal → `403 protected_path`; from `web` → only with step-up (SEC-6) and `allowProtected: true`
     in the request; devices are accepted.
  3. Devices (A1, runner): a remote change to a protected path whose commit was authored by another principal is not
     materialized; it becomes a pending review item (status warning `protected_change_pending`; `lunafold review`
     shows the diff and applies or rejects). The git-authority rule of §12.3 keeps applying to the non-protected
     `.git` files only.
  4. state.md §12.1: `.git/hooks/**` is never synced (add it to the exclusion list).
  5. auth.md §7 and §12: "files only, never protected paths (state.md §10.4)"; document the residual prompt-injection
     risk of `CLAUDE.md` and `memory/**` in architecture.md §2.

### SEC-2 Secrets leave the "never synced" boundary through agent state, events and gaps in the lists (blocker)

- **Location:** PLAN.md "Never synced: logins and secrets"; DECISIONS.md D-29; state.md §10.3, §13.2 rows
  `sessions/<sid>/transcript.jsonl`, `sessions/<sid>/dir/tool-results/**`, `sessions/<sid>/file-history/**`, §14
  (sanitization of the config class only), §14.2, §14.3; stream.md §8.3–8.4 (`tool_call`, `tool_call_update` events),
  §9 (`sessionEventRetentionDays` 90); claude-state.md implications 7–8 and open risk 12.
- **Problem:**
  1. Deterministic copies of never-synced files: when an agent edits `.env` (or any never-synced file), Claude Code
     stores the pre-edit contents in `file-history/<sid>/<sha256(absolute path)[0:16]>@v<n>` (claude-state.md §1.1
     table), which syncs two-way through R2 to every device. The `Read` result and the diff also land in the
     transcript and in canonical events (DO for 90 days, rendered on the phone). The router refuses `.env` as a path
     (`422 never_synced_path`) and accepts the same bytes under `agt_claude`.
  2. Transcripts and `tool-results/` keep whatever a tool printed (an env dump, `cat ~/.aws/credentials`, the
     machine's own `CLAUDE_CODE_OAUTH_TOKEN`). D-29 accepts this, but PLAN promises the opposite, no document tells the
     owner, and the research's proposal to record client-side encryption of agent state as an open decision
     (claude-state.md implication 8) is absent from DECISIONS.md.
  3. Config-class sanitization misses secret carriers: MCP `args` (`--api-key=…`, `postgres://user:pass@…`) and `url`
     (query tokens) in `config/claude.json`; hook commands and `statusLine.command` (`curl -H "Authorization: Bearer
     …"`) are tokenized but not scanned. The force-included project `.mcp.json` and `.git/config` (`url.*.insteadOf`
     with tokens, `http.*.extraHeader`, remote URLs with userinfo) are never scanned.
  4. §14.3 value detectors miss common formats: `sk-`/`sk-proj-`, `sk_live_`, `rk_live_`, `glpat-`, `npm_`, `pypi-`,
     `hf_`, `ya29.`, `GOCSPX-`, `xoxe-`, `SG.`, `dop_v1_`, URL userinfo `://user:pass@`.
  5. §10.3 misses `.dev.vars` (wrangler's local secrets file, likely in this audience's projects), `.envrc`, `*.tfvars`,
     `*.tfstate`, `*.tfstate.backup`, `.terraform/`, `.kube/`, `kubeconfig*`, `*.ppk`, `*.p8`, `*.mobileprovision`,
     `.pgpass`, `.my.cnf`, `.yarnrc.yml`, `.cargo/credentials*`, `.gem/credentials`, `.htpasswd`, `.vercel/`,
     `.netlify/`, `firebase-adminsdk*.json`, `local.settings.json`, `secrets.yml`, `secrets.yaml`, `secrets.json`.
- **Fix:**
  1. state.md §13.2: A2 never uploads a `file-history` backup of a never-synced or protected-secret path: it computes
     `sha256(absolute path)[0:16]` for the never-synced files under each session's cwd (and reads the
     `trackedFileBackups` keys of `file-history-snapshot` records) and keeps those backups `local`.
  2. stream.md §8: before an event leaves the device, the emitter replaces `rawInput`, `rawOutput`, `content` and
     `diff.oldText/newText` of a `tool_call`/`tool_call_update` with `"[never-synced file]"` when any path in
     `locations`, `diff.path` or the tool input matches §10.3, and replaces substrings matching §14.3 values with
     `[redacted:<detector>]`. Events are display copies, so D-29's byte-exact transcript is unaffected.
  3. state.md §15: the uploading device replaces exact occurrences of its own secrets (its device token, the agent
     credential in its agent environment, values of credential variables) in transcripts and tool results with a
     deterministic token `@@LF_SECRET:<first 8 hex of sha256(value)>@@`, restored on download only by a device holding
     the value; append detection keeps working because the transform is deterministic.
  4. state.md §14: scan every string of the config class (MCP `command`, `args`, `url`, `env`, `headers`; hook
     commands; `statusLine.command`) with §14.3 names and values; strip URL userinfo and secret-named query
     parameters; record each in `redactions.json`. Scan the space files `.mcp.json` and `.git/config` the same way and
     raise status warning `project_file_contains_secret` (no rewrite).
  5. Extend §14.3 and §10.3 with the items above.
  6. Make the promise honest in PLAN/README wording: "Never synced: logins and secret files. What an agent reads or
     prints is part of the session history, which syncs to your bucket." Add to DECISIONS.md open questions:
     "client-side encryption of the agent namespace (keys on the laptop and the machine, never on the router)", owner
     decision.

### SEC-3 A web session can mint device tokens (major)

- **Location:** files-api.md §2 (`POST /v1/devices/{id}/rotate-token`: "rotate owner or that device") and §12
  (`200 { "token" }`); auth.md §11 (device token rotation), §12 rows "Agent namespace: read" (web: no), "write
  `config` class" (laptop only), "Own token rotation".
- **Problem:** `owner` = web or admin, so a web session (stolen phone, stolen cookie) can rotate the laptop's or the
  machine's token and receive the new token. A laptop token reads every transcript, writes the config class (hooks in
  `settings.json` and `tooling/machine-setup.sh`, which run on the machine) and impersonates the laptop on
  `/v1/ws/device` (`tui_*` lease requests, upload requests); the real laptop is locked out after
  `tokenRotationOverlapMs`. This bypasses the scope matrix.
- **Fix:** `POST /v1/devices/{id}/rotate-token`: auth = that device, or `admin` for a `machine` device only (the CLI
  writes the Fly secret); never `web`. The web keeps `DELETE /v1/devices/{id}`. Update files-api.md §2 and §12 and
  auth.md §11 and §12.

### SEC-4 Keychain items are readable by any process of the user (major)

- **Location:** config.md §2 ("access restricted to the `lunafold` binary (A3 uses zalando/go-keyring)"); DECISIONS.md
  D-75 (`github.com/zalando/go-keyring` v0.2.9); agents.md §2.2 (the laptop agent inherits the user's environment);
  config.md §3 (control socket: peer-uid check only).
- **Problem (verified):** go-keyring v0.2.9 `keyring_darwin.go` runs `/usr/bin/security find-generic-password -s
  <service> -wa <account>` to read and `security -i` with `add-generic-password -U -s … -a … -w …` on stdin to write.
  `man security`: "By default, the application which creates an item is trusted to access its data without warning."
  The trusted application is `/usr/bin/security`, so any process of the user (the laptop's Claude Code Bash tool
  after a prompt injection, an npm install script, any dev tool) reads `admin-token`, `device-token` and
  `fly-app-token` with one `security find-generic-password` call and no prompt. How C2 (Node) writes the items is
  unspecified; passing `-w <secret>` as an argument would also expose it in `ps`.
- **Fix:**
  1. config.md §2: replace the claim with the real property, and state that the laptop's same-user boundary is not a
     security boundary (it also lets any process drive the control socket).
  2. A3 stores and reads items through the Security framework (cgo `SecItemAdd`/`SecItemCopyMatching` with an access
     object whose trusted-application list holds only the code-signed `lunafold` binary, so updates keep access); C2
     never touches the Keychain itself: it calls `lunafold keychain set <account>` with the secret on stdin.
  3. Store less: no admin token at rest (SEC-5), no Fly token at rest (SEC-12).

### SEC-5 Admin token: near-owner power, at rest, unrevocable from the web; recovery leaves an attacker in (major)

- **Location:** auth.md §4, §6 (recovery), §11 (admin token: revoke = "recovery (§6)"; rotation SHOULD), §12 (admin
  column); agents.md §4.5 (the PTY wrapper calls `bring-back` with the admin token).
- **Problem:** the admin token sits in the Keychain (SEC-4) and is used day to day by the wrapper. With it an attacker
  mints a setup code and registers a passkey (full web access), deletes the owner's passkeys (`force=1`) and web
  sessions, creates app passwords and devices, and prompts agents. The owner cannot revoke it from the web page.
  Recovery "revokes every admin token, mints a new admin token and a new laptop token" while "spaces, history,
  sessions and passkeys stay"; web sessions, app passwords and other device tokens stay too, so an attacker's passkey
  or app password survives recovery. After a laptop theft the web can revoke the laptop's device token only.
- **Fix:**
  1. auth.md §12: remove passkey deletion, web-session revocation and settings changes from `admin`; a setup code
     minted with the admin token can register a passkey only while the deployment has no passkey (first setup, or
     after recovery).
  2. agents.md §4.5 and files-api.md §2: the laptop device token may call `POST /v1/sessions/{id}/bring-back` for
     sessions whose home laptop it is; the wrapper no longer needs the admin token.
  3. config.md §2: no admin token at rest after setup. CLI owner commands get a short-lived admin token
     (`adminTokenTtlMs` 600000) through a device-authorization flow: the CLI shows a code and URL, the signed-in owner
     approves on the web page with a passkey (UV).
  4. files-api.md §15: `GET /v1/admin-tokens`, `DELETE /v1/admin-tokens/{id}` (owner, step-up); revoking a laptop
     device also revokes the admin tokens issued to it.
  5. auth.md §6: recovery revokes every web session, app password and device token by default (the machine is
     re-enrolled and setup rewrites the Fly secret), deletes every passkey not re-confirmed by the owner, and prints
     the Fly token revocation command.

### SEC-6 Stolen or unlocked phone: remote shell on the Mac, no step-up, sessions never end (major)

- **Location:** modes.md §1 and §4 (`auto`: the laptop runs sessions when present), files-api.md §10.3
  (`agentModeId`), §10.8 (permission answers), §14 (`PATCH /v1/settings`), §15 (passkeys, `force=1`, app passwords,
  setup codes), §8.8 (guard confirm); auth.md §2 (registration "with … an existing web session"), §5 (30-day sliding
  expiry), §12.
- **Problem:** whoever holds an unlocked phone or the cookie can, with no new user verification: create a session in
  `bypassPermissions` mode (or answer every permission request) that runs on the owner's Mac; add a passkey; delete
  the owner's passkeys, the last one included; create app passwords (they survive session revocation and passkey
  deletion); mint setup codes; change settings (SEC-7); confirm mass deletes; revoke devices. Sliding expiry means a
  used session never ends. Nothing alerts the owner.
- **Fix:**
  1. Laptop-local policy in `config.json` (not a router setting): `remoteSessionModes`, default
     `["default", "acceptEdits", "plan"]`; the daemon refuses other modes for sessions created or prompted from the web
     (`session.error {mode_not_allowed}`) until the owner changes the local setting.
  2. Step-up: the routes above, `POST /v1/ns/{ns}/purge` (SEC-22) and protected-path writes (SEC-1) need a WebAuthn
     assertion with UV no older than `stepUpMaxAgeMs` (300000) on the same session (`403 step_up_required`; the page
     runs sign-in with `{stepUp: true}` and the router stores `stepUpAt`). Answering an `allow_*` permission option in a
     session running on the laptop needs UV no older than `stepUpApproveMaxAgeMs` (900000).
  3. auth.md §5: absolute lifetime `webSessionMaxAgeDays` 30 and idle timeout `webSessionIdleDays` 7.
  4. Security events (passkey added or removed, app password created, setup code minted, device created, revoked or
     rotated, settings changed) become status warnings and a laptop notification through the daemon; lists show
     `createdAt` and the creating session's user agent; revoking a session offers to revoke what it created.

### SEC-7 Remote writers decide what the laptop uploads (major)

- **Location:** config.md §6 (`neverSyncOverrides` in router settings), files-api.md §2 (`PATCH /v1/settings`:
  owner); state.md §10.1 items 2, 4, 5 and "Rule files themselves sync", §10.3.
- **Problem:** (a) a web session or the admin token sets `neverSyncOverrides` (`{"spc_…": ["**"]}` or `[".env",
  "*.pem"]`); devices then upload the laptop's `.env` files and keys and the attacker downloads them. (b)
  `.gitignore`, `.git/info/exclude` and `.lunafoldignore` sync and are applied "in both directions", so an app
  password, a web session or the machine can delete exclusions (`secrets/`, `config/local.json`, `*.sqlite`) and the
  laptop starts uploading files the owner deliberately kept out.
- **Fix:**
  1. Move `neverSyncOverrides` from router settings to the laptop's `config.json` (per space), changed only by
     `lunafold spaces allow-secret <space> <pattern>` (lists matching files, asks to confirm). The router accepts a
     never-synced path only from a laptop device that marks the entry `neverSyncOverride: true`; web and WebDAV never.
  2. state.md §10.1: for uploads the laptop evaluates the rule files as last written by the laptop itself; a rule-file
     change from another principal applies to downloads at once and to uploads only after `lunafold review` accepts it
     (same queue as SEC-1).

### SEC-8 The agent on the machine can read the machine's device token (major)

- **Location:** machine.md §1.2 (user `luna`, `/data/state/device-token` 0600), §1.4 (`LUNAFOLD_MACHINE_TOKEN` as a Fly
  secret; "The runner removes secrets from the environment it passes to agents"), §1.5 (`tini … lunafold runner` as
  `luna`), §6 (`machine.env`); agents.md §2.2 (allowlist); DECISIONS.md D-61.
- **Problem:** tini, the runner and the agent all run as uid 1000. A same-uid process can read `/proc/<pid>/environ` of
  tini and the runner (which hold `LUNAFOLD_MACHINE_TOKEN` and the agent credential from the Fly secrets) and can read
  `/data/state/device-token`. The environment allowlist isolates nothing; one prompt injection exfiltrates a long-lived
  token that reads every space and every transcript and writes every space (SEC-1, SEC-9). On an own machine anyone in
  the host's `docker` group reads the same through `docker inspect` and `machine.env`. The Claude credential in the
  agent's own environment cannot be hidden from the agent; that residual risk should be stated, not implied away.
- **Fix:**
  1. machine.md §1.2/§1.5 and D-61: the container starts as root; tini and the runner run as root, the runner sets
     `PR_SET_DUMPABLE` to 0, keeps `/data/state` root-owned 0700, and starts agents as `luna` (uid 1000) with the
     allowlisted environment (Claude still never runs as root); files the runner materializes are chowned to `luna`.
  2. The runner runs npm and other tools with `--userconfig /dev/null --globalconfig /dev/null` and root-owned caches,
     so files `luna` controls (`~/.npmrc`) cannot steer a root process (see SEC-13).
  3. SHOULD: after enrollment or first start the runner rotates its token once and keeps the new one only in
     `/data/state`, so the value in Fly secrets or `machine.env` goes stale after `tokenRotationOverlapMs`.
  4. machine.md §6: say that `docker` group membership equals root on the host and that `machine.env` keeps the agent
     credential at rest.
  5. Test whether `/.fly/api` offers more than the documented self-suspend to uid 1000 (not verified); if so, restrict
     it.

### SEC-9 Writes can escape the space through symlinked parents; zip ships arbitrary symlinks (major)

- **Location:** state.md §3 (`target` raw, never followed), §4.2 step 7 (structure checks), §5.1, §12.1 (`.git` file
  `gitdir:`); files-api.md §9.2 (zip entries `0120777` with the target as content).
- **Problem:** step 7 rejects a missing parent but nothing says a parent must be a `dir`. A writer (the web commit API,
  any device, a compromised machine) commits `link` as a symlink to `/Users/<owner>/.ssh` or `../../..`, then
  `link/authorized_keys` as a file; a device that materializes with ordinary path calls writes outside the space
  (`~/.ssh/authorized_keys`, `~/.zshrc`, `~/Library/LaunchAgents/…`: code execution). Replacing a symlink entry by a
  file is the same bug if the device opens the existing path for writing. The zip export carries symlinks with
  absolute or `..` targets, and common unzip tools then write later entries through them. A synced `.git` file's
  absolute `gitdir:` points git at another repository.
- **Fix:**
  1. state.md §4.2 step 7: every proper prefix of an entry path must be an entry of kind `dir` (or be created by
     `autoParents`); a `file` or `symlink` prefix → `409 conflict {path, blockingPath}`.
  2. state.md new §5.4 "Materialization": devices create or replace a file by writing a temp file in the same directory
     and renaming it over the target (never `open` an existing path for writing); every parent component is opened
     without following symlinks (Linux `openat2` with `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS`; macOS per-component
     `openat(…, O_NOFOLLOW|O_DIRECTORY)`); deletes use `unlinkat`; a local parent that is a symlink → skip and report
     `unsafe_path`.
  3. Symlinks with an absolute target or one climbing above the space root are still materialized (git does the same)
     but are flagged on the web page and never followed by the syncer, zip or previews.
  4. files-api.md §9.2: omit symlink entries by default and list them in `LUNAFOLD-SYMLINKS.txt`; `symlinks=1`
     includes only relative targets that stay inside `path`.
  5. state.md §12.1: a `.git` file is materialized only when its `gitdir:` resolves inside a synced space on that
     device; otherwise warning `gitdir_outside_space`.

### SEC-10 No storage, upload or metadata budget (bills, and the single DO can fill up) (major)

- **Location:** config.md §9 (no budget; `webdavQuotaAvailableBytes` 1 TiB reported as a constant;
  `historyRetentionDays` 30, `gcGraceDays` 7, `maxFileBytes` 5 GiB), files-api.md §5 (`PUT /v1/blobs/{sha256}` for
  device and web), webdav.md §7 (PUT, PROPPATCH dead properties, lock-null), stream.md §9 (events kept 90 days),
  files-api.md §15 (anonymous `login/options` returns a `ceremonyId`, a stored challenge); architecture.md §1 (one DO
  `Control` per deployment holds all metadata).
- **Problem:** no principal has a byte or row budget. An app password PUTting 100 MB in a loop, a stolen session or a
  runaway agent grows R2 without limit (every version kept 30 days plus 7 days of GC grace; Standard storage
  $0.015/GB-month, Class A $4.50/M per cloudflare.md), and dead properties, lock-null records, locks, idempotency
  rows, ceremonies and events grow the one DO toward its 10 GB per-object limit (cloudflare.md §1.2), after which every
  write in the deployment fails. The Workers/DO spending limits that exist since 2026-11-13 (cloudflare.md CL-SPEND)
  are not part of setup.
- **Fix:**
  1. config.md §6/§9: `storageBudgetBytes` (default 100 GiB) and `storageWarnPercent` 80. Above the budget, commits
     that add bytes from `web`, `app_password` or `machine` → `507 insufficient_storage`; laptop commits are accepted
     with status error `storage_over_budget`; WebDAV reports the real remainder as `quota-available-bytes`.
  2. Daily upload caps per principal: `appPasswordDailyUploadBytes` 5 GiB, `webDailyUploadBytes` 10 GiB →
     `429 upload_budget`.
  3. Row caps: dead properties ≤ 64 per entry, ≤ 4 KiB each, ≤ 16 MiB per space; locks plus lock-null ≤ 500 per
     principal; events ≤ `sessionEventsMaxBytes` (256 MiB) per session; versions ≤ `historyMaxVersionsPerPath` (500);
     open ceremonies bounded (SEC-17).
  4. Status reports DO storage with warnings at 50 % and 80 % of 10 GB.
  5. state.md §7.4: blobs uploaded but never referenced are deleted after 24 hours, not `gcGraceDays`.
  6. Setup step: enable the Workers/DO spending limits with email alerts (if no API exists, which is not verified,
     print the dashboard link and require a confirmation).

### SEC-11 The machine and API spend have no upper bound (major)

- **Location:** modes.md §4 (needsRunner is true while the holder reports `awaiting_permission`), stream.md §10
  ("nothing times out on its own"), machine.md §1.6 (idle exit only when no runner is needed), §3.5 (up to $132/month),
  agents.md §3.6 (`api_key_billing` is only a warning); PLAN.md ("a status check to avoid surprise bills").
- **Problem:** a permission request nobody answers keeps the Fly machine running forever; a looping or prompt-injected
  agent runs turns without limit; with `ANTHROPIC_API_KEY` the spend is unbounded. The owner finds out from the
  invoice.
- **Fix:**
  1. `awaitingInputMaxS` (3600): after that long, the router resolves open permission and elicitation requests as
     `cancelled` (`by: router`), stores a continuation `{needed: true, reason: "input_timeout"}` and pauses the
     session, so the machine idles out; the phone can resume it.
  2. `turnMaxDurationS` (14400) and `machineDailyRunMaxS` (43200 per UTC day): on a hit the router cancels, stops the
     machine and raises status error `budget_exceeded`; the owner can lift it per session.
  3. `apiSpendDailyMaxUsd` (25) when the machine uses an API key: the runner sums positive per-process deltas of
     `usage_update.cost` (the cost restarts at 0 when a process is recreated, acp.md #1513) and pauses sessions above
     the cap.
  4. The status page shows machine run time and estimated cost for today and this month.

### SEC-12 Fly tokens are broader and longer-lived than needed (major)

- **Location:** DECISIONS.md D-57; architecture.md §2 rows "Router ↔ Fly" ("status, start, stop, resize only") and
  "Laptop ↔ Fly" ("only to write the agent credential and machine token"), which describe intent, not a token limit;
  machine.md §3.1, §3.3; contracts/ts/src/machine-provider.ts `mintDeployToken()` ("default expiry"); config.md §2
  (`fly-app-token` in the Keychain), §4 (`FLY_API_TOKEN` Worker secret); auth.md §11.
- **Problem (verified):** an app-scoped deploy token covers one app "and its resources", and "Some organization-wide
  features like managing WireGuard tunnels … are also accessible to deploy tokens" (fly.io/docs/security/tokens); the
  default expiry is 20 years (fly.md §2). Whoever holds the Worker's token (a Worker bug, the Cloudflare account) or
  the laptop's Keychain item (SEC-4) can create machines (bills), join the org's private network and point
  `lunafold-runner` at any image, which then receives the app secrets (`LUNAFOLD_MACHINE_TOKEN`, the Claude
  credential; inference from secrets being machine environment variables).
- **Fix:**
  1. Mint both tokens with an explicit `expiry` (for example `8760h`), record it in setup state, warn 30 days before.
  2. Attenuate the Worker's token (`fly tokens attenuate`, verified to append caveats locally): `Apps` {appId: read},
     `Machines` {machineId: read, write, control}, no `FeatureSet` grant (no WireGuard or builders), a
     `ValidityWindow`. Setup must test that status, start, stop and update succeed and that machine create and
     secrets update are refused (the endpoint-to-action mapping is not verified). If update cannot be separated from
     image changes, move resize to the laptop CLI and keep read plus control in the Worker.
  3. Do not store `fly-app-token`: `lunafold agent auth set` asks for a token, or mints a one-hour token through the
     owner's `fly` login, uses it once and discards it.
  4. Pin the image digest in the machine config (SEC-13); the runner reports its image digest and status flags a
     mismatch.

### SEC-13 Supply chain: unregistered npm name, self-attested releases, tag-pinned image, unlocked installs (major)

- **Location:** architecture.md §4.2 and DECISIONS.md D-62 (`SHA256SUMS` from the same release), README.md and
  architecture.md §3.5 (`npx lunafold init`), D-75; machine.md §1.1 (apt unpinned, pip pins without hashes, `docx` and
  `pptxgenjs` "C1 pins … not verified", adapter `npm install … --ignore-scripts` without a lockfile), §1.7 (runtime
  `npm install @anthropic-ai/claude-code@<version>` with install scripts), §3.3 and §6 (image by tag `:<version>`);
  agents.md §5 (`npm install -g <name>@<version>` from the laptop's `npm ls -g`); DESIGN.md web stack (no pins).
- **Problem:** `npm view lunafold` answers E404 today (verified): whoever registers the name first owns every
  `npx lunafold init`, which handles the Cloudflare and Fly credentials. `SHA256SUMS` downloaded from the release it
  describes proves nothing if the release is replaced. Tags move, so a compromised GHCR package reaches the next
  machine create or update. The tool manifest installs globals by name from the public registry: one installed on the
  laptop from a private registry, git, a tarball or `npm link` becomes a dependency-confusion target with install
  scripts, on the machine that holds the device token and the Claude credential.
- **Fix:**
  1. Register `lunafold` on npm now (placeholder) under an account with 2FA; publish only from GitHub Actions with
     trusted publishing and provenance; document `npx lunafold@<exact version> init`.
  2. The npm package carries `release-digests.json` (sha256 of each archive and the image digest) written by the
     release job; setup verifies archives against it, and with `gh attestation verify` when `gh` is present.
  3. Fly config and compose use `ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>`.
  4. Image build: adapter and npm globals from committed lockfiles with `npm ci`; pip with `--require-hashes`; GitHub
     Actions pinned to commit SHAs; base-image digest bumps by pull request.
  5. machine.md §1.7: run npm as the runner's user (SEC-8) with `--registry=https://registry.npmjs.org/
     --userconfig /dev/null --globalconfig /dev/null`; allow install scripts for `@anthropic-ai/claude-code` only
     (`--allow-scripts=@anthropic-ai/claude-code` on npm ≥ 12).
  6. agents.md §5: install only manifest entries that the laptop reports as resolved from
     `https://registry.npmjs.org/` (skip links, `file:`, git and other registries with warning `tool_skipped`), as
     `luna`, with `--ignore-scripts` unless the owner's `machine-setup.sh` installs the package itself.
  7. Web app and Worker: exact versions, a lockfile, `npm ci --ignore-scripts` in CI; SheetJS per SEC-19.

### SEC-14 Setup leaves a Cloudflare account credential in plaintext on the Mac (major)

- **Location:** config.md §4 (deploy with wrangler), §7 (setup outputs); architecture.md §1 (setup row);
  cloudflare.md §5 (wrangler login: plaintext TOML `~/.config/.wrangler/config/default.toml` unless `--use-keyring` or
  `CLOUDFLARE_AUTH_USE_KEYRING`, available since wrangler 4.119.0); auth.md §6 (the Cloudflare account is the root of
  trust).
- **Problem:** after `npx lunafold init` the Mac keeps a refreshable Cloudflare OAuth credential readable by any
  process of the user. It controls the Worker code, every Worker secret (`FLY_API_TOKEN`), all R2 data and recovery,
  which bypasses passkeys. A prompt-injected laptop agent (SEC-1) reads it and owns the deployment.
- **Fix:** setup runs wrangler with `CLOUDFLARE_AUTH_USE_KEYRING=1` (the pinned wrangler 4.175.0 has it) or with a
  scoped API token held only in memory; if setup ran `wrangler login` itself it ends with `wrangler logout` unless the
  owner chooses to stay logged in; the credential never enters `setup-state.json`. Setup also asserts that the bucket
  has no public access (no r2.dev URL, no custom domain) and, in `s3` storage mode, uses an R2 API token limited to
  object read and write on that one bucket.

### SEC-15 WebDAV locks and properties can stall all sync (major)

- **Location:** webdav.md §1 (`403 read_only` "for every write method", set undefined), §7.3 (missing `Depth` =
  infinity, timeout ≤ `webdavLockTimeoutMaxS` 3600, refresh, lock-null, `owner` raw XML ≤ 4 KiB); state.md §11.3
  (locks are enforced on device commits; devices cannot force); auth.md §11 (app password revocation).
- **Problem:** an app password, possibly a read-only one, sends `LOCK /dav/<space>/` without `Depth`: an exclusive
  depth-infinity lock on the space root that makes every laptop and machine commit fail with `423 locked` for an hour,
  refreshable forever. Nothing says revoking the app password removes its locks. Lock-null records, locks and dead
  properties are unbounded (SEC-10), and PROPFIND Depth 1 on a huge folder has no member cap.
- **Fix:**
  1. webdav.md §1: write methods = PUT, DELETE, MKCOL, COPY, MOVE, PROPPATCH, LOCK, UNLOCK; all return
     `403 read_only` for read-only app passwords.
  2. LOCK on a collection with Depth infinity (including a missing Depth) → `403` when the collection is a space root
     or holds more than `webdavLockInfinityMaxEntries` (1000) entries.
  3. state.md §11.3: a WebDAV lock blocks device commits on a path for at most `webdavLockBlockMaxS` (900) per day;
     after that device commits proceed and the WebDAV holder's later PUT gets the implied-base conflict copy.
  4. `DELETE /v1/app-passwords/{id}` deletes that password's locks and lock-null records in the same transaction; the
     web page lists locks with their holder and offers the existing owner release (`DELETE …/locks/{lockId}?force=1`).
  5. Caps: 500 locks plus lock-null per principal (`507`), the dead-property caps of SEC-10,
     `webdavPropfindMaxMembers` 10000 (`403` beyond), `owner` XML shown only as text (SEC-18).

### SEC-16 Passkey registration takeover during setup goes unnoticed (minor)

- **Location:** auth.md §2 and §3 (setup URL and terminal QR; `401 code_invalid` for wrong or used codes);
  files-api.md §15.
- **Problem:** whoever opens the setup URL first registers the passkey (screen sharing or recording, a QR seen over a
  shoulder, a URL pasted into a chat). The owner gets `code_invalid`, mints another code and never learns that a
  foreign passkey exists.
- **Fix:** the CLI that minted the code waits for its redemption (`GET /v1/setup-codes/{id}`, admin) and shows the new
  passkey's name, authenticator (AAGUID name when known), user agent and approximate location with "Is this you?";
  "no" deletes the passkey and its sessions; a passkey from a setup code cannot pass step-up (SEC-6) until confirmed.
  The setup page removes the fragment with `history.replaceState` before any request.

### SEC-17 Leaked router URL: unauthenticated surface and rate-limit design (minor)

- **Location:** files-api.md §14.2 (`GET /v1/health` returns `version`), §15 (`POST /v1/auth/login/options` takes
  `{}` and returns a `ceremonyId`: a challenge stored in the DO, auth.md §2); auth.md §10 (counters per
  `CF-Connecting-IP`; "every request of that kind from that IP gets 429").
- **Problem:** the version string fingerprints deployments for known bugs; every anonymous `login/options` writes a DO
  row (cost, SEC-10); counters keyed by the full IPv6 address are evaded inside one /64; a neighbour behind the same
  CGNAT address locks the owner's phone out of sign-in and WebDAV, because the 429 also hits valid credentials.
- **Fix:** health returns `{ok}` only (version for authenticated callers); ceremonies use stateless challenges (HMAC
  over `{ceremonyId, expiresAt}` with a Worker secret, single use recorded at verify) or a hard cap of 1000 open
  ceremonies, oldest dropped; IPv6 counters are keyed by /64; a presented credential is checked first and the 429
  applies only to failing attempts; a global failure budget per kind (10 × the per-IP limit) raises a status warning.

### SEC-18 Live-view rendering rules have gaps (minor)

- **Location:** files-api.md §9.1, auth.md §9, state.md §5.1, stream.md §10, webdav.md §7.3.
- **Problem and fix:**
  1. §9.1 says HTML, SVG, XML and JS are "always attachment" while the extension table lists `xml html htm … js …
     svg` as text "served inline as text/plain". State once: inline only for the listed image, audio, video and PDF
     types and for text types, and text types always go out as `text/plain; charset=utf-8` (never `text/html`,
     `image/svg+xml`, `application/xml`, `text/javascript`), with `sandbox` CSP and nosniff.
  2. An in-page PDF preview (`frame-src 'self'`) conflicts with `X-Frame-Options: DENY` and `frame-ancestors 'none'`
     on every response. Only `GET /v1/ns/{ns}/file?disposition=inline` for `application/pdf` sends
     `frame-ancestors 'self'` and no XFO; everything else stays unframeable.
  3. The page creates blob URLs only for images, audio, video and PDF with an explicit type and never navigates to or
     opens a blob URL of HTML, SVG, XML or unknown type (blob documents run in the page's origin).
  4. Markdown links: only `https:`, `http:`, `mailto:` and in-app routes; external links get
     `rel="noopener noreferrer"`.
  5. `RelPath` allows bidi controls (U+202A–U+202E, U+2066–U+2069) and zero-width characters, so a name can display
     with a fake extension. Render every remote string (file names, titles, device and app-password names, user
     agents, lock `owner` XML, permission and elicitation text, tool titles) as text with `unicode-bidi: isolate`, show
     those code points escaped, and replace them in the `Content-Disposition` fallback.
  6. Specify the `Content-Disposition` ASCII fallback: every byte outside 0x20–0x7E and `"`, `\`, `;`, `%` become `_`.
  7. Permission and elicitation requests come from the agent: show the tool name and raw input verbatim, show URL
     elicitations as text with the host highlighted and never open them automatically, and warn when a form asks for
     a password or token.

### SEC-19 SheetJS: the npm package is the vulnerable one (minor)

- **Location:** auth.md §9 ("renders spreadsheets as text cells (SheetJS)"); DESIGN.md (SheetJS from the CDN tarball);
  no version anywhere in contracts/.
- **Problem (verified):** `npm view xlsx version` = 0.18.5. SheetJS advisories: CVE-2023-30533 (prototype pollution
  when reading crafted files) affects "all versions … through 0.19.2"; CVE-2024-22363 (ReDoS) affects versions
  "through 0.20.1". The CDN's current release is 0.20.3. A routine `npm install xlsx` brings a version affected by
  both into the page's origin, parsing files any writer controls.
- **Fix:** pin `https://cdn.sheetjs.com/xlsx-0.20.3/xlsx-0.20.3.tgz` (or newer) with its integrity in the lockfile; CI
  rejects `xlsx` resolved from the npm registry; parse in a dedicated Web Worker with a 20 MiB input cap, a
  decompressed-size cap and a timeout; render cells as text.

### SEC-20 Share target commits after a cross-site POST (minor)

- **Location:** files-api.md §11.4.
- **Problem:** any site can submit a top-level `multipart/form-data` POST to `/share-target`; the service worker stores
  the files and the page commits each one whose name matches exactly one recorded open-in-app item, without asking.
  An attacker who guesses the name of a file the owner has open in an app replaces it (history keeps the old version).
- **Fix:** always show a confirmation (name, size, target path, preview for text and images) before committing; drop
  stored share payloads after 10 minutes; refuse payloads above `shareMaxFiles` files or `shareMaxBytes`.

### SEC-21 Blob routes ignore namespace scope (minor)

- **Location:** files-api.md §2 and §5 (`GET /v1/blobs/{sha256}`, `POST /v1/blobs/missing` for device and web, no
  namespace); auth.md §12 (web may not read the agent namespace).
- **Problem:** the web reads any blob whose hash it learns (transcripts, file-history backups) and can test the
  existence of any content hash: an oracle that confirms a guessed file or secret exists anywhere, agent state
  included.
- **Fix:** for `web`, `GET /v1/blobs/{sha256}` succeeds only for hashes referenced by a space-namespace entry or version
  or by an event of a session (a `blob_refs` index), else `404`; `blobs/missing` for `web` reports every hash not
  referenced by a space namespace as missing (the re-upload is a no-op thanks to `If-None-Match: *`).

### SEC-22 No way to purge a secret that was synced (minor)

- **Location:** state.md §7.1–7.4; config.md §9 (`historyRetentionDays` 30, `gcGraceDays` 7,
  `sessionEventRetentionDays` 90); files-api.md §8.
- **Problem:** once a secret is committed (a wrong override, a key inside an ordinary file, a transcript), every
  version stays in R2 for at least 37 days and in events for 90; the owner has no route to remove it.
- **Fix:** `POST /v1/ns/{ns}/purge {path, recursive}` (owner, step-up) removes the path's history rows and versions,
  deletes blobs no longer referenced at once (no grace period) and replaces matching event payloads with a tombstone;
  `DELETE /v1/sessions/{id}?purge=1` does the same for a session's agent state.

### SEC-23 HTTPS is assumed, not enforced (minor)

- **Location:** auth.md §7 ("HTTPS only (the router has no plain-HTTP endpoint on workers.dev)"), §9 (HSTS);
  DESIGN.md §16 item 4 and config.md §4 (custom domain, recommended for WebDAV).
- **Problem:** on a custom domain in the owner's zone, plain HTTP reaches the Worker unless "Always Use HTTPS" is on
  (standard zone behaviour, not verified here); a WebDAV app configured with `http://` then sends Basic credentials in
  the clear; HSTS only helps browsers after a first HTTPS visit.
- **Fix:** the Worker answers every `http:` request with `403` (never a `401` challenge); if such a request carries a
  valid app password, the router revokes it and raises status warning `app_password_exposed`; setup turns on "Always
  Use HTTPS" for a custom-domain zone and shows the WebDAV URL with `https://`.

### SEC-24 Logs keep file paths; logging rules are missing (minor)

- **Location:** config.md §4 (`"observability": { "enabled": true }`); files-api.md §1 (paths travel in the `path`
  query parameter); machine.md §1.8 (runner logs to stdout, kept by Fly); agents.md §5
  (`/data/logs/machine-setup.log`).
- **Problem (verified):** Workers Logs invocation logs keep `request.url` with the query string (only ID-like and
  card-like parts redacted) and the request headers, with values redacted only for `cookie`, `set-cookie` and names
  containing `auth`, `jwt`, `key`, `secret` or `token`, for up to 7 days. Every path the owner opens lands in Cloudflare
  logs; a future header carrying a secret under another name would too. The owner's `machine-setup.sh` log can echo
  secrets.
- **Fix:** config.md §4: `"observability": {"enabled": true, "logs": {"invocation_logs": false}}` (or keep them with
  `"redact_query_string": true`); a logging rule for B1 and the runner: log route id, status, timing and principal kind;
  never bodies, prompt text, tokens or paths at `info`; `/data/logs` is root-owned 0700 (SEC-8) and machine-setup.log
  never syncs.

### SEC-25 Bootstrap and deploy-secret handling unspecified (minor)

- **Location:** auth.md §6; files-api.md §15 (`POST /v1/bootstrap`); config.md §4 (`--secrets-file <mode-0600 temp
  JSON>`).
- **Problem:** nothing says what `/v1/bootstrap` does when `LUNAFOLD_BOOTSTRAP_SHA256` is unset or empty after a
  misdeploy; the temp secrets file's directory and cleanup are unspecified, so a crash can leave `FLY_API_TOKEN` on
  disk.
- **Fix:** a missing, empty or non-64-hex secret → `403 bootstrap_disabled`; the comparison is constant-time; the
  secrets file lives in a fresh 0700 `mkdtemp` directory outside the repo, is deleted in `finally`, and setup removes
  stale ones at start.

### SEC-26 Idempotency records are not scoped to the principal (minor)

- **Location:** files-api.md §1 (store keyed by `idempotencyKey`); state.md §4.2 step 3.
- **Problem:** stored responses are found by key alone, so another principal sending the same key and body receives
  the stored result and can probe whether a key was used; after `idempotencyTtlMs` a captured request with
  `base: {any: true}` applies again. Low impact (a credential is needed), cheap to close.
- **Fix:** key records by `(principal kind, principal id, route, idempotencyKey)`; a ULID key whose timestamp is older
  than `idempotencyTtlMs` → `422 idempotency_expired` instead of re-executing.

### SEC-27 Mass modification is not guarded (minor)

- **Location:** state.md §9 ("moves and overwrites not counted").
- **Problem:** a compromised machine, app password or session can overwrite or encrypt every file of a space in one
  commit or a burst of commits without tripping the guard; history allows a recursive restore, but nothing alerts the
  owner.
- **Fix:** count overwrites with a changed `contentId` by `web`, `app_password` and `machine` principals within
  `massChangeWindowMs` (600000) against the same threshold; a trip uses the guard flow and the status links to
  `POST /v1/ns/{ns}/restore {recursive: true, seq}`.

## What the contracts already get right

- Cookies (`__Host-`, `Secure`, `HttpOnly`, `SameSite=Strict`), `Origin` plus a custom header on every cookie write,
  `Origin` on the viewer WebSocket, no CORS, preflights refused, `/dav` ignores cookies and refuses a foreign `Origin`.
- Secrets: 256-bit tokens and codes stored as SHA-256 hashes; codes single use, short-lived, in the URL fragment;
  140-bit app passwords; passkeys with UV required, RP ID = full host (never the `workers.dev` suffix), counter
  persisted; the agent credential never passes through the router.
- User content never runs in the page's origin: every file response carries `CSP: sandbox` and nosniff, attachment is
  the default, the page CSP is strict (`script-src 'self'`, `object-src 'none'`, `base-uri 'none'`), markdown is
  rendered without raw HTML, SVG only through `<img>`.
- WebDAV XML: DOCTYPE and ENTITY refused, 64 KiB cap, namespace-aware SAX parser (no xmldom ≤ 0.9.11), PROPFIND
  `infinity` refused; paths decoded per segment with `.`/`..` refused; `RelPath` forbids absolute paths, `..`, `\`
  and control characters.
- Machine: no inbound services or IPs, an environment allowlist that never passes `LUNAFOLD_*` or `FLY_*`, the
  base image by digest, Fly secrets applied with `min_secrets_version`, an encrypted volume, own-machine secrets over
  SSH stdin, never on a command line.

## Verified for this review

- go-keyring v0.2.9 (`https://proxy.golang.org/github.com/zalando/go-keyring/@v/v0.2.9.zip`), `keyring_darwin.go`:
  `execPathKeychain = "/usr/bin/security"`; Get runs `find-generic-password -s <service> -wa <account>` (lines 43–48);
  Set writes `add-generic-password -U -s … -a … -w …` to `security -i` on stdin (lines 76–95, 110).
- `man security` on this Mac, `add-generic-password`: "By default, the application which creates an item is trusted to
  access its data without warning."
- `https://code.claude.com/docs/en/hooks.md`, "Workspace trust": interactive sessions hold back settings-file hooks
  until the folder is trusted; "`-p` or SDK session: Claude Code never shows the dialog and treats the folder as
  trusted, so hooks committed in a repository's `.claude/settings.json` run in a folder you've never trusted"; "Direct
  edits to hooks in settings files are normally picked up automatically by the file watcher."
- git-config(1), git 2.54.0 on this Mac, `core.fsmonitor`: "Otherwise, this variable contains the pathname of the
  'fsmonitor' hook command."
- `https://fly.io/docs/flyctl/tokens-attenuate/`: "Restrict a Fly.io API token by appending caveats to it … The original
  token keeps working; the new one can do only what both the original and the caveats allow. This happens locally,
  with no API call." `https://fly.io/docs/security/tokens/`: app-scoped tokens are "limited to managing a single app
  and its resources. Some organization-wide features like managing WireGuard tunnels are integral to deployments and
  are also accessible to deploy tokens"; "You should specify the shortest possible duration".
- `github.com/superfly/macaroon` (default branch, depth-1 clone): `flyio/caveats.go` registers `Apps`, `Volumes`,
  `Machines`, `MachineFeatureSet`, `FeatureSet` ("the ability to manage wireguard networks is gated by the "wg"
  feature"), `Mutations`, `AppFeatureSet` and more; `caveats.go` has `ValidityWindow`; `resset/action.go` defines
  read, write, create, delete and control.
- `https://developers.cloudflare.com/workers/observability/logs/workers-logs/`: invocation logs hold `request.url`
  with the query string "after redaction" and `request.headers`; header values are replaced when the name is `cookie`
  or `set-cookie` or contains `auth`, `jwt`, `key`, `secret` or `token`; maximum retention 7 days;
  `logs.invocation_logs` and `redact_query_string` are configuration keys.
- SheetJS: `https://cdn.sheetjs.com/advisories/CVE-2023-30533` ("All versions of SheetJS CE through 0.19.2"),
  `https://cdn.sheetjs.com/advisories/CVE-2024-22363` ("through 0.20.1");
  `https://cdn.sheetjs.com/xlsx-latest/package/package.json` → `xlsx` 0.20.3; `npm view xlsx version` → 0.18.5.
- `npm view lunafold` → `E404 Not Found`.

Downloads were read as data only; nothing downloaded was executed.

## Not verified

- Which Fly Machines API calls map to which macaroon actions, so whether an attenuated token can start, stop and
  update one machine while machine create and secrets updates are refused (SEC-12).
- Whether `/.fly/api` offers anything beyond the documented self-suspend to uid 1000 inside the machine (SEC-8).
- Whether Cloudflare's Workers/DO spending limits can be set through an API (SEC-10).
- Plain-HTTP handling of a custom-domain zone without "Always Use HTTPS" in the owner's account (SEC-23).
- Whether Fly resolves a tag to a digest once at machine create/update (SEC-13 assumes later updates re-resolve).
- Which fields `npm ls -g --json` reports for globals installed from git, tarballs or links (SEC-13 item 6).
- Browser behaviour of PDFs under `CSP: sandbox` (already a B2 test in files-api.md §9.1).
