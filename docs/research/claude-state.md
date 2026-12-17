# Claude Code on-disk state, transcripts, resume and hooks: research (retrieved 2026-12-16)

Scope and method

- **Local facts**: Claude Code 2.1.341 (Homebrew) on the owner's Mac (macOS 27 arm64), inspected for structure only
  (entry names, key names, value types, counts, size statistics; no values, prompts, ids or emails). The two live
  sessions on this Mac were run by an editor-bundled 2.1.348, so local transcripts mix CLI versions. Tag: **[L]**.
- **Source**: `@anthropic-ai/claude-code@2.1.351` is only a wrapper now (npm metadata: `bin.claude = bin/claude.exe`,
  unpacked 211,117 B, 8 platform `optionalDependencies`). The code ships in `@anthropic-ai/claude-code-<platform>@2.1.351`
  as a Bun-compiled executable (`package/claude`, 316,924,672 B for linux-x64) whose JavaScript is stored as **bytecode
  plus a string pool**: string literals can be grepped, program logic cannot. Tag **[BIN @offset]** (byte offset in
  `@anthropic-ai/claude-code-linux-x64@2.1.351/package/claude`).
  `@anthropic-ai/claude-agent-sdk@0.3.351` ships readable minified JS and typings and contains the shared
  session-storage module (project-dir naming, transcript writer, chain/leaf resolution, fork, SessionStore, Keychain
  helper). Tags **[SDK @offset]** (byte offset in `package/sdk.mjs`) and **[DTS:line]** (`package/sdk.d.ts`).
- **Docs** (code.claude.com, retrieved today): tags **[D1]..[D20]**, listed under Sources. **[C x.y.z]** = an entry of
  the CHANGELOG (main branch, top entry 2.1.351) under release x.y.z.
- Sync classes used below: **two-way (lease)** = session state, fenced by the session lease; **two-way (CAS)** =
  two-way with per-file compare-and-swap, not tied to one session; **laptop→cloud**; **machine-local** = stays where
  it is (cache, runtime, machine-specific); **never** = must not leave the machine (credentials, account data, secrets).

## Answers

### 1. What lives in `~/.claude` and `~/.claude.json`

#### 1.1 Entries under `~/.claude`

| Entry | Purpose | Scope | Absolute paths | Secrets / account data | Sync class | This Mac / source |
| :- | :- | :- | :- | :- | :- | :- |
| `projects/<enc(cwd)>/<sessionId>.jsonl` | Session transcript, one JSON record per line | session | yes: `cwd` on every message record, tool inputs/results, attachments, file-history keys | account/org UUIDs, user email, account digest, opaque `atis` (see 3.2); no credentials | two-way (lease) | 137 files, 3.10 GB [L]; [D1] |
| `projects/<enc>/<sessionId>/subagents/agent-<agentId>.jsonl` + `agent-<agentId>.meta.json` | Subagent transcripts (every record `isSidechain: true` with `agentId`) and metadata: `agentType, description, toolUseId, parentAgentId, spawnDepth, model, isFork, finished, isBuiltIn, launchedWithDefaults, modelNotNamed, pickedEffortModel, reportTaken, requestNonInteractive, requestShape` | session | yes | as transcript | two-way (lease) | 283 + 278 files, 336 MB [L]; [D1] |
| `projects/<enc>/<sessionId>/subagents/workflows/wf_<id>/agent-<id>.jsonl`, `.meta.json` (`agentType, description, inWorkflowRun, workflowPhase, spawnDepth, model, ...`), `journal.jsonl` (`type, key, label, phase, agentId, sessionId, result, toolsUsed, remoteControlDeviceReport`) | Dynamic-workflow agents and the run journal | session | yes | as transcript | two-way (lease) | 4,096 transcripts = 10.5 GB, 4,086 meta, 797 journals [L] |
| `projects/<enc>/<sessionId>/workflows/wf_<id>.json` (`runId, taskId, workflowName, script, scriptPath, status, phases, logs, result, args, agentCount, totalTokens, totalToolCalls, ...`) and `workflows/scripts/<name>-wf_<id>.js` | Workflow run records and script copies | session | yes (`scriptPath`) | no | two-way (lease) | 793 + 26 files [L] |
| `projects/<enc>/<sessionId>/tool-results/*` (`<id>.txt`, `mcp-<server>-<tool>-<id>.txt`, `.png .pdf .jpg .xlsx .bin`) | Large tool outputs spilled to files, full-size MCP images; transcripts point at them by absolute path | session | referenced by absolute path | whatever a tool printed | two-way (lease) | 1,341 files, 859 MB, median 52.6 KB, max exactly 67,108,864 B (64 MiB) [L]; [D1] |
| `projects/<enc>/<sessionId>/subagents/model-calls/calls.jsonl.record` | Undocumented internal file | session | unknown | unknown | two-way (lease), with the session dir | 6 files [L] |
| `projects/<enc>/<sessionId>/mcp-tasks/` | What a resumed session needs to follow its running MCP tasks | session | unknown | unknown | two-way (lease) | absent [L]; [D1] |
| `projects/<enc>/<sessionId>.jsonl.superseded-<ts>`, `<sessionId>.orphaned-<ts>-<suffix>.jsonl` | An earlier transcript Claude set aside instead of overwriting; not in the picker | session | yes | as transcript | machine-local (keep out of the session namespace; the second form ends in `.jsonl`) | absent [L]; [D1] |
| `projects/<enc(repo root)>/memory/MEMORY.md` + topic files | Auto memory | project (git repository; worktrees and subdirectories share it) | rarely | notes Claude keeps about the user and project | two-way (CAS) | 33 of 101 project dirs, 1,068 files, 13.1 MB [L]; [D3] |
| `projects/<enc>/sessions-index.json` | Legacy session index `{version: 1, originalPath, entries[{sessionId, fullPath, fileMtime, firstPrompt, messageCount, created, modified, gitBranch, projectPath, isSidechain}]}`; the string `sessions-index.json` does not occur in the 2.1.351 binary | project | yes | first prompts | machine-local (ignore) | 8 files [L]; [BIN] |
| `file-history/<sessionId>/<sha256(absolute path)[0:16]>@v<n>` | Pre-edit snapshots for `/rewind`, kept for the 100 most recent checkpoints | session | name derived from the absolute path | file contents | two-way (lease) | 52 dirs (42 match a local transcript), 5,134 backups, 164 MB [L]; [D1], [D11] |
| `file-history/<sessionId>/starter.json` | Undocumented: `by` (53-char opaque string), `now` (same shape or null), `unsent[] {tool_name}`; binary has `starter.json` and `starter_file_failed` beside `"unsent":` | session | no | unknown | two-way (lease), with the session dir | 13 [L]; [BIN @103291494] |
| `tasks/<list-id>/` | Task lists written by TaskCreate/TaskUpdate, one directory per list; team lists `tasks/<team-name>/`; `CLAUDE_CODE_TASK_LIST_ID` names a shared list | session or shared | unknown | no | two-way (lease) when the list belongs to one session, else two-way (CAS) | absent [L] (see 1.4); [D1], [D14], [D15] |
| `plans/*.md` | Plan-mode plan files (or `plansDirectory`, relative to the project root) | session-associated, one global folder | possibly in content | no | two-way (CAS) | absent [L]; [D9] |
| `todos/` | Legacy, "no longer written" | none | none | none | never (ignore) | absent [L]; [D1] |
| `session-env/<sessionId>/` | Env scripts that hooks saved through `CLAUDE_ENV_FILE` (SessionStart, Setup, CwdChanged, FileChanged) | session, machine-specific | likely (virtualenv paths) | possibly env values | never | 1,142 dirs (112 match a local transcript), 13 files, all 0 bytes [L]; [D1], [D4] |
| `shell-snapshots/snapshot-<shell>-<ts>-<rand>.sh` | Aliases, functions and options applied to Bash tool commands; removed on clean exit | machine | yes | possibly env values | never | 1 file, 165 KB, contains the home path [L]; [D1] |
| `sessions/<pid>.json` | Live-session registry, removed when the session exits: `pid, procStart, pidDomain, sessionId, cwd, status, statusUpdatedAt, kind, entrypoint, name, nameSource, nameSince, startedAt, updatedAt, version, messagingSocketPath, peerProtocol, peerFeatures, asksForConvertedSkills`; `status` is one of busy, waiting, idle | machine/process | yes (`cwd`, socket) | no | machine-local | 2 [L]; [D1], [D19] |
| `sessions/<pid>.<hex>.key` | 108-byte printable secret beside each registry file (cross-session messaging peer key, inferred) | process | no | secret | never | 2 [L] |
| `history.jsonl` | Prompt history `{display, pastedContents{<id>: {id, type, content}}, timestamp, project (absolute), sessionId}` | global | yes (`project`) | prompt text | COULD: two-way merge by timestamp, filtered to the space | 170 lines [L]; [D1] |
| `paste-cache/` | Contents of large pastes, for history recall | global | no | text | with `history.jsonl` (COULD) | absent [L]; [D1] |
| `CLAUDE.md`, `rules/`, `settings.json`, `skills/`, `commands/`, `agents/`, `output-styles/`, `workflows/`, `keybindings.json`, `themes/` | User configuration | global | `settings.json` hook commands contain home paths here | `settings.json` `env` (1 of 2 names secret-looking here), `apiKeyHelper` and other command keys | laptop→cloud (sanitized) | `skills/`: 15,251 files, 1.25 GB, almost all `node_modules` incl. platform-native packages [L]; [D1] |
| `agent-memory/<agent>/MEMORY.md` | User-scope subagent memory (`memory: user`) | global | no | notes | two-way (CAS) | absent [L]; [D1] |
| `plugins/` | See 1.2 | global | `installed_plugins.json`, `known_marketplaces.json` | `data/` may hold plugin state | see 1.2 | 2,320 files, 55 MB [L] |
| `uploads/<sessionId>/` | Files and photos attached from the web or mobile app to a Remote Control session; transcripts refer to them by path | session | yes | user files | two-way (lease) | 3 dirs, all match local transcripts [L]; [D1] |
| `dev-mods/<sessionId>/` | Mods Claude wrote during the session | session | unknown | code | two-way (lease), COULD | 2 empty dirs [L]; [D1] |
| `cache/` (`changelog.md`, `my-closed-issues.json`, `model-catalog/<uuid>-<hex>-cc.json` and `.badges.json`) | Caches | machine/account | no | the catalog file name embeds a UUID (account- or org-scoped, inferred) | machine-local | 4 files [L]; [D1] |
| `telemetry/` | Queued telemetry | machine | none | none | machine-local | empty [L] |
| `debug/` (`latest` is a symlink with an absolute target) | Debug logs | machine | yes | logs | machine-local | [L]; [D1] |
| `backups/.claude.json.backup.<ts>` | Copies of `~/.claude.json` (five newest kept) | machine | yes | yes (account data) | never | 5 [L]; [D1] |
| `chrome/chrome-native-host` | Claude in Chrome native-messaging host script | machine | executable path | no | machine-local | 1 [L] |
| `ide/<port>.lock` | IDE lockfiles `{pid, workspaceFolders (absolute), ideName, transport, runningInWindows, authToken (UUID)}` | machine | yes | `authToken` | never | 2 [L] |
| `rm-guard/<hex>/rm` | Generated executable script (shebang) on the Bash tool's PATH; binary: "a script there can run in place of rm" | machine | yes (home path) | no | machine-local | 1, 17 KB [L]; [BIN @102388760] |
| `state/` (`lower-auto-showings-<hex>.json`: an integer; `mcp-discover-verdicts.json`: `{<server>: {modernProtocolVersion, observedAt}}`) | UI and MCP probe state | machine | no | no | machine-local | 2 [L] |
| `mcp-needs-auth-cache.json` `{<server>: {id: 16 hex, timestamp}}` | MCP servers waiting for OAuth | machine | no | no | machine-local | 3 servers [L] |
| `stats-cache.json` (`dailyActivity, dailyModelTokens, modelUsage, hourCounts, longestSession{sessionId, ...}, firstSessionDate, lastComputedDate`) | `/usage` aggregates | machine | no | session ids | machine-local | [L]; [D1] |
| `.last-cleanup` | Retention-sweep timestamp | machine | none | none | machine-local | 24 B [L] |
| `.credentials.json` | Credential store on Linux and Windows; macOS fallback when the Keychain refuses a write | machine | none | yes | never | absent here (Keychain) [L]; [D5] |
| Not present here (docs, strings): `remote-settings.json`, `remote-settings-consent.json`, `policy-limits.json` + `.stamp.json`, `child-logs/` (stays in `~/.claude` even with `CLAUDE_CONFIG_DIR`), `image-cache/` (legacy, up to 2.1.274), `feedback-bundles/`, `feedback/drafts/`, `usage-data/`, `jobs/` and `daemon/` (background sessions), `teams/` (agent teams), `seed-admin/`, `statsig/`, `logs/`, `device-keys.json` | Org policy caches, runtime, legacy | machine | various | `device-keys.json` and the policy stamp are credential- or account-bound | never (`device-keys.json`, policy stamp), machine-local otherwise | [D1], [D15], [D19], [BIN @101484144] |
| 24 backup copies of `CLAUDE.md` / `settings.json` in the root, written by other tools | not Claude's | | | | never (use an allowlist) | [L] |

