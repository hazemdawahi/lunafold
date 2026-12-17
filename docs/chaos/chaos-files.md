# Chaos: files (conflicts, mass deletes, big files)

Agent id: chaos-files. Ports 19200-19299 (stack base 19200). State dir `e2e/.chaos/fl`. Scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/chaos-files/`. Test file `e2e/chaos/files.test.ts`, helpers
`e2e/chaos/lib/files-*.ts`. Scope: docs/PLAN.md "Chaos test", Agent 3 first half.

Run: `cd e2e && LUNAFOLD_E2E_PORT_BASE=19200 LUNAFOLD_E2E_STATE_DIR=$PWD/.chaos/fl npx vitest run --config
vitest.chaos.config.ts chaos/files.test.ts`.

Status: done. 22 tests: C1–C5, D1–D6 and B1–B8 plus setup steps. Green 3 runs in a row (about 180 s each). Two A1
bugs fixed. Can-it-fail is shown for D1–D3, D6, C1, C5, B3 and B6; the rest is listed below as left to do.

Files changed:
- New: `e2e/chaos/files.test.ts`, `e2e/chaos/lib/files-world.ts`, `files-guard.ts`, `files-big.ts`.
- Additive:
  - `e2e/src/stack.ts` gains a `routerVars` option.
  - `e2e/src/webdav.ts`: `request` accepts a stream body.
  - `app/cmd/fake-acp-agent`: a `fake:rm` command and its test.
- Fixes: `app/internal/sync/scan.go` and `engine.go`.
- Tests: `app/internal/sync/guard_sync_test.go`, `syncer_test.go`, and `harness_test.go` (the `begin` split).

## Plan

Each scenario waits for a proven point, injects the fault, and checks afterwards from the router's state (entries,
history, conflicts, guards) that the fault landed there. After recovery it checks: no lost file (every acknowledged
write is in the final tree, a conflict copy or history), no partial or corrupt file (sha256 on every side), laptop,
machine and router trees equal, guards and conflict copies exactly where state.md says.

Faults used: laptop network loss (`POST /v1/test/network`), runner frozen (SIGSTOP/SIGCONT), daemon and runner killed
(SIGKILL) and restarted on the same HOME / LUNAFOLD_DATA, aborted WebDAV PUT bodies.

### 1. Conflicts (state.md §8, §8.1, §5.3; webdav.md §6)

| # | Fault and point | Expected | Invariants |
|---|---|---|---|
| C1 | text and binary files: laptop offline with a local edit not uploaded, runner frozen with a local edit, the phone saves over WebDAV (stale implied base) and the files API (base version) | the router keeps the first committed version at the path; each later writer's version becomes a conflict copy named `<stem> (conflict from <device> <date> <time>)<ext>` with `conflictOf`; the web page's stale-base save gets `409 conflict` (page decides) | every version in the final tree; same tree on 3 sides; `files.conflict` / conflicts list names each copy |
| C2 | edit against delete, both ways: laptop offline deletes while the phone edits; phone deletes while the offline laptop edits | the edit survives at its path (§8.1: a remote delete of a locally changed file keeps it and re-commits with base absent; a stale local delete loses to the remote edit); the delete stays in history | edited bytes on all sides; history shows the delete |
| C3 | rename against edit: the phone renames (WebDAV MOVE) while the offline laptop edits; the offline laptop renames while the phone edits | both the moved content and the edit survive (old path re-created with the edit, new path holds the moved bytes) | no version lost; same tree on 3 sides |
| C4 | case-only rename on the case-insensitive laptop (APFS, space `caseInsensitive: true`) while the phone edits the old spelling | nothing lost: the phone's edit and the laptop's bytes both survive (at most one entry per fold, §5.3) | no two entries with the same fold; same tree on 3 sides |
| C5 | folder against file at one path: the offline laptop makes folder `x/` with files while the phone PUTs file `x`; and the reverse (phone MKCOL, laptop file) | the later writer's side becomes a conflict copy (`x (conflict from …)` folder or file); every file kept | same tree on 3 sides |

### 2. Mass deletes (state.md §9, config.md §9 `massDeleteMinFiles` 50, `massDeletePercent` 30, `massDeleteWindowMs`)

Threshold with fewer than 167 tracked files = 50; a commit trips when the principal's deletes in the window plus this
commit are more than 50.

| # | Source and point | Expected | Invariants |
|---|---|---|---|
| D1 | laptop deletes 51 files at once | client guard (`clientGuard batch_threshold`) → router guard `client_batch_threshold`, `409 mass_delete_guard`; nothing deleted on router or machine; laptop keeps them deleted locally, `guard_pending`; reject → the laptop restores all 51 from the index | 51 files back on the laptop, same tree on 3 sides |
| D2 | laptop deletes 50 files (just below) | applied, no guard; machine deletes them; restore from history (`POST /restore`) brings them back everywhere | restored hashes equal the originals |
| D3 | laptop deletes 1 more inside the window (sum 51) | held (window sum); confirm → applied on router and machine | guard `confirmed` with `resolvedSeq` |
| D4 | phone (files API, web session) commits 51 deletes; then 50 deletes from a new web session | 51: `409 mass_delete_guard` `server_threshold`, nothing deleted, confirm with step-up → applied; 50: applied | devices follow |
| D5 | WebDAV DELETE of a folder with 51 files; 50 files from another app password | 51: `403` text body, guard pending, reject → files stay; 50: `204` | devices keep / drop accordingly |
| D6 | agent deletes 51 files in a turn on the laptop (fake agent `fake:rm`) | laptop's client guard holds; the turn ends normally; confirm → applied; history restore works | one runner; files restored match |

### 3. Big files (config.md §9 storage and webdav caps)

| # | Fault and point | Expected | Invariants |
|---|---|---|---|
| B1 | sizes at the chunk caps from the laptop and over WebDAV: 0, `singleChunkMaxBytes` (1 MiB) ±1, `chunkMaxBytes` (4 MiB) ±1, 8 MiB+1 | every file on every side with the same sha256 and the router's contentId = the state.md §2.3 contentId | hashes |
| B2 | `webdavPutMaxBytes` (Paid 100,000,000): PUT at the cap and 1 byte over (declared length) and a chunked body over the cap | at the cap: stored and synced; over: `413`, nothing stored or synced | no entry for refused PUTs |
| B3 | `maxFileBytes` + 1 (sparse file) on the laptop | skipped with warning `invalid_name {rule: maxFileBytes}`; nothing uploaded | warning present; router has no entry |
| B4 | a 200 MiB file rewritten while it uploads (daemon frozen at a proven point: some chunks stored, not committed) | the router never holds a mix; the final version is the new bytes on all sides | sampled hashes on the machine are only old or new |
| B5 | upload cut: daemon SIGKILL mid-upload (some chunks stored, not committed), restart on the same HOME | upload resumes, stored chunks are not lost, file committed once with the right bytes | hashes; no partial file anywhere |
| B6 | download cut: runner SIGKILL mid-download (temp file growing), machine started again | no partial file at the path; the machine ends with the right bytes | hashes |
| B7 | aborted WebDAV PUT body mid-stream, then the retry | nothing committed by the aborted PUT; retry lands on both devices | hashes |
| B8 | 1,100 small files plus 10 × 1 MiB at once on the laptop (over `blobBatchMaxCount` 256, `blobBatchMaxBytes` 8 MiB, `commitMaxChanges` 1000, `blobMissingQueryMax` 1000) | all committed and materialized on the machine | same tree on 3 sides |

## Scenarios and status

| Group | Status |
|---|---|
| C1–C5 conflicts | pass (run2: 6 tests, 36.97 s) |
| D1–D6 mass deletes | pass after bug 1 (run8: 7 tests, 21.24 s) |
| B1–B8 big files | pass after bug 2 (run11: 9 tests, 125.16 s) |

Changes to the plan, from the contracts:
- D5 (CR-34): a WebDAV recursive DELETE of 50 files in folder m/b is held with `recent_other_writer`, because D4's
  restore re-wrote m/b and folders never get a `seen` record. The test asserts that and rejects it. The just-below
  case is 50 single-file DELETEs (204 each, no guard).
- D6 runs the agent on the machine (mode `cloud`). D1 already covers the agent on the laptop.
- An offline laptop reports `idle` with 0 pending. So the proven point "laptop holds the edit" is checked in two ways:
  the router entry is unchanged, and `router.connected` is false after `fileSyncDebounceMs`.
- Big files run on a stack with `LUNAFOLD_WEBDAV_PUT_MAX_BYTES=8388608`. That is the Free plan's `webdavPutMaxBytes`
  (`FREE_PLAN_DEFAULTS`), set through the documented router var (config.md §4), so crossing the WebDAV cap costs
  8 MiB instead of 100 MB. B1's WebDAV sizes stop at the cap; B2 tests the cap itself.
- How each big-file scenario proves its point:
  - B4, B5: `POST /v1/blobs/missing` (device token, which probes the bucket) shows some chunks of the new content
    stored, and the path has no entry. The daemon is frozen with SIGSTOP right there, and the same is checked again
    while it is frozen.
  - B6: a `.lunafold-tmp-*` file on the machine grows while the target path is absent. The runner is frozen and the
    same is checked again.
  - B7: the first 4 MiB chunk of the stalled PUT body is in the bucket (the ingest stores chunks as they fill) while
    the path has no entry.
- B7 was planned as "not covered" but works with a stalled `ReadableStream` body. `DavClient.request` gained support
  for stream bodies (additive).

## Bugs found and fixed

1. **A1 sync (app/internal/sync): a folder deleted while the watcher runs was put back. Nothing was lost, but the
   delete was undone and the mass-delete guard never tripped.**
   - Root cause: the watcher's partial scan lists only the nearest existing parent of a removed folder.
     `scanOut.covers` treated the folder's own record as seen, but not the records below it. So `diff` inferred a
     plain `delete m/a` (not recursive, counted 0). The router answered `409 dir_not_empty`, and `commitFailed` then
     called `restoreTree`, which downloaded all the files again. This hit folders deleted by the user and by the
     agent, on the laptop and on the machine. `needGuard` saw 0 deletes, so the client guard never tripped
     (state.md §9).
   - Evidence: the daemon log in run4 shows `delete m/a base={"version":1} rec=false counted=0` and then
     `dir_not_empty`.
   - Fix (`scan.go` `covers`): a folder that is missing from its listed parent (not an item, not excluded) now makes
     its whole recorded subtree seen, which is what a full scan already does. `shapeDeletes` then folds it into one
     recursive delete counted per file. An empty root listing is still left to the full scan, which pauses a
     suddenly empty root.
   - Test: `TestSyncFolderDeletesSeenByTheWatcher` in `guard_sync_test.go`. With the fix it passes 3/3 under
     `-race`. With the rule disabled it fails with "timed out waiting for the watcher to delete the folder small".
   - Suite: `gofmt -l`, `go vet` and `go test -race -count=1 ./internal/sync/...` all pass (33.7 s).

2. **A1 sync (app/internal/sync): a machine that restarts does not catch up with commits it missed until some
   other commit lands.** Found by B6: the runner was killed in the middle of a download and started again, and the
   file never arrived within 90 s. In run9 it arrived about 91 s later, only because B7's commit sent a `sync.head`.
   - Root cause: the runner starts its Syncer after its first welcome (`node.StartSync`, "machine: after the first
     welcome"). So `Engine.OnWelcome` passes `welcome.heads` to `Syncer.OnHead` while no engine exists, and the
     hint is dropped. `engine.init` then sets `head = max(meta.Head, meta.Applied)`. The persisted head does not
     include a commit the device learned about but never finished applying (the pull persists only after
     `applyItems`), nor commits that landed while it was down. So `pullDue()` stays false until the next `sync.head`.
     This affects every machine start (stop/start, idle exit, crash), not only a crash during a download. The
     laptop is not affected: its Syncer starts before the welcome.
   - Fix (`engine.go` `init`): the engine also takes its namespace's head from the latest welcome
     (`deps.Router.Welcome().Heads`), which is the same welcome the syncer already reads for its identity.
   - Test: `TestSyncPullsTheWelcomeHeadsAtStart` in `syncer_test.go`, plus a harness split (`device.begin` starts a
     Syncer the way the runtime does, without the `Rescan` that `start` runs). It fails without the fix ("timed out
     waiting for Beta to pull late.txt with no new commit") and passes 3/3 under `-race` with it. The sync suite
     passes under `-race` (34.2 s).
   - Checked, not affected: A2 `agentstate` also starts after the welcome. But its first loop pass is a full pull to
     the head, because `lastPull` is zero (`sync.go` `RunOnce`: `full := now.Sub(s.lastPull) >= FullRescanIntervalS`).

## Can-it-fail checks

For each check, the mechanism was broken once, the scenario failed for the reason given, and the mechanism was put
back. Broken builds were made in scratch copies of `app/` and run with `LUNAFOLD_E2E_BIN_DIR`; the repo was not
changed.

| Scenarios | Mechanism broken | Result |
|---|---|---|
| D1, D2, D3, D6 | A1 folder deletes from a partial scan: the code before bug 1's fix | run3: D1 "timed out … waiting for a pending mass-delete guard" (60 s), because the laptop re-downloaded m/a after `dir_not_empty`. D2: m/b never deleted (convergence timeout). D3: no guard. D6 failed. Unit test: fails with the `covers` rule disabled. |
| B6 | A1 catch-up after a machine start: the code before bug 2's fix | run9 and run10: "timed out after 90000 ms waiting for B6 …"; the machine was missing `b6/download.bin`. Unit test: fails without the fix. |
| C1, C5 | A1 `conflictCopyLocal` returns without copying, so the local version is overwritten (`bin-cif1`) | C1: "after reconnecting every side converges and every version is kept" timed out after 90 s; the router has no `e2e-laptop` or `e2e-machine` copy. C5 (run alone): "c5 after reconnect" timed out; the laptop's folder `x/` and file `y` are never kept as copies. In the run with all five, C2–C5 then failed at "seeded", because C1 left the trees different. |
| C2, C3 | same build | Both **pass** when run alone. The local conflict copy is not their mechanism: the edit survives through the router's base check and the re-put with base absent (state.md §8.1). Not proven to fail. |
| B6 | A1 `localFS.writeFile` writes downloads in place, with no temp file and no rename (`bin-cif2`) | The proven point fails: "b6/download.bin was downloaded before it was seen in flight". A growing partial file sat at the target path, with no temp file. |
| B4 | same build | B4 **passes**. Its Sampler ignores a file that changes while it is read, and the in-place write ends as v2. B4's real guard is the router's per-blob sha256 check, which was not broken. Not proven to fail. |
| B3 | A1 scan without the `maxFileBytes` skip (`bin-cif3`) | "timed out after 90000 ms waiting for the laptop reports b3/huge.bin as invalid_name maxFileBytes" |

Not proven to fail (left to do), with the break that would test each:
- C2, C3: A1 deletes a locally changed file when the remote delete or move arrives.
- C4: disable A1 `normalizeNames`'s fold collision handling.
- D4, D5: router `guardCheck` returns null for web sessions and app passwords.
- B1: off-by-one in `chunkSize` or in the router ingest.
- B2: drop the router's `declared > webdavPutMaxBytes` check.
- B4, B5, B7: router `PUT /v1/blobs/{sha}` without the sha256 check.
- B8: A1 `splitBatches` without its caps (expect `413 too_large`).

## Run timings and flakes

| Run | What | Result |
|---|---|---|
| run2 | conflicts C1–C5 | 6 passed, 36.97 s |
| run8 | mass deletes D1–D6 | 7 passed, 21.24 s |
| run11 | big files B1–B8 | 9 passed, 125.16 s |
| full1, full2, full3 | whole file, 3 runs in a row | 22 passed each: 181.08 s, 179.53 s, 178.31 s |
| e2e suite | `npm test`, base 19230, state dir `.chaos/fl` | 9 files passed, 1 skipped; 34 tests passed, 2 skipped; 35.73 s |
| Go | `gofmt -l`, `go vet`, `go test -race -count=1 ./internal/sync/...`; `go test ./cmd/lunafold/ ./cmd/fake-acp-agent/` | all pass (sync 34.2 s) |

Kept run directories (failed runs and the can-it-fail runs, about 3.0 GB) are under `e2e/.chaos/fl` and can be
deleted.

No flakes in the final runs. The earlier failures were real bugs (bugs 1 and 2) or mistakes in the test:
- The `deleted?prefix=` value had a trailing slash: `400 invalid_path`.
- D5 expected 204 where CR-34 holds the delete.
- B1 PUT 8 MiB+1 over WebDAV, which is above the cap set for this stack.

## Contract changes

None. Both fixes follow the contracts as written: state.md §9 (deletes inferred for observed paths, client guard)
and stream.md §4.1 / state.md §6 (`welcome.heads` are the catch-up hint).

Observations for the final agent (not changed):
- **CR-34 and folders.** A folder never gets a `seen` record. So any recursive WebDAV DELETE of a folder that
  another principal wrote within `webdavSeenTtlMs` (24 h) is held as `recent_other_writer`, even when the client
  GET every file, and even for an empty folder. This is safe (nothing is lost), but Finder deletes of recently
  synced folders then always need the web page. A clarification could count only `file` and `symlink` entries for
  the "recent" test.
- **Fake vs router `deleteCount`.** `fakes.Storage` reports a client guard's `deleteCount` as the window sum (63 in
  `TestSyncFolderDeletesSeenByTheWatcher`). The router reports this commit's deletes (51 in D1). state.md §9 does
  not say which one `deleteCount` is for `client_batch_threshold`.
- **Offline laptop status.** With the network hook off, the daemon reports `idle` with 0 pending uploads while an
  edit waits, and `POST /v1/sync/flush` blocks for 20 s or more (the Storage client retries inside `opTimeout`).
- **Sync logs.** The syncer's logs are discarded in production: `sync.Options.Logger` defaults to
  `slog.DiscardHandler` and the node passes none. Bugs 1 and 2 left no trace in `daemon.log` or `runner.log`.
- **Partial scans and an empty root.** A watcher-driven partial scan that lists an empty root does not pause the
  space; only full scans check "suddenly empty" (upload.go `scanAndUpload`). Top-level file deletes go out at once
  (this was already so). Bug 1's fix leaves an empty root listing to the full scan, so the gap does not grow.

## Not covered and why

- `maxFileBytes` at and just under the cap: a 5 GiB upload per run does not fit the 5-minute budget. Only "just
  over" is tested, with a sparse file that is never read.
- `webdavPutMaxBytes` at the Paid value (100 MB): tested at the Free value, through the documented override.
- Cuts through chaos-network's TCP proxy: SIGSTOP and SIGKILL give the same cut at a proven point.
- A download cut on the laptop (B6 cuts the machine's), and a case-only rename of a folder (C4 renames a file).
- B8 shows that 1,110 new blobs and 1,110 changes all land. It does not show from outside how the client split
  them into batches.

## Check

Checker id: check-files (ports 19200-19299, state dir `e2e/.chaos/fl`, scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/check-files/`, logs in its `logs/`).

