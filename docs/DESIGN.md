# Lunafold architecture brief (input to the contracts phase)

Written by the orchestrator on 2026-12-16, before research. The contracts phase turns this into `contracts/`.
Items marked **VERIFY** must be checked against primary sources (results go in `docs/research/`). Where research
contradicts this brief, research wins and the change is recorded in `contracts/DECISIONS.md`.
Scope comes from the owner's plan, which is private; nothing here may drop a plan item.
Updated 2026-12-16 after the owner's plan change ("Access everywhere": WebDAV with per-device app passwords, in-browser
editing, open in app, setup step 7): see §1, §2, §4, §9, §9a and §11–§15.

## 0. Environment facts (checked 2026-12-16 on the owner's Mac)

- macOS 27 arm64. Node 22.22 + npm 10.9, bun 1.4, Go 1.27.5 (Homebrew), git, gh (logged in as the owner, `hazemdawahi`),
  Docker Desktop 29.9.2 running (linux/arm64 VM, 14 CPUs, 7.7 GiB; buildx 0.38.1 for multi-arch builds).
- Claude Code 2.1.341 (Homebrew). npm latest: `@anthropic-ai/claude-code` 2.1.351, `@anthropic-ai/claude-agent-sdk` 0.3.351.
- ACP: latest schema release `schema-v1.39.0` (github.com/agentclientprotocol/agent-client-protocol); TS SDK
  `@agentclientprotocol/sdk` 2.15.0. The Claude adapter moved: **`@agentclientprotocol/claude-agent-acp` 0.118.1**
  (repo agentclientprotocol/claude-agent-acp; the old `@zed-industries/claude-code-acp` 0.16.2 is stale).
  Codex adapter `@agentclientprotocol/codex-acp` 2.16.1. Go SDK `github.com/coder/acp-go-sdk` v0.20.0.
- Cloudflare: wrangler 4.175.0, `@cloudflare/vitest-pool-workers` 0.23.0, `@simplewebauthn/server` 14.2.1, hono 5.0.3.
- Go libraries available: fsnotify v1.10.1, coder/websocket v1.8.16, fyne.io/systray v1.12.2,
  zalando/go-keyring v0.2.9, creack/pty v1.1.24, golang.org/x/text v0.45.0.
