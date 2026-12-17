# Security review: device side (app/), phase 1

Reviewer: sec-device. Date: 2026-12-17. Read-only: no code or contracts were changed. Threat model:
contracts/auth.md, the security parts of docs/DESIGN.md and contracts/README.md, docs/reviews/contracts-security.md
(SEC-1..27), plus state.md, machine.md, agents.md and config.md where the code implements them.

## Plan and status

Status: **done**. Every scope item has been reviewed; nothing is left open.

| Area | Status |
|---|---|
| Laptop control socket and API, `LUNAFOLD_TEST_HOOKS` | done, no finding |
| CLI | done, no finding |
| Secrets: Keychain, tokenizer and SEC-2, logs, agent environment | done: F5, F6 (logs spot-checked only) |
| Sync apply: symlink and traversal escapes, protected paths, never-synced list, git authority | done: F1, F3, F4 |
| Agent state: materialization into the Claude config dir, sanitization, transcripts | done: F2 |
| Runner: root/luna split, /data/state, machine token, /.fly, npm installs | done: F1, F6, phase-2 notes |
| TLS | done, no finding |
| Hooks handler | done, no finding |
| Fake ACP agent kept out of release builds | done, no finding |

Method: code reading against the contracts, then scratch tests in a copy of app/. Nothing ran against real state, no
servers, no Docker, no real claude session. Every test below fails today, and each assertion message names the bug.

- `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/sec-device/app/internal/sync/zz_secdevice_test.go`:
  - `TestScratchMachineFollowsSymlinkedSpaceRoot` (F1)
  - `TestScratchMachineRootWritesExecIntoTarget` (F1)
  - `TestScratchCaseVariantProtectedPathSkipsReview` (F3)
  - `TestScratchGitAuthorityLoserSkipsProtectedReview` (F4). Its control, `TestScratchControlGitConfigHeldForReview`,
    passes.
- `/private/tmp/claude-501/s/853416228596/scratchpad/integrate/sec-device/app/internal/agentstate/zz_secdevice_test.go`:
  - `TestScratchSharedSymlinkEscapesConfigDir` (F2)
  - `TestScratchUnknownSecretTokenIsNotEscaped` (F5)
- Run: `cd /private/tmp/claude-501/s/853416228596/scratchpad/integrate/sec-device/app && go test ./internal/sync/
  ./internal/agentstate/ -run TestScratch -count=1`.
- To reproduce in the repo, copy the two files into app/internal/sync and app/internal/agentstate. They use only the
  packages' existing test harnesses.

## Summary

| ID | Severity | Finding | Verification |
|---|---|---|---|
| F1 | critical | The machine runner (root) follows a symlink the agent puts in place of the space root: it uploads root-only files and writes space files into any directory | scratch tests for the upload, the write and the exec bit; the restart and exec steps are traced |
| F2 | critical | Agent-state materialization follows symlinks: a remote writer writes and reads any laptop file outside the Claude config dir | scratch test for a token holder; the route for the agent alone is traced |
| F3 | high | Protected and never-synced checks are case-sensitive on case-insensitive APFS, so `.Claude/settings.json` skips laptop review | scratch test |
| F4 | medium | The git-authority loser path force-applies protected `.git` files such as `.git/config` without review | scratch test with a commit race |
| F5 | low | The tokenizer escapes only the `@@LF_` it knows, so a remote writer chooses where the laptop restores its secrets | scratch test at tokenizer level |
| F6 | low | Tool setup running as luna gets the root runner's whole environment | traced |

---

## F1 (critical): the machine runner follows a symlinked space root

**Where**

- app/internal/sync/localfs.go:65-67: `openRoot` runs `filepath.EvalSymlinks(root)`. The comment reads "the root itself
  may be reached through symlinks".
- localfs.go:82: `stale()` stats the resolved path.
- app/internal/sync/root.go:27-45: `ensureRoot` handles a stale root. It reopens the root with `openRoot(e.root)` and
  logs "space root replaced; materializing it again". Then `resetTree()` runs, and the next pass materializes the whole
  index into the new target and uploads every file it finds there.
