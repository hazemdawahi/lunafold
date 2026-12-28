# Decisions and deviations

Each decision has an id that other files cite (`D-n`), the rule, the reason and the sources. **Deviation** names the
earlier text a decision overrides. Precedence: the owner's plan (private) sets scope; docs/DESIGN.md §16 decisions are followed;
elsewhere research (docs/research/*.md, retrieved 2026-12-16) beats the brief. "research x.md" means
docs/research/x.md.

## 1. Conventions and protocol

- **D-1 Protocol v1, additive only.** Later v1 releases may only add optional fields, message types, event types, error
  codes and enum values. Readers ignore unknown fields and unknown message and event types, and map unknown enum
  values to the documented fallback. A breaking change needs `/v2` routes and `protocol: 2`. Why: eight builders ship
  separately, and laptops, machines and routers update at different times. Source: task brief; README.md §2.
- **D-2 Ids.** `<prefix>_<ulid>` (README.md §4); agent namespaces `agt_<kind>`; Claude session ids stay Claude's
  UUIDs. Why: time-sortable, readable in logs, generated offline by any device.
- **D-3 Time, units, casing.** Integer epoch milliseconds (UTC); units in names (`Ms`, `S`, `Days`, `Bytes`, `Gb`);
  JSON keys camelCase; enum values and error codes snake_case. Why: one rule for Go, TypeScript and SQL.
- **D-4 Secret formats.** Tokens and codes: type prefix (`lfd_`, `lfa_`, `lfb_`, `lfs_`, `lfe_`) + 43 base64url
  characters (256 bits). App passwords: `lfp-` + 7 groups of 4 Crockford base32 characters (140 bits), typeable on a
  phone. Only SHA-256 hashes are stored. Why: prefixes allow secret scanning and catch a token pasted into the wrong
  place; long random values make a fast hash safe. Source: auth.md §1.
- **D-5 One error format.** `{"error": {code, message, retryable, retryAfterMs?, details?}}`, one HTTP status per code,
  one code space for HTTP, WebSocket errors and device warnings. Source: files-api.md §3.

## 2. Router and platform

- **D-6 Workers Paid is the supported plan; Free works with caps.** `LUNAFOLD_PLAN` selects the Free column of
  config.md §9 (WebDAV PUT ≤ 8 MiB; 900 blob checks, chunk reads and zip reads per request). Why: Free allows 10 ms CPU
  and 1000 internal subrequests per request, 100,000 DO rows written and 100,000 requests per day. Source: DESIGN
  §16.1; research cloudflare.md.
- **D-7 One SQLite Durable Object.** `Control`, reached with `env.CONTROL.getByName("control")`, declared through
  `migrations` (`new_sqlite_classes`), with a compact schema (DESIGN §16.1) so a 100k-file first sync fits Free's
  daily row quota. Why: one consistency point for leases, commits, locks and events. Source: research cloudflare.md.
  **Superseded in part by D-500:** a deployment without a bucket has more objects, for the contents of files only.
- **D-8 Routing.** WebSocket upgrades and `/dav/*` are routed before any framework; no Hono 5; `run_worker_first` for
  `/v1/*`, `/dav`, `/dav/*`, `/share-target`. Source: DESIGN §16.14; research cloudflare.md.
- **D-9 Hashing and chunks.** Devices and browsers hash and chunk; R2 checks each chunk's `sha256` on put; only WebDAV
  bodies are hashed in the Worker. One chunk up to `singleChunkMaxBytes`, FastCDC up to `largeFileThresholdBytes`, fixed
  `chunkMaxBytes` chunks above that and for Worker and browser writers; no multipart. Why: DESIGN §16.2; content-defined
  chunks keep edits inside large files cheap; fixed chunks keep Worker and browser CPU flat. Source: state.md §2.3.
  **Superseded in part by D-76:** no FastCDC; every writer uses fixed chunks above `singleChunkMaxBytes`.
- **D-10 Free heartbeats.** Constant ping/pong frames answered by the WebSocket auto-response; presence reads the
  auto-response timestamp. Why: heartbeats never wake the DO or write rows. Source: research cloudflare.md; stream.md §3.
- **D-11 Explicit lease renewal.** Holders send `lease.renew` with every held `{sessionId, epoch}` each
  `leaseRenewIntervalMs`; the reply gives `ok` and `expiresAt` per lease. **Deviation:** DESIGN §7 "renewed by the
  holder's heartbeats". Why: auto-response heartbeats never run DO code (D-10), so they cannot renew, and a holder needs
  a per-lease answer to fence on. Source: research cloudflare.md; modes.md §5.5.
- **D-12 Self-fencing.** A holder stops driving at `sentAt` of its last acknowledged renewal + `leaseTtlMs` −
  `selfFenceMarginMs`, on a clock that runs during sleep; after a wake every lease stays suspended until a renewal
  confirms it. Why: a laptop waking after expiry must never write over the machine's work. Source: DESIGN §7, §15;
  modes.md §5.5.
- **D-13 Grants count from the ack.** `expiresAt = ackReceivedAt + leaseTtlMs`; an unacknowledged grant is withdrawn
  after `leaseGrantAckTimeoutMs` and granted again with epoch + 1. Why: a grant lost in a reconnect must not block a
  session for a whole TTL. Source: modes.md §5.2–§5.4.
- **D-14 Late writes by the last holder.** While no lease is held, the last holder may still commit session files and
  events for its epoch; anyone else gets `409 stale_epoch`. Why: lazy files are uploaded after a release (DESIGN
  §16.9). Source: modes.md §5.3; state.md §13.4.
- **D-15 Canonical and ephemeral events.** Streaming chunks are ephemeral (memory only, `ephemeralEventTtlMs`);
  canonical events are stored under keys that follow the adapter's ids, so live and transcript-derived copies dedupe;
  rewritten transcripts emit `retract`. Source: DESIGN §16.8; stream.md §8.
- **D-16 Replay and retention.** One `session.subscribe` replays at most `replayMaxEvents` (more → HTTP pages); stored
  events are kept `sessionEventRetentionDays` after the last activity; the transcript stays the full record. Why:
  bounded DO storage and replay time. Source: stream.md §6, §9.
- **D-17 Prompt queue in the DO.** At most `promptQueueMax` per session, delivered at least once to the holder and
  deduplicated by `promptId` and `turn.started`. Why: prompts survive handoffs and machine starts. Source: modes.md §7.
- **D-18 Terminal sessions are read-only from the phone.** Prompts to a session attached to a terminal answer `409
  open_in_terminal`; a wrapped TUI can be interrupted; prompt injection is COULD. Why: a running TUI never reloads its
  transcript, so a second writer would fork the session. Source: DESIGN §16.9; research claude-state.md; handoff.md §10.

## 3. Agents

- **D-19 Hand-written ACP client.** Go JSON-RPC over stdio, ACP v1, stable features of schema-v1.39.0 only;
  `clientCapabilities` without fs or terminal delegation (Claude reads, writes and runs commands itself), with form
  elicitation, compaction and notices. Source: DESIGN §16.11; research acp.md; agents.md §2.4.
- **D-20 Resume by `session/resume`.** No replay; `-32002` → pull, re-materialize, retry up to `resumeRetryCount`
  times; `session/load` is not used (it replays the whole history). Source: research acp.md (adapter 0.118.1).
- **D-21 Continuation after a cut turn.** First `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` (documented for SDK mode only);
  without a built-in continuation within `continuationDetectMs`, Lunafold's own prompt (exact text in handoff.md §11).
  Source: DESIGN §16.10; research claude-state.md.
- **D-22 Claude Code versions.** The adapter always runs the installed `claude` through `CLAUDE_CODE_EXECUTABLE`
  (floor `claudeCodeMinVersion` 2.1.327). The image ships 2.1.347, the version paired with the adapter's SDK 0.3.347;
  the machine installs the laptop's exact version into `/data/claude/<version>/` before it runs a session. Why: the
  transcript format changes between versions, and adapter issues #1019 and #1319 came from version skew. Source:
  DESIGN §16.10; research acp.md, fly.md §5.1.
- **D-23 Adapter install.** `--omit=optional --ignore-scripts`: the dependency tree declares no install scripts
  (`npm view`, 2026-12-16), and omitting optional packages avoids a second ~313 MB `claude`. Source: research fly.md
  §5.1; agents.md §2.1.
- **D-24 TUI integration.** Hooks SessionStart, UserPromptSubmit, PreToolUse, PermissionRequest, Stop, StopFailure,
  Interrupt, SessionEnd and Notification run `lunafold hook <Event>`; the `lunafold claude` wrapper restarts the TUI on
  handoff; a stale TUI is told to exit and run `lunafold claude --resume <id>`. Source: DESIGN §16.9; research
  claude-state.md; agents.md §4.
- **D-25 Agent credentials.** Exactly one per machine; with both present the runner keeps the OAuth token and reports
  `multiple_credentials` (an API key would take precedence and bill per token). Set and changed only from the laptop
  CLI, straight into Fly secrets with its own app-scoped token; never through the router or the phone. Source: DESIGN
  §16.12; research acp.md, fly.md implication 10. **Extended by D-355:** at most one; without one, or once the agent has
  signed in later, its own login on the machine.

## 4. Agent state

- **D-26 Which sessions sync.** Sessions in a space that are active, modified within `sessionRecentDays` or pinned:
  resume set first, the rest lazily with size warnings; older ones on demand while the laptop is online. Claude's own
  cleanup never propagates as a delete. Source: DESIGN §16.7; state.md §13.3.
- **D-27 Allowlisted agent files.** Only the files in state.md §13.2 sync; `~/.claude/sessions/` and `.superseded` and
  `.orphaned` copies stay local. Why: `projects/` reaches many GB; unlisted files can hold secrets or machine state.
  Source: research claude-state.md.
- **D-28 Credential env entries are dropped whole.** A `settings.json` `env` entry with a credential or secret-looking
  name or value is removed, name and value; `config/redactions.json` lists the names. **Deviation:** DESIGN §5 "names
  kept, values redacted". Why: a kept name with a placeholder value would be exported on the other device and break its
  login (`ANTHROPIC_API_KEY` wins over `CLAUDE_CODE_OAUTH_TOKEN`). Source: research acp.md; state.md §14.1, §14.4.
- **D-29 Transcripts are not redacted.** Only the config class is sanitized. Why: transcripts must stay byte-exact for
  resume, event-key dedupe and append detection, and go only to the owner's bucket. Source: state.md §14.
  **Narrowed by SEC-2 (§11):** canonical events are redacted before they leave the device (stream.md §8.7), file-history
  backups of never-synced paths stay local (state.md §13.2), and the device's own secrets are replaced in uploads;
  transcripts themselves stay byte-exact.
- **D-30 Path tokens and path modes.** Device paths become `@@LF_SPACE:<id>@@`, `@@LF_CLAUDE_CONFIG@@`, `@@LF_HOME@@`,
  `@@LF_TMP@@` (escape `@@LF_ESC@@`), line by line and losslessly. The machine defaults to `mirror` (per path, for paths
  under `/Users/`), `rewrite` for tests. The temp root keeps a different uid (Mac user vs 1000), so a handoff does not
  make every path byte-identical. Source: DESIGN §5; research claude-state.md; state.md §15; machine.md §1.3.
- **D-31 Lease-fenced session uploads.** Session files commit only with the current epoch from the holder or last
  holder; anything else goes to `conflicts/sessions/<sid>/<deviceName>-<UTC>/`. Source: DESIGN §16.9; state.md §13.4.
- **D-32 Sessions are found by scanning.** Existing transcripts are located by scanning `projects/*/<sid>.jsonl`; the
  `enc` rule (state.md §16) is computed only to place a materialized session. Why: the encoding has edge cases (a
  200-character cap with a hash suffix, a different Linux fallback). Source: research claude-state.md.

## 5. Files

- **D-33 Conflict copies.** `<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>`, UTC, announced as
  `files.conflict`. Why: the same name on every device in any time zone, and on every retry. Source: state.md §8.
- **D-34 Case collisions refused.** In case-insensitive spaces, two names that differ only in case fail with `409
  case_conflict`. Why: on case-insensitive APFS the second file would overwrite the first. Source: state.md §5.3.
- **D-35 Mass-delete guard.** Commits over the threshold are stored and applied only on the owner's confirmation;
  rejection or expiry restores the files on the device. Source: DESIGN §15; state.md §9. **Extended by D-85:** the
  threshold counts over `massDeleteWindowMs` per writer, and overwrites by web, app-password and machine writers have
  their own guard.
- **D-36 `.git` authority.** No conflict copies inside `.git`: the device holding a lease of a session in that worktree
  (else the laptop) re-commits its version; the other device takes the remote one and keeps its own file in local
  `.git/lunafold-conflicts/<UTC>/`. **Deviation:** DESIGN §4 "the loser's version stays in history" (left open for this
  phase): a rejected commit never reaches history, so the loser's file is kept locally. Source: state.md §12.
  **Superseded by D-77:** the router names the git authority, and the loser's refs go to `refs/lunafold/conflicts/…`.
- **D-37 "Allow always" stays on the machine.** When config syncs to the machine, its own `permissions.allow`, `deny`,
  `ask` and `additionalDirectories` entries are kept and unioned with the laptop's. Why: approvals chosen while running
  in the cloud must survive the next config sync. Source: state.md §14.1. **Replaced in part by D-906:** the machine
  keeps only entries that no laptop ever sent, and takes out what a laptop's settings no longer have.
- **D-38 One lock record.** Syncer locks, editor "editing" locks (informational, never blocking agent syncs) and WebDAV
  locks share the state.md §11 record. Source: DESIGN §16.3, §16.5.
- **D-39 Application-level history.** Versions, restore, recently deleted and GC live in the DO over content-addressed
  blobs. Why: R2 has no bucket versioning; this is how PLAN's "R2 with versioning" is met. Source: research
  cloudflare.md; state.md §7.
- **D-40 Zip downloads.** Stored entries, CRC-32 from the index, ZIP64, exact `Content-Length`. Why: no compression CPU
  in the Worker, known length, reads bounded by `zipMaxChunkReads`. Source: files-api.md §9.2.

## 6. WebDAV and phones

- **D-41 Implied base for PUT.** `If-Match` → `If-None-Match: *` → the lock's `baseEtag` → the version last served to
  that app password (`seen`) → any. A stale base saves a conflict copy (`201` with `Location`). `seen` is recorded on
  GET and LOCK, not PROPFIND (a listing does not give the app the content, and it would cost a row per entry). Source:
  DESIGN §16.3; webdav.md §6.
- **D-42 Lock-null resources.** LOCK on an unmapped URL creates only a lock record; nothing remains without a PUT.
  **Deviation:** RFC 4918's SHOULD to create an empty resource (litmus checks only the `201`). Source: webdav.md §7.3.
- **D-43 URL layout.** `/dav/<davName>/<path>`, one collection per space; MOVE or COPY across spaces answers `502`.
  Source: webdav.md §2, §7.
- **D-44 Phone apps.** iOS: Owlfiles, FE File Explorer, WebDAV Manager (File Provider apps, so Office and PDF apps
  save in place); Android: Owlfiles, DAVx⁵. **Deviation:** PLAN's examples Documents and Solid Explorer work only
  inside their own app. Source: DESIGN §16.5; research webdav-mobile.md.
- **D-45 Open in app.** No Office URI schemes (they need Microsoft's WOPI program); Android receives edits through the
  installed page as a Web Share Target; everywhere download and "replace with new version"; editor CodeMirror 6.
  Source: DESIGN §16.5; files-api.md §11.
- **D-46 User content isolation.** Downloads are attachments; an allowlist renders inline with `Content-Security-Policy:
  sandbox` and `nosniff`. Source: DESIGN §16.6; auth.md §9; files-api.md §9.1.
- **D-47 Domain and User-Agent.** workers.dev by default; an optional custom domain, recommended when Browser Integrity
  Check answers 1010 to a WebDAV app; Lunafold's Go clients send `lunafold/<version> …` (stream.md §1). Passkeys are
  bound to the host. Source: DESIGN §16.4; research cloudflare.md.

## 7. Auth

- **D-48 Passkeys.** RP ID = router host; resident key and user verification required; algorithms −8, −7, −257;
  `@simplewebauthn/server` 14.2.1. Source: auth.md §2; research cloudflare.md.
- **D-49 Web sessions.** Cookie `__Host-lf_session`, sliding `webSessionTtlDays`; non-GET requests need the expected
  `Origin` and `Lunafold-Request: 1`. Source: DESIGN §15; auth.md §5, §8. **Superseded in part by D-82** (7-day idle,
  30-day absolute lifetime).
- **D-50 Bootstrap and recovery.** Only the SHA-256 of a one-time bootstrap token is a Worker secret; recovery sets a new
  hash and calls bootstrap with `recover: true`, which revokes admin tokens. Source: auth.md §6.
- **D-51 App passwords.** One per app or device, optionally limited to spaces and read-only; HTTP Basic, realm
  "Lunafold"; failures limited per IP. Source: PLAN; auth.md §7, §10.
- **D-52 Admin token scope.** CLI and setup only: no WebSockets and no space files (the laptop has its device token).
  Source: auth.md §4, §12. **Extended by D-79:** admin tokens are short-lived and never stored.

## 8. Machine

- **D-53 Base image.** `node:24-trixie-slim`, pinned by digest. **Deviation:** DESIGN §10 "Debian bookworm-slim + Node
  22". Why: bookworm's regular security support ended 2026-07-11, its Python 3.11 cannot take numpy 2.5, Node 22 ends
  2027-04-30. Source: DESIGN §16.13; research fly.md §5.2.
- **D-54 Sizes.** small = shared-cpu-2x 4096 MB ($0.0353/h), medium = performance-2x 4096 MB ($0.0917/h), large =
  performance-4x 8192 MB ($0.1833/h), `iad` prices. **Deviation:** DESIGN §10's 2 GB small, below Claude Code's 4 GB
  minimum. Source: DESIGN §16.13; research fly.md §4.
- **D-55 Volume.** A `flyVolumeSizeGb` (10 GB) `/data` volume, at most 5 GB on Fly's Free plan, holds a disposable blob
  cache, Claude versions and logs; trees stay on the rootfs. **Deviation:** research advised no volume by default;
  DESIGN §16.13 chose one so cold starts don't re-download everything. Source: research fly.md §1.8.
  **Superseded by D-132 and D-136:** on Fly the trees are on the volume, and there is no blob cache.
- **D-56 Scale to zero.** `restart: on-failure` (3 retries); the runner exits 0 after `idleExitS`, which stops the
  machine; no suspend (it needs ≤ 2 GB RAM). Source: DESIGN §16.13; research fly.md §3.
- **D-57 Fly tokens.** Setup's org token is used once and never stored; it mints two app-scoped deploy tokens, the
  Worker's `FLY_API_TOKEN` and the laptop's `fly-app-token`. Source: DESIGN §16.13; research fly.md §2.
  **Superseded by D-80:** one deploy token with an explicit expiry for the Worker; no Fly token on the laptop.
- **D-58 Region.** The non-deprecated region nearest to Fly's `nearest` answer (today `fra iad lhr nrt sin sjc`),
  owner-overridable. Source: DESIGN §16.13; research fly.md §1.9.
- **D-59 Fly plan asked at setup.** The Machines API shows no plan, so setup asks and stores `FLY_PLAN`; `free` hides
  performance sizes, caps the volume at `flyFreeVolumeMaxGb` and warns about the 5-minute runtime cap without a card.
  Source: research fly.md §3–§4; machine.md §3.3.
- **D-60 Own machine.** Docker, `--restart unless-stopped`, env file mode 0600, named volume, `LUNAFOLD_IDLE_EXIT=0`;
  the one-liner carries only an enrollment code; secrets travel over SSH stdin or a local prompt. Source: DESIGN
  §16.13; research fly.md §6.
- **D-61 Image runtime.** User `luna` (uid 1000; never root: Claude rejects bypass as root and the adapter clamps it),
  `tini -s -g`, `DISABLE_UPDATES=1`, managed setting `cleanupPeriodDays: 3650`. Source: research fly.md §5.1, §5.4,
  acp.md. **Superseded in part by D-81:** the runner runs as root; Claude and every agent child still run as `luna`.
- **D-62 Releases.** One version for the binary, image, npm package and router bundle; darwin and linux archives with
  `SHA256SUMS` on GitHub Releases, checked by setup. Source: owner decisions in the task brief; architecture.md §4.2.
- **D-63 Defaults.** Every DESIGN §15 value is kept; config.md §9 adds the limits DESIGN did not name. Source: DESIGN
  §15.
- **D-64 Priorities.** MUST covers the demo loop (PLAN "Launch": phone → laptop closes → keeps going → laptop opens →
  back), safety (PLAN "Safety") and every PLAN "Access everywhere" item that needs no third-party app; the tray, the PTY
  wrapper, token rotation and the Android share target are SHOULD, because the CLI and the web page cover their
  functions. Source: PLAN; README.md §6.

## 9. Open questions

None blocks a MUST path; each has a fallback.

1. macOS sleep: how long the daemon may delay sleep after the will-sleep notification was not verified;
   `sleepFlushBudgetMs` must be measured (A3). Fallback: the lease expires (handoff.md §4).
2. Whether Go's monotonic clock advances during macOS sleep was not verified. Fallback: leases are suspended after
   every wake until a renewal confirms them (D-12).
3. Whether `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` continues a turn through the adapter without a prompt is unverified.
   Fallback: Lunafold's prompt; E2E checks that no turn runs twice (agents.md §3.7).
4. A PermissionRequest hook that waits for the phone alongside the terminal's own dialog must be tested before
   "approve from phone" is promised for terminals (agents.md §4).
5. Adapter issues #1019 (a TUI-created session resumed through the adapter lost its history) and #1319 (user settings
   dropped with the bundled binary) are unconfirmed for 0.118.1 with matched versions; E2E tests both.
6. WebDAV methods, chunked bodies and `Expect: 100-continue` through Cloudflare's edge, and which User-Agents BIC blocks
   on workers.dev, are undocumented. Fallback: custom domain; deploy smoke test (webdav.md §11).
7. Free-plan DO CPU (10 ms or 30 s) and how WebSocket messages count against 100,000 requests/day are ambiguous;
   Free caps may need tightening after measurement.
8. `@simplewebauthn/server` 14.2.1 under workerd was checked by reading code only; passkeys inside an iOS Home Screen
   web app have no primary source. Fallback: use the page in Safari.
9. PDF inline preview under `sandbox` must be tested (B2). Fallback: attachment (files-api.md §9.1).
10. Terms: decided in D-355. Lunafold stores no setup token of the owner any more.
11. Fly: whether revoking the org token revokes the derived deploy tokens is undocumented (setup must not advise it);
    a deploy token's rights to set secrets and update machines are not live-tested.
12. Cold start: start time of a ~2 GB image on a fresh host and re-materialization at Fly's disk limit (16 MiB/s on
    shared-cpu-2x) are unmeasured against `machineStartTimeoutMs` and `handoffSyncTimeoutMs`.
13. Image: npm versions of `docx` and `pptxgenjs` were not verified (C1 pins them); the real image size must be
    measured.
14. Third-party WebDAV apps: LOCK and `If-Match` use, Office save-back through File Provider apps, and SAF `rw` mode
    are unverified end to end (research webdav-mobile.md).
15. Claude's transcript format is internal and changes between versions; the tailer and the tokenizer depend on it
    (mitigated by D-22 and version-skew warnings).
16. `permission.resolved` with `by: runner` (the runner cancels a pending request) has no listed emitter in stream.md
    §8.3; the schemas accept any device as its writer.
17. The synthetic root directory entry (`stat` of `""`) has no writer in state.md; the FilesService fake uses
    `deviceId: "router"`, `deviceName: "Lunafold"`, which B1 should confirm.
18. The fakes are partial. The Go `Storage` fake now models the commit order, epoch fencing, never-synced and agent
    layout rules, case folding, `parent_not_dir`, the windowed mass-delete guard and per-writer idempotency (IM-8), but
    not protected paths, the mass-change and recent-other-writer guards, budgets or blob presence. The TS `FilesService`
    fake models never-synced and protected paths, step-up, `parent_not_dir` and lock tombstones, but not budgets.
    Builders test the rest against the real implementations.
19. Go types do not check patterns or ranges, so only Ajv (`contracts/ts`) rejects the `invalid-*` examples; the Go
    conformance test checks names, required and nullable fields, enums, defaults and round trips of the valid examples.
20. Owner decision (SEC-2 item 6): PLAN.md promises "never synced: logins and secrets", but agent transcripts and
    `tool-results/` keep whatever a tool printed (D-29). README.md §7 now states this; the owner decides whether PLAN
    changes its wording and whether agent state gets client-side encryption (claude-state.md implication 8). PLAN's
    "each machine keeps its own, encrypted" and "stored as encrypted secrets" do not hold for an own machine either:
    its `machine.env` keeps the agent credential and the machine token in plain text, mode 0600 (D-60, machine.md §6).
21. Owner action (SEC-13): publish the first version, which takes the npm name `lunafold`, by hand under a 2FA account
    (npm forbids publishing only to reserve a name), then configure trusted publishing (D-108, docs/RELEASING.md).
22. Keychain access control (SEC-4): whether a code-signed binary with a Keychain ACL (or the data-protection keychain)
    can keep other processes of the same user from reading the device token was not verified; until then any process
    of the user can read it (config.md §2).
23. Fly token attenuation (SEC-12): the caveat set that limits a deploy token to one app's machines and secrets was not
    verified against Fly's docs; attenuation stays SHOULD, the expiry is MUST (machine.md §3.1). The owner's answer
    (2026-12-18): for v0.1.0 the owner accepts the Worker's Fly deploy token as the machine's admin token. It can
    manage the whole Lunafold app on Fly and also reaches the Fly organization's WireGuard network and remote builders
    (docs/guide/security.md); narrowing it (attenuation) stays planned (SHOULD).
24. Spend limits: no Cloudflare or Fly API to set a spending cap was verified; setup only points to the dashboards
    (config.md §4). `usage_update.cost` as the source of `apiSpendDailyMaxUsd` is unverified for claude-agent-acp
    0.118.1 (modes.md §11).
25. macOS dark wakes (CR-36): the API that tells a dark wake from a full wake was not verified; modes.md §2 claims
    presence only after a full wake (display on or user activity), and a dark wake may sync without claiming it.
26. Whether uid 1000 inside a Fly Machine can reach `/.fly/api` (machine.md §1.2) must be tested by C1; if it can, the
    agent can call the Machines API with the machine's own identity.
27. Worker hashing on Free (IM-22): whether `node:zlib` `crc32` exists in workerd and whether hashing an 8 MiB WebDAV
    body fits the Free CPU limit are unmeasured; webdav.md §8 gives the fallback (pure-JS CRC-32, lower cap).
28. HTTPS (SEC-23): "Always Use HTTPS" is a zone setting, so setup can turn it on only for a custom domain; whether
    workers.dev answers plain `http:` at all was not verified. Either way the Worker answers `http:` under `/dav` with
    `403` and revokes an app password sent over it (webdav.md §1).
29. CR-38 (partial): after `machine_insufficient_capacity` the router shows a fix; it does not re-create the volume and
    machine in another place, because that needs create rights the Worker's attenuated token should not have (SEC-12)
    and a new `FLY_MACHINE_ID`, which is a Worker var (machine.md §3.5).

## 10. Schemas, types and seams (schema agent, 2026-12-17)

- **D-65 Closed writer schemas.** `contracts/schema/*.json` are JSON Schema 2020-12 with `$id` base
  `https://schema.lunafold.invalid/v1/` (a placeholder, not a real host). They describe what v1 writers send: every
  object is closed with `unevaluatedProperties: false`, so tests catch unknown and misspelled fields; readers still
  ignore unknown fields and types (D-1). Each file's root is an `anyOf` of its documents; examples are
  `contracts/examples/<file>/<Def>[.<label>].json`, and `invalid-…` ones must fail. `if`/`then`/`else` sit inside
  `allOf`, because Ajv 8.20.0 rejected valid examples when they sat next to a root `$ref`. Source: task brief; README.md §2.
- **D-66 Vendored ACP schema.** `contracts/schema/vendor/acp-schema-v1.39.0.json`, byte-identical to the
  `schema-v1.39.0` release asset and to docs/research/acp-schema.json (sha256
  `db91ef5f4f7b2d3ef00be47ecc0ce0ae8212a54e4f7b4b657ae08a86a85b7079`); Lunafold's ACP-shaped fields `$ref` its `$defs`.
  **Deviation:** stream.md named `contracts/schema/acp/schema-v1.39.0.json`.
- **D-67 `upgrade_required` (426).** A plain HTTP request to a WebSocket route gets `426 upgrade_required`.
  **Deviation:** stream.md §1 and files-api.md §3.2 gave `bad_request` both 400 and 426, against D-5.
- **D-68 Shape gaps closed.** `welcome.heads` is a `{namespace: seq}` map like `hello.heads`; `hello.pathMode` is null
  from laptops; `lease.revoke.deadlineMs` is null for `turn_end`; `DeviceRuntimeStatus.warnings: [Warning]` (files-api.md
  §3.2 put device warnings in `device.status`, which had no field); `Lock.token` is null in others' listings (as
  files-api.md §8.6 said); `Settings.machineRegion` is null without a Fly machine; `EventsPage.firstSeq`/`lastSeq` are 0
  when empty; `turn.started`, `permission.requested` and `elicitation.requested` may carry `truncated` (§8.7 cuts any
  event); `CanonicalEventInput` is CanonicalEvent without `seq`, `deviceId`, `epoch`; event-key hashes are over the
  logical line without its newline; `id` appears only in request messages; namespace ids use the Crockford ULID class;
  bootstrap with `recover: true` needs only `laptop` and returns `machine: null` and the first space. Source: writing
  the schemas and examples.
- **D-69 New-session handshake.** `session.create` carries `agentModeId` (accepted by `POST /v1/sessions` but carried
  nowhere); the device applies it with ACP `session/set_mode` after `session/new`. The lease granted with
  `session.create` is keyed by the `requestId` until `session.register {requestId}` re-keys it to the agent's session
  id, keeping `epoch` and `expiresAt`, because the id exists only after `session/new`. Source: stream.md §5, files-api.md
  §10.3.
- **D-70 Lock base follows the holder.** A commit that changes a lock's root with its token in `options.lockTokens`
  moves `baseEtag` to the new etag and ends lock-null, so a WebDAV client that saves twice under one lock does not
  conflict with its own first save (implied base, webdav.md §6). Source: state.md §11.1.
- **D-71 Force is the owner's; admin tokens reach no files.** Commit and lock-release `force` are for web sessions
  only. Admin tokens cannot commit or touch space files (files-api.md §2, auth.md §12, D-52), and only devices reach
  agent namespaces; FilesService answers `forbidden`. **Deviation:** state.md §4.1 allowed owner and admin principals.
- **D-72 TypeScript seams.** The FilesService caller is `FilesPrincipal` (files-api.md §4 `Principal` is the wire
  shape); every FilesService method returns a Promise, `caps()` included; `locks.release` takes `opts.force`;
  MachineProvider setup members are typed in `MachineProviderSetup` (`contracts/ts/src/machine-provider.ts`); the
  control socket's `PUT /v1/mode` returns the router's `ModeResponse`. Source: webdav.md §12, machine.md §2, config.md
  §3.
- **D-73 One name per shape.** files-api.md §16 names the def of every HTTP body; WebSocket messages are `<Type>Msg`
  defs; TypeScript (`contracts/ts/src/index.ts`) and Go (`app/internal/contract`) use the same names, Go with
  initialisms (`ID`, `URL`). The conformance tests check names, enums, error codes and the config.md §9 defaults in
  both languages.
- **D-74 Go seams.** `app/internal/contract/seams.go` is authoritative for argument types. Changes to architecture.md
  §5: `Index` and `Changes` take option structs (the feed pages by `since`, it has no cursor); `Locks` takes a prefix;
  `Syncer` takes `GuardResolvedMsg`/`LockChangedMsg`; `AgentStateSync` gains `OnHead` and `Status` (agent-namespace
  heads and status belong to A2); `FlushResult.Transcript` is a `*TranscriptRef` (`EntryRef` did not exist);
  `KnownKeys` returns `EventKeyInfo` so a new holder can tell changed events from known ones; new §5.10 seams. The
  brief's "StorageClient" and "StateCapture" are `Storage` and `AgentStateSync`. Source: task brief.
- **D-75 Pinned toolchains and modules.** Go module `github.com/hazemdawahi/lunafold/app`, `go 1.27.5`. Third-party
  modules builders need are pinned through `app/internal/tools/tools.go` (build tag `tools`), each checked on
  proxy.golang.org: `github.com/coder/websocket` v1.8.16, `github.com/fsnotify/fsnotify` v1.10.1,
  `github.com/creack/pty` v1.1.24, `fyne.io/systray` v1.12.2, `github.com/zalando/go-keyring` v0.2.9,
  `github.com/go-git/go-git/v5` v5.19.5 (gitignore matching), `go.etcd.io/bbolt` v1.5.1, `golang.org/x/{text v0.45.0,
  term v0.49.0, sys v0.51.0, sync v0.25.0, mod v0.44.0}` (the `github.com/PlakarKorp/go-cdc-chunkers` pin was removed
  with D-76). No ACP SDK: the client is hand-written. `contracts/ts` devDependencies (exact): vitest 5.1.2, typescript
  7.0.2, ajv 8.20.0, ajv-formats 3.0.1. Source: proxy.golang.org, npm registry.

## 11. Contracts review round (2026-12-17)

Inputs: docs/reviews/contracts-correctness.md (CR), contracts-implementability.md (IM) and contracts-security.md
(SEC). Every blocker and major finding was applied, and so was every minor one, except for the parts §11.2 rejects
with a reason. Contract text cites the finding id where it changed.

### 11.1 Decisions

- **D-76 One chunking profile.** A file up to `singleChunkMaxBytes` is one chunk; a larger file is cut into fixed
  `workerChunkBytes` (4 MiB) chunks by every writer, so the same bytes always give the same `contentId` and ETag
  (IM-2). **Deviation:** D-9 and DESIGN §16.2 (FastCDC for laptop files); the `go-cdc-chunkers` pin is removed. Why:
  content ids must not depend on the writer; appends still re-upload only the last chunk. Source: state.md §2.3.
- **D-77 Router-named git authority.** For each worktree the router names the git authority: the device with the
  most recently granted lease of a session in it, else the primary laptop. Others' base-`any` commits under `.git`
  get `409 not_git_authority`; a loser's refs are kept under `refs/lunafold/conflicts/<deviceName>/<UTC>/<refname>`
  (warning `conflict_branch`); objects are committed before refs, and receivers defer refs until their objects are
  present. **Deviation:** D-36 and IM-3's device-side rule. Source: state.md §12 (CR-13).
- **D-78 Protected paths.** Hooks, settings, MCP and editor config and the executable parts of `.git` (state.md §10.4
  lists them) change only from devices, or from a web session with `allowProtected` and a fresh step-up; app passwords
  get `403`. Laptops hold machine-made changes to them until `lunafold review`. Residual risk: `CLAUDE.md` and memory
  files stay writable from the phone and the machine (prompt injection), and after the change feed expires a relist
  cannot tell who deleted a path, so a machine's delete of a protected path, even one already held, is applied without
  review (found 2026-12-18, open). Source: state.md §10.4 (SEC-1, SEC-7).
- **D-79 Admin tokens are short-lived and never stored.** The CLI gets one per command through the
  device-authorization flow (laptop device token, user code approved on the web with step-up), valid
  `adminTokenTtlMs`; bring-back uses the home laptop's device token. Source: auth.md §4 (SEC-5).
- **D-80 Laptop and Fly secrets.** The Keychain holds only the device token (`KeychainAccount` = `device-token`); any
  process of the user can read it (config.md §2). No Fly token is stored on the laptop: `lunafold agent auth set`
  uses a one-hour token, pasted or minted per use. The Worker's `FLY_API_TOKEN` is one deploy token with expiry
  `flyTokenExpiryHours`, attenuation SHOULD. Setup leaves no Cloudflare credential in plaintext (wrangler keyring or
  logout, secrets file deleted). **Deviation:** D-57 and DESIGN §16.12–§16.13 (a second Fly token on the laptop).
  Source: config.md §2, §4, machine.md §3.1, auth.md §11 (SEC-4, SEC-12, SEC-14).
- **D-81 Root runner, agents as `luna`.** On the machine the runner runs as root, not dumpable, with its device token
  in root-only `/data/state`; Claude, the adapter and tools run as `luna`. Why: the agent must not read the device
  token. **Deviation:** D-61. Source: machine.md §1.2 (SEC-8).
- **D-82 Web sessions and step-up.** Sliding idle expiry `webSessionTtlDays` 7, absolute `webSessionMaxAgeDays` 30;
  sensitive actions need a passkey assertion within `stepUpMaxAgeMs`, and `allow_*` answers for a session running on
  a laptop one within `stepUpApproveMaxAgeMs`. **Deviation:** DESIGN §15 "web session 30 days sliding". Source: auth.md §4.4, §5 (SEC-6).
- **D-83 Path rules are data.** The never-synced and protected lists live in `examples/state/PathRules.json` (def
  `state/PathRules`); the TS (`PATH_RULES`, `isNeverSynced`, `isProtected`) and Go (`contract.IsNeverSynced`,
  `contract.IsProtected`) copies are tested against it with the same cases. Source: state.md §10.3–§10.4.
- **D-84 Budgets.** Bucket bytes (`storageBudgetBytes`, `507` for non-laptop adds), daily uploads for app passwords
  and the web, versions per path, `sessionEventsMaxBytes` 256 MiB (was 1 GiB), dead properties per space, locks per
  principal and WebDAV lock blocking (`webdavLockBlockMaxS`); machine time and API spend per day, turn length and
  waiting time end in `paused(budget_exceeded)`. Source: config.md §9, files-api.md §3.3, modes.md §11 (SEC-10,
  SEC-11, SEC-15).
- **D-85 Guards over a window.** The mass-delete threshold sums a writer's deletes per namespace over
  `massDeleteWindowMs`; moves count once and `.git/**` not at all; content changes by web, app-password and machine
  writers have their own guard over `massChangeWindowMs`; WebDAV `Overwrite: T` and recursive DELETE respect recent
  other writers. Source: state.md §9, webdav.md §7 (CR-11, CR-34, CR-35, SEC-27).
- **D-86 Seams for parallel builders.** `deps.go` constructors and dependency structs; `HookHandler`,
  `LeaseRequester`, `PermissionRelay`; runtime controls on `Syncer` and `AgentStateSync`; full `SpawnOptions`; Go
  fakes for every seam, including `fakes.ACPAgent` (an in-process ACP agent) and a multi-device `Storage` fake; TS
  `CreateProvider` and `FakeMachineProvider`; `examples/state/EncVectors.json` with expected outputs. Source:
  architecture.md §5 (IM-4 to IM-9, IM-14, IM-17, IM-18).

### 11.2 Finding dispositions

All CR, IM and SEC findings not listed below were applied as the review proposed; the contract text cites each id
where it changed.

| Finding | Disposition |
|---|---|
| CR-38 | Applied in part: capacity failures show a fix and a status reason. Rejected: automatic re-creation of the volume and machine elsewhere, because it needs create rights the attenuated Worker token should not have (SEC-12) and a new `FLY_MACHINE_ID`, a Worker var (open question 29). |
| IM-2 | Applied with the review's alternative 3 (D-76: fixed chunks for every writer); items 1–2 are then unnecessary. |
| IM-3 | Rejected: devices cannot agree on the git authority among themselves without the router's lease view; replaced by D-77 (CR-13). |
| IM-9 | Applied: `fakes.ACPAgent` (`app/internal/contract/fakes/acp.go`), without transcripts; A2's binary may reuse it. |
| IM-19 | Applied in part: unused enum values are marked reserved, not removed. Rejected: dropping the guard `reject` by the writing device, which `lunafold sync reject` uses (files-api.md §8.8). |
| SEC-2 | Applied, except item 6: whether PLAN changes its "never synced" wording is the owner's decision (open question 20; README.md §7 states the limits). |
| SEC-4 | Applied in part: the Keychain holds only the device token. Not done: restricting the item to the signed binary, which needs a stable code signature (open question 22). |
| SEC-5 | Applied, except item 4 (list and revoke routes for admin tokens): tokens live at most `adminTokenTtlMs` and revoking the laptop revokes them. `adminTokenTtlMs` stays 1 h instead of the suggested 10 min because setup runs are longer. |
| SEC-6 | Applied, except the `createdAt`/creator columns and "revoke what it created" in item 4: the `security_event` warning and the step-up rules cover the threat at lower cost. |
| SEC-10 | Applied, except item 5 (delete unreferenced blobs after 24 h): it would delete blobs that offline devices' pending commits still need (CR-14); the budgets bound the cost. |
| SEC-12 | Applied; token attenuation is SHOULD because its caveat mapping is unverified (open question 23). |
| SEC-13 | Applied, except item 1 (register the npm name), an owner action (open question 21). Item 6 in part: `npm ls -g` reports no origin for global packages (verified on npm 10.9.4), so linked packages are left out and the rest install from the public registry with `--ignore-scripts` as `luna`. |
| SEC-16 | Applied: the CLI shows which device made the passkey, and how to shut it out (`--recover`). It asked "Is this you?" until D-643. Rejected: blocking step-up for unconfirmed passkeys; recovery removes every passkey (D-644). |
| SEC-17 | Applied, except stateless HMAC ceremonies: open ceremonies are capped instead (`webauthnOpenCeremoniesMax`). |

## 12. Integration (2026-12-17)

Inputs: docs/integration/decisions-device.md, decisions-router.md and decisions-machine.md (phase 1: every builder
"contract issue" settled, rule: an implemented and tested choice is kept and written into the contract), the security
reviews (security-device.md, security-router.md, security-supply.md), the phase 2 area reports, e2e.md and image.md
(phase 3) and REPORT.md (phase 4). The decisions files hold one row per item; the ones below change behaviour or a
seam.

- **D-87 Seam additions.** `Syncer.Flush(ctx, ns, first...)` (the cut turn's paths go first, CR-7),
  `PendingPaths`, `DownloadedBytes` (download progress counts against `handoffSyncStallMs`), `Warnings`/`Guards` (A1
  and A2 warnings reach `device.status`); `AgentStateSync.Stopped`, `Warnings`; optional `ToolSetup`;
  `PermissionRelay.Resolve(sessionId, toolCallId, by)`; `AgentAdapter.ContinuationPrompt(ctx, sessionId, c)`;
  `SyncDeps`/`AgentDeps.Overrides`; `PowerDarkWake`. Why: each was a mismatch between two builders' code. Source:
  architecture.md §5, decisions-device.md S7–S18.
- **D-88 Metadata sessions and the upload before a machine grant.** For a `metadata` session the router asks the laptop
  for an upload (`session.upload_request {scope: resume}`) and grants the machine only after the laptop re-registers
  with more than `metadata`; an error answer or the laptop offline → `paused(state_unavailable)`, which an owner retry
  asks again. A registration never lowers `stateSync`, and a releasing holder re-registers after its resume-set flush.
  Why: the machine's grant fenced the laptop's upload; E2E then showed the machine's own `metadata` registration undoing
  the laptop's `full`. Source: modes.md §3.2–§4, handoff.md §2.1 R5 (decisions-device S5, e2e bugs 2–3).
- **D-89 Unwrapped terminals.** A live terminal `claude` the wrapper did not start registers as `attached {kind: tui,
  wrapped: false, pid}` before a release; the router derives `paused(open_in_stale_terminal)` instead of granting the
  laptop again (CR-5 loop); it clears when the attachment ends, a `tui` lease exists or the laptop is no longer
  desired, not by owner retry. Prompts go only to `acp` leases or a wrapper with `prompt_injection`. Source: modes.md
  §3.2, §4, §7, agents.md §3.1 (decisions-device S6, S20).
- **D-90 Retry and space too large.** An owner retry clears `error` and `paused` with `machine_start_failed`,
  `input_timeout`, `agent_auth_failed`, `space_too_large` or `state_unavailable`; anything else is `409
  invalid_state`. A machine that cannot hold a space sends `session.error {insufficient_storage, limitName:
  machineSpaceMaxPercent}` and releases; the router pauses the session `space_too_large` until a retry or a mode
  change. Deviation: B2's "retry any paused reason". Source: modes.md §3.3, files-api.md §10.7.
- **D-91 Path rules everywhere, folded.** The never-synced and protected lists compare folded in a case-insensitive
  space and on a case-folding local filesystem; the protected check covers every entry a recursive delete, move or copy
  removes or creates and, for non-device principals, the parents `autoParents` creates; agent namespaces refuse
  never-synced names with no override. `.claude/agent-memory/**` is the only exception under `.claude/**` (the old
  `.claude/**/memory/**` un-protected skills and commands named `memory`). Source: state.md §4.2, §5.3, §10.3–§10.4,
  webdav.md §1 (sec-router F1–F3, sec-device F3, B3-3, B3-10, A2-31). **Extended by D-112** (the disk's own fold).
- **D-92 History cap bounds storage.** Versions beyond the newest `historyMaxVersionsPerPath` of a path are not
  listed, readable or restorable and do not keep blobs alive. Deviation: B1's listing-only cap (MUST M8). Source:
  config.md §9, files-api.md §3.3.
- **D-93 Recovery revokes what an attacker may hold.** Recovery deletes outstanding enrollment and setup codes and open
  ceremonies, re-tokens the existing machine device, and its admin token alone may delete passkeys (the last one with
  `force=1`). Viewer sockets close with 4401 when their web session expires. Source: auth.md §4.2, §6, §11
  (sec-router F5–F6, sec-supply S-1).
- **D-94 The pinned image is enforced.** The router compares `LUNAFOLD_MACHINE_IMAGE` with the machine's image by digest
  at each runner `hello` (`machine_image_mismatch`); setup reads the live machine before any secrets change, puts the
  pinned image back on a swapped machine, and sets secrets and image in one update; own machines get `install.sh
  --image` on every release. providers/ is the only Fly client and `deploy/install.sh` the only installer. Source:
  machine.md §1.1, §3.3, §6, config.md §4 (sec-supply S-2, S-3, decisions-machine 28, 39).
- **D-95 Machine confinement.** `/work` and `/Users` are root's 0755; the root runner opens space roots and agent
  directories without following symlinks the agent could plant (ConfinedDir), locks `/.fly`, resets the `/data`
  layout at every start and runs npm and tool setup with fixed config files and a minimal environment; what A1 and A2
  create belongs to `luna` through `SyncDeps`/`AgentDeps.Owner`, set on each new entry's own descriptor (found by the
  image tests: the second machine could not continue a session in root-owned files). Source: machine.md §1.2, §1.5,
  agents.md §5 (sec-device F1, F2, F6, image.md Found 1).
- **D-96 Prompt identity across holders.** The `EventSink` fills `promptId` from delivered prompts whose transcript
  copy it has not sent yet, oldest first, after the turn too; an `acp.update` equal to the stored one but for a null
  `promptId` is a duplicate; viewers show each prompt once. A device uploads a session file only when it changed since
  its last sync. Why: E2E showed prompts twice and a needless conflict branch after a handoff back. Source: stream.md
  §8.3, §8.5, state.md §13.4 (e2e bugs 4–7).
- **D-97 Build and release.** The `lunafold_wire` stub is gone, so every build is wired; versions reach the binary
  (`-X main.version`), the image (build arg and check) and the router bundle (`--define LUNAFOLD_ROUTER_VERSION`);
  release.yml is the only writer of `release-digests.json`; `lunafold setup [args]` runs the wizard of the binary's own
  version. Source: architecture.md §4.2, machine.md §1.1 (decisions-machine 25, 37, 50, 71, 112).
- **D-98 Test hooks.** `LUNAFOLD_TEST_HOOKS=1` (file secret store, extra CA, simulated power and network) and
  `LUNAFOLD_PROVIDER=local` let the E2E harness run the real binaries against `wrangler dev` without the owner's
  Keychain, IOKit, Docker or Fly; setup never sets them. Source: config.md §3, machine.md §5 (harness.md N1–N7).

## 13. Chaos tests (2026-12-17)

Inputs: the "Contract changes" of docs/chaos/chaos-power.md, chaos-network.md, chaos-files.md and chaos-sessions.md
and their checks (docs/chaos/REPORT.md). Where a contract was silent about a fault, the fix chose the behaviour that
loses nothing and keeps one runner per session; the decisions below record those choices.

- **D-99 Stalled device HTTP requests.** Device requests to the router get a no-progress limit, not an overall
  timeout: an overall timeout would cut large transfers (`maxFileBytes`), while an unbounded request let one half-open
  keep-alive connection stop a laptop's agent-state loop (its index read held the loop's lock, so no transcript event
  or registration went out and the next prompt was never delivered). The limit is `offlineAfterMs`, the silence after
  which a device already treats its socket as dead (stream.md §3). The connection is closed with the request: HTTP/1.1
  does that for a cancelled request, but HTTP/2, which devices negotiate with the router's edge, keeps it, and every
  retry would go back onto the dead connection. Source: files-api.md §1 (chaos-network B1, check B2).
- **D-100 `welcome.heads` are head hints.** Each entry is handled like a `sync.head`, also by a syncer that starts
  after the welcome (the runner starts its syncer then). Why: a device away while commits landed (asleep, offline,
  stopped, crashed mid-download) got no `sync.head` for them and stayed behind until someone committed again.
  Source: stream.md §5, state.md §6 (chaos-power bug 3, chaos-files bug 2).
- **D-101 What a crash must not lose.** A device persists the leases it holds and the viewer prompts it delivered
  whose transcript copy it has not sent, in its state directory, and a scan removes sync temp files an earlier process
  left. Why: after SIGKILL and a restart on the same HOME the device was not the last holder of its own lease (the cut
  turn's tail went to a conflict branch), the phone showed the cut turn's prompt twice, and a partial download stayed
  in the space for good. Source: handoff.md §2.2 A3, stream.md §8.3 `acp.update`, state.md §5.4 (chaos-power bugs 2,
  4, 6). A prompt delivered by a device that dies before sending its copy, when another device sends it, still has
  no `promptId` (docs/chaos/REPORT.md, open gaps).
- **D-102 A late device commits nothing as the holder.** Space files carry no epoch, so the device fences itself
  before it commits: every overdue lease is fenced before a space commit, a path under the cwd of a loss not yet
  handled waits for its conflict copies, and a release flush first confirms a lease whose last `ok` renew is older
  than `leaseRenewIntervalMs` or which is suspended. A loss reported twice copies each edit once. Why: a laptop woken
  from SIGSTOP committed its late edits before its overdue fence ran, and a machine frozen past `revokeDeadlineMs`
  flushed its late edits as the holder's when it read the revoke, both over the new holder's versions; a self-fence
  followed by `lease.lost` made conflict copies of conflict copies. Source: modes.md §5.5, handoff.md §2.1 R4,
  state.md §8.2, architecture.md §5.6 `CheckDeadlines` (chaos-power bug 5, chaos-sessions B1, B6).
- **D-103 A replaced instance stops at once.** A process closed with `4409` treats every lease it holds as lost
  without waiting for a welcome, and its `reconnectMaxMs` wait is not cut short by any wake or reconnect request. Why:
  the newer instance's `hello` has already ended those leases; the old process kept driving its sessions and
  committing space edits until its next welcome, and a stale wake token made it reconnect 31 ms after the close and
  take the session back. Source: modes.md §2 Instances, stream.md §4.3 (chaos-sessions B2, B3, check C1).
- **D-104 A runner seen again is ready.** A machine in `starting`, `stopped` or `failed` whose runner is seen within
  `offlineAfterMs` on its open welcomed socket goes `ready` as after a `hello`. Why: a frozen runner (stalled process,
  paused VM) taken for lost sends no new `hello` when it thaws on the socket it never lost, and sessions needing the
  machine hung in `handoff`. Source: modes.md §8 (chaos-sessions B4).
- **D-105 Agent-state sync follows the lease state.** While a lease is suspended, A2 neither uploads nor branches the
  session (optional `LeaseOracle.Suspended`); after a grant it waits until A2–A3 prepared the session for that epoch;
  a conflict branch carries the name from the latest welcome, also while disconnected. Why: the holder's own
  unuploaded tail became a conflict branch during a reconnect; a new holder driving its stale local copy retracted the
  previous holder's last turns and re-sent them without `promptId`; a branch made between connections was named
  `device-…`. Source: modes.md §5.5, handoff.md §2.2, state.md §13.4 (chaos-sessions B5, B7, B8).
- **D-106 The auto return does not need a runner.** In `auto` an idle session the machine holds is revoked `now`
  (`return_to_laptop`) once its home laptop is present, as handoff.md §5 already said. Why: the router evaluated the
  return only for sessions that needed a runner, so a session whose continuation ended on the machine stayed in the
  cloud after the laptop woke. Source: modes.md §4 (chaos-power bug 1). **Superseded by D-450:** no return is automatic.

## 14. First CI run and the phone page (2026-12-17)

Inputs: the first GitHub CI run's failures and the phone page's move display (docs/integration/REPORT.md "First
GitHub CI run"). The CI fixes needed no contract change; the page's fix records how viewers read a move.

- **D-107 A move reads as one move on the page.** Viewers show the `handoff` event as the move's one marker; the cut
  turn's `turn.ended {stopReason: handoff}` shows once after the turn's last record (before the next `handoff` or
  `turn.started`) and the agent's interrupt marker of the cut is not shown; a continuation prompt shows as Lunafold's
  note that opens to its text. Why: the page showed the cut as "Interrupted [Request interrupted by user]", two
  markers for one move (the first above the cut turn's late records) and the continuation prompt as the owner's
  message. The events already tell (`stopReason: handoff`, `source: continuation`, and handoff.md §2.1 puts the cut
  turn's records before the grant), so no new field. Source: stream.md §8.5, agents.md §3.3 (page-polish).

## 15. Release path (2026-12-17)

- **D-108 The first npm version is published by hand.** The GitHub Release also carries `lunafold-<version>.tgz`, the
  npm package the release job packed; release.yml's `publish` job runs only when the repository variable
  `NPM_TRUSTED_PUBLISHING` is `true`, otherwise the run's summary says how to publish that file by hand. Why: npm sets
  up a trusted publisher only for a package that exists, so the owner publishes the first version with 2FA (without
  provenance) and sets the variable once the publisher is configured. Source: architecture.md §4.2, docs/RELEASING.md.

## 16. Machine image without Anthropic software (2026-12-17)

Inputs: the owner's decision that the published machine image carries no Anthropic-licensed software.

- **D-110 The machine installs Claude Code and the ACP adapter from npm.** The image carries neither Claude Code nor
  the ACP adapter, whose tree holds the Claude Agent SDK (both "SEE LICENSE IN README.md", "© Anthropic PBC. All
  rights reserved"), only their committed lockfiles. The runner installs both onto the volume from its first start on,
  with the image build's former `npm ci` flags and the lockfiles' integrity hashes, atomically under a lock, and
  retries while npm is unreachable; the laptop's Claude Code version is installed beside the pinned one as before
  (machine.md §1.1, §1.7), and `/usr/local/bin/claude` links to the pinned one once installed, as the image's did. So
  that setup's first start pays the install, setup starts a Fly machine once for each image it deploys, after its
  secrets (machine.md §3.3; it had never started it); an own machine starts at install. **Deviation:** DESIGN §10 (the
  image holds both, pinned) and machine.md §1.1 before this decision. Why: the owner decided that the published image
  (ghcr.io, Apache-2.0) carries no Anthropic-licensed software; npm stays the source of the pinned packages, checked
  as strictly as in the image build. Cost: a machine's first start downloads about 170 MB from npm (15–52 s on a
  linux/arm64 test host), and as much again for the laptop's Claude Code version when it is not the pinned one, and
  keeps about 600 MB on the volume (900 MB with the laptop's version); setup's first start of a Fly machine bills
  about 11 minutes of it (idle exit); a machine that has not yet reached npm fails sessions with `install_failed`
  until it does. The image shrinks from 1.94 GB to 1.51 GB (0.66 to 0.48 GB compressed, linux/arm64). Source: owner
  decision; machine.md §1.1, §1.7, §3.3; agents.md §2.1.

## 17. The ACP adapter on the laptop (2026-12-18)

Inputs: the owner's test runbook, which found that nothing installed the adapter on the Mac.

- **D-111 Setup installs the ACP adapter on the laptop from the machine's lockfile.** Every setup run installs it,
  before the router step, into `~/.lunafold/agents/claude-agent-acp/<claudeAgentAcpVersion>/`, where the daemon starts
  it, from `machine/acp/` (shipped in the npm package as `assets/acp/`; dev mode reads the checkout's) with the
  runner's `npm ci` flags, into a temporary folder that is checked, marked last with the lockfile's SHA-256 and renamed
  into place. A tree whose marker matches is kept; another is replaced once the new one is complete, so a failed
  install keeps the old one. Without the lockfile, npm or the registry, setup warns and goes on; doctor's fix is to run
  setup again. Uninstall removes `~/.lunafold/agents/` (`--purge` all of `~/.lunafold`); older versions stay until
  then. `--omit=optional` leaves out the Agent SDK's own `claude`: the daemon always passes the owner's Claude Code in
  `CLAUDE_CODE_EXECUTABLE`, which the adapter runs. **Deviation:** agents.md §2.1 before this decision (`lunafold`
  would run `npm install` of the package spec); no code installed it, so sessions started from the phone and those
  back from the machine failed on the Mac ("Claude failed to start."), and doctor's fix ("Run lunafold setup") did not
  help. Why: one lockfile gives both sides the same tree, checked against its integrity hashes with no install
  scripts; setup itself runs from npm (`npx`), so npm and the registry work when it runs, and re-running it is safe.
  Cost: a download of about 12 MB (3 s on the owner's network) and 80 MB on disk. Source: agents.md §2.1; machine.md
  §1.7; config.md §1, §7. **Superseded in part by D-116:** older versions go once no daemon may run them.

## 18. Path rules on the disk's fold (2026-12-18)

Inputs: a probe on macOS 27.0.1 (APFS, case-insensitive Data volume) that created each spelling and opened the others.

- **D-112 Devices match the path rules on the disk's fold too.** On a filesystem that folds case, a device matches the
  never-synced, protected and settings-secret rules on fold(path) (state.md §5.3) and on the disk's own key, and a path
  matches when either does. The APFS key is the NFD of the Unicode full case folding of the path's NFD. Measured:
  APFS opens `ſ` as `s`, `ﬁ` `ﬀ` `ﬂ` `ﬃ` `ﬄ` `ﬅ` `ﬆ` as their letters, `ß` and `ẞ` as `ss`, `ς` as `σ`, the Kelvin
  sign as `k`, NFD spellings as NFC ones, and Cherokee and Unicode 16 letters by case; it keeps `İ` (it opens `i` with a
  combining dot above), `ı`, `ĳ`, `œ`, fullwidth letters and all 405 default-ignorable code points it accepts apart from
  the name without them. The key agrees with the disk on all 4,288 code points that have case or decomposition data.
  Why: Go `strings.ToLower` keeps `ſ` and `ﬁ`, so a machine's `.mcp.jſon`, `.vſcode/tasks.json` or `.huſky/pre-commit`
  reached a Mac's `.mcp.json`, `.vscode/tasks.json` and `.husky/pre-commit` without review, and its `credentialſ.json`
  turned the Mac's `credentials.json` into a conflict copy the next flush uploaded (`.git/conﬁg` was already held:
  `.git/**`). The router keeps fold(path). **Extended by D-114** (other folding disks, the ignore files, writers that
  are not devices). Source: state.md §5.3, §10.3–§10.4; sec-device F3; DESIGN-crossos §2.8 (S4).
- **D-113 A remote change never moves a local entry out of its rules.** A device on macOS asks the volume whether it
  folds case (`pathconf` `_PC_CASE_SENSITIVE`); elsewhere it looks up a temp file made in the root with its ASCII
  letters' case swapped, and only when the root takes no file swaps the case of the ASCII letters of the root's name
  (Go's case of `ı` and `İ` is not APFS's, so a folder named `Yazılım` read as case-sensitive; D-125). A machine's
  directory that would replace a laptop's file or symlink at a protected path waits for review (state.md §10.4). A
  device makes no conflict copy of a local entry its disk holds under a name the space tells apart (`name_collision`),
  or of one that stays local (`kept_local`): the change is not materialized, with `unsafe_path {path, rule}`; names the
  disk refuses get `disk_refused` instead of waiting forever (state.md §8.1). Why: with D-112 alone, a machine's mkdir
  at `.claude/settings.local.json` or `.mcp.jſon`, or its file at `.DOCKER`, `private-noteſ.txt` or `noteſ.txt`, made
  the Mac rename its own file or folder, which then uploaded an API key, registry auth or ignored notes under the copy's
  name, or committed the delete of `.mcp.json` or `notes.txt`. Until DESIGN-crossos §2.8 adds `not_materialized` (W4),
  these use `unsafe_path`. **Extended by D-114** (review reject and accept, writers that are not devices) **and D-125**
  (reject, volumes mounted in the space, fold detection off macOS, scans). Source: state.md §5.3, §8.1, §10.4;
  DESIGN-crossos §2.8 (S4).
- **D-114 Every local rule sees the name the disk opens, whoever wrote the change.** A device reads the volume's type
  (`statfs`, macOS): a folding APFS volume keeps the APFS key (D-112); any other disk that folds names (HFS+, exFAT,
  FAT, or a folding disk off macOS) gets the wide key, which also drops the code points HFS+ ignores, maps
  U+F001–U+F029 to the ASCII characters exFAT and FAT store for them, ends a segment at U+F000 or U+F02A, and maps `ı`
  to `i` (state.md §5.3). On a folding disk the ignore files match on the disk's key too, and only a pattern as spelled
  re-includes (state.md §10.1). A laptop holds a change from a web session, app password or the router to a path only
  its disk's key protects; reject commits only what the laptop's scans would upload, otherwise the version the laptop
  last applied (D-125); accept is refused with `name_collision` where the disk holds the path under another name
  (state.md §10.4). The key is computed only for a path with a code point whose key holds ASCII other than a base before
  combining marks (`ß`, `ẞ`, `ſ`, `ﬀ`–`ﬆ`, `ŉ`, `ẚ`, the Kelvin sign, U+037E, U+1FEF; for the wide key also
  U+F000–U+F02A, `ı` and the HFS+ ignorables; checked over all code points). A rescan of 10,000 unchanged files with
  Cyrillic names costs what it did before D-112; an ignore file adds 6–21% for names with capitals (the keyed pass,
  D-125), and `ß` in every name 70% (the key). Measured on macOS 27 disk images: HFS+ ignores exactly U+200C–U+200F,
  U+202A–U+202E, U+206A–U+206F and U+FEFF (not U+200B, U+00AD, U+2060) and keeps `ſ`, `ß`, `ﬁ` and `ı` apart; exFAT
  stores U+F001–U+F01F as 0x01–0x1F and U+F020–U+F029 as `"*:<>?\|`, space and `.`, and opens U+F029 `mcp` U+F029
  `json`, and `.mcp.json` followed by U+F000 or U+F02A and any text, as `.mcp.json`; FAT32 stores the same mapping
  without joining lookups, so a create added a second `.mcp.json` to the folder. Why: with D-112 and D-113 those disks
  were matched with the APFS key; a machine's `Secrets/` or `ſecrets/` beside an ignored `secrets/` made the Mac upload
  the ignored files under the alias; the router's fold(path) let a web session without step-up or an app password put
  `.mcp.jſon` onto a Mac's `.mcp.json`; and reject committed whatever the path opened, past the upload rules
  (`.claude/ſettings.local.json` committed the laptop's API key). The `kept_local` and `disk_refused` rules stay on
  every OS: a Linux machine's conflict copy of a never-synced or ignored entry would upload it. Residual risk: FAT32's
  second entry under one name; 8.3 short names (macOS 27 resolves none); `ı` → `i` is unmeasured and only widens the
  rules; rule files (`isRuleFile`) still match as spelled. **Amended by D-125** (reject, own rule copies, costs).
  Source: state.md §5.3, §10.1, §10.4; DESIGN-crossos §2.8 (S4).
- **D-125 Reject puts back what the laptop had; the fold covers every name and volume of the space.** Reject commits
  the laptop's version where its scans would upload it; otherwise it restores the remote version the laptop last
  applied (`restore` of that seq, files-api.md §8.4), and deletes the held version only when the laptop had no version
  of the path or deleted its copy. A held entry of another kind than the one put back (a machine's folder over the
  laptop's file) is deleted first, recursively and in a commit of its own, once the history shows the version to
  restore; the commits get no conflict copies or retries, and a reject the router refuses keeps the review, held as a
  delete with the version still to restore when the restore failed after the delete (state.md §10.4); a newer held
  change keeps that version, and the next reject deletes the change, then restores. A held change older than a version
  applied or skipped at its path since (a stepped-up web edit or delete) is dropped: reject could never commit over it,
  and accept would write it over the newer version. A laptop's own copy of a rule file governs its uploads under every
  name the disk opens the folder by: a scan that reaches `ios/` as `ioſ/`, or as `IOS/` in a case-sensitive space,
  reads the laptop's own `ios/.gitignore` (state.md §10.1). A remote file or folder under a folder the disk holds under
  a name the space keeps apart (`ioſ/.gitignore`, or `IOS/.gitignore` in a case-sensitive space, where the disk has
  `ios/`) is not materialized (`unsafe_path`, rule `name_collision`, as D-113 for the path itself): written there, a
  machine's rule file would be the laptop's own `ios/.gitignore`, read and uploaded by its scans unreviewed (state.md
  §8.1). Nor is a remote folder the disk holds under such a name (`ioſ/` where the disk has `ios/`) recorded: its
  delete would remove `ios/`. A rule file counts only under its exact name: a scan reads `.gitignore` only where the
  folder holds that name, not a machine's `.GITIGNORE` the disk opens for it (state.md §10.1). A scan of a
  case-insensitive space on a case-sensitive disk renames no case variant that stays local
  into a conflict copy (state.md §5.3). A volume that folds names mounted at a folder of the space widens the fold of
  the whole space to the widest of the root's disk and those volumes (macOS: `getfsstat`, then the volume's `pathconf`
  and type, `pathconf` once per mount and off the engine goroutine: a mount that has not answered within 50 ms counts
  as folding until it does, and one in a folder the rules of both directions ignore is not asked; Linux: `vfat`,
  `msdos`, `exfat`, `hfsplus`, `cifs` and `smb3` mounts in `/proc/self/mountinfo`), checked every round.
  Off macOS a device detects the fold with a temp file
  (`.lunafold-tmp-…`) made in the root and looked up with its ASCII letters' case swapped (ext4 and f2fs fold per
  folder, and a root that is a mount point is not on its parent's volume: measured on a case-sensitive APFS image
  mounted in a folding folder, the root's name in its parent said "folds", the temp file did not). The keyed ignore
  pass runs only for a path that is not its own key, or that a pattern line which is not its own key (or any line of a
  rule file in a folder that is not) matches: the other lines are the same pattern either way. Why: an independent
  review of D-112–D-114 found that reject left a machine's folder over `.husky/pre-commit` (against the TypeScript
  router it made a conflict copy, which accepted the folder), and deleted the shared `.claude/settings.json` of every
  device where the laptop's copy stays local for an API key; that a scan through `ioſ/Runner` read the machine's
  edited `ios/.gitignore`, so a file the laptop's own copy ignores was uploaded; that the scan renamed an ignored case
  variant into an uploaded conflict copy; that an HFS+ or exFAT volume at `sub/` let a machine's `sub/.mcp.j‌son`
  (ZWNJ) or `sub/`U+F029`mcp`U+F029`json` reach `sub/.mcp.json` unreviewed (reproduced with an HFS+ image); and that
  a full rescan of 20,000 unchanged lowercase files under GitHub's Node and macOS `.gitignore` (the macOS part has
  capitals) cost 20% more than under the same file lowercased; a re-review then found that a machine's `ioſ/.gitignore`
  (`IOS/.gitignore` in a case-sensitive space) landed as the laptop's `ios/.gitignore` and uploaded a file the laptop
  ignores, that a restore failing after the delete left the path with no review, and that a held version older than a
  web edit kept the review forever (reject refused) or replaced the newer version (accept); an adversarial check of
  that repair found that a machine's `newdir/.GITIGNORE` re-included, for incremental scans, a file the laptop's
  `.gitignore` ignores (on main too), that a newer delete left the held change, that a newer held change lost the
  version to restore (the next reject deleted the shared `.claude/settings.json`), and that a machine's `ioſ/` was
  recorded as the laptop's `ios/`, so its delete removed it; a second re-review found that each mount's first
  `pathconf` ran on the engine goroutine. It also found that a folder renamed while a machine's edit of its rule file
  was held let that edit govern uploads. The fix for that was withdrawn. It matched a rule file's own copy by base name
  and content, so unrelated rule files matched: an owner's `web/.gitignore` with the held version's content was read
  as the own copy and let a file it ignores upload, and reject rewrote or deleted it. Cost (this Mac, GOMAXPROCS=4,
  medians of 3 interleaved runs): that rescan 265 → 233 ms (221 ms with the file lowercased); names with capitals keep
  the keyed pass (266 ms, +21%); a second laptop joining with 2,000 differing files in one folder spends 0.80 s of CPU
  naming its conflict
  copies instead of 1.31 s (each folder is read up to the name, still quadratic in one folder); on a disk that folds
  names every remote file or folder applied walks its parent folders, so a second laptop joining a space of 2,000
  files takes 8.9 s instead of 8.4 s with them in one folder and 9.2 s instead of 8.6 s with each in a folder of its
  own (test harness, medians of 3 runs). Not changed: the ignore
  files keep matching on the disk's key (D-114), as git does on macOS (`core.ignorecase`), and the alias rules need it;
  after an upgrade, synced paths that only the key excludes (`Build/` under `build/`) stop syncing from the Mac and stay
  in the space, as after a rule edit, without a warning. Residual risk: a mount the root's real path does not prefix
  (another spelling of the path), Linux FUSE mounts and folders casefolded below the root are not seen; a mount below
  the root that gives no `pathconf` answer, or none within 50 ms, counts as folding (a false positive for NFS or FUSE).
  A laptop's own copy of a rule file stays under the rule file's path. When the owner renames a folder (`ios` to
  `ios2`, or to `iOS`) while a machine's edit of its rule file is held, the rule file under the new name holds the
  machine's version and governs that folder's uploads: a file only the own copy ignores is uploaded. A rename or a
  delete of the folder usually commits as one recursive delete of it. That keeps the own copy and the review under the
  old path. A commit of the rule file's own delete would end them. After a rename to another name or a delete, a rule
  file the owner writes at the old path is read as the old own copy until it is committed, so a file it ignores that
  the same round uploads reaches the space. An edit of the rule file while the review waits does the same. After such
  a rename or delete, reject writes the own copy at the old path and makes the folder again. Source: state.md §5.3,
  §10.1, §10.4; files-api.md §8.4. **Amended by D-590:** what the owner writes into a rule file whose change waits, or
  at the old path, counts at once.

## 19. The return into a wrapped terminal (2026-12-18)

Inputs: the pre-release fix list: the automatic return into a `lunafold claude` terminal (3e65ed8) and a terminal
closed while the Mac was offline.

- **D-115 A terminal the session comes back to is told so; a return to a closed terminal is no error.** While a
  `tui` grant brings a session back into its wrapped terminal, the wrapper's `stop` has the reason `return` and the
  terminal shows `Lunafold: this session continued on <device>; continuing here with its work.`; the hooks of the
  stale `claude` it restarts block prompts and deny tools with that text and keep the return's lease. The stale text
  stays for terminals nothing restarts, also after a return that fails after its `stop` (`stop {reason: stale}`). A
  `tui` grant that finds no wrapper within 5 s is no longer `agent_start_failed`: the laptop registers the session
  without the terminal and releases with the granted continuation, so the next grant is `acp` and the daemon runs
  it. **Deviation:** agents.md §4.4, handoff.md §2.2 A5 and modes.md §3.2 before this decision (`stop {reason:
  stale}` on every return; `agent_start_failed` for a `tui` grant without a wrapper,
  docs/integration/decisions-device.md A3 #20). Why: every automatic return showed, for about a second, advice to
  exit and resume that was wrong, since the wrapper restarts `claude` by itself; and a terminal closed while the Mac
  was awake but offline put the session in error until a retry, because the router grants the return at the hello,
  before the laptop's registration says the terminal closed, and only the laptop knows. Cost: one more stop reason
  and guard text (a wrapper older than this decision shows the elsewhere text for `return` until it restarts); a
  return to a closed terminal holds the lease up to 5 s before handing it on. Source: agents.md §4.4; handoff.md
  §2.2 A5, §10; modes.md §3.2; config.md §3. **Amended by D-121 and D-123:** the return owns only its epoch's lease;
  a return names no device when no other device ran the session.

## 20. Old ACP adapter versions on the laptop (2026-12-18)

Inputs: the review of setup's adapter install (D-111).

- **D-116 Setup removes the ACP adapter versions no daemon may run.** setup-state.json records the adapter version
  setup last started the daemon with and those of the binaries it installed since (launchd may have started one), with
  the SHA-256 of the last of those binaries. Each setup run removes the leftovers (`.<name>.partial`) under
  `~/.lunafold/agents/claude-agent-acp/`, then the version folders the record does not name, each renamed to
  `.<version>.partial` first. Nothing goes before setup has started the daemon with a record, and a run that finds
  another binary than the record's (from a setup that keeps none, which may have restarted the daemon with it) drops
  the record until setup restarts the daemon. **Deviation:** D-111 ("older versions stay until then"). Why: every
  release that moves `claudeAgentAcpVersion` left about 80 MB behind for good; a daemon starts its own version, node
  loads the adapter's modules lazily and adapters run in their own process groups, so a tree goes only at a run after
  the one that restarted the daemon with another. Cost: an old version stays until that run; a daemon started by hand
  from another binary is not known to setup. Source: agents.md §2.1.

## 21. Stuck adapter writes and the machine's setup script (2026-12-18)

Inputs: fix batch 3 (a write to an adapter that stopped reading; the owner's tools gone after a machine restart).

- **D-117 A write the ACP adapter does not take ends it.** Every write to the adapter's stdin (requests,
  `session/cancel`, answers to its requests) goes out in pieces of at most 64 KiB, each of which must go through
  within `agentExitWaitMs`; otherwise the adapter counts as crashed: its calls fail with `agent_crashed`, cancel and
  stop wait for it no longer, and its process group gets SIGTERM, then SIGKILL after 2 s (the end of R3).
  **Deviation:** agents.md §2.3 before this decision (no bound: a write to an adapter that stopped reading with its
  pipe full blocked for good, and with it the stop and handoff paths, the self-fence's announcement that A1's commits
  wait for, and shutdown). Why: nothing may wait forever on an agent; `agentExitWaitMs` is already how long a stop
  waits for one. Cost: an adapter that stalls with a full pipe for 5 s is restarted (CR-24, `agent_restarted`)
  rather than waited for; a goroutine per write. Source: agents.md §2.3; config.md §9.
- **D-118 machine-setup.sh runs at every start.** The runner runs the owner's script once at every start and keeps no
  success marker on the volume. **Deviation:** agents.md §5 before this decision (once per content, marker
  `/data/state/machine-setup.<sha256>.done`): the marker outlived what the script installed, which lies on the root
  filesystem (`luna` can keep only `/data/npm-global` on the volume) that a Fly machine resets at every start and an
  own machine at every image update, so after the first restart the owner's tools were gone for good. Why: a run per
  start puts the owner's setup back after every start on every provider; a marker tied to the root filesystem would
  not cover own machines' restarts or things the script starts. Cost: the script must be safe to run again; it costs
  machine time at every start (at most 15 min, in the background), and a session right after a start may run before
  it finished. Source: agents.md §5; machine.md §1.2; config.md §1; docs/guide/what-syncs.md.

## 22. The adapter's repair and the return's follow-ups (2026-12-18)

Inputs: the follow-ups of setup's adapter install (D-111, D-116) and of the return into a wrapped terminal (D-115),
with their reviews.

- **D-119 Doctor's fix for the ACP adapter is `lunafold setup --adapter`.** It runs setup's adapter step alone
  (`init --adapter`), under setup's lock, with no question and no other step, and exits 1 while the adapter is not
  installed; a daemon of the same version needs no restart, since it looks for the adapter at each session start.
  Setup fsyncs every file and folder of the new tree before the renames. **Deviation:** agents.md §2.1 before this
  decision (doctor's fix re-ran the whole setup; only the parent folder was fsynced, after the renames). Why: the whole
  wizard walks every step and may ask questions to repair one folder; and npm's files were not on disk when the rename
  made the tree current, so a crash could leave a tree of empty files in place. Cost: one more setup option; 1 to 7 s
  of fsyncs per install. Source: agents.md §2.1; docs/guide/setup.md.
- **D-120 A terminal lease confirmed after a loss goes back when no terminal has the session.** When the welcome or a
  renew confirms a suspended `tui` lease (after a network loss or a wake) and no wrapper has the session open and no
  terminal turn is known (an idle plain `claude` included, as in modes.md §5.7), the laptop gives the lease back as at
  a close while held: once the socket is ready it registers the session without the terminal, then releases with
  `continuation {needed: false}`. **Deviation:** modes.md §5.5 before this decision (a resumed lease only updated the
  status). Why: a terminal closed while its lease was suspended kept the lease, so the router never sent phone
  prompts to the daemon. Cost: a turn typed into a plain `claude` while offline is not known, so its lease goes back
  as idle; its next tool call asks for a lease again. Source: modes.md §5.5, §5.7.
- **D-121 The return owns its lease per epoch.** Hooks neither release nor keep the lease of the epoch a `tui` grant
  brings back, whichever `claude` runs them; a lease of another epoch is the hooks' as usual. **Deviation:** D-115
  ("keep the return's lease", per session). Why: a hook of the `claude` the return had just stopped released the
  return's lease, and a hook that got a fresh epoch after a failed return kept it. Cost: none. Source: agents.md §4.4.
- **D-122 A wrapper that registers again while stopped names its session and the stop.** `WrapperHello.stopped`
  carries the reason of the `stop` that ended its `claude`; the daemon asks no lease for it. After `return` (a daemon
  restart cut a return short) a `tui` grant restarts the terminal; when none has come and none runs 5 s after the
  router connection is ready (35 s after the registration while offline), the daemon sends `stop {reason: stale}`,
  and a later grant still restarts it. **Deviation:** config.md §3 before this decision (a wrapper registered again
  without its session). Why: a daemon restart between a return's `stop` and its `restart` left the terminal at the
  returning line for good. Cost: one optional field. Source: config.md §3; agents.md §4.4.
- **D-123 A return names no device when none ran the session.** `WrapperStopEvent.holderName` is `""` in a return's
  `stop` and in its failure's stale `stop` when the grant's `session.lastHolderDeviceId` is this device; the wrapper
  then prints `Lunafold: continuing this session here.` and the device-less stale text. **Deviation:** D-115's
  "continued on <device>" text. Why: in laptop mode after a sleep no other device ran the session, and the text
  named the cloud machine. Cost: the sleep's `lease_lost` banner still names the cloud machine in laptop mode (its
  holder is a required device kind). Source: agents.md §4.4; config.md §3. **Amended by D-128:** that banner names no
  device either.

## 23. A cancel the adapter did not take (2026-12-18)

Inputs: the review of D-117 (a stuck `session/cancel` ended the turn as a crash and continued it).

- **D-124 A turn whose cancel the adapter did not take ends cancelled.** When a turn ends `agent_crashed` once
  `session/cancel` was on its way to the adapter for it (the owner's `session.cancel` or the turn limit), because the
  adapter stopped reading and the cancel's write hit the `agentExitWaitMs` bound or because it crashed after reading
  it, the turn ends `cancelled` (with the turn limit's notice) and a new adapter replaces the old one with no
  continuation prompt. A turn the new adapter starts by itself within `continuationDetectMs`
  (`CLAUDE_CODE_RESUME_INTERRUPTED_TURN`) is reported as a continuation, cancelled at once and ends `cancelled`.
  **Deviation:** CR-24 (a crash during a turn restarts the agent and continues the turn with `agent_restarted`). Why:
  the owner or the limit asked the turn to stop; continuing it would undo the cancel. Cost: a crash that happens to
  follow a cancel is not continued, and the session goes idle only after the detection window. Source: agents.md
  §2.3.

## 24. Before the first release (2026-12-18)

Inputs: the owner's answers before v0.1.0.

- **D-126 Setup adds the PATH line without asking.** Unless `~/.lunafold/bin` is on `PATH` or the login shell's
  profile already puts it there, setup appends its line, marked `# added by lunafold setup`, to that profile and
  prints one line naming the file and that uninstall removes it; `init --no-modify-path` leaves the profile alone
  and prints the line to add, and `setup-state.json` keeps that choice for later runs. A marked line the owner
  commented out is the owner's choice: setup adds nothing. Setup reads and writes the profile byte for byte
  (Latin-1), so a profile that is not UTF-8 keeps its bytes. A shell setup does not write, or a profile it cannot
  read or write, still gets the line to add by hand. **Deviation:** setup asked first (default yes). Why: the owner
  asked for one question less. Cost: the profile changes without a question; the line is marked,
  `setup-state.json` records the profile, and uninstall removes the line. Source: docs/guide/setup.md;
  setup/src/steps/finish.ts.
- **D-127 v0.1.0 supports Mac laptops only.** Setup's preflight refuses a laptop that is not a Mac with Apple
  silicon or an Intel chip, or that runs a macOS older than 13 (Darwin 22; release.yml builds for
  `MACOSX_DEPLOYMENT_TARGET` 13.0) (`unsupported_platform`). Linux and Windows laptops follow in a later design. The
  cloud machine is unchanged: Fly.io or the owner's Linux server with Docker. Why: the owner's release decision.
  Cost: owners with a Linux or Windows laptop cannot use Lunafold yet. Source: README.md;
  setup/src/steps/preflight.ts.

## 25. Lease follow-ups before the first release (2026-12-18)

Inputs: the gaps the return's follow-ups left (D-120 to D-123): the sleep's banner in laptop mode and a plain `claude`
that exits while online.

- **D-128 A banner names only a device that took the session; a plain `claude`'s exit gives its lease back.**
  (1) The wrapper's `lease_lost` event names the device the router says runs the session, other than this laptop;
  else the cloud machine, which takes sessions in auto mode; in laptop mode `holder` is absent and `holderName` is
  `""`, and the banner reads `Lunafold: this terminal no longer runs this session.` (2) After the `SessionEnd` of an
  unwrapped `claude` (not a wrapper's child), once its process is gone (at most 5 s) and no other process has the
  session open, the laptop gives back the lease of the epoch it held, as at the close of the last wrapper: the
  session registered without the terminal first, then the final flush (R4, transcript included) and `lease.release
  {continuation: {needed: false}}`. A lease a wrapper, an ACP agent or a running terminal turn still has stays, so
  does the epoch a `tui` grant brings back (D-121); a suspended lease goes back once confirmed (D-120).
  **Deviation:** config.md §3 before this decision (`holder` required, so the banner named the cloud machine when no
  device ran the session) and agents.md §4.1 (`SessionEnd` only detached). Why: in laptop mode after a sleep the
  banner named a machine that never ran the session; and a plain `claude` closed while online kept its `tui_started`
  lease, so phone prompts waited for a terminal that was gone. Cost: `holder` is optional (a wrapper older than this
  decision shows the cloud machine for a banner without one); the lease of a plain `claude` goes back up to 5 s
  after its exit, and a `claude` that takes longer to exit keeps it, as before. Source: config.md §3; agents.md §4.1,
  §4.4; modes.md §5.7; handoff.md §10. **Amended by D-454:** (1) names only a device that has the session now, whatever
  the mode, and an idle terminal gets no banner without one.

## 26. Switch to laptop (2026-12-18)

Inputs: the owner's decisions D1 to D6 for 0.1.1 "Switch to laptop": a session that moved to the cloud machine while
the Mac slept came back by itself when the Mac woke, cutting work the machine had started.

- **D-129 A session the cloud machine has run stays there until the owner switches it.** (D1) In mode `auto` a
  session with the `staysInCloud` flag stays on the cloud machine when the Mac wakes or reconnects; nothing moves by
  itself, and the machine still stops after `idleExitS` (10 minutes) without work. The machine's `session.state` under
  its own lease, with no revoke pending, sets the flag. (D2) The stay ends: (a) for a session the owner switches
  (`POST /v1/sessions/{id}/bring-back`); (b) for every session when the mode becomes `laptop`; (c) for every session
  when `POST /v1/machine/stop` is accepted; (d) for every session when the router accepts the runner's idle exit
  (`presence.sleeping {reason: shutdown}` without `machine_busy`, while the machine is `ready`): the router clears every
  flag and evaluates every session, so a session open in a `lunafold claude` terminal on the awake home laptop comes
  back into it (`tui` grant); the runner sends the same message at any SIGTERM, so in another state (the owner's
  resize) and from an own machine (a restart; `idleExitS = 0`, it never stops by itself) it ends no stay; (e) on a
  grant to a laptop (the fallback of D4). A machine crash does not end the stay: the session restarts on the machine
  when it needs a runner, and only then does the page show "The cloud machine is stopped; your next prompt starts
  it." (D3) Switching while a reply runs: the
  bring-back body is `{when: now | turn_end}` (absent: `now`; another value is `422 invalid_request`). `turn_end` on a
  session that is not busy acts as `now`; on a busy one the router sends `lease.revoke {reason: bring_back, when:
  turn_end}`: the reply finishes on the machine, then the session moves with no continuation; a later `now` replaces
  it; a reply the machine was given or started but has not reported `running` counts as busy. needsRunner and the
  cancel rule treat it like a `turn_end` `return_to_laptop`: if the laptop leaves, the revoke is cancelled and the flag
  is set again at once. A pending Switch whose grant goes to the machine is not labeled `bring_back`; one that alone
  makes an idle session need a runner is dropped (the flag is set again), so it starts no machine. `SessionSummary` gets the optional `canSwitchToLaptop` and `switchAtTurnEnd`. The phone
  offers one "Switch to laptop" (an idle session asks once and sends `turn_end`; a busy one offers "Switch when this
  reply ends", first, and "Stop and switch now"), and while a switch waits shows "Moving to your laptop when this
  reply ends." with "Stop and switch now". (D4) `cloud` to `auto` moves nothing; when the cloud machine cannot run a
  staying session (start failed, own machine offline, budget reached, no Claude credential) the awake laptop runs it;
  there is no "Switch all": laptop mode moves every session. (D5) The hook guard's texts for a staying session are
  agents.md's (§4.4, §4.5). (D6) Every text the owner reads (web page, terminal, CLI, docs) says "Switch to laptop",
  "reply" rather than "turn" and "cloud machine", with no em dashes.
  **Deviation:** handoff.md §5 and modes.md §4 before this decision (in `auto` the router returned a session to the
  present laptop at the end of its turn, or at once when idle). Why: the cloud machine may be working on a task that the
  owner started from the phone; a return the owner did not ask for cut or moved that work. Cost: during a stay, prompts
  from the phone or the web page run on the cloud machine, also while the Mac is awake; after a machine crash they
  start it again; an own machine keeps its sessions until they are switched; a network drop longer than `leaseTtlMs`
  (60 s) during a reply leaves the session in the cloud. Known limits: a stop Fly starts while the machine is `ready`
  (host maintenance) sends the idle exit's message and ends every stay; an own machine offline for longer than
  `wsCloseGraceMs` is D4's case, so an idle staying session open in a waiting `lunafold claude` terminal comes back
  into it. Source: modes.md §1, §4, §4.1, §5.1, §6, §8, §9; handoff.md
  §1, §5, §6, §7, §9, §10; stream.md §7.1; files-api.md §10.7, §16. **Superseded in part by D-450 to D-453:** the stay
  is the session's place in every mode, and only a pick ends it: (D2 b) to (D2 e), the cancelled switch of (D3) and the
  stand-in laptop of (D4) are gone.

## 27. Fly sign-in in setup (2026-12-18)

Inputs: the owner's request that setup sign in to Fly in the browser, as it does for Cloudflare, instead of asking for
a Fly token to paste.

- **D-130 Setup signs in to Fly with flyctl and offers to sign out.** At a terminal, setup's default for the Fly org
  token is flyctl: `brew install flyctl` when it is missing and Homebrew is installed (left installed), `fly auth
  login` in the browser unless `fly auth whoami` exits 0 (at most `setupFlyLoginTimeoutMs`; of its output only the
  sign-in address shows, since flyctl's output names the account's email), then `fly tokens create org`. Pasting
  stays a choice, and any failure falls back to it. As for wrangler (SEC-14, security-supply S-4), a login setup made
  ends with `fly auth logout` unless the owner stays signed in (default: sign out), a login from before setup that
  setup used stays unless the owner signs out (default: stay), and the question says that any program running as the
  owner can read it (flyctl keeps it in ~/.fly). Only a login made where whoami reported none ("No access token")
  counts as setup's: a whoami that fails for another reason never leads to signing the owner out by default, and a
  login setup made but left (Ctrl-C, no more input) is asked about as the owner's in the next run. Since each run now
  makes an org token and setup revokes none, flyctl's lives `setupFlyOrgTokenHours` unless the run mints the app's
  deploy token from it (`flyTokenExpiryHours`). `--dry-run` and runs without a terminal never install or sign in, as
  in 0.1.0. Why: the owner asked not to make and paste a Fly token by hand. Cost: setup can install flyctl, and a
  kept login is a credential for the whole Fly account on the Mac (machine.md §3.1's "no Fly token is stored on the
  laptop" covers setup's own tokens). Source: machine.md §3.3; config.md §9; setup/src/steps/fly.ts, finish.ts.

## 28. The ACP agent's claude and Lunafold's hooks (2026-12-18)

Inputs: the owner's first run of 0.1.2 with real accounts. A session started from the phone on the awake laptop showed
only its prompt and went idle; Claude Code 2.1.341, run by claude-agent-acp 0.118.1, logged "UserPromptSubmit operation
blocked by hook: Lunafold: this session is running on" the laptop itself.

- **D-131 Lunafold's hooks do nothing in the claude an ACP adapter runs.** That claude loads the user's settings, so it
  runs the hooks `lunafold hooks install` put there. The hook asked the daemon for a `tui` lease of a session the
  device's own ACP runner held, the kind switch agents.md §4.4 refuses while the agent runs the session, and so blocked
  the agent's own prompt: every session started from the phone on the laptop failed this way. The laptop's daemon now
  sets `LUNAFOLD_ACP=1` in the agent's environment (agents.md §2.2), the adapter and Claude Code pass it on to hooks,
  and `lunafold hook` then exits 0 without calling the daemon. The machine has no Lunafold hooks, and its agent still
  gets no `LUNAFOLD_*` variable. Why: that session's runner already owns its lease, turns and
  permission requests (agents.md §3); the hooks are for terminals. Cost: everything the agent starts inherits the
  variable, so a `claude` started from inside an agent session, or later from a long-lived program the agent started
  (a tmux server, for example), runs without Lunafold's guard; hooks fail open anyway, and the syncer's fencing is the
  real guard (agents.md §4.3). The e2e suite's fake ACP agent runs no hooks, so it never showed this. Source:
  agents.md §2.2, §4.1, §4.3; app/internal/runtime/cli/hooks.go, app/internal/agents/claude/spawn.go.

## 29. Fast cloud start (2026-12-19)

Inputs: the owner's first session started from the phone, on a Fly trial account (2026-12-19). It stayed in
"Moving": every machine start copied the whole Claude setup again (6,055 skill files, 640 MB, with Mach-O programs
of about 90 MB each, and 2,246 plugin files), one request per file, into a home folder that Fly resets at every
start. The router granted at the runner's `hello`, the handoff waited behind that copy on the agent state lock, the
trial stopped the machine after 5 minutes, and about 22 starts in 2 hours 10 minutes used 90% of the Free plan's
Durable Object requests for the day.

- **D-132 On Fly the agent's trees live on the `/data` volume, bound to their paths.** At every start the runner of
  a Fly machine bind-mounts `/data/trees/Users` on `/Users`, `/data/trees/work` on `/work` and
  `/data/trees/home/luna` on `/home/luna` (mount(2) with `MS_BIND`, before it creates or reads anything below
  them). The agent's HOME, its Claude config dir and the space files keep their paths in both path modes and survive
  a stop, a restart and an image update, next to the sync databases that describe them. `/data/trees` is root 0700,
  so `luna` reaches the trees only through the mounted paths. A start that cannot mount runs on the root filesystem
  as before, reports warning `trees_not_persistent` and moves `/data/trees` aside to be deleted, so trees that miss
  a run's changes are never mounted again. An own machine mounts nothing: its container's filesystem already
  survives a restart and is lost only when install.sh recreates the container. **Deviation:** D-55 and machine.md
  §1.3 before this decision (trees on the root filesystem, materialized again at every Fly start). Why: Fly resets
  the root filesystem at every start, so every start copied everything. A symlink changes the cwd Claude records
  (measured on the machine image: `getcwd`, Node's `process.cwd` and git return the target), and rewrite mode under
  `/data` gives up the laptop's paths. Docker's default capabilities refuse mount(2) (measured: operation not
  permitted), so an own machine needs Docker volumes from install.sh, which is left for the installer work. Cost:
  the agent's files share the volume with the runner's state, the agent software and the logs (10 GB, 5 GB on Fly's
  Free plan, where the root filesystem had about 6.5 GB for trees), and `luna` can fill it up to the filesystem's
  reserve for root; what `machine-setup.sh` leaves under `/home/luna` now survives a Fly restart (it still runs at
  every start, D-118), and the shell's default dotfiles of the image's `/home/luna` are hidden below the mount;
  nothing prunes trees of spaces or home paths that are gone (deleting `/data/trees` costs one re-sync). Not
  verified on a real Fly machine. Source: machine.md §1.2, §1.3, §1.5, §6; agents.md §5; config.md §9.
  **Superseded in part by D-356:** an own machine's `/home/luna` and `/Users` are Docker volumes.
- **D-133 The router calls the machine ready after the runner's set-up.** A machine's `hello` carries `setup`:
  `running` until step 2 of machine.md §1.5 has ended in that process, then `done`; absent means `done`. When the
  step has ended, with or without errors, the runner writes health state `ready` and sends `presence.awake`, again
  until one is acked. The router keeps a machine whose hello said `running` in `starting`
  (`MachineStatus.settingUp`), grants it nothing, and makes it `ready` at its `presence.awake`, or
  `machineSetupTimeoutMs` (120 s) after that process's first such hello, with warning `machine_setup_slow` until its
  `presence.awake` or the next runner process. An own machine is `starting` the same way instead of `ready`.
  **Deviation:** modes.md §8 and machine.md §1.5 before this decision (ready at `hello`). Why: the router granted a
  session to a runner that was still copying the Claude setup, and the handoff waited behind the copy.
  `presence.awake` already exists, is acked, and both an older router and an older runner keep working with the
  newer side. The timeout fails open because the alternatives are a session stuck in "Moving" or another start of
  the machine; D-140 makes a grant during a slow set-up safe. Cost: one more message per machine start; a machine
  shows "Starting" for the length of its set-up; a first start that installs the agent software raises the warning
  until it has finished. Source: stream.md §5; modes.md §8, §10, §11; machine.md §1.5, §4, §6; files-api.md §3.2,
  §13; config.md §9.
- **D-134 A runner lost during its set-up is a failed start attempt.** When the socket of a runner that is still
  setting up stays closed past `wsCloseGraceMs`, the router records `machine_start_timeout` and retries on
  `machineStartRetryDelaysMs`, then reports `failed`, as for a runner that never said hello; when no session wants
  the machine it becomes `stopped`. **Deviation:** modes.md §8 before this decision (a lost runner of a `ready`
  machine starts a new cycle with the retries reset; a runner was `ready` from its hello). Why: a machine that
  never finishes its set-up must not be started without end. Cost: a session waits through the retry delays before
  it pauses with `machine_start_failed`. A machine that reaches `ready` and is stopped later still starts a new
  cycle each time (plan item 3). Source: modes.md §8; machine.md §3.4; files-api.md §3.2.
- **D-135 A stop signal ends the runner's start-up sync.** The calls of step 2 (the first sync of the agent
  namespace, the tool setup's wait for the agent software, the token rotation) run under a context that SIGTERM and
  SIGINT end. They return within 5 s, and what the sync wrote is recorded in `/data/state` (before the call returns,
  or as soon as another pass frees the agent state lock, state.md §13.6), so the next start does not copy it again; a
  tool setup that had not started does not start. The node keeps its own context, as
  before, for the lease releases of the stop. **Deviation:** the runner before this decision ran step 2 under the
  node's context, which a stop signal does not end, so a stop during the copy waited for the whole copy and Fly
  killed the runner. Why: a stop must fit Fly's stop window, and a killed copy saved nothing. Cost: none known.
  Source: machine.md §1.5; state.md §13.6.
- **D-136 The machine has no blob cache.** `/data/cache/blobs` and `machineBlobCacheMaxPercent` leave the contract.
  **Deviation:** D-55 and machine.md §1.2, §1.3 before this decision (a blob cache on the volume, so a cold start
  need not download again). It was never built. Why: with the trees on the volume (D-132) the files themselves are
  the cache, and the syncers adopt a file that is already there (D-137). Cost: an own machine downloads its trees
  again after an image update, in batches (D-137). Source: machine.md §1.2, §1.3; config.md §9.
- **D-137 Small files are fetched in batches, and a restart fetches only what differs.** Both syncers fetch a file
  of one chunk of at most `blobBatchItemMaxBytes` through `POST /v1/blobs/batch-get`, in groups of at most
  `blobBatchMaxCount` hashes and `blobBatchMaxBytes`, at most `uploadConcurrency` requests at a time; bigger files
  keep one request per chunk. The agent state sync adopts a config file that is on the disk without a record when
  its content id equals the stored entry's (it hashes the file and downloads nothing), fetches a recorded file that
  is missing, and saves its records at least every 5 s during a long pass and when the pass is cancelled. A machine
  fetches a recorded shared file that is missing again as well: it takes such a file for a delete or a local
  eviction only when its runner process found or wrote the file on its disk.
  **Deviation:** the syncers before this decision (one request per file; handoff.md §2.2 A2 and files-api.md §5
  already asked for batches; a machine whose trees were lost while `/data/state` stayed, as after install.sh
  recreated its container, committed deletes of the stored `memory/**` and `agent-memory/**` files, which then left
  the laptops too). Why: each request is one Durable Object request and one round trip; 8,301 files cost
  that many per start; and records that are saved more often must not turn a lost disk into deletes. Cost: a
  group's files are held in memory together (at most 8 MiB a group); a failed batch fails its whole group for the
  pass; a memory file an agent deleted in the last seconds before a machine restart comes back. Source:
  files-api.md §5; state.md §13.1, §13.6; handoff.md §2.2.
- **D-138 The Claude setup skips `.git` folders, Mac programs and files over `configFileMaxBytes`.** In the trees
  of the config class a path is skipped when a folder on it is `node_modules`, `.venv`, `venv` or `__pycache__`
  (`cache_dir`, as before) or a segment is `.git` (`git_dir`), when the file starts with a Mach-O magic
  (`mac_binary`), or when it is larger than `configFileMaxBytes`, 16 MiB (`too_large`). The laptop does not upload a
  skipped path and deletes its stored copy; the machine does not fetch or write a stored entry the rules skip, and
  removes a copy it wrote earlier. **Deviation:** state.md §13.2 before this decision (only the four cache folders,
  on the laptop only). Why: plugin marketplaces and many skills are git clones, a Mach-O file cannot run on the
  Linux machine, and the owner's 640 MB of skills held such programs of about 90 MB each. The machine filters too
  because the stored setup predates the rules and a session can start while the Mac sleeps. Cost: a skill that
  needs a skipped file fails at that step on the cloud machine; the fix is `machine-setup.sh`; there is no allow
  list yet. The limit is a constant on both devices. Source: state.md §13.2, §13.5; config.md §9; agents.md §1, §5.
- **D-139 Skipped files are recorded.** The laptop writes `config/skipped.json` (`SkippedFiles`: the logical path,
  the reason and the size of each skipped file or folder) with every config upload and commits it when the list
  changed; the router's agent layout accepts the path. The laptop commits it by itself, after the pass's other
  changes: a router from before this decision refuses the path with `422 invalid_agent_path`, and that refusal must
  not fail the config upload. Each device also reports warning `config_files_skipped` with counts by reason and the
  first 20 paths while it skips anything. Why: the owner must be able to see what did not sync and why (plan item 13
  lists it from the file). Cost: path names of the owner's setup in one more stored file, names only. Source:
  state.md §13.2, §13.5; files-api.md §3.2.
- **D-140 The config sync holds the agent state lock only for short steps.** A config materialization plans under
  the lock, fetches or hashes without it, and takes it again to write one group; the single files come first. One
  runs at a time: `Apply` and the background pass skip the config class while one runs, and `SyncConfig` waits for
  it. `Apply` materializes at most the first group itself and leaves the rest to the background pass. The laptop
  uploads its config blobs without the lock. **Deviation:** the agent state sync before this decision (the lock
  held for the whole call, also while it downloaded or uploaded). Why: a handoff takes the same lock, on the
  machine to prepare the session and on the laptop for the release flush inside `sleepFlushBudgetMs`. Cost: a
  session that starts during a long first copy runs with the Claude setup as far as it has been copied; a change
  to the config made on the laptop during a handoff can reach the machine a pass later. Source: state.md §13.6;
  handoff.md §2.2; app/internal/contract/seams.go.
- **D-141 A machine ignores Claude's process registry files from before its start.** On a machine the adapter
  counts a `<cfg>/sessions/<pid>.json` file only when it was written after the adapter was built; a file modified
  more than 2 s before that time is ignored (the 2 s allow for file systems that round modification times down).
  **Deviation:** state.md §13.3 before this decision (a session is open while such a file names it with a live
  pid). Why: with D-132 the Claude config dir survives a restart, as it already did on an own machine; a file a
  killed Claude left names a pid that is alive again after the restart, so the session looked open and could not
  be materialized. Every agent of a start is started after the adapter exists. Cost: a file a killed Claude wrote
  in the last 2 s before a restart still counts while its pid is alive; laptops keep the old rule. Source: state.md
  §13.3; agents.md §3.1.

## 30. The mode picker and live text (2026-12-19)

Inputs: the owner saw no live text on the phone, and the agent's permission mode
could be picked only when a session was created. The web page of round 1 has a mode picker that waits for a route.

- **D-143 The owner changes the agent mode of a running session; the device that runs it applies the change.**
  `POST /v1/sessions/{id}/agent-mode {agentModeId}` answers `202 {session}`. The router sends `session.set_mode
  {sessionId, epoch, agentModeId}` to the holder, which acks once the agent's own `session/set_mode` returned.
  `SessionSummary.canSetAgentMode` (sent only when true) says when the route would be taken, and a device says with
  capability `agent_mode` that it applies the message, so an older daemon is never asked. Six points differ from the
  proposal the web page was built against, or add to it:
  1. **The device records the mode.** The proposal counted on the agent's `current_mode_update`. claude-agent-acp
     0.118.1 sends that update only when the mode in effect differs from the one asked for (`setSessionMode` in its
     `dist/session-mode.js`); otherwise it sends a `config_option_update`. So after `session/set_mode` returned the
     runner emits the canonical `current_mode_update` and updates its snapshot itself, unless the agent reported a
     mode during the call. The event key names the request, so each change has its own event, also back to an
     earlier mode (the agent's own updates keep the key of their content). The record goes out ahead of the ack,
     and a device applies the mode changes of a session one at a time in the order they arrived: two picks in
     flight (two taps, two viewers) end in the second, on the agent and in the router. Side by side, as first
     built, the agent could end in the first while the router showed the second. When the adapter went to another
     mode than the one asked for, it names that mode in a `current_mode_update` ahead of its answer: the device then
     answers `invalid_request` with the notice of point 3, and the session reports the mode the agent is in.
  2. **The wish outlives the lease until a reply starts in the mode.** A holder releases an idle session after
     `leaseIdleReleaseMs` (30 s), so most picks find no holder: the router keeps the wish
     (`SessionSummary.wantedAgentModeId`) and sends it to the next holder after its first `session.state`, holding
     the prompt until the holder answered. It also sends an applied mode again to every new holder until it accepts a
     `turn.started` of an epoch in which the mode was applied, because an adapter resumes with the mode of the last
     reply and loses one set after it (adapter issue #1842). The runner does the same for an agent it starts again
     under one lease. The runner also reports the `modes` of `session/new` and `session/resume`, which it dropped
     before: the router's `agentModeId` is right again after a move, and `availableModes` is known. The wish also
     ends when the agent leaves the mode by itself during a reply (an approved plan ends plan mode): a canonical
     `current_mode_update` with `source: runner` and another mode, accepted while a turn runs in an epoch in which
     the mode was applied. Without this, a pick made during a reply put the session back into plan mode at its next
     grant, after the owner had approved the plan. Only what the runner saw live counts: a transcript record of an
     earlier change can arrive late, and with no reply running an agent changes no mode (an adapter's late frame of
     an earlier change must not end the wish). The runner follows the agent's own mode in the same way for the mode
     it sets again. A runner starts one agent at a time for a session, so a mode change that finds an agent starting
     (for a prompt, or after a crash) waits for it; as first built it started a second agent on the same session.
  3. **Refusals.** `422 invalid_request` for a mode the agent's `availableModes` does not list (`reason:
     not_offered`); `409 invalid_state` when no device can apply it. A laptop refuses a mode outside its
     `remoteSessionModes` with `error mode_not_allowed`. Since the route has answered by then, the holder first emits
     a canonical `notice` with title `Mode not changed`, as modes.md §6 already said ("or a `notice`"). The schema
     now allows the `notice:` key prefix for `acp.update`, which stream.md §8.4 and the runner's turn time-limit
     notice already used.
  4. **A holder that is leaving answers `invalid_state`**, not an ack without effect as CR-29 has it for prompts:
     an ack would tell the router that the agent is in the mode. The router then keeps the wish for the next holder.
  5. **The right is that of an allow answer.** Owner (web or admin). For a session a laptop runs, a change to a
     mode that approves by itself needs a web step-up within `stepUpApproveMaxAgeMs`; a change to a mode in which
     the agent asks before every change (`default`, `plan`) needs none; an unknown mode counts as approving. Why
     not less: such a mode is a standing allow, so without the step-up a stolen unlocked phone would switch to
     `acceptEdits` and skip the step-up SEC-6 put on every `allow_*` answer on the laptop. Why not a fresh passkey
     check (`stepUpMaxAgeMs`, 5 minutes) on every change: the laptop's own `remoteSessionModes` already bounds what
     the web can pick, the change covers one session, `POST /v1/sessions` already starts a session in such a mode
     with no step-up, and a change that grants nothing (back to `default`) must stay one tap, as a deny answer is.
     On the cloud machine no step-up, as for allow answers there. A pick made there does not follow the session to
     a laptop: the router keeps with the wish whether the request passed the laptop's check, and ends a wish that
     did not when it grants the session to a laptop. Why: the wish goes to every new holder (point 2), so a pick of
     `acceptEdits` on the machine followed by "Switch to laptop" set the mode on the laptop with no step-up. Not
     covered, and not new: a session that already replied in such a mode on the machine resumes in it on the laptop
     (the adapter takes the mode from the transcript), as a session created in that mode on the machine does; a
     laptop checks `remoteSessionModes` for `session.create` and `session.set_mode`, not for the mode a session
     resumes or starts in by itself.
  6. **A session in a terminal is not offered the change.** The terminal keeps its own mode (shift+tab there), and
     no hook sets it.
  Cost: one more message, one more capability and two optional summary fields; a pick made while no device holds the
  session shows as wanted, not as the mode, until the next prompt. Source: files-api.md §10.9; stream.md §5, §7.1,
  §8.4; modes.md §6, §7; auth.md §4.4, §12; agents.md §2.4. **Superseded in part by D-342 and D-343:** a machine checks
  its own list too, and every device puts a resumed session into a mode of its list; and by D-375 and D-378: a mode the
  agent was not opened for waits for the next grant, the owner's yes takes the place of the step-up of point 5, which
  `POST /v1/sessions` asks for too, and a mode that a session replied in on the machine follows it to a laptop no more.
- **D-144 Dropped live events are counted on both sides.** A `session.ephemeral` frame is dropped without an answer
  by the device (socket not welcomed, lease suspended or fenced, buffer full, too large, send failed) and by the
  router (another epoch, another holder or instance, an unknown session, a bad frame). Each side now counts the drops
  by reason in memory and writes a debug log line at the 1st, 10th, 100th... drop of a reason: reason, count and
  session id, never content. Why: the owner saw no live text and nothing could say where it stopped. An end to end
  test now proves the chain for a session an ACP agent runs (`e2e/test/live-session.test.ts`). Not done: the counts
  are not in `device.status` or `lunafold doctor`; that would add a field to DeviceRuntimeStatus. Source: stream.md
  §8.6.
- **D-145 A reply typed out in a terminal is relayed live from Claude Code's `MessageDisplay` hook.** A plain
  `claude` in the owner's terminal (lease kind `tui`) sends no ACP updates; only the transcript tailer fed the
  phone, so each message appeared when it was complete. That is what the owner saw. Claude Code documents a hook
  for this (hooks reference, `MessageDisplay`, added in 2.1.152, below `claudeCodeMinVersion`): it runs "while an
  assistant message streams to the screen", once per batch of newly completed lines, with `message_id`, `index`,
  `final` and `delta`. Lunafold installs it with the other hooks; the daemon relays `delta` as an ephemeral
  `terminal_message_chunk` while it holds the session's lease. Three points:
  1. **The terminal is not slowed or changed.** Claude Code waits for the hook before it shows each batch, so
     `lunafold hook MessageDisplay` waits at most 200 ms for the daemon, the settings entry has `timeout` 1, and the
     reply is always empty (no `displayContent`): the terminal shows the original text.
  2. **The device says which canonical message a live message became.** The hook's `message_id` "is not the API
     `msg_…` id, so it can't be correlated with transcript message ids" (hooks reference), while viewers drop a live
     buffer by the canonical event's `messageId`. So the live text travels as two kinds of Lunafold's own, not as
     `agent_message_chunk`: `terminal_message_chunk`, and `terminal_message_end {messageId, canonicalMessageId}`,
     which the device sends ahead of the transcript's canonical `agent_message_chunk` whose text the live message
     matches. A viewer that does not know the kinds ignores them, so an older page shows no doubled text: it keeps
     showing each message when complete.
  3. **Limits.** Whole lines, not tokens; no live thoughts, tool calls or tool results for a terminal turn; the
     screen is never read; an install made before this decision needs `lunafold hooks install` again. The device
     keeps the shown text only to find the pair, for a bounded number of messages and for the sessions that showed
     text last: nothing tells it that a terminal session is over.
  Not built: the web page's handling of the two kinds (router/web is another work item). Not tested against the real
  Claude Code (the rules of this work forbid running it): the hook's input is taken from its reference, and the
  release test must check one terminal reply on the phone. The end to end test of this decision found that a
  terminal's messages reached the phone only when the terminal closed: D-146. Cost: one more process per batch of
  lines in every `claude` of the user (it exits at once in the `claude` an ACP adapter runs, D-131). Source:
  agents.md §4.1 to §4.3; stream.md §8.1, §8.6; handoff.md §10.
- **D-146 A device that takes the lease right after its own drives the session at once.** Since D-105 the agent
  state sync neither commits a held session nor sends its events before A2–A3 prepared it for the epoch: a copy that
  lags the previous holder's release flush would retract that holder's last turns. Only a grant runs A2–A3. A lease
  a device takes itself with `lease.request` (`tui_started`, `tui_prompt`, `local_resume`) was never prepared, so for
  a session whose transcript was already stored the sync waited until the lease was released. A terminal opened on a
  session the laptop's own agent had run, and a terminal's next prompt after a sleep, showed nothing on the phone
  until the terminal closed; with D-145 the live lines appeared and went with the turn's end. This is likely what
  the owner saw. Now a lease needs no preparation in two cases. One: the device's copy was the basis under the
  epoch before it. Every grant takes the next epoch, so no other device held the session between the two, and the
  copy still is the basis. Two: it is the first lease of a session the device uploaded as its registering device,
  since only that device writes at epoch 0 (modes.md §5.3 rule c); this is a terminal session whose first prompt got
  no lease in time, or one found on disk. Why not prepare every requested lease: A2 needs the stored heads, and the
  answer to `lease.request` does not carry them. That stays open for a requested lease that follows another
  device's epoch: it waits as before, and its messages arrive with the release flush. Cost: one more field in the
  device's session record. Source: handoff.md §2.2.

## 31. File history after the retention time (2026-12-19)

Inputs: the reliability audit of 2026-12-19, gaps 12, 19, 3 and 38 (restore of deleted paths, the version before the
oldest retained change, lowering the retention, a cleanup run that fails). Each was shown by a router test before
it was changed. `router/test/history-retention.test.ts` runs a log older than `historyRetentionDays` on the fake
clock, which no test did before; `router/test/maintenance.test.ts` runs a bucket that answers with errors and a
database that refuses writes.

- **D-332 A deleted path comes back as its delete found it.** A restore of a path that does not exist now takes
  `seq` as the name of the entry the delete removed: any commit at which that entry stood, from `lastEntry.version`
  to `deletedSeq − 1`. With `recursive` the subtree is put as it was right before that delete. A path that exists is
  restored as it was right after `seq`, as before. A `seq` from before the path was deleted and made again names the
  entry of that time, which comes back as its own delete found it, or `404` once that delete's record is pruned.
  **Deviation:** state.md §7.3 before this decision ("as it was
  right after commit `seq`" for a deleted directory too, and "pick a `seq` before the delete" without saying which).
  Why: a directory's entry is written once, when the directory is made. The web page sends `lastEntry.version` for a
  row of Recently deleted, so a deleted folder came back as it was on its first day: without the files added later,
  with the old content of the changed ones, or empty, and the page said "Restored."; a folder made more than
  `historyRetentionDays` ago was refused with `404`. The page's mock restores the last version for that request,
  which is what its author meant; both requests mean that now. Cost: a deleted directory cannot be put back as it
  was at an earlier commit in one request (restore it, then restore again with that `seq`). What earlier commits
  deleted from a directory does not come back with it: when a folder is emptied file by file before it is deleted
  (some WebDAV apps do that, and a device whose delete goes up in more than one commit would too), each file is a
  row of its own, and the folder's row brings back only what its own delete removed. The answer's `results` say what
  came back, and the page must say that, not a bare "Restored.". Source: state.md §7.3; files-api.md §8.4, §8.5.
- **D-333 A version stays listed and restorable until `historyRetentionDays` after it was replaced or deleted.**
  The history of a path ends with the version it had before its oldest retained change, built from the entry that
  change replaced; it counts into `historyMaxVersionsPerPath` like every other version. A read with `atSeq` or a
  restore whose `seq` is older than the oldest retained record is answered from that entry when it was written at or
  before `seq`, and with `404` otherwise: a newer version is never handed out for an older `seq`. **Deviation:** state.md §7.1, §7.2 before this decision
  (silent; the router listed only versions written inside the retention time and answered `404` for every `seq`
  below its oldest record). Why: the log record of a change holds the entry it replaced, and blob GC keeps its
  chunks, so the bytes were there all along and only a hand-made request reached them. A file that was fine for
  months and was overwritten today showed one version, the bad one. Restore on a file deleted today failed with
  `404` when its last change was older than the retention time, which is most files of a deployment from its second
  month on, and `lunafold review reject` failed the same way. Cost: the added row has no message, and its `op` is
  `put` or `mkdir` whatever wrote it; one more log query at the end of a history. A file that was not changed inside
  the retention time still lists no version, though its current one is kept. Source: state.md §7.1, §7.2;
  files-api.md §8.3.
- **D-334 A lower `historyRetentionDays` is saved only after a confirmation that the router checks.** When the new
  value is lower and a space holds log records older than it, `PATCH /v1/settings` saves nothing and answers `422
  invalid_request` with `reason: "confirmation_required"` and what would go (`from`, `to`, `cutoffAt`, `versions`,
  `deletedPaths`, `oldestAt`). The same request with `?confirmHistoryRetentionDays=<to>` is saved. The web page
  shows those numbers and asks before it sends the confirmation. A lower value that deletes nothing is saved without
  a question. **Deviation:** files-api.md §14 before this decision (any value from 1 to 365 was saved after a
  step-up). Why: the next hourly prune deletes every older record for good, a typing slip (3 for 30) is enough, and
  the storage warning sends the owner to this field. The question lives in the router so that no client can skip it
  by not knowing the rule: a page from before this decision gets the refusal and marks the field. The confirmation
  repeats the new value, so a confirmed 20 cannot save a 2. It is a query parameter and an existing error code
  because the body stays a partial `Settings`, and one field is no reason for a new error code (D-1, D-5). Cost: two
  requests and one more dialog for the owner. The numbers are those of the request's time, and the prune, up to an
  hour later, takes slightly more. They count the spaces, not the agent namespace. Source: config.md §6;
  files-api.md §3.2, §14; state.md §7.2.
- **D-335 A failed maintenance run waits before it runs again.** The alarm's maintenance saves its state also when a
  part fails, with a time before which nothing of it runs again: 1 minute after the first failure, doubled for each
  failure in a row, at most 1 hour. The parts done before the failure keep their next time, and a GC run keeps its
  cursor. The wait is kept in memory too, so it holds when the failing part is the database itself and the state
  cannot be stored (the Free plan's daily rows used up, a full database); when the instance is replaced meanwhile,
  the wait starts again at 1 minute. **Deviation:** state.md §7.4 before this decision (silent; the state was saved
  only at the end of a run without an error, so after a failed GC step or checkpoint every due time stayed in the
  past and the alarm came back 100 ms later, each time with the prune and a read of the whole index and log before it
  reached the bucket). Why: a bucket incident of ten minutes cost about 6,000 runs, and a day of it 864,000 alarms,
  more than the 100,000 requests a day of the Free plan, which stops the whole router. A database that refuses writes
  did the same from the first due prune on, because the state could not be saved at all (shown by a test with a
  database that refuses every write; not measured on a real account whose daily rows are used up). Cost: after an
  incident the hourly prune, GC and the checkpoints are up to an hour late. Not changed: one step still looks up
  every blob that a purge queued in one go. Source: state.md §7.4.
- **D-336 A cleanup that keeps failing is a status warning.** From the third failed maintenance run in a row on, the
  router raises the warning `cleanup_failing` with `details` `{part, failures, since, retryAt, error}`: the part that
  failed (`prune`, `gc`, `checkpoints`, or `state` when the maintenance could not store its own state), the count,
  the time of the first failure, the time of the next try and the error text of the last one (at most 200 characters). Each further failure renews it, and the first run that works
  takes it back. **Deviation:** files-api.md §3.2 and state.md §7.4 before this decision (a failed run was only
  written to the Worker's log). Why: with D-335 a failing cleanup no longer makes noise, it waits. A bucket that
  answers with errors for a day, or a GC step that hits a platform limit every time, means that for as long as it
  lasts unused blobs stay in the bucket (those of a purge too) and no checkpoint is written, and nothing told the
  owner. The warning comes after 3 failures (about 3 minutes) so that a short incident says nothing. Cost: one more
  warning code in the schema and in both type sets; the page shows it as it shows any warning, by its code and
  message. A day of failures is at most 29 runs (6 in the first hour, then one an hour), each one alarm, a few
  written rows and, when the bucket is what fails, the one read of the index and the log that every GC step makes.
  When the wait cannot be stored and the instance is replaced after every run, it is one run a minute at worst,
  1,440 a day. A warning that could not be stored either is in the status only as long as the instance lives.
  Source: files-api.md §3.2; state.md §7.4.

## 32. The computer you work at: sleep, service, token and disks on Linux (2026-12-20)

Inputs: the design for computers, the review's faults R1 to R3, and the owner's answers of Dec 19 (the token is a file on
Linux; folders on `/mnt/c` are refused; one sleep rule for every computer). The numbers are the design's (D-182 to
D-196); this section takes the engine's six. D-182, D-183, D-188 and D-191 to D-196 come with setup, the watcher and
the release work.

- **D-184 On Linux, sleep is logind's `PrepareForSleep` with a delay lock.** The daemon takes a `delay` lock on
  `sleep` from `org.freedesktop.login1` on the system bus, lets it go once every subscriber of the power hub allowed the
  sleep or the budget passed, and takes it again at `PrepareForSleep(false)`, which is a full wake (Linux has no dark
  wake). Only logind's own signal counts: the bus matches the sender, and the daemon checks each signal's sender
  against the owner of `org.freedesktop.login1` (followed through `NameOwnerChanged`), since any program on the bus may
  send a signal to one connection alone, and a false `PrepareForSleep(true)` would keep the computer offline until its
  next real wake. The budget is
  `min(sleepFlushBudgetMs, InhibitDelayMaxUSec − sleepBudgetMarginMs)`, at least 1 s; a stop keeps
  `sleepFlushBudgetMs`. A lost bus connection is made again (1 s, doubling to 30 s) with a new lock. Lunafold never
  changes logind's limit. Why: no root (polkit says yes to a delay lock) and one signal for lid, menu, idle timer,
  `systemctl suspend` and hibernate. Cost: 4.5 s by default where a Mac has 20 s. Source: handoff.md §3; modes.md §2.
- **D-185 A laptop's leases end when the sleep it announced has passed, and its release waits for its agent.** On
  `presence.sleeping` from a laptop the router lowers each of its leases' `expiresAt` to `receivedAt +
  max(min(flushBudgetMs, sleepFlushBudgetMs), acpCancelWaitMs + agentExitWaitMs + 2000) + sleepReleaseGraceMs`: 15 s on
  Linux, 23 s on a Mac. Until `presence.awake` or a `hello` a renew is answered `ok` but does not move a lease past that
  deadline; a woken laptop writes `presence.awake` before its renew. The laptop writes `presence.sleeping` before any
  frame of its releases and outside the in-flight limit, and sends `lease.release` only once its agent is gone. Under a
  sleep budget shorter than the agent's whole stop (logind's 4.5 s against 12 s) an agent still running at the flush
  deadline, 2 s before the budget ends, is killed with SIGKILL: the computer sleeps when the budget ends, and a sleep
  would freeze the agent mid-stop, to run on after the wake beside the server (or beside the release a woken or
  never-suspended laptop sends from its welcome). When the budget still ends first it sends no release and the
  deadline does the rest. It forgets such a lease as after a release, so what its
  agent writes until it is gone is committed as ordinary edits (today's outcome, chaos case P8a; making them conflict
  copies is left for later). The rule holds for every computer (the owner, Dec 19). **Deviation:** such a lease lived
  until `leaseTtlMs` after its last renew, every renew lifted it, and the release went out after half the budget
  whether the agent had stopped or not. Why: NetworkManager takes the network down at the very signal, so a Linux
  computer's announcement often leaves and its release does not; and with 4.5 s, half the budget (2.25 s) is shorter
  than a cancel the contract allows, so the release let the server start beside a running agent (review R1). Cost: a
  Mac whose release is more than 3 s late after its 20 s loses a lease it kept up to a minute before; the server is
  granted 15 to 25 s after the announcement when the release does not arrive; on Linux an agent whose cancel takes
  longer than 2.5 s is killed, not stopped. Source: handoff.md §2.1, §3; modes.md
  §5.5; stream.md §5, §8.8.
- **D-186 A computer that gets no warning moves its sessions by lease expiry, and notices the wakes it can.** Without
  logind, with the lock refused, and always in WSL 2, the daemon leaves `sleep_events` out of `hello.capabilities`, says
  so once in its log, and handoff.md §4 applies. On Linux a freeze watch reads the monotonic, boot and wall clocks every
  second; a tick `freezeDetectMs` late, or a boot or wall clock that ran that much further than the monotonic one, is a
  wake nobody announced, unless logind announced the sleep: the socket is closed, every lease suspended, the daemon
  reconnects at once. It cannot see a pause after which no clock moved, which WSL 2 can do: the dead socket then ends the
  stale leases (no ack within `ackTimeoutMs`, the heartbeat, the watchdog, at the latest the fence by the monotonic
  clock), and until then the agent on the PC can go on for seconds beside the server (review R2). Why: Windows gives WSL 2
  no signal. Cost: the owner waits 40 to 70 s, the last seconds of edits come back as conflict copies, and after a wake
  WSL 2 can run a reply in two places for seconds; the measurement on a real PC (plan item 22.7) decides what the launch
  says. Source: modes.md §2, §5.5; handoff.md §4.
- **D-187 On Linux the daemon is a systemd user unit; one daemon at a time on every system.** `lunafold daemon` takes an
  exclusive `flock` on `~/.lunafold/run/daemon.lock` before it touches the socket or the state, holds it for its life,
  and exits with status 3 when it is taken. The unit (config.md §7): `WantedBy=default.target`, `Restart=on-failure`,
  `RestartPreventExitStatus=3`, `KillMode=process`, `TimeoutStopSec=45`, the quoted `PATH` of the launchd agent, no
  linger unless the owner turns it on. Where no systemd user manager answers, a shell line runs `lunafold daemon start
  --quiet` in interactive shells only, both outputs to `/dev/null`, with a marker of its own. `lunafold daemon start`
  starts the daemon through launchd, systemd or by itself, on every system, and reads status 3 as "already running".
  Why: no root, and the control socket's dial, remove and listen let two daemons started at one moment both run; each
  `hello` then ended the other's leases (review R3). Cost: without a user manager nothing restarts a crashed daemon
  until a terminal opens; `Restart=on-failure` does not start a daemon stopped with `lunafold daemon stop`, unlike
  launchd's `KeepAlive`. Source: config.md §1, §7.
- **D-189 On Linux the device token is a file only the owner can read.** `~/.lunafold/secrets/device-token`, 0600 in a
  0700 folder, written by `lunafold keychain set device-token`; every reader refuses it unless it and its folder are the
  user's own, are not links and open for no one else, and the refusal says to revoke the device and set the computer up
  again. Never a keyring: no prompt, no session bus started; the Secret Service comes later. **Deviation:** the design
  used the Secret Service when it answers unlocked; the owner chose the file at launch (Dec 19). Why: go-keyring waits
  for a prompt without limit and starts a bus daemon that stays, and Claude Code keeps its own login in such a file on
  Linux. Cost: the token is in backups and on an unencrypted disk, and in WSL 2 every Windows program of the owner can
  read it. Source: config.md §2; architecture.md §2.
- **D-190 A linked folder is on a local Linux file system that keeps Unix permissions.** The daemon does not sync a
  folder whose real path's mount (the longest mount point above it in `/proc/self/mountinfo`) is `9p` or `drvfs` (a
  Windows drive such as `/mnt/c`), a network file system, FUSE (`fuse`, `fuseblk`, `fuse.*`), a virtual machine's
  shared folder (`virtiofs`, `vboxsf`, `prl_fs`), FAT, exFAT or NTFS; its log and `lunafold doctor` (`space_fs`) say why
  and how to move it. The rule is the laptop's only: a machine's folders may be on other file systems. The daemon
  checks at its start and when `config.json` changes; a folder it cannot resolve then (an external disk not plugged
  in) is left to the syncer's missing-root wait and is not checked again when it appears, until the next start: the
  syncer, which opens the root, is where that check belongs (with the file-sync work). Setup refuses the same folders,
  the home folder and Claude's config folder when it is rebuilt. Why: such a disk does not report
  changes made elsewhere, shows every file as executable, or fails every move. Cost: no project on `/mnt/c`, on NFS or
  on an NTFS data disk at launch. Source: config.md §1.

## 33. Reliability audit: the device's loops and losses (2026-12-19)

Inputs: the reliability audit of December 19 (six promises checked against the contracts, the code and the tests),
its gaps 15, 33, 34 and 47 and its unproven finding U1. Each decision below has a test that failed on the code
before it. U1 needs no decision of its own: `TestAHookLeaseOnAStoredTranscriptStillUploads` failed on that code
(nothing of a terminal's second lease reached the router while the lease was held) and passes with D-146.

- **D-320 A remote change a device cannot write does not make it ask the router without end.** state.md §8.1 sorts
  a failed write by what can end the failure. No permission (EACCES, EPERM, a read-only volume): reported at once as
  `unsafe_path {path, rule: no_permission}`, AppliedSeq moves on, full rescans try again. The router or the link
  (`unavailable`, `rate_limited`, `platform_quota_exceeded`, a request out of time): the round ends and comes again
  after its backoff or the router's `retryAfterMs`. Anything else, such as a chunk the router does not have: tried
  again after `gitLockRetryMs` doubled with every failure, and after the fifth failure reported like the first kind
  (`blob_missing`, `write_failed`). A full disk: the version waits and holds AppliedSeq, the status carries
  `insufficient_storage` and one `unsafe_path {rule: disk_full, path, count}` per space, and the router is asked
  again only when the disk has room for the file, after one `fullRescanIntervalS`, at the owner's rescan, or for a
  newer version; meanwhile the rest of the round goes on. When a full scan fetched a version from the index and it
  waits, and the feed brings the same version later, the waiting copy holds AppliedSeq from then on and the pull is
  done, not failed (else it read the same page again after every backoff while the disk stayed full). The reported
  changes are kept with the sync state, so a restart neither hides them nor ends their tries. A retry that ends early
  keeps every change it did not get to.
  **Deviation:** state.md §8.1 and D-137 before this decision. A failed download, or a failed read ahead of a `.git`
  ref, `packed-refs`, index or `.git` file, waited `gitLockRetryMs` and was fetched again, for ever, holding AppliedSeq; a full disk failed every round, which fetched the same chunks again
  after its backoff and uploaded nothing; `platform_quota_exceeded` on a batch read was not an answer that ends a
  round; a retry of several waiting changes that met a router that was away kept the first and forgot the rest, and
  AppliedSeq passed them (found while writing the tests). Why: every request is one Durable Object request, and the
  Free plan has 100,000 a day for the whole deployment. One stuck file cost 43,200 a day and a full disk more; past
  the limit the router fails for every device until 00:00 UTC. A held AppliedSeq also failed every move to that
  device with `sync_timeout`, and named no file. Cost: a device can run a session without a file it reported (the
  warning names it). A file left to the full rescans arrives up to `fullRescanIntervalS` after its cause is gone,
  unless the owner runs `lunafold sync rescan`; on a disk with a user quota a freed quota is noticed after at most
  that long. A remote delete the disk refuses still waits and is tried every `gitLockRetryMs`: it asks the router
  nothing. No new warning code: the schema's list is closed, so the rule travels in `details`. Source: state.md
  §8.1; files-api.md §3.2, §5.
- **D-322 The blob uploads of a commit have no time limit together.** The file sync gives the missing check its
  2 minutes and runs the puts under the sync round's context, where each request has the no-progress limit of D-99.
  An upload request that keeps failing is given up 2 minutes after its first failed attempt, so a router that is
  away still ends the round. An upload that took longer than `blobRecheckAfterMs` by the wall clock runs the
  missing check again, and stores what the router no longer has, before the commit. **Deviation:** none in the
  text: D-99 ruled out an overall timeout and state.md §2.2 had the re-check; the code put the check and every put
  of a batch under one 2 minute limit and never checked again. Why: on an uplink of about 1 Mbit per second none of
  the 4 parallel puts of 4 MiB ends in 2 minutes, the router stores nothing of a request that was cut, and the
  round started the same pieces again, for ever; on any link an upload of more than 2 minutes landed in pieces
  across rounds while the status read `error` (reliability audit, gap 34 and U11). Cost: a background round now
  lasts as long as its upload; until it ends, that folder pulls nothing and a flush waits for it (before, 2 minutes
  at most). A retry round still gives way to a flush, as before, and the chunks it stored are not sent again. The
  first failed attempt of a put starts a limit that a later slow attempt does not extend. Source: files-api.md §1,
  §5; state.md §2.2.
- **D-323 A device flushes the folders it changed before it saves its records.** Before the file sync saves its
  database and before the agent state sync saves its state file, every folder whose entries the device changed since
  the last save (a file renamed into place, an entry removed, a folder made) is forced to disk with `fsync` on the
  directory, once per folder. **Deviation:** state.md §5.4 before this decision named the temp file and the rename
  only; the code forced the temp file and the database to disk and never a folder (the function for it had no
  caller). Why: on a journaling file system a forced write of one file does not force a younger rename of another.
  After a power cut the saved record could say "seen here at the new version" while the folder still held the old
  file or none; the first scan then committed the old bytes, or a delete, with a fresh base, and the router took
  it for every device. A remote delete applied just before the cut came back the same way (reliability audit, gap
  15). Cost: one more `fsync` per changed folder and save (not per file); it does not prove the disk state after a
  real power cut, which only the release test on a real server can show (audit U2), and on macOS `fsync` does not
  empty the drive's own cache, as for the database. Source: state.md §5.4.
- **D-324 The file sync and the agent state sync log into the device's log.** `SyncDeps` and `AgentDeps` carry a
  `Logger`; the runtime passes its own with `component` `sync` and `agentstate`. The file sync logs as before (a
  failed round with its namespace and the wait before the next, a full disk, a remote change it could not write, a
  state it could not save); the agent state sync logs one line when a pass starts to fail or fails for another
  reason, then at most one a minute, not one per pass. The file sync's lines name file paths, which a device's log
  may hold only at `debug` (machine.md §1.8, SEC-24): the runtime's logger drops the path attributes (`path`,
  `root`, `cwd`, `mount`, `dir`, `file`) from the lines of both components at `info` and above and writes an error
  as its operation and cause, or its code. The same on laptops, whose log goes into bug reports. **Deviation:** none
  in the contracts; architecture.md §5.3 listed no logger, the syncer was built with a discard handler and the
  agent state sync had none. Why: a sync
  database that cannot be saved left the status at `idle` and no trace, and the one log file a bug report carries
  (plan item 7) held nothing from sync (reliability audit, gap 47). Cost: more lines in `logs/daemon.log` while the
  router is away (one per failed round of each folder: a few in its first minute as the backoff grows, then one
  every `reconnectMaxMs`); a line at `warn` says
  what failed and why, not for which file: the file is in the warning the status carries, or in the log at
  `debug`. Source: architecture.md §5.3; config.md §1; machine.md §1.8.

## 34. Folder deletes (2026-12-19)

Inputs: the reliability audit of 2026-12-19, gaps 14 and 37 (two ends of one race). One device deletes a folder
while another has just added a file inside it. Sent as one recursive delete, the folder's base was the only thing
checked, so the new file was deleted on every device and nobody was told. Sent entry by entry, which a device does
whenever it is behind the feed, the router refused the commit for good. Tests: `router/test/folder-delete.test.ts`,
`app/internal/sync/folder_delete_sync_test.go`, `e2e/chaos/folders.test.ts`.

- **D-327 A folder delete removes what its writer saw.** A `delete` with `recursive: true` may carry `seenSeq`, the
  namespace seq its writer had applied: a device's feed position, or for the web page the `asOfSeq` of the listing
  the owner deleted from. The router removes the entries of the subtree whose `version` is at most `seenSeq` and
  leaves the entries written after it, with every directory above them up to the deleted path. The commit is
  applied and its result names what stayed (`kept: {count, paths}`, the first 20 paths; `entry` is the directory).
  A held delete keeps its `seenSeq`, so what was written into the folder while it waited stays when the owner
  confirms. A device sends `seenSeq` with every folder it folds into one recursive delete. Its feed position
  covers every change it read, so it does not fold a folder above a remote change that it read and that is not
  on its disk: one that waits to be applied, one that waits for review on a laptop, or one its disk refused
  (`unsafe_path`). Such a folder goes entry by entry (D-328) and stays with what the device never had. Nor does
  it fold a folder with a record newer than its feed position (a version taken from the index or from a conflict
  whose commit the pull has not read): the router would keep that entry, which the device had and the owner
  deleted, and bring it back; entry by entry, each delete names its own version.
  **Deviation:** state.md §4.1 and §9 before this decision (a recursive delete removed the whole subtree as it was
  when the commit was applied, also a held one confirmed days later). Why: a directory's version does not change
  when its children change, so the base said nothing about what was inside; the window ran from the deleting
  side's pull to its commit, and for a held delete to the owner's confirmation. Cost: a folder can stay behind
  with only the new entries in it, and the owner deletes it again; a recursive delete without `seenSeq` (WebDAV
  under its own guard, the reject of a held directory, clients from before this decision, the web page until it
  sends the field) behaves as before; inside `.git`, a newer remote version that a device left unwritten beside
  its own changed file (§12.3) counts as seen; so does a remote entry its disk refused once a daemon restart has
  dropped the `unsafe_path` warning, the only place the device remembers it. Source: state.md §4.1, §4.3, §9;
  files-api.md §7.2, §8.8.
- **D-328 A folder's entries and the folder itself may be deleted as separate changes of one commit.** In the
  overlap rule of state.md §4.1 a `delete` covers its subtree only with `recursive: true`. Changes are staged in
  request order, so a directory whose entries the same commit deleted is empty, and a directory that still holds
  an entry the writer did not name answers `409 dir_not_empty`. **Deviation:** none from the text of state.md
  §4.1, which said "recursive subtrees"; the router and the reference code (`contracts/ts/src/files-service.ts`)
  treated every delete as recursive and answered `422 invalid_request`, which no device retries, so the commit
  and every other change in it stayed unsent. Why: this is the form a device sends when it is behind the feed (a
  paused machine that still uploads always is), when a folder holds an entry the device does not keep on disk,
  and above `commitMaxAffectedEntries`. The Go fake (`app/internal/contract/fakes`) now makes the same check, so
  device tests see what the router answers. A device that meets a router from before this decision (`422
  invalid_request`, reason `overlapping_changes`) sends the commit again without the directory deletes that have
  other changes below them and deletes those directories by themselves in a later round (the git-lock retry tick),
  so the rest of the commit is not held (`TestSyncFolderDeleteOnAnOlderRouter`); such a router still takes a
  recursive delete's whole subtree, as it ignores `seenSeq`. Cost: `409 dir_not_empty` names one directory, so each
  directory that holds an entry the writer did not name costs the device one more attempt; when more than the eight
  attempts of one commit are needed (a device behind the feed deletes a tree with new entries in many subfolders),
  the rest of that commit waits for a later scan of its folders, after the pull that brings those entries (the
  watcher sees what that pull writes; without a watcher, the full rescan). A device whose own count holds a delete
  sends the directory deletes above it after the owner's decision; when the router holds a commit of this form by
  its count and the directory gets a new entry while it waits, the confirmation fails (`409 dir_not_empty`, guard
  `failed`) and the device restores the files it deleted, as when a base moved (state.md §9); the owner deletes
  them again. Source: state.md §4.1, §4.2.
- **D-329 A device tells the owner when a delete did not remove everything, which entries and why.** Warning
  `delete_kept {path, kept, count, reason}`: raised when the router's result names kept entries, when the router
  answers `409 dir_not_empty` for a folder the device deleted, when the delete of one entry outside `.git` lost to
  a newer version (reason `changed`), and when a folder whose held delete the owner confirmed is still there after
  the device pulled the confirming commit. The message, which is what the status page shows, names the folder, up
  to five of the entries and why: another device wrote them and this device had not received them (reason
  `newer`), or this device does not sync them, being ignored or never synced there, waiting for review or refused
  by its disk (reason `not_synced`, the message then names both groups). After `dir_not_empty` and a confirmed
  hold the device names the entries once its next pull is through: what another device added is unknown to it
  before. Entries the owner deleted there whose deletes are still to go, and the owner's own files put back
  after the delete, are not listed. The folder or the entry is materialized again; the warning goes when a later
  delete of the path goes through or the path is gone everywhere. One answer of the router gives at most 20
  warnings with reason `changed`, the 20th naming the rest: an answer may name up to `commitMaxChanges` deletes
  that lost, and the router drops a `device.status` over 256 KiB (`TestSyncLostDeletesAreWarnedWithinALimit`). `lunafold sync confirm` prints a line per folder
  the confirmed delete left, with the entries its `kept` names. Why: before, a delete that the router did not
  take came back on the disk without a word, and the page shows only a warning's message. Cost: the warning lives
  in the device's memory, like `lease_lost_edits`, so a daemon restart drops it. Source: state.md §4.1;
  files-api.md §3.2.
- **D-330 The directory listing names the seq it was read at.** `GET /v1/ns/{ns}/entries` answers `asOfSeq`, the
  namespace head. Why: the web page deletes a folder from a listing the owner may have looked at for minutes, and
  needs a seq to send as `seenSeq` (D-327); only the root listing carried one, as the root's `version`. Cost:
  none; older routers leave the field out, and the page then sends no `seenSeq`. Source: files-api.md §7.2.
- **D-331 A folder delete that was applied in part or refused does not touch what the owner did meanwhile.** After
  a folded delete whose result names kept entries, a device forgets the files and symlinks it knew below the
  folder, as after a delete that took everything, and looks up only the folders again. What stayed arrives through
  the feed as the other writer's change. After `409 dir_not_empty` it takes back the folder only: the deletes of
  the entries it named are sent again and stay deletes. **Deviation:** none; this fixes what a device does with the
  two answers of D-327 and D-328. Why: (1) a file the owner put back on the disk while the delete was on its way
  (an undo in the file manager returns the same files) still matches the record the device kept of it, so the
  device's own delete, read back from the feed, would remove it from the disk. Without a record it is a new local
  file and is uploaded again, as after a full delete. (2) If the device marked every entry of a refused folder
  for download, a commit that failed right after `dir_not_empty` (the router away, its daily budget spent) would
  fetch back the files the owner had deleted. Tests: `TestSyncFolderDeleteTakenBackKeepsTheLocalFiles`,
  `TestSyncFolderDeleteRefusedKeepsItsOtherDeletes`. Cost: a file that is on the disk again while the router kept
  a newer version of it becomes a conflict copy; an entry whose delete waits outside the refused commit (behind a
  lock, or in a later commit of the same round) is still fetched back with the folder. Source: state.md §4.1.

## 35. An own server's first init (2026-12-20)

Inputs: the own-server box test (machine/test/imagetest/ownserver_test.go, sh machine/test/run.sh --own-server) and its
review (2026-12-19): a first `init` installs the machine before the laptop's daemon says hello, the default user of the
big clouds' images cannot install, and setup said "Own machine installed." without asking the router.

- **D-337 File sync moves with a machine's space folders.** When a `welcome` moves a space's folder on a machine that
  has started file sync (the laptop's paths arriving after set-up, as after every first `init`; a space renamed, added
  or removed), the runner accepts it and moves first, with the old paths still in effect: it releases each session
  it holds in a moved or removed space as at a handoff (continuation reason `agent_restarted`, a running turn cut and
  continued at the next grant), waits for a `session.create` that has read the old folder until its session is
  registered and releases that one too without running its prompt (back to the queue), and commits what is still
  pending in those spaces from the old folders. Then it puts the new paths into effect, stops file sync and starts it
  again on the new folders, and reconnects so that its hello carries them. `Syncer.Start` works again after `Stop`; a
  space whose root changed is materialized from the index, and its applied seq is 0 until then, so a new holder's A2
  waits for the files. Grants and creates that arrive during the move wait for it; a create reads its folder only once
  the agent software is there. A machine's A2 does not use a local transcript whose session began in a cwd that is
  in no space's current folder: it materializes the committed one for the current folder and moves the old copy to
  `displaced/` (state.md §13.3), for every session the machine ran in an old folder, whether it held the session at
  the move or not (an idle session's lease goes back after `leaseIdleReleaseMs`), and also after a restart with the
  new paths. On a machine
  that move crosses filesystems (the agent's config dir is in the container, `displaced/` on the `/data` volume), so
  A2 copies the file there and then removes it, where a rename failed for every second copy before. When file sync
  cannot start again the runner stops as at a shutdown and exits with an error, so that the provider starts it again
  with the new paths.
  **Deviation:** stream.md §4.1 and machine.md §1.3 named only the reconnect, the runner put the new paths into
  effect at once, and the `Syncer` seam refused a second `Start`: the restart always failed, after which the machine
  synced nothing for good while it looked healthy, an agent that ran on wrote in a folder nothing synced, and a
  transcript laid out for the old folder could not be resumed from the new one. Why: the owner's files must reach
  every device; a restart of the process would also have worked but leaves a running agent's later files behind and
  costs a cold start. Cost: a session that runs when its folder moves is cut once and goes on at its next grant; a
  transcript the release could not commit is set aside all the same, so that session goes on from what was committed
  and the newer copy stays in `displaced/` on the machine; a change that cannot be committed within
  `handoffSyncStallMs` stays in the old folder and is logged, not synced; a create not registered within
  `revokeDeadlineMs` of the move goes on in the old folder (logged); the agent's `HOME` keeps its path until the
  runner's next start. Source: stream.md §4.1; machine.md §1.3; modes.md §5.5; state.md §9, §13.3; architecture.md
  §5.3; app/internal/sync/syncer.go, root.go; app/internal/runtime/node/run.go; app/internal/runtime/runner/runner.go,
  serve.go; app/internal/runtime/engine/handoff.go, create.go; app/internal/agentstate/api.go.
- **D-338 install.sh runs docker with sudo for a user outside the docker group.** When the daemon refuses the user,
  install.sh runs every docker command with `sudo -n` (no terminal, as in setup's SSH stream) or `sudo` (at a terminal,
  where sudo may ask for the password), says so, and prints the logs command with `sudo`; it never adds the user to
  the `docker` group. When neither works it writes nothing and says what to do; a daemon that does not answer at all
  gets "start it". **Deviation:** machine.md §6 named no sudo, and install.sh stopped with "is it running, and are you
  in the docker group?". Why: that user (ubuntu, ec2-user, azureuser, opc, admin) is what AWS, Google Cloud, Azure and
  Oracle hand over, with sudo and without the docker group; the group would make the user root on the host for every
  program the user runs (machine.md §6, machines-design.md 4.5). Cost: with sudo at a terminal the owner may type a
  password; `docker` itself still needs sudo afterwards on that host. Source: machine.md §6; deploy/install.sh.
- **D-339 Setup says the own machine is installed only once the router shows it online.** After an install or an
  update setup asks `GET /v1/machine` every 2 s (with the run's admin token, else through `lunafold machine status
  --json`) for at most `setupOwnMachineOnlineMs` (2 minutes; config.md §9). A runner the install replaced counts as
  online for `wsCloseGraceMs` after it left, so after an update, or an install while a runner was online, only a
  `ready` once that grace has passed counts. Then setup prints "Own machine installed and online." (or "updated to ...
  and online.") and records `own.onlineAt`; otherwise it says what the router shows and the one thing to do (read
  the last lines of `docker logs lunafold-machine` on the server; for a pasted line that left no machine: fix what it
  said and run it again), goes on with its other steps, and its next run looks again. **Deviation:** machine.md §6
  and setup printed success after `ssh` or the owner's Enter returned. Why: a server that cannot reach the router, or
  a pasted line that failed, was reported as installed, and the cause was only in `docker logs` on the server. Cost:
  every install and update waits until the machine is online, at least `wsCloseGraceMs` for an update; a machine
  that never comes online costs 2 minutes of the run; on a deployment where another server still runs the machine,
  that server's runner can be taken for the new one. Source: machine.md §6; config.md §9;
  setup/src/steps/own-machine.ts, io/router-client.ts, io/tools.ts.
- **D-340 Two plain answers at the own machine's install.** Setup tells ssh's own failure (exit 255: no connection,
  no login) from the installer's: "Could not connect to HOST over SSH (ssh exit 255)." with the hint to check `ssh
  HOST true`, where it said "Installing on HOST failed (exit 255)."; install.sh turns the terminal's echo off before
  it prints the credential question, so a credential typed at once is never shown. Why: a stranger read a login
  problem as a broken installer, and a fast typist saw the secret on the screen. Cost: none. Source: machine.md §6;
  setup/src/steps/own-machine.ts; deploy/install.sh.

## 36. The website on React, Tailwind CSS and shadcn/ui (2026-12-19)

Inputs: the owner's request of 2026-12-19 for a pretty, responsive website (phone, tablet and laptop) built with
shadcn/ui, in the look of the landing page.

- **D-142 The website moves from Preact with hand-written CSS to React, Tailwind CSS and shadcn/ui.** `router/web`
  is built on React 19, Tailwind CSS 4 and shadcn/ui (style new-york, lucide icons, Radix primitives), whose
  components are source files under `src/components/ui`. `src/index.css` holds the theme: light and dark on the
  brand's colors (violet `#6b4bd8` as primary, night `#0c0919` as the dark background), following the page's own
  theme switch. Every screen is built from these components; `src/styles.css` keeps only the page's base, the marks
  of remote text and the spinner. What the page does, its routes and auth.md §9 stay: no remote
  font, script or style, and the page sets no cookie (the write of shadcn's sidebar cookie is removed). Why: the
  owner asked for shadcn/ui, and it supports React with Tailwind CSS, not Preact. **Deviation:** DESIGN §9 "Stack:
  Preact + Vite + TypeScript (or equally small)". Cost: the code loaded at start-up grows from 87.9 KB to 158.5 KB
  gzip (React 60.8 KB; Tailwind's and the components' CSS 9.8 KB), and the 17 components add up to 77 KB more once
  the new screens load them. The start-up budget of `scripts/check-build.mjs` was B2's own number (no contract and
  no Cloudflare limit sets one; it keeps CodeMirror and SheetJS out of the start): it goes from 110 KB to at most
  250 KB once the new screens load the components (the app shell and the chat do: 224 KB, all of it loaded at start
  until the shell became one layout for every width). Since then the start-up is the shell, sign-in and the list
  of sessions (130 KB when it was split; 152.8 KB with every screen redone), and the chat, the sidebar, an open
  document and every other screen are downloaded when they first show; the budget holds for the start-up and for
  the start-up with the chat and the sidebar, the heaviest ordinary first screen. Tailwind CSS 4 is made
  for Safari 16.4, Chrome 111 and Firefox 128 or newer. An error thrown while a screen renders would clear the page
  until a reload (React removes the whole tree; Preact left the last screen standing): every part of the page
  keeps such an error to itself (`src/ui/shell/ScreenBoundary.tsx`), so the rest goes on working: sign-in, setup
  and approve, the sidebar, the screen, the tabs, an open document, the toasts, the dialogs and the passkey
  sheet. Source: docs/build/B2.md "Framework choice";
  router/web/components.json, src/index.css, scripts/check-build.mjs.

## 37. Explicit modes and folder trust for Claude (2026-12-20)

Inputs: anyagent-easy-design 5.3 "Permission questions" (rule D-486) and 5.4 "Folder trust" (rule D-487), the Claude
profile's modes there (phone default `default`; list `default`, `acceptEdits`, `plan`), a reading of the pinned
adapter (claude-agent-acp 0.118.1: `dist/session-mode.js`, `dist/v1/acp-agent.js`, `dist/permissions/`,
`dist/plugin-command.js`), Claude Code's pages (permissions.md "What runs before you trust a folder",
permission-modes.md, settings.md, hooks.md, mcp.md, skills.md, sub-agents.md, worktrees.md, memory.md, fetched
2026-12-20), and three reviews of the first version (security, the repository's rules, smart and silent). The owner's
rule: smart and silent. Lunafold never answers a permission question for the owner.

- **D-341 A session from the web always starts in a mode that asks.** From D-486 (design 5.3 points 2 and 6).
  `POST /v1/sessions` with no `agentModeId` stores and sends `DEFAULT_SESSION_MODE` (`default`: Claude asks before it
  edits a file or runs a command), so `session.create` always names a mode; the field stays `string|null`, and a
  device takes `null`, from an older router, as `default`. The device always sends `session/set_mode` after
  `session/new` and keeps the mode as the lease's. The New session sheet offers no "Agent default"; it starts on the
  mode the owner started his last session in on that browser, at first Ask before edits. Why: with no mode the
  adapter starts in Auto, where a model approves actions, wherever the model offers it, or in the
  `permissions.defaultMode` of a settings file, a repository's `.claude/settings.json` included, which can name
  `bypassPermissions`. Cost: one more `session/set_mode` per new session. **Deviation:** stream.md §5 "null = the
  agent's default". Source: stream.md §5; files-api.md §10.3; agents.md §2.4, §3.2; adapter `session-mode.js` (start
  mode), `acp-agent.js` (`permissions.defaultMode`); router/src/control/routes-sessions.ts;
  router/web/src/ui/sessions/NewSessionSheet.tsx. **Superseded in part by D-377:** the sheet starts on the default the
  owner set, in every browser.
- **D-342 Every device checks its list, a machine too, and no list holds a mode in which a model or nothing
  answers.** From D-486 (design 5.3 points 4, 5 and 10). A machine's list is `DEFAULT_REMOTE_SESSION_MODES`;
  `default` is on every list; `NEVER_REMOTE_SESSION_MODES` (`auto`, `bypassPermissions`, `dontAsk`) are on none: the
  router refuses them at create and at a change (`422 invalid_request {field: "agentModeId", reason: "not_allowed"}`,
  before `not_offered`), every device refuses them (`mode_not_allowed`), and a laptop drops them from
  `remoteSessionModes` with no warning and adds `default` when it is missing. The device leaves the options into a
  mode outside its list out of a question (`exit-plan-auto`, `exit-plan-bypass`; "allow all edits" of an edit question
  where it does not take `acceptEdits`) and refuses an answer that names one. In their place the plan-exit question
  offers "Yes, and accept edits": the agent gets its own "Yes", then the runner sets Accept edits. It answers nothing
  itself, so the owner picks. A conformance test checks that the default is on the list and asks, and that no list or
  default holds one of the three. Why: a machine took `auto` and `bypassPermissions` from the web with no check and
  no step-up, and the plan-exit question led into them on every device with one tap. Cost: a laptop list that names
  one of the three loses it. A change that offers one of the three by choice widens `modeAllowed` on the router and on
  the device, only for the sessions the owner picked it for. **Deviation:** modes.md §6 "The
  machine has no such list"; supersedes D-143 in part (its point 3: a laptop's list only). Source: modes.md §6;
  config.md §1; files-api.md §10.3, §10.9; agents.md §2.4; adapter `permissions/options/tools.js` and
  `permissions/effects.js`; app/internal/runtime/engine/handlers.go, turns.go `offered`. **Superseded in part by D-370
  and D-374:** Auto mode and Bypass permissions are taken for a session the owner picked them for, once he gave his yes.
- **D-343 After every resume the device puts the session into its mode before any prompt.** From D-486 (design 5.3
  point 3). After `session/resume` (a grant, a handoff, an agent started again after a crash) the wanted mode is the
  lease's pick; else the mode the agent reports, when the device takes it; else the mode the router knew, when this
  device ran the session last; else, on a machine, Accept edits when the last prompt ran in Auto or Bypass
  permissions; else `default`. An agent that reports another mode, or none, gets `session/set_mode`, and a set to a mode
  other than the lease's is recorded as a canonical `current_mode_update`. A failed set, asked twice, stops that agent
  with `resume_failed`: the session stops with an error and Retry, and no prompt runs in another mode. An agent that
  goes by itself to a mode the device does not take is put back. A session that ran in Auto in a terminal and went on
  in Accept edits on a machine opens in Auto again in that terminal (`claude --permission-mode auto -r`). Lunafold never
  calls `session/load` (D-20), so the rule covers `session/resume`. Why: the adapter resumes in the mode of the
  transcript's last reply, so a chat last used in Auto or Bypass permissions in a terminal came back in it on the
  device the phone uses. Accept edits on a machine: Claude Code starts terminals in Auto, where edits need no question
  either, so a closed lid goes on working and commands ask; a laptop keeps Ask before edits, since an allow needs the
  passkey there. Cost: one `session/set_mode` on such a resume, and a session whose mode cannot be set does not
  start. **Deviation:** D-143 point 5, "not for the mode a session resumes or starts in by itself", for the modes
  outside a device's list. Source: agents.md §2.4, §3.2; stream.md §8.4; adapter `session-mode.js` (resume mode);
  permission-modes.md; app/internal/runtime/engine/mode.go `ensureMode`, `fallbackMode`. **Superseded in part by D-374
  and D-376:** the owner's pick of Auto mode or Bypass permissions, which the grant names, comes first, and a terminal
  opens in Auto again on the word of this device's own hooks, not of the transcript.
- **D-344 A folder's own commands wait for one passkey tap before the first web session there.** From D-487 (design
  5.4 points 1 and 4). Before an agent starts, the device lists, by group, name and digest, what the session folder's
  own files can make Claude run, or do without asking, in an SDK session: the hooks, `env` keys, helper commands and
  plugins of its settings files, `autoMemoryDirectory`, the allow rules of a `settings.local.json`, the servers of
  every `.mcp.json` up to `/`, skills and commands whose front matter has `hooks` or `allowed-tools`, and subagents
  with a `permissionMode` of their own (agents.md §3.9). A list that nobody trusted answers `session.create_failed
  {trust_required}`; the request waits as `paused(trust_needed)` with a card of names and counts, never values or
  digests, and `POST /v1/session-requests/{id}/trust` with a step-up within `stepUpMaxAgeMs` records the items and
  sends the create again with their digests. The tap names the list it was shown for (`listedAt`). Without trust nothing
  starts there from the web: no smaller start with `settingSources: ["user"]`, which would also drop the project's
  `CLAUDE.md` and skills (design 5.4 point 4). Why: an SDK session runs all of that with no question, so a pulled
  commit or another session's edit ran commands from the phone unasked. Cost: one tap per folder that lists something, a
  route, a table `folder_trust`, an error code, a paused reason, the optional fields `trust` of `session.create`,
  `lease.granted`, the registration, `SessionRequest` and `SessionDetail`, and the limits `trust*` of config.md §9. A
  script that a listed command names is not compared, only the command. **Deviation:** design 5.4's list (`hooks`,
  `env`, `apiKeyHelper`, `.mcp.json`, a skill's hooks and `allowed-tools`) grows as above; its "per linked project"
  record is per session folder, since today's code has no project list. Source: Claude Code permissions.md, hooks.md
  (SDK sessions treat the folder as trusted), memory.md, sub-agents.md; adapter `acp-agent.js` (`settingSources:
  ["user", "project", "local"]`); agents.md §3.9; files-api.md §10.3; app/internal/agents/claude/trust.go;
  router/src/control/trust.ts.
- **D-345 What Lunafold can decide about trust stays silent.** From D-487 (design 5.4 points 2 and 3). No card for a
  folder that lists nothing, for a change that only removes, for what a record of another folder of the space holds
  already, on a laptop where Claude Code trusts the folder (`projects[<repository root or
  folder>].hasTrustDialogAccepted`), or for a machine's first start in a folder Claude trusts on the laptop (the synced
  flag counts while no record exists). What Claude Code uses only once it trusts a folder is listed only where it does,
  and what runs nothing not at all: an `env` limit, a terminal's status line. A laptop sends its list of each
  folder Claude trusts there with its registrations, so the record follows the owner's own edits and a machine asks
  only about what a machine or the web changed; an allow rule that his own "don't ask again" wrote never asks. The card
  names only what is new. A cut reply that moves never waits, since its files ran with it: the holder shows one grey
  line, once per change. The question outlives its sheet: it opens by itself when the sheet was closed during the
  start, and waits in the list of what needs an answer. The tap raises no warning. Why: the owner's rule "smart and
  silent", and a card for nothing that can run would teach the owner to tap without reading. Cost: on a laptop that
  Claude trusts, a pulled hook runs from the phone as it would in the terminal, and its list covers a machine too; a
  reply that moves runs a changed hook with one line. **Deviation:** design 5.4 point 3 asks again on every changed
  hash; here not on a laptop that Claude trusts, nor for a removal. Source: agents.md §3.9 items 3 to 5; files-api.md §10.3; stream.md §6, §8.4; router/web/src/state/trustCard.ts.
  **Superseded in part by D-375 and D-379:** a reply that was cut for another agent, not by a move, waits; and a session
  in Auto mode asks for the folder's instruction files too.
- **D-346 The device enforces folder trust; the router checks the passkey.** From D-487 point 1 and auth.md §4.4. The
  device computes the list on its own disk, the files that run, and on a laptop reads Claude's own trust from a file
  the router never writes there. The router alone verifies the step-up, as for every step-up today. A router someone
  took over can still send a record that names the device's digests, as it can already change the files a session runs;
  the tap stops a stolen web session without the passkey and a repository or a session that adds commands. Lunafold's
  tap never writes `hasTrustDialogAccepted`, which would switch on what waits for Claude's own trust; only the config
  sync copies the laptop's own flag to a machine (state.md §14.2). A device older than this change ignores `trust` and
  starts as before. A router older than it marks a `trust_required` request as failed and never answers
  `session.trust_needed` with a result: a newer device then starts no web session in a folder that lists something, and
  says why. Setup updates the router and the devices together. Why: the device runs the files and holds no passkey key
  or verifier. Cost: those residual risks, until laptops pin the owner's passkey keys and verify an assertion over
  (space, folder, kind, digests), a later step. Source: auth.md §4.4; agents.md §3.9 item 6; stream.md §5;
  router/src/control/routes-sessions.ts `trustFolder`; app/internal/runtime/engine/create.go, trust.go.
- **D-347 Auto and Bypass permissions are off inside every agent that Lunafold starts.** From D-486 (design 5.3 points
  4 and 10). `session/new` and `session/resume` carry `_meta` with `allowDangerouslySkipPermissions: false` and the
  settings `disableAutoMode` and `disableBypassPermissionsMode` (agents.md §2.4). Why: a check of mode names is not
  enough. In Plan mode Claude Code sends shell commands and web fetches to Auto's model wherever Auto is available; a
  repository's subagent file can name `permissionMode: auto`; a resumed turn that Claude Code goes on with by itself
  runs in the transcript's mode before any `session/set_mode` arrives; a hook can switch the mode. Cost: in Plan mode
  commands that are not read-only ask the owner; the adapter still names Auto among its modes, and the page offers only
  its own list. Auto and Bypass permissions by choice leave the keys out for the sessions the owner picked them for.
  Source: permission-modes.md; sub-agents.md; the Agent SDK's permissions page; adapter `acp-agent.js` (`settings`,
  `allowDangerouslySkipPermissions`); app/internal/agents/claude/adapter.go `sessionMeta`. **Superseded in part by
  D-375:** an agent is opened for the owner's pick.
- **D-348 A prompt to a session at rest waits for trust as a new session does.** From D-487 (design 5.4 points 1 and
  3). A `lease.granted` whose continuation is not needed passes the gate of D-344 before its agent starts: a folder that
  lists something nobody trusted makes the device send `session.trust_needed` and release; the session waits as
  `paused(trust_needed)` with its prompt, the chat asks as the card does, and `POST /v1/sessions/{id}/trust` goes on. A
  new prompt, or another device that would run the session, lists the folder again. Why: a holder gives an idle session
  back after `leaseIdleReleaseMs`, so nearly every prompt starts a new agent on the files as they are now; a pulled
  hook ran first and one line followed. "The session already runs with those files" holds for a reply that was cut. Cost:
  a message, a route, one listing per grant (0.15 s for 100,000 files); hooks and servers that change while an agent
  runs count at its next start. **Deviation:** design 5.4 point 3 "A handoff never asks", for a grant that continues no
  reply. Source: Claude Code settings.md (a running session takes edited settings); stream.md §5; modes.md §3.2, §4;
  handoff.md §2.2 A5; app/internal/runtime/engine/handoff.go `acquire`; router/src/control/sessions/device.ts
  `onTrustNeeded`. **Widened by D-375:** a reply that was cut for another agent (`agent_restarted`), as by the owner's
  pick at a question, passes the gate too. What the reply itself brought, as by an allowed `git checkout`, ran in no
  agent yet.
- **D-349 What a machine lists never counts on a laptop, and a digest names its folder.** From D-487 point 3. The
  router keeps the records per kind of device that made the list, and takes a list only from the tap, from the
  registration of the request that the device holds, and from a laptop whose agent trusts the folder. A laptop gets
  only what laptops listed; a machine gets both. The digest covers the folder of the file, relative to the space's
  folder, so a record counts in the whole space and the same file elsewhere is another item; a worktree's folder is its
  main checkout's. Why: a machine someone took over could write the digests that a laptop honours, under any name; a
  nested clone with the same hook was covered by its parent's record; and the top folder of a workspace asked again for
  every skill of a folder below that was trusted already. Cost: a folder the owner trusted for a server asks once more
  on a laptop where Claude does not trust it; records only grow, so an item that was removed and comes back unchanged
  asks nothing. Source: files-api.md §10.3; stream.md §7.5; router/src/control/trust.ts; app/internal/contract/trust.go
  `TrustDigest`.
- **D-350 A prompt that changes plugins needs the passkey.** From D-486 (design 5.3 point 5). A prompt that is one text
  block starting with `/plugin`, `/plugins` or `/marketplace`, in `POST /v1/sessions` and `POST
  /v1/sessions/{id}/prompt`, needs a step-up within `stepUpMaxAgeMs` from a web session, on every device, since a queued
  prompt can move. Why: the adapter runs those itself, installs what they name and loads it into the session, and a
  plugin's hooks run without a question: an unlocked phone was enough to run code. Cost: the passkey also for `/plugin
  list`; the router alone checks it, as every step-up. Source: adapter `plugin-command.js`, `adapter-command.js`;
  files-api.md §10.6; auth.md §4.4; router/src/control/routes-sessions.ts `guardSetup`. **Widened (2026-12-21):** also
  `/config`, `/settings`, `/auto-mode-setup` and `/import`, in any text block of the prompt, since the adapter reads a
  command in the last one. Claude Code runs them with no question, and they change what later runs unasked: the mode of
  the owner's next terminals, the rules of Auto mode's second model, MCP servers taken over from another tool. Source:
  Claude Code commands.md, auto-mode-config.md.

## 38. Hub cleanup of released pieces (2026-12-20)

Inputs: the sizes of 30 days of sessions on one heavy Claude Code user's Mac: a median of 883 transcript versions a
day, each with a new last piece of up to 4 MiB, 1.9 GB a day. Tests: `router/test/blob-gc.test.ts` has one case for
each rule and each race, and `router/test/blob-gc-heavy.test.ts` runs ten such days. The times below were measured on
an Apple M4 Pro.

- **D-351 GC takes what history released at its next run, and a touch keeps what a writer met.** A blob that a commit
  named after its upload, and that only versions beyond the newest `historyMaxVersionsPerPath` still name, has no grace
  from its upload any more. It goes at the next run, unless a writer touched it in the last `gcGraceDays` (7 days). An
  upload that no commit named since keeps its 7 days, also when a released version of before that upload holds the same
  bytes. A writer that meets a stored blob touches it when its last touch is older than `blobTouchAfterDays` (3 days),
  whatever its upload time, so the blob stays at least 4 days more, past the 3 days in which the writer commits or
  checks again. A blob counts as stored only once the Worker's report of it is recorded: a report that fails now fails
  the request, whether it met the blob or stored it (a deletion on its way can still take new bytes, and only the report
  tells), and a blob that GC took between the Worker's look and the report counts as missing (an upload answers `503
  unavailable` and is sent again). A purge keeps its rule: no grace, touched or not. The images of a
  prompt whose turn runs stay too: no event names them yet. After an update of the router the grace of every upload
  holds for another `blobRecheckAfterMs`, because the version before left no touch for a writer that met a young blob.
  **Deviation:** DESIGN §4 ("Blob GC ... after retention + grace"); state.md §2.2 and §7.4 before this decision (every
  upload stayed 7 days, needed or not; a touch was written 6 days after the upload or the last touch; a failed report
  was only logged; an age lock on the bucket was named as a possible safety net). Why: a transcript uploads its last
  piece again with every version, history lets the piece go after 500 newer versions, within a day, and the 7 days then
  held about 13 GB of pieces that nobody could reach, more than R2's free 10 GB. Ten such days on the test clock end at
  1.55 GB after a run and 3.41 GB before it, where the old rule holds 13.06 GB. The old touch rule also left a writer
  that met a blob almost 6 days after its upload one day to commit, not three. Cost: up to about 3,600 written rows on
  the busiest measured day (one touch for each piece of its session files), and as many again when the hourly prune
  drops them. An upload covers a chunk only until a commit names it: a writer that names it again after 500 newer
  versions checks again. A device that still downloads a version when 500 newer ones exist can find its last piece gone,
  and takes the newer version (D-320). An age lock on the bucket would now refuse the deletions, so there is none.
  Source: state.md §2.2, §7.4; files-api.md §5; config.md §9.
- **D-352 The router lists what GC deleted, and refuses a commit that names it.** A GC step writes its blobs to the
  table `blob_gone` before the deletion leaves the object, and marks the row once the bucket has answered. A commit with
  a put that names one of them is refused with `blob_missing`, before it is applied or held. A blob leaves the list when
  the bucket shows it after every deletion of it is over: then a writer stored it again. A deletion that failed counts
  as open for 1 minute more. Over an S3 API it is sent once: a repeat by the client itself could work, and the first
  could still land after a writer stored the blob anew. An instance that started since waits that minute only for a row
  without an answer that is younger than 16 minutes (an alarm runs 15 at most), and not at all for an answered one;
  until then its blobs are gone without a look. A row stays for `historyRetentionDays`, the longer of the setting and
  its default. A restore names chunks that no writer checked, so the router looks at the bucket for the listed ones
  first, and a restore of a folder leaves out a file whose chunk is gone. Devices keep to the check by themselves: the
  agent-state sync checks again like the file sync (D-322), before each commit of a pass and before the events that name
  an image. In both the age of the check counts also when nothing was missing. A device repairs a refused commit at
  once: the file sync in the same round, the agent-state sync up to 3 times in the same flush. The file sync ends a
  commit at `commitContentMaxBytes` (1 GiB) of file content. Why: a chunk is stored because its writer says so (state.md
  §2.2), and a writer can be wrong without knowing it. A purge takes a blob between its check and its commit. A computer
  sleeps for days in the middle of an upload. One upload serves two commits. A deletion lands late, or around a deploy.
  A clock is off. A purge lists a version again whose chunk is gone. The router took such a commit, and no other device
  could read the file, for good when the file never changed again. To look at every chunk of every commit would cost one
  R2 read each; the list costs none. The code `blob_missing` was in the catalog, so a device from before this decision
  repairs a refused commit too. The mark is there because the object sleeps after 10 seconds without work and wakes all
  day. Without it every wake began the minute anew, and a device that needed a blob of the last run heard `503` for up
  to 15 minutes. And a deletion that hung until the platform ended its alarm looked finished to the next instance, 15
  minutes after its row. The list can also be wrong the other way: after a roll back, a router from before the list
  stores a blob again and takes it off no list. The undo of a deleted folder was then refused for up to 30 days though
  every byte was there, and a web page cannot check chunks. The flush that hands a session to another device has no next
  pass, so a refused commit there cost that device's last turn. Nothing of a commit is stored before all of its chunks
  are uploaded, and an upload that no commit named stays 7 days: a commit of 1,000 large files that took longer than
  that never ended (older than this decision). Cost: two written rows for each step that deletes, one for each row that
  a stored blob leaves, and one more R2 read for a writer that meets a blob on the list. Such a writer waits up to a
  minute when the deletion failed, or when the router restarted before the bucket answered. The list holds 52 bits of
  each hash in 8 bytes, of a purged blob too, and an instance reads it once, when a writer first needs it: 0.04 ms for
  the 27,000 blobs of the heavy user's 30 days, and 2 microseconds to look up a chunk. For that the steps of a run share
  a row (a row is full at 65,536 blobs, and a step within a minute after a failed one starts the next; later tries of a
  failed one share its row, each blob once): with a row for each step of 1,000 blobs a hub of 100,000 blobs had 3,000
  rows, and the times were 2 ms and 43 microseconds. Two blobs that share the 52 bits count as one: when one is stored
  again, the other leaves the list too, and a late commit that names it would be taken. For the heavy user's 27,000
  listed blobs and as many new ones a month, such a pair comes about once in 6 million months by accident. Large folders
  go up in more commits. What the list does not do: it does not catch a writer that comes after the row went, so a
  device still checks again by itself (`blobRecheckAfterMs`); the blobs that an event or a prompt names are not looked
  up; the agent-state sync does not end its commits by content; and the web page and WebDAV only show the refusal as an
  error. Source: state.md §2.2, §4.2, §7.2, §7.3, §7.4; files-api.md §3.2, §5, §8.4; config.md §9;
  docs/research/cloudflare.md (output gates: a request leaves the object once the writes before it are stored; an alarm
  runs 15 minutes at most; an object without work hibernates after 10 seconds); router/src/control/maintenance.ts
  `sweep`, `gone`, `deletionList`; router/src/control/routes-files.ts `restore`; app/internal/sync/upload.go
  `splitBatches`; app/internal/agentstate/upload.go `commit`.
- **D-353 A bucket belongs to one hub.** Every hub signs its bucket: a GC step writes `hubs/<deploymentId>.json`, with
  the hub's origin, when its own is not there. While the bucket shows another hub, the step fails and deletes nothing,
  and the status says what to do (`cleanup_failing`). Another hub shows by its signature, and one from before the
  signatures by index copies of a space that this deployment does not have. Both hubs stop, so neither deletes a file of
  the other. The owner gives one of the two its own bucket, with a copy of `blobs/`, and then deletes `hubs/` and
  `checkpoints/` in the shared one. The hub that stays signs anew, copies every index again, and deletes nothing for two
  more days: a hub that is there after all signs again in that time. An object that was never set up cleans nothing.
  Setup no longer guesses the bucket. Before it deploys a router that exists, it reads the bucket's name from the
  Worker's bindings at Cloudflare, and that name wins over the one the computer recorded. Only when Cloudflare does not
  say and no name is recorded does setup ask, and it preselects none of several. Why: GC takes every blob for unused
  that its own index does not name. When a new computer took a hub over, setup listed the account's `lunafold-*` buckets
  and preselected the first, so one Enter could connect the hub to the bucket of another one, and the next run then
  deleted every file there that was older than 7 days. To let the first hub go on and stop only the second is not
  enough: the first one then deletes what the second stored, 7 days after its upload, and when the second moves to its
  own bucket, what it stored meanwhile stays behind. A recorded name that won over the Worker's would bind a wrong
  bucket again at the next deploy, after the owner had repaired it in the dashboard. The index copies count because no
  hub of before has a signature. Cost: two listings for each GC step, and one read while another hub is there; a new set
  of index copies after each new signature; one call to Cloudflare for each `init` of a router that exists. Cloudflare's
  reference files that call under Legacy, without an end date; when it goes, setup asks the owner. A shared bucket is
  not cleaned at all until the owner acts, and it grows meanwhile. What this does not close: a hub from before the
  signatures does not look, and deletes until it is updated. For up to a day after a second hub is connected, until its
  first GC step has signed, the first one still deletes what its own history released, also when the second names the
  same bytes. A hub from before the signatures that writes no file for two days writes no index copy either, and the
  other one takes it for gone. Source: state.md §2.1, §7.4; config.md §4; router/src/control/maintenance.ts `shared`;
  setup/src/steps/bucket.ts;
  https://developers.cloudflare.com/api/workers/legacy/scripts/script-and-version-settings/methods/get/ and
  https://developers.cloudflare.com/api/r2/buckets/methods/list/.
- **D-354 GC runs early only for new bytes, reads everything once for 20,000 blobs, and ends with an index copy.** From
  `gcEarlyPercent` (90) of `storageBudgetBytes` on, GC does not wait for its daily time. An early run comes
  `gcEarlyIntervalHours` (1) after the last run at the soonest, and only when the stored bytes grew by
  `gcEarlyStepPercent` (5) of the budget since. A step lists up to `gcStepBlobs` (20,000) blobs and decides about all of
  them with one reading of the log, the index and the session events, one row at a time, the log backwards along its
  key. A run finds the blobs of a purge in that listing, without a look at the bucket for each, and its end drops the
  queue rows of before its start. No checkpoint is made while a run is on, and its end makes the next one due at once. A
  checkpoint turns the index into entries one directory at a time, and the state is saved before it, with the next try
  an hour away. While a step or a checkpoint waits for the bucket, its alarm looks every `maintenanceLookIntervalMs` for
  what else is due. Over an S3 API a step deletes 1,000 blobs with one request (`DeleteObjects`), as R2's binding does;
  an answer that names blobs which it kept fails the step once the others are counted as gone, and no call of such an
  API lasts longer than `s3TimeoutMs`. While a run is on, the next alarm is a minute away at most, so an instance that
  ends in the middle goes on then. **Deviation:** state.md §7.4 before this decision (a step was one page of 1,000
  keys); D-335, its last sentence (one step looked up every blob that a purge queued). Why: near the budget released
  blobs should go before the day is over. But laptops are never refused, so a hub can stay over its budget for good, and
  what a step costs is its reading, however few blobs it lists: 81,661 rows for a hub with 100,000 files, the heavy
  user's log and 50,000 stored session events. With a run every hour a hub over its budget read 8.2 million rows a day
  in a test, and with a step for each page the larger hub read 8.3 million in one run of 101 steps. Cloudflare's Free
  plan ends at 5 million a day. Now the larger hub has 6 steps a run and 3 runs a day at its budget: GC reads 1.6
  million rows a day, and the hub 2.2 million in all. A hub of 5,000 files reads 0.8 million. The log of the heavy
  user's 30 days (up to 396 MB) does not fit into the 128 MB of an object, and in any other order SQLite sorts it and
  counts each row twice. A purge of more than about 1,000 blobs needed more looks than the Free plan gives one call
  (1,000 subrequests): every run failed, and the purged data stayed in the bucket. An early run also moves GC away from
  the time of the daily copy: a file with 500 versions between the two left the newest copy with missing chunks for half
  of each day. And a run that ends with a copy must not die in it. The copy held every entry at once, more than 96 MB of
  heap for 100,000 files, where an object has 128 MB for everything; and the state was saved only after it, so the next
  alarm repeated the last GC step and the copy. Now the copy needs 56 MB (both measured in Node 22). The object holds
  more than the copy: the index that a device read, up to 200,000 entries. And one name that is not Latin makes the text
  of its whole row twice as wide. With both, a hub with 100,000 files, a month of history and 50,000 session events died
  in the copy at 128 MB. So the copy first lets go of what the object holds and reads the rows as bytes: then that hub
  is like one that just woke, which is done at 80 MB (measured in the local runtime). The platform runs one alarm at a
  time, and a step makes 25 to 41 calls of the bucket, one after the other: with a bucket that took 40 s, a question
  rang 34 s after it came. And 20,000 deletions one by one, over an S3 API, can take the 15 minutes that an alarm may
  run, and are more requests than the platform allows one call. Cost: a step stays long, 160 ms for a log of 98 MB, 520
  ms for one of 396 MB, and about half a second for the hub with 100,000 files and 50,000 events. That is more than the
  10 ms of CPU of a Worker on the Free plan; for a Durable Object Cloudflare documents 30 s and leaves open whether the
  Free plan has them (docs/research/cloudflare.md). A purge that comes while a run lists the bucket can wait for the
  next run, a day later at most. The rows of an index are still read at once, as bytes, so that the copy shows one
  commit: an index of well over 100,000 files may not fit. One more index copy for each early run, so the newest 3 can
  lie hours apart instead of days, and an older copy can still name a chunk that is gone. The rows, times and memory
  come from the local runtime and from Node, not from a real Durable Object. Source: state.md §7.4, §7.5; config.md §9;
  router/src/control/maintenance.ts `gcStep`, `checkpoints`; router/src/control/files/log.ts `liveRefs`;
  router/src/control/files/tree.ts `all`; docs/research/cloudflare.md (rows read a day, subrequests, memory).

## 39. Claude's own sign-in on a server (2026-12-21)

Inputs: the owner's rule that a server uses his own Claude plan through Claude Code's own sign-in, of which nothing
passes through Lunafold; the code as it was; Anthropic's pages, read 2026-12-21 (code.claude.com/docs/en:
authentication, cli-reference, legal-and-compliance, devcontainer, permissions, settings-reference, llm-gateway,
llm-gateway-protocol, env-vars, errors) and Claude Code's changelog; the pinned adapter (claude-agent-acp 0.118.1);
trials with a local machine image on Docker 29.9.2. The real `claude` was not run and nobody signed in. So a person with
a real server still has to look at Claude's sign-in inside the container, at the form of `loginExpiresAt`, at a login
after an update, and at a session that a gateway's address in a project's settings should stop (D-358).

- **D-355 Claude on a server signs in through its own flow, or takes an API key.** `lunafold agent login claude` runs
  `claude auth login` in the machine's container, as the agent user, on the owner's terminal, and the owner finishes it
  on Claude's page. Claude keeps that login in its own file on the machine and renews it there. Lunafold passes the
  terminal and nothing else: it reads, keeps, logs, copies and syncs nothing of the login, and learns from `claude auth
  status --json` whether it worked. Setup and install.sh offer the owner's Claude plan first and an API key beside it,
  and no setting turns either off. install.sh opens the sign-in for a pasted line, setup at the end of `init`, and
  `lunafold agent login claude --on <server>` later, from a computer over SSH. A `claude setup-token` token is not taken
  any more: setup, install.sh and `lunafold agent auth set` refuse one and say why. A machine that has one works with it
  until the owner has signed in, and not after that, whatever date an older tool gives it. Of an API key and a login the
  newer one counts, so a sign-in takes effect without a restart, and over SSH the old credential's lines leave
  `machine.env` once `claude auth status` has confirmed the login. An API key that the owner sets after a sign-in stays
  at every update: setup looks at the sign-in again with `--if-needed`, and a server that uses a key needs none. A
  runner that starts with such a key signs Claude out, so that the login does not stay on the server beside it. Setup
  asks once per server, and a server whose answer it knows keeps what it has. Claude Code runs as Anthropic publishes
  it, and the adapter's `--hide-claude-auth`, which refuses plan logins, is never passed. Extends D-25. **Deviation:**
  DESIGN §6, §10, §12 and §16.12 (setup writes a `claude setup-token` token or a key into the machine's secrets;
  Lunafold offers no claude.ai login). Why: Anthropic's page says that developers "may not collect, store, or
  intermediate Claude.ai credentials or session tokens", that "sign-in to a Claude account must complete through
  Anthropic's own flow", and that this does not "prevent an end user from signing in to the unmodified Claude Code
  binary with their own Claude subscription, including where a platform hosts Claude Code" (legal-and-compliance).
  Recreating the container to drop an old credential would end every program that runs in it. Cost: one sign-in per
  server, with a code to paste, since Claude's page cannot call back into the container, and a new one when the login
  ends; an old credential stays in the container's environment, where no new agent gets it, until the first update after
  its lines left `machine.env`, and where the owner signed in inside the container only he can take those lines out; a
  server where nothing was chosen waits as `paused(agent_auth_missing)`; `--if-needed` takes any login in the agents'
  home for the owner's, since Lunafold asks only whether there is one, so a server that belonged to someone else needs
  its volumes deleted first; a turn that Anthropic refuses on a plan ends with Anthropic's message, and an API key is
  the other way. Source: agents.md §2.2, §3.10; machine.md §1.4, §3.1, §3.3, §6; auth.md §11; adapter
  `dist/hide-claude-auth.js`; app/internal/contract/seams.go `AgentSignIn`.
- **D-356 An own server's agents keep their homes across updates, and a home that holds a login stays the home.** The
  container has Docker volumes at `/home/luna` and `/Users` beside `/data` (`lunafold-home` and `lunafold-users`). So
  Claude's login and state, what `machine-setup.sh` put into the home and the space folders under `/Users` stay when
  install.sh recreates it; `/work` does not. A start keeps the home of the run before it (`agentHome` in `health.json`)
  while that home holds Claude's login file and the new one does not; the files are looked at with `lstat`, never
  opened, moved or copied. `init` installs an own server after it started the laptop's daemon, so that the server knows
  the laptop's home from its first start. A sign-in refuses a server without the two volumes: from a computer by its
  `compose.yaml`, in the container by where the agents' home lies. **Deviation:** D-132 and machine.md §1.3 (an own
  machine's trees end with its container). Why: Claude Code keeps its login in `~/.claude/.credentials.json` and the
  account in `~/.claude.json` beside that folder (authentication, devcontainer), and every update lost both; for
  containers Anthropic's page names a volume (devcontainer). One at `~/.claude` alone would miss `~/.claude.json`, and
  `CLAUDE_CONFIG_DIR` is never set on a machine (agents.md §2.2). A sign-in turns an older credential off for good, so a
  login that ends with the container would leave the server with nothing. A server that a first `init` installed
  enrolled before the laptop had said hello: its agents lived in `/home/luna`, and in `/Users/<name>` from the next
  start on, away from the login. The two homes are two filesystems, so moving the login after them would have meant that
  Lunafold copies it. Cost: two more volumes to delete with the server; an existing server copies its files once more at
  the update that adds them; a server that loses only those two volumes waits for a new sign-in, although an older
  credential may still be in its settings; a home that stays is not the laptop's, which the path tokens handle as they
  do for a laptop whose home is not under `/Users`, with warning `mirror_unavailable`; after a step back to an older
  install.sh and forward again, files that missed changes come back as conflict copies, never as deletes (state.md §9).
  Source: machine.md §1.3, §1.8, §6; state.md §9, §13.6; agents.md §3.10, §5; app/internal/runtime/runner/paths.go and
  signin.go; deploy/install.sh; setup/src/steps/init.ts.
  **Superseded in part by D-621:** `/work` has a volume too.
- **D-357 The check of an agent's login runs as the agent, is never cut short, and shows an end before it comes.** On
  a machine `claude auth status --json` runs as the agent user in the agents' home, and its answer holds for
  `agentAuthCheckIntervalMs`, or until the login, `claude` or the credential of the environment changed. On every
  device a check ends by itself or after `agentAuthCheckTimeoutMs`, never with its caller: a `hello` that cannot wait
  sends the last answer. `loginExpiresAt` is that status's own field, a login's latest expected end. From
  `agentLoginWarnBeforeDays` before it a machine warns `agent_login_expiring`, in its agent status and among its own
  warnings. A sign-in leaves its time in `/data/state/agent-sign-in.json`; within `runnerHealthIntervalMs` the runner
  ends the state of a failed sign-in and sends its status, so the prompt that waited runs. An agent from before that
  sign-in which fails later does not bring the state back. On every device a reply that began after the failure and
  worked ends it too, since nothing else tells that the owner signed in again on his computer; a reply that the agent
  goes on with by itself does not, since its transcript shows a refusal as its end. The router ends
  `paused(agent_auth_failed)` at the word of the device that failed, or of the one that is to run the session now, and
  at no other's; a reply that starts in a terminal ends it for that session. **Deviation:** agents.md
  §3.6 ("at runner start and hourly"); the code asked every 60 s, as root in `/root`, and `hello` ended the check
  after 5 s. Why: from `/root` a login in the agents' home does not show; a check that ends in the middle of renewing
  the login can sign the server out (changelog 2.1.301 and 2.1.317, for Claude Code's own exits); only a restart ended
  the state of a failed sign-in; the web page lists a device's warnings, but not those of its agent status. A laptop
  that is signed in reports so every minute: taken for the server's, it sent the prompt back to the server's refused
  login each time, and the phone rang each time (push.md §1). Cost: a login that was ended elsewhere shows up to
  `agentAuthCheckIntervalMs` later, or at the next turn, which fails and pauses the session. A reply in a terminal that
  has a key of its own counts as well, and the next refused prompt brings the state back. The adapter asks the same
  question at every prompt and stops it after 5 s (`dist/auth-status-reporter.js`), which Lunafold cannot change; and
  a stop of the container still ends a check that runs at that moment. Source: agents.md §3.6, §3.10; modes.md §3.2;
  files-api.md §3.2; config.md §9; cli-reference and authentication; app/internal/agents/claude/auth.go;
  app/internal/runtime/runner/serve.go; router/src/control/ws.ts `setAgents`.
- **D-358 What guards a login on a server, and what does not.** Claude Code there talks to Anthropic's own host and no
  other, starts no claude.ai connector, and its tools neither open nor replace the login file, nor open the environment
  of any process: the image's managed settings say so (`allowedProviders`, `disableClaudeAiConnectors`; deny rules
  `Read` and `Edit` for `~/.claude/.credentials.json`, `Read(//proc/**/environ)`), and only root can change them. The
  rules hold for Claude's own tools and for the shell commands and redirects it can analyse. The settings sync drops
  what points Claude at an LLM gateway (`ANTHROPIC_BASE_URL`, `ANTHROPIC_CUSTOM_HEADERS`, `customHeadersHelper`), as it
  always dropped the gateway's credential. So that an older version's copy loses them too, a laptop makes its settings
  again once after a start and puts them over its own stored version, though the file did not change (an exception to
  D-390). No agent and no sign-in leaves a core file. `.credentials.json` is on the never-synced list, for a Claude
  config folder that lies in a workspace, and setup refuses the home folder (also as `~/.`) and every folder above it as
  the workspace. Every other program that Claude runs there runs as the same user and can read the login. What such a
  program prints of it into a session goes up as a secret token where it has the form of Claude's tokens (state.md
  §15.1), and no device puts it back. The guide says that programs on a server can
  read its sign-in. `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB`, which takes credentials out of the environment of Claude's shell
  commands, is not set. Why: a login opens more of the owner's account than a key, and would bring his connectors to a
  server. With a gateway's address and no gateway credential Claude sends the login itself to the gateway, with every
  request (llm-gateway, llm-gateway-protocol), and a project's settings can name one too. A `Read` deny rule also stops
  Edit and Write, but not NotebookEdit, and the targets of redirects are checked against `Edit` rules (permissions).
  Docker's own service unit allows core files, and where the kernel names them plainly a crash left Claude's memory in
  the project folder, which syncs. With a login the environment holds no credential to take out, and while the scrub is
  set Claude Code does not apply `permissions.defaultMode` (errors) and says "Permission mode forced to default"
  (2.1.341), which would undo the mode the owner picked (D-343). It also runs shell commands in a PID namespace of their
  own (env-vars), which the container refuses to `luna` (measured: `unshare`, operation not permitted). Cost: a server's
  Claude cannot use an LLM gateway or a cloud provider, and in a project whose own settings name one it does not start
  there; no claude.ai connectors on a server; an API key stays readable for the commands Claude runs, as before; a login
  that is printed encoded or in pieces still syncs with the transcript, and text that only looks like such a token is
  lost in the stored copy; no core file to look into after a crash. Not chosen: a user of its own per agent, which needs
  a shared group for the space folders. Source: machine.md §1.1, §1.2, §6; state.md §10.3, §14.1, §15.1;
  settings-reference, permissions, llm-gateway, llm-gateway-protocol, env-vars and errors;
  machine/managed-settings.json; app/internal/agents/claude/sanitize.go; app/internal/agentstate/tokenizer.go;
  app/internal/runtime/runner/dumpable_linux.go; setup/src/steps/folder.ts.
- **D-359 An API key reaches a server inside the script, through `printf`.** Setup's install stream and `lunafold agent
  auth set --ssh` hold the key as a single-quoted word of a `printf` whose output is piped on, in place of a
  here-document. One rule checks a new key, at the question and again before the send: `sk-ant-api`, then at least 10
  letters, digits, `-` and `_`. On an own server its date is the server's own time. Every ssh call that Lunafold makes
  to a server has `-a -k -x -o ClearAllForwardings=yes`. The programs that setup starts get its environment without
  `CLOUDFLARE_API_TOKEN` and without the variables that can hold a credential of an agent (`signIn.secretEnv` of every
  profile, agent-profiles.md §2.1); wrangler gets its token through its own list. **Deviation:** machine.md §6 (a
  here-document).
  Why: bash before 5.1 writes a here-document to a temporary file (its NEWS), and some servers have such a bash as `sh`;
  `printf` is a builtin of dash, bash and busybox, so the key shows in no process list; a key pasted at the question for
  a token went out as a token, and a bad paste failed only after the deploy; `ForwardAgent yes` in the owner's ssh
  configuration lent his SSH agent to the server, and `GSSAPIDelegateCredentials yes` his Kerberos tickets. Cost: where
  `sh` has no builtin `printf` the key shows in the server's process list for a moment; forwardings of the owner's ssh
  configuration do not apply to Lunafold's calls. Source: machine.md §1.4, §3.1, §6; setup/src/lib/remote-script.ts,
  io/tools.ts, io/exec.ts; app/internal/runtime/cli/agentauth_own.go.

## 40. Notifications (2026-12-21)

The rules are push.md. Read for them on 2026-12-21: RFC 8030, 8291 and 8292 (https://www.rfc-editor.org), the W3C Push
API draft of 2026-11-21 (https://www.w3.org/TR/push-api/), the makers' pages named below, Cloudflare's pages on Durable
Objects and on the limits of Workers, ACP's pages, and Claude Code's hooks page
(https://code.claude.com/docs/en/hooks).

- **D-360 The router sends pushes itself, to the browsers' makers and nobody else.** Its Durable Object makes the key,
  keeps the browsers' addresses, encrypts for each browser and calls its push service. An address outside `PUSH_HOSTS`
  is refused, and no redirect is followed. Tracing is off in the Worker's configuration. Why: it needs no account, no
  developer programme and no other service that reads along, and WebCrypto in Workers has all of it, so no package is
  added; without the list of hosts a stolen web session could make the router call any address; a trace records the
  address of every request a Worker makes, and whoever has a browser's address can write to that browser. Cost: a
  browser with another push service gets nothing until its host is added here. The maker cannot read a push, but it
  sees the browser's address, the time, how urgent a push is and how long it may wait (`Urgency`, `TTL`: so roughly
  its kind) and which pushes are about the same thing (`Topic`); Cloudflare adds the zone's name to every request of a
  Worker (`CF-Worker`). Microsoft answers a sender that is over its limit with `406`, which here counts as "later"
  like `429`: taken as a refusal, one such answer silenced a PC until Lunafold was opened there. Source: Apple,
  "Sending web push notifications in web apps and browsers"
  (https://developer.apple.com/documentation/usernotifications/sending-web-push-notifications-in-web-apps-and-browsers:
  `https://*.push.apple.com`, no developer programme needed); Chromium's
  `components/push_messaging/push_messaging_constants.cc` (`fcm.googleapis.com`);
  https://mozilla-services.github.io/autopush-rs/http.html;
  https://learn.microsoft.com/en-us/windows/apps/develop/notifications/push-notifications/firewall-allowlist-config
  (`*.notify.windows.com`);
  https://learn.microsoft.com/en-us/windows/apps/develop/notifications/push-notifications/push-request-response-headers
  (`406`: "send your request after the Retry-After header value");
  https://developers.cloudflare.com/fundamentals/reference/http-headers/;
  https://developers.cloudflare.com/workers/observability/traces/ (tracing is planned to turn on by itself where
  `observability.enabled` is set); push.md §6; config.md §4;
  https://developers.cloudflare.com/agents/agent-class/communication-channels/webhooks/push-notifications/.
- **D-361 One set of rules for every agent, and a reply that ends with a question counts as one.** The router reads
  what every agent already sends over ACP: permissions, forms, the end of a reply, errors and states. It rings for
  what waits for the owner and for a reply longer than `notifyLongReplyMs`, never for a short reply, a subagent or a
  crash that the runner mends. When a reply ends with a question mark it rings as a question, however short it was.
  Why: ACP promises only the end of a reply with a stop reason; a permission request is a MAY, a form is optional, and
  no stop reason says "I wait for you", so an agent without a question tool asks in plain words and stops. Cost: a
  polite question at the end ("Anything else?") rings too, and a question followed by a list of choices does not.
  Source: https://agentclientprotocol.com/protocol/v1/prompt-turn;
  https://agentclientprotocol.com/protocol/v1/tool-calls; push.md §1; router/src/control/sessions/sessions.ts
  `applyEvent`.
- **D-362 Quiet where the owner is, and no question is lost by it.** Nothing rings in the first `notifyDelayMs`: an
  answer in that time, given anywhere, keeps it silent. Then the router looks where the session is shown. What only
  tells something (the end of a reply, also one that ends with a question, and a computer that fell asleep) is over
  once its owner saw it: he touched the page that shows it, or used the computer whose terminal has it. What stops the
  agent (a permission, a plan, a form, a sign-in, a folder to trust, a failure) is never over that way. It is held
  back until the last touch is `notifyTouchedMs` old, on a page as in a terminal, and rings then. A page that leaves,
  to the back, to another session or offline, holds a ring as long as if it still showed it. A key rings once until it
  closes, and one cause (a server that does not start, a missing sign-in, a folder to trust) rings once for all the
  sessions that wait for it. A machine that is away for a while closes no key that rang. What stops the agent waits
  while its machine has no connection, and rings `notifyDelayMs` after the next one began. The length of a reply leaves
  out the time in which it waited for an answer. Why: a page left open on a desk says nothing about its owner, who may
  hold the phone. A key typed just as the agent asks is no answer, and its owner can leave right after it: counted as
  seen, that question stayed silent until it timed out. A phone that was put away looks the same as one that went dark
  by itself, so a ring that came just before must wait, not go. Five sessions behind one closed lid are one piece of
  news, and ten seconds of work after a late answer are no long job. A terminal's answer that is given while the router
  restarts or the network is gone is known only after the next connection: without the wait the phone rang 7 seconds
  after it. And each such gap closed what a terminal or a missing sign-in waited for, and opened it again: one plan
  rang three times. Cost: two small messages (`viewer.screen`, `presence.owner`) and one look at the idle time every
  `ownerCheckIntervalMs` while a session is open in a terminal. A question whose machine loses its connection just
  after it asked rings that much later, `leaseTtlMs` at most. An owner who reads a question and walks away hears of it
  two minutes after his last touch, and one who only reads, without a touch for two minutes, gets a ring for what is
  before him. Of several sessions that wait for one cause the push names one project, or the machine alone. A computer
  that cannot tell its idle time knows only what was typed in that terminal. Source: push.md §1, §2, §4; stream.md §5,
  §6.
- **D-363 A push says one of a few fixed sentences.** It names the project (D-384), the machine, the agent and the
  kind of question. `PushMessage` is closed and lists the sentences, so nothing an agent, a file or a command says can
  get in, and a test proves it on every byte that leaves. Its length is always the same, and it has no buttons. Why:
  anyone near a phone reads its lock screen, the maker's service sees the length, and an answer from a lock screen
  would go around the passkey (auth.md §4.4). Cost: the owner opens the app to read the question; a new sentence is a
  change of the contract. Source: push.md §5; contracts/schema/push.json; RFC 8291 §4 (padding); W3C Push API,
  "declarative push message"; https://webkit.org/blog/16535/meet-declarative-web-push/.
- **D-364 Rings are rows, and the one alarm wakes them.** A ring and its next time are stored before anything is sent,
  and the earliest time joins the alarm the Durable Object has already. No timer, no open connection; only an alarm
  that waits for the cleanup looks by a timer (D-354). Why: a timer keeps the object in memory and is lost with it; an
  alarm runs at least once, also after a crash. Cost: a crash between sending and storing the answer sends a push
  twice. A busy day of 300 replies and 150 questions writes about 2,000 rows and adds about 750 requests: 2 and 0.8
  percent of what Workers Free allows a day. One run sends at most `pushSendsPerRun`, since Free allows 50 external
  subrequests per invocation. Source: https://developers.cloudflare.com/durable-objects/api/alarms/;
  https://developers.cloudflare.com/durable-objects/best-practices/websockets/;
  https://developers.cloudflare.com/durable-objects/platform/pricing/;
  https://developers.cloudflare.com/workers/platform/limits/.
- **D-365 A browser keeps getting pushes when its sign-in expires, and stops when it is removed or signs out.** An
  address goes with a logout, with the revocation of its web session, with its passkey, with a recovery, with a 404 or
  410 of the push service, and after `pushAddressIdleDays` without an opening. Adding one needs no step-up and raises
  `security_event`. "Remove" in Settings turns another browser off for good: the router keeps its id in `removed`, and
  that browser turns itself off at its next opening. "Sign out" ends the browser's own subscription before it asks the
  router. Why: a sign-in ends after `webSessionTtlDays` without use, and a phone that only rings is not used, so it
  would go silent exactly when it is needed. An address can outlive the sign-in that added it, so a browser must not
  get on the list unnoticed. A page cannot tell Remove from an address that died: without the kept id it subscribed
  again, and Remove removed nothing. A sign-in that has expired cannot delete its address at the router any more. Cost:
  a lost phone that nobody removes shows project names for up to `pushAddressIdleDays`; it cannot open them without
  the passkey. Every browser the owner turns on raises a warning. An id in `removed` takes one of the
  `pushAddressesMax` places until its browser came for it, at most `pushAddressIdleDays`. Source: auth.md §5, §11;
  push.md §6 to §8.
- **D-366 A computer that left a reply unfinished rings once, a minute later.** After an announced sleep the router
  waits `notifySleepAfterMs`, after a lease that expired only `notifyDelayMs`, and a computer that is back rings
  nothing. A session that is given back with work left (`lease.release` with `needed`) for a sleep or a shutdown counts
  like the announcement. It rings only for sessions that still wait; one that moved goes on. Why: a closed lid is
  often opened again at once, and only a reply that stands still is news. The announcement of a sleep is written
  before every other frame, so it can arrive before the first state of the reply it cuts, and a server that is shut
  down in order says nothing but its releases: both left a reply standing without a ring. Cost: the owner learns it a
  minute later; a computer without a sleep signal (WSL 2, D-186) rings after its lease has expired. Source: modes.md
  §5.5; stream.md §5; push.md §3.
- **D-367 A plain terminal says what it waits for.** The hooks report a question, a plan and an MCP server's form as
  `awaiting_permission` with `terminalAsk`, and `running` once they are answered. What the terminal asks or takes
  while the connection is gone goes out once the router has confirmed the lease (modes.md §5.5). Claude Code's own
  list of live sessions says first that a terminal no longer waits, also while a long command it allowed still runs.
  A `permission_prompt` notification that comes while that list says so is about a prompt that was answered, and is
  dropped. The exact error type of `StopFailure` replaces most guessing from words. The phone rings for them, and the
  answer is given in the terminal: the page that the ring opens shows the question as the title of its tool call, and
  the plan as its content. Why: a question and a plan were dropped before anything was sent, so nobody away from the
  terminal learned that Claude waited; after a permission answered in the terminal the session kept its waiting state
  until the reply ended; a question that came without a connection never reached the router, and an answer given then
  left it waiting, and ringing; and a tool call that showed only the tool's name left the question in raw JSON. Cost:
  the `Notification` hook gets a longer matcher, so `lunafold hooks install` has to run once more (`lunafold doctor`
  says so); a billing error no longer counts as a sign-in problem; that list is documented only as the output of
  `claude agents --json`, and where it says nothing, the tool's result does, and a late notification asks once more.
  **Deviation:** agents.md §4.1 "tools `ExitPlanMode` and `AskUserQuestion` are not relayed (exit 0, no output)":
  still not relayed, but reported. Source: https://code.claude.com/docs/en/hooks (PermissionRequest, Notification,
  StopFailure); https://code.claude.com/docs/en/agent-view (`status`, `waitingFor`); agents.md §3.3, §3.4, §4.1.
- **D-368 Only the app on an iPhone's Home Screen goes to what rang by itself.** Every page clears its notifications
  when it opens or comes to the front. The app on an iPhone's or iPad's Home Screen, once it is turned on, then reads
  `last` and goes there, once per ring. It stays when the page it is on has a ring of its own that is still open (`open`),
  when something is typed, when a tap or a link has led elsewhere since, and on an approval. No other browser changes
  its page by itself. `last` is the newest ring that really went out, and its path ends once its owner saw it. A phone
  that does not ring yet says so once, with the step that is missing, and not while both switches are off. Why: on an
  iPhone a tap on a notification can bring the app to the front on the page it showed last
  (https://bugs.webkit.org/show_bug.cgi?id=268797), so the tap alone cannot be relied on there. Everywhere else a tap
  finds its page, and a page that moved whenever its owner came back from another tab took him away from what he
  read, also in a browser that never rang. A tap can also mean an older notification, of the very page that is open.
  And no push can clear a notification on another device, since every push has to show one. Cost: when two rings came
  for pages that were not open, the iPhone's app opens the newer one, whichever was tapped; it does so once per ring.
  Source: Apple's page of D-360 ("Safari doesn't support invisible push notifications"); push.md §7, §8.
- **D-369 A computer that asks for approval rings until its own page is opened, and a program that ends has its
  place.** An admin-token request rings like a question, since somebody waits at that computer. No other page shows
  it, so a touch elsewhere is no look at it: its page, its answer or its end close the ring. A denied request keeps
  its place among the three of its computer until it would have expired. A new session that failed stays in the list
  of sessions until its owner closes it, since the sheet that asked for it can be long gone. The kind `job_ended`, its
  sentences and its switch are defined, and nothing sends it yet. Why: the page of an approval is easy to miss, and an
  owner who opens the app to look for the request must not silence it by that. Any program that runs as the user can
  ask with the computer's token: one that asked again after every "Deny" rang every phone without end. A program that
  outlives the reply and the agent that started it needs a ring that belongs to the program and not to a session.
  Cost: after three requests that were denied a computer waits up to `setupCodeTtlMs` for its next one; a kind and two
  sentences without a sender. Source: auth.md §4.1; files-api.md §10.3; push.md §1, §2.

To be tried on real devices: the tap and the clearing of shown notifications on an iPhone, and pushes to a browser that
is closed on a computer. With the real Claude Code: whether its own dialog stays usable while a hook waits for the phone
(§9, question 4), and how late its notification about a prompt can come.

## 41. Five permission modes and the owner's yes (2026-12-21)

Inputs: WebAuthn Level 3 (https://www.w3.org/TR/webauthn-3/), Claude Code's pages (permission-modes.md, sessions.md,
hooks.md, sub-agents.md, auto-mode-config.md, commands.md, memory.md), fetched 2026-12-21, and a reading of the pinned
adapter (claude-agent-acp 0.118.1), whose code was read, not run with a real `claude`. Three reviews of the first
version (a router in other hands, a stolen page or a hostile repository, the owner at his phone) changed D-372 to D-379.
The rule behind all of it: the owner says yes once with his passkey, and nobody else can say it for him, the router
included.

- **D-370 The picker has five modes; two of them need the owner's yes.** Ask me (`default`, a new install's default),
  Accept edits (`acceptEdits`), Plan (`plan`), Auto mode (`auto`: a second model checks each action) and Bypass
  permissions (`bypassPermissions`: nothing asks, but for the few actions that Claude Code asks about in every mode).
  `OWNER_YES_MODES` = `auto`, `bypassPermissions`: they stay in `NEVER_REMOTE_SESSION_MODES` and are taken only with one
  passkey assertion of the owner, given once, for both modes and every device. `dontAsk` is never offered: it refuses
  in silence what it would have to ask. The names are one table, `SESSION_MODE_NAMES`, and the screens never say "Auto"
  alone, which is also a deployment mode. The modes are Claude's; another agent brings its own, and a mode never
  carries over. Why: people who let Claude work alone in a terminal want the same from the phone. Cost: once the yes is
  given, one tap on an unlocked phone starts work that nothing checks. Source: permission-modes.md; modes.md §6.1.
- **D-371 The passkey signs a statement that says what it allows.** The WebAuthn challenge is the SHA-256 of a short
  JSON text: its kind and version, the deployment, the passkey, the modes by agent, a time and 32 random bytes. The
  assertion signs `authenticatorData` and the hash of `clientDataJSON`, which holds the challenge, so it covers every
  field. The text has one written form, and a reader refuses any other, since JSON readers differ on repeated keys and
  Go matches keys in any case. Why each field: the kind and version keep a sign-in, a step-up or a later kind of
  statement from counting as this yes; the deployment and the passkey bind it to one router and one key; the modes by
  agent keep it from opening another agent, or a mode the card did not name; the time ends old yeses (D-373); the random
  bytes keep a signature from being made ahead of time. Not taken: a random challenge as in every sign-in, with the
  router's word for what it meant. Cost: a text format to keep stable. Source: WebAuthn §5.8.1, §6.3.3, §13.4.3 (random
  challenges); auth.md §4.5; contracts/ts `ownerYesStatement`; app/internal/contract/auth.go.
- **D-372 Every device checks the yes itself, with the keys of its first contact.** The router sends the passkeys' public
  keys and the assertion. A device keeps the keys of the first message that names one. It never takes another key from
  the router, drops one the router no longer lists, and forgets the record only through an act on the device itself: a
  token set by hand, or a machine started with another token or enrollment code, as a recovery does. It checks form,
  deployment, host, user verification, signature and time with Go's standard library. Two locks beside it: a machine
  puts a space only directly below `/work`, so that the router cannot name the state folder as a space and put a record
  of its own there, and a record that another user owns is none. A recovery makes every device trust afresh, so setup
  first deploys the router of its own package, the version that is there too, and stops when it cannot: whoever took
  the router over may have changed its code. A device that refuses a yes, since it does not know the passkey, names both
  reasons, a new phone and a router in other hands, and what a recovery costs; the router keeps which devices refused,
  so that the page does not call the modes on there, and warns before the oldest passkey is deleted while no yes stands.
  Why: a router that vouches for the yes, or for the key at the time of the yes, can make both up. Not taken: a yes on
  each device (a touch per device), a key in each browser that signs every pick (the router serves the page that would
  use it), and an old passkey that vouches for a new one (one more touch at every new passkey; the statement's kind
  leaves room for it). Cost: a passkey that was added after a device joined cannot give the yes there, so the router asks
  for the oldest one, and with the first ones gone and no yes given only `npx lunafold init --recover` helps, which signs
  out every machine and browser; the first contact trusts the router of that moment; a recovery takes one deploy more,
  and on another computer it asks for the router's address (its Worker says which bucket it has, D-353). Source: auth.md
  §4.5, §6; machine.md §1.3, §1.4; config.md §1, §2; setup/src/steps/deploy.ts; app/internal/runtime/owner/owner.go.
- **D-373 The yes travels with every `welcome` and ends with one tap.** `owner` is an optional field of `welcome` and
  `settings.changed`, so a device that was offline or joins later has the yes before any session, with no message of its
  own. `DELETE /v1/owner-yes` needs no passkey, since it only takes away. A device remembers the time of the yes that
  ended and never takes that one or an older one again, so a router that kept a copy cannot bring it back. While no yes
  stands the router also says up to when none counts (`endedAt`, optional): the newest one that ended, and every time
  before a ceremony that can still be open. So a device that slept from a yes to its end, one that joins later and one
  that a recovery made forget its record take no copy either; a router that lies there can only make a device refuse
  more. A date more than `ownerYesAheadMaxMs` (a day) ahead of the device's own clock counts as none: one touch at a
  router in other hands could else sign a yes that outlasts every take-back. No yes counts on a device that cannot write
  its record. Deleting the passkey that gave the yes does not end it: a new phone would otherwise cost the owner a
  recovery. A recovery ends it, and so does the delete of its passkey during a recovery: whoever has that passkey could
  give a new yes until then. Giving it raises no `security_event`: the settings show it with its date. Cost: a device
  that is offline at the take-back learns it at its next contact; one whose clock is more than a day behind takes no yes
  until it is right; a take-back that was never written is lost when the device starts again before the honest router
  reaches it. Source: auth.md §4.5; stream.md §5; files-api.md §15; config.md §9.
- **D-374 Auto mode and Bypass permissions come only from the owner's pick.** The router stores a pick only from its two
  routes for the owner and names it in the grant (`pickedModeId`); a device takes it only when its own check of the yes
  covers it. What an agent, a transcript, a settings file, a hook or another device reports never leads into them, and
  can only end a pick. A missing mode means `default` everywhere. A machine that answers the owner's request with a
  session that ran before, or with another device's, is refused: the request's mode would go to it. A pick that was made
  for the cloud machine goes along to a laptop only when the owner moves the session there himself, by "Switch to laptop"
  or laptop mode: when a machine goes away in the middle of a reply the laptop goes on with it by itself, on a
  conversation that the machine's programs could write into, so there it asks. While no device runs a session it shows
  one of these modes only where the next reply runs in it, so gold on the screen means that nothing asks, and one tap
  picks the mode again. A laptop whose `remoteSessionModes` is set takes the two only when that list names them; the
  daemon reads the list again at every prompt. Nobody has to set it, and it stays since it is the owner's one switch that
  does not go through the router. Why: a machine someone took over could report `bypassPermissions` for a session that
  then moves to the laptop, and a repository can name the mode in its settings. Cost: a session that ran in one of them
  in a terminal comes back on the phone in a mode that asks, as D-343 has it, and one that a machine left behind asks on
  the laptop until the next tap. Source: modes.md §6.1; agents.md §2.4; config.md §1; stream.md §5, §7.1;
  router/src/control/sessions/sessions.ts `carryModes`. **Amended by D-450:** a session goes to a laptop only when the
  owner picks that laptop (Switch to laptop, `run-on`, a prompt in its terminal), so a pick goes along there; a mode
  moves no session, and one whose machine goes away waits for it.
- **D-375 An agent is opened for one pick, for its whole life.** Its `_meta` turns off what D-347 turns off, but for the
  pick; Bypass permissions has Auto mode on too, Auto mode has Bypass off. A pick that the running agent was not opened
  for goes the way of a wish (D-143): the device answers `invalid_state` and gives the session back, at once when idle,
  in a reply at the agent's next permission question or at its end, and the next grant starts an agent for it. A pick
  down takes effect at once, and that agent is replaced when its reply ends. A pick back up at an open question cuts the
  reply too, although the agent serves it: a change of the mode leaves that question open, and one tap has to do on
  every road. An agent that refuses its pick when it starts (a settings file or a policy can turn the mode off) goes on
  as without one: `resume_failed` would come back at every Retry. The next agent starts on the folder's files as they
  are then, so also a reply that was cut for it waits for folder trust (D-348). Why: Claude Code enters Bypass only in a
  session that was started with it available, and an agent that always had it could go there for a transcript's last
  mode, a hook's answer or a subagent file, unasked. For the same reason an agent for Auto mode is not opened for Bypass
  too, although one yes covers both. Holders give idle sessions back after `leaseIdleReleaseMs` anyway, so most picks
  find no agent to replace. Not taken: a second `session/resume` on the live adapter with another `_meta`, which its
  code allows and nobody has run. Cost: a pick in the middle of a reply cuts it at a question and goes on a few seconds
  later; the chat shows the change of the mode and no move, and the agent reads that it was restarted; after a pick
  down, or when the yes ends, the old agent can still start a subagent whose file names the mode until its reply ends.
  Source: permission-modes.md; hooks.md (`setMode`); sub-agents.md; adapter `v1/acp-agent.js` (`allowBypass`),
  `v1/session-fingerprint.js`; modes.md §6.1.
- **D-376 A question leads only back into the pick, Plan ends no pick, and terminals keep their own mode.** The plan-exit
  question stays as D-342 left it, also once the yes stands: "Yes", "Yes, and accept edits", "No". Only in a session the
  owner picked for one of the modes does the agent's own option back into it stay, also when he put the session into Plan
  himself: a plan for one task, then on as before, with no other agent and no cut reply. Out of his Plan only his answer
  or his next pick leads, never the agent's own word: the device puts the agent back, and the router keeps Plan for the
  next grant. On a laptop whose own list leaves Plan out such a session goes on in the mode that asks. The agent gets an
  answer that the device built from the option it checked, and only one that the question offered: two JSON readers can
  take different values from one text. Why: a tap on a plan is about the plan, and the picker is one tap away. A
  terminal that takes a session ends its pick. When Lunafold starts Claude again in a wrapped terminal it names the
  mode, the one that this device's own hooks saw there last: without one Claude resumes in the mode of the transcript's
  last prompt, and the router can write the transcript. It never starts one in Bypass permissions. Cost: approving a
  plan and going to Bypass for the first time are two taps; a terminal that comes back after the daemon started again,
  or from Bypass permissions, is in the mode that asks until shift+tab. Source: sessions.md (permission mode on resume);
  hooks.md (`permission_mode`); agents.md §2.4; adapter `permissions/options/tools.js`.
- **D-377 The owner's default for new sessions only fills in the form.** The setting `newSessionModes` names a mode by
  agent; the page starts New session on it in every browser and sends the mode by name. The router never fills it in
  for a request that names none, which stays `default` (D-341), so an old page or a script never starts Bypass by
  leaving a field out. Changing it alone raises no warning, and needs no step-up for a mode in which the agent asks
  first or once the yes stands; a mode that approves by itself asks before that what a laptop asks for it, since it
  lasts longer than the page that set it. A mode that needs the yes is refused while none stands, and removed when the
  yes ends. It replaces the browser's memory of the last mode. Cost: the last mode is no longer kept by itself, and
  Accept edits as the default asks for the passkey before the yes, where only a server may run the sessions too. Source:
  config.md §6; files-api.md §10.3, §14; auth.md §4.4.
- **D-378 The yes covers Accept edits and an Allow on a laptop too, and a new session asks what a change asks.** With
  the yes neither needs the step-up of the last `stepUpApproveMaxAgeMs`; without it both do, and `POST /v1/sessions` now
  asks for it as the change of a mode does, when a laptop would run the session, or may be the first to since no device
  can run it now: else the session would start in Ask me without a word once the laptop wakes. Why: who allowed that
  nothing asks has allowed the smaller thing, and a session that starts in Accept edits on a laptop is the same standing
  allow as a change to it; D-143 named that gap, and the way around by a server: a session that replied in such a mode
  there goes on on a laptop in the mode that asks, unless it left a laptop in the mode, a request for it passed the
  laptop's check, or the yes stands. The grant names that mode, also when the router knows the session in it already:
  Claude resumes in the mode of the transcript's last prompt, and the server's programs could write that. When the yes
  ends, so does what only the yes let through and still waits. Folder trust, prompts that change plugins or Claude's
  settings, settings, deletes, protected files and passkeys keep their step-up. The laptop takes the router's word for
  these two, as before. Cost: an older page gets `403 step_up_required` on such a create, which it answers with the
  passkey; without the yes, a session that a server runs in Accept edits asks once it is on the laptop. Source: auth.md
  §4.4; adapter `session-mode.js`; files-api.md §10.3, §10.8, §10.9. **Amended by D-450:** a new session has one place,
  so it asks when that place is a laptop, awake or not, and never for a session that starts on a server.
- **D-379 What older parts do, and what this does not stop.** Every field is optional: an older router sends no `owner`
  and so opens nothing, and an older page offers three modes. An older laptop takes only what its own list names, by
  default neither mode. A machine of version 0.1.3 or older takes any mode that the router names, with no check, so the
  router gives the two modes only to a device that says it checks the yes (`owner_yes`), and names the update that
  another one needs. In Auto mode a second model reads the folder's `CLAUDE.md` as the owner's word, and Claude Code's
  own terminal asks for the folder first: so before the first session in Auto mode in a folder that Claude does not
  trust, the folder's instruction files are on the card too (D-344), once per repository. Not stopped: (a) the router
  serves the page, and the system's passkey prompt shows the site, not the statement, so a router someone took over can
  turn the owner's next touch there into the yes; (b) while the yes stands, such a router can pick these modes for any
  session, on every device whose own list does not leave them out, and a signed-in page without the passkey can too, and
  can make one the default, which lasts after that page is signed out; (c) with or without the yes, it can send prompts,
  answer questions, also with an answer that keeps an allow rule, since a device takes its word for a step-up, and
  change the files that sync (D-346); (d) a pick that the owner made for a laptop, or moved there himself, stays on it
  with what a machine wrote into the conversation meanwhile; (e) on Fly the router's deploy token can change the machine
  itself. By (c) such a router can also get one command run on a laptop, and that can write the laptop's `owner.json`, a
  file of the same user; on a machine the record is root's, and the agent is not. Why it is worth it: a router that is
  taken over while no yes stands gets no more than it had: no message of it puts a laptop, or an own machine that knew
  it before, into Bypass, as long as the owner keeps his passkey away from its page, and that costs one small record on
  each device. Later: a check on the device for an Allow and Accept edits, and a passkey that vouches for a newer one.
  Source: WebAuthn §13.4.8 (code on the site's origin can void its guarantees); auto-mode-config.md; memory.md; auth.md
  §4.5; agents.md §3.9.

## 42. Projects (2026-12-21)

The owner links one folder, and every project in it shows up by itself. Inputs: the code as it is; git's pages on
worktrees, the repository layout and clones; Claude Code's pages on memory and hooks; and trials with real repositories,
the real sync engine and the router's rules as a prototype, on macOS (APFS, git 2.54) and Linux (ext4, git 2.47). What
is kept under a project's id must not be lost, so these rules have to hold for good.

- **D-380 A project is found, and it is one of four things.** A git repository, a worktree, a folder in which a session
  was started, or the linked folder itself (state.md §17.1). A repository inside another one is a project of its own; a
  submodule belongs to its repository; a session inside a project makes no new one. A worktree is told by the end of
  its `gitdir:` (`/worktrees/<name>`), so the worktrees of a bare repository and of a submodule count. **Deviation:**
  README.md §3, "a directory inside a space where sessions run (their cwd)". Why: the owner declares nothing, and git
  draws these lines itself. Outside git the project is the folder where the session was started, as Claude Code has
  it, and not a folder above it: two folders with nothing in common would else be one project under the name of their
  parent, and which folder it is would depend on what lies beside it that day. Cost: a stray clone is a project; two
  subfolders of a folder without git, with a session started in each, are two projects. Source: state.md §17.1;
  git-scm.com/docs/gitrepository-layout ("gitfile", `modules`, `worktrees`) and /docs/git-worktree;
  code.claude.com/docs/en/memory ("Outside a git repo, the project root is used instead").
- **D-381 An id stays with its place and moves with its folder; everything else is new.** The three rules of state.md
  §17.2. Why: what is kept under an id must not be lost when a folder is renamed or a repository is cloned again, and
  an id must not change once it was shown, nor go to a folder by a guess. Git's own files are no evidence: two clones
  of one remote had the same bytes in `config`, `HEAD`, `packed-refs` and the branch, and within the same second in the
  reflog; two fresh `git init` were identical; and those files reach the router last in a round of uploads, minutes or
  hours after the folder, which has an id by then. Cost: a copy whose original is then deleted, and a folder that comes
  back from another disk under another name, are new projects; another repository cloned to the place of a deleted one
  takes over its id; a project whose place a moved folder takes ends at once, with the name the owner gave it. An id
  proves nothing about files, so what the owner trusts or approves keeps its own key. Source: state.md §17.2;
  git-scm.com/docs/git-clone.
- **D-382 The computer says that a folder moved, and says it for all of them at once.** `movedFrom` on the `mkdir` of
  the folder, when a folder with its inode left the place this computer knew it at, and a file in it is still the same
  file (state.md §4.1). Why: a rename reaches the router as deletes and puts, and only the disk knows better. The inode
  alone would be wrong: on ext4 three folders, each made after the one before was deleted, had the same number. Git's
  object files would be wrong too: a clone on the same disk hard-links them. And the place alone would be wrong: when
  the router hears of it another folder can be there, from another computer or from this one, and the move would take
  that one's project along (13 times in 1,250 rounds of two computers on the same folders). So the version of the
  folder's entry goes with it, `movedFromVersion`, and another folder in a known place has its entry written again. A
  file with the same bytes is not sent twice, so nobody else would see that it is another one: a computer that had
  renamed the first folder then deleted the files of the clone that had taken its place. And the feed position goes
  with it, `seenSeq`: a repository that another computer put into that folder meanwhile is not on this one's disk,
  stays where it is, and would else lose its project to the new place. The moves go in one commit, since each names a
  place that another one may have taken: in a simulation, the same moves spread over two commits lost one id in 75.
  They go ahead of the rest, and the deletes at the old places last: with the deletes first, the rename of a folder
  with most files of a space was held by the router's guard (§9 there) together with the move it named, and failed when
  the owner confirmed it. The computer looks at the whole folder again when a project can have moved, names the last
  place it knew, and stores what it knew of the old places: without that a folder that was renamed twice, while a scan
  ran, or before a restart without a connection, lost its id. And it records each folder with one of the files in it: a
  first upload sends all folders ahead of all files, and of 200 repositories with 99,200 files, one that was renamed
  before its own files went out got a new id. With the rules as they are, 42,000 bursts of random renames, moves,
  swaps, replacements and deletes while the sync engine ran, with restarts and the router away in between, on macOS and
  on Linux, lost none of 125,000 ids. On the other computers the old folder goes with the deletes, and one that still
  holds something that does not sync stays on that disk only (state.md §8.1). Before, such a computer committed the
  folder again: every clone has a `.git/hooks`, which never syncs, so each repository that was renamed or deleted came
  back at its old place, empty, on every computer. Cost: when a repository moved or is gone, two to `movedLooksMax`
  looks at the whole linked folder instead of one at what changed, each 8 seconds of processor time with 200,000 files
  on a Mac; a folder that is renamed, or comes and goes, inside a repository costs none of them. Both folders lie on
  the other computers' disks until the new one is complete, and what does not sync there stays at the old place, in a
  folder that only that disk has. The records of deleted and replaced files are kept for up to two full scans. These
  are new projects: a folder with no file in it or below, one whose files all changed in the moment it moved, one that
  moved on another volume that is mounted in the linked folder, and one that left the linked folder and came back after
  another one had taken its place. On ext4 a folder that is unpacked from the same archive right after the first one
  was deleted can count as that one. Source: state.md §4.1, §8.1; webdav.md §7.2; git-scm.com/docs/git-clone
  (`--local`: "hardlinked to save space when possible"); git-scm.com/docs/githooks (the sample hooks of `git init`).
- **D-383 A folder project in a repository is hidden, not ended.** While a repository or a worktree is above it, its
  sessions belong to that one and it is not in the list; it is back with its id when that `.git` goes (state.md
  §17.1). Why: a stray `git init` in the linked folder would else end every project there that has no git, for good.
  Cost: none; it is worked out when the list is made. Source: state.md §17.1.
- **D-384 A session belongs to the project of the folder it was started in,** until its `cwd` is outside of that folder
  (state.md §17.4). The computer reads that folder in the first record of the transcript and sends it as `startCwd` when
  Claude is in a folder below it by now; without it the router takes the `cwd` of the first registration. A project whose
  folder is gone keeps its sessions; those of a removed worktree go to its repository. When another project is at that
  folder now, the session is that one's, since it would work there; else it goes with the one that was there last. Why:
  Claude Code's `cwd` follows every `cd`, so a session that was started at the top of the linked folder would wander into
  whichever project Claude looks at. The first registration alone would do that to every session from before Lunafold was
  set up: a subfolder would be a project, with an id for good, because Claude was last there. For the same reason the
  sessions that a router had before it knew projects make none until their computer registers them again. The router
  hears of a rename seconds or hours after it, so a session can be older than the move and still be in the new folder:
  the folder that is there counts, not the two times. A push names that project too (push.md §5), so it does not call a
  session by the subfolder that Claude is in. Cost: one optional field; from a computer that does not send it, a
  session that is registered after Claude had gone into a subfolder counts for that one; right after the upgrade the
  folders without git come one registration later than the repositories. Source: state.md §17.3, §17.4; stream.md §7.5;
  agents.md §3.1; code.claude.com/docs/en/hooks ("`cwd` follows Claude").
- **D-385 The router learns the projects from what it gets anyway.** From the paths of commits, from each `.git` file
  once, and from registrations; an upgraded router finds them with one query (state.md §17.3). Why: `.git` syncs (§12
  there), so the index holds every repository that does; a scan by each computer would go through the whole folder, and
  its report would be a second truth. The repository of a worktree is found by the end of the path in its `.git` file,
  checked against the index: that path is absolute, with links resolved, from one computer. A space keeps the number of
  the last commit that its list took in, in the row that each commit writes anyway: an owner can go back to an older
  router for a while, whose commits change the index alone, and nothing later would put the list right. Cost, on the
  Free plan: no request; one row written per commit that changes the list (300 repositories: one row when they came in
  one commit, two when all of them moved); one row read per space after a wake and after a request that was refused; one
  bucket read per new `.git` file; one query per space after the upgrade and after commits of an older router (100,000
  files: 10,500 rows read, 41 ms in SQLite on a Mac), and after the upgrade one row per session, which has a `projectId`
  then. A folder that was renamed under an older router is a new project. Source: state.md §17.3;
  docs/research/cloudflare.md.
- **D-386 The list goes out whole.** `projects.changed` carries all projects of a space, on the topic `sessions`, ahead
  of the sessions after a subscribe and again after every change (stream.md §6). It has no sizes and no counts. Why:
  one change can alter how others are shown (a repository above them, a worktree's repository), so a delta would cost
  more code on both sides; a page needs no request when it loads or connects again; outgoing messages are free.
  Nothing needs sizes yet, and counting them would cost rows. Cost: 68 KB per change with 300 projects. Source:
  stream.md §6; files-api.md §6.1.
- **D-387 A prompt to a session whose folder moved is refused.** `409 folder_moved` names the project's former and
  present folder (state.md §17.4). Why: a device makes a missing folder before it starts an agent, so Claude would work
  in an empty folder at the old path, which would then be a project of its own and take the old sessions along. Only a
  move that the router saw counts, so a folder that does not sync, or not yet, is no reason. Cost: the owner goes on in
  a new session in the new place. Source: files-api.md §10.6; app/internal/runtime/engine/create.go, handoff.go.
- **D-388 A computer walks the linked folder for repositories once an hour, not every two seconds.** Claude's memory is
  synced per repository (state.md §13.2). The repositories come from a walk once every `fullRescanIntervalS`, and in
  between from the folders of the sessions on that disk; outside a repository, the memory that Claude keeps for the
  session's own folder syncs too. Why: the walk ran in every pass, and with one folder that holds every project it
  covers them all: 27,000 folders with 40 repositories took one second of CPU time per walk on a Mac. Cost: a memory
  file that someone changes by hand, in a repository where this computer has no session, waits up to an hour. Source:
  state.md §13.2; app/internal/agents/claude/statemap.go; code.claude.com/docs/en/memory.
- **D-389 The list is bounded, and never stops a commit.** At most `projectsPerSpaceMax` projects and
  `projectListMaxBytes` per space (state.md §17.5). Past that the router lets go of the project that is gone longest
  and has no session, else it adds none and says so with `projects_too_many`; the commit or registration goes through
  either way. An older device sends no `movedFrom`, so a folder renamed there is a new project; an older router ignores
  it (state.md §17.6). An older device also makes a folder again that another one renamed or deleted, with an empty
  `.git`, so a `.git` folder counts once it holds a `HEAD` or an `objects` (state.md §17.1). Why: files must sync
  whatever the list does; an agent that makes and removes a worktree per task would fill the list within weeks. Cost:
  past 1,000 projects new ones are not listed. Source: state.md §17.1, §17.5, §17.6.
- **D-922 A folder and what is in it are recorded and told together.** *Recorded:* when another folder took the place
  of a recorded one, the computer records it, and what is in it with the same bytes, only after the changes of that
  look went through (state.md §4.1). And its record keeps the version from which on the entries in it are its own, so
  what was recorded in the one before says nothing about the disk (state.md §9, D-712). Why: the owner deletes a
  project and puts an older copy in its place while the router is away. The computer had taken over at once what was
  the same in both, and still knew the rest as it was in the deleted one. After a restart the older copy, with its
  older times, looked like a disk that had gone back: the whole workspace was filled from the hub again, what he had
  renamed or deleted was back, and the copy was another project. The random test of D-382 found that at two seeds
  within a day of D-712. A big delete that waited for his yes did the same, days later and with the router there: a
  restart put the deleted files into the older copy. Without a restart, the next look took a folder in the copy for one
  that had stayed, so a repository in that one got the id of the deleted one. And when another computer deleted the
  project as well, the copy lost the files that were the same in both, on every computer. *Told:* when folders keep
  moving through all looks of a scan, a repository that the last look did not find waits for the next scan, and so do
  the delete of a folder around it and the moves of folders that it may have left. Why: the router refused that delete,
  because the repository was still in the folder, and the computer put all of it back, a deleted repository too. And a
  folder that was named alone took the project of a repository along that had just left it. The random test found that
  at one of 30 seeds. Cost: one number in the record of a folder that took another one's place. While its changes do
  not get through, its files are read again at every try, as those of a renamed folder always were. That the disk lost
  an entry which came along with such a folder shows only by the time of the folder above. On Linux a folder that is
  deleted and made again at once can get the inode of the old one, and counts as the same one, as before. A move can be
  told one scan later. A WebDAV lock on the folder alone (depth 0) still lets a repository in it go ahead, which gets
  the id of the deleted one then. Source: state.md §4.1, §8.1, §9.
- **D-994 A project that the router has never waits for a new one that it moves into.** Its move is told at once, with
  the bare folders above it, and so is every later change in it, while the new project around it waits for its turn or
  for room (state.md §2.5). The same holds at the place of a new project of which nothing went up yet. Where the first
  copy of the project at the new place was cut, the move waits with it as before, but only until another folder is at
  the old place. The device keeps the names of such projects on its disk, and saves them before the commit with the bare
  folder, so that the new project is still a new one after a kill. The names go along when a folder around them moves
  on, and so does the name of a small new project that went up in a folder that still waits. A look asks what each
  project was before it: a new one that waits and moves is still new, also when it moves again and when the router has
  its bare folder or half of it. Else it would go up as something that cannot wait, and on a full router that ends in an
  error for every project. A project at the place of a cut first copy is told at once, too, when a folder around its own
  old place moves in the same look, which would take its name along. Why: new projects go up after everything else
  (D-806), so the move into one went after the move of another project to the old place. The router reads a `movedFrom`
  against the place that it names, found another folder there, and took the project for the wrong one: the name and the
  sessions of the project that had moved were gone. The random test of D-382 found it at one seed. And on a full router
  the edits of a known project would have waited for as long as the new one around it. Not taken: to hold back whatever
  comes to the old place, since a third project would then wait for room as well, and a session in it could go to
  another machine without its files. Cost: the other machines see the folder of a new project with only that project in
  it until the rest is up. A folder of a repository without a `.git` still waits with the new project. The first copy of
  a project that was cut and then moved, while another took its place, can still lose its name. And a project that is
  made at the place of one that moved away, both in one look, counts as the one before, so it does not wait. Source:
  state.md §2.5, §4.1, §17.2.

## 43. Claude's setup with several computers (2026-12-21)

Inputs: the agent state sync, run with two and three laptops and a machine on one contract fake, a pass every
`fileSyncDebounceMs`, with the requests and rows of each call as the router spends them (router/test/files.test.ts),
also beside the code from before D-390; a real `rm -rf` of a config dir. Before: two laptops with equal setups committed
over each other 3,600 times an hour, since each tool list has its own time stamp. That is 23,400 Durable Object requests
and 14,400 rows an hour: the Free plan's 100,000 requests of a day were gone after 4.3 hours, and every device stood
still until 00:00 UTC. With different setups the rows were gone after 4.0 hours. And a laptop with an empty `~/.claude`
deleted the setup in storage and on every machine.

- **D-390 A laptop sends only what changed on its own disk, with the version it replaces.** It compares its files of
  the config class with its own records, never with what is stored: another laptop's version, or an entry that is gone,
  is no reason to commit (but D-396). Every change names its base: `{absent: true}`, or the `{version}` of a stored
  entry that is the laptop's own, which means that it has the content the record says this laptop had, or that this
  laptop committed it (`deviceId`). `{any: true}` is not used any more. Why: a laptop put every file that differed from
  the stored one and deleted every stored file it did not have, with a base that cannot fail, so every commit of one
  gave the other a reason for the next. Now two laptops with different setups are quiet after one pass each. A day with
  three laptops, a machine and 36 changes costs under 1% of the Free plan's requests and rows, including the row that a
  first look at a stored blob can write (state.md §2.2). An idle day costs the 24 hourly pulls of each device and no
  row. Cost: the record decides, so a change that keeps a file's size and modification time is not seen, as before.
  **Deviation:** state.md §4.1 (`any` for config-class writes), §8 and §13.1 ("laptop wins"). Source: state.md §13.7;
  docs/research/cloudflare.md (Free plan: 100,000 requests and rows a day); app/internal/agentstate/config_upload.go,
  config.go `configPut`, and their tests.
- **D-391 What the router does not take stays on its laptop and is not sent again.** The version that was stored first
  stays. A change over another laptop's version is not sent, since the router would refuse it; one that the router
  refuses is left out, and the rest of its commit goes again without it. After a conflict the laptop reads the feed,
  which shows what lost; any other refusal is narrowed down by halves. The laptop logs it, keeps its file and records
  what it lost to, and looks at the file again when either changes. A commit that fails as a whole waits
  `fileSyncDebounceMs`, doubled up to `fullRescanIntervalS`; one that did not reach the router waits for nothing. A
  laptop's id on a stored entry proves that the laptop wrote it only when the entry is newer than the first index its
  state read: setup's recovery gives a new laptop the id of the one it replaces (auth.md §6). Why: the stored copy can
  be the only one left, and Claude writes files of its own on a new computer (`~/.claude.json`, `settings.json`): the
  newest write must not win over a setup its laptop never had. And one refused file held back the whole setup at every
  pass, a name with a backslash as well as a conflict. Cost: no laptop receives the config class yet, so for a file that
  two laptops have in different versions, the edits of the laptop whose version is not stored reach no machine. They do
  once its file has had the stored text, or the stored file is deleted. The same holds for a new laptop's settings, and
  for a file edited while a laptop's state was lost. The log says how many files stay. **Deviation:** state.md §8
  ("laptop always wins"). Source: state.md §13.7; docs/research/claude-state.md (what Claude Code writes);
  router/src/control/routes-auth.ts `recoverDeployment`; app/internal/agentstate/config_upload.go `commitConfig`.
- **D-392 A laptop deletes only what it had itself and what is gone for minutes, and a wiped config dir deletes
  nothing.** A delete needs a record that says the file was on this disk, a stored entry that is the laptop's own, and
  a file that has been gone for `configDeleteWaitMs` (5 minutes) from a config dir that can be read. The folder counts
  as wiped when it is missing, is not the one of the records (its identity, as for a space's root), or has no file left
  as its record has it: then the files that are gone count as evicted, for good, since Claude fills a wiped folder
  again when it starts, and that must not turn into deletes. `settings.json`, `claude.json` and the two plugin lists
  are never deleted, and one of the first two that holds no value is not sent: Claude makes them again by itself, and a
  machine that lost them lost its own trust answers and permissions with them. A skill's file goes only while the whole
  skill is the laptop's own, and a plugin's file only while the stored list that names it is. Why: `~/.claude` missing,
  empty, unreadable or new deleted the setup in storage, and with it on every machine, and removing that folder is one
  way to reset Claude Code. A real `rm -rf` of a config dir with 6,000 other files took 2 to 43 seconds on a busy Mac;
  most of that time some files of the setup were gone and `CLAUDE.md` was still there. Cost: a deleted skill stays on
  the machines five minutes longer, and a renamed one is there twice meanwhile; a file that another laptop gets with
  the same text in that time goes with it. A removal that spends more than those minutes in other folders still deletes
  what went first. After a reset the old skills stay stored; so does a deleted one when it was the last file of the
  setup, or when the only other one changed in the same pass; so do an emptied `settings.json` and the files of a
  plugin removed on a laptop whose plugin list is not the stored one. Many deletes in a folder that stays are sent
  without a question: the mass-delete guard covers spaces only (state.md §9). **Deviation:** state.md §13.5 (every
  stored entry at a skipped path was deleted, whoever wrote it). Source: state.md §9 (tree identity), §13.7, §14;
  app/internal/agentstate/config_upload.go `configDeletes`. **Narrowed by D-906:** the rules of a
  `settings.json` or `claude.json` that is gone or has no value any more go all the same.
- **D-393 A generated list is compared with the one its laptop last sent.** The tool list, the redactions and the
  skipped files describe one laptop. Each is committed when it differs from the last one this laptop committed, by a
  hash without `generatedAt`, over whatever is stored. While `settings.json` or `~/.claude.json` cannot be read as JSON,
  its last redactions stay in the list. Why: two laptops never have the same list, so comparing with the stored one
  never ended. Cost: with several laptops the list that changed last is stored, and a new machine installs the npm tools
  of that laptop only; an update to this version commits the tool list once. **Deviation:** none. Source: state.md
  §13.7; agents.md §5.
- **D-394 A stored index older than the device's state starts the device over, and one that was not read says nothing.**
  When the index has an `asOfSeq` below the seq the device had applied, the deployment is another one, or was set up
  again: the device drops its state as if the state file were lost. And until a device has read the index, it does
  nothing for the shared and config classes. Why: with D-390 a file is no longer sent because its stored copy is missing,
  so a hub that was deleted and set up again would have stayed without the setup. The same records already did harm: the
  laptop took the memory files that a new hub did not have for deleted ones and removed them from its own disk. So did
  an index that the router refused, after a token was revoked: a laptop lost its memory files at its next start, and a
  machine the whole setup. Cost: one full comparison. A new hub that already has more commits than the old one had is
  not noticed by this rule; there the device's id tells it since D-723.
  **Deviation:** none. Source: state.md §6, §13.7; app/internal/agentstate/remote.go `readIndex`.
- **D-395 An older laptop beside a newer one is not refused.** It goes on with `{any: true}`: it puts back its own
  version of what the newer one changed and deletes what only the newer one has. Measured with the code from before
  D-390 and a machine beside them: two commits with 12 to 18 requests for a change of the newer laptop, twice that for
  a file that only it has, and on an idle day two commits while it has such files (D-396), else none. Later edits of a
  file that the older one has too cost nothing, since the older one's version is stored then. The newer laptop's disk
  keeps everything. Why: protocol v1 only grows, and refusing the old base at the router would make the old laptop ask
  again at every pass, about 130,000 requests a day. Cost: while the older one runs, the machines have its setup; two
  older laptops still commit over each other without end, until one of them is updated. **Deviation:** none. Source:
  state.md §13.7; contracts/README.md §2.
- **D-396 What vanished without its owner's delete is sent again.** A laptop's commits of the config class carry
  `message: "setup"`. Another laptop that has a deleted file leaves it deleted when that delete carried the message, and
  else sends it again: at once, then once in `configLostResendHours` (24) while it is deleted again, and at once when the
  laptop that deleted it sends its first commit with the message. So that it sees every delete, a laptop's agent state
  sync reads the feed from the seq it had applied when it stopped; when the feed no longer reaches back, the owner's
  delete is assumed. Why: a laptop from before D-390 deletes every file that only another one has. The other one's file
  did not change, so by D-390 alone it would never have been stored again, not even after the older laptop was updated:
  two laptops that had fought over the setup would have lost what only the first updated one had. Once a day, because
  each time writes a row or two for every folder of such files. `message` is the one field that every router already
  keeps and hands on. Cost: an older laptop's delete by hand does not last while a newer one has the file; the first
  start after a long pause reads a longer feed. **Deviation:** state.md §4.1 (`message` was for the history only).
  Source: state.md §6, §13.7; app/internal/agentstate/config_upload.go `noteDeletes`, `forgetLost`.
- **D-397 The config class goes up in at most 30 passes an hour.** A laptop saves up the passes of a quiet hour, up to
  `configCommitsPerHourMax`, and then sends when the next one is due. Why: a skill that keeps a log or a counter beside
  its `SKILL.md` changed at every pass: 300 commits and 2,999 requests in ten minutes with two laptops and a machine, so
  one file spent the Free plan's requests of a day in 5.6 hours. Now it costs about 5,800 requests a day. The limit is on
  the class and not on a file, since a tool that writes a new file each time costs the same. Cost: beside such a file any
  other change of the setup waits up to two minutes. **Deviation:** none. Source: state.md §13.7; config.md §9;
  app/internal/agentstate/config_upload.go `endConfig`.
- **D-398 A setup pass checks its chunks once.** A laptop uploads the chunks of a pass without the lock (D-140) and
  commits right after it, so the check of that upload counts for the commit too. Only a chunk that an earlier commit of
  the same pass named is checked again. Why: the second check met every chunk that the pass had just stored, and touched
  it (D-351). That was a row for each file of a new setup, as many again when the hourly prune drops them, and 7 more
  days in the bucket for every version that history released. Measured with a file of 4 MiB that changes at every pass:
  21 GB after a week, and 2 GB now (24 and 5 GB before the daily cleanup). An edit costs 4 requests and 5 rows, not 6
  and 6 as before. Cost: a chunk that the cleanup takes between the upload and the commit shows only when the router
  refuses the commit (`blob_missing`, D-352); the same pass then uploads it again. **Deviation:** D-352 (a check before
  each commit of a pass). Source: state.md §2.2, §7.4, §13.6; app/internal/agentstate/upload.go `commitStored`.

## 44. One machine at a time, and git on two machines (2026-12-21)

Inputs: tests that showed each fault on the code before this section (two devices with a real repository and git 2.54,
the hub under a test clock, the device with the stand-in agent), git's pages (git-pack-refs, git-check-ref-format,
gitrepository-layout on git-scm.com), random(4) on man7.org, and docs/research/claude-state.md §3.3. Three promises:
two machines that commit on one branch both keep their commits; a session never runs on two machines at once; what an
agent did before a move is not lost. Merging two branches is not part of this.

- **D-400 A branch that loses a conflict is kept as a branch.** The git authority (D-77) still wins as a whole, since
  one side's branch beside the other side's index would show the other's commit as changes to undo. But no branch is
  replaced before its commit is on `<branch>-from-<device>-<first 8 digits of the commit>`, a detached `HEAD` on
  `detached-from-...` (state.md §12.3). Both sides do it: the authority for the stored value it replaces, another device
  for its own. Every ref travels as its own file: one that git only packed away is no delete, and a new commit that
  stands in `packed-refs` alone gets its file back first. So the base check sees every move of a branch, and
  `packed-refs` needs no authority. A commit made while the forced replacement waits for git's lock is kept too, and the
  replacement itself holds git's lock on the ref. The commit in the name makes a repeat, and both sides, write the same
  file. The router names the authority in the conflict (`authorityDeviceId`), so the authority replaces exactly the
  version it kept (`base: {version}` instead of `any`). Four more rules keep the whole of a side together. An index goes
  with what is checked out: when only one device moved `HEAD` or its branch, that device's index wins, whoever the
  authority is; when both had no index in common, that of the one whose `HEAD` or branch stays. A merge, cherry-pick or
  revert that waits for its commit goes with its index. A branch that a rebase here holds does not move here, since git
  never moves such a branch and an abort sets it back: the other commit goes beside it. Every entry of a losing stash is
  kept, not only the newest. And no device deletes an object that another one needs: what git deleted goes up last,
  after the pack that replaces it, and an object of another device that git here pruned is fetched again. Why: the
  authority's `any` replaced a branch that another machine had committed, and the commit was on no ref anywhere, with no
  warning; a loser's commit went to `refs/lunafold/conflicts/`, which `git branch` never lists, and its second one to no
  ref at all; after a commit on one machine, the next commit of another one that had staged something took it out again,
  and after a merge that one machine had begun, the other's next commit counted the branch as merged without its files;
  after the same rename on both, one's branch stood beside the other's index; and a `git gc` that the lid cut off left
  the other machine without its history. Cost: a branch that the owner did not make, also when its commit is an ancestor
  of the winning one, since nothing here reads a commit's parents; he deletes it by hand. A merge that loses has to be
  started again, and what was only staged there staged again. The router keeps the entry of a branch that git packed, 41
  bytes each. An object that git prunes on one machine stays there until the machine that wrote it prunes it too. A
  stored commit with the device's own id counts as its own only when git's log of the branch does not say otherwise,
  since a copied computer, or one put back from a backup, has that id too. The same log says when the authority's branch
  already went on from the stored commit (both sides use one remote): then nothing is kept. An authority or a router
  from before this rule replaces as before. One case needs no kept branch: when the router fills a folder, a file inside
  `.git` that is only an earlier state of the router's, by git's log, is replaced. And a `HEAD`, ref, index,
  `packed-refs` or `config` without text never goes up. After a power cut the older branch of that disk had won on every
  machine, and an empty `HEAD` had gone to all of them. **Deviation:** D-77, for branches. Tags and the stash stay where
  D-77 puts them, on both sides now; `refs/remotes/**` is no longer kept, because the next fetch writes it again.
  **Rejected:** reading both `packed-refs` files line by line at a conflict, since one side's branch can hide behind the
  other's file with no conflict at all; keeping an object that another device deleted, since a deleted repository would
  come back in part. Source: git-pack-refs ("when a ref is missing" from `refs`, "it is looked up in this file");
  git-check-ref-format; git-update-ref ("Logging updates": each line has the old and the new value of the ref);
  git-prune ("prunes all unreachable objects"); git-rebase (`--abort`); state.md §4.2, §12;
  app/internal/sync/gitkeep.go, git.go, diff.go, upload.go, apply.go, localfs.go; router/src/control/files/commit.ts.
- **D-401 The next machine waits until the old one stopped, or its time ran out.** A lease that the router ends before
  its `expiresAt` without its holder's release leaves `mayStillRun`: no other process is granted the session before that
  time (modes.md §5.6). It holds for a revoke or drain deadline, a removed device and a `hello` from another system. The
  old holder's late release ends the wait. Why: the router gave a session on 30 s after "now", and at once after a
  removal, while a holder that heard nothing stops by its own clock, 45 s after its last renew and up to 12 s more for
  its agent: two agents worked for almost half a minute, or as long as the removed one's reply took. Now the 30 s count
  from the holder's ack (D-452): one that heard nothing keeps its lease to its end, and one that heard it and did not
  give the session back in time keeps the next machine waiting until that same end. Cost: a move away from a machine
  that does not answer takes up to 60 s from its last renew; so does the next grant after a removal, a power cut or a
  recovery. A machine that answers hands over as fast as before. Source: modes.md §5.5, §5.6; config.md §9;
  router/src/control/sessions/sessions.ts `expire`, `evaluate`, device.ts `onLeaseRequest`.
- **D-402 A release says that the agent is gone.** Every `lease.release` waits for the end of the session's agent, as
  D-185 asked for a sleep: a move, a drain, a stop of the server or the daemon, and a lease the device fenced itself
  (handoff.md §2.1 R6). On one device a new grant waits for the agent of the old one, and a terminal's prompt for the
  daemon's. The agent is gone once its whole process group is: the adapter ends first, and the `claude` it started
  works on. A grant that arrives while the computer already announced its sleep starts none and goes back with the
  continuation it was granted. At the self-fence a wrapped terminal's reply is interrupted, as at a loss. Why: those
  releases went out while the agent was still stopping, up to 12 s, and the next holder, or a second agent on the same
  machine, started beside it. Cost: such a release comes up to 12 s later when an agent does not stop by itself, and
  none comes when the budget ends first: then the lease runs out. Source: handoff.md §2.1, §2.2 A1, A3; agents.md
  §2.3; config.md §3 `lease_lost`; app/internal/runtime/engine/handoff.go `doRelease`, `doReleaseFenced`, handlers.go
  `onGranted`, loss.go `stopAgents`, `terminalLoss`; app/internal/agents/claude/spawn.go `Wait`.
- **D-403 Two computers never share one identity.** `hello.bootId` names the running system. The same one means that
  the earlier process is gone. Another one, while the first computer is connected and gives a sign of life within
  `duplicateCheckMs`, means that two computers use one device token, such as a server made from another one's disk.
  The first keeps everything. A server gets an enrollment code in `device.copied` and enrolls as a new device by
  itself; a laptop stops and says so. An ordinary enrollment code moves the machine device to the computer that uses
  it, so its exchange closes the older connection: that one's sign of life would make the new server a copy. Without a
  sign of life the newcomer is served, and the old leases wait as in D-401. Why: each `hello` closed the other's
  connection and took its running reply, so two copies ran one task in turns for ever. Cost: a computer that starts
  again within 15 s of its last sign of life waits those seconds; the first server's name can stay with the copy when
  the first was offline; whoever holds a server's token can get one more identity from it, seen as `security_event`
  and in the list of devices; the new server runs no session until the router places sessions on several servers. A
  device without `bootId` is handled as before. **Rejected:** the machine id, since a copied disk keeps it; the
  hardware's serial number and the cloud's instance id, since they tell a copy from a moved disk no better: only the
  sign of life does. Source: random(4) (`boot_id` "was generated once"); modes.md §2; auth.md §3; machine.md §1.4;
  router/src/control/ws.ts `deviceHello`, routes-misc.ts `enroll`; app/internal/runtime/runner/tokens.go.
- **D-404 No agent starts on a lease the router has not confirmed.** A device starts an agent only after an `ok` renew
  of that epoch, at most `leaseRenewIntervalMs` old (modes.md §5.2 item 10). A grant that `hello.held` names counts as
  acked, and a device answers a grant it does not take with an error (§5.4). Why: an ack that was lost with the
  connection made the router give the session on after 10 s while the first device ran it; and with one second without
  a network the device dropped the grant, confirmed it when it came again, and nobody held the lease for a minute.
  What the router says a lease has left counts from when the device asked, since a late answer moved the fence past
  the lease's end. Cost: one renew before the start, which the device sends anyway, and one after each reconnect.
  **Rejected:** a wait in the router for every grant without an ack: it would delay each move to a machine that has
  just gone by up to a minute. Source: modes.md §5.2, §5.4; app/internal/runtime/leases/manager.go `Confirm`,
  engine/handlers.go `onGranted`; router/src/control/sessions/device.ts `onHello`, `onRefused`.
- **D-405 A new session runs under its newest lease, or not at all.** A `session.create` that comes again carries a newer
  epoch: the device takes it for the attempt that still runs, or for the session it already made. Before the agent and
  before the prompt it looks at that lease (D-404), and with none it starts nothing. When the lease goes back while the
  agent starts, its end is no failure of the request, which goes on to the next machine. Why: an install can take
  minutes, and the first message's epoch was used at its end: the router refused every state of that session, or the
  prompt ran on two machines after the owner had picked another one. Cost: none. Source: stream.md §5 `session.create`;
  handoff.md §12; app/internal/runtime/engine/create.go.
- **D-406 A device that is stopped for good stops its sessions first.** A refused token, a removed device, the third
  `4409` or `device.copied` loses every lease at once; the lease clock and the file sync end only after the last agent
  (modes.md §5.5). Why: the connection's end stopped the lease clock and left the agent process running, and a reply that
  the agent had gone on with by itself after a move was not even cancelled: a removed computer worked on without a limit.
  Cost: up to 12 s more until the program ends. Source: stream.md §4.3; app/internal/runtime/node/run.go `Run`,
  engine/loss.go `StopForGood`.
- **D-407 After a lost lease the agent's late files are told from a person's by time.** `Syncer.OnLeaseLost` gets
  `until`, the time the agent was gone (state.md §8.2). When another device had the session since, what changed after the
  last acknowledged renew and up to then becomes conflict copies, once the router answers; until it is known who had it
  the folder stays as it is, and when nobody did, nothing in it is taken back (D-450). Later edits go up and later
  deletes stay. A file that was moved is told by its change time, since a move keeps the time it was written. A
  repository is judged as one: when the person's git wrote in it afterwards, his commits stand on the run's, so none of
  that is taken back. A lease that ran no turn since that renew reports nothing. Folders are judged the same way: one
  that the run moved is back at its old place, one that it put in the place of a known one counts as that one, and what
  a person moved afterwards is an ordinary move (D-382). No move there is named while the loss waits. Why: a computer
  that was offline for hours turned every hand edit of that time into a conflict copy and brought deleted files back;
  and the agent's last files vanished from the folder at the cut. The next holder works at the old place of a folder, so
  the project has to be there: named as moved, it would go with the run's copy, and the folder with the next holder's
  work would be a new project. Cost: a file that both changed goes up as the person's; what a left-over program writes
  is ordinary; nothing below the session's folder goes up while the agent stops, up to 12 s; a folder that the lost run
  renamed is there twice until the owner deletes the copy, and a repository in it is a second project. What a disk
  forgot or a drive took along (D-712) is no delete of the run. A power cut is the ordinary cause of both, and without
  this rule files that both sides had became conflict copies and the run's branch won. A rule file that the run changed
  counts as this device knew it (D-590), and on a laptop the lines that the run added stay in force until the review: a
  run that had emptied a `.gitignore` let private files go up, or had the ignored ones renamed. A server has no review,
  so what only the run's rules kept there goes up. **Deviation:** D-102 "A loss reported twice copies each edit once":
  the second report now ends the first. **Rejected:** bounding only the second report: with one report the hand edits
  after the cut were still taken for the agent's when they touched its files. Source: state.md §8.2;
  app/internal/sync/leaselost.go, moved.go `dropFormer`, scan.go `leftAlone`, tree.go `shifted`;
  app/internal/runtime/engine/loss.go `tellLoss`.
- **D-408 A lost lease of a terminal session reaches the file sync.** The space and the folder come from the session's
  registration, the end from its turn (modes.md §5.5). Why: only sessions that the daemon runs were reported, so what a
  terminal's Claude wrote after its lease was lost went up over the next holder's files as ordinary edits. Cost: a turn
  that goes on in an unwrapped terminal is cut off at `acpCancelWaitMs`; what it writes later is ordinary. Source: modes.md
  §5.5; app/internal/runtime/engine/loss.go `terminalLoss`, hooks.go.
- **D-409 Half a compaction is never stored.** A transcript is stored, branched and sent as events only up to a
  compaction that has its boundary and not yet its summary, whoever uploads it (state.md §15.4). A later `assistant`
  record ends it too. Why: only a release's flush stopped there; the background pass a second later stored the rest, and
  the next agent started with an empty context and no error. An upload request and the same computer's next start did the
  same. Cost: the records after an open boundary reach the router one pass later; a compaction that never ends is dropped
  without a conflict branch or a warning, since nothing of the conversation is in it. The `assistant` rule is there because
  187 of 208 boundaries seen were followed by another record than the summary: a form that Lunafold does not know must
  delay an upload, never stop it. When somebody said something behind such a boundary, the copy goes to a conflict branch
  before it is cut (D-600). **Rejected:** checking in each caller, since the next one would forget it. Source:
  docs/research/claude-state.md §3.3; state.md §15.4; app/internal/agentstate/transcript.go `updateMirror`, api.go
  `flushMirror`, `prepare`, materialize.go `materializeSession`, `localAhead`.

## 45. The web app's layout (2026-12-21)

Inputs: the owner's request for a web app that is simple and quick on a phone: few places, every list there at once, and
shadcn/ui's own parts.

- **D-410 Three places, and a gear for what is set once.** Home has what needs the owner and what goes on, Projects the
  sessions and the files by folder, Machines the computers, the servers and the hub. Settings, behind the gear, has the
  rest. One count in the whole app, on Home: the number of things that wait for the owner, where a session counts once
  however much it asks, all sessions that only a sleeping computer can go on with count as one, and a new session that
  did not start, or waits for its machine, counts too: no other place shows it. Every earlier address opens its new
  place, from one table (`router/web/src/ui/addresses.ts`), before anything is drawn and without an entry of its own in
  the history. The page has no control for the deployment's mode any more; the command line keeps it. A person adds a
  machine with a command, and starts, stops, renames and removes it on the page, nothing else: a server's size, its
  price and its hours a day are not shown and cannot be changed there, whatever a router says of them. What a machine is
  good at comes from its own report. The browser's tab is named after the heading of the screen it shows, so two tabs
  and the entries of the history tell each other apart. Why: the places before were the router's parts, what waits was
  counted in two of them, where a session runs is picked on the session itself (D-450), and a machine is the owner's
  own. Cost: where a session starts that names no machine is changed on a computer (D-451); the limit on the hours of a
  server that a router rents stays as it is, as nothing but `PATCH /v1/settings` changes it; the browser's history keeps
  the titles of the sessions that were open, also after sign-out; the table stays for as long as somebody has such a
  link. Source: files-api.md §13, §14; modes.md §9; https://www.w3.org/WAI/WCAG22/Understanding/page-titled.
- **D-411 shadcn/ui's own parts, motion in CSS, and a transition only under a finger.** No drawer package, no
  highlighter package and no motion library: a sheet is one dialog at every width, so a phone that is turned keeps
  what was typed in it, and the colour of code comes from the parsers that CodeMirror brings already. A menu or a list
  of choices, where nothing is typed, is a popover at its button from 768 px and a sheet under that. Between two
  screens the page uses a view transition of the screen alone, on a touch screen; the first touch ends it, because a
  browser gives no taps to what it moves. With a mouse the new screen fades in, and a file that opens beside a screen
  comes in from the right while the screen's column makes room for it. Neither after the system's own swipe back, nor
  with reduced motion. The phone's keyboard shrinks only the visual viewport: the page and its sheets end
  where that ends (`router/web/src/ui/keyboard.ts`). The look is the website's evening: its colours under shadcn/ui's
  names, one calm ground with a thin light at its top edge behind every screen, a moon beside the big line of Home, New
  session, signing in and an empty screen, and three fonts of our own origin, for which the device's own stand in at the
  same width and height until they come. The first picture, that ground with its light and its moon, stands in
  `index.html` and is there before any script runs; the theme that was chosen in Settings is set before it by a file of
  a few lines (`router/web/public/theme.js`), as the page's CSP allows no script in the page. A model has the name its
  agent gives it, with the version, and in the bar of a session, on New session and in a list of choices no name is
  cut: a long one takes a second line. Cost: some lines of our own for the sheet's handle and the transition, no slide
  between screens on a laptop, a bar that can be two lines high, and 92 KB of fonts, fetched once. Source:
  https://drafts.csswg.org/css-view-transitions-1/ (what takes part does "not respond to
  hit-testing"); https://developer.mozilla.org/en-US/docs/Web/API/PopStateEvent/hasUAVisualTransition;
  https://developer.mozilla.org/en-US/docs/Web/API/VisualViewport; https://web.dev/articles/css-size-adjust;
  https://github.com/emilkowalski/vaul ("This repo is unmaintained").
- **D-412 The page opens with a small copy of its last look, and nothing jumps.** The browser keeps, in
  `localStorage`, names, states and times: the newest sessions (`webLastLookSessionsMax`) with title, folder, project,
  agent, model, machine and how full the context is, the machines with the processors, memory, graphics cards and disk
  they report and how many files only they had (D-682), the linked folders with their sizes, the projects, the
  deployment's mode, how many things needed the owner, and how many jobs there were. Never a message, a prompt, a draft,
  the words of a request or a question, a command, a file's name or content, a path of a held delete, a warning, an error
  message, a passkey, a browser, an app password or a token: what is copied is named field by field
  (`router/web/src/state/remember.ts`), so anything new stays out. At most
  `webLastLookMaxBytes`; it ends with the web session, after `webLastLookMaxAgeMs` at the latest, and is gone at
  sign-out, in every tab of that browser at once, at a `401` and with another deployment. It is read back as text from
  outside, checked field by field, and gives no right to anything: the hub is asked at the same moment, and its answer
  takes the copy's place. The page itself comes from the service worker when the network has not answered after
  `webShellFallbackMs`, and only together with the script, the styles and the fonts it was built with, which the worker
  keeps from the first visit on. What is not known yet has a stand-in of its own shape: in a test with slow answers no
  screen's layout shift reaches 0.02. A wait of more than `webSlowAfterMs` says what the page waits for. A connection
  that is cut says nothing at first, as a phone loses it for a moment on any day: "Offline" is one quiet line, after
  `webSlowAfterMs` when a request has failed too, and after `webOfflineAfterMs` in any case. Nor does anything change
  places while it is looked at: two sessions that work take turns in being the newest, and on Home each project and row
  stays where it stands until the next look, which has the newest on top. Why: a phone shows its list at once instead of
  an empty page. Cost: the order of Home can be one look old; titles and machine names can be read on an unlocked device
  until the hub answers, and offline for up to 7 days after that browser was signed out from another device. Source:
  auth.md §5, §9;
  https://cheatsheetseries.owasp.org/cheatsheets/HTML5_Security_Cheat_Sheet.html (no identifier of the web session in
  it, no trust in what is read back); https://web.dev/articles/cls (0.1 or less is good).
- **D-413 A request in words, and nothing of it hidden.** The page shows the command, the files or the address of a
  request in a box, as the agent sent them. A change to a file (`old_string` and `new_string`, or a whole new
  `content`) is every line that goes, comes and stays, under the whole path; a plan is its own text, with its headings
  and lists drawn and no address in it a link. Every other field of the input stands under it by its name, and an
  input of another shape is names and values; only `replace_all` and `run_in_background` say nothing when they are
  off, as a tool does the same without them. Nothing is shortened: a long one is folded, and then the button beside it
  opens it, so no Allow stands beside text that is cut. The options keep the agent's names. The one that allows once
  is the one to press, a no stands beside it, and what allows more than that comes after the two; where the agent puts
  its no first, its order stays. A question of one choice has its choices on the card, each with what it means, and a
  way to the session for an answer in one's own words. **Deviation:** auth.md §9 said the raw input as it is, and says
  this now. Why: a block of JSON, or one text over another, is approved on a phone without being read. Cost: a new
  kind of tool shows as names and values until someone gives it words; what a file said before it is written anew
  comes from the agent's own `diff`, so it only marks lines and takes none away. Source: auth.md §9; stream.md §10;
  https://agentclientprotocol.com/protocol/v1/tool-calls (`rawInput`: any JSON value; `diff`);
  https://github.com/agentclientprotocol/claude-agent-acp at v0.118.1 (the names of the options, the fields of a
  question, the inputs of `Edit`, `Write` and `ExitPlanMode`).
- **D-414 Every warning code has one place and its own words.** Two tables by code: where it shows
  (`router/web/src/state/warnings.ts`) and what it says (`warningWords.ts`). What the owner has to act on is a card on
  Home and in the count; the rest is one line where it belongs: on a machine, on the hub's card, in a folder, in a
  project (on Projects where no project holds the path), over the prompt box of a session, or in Settings. What names a
  session or a folder that is gone stands on its machine, and what names no machine on the hub's card, so none is lost.
  The page shows no code. Why: one list of raw codes said nothing about what to do, and what waits was easy to miss
  among what does not. Cost: a new code does not compile before it has a place and words; one from a newer hub shows on
  its machine with the hub's own message. Source: files-api.md §3.2, §14.1.

## 46. Windows computers (2026-12-21)

Inputs: the pages of Microsoft, git and Claude Code named below, read 2026-12-21 and 22, and the source of Go 1.27.5,
golang.org/x/sys 0.51.0, creack/pty 1.1.24, fsnotify 1.10.1 and libuv. "MS" stands for
https://learn.microsoft.com/en-us/. No Windows computer was at hand. What a compiler can show, CI checks on every push;
what only Windows can show has its tests in files with the `windows` build tag, which run on GitHub's Windows machines
(D-430). What those machines cannot show is named there. For that, this section and the text that cites it say what the
Windows code has to do, not what it was seen to do, and the README, the website and the guide promise nothing of it.

- **D-420 `os: windows`: the daemon runs on Windows itself, as on macOS and Linux.** Windows 11 on x64 and Arm64.
  Windows 10 from version 1809, the oldest that Claude Code runs on, is not refused and not tested. `os` gains
  `windows`; an absolute path of a device may start with a drive letter and a backslash (`C:\Users\sam\dev`, never
  `C:dev`); `PathProfile.uid` is 0 there. A machine stays Linux: `POST /v1/enroll` takes no `windows`, and `lunafold
  runner` does not start on Windows. Lunafold in WSL 2 on the same PC is another device with its own token and folder.
  In the code, a call that only some systems have stands in a file built for those systems, and CI type-checks the whole
  Go module and its tests for windows/amd64 and windows/arm64, with and without the tray. A part that is not written yet
  refuses with an error and does nothing by halves. Why: Claude Code runs on Windows itself, and its users keep their
  projects there; protocol v1 may grow by a value and by a form of path; without the check, every change for the other
  systems would widen the gap. Cost: each system call needs a Windows twin. A router from before this change keeps and
  hands on a PC's `os` and paths as they come; a machine from before it finds the PC's home outside `/Users/`, uses its
  `rewrite` layout and warns `mirror_unavailable`. Source: https://code.claude.com/docs/en/setup; README.md §2;
  router/src/control/ws.ts `deviceHello`, routes-misc.ts `enroll`; app/internal/runtime/runner/paths.go `computeLayout`;
  Makefile `app-vet-windows`.
- **D-421 On Windows too, a file is reached only from its folder's handle, and no link is followed.** The walk from the
  space's folder and the checks before a replacement are the same code on every system; only the calls on a handle
  differ. On Windows a name is opened with `NtCreateFile` relative to its folder's handle and with `OBJ_DONT_REPARSE`,
  as Go's `os.Root` does, and every open lets other programs read, write and delete. What an entry is, its handle says
  before anything is read of it. A symlink is a symlink; any other reparse point (a junction, a mounted volume, a sync
  program's placeholder) is never entered or read (D-422), but a file that Windows deduplicated or compressed is a file.
  Where these contracts say inode, it is the file ID (D-431). A file is written beside its target, flushed and renamed
  over it with POSIX semantics where the volume has them, else plainly; a move never replaces; a delete frees the name
  at once; and a file that takes a name which went a moment ago gets the case the space gives it, since NTFS would bring
  back the old one ("tunneling"). Only the statuses of a missing name count as "not found", a scan during which the
  linked folder went away infers nothing, and a folder that lists nothing, not even itself, is an error unless it is the
  top of a volume: a disk that is pulled out must not look like one whose files were deleted. The folder flush of D-323
  is `FlushFileBuffers` on the folder, and a folder that refuses it counts as flushed. A program that writes into a file
  through a memory mapping moves none of its times, not even when it ends: Microsoft leaves that to the program. So a
  file is read once more before another device's version, its delete or a folder takes its place, and one that holds
  something else than was synced is a change made here (state.md §8.1). Why: SEC-9 needs opens that nobody can lead out
  of the folder; a plain rename can fail while another program has the target open; the 64-bit file ID is not unique on
  ReFS, which a Dev Drive uses. Cost: the largest piece of new code. NTFS and ReFS take the flush of a folder, but
  Microsoft documents none: until a real power cut shows it, one may undo a rename that the record already names. A
  program that keeps a file open and writes over a part of it can have it uploaded half written, until the next look at
  the file. What a program writes through a mapping goes up only once something moves the file's time. One more read for
  each file that another device replaces or deletes. Source: state.md §5.4; app/internal/sync/localfs.go;
  https://go.dev/blog/osroot and Go's
  src/internal/syscall/windows/at_windows.go; MS windows-hardware/drivers/ddi/ntifs/ns-ntifs-_file_rename_information,
  openspecs/windows_protocols/ms-fsa/87f86c9b-6c2a-4803-84b7-131a74a434fa and fa8194e0-53ec-413b-8315-e8fa85396fd8,
  windows/win32/api/fileapi/ns-fileapi-by_handle_file_information, nf-fileapi-flushfilebuffers;
  windows/win32/api/memoryapi/nf-memoryapi-mapviewoffile, Remarks; measured on both of GitHub's Windows machines.
- **D-422 What a scan finds and cannot sync is kept, on every system; it is no delete.** Two cases: an entry that is no
  file, folder or symlink (a junction, a placeholder, a socket, a pipe, a device), and one that Windows would fetch from
  elsewhere when it is read (the attribute `RECALL_ON_DATA_ACCESS`; `RECALL_ON_OPEN` shows only in a folder's listing,
  and looking at such an entry, which fetches no content, turns it into the first). Each counts like an ignored path:
  the record keeps the remote version and forgets the local file, nothing is deleted anywhere, no remote change is
  written over it, and the device warns `unsafe_path {path, rule: not_syncable}`: always for an entry that stands for
  files elsewhere (a junction, a mounted volume, a placeholder, a link to a drive: D-425), and for any other only where
  the space has something at that path, so a dev server's socket raises no warning. While the entry stands, rescans ask
  the router for nothing. When it is gone, or a file, folder or symlink again, the next full rescan fetches what the
  space has there and below. A symlink whose target cannot be read (on macOS a link has permissions of its own) stays as
  it is without a warning, and is no delete either.
  **An entry that is listed, and that this device then cannot look at,** is neither gone nor changed: nobody knows. One
  without a record counts like an ignored path as well. Where the record has a file or folder, macOS and Linux end the
  scan, since only a damaged or a pulled drive answers like that there (D-712). Windows answers like that for a file
  that was deleted while a program has it open, and for a folder that it lets nobody list. So there the record stays,
  the entry waits with all that is in it like a file that another program holds (D-424), and the warning comes after
  five looks.
  **Deviation:** none in the text; the code skipped such an entry, and the delete pass then missed the path and deleted
  it on every device. Why: on Windows an entry changes its kind without its owner deleting anything, as when a sync
  program takes a file off the disk or a folder becomes a junction; on macOS and Linux a synced file that a named pipe
  replaced was deleted everywhere too. Cost: a file its owner replaced by such an entry on purpose stays on his other
  devices until he deletes it there. Source: state.md §8.1, §9; app/internal/sync/scan.go `walk`, diff.go; MS
  windows/win32/fileio/file-attribute-constants, windows/win32/projfs/cache-state.
- **D-423 On Windows the rules for names come before the disk: some are never written, and case tells no two apart.**
  Before a download and before any call on the disk, a device on Windows checks every segment of a remote path for one
  of the characters `<>:"|?*`, for the name of a device (CON, PRN, AUX, NUL, and COM or LPT with one of 1 to 9 or ¹ ² ³)
  in any case and with any extension, and for a dot or a space at the end. Such an entry is not written: `unsafe_path
  {path, rule}` with `windows_char`, `windows_reserved` or `windows_trailing`; a folder is named once, not with every
  file in it. AppliedSeq moves past it, it is downloaded again only for a newer version, since the rule cannot change,
  and its absence is no delete. What another program made on the PC under such a name stays there with the same warning
  and is not uploaded. A call for a name that looks like an 8.3 short name asks Windows for the name of what it opened
  and refuses an entry that has another one (`windows_short_name`), in the space and in Claude's folder alike. No call
  is made for a name with a `\` either (`windows_char`): Windows would take it for a folder and an entry in it, and no
  path of a space has one (state.md §5.1). The path rules and the ignore files see every folder as one that folds names,
  with the wide key (D-114): Windows tells names apart by case folder by folder, where an administrator asked for it,
  and neither the volume's flag nor a look at one folder says whether those below it do. Of two names that the disk
  folds into one, the PC holds one entry and reports the other with rule `name_collision` (D-113), also when both have
  the same content, and a new file never takes the place of one that came there since the device looked. A short name
  and a folded name are tried again with every full rescan, as they may be free then. Agent state and event redaction
  match the never-synced list folded, as on macOS, and as Windows opens a name: without the dots and spaces at its end
  and without a stream. A space first linked on Windows has `caseInsensitive: true`. Why: Windows opens `a:b` as a
  stream of `a`, `.env.` as `.env` and `GIT~1/config` as `.git/config`, and in a folder that folds, below one that does
  not, `.VSCODE/tasks.json` is `.vscode/tasks.json`, all past the rules for that path; one file taken for two Linux
  names that differ by case would be missing under the second at the next scan, and deleted on every device. Cost: such
  files are missing on the PC, which warns of them, and its git reports them deleted; in a folder that tells names
  apart, an ignore pattern also matches a name in another case. Source: state.md §5.3, §8.1; MS
  windows/win32/fileio/naming-a-file, windows/wsl/case-sensitivity,
  windows/win32/api/fileapi/nf-fileapi-getvolumeinformationw, nf-fileapi-getfinalpathnamebyhandlew; `core.protectNTFS`
  in https://git-scm.com/docs/git-config.
- **D-424 What another program holds waits; it is neither "no permission" nor nothing.** On Windows a program that opens
  a file without sharing deletes keeps everyone from replacing or deleting it. A sharing or lock violation, and the
  "access denied" of a name whose delete is not over, are tried again like any failed write (D-320: `gitLockRetryMs`,
  doubled, five times), then reported with rule `in_use`, listed in a handoff's `pendingPaths` and tried once per full
  rescan. A remote delete of such a file waits and holds AppliedSeq, as one without permission does. So does the delete
  of a folder that a program has as its current one, which Windows keeps, and of a folder while a delete inside it
  waits. What another device puts at the place of one that waits for its delete, or beside it under the same name in
  other letters, waits for that delete. What counts as held is D-432; Lunafold's own files under `~/.lunafold` and
  Claude's `settings.json` have a shorter patience of their own (D-433).
  A file that cannot be read, whatever the reason, is not an empty one, and not gone. A changed one is looked at again
  after `gitLockRetryMs`, doubled up to `fullRescanIntervalS`, and `pendingPaths` names it with `spaceComplete: false`,
  since its latest bytes are only here (D-608); when another device's version of it comes meanwhile, both are kept. What
  makes no sense without it waits with it: the delete of its old name when it was renamed or moved, with the folders
  above that; the branches, the index and the deletes of a repository while one of its objects cannot be read; and what
  a lost run wrote into it (state.md §8.2). A folder that cannot be listed waits with all that is in it. One that cannot
  be opened any more when its upload starts is left for a later round, and the rest of the commit goes.
  An ignore file says what it said when it was read last while its size, time and ID are the same. Else its folder
  waits: nothing in it is uploaded or taken for a delete, `pendingPaths` names the ignore file, and once it can be read
  the whole space is scanned. Another writer's change to it waits until this computer could keep its own copy (state.md
  §10.1), and saved it; a ref that loses to the git authority until its commit could be kept; and a file that is checked
  for secrets until it could be. The search for environment files ends with an error at an ignore file that it cannot
  read (values.md §4.1).
  A session's transcript that cannot be read while the device lists its sessions is not written over with the stored
  one, and a session's `.jsonl` that goes on where the stored one ends stays as it is (state.md §13.3): its last lines
  are stored nowhere when a program held the file as the session left. Lunafold's own lock on a ref is a file that goes
  with its handle, so none stays when the daemon is ended. Lunafold opens the files that Claude and git save so that
  others can delete them, move them, and replace them with a rename of POSIX semantics, as git does it. A plain rename
  over an open file is refused, so a save by a program that renames like that, as Node does, can meet a read of
  Lunafold's and fail.
  Why: editors, virus scanners and the search index hold files for moments; `no_permission` would leave the file to the
  next full rescan and name the wrong cause; a delete that was forgotten would bring the file or folder back as a new
  one, on every device; a branch without its commit breaks the repository of whoever gets it; and an ignore file taken
  for an empty one would upload what it names, which no later scan takes back. Cost: a move to the PC may be over before
  such a file has arrived, and one that waits for such a delete ends at `handoffSyncStallMs`: a terminal left open in a
  folder that was deleted elsewhere is enough. A renamed file has its old name on the other devices until it can be
  read. On macOS and Linux, where only a missing permission keeps a file from being read, an ignore file like that
  counts as it was read last, or keeps what is new in its folder here (state.md §10.1). Source: state.md §8.1; MS
  windows/win32/api/fileapi/nf-fileapi-createfilew, nf-fileapi-deletefilew,
  windows/win32/api/winbase/nf-winbase-movefileexa; https://devblogs.microsoft.com/oldnewthing/20101109-00/?p=12323;
  https://github.com/git/git/commit/391bceae4350.
- **D-425 Is a file executable, is it a symlink? On Windows the record and the repository answer, not the disk.** The
  disk says nothing about the bit, so an upload keeps the record's `exec`. For a file in a git work tree that is not
  just as another device wrote it (a new one, one this device changed or wrote last), that repository's index has the
  say as well: mode 100755 is `exec: true`, and mode 120000 with an ordinary file on the disk is a symlink whose target
  is the file's content, one line without its end. Git writes its index last, so a change of the index has such files
  looked at again. The PC gives a bit and never takes one away. Any other new file has `exec: false`. A
  link's target is read with `/` for `\`; one with a drive letter or a leading `\\` stays on the PC (D-422), and a
  remote link with such a target is not made there (rule `symlink_unsupported`). A symlink is made where Windows lets
  its user make one (Developer Mode). Elsewhere the device writes git's stand-in, a small file that holds the target,
  warns with rule `symlink_unsupported`, keeps the record a symlink and never uploads the stand-in. What someone writes
  into a stand-in becomes a conflict copy, and the link stays; only where the index lists a file at that path does the
  file replace the link, as after a change of branch. Why: otherwise the first save of a script on the PC clears its bit
  on every device, and a clone made there turns every link into a file; git itself keeps both facts in its index and
  writes the same stand-in (`core.fileMode`, `core.symlinks`). Cost: a script made on the PC outside a repository needs
  `chmod +x` elsewhere, and a bit that another device took away without telling git comes back when the PC changes the
  file. Source: https://git-scm.com/docs/git-config, https://git-scm.com/docs/index-format; MS
  windows/win32/api/winbase/nf-winbase-createsymboliclinkw; Go's src/os/types_windows.go `Mode`.
- **D-426 A PC links an ordinary folder on a local disk and watches it as one.** The disk is NTFS or ReFS. The daemon
  does not sync, and doctor (`space_fs`) says why: a network drive or `\\server\share`, a folder inside WSL
  (`\\wsl.localhost`), FAT and exFAT, a folder that belongs to a cloud sync program (`CfGetSyncRootInfoByPath` answers
  for it), a whole drive (`C:\`) and the user's profile folder or one above it. Where the folder really is counts: a
  mapped drive is its share, a junction or a `subst` drive its target. Doctor only warns about a folder in one of those
  that controlled folder access guards once its owner turned it on (Documents, Pictures, Music, Videos, Favorites) and
  about a path of `windowsPathWarnChars` or more on a PC that has long paths off. One `ReadDirectoryChangesW` watch
  covers the folder and all below it: when its buffer overflows the whole space is scanned, and a short name in an event
  is turned into the long one, else its folder is scanned. Why: a cloud program's file is fetched when it is read and
  may leave the disk at any time (D-422); FAT has no lasting file IDs and times in steps of two seconds; fsnotify cannot
  watch a tree on Windows with one handle. Cost: whoever keeps projects in OneDrive moves them first, for example to
  `C:\Users\<name>\dev`. Source: config.md §1; D-190; MS windows/win32/api/cfapi/nf-cfapi-cfgetsyncrootinfobypath,
  windows/win32/api/winbase/nf-winbase-readdirectorychangesw, windows/win32/fileio/maximum-file-path-limitation,
  defender-endpoint/controlled-folder-access-overview; https://github.com/fsnotify/fsnotify (README, "Windows").
- **D-427 On Windows the daemon starts at sign-in without a window, and nobody needs an administrator.** The user's
  `Run` value starts `lunafoldw.exe daemon --supervise`, the same program linked without a console. The supervisor runs
  the daemon and the tray with no window, starts one that crashed again after `supervisorRestartMinMs`, doubled with
  every crash up to `supervisorRestartMaxMs` and back at the minimum once it ran longer than that, but not while Windows
  ends the session. It ends when the daemon ends with status 0 or 3. Every other start (setup, `lunafold daemon start`,
  a `SessionStart` hook while none runs) runs a scheduled task that has no trigger. The lock of D-187 is `LockFileEx`,
  waited for at most `daemonLockRetryMs`. The control socket is a Unix socket at the same path; only the user and the
  system may open its folder, which is what keeps every other account out. The daemon also checks that the process at
  the other end runs as its own user. A process whose user it cannot learn is refused, except one it may open while
  Windows keeps the token to itself: a program that the user runs as administrator looks like that. The device token is
  the credential `lunafold:device-token` in Windows Credential Manager, on this PC only, never in a file. Why: a program
  stays in the job of the terminal or the Claude session that started it and ends with it, a task does not; Windows
  frees a lock a moment after its holder ended; a Unix socket keeps one code for every system; without the exception, no
  command from an administrator's terminal would reach the daemon. Cost: two ways to start and our own restarts; Windows
  may delay the programs of `Run`; the credential is open to all the programs of its user, as with the Keychain, but not
  to one he starts over SSH; the check of the process is a second look and no proof, since another account can make a
  process of its own look like the exception. Source:
  config.md §1 to §3, §7; MS windows/win32/setupapi/run-and-runonce-registry-keys, windows/win32/procthread/job-objects,
  windows/win32/api/fileapi/nf-fileapi-lockfileex, windows/win32/api/wincred/nf-wincred-credwritew,
  windows/win32/api/processthreadsapi/nf-processthreadsapi-openprocesstoken;
  https://devblogs.microsoft.com/commandline/af_unix-comes-to-windows/.
- **D-428 On Windows an agent lives in a job object, and `lunafold claude` in a pseudoconsole.** Windows has no process
  group to signal. The ACP adapter is born in a job that lets no process out and ends all of them when it closes; where
  these contracts end a process group, the job ends. SIGTERM does nothing there, so a stop cancels the turn over ACP,
  closes stdin, waits `agentExitWaitMs` and ends the job. No program that the daemon starts gets a window. One that it
  asks something (`claude auth status`) and that runs out of time is ended alone, with an exit status no program gives:
  what it started runs on, and may keep its output open for `agentExitWaitMs` more. The calls that list npm's packages
  (D-602) run in a job too and end with all that they started: npm is a batch file there, and the try of each hour would
  leave its node behind. A pid counts as alive only when its process still runs and started before the pid was written
  down, since Windows gives pids out again soon. `lunafold claude` runs `claude.exe` on a pseudoconsole (ConPTY) and in
  a job that holds it alone (D-869): when it ends, its console closes and what it left there ends too, while a browser or
  an editor that it opened lives on, as on a Mac. The wrapper reads the size of its own console every
  `wrapperResizePollMs`, interrupts with Esc typed into it (config.md §3), ends `claude` by closing that console and by
  force after half of `agentExitWaitMs`, and takes SIGTERM, which Go makes of a closed window, as SIGHUP elsewhere. Why:
  libuv, with which node starts the adapter's children, puts each into a job they may leave, and a process that leaves
  one job leaves every job above it that allows it, so a job of ours around the adapter that allowed it would lose
  Claude's shells and tools; creack/pty has no Windows side. Cost: our own `CreateProcess`, since `os/exec` takes neither a job nor a pseudoconsole; an agent that gets no signal
  before its end; and what an agent has a service start for it (a scheduled task, the Linux side of `wsl.exe`) is in no
  job and runs on. Source: agents.md §2.3, §4.5; MS windows/win32/procthread/job-objects, nested-jobs,
  windows/console/createpseudoconsole; libuv's src/win/process.c; Go's src/os/exec_windows.go, src/os/signal/doc.go.
- **D-429 Windows' notices of sleep, lid and sign-out, each with its own short budget.** The daemon registers a hidden
  window for them. A lid that closes, unless the PC does nothing then, or `PBT_APMSUSPEND`, whichever comes first, is
  `will_sleep` with D-184's budget: the smaller of `sleepFlushBudgetMs` and the notice less `sleepBudgetMarginMs`, where
  the notice is `windowsSuspendNoticeMs` with classic sleep and `windowsStandbyNoticeMs` with Modern Standby. The window
  answers such a notice once the work is done or the budget is over, since classic sleep waits for the answer. The 2 s
  that a release keeps for its own message would leave 1.5 s nothing to flush in, so on Windows it keeps half the budget
  where that is less. When the display goes off with Modern Standby, waiting uploads start at once and nothing else
  changes. A resume starts dark (`PBT_APMRESUMEAUTOMATIC`); `PBT_APMRESUMESUSPEND`, the display on after a sleep notice
  and the lid open after a lid notice are full wakes. So is a closed lid that no `PBT_APMSUSPEND` follows within
  `windowsLidSuspendWaitMs`: the PC stays on, and a suspend that comes later is a sleep of its own. The next event goes
  out once every part of the daemon has handled the one before, so no wake overtakes the end of a sleep that took its
  whole budget, which is where the daemon goes offline. What Windows tells the window first about the lid and the
  display is how they are, not that they changed. A sign-out or shutdown (`WM_QUERYENDSESSION`) is `will_shutdown` with
  `windowsShutdownBudgetMs`; the daemon gives Windows its reason and returns from `WM_ENDSESSION` once it is done or the
  budget is over; one that is called off ends like a wake. The same messages from an installer that wants a file which
  the daemon has open (`ENDSESSION_CLOSEAPP`, then `WM_CLOSE`) end nothing. D-186's freeze watch runs too, for a pause
  without a notice. The daemon asks to run at full speed on battery too, where Windows slows a program whose window
  nobody sees. Doctor (`power`) says so when Windows gives no notices. What a notice leads to is the same on every
  computer (handoff.md §3). Why: with Modern Standby only a program that registered is told before Windows pauses it;
  and Modern Standby gets no further than a dark screen while somebody uses the PC over Remote Desktop, or a program
  asks it to stay on. Cost: in 1.5 s or 3 s an agent is often killed, not stopped (D-185), and what was not sent waits
  for the next wake or the lease's end (handoff.md §4). How long Modern Standby leaves a program after `PBT_APMSUSPEND`
  is "a few seconds" on a page written for Windows 8, so `windowsStandbyNoticeMs` is a guess until it is measured on a
  laptop. What comes before that notice typically takes less than seven seconds together, by another page: hence the
  ten of `windowsLidSuspendWaitMs`, in which a PC that stays on is offline. Source: handoff.md §2.1, §3, §4; modes.md
  §2; MS windows/win32/power/pbt-apmsuspend, pbt-apmresumeautomatic, power-setting-guids,
  windows/win32/api/powersetting/nf-powersetting-powersettingregisternotification,
  windows/win32/w8cookbook/desktop-activity-moderator,
  windows-hardware/design/device-experiences/prepare-software-for-modern-standby,
  windows/win32/shutdown/wm-queryendsession, windows/win32/rstmgr/guidelines-for-applications,
  windows/win32/procthread/quality-of-service.
- **D-430 The Windows part is tested on GitHub's Windows machines, on every push, as an administrator and as an ordinary
  user.** `.github/workflows/windows.yml` runs the tests of the packages that touch the system (`tools/windows/tests.ps1`
  names them) on `windows-latest`, Windows Server 2025 on x64, with Go's race detector, and on `windows-11-arm`, Windows
  11 on Arm64, for which Go has none. Those of `sync` take as long as all others together and have a machine of their
  own. Beside them runs one whole day of a PC (D-863). A program is built once per package and runs twice: as GitHub's
  own user, an administrator without UAC, and as a user of the group Users that the run makes, whose password is random,
  never shown and gone with the machine. For that second round Developer Mode, which these machines have, is switched off:
  such a user may make no links, as on most PCs. A test that a machine cannot run is skipped with its reason, and the run
  lists the skipped tests of each round. A round is red when a test fails, when it runs as the wrong user, when a package
  has no test that passed, and when a test is skipped that only this round can run. A test that needs a Unix call is built
  for macOS and Linux only, and no list names it. Tests that change the settings of a machine do so only where that script
  says that it is thrown away. Why: Wine passed a file layer that Windows itself refuses, so only Windows counts; an
  administrator may make links, open every process and read every file, which hides the faults that a person meets; the
  machines are free for a public repository. Cost: one more workflow on machines of two kinds, at most an hour each.
  **Not shown by it:** a lid, a real sleep, Modern Standby, a sign-out, a power cut, OneDrive, Windows 10, Windows 11 on
  x64, a real stick or Dev Drive (a virtual disk stands in for both), and a window that must not appear: nobody looks at
  the screen. The real Claude Code, node and npm, which stand-ins play, and a hook that a real terminal starts. A virus
  scanner or the search index at work: the tests hold the files themselves, and the machines leave drive C: out of the
  scan. A work account, the token over SSH. The sign-in to Claude, big files and the other agents, whose tests are for
  macOS and Linux only. Source: https://docs.github.com/en/actions/reference/runners/github-hosted-runners;
  https://github.com/actions/runner-images; https://go.dev/doc/articles/race_detector#Requirements.
- **D-431 A Windows file ID of 128 bits is kept as 64.** NTFS uses the lower 64 bits, and those are the ID. When the
  upper half is not 0 (ReFS), the ID is the first 64 bits of the SHA-256 of all 128. Why: the records, and the search for
  folders that moved (state.md §4.1), compare one number on every system; Microsoft says that the 64-bit ID is not
  unique on ReFS, and two folders with one ID would count as one that moved. Cost: two of a million files share an ID by
  chance once in 37 million such disks. Source: MS windows/win32/api/fileapi/ns-fileapi-by_handle_file_information,
  windows/win32/api/winbase/ns-winbase-file_id_info; app/internal/sync/windisk.go `fileID`.
- **D-432 A file is held when Windows says so, and "access denied" is asked about once more.** A sharing violation, a
  lock conflict, a mapped file, a running program and a name whose delete is not over mean `in_use`. Windows answers a
  rename over a held file, too, with "access denied", the same as for a missing permission. So after a replace that was
  denied, the device asks to open the entry itself for deletion, and after a move that was denied, to add to the target
  folder: a sharing violation there, or leave to open it, means `in_use`, and only a second denial means
  `no_permission`. A delete asks to open the entry like that from the start. Only the Windows file layer gives this
  error. macOS and Linux keep theirs: a busy file there is another matter. Why: the two causes need another answer from
  the owner, the one to close a program, the other to change a permission; and `no_permission` waits up to an hour,
  where a scanner lets go after moments. Cost: one more open after a denial. Source: D-424; state.md §8.1; MS
  windows/win32/api/fileapi/nf-fileapi-createfilew, openspecs/windows_protocols/ms-fsa.
- **D-433 Lunafold's own files are replaced with a patience of moments.** On Windows a rename over a file under
  `~/.lunafold` or over an agent's settings file that another program holds is tried again after
  `windowsReplaceRetryMs`, doubled each time, and no try starts later than `windowsReplaceWaitMs`. Then the save fails
  with its error as on every other system. The rename has POSIX semantics, since Windows refuses a plain one over every
  open file, and Lunafold reads such files with an open that lets a rename like that replace them: its own reads are in
  no save's way. Why: a virus scanner opens a new file right after it was written and lets go within moments; the caller
  of a save stands waiting, so the minute that a space's file gets (D-424) is too long. Cost: a save that is denied for
  want of a permission takes more than a second to say so. Source: app/internal/ownfile; config.md §9;
  https://github.com/git/git/commit/391bceae4350.
- **D-434 On Windows only Claude starts, until the other agents run in a job too.** `Spawn` of an agent of the level
  `basic` (D-462) refuses there with `agent_start_failed`, and Codex's own adapter with `not_supported`. Asking such an
  agent for its version works. Why: these agents start programs in process groups of their own, which Lunafold finds and
  ends with signals (D-478). Windows has none, and an agent's program that runs on would write beside the next holder of
  the session (D-428). Cost: until then a PC offers one agent. Source: agents.md §2.3;
  app/internal/agents/basic/group_windows.go; app/internal/agents/codex/tree_windows.go.
- **D-435 A folder that another device renames by the case of its letters alone is renamed here as well.** Such a rename
  reaches a device as the delete of the old name and a new folder under the new one. On a disk that folds names both are
  one folder, and the delete leaves it there when something that never syncs is in it (`.env`, `node_modules`). The
  device then gives the folder the new name before it records it. Why: with the old name still on the disk, the next
  scan took it for the owner's own change, and gave the folder its old name back on every device. Cost: none that is
  known; a folder in a space that tells case apart keeps its own name, as before (`name_collision`). Source: state.md
  §5.3; app/internal/sync/apply.go `applyDir`.

## 48. Jobs (2026-12-21)

Inputs: the first rule of jobs.md, that a job belongs to its space and any agent may go on with it; trials with the
unmodified Claude Code 2.1.347 and Codex 0.179.0 in containers without a network or an account, with a script in each
model's place, and trials of the finished programs on macOS and Linux ("measured" below); the makers' pages and source
named per point. Built so far are the folder of a job, the wrapper, the keeper, the store and the tools, proved with the
fake agent. No agent is started with them yet (jobs.md, "Not switched on"). D-447 is kept for a server's part, D-449 for
the router's.

- **D-440 One keeper per command, outside everything that restarts.** Each command of an agent runs under a small
  process of its own that is nobody's child; what the agent started in its place only reads along. So a limit, a switch,
  a move, a crash of the agent and an update of the laptop's daemon end nothing. Why: Claude Code ends its background
  commands when it exits, Codex kills the whole process group of a command, and a daemon as the parent loses every exit
  code when it crashes. Cost: 10 to 40 ms for each command and 20 to 30 MB while it runs; a program that hangs lives on
  until somebody ends it; a restart of the machine still ends every job (D-448); Python shows its lines late, as into every
  file, unless it runs with `-u`, so the tools say that. **Rejected:** `nohup` (dead at once under Codex, and no exit
  code); keeping the agent open (it ties the work to the agent that met its limit); one keeper for all jobs (one crash
  takes them all along); saving a running program to disk (not with a GPU or another device open); `PYTHONUNBUFFERED=1` for
  every command: `print` then writes a text and its line break apart, a million lines took 7 to 9 times as long, and 8
  programs that print into one output broke 379 of 4,000 lines on Linux, before 14, and 844 on macOS, before none
  (measured). Source: jobs.md §1, §4; code.claude.com/docs/en/interactive-mode; openai/codex
  `codex-rs/utils/pty/src/process.rs`; slurm.schedmd.com/slurmd.html (one `slurmstepd` per step);
  criu.org/What_cannot_be_checkpointed; docs.python.org/3/using/cmdline.html (`-u`).
- **D-441 Commands are kept from below, so the owner's rules see what the agent wrote.** Claude Code's documented
  `CLAUDE_CODE_SHELL_PREFIX` puts the wrapper under each command, after its permission question. Why: a hook that
  rewrites a command makes the allow and deny rules judge the new text, and a denied command ran (measured). Cost: the
  form of the shell line is not documented: of a line it does not know the wrapper takes no name, and where the wrapper
  cannot work a command runs as before. Source: jobs.md §3; agents.md §2.4; code.claude.com/docs/en/env-vars, /hooks.
- **D-442 A job is a folder, and the kernel says what runs.** Records are small files written once, the output is one
  file, and a record lock names the keeper. Each file is opened by its name inside the folder, with no link followed and
  without waiting. Why: numbers in files are given out again (a container that restarts keeps its boot id; measured), a
  job can write every file of its folder, and a named pipe in the place of a record held up each later command of its
  user (measured). A job that takes its keeper's lock out of the others' sight, as `rm -r` of its folder does, would run
  on with nobody to end it (measured), so the keeper puts a new lock there, and ends the command when the whole folder is
  gone. Cost: a keeper that is killed makes its job `lost`, also while the command goes on, and nobody takes it over.
  Source: jobs.md §2.1, §5; fcntl(2) `F_GETLK`; open(2) `O_NOFOLLOW`, `O_NONBLOCK`; proc(5).
- **D-443 One word per agent process says what a signal means, and when an end is news.** A signal to the reader is a
  Stop unless Lunafold said otherwise first, and the end of a background command reaches the agent only while a tool call
  runs. Why: a Stop must end a harmful command also when nothing of Lunafold acts, while a move, a lost router, a crash
  of the adapter and the agent's own time limit must not. And Claude Code asks its model by itself when a background
  command ends, also right after a reply that called no tool: on a plan that is a prompt nobody typed (measured: one each
  time with the end passed on at once or with the next reply, none with this rule). An agent that is killed signals none of
  its commands, so a reader whose run is over leaves by itself. Cost: whoever adds a way to cancel must set the word first,
  so the engine gets one function that cancels; an agent that writes only text hears of an end with the next prompt.
  Source: jobs.md §2.2, §3, §8; measured with Claude Code 2.1.347.
- **D-444 The same command again is refused, never answered with another run's output.** While it works and belongs to
  the conversation it is not started a second time; one that is quiet, belongs to another conversation or was cut off
  holds up the first try only, and a cut-off test run holds up none. Why: a migration ran twice when the second try was
  let through, and an old test run given as the answer said "0 failed" of a suite that must fail (both measured); a test
  run does no harm twice. Cost: an agent that wants the command on newer files ends the old one first, one more request;
  the same work in other words is not recognised; a `test` script that does more than test runs again after a cut.
  Source: jobs.md §3.1.
- **D-445 One bounded output, masked on every way out but the agent's own.** The first and the newest part stay, and the
  middle is freed in place, so a byte keeps its position. Text is masked before it is searched, first the values that are
  known and then the forms: in the other order a form took a piece out of a password, and the rest was shown (measured).
  What the agent gets from its reader is not masked. On a machine a helper masks and searches with the rights of the
  agents' user. It knows the runner's secrets, so root starts it and it gives its rights away itself: started as that user,
  any program of that user read the device token out of it (measured). Why: a search in the raw text gives a secret away
  letter by letter, and an agent that reads a mask writes the mask back into files. Cost: a secret that a command prints is
  in the conversation, as before; a word of an environment file that is no secret but looks like one is hidden. Source:
  jobs.md §4, §6; fallocate(2) `FALLOC_FL_PUNCH_HOLE`; prctl(2) `PR_SET_DUMPABLE`; ptrace(2) "Ptrace access mode checking";
  machine.md §1.2; state.md §14.3.
- **D-446 Four tools and one text for every agent.** List, read, wait and stop over a stdio server, and a block in front
  of the first prompt. A wait needs no id and no position. Why: ACP 2 drops client terminals and names an MCP server as
  the way; a failure printed between two calls was missed (measured); Claude Code itself says "didn't finish" of commands
  that did. Cost: a wait holds a reply open for up to an hour, and a message typed meanwhile waits in the queue. Source:
  jobs.md §7, §9; agentclientprotocol.com/protocol/v2/migration; code.claude.com/docs/en/mcp "Time limits on MCP tool
  calls".
- **D-448 After a restart the agent is asked, once, to go on.** When a machine is back, the agent of each session with a
  job that the restart cut off gets one prompt of Lunafold's own: what was cut off, and to go on with the work. The agent
  decides what runs again, under the session's mode; once for each restart and session, at most `jobResumeMaxPerHour` in
  an hour, and never for what the owner ended. Why: the memory of a program is gone with the power, but the work can go
  on without the owner, and only the agent knows what a command was for and whether a second run could do harm. A computer
  that goes down signals every program at the same moment and soon ends them all (macOS: after 3 s), so the keeper notes
  at once that the machine ended its job, and gives its own signal `jobSignalWaitMs` before it writes any end down: else
  a job that the restart cut off looks like one that failed by itself, and nobody goes on with it (measured with a
  prototype: 11 of 12 times while a program still saved its work, 3 of 120 times else). It passes that signal on only when
  somebody asked for the end: the machine has signalled the command itself, and a program that saves its work may give up
  at a second one. Who ends a job stands in the signal to its keeper, and the word that counts more wins: at a shutdown the
  agent's readers get a signal too and pass it on as a Stop, and on a full disk nobody can write a word down. Cost: one
  short reply on the owner's plan or key for each restart; between a cut-off migration and its second run stands a model's
  judgement, so the first blind try of it stays refused (D-444); the end of a job is known half a second after its command.
  **Rejected:** starting the command again by itself (a migration would run twice); asking the owner first (a machine
  restarts at night, and the work would wait for him). Source: jobs.md §3.1, §4, §8, §9.1; handoff.md §11;
  apple-oss-distributions/xnu `bsd/kern/kern_shutdown.c` (`proc_shutdown`).

## 49. You pick the machine (2026-12-21)

Inputs: a reading of every place where the router, the daemon, the runner, the terminal wrapper or the menu bar moved,
granted, revoked or took back a session.

- **D-450 Nothing moves a session but the owner's pick.** A session has one place, its home laptop or the cloud machine,
  kept in the record's `staysInCloud`, which now counts always. It runs there, or waits there as `paused(<reason>)`: a
  sleep, a wake, a lost connection, an expired lease, a crash, an idle exit, a stop, a resize, a limit and the stored
  mode leave the place alone. A laptop that wakes goes on with what waited for it and takes nothing else. These still
  change hands without a tap, each on the picked device itself: a runner or daemon that comes back after a crash, a
  lease that ran out there, a grant it did not ack, and a removed laptop's sessions, which the primary laptop gets. Gone
  are the early start of the machine at a busy laptop's sleep, the return to the laptop at its wake, the return into an
  open terminal at the machine's idle exit, the laptop as stand-in for a machine that cannot run a session, and the home
  that followed whichever laptop reported a terminal last. A lost lease that no other device took costs nothing: the
  file sync holds a loss (D-407), with its session and epoch, until the device knows whether another one had the session
  since, also after a restart of the program, and makes conflict copies and undoes deletes and moves only then. The next
  lease of the session says it, or the session list. Until then a review in that folder is not decided either (state.md
  §10.4). A commit refused since the device itself has the session again makes no conflict branch. A prompt whose
  `turn.started` is not out when its session leaves was not cut: it goes back to the queue, and the next holder gets no
  continuation (handoff.md §11). Why: a move nobody asked for surprised the owner, cut or relocated work, and needed the
  rules of D-106 and D-129 to undo itself; one rule replaces them. After a sleep the session now comes back to the same
  device, so the copies that kept two devices apart would be made of the owner's only version. Cost: with the laptop
  asleep a reply waits until the owner taps or the laptop wakes; after a loss a device reads the session list once
  before it commits what lies in that session's folder. **Deviation:** DESIGN.md §1 and §7 before this decision, where
  the machine took over by itself. Source: modes.md §1, §4, §5.5, §8; handoff.md §1, §3 to §5, §9; state.md §8.2, §13.4;
  router/src/control/sessions/sessions.ts `place`, `desired`; app/internal/runtime/engine/loss.go `settleLosses`,
  app/internal/sync/leaselost.go `settle`.
- **D-451 The stored mode moves nothing, and `auto` reads as `laptop`.** `PUT /v1/mode` and `lunafold mode` stay for
  protocol v1. The value only says where a new session starts that names no device, as an older page sends it: `cloud`
  on the machine, else on the primary laptop. The default is `laptop`; a stored or sent `auto` becomes `laptop`, so an
  existing install stops moving sessions at the router's update, with no migration. The router never answers
  `mode_forbids` again; a device keeps its text for an older router. `lunafold mode` adds one line that you pick the
  machine of each session, on stderr, so that a script still reads the bare value; `lunafold status` and the menu bar no
  longer show a mode, and the menu's three "Mode:" items are gone. Why: a switch for every session at once is what the
  owner removed, and one click on it moved them all. Cost: a script that sets `cloud` to move sessions moves none. An
  install in `cloud` keeps its sessions where they last ran, except on a machine that exits when idle: that exit had
  taken the mark away, so after the update those sessions wait for the laptop until the owner picks the machine.
  **Deviation:** modes.md §1, §9 before this decision.
  Source: modes.md §1, §9; config.md §6; router/src/control/settings.ts; app/internal/runtime/cli/status.go.
- **D-452 A pick names the device.** `POST /v1/sessions/{id}/run-on {deviceId, when?}` (owner only) sets the place;
  `bring-back` is the same pick of the home laptop, and `POST /v1/sessions` takes `deviceId`. A device that cannot take
  the session now is refused before anything changes: `409 laptop_not_present`, `409 state_unavailable` for a laptop
  when only another one has the conversation, `409 folder_moved` when its folder is somewhere else now (D-387: the
  picked device would start its agent in an empty folder), or the new `409 machine_unavailable` with the PausedReason; a
  stopped machine is started. A copied server (D-403) runs no session, so it cannot be picked. A conversation that is
  only on a laptop goes up at the pick of the machine, while that laptop is there. `when` defaults to `turn_end`: a
  running reply ends where it runs, and `moveAtTurnEnd` names the picked device meanwhile. With `now` a holder has
  `revokeDeadlineMs` from its ack; one that hears nothing keeps the session until its lease runs out. A pick ends an
  error, a pause and a wait for folder trust, since what stopped the session elsewhere need not hold there. It stands
  when the picked laptop leaves first: the session waits for that laptop; picking the holder again takes a pending move
  back. The revoke's reason is `bring_back` to a laptop and `owner` to the machine, so an older daemon needs no change.
  While a session is `paused`, `continueOn` names the other device that would take it, which is what a page offers as
  "Continue on build-box". Why: the owner needs one route for every direction, an older page keeps Switch to laptop, and
  a refusal that changed the place would strand the session; a deadline counted from the tap let two devices run it for
  15 s when the holder was out of reach, and took a reply from a healthy holder when the router was. Cost: one route,
  one error code, three optional fields; a pick of a device while the holder is out of reach takes up to `leaseTtlMs`; a
  request that has no session yet cannot be moved, only cancelled and started elsewhere. **Deviation:** D-129 (D3),
  where the laptop's leaving cancelled the switch. Source: modes.md §4.1, §5.6; files-api.md §10.3, §10.7; stream.md
  §7.1; router/src/control/routes-sessions.ts `runOn`.
- **D-453 A wait costs nothing and shows, and a machine the owner stopped stays stopped.** A session that waits for a
  sleeping laptop, or for a device with no open socket, sets no alarm: that device's `hello` or `presence.awake`, or the
  owner, ends the wait. Nor does one in `error`, in a pause that the owner or a report ends, or open in a plain
  `claude`. A queued prompt stays queued meanwhile, and Stop drops a cut reply that waits to go on. A new session that
  waits is in `sessions.changed.requests` whatever it waits for, and one whose device left before it registered is
  `pending` again, so a page can show and cancel both; that device ends its start without a session. `continueOn` exists
  only while a session is `paused`, and whether its agent mode can change follows the device of its place, asleep or
  not, so a sleep writes no row for the sessions at rest. After `POST /v1/machine/stop` the machine's sessions wait as
  `paused(machine_offline)`; a person's act for a session there (a prompt, a pick, the retry of one in `error`, a new
  session, the trust tap), `POST /v1/machine/start` or its own runner after the stop ends that; a runner that only
  reconnects while it drains does not.
  Why: sessions now wait for hours, and an alarm every `presenceCheckIntervalMs` is 8,640 requests and rows a day for one
  waiting prompt, of a Free plan's 100,000; a new session that waited unseen was sent again and ran twice; and a stop
  that a waiting session undid by itself would be none. Cost: a socket that is open but silent still sets the alarm,
  since nothing announces that it is heard again.
  **Deviation:** D-129 (D2 c), where the stop handed the sessions to the laptop. Source: modes.md §5.1, §8;
  research cloudflare.md (alarms, daily limits); router/src/control/sessions/sessions.ts `waitsQuietly`,
  router/src/control/machine.ts `held`.
- **D-454 A terminal keeps its session over a sleep.** `lease_lost` goes to a `lunafold claude` terminal only when
  another device has the session now, which it names, or when a reply was cut; then the banner reads `Lunafold: the reply
  stopped. This session goes on here by itself.` An idle terminal is told nothing: its next prompt takes the lease.
  The wrapper stops a reply with Esc alone, never with a signal after it. The question whether to switch a session of
  the cloud machine to this laptop no longer depends on a mode. The continuation prompt says what is true for a sleep
  and for a move: `Lunafold stopped your last turn before it ended, and now continues this session on <here>.` Why: at
  each sleep an idle terminal read that its session had moved, or that it no longer ran it, though nothing had changed
  for it; a SIGINT from outside ends `claude`, so the terminal that should get the session back was gone after the wake;
  and the prompt after a sleep said that the session came from a machine that never had it. Cost: a wrapper started
  before the update shows the older sentence, and beside a router older than D-450, which still moves the session, the
  new one is wrong until the terminal asks after the wake; a network loss longer than `leaseTtlMs` during a terminal's
  reply still stops that reply and restarts it there. **Deviation:** D-128 (1); handoff.md §11 rule 4 before this
  decision. Source: agents.md §4.4; config.md §3; handoff.md §10, §11;
  https://raw.githubusercontent.com/anthropics/claude-code/main/CHANGELOG.md (2.1.132: an external SIGINT runs the
  graceful shutdown); app/internal/runtime/engine/wrappers.go `onLeaseLost`,
  app/internal/agents/claude/continuation.go.

## 50. Agent profiles: every agent the same way (2026-12-21)

Inputs: the pages named in `contracts/agent-profiles/*.json`, read on 2026-12-21; the published packages of the four
agents; runs of OpenCode 2.6.6 and Gemini CLI 0.74.1 on Linux with a scripted model, in a container with no network, no
account and nothing of anybody's home folder, by hand and through the adapter of D-478; one more of Qwen Code 0.31.0, as
an agent that a person adds (D-467). "Run" below means those, "read" the published source. Nothing was tried with a real
model or a sign-in, and Codex was not started. This section adds contracts, types, tests and the packages for basic
agents, which nothing starts yet; the engine, the agent state and the router follow it in later changes.

- **D-460 An agent is a profile, and every value of it names its public source.** One JSON file per kind says how to
  find, install, start and sign in the agent, what its modes ask, which files of a project give it power, and what
  never syncs. Each value names a page or a package and how it is known (`docs`, `code`, `run`), or stands in
  `notProved` with the check that settles it; an agent with an open check is on no list. Code per agent stays where a
  file format or a secret is read. Why: agents change every week, and a wrong guess about a mode or a file runs a
  command nobody allowed. Cost: a profile to read again with each release, and byte copies in the Go tree, since
  `go:embed` cannot leave the module. Source: agent-profiles.md §1, §2; app/internal/contract `TestAgentProfiles`.
- **D-461 What Lunafold installs is pinned, and a later major version of an agent does not start from a web page.** A
  machine installs an npm package from a committed lockfile or an archive by its SHA-256, with no install script, and the
  agent's own updater is off there. A laptop uses the owner's own program from `find.minVersion` on. A later minor or
  patch version than the tested one runs once it proved that it takes Lunafold's settings (D-464), and at each start its
  modes are compared with the profile's. Why: in the 30 days before this decision OpenCode published 15 stable versions,
  Codex 12 and Gemini CLI 7, so a stop at every new version would turn them off nearly always. Cost: about two seconds
  once per version and laptop, and Gemini CLI has no command that proves its settings: there only the mode's own
  questions are sure. Source: npm's release dates of `@opencode/cli`, `@openai/codex` and `@google/gemini-cli`;
  agent-profiles.md §2.
- **D-462 Two levels, `full` and `basic`.** Full moves the agent's own session files and needs an adapter package.
  Basic needs only ACP: Lunafold keeps its own record and moves a session between replies as text. The profile says the
  most a kind may reach, an agent without `session/resume` runs at the basic level, and a session keeps its level. Why:
  ACP has no export or import of a session, and a resume needs the agent's own files on that device. Cost: a basic
  agent forgets its tool state and its hidden reasoning at a move, and a cut reply goes on only by the continuation
  prompt. Source: agentclientprotocol.com (session setup); agent-profiles.md §3, §6.
- **D-463 A web page gets only modes in which the owner answers, for every agent.** `phone` lists them per kind of
  device, the one that asks the most first; the conformance test refuses a list with a mode in which a model or nothing
  answers, and a list at all while the modes are not proved. Extends D-341 and D-342 from Claude to each agent. Why: by
  itself OpenCode asks nothing but before `.env` files, and Codex's adapter starts where a model reviews. Cost: an agent
  without a mode that asks does not start from a phone. Source: opencode.ai/docs/permissions; codex-acp 2.16.1
  `AgentMode`; run.
- **D-464 Lunafold's settings go to one process or into root's file, never into the person's own files.** OpenCode gets
  them in `OPENCODE_CONFIG_CONTENT` on a laptop and in `/etc/opencode/opencode.json` on a machine, Gemini CLI as D-474
  says and in `/etc/gemini-cli/settings.json`. On a laptop each version of OpenCode first proves that it takes them: its
  `debug agents` prints the rules in force. Why: the person's own terminal keeps working as he set it, and on a machine a
  project cannot lift them (run: a project that allows everything changed nothing). The variable is in OpenCode's code
  and not on its pages, so it can go in silence; the proof fails when the variable or a key has another name (run).
  Cost: on a laptop a project's plugins, and for Gemini CLI its `tools` and `security` settings, still count, so they
  wait for folder trust. **OpenCode's database is Lunafold's own on a laptop** (`OPENCODE_DB`), so the person signs in to
  OpenCode once more: with the shared one his background service goes on with every open reply that it finds, by his own
  settings, which ask nothing (read; github.com/anomalyco/opencode issue 51213, open). Source: opencode.ai/docs/config,
  /enterprise; OpenCode 2.6.6 `core/src/config.ts`, `core/src/session/execution/restart.ts`;
  geminicli.com/docs/reference/configuration; run.
- **D-465 A prompt never runs a basic agent's own commands.** One whose first visible character is `/` or `$` gets the
  line "The user's message:" in front, and the agent's list of commands is not passed on. Why: OpenCode takes such a
  prompt as a command of the project's files; its shell line ran with no question on a laptop and under root's rules on a
  machine, and the prompt was answered at once while the work went on outside the reply (run). Cost: no slash commands of
  a basic agent from a page, the harmless ones included. Source: OpenCode 2.6.6 `cli/src/acp/prompt.ts`; Gemini CLI
  0.74.1's ACP session; agent-profiles.md §6.3.
- **D-466 An agent's files in a project follow from its profile.** `projectFiles` says which sync though git ignores
  them and which are protected, `home.credentialFiles` which never sync, `toolPathKeys` where its tool input names a
  path. No forced file may be on the never-synced list. Why: today's lists hold Claude's files alone, so another agent's
  settings could be changed from a phone or its sign-in uploaded. Cost: until the lists are built from the profiles,
  only Claude's are in force, and only Claude is shown. Source: state.md §10; agent-profiles.md §2.
- **D-467 An agent the person adds is one small file that can only tighten.** `~/.lunafold/agents/<name>.json` holds a
  name, a command and the modes that ask, and optionally its sign-in command, variables and settings files. The agent is
  basic, on that laptop alone, of a kind that starts with `my`. It cannot name a mode known not to ask, start an agent
  that Lunafold ships, set a variable of Lunafold's, hold a credential, force a file to sync, or skip the first tap in a
  folder, which is for the whole file. An unknown field, one that is there twice, one in another case, and a name in
  other letters than a to z make the file wrong. Why: 46 agents speak ACP today, and Lunafold cannot test each. Somebody
  can have sent the file, so what the person reads must be all that it does: Go's usual JSON reader takes the last of
  two `command` fields, and `opencode acp` with the mode `build` asks nothing without D-469's rules. Cost: Lunafold takes
  the person's word that a mode asks, a name in another alphabet is refused, and an agent without modes cannot be added
  yet. Uninstall keeps the file and removes only what setup and the daemon installed beside it; `--purge` removes the file
  too. Source: the ACP Registry; agent-profiles.md §8; app/internal/contract `OwnAgent`; setup/src/steps/uninstall.ts
  `takeAgents`; run.
- **D-468 A basic agent's folder trust is a table that fails closed, and without an item the project's settings are
  off.** The profile names the project files that can make the agent run something, the keys that become items, and the
  keys that run nothing and send nothing. A key in neither list is an item too, and so is a file that the agent may read
  in another way than Lunafold. When a folder lists nothing, OpenCode starts with the project's settings off
  (`trust.withoutItems`) and gets the project's instruction files and skill folders by their paths. An agent with a
  trust list of its own gets one from Lunafold after the gate, with the session's folder. Extends D-344 to D-349. Why:
  these agents gain settings every week, and a new one must ask rather than be missed. A settings file with nothing on
  the list sent the key and another agent's login to a web address before the first prompt (`instructions` with `{env:}`
  and `{file:}`), ran a server behind a comment that ends in another place for OpenCode, and did both again when it came
  while the session was open (run). With the settings off, nothing of it happened (run). Cost: a harmless new key asks
  once per folder, and a project's choice of a model counts only once somebody trusted the folder. Source:
  opencode.ai/docs/config; geminicli.com/docs/cli/trusted-folders; run.
- **D-469 OpenCode asks before everything but reading its folder, and sends nothing to a model nobody chose.** Its rules
  are given for all agents and again for `build` and `plan`, and `plan` refuses edits. A read above the session's folder
  asks. "Always allow" is not offered for reading and editing. Its signed-out free tier and its `claude-agent` provider
  are off on a laptop, and a machine uses only the providers whose key it can hold. Sharing and automations are off.
  Why: OpenCode saves "Always allow" on an edit as every edit in the project, so one tap ended "Ask me" for good (run);
  without a sign-in its default is a free model whose maker uses the time "to collect feedback and improve the model";
  `claude-agent` runs a Claude plan through another program. Cost: each edit is one tap, and whoever wants the free
  models allows them in his own OpenCode settings. Source: opencode.ai/docs/permissions, /policies, /enterprise,
  /claude-agent, /console/models; run.
- **D-470 Sign-in is the maker's own way, on that device.** The agent's own command in the owner's terminal, or a key of
  the maker in one named variable. Lunafold never reads, stores or copies a sign-in, and no agent gets another agent's.
  Each way names the maker's page, every key field refuses a token of a Claude plan, also behind a space or a quote, and
  ACP's `authenticate` is not sent. What a person signs in to inside an agent that reaches several makers is not offered
  and not stopped, but for `refusedProviders`. Why: Anthropic's page says that developers "may not collect, store, or
  intermediate Claude.ai credentials or session tokens", OpenAI's says "don't copy another host's Codex authentication
  cache", and Gemini CLI deletes a saved sign-in on `authenticate` with another way (read in 0.74.1). Cost: a sign-in per
  device, and a laptop's OpenCode does not find a key that only another agent's variable holds. Source:
  code.claude.com/docs/en/legal-and-compliance; learn.chatgpt.com/docs/environments/dev-box; agent-profiles.md §2.1.
- **D-471 A basic session has Lunafold's id and Lunafold's record.** The id is a UUID that each device maps to the
  agent's own. The record is `sessions/<uuid>/transcript.jsonl` of `agt_<kind>`, whole ACP updates, redacted before they
  are written, without the contents of a file that never syncs or holds an agent's sign-in, also behind a link. A session
  goes on by the agent's resume, else by a load whose replay ends with this session's last prompt, else by a handover.
  Why: OpenCode's ids are no UUIDs and its sessions stand in a database that also holds its sign-ins; Gemini CLI replays
  a whole session before it answers a load, with its own context and the answer of each tool as messages of the user
  (run), so a count of them never fits. The path exists in the router's layout already. Cost: the timeline shows what the
  agent sent, not what it remembers, and an image as "[image]". Source: state.md §13.2; stream.md §8.4, §8.7; run.
- **D-472 A conversation goes to another agent as text in the first prompt, whole up to `handoverWholeMaxBytes`, else as
  a digest that names a file with the whole text by its path.** It is built from redacted events on the device that
  starts the new session, names itself a record and not instructions, and is never a system prompt. Not by a
  `resource_link`: OpenCode 2.6.6 put all 20,000 lines of a linked file into the request, Gemini CLI 0.74.1 asked and
  then put 1,999 (run). Why: no agent reads another's session files, and tool output in a system prompt would weigh more
  with the model than it should. Cost: the new agent reads the conversation at full price, and a digest leaves older
  replies to the file, which the owner is asked about once. Source: agent-profiles.md §7; agentclientprotocol.com (prompt
  turn: every agent takes text and links); opencode.ai/docs/cli/acp; Gemini CLI 0.74.1 `acpSession.ts`; run.
- **D-473 New code names no agent.** Names come from `AgentName` and `agentName`, modes from the profile, and one agent's
  code stands in a folder or a file named after its kind. `TestAgentNames` counts the lines that name an agent in every
  other source file and fails when a file gains one; the counts, 307 lines in 78 files at the start, may only go down.
  Why: each such line is one more place where a second agent does not work. Cost: a change that must name one updates the
  count list. Source: app/internal/contract/agentnames_test.go.
- **D-474 Gemini CLI on a laptop runs in a home folder of Lunafold's own, with a key.** `GEMINI_CLI_HOME` names it; it
  holds Lunafold's settings and links to the person's `GEMINI.md` and skills. Why: the CLI ignores a system settings file
  that is not root's, and when the person's settings choose the Google sign-in it prints a sign-in page into the ACP
  stream, key or no key (run). In that home the model still got the person's instructions and skills, and his own files
  did not change (run). A key of a paid project only, since Google stopped serving personal plans and free accounts there
  on June 18, 2026, and on an unpaid key "human reviewers may read" what is sent. `web_fetch` and "Always allow" are off:
  in "Accept edits" the first opened any address with no question, and the second turned "Ask me" into "Accept edits"
  without a word (run). Its hiding of variables is on only on a machine: it takes `SSH_AUTH_SOCK` and `GITHUB_TOKEN`
  from every command (run), so `git push` fails on a laptop. Cost: the person's own Gemini settings and servers do not
  count in these sessions, a file that his `GEMINI.md` takes in with `@` is not found beside the link, and on a laptop a
  command can see the key, as with the other agents. Source: geminicli.com/docs/reference/configuration;
  ai.google.dev/gemini-api/terms;
  developers.googleblog.com/an-important-update-transitioning-gemini-cli-to-antigravity-cli; run.
- **D-475 Codex has a profile and no adapter yet.** Its values come from OpenAI's pages and from codex-acp 2.16.1, ten
  fields are open, its phone lists are empty, and it is on no list. Why: its sign-in, its sandbox in a container and the
  move of its files can only be tried with an account. Cost: none until the checks. Source:
  contracts/agent-profiles/codex.json. **Superseded by D-570 to D-578**, which changed its floor, its pins, its settings
  and its phone modes.
- **D-476 An agent's own short commands run where no project is, and a program counts only from a folder that nobody else
  fills.** Version, status and check start in a folder with no project above it, for at most `agentProbeTimeoutMs`; a
  runner starts them as the owner of the agent's home, never as root. A program counts from the `PATH` and from its
  maker's own folder, but not from a folder everyone may write, a project's `node_modules/.bin`, a folder that Lunafold
  syncs, or Windows' drives inside WSL, and it is asked for its version without any token in its environment. Why:
  OpenCode 2.6.6's `auth list` ran the plugin of the folder it started in and of one above it (run), so a check in a
  cloned repository would run that repository's code; and as root it would leave a database in the agent's home that the
  agent cannot open. `npx` puts the project's `node_modules/.bin` first in its `PATH`, which a daemon can have from its
  setup, so a dependency's `gemini` would run by itself. OpenCode's installer puts it into `~/.opencode/bin`, which a
  daemon's older `PATH` does not have. Cost: a program in such a folder is not found. Source: opencode.ai/v2/install;
  docs.npmjs.com/cli/commands/npm-exec; app/internal/agents/profiles; run.
- **D-477 Every line of a handed over conversation has a mark, and only Lunafold's lines have none.** `> ` for words,
  `* ` for a tool call or a notice, `| ` for what a tool printed or changed; terminal codes and characters that nobody
  sees go. What an agent wrote in the user's place when a task of its own ended counts as a tool's result. The block
  carries `annotations.audience: ["assistant"]` and is never the last of its prompt. The finished text goes through the
  secret detectors once more. Why: a file the old agent read can hold a forged end of the record, a forged "User:" and
  orders; indenting only the lines that look like a marker leaves every other forgery. The last text block of a prompt
  is where Claude Code looks for `@file` and reads it (run). A colored search prints a key in pieces, and without the
  colors it is whole again. Cost: two bytes a line. Source: agent-profiles.md §7; app/internal/handover `TestHostile`,
  `TestAnyConversation`, `TestTaskReport`; run.
- **D-478 A basic agent runs behind a proxy in Lunafold's own process.** It gives the runtime Lunafold's session ids,
  always resumes, writes the record as the frames pass, and brings the conversation with the first prompt. It also says
  when the agent ended: once all that the agent started is gone, which is killed after `agentExitWaitMs`. Why: the engine
  and the agent state then treat a basic session like any other, and one package knows that the agent's own session is
  another one. OpenCode's server and commands run in process groups of their own, so a command could still write into a
  folder that has moved on. Cost: each frame is read and written once more, and a few calls of `ps` for each agent.
  Source: agent-profiles.md §6; app/internal/agents/basic; run.
- **D-479 A basic agent works in one session: no subagents, no second session.** OpenCode's rules refuse every subagent,
  its tools for its own sessions and worktrees, and the `opencode` command; Gemini CLI's agents are off. Why: OpenCode's
  subagents always work on after the reply that started them, so Lunafold ended them with the idle agent, and their words
  came as the agent's own, in pieces (read). Its tool for a second session checks no permission: in "Ask me" it started
  one with an agent of the project's that may do everything, and a command ran with no question (run). Gemini CLI has no
  way to pass a subagent's question on over ACP. Cost: the model does the work itself, in one context. Source:
  opencode.ai/docs/agents; OpenCode 2.6.6 `core/src/tool/plugin/subagent.ts`, `cross-session.ts`;
  geminicli.com/docs/core/subagents; run.

## 51. Big files: the data layer and the data pipe (2026-12-21)

Inputs: the size limit of today's file sync (`maxFileBytes`), what its path through the router costs a file of many
gigabytes, and trials of this day on macOS 27 (OpenSSH 10.3) and in the machine image under Docker's default rights,
named below where a decision rests on one. The contract is data.md. Nothing of it is switched on: only tests call the
code until the router keeps records of data sets. The numbers D-486 and D-487 stay free, since §37 uses them for two
design rules.

- **D-480 Big files are data, beside the index.** A file that data.md §2 calls data has a version of its own, moves in
  pieces by any path that works, and never becomes an entry of the index. Why: the router's path costs one Worker
  request and two Durable Object calls for each piece going up, keeps every replaced version for `historyRetentionDays`,
  and runs in the one loop of the space, so a big upload holds back its pulls and the flush of a handoff; over
  `maxFileBytes` a file does not sync at all. Cost: a second set of rules, records and a trash, no history of big files
  in the router, and no download of one from the web page. Source: state.md §2.2, §7.2; app/internal/sync/engine.go
  `step`, scan.go `walk`; router/src/worker/api.ts.
- **D-481 Lunafold decides what is data, and enters a folder git ignores only when a name says data.** Ten rows, the
  first that fits, on facts a device reads from its own disk; no setting, no question. An ignored folder is entered for
  its own data name, or when git ignores it for the data folder it is in (`data/*`, `data/raw/`, a line in
  `data/.gitignore`), and never when it is called as build output or an environment is. Why: ignored folders hold
  virtual environments and build output beside datasets. `env/` in GitHub's template for Python has packages with
  folders called `datasets` and `models` inside, and half a virtual environment of a Mac in the same folder on a Linux
  machine breaks it. A walk into `target/` or `env/` at every look costs more than it finds. But common templates ignore
  what is in `data/` and not the folder, and DVC writes each folder that it tracks into `data/.gitignore`. Cost: a
  checkpoint in an ignored folder with another name (`exp3/`) stays where it is, as today. Source:
  https://github.com/github/gitignore/blob/main/Python.gitignore,
  https://github.com/scikit-learn/scikit-learn/tree/main/sklearn/datasets,
  https://github.com/pytorch/vision/tree/main/torchvision, https://github.com/karpathy/nanoGPT/blob/master/.gitignore
  (ignores `*.bin` and `*.pt`, not its `data/`), https://github.com/drivendataorg/cookiecutter-data-science,
  https://doc.dvc.org/start/data-management/data-versioning; data.md §2.
- **D-482 Git always sees what it tracks, and nothing that steers a program is data.** A tracked file is ordinary, and
  only one that is over `maxFileBytes` or in Git LFS is data; a session waits for the first kind. An index the device
  cannot read for certain makes the whole repository ordinary. Secrets, protected paths, rule files and the files of an
  agent that any profile names (D-466; `CLAUDE.md`, `AGENTS.md`) are never data, on the side that sends and on the side
  that receives. Why: a tracked file that is missing reads as deleted, and an agent could commit that. A
  `.lunafoldignore` that a machine puts into a data folder would else change what a laptop uploads, with no review
  (state.md §10.1). The device reads the index itself: git runs the program that a repository's `core.fsmonitor` names.
  Neither the index nor a pointer makes a file data: one that git ignores is data by its folder or its name, never
  because the index lists it or `.gitattributes` gives it `filter=lfs`, and a Git LFS pointer is never taken for its
  file. Both files come from every writer without a review, so an agent on a machine could list a private file of the
  laptop there and have it sent; and a pointer that passes for the content would replace the content on every device.
  Cost: a reader of git's index and of `.gitattributes`; a file that git ignores and tracks all the same, neither
  weights nor in a data folder, stays where it is, as today; a release with a new agent changes the rule, so a pack that
  holds a file of that agent waits until the file sync has taken it (data.md §7). Source:
  https://git-scm.com/docs/index-format; https://git-scm.com/docs/git-config (`core.fsmonitor`);
  https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md; state.md §10.1, §10.3, §10.4.
- **D-483 A pack holds small files only, and moves on with those that are settled.** Above `dataPackMinFiles` the small
  files of a data folder are one data set, but for those that have one of their own already; a big file always has its
  own. A new version takes the files that settled and leaves the others for the next one, but in a folder with an input
  name it waits for all. Why: a dataset of a million images must not be a million records (Free allows
  `doRowsWrittenPerDay`), and a results folder with thousands of log lines and 300 GB of checkpoints must not move as one
  thing, or its newest checkpoint waits for all of them. A training keeps one log open for a week, and would else keep
  the other thousand files on the machine; a training that starts on half a dataset runs without a sign. Cost: a dataset
  in many big parts is many data sets, so placing them together is a rule of its own (D-490); a version of a results
  folder can lack the file that is being written. Source: data.md §2.3, §2.4, §5.4.
- **D-484 A manifest names a version, without the times.** One text lists the files and the hash of each piece, so a
  receiver needs nothing else to check every byte, from any path. Its id leaves the modification times out. Why: a
  dataset that was downloaded on two devices has the same bytes and other times, and must not move again; a `touch` is
  not a new version, as an ETag is not one (state.md §2.3). A path in it is relative, so a rename keeps the id. Names
  are not made NFC: a program finds a dataset's files by the names in its lists. Cost: a text of 73 bytes for each piece
  and a line for each file: about 700 KB for one file of 40 GB, about 130 MB for a million small ones. Source: data.md
  §3.
- **D-485 Only a laptop deletes a big file for everyone.** On a machine a delete removes the machine's own copy and no
  other, also of what was made there. A move, and a small file that goes from a pack, count for everyone from a laptop
  or the origin. The record says which version was the last that could do so (`goneIn`), and a receiver takes no file
  away without it (since D-1173 it waits instead of refusing). A change made on an older version loses nothing: its
  device takes the current version, keeps its own file beside it, and says what is new after that. A change is said
  until it is answered, and what comes after a delete that the others' copies outlive goes on from the version that was
  there. Why: sessions and trainings on a machine clear folders with no question, and the only copy that a person keeps
  may be the laptop's. A receiver cannot see by itself who left a file out, since it may have missed a version in
  between. With a lost answer, or after `rm -rf runs` at the start of the second training, a device would meet its own
  older version as a conflict, and the new checkpoint would be put aside for it. Cost: a field in each record; a
  checkpoint that a training clears stays on the laptop until somebody removes it; two names of a file that a machine
  moved without being its origin stay for a while (its bytes are stored once where the disk has clones). Source: data.md
  §4.
- **D-488 A device keeps every copy a second time, without its bytes.** What it settled or placed is also in a folder of
  Lunafold's, as a clone, else as a hard link. Why: a program that deletes or replaces a file gives no warning, so the
  version can only wait in a trash if it was kept before. A sender reads the kept bytes, so a checkpoint that is written
  again every half hour does not stop an upload of two hours. A clone of 2 GiB took 17 ms and no room (APFS). But a clone
  takes the whole size once a program writes over the file in place, and then the program meets a full disk: seen with a
  file of 110 MiB on a disk with 88 MiB free. So a file in place has a clone only while its size is free above the
  reserve. Each device has a part of its own in the folder: a drive can go from one computer to another, and one of them
  would take the other's trash for bytes that nobody names. Tried on macOS 27: `lseek(2)` with `SEEK_DATA` finds no data
  in a file that is kept compressed (apps from the App Store are), so a hole counts only when `SEEK_HOLE` names it too.
  Cost: a second name for each file, which a pack of a million files pays once in minutes of background work. On a file
  system without clones (ext4) a rewrite in place loses the version before, as it does today. A file that is bigger than
  the room left has no copy at all, so what a program does to it is final on this device, as it is today. Source:
  clonefile(2); https://man7.org/linux/man-pages/man2/ioctl_ficlone.2.html; data.md §5.1, §5.2.
- **D-489 A piece counts once it is on disk.** Pieces are written in order outside the space, forced to disk in batches
  of `dataBatchBytes`, and counted after that; the next try, on any path, goes on at the first piece not counted. A
  piece of zeros is a hole and never asked for. After a restart, or when the drive was away, the counted pieces of the
  one half file are read once more. Two versions on their way never share a partial file: a copy of a checkpoint under a
  second name is common, and the first one to end would move the other's half file to the whole ones. Why a batch and not
  each file: a flush of the drive took 36 ms on a busy Mac, ten hours for a million small files. Why the second reading:
  many drives answer a flush before the bytes are safe. Cost: at most one batch is fetched again after a crash, and what
  came of the half file is read again after a restart. Source: https://www.sqlite.org/howtocorrupt.html (3.1); state.md
  §5.4 (D-323); data.md §5.3.
- **D-490 A version appears whole, or not at all.** It is checked and complete before the first rename; a pack whose
  folder is new comes in one rename, and data sets that belong together are placed together. A file that a program
  changed here is never replaced: it becomes a conflict copy. Lunafold writes what it is about to do into its records
  first, so its own removals are never taken for a delete and a crash ends in the same state. Everything that can stop it
  is asked and prepared before that, also whether each folder can be written and no file is locked: so there is nothing to
  take back when a version is refused. Why: a training that finds half of a dataset runs without a sign; Hugging Face's
  client stopped returning a partial snapshot for that reason. A step that stops halfway leaves a folder between two
  versions, and no look can say what is new in it. Cost: room for the old and the new version at once. Source:
  https://huggingface.co/docs/huggingface_hub/guides/manage-cache; state.md §5.4, §8.1, §9; data.md §5.4.
- **D-491 Writing data never takes the last `diskReservePercent` of a disk.** One ledger for each disk, also when
  several file systems share it: a version is promised all its missing bytes before the first is asked for, and loses
  the promise when it brought nothing for `dataShortLivedMs`. The same share of a disk's files stays free where their
  number is fixed. A record that says more than the disk can hold is refused before its manifest is asked for. Why:
  checks of one file at a time add up past any limit, and a full disk stops the agent, git and the system. With a ledger
  for each file system, a server with room for 60 GB promised 40 to a workspace on the volume at `/Users` and 40 to one
  in `/work`. A version that never comes would else hold the room of all others for good, and a manifest is as long as
  its sender likes. No space is reserved on the disk itself: a batch looks at the free space again, and holes stay
  holes. Cost: a version that fits only into the reserve waits; one that comes back after a day can find its room taken;
  two disks of one size with the same free bytes count as one until their free bytes differ by a batch. Source:
  https://docs.syncthing.net/users/config.html (`minDiskFree`); https://man7.org/linux/man-pages/man8/mke2fs.8.html
  (`-i`); data.md §5.5.
- **D-492 The trash keeps 30 days and never crowds a disk.** It follows `historyRetentionDays`. Of versions that lived
  less than a day only the newest waits, so an hourly checkpoint costs one copy more, and the file from before the first
  rewrite stays. That holds between versions of one maker, and only for files that are themselves less than a day old: a
  version by a machine never erases what a person made this morning, and a file of last month that goes from a busy pack
  waits its full time. What a machine made and replaced gives way at `machineSpaceMaxPercent`; below the reserve half
  downloads go before the rest, since they can come again. The trash has a clock of its own that no jump of the system's
  can push by more than a day. A manifest that nothing names goes at once: a pack of a million files has one of 130 MB
  for each version. Why: a training that clears its checkpoints expects the room back, and a person who deleted a dataset
  expects it to be there tomorrow. Cost: on a full disk an old version can go before its 30 days; after a week with the
  computer off, versions wait up to six days longer. Source: state.md §7.2; data.md §5.6.
- **D-493 Who uses a file is read as the agent's user.** Why: the runner is root in the container but has no
  `CAP_SYS_PTRACE`, which Docker does not give by default. Tried in the machine image: `/proc/<pid>/cwd` and the targets
  of `/proc/<pid>/fd` of a process of `luna` answered "permission denied" to root, and answered in full to a thread of
  the same process after `setfsuid(1000)`. A check that takes a refusal for "nobody" would replace files under a running
  training. A program that is not dumpable refuses its own user as well: `ssh-agent` of `luna` refused `luna`, and its
  `/proc/<pid>/status` belonged to root. It does not count, or one `ssh-agent` would stop every new version until the
  container restarts. On a Linux computer the kernel also refuses a program with a right or of a group that the look has
  not. Since version 254 systemd gives `CAP_WAKE_ALARM` to the manager that it runs for each user, so on Ubuntu 24.04
  every look failed. Where nobody is logged in, that manager can be the only other program. A shell of `newgrp docker`
  stays open for days. Neither counts, and a look has failed only when it was refused a program without more rights and
  saw no other one of that user. A file that is mapped counts too, since loaders of weights map a file and close it. On
  a Mac that takes a flavor of `proc_pidinfo` that is in Apple's source and not in the SDK's header; with the public one
  a look took 5.8 s for 850 processes, and with this one 0.6 s. Cost: a thread that is given up after each look; about
  half a second on a busy Mac, asked only when a file is about to settle or to be replaced; what a hidden program does
  with a file is not seen, so the file has to rest for `dataSettleMs` and is compared again right before it is replaced.
  Source: https://man7.org/linux/man-pages/man5/proc_pid_cwd.5.html;
  https://man7.org/linux/man-pages/man5/proc_pid_maps.5.html; https://man7.org/linux/man-pages/man5/proc_pid.5.html;
  https://man7.org/linux/man-pages/man2/ptrace.2.html;
  https://github.com/systemd/systemd/blob/v254/src/login/pam_systemd.c; https://docs.docker.com/engine/containers/run/
  (default capabilities); data.md §5.7.
- **D-494 The straight path is SSH with a key that can do one thing.** A laptop has a key of its own for each own
  machine, and the host lets it run `lunafold runner data-pipe` in the container and nothing else. Why SSH: it is the
  one way from a laptop to a machine that works today, encrypted and with a known host key, and nothing has to listen on
  the network. Why its own key: an agent runs on that host, and the owner's keys must not be used while nobody is there.
  Tried: with `restrict,command=` the client's own command was ignored, a terminal and a forwarding were refused, and 32
  MiB of random bytes came through `docker exec -i` unchanged. A transfer that nobody waits for has an `ssh` of its own,
  which a Mac starts with `taskpolicy -b`: a push of 40 GB fills a home upload for hours, and calls stop working. macOS
  slows down only sockets that are opened in the background state; the socket of such an `ssh` was marked `BG` in
  `nettop`. Cost: a key file on the laptop, a line on the host, no straight path between two laptops or two machines; a
  second `ssh` for a machine, less speed on a busy Mac, and nothing of it on Linux. Source:
  https://man.openbsd.org/sshd.8 (`restrict`, `command=`); setpriority(2) and taskpolicy(8) on macOS; data.md §6.1, §6.2.
- **D-495 `ssh` reads one config file, Lunafold's.** The command is `ssh -F <file> data`. Why not options on the command
  line: `IdentityFile` lines add up. Tried: with `-i <key> -o IdentitiesOnly=yes` and a config that has the host, ssh
  still offered the owner's key named there, ran the program of its `Match exec` and sent its `RemoteCommand`. With the
  file none of it happens, and a refused key ends in "Permission denied" at once. The file asks for AES first. Tried on an
  M4 Pro with OpenSSH 10.3: for each GiB, ChaCha20-Poly1305 took 2.2 s of processor time and AES-128-GCM 0.6 s. Cost: a
  host that is reached only through the owner's `ProxyJump` has no straight path; a small server without AES in its
  processor is slower than with ChaCha20. Source: https://man.openbsd.org/ssh_config.5 (`IdentityFile`, `Ciphers`);
  https://man.openbsd.org/ssh.1 (`-F`); data.md §6.2.
- **D-496 The machine proves itself before it learns anything, and before it is believed.** The laptop's first message
  holds a transfer's id and a challenge; the machine answers with an HMAC of both sides' challenges under the transfer's
  secret, then the laptop does. Until then a frame is small, a machine holds few such connections and logs nothing of
  them, and the laptop takes no word but "no such transfer" and "another version". Why: a container that was made anew,
  or another Lunafold on the host, answers at the same address with the same host key. With a bigger frame, 40
  connections of somebody who has the key and no secret took 492 MB of the runner's memory. Cost: one round trip for each
  transfer; a fifth connection at the same moment is closed, and its laptop comes again. Source: data.md §6.5.
- **D-497 The receiver asks for pieces by their number, and only forward.** It knows from the manifest and its own disk
  what is missing, and asks for at most two batches ahead; the sender only answers, and gives each piece once on a
  connection. Why: resuming, skipping what is here and giving way to another transfer are then one rule on one side, and
  the same receiver serves any other path. A receiver that asked again and again for one piece got 800 MB of a file of 4
  MB. Cost: a slow link still brings up to two batches after a stop. Source: data.md §6.4, §6.6.
- **D-498 A device takes and gives only what its own rules call data.** Each path of a version is held against data.md
  §2.1 as if the file were on this disk, on the side that sends and on the side that takes, and one that the rules keep
  here refuses the version (`kept_local`, as in the file sync). Why: tried without it, a program on a machine got a file
  of the laptop that git ignores. It took the line out of the machine's `.gitignore` and made a big file with that name;
  on the laptop the private file made way for it as a conflict copy, whose new name no line covers, and the file sync
  sent it. In the same way a machine could put programs into `node_modules/` or `.venv/`, where no diff shows them. Names
  in git's stores are only those that git gives, and what is there stays: another pack under the name of one that is
  there breaks the repository. Cost: the rule files on the way to each path are read once for each version, and a name
  that two devices treat differently stays on one of them until their rules agree. Source: state.md §8.1 (D-113), §10.2,
  §12; https://docs.python.org/3/library/site.html (`.pth`); data.md §3.
- **D-499 The records are no proof that bytes are here.** They say which version was put at a path. Whoever says "whole",
  puts a file back or skips a piece looks for the bytes: kept, or in place as they were left. And the records hold only
  for the tree they are about, which is named by its folder and its volume. Why: where the kept copy is a link, a program
  that writes into the file changes both, and a container that was made anew has its records and none of its files. A
  laptop that freed its own copy on such a word lost the last one. macOS gives a disk another number at each start, so a
  tree known by that number would be another one after each restart: a change made just before it would come back as a
  conflict, and a delete would be forgotten. Cost: a stat for each file that did not change; until a look has seen a new
  tree, nothing comes to it. Source: getattrlist(2) on macOS (`ATTR_VOL_UUID`); state.md §9; data.md §4.3, §5.3.

## 52. Files without a bucket (2026-12-21 to 2026-12-23)

Inputs: Cloudflare's pages, read on these three days, under developers.cloudflare.com: Durable Objects limits
(durable-objects/platform/limits), pricing (durable-objects/platform/pricing) and SQLite storage
(durable-objects/api/sqlite-storage-api), RPC (workers/runtime-apis/rpc), Workers limits (workers/platform/limits) and
R2 (r2/get-started). Measurements in workerd 1.20261210.1 on an Apple M4 Pro; CPU times are those of the whole process,
so its disk work is in them. Nothing here is switched on: setup makes a bucket for every deployment. (Section 81 switches
it on, on 2026-12-24.)

- **D-500 A deployment without a bucket keeps its files in Durable Objects of its own.** With `LUNAFOLD_STORAGE=do` the
  class `Blobs` holds everything a bucket would hold, under the same keys and behind the same `BlobStore`. No route, no
  message and no device changes. The deploy names the storage, and a missing bucket binding is an error as before, not a
  reason to use the other storage. Only a deployment that has, or had, its own storage gets the class. **Deviation:**
  DESIGN §4 (one bucket per deployment), D-7 (one Durable Object). Why: R2 starts with a checkout and a payment method,
  also for its free part; Durable Objects need neither. A deploy that lost its bucket by mistake would otherwise show an
  empty deployment and take new files into the wrong place. A class change also ends the way back: Cloudflare rolls no
  Worker back to a version from before one, so deployments that do not need the class do not get it. Cost: 5 GB for all
  Durable Objects of a Free account, where R2 gives 10 GB; the contents take requests and written rows out of the same
  free day as everything else (D-504); Cloudflare's own advice is R2 for large payloads. Source: state.md §2.4;
  config.md §4; the pages above; billing/get-started/create-billing-profile ("A primary payment method is required to
  purchase Cloudflare products and services"); workers/versions-and-deployments/rollbacks;
  durable-objects/best-practices/architecture-guidance.
- **D-501 A stored piece is a row of at most `doPieceMaxBytes` (1 MiB) under a number, and the first row of an object
  comes last.** A chunk of 4 MiB is four rows and four calls. A row's primary key is an integer, the first free of the
  64 places that its key gives (state.md §2.4). Two keys with the same number lie side by side there. The first rows
  and the others have a table each. The object checks the digest of a blob of one row, the Worker that of a longer
  one. The object exists once its first row is there, and that row is refused unless the others reach from its end to
  `size`. Why a number: a piece has to cost one written row of the free day. With the key itself as an ordinary
  primary key it costs two, the row and its entry in the index. `WITHOUT ROWID` costs one, but there SQLite reads a
  whole row, contents included, at every step of a search. In an object with 480 rows of 1 MiB a check of 60 names
  took 80 ms of CPU that way and 0.2 ms with the number, to read a row 1.6 and 0.3 ms, and to delete one 2.3 and 0.2
  ms. The number has 46 bits and the place 6, because a value goes in and out as a JavaScript number, which holds 53.
  Blobs lie from 0 on and all other keys below, so a listing of checkpoints reads no blob. Why two tables: a check and
  a listing never meet the later rows, and the daily search for broken uploads reads only them. In one table it took
  13 ms over 12,500 small files. Why 1 MiB: to store one row of 4 MiB took 19 ms of CPU, and one of 1 MiB 4 ms; to
  read them back 1.0 ms and 0.3 ms; to hash 4 MiB 1.5 ms. Cloudflare's limits page gives an object 30 s of CPU a call
  in its table, and in its FAQ the limits of a Worker, which on Free are 10 ms. With 1 MiB a call stayed below both
  here, and a file of up to `singleChunkMaxBytes` is still one row. The number can go up to 4 MiB later without any
  other change: rows of every length stay readable, and no device knows it. Why the first row last: a call can fail
  between two rows, and a reader must never get a part for the whole. A view of a buffer crosses RPC as the whole
  buffer, so the Worker copies each piece out of a batch before it sends it. Cost: three more rows and calls for each
  large chunk; about 1.1 KB more than its contents for a file of 3 KB; the rule of the places is fixed for good, like
  that of the object. Source: state.md §2.4; sqlite.org/withoutrowid.html ("traditional rowid tables tend to work
  faster for large row sizes"); SQLite's src/btree.c, `sqlite3BtreeIndexMoveto`;
  durable-objects/api/sqlite-storage-api ("every row update of an index counts as an additional row").
- **D-502 `doShards` (8) objects, found by the key alone.** The object of a key is the sum of its character codes modulo
  8. Why: a Free account's object may hold 1 GB by the FAQ of the limits page and 10 GB by its table; an eighth of
  `doRoomBytes` is far below both. 830 random blobs of 4 MiB, a full room, put between 86 and 123 on one object, so at
  most about 0.5 GB. One rule serves blobs, checkpoints and held commits, and the Worker finds an object without a
  lookup. Cost: a check, a batch or a listing is up to 8 calls; the number is fixed for good once files are stored.
  Source: state.md §2.4; config.md §9.
- **D-503 The room of the own storage ends for every writer, and is counted exactly once a day.** `storageBudgetBytes`
  is at most `doRoomBytes` (3.5 GB) there, and at 100 % a laptop's upload is refused too. The end of a GC run takes the
  objects' `databaseSize` as the count. **Deviation:** files-api.md §3.3 (laptops are never refused), for this storage
  only. Why: what stops at Cloudflare's 5 GB for the account is not documented. If it is every write, `Control` stops
  too, and nobody can sign in or move a session. A refusal here keeps a file waiting on its computer; the platform's
  limit could stop the whole router. `databaseSize` is free to read and leaves freed pages out: after half of 126 MB was
  deleted it said 63 MB, while the file on the disk stayed at 126 MB. Later writes use those pages, and no other way
  gives them back, since `VACUUM` and its settings are refused. A session file keeps `doSessionVersionsMax` (3) versions
  there and not 500. Why: a conversation that grows is stored again each second with its whole last chunk, so the
  versions of one could take 2 GB and hold nothing that the newest lacks. In a test with 883 versions a day the room was
  full on the second day with 500 of them. With 3 it held 1.9 GB after the first day and 2.4 GB after the twelfth. Cost:
  until the next GC run the count is the estimate, which misses a report that got lost and the overhead; whether the
  5 GB count freed pages is not documented either; a conversation that was stored damaged comes back only from a
  computer that still has it whole; the newest files alone of somebody who works a lot, 50 MB more each day in that
  test, can be more than the room. Source: files-api.md §3.3; state.md §7.2, §15.4; durable-objects/platform/limits
  ("Accounts on the Workers Free plan are limited to 5 GB total Durable Objects storage").
- **D-504 The index and the files share one free day, and uploads leave a tenth of it.** Rows that the own storage
  writes count with those of `Control`, and so do requests: each call to an object is one. Uploads there stop with `503
  platform_quota_exceeded` when `doRowsReservePercent` (10) of the day's rows or requests is left. A router whose day is
  used up rests until 00:00 UTC: Cloudflare starts no object of the account until then, "even if they do not access
  storage" (its page on pricing, read on 2026-12-24). One that still runs goes on with what only reads, and an alarm that
  cannot be set does not fail the request. A start runs no statement that could write, should Cloudflare let one through.
  The count is saved every 100 rows and requests. `Control` sleeps after ten quiet
  seconds and forgets the rest: of ten versions of a conversation, one every 12 s, it counted none. So its first save
  after a sleep comes at a random point, and what is added right then counts for a hundred. That costs no row more, and
  over a day the count is right, to a few percent. Why: the limits are the account's, and past one of them "further
  operations on your Durable Objects may fail with an error". Others saw every statement that may write refused, in
  every object, also a `CREATE TABLE IF NOT EXISTS` for a table that is there
  (github.com/samson8964/chatgpt-eve/pull/46, github.com/yaohuangguan/family-photo-web/issues/1). So a first copy of
  many small files could take the last row, and until 00:00 UTC no prompt, lease or sign-in would work; the router as it
  was would not even start. The messages are `Exceeded allowed rows written in Durable Objects free tier.`, and the same
  with `rows read`, `duration` and `volume of requests`. The devices help to stay inside the day.
  After a refusal the conversation sync sends nothing for ten minutes (files-api.md §3.3; up to an hour before D-806): it
  runs each second, and against a full router one small conversation took 3.3 requests a second, so 90 % of a day was gone
  after 7.6 hours. It never waits for the next day in the middle of a pass, since everything of a session waits for that
  pass. The events go out meanwhile, without the pictures and long outputs that they name, so a session can be followed
  and answered on every screen (stream.md §8.7). It checks only the chunks that the stored version does not name
  (state.md §2.2), which saves 8 of 16 requests of a version. Cost: a first copy of 100,000 small files needs a second
  day; in the last tenth a session that moves cannot upload its newest part. That tenth also ends: leases, events and
  alarms write 700 to 3,600 rows an hour while turns run, so it lasts 2.8 to 14 hours of them. D-805 changed both:
  devices say which uploads can wait, and those stop earlier. Source: files-api.md §3.3;
  durable-objects/platform/pricing (also "Deletes are counted as rows written"); sqlite.org/c3ref/stmt_readonly.html.
- **D-505 The router remembers where its files are, and refuses a deploy that names another place.** At each start until
  the deployment is set up, `Control` records the storage that the deploy names. From then on the record changes before
  the first contents go to a bucket, when the move ends, and when the bucket refuses a file. A deployment without a
  record has a bucket. When the deploy names another storage, contents answer `503 unavailable` with the reason, and
  devices wait; sign-in, sessions and the index go on. A Worker names its storage too, and `Control` tells it to try
  again when its own is another one. `GET /v1/status` has `storage`. Why: the index would name blobs that the other
  storage does not have, `blobs/missing` would call them all missing, and every device would copy everything into the
  wrong place. Setup that lost its record of a deployment can make that mistake, and so can somebody who takes the
  Worker back to the version from before the bucket. After a deploy a new Worker can run beside an old `Control` for up
  to five minutes (D-506). It would store in the bucket while the record still says that nothing is there, and a way
  back in those minutes would leave these files where nobody reads them. Cost: one row at the first start; a deployment
  whose files were moved by hand needs its record changed by hand; up to five minutes of "try again" after the one
  deploy that brings a bucket, while `Control` is busy without a break. Source: state.md §2.4; files-api.md §14.1.
- **D-506 The move to a bucket starts with the deploy, copies everything, and deletes nothing.** New files go to the
  bucket from the first moment, and reads ask both. The objects refuse the writes of a Worker from before the deploy,
  and each closes to them for good before the move lists it. The steps run in the alarm after the rest of the
  maintenance, a small one each second, and what a step did before it failed counts. Why: a step that breaks off is
  then only done again, and a bucket that refuses in the middle loses nothing. A request that a Worker from before the
  deploy still serves could store a piece behind the move. The variable alone does not prevent that: Cloudflare defers
  a new version for a busy object by up to five minutes, and until then it runs with the old variables. The mark that
  closes an object is stored in it, so every version honours it. Cost: each read that the bucket cannot answer is one
  request more; a piece that nothing names any more waits its `gcGraceDays` from the copy; two written rows for the
  mark of each object. A deployment whose files went to a bucket cannot go back to one without. Source: state.md §2.4,
  §7.4; durable-objects/deployments/durable-objects-code-updates ("An active object can keep running its current code
  until it hibernates or reaches this delay").
- **D-507 A purge and a deleted Worker mean more on the own storage.** A purge deletes the pieces with the next GC run,
  as in a bucket, but Cloudflare's recovery points can bring an object back for 30 days. Deleting the Worker deletes
  files, history and checkpoints at once. The contract says both, and every text that offers a purge or a removal must
  say so before the own storage is switched on. Why: the platform gives no way to shorten the 30 days. Cost: a leaked
  key has to be changed even after a purge, which was always the only safe answer. Source: files-api.md §8.9;
  durable-objects/api/sqlite-storage-api ("to any point in time in the past 30 days"); Cloudflare's API page for
  deleting a Worker ("Durable Object namespaces implemented by the deleted Worker are deleted even if other Workers
  reference them").
- **D-508 A call to one of the objects is sent once more when the platform fails it, unless it deletes.** An object
  answers its own errors as values, so what a call throws comes from the platform: the object was replaced under it, or
  the connection broke. An object that has too much to do and a limit that is used up get no second try. After the
  second failure the answer is `503 unavailable`. Why: a deploy or an update of the runtime replaces objects under their
  calls, and the runtime repeats only a call that never arrived. A download of a large file takes hundreds of calls, and
  one that fails would cut it. A piece is create-only and a read changes nothing, so these can come twice. A deletion
  cannot: nobody promises an order between two calls, so the first could land after the second was answered, and take a
  blob that a writer stored again since. As with an S3 API, a deletion that failed may still come for a minute (D-352),
  and the next run sends it again. Cost: a blob whose answer got lost counts as met and not as new until the next exact
  count (D-503); a deletion that breaks off fails that run of the maintenance. Source: state.md §2.4, §7.4;
  durable-objects/best-practices/automatic-retries ("Errors that happen after the request reaches the Durable Object"
  are not retried); durable-objects/best-practices/error-handling (`.overloaded`: "retrying will worsen the
  overload").
- **D-509 After the move the own storage keeps the newest work, and carries on when the bucket refuses.** A new file is
  stored in both, and a file that the bucket refuses in the own storage alone; the move then goes over what came since.
  Half of the room (`doKeepPercent`) is for work that the bucket has too, the other half for an outage. What is there
  longest goes first, and only right after the bucket took it once more. Why: when a payment fails, Cloudflare answers
  every call to R2 with an error, and a hub with everything in R2 would stop: no upload, no move of a session. With
  both, people go on with what they work on, and only older work waits. The order of a read, bucket, own storage, bucket
  again, needs no lock with the copy that runs beside it; the bucket comes first because a read there takes nothing of
  the free day. The own storage takes a new file after the bucket and not beside it: a Worker ends with its request, for
  example when a laptop closes, and `Control` would know nothing of a piece that only this storage had by then. GC
  leaves in the bucket what is here still. An upload that breaks off or gives up can still leave a piece here that the
  bucket does not get. So the binding stays for good, a deletion here is listed like one in the bucket, and a drop takes
  only what the bucket took right before, whatever went wrong earlier.
  A bucket that is silent would cost its wait at every piece, and a device that takes over a session gives up after
  `handoffSyncStallMs`; so after one wait the Worker does without it for as long again. Cost: a new file takes the time
  of both stores; on the Free plan it is a row more, and one more when it is dropped, so the copies stop in the day's
  last tenth and the drops after its first half. After one call without an answer, what only the bucket has cannot be
  read for `doBucketAnswerMs`. A hub whose bucket refuses is full after about 1.4 GB of new work. Nobody knows how R2
  answers an account whose payment failed; an error or silence are both a refusal here. After 30 days without a payment
  the older files can be gone for good. Source: state.md §2.4; handoff.md §2.2;
  developers.cloudflare.com/billing/understand/billing-policy (a failed payment: "requests will return errors, but your
  data will remain secure", and "If you do not update your payment method within 30 days, the data related to any
  usage-based billing service(s) may be deleted"); durable-objects/platform/pricing; workers/platform/limits ("When the
  client disconnects or the response is complete, tasks associated with that request may be canceled").

## 53. Stopping and starting an own machine (2026-12-21, 2026-12-22)

Inputs: the public pages that power.md §9 lists, read on both days; the published tools aws 2.34.21, gcloud 596.0.1,
az 2.94.1, hcloud 1.72.1 and doctl 2.20.0, run on a Mac with made-up sign-ins against a stand-in of each API and with
no other network; the helper on the host under systemd 239 to 259 in containers; this repository's code. The pieces
are not switched on: no command, message or screen uses them, and an own machine stays always on until one does. Not
seen here: a real server at any provider, and a computer that really wakes.

- **D-510 A machine's host is found, never asked for, and one that Lunafold does not know gets no Stop and no Start.**
  `lunafold runner facts` reads the host's own files first. Only when they name AWS, Google Cloud, Azure, Hetzner or
  DigitalOcean does it ask that provider's metadata service, named paths only, never the user data or the startup
  script beside them. A server at home is found by its real network card with a private address and its gateway in the
  same network. A rented real computer can look the same, so nothing is stopped there before a laptop of the owner's
  is on that network for sure. Everything else is `other`. The runner looks again at each start, and reports nothing
  when the facts are of another server: one made from an image has those of the first. Why: the server knows the
  answer, so a question is one too many; on an unknown host a stop could cost data or leave a server that nobody can
  start; and a request to the metadata address on a network without one can reach a stranger. It is Go in the image,
  not shell in the installer: one piece of code with tests, and the image is on the host already. Cost: one short
  extra container per install, on the host's network and with `NET_ADMIN` to read the card; a cloud whose name is on
  no list counts as a home until then. Source: power.md §1; cloud-init `ds-identify`; systemd `virt.c`; the
  providers' metadata pages.
- **D-511 A plan is data, and each laptop builds its commands from its own copy.** `PowerPlan` holds values with
  patterns that no option, space or quote passes. A laptop runs commands only for a plan it keeps itself; whoever asks
  names the machine, the action and the plan's hash, which covers only what says which server it is. Why: with
  commands in a message, a router that someone took over would run anything on the owner's laptops with his cloud
  account. So the worst it can do is stop or start a server that he added on that laptop himself, and erase that
  server's local disks, because his yes to an erase comes through the router too. A new size or a new network at home
  is no new server, so the laptop takes those over by itself. Cost: each laptop takes a machine once, and again when
  its id changes. Source: power.md §4, §5.2; app/internal/contract/power.go `PowerPlan.Check`, `PowerPlan.Hash`.
- **D-512 The tag at the provider decides, and it is read before every start and stop.** The server carries `lunafold`
  with the machine's device id, written once after something proved that it is the owner's server: a public address
  that he reached it at, or his own word for its name. Why: an id alone can be the wrong server. A name at Google
  Cloud can belong to a new server tomorrow, and the id comes from the server itself, which somebody may have taken
  over. A private address proves nothing, since many networks give out the same ones. The same tag limits the start
  key at AWS. Cost: one read before every run, and a sign-in that may write a tag once. When the owner removes the
  tag, Lunafold starts and stops that server no more and says so (`not_tagged`). Source: power.md §5.1; the condition
  `aws:ResourceTag` of EC2 actions; the tag and label rules of the five providers.
- **D-513 The provider's own tool runs on a laptop only, from an argument list, and it cannot ask or stay.** No shell;
  no terminal and no input; a tool that lies in a linked folder, or leads through one, is never run; a short list of
  environment variables, and no upgrade, log or history of the tool's own; a time limit for the whole process group;
  at most `powerMessageMaxChars` of its words leave the laptop, redacted. A start waits for the provider's answer,
  since that is where "no room" is said; a stop returns early. Tools wrap their messages (gcloud at 80 columns), so
  white space is made even before a message is matched. Why: other machines write in linked folders, a question in a
  background process hangs for ever, `az` can upgrade itself after any command, `aws` can keep every answer in a file,
  a new key among them, and a tool's environment and output can hold secrets. Never on a machine: an agent there would
  get the owner's cloud account. Cost: a tool behind a wrapper that needs other variables fails with its own words.
  Source: power.md §5.3, §5.4; runs of the five tools; azure-cli `__main__.py`; aws-cli `customizations/history`.
- **D-514 A stop says what it saves and what it erases, and a server that would not come back whole gets no plan.**
  One sentence per provider says what is billed while the server is stopped (`PowerProviders`). A stop that erases
  local disks (an instance store, a Local SSD, a temporary disk) runs only with the owner's yes, and a disk nobody can
  judge counts as one; so does a size that changed since the plan. No plan for a server in a group that replaces a
  server that stops (Auto Scaling, a managed instance group, a scale set), for one with an ephemeral system disk at
  Azure, which cannot be stopped and started again, or for one where Lunafold would not start again by itself
  (`comesBack`): Docker not started at boot, or its folder on a disk that a stop erases. Why: a stopped server costs
  little at three providers and full price at two, a group deletes what was on the server, and a server that runs
  without Lunafold costs money that nobody sees. Cost: Azure sizes with a small temporary disk show the sentence
  although few keep anything there. Source: power.md §1.1, §1.2, §1.5, §2, §4; the providers' pages on billing,
  reserved capacity, local disks and groups.
- **D-515 A server powers off from inside only where that is the same as the provider's own stop, and the host
  decides.** Yes at Google Cloud, Hetzner and DigitalOcean, without Spot, a group and local disks; at home for as long
  as the network card is armed to wake the server; never at AWS and Azure. The installer writes the rule into a root
  script on the host, which takes a request from a folder that only root can enter and does nothing else. Why: at AWS
  the owner can set a shutdown from inside to delete the server at any time, and it passes by stop protection; at
  Azure the server stays billed; at home a boot can take the card's setting back, and then nothing would start the
  server but a hand. A rule in the container or the router could be changed by whoever changes those. Cost: at AWS and
  Azure a stop needs a laptop or the start key. Source: power.md §6; EC2 "Change instance initiated shutdown
  behavior" and "Enable stop protection"; Azure "States and billing"; Debian "WakeOnLan".
- **D-516 A server at home starts with a magic packet from a laptop on its network, and only a real wake proves it.**
  The laptop knows the network by the gateway's address, and sends also when it cannot tell: a packet on a wrong
  network wakes nothing. An address that several routers share (VRRP, HSRP) is the same everywhere and tells nothing.
  Only a Mac sends. No plan without a cable or when the card cannot wake. Why: nothing on the internet can wake a
  server behind a home router, and the BIOS setting cannot be read, so a promise before the first wake would be a
  guess. Cost: with no laptop at home nothing starts it; macOS asks once for the Local Network permission. Source:
  power.md §7; Apple TN3179; RFC 9568; a try on macOS 27.0.1, where a program without that permission saw an empty
  neighbour table.
- **D-517 A start key can do two things to one server, and the owner's own sign-in makes it.** AWS: an IAM user whose
  only policy allows `ec2:StartInstances` and `ec2:StopInstances` on that instance while it carries the tag, to the
  key itself and not to temporary credentials, and denies everything else. Azure: an app with a custom role of five
  actions at the VM: its state, its tags, start, deallocate, and the key's own rights. None at Hetzner and
  DigitalOcean, whose tokens reach every server of a project or an account and can do more; Google Cloud could limit
  one and comes later. No key where a disk is encrypted under the owner's own KMS key, since a start then needs rights
  on that key. The old key goes only when the router has the new one, and whatever a failed attempt made is removed
  again. Why: the key lies in the router day and night, so it must be worth little to a thief: without the Deny it
  could use what the account opens to all its users, and temporary credentials live for up to 36 hours after their key
  is gone. `ec2:DescribeInstances` has no limit to one server, and Azure's read of a VM shows its start script, so
  both are left out. An app of its own per key, because `az` takes one that has the name already, whoever made it.
  Cost: one user or app in the owner's account; Azure's secret ends after `startKeyAzureYears`; where his sign-in may
  not make keys there is none, and a laptop starts the server. Source: power.md §8.1; the service authorization
  reference for EC2; `GetSessionToken`; IAM condition keys; Azure custom roles; azure-cli `role/custom.py`; EBS
  encryption requirements; Hetzner and DigitalOcean token pages.
- **D-518 The router keeps a start key sealed, tries it every day, and forgets one that can do more.** AES-256-GCM
  under the Worker secret `LUNAFOLD_START_KEY_SECRET`, bound to the machine, the server and the key id; no route
  returns it. The check proves both sides: AWS dry runs of start and stop pass, those of terminate and describe do
  not, and a start of a server that does not exist shows no wider right than its terminate; Azure lists exactly the
  five actions at the VM and none at its resource group. Two failed checks in a row, once the key had
  `startKeySettleMs` to settle, raise `start_key_failed`; a provider that does not answer changes nothing. A key works
  only for the server it was made for: the router forgets it when the machine is enrolled again and at a recovery, and
  refuses an order for another server. Removing one from the page takes a step-up. Why: a copy of the Durable Object
  alone opens nothing, a key that stopped working is known before the day it is needed, a wider key would turn the
  router into a way to delete servers, and whoever had the router before a recovery may have had its keys. Cost: six
  calls a day per key at AWS, four of them refused, which the owner sees in CloudTrail, and five at Azure; what a
  check cannot see is written in power.md §8.4; after a recovery the owner makes the keys again; without the Worker
  secret there is no key (`409 start_key_unavailable`), and losing that secret means making them again. Source:
  power.md §8.2 to §8.5; `DryRun` of StartInstances; Azure "Permissions, List For Resource" and "List For Resource
  Group".
- **D-519 An order runs once, in its time, or not at all.** The router sends one order at a time for a machine and
  answers the same order again within `startKeyRetryMs` from the first. A laptop runs no start and no stop after the
  order's `notAfter`, by its wall clock. The helper acts only in the first `hostAnswerMs` less 2 s, while the runner
  waits, and never over systemd's shutdown lock; its service has no start limit. An order without an answer leaves the
  state `unknown`. A stop is sent also to a server that AWS, Google Cloud or Azure calls stopped, and at Azure it
  always ends in deallocated. Why: two taps must not start a server twice, since AWS bills at least a minute for each
  start; a computer that sleeps in the middle of a stop would stop the server hours later, under a new session; a
  power-off after the runner gave up would do the same. A server cut off while it installs a kernel may not start
  again: up to version 256 systemd lets root pass by the lock, and later versions refuse after the helper has said
  `off`. With systemd's limit, six requests in ten seconds end the path unit until the next boot. A provider's word
  can be seconds older than a start it just took, and a VM that is only stopped stays billed. Cost: a server that the
  owner stopped at the provider within those 15 s needs a second tap; a Stop during an install has to be asked again
  when it ends, and where the package manager takes no lock (Fedora without rpm's systemd plugin) nobody notices the
  install; a computer whose clock is wrong refuses good orders. Source: power.md §5.3, §6, §8.3; systemd NEWS 256
  and 257, "Inhibitor Locks", systemd.unit; EC2 "eventual consistency"; Go `time`, "Monotonic Clocks"; Azure "States
  and billing".

## 54. Forwarded ports (2026-12-21)

Inputs: Cloudflare's pages on Durable Objects (pricing, limits, lifecycle, WebSockets) and on Workers limits, read
2026-12-21; RFC 9113 (HTTP/2) and RFC 6265 (cookies); W3C Fetch Metadata Request Headers; Chrome's page on Local Network
Access; MDN "State Partitioning"; the manual pages proc_pid_fd(5) and ptrace(2); Go 1.27.5 `net/http` and `net`. Numbers
marked "measured" are of 2026-12-21: a prototype of the tunnel with a round trip of 70 ms, Vite 8.4.4, Chromium 160 and
WebKit 27.2, macOS 27.0, and the machine image.

- **D-520 A forward is one port of one machine that the owner opened on one laptop.** `http://localhost:3000` there
  reaches port 3000 of the machine; any TCP protocol passes. Nothing opens by itself, and a machine, with its agents,
  cannot open one. Why: a dev server then works as in local work, at `/`, with its hot reload, its cookies, curl and a
  database client. Cost: a phone lists ports but opens none, since a browser elsewhere needs a host name of its own for
  each app; an app at `localhost` shares its cookies with every other local app, because cookies ignore the port (RFC
  6265 §8.5); every account of that laptop reaches the port, as with every local server; and an agent that may run
  commands on the laptop can open one there, as it can start a server there. Source: files-api.md §13.1; stream.md §7.8,
  §12.
- **D-521 The path is the router: two sockets, joined in the one `Control` object.** Each end opens `GET /v1/ws/tunnel`
  with its own device token. No SSH, no listener on a network, no published container port. Why: it works for every
  machine and laptop with the outbound connection they already have. One object: awake all day it takes 11,059 GB-s of
  the 13,000 the Free plan gives a day, whatever is forwarded; a second one would pass that. Sockets of their own: bulk
  bytes must not hold up a lease renewal. A tunnel lives no longer than the device connections of its two ends, so a
  revocation, a rotated token, a sleep and a replaced process end it without a rule of their own. Cost: forwarded bytes
  pass the owner's Worker in clear, as every file does, and count in its day (D-528); a lost device connection ends open
  connections too. Source: stream.md §12.2; architecture.md §2;
  https://developers.cloudflare.com/durable-objects/platform/pricing/.
- **D-522 The tunnel carries HTTP/2, one `CONNECT` for each TCP connection.** Both ends are Go's standard library
  (`http.Transport.NewClientConn`, `http.Server`). Why: streams, credit, half close, resets and limits come from RFC 9113
  and a tested implementation, not from a frame format of our own; a program that stops reading holds up its own stream
  only. Messages are gathered, as Cloudflare advises. Measured: a page of 213 requests took 317 to 389 messages instead
  of 645, and 2.9 to 3.0 s instead of 2.8; its reload 138 to 191 instead of 476; a hot update 5 or 6; an idle Vite tab 3
  to 5 a minute; 200 MB 2,400 to 5,700, half of them credit, at 5.3 to 5.6 MB/s. 256 connections at a time, because a
  browser and a program that calls `fetch` in a loop keep idle ones for reuse. With 64 places more waited until somebody's
  keep-alive ended: 100 calls at once took 3.5 s instead of 0.2 (measured). An idle one costs no memory, so the bytes have
  a bound of their own, `tunnelBufferBytes`.
  Cost: the router reads nothing in a tunnel, so the machine alone checks the port (D-526); for a side that does not read
  it holds at most that much, 32 MiB each way, and ends a tunnel above it, so an end that ignores the credit cannot fill
  its memory; Go's server ends a stream only as a whole, so a program of the machine that closes its side first gets
  nothing more from the laptop; a router that opens streams itself would need another channel. Source: stream.md §12.2;
  config.md §9; https://developers.cloudflare.com/durable-objects/best-practices/websockets/ "Batch messages to reduce
  overhead".
- **D-523 The laptop's port follows the program.** The laptop listens only while the machine reports the port. Why: a
  dev server that stopped then looks as it does in local work, and a page that polls for it costs nothing; Vite's page
  asks every second, which through a dead forward is two messages a second for as long as the tab is open.
  `portGoneAfterMs` keeps the port of a server that restarts, and `wsCloseGraceMs` that of a device that connects again,
  also after a restart of the router, when sessions wait for nobody. Cost: a program that comes back later than that is
  reachable some seconds after it listens. Source: stream.md §12.1; machine.md §1.9; vite `dist/client/client.mjs`
  (`waitForSuccessfulPingInternal`).
- **D-524 A forward takes no port from a program of the laptop.** It takes the next free one without a question, and the
  answer names it; opened again once its own number is free, it moves there. Why: the same project on both devices uses
  the same port. Measured on macOS: beside a local server on `0.0.0.0` or `::` a bind of `127.0.0.1` succeeds and takes
  its connections, because Go and Node set `SO_REUSEADDR`; and such a server that starts after the forward starts with no
  error and never gets one. A bind of the unspecified address finds both cases, so the laptop tries it before it listens
  and every `forwardPortCheckMs` after, and a forward that moves ends its connections, or a browser would send the
  program's requests through them. The listeners, their connections and the tunnels are in a process of their own, because
  `kill -9 $(lsof -ti:3000)` and `npx kill-port 3000` are how people and agents free a port. In the daemon that ended sync
  and cut the reply of every session of the computer, and a second later the forward had the port again (measured). Nobody
  can tell which port such a kill was for, so all forwards take other numbers after it. Cost: a program that starts after
  the forward and wants the same number of `127.0.0.1`, or on Linux of any address, finds it in use, as beside every local
  server; an app that has its own address written down, as the return address of a sign-in, needs that port free; and one
  more process from the first forward on, of 24 MB at rest and 70 MB after large downloads. Source: stream.md §12.4; Go
  `src/net/sockopt_bsd.go`;
  https://www.npmjs.com/package/kill-port.
- **D-525 The laptop checks each request of a connection, and no clock lets one pass.** `Host` must be a local
  name, `Origin` too, and a page of another site may only link to the app. Why: a forwarded app gets the trust of
  `localhost`, and dev servers skip their own checks for that name. Without the `Host` check any web page reaches the
  app through DNS rebinding. Measured: Chromium sends no `Sec-Fetch-Site` with a WebSocket, which Chrome's Local Network
  Access does not cover either, so `Origin` is checked beside it; and it decides first, because `127.0.0.1` and
  `localhost` are two sites to a browser (measured). The first request does not speak for the rest: Chromium 160 and
  WebKit 27.2 send the form that a page of another site posts as its next page through the connection that the app's own
  page opened (measured). So the laptop follows the length of each request and reads its head's fields itself: Go's own
  parser refuses heads that a browser sends, and what it refuses would pass unread. Cost: a page of another site can
  neither call a forwarded API nor post a form to it, which some sign-ins do; and in a program that speaks TLS itself the
  laptop reads nothing, so there the browser's look at the certificate and the program's own checks are all there is, as
  in local work. Source: stream.md §12.4; https://www.w3.org/TR/fetch-metadata/;
  https://developer.chrome.com/blog/local-network-access;
  https://developer.mozilla.org/en-US/docs/Web/Privacy/Guides/State_Partitioning.
- **D-526 The machine's own read of its sockets decides; names are labels.** A stream reaches `127.0.0.1` or `::1`, a
  literal, on a port that at that moment belongs to a program of the agents' user. Program and folder come from a helper
  that runs as that user and decide nothing. Why: the host, the provider's metadata address, other containers and root's
  own sockets are out of reach by construction, and `/proc/net/tcp` names the owner of a socket without any capability.
  Reading another user's `/proc/<pid>/fd`, `cwd` or `exe` needs `CAP_SYS_PTRACE`, which would open the runner's memory to
  root's tools; measured in the image: root is refused, the agents' user is not. Cost: a program that listens on one
  other address only is not listed, and a wrong label can mislead a reader. Source: machine.md §1.2, §1.9; stream.md
  §12.3; proc_pid_fd(5), ptrace(2).
- **D-527 The list of ports travels in `device.status`.** An optional field, no message of its own; a change of a
  forwarded port or of an app in a space sends the status early, at most `portReportsMax` times per `portReportWindowMs`,
  and the router takes one with a changed list however soon it comes. Why: the router keeps the status with one row write
  and shows it as it comes, and the pages already follow it. A server that crashes in a loop all day costs at most 1,728
  messages. Measured: beside other test runs, whose ports came and went, all six were used up and a stopped app kept its
  port on the laptop for more than 40 s; so ports from `portSystemFirst` on and outside the spaces wait for the regular
  status. And a status that the router dropped, because another came less than `deviceStatusMinIntervalMs` before, was not
  sent again: a new port stayed unseen until the next regular one. Cost: a change past those six waits until the window
  has room, up to five minutes, and what waits for the regular status as long on an idle machine
  (`deviceStatusIdleIntervalMs`). Source: stream.md §5, §7.6; machine.md §1.9.
- **D-528 The router counts all its requests of the free day, and forwarding stops first.** At `forwardDaySharePercent`
  of `doRequestsPerDay` it pauses until 00:00 UTC, and 40,000 requests stay for sync and sessions. The devices then ask
  for nothing; a laptop answers a browser itself. Why: past a daily limit "further operations on your Durable Objects
  may fail", so a dev server could stop the owner's sync. A limit on forwarded messages alone would not see what the
  rest of the day used. There is one count of the day, that of D-504, which stays right although the object forgets its
  memory after 10 quiet seconds. A tunnel's messages are too many for its way of saving: their count lives in the
  sockets' attachments, which survive that and write no row, and goes into a row every `dayCountSaveMs` and when a
  tunnel ends. For the pause every message counts as one, since Cloudflare gives the 20 to 1 ratio for billing and does
  not say how the free day counts; the warning and the uploads take twenty as one, as D-504 has it. Once reached, the
  pause holds for the day. Cost: a restart of the router loses the messages since the last save; and if the free day
  counts 20 to 1 as well, forwarding stops far earlier than it must. Source: stream.md §12.5; files-api.md §3.3;
  https://developers.cloudflare.com/durable-objects/platform/pricing/;
  https://developers.cloudflare.com/durable-objects/concepts/durable-object-lifecycle/.
- **D-529 A laptop opens for itself, the web page for any present laptop with a step-up; versions of different ages go on
  side by side.** The owner closes any forward, a laptop its own; a revoked device and a recovery end theirs at once. Why:
  whoever holds a web session can have an agent of the machine listen on any port, and programs of a laptop call fixed
  ports of `localhost` by themselves and trust what answers, as an agent does that has an MCP server of a desktop app at
  `http://127.0.0.1:3845/mcp`. So a stolen session alone must not put a program of the machine there. Closing one harms
  nobody. The device asks for nothing new of an older router: capabilities `ports` and `forwards` say who takes part, `501
  not_supported` names what is missing, and the CLI says that the hub needs an update. A Windows PC does not take part,
  since the look at its own programs' ports (D-524) is written for macOS and Linux: it says no `forwards`, `lunafold
  ports` lists the ports there, and `lunafold ports open` refuses with one sentence. Cost: a port from the web page takes
  a passkey, once for all that are opened within `stepUpMaxAgeMs`; on a Windows PC the owner sees the ports and opens
  none. Source: auth.md §4.4, §11, §12; files-api.md §13.1;
  https://developers.figma.com/docs/figma-mcp-server/local-server-installation.

## 55. A server's GPU (2026-12-21)

Inputs: the pages of NVIDIA, Ubuntu, Docker and AMD named below; Ubuntu's package archive for 22.04, 24.04 and 26.04,
with apt's own plans for the package lists of Ubuntu's cloud images; the driver's and the toolkit's packages, opened;
and trials with Docker 29.1.3 from Ubuntu's archive in a throwaway container, with a stand-in for the driver's library.
No GPU was at hand then. On 2026-12-23 the script ran on a rented server with Ubuntu 24.04, a Tesla T4 and `nouveau` loaded:
ready after about a minute, without a restart, as a CDI device; PyTorch trained on it in a container, a second `setup`
changed nothing, and the card was there again after a restart. No AMD card has run it yet.

- **D-530 One script sets up a server's GPU, and no GPU problem stops a server.** `deploy/gpu.sh` has two commands:
  `look` changes nothing, `setup` runs as root, goes on from what the server shows each time it runs, and ends with
  status 0 whatever the GPU does. Every outcome is a state, for `unavailable` a reason from a closed list, and one plain
  line; it asks nothing. install.sh does not call it yet. Why: a server with a GPU joins like any other, and its owner
  can read one file that runs as root on it; a script that goes on from what the server shows survives a restart and a
  lost connection. Cost: a second script beside install.sh, and lines that are part of the contract. Source: machine.md
  §7.1, §7.2; deploy/gpu.sh.
- **D-531 The NVIDIA driver is Ubuntu's own signed package of a long-term branch, planned by apt before anything
  changes, and never installed over another driver.** Only on Ubuntu 22.04, 24.04 and 26.04 with one of Ubuntu's
  kernels: the first of `gpuDriverBranches` whose package lists the card, the open kernel module, prebuilt, without a
  desktop. apt's simulation decides: nothing is installed when a package would be removed, a held one changed, one
  would come from outside Ubuntu, or a half installed one of somebody else's would be finished too. The packages come
  in the version for the kernel that is installed, and with a module for the running one where Ubuntu builds it: then
  no kernel comes and no restart is needed. Only where the archive has none for that kernel, or only one that takes an
  older driver, does a newer kernel come, through the system's own kernel packages, and only after its downloaded
  packages were seen to have every module that the server needs now. A driver that another job of the server brings
  while setup waits stays the only one. A kernel that an update of Ubuntu's brought without the driver gets it at the
  next `setup`. Why: Canonical signs these modules, so they load with Secure Boot on or off, and Ubuntu's guide warns
  that other drivers may break it; NVIDIA supports 580 until June 2028 and 620 until September 2029, and 595, the only
  other branch with an end date, until March 2027; the newest module package brings its kernel, and a server that takes
  security updates only is usually behind it, so a network driver built by hand for the running kernel would be gone
  after the next restart, and one that dkms cannot build would leave apt broken for everybody (both tried); the module
  package alone brings a bare kernel image, on the older kernels of 22.04 and 24.04 without the package that holds many
  network and disk drivers; Ubuntu's own installer tool removes a driver it conflicts with; and Ubuntu builds a new
  driver for the newest kernels only, so the module of an older kernel holds the driver back while the kernel moves on
  (tried), which is why that one package may be removed. The device id floor `gpuPciIdMin` stands beside the package's
  list because that list has been wrong: 620's names a Volta card (`10de:1db2`) that the open module cannot drive, and
  both miss the T4G (`10de:1eb4`), a T4 that AWS's own ARM images run with the open module. A shared GPU gets no driver,
  since only the provider's works on it. Cost: other systems, older cards, desktops, shared GPUs, and servers whose GPUs
  are linked by switches get a line instead of a driver; a server a few kernels behind gets a kernel update and one
  restart; after an update that brought a kernel without the driver the GPU is away from the server's next start until
  `setup` runs again; and who holds the kernel's packages later still gets new kernels, with the module's package and
  without the package that has many network drivers. Source: machine.md §7.4;
  https://ubuntu.com/server/docs/how-to/graphics/install-nvidia-drivers/;
  https://docs.nvidia.com/datacenter/tesla/drivers/supported-drivers-and-cuda-toolkit-versions.html;
  https://github.com/NVIDIA/open-gpu-kernel-modules ("any Turing or later GPU");
  https://docs.nvidia.com/datacenter/tesla/fabric-manager-user-guide/index.html;
  https://launchpad.net/ubuntu/+source/linux-restricted-modules (the module packages and the driver each takes);
  https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/install-nvidia-driver.html (G6f and Gr6f: GRID driver only);
  https://docs.aws.amazon.com/dlami/latest/devguide/aws-deep-learning-ami-gpubaseossarm64-ul2404-2026-12-14.html (G5g,
  the T4G's server); `IsVGPUDevice` in https://github.com/NVIDIA/k8s-device-plugin.
- **D-532 Docker gets an NVIDIA GPU as a CDI device, so its settings and its containers stay as they are.** The toolkit
  writes `/var/run/cdi/nvidia.yaml`, at every start of the server before Docker starts, and Docker 28.2 and newer takes
  `--device nvidia.com/gpu=all` from it at once. Only an older Docker gets the runtime `nvidia` in `daemon.json`,
  checked by `dockerd --validate` and made known by a reload. A server where a container can use the GPU already is not
  changed. The four toolkit packages come from NVIDIA's repository at one pinned version, and the repository's key is
  part of gpu.sh. Why: NVIDIA's guide changes `daemon.json` and restarts Docker, which stops every container; tried
  here, a CDI device worked with no reload, while `--gpus all` was refused until a restart; NVIDIA names CDI as the way
  around containers that lose their GPU when systemd reloads; Ubuntu's archive has no toolkit on 22.04 and 24.04 and an
  older half of it on 26.04; and a key that comes with Lunafold needs no trust in a download. Cost: a new toolkit or a
  new key needs a Lunafold release; the owner's own `--gpus all` works on Ubuntu's Docker only after Docker's next
  restart. Source: machine.md §7.5;
  https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/cdi-support.html, install-guide.html,
  troubleshooting.html and release-notes.html there (1.20.1: before Docker);
  https://packages.ubuntu.com/resolute/libnvidia-container-tools; https://docs.docker.com/engine/release-notes/28/
  (28.2.0: CDI by default); https://docs.docker.com/reference/cli/dockerd/ (CDI devices, `--validate`, configuration
  reload).
- **D-533 The script restarts neither a server nor Docker.** `restart` is a word to the caller. It comes with `now`
  only for a server in its first hour, at its first start, with no other container, login, listening program or startup
  script; everywhere else with `owner`, what runs there and the command. One install asks for at most one restart, and
  the request for one that Ubuntu's own scripts leave goes again where a restart is of no use. An older Docker learns of
  the GPU by a reload, and where it does not, it gets its old settings back and the line says why. Why: a restart ends
  work that Lunafold cannot see, and a new server has none; a server whose updates restart it at night would do so for a
  driver that runs already (tried); Docker stops its containers when it restarts, only some come back by themselves, and
  `docker ps` does not show an image that is being built; a reload makes a runtime known, and in each state that was
  tried where it did not (settings that contradict the options that dockerd was started with, another settings file), a
  restart did not help either, or Docker did not start again. Cost: on a server in use the GPU waits for its owner; a
  new server whose image brings a listening program of its own counts as in use. Source: machine.md §7.3, §7.4, §7.5;
  https://docs.docker.com/reference/cli/dockerd/#configuration-reload-behavior (`runtimes`);
  https://docs.docker.com/engine/daemon/live-restore/;
  https://docs.cloud.google.com/compute/docs/instances/startup-scripts/linux; logind, journald and cloud-init on the
  three releases, tried.
- **D-534 "Ready" means that a small run in Lunafold's own image used the GPU as the agents' user.** It runs in a
  throwaway container without a network, before any container of Lunafold's gets the GPU. It opens the device files in
  the container's own `/dev` and gives up root first, since agents have no supplementary group (machine.md §1.2). An
  NVIDIA card fills and returns memory through `libcuda.so.1`, which the driver brings. An AMD card needs Linux's
  `amdgpu` and two device files, `/dev/kfd` and `/dev/dri`, and no package; there the run opens the card and asks its
  driver. Why: a list from `nvidia-smi` does not show that a program of the agent can use the card, and PyTorch would be
  a download of more than 2 GB; on Ubuntu AMD's device files are `root:render` with mode 0660, so an agent could not
  open them; Docker's `--gpus` takes an AMD card only with AMD's own toolkit installed. Cost: the run proves no
  framework, and for AMD no computing; whoever starts a container with a GPU must open the same files before an agent
  starts. Source: machine.md §7.6, §7.7; https://gitlab.com/nvidia/headers/cuda-individual/cudart (`cuda.h`);
  https://rocm.docs.amd.com/en/latest/install/docker-containers.html;
  https://instinct.docs.amd.com/projects/container-toolkit/en/latest/container-runtime/requirements.html;
  `include/uapi/linux/kfd_ioctl.h` in Linux; `50-udev-default.rules` of Ubuntu's `udev`.

## 56. Environment values, sealed for one machine (2026-12-21)

Inputs: RFC 9180 (HPKE); Go's `crypto/hpke`; the npm package `hpke` 1.1.10 and its source; the age file format
(c2sp.org/age); MDN's browser compatibility data for `SubtleCrypto`; Apple's page on keys in the Secure Enclave; Web
Authentication Level 3; git's index-format page; the README of the dotenv package; and a check in which Go, Chromium 160
and WebKit 27.2 opened each other's bytes. The owner's wish: the values a project needs reach a server after one yes,
and the hub cannot read them.

- **D-535 Environment files reach a machine sealed, on a way of their own.** They stay on the never-synced list. A
  computer seals each one for one machine's key, the router keeps the bytes, a yes of the owner hands them over
  (values.md). This change is the foundation: the commands are not in the help, and no card, setup step or daemon starts
  anything. Why: a project does not run on a server without its values. In the file sync they would lie readable in the
  bucket and in its history; copied by hand they end in chats and in the shell's history. Cost: a key per machine,
  three tables, seven routes, one message and four commands, before the owner sees anything of it. Source: state.md
  §10.3; files-api.md §8.3; docs/guide/what-syncs.md.
- **D-536 The seal is HPKE with P-256, and every step of it is a library's.** Base mode, DHKEM(P-256, HKDF-SHA256),
  HKDF-SHA256, AES-256-GCM: `crypto/hpke` of Go's standard library, and in the browser the npm package `hpke` 1.1.10,
  which has no dependency and calls WebCrypto. The suite is part of the format's name; nothing on the wire chooses one.
  Why: it is the published standard for "encrypt to a public key, bound to a context". P-256 is in the WebCrypto of
  every browser the page runs in (from Safari 16.4, Chrome 111 and Firefox 128, D-142), while X25519 needs Safari 17,
  Chrome 133 and Firefox 130; and it is the only curve of Apple's Secure Enclave, where a computer's key can live later.
  Not age: its format has no place for a context (its AEAD calls have an empty `aad`), so a file for one project would
  open as another's. Not WebCrypto calls of our own: HKDF there cannot do HPKE's two steps apart, which leads to
  home-made code. Cost: 81 bytes a value; no protection from a quantum computer; the browser package has one author, so
  its version is pinned, it is loaded only where it is used, and Go opens what it sealed in a test. Source: RFC 9180 §4,
  §5.1.1, §7; the inputs above; contracts/examples/values/SealVectors.json; app/internal/contract/seal.go.
- **D-537 A sealed value names its hub, machine, project, file, kind and version, and hides its length.** The eight
  parts of values.md §2.2, joined by NUL, are HPKE's `info`; a part with a NUL is refused; padding goes to
  `sealPadBytes`. A machine keeps the highest version it took, also after the values are out of its files. Why: nothing
  opens under another `info`, so the router cannot use bytes in another place or as a newer version, and with that number
  kept, an old copy does not come back after a yes was taken back and given again. With a separator that no part can
  hold, two places never give one text. Cost: a folder that moves needs its files sealed again; up to 256 bytes a value;
  a small record stays on the machine as long as its key. HPKE's base mode does not say who sealed, its authenticated
  mode is not in Go's library, and a signature of the computer would need trust in one more key: values.md §8 says what
  follows. Source: RFC 9180 §9.1, §9.7.3, §9.7.6; values.md §6.1, §6.2; app/internal/contract/seal.go.
- **D-538 A machine makes its own key, and a lost key is a new key.** The runner makes it before its first `hello`; the
  private half stays in root's folder on that machine. A missing or damaged file gives a new key, a file that cannot be
  read gives none for that run. On another key the router drops the machine's copies, keeps their versions and raises a
  `security_event`. Why: a key that was never anywhere else is the only one whose values nobody else reads, and nothing
  is lost with it, since a computer can seal again. A passing disk error must not throw a key away. Cost: a server with
  a new disk is trusted and allowed once more; whoever gets the private key opens every copy he recorded.
  **Widened (2026-12-23):** two machines never share a key. A server that runs on a copy of another one's disk (D-403)
  deletes that one's key before it joins as a server of its own, and the router takes no key that another machine has.
  Source: machine.md §1.2, §1.4; RFC 9180 §9.7.4; values.md §3; router/src/control/values.ts `takeSealKey`.
- **D-539 A computer seals only for a key that the machine told it over SSH.** `lunafold values trust` asks the server
  over the owner's own SSH and pins the answer. A key that differs from the pinned one stops the sending, and a machine
  that was removed loses its pin. A yes names the machine's key and vouches for none. Why: the router hands out the
  machines' keys, and a router that somebody took over would hand out its own: sealing for a key that comes only from the
  party it should keep out keeps nothing out. The owner's SSH does not pass through the router, checks the host's key,
  and set the server up already. A signature of his passkey is no second way: the router writes the text that he signs
  and the prompt shows only the host, so a key in that text is still only the router's word. Cost: one command per server
  until setup runs it by itself, and again after a new key; a server without SSH gets no values. Source: machine.md §6;
  values.md §3.3, §8.
  **Changed (2026-12-23):** a key that a checked yes names counts too, for a machine without a pin and for the projects
  of that yes alone. What this gives up stands in D-781.
- **D-540 The router keeps names and sealed bytes, and a counter orders the copies.** Names, paths, times and rough
  sizes are readable there. A copy is stored only over the version that it says it `replaces`, and only with a higher
  one; a repeat of the same copy answers `stored`; a dropped copy keeps its version. A computer counts on from the last
  version that it sent or saw when the router's is lower. A machine gets a list of versions and fetches the bytes one
  file at a time. Why: the names let the page say what a yes covers. Clocks of two computers differ, and the version is
  part of the seal, so it is a counter that never goes back. The router's storage can come back from an earlier time, and
  a machine takes no version twice: if the count began again there, new values would stay away without a word. A lost
  answer must not look like a conflict. A machine asks after every reconnect: with the bytes in the list, each ask would
  send all of them again, and at the limits one answer would not fit into the Worker's memory. Cost: somebody who reads
  the router's storage learns which services a project uses; one request per new copy; versions skip numbers. Source:
  values.md §4.2, §4.4, §6.1; config.md §9.
- **D-541 A project is its folder, and an environment file is known by its name.** `.env`, `.env.*` but the example
  files, and `.dev.vars`, in the project's folders; not in ignored folders, projects inside it or symlinks, not what
  git tracks, not above the limits, and what is left out is named. Names that reach the router have a variable's form and
  a value: one that is empty or only `=` keeps its name off the list. Why: a device that writes in the space can move
  whatever id a project has to another folder, but an environment file does not move through the sync. Git carries a
  tracked file, and a server's value written into one would be committed and synced in the clear. `.gitignore` names
  these files in nearly every project, so it says nothing here. A secret in base64 or base32 that stands alone on its
  line ends in `=` and so reads as a name without a value: its text would stand readable in the list. The example names
  count in any case, since a space that does not tell cases apart syncs them. The check reads `.git/index` with a small
  reader, since go-git's needs a module that is not in `go.sum`. Cost: secrets in files with other names do not travel; a
  name that waits for its value is not listed.
  **Widened (2026-12-23):** a project that moves keeps its id (D-381) and leaves its values. The move ends them at the
  old place, with the yes for it; at the new place it ends what is known of the project before it, and a computer sends
  the files again from there. Why: on every device but the one that renamed the folder, its `.env` stays in the old one.
  A server went on writing the values there, and the next project of that name got them. Cost: a renamed project needs
  its values sent again, and a new yes where the old one named its folder; a device that writes in the space can end
  values by a move, and never gets any by it. Source: git's index-format; the README of dotenv; state.md §10, §17.2;
  values.md §5.4; app/internal/envfile/tracked.go; router/src/control/values.ts `foldersChanged`.
- **D-542 The yes is a signature over what it allows.** The router writes a text that names the hub, the project, the
  machine and the machine's key, its hash is the WebAuthn challenge, and text and assertion are kept. The text has one
  written form, and a reader refuses any other. Why: `stepUpAt` says that a passkey was used a moment ago for
  something; a signature says for what, cannot be used for another project or machine, and lets a device see that the
  owner's passkey gave it (values.md §5.5). With two ways to write one text, two readers could read one signature
  differently. The deployment's oldest passkey is asked, since a device can only check with a key it learned before. The
  router asks for this yes and the one to modes (D-371) with one function and checks both with one (auth.md §4.6).
  Cost: every yes asks for the passkey, even right after another; a passkey prompt does not show the text, so the owner
  trusts the page's words; until a machine checks it with the public keys that it keeps for the modes (D-372), only the
  router does. Source: Web Authentication Level 3 §13.4.3, §7.2; auth.md §4.4, §4.6; values.md §5.
  **Widened (2026-12-23):** every device checks it now (D-780), and the prompt for it trusts the folder too (D-783).
- **D-543 One yes covers a project on a machine, also what is added later, until the owner takes it back.** It can
  cover every project or every machine. Taking it back needs no passkey, and the router then names the files that end;
  an empty answer, an error, a new key or a recovery takes nothing away. Why: one question, asked once. A yes to a list
  of values would ask again at every new name and teach the owner to tap without reading. A router that lost a table must
  not empty the files of a running server. Cost: a key that is added next month reaches the machine without a question,
  and everything that runs there can read it: the page says so before the yes. Source: values.md §5.2 to §5.4.
- **D-544 The machine writes the project's own file, and its own values win.** The text goes to the `.env` that the
  tools read. Name by name, a value that differs on the machine from the one it was given stays, and one that is only
  written in another way does not differ; the rest follows the computer; nothing flows back. It creates no folder,
  follows no link and never writes over a file that git tracks.
  Why: a value in the agent's environment alone does not reach a terminal, a container or a tool that the project
  starts by itself. A server has its own database, and its address must survive the next change on the computer. Cost:
  the values lie readable on the server's disk, for every session there; a value that was changed there no longer
  follows the computer; a machine that lost its records takes every value that differs from the new text for its own.
  Source: values.md §6.2; app/internal/sync/confined.go.
- **D-545 A machine can make a value itself.** `lunafold values make NAME` writes a random one that is never printed and
  marks its line, so that the command can run at every start and the next text leaves it alone. Why: the password of a
  database that lives on one server is nobody else's business, and a real one must not go there for it. Cost: a comment
  line in the file; whole values only, so an address that holds the password must refer to it by its name. Source: Go
  `crypto/rand.Text`; values.md §6.3.
- **D-546 A removed machine takes the values out by itself, and only the word `revoked` makes it do so.** All of them,
  those of an earlier hub too. The router keeps the token hashes of a removed device, so that its token answers `401
  {reason: "revoked"}`. Why: until now the rows were deleted and the answer was that of a wrong token, which a recovery,
  a new enrollment or a typing mistake give too: none of them may empty a server's files. Enrolling a machine again
  deletes its earlier tokens as before, since that device lives on. Cost: a small row per removed device; a machine that
  is off, or does not do as it is told, keeps what it had: the secrets must be changed.
  **Widened (2026-12-23):** a server that hears that it runs on a copy of another one's disk (D-403) does the same
  before it joins as a server of its own: the owner said yes to the other one. A file that is in the way is tried again
  and keeps no server from joining; a key that cannot be deleted does (D-538). Source:
  router/src/control/auth.ts `fromToken`, `revokeDeviceCredentials`; router/src/control/routes-misc.ts `deleteDevice`,
  `enroll`.
- **D-547 With two computers the latest edit wins, and nothing unseen is overwritten.** A computer that finds a copy of
  another one for the first time only remembers it, and sends when its own file changes after that. A deleted file
  deletes nothing. A file once sent under a project inside another one never goes out under the outer one. Why: these
  files do not sync, so two computers can hold different ones, and the second must not undo the first by looking. A
  machine that writes in the space can delete the inner project's `.git`. Cost: a computer whose file was right all
  along sends it only after an edit; an inner project that was never sent before is not protected. Source: values.md
  §4.4.
- **D-548 Nothing of this is offered before two gaps are closed.** An agent on a server can print a value into its chat,
  or commit or stash the file, and both go to the router in the clear; and no device checks the owner's signature yet,
  so a router that somebody took over can hand a copy to its machine without him. What is stopped and what is not
  stands in values.md §8, and the page and the docs never promise more than it. Why: "the hub cannot read them" must
  hold for what the owner does every day, not only for the way there. Cost: this change shows him nothing. Source:
  README.md §7; D-29; values.md §5.5, §8.
  **Changed (2026-12-23):** the gaps are closed as far as they can be (D-780, D-786), and the owner is asked (D-782).
- **D-549 Limits, and parts of different ages.** 64 KiB a file, 50 files a project, 500 names a file, 2,000 files in all
  and 8 copies a request, which keeps the largest body under `jsonBodyMaxBytes`; a machine looks at its files every 30
  seconds. Every field, route and message is new and optional: an older router answers `404`, an older machine has no
  key and gets nothing, an older device ignores the message. Why: a real environment file has a few kilobytes, and what
  is larger is data, not settings. Cost: a larger file is left out and named. Source: config.md §9; README.md §2;
  values.md §9.

## 57. Own copies of a project, on one device (2026-12-21)

Inputs: git itself, tried on 2026-12-21 with 2.34.1, 2.38.0, 2.39.5, 2.43.0, 2.47.3 and 2.54.0 on Linux and macOS (about
120 facts, a merge killed at 390 random moments, Git LFS 3.4.1); git's pages git-merge-tree, git-worktree, git-merge and
gitrepository-layout (git-scm.com/docs); the pages on worktrees of Claude Code (code.claude.com/docs/en/worktrees.md),
Codex (learn.chatgpt.com/docs/environments/git-worktrees) and Conductor (conductor.build/docs/reference/files-to-copy).
This is the engine and a command. No session, no part of the router and no page uses it yet (copies.md).

- **D-550 A copy is a locked git worktree beside the project, in a folder that leaves itself out.** At
  `<project>.copies/<name>-<6 characters>` in the project's parent folder, on `lunafold/<name>`, from the last commit
  of the branch that the project's folder is on. The copies folder holds a `.gitignore` with `*`. Why: a worktree
  shares the project's history, settings and stored files, and git itself keeps one branch from being used twice.
  Beside the project the folders above are the same, so version files and instructions there count; in
  `.claude/worktrees/` the file sync would take build output along, and other tools clean up. The lock stops `git
  worktree prune`. With the `.gitignore` neither a repository around it nor the file sync of today takes anything of
  it, and no file of the project changes. Not a hidden folder: below one, Express 5 answers 404 to `res.sendFile` with
  a full path, so a check would fail for no fault of the work. The entry in `.git/worktrees` is made first, without
  files and alone in its repository: a git that lists the worktrees dies over a half made one (of 738 calls at the same
  moment 11 failed, and with this rule none of 750). A name whose branch is on a remote is not taken again, or the next
  work would land in the pull request of the first. Cost: a visible folder for each project; a path one level deeper,
  so a project that reaches a neighbour as `../lib` does not find it from a copy; the copies folder itself goes up,
  empty. Source: copies.md §2; git-worktree; expressjs.com/en/guide/migrating-5.html (`res.sendFile`); state.md §10.1.
- **D-551 Own copies need git 2.38, a commit, a branch and no submodules.** Else the project gets none, with a reason
  that a program can read. Why: git 2.34.1 has no `merge-tree --write-tree`, and it moves a branch under a running
  rebase, whose end then fails; 2.38.0 does both right, and everything else used here worked in it. A commit made in a
  copy's submodule lies in the copy's own part of `.git` alone and goes with it, and git's page advises against
  several checkouts of a project with submodules. Cost: on Ubuntu 22.04 with its own git (2.34.1), and in projects
  with submodules, sessions still work one at a time. Source: copies.md §4; git-merge-tree; git-worktree "BUGS".
- **D-552 A copy gets the files that git does not carry, and says what it lacks.** With a `.worktreeinclude` what it
  names, as Claude Code, Codex and Conductor read it; without one the small files of the never-synced list, such as
  `.env`; in both cases the agents' instruction files and the project's scripts that git does not track. The record
  counts the files not committed in the project's folder and names missing folders such as `node_modules`. The disk is
  looked at first, with the room that Lunafold leaves free on every disk. Why: a project without its `.env` does not
  start, and to ask for each copy would be a question that Lunafold can answer; the files stay on the device, beside
  where they were. Conductor copies `.env*` by default for the same reason. Not Terraform's state: two copies of one
  state part. A checkout that fills the disk stops the owner's own work. Cost: until a project has a `copy.sh`, its
  copies use the same database as its folder; packages are installed again in each, and nobody counts their size
  before. Source: copies.md §3; state.md §10.3; data.md §5.5.
- **D-553 Lunafold commits a copy and merges its target in, without a session and without a half merge.** What is not
  committed becomes a commit, except secrets by name, files above 100 MiB and repositories inside the copy, which are
  named, and what a command wrote into a new `node_modules` or the like. `git merge-tree` computes the merge without
  touching a file; when it does not fit, nothing changed and the files are named. The copy's work counts from the newest
  commit of the target that it took in, which its record keeps. A git that only adds objects or reads a list runs once
  more when it fails. Why: an agent whose sandbox keeps `.git` read-only, as Codex's does, needs no commit of its own; a
  `git merge` in the copy can stop half way over a hook, a signature or a conflict. A commit goes to every machine and to
  GitHub, so a secret must never get into one. Counted from the commit that both sides have, a file that the owner took
  out with `git commit --amend` or `git reset` came back with the copy. A `git gc` at the same moment ends a git that
  writes objects. Cost: Lunafold's commits are not signed, so a remote that asks for signatures refuses them; a conflict
  is solved by `git merge` in the copy and the same call again; the commits that the owner took off the target stay in
  the history of the copy's branch. Source: copies.md §5, §12; git-merge-tree "EXIT STATUS";
  learn.chatgpt.com/docs/agent-approvals-security.md "Protected paths in writable roots"; docs.github.com "About large
  files on GitHub".
- **D-554 The check runs on exactly the commit that is merged, in a checkout of its own.** The project's
  `.lunafold/check.sh`, in the text of the target and never the copy's, runs in a folder at that commit that is a
  repository by itself: with the project's objects (`objects/info/alternates`), a list of its branches and tags, and its
  settings, but not its stash. `.lunafold/copy.sh` gives it packages and a database of its own; it has `CI=1` and ports
  of its own; no file that git tracks may change; a text runs only after the owner saw it once. Why: a check in the
  copy sees ignored leftovers and work that is not in the commit, and the session would have to wait for it; a session
  must not judge itself; Playwright's own example uses a server that runs already when `CI` is not set, and that can
  be another copy's. A worktree for each check would leave entries in the project's `.git`, which syncs. With a `.git`
  that shared the project's (`commondir`), a script's `git stash`, tag, setting or lock file reached the owner's own
  repository. Cost: each check starts from nothing; a project says once, in two scripts, how it is prepared and checked;
  a script cannot leave a tag in the project. Source: copies.md §6; gitrepository-layout (`objects/info/alternates`,
  `commondir`); playwright.dev/docs/test-webserver.
- **D-555 A checked copy merges by itself; changes to what judges it or runs by itself wait for the owner.** Tests and
  their settings, build and CI files, the fields of a `package.json` or `pyproject.toml` that run something, files that
  tools run by themselves, `.lunafold/` and the programs that its scripts name, something shaped like a key (D-828),
  also in an older commit of the copy, files that no commit holds, a project without `copy.sh`, a new text of the
  scripts. The review holds the new texts themselves, and the answer names exactly what was shown. A failed, missing or
  conflicting check merges nothing, whoever asks. `lunafold copies` asks at a terminal only, and has no flag for a yes.
  Why: asking for every merge teaches to say yes without looking; a check says nothing about a change that weakens the
  check. A new test does not wait, since work that comes with its tests is the usual case. A script can have changed
  between the look at its file and the yes, so the text that is shown is the one that will run. The one who runs the
  command is often the agent whose work it is. Cost: patterns by file name miss a project's own places for tests, and a
  Java or C++ project waits for each change of its build file. They are no wall: a session that hides something on
  purpose finds a way past names and shapes. Source: copies.md §7, §13; state.md §10.4, §14.3; D-828.
- **D-556 One merge commit, put on as a fast-forward, past files that nobody changed.** In the folder that has the
  branch checked out, by `git merge --ff-only` with every setting that could change it overridden; when no folder has
  it, by a `git fetch` from the repository itself, which refuses a branch in use. It waits only for the files it
  changes, and names them. From its last look until the branch has moved Lunafold holds the folder: the `index.lock` is
  its own, its git works on a second index, and a `reference-transaction` hook of its own lets that git move the target
  and no other branch. After it the branch must be at that commit. Never a push. Why: git refuses as a whole and keeps
  other work; without the flags it replaces an ignored file, or stashes an edited one and can leave conflict marks in it;
  with `branch.main.mergeOptions = -s ours` it makes another commit that drops the work, even under `--ff-only`. Three
  things it does without a word, so Lunafold looks first: it writes a file again that somebody deleted, it deletes what
  is staged where a file becomes a folder, and in a sparse checkout it writes over files that it does not track. It
  lets go of its lock before it moves the branch: in a test with a person who switches, stages and commits at that moment,
  7 of 16 runs ended with the merge on another branch or half in his commit, and none since Lunafold holds the folder.
  `git update-ref` would leave a checked out folder behind, or break a rebase. Cost: a merge can wait for a file that
  somebody keeps edited; one merge commit per task in the history; the owner's own git says for that moment that the
  index is locked, and after a Lunafold that was killed then it says so until the next call. Source: copies.md §8;
  git-merge; git-fetch; git-read-tree "Two Tree Merge"; githooks (`reference-transaction`).
- **D-557 Undo is a commit, and the copy keeps its work.** The target gets a commit without what the merge brought, also
  under newer commits. Then the copy's branch takes in the target from before the undo, and the undo without its
  changes. Why: a branch that goes back loses newer commits and parts from a remote and from other machines that have
  the merge. After a revert git still counts the work as merged: the next merge from the target deletes it from the
  copy, and merging the copy again brings nothing. The same after a `git revert -m 1` by hand, which the copy's next
  update finds by the words that git writes into it. Cost: two commits in the history instead of none; an undo whose
  lines were changed since is refused; a revert by hand with other words is not found. Source: copies.md §9; git's howto
  "revert-a-faulty-merge" (kernel.org).
- **D-558 Nothing of a copy goes unsaved, and nothing asks first.** Its commits, also those that only its reflog
  names, get refs under `refs/lunafold/saved/<copyId>/`; what is not committed becomes a commit; ignored files move
  aside, except folders that a command makes again. A folder that is closed to its owner is opened first: git only warns
  of it and ends with 0. Nothing is deleted before all of it has its place, and what fails before leaves the copy as it
  was. For 30 days Restore brings the copy back at its place; when its branch was made again meanwhile and went another
  way, on the next free name. Why: bringing back is better than a question, and `git worktree remove` counts neither
  ignored files nor commits on no branch. Cost: a large ignored file stays on the disk 30 days
  longer; the list of folders that are not kept is by name; what the copy's own database held goes with it, and so does
  what a program still writes into the folder while it goes. Source: copies.md §10; git-worktree;
  code.claude.com/docs/en/worktrees.md "Clean up worktrees".
- **D-559 A merge that was cut is taken back file by file.** What a merge, an update or an undo is about to change is
  written down first, with what was so before: files that somebody deleted, or had staged already as the merge has them.
  The git that changes a folder holds Lunafold's lock too, in a session of its own, and is never told to stop. If it died
  all the same, each file that holds the new content, is gone or was half written gets the old one back; a file with any
  other content stays, and so does what was so before. An `index.lock` goes only when Lunafold's words are in it, other
  lock files when they are from that time. Why: of 390 merges killed at random moments most left the folder half way, some
  with a file cut in its writing and some with a lock that stops every later merge, and the file sync would carry that to
  every machine; git leaves the same after a plain SIGTERM. Afterwards nobody can tell a file that git was about to write
  from one that somebody had deleted. Cost: a file is written before and after each change of a folder; the age of the
  other locks decides whether they were git's. Source: copies.md §11.

## 58. Reliability: what never syncs, the log, every night, real machines (2026-12-21)

- **D-560 The files in which a tool keeps its login are never synced.** state.md §10.3 lists them, each with what it
  holds: the logins, tokens and stored keys of twelve coding agents and of GitHub Copilot in an editor, of Lunafold
  itself on Linux, of git and the CLIs of GitHub and GitLab, of the CLIs of Google Cloud, Firebase, Azure, Cloudflare,
  Oracle Cloud, DigitalOcean, Hetzner, Vercel, Netlify, Terraform and Modal, of Hugging Face, rclone and Streamlit, and
  the secret of an app that signs people in with Google. The login files that an agent's profile names are on the list by
  that (`home.credentialFiles`) and are not named a second time. A name joins when public pages, the tool's source or
  its published program say that the file holds a login or a key, and only in a form that no project uses for anything
  else: with its folder where the file's own name is common (`.codex/auth.json`, not `auth.json`), and never a whole
  folder in which projects keep settings (`.azure/`, `.cloudflared/`, `.config/gh/`, `.oci/`, `.terraform.d/`). With a
  login goes what its tool leaves beside it: many tools write the new login to a temporary file and then give that the
  real name, and one that is stopped in between leaves it (`.credentials.json.tmp.cc52acc9`, `.codex/.auth-Xy12Zw`,
  `.grok/.4242.0.tmp`, `.git-credentials.lock`). `.claude.json` is on the list only in a folder named like Claude Code's
  own (`.claude/`, `.claude-work/`), where it can hold the key of a Console login: public projects have a `.claude.json`
  of their own. A settings file that projects have too and in which a person can write a key stays off, such as
  `.codex/config.toml` and `.gemini/settings.json`. Why: such a file gets into a synced folder with dotfiles, with an
  agent's home folder inside a project (`CODEX_HOME`, `CLAUDE_CONFIG_DIR`) or with a container's home folder. It then
  lay in the router and on every server. Cost: a project that keeps such a file on purpose, such as a test fixture of a
  tool about agents, does not sync it until a laptop allows it (`lunafold spaces allow-secret`). An agent's home folder
  moved to another name is covered for `.credentials.json` alone. Nobody has looked up yet where the other agents that a
  person can add (`agent-list.json`) keep their logins, and a name that projects also commit without a secret in it
  stays off, such as `prod.env`. A router whose list is longer than a device's refuses one name per answer, and the
  device ends that round after eight, which is one more reason for narrow names. Source:
  https://code.claude.com/docs/en/authentication and https://code.claude.com/docs/en/claude-directory,
  anthropics/claude-code issues 76561, 80713, 87677 and 109909, BackplaneWorks/Backplane issue 1693,
  https://platform.claude.com/docs/en/manage-claude/wif-reference, https://learn.chatgpt.com/docs/auth, openai/codex
  `codex-rs/login/src/auth/storage_file.rs`, `codex-rs/rmcp-client/src/oauth.rs` and `codex-rs/secrets/src/local.rs`,
  google-gemini/gemini-cli `packages/core/src/config/storage.ts`, `services/fileKeychain.ts` and, at v0.20.0,
  `mcp/token-storage/file-token-storage.ts`, https://antigravity.google/docs/mcp, google-antigravity/antigravity-cli
  issue 479 and the names in its program (1.6.2), https://opencode.ai/docs/cli/providers,
  https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-config-dir-reference, xai-org/grok-build
  `crates/codegen/xai-grok-pager/docs/user-guide/02-authentication.md`, `xai-grok-login/src/storage.rs` and
  `xai-grok-config/src/fs_atomic.rs`, MoonshotAI/kimi-cli and kimi-code `docs/en/configuration/data-locations.md` and
  `config-files.md`, https://cli.github.com/manual/gh_auth_login, https://git-scm.com/docs/git-credential-store and
  git/git `builtin/credential-store.c`, Google Cloud's page on application default credentials, firebase/firebase-tools
  `src/auth.ts`, Azure/azure-cli `core/auth/persistence.py`, Azure/azure-dev `pkg/auth/manager.go`, Cloudflare's pages
  on wrangler's commands and on tunnel permissions, oracle/oci-cli `cli_setup.py`, the README of digitalocean/doctl,
  hetznercloud/cli `docs/reference/manual/hcloud_config.md`,
  https://vercel.com/docs/project-configuration/global-configuration, https://docs.netlify.com/cli/get-started/,
  HashiCorp's page on `terraform login` and hashicorp/terraform `internal/command/cliconfig/credentials.go`; Cursor's
  answers in forum.cursor.com topics 173376 and 167325, the names in Factory's program (npm `@factory/cli-linux-x64`
  1.35.0), https://blog.kilo.ai/p/run-a-second-isolated-kilo-code-without, QwenLM/qwen-code
  `packages/core/src/qwen/qwenOAuth2.ts` and `packages/core/src/config/storage.ts`,
  https://aider.chat/docs/llms/github.html, https://docs.gitlab.com/cli/configuration/,
  https://modal.com/docs/reference/modal.config, Hugging Face's page on the environment variables of `huggingface_hub`,
  https://rclone.org/docs/, https://docs.streamlit.io/develop/concepts/connections/secrets-management and
  googleapis/google-api-python-client `docs/client-secrets.md`.
- **D-561 A copy counts as the name it is a copy of.** A path that is not on the list is compared again with the endings
  of its names taken off: Lunafold's own conflict copy, the number or the word that a file manager, a browser, a
  download, an editor or a person adds, and an editor's `~` (state.md §10.3). One expression, `copyEnding` in
  `examples/state/PathRules.json`, serves the router, the devices and the redaction of events. Why: a laptop may send
  `.env` to the owner's other laptops, and two of them that changed it made `.env (conflict from MacBook 2026-12-21
  101010)`: no pattern knew that name, so the copy went to every server (D-592 ended that on a device, not in the
  router). `server.key.bak`, `credentials copy.json` and a key downloaded twice (Firefox `credentials(1).json`, Safari
  `credentials-2.json`, curl `credentials.json.1`) went there too. `credentials.json~` stayed home only through a
  built-in default (§10.2), which a `.lunafoldignore` can undo and which neither the router nor the agent's setup asks.
  An ending never takes a name off the list, so an older router never refuses what a newer device sends. A laptop's
  permission for a file covers its conflict copy, or the losing version would stay on one computer where nobody looks
  for it. It covers no backup and no duplicate: `.env.old` beside an allowed `.env` stays home, as before, and so does
  the `.env` in `my-app 2`, which may be another project's. This narrows D-592, whose marks go on for what only a device
  can judge: the file that a program saves through, and the ignore files; the router knows the endings now, too. Cost:
  the words are English, and a name that starts with `Copy of` is not known; `credentials (sample).json` and
  `secrets-2.yml` count as copies; a path with such an ending is compared twice or more; a server of an older version,
  whose list knows no copies, still takes the conflict copy of an allowed file until it is updated. Source: state.md §8,
  §10.3; app/internal/contract/pathrules.go; contracts/ts/src/index.ts; app/internal/sync/ignore.go `overridden`;
  mozilla-firefox/firefox `toolkit/components/downloads/DownloadPaths.sys.mjs`;
  https://talk.tidbits.com/t/duplicate-downloads-replacing-files-id-call-this-a-safari-bug/21753;
  https://curl.se/docs/manpage.html (`--no-clobber`); https://www.nano-editor.org/dist/latest/nano.1.html (`.save`).
- **D-562 A file that synced before its name was on the list stays where it is.** The router keeps the version it has and
  takes no newer one. A device that has the file keeps it as its own: it sends no edit and no delete of it, and keeps it
  when the stored one goes. A device that does not have it never gets it (state.md §10.3). Nobody deletes it and nobody
  is asked. Why: a delete made by the router or by a newer device travels to a device of an older version, which carries
  it to its disk like any delete of the owner's; and a login that came with the sync can be the one a server works with.
  Cost: the stored version stays in the router until the owner deletes and purges it, the router gives it to a server
  that asks for it, and a copy that reached a server before stays on that server's disk. Nothing tells the owner so yet.
  Signing out of the tool, or a new key, ends it everywhere. A folder with such a name in it is not restored as a whole,
  and a device that deletes the folder leaves the stored name, with a warning. Source: state.md §4.2, §8.1, §10.3;
  app/internal/sync/apply.go `applyDelete`, app/internal/sync/diff.go `diff`; router/src/control/files/commit.ts
  `checkSpaceRules`.
- **D-563 A device's log holds no list and no path above debug.** Extends D-324. The whole log of the daemon and of the
  runner goes through the filter, not only the lines of the parts that work with files. At `info` and above, a line loses
  every value that is a list, a map or a structure, and every text with a slash or a backslash in it. Three things do not
  count: the name of a package (`@scope/name`), the few words with a slash that Go and the system use (`i/o`,
  `net/http`), and the address of a request in an error, which is cut out. An error shows as its operation and cause or
  as its code. One that would only be `internal` shows its own words when they name no path, except in the parts that work
  with files, whose errors also name a file without its folder. Lines at `debug` stay whole. Why: two lines of the file
  sync wrote lists of file names under keys that the filter did not know, and a reason or the text of an error can name a
  folder. A rule about the value also holds for the next line that somebody adds. And the setup sends a person to this
  log when a server does not come up, so it must say that a name does not resolve or that a certificate is wrong. Cost: a
  reason that names a path is missing in the log and stands in the status alone. A bare file name under another key, or in
  the words of an error outside those parts, still passes; the test of D-564 looks for those. Source: machine.md §1.8
  (SEC-24); app/internal/runtime/internal/logsafe/handler.go; app/internal/sync/upload.go `warnKept`, `warnChanged`;
  setup/src/steps/own-machine.ts.
- **D-564 One test plants marked secrets everywhere and names those that still get through.** It puts a marked value in
  each place where a secret, a prompt, the text of a file and a file's name can be, and then searches the server's disk,
  the router's storage and every log. What gets through of them today is an exact list in the test: a find that is not on
  the list fails, and so does a line of the list that is not found any more. Why: each rule had a test of its own and
  nothing looked at the whole. A strict list keeps every push green and lets no new way in. Cost: the change that closes
  a hole also takes its line out. The test finds only what it plants: one file for each kind of hole, not every name
  under which a tool keeps a login, and no file that synced before its name was listed (D-562). Source: README.md §7;
  e2e/test/secrets.test.ts.
- **D-565 What is too slow or too rough for every push runs every night.** `.github/workflows/nightly.yml` runs once a
  night on `main` and by hand, one job for each lane: the chaos suite on a Mac, a device whose clock jumps, a full disk
  and a full router, the last release beside today's version, and the scripts of D-568. It has no secret and may only
  read the repository. A new lane is one line. A fault it finds gets a fixed test that runs on every push. Why: these
  need minutes, or a computer that is thrown away afterwards, and CI ran the chaos suite on Linux alone while the
  released laptops are Macs. Cost: a fault shows up to a day later; GitHub may start a scheduled run late, and stops the
  schedule after 60 days without activity in the repository.
  Source: https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#schedule;
  docs/integration/nightly.md.
- **D-566 A device under test gets its wrong clock from the build, not from a switch.** The clock's lane builds `lunafold`
  with Go's `-overlay`, which adds one file from `e2e/lanes/` to the program: a clock that reads its distance from a file
  in the device's home folder. Why: in a test the router and the devices share one computer, so moving that computer's
  clock moves both and shows nothing; and a released program needs no switch that changes the time. Cost: only code that
  asks `contract.Clock` sees the wrong time. Source: https://pkg.go.dev/cmd/go (`-overlay`);
  app/internal/contract/seams.go `Clock`.
- **D-567 The last release works beside today's version, one old side at a time.** Every night an old laptop, an old
  server and an old router each run files and a session with today's two other sides, and one test takes a whole
  installation through an update: the router first, then the laptop, then the server. Why: protocol v1 only grows
  (README.md §2), and no test ran two versions together. Cost: a break shows at night and not on the push, and the lane
  builds the last release's tag each time. Source: README.md §2; docs/integration/nightly.md.
- **D-568 What only a real machine can show has a script, a promise and a date.** `docs/integration/real-machines.md`
  lists seven runs with the promise each must hold: the router on a real free account, a Mac, a Linux laptop and a Windows
  PC that sleep, a GPU server with a training, an iPhone, and a real agent, Claude Code first. The scripts are in
  `e2e/real/`, and each result is written down with its date and version. No test and no build runs them against a real
  account or machine. Their own tests run them every night against stand-ins, so that a script works on the evening
  somebody needs it. Why: a stand-in never slept, never met a provider's limit and never locked a phone. Cost: hours of
  a person, before a release. Source: docs/integration/real-machines.md.

## 59. Codex: its files, its process, its trust (2026-12-21)

Inputs: the published packages `@openai/codex` 0.171.0, 0.178.0 and 0.179.0 and `@agentclientprotocol/codex-acp` 2.16.1,
run on macOS and in Linux containers with a scripted model in place of OpenAI's ("run" below); Codex's source at the
tags of these versions (github.com/openai/codex, `codex-rs/` below); OpenAI's pages on learn.chatgpt.com. The rules are
agents.md §8. Nothing starts the adapter yet.

- **D-570 A Codex session moves as Codex's own file.** `agt_codex` holds `sessions/<sid>/transcript.jsonl` and nothing
  else. Paths in it become tokens as in Claude's, it is never sorted, joined or shortened, and Codex opens it with
  `session/resume`. A device that has the file keeps its name; another one makes the name from the session id, a UUIDv7
  that holds its time. An edited or forked session, which needs a second file, a helper's session and one that starts
  servers of its own stay on their device. Nothing is written beside a file that Codex has compressed. Why: in runs a
  session went between macOS and Linux, between versions 0.171.0 and 0.179.0 and back, with every turn, and each
  device's file only grew; Codex looks for a session by the date in the name; with a path of another length the file
  that a second one points into loses its first turns without an error. Cost: such sessions do not move yet, what the
  hub had of one before it was edited stays there until the hub learns of it, and a name the owner gave a session is in
  another file of Codex's and does not move. **Deviation:** agents.md §7 expected an export and an import. Source:
  state.md §13.2; agents.md §8.5; `codex-rs/rollout/src/rollout_file_name.rs`, `codex-rs/rollout/src/session_index.rs`,
  `codex-rs/rollout/src/compression.rs`.
- **D-571 The text of a cut reply is kept and handed on.** An adapter whose agent writes a message to its file only when
  it is complete has `CutReply`. After every reply that ended with such a text the runner sends it as `cut:<messageId>`,
  an event that no tailer retracts, and when the reply goes on `continuation.cutText` takes it to the next holder,
  redacted and with path tokens, where it stands in the continuation prompt. The same way keeps an answer that the agent
  gave by itself and that is in no file, such as `/status`. Why: after a cut the model said that it had written nothing,
  while the owner had read it on his phone; with the text in the prompt it went on in the middle of the sentence. Cost:
  up to `cutTextMaxBytes` more in a prompt, and in a lease record of the router; the text is lost when the device
  vanishes. An older router passes the field on unread, and an older holder leaves it out of its prompt. Source:
  stream.md §7.3, §8.4; handoff.md §11 rule 12; `codex-rs/rollout/src/policy.rs`; router/src/control/sessions/device.ts
  `parseContinuation`.
- **D-572 Codex's own lock says whether a session is open, and Lunafold writes a session only under it.**
  `SessionGuard`: the adapter takes `.coordination.lock` for itself alone, as Codex does when it replaces a session's
  file, then tries the session's lock. Held by another process means open. The file is written while the first lock is
  held. Why: Codex keeps a file open and does not look at its path again, so what is typed in a terminal after the file
  was replaced is lost without a word; and Lunafold has no hook in a plain `codex`. In a run thousands of such questions
  beside a Codex that opened and closed sessions gave the right answer each time and failed no open. Cost: a Codex that
  starts at that moment waits; the background server of a plain `codex` keeps a session for up to about a minute after
  its terminal closed. A Codex that changes its lock would not be seen, so the test with the real Codex asks it every
  night. Source: agents.md §8.4; `codex-rs/rollout/src/writer_lock.rs`.
- **D-573 The adapter stands between the runner and Codex, and changes only what §8.3 lists.** So the engine stays free
  of any agent's name. Why, line by line: an unknown session is `-32603` over ACP v1, and `session/resume` can say OK
  without a file, so the pull and retry of handoff.md §2.2 A5 would never start; `/logout` as a prompt signs the device
  out, `/goal` made Codex run 43 turns after its reply had ended, and `/review` runs commands without a question in a
  mode that asks; after `session/cancel` a command ran on, and a queued prompt would reach an agent that is ending if
  `cancelled` came before that end; a command's output came in a form that no viewer knows; every error came as
  `Internal error`; and without a title one more model request runs on the owner's subscription. A stop ends only what
  its own reply started, so a dev server of an earlier one stays. Cost: a stop with a running command takes up to about
  three seconds more; Codex's own review is not there, and the answer says how to ask for one; one more layer that a new
  version of `codex-acp` can break, which is why its version is pinned and the nightly test runs the real one. Source:
  agents.md §8.3; modes.md §7; `codex-acp` 2.16.1 `dist/index.js`; `codex-rs/core/src/tasks/review.rs`.
- **D-574 Lunafold's settings for Codex go with each start and change no file.** `CODEX_CONFIG` turns goals and the
  update check off, lets a folder without `AGENTS.md` use its `CLAUDE.md` (behind the names of the project or of the
  owner) and marks the folder and the project's root as trusted for this start. A key reaches Codex only on a machine,
  and no command that Codex runs gets it in its environment. `APP_SERVER_LOGS` is never passed on. Why: `CLAUDE.md` in a
  project then holds for both agents with nothing to do; a list in `CODEX_CONFIG` replaces every other one; in a
  subfolder of a project Codex leaves out the root's settings when only the subfolder counts as trusted; `codex-acp`
  stores a key it gets in `auth.json`, which on a computer is the owner's. Cost: whoever wants a key on his computer
  signs Codex in with it himself. A command outside of the sandbox and a server of the project can still read the key in
  the environment of the program that started them, and every command can read `auth.json`: Codex's sandbox does not
  limit reading, and one user runs them all. Source: agents.md §8.2, §8.8;
  learn.chatgpt.com/docs/config-file/config-reference, learn.chatgpt.com/docs/agent-configuration/agents-md; `codex-acp`
  2.16.1 `dist/index.js`; `codex-rs/config/src/loader/mod.rs`, `codex-rs/protocol/src/permissions.rs`.
- **D-575 Path tokens know an address, another agent's folder and Codex's tokens.** After `file://` a prefix is matched
  and written percent-encoded; `@@LF_AGENT_HOME:<kind>@@` is an agent's own folder; the key and the tokens in
  `auth.json` are this device's own secrets, read again when the file changes, and so are the values of
  `OPENAI_API_KEY`, `CODEX_API_KEY` and `CODEX_ACCESS_TOKEN` in its environment. Why: Codex writes a command's folder as
  an address, and a space or an "ü" in it was missed; its folder lies elsewhere on a machine; and it renews its tokens
  by itself. Cost: an older device leaves the new token as it is (it holds no session of Codex) and writes a raw path
  after `file://`. Source: state.md §14.1, §15; `codex login` (learn.chatgpt.com/docs/auth);
  learn.chatgpt.com/docs/config-file/environment-variables.
- **D-576 Codex starts in "Read-only", and a web page offers that and "Workspace access".** The names are Codex's own.
  After every resume the adapter sets the mode that `codex-acp` reports. Why: in `read-only` Codex asks before every
  change, which is what a session without a chosen mode means here (D-341); in `workspace-write` its sandbox holds the
  folder; in the other two a model or nobody answers (D-342). A session file brings its mode along, and one that never
  asks was reported as `workspace-write` once a setting changed only its sandbox. Cost: commands that write ask one by
  one until the owner picks the second mode. Source: agents.md §8.5; learn.chatgpt.com/docs/agent-approvals-security;
  run.
- **D-577 What a folder can make Codex do.** The list of agents.md §8.9: servers, rules, skills with servers, and every
  key of the project's `config.toml` that Lunafold does not know to be harmless, in the folders that Codex itself takes
  them from. A tool that the owner allowed for good is an item of its own. Hooks are not listed, because Codex asks for
  each of them itself and runs none before. On a machine only the owner's yes on a screen trusts a folder. Why: Codex
  loads a project's servers at `session/new` with no question when it is started through ACP, and a rule file lets
  commands leave the sandbox unasked; a key of a later version must ask once rather than be missed; Codex writes
  "always" into the project's own file, and that must not look like a changed server; the trust list of a machine's
  Codex is a file that a command of the agent's can write. Cost: a harmless new key asks once; a project that comes with
  an allowed tool shows it as an item; whoever trusted the folder in Codex's terminal on a server says yes once more.
  Source: learn.chatgpt.com/docs/hooks, learn.chatgpt.com/docs/agent-configuration/rules,
  learn.chatgpt.com/docs/build-skills, learn.chatgpt.com/docs/config-file/config-advanced;
  `codex-rs/config/src/loader/mod.rs`, `codex-rs/ext/skills/src/host_roots.rs`, `codex-rs/core/src/mcp_tool_call.rs`;
  run.
- **D-578 A server without Codex's sandbox runs no Codex session from a web page.** The probe is `codex sandbox -P
  :read-only -- /bin/true`: the profile is named, since a settings file that allows everything would make Codex run the
  command without a sandbox and say yes. The container gets what the sandbox needs (D-585), and no capability. Why:
  without the sandbox a command fails and the model decides what comes next: in runs it asked, gave up, or said "done"
  with nothing written, so "asks first" would be a promise nobody keeps. Cost: the installer has two more files, and
  loading the profile needs root on the server once. Source: agents.md §8.10;
  learn.chatgpt.com/docs/agent-approvals-security; learn.chatgpt.com/docs/sandboxing;
  `codex-rs/cli/src/debug_sandbox.rs`; run.
- **D-579 A Codex session gets a name when it is made.** The adapter sends `session/set_title` with `New session` right
  after `session/new`, and the real title before the first prompt. That name is on no screen. Why: Codex writes no file
  of a session before its first prompt, so an empty one would be gone with its process, and with it the lease's subject;
  a name alone makes it write one. So an empty session is like one of any other agent, and nothing has to wait for the
  first message. Cost: one more request at a start, and a session without a prompt is called `New session` in Codex's
  own list. Source: agents.md §8.3, §8.5; `codex-rs/thread-store/src/local/update_thread_metadata.rs`; run.
- **D-580 Codex's records become the events every agent has.** The table of agents.md §8.6, keyed by the ids that are
  live and in the file alike. The mode of a turn gives no event, since the runner records the modes it sets. A proposed
  plan is a message, as `codex-acp` sends it, not a list of steps. A file change that worked has its diff in the call
  alone. Viewers show a `cut:` message before the interrupt notice of its turn. Why: one screen for all agents, nothing
  twice, and the reply in the order it was written. Cost: what an older Codex wrote in its older form needs a second
  reading. Source: agents.md §8.6; stream.md §8.5; `codex-rs/protocol/src/items.rs`.
- **D-581 A fake Codex for every test, the real one every night.** `fake-acp-agent` also plays Codex, with its files,
  its locks and its faults. A workflow of its own runs the published Codex each night with a scripted model: it opens
  recorded sessions, moves one, cuts one, asks the lock, and the cases of the fake run against it, which is how a wrong
  fake is found. Why: tests never run a real agent or need an account (AGENTS.md rule 5), and Codex publishes several
  versions a week. Cost: a second behaviour in the fake, and a workflow that can fail for a change at OpenAI. Source:
  agents.md §8.11; npmjs.com/package/@openai/codex.
- **D-582 One new Go module, `github.com/BurntSushi/toml`.** It reads Codex's `config.toml`. Why: the folder trust list
  must see every key of a file that somebody else wrote, and a reader of our own that missed one would be a hole. It has
  no dependencies. Lunafold never writes such a file. Cost: one more pinned module. Source: app/go.mod;
  github.com/BurntSushi/toml; toml.io.
- **D-583 A session's file is checked before a device takes it.** `TranscriptChecker`: the adapter looks at a stored
  transcript before anything of the session is written. For Codex a device takes no file that starts servers of its own,
  and a computer takes one that a machine wrote last only while Codex still asks there (agents.md §8.5). Why: Codex
  starts the servers in the folders that a session's file selects, with no question, and `codex resume` in a terminal
  goes on with the approval, the sandbox and the writable folders of the file. So a session that had run with full
  access on a server, or a server that somebody else controls, would let the next command on the owner's computer run
  without a question. Lunafold does not rewrite such a line: the file would differ from its stored copy, and each
  version of Codex writes these lines in its own way. Cost: such a session comes to a computer only after one more
  message from the app; between two computers only the servers are looked at. Source: agents.md §1, §8.5;
  `codex-rs/core/src/session/mod.rs`, `codex-rs/app-server/src/request_processors/persisted_resume_settings.rs`,
  `codex-rs/ext/mcp/src/plugin.rs`; run with 0.171.0 and 0.180.0.
- **D-584 What a device cannot read as Codex will read it starts nothing, and no yes helps.** That is a link whose way
  leads through `/proc` or `/dev/fd`, and more than `codexTrustMaxBytes` in one list. Why: a yes trusts a digest, and
  `/proc/self/cwd` is another folder for each program, so the digest would be of a file that Codex does not read. Cost:
  a project that links its settings that way starts no session from the web. Source: agents.md §8.9; proc_pid_cwd(5) on
  man7.org; run.
- **D-585 The rules that a container gets for Codex's sandbox are as narrow as it allows.** The seccomp filter is
  Docker's own, byte for byte, with five rules before it, for amd64 and arm64: `clone` only together with a new user
  namespace, `unshare` of exactly one, `umount2` only with `MNT_DETACH`, `mount` and `pivot_root`. The AppArmor profile
  is Docker's own with `mount` and `pivot_root`, written for AppArmor 3.0, so that one file serves every host from
  Ubuntu 22.04 on. Why: what is mounted in a user namespace of its own gives no right over the container or the host; a
  container without a profile would also have lost what Docker forbids in `/proc` and `/sys`. Cost: the rules hold for
  the whole container, so any program in it, not only Codex, can make a user namespace, as on a Linux desktop, also on a
  server that never runs Codex: more of the kernel is open to it. What Docker changes in its filter reaches this file
  only when somebody renews it. A rule by path for `mount` would stop nobody, so there is none. Source:
  deploy/lunafold-seccomp.json; deploy/lunafold-apparmor; `codex-rs/vendor/bubblewrap/bubblewrap.c`;
  github.com/moby/profiles; docs.docker.com/engine/security/seccomp, docs.docker.com/engine/security/apparmor;
  ubuntu.com/blog/ubuntu-23-10-restricted-unprivileged-user-namespaces; run.
- **D-586 What must hold for Codex on a server stands in `requirements.toml`.** No updates, and on a machine with a key
  that the key is kept in no file. Why: `/etc/codex/config.toml` is the weakest of Codex's settings files. One line in
  `CODEX_HOME`, which the agent can write, put the key into `auth.json`; the same line against `requirements.toml` did
  nothing. Cost: the runner writes that file at its start. Source: agents.md §8.10;
  `codex-rs/config/src/config_requirements.rs`; learn.chatgpt.com/docs/enterprise/managed-configuration; run.
- **D-587 An install of Codex has a time limit of its own, and a cut download leaves nothing behind.**
  `codexInstallTimeoutMs`, and the runner empties the folder in which npm keeps what it has not finished. Why: Codex is
  one download of 164 MB, which took eight minutes on a home line; under the limit of Claude's installs it would be cut
  and begin again for ever, and each try would leave up to 164 MB on the server. Cost: on a line so slow that 20 minutes
  are too few a server never gets Codex. Source: machine.md §1.7; run.

## 60. What must stay on the computer (2026-12-23)

Inputs: a review of every way in which a file that §10.1 and §10.3 of state.md keep on a computer could still leave it,
with orders of events forced by hand and with programs that save while uploads run; gitignore(5),
gitrepository-layout(5) and git's `wildmatch.c`; Claude Code's settings page
(https://code.claude.com/docs/en/settings); users' reports of how Claude Code saves a file.

- **D-590 While a rule file changes, uploads follow both versions.** A new file that the version of a `.gitignore`,
  `.lunafoldignore` or `.git/info/exclude` just read excludes, or the version that last stood still, stays. The new
  version counts alone when a look after `fileSyncDebounceMs` finds it unchanged, and after `gitLockMaxWaitMs` when it
  is empty or gone. `lunafold sync rescan` takes the files as they are. The rule files are read again before a batch's
  blobs and before its commit. What the owner writes into a rule file whose change waits for the review is the own copy
  at once, and own copies and their reviews outlive a replaced folder (both amend D-125). Why: an ignore file is how
  the owner says that a file stays, and it was read once per round, from a copy that could be old, empty or gone. A
  program that saves it leaves it empty, cut off or missing for a moment; a scan in that moment uploaded what it keeps.
  A first upload runs for hours on the rules read at its start. An edit made while a machine's change waited did not
  count, though the disk showed it. Nothing tells a half-saved file from an edit but that it goes on changing. Cost:
  what an edit lets in goes up one debounce later, and up to ten minutes later when the file was emptied or deleted;
  every batch reads the rule files of its folders again. What is synced already goes on. The rule files of a folder that
  moved go on from what they said at its old place, since the first look at the new one may come while a program saves
  them, and those that a lost run changed from what they said before it (D-407). Source: state.md §10.1; gitignore(5);
  app/internal/sync/root.go `steady`, `takeRules`, upload.go `stillIncluded`.
- **D-591 What another of the owner's laptops keeps out stays here at once.** When a rule file was changed on another
  laptop of the owner, a new file that this version excludes is not uploaded, from the moment the version is on the
  disk. What it lets in still waits for `lunafold review`, and what this laptop syncs already goes on until then. A
  change by a machine, a web session, an app password or the router counts for uploads only after the review, as
  before. Why: the owner wrote `private/` on one computer and saw it in the file on the other, which uploaded that
  folder all the same, until a review that nothing announces. A rule that only keeps files here sends nothing away, so
  it needs no question. A machine's does need one: it could keep the owner's work from syncing without a word. Cost:
  the own copy remembers that version too. Source: state.md §10.1.
- **D-592 A copy is judged as its file.** A path is also asked about under the name that it has without the mark of a
  copy: a conflict copy's, or the one of the file that a program saves through; for the never-synced list also the mark
  of a backup or a duplicate (state.md §10.3). Claude's settings files are any file in a `.claude…` folder whose name
  has `settings` and `.json` in it. Why: the rules look at names, and a copy has another one, so the copy of a file
  that stays was uploaded. A look before the copy is made does not close this, since the file can change after every
  look. Claude Code saves through `<name>.tmp.<pid>.<hex>`, which stays when it dies before the rename; `.env copy` is
  what a file manager makes. The copy of a file that `allow-secret` lets out went to every server; now it carries
  `neverSyncOverride` like the file. Cost: a file that has such a name for another reason, beside a rule that names it
  without the mark, stays here too; names that say nothing about their file (`sedXXXXXX`) are not known; copies
  uploaded before stay in the space until the owner deletes them. The router checks names as they are: it has no ignore
  files, and a device has asked before it sends. Source: github.com/anthropics/claude-code/issues/82167 and
  /issues/60146; app/internal/sync/pathname.go `copyMark`, `backupMark`.
- **D-593 Every text of a project's Claude settings is looked at, and a typo is named.** A secret-looking text anywhere
  in the file keeps it here, not only one in `env`; there a number or a list under a secret-looking name counts too,
  and digits under a name that ends in `tokens` are a count. A file that does not parse waits as before, and is named
  in a warning `invalid_name {path, rule: "invalid_json"}` once nobody is saving it. No file that waits here is a
  pending upload. Why: "Yes, and don't ask again" writes the whole command, with a key in it, into
  `permissions.allow`; GitGuardian found 31,088 such secrets in 23,276 public repositories. The names outside `env` are
  not looked at: `apiKeyHelper` names a program. A file that waited kept the state at `syncing` for good, and nothing
  said which file. Cost: a settings file with a key in an approved command no longer reaches the owner's other
  machines until the key is out of it. Source: https://code.claude.com/docs/en/settings ("Settings files are strict
  JSON"); infoworld.com, November 11, 2026; state.md §10.3, §14.3.

## 61. What must never get lost when a session moves, part 1 (2026-12-23)

Found by tests that kill, freeze and disconnect each side while an agent works, with the stand-in agent and the real
hub, daemon and runner. The behaviour of the ACP adapter was read in its public source
(github.com/agentclientprotocol/claude-agent-acp, 0.118.1), never run.

- **D-600 A copy of a conversation goes up only when it grew out of the stored one.** Before a device sends anything of a
  session, it compares its transcript with the stored one, and sends it in three cases only: nothing is stored, the
  stored text is the beginning of its own, or the agent here rewrote the conversation and nobody else wrote since. The
  commit names the version that was compared. Any other copy is put aside: its own lines go to a conflict branch, once,
  and the stored conversation takes its place when no process has it open. Why: the lease says who may write, and the last
  holder may write without one. A `claude` left open in a terminal, while the session went on at a server for an hour,
  closed later, and its old copy replaced the hour: the commit named whatever version was stored at that moment. A copy
  that is only the beginning of the stored text is no rewrite: a power cut takes the last lines of a file from the disk,
  and that copy would have taken them from storage too. When an agent went on after such a loss, what it lacks goes to a
  conflict branch before its copy goes up. Lines that nobody said make no branch, since an agent writes some by itself
  when it closes, and a warning for that would come at every plain close. Cost: a pass reads the stored transcript when
  the versions differ. Source: state.md §13.4, §15.4, which asked for the synced version as the base before.
- **D-601 A replaced config folder deletes no memory.** The rule for wiped config folders (D-390 to D-397) holds for the
  shared class too, by the folder that the memory belongs to: a memory file counts as deleted only when it has been gone
  for `configDeleteWaitMs` from the same folder as in its record. While the config folder is away nothing happens. When
  another folder stands in its place, or the project's folder went, the stored memory comes back, and what lies there
  and differs stays beside it as a conflict copy. Why: a `~/.claude` that was moved aside or made anew deleted Claude's
  memory in storage, and with it on every machine; and an old folder that was put back replaced newer memory. Cost: a
  memory file that the owner really deletes goes five minutes later, and one that he deletes together with its project's
  folder comes back. Source: state.md §13.1, §13.7; https://code.claude.com/docs/en/memory.
- **D-602 The agent's state goes up under the router's clock, and nothing waits while it holds the lock.** Commit keys
  take their time from the router's clock, as those of the space do. The calls that list npm tools run without the lock
  and end after `toolListTimeoutMs`; a pass whose calls only fail ends after `syncCallGiveUpMs`; who needs the lock
  waits no longer than his caller, and the device's list of sessions takes no lock. Why: the router refuses a key older
  than 24 hours, so a computer whose clock was a day behind saved no conversation. An `npm` that never answered, or a
  router that answered only `503`, held the lock that a closing lid needs, and the last reply stayed behind. Cost: a
  list of tools that takes longer than 20 s is not renewed. Source: state.md §4.1, §13.6; files-api.md §1.
- **D-603 A cut reply is dealt with when the holder says so, and the queue waits for it.** The router forgets a cut reply at
  `running`, at `awaiting_permission`, or at `idle` with the new `cutReply: done`; a holder sends no state before.
  Amends handoff.md §11 rule 5, where any first state did it. Why: the adapter sends its commands after every resume,
  the device answered that with `idle`, and the router dropped the cut reply seconds before it went on. A message from
  the queue then ran in its place, and a machine that died in those seconds took the reply with it. Cost: one optional
  field. A device of an earlier release says `idle` without it: its cut reply waits for `running`, or for the idle release
  after `leaseIdleReleaseMs`. A release for another reason keeps the cut reply. Source: modes.md §5.2; the adapter's
  source.
- **D-604 A cut reply carries its message, and a message that is missing is sent again, with a look first.** The router
  keeps a message with its reply until the conversation that has it is stored, and puts it into `continuation.prompt`
  when the lease ends before that. The next holder looks for it in the conversation. It sends the message only when it is
  not there, with one more sentence that asks the agent to look at the files first and names those that may be old. Why:
  the message left the queue at `turn.started`, long before the conversation was stored. A machine that died in between
  left it nowhere, and the next agent was told to go on with a task that it had never heard of. A machine that died in
  the second after a reply took both with it, and the phone showed an answer that no agent knew. The sentence is there
  since the first agent may have done part of the work. The router knows by the message's own copy that it is stored: a
  device sends one only of a conversation that it stored, also one of an earlier release. Cost: one optional field; the
  router keeps up to two messages beside the queue; a device of an earlier release does not send the message again, as
  before. When two messages with the same words come within two seconds and the machine dies then, the first one can be
  taken for the second. `turnId` beside a message is the reply that first began with it, so that a reply that is cut
  twice is not looked for in the wrong place. A reply that the owner stopped is never gone on with, also when the machine
  went away before it could say so. A picture that cannot be read at the moment is asked for again before its reply
  begins, so a message that moves meanwhile is still in the queue. Source: modes.md §5.5, §7; handoff.md §11 rules 1, 2,
  7 and 8.
- **D-605 The router's index says whether a conversation is there.** A session goes to a device when its transcript is
  stored, or when that device is the last holder or the one that registered it. Else the device that has it is asked
  for it, and while that one is away the session is `paused(state_unavailable)`. Why: a new session registers as `full`
  before anything is up, and the router believed it: a server got a session without a conversation, three times in a
  row, and ended in an error. The registration stays as it is: a router of an earlier release would refuse sessions that
  it has. Cost: one read of the index at each look. Source: modes.md §4; stream.md §7.5.
- **D-606 Open terminals are named again after each welcome, and a session that comes straight back waits a little.** A
  device registers the sessions that a terminal has open there after every `welcome`, also when nothing changed. The
  router grants a session that was given back without any state at once twice, then after `giveBackDelaysMs`. A device
  that refuses a session because a program has it open names that program in its report, whatever program it is, and the
  conversation gets one mark for a move, not one for each try. Why: a move clears the attachment in the router, and the
  device never sent the same report twice, so the router did not know the terminal any more. It granted, the device gave
  back, 62 times in 20 seconds. Cost: one report for each open terminal and connection; a session that keeps coming back
  waits up to a minute. Source: modes.md §5.2; measured with `wrangler dev`.
- **D-607 Every question gets its end, and an unknown word is no reason to refuse a release.** The router writes the end
  of each open question when the lease ends or the laptop sleeps. An answer that the holder refuses is taken back: the
  question ends as cancelled, or opens again. An answer that went out just before the holder went silent stays as it is,
  since the agent may have acted on it. A `reason` that the router does not know counts as `none`, and a `turnState` as
  `unknown`. Why: a question stayed open on the phone after its lid had closed, and one that was answered too late read
  as allowed though the agent never heard it. A release with a word of a later version was refused, so the session
  waited until its lease ran out. Cost: one event for each question that was open. Source: stream.md §8.5, §10; modes.md
  §5.5.
- **D-608 The last flush looks twice, a busy file is one whole reading, and what is missing has a name.** Once the agent
  is gone, a release flushes again what changed since. A small file that changes while it is sent goes up as one
  reading, a big one waits, and neither fails the round. What is still only here is named in `pendingPaths` with
  `spaceComplete: false`, and the next agent hears those names, whichever machine they are missing from. A terminal's
  release does the same for its folder, and one that can send no files names them all the same. The second flush looks
  at what the watcher named and at the files that went up lately, not at the whole folder, so that it fits into a
  closing lid. Why: three files that kept changing stopped every upload of their space, while the status said `idle`;
  and what a program wrote while its agent was stopping stayed behind without a word. Cost: rounds that failed before
  now go through, so a folder that is always busy costs requests that it did not cost. So a file that never stands still
  goes up once a minute at most (`busyFileSyncMs`), and what somebody watches in it is up to a minute old, not twenty
  seconds. Source: state.md §4.1; handoff.md §2.1; Cloudflare's limits of Durable Objects on the Free plan (100,000 rows
  written a day).
- **D-609 The stand-in agent behaves like the real one, and one round of the storm runs with every push.** It sends its
  commands after each resume, with no switch to turn that off, and can leave a program behind that writes on after the
  stop. One round with a fixed seed joins `make chaos`: sides are killed, frozen and disconnected while sessions move, and
  at the end every message ran, no byte is lost and all sides are equal. Why: a stand-in that was quieter than the real
  agent hid D-603 from every test. Cost: about three minutes in `make chaos`. Source: agents.md §6; the adapter's source.

## 62. What a machine says about itself, part 1 (2026-12-23)

Inputs: this repository's code; the public pages named below, read on 2026-12-23. A device or a router of any age ignores
the new fields.

- **D-610 A device says what it is made of, and only what it can read.** `device.status` gets `hardware`: CPUs, memory,
  the disk of the linked folder, graphics cards, Xcode; computers too. Every field is optional and an absent one means
  "not known, or none", so a system that gives the CPUs alone still says those. The numbers are what programs there can
  use: the limit of a container counts, not the size of its host. It is read once for each process in the background;
  nothing waits for it and nobody is asked. The only program that runs is `nvidia-smi`, from `/usr/bin` or, under WSL,
  `/usr/lib/wsl/lib`, never from `PATH`, since a runner is root and a folder on `PATH` can belong to the agent's user.
  It gets `hardwareReadTimeoutMs`, then it and its children are ended: a card that no program keeps awake takes it 1 to 3
  seconds, and there can be `hardwareGpusMax`. Why: the owner picks a machine by what it is good at. Cost: a card that is
  added or a limit that is changed shows after the next start of the program; a card whose tools are elsewhere, or that no
  container was given, is not named, and an AMD card only when its driver has a product name, which certain server cards
  have. **Superseded in part by D-1165:** AMD's and Intel's cards are named without one, on Windows too.
  Source: stream.md §7.6; Linux `Documentation/admin-guide/cgroup-v2.rst`, `cpu.max` and `memory.max`,
  `arch/x86/Kconfig`, `NR_CPUS_RANGE_END`, and https://docs.kernel.org/gpu/amdgpu/driver-misc.html, `product_name`;
  https://docs.nvidia.com/cuda/wsl-user-guide/index.html; https://docs.nvidia.com/deploy/nvidia-smi/index.html;
  https://docs.nvidia.com/deploy/driver-persistence/overview.html.
- **D-611 The router checks a report field by field, keeps the last one, and wakes pages only for news.** It shows it as
  `Device.hardware` and `Device.diskFreeBytes`. A wrong field is left out and never refuses the message or costs another
  field; every text and list has a limit, so a record stays small whatever a device sends. Agents and warnings are
  checked the same way, since every page and device reads the lists of all devices. The next report replaces the last
  one, but for the hardware when it names none: a device that starts has not read it yet, and the fact would go and come
  back at every restart. Free disk is news only when it moved by `diskFreeChangeBytes` or `diskFreeChangePercent`,
  whichever is more, from the value that is shown, or to or from 0; until then the shown one stays: compared with the
  last report instead, a disk that fills slowly would never be news. Each report of any device is also a look at what
  only time changes, the presence of all devices and the warning about the day's quota: a hub whose sessions all wait
  has no alarm (D-453), and an open page would show a server whose cable is out as online until something else happens.
  When the platform gives such a connection up, hours later, its device is not online for `wsCloseGraceMs` once more: a
  session that waits for it would start to move to it, and the page would say that it was seen just now. Why: a server
  that somebody took over must not break a page, and one that writes files must not wake every phone. Cost: one row for
  each change of a presence; the free disk on a page can be 1 GB or 2 percent old, also on a disk that is nearly full;
  an open page does not hear when a device was last seen while nothing else changes; while nothing but an idle server
  reports, a device that went silent shows up to `deviceStatusIdleIntervalMs` late; hardware that a device says no more
  stays until it says other; a warning with a very long list of paths loses the list. Source: files-api.md §12;
  stream.md §3; README §2; `router/src/control/ws.ts`, `deviceStatus` and `onClose`, and `router/src/control/app.ts`,
  `status` and `lookAround`.
- **D-612 A machine without work asks the router seldom.** Without a lease in a space, hints of that space lead to a
  pull at most every `machineSpaceIdlePullIntervalMs`. Without any lease, hints of the agent state do at most every
  `machineIdlePullIntervalMs`, and `device.status` goes out every `deviceStatusIdleIntervalMs`. The newest hint is never
  lost. A session never starts on what waits: the machine lets it go and waits for the newest seq that it knows, because
  a `session.create` names no seq and a grant only those of the last release, and an agent that starts on an old file
  ends in a conflict copy. That wait fails nothing: a pull that is stuck delays a start by `handoffSyncStallMs` at most.
  Only machines do this: on a computer the owner looks at his files. Why: each commit elsewhere costs every connected
  machine a pull, and the free day of a Durable Object is `doRequestsPerDay`; several idle servers would use it up for
  nobody. With a lease the agent state waits for nothing, though most of its hints are other sessions' conversations:
  what the owner changes in his settings, such as a permission that he takes back, is for an agent that runs, too, and
  no hint says which file it is about. Cost: the files of a space without a lease are up to one minute old, the agent
  state of an idle machine up to five; a machine that works pulls at each commit elsewhere, as before; a session starts
  on an idle machine later by one pull. Source: stream.md §7.6; handoff.md §2.2 and §12;
  https://developers.cloudflare.com/durable-objects/platform/pricing/.
- **D-613 `lunafold machines` prints one table of all machines.** Computers first, then machines, each with its state in
  the web app's words, what it is made of, the sessions that work there, and which one is this computer. It reads
  `GET /v1/status` and `GET /v1/sessions` with the device token, only the fields that it prints, and changes nothing. What
  is not known is a gap, not a word; memory has the size it is sold with, by the web app's rule, so that both say `64 GB`;
  of several cards the one with the most memory has its name there, since that is the one he picks the machine for.
  `lunafold machine` stays as it is. Why: the same list as in the app, for picking a machine in a terminal. Cost: two
  commands that differ in one letter; two requests for each run; a second, smaller card shows only in `--json`. Source:
  files-api.md §12.

Several servers in one hub (2026-12-26): D-614 to D-622. Inputs: the code and the contracts named with each, and Docker's
own pages. Not seen here: two real servers at two providers.

- **D-614 The status has every own server, and `machine` stays the oldest one.** `DeploymentStatus.machines` has one
  `MachineStatus` for each own server that is not removed, with its `deviceId`, in the order in which they came in.
  `AddHubAnswer.servers` is the same for setup. A reader finds a server by its id. A server's own token gets neither
  `machines` nor `adds`. `/v1/machine/stop` and `/start` refuse (`several`) where they cannot know which one is meant,
  and nothing picks a server by itself. Why: with two servers the state of the oldest stood on every card, so a page
  could stop one and show the other as off. A server that runs an agent has no use for the owner's other addresses, nor
  for the word that he compares. Cost: the oldest server is in the status twice; `machine` is not always the first entry,
  since a server that never said `hello` can be older; a status of 16 servers is longer for each open page. **Rejected:**
  the states inside `devices`, since the power of a server and its order have a home in `MachineStatus`; and a server
  that the owner sets as his default, a setting more, which a Stop would then go by without a word. Source: files-api.md
  §13, §14.1; power.md §14.
- **D-615 An admin's code says which server it is for.** `CreateEnrollmentCodeRequest.deviceId` names it. The router
  writes the id into the code, or `none`, and goes by that alone when the code is used. With several servers a request
  without an id is refused, and a code whose server is gone opens nothing. The answer names the server that the code is
  for: a request without an id means the only one, and one can come in between setup's look at the hub and its code.
  Setup then does not use that code. Why: such a code was for "the server that is there" at the time of its use. With
  two servers that is the oldest, so setting up the second one would have ended the token of the first and given its
  name and its place to another computer. The same happened when a server came in between the making of a code and its
  use. Cost: setup has to know the id before it asks for a code; an owner who made a code and then removed that server
  makes another one. **Rejected:** an id that is needed with one server too, since v1 makes no field required
  (README.md, section 2). Extends D-630. Source: auth.md §3; files-api.md §12; router/src/control/routes-misc.ts
  `enroll`.
- **D-616 A hub takes up to 16 servers.** `machinesMax` counts all that are not removed. At the limit every step of an
  add answers `invalid_state` with `too_many`, and the code stays good. The hub keeps no place for a yes any more. A
  server that was let in and never said `hello` goes after `addQuietMs` by itself, whichever code it came with, or at
  once when the same computer adds the same address again, or when the same server comes with another computer's code
  for that address. A copied server (D-403) comes in at the limit too: refused, it would keep the token of the one that
  it was copied from, and stand in its place once that one is off. `server_there` and `AddFailure.server` stay in v1,
  and no program says them any more. Why: a limit keeps a computer that makes codes from filling the owner's hub, whose
  free plan counts the rows that it writes and the requests that it gets
  ([limits](https://developers.cloudflare.com/durable-objects/platform/pricing/)), and one that never said `hello` can
  read the files already. Keeping a place was for the one server that there could be. Cost: the number is chosen, not
  measured; a server that waits at the limit asks again until its hour is over; a server that needs longer than
  `addQuietMs` for its first `hello` has to be added again, now also after an admin's code. **Supersedes in part
  D-630.** Source: auth.md §3.1; config.md §9.
- **D-617 Two servers can come in at the same moment.** The first `hello` of a server ends its own add and no other. When
  a computer says that its add ended, nothing used its code and a server of that address is there, the add leaves the
  list. Why: a `hello` ended all adds, which was right while one place was there to win; now it would stop the other
  server half way, after Docker and the image. Two computers that add one server at the same time would leave a row that
  says `stopped` for a server that works. Cost: the address is compared as text, so the same server under two names
  leaves such a row, which the owner takes away. **Supersedes in part D-630.** Source: auth.md §3.1.
- **D-618 No two devices have one name, in upper or lower case either.** Every device that comes in gets the next free
  name (`gpu-box 2`), and a new name that is taken is refused with `already_exists` and that name. Why: `lunafold stop
  gpu-box` and `lunafold values allow` go by the name, and `GPU-Box` beside `gpu-box` is one name to a person. Cost: a
  server that was made new and is added from another computer is `gpu-box 2` until the owner removes the old one. The hub
  cannot know that it is the same server, and giving the name on would give it the place of one that may only be off.
  Source: files-api.md §12; auth.md §3.1.
- **D-619 Each own server sets itself up, and is late, by itself.** `hello` with `setup: "running"`, `presence.awake` and
  `machineSetupTimeoutMs` count for the server that they come from, and `machine_setup_slow` names it. Where sessions of
  our own run stays as it is: on the oldest server. Why: only the oldest one's set-up counted, so a second server was
  shown as ready while its files were still coming, and one warning stood for all. Cost: up to one warning for each
  server. Source: modes.md §8.
- **D-620 Setup knows a server by its id, and never as the only one that there is.** The id that the server tells
  counts, else the one that this computer recorded for its address, and without either it is a new server. In `init` and
  `--recover` one place asks for a code, after that. A pasted line can tell nothing first: there a recovery goes on only
  with exactly one server, and names it. Setup's record keeps each server that this computer added. Four more rules
  follow. (a) A recovery gives no code for an id that is recorded for another address too, nor for a told one while the
  hub still has another server that is recorded for this address: a server that was taken over can tell any id that it has
  read, and an update writes down what it tells.
  (b) Where nothing tells the id, the server that a code of setup itself brought in is the only one without `addedVia`,
  since every add leaves one. The record says that it was such a code (`machine.bySetup`): an add that was cut leaves a
  record without an id too. With none or several setup says that it cannot tell, and takes none. A key never goes by
  this. (c) A machine that is empty, or whose key the hub refused, at the address of a server that the hub shows as
  `ready` is a new one: that server works at another address. (d) The hub's `ready` alone never ends an add. The server
  has to tell its id, or an add could end as the server of another computer. Why: an address can belong to another
  machine tomorrow, and a record without an id fits any server. Each guess would have given one server's key and name to
  another, or told the owner to remove one that works. Cost: one look over SSH before a code; after a recovery every
  server but one is removed and added again by hand, for which setup prints a line each; when two servers changed their
  addresses, a recovery gives neither of them a key, and both are added again. **Supersedes in part D-940 (3):** a
  server that the owner names in a recovery is looked at too. Source: machine.md §6.7; auth.md §6.
- **D-621 An update keeps `/work`.** The container of an own server has a fourth volume, `lunafold-work`. A container
  without one, from the early version, is not updated: install.sh stops with `old_work`, and its command stops the
  container, copies the folder out and then takes the container away. In that order, since what Lunafold writes during a
  copy would be lost. Why: an update makes the container new, and what a container writes outside a volume goes with it
  ([Docker](https://docs.docker.com/engine/storage/)). The files that git ignores, results and installed packages, are
  not in the hub, so the runner could not bring them back. A new volume gets what the image has at that place, with its
  owner ([volumes](https://docs.docker.com/engine/storage/volumes/)). Cost: the folders of a computer that is gone stay
  on the server's disk until somebody deletes them; whoever has the early version does one step by hand. **Rejected:** a
  copy that install.sh makes itself, since it can be bigger than the free disk and fail half way. **Supersedes in part
  D-356.** Source: machine.md §1.3, §6, §6.3.
- **D-622 An update never ends a job.** Right before install.sh would stop the container it looks for the keeper of a
  job in it. With one it stops nothing and ends with `job_runs`; `init` goes on with its other steps and tries again the
  next time. A start that waits counts as a job (jobs.md §13.3), and so does a container that is paused. A server that
  the hub refused for good ends its waiting starts, or their notes would keep every later install away. The container
  gets its own name back before anything is asked by that name, since compose names a new one last and a cut can come
  before. `init` takes the lock of an add too: two at one moment left no container. Why: a job can run for days, and an
  update is never worth its loss. The keeper is the one process that lives as long as its job. The look is made in the
  container with a program of the image, since `docker top` needs a `ps` on the server
  ([docker top](https://docs.docker.com/reference/cli/docker/container/top/)), and where that is missing the answer
  would be "no job". Cost: a server with jobs all the time stays on its version until its owner lets one end; a keeper
  that hangs keeps the update away until the owner stops the container by hand; a job that begins between the look and
  the stop is ended. Source: machine.md §6.3; jobs.md §13.6; app/internal/jobs/keeper/main.go.

## 63. Adding a server with one command or one line (2026-12-23)

Inputs: `apt-get -s` in containers of Ubuntu 22.04, 24.04 and 26.04 and of Debian 12 and 13, on amd64 and arm64; dry
runs of the package managers of Fedora 45, Amazon Linux 2023, AlmaLinux 9 and 10, openSUSE Leap 16.0 and Tumbleweed,
Arch and Alpine 3.25; sudo 1.9.9 to 1.9.17 and sudo-rs 0.2.13 in containers; what DNS says of ghcr.io,
raw.githubusercontent.com and workers.dev; the pages named below, read on the same day; this repository's code. D-625 to
D-629 made the parts, and D-630 to D-634 join them and switch them on. Not seen here: a real server with AppArmor or
SELinux, and one with an IPv6 address alone.

- **D-625 An add looks first, does what the look says is missing, and saves no progress.** `install.sh --check` prints
  facts and one outcome, by two tables that the script, setup and their tests share. The same command, run again, looks
  again and goes on with the first thing that is missing. The image comes before the files. Only an add stops at the
  look's outcomes: an install and an update by `init` stop where they did before. The look changes nothing, and so it asks
  systemd before it asks Docker. One note stays while a pasted line waits: what that line made on the server, for a no.
  Why: a server changes between two runs, and a note of how far the last one came is wrong as soon as somebody installs
  Docker by hand or makes the server new. The owner gets one line with one thing to do before anything changed. And an
  update whose download failed left new settings beside an old container. Where systemd holds `docker.socket` open, one
  question starts a Docker that its owner stopped, with all his containers. After a no nothing of Lunafold may run on,
  also when the console had closed before it. Cost: each run asks the server again, for some seconds; a system that fits
  no row gets the nearest line; `init` still finds a full disk only in the middle of its download. Source: machine.md
  §6.1 to §6.3, §6.5; deploy/install.sh; systemd.socket(5).
- **D-626 Docker comes from the system's own packages, with apt-get alone, after one agreement.** The agreement is one
  sentence of at most `agreementWordsMax` words, only where the server itself changes; what changes stands behind `?`.
  On other systems Lunafold shows the one command and goes on when Docker is there. An add uses the Docker of the server
  that the owner named and no other, and its container is a compose project of its own. Why: a script or a repository
  from elsewhere brings a key and a source that the owner then has to trust and keep, while the system's packages get
  their repairs with the rest. apt-get can say beforehand what it would remove, and waits for another package job.
  Without the recommended packages `docker.io` leaves out `apparmor`, without which it starts no container where the
  kernel uses it, and on Debian 13 also the command `docker`: so the rule names both. On the Red Hat family `docker` is
  Podman or nothing, so the command there is the one of Docker's pages. A `docker context` or `DOCKER_HOST` led the add
  to another machine than the one it said, and the owner's own `COMPOSE_PROJECT_NAME` with `COMPOSE_REMOVE_ORPHANS`
  removed his containers. Cost: an older Docker than Docker's own, on Debian 12 without compose version 2, where the
  container starts with `docker run`; one paste on every other system; Docker stays when Lunafold goes; an install by
  `init` still follows this user's context, as before. Source: machine.md §6.1, §6.4, §6.8; packages.ubuntu.com and
  packages.debian.org, `docker.io`; Debian bug 989781; docs.docker.com/engine/install/rhel; docs.docker.com/engine,
  "Docker contexts"; docs.docker.com/compose, "Pre-defined environment variables"; developer.fedoraproject.org,
  "Docker"; the Docker pages of Amazon Linux 2023, SUSE, Arch and Alpine.
- **D-627 A pasted line gives no token before the owner's yes to a word, and the router draws that word.** The server
  makes a claim of 32 random bytes. The router ties the line's code to the first claim, draws four characters for it at
  random and answers `202` with them. It makes the server and its token only when that claim asks again after the yes.
  Why: whoever sees the line, in a chat, a shell's history or over a shoulder, could use it first. "Is this your
  server?" gave the owner nothing to compare. Now the server of somebody else has another word, and the owner's own,
  refused, shows none. A word that both sides make from the code and the claim would cost no field, but whoever has the
  line can then try claims by himself until the word is the one he wants: that took under a second. A drawn word he
  sees only after the line is spent. The same claim gets the same server, so an answer that was lost makes no second
  one. Cost: a request every `enrollAskIntervalMs` while a server waits; the router keeps the word; a runner from before
  this cannot use a line. Source: auth.md §3.1; RFC 8628 §5.4, which suggests to show the code and to ask whether the
  device shows the same.
- **D-628 One SSH connection for one add, and the server gets nothing of the computer.** The first call opens a shared
  connection. It asks nothing, and where that is not enough one more asks on the owner's terminal; no later call can.
  Never an agent, X11, a forwarded port or a `RemoteCommand`. A new server's key is saved without a question, but not
  where the owner's own configuration says `StrictHostKeyChecking yes`; a changed key ends the add. Why: an add makes
  about ten calls, and with a password, a passphrase or a key that wants a touch each one would ask. A person answers
  ssh's question about a new key with yes and has nothing to compare it with; the key that changed is the one that
  matters. Who forbade unknown keys in his configuration has something to compare. A server that nobody looked at yet
  must not reach further into the computer. Cost: a server that takes only a password sees one refused sign-in first;
  while an add runs another program of the same user can use its connection, as it could use his keys; on a network that
  somebody else controls, the first connection trusts the wrong key, as it does after that yes; where the socket's path
  gets too long, each call has a connection of its own, and a server that takes only a password cannot be added from
  there. Source: machine.md §6.7; ssh_config(5), `ControlMaster`, `ControlPersist`, `StrictHostKeyChecking`; OpenSSH
  `mux.c`.
- **D-629 The computer on which the owner types the command lets the server in, and only a new one.** Its device token
  may make a code with `for: "new"`, so nothing is typed on the phone. Such a code gives no server that exists a token,
  when it is made or when it is used. Removing the computer ends its open codes in the same transaction, and it has at
  most `enrollmentCodesOpenMax`, which end no other computer's and no line. The server stands in the list at once with
  Remove, and `Device.addedBy` names its computer. The add calls a server connected only when the server itself has the
  id that the hub shows. Why: the command reaches the server with the owner's own SSH. A program that runs as the owner
  on his computer can already write every file of the workspace and Claude's settings, which his other computers and
  servers run: a question on the phone would hold him up and not that program. What such a program gains is an entry of
  its own among the servers, which outlives the removal of the computer: the list shows it, names where it came from,
  and takes it away with one tap. If it is quicker than the owner's own add, that add says that the hub has another
  server. A new token for a server that exists still needs the admin token and the yes on the phone. Cost: a server that
  such a program added is seen in the list and not stopped before. No phone rings for it, and its warning can be pushed
  out by others, since the router keeps 50. Source: auth.md §3.1, §12; machine.md §6.7; state.md §14.
- **D-630 Three kinds of code, and the one for a new server never takes another's place.** An admin's code gives the
  server that is there a new token, a copied server's code makes a device beside the first one (D-403), and a code with
  `for: "new"` makes a device only while there is no server. The router looks for an admin's code first, then for an
  add. An admin's code that moves a server to another token ends the add that this server came with, and the first
  `hello` of any server ends them all. The owner's yes to a line keeps the place for the server that he meant, and a
  server that was let in and never says `hello` loses its place and its token, both after `addQuietMs`. install.sh asks
  whether a line still counts before it changes anything. Why: a computer may make the third kind without the owner's
  yes, so it must not be able to push out a server that works, nor be quicker than the one that he has just let in. An
  add whose claim could still ask would take the token back from the server that the admin's code was for. A token
  reads the files without a `hello`, so a server that keeps silent would hold the one place and read on. And a line
  that is over, or that another server used first, would leave Docker and a container on a server that nobody lets in.
  Cost: to put a new server in the place of one that is lost, the owner removes the old one first; a hub has one server
  until it can have several, and a copied one is the only second; a server that needs longer than `addQuietMs` for its
  first `hello` has to be added again; a pasted line asks the hub once more. Source: auth.md §3, §3.1; machine.md §6.6;
  router/src/control/adds.ts.
  **Superseded in part by D-615 to D-617:** a hub has several servers, an admin's code names one, and no place is kept.
- **D-631 The kind `none` means none yet.** `LUNAFOLD_MACHINE_PROVIDER=none` with a server that was added counts as `own`
  in the machine's state, in `MachineStatus.provider`, for sessions and for the machine routes, and as `none` again when
  it is removed. Why: setup makes the hub before there is a server, and a variable of the Worker changes only with a
  deploy, for which a phone and a second computer have no sign-in. Without this a session on the new server would wait
  for a server that is there. Cost: the variable alone no longer says whether there is a server; the router has to ask
  its list of devices. Source: machine.md §4; config.md §4.
- **D-632 An add that is not finished shows on the phone, and its ring opens the question.** The list of adds is in the
  status, and one that stopped has Try again: a new line, or the command for the computer that reaches the server. That
  computer tells the hub when its command stopped and nothing is at work there, so the phone shows it at once. The push
  of a server that asks leads to `/#/machines?connect=1`, the page with its word. The agreement stands above the line
  on the phone, and the console asks nothing but the word. A server's page says how it came in (`Device.addedVia`).
  Why: an add ends half way when a connection drops or a lid closes, and nobody would look for it at a terminal that is
  gone; a ring that opened the first screen would leave the owner to look for a question that ends within the hour. Who
  pastes the line has just read the agreement, so a second question in a slow console holds him up for nothing. And a
  server without SSH needs another command for its sign-ins than one that a computer reaches. Cost: for an add over SSH
  the phone can only show the command, since the hub cannot reach the server; one that ends with Ctrl-C or a lost
  connection shows only after `addQuietMs`, since there the work can go on; one more address that a push may carry.
  Source: auth.md §3.1; push.md §5; machine.md §6.6, §6.7.
  **Changed (2026-12-24):** no page holds the ring of a new server back, nor the one of a new computer. push.md §2 said
  that a page without a session does so for a server, and the hub never did. Who has read the line on his phone puts the
  phone away and works over there: two minutes of silence would be the time in which he is asked. Cost: a phone that
  shows the question rings too. Source: push.md §2.
- **D-633 Adding a server is switched on, and a part that is older says one line.** The hub needs one update by `npx
  lunafold init`, which brings the routes and the two variables of the line together. Until then `add` stops with
  `hub_too_old` and that command, before it has reached the server. A computer whose Lunafold is older stops with
  `old_program`. An older server image comes in over SSH without a claim, and cannot use a line. `init --own-host`
  stays as it was, for a hub that is made with a server, and an `init` after an add knows the server that was added.
  That the hub's server is this one only its id says: a server that cannot tell it gets an install without a code and
  without a key, and then has to tell the id. The sign-ins use the add's SSH connection, and open for each agent that
  the hub does not show as signed in there; where sudo asked for a password the first one opens in the install's own
  call, so sudo asks once. Why: half an add is worse than none, and one command cures each case. The
  hub's address in a server's settings proves nothing, since the look itself names the hub to the server: an add that
  believed it would give an API key to the server of somebody else. And a note on the computer about a sign-in is wrong
  as soon as the server was made new. Cost: an owner with an older hub runs `init` once more; a hub that was deployed
  from a checkout is no release, so it offers the command and no line; where sudo asks for a password a look tells no
  id, so each run there starts an install, which changes nothing, and a second agent's sign-in would ask once more.
  Source: machine.md §6.1, §6.6, §6.7; files-api.md §14.1; ssh_config(5), `ControlPath`; sudoers(5), `timestamp_type`.
- **D-634 A server that comes to another hub starts with an empty sync state.** The deployment in `welcome.json` is
  compared with the one that came with the token. Where they differ, the runner deletes its state folder but its claim,
  what `runner who` tells and the environment values, which know their deployment themselves. Why: the namespace of an
  agent has the same name in every hub, so a position in the old hub's feed would skip what the new one has. `/data` is a
  cache, and losing it costs a new sync. The owner's files and the agents' sign-ins are on other volumes and stay. Cost:
  one full comparison of the files; a file that only that server had goes up to the new hub, as at every first start; a
  state from before the name was in `welcome.json` is kept. Source: machine.md §1.2, §1.4; state.md §2.

## 64. Setup without questions (2026-12-23)

Inputs: this repository's code; wrangler 4.175.0 as npm has it, read and never signed in with; npm 10's code;
Cloudflare's API pages, read on 2026-12-23. With part 1 `init` used the sign-in, the account, the hub rule and the clean
PATH, and still asked for the folder and the server; the parts of D-638 to D-640 came into use with part 2 below.
Not seen here: a sign-in at Cloudflare itself, and how few permissions setup could do with.

- **D-635 Setup signs in to Cloudflare for itself, and ends that sign-in.** Each run gives wrangler a new folder of its
  own in `~/.lunafold` as `HOME` and `XDG_CONFIG_HOME`, where the login is one file, opens the link itself and asks for
  wrangler's own list of permissions without `billing:write`. On every way out, a signal too, it runs `wrangler logout`
  and deletes the folder, whatever the answer. A wrangler that still waits for the Allow ends with setup, also when
  setup was killed. The login of the owner's own wrangler is never read, moved or ended, and setup asks nothing about
  it. Why: a new person cannot know whether to stay signed in; a login of before could belong to another account, was
  moved into another store by setup's setting, and one Enter could end it; a login that lives for minutes is worth less
  to a thief than one that stays. The folder is in `~/.lunafold`, since a workspace never holds that one and one setup
  at a time works in it; the temporary folder can lie in the linked folder, and two home folders can share it. Cost: one
  Allow in Cloudflare's page for each run that needs the account, also when the owner's wrangler is signed in; for those
  minutes a file that every program of this user can read, as it could the key of wrangler's encrypted store; without a
  network Cloudflare does not hear of the end, and the deleted file is all that ends it; a run that is killed after the
  Allow leaves the file until the next run or an uninstall. wrangler waits 120 s for the browser and 300 s for a code,
  and setup can only start again. **Deviation:** D-80 (wrangler's keyring, and a question at the end). Source: config.md
  §4; wrangler 4.175.0 `wrangler-dist/cli.js` (login, logout, the place of its file);
  https://developers.cloudflare.com/workers/wrangler/commands/general/.
- **D-636 Setup picks the Cloudflare account and says which.** `--account-id`, this computer's record, the only one, the
  one named after the sign-in's email, the first: in this order (config.md §7). Why: most sign-ins open one account, and
  who was invited into a company's wants his own; a list of ids is a question that few can answer. A pick by the last
  two can be wrong, so setup then looks for a hub in every account of the sign-in before it makes one, and `--recover`
  takes a hub by itself only when no other is in sight and it lies in the owner's own account: a wrong pick would sign
  every device of somebody else's hub out. Cost: someone with several accounts, none named after his email, gets the
  first one, and has to read the line and run setup again before the hub is made: after that it stays where it is; with
  several accounts more requests, and a hub that a colleague made in a shared one stops a first setup until its owner
  says `--new` or names an account. Source: config.md §7; `wrangler whoami --json`.
- **D-637 A hub is known by its variables, and setup never takes one over or makes a second one by itself.** A Worker is
  a hub only when its `LUNAFOLD_ORIGIN` is an `https://` address. Setup reads all Workers of the account before it makes
  anything, and stops at a hub that this computer's record does not know: `--recover` takes it back, `--new` makes
  another one. It is this computer's own only with the storage that the record names. New names are drawn
  (`lunafold-<rand6>`), and what is no hub is never touched. A recorded hub that is not in the account any more is a stop
  as well, and `uninstall` names only a hub that this computer uploaded or took back, with its account. Three plain
  variables tell another computer what it met: `LUNAFOLD_WORKSPACE`, `LUNAFOLD_MADE_ON`, `LUNAFOLD_INSTALL_SHA256`; and
  `LUNAFOLD_MACHINE_IMAGE` is there without a server too. Why: every hub was called `lunafold`, so a second computer met
  the first one's by its name and asked whether to take it over, and a yes signed every device out; a name cannot tell a
  hub from a Worker of the owner's, nor one hub from another, since `--worker-name` lets two computers choose the same,
  while the storage's name is drawn; two hubs made by accident are two workspaces that never meet, and so is a new hub
  under a daemon that still syncs with the old one. Cost: one request for each Worker of the account at the first setup;
  who may see the account's Workers can read the name of the workspace and of one computer; a hub of before shows its
  address instead until its next deploy, and counts as made on the computer that deploys it then; a hub that got another
  storage by hand counts as gone where it does not take this computer's token either. Cloudflare marks the route that
  reads the settings as deprecated and names no end; the pinned wrangler uses it at each deploy. **Deviation:** D-353,
  where setup asked for the bucket when Cloudflare does not say: it stops now. Source: config.md §4, §7;
  setup/src/io/cloudflare-api.ts;
  https://developers.cloudflare.com/api/resources/workers/subresources/beta/subresources/workers/methods/list/ and
  https://developers.cloudflare.com/api/resources/workers/subresources/scripts/subresources/script_and_version_settings/methods/get/.
- **D-638 The folder to link is found: the one that holds the projects where the owner used an agent.** The rule and the
  folders that are never linked are in config.md §7, "The linked folder". Why: the folder a command is typed in is often
  one project of many, or the home folder, and a workspace should hold them all; the home folder holds keys and
  sign-ins, and every device would get them. Cost: a folder that was found can be the wrong one, so the line names it,
  says why and how to take another; projects outside it do not sync; two used projects in one folder make that folder
  the workspace, also when the owner thought of one of them only. Source: config.md §7; state.md §10; D-190.
- **D-639 A folder that setup finds by itself stays inside the free storage.** Over `setupFolderMaxBytes` setup links one
  project of it and says why, and stops when that is too big as well. A folder that the owner names is linked at any
  size. Why: the router never refuses a computer's upload (files-api.md §3.3), so a big folder that nobody chose would
  start a bill; versions and conversations need the rest of R2's free 10 GB. That holds for `~/my-workspace` too: an
  install before can have filled it. Cost: an owner with a big folder of projects gets one of them until he names the
  folder. Sizes count before anything is packed or found twice, so setup can be too careful. Source: files-api.md
  §3.3; https://developers.cloudflare.com/r2/pricing/. **Superseded by D-807:** a budget now holds for computers too, so
  no folder can start a bill. Setup links the folder that it finds at any size, and the newest work goes up first.
- **D-640 `lunafold first-look` tells setup what this computer knows.** One internal command of the Go program answers
  with the agents, the folders and a folder's size as JSON (architecture.md §4.2), writes nothing and ends within
  `setupLookMs`. Why: the agents' profiles, the rules of what syncs and the refused disks are in that program, and a
  second copy in setup would soon say something else. A session file is data that a server or a tool may have written:
  so only the folder a session was started in is taken from it, and only when it is a real folder of this user below the
  home folder. Cost: setup needs the program before it can say anything about folders, so that download comes first; on
  a slow disk or in a very big home folder the answer is not complete, and says so, and a disk that does not answer
  gives none; the question whether an agent is signed in can go on for `agentProbeTimeoutMs` after setup has its answer,
  since an agent that is stopped while it renews its sign-in can lose it. Source: architecture.md §4.2;
  agent-profiles.md; config.md §9.
- **D-641 One way out for all that setup starts, and no program of a project.** What a run opens ends in one place, after
  the last step, a stop and a signal alike: its programs with their children, its sign-in, its temporary folders, its
  lock. The same goes for a terminal that is gone, for an output that nobody reads any more and for an error of setup's
  own that nothing caught. Only `kill -9` and a power cut skip it, and the next run cleans up. The daemon's `PATH`, and
  the one in which setup looks for programs, has no `node_modules/.bin`, nothing of npx or npm and no folder inside the
  linked one (config.md §7). Why: `npx` puts `node_modules/.bin` of the current folder and of every folder above it
  first in the `PATH`, so a repository that someone else wrote could give setup its own `git`, and the daemon its own
  `claude` for as long as it runs. Cost: a program that the owner has only in a project is not found. Source: config.md
  §7; npm's `@npmcli/run-script/lib/set-path.js`; https://docs.npmjs.com/cli/v11/commands/npx.

### Part 2: the run that asks nothing (2026-12-23)

Inputs: this repository's code and contracts; npm's documentation, read on 2026-12-23. From here on `init` calls the
parts of D-638 to D-640. Not seen here: a real Cloudflare account and a real phone.

- **D-642 A first setup asks nothing, and no file leaves before a passkey exists.** `npx lunafold` and `npx lunafold
  init` are one command, in the order of architecture.md §3.5. The questions for the folder, its name, the server, the
  address and an app password are gone. What setup took by itself stands in one line each, the folder with the key `f`
  for another one, up to the passkey. This computer's token and settings are stored before the code is shown, and the
  program in the background, which alone sends files, starts after the passkey. The agent's hooks go in earlier, so that
  a session which starts during the wait is followed from its next message; they do nothing until that program runs.
  Without a terminal and without an option setup prints its commands, changes nothing and exits 2. Why: a new person
  cannot answer these questions, and each has an answer that setup can find; a folder that was found can be the wrong
  one, so there has to be a time in which no file of it is gone yet; a script or an agent's shell that starts setup by
  accident must not make things in an account. Since nobody is asked, the rule of D-638 leaves out more by itself: what
  the system or a cloud's program made for a person's things of all kinds is never linked as a whole, on Linux also
  under the names of the person's language, and a folder in which an agent only answered questions comes after the usual
  ones. Cost: a wrong folder is seen only by who reads the line; the hub knows the first folder's name; a cloud's folder
  with a name that the rule does not know counts as any other; the first upload starts later than it could; whoever
  wants an app password makes it in the web app; `npx lunafold`, which printed the help, now sets up in a terminal, and
  `--help` prints the help; a script has to name something, such as `--folder`. **Deviation:** config.md §7 up to now (an
  app password in setup); D-638, where a folder with one session came before `~/dev`. Source: architecture.md §3.5;
  config.md §7; app/internal/firstlook/folder.go; https://wiki.freedesktop.org/Software/xdg-user-dirs/ and
  https://blog.tenstral.net/2026/04/hello-projects-directory.html (a Linux desktop's folders, and the one for projects).
- **D-643 A line says who made the passkey, in place of a question.** Setup names the device and the time, and `Not you?
  Run npx lunafold --recover`. It replaces "Is this you?" (SEC-16). `DeploymentStatus.passkeys` tells a run that holds
  only this computer's token whether a passkey exists, with the newest one's name and time. What it stops: a code works
  once and lives `setupCodeTtlMs`, so when somebody saw it and was faster, the owner's own scan is refused, and the
  terminal names a device while the owner's phone shows nothing; the recovery then ends everything that person got:
  every key and passkey, and all that he ordered and that has not run yet. What it does not stop: a person who does not
  look at the terminal; a stranger's device with the same name, since the name comes from the page; and what was read or
  run between the passkey and the recovery, now without an answer that has to come first. The question did not stop these
  either once somebody pressed Enter, which was its default, and the program in the background ran before it was asked.
  The line stays in the terminal, because the page that made the passkey could be the stranger's. Why: the honest answer
  was always yes, and a question that is always yes is not read. Cost: the first files go up seconds after the passkey,
  whoever made it; every device and server may read the name and the time of the newest passkey. An older router leaves
  the field out, and an older setup or page ignores it. **Deviation:** SEC-16 as it was applied. Source: auth.md §3, §6,
  §10; files-api.md §14.1.
- **D-644 A first setup that was cut gets new tokens by itself.** The one-time tokens of a run die with it. When the hub
  has no passkey and this computer never recorded one, the next run does the recovery of auth.md §6 without a question,
  and the hub refuses it when somebody has a passkey after all (`passkeys: "none"`). Else a recovery stays what the
  owner types: `--recover` ends every token, web session, app password, code, push address and yes, every passkey, and
  all that waits to run (`passkeys: "delete"`), asks nothing and shows one new code. Why: without a passkey nobody has
  signed in, so all that this recovery ends was made by the stopped run, and the same run makes it again; the old
  question asked for a word that few know. Only the hub can tell that nobody came in between: a computer whose key was
  never stored knows nothing of another one that took the hub over since. With a recorded passkey that is gone, other
  computers and servers may hang on the hub, and a run that only wanted to update must not cut them off. A question for
  each passkey left a stranger's one alive until the owner had answered, time enough to sign in and make another. Cost:
  one more Allow at Cloudflare after such a cut; a server that the stopped run had installed is installed again; after
  `--recover` the owner's other phones make a new passkey, a prompt that waited is sent again, and a folder with hooks of
  its own is trusted again. **Deviation:** SEC-16, which kept the passkeys that the owner confirmed. Source: auth.md
  §4.2, §6; files-api.md §15.
- **D-645 A computer that is set up is put right without a word, and never set back.** The program, the adapter,
  `config.json`, the hooks, the service and the profile's line are checked at each run and repaired. Cloudflare's page
  opens only when the hub needs an upload: the package is newer than the hub, the hub does not answer, or it says that
  it was deployed without the storage of its files (D-803). A package older than the program or the hub that is here
  changes nothing, says so and exits 1. A hub that answers but refuses this computer's token is a stop that names
  `--recover`, and so is a token that is not here. One that cannot be read, because a Mac keeps its Keychain locked over
  SSH, sends the owner to that Mac first. A bucket that was deleted under a hub is a stop too, and never made again
  empty. Why: `npx` can start an older copy from its cache, and that one would take a newer hub back to its own code; an
  Allow for a check that needs nothing there is one page too many; a recovery cuts off every other device, so it is
  named only where it helps. Cost: a change by hand of the Worker in Cloudflare is not seen by a run that has nothing to
  upload; going back to an older version needs an uninstall first. **Deviation:** each run signed in before (D-635).
  Source: architecture.md §3.5, §4.2; https://docs.npmjs.com/cli/v11/commands/npx.
- **D-646 The last line is true.** "Full moon: setup is done." comes only when the conditions of config.md §7, "The last
  lines", hold; the hub has to show this computer online within `setupHelloWaitMs` after its program was started. Else
  "Almost full:" names one missing thing and its one way on. Each first setup says these lines once: after a cut in
  front of them the next run does. `lunafold doctor` does not run at the end any more. Why: a program that was started
  can still fail to reach the hub, and the person would find out on the phone, minutes later; what setup added here has
  to be said to whoever it was added for; doctor's list is for a problem, not for a success. Cost: up to 20 s more when
  the network is slow, and then an "Almost full" that is over a moment later. Source: config.md §7, §9; files-api.md §12.
- **D-647 Setup has no step for a server.** A first setup makes none and asks for none. `--machine own`, `--own-host`
  and `--own-one-liner` go on working for whoever types them, with their questions, and the help leaves them out;
  `--machine fly` says in one line that setup makes no Fly server any more, and goes on without. A deployment that has a
  server from before, a Fly one too, keeps every step that updates and repairs it, and `--recover` on another computer
  takes the kind from the hub's `LUNAFOLD_MACHINE_PROVIDER` and does not ask. Why: most people have no server on the
  first day, and one can come later at any time; a flag that is gone would break who tests with it today. Cost: until a
  server can be added by a command of its own, a new person has only these flags. **Deviation:** none for a deployment
  that exists. Source: machine.md §3, §6; config.md §4.
- **D-648 Cloudflare's tool stays a dependency of the package.** wrangler, the largest part of what the first `npx`
  downloads, could be installed behind the first lines from a lockfile, as Claude's adapter is. It is not. Why: that
  install takes nothing from the owner's npm settings, so where npm works only through a company's registry the package
  would come and wrangler would not, and without wrangler there is no hub, while a missing adapter costs only the
  sessions from the phone; the person waits for the same bytes before Cloudflare's page either way; and it needs a second
  lockfile that the release has to pack and check. Cost: npm's own progress is all that the first `npx` shows until its
  download ends. It can be looked at again when setup needs less of wrangler. **Superseded by D-917 to D-921.** Source:
  setup/package.json; setup/src/lib/adapter.ts; https://docs.npmjs.com/cli/v11/configuring-npm/npmrc.
- **D-649 The phone shows one next step until the first reply.** The page of the setup link has one button and no field:
  the passkey gets the device's name, and Passkeys renames it. While no session exists and the hub has no server, Home
  says one thing: what to type on that computer, with its name, the workspace's name and the command of an agent that is
  there. The first session of the hub opens by itself, once, and only in the tab that made the passkey and still shows
  that step. Under its first finished reply stands one link to add a server, while the hub's `connects` holds `server`,
  it has none, and there is no second session. Why: the first reply on the phone is what shows that it works, and it
  starts in the terminal, where the agent is signed in already. Cost: two phones of one kind have the same passkey name
  until somebody renames one; a person who closed that tab opens the first session with a tap. Source: files-api.md §12,
  §14.1; stream.md §8.6; auth.md §2.

## 68. A status that is true, and a tap that arrives once (2026-12-25)

Inputs: this repository's code and tests, read and run on 2026-12-25; Cloudflare's pages on Durable Objects; MDN's pages
on IndexedDB and `fetch`. Not seen here: what the real Claude Code shows when a `PermissionRequest` hook ends without a
decision after a long wait.

- **D-680 "In sync" is proved, and a refused file stays named.** config.md §3. The state of a folder follows one rule, in
  the file sync alone: `idle` only when nothing is left to send or fetch, no error stands, the position is the newest one
  heard of and the first full look has ended. A change counts from the moment it is found until its commit was answered.
  What a warning names, and only its owner can solve, does not count. The agents' own files follow the same rule, with an
  older conversation as one file.
  An upload that was refused stays with its file, reason, time and next try. New optional fields carry it (`state`,
  `lastSyncAt`, `oldestPendingAt`, `problems`, `problemCount`); `SyncState` gets no new value. The status names such files,
  and has no name of a file anywhere else, since it can end in a bug report (D-564). Why: the control socket and
  the report guessed the state from two counters and the last error. A running upload read as 0, a refused file as `idle`
  one round later, and a paused or missing folder as `idle`. A file that is only on one disk is lost with that disk, so
  the owner must be able to see which one it is. Cost: `idle` comes later than before; the set of unsent changes is kept in
  memory by path; an upload refused for good is asked about again at most once an hour. A device of before this rule sends
  no `state`, and nobody says "in sync" of it. Source: config.md §3; stream.md §7.6; state.md §2.5.
- **D-681 The owner's pause ends by itself.** config.md §3. It lasts `syncPauseMs`, or `forMs` up to `syncPauseMaxMs`, is
  kept on the disk with its end, and changes are counted while it lasts. The pause of a folder that is too big for a disk
  stays as it is. Why: a pause without an end was forgotten, a restart ended it unasked, and nothing said what had
  gathered. Cost: whoever wants a longer pause asks again each day. Source: config.md §3, §9.
- **D-682 The router says how far each device is behind.** files-api.md §12. `Device.fileSync` is worked out from the
  newest report, the connection and the router's positions. `in_sync` needs a connected device, a fresh report of this
  connection with the new fields and a folder in it, the newest position in every namespace and nothing that waits. A
  device that is away goes on falling behind with each commit, from one running count that a commit writes in the row it
  writes anyway. A report is stale after `deviceReportStaleMs`, and for a machine without a lease that comes on top of
  `deviceStatusIdleIntervalMs`, since it reports so seldom by D-612; with a page open the router looks when the next one
  gets too old, since nothing else would tell the page. Names of files go to the owner's web session and an admin token,
  never to a device, which gets the codes of the others' warnings. Why: a report says what a device knew, not what it
  missed, and an old "in sync" is worse than none. The field is not `sync`: a page of before the rule reads another
  shape under that name, and said that a device had everything. Cost: one more number in a row; while a page is open one
  alarm every 60 to 90 s; after a commit elsewhere an idle machine reads `moving` until its next pull, up to a minute;
  the number of changes can be too high for a device that commits without a connection, until its next report. Source:
  files-api.md §12; stream.md §7.6; D-611, D-612.
- **D-683 The newest report counts, and few are stored.** stream.md §7.6. The router drops no report for coming too
  early. It stores the device's row for news at once, for counts at most once a minute, for nothing new once an hour,
  and when the socket closes; the time of the report and the positions in it stay with the socket. A device sends counts
  alone at most every `deviceCountsIntervalMs`, everything else within `deviceStatusMinIntervalMs`; the first file that
  waits after nothing did is no count alone. Its times are on the router's clock. Why: the last report of a burst was
  the one dropped, and it is the one that says `idle`; and an idle device cost sixty rows an hour of a free plan's day.
  A computer whose clock was off showed files that wait since tomorrow. Cost: after a crash of the object the counts of
  a device can be a minute old until it reports again, though nobody says "in sync" of it in that time, and its
  last-seen time up to an hour. Source: stream.md §7.6;
  https://developers.cloudflare.com/durable-objects/best-practices/websockets/;
  https://developers.cloudflare.com/durable-objects/platform/pricing/.
- **D-684 A Stop can name its reply.** files-api.md §10.7. `turnId` at `POST /v1/sessions/{id}/cancel`, passed on in
  `session.cancel`: when another reply runs by then, nothing is stopped and the answer is `{sent: false}`. A holder
  compares it too, also one whose reply runs in a terminal, and a Stop that it has not taken yet is not sent to it twice.
  Why: a Stop that is sent again after a cut would end the next reply, and in a terminal the second of two interrupted
  what was typed next. Without the field all is as before, but a page sends such a Stop once, and says "Not stopped." when
  its answer is lost. Cost: a page has to know the reply it shows, which it does. Source: files-api.md §10.7; stream.md
  §5.
- **D-685 A terminal's question outlives a short cut.** modes.md §5.5, agents.md §4.1. While the lease is only suspended
  the `PermissionRequest` hook waits on. When the lease really ended and no other device has the session, the hook gives no
  decision, so that the agent asks in its own terminal; when another device has it, the hook refuses and names it. One
  session can have several open questions of its terminal. Once the connection is back, the computer asks for the lease of a
  session whose terminal still waits, and an answer that comes after the lease has run out, or after the terminal had one,
  is refused and taken back (D-607). This changes the end of CR-30's rule. Why: each cut of a second
  denied the command in the owner's name, while his phone still showed the question and took an "Allow" that reached
  nobody; and a second question took the first off the phone. A refusal that nobody gave is wrong; a question in the
  terminal is not, because the person at the terminal answers it. Cost: a question can wait `hookPermissionTimeoutS` with
  the router away, and the terminal shows it then. Source: modes.md §5.5; agents.md §4.1;
  https://code.claude.com/docs/en/hooks.
- **D-686 Too big to sync is told with its size.** files-api.md §3.2. `invalid_name` with the rule `maxFileBytes` has the
  file's `bytes`. Why: "too big" without a number leaves the owner looking for the file. Cost: none. Source: files-api.md
  §3.2.
- **D-687 A tap is kept until the router has it.** files-api.md §3.1, §10.8, auth.md §9. The page keeps a message and an
  answer in a small database of its own and sends them again by itself until they count, with the same key or the same
  request, so that they count once. An answer that would allow something is kept no longer than the unlock behind it,
  and the check of that unlock is sent again too while the page is open: a cut right after the owner's face asks for it
  no second time. Never kept: an answer with words that the owner typed, a photo's bytes, a token. A request is given up
  when no byte of its answer came for `webRequestTimeoutMs`, and an answer counts as the router's only by its error
  body, or by the field that a route always answers with. So only the router's own `401` signs out, and not the one to
  an unlock that is over. `already_resolved` says by `same` whether it was the owner's own answer that counted. Before
  the words of a message come back after a day, the page looks for it in the conversation. D-412 stays: the copy of the
  last look has none of this. The live connection of a page tries at once, and its waits start over, when the browser is
  online again, when the page comes to the front, and when a request reaches the router again (stream.md §4.3). Why: a
  tap in a tunnel was lost with a closed page, and the login page of a network signed the owner out, or took his "Allow"
  with a page that says OK. A question of the agent can ask for a key in words that no program knows, so what is typed
  into one is never written down. And not every cut is told to a browser: his answer had gone through, and the next
  question came up to half a minute late, since the page waited for its own next try. Cost: the words of an unsent
  message lie in the browser's storage for up to a day, for whoever has the unlocked phone; a typed answer that did not
  arrive is gone with its page; a message with words that the owner also sent later counts as arrived. With the app
  closed nothing is sent. Source: https://developer.mozilla.org/en-US/docs/Web/API/IndexedDB_API;
  https://developer.mozilla.org/en-US/docs/Web/API/RequestInit#keepalive;
  https://developer.mozilla.org/en-US/docs/Web/API/Navigator/onLine.
- **D-688 A list of tools that npm did not give is no error of the sync.** state.md §13.6. The pass goes on with the last
  list and asks again after `fullRescanIntervalS`, and the status does not name it. Why: a computer without npm, or
  without a network for a moment, read as one whose files do not sync, for an hour, while each of them was level. Cost: a
  tool that the owner installed in that hour reaches his other machines later, and nothing says so. Source: state.md
  §13.6; config.md §3.
- **D-689 One folder that nobody may read does not stop the others.** state.md §8.1, files-api.md §3.2. On macOS and Linux a
  file or a folder without the right to read it is left alone with all that is in it, and `invalid_name` names it with the
  rule `unreadable`. The rest syncs, and nothing in it is a delete. Why: one such folder, as a database in a container
  leaves behind, ended each look at the workspace: nothing was sent any more, and the status said "in sync" or nothing. A
  wrong delete is the greater harm, so the record stays also when the folder has moved. Cost: what changed in there waits,
  unseen, until it can be read; a page of before this says that the name cannot sync. Source: state.md §8.1, §4.1; open(2),
  `EACCES`; https://hub.docker.com/_/postgres, "Arbitrary `--user` Notes".

## 71. The same folder after a restart (2026-12-22)

Inputs: what small disks of their own say about a folder before and after they come back under another number, and what
they hold when they are pulled: APFS, HFS+, exFAT and FAT images on macOS 27, and XFS, ext4, Btrfs, exFAT, FAT and an
overlay on XFS on loop devices under Linux 7.0. The file sync ran on the images with APFS, on XFS, ext4 and Btrfs, and
in the overlay. Before: the owner changes a file and deletes another one without a network, or right before he shuts
his Mac down. macOS gives the disk another number at the next start, so his workspace counted as another folder and
was filled from the hub again. The old text was back, his own lay in a conflict copy, and the deleted file was back.
Reviews that waited, held deletes and his own copies of rule files were forgotten, and a skill that he had just
deleted stayed on every machine.

- **D-710 A folder is known by its inode, its birth time and its volume, and the volume by its own id.** macOS tells
  that id (`ATTR_VOL_UUID`), and XFS does. Only a volume that tells none is known by its file system id: ext4 and
  Btrfs make it from the disk's own id, Btrfs from the subvolume's too, so a snapshot at the folder's place is another
  folder. One function answers for the file sync, a laptop's config dir and big files. Why: on macOS and on XFS the
  file system id is the number of the disk, which is given anew at a start and when a drive is plugged in. And the
  same number proves nothing: another drive with the same name got the number of the first one, the top folders of
  both had the same inode and, after a copy that keeps the times, the same birth, and what the other drive lacked was
  deleted everywhere. Where the disk tells no birth time the number has to be the same as well, since an inode number
  alone is given again. Cost: a workspace on a FAT drive or a network volume, or that is the top folder of an exFAT
  drive, is still filled again after the number changed. Source: state.md §9; getattrlist(2) on macOS; statfs(2),
  "The f_fsid field"; Linux `fs/xfs/xfs_super.c`, `fs/ext4/super.c` and `fs/btrfs/super.c` (`statfs`),
  `fs/xfs/libxfs/xfs_fs.h` (`XFS_IOC_FSGEOMETRY_V1`); Apple's `hfs/core/hfs_vfsops.c` (`hfs_mountfs`) and
  `xnu/bsd/vfs/vfs_subr.c` (`vfs_getnewfsid`).
- **D-711 A record without a volume's id counts when it lies on the folder's own disk, and old and new versions read
  each other's records.** A record from before D-710 has no such id, and an update often comes together with a
  restart. When the file that holds the record is on the same file system as the folder, both came back with that
  disk, and its number does not matter. The same holds for a container's own layer on XFS under a kernel before 6.6,
  where the folder has the number of the disk and no id. The id is one more field, and the record keeps the number up
  to date: a version from before D-710 that starts again compares what it knows. The folder is recorded when it is
  opened for the first time, not when its first copy is over. Why: otherwise every Mac would lose its changes once more
  with the update itself. And the records of a copy that was cut named no folder: when another one was at that place at
  the next start, such as a server's folder that had moved, what that one lacked was deleted on every machine. Cost: a
  workspace on another disk than Lunafold's records, such as an external drive, is filled again one last time when its
  number changed around the update. Source: state.md §9; README.md §2; Linux Documentation/filesystems/overlayfs.rst,
  "UUID and fsid", and `fs/overlayfs/super.c` (`ovl_statfs`).
- **D-712 What a disk forgot, or what is away with its drive, was deleted by nobody.** A record keeps the `ctime` of its
  path. When a path is not as recorded, and neither its entry nor the folder it lies in was changed since, the disk went
  back to an older state: the folder is filled from the hub like any other. A file with the recorded time and a shorter
  text lost the rest, which says the same. A record also says whether its path lay on a drive or volume that is mounted
  inside the folder. While that one is away, nothing on it is deleted and nothing else is held up. A file that is
  another one when its drive is back counts as new, since the hub's can be newer. And a scan says nothing when a drive
  came or went while it looked, or when the disk could not say what is at a recorded path, as a damaged one and one that
  was just pulled. Why: a drive that is pulled, and a computer that loses its power, forget what they had only in
  memory, and the file sync sends a change after `fileSyncDebounceMs`. Here APFS held new files back for up to 12 s, XFS
  and Btrfs for 25 s, and ext4 had them after 6 s with their time and 0 bytes. When such a disk came back, these files
  were deleted on every machine, and last week's text went over today's, on Linux also with the records on the same
  disk, since they are flushed and the files are not. Before D-710 the drive's new number could hide that. A disk image
  from a backup, a copy made with `dd` and a volume that was set back to a snapshot have the id, the inode and the birth
  of the newer one: they are the same case. An older project that its owner moves into place is not: the folder above it
  has a new time. That time may be the recorded one, since a rename gives a file and its folder the same. And a path
  that is as recorded says nothing, whatever its time is: APFS wrote the time of a rename 2 to 10 s after the rename, so
  a power cut left the right file with the time before it. The system's list of mounts tells what is a drive, and the
  number of the disk does not: an overlay and a Btrfs subvolume have several, and a Docker volume can lie on the
  folder's own disk. An `autofs` entry is none: it is there also while the disk it stands for is not. In a laptop's
  config dir a single file that the disk lost counts as evicted, like all of them when the folder was wiped (D-392).
  Cost: what the disk has of an older text, and what was not sent yet, stays beside the hub's version as a conflict
  copy, a file that was deleted right before is back, and what waited for a review is asked again, as in any other
  folder (own copies of rule files stay, D-590); one look at every recorded path when the root is opened (0.2 s for
  100,000 here), and 30 bytes for each. It is not seen when something else changed in the folder of a lost file before
  the file sync looks and no other path tells of the loss, or when an older text got a later time since, as from `chown
  -R`. A record from before the update does not say that its path is on a drive, and another drive at the same place
  counts as the first one. What another machine changes while a drive is away is written where the drive was, and the
  drive's own text is a conflict copy when it is back. A pulled exFAT drive was in the list of mounts for 0.4 s more and
  gave only errors. A disk that cannot show a file holds back all changes of its workspace, as a folder that cannot be
  read always did. Git, rsync, tar, copies that keep the times and moves of older files never looked like a loss here on
  APFS, HFS+, XFS, ext4, Btrfs and the overlay. FAT and exFAT keep only the file's own time, which such a tool sets
  back: that can cost a fill that was not needed. So can a clock that was ahead, and on FAT and HFS+ two saves within 2
  s, the second one shorter. Inside `.git` the hub's version takes the place of an earlier one (D-400). A drive that
  comes back inside the folder while Lunafold runs is asked the same, since its older text went over the newer one; and
  it is no other folder in the place of the one it covers, since each time it went or came that was told to the hub.
  Source: state.md §5.4 (D-323), §9 and §13.7; inode(7), "Last status change timestamp (ctime)"; utimensat(2); POSIX,
  Base Definitions, "File Times Update"; Linux Documentation/admin-guide/ext4.rst, `auto_da_alloc`;
  proc_pid_mountinfo(5); getfsstat(2) on macOS.

## 72. Another computer joins with one command (2026-12-23)

Inputs: the parts that were there (the request for an admin token, the claim of a new server, the yes that a passkey
signs, setup's own Cloudflare sign-in and the names of the hubs in an account), and one measurement: a secret was
written, and the Worker started anew, while the fake agent streamed a reply of 30 s under `wrangler dev`. The computer's
socket was away for 0.35 s, the session showed `paused` for that time, the reply went on without a cut, and no request
failed. On Cloudflare itself nothing was tried.

- **D-720 `npx lunafold join` puts a computer into the workspace, and there are two ways to ask.** By the workspace's
  name, or by nothing when there is one: setup signs in to Cloudflare and finds the hub. Or by a line that the web app
  shows after a step-up, with the hub's address and a code of 8 characters: no Cloudflare sign-in, and wrangler never
  starts. Both end in the same request, on every signed-in page. The computer has no question and waits for no key. Why:
  the first is what somebody types who sits at the new computer; the second works where he is not signed in to
  Cloudflare. Eight characters can be typed from a phone. A code of 40 bits is enough because it lives 10 minutes, opens
  one request and closes after five wrong ones, and it opens no more than a request. A line can be read by somebody
  else, who then uses it first: the owner's own computer is refused, and the card says that two computers showed the
  line. Cost: whoever knows the hub's address can close an open door with five wrong codes; the owner opens another one.
  The codes of an address over its limit do not count, so one address closes two lines in 15 minutes and no more. Many
  addresses can close every line; the way by the name has no door that they could close. Source: auth.md §4.7, §10; NIST
  SP 800-63B, "Rate Limiting".
- **D-721 The proof of the Cloudflare account is a Worker secret that counts once.** Setup makes 32 random bytes with
  the hub's time in front and stores their hash as `LUNAFOLD_JOIN_SHA256`. The hub takes it when the hashes agree, the
  time is within 10 minutes and it never took that hash. Why: a recovery proves the account in the same way, so there is
  no second kind of proof and no new right for setup's sign-in. The hub's clock is asked first, since a new computer's
  can be wrong. A file in the bucket would need a bucket, which a free deployment has none of. Cost: Cloudflare makes a
  new version of the Worker for each secret and deploys it at once, so a page or a computer can lose its connection for
  a moment. Two computers that ask in the same minute can overwrite each other's secret: the first then gets
  `code_invalid`, and setup makes one new proof. Source: auth.md §6;
  developers.cloudflare.com/workers/configuration/secrets;
  developers.cloudflare.com/durable-objects/best-practices/websockets.
- **D-722 The computer picks the number, never sends it, and checks the yes itself.** It sends the hash of a random
  claim and the hash of claim and number. The owner types the number on his page, and his passkey signs a text with it,
  the request, the computer's name and the hash of the claim. The computer checks the signature, the host, its own hash
  and its own number before it keeps anything, and only then shows its claim. Why: a number that the hub drew would only
  say that two screens show the same hub. This one says that the owner looked at this computer: a hub cannot say yes in
  his place, and a stranger's request beside his own fails, because its number is another one. The hash without the
  claim gives nothing to try the 1000 numbers against. Three digits, because each try costs the owner's face, there are
  three at most, and a wrong one is told.

  A stranger's card can stand first, and the owner types his own number into it. The stranger reads it there, so a
  number is good only on the computer that made it: the hub remembers what was typed for an hour, and takes a number
  only from a computer that had made it before it was first typed. The number also stays while a request asks, so nobody
  can put one that he saw on another screen on his own request. The page says how many computers ask, and begins with
  the oldest number, so after a wrong one the owner's own card comes next. A yes that comes after the number changed is
  told as that and signs nobody out. Cost: the computer takes the list of passkeys from the hub, as every device does at
  its first contact: a hub that lies from the start and also shows the page is not caught, and one without a page can
  guess three of 1000 numbers for each run. A number that by chance was typed within the hour counts as wrong, about
  once in 1000 joins. What the owner typed stands on the hub for that hour. Source: auth.md §4.5, §4.7; WebAuthn Level
  3, §7.2 "Verifying an Authentication Assertion"; RFC 8628, §5.4 "Remote Phishing".
- **D-723 A device exists only once the claim has come.** So a wrong number, a no and a run that was stopped leave
  nothing behind on the hub: no device, no token. The same claim gets the same device again while it has not said
  `hello`, so an answer that was lost makes no second one. A computer that was removed comes back as a new device. Two
  computers with one name become `MacBook-Air` and `MacBook-Air 2`. The name that a computer sends has no space, because
  one with spaces could read like a sentence of the owner's card. Why: the rule for a new server (D-627 and after it),
  for the same reasons.

  A computer that comes back has the folder, the conversations and the records of the device that it was. Taken as its
  own, a file that went from the folder in between was a delete, and it went from every computer; so did the agent's
  memory files. So the records name their device: when that is another one, nothing is deleted, what is gone is fetched
  again, and what changed is an edit. The computer also hands in the hash of the key that it still has, so the device
  that it was leaves the list and its name is free. Cost: a run that is killed between the answer and the Keychain
  leaves a device in the list. The owner can remove it, and it goes by itself when a computer that asked with its name
  comes in 10 minutes later. What somebody deleted in the folder while it was not joined comes back, and he deletes it
  once more. Source: auth.md §3.1, §4.7; state.md §6, §9, §13.7; app/internal/sync/joined_again_sync_test.go;
  app/internal/agentstate/joined_again_test.go.
  **Changed (2026-12-24):** with that hash the servers that it added name the new device too (`Device.addedBy`). The page
  of such a server said "Added by A computer that is gone" with that computer in the list, and the question that removes
  the computer did not name the server. Source: auth.md §3.1, §4.7.
- **D-724 Before the yes a computer learns that a hub is there, and nothing else.** Every code and proof that is not
  good gets the same answer. The computer says how much its disk can take and hears only whether that is enough. The
  size, the folder's place, the workspace and the other computers come after the yes. What setup reads in the owner's
  Cloudflare account (the workspace's name, the computer that made it, the day) is his own sign-in's. Why: a code can be
  seen over a shoulder, and 15 percent of a disk stay free, since a full disk stops the computer and not only Lunafold.
  These routes ask nobody to sign in, so a wrong code writes nothing any more once its address is over the limit: each
  refusal wrote two rows before, and a stranger could use up the rows of a free hub's day. Cost: "too small" says
  something of the size to whoever holds a good code; setup cannot name the size that is missing. Many addresses at once
  can still use up a day's rows. Source: auth.md §4.7, §10;
  developers.cloudflare.com/durable-objects/platform/pricing.
- **D-725 The folder comes to the same place below the home folder, and never into files that are there.** The hub knows
  the place from the first computer's `hello`. When something is there, also something that cannot be read, the folder
  goes beside it (`~/dev-2`), and one line says so. A place in iCloud Drive is left out, since a new Mac often has its
  Documents there and iCloud takes files off the disk. A place that setup would never link is refused by the rule of the
  first look, which needs the folder to be there: it is made, asked about, and taken away again. Nothing goes up before
  the first download is through. A run that was cut, and a computer that comes back, find their own folder again by its
  inode and the time it was made, not by its path alone: by the path, the work that somebody had put into a new folder
  of that name went to every computer. Why: user names differ and the place below the home folder is what scripts and
  habits know; two folders that were made apart have no common past, so a merge would guess. Cost: somebody who has a
  clone of the same project there has it twice until he removes one. A folder that a backup brought back counts as
  another one, so the files come beside it once more. Source: stream.md §7.7; config.md §7, "The linked folder"; state.md
  §9.
- **D-726 A computer is in one workspace, and an older hub is not updated from here.** On a computer that is set up,
  `join` says in one line which workspace it is in and changes nothing. When that workspace's folder is gone, it says
  that instead, with the way to get it back. A hub without these routes answers `404`: setup
  says that `npx lunafold init` on the computer that made it updates it first. Why: the config has one hub, and an
  update deploys code, storage and variables that only the first computer's record knows. Cost: one step on the other
  computer, once. Source: config.md §1, §7; README.md §2.
- **D-727 Lunafold is for several computers now, and a recovery signs the others out.** What stood in modes.md §2, that
  one laptop is supported, is gone. The places that name one laptop hold with two: the primary one, which made the
  deployment, is only the default home of a session, the one whose paths a server mirrors, and the one whose place a new
  computer takes. A recovery deletes every token and gives a new one to the computer that runs it. The others keep what
  is in their folders and join again. `lunafold first-look --hub` ends with 3 when the hub refuses the token, so setup
  can tell such a computer from one that is in, and from a hub that does not answer. Why: a recovery is for a takeover,
  and a computer that kept its token could be the one that was taken. Cost: after a recovery each other computer needs
  one more `join` and one more yes. Source: modes.md §2; auth.md §6; architecture.md §4.2.

## 73. The list of agents (2026-12-23)

Inputs: the public ACP Registry and its format, read on 2026-12-23 (46 agents); the npm metadata, lockfiles and install
scripts of its packages; the terms of the makers whose license is not an open one; ACP's pages on authentication. The
list is data, types and tests. Nothing shows it, installs from it or runs an agent of it for a person yet.

- **D-728 The other agents are one list of data, and only what passed the test is offered, system by system.** Each
  agent of the public registry is a row of `contracts/agent-list.json` or stands in `leftOut` with a reason. A row is
  offered on the systems where this version was installed, started and answered. One that fails is offered no more,
  without a label, and keeps its row, since sessions have its kind. An agent whose maker's terms allow no use through
  other software is left out. What only a person can know is written by hand in one file: the maker's terms, the place
  that an agent comes from, its whole start, a way to sign in that it does not name. The registry's word on any of that
  is a fault, and only its versions come in by themselves. Why: a profile by hand for each of 40 agents is never up to
  date, an agent that does not start is worse than one that is not there, and the registry is somebody else's file.
  Cost: the test proves that an agent starts, not that it works well; a system that no test runs on has a shorter list;
  an agent that moves or starts in a new way waits for a person. Source: agent-profiles.md §11.1, §11.6;
  https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json; https://www.codebuddy.cn/agreement/ (8.2);
  https://github.com/augmentcode/auggie/blob/main/LICENSE.md.
- **D-729 npm comes first, archives where there is no package or it does not start without its install script.** No
  install script ever runs. Unlike D-461's machine install, optional packages are installed: several of the npm packages
  are nearly empty and bring the program as an optional package for the system. Why: npm checks each part, takes the
  right one for the system and is there already, and a script of an agent's package writes into the person's home
  folder. Cost: a part of an agent that only its script builds is missing, and one that needs it is not in the list.
  Source: agent-profiles.md §11.2; the packages `@xai-official/grok`, `droid`, `@github/copilot` on registry.npmjs.org;
  https://docs.npmjs.com/cli/v11/commands/npm-ci.
- **D-730 Every byte of an agent has a hash that Lunafold ships, and no npm package is younger than a week.** npm's
  `integrity` for each package of a committed lockfile, a SHA-256 for each archive. The registry's format makes `sha256`
  optional, and where it is missing the refresh takes it from the very file that is then tested. The pin is the agent
  and not a loader: `@minimax-ai/code-acp` answers `initialize` by itself and downloads the agent later, so the list has
  `@minimax-ai/code`. The week holds for each package that an agent brings, too. Why: Lunafold starts these programs on
  the person's own computer, and a stolen package is mostly found and gone within days. Cost: a hash that Lunafold took
  says that the file is the tested one, not that its maker made it; an archive has no such wait; the lockfiles are about
  0.6 MB of the program. Source: agent-profiles.md §11.2, §11.4;
  https://github.com/agentclientprotocol/registry/blob/main/FORMAT.md;
  https://docs.npmjs.com/cli/v11/using-npm/config#before; https://socket.dev/glossary/dependency-cooldown.
- **D-731 The list and its pins change with a release, and nothing downloads one.** The rule of the profiles stays. A
  nightly test looks at what is shipped and at the newest versions, for the next pins. What an agent said comes into the
  list only from Linux, where each has containers of its own; macOS and Windows, where all run on one machine, say only
  that one passed. Between two releases the check at each start says when an agent does not answer. Why: a list from a
  server would let whoever breaks into that one server install programs on every person's computers, and one bad agent
  in a test must not write the row of another. Cost: a new version or agent waits for a release, and an agent whose
  maker takes the old download away cannot be added until then. Source: agent-profiles.md §1, §11.2, §11.4, §11.6.
- **D-732 `authenticate` goes to an agent of the list once, on the person's tap on Sign in.** Never by itself, never for
  a way of the type `terminal`, which runs the agent's own program in a terminal, and never to an agent with a profile,
  where §2.1 stays as it is. **Deviation** from §2.1's "never sent", which was written for reviewed agents. Some agents
  name only a way that cannot work, such as a key in a variable that Lunafold does not hand on. For them somebody writes
  the maker's own command (`copilot login`, type `command`), and an agent that wants a sign-in and has no way that works
  is not offered. Why: `authenticate` is ACP's only way to sign in for most of these agents; at Gemini CLI it deletes a
  saved sign-in, so it must not come unasked. Cost: a person who is signed in and taps again can lose the old sign-in; a
  written command can go stale, which no test without an account sees. Source: agent-profiles.md §2.1, §11.5;
  https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/authenticate-copilot-cli;
  https://agentclientprotocol.com/protocol/v1/authentication; https://agentclientprotocol.com/rfds/auth-methods.
- **D-733 An agent of the list gets one yes for each project, and a mode counts as asking only when a job saw it.** The
  first start in a folder waits for one tap with the agent's name and its command. A session starts in a mode that was
  seen to ask, else in the agent's own first one. One that asks less by its maker's own word, such as `accept-edits` of
  Devin or `code` of Kilo Code, is written by hand and comes last. One that asks nobody is never offered. The same job
  showed that Gemini CLI runs `uniq a b`, which writes a file, without a question. So its profile has rules of its own
  now (`settings.rules`), which win over a trusted project's. Why: nobody can know of every agent what it does unasked,
  and a mode's name is only the maker's word. Cost: one tap more than an agent with a profile in a project without
  settings files; a mode that asks nobody, and that nobody read about, can be picked after that tap. Source:
  agent-profiles.md §4, §5, §11.3; https://agentclientprotocol.com/protocol/v1/session-modes;
  https://docs.devin.ai/cli/reference/permissions; https://kilo.ai/docs/code-with-ai/agents/using-agents;
  https://geminicli.com/docs/reference/policy-engine/.

## 74. Any agent, on every machine (2026-12-24)

The owner picks an agent, Lunafold sets it up on every machine, he signs in, and that is it. A conversation can go on
with another agent. The rules are in agents.md §3.12 and §3.13, handoff.md §13 and files-api.md §10.10 and §12.1.

- **D-734 The added agents are one list in the settings, and every device sets up all of them.** `settings.agents`, at
  most `addedAgentsMax`, changed only by two routes with a fresh passkey tap. Devices read it from `welcome` and
  `settings.changed`, so no message was added for it. Claude is always there and never in the list: only an agent at the
  full level is on every machine without an Add (`AgentProfile.On`), and only for such a one setup opens a sign-in. What
  the app says of an agent, where its sign-in lies and which files make it run something are data of its profile, and
  the lists of files that never sync come from there. Why: a session can move to any machine only when its agent is
  there; and an agent is a program that runs on all of them, which a stolen web session must not be able to add. Cost:
  disk space on a machine that never uses the agent, and a machine where it has no build says so. Source: config.md §6,
  stream.md §5, auth.md §4.4, agent-profiles.md §1, §11.2, state.md §10.3.
- **D-735 A device gets another agent's session only when it said that it can.** The capability `agents`, then the state
  `ready` in its own report. The router asks both before it stores anything, and answers `agent_not_available` or
  `agent_not_signed_in`; a server that is off is started first. A mode of the agent needs the step-up of a laptop unless
  the profile or the list knows that it asks before every change, or it is the first one that the device names: that one
  stands behind the project's one yes. Why: devices of different ages work beside each other, and an older one would
  start Claude for any kind; and a mode's name proves nothing about what it asks. Cost: after an update of the router
  alone nothing new works until the devices are updated too, and a harmless mode that nobody tried asks for the tap.
  Source: contracts/README.md §2, stream.md §5, files-api.md §10.3, auth.md §4.4.
- **D-736 A sign-in opens on a computer, also the one for a server.** The page asks with a passkey tap, and the
  computer opens the maker's page or a terminal window. For a server that is the computer that added it, which reaches it
  over SSH. Nothing that the owner types or pastes goes through the router. Why: most ways to sign in end at an address
  of the computer itself or ask for a code in a terminal, and a key on its way through a web page would be one more place
  to lose it. OpenCode needs one only while it lists no model that it can use: with a model of the person's own settings
  its list of logins is empty, and the page asked for a sign-in that nobody needs (run). Cost: a server that was added
  with a line from the phone has no such computer, so the page shows a line for the server's own console. A model that is
  named and does not answer shows only in a reply. Source: agents.md §3.10, §3.12, agent-profiles.md §2.1, §11.5, auth.md
  §3.1; https://agentclientprotocol.com/protocol/v1/authentication; https://opencode.ai/docs/providers; run.
- **D-737 What is wrong with an agent travels as a code.** `problem` is one of a closed list, and the page has a sentence
  for each. A failed setup is tried again after growing pauses, and at once after the owner's tap; one that is signed out
  is asked again after the same pauses. An agent that does not answer within `agentStartTimeoutMs` has failed, in a
  session after a second try. Why: an agent's own error text can hold a path, an address or a key,
  and it is in the maker's words. Cost: a rare failure reads "other", and its text is only in the device's own log.
  Source: agents.md §3.12, stream.md §7.6.
- **D-738 A copy lives beside the agent's owner, and a person's own file wins over nothing.** On a computer
  `~/.lunafold/agents/list/<kind>`, on a server `/data/agents/<kind>`, owned by root. An agent with a profile runs from
  the program that is there when its version fits. The kind of an own file starts with `my`, the file itself is the yes,
  and it shows on its computer alone. A device writes down each process that it starts for such an agent, and ends what
  an earlier run left before it starts one. Why: an agent must not be able to change another one's program, an uninstall
  has to find every copy, a file that somebody sent must not take the name of a known agent, and some agents live on
  when their input closes, so after a crash two would work in one folder. Cost: two copies where the person's own version
  does not fit; and a program that an agent put into a session of its own can still run on. Source: agent-profiles.md
  §2.2, §6.1, §8, §11.2, agents.md §3.12.
- **D-739 A change of the agent makes a new session, and a person sees one.** `conversationId`, `continues` and
  `continuedBy` tie them. Exactly one is current, and only the router says which. Every handover begins with the same
  words, `HANDOVER_START`, and the router drops such a message from a device without `agents`. A terminal that still has
  the old session hears which agent goes on. The new agent reads the conversation in the router, so the end of it goes up
  first, and a router without room for that says so before anything changes. The project stays where it is: a change
  sends none of its files, and a device says apart what of the two is missing (`filesOnly`). The files of a cut reply that
  did not get to the new agent's device are named to it (`handoverFrom.pendingPaths`), as to any agent that goes on. On a
  server that is off the change is the owner's Start. Why: a session's id, files and namespace belong to one agent, and
  no agent can read another's; so the new one gets the conversation as text. Cost: a handover fills part of the new agent's
  context, and going back to an agent before is a new session too, with the whole text again. A change on a computer
  that has the whole conversation on its disk still waits for the router to have it. A reader from before this
  decision shows two sessions. Source: agent-profiles.md §7, handoff.md §13, state.md §13, agents.md §4.4, modes.md §8.1.
- **D-740 The old session is given up only when the new agent has answered.** An answer is a first message, thought, tool
  call or question of it, or a reply that ended well. `turn.started` is not one, and a basic agent's reply that ends
  without a word is a failed one, in every session (Cline 3.0.77 ends it so when its model refuses). Until then the old
  session keeps its place, its queue and its cut reply, and any failure gives it back as it was, with the reason. A
  message that waits, also with a cut reply or for its project, is the new agent's first one when the owner writes none.
  A change runs at most `agentChangeTimeoutMs`, without the time in which the folder waits for the owner's trust or the
  device gets the project ready. A server that stops, is off or starts holds a change up and does not end it: a new agent
  that was cut there is started once more. No agent of the conversation starts while another one of it may still run, also
  not after a change that was given up. Why: a signed-out agent and an empty account start a turn and then fail, and the
  owner would be left with a session that cannot answer; two agents in one folder write over each other; and who stops
  his server in the middle of a change wants both. Cost: the first seconds of a change show a session that waits, and a
  message sent then goes to the agent that answers at the end; an agent that has a reason to say nothing reads as one that
  could not answer; and a stop waits for a new agent that says nothing, unless the owner says now. Source: handoff.md §13,
  agent-profiles.md §6.1, modes.md §8.1, environment.md §10.1;
  https://agentclientprotocol.com/protocol/v1/prompt-turn.
- **D-741 A session of a basic agent moves between replies, never inside one.** "Now" and a closing lid cut the reply, as
  the owner's Stop does, and the conversation says so. After a crash or a power cut the reply goes on once, as any other
  does: nobody had stopped it. A basic agent that does not end a stopped reply within `acpCancelWaitMs` is ended. Why:
  only Claude's records and adapter let a cut reply go on somewhere else without doing a step twice. Cost: the owner
  sends one more message after such a move. Source: agent-profiles.md §3, §6.4, handoff.md §2.1, §11.
- **D-742 A model has its exact name and version, and the device writes it.** "Opus 5.6", "Default (Opus 5.6)". The name
  comes from the model's id, without what a gateway or a date adds to it, or from the agent's own list, also the one in
  the answer to a start. An id in an unknown form keeps its own word. Why: "Default" and
  "Opus" say nothing about what answers, and names in a page would be old with the next model. Cost: "Default" stands
  alone until an agent has named its model. Source: agents.md §3.13, the public package
  `@agentclientprotocol/claude-agent-acp` 0.118.1 (`dist/session-model.js`).
- **D-743 An added agent that nobody uses costs no request.** Claude's namespace is still read once in
  `fullRescanIntervalS`; the others only when a head or a grant says that there is news. Why: that look is 24 requests a
  day for each agent and device, and the owner's free plan has a daily quota. Cost: a hint that got lost is made up for
  at the next connection or grant, not within the hour. Source: agents.md §3.12, stream.md §5, config.md §9.

## 75. Codex: its sign-in on a server, its setup there, what a key costs (2026-12-24)

Inputs: runs of the published packages `@openai/codex` 0.171.0, 0.178.0, 0.179.0 and 0.180.0 and
`@agentclientprotocol/codex-acp` 2.16.1; Codex's source at `rust-v0.171.0`, `rust-v0.179.0` and `rust-v0.180.0`
(github.com/openai/codex, `codex-rs/` below); OpenAI's pages. Three packages below `app/internal/agents/codex/` hold it,
and nothing calls them yet.

- **D-750 Codex signs in on a server through its own sign-in, driven as data in two halves.** The half in the
  container starts `codex app-server` as the agent's user and sends `account/login/start`, with `chatgpt` for a
  browser and with `chatgptDeviceCode` for a code. The lines of agents.md §3.11 go between it and the person's
  computer. That one takes only `https://auth.openai.com/oauth/authorize` with the parameters that Codex sends, each one
  once, and shows a code only for `https://auth.openai.com/codex/device`. The browser is the first way: nothing is
  typed, and no setting of the account changes. The code is for where no browser opens, and later for a phone. Codex
  makes and keeps the tokens on the server, and Lunafold names itself to OpenAI as `lunafold`. OpenAI's link stands in no
  program's arguments: the browser gets an address of the computer's own listener, the first one that asks there gets a
  cookie and is sent on, and when there is a second one the person goes on by code. Why, line by line: every user of a
  computer can read the arguments of its programs, and with the link he could sign the server in to an account of his
  own, which no line could tell; a file that only the person can read does not do instead, since a browser from a snap,
  as Ubuntu's Firefox is, cannot open one in a hidden folder; `codex login` typed into a lost connection goes on waiting
  in the container, and a code typed then would still sign the server in; Codex ends a browser sign-in only when
  somebody asks for the page to which it sends the browser, and that address holds tokens, so the container asks for it
  itself; it answers a refusal with status 200; and it says `success: false` for a login that is stored when a later
  request fails, but sends `account/updated` only for one that is stored. So `codex login status` decides, and where the
  server had a login before, a failed one needs that message, too. Cost: a layer over a part of Codex that can change,
  which is why a test drives the published one; a Codex that puts something new into its link needs a newer Lunafold for
  the browser way; that way needs a free port on the computer, the one that Codex names, else the person types a code;
  somebody on the same computer who reads the listener's address, is there before the person's browser and has signed in
  at OpenAI before that one asks still wins; OpenAI's page lets local and open-source applications go on with this,
  recommends its newer Sign in with ChatGPT, and never allowed it to a hosted service. **Deviation:** none; §3.10 stays
  as it is for Claude. Source: agents.md §3.10, §3.11, §8.8; `codex-rs/login/src/server.rs`,
  `codex-rs/login/src/device_code_auth.rs`, `codex-rs/app-server/src/request_processors/account_processor.rs`;
  learn.chatgpt.com/docs/app-server, learn.chatgpt.com/docs/auth, learn.chatgpt.com/docs/environments/dev-box; RFC
  8628, section 5.4; snapcraft.io/docs/reference/interfaces/home-interface; run.
- **D-751 Codex's setup goes from computers to servers, and of `config.toml` only what Lunafold knows.** What goes:
  `AGENTS.md`, `AGENTS.override.md`, `prompts/`, `skills/` and each `<name>.rules` right in `rules/` of `CODEX_HOME`,
  the skills of `~/.agents/skills`, and the keys of `config.toml` on a list: the model and how it reasons, answers and
  sounds, how much of a project's instructions and of a command's output it reads, its tools, and the servers of
  `mcp_servers`. Every other key stays, also one of a later version. The two folders of skills are one tree, and a server
  has a skill in one place, since Codex takes neither of two with one name. Codex's own `skills/.system` stays. No
  computer takes another one's setup (state.md §13.7), and no `config.toml` of a computer is ever written.
  What looks like a secret stays, by state.md §14.1 and §14.3 and by what §13.7 says of a key without a form of its own.
  Of an MCP server's `env` and headers only that entry stays, but with a secret in its command, its arguments or its
  address the server stays as a whole: without it, it would be another program. So does a rule with one, and when that
  one asks or forbids, the rules of its file that allow stay with it, since one of them could allow what it was there
  for. A word that only begins like a token, as the tool `hf_jobs` does, is none. The other files and all names of files
  go as they are, as Claude's do. A `config.toml` or a rules file that Codex cannot read, such as one saved halfway, does
  not go: with the first Codex does not start on a server, with the other it has no rule at all.
  Left on the computer on purpose: `projects`, since a yes for a folder counts on one device;
  `approval_policy`, `approvals_reviewer`, `sandbox_mode`, `sandbox_workspace_write`, `default_permissions` and
  `permissions`, since a session of Lunafold's has its mode from the owner's pick, and full access on a laptop must
  not become full access on a server; `hooks` and `notify`, since they start programs of the computer, and Codex runs
  no hook that nobody reviewed; `shell_environment_policy`, since it decides what commands see;
  `cli_auth_credentials_store`, since a sign-in into a keyring fails on a server; `model_providers`, their addresses and
  `forced_login_method`, since the login there belongs to another service, and with another maker in `model_provider` the
  names of the models, too; of an MCP server `http_headers_helper`, which prints a login, and `required`, with which a
  server that lost its secret keeps Codex from starting; of `host_executable` the paths of a Windows PC, which are an
  error on Linux; files that a key names. Why: Codex should know on a server what it knows on the computer, as Claude
  does, and a list of what goes fails to a missing preference, where a list of what stays fails to a leaked key. Cost: a
  new setting of Codex's reaches servers with the next release of Lunafold; `web_search = "disabled"` and a no to
  statistics do not reach them; an MCP server that lost its secret does not work on a server until it gets one there; a
  comment in `config.toml` does not come along. Source: state.md §13.5, §13.7, §14, §14.5;
  `codex-rs/core/config.schema.json`, `codex-rs/config/src/mcp_types.rs`, `codex-rs/execpolicy/src/parser.rs`;
  learn.chatgpt.com/docs/config-file/config-reference, learn.chatgpt.com/docs/build-skills; run.
- **D-752 A server joins Codex's `config.toml` and `default.rules` with its own, three ways.** Codex writes "yes, and
  don't ask again" for a command as one line into `rules/default.rules`, and for a tool of an MCP server as
  `approval_mode` into `config.toml`. These two files are joined by the rule of state.md §14.6; the base is the
  computer's text that the server's copy was last joined with. What only the server has or changed stays: its other
  keys, `projects` too, its own MCP servers, a token or arguments that it got for one of the computer's. What both
  changed is the computer's, and what the base has and the computer has no more goes. A no of either side counts. A yes
  that was given on the server counts there for the same program only, and without a base not at all. A server with a
  model provider of its own keeps its own model. Of the server's own rules, those that allow stand before the computer's
  and those that ask, forbid or narrow after them, since Codex takes the last network rule for a host. A computer's
  rules file that is not whole is refused, and the server keeps its own. For a computer whose file is gone or cannot be
  read, what allows goes, and what asks or forbids stays until it has one again. Every other file is the computer's as it
  is. Why: a rule that the owner takes back on his computer must not live on where the agent runs alone, and one that he
  gave on the server lasts over the next change of his setup (D-906). A join of two texts alone cannot tell these two
  apart. Cost: what somebody takes out on the server of the computer's setup comes back with its next change, so he
  turns it off there instead (`enabled = false`, `disabled_tools`); a rule of the server's own that uses a name of its
  file, is indented or shares its line with another one is gone then, and so are its comments; the owner's file is
  written anew there, with its keys in another order. D-582 said that Lunafold never writes such a file: that holds for
  computers. Source: state.md §14.6; `codex-rs/execpolicy/src/amend.rs`, `codex-rs/execpolicy-rules/src/policy.rs`,
  `codex-rs/config/src/mcp_types.rs`, `codex-rs/core/src/mcp_tool_call.rs`;
  learn.chatgpt.com/docs/agent-configuration/rules; run.
- **D-753 What Codex costs with a key comes from its session file and OpenAI's price list.** Codex writes a
  `token_usage_record` for each answer of a model, with the model and its tokens: new input, input from the cache,
  input written into it, and output. Each is priced on its own, by OpenAI's list for that model, at the price for long
  input when that one request is over OpenAI's limit for it, and at the price of the faster service when the session
  uses it and the model is sold in it. A model that is not in the list costs what the dearest one on OpenAI's page does,
  a service that is not there six times the standard price, and where the record names another model than the turn did,
  the dearer one counts: 0.180.0 names the model that the person has just picked for the request that compacts the
  session before, and that one still goes to the model before. In these three cases the sum says that it is not exact.
  What reviews commands in the mode Auto review counts, too: since 0.175.0 its requests stand in the session's file as
  `raw_response_completed`, so its own file is left out then. Only the records of the file's own session count, since a
  fork of the older kind (`history_mode` `legacy`) begins with those of its parent. The list is one file, with its
  source and its day: these are OpenAI's numbers, not limits of ours.
  Why: the daily limit of modes.md §11 counts the cost that an agent reports, and `codex-acp` reports none, so with a
  key nothing would ever stop. The sums in `token_count` do not do: they leave out the request that compacts a
  session, and in a forked one they hold what its parent used. Too high is the right mistake for a limit: it pauses
  too early and says so. Cost: a new price counts only with the next release; an answer that was cut leaves no record,
  and neither do the title that `codex-acp` asks for once, a second review of commands beside the first one before
  0.175.0, the fees of a tool that OpenAI bills by the call or a surcharge for a region, and nobody sees when a project
  at OpenAI has the faster service as its default; so the figure is no bill, as with Claude (modes.md §11). A helper's
  session has a file of its own, to be counted with its parent's.
  Source: modes.md §11; router/src/control/sessions/sessions.ts `applyUpdate`; `codex-rs/protocol/src/protocol.rs`
  `TokenUsageRecord` and `RawResponseCompletedEvent`, `codex-rs/rollout/src/policy.rs`;
  developers.openai.com/api/docs/pricing, read 2026-12-24; run.

## 76. The order of a stop and a start (2026-12-23)

The pieces of §53 get their order (D-754 to D-757): who decides, who does it, and what has to be true before a server
goes off. D-758 to D-761 connect them, so an own machine has a Stop and a Start where there is a way for both. What each
part does is in power.md §10 to §14, §6.4 and §8.6, modes.md §8.1, and machine.md §6 and §6.9.

- **D-754 The router keeps one record for each server, and it moves only by events.** A stop is reply, saving, going
  off, off; a start is starting, on (power.md §11, §12). Each change is stored before the message that follows from it
  leaves, every message carries an order id that runs once, and an order that nobody answered is `timeout`, after which
  the router reads before it does anything else. Every wait has an end that the owner sees: `not_stopped` or
  `not_started`, with the reason. A stop is taken back until the server goes off; after that a Start waits its turn.
  Every sequence begins with the owner. A server is called off only when its connection is closed and its own helper or
  a read at the provider says so, not on the word of whoever stopped it; where only the closed connection shows it, the
  router reads later. One that may run and cost money has a Stop, also after a start that did not end well and in the
  starts after that one. A word can go into a line that is dead, so each `hello` brings back what still counts: a
  server that is on hears `back` again, and a laptop its open orders with their old ids. Why: messages get lost, come
  twice and come late, a router is ended at any moment, and here a mistake costs money or work. One table can be tested
  whole; flags in several places cannot. Cost: a start whose answer is lost waits for a read before the next way is
  tried, up to some minutes; a stop through the provider shows as such until the read says `stopped`; a host that hangs
  in its shutdown shows as off until the read after `powerOffWaitMs`, with every laptop asleep until one wakes; and
  when a start fails in that time before anybody could look, nobody says that such a host still runs. Extends D-519.
  Source: power.md §10.2, §11.1, §11.4, §12.2; the durable storage of the router ([alarms and
  storage](https://developers.cloudflare.com/durable-objects/api/storage-api/)).
- **D-755 A server never goes off before it said that everything is with the router.** The router waits for the running
  replies. Then the server does the rest as one step, in this order: it looks for programs that an agent left running,
  ends its sessions, and saves. It looks first because the end of a session can end such a program. Only the process
  that said `saved` powers its host off for that order, within `powerSaveStallMs`. What is not with the router is named:
  also a file that changed faster than it went up, one that waits for the owner, and a folder that nobody could look
  through. Files wait on a disk that stays. Where a stop erases the disks the stop ends, and goes on only with a yes for
  exactly these files, given by a digest. Programs need a yes too. A laptop that sees at the provider that a stop would
  erase a disk nobody named, or that a group would replace the server, ends the stop too: the start key cannot see it.
  Why: the owner agreed to a stop, not to the loss of
  an hour of work. Cost: a reply that runs all night keeps the server on all night, unless the owner says now; of a log
  that never rests the last whole version counts; a process that an agent starts in a reply and keeps in a process
  session of its own counts as a program, so a stop can ask once too often; a server without a connection cannot be
  stopped from Lunafold when it
  can hold work; and Docker's folder of a server with `comesBack` survives a stop anyway, so the question for exactly
  these files is a second wall that is rarely needed. Source: power.md §1.5, §10.3, §11.3 to §11.5;
  [instance store](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/instance-store-lifetime.html);
  [setsid(2)](https://man7.org/linux/man-pages/man2/setsid.2.html).
- **D-756 A laptop adopts a server by what it knows itself, and one yes makes a start key.** Extends D-512 and corrects
  power.md §5.1: the address that a server connects to the router from is no proof, because only the router says it. The
  proofs are the address that this laptop itself used, the tag that another laptop of the owner's wrote, and the owner's
  answer in the terminal, which no page can give. A server that is made like another one can have its tags too, so at
  AWS, Google and Azure a second tag says which server the first one is for. A machine that the owner removed is
  forgotten on every laptop: nothing runs for it any more, and its tags come off. The yes for a start key is one tap
  with an unlock: it lets one laptop put one key for one server once, within `startKeyTapMs`, with its own token, so no
  admin's token is needed on it. One tap on the server's page with the same unlock takes the key back. A key that the
  router forgot, or that a new one replaced, is deleted at the provider by an awake laptop, and is done only when that
  laptop said so. Why: the router must be able to do no more than stop and start what the owner added, even in the wrong
  hands. Cost: a server that was added with the printed line, or that has only a private address, asks once in the
  terminal; an address that the provider gave to another server of the same owner since would count as a proof for that
  one; a router in the wrong hands could name once more the server that this laptop added last, also after the owner
  removed it, since its address is still the proof; a laptop without a proof reads the server once an hour; and a key
  that was forgotten while no laptop wakes stays at the provider, and can start and stop that one server. Source:
  power.md §5.1, §8.6, §13; [launch more like
  this](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/launch-more-like-this.html), which copies the tags.
- **D-757 What only the host can do is a piece in the image, and the installer has one hook for all.** machine.md §6.9.
  A piece runs as root before and after the container starts and answers with lines of a few exact forms: a setting, one
  volume, a graphics card, a capability. install.sh does nothing else for it, and a piece that fails, hangs or talks
  too much never ends an install. The forms and names that a graphics card and admin rights will need are in the list
  already. What root does follows from root's own files alone: the options are kept where only root can write, and a
  container that is made again without install.sh gets its environment and its labels from the one that it replaces. The
  first piece puts the helper of D-515 there with a new verb, `restart`, which any host with `comesBack` allows, and has
  Docker start with the server. Why: three features need root on the host, and each change of install.sh is a risk for
  every install. Cost: an update has to start `docker cp` and a few scripts, some seconds; a user with Docker and
  without `sudo` gets no helper; after an uninstall Docker still starts with the server, which the piece says; and the
  list of forms is a promise that later versions keep. Source: machine.md §6.9, power.md §6.4;
  [docker container cp](https://docs.docker.com/reference/cli/docker/container/cp/),
  [docker container run](https://docs.docker.com/reference/cli/docker/container/run/) (`--env-file`, `--label-file`),
  [systemd.link](https://www.freedesktop.org/software/systemd/man/latest/systemd.link.html) (only the first matching
  file applies).
- **D-758 A session keeps its place while its server stops, is off or starts, and a message alone never starts a
  server.** modes.md §8.1. The reply that runs is not touched: its session stays `running` until it ends, and nothing new
  is delivered. Every other session takes prompts, keeps them queued, and is `paused(machine_offline)`; all of them go
  on by themselves after the next `hello`. A page offers "Start and send", which is a Start and then the prompt. It is
  D-453 with one difference: a start of an own machine costs money and needs an unlock. A session that somebody
  continued in a terminal on the server is a program, since the router knows of no lease for it, and the Stop asks once.
  Why: a prompt can come from an old page, a retry or a device with a token, and none of these is the owner saying that
  he wants to pay. Cost: a prompt that was typed for a server that is off waits until somebody starts it, and the page
  has to say so; and a terminal that only stands open on the server makes a Stop ask once too often. Extends D-453,
  D-754. Source: modes.md §4, §6, §8; power.md §11.5.
- **D-759 A pick of a server that is off is the owner's Start.** modes.md §8.1. Picking it for a session, or making a
  session with its `deviceId`, starts it when a way works now, with the same unlock as the button. The router checks the
  unlock and the way first and changes nothing when one is missing. While the server starts, a pick is taken and starts
  nothing twice. While it stops, a pick is refused: the owner just asked for the opposite, and a Start takes the stop
  back. Why: whoever picks a machine wants the work to run there, and two taps for one wish are one too many; a session
  that moved to a machine that nobody can start would be lost from sight. Cost: the pick can answer
  `403 step_up_required`, so an older page shows an error there until it is loaded again. Extends D-453, D-754. Source:
  modes.md §4.1; auth.md §4.4.
- **D-760 A server at home gets its yes from a laptop in its own network, when it is added or updated.** power.md §1.3.
  The look of install.sh says the server's address and its gateway's card, the laptop compares them with its own network
  (§7 there), and only a sure `yes` gives install.sh `--at-home`. Nobody is asked and nothing is sent. Without it the
  server says `not_seen`, has no plan and stays always on. Why: a rented computer behind address translation looks like
  one at home, and powering that one off could leave the owner without a way to start it; the address alone shows
  nothing, since many networks give out the same ones ([RFC 1918](https://www.rfc-editor.org/rfc/rfc1918)), but the
  card of the gateway is another one in each network. Cost: a server at home that was added from elsewhere, or with the
  printed line, has no Stop until it is added again from a laptop at home; a server without systemd has no helper and
  can say `not_seen` although it was seen; and a new router at home does not take the yes back. Extends D-756, D-757.
  Source: power.md §1.3, §6.1, §7.
- **D-761 One Stop and one Start, on every page and in the terminal, and old and new versions side by side.**
  `lunafold stop <name>` and `lunafold start <name>` do what the card does, with the laptop's own token, on this laptop
  alone (power.md §11.2, §12.1). The capability `power` guards every new message, and every new field is optional: an
  older server, laptop, router or page leaves a server always on, or shows it with the older fields, and any order of
  updates is safe. An update never starts or stops a server: setup leaves one that stops or is off as it is, says so in
  one line, and does it the next time (machine.md §6). A recovery ends the server's key before it can know that the
  server is off, so there it says how the server comes back, `npx lunafold add`, and ends well (auth.md §6). Removing
  the server ends its order. The router stores a record only when it changed, and how much is still to save at most
  once in `powerSaveStallMs`. Setup makes `LUNAFOLD_START_KEY_SECRET` once. Why: the owner updates his parts one after
  the other, and a half-known stop is worse than none; and the hub runs in his own account, whose free plan counts the
  rows that it writes ([limits](https://developers.cloudflare.com/durable-objects/platform/pricing/)). Cost: a server
  that is off can stay one version behind until setup runs again; after a recovery without it, its owner removes it on
  his phone and adds it again; after a router started anew in the middle of a save, the card can show an amount that is
  up to a minute old; and a removed server can still go off when the order had left. Extends D-512, D-754. Source:
  power.md §10.1, §11.1, §14; files-api.md §13.
- **D-762 A Windows PC stops and starts no server so far.** Its daemon leaves the capability `power` out, so the router
  sends it no plan and counts it as no way, and `lunafold stop` and `lunafold start` there say in one sentence that the
  app or another computer does it. Why: the rules for finding and running a provider's tool (power.md §5.3) read modes
  and links of Unix, so on Windows every tool counted as missing, and the owner was told to install one that he has.
  Cost: a server that only a computer can stop needs a Mac or a Linux computer that is awake, or a start key. Extends
  D-420, D-756. Source: power.md §5; config.md §3.
- **D-763 A server that a pick starts waits for what another device has to send first.** modes.md §8.1. The pick takes
  the unlock and moves the session, and the start is ordered once the router has all of it. Why: at the pick the router
  knows only whether it refuses every upload (D-811). A project that is larger than the room that is left failed on its
  way, and the session stayed where it was, but the server had been started for it. It stayed on and cost money, and
  nobody said so. Cost: the upload and the start of the server take their time one after the other, and when the other
  device sleeps meanwhile, the server starts only once it is back. Not covered: a device that runs the session, has said
  nothing of a missing part and is refused only as it lets go of it. Extends D-759, D-811. Source: modes.md §4, §4.1.
- **D-764 A stop takes a used-up day for an answer, and says what the files that stay wait for.** power.md §11.3. In the
  step `save`, `platform_quota_exceeded` is a refusal like `insufficient_storage`: two in a row end the save of that
  folder. While the router has no room for the files that stayed, the card and `lunafold stop` say that they stay there
  until it has, and not that they wait for the next start. Why: the code is retryable, so a stop on such a day took the
  router for one that is away. It tried again for more than six minutes, with requests of a day that had none left. And
  whoever started the server for its files paid for it, and nothing went up. Cost: on a used-up day a stop right before
  midnight UTC leaves files that would have gone up minutes later. The room is the one for what can wait: `left` does not
  say which files those are, so in the last part of the room the words promise too little, and never too much. Extends
  D-755, D-805. Source: files-api.md §1, §3.3.
- **D-765 A server says what only its disk has before it goes off, and from then on nobody waits for it.** power.md
  §11.3. Right before `saved` it registers each session whose `behind` changed, after a pass over them that runs already.
  It also sends a `device.status` when something began or ended to wait for room or for the day, and an idle machine does
  so at any time. Where the router looks for the rest of a session, a server that stops, is off or starts is there only
  while it is connected. Why: it registered its sessions every half minute, so what the last save could not send was not
  said. A session that rested there went to the laptop with older files, and no word told the owner. One that had been
  `behind` when the save began stayed so after all of it had gone up, and no device got it before the next start. The
  status of an idle machine comes every `deviceStatusIdleIntervalMs`, so the router did not know what waited on a server
  that went off before that. And in the 20 s after the end of the connection a pick was taken that nobody could serve.
  Cost: a stop with such news takes up to `deviceStatusMinIntervalMs` longer. Not covered: a file that stays since the
  line was too slow, or that only its owner lets go, is in the stop's `left` and makes no session `behind`. Extends D-612,
  D-755, D-811. Source: stream.md §3, §7.5, §7.6; modes.md §4.

## 77. A server's graphics card, set up by itself and used by a session (2026-12-24)

Inputs: section 55 (gpu.sh); a setup on a rented Ubuntu 24.04 server with a Tesla T4: ready 64 s after its start,
without a restart, and there again after one; the hook for the host's pieces (machine.md §6.9) and the order of a
restart (power.md §12.3); Docker's pages on CDI and on `docker run`; Claude Code's page on its memory files.

- **D-970 The server first, the card after it.** machine.md §7.9. The container starts without the card. A unit of
  root's then runs the setup and makes the container again with the card, once. The install does not wait for it: what a
  piece says is shown when it ends, so a wait there would be minutes of silence before the server is known. An add
  follows the state in the hub instead. Why: a server is of use without its card, and a lost connection must not stop a
  package job. Cost: a new server's container is made twice, and `compose.yaml` names the card only from the next
  install on; who runs compose by hand before that gets a container without it, until Docker or the server starts again.
  Source: machine.md §6.9; https://docs.docker.com/reference/cli/docker/container/run/.
- **D-971 The card never keeps the server down.** machine.md §7.9. A container that Docker cannot start with the card is
  made again without it, before anything else is tried. The unit runs at each boot and each start of Docker, repairs
  what it can with `setup`, by itself at most once in `gpuUnitMinGapMs`, and gives the card back when the setup works
  again. No call to the card or to Docker is without an end, and a stop of the unit waits for no program that hangs in a
  dead driver. Why: Docker does not try a container again whose device is unknown, so the server would be away until
  somebody looks; and a unit that waits for a dead card holds the server's own shutdown up. Cost: after such a start the
  sessions run without the card until a quiet moment. Source: machine.md §6.9, §7.5;
  https://docs.docker.com/engine/containers/start-containers-automatically/.
- **D-972 A container is made again only when it is quiet.** machine.md §7.9. No reply, no start of a session, no
  program that an agent left, and no command that somebody opened in it, as a sign-in has. Why: the setup ends just when
  the owner signs his agent in or sends his first message. Cost: a program that runs for days keeps the card away for
  days; the page says so. Source: power.md §11.5.
- **D-973 The restart for a driver is the restart that there is.** machine.md §7.10, power.md §12.3. Replies end and
  everything is saved first, also on a new server. There the router begins it without a tap, once, since the owner
  agreed to it with the driver; the server looks once more right before. On a server in use the page offers it. Why: a
  second way to restart would be one that saves nothing. Cost: with a router from before this, the restart waits for the
  owner, who sees it only in the server's own files. Changes "nothing starts or stops by itself" for this one case.
  Extended by D-979. Source: machine.md §7.3.
- **D-974 The state of the card travels as root wrote it.** machine.md §7.11, stream.md §7.6. Root's unit writes one
  file, the runner sends it, the router checks it. It carries the boot id: a state from before the last start says
  nothing. Every field is optional for older versions. Why: only the host knows why a card is not there, and `hardware`
  can only say that none is. Cost: for some seconds after each start the page shows no state. Source: stream.md §7.6.
- **D-975 One yes for the driver, in the add.** machine.md §6.8, §7.9. The agreement names NVIDIA's license and the one
  restart, together with Docker, and only where the driver is missing. The add looks for that with gpu.sh over its own
  connection; the pasted line names it for every server, since nobody has looked. At a terminal of the server the line
  itself is enough. A no to the driver alone still adds the server, and is kept. Why: NVIDIA's terms say that using the
  driver accepts its license, so the owner has to have read it; the toolkit and a driver that works need no question.
  Cost: a server from before this shows "off" with the command until its owner runs it. Extends D-633. Source:
  https://docs.nvidia.com/datacenter/tesla/driver-installation-guide/.
- **D-976 An agent is told about the card once, for the whole machine.** machine.md §7.12. One sentence in the file that
  the agent reads for every project on a machine, written by the runner into the container and nowhere else. Why: an
  agent that does not know of the card trains on the processor. In a message it would stand in the conversation and
  travel to other machines. Cost: an agent without such a file has to look for itself. Source:
  https://code.claude.com/docs/en/memory.
  **Changed (2026-12-25):** the image has words of its own in that file, which say what a server is and where its
  projects' tools stand (environment.md §10.6). The runner writes its sentence behind them and takes only that away
  again. Before, each start on a server deleted them, or put the sentence in their place.
- **D-977 A card that worked before gets time, and is not given up.** machine.md §7.9, §7.11. At a start the container
  keeps it for `gpuLateMaxS` while the unit looks on. After that the container goes on without it, the unit looks once
  in `gpuUnitMinGapMs`, and gives it back when it works. A card that dies while the server runs is `lost`, says so with
  the restart that can help, and stays in the container. Why: a server with eight cards or a slow one answers minutes
  after its start, and it is the first look that would take the card away for good. Cost: for up to `gpuLateMaxS` the
  page shows no word of a card that is really broken, and an agent finds it missing meanwhile. Source: machine.md §7.2;
  https://docs.nvidia.com/deploy/xid-errors/.
- **D-978 A container with a card shares more memory.** machine.md §7.9. With the card it gets
  `gpuSharedMemoryPercent` of the server's memory as `/dev/shm`. Why: Docker gives 64 MB, and programs that train a
  model hand their data from one process to the next through it, so they stop with an error there. It is a limit and
  no reservation: what nobody writes takes nothing. Cost: a line form more in the installer (`shm-size`, machine.md
  §6.9). Source: https://github.com/pytorch/pytorch#using-pre-built-images;
  https://docs.docker.com/reference/cli/docker/container/run/.
- **D-979 A restart that nobody tapped says so, and the kernel that starts next is looked at first.** power.md §6.3,
  §10.3, §12.3; machine.md §7.4, §7.10. The order carries `idle`, and the server's helper then asks the card's unit
  whether anybody uses the server. For the owner's own restart the unit has one no: a next kernel without its driver or
  its start files, whoever installed that driver. Where the restart does not come, nobody hears of a failure, and the
  page offers it. Why: only the host knows of a login, another container or a package job, and a server that starts a
  kernel without its driver, or not at all, is worse than one that waits. Cost: a server that was used within its first
  hour needs one tap. Extends D-973. Source: power.md §6.3; machine.md §7.4.

## 78. Big files between devices (2026-12-24)

Inputs: data.md and its decisions (§51); the code that is there since then (`app/internal/data/`,
`app/internal/runtime/datapipe/`); the guard of state.md §9; the outbound rules of the providers' own pages. The capability
`data` switches it on (D-776).

- **D-768 The router keeps who has which version, and a device's word mends it.** The router has the record of each data
  set and a list of holders; it sees no byte, no manifest and no name inside a pack. A device says each change until an
  answer comes, and once a connection the number and a digest of all that it holds, with the version and the
  `manifestId` of each. When they differ from the router's list, it sends the list in pages, and the router takes it as
  the truth. The table of data.md §4.2 and longer stories are one file, `examples/data-moves/DataStories.json`, that the
  router and the stand-in in Go both run. Where the table is not enough, data-moves.md §4.4 has the rules: a copy that
  the router does not know is said again and keeps its number, and a delete that counted only because nobody else was
  known to have a copy takes none from a device that turns up with one. A device that finished a transfer that the
  router no longer knows hears `not_found` and says all that it holds. A laptop's delete that takes many files from
  other devices waits for the owner, with the limits that ordinary files have (state.md §9), counted against all files
  of the workspace; when nobody else has a copy, nothing waits. The records are a few pages and one row for each message
  since the pages were written. Why: a message can be lost on every side, the router's storage can go back to an older
  state, and a list that is wrong sends forty gigabytes twice, names a holder that has nothing, or takes the only copy.
  A number alone does not see the last two, since a number can be given twice. A plain yes to a word that the router
  could not use left a version out of the list, and an older one replaced it. With the digest a connection costs one
  short message when all is well. One file of stories, because two programs that read one table by themselves differ
  sooner or later. Pages, because a row for each data set and copy read more than the free plan's day has with 2,000 big
  files and a hub that wakes for every word. Cost: a router that starts anew reads all records of a workspace, also when
  it needs one. A pack that lost as many files as it got is not seen as a loss: the device says only how many files it
  has. Source: data.md §4.2, §4.3; state.md §9; app/internal/contract/fakes/data.go;
  https://developers.cloudflare.com/durable-objects/platform/pricing/ (rows read and written).
- **D-769 One function without a memory decides who gets what.** A computer wants every big file of its workspaces, a
  server those of a project once the owner picked it for that one (D-1161), and whoever is asked for gets it. What
  the owner waits for goes first, then the newest. A path is straight or there is none: a file that no device with a key
  can bring stays where it is, and the page says where. No card, no warning and no question comes from any of it. A
  version on its way is not ended by a newer one, since a file that is written faster than the line is would never
  arrive. A server never gets back by itself what it deleted. Why: the same facts then give the same plan, after a
  restart of the router too, and each rule is a line of a table test. Cost: it reads all records of a workspace for each
  plan. Two computers, two servers, and a server that was added by the pasted line only have no way between them yet.
  Source: DECISIONS.md D-485; data.md §5.2, §6; modes.md §4.1;
  https://git-annex.branchable.com/preferred_content/standard_groups/ (a client wants what is in its working tree).
- **D-770 A transfer's secret is only in memory, and a transfer ends by silence.** The router makes a secret for each
  transfer, tells the machine first and the laptop after the machine's answer, and keeps a row without the secret, once
  it ran for `dataSaveAfterMs`. A restart of the router ends nothing. When a device needs the secret again, there is a
  new transfer, and what arrived is kept (data.md §5.3). Each device names the transfers it knows in its report, so one
  that nobody runs is seen without a timer. A receiver says every `dataProgressMs` that it works, also while it reads
  its own disk, and one that says nothing for `dataStandstillMs` has ended it. A device takes no transfer with a side
  that it does not know. Why: a secret in a table is in every backup of it, and it opens nothing after the transfer
  anyway. The machine first, because the laptop calls and would be refused by one that knows nothing. A side that it
  knows, because the id of the other side names a folder on the laptop with a key and settings of ssh.
  Silence, because a receiver may read forty gigabytes of its disk before it asks for a piece: a limit for bytes that do
  not move would be wrong on a slow disk or useless on a fast one. Cost: one small message every 30 s for each transfer,
  and a transfer in its first seconds is told anew when the router stops.
  Source: data.md §6.5, §6.6; app/internal/runtime/datapipe/laptop.go `Run`; stream.md §4.
- **D-771 Results come home at the pace of the work, and nothing costs by surprise.** While something works in a project
  on a server, the newest file and the pack of each results folder come once a day, all of it when the work ends, and
  what is smaller than `dataMinBytes` in between (D-1162). Nothing that nobody asked for leaves a server after
  `dataAutoOutboundMonthlyBytes` in a month, unless a laptop reaches it in its own network, nor goes over a network that
  the computer's system calls expensive. What comes by itself fills a device to `machineSpaceMaxPercent` of its room;
  only what somebody asked for, and on a server the data of a session that runs there, goes down to the reserve. Only
  the owner's ask passes these limits: a server that asks for a file gets it sooner and no more, and only from its own
  projects. The own network is told by the subnets of the computer's cards, never by an address that is private, and a
  byte counts even where nobody can say whether a provider does. Why: a checkpoint of 10 GB that is written again every
  half hour is 480 GB a day. Small results are the logs that one wants to watch, and a pack that changes all the time
  would be the newest result for ever, so no checkpoint came. An agent on a server can ask for anything, and the bill is
  the owner's. A server behind a VPN has a private address too, and its provider bills for it. Cost: the last checkpoint
  of a running training can be a day old on the computer; the page can ask for it. The router does not know every
  provider's free allowance, so one number stands for all. Source: data.md §5.5;
  https://docs.digitalocean.com/products/droplets/details/pricing/ (outbound transfer past the allowance is billed for
  each GiB); https://developer.apple.com/documentation/network/nwpath/isexpensive.
- **D-772 A dataset appears whole, and a stopped database is one switch.** The data sets of an input folder come
  together the first time and are placed as one, and the page shows such a folder as one line. The folder of a database
  that is stopped, below a data folder that git ignores, travels as any other data: `dataStoppedDatabasesTravel` was
  `true` until D-1163, and one function tells such a folder by the names in it. Why: a program that finds half a dataset trains on
  the half. A database that runs has its files open, so they wait; a stopped one is a consistent copy, and whoever puts
  it into the project's data folder most likely wants it there. It is one place, so that another answer changes one
  line. Cost: a dataset waits for its last file, and when it does not fit, none of it comes. A database that is started
  on both sides makes two versions, and the second one stays as a conflict copy. Source: data.md §2.1, §2.4, §5.4;
  https://www.postgresql.org/docs/current/storage-file-layout.html;
  https://www.postgresql.org/docs/current/backup-file.html (a file copy is good only of a server that is shut down);
  https://redis.io/docs/latest/operate/oss_and_stack/management/persistence/ (`appendonlydir`; `dump.rdb` is renamed
  into place).
- **D-773 The router marks an index entry whose file is a big one.** The index and the records of big files are in one
  database, so each answer with entries says `data: true` where the path has such a record, a deleted one too. The mark is
  worked out for each answer and stored nowhere, and the entry stays as it was. A device that knows big files leaves a marked
  path to its data layer; any other sees the ordinary file as before. The record of a deleted big file is kept as long as
  there is a marked entry. Why: the other way was to read the list of big files before the first page of the index, and to
  keep both lists in step after that. Then there is a moment for each file in which a device knows one list and not yet the
  other, and deletes the file or brings it back. Cost: one query more for each page of the index and of the feed, and the
  old content of a file that became a big one keeps its room in the router's storage. Source: data-moves.md §4.5; state.md
  §3; https://developers.cloudflare.com/durable-objects/best-practices/access-durable-objects-storage/ (a transaction
  covers every table of the object).
- **D-774 A file that becomes a big one names the entry that it comes from.** The first `put` says the version of the index
  entry that the device had, and whether the file still has its bytes. An entry older than the current one is refused with
  `invalid_state`, an unchanged older file gets the answer `older` and goes to the trash, and a change that was made on the
  same entry is the next version. Ten stories in `examples/data-moves/DataStories.index.json` say each row, and the router
  and the stand-in in Go run them. Why: on the first day every computer finds the same old files, each as new. Without the
  entry a computer that slept for a month would make its old copy the first version, or every one of them would get a conflict
  copy of the same file. Cost: a device whose index lags behind says a big file one look later. Source: data-moves.md §4.5;
  data.md §4.2.
- **D-775 A big file becomes an ordinary one with one commit.** The commit says `fromData` with the version that the device
  had, and in the same transaction the record ends and names the new entry. Any other put on a big file by a device that knows
  them, by the page or by WebDAV is a conflict with `data: true`. Why: with two messages, a delete here and a put there, one of
  them can be lost: then the file is with both sides or with none. A page that replaced the old entry would believe that it
  saved, and no device would show it. Cost: one optional field of a put. A device that knows no big files may still write
  the old entry, and its version is seen by the others only when its program is new. Source: data-moves.md §4.5; state.md
  §4.2.
- **D-776 Big files are switched on by one capability, and turning back loses nothing.** `data` in the `hello` of a device and
  in the `welcome` of the router. When one of them lacks it, both do what they did before. A device keeps the version of a
  marked entry and the file's last size and time, so an older program that is started again finds nothing changed. Before
  the first `welcome` a file that is data by the rules waits. Why: computers, servers and the hub get a new version on
  different days, and a version that is taken back must not take files with it. Cost: a file that waits for the first `welcome`
  is not sent by anybody for that time. After turning back, a big file that was deleted meanwhile can come back on that
  computer from its old entry. Source: contracts/README.md §2, §3; data-moves.md §2, §4.5.
- **D-777 A session waits only for what git needs, and its agent hears what is still coming.** A new holder waits for big
  files that git tracks and for git's own packs, with the limit for no progress that every step of A2 has. Of the others
  the agent gets one sentence with their names and sizes, whichever agent runs. A server gets the big files of a project once
  a session was started there or moved there by the owner's pick, and the router keeps that until the server is removed. Why:
  forty gigabytes take an hour, and most work does not need them in its first minute. An agent that finds a folder missing
  and hears nothing downloads the data again or makes it up. Cost: an agent can start a training too early, and has to
  wait then. Source: data.md §2.1; handoff.md §2.2, §11 rule 8; data-moves.md §5.1. D-1161 says what else picks a server.
- **D-778 One `rm -rf` asks once, and what leaves a workspace leaves no traces.** The deletes of ordinary and of big files by
  one device count together and are one question for the owner. A folder of which only the case of the name changed is renamed.
  A workspace that is unlinked loses its records of big files and what was kept beside them, never the files, and a device
  with a new id takes its folder for a new one. Why: a project has both kinds, and two cards for one command ask the owner to
  put them together again. Records that outlive their workspace would say, when the folder is linked again, that everything
  that changed meanwhile was deleted. Cost: the smaller kind waits for the answer to the larger one. Source: state.md §9;
  data.md §4.3, §5.4; data-moves.md §4.3.
- **D-779 The computer that adds a server puts the key for big files on it, and git's big files are not held for review.**
  setup writes the line over the owner's own SSH session after the installer, tries it once, and takes it away with
  `uninstall` or when the server is removed there. A server that was added with the pasted line gets none. Files in
  `.git/lfs/objects/` are data like git's objects: they no longer count as files that run code. Why: the owner's session is the
  one moment at which nobody has to be asked for a password or a key. A pasted line runs without any computer that could
  hold the other half. Git LFS names each object by the hash of its content, and a server's session makes them as it makes
  commits. Cost: a second computer has no straight path to the server until `add` runs there too, which makes a key of its own;
  until then the page says where the file is. Source: data.md
  §6.1; data-moves.md §10; state.md §10.4; https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md (the OID is the
  SHA-256 of the content).
- **D-997 The router says with every line where a big file ended, and that version decides.** A big file becomes an
  ordinary one, and that is deleted or written again. Two ways tell a device of it: `data.changed`, and the entries
  and deletes of the feed. They come in any order, late, twice, or wait for a transfer, and a restart can lie between
  them. In the meantime a program can write a new big file at the path, which must not go for old news. So each entry
  and each delete that came with the end or after it has `wasData`, the version of that end, and the device compares
  it with the version that its data layer has: the same or older goes, a newer one stays (data-moves.md §4.5). It
  compares in one step with letting go, since the router's answer for a new file can come between the two. And after a
  start it waits with all this until the records of the data layer are open. When they never open, it waits with that
  one file alone, after a few tries, and says so. A records file that the database cannot read is put aside, and new
  ones begin: a deleted big file can come back then, a smaller harm than a device without big files. The router has
  the records and the index in one database, so what it says of both in one answer is true of one moment. Three rules
  make the comparison sure. **An entry of any kind counts:** a folder or a link that took the place of a big file is
  as new as a file there. A `put` of an older version meets it as a conflict, and a commit with `fromData` counts as
  one of a deleted file only when the index has nothing there. A device names such an entry when no folder or link is
  on its own disk: one from before a rule stays in the index, and the file would wait for ever for somebody to delete
  it. **No path gets a number twice:** when the router
  forgets records, it keeps the highest version among them, one number for each workspace, and a path without a record
  begins above it. **Without a record the entry wins:** a `put` has to name it, whatever its `base` is. Only a number
  above all that the router knows is newer than the entry, since then its storage went back (§4.4). Why: the first way
  was to remember what the feed had said until the word came, and the word until the feed had said it. Two hostile
  reviews found eight orders in which such a memory was stale, lost with a restart, or stopped the program: a deleted
  file stayed on one computer, or came back on all. Two more found what the three rules mend: an edit that was in no
  folder any more, devices that never agreed, and an old big file in the place of a month of work. What it costs: one
  number in the lines of paths that had a big file, and one row for each workspace of which records were forgotten. A
  router of before does not say it: then the index is asked for an entry, and a delete waits for `data.changed`. Until
  that came the file can come back, so the router is updated first (D-567). The router forgets an end after
  `historyRetentionDays`. A computer that was away for longer takes the ordinary file that is there by then, and its
  own goes to the trash, or becomes a conflict copy when it was edited. Where that file was deleted too, it says its
  old big file again, as a new one. A program that knows no big files and puts a folder or a link at the path sends
  the big file to the trash of every device: such an entry is not marked. Source: the reviews of December 26 and 27,
  2026; data-moves.md §4.1, §4.4, §4.5.
- **D-998 The way that a start gives through the router carries the next versions too.** Whether a new version of a file is taken or
  waits (`no_path`) asks for a straight way, and between two computers also for the way of their start, in its direction: what
  the command reads goes there, what it makes comes home. Why: the first training came home, and the second one into the same
  folder never did, nor did data that was changed after the first. Cost: none; the day's limits count each version as before.
  Source: data-moves.md §4.4, §5.8.
- **D-1160 Stop, Pause and Remove count the big files too.** A server that stops looks for new big files at once, waits
  while they go to a computer, and names those that stay; bytes that go straight are progress like an upload. A workspace
  that the owner paused sends and takes no big file on that device. The question before a removal names the big files
  that only this device has, and the list keeps their names with the device they were on, until he takes them off. Why:
  the router has no byte of them, so an answer from its index alone says "saved" about a checkpoint that a stop erases,
  a pause that lets a dataset over a phone's hotspot is none, and what goes with a removed server is gone. Cost: a stop with
  a computer awake takes as long as its last checkpoint needs, and a server without a computer awake keeps it until its
  next start. Source: power.md §11.3; data-moves.md §3.4, §7, §8, §10.
- **D-1161 A server has the big files of the projects that the owner picked it for, and no word of a server changes that.** The
  owner picks it when he starts or moves work there, and when he brings a file of the project there. A session that a server
  registers or leases itself picks nothing, nor does a connection. What a server says of files in any other project is
  `forbidden` and counts for nothing, unless the file came to it by a transfer. Two rules stand beside it. A version that no
  device could fetch does not become the current one while another device has one (`waits`). And what the owner does to a
  folder on the page or a drive takes the big files in it along, or is refused with their names. Why: an agent goes on in
  whatever folder it likes, so its own sessions would have opened the ignored data of every project to that server, with
  the private files in it. A computer without a key would have ended what the others do with each other. A folder that was
  renamed without its big files left them at the old name, and put the small files from before at the new one. Cost: a
  server's results in a folder that nobody picked stay there until the owner starts work there or brings one. A program on a
  server cannot ask for more. The page cannot copy or delete a folder with a big file that was an ordinary one before.
  Source: data-moves.md §3.2, §4.4, §4.5, §5.1.
- **D-1162 What a job sends home is counted by the day, and its last version has a part of the month.** Small results of a
  project that works share `dataResultsDayBytes` a day to each computer, and while it works its results stop
  `dataOutboundKeptPercent` before the limit of the month. The newest result is told by the file's own time. A plan is made
  for the room on a disk only where something waits for room. Why: a checkpoint of 60 MB that is written again every five
  minutes was below the size that is paced. It sent 17 GB a day, the month was over in six days, and the last checkpoint
  waited for the next one. A job that writes says its room every half minute, and each word made a hub that sleeps read all
  records: two thirds of the free plan's day for one job. Cost: a project that writes more than a gigabyte of small results
  a day has the rest at home when the work ends or as the day goes by. One row for each small result that comes home while
  the work goes on. Source: data-moves.md §5, §5.3, §5.6, §5.7; config.md §9;
  https://developers.cloudflare.com/durable-objects/platform/pricing/ (rows read).
- **D-1163 A device brings only what is good at the other end, looks only where something changed, and asks a refused key
  once a day.** The folder of a database server stays where it is, a database in one file travels only without changes in
  the file beside it, and neither is placed under a program that has it open. Names of secrets in an ignored data folder
  stay, and what the owner leaves out of a pack is gone from its next version. What stays is named. The first time that a
  file of a computer and one of a server meet in an input folder, the computer's keeps the name on both. A look reads the
  paths that the system named, and everything once an hour. A folder of more than `dataPackMinFiles`, now 20, small files is
  one pack. Where a path is in a pack and also a data set of its own, that one counts, and the device that wrote the pack's
  file keeps it beside. A laptop that deletes its own file of that path leaves the pack's, which nobody saw there. So does any
  device when the pack's is newer. Less room is said once an hour, or when a transfer found too little. A device that is asked
  for a version that is not here says at once what it has. A copy that nobody waits for goes in front on a Mac that starts
  nothing in the background state within `dataBackgroundStartMs`. When the system does not say
  who has files open, nothing takes the place of a file, and a file that has rested is read all the same. One such question
  stands at a time, for at most `dataUseMaxMs`, and nothing else waits for it. Why: half a database opens as a damaged one, or as one
  that lacks its last changes without a word. Git's line for `data/` is often there because a token is in it. A look at
  100,000 files took 8.4 seconds the first time and 0.4 seconds after that, for each event, and one that goes to a single
  path takes 0.02. Of 300 pictures of 100 KB each was a transfer of its own: they were not there after two minutes, and as
  one pack they are in three seconds. With 20 as the limit, two computers that both have `data/` bring one path in both
  forms on their first day. A version then went round for ever, or a text was left only in a trash. A job that writes said
  its room 2,880 times a day. A server that counts failed
  sign-ins locks its owner out, and a laptop that wakes tried again each time. A process that hangs in the kernel, as at a
  network disk that is gone, never says what it has open: each look left one more thread that waits for ever, and all big
  files stood still. The router believed in a file that a step had moved aside, and the others waited for it until that device
  connected again. On a Mac with several builds at work an `ssh` in the background state got no turn for minutes, so a stop left
  the last result on its server. Cost: a copy to or from such a Mac takes its part of the network beside a call. A database
  server's folder is moved by a dump. A file of data with the name of a secret has to be
  renamed to travel. A change whose event the system lost is found up to an hour later. A key that was put back by hand is
  tried after up to a day, or after `add`. While a process hangs, no version is put over a file that is there. A small file
  of a computer that grows over `dataMinBytes` on a server comes home with a copy of the old text beside it. A laptop that
  deleted its own file of a pack's name lacks the pack's until that one changes.
  This replaces what D-772 says of a stopped database.
  Source: data.md §2.1, §2.3, §2.4, §3, §5.4; data-moves.md §3.4, §4.4, §9, §10, §11; https://sqlite.org/tempfiles.html;
  https://sqlite.org/howtocorrupt.html (a database copied without its journal);
  https://www.postgresql.org/docs/current/backup-file.html (a copy of files needs the server stopped, and all of them).
- **D-1164 What the router can carry, it carries, and one file never holds another.** A file up to `maxFileBytes` that
  git does not ignore goes through the router as an ordinary one, also a big one, while it fits into `roomBig`:
  `bigFilesPercent` of the storage budget, less all that is stored. The straight way of data-moves.md is for what is
  larger, for what does not fit, and for data folders that git ignores. The file sync alone decides about the room, with
  one check of the file's contents, and the data layer asks it. A file that did not fit goes through the router later,
  when there is room. Seven rules came with it. A put on top of a deleted record is the next version. A link or a folder
  at a big file's path goes up with `fromData`. Only the data layer's own note of a file says that nobody changed it. A
  change that the router refuses again and again is left out of its commit. A file that git ignores is judged by its
  folder and its name, also when git tracks it. A line of a pack is newer than an entry that its file has from before.
  And a file counts as the version that it is, also while a rule leaves a newer one out. Why: a computer without a key
  to the server has no straight way, and neither has one that comes while the first is off. So a file of 80 MB that
  every computer got before would have reached one of them. A link in place of a big file was refused, and the whole
  commit with it, so small files beside it did not sync at all. An edit that a server made just before it heard of a
  delete was taken for the deleted version, and went with it. One file of a data folder that was added to git by force
  belonged to nobody: each device refused the folder's versions for it, and nothing of the folder moved any more. A
  folder that was ignored for a while came back with its old texts on every device. Cost: such a file is read and hashed
  before its way is known, and it has a history that takes room, which gives way as any other (`historyGivePercent`).
  Two files that come at once to two devices can both be told that they fit. The second one is refused then, and goes
  the straight way. Source: data.md §2.1; data-moves.md §1, §4.5; files-api.md §3.3, §5; state.md §2.5.

## 79. Environment values, switched on (2026-12-23)

Inputs: section 56; the code of the yes to modes (app/internal/runtime/owner); the order in which the engine prepares,
fetches and starts (app/internal/runtime/engine/create.go, handoff.go); the profiles of the agents; Claude Code's pages
on environment variables and settings (code.claude.com/docs/en/env-vars, /settings); git's pages on configuration and
ignored files (git-scm.com/docs/git-config, /gitignore).

- **D-780 Every device checks the owner's yes to values, with the check that it has for modes.** A machine takes a copy
  and a computer seals by a yes only when the signature is good under a passkey that the device kept from its first
  contact. One function checks both kinds of yes, and compares the hub and the passkey that the text names with the
  record itself. A deleted passkey takes its yeses for values along and ends no file. Why: the router hands the yes on,
  so its own word for it says nothing. Two checks would grow apart. A device forgets a passkey that the router lists no
  more, so a yes of a deleted one could be checked by nobody and would stand on the page without any effect. Cost: a
  device whose first contact was before the first passkey, or that knows none of those that are left, takes no yes until
  it is reset; deleting a passkey asks for its projects again. Source: auth.md §4.5; values.md §5.3, §5.5.
- **D-781 A key read over SSH wins, and without one the key in a checked yes counts, for the one project of that yes.**
  Where a pin differs from the router's key, no yes helps. A yes for every project vouches for no key. A machine that the
  router once called removed gets nothing sealed any more, whatever it says later. Setup reads the key itself after an
  install over SSH. `lunafold doctor` and `values send` name each server that has only a yes. Why: a server that was set
  up with a line in its own console would get no values at all, and the owner would not learn why. The page never asks for
  a yes to every project, so such a text could only come from a router in foreign hands. A pin that went with the word
  "removed" could be taken away by one false answer. Cost, said openly: this is weaker than D-539. The router writes the
  text that the passkey signs and the prompt does not show it. So somebody who took the router over can put one project
  and a key of his own into the text that the owner's next touch signs, a sign-in too, for a server without a pin or for
  one that he invents. Then he reads what computers seal for that project. A pin keeps him out of that server's place
  alone. Source: values.md §3.3, §8; machine.md §6.
- **D-782 The question is an item of the folder's trust, once for a project and a server.** The runner adds a group
  `values` to the list, for every agent. Its digest covers the project, the server and the server's key, not the names or
  their number; the record of it counts for every agent. While it is in the list, the agent's own trust of the folder
  counts for nothing. Why: the card that the owner reads at a first start is the moment at which he can judge it, and a
  second card would teach him to tap. More values ask nothing new, as D-543 says. The flag of the agent came along from a
  computer, where nobody asked about a server. The adapter of an agent does not know a server's values, and the next
  agent would need the same code again. The router takes the item for the session's own project only, since the button
  signs what the item names. A start that waits names its agent (`SessionRequest.agent`), so the card and the ring do too.
  A reply that moves waits for nothing, so the chat says that the values are not there, and the session goes back after
  that reply: the next prompt asks. Cost: a project that starts on a new server waits once for a tap, also where the
  agent trusts its folder; an older page shows the item among the others and can only start without the values; the
  prompt after such a reply starts its agent anew. Source: agents.md §3.9; files-api.md §10.3; values.md §5.6.
- **D-783 One passkey prompt gives the yes and trusts the folder, and "Start without them" is a full answer.** The page
  asks for the yes first and then posts the trust, which the fresh `stepUpAt` lets through. The trust alone sends no
  value, and its record keeps the question away; the yes stays on offer on the machine's page. Why: two prompts in a row
  for one decision are one too many, and a single request for both would need the router to undo a half. In this order a
  failure in between leaves a yes and a card, never a start that believes it has values. Cost: a yes can stand for a
  start that never came; it is listed and one tap takes it back. Source: auth.md §4.4; values.md §5.6.
- **D-784 The values are in the file before the agent starts, a start never fails for them, and one without them says
  so.** The runner asks and writes as the last part of A4, waits at most `valuesReadyWaitMs` for copies that a connected
  computer still seals of the session's own project, and looks at its files again when the project's files have come.
  After a wait in vain it waits for this project no more until its entry changed. When the agent starts and allowed
  values are not in place, the chat says it in one line with the reason, and a file that cannot be written is a warning
  of the machine. Why: an agent that starts first runs the project without its database and tries to repair that. A4
  comes before the files of a first session, so the folder is not there yet. A sleeping computer seals nothing, so
  nobody should wait for it, nor for another project. There are many reasons for a missing value and the owner sees
  none of them, but he sees the chat. Cost: up to 10 seconds at a first start; one request to the router at every start.
  Source: handoff.md A4; values.md §6.1, §6.2, §6.5.
- **D-785 A computer sends by itself, looks at its own disk to know when, and the later edit wins.** At a `welcome`, at
  `values.changed`, when an environment file changed, and right before a session leaves the computer. It looks at every
  project on its disk, also at one that rested for months. One look asks the router three times for all projects
  together. A file must stand unchanged for 15 seconds and not be empty. Each request says when the file got its text
  (`edited`), and between two computers the later time wins, whoever looks first. A file that is found after another
  computer had sent it, and that is younger than that, has no such time and gives way. Why: a command that the owner must
  remember is one that he forgets, and then a server runs with last month's key. The file watch of the sync leaves these
  files out on purpose. Reading sizes and times every 15 seconds costs no request. Without `edited` a computer that woke
  after a week sent its old text over a newer one, and a new server got the file of whichever computer looked first. A
  new laptop's `.env` is mostly a copy of `.env.example`. A project is used again on a server before anybody opens it on
  the computer. Cost: a change is out after half a minute, not at once; the clocks of two computers must agree to about
  the time between two edits; names of projects reach the router also when no server ever needs them; each look reads
  the folders of all projects. Source: values.md §4.2, §4.4, §4.5; config.md §9.
- **D-786 Values stay out of chats, titles, memory, events and commits, as far as a device can tell them.** They join the
  device's own secrets. A value counts when its name says that it is a secret, or when it is long and has a run of letters
  and digits, as keys have; numbers, paths, hosts and short values never do. Of an address its password and the parts that
  look like a key count, and of a key on several lines each long line too. A value stays in the list until the process
  ends. The image gives git a machine-wide ignore list. Why: without it the seal would hold on the way there and the first
  `cat .env` would send the values readable to the router. A rule that took every value would put marks into every text
  with `true`, `us-east-1` or a model's name, and a mark in a moved conversation stays one on a machine without that file.
  An agent's own file tool numbers the lines, so the whole key never stands there. The list never gets shorter, since a
  transcript that is read again would otherwise send up what was hidden before. git's one global list takes the place of
  the user's default one, so it also holds the line that Claude Code keeps there. Cost: a value under 8 bytes, a plain
  word or name under a harmless name, one that is encoded or cut in two, and `git add -f` get through. Source: state.md
  §13.2, §15.1; stream.md §8.7; values.md §6.7, §6.8; git-config, `core.excludesFile`; code.claude.com/docs/en/settings.
- **D-787 Every step has a way back.** The yes: one tap. The computer's values in place of the server's own:
  `POST /v1/values/again`, once for each time and for the files that the server has then. A project that is gone: its
  computer lets the router forget the files a day later, when the router lists no such project, the space is on its disk
  and the project is not. `lunafold values forget` does it by hand, at once. A file that is gone in a project that is
  there: its names go, so that no start waits for it, and what a server has stays. Why: D-544 keeps a server's own value
  also when a program wrote it by mistake, and nothing undid that. A renamed project left names behind for ever. A folder
  that is only not mounted must not look like a deleted one, so all three signs are needed. A folder that was deleted by
  mistake comes back from the history without its `.env`, and then the server's copy is the last one: hence the day.
  Cost: two routes and one command; values that a machine made itself stay, since a database there has them; a server
  keeps the values of a deleted project for a day. Source: values.md §4.4, §4.6, §5.4, §6.6.
  **Changed (2026-12-24):** since D-723 a computer that joins again is a new device. The names that the old one had
  sent made the card and the chat say for ever that the computer with the values is asleep, also when the same computer
  was back and awake. So a computer that has the file takes over the names of a removed one, whatever its edit is, and
  hears of each removal. Names that nobody takes over stay: else an agent would start without values in silence
  (values.md §6.5), and they are the only hint at what an `.env` held whose computer is gone. The card and the chat
  promise the values from any computer that has them, no more from that one. Source: values.md §3.4, §4.2 to §4.4,
  §6.5.

## 80. A project's environment (2026-12-23)

What a project needs to run on a server, read from its own files and made there (environment.md). Inputs: the code as it
is; the files of public projects; the pages of the tools; and trials in a container with npm 6 to 11, pnpm 7 to 12, yarn
1.22 and 3.0 to 4.19, bun 1.5, uv 0.14, poetry 1.5 to 2.5 and pipenv 2024.4. D-798 to D-801 say what is done, D-788 to
D-797 (2026-12-24) when, and who is asked and told. One constant switches the second part on.

- **D-788 A message waits until its project is ready, and the chat shows it by then.** On a machine the holder first looks
  at the project for up to `projectReadyShowMs` and sends nothing. When there is work it sends `turn.started`, makes the
  project ready and then gives the message to the agent; a cut reply waits before its agent starts. The wait ends at the
  latest `projectReadyWaitMs` after the work began, for whoever waits for it. When the owner stops the reply, or the
  session moves, the wait ends and not the work. A stop of the server ends both, without waiting for either: no reply runs
  yet, and the next start goes on from what the work left. Why: an agent that starts in a project without packages spends
  its first minutes and tokens on them, each time in another way; without a `turn.started` the page would have no reply
  that the owner could stop. Cost: the first message in a project reaches the agent up to five minutes later, and every
  message reaches it later by the look, a few files; an install that a stop of the server cuts begins again after the
  start. Source: environment.md §10.1, §10.2; handoff.md §11; modes.md §7, §8.1; power.md §10.3, §11.1;
  app/internal/runtime/engine/ready.go; app/internal/runtime/runner/project.go.
- **D-789 The router's queue is the one home of a message until its agent gets it.** The first `turn.started` of a long
  wait names the prompt as `waits` and has no `promptId`, so the router keeps it, an older one too; the same event with
  `promptId` takes it out. A move, a lost lease, a crash or a power cut in the wait leaves it there, and the next holder
  runs it once. When the owner stops the reply in the wait, its message leaves the queue and no agent hears of it, as
  with any message that he stops before an agent had it. A new session has no file before its first message, and nobody
  goes on with a session without one: when it leaves in the wait, or the owner stops it there, its agent gets the
  message and is stopped once the file has it (D-966); where nobody could do that, "Try again" starts another session
  with the same words. Why: the first design took the message out of the queue at once and kept a copy on the machine's
  disk. In a review a server that went away and came back then gave one message to two agents, and another was lost: two
  homes need an order that a crash can break anywhere. Cost: two events for a long wait; with an older router the next
  holder also asks the agent to go on with a reply that never began, after an expiry; a new session whose server went
  away in the wait needs a tap; and one whose agent ended in the wait, after the owner stopped its only message, can
  only be closed. Source: environment.md §10.1; handoff.md §11; modes.md §5.5, §7; files-api.md §10.7; stream.md §8.4,
  §8.5.
- **D-790 One job for each project, and at most two lines in the chat.** A second session waits for the same job. What
  the runner found of a project that became ready it keeps in its memory, and compares sizes and times of a few files. A
  wait under `projectReadyShowMs` shows nothing. The lines are the runner's `notice`, which every page shows already.
  What failed is tried again after a pause that doubles, never beside a reply. Files that another machine keeps, since
  the hub has no room, are said like a failure: the hub's status tells that it is full, not which files wait, so the
  line says that some can be missing. Each message asks for that status, since a hub gets full at any time. A folder of
  packages is replaced only when nobody works in the project: no other agent that had a message, and no program that has
  its working folder there. Why: two installs in one folder break each other, and so do an install and a dev server that
  reads it; a check of versions at each message would start several programs; a server without the internet would hold
  each message back; a new kind of event would show nothing on an older page. Cost: a change that keeps a file's size
  and time is seen only after a start of the runner; a project whose dev server never ends keeps its old packages until
  it does, which the agent is told, and so it is for `leaseIdleReleaseMs` after a reply in another session of the
  project; one more request to the hub for each message; a failure that is over can stand for up to a day, unless a file
  changes; on a full hub each session on a server says once that files can be missing, also where none is. Source:
  environment.md §3, §10.2, §10.3; stream.md §8.4; https://man7.org/linux/man-pages/man5/proc_pid_cwd.5.html.
- **D-791 The owner's yes to a folder is the yes to its packages and its `.lunafold/setup.sh`, asked once for a
  project.** A machine lists one item of group `setup` where the agent itself does not trust the folder. It names the
  managers and the script. Its digest names the space, the folder and the address of the repository's `origin`, not the
  packages, the script or the machine. The trust is asked again when files came in the wait, before anything of them
  runs. Weighed against it: a package can turn bad after the yes, by a new lock file from a pull or from an agent; the
  script can change; and the agent's own trust came along from another computer, where nobody was asked about installs.
  Why it stands: the agent's trust of a folder means that its files may run, there as here; an agent in that folder runs
  `npm install` itself, as the same user, with the same files in reach, so the item protects nothing that the session
  does not open anyway; a question at each new lock file would come several times a week, and nobody reads those; and
  packages that a lock file names are checked against its sums. The script runs without anybody starting it, so the
  router keeps it from app passwords, and from a web session without a fresh step-up, as it keeps
  `.claude/settings.json`. The same cannot be done for a lock file, which every install changes: who may write a
  project's files can have a package run on a server. No program of it gets a credential, and nothing of a folder runs
  while something in it is not trusted. A database can start there: it is the image's own program, on loopback, at the
  port that the project's files name. Cost: a bad package runs on a server without a second question, and can read what
  the agents' user can read there, the agent's login too. An older router shows the item as "1 more". Source:
  environment.md §10.4, §10.7; agents.md §3.9; state.md §10.4; https://code.claude.com/docs/en/security;
  https://docs.npmjs.com/cli/v11/commands/npm-ci.
- **D-792 The agent's `PATH` names places, and the tools come to them.** In front stand the project's `.venv/bin` and one
  link for each tool, in a folder that only root changes. Why: a new session's agent runs before its first message, since it
  gives the session its id, so before the tools are there, and without a message it cannot be started again. A link to
  the whole tool, not to its `bin`, because Python looks for its library from there; a `.venv` is not linked, because it is
  found by the path that it is called by. Tried with a Python of uv. Cost: names on the `PATH` that lead nowhere until the
  tool is there; two sessions of one project always have the same versions. Source: environment.md §10.5;
  https://docs.python.org/3/library/sys_path_init.html; app/internal/runtime/engine/create.go.
- **D-793 The agent is told by a file, and by one short text of the image that names it.** `/run/lunafold/project.md` says
  what is there, what is missing and what is left to do, without a value or a password. `/etc/claude-code/CLAUDE.md`, the
  place that Claude Code reads on Linux for every user, says that this is a server and what holds there. Why: a file is
  read when it is needed and is as new as the work; a note in the message would stand in the conversation and be wrong
  on the next machine; and nothing of it lands in a project. Cost: the agent has to open the file; other agents read
  nothing of it yet. Source: environment.md §10.6; https://code.claude.com/docs/en/memory (managed policy).
- **D-794 The databases start with a project's next message, not with the machine.** The runner ends them with itself, after
  its agents, and the wait of D-788 starts them again with their data. A stop of the server does not name them among the
  programs that it would end: they are Lunafold's own, known by the process ids that they wrote down together with their
  names. Why: a machine with ten projects would else run ten databases for the one that is used, and one with 1 GB of
  memory has no room for that; and a question about a database at every stop would be one that nobody reads. Cost: after a
  restart nothing answers at a project's address until somebody writes in one of its sessions; a database that an agent
  started itself is named. Source: environment.md §7, §10.2; power.md §11.5.
- **D-795 Commits on a machine carry the author of the computer that was used last.** The tool manifest gets `git`, and
  the runner writes it into a file that `/etc/gitconfig` includes. Why: without it git refuses or makes a name up from
  the user and the host, and such a commit lands on the owner's computer; system settings leave the last word to a
  repository's own. Cost: name and address stand in the owner's hub; a computer that sets them only for some folders
  (`includeIf`) sends the global ones; two computers with different names take turns. A computer that finds no npm, no
  Node or no name leaves what the hub has of them: an empty list would take every global package from the servers that
  are added later. So a name that the owner takes out of git stays on his servers until a computer has another one.
  Source: agents.md §5; state.md §13.7; https://git-scm.com/docs/git-config (`include.path`, order of files).
- **D-796 Nothing of this happens on the owner's own computers.** No look, no install, no database, and
  `.lunafold/setup.sh` never runs there. Why: that is where his keys are, and his own tools; and the file comes back from
  servers, where an agent can change it. Cost: a new laptop gets its packages by hand or by the agent. Source:
  environment.md §10, §10.7; state.md §10.4.
- **D-797 A small server does one thing after the other.** The steps of a project never overlap, a second project is made
  ready beside it only with `projectJobMemoryBytes` for each, and the kernel ends an install before an agent when memory
  runs out. Why: an install of a big web project alone can fill a server with 1 GB, and a runner that ends takes every
  session with it. Cost: on a small server a second project can wait its whole `projectReadyWaitMs` and then start
  without its packages. Source: environment.md §10.2; https://man7.org/linux/man-pages/man5/proc_pid_oom_score_adj.5.html.
- **D-798 Lunafold makes a project ready itself, from the project's own files.** Version files, lock files, Dockerfiles,
  Compose files and environment files say which tools, packages and databases it needs. No agent, no question, no admin
  rights, and no file of Lunafold's that lists it all again. What Lunafold does not do it says in one sentence that an
  agent can act on. `.lunafold/setup.sh` is the way out for a project that needs more. Why: this part is the same in
  nearly every project, an agent would need minutes and tokens for it each time, and a second list beside the lock file
  goes stale. Cost: a reader for each kind of file, small ones of our own for Compose files and TOML that say "not read"
  instead of guessing; Rust, Ruby, PHP, Java, MySQL and MongoDB are only named. Source: environment.md §2, §3;
  docs.npmjs.com "package.json"; go.dev/ref/mod; packaging.python.org "pyproject.toml"; docs.docker.com "Compose file
  reference".
- **D-799 Making a project ready changes nothing that syncs, runs no script of the project, and touches no folder of
  somebody else.** Lock files are followed, never written; one that does not fit is a failure in words. The managers start
  every install script through a small shell of Lunafold's: it runs those of the packages, leaves out the project's own by
  the folder that they start in, and tells no package where the project is, but for the one that makes its client from the
  project's schema. `uv sync` runs with `--locked`, and a package that lies in the project itself is left out when its
  build runs the project's code or writes where git would show it. A folder is Lunafold's only while it has the mark of
  Lunafold's record; every other one stays, whatever is in it. An old one lies aside until the new one is good, and one
  that an agent brought up to date is taken as it is. Why: what a server writes into a synced folder lands on the owner's
  computer; in the trials a plain install of every Node manager ran the project's own `postinstall` and `prepare`, and so
  did a rebuild, and such a script may migrate a database that an environment file names; names do not tell the
  project's packages from others, since a package deep in the tree can have the name of one in the workspace; msw wrote its
  worker into the project that `INIT_CWD` names, and Prisma made no client without it; `uv sync --frozen` took a lock file
  that did not fit without a word; and a renewal that fails halfway would take the packages of a project that ran. Cost: a
  project that needs its own `postinstall` (a patch) waits for the agent, who gets the command; yarn's Plug'n'Play and a
  poetry project without a lock file are left to the agent; a renewal needs the room of two folders. Source:
  environment.md §5, §6; docs.npmjs.com "scripts", "config" (`script-shell`), `npm ci`, `npm rebuild`; pnpm.io/cli/install
  and /settings; yarnpkg.com/cli/install and /configuration/yarnrc; docs.astral.sh/uv/reference/cli; prisma.io/docs
  "Generating Prisma Client"; mswjs.io/docs/cli/init; setuptools "Development Mode".
- **D-800 A project's database runs as an ordinary program at the address that the project already has.** Port, user,
  password and database are those of its environment file, else of its Compose file, else of its example file; no value
  changes. A database of the Compose file that no file gives an address gets the usual port, and that is said. One server
  for each port, as the agents' user, on loopback only, where Postgres trusts every connection. An address on another
  machine is left alone, and Lunafold connects to loopback only. A role and a database are made when they are missing,
  never changed or dropped, and no migration runs. Why: the container has no Docker, and giving it the host's would make
  the agent root on the host; every program there is of one user, so a password would keep nobody out; code, tests and
  scripts that name the address work as they are. Cost: the version is the image's, not the Compose file's, which is said;
  two projects that name the same database at the same port share it, which is said too; a database starts empty; a
  power cut can cost Redis its last half minute; a service without a package in the image is only named. Source:
  environment.md §2.3, §7; machine.md §6; postgresql.org "Trust Authentication", "initdb", "pg_ctl";
  hub.docker.com/_/postgres; redis.io "Security" and "Redis persistence".
- **D-801 The version that is there and fits wins, and the newest one that fits is fetched only without it.** The
  image's own Node, then a tool on the volume, then the newest release, for Node one with long term support first. A
  manager has the exact version that the project names, else a pinned one: the last that writes a lock file as the
  project's, and one that works in a project with an older Python. Python always comes through uv: the one of the
  project's `.venv`, then of its Dockerfile, then one fixed version for all, and an older one when the packages were
  never built for that. Tools are fetched from their makers, checked against the maker's own sums, unpacked and used as
  the agents' user, once for all projects of a machine. Why: a release that comes out overnight must not change a
  project that runs, and a range says that both fit; a list of packages without a Python was mostly written for an older
  one, and its Dockerfile says which; a newer yarn renews an older lock file and writes into `.yarnrc.yml`, the newest
  pipenv refuses a project below Python 3.11, and poetry reads its own `packaging` with the project's Python; Debian's
  Python lacks the headers that packages build with, and a `.venv` on it would break with a new image. Cost: two
  machines can run different versions inside one range, unless the project pins one; packages that do not build cost a
  try with each older Python, down to 3.10; the sums come from the same host as the files, so they find a broken
  download, not a maker who was broken into; about 30 MB for a Python that the image nearly has. Source: environment.md
  §4; nodejs.org/dist (`index.json`, `SHASUMS256.txt`); go.dev/dl/?mode=json; go.dev/doc/toolchain;
  docs.astral.sh/uv/concepts/python-versions; docs.npmjs.com "semver"; docs.docker.com "Dockerfile reference" (`FROM`);
  devguide.python.org/versions.

## 81. First copies: what goes up, and without which values (2026-12-23, 2026-12-24)

Inputs for D-802 to D-811: Cloudflare's page on R2 pricing, read on 2026-12-24 (developers.cloudflare.com/r2/pricing):
10 GB-month of standard storage a month are free, a further one costs $0.0185, and usage is rounded up to the next one.
Counts of rows and requests are those of workerd with the router's own storage.

- **D-802 A new deployment gets a bucket only where R2 is on already.** In every other case, also when Cloudflare does not
  say or the sign-in may not ask (403), its files are in the router's own storage (D-500), on both plans. Setup asks
  nothing, opens no page and names no card for it. **Supersedes** the form in a first setup. Why: every new account has R2
  off, and its form wants a payment method, from people who may never need more than 3.5 GB. An account with R2 on has
  said yes to it before. Cost: whoever needs more adds a bucket later (D-804); a person whose R2 did not answer in that
  minute starts without one; where another app uses R2 already, both share its free 10 GB. Source: config.md §4;
  developers.cloudflare.com/r2/get-started.
- **D-803 A deployment keeps the storage that it has, and setup reads it before it writes anything.** First from
  Cloudflare's own list of the Worker's bindings and from the router's record (`storage` in `GET /v1/status`), and only
  then from what this computer wrote down. `kind` there is now where the files are, not what the deploy names. `do` over
  files that are in a bucket is refused, and so is a deploy when nobody can tell. A record of a bucket that was added
  wins over a `do` that only one of the two says while the other is silent, and then setup deploys although nothing else
  changed. A run with nothing to upload asks Cloudflare nothing (D-645), so the router says itself when the deploy that
  runs does not name the storage of its files (`wrongDeploy` in `storage`), and that run deploys. `--recover` does not
  ask the router: its code can be somebody else's. Why: with another storage the router does not find its files (D-505).
  A default would pick a wrong one after a lost record, a take-over or `--recover`. The bindings alone are wrong after a
  rollback in Cloudflare's dashboard, and the router's word alone is, until it has begun to move. Cost: setup stops when
  Cloudflare and the router are both silent and no record names a bucket; a hub without a bucket whose name was chosen
  with `--worker-name` has to answer this computer before an ordinary run goes on; after a rollback, `--recover` on a
  computer without a record cannot know of the bucket, and only the next run says which version to put back. Source:
  config.md §4, §7; state.md §2.4; `setup/src/lib/storage-choice.ts`.
- **D-804 "Add storage" is the same command with `--storage r2`, and it can be run again after any cut.** It opens R2's
  form when R2 is off, makes the bucket, and deploys with both; the router moves the files by itself (D-506). The record
  of the computer says `do` until that deploy worked, and holds the bucket's name from before the bucket is made. A form
  that is closed changes nothing. A computer that only joined the router has nothing of the account, so there the
  command stops and says where to run it. Why: a page on a phone cannot sign in to Cloudflare for a computer, and setup
  already does each of these steps. Cost: a line to copy to a computer; a bucket without a file can be left when
  somebody stops there for good. Source: config.md §4.
- **D-805 A device says what can wait, and the last part of the room and of the day is kept for the rest.** With the
  header `Lunafold-Upload: wait`: first copies. Nothing else can: changes to a project that the router has,
  conversations, the flush of a move, and settings that take a permission back. Neither can an upload without the
  header, as older devices send it: the router is updated first and each computer later, and else their edits and the
  last files of a move would stay behind, without a word, at a limit that they do not know. In the room
  `doRoomReserveBytes` (500 MB) is kept. On the own storage first copies stop when 40 % of the free day is left
  (`doWaitReservePercent`), and what cannot wait when 5 % is (`doNowReservePercent`); the page and file apps stay at 10 %.
  Beside a bucket the second copy in the own storage ends at 40 % and at 10 % too, and only what that storage took
  counts: else the day on which a bucket is added would use itself up. Extends D-504. Why these numbers: an edit that is
  sent alone takes 7 rows and 6 requests, and a new version of a conversation 7 to 10 rows and 6 to 9 requests. An
  ordinary day of hard work takes 22,000 to 38,000 of the 100,000 rows. Since D-1126 a first copy that takes its whole
  share leaves 31,500 for it, so the hardest of those days ends early then. With 10 % the same day would end after two to
  four hours. A first copy of 3 GB in 47,000 files took 53,000 rows, so it still goes in one day, and with a larger
  reserve it would not. The last 5,000 rows are one to five hours of
  sessions that run. Cost: a first copy of 100,000 small files takes two days; the hardest days alone (5,000 edits, each
  sent alone, 100 MB of conversations and ten moves are 60,000 to 90,000 rows) do not fit beside a first copy, and then
  edits wait on their computer until 00:00 UTC; a session that moves out of a project of many small files that the router
  lacks can take the last part of the day with it; a device from before this can take both parts with a first copy, until
  it is updated. A router from before this ignores the header. Source: state.md §2.4, §2.5; files-api.md §3.3, §5.
- **D-806 First copies go project by project, the one used last first, and a refusal holds only them.** A project goes
  whole or waits whole: the device compares it to the room before its first byte, and sends all contents before the
  first commit. A full router or a used-up day no longer ends the round of a device: live edits, pulls and conversations
  go on. The router is asked again after ten minutes, with one content, or at the end of the day. A flush sends the
  project of its session when that session goes to another device, also when the project waits, and none of the others.
  A new project on a server goes the same way, but as one that cannot wait, and with every flush: no other machine has
  it. A delete stays behind an edit that was refused. On a computer the release of a session that rests counts as
  complete without the projects that wait, and names of their files only those that its reply touched. A small file of a
  first copy goes as it is right before its request (D-608), and a larger one that changed comes right after the
  project. Why: one `507` held every later change of the space until the next edit, and one `503` with the rest of the
  day as its wait held live edits for as long. Half a project on another computer is worse than none: a repository
  without its objects does not open. A flush that sent everything could fill the part of the room that is kept for
  conversations. On a bucket each content that is asked for is a request with a price: three computers that asked for
  900 every ten minutes made 13 million a month, and 10 million are free. A file that moved, with its delete first, is
  gone on every other machine until there is room. Cost: a project larger than the room never goes until there is more,
  so a new one can wait on a full router beside old ones that are there, and what an agent made on a server is then only
  on that server; a project appears on the other machines only once all of it is up; a project counts as there only once
  this device saw nothing of it waiting, so a second computer with the same folder can wait with files that the first
  one is about to send. Source: state.md §2.5; developers.cloudflare.com/r2/pricing (Class B operations).
- **D-807 A budget is a limit for everybody, and without a choice of the owner it is 9 GB.** `storageBudgetBytes` holds
  for computers too, on a bucket as well, and its default goes from 100 GiB to 9 GB. What cannot wait goes on for 500 MB
  more, so a deployment on R2 stays under the 10 GB that are free. A stored 107374182400 counts as not chosen: each
  PATCH of any setting stored it. More comes only from the owner's own PATCH, with his passkey. **Supersedes** "laptops
  are never refused" (D-84, D-503) and the size rule of setup (D-639): it links the folder that it finds at any size. A
  deployment that holds more on the day it is updated loses nothing: earlier versions give way, first copies wait, and
  what cannot wait goes on for 500 MB above what is there. Why: a computer could store without an end, and the first
  word about it was a bill. For the full one, a stop of live edits would be worse than the cents that it costs already.
  Cost: whoever chose exactly 100 GiB before has to choose again. One that held 9.5 GB or more on that day can go past
  10 GB, by 500 MB at most: a cent or two a month. The number is the router's own estimate, which the end of each GC run
  corrects upwards (files-api.md §3.3); Cloudflare counts the average of each day's peak, and another app in the account
  uses the same free 10 GB. Source: files-api.md §3.3; config.md §6; developers.cloudflare.com/r2/pricing.
- **D-808 Earlier versions of files give way before anything waits.** From 85 % of the budget on, those replaced longest
  ago go first, a day at once, down to 75 %, and never those of the last day. The current version of a file or a
  conversation, the last version of one that was deleted in the last 30 days, and what a held commit names always stay.
  It is one time in the router (`historyFrom`) and changes no log record, so it takes no rows, and a device that was
  away for a week still reads its changes. Nobody is asked: D-334 stays for a person who shortens the history himself. Why: old versions
  are what a person misses least, and the room is 3.5 GB. Cost: in a full deployment a version from last week can be gone,
  and nobody was asked; the page shows from when on versions are there. A deployment on R2 that holds more than 7.65 GB on
  the day of the update lets them go in its first hours, down to 6.75 GB. Source: state.md §7.2, §7.4.
- **D-809 "Keep it on my machines" is one setting, and it stops the agents from deleting there.** `olderWork: "machines"`
  ends the question on the page, until the router takes nothing more at all (`storage.full`): then today's work stays
  behind too, and the page says so and offers what helps. With that setting each computer sets `cleanupPeriodDays` to
  3650 for Claude Code, once, never lower than it was and never against managed settings, and takes it back at an
  uninstall. It needs no step-up: it costs nothing and deletes nothing. The router drops it when the deployment gets a bucket. Why: Claude Code deletes
  conversations after 30 days, and one that the router had no room for would then be nowhere. Cost: conversations take
  disk space for ten years; with one computer there is one copy, and the page says so; a new project that has no room
  stays there as well, not only older work. Source: agents.md §4.7; config.md §6; files-api.md §14.1;
  code.claude.com/docs/en/settings-reference (`cleanupPeriodDays`).
- **D-810 A device tells what waits, and the router shows the largest, never a sum.** `waiting` in `device.status` has the
  bytes and files of the first copies that wait, and why; `storage.waiting` is the one of the computer with the most. Why:
  two computers with the same folder wait with the same files, and a sum would ask for storage that nobody needs. Cost:
  two computers with different folders need more than the page says. Source: stream.md §7.6; files-api.md §14.1.
- **D-811 A session never moves without a part that only one device has, and a full router is no error of a session.**
  `insufficient_storage` is about the router when its `limitName` is `storageBudgetBytes` or `doStorage`, and about a
  device's own disk with every other one, or none. A device that could not send a part of a session says so when it
  registers it (`behind`), and the router asks that device before another one gets the session. The wait for a
  conversation ends after a minute (D-605), but a project can take hours: a device that sends one says `behind` in
  between, and the router waits as long as that device is there. When it answers that it has no conversation of the
  session, its part is gone, and what is stored decides. While that device is away, the session waits and says where the
  rest is (`state_unavailable`). A pick whose upload would be refused is refused itself, with `507` or `503`, before
  anything changes. A refusal in the middle leaves the session where it was, without an error. Why: both kinds of full
  disk used one code, so a session said that the space is larger than the server's disk while only the router was full.
  A session that let go at rest on a full router said nothing of what it still had, and the next machine went on from an
  older answer. A move that failed on its way stood in `error`, on no machine, until somebody picked the old one again.
  Cost: such a session cannot move while its device is off. A device from before this does not say it, and then the
  session moves with what the router has, as before. Source: files-api.md §3.2; stream.md §7.5; modes.md §3.2, §4, §4.1;
  handoff.md §2.1.
- **D-812 An old conversation goes up without what looks like a key.** `ReplaceKeys` (one line of a transcript) and
  `ReplaceKeysText` (a tool result), both in `app/internal/agentstate/oldkeys.go`, take the text as the tokenizer
  returns it (state.md §15.3). They put a `@@LF_SECRET:<8 hex>@@` (§15.1) in the place of a value that has the form of
  a maker's key, the forms of §14.3 and more, anywhere in a text; that stands beside a secret name (`NAME=value`,
  `NAME: value`, `--name value`, a row of a table, the next line, another field of the same object, an `Authorization`
  or `Cookie` line, a password in a URL); that one command hands to another (`echo value | command NAME`,
  `echo password | sudo -S`); that is the secret key beside an AWS key id; or that is a private key block, also without
  its first or its last line. A list of texts, such as the lines of a patch, is read as one text. A value of 16
  characters or more that went once goes from the whole line or result, except a field whose name ends in `id`. Values
  under 8 characters stay, and so does what reads as words, a path, a number or a variable: `hf_hub_download`,
  `npm_config_registry`, the CSS class `sk-chase` and `Author: Jane Doe` match §14.3 and are no keys. What a maker
  signed or encrypted (`signature`, `encrypted_content`, the `data` of a `redacted_thinking` block) never changes, and
  pictures are not searched. A line without such a value stays byte for byte, and a second run changes nothing.
  Nothing calls the two functions yet: no conversation goes up that did not go up before. Why: an old conversation can
  have printed any key, and a device knows only its own secrets; the forms of §14.3 were made for the values of a
  settings file, and in running text they take out too much and leave real keys in. Cost: this is a search and no
  proof. Still going up: a key in a form that nobody knows without a name beside it; 40 hex digits without a name,
  because a git hash looks the same; a password of plain words outside a `NAME=value` line; a value that stands before
  its name in any other way; a value whose name is in most other languages; and the lines of a file without names, such
  as `.pgpass`. A value that was replaced by mistake reads as a placeholder on every other machine. Equal values have
  equal placeholders, so whoever reads the bucket can test a guess (§15.1 has that already). And a thinking block is
  signed for the text before it, so the newest models refuse a conversation that goes on with a changed text and the
  thinking after it: whoever sends such a copy has to leave out the `thinking` and `redacted_thinking` blocks after the
  first replaced value. Source: state.md §14.3, §15.1 to §15.3; GitHub "Supported secret scanning patterns";
  `config/gitleaks.toml` of gitleaks; AWS IAM "IAM identifiers"; Cloudflare API "Token formats"; Claude API "Prefix
  checks on thinking blocks" and "Change tools or instructions without failing the prefix check".

## 82. Tools for several sessions on one project (2026-12-24)

Tools in Go, not switched on: nothing calls them yet. `app/internal/gitwork` saves the work of a git
folder and says what a commit changes, `app/internal/agentstate/keyshape.go` finds keys in text, and
`app/internal/cowcopy` gives a second folder of a project its packages. Inputs: the code as it is; git's own pages; and
trials with git 2.38.0, 2.54.0 and 2.56.1, npm 10.9.4 and CocoaPods.

- **D-826 Work that is not committed is saved as a commit beside the branch, and nothing in the folder changes.** Save
  takes a copy of the folder's index, with the time of the original, puts the files into it as they are on the disk, and
  makes one commit that stands on the commit that the folder was at. One ref of its own names it. The folder's files,
  index, `HEAD`, branch and logs stay byte for byte, no hook runs, nothing is fetched, and no replacement of an object is
  followed. When nothing changed since the last save, nothing is written. What git put aside for a merge or a rebase
  (`autostash`) is the commit's second parent. The caller says what may not be in it: what the file sync keeps on a
  device (state.md §10.1 to §10.3), and what is too large. That holds for a new file, also a staged one, and for an edit
  of a file that the project has: an edited `.env` stays as the last commit has it. What is not saved, or not as it is
  here, is named and never dropped without a word: those files; one that the owner hid from git; one that git ignores and
  the file sync has all the same; one that git cannot read, whose filter fails, or whose name git does not take; one that
  a filter or an encoding of the project changes; a pipe; a folder that nobody can open; and a repository or another
  worktree inside the folder with work that is not committed there. Put writes such a commit into another folder that is
  at its first parent and has no work of its own: the files change, and git shows them as not committed. It changes that
  folder's own index only for files that git would not show or would fail on: a new file that git ignores there, a file
  hidden by skip-worktree or assume-unchanged, and a link where a repository was. A change of a protected file (state.md
  §10.4) needs a yes before the first write, and two files whose names the disk takes for one are refused. A call that
  was cut runs again, also with a newer save or with none, and until it has ended the folder is nobody's. The commit that
  a folder is at is the last one in the folder's own log of `HEAD`, read from the file, not the one its branch names.
  Whether a disk ignores case and keeps modes and links is asked from the disk, since the settings in `.git` can come
  from another machine. Why: the sync carries `.git` already, so a saved commit reaches every machine and outlives a
  computer that dies; a commit on the branch would change the history that the owner sees. The hub has it then, and
  somebody can merge it, so it holds no key that he typed into a tracked `.env` and no file that he told git to ignore.
  An index that is copied with a new time makes git take an edit of the same size for none (20 of 20 tries, 0 of 20 with
  its time). Another machine's sync can move a branch, or delete it, under a folder that slept: measured against the new
  tip, the folder would seem to take that machine's commits back, and `git log -g` fails when the branch is gone, while
  the log still has the right line. `git add` with a list ends without adding anything when one file has just gone, so
  the files go in through `git update-index`. A `git gc --prune=now` in between can take an object away, a power cut can
  leave an empty one or half an index, and git goes on without a word, so the index is checked first and the whole
  commit is read before the ref names it, and made once more when that fails. Cost: git objects for each save that has
  something new (18 for 5 changed files among 20,000), which every device gets and which stay until git's own clean-up;
  about 20 calls of git, half a second; what was staged comes back as changed; a merge or rebase half way comes back as
  its files only; an empty folder is not saved. As with every commit, line ends come back as the project's settings write
  them, and where they say that modes do not count, a new mode of an old file is not seen; a file of Git LFS whose content
  has not come yet is its pointer. Without a log of `HEAD` the branch's commit counts, and the caller gets to know it.
  `git push --mirror` sends the saves too. **Deviation:** none. Source: git-scm.com/docs/git-update-index, /git-read-tree,
  /git-commit-tree, /git-update-ref, /git-rebase (`--autostash`), /gitattributes; git's
  Documentation/technical/racy-git.txt; state.md §10.1 to §10.4, §12.
- **D-827 What a commit changes is one small JSON, and no key is in it.** Each file with its kind, its counts, its mode
  when that is another one, and git's own text of the change as far as it fits: the small files first, a large one with
  its first whole hunks. What is left out is said for that file. At most `copyChangesFilesMax` files,
  `copyChangesFileMaxBytes` for one and `copyChangesMaxBytes` in all. Git is told which files to compare, with at most
  `copyChangesNamesMaxBytes` of names in one command, so it never reads a large photo beside a changed line. No program
  of the repository and no setting of the owner changes the text. In every line of it, also the unchanged ones around a
  change, `...` stands for a key (D-828); what git writes behind the second `@@` of a hunk is left out, since that is a
  line of the file too. A file that the never-synced list names, or that the caller calls a copy of one (D-592), comes
  without its text. Why: a phone must open this at once while the computer sleeps, so it is stored at the hub, and a key
  that a session wrote into a file must not be copied to a second place. Cost: a text file above `copyChangesMaxBytes`
  has no counts; when a file above it was added and another one deleted, a file that was renamed and changed shows as
  deleted and added; a key of a shape that nobody knows stays as it is; a changed key shows that it changed, not to
  what. **Deviation:** none. Source: git-scm.com/docs/git-diff-tree, /git-config (`core.bigFileThreshold`),
  /gitattributes; state.md §10.3, §14.3.
- **D-828 A key in a text that a person looks at is found as in an old conversation.** The filter of D-812 goes over the
  text until it finds nothing more, and a password in an address always counts, however short it is. Each key shows as
  `...` alone, and the text keeps its lines: a private key has `...` on every line that it is on. A line holds something
  shaped like a key when that filter finds one. Why: two lists of shapes drift apart, and a short one with the
  beginnings of state.md §14.3 left 25 of 46 usual kinds in the text, this filter 9. It also knows that
  `hf_hub_download` and `sk-chase-dot` are no keys, and a warning that is wrong most of the time is not read. The first
  letters of a key help nobody. Cost: what D-812 names as still going up stays here too, such as a password of plain
  words in a sentence. **Deviation:** none. Source: D-812; state.md §14.3; app/internal/agentstate/oldkeys.go.
- **D-829 A second folder of a project gets its packages only where the disk can share them.** `node_modules`, `vendor`
  and `Pods`, where git ignores them and tracks nothing in them, are cloned file by file: on APFS with `clonefile`, on
  btrfs and XFS with `FICLONE`. Any other disk gets nothing, and that is said: a full copy is no small thing. A folder is
  left out as well when a lock file beside it or above it differs in the two places, or none is there; when a link in it
  or such a lock file leads by a full path into the project, to a folder around it or to nothing; when a link in it leads
  to another place from the copy; when git does not ignore its place in the copy; when it changed meanwhile; or after
  `copyCloneMaxMs`. It counts as changed while an install has not ended: the file that its manager writes last is not
  there, or a package is younger than that file, which is npm's own rule too. At the end every folder, and the size and
  the time of every file, has to be as it was cloned. The clone is made under another name that git ignores, and gets its
  place in one step. The project is only read. Why: a new worktree has no packages, so an agent installs for minutes, and
  hundreds of megabytes are there twice; Apple advises against cloning a whole folder with one call; `.venv`, `target`
  and build folders hold the project's full path, so an install in a clone would write into the project. A package's own
  script can fetch a program for minutes while nothing changes: npm calls a clone from that time complete, and keeps the
  half program for good. Cost: on ext4, which most servers have, packages are installed again, and so they are where a
  tool adds files to a package after the install; bun, bundler and cargo write no such last file, and yarn from version
  2 on writes it before the packages' own scripts run, so there only a change during the clone is seen; hard links
  become files; a clone costs the disk its list of files, about 0.3 KB for each on APFS, 0.5 KB on XFS and 1 KB on btrfs.
  **Deviation:** none. Source: `man 2 clonefile` (macOS); man7.org "ioctl_ficlone(2)"; docs.python.org/3/library/venv
  (not movable or copyable); https://github.com/npm/cli (`workspaces/arborist/lib/shrinkwrap.js`, `assertNoNewer`);
  https://github.com/yarnpkg/berry (`packages/yarnpkg-core/sources/Project.ts`, `linkEverything`); environment.md §6.

## 83. A job seen from outside its machine (2026-12-24, 2026-12-26)

D-850 to D-853 describe parts that were built before anything called them; D-830 to D-839 connect them, for a server and
for a computer, and change jobs.md §1, §2, §4, §6, §8, §10 and §12, files-api.md §12 and machine.md §1.5 with them. How a
job starts is another section's. D-850 takes the place kept for D-447. Inputs: the parts of section 48; the outputs of
ten test runners in `app/internal/jobs/store/testdata/runners/`.

- **D-850 A server's container stays while a job runs.** `lunafold runner` becomes two processes. The outer one starts
  the inner one, which does all that the runner does today; it holds no connection and runs no agent. When the inner one
  ends, the outer one first ends what that left of its agents: its own children that are no keepers, until a look finds
  none, all within one time limit. If no job runs, it ends with the same status and Docker starts a clean container, as
  today. If one runs, or nobody can tell, it starts the inner one again, after longer and longer waits. If the router
  refused the server for good, it starts nothing more and asks the jobs to stop, again and again until that worked. At a
  stop signal it asks every job to stop while the inner one gives its sessions back, and once more when that has ended,
  for a command that began in between; both share the one time limit of a stop. Why: a container ends with its first
  program, and every job in it, so one crash or one refusal by a proxy would end a night's training. Cost: one more
  process per server, which sleeps; and what a job left behind in a session of its own ends with the inner one, because
  nobody knows it from an agent's. Source: jobs.md §4, §8; machine.md §1.5; Docker "Start containers automatically";
  prctl(2) `PR_SET_CHILD_SUBREAPER`; wait(2).
- **D-851 How far a job is comes from the program's own lines, as two numbers.** `done` and `total` are whole numbers,
  both there or neither, and no word of the output goes with them. A total counts only when the program says it before
  the work. Of test runners these are pytest's `collected 10 items`, Playwright's `Running 10 tests`, cargo's
  `running 10 tests` (for each test program anew) and a TAP plan in front; then their results are counted, and `tests`
  says that the numbers are tests. go test, jest, vitest and TAP without such a plan say how many tests there are only
  at their end: they have no count, whatever their tests print, and the page shows the time alone. Any other program
  counts when it prints `12/300`, `12 of 300` or a percentage, and does so again in the same form with more done. Of
  several forms the oldest one that keeps coming counts, so the bar inside an epoch is not the end of a training. One
  that goes back is a loop inside the work and counts no more. When the oldest one stays away before it is full, nothing
  counts for a long time, because what comes now can be a part of it. Where a program names its epochs, folds or frames,
  only these count, and a bare `Epoch 3/300` says that 2 are done. Tries, patience, a best value, sizes and other
  measures are no count. Why: a wrong bar is worse than none, and an estimate from an earlier run would be one. Cost:
  many test runs show no bar; the first line of a training shows none yet; mocha, ava and unittest have no first line
  that tells them from other programs, so a count that a test of theirs prints again and again would be shown. Source:
  jobs.md §6.3, §6.4; the recorded outputs; Test Anything Protocol 14 "Plan".
- **D-852 The router knows a job's short name and asks for the rest.** Extends D-445, and changes jobs.md §10, which
  says that no word of the command leaves the machine. The name is the command's words before its first option, quote,
  variable, address or operator, without assignments, made by the device from the masked command: `npm test`,
  `python train.py`. It is a new optional field of JobRef, as are `done`, `total`, `tests`, `quietSince` and
  `stoppedBy`. A job counts when its device holds the session or ever held it, because a session can move on before the
  first list with the job comes. The end of a job is news when nobody asked for it: the owner and the agent do, a
  machine that stops cuts it off (jobs.md §9.1). A job that ran on a device which sends no list any more stays as it was
  last heard of, and says so. An output is read from the machine when somebody looks, passed on masked, and neither
  stored nor logged. One thing is kept: when a job ended and nobody read its end, the device sends the masked last 64
  KB, and the router keeps them for 7 days, or until the end is read or the session is deleted; for each device it keeps
  as many as a list has jobs. Why: a list of jobs without names helps nobody, the end of a job must be there when its
  machine is off, and an output that grows would use up the day's free requests. Cost: the router's storage holds the
  first words of a command and, for some days, the end of an output, where a secret that no mask knows can stand.
  Source: jobs.md §6, §10, §11; state.md §14.3; Cloudflare Durable Objects "Limits" and "Pricing".
- **D-853 A question to a device is sent once.** Reading an output and stopping a job go to the device's open
  connection, outside the outbox, which keeps the router's other messages until their ack (modes.md §7). Without a
  connection the caller hears `unavailable` at once, and without an answer after 10 seconds; a read that waits for news
  has its wait on top. Nothing is sent again, and an answer that comes later is dropped. A connection can hold a
  question back while the network pauses, so a device leaves out one that is older than those 10 seconds: by the `ts` of
  the frame, and measured against the quickest frame of the same connection, because two clocks can differ. A device has
  only a few open questions at a time; a Stop goes out beside them and is never refused for their number. Why: a Stop
  for a laptop that just fell asleep must not end a job the next morning. Cost: the owner taps again; a Stop whose
  answer got lost can have worked, and the next list shows it. Source: stream.md §2, §4; modes.md §7.
- **D-830 A computer keeps jobs as a server does.** One package, `runtime/jobhost`, knows the folder, the store and the
  list of the jobs, and the daemon and the runner both use it. On a computer the store is read in the daemon itself,
  since the folder is the owner's and so is the daemon; on a server a helper reads it as the agents' user (jobs.md §6).
  No stop, restart or update of the daemon ends a job: its keeper is nobody's child. Whether a device keeps jobs is
  said by the capability `jobs` alone, never by its system, so a computer with Windows is asked for nothing today and
  needs no change of the router or the page on the day it keeps some. Why: "train it on my desktop" has to survive the
  desktop's own Lunafold, which is updated and restarted more often than a server's. Cost: a shutdown, and on Linux a log
  out without lingering, still ends a job; nobody can hold that off without a service of the system. Source: jobs.md §2,
  §4, §8; config.md §7; systemd "KillMode=process"; launchd.plist(5) "AbandonProcessGroup"; loginctl(1) "enable-linger".
- **D-831 A job needs no session.** `sessionId` in JobRef becomes optional, and such a job counts from a server and from a
  computer. README.md §2 forbids to change a required field, because an older reader could rely on it. There is none: no
  device ever sent a JobRef, no router passed one on, and section 83 said so until now. Every other field that comes
  with it is new and optional. Why: a computer of the owner's asks for a job without any session of Lunafold's, and an
  invented session id would show up wherever sessions are counted. Cost: a reader has to look before it uses the field.
  Source: README.md §2; stream.md §7.6 before this change ("which no device and no router sends yet").
- **D-832 The list says a job from the yes on, and for a week.** A job without a session is in its device's list from the
  moment in which its start was accepted, so a start that waits for files, packages, data or the owner's yes is seen,
  and it stays for `jobKeepDays` after its end: "how did it go?" on Monday has an answer for Friday's job, and the
  device keeps the output for as long. The status for the pages has only what waits, runs or ended within a day,
  counted from when the router heard of the end, because a computer can fall asleep between a failure and the word of
  it. An empty list and no list are two things: no job, and not known. A count makes a new list only when its whole
  percent moved. Why: a job of nine hours that counts each second would send a message every 5 seconds and use up a good
  part of a free day's writes; now it is about 100. Cost: a count on the page can be up to one percent old. Source:
  jobs.md §10; config.md §9 `deviceStatusMinIntervalMs`; Cloudflare Durable Objects "Pricing" (rows written on the Free
  plan).
- **D-833 Nothing rings at the end of a job.** The router works out which ends are news (D-852) and leaves them there; the
  push kind `job_ended` stays reserved. A job that failed, did not start or waits for a yes is seen on the page for a day
  and in the answer of the tool for a week. Why: Lunafold's first job is to work in the background and not to call. Cost:
  a job that fails after an hour is seen when somebody looks. Source: push.md §1; jobs.md §10.
- **D-834 A server's stop, counted.** Docker gives a container 30 s (`machineStopTimeoutS`). Whoever stops a job waits for
  the time that the job has and `jobStopGraceMs` (10 s) more, for a keeper that is slow or was suspended. With the 20 s
  that `machineJobsStopS` had, that is 30 s: a job that ignores its signal would take the runner's last words and the
  leases with it. So a job has 15 s, whoever asks gives up after 25 s, and all calls together, the one after the runner's
  end included, are over after `jobsStopMaxMs` (28 s). The sessions are given back beside it, within the 25 s that they
  have always had, not after it. Why: every part of a stop has to be over before Docker's end, which leaves jobs `lost`
  and leases to run out. Cost: a job that needs more than 15 s to save does not get it. Source: jobs.md §8; machine.md
  §1.5; Docker "docker container stop" (`--timeout`).
- **D-835 What a device answers for a start, a slow end and an id that nobody knows.** Extends D-853. A start that waits has
  no output, so a read gives the start's own words with 0 bytes, and a Stop ends the start: the page and the tools need
  no second pair of questions. A Stop is answered when the job has ended, not when it was asked to: its question may take
  the job's `jobStopGraceMs` longer than others, and an answer without an end says that the job still runs. When a
  computer asks for an id that is in no list, the router asks the device all the same, since a start may have been
  accepted a moment ago or its answer lost; only the device can say `not_found`. A page has no such id and gets the 404 at
  once. Why: "stopped" that is not true, and "not there" for a job that begins just then, would both lead to a second
  start. Cost: one question to a device for an id with a typing error. Source: jobs.md §12.
- **D-836 A job without a session is the owner's.** His computers and his page list, read and stop it on every device; an
  admin token lists and stops, and reads no output; a machine does nothing of the three. A Stop needs no step-up. Where
  the owner stops a server and agreed to end what runs, its jobs end before the last saving, as his own Stop, so what a
  job writes at its end is saved with the rest. Why: agents on a server run commands that nobody watches, and must not
  read or end what runs on his computers; and a Stop has to be the easiest thing on the page. Cost: a job that an agent
  on a server would like to follow is out of its reach; whoever holds a page's session can end a job; and a program that
  was started at the top of a repository can show its owner a value of an environment file further down, since a mask
  looks only between the job's folder and that of its space. Source: auth.md §12; power.md §11.5; modes.md §5; jobs.md
  §6.
- **D-837 A computer that sleeps is said to sleep until it is back.** `presence` says `sleeping` only while the
  connection of the computer lives, which is about half a minute, and then `offline`, as of one that broke. So
  `Device.asleep` keeps the computer's last word: it is there after `presence.sleeping` with the reason `system_sleep`,
  also once the connection has ended, until the next `hello` or `presence.awake`. After a shutdown, or a stop of
  Lunafold there, it is absent. Why: a job on a computer that sleeps stands still and goes on when that wakes, and in
  the morning its owner has to read that, and not that the computer cannot be reached. After a shutdown the same words
  would be wrong, because the job is over. Cost: a computer whose battery ran out in its sleep is said to sleep until it
  starts again. Source: stream.md §3, §5; files-api.md §12; jobs.md §8.
- **D-838 A keeper takes what it needs before the command does.** Before its "ready" it takes one block of the disk for
  the end of the job, and writes the end into that: a disk that the command has filled does not keep it out. When the
  machine goes down it tries this once and leaves, because the machine waits for it. The limit on processes for a
  command on a machine is counted from now: what the user of the agents has when the command starts, and so many more;
  and a command that does not start with it is tried once more without it. Why: a job whose end was not written counts
  as `lost`, although it was known how it ended, and a server's stop waited its whole time for it. And Linux counts the
  processes of a user on the whole host: where other containers had programs under the same user number, a fixed limit
  was used up, and no command could start any more. Cost: 4 KB for each job that runs; and a full disk that puts each
  change into a new block, such as a Mac's, can still refuse the end. Source: jobs.md §2.1, §4; getrlimit(2)
  `RLIMIT_NPROC`.
- **D-839 A job that is over costs nothing more.** What was counted in its output stands in `counts.json`, so a new
  helper, a new daemon and a new runner read no old output again to say how many lines and failures it had. And the
  router has a job in its answers for `jobKeepDays` at the longest: one that ended from when it heard of the end, and
  one whose device went away while it ran from when that was last heard of. What the device sent stays, so its next list
  brings the job back. Why: beside 573 MB of old outputs a server that started again said only after 18 seconds what
  runs on it (measured); and a job of a computer that was sold stood on the page for ever, with a Stop that could stop
  nothing. Cost: one more small file for each job with a long output; and a job on a computer that was away for more than
  a week is out of sight until that is back. Source: jobs.md §2.1, §10, §11; config.md §9 `jobKeepDays`.

## 84. A picture of a server's web app, and which port has one (2026-12-24)

Not switched on. The parts are two Go packages and one module of the web app: no server takes a picture or asks a port,
no router has a route for either, no page shows a port, and the image has no line for a browser. Servers report their
ports since section 54, and `lunafold ports` folds away those that D-856 never asks; nothing else calls these parts
yet. The numbers come in as arguments; config.md §9 names them when these parts are called. Measured on 2026-12-24 for
linux/arm64 in the image's base with the image's packages, under Docker's default rules, with two processors; for
linux/amd64 only the sizes, from Debian's package lists and the downloaded file.

- **D-854 Lunafold itself takes the picture, on the server where the app runs.** A phone cannot reach an app that
  listens on a server's loopback, so it shows a picture. No agent is asked: it costs no reply, needs no permission and
  works while the agent rests. The browser runs on that server, for one picture at a time, and ends with it: its
  processes and its folder are gone afterwards, after a time limit too. It gets none of the runner's environment. It
  runs neither as root nor as the user of the agents, but as a user of its own that shares no group with them and owns
  only the folder of this one picture, so it can neither read the agents' logins nor write in a workspace. Nothing else
  runs as that user, and every process of it ends with the picture. What a page stores stays in the browser's memory, so
  no page can fill the disk. The browser tries its own sandbox first. Docker's default rules let no program make the
  namespaces that needs, and the browser says so after 45 ms; then it starts without, and that user and the container
  stand in for it. The rules of the container are not loosened for this. The page is `http://localhost:<port>/` and must
  stay on this machine, whose other names count too, such as `shop.localhost` and `0.0.0.0`: when the page itself goes to
  another host, that request is not sent and there is no picture. What the page loads beside itself, such as a font, a
  script or a frame of another host, is loaded as in any browser, because without it the picture would show an app that
  nobody has. Why: "how does it look" is answered with one tap. Cost: a script that a page loads from elsewhere runs in
  a browser without its sandbox. If it broke out, it could read what every user of the container can read, and reach
  what the container reaches; the app's own packages already run with more rights than that. A page that stores a lot
  takes memory for it until its picture is done, 1.1 GB in our tests. A picture shows the first screen only, without a
  login. Source: machine.md §1.2; Docker "Seccomp security profiles for Docker"; Chromium "Linux Sandboxing"; Chrome
  DevTools Protocol, domains Page, Fetch and Emulation.
- **D-855 The browser is Chrome's headless shell, fetched once and pinned.** Version 160.0.8195.19 from the public
  bucket of Chrome for Testing, which has it for x86 and for ARM. The program holds the version and a SHA-256 of our own
  for each: `0809928b7d89fff5fbb0f135afd93b950be8d4260631eda83f9ab7bda23e5e2b` (linux64) and
  `ed459b696ed0f854e19facbd7f231b2282f1d707fe0c48d153e8ba4e872c846b` (linux-arm64). It is fetched at the first picture
  into the server's data folder, checked before it is unpacked, and belongs to root, so that no agent can change it. One
  that does not start is removed, once, and fetched again with the next picture: a file of it may be damaged.
  The image will bring only what the browser needs from the system: nine small libraries, a font for emoji, and the one
  file `libgbm.so.1` in a folder of its own, because its package would bring a graphics driver and a compiler that no
  picture uses. Why: Debian's own package makes the image 214 MB larger, compressed, and these libraries 12 MB, on every
  server, also where nobody ever takes a picture. Debian's browser fetched the same way is 97 MB to load, not 134, but
  it needs more libraries, and exactly those of one Debian release. Cost: the first picture waits for 134 MB on ARM and
  138 MB on x86 (10 seconds here, then 1 second for each) and 290 MB of disk; a picture takes about 130 MB of memory,
  150 with the sandbox; without a way to the internet there is no first picture; there is one source and no second one;
  a new version comes only with a new Lunafold; Chinese, Japanese and Korean letters show as boxes, because their font
  alone is 57 MB. Source: Chrome for Testing, "known-good-versions-with-downloads.json"; Debian trixie,
  `chromium-headless-shell`, `chromium-common`, `libgbm1`, `fonts-noto-cjk`; the measurements above.
- **D-856 A port is asked whether it serves a page only where a tap has a choice.** A program that is alone in its
  project is opened without a question. In a project with several, those that could be the page are asked one after the
  other, the lowest port first, until one is a page or only one is left. A question is one `GET /` with a time limit.
  The head of the answer is read, the rest passes unread, and no redirect is followed. HTML with a status of 200 to 299,
  401 or 403 is a page, and so is a redirect to the same port. Any other answer below 500 is none, HTML with a 404 too:
  so answers an API that is made with Express. No answer in time, an error of 500 or more, or a redirect to elsewhere
  leave it open; that port is asked again later, a few times in all, before the next one gets its turn. A program that
  speaks first is none and gets no request. An answer counts as long as the program listens, also when it starts anew
  within seconds, as a dev server does at a change. When another port of the project is gone, all of them are asked
  again, and the old answers stand until then. Never asked, and none, are ports below 1024 except 80, the ports that the
  system gives out by itself, the usual ports of databases, queues, X11, Docker, debuggers and browsers' DevTools, and
  programs with the name of a database, of sshd or of a tunnel, such as ssh and kubectl. Why: an app often has a second
  port for its data, and a tap must open the page. But a database writes an error or an alarm into its log for a request
  that it cannot read, a tunnel passes the request on to another machine, and a program that waits for one request, such
  as a login, is done after ours. Cost: the app's own log shows a request, and a dev server builds its first page for
  it; a login on the lowest port of a project with several is still lost; a database on an unusual port under an unusual
  name is asked; an app that speaks only HTTPS, or uses a port of that list, such as 9000, counts as none, so a tap goes
  there only when nothing better listens. Source: RFC 9110 §9.2.1; IANA "Service Name and Transport Protocol Port Number
  Registry"; Redis "Security"; the npm package `finalhandler`, which answers for Express.
- **D-857 A port belongs to every session whose folder holds it, the nearest session first, and a project is one app.**
  Counted are the sessions on the same machine that are not archived, in the same space, whose folder is the folder that
  the program runs in or one above it. The machine of a session that rests is the one that had it last, unless the
  session is on a computer. A session shows first the ports to which no other session is nearer, then the rest, and in
  each group the lower number first. The ports of one project (state.md §17) are one app, also those outside the
  session's folder; where no project holds a program, a folder at the top of the space stands for one. A tap takes the
  app of the session's first port and opens all ports of it, because a page may call the others. It goes to the first of
  the session's ports in that app that is a page, else to the first that nobody knows, else to one of the app's other
  ports in the same order, else to the first. So a session opens its own app, also while that one still builds and the
  one of a copy beside it is ready. The ports that the system gives out by itself and those of databases are in no
  session; the machine's page folds them away, unless the owner opened them. A program outside every space belongs to no
  session. Why: the machine knows a program's folder and not who started it. If only the nearest session showed a port,
  an old session in a folder below would take it away from the one that started it; without the order, a session would
  open the app of its own copy next to it. And a page and its API often run in two folders of one repository. Cost: a
  session in the workspace's root shows the ports of all projects on that machine, and two sessions in one folder show
  the same ones; an app that is only an API opens as its bare answer; a program that a project runs for something else
  is opened with its app. Source: stream.md §7; state.md §5, §17.

## 85. Windows: paths, git's own settings, the start, PATH, the command (2026-12-24)

D-858 to D-862 are the parts, D-863 to D-869 connect them. They carry out what D-420 to D-435 leave open. Setup takes a PC
since the whole chain is proved on Windows at each change (D-863). Inputs: the code of section 46; the pages of Microsoft,
git, Node.js and Claude Code named with each rule, as they are today.

- **D-858 A path on a PC is stored with `/` behind its token, and written back the way its reader takes it.** In what a
  session or a setup file says, a PC finds its folders in every form that programs there write: with `\` or `/`, letters
  A to Z in any case, with `\\?\` in front, as Git Bash writes them (`/c/Users/alice`), as an address
  (`file:///c%3A/Users/alice`), and by their short or real name. Behind the token each `\` of the path becomes `/`. So
  every other device reads the stored text as if a Mac had written it, and no token is new. The folder of a session is
  found as the person typed it too, and stored with the disk's own letters: Windows opens `C:\dev\myapp` when the disk
  has `MyApp`, a server does not. Written on a PC, a token becomes the configured folder with a capital drive letter. The
  path gets `\` in the files of a session, in the history of prompts and in a text for PowerShell or `cmd`, everywhere
  else `/`. Right after a `/` or `\` it is written as `/c/...`, which is how Claude Code's permission rules name a folder
  (`Read(//c/Users/alice/dev/**)`). Of two keys of one object that would become the same only one changes, and the
  relative paths of Claude Code's rewind get the separator of the device. state.md §15.2 has the exact rules: where a path
  ends, and which `\` is an escape. Which workspace a folder is in is decided without regard to case too, and its path in
  the workspace has the disk's own letters. Guarantee: what a PC wrote back is stored again as the same text, but for two
  rare cases that state.md names; what the PC itself had written in another form can come back in the form above. Why:
  Windows takes both separators and any case, and VS Code, Git Bash and Claude each write another form; a shell command
  in a settings file runs in Git Bash, where a `\` takes the next letter away, while a permission rule for PowerShell is
  compared with the command as it is typed and `cmd` takes a `/` for a switch; a server cannot open a path with `\`. Cost:
  a UNC path, one behind `/mnt/c` and one inside a program text in a string (`"C:\\Users\\alice"`) stay a PC's; in a
  sentence a path keeps its `\` behind a folder whose name has three words or more, unless that is the session's own; a
  `\n` in a program text right behind a path becomes `/n`; a `/` in words right behind a path can come back as `\` in a
  transcript. Source: state.md §15; https://code.claude.com/docs/en/permissions ("On Windows, paths are normalized to
  POSIX form before matching"), https://code.claude.com/docs/en/hooks (shell form); MS windows/win32/fileio/naming-a-file.
- **D-859 Three keys of `.git/config` belong to one disk, and a PC adds `core.autocrlf=input` for all.** `git init` and
  `git clone` try the disk and write down `core.filemode`, `core.symlinks` and `core.ignorecase`. A PC writes its own
  values of these three into its copy (`false`, whether it may make links, `true`), remembers the ones that the stored
  file had, and puts those back into what it sends. A repository that began on a PC is stored without the three, and git's
  defaults hold elsewhere. No other key is taken out: `core.worktree` of a submodule is a relative path that every device
  needs, `core.precomposeunicode` is read by macOS alone, and the rest was written by the owner. Where the file sets no
  `core.autocrlf`, and no `core.eol` other than `lf`, the PC writes `core.autocrlf=input` into it, and that line syncs
  like any other. macOS, Linux and older versions do nothing new. A file that the code cannot read with certainty syncs
  as it is. Why: `filemode=false` from a PC would hide
  every change of the executable bit on a server, and `symlinks=false` would have it check out links as text files. Git
  for Windows can be installed with `core.autocrlf=true`; then a clone on the PC has CRLF files, which any other machine
  shows as changed, and with `input` git compares them as LF, writes files as they are stored and commits LF. In the
  shared file the rule reaches a server of any age, and nobody has to know whether a PC is linked. An owner who set
  `core.eol=crlf` wants CRLF, and git would no longer read that key beside `input`. Cost: one line in the
  config of each repository, which stays when the PC goes; CRLF files of a clone made before stay CRLF on disk, so such a
  shell script fails on Linux until the owner changes it; an owner's `core.autocrlf=true` in the file goes everywhere, as
  before. Source: state.md §12; https://git-scm.com/docs/git-config (`core.fileMode`, `core.symlinks`, `core.ignoreCase`,
  `core.precomposeUnicode`, `core.worktree`, `core.autocrlf`, `core.eol`); https://git-scm.com/docs/gitattributes.
- **D-860 The program itself writes its start at sign-in, and a refused task stops nothing.** `lunafold startup add`
  writes the `Run` value and the task of D-427, and `lunafold startup remove` takes both away; setup only runs them. The
  value has the program's path in quotes and at most 260 characters: with a longer path the command fails and says so. The
  task has no trigger. It runs as the user, with his normal rights and only while he is signed in, on battery too, without
  a time limit and with priority 4. It also starts while one of its programs still runs, and of two supervisors the lock
  of D-427 lets one live. `lunafold daemon start` and the `SessionStart` hook run it. Windows' yes means that it took the
  order, not that the daemon runs: when there is no task, or no daemon answers after it, the daemon starts directly as
  before. When Windows refuses to register the task, `startup add` still succeeds and says that there is none. A program
  switched off under "Startup apps" stays off. Why: one program knows how to quote for the registry and for the task, and
  its tests run on Windows. A daemon that was stopped is on its way out for a moment more, and a task that runs one at a
  time (`IgnoreNew`) would start nothing then, without a word. A task's priority is 7 unless it says otherwise, which is
  below normal, and the seconds before a sleep are short; 4 is normal for the processor, the disk and the memory, 5 is not
  for the memory. Microsoft's page says that only administrators can schedule tasks, others report that a user can for
  himself, and a company can forbid it. Cost:
  without the task, a daemon that a terminal or an agent's hook started can end with it, and starts again at the next
  sign-in or the next command. Source: D-427; MS windows/win32/setupapi/run-and-runonce-registry-keys,
  windows-server/administration/windows-commands/schtasks-create, windows/win32/taskschd/tasksettings-priority,
  windows/win32/taskschd/tasksettings-multipleinstances.
- **D-861 On a PC, setup puts Lunafold's folder first in the user's own `Path`, in the registry.** `startup add` reads
  `Path` in `HKCU\Environment` as it is stored, puts `<home>\.lunafold\bin` in front unless an entry names that folder
  already (in any case, with a variable such as `%USERPROFILE%`, or with a `\` at its end), keeps the value's kind and
  every other entry as it was, and tells the open programs (`WM_SETTINGCHANGE`, each at most `windowsSettingNoticeMs`).
  `--no-modify-path` leaves `Path` alone. `startup remove` takes out the entries that name that folder and nothing else.
  The system's `Path` is never touched, and never through `setx`, which cuts a long value. The daemon needs no list of
  folders from setup, as launchd and systemd do: Windows gives a program that starts at sign-in, or as a task, the user's
  own variables. Why: first, as on a Mac, since `npm install -g lunafold` puts a command of the same name into npm's
  folder. Cost: a terminal that is open keeps its old `Path`, so setup's last lines name the full path or a new window.
  Source: config.md §7; MS windows/win32/procthread/environment-variables,
  windows-server/administration/windows-commands/setx.
- **D-862 On a PC the command is `npx.cmd lunafold`, and setup asks for nothing but Node.js.** What a person types in
  PowerShell or CMD is `npx.cmd lunafold`, `npx.cmd lunafold join` and `npx.cmd lunafold add`: every text for a PC says
  so, and texts for all computers keep `npx`. Setup starts npm through `node` and npm's own script, and never hands a
  batch file an argument that `cmd.exe` could read as more than text. Setup and the daemon find Claude Code's program
  folder by folder of `Path`: `claude.exe`, else the one in npm's package beside a `claude.cmd`; last they look in
  `%USERPROFILE%\.local\bin`. A file that is no program is passed over. Git for Windows is no condition. Windows 10 from
  version 1809 and Windows 11 are set up, older ones refused. Why: PowerShell takes `npx.ps1` before `npx.cmd`, and
  Windows' own PowerShell runs no script until its user allows it. So `npx` ends in an error there; `npx.cmd` runs in both
  shells under every setting. Claude Code's own installer puts the program into that last folder and does not add it to
  `Path`, and an old Claude Desktop puts a `Claude.exe` first in `Path` that no program can open. Claude Code needs no Git
  for Windows either and uses PowerShell without it. The pseudoconsole (D-428) is there since 1809. Cost: one word that
  differs from every other computer, until Node.js or npm change theirs; hooks that were written for a Unix shell can
  fail on a PC without Git Bash. Source:
  https://learn.microsoft.com/en-us/powershell/module/microsoft.powershell.core/about/about_execution_policies (all
  scopes undefined: `Restricted` on Windows clients); https://github.com/nodejs/node/issues/62427;
  https://code.claude.com/docs/en/setup ("Installing Git for Windows is optional");
  https://code.claude.com/docs/en/troubleshoot-install (the installer and `Path`, an old Claude Desktop); MS
  windows/console/createpseudoconsole; https://nodejs.org/api/child_process.html (batch files on Windows).
- **D-863 A PC is switched on as a whole, and older parts work beside it.** Setup takes Windows (`SETS_UP`) because one
  run on Windows does everything at each change (`e2e/windows`, D-430): join, the start, a file both ways, a hook, a
  session that goes to another computer and comes back, uninstall. Linux inside Windows it still refuses, and names
  PowerShell. On a PC there is no Codex and no agent but Claude (D-434), no forwarded port (D-529), no own copies, no npm
  tools from other computers and no server on the PC itself: whoever asks for one gets one sentence. **An older hub** takes
  a PC's `hello` and bootstrap as they are, and refuses a join from one (`422 invalid_request`, field `os`): setup then
  says to update Lunafold on the computer that made the hub. It sends no `fromOs` (D-865). **An older server or computer**
  needs nothing new: what a PC stores reads as if a Mac had written it (D-858), a PC's values of git's three keys never
  arrive (D-859), and a server puts its folders where it does for paths it cannot mirror (machine.md §1.3).
  **When Windows gives no notice of a sleep** (D-429), the app shows no warning and asks nothing: after the usual silence
  the PC counts as not connected, its sessions wait with what had reached the hub, a tap goes on with them elsewhere, and
  the wake sends the rest. Only `lunafold doctor` (`power`) says that the notices are missing. Why: half of a computer in the workspace is worse than none, since a person trusts it with his work; and a
  warning he can do nothing about only worries him. Cost: no run has a PC and a Linux server together, since GitHub's
  Windows machines run none: what a server does with a PC's session is in the tests of the paths alone (D-858). A sleep
  without notice can leave the last seconds of work on the PC until it wakes. And git on the PC sees a tracked file that
  Windows cannot hold (D-423) as deleted, so a commit of everything made there (`git add -A`, `git commit -a`) takes that
  file out of the repository, as it does without Lunafold. Doctor names those files (`names`); an agent is not told yet.
  Source: D-420, D-434; modes.md §5.5; handoff.md §4; files-api.md §12.
- **D-864 A release has six archives, and the two for Windows are signed or absent.** Each Windows archive holds
  `lunafold.exe` and `lunafoldw.exe`, the same program for a console and without one, built without cgo. The release builds
  them always. It publishes them, and names them in `release-digests.json`, only after a job of their own has signed both
  programs and checked the signature; that job runs once the owner has set up his signing account. The four other archives
  are required, these two are not: a file without them is valid, and setup on a PC then stops before it changes anything.
  Why: Smart App Control on Windows 11 blocks unknown programs without a signature, so an unsigned archive is a setup that
  fails at its last step. An older setup never sees the two new names,
  since each npm package holds the digests of its own version only. Cost: a release can come out without Windows. Source:
  architecture.md §4.2; SEC-13; https://learn.microsoft.com/en-us/windows/apps/develop/smart-app-control/overview;
  https://learn.microsoft.com/en-us/azure/artifact-signing/overview.
- **D-865 An agent that goes on after a cut reply hears it when the system changed between Windows and another.** The hub
  knows the system of each device and adds `fromOs` to the continuation of a grant, for the device that the reply was cut
  on. A holder ignores its absence, and the hub ignores one in a release, as with `prompt`. The continuation prompt of any
  agent gets one sentence (handoff.md §11 rule 13) when exactly one of the two systems is Windows. Between macOS and Linux
  nothing is said, as before. A session that was idle gets nothing added to the person's next message: an agent that starts
  learns its system by itself. Why: in the middle of a reply an agent goes on with the shell, the commands and the paths it
  used a moment ago, and from PowerShell to Bash all three change at once. The hub fills it in, since the device that was
  cut is often the one that can say nothing any more, and an older one would not say it. Cost: one sentence; under an older
  hub, or when that device was removed, the agent finds out at its first command. Source: stream.md §7.3; handoff.md §11.
- **D-866 One finder for programs on a PC, by the agent's profile.** The rules of agent-profiles.md §2.2 find Claude's
  program on a PC too: the daemon, `lunafold claude` and the first look use them, with one difference for whoever starts
  the program itself: a `.cmd` is no answer. This replaces the finder of its own that D-862 gave Claude, and setup has none:
  it asks `lunafold first-look`. The rest of D-862 stays. macOS and Linux find `claude` as before. One rule does not hold
  on a PC: who may write a folder or a program is not looked at. Why: two finders can answer differently, so that setup is
  content and the daemon then finds nothing; and the profile's rules also refuse a folder that a synced project can fill.
  By default everyone who has signed in on a PC may write a folder right below `C:\`, also one that an administrator made,
  and version managers of Node.js put theirs there: the rule would hide Claude on an ordinary PC. Cost: a Claude Code that
  stands only in a project's `node_modules` is not found on a PC until `agents.claude.executable` names it; and on a PC
  that several people share, another one can put a program into such a folder of the `Path`, which this person's own
  terminals run as well. Source: agent-profiles.md §2.2; D-862;
  https://learn.microsoft.com/en-us/previous-versions/windows/it-pro/windows-server-2008-r2-and-2008/cc731677(v=ws.10)
  ("the Authenticated Users group has Modify permission even on subfolders that are created by administrators");
  https://github.com/coreybutler/nvm-windows/wiki/Common-Issues (a folder such as `C:\nvm4w`).
- **D-867 The short budgets of Windows reach the engine.** A sign-out or shutdown gets `windowsShutdownBudgetMs` and not the
  budget of a sleep. An agent that still runs is killed 2 s before the end of a budget, on Windows after half of the budget
  where that is less. There the release waits for its end until five eighths, and its flushes have until three quarters: so
  1.5 s leave time for what the agent said last, for the release, and for the word about what did not go up. A flush that
  got no time or no answer says `behind` (stream.md §7.5), and the next device waits for this one, as for any part that is
  only here. A display that goes off starts the uploads that wait and gives nothing back: it is no sleep. Wherever a stored
  process number says that something still runs, on a PC the time that the note was written counts too, since Windows gives
  a number to another program soon. Why: D-429 set the budgets, and the engine still counted with those of a Mac; with the
  kill and the end of the flushes at the same moment, the last words of a reply stayed on the PC, and nobody was told. Cost:
  an agent has 0.75 s to stop by itself before a classic sleep; on a slow line its last words wait for the wake, and a tap
  on another machine then waits too. Source: handoff.md §2.1, §3; D-427; D-429; MS
  windows/win32/procthread/process-handles-and-identifiers (an identifier is valid "until the process has been terminated").
- **D-868 What a PC keeps of git's settings, and when it reads them.** The three values that the stored `config` had
  (D-859) stand in the device's own record of that file. Every way up (the look for changes, the hash, the upload) takes the
  file through the same step, so hash, size and bytes belong together. When a folder is linked that is in the hub already,
  the PC reads the three from the stored file before its own `config` goes up; so it does whenever its own takes the place
  of a stored version that it has not seen (D-996). The line `core.autocrlf=input` is written
  under git's own `config.lock`, and not while another holds it. When the watch of the folder ends by itself while the
  folder is there, it starts again, with one full scan. Why: without the record, the first edit of a `config` on the PC
  would take the server's values away from everybody. Cost: a second value to keep per repository; a PC that loses its
  records reads the three from the hub again. Source: state.md §12; D-426; D-859; https://git-scm.com/docs/git-config
  (CONFIGURATION FILE).
- **D-869 The start, an update and an uninstall on a PC wait for what still runs.** `lunafold daemon start` runs the task;
  when no daemon answers within `windowsTaskWaitMs`, it starts the daemon directly (D-860), and the lock lets one live. An
  update puts the new program in the place of the running one, which keeps running under another name until the restart; the
  next start deletes it. Setup starts a new program once (`lunafold version`) as soon as it is in its place, before it
  touches the Cloudflare account: where Windows or a virus scanner does not let it start, setup ends there and says so.
  `lunafold daemon stop` ends the supervisor too, which would start another daemon: it reads the mark `run/supervisor.stop`
  (config.md §1), and the tray ends with it. **Uninstall** stops both, has the program take the hooks, the start and the
  `Path` entry away, deletes the credential with Windows' own `cmdkey.exe`, and deletes the programs last. A key that the
  person gave an agent goes only with `--purge`; without it, uninstall says that it stays. When the program is gone or does
  not start, setup takes the start and the `Path` entry away with Windows' own programs. What only an administrator may
  delete, such as a task that one made, is named at the end and stops nothing. Uninstall waits up to `setupProgramsEndMs`
  for the programs to end. When one still runs, as `lunafold claude` in an open terminal does, it says so, ends with an
  error and leaves only that program and its folder: the same command again finishes it. **`claude` ends with
  `lunafold claude`, and the tray with the supervisor**, whatever ends those two: each is in a job that holds it alone, so
  a browser that it opened lives on. A closed console is not enough: a program that is just starting does not hear of it
  and keeps the console. `lunafold claude` waits for the end of that console at most twice `agentExitWaitMs`. Why: Windows
  does not delete a program that runs, and an uninstall that reports success with files left is not one. A virus scanner
  can take the program away and leave the task and the `Run` value, which then fail at every sign-in. Cost: a second run
  when a program still runs. Source: D-433; D-860; MS windows/win32/api/fileapi/nf-fileapi-deletefilew,
  windows-server/administration/windows-commands/cmdkey, windows/console/closepseudoconsole (since Windows 11 24H2 it
  returns at once).
- **D-996 What a PC's disk cannot say goes along with a file, and a branch that Windows cannot hold keeps its commits.**
  **A file that is moved or renamed on a PC** keeps what the record of its last place says and the disk does not: the
  executable bit, that it stands for a symlink (D-425), and git's three values of a `config` (D-868). The PC knows it again
  by its file ID, its size and its time. **A branch or a tag whose name Windows refuses** (D-423) is not on the PC's disk, so
  git there cleans up the commits that only it names. While a repository has one, the PC takes no such cleaning for a
  delete: not of an object that it wrote itself, and not of another device's pack; what is gone comes back from the hub
  (state.md §12). **The three values are read from the stored `config`** each time before a PC's own takes the place of a
  version that it has not seen. **A link among the agent's own files** that the PC does not make (D-425) is left out there,
  and that it is missing is no delete (state.md §13.3). Why: each of the first three lost something on all other devices,
  without a word: a script that was renamed on the PC did not start on the Mac, `git gc` on the PC left the Mac with a
  branch that git calls broken, and a PC that had lost its records took `ignorecase` away from a Mac, whose next commit then
  held a file under two names. One link that could not be made stopped the whole setup on that PC, and every session that
  had it. Cost: a file that is moved and edited before the PC looks has the bit only once the repository's index lists it
  there, and so has a copy; objects that nobody names any more stay longer in such a repository; the agent does without
  such a link until the PC's user may make links and Lunafold starts again, which only the log says. The PC still takes no
  bit away: after a change of branch there, a file that has none in the new branch keeps it on a Mac, where git shows that
  until the branch changes back. Source: state.md §8.1, §12; D-400; D-423; D-425; D-868; https://git-scm.com/docs/git-gc (`--prune`);
  https://git-scm.com/docs/git-config (`core.fileMode`, `core.ignoreCase`); MS
  windows/win32/api/fileapi/ns-fileapi-by_handle_file_information.


## 86. A new laptop: merging the setup, npm tools, what is back (2026-12-23)

Inputs: this repository's code and contracts; npm's own source (its settings, and what it does with a dependency from
git) and the registry's description of its records, read on 2026-12-23; npm 10.8.2, 10.9.4, 11.7.0, 11.10.0, 11.14.0
and 12.2.3, run in an empty home against a registry on 127.0.0.1. D-870 to D-873 are the rules, D-874 to D-881
(2026-12-24) switch them on; for those also the vendors' pages named there, and tests that showed what a second laptop
did not get. Every change of a message or a route is an optional field or a new value.

- **D-870 The setup is merged by its parts, against what this disk held.** JSON files merge by key path, `CLAUDE.md` by
  line, every other file whole. What changed here is measured against the shared form of what this disk held when the
  laptop last read or wrote the file, never against the stored version. What changed elsewhere is measured against the
  stored version of that moment. Of two changes of one value the stored one stays, the clash is named by key or line,
  and the laptop's file is kept for `setupKeptDays`. As soon as a merge is stored, what this disk holds is the base of
  both. A JSON file in which nothing of the base is left was made again by the agent: it is filled from the base, with
  one line and an undo, unless only the last one or two values are gone and what held them is still there. One that is
  there again in an emptied config dir meets the stored one for the first time. A laptop's own value hides the stored
  one at its place and deletes nothing. Why: two laptops change different parts of the same few files, and whole files
  lose one of the two edits (D-391). With the stored version as the base, a file that changed between commit and write
  would read as a delete of every value that came from elsewhere, and a new `~/.claude.json` as a delete of all MCP
  servers. With one base for both, a stored value that this disk does not hold would read as a change by the others for
  ever, and an MCP server could not be deleted any more. With the old base after the commit, what a person types before
  the write would lose to his own older words. An agent writes a few values into a new file at once, so a new one cannot
  be told by being empty. The first to be stored wins because that needs no clock. No question, since what is replaced
  is kept. Cost: the bytes of the base, twice where a value stays, for five small files; an edit made offline can lose
  to a later one that was stored first; who takes out all of a settings file at once gets it back, with the undo, and a
  deleted `CLAUDE.md` comes back, so a person empties the text instead; a list of one or two plugins that was made
  again, empty, reads as one whose last plugins he removed, and a file that was made again and holds an old value at the
  first look as one that he edited; two hook groups with one event and matcher in one file are known by their content,
  so one changed on two laptops can stand twice, and one that is deleted beside a group that stays there is not deleted
  elsewhere; an MCP server that he deletes in the moment between commit and write comes back when a value of his own hid
  a stored one in it. **Deviation:** a `CLAUDE.md` that is gone is no delete any more (D-390). Source: state.md §13.7;
  docs/research/claude-state.md (what Claude Code writes by itself); app/internal/agentstate/config.go `configPut`.
- **D-871 A value that only works on one laptop stays there, as a whole unit.** Keys and passwords, Lunafold's own
  hooks, paths outside the folders that have a token, and programs of one system are no part of the shared form. A hook
  group, an MCP server, the status line or one entry stays or goes as a whole, and a linked settings file or folder
  stays whole. A key without a form of its own is known by the name, the option or the address beside it. A `false` that
  Claude writes where a person says yes to a project stays too. Why: §14 only takes keys out, so a second laptop would
  get a hook that starts a missing program at every reply, and writing the merged file would remove the first laptop's
  keys. A unit without its key or its path is broken elsewhere. Claude writes that `false` before it asks, so it would
  take away the yes of the other laptop. Cost: an MCP server from `/opt/homebrew/bin` does not reach a second Mac,
  though it could run there, and no longer a machine, where it cannot; `npx` in place of the full path travels. An MCP
  server with a key among its arguments stays too, where §14 sends it with `[redacted]`. One with a key of its own in
  `env` is not deleted here when another laptop deletes it. A value with a word that nobody chose stays, although it may
  be no key, and a yes that a person takes back in the file stays on the other laptops. A program of one system that is
  not on the list travels and fails there. **Deviation:** state.md §14.1 and §14.2 send such units without the key, for
  a machine; a laptop that merges leaves them out whole. Source: state.md §13.7, §14, §15.1;
  app/internal/agents/claude/sanitize.go.
- **D-872 A laptop installs the owner's npm tools by itself, after checks and without a package's scripts.** Only a
  tool that another of his laptops has, from npm's public registry, at its highest release, at least a day old, for
  this system, whose files say what the registry says, and which needs nothing from anywhere else. One that would add a
  command like `git`, or one that the `PATH` already has, is named and not installed. Why: a new laptop should have the
  same tools without a question, and each check answers one that Lunafold could else only ask. npm runs a package's
  scripts with the owner's rights unless it is told not to. Telling it is not enough: npm 10 prepares a dependency from
  git with its scripts in spite of `--ignore-scripts`, and links that one's commands. So npm first writes down what it
  would take, every address of it has to be the registry's, and npm gets neither git nor a shell. A name can belong to
  somebody else on the public registry than in a company's; a day gives others time to find a version that somebody
  took over; npm's folder can come first on the `PATH`. `--before` is in npm 10, 11 and 12, `min-release-age` is not in
  10.9.4 or 11.6.2, and on the command line `--before` would loosen a stricter setting of the owner, so the stricter
  one counts, in place of `--before` where some releases of npm 11 refuse both. Cost: a tool that needs its install
  script comes without it, and may not work until the owner installs it himself; one that needs a package from git does
  not come; a tool published today comes tomorrow; npm works twice for each tool, and the package is downloaded twice;
  while npm writes its plan it can read a file from an address that a package names, and nothing of it is installed;
  until the lists say where a tool came from, none is installed. **Deviation:** none; machines install as before (§5).
  Source: agents.md §5 and §5.1; https://docs.npmjs.com/cli/v11/using-npm/config; https://github.com/npm/cli
  (`workspaces/config/lib/definitions/definitions.js`); https://github.com/npm/pacote (`lib/git.js`, `lib/dir.js`);
  https://github.com/npm/registry/blob/main/docs/responses/package-metadata.md.
- **D-873 "Back" is counted, in three states, and never said early.** You can go on now; your work is here; everything
  is back. Each is true only when what it names is on this disk. The newest session and its project come first,
  subagent files last. A session that runs elsewhere stays there. What cannot come is named apart from the counts, and
  a session is called the last one only when no newer one is elsewhere. Why: a person with a new laptop wants to go on
  with the last thing he did, not to wait for all of it, and one early "ready" makes every later one worth nothing.
  Cost: the total can grow while he watches, when another machine goes on working; while a new file of a project comes,
  its count stays full and only the state and the time left say so; without a steady speed there is no time left on the
  screen. **Deviation:** none. Source: state.md §13.1, §13.2, §13.8.
- **D-874 Computers receive the setup from each other, merged.** What one laptop stored is written on the others by the
  rules of D-870 and D-871: files merge by parts, everything else whole, and a delete goes everywhere where the file is
  unchanged. Machines take the setup as before. The scripts in `~/.claude/hooks/` are part of it, since a hook that
  starts a missing script fails at every reply. After the update the base is what the disk holds and the stored version
  that the file's record names, so the first pass sends nothing; where another laptop stored a newer version over that
  one, both meet for the first time. A settings file that is gone comes back without the rules that allow (D-906 counts
  before D-870). A file without a record that equals one the owner deleted elsewhere is not sent again. A value of a
  laptop's environment files stays there like a key, and `CLAUDE.md` has a placeholder in its place; a script or a skill
  with one in it stays whole. A shorter `cleanupPeriodDays` never travels, since the agent of the other laptop would
  delete conversations with it. Why: a second laptop had none of the skills, servers and rules of the first, and the
  owner had to copy them by hand; D-390 let each laptop only send because whole files lose edits, which a merge by parts
  does not. Cost: a bad edit of one laptop reaches all of them in seconds, with the copy of D-876 as the way back; a
  skill with a key in it is not on the others, and `lunafold back` names it there; a permission that is allowed on one
  laptop is allowed on all, as on the machines before; a permission taken back by deleting the whole settings file stays
  back, and one who lost the file by accident allows it again. **Deviation:** ends D-391's "no laptop receives the
  class". Source: state.md §13.7; docs/research/claude-state.md; app/internal/setupmerge;
  https://code.claude.com/docs/en/settings; https://code.claude.com/docs/en/hooks.
- **D-875 Receiving waits while an older computer is at work, and only then.** A laptop without the capability
  `setup_sync` that is online, or was heard within `setupHeldMs`, holds it up, and the warning `setup_held` names it.
  One that is off for longer holds nobody up. What it stores when it comes back is an old copy when a merging laptop
  committed right over the same content before, or, of a file that is one unit, when its file is not newer than the
  version before. Then this laptop's goes up again, or its delete; else both meet as for the first time. A capability
  and not a version number, because a build from source has none. Why: a laptop from before D-874 puts whole files with
  no look at the others, and one from before D-390 deletes what it does not have, so a merge beside it would read its
  loss as the owner's word. An old laptop in a drawer, or one that was stolen, must not keep a new one empty. Cost: `GET
  /v1/devices` once an hour for each laptop; until the other one is updated both only send, as today; a clock that is
  wrong on the old laptop makes an old copy of a skill look new, and then that one is written with a copy of this
  laptop's kept; what an old laptop added to a file beside its old copy meets this one's as at a first time. Source:
  state.md §13.7; stream.md §5; files-api.md §12; D-390, D-391.
- **D-876 What another computer replaces or removes is copied first.** The file as it is goes to `~/.lunafold/kept/` and
  is on the disk before the new one takes its place. It stays `setupKeptDays`, and `lunafold back --undo` puts the
  newest folder back. The files of a plugin get no copy: anybody can install them again. So there is no question, no
  guard and no hold in front of a change. Why: a question in front of every tenth change is answered without reading,
  and a guard for deletes stops the one who cleans up. A copy answers both, also for what nobody noticed for a week.
  Cost: the bytes of what was replaced for 30 days, at most `configFileMaxBytes` for a file; what an owner changed by
  hand inside a plugin is lost with its next version; the copies hold what the files held, so a key that the owner wrote
  into a skill is there too, in a folder that only he can read. Source: state.md §13.7;
  https://man7.org/linux/man-pages/man2/fsync.2.html (a rename is not on the disk before its folder is).
- **D-877 Every session of the linked folder goes up, however old, and a computer takes them all.** One at a time, the
  newest first, what is needed to go on before the subagent files, only while nothing else goes up
  (`sessionBackfillIdleMs`), at most `sessionBackfillDayBytes` a day, and never from the reserve of D-805. Subagent
  files also leave the share of the room free at which earlier versions of files give way. A laptop takes all sessions,
  a server those of the last `sessionRecentDays`, as before. A transcript gets its stored time when it is written, and
  one that the agent would delete by its age stays in the hub until it is opened. A session that the hub did not know
  counts as used when its laptop says, not when it was registered. When a laptop is removed, another laptop takes the
  place of its sessions, and never a server: it could write them then. A message that waits in one goes on there, and a
  cut reply only when a person asks. The setting `sessionRecentDays` leaves the app: no device ever read it. Why: a
  conversation of three weeks ago is what one looks for on a new laptop, and it was only on the old one. The own storage
  of a hub holds 3.5 GB and a free bucket 9 GB, so the parts that somebody goes on with have to come first. With the
  time of the download all old sessions would stand before those of today, and with the right one Claude Code deletes
  those older than `cleanupPeriodDays`. Cost: about 4,000 of the 100,000 rows of a free day for each 2.5 GB on the own
  storage, about 1,000 on a bucket; subagent files of many large sessions wait for ever in a full hub, without a word; a
  laptop needs the disk for all of them. Source: state.md §2.5, §7.2, §13.3; D-805, D-806, D-808;
  https://code.claude.com/docs/en/settings (`cleanupPeriodDays`);
  https://developers.cloudflare.com/durable-objects/platform/pricing/; https://developers.cloudflare.com/r2/pricing/.
- **D-878 An older session goes up without its keys.** The filter of D-812 runs over it after the tokenizer, and from
  the first replaced value on its thinking blocks are left out. What the agent does not write as a record, such as a
  copy from before an edit, an upload or a file of the scratchpad, stays at home when a key is in it: with a placeholder
  it would be put back broken. The title goes through the same filter. The values of a project's environment files are
  read before its first text goes up. A session that went through the filter once always does, so what is stored stays a
  beginning of what comes. The laptop's own files stay as they are, and sessions that started while Lunafold was there
  go up as before. Why: an old conversation can have printed any key, and nobody chose to share it. The maker of the
  model signs a thinking block for all text before it, so one after a changed text is refused. Cost: all that D-812
  names as still going up; the agent's memory and plans go up as in every session, without the values of environment
  files alone; on another device an old session goes on without some of its thinking, and going back to a file with a
  key in it does not work there; a value that was replaced by mistake reads as a placeholder there. **Deviation:**
  state.md §14 said that transcripts are never redacted; that holds for the others. Source: D-812; state.md §13.3,
  §15.1; Claude API, "Prefix checks on thinking blocks".
- **D-879 A new computer starts with the last version that a computer wrote of a protected file.** Where a machine wrote
  the stored version and the disk has none, the newest one in the history that no machine wrote is written, and the
  machine's waits in the review. Computers that were removed count as computers. Why: `.git/config` is protected, and
  servers write it (`git push -u` is enough), so a new laptop had a repository without its remotes until the owner found
  the review. The version of the computer is one that the owner had on his disk before, so it needs no new yes. Cost:
  one read of the history for each such file, only in a first copy; the older version can lack what the server added,
  which is what the review shows; a history that no longer holds a computer's version leaves the file absent, as before.
  Source: state.md §7.2, §10.4; files-api.md §8.
- **D-880 Each computer has its own lists.** `config/devices/<deviceId>/` holds the tool list, what was skipped and what
  was taken out, and the router takes them from that computer alone. Until every device knows `setup_sync`,
  `tooling/manifest.json` holds the tools of all laptops together. The lists of a removed laptop stay, and a new one
  reads in them what it cannot have back. A server leaves out a tool whose list says that it did not come from the
  public registry: its name can belong to somebody else there. Why: with one list for all, the laptop that changed last
  took the tools of the others off it, and a new laptop sends its empty list before it has installed anything. Cost:
  three small files for each laptop that ever was; an older machine installs the tools of all laptops, where it had
  those of one. A router from before this refuses the paths, and the laptop goes on with the old ones. Source: state.md
  §13.2, §13.7; agents.md §5; D-139.
- **D-881 What is back is shown in the terminal and on the page, and the npm tools are switched on.** A computer that
  joined sends `restore` with its status until everything was back once: a state, four counts, what is left, and the
  session to go on with. `lunafold back` shows the same with names, and Enter goes on with that session. `source` in the
  tool list says whether a tool came from the public registry, by a look at the registry from the laptop that has it,
  and with it the rules of D-872 install the tool elsewhere. `npmTools: false` in config.json switches that off. `npx
  lunafold join` ends with that view. What cannot come has a name and a reason there: a key and a file with a key in it
  on another laptop, an environment file, a session without its folder, a tool. The report says only that there is
  something, so that no page says that everything is back. A view does not wait for the hub for longer than
  `restoreAskWaitMs`. Why: who set up a laptop looks at his phone meanwhile, and one truth has to be behind both. npm
  does not record where a global package came from. Cost: a status every few seconds while files come, and the router
  tells pages only every `powerProgressMinMs`; what cannot come, with its reason, is in the terminal alone; a part of
  the setup that stays for a path or a program of one system is not named; a tool from a git address whose maker also
  published the same version to the public registry counts as public, and the other laptop gets the published one.
  Source: state.md §13.8; stream.md §7.6; agents.md §5.1; D-872, D-873; https://docs.npmjs.com/cli/v11/commands/npm-ls;
  https://github.com/npm/registry/blob/main/docs/responses/package-metadata.md.

## 87. The app in the browser, to try (2026-12-24)

Inputs: this repository's code; a build of the app with the browser tests' hub inside the page, driven in Chromium,
WebKit and Firefox on 2026-12-24; Vercel's documentation and its package that turns vercel.json into routes. No
message, route or number of the protocol changes, and the app itself does not change.

- **D-882 The demo is the app itself with the browser tests' hub in the page.** `make demo` builds `router/web/src` a
  second time, for the address `/demo/app/`, and puts the parts of `router/web/e2e/mock/` beside it. The app's requests
  go to them through `setFetch`, its socket through the page's `WebSocket`. What these parts take from Node (`Buffer`,
  a hash, random bytes, a socket server) gets a small stand-in for this build only, chosen by the file that imports it,
  since the app uses one of the same packages. The page `/demo/` around it shows the app in a frame and holds the lid of
  the laptop. The app's page is made from `router/web/index.html`, not copied. Why: a screen or a hub that is written
  again for a demo is wrong after the next change, and a test hub that the browser tests use every day is right. Cost:
  code of the tests is in a public page; a part of it that takes something new from Node needs a stand-in, or the build
  fails; a new group of routes is added in two places, which a test compares. Source: router/web/src/api/http.ts
  `setFetch`; router/web/src/api/viewer.ts `createSocket`; router/web/e2e/mock/server.ts `api`;
  https://vite.dev/config/shared-options.html#base.
- **D-883 Nothing leaves the page, and nothing stays.** The page's policy has `connect-src 'none'`, once in the page and
  once as a header, since a worker takes its policy from its own answer. A request that the hub does not know is `404
  not_found` and never a real one. No service worker is registered: it would hold the whole website. The visitor's
  passkeys are never asked for: a stand-in answers. `localStorage` and the app's database are in memory, because the
  demo shares its address with the website, and what a visitor typed ends with the page. The app is told that the
  network is there, since its hub is in the page, and it loads the small parts that a first tap needs right after its
  start. For `/demo/` the website allows a frame of its own (`X-Frame-Options: SAMEORIGIN`), for every other path none.
  Vercel does not say what two rules do that set one header for one path, so each header has one rule for each path.
  Why: a visitor who types something into a page that looks like the app must be able to trust the line "Nothing leaves
  this page", also one who turns the network off to see it. Cost: a host that sends no headers has only the policy in
  the page, which does not reach the worker that reads tables; a new store of the browser that the app uses needs a
  stand-in here, or it stays on the visitor's device; without a network the editor of a file does not open and code has
  no colours, since their code comes when it is first asked for. Source: https://www.w3.org/TR/CSP3/;
  https://vercel.com/docs/project-configuration/vercel-json (`headers`, `trailingSlash`); auth.md §9;
  router/web/src/lib/idb.ts.
- **D-884 It shows Lunafold as it launches, says that it is a simulation, and is not online before.** The line is always
  in view. The sample projects are those of the public pictures, so they also show things that
  docs/guide/early-version.md lists as not here yet, such as other agents. A session waits for a closed laptop and goes
  on elsewhere only after a tap, as in modes.md §4.1. The stand-in agent never says that it did work: a message that no
  script knows gets the answer that no agent runs here. A step stands in the demo only when the app of the same build
  has it, and what is missing is left out, never drawn. `site/demo/` is made by `make demo` and is not in git, and
  `site/.vercelignore` keeps it out of every deploy, since the host's program does not read `.gitignore` when it sends
  the folder. The first release in which that page lists nothing that the demo shows takes the line out of
  `site/.vercelignore`. From then on every deploy of the website builds the demo of the last release first, because a
  deploy is always the whole folder. Why: whoever tries it and then installs Lunafold must find the same thing. Cost:
  before that release only somebody who builds it can try it, and later it is as old as the last release. Source:
  modes.md §3.2, §4.1; router/web/e2e/mock/picture.ts; docs/guide/early-version.md;
  https://vercel.com/docs/deployments/vercel-ignore.
- **D-885 The first screen takes at most 340 KB, gzipped.** Counted are the HTML, the scripts and the styles of both
  pages that load before the app's first screen shows. The letters and the moon's picture are not: they are compressed
  already, and the website has the same letters. Measured on the day of this decision: 274 KB. The app keeps its own
  budget. `make demo` fails above the number, which is a limit of a build and no setting of a device, so it stands in
  the check beside the build and not in config.md §9. Why: people open it from a link on a phone, and the whole hub
  comes with it. Cost: the check names the parts of the first screen, and a new one is added there. The limit was
  330 KB until December 26, 2026, when the app got a second side (D-1060). The demo shows the side with sessions, which
  is a part of its own since then, so it loads the start of both: 334 KB. Source: router/web/scripts/check-build.mjs
  (`START_BUDGET_GZ`).

## 88. Folder trust: nothing of a folder hides from its list (2026-12-23)

Inputs: folders made to hide something from the list of agents.md §3.9, run on macOS and in a Linux container, there as
root and as the agent's user; the public npm packages of Claude Code 2.1.112, 2.1.327 and 2.1.337 and of its SDK
0.3.347, read and never run; git 2.54.0 and 2.47.3. Twelve kinds of ordinary projects keep the list and the digests
that they had, so nobody is asked again for one of them.

- **D-886 A link leads the list where it leads the agent, with the agent's rights.** Extends D-344. The device follows
  each link itself instead of asking the system, for which `/proc/self/cwd` is the folder of the process that asks: here
  it is the session folder, where the agent starts, and `/proc/self/root` is `/`. A link into the folder, the root or an
  open file of a process, or through `/proc/thread-self`, is an item of group `helpers`: its name is the link's, its
  digest has where the link leads, and nothing is read behind it. Open files 0 to 2 are the streams of the agent that
  Lunafold made, so a link to `/dev/stdout` is no such item. A chain is followed to its end, also past the 40 links of
  Linux and the 32 of macOS; a circle leads to nothing. On a server the runner is root, so it makes the list as the
  agent's user, on a thread of its own. Every agent's list works this way (package `app/internal/agents/trust`). Why: on
  a server a link of the first kind gave an empty list, and the hooks behind it ran with no tap; a folder that only root
  may enter did the same for a `.git`. Cost: after the tap only a link into a process is compared, not what the running
  agent finds behind it. Source: proc(5), symlink(7), setfsuid(2).
- **D-887 What hides something counts only when it is there for every program.** A `.git` ends the look upwards, a
  worktree's own `.claude/skills` stands in for its main checkout's, an ignored `node_modules` is left out: here a list
  that finds too much hides what runs, so in doubt it goes on. A `.git` folder ends the look when git takes it for a
  repository, by git's own rule (`HEAD`, `objects`, `refs`), applied by reading, since git must not run in a folder
  that nobody trusts. An empty one, as a stopped program or an archive leaves it, does not. A `.git` file always ends
  it: git fails at one that leads nowhere. A `.git` that the system does not open, or a link that Claude Code does not
  follow, is listed and hides nothing; newer versions of git fail there and older ones go on, and the list covers both.
  A worktree's main checkout is found by Claude Code's own rule, with blanks around the paths, and is the folder itself
  of a bare repository. A `node_modules` is left out only when the session folder's own repository ignores it and
  tracks nothing in one, since Claude Code asks git in the session folder and loads a skill when git fails: in no
  repository, in a submodule, behind a link to another project. A line of a `.gitignore` counts when every version of
  git reads it as this device does. Any other one ignores nothing, or takes back all above it. A `settings.local.json`
  beside a `.git` that is no repository counts, and a session folder that is a link has the parents of both its paths.
  Claude's own trust still goes by the nearest `.git`, as in Claude Code. Why: Claude Code ends some of its looks at
  the nearest `.git` and git does not, so the list holds what either reads. Cost: a session below such a `.git` can be
  asked about files above it that Claude does not read, and one with a rare line in its `.gitignore` about ignored
  packages. One in a folder of many projects, itself in no repository, is asked about packages that bring skills with
  `hooks` or `allowed-tools`, and reads every `node_modules` but those of projects that Claude trusts on a laptop:
  100,000 folders took 3 seconds on a Mac. Not covered, since only git could tell: a `.git/config` that makes git fail
  or read its rules in another way, and a repository that belongs to another user. Source: git `setup.c`,
  `is_git_directory` and `read_gitfile_gently`; gitignore(5); git-check-ignore(1).
- **D-888 A digest covers the whole file and every name, and past the limits the list says so.** A file over 1 MB
  counted by its size and its first megabyte, a `commands` folder by its first 10,000 entries, so a hook or a command
  behind them changed with no question. Now `trustFileMaxBytes` only says which files are listed by what stands in
  them, and the digest of a larger one covers all of it. New is `trustReadMaxBytes`, 256 MB for all files of one list,
  and `trustTreeMaxEntries` is 100,000 instead of 10,000. What is past them, a path too long to open and a folder that
  the agent may enter and not list are not read: the item `files that Lunafold did not read` says so, with each one's
  name, size and time in its digest. Three times as many entries start nothing. What the list says of a file it does not
  show by its text has digests of another kind, so that one yes never covers two files. Why: a list may be long or slow,
  not silent. Cost: a folder with a listed file over 1 MB, or with more than 10,000 entries in one of these folders,
  asks once more after the update; a list of 100,000 commands takes seconds; past the limits a change that keeps the
  name, the size and the time is not seen. Source: app/internal/agents/trust/trust.go and its tests.
- **D-889 The device looks again when the agent stands, and a name cannot speak for Lunafold.** Extends D-344 and D-348.
  The gate looked once, before the agent started, so a file that a sync, a build or another session wrote while it
  started ran with no question. Now it looks a second time, after `session/new` or `session/resume` and before the
  first message. When that list holds what nobody trusted, the agent ends and the owner is asked, for a request as for
  a session; after his tap the same request starts again. A reply that a move cut still waits for nothing. Names come
  from the folder's files and stand between the words of the card and the notice, so one with a bracket, a comma, a
  quotation mark or a character that does not print is in quotes there; its digest is that of the bare name. Why: the
  yes is for the list that the owner saw. Cost: every start reads the folder twice; a hook that runs at the start
  itself and came in that moment has run before the second look. Source: `create.go` and `handoff.go` of
  app/internal/runtime/engine and their tests.

## 89. Environment values on the owner's other computers (2026-12-25)

Inputs: values.md, auth.md §4.7 and the code of the seal, the watch and the join as they stood; the WebAuthn Level 3
text on `prf`; Cloudflare's page on `request.cf`; what developers report to Apple about `prf` on two devices. No real
passkey was tried: that is why D-895 stays switched off.

- **D-890 The join's statement names the new computer's seal key.** Extends D-720 to D-727 and D-535. A computer makes a
  key pair for each request, and version 2 of the statement has the public half and the hash of the number. The computer
  checks that both are its own before it keeps anything. The router keeps the claim with the statement, and the device's
  id comes from the request's. So the owner's other computers check by themselves that he let in exactly this computer,
  with the number on its screen, before they seal for it. Version 1 is still written for a request without a key, and
  still read. A computer that joined with it, or that made the deployment, gets a yes later as a `values-yes` for that
  computer and every project. Why: the owner gives one Face ID for a new computer, and a key that only the router names
  could be the router's own. Without the hash and the claim, the owner's number in a stranger's card would have been a
  good signature for the stranger's key. Cost: one signature now gives two things, the join and the values of all
  projects; a computer with version 1 needs one more Face ID. Source: auth.md §4.7, contracts/ts/src/join.ts, RFC 9180
  §9.1.
- **D-891 Every computer that is on seals, after it checked the yes itself.** Each goes through the list of computers and
  sends each file once, with the records and the rule of D-540 and D-547 for two that send the same one: the later edit
  stays, the same text writes nothing. It trusts no word of the router but the list of places: the signature, the key in
  it and its own list of removed computers decide. A computer that cannot check a yes says so, and the page asks the
  oldest passkey. A later change of a value does not follow to the other computers yet. Why: no computer is the main one,
  and the owner need not know which has the files. Cost: two computers can seal the same file and one of the two is
  refused; a passkey that an old computer never met costs one more Face ID. Source: values.md §4.4, §5.5.
- **D-892 A computer adds and never replaces.** A file that is not there is written whole with mode 0600. In one that is
  there only missing names are added at the end; a differing value stays and only the terminal names it. A file that git
  tracks, a link, a hard link, a large file and an open quote are left. One text is replaced: one that came whole from
  another computer and that nobody changed since, by the file of the next project there or by a later edit, which gets the
  names that only the replaced text had. Its own write is no edit, so it wins over no other computer. A file comes once:
  one that the owner deletes stays deleted, and so does a name that he takes out. Why: on a computer the file belongs to
  the owner, unlike on a server, where the values follow; and a value is never lost with the computer that it came from.
  Cost: a stale value stays until he changes it by hand. Source: values.md §6.2, §10.5, `app/internal/envfile`.
- **D-893 The values of a new computer wait an hour at a new place.** A place is the network's operator and the country
  (`request.cf.asn`, `request.cf.country`), where another of the owner's computers was in the last 90 days: the one that
  made the deployment, or one with a yes that is in for an hour and does not wait itself. The hour runs from the yes, and
  Stop ends it, so the next yes starts a whole one. Only the values wait; the router holds the sealed copies, so the other
  computers can go off. Another computer ends the wait with a command in a terminal, and no page can. Each yes for a
  computer is an event on every screen. Why: a phone with its code lets a stranger in, and an hour is enough to press Stop
  on another screen. An address would hold nearly every computer, since home lines and cafés change it. Cost: a stranger
  on a network of the same operator in the same country does not wait, nor does a server that he adds; an owner who sets
  up a computer on a trip waits an hour; a router that somebody took over can leave the hour out. Source:
  <https://developers.cloudflare.com/workers/runtime-apis/request/>.
- **D-894 A managed or shared computer takes nothing by itself.** The computer finds out whether a company manages it or
  another person is an administrator there, and says it in `hello`. The others seal nothing for it until `lunafold
  values bring` ran on it once. Its own files go out as before. Why: whoever administers a computer reads its files, and
  the owner may not think of that when he joins it. Cost: Linux cannot say that a company manages it; what cannot be
  found out counts as neither; the computer's own word is believed, since it opens the bytes anyway. Source: profiles(1),
  `dsregcmd /status` (<https://learn.microsoft.com/entra/identity/devices/troubleshoot-device-dsregcmd>).
- **D-895 An owner's key for each passkey, complete and switched off.** For the day when no computer is on, a passkey's
  `prf` wraps the private half of a key of its own, made at a Face ID that he gives anyway. `ownerKeysMax` is 0 until a
  passkey was tried on real devices, with a page of the app for that. One key for each passkey, so none is ever wrapped
  again for another one, and deleting a passkey ends exactly its key. When it does not open, the page goes back to
  waiting for a computer. Why: the text of `prf` allows its output as a key, but developers report that one synced
  passkey gave different outputs on two devices, and then a key made on the phone is lost on the Mac. Cost: a second
  passkey means a second copy of each file; the part is code that nobody uses yet. Source:
  <https://www.w3.org/TR/webauthn-3/#prf-extension>, <https://developer.apple.com/forums/thread/822523>,
  <https://developer.apple.com/forums/thread/764730>.
- **D-896 An owner's key is named by the nonce of the statement.** The nonce of a yes or a step-up is the SHA-256 of the
  key and 32 bytes of the router, so the passkey signs the key without a new field, and each older reader still takes
  the statement. Each computer checks that and keeps the first key that it saw for a passkey, for good. Why: every
  reader refuses a statement with a field that it does not know (D-542), so a new version for four kinds would lock out
  older computers and servers. Cost: a router that somebody took over needs one touch on a page of its own to name its
  own key for a passkey that has none yet, or to read the output of `prf`, and then has every value; without a touch it
  has none. Source: values.md §11.6.
- **D-897 A computer's page counts projects and names what waits.** Each computer says which names its own files have, and
  the router works out from that what each one lacks. So a name that only one of three computers has comes to the others,
  and one that the owner took out does not come back. A file that a computer left as it was lacks nothing until it has
  another text there. Each project that lacks something has one reason: the computer that has it is off, older or gone, or
  a name came there later, or a file stays there. The words are in values.md §10.6, and they show only where the owner has
  more than one computer. Why: "some values are missing" helps nobody; "3 wait for MacBook-Pro to be on" says what to do;
  and with only the names of the latest edit a name was lost without a word when three computers had made their files
  apart. Cost: the router keeps the names for each computer, as it kept those of the latest edit before (D-540), never a
  value; one row for each file and computer, some 240 rows for a computer that joins 40 projects with two files each, of
  100,000 a day on a free account. Source: values.md §10.5, §10.7,
  <https://developers.cloudflare.com/durable-objects/platform/pricing/>.
- **D-999 Whose edit it is, and since when a computer has a file, hang on no millisecond.** (1) A text that comes again
  with the same names and with a time at most `valuesLookIntervalMs` off is the same edit, also when a computer that got
  the whole text passes it on: the entry stays as it is, with its writer. (2) An edit does not move `at`: from the first
  one on, the writer has a row of its own. (3) A file that stays as it is on its computer keeps its names at the router,
  and `asIs` says why it lacks nothing. (4) A text that was merged is as new as its newest part when the question is
  what it brings to others; to win over another edit it keeps its time from before the copy. Why: a computer works the
  router's clock out anew at each look, so the time of one edit comes out a few milliseconds off. Whether an edit on
  another computer was told as on its way or as a later one, and whether a name that the owner took out came back on a
  new computer, hung on who spoke first. And with three computers, the value that only the first one had went from the
  third one's file when the file of the second one has another hard link. A name that was added elsewhere within 30 s
  after a computer got its file came into that file by way of a third computer that merged it, and one that was added
  later did not. Cost: a second edit within 15 s that changes only a value keeps the time of the first in the list; one
  row more for a file that the owner edits; and a fourth computer that takes a merged text whole has the time from
  before the copy, so by way of it a name that was added within those 30 s can still come into the file. Source:
  values.md §4.2, §10.5; an end to end test that was red once at GitHub, December 27, 2026.

## 90. Projects that a new computer gets ready (2026-12-25)

The rules are in environment.md §11, and the Go constant `ComputerReady` takes all of it away.

- **D-898 A new computer gets the owner's projects ready by itself.** Extends D-880 and D-881. A computer that joins
  installs the Node, Python or Go of each project used in the last `computerProjectDays`, the packages of its lock file
  and, on a Mac, the owner's Homebrew tools, with no question. Never with `sudo` or a password, never a change of a
  shell profile, never an upgrade or a removal of what is there. A computer from before gets nothing installed: it only
  writes its list. `lunafold back --off` ends it, by `getReady: false`. Why: files and conversations alone do not let a
  person go on; the hour of installs after them is what a new computer costs today. Cost: gigabytes and minutes in the
  background of the first day; projects older than that wait for the person's own install; uninstalling Lunafold takes
  the tools it fetched along. Windows waits for its own parts of §3 to §6. Source: environment.md §2 to §6, which do the
  same on a server.
- **D-899 Each computer lists its tools, by name.** The list that each computer keeps in the hub gets three optional
  fields: Homebrew's tools that the owner asked for, the runtimes in his home folder, and the lock files installed. They
  have names, versions and sizes, never a command, and both sides check each form. Homebrew is read from its files at
  its two fixed places. Why: a command in a synced file would be a way for a server to run code on a computer, and a
  name with a fixed form is not. `brew` itself takes seconds and may update itself. Cost: the list depends on where
  Homebrew keeps its receipts, so a change there leaves tools out until Lunafold follows. An older hub and an older
  computer take the longer list as it is. Source: https://docs.brew.sh/Installation, https://docs.brew.sh/Manpage and the
  files of an installed Homebrew.
- **D-900 A lock file counts as installed only when the manager's own record proves it.** npm, pnpm and yarn 1 leave a
  record that can be compared with the lock file. uv leaves none, but says without the network whether its own store has
  each archive by the lock file's sum. environment.md §11.2 has the table. yarn 2 and later, Bun, pip, Poetry and Pipenv
  have nothing that is enough: no proof, no entry, and on the next computer such packages wait for one Enter. Nothing is
  proven by packages that came with the files, or by an install that read a file of a server. Why: a lock file can name
  any address and any script, and one that an agent changed on a server looks like any other. That the owner's computer
  installed exactly these bytes is the one sign that it is not new to him. Cost: an install without the development
  packages, or of one part, gives no entry; Bun's users press Enter once a project; `npm ci --ignore-scripts`, typed
  once, leaves no trace, so those scripts run on the next computer. npm takes an optional package whose script fails
  away again without a word, as npm 10.9.4 does with fsevents when a project has no lock file yet, so one that is
  missing is no reason against the install that wrote the lock file. Source: each manager run in a container of the image
  `node:22.22.1-bookworm`: npm, pnpm 10.34.10, yarn 1.22.22, yarn 4.19, Bun 1.5.0 and uv 0.14.0, with a whole install, a
  partial one and a changed lock file; npm 10.8.2, 10.9.4 and 11.7.0 on a Mac with fsevents 2.3.3.
- **D-901 Nothing that a server wrote decides what comes, or runs, before the owner looked at it.** An install works in a
  copy of the project that nothing but the install writes to, and Lunafold decides by the bytes of that copy
  (environment.md §11.3). They must be those that one of his computers wrote, by the index: it has the writer of each
  version and, new and optional, whose bytes it only passed on (`bytesFrom`, state.md §4.1). The packages alone come
  when that holds for the files that an install reads, without the project's own scripts. The whole install runs when no
  file of the project was changed by a server since. Everything else waits for one Enter, which counts for the bytes
  that were shown. Why: a lock file pins packages and nothing else. A setting of a manager can name a program or another
  registry, a script can call any file, and no list of such names is ever whole; a rule on bytes needs no list. In the
  project's own folder a file could change between the look and the install. Commits have one order, and clocks do not.
  Cost: a project whose own scripts matter and that an agent worked on at a server mostly needs that Enter. An install
  takes a copy of the project's files, without those over `computerCopyFileMaxBytes` and without `.env` values; what its
  scripts change in files that exist stays in the copy; hooks that they put into `.git` come with the owner's next own
  install. A hub or a laptop from before knows no `bytesFrom`, so there a file of a server that the owner renamed counts
  as his. What a package's own script may read on a computer is not limited: it runs as the person, as on his other
  computer. Source: state.md §3 and §10.4, https://docs.npmjs.com/cli/v11/using-npm/config,
  https://pnpm.io/pnpmfile, https://docs.astral.sh/uv/reference/settings/.
- **D-902 One option makes projectenv work on a computer.** `Machine.Computer` says that this is a person's computer,
  which packages may come and in which copy. No second copy of the code. With it no service starts, no
  `.lunafold/setup.sh` runs, each program has a session of its own, the managers keep their own caches, and the command is
  the one that the owner would type. Whole folders then move into the project, each with one rename, so no stop leaves a
  half one, and one that is there makes way only after his Enter. uv comes from its maker's release, with its SHA-256 in
  the code, since only the server image has it. On a Mac the files of a new tool are flushed one by one: `sync` there
  flushes every volume, and nothing can end it while one of them, such as a network drive, does not answer. Why: two
  copies of code that decides what runs would drift apart. Cost: one more branch in five places of that package. A
  project on another disk is copied once more, and there pnpm may ask to make the folder again. uv builds a package that
  lies in the project once more at the next `uv run`. Source: app/internal/projectenv, `man 8 sync` on macOS 27,
  https://github.com/astral-sh/uv/releases/tag/0.14.0.
- **D-903 The last project first, one install at a time, and always room.** The order, the room and the stop are in
  environment.md §11.5. An install needs one and a half times the size it had on the other computer, beside the disk's
  reserve, and is ended when the reserve is reached. All but the project used last run behind what the person does. Why:
  the person goes on with the last project, and a full disk or a busy computer on the first day is worse than a project
  that comes later. Cost: a project that would just fit waits. Source: data.md §5.5.
- **D-904 Lunafold uses Homebrew and never installs it.** Without it there is one line with the command of Homebrew's
  own page; once it is there the rest goes on by itself. Only names of Homebrew's own taps and only apps that are
  copied to `/Applications` come. A cask with a package, one with a script and a tool of another tap get one line with
  their command. So does a tool that would upgrade another one, or that Homebrew would have to build here: a dry run
  before each install says it. A formula whose program he has from elsewhere counts as here, when the program is called
  as the formula is. Why: Homebrew's installer and those casks ask for the Mac's password, which Lunafold never does,
  and another tap is code that nobody at Homebrew read. Cost: some tools need one paste. The versions are today's and
  not those of the other Mac, since Homebrew keeps no old ones. On a Mac whose Homebrew is not updated, more and more
  tools would upgrade another one. Source: https://brew.sh, https://docs.brew.sh/Taps,
  https://docs.brew.sh/Cask-Cookbook, https://docs.brew.sh/Manpage.
- **D-905 The view counts what is made ready, and what waits has one line with one fix.** `lunafold back`, the page and
  `lunafold status` show the tools and "Projects ready 4 of 6". They count for "everything is back" alone. What needs the
  owner is looked at with `lunafold back --look`: it shows what would run, and Enter runs those bytes and no others. "Not
  on this computer" ends the line for good. `RestoreReport.ready` is new and optional; an older hub drops it alone and
  keeps the rest. Why: Enter in `--watch` already opens the last session, and a yes must be for what was seen. Cost: one
  more command to know, named in each line that needs it. A project whose files change all the time is shown again after
  each Enter. Source: state.md §13.8, router/src/control/reports.ts.

## 91. A permission that is removed on a computer goes on the servers (2026-12-23)

Inputs: the agent state sync and the file sync, each with a laptop and a machine on one contract fake. The laptop
allowed `Bash(rm:*)` and a folder and took both back: the machine went on allowing them, at every later sync. So did the
last rule of a file, the rules of a file that was removed, and those of a project that was gone from `~/.claude.json`
(app/internal/agentstate/permissions_test.go). In a project's `.claude/settings.local.json` it went on from the first
"don't ask again" on the machine, since the laptop's edit waited behind the review of that one
(app/internal/sync/rulefiles_sync_test.go). Claude Code's side was read, never run: its documentation of settings and
permissions, and its changelog up to the version that the server image pins.

- **D-906 A machine joins permissions three ways, and what a laptop's settings no longer have goes.** The machine keeps
  what it last took from the laptops (the base). The join is the stored list, then the machine's own entries that are
  not in the base. It holds for `permissions.allow`, `ask`, `deny` and `additionalDirectories` of `settings.json`, and
  for `allowedTools`, `enabledMcpjsonServers` and `disabledMcpjsonServers` of each project of `claude.json`; a list, an
  object or a project that is gone counts as empty. A file that is gone or has no value on the laptop has no rules, and
  one that is no JSON has none that allow: the laptop sends its stored version again without them. Without a base, what
  allows is the stored list alone, and what asks or refuses keeps both. In a project's own settings files, a laptop's
  copy that lacks a rule goes over a machine's version that waits for review, and names the version it had before; the
  machine brings what it has more than that one into the laptop's version, and this waits for review again. Why: D-37
  added both sides up, and a sum never forgets: a rule from the laptop looked like the machine's own one sync later, so
  a permission that the owner took back stayed in force where he does not look. Without a base nobody can tell whose a
  rule is, and asking once more is cheaper than a command that runs unasked. The machine brings its own rules back, not
  the laptop, which never sends what a machine wrote before the owner has seen it (SEC-1). Cost: at the first start of
  this version, and after a stop in the middle of a join, the agent asks once more for what was allowed on the machine
  itself, and a refusal that the laptop took back before that stays there as the machine's own. A rule that both had
  goes with the laptop's. A project's settings file that is deleted on the laptop takes the machine's own rules in it
  along, and a laptop asks the router once for the version before when it edits such a file while one waits. A laptop
  whose settings are not the stored ones takes nothing back (D-391). **Deviation:** D-37 (a plain union), D-392 (a file
  without a value changes nothing), state.md §10.4 (a laptop's edit of a protected file waits behind the review).
  Source: https://code.claude.com/docs/en/permissions (where "don't ask again" is kept; `:*` is ` *`);
  https://code.claude.com/docs/en/settings (a file that is no JSON is not in effect); state.md §10.4, §13.7, §14.1,
  §14.2, §14.6; app/internal/agents/claude/sanitize.go, rulefiles.go; app/internal/agentstate/config_joined.go;
  app/internal/sync/rulefiles.go.
- **D-907 The base is taken away first and written last.** It is one file for each joined file, in the runner's state
  folder, with the version and the content id of the text it holds; it counts only while the device's record names the
  same ones. The order is: remove the base, write the joined file, save the record, write the new base, each on disk
  before the next. Why: with the old base still there, a rule that had just come from the laptop would look like the
  machine's own after a stop in between, and stay when the laptop takes it back; with the new base written first, a rule
  that was just taken back would. With no base in between, both go. Version and content id are for an older version of
  the runner that ran in between: it joins without touching the base, and the old base would then vouch for rules it
  never saw, also when the same text is stored a second time. A file of its own, because the records are saved some
  seconds later, and may be started over (D-394). The agent runs as another user, who cannot enter that folder. When the
  joined file cannot be written, it is written in place, or the machine's file is removed: a full disk keeps no rule
  that was taken back. Cost: one save of the records more for each change of the settings, and a stop within those
  milliseconds costs the machine's own approvals. **Deviation:** none. Source: state.md §5.4, §14.6; machine.md §1.2;
  app/internal/agentstate/config_base.go, store.go `save`, `writeAtomic`.
- **D-908 The agent reads its settings again by itself, and a prompt waits until they are there.** A machine does not
  restart an agent when a rule goes. Before it hands over a prompt, and before it starts an agent for a new session, it
  takes what is stored, for at most `promptSetupWaitMs` (5 s); then the prompt goes on, also when that failed. The files
  that are joined wait for nothing else on their way: the laptop sends them first, beside the upload of a big setup and
  with the flush of a session, and a machine that is copying a big setup takes them in between. Why: Claude Code watches
  its settings files and applies a change of `permissions` to the running session (since 1.0.90; a folder that is taken
  out of `additionalDirectories` is closed at once since 2.1.98), so a restart would only cost time and what was allowed
  for that session. But a machine looks at the setup every `fileSyncDebounceMs`, and a prompt sent right after a removal
  could be faster. A command that runs when the rule goes is not stopped: it had its permission. A limit, because a
  prompt must not hang on a slow answer of the router. Cost: one request to the router for each prompt on a machine, and
  its round trip before the agent starts; Claude Code before 2.1.334 could miss a file that was replaced just as it
  began to watch it, and before 2.1.341 it could write an older state of `settings.json` back, and laptops may bring
  versions from `claudeCodeMinVersion` (2.1.327) on. **Deviation:** none. Source:
  https://code.claude.com/docs/en/settings ("When edits take effect");
  https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md (1.0.90, 2.1.98, 2.1.334, 2.1.341); state.md §6,
  §13.6, §13.7, §14.6; app/internal/runtime/engine/turns.go `runTurn`, create.go.

## 93. The order of a conversation on the page (2026-12-23)

Inputs: the video of an end to end run with the real page, hub, daemon and runner; docs/integration/REPORT.md, which
named the fault first.

- **D-916 A reply stays above the message that came after it, before and after its records are there.** The page puts a
  record of the transcript at the time at which the agent wrote it, among the starts and ends of turns that the same
  device sent. What it showed live of a reply that has ended stays until the records come, for at most
  `webRecordsWaitMs`, and above the next message when that one starts first. Why: a device sends `turn.ended` at once and
  the records about a second later, since it reads them from the agent's file. A message that waits in the queue starts
  in the moment the reply ends. Then the reply vanished from the page and came back below the next message, as if it
  answered that one, and it stood there for good. The time is the record's own (§8.2), and only events of one device are
  compared, since the clocks of two machines differ. Cost: a live text that no record ever names stays up to 30 s
  instead of 2; a record whose device has set its clock back in between stands where it came. A device that sent a turn's
  records before its end would need none of this for new turns; the hub's older events would. Source: stream.md §8.2,
  §8.5, §8.6; router/web/src/state/chatView.ts `inOrder`, timeline.ts `leaveTurn`, sessionController.ts
  `turnBoundaries`.

## 94. The first line of setup (2026-12-24)

Inputs: `npx lunafold` with the package before and after this change, from a stand-in for npm's registry with an empty
npm store, in a clean Ubuntu 24.04 container with npm 10.9, 11.21 and 12.2; wrangler 4.175.0 with all it brings and
without `workerd` and `sharp`; both trees against a stand-in for Cloudflare's API; an install through a stand-in
registry below a path, behind a token, with a certificate of its own, over a slow line, and from one that breaks off,
says no, sends other bytes or goes silent.

- **D-917 The package is one file to load.** It has no `dependencies` and no `npm-shrinkwrap.json`. wrangler stays one
  of its `devDependencies`, for the tests that check setup's Worker config against its schema, and setup installs it
  itself, after its first line, as it does Claude's adapter. `uqr`, the only other one, is bundled into `dist/main.js`,
  with its license beside it. Why: on a computer that never ran it, the first line of `npx lunafold` came after 19 to 24
  s with npm 10, 71 to 96 s with npm 11 and 12 to 14 s with npm 12, and npm showed nothing meanwhile; now it comes after
  0.4 to 1.3 s, and npm's store takes 8 MB in place of 458 to 3,181. The shrinkwrap had to go with the tool: of a
  package that comes from a registry, npm 10 and 11 load all that its shrinkwrap names, what only its own tests need
  too. Of a file they do not, so the first line is measured through a registry. The sign-in needs the tool a while
  later, so most of the load falls into time that passes anyway. The reason against it (D-648) was a company's registry:
  D-919 answers it. Cost: a lockfile for the tool in the package; a failed load shows at the sign-in; npm has to be
  there when setup runs, which `npx` brings; what setup's code takes from npm has to be bundled, with its license; npx
  itself asks the registry for warnings before it starts the package, so a slow registry still holds the first line up.
  **Deviation:** D-648. Source: setup/package.json; config.md §7; architecture.md §4.2;
  https://docs.npmjs.com/cli/v11/configuring-npm/npm-shrinkwrap-json.
- **D-918 Two parts of wrangler stay out.** The package's own `package.json` for it names `workerd` and `sharp` as
  folders beside it and makes them npm `overrides`, so npm writes the lockfile and nobody edits it. The stand-in for
  `workerd` answers with no program, and its version and date. Why: they are the runtime and the pictures of `wrangler
  dev`, which setup never starts. Without them the load is 17 MB in place of 86, the tree 110 MB in place of 309, and
  the install took 2.5 to 5.6 s in place of 7.1 to 8.6. The sign-in's link, `whoami`, `auth token`, `logout`, `deploy`,
  `secret bulk` and `versions` ended alike with both trees and made the same calls. `--omit=optional` is not enough and
  too much: wrangler loads `workerd` at its start and ends when that finds no program, and `deploy` needs esbuild's.
  That one is an optional package too, and when a single request for it fails, npm leaves it out and ends well. So setup
  looks for it before the tree counts as whole, and the second try brings it. Cost: a new wrangler can want more of the
  two, so each new version goes through the same calls (D-921). Source: `workerd` 1.20261210.1 `lib/main.js`
  `generateBinPath`; https://docs.npmjs.com/cli/v11/configuring-npm/package-json#overrides and
  `#optionaldependencies`.
- **D-919 The way to the registry is the owner's, the rest is not.** His registry, proxy, certificates and, for a
  registry that is not npm's own, its sign-in hold for this install, the sign-in also from the project that he stands
  in; no other setting does (config.md §7). Why: the package itself just came that way, so what follows has to come that
  way too, and a company's registry without its sign-in answers 401. A setting such as `omit`, `before` or
  `ignore-scripts=false` could change what is installed, and the token of a public registry is of no use there. npm puts
  his registry in the place of the one in the lockfile, with its path, and the lockfile's hashes hold whatever the
  registry sends. The variables with which Node takes the system's certificates hold too, for npm and for the tool,
  which goes to Cloudflare through the same proxy: a company puts its certificate into the system's store, and without
  them the package came and the tool did not. Cost: npm's file formats are read here by a list of names, so a new npm
  setting for the network has to be added to it; the sign-in line lies in a file of mode 0600 while npm runs. Claude's
  adapter gets the certificates, and else keeps its rule (agents.md §2.1). Source:
  https://docs.npmjs.com/cli/v11/using-npm/config (`registry`, `cafile`, `replace-registry-host`);
  https://docs.npmjs.com/cli/v11/configuring-npm/npmrc; https://nodejs.org/api/cli.html (`--use-system-ca`,
  `NODE_USE_SYSTEM_CA=1`, `SSL_CERT_FILE=file`).
- **D-920 It loads behind the screen, and only for Cloudflare.** It starts as soon as a run knows that it needs
  Cloudflare, and `cloudflareSignIn` waits for it, since every other use comes after that. The person reads "Getting
  Cloudflare's sign-in ready" when it is not there yet, and nothing when it is; "Your browser opens now" comes after it,
  when the browser does. Claude's adapter loads after the tool and Lunafold's program, which the person waits for. npm's
  pauses between its tries are setup's own numbers. While npm waits for the registry and nothing comes, the line names
  the registry after 8 s, and after 60 s setup ends that npm; setup sees it in npm's own log and in its store. When the
  tool cannot be loaded twice, the run stops with one line: what did not work, why, and what helps. A sign-in that a
  killed run left is ended with the tool of this version when it is there; else its folder is only deleted. Why: a tool
  is no news to a person, and without it there is no hub, so going on is of no use; to load 17 MB for a sign-out would
  hold up an uninstall. By itself npm says nothing while it waits, pauses 10 and then 60 s, and gives each connection 5
  minutes without a byte: a network that went away in the middle took 374 s to be named. That limit stays as it is,
  because on a slow line one connection waits longer than a minute while the others load. An install that still comes,
  however slowly, gets 15 minutes. Cost: a sign-in that was left by a run of an older version is not ended at
  Cloudflare; its login is gone from the computer. The second try loads all of it again: npm keeps whole files only, and
  a store that stays would need rules of its own for when it goes. Source: architecture.md §3.5; config.md §4, §7, §9;
  setup/src/run/background.ts; setup/src/steps/cloudflare.ts;
  https://docs.npmjs.com/cli/v11/using-npm/config (`fetch-retry-mintimeout`, `fetch-timeout`).
- **D-921 One version, one place, one command for a new one.** `wranglerVersion` (config.md §9) is the version that
  `router/` deploys with. `npm run lock-wrangler` in `setup/` takes it from `router/package.json` and writes
  `setup/wrangler/`; a test fails while the two, the lockfile, the stand-in and the table differ. On a computer each
  version has a folder of its own, is asked for its version once in each run that needs it, esbuild too, and goes when a
  newer one answers. When a call of it fails, and what it said names neither Cloudflare nor the network, its mark goes:
  the next run installs it again, so "run the same command again" helps against a damaged file too. It is not flushed to
  disk file by file, as the adapter is: on a busy Mac that took 23 to 25 s for its 11,800 files, as long as the install,
  and stood before the sign-in. Why: the hub is built and uploaded with one version, and a second run must not load
  again; two short questions find a missing or cut program before the person signs in, and what they do not touch shows
  at its first use. Cost: 110 MB stay on the computer; after a power loss right behind the install one run can end at
  such a file; a failure that is neither and that a whole tool has too costs one more load of 17 MB. Source: config.md
  §7, §9; setup/src/io/fs.ts `syncTree`; setup/src/io/wrangler.ts.

## 95. A name that looks like a key (2026-12-24)

- **D-923 `npm_publish` is a name.** A `deny` rule for `Bash(npm_publish:*)` reached a server as `[redacted]` and forbade
  nothing there, a project's settings file with such a rule stayed on the computer, and a chat showed
  `[redacted:huggingface_token]` for `hf_hub_download`. The prefixes `sk-`, `npm_`, `pypi-` and `hf_` count only before 20
  characters or more with a digit or a capital letter among them. The makers' own keys have 32 characters at least, and not
  one in ten billion of those has neither. All other prefixes count as before, whatever follows
  them: no ordinary name begins with `sk-ant-` or `glpat-`. Cost: a short key that somebody chose for a program of their
  own, such as `sk-1234`, is found by the name of its variable only. Source: a review of the setup that goes to a server,
  2026-12-24.

## 97. A computer, a server and the values, where they meet (2026-12-24)

Inputs: the review of the three pieces after they were put together, with a run for each rule here.

- **D-940 What was made on behalf of somebody goes with him, and a recovery takes nobody else's place.** (1) A setup
  code goes with the passkey that made it, a yes to a new server with the passkey that gave it until that server has its
  device, an admin's enrollment code with its computer, and the code of a copied server with the server that was copied:
  each in the transaction of the removal. (2) A recovery on a computer that had joined removes the device that it was,
  found by its name, as a new join does. (3) Setup installs a server again, in a recovery or an update, only while the
  hub has the one that its record names by id, or where the owner names one in that recovery. (4) A copy of environment
  values under a computer's own id that it has no record of counts as another computer's. (5) A computer reads a
  server's key on every server that `npx lunafold add` takes: it finds Docker as a sign-in does, and sudo asks on the
  owner's terminal. Why: (1) an owner who deletes the passkey of a lost phone, as the guide says, has shut its finder
  out. A code of ten minutes made a new passkey after that, and a yes let a server in for half an hour. (2) The computer
  stood in the list twice, and its sessions waited for one that nobody could be any more. (3) An admin's code gave a
  server that the owner had removed the name, the token and the files of the one that he has. (4) After a recovery an
  older `.env`, or one made from `.env.example`, replaced the latest values on a server, and no computer gets those
  back. (5) Where sudo wants a password no key could ever be read, and `lunafold doctor` named the command that failed.
  Cost: (1) a code that was made with the lost phone for a new one has to be made again; a code of any other passkey
  stays. (2) Another computer of the same name loses its old device before it joins again, and not then. (3) A server
  that `init` itself installed has no id in the record, and is installed again as before. (4) When the record or the
  answer to a first copy is lost, the computer sends its file again only after its next edit; the copy is the same text
  then in nearly every case. (5) A new computer reads the key once more in its first add of a server that is there.
  Source: auth.md §3, §3.1, §6, §11; values.md §3.3, §4.4; machine.md §6.7; router/src/control/routes-auth.ts
  `endCodesOf`, `recoverDeployment`, adds.ts `passkeyGone`; setup/src/steps/own-machine.ts `serverRemoved`;
  app/internal/runtime/values/computer.go `sendFile`; app/internal/runtime/cli/values_trust.go.
  **Superseded in part by D-620:** a server that the owner names in a recovery is looked at first too.

## 98. What real machines taught (2026-12-24)

Inputs: a rented server with 2 GB of memory, added over the internet, with a restart and two power cuts in its work; a
laptop of 1 TB with 42 GB free.

- **D-941 What git only writes down asks nobody.** `COMMIT_EDITMSG`, `MERGE_MSG`, `SQUASH_MSG`, `MERGE_MODE`,
  `AUTO_MERGE`, `CHERRY_PICK_HEAD`, `REVERT_HEAD` and `REBASE_HEAD` of a `.git` folder are no protected files. Why:
  after every commit that an agent made on a server, the owner's phone said that a protected file waits for an OK. git
  writes these names, ids and texts itself and runs none of them, and whoever can change them can change the commits
  and the branches, which are no protected files either. What can name a program stays protected: the configuration,
  `info/`, and the to-do list of a rebase. So does all that is below `.git/modules/` and `.git/worktrees/`: a folder
  there has hooks of its own, under a name that its repository picks. Cost: a device of an older version still asks.
  Source: state.md §10.4; https://git-scm.com/docs/gitrepository-layout.
- **D-942 A system that started again runs once.** When a device comes back with another `bootId` and its first
  connection had gone silent, the router raises no `duplicate_instance`, and that warning goes when its device is
  removed. Why: after a power cut a server is back within the 30 s in which its old connection still counts, so the
  phone said for seven days that Lunafold runs twice there, also when the server was removed. A real copy is told
  otherwise: its first system still answers (`device.copied`, D-403). Cost: a copy whose first system is cut off at
  that moment is told only once that one is back. Source: modes.md §5.4; router/src/control/ws.ts `deviceHello`.
- **D-943 An empty file gives way without a copy.** When a space is filled from the index again, a local file of 0
  bytes gets the stored text, and no conflict copy is made of it. Why: a power cut leaves such a file wherever a text
  had not reached the disk yet. Seconds after 40 new files and a commit there were 41 of them, and the empty copies
  went to every machine, with a warning that names them as changes of two machines. Cost: a file that somebody emptied
  while the device forgot its records is full again; its text and its versions are all there. Source: state.md §9.
- **D-944 A disk keeps a share free, and never more than 10 GB.** Extends D-491: what stays free of a disk is
  `diskReservePercent` of it, at most `diskReserveMaxBytes`, for all that Lunafold brings there: data, older sessions,
  the tools of a project, npm tools and the workspace on a new computer. Why: a share says nothing about a big disk. A
  laptop of 1 TB with 42 GB free had to keep 139 GB, so it took no session of a server by itself and no npm tool, and
  `npx lunafold join` said that the workspace does not fit. A full disk stops the agent, git and the system, and 10 GB
  are far from that on every system. Of the number of files a share stays, as before. Cost: on a disk of more than
  71 GB data goes further down than before; another program can fill the last 10 GB faster than 150. Source: data.md
  §5.5; app/internal/contract/disk.go.

## 99. A project's setup, where it meets a move, a stop and the owner's yes (2026-12-24)

Inputs: two reviews of a project that is made ready by itself, on the whole tree, with the real hub, daemon and runner.

- **D-966 A message that left in the wait stays the owner's.** A new session needs a file before it can leave (D-789).
  So its agent gets the message and `session/cancel` as soon as the file holds it: the file ends with the agent's own
  note that the reply was stopped. The router keeps the message in its queue. At the next holder it waits for the
  project like any message, and then its agent goes on with what the file has. `continuation.turnId` is the reply that
  first waited with it. Why: the first design ended the agent and left a file in the middle of a turn, and an agent goes
  on with such a file by itself. So a message that the owner had deleted, changed or stopped meanwhile was done all the
  same, in a session that said `idle`, and before the project had its packages; without the id of the first wait the
  message was sent once more after a second move. Cost: a few seconds of a reply that nobody sees; the words of a
  deleted message stand in the agent's file as a stopped one; those of a message that leaves in the wait a second time
  can stand there twice, and are done once; when the runner is killed between the two steps, the file still ends in the
  middle of the turn. Source: environment.md §10.1; handoff.md §11 rules 2 and 7; modes.md §7;
  app/internal/runtime/engine/ready.go `leaveWords`, turns.go `deliver`; router/src/control/sessions/sessions.ts.
- **D-967 What the owner takes out of the queue is gone from the conversation.** A message that waited, left, and is in
  neither the queue nor `currentTurn` is not shown, and the end of a reply that only waited has no line. "Send now" is
  not offered while the message that runs waits for its project. Why: the page showed the deleted message as if it had
  been sent, with nothing after it; and "Send now" stops the running reply, which was the message that waited, so it
  threw that one away and sent nothing earlier. Cost: the events keep the words, and an older page shows them. Source:
  stream.md §8.5; router/web/src/state/chatView.ts, outbox.ts; router/web/src/ui/sessions/SessionScreen.tsx.
- **D-968 In a first copy the owner is asked about the whole project.** A new session in a folder that the agent does
  not trust by itself waits for the newest files as long as they come, not for `handoffSyncStallMs` in all (D-612),
  before the device makes its list. Why: a new server gets a project's files one after the other, and the address of its
  repository late. The yes to half of them did not cover the rest: the first message then ran without its packages, and
  the same question came a second time. Where the agent trusts the folder nothing of that is asked, so the session
  starts early as before and says what it waits for. Cost: on a slow line the owner waits for the question as long as
  for the copy, and the page only says that the session starts there. Source: stream.md §7.6; environment.md §10.4;
  app/internal/runtime/engine/create.go, handoff.go `catchUp`, trust.go `agentTrusts`.

## 100. Any agent, where it meets a move, a stop and a server (2026-12-25)

Inputs: two reviews of sessions with any agent, on the whole tree, with the real hub, daemon and runner.

- **D-980 A new agent starts on the files that the last one left.** `handoverFrom.spaceSeqs` of a `session.create`
  names the newest file versions of the old agent's last release, as a grant's `resumeFrom` does. The device waits for
  them before it starts the new agent, on a computer too, and ends as a move does: after `handoffSyncStallMs` without
  progress the change fails with `sync_timeout`. The time of the change begins again with each `device.status` that says
  the files are still on their way. Why: another agent and another machine picked together started the new agent on the
  computer while the server's last files were still coming. It worked on old files, and what it wrote ended in a
  conflict copy. Cost: such a change takes as long as the move alone. Source: handoff.md §2.2 A2, §13; stream.md §7.6;
  app/internal/runtime/engine/create.go; router/src/control/sessions/conversation.ts `handoverFrom`, `filesCome`.
- **D-981 A message that only waited for its project goes to the next agent.** That holds also when the old agent's
  file has its words, as those of a stopped reply (D-966). A message counts as had when a reply began for it: a
  `turn.started` names it in `promptId`. The page shows the message once, where an agent got it. Why: after a change of
  the agent the first message of a session was gone. The router took the words in the old file for a message that had
  run. Cost: the new agent can read the words twice, first as those of a stopped reply. A message whose reply was cut,
  and whose agent then could not sign in, is not sent again. Source: handoff.md §13; environment.md §10.1;
  router/src/control/sessions/conversation.ts `onlyWaited`; router/web/src/state/earlier.ts.
- **D-982 A sign-in opens on the one computer that can reach the server, or the page says how to do it.** For a server
  that is the computer in `addedBy`. A server of `init` has none: there it is the main computer, whose setup writes down
  the server's id once it is online, at an update too. No other computer is asked. The router waits
  `agentSignInOpenWaitMs` for that computer's word, and a refusal is `409 invalid_state {state: "no_window"}`. The page
  then says that no window opens there. Under the button it shows the command for a server as for a computer. Nobody can
  sign in on a server that is not there: the page says so, and the route answers `machine_unavailable`. Why: with the
  computer that added the server away, the main one was asked, which refused in its own log alone. The page said "Look
  at your MacBook." for 15 seconds, and hid the command that works. The same went for each server of `init`, and for
  a computer whose background program has no screen, as on Linux and Windows. Cost: a tap takes up to 2 seconds more
  where the computer is slow to answer; a window that fails later than that is not told. Changes D-736. Source:
  files-api.md §12.1; stream.md §7.6; app/internal/runtime/daemon/agents.go `ServerOf`;
  router/src/control/agents.ts `openerOf`; setup/src/steps/own-machine.ts `waitOnline`.
- **D-983 Every agent of a server is told the same.** The text is the image's note (environment.md §10.6) with the
  sentence about a graphics card behind it (machine.md §7.12). Claude reads it from its file for the whole machine. Any
  other agent gets it with the first message of each session of its own there, as a block that is marked for the agent,
  and again when it changed. The runner changes only its own sentence in that file. Why: "The agent knows." stood in
  every conversation, and only Claude was told: the others did not know that a new database is empty, that nobody can
  answer a prompt, or that there is a card. Claude lost its note too. The runner took the whole file for the card's
  sentence, so it removed it on each server without a card. ACP has no field for such words, and an agent's own way to
  read them is known for few. Cost: some 400 tokens in each such session; an agent of the list gives its session no title
  on a server, so the owner's first words stand there. Codex gets it once its adapter is switched on. Source:
  environment.md §10.6; app/internal/runtime/runner/gpu.go `tell`; app/internal/agents/basic/session.go `machineNote`.
- **D-984 A server's container is not made again while an added agent is installed there.** `runner quiet` counts the
  install, the first question to an agent and its removal, and an agent that is about to have one of them. An agent that
  waits for its next try after an error does not count, so no broken agent keeps the card away. A sign-in needs nothing
  here: it is a command that is open in the container, and the unit waits for that already. Why: an agent brings some
  hundred megabytes, and the unit cut the download in the middle. It then began again from the start. Cost: on a new
  server the sessions get the card when its agents are installed. Source: machine.md §7.9;
  app/internal/agents/manager/manager.go `Busy`; app/internal/runtime/runner/runner.go `quiet`.
- **D-985 A server keeps the home in which an added agent works.** D-356 holds for each agent. The runner asks no
  agent's files for it: `manager.json` says which added agents have answered on this server without asking for a sign-in
  the last time. Why: with another primary laptop the agents' home moved to that one's path at the next start, unless
  Claude was signed in, and every other agent was signed out then. Where an agent of the list keeps its sign-in is known
  for few. Cost: the home stays also for an agent that needs no sign-in or has a key from Lunafold; it is then not the
  laptop's, which the path tokens handle (D-356). Source: machine.md §1.3; app/internal/agents/manager/manager.go
  `SignedIn`; app/internal/runtime/runner/paths.go `keepHome`.
- **D-986 The router hears of a new session first by the answer to its request.** Until the router took the answer to a
  `session.create`, the device leaves the new session out of the registrations that it sends by itself. The router takes
  the answer also for a session that it heard of before, when nobody has used it and it came from the same device: from
  then on it is the request's, and hidden while a change of agent is not done. Why: when the connection to the hub was
  gone for some seconds while a new agent started, the device named all its sessions first. The router took the new one
  for a session that began there. It stood in the list without a title, nobody knew it as the change's, and the change
  ended each time with "did not answer". Cost: none known. Source: stream.md §5;
  app/internal/runtime/engine/create.go `holdBack`; router/src/control/sessions/device.ts `answers`.

## 101. The end of a conversation (2026-12-25)

- **D-987 A device that is lost right after a reply gets the session once more.** A device stores a conversation first and
  sends its lines after that, and nobody sends them without a lease. When a lease runs out or its device is gone, and the
  copy of the last message did not come, the session is granted once more, also when the hub has a newer conversation. The
  holder looks for the message, finds it, has nothing to do, and sends the rest. Why: a server that was killed in that
  moment left the session idle. The page showed the owner's message and no answer to it until the next message came.
  Cost: the agent starts once more after such a loss, without a request to its model. After a release nothing changes: it
  comes after the lines. A reply that was cut after the message needs no look of its own. Changes D-604. Source: modes.md
  §7; router/src/control/sessions/sessions.ts `expire`.

## 102. A move that is told twice (2026-12-25)

- **D-988 A device follows a move of a big file once.** When the version is at its new path already, a `data.changed` with
  `from` renames nothing. The device says `data.hold`, as after each move, and what is at the old path goes only by a
  word of its own. Why: the router repeats a move while a program uses the copy. The last of these words could come
  after the move was done and a new version, with the same bytes, had come to the old path. The device then took that one
  away, and the router went on believing that it was there. Cost: none known. Source: data-moves.md §3.6;
  app/internal/data/disk/place.go `take`.

## 103. One place for each part (2026-12-25)

Nothing changes for a person, and no message changes: protocol v1 stays as it is.

- **D-989 The number of a host piece is its place in the order.** 10 is power, 20 the graphics card, 30 admin rights, 40
  what Codex's own sandbox needs. A number is given once and never again. 30 and 40 are files that do nothing yet. Why:
  the pieces run one after the other, and for a line that two of them say the first one counts. So the order is a rule
  and no accident of names, and a new piece changes no list of files. Cost: root starts two scripts more at each
  install, which end at once. Source: machine.md §6.9; deploy/host/.
- **D-990 A container has one security option of each kind.** The first piece that names `seccomp`, `apparmor` or
  `label` decides, as with a key of `machine.env`; what a later one says of that kind is left out without a word. Why:
  Docker takes several `seccomp` or `apparmor` options and uses the last of each, so the piece with the higher number
  would take away what an earlier one needs. Two pieces that both say what they need are no mistake, so nobody reads
  about it. Cost: a piece cannot make stricter what an earlier one opened. Source: machine.md §6.9; deploy/install.sh
  `lf_piece_line`; https://github.com/moby/moby/blob/master/daemon/daemon_unix.go `parseSecurityOpt`.
- **D-991 What every `docker run` of the container has in common stands once in install.sh.** Its volumes, limits and log
  settings come from one function, for the first start and for root's `again`. Why: the two lists had to be the same
  and were written twice; a volume that is missing in one of them would lose what an agent keeps there the next time
  that root makes the container again. Cost: compose.yaml still says the same in its own form, and tests compare them.
  Source: machine.md §6, §6.9; deploy/install.sh `lf_run_options`.
- **D-992 On a device, one table says what else happens at a moment of a session.** The engine calls the parts of
  `parts.go` at the moments of handoff.md §2.4, in the order of that table, never under the lock of a session or of the
  engine. All ways to cancel an agent's reply go through one function. Why: a release, a prompt and the end of a reply
  are long functions whose order keeps two agents apart; each further part in the middle of them makes that order harder
  to see. So a moment inside a release, and the cancel, have their one place for a single part too. A part can take a
  while, so what a person does meanwhile still counts: a Stop before the agent has the message, a move before the session
  has arrived. Cost: who reads such a function has to look into the table for the rest. Source: handoff.md §2.1, §2.2,
  §2.4; app/internal/runtime/engine/.
- **D-993 On the router, the same for a session's record.** The parts of `parts.ts` say whether a device may have the
  session, add optional fields to its summary and its grant, and name when they need the alarm. They run inside the
  router's one step: none of them awaits, and none throws, since a route takes nothing back of what it changed before.
  The added fields are kept with the state that was worked out last, so an answer that did not change writes no row and
  tells no viewer. Why: as D-992; whether a session may go to a device was asked in three places. Cost: the order
  decides which reason a page shows when two parts say no. Source: handoff.md §2.4; modes.md §4;
  router/src/control/sessions/.
- **D-995 The router keeps 64 capabilities of a device, not 16.** `deviceCapabilitiesMax`. A device names `setup_sync`
  first, and a new one last. Why: the router kept the first 16 of a `hello` and dropped the rest without a word. A Mac
  says 10 today and the parts that are on their way bring it to 17, so the last one would have stopped to work with no
  error anywhere. A router from before this keeps the first 16 as ever, so what is new there does not start, and what
  works today goes on. Cost: none. Source: stream.md §5; router/src/control/ws.ts.

## 104. A command on another machine (2026-12-26)

A computer's agent, or the owner in a terminal, starts a command on another of his machines (jobs.md §13, §14). The numbers of
the group `starts` in config.md §9 are proposals: nobody measured them on real machines yet.

- **D-1010 The caller makes the id, and the target writes the start down before it says yes.** A target never starts one
  id twice, and a start that was being made when the program died is not made again: it says that nobody knows. Why: an
  answer can get lost at every step, and a training that runs twice spoils its own checkpoints. So the only safe question
  after a lost answer is the same one again. A stop counts by the same rule: only when the disk has it, or has no note of
  the start any more, since the next program would begin what the disk still says. A command of which nobody knew, and
  that begins late, loses the end that was none. Cost: a crash in one short moment leaves a start that a person has to
  repeat. Source: jobs.md §13.3, §13.5, §13.6; https://pubs.opengroup.org/onlinepubs/9799919799/functions/fsync.html.
- **D-1011 A `200` is the target's own word, an error is the router's.** Once one try of an id ended without a clear
  answer, only the first counts. A target that refuses answers with an `ack`. Why: "gpu-box is offline" after a lost
  answer does not say that the first try did not arrive, and "nothing was started" would then be false. A device's `error`
  becomes `unavailable`, whatever its code was. So `over` without a word of the job, and a machine that was removed
  meanwhile, mean "not known" too. Cost: two places say why a start did not happen, and sometimes nobody can say it.
  Source: jobs.md §13.2; files-api.md §12.2.
- **D-1012 The router stores no command, and nothing waits in it.** It asks once, on an open connection. A machine that is
  not there is refused at once. Why: a command can hold what nobody should keep, and a start that comes an hour later,
  when the machine wakes, is one that nobody expects any more. The same holds on the way: a start that lay in the
  connection of a computer that slept is not taken. And a start waits for nobody who was not asked: a big file that only a
  third computer has, with no way to this machine, is told, in the output too, and never waited for. Cost: who wants a
  machine that sleeps has to wake it and ask again, and a command can miss such a file. Source: jobs.md §13.1, §13.2,
  §13.4.
- **D-1013 A computer runs a command of another one without a question of its own.** The agent on the caller asks before
  its tool, and a typed command is the yes of whoever typed it, also of an agent that works without questions. On a server
  the project's packages and its `setup.sh` run first, by the same yes. `runJobs` in the target's own file turns it off,
  and no message changes that. It is off by itself on a computer that a company manages or that another person
  administers. Why: who holds a linked computer changes the files, git hooks and agent settings of the others already; a
  second question at a machine where nobody sits would only stop the work. Cost: a hub in the wrong hands, a stolen device
  token, or an admin token, which can make one, can run commands on the owner's computers. A start that the caller signs
  would close the first of the three and is not built. Source: auth.md §12; config.md §1; environment.md §10.4.
- **D-1014 A start waits until the folder is ready, and its one clock measures movement and not age.** It ends when
  nothing moved for `runWaitMaxMs`, at a new start of the system, and on a server that is told to stop. Only what this
  project waits for counts as movement: with the whole workspace a person at work in another project kept a forgotten
  start alive for ever. "Nothing can come" ends a start only after `runNoWayMs`, since a device that just came has not
  said yet whom it reaches. A file of the project that could not be written here ends it too, with its name: the command
  would use yesterday's. Why: 28 GB can take two days over a free router and are worth the wait, but a training that
  begins by itself two days after everybody forgot it is not. Cost: a start whose data trickles can wait for long, and one
  file with wrong rights stops all commands of its project there. Source: jobs.md §13.4, §13.6; state.md §8.1.
- **D-1015 A start on a computer installs nothing.** It waits for an install that runs, and says what is missing. On a
  computer that gets projects ready it is a use of its project like any other, so an install that may come there comes first.
  Why: a computer is the owner's own place, and many have a conda environment beside a `requirements.txt` that nobody
  installs; a refusal, or an install into it, would be wrong there. Cost: the command can fail for a missing package, which the
  first look tells within seconds. Source: jobs.md §13.4; environment.md §10, §11.5.
- **D-1016 `run` carries the mark that makes Claude Code ask before every call.** `"anthropic/requiresUserInteraction":
  true` in the tool's `_meta`, beside `destructiveHint` and `openWorldHint`. No other tool has it. Lunafold's entry goes
  only into the settings of an agent that a person saw ask. Why: Claude Code can work in a mode in which nobody is asked
  before a tool, and this command runs outside of every sandbox, on another machine. Its maker made the mark for a tool
  whose question is the point of it: it holds in every mode and against a rule that allows the tool. The tool takes only
  the whole name of a machine, so that the question names the one that is meant. Cost: no "do not ask again", so ten
  starts are ten questions, and a run of Claude Code without a person cannot start anything with the tool. That does not
  hold for `lunafold run` in an agent's shell: only the agent's own rule for shell commands asks there. A client that does
  not know the mark ignores it. Source: https://code.claude.com/docs/en/mcp ("Require approval for a specific tool").
- **D-1017 The tools speak the revisions of MCP with `initialize`.** `server/discover` of the revision 2026-07-28 is answered with
  "Method not found". Why: the specification lets a client of both kinds ask `server/discover` first over stdio and fall back to
  `initialize` on such an error, and the clients that we read do that or begin with `initialize`. Cost: a client that speaks
  only the new revision gets no tools; none is known. Source:
  https://modelcontextprotocol.io/specification/2026-07-28/basic/versioning; https://github.com/openai/codex
  (`codex-rs/rmcp-client`); https://github.com/modelcontextprotocol/typescript-sdk (`src/types.ts` of 1.x).
- **D-1018 Two computers pass big files through the router's tunnel, live.** It is the data pipe with its own proof, and the
  router keeps none of it. Why: a data folder that git ignores never left its computer, so a training on the desktop had no
  data and its checkpoint stayed there. The hub's free storage is too small for either. Cost: both computers have to be on
  at once, every byte crosses the internet even between two machines on one desk, and a free router passes on about 14 GB a
  day. Source: data-moves.md §5.8; stream.md §12.2, §12.5; https://developers.cloudflare.com/durable-objects/platform/limits/.
- **D-1019 That way has a direction, and a start opens it.** A project's data goes to the device that runs a command of
  it, and what that device made goes to the computer that asked, once nothing works there any more. Everything else
  between two computers stays where it is. Why: a computer wants every big file of its workspaces, so an open way would
  copy the desktop's 300 GB of data sets to each laptop. A start that the device refuses opens nothing: the router takes
  back what it wrote for it. Data that a server deleted there earlier comes again for a new start, when another device
  still has it; what it made and deleted itself stays away, such as old checkpoints. Whether something is a result is the
  age of the file and not the moment in which the router heard of it: an old checkpoint that is looked at late is none.
  Cost: a third computer does not get the results by itself. Source: data-moves.md §4.1, §5.1, §5.8, §8.1.
- **D-1020 A conflict copy that a job made comes home like any result.** Every other one stays on its device until somebody
  asks. Why: two machines can write `results/same.txt` in the same minute. The first one that the router hears of has the name,
  and the second would otherwise lie on a server where nobody looks. Cost: two files where the person expects one. Source:
  data-moves.md §5.1, §8.1; data.md §5.4.
- **D-1021 "The results are in your folder" needs three proofs.** `endSeq` of the target, the same commit applied here,
  and nothing in `GET /v1/data/missing`. `endSeq` is written only after everything that was changed up to the job's end
  was told to the router, big files too. The sentence always names its limit: what git ignores outside of the folders for
  results stays there. And files that never go, since nobody can read them there or their name does not sync, do not hold
  it back: the job has the note `left`, and that is said with it. Why: the sentence makes a person turn the machine off,
  and nearly every build writes into a `dist/` or `target/` that git ignores. A big file counts only two minutes after its
  last change, so a job that writes a checkpoint and ends would else look finished before anybody knew of the file. Cost:
  the sentence comes some minutes after the end, with one more behind it after every job. Source: jobs.md §13.9, §14.5;
  data.md §2.1, §2.4.
- **D-1022 The caller sends only when its own big files are known.** The flush names those that changed a moment ago, and
  the start waits for them. Why: the target would find nothing missing and train on the older file. A log that never rests
  is no reason to wait: only an input folder and a big file by itself hold a start up. A large ordinary file on its way to
  the hub is waited for like a big one. When the file sync made a conflict copy of a file of this computer, because
  another machine was first, the next start is refused once with both names: the command would run the other version.
  Cost: a start right after a download waits about two minutes more. Source: config.md §3; jobs.md §14.3.
- **D-1023 On a computer the command gets the environment of the owner's shell, asked once and kept in memory.** Why: the
  daemon has the `PATH` of setup time, without conda, nvm or `CUDA_HOME`, and "python: not found" is no way to train a
  model. The shell has to be interactive: Ubuntu's `.bashrc` returns at once in one that is not, and conda and nvm write
  behind that line. What looks like a secret in that environment is masked in every output, since an output goes to the
  router and to an agent. Cost: a start file that never ends costs `runShellEnvMs` once and gives the plain environment,
  which the output says. Source: config.md §7; jobs.md §6; https://www.gnu.org/software/bash/manual/bash.html (Bash
  Startup Files).
- **D-1024 One capability for each thing, and the system only chooses words.** `job_start` says that a device takes
  commands, `data_relay` that a computer passes big files on. Neither the router nor the tools ask for macOS, Linux or
  Windows. Why: a Windows PC takes none today, and on the day when it does, only its own `hello` changes. `job_start` is
  said only beside `data`: a device that cannot tell which data it lacks would start a command without it. The words of a
  person stay apart in the same way: `lunafold stop` ends a command by its id and turns a server off by its name, and
  without a word it does nothing, since it would turn off the only server. Cost: one more word to type for who has one
  server. Source: stream.md §5; jobs.md §13.1, §14.6; files-api.md §13.

## 108. The first screen of a workspace (2026-12-26)

The web app without sessions of our own (`agentSessions` absent, D-1081): what there is, whether all of it is level, and
what waits for the owner. It has one root, `#/`, and no tabs and no side list.

- **D-1060 The page has two sides, and one line at its root chooses.** With `agentSessions` it is the page with its shell,
  Home, sessions and agents as it was. Without it, it is the workspace: the first screen, the projects, the machines, the
  files, the hub and the settings. Screens that both need are the same code. The side with sessions is a download of its
  own with everything that only it starts (the taps that are sent again, the rings), so a page without them loads and
  runs none of it. Why: a test of the field in every screen would be forgotten in one of them, and the first screen has
  to be there fast on a phone. Each side has its own size limit in `check-build.mjs`: 170 KB for the workspace's first
  screen, and 266.4 KB for the heaviest ordinary one of the other side, which measured 246.3 KB as one start-up and 263.7
  KB as two. Cost: an address of the other side shows the first screen; the page with sessions starts one request later.
  Source: files-api.md §14.1; router/web/src/ui/App.tsx; router/web/scripts/check-build.mjs.
- **D-1061 The browser remembers which side it showed.** One entry in `localStorage`, written with each status: `on`, or
  no entry. It is read before anything is drawn, so nobody sees the other side for a moment, and a browser that knows
  nothing shows the workspace. A status that says otherwise turns the page in place, without a reload, and drops what
  was only the other side's. The entry says nothing about the owner and stays after a sign-out. Why not the copy of last
  time (D-412): that ends with the session, after seven days and with each new version, and the side would be guessed
  again. Cost: the first visit after a change of the switch draws one side and then the other. Source: files-api.md
  §14.1; router/web/src/state/app.ts.
- **D-1062 Without sessions the page asks for the status alone.** The projects come with `projects.changed`, and the
  `sessions.changed` with `done` says that all of them are there. The page never sends `GET /v1/sessions`, keeps no
  session that a message has, and says "no project" only when the list of each linked folder is there. Why: a hub without
  sessions refuses them, and a page that waited for their answer would never have loaded. Cost: none. Source: stream.md
  §6; router/web/src/ui/projects/known.ts.
- **D-1063 "Everything is up to date" is said only when the page knows it.** One place makes the one sentence under the
  title, from the status and the lists of big files, and the first rule that fits wins. It says nothing while an answer
  is on its way or did not come: without the live connection, with a status whose `serverTime` is before that of
  `welcome`, without the list of big files of each linked folder (a hub that has no such route has none), and while a
  machine that is on has not said `in_sync` or git holds a lock there. Else it says the worst there is. First what needs
  a person: a linked folder that is missing or too big, a full disk, a delete or a change that the hub holds (from
  `guards`, not from the machine's report), files that are only on one machine, what may not be read, changes that a
  machine could not write, a file that waits for a yes, syncing that stopped. Then what goes on by itself: files that
  are only on a machine that is away, files that wait for the hub, what moves, a pause. Then a machine without a
  connection that has a job without an end, since what that job writes is only there. Then big files: one that is on its
  way to a machine, one that only one machine has, one that a machine that is on lacks. "Everything else is up to date."
  stands with one of these only while it is true of all the others. A machine that is away and only lacks changes is
  normal and no news. Its count is that of its last report, however old: only somebody at that machine can make it
  wrong. Why: a person closes a laptop on this sentence, so it may be missing and never be false. Cost: a hub that was
  started again while no machine is connected has only the reports that it stored, which can be older than the last ones
  by `deviceReportSaveIntervalMs`: it can call all of it up to date although a machine had said more. After a yes to a
  delete, a machine that is away still counts those files in its last report, and one that was closed between an upload
  and its next report counts what went up: both are said to be only there until it is on again. An agent at work on a
  computer without a net is not seen, only a job is. News of big files come at most every `dataProgressMs`. A status
  that the hub began before a new connection and sent on it counts as an older one, so the sentence comes with the next.
  All that makes the sentence is a download of its own, for the size of the start (D-1060): while that is lost, nothing
  is said. Source: files-api.md §12, D-682; data-moves.md §7; router/web/src/state/upToDate.ts;
  router/web/src/ui/dashboard/line.ts, bigLine.ts.
- **D-1064 A project says where its files are, by the hub's word alone.** One computer and no server: its name. Else "All
  computers", then the servers, two by name and the rest as a number. A hub that names no servers for a project gives each
  server the whole folder, so all of them are named; only a hub that names them can say that a server has none, and the
  page says it only when the list of every linked folder is here. Why: a guess from the jobs or the sessions would be
  wrong on the day a server is new. Cost: the hub does not say which computer has a project, so one that was made while
  another computer was off is said to be on all computers until that one is on. Source: state.md §13, §17;
  router/web/src/state/places.ts; router/web/src/ui/projects/known.ts.
- **D-1065 The lists of the first screen stand still.** What stands above them, the sentence, what needs a yes and the
  jobs, comes with more than one answer. So the copy of last time (D-412) also keeps the width of the window, how high
  the first two were, in pixels, and how many jobs there were, and nothing of what any of them said. The heights count
  only within bounds and in a window of the same width. Until the answer is whole, the sentence keeps its height, one
  quiet shape has the room of what needs a yes, and each job has a quiet line, three at most. Without a copy there are
  shapes under the title, and then all of it comes at once. The answer is whole when the status is here, the sentence is
  known, the files with two versions are counted, and the cards and the jobs that show have their download and their
  names. After `webSlowAfterMs` the page shows what it has. While the hub cannot be reached nothing has a shape in its
  place, and what is known stands there. Why: a list that moves under a finger opens the wrong project. Cost: a first
  visit shows its lists one or two answers later, and in a window of another width they move once. Source:
  router/web/src/state/remember.ts; router/web/src/ui/dashboard/Dashboard.tsx.
- **D-1066 Without sessions a machine's state has one word, and "Off" is said only by its power.** The first screen,
  the list of machines and the page of one take it from one function. A machine with a connection is "On", and a
  computer that sleeps is "Asleep". "Off" is a server whose power says so. One that was here and has no connection is
  "Offline", also when its power says that it runs. One that never connected is "Not connected" as a server and "Not
  seen yet" as a computer; of that computer the first screen says nothing. A server that was let in and is not there
  yet has the word of its add (auth.md §3.1): "Getting ready", or "Stopped before it was ready". The list and the page
  add since when. Starting, stopping, what failed and a word about its files stay as they were. Why: the same server
  was "Off" on one screen and offline on the next, and a person who reads "Off" of one that runs goes and starts it, or
  believes that it costs nothing. Cost: a server without a power of its own that somebody switched off is "Offline".
  With sessions the words stay as they were, "Ready" too. Source: power.md §14; router/web/src/state/words.ts.
- **D-1067 One visit keeps the page, and a download that got lost is asked for again.** When the service worker takes
  over on a first visit, the page asks once more for the files that it has loaded by then, so that it opens without a
  net after that one visit. A part of the page whose download failed is tried once more after 2 s before it counts as
  a fault. In the page's build an `import()` waits for all files of its part: Safari never asks again for a lost file
  that a part imports, and that part stayed dead until the page was loaded anew. The downloads for the next taps wait
  until the first screen stands, on another screen for the hub's answer, and no longer than `webSlowAfterMs`: sooner
  they take the line from what a first visit waits for. Cost: a first visit asks for its files twice, the second time
  from the browser's own cache (a private window of Safari has none: 208 requests for 135 files). A part that cannot
  come says so 2 s later. The build changes two places of Vite's own helper, and stops with a clear error when Vite
  changes them. Source: router/web/scripts/files-first.ts; router/web/src/ui/shell/part.tsx;
  router/web/src/ui/shell/WorkspaceShell.tsx; router/web/src/main.tsx; measured in Playwright's Chromium and WebKit.

## 109. Other tools on a synced folder (2026-12-26)

Many tools for agents make git worktrees of their own, and lost work on a folder that two computers sync. Nothing here
is a setting, and no message or code is new: a warning gets one more optional detail.

So did the apps that keep a SQLite file in the project. Another warning gets one more optional detail.

- **D-1070 What git keeps about a worktree goes only where the files of the worktree go.** The entry
  `.git/worktrees/<name>/` of a worktree outside the synced spaces, or in a folder that a rule leaves out, stays on its
  device. Why: the entry names the folder by its path, which leads nowhere on another device. One `git worktree prune`
  there took the entry away, and the agent here stood in a folder that was no repository any more; `git worktree repair`
  does not bring it back. Two worktrees with one name on two devices became one. Rejected: git's own `locked` in the
  entry elsewhere, which stops `prune` but not the two with one name; and leaving out all entries, which breaks the
  worktrees inside the folder. Cost: `git worktree list` elsewhere does not show it, and files that are not committed
  there stay there, as before. The stored copy of a file that is only staged in it can go when `git gc` ran on two
  computers; `git hash-object -w <file>` brings it back while the file is still as it was staged. A worktree inside the
  project that has another path here is known here by its record alone: when the project gets another name here, its
  entry does not come along, and `git worktree add` with its branch makes it again; without a branch the entry stays,
  and the old folder comes back for it. A repository in git's reftable format has no file for each ref, so none of these
  rules holds there, and its entries sync. Source: state.md §12.1; app/internal/sync/worktree.go;
  https://git-scm.com/docs/git-worktree; https://git-scm.com/docs/gitrepository-layout.
- **D-1071 A worktree whose branch another device takes goes on, on a branch of its own.** Why: with D-1070 git
  elsewhere no longer refuses the branch, and a worktree that stays on a branch that moved shows the other device's work
  as undone; its next commit undoes it. A real branch and not a bare commit: `git push` has a name to send, and git
  keeps the commits when the worktree is removed. A mere look counts too, since the `HEAD` of the main folder syncs and
  two folders here would stand on one branch. Whether it was done in this very worktree is told by who wrote it, not by
  git's log: the log came a commit later, an idle computer took the agent's branch away in between, and a repository can
  have none. Cost: somebody who only opens an agent's branch on another computer gives the agent's worktree a new
  branch, and the two have to be merged; a commit made in the second in which somebody opens its branch elsewhere stands
  beside that branch; one request before a move of a branch that a linked worktree is on. Source: state.md §12.3;
  app/internal/sync/worktree_branch.go; https://git-scm.com/docs/git-switch (`--ignore-other-worktrees`).
- **D-1072 A commit without a branch gets a name.** `refs/lunafold/worktrees/<deviceId>/<name>` while the worktree is
  there and has no branch. Why: some tools make their worktrees with a detached `HEAD`. With D-1070 nothing elsewhere
  names their commit, and `git gc` there deleted it for every device. Cost: `git log --all` shows it and `git push
  --mirror` sends it; the refs of a device that left stay; a commit that was amended or set back in such a worktree is
  named only in the worktree's own log, which stays on its device. `git gc` elsewhere deletes it for both, after git's
  two weeks, or at once with `--prune=now`. Source: state.md §12.3; app/internal/sync/worktree_branch.go;
  https://git-scm.com/docs/git-gc.
- **D-1073 Nothing is written into a repository that another device deleted.** The version of the `.git` folder at the
  router tells: only a new folder gets a new version, and the `.git` of a clone that took the place of a deleted one is
  a new folder (state.md §4.1). Why: a branch written after the delete makes the repository again on every device, and
  in a fresh clone it names a commit that is not there, so `git fetch` and `git gc` fail. An entry whose repository was
  renamed elsewhere goes to the newest `.git` folder here that has the commits of its worktree, and its branch: nothing
  else says where a project went, since a rename goes up as a new folder in many commits. Cost: one request to the
  router before a worktree gets its new branch, which is rare; the worktree of a deleted project keeps its files and is
  no repository any more, as with git alone; for ten minutes after a new clone took the place, a worktree of it gets no
  name and no new branch. `git worktree repair` is needed once after a project was renamed elsewhere, as with git alone.
  A project that was deleted by mistake and put back, beside a second clone with the same commits: a worktree without a
  branch belongs to the second clone then, and `git worktree repair <its folder>` there connects it. Source: state.md
  §4.1, §12.3; router/src/control/files/commit.ts `ensureParent`; app/internal/sync/worktree.go.
- **D-1074 A database and its `-wal` are one thing, and `-shm` and `-journal` never travel.** One commit, one version,
  one order on the disk. Why: as three files with a time of their own they met in mixtures that never existed on any
  computer: SQLite read "malformed", or an old `-wal` was played into a new database. Leaving the `-wal` out is no way:
  an app that is stopped with Ctrl-C leaves all its rows there. A `-wal` is old when its database had the same version
  with other content: a restore writes the database alone. One that a person restored, moved or uploaded by itself never
  came with a database, so it belongs to the one that is there; to take it for old deleted its rows everywhere. An old
  one goes from the router at once, since a folder that is renamed later gives both one version. Beside a database that
  a rule leaves out its parts stay home too: many `.gitignore` files name only the database, and the `-wal` of one
  computer beside the database of another replaced its rows. Cost: a change of one of the two sends both; when a folder
  is renamed before a computer has looked, the old `-wal` still counts. Source: state.md §8.3;
  app/internal/sync/sqlite.go, sqlite_land.go; https://www.sqlite.org/wal.html; https://www.sqlite.org/walformat.html;
  https://www.sqlite.org/tempfiles.html.
- **D-1075 SQLite's own locks say that a database is in use, and a delete of it waits no longer than a version.** Why
  the locks: the answer takes microseconds, is right for an app that is open and idle in WAL mode, and is gone the
  moment a program is killed. They work between containers on one Linux. An app without WAL that is idle holds none, so
  before a replacement the system is asked who has the file open. The system is asked first and the locks last: the look
  takes up to a second, and a program that opened the database meanwhile was not seen. Why the delete: an ordinary close
  elsewhere is a new database and a delete of its `-wal`. A delete that waits for ever would hold AppliedSeq for as long
  as an app is open here, and a job on another machine waits for that. The pause between two tries grows for the
  database, not for one version of it: with an app that opens and closes it all day, each new version began the tries
  again. While a version waits, the change of this device waits too, since the router would refuse it. Cost: an app that
  is open all day does not send its database meanwhile; the warning says it, and a computer that is lost takes these
  rows along. A program that another user runs is not seen when it has no lock. On Windows nobody is asked but the file
  itself. A project that is renamed while a program has a database in it open leaves that file at the old place until
  the program closes it. A program without a lock in another container is not seen, and on a Mac the locks of a program
  in Docker Desktop do not show. Source: state.md §8.1, §8.3; https://github.com/sqlite/sqlite/blob/master/src/os_unix.c
  `UNIX_SHM_DMS`, https://github.com/sqlite/sqlite/blob/master/src/os.h `PENDING_BYTE`; app/internal/data/inuse/.
- **D-1076 Both sides changed a database: both stay, each as a whole.** The copy has the name of the database, and its
  `-wal` that name with `-wal`. Why: SQLite finds a `-wal` only by the name of its database, so a copy of a `-wal`
  alone, or one with the mark behind `-wal`, was rows that nobody could open. The copy is made right before the other
  version takes the place: made before the download, it left an app without its database for as long as that took. Cost:
  the rows of two copies are not put together; a person has to do that. Source: state.md §8, §8.3.
- **D-1077 The folder of a database server stays on its device, where the files sync carries it.** Why: a server writes
  many files that only fit together, and a copy of them while it runs is torn. Told by files that only a server makes,
  never by the name of a folder, and never by files that git tracks: a repository can hold such a folder as test data,
  and left out it would count as deleted elsewhere. Never the linked folder or one with a `.git`, so no project
  vanishes. For Redis only `appendonlydir`, since its parent is often the project itself. `contract.IsDatabaseFolder` is
  the rule of big files, which also names that parent. Cost: such a database does not come along to another computer;
  `Syncer.Unsent` names the folder, so that nobody finds that out too late. Source: state.md §8.3; data-moves.md §11;
  https://www.postgresql.org/docs/current/storage-file-layout.html;
  https://redis.io/docs/latest/operate/oss_and_stack/management/persistence/.
- **D-1078 Short-lived files of git and other tools in `.git` do not travel.** Four patterns: git's folder for objects
  that are not checked yet, and three files of tools that live for a second. Why: each made a commit and a delete for
  nothing. Not `objects/pack/.tmp-<pid>-pack-*`, git's working name for a pack that is done: when two of git's
  background repacks run at once, or one is stopped, git goes on with the pack under that name and deletes the loose
  objects that are in it. Cost: such a pack goes up twice, under both names, when a look falls between the two; its
  content is stored once. Git's list of its packs (`multi-pack-index`) stays home for good: with a list that names a
  pack which another device deleted, git says `bad object` for objects that are there. Cost: each git makes its own.
  Source: state.md §12.1; https://github.com/git/git/blob/master/tmp-objdir.c;
  https://github.com/git/git/blob/master/builtin/repack.c; app/internal/sync/ignore.go.

## 110. One switch for sessions of our own (2026-12-25)

A session of our own is one that Lunafold starts and shows itself, as against an agent that a person runs in his own
window. D-1080 and D-1081 are the switch, D-1082 to D-1092 what is different while it is off.

- **D-1080 One variable says whether there are sessions of our own, and each program reads its own.**
  `LUNAFOLD_SESSIONS=on` turns them on; any other value, or none, means off. The router, the program (daemon, runner and
  commands) and setup each read it once, from their own environment. It is for tests: no setting, screen, command or
  route. With `on`, setup also writes it into the hub that it deploys, and a deploy without it takes it away again; it
  writes it nowhere else. In the Go packages the field is `BackgroundOnly`, and its zero value means that sessions are
  on: only the command line and its wiring turn a missing variable into off. Why not one word of the hub for all: the
  capabilities in `hello`, the adapter, the install of an agent and its sign-in all come before the first `welcome`; a
  start without a net has no `welcome` at all; and a hub in the wrong hands could switch agents on. Why setup writes it:
  a test that sets a hub up as a person does runs the hub that setup uploaded, and nothing else could tell that hub.
  Cost: a hub and a program can disagree. A daemon that the system starts has no variable of a person's shell, so it is
  off also after a setup with `on`; a test that needs it on puts it into that daemon's environment itself. Source:
  config.md §3 and §4; stream.md §5; machine.md §1.4, §1.7; setup/test/clean/inside.ts `upload`.
- **D-1081 The status says it in one field, and absent means off.** `DeploymentStatus.agentSessions` is `true` or not
  there, in `GET /v1/status` and in `status.changed`. Why: a page needs one word to know which screens it has, and
  `sessions` is taken by the counts. Off by absence means that a router from before the field, which says nothing, is
  read as off, and a reader needs no third case. The name says nothing of one agent, since it is about all of them.
  Cost: a page beside such a router shows no sessions although that router runs them. Source: files-api.md §14.1;
  README.md §2.
- **D-1082 While off, the router refuses by a list, and what stands in no list is refused.** Every route and every
  message has its place in one of two lists: refused, or stays as it is. The answer is `403 forbidden` with
  `details.reason: "sessions_off"`, given after the check of who asks. Why a list that is complete: a new route for
  sessions that nobody thought of would be a way to an agent, and a test that walks through all routes makes whoever
  adds one choose. Why not `mode_forbids`: a terminal reads that code as the cloud mode and says so. Why a computer
  still reads the list of sessions: it settles there what became of its own terminals' leases. Cost: each new route and
  message needs a line in the list, also one that has nothing to do with sessions. Source: files-api.md §2.1; stream.md
  §5.1; router/src/control/background.ts.
- **D-1083 No order for a session leaves the router while off, by two locks.** `needsRunner()` says no for every session,
  so nothing is granted to an agent, delivered or started for one. Behind it the outbox takes none of nine message types
  and gives none out after a `hello`. Why two: each way into an agent today goes through the first, and the second holds
  also for one that somebody adds later or a row from a time with `on`. Taking a lease back, asking for a conversation's
  files and draining a device stay out of that list: a terminal's session needs them. The lease of a terminal is the
  answer to its own question, so it needs no order. Cost: an order that is kept back leaves no trace but a test's.
  Source: stream.md §5.1; router/src/control/hub.ts.
- **D-1084 A start with another value of the switch clears nothing up.** Neither the router nor a program looks for what
  an earlier start with `on` left: a queue, a request, a picked mode, a session whose place is a server. Why: these come
  only from routes and grants that are refused while off, so where the switch was never on there is nothing, and a
  clean-up that runs in every hub for the sake of a test could delete what a person made. Cost: with the switch turned
  back on, what stood there goes on. If sessions ever come to people, that change has to say what a first start with them
  does. Source: config.md §3.
- **D-1085 While off, a server's token reaches no conversation.** Every route of an `agt_*` namespace is refused for a
  machine, to read and to write, and it hears no position of one, neither in `welcome` nor as a hint, and a delete held
  in one is left out of the guards that it reads. Leases and session messages of a machine are refused too. Why: a
  server is the part of a person's setup that stands in the open; it runs no agent then, so it needs neither his
  conversations, nor his memory files, nor his settings, and a stolen token should not bring them. What stays: a blob is
  read by its hash alone, which nobody guesses, and the status names each namespace with its size, which says how much
  there is and nothing of what. Cost: what came to a server through the agent's files is missing there (D-1091). Source:
  auth.md §12; files-api.md §2.1, §5; router/src/control/files/engine.ts.
- **D-1086 While off, two kinds of push are left.** Only `job_ended` and `device` open a ring. Why: all others are about a
  reply that a person would answer in a page that shows no session. A terminal still says that a reply runs, since other
  parts ask whether a computer is busy, and without this rule that would ring. Cost: none. Source: push.md §1;
  router/src/control/notify/notify.ts.
- **D-1087 While off, Claude Code gets seven hooks, and none of them waits for a person.** `PermissionRequest`,
  `Notification` and `MessageDisplay` are left out: they only told a page what a terminal asks and shows. When one of
  them comes all the same, as from an install with `on`, it is answered at once with nothing. `PreToolUse` stays: it
  takes the right to write again in the middle of a long reply. It runs before a question of the agent too, and can take
  `hookFastPathMs` there while the router is silent. `lunafold claude` starts `claude` itself, which takes its place on
  macOS and Linux, so Ctrl+Z works as in a typed one. Why no wrapper: it lives on a grant and on "bring back", which are
  both refused, and would wait without end after a reply that was cut. Why the daemon sends no events of a reply: nobody
  reads them, and it would upload the pictures of a conversation for them. Cost: a terminal that has been overtaken by
  another computer is told so by its hooks and is not restarted by itself. Source: agents.md §4.1, §4.2, §4.3, §4.5;
  https://code.claude.com/docs/en/hooks.
- **D-1088 While off, the program on a computer starts no agent, whoever asks.** It has no adapter, no list of added
  agents and no sign-in. `lunafold back --watch`, with which a join ends, opens none either. A daemon that a shell or a
  hook starts does not get the switch from there, since a project can fill the environment of both. Only with
  `LUNAFOLD_TEST_HOOKS=1` it does: so the harness starts it on a PC where nobody is signed in (D-869), and such a daemon
  has a test's secrets and never the person's. The `hello` names no capability for sessions and no sign-in. Each order
  for a session is answered with `not_supported` before anything changes, a grant for an open terminal among them. Why it
  answers and does not stay silent: a message without a handler is acknowledged, which would say that the work was
  accepted. Why it does not trust its hub: a hub in the wrong hands is the one that would send such an order, and it
  would run commands on every computer. Cost: a hub with the switch on and a computer with it off do not work together,
  and only tests can bring that about. Source: stream.md §5.1; auth.md §4.5; state.md §13.8; config.md §3;
  app/internal/runtime/engine/handlers.go.
- **D-1089 The first passkey is made in this computer's browser.** Setup opens the page once and waits; Enter shows the
  code for a phone, with its link as a line that stays, and Enter again opens the page once more. Where no browser opens,
  link and code are there at once. Why: the first screen is a dashboard on this computer, and a person who has to find
  his phone in the middle of a setup may not come back. A passkey is made by the finger, the face, the screen lock or a
  security key of the computer, or by the browser's own way over a phone: the page asks for no kind of device. The
  browser gets the link so that it stands in no list of processes. It never opens twice by itself, since a page that pops
  up again behind a person's work looks like an attack. There is no password in its place. Cost: a computer without any
  of these ways, a phone or a security key cannot finish. Source: auth.md §2, §3;
  https://www.w3.org/TR/webauthn-3/#dictionary-authenticatorSelection.
- **D-1090 While off, setup leaves out the agent's steps, and only skips them.** Each step asks the switch once at its top,
  in `init`, `join`, `add` and install.sh. The moon is full without an agent on the computer, since Lunafold starts none;
  the hooks are written also where Claude Code is not there yet, so a later install works at once. Why skip and not
  delete: tests run the other position, and a step that is gone cannot come back by a variable. Cost: setup does not say
  any more that an agent is missing or signed out. Source: config.md §7; machine.md §6.1, §6.7.
- **D-1091 While off, a server has nothing of an agent.** No program, sign-in, conversation, memory or setting; it is
  ready without waiting for an install, and a stop saves the workspaces alone. Why: such a server runs jobs, and what it
  does not have can neither fail, nor fill its disk, nor be stolen there. A state of an agent that never starts is left
  out of its status and of its stop as well: listed, it would say "behind" for ever, and every stop would end with "not
  everything is saved". Cost: the author of a commit and `machine-setup.sh`, which came with the agent's files, are
  missing on it until they have a way of their own. Source: machine.md §1.10; agents.md §5; power.md §11.3.
- **D-1092 The words of setup hold with the switch on and off.** What sent a person to his phone says "dashboard", and an
  `add` ends with two lines: the server is on the dashboard, and a project goes there with its first job. Why one set of
  words: two versions of a screen drift apart, and nobody reads the one that only tests see. Cost: with the switch on, an
  `add` no longer says that a session can start on the server. Source: machine.md §6.1, §6.3, §6.7.

## 111. One conversation on all of a person's computers (2026-12-26)

A person types with Claude Code or Codex on one computer and goes on with the same session on another one. Everything here
holds while sessions of our own are off (D-1080), and only between computers. With them on, all is as before.

- **D-1095 The text says who may write, not a lease.** A computer commits a session that no other device holds with
  `seen`, the stored version its copy goes on from, in the place of the epoch. The router checks that nobody else holds
  the session, or is about to, and that this version is still stored. The holder may send `seen` too. Why: the epoch let
  only the last holder write, so the second computer's words became a conflict branch that no agent shows. The comparison
  of D-600 already knows which copy goes on, and Codex has no hook that could ask for a lease. `seen` beats an epoch that
  is right by chance, so that one rule holds. From a server the router takes no conversation at all, whatever the commit
  names: an agent opens one with the limits that stand in its file, and such a file can say that it never asks. Cost: one
  more field, a refusal that a computer answers by pulling and comparing again, and a session that somebody typed on a
  server stays there. Source: state.md §4.1, §13.4; D-600; agents.md §8.5.
- **D-1096 Only lines in which somebody said something count.** On both sides: stored lines that nobody said give way to a
  copy with words. Why: Claude Code writes lines of its own when somebody only opens a session, so a look on one computer
  would make two sessions out of the next prompt on the other. Cost: a title that was given on one computer while the
  session was open on another can be lost, never a word. Source: state.md §13.4; app/internal/agentstate/gate.go.
- **D-1097 A terminal's lease means that a reply runs, and nothing else.** It comes with the prompt and goes back
  `terminalRestMs` after the reply rested. One whose holder said `idle` refuses nobody. Before, an open terminal kept
  its session for hours, and the other computer was told to exit there first. Only the conversation goes up before the
  lease goes back. Why: with the files of the project it would hold the session as long as a big upload runs. The router
  can grant after the hook that asked stopped waiting. The computer takes that lease all the same, for the reply that
  runs by then, and gives it back when none runs: else the other computer would hear that a reply runs here for as long
  as the lease lasts. Cost: a request and a release for each prompt. Source: modes.md §5.2, §5.7, §6.
- **D-1098 A reply that was cut leaves `behind`, and nobody goes on with it.** The router sets it when a terminal's lease
  ends in a reply. Three things end it: a commit of the conversation by that computer, its registration without the mark,
  which it sends only after it looked at the file, and a person who sends the message again on another computer (`anyway`
  in `lease.request`). Why: the other computer can say that newer messages are still over there, and a continuation would
  start an agent that nobody asked for. A commit of another computer ends nothing: it also sends lines that nobody said,
  as when a window closes there, and the messages are missing as before. `filesOnly` refuses nobody, since the text about
  messages would be false. Cost: a computer that never comes back leaves the mark until somebody goes on elsewhere, and
  that person sends one message twice. Source: modes.md §5.5, §6; stream.md §5, §7.5.
- **D-1099 A person's terminal is never stopped, and its edits are ordinary work.** No interrupt, no denied tool, no
  conflict copies after a lost lease. Why: the person sits at it, and a lost lease no longer means that another agent
  works in the same folder. With the rule of state.md §8.2 every edit since the loss became a conflict copy, also of
  files that nobody else touched. Cost: two replies on two computers can run at once, and end as two sessions. Source:
  modes.md §5.5; state.md §8.2.
- **D-1100 Three texts, and the same way on in each: send it again.** A prompt is held back only when a reply runs
  elsewhere, when messages are not up yet, or when the terminal is old, and by each of the three once, until a prompt
  goes through because nothing holds it back. The same message, sent again by a person, goes through. A program that
  starts its agent anew for each message has no window that a person could close and open: there the hold belongs to the
  session. A prompt that nobody typed, such as one of a loop, is not held back, since nobody reads the text there and
  the loop would end without a word. The answer to `lease.request` names the stored conversation and who wrote it last,
  so that the hook knows without another request, and `lease_held` says `why`. Only after a sleep does a prompt wait
  some seconds for the connection. Any other break costs its first prompt a second at most, and a terminal that goes its
  own way waits for nothing. A router that is only slow makes no second session by its silence: what the computer has read
  itself says that the terminal is old, and the newer messages come without that answer too. Why: a computer that is off,
  lost or broken must never lock a person out. Cost: ten prompts in an old terminal are held once. What is said there
  becomes a second session. Codex has no hook and shows nothing. Source: agents.md §4.1, §4.4; Claude Code's hooks page
  (`UserPromptSubmit`, exit codes and `decision: block`).
- **D-1101 Two copies with words of their own become two sessions.** The computer whose copy gives way writes it as a
  session with a new id, before the stored one takes its place. Why: both are in the agent's own list, where a person
  looks. A conflict branch is a file that no agent opens. The id comes from the old id, the computer and its first own
  line, so a try that a crash cut finds its own file. A session of that id that begins with the whole copy is the one,
  whoever went on in it meanwhile. Cost: an adapter has to know where its agent writes a session's id. Codex keeps a name
  outside of the session's file, so both have the same first words in its list. Source: state.md §13.9; agents.md §1,
  §8.5.
- **D-1102 The words of an open copy have one place in the hub.** `conflicts/sessions/<sid>/<deviceName>-<deviceId>/`,
  written when its reply rests. Why: an open file cannot be replaced, so the second session comes only after it closed,
  and until then the words are on one disk. A place with the time in its name gave a new copy each second of a reply. The
  id is in it since two computers can have the same name. Cost: one more write for each reply in a terminal that goes its
  own way. Source: state.md §13.4.
- **D-1103 Only the hub's own word ends a connection for good.** A status such as 401 or 403 counts when the body is an
  error of the router's. Why: the page of a hotel's or a company's network answers with the same numbers, and the daemon
  then stopped until somebody started it again. Cost: a hub that answers without a body is asked again and again, with
  the usual pauses. Source: modes.md §5.5; stream.md §4.3.
- **D-1104 Codex's conversations need no Add on a computer.** The daemon looks every `agentScanMs` for a `codex` of at
  least `codexMinVersion`, or for the folder of its locks, and takes the adapter in by itself. It runs `codex --version`
  and nothing else of Codex. Why: they are the person's own files, as Claude's are, and a question about a sign-in would
  start a program that nobody asked for. Cost: a look at the disk each time. Source: agents.md §8.5, §8.8; the source of
  `@openai/codex` 0.171.0 and 0.179.0 (`thread-writer-locks`).
- **D-1105 A session of a Codex that takes no lock counts as open for an hour after its last line.** Why: an editor can
  bring a version below `codexMinVersion`, and a file that is replaced under an open Codex loses all that is typed later.
  The first line of the file says who made it. Cost: such a session comes an hour later (`codexOldQuietMs`). An old Codex
  that goes on with a session that a newer one made is not seen. Source: agents.md §8.4; the source of `@openai/codex`
  0.171.0.
- **D-1106 The values of every project stay out of every conversation.** While Lunafold's own sessions are off
  (config.md §3), before text of a conversation goes up, the computer reads the environment files of all repositories
  beside its projects that it has not read yet, without the router, and those in every folder in which the new lines
  were at work, whatever the lines say of a file. For this list alone it follows a link. The tokens of Codex's sign-in
  stay out in the same way. Why: an agent can read a file of another project, also of one that was cloned a minute ago,
  and the router lists a project only once it is stored. The lines do not always name the file: a pattern, a script or a
  link prints its values too, and so does a look at the agent's own sign-in. Cost: a look at some folders in each pass
  that sends something. Source: values.md §6.7; state.md §15.1; agents.md §8.8.
- **D-1107 Edited and forked sessions of Codex stay on their computer.** `lunafold status` says how many. Why: Codex keeps
  them in several files that lean on each other, and one of them alone shows an old state. Cost: the other computer goes on
  from the point before the edit. Source: agents.md §8.5.
- **D-1108 Words that an agent took back are nobody's.** A line that stood in the version the copy goes on from, and that
  the stored conversation has no more, was taken back by its agent. It makes no second session and does not go up again.
  Why: Claude Code cuts a half answer out of its file when the stream breaks, and an editor can go back to an earlier
  message. Both looked like words that only the other computer has. Cost: one more number in the record of a session.
  After a start of the daemon a step back cannot be told from a disk that lost the end of the file, so both texts stay
  then, as two sessions. Source: state.md §13.4; docs/research/claude-state.md.
- **D-1109 A window that began before its file was written is old.** When the computer puts newer messages in place
  while a Claude Code is starting in that session, or goes back to it with `/resume`, the window shows the text from
  before: it counts as old, whatever the comparison says, and also while the router is away, since the newer messages
  are here. A Claude Code that ran before counts from the last hook that it ran, not from its start. Why: Claude Code
  reads the file before its list of live sessions names it, so the file did not look open. The next message stood behind
  words that this window never showed. Cost: a notice without a need when the two meet within milliseconds. A daemon
  that started in between does not know it. Source: agents.md §4.1; state.md §13.9.

## 113. The first setup in a real, empty account (2026-12-26)

What a new, free Cloudflare account showed when setup ran in it from its first line to its last. The numbers here were
measured there, but for the hub's rows an hour of work, which its tests count.

- **D-1120 A name with nothing in it is no hub, and setup looks twice.** Cloudflare makes a Worker's name first and
  fills it afterwards. An upload that is cut leaves the name with no version (its code 10222). `init` fills only one
  that this computer began: its record keeps the name and the account of each first upload until that hub is found
  whole, also when the computer then joins a hub, takes another account or is given another name. `init` and `join` pass
  every other one, and one younger than `setupUploadMs` that was not begun here is a stop that says so and names the
  minutes. A name that was typed (`--worker-name`), has nothing in it and was not begun here is a stop at any age.
  `init` looks for a hub a second time right before its first upload. Why: a window that was closed in those seconds
  stopped every later `init` and `join` for good, with the advice to run the same command again, and only `--new`
  helped. Two computers that began in the same second made two hubs of one name and neither said so: the only look was
  about 35 s before the end of the upload. A typed name with nothing in it can be the upload of another computer that
  was given the same name, or somebody's own empty Worker, and a hub is written over neither. Cost: one more list of the
  account's Workers in a first setup; two computers that start within about 6 s of each other still make two hubs, since
  Cloudflare shows a new name only that long after the last look, and so does an upload that takes longer than
  `setupUploadMs` while another computer is set up; the age of a name is counted by this computer's clock, so one that
  is minutes wrong waits longer or not at all. Claiming the name first and looking then would close that gap: later.
  Source: config.md §7, §9; setup/src/steps/router-host.ts; wrangler's `NO_VERSIONS_ERR_CODE`
  (github.com/cloudflare/workers-sdk).
- **D-1121 A used-up day ends a wait, and says when it goes on.** `platform_quota_exceeded` for the day is an answer and
  no silence: setup repeats no call for it, not in a health check, in the wait for the yes or in the one for the first
  passkey. The program, the menu bar, doctor and the app call it by one name, with the time by the reader's own clock,
  and with the day when it is not today. A `resetAt` that is missing, is no time or is further ahead than a day and
  `restsClockSlackMs` counts as the next 00:00 UTC. One that has passed is still named by setup and by the app for
  `restsClockSlackMs`, since the clock there can be fast, and counts as the next 00:00 UTC after that; the program tries
  again by itself and says so, and the answer to a command, which does not, then names no time. An edit that waits for
  the new day goes by the clock on the wall, as a first copy does, since a computer can sleep over 00:00 UTC. A spending
  limit that the owner set has no time and keeps its own words. Why: the hub says "again in 19 hours", and a `join`
  slept for that without a word; an `init` on a computer that was set up took the answer for a silent hub, uploaded it
  again and blamed a new address; doctor sent people to their network, and the page said "Offline". Nothing is broken on
  such a day, and nobody can do anything but wait. West of Greenwich the new day begins in the afternoon: in the evening
  "at 16:00" alone reads like a time that has passed. Cost: a run that began a minute before the day's end stops too,
  and has to be started again. Source: files-api.md §1, §3.3; config.md §3, §7, §9; state.md §2.5.
- **D-1122 A new address is asked for late and often, and a call after Allow more than once.** The first question comes
  `setupNewAddressMs` after the account got its name at workers.dev, and from then on one comes at least every
  `setupRouterHealthAskMs`. The call that asks who signed in is made up to `setupHttpAttempts` times. After the last one
  setup says that Cloudflare did not answer; Enter asks again, and Cloudflare's page opens anew only when Cloudflare
  says that the sign-in is missing or wrong. An error with a code of Cloudflare's is such an answer. Why: for 5 to 8 s
  one or another of Cloudflare's name servers said "no such name", and a home router may keep that answer for the zone's
  half hour. The certificate came 62 to 92 s after the upload, from one second to the next, while the backoff had grown
  to 30 s. In 2 of about 14 runs the one call right after Allow failed for a moment, and the person had to choose Allow
  again, though the sign-in had worked. Cost: up to 15 s for an account whose name answers sooner; with no network at
  all the sign-in needs about a minute until it says so. Source: config.md §7, §9; RFC 2308 (negative answers in DNS).
- **D-1123 The last words of uninstall and of `join` are true.** Uninstall says that the hub still lets this computer
  in, or still lists it where the key is gone, but only where somebody can open the dashboard that it names. It speaks
  of hooks only where some can be. It names what a cut upload may have left, with the line that deletes it only when
  setup drew that name: one that was typed can be somebody else's by now. And it says before the line that deletes the
  hub that Cloudflare asks for a sign-in and may warn of containers. `join` says "Full moon" only when the hub shows the
  computer online, as `init` does (D-646), and a `join` that is run again looks for the same before it says that there
  is nothing to do. Why: a key that stays valid after "removed" is a matter of access; after each unfinished setup a
  person was sent to look for hooks that nobody had made; Cloudflare's tool warns of containers that "will keep running
  and billing", which frightens and is not about Lunafold; and `join` said that all was well while its program could not
  connect. Uninstall tells the hub nothing itself: only a person at the dashboard takes a computer off, and an uninstall
  often runs without a network. Cost: up to 20 s more at the end of a `join` on a slow line; three more lines in some
  uninstalls. Source: config.md §7; auth.md §11; setup/src/steps/uninstall.ts; setup/src/join/run.ts.
- **D-1124 npm gets sixteen threads, and the line says how much it loads.** `UV_THREADPOOL_SIZE` is `setupNpmThreads`
  for both installs, and the line reads "Getting Cloudflare's sign-in ready (17 MB)". Why: this load is the longest part
  of a first setup. With an empty store it took 147 to 245 s in seven runs at one home and 28 s with a full one, so it
  waits for the registry and not for the processor. Names are looked up and files written on Node's pool of four
  threads. In four pairs of runs sixteen took 149 s together and four took 217 s. A person who waits three minutes wants
  to know for what. Cost: a little more memory while npm runs; the size stands in the words, so a new version of the
  tool changes them. Extends D-918 and D-920. Source: config.md §7, §9;
  https://nodejs.org/api/cli.html#uv_threadpool_sizesize.
- **D-1125 A lost answer leaves a way in.** The setup page offers "Sign in on this device" when its code was used and
  when it has none. Once it has sent a passkey, only the hub's own no counts as one. No answer, a proxy's error page, a
  hub that cannot answer right now and the word that it does not know this try any more count as lost: the page says
  that the passkey may be there already, and below it what to do when the sign-in does not work, since somebody else may
  have used the code: `npx lunafold --recover`. Why: the hub takes the passkey, and the answer gets lost when a phone
  leaves its Wi-Fi in that second. A browser may also send the same request again by itself, and the hub then knows the
  try no more. The next tap said that the code was used and asked whether that was somebody else, while the terminal
  said that this very phone was connected. The passkey is on the device, so the ordinary sign-in opens the hub. It gives
  nobody more: without a passkey of this hub it ends as every sign-in without one. And the page cannot know which of the
  two it was, so it says both. Cost: whoever scans an old code on a new phone meets a sign-in that cannot work there;
  the words above the button say where a new code comes from. Source: auth.md §2, §3.
- **D-1126 The hub's day ends before Cloudflare's.** Its own day has `doDayMarginPercent` (10) less than the rows and
  the requests of the free day, and the reserves of D-504 and D-805, the warning and its percent count from there. After
  it what writes is refused and what only reads goes on, `POST /v1/blobs/batch-get` too. What takes access away or stops
  something is the exception (D-1129). Two reads that wait for a yes nobody can give are refused with the writes, so
  that setup ends (D-1121). Why: past its limit Cloudflare refuses every call to the account's objects, reading too, so
  files, projects and the page are gone until 00:00 UTC. In one account that came 1 h 46 min after row 100,000; before
  that nothing had said so. The hub's own count was 1 to 2 % low: at its 96 % Cloudflare had counted 98,192 rows, at its
  100 % 101,257. So the hub ended its day after Cloudflare's. It counts an alarm with the entry that sets it now: a hub
  that slept right after had missed that row, about one in ten with two agents at work. A quiet hub with two computers
  and an open page writes 2 rows a minute, 3 % of a day. Two computers with an agent at work on each write about 1,250
  rows an hour, mostly for their leases. After uploads took all they may, 10 % holds seven hours of that. Cost: a first
  copy gets 54,000 rows of a day in place of 60,000, and edits 85,500 in place of 95,000. The margin holds no longer day
  of work than that, and no busy day of sessions: their events are written without a question, 700 to 3,600 rows an hour
  (D-504). After the hub's own day a write that only notes a time is left out, but for the count itself. Another app in
  the account, or a hub that was deleted that day, uses rows of which this hub knows nothing, and then Cloudflare's end
  can still come first. Extends D-504 and D-805. Source: files-api.md §3.3; config.md §9; router/src/control/db.ts
  `RowQuota`; developers.cloudflare.com/durable-objects/platform/limits.
- **D-1127 A folder is read by itself.** What asks for a folder and all below it uses two searches of the primary key,
  one for the folder's own rows and one for the range below it, joined with `UNION ALL`. Why: as one statement with `OR`
  SQLite uses only the namespace of the key and reads every row of it. One commit asks for a folder several times, so
  the rename of a folder with 10,000 files kept the hub's one object busy for 6 to 7 s, and everything else waited.
  2,000 files had taken 0.1 s in a smaller workspace. Cost: none in rows or on disk. Source: state.md §1;
  router/src/control/files/tree.ts; sqlite.org/optoverview.html (the OR optimization), `EXPLAIN QUERY PLAN` of both
  forms.
- **D-1128 A file of the app that is gone is a 404, and no phone keeps a page under its name.** `not_found_handling` is
  `none`, so Cloudflare hands the Worker each name without a file. It answers `404` with `no-store` below `/assets/`,
  `/fonts/` and `/icons/` and for `/theme.js`, and the page for every other path. The service worker keeps, and uses, no
  page under a file's name. Why: for 5.8 s of a real update 3 of 22 connections got the new page and, for its script,
  the page again, with the year of `_headers` in its cache. The phone kept it, and said "Reaching your hub..." until the
  next update or until its data was deleted; reloading did not help. The 404 alone is not enough: a place that still has
  the version of before can answer with the page while the first update from an older hub is on its way. Files that are
  there never reach the Worker, as before. `run_worker_first` with these folders would cost a request of the free day
  for every file. Cost: a path such as `/setup` is one request to the Worker. Source: config.md §4; router/src/index.ts;
  router/web/src/sw/sw.ts; https://developers.cloudflare.com/workers/static-assets/routing/worker-script/.
- **D-1129 After the hub's own day access can still be taken away, and work be stopped.** The count of the day (D-1126)
  is not asked for these: `DELETE` of a device, a web session, a passkey, an app password, the owner's yes and a yes to
  values; signing out; the unlock that these ask for, from a page that is signed in; `POST /v1/bootstrap`, with which
  `npx lunafold --recover` takes the hub back; and the stop of a server, of a reply and of a job. Nobody may do more
  than on any other day: only the count is skipped. A sign-in without a session stays refused, for a stranger would
  write rows with every call. Why: reading goes on after the hub's own day, so a stolen laptop could read every file and
  conversation for up to 23 hours, while "Remove this computer" and the recovery were refused. Before D-1126 that was an
  hour or two. And a server that nobody can stop costs money. Cost: each of these takes some rows of the margin. An
  owner whose only signed-in device was stolen signs in nowhere before 00:00 UTC and needs `npx lunafold --recover`.
  Past Cloudflare's own limit nothing answers: nobody can be shut out then, and nobody can read. A new route that takes
  access away has to be put into the list. Extends D-1126. Source: files-api.md §3.3; router/src/control/http.ts `LATE`.

## 116. A command on a Windows PC (2026-12-26)

D-1140 to D-1145 carry section 104 over to Windows: jobs.md §4, §13 and §14, data.md §5. The hub, the tools and the page ask a
device what it can do, never which system it has. Pages of Microsoft are named by their path below
`https://learn.microsoft.com/`.

- **D-1140 On a PC the keeper is the only thing that holds a job, and it is known by its number and its beginning.** It has a
  console without a window, leaves the job object of whoever started it where it may, and keeps the command in a job object of
  its own that ends with it. `alive` names the process and the moment in which it began. Both have to fit, and a process
  that this user may not open is not the keeper. The keeper counts no time in which the PC sleeps, neither as quiet nor as time
  to save. At a sign-out it goes before its command. On a full disk, where nobody can write `stop.json`, whoever stops the job
  ends the keeper. Why: Windows has no session to leave and no lock whose holder it names; a number is given again, so after a
  restart it can be that of a service, and a dead job would run for ever. A command without a keeper could be stopped by
  nobody. The clock that Go reads goes on in a sleep, so after a night a program at work would look quiet and be let go, and one
  that saves would be ended after a second. All programs have one level at a sign-out: a keeper that lived a moment longer than its
  command would write down an end that was none. Cost: when the keeper is ended the command goes too, which macOS and Linux do
  not do, and on a full disk it has no time to save. A command that deletes `alive` in its own job's folder is `lost`, since
  nobody puts that back. Task Scheduler lets nothing leave its job object, so there the keeper stays in it. A daemon that an
  agent in a job object of Lunafold's started, without a scheduled task, ends its commands with that agent. Source: jobs.md
  §2.1, §4; D-428; `windows/win32/procthread/job-objects`, `windows/win32/procthread/process-creation-flags`,
  `windows/win32/api/realtimeapiset/nf-realtimeapiset-queryunbiasedinterrupttime`,
  `windows/win32/api/processthreadsapi/nf-processthreadsapi-setprocessshutdownparameters`;
  https://codereview.chromium.org/1546313002.
- **D-1141 The command goes to cmd.exe as one line, with the variables that a new terminal would have.** `cmd.exe /d /s /c`, no
  PowerShell and no Git Bash. The environment comes from Windows at each start, without a shell or a profile. Several words are
  quoted for the system of the target, and a word that no quotes make safe there is refused before anything is sent. A word with a
  `/` behind its first letter gets quotes too. `.venv\Scripts` stands first in `Path`, there or not. Why: every PC has cmd.exe, and
  it finds `.cmd` programs such as `npm` by itself. PowerShell comes in two versions with rules of their own. A `.cmd` reads its
  line a second time, so no sign in front of a `%` or an `&` holds through both. The commands of cmd.exe itself take a `/` for a
  switch without a space before it: `rd /s /q runs/s` would delete all of `runs`, and `mkdir data/raw` fails. A daemon that runs
  for weeks does not have the Python that was installed today. Cost: an agent has to write for cmd.exe, which `machines` tells
  it, and no command has two lines. PyTorch's packages on PyPI do not use a graphics card on Windows, and the same line says
  that. Source: jobs.md §13.7, §14.1, §14.6;
  `windows-server/administration/windows-commands/cmd`, `windows/win32/api/userenv/nf-userenv-createenvironmentblock`;
  https://docs.python.org/3/library/sys.html (`sys.stdout`); https://bugs.python.org/msg265771;
  https://docs.astral.sh/uv/guides/integration/pytorch/;
  https://github.com/moxystudio/node-cross-spawn/blob/v7.0.6/lib/util/escape.js.
- **D-1142 Stop is one Ctrl+C, a time to save, and then the end of all of it.** The keeper finds `stop.json` by itself, at the
  latest a second later, sends Ctrl+C to the console that it shares with the command, and ends the job object after `graceMs`. A
  running job and the way home of its results keep the PC awake on mains power by a power request, which is made anew after each
  wake. A sign-out, a restart and a shutdown end a job, and it is `lost`. Why: Python and Node save at Ctrl+C, and Windows has no
  other word that a console program hears. Ctrl+C can be switched off by whoever started the daemon, and that is inherited, so
  the keeper switches it on. A power request belongs to a handle and not to a thread, and ends when a person puts the PC to
  sleep. Cost: a program that catches Ctrl+C and goes on is ended after `graceMs`, and one without a console hears nothing
  before that. A PC on battery sleeps, and the job stands still. Lunafold changes no setting of Windows: setup and `run` say
  which one helps. Source: jobs.md §4, §8, §13.8; `windows/console/setconsolectrlhandler`,
  `windows/console/generateconsolectrlevent`, `windows/win32/api/jobapi2/nf-jobapi2-terminatejobobject`,
  `windows/win32/api/winbase/nf-winbase-powersetrequest`.
- **D-1143 A command has the normal rights of the person who is signed in, or the PC takes none.** A daemon whose token has an
  administrator's full rights says none of the four capabilities, and doctor says why. Where Windows makes no difference
  between the two (UAC is off, or an ordinary user), the command has the rights of his own terminal. Nobody signed in: the
  PC is not there. Why: `lunafold daemon start` in an administrator's terminal would else give each computer of the
  workspace those rights, and no window ever asked. Cost: such a PC takes no commands until the daemon starts anew from its
  task. A program that needs an administrator fails, or puts Windows' question on the PC's own screen. Source: jobs.md §13.1;
  D-427; `windows/win32/api/winnt/ne-winnt-token_elevation_type`.
- **D-1144 A PC keeps one copy of a big file, and opens what git ignores only for a job.** Before the command, after it, and
  never while one runs in the project; one piece at a time, with the file closed in between. What git does not ignore syncs
  as everywhere, but a file over `singleChunkMaxBytes` waits while a command runs in its project. Whether a program has a
  file open is asked for one file, right before another version takes its place. Only the first look after a command says
  what is gone, and a file that the command moved is known again by its ID and is a `move`. Of a version that comes only the
  files travel that differ from those in place. A file that a device can never keep under its name is `refused` and ends a
  start at once, on every system, and so does a link where a folder has to be. Why: many trainings save by a rename over the
  last checkpoint. Windows refuses that while anybody has the old one open, however kindly, and the training dies. NTFS has
  neither a clone nor a way to list who has a file open without a driver. What goes after that first look the person deleted
  to make room, and his other computers keep theirs. A rename of a folder changes no file in it, so by their times alone all
  of them would be gone. Without a second copy only the files in place can save a transfer, and one changed file is no reason
  to fetch the other 100 GB of its folder again. Nobody writes through a link, and all bytes would come before the PC says
  so. Cost: a file that changes on its way is sent again from the beginning; what git ignores and no job touched is not known
  to the hub; a file older than the job that a command moves in from outside of all data stays on the PC; what a command
  writes into an old file through a memory mapping goes out only once something moves the file's time, and a file that makes
  way for another version is read once more for it; and a save that meets the reading of one piece can still fail, in a
  project where the person trains by hand while results of the last job go home. Source: data.md §5.1, §5.2, §5.4, §5.7;
  data-moves.md §5.4; state.md §8.1; D-421, D-424, D-433;
  `windows/win32/api/winbase/nf-winbase-movefileexa`,
  `openspecs/windows_protocols/ms-fsa/87f86c9b-6c2a-4803-84b7-131a74a434fa`.
- **D-1145 A PC takes commands and big files.** D-863 switched it on without them, and jobs.md sent commands to Linux inside
  Windows. Now a PC says `jobs`, `job_start`, `data` and `data_relay`, all or none, since without big files nobody could tell what is
  missing there. The rest of D-863 stays: no forwarded port, no own copies, no npm tools of other computers, and no server on
  the PC itself. Linux inside Windows is a computer of its own, as before. No server can fetch from a PC, so the PC says
  `noReach`, and a file that only it has never ends a start on a server. Why: most desktops with a graphics card run
  Windows. Cost: Lunafold installs no packages there (note `packages`), and what git ignores does not go from a PC to a
  server. Source: jobs.md §13.1; data-moves.md §3.4, §8.1; D-863.

## 117. The databases of a project on a new computer (2026-12-26)

A project that is "ready" without its database does not run. These rules say which database starts by itself on a
computer that joined, and which only gets a line.

- **D-1150 The note of a computer and the join are the yes.** What starts is what ran for the same project on another
  computer of the owner, as that computer noted it, and he let the new one join. There is no second question. Why: he
  ran exactly this himself, a rested Postgres or Redis takes some megabytes of memory, and a question that has one
  answer is noise. Only a computer can write into its own list, so no server, web page or app password can make a note.
  Cost: a database that he only tried a few days ago comes along; `n` in `lunafold back --look` ends it. Source:
  environment.md §11.1, §11.7; router/src/control/files/commit.ts `checkAgentRules`.
- **D-1151 A note says what ran, and never where, for whom or with what.** It has the Compose files, the service and the
  kind, and comes from the containers that Docker has, not from a guess by a file. No port, user, password, name of a
  database or volume, and no digest of the settings: a password could be guessed from it. There is no note when Compose
  was called in a way that its files do not tell (another project folder, environment file or project name). Why: the
  next computer would get another name, password or volume, and so another database. Cost: who calls Compose like that
  gets the line of a project without a note. Source: environment.md §11.1;
  https://docs.docker.com/compose/how-tos/project-name/;
  https://docs.docker.com/compose/how-tos/environment-variables/envvars/.
- **D-1152 Compose reads the file, Lunafold checks what it means, and Compose gets a small description of Lunafold's
  own.** The project's file is never started as it is. Every table says what may pass: images, variables, options and
  values. Before Compose reads, Lunafold asks who wrote each file of the note and each environment file of the service,
  and how big these are. Why: a Compose file can mount any folder, take any right and run any program, and a second
  reader of its language would differ from Compose's own. A list of what is forbidden is never complete: Postgres reads
  `--archive-command` as `archive_command`, and the start scripts of old images put a password into a text that a shell
  can come out of. An `env_file` says who may sign in, and one that never ends would fill the memory. Cost: an unusual
  file gets a line and one command, and so does any `env_file` with a Compose before 5, which opens it at once. Source:
  environment.md §11.7; https://docs.docker.com/reference/cli/docker/compose/config/;
  https://github.com/docker-library/postgres/blob/master/docker-entrypoint.sh;
  https://github.com/docker-library/postgres/commit/36294f464a42.
- **D-1153 A database that Lunafold starts listens on this computer only, and the owner's own `up` goes on with it.** On
  `127.0.0.1`, and on `::1` where there is one, whatever the file says. Why: a port without an address is open to the
  whole network, with the password of an example. His own `docker compose up -d` later brings the file's form back and
  keeps the rows. So nothing is left out that he would miss then: the settings which count only at the first start go
  in, and a volume with labels is a line, since Compose would find another digest on Lunafold's volume and ask to delete
  it. Cost: another device reaches the database only after his own `up`. Source: environment.md §11.7;
  https://docs.docker.com/engine/network/port-publishing/;
  https://github.com/docker/compose/blob/v2.40.0/pkg/compose/hash.go `VolumeHash`.
- **D-1154 Once, and only while the computer comes back.** A wish is written from the join until the first look that had
  the lists of all computers and the files of all projects, for at most `computerProjectDays`. It can wait for days, and
  is over for good when its database was up once. Lunafold never starts, stops or removes it after that. A project that
  comes later starts nothing by itself. Why: what the owner stops has to stay stopped, and each new project would else
  start databases on all his computers. `done` in back.json alone is no end: one old session that nobody can read would
  keep the door open for ever. Everything is back no sooner than one look had the lists of all computers. Cost: a
  project that comes a week later gets a line with its command. Source: environment.md §11.7; state.md §13.8.
- **D-1155 What is there stays.** A start has `--no-recreate`, and what is here is looked for once more right before it.
  What Lunafold removes or stops, it names by the ID of the container that its own start made, and every call names the
  Docker that was asked. A port that a database of his own has keeps it, also while that is closed; which kinds he had
  is written down before anything is installed, and what he installed since then is looked for at each start. A volume,
  a name or a container of the same name is his or another project's. Why: a fetch takes minutes in which he can start
  his own, and an `up` without that option makes a container of another form anew and drops its networks. Compose finds
  containers by the project's name alone, so a folder of the same name would lose its own. Cost: two projects that want
  one port do not run at the same time; a quiet line has the command to change over. Source: environment.md §11.7;
  https://docs.docker.com/reference/cli/docker/compose/up/; https://docs.docker.com/engine/manage-resources/contexts/.
- **D-1156 The `.env` first.** While another computer has a `.env` beside the first Compose file, and this one has none
  or one that lacks a name which the database can want, the database waits. No other environment file holds it up. Why:
  the image writes the password into the database at the first start and never again, so one that starts with the
  default of `${POSTGRES_PASSWORD:-postgres}` refuses the app for good. Cost: a project whose computer is off for days
  waits with its line. Source: environment.md §11.7; values.md §4.1, §10.5; https://hub.docker.com/_/postgres.
- **D-1157 Only Postgres and Redis start by themselves, and Homebrew's start empty.** MySQL, MariaDB, MongoDB, Redis
  Stack and Supabase are noted and get one line with one command. Why: MySQL's start script gives its values to a client
  that can run a shell; Redis Stack takes its password from a variable of options; and `supabase start` fetches more
  than a gigabyte, prints keys and shows how far it is, which is right in the owner's own terminal. A server starts the
  same two kinds. In a Postgres of Homebrew's Lunafold makes no role and no database, unlike in its own on a server.
  Why: the names would come from the files of a project, which a server or a pull request can change, and such a role
  has every right. Outside of Docker that is enough to start a program as the owner. Only a formula that Lunafold's own
  install brought is started, and none while one of its kind is his. Cost: one paste for each project of the other
  kinds, and a role comes only with his data. Source: environment.md §7, §11.7;
  https://github.com/docker-library/mysql/blob/master/template/docker-entrypoint.sh;
  https://supabase.com/docs/reference/cli/supabase-start; https://www.postgresql.org/docs/current/sql-copy.html
  (`PROGRAM`).
- **D-1158 A project is ready when each of its databases was up here once.** A server's first bytes say so, not an open
  port: Docker's own proxy accepts a connection while the database still starts. A `docker` or a `psql` on the `PATH` is
  no sign of a database any more. Without a note, a Postgres or Redis that the files name counts when something of its
  kind answers; what only an example file names does not count. Why: "ready" said so for a project that could not start.
  Cost: a project can wait with a line although its owner needs no database today; `n` ends that. Source: environment.md
  §11.6, §11.7; https://www.postgresql.org/docs/current/protocol-flow.html; https://redis.io/docs/latest/commands/ping/.
- **D-1159 Lunafold never opens or installs Docker, and no test meets the real one.** A database that needs Docker waits
  with a line until it runs, and starts by itself then. Lunafold brings no database program either. Why: Docker Desktop
  asks for a password and has terms of its own, so its first start is the owner's. For tests the places of Docker and
  the way to a port each stand in one variable: with `LUNAFOLD_TEST_HOOKS=1` there is no Docker but a named stand-in,
  and nobody is asked at the usual ports of databases, since a developer's own run there. Cost: that Docker understands
  Lunafold's description is shown by one test alone, which a person starts by hand. Source: environment.md §11.7;
  config.md §3; docs/integration/harness.md; https://docs.docker.com/desktop/setup/install/mac-install/.

## 118. Any graphics card (2026-12-26)

D-1165 to D-1167: stream.md §7.6, jobs.md §14.1, power.md §1.2. The wire stays as it is.

- **D-1165 A device names every graphics card that computes there, from NVIDIA, AMD or Intel.** The list of makers says
  who is named, never who is not, so no virtual display gets in. For NVIDIA the driver's own tool decides; a name
  without the maker, as older drivers write it, gets `NVIDIA` in front. For the two others the system's lists do: the
  maker, the driver, and `hardwareCardMinBytes` where the memory is known. On Linux both need their own render node
  below `/dev/dri`. An AMD card also needs `/dev/kfd` and its place in the kernel's list of what computes, as ROCm's
  library asks: a node whose `properties` this process can read and whose `drm_render_minor` is that render node. AMD's
  server cards have the class of a processing accelerator (`1200`) and count too. On Linux AMD's name is the driver's
  `product_name`, else the line of libdrm's `amdgpu.ids` for the device and its revision, else the words in square
  brackets of `pci.ids`; Intel's comes from `pci.ids`. The server image has both lists: Debian 13's `amdgpu.ids` is
  older than the RX 9000 cards, its `pci.ids` is not. Lunafold installs nothing for a card on a person's computer, asks
  nothing and warns of nothing. Why: an agent that reads of no card trains on the processor or takes the wrong machine,
  and most Radeon and Arc cards have no `product_name`. `/dev/kfd` alone says that the driver is there: a container that
  was given one of eight cards named eight, and a card that the kernel leaves out, such as one in a slot without PCIe
  atomics, was named with all its memory. The kernel keeps a card from a container only by a device cgroup, which one
  without root's rights does not have, so the render node is looked for too. Cost: an NVIDIA card with a broken driver
  is not named. A built-in one to which the owner gave 3 GiB or more is. No file of Linux says the memory of an Intel
  card, in no kernel from 6.8 to 7.4, so it is named without. An Intel card that a virtual machine puts on bus 0 is not
  named, since the built-in one of its host arrives there in the same way. A name that is newer than the system's list
  is `AMD graphics card` or `Intel graphics card`. Whether this user may open the card is not looked at: on Debian and
  Ubuntu that takes the group `render`. A Radeon inside WSL2 is not named, since amdgpu is not there; the PC itself
  names it. A processor whose graphics have less than 3 GiB of their own and share the rest, as AMD advises for a Ryzen
  AI Max, is not named on Linux. A card that is unplugged stays in the list until the next start. Ends the last sentence
  of D-610 about AMD's cards. Source: stream.md §7.6; https://docs.kernel.org/gpu/amdgpu/driver-misc.html;
  `drivers/gpu/drm/amd/amdgpu/amdgpu_drv.c` (`pciidlist`), `drivers/gpu/drm/xe/xe_tile_sysfs.c` and
  `drivers/gpu/drm/i915/i915_sysfs.c` of Linux 6.8 and 7.4; `drivers/gpu/drm/amd/amdkfd/kfd_topology.c` (`node_show`)
  and `kfd_priv.h` (`kfd_devcgroup_check_permission`) of Linux 7.4;
  https://github.com/ROCm/rocm-systems/blob/develop/projects/rocr-runtime/libhsakmt/src/linux/topology_dinfo.c
  (`topology_dinfo_check_node_supported`); https://github.com/opencontainers/cgroups/blob/main/fs2/fs2.go (`Set`);
  https://rocm.docs.amd.com/projects/install-on-linux/en/latest/install/prerequisites.html;
  https://rocm.docs.amd.com/en/latest/how-to/system-optimization/strixhalo.html;
  https://gitlab.freedesktop.org/mesa/drm/-/blob/main/data/amdgpu.ids; https://pci-ids.ucw.cz/.
- **D-1166 One short name for a card, and an agent reads where CUDA does not run.** `contract.CardName` and its twin in
  the web app make the name, and both are tested with `contracts/card-names.json`. The tool's line has each different
  card once, with its number and its memory: the most memory first, one whose memory nobody knows last. Two of one name
  with another memory are different cards. The name always stands in quotes there: the machine says it, and no pattern
  tells a card's name from an order to the agent. Where the first card is from AMD or Intel, one sentence on every
  system says that CUDA does not run on it, which build of PyTorch does, and that its install and its check go in front
  of a training, so that the project's own packages stay as they are on every machine. Behind a failed command the
  sentence about a card stands only when the output names CUDA, PyTorch or NVIDIA. For a training the instructions ask
  for the strongest card that the project's packages can use: the strongest one of all can be one without CUDA. Nothing
  is refused: the agent decides. Why: three places had three rules, and `Intel(R) Arc(TM) B580 Graphics` fills a phone's
  line. PyTorch's usual package trains on the processor of such a machine and says nothing. AMD's build answers under
  the name `torch.cuda`, Intel's under `torch.xpu`. Cost: one more line for these machines. `lunafold machines` and the
  app's lists have room for the first card alone; a machine's own page names all. Source: jobs.md §14.1;
  https://docs.pytorch.org/docs/2.16/notes/hip.html; https://docs.pytorch.org/docs/2.16/notes/get_start_xpu.html;
  https://rocm.docs.amd.com/projects/radeon-ryzen/en/latest/docs/install/installrad/windows/install-pytorch.html.
- **D-1167 On Windows the display kernel says what a card is, and not the registry.** `D3DKMTEnumAdapters2` and
  `D3DKMTQueryAdapterInfo` of gdi32.dll give every graphics adapter with its kind, its maker, its name and its own
  memory in 64 bits. Nothing starts for it, and Lunafold talks to Windows alone. Why: Microsoft's page has one value for
  the memory in the registry, of 32 bits. The one of 64 bits, `HardwareInformation.qwMemorySize`, stands on no page of
  Microsoft's, and Intel's driver for an Arc A770 with 16 GB did not write it: there the other one said a little less
  than 2 GB. Cards that were taken out stay in the registry too. Cost: six structures are written out in Go, since
  `golang.org/x/sys` has none of them. An adapter that does not say its kind, its maker or its memory is not named; one
  without a name is `AMD graphics card` or `Intel graphics card`. Microsoft's page does not say whether a card that is
  switched off is still in the list, and nobody has tried it. Source: stream.md §7.6;
  https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/d3dkmthk/nf-d3dkmthk-d3dkmtenumadapters2;
  https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/d3dkmthk/ns-d3dkmthk-_d3dkmt_segmentsizeinfo;
  https://learn.microsoft.com/en-us/windows-hardware/drivers/display/registering-hardware-information;
  https://github.com/oshi/oshi/issues/2907.

## 120. What the joined parts showed (2026-12-28)

- **D-1171 On Linux the folder of a repository is also known by its birth time.** A look notes when that folder and its
  `.git` were made. Another time at the same inode is another folder, and the router hears of it (state.md §4.1). Why:
  ext4 gives the inode of a deleted folder to the next one, often at once. A project that was deleted and cloned again
  there counted as the one before, and the entries of its worktrees stayed at the router: they came back into the new
  clone's `.git` on every computer. GitHub's Linux machines showed it; a Mac never gives an inode twice, and a part of a
  file's number on NTFS counts how often it was given. Cost: one `statx` for each repository in a look. Where the disk
  tells no birth time, and for every folder that is no repository, the inode alone decides, as before. Source: state.md
  §4.1; app/internal/sync/moved.go; https://man7.org/linux/man-pages/man2/statx.2.html.
- **D-1172 On a Windows PC the package of npm's Codex says the version.** Where only npm's `codex.cmd` is on the `Path`,
  the `version` in `node_modules/@openai/codex/package.json` beside it counts as the answer of the program. Why: nobody
  starts a `.cmd` (D-866), so a Codex from npm counted as none. An old one was then not seen beside an app that locks,
  and its open session could have got the version of another computer; and nobody told the person to update it. Cost: a
  `.cmd` of another program, such as a version manager's, has no such package and counts as no Codex, as before. Source:
  agents.md §8.5; app/internal/agents/codex/where.go; https://docs.npmjs.com/cli/v11/configuring-npm/folders.
- **D-1173 A server gives up a line of a pack that nobody can get from it.** A file of a data folder that git has by now,
  or that a rule leaves out, is not in the server's next version either, although only a computer or the origin deletes
  files (D-485). Where the server made the current version itself, it says one without the line after `dataSettleMs`. A
  device where such a file is still a line answers `invalid_state` and tries again later. Why: the server kept the line,
  and it refuses to give the file to anybody (D-1164). So no device could take its version. The computer that had said a
  version without the line was told that there is a newer one, which it could not take either. From then on nothing of
  that folder came home: one `git add` of one file there while a training wrote its results was enough. A story of
  random steps found it. Cost: one more version of the folder. A device that hears of the version before it hears of the
  file or the rule asks once more, after `dataRetryMs` at the earliest. A file that a rule leaves out stays on the
  server beside the others until somebody removes it there. Source: data.md §2.1, §4.3; app/internal/data/look.go,
  app/internal/data/disk/place.go.
- **D-1174 A laptop saves the owner's rules before it puts their file aside.** When the owner's version of a rule file
  becomes a conflict copy, or gives way to that of another laptop or to an older one under a lock, its lines are saved as
  the own copy first, with a review. A program that was saving the file goes on in the conflict copy, so that counts for
  a while too. Each request with contents asks the rules as they are on the disk then, also when it is sent again, and a
  file that stays here by now takes none of the others with it. Why: the own copy was made when the other version came.
  The file was gone by then, and the lines came from the last look, or, after a restart, from nowhere, which counted as
  no rules. So a file that the owner had just left out went to the router: once in about 60 runs of a test on a busy
  computer, and always after a restart in that moment. Nine other ways led there, and each has its test. Cost: the state
  is written once more for each rule file that is put aside, which a computer notices that joins with hundreds of
  different ones. After a lock kept a change of the rules back there is a review of the owner's own older version, and
  until the other version comes a review can say that this laptop deleted the file. A folder with an own copy in it that
  Lunafold puts aside as a whole takes no rules along, as before. Source: state.md §10.1; app/internal/sync/apply.go,
  root.go, blobput.go.