- Names (owner's decision): the project lives under the owner's personal GitHub account: repo `github.com/hazemdawahi/lunafold`
  (not created yet), Go module `github.com/hazemdawahi/lunafold/app`, container image `ghcr.io/hazemdawahi/lunafold-machine`,
  release binaries on that repo's GitHub Releases. npm package name `lunafold` (free). `lunafold.com` belongs to someone else.
- Claude Code state on this Mac (structure only):
  - Transcripts: `~/.claude/projects/<enc(cwd)>/<sessionId>.jsonl`. Subagents: `<sessionId>/subagents/agent-<id>.jsonl`
    + `agent-<id>.meta.json`; workflow agents: `<sessionId>/subagents/workflows/wf_<id>/agent-<id>.jsonl|.meta.json`.
  - `enc` rule: every character not in `[A-Za-z0-9]` becomes `-` (88/88 local projects match; long-path behaviour unverified).
  - Record types seen in 2.1.341: user, assistant, system (subtypes compact_boundary, informational, api_error,
    local_command), attachment, file-history-snapshot, file-history-delta, queue-operation, last-prompt, ai-title, mode,
    agent-setting, api-request, api-request-blob, api-request-route, api-request-shape, data-flow-records,
    data-flow-incomplete, atis-latch, bridge-session, session-owner, frame-link, tools-used, cost-state, derived-from,
    artifact-*. Unknown record types must be preserved byte-for-byte and ignored by parsers.
  - Compaction: `system` record with subtype `compact_boundary`, `compactMetadata`, `logicalParentUuid`; the following
    `user` record has `isCompactSummary: true`. `last-prompt` records carry `leafUuid`; `ai-title` carries a title.
  - Fields with absolute paths include `cwd`, tool inputs/results, `file-history-delta.trackingPath`.
  - Other entries: `file-history/<sessionId>/<hash>@v<n>`, `session-env/<uuid>`, `shell-snapshots/`, `sessions/`, `state/`,
    `plugins/`, `skills/`, `commands/`, `agents/`, `history.jsonl`, `ide/`, `debug/`, `cache/`, `telemetry/`, `uploads/`,
    `backups/`, `chrome/`. No `todos/` or `plans/` directory exists right now (**VERIFY** where 2.1.x keeps to-dos and plans).
  - `settings.json` keys include `env`, `hooks`, `permissions`, `enabledPlugins`, `extraKnownMarketplaces`, `model`.
  - `~/.claude.json` holds `oauthAccount`, `userID`, `machineID`, user-scope `mcpServers`, and
    `projects{<absolute path>: {allowedTools, mcpServers, enabledMcpjsonServers, disabledMcpjsonServers,
    hasTrustDialogAccepted, lastSessionId, ...}}`.
  - macOS credentials live in the Keychain (no `~/.claude/.credentials.json`).

## 1. Scope and priorities

- **MUST** = the demo loop from the README: Claude Code live on the phone → close the laptop → it keeps going on the
  cloud machine → open the laptop → the session is back, nothing lost; plus setup, sync, modes and the safety basics.
- **SHOULD** = every other v1 item in the plan, including all of "Access everywhere" (web page, WebDAV with app
  passwords, in-browser editing, open in app).
- **COULD** = extras; leave clean extension points.
- Platforms v1: laptop = macOS (arm64 + amd64); cloud machine = Linux container (amd64 + arm64). All Go code must build
  on Linux (cloud runner, CI); macOS-only parts sit behind build tags.

## 2. Components and repo layout

```
docs/          DESIGN.md, research/, reviews/
contracts/     specs (md), schema/ (JSON Schema 2020-12), examples/, ts/ (TS types + conformance tests)
app/           Go module github.com/hazemdawahi/lunafold/app — one binary `lunafold`:
               laptop daemon + CLI + tray + cloud runner
  internal/contract/   Go wire types + seam interfaces (owned by the contracts phase)
router/        Cloudflare Worker + Durable Object (B1)
router/src/webdav/  WebDAV endpoint inside the Worker (B3), using B1's file services through a contract interface
router/web/    web page / live view PWA (B2), own package.json; build output served as Worker static assets
providers/     TypeScript machine providers (Fly, own machine), used by router and setup (C1)
machine/       Dockerfile, entrypoint, tool list for the cloud machine image (C1)
deploy/        Fly config, docker-compose and install.sh for an own Linux machine (C1)
setup/         npm package `lunafold` → `npx lunafold init` (C2)
e2e/           local end-to-end harness (integration step)
```

## 3. Core concepts

- **Deployment**: one owner; one router (Worker + one Durable Object `Control`), one bucket, zero or one cloud machine,
  one or more laptops (v1 tests one laptop).
- **Device**: `laptop` or `machine`, each with its own token. Owner browsers use passkey web sessions.
- **Space**: a synced folder root on the laptop (picked at init). Setup creates one; APIs are space-scoped.
- **Project**: a directory inside a space where agent sessions run (session cwd).
- **Session**: one agent conversation; for Claude, the Claude session UUID. Registry lives in the DO.
- **Runner**: the device currently allowed to drive a session (holds its lease).

## 4. Storage model (**VERIFY** R2 features and limits)

- Router-mediated: devices and the live view never hold storage credentials; all object access goes through the Worker
  (R2 binding by default; S3-compatible services through an aws4fetch adapter).
- **Blobs**: content-addressed, `blobs/<sha256>`, immutable. Upload with store-side checksum verification (R2 put
  `sha256` option) and dedupe via a "which are missing" query. Large blobs via multipart.
- **File** = ordered list of chunk hashes + size + crc32 + mode + mtime + kind (file | symlink). Writers pick chunking;
  recommended FastCDC (min 256 KiB, avg 1 MiB, max 4 MiB) so an append re-uploads only the tail; files ≤ 1 MiB are one chunk.
- **Index and history** (application-level versioning, so any S3-compatible store works; do not rely on bucket
  versioning): the DO's SQLite holds the current index per namespace (path → entry) and an append-only commit log
  (seq, device, epoch, ts, changes). File history = log query; restore = a new commit. Retention 30 days by default.
  Periodic index checkpoints to the bucket for disaster recovery. Blob GC = incremental mark-and-sweep on DO alarms,
  after retention + grace.
- **Commit protocol**: per-path compare-and-swap; each change names the entry version it was based on; all-or-nothing
  per commit; a mismatch returns 409 with the current entries of the conflicting paths. Commits to a session's state
  also carry the session lease epoch and are rejected when stale (fencing).
- **Change feed**: the DO broadcasts `sync.head {namespace, seq}`; devices pull `changes?since=`.
- **Paths**: relative to the space root, `/` separators, Unicode NFC, no `..`, no leading `/`, length limits. Case
  collisions (Linux vs case-insensitive macOS): the second path gets a conflict-copy name on case-insensitive filesystems.
- **Ignore rules**: built-in defaults (node_modules, .venv, venv, `__pycache__`, .DS_Store, editor swap files, common
  build caches), then `.gitignore` semantics, then `.lunafoldignore` (can re-include with `!`). Gitignored agent files
  that must sync (CLAUDE.local.md, `.claude/settings.local.json`) are included by default. The never-synced denylist
  (§5) overrides everything.
- **`.git`**: synced (it holds uncommitted work and history) except lock and temp files (`*.lock`, `gc.pid`,
  `objects/pack/tmp_*`, …). Remote changes are applied into `.git` only when no `index.lock` exists. No conflict copies
  inside `.git`: the lease holder wins, the loser's version stays in history. (Contracts phase: confirm or improve.)
- **Conflict copies**: `name (conflict from <device> YYYY-MM-DD HHMMSS).ext` next to the original; both committed;
  `sync.conflict` event to the UI.
- **Mass-delete guard**: client side (the syncer never propagates deletes when the root is missing, unmounted or empty,
  or when a batch deletes more than max(50 files, 30 % of tracked files)) and server side (such a commit gets 409
  `mass_delete_guard` + a confirmation id; the owner confirms in the live view or CLI, or restores). Thresholds configurable.
- **Per-file locks**: advisory, TTL'd locks in the DO `{namespace, path, device, reason: open-in-app | uploading |
  agent-writing | user, expiresAt}`. The syncer does not overwrite a path locked by another device (Office `~$` owner
  files create a lock); the live view shows locks and refuses to overwrite unless forced. Conflict copies stay the
  safety net for apps Lunafold cannot see.
- Symlinks stored as links (never followed); exec bit kept; max file size 5 GiB by default.
- WebDAV and in-browser edits need: explicit directory entries (MKCOL, empty folders), a strong ETag per entry (its
  content version), atomic multi-path commits (MOVE/COPY of folders), and lock tokens. WebDAV LOCKs are the same
  advisory locks as above; every WebDAV write is an ordinary commit (CAS, history, conflict copies, mass-delete guard).

## 5. Agent state capture (Claude Code first)

Agent state lives in its own namespace (not inside the project tree), using the same blob/index/commit machinery.

- **Session state** (two-way, lease-fenced): `<sessionId>.jsonl`, `<sessionId>/subagents/**`,
  `file-history/<sessionId>/**`, and to-dos/plans tied to the session (**VERIFY** where 2.1.x stores them).
- **Project memory** (two-way): Claude's per-project memory dir if any (**VERIFY** auto-memory location). Project
  CLAUDE.md, CLAUDE.local.md, `.claude/`, `.mcp.json` are project files and sync with the folder.
- **User config** (laptop → cloud, sanitized, one-way in v1): `~/.claude/CLAUDE.md`, `settings.json`, `skills/`,
  `commands/`, `agents/`, `plugins/` (**VERIFY** which plugin files hold absolute paths), output styles, status-line
  scripts referenced from settings, user-scope `mcpServers` from `~/.claude.json`, and the `projects[<path>]` entries for
  projects inside the space (allowedTools, mcpServers, enabledMcpjsonServers, disabledMcpjsonServers,
  hasTrustDialogAccepted) with path keys rewritten.
- **Tool setup** (plan: "your tool setup copied to the cloud machine"): user config above + a record of the laptop's
  global npm packages / Python tools the agent uses + an optional user script `~/.lunafold/machine-setup.sh` run on the
  cloud machine at every start (agents.md §5). Contracts phase: define the minimal useful version.
- `~/.claude/history.jsonl` (prompt history): COULD (merge by timestamp, filtered to the space).
- **Never synced** (enforced by every writer; the router rejects what it can detect): Keychain items,
  `~/.claude/.credentials.json`, `~/.claude.json` fields `oauthAccount`, `primaryApiKey`, `customApiKeyResponses` and
  any token/secret/key fields (**VERIFY** full list), `session-env/`, `shell-snapshots/`, telemetry/cache/debug/ide/
  backups/chrome, `settings.json` `env` values with secret-looking names (names kept, values redacted), `apiKeyHelper`,
  `awsAuthRefresh`, `awsCredentialExport`, `otelHeadersHelper` (dropped), MCP server env/header values that look
  secret (redacted and reported as "needs a secret on the cloud machine"), and project files matching secret patterns
  (`.env`, `.env.*` except `.env.example`/`.env.sample`, `*.pem`, `*.key`, `*.p12`, `id_rsa*`, `id_ed25519*`, `.npmrc`,
  `.pypirc`, `.netrc`, `.aws/`, `.ssh/`, `.gnupg/`, `credentials.json`, `service-account*.json`, `*.keystore`),
  with a per-space override list.
- Transcript records with credential-like fields (`api-request-route.credential`, `api-request.account`, `session-owner`):
  **VERIFY** their shape and redact if they carry secret material.

**Path rewriting**

- Storage holds agent state in a logical form: absolute path prefixes replaced by tokens
  (e.g. `@@LF_SPACE:<spaceId>@@`, `@@LF_HOME@@`; any literal `@@LF_` in data is escaped). Longest prefix first.
  Applies to every JSON string value (cwd, tool inputs/results, message text), to JSON object keys that are paths
  (`~/.claude.json` projects map), and to directory names derived from paths (`enc(projectPath)` recomputed per machine).
- JSONL processing is line-wise and lossless: unknown fields kept, numbers kept exactly (Go: `UseNumber`/RawMessage
  walk), no HTML escaping, unparseable lines passed through untouched. Append optimization: only new lines are
  transformed and uploaded; if an earlier part changed, re-upload the whole file.
- Each device materializes with its own prefixes. Cloud default `pathMode=mirror`: the container recreates the laptop's
  HOME and space paths (e.g. `/Users/<name>/...`) so the transform is identity and the agent sees the same paths (keeps
  the prompt cache warm across a handoff). `pathMode=rewrite` (HOME=/home/luna, spaces under /work) must also work; the
  E2E tests use it.

## 6. Agent runtime: ACP + a small adapter per agent

- The Go app is an ACP client; one agent process per running session; JSON-RPC over stdio.
- **Claude adapter** (Go): runs `claude-agent-acp` from `@agentclientprotocol/claude-agent-acp` (pinned). Auth by env:
  `CLAUDE_CODE_OAUTH_TOKEN` (from `claude setup-token`) or `ANTHROPIC_API_KEY`; the laptop uses the user's existing login.
  **VERIFY**: load/resume/list support and method names; whether ACP sessionId == Claude session id == transcript file
  name; resuming a session created by the TUI; same id vs fork; permission option kinds; modes; client fs/terminal use;
  Node version.
- Adapter duties: locate transcripts; parse them into canonical history events (stable key = record uuid + block index);
  detect turn state (idle / mid-turn / awaiting permission / interrupted) from the transcript tail; resume (ACP method or
  CLI flags); send a continuation prompt when resuming mid-turn; list sessions and titles (`ai-title`); report auth
  status (subscription token / API key / none; warn on API-key billing; **VERIFY** precedence when both are set).
- **Canonical history vs live deltas**: the live view's history is built from transcript-derived canonical events with
  stable keys (idempotent, deduplicated, independent of which machine produced them). Event payloads use ACP
  `SessionUpdate` shapes (user_message_chunk, agent_message_chunk, agent_thought_chunk, tool_call, tool_call_update,
  plan, …) so one renderer serves every agent. ACP streaming chunks are relayed as **ephemeral** events for the typing
  effect and superseded when the record lands. Permission requests, turn start/end and errors are first-class events.
  Whoever holds the lease tails the transcript and emits canonical events; transcript changes that arrive by sync never
  re-emit.
- **Prompt queue**: prompts sent during a running turn are queued (DO) and delivered at turn end. Cancel → ACP cancel.
- **Permission requests**: runner → router → all viewers; first answer wins; persisted until resolved; the agent waits;
  the session shows "awaiting approval".
- **TUI sessions** (plain `claude` in a terminal on the laptop):
  - The daemon watches transcripts, registers the sessions and streams canonical events (read-only on the phone).
  - Claude Code hooks installed by `lunafold hooks install` (**VERIFY** hook names, I/O and blocking semantics):
    SessionStart / UserPromptSubmit / Stop / SessionEnd for exact activity state; a PreToolUse + UserPromptSubmit guard
    that blocks with a clear message when the session's lease is held elsewhere (a stale TUI after a handoff);
    PermissionRequest (if it exists) to ask the phone (SHOULD). Installing must not clobber the user's own hooks.
  - `lunafold claude [args]`: a PTY wrapper around the real `claude` TUI (SHOULD; it makes "open laptop → Switch to
    laptop" one keypress): registers the session, shows a banner on lease loss, asks on wake whether to switch a
    session that stays on the machine, and when the session comes back restarts
    `claude --resume <id>` in the same terminal (with a continuation prompt if needed). Typing phone prompts into an
    idle wrapped TUI: COULD.
- Later agents: Codex (`@agentclientprotocol/codex-acp`), Gemini CLI (native ACP mode, **VERIFY** flag), OpenCode
  (**VERIFY** `opencode acp`). Interfaces must not be Claude-specific.

## 7. Modes, presence, leases (state machine lives in the DO)

- Mode ∈ {auto (default), laptop, cloud}, per deployment; switchable from the live view, CLI and tray.
- Presence: each device keeps a WebSocket to the router; heartbeat every 10 s; the laptop sends `presence.sleeping` on
  system will-sleep; offline after 30 s without heartbeat; a WebSocket close starts a 20 s grace window (network blips).
- Lease per active session: {holder, epoch, expiresAt}; renewed by the holder's heartbeats; TTL 60 s; the holder
  self-fences (stops driving the session) 15 s before expiry without router contact. Session-state commits carry the
  epoch; stale epochs are rejected.
- Session states: idle, running, awaiting_permission, handoff, paused(reason), error(reason); plus where
  (laptop | cloud | none) and kind (tui | acp).
- Desired runner for a session that needs one (running / awaiting approval / queued prompt): mode laptop → laptop (if
  away → paused); mode cloud → machine; mode auto → laptop if present and awake, else machine, except that a
  session the machine ran stays on it until the owner switches it, the mode becomes laptop or the machine stops
  (D-129). Idle sessions need no runner and hold no lease.
- **laptop → cloud**: trigger = graceful sleep, lease expiry, or mode → cloud. Graceful: the laptop cancels its ACP
  turns / records the TUI turn state, flushes sync (≈20 s budget) and releases leases with `{continue: midTurn}`; the DO
  starts the machine if needed and grants lease epoch+1 with `resumeFrom` (the index seq and transcript version the
  runner must reach first). The cloud runner syncs, materializes state, resumes via ACP, sends the continuation prompt
  if the turn was cut, and streams.
- **cloud → laptop**: trigger = the owner's **Switch to laptop** (web page, the `lunafold claude` terminal's question,
  `lunafold bring-back`), either when the machine's reply ends or now (cancel + continue on the laptop); mode → laptop
  → immediate cancel; the machine stopping (its idle exit or the owner's stop) ends every stay. A session the machine
  ran stays there when the laptop comes back in auto mode: nothing is cut or moved automatically (D-129). If the
  machine cannot run it (start failed, own machine offline, budget reached, no credential), the present laptop does.
  The cloud flushes and releases; the laptop syncs in. A session open in a wrapped TUI on the laptop is granted back
  as `tui`, and the wrapper restarts `claude --resume <id>` in the same terminal (prompts queued meanwhile make it an
  `acp` grant instead: they run in the daemon, and the wrapper tells the user to run `lunafold claude --resume <id>`);
  a stale unwrapped TUI keeps the session paused until it exits, and the hook tells it to exit and run
  `lunafold claude --resume <id>` (§16.9); other sessions resume in the daemon.
- Machine start failure: retry with backoff (5 s, 15 s, 45 s), then paused(machine_start_failed) with a retry button.
- Scale to zero: the runner exits after 10 min with no leases and no pending work → the Fly machine stops.
- A phone prompt to an idle session: the DO picks the runner by mode, grants the lease, delivers the prompt.

## 8. Router (Cloudflare Worker + Durable Object)

- Worker: HTTP API, WebSocket upgrades, static assets (live view). Hono or plain fetch (**VERIFY** hono 5 on Workers).
- DO `Control` (SQLite-backed, WebSocket Hibernation, alarms): devices, passkeys, web sessions, setup codes, settings
  (mode, thresholds), spaces, index, commits, locks, sessions, leases, per-session event log (seq), prompt queue,
  machine state, guard confirmations.
- WebSockets: `/v1/ws/device` (bearer device token) and `/v1/ws/view` (cookie + Origin check). JSON envelope
  `{v, type, id?, ts, ...}`; per-session `seq`; viewers subscribe with `sinceSeq` for replay; devices ack. Messages
  < 1 MiB; large payloads offloaded to blobs.
- Event retention: canonical events kept per session (paged reads); ephemeral events short-lived.
- Free-plan friendliness (**VERIFY** limits): no CPU-heavy work in the Worker (no hashing big bodies — use store-side
  checksum checks; zip streaming uses stored crc32 so no compression or hashing happens in the Worker); respect
  subrequest limits; document when Workers Paid is needed.

## 9. Access everywhere: the web page (PWA, formerly "live view")

Served by the Worker (static assets with SPA fallback); installable (manifest, icons, a service worker that caches only
the app shell). Passkey sign-in. Screens: **sessions** (state, where, title, project, updated; open / resume / new);
**session** (full history then live; safe markdown; collapsible tool calls; diffs; plan/to-dos; approve/deny; cancel;
prompt box with queue state; "Switch to laptop", when the reply ends or now); **files** (browse; view text, code,
PDF, images, Excel as tables; upload; download a file or a folder zip; history and restore; conflicts; locks);
**status** (mode switch, device
presence, machine state and start/stop/resize, agent auth status and billing warning, sync status, mass-delete
confirmations). Mobile-first, dark/light. Stack: Preact + Vite + TypeScript (or equally small); SheetJS from the
cdn.sheetjs.com tarball for xlsx; native PDF viewing; sanitize any HTML. Strict CSP.

## 9a. Access everywhere: WebDAV, in-browser editing, open in app

- **WebDAV endpoint** at `<router>/dav/` (RFC 4918 class 1 + 2: OPTIONS, PROPFIND depth 0/1, GET/HEAD with Range, PUT,
  DELETE, MKCOL, COPY, MOVE, LOCK/UNLOCK, minimal PROPPATCH). Each space is a top-level collection. Every write is an
  ordinary commit (same CAS, version history, conflict copies, mass-delete guard, per-file locks); WebDAV lock tokens
  are the same advisory locks the syncer and the web page respect. ETag = content version; If-Match / If honoured.
  PUT bodies stream straight to storage; the size cap is the Worker request-body limit (**VERIFY**, and document it).
- Phones need a third-party WebDAV file app (the iOS Files app connects only to SMB): e.g. Documents (Readdle) on iOS,
  Solid Explorer on Android (**VERIFY** which apps let other apps open and save in place). Desktop clients (Finder,
  Windows Explorer, rclone, Cyberduck) should work too.
- **App passwords** (WebDAV clients cannot use passkeys): see §11. Created in the web page, the CLI, or setup step 7.
- **In-browser editing** (Files tab): text and code files with a mobile-friendly editor (e.g. CodeMirror 6); save = a
  CAS commit against the version opened; an "editing" lock while open; on conflict, show both and offer merge,
  overwrite, or save as a conflict copy.
- **Open in app**: open Office files and PDFs in the phone's own app and save them back (**VERIFY** the best flow per
  platform: Office URI schemes such as `ms-excel:ofe|u|<url>`, Web Share API with files, Android Web Share Target to
  receive the saved file back, iOS markup, WebDAV-backed file apps). Baseline that always works: download with the right
  type and name, then "replace with new version" upload to the same path (CAS-checked).

## 10. Cloud machine

- Image (Debian bookworm-slim): Node 22 LTS, `@agentclientprotocol/claude-agent-acp`, `@anthropic-ai/claude-code` (both
  pinned), git, ripgrep, jq, curl, openssh-client, zip/unzip, python3 + pip/venv with openpyxl, pandas, xlsxwriter, pypdf,
  pdfplumber, reportlab, python-docx; poppler-utils, qpdf; LibreOffice Calc headless (**VERIFY** size; maybe a `-full`
  variant); tini; the `lunafold` binary built from `app/`. Non-root user `luna` (uid 1000); writable `/Users` and
  `/home/luna` for path mirroring. Entrypoint `lunafold runner`. No inbound ports: the runner dials out.
- Env: `LUNAFOLD_ROUTER_URL`, `LUNAFOLD_MACHINE_TOKEN` (secret), `CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_API_KEY`
  (secret), `LUNAFOLD_IDLE_EXIT`, `LUNAFOLD_DATA` (/data cache; optional volume), `LUNAFOLD_PATH_MODE`, `LUNAFOLD_LOG_LEVEL`.
- `MachineProvider` (TypeScript, `providers/`): status, start, stop, resize, sizes, plus setup helpers (create app and
  machine, set secrets, destroy). Fly provider via the Machines REST API (**VERIFY** endpoints, token types and scopes,
  secrets, suspend vs stop, restart policy so a process exit stops the machine). Own-machine provider: always-on
  container; start/stop report "always on"; status from presence.
- Sizes (Fly, **VERIFY** names and prices): small (shared-cpu-2x, 2 GB), medium (performance-2x, 4 GB),
  large (performance-4x, 8 GB). Resize at a safe point (no running turn) unless forced.
- Own Linux machine: `docker run`/compose with `--restart unless-stopped`, env file mode 600, named volume for /data;
  install over SSH or by a copy-paste one-liner.

## 11. Auth and security

- Owner passkeys (WebAuthn): RP ID = router host; user verification required; registration only with a one-time setup
  code (10 min, single use, rate-limited) minted by the laptop CLI (admin token) or a signed-in owner; several passkeys
  allowed; list/revoke in the UI.
- Web sessions: random id in an HttpOnly, Secure, SameSite=Strict cookie, stored hashed in the DO, 30-day sliding
  expiry, revocable. Origin check on every state-changing request and WebSocket upgrade.
- Device tokens: 256-bit random, prefixed `lfd_`, stored hashed (SHA-256) in the DO. Laptop keeps its token in the macOS
  Keychain; the machine token lives in Fly secrets or the own-machine env file (600). An admin token (setup/CLI) is
  also hashed and used for bootstrap, setup codes and device management.
- App passwords (WebDAV): per device, ≥128-bit random in a readable format, shown once, stored hashed (SHA-256 is
  enough for high-entropy secrets; no slow hash per request), HTTP Basic over HTTPS only, scope = files only (no
  sessions, modes or machine control), optional per-space restriction, failed-attempt rate limits, list and revoke in
  the web page and the CLI.
- Agent credentials never touch the router or storage: each machine keeps its own; machines report only auth kind and health.
- No plaintext secrets in the router except Worker secrets (Fly API token — app-scoped if possible, **VERIFY** — and S3
  credentials when not using the R2 binding).
- Security headers (CSP, HSTS, frame-ancestors none, Referrer-Policy); agent markdown/HTML sanitized; files served as
  attachments unless a safe type; path traversal checks; size and rate limits.

## 12. Setup (`npx lunafold init`)

Node ≥ 20 CLI in TypeScript. About five minutes: (1) pick the folder (default cwd) → space; (2) Cloudflare: bundled
wrangler `login` (OAuth), create the R2 bucket, deploy the router (prebuilt bundle + assets shipped in the package), set
secrets, find the workers.dev URL (**VERIFY** commands and APIs); (3) cloud machine: Fly (token from flyctl if present,
or pasted) → create app + machine with the published image, set secrets, leave it stopped; or own Linux machine (SSH +
Docker, or print a one-liner); (4) connect agents: run `claude setup-token` (user finishes in the browser) or paste an
API key → stored only as a machine secret; billing check; (5) passkey: open `<router>/setup#code=…` on the phone (via
the QR) or on the laptop; (6) QR code in the terminal → phone → add to home screen; (7) optional: create an app password and show how to
connect the phone's file app (WebDAV URL, username, password, suggested apps). Also: install the laptop app (Go
binary from GitHub Releases for darwin-arm64/amd64; dev mode builds from this repo), write `~/.lunafold/config.json`,
store laptop + admin tokens in the Keychain, install a launchd agent, install the Claude Code hooks, start the daemon,
first sync with progress. Re-runs are idempotent; `lunafold doctor`; an uninstall path.

## 13. Parallel build ownership

- **A1 sync**: storage client (router HTTP API), chunker, scanner + watcher (FSEvents/fsnotify; **VERIFY** macOS limits
  for big trees), index/commit engine, conflict copies, guards, locks client, ignore rules, NFC/case handling.
- **A2 state + agent adapters**: state capture (which files, sanitize, tokenize/detokenize), Claude adapter (history
  parsing, turn-state detection, resume, continuation, titles, auth status), hooks (install + handler subcommand),
  and a fake ACP agent for tests (`app/cmd/fake-acp-agent`: mimics claude-agent-acp — new/load/resume/prompt/cancel,
  permission requests, writes Claude-format transcripts, scripted behaviours).
- **A3 runtime**: CLI (`daemon`, `runner`, `status`, `mode`, `sessions`, `hooks`, `claude`, `doctor`, `tray`, …),
  config, router client (WebSocket, reconnect with backoff, heartbeats, acks, replay), ACP client (coder/acp-go-sdk if
  suitable), session runner (leases, handoff, continuation, prompt delivery, permission relay), power events (macOS
  IOKit will-sleep/did-wake via cgo, build-tagged; Linux no-op), local control socket (daemon ↔ CLI/hooks/wrapper/
  tray), PTY wrapper, tray (build-tagged), Keychain.
- **B1** router core. **B2** web page (live view, files, in-browser editing, open in app). **B3** WebDAV endpoint
  (`router/src/webdav/**`), using B1's file services through a TypeScript `FilesService` interface defined in the
  contracts (B1 implements it; B3 tests against a fake). **C1** machine image + providers + deploy. **C2** setup.
- Seams between A1/A2/A3 are Go interfaces in `app/internal/contract`; everyone else meets at the wire contracts.

## 14. Testing

Unit tests everywhere; contract conformance tests (examples validated in Go and TS); the fake ACP agent; a local E2E
harness (router under wrangler dev/Miniflare, a laptop instance and a cloud runner instance with different HOME and
space paths, the fake agent, and a local-process machine provider in place of Fly) covering the demo loop. The chaos
phase adds: laptop closes mid-task / mid-sync / mid-handoff, network drops, expired tokens, machine fails to start,
conflicts, mass deletes, big files, two sides running one session, compact on laptop → resume in cloud with matching
context, and a phone edit over WebDAV while the agent edits the same file. WebDAV conformance: litmus (in Docker)
against wrangler dev, plus rclone as a scripted WebDAV client.

## 15. Defaults (contracts phase: one table in config.md)

Heartbeat 10 s; offline after 30 s; WebSocket-close grace 20 s; lease TTL 60 s; self-fence at 45 s; graceful-sleep
flush budget 20 s; machine start timeout 90 s; start retries 3 (5/15/45 s); idle exit 600 s; transcript sync debounce
1 s (immediate at turn end and before a handoff); file sync debounce 2 s; mass-delete threshold max(50, 30 %);
history retention 30 days; GC grace 7 days; max file 5 GiB; event payload cap 256 KiB; ephemeral event TTL 1 h;
setup code TTL 10 min; web session 30 days sliding; WebDAV lock timeout 10 min (max 1 h); WebDAV PUT cap = the Worker
request-body limit; app-password failures 10 per 15 min per IP.

## 16. Orchestrator decisions after research (2026-12-16)

These settle the trade-offs the research (`docs/research/*.md`) left open and override earlier sections of this brief.

1. **Cloudflare plan**: the supported configuration is Workers Paid ($5/month). Free must still work for small folders,
   with documented caps and clear errors: WebDAV uploads ≤ 8 MiB (only WebDAV bodies are hashed in the Worker, and Free's
   10 ms CPU can't hash more), first syncs bounded by Durable Object row-write quotas (keep the SQLite schema compact,
   e.g. pack index entries per directory, so a 100k-file first sync fits a day's Free quota), zip downloads bounded by
   subrequest limits. Setup detects or asks which plan is in use and sets the caps. No extra architecture just for Free.
2. **Uploads and hashing**: devices and the web page chunk and hash on their side (browser WebCrypto for Files-tab
   uploads) and R2 verifies each chunk's sha256 on put; the Worker never hashes those. Only WebDAV PUT bodies are cut into
   4 MiB chunks and hashed in the Worker. No multipart for blobs (chunks are ≤ 4 MiB). Request bodies are capped at 100 MB
   on workers.dev / Free / Pro zones.
3. **WebDAV conflicts**: a PUT without If-Match uses an implied base version (the version last served to that app
   password for that path, or the one its LOCK holds); if the file changed since, the upload is saved as a conflict copy
   and the original stays. Real dead-property storage for PROPPATCH; full lock records (token, scope, depth, owner,
   timeout); `DAV: 1, 2` (Finder mounts read-only without class 2).
4. **Domain**: workers.dev by default; an optional custom domain at setup, recommended when the phone's WebDAV app is
   blocked by workers.dev's Browser Integrity Check (Lunafold's own clients always send a custom User-Agent). Passkeys
   are bound to the host, so switching domains means registering passkeys again; setup says so.
5. **Phones**: drop the Office URI schemes (they need Microsoft's WOPI partner program). Open in app and save back =
   iOS: a WebDAV app that plugs into the Files app (Owlfiles, FE File Explorer, WebDAV Manager) so Office and PDF apps
   open and save in place; Android: the installed web page as a Web Share Target to receive edited files back, plus
   Owlfiles or DAVx⁵; everywhere: download, then "replace with new version". The in-browser editor is CodeMirror 6; its
   "editing" lock is informational and never blocks agent syncs.
6. **User content never runs on the web page's origin**: downloads are attachments; inline previews carry
   `Content-Security-Policy: sandbox` and `X-Content-Type-Options: nosniff` (or raw content is served from a separate
   origin).
7. **Session-state scope**: sync session state for sessions inside the space that are active or recent (modified within
   14 days, configurable) plus any session opened or resumed through Lunafold; older sessions are listed with metadata
   and uploaded on demand while the laptop is online. Upload what resume needs first (transcript, tool-results,
   file-history), then the rest (subagents, workflows, uploads) lazily, with size warnings. Claude's own 30-day
   transcript cleanup never propagates as a delete. `~/.claude/sessions/` is machine-local.
8. **Rewritten transcripts** (tail truncation, GC, `.superseded` / `.orphaned`): detect by prefix hash, re-upload, and
   emit retract events for canonical history. Canonical event keys follow the ACP adapter's ids (assistant
   `message.id`, user record uuid, `tool_use` id) so live and transcript-derived events dedupe.
9. **Lease-fenced uploads**: a device uploads a session's state only while it holds that session's lease; anything a
   stale TUI writes afterwards becomes a conflict branch. The stale-TUI guard says: exit and run
   `lunafold claude --resume <id>` (a running TUI never reloads its transcript, and `/resume` hides the current session).
10. **Claude Code version alignment**: point the ACP adapter at the installed `claude` via `CLAUDE_CODE_EXECUTABLE` on
    both machines; the cloud runner installs the laptop's exact Claude Code version on first use (cached on the /data
    volume). Mid-turn continuation uses `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1`, with Lunafold's own continuation prompt
    as the fallback.
11. **ACP client**: a small hand-written Go JSON-RPC client (not coder/acp-go-sdk): no line-length limit (lines reach
    24 MB+), unknown fields kept, form elicitation (AskUserQuestion) relayed to the phone.
12. **Agent credentials**: each machine gets exactly one credential (the runner strips the others from the agent's env).
    Lunafold never offers claude.ai login and never routes Claude credentials through the router: the owner runs
    `claude setup-token` (or pastes an API key) on the laptop and setup writes it straight into the machine provider's
    secrets; later changes go through the laptop CLI, never the phone. The README states the terms caveat from
    `docs/research/acp.md`.
13. **Fly defaults**: Debian trixie + a Node LTS (24 or 26) base; small = shared-cpu-2x with 4 GB; a /data volume
    (10 GB default) so cold starts don't re-download everything; region picked explicitly from the non-deprecated list;
    restart policy on-failure and the runner exits 0 to stop; no suspend; the Worker gets an app-scoped deploy token
    minted by setup; resize only between turns. Own machine: `LUNAFOLD_IDLE_EXIT=0`.
14. **Router code**: route WebSocket upgrades and `/dav/*` before any framework; don't adopt Hono 5 (released
    2026-12-08) — plain routing or a pinned Hono 4 is fine. Tests use `@cloudflare/vitest-plugin`, not the deprecated
    `@cloudflare/vitest-pool-workers`. Commits carry idempotency keys (the runtime retries DO calls). Setup handles R2's
    one-time dashboard enablement and a missing workers.dev subdomain. Node ≥ 22.19 everywhere.