Plan: (1) re-run the file as it stood; (2) redo can-it-fail on the weakest claims first (C2, C3, B4, then C4, D1–D6,
B7) with broken builds in scratch copies (`app-kN` for Go breaks, `repo-rN` for router breaks: a copy of e2e, router,
contracts/ts and providers whose `REPO_ROOT` is the copy, so the harness snapshots the broken router; nothing in the
repo was broken); (3) check bugs 1 and 2 (root cause, unit tests without the fix, callers); (4) look for fault points
between the tested ones; (5) fix and finish green 3 runs in a row.

Status: done. Can-it-fail redone for C2, C3, C4, D1–D6, B4 and B7 (12 of 19 scenarios); one more bug found and fixed
(bug 3); D0 added and B4 strengthened. The file (23 tests) passed 3 runs in a row with the fix: 189.26 s, 186.93 s,
189.06 s (`logs/green1.log` to `green3.log`). The e2e suite (`npm test`, base 19260, state dir `.chaos/fl/e2`): 9 files
passed, 1 skipped; 34 tests passed, 2 skipped.

### What held up

- Baseline before any change: 22 passed, 180.57 s (`logs/base1.log`).
- Bug 1 (`scan.go` `covers`): the root cause is right. The new rule makes a partial scan see exactly what a full scan
  sees for a folder missing from its listed parent (every record below it), and an empty root listing is still left
  to the full scan. Without the rule `TestSyncFolderDeletesSeenByTheWatcher` fails ("timed out waiting for the watcher
  to delete the folder small"), and D1, D2, D3 and D6 fail as the report says (run `k2`).
- Bug 2 (`engine.go` `init`): reads the head from the current connection's welcome (`wsclient.Client.Welcome` returns
  it only while the connection is ready, and a later welcome reaches the engine through `OnHead`). Without it
  `TestSyncPullsTheWelcomeHeadsAtStart` fails ("timed out waiting for Beta to pull late.txt with no new commit").
  Residual gap (not fixed, low impact): a `sync.head` pushed after the first welcome and before `Syncer.Start` makes
  the engine is still dropped (`Syncer.OnHead` with no engine); the next commit's `sync.head` catches up.