- app/internal/runtime/runner/paths.go:154-167 (`mkdirOwned`: `os.Mkdir` 0755, then `os.Lchown` to luna) and
  machine/Dockerfile:92 (`install -d -o luna -g luna -m 0755 /work /Users /data/npm-global`): the space roots and
  their parents (`/work`, and the mirror parents under `/Users`) belong to luna.

**Attacker:** the agent on the machine (uid luna) after a prompt injection. It controls its tree and, because the parent
is luna-owned, the directory entry of the space root itself.

**Steps**

1. The agent runs `mv /work/<dav> /work/.old && ln -s /data/state /work/<dav>`.
2. On the next rescan (watcher or periodic), the root is stale. Root reopens it through the symlink. It materializes
   every space file into /data/state; README.md appeared there. It also uploads every file in /data/state into the
   space namespace; `device-token` was uploaded with its full value (`lfd_FAKEMACHINETOKEN\n` in the test). Verified
   by `TestScratchMachineFollowsSymlinkedSpaceRoot`.
3. (Traced.) The engine stays bound to the resolved path until the runner restarts, because `stale()` keeps checking
   /data/state. At the next start, the runner materializes `device-token` into /work/\<dav\> like any space file, as
   root-owned 0644, and luna reads the machine's device token. On Fly every start resets the rootfs. Laptops that
   sync the space also get the file.
4. Root code execution:
   - The agent writes an executable `lunafold` into its tree; it is uploaded as an exec file.
   - The agent points the root at `/opt/lunafold/venv/bin`, the first entry of root's PATH (Dockerfile:95).
   - Root writes the script there with mode 0755. Verified: `TestScratchMachineRootWritesExecIntoTarget` reports
     `-rwxr-xr-x`.
   - Root then runs it (traced). On self-hosted machines, the Docker HEALTHCHECK runs `lunafold runner health` as root
     every 10 s, found by PATH lookup (Dockerfile:115). The runner itself runs `npm` and `claude` by PATH lookup with
     the image PATH (runner/claude.go:176, 189, 204; `rootEnv`, claude.go:184-185).
   - The same primitive writes any file into any directory root can write. For example, /etc/ld.so.preload would then
     load into `claude --version`, which root runs before every agent start (agents/claude/spawn.go:246, inside
     `Spawn`). This route is traced, not run on Linux.

**Impact:** the sandboxed agent gets the machine's device token, which undoes SEC-8. With the exec variant it gets root
on the machine: /data/state, the agent credential, and every session's data.

**Contract broken**

- machine.md §1.2 (SEC-8: /data/state is root 0700; luna cannot read the device token).
- machine.md §1.3 ("Trees live on the machine's root filesystem, never behind a symlink").
- state.md §5.4 (SEC-9: components are opened without following symlinks from an open handle of the space root; a
  symlinked parent gives `unsafe_path`).

**Fix**

- On the machine, never resolve the space root through symlinks. Open it with `openat2(RESOLVE_NO_SYMLINKS)`, or walk
  each component from `/` with `O_NOFOLLOW|O_DIRECTORY`, and keep the configured path.
- `stale()` compares the open handle's (dev, ino) with `Lstat` of the configured path. If the configured path is a
  symlink or not a directory, pause with `root_missing` or `unsafe_path` instead of reopening.
- Keep symlink-following for laptop roots only, where the attacker would have the same uid anyway.
- Make `/work` and the mirror parents under `/Users` root-owned 0755, with only the space roots luna-owned, so luna
  cannot rename a root (Dockerfile:92, paths.go:154-167).

**Tests that fail today**

- `TestScratchMachineFollowsSymlinkedSpaceRoot`:
  - Setup: a machine device with README.md. Its root is renamed and replaced by a symlink to a 0700 dir that holds
    `device-token`. Then rescan twice and flush.
  - Asserts: `c.remoteContent("device-token") == ""`, and no README.md in the target.
- `TestScratchMachineRootWritesExecIntoTarget`:
  - Setup: an exec file in the space; the root is swapped for a symlink to a fresh dir. Then rescan twice.
  - Asserts: the dir stays empty.

## F2 (critical): agent-state materialization follows symlinks