Outside `~/.claude`: the **session temp directory**. Scratchpad paths are `<tmp>/claude-<uid>/<enc(cwd)>/<sessionId>/scratchpad`
(3,247 transcript records here) or `<tmp>/claude-<uid>/s/<digits>/scratchpad` (31) [L]; `<tmp>` is `/private/tmp` on
macOS and `/tmp` or `$TMPDIR` on Linux; `CLAUDE_CODE_TMPDIR` overrides it and Claude appends `/claude-<uid>/` [D1], [D4].
Pasted and attached images (after 2.1.274) and background-task output files also live there. The scratchpad lives as
long as the transcript [D1]. Transcripts record these absolute paths (`attachment:environment.snapshot.scratchpadDirectory`,
`attachment:task_status.outputFilePath`) [L].

#### 1.2 `plugins/` internals

- `installed_plugins.json`: `{version, plugins: {<plugin>@<marketplace>: [{scope, installPath (absolute), version,
  installedAt, lastUpdated, gitCommitSha, entryDeclarations}]}}` [L]; docs: "records each install with its scope,
  installPath, and version" [D16].
- `known_marketplaces.json`: `{<marketplace>: {source: {source, repo}, installLocation (absolute), lastUpdated,
  autoUpdate?}}` [L], [D16]. Marketplaces hosted on claude.ai are recorded in `known_marketplaces_claudeai.json` [D16].
- `cache/<marketplace>/<plugin>/<version>/` is `${CLAUDE_PLUGIN_ROOT}`; `data/<plugin-id>/` is `${CLAUDE_PLUGIN_DATA}`;
  `marketplaces/<name>/` is the clone; a marketplace added from a local path has no copy and its `installLocation` is
  the path given [D16]. Also present here: `synced/` (claude.ai-synced plugins), `store/` (`usage-rows-queued`),
  caches `blocklist.json`, `install-counts-cache.json`, `plugin-directory-cache-v2.json`, `.last_inuse_sweep`, and 24
  leftover `blocklist.json.<hex>.tmp` files [L]; docs add `.trash/`, `mcpb/`, `installed_plugins.set-aside.*.json`,
  `installed_plugins.unreadable.*.kept`, `data/.set-aside/` [D1].
- **Files holding absolute install paths: only `installed_plugins.json` and `known_marketplaces.json`.** A scan of
  every other file under `plugins/` (excluding `.git`) found none containing the home path [L]. Plugins "load at
  session start from installed_plugins.json and the cache without using the network" [D16].
- Hooks: an enabled plugin can contribute `hooks/hooks.json`; here 1 of 4 enabled plugins has one, holding only a
  `modules` key, so plugins contribute no command hooks [L].

#### 1.3 `~/.claude.json` key groups (94 top-level keys here)

| Group | Keys | Absolute paths | Secrets / account data | Class |
| :- | :- | :- | :- | :- |
| Per-project map `projects` (32 entries, keys are absolute paths) | `allowedTools, mcpServers, enabledMcpjsonServers, disabledMcpjsonServers, mcpContextUris, hasTrustDialogAccepted, hasClaudeMdExternalIncludesApproved, hasClaudeMdExternalIncludesWarningShown, exampleFiles, exampleFilesGeneratedAt, hasUnseenTeamArtifacts, activeWorktreeSession, reactVulnerabilityCache, lastSessionId, lastCost, lastDuration, lastAPIDuration, lastAPIDurationWithoutRetries, lastToolDuration, lastLinesAdded, lastLinesRemoved, lastModelUsage, lastTotalInputTokens, lastTotalOutputTokens, lastTotalCacheCreationInputTokens, lastTotalCacheReadInputTokens, lastTotalWebSearchRequests, lastFpsAverage, lastFpsLow1Pct, lastGracefulShutdown, lastStartTime, lastVersionBase, lastSessionMetrics` | keys and values | MCP `env`/`headers` values, an email-like value somewhere in the map | laptop→cloud for the trust/tool/MCP keys of projects inside the space (keys rewritten, MCP secrets redacted); the rest machine-local |
| User-scope MCP `mcpServers` (28 servers; keys `command, args, env, type, url`; project servers also `headers`) | | yes | email-like and long opaque values in `env` | laptop→cloud, sanitized |
| Account and identity | `oauthAccount` (21 keys: `accountUuid, emailAddress, organizationUuid, organizationName, organizationRole, organizationType, displayName, fullName, billingType, planDisplayName, seatTier, ...`), `userID`, `machineID`, `knownAccounts` (emails, UUID keys), `remoteControlMachineId`; `primaryApiKey` and `customApiKeyResponses` exist in 2.1.351 strings (absent here) | no | yes | never |
| Account- or org-keyed state (UUID keys or values) | `apiCreditLinkStatusCache, fableOverageConsentV2, groveChoiceSeenAt, groveConfigCache, hasShownOpus45Notice, hasShownOpus46Notice, passesEligibilityCache, passesLastSeenByOrg, s1mAccessCache, privacyCheckupCache, cachedUsageUtilization, cachedArtifactRoster, clientDataCacheSlots, githubWebConnectionStatusCache, lowerAutoWindowAnsweredBy, lowerAutoWindowAskedOf, lowerAutoWindowToldTo` | no | account/org UUIDs | never |
| Feature-flag and model caches | `cachedFeatureFlags(+At)` and `cachedGrowthBookFeatures(+At)` (1,883 keys each; contain absolute paths and UUIDs), `cachedStatsigGates, cachedDynamicConfigs, cachedExperimentData, cachedExperimentFeatures, additionalModelCostsCache, additionalModelOptionsCache, additionalModelOptionsAnsweredAt, modelAccessCache, orgModelDefaultCache, autoCompactWindowsCache, autoCompactWindowsBeforeAuto, cachedExtraUsageDisabledReason, cachedChromeExtensionInstalled, changelogLastFetched, closedIssuesLastChecked` | some | some | machine-local |
| Paths | `githubRepoPaths` (repo → absolute paths), `appleTerminalBackupPath` | yes | no | machine-local |
| UI, onboarding, migrations, counters | `hasCompletedOnboarding, lastOnboardingVersion, lastReleaseNotesSeen, numStartups, firstStartTime, claudeCodeFirstTokenDate, migrationVersion, tipsHistory, tipsHistoryByCommand, tipLifetimeShownCounts, seenNotifications, announcementImpressions, feedbackSurveyState, promptQueueUseCount, skillUsage, pluginUsage, claudeAiMcpEverConnected, mcpNeedsAuthNoticed, remoteControlChosenLinks, remoteControlSurfacesSeen, replBridgePlaceholders, ...` (plus `*Seen*`, `*Dismissed`, `*MigrationComplete`, `unpin*LaunchEffort` flags) | no | no | machine-local |
| Documented global preferences [D9 "Global config settings"] | `autoConnectIde, autoInstallIdeExtension, claudeInChromeDefaultEnabled, copyFullResponse, copyOnSelect, defaultToAgentsView, diffTool, externalEditorContext, leftArrowOpensAgents, permissionExplainerEnabled, prStatusFooterEnabled, showNotificationPreviews, teammateDefaultModel` | no | no | machine-local (terminal UI only) |

Docs: `~/.claude.json` "Holds account details, per-project trust decisions, your personal MCP servers, and UI toggles";
Claude creates it when missing [D1]. Concurrent sessions used to revert each other's writes to it [C 2.1.259].

#### 1.4 To-dos and plans in 2.1.x