### Can-it-fail, redone

| Scenarios | Mechanism broken (scratch copy) | Result |
|---|---|---|
| C2 | A1 `applyDelete` removes a locally changed file (`app-k1`) | C2 fails: "c2 after reconnect" timed out; `c2/c.txt` (the frozen machine's edit) is gone on every side. C3 and C4 pass: on the laptop their edits survive through its commit-first path, not §8.1. |
| C2, C3, C4 | A1 `resolveConflict`: a stale put whose remote is gone is dropped and removed locally; a stale delete is re-sent with base any (`app-k5`) | All three fail: C2 loses `c2/a.txt` and `c2/b.txt`, C3 loses `c3/a.txt` and `c3/b.txt`, C4 loses `c4/Notes.md` (the phone's edit). |
| C4 | router `case_conflict` check off (`repo-r1`) | C4 passes: on APFS the laptop never sends a fold clash; its mechanism is the conflict resolution above. |
| D1, D2, D3, D6 | bug 1's rule off (`app-k2`) | All four fail as the report says; D4 and D5 then fail on the state left behind. |
| D4 | router `server_threshold` only for devices (`repo-r1`) | D4 fails: "expected 200 to be 409" (the 51 deletes are applied). |
| D5 | router `server_threshold` off for app passwords (`repo-r2`, run alone with the pool) | D5 fails: the 403 body is CR-34's ("held this change for confirm…"), not "held this delete of 51 files". |
| B4 | A1 `checkedReader` hash check off (`app-k4`) and the router's R2 `put` without `sha256` (`repo-r1`) | B4 (strengthened, below) fails: "the router's chunks of version 14: expected [ …(37) ] to deeply equal []": v1 was committed with v2's bytes under 37 of its chunk names. B5–B8 then fail on the state B4 left (the machine cannot download the corrupt version). |
| B7 | router `ingest` treats a body read error as the end of the body (`repo-r1`, B7 run alone) | B7 fails: "timed out … waiting for B7"; the cut PUT committed its 5 MiB prefix at `b7/cut.bin` after the client saw the error, and the retry became `b7/cut (conflict from E2E phone WebDAV …).bin`. |

Not redone: B1, B2, B8 (their assertions are direct: contentIds and sha256 on three sides, `413` statuses, the final
tree), B3 and B6 (shown by the chaos-files agent; B6's mechanism, bug 2, fails its unit test without the fix), and B5
(no single break found: a restart that loses the upload would time out, but no such bug was constructed).

### Bug 3 (found by the check): A1 counts a move's deletes in the guard window

- Symptom: after the laptop renames a folder of 51 files and back (D0), 50 deletes inside `massDeleteWindowMs` are held
  for confirmation (`client_batch_threshold`), although state.md §9 says moved entries do not count (CR-35). With the
  binary before the fix, D0 passes and D2 fails: "timed out after 90000 ms waiting for D2 m/b deleted"
  (`logs/d0-bug.log`).
- Root cause (`upload.go` `committed`): `needGuard` leaves out deletes paired with a put of the same content in the
  upload round, but `committed` added every delete's `counted` to `DeleteMarks`, so the window sum of every later scan
  batch included the moves.
- Fix: `guardDeletes` (one count for both), and `engine.movePuts` (the content ids the round puts) so `committed`
  leaves the same moves out. The fake (`fakes.Storage.guard`) did not pair either: a rename of more than 50 files was
  held there as `server_threshold`. It now pairs deletes and puts of the same content by the same writer within the
  window for the trip, as the router does; the `deleteCount` it reports is unchanged.
- Test: `TestSyncMovesStayOutOfTheDeleteWindow` (guard_sync_test.go). Without the `committed` change it fails
  ("remote entry \"other.txt\" exists (version 1)"); with it, it passes.
- Suites: `gofmt -l`, `go vet`, `go test -race -count=1 ./internal/sync/... ./internal/contract/...` and
  `-p 2 ./internal/agentstate/... ./internal/runtime/... ./cmd/...` pass.

### Test changes

- D0 (new): the laptop renames m/a (51 files) to m/z and back; no guard, every side follows; D2 then shows that the
  moves left nothing in the laptop's delete window.
- B4: B4 passed even with both chunk checks broken in the original agent's run, because a corrupt v1 can land in
  history while the machine refuses to download it. B4 now reads back the router's chunks of every version in history
  (`corruptBlobs`, `GET /v1/blobs/{sha}` with the laptop's token) and, when more v1 chunks were missing at the freeze
  than `uploadConcurrency` uploads can be in flight, requires the history to be exactly v2.

### Still missing (not done here)

- A case-only rename of a folder (C4 renames a file; D0 renames a folder, not by case only).
- A download cut on the laptop and an upload cut from the machine (B5 and B6 cut the other directions).
- `maxFileBytes` at and just under the cap, and the Paid `webdavPutMaxBytes` (as the chaos-files agent noted).
- Bug 2's residual window above (a `sync.head` before `Syncer.Start`): a fix would keep the highest hint per
  namespace in the Syncer until its engine starts.
- Disk: the can-it-fail run directories `e2e/.chaos/fl/{k1,k2,k5,r1b,r1c,r1d,r2,e2}` (about 1.8 GB) and the scratch
  copies can be deleted.

### Contract changes

None: bug 3's fix follows state.md §9 as written (moved entries do not count; CR-35 pairing; devices sum their own
batches over the same window).