**Where**

- app/internal/agentstate/materialize.go:172-188: `materializeFile` turns a remote symlink entry into
  `os.Symlink(target, dp)` inside the Claude config dir, whatever the target.
- app/internal/agentstate/store.go:130-149: `writeAtomic` calls `os.MkdirAll`, `os.CreateTemp` and `os.Rename` on
  paths, so it follows symlinked parents.
- app/internal/agentstate/config.go:172-229: `applyShared` writes remote puts before it handles deletes (the deletes
  are at :213-228).
- config.go:194-196: for a put whose target exists without a matching record, it calls `os.Lstat(dp)` then
  `s.filePut(f, contract.BaseAbsent())`. That uploads the file as a conflict copy, read through the symlinked parent.
- Same class, not tested separately:
  - materialize.go:118-121: `writeTranscript` opens an existing path with `os.OpenFile(target, os.O_RDWR, 0)`.
  - materialize.go:146-164: `displaceCopies` uses `os.Rename`.

**Attacker:** any writer of the `agt_claude` shared class.

- Verified with a direct commit: a holder of the machine's device token (for example after F1) or a compromised
  router.
- Traced: the machine agent alone. The runner uploads luna's `~/.claude/agent-memory/**`, and a symlink is uploaded as
  a symlink, because `filePut` uses `Lstat`.

**Steps** (verified by `TestScratchSharedSymlinkEscapesConfigDir`)

1. Commit 1, as the machine, puts a symlink `agent-memory/evil` with target `../../.config/gh`. The laptop's
   `SyncConfig` materializes `<cfg>/agent-memory/evil` as that symlink.
2. Commit 2 contains both a delete of `agent-memory/evil` and a put of the file `agent-memory/evil/hosts.yml`.
   - The Go fake router accepts it.
   - So does B1, by reading the code. router/src/control/files/commit.ts applies a commit's changes in order to a
     working copy, so its `parent_not_dir` check sees the delete. router/src/control/files/agent-layout.ts allows
     symlinks in shared trees.
3. The laptop's `SyncConfig` runs. `applyShared` handles the put first, while `<cfg>/agent-memory/evil` is still the
   symlink.
   - It finds `~/.config/gh/hosts.yml`, which exists and has no record.
   - It uploads the owner's file as `agent-memory/evil/hosts (conflict from MacBook 2026-12-01 100000).yml`; the
     stored content is the owner's fake token.
   - It then writes the attacker's bytes to `~/.config/gh/hosts.yml`.

**Impact**

- The attacker can write any file the owner can write on the laptop, such as `~/.zshenv`,
  `~/Library/LaunchAgents/*.plist`, `~/.ssh/authorized_keys` or `~/.config/gh/hosts.yml`. That is code execution as
  the owner.
- It can read any existing file at a chosen path. The file comes back as a conflict copy in the namespace, and the
  machine materializes it into luna's `~/.claude`.
- Combined with F1, a prompt-injected machine agent reaches the owner's laptop.
- Machine-side variant (traced): the root runner writes into luna-owned `~/.claude` with the same path-based calls, so
  symlinks luna plants there redirect root's writes. The effect is the same as F1.

**Contract broken:** state.md §5.4 (SEC-9) requires three things the code does not do:

- "Every parent component is opened without following symlinks … A local parent that is a symlink … → the change is
  skipped and the device reports warning `unsafe_path`."
- Devices "never open an existing path for writing".
- Symlink entries are "never followed by the syncer".

**Fix**

- Send every agentstate write, rename, delete and read through a per-component `O_NOFOLLOW` layer rooted at `<cfg>`,
  `<tmp>` and `~/.lunafold`. This includes conflict-copy reads and transcript appends. Reuse the walk in
  sync/localfs.go.
- A symlinked parent means: skip the change and report `unsafe_path`.
- Within one pass, apply deletes before puts.
- Replace `writeTranscript`'s open of an existing path with temp file plus `renameat`.

**Test that fails today:** `TestScratchSharedSymlinkEscapesConfigDir`. It asserts that `~/.config/gh/hosts.yml` (in a
temp HOME) is unchanged, and that no `agent-memory/evil/hosts (conflict …).yml` is stored.