- **Task tools**: `TaskCreate`, `TaskGet`, `TaskUpdate`, `TaskList` (or legacy `TodoWrite` with
  `CLAUDE_CODE_ENABLE_TASKS=0`) are provided by default **only on Opus 4.7, Sonnet 4.6, Haiku 4.5 and earlier models**
  (v2.1.268+); other models need `CLAUDE_CODE_ENABLE_TODO_TOOLS=1`, `--allowedTools TaskCreate`, `--tools ...` or the
  SDK `allowedTools`/`tools` options; background and cloud sessions get them on every model [D13 "Task tool
  availability"]. This is why this Mac, running newer models, has no `tasks/` directory.
- **Storage**: `~/.claude/tasks/`, "one directory per list" [D1]; agent-team lists at `~/.claude/tasks/{team-name}/`
  [D15]; `CLAUDE_CODE_TASK_LIST_ID=<name>` shares a named list across sessions [D14], [D4]; `claude purge` removes
  "per-session `tasks/`" entries [D1] and the retention sweep covers `tasks/` [C 2.1.117]. The default list id of a
  solo session and the file layout inside a list directory are **not documented (unverified)**; "per-session" suggests
  one list per session id.
- **Legacy `todos/`**: no longer written [D1]. `TodoWrite` state therefore exists only in the transcript (the
  tool_use inputs) and in `attachment` records of type `todo_reminder` (`content[] {content, status, activeForm}`,
  `itemCount`; 280 here) [L].
- **Plans**: plan mode writes plan files to `~/.claude/plans/` unless `plansDirectory` (a path relative to the project
  root) is set; Claude falls back to `~/.claude/plans` when the path resolves outside the root or contains a backslash
  on macOS/Linux [D9]. Files are named after the prompt plus random words, e.g. `fix-auth-race-snug-otter.md`
  [C 2.1.111]; forked conversations get their own plan file [C (fix "forked conversations sharing the same plan
  file")]. Transcript records carry a `slug` field (lowercase words joined by `-`); binary strings `planSlugCache` and
  `slugsInDefault` sit next to `plansDirectory` [BIN @98947523], which suggests plan files are keyed by that slug
  (**unverified**). `claude purge` does not list `plans/`; the retention sweep deletes old plan files [D1].

#### 1.5 Per-project auto memory

- Location: `~/.claude/projects/<project>/memory/` with a `MEMORY.md` index (first 200 lines or 25 KB loaded at session
  start) and topic files. "The `<project>` path is derived from the git repository, so all worktrees and subdirectories
  within the same repo share one auto memory directory. Outside a git repo, the project root is used instead." [D3]
  So the memory directory is `enc(repository root)`, while transcripts use `enc(cwd)`.
- Relocation: `autoMemoryDirectory` in any settings scope (absolute path or `~/...`; a project-scope value is honoured
  under the workspace-trust rule) [D3]; or `CLAUDE_CODE_PROJECT_DIR_NAME` beside `CLAUDE_CONFIG_DIR` (v2.1.234+), which
  puts transcripts and memory under `<config dir>/projects/<name>/` [D2], [D3], [D4].
- Switches: `autoMemoryEnabled: false`; `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` (`0` forces it on) [D3], [D4].
- The retention sweep keeps memory files (since 2.1.228) [D1]. Claude stamps a `modified` frontmatter field on writes [D3].
- Subagent memory: `.claude/agent-memory/<agent>/` (project, in the repo) and `~/.claude/agent-memory/<agent>/` (user) [D1].
- Transcripts reference memory files by absolute path (`attachment:instructions.files[type AutoMem].path`) [L].

#### 1.6 `CLAUDE_CONFIG_DIR`

- Supported: "Override the configuration directory (default: `~/.claude`). All settings, session history, and plugins
  are stored under this path." Settable in the shell, user settings or managed settings (absolute path), ignored in
  project and local settings [D4].
- Moves: `settings.json` to `$CLAUDE_CONFIG_DIR/settings.json` and `.claude.json` to `$CLAUDE_CONFIG_DIR/.claude.json`
  (SDK `Cse()`: `globalConfig = join(dir || homedir, ".claude.json")`, `userSettings = join(dir || ~/.claude,
  "settings.json")` [SDK @1388814]); `projects/` (transcripts, auto memory), `plugins/`, `.credentials.json` (also the
  macOS fallback file) [D5], [D1]; the macOS Keychain service name gains a `-<sha256(dir)[0:8]>` suffix [D5], [SDK
  @1392907].
- Does not move: `child-logs/` [D1]; the temp/scratchpad directory (`CLAUDE_CODE_TMPDIR`) [D4]; managed settings;
  Anthropic profiles in `~/.config/anthropic` ("Console sign-ins without an API key" live outside the config dir) [D5].
- Related: `CLAUDE_CODE_PROJECT_DIR_NAME` is honoured only with `CLAUDE_CONFIG_DIR` [D2];
  `CLAUDE_SECURESTORAGE_CONFIG_DIR` overrides the directory the Keychain suffix is derived from [SDK @1392907].
- The SDK uses it itself: resuming from a `SessionStore` writes the transcript into a temporary config dir
  (`claude-resume-<random>` under the OS temp dir), seeds it with credentials (the config dir's `.credentials.json`, or,
  when `CLAUDE_CONFIG_DIR`, `ANTHROPIC_API_KEY` and `CLAUDE_CODE_OAUTH_TOKEN` are all unset, the Keychain item read
  with `security find-generic-password`), `.claude.json`, `.config.json`, `.claude<suffix>.json` and a sanitized
  `settings.json`, and deletes it at the end of the run [SDK @1398764 to @1399700], [D18].

### 2. Project-directory naming

Agent SDK 0.3.351, `package/sdk.mjs` around offset 757,400 to 757,900 (identical copy in `core-9zpjbbx1.mjs` @216111);
hash at @211434:

```js
var bo=200;
function q$e(e){return Math.abs(nT(e)).toString(36)}
function hl(e){return e.replace(/[^a-zA-Z0-9]/g,"-")}
function _l(e){let t=hl(e);if(t.length<=bo)return t;return`${t.slice(0,bo)}-${q$e(e)}`}
var ST=143, Z$e=/* memoized; false unless platform==="linux" and no --session-mirror flag;
   lstat(<configDir>/projects/"x".repeat(144)) throws ENAMETOOLONG -> true */;
function zi(e){let t=ap()??_l(e);if(t.length<=ST||!Z$e())return t;
  let n=`-${ch("sha256").update(e).digest("hex").slice(0,16)}`;return t.slice(0,ST-n.length)+n}
function nT(e){let t=0;for(let n=0;n<e.length;n++)t=(t<<5)-t+e.charCodeAt(n)|0;return t}
```

1. **enc confirmed**: `path.replace(/[^a-zA-Z0-9]/g, "-")` on the absolute working directory. JS strings are UTF-16, so
   every code unit outside the set becomes `-`: a character outside the BMP becomes `--`, a precomposed `é` one `-`, a
   decomposed `e` + combining accent `e-`. No Unicode normalization is applied (whatever `process.cwd()` returns).
2. **Length cap**: if the encoded name is longer than 200, it becomes `name[0:200] + "-" + base36(|h|)`, with `h` the
   32-bit signed `h = h*31 + codeUnit` over the UTF-16 code units of the **original** path (Java `String.hashCode`;
   the typings call it "a portable djb2 hash" [DTS:7774-7778] but the code multiplies by 31). `Math.abs(-2^31)` is
   2147483648 (JS number), base36 `zik0zk`. Maximum length 208.
3. **Linux short-name filesystems**: on Linux only, if the name is longer than 143 and a probe in
   `<configDir>/projects` shows 144-character names fail with `ENAMETOOLONG` (eCryptfs-style limits), the name becomes
   `name[0:126] + "-" + sha256(path).hex[0:16]` (143 characters).
4. **Override** `ap()`: `CLAUDE_CODE_PROJECT_DIR_NAME` (1-64 letters, digits, `-`, `_`; not a Windows device name;
   only with `CLAUDE_CONFIG_DIR`; read once from the launch environment) [D2], [SDK `rF()`, `ZR()`].

Docs agree: "`<project>` is your working directory path with non-alphanumeric characters replaced by `-`. For a working
directory whose converted name exceeds 200 characters, Claude Code truncates the name to 200 characters and appends a
hash of the full path" [D2]; >200-character paths used to collide [C 2.1.224]. The CLI binary's own copy is bytecode
and cannot be read, but the SDK module is the shared session-storage code and the docs state the same rule.
Local: 101 project dirs, all `[A-Za-z0-9-]`, longest 129 characters, none over 200 [L].
Lookup by id does not need enc: since v2.1.223 `--resume <id>` searches the current project dir and its worktrees, then
every other project dir, and resolves only if exactly one other project holds a transcript with messages for that id [D2].

### 3. Transcript schema

#### 3.1 Envelope

Message records (`user`, `assistant`, `attachment`, `system`) carry `parentUuid` (UUID or null), `isSidechain`, `uuid`,
`timestamp`, `type`, `userType`, `entrypoint`, `cwd` (absolute path), `sessionId`, `version`, `gitBranch`, `slug`,
`dataFlowOn`, and `agentId` (17 hex) in subagent files. Metadata records carry `type` and `sessionId` and no
`uuid`/`parentUuid` (except `custom-title`). In all 137 main transcripts every `sessionId` equals the file name [L].
Several `assistant` records can share one `message.id` (one API response split across records; the SDK regroups them
by `message.id` [SDK @838816]); 4,863 assistant records have `stop_reason: null` [L].

#### 3.2 Record types

Counts and byte shares from all main and subagent transcripts here (420 files, 3.43 GB, 0 unparseable lines) [L].
"Links" = uuid/parent fields; "Paths" = fields carrying absolute paths; "Account" = credential/account material (shape
only).

| Type | n | Bytes | Links | Paths | Account / credential material |
| :- | -: | -: | :- | :- | :- |
| `user` | 84,340 | 45.1 % | `parentUuid, uuid, promptId, turnPromptId, turnAttributionKey, sourceToolAssistantUUID, sourceToolUseID`, `message.content[tool_result].tool_use_id`, `mergedSendUuids[], summarizedTurnPromptUuids[]` | `cwd`, message text and tool_result content, `toolUseResult.{filePath, file.filePath, scriptPath, transcriptDir, stdout, content, originalFile, oldString, newString}` | none seen |
| `assistant` | 147,584 | 18.9 % | `parentUuid, uuid, requestRef, serverClassifierRequest` (UUIDs), `message.id`, `requestId`, `message.content[tool_use].id`, `wireToolInputs` keyed by tool_use id | `cwd`, `tool_use.input.{file_path, path, command, content, script, scriptPath, code}`, `wireToolInputs.*.path` | none seen (`quotaLimits`, `apiErrorParams` objects not inspected in depth) |
| `api-request-blob` | 29,870 | 12.9 % | `hash` (64 hex) | inside `message.content` | none |
| `file-history-snapshot` | 10,773 | 11.5 % | `messageId`, `snapshot.messageId` | **object keys** of `snapshot.trackedFileBackups` (absolute or relative), `realParentDir` | none |
| `attachment` (41 kinds) | 55,804 | 5.7 % | `parentUuid, uuid`, `attachment.toolUseID, source_uuid, delivery_id` | `attachment.filename, displayPath, content.file.filePath, snapshot.workingDirectory, scratchpadDirectory, additionalWorkingDirectories[], files[].path, skillDir, paths[], outputFilePath, command`, `rendered[].content` | `credential_org`: `organizationUuid`; `session_context`: `context.userEmail` (string, in 340 records) |
| `api-request` | 48,239 | 2.3 % | `id, base` (UUIDs), `tail[]` (64-hex blob hashes), `shapeHash`, `requestDigest` | none | `account`: 64 lowercase hex characters (a digest, not a credential) |
| `api-request-shape` | 583 | 1.3 % | `shapeHash` | `shape.system[].text` (system prompt with paths) | none |
| `data-flow-records` | 55,871 | 0.8 % | `records[].{tool_use_id, mark_sent_by (UUID), event_id}` | none seen | none |
| `queue-operation` | 35,501 | 0.6 % | `commandUuid, deliveryId` | `content` (queued prompt) | none |
| `last-prompt` | 32,219 | 0.2 % | `leafUuid` | `lastPrompt` (prompt text) | none |
| `bridge-session` | 21,441 | 0.2 % | `bridgeSessionId` ([A-Za-z0-9_] string), `lastSequenceNum` | none | `ownerAccountUuid, ownerOrganizationUuid` (UUIDs) |
| `ai-title` | 31,814 | 0.1 % | none | none | none |
| `session-owner` | 19,242 | 0.1 % | none | none | `accountUuid, organizationUuid` (UUIDs), `via` (null or a 5-letter lowercase enum), optional `restricted[]` (SDK keeps only `ldr`) [SDK @869832] |
| `atis-latch` | 31,476 | 0.1 % | none | none | `atis`: empty (29,311), 16 lowercase hex (2,115) or a 230-character string over `[A-Za-z0-9._-]` (53); undocumented, treat the long form as sensitive |
| `mode` / `permission-mode` / `agent-setting` | 24,830 / 21 / 6,875 | 0.1 % | none | none | enums only |
| `frame-link` | 10,853 | < 0.1 % | none | `path` | none (`frameUrl` URL) |
| `file-history-delta` | 2,425 | < 0.1 % | `messageId, snapshotMessageId` | `trackingPath` (absolute or relative), `backup.realParentDir` | none |
| `api-request-route` | 2,103 | < 0.1 % | none | none | `provider` and `credential` are **enums**: provider in anthropic, customEndpoint, bedrock, vertex, foundry, anthropicAws, mantle, gateway (else `other`, `unrecorded`); credential in login, key, token, cloud, gateway, none (else `other`, `unrecorded`) [SDK @870865]; local values are 5/10 and 9/10 lowercase letters, consistent with that |
| `artifact-autoreact-ledger` / `artifact-comment-monitor` | 802 / 69 | < 0.1 % | artifact UUID keys | none | ledger: `accountUuid` |
| `cost-state` | 181 | < 0.1 % | none | none | none |
| `tools-used`, `derived-from` (`sessions[] {id, started, type, via}`), `data-flow-incomplete`, `fork-context-ref` (`agentId, parentSessionId, parentLastUuid, contextLength`) | 250, 34, 27, 1 | < 0.1 % | as listed | none | none |
| `system` / `compact_boundary` | 208 | < 0.1 % | `parentUuid: null`, `logicalParentUuid`, `compactMetadata` anchors (3.3) | `cwd` | `compactMetadata.preCompactOrganizations[]` (org UUIDs) |
| `system` / `api_error` (84), `informational` (73), `local_command` (14), `turn_duration` (12), `away_summary` (2) | | | `parentUuid, uuid` | `cwd`; `local_command.contextUsage.memory_files[].path` | none |

Types present in the 0.3.351 SDK code but not seen here: `custom-title` (`customTitle, uuid, timestamp`), `tag`,
`relocated` (`relocatedCwd`, an absolute path, after `/cd`), `content-replacement` (`replacements[]`),
`hybrid-organization` (`organizationUuid`), `curious-sprout`, `isolation-latch` (`side`), `history-suppression`,
`host-row`, legacy `progress`; system subtypes `model_refusal_fallback`, `subagent_file_changes`; SDK stream message
`mirror_error` [SDK @876211, @879986 to @881474]. The 41 attachment kinds seen include `prompt_snapshot`,
`deferred_tools_record`, `skill_listing`, `queued_command`, `instructions`, `file`, `environment`, `session_context`,
`credential_org`, `todo_reminder`, `task_status`, `compact_file_reference`, `hook_*`, `edited_text_file`,
`remote_session_change` [L]. Unknown types must be preserved byte for byte (DESIGN §0 already says so).

#### 3.3 Compaction

- A `system` record with `subtype: "compact_boundary"`, `parentUuid: null` (a new chain root), `logicalParentUuid` (the
  pre-compaction leaf), `content`, `level`, `isMeta`, and `compactMetadata {trigger (manual or auto), preTokens,
  postTokens, durationMs, cumulativeDroppedTokens, precomputed, preservedSegment {headUuid, anchorUuid, tailUuid} or
  preservedMessages {uuids[], allUuids[], anchorUuid}, runningTurnPrompt, runningTurnSends {openerUuid, uuids[],
  summarisedOnly[]}, preCompactDiscoveredTools[], preCompactArtifactReadVersions[], preCompactOrganizations[],
  skillDenies[]}` [L].
- All 208 local boundaries have `parentUuid: null` and a `logicalParentUuid`; the next record with a uuid is chained to
  the boundary: an `attachment` (re-injected context, 187 cases) or the summary `user` record with
  `isCompactSummary: true` (21) [L].
- Resume restores "the last compaction's summary, the messages that compaction left unsummarized, and every message
  since" [D2]; the SDK chain builder relinks the preserved segment through the anchors [SDK @836520]. Pre-compaction
  records stay in the file unless `CLAUDE_CODE_TRANSCRIPT_LOCAL_GC` trims them [D4]. `getSessionMessages` returns the
  post-compaction chain; the full raw history is only in the file [D18]. So "compact on laptop, resume in cloud" yields
  the same context if every record (boundary, attachments, summary, preserved segment) is synced.

#### 3.4 How resume finds the leaf

- SDK chain resolver [SDK @836520 to @838816]: index records by uuid; position = file order (tool_result `user` records
  and some attachments inherit their parent's position); candidate leaves = records that are not `isSidechain`, not
  `teamName`, not `progress`, not `fork_briefing` attachments, and that no non-sidechain record names as `parentUuid`;
  take the latest by position and walk `parentUuid` up to the nearest `user`/`assistant` record; fallback: the latest
  non-sidechain, non-meta user/assistant terminal record. Then walk parents to the root and regroup split parallel
  tool calls (`hv()`). This code never reads `last-prompt` (no `leafUuid` in `sdk.mjs`).
- CLI: binary strings describe a **resume checkpoint** tied to `"leafUuid":` ("/clear: withdrew the resume checkpoint
  in the transcript it left", "Exit re-stamp through the storage backend failed", "Exit line owed to the transcript
  was not appended ...") [BIN @107115025], and [C 2.1.335] fixed "`/exit` in an idle terminal hiding turns made in
  another terminal when the session was resumed". So an exit-time `last-prompt` re-stamp can influence which leaf a
  later resume uses. The exact CLI rule is bytecode: **unverified**.
- Local: 32,219 `last-prompt` records in 137 files (written repeatedly, at least at turn boundaries and exit), always
  after the record they name. The last `leafUuid` equals the latest terminal record in 126/137 files, names an
  ancestor on the active chain in 11/137 (records were appended after it), and never names an off-chain record [L].
- Rewind in the terminal keeps both branches in the file: the rewound branch is saved "together with" the next prompt,
  and rewound messages return if you exit before that [D11]; this matches a file-order leaf rule. The editor's
  "Rewind session to here" (v2.1.339+) instead replaces the session with a copy and archives the original [D11].

#### 3.5 Sidechains, subagents and workflows

- Main transcripts here contain no sidechain records (253,425 message records, all `isSidechain: false`); subagent
  records live in `<sessionId>/subagents/agent-<agentId>.jsonl` (29,085 records, all `isSidechain: true` with `agentId`) [L].
- Links to the parent: `agent-<id>.meta.json` `toolUseId` (the Agent tool_use in the parent), `parentAgentId`,
  `spawnDepth`; `fork-context-ref` records for forked agents; the SubagentStop hook gets `agent_transcript_path` [DTS].
- Workflows: run record `<sessionId>/workflows/wf_<id>.json` + `scripts/`, agents under `subagents/workflows/wf_<id>/` [L].
- A `SessionStore` mirrors subagent files under `subpath: "subagents/agent-<id>"` and restores them on resume through
  `listSubkeys` [D18].

#### 3.6 File history

- `file-history-snapshot` (one per checkpoint; `messageId` = the user message's uuid; `isSnapshotUpdate` for updates)
  holds `snapshot.trackedFileBackups {<path>: {backupFileName, version, backupTime, realParentDir}}`;
  `file-history-delta` (`trackingPath`, `backup {...}`, `snapshotMessageId`) records one file's change without
  rewriting the map (transcripts shrank "up to 79x in edit-heavy sessions" [C 2.1.208]).
- Backup file = `~/.claude/file-history/<sessionId>/<backupFileName>`, with **`backupFileName = sha256(absolute
  path).hex[0:16] + "@v" + version`**: verified on 349,934 of 349,937 absolute keys [L]. `null` = the file did not
  exist before the edit (387,170 entries). 35 % of keys are absolute, 65 % relative (to the cwd, inferred) [L]. 20 % of
  referenced backups no longer exist: only the 100 most recent checkpoints keep snapshots, plus each file's first
  snapshot [L], [D1], [D11].
- Switches: `CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING=1`, `fileCheckpointingEnabled` [D4]; SDK `enableFileCheckpointing`
  cannot be combined with a `SessionStore` [D18].

#### 3.7 queue-operation

Prompts typed while a turn runs. Here: `enqueue` 17,755, `dequeue` 12,773, `remove` with reason `absorbed_mid_turn`
4,947, `delivered_to_agent` 10, no reason 20 [L]. `content` is the queued prompt; `commandUuid`/`deliveryId` link to the
`queued_command` attachment (`delivery_id`, `source_uuid`) that delivers it; the SDK de-duplicates mid-turn absorbed
sends [SDK @831453]. An `enqueue` with no later `dequeue`/`remove` is a pending queued prompt.

#### 3.8 api-request, api-request-blob, api-request-shape

Claude now records what it sent the model ("the system prompt, tool definitions, request parameters, the instruction
files it loaded" [D1]): `api-request` per request (`params {model, max_tokens, betas[], thinking, context_management,
output_config}`, `thread {type, previous_message_id}`, `cacheControl[]`, `base` = an earlier request, `tail[]` = hashes
of message blobs added since, `shapeHash`, `requestDigest`, `account` digest, `querySource`); `api-request-blob` =
de-duplicated message payloads (`hash` + `message {role, content[]}`); `api-request-shape` = system prompt + tool list
per `shapeHash`; plus `attachment:prompt_snapshot`. Share of bytes: 12.9 % + 2.3 % + 1.3 % (+ 1.5 % prompt_snapshot) of
main and subagent transcripts; 15.9 % + 3.0 % + 1.6 % in a 300-file sample (728 MB) of workflow-agent transcripts [L].
No documented switch turns them off (binary: "Saving of API requests is paused until a clean-up retry works"
[BIN @107115025]). Lunafold only needs to preserve them.

#### 3.9 Size statistics (this Mac)

| Set | Files | Total | Median | p95 | Max |
| :- | -: | -: | -: | -: | -: |
| Main transcripts | 137 | 3.10 GB | 214 KB | 92.1 MB | 1.26 GB |
| Subagent transcripts | 283 | 336 MB | 449 KB | 3.76 MB | 30.6 MB |
| Workflow-agent transcripts | 4,096 | 10.54 GB | 1.40 MB | 9.75 MB | 95.9 MB |
| tool-results | 1,341 | 859 MB | 52.6 KB | 2.67 MB | 64 MiB |
| Auto memory files | 1,068 | 13.1 MB | 7.6 KB | 32.5 KB | 682 KB |
| All of `projects/` | 13,554 | 14.95 GB | | | |
| `file-history/` | 5,147 | 164 MB | | | |

Lines in main transcripts: 611,009; median 657 B, p99 60.2 KB, **max 24.1 MB**; 5,812 lines over 64 KiB, 168 over 1 MiB [L].

#### 3.10 Is a transcript append-only?

Mostly appended, but not strictly:

1. **Tail truncation in place**: after a streaming error Claude drops a line by truncating the file in place
   [C 2.1.69]; binary: "Skipping tombstone removal: the row stays in the session file. It is outside the last 64 KiB
   ...", "session file too large", "Tombstone removal abandoned: tail read failed" [BIN @107115025].
2. **`CLAUDE_CODE_TRANSCRIPT_LOCAL_GC=1`** (opt-in, `-p`/SDK sessions, v2.1.287+): after each compaction, once the file
   exceeds 5 MB, the history before that compaction is removed (skipped below a 10 % gain since 2.1.296) [D4]; done by
   staged rewrite and rename with an "ifUnchangedThrough" precondition [BIN]; it once lost messages "when another
   process rewrote the file while it was being trimmed" [C 2.1.323].
3. **Set aside and replace**: `<id>.jsonl.superseded-<ts>`, `<id>.orphaned-<ts>-<suffix>.jsonl` [D1]; a background-job
   probe now sets a transcript aside instead of deleting it [C 2.1.196].
4. **Editor "Rewind session to here"** replaces the session with a copy [D11].
5. **Deletion**: the retention sweep removes transcripts, subagent dirs, file history, tasks, plans and more after
   `cleanupPeriodDays` (default 30, minimum 1) [D1]; `claude purge`; SDK `deleteSession()`.
6. **Other writers append**: SDK `renameSession()`/`tagSession()` append `custom-title`/`tag` records [SDK];
   two processes resuming one session both append, and "messages from one of them can be missing" later [D2].
7. Writer details: the SDK writes 0600 files in 0700 directories, buffering up to 256 KiB per write; flag `w` (full
   rewrite) is used for fork/materialize [SDK @757172]. File-history pruning deletes backup files [D1].

### 4. Turn-state detection from the transcript tail

Compute the leaf (3.4), then classify. Evidence: tail classes over all local transcripts [L]; field names from records
and [D6], [D12].

| State | Rule (on the active chain) | Local evidence |
| :- | :- | :- |
| Idle | Leaf is `assistant` with `stop_reason` `end_turn` (or `stop_sequence`, `refusal`), no unanswered tool_use; trailing records may be `system/turn_duration`, `system/informational`, `system/away_summary`, attachments, `last-prompt`, `ai-title`, `mode`, `file-history-*`, `queue-operation` without a pending `enqueue` | 128/137 main and 275/283 subagent tails end on `end_turn`; 1 on `stop_sequence`; after the leaf: nothing (83), attachments (37), `system/informational` (12), `turn_duration` (3) |
| Mid-turn: prompt without reply | Leaf is a non-meta `user` whose content is a prompt (not `tool_result`) | 5/137 main |
| Mid-turn: tool running or awaiting permission | Leaf `assistant` with `stop_reason: "tool_use"` whose tool_use ids have no `tool_result` yet | the transcript cannot tell "running" from "awaiting permission" |
| Mid-turn: model call pending | Leaf `user` holding `tool_result` blocks; or `assistant` with `stop_reason: null` (record still streaming) | 3 subagent tails with `null` |
| Awaiting permission | Not in the transcript until decided. Use `claude agents --json` (`status: "waiting"`, `waitingFor: "permission prompt"`) [D19], the PermissionRequest hook, or Notification `permission_prompt` (after about 6 s) [D6]. After the decision the tool_result `user` record carries `permissionDecision {decision, reasonType, source}`; denials add `toolDenialKind`, `toolDenialBeforeRun` | keys present [L] |
| Interrupted | `user` with `interruptedByCancel: true`, and/or text `[Request interrupted by user]` / `[Request interrupted by user for tool use]` (both literals in the 2.1.351 binary); the Interrupt hook fires and Stop does not [D6] | 3 `interruptedByCancel`, 149 interrupt-text records; 3/137 main and 5/283 subagent tails |
| Stream aborted | `assistant` with `isAbortedMidStream: true`, `streamCutCause`, `staysIfReplyIsCut`, `failedResponseHadNoToolCall` | 3 / 3 records |
| API error | `system/api_error` per retry (`retryAttempt, maxRetries, retryInMs, error {message, formatted, isNetworkDown, connection, noResponse, rateLimits}`); a final synthetic `assistant` with `isApiErrorMessage: true`, `apiError, apiErrorStatus, apiErrorType, apiErrorCode, apiErrorParams, error` ends the turn; StopFailure fires instead of Stop [D6] | 84 / 31 records |
| Deferred (headless only) | PreToolUse `defer`: the turn ends with `stop_reason: "tool_deferred"`, the pending tool_use stays in the transcript [D6] | none |
| Queued prompts | `queue-operation` `enqueue` without a later `dequeue`/`remove` | 3.7 |

Caveat: "The transcript file is written asynchronously and may lag the in-memory conversation" [D6]: decide turn end
from hooks (`last_assistant_message` on Stop) or after the file settles, not from a single read.

### 5. Resume semantics

- **CLI flags** [D10], [D2]: `--resume`/`-r <id | name | absolute .jsonl path>` (picker without an argument);
  `--continue`/`-c` (most recent session in the cwd; skips `-p`, SDK and `/loop` sessions unless `-p --continue`);
  `--fork-session` ("create a new session ID instead of reusing the original", with `--resume`/`--continue`);
  `--session-id <uuid>` (start with that id); in-session `/resume` and `/branch`.
- **Same id, same file: yes.** `CLAUDE_CODE_SESSION_ID` "On `--resume <session-id>` ... receives the resumed ID" [D4];
  two resumers "both write to one transcript" [D2]; 13 local transcripts were written by more than one CLI version and
  all their records carry the file's session id [L]. Exceptions: SDK resume from a `SessionStore` runs on a temporary
  copy [D18]; MCP subprocesses may keep the startup id on `--continue` [D4].
- **Restored**: history (post-compaction), model, permission mode (terminal resume by id, name or `--continue`, not
  `-p`), an active goal, session-scoped scheduled tasks; background Bash/monitor tasks are not restored and unfinished
  background agents/workflows appear as "didn't finish"; flags such as `--system-prompt` must be passed again [D2].
- **Dangling tool_use**: "Fixed resume after the previous process died while a tool was running: the last prompt is no
  longer rewritten, and the interrupted tool call is kept and marked interrupted" [C 2.1.265]; "an unpaired tool_use
  block left in the transcript when a tool aborted mid-response" was fixed [C 2.1.218]. Without help, "Claude Code
  leaves the interrupted turn as it is, and your next prompt drives the conversation" [D12]. Whether a synthetic
  tool_result is written into the file is **unverified**.
- **Built-in continuation** [D4]: `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` "automatically resume[s] if the previous
  session ended mid-turn. Used in SDK mode"; it sends `CLAUDE_CODE_RESUME_PROMPT` (default `Continue from where you left
  off.`); `CLAUDE_CODE_RESUME_INTERRUPTED_TURN_MAX_AGE_MS` (v2.1.211+; default no limit, but API-error turns expire
  after 6 h); `CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS=1` (v2.1.309+) keeps cut-off tool calls instead of dropping them.
  For `-p`: SIGTERM leaves the turn unfinished (exit 143), records a running command as killed and leaves a permission
  prompt unanswered; SIGINT or SDK `interrupt()` ends the turn first [D12].
- **cwd**: the CLI finds an id from any directory (v2.1.223+) [D2]; a `SessionStore` key derives from the cwd, so
  store-based resume needs a matching cwd [D17], [D18]; `/cd` relocates a session to the new directory's storage
  (`relocated` record) [D2], [SDK]. Which cwd a session resumed by id from another directory runs in, and where its new
  records go, is not documented (**unverified**).
- **Agent SDK options** [DTS]: `resume?: string` (2351), `continue?: boolean` (1799, exclusive with `resume`),
  `forkSession?: boolean` (1921: "resumed sessions will fork to a new session ID rather than continuing the previous
  session"), `sessionId?: string` (2357; with `resume`/`continue` only together with `forkSession`),
  `resumeSessionAt?: string` (2365: "only resume messages up to and including the message with this UUID"; any chain
  UUID), `resumeDropsTurn?: string` (guard; refusals start with `Resume rejected by --resume-drops-turn:`); both are
  "PRINT/HEADLESS LANE ONLY: ... An interactive `claude --resume` boot ... ignore[s] both options";
  `persistSession` (2037, default true); `sessionStore` (alpha). Functions: `listSessions, getSessionInfo,
  getSessionMessages, getSubagentMessages, listSubagents, forkSession, renameSession, tagSession, deleteSession,
  archiveSession, importSessionToStore` [DTS:153-1306]. `forkSession` rewrites `sessionId`, remaps every uuid, adds
  `forkedFrom {sessionId, messageUuid}` and re-emits session-scoped records (`session-owner` when restricted,
  `api-request-route`, `atis-latch`, `tools-used`, data-flow, `derived-from`, `relocated`, a `custom-title` ending in
  "(fork)") [SDK @879986 to @881474].
- **Does a running TUI re-read its transcript?** No evidence that it reloads appends made by other processes: an idle
  terminal's `/exit` used to hide turns made in another terminal [C 2.1.335]; resume no longer re-reads the whole
  transcript on the first message [C 2.1.268]; the file lags the in-memory conversation [D6]. Treat a running TUI as
  appending from its own memory only.
- **`/resume` inside a TUI** loads the chosen transcript from disk at that moment (it "offers to summarize stale, large
  sessions before re-reading them" [C 2.1.117]), so it sees other processes' appends; but the picker excludes the
  current session [C 2.1.73], and `/resume <own id>` is **unverified**.
- Sessions created with `-p` or the SDK are left out of the picker and `--continue` but can be resumed by id [D2].
  A "Resume this conversation?" cost dialog can appear on interactive resume of a long conversation after a long break
  or on another model [D2].

### 6. Hooks

**Events** (`HOOK_EVENTS`, 35 [DTS:1068]; same list in [D6]): PreToolUse, PostToolUse, PostToolUseFailure,
PostToolBatch, Notification, UserPromptSubmit, UserPromptExpansion, SessionStart, SessionEnd, Stop, StopFailure,
Interrupt, SubagentStart, SubagentStop, PreCompact, PostCompact, PreModelSwitch, PostModelSwitch, PermissionRequest,
PermissionDenied, Setup, TeammateIdle, TaskCreated, TaskCompleted, Elicitation, ElicitationResult, ConfigChange,
WorktreeCreate, WorktreeRemove, InstructionsLoaded, CwdChanged, FileChanged, DirectoryAdded, MessageDisplay,
PreSkillShellCommand.

**Common input** (stdin JSON for command hooks, POST body for HTTP hooks) [D6], [DTS:193]: `session_id`,
`transcript_path`, `cwd`, `hook_event_name`, `prompt_id` (absent before the first input), `permission_mode` (default,
plan, acceptEdits, auto, dontAsk, bypassPermissions; not on every event), `scratchpad_dir` (v2.1.257+),
`effort {level}`, `agent_id` / `agent_type` (in subagents), `model`, `context_window {context_window_size}`. Hook
processes also get `CLAUDE_CODE_SESSION_ID`, `CLAUDE_PROJECT_DIR`, `CLAUDE_EFFORT`, and `CLAUDE_ENV_FILE` on some
events [D4], [D6].

**Event-specific input** [DTS]: SessionStart `source` (startup, resume, clear, compact, fork), `session_title`,
`seconds_since_last_response`, `context_tokens`, `prompt_cache_likely_expired`; SessionEnd `reason` (clear, resume,
logout, prompt_input_exit, other) [DTS:869]; UserPromptSubmit `prompt`, `source` (user, sdk, system, loop_wakeup,
schedule_wakeup, poll_event), `attachments[]`; PreToolUse `tool_name, tool_input, tool_use_id, mcp_server`;
PermissionRequest `tool_name, tool_input, permission_suggestions[], mcp_server` (no `tool_use_id`); PostToolUse adds
`tool_response, duration_ms`; Stop `stop_hook_active, last_assistant_message, background_tasks[], session_crons[]`;
StopFailure `error, error_details, last_assistant_message`; Interrupt `source` (user, session, system), `reason` (stop,
permission_denied, rewind, other), `via` (terminal, client); SubagentStop adds `agent_transcript_path`; PreCompact
`trigger, custom_instructions`; PostCompact `trigger, compact_summary`; Notification `message, title,
notification_type`; CwdChanged `old_cwd, new_cwd`.

**Output control** [D6]:

- Exit 0: one JSON object on stdout (nothing else) is applied; plain stdout becomes context on UserPromptSubmit,
  UserPromptExpansion, SessionStart and PostModelSwitch; stderr is ignored. Exit 2: blocking error on events that can
  block, stderr is the reason. Other codes: non-blocking error, the action proceeds unless `onFailure: "block"`
  (v2.1.295+). Universal fields: `continue` (false ends the turn), `stopReason`, `systemMessage`, `terminalSequence`,
  `suppressOutput` (no effect); strings capped at 10,000 characters. Typings: `SyncHookJSONOutput {continue,
  suppressOutput, stopReason, decision ('approve' or 'block'), systemMessage, terminalSequence, reason,
  hookSpecificOutput}`, `AsyncHookJSONOutput {async: true, asyncTimeout}` [DTS:11204].
- **PreToolUse**: `hookSpecificOutput {permissionDecision: allow, deny, ask or defer; permissionDecisionReason;
  updatedInput; additionalContext}` [DTS:1109]; precedence deny > defer > ask > allow; exit 2 blocks; a timed-out hook
  does not block unless `onFailure: "block"`; `defer` works only for `-p`/SDK callers (interactive falls back to the
  normal permission flow).
- **PermissionRequest exists** (added in 2.0.45 [C 2.0.45]) and can allow or deny: `hookSpecificOutput {hookEventName:
  "PermissionRequest", decision: {behavior: "allow", updatedInput?, updatedPermissions?[]} or {behavior: "deny",
  message?, interrupt?}}`; exit 2 is **not** a decision; it cannot approve what a deny rule refuses; ExitPlanMode and
  AskUserQuestion need `updatedInput`; agent-type hooks are refused there [C 2.1.280]. It runs "when Claude Code is about
  to ask you for permission"; with a `canUseTool` callback or `--permission-prompt-tool` "the hooks run alongside your
  host, and whichever decides first applies"; in `-p` without a host it is the only way to approve. Not run for sandbox
  network requests. `updatedPermissions` entries: `addRules, replaceRules, removeRules, setMode, addDirectories,
  removeDirectories` with `destination` session, localSettings, projectSettings or userSettings.
- **UserPromptSubmit**: `decision: "block"` + `reason` (shown to the user), `hookSpecificOutput {additionalContext,
  sessionTitle, suppressOriginalPrompt}`; exit 2 blocks with stderr as reason; default timeout 30 s, on timeout the
  output is discarded and the prompt proceeds unless `onFailure: "block"`; also fires for scheduled tasks, background
  subagent reports and cross-session messages; a blocked prompt "can still appear in local files such as the session
  transcript and your prompt history".
- **Stop / SubagentStop continuation**: `decision: "block"` + `reason` keeps Claude working; `hookSpecificOutput.
  additionalContext` gives non-error feedback; `stop_hook_active` is true while already continuing; at most 8
  consecutive continuations (`CLAUDE_CODE_STOP_HOOK_BLOCK_CAP`); `continue: false` wins and ends the turn; Stop does not
  fire on user interrupts (Interrupt does) or API errors (StopFailure does).
- **SessionStart**: context only (`additionalContext, initialUserMessage, sessionTitle, watchPaths, reloadSkills`); can
  persist env through `CLAUDE_ENV_FILE`; exit 2 only shows stderr. **SessionEnd**: no decision control, output
  discarded; hooks share a **1.5 s budget** (raised by per-hook `timeout` up to 60 s, or
  `CLAUDE_CODE_SESSIONEND_HOOKS_TIMEOUT_MS`); fires on exit, `/clear` and interactive `/resume`.
- Others: PreCompact can block compaction (stdout becomes summary instructions); PostToolUse `decision: "block"`,
  `updatedToolOutput`, `additionalContext`; PermissionDenied `retry`; Interrupt, StopFailure, Notification,
  PostCompact, Setup, InstructionsLoaded, CwdChanged, DirectoryAdded, FileChanged have no decision control.
- **Timeouts**: command, http and mcp_tool 600 s; prompt 30 s; agent 60 s; UserPromptSubmit, Interrupt,
  PreModelSwitch, PostModelSwitch 30 s; MessageDisplay 10 s; SessionEnd 1.5 s budget. Matching hooks run in parallel;
  the same handler defined in several settings files runs once (plugin and skill copies stay separate).
- **Notification types** include `permission_prompt` (after about 6 s without typing), `idle_prompt` (about 60 s after a
  turn), `agent_needs_input`, `auth_success`, `auth_storage_failure`, elicitation and quota types.

**Where hooks live** [D6]: `~/.claude/settings.json`, `.claude/settings.json`, `.claude/settings.local.json`, managed
policy settings, plugin `hooks/hooks.json`, skill frontmatter, subagent frontmatter. Entries merge across levels;
`disableAllHooks` turns them off; managed `allowManagedHooksOnly` blocks user, project, local and plugin hooks; `--bare`
skips hooks [D10]. Schema:

```json
{ "hooks": { "<Event>": [ { "matcher": "<pattern>",
  "hooks": [ { "type": "command", "command": "/abs/path/lunafold", "args": ["hook", "<event>"],
               "timeout": 30, "async": false, "onFailure": "continue" } ] } ] } }
```

Handler types: `command`, `http`, `mcp_tool`, `prompt`, `agent`; optional `if` (one permission rule, tool events only),
`statusMessage`, `shell`, `asyncRewake`. Settings files are watched and **hot-reloaded, including `hooks`**, so hooks
installed while terminals are open take effect there [D8 "When edits take effect"].

**This Mac** (event names and counts only): user settings define 14 command handlers on 7 events: PostToolUse 3 (3
matcher groups), UserPromptSubmit 5, SessionStart 2, PreToolUse 1, PreCompact 1, SessionEnd 1, SubagentStart 1. No
plugin contributes command hooks [L].

**Adding Lunafold's hooks without clobbering**: read-modify-write `~/.claude/settings.json` keeping every other key;
for each event append one matcher group whose handler is recognisable by its command (absolute path of the `lunafold`
binary, exec form `args: ["hook", "<event>"]`); re-running replaces only that group; write to a temp file and rename;
keep a backup; uninstall removes only Lunafold's groups. Alternative: ship the hooks as a Lunafold plugin
(`hooks/hooks.json`, enabled through `enabledPlugins` and a `directory` marketplace): cleaner removal, but subject to
plugin trust and `allowManagedHooksOnly`.

### 7. Credentials

- **macOS Keychain** (generic password, read with `security find-generic-password -a <account> -w -s <service>`
  [SDK @1398764]): service = `"Claude Code" + OAUTH_FILE_SUFFIX + "-credentials" + dirSuffix`, where
  `OAUTH_FILE_SUFFIX` is empty in production and `-custom-oauth` when `CLAUDE_CODE_CUSTOM_OAUTH_URL` is set (internal
  builds use `-staging-oauth`, `-local-oauth`) [SDK @713765], and `dirSuffix` is empty unless `CLAUDE_CONFIG_DIR` (or
  `CLAUDE_SECURESTORAGE_CONFIG_DIR`) is set, then `-` + the first 8 hex of sha256 of the NFC directory path
  [SDK @1392907]. **Default service: `Claude Code-credentials`.** Account = `$USER` (else `os.userInfo().username`) if
  it matches `^[a-zA-Z0-9._-]+$`, otherwise `claude-code-user` (always on Windows) [SDK @1393207]. Large payloads spill
  into `<service>-overflow-<slot>` items and can be sealed (AES-GCM) [SDK @1391398]. The payload holds
  `claudeAiOauth`, `mcpOAuth` (MCP server OAuth tokens) and `pluginSecrets` [SDK @1392907 region]. Another item:
  `Claude Code-device-keys` (device key store, file fallback `device-keys.json`) [BIN @105765515]. The complete list of
  Keychain items was not verified.
- **Linux**: `~/.claude/.credentials.json`, mode 0600 (`$CLAUDE_CONFIG_DIR/.credentials.json` when set); Windows
  `%USERPROFILE%\.claude\.credentials.json`; macOS falls back to the file when the Keychain refuses the write (e.g.
  locked over SSH) [D5]. Binary strings show companion `storage-write.lock`, `oauth_refresh.lock` and a `.sealed` form
  [BIN @101087624].
- **Environment and precedence** [D5], [D4]: cloud provider (`CLAUDE_CODE_USE_BEDROCK`, `_VERTEX`, `_FOUNDRY`) >
  `ANTHROPIC_AUTH_TOKEN` (Bearer) > `ANTHROPIC_API_KEY` (always used in `-p` when present; interactive asks once) >
  `apiKeyHelper` > `CLAUDE_CODE_OAUTH_TOKEN` (from `claude setup-token`: one year, subscription; cannot establish Remote
  Control or fetch claude.ai connectors; not read by `--bare`; ignored in project/local settings `env`) > Anthropic
  profiles / Workload Identity Federation (`ANTHROPIC_PROFILE`, `ANTHROPIC_FEDERATION_RULE_ID` +
  `ANTHROPIC_ORGANIZATION_ID`, `~/.config/anthropic`) > `/login` credentials. Also `CLAUDE_CODE_OAUTH_REFRESH_TOKEN` (+
  `CLAUDE_CODE_OAUTH_SCOPES`) for a browserless `claude auth login`. **When an API key and an OAuth token are both set,
  the API key is used.**
- **Nothing in transcripts or settings is needed for auth on another machine**: auth comes only from the environment,
  `apiKeyHelper` (a settings key that runs a command), the credential store, profiles or cloud-provider credentials
  [D5]. `api-request-route.credential` is an enum, `api-request.account` a hex digest, `session-owner` /
  `bridge-session` hold UUIDs, `session_context.userEmail` an email; `oauthAccount` in `~/.claude.json` is profile
  metadata. MCP OAuth tokens and plugin secrets live in the credential store and do not travel. Whether account- or
  org-bound records change behaviour when a session resumes under another organization is **unverified** (risk 5).

## Implications for Lunafold (changes to docs/DESIGN.md)

1. **§0, §5 session state is larger than listed.** Add `<sessionId>/tool-results/**` (859 MB here, files up to 64 MiB,
   referenced by absolute path), `<sessionId>/workflows/**`, all of `<sessionId>/subagents/**` (including
   `workflows/wf_*/` = 10.5 GB here, `model-calls/`), `<sessionId>/mcp-tasks/**`, `file-history/<sessionId>/**`
   (including `starter.json`), `uploads/<sessionId>/**`, `dev-mods/<sessionId>/**` (COULD), `tasks/<list>/**` when the
   list is the session's, and the session's temp scratchpad (SHOULD, size-capped). Identify transcripts only by
   `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.jsonl$`; exclude `.superseded-*` and `.orphaned-*`.
2. **§0 enc**: replace "long-path behaviour unverified" with the rules in §2 (200-character cap +
   `-base36(|Java hash|)` over UTF-16 code units; Linux 143-character fallback with `sha256[0:16]`;
   `CLAUDE_CODE_PROJECT_DIR_NAME` override). The Go port must iterate UTF-16 code units (`utf16.Encode`) with int32
   wrap-around and int64 `abs`, with test vectors for >200-character and non-BMP paths. To find a session, scan
   `projects/*/<id>.jsonl` (as Claude does) and compute enc only when materializing.
3. **§5 to-dos and plans** (resolves the VERIFY): `tasks/<list>/` (two-way, lease when per-session), `plans/*.md`
   (two-way CAS, whole folder, or the project's `plansDirectory`, which syncs with the folder). Note that Task tools are
   off by default on models newer than Opus 4.7 / Sonnet 4.6 / Haiku 4.5 and `TodoWrite` state exists only in the
   transcript, so the phone's plan/to-do view must also derive from transcript records (`TodoWrite`/Task tool calls,
   `todo_reminder` attachments), not only from files.
4. **§5 project memory** (resolves the VERIFY): `projects/<enc(git repository root)>/memory/**`, two-way CAS (several
   sessions of one repo write it; not lease-fenced). The key is the repository root, not the session cwd, and worktrees
   share it; if `autoMemoryDirectory` is set, sync that directory instead. Add `~/.claude/agent-memory/**` (two-way CAS).
5. **§5 user config**: add `rules/`, `output-styles/`, `workflows/` (laptop→cloud) and `agent-memory/` (two-way). Exclude
   `node_modules`, `.venv` and similar inside `skills/` and plugin directories by default and reinstall on the machine
   (`skills/` is 1.25 GB here, almost all `node_modules` with darwin-native packages that cannot run on Linux).
6. **§5 plugins** (resolves the VERIFY): rewrite `installed_plugins.json` `plugins.*[].installPath` and
   `known_marketplaces.json` `*.installLocation`; copy `cache/` and `marketplaces/`; local-directory marketplaces point
   outside `~/.claude` and need their own mapping or are skipped with a warning; keep `data/` (opt-in), `synced/`,
   `known_marketplaces_claudeai.json`, caches, `.tmp`, `.trash/` and set-aside files machine-local.
7. **§5 never-synced list**: use **allowlists** for `~/.claude` and `~/.claude.json` instead of a denylist. Unknown
   entries stay machine-local by default. From `~/.claude.json` sync only user `mcpServers` (secrets redacted, command
   paths rewritten) and, for projects inside a space, `allowedTools, mcpServers, enabledMcpjsonServers,
   disabledMcpjsonServers, mcpContextUris, hasTrustDialogAccepted, hasClaudeMdExternalIncludesApproved,
   hasClaudeMdExternalIncludesWarningShown`. Account data spans more than `oauthAccount`: `userID, machineID,
   knownAccounts, remoteControlMachineId` and about 15 org-keyed caches (1.3). Add `sessions/` (with `.key` files),
   `ide/` (auth tokens), `rm-guard/`, `state/`, `backups/`, `device-keys.json`, `.credentials.json` and the items in
   1.1 to the enforced never list.
8. **§5 credential-like transcript fields** (resolves the VERIFY): they are not secrets (enum, hex digest, UUIDs, an
   email). Do **not** redact them: transcripts must stay byte-exact apart from path tokens, and the SDK itself
   re-emits `session-owner`, `api-request-route` and `atis-latch` into forks. Mark the agent-state namespace as
   sensitive (emails, account/org UUIDs, file contents, printed secrets), never render those record types in the web
   page, and record client-side encryption of agent state as an open decision.
9. **§5 path rewriting**: extend to (a) JSON object keys inside transcripts (`file-history-snapshot.snapshot.
   trackedFileBackups` keys; 35 % absolute here); (b) a temp-root token for `<tmp>/claude-<uid>` (`/private/tmp/claude-501`
   on the Mac vs `/tmp/claude-1000` in the container), used by scratchpad, image and task-output paths; (c) plugin
   records and settings hook commands. Leave file-history backup names alone (they hash the original absolute path
   and are referenced explicitly). For `pathMode=mirror`, run the container user with the laptop's uid and set
   `CLAUDE_CODE_TMPDIR=/private/tmp` so temp paths are identical too.
10. **§5 JSONL processing**: lines up to 24.1 MB occur (5,812 over 64 KiB), so no 64 KiB line limits (Go's
    `bufio.Scanner` default fails); stream with `bufio.Reader`. Transcripts are not strictly append-only (3.10): detect
    shrink or a changed prefix (size + hash of the last synced chunk) and upload a new version (FastCDC keeps it cheap);
    the canonical event log needs a retract/supersede event for records that disappear or files that get replaced.
    Never set `CLAUDE_CODE_TRANSCRIPT_LOCAL_GC` on runners. Materialize with 0600 files and 0700 dirs, by temp file and
    rename, only while no local process has the session open, and never leave a second `<id>.jsonl` anywhere under
    `projects/` (Claude's cross-project lookup then reports "not found").
11. **§6 adapter, leaf and turn state**: pick the leaf like the SDK (latest non-sidechain terminal record in file order,
    3.4) and cross-check the last `last-prompt.leafUuid`; classify with §4. "Awaiting approval" is invisible in the
    transcript: take it from `claude agents --json` (`status`, `waitingFor`, `sessionId`, `cwd`; the supported way to
    read session state from outside [D19]) and from hooks, not from the tail. Hooks fire before the file catches up,
    so wait for the final assistant record before declaring a turn over or starting a handoff flush.
12. **§6/§7 continuation**: for ACP/SDK runners prefer the built-in `CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1` (with
    `CLAUDE_CODE_RESUME_PROMPT`, `CLAUDE_CODE_RESUME_SHOWS_CUT_OFF_CALLS=1`, `CLAUDE_CODE_RESUME_INTERRUPTED_TURN_MAX_AGE_MS`)
    over a synthesized continuation prompt; confirm that `claude-agent-acp` passes the runner's env to the CLI. Keep
    Lunafold's own continuation prompt for the TUI wrapper (the variable is documented for SDK mode). Headless runners
    could also park a pending approval across a handoff with PreToolUse `defer` (COULD).
13. **§6/§7 stale TUI (contradiction)**: "a stale unwrapped TUI is told by the hook to run `/resume`" does not work: a
    running TUI never reloads its transcript and the `/resume` picker hides the current session. The guard must say
    "this session continues on <device>; exit and run `lunafold claude --resume <id>` (or `claude --resume <id>`)".
    Hooks cannot fully stop a stale TUI writing (a blocked prompt can still land in the transcript; exit re-stamps
    `last-prompt`), so fencing belongs in the syncer: never upload session-state changes without the lease, and on
    regaining it keep the local divergent version in history and then materialize the canonical file.
14. **§6 hooks** (resolves the VERIFY): install SessionStart, UserPromptSubmit, Stop, StopFailure, Interrupt,
    SessionEnd, PreToolUse and PermissionRequest (exists; allow/deny via `hookSpecificOutput.decision.behavior`).
    Guard replies: PreToolUse `permissionDecision: "deny"` + reason (plus `continue: false`, `stopReason`);
    UserPromptSubmit `decision: "block"` + `reason` + `suppressOriginalPrompt: true`. Budgets: answer UserPromptSubmit
    and PreToolUse within about 1 s through the control socket; SessionEnd must be fire-and-forget (1.5 s shared
    budget); give PermissionRequest an explicit long `timeout` (default 600 s), with Notification `permission_prompt`
    as a backup signal. Install as in §6 (exec form, idempotent, atomic, hot-reloaded). `lunafold doctor` must flag
    `disableAllHooks`, `allowManagedHooksOnly` and `--bare`. Whether the terminal dialog stays usable while a
    PermissionRequest hook waits must be tested before promising "approve from phone" for TUI sessions (risk 2).
15. **§6/§10 auth status** (resolves the VERIFY): `ANTHROPIC_API_KEY` outranks `CLAUDE_CODE_OAUTH_TOKEN`, so the
    machine must get exactly one; a setup-token cannot run Remote Control or claude.ai connectors and is ignored by
    `--bare`; MCP servers that need OAuth must be reported as "needs auth on the machine". For `lunafold doctor` on
    macOS the Keychain service is `Claude Code-credentials` (plus `-<sha256(dir)[0:8]>` with `CLAUDE_CONFIG_DIR`).
16. **§6 resume**: always start the runner in the session's original (mapped) cwd and resume by id; do not rely on
    cross-directory resume. ACP/SDK-created sessions are absent from the terminal picker and `--continue`, so the
    wrapper always uses `--resume <id>`; it must also surface the "Resume this conversation?" dialog.
17. **§10, §12 version parity**: pin the machine's Claude Code to the laptop's version (or newer) and warn on skew; the
    transcript format "is internal to Claude Code and changes between versions" [D2], and one laptop can run several
    versions (2.1.341 and 2.1.348 here). Report the CLI version with presence.
18. **§10 runner settings**: never set `CLAUDE_CODE_SKIP_PROMPT_HISTORY`, `--no-session-persistence`,
    `persistSession: false` or `--bare`; set `cleanupPeriodDays` on the machine generously; treat deletions by either
    machine's retention sweep as local eviction, never as user deletes (keep them out of the mass-delete guard).
19. **§4, §13, §15 capacity**: `projects/` is 14.9 GB here (one transcript 1.26 GB, workflow agents 10.5 GB). First sync
    must be lazy per session (active and recent sessions first, others on demand) with per-session size reporting;
    records larger than the 256 KiB event cap must be offloaded to blobs.
20. **Session capture mechanism**: the SDK's `SessionStore` (alpha) mirrors transcripts but only for SDK sessions, not
    with file checkpointing, and not for TUI sessions; keep file-level capture as the single mechanism and copy its
    semantics (uuid as idempotency key, entries without uuid appended as-is, key = enc(cwd)).

## Open risks and unknowns

1. CLI logic is bytecode in 2.1.351: its use of `last-prompt.leafUuid` ("resume checkpoint"), handling of dangling
   tool_use on disk, the cwd of a session resumed by id from another directory, and `/resume <own id>` are known only
   from docs, changelog and strings. Cover them with E2E tests against the pinned version.
2. Whether the terminal permission dialog stays interactive while a PermissionRequest hook is running (race or wait):
   not documented for the TUI.
3. `CLAUDE_CODE_RESUME_INTERRUPTED_TURN` is documented for SDK mode; its effect on interactive `--resume` is unknown.
   Whether `claude-agent-acp` forwards env to the CLI is for the ACP research.
4. Mixed entrypoints: a TUI session continued through ACP on the machine may be classified as an SDK session and drop
   out of the laptop's picker and `--continue` (unverified).
5. Resuming under another account or organization (e.g. the machine uses an API key from another org):
   `session-owner` with `restricted`, `atis-latch`, `hybrid-organization` and thinking-block signatures may change
   behaviour or fail (unverified). Using the same subscription through `claude setup-token` is the safe default.
6. Undocumented items: default task-list id and layout, plan file to session mapping (`slug`), `atis-latch` meaning
   (230-character opaque value), `starter.json`, `sessions/*.key`, `model-calls/calls.jsonl.record`.
7. The exact repository-root rule for auto memory (worktrees, nested repositories, submodules) is unverified.
8. Two writers: hooks reduce but cannot prevent appends by a stale TUI; only syncer-side fencing is reliable.
9. Tail truncation (tombstones) and set-aside replacements can retract records a remote tailer already emitted.
10. Version skew between laptop and machine, and frequent releases (2.1.341 to 2.1.351 within this research window).
11. Linux short-name fallback depends on the machine's filesystem; project dir names must be computed per machine.
12. Transcripts hold emails, account/org UUIDs, file contents and any secret a tool printed; the plan says secrets
    never sync, which file-level transcript sync cannot fully guarantee without redaction or encryption.

## Sources

Docs (code.claude.com, retrieved 2026-12-16):
[D1] https://code.claude.com/docs/en/claude-directory.md ·
[D2] https://code.claude.com/docs/en/sessions.md ·
[D3] https://code.claude.com/docs/en/memory.md ·
[D4] https://code.claude.com/docs/en/env-vars.md ·
[D5] https://code.claude.com/docs/en/authentication.md ·
[D6] https://code.claude.com/docs/en/hooks.md ·
[D7] https://code.claude.com/docs/en/hooks-guide.md ·
[D8] https://code.claude.com/docs/en/settings.md ·
[D9] https://code.claude.com/docs/en/settings-reference.md ·
[D10] https://code.claude.com/docs/en/cli-reference.md ·
[D11] https://code.claude.com/docs/en/checkpointing.md ·
[D12] https://code.claude.com/docs/en/headless.md ·
[D13] https://code.claude.com/docs/en/tools-reference.md ·
[D14] https://code.claude.com/docs/en/interactive-mode.md ·
[D15] https://code.claude.com/docs/en/agent-teams.md ·
[D16] https://code.claude.com/docs/en/plugins/loading.md ·
[D17] https://code.claude.com/docs/en/agent-sdk/sessions.md ·
[D18] https://code.claude.com/docs/en/agent-sdk/session-storage.md ·
[D19] https://code.claude.com/docs/en/agent-view.md ·
[D20] https://code.claude.com/docs/en/permission-modes.md

Changelog: [C] https://raw.githubusercontent.com/anthropics/claude-code/main/CHANGELOG.md (top entry 2.1.351); entries
cited by release: 2.0.45, 2.1.69, 2.1.73, 2.1.111, 2.1.117, 2.1.196, 2.1.208, 2.1.218, 2.1.224, 2.1.259, 2.1.265,
2.1.268, 2.1.280, 2.1.323, 2.1.335.

Packages (npm, downloaded 2026-12-16, read only, never executed):
- [SDK]/[DTS] `@anthropic-ai/claude-agent-sdk@0.3.351` (`https://registry.npmjs.org/@anthropic-ai/claude-agent-sdk/-/claude-agent-sdk-0.3.351.tgz`):
  `package/sdk.mjs` byte offsets 211434 (hash), 713765 (OAuth suffixes), 757172 to 757900 (writer, enc, caps),
  831453, 836520 to 838816 (chain/leaf), 869832, 870865, 876211, 879986 to 881474 (fork), 1388814 (config paths),
  1391398 to 1393207 (Keychain names), 1398764 to 1399700 (store resume); `package/sdk.d.ts` lines 153 to 1306
  (functions), 193 (BaseHookInput), 869 (EXIT_REASONS), 1068 (HOOK_EVENTS), 1109 (HookPermissionDecision), 1726 to
  2420 (Options), 2826 (PermissionRequestHookInput), 7774 to 7990 (SessionKey, SessionStore), 11204 (SyncHookJSONOutput).
- [BIN] `@anthropic-ai/claude-code-linux-x64@2.1.351` `package/claude` string offsets 98947523, 101087624, 101484144,
  102388760, 103291494, 105765515, 107115025; wrapper `@anthropic-ai/claude-code@2.1.351` metadata from `npm view`.

Local [L]: structure-only scans of `~/.claude` and `~/.claude.json` on the owner's Mac (Claude Code 2.1.341), 2026-12-16.