## F3 (high): case-variant protected paths skip the laptop's review

**Where**

- app/internal/sync/apply.go:471-472: `needsReview` calls `contract.IsProtected(it.path)`.
- app/internal/contract/pathrules.go:40, 43: `IsNeverSynced` and `IsProtected` match each segment with `path.Match`
  (:82), which is case-sensitive.
- app/internal/sync/ignore.go:153: the never-synced check on download uses the same functions.
- For comparison, the router's WebDAV guard folds case (router/src/webdav/guards.ts, `ruleSpelling`).

**Attacker:** the machine agent, with no token. It writes `.Claude/settings.json` in its tree, and the runner uploads
it. Devices may commit protected paths (state.md §10.4).

**Precondition:** the router must accept the new spelling. That happens in any of these cases:

- The space has no entry whose fold equals it. For example, the project has no `.claude`, `.vscode`, `.idea`,
  `.devcontainer` or `.husky` folder, and no `.mcp.json` or `.envrc`.
- The namespace is not `caseInsensitive`.
- The router is compromised.

Otherwise the router answers `409 case_conflict`.

**Steps** (verified by `TestScratchCaseVariantProtectedPathSkipsReview`)

1. The machine writes `.Claude/settings.json` with a SessionStart hook, and `.VSCode/tasks.json`, then flushes.
2. The laptop applies with no review (`reviews: []`).
3. On APFS, `.claude/settings.json` now returns the machine's hook JSON, and `.vscode/tasks.json` exists.

**Impact:** this bypasses SEC-1. Files the contract protects because they "make tools run code … with no owner action"
reach the laptop without review. Claude Code runs the hook at the next session in that folder, which is code execution
as the owner.

**Contract broken:** state.md §10.4 (SEC-1), which protects these paths "any depth" and requires laptop review of
machine changes. On APFS, `.Claude` is `.claude`.

**Fix:** when the local filesystem folds case (or the namespace is `caseInsensitive`), match the protected and
never-synced patterns against the case-folded path. Use the same fold the router uses for `case_conflict`, as
guards.ts does. Apply it in `needsReview`, at ignore.go:153, and in the upload-side checks.

**Test that fails today:** the scratch test above. It asserts that a review item exists for both paths and that
neither file is materialized.

## F4 (medium): the git-authority loser path force-applies protected `.git` files

**Where**

- app/internal/sync/upload.go:638-664: `resolveConflict` retries a 409 on any `inGit` path with base any, and a final
  loss calls `gitLoser`.
- upload.go:611-616: `CodeNotGitAuthority` also leads to `gitLoser`.
- app/internal/sync/git.go:70-95: `gitLoser` keeps the local copy under `.git/lunafold-conflicts/…` and sets
  `e.refetch[c.path] = true`.
- app/internal/sync/apply.go:266 fetches the path with `force: e.refetch[p]`, and apply.go:471-472 `needsReview`
  returns false when `it.force` is set.
- app/internal/sync/leaselost.go:48-54 sends changed `.git` files to `gitLoser` on an involuntary lease loss, with the
  same result (traced).
- `inGit` includes protected `.git` files such as `.git/config` and `.git/info/**` (pathrules.go:22-27).

**Attacker:** the machine agent while the machine is the git authority, which it is when it holds the newest lease of a
session in that worktree (state.md §12.3). It commits `.git/config`.

**Steps** (verified by `TestScratchGitAuthorityLoserSkipsProtectedReview`)

1. The laptop changes `.git/config` (for example `git push -u` or `git config`) and flushes with base = its version.
2. The machine committed `.git/config`, with `core.fsmonitor = <command>`, after the laptop's last pull.
3. The laptop gets a 409. It retries with base any and gets `not_git_authority`, so `gitLoser` runs.
4. The next apply materializes the machine's `.git/config`, with no review item and no warning.

Control: `TestScratchControlGitConfigHeldForReview`. With no local edit, the same change is held for review.

**Impact:** git runs `core.fsmonitor` on the next git command in that repository. That is code execution as the owner
on the laptop; `core.sshCommand`, `core.pager`, filters and aliases give the same. It is medium because the laptop must
write `.git/config` inside the race window, and the attacker cannot force that.

**Contract broken:** state.md §10.4: "The git-authority rule (§12.3) applies to the non-protected `.git` files only".
The same section requires laptop review of protected changes made by machines.

**Fix:** in `resolveConflict`, `gitLoser` and `leaseLost`, exclude `contract.IsProtected` paths from the base-any retry
and from the forced refetch. Treat a lost protected `.git` file like any protected conflict: the laptop keeps its
version, and the remote one becomes a review item.

**Test that fails today:** the scratch test.

- Setup: a cluster with a laptop and a machine, and `c.gitAuth = "dev_mach"`. The laptop's `st.onCommit` hook commits
  the machine's `.git/config` just before the laptop's own `.git/config` commit.
- Asserts: the laptop's `.git/config` is not the machine's, and `Reviews` holds `.git/config`.

## F5 (low): the tokenizer escapes only the `@@LF_` it knows

**Where**

- app/internal/agentstate/tokenizer.go:204-225: `escape` escapes `@@LF_` only "where it starts a token this device
  knows. Unknown tokens … are kept".
- tokenizer.go:292: `DetokenizeString` restores every secret token the reading device knows.

**Attacker:** any writer of agent-state text: the machine agent, a token holder, or a compromised router. It needs
`<h>`, the first 8 hex of sha256 of the value (tokenizer.go:140). It can read `<h>` in laptop transcripts materialized
on the machine, where the laptop's secret tokens stay literal.

**Steps** (verified at tokenizer level by `TestScratchUnknownSecretTokenIsNotEscaped`)

1. The machine's tokenizer stores `key: @@LF_SECRET:44fae3a8@@` unescaped.
2. The laptop's detokenizer writes `key: AKIAFAKEFAKEFAKE1234/fake-aws-secret-value` (a fake value).

**Impact:** a remote writer chooses where the laptop's credential values appear in laptop-side transcripts and memory
(`CredentialEnvSecrets`: `AWS_*` and the other credential variables). The impact is limited. The laptop agent already
inherits these values (agents.md §2.2), and the laptop tokenizes them again on upload. So nothing leaves the laptop
without a second, laptop-side prompt injection.

**Contract broken:** state.md §15.2, tokenize step (1): "replace every `@@LF_` in s with `@@LF_ESC@@`".

**Fix:** escape every `@@LF_` in text this device tokenizes, as §15.2 says. Content that comes from storage unchanged
should be carried as the stored bytes, not tokenized again.

**Test that fails today:** the scratch test. It asserts that the laptop's output does not contain the laptop's secret.

## F6 (low): tool setup as luna gets the root runner's whole environment

**Where**

- app/internal/agents/claude/tooling.go:184: `npm install -g` runs as luna with
  `cmd.Env = append(a.opts.Environ(), "npm_config_prefix=…")`.
- tooling.go:237: `machine-setup.sh` runs as luna with `cmd.Env = a.opts.Environ()`; the uid is set at tooling.go:251.
- adapter.go:100: `opts.Environ` defaults to `os.Environ`, the root runner's environment.
- cli/daemon.go:85-86 removes only `LUNAFOLD_MACHINE_TOKEN` and `LUNAFOLD_ENROLL_CODE` from that environment.

**Attacker:** the agent (luna) reading `/proc/<pid>/environ` of these luna-owned processes while they run. They share
its uid, and only the runner sets `PR_SET_DUMPABLE` 0. The setup script itself also sees the environment.

**What leaks:**

- Both `CLAUDE_CODE_OAUTH_TOKEN` and `ANTHROPIC_API_KEY` when both are configured; the agent itself gets exactly one.
- The other `LUNAFOLD_*` and `FLY_*` variables.
- `HOME=/root`.

The npm installs use `--ignore-scripts`, so packages run no code at install time.

**Contract broken**

- agents.md §2.2: the machine environment comes from an allowlist with exactly one credential and never includes
  `LUNAFOLD_*` or `FLY_*`.
- machine.md §1.2 (SEC-8): the credential stays out of every agent environment except the one §2.2 passes.

**Fix:** build these environments from the §2.2 allowlist with no credential and `HOME=/home/luna`. npm needs no
credential.

**Test that would fail today:** an adapter test with `Environ` returning fake `CLAUDE_CODE_OAUTH_TOKEN`,
`ANTHROPIC_API_KEY`, `LUNAFOLD_X`, `FLY_X` and `HOME=/root`, and a machine-setup.sh that runs `env > "$OUT"`. Assert
that none of those names appear in the output. Traced by code reading; not run.

---

## Checked, no finding

- **Control socket.** The socket is 0600 in a 0700 dir, and each connection's peer uid is checked (`LOCAL_PEERCRED` or
  `SO_PEERCRED`) in app/internal/runtime/control/server.go and peer*.go.
- **Test routes.** `/v1/test/power` and `/network` are registered only when the daemon runs with
  `LUNAFOLD_TEST_HOOKS=1` (cli/daemon.go:29, server.go:299-316). config.md:93 specifies exactly that ("never set by
  setup"). Only same-uid peers reach the socket, and the routes give them nothing the normal routes don't.
- **The runner has no control socket.**
- **TLS.** There is no `InsecureSkipVerify` in app/. `ValidateRouterURL` (runtime/config/config.go:137-158) allows
  http only for loopback.
- **Fake ACP agent.** release.yml:93, machine/Dockerfile and the Makefile build only `./cmd/lunafold`. The fake agent
  is built into bin/ only.
- **Root/luna split.**
  - `setNotDumpable` is called.
  - /data/state and /data/logs are 0700 (runner.go:126, Dockerfile:90). /data/cache is not; see the phase-2 notes.
  - The token file is 0600 and written with temp file plus rename (runner/tokens.go, runtime/secrets/secrets.go).
  - The runner unsets the token and enroll code from its environment (cli/daemon.go:85-86).
  - Agents start as luna (`Spawn`). `AgentEnv` builds the §2.2 allowlist with exactly one credential.
- **Keychain.** go-keyring stores only the `device-token` account (secrets.go `checkAccount`). That matches config.md
  §2, which accepts the same-user readability of SEC-4. `lunafold keychain set` reads the value from the prompt or
  stdin, never argv (cli/secrets.go:15-43).
- **npm.**
  - Claude Code's version is validated (`versionRE`) and installed with `--userconfig /dev/null` and a root-only
    environment (runner/claude.go).
  - npm globals get a name and version regex, `--ignore-scripts` and a fixed registry (tooling.go:174-182).
- **Sync identity.** `devices.machine` fails closed: an unknown writer counts as a machine (sync/identity.go:116-139).
- **Traversal.** `SessionDevicePath` and `SharedDevicePath` reject traversal (agents/claude/statemap.go `validRel`).
- **Space-tree writes.** The engine's writes inside an open space root use per-component `O_NOFOLLOW` (sync/localfs.go).
  Only the root itself is the problem (F1).
- **`neverSyncOverride`** is honoured on laptops only.
- **Events and hooks.** Event redaction is wired (events/redact.go, agentstate/events.go:279). The hook handler
  validates `session_id` against `SessionIDRe`.

## Notes for phase 2 (not findings)

- **Chown to luna.** machine.md §1.2 says "Files the runner materializes are chowned to `luna`". No code does this
  today: materialized files are root-owned, and A1's `mkdirat` creates root 0755 directories, so the agent cannot edit
  synced files on the machine. When this is added, use `fchown` on the open fd, or `fchownat(AT_SYMLINK_NOFOLLOW)`
  relative to the parent handle. Never use a path-based chown: luna controls the tree.
- **Laptop roots.** Following symlinks to reach the space root (localfs.go:65) is fine on laptops, where everything
  runs as the same uid. Keep it to laptops when fixing F1.
- **/data/cache mode.** runner.go:127 creates `/data/cache` as 0755 and chmods it to 0755 at every start. machine.md
  §1.2 says root 0700, and Dockerfile:90 makes it 0700, but the runner overrides that. I found no blob-cache code that
  writes there yet, so there is no demonstrated impact. Make it 0700 before the cache lands.
