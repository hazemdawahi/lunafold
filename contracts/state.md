# State: storage layout, index, commits, history, locks, paths, ignore rules, agent state, path tokens

Implemented by: B1 (router storage, DO index and commit log), A1 (device sync engine), A2 (agent-state capture,
sanitizing, tokens, materializing), B3/B2 (through `FilesService` and the HTTP API). Limits are config.md §9 names. The HTTP
routes that carry these shapes are in files-api.md; this file defines the shapes and their semantics.

## 1. Namespaces

A **namespace** is one versioned tree: an index (path → Entry), an append-only commit log, a head commit seq.

| Namespace id | Kind | Content | Writers |
|---|---|---|---|
| `spc_<ulid>` (= the spaceId) | space | the synced project folder | laptop, machine, web page, WebDAV |
| `agt_claude` | agent | Claude Code state (§13) | laptop, machine (per sync class) |

Namespace ids match `^(spc_[0-7][0-9a-hjkmnp-tv-z]{25}|agt_[a-z][a-z0-9]{1,31})$` (a lowercase Crockford ULID,
README.md §4); future agents get `agt_codex`, `agt_gemini`, `agt_opencode`. Each namespace has `caseInsensitive`
(default `true`, §5.3), `headSeq` (0 when empty), `trackedFiles` (count of `file` + `symlink` entries,
those in a `.git` too; no guard counts them, §9) and `totalBytes`.

The SQLite schema inside the DO is B1's choice, but it must stay compact (DESIGN §16.1): one commit-log row per commit
(its changes as JSON), index entries packed per directory (or similar; a packed row holds at most 512 KiB, and a larger
directory splits into `(dir, shard)` rows, so no row nears `doSqlRowMaxBytes`, CR-15), few secondary indexes, so that a
first sync of about 100,000 files takes two days of the Free plan's `doRowsWrittenPerDay`, not more (D-805). Over a quota
the router answers `503 platform_quota_exceeded`, never a silent failure. A folder is read by itself: a look at what is
in it takes the rows of that folder and those below, never all of the namespace (D-1127).

## 2. Bucket layout, blobs and chunks

A deployment without a bucket keeps the same keys in storage of its own (§2.4). "The bucket" in this file means either.

### 2.1 Bucket keys

| Key | Content | Written by | Deleted by |
|---|---|---|---|
| `blobs/<sha256>` | one chunk's raw bytes, ≤ `chunkMaxBytes`; immutable; content-addressed (lowercase hex SHA-256 of the bytes) | B1 on `PUT /v1/blobs/…`, blob batches, WebDAV ingest | GC only (§7.4) |
| `checkpoints/<namespace>/<seq>/manifest.json` and `…/index-<part>.jsonl` | disaster-recovery index snapshot (§7.5) | B1 | B1 (keeps the newest 3) |
| `guards/<confirmationId>.json` | stored commit body of a pending mass-delete confirmation when > 1 MiB | B1 | B1 after resolution |
| `hubs/<deploymentId>.json` | `{"deploymentId": "dep_…", "origin": "https://…"}`: a deployment that uses this bucket (D-353) | B1: a GC step in a bucket without its own | the owner, with `checkpoints/`, once another deployment has left the bucket |

Nothing else is stored in the bucket. The bucket has no versioning (R2 has none; history is application-level, §7).
Devices and the web page never get storage credentials: all access goes through the router.

**One bucket, one deployment** (D-353). To the GC of one deployment the files of another are blobs that nothing
references. So every deployment signs the bucket: a GC step first writes `hubs/<deploymentId>.json` when its own is not
there. It deletes nothing while the bucket shows another deployment: a second signature, or under `checkpoints/` a
snapshot of a space that this deployment does not have (a deployment from before the signatures). The step then fails,
and the status carries `cleanup_failing` (§7.4) with the other one's origin, or the space or the key that shows it, and
with what to do. Both deployments do so, and neither deletes a file of the other. The owner gives one of the two its own
bucket, with a copy of `blobs/`, and deletes `hubs/` and `checkpoints/` from this one once that deployment has left it.
The deployment that stays then signs anew and writes every index copy again (§7.5). Its GC deletes nothing before two
`gcIntervalHours` have passed since it last saw the other one: a deployment that is still there signs again in that time.
A deployment from before the signatures does not look by itself.

### 2.2 Blob writes

- `put("blobs/<sha256>", body, { sha256: <hex>, onlyIf: new Headers({"If-None-Match": "*"}) })`: R2 verifies the digest
  (mismatch → R2 error 10037 → API `422 digest_mismatch`); `null` from the conditional put = already stored = success.
  R2 error 10058 (1 write/s per key, two writers racing on one blob) → `head()`; present = success.
- No multipart uploads for blobs: every blob is one put of ≤ `chunkMaxBytes` (4 MiB).
- The router does not verify at commit time that referenced chunks exist (cost); **writers guarantee it**: upload (or
  confirm with `POST /v1/blobs/missing`) every chunk before a commit or a session event names it (an event without room
  is the one exception, stream.md §8.7). When the check is
  older than `blobRecheckAfterMs` by the wall clock once the uploads end (a device that slept in the middle of either),
  the writer checks again, also when nothing was missing. An upload covers a chunk until a commit names it. From then on
  the stored version keeps it (§7.4), and history may release that version. So a device that splits one pass into
  several commits checks before each; when it has checked the whole pass a moment before (§13.6), only the chunks that
  a commit of the pass named since. A put needs no check for a chunk that the version of its `base` names too: it is
  applied only while that version is the stored one, which keeps its chunks. Only a chunk that GC deleted is refused
  (below).
- Nothing of a commit is stored before all of its chunks are uploaded, and a chunk that no commit named stays
  `gcGraceDays` only (§7.4). So the file sync ends a commit at `commitContentMaxBytes` of file content (a larger file
  goes alone): an upload of weeks goes in commits of hours.
- **Touch** (CR-14, D-351): `POST /v1/blobs/missing` (devices), `PUT /v1/blobs/…`, a blob batch and a WebDAV upload
  record a `touchedAt` for every blob they find already stored whose last touch is older than `blobTouchAfterDays` days,
  whatever its upload time (DO table `blob_touch`, at most one write per hash in that time, files-api.md §5). GC keeps a
  touched blob for `gcGraceDays` days (§7.4). So a blob that a writer met stays at least `gcGraceDays −
  blobTouchAfterDays` days longer, which is more than the `blobRecheckAfterMs` in which the writer commits or checks
  again.
- A blob that a request met or stored counts as stored only once the router has recorded the Worker's report of it (the
  touch, and the look at the list below); when the report fails, the request fails, and the writer sends it again.
- **Deleted blobs** (D-352). The router keeps a list of the blobs that GC deleted (§7.4). A blob leaves it when a writer
  stored it again, or with its row. A commit in which a put names a blob on the list is refused with `500 blob_missing
  {sha256}`, before it is applied or held (§4.2). That holds for a restore and a confirmed guard too. So a writer that
  comes too late, or whose blob a purge took, leaves no entry that nobody can read. It checks its chunks, uploads what is
  missing and commits again under a new key. A device does so by itself and at once: the file sync in the same round,
  the agent-state sync up to 3 times in the same flush, since the flush that hands a session over has no next pass. The
  web page and a WebDAV client show an error until the owner saves again.
- When a check or an upload meets or stores a blob on the list, the router waits for a deletion of it that still runs, and
  looks at the bucket once more. The blob is there: it was stored again. It is not there: the missing check lists it as
  missing, and an upload answers `503 unavailable` and is sent again. A deletion may reach the bucket late, so its blobs
  count as not there, without a look, for 1 minute after it failed. The list says which deletions the bucket answered.
  An instance that started since waits for none of those, and for one without an answer only while it is younger than
  16 minutes (an alarm runs 15 at most, and then the minute): the same minute, from when it first reads the list.

### 2.3 Files, chunks, content id

A file's content = the concatenation of its chunks. Writers pick chunk boundaries; readers do not care.

| Profile | When | Rule | Used by |
|---|---|---|---|
| single | size ≤ `singleChunkMaxBytes` | one chunk (empty file: zero chunks) | every writer |
| fixed | size > `singleChunkMaxBytes` | fixed `workerChunkBytes` (4 MiB) chunks, last one shorter | every writer (A1, A2, B2, B3) |

There is one chunking profile (D-76, IM-2): every writer cuts the same file into the same chunks, so the same bytes
always give the same `contentId`, whoever wrote them, and the router never has to re-chunk. Appends re-upload only the
last (partial) chunk and the new ones. 4 MiB chunks keep a single download under the Free plan's subrequest cap
(`downloadMaxChunkReads` 900 × 4 MiB ≈ 3.5 GiB). (Content-defined chunking was dropped: it gave different content ids
for laptop and web uploads of the same bytes; the `go-cdc-chunkers` pin was removed from `go.mod`.)

- **Chunk** = `{ "sha256": 64 lowercase hex, "size": integer 1..chunkMaxBytes }`.
- **contentId** (64 lowercase hex) = SHA-256 of the ASCII text `"lf1\n"` followed by one line `"<sha256> <size>\n"` per
  chunk in order (decimal size). Empty file: SHA-256 of `"lf1\n"`. Symlink: SHA-256 of `"lf1-link\n"` + the UTF-8 target.
  Every writer computes it (cheap: no file bytes are hashed).
- **crc32** = CRC-32/ISO-HDLC (zlib `crc32`) of the whole file content, as 8 lowercase hex digits (`"00000000"` for an
  empty file). Writers compute it while chunking; the zip endpoint uses it (files-api.md §9).
- **etag** = `"` + contentId + `"` (quoted, strong) for files and symlinks; `null` for directories. Same bytes ⇒ same
  ETag on any path; metadata-only changes (mtime, exec) do not change it.

### 2.4 The router's own storage (D-500 to D-509)

With `LUNAFOLD_STORAGE=do` (config.md §4) a deployment has no bucket. Everything of §2.1 is in Durable Objects of the
class `Blobs` (binding `BLOBS`), under the same keys and by the same rules: create-only blobs with a checked digest
(§2.2), GC (§7.4), checkpoints (§7.5). No route changes, and a device or a page needs to know nothing of it. Setup
chooses it for a new deployment in an account where R2 is off (config.md §4, D-802).

**Which object** (D-502). `doShards` objects with the names `"0"`, `"1"` and so on. A key is in the object whose name is
the sum of the key's character codes modulo `doShards`. Neither the number nor the rule ever changes for a deployment
that holds files here.

**Rows** (D-501). Each object has two tables with the same columns, made by its first write: `obj` has the first row of
each stored object, `rest` the others. An object that holds nothing answers without a write.

```sql
CREATE TABLE obj (place INTEGER PRIMARY KEY, key TEXT NOT NULL, offset INTEGER NOT NULL, size INTEGER NOT NULL,
  at INTEGER NOT NULL, data BLOB NOT NULL)
```

- **The place.** Each key has a number *n*: from 0 on, `n = (31 n + c) mod 2^46` for each of its character codes *c*. In
  each table its rows take the first free of 64 places: from `64 n` on for a blob, and from `64 (n - 2^46)` on for every
  other key. Two keys can have the same number, so each row names its key and every search compares it. This rule never
  changes either.
- A row holds at most `doPieceMaxBytes` of a stored object, from `offset` on. `size` is the size of the whole object,
  and `at` is what R2 calls `uploaded`. Rows of another length, from before a change of that number, stay readable.
- The row at offset 0 is written last, and with it the object exists: `head`, `list` and a read go by that row. It is
  refused with `503 unavailable` unless the other rows go on from its end up to `size` without a gap. A row replaces
  those it overlaps, which an earlier try cut in another way: every row under a blob's key holds the right bytes for its
  offset, whoever wrote it.
- The digest is checked before anything is stored: by the object for a blob of one row, and by the Worker, which has
  all the bytes, for a longer one.
- An upload that broke off leaves rows without a first one. The end of a GC run deletes those older than
  `doLeftoverMaxAgeMs`.

**Calls.** One call to an object carries at most `doPieceMaxBytes` of contents, in either direction, so a chunk of
4 MiB takes four. A check, a deletion or a batch of many keys is one call for each object that holds some of them (a
batch: one for each `doPieceMaxBytes`). An object lists its keys in the order of their places. A listing goes through
the objects one after another, and its cursor is the last key, also when that key is gone by the next page. A call that
the platform fails, because the object was replaced or the connection broke, is sent once more (D-508). Only a deletion
is not, as over an S3 API (§7.4).

**One store for each deployment** (D-505). `Control` records where the files are: all in its own storage (`own`), all in
a bucket (`bucket`, and so does a deployment without a record), or some only here and some only there (`both`). Until
the deployment is set up the record is what the deploy names. `own` becomes `both` before the first contents go to a
bucket: an upload, the body of a held commit (§2.1) or a step of the move. A deploy has to fit the record: `do` fits
`own`, a bucket without the binding `BLOBS` fits `bucket`, and a bucket beside `BLOBS` fits all three. Under any other
deploy every route that reads or writes contents answers `503 unavailable` and says which store is missing, the status
says `wrongDeploy` (files-api.md §14.1), GC does not run, and the rest of the router works.

For up to five minutes after a deploy a Worker and `Control` can run with different variables. So the Worker names its
storage in each call after which it reads or writes contents, and `Control` answers `503 unavailable` ("try again") when
its own is another one. Else a new Worker could store in the bucket while the record still says `own`.

**Beside a bucket** (D-506, D-509). A deploy that has a bucket and still binds `BLOBS` moves the files by itself, and
the own storage stays as a second place for the newest work. The record `bucket` says that the bucket has, as far as the
router knows, everything that is here. A piece can still be here alone, after an upload that broke off or gave up. Rule
3 finds it and rule 5 copies it, so a deployment that ever had this storage keeps the binding `BLOBS` for good.

1. **New contents** go to the bucket. After that the own storage gets them too (the object's call `keep`), as long as
   the free day has more left than an upload of its kind stops at without a bucket (files-api.md §3.3:
   `doWaitReservePercent` for what can wait, else `doRowsReservePercent`) and the object has not used its part of the
   room, `doRoomBytes / doShards`. The day pays for what that storage took, and for nothing that went to the bucket
   alone. In this order a request that breaks off leaves nothing there that the bucket lacks. The
   call `write` of an instance of the Worker from before the deploy is refused (`503 unavailable`), so it stores nothing
   behind the move.
2. **A bucket that refuses**, with an error or with no answer after `doBucketAnswerMs`, stops no writer: the own storage
   takes the contents alone. The Worker tells `Control` before that, and the record says `both`. It tells it once more
   afterwards, because the move can have gone by meanwhile. After a silence it asks the bucket nothing for
   `doBucketAnswerMs`: else a file of a hundred pieces would wait for it a hundred times.
3. **A read** asks the bucket, then the own storage, then the bucket once more: objects only ever go from the own
   storage to the bucket, so one that goes between two looks is found. When the bucket refuses and the own storage does
   not have the object either, the read fails and can be tried again. A writer's check (files-api.md §5) asks the own
   storage first, in one call for each of its objects, and the bucket for the rest. It lists what neither shows as
   missing, also when the bucket refuses: the writer sends it again, and rule 2 takes it.
4. **The move.** The alarm copies the keys object by object, a step a second, after the prune, GC and the checkpoints.
   Before it lists an object for the first time it closes it for `write`, with a mark that the object stores (the table
   `sealed`): a busy object goes on with the version from before a deploy for up to five minutes, and that version still
   takes writes. A step ends after `doMoveStepMaxBytes`, and copies at most `blobBatchMaxCount` keys. The bucket checks
   every digest, and a copy is create-only, so a step that broke off is just done again from the last recorded key.
   After the last key the record says `bucket`. When the bucket refuses something while the copy is under way, or later,
   the copy goes over the keys once more, for what was stored from `doMoveOverlapMs` before that on. A refusal before
   the first step changes nothing: that copy takes everything. Before each step the router looks whether another one
   uses the bucket (§2.1, D-353): its GC would delete what it does not know, so then nothing is copied and nothing
   leaves the own storage.
5. **Room for the newest work.** Each hour, an object whose use is `doDropStepPercent` of its part of the room above
   `doKeepPercent` of that part gives up what it has longest, down to that share. The rest of the room is for what comes
   while the bucket refuses. Everything is put into the bucket once more right before it is deleted here, and only what
   the bucket took then is deleted. So nothing leaves the own storage that the bucket does not have, whatever went wrong
   before, and a piece that was gone from here and came back meanwhile stays.
6. The move waits for the next free day when the reserve of this one is reached, and rule 5 from `doDropRowsPercent` of
   it on. A step that fails waits like the rest of the maintenance (§7.4), with the part `move` in `cleanup_failing`.

The status shows the first move (files-api.md §14.1, `storage.move`). A deployment whose files went to a bucket cannot
go back to one without.

**What Cloudflare keeps** (D-507). A deletion here, a purge too (files-api.md §8.9), stays in Cloudflare's recovery
points of the object for 30 days. Deleting the Worker deletes this storage with it, the checkpoints of §7.5 included.

### 2.5 What goes up first, and what waits (D-805, D-806)

A router's room and its free day end (files-api.md §3.3). So a device says of each upload whether it can wait, and the
last part of both is kept for those that cannot.

**What cannot wait** goes up without a mark (files-api.md §5):

- every change to a project that the router has;
- a new project on a server: an agent has just made it, and no other machine has it. It is a first copy in all else;
- the state of a session that syncs (§13.3), and of one that is asked for (`session.upload_request`) or handed over;
- a `Flush`: all of the above. For a session that goes to another device it is also the whole project around the
  session's folder, which the router may not have yet. Other projects that wait go on waiting, also with a path that the
  flush was given first, and the flush is complete without them. On a server it sends them too, and fails when the router
  refuses one; for a session that goes to another device only when that is the session's own. The flush before a start on
  another device (config.md §3, `folder`) is the same with the project of its folder;
- settings files that take back a permission (§14.6).

**What can wait** goes up with `Lunafold-Upload: wait`: the first copy of a project on a computer, and the first copy of
the agent's setup.

**A project, on a device,** is the outermost folder below the linked one that holds a `.git`, a folder or a file: what is
in it, such as a submodule or a worktree, arrives with it. Around a path without one it is the linked folder itself, when
that holds a `.git`, and else the folder directly below the linked one. Files directly in the linked folder belong to the
linked folder. This is a unit for sending only: the router's list of projects (§17) has rules of its own.

**The router has a project** once a round of this device left nothing of it waiting. The device keeps that on its disk,
so a first copy that was cut goes on as one. A device from before this section takes every project that it has a record
of as there. A folder that moved on this disk (`movedFrom`, §4.1) is a change to the project it was. That holds in the
folder of a new project too (D-994): a folder with a `.git` in it, or one that was in no repository, goes up at once, with
the folders above it bare, and what changes in it later does not wait either, also when a folder around it moves on or
becomes a repository. A part of a repository goes with the project that it is in now. A new project that waits and moves,
alone or with a folder around it, is still a new one. A move to the place of a first copy that was cut waits with it,
until another folder is at the old place or a folder around that place moves.

**A round** sends first what cannot wait, in the order of §12 and §9 as ever. Then come the first copies, project by
project, each in that same order: one that was begun before the others, then the one used last (the newest `mtimeMs` of
its files). What cannot wait and comes meanwhile goes next, after at most `uploadConcurrency` × `chunkMaxBytes` more of
the first copy, or `uploadConcurrency` × `blobBatchMaxCount` contents of it.

**A project goes whole or waits whole.** Before the first byte the device asks which of its contents the router lacks
(§2.2), and compares their size, with `blobOverheadBytes` for each, to `room`; for one that cannot wait, to `roomNow`.
One that is larger waits, and a smaller, older one passes it. One whose contents the router has already goes in any
case. **One file that cannot go waits alone** (D-1370, D-1371): see below. Where devices exchange big files (data-moves.md), its big files do not hold it either: those that only the router's room makes ordinary ones (data.md §2.1) are left out of a
project that does not fit with them, and the data layer has them. All contents go up before the first commit, each small file as it is right before its request; a larger one that
changed meanwhile comes right after the project (§4.1). So the other machines see a project once all of it is there, and
none of it when the room or the day ends in the middle. A delete whose content goes up in a project that waits (a file
moved there) waits with it. The first copy of the setup goes the same way.

**A refusal** (`507` for the room, `503 platform_quota_exceeded` for the day) of a first copy ends nothing: the rest of
the round goes on, pulls and live edits too, and the status has no error. First copies are asked for again after
`uploadHoldRetryMs`, or at the end of the used-up day plus the device's own part of `uploadHoldSpreadMs`, and earlier
when `room`, the setting `storageBudgetBytes` or the storage changes, or on a rescan that the owner asks for. A device
that heard a `room` before asks for one content first: every answer tells the room. A refusal of any other upload is an
error, and it is asked again after the same times, not at every pass. The end of the used-up day is read by the clock on
the wall in both cases: a device that slept over it goes on within `reconnectMaxMs` after it woke up, and a refusal right
after the end, from a platform whose new day began a little later, holds for `uploadHoldRetryMs` and not for another day.
What was refused stays pending in both cases, and a delete keeps its place behind it: else a file that moved would be gone
on the other machines. After a wait the check of §2.2 runs again before the commit (`blobRecheckAfterMs`).

**A `507` for a file that is data without room** (data.md §2.1) is its answer: that file goes to the data layer, and the other
changes of its commit go on.

**One file that cannot go waits alone** (D-1370, D-1371). Everything else of its round goes.

- **A file of `dataMinBytes` or more** goes by itself, after the projects and the edits, and can wait: it never takes the part of the
  room and of the day that is kept for the newest work. So a new project is there without it, and an edit beside it goes at once.
- **A smaller file of a project that the router has** goes with the other changes. The device compares what the router lacks of each
  with `roomNow` before the first byte, the smallest first. One that does not fit waits. When the router refuses although there seemed to be
  room, what its new answer leaves no room for waits, and all of them when that is nothing. `lastError` is
  `insufficient_storage` while one waits: the newest work is only here. The small ones wait with one hold for all and go together again,
  many to a request, as many as have room by then. So a hub that is full, or that tells of room and stores nothing, is asked as often for 3000 files as for one (D-1681).
- **Of a `.git` all that changed waits together**, since no branch may go before the objects that it names, and nothing of it is
  deleted at the router. So does a database with its `-wal`: a `-wal` that is gone here is deleted in the commit that has the new database,
  however large that is (D-1678).
- **A delete goes at once,** since it can make room. Only the delete of the place where the text of a waiting file was before waits with it, until
  the file is at the router under its new name: the same file on the disk, whatever its size and whatever changed in it, or a text of at most
  `singleChunkMaxBytes` in the same project, at most twice as large or half as large. The deletes of the folders around that place wait
  too. A file that is younger than the record of the old one only got its number on the disk, and is not the same (D-1680).
- **A file over `maxFileBytes` never goes.** An object of git, such as a pack, holds back all that changed in that `.git`, until it is
  gone, also when a line in `.lunafoldignore` names it: on the other machines git would find branches without their commits. When a line
  leaves out the whole `objects` or `objects/pack` of a repository, its refs stay here and are named (`commits_left_out`). A line for the whole
  `.git` leaves both out, and nothing waits. What git-lfs keeps in a `.git` holds nothing back: git has the pointer (D-1679).
  What its person does with one next is done to the version that the router has: made small again it is the next version, and
  deleted it is deleted everywhere.
- **It is named** on the device where it lies, with its size and the limit (files-api.md §3.2, `invalid_name` with `no_room` or
  `maxFileBytes`), and is `Held` in `Syncer.Unsent` with why: no flush and no handoff waits for it. A start that needs it is
  refused with that reason (jobs.md §14.3), and the end of a command says that it waits (jobs.md §13.9). It is asked for
  again like a first copy. It is deleted nowhere, and its older version stays at the router and on the others.
- **One that never goes although there is room** is named too (`not_whole`): a file that changed in each of its rounds for
  `gitLockMaxWaitMs`, the time after which a database that a program has open is named. It is tried on, and the name ends when it is up.

**What comes down** goes in the order of the change log, so while one file of `dataMinBytes` or more comes, all that changed after it
waits, also in another project. `ComesNow` names it: in a start that waits (jobs.md §14.4) and in `lunafold status` (D-1682).

**What waits** is in the device's status (stream.md §7.6, `waiting`), and what of a session is on this device alone in
its registration (stream.md §7.5, `behind`). On a server it is in the `pendingPaths` of a release too (handoff.md §2.1), a
new folder as one path. A router from before this section tells no `room`: then everything goes, and only a refusal
makes a first copy wait.

**The unit is a project** also for what a person keeps on one computer (keep-here.md §1): the outermost folder with a
`.git`, else the folder directly below the linked one. A folder that is kept is no first copy: it is looked for its mark
before its first name goes up, and then nothing of it counts, waits or goes.

### 2.6 The look at the room before the first upload (D-1405 to D-1409)

Setup looks at the room once, right before it starts the program that sends files: on the computer that makes the router,
and on one that joins with a folder that has files of its own. It asks `lunafold first-look --room <dir>` (architecture.md
§4.2), which answers `RoomCheck` (schema config.json) and writes nothing.

- **What counts** is what the sync would send: the same walk and the same rules (§10), without the folders that stay on
  this computer only (keep-here.md), by names, sizes and times alone. Each chunk of a file counts with `blobOverheadBytes`, as
  the router counts it. When not everything fits and the router has files of the workspace already, those it has at the same
  path with the same size and `mtimeMs` do not count. The agent's own files, its setup and its conversations, are not in the
  count: where they sync they take room too, so a folder that fits by less than they take can still wait in part.
- **The room** is what first copies may take: from `GET /v1/status`, `storageBudgetBytes` less `storage.usedBytes`, and
  on the router's own storage less `doRoomReserveBytes` too; nothing with `storage.full`. A `usedBytes` below 0 is 0. Without
  `storage` in the answer nobody knows (`roomBytes` is absent, `fits` is false). The router says this from its own count, so the
  program also asks for one blob (`POST /v1/blobs/missing`): a bucket that is gone, such as one whose card was taken away,
  refuses that, and then the look has no answer.
- **The projects** are those of §2.5, the largest first, each with all of its files, the big ones too. `inside` counts the projects
  below a plain folder: whoever keeps that folder on this computer keeps them here with it (keep-here.md §3).
- **`waiting`** is what has no room when all goes up in the order of §2.5: a project, after them all a file of `dataMinBytes` or more
  by itself, or a whole `.git` with such a file in it. It is a list of its own, since what waits is often old and small and
  not among the largest projects. It is a forecast: what really waits is in the device's status.
- **A file over `maxFileBytes`** is in `tooLarge` and counts nowhere else. No other machine gets it, since the separate way for
  very large files sleeps (config.md §3). Of one in a `.git`, setup says that the commits of that project stay here with it.
- **`left`** is what stays on this computer for another reason, each with it: its name cannot sync (`name`, §5.1), this user may not
  read it (`unreadable`; on Windows only a folder, since a file tells it when it is opened), it is the folder of a database server
  (`database`, §8.3), or on Windows it leads to another place or has its contents in a cloud (`elsewhere`). `fits` is false then.
  What a rule leaves out (§10), and a socket or a pipe, is not in it.
- `git`: a repository is in the folder. Setup then says one fixed sentence, in both ways of setup and also when not everything fits: `What Git
  ignores, such as node_modules, stays on this computer.` It has no name and no number, since nobody walks through what git ignores (D-1561).
- `days`: on the plan `free`, about a row for each file and for each started `doPieceMaxBytes` is more than first
  copies may write in one day.

**When everything fits** setup says one line and goes on. **Else nothing goes up before the person's word.** Setup says how
much there is, how much fits, the largest projects by name, all that waits, each file that is too large or cannot sync, and what
can be done: keep projects on this computer only (keep-here.md §9), leave a file or a folder out (`.lunafoldignore`), or add
storage (config.md §4). Then the person picks projects that stay, looks again, or answers `go`. After each pick it looks again.
`go` starts the program: what fits goes, and what waits is named. No answer of the program within `setupRoomCheckMs`, or a room
that nobody knows, is said too and asks the same. A folder that fits and takes `storageWarnPercent` of the room or more is
told where to look later.

**A program of an earlier time** is taken away before setup asks (`init --recover`, and a computer that joins again): else it
would send the folder with the new key meanwhile. After the word setup installs it again.

**Without a terminal** the same is said, and setup stops with `room_short` before the program starts. The two words are
flags: `--keep-here <name>` and `--send-what-fits`.

**Later** the same facts are in the device's status: `waiting` has the names (stream.md §7.6), and the warning `no_room` has each
with its size (§2.5). `lunafold status` says them, each once, with how much the router holds (config.md §3), and so does the
owner's page (files-api.md §14.1).

## 3. Index entry

| Field | Type | Req | Values / notes |
|---|---|---|---|
| `path` | string | yes | normalized relative path (§5) |
| `kind` | string | yes | `file` \| `dir` \| `symlink` |
| `version` | integer ≥ 1 | yes | commit seq of the commit that last created or changed this path (put, mkdir, move/copy target, restore) |
| `size` | integer ≥ 0 | yes | bytes; dir: 0; symlink: UTF-8 length of `target` |
| `mtimeMs` | integer | yes | writer-reported modification time |
| `exec` | boolean | yes | file: executable bit; dir/symlink: `false` |
| `chunks` | [Chunk] | file | omitted in listings unless requested (`chunks=1`) |
| `crc32` | string | file | 8 hex |
| `contentId` | string | file, symlink | 64 hex |
| `etag` | string \| null | yes | §2.3 |
| `target` | string | symlink | raw link target as read by `readlink` (never followed, never tokenized) |
| `deviceId` | string | yes | writer (`dev_…`, or `apw_…` for WebDAV, `wss_…` for the web page, `router`) |
| `deviceName` | string | yes | writer display name |
| `bytesFrom` | string | no | whose bytes these are, when the writer only renamed, copied or touched the file (§4.1); a writer as in `deviceId` |
| `committedAt` | integer | yes | |
| `conflictOf` | {`path`, `deviceName`, `at`}\|null | yes | set when this entry is a conflict copy (§8) |
| `result` | `true` | no | a file or a symlink that came home as the result of a command by its name: a device writes it although git ignores the path (§10.5) |
| `cut` | `true` | no | only with `result`: its command was cut off soon after it wrote the file, so it can be half of one (§10.5) |
| `wal` | `true` | no | only a file: a SQLite database that went up with its filled `-wal` in the same commit (§18.11) |
| `data` | `true` | no | the file is a big one now, and this entry is what it was before: a device that knows big files leaves the path alone (data-moves.md §4.5). The router says it as it is at the time of the answer, and stores it nowhere |

- **Directories are explicit entries** (empty folders and MKCOL exist). The root `""` is implicit: never stored, never
  changed; `stat("")` returns a synthetic `dir` entry with `version` = `headSeq`.
- A directory's `version` changes only when the directory entry itself changes, not when children change.
- Tombstones are not kept in the index; deletes live in the commit log (§6, §7).

## 4. Commit protocol

### 4.1 CommitRequest

| Field | Type | Req | Notes |
|---|---|---|---|
| `idempotencyKey` | string | yes | 16–128 chars `[A-Za-z0-9_-]`; a ULID per logical commit, its time by the router's clock (the offset of the latest `welcome`), in the space and the agent namespaces alike (D-602); reused verbatim on retries |
| `changes` | [Change] | yes | 1..`commitMaxChanges`; each path appears in at most one change (as `path`, `from` or `to`), and recursive subtrees do not overlap other changes → `422 invalid_request`. A recursive subtree is that of a `delete` with `recursive: true`, of a `move`'s `from` and `to` and of a `copy`'s `to`; a `delete` without `recursive` covers only its own path (D-328) |
| `epochs` | {sessionId: integer} | conditional | required when any change touches `sessions/<sid>/…` in an agent namespace (§13.4), unless `seen` names the session |
| `seen` | {sessionId: integer ≥ 0} | no | the version of the stored `sessions/<sid>/transcript.jsonl` that this computer's copy goes on from, 0 when none is stored. It stands for the epoch of a session that no other device holds, while Lunafold's own sessions are off (config.md §3); else it is ignored. Its holder may send `seen` in the place of its epoch too. Another version is stored → `409 conflict` with the path of the transcript; another device holds the session, or a grant is on its way → `409 stale_epoch`. A server's conversation is refused with that whatever it names (§13.4) |
| `options` | CommitOptions | no | |
| `message` | string ≤ 200 chars | no | shown in history (e.g. `WebDAV PUT`, `restore`, `web edit`); `setup` marks a laptop's own changes of the config class (§13.7), `permission removed, was version 123` its version of a project's settings file over a machine's, where 123 is the version it had (§10.4) |

CommitOptions:

| Field | Type | Default | Notes |
|---|---|---|---|
| `autoParents` | boolean | `false` | create missing parent directories (devices, web uploads); WebDAV uses `false` |
| `force` | boolean | `false` | ignore enforced locks held by others; allowed for web sessions (the owner) only, `403 forbidden` otherwise (admin tokens cannot commit at all, auth.md §12; D-71) |
| `lockTokens` | [string] | `[]` | lock tokens the writer submits (WebDAV `If` header) |
| `clientGuard` | {`reason`: `batch_threshold`}\|null | `null` | the device-side guard tripped: store as a pending confirmation, never apply until confirmed (§9) |
| `onConflict` | `fail` \| `conflict_copy` | `fail` | `conflict_copy` is valid only for a commit with exactly one `put`: on a base mismatch the router writes the content to a conflict-copy path (§8) instead and returns `200` with `conflictCopy` |
| `allowProtected` | `true` (only value) | absent | web sessions only: allow changes to protected paths (§10.4); needs a step-up within `stepUpMaxAgeMs` (auth.md §4.4), else `403 step_up_required` |

Change (discriminated by `op`):

| `op` | Fields | Semantics |
|---|---|---|
| `put` | `path`, `base`, `kind` (`file`\|`symlink`), `size`, `chunks` (file), `crc32` (file), `contentId`, `exec` (default false), `mtimeMs`, `target` (symlink), `conflictOf` (optional), `neverSyncOverride` (optional `true`, laptops only, §10.3), `fromData` (optional integer ≥ 1, devices only: the file was a big one until now, at this version, data-moves.md §4.5), `bytesFrom` (optional, see "Whose bytes a version has" below), `result` (optional `true`, devices only, §10.5), `cut` (optional `true`, only with `result`), `wal` (optional `true`, only a file, §18.11) | create or replace a file or symlink; replacing a `dir` → `409 conflict` |
| `mkdir` | `path`, `base`, `mtimeMs`, `fromData` (as for `put`: a big file was at this path until now), `movedFrom` (optional path), `movedFromVersion` and `seenSeq` (optional, only with `movedFrom`) | create a directory, or with the `version` of a directory that is there write its entry again. `movedFrom`: where this folder was before it was renamed or moved, `movedFromVersion`: the version of its entry there, and `seenSeq`: the namespace seq the writer had applied (see "Folders that moved" below) |
| `delete` | `path`, `base`, `recursive` (default false), `seenSeq` (optional integer ≥ 0, read with `recursive: true` only) | delete; a non-empty directory needs `recursive: true` → else `409 dir_not_empty`. With `seenSeq` a recursive delete leaves what was written after that seq (see "Folder deletes" below) |
| `move` | `from`, `to`, `base` (on `from`), `toBase` (on `to`, default `{absent: true}`), `mtimeMs` (optional) | atomic rename of a file, symlink or whole directory subtree; dead properties move with entries; locks on the old paths are dropped. If `to` exists and `toBase` is not `absent`, the destination (with its whole subtree) is replaced in the same commit |
| `copy` | `from`, `to`, `base` (on `from`, default `{any: true}`), `toBase` (default `{absent: true}`) | atomic copy of a file, symlink or subtree (chunks shared, dead properties copied, locks not copied); destination replacement as for `move` |

`Base` (exactly one key): `{ "version": int }` (entry version must equal) \| `{ "etag": string }` (entry etag must
equal) \| `{ "absent": true }` (path must not exist) \| `{ "any": true }` (no precondition). Devices use `version` or
`absent`; `any` only for restores, the config-class writes of a laptop from before D-390 (§13.7) and, with a router
from before D-400, the `.git` authority overwrite (§12); every use is recorded.

**Whose bytes a version has** (D-901). The writer of a version is who sent it, and that is not always who made it: a
laptop that renames a file of a server, copies it or gives it another time writes a new version with the same bytes. So
a laptop sends `bytesFrom` with a `put` when it knows a version with the same `contentId` that is not its own: that
version's `bytesFrom`, else its `deviceId`. Of several the oldest counts, and a version that the laptop made itself
before all others. A server with some of the projects sends it of two kinds of git's files alone: an object, and `gitdir`
in the notes of a worktree (server-projects.md §5). The router keeps the field in the entry unless it names the writer,
and a restore (§7) sets it from the version that it brings back. It proves nothing in favour of a writer: a reader trusts
a version less for it, and never more. A device from before sends none, and a router from before leaves it out.
Environment.md §11.3 reads it.

**Folder deletes: a delete removes what its writer saw** (D-327, D-328). The `base` of a delete covers the deleted
path only, and a directory's `version` does not change when its children change (§3). A writer that deletes a
directory therefore also says what it had seen inside it, in one of two forms:

- **Folded**: one `delete` with `recursive: true` and `seenSeq`, the namespace seq the writer had applied when it
  decided the delete: a device's feed position, or for the web page the `asOfSeq` of the listing the owner deleted
  from (files-api.md §7.2). The router removes the entries of the subtree whose `version` is at most `seenSeq`. An
  entry written after `seenSeq` (created, changed, moved in or restored) stays, and so does every directory above it
  up to and including `path`. This is not an error: the commit is applied, and its result names what stayed (§4.3
  `kept`). Locks and dead properties go with the removed entries only.
- **Entry by entry**: a `delete` of each entry the writer knows, each with its own `base`, deepest first, and then a
  `delete` of the directory without `recursive`, all in one commit. An entry that changed fails its base (`409
  conflict`): the writer keeps that entry and sends the rest again. An entry the writer did not name leaves the
  directory non-empty (`409 dir_not_empty`): the writer keeps the directory and sends the rest again.

Both forms end the same way: what the writer saw is gone, and what it had not seen is still there, in its directory.
A device folds a directory when it is caught up with the feed, every entry it knows below the directory is gone from
its disk, the subtree is within `commitMaxAffectedEntries`, no remote change at or below the directory was read
from the feed without reaching its disk (one that waits to be applied or fetched, one that waits for a folder that
nobody may read here (§8.1), one that waits for review on a laptop (§10.4), one its disk refused, `unsafe_path`, or one
inside a `.git` whose file had changed here too, so that the answer to the device's own change decides, §12.3, D-1482),
and no record at or below the directory is newer than its feed position (a version it took from the index or from a
conflict before its pull read that commit: the router would keep that entry, which the device had, and bring it back).
Otherwise it deletes entry by entry (a device that is behind the feed, or a directory with an entry the device does
not keep on disk, such as one its ignore rules exclude).

What a device does with the answer (D-331). After a folded delete that left entries, the device forgets the files
and symlinks it knew below the directory, as after a delete that took everything. What stayed arrives through the
feed as the other writer's change. A file the owner put back on the disk in the meantime is then a new local file,
which is uploaded again: the device's own delete, read back from the feed, never removes it. This holds also when the
device reads its own commits a second time, as after a restart while a change waited (D-1530). A directory that stays
is materialized again on the device, and so is an entry whose delete lost to a newer version. After `409
dir_not_empty` the device takes back the directory only: the deletes of the entries it named are sent again and stay
deletes, also when that commit fails. The device then reports warning `delete_kept {path, kept, count, reason}`
(files-api.md §3.2): its message names the directory, up to five of the entries that stayed and why (another device
wrote them and the device had not received them, or the device does not sync them), and `kept` lists up to 20 of the
`count` entries. After `dir_not_empty`, and after a held delete the owner confirmed (§9), the device names the
entries once its next pull is through, since what another device added arrives with it. An entry whose own delete
lost to a newer version is reported with reason `changed`, one warning per entry and at most 20 for one answer of
the router: the 20th names the rest of that answer. The warning goes when a later delete of `path` goes through or
`path` is gone everywhere.

A router from before this rule answers the entry-by-entry form with `422 invalid_request` (`overlapping_changes`):
the device sends the commit again without the directory deletes that have other changes below them, and deletes those
directories by themselves in a later round. Such a router ignores `seenSeq`.

A `delete` with `recursive: true` and no `seenSeq` removes the whole subtree as it is when the commit is applied.
WebDAV sends that under the recent-other-writer guard (§9), a laptop sends it to reject a held directory (§10.4), and
so do clients from before this rule.

**Folders that moved** (devices, D-382). A folder that is renamed or moved on a disk reaches the router as deletes at
the old path and `mkdir` and `put` changes at the new one. Only the device can tell that it is the same folder, and it
says so: `movedFrom` on the `mkdir` names the path the folder had before, `movedFromVersion` the `version` of its entry
there as the device knew it, and `seenSeq` the device's feed position, as in a folded delete.

- **Which folder.** One that is not at the last place where the device knew it: it had recorded the folder's inode at
  another place, that folder is no longer there, and a file in it, or in a folder that moved with it, is still a file
  recorded for it: the same name, inode, size and modification time. With a folder that it sends the device records one
  of the files right in it, the one whose last change is the oldest: an upload of many commits sends the folders ahead
  of the files, and a folder can move on before a file of its own went out. When an entry is at the new place already, the
  `mkdir` has its `version`. The inode alone would be wrong: a Linux file system gives the inode of a deleted folder to
  the next one. Of the files in a `.git`, only those right in it count, such as `HEAD` and `index`: clones on one disk
  can share the objects. A folder on another volume that is mounted in the space is left out: it has numbers of its own.
- **Which place.** The last one at which the device knew the folder. Only the outermost folder of a move is named, and
  no `.git` nor a folder inside one. What stayed where it was, or was made there, while the folder around it became
  another one, is named with its own path: it does not go along with the one that was around it. Of what stayed, a file
  says so here, too: a clone in the place of a deleted folder can get the inodes of the folders in that one.
- **Another folder in its place.** A folder that is another one than the device recorded at its place is written again,
  with the `version` of its entry, also when it has no `movedFrom`: when it holds a `.git`, when the one before is
  somewhere else in the space now, or when a look at the whole space found that one nowhere and no repository is
  around. So is the `.git` folder itself, when another one is in its place that lacks objects of the one before. On
  Linux the device compares for these two also when they were made, since the new one often gets the inode of the
  deleted one (D-1171). It can hold the very bytes of the one before (two `git init` write the same), which no device
  sends twice. By its entry the router looks at what is there, and knows that what left the place is not around it
  (§17.2, §17.4). Inside a repository a folder that replaces a deleted one is not written again (a build does that all
  day), nor is one that the device itself made for what other devices wrote in it.
- **In one commit,** ahead of the other changes, as far as `commitMaxChanges` allows, with the new folders above them:
  the router reads every `movedFrom` against the places before that commit. So two folders that swap names, and a new
  version that takes the old one's place, are told apart. When one commit does not hold everything, these `mkdir`s have
  one of their own, with the `.git` of the repositories in them. Everything else follows, and the deletes at the old
  places come last: after the puts they count as moves (§9), and no commit that waits for the owner holds a `movedFrom`.
  A folder without a `.git` that took such a place comes after those deletes, since the `.git` there goes with them.
  Only a delete that frees a name (another spelling of what gets it, §5.3) goes ahead of that.
- **Both ends.** A device that finds such a folder in a partial scan, a repository gone from its place, or a listed
  folder gone or replaced a moment later, looks at the whole space until two looks agree and the files it then reads are
  the ones it saw, at most `movedLooksMax` times; a folder that is still on the move then waits for the next scan. The
  delete of a folder around it waits with it. So do all moves when it is a repository that may have left one of the
  folders that moved, since the router would take its project along with that folder (D-922). The device does not look
  again for folders that lie in a repository, before and after, and hold no `.git`: no project moves with those, and a
  build or git itself makes and removes them all day. Nor does it for the same moves after a round that failed. It
  stores the records it dropped or replaced until the second full scan after that has gone through, since it can find
  the old place empty, or taken, before it finds the new one. While it leaves a folder alone after a lost lease (§8.2)
  it drops none of them: the folder can have moved in there.
- **Cut off.** The device stores that a commit with a `movedFrom` went through before it sends the next one. When the
  answer to one is lost, it reads the feed before it names a move again. A commit of its own in there that it does not
  know, with the paths and contents it sent last, is that one. A folder that is another one than recorded, and what is
  in it with the same bytes, is recorded only when the changes of that look went through (D-922). Until then the router
  speaks of the folder before, and every look finds the same moves.

A WebDAV `MOVE` in parts (webdav.md §7.2) has `movedFrom` on the `mkdir` of the new folder. The router uses it for the
ids of projects and for nothing else (§17.2). It is no part of the entry, the log or the feed, whose `movedFrom` (§6) is
that of a `move`. A router from before this rule ignores it.

**Files that change while they are sent** (devices, D-608). A round never fails because of them, and they hold back no
other file.

- A file of up to `blobBatchItemMaxBytes` whose bytes are no longer the ones that were hashed is read once more, whole,
  right before its request. That reading goes up: its hash, size and time are those of the commit and of the device's
  record, so the next scan sees every later change. The bytes that go up are the bytes that were looked at for secrets
  (§10.3).
- A larger file that changed and one that is gone leave the round. So do a file of git other than an object, a change
  that is committed alone, and a file that a save has just emptied: half of any of these can do harm elsewhere. The rest
  goes up now, and what left comes in a later round. Bytes that broke on the way (the router's `digest_mismatch`, for a
  file that did not change) are sent again, `blobSendTries` times in a round.
- Files that never stand still for `fileSyncDebounceMs` start a round after ten times that. In such a round a file that
  went up less than `busyFileSyncMs` ago waits for a later one. Not in a flush, never a file that changed for the first
  time in that time, never a file of git or one that says what may sync or what an agent may do (§10.1, §10.4), and no
  longer once the writing stops for `fileSyncDebounceMs`.
- **A file that is gone for a moment is not deleted** (D-1570). Word, Excel, vim and others take the old file away and then
  give the new one its name. So before the delete of a file goes, the device looks for it once more. When it went less than
  `goneLookMs` ago, as the time of its folder or the watcher says, it gets that long to come back first: one wait for all
  files of the round. The device looks for them again and again in that time, since a program that saves all the time has
  taken the file away once more at its end. The wait is over when all of them are back. One that is back leaves the
  round, like a file that changed, and a flush takes it along in the same flush. A file that this disk has under the same
  name in other capitals now was renamed (§5.3): its delete goes at once, with the new name. The same rule holds in every
  kind of round. A document that is a folder (`.rtfd`) goes and comes back as a whole: when the folder of a file is gone
  too, the first folder above that is still there says when, and the delete of a folder leaves the round with that of a file
  in it. And since a round may send a big file first, each file is asked for once more right before its delete is sent
  (D-1571). The rule is not for a database (§8.3) or what is in `.git`, which has rules of its own (§12.2, §12.3).
- **A file that is empty for a moment does not go empty** (D-1611). Notepad and many scripts write in place: they empty the
  file, and then write the new text. So a file that had a text here and has none now is looked at once more before it goes.
  When it was emptied less than `goneLookMs` ago, as its own time says, it gets that long to have a text again, in the same
  one wait as the files that are gone. One that has a text again leaves the round, and a flush takes it along in the same
  flush. One that stays empty goes as it is, since a person can empty a file. No wait for a file that is new, that was empty
  before, or that was emptied longer ago. This holds in `.git` too, where a `HEAD` or a ref without text never goes (§12.3).
  It is not for a database (§8.3).
- A round that looks at a few paths only keeps what waits elsewhere.
- While a file waits, the space's status is not `idle`, and a release names it (`Syncer.UnsentPaths`, handoff.md §2.1).
  So it does with a file that grew over `maxFileBytes`, and with the files of a folder whose lease is lost (§8.2). A
  file that this user may not read waits for nothing, and a warning names it (§8.1). On Windows it waits and is named like
  one that a program keeps from being read, and with either goes what waits for it (§8.1).
- **The second flush of a release** (`Syncer.FlushRest`) looks only at what the watcher named, at what waits, and at what
  went up since the folder opened, or in the last `busyFileSyncMs` when that was more than `commitMaxChanges` files:
  macOS names a file that a program holds open only when it closes it. It looks at the whole folder when the watcher
  lost events or does not watch every folder (§8.1), or when it does not tell of a file made at that moment within
  `watcherCatchUpMs`.
- A downloaded file counts as applied only when the device has seen it at its place after the rename. When its folder
  went away in between, the download is tried again.

### 4.2 Evaluation (router)

All preconditions are evaluated against the state before the commit; the commit is applied in one SQLite transaction
or not at all. Order of checks and their errors:

1. Auth and scope (`401`, `403 forbidden`, `403 space_not_allowed`, `403 read_only`).
2. Namespace exists (`404 not_found`); paths valid (`400 invalid_path`); never-synced check (`422 never_synced_path`,
   §10.3; agent namespaces too, without overrides, §14.5) and protected-path check (`403 protected_path`, `403
   step_up_required`, §10.4; both checks cover every entry of a recursive delete, move or copy and match
   case-insensitively in a space with `caseInsensitive: true`; for principals other than devices the protected check
   also covers the ancestors `autoParents` would create), or agent layout check
   (`422 invalid_agent_path`, `403 forbidden` for class rules, §13.2).
3. Idempotency (records keyed by principal, route and key, files-api.md §1): same `idempotencyKey` within
   `idempotencyTtlMs` and the same request hash → the stored result (status and body) is returned; same key, different
   body → `422 idempotency_mismatch`; a ULID key older than `idempotencyTtlMs` → `422 idempotency_expired`. After
   `idempotency_expired`, or a `409 conflict` on a retried commit, the writer treats a change whose intended result is
   already current as done (a put whose current `contentId` is its own, a delete of an absent path, a move whose target
   has the `contentId` and whose source is absent) and commits the rest under a new key (CR-39). This holds for any
   `409 conflict` whose `details.conflicts[].current` equals the change's intended result (same kind and `contentId`
   for a put, `null` for a delete): the writer cannot tell its own lost attempt from an identical write, and the result
   is the same.
4. Fencing: every `epochs` entry and every touched `sessions/<sid>/` path (§13.4; a touched session without an `epochs`
   entry fails too) → `409 stale_epoch`. A session that `seen` names, and that nobody holds, is judged by that version
   alone, whatever its epoch says, while Lunafold's own sessions are off: another one is stored → `409 conflict` with
   the item of its `transcript.jsonl` as in step 6.
5. Locks (§11.3) → `423 locked`.
6. Base preconditions: every failing change is collected → `409 conflict` with `details.conflicts: [{path, expected:
   Base, current: Entry|null}]` (all of them, not only the first; `current` has no `chunks`, no `data` and no
   `wasData`). For a device's change inside `.git`, objects apart, an item also has `authorityDeviceId`, the
   repository's git authority (§12), or the device that asks when the repository has none. An item has `data: true` when
   the file at the path is a big one and the change does not say `fromData` with its version (data-moves.md §4.5): then
   it is one whatever its base. A `.git/**` change with `base: {any: true}` from a device that is not the git authority
   → `409 not_git_authority` (§12).
7. Structure, with the changes applied in request order: parent missing without `autoParents` → `409 parent_missing`;
   an ancestor that is a file or symlink → `409 parent_not_dir` (§5.4); delete of a non-empty dir without `recursive`
   → `409 dir_not_empty` (a dir whose entries earlier changes of the same commit deleted is empty; a recursive delete
   with `seenSeq` leaves the entries written after it and is applied, §4.1);
   case collision (§5.3) → `409 case_conflict` `{path, existingPath}`; replacing a dir by a file or vice versa →
   `409 conflict`; affected entries > `commitMaxAffectedEntries` → `413 too_large`. Then the chunks: a put that names a
   blob which GC deleted (§2.2) → `500 blob_missing`.
8. Guards (§9: mass delete, mass change, recent other writer) → `409 mass_delete_guard`; storage budget (files-api.md
   §3.3) → `507 insufficient_storage`.
9. Apply: new versions = the new commit seq; append the log record; update `trackedFiles`, `totalBytes` and, in a
   space, the projects (§17.3); broadcast `sync.head` to devices and `files.changed` to viewers; reply.

Platform quota errors (Free daily row writes, `SQLITE_FULL`) → `503 platform_quota_exceeded` (`details.resetAt`) or
`507 insufficient_storage`; the commit is not applied.

### 4.3 CommitResult (`200`)

| Field | Type | Notes |
|---|---|---|
| `seq` | integer | the new head |
| `committedAt` | integer | |
| `results` | [{`op`, `path`, `entry`: Entry\|null, `previous`: Entry\|null, `affected`: int, `kept`?: {`count`, `paths`}}] | in change order; `path` = the target path (`to` for move/copy); `entry` without `chunks`; `affected` counts subtree entries (for a delete: the entries removed). `kept` is present only when a recursive delete with `seenSeq` left entries in place (§4.1): `count` of the entries that stayed, not counting the directories above them, and `paths`, the first 20 of them in code point order; `entry` is then the directory, which stays (for any other delete it is `null`) |
| `conflictCopy` | {`requestedPath`, `path`}\|null | when `onConflict: conflict_copy` triggered |

## 5. Path rules

### 5.1 Syntax

A path is relative to the namespace root: UTF-8, Unicode **NFC**, segments separated by `/`; no leading or trailing
`/`; no empty segment; no `.` or `..` segment; no NUL, no C0 control characters (U+0000–U+001F), no U+007F, no `\`;
each segment ≤ `segmentMaxBytes` UTF-8 bytes; whole path ≤ `pathMaxBytes`. The root is `""`. Violations →
`400 invalid_path` (API) or "skipped" with a `device.status` warning `invalid_name` (devices never upload them).

### 5.2 NFC

The API accepts only NFC (`400 invalid_path` otherwise); WebDAV normalizes request paths to NFC before lookup. Devices
normalize names when scanning and remember the local spelling for writes; if two local names normalize to the same NFC
path, the second is renamed locally to a conflict-copy name (§8) and committed under that name.

### 5.3 Case collisions

In a namespace with `caseInsensitive: true` no two entries may have equal **fold(path)**, where fold = Unicode simple
lowercase mapping of each code point of the NFC path (Go `strings.ToLower`; TS `toLowerCase()` after mapping U+0130 to
U+0069). A commit that would create a second entry with an existing fold → `409 case_conflict`. A `move` that only changes
case of the same entry is allowed. A device on a case-sensitive filesystem (Linux machine) that gets `case_conflict`
renames its local path to a conflict-copy name and commits that, unless the entry stays on the device (§8.1
`kept_local`): it stays as it is, unsynced (D-125). Inside a `.git` it renames nothing, since git finds a file only under
its own name (§12.3, D-1621). Elsewhere, with signed changes, it renames only when it knows that other entry (§18.5). Devices apply the never-synced, protected and
settings-secret rules (§10.3, §10.4) folded when the space has `caseInsensitive: true` **or** the local filesystem folds
case (the APFS default), so a case-sensitive space on such a disk is checked folded too (sec-device F3). On a
filesystem that folds case a path matches a rule when fold(path) **or** the disk's own key matches it. The APFS key is
the NFD of the Unicode full case folding (CaseFolding.txt statuses C and F, not Turkic) of the path's NFD, as measured
on macOS 27 (D-112): `.mcp.jſon` (long s), `.vſcode/tasks.json`, `.huſky/pre-commit` and `credentialſ.json` are
protected or never synced there, because APFS opens them as `.mcp.json`, `.vscode/tasks.json`, `.husky/pre-commit` and
`credentials.json`; `İ`, `ı`, fullwidth letters and default-ignorable code points (ZWJ, ZWNJ, …) are not folded, as
on APFS (Go `contract.IsNeverSyncedFold`, `IsProtectedFold`, `APFSKey`). On any other disk that folds names (the
volume's type is not `apfs`: HFS+, exFAT, FAT, or a folding disk off macOS) the disk's key is the wide key (D-114, Go
`WideKey`): the APFS key after dropping the code points HFS+ ignores (U+200C–U+200F, U+202A–U+202E, U+206A–U+206F,
U+FEFF), mapping U+F001–U+F01F to U+0001–U+001F and U+F020–U+F029 to `"*:<>?\|`, space and `.` (exFAT and FAT store
these private-use code points as those characters), ending a segment at U+F000 or U+F02A (exFAT drops the rest of the
name) and mapping `ı` to `i`; so on exFAT U+F029 `mcp` U+F029 `json` is `.mcp.json`. On macOS, agent state and event
redaction match the never-synced list as spelled, on fold(path) and on the APFS key (`IsNeverSyncedHere`). The router
keeps fold(path); a laptop holds the changes that leaves unchecked (§10.4). A volume that folds names mounted at a
folder of the space counts as the local disk for the whole space: a device applies these rules, and the ignore files'
key (§10.1), as on the widest of the root's disk and those volumes (D-125). macOS asks each mount once, off the sync
loop: one that has not answered within 50 ms (a network volume whose server is gone) counts as folding until it
does, and one in a folder the rules of both directions ignore is not asked.

Two entries whose names such a disk takes for one, with the same content too (`README.md` and `readme.md` that a Linux
computer made), are one file there: one of them is on the disk, and the other is not materialized, with `unsafe_path
{rule: name_collision}` (§8.1). Both stay in the space. That the other is missing on this disk is no delete (D-704). A
file that the disk holds under a name that only this device knows, with the content of the space's version, takes the
name of the space: nothing is sent, and nobody is told. That is so in every space (D-1761): two who wrote the same have one
file, under the name that came first at the hub. Only a name that somebody here gave the file after it came goes up.

In a space that takes two spellings for one name a new spelling can come before the delete of the old one is here: a listing
in pages is not one moment, so another device can change the capitals between two pages, and a hub can hide a delete. On a
disk that folds names one file never stands in the records under both names (D-1766). As long as the device has the old
spelling, or that of a folder above it, recorded as what is on its disk, the new one is not materialized, with `unsafe_path
{rule: name_collision}`, and nothing else waits for it. The device asks the hub for both names, at most once each
`fullRescanIntervalS`, and an honest hub answers with the delete: then the new name comes in the same round. Recorded for both,
the file would be missing at one of them, and the next scan would send a delete that nobody made. And a file that gets the
space's spelling while a program holds it waits until the program lets it go.

When another device changes the case of a folder's name alone, the folder on a disk that folds names gets the new name
too, also when its old name could not be deleted here: what never syncs is still in it. While a program keeps it from
being renamed, the change waits (D-435). A folder whose name only this device knows gets the name that comes as well: it
was made here at the same time, or got other capitals here too. And a device that hears `case_conflict` for a folder
whose place the hub's one has on its disk gives it the hub's name, and looks at the disk again, when the hub's folder is
known to it (§18.5). So the name that the hub has first counts, and no folder gets a conflict-copy name for its capitals
on such a disk (D-1566).

What leaves out files of that folder goes on counting under the new name, from the same moment: the own copies of its rule files,
each with its question for the owner (§10.1), and the text of the rule files that went with the old name (§8.1). The device writes
them down for both names before it renames the folder. And where something comes into a folder in other capitals, it comes into the
one that is here. Without this, what git ignores in the folder would go up, a whole `node_modules/` too, as soon as the folder had its
new name and before its rule files were there, or for good where a server changed them (D-1770).

Such a disk opens the entry with the new name at the old one too. So a device asks what the disk calls an entry before it
deletes it, and before it takes away what is left of a repository (§12, 3.). Under another name it is another path's: it
stays, and that path is looked at again. Of a delete and a new entry that have one place on this disk the delete goes
first, inside of `.git` too, where new files go before deletes otherwise. Without this a folder that gets other capitals
would take the branches of the repositories in it away, here and then on every device (D-1565). The old name can have several
steps in one pull, such as a newer text that meets one from here, and then its delete. So an entry with the new name, or below
it, is decided when all of them are done, also when one of them waits: until then what lies there belongs to the old name, and
that delete would take the new file with it (D-1761). A file of a `.git` is not
deleted then, but gets the name of the one that comes, so that git has it at each moment, also when the hub goes away in
between (D-1568). When such a place cannot be read, the delete waits.

A database that got other capitals here, or is in a folder that did, is deleted under its old name like every other file, whatever this
disk opens at that name (D-1769). What lies beside it, its `-wal`, `-shm` and `-journal`, gets the capitals that the database has by now:
nobody who renames a database thinks of those, a program finds them on such a disk all the same, and the two go up as one (§8.3).
While a program has it open it waits as a whole under its old name, as every renamed file that a program holds. The hub has no
place for a second folder until then, so a folder that got other capitals has the hub's name again.

A name that was deleted here is not what lies there under other capitals, whether any other device knows that one yet or not.
So what the hub has under the deleted name again comes, and the folder or the file here gets the hub's spelling. Taken for the
deleted one it would never come, and the name from here could never go, since the hub gives one place to one name (D-1761).

What git's objects say about a repository (§12.2) holds for the folder that has the repository's name now. Under the old
name they are gone with the folder, like all else in it: git deleted none of them (D-1566).

On a disk that keeps capitals apart, such a folder is two: the new one comes, and the old one stays until its deletes have
landed, and after that for what git ignores in it, as with every other new name (§10.1). A Mac and a PC keep a few names apart
too that the fold of the space takes for one, such as `İş` and `iş`: these rules hold there as well. The space never holds both. So of
two such names that came from it, the one with the newer version is the one that it has, and that one never gets a
conflict-copy name, whichever comes first in the alphabet (D-1573). The older one is not looked at while a delete in it is still
to land. But no delete lands over a file that was changed here since, so such a file gets its conflict-copy name at the next look (D-1736).
What is left of it then is like any other entry of this device. With nothing new in it, it stays as it is, unsynced. A new or
changed file in it goes up in a conflict copy of the folder. Where the folder also has something that stays on the device, it stays
as a whole, and the device names it: `invalid_name` with the rule `name_collision`. A folder that cannot get another name
holds up what is in it, and no other change of its commit.

Two new entries of one batch that have one place on this disk, by their own names or by that of a folder above, are not
written at the same time. The second one is looked at when the first is on the disk, and is not materialized then (D-1569).

What a device notes of such an entry is the space's version alone, and that nothing of it is on this disk (D-1662). It never notes that
it showed it, and never takes the file of the other name for it. So a delete counts only for the name and the version that this
device really had on its disk, and a text that was deleted under one name says nothing about the other. When the name can be on the disk
later, since the other one went away, the entry comes like a new one. The warning of a name ends when that name is on the disk, left the
space, or is left out by a rule.

On Windows the space's folder always counts as one that folds names, with the wide key: Windows tells names apart by
case folder by folder, where an administrator asked for it, and neither the volume's flag nor a look at one folder says
whether those below it do. Agent state and event redaction match the never-synced list folded as on macOS, and under the
names Windows opens: without the dots and spaces at a name's end and without a stream (`key.pem.` and `key.pem::$DATA`
are `key.pem`). A space first linked on Windows has `caseInsensitive: true` (D-423).

### 5.4 Parents and safe materialization (SEC-9)

- Every ancestor of a committed path must be a `dir` entry (or absent with `autoParents`): an ancestor that is a file or
  symlink → `409 parent_not_dir {path, blockingPath}`, also with `autoParents`. Paths never resolve through symlinks
  on the server.
- Devices (A1, the runner) create or replace a file only by writing a temp file (`.lunafold-tmp-<random>`) in the same
  directory and renaming it over the target; they never open an existing path for writing, except for the session
  transcript append of §15.4, which opens the file itself without following it (`O_NOFOLLOW`, from the parent handle
  below) and only when it is a regular file with no other hard link (else it is replaced as above, with warning
  `unsafe_path`). Every parent component is
  opened without following symlinks (Linux `openat2` with `RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS`; macOS per-component
  `openat(…, O_NOFOLLOW|O_DIRECTORY)` from an open handle of the space root; Windows `NtCreateFile` with
  `OBJ_DONT_REPARSE` from the same, D-421); deletes and renames use `unlinkat` and `renameat` on those handles (on
  Windows by a handle opened the same way). A local parent that is a symlink (on Windows any reparse point), or a path
  that would leave the space root → the change is skipped and the device reports warning `unsafe_path {path}`.
- **Swapped, and looked at (D-701).** In the folder of a space on macOS and Linux, but not in a `.git`, where git's own
  locks stand around a write (§12.2), a new version and the entry that it replaces change places in one step
  (`renameatx_np` with `RENAME_SWAP`, `renameat2` with `RENAME_EXCHANGE`), and an entry that goes is renamed out of its
  place first. What came out is compared with what the device had looked at (kind, size, time, inode). It is removed
  only when it is that one, and a file only when it still is after `swapLookMs`, whether a new version replaced it or
  another device deleted it (D-1640): a program that had opened it writes in that time. The files of one page, or of one
  delete, wait together. Anything else was saved in that very moment, and it stays beside the file under the
  name `.lunafold-tmp-was-<mark of the new entry>-<mark of the entry looked at>-<name>~`, where a mark is 12 hex letters
  of a hash of kind, size, time and inode. The `~` keeps a tool that runs every `*.test.ts` from taking it for a file of
  the project. The next scan of the folder puts it back when nothing stands at its name, and else makes it a conflict
  copy (§8). A name that does not fit is cut, and always becomes a conflict copy. The name alone says all of that, so
  the same scan ends a swap that a kill cut in two. What was saved is removed only when the file at its name holds the
  same, never as an old temp file and never with a folder that another device deleted. On a disk that cannot swap names
  (exFAT, some network volumes) and on Windows the look comes right before the rename (D-423, D-424).
  A save right after the new version took its place is an edit of that version, like any later one: nobody can know whether
  the program had read it. The version that came stays among the older ones at the hub (§18.9).
- **The time of a file that arrives (D-707).** A file that takes the place of another entry on a disk gets the present
  time there, also when the entry before went aside as a conflict copy. Files of one page (§6) that take the place of
  others keep the order in which they were written: each older second gets one second less than the next one, or a
  smaller step when there are many, all of them within `arrivalOrderMaxS` before the present. So `make` still sees that
  an output which syncs too is older than its source. A file that is new there keeps the writer's `mtimeMs`. The index
  always has the writer's, and the new time alone is no change. Objects of git have the present time in any case (§12).
  The other files in a `.git` keep the writer's time, and big files have a rule of their own (data.md).
- What a device changed on its disk is on disk before the device saves that it changed it (D-323). The temp file is
  forced to disk before its rename. A rename, a removal and a new folder are on disk only once their folder is, so
  before a device saves its records (the file sync's database, the agent state sync's state file) it forces every
  folder it changed since the last save to disk (`fsync` of the directory, once per folder and save; on Windows
  `FlushFileBuffers`, D-421). A power cut then
  cannot leave a record that says "this remote change is applied here" beside a folder that does not show it: the next
  scan would take the old file for a local change, a missing file for a local delete, or a file whose removal was lost
  for a new one, and commit it with a fresh base on every device. A folder the disk cannot flush does not stop the save.
- **A stop (D-1176)** ends the write of each file that has begun, and begins no other, also of those whose contents came
  in the same answer of the router. They come after the next start.
- A scan removes a `.lunafold-tmp-*` file last modified before the device's current process started its syncer: an
  earlier process left it when it died between writing and renaming (power loss, crash). A newer one goes with the first scan that finds it
  `fullRescanIntervalS` after its last change (D-1742): a git command took it into a commit or a stash while a pull wrote it, and wrote it out again. One that a swap left is
  settled as above instead, and one with the pieces of a file stays for a while (§5.5). In an agent's folders, where no scan goes, a device removes them from a folder before its
  first write there. None of these names is ever synced (§10.2).
- Symlink entries are materialized as symlinks (also with an absolute target or one that climbs above the space root, as
  git does), but such targets are flagged on the web page and never followed by the syncer, the zip export or previews.
  A Windows PC whose user may not make links gets git's stand-in (§8.1, D-425).
- Zip downloads omit symlinks unless `symlinks=1`, which includes only relative targets that stay inside the zipped
  folder (files-api.md §9.2).

### 5.5 Getting a file of several pieces (D-1510 to D-1513, D-1616 to D-1618)

A file of one piece comes whole, with others in one answer (files-api.md §5). For a larger one the device looks for each piece in this order:

1. **In what a cut download left.** The file is written into a temp file with a fixed name beside its place:
   `.lunafold-tmp-part-<32 hex letters>`, the beginning of SHA-256 of `<deviceId>\n<the file's name>`. So two devices that have one
   folder, as on a shared disk, never write into the same one. When the download ends early, that file stays with all that
   came, also when the try ended before it looked at the first piece (a round
   that gives way to a command, a stop). The next download of the same name goes on in it, also after a
   restart or a power cut, and also for a newer version of the file: a piece that is the same there serves again.
2. **In the file that this disk has at the path now:** the same place, the same length. Only the places that step 1 did not
   fill are read, so at most as many bytes as would come over the line. That is always worth it. A database that is fetched beside its place (§8.3) looks in the database there.
3. **At the router.** What a request brought of a piece before the line was cut stays in the temp file, and the next one asks only for
   the rest (`Range`, D-1616). So a line that is cut again and again gets there, however little comes in between. How far a piece came
   is only in the device's memory: after a restart that one piece begins anew.

- **Only its hash makes a piece count.** The device reads the piece into memory, hashes it, and writes those very bytes; a piece
  that a cut download left is read back from the new file itself. When the hash is another one, or fewer bytes come, or the read
  fails, the piece is fetched. A piece that came in two requests has the hash of its bytes in the new file and of the rest. When it is
  another one, the whole piece is fetched. So a program that writes the file at that moment, a file that gets shorter and a disk that
  returns other bytes cost a download and nothing else. Nothing is remembered about a piece.
- **The file that a person sees is not touched** until the new one is whole. It then takes the name by all rules of §5.4, with the
  last look at what stands there. The device opens the old file for one piece at a time, since a program on a Windows PC cannot
  save over a file that is open.
- **An error of the disk ends it** (D-1618): after a write, a flush or a close that failed, the temp file is removed and nothing of it is
  used again. The system can go on showing bytes that the disk never took, and the next flush says nothing of them. A full
  disk (`disk_full`, §8.1) is such an error too: its room is given back at once, and the next try begins anew.
- **What a cut download left goes away** when the file is whole (it takes the name), when a delete of the file is applied, with a folder
  that another device deleted, and by a scan once no download worked on it for `downloadPartKeepS`. It never syncs (§10.2). One that is a link, has a second name or has another executable bit
  is not used but removed. On Windows, one that another program has open stays (a virus scanner reads a new file as soon as it is
  closed): the device waits for it as in §5.4, and its next try goes on in it.
- **A small file in whose middle an answer was cut** (`batch-get`) is fetched by itself the next time, in the same way. What was cut in
  the middle comes before everything else: on a bad line only that gets further.
- **Its bytes are progress**, those that this disk had too: whoever waits for a big file gives up when none comes (`handoffSyncStallMs`).

## 6. Change feed

- After every commit the router sends `sync.head {namespace, seq}` to all device sockets and `files.changed` to viewers
  subscribed to `files:<namespace>`.
- A device that was away (asleep, offline, stopped, crashed) got no `sync.head` for the commits made meanwhile:
  `welcome.heads` carries them, and the device handles each entry like a `sync.head` (stream.md §5), also when its
  syncer starts after the welcome.
- `GET /v1/ns/{ns}/changes?since=<seq>&limit=<n>[&compact=1]` → `{ "head": int, "changes": [ChangeRecord], "nextSince":
  int, "hasMore": bool }`. `ChangeRecord` = `{ "seq", "committedAt", "deviceId", "deviceName", "message": string|null,
  "items": [ { "path", "op": "put"|"mkdir"|"delete", "entry": Entry|null, "movedFrom": string|null, "wasData"? } ] }`
  (`wasData`: a big file had the path before, data-moves.md §4.5). Moves appear
  as `delete(from)` + `put/mkdir(to, movedFrom)` items under one seq; recursive operations list every affected path.
  `entry` includes `chunks`.
- `compact=1` collapses to the latest item per path (devices catching up after a long gap).
- `within` (files-api.md §7.1) is the list of a server that has only the projects used on it: the feed then holds what
  belongs to them, and `nextSince` counts the rest too, also when no record is left (server-projects.md §2). A device goes
  on from `nextSince`.
- `kept` in an answer to a server names the closed folders that it leaves out (files-api.md §8.2, keep-here.md §6).
- `since` older than the oldest retained log record → `410 feed_expired` (`details.oldestSeq`): the device re-lists the
  index (`GET /v1/ns/{ns}/index`, files-api.md §7.1) from `asOfSeq` and resumes the feed from there.
  A listing that ended early, such as on a line that broke, is done again until one came to its end, also after a restart
  (D-1740). What waited here from the feed went into the first one, and the feed brings it no more.
- A first copy of a space that was cut lists the index again too. What the cut copy wrote and the new listing lacks was
  deleted in between: it goes from the disk, as after `410`. What still waited to be written and is not in the listing
  waits no more.
- **Noted before it lands (D-702).** A device writes the files and folders of a change in pages of at most `pageMax`.
  Before the first byte of a page it saves which versions the page brings, and with the next save, that of the next page
  at the latest, that they are here. When it was killed in between, the next start looks at each noted path: a file
  there with the content of its version is recorded as that version, so a later edit or delete by another device reaches
  it like any other file. Anything else is as if the note were not there. Where this disk holds another name of the
  space at that path, nothing is recorded (§5.3). The list of paths to fetch is saved before the first of them is
  written, and a path leaves it in the save that has its record: from then on it counts what the person does with the
  file.
- **After a lost answer the feed comes first (D-703).** When a device does not know what became of its commit (the
  connection went, or the time ran out), it reads the feed before it sends the next commit. So it knows its own commit
  again, and a file that was deleted right after it is sent as a delete. What that commit deleted and the owner put back
  since, from the Trash for one, stays on the disk and is uploaded as new (§4.1). It never takes a commit for its own
  only because the feed names it as the writer: paths and contents have to match, for a computer that came back from a
  backup would else take its later files for deleted ones.
- The agent state sync lists the index at every start. An `asOfSeq` below the seq it had applied is another deployment's:
  the device drops its state (D-394), and so does a computer that joined again (§13.7, D-723). A laptop then reads the
  feed from the seq it had applied, for the deletes in it (§13.7); what the index already has stays as the index says.

## 7. History, retention, restore, GC, checkpoints

### 7.1 History

`GET /v1/ns/{ns}/history?path=&beforeSeq=&limit=` (≤ `historyPageMax`) → `{ "versions": [ { "seq", "op": "put"|"mkdir"|
"delete"|"move_in"|"move_out"|"copy_in"|"restore", "entry": Entry|null, "deviceId", "deviceName", "committedAt",
"message" } ], "nextBeforeSeq": int|null }`, newest first.

The list holds one version for each retained log record that changed the path. After them, as the last row of the
last page, comes the version the path had before the oldest of those records, when it had one and it is still one of
the newest `historyMaxVersionsPerPath` versions (§7.2, D-333): its
`seq`, `deviceId`, `deviceName` and `committedAt` are those of the commit that wrote it, taken from its entry; its `op`
is `put` (`mkdir` for a directory) whatever kind of change wrote it, and its `message` is null, because the record of
that commit is pruned. Every listed version with an `entry` can be read with `atSeq` (files-api.md §7.3, §9) and
restored (§7.3) with its `seq`; the `entry` in the list has no `chunks`.

### 7.2 Retention

Log records older than `historyRetentionDays` are pruned (alarm), except that the current version of each path is always
kept (it is in the index). Pruning never removes chunks of retained versions (§7.4). Versions of one path beyond the
newest `historyMaxVersionsPerPath` are not listed or restorable; the router applies that cap when it serves history and
does not prune those records before `historyRetentionDays`. A purge (files-api.md §8.9) also takes the versions that a
move brought from the purged path to another one. That other path then has fewer versions, so one that was beyond the
cap can be listed again, though GC may have deleted its chunks: its restore answers `500 blob_missing` (§2.2, §7.3).

A deployment that binds `BLOBS` (§2.4), also one whose files went to a bucket, keeps `doSessionVersionsMax` versions of
a file below `sessions/` of an agent-state namespace (§13): that number then stands wherever this file says
`historyMaxVersionsPerPath` (D-503). A conversation that grows is stored again each second with its last chunk of up to
4 MiB, so 500 versions of one could fill more than half of the room. As a rule the newest one has the lines of those
before it (§15.4), and only devices reach that namespace, so no page lists the others.

A log record holds, for each path it changed, the entry it wrote and the entry it replaced or deleted. So a version
stays stored, listed (§7.1) and restorable until `historyRetentionDays` after the commit that **replaced or deleted**
it, however long before that it was written (D-333): a file that nobody touched for a year and that was overwritten or
deleted today can be restored for `historyRetentionDays` from today. A read with `atSeq` or a restore that names a `seq`
older than the oldest retained record is answered from that replaced entry when it was written at or before `seq` (the
record shows that nothing changed the path in between), and with `404 not_found` when the retained records cannot
tell.

A lower `historyRetentionDays` lets the next hourly prune delete every record older than the new value. The router
saves such a change only after a confirmation (config.md §6, D-334).

**History gives way** (D-808). When the stored bytes reach `historyGivePercent` of `storageBudgetBytes`, on any storage,
the hourly maintenance lets earlier versions go, the oldest first, and asks nobody. The router keeps one time for the
deployment, `historyFrom`. A version that was **replaced** before that time is not listed, not restorable, not readable
with `atSeq` (`404 not_found`), and keeps no blob alive, like one beyond the newest `historyMaxVersionsPerPath`. The time
goes forward by a day at once, until what is still named would be under `historyGiveUntilPercent` of the budget, and never
into the last `historyGiveMinDays`. It never goes back. A day whose versions would free nothing keeps them, and when no
day frees anything the router looks again a day later. When the time moved, a GC run starts at once, inside the free day
(§7.4). These stay, whatever their age:

- the current version of every file, and of every conversation: its earlier versions go like those of a file;
- the version that a **delete** removed, until `historyRetentionDays` after the delete;
- what a held commit (§9), a lock-null resource (webdav.md), a session's events or its prompts name;
- the log records themselves, which the change feed (§6) and the restore of a deleted folder read.

`GET /v1/status` tells the time (`storage.historyFrom`). When nothing can give way any more, first copies wait (§2.5).

### 7.3 Restore

`POST /v1/ns/{ns}/restore` `{ idempotencyKey, path, seq, to?: string, recursive?: bool, base?: Base }` creates a **new
commit** that puts the entry (or, with `recursive`, every entry of the subtree) as it was right after commit `seq`, at
`to` (default `path`). `base` applies to the destination (default `{any: true}`). A restore only puts entries: a path
made after `seq` stays, and with `recursive` an entry below `path` that already is as it was is left alone. The
`results` of the answer hold one item for each entry of the restored state that the commit put (a missing parent
directory it had to make again is not listed), so a client can say what came back.

A restore names chunks that no writer checked, so the router looks at the bucket for those that the list of deleted
blobs holds (§2.2): one that is stored after all leaves the list. When a chunk of `path` itself is gone, the answer is
`500 blob_missing` and nothing is put. With `recursive`, a file below `path` whose chunk is gone stays as it is, like a
version that history hides, and the other entries come back.

**Deleted paths** (D-332). `GET /v1/ns/{ns}/deleted` (files-api.md §8.5) lists paths whose latest log record is a delete
within retention (for "recently deleted" and recovery after a mass delete), each with `deletedSeq`, the commit of that
delete, and `lastEntry`, the entry it removed. A path that does not exist now is restored as that delete found it:
`seq` names the removed entry, and may be any commit at which it stood at `path`, from `lastEntry.version` (the commit
that wrote it) to `deletedSeq − 1`. With `recursive`, a directory comes back as its subtree was right before that
delete, whichever of those commits `seq` is, and not as the subtree was right after `seq`: a directory's own entry is
written once, when the directory is made, so its `version` says nothing about what was added or changed in it later.
An entry that an earlier commit deleted from the directory is not part of it: it has its own row in the deleted list
and is restored by itself. A directory that exists is restored as its subtree was right after `seq`; to get a deleted
directory as it was at an earlier commit, restore it and then restore it again with that `seq`. A `seq` from before
the path was deleted and made again names the entry of that time: it comes back as its own delete found it while the
record of that delete is retained, and the answer is `404 not_found` once it is pruned. What a later delete removed
never comes back in its place. A deleted path can be restored until the record of its delete is pruned,
`historyRetentionDays` after the delete (§7.2).

A computer brings a version back without this route: it writes the old content into its own folder, and that goes up as
its change (files-api.md §8.11).

### 7.4 Blob GC

- Runs on DO alarms once per `gcIntervalHours`, and early as below, in steps (D-354): a step lists up to `gcStepBlobs`
  blobs (R2 `list` with cursor, 1,000 keys a page) and decides about them with one reading of the whole index, the
  whole log and every stored session event.
- **Early runs** (D-354). When the stored bytes (files-api.md §3.3) reach `gcEarlyPercent` of `storageBudgetBytes`, a run
  does not wait for that time and starts at the next alarm: at least `gcEarlyIntervalHours` after the last run, and only
  when the stored bytes grew by `gcEarlyStepPercent` of the budget since. A deployment can stay at or over its budget
  for good (files-api.md §3.3). It then runs GC each time it stored that share of its budget anew, and at least once per
  `gcIntervalHours`. While history can give way (§7.2) the same holds from `historyGivePercent` on, so that no version
  goes for what a run takes anyway; and when `historyFrom` moved, a run starts without any of these conditions.
- **On the router's own storage** (§2.4) each blob that goes is a row of the free day. So a step waits for the next one
  once `doDropRowsPercent` of this day is used.
- The end of a run sets the stored bytes right (files-api.md §3.3).
- A blob is **live** if any of these references it: a current entry; an entry in a retained log record that is one of
  the newest `historyMaxVersionsPerPath` versions of its path (§7.2); a pending guard confirmation; an event
  `truncated.ref` or image `lunafold-blob:` ref in a retained session event, a queued prompt or the prompt of a turn that
  runs. Live blobs are never deleted.
- A blob that is not live is deleted by the next run (D-351), but for two graces of `gcGraceDays`: after its last touch
  (§2.2), and after its upload (R2 `uploaded`) as long as no commit named it since. A blob that a commit named after its
  upload, and that history then released, has no grace from its upload. GC sees that in the log records it reads anyway:
  one of them names the blob in a version beyond the newest `historyMaxVersionsPerPath`, and that version is younger
  than the upload. When `historyRetentionDays` (1 to 6) released it, no record is left and GC cannot tell: the blob
  keeps the grace from its upload.
- Blobs queued by a purge (files-api.md §8.9) get no grace, touched or not. A run finds them as it lists the bucket,
  with no look of its own for each (D-354). When a run ends, the queue lets go of what was purged before it began; a
  purge that comes while a run lists the bucket can wait for the next one.
- **The list of deleted blobs** (D-352; what it is for: §2.2). A step writes what it deletes to the DO table `blob_gone`
  before the deletion leaves the router, and marks the row once the bucket has answered. A row holds the time of its
  last deletion and the first 52 bits of each hash in 8 bytes. The steps of a run share a row, and so do the tries
  after a failed one, each blob once; a full row (512 KiB) and a step within a minute after a failed one start the
  next. Two blobs that share those 52 bits count as one: when one of them is stored
  again, both leave the list. A row goes with the hourly prune once it is older than `historyRetentionDays`, the setting
  or its default, whichever is longer. A blob that the bucket keeps (an S3 API names it in an answer with status 200)
  fails the step, but only once the other blobs of the step are deleted and counted (files-api.md §3.3).
- A router that was updated from a version before D-351 keeps the grace of every upload for `blobRecheckAfterMs` after
  the update: a writer that met a young blob before it left no touch.
- Beside a bucket (§2.4) a run goes through both storages, the router's own first. It takes the times of the storage it
  lists and deletes there: a blob can be old in the one and new in the other. The bucket keeps what the own storage
  still has. A purged blob leaves both. A run that is not over `gcIntervalHours` after its start begins again, so the
  own storage is also cleaned while the bucket refuses, unless a held commit (§2.1) waits whose body only the bucket
  has. A deletion in one of the two is listed like any other: a writer that met the blob is told to send it again when
  the bucket does not have it. The own storage carries no signature (§2.1): no other deployment can use it.
- A maintenance run that fails (the bucket answers with an error, an S3 API gives no answer for `s3TimeoutMs`, a limit
  of the platform is hit) is tried again after a wait and not at the next alarm: 1 minute, doubled for each failure in a
  row, at most 1 hour (D-335). Until then no part
  of the maintenance runs (the hourly prune, GC, checkpoints). The parts that were done before the failure keep their
  next time, and a GC run goes on from its cursor. The wait holds also when it cannot be stored because the database
  is what fails (the Free plan's daily rows are used up, the database is full): the router keeps it in memory, and
  when its instance is replaced meanwhile, the wait starts again at 1 minute, so a failing run comes once a minute at
  most. From the third failure in a row on (about 3 minutes in), the status carries the warning `cleanup_failing`
  with the part that failed, the error, the time of the first failure and the time of the next try (files-api.md
  §3.2, D-336). It goes with the first run that works. While it stands, the part that fails and the parts after it do
  not run (the order is prune, GC, checkpoints): with a failing GC, unused blobs stay in the bucket (a purge's too)
  and no checkpoint is written.
- GC and checkpoints wait for the bucket, and the platform runs one alarm at a time. So while they wait, the same
  alarm looks every `maintenanceLookIntervalMs` for what else is due (a lease that ends, a ring) and does it. The next
  alarm is a minute away at most meanwhile, so an instance that ends in the middle goes on with the cleanup then.
- No R2 bucket lock by age on prefix `blobs/`: it would refuse the deletion of a young blob that history released, and
  with it the whole run (D-351).
- Over an S3 API, and to an object of the own storage (§2.4), a deletion is sent once: the client may not repeat one
  that failed by itself, because it can still land after a later try worked, and take what a writer stored anew in
  between.

### 7.5 Checkpoints

Every `indexCheckpointIntervalHours`, and at the end of every GC run (D-354) but not while one is on, B1 writes the full
index of each namespace that changed since its last checkpoint to `checkpoints/<namespace>/<seq>/` (`index-<n>.jsonl`
parts of ≤ 4 MiB, one Entry with chunks per line; then `manifest.json` `{namespace, seq, parts: [name], createdAt}`),
keeping the newest 3. Restoring from a checkpoint is an admin operation (COULD: `POST /v1/admin/restore-checkpoint`).
A checkpoint keeps no blob: a chunk of a version in it that history released since may be gone (§7.4). The newest one names
no blob that a finished GC run deleted. B1 turns the index into entries one directory at a time, and an instance that
ends in the middle of a checkpoint (out of memory) tries again an hour later, not at the next alarm.

## 8. Conflict copies

- **Name**: `<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>` in the same directory, where `ext` is the
  last extension of the base name including its dot (none when the only dot is at position 0: `.env` has no extension),
  `stem` the rest, the timestamp is the **UTC** time the conflict was detected, and `deviceName` is the writer's name (for
  the web page: the browser's device type, e.g. `iPhone`) reduced to `[A-Za-z0-9 _-]` (other characters removed) and cut to `deviceNameMaxChars`. If the name exists, append
  ` 2`, ` 3`, … before the closing parenthesis. If the result exceeds `segmentMaxBytes`, cut the stem.
  Example: `report (conflict from MacBook 2026-12-16 143005).xlsx`.
- **Who makes them**: the writer whose change lost a CAS race (A1 on `409 conflict` when its local content differs from
  the current remote content: commit the local content to the conflict name with `base {absent: true}` and `conflictOf`,
  then apply the remote version locally); the router for `onConflict: conflict_copy` (WebDAV implied base, webdav.md §6);
  the web page only on explicit user choice. Both versions stay committed and in history.
- **Every machine that has a copy says so** (D-1601): `notes.txt has two versions. The second one is beside it: notes (conflict from Desk 2026-12-31 074450).txt. Compare them,
  keep one, and delete or rename the other.` `lunafold status` has the first three by name and then a number, and Lunafold's icon too. A copy counts while it and the file that
  it is of lie in the folder, by the names alone. One inside a `.git`, and the `-wal` that goes with a copied database, do not. The folder is in sync all the same.
- **Exceptions**: `.git/**` (§12), agent `session` class (fencing → conflict branches, §13.4), agent `config` class
  (the change that was not taken stays on its laptop, §13.7), WebDAV `If-Match` mismatches (`412`, no copy).
- The router broadcasts `files.conflict {namespace, path, originalPath, deviceName, at}` to viewers subscribed to
  `status` (stream.md §6) whenever a commit creates an entry with `conflictOf`.

### 8.1 Applying remote changes on a device (CR-12)

Before replacing or deleting a local path, the device compares the file with its last-synced record (size, `mtimeMs`,
inode; on Windows also what it holds, since a write through a memory mapping moves no time there, D-421). On a mismatch
it first commits the local content as a conflict copy, then applies the remote change. It writes a temp file and renames
it (§5.4), re-checking the record immediately before the rename. A remote delete of a locally changed file keeps the
file and commits it again with base `{absent: true}` (the delete stays in history).
A device makes no conflict copy of a local entry that its disk holds under a name the space tells apart from the path
(a fold alias: `notes.txt` for `noteſ.txt` on APFS, `.docker` for `.DOCKER` in a case-sensitive space; rule
`name_collision`), nor of one that stays on the device: never synced, ignored (§10.1), a Claude settings file that §10.3
keeps local, or a folder holding such an entry other than a built-in default or what never syncs inside a `.git` that
keeps its name (§12.1) (rule `kept_local`; a file that only git ignores gives way to a result, §10.5). The copy would
delete the other path everywhere or take the entry out of the rule that keeps it local (D-113). Nor does it write a
remote file or folder into a folder its disk holds under such a name (`ioſ/.gitignore`, or `IOS/.gitignore` in a
case-sensitive space, where the disk has `ios/`; rule `name_collision`): it would become an entry of that other folder,
a rule file there the laptop's own (§10.1, D-125). Nor does it take such a folder for a remote folder (`ioſ/` where
the disk has `ios/`; rule `name_collision`): the remote delete would remove `ios/` (D-125). The remote change
is then not materialized: the device reports `unsafe_path {path, rule}`, AppliedSeq moves past it, and full rescans try
it again. A name the local disk refuses for good (EILSEQ, ENAMETOOLONG) is handled the same way, rule `disk_refused`.

A remote delete of a folder takes the folder from the disk when nothing is left in it, system files such as `.DS_Store`
aside. One that still holds something this device does not sync (a `node_modules/`, §10.2; the `hooks/` of a `.git`,
§12) stays, on this disk only: the device does not commit it again. Committed again it would be an empty folder on
every device, at the place that a project left (D-382). It is an entry again as the parent of the first thing in it that
syncs (`autoParents`, §4.1), and when the owner removes it no delete is sent.

**What git ignored in a folder stays on its machine when another machine renames or deletes that folder,** and nothing
of it ever goes up by itself, on every device (D-1665). Its rule files go with the folder, so the device remembers them:

- While nothing of the space is in the folder, the text of its rule files goes on counting for uploads. A new file that
  they name stays too, and a named result goes up as ever (§10.5). A rule file that somebody deletes alone, with other
  files of the space still in its folder, is no such case: the owner lets those files in.
- A rule file often goes together with other files while something stays in its folder: a file that only this device had, or git went to a
  branch without the rule file. Nobody let anything in then. What the rule file left out here is noted at once, path by path as below, and its
  text ends (D-1734). That is so when the same changes delete another file below its folder that is no rule file, or bring another `.git/HEAD`
  of its repository, and also for a rule file that comes with no text in it.
- A file that synced before a line named it can still be in the hub then. It is nothing of the space for this, and the text that this disk has of it
  stays like any other ignored one: the hub's comes neither over it nor beside it (D-1705). Where this disk has nothing at that path, the hub's comes.
- Once something of the space is in the folder again, that text ends, so every edit in a new project at the old name
  goes up, also in a file that the old rules named. This is so when an entry of another device comes into it, before
  anything of it is written, and when a file goes up from it here. What the old rules leave out on this disk at that
  moment is noted first, the topmost paths. A noted path stays, and all that is in it.
- A note ends when nothing is at its path for `gitLockMaxWaitMs`, when the rule files that are there now leave the path
  out as well, or when an entry of another device comes to exactly that path: an ordinary conflict then (§8). Where that
  entry is a folder, what this disk has in it is noted instead. A rule file whose delete waits here, because a program
  holds the file, ends no note (D-1734). A folder that nobody can read says nothing of what is in it. On a disk that
  folds names a look knows the path in whatever capitals the folders have by now (§5.3, D-1770).

A device sends the rule files of a folder that goes after all its other files, so a delete that is cut in the middle
never takes the rules first. What stays is named as `left` (config.md, `stays`). The way out is to move it into a
project. A server with a list of projects goes by server-projects.md §3 instead.

A folder can be another one than the device recorded at its path, with the same bytes in it (§4.1, "Another folder in
its place"). So the device tells them apart by their inodes (D-382). A remote delete that meant the folder before leaves
the one that is there now, a `.git` in it too, and the device commits that one again. And when the folder is gone from
this disk while another device wrote its entry again, it is a new one: the device takes it whole from the router, and
sends no delete of its own for what is in it.

A remote change whose write fails never makes a device ask the router for the same bytes without end (D-320):

- **No permission.** A file or folder the device may not write (EACCES, EPERM, a read-only volume) is handled like a
  refused name, at the first failure, rule `no_permission`.
- **The router or the link.** A failed read that speaks for the router or the link as a whole (`unavailable`,
  `rate_limited`, `platform_quota_exceeded`, a request that ran out of time) ends the round. The file waits, and the
  next round comes after the round's backoff (`reconnectBaseMs` to `reconnectMaxMs`) or the router's `retryAfterMs`.
- **Any other failure** (a chunk the router does not have: `404` on the blob, or a hash left out of a batch read, also
  for a `.git` ref, `packed-refs`, index or `.git` file whose content is read before it is written; a local read or
  write error, also when the file went away with its folder right after it was put in place) is tried again after
  `gitLockRetryMs`, doubled with every failure. After the fifth failure in a row it is handled like a refused name: rule
  `blob_missing` for an absent chunk, `git_locked` when git has a lock on the file (also for a delete, §12.2),
  `write_failed` otherwise. A path that is already reported gets one try per full rescan.
- **A full disk** (ENOSPC, EDQUOT). The version waits. While it waits, AppliedSeq stays below it when the feed brought
  it, also when a fetch from the index met the full disk first and the feed brings the same version later (the pull is
  then done, not failed), `Apply` and `WaitApplied` fail at once with `insufficient_storage`, the space's status carries that error, and
  the device reports one `unsafe_path {rule: "disk_full", path, count}` per space: the first waiting path and how many
  wait. The device does not ask the router for a waiting version again until one of these: the disk has room for the
  file (the device reads its free space), one `fullRescanIntervalS` has passed, the owner runs `lunafold sync rescan`,
  or the path gets a newer version. When the free space already showed room for the file as the write failed (a user
  quota), the wait doubles from `gitLockRetryMs` up to `fullRescanIntervalS` instead. The rest of the round goes on:
  other changes are applied and the device's own changes are uploaded. The first copy of a space does not finish while
  one of its files waits for room, and it does not list the index again before one of them is due. Once nothing waits
  for room any more, nothing of this is said, also when the disk is still full and no other file comes: the waiting one
  was deleted elsewhere, or the same file is here already (D-1760).
- **A remote file delete** the device may not carry out (no permission) waits and is tried again every
  `gitLockRetryMs`. It asks the router nothing, and while it waits it holds AppliedSeq and counts as a pending download.
- **Kept across a restart.** The changes reported under `unsafe_path` are kept with the device's sync state. A
  restarted device still reports them, and its first full scan tries them again. The paths whose remote version the
  device still has to put in place (after a conflict copy, a delete the router did not take, a lost lease) are kept
  too. So is every change that waits here and that the feed does not bring again: one that did not come by the feed, or
  that no longer holds AppliedSeq. Until it is here, its project does not count as complete on this device, though
  AppliedSeq has passed it.
- **Nothing forgotten.** A retry of waiting changes that ends early (the router away, a caller that gave up) keeps
  every change it did not get to; AppliedSeq never passes one of them.
- **On the disk, or waiting by its name (D-1368).** Whatever the router has and belongs on this disk is there, or it
  waits: as a change that is tried again, as a path that is fetched again, for a review, or under `unsafe_path`. A
  waiting path that is to be fetched again stays so when the feed brings the same version once more, also when that
  pull ends early. Each full look, also the one of a `Flush`, compares the records with the disk. What is recorded and
  was never seen here is fetched, a folder and a file inside a `.git` too. In a `.git` some of it is rightly missing,
  and nothing is asked for it: a ref that git has in its `packed-refs`, what git keeps about a worktree that is not on
  this device (§12), a `.git` file that leads out of the synced spaces, and what lay in a folder that was deleted
  here, which goes up first.

**One list of what is not here** (D-1505). The device knows by name every file of a project that it does not have, or has in an older
version, although nothing of it is on its way: `NotHereIn` (architecture.md §5.3). It is made of the warnings above and of the changes
that wait for the owner's OK (§10.4). Each has its path, its rule, and for a link that stands above it the path of that link. What the
device tries again by itself and what ends a start (jobs.md §13.4) is not in it. Nothing in it was ever deleted: it stays in the space
and on every device that can hold it, and this device sends no delete for it.

| Rule | What it is | The way out |
|---|---|---|
| `windows_char`, `windows_reserved`, `windows_trailing`, `windows_short_name` | Windows cannot hold the name, or opens another file by it (§5.3) | rename it on a machine that has it |
| `name_collision` | the disk takes the name for that of another file: upper and lower case, or two ways to write the same letter. The one that came first is on the disk, so two such devices can hold different ones, and each names the one that it lacks | rename one of the two |
| `disk_refused` | the disk refuses the name: too long, or bytes that it does not take | rename it |
| `symlink_unsupported` | Windows does not let this user make links | Developer Mode, or the file itself in place of the link |
| none | a link stands in its place or above it (§5.4) | a folder in place of the link |
| `not_syncable` | something that does not sync stands in its place | move that away |
| `review` | the change waits for the owner's OK (§10.4) | `lunafold review` |
| `computers_only` | on a server: a private name that the owner let sync (§10.3) goes to his computers alone | what a command needs of it goes into `.env` |
| `gitdir_outside_space` | the `.git` file of a worktree whose repository is outside of the linked folder (§12) | that repository into the folder |
| `link`, `file_in_the_way` | of a result (§10.5): a link, or a file, has the name of a folder above it | rename that link or file |
| `only_git` | git tracks it under a never-synced name, and the device cannot or may not make it from the repository (§12, 4.). The device can have an older one | `git restore` there |
| `big_files_closed` | the records of the big files do not open | `lunafold doctor` |

What a scan finds and cannot sync is no delete, on any system (D-422). An entry that is no file, folder or symlink, and
one that the system would fetch from elsewhere when it is read, count like an ignored path (§10.1): the record keeps the
remote version and forgets the local file, nothing is deleted, no remote change is written over the entry, and the
device reports `unsafe_path {path, rule: not_syncable}`. An entry the space has nothing for is reported only when it
stands for files elsewhere (Windows: a junction, a mounted volume, a sync program's placeholder, a symlink to a drive or
a server). Rescans ask the router for nothing while the entry stands; once it is gone, or a file, folder or symlink
again, the next full rescan fetches what the space has there and below. A symlink whose target cannot be read is no
delete either; it stays as it is, without a warning. An entry that is listed and that the device then cannot look at
counts like an ignored path when it has no record. When it has one, macOS and Linux end the scan (D-712), and on Windows
it waits, as below. An entry with a record that is listed, and that is not there when the device looks at it, waits the
same way on every system, without a warning: a program can be putting a new file in its place. It is a delete once it is
not listed any more (D-1200).

**What this user may not read** on macOS and Linux (D-689), a file or a folder, does not sync, and the rest goes on: the
record stays, so nothing in it is a delete, also when it moved or the folder above it did. The device reports
`invalid_name {path, rule: unreadable}`, once for all that is in a folder, looks again with each full look and when the
watcher names the place, and then sends what changed in the meantime. It waits for nothing and does not count (config.md
§3). An error of the disk is another thing: it ends the scan, and the folder's state is `error`. A remote change below
such a folder waits beside the others (D-706): the device keeps its path across restarts, AppliedSeq moves past it, no
warning names it besides the one of the folder, and the look that can read the folder again fetches it. The folder's
name, met in the one above it, says nothing of that. A path leaves the list in the save that has its record. Such a
version is unseen: a delete of a folder above it leaves it (§4.1). A closed folder that got another name here waits
with all that is in it, also when another device writes below the old name: that comes to the old place, beside it.

**What waits because nobody can read it has a name (D-1562).** An ignore file that this user may not read holds back
what changes in its folder, since its rules are not known: `invalid_name {path, rule: unreadable}` names the ignore
file. A file that has to go up and that a program on a PC holds alone is named after five looks, with the rule `in_use`;
before that, and while it waits for a command of this device (data.md), it only counts as waiting. Of two names that a
Mac or a PC holds as one, in a folder where the device may not rename, the one that stays behind is named with
`name_collision` and `existing`. Each warning goes with the look that finds the cause gone, and the file goes up then.

**A file whose change time moved (D-705).** A tool can set the time of a file back after it wrote it, and a file of the
same length then looks like the recorded one. When size, time and inode are as recorded and the time of the last change
(`ctime`) is not, macOS and Linux read the file once more before a remote change replaces or deletes it. With other
content it is an edit of this device. One that cannot be read then counts as an edit. The last look before a new version
takes the place asks for `ctime` too. On a disk that keeps no such time nothing is read.

**A watcher that cannot watch everything (D-700).** Linux gives a user a limited number of watches and of watchers
(`fs.inotify.max_user_watches`, `max_user_instances`). When they are used up, the device watches the folders that it has
a watch for and looks at the whole space every `watchLimitedRescanS`, besides the full rescan of each
`fullRescanIntervalS`. That look asks the router for nothing again that waits for a full rescan, and leaves the big
files to their own look of each hour (data-moves.md §9). Nobody is asked or warned.
A watch that goes with a word about a folder that moved or went is set again when a folder is at that place all the
same: Linux tells a folder last of all that it moved, and the watch that it got at its new place hears of it too (D-1671).

On Windows, besides:

- **A name Windows refuses** is not written, nor downloaded again before its remote version changes: rules
  `windows_char`, `windows_reserved` and `windows_trailing` (D-423). AppliedSeq moves past it, and that it is missing on
  the disk is no delete. A folder of such a name is reported once, for all it holds. What another program made on the PC
  under such a name is reported the same way and not uploaded.
- **A name that opens another entry** is not written either, also when the two have the same content: the 8.3 short name
  of an entry (rule `windows_short_name`), or a name that the disk folds onto another one (`name_collision`). Full
  rescans try it again. A new file never takes the place of one that came there since the device looked (D-423).
- **A file that another program holds** is tried again as after any other failure above, then reported with rule
  `in_use`, never `no_permission`. A remote delete of it waits as one without permission does (for a database see §8.3),
  and so does that of a folder while a program has it as its current one or a delete inside it waits. Not while something new in that folder
  waits to go up: the hub takes it only with its folder, which goes up again with it (D-1733). What another device puts in the place of
  an entry that waits for its delete, or beside it under the same name in other letters, waits for that delete (D-424).
- **A file that cannot be read** is not an empty one, and not gone (D-424). A changed one is looked at again after
  `gitLockRetryMs`, doubled up to `fullRescanIntervalS`, and `pendingPaths` names it (handoff.md §2.1). When another
  device's version arrives for it, both versions are kept once it is free. The delete of the old name of such a file
  waits until its new one can be read, and with it that of the folders above; and while an object of a repository cannot
  be read, that repository's branches, index and deletes wait. A folder that cannot be listed, or that is listed and
  cannot be looked at, waits with all that is in it, and is reported with rule `not_syncable` after five looks.
- **What the rules leave out** (§10) is not opened by the scan nor after a save, not even to ask what it is: Windows
  refuses a save that replaces a file while anybody has it open, and a training dies of that. The list of its folder
  says whether it is a file or a folder, and what changes in a folder that is left out starts no scan. Only a link, a
  file that is kept elsewhere and a temporary file of Lunafold are asked themselves (D-1144).
- **While a command of another device runs in a project** (jobs.md §13), a file over `singleChunkMaxBytes` in it,
  outside of `.git`, counts as one that a program holds, without anybody reading a byte of it: a training that saves
  over it would fail when Lunafold reads it at that moment. It waits as above, without a warning, and goes once no such
  command runs there. Smaller files go at once. And a piece of any file is read into memory, and the file closed,
  before the piece goes up (D-1144).
- **What stays on a server** because the owner has a project with that name, or because the list has no room
  (server-projects.md §4), is looked at as a file that cannot be read is: it is not gone, and what was moved into it is not
  deleted at its old place. It is held, and never on its way.
- **An ignore file that cannot be read** (§10.1) says what it said when it was read last while its size, time and ID are
  the same; else its folder is left out of the scan, with nothing taken for a delete, until it can be read. Another
  writer's change to it, or to a ref that loses to the git authority (§12.3), waits until this device could keep its own
  version, and a file that is checked for secrets (§10.3) until it could be.
- **The executable bit** is never read from the disk. An upload keeps the record's `exec`. A file in a git work tree
  that is new, or that this device changed or wrote last, also gets the bit and the type (file or symlink) that the
  repository's index lists, once the index lists it; any other new file has `exec: false` (D-425). While that index
  cannot be read, a new or changed file of the work tree waits. A file that was moved or renamed here, with the ID, size
  and time that it had at its last place, keeps the bit and the type that the record of that place has (D-996).
- **A symlink** where the user may not make one is written as git does it, a small file that holds the target, with rule
  `symlink_unsupported`. The record stays a symlink and the small file is never uploaded: with other content it becomes
  a conflict copy, unless the repository's index lists a file there now. A link's target is read with `/` for `\`; one
  with a drive letter or a leading `\\` counts as `not_syncable`, and a remote link with such a target is not written
  (`symlink_unsupported`, D-425).
- **A folder that goes away while a scan walks it**, or that lists nothing, not even itself, ends the scan: nothing is
  taken for a delete (D-421).
- **A kept folder** (keep-here.md §4) takes no change of others: nothing at or below it is written, moved or deleted, and
  its records stay as they are. A delete or a move of a folder around it leaves it, and the folders on the way to it, where
  they are. While its click is on its way (`stopping`), changes still come. But once the router does not have the folder
  itself any more, since another device moved or deleted it, a delete at or below it takes only the record: the folder
  stays here with its mark, and a new name comes as a project of its own.
- **When the rule is taken away** (keep-here.md §7), the device first compares the router's index there with its records.
  What the router's list of deleted paths has with a `deletedSeq` above the record's version is a delete like any other. Its
  writer is the one that the change feed names for that `seq`, and an unknown one counts as a machine (§10.4). Of what
  else is gone at the router only the record goes, and the file goes up again. What is gone here loses its record and
  comes again, but in the folder that this very "Sync again" opened: there it is the owner's delete or move. What both
  sides changed stays on both, as above.

### 8.2 Edits after an involuntary lease loss (CR-7, D-407, D-450)

Space files are not epoch-fenced. When a device loses a session lease involuntarily (expiry, self-fence, superseded)
while a turn runs, what the agent writes after the last acknowledged renew (`lastAck`) belongs to a run that may no
longer have the session. If another device had the session since, the run's late changes become conflict copies, and
that device's versions stay current. If none had it, they are the only version there is and go up like any edit
(D-450): so it is after a sleep or a lost connection, since nothing moves a session by itself. What a person changes is
an ordinary edit in both cases, in the same folder and offline too. Time tells the two apart: the lost run is over once
its agent is gone. `Syncer.OnLeaseLost({sessionId, epoch, spaceId, cwd, lastAck, until})` reports the loss, and
`Syncer.SettleLoss(sessionId, epoch, kept)` says whether the session stayed here (modes.md §5.5 says when):

1. **`until` is zero: the agent may still write.** Until step 3 or 4 is done the device commits nothing below the
   session's cwd, nor for the cwd itself (a delete of a folder above it waits too). It renames, restores and deletes
   nothing there either, so the folder stays as it is, also while the router is away. Remote changes there wait as well,
   and hold the applied position. A folder that moved (§4.1) from or to a place in or above the cwd is not named yet.
2. **`until` is set: the agent was gone then.** The device scans the folder at once, which ends a background round that
   runs, and notes which files that it knows are missing: those deletes are the lost run's, unless the file watcher
   reported them by `lastAck` already. It also notes the known folders in whose place another one is since `lastAck`:
   the lost run put it there. A loss that comes with `until` right away starts here.
3. **`kept` is true: no other device had the session since.** The loss is over at once, also while the agent still
   stops. Everything in the folder is ordinary and goes up, with its deletes and moves: nothing is copied or undone, and
   there is no warning. A report of the same lease that comes later changes nothing.
4. **`kept` is false: another device had it, or nobody can tell.** Once the agent is gone, after a pull: each change
   below the cwd that was made after `lastAck` and up to `until` becomes a conflict copy, each delete noted in step 2 is
   undone, and warning `lease_lost_edits {spaceId, cwd, paths}` names them. The mtime tells when a file was written. A
   file that is older but new at its path was moved there: the change time of the file, or of a new folder above it,
   tells when. The device puts the router's versions in place at once. Everything else is ordinary and goes up: an edit
   or a new file after `until`, a delete after step 2.

A loss is kept with the device's sync state, with its session and epoch, so a restarted device goes on with it and asks
again who had the session. One that was killed while it undid the run knows the conflict copies it made by their names:
it copies none of them again, and puts back what they are copies of. One without `until` ends at the start of the new
process, since the agent ended with the old one. One that names no session, as an older program kept it, counts as step
4. Voluntary releases (handoff.md §2.1) commit normally before the release. A device fences every overdue lease before
it commits space changes (modes.md §5.5). On Windows, what the run wrote into a file that another program holds, or that
cannot be read, waits for the end of step 4 with that file alone, with the whole folder when it is an ignore file, and
`pendingPaths` names it (D-424).

**Folders that moved** (§4.1). In step 4, what the lost run did to folders is undone like its deletes, since the other
device worked at the old place. A folder that it renamed or moved is back there and keeps its project. What lies at the
new place is the run's copy: its files below the cwd are conflict copies, and a repository in it is a project of its
own. Another folder that the run put in the place of a known one counts as that one: what was in it comes back, and the
run's files are conflict copies. Two moves are ordinary, and the project goes along: one that a person made after
`until`, and one into the cwd from outside of it, of whose files only those that the run wrote are conflict copies.
Where a person moved a folder to a place that the run had emptied or replaced, nothing of the one before it comes back
in between its files.

**A repository is judged as one**, in step 4 too. Inside `.git` the §12 rules apply instead of conflict copies. When git
wrote `HEAD`, the index or the checked out branch after `until`, the person went on with git, and his commits build on
what the lost run committed. Then nothing of that `.git` is taken back, and no file whose content the index names, nor
the old name of one that it has under another: put back, they would be changes that undo the run's commits. The same
holds for the files of a repository whose `.git` is above the session's cwd, since nothing there is taken back. A
repository that the run moved is judged where it is now; its old place comes back all the same.

**What a disk forgot, or a drive took along** (§9), was not deleted by the run, and a look during which a drive went or
came says nothing. In a folder that is filled again no path has a record yet. There the router's versions that wait for
the end of the loss say what the device knew: a file with the same content is no conflict copy, a `.git` file that the
router has loses as on a device without authority, and what a person had not sent yet goes up.

**The rules of the folder** (§10.1). A `.gitignore`, `.lunafoldignore` or `.git/info/exclude` that the run changed or
deleted also counts as this device last synced it while the device looks for what the run did, and as before the run
once that is undone. So a file that only the run's rules let in is neither sent nor renamed. The device remembers the
text, and after a restart the router has it. When the next holder changed the file too, nobody may know the text any
more: then nothing new in its folder is set aside, and on a laptop nothing new there goes up before `lunafold review`.
The lines that the run added stay in force on a laptop, as its own copy, until that review, since a secret that the run
wrote may stay only because of them. A rule file in a folder that only the run has stays in its place.

**Not for a terminal on a computer** while Lunafold's own sessions are off (D-1099). There a person sits at the agent, so
what it edits after its session lost the lease is ordinary work of that computer: the device does not call
`Syncer.OnLeaseLost`, nothing is undone or renamed, and the edits go up like any others.

Six limits of step 4. A file that the lost run changed before `until` and a person after it goes up as the person's
edit; one that he only moved is still the run's, a conflict copy at its new path. A program that the agent left running
writes ordinary edits after `until`. Time cannot tell two sessions in one folder apart: what the second one writes up to
`until` counts as the lost run's. A delete by the lost run is undone also where it was committed, so the file is there
again, untracked. What the run did on a drive that is away while the loss is handled counts as a person's when the drive
is back. A server has no own copy of a rule file: what only the run's rules kept there goes up once they are undone.

### 8.3 Databases (D-1074 to D-1077)

A SQLite database is a file that begins with the 16 bytes `SQLite format 3` and a zero byte, or an empty one with a filled
`-wal` beside it, or a `-journal` that a program has just begun or did not finish. Beside a database `x` SQLite keeps `x-wal`
(rows that are not in `x` yet), `x-shm` and `x-journal`. A file that only has such a name, without a database beside it, is an
ordinary file. Beside a database that a rule leaves out (§10.1) all three stay on the device too, and none that comes is
written.

- **`x` and its filled `x-wal` are one thing** (D-1074). They go up in one commit, both also when only one of them
  changed, so they have one version, and no limit of a commit parts them. An empty `x-wal` counts as none: what the
  router has of it is deleted in the same commit. `x-shm` and `x-journal` never travel, and that they are missing
  elsewhere is no delete.
- **They land together.** First the `x-wal` here goes, when it is as synced; then `x` is put in place; then its
  `x-wal`, and only when it belongs to this `x`: both have one version; or `x` never had the version of the `x-wal`, since
  a person restored, moved or uploaded the two one by one; or `x` had the same content then. The device asks the router
  (files-api.md §7.3), and when that has a newer `x` by now, both are fetched again. So SQLite never finds a new `x` beside
  an old `x-wal`, also after the device was stopped between two of the steps. Any other `x-wal` is an old one, as after an
  older `x` was restored: it is written on no device, and the first device that has this `x` as synced and no change of it
  that waits deletes it at the router. While one of the two waits, so does the other. When a database is deleted here or
  becomes a conflict copy, its `x-shm`, its finished `x-journal` and its empty `x-wal` are removed: without it they would
  count as ordinary files.
- **While a program on a device has `x` open, nothing of it is sent from there and nothing of it is replaced there**
  (D-1075). It is open when a program holds one of SQLite's locks (macOS and Linux: byte 128 of `x-shm`, or the 512
  bytes of `x` from 0x40000000; Windows: the file cannot be opened alone), or when an unfinished `x-journal` stands there.
  Before a version of another device is written, the device also asks the system which programs have the files open: the
  system first and for the locks last, right before the write, and one look at the system serves all databases of a
  commit. When nobody can say, it counts as open. On a system that cannot be asked at all, only the locks count. A device
  only asks for a lock and never takes one, and it never opens a database with SQLite.
- **A change that waits.** A version of another device, and a delete of `x` or `x-wal` too, is tried like any change whose
  write failed (§8.1). After the fifth try AppliedSeq moves past it and the device reports `unsafe_path {path: x, rule:
  in_use, database: true}`, once for the database. A change of this device's own waits as a file that cannot be read
  (`pendingPaths` names it), and is reported the same way after `gitLockMaxWaitMs`. The device looks at the lock at each
  round, at the latest after `rootLookIntervalMs`, and asks the router for nothing meanwhile. When the program closed the
  database or was stopped, the change goes on and the warning goes, also after a restart of the device. The pause between
  two tries grows from `gitLockRetryMs` to `rootLookIntervalMs`. `Syncer.Unsent` marks the files of such a database, with
  what the router has of it, and `InUseIn` names the databases for which a version of another device waits. `unfinished`
  says that no program has it open: one was killed in the middle of a change, and its `x-journal`, or an `x-wal` that a
  rule leaves out, waits for the next one that opens `x`. So the start of a command on another machine, and its end, go
  on without them and say so (jobs.md §13.4, §13.9). When a rule leaves the database out meanwhile, the wait and the
  warning end.
- **Both sides changed** (D-1076), `x` or its `x-wal`: both stay, each as a whole. The conflict copy is made of `x` and its
  `x-wal` together. Its name is made for `x`, and `-wal` is added to it. There is never a copy of an `x-wal` alone. The
  copy is made right before the other version takes the place, not before it is downloaded, so a program finds a database
  there all the time but for that moment.
- **Both sides changed, and the other version is a command's** (D-1170): the one here keeps its name. A version is a
  command's when a device wrote it on which this one started a command in that project, from the first start on until
  `databaseOfCommandHours` after the last one. The flush before a start names that device (`for`, config.md §3), and the
  time is the router's, of the commit. The version that came gets the conflict copy's name, after the device that wrote it,
  and the one here goes up as the next version on top of it. No file of the one here is touched, so a program finds its
  database there at every moment. The `x-wal` of the copy gets its name before its `x`. The device saves the name before
  that, and after a stop between two steps it goes on with the same one. The next flush names the two with `kept`
  (config.md §3). Every other version goes by D-1076, whatever program had the one here open: one that a person put there,
  and one of a device on which this one started nothing. So does a command's in two cases: when a rule (§10.1) keeps files
  with the copy's name on this device, and while only a part of a version has the name here. A landing takes more than one
  step, and what a program makes of a part, or of a name where nothing is, was nobody's work. The device saves that a
  landing began, until all of it is in place.
- **An empty database gives way** (D-1170), on a server too. A device's version that is empty, an `x` of 0 bytes without
  a filled `x-wal`, never takes the place of a database with content that changed here, open or not, and becomes no
  conflict copy: the one here goes up on top of it. SQLite leaves such a file when a program only looks for a database.
  When nothing changed here, it lands like every newer version.
- **Two carriers.** When one of `x` and `x-wal` is a big file (data-moves.md §4.5), the other one is not sent alone: it
  waits here until the `x-wal` is empty. A filled `x-wal` that a rule leaves out has the same effect on an `x` that
  changed.
- **The folder of a database server stays on its device** (D-1077): one with the files of PostgreSQL (`PG_VERSION` and
  `global/pg_control`), MySQL and MariaDB (`ibdata1`), MongoDB (`WiredTiger` and `WiredTiger.wt`) or Redis (a folder
  `appendonlydir` with a `*.manifest` in it) counts like an ignored path (§10.1), with all that is in it: each a file, and
  none that git tracks. `Syncer.Unsent` names the folder. Never the linked folder itself, nor a folder with a `.git` in it.
  This holds for what this sync carries. A data folder that git ignores belongs to big files (data-moves.md §11). What came
  from another computer is asked too, before it is written into such a folder or deleted there: after a start it comes
  before the first look at the disk (D-1183).

### 8.4 A project that stands still for a command

While a command that another computer started here keeps its files (jobs.md §13.11), its project **stands still** on this
device: nothing that changed elsewhere is written into it. What changes on this disk goes up as ever. For what comes in, the
device is as good as offline in this one folder, and the end of the command is when it is back.

**Which folder.** At the beginning of each round the file sync asks in which folders such commands run (`SyncDeps.Held`,
architecture.md §5.3), so it knows them from its first round after a restart. The project of each is that of §2.5: the outermost
folder with a `.git` around it, the linked folder only when no other has one, and without any the folder directly below the
linked one. So a command in `analysis/src` keeps `analysis/config.yaml` too. One in the linked folder itself keeps all of it.
When that `.git` is the file of a worktree, the repository that it names stands still too, where it is in the linked folder.
This is read from the disk when the folder is named for the first time, and holds for as long as it is named.

**What waits.** Every change from elsewhere at or below such a project, whatever it is: a new file, a new version, a delete,
both halves of a rename, a rule file such as `.gitignore`, everything in `.git`. So does a change of a folder above the project
that deletes it or puts a file or a link in its place, and one that finds its place only after such a change, as beside the
project when a folder above it got another case. A change that brings nothing new, as this device's own commits do, does not
wait. No kind of file is an exception, since a part of a commit, or new rules beside old files, would be a state that nobody
ever had.

- **It waits by its name,** and only the newest change of a path does. Nothing is downloaded for it. The names are saved in the
  one transaction that saves the position (`Meta.Refetch`): when a full disk does not take them, it does not take the position
  either, and the feed is read again. A project that got another name elsewhere comes under the new name as well, so until the
  end it is on this disk twice.
- **AppliedSeq moves past it,** so nothing else on this device waits: no other project, no `Apply`, no `WaitApplied`.
  `AppliedIn` stops below it, and `AppliedPast` does not.
- **After a restart, and after `feed_expired`,** the device asks the router's index for each name. That always has the newest
  version (§7.2), and a path that it no longer has is a delete. So the end of history after `historyRetentionDays` takes
  nothing away. Whose delete it was is known only to the process that read it from the feed. So after a restart a computer does
  not know whether its owner deleted a rule file, and that delete waits for `lunafold review` (§10.1). An older release of
  Lunafold that finds the names brings the changes in at once.
- It is no failed write: nothing counts its tries, and no warning names it. **Nothing in such a project is tried again sooner
  than after `rootLookIntervalMs`,** in or out. Every `gitLockRetryMs` for days would be more requests than a free hub has.

**Nothing of the file sync writes there,** for whatever reason: no conflict copy, no file that is fetched again, none that the
owner's "no" to a delete brings back, no clean-up in `.git`, not after `lunafold sync rescan` either. The one place through
which it writes (§5.4) refuses each path at or below the project, and one that would move a folder above it, as if a program
had the file open. One thing it does write: a ref that git here only packed gets its file back with the same commit (§12.3).
Git sees no difference, and without that file the commit would not go up before the end.

**Changed on both sides.** The file here is not touched, since the command may have it open.

- A path for which a change waits is not sent, and neither is anything below a path at which a file waits. A database and its
  `-wal` wait together (§8.3). What is not sent counts in `pendingUploads`, and `Unsent` names it with a mark of its own
  (`Command`): it goes by itself after the end, so it is not `Held`. It has no `size` in the answer of a flush (config.md §3),
  and it holds `endSeq` back (jobs.md §13.9).
- When the router answers `409 conflict` for a path in the project and has another version, that version waits like the
  others. No base of a second try is worked out before it was looked at, so a device that is git's authority (§12) sends
  nothing on top of it. The same bytes are taken over, and a path that the router has no more is sent again, as ever.
- When it refuses a path in the project for what the others have at another spelling of it, above it or below it
  (`case_conflict`, `parent_not_dir`, `dir_not_empty`), the path that it names and what is below it wait until the end. The rest
  of the commit goes, and nothing here is renamed or brought back.
- **Git goes home whole or not at all.** While anything of a `.git` in the project waits here, this device sends from every
  `.git` of the project only new objects. Refs, `HEAD`, logs, the index and what git deleted below `objects/` wait with it. A
  branch that goes up without its index is undone by the next commit elsewhere (§12.3), and an index waits here as soon as
  somebody typed `git status` on another device. The files of the command's commit go up as they are written. When another
  device's index reaches the router right after the branch from here went up, and before the index from here, this one goes on
  top of it, as §12.3 decides between the two. That writes nothing here.

**It begins on whole files.** `Hold` (architecture.md §5.3) refuses a project of which something still waits, for git's lock, for
room or since a round was cut, or while a commit that the router had told of when the start first asked is not read yet. Then the
next round comes at once, and the command waits (jobs.md §13.11). So whatever is not here while a project stands still came after
the start asked for its files. A path is at or below the project as this disk compares names (§5.3): on a Mac and on Windows
`Demo/app` and `demo/app` are one folder.

**A yes to a held change waits too.** `lunafold review accept` (§10.4) of a file in such a project is refused with `409 conflict`
and `rule: "command"` in its details, and the change stays on the list. Taken now, it would only wait with the others, and be asked
about again after the end. A no writes nothing here, so it counts at once, and so does a yes to the rules of a rule file (§10.1).

**When no command keeps the project any more,** the round that hears of it brings in what waited, in the order of §8.1 and
§12.2, and looks through the whole folder. Then §8, §8.3 and §12.3 hold as for a device that was offline for that long: where
both sides changed, both versions stay. What cannot be written then waits like every change.

**A first copy stands above it.** While a device makes its first copy of the space, also after another tree came to its place
(§8.1), no folder stands still.

**What it says.** `pendingDownloads` counts what waits, and the state is `syncing` and never `idle` (config.md §3).

**What it costs.** Until the command ends, its version of a file that also changed elsewhere is on this disk alone, and so is
what a person saved in such a file on this device meanwhile. When the disk breaks before that, or somebody deletes the server's
data after removing it, that version is gone. The one from elsewhere never is.

## 9. Mass-delete guard

**Client side (A1)**: the syncer never commits deletes for a space whose root is missing, unmounted, unreadable or
suddenly empty (state `paused_root_missing`; no confirmation possible: the owner fixes the folder or runs
`lunafold sync rescan`). A root without a file is no such one when the device's records hold none either: another device
deleted them all, and the next one that comes is written (D-1572). A root that is there and may not be read is looked at anew in every round (on Windows when it is opened), by its name and not by an open handle: what is below
one looks gone once the right is taken away. It says so (config.md §3, `noRight`) and goes on by itself when the right is back. When one scan batch would delete more than the threshold, it sends the commit with
`options.clientGuard: {reason: "batch_threshold"}`; with signed changes the deletes wait on this device instead (§18.7).

**A server with a list of projects** (server-projects.md §5) sends no delete of a folder above one of them, nor of a rule
file there, whatever happened on its disk: it does not see what else is in that folder. It fetches the entry again. When
its linked folder is suddenly empty, it does not stop: a job can delete the only project. It sends nothing and fetches
all of it again, but for what lies on a drive that is not there. It looks for that in every scan, and before it writes
anything that comes: with one file in the folder again, the others would look deleted. It saves what it fetches before
it writes the first file, so a restart in the middle takes nothing for deleted. Its folder is suddenly empty only while
it has records of files. What came while a drive was away, or while one lay over its folder (D-712), is out of sight
once that ends. This server fetches it again as soon as an older file of the same folder is in sight.

**Tree identity (CR-1)**: a device's sync database records, for each space root, a tree identity (root inode, birth
time and volume) taken when the device first opens the root, before it writes there, and for each path whether it was
observed on disk under that identity. A device infers a delete only for a path it has observed on disk under the current
tree identity. When the identity differs (root replaced, restored from a backup, a Fly start that could not mount its
trees (machine.md §1.3), a re-created container, a machine's space folder that moved, D-337), the device discards its
per-path state for that space and re-materializes from the index: local files that differ from the index are
committed as conflict copies (§8.1), and no deletes are inferred across the change. Only an empty file gives way without
a copy: nothing is in it to keep, and a power cut leaves one wherever a text had not reached the disk yet. Until that
materialization is done the space's applied seq is 0, so `WaitApplied` and a new holder's A2 wait for it (handoff.md
§2.2). The runner scans a space for local changes only after the initial materialization of that space has reached the index head
it read at start (machine.md §1.3). **Suddenly empty** = the previous scan saw at least one tracked file and the root now
has no entries.

**The same folder (D-710, D-711)**: a root is the recorded one when its inode, its birth time and its volume are. One of
these says that the volume is the same:

- its own id is the recorded one. macOS tells the id of a volume (`ATTR_VOL_UUID`), and on Linux XFS does;
- no id of its own was recorded, and its file system id (statfs(2)) is the recorded one. ext4 and Btrfs make that from
  the disk's own id. Elsewhere it is a number, and a restart or a drive that is plugged in again can change it;
- no id of its own was recorded, and the record itself lies on the root's file system, which came back with both.

Another id of the volume's own is always another volume. Where the disk tells no birth times (0), the file system id has
to be the recorded one in every case. The record keeps the file system id up to date, since a version from before D-710
compares nothing else of the volume. Records beside which no identity is kept are of no known folder, and are discarded
too. One rule serves the config dir of a laptop (§13.7) and big files (data.md §4.3) as well.

**Another device in the same folder (D-723)**: a computer that was removed and joins again is a new device, in the
folder that it had (auth.md §4.7). So the records say whose they are, by the `deviceId` of the `welcome`. When it is
another one's, no delete is inferred across the change: a recorded path that is gone is fetched again, a file that
changed goes up as an edit of the recorded version (§8.1), and the deletes that were held for the device before are none
of this one's. That is asked at the beginning of a look: one that began before the `welcome` commits nothing. A folder that is suddenly empty is filled again. Records from before D-723 name no device: they are this
one's when an entry among them was written by it.

**An older state of the same folder (D-712)** is another folder too: a drive that was pulled forgets what it had only in
memory, and an older copy of a whole disk has that disk's id. The record of a path keeps the entry's `ctime`, when the
disk last changed it. Whatever somebody does at a path gives a later time to the entry or to the folder it lies in. An
entry that is still as recorded (§8.1; a folder: that it is one) lost nothing, whatever its `ctime` says. The disk went
back when one that is not has no later time:

- the entry is there with the recorded inode, and its time is before the recorded one;
- it is missing, or another one with an older time is there, and the time of its folder is not after the recorded one.
  When that folder is itself missing, or another one than the entry was recorded in, the folder above it counts, up to
  the root. So the record of a folder that took the place of another one (§4.1) keeps the version from which on the
  entries in it were recorded in this one (D-922);
- it is a file with the recorded time and a shorter text, and no other path recorded it as it is: the rest never reached
  the disk. Files that are written at once can have one time, so one that swapped places with another is only moved.

The file sync asks every record this each time it opens the root, and it opens the root again when a drive or volume was
mounted inside it. One from before D-712 has no time and says nothing. It gets the time at the first start that finds
its entry as recorded.

**A drive or volume that is mounted inside the root (D-712)** takes nothing with it. A record says whether its entry lay
on one, from the system's list of mounts. When that is not so any more, the drive is away, or one covers the entry now:
the entry is out of sight and not deleted, and its times say nothing. When the drive is back, an entry that is as
recorded is known. One that is not is new here, without a base: what the hub has can be newer (§8.1). The folder that a
drive covers and the drive's own are not another folder in each other's place (§4.1), so a project on a drive stays the
one it is.

**A scan that did not see everything (D-712)** says nothing, and the device looks again: the root was replaced or a
drive was mounted or unmounted inside it before the scan was over, or a recorded entry is neither there nor missing (its
folder or drive gave an error).

**Threshold**: deletes counted = `file` + `symlink` entries that no longer exist at their path, summed over a sliding
window of `massDeleteWindowMs` per (namespace, principal) including the commit being evaluated (CR-11): recursive
deletes included; entries of a destination subtree replaced by a move or copy count; entries moved to a new path do not;
a delete paired with a put of the same `contentId` by the same principal within the window counts as a move (CR-35);
`.git/**` paths are never counted (CR-13). Trip when the sum > max(`massDeleteMinFiles`, ceil(`massDeletePercent`/100 × the
`file` + `symlink` entries outside `.git/**`)): the deletes and what they are a share of are counted from the same files (D-1707). The
router keeps the number of entries in a `.git` beside `trackedFiles` for that, from the first commit of a space on. A space from before
it did has no such number, and there its share is of `trackedFiles`, as it was. Devices sum their own scan batches over the same window for `clientGuard`. A server with a list of
projects (server-projects.md, which sleeps) has only some of the files, so it takes `trackedFiles` from the `welcome` when that is
more. Applies to space namespaces only. A writer splits a move above `commitMaxAffectedEntries` into moves of child
subtrees, each under the cap, in consecutive commits (CR-35).

**Mass-change guard** (SEC-27): overwrites with a changed `contentId` by web sessions, app passwords and the machine are
summed the same way over `massChangeWindowMs`. Two shares are asked, and one is enough (D-1707): all overwrites against a threshold of all of
`trackedFiles`, since those in a `.git` count here, and the overwrites outside `.git/**` against the threshold of the files outside it, as for deletes. A trip holds the commit with reason
`mass_change` and the `changeCount` of the share that it is over. Laptops are
exempt (their folder is the source). The person hears of it on each computer, in `lunafold status` and at the icon, with both answers
(files-api.md §12). `lunafold sync confirm <id>` asks for the person's yes there where the computer has a list (trust.md §5.1), a reject needs none.

**Recent other writer** (CR-34): a WebDAV recursive `DELETE`, or `MOVE`/`COPY` with `Overwrite: T` onto an existing
subtree, is held with reason `recent_other_writer` (whatever the count) when any entry of the affected subtree was
written by another principal after this principal last saw it (`seen`, webdav.md §6) or, with no seen record, within
`webdavSeenTtlMs`.

**Server side (B1)**: a tripping commit (or any `clientGuard` commit) is not applied. The router stores it as a
GuardConfirmation and answers `409 mass_delete_guard` (WebDAV: `403`, webdav.md §7.4):

| Field | Type | Notes |
|---|---|---|
| `confirmationId` | string | `cnf_<ulid>` |
| `namespace` | string | |
| `principal` | {`kind`, `id`, `name`} | writer |
| `reason` | `server_threshold`\|`client_batch_threshold`\|`mass_change`\|`recent_other_writer` | |
| `deleteCount`, `trackedCount`, `threshold` | integer | `trackedCount`: the files that the share is of |
| `changeCount` | integer | optional; `mass_change` only |
| `samplePaths` | [string] | ≤ 20 |
| `state` | `pending`\|`confirmed`\|`rejected`\|`expired`\|`failed` | |
| `createdAt`, `expiresAt` | integer | `expiresAt` = created + `guardConfirmationTtlDays` |
| `resolvedSeq` | integer\|null | commit seq when applied |

Re-sending the same changes while pending returns the same `confirmationId` (keyed by the request hash). A confirmed
commit is not added to the guard window, so it does not trigger the guard again at once. The owner
confirms (`POST /v1/guards/{id}/confirm`, web page or `lunafold sync confirm`; with a list of machines only on a computer, auth.md §13.2) → the router re-validates (bases must still
hold, else state `failed`) and applies the stored commit itself, then sends `guard.resolved {decision: confirmed, seq}` to
the writing device. A held recursive delete keeps its `seenSeq`: what another writer put into the directory while
the delete waited stays when the owner confirms. The confirm answer names it (`result.results[].kept`, §4.1,
D-327), and the writing device reports `delete_kept` once it has pulled the confirming commit and still finds the
directory. Reject (`POST /v1/guards/{id}/reject`), expiry or failure → `guard.resolved {decision: rejected |
expired | failed, seq: null}`; the writing device then restores the deleted paths locally from the index. After a reject of
`mass_change` it also takes the hub's version of each file that it changed: its own goes into `kept/files` first (§18.5), and the line of
§18.13 says so there (D-1602). Were its own left in place, it would be sent and held again at once. Web and WebDAV
writers simply see the files still there. `guard.resolved` carries an `id`, is acked and re-sent from the router's
outbox until acked (CR-10). While its guard is pending the device keeps syncing every path outside the held commit; the
held paths stay as they are locally.

## 10. Ignore rules and the never-synced list (space namespaces)

### 10.1 Order (later steps win)

**Before all of them:** a folder that is kept on one computer (keep-here.md §3) is outside the space, in both directions.
No step below is asked for it, and none brings anything of it back: no `!` line, no force-include, no
`neverSyncOverrides`.

1. Built-in defaults (§10.2).
2. `.gitignore` files at every level of the space plus `.git/info/exclude`, with git semantics (not the user's global
   `core.excludesFile`).
3. Only while `agent_state` is awake (launch.md §1): force-includes, re-included even if gitignored: the agents' own files in a project, `projectFiles.forceInclude` of
   every profile (agent-profiles.md §2). Today: `CLAUDE.md`, `CLAUDE.local.md`, `.claude/**`, `.mcp.json`, `AGENTS.md`,
   `AGENTS.override.md`, `.codex/config.toml`, `.codex/hooks.json` and `GEMINI.md`. Of an ignored folder such as `.codex`
   nothing else comes along. **While it sleeps, as in the launch, what git ignores stays, whatever its name is** (D-1705), in both directions and for
   everybody who asks these rules. What an earlier version brought to the hub by this step stays there. Each machine keeps its file, which is an
   ignored one from then on: no edit and no delete of it goes up or comes down, also when the delete is there before the first look with the line.
   When another computer deletes the project with its `.gitignore`, the file stays as §8.1 says. Once the owner takes the line away, it is an
   ordinary file again: the hub's text and an own one that is newer both stay, side by side.
4. `.lunafoldignore` files at any level, gitignore syntax; may exclude anything or re-include with `!` (git rule: a file
   cannot be re-included when a parent directory is excluded). No line takes a device's temp file (`.lunafold-tmp-*`,
   §5.4) back in: it may hold a file that never syncs.
5. The never-synced list (§10.3) overrides everything except this laptop's `neverSyncOverrides` for the space
   (`LocalSpace.neverSyncOverrides`, config.md §1).

**The names in a `.git` are git's** (D-1209). `.gitignore` files say nothing about what is in a `.git`, and a line of a
`.lunafoldignore` counts there only when it names a `.git` (`.git/lfs/`) or leaves out the whole `.git`. So the branch
`build/windows` syncs beside the line `build/`, and `.git/logs` beside the line `logs/`. The built-in defaults (§10.2) count neither
for a folder in a `.git` nor for a ref and its log (`refs/**`, `logs/refs/**`), but for what nobody can call one, or what a system
leaves there: a name that begins with `.`, one with a `~`, `Thumbs.db` and `desktop.ini`. So the branch `venv/fix` and the repository
of a submodule named `venv` sync. What never syncs in a `.git` is in §12.1.

Rules are path-based and evaluated by every device on its own copy of the rule files, in both directions: an ignored
remote entry is not materialized, an ignored local file is not uploaded, also after its folder and the rule file went
because of another machine (§8.1). The one exception is a result that was asked
for by its name (§10.5). Rule files themselves sync. For **uploads** a
laptop evaluates the rule files (`.gitignore`, `.lunafoldignore`, `.git/info/exclude`) as last written on one of the
owner's laptops (D-708). A version that another of them wrote is this laptop's own from the moment it is on the disk,
in both directions: what it lets in goes up from here too, what it excludes stays, and nobody reviews it. It counts
alone at once, for it is whole. While the router has not said what kind of device wrote a version, the version waits. A
change by any other principal (a machine, a web session, an app password, the router) applies to downloads at once and
to uploads only after `lunafold review` accepts it (same queue as §10.4, SEC-7). Until then the laptop keeps its own
copy of the file from before the change; what the owner writes into the file since, here or on another laptop, is the
own copy from then on and ends the review. When the owner's version here becomes a conflict copy (§8), or gives way
without one (`.git/info/exclude`, §12.3), the own copy is saved first, and it has its review from then on (D-1174): a
restart changes nothing, nor does a lock that brings an older version back or a delete of the version that should come.
So it is too when the version that won is another laptop's: both count here until the review, and a new file that
either excludes stays here; one in a data folder is data here by those lines too, so it leaves as such (data.md §2.1).
A program that was saving the file goes on in that conflict copy, so what it writes there counts as well: until the
copy is in the space, or for `gitLockMaxWaitMs` where a rule keeps the copy here. An edit of it after that is one of an
ordinary file. A version that the owner accepts ends the own copy, also when the file waited as a protected one
(§10.4). The lines that a lost run added to a rule file are kept in an own copy too (§8.2). Own copies and their
reviews outlive a replaced folder (§9). On a disk that folds names that own copy also governs the folder under every
name the disk opens it by (`ioſ/` or, in a case-sensitive space, `IOS/` for `ios/`), and a rule file another principal
writes under such a name is not materialized (§8.1, D-125). A rule file counts only under its exact name: a
`.GITIGNORE`, which such a disk opens for `.gitignore`, governs nothing (D-125). The own copy stays under the rule
file's path, and goes along when another device gives the folder other capitals (§5.3). Residual risk (D-125): it does not follow a
folder the owner renames, recases or deletes while the change waits. Uploads from the folder under its new name follow the other principal's version.

A first copy of a space applies its rule files before anything else of it, those of a folder before the ones below it.
So an old entry of a folder that is ignored by now is recorded and never written, also one of a file that was deleted in
there since (D-708). Once the folder is let in again, its entries are written on every device that has no file there,
also one that was deleted while the folder was ignored: nobody sent that delete.

**While a rule file changes, uploads follow both versions** (D-590): the new one, and the one that last stood still. A
program that saves the file leaves it empty or cut off for a moment, or gone until the new one is renamed into its
place, and nobody can tell that from an edit. A path that either version excludes stays, unless it is synced already.
The new version counts alone once a look after `fileSyncDebounceMs` finds it unchanged; one that is empty or gone, after
`gitLockMaxWaitMs`; and at once with `lunafold sync rescan`. The first look after a start takes each file as it is. The
rule files of a folder that moved (§4.1) go on from what they said at its old place. A rule file that cannot be read
counts as it was last read; when it never was, or when its version of the space waits to be written here, nothing new in
its folder is uploaded. Then nobody knows what stays in that folder, so nothing in it is forgotten either (D-1683): a delete, a move
and an edit of what is synced already wait there, and go up once the rule file is here. What other devices send is written as ever. On Windows, where a program can keep it from being read while it changes it, its last reading
counts only while its size, time and ID are the same; else its folder waits (§8.1). The rule files are read again
before every request with a batch's blobs, also before one is sent again, and before its commit, so a rule saved during a
long upload holds for everything not sent yet.

Rule files are read as git reads them: without a byte order mark and with classes of characters such as `[[:alpha:]]`
(gitignore(5)). A `.gitignore` or `.lunafoldignore` that is a symlink is not read; a symlink on the way to
`.git/info/exclude` is followed. In a linked worktree or a submodule, where `.git` is a file, `info/exclude` is the
repository's (gitrepository-layout(5), `commondir`), also when it lies outside the space.

On a disk that folds names (§5.3) a device also matches the ignore files on the disk's key: a path is excluded when its
key matches a pattern's key, because the disk opens it as a path the pattern excludes (`Secrets/`, and on APFS
`ſecrets/`, are excluded by `secrets/`). A `!` pattern re-includes only what it matches as spelled; step 3, while it is awake, re-includes
a path that only its key excludes when the key is a force-included name (D-114).

Big files have rules of their own on top of these (data.md §2). On a device with the capability `data`, at a router that has
it too, a file that is data by them is not the Syncer's: it makes no put and no delete of it (data-moves.md §4.5), and
`maxFileBytes` is a limit for no untracked file. On any other device a file over `maxFileBytes` is skipped, and a file these
rules exclude stays there.

### 10.2 Built-in defaults

`.DS_Store`, `._*`, `.Spotlight-V100/`, `.Trashes/`, `.fseventsd/`, `.TemporaryItems/`, `Thumbs.db`, `desktop.ini`,
`node_modules/`, `.venv/`, `venv/`, `__pycache__/`, `*.pyc`, `.pytest_cache/`, `.mypy_cache/`, `.ruff_cache/`, `.tox/`,
`.gradle/`, `.next/cache/`, `.turbo/`, `.parcel-cache/`, `*.swp`, `*.swo`, `*~`, `.#*`, `#*#`, `~$*`, `.~lock.*#`,
`.lunafold-tmp-*`. Office owner files `~$<name>` and LibreOffice `.~lock.<name>#` are not synced but make the syncer take
an `open_in_app` lock on `<name>` while they exist (§11).

### 10.3 Never synced (project files)

`.env`, `.env.*`, `.env-*`, `.env_*` and `.flaskenv`, except `.env.example`, `.env.sample`, `.env.template` and the same words after a
dash or an underscore (`.env-example`, `.env_local.sample`); `*.pem`, `*.key`, `*.p12`, `*.pfx`, `*.keystore`,
`*.jks`, `id_rsa*`, `id_ed25519*`, `id_ecdsa*`, `id_dsa*`; `.npmrc`, `.pypirc`, `.netrc`, `.git-credentials*`; `.aws/`,
`.ssh/`, `.gnupg/`, `.docker/config.json`; `credentials.json`, `service-account*.json`; `.dev.vars`, `.envrc`,
`*.tfvars`, `*.tfstate`, `*.tfstate.backup`, `.terraform/`, `.kube/`, `kubeconfig*`, `*.ppk`, `*.p8`,
`*.mobileprovision`, `.pgpass`, `.my.cnf`, `.yarnrc.yml`, `.cargo/credentials*`, `.gem/credentials`, `.htpasswd`,
`.vercel/`, `.netlify/`, `firebase-adminsdk*.json`, `local.settings.json`, `secrets.yml`, `secrets.yaml`,
`secrets.json` (SEC-2); `.git/hooks/` (SEC-1); `.git/lunafold-keep-here` and `.lunafold-keep-here`, the marks of a folder that
is kept on one computer (keep-here.md §3); and the files in which a tool keeps its login (D-560), which get into a
folder with dotfiles, with an agent's home folder inside a project, or with a container's home folder:

| Pattern | What it holds |
|---|---|
| `.credentials.json*`, `.device-keys.json*` | Claude Code's login on Linux and Windows, and on a Mac whose Keychain refused it, in any folder `CLAUDE_CONFIG_DIR` names, and the key by which Claude knows this computer; Codex's logins to MCP servers |
| `.claude*/.claude.json*`, `.claude*/backups/.claude.json*` | the key of a Claude Console login and the secrets of MCP servers, in Claude Code's own folder or one named like it (`.claude-work/`); a `.claude.json` anywhere else syncs, since projects have one |
| `.config/anthropic/credentials/` | the tokens of a Claude Console sign-in without a key; its neighbour `configs/` holds no secret and syncs |
| `.codex/auth.json`, `.codex/.auth-*`, `.codex/secrets/` | Codex's tokens or key, the file it writes them to first, and its encrypted store |
| `.gemini/oauth_creds.json`, `.gemini/gemini-credentials.json`, `.gemini/*-oauth-tokens*.json` | Gemini CLI's login, its stored key, and its logins to MCP servers and other agents |
| `.gemini/antigravity*/*oauth*token*`, `.gemini/antigravity*/*-secrets.json` | Antigravity's login where there is no keychain, as over SSH, its logins to MCP servers, and the files that its program calls secrets; its `settings.json` there syncs |
| `.local/share/opencode/*auth.json`, `.local/share/opencode/*.db*` | OpenCode's keys and logins, in files until version 2 and in its database since |
| `.copilot/config.json`, `.copilot/mcp-oauth-config/`, `.copilot/mcp-secrets/`, `.copilot/providers.json` | Copilot CLI's login, its logins to MCP servers and their secrets where there is no keychain, and the keys of the owner's own providers |
| `.config/github-copilot/apps.json`, `.config/github-copilot/hosts.json` | GitHub Copilot's login in an editor |
| `.config/cursor/auth.json`, `.cursor/auth.json` | the login of Cursor's CLI on Linux, and on a Mac without its Keychain; the rest of a project's `.cursor/` syncs |
| `.factory/*auth.*` | the logins of Factory's Droid and to its MCP servers, and the key that they are encrypted with |
| `.local/share/kilo/*auth.json`, `.local/share/kilo/*.db*` | the keys and logins of Kilo, in files and in its database |
| `.qwen/oauth_creds.json*`, `.qwen/*-oauth-tokens*.json` | Qwen Code's login and its logins to MCP servers |
| `.grok/auth.json*`, `.grok/mcp_credentials.json`, `.grok/.*.tmp` | Grok Build's login, its logins to MCP servers, and the files it writes them to first |
| `.kimi*/credentials/`, `.kimi*/config.*`, `.kimi/mcp-oauth/` | the logins of Kimi CLI and Kimi Code CLI, and their keys, in plain text beside the settings; a project's `local.toml` and `mcp.json` there sync |
| `.lunafold/secrets/`, `.lunafold/state/trust/`, `.lunafold/state/values/` | Lunafold's own token on a Linux computer (config.md §2), and its keys (trust.md §10.1, values.md §2.1) |
| `lunafold-recovery-code*` | the recovery code, saved into the folder by its owner or a copy of that file (trust.md §4.3) |
| `.config/gh/hosts.yml`, `.config/glab-cli/config.yml` | the tokens of GitHub's CLI, whose `config.yml` syncs, and of GitLab's, where there is no keychain |
| `.config/git/credentials*` | the second place of git's own store, beside `.git-credentials` |
| `.config/gcloud/`, `application_default_credentials.json` | gcloud's login; the credentials a program on this computer uses, also where they were copied to |
| `client_secret.json`, `client_secrets.json`, `client_secret_*.apps.googleusercontent.com.json` | the secret of an app that signs people in with Google |
| `.config/configstore/firebase-tools.json`, `*-firebase-adminsdk-*.json` | the login of Firebase's CLI; a Firebase project's admin key |
| `.azure/msal_token_cache.*`, `.azure/service_principal_entries.*`, `.azd/auth/` | the logins of Azure's two CLIs; everything else in a project's `.azure/` syncs |
| `.wrangler/config/`, `.cloudflared/*.json` | the tokens of Cloudflare's wrangler; the key of a tunnel, beside a `config.yml` that syncs |
| `.oci/config`, `.oci/sessions/` | Oracle Cloud: the pass phrase of the key, and session tokens |
| `.config/doctl/config.yaml`, `.config/hcloud/cli.toml`, `com.vercel.cli/auth.json`, `.config/netlify/config.json`, `credentials.tfrc.json*`, `.modal.toml` | the tokens of the CLIs of DigitalOcean, Hetzner, Vercel, Netlify, Terraform and Modal |
| `.cache/huggingface/*token*`, `rclone.conf`, `.streamlit/secrets.toml` | the tokens of Hugging Face, the logins that rclone copies with, and the secrets of a Streamlit app |

The files that an agent's profile names as `home.credentialFiles` are on the list by that, also of one that is not shown yet.
The lists of this section and of §10.4 are `examples/state/PathRules.json`: the router reads that file, and Go builds them
from the profiles. An older router or device keeps the list of its own release, and takes a refusal by the other's as the
`never_synced_path` below. The file's lists `private` and `privateExceptions` are for ignored data folders alone (data.md §2.1).

A login joins the list when public pages, its tool's source or the published program name the file, and only under a name
that no project uses for anything else: not `auth.json` alone, and not a whole `.azure/`. With it goes what its tool
leaves beside it: many write a new login to a temporary file first (`.credentials.json.tmp.cc52acc9`,
`.git-credentials.lock`), and it stays there when they are stopped in between. Patterns use gitignore syntax and match at
any depth.

**A branch can have a name of this list** (D-1209). Below a folder `refs` in a `.git`, that of a submodule or of the logs too, no name
counts: `.git/refs/heads/kubeconfig-new` syncs. Such a file holds the id of a commit, whatever its name is. Every other name in a
`.git` counts, such as `.git/id_rsa`, and a file in a folder `refs` elsewhere. An older router refuses such a branch (`422
never_synced_path`), as any name of its own list.

**A copy counts as the name it is a copy of** (D-561). A path that is not on the list is compared again with the endings
of its names taken off, until no ending is left. An ending stands before the last extension or at the end of a name, in
any case (`copyEnding` in `examples/state/PathRules.json`; Go `contract.WithoutCopyEnding`, TS `withoutCopyEnding`):

- a space and anything in parentheses, such as the conflict copy of §8 or a browser's ` (1)`, and a number in
  parentheses without a space;
- a number, `copy`, `bak`, `backup`, `old`, `orig` or `save` after a space, a dot, a dash, an underscore or ` - `;
- the word that Finder and Explorer write behind a copy in German, French, Italian, Spanish, Portuguese, Dutch, Swedish, Danish,
  Norwegian, Polish, Turkish, Russian, Japanese, Chinese and Korean, as in `.env - Kopie (2)`, `.env — копия` and `.env的副本`. The Japanese,
  Chinese and Korean ones need nothing before them. `examples/state/CopyNames.json` has each with a name, and is normative: Go and
  TypeScript run all of them;
- an editor's `~` or `.~1~`.

So `.env (conflict from MacBook 2026-12-21 101010)`, `credentials copy 2.json`, `credentials-2.json`, `server.key.bak` and
`.npmrc~` are never synced, and `.env copy.example` syncs as `.env.example` does.

A `neverSyncOverrides` pattern that allows a file also allows its conflict copy (§8) in the same folder: it is uploaded
with `neverSyncOverride: true` and reaches laptops only. So does the file that a program saves it through (D-592, below).
Any other copy that `copyEnding` finds, and the file in a copy of the folder, needs a pattern that matches it.

**A file that synced before its name was on the list** (D-562: a longer list comes with an update) stays where it is, and
nobody deletes it. In a space:

- The router keeps the version it has and takes no newer one (`422 never_synced_path`). In this version nobody can delete
  or purge it there, since the page only shows (launch.md §6, files-api.md §8.10): a key in it has to be changed at its
  maker. A restore that would put it back is refused, with `recursive` for the whole folder.
- A device that has the file keeps it as its own: it uploads no edit and no delete of it, writes no stored version over
  it, and leaves it alone when the stored one goes, also in the first round after the update. When its folder is deleted
  there, the stored version keeps the folder in the space, and the device says so (`delete_kept`, files-api.md §3.2).
- A device that does not have the file never gets it.
- An older device goes on as before with what is stored. When it uploads an edit, a router with the longer list refuses
  that change; the device reports `invalid_name`, and the rest of its commit goes through.

In the agent namespace the laptop's setup is the source (§13.1): its next pass takes a stored copy in the config class
away, and the machine's copy goes with it.

In a namespace with `caseInsensitive: true` the list compares fold(path) (§5.3) with the folded
patterns and exceptions (Go `contract.IsNeverSyncedIn`, TS `isNeverSyncedIn`), so `.ENV` is never synced there; agent
namespaces apply the list too, with no override (§4.2 step 2). The router rejects commits to these paths (`422 never_synced_path`) unless the change is a laptop
`put` with `neverSyncOverride: true` (the laptop matched its own `LocalSpace.neverSyncOverrides`, SEC-7) or a device
update of an entry that already carries `neverSyncOverride` (the update is sent with the flag set, and the stored entry
keeps it). Overrides are laptop-local: the web page cannot add them,
and other devices materialize such entries only on laptops.

**A copy is judged as its file** (D-592). A device also asks this list and the ignore files (§10.1) about the name that
a path has without a copy's mark: ` (conflict from <deviceName> <date> <time>)` (§8), or what a program adds to the
file it saves through (`.tmp`, `.tmp.<x>`, `.tmp-<x>`, `.sb-<hex>-<x>`, `___jb_tmp___` and `___jb_old___` at the end,
`.!<pid>!` at the start). For this list the mark of a backup or a duplicate counts too: `.bak`, `.backup`, `.old`,
`.orig`, `.save` and `.<number>` at the end, with or without more after a `.` or `-`; ` copy`, ` 2`, ` copy 2`,
` (2)`, ` - Copy (2)`; `_BACKUP_<n>`, `_BASE_<n>`, `_LOCAL_<n>`, `_REMOTE_<n>`. When the rules keep the file on the
device they keep the copy. When a laptop's `neverSyncOverrides` allow the file, a copy that only these marks find
carries `neverSyncOverride` like the file. The router knows the endings of `copyEnding` alone (D-561).

**Claude settings files.** A1 does not upload `.claude/settings.json` or `.claude/settings.local.json`, nor any other
file in a `.claude…` folder whose name has `settings` and `.json` in it (a copy), while it holds a secret (§14.3,
D-593): a text, a number or a list in `env` under a secret-looking name (digits under a name that ends in `tokens` are
a count), or a secret-looking text anywhere, such as a key in an approved command. The folder may be the space's own.
It reports warning `settings_contains_secret {path, keyPath}`. A file that does not parse waits too, since what it
holds cannot be told: a program is saving it (empty at first, then cut off) or it has a typo. Once it stands still for
`fileSyncDebounceMs` it is named in a warning `invalid_name {path, rule: "invalid_json"}`. Only the bytes that were
checked go up. A file that waits here is no pending upload, and no command waits for one that holds a secret (D-1178).

`.mcp.json`, the other agents' settings files that their profiles name (`opencode.json`, `opencode.jsonc`,
`.gemini/settings.json`, `.codex/config.toml`) and the git configuration (`config` and `config.worktree` in a `.git`
folder, those of its submodules and worktrees too) are scanned for §14.3, plus URL userinfo,
`Authorization`/`extraHeader` values and secret-named query parameters: a hit → warning
`project_file_contains_secret {path, keyPath}` (names only, no rewrite; the file still syncs). A place where an agent
puts in a variable or a file (`{env:NAME}`, `{file:path}`, `$NAME`, `${NAME}`) is no secret, nor is the name of a variable in
Codex's `bearer_token_env_var` and `env_http_headers`, unless its value looks like a key itself. The value that `${NAME:-value}` falls back to is one.
A secret-looking name alone says nothing in these files where the value is digits, `true` or `false`, or the place of a file (`~/…`, `./…`, `/home/…`, `C:\…`,
`${HOME}/…`), nor in Codex's `…_credentials_store` and git's `http.cookieFile` and `http.proxyAuthMethod`: these are settings. In all these files a JWT
counts like the other value prefixes of §14.3, so also in the middle of a command. A conflict copy of such a file is scanned as the file is.

**No key path has anything but plain names** (D-1706): letters, digits, `_`, `-` and `.`, and nothing that looks like a key by its value. This holds for
`settings_contains_secret` too. Another name can be an address with a password. In JSON and TOML the number of the member stands in its place
(`/mcpServers/0/env/API_KEY`). In a git configuration a section loses such a name (`[url "https://name:password@host/"]` has the key path `url.url`), and a line
without a plain name is `line 4`. A `.codex/config.toml` that does not parse is read line by line in the same way.

The warning is there for as long as the file goes along with the key: not once it is gone or ignored, or another device wrote it since.
After a start, and when a line that named a file is gone, the device names the keys again in what it sent before. `lunafold status` says one line (D-1706), after which the folder is
in sync all the same. It names the first file, and says how many more there are. The names in it are examples:

| The file | The line |
|---|---|
| an address in a `.git` | `A Git address of shop has a password in it, and it goes to all your machines. Use SSH or a credential helper instead, then change the password.` |
| anything else in a `.git` | `Git's settings of shop have a password in them, and it goes to all your machines. Use SSH or a credential helper instead, then change the password.` |
| any other | `shop/.mcp.json goes to all your machines with a key in it: GITHUB_TOKEN. Write ${GITHUB_TOKEN} there instead, so that only the name goes. Then make a new key, since older versions keep this one.` In OpenCode's settings it is `{env:GITHUB_TOKEN}`, and `API_KEY` where the key has no name of a variable. |
| Codex's settings | The same, with `Write env_vars = ["GITHUB_TOKEN"] beside command instead, so that only the name goes.` for a key in `env`. For one in `http_headers` it is `env_http_headers = { Authorization = "API_KEY" } beside url`, for a bearer token `bearer_token_env_var = "API_KEY" beside url`: Codex does not start with one of them at the other kind of server. For a key anywhere else it is `Take the key out of the file, and give it by an environment variable.` |
| more files | behind it: `The same is true of 2 more files.` |

Environment files (`.env`, `.env.*` but the three exceptions, `.dev.vars`) stay on this list. They reach a machine or
another computer of the owner only sealed for it, outside the file sync, after a yes of the owner (values.md). A `.env-*`, a `.env_*` and
a `.flaskenv` stay on their computer: values.md does not know them.

**A file that git tracks has git's text everywhere** (D-1709). When a file with a name of this list is in the index of its repository,
each device makes it from the repository, which syncs (§12, 4.). The file itself never goes up, whatever its text is. So a change that is in no
commit yet stays on its device, and `lunafold status` lists a file by name only while its text differs from that in the index there
(D-1711).

### 10.4 Protected paths (SEC-1)

**Protected** (gitignore syntax, any depth) = files that make tools run code or change agent behaviour with no owner
action: `.git/**` except `objects/**`, `lfs/objects/**`, `refs/**`, `packed-refs`, `HEAD`, `index`, `logs/**`, `ORIG_HEAD`, `FETCH_HEAD`,
`MERGE_HEAD`, and the names, ids and texts that git writes while it commits, merges, picks, reverts or rebases, and never
runs: `CHERRY_PICK_HEAD`, `REVERT_HEAD`, `REBASE_HEAD`, `AUTO_MERGE`, `MERGE_MODE`, `MERGE_MSG`, `SQUASH_MSG` and
`COMMIT_EDITMSG` (so `.git/config`, `.git/info/**` and the to-do list of a rebase, which can name programs, are protected;
`.git/hooks/` is never synced at all, §10.3);
`.claude/**` except `.claude/agent-memory/**` (project subagent memory, claude-state.md §1.5; nothing else under
`.claude/` is exempt, so a skill or agent named `memory` stays protected, sec-router F1); `.mcp.json`; the other agents'
own files in a project, `projectFiles.protect` of every profile: `.codex/**`, `.agents/**`, `.opencode/**`,
`opencode.json`, `opencode.jsonc`, `.gemini/**`; `.envrc`; `.vscode/**`; `.idea/**`; `.devcontainer/**`; `.husky/**`. The
router applies the check to commits, restores and WebDAV writes (§4.2 step 2; every entry of a
recursive change; case-insensitively in a space with `caseInsensitive: true`):

| Principal | Changes to protected paths |
|---|---|
| device (laptop or machine) | accepted |
| web session | commits only with `options.allowProtected: true` and a step-up within `stepUpMaxAgeMs` (auth.md §4.4), restores only with such a step-up; without the field → `403 protected_path`; with a stale step-up → `403 step_up_required` |
| app password (WebDAV) | `403 protected_path` (WebDAV `403` with a text body) |

(Admin tokens cannot commit at all, auth.md §12.) **`.lunafold/setup.sh` is protected at the router only** (`isProtected` in
contracts/ts): servers run it by themselves (environment.md §10.7). Go's list is without it, so no laptop holds a server's
change to it for review: nothing runs it on a laptop, and it must be on that list before anything does. **Review on
laptops**: a laptop does not materialize a remote change to
a protected path that a machine device committed; it becomes a pending review item (warning `protected_change_pending
{paths}`), and `lunafold review` shows what it changes and applies or rejects it (reject = re-commit the laptop's version with
the current version as base). **It shows** the lines from the first to the last that differ, with `-` as they are here and `+` as they
come, `reviewAroundLines` before and after, at most `reviewLinesMax` lines of `reviewLineMaxChars` characters, and how many more there are. What
a terminal would act on stands there as `\x1b`. A delete is `deleted there`, a file that is no text or over 1 MiB its size. The text comes from the hub and is checked
against the content that the change names; one that does not come says so, and the change goes on waiting. A yes is for the change that was
shown: another one by then is asked about anew. The page shows no text and names the command. **Where the machines stand on a list, the laptop applies it only with the owner's yes to exactly
this change** (trust.md §5.1, `here`); a reject needs none. The laptop's own file stays at its path meanwhile, also when its commit is what meets the
change (`409 conflict`): no conflict copy (§8.1).

**In a submodule and a linked worktree (D-1206).** The list protects all of `.git/modules/**` and `.git/worktrees/**`. For the
review on a laptop, the repository of a submodule, and what git keeps about a linked worktree, count as a `.git` of their own
once their `HEAD` is on the laptop's disk: the commits, branches, `HEAD` and `index` that a machine writes there come at once,
as in the `.git` around them. These still wait: all of one whose `HEAD` is not there, as of a submodule that a machine
fetched; what is protected in a `.git`, such as `config` and `info/**`; and each path that has one of these names anywhere:
`config`, `config.worktree`, `commondir`, `gitdir`, `info` (but for `objects/info`), `hooks`, `sequencer`, `rebase-merge`,
`rebase-apply`, `rr-cache`, or a name with a `~`. A submodule can be named `x/refs/y`, and its `config` then lies where a
branch of the submodule `x` would. So a branch such as `fix/config` waits there, and while a ref waits because of its name, all of
that repository but its objects waits with it. What the laptop commits there meanwhile goes up at once, under a kept name beside it
(§12.3, D-1205).

What came before the `HEAD` of such a repository, as on a laptop that joins after a machine's commit, waits no longer than that: once the
`HEAD` is on the disk, or with the yes to it, all that is not protected any more comes by itself. A yes to one of these is then no
error.

**A machine's delete of such a repository waits as a whole**: when its `HEAD` goes, all of it waits, its objects, branches and folders
too, with the file `.git` in the folder that leads there. It is one review item, with the path of the repository
(`proj/.git/modules/lib/sub`), and one of the worktree when that has submodules of its own. Until the answer git works in it. A yes
takes all of it away, but for work in there that the machine had not seen (§12.3). A no keeps all of it, and the laptop sends it to the
router again, so that the machine gets it back. The ordinary files of its folder go at once, as anywhere.

**A symlink inside a `.git`** that a machine wrote always waits for the review, at every path and in every repository: git makes none
there, and writes through one, into any file of that computer that the link names (D-1206).

When its folder is filled from the index (§9), a version that its disk
already has waits for nothing: the owner may have accepted it before. A delete that the laptop finds in the index after
`410 feed_expired` has no writer there, so it waits like a machine's. A machine's directory waits the same way when it
would replace a file or symlink the laptop has at that path, or at a name the laptop's disk folds the path onto; other
directories apply directly (D-113). A change from a writer that is not a device (web session, app password, the router)
waits the same way when only the laptop's disk key (§5.3) makes its path protected, as `.mcp.jſon` on APFS: the router
checked fold(path), so no step-up covered it (D-114). Reject commits only what the laptop's scans would upload;
otherwise it restores the remote version the laptop last applied (files-api.md §8.4), as when the laptop keeps its entry
local (§10.1, §10.3), and it deletes the held version when the laptop had no version of the path (it may hold the path
under another name of the space) or deleted its copy. A held entry of another kind than the one put back (a machine's
folder over the laptop's file) is deleted first; a reject the router refuses stays pending, and when the restore fails
after that delete the review stays, held as a delete, and the next reject restores (a newer held change keeps that
version to restore: the reject deletes the change, then restores). A held change older than a version applied or skipped
at its path since (a stepped-up web edit or delete) is dropped from the queue (D-125). Accept is refused (`409
conflict`, rule `name_collision`) when the disk holds the path under another name of the space, which the write would
overwrite. While the folder waits for what becomes of a lost session (§8.2), neither is taken (`409 conflict`, rule
`lease_lost`): a reject would send what the lost run wrote, and an accept would bring back a rule that the owner took
back meanwhile. The review stays, and the owner decides once the folder is looked at again. Changes from laptops, and
stepped-up web sessions' changes to paths the router protects (owner actions), apply normally on every device. The
router takes `base: {any: true}` for a protected `.git` file from every device; a conflict on one names the git
authority like any other (§12.3), and a laptop that loses there still holds a machine's version for review. Residual
risk, documented in architecture.md §2: `CLAUDE.md`, `CLAUDE.local.md`, `.claude/agent-memory/**` and the shared
`memory/**` class are not protected, so content a remote writer or a prompt-injected agent puts there can steer later
agent turns.

**A protected file on a new computer (D-879).** A computer that has no file at such a path and no record of it, while a
machine wrote the stored version, writes the newest version in the path's history that no machine wrote, and records
it as its own. A computer that was removed since still counts as one. The machine's version then waits for review, as on
the computer that had the file before, and accept and reject work as above. Where the history holds no such version, the
file is absent until the owner decides, as before. A folder of a kind that a machine replaced is treated the same way.
So `.git/config` is there, and git knows its remotes, before anybody opens the review.

**A rule that is taken back does not wait (D-906).** Two protected files hold what the owner allows an agent in a
project, at any depth: for Claude Code `.claude/settings.json` and `.claude/settings.local.json`, where it also writes
"don't ask again" for a command, on a machine as well. The adapter of an agent names them (`RuleFiles`,
app/internal/contract/deps.go). While a machine's version of one waits for review, the laptop's own edits wait behind
it, and the machine goes on by its version. So:

- **On the laptop.** Its copy goes over the machine's version when it lacks a rule that the version it had before has
  (the one it last sent, took or accepted). That is a commit of its own, whose message names that version, as in
  `permission removed, was version 123`, and the review is over. A copy that is gone has no rules, as long as the folder
  that held `.claude/` is still there and the drive that the copy was on is not away (§9). A copy that only adds
  something waits, and one that would stay on the laptop (§10.3) stays. When the machine was a moment earlier
  (`409 conflict`), its version waits for review and the laptop's file stays as it is, without a conflict copy (§8), and
  the same holds from there. An accept looks at the laptop's copy first, so it brings back no rule that was taken back a
  moment ago.
- **On the machine.** It takes a laptop's version over a machine's and looks at the first version since its own that no
  machine wrote (§7.1). When that one carries the message, the machine joins what it has with the laptop's version,
  three ways as in §14.6, with the named version as the base: what was added on the machine itself comes back. It
  commits that, and the laptops hold it for review again. Without the message, as after a reject, or when the named
  version is no longer stored, it takes the laptop's version as it is; so it does with a delete.
- **When.** The version goes the way of the space's files: behind an upload that the laptop is in the middle of, and
  behind what the machine is still fetching.
- **Beside other versions.** An older machine takes the laptop's version as it is, and its agent asks once more for what
  was allowed there. The edit of an older laptop waits behind the review.

### 10.5 Results by name (D-1380 to D-1389)

A command on another machine can name files and folders that come home although git ignores them (jobs.md §13.12). They go
through the space as pieces and entries of the index like every file, with its limits, its history and the change feed. To the scans,
the diff and the apply of a device such an entry stays what it is, a file that git ignores: it is recorded and not written, and no
edit and no delete of the file on the disk goes up. Two steps of their own do the rest.

**Which rules count for them:** all of §10.1 but step 2, the `.gitignore` files and `.git/info/exclude`. So the built-in
defaults, a line of a `.lunafoldignore`, the never-synced list and a folder that is kept on one computer stay out, on the
machine that sends and on each one that gets it. So does all that lies in a `.git`, a protected path (§10.4), a name under
which a program keeps a secret, such as `token.json` or `credentials` (data.md §2.1), a file with a key in it when only the folder around it was named (jobs.md §13.12), and a folder below a named one that is a git repository of its own. There is
no way around one of them: not `neverSyncOverrides`, and not a name.

**The machine of the job sends** them once the command has ended, and looks again until each one that can go went. A `put` of one that
git ignores carries `result: true`. One that git does not ignore goes as ever, without it, and is waited for by `endSeq` as before. A
link is sent as a link and never followed. What stands still is read and sent; while a command can still write there, that one or
another, only a file that nothing changed for `dataSettleMs` goes. The upload is one that can wait (§2.5): the last part of the room stays for code. Small
files go together in one commit, a large one alone; when a commit is refused, it is tried again by halves, so one file without room or
with a fault holds up no other. Only a refusal that lasts, such as `invalid_path`, ends a file; every other one is tried again. What is as
this device last sent it does not go again. The `base` of a `put` is the version that this device last had, and `absent` when it never had
the one of the router. So another machine's version, also one that comes between two commits of one sending, is never replaced
unseen: on the `409 conflict` it lands here first, beside the file of this device, and then this one goes, a copy that came of it too.
With signatures (§18) the same holds: a device knows every change of its feed, also of a file that git ignores only there, and to know it
is not to have had it (D-1610). What the hub shows at the place of one result holds up no other one of the same commit.

`cut: true` stands beside `result` in the `put` of a file that was written within `dataSettleMs` before the end of a command that did not end by
itself with exit code 0: it can be half of a file.

**A SQLite database** (§8.3) goes only when it is whole by itself: no filled `-wal` and no unfinished `-journal` lies beside it. That is asked
again after it was read, since another command can open it while a large result before it goes up (D-1727). Else it stays and is
named; the next program that opens and closes it puts that right. Its `-wal`, `-journal` and `-shm` never go.

**When the hub's storage went back** to a day before a result, or shows an older one, no device counts that result as there any more, nor the
folder around it. It goes again when its command, or another one that names it, sends its results; no scan sends it (D-1728). Until then it lies on
the machines that have it. A delete of its project takes along what the hub has of it. A text of a server that was taken off is no older one: a
computer keeps it first (§18.8), and nobody waits for that who has nothing to send.

**The folder around a result** can be at the hub from a server that was taken off, and no machine of the list had it by then. A folder has no text
that somebody has to see first, so the machine of the job signs it again and its results go into it (D-1728).

**The router** stores `result` and `cut` with the entry as they came. It takes them from devices only (`403 forbidden`), only as `true`, `cut`
only with `result`, not together with `neverSyncOverride` (`422 invalid_request`) nor over an entry that has that, and never carries them over
from the version before. An older version that somebody restores (files-api.md §8.4) keeps its `result`, so it comes to the disks, and
not its `cut`. Both are part of what the machine signs (trust.md §2.3): a hub that adds or takes away one of them breaks the signature.

**A device that gets such an entry lands it** when the rules above let it, also into a folder that git ignores and that is not there
yet. What else lies at its place gets the usual conflict name (§8) and stays on this device, since git ignores it: only when the new one is
on this disk whole, so the name never stands empty for a download that fails. A database takes its `-wal`, `-journal` and `-shm` along under that
name. Which name that is, is saved before: a device that was stopped between two of them gives the rest the same one at its next start, as
in §8.3 (D-1727). No start waits
for a person to put the two together (config.md §3, `conflicts`), as git ignores both. The last result
that nobody changed since is replaced, but for one that is followed by an entry with `cut`: that one gets a conflict name too, so a
whole file is not lost to half of one. A result never holds up the applied position. It waits, and is
tried again after pauses from `gitLockRetryMs` to `fullRescanIntervalS`, when somebody asks for it (config.md §3) and after a restart, while

- a command of a start runs in the project here (jobs.md §13), which could read or write it at this moment: it is asked for that before
  each file and right before its swap, and every `gitLockRetryMs`;
- this disk has no room for it, where a large one leaves `diskReservePercent` free, a program has the file or the database open, a link or a file
  stands on its way, or the disk refuses it. The warning `unsafe_path` names it with its `rule`.

**Once it landed** the device remembers its version and the file as it was then:

- an edit or a new file beside it stays on its device;
- a file that was deleted sends no delete, neither on the machine of the job nor anywhere else. A command that empties `outputs/` before
  it writes would else take the first one's results, also from a hub from which a sleeping computer has yet to get them. A device
  that gets a delete of an entry with `result` forgets the entry and keeps the file;
- a result that was deleted on a device does not come back there by itself. It comes again with the next version, and when a start on that
  device names it again (config.md §3, `check`);
- a file where the router has a folder, or a folder where it has a file, stays on its machine and is named: nothing of the router is
  deleted for a result, since a sleeping computer has yet to get it;
- when a whole project is deleted, the results that landed in it on this device go with it at the router:
  else the project would stay there for them, and come back. A project that is renamed is deleted and made anew, so
  they go then too: who has them keeps them, and a computer that has yet to get them does not. A folder inside of a project that goes on,
  such as a `checkpoints/` that a command empties or a person deletes to make room, takes none along.

So the hub keeps a result, and the room that it takes, until its project goes. An older
version of a result is released like that of every file (§7.2).

When the rules let the path in later (a changed `.gitignore`), it is an ordinary file from then on: a device that has what
landed goes on from there, and the next `put` has no `result`.

**Other versions.** A device from before this section takes such an entry as one that git ignores: it records it and writes
nothing. A router from before drops the field, and then every device does so. Nothing is lost: the file lies where it was
made (jobs.md §14.8).

## 11. Locks

### 11.1 Lock record (shared by the syncer, the web page and WebDAV)

| Field | Type | Req | Notes |
|---|---|---|---|
| `lockId` | string | yes | `lck_<ulid>` |
| `token` | string \| null | yes | `urn:uuid:<random v4 UUID>` (`crypto.randomUUID()`); null in listings for anyone but the holder (files-api.md §8.6) |
| `namespace`, `path` | string | yes | lock root |
| `depth` | `0` \| `"infinity"` | yes | infinity covers the subtree |
| `scope` | `exclusive` \| `shared` | yes | |
| `kind` | `advisory` \| `webdav` | yes | |
| `reason` | string | yes | `open_in_app`\|`uploading`\|`agent_writing`\|`user`\|`editing`\|`webdav` |
| `informational` | boolean | yes | `true` = shown, never enforced (the web editor's `editing` lock) |
| `holder` | {`kind`: `device`\|`app_password`\|`web_session`\|`admin`, `id`, `name`} | yes | |
| `owner` | string \| null | yes | WebDAV `owner` XML, raw, ≤ 4 KiB |
| `timeoutS` | integer | yes | ≤ `fileLockMaxTtlS` (advisory) / `webdavLockTimeoutMaxS` (webdav) |
| `createdAt`, `expiresAt` | integer | yes | refresh moves `expiresAt` |
| `lockNull` | boolean | yes | WebDAV LOCK on an unmapped URL (webdav.md §7.3) |
| `baseEtag` | string \| null | yes | the entry's `etag` when the lock was taken, moved to the new `etag` by each commit that changes the lock root with this lock's token in `options.lockTokens` (implied base for WebDAV PUTs, webdav.md §6; D-70); null for lock-null and directories |
| `kept` | `true` | no | the router's own answer for a folder that is kept on one computer (§11.3); in no list of locks |

### 11.2 Compatibility

Two locks **overlap** when their roots are equal or one is a depth-infinity lock on an ancestor of the other's root.
Exclusive overlaps nothing; shared overlaps only shared; informational locks overlap nothing. Acquiring an overlapping
incompatible lock → `423 locked` with the existing lock. Expired locks are ignored and removed by the alarm.

### 11.3 Enforcement in commits

A changed path P (every path of a recursive op, both `from` and `to` of moves) is blocked when an enforced lock L covers P
(L root = P, L depth-infinity on an ancestor of P, or for recursive ops L root inside P's subtree) and none of: the
committing principal is L's holder **and** is a device or web session; `L.token` ∈ `options.lockTokens`; `options.force`.
WebDAV principals must always submit the token. Blocked → `423 locked {path, lock}`. The syncer keeps a blocked change
pending, retries after `lock.changed` or expiry, and makes a conflict copy if the path changed meanwhile. A WebDAV lock
blocks **device** commits on a path for at most `webdavLockBlockMaxS` per (app password, path, UTC day), counted from
the first of these that day: that principal's WebDAV lock on that path is acquired or refreshed, or it blocks a device
commit (later refreshes and re-locks do not restart it, and a lock kept across UTC midnight starts a new window); after that
device commits proceed and the WebDAV holder's later PUT gets the implied-base conflict copy (SEC-15). Among WebDAV
clients and web sessions the lock stays enforced until it expires. Deleting an app password or a device deletes its
locks and lock-null records in the same transaction (CR-25, SEC-15).

Lock reason `agent_writing` and holder kind `admin` are reserved: no v1 component sends them (IM-19); readers accept
them.

**The router's own lock** (D-1039). Every changed path at or below a closed folder (keep-here.md §5), and every recursive op
that has one inside its subtree, is blocked for every principal: neither the holder, a token nor `options.force` opens it.
The answer is `423 locked {path, lock}` with a lock made from the row of the folder: `path` = the closed folder, `depth`
`infinity`, `scope` `exclusive`, `kind` `advisory`, `reason` `user`, `informational` `false`, `holder` = the computer that keeps
it, `lockId` `lck_` with the ULID of the row's id, `timeoutS` `fileLockMaxTtlS`, `expiresAt` a day ahead, `token`, `owner` and
`baseEtag` `null`, `lockNull` `false`, and `kept: true`. It is no lock of the table: no route lists, refreshes or deletes it. A
device keeps such a change back and sends the rest of the commit, and it makes no conflict copy of it. When the folder
opens, `lock.changed` goes out for its path with `lock` `null`, right after the new list of closed folders, so that a device
that met the lock does not wait for `expiresAt`. None goes out when a folder closes.

## 12. `.git` handling

1. `.git/` directories (and nested repositories' `.git/`) are synced, except `*.lock`, `gc.pid`, `objects/pack/tmp_*`,
   `objects/incoming-*`, `objects/*/tmp_obj_*`, `fsmonitor--daemon/`, `fsmonitor--daemon.ipc`, `hooks/` (SEC-1) and
   `lunafold-conflicts/`. Nor do the short-lived files that git and other tools make there: `objects/tmp_objdir-*`,
   `worktrees/*/index.t3-refresh`, `t3-checkpoint-index*` and `.paseo-watcher-canary-*` (D-1078). A pack that still has
   git's working name, `objects/pack/.tmp-<pid>-pack-<hash>.*`, syncs: git reads it like any other, deletes the loose
   objects that are in it, and can leave it under that name for good. A folder `*.lock` below `modules/` is no lock but
   the repository of a submodule with that name, and syncs (D-1204). Git's own list of its packs,
   `objects/pack/multi-pack-index*`, does not sync: a list that names a pack which another device deleted hides objects
   that are there. Before a device deletes a pack because another one did, it removes its own list, and git makes a new
   one. What is said here of `gc.pid` and of names below `objects/` holds in the repository of a submodule too (3.).
   Contents are never tokenized. A `.git` **file** (worktree or submodule pointer) syncs as a normal file; its absolute
   `gitdir:` path works only in `mirror` path mode (documented limitation). A device materializes a `.git` file only when
   its `gitdir:` resolves inside a synced space on that device; otherwise it skips it with warning `gitdir_outside_space
   {path}` (SEC-9). On a PC the values of `core.filemode`, `core.symlinks` and `core.ignorecase` in a git `config`, that
   of a submodule too, are the PC's own and are not sent, and a `config` that sets neither `core.autocrlf` nor a
   `core.eol` other than `lf` gets `core.autocrlf=input` there (D-859). The PC keeps the stored file's three values in its
   record of that file and puts them back into what it sends; before its file takes the place of a stored version that it
   has not seen, as at the first link of a folder that is in the hub already, it reads them from that version (D-868).
   When the folder of the repository is moved, they go along (D-996).

   **What git keeps about a linked worktree goes only where the files of the worktree go** (D-1070). That is its entry,
   `.git/worktrees/<name>/`. The file `gitdir` in it says where the worktree is, as an absolute path or relative to the
   entry. When that is outside the synced spaces of the device, or in a folder that a rule leaves out (§10.1), the entry
   stays on that device: nothing of it is sent, no other device can delete it, and two with the same name on two devices
   are two. The branch and the commits sync as ever. An entry that does not say yet where its worktree is, because git is
   just making it, is not sent before it does. A second worktree with the name of one that the router has from another
   device stays on its device too. An entry from another device whose worktree is in no synced space here, or whose name
   another worktree here has, is recorded and not written, without a warning, and never deleted at the router for that.
   Which folders a rule leaves out is asked with the rules for what comes to this device (§10.1). While a rule file
   waits here, nothing new is sent from its folder, but what comes is written (D-1368).
   What is only recorded goes with what this device deletes: the entry with its repository, also when another clone took
   that place, and the `.git` file with the folder around it. Not so an entry that the device has just asked back, for work in
   it that the delete had not seen (3.): all of it is on its way here, and half of one is a `HEAD` without its branch. One
   more entry stays: that of a worktree without a branch whose commit has its name (item 3) in another repository here,
   since the project was renamed or copied and that name goes with the entry. A worktree in a folder that syncs, such as
   `.claude/worktrees/`, syncs with its entry like any other folder of the project. A `gitdir` that another device wrote
   is only compared with the folders here, never looked up on the disk, and one longer than four times `pathMaxBytes` says
   nothing. The worktrees of a submodule (`.git/modules/.../worktrees/`), of a repository without a `.git` folder and of
   one in git's reftable format sync like every other file.
2. Remote `.git` changes are applied only while no `index.lock` exists in that `.git` (re-check every `gitLockRetryMs`,
   report `git_locked` after `gitLockMaxWaitMs`; during a handoff flush A2 waits at most `handoffSyncStallMs`, then
   releases without the git state and reports `git_locked`), in this order: `objects/**`, then `packed-refs`, `refs/**`,
   `HEAD` and other top-level files, then `index` last. Writers commit in the same order across commits (objects
   commits before ref commits), and what git deleted below `objects/` in a commit after all of that: `git gc` puts the
   objects into a pack, which must be on every device before they go (D-400). Receivers delete below `objects/` last
   too, and the `index` of a linked worktree comes last there as well, although it goes up with the refs: the `HEAD` and the `gitdir` beside it say whose
   files it names (4., D-1739). A ref or a detached `HEAD` waits when git made its commit, or any pack, after the device had looked at the objects,
   until both are at the router, for at most `gitLockMaxWaitMs`, and no object of that repository is deleted at the
   router before (D-1481). A ref or a detached `HEAD` whose commit is neither on this disk nor at the router, at two looks
   `gitLockRetryMs` apart, does not go up: `invalid_name {path, rule: commit_missing}` names it, and each later look at it
   asks again (D-1623). What git keeps about a linked worktree (`worktrees/<name>/`) goes in the commit of the refs, and so do the log of the
   stash (3., D-1655) and the delete of a ref, unless something new is in its folder. So a device sees in one step that a branch moved and in
   which worktree (D-1071). The objects, refs, `HEAD` and `index` in the repository of a submodule (3.) go in that
   order too, its refs, `HEAD` and `packed-refs` change only under git's locks, and while it has an `index.lock` its
   changes wait, in both directions, like those of the `.git` around it (D-1204). What git keeps about a linked worktree waits for the
   `index.lock` in its entry in the same way. Of a
   deleted repository, writers delete `HEAD` and `config` after the rest that lies beside them: a branch that the
   router has without them is work that the delete had not seen (3., D-1133). Receivers defer a ref or `index` change
   until the objects it names exist locally (CR-13), for at most `gitLockMaxWaitMs`. Where the router has objects of
   the repository that are not here, such as right after `rm -rf .git`, a ref, a `HEAD`, a log or an `index` waits as
   long for all it leads to, also for the commits before the one it names (D-1175). The line of
   `packed-refs` for a ref that has a file of its own here counts for nothing: git does not read it. A device replaces
   or removes a ref, `HEAD` or `packed-refs` only while it holds git's own lock on that file (`<file>.lock`, taken for
   the instant of the check and the write), so that no commit of git's lands between the two (D-400). When git has the
   lock, the change waits like one whose write failed (§8.1). After the fifth try it is reported with rule
   `git_locked`, whose text names the lock file, and AppliedSeq moves past it: a git that was killed leaves its lock
   behind.
   A lock that the device takes says so from its first moment (D-709): it holds `lunafold <pid> <start of that
   process>`, is written under a temp name and gets git's name with `linkat`, so an empty one is never the device's. On
   a disk without hard links it is made in its place and written at once. A device removes a lock with these words when
   that process does not run any more: when it meets one, and with the first full scan after its start, since the
   owner's own git waits for it too. Any other lock stays, an empty one as well, whatever its age. Windows removes the
   lock of a process that ended by itself (D-424).
   Objects travel before the branch that names them, and git deletes an object that nothing names (`git gc
   --prune=now`, or an old one). So an object gets the time of its arrival on a device. A loose one that git deletes
   there, while another device wrote it and no pack there has it, is no delete: the device fetches it again. Nor is it one
   when git on a server removes the notes of a worktree (`worktrees/<name>` in a repository, a submodule's too) whose folder
   is not among the server's projects (server-projects.md §5). While a repository has such notes, the same holds there for
   every pack and every loose object that another device made (§4.1), also when a pack of this server has it, and for a
   pack of this server that such a worktree still needs. On a PC, git does not know a branch or a tag whose name Windows
   refuses (§8.1). While the repository has one, the same holds there for a loose object that the PC itself wrote and for a
   pack of another device (D-996).
   **An object goes only where nothing leads to it** (D-1175). git deletes what nothing names on its own computer, and
   who begins a repository anew (`rm -rf .git`, `git init`) deletes all that the one before had. Neither knows of a
   commit that another computer made meanwhile, and that commit needs the ones before it. So a device looks for itself,
   as `git gc` does: from the refs, every `HEAD`, a merge or a rebase that is open, the logs and the indexes, those of
   linked worktrees too, through the commits and their trees. The repository of a submodule (3.) is one of its own in
   this. A device looks only when something would go that no pack that stays has, or when git here
   deleted a pack, of which nobody knows any more what it had. It reads the files of the refs before
   `packed-refs`, and the loose objects before the packs: a `git gc` moves them that way round, and what it moves under the look
   is in one of the two (D-1668).
   - **Of what another device deleted**, a loose object or a pack stays when something here leads to it, and this device
     sends it again. All of them stay when that cannot be read, or when a commit or a tree that a ref leads to is not here
     and the repository is no partial clone. When a ref, a log or an index moved while the device looked, it looks again, and
     while git never rests the deletes wait. While another change of a ref, a log or an index in that
     repository waits or is not settled (3.), only what a ref leads to is sure to stay, at once, and the rest waits. A
     file beside a pack, such as the `.keep` of a `git fetch`, goes alone. For a pack that the disk does not let go,
     the device does not look again before something else names commits there.
   - **What git deleted here** is looked at once, right before the router would lose it: these deletes are the last
     commits of a round, and before each of them the device reads what is new at the router. They go out when nothing
     leads there, neither here nor in a ref, a log or an index of another device that still waits here, also for the
     owner's yes (§10.4). All of them come back when something does. They wait while it cannot be known: an `index.lock`
     is there, a change of this device's own refs in that repository did not go out, or an object that leads on is not
     here yet. An object that another device deleted meanwhile is not waited for (D-1483),
     nor is a pack whose file is here and whose list (`.idx`) is neither here nor at the router: nobody knows what is in
     it, as with a pack that git deleted (D-1624).
   - Nothing comes back, this and the loose objects of other devices above, before a second look `gitLockRetryMs` later
     finds no more of them gone: `rm -rf .git` takes away the objects one by one, with the branches still there.
   - The file `shallow` says where a history ends, after `git clone --depth`. When one of another device arrives, this
     device takes out each commit behind which it has all of the history, and sends the result: else the history would
     end there on every device. A line of its own stays when a commit behind it was never here.
   - A file of git's that git wrote again with the same bytes, as `git gc` does with a log, counts as unchanged for a
     delete. Not looked at are a repository in git's reftable format and what is staged in one with SHA-256.
3. **Conflicts inside `.git` make no conflict copies: one side wins as a whole, and no branch is lost** (D-400). The
   router names one **git authority** per repository (CR-13, replacing IM-3's device-side rule): the device whose
   lease of a session with a cwd inside that worktree was granted last; with no such lease ever granted, the primary
   laptop. A `409 conflict` names the authority for a device's change of a `.git/**` path, objects apart
   (`conflicts[].authorityDeviceId`):
   - **The authority** keeps the stored value (below) and sends its own version again with the stored `version` as
     `base`, both in one commit. A commit that came in between conflicts again and is kept too. When there is no
     authority, the router names the device that asks.
   - **Any other device** keeps its own value, commits it, takes the stored version and puts it in place of its own. A
     value that changed once more before that (git's lock can make it wait) is kept as well, right before it is
     replaced.
   - **A stored version that the device wrote itself**, a commit whose answer it never got, is no conflict: any device
     sends its newer version with that `version` as `base` and keeps nothing. When another device has built on it
     since, the device finds its own version in the feed and takes the newer one. git's log of the branch
     (`logs/refs/heads/<branch>`) can say that the branch never had that commit here. Then a computer with the same
     device id wrote it, a copy of this one or this one before it was put back from a backup, and the device keeps it
     before it replaces it, as the authority does.
   - **An index goes with what is checked out.** When a device moved `HEAD`, or the branch that `HEAD` names, after the
     index that both sides had, its index wins, whoever the authority is (the later of the two moves counts, and when both
     sides moved the same one, the index of the one whose move won): beside the other index, the next commit would take out
     again what that device committed. A move counts wherever it stands: in its file, in `packed-refs` alone, or still on its
     way to this disk. A device whose `HEAD` or branch lost gives up its index too, also when that one met no other. And an
     index that lost here and was not replaced yet is asked about again when somebody committed here meanwhile (D-1479). When both had
     no index in common, as after the same rename or the same clone on both, the index of the one whose `HEAD` or branch
     stays wins. The authority decides when neither was moved. What the other side had only staged is not staged any
     more; the files are there.

   **Every ref travels as its own file**, so that the base check sees each move:
   - A ref whose file git only moved into `packed-refs` (`git gc`, `git pack-refs`) is not deleted. A device infers no
     delete for it, nor for the folders git removed with the file: the entry stays on the router and on the other
     devices.
   - A ref whose new commit stands in `packed-refs` alone, because git packed it before a scan saw it, gets its file
     back before the device commits, and before another device's version of that ref or of `packed-refs` is written.
     `refs/remotes/**` does not. From the first `packed-refs` of a repository only branches, the stash and refs that had
     a file get one: the tags of a clone travel in `packed-refs`. The same holds for a repository that is new to the
     router, whose branch may meet one of another device (D-1175), and for the first `packed-refs` that a device has at a
     path where the router has one already (D-1203).
   - A `packed-refs` never goes up before such a ref. When git packed it once more since the scan, so that its file is gone
     again and does not go up, the `packed-refs` waits for the next look, which gives the file back (D-1480). It also waits
     while that file is there, names the same commit and did not go up yet, since git can delete it at any moment. A ref
     that does not go up (`invalid_name`) holds up nothing (D-1622).
   - A ref gets its file only from the `packed-refs` that is there in that moment, asked under git's lock of the ref. A
     `packed-refs` that git wrote again before the device made its record of the one before says nothing about what the
     two agreed on: the record keeps the refs of the record before, or none (D-1622).
   - When the file of a ref is gone, and a `packed-refs` that came from another device names an older commit for it than
     the router has, that is no move of git's here. The file comes back (D-1175).
   - So two versions of `packed-refs` hold no commit that has no file. The stored one stays, whoever the authority is, also
     when the device knows of it but never had it on its disk: it takes that one before it sends its own (D-1203).
     Before it takes the place of the device's own, each ref gets its file back that git here would then show at
     another commit, or not at all. While such a ref still has a file that git here can be about to delete, since it
     packed the ref less than `gitLockRetryMs` ago, the stored one waits as for git's lock (D-1201). A tag, a note or
     another ref that is no branch and that both devices made since stays as the router has it, and the one here is kept
     (D-1203): with a file it would hide the other one everywhere. A `packed-refs` that another device deleted goes the
     same way as one that is replaced by an empty one (D-1622).
   - Of two refs whose names differ only in capitals (§5.3) the router takes one. The other one, its log and a folder of
     such a name stay as git has them, and do not go up as long as the first is there. `invalid_name {path, rule:
     case_conflict, existing}` names it once, by its ref. It holds up no `packed-refs`, in which its commit reaches the other
     devices when git packs it (D-1621). On a disk that takes the two names for one no git can have both, so none packs them
     for the others. There each commit gets a ref of its own beside them, `<branch>-from-<device>-<id>` as in a conflict:
     the device that is refused makes one for the commit of its own ref, also for each later one, and a device whose ref has
     the place of the one that comes makes one for that commit, unless its own ref comes from there. No branch is renamed,
     and a `packed-refs` with the name of a ref whose place another one has waits for nothing (D-1567).

   **Settled without the authority:**
   - A ref that one side deleted and the other moved stays, with that commit. git has no branch `fix` beside
     `fix/login`: when two devices make them at once, the folder stays and the single branch is kept beside it.
   - **A repository that another device deleted or moved stays as a whole when a branch moved in it meanwhile, and goes
     as a whole when none did** (D-1133). It is deleted when its `HEAD` or its `config` is: git deletes neither. A
     branch moved when a file that names commits (a ref, `HEAD`, `packed-refs` or a log of theirs, also one of a linked
     worktree or of a submodule in that `.git`) is another one here than this device synced last, or when the router
     still has one that the delete had not seen (§4.1). An index counts like them while something is staged in it, since
     `git add` and `git commit` are two steps, or when it cannot be read. Git says so itself: its extension `TREE` has
     the id of the whole tree only when nothing is staged, also after a `git status` wrote the index anew.
     - It stays: the device keeps all of that `.git` and sends it again, unchanged files too. It looks once more before
       each step of 2., since somebody can commit while the files of the new name arrive. Nor does a later delete count
       of what the router had in that `.git` by then: its objects go in a later commit (2.), and a lid can close
       between the two. This is saved with the device's records.
     - It goes: `HEAD` first, since git makes no commit without one, and a commit whose branch is gone already would
       have no history. In a submodule the `HEAD` goes right after the branches: with their folder gone git finds no
       repository there. What git wrote in it meanwhile goes too, as far as the router has it, and so does the index: on
       another device it would wait for objects that are gone.
     - The device that deleted or moved it can hear of the other one's change before its own delete went out. When a
       branch moved, all of that `.git` comes back there. Any other change goes with the delete.
     - The same holds for each part of a `.git` that has a `HEAD` of its own, also when the `.git` around it is another
       one by now (D-1175): the repository of a submodule (`modules/<name>`), what git keeps about a linked worktree
       (`worktrees/<name>`), and the repository of a submodule in that one (`worktrees/<name>/modules/<name>`, D-1202). When
       another repository came to this place, what git keeps about a worktree also stays while the worktree is on
       this disk, with the branch it stands on or the ref of its commit (D-1072): nobody removed that worktree. The
       router tells the two apart: with another repository the `.git` folder has a new version (§4.1).
     - **The folder of that work finds it again** (D-1208). A submodule and a linked worktree have a file `.git` in their folder,
       and it goes with that folder like every other file. Without it nobody finds the repository that stayed, and `git worktree
       prune` deletes it. So another device's delete of that file does not count while the submodule or the worktree stays because of
       work in it. The same holds when only the folder was deleted, and the repository has a commit, or something staged, which that
       device had not seen. A device where the file is missing by then, and the one to which the repository comes back, writes it
       again, with a relative path, as git does for a submodule. Where it belongs says the file `gitdir` of the entry, or
       `core.worktree` in the `config` of the submodule. Nothing is written at a path that is outside the linked folder, is left out
       by a rule or has something else on it. The other files stay deleted: `git status` names them, and `git restore` brings them
       back. The device that keeps the repository, or has it back, reports `delete_kept` with the path of the folder, `kept` with its
       file `.git`, `count` 1 and reason `newer`; the message says what happened and how the files come back.
   - git never moves a branch that a rebase holds (`rebase-merge/head-name`, `rebase-apply/head-name`), and `git rebase
     --abort` sets it back. So while a rebase that a device started holds a branch, the device does not take another
     device's move of it. The rebase may have ended elsewhere: its files are gone with that device's next commit, so
     the move waits like a change whose write failed (§8.1). At the fifth try the other device's commit is kept beside
     the branch, and the value here goes up.

   **Kept** is the commit that the losing side's branch names. It becomes a branch beside the first,
   `refs/heads/<branch>-from-<deviceName>-<commit>`. The commit of a detached `HEAD`, a linked worktree's too, becomes
   `refs/heads/detached-from-<deviceName>-<commit>`, unless a ref of the repository names it already. `deviceName` is
   the device that wrote the value, reduced as in §8 with `-` for a space. `<commit>` is the first 8 hex digits of the
   id, or all of them when that name holds another commit. So both sides, and a repeat, write the same file. Nothing
   is kept when both sides have the same commit, nor for the commit that the branch had when this device last synced
   it, nor for a stored commit from which the authority's branch went on here, as the log of the branch says without a
   gap and without a step that may drop commits (an amend of that commit, a reset, a rebase): `git pull` brought it
   from another repository before the sync did. A kept branch is committed as a new file with `conflictOf`, reaches
   every device (the router sends `files.conflict`), and raises warning `conflict_branch`, whose text names both
   branches and which goes with the branch. The owner merges and deletes it like any branch.

   **All of 3. holds for the repository of a submodule too** (D-1186): `.git/modules/<name>`, and in a linked worktree,
   which has its own, `.git/worktrees/<name>/modules/<name>` (D-1202). A commit that is kept lies in that repository, a file that is put
   aside in the `lunafold-conflicts/` of the `.git` around it, and the text of the warning names the submodule, and the
   worktree when it is in one. Its `packed-refs` counts as that of any repository: each ref that moved travels as its own
   file (D-1203). Its empty refs, its rebases and its index follow the same rules (D-1204). Only the linked worktrees of a
   submodule are left out (1.). Where a machine's change in there waits for the owner's yes (§10.4), the device keeps the
   entries of its own stash before the yes puts it in place, and puts an index aside that holds something staged, as when
   they lose (D-1205).

   **A worktree whose branch another device takes** (D-1071). git has a branch checked out in one place only, but it
   does not see the worktrees of another device. So before another device's change moves or deletes a branch, or the
   main folder comes to stand on it because somebody opened it elsewhere, a linked worktree here whose `HEAD` names that
   branch goes on at its own commit, on a new branch: `refs/heads/<branch>-from-<deviceName>-<commit>`, named as in
   "Kept", with this device. A name is taken when that branch has another commit or a `HEAD` here stands on it: then all
   digits of the commit stand in it, then also `-2`, `-3`. The files of the worktree and its index stay as they are. The
   branch and `HEAD` are written under git's own locks, and only while the old branch still names the commit that was
   read. While the worktree has an `index.lock`, the change waits like one whose write failed (§8.1), rule `git_locked`.
   A merge or a cherry-pick that is open there goes on, on the new branch. The device warns `conflict_branch` with the
   name of the `worktree`, until the worktree is gone or on another branch, or the branch is gone. This holds for every
   linked worktree of the repository on this device, inside the space too, and for a branch that stands in `packed-refs`
   alone. A worktree whose folder somebody deleted does not count, unless it is locked: the folder around it is there,
   and with a drive that is away that one is gone too. One case is left out: somebody did it in this very worktree, on a
   device where it has the same path. The router tells: the entry is gone there, or its `HEAD` there is another one, or
   the device that changed the branch has also written the `HEAD`, the `index` or the `logs/HEAD` of the entry, since
   git there lets nobody else move the branch of a worktree. Then the worktree stays on its branch.

   **When somebody opens the branch in the main folder while the worktree goes on** (D-1071), a commit there that the
   router does not have yet goes on with the new branch only, and the old branch goes back to the router's commit, both
   in one step. Before a device sends a move of a branch that a linked worktree here is on, it asks the router for the
   `HEAD` of the repository. When another device brought that `HEAD` to the branch, and it is not here yet or the main
   folder here is on the branch too (a rebase in the worktree ended meanwhile), the worktree gets its new branch first,
   and the old one does not move. While the router does not answer, git is at work in the worktree, or the router's
   commit is not here yet, the move waits, for at most `gitLockMaxWaitMs`. A device keeps the branch that its own main
   folder is on when the writer of a move or of a delete could not know that: its `HEAD` has a later version than the
   change, or it is not sent yet and the router's names another branch. The other commit stays beside it, as during a
   rebase, and in a conflict too, whoever the authority is. When git goes to a branch in the very moment in which it
   moves, the device sees that at its next look by the worktree's own `logs/HEAD`, and the worktree gets a new branch at
   the commit that its files are of. A commit that somebody makes there during that look is no such move: the device
   reads the branch before the log, and writes only while the branch still names what it read.

   **A worktree without a branch** (D-1072), as some tools make them, has a commit that no other device can name: the
   next `git gc` elsewhere would delete it for all. While it is there and has no branch, its device keeps the ref
   `refs/lunafold/worktrees/<deviceId>/<name>` at its commit. The ref syncs, and `git branch` does not list it. It goes
   when the worktree goes or gets a branch, from `packed-refs` too. A commit gets its ref only once a look of the device
   has seen its objects, so the ref never goes up before them. A worktree's name that git refuses for a ref, or §5 or
   Windows (§8.1) for a path, becomes `worktree-` with 12 hex digits of its SHA-256: with a ref that git refuses, `git
   gc` fails on every device. The ref follows its worktree, so it does not count as a name when the commit of a detached
   `HEAD` loses ("Kept"). When the repository was renamed elsewhere it stays until the entry has gone along (D-1073).

   **Nothing of this is written into a repository that another device deleted** (D-1073), or deleted and cloned again.
   Before the new branch, the device asks the router for the entry of the `.git` folder. When there is none, it writes
   nothing, and the change goes on. When it has another version than the one recorded here, the change waits until the
   device has read the feed to there: a commit inside `.git` never gives that folder a new version, a new folder does
   (§4.1). A branch or a ref of these two kinds is written only where `.git/HEAD` is a file and the repository has the
   commit, never for a branch whose version is older than that of the `.git` folder, and never within `gitLockMaxWaitMs`
   after a new `.git` folder came to the place of another one. Only what is there stays (D-1175): the branch on which a
   worktree on this disk stands, or the ref of its commit, with all commits before it, goes up into the new clone, and
   the worktree goes on. When the repository was renamed or moved on another device,
   the entries that stayed here go along, to the repository here that has the commits of the worktree and its branch, of
   several to the one that came last, and `git worktree repair` connects them again. An entry whose commits are neither
   in a new clone in that place nor in another repository here goes to `.git/lunafold-conflicts/`, where git does not
   look: beside it `git fetch` would fail. The files of a worktree always stay as they are.

   **Other refs and files.** Tags, `refs/stash` and other refs are kept on either side too, but under
   `refs/lunafold/conflicts/<deviceName>/<UTC YYYYMMDDTHHMMSSZ>/<refname>` (full refname, e.g. `refs/tags/v1`; the time
   is when that device moved the ref, with `-<commit id>` behind it when that name holds another commit, D-1484),
   which `git branch` does not list. A name that only `packed-refs` has is taken as well, since a file with that name
   would hide its commit from git (D-1654). `refs/remotes/**` is not kept: it copies another repository's branches, and
   the next fetch writes it again. Other files of a device that is not the authority go to
   `.git/lunafold-conflicts/<UTC>/<path inside .git>` (never synced, pruned after `historyRetentionDays`).
   An index goes there also when it lost nothing, but another device's takes its place and lacks an entry of it while
   something is staged in it: a text that was staged can be in no commit and in no file any more (D-1207).

   **The stash is two files** (D-1654, D-1655). `refs/stash` names its newest entry, and the log `logs/refs/stash` lists all
   of them: that list is what `git stash list` shows. Each of the two can have another winner. So every entry of the log
   that loses is kept when the other log lacks it, the newest one too, as
   `refs/lunafold/conflicts/<deviceName>/<time>/refs/stash-<first 8 digits of its commit>`. An entry that has such a ref
   here already gets no second one. The log goes up and lands right before its ref, and git and the devices delete it
   before the ref: whoever has the ref alone begins a new list, and it can stay alone when each of two devices took out the
   entries that the other one left. Of a log alone git shows nothing. That can stay when one
   device takes out an entry while another one deletes the whole stash. So when the ref is missing for `gitLockRetryMs`,
   is not on its way, and the commit of the newest entry is here, the device writes the ref again, with that entry, and
   it syncs like every ref.

   **A merge goes with its index.** In `MERGE_HEAD`, `MERGE_MSG`, `MERGE_MODE`, `MERGE_RR`, `AUTO_MERGE`, `SQUASH_MSG`,
   `CHERRY_PICK_HEAD`, `REVERT_HEAD` and `sequencer/` git notes a merge, a cherry-pick or a revert that waits for its
   commit. Beside another index the next commit would count the merge as done and have none of its files. So those that
   came after the index both sides had lose with the index: the device whose index loses puts its own aside and deletes
   them, and the device whose index wins deletes the other one's in the commit that replaces the index. The branch that
   was being merged is still there.

   **A repository whose disk went back** (§9). In a first copy, and in a folder that is filled again, a file inside
   `.git` may be only an earlier state of the router's. A ref, a `HEAD` or an index is one when all of git's log here
   (`logs/<ref>`, `logs/HEAD`) is the beginning of the router's, and the ref or `HEAD` names a branch or a commit of
   that log. So is such a log itself, a file without text, and an object that is shorter than the router's. The router's
   version takes its place, whoever the authority is, and nothing is kept. And a `HEAD`, a ref, an index, `packed-refs`
   or `config` without text never goes up: git leaves none, a power cut does. The router's version comes back.

   **A router from before D-400** names no authority. The device then commits its version again with `base: {any:
   true}`, which the router takes from the authority only: any other device gets `409 not_git_authority {path,
   authorityDeviceId}` and goes on as above. What an authority replaces that way is not kept.

   Objects are content-addressed and never conflict: loose objects and
   `objects/pack/pack-<hash>.*` (their bytes may differ by zlib level, the object is the same); other `objects/**`
   files (`info/`, `commit-graph`) follow the authority rule. CR-16 does not apply inside `.git`: a
   put blocked by another principal's lock stays pending, is listed by `Syncer.PendingPaths`, and is committed after
   `lock.changed`. The device checks the objects named by refs and the index only in SHA-1 repositories.
4. **A file that git tracks under a never-synced name comes from the repository** (D-1709, D-1710). A committed `.npmrc` or `debug.keystore` does
   not sync (§10.3), and the index that names it does: without this rule git says on every other device that it was deleted, and
   `git commit -a` there takes it out for everybody. So before a device lets another `index` land, also the first one, it compares
   it with the one in its place and does for these names what git does in a checkout:

   | The name is | What the device does |
   |---|---|
   | in the new index with a text that the old one does not have for it, or there is no old one | writes it when nothing is at its place, or when what is there is exactly the text of the old index |
   | in the old index alone | deletes it when it is exactly the text of the old index and a commit took it out of git, as below |
   | in both with one text | nothing, also when the file is missing |

   `git worktree move` changes no index. So a device that learns the new folder of a linked worktree looks at the index of that worktree once more, as
   if there were no old one, and writes what is missing in the new folder (D-1739). It looks the same way when the `gitdir`, the `HEAD` of a worktree or the
   `.git` in its folder lands for the first time and the index is here already: those of a server wait for the person's yes, and a pull can end in between.

   Every other file is the device's own: it is not touched, and nothing is said. Where the old index has a merge that is not finished, the text of
   each of its sides counts as the old one. On Windows the ends of the lines may differ from git's text. A copy of each text that goes is
   put into `kept/files/` first (config.md §2): git can have it in no commit, such as after `git add` alone.

   **A file that somebody took out of git and keeps stays on the other devices too.** So one that the new index leaves out goes only when all
   of this is so. Else it stays, as a file that git does not track:

   - No rule file here names it, such as `.gitignore` or `.git/info/exclude`. So nobody adds it again by mistake.
   - The new index says that nothing is staged: it has the id of the whole tree, as after a commit or a checkout. After `git rm` or
     `git rm --cached` the file waits for the index of the commit, since the line in `.gitignore` often comes only then. The device knows that
     in memory alone.
   - A commit that a ref here leads to has the text. After `git reset HEAD~1`, `git commit --amend` or `git add` and `git reset` none has it.
   - On a computer it is no environment file (values.md §1). There such a file never goes this way. On a server it goes also when git ignores it:
     an old one that stays would count as the server's own values, before those of the owner (values.md §6.2).

   - Only ordinary files count, not a link or a submodule, and only entries without a mark: no merge, `skip-worktree`, `assume-unchanged` or
     `git add -N`. A rule that keeps the file away for another reason counts as ever: `.lunafoldignore`, a kept folder, what Lunafold
     leaves out by itself. A `.gitignore` does not, since git tracks the file. What git never writes into an index counts for nothing: a path in a
     `.git`, the mark of a kept folder anywhere in it (keep-here.md §3), and a file of a repository inside this one.
   - The text is compared with its object's name before it is written, and it is written like every file that arrives (§8.1). The files come
     first and the index after them. A device that is stopped in between does the same at the next try. A git command that had read the
     older index can put its own over the new one: then what the device wrote becomes what the index there says.
   - A new file gets the time that the index has for it, which is the file's own where somebody gave it to git. One that takes the place of
     another gets the present time (§5.4), but for an environment file: once git lets go of it, the newest one goes to the servers
     (values.md §4.4), and git's must not look newer than it is.
   - No server puts another text in the place of an environment file on a computer: an index that a server wrote makes one there only where
     none is.
   - A file that the device cannot or may not make this way is left to git, and the index lands. It is named under `unsafe_path` with the rule
     `only_git` until git has brought it: that environment file, a protected path (§10.4), a pointer of Git LFS, a file that a filter of git writes, such as git-crypt's, an object that is not here,
     and what the disk refuses. A full disk lets the index wait. So does another error, such as a file that a program has open on Windows, for a few tries.
   - An index that the device cannot read for certain changes no file, such as a split one. A linked worktree and a submodule count like any
     repository where their folder is certain (1., 3.), and one with `core.worktree` does not.

   **Known and left in this version.** No file of the working folder goes in any of these:
   - **A repository that is begun anew** (`rm -rf .git`, `git init`) while others commit in it. When several machines do that within a second or two, and more rarely when one does, a
     commit can be missing in the history of a branch, or on one machine alone, and git says `bad object` there. Or the machines do not come to rest in that repository.
     A branch that comes lands when its newest commit is here, not only when its whole history is.
   - **A `git commit` in the very milliseconds in which another device's index is written** (D-1479): `git status` shows the files of that commit as taken out, and the next commit would
     undo it. `git reset` puts it right.
   - **A `git commit -a` where a branch has landed and its index has not,** since the line broke between the two: that commit takes the new files of the other device out of the branch. They stay on
     each disk, and `git add` puts them in again.
   - **A worktree that moves away while another one comes to its place,** both in one round: the file `.git` there can get a conflict copy (§8).

## 13. Agent-state namespace (`agt_claude`)

### 13.1 Sync classes

| Class | Direction | Fencing | Deletes propagate | Conflicts |
|---|---|---|---|---|
| `session` | two-way | lease epoch (§13.4) | only by `DELETE`-style router commits (none in v1) | conflict branches (§13.4) |
| `shared` | two-way | CAS | only for `memory/**` and `agent-memory/**` | conflict copies (§8) |
| `config` | between laptops, and laptops → cloud → machines | laptops only (machines get `403 forbidden`), CAS; the lists of one laptop only by that one (§13.7) | of what the laptop had itself (§13.7) | merged by parts; the stored value stays, and the other is kept (§13.7) |
| `conflicts` | write-only | none | never | — |
| `local` | never synced | — | — | — |

Claude Code's retention sweep (`cleanupPeriodDays`) and `claude purge` deletions are **local evictions**: never committed,
never counted by the mass-delete guard. A machine that lost its trees infers neither a delete nor an eviction from
the files it misses (§13.6). Nor does a laptop whose config dir was wiped, replaced or cannot be read, for the shared
class as for the config class (§13.7).

**Memory goes with its folder** (laptops, D-601). A memory file belongs to the project's folder in `<cfg>/projects/`, one
of `agent-memory/**` to that folder. The device records the folder's identity (§9) beside the file.

- The owner deleted a file when it has been gone for `configDeleteWaitMs` from the folder of its record, and that folder
  can be read.
- While the config dir is away, nothing happens. While a folder cannot be read, nothing in it is gone.
- When the folder itself went, the stored files come back after `configDeleteWaitMs`.
- When another folder stands in its place, the records of the old one count no more: what is stored comes back there, and
  a file that differs from its stored one stays beside it as a conflict copy (§8).
- A file that only the disk lost (§9, D-712) comes back.

### 13.2 Logical layout (Claude; `<cfg>` = Claude config dir, `<tmp>` = Claude temp root, `<enc>` = §15)

| Logical path | Device path | Class | Tokenized (§14) | Upload set |
|---|---|---|---|---|
| `sessions/<sid>/transcript.jsonl` | `<cfg>/projects/<enc(cwd)>/<sid>.jsonl` | session | yes | resume |
| `sessions/<sid>/dir/tool-results/**` | `<cfg>/projects/<enc(cwd)>/<sid>/tool-results/**` | session | no (only escapes and `@@LF_SECRET` tokens, §15.1) | resume |
| `sessions/<sid>/dir/subagents/**` | `…/<sid>/subagents/**` (incl. `workflows/wf_*/`, `model-calls/`) | session | `*.jsonl`, `*.meta.json` | lazy |
| `sessions/<sid>/dir/workflows/**` | `…/<sid>/workflows/**` | session | `*.json` | lazy |
| `sessions/<sid>/dir/mcp-tasks/**` | `…/<sid>/mcp-tasks/**` | session | no | resume |
| `sessions/<sid>/file-history/**` | `<cfg>/file-history/<sid>/**` (incl. `starter.json`) | session | no | resume |
| `sessions/<sid>/uploads/**` | `<cfg>/uploads/<sid>/**` | session | no | lazy |
| `sessions/<sid>/scratchpad/**` | `<tmp>/<enc(cwd)>/<sid>/scratchpad/**` | session | no | lazy, SHOULD, skipped above `sessionLazyWarnBytes` |
| `sessions/<sid>/dev-mods/**` | `<cfg>/dev-mods/<sid>/**` | session | no | COULD |
| `memory/<spaceId>/<projectKey>/**` | `<cfg>/projects/<enc(repoRoot)>/memory/**` (or `autoMemoryDirectory`) | shared | as tool results | always |
| `agent-memory/**` | `<cfg>/agent-memory/**` | shared | as tool results | always |
| `plans/**` | `<cfg>/plans/**` | shared | as tool results | of a session that syncs (§13.3) |
| `tasks/<listId>/**` | `<cfg>/tasks/<listId>/**` | shared | as tool results | the same |
| `config/CLAUDE.md` | `<cfg>/CLAUDE.md`, from a laptop with a placeholder for each key (§13.7) | config | no | always |
| `config/settings.json` | `<cfg>/settings.json`, sanitized (§14.1) | config | yes | always |
| `config/claude.json` | allowlisted subset of `~/.claude.json` (§14.2) | config | yes | always |
| `config/{rules,skills,commands,agents,output-styles,workflows,hooks}/**` | same under `<cfg>`, filtered (§13.5); `hooks/` holds the scripts that hooks start (D-874) | config | no | always |
| `config/plugins/installed_plugins.json`, `config/plugins/known_marketplaces.json` | same | config | yes (`installPath`, `installLocation`) | always |
| `config/plugins/{cache,marketplaces}/**` | same, filtered (§13.5) | config | no | always |
| `config/devices/<deviceId>/manifest.json` | generated tool record of that laptop (agents.md §5); on every other device `~/.lunafold/tooling/devices/<deviceId>.json` | config | no | always |
| `config/devices/<deviceId>/skipped.json` | generated (§13.5) | config | no | always |
| `config/devices/<deviceId>/redactions.json` | generated (§14.4) | config | no | always |
| `config/redactions.json`, `config/skipped.json`, `tooling/manifest.json` | the same lists where laptops from before D-880 put them (§13.7) | config | no | always |
| `tooling/machine-setup.sh` | `~/.lunafold/machine-setup.sh` | config | no | always |
| `history/history.jsonl` | `<cfg>/history.jsonl` filtered to the space | shared | yes | COULD |
| `conflicts/**` | — (conflict branches) | conflicts | as source | — |

- A2 never uploads a `file-history` backup of a never-synced path (§10.3): for each session it computes
  `sha256(absolute path)[0:16]` for the never-synced files under the session's cwd and reads the `trackedFileBackups`
  keys of `file-history-snapshot` records; matching backups are `local` (SEC-2).
- `<sid>` must be a lowercase UUID; transcripts are only files named `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.jsonl$`.
  `<sid>.jsonl.superseded-*` and `<sid>.orphaned-*.jsonl` are `local`.
- `projectKey` = the repository root path relative to the space root, percent-encoded (RFC 3986: unreserved characters
  kept, every other byte as `%XX` uppercase, so `/` becomes `%2F`); the space root itself is `_root`. A device finds the
  repositories of a space with a walk of its folders once every `fullRescanIntervalS`, and in between from the sessions
  on its own disk (D-388): the repository around the folder each one was started in and around its cwd, for a worktree
  its main checkout, and outside a repository that folder itself, where Claude keeps the memory then.
- Everything else under `<cfg>` and in `~/.claude.json` is `local` or never synced (allowlist, §14.5). The router rejects
  agent paths outside this layout with `422 invalid_agent_path`.

**Codex** (`agt_codex`, agents.md §8.5; `<home>` = `CODEX_HOME`, default `~/.codex`) has one file per session, as every agent
without files beside its transcript:

| Logical path | Device path | Class | Tokenized (§15) | Upload set |
|---|---|---|---|---|
| `sessions/<sid>/transcript.jsonl` | `<home>/sessions/<YYYY>/<MM>/<DD>/rollout-<time>-<sid>.jsonl` | session | yes | resume |

- `<sid>` is the UUID in the file's name. A device that has the file keeps its name; on another one the name comes from the
  UUID (agents.md §8.5). Nothing of Codex's is ever moved to `displaced/` (§13.3).
- It is written only while no program of Codex can open the session (`SessionGuard`, agents.md §8.4), and only when the
  adapter finds nothing in it that this device must not take over (`TranscriptChecker`, agents.md §8.5).
- A session that needs a second file (an edited or forked one), one that starts servers of its own, and a helper's session
  are `local`. So is everything else under `<home>`: its settings, rules, skills, databases and lists. `auth.json` is never
  synced.
- Its first line holds ids of the ChatGPT account that made it. They go to the owner's own hub with the file.
- The router takes this layout once it takes sessions of Codex; until then it answers `422 invalid_agent_path`.

### 13.3 Which sessions sync (DESIGN §16 item 7)

- Only sessions whose cwd is inside a space are registered (stream.md §7.5) and synced. A folder that is kept on one
  computer is not inside it, and a session that worked in one is private (keep-here.md §2). The memory of such a folder is
  neither sent nor written nor deleted.
- **Plans and task lists belong to a session** (D-1044). One goes up only when the transcript of a session that syncs names
  it, and no private session on this device does. A plan is named by the transcript's `slug`, which is the file's name without
  `.md`, or by `plans/<file>` in its text. A list is named by its folder, which is the session's id, or by `tasks/<listId>` in
  the text. All others stay on this device: those of a session outside every space, those that no session names, and those of a
  private session that was deleted since (keep-here.md §3, `sessions`). One that is stored already and that nothing names any
  more stays as it is, and what other devices store is taken as ever.
- **resume set** (`stateSync: partial`): uploaded at once for sessions with activity within `sessionRecentDays` or
  `pinned`, in this order: transcript, `tool-results/`, `file-history/`, `mcp-tasks/`. **lazy set** (`full`): the rest
  of the session rows above, uploaded after the resume set when idle, with a size warning (`device.status` warning
  `session_large`, details `{sessionId, bytes}`) when above `sessionLazyWarnBytes`.
- `stateSync` is the device's word. Whether a conversation can go to another device is what the router's index says
  (modes.md §4, D-605).
- **Older sessions go up too, quietly** (laptops, D-877), however old they are. One at a time: the resume set of each,
  newest activity first, then the lazy set of each in the same order, without the size warning. Only when nothing else
  of the agent state went up for `sessionBackfillIdleMs`; a live upload goes first at the next chunk. At most
  `sessionBackfillDayBytes` a UTC day, counted on the disk of the laptop, so that a restart starts no new day. They are
  uploads that can wait (§2.5): they never take the part of the room and of the day that is kept. A lazy set goes up
  only while `100 - historyGivePercent` percent of `storageBudgetBytes` stays free after it, so that no earlier version
  of a file gives way to it (§7.2). Resume sets that wait for room count in `waiting` (stream.md §7.6), lazy sets do
  not.
- **What is taken out of them** (D-878). An older session was written before anybody thought of a hub, so what the agent
  wrote of it goes through one filter more than that of a live one, after the tokenizer (D-812): in its transcript, its
  subagent files, its tasks and its tool results every value that has the form of a maker's key, or stands beside a
  secret name, becomes `@@LF_SECRET:<8 hex>@@` (§15.1). Any other file of it, such as a copy from before an edit, an
  upload or one of its scratchpad, stays on the laptop when a key is in it or in its name: with a placeholder it would
  be put back broken. From the first such line of a transcript on, `thinking` and `redacted_thinking` blocks are left
  out, since their signature is made for the text before. The device remembers which sessions went through it, and what
  they get later goes through it too. The files on the laptop do not change.
- **The last words of an older session** go up as well, also when no pass saw them being written and the laptop then
  slept for weeks: what counts is that the transcript is another one than the one that was sent.
- Until its turn comes, an older session is registered as `metadata`; its state is uploaded on demand
  (`session.upload_request`, only while the laptop is online; files-api.md §10.5), through the same filter. For a
  session that needs the machine the router sends the request before any machine grant and grants only after the laptop
  re-registers it (modes.md §4), so the upload is never fenced.
- **Which sessions a device takes** (D-877): a machine those with activity within `sessionRecentDays` (or pinned). A
  laptop all of them, in the order of §13.8, while its disk's reserve (data.md §5.5) stays free. Two kinds stay in the
  hub until somebody opens them: one older than its agent keeps on this device (`SessionSweeper`; for Claude Code
  `cleanupPeriodDays`, 30 days unless it is set), which the agent would delete at its next start, and one that the agent
  or the owner deleted here before. The page shows them all the same. Without sessions of our own (config.md §3) no page
  opens one: an old one comes when the agent keeps conversations for longer. When the agent's whole folder was emptied
  or made again, nobody deleted a session: each comes back.
- A transcript that a device writes gets the time of the stored one (`mtimeMs`). It is the session's last activity: with
  the time of the download every old session would come first on the page.
- **Links.** On a laptop a link among the files of a session is made only when it leads to a place inside the same
  folder of that session. A machine can write a session, and through another link the agent here would write to any
  file. On a PC a link that its user may not make, or whose target names a drive (D-425), is left out, among the files
  of a session and among those of the agent's setup: nothing waits for it, and that it is missing is no delete.
- Materializing on a device: these sessions are materialized when no
  other device holds their lease and before this device takes a lease (up to `resumeFrom`). Files are written via a temp
  file + rename, mode 0600 (dirs 0700), only while no local Claude process has the session open (`<cfg>/sessions/*.json`
  lists it with a live pid (an old terminal's copy is replaced once that terminal has closed); on a machine only a
  registry file written after the runner's adapter was built counts,
  D-141: one modified more than 2 s before that time is ignored, the 2 s allowing for file systems that round
  modification times down); exactly one `<sid>.jsonl` may exist under `<cfg>/projects/` (another copy is moved to
  `~/.lunafold/state/displaced/<sid>-<UTC YYYYMMDDTHHMMSSZ>-<project dir>.jsonl`). Lazy files of a session this device
  holds that arrive after its handoff are not materialized (the holder's copy wins). A session that is here and that the
  device could not list in this pass, since its transcript cannot be read now, is not materialized: what it holds may be
  stored nowhere (D-424). For the same reason a local `.jsonl` of a session (a subagent's) that starts with the stored
  one and is longer stays as it is.
- On a machine, a local transcript whose session began in a cwd (its first recorded one) that lies in none of the
  spaces' current folders was laid out for a folder the machine has left (its space folder moved, D-337): it is not
  the session's local copy. Before this device takes the lease of a stored session, the stored transcript is
  materialized for the space's current folder, which moves that copy to `displaced/` as above (copied there, then
  removed, where the two are on different filesystems).

### 13.4 Lease-fenced uploads (DESIGN §16 item 9)

A commit touching `sessions/<sid>/**` must carry `epochs[<sid>]` = the session's current epoch, and the committing
device must be the lease holder, or — while no lease is held — the last holder (`lastHolderDeviceId`). Otherwise
`409 stale_epoch` `{sessionId, currentEpoch, holderDeviceId}`, which also names a device that has not taken its grant
yet. The device then:

1. commits its divergent files to `conflicts/sessions/<sid>/<deviceName>-<UTC YYYYMMDDTHHMMSSZ>/<path under sessions/<sid>/>`
   (no epoch needed; `<deviceName>` is the name in the device's latest `welcome`, also while it is disconnected,
   reduced as in §8), and
2. re-materializes the canonical session state from storage once no local process has the session open, and not before
   the commit of step 1: while the router has no room (files-api.md §3.3), the local copy stays as it is.

**One rule for every write of a conversation** (D-600). The lease says who may write, not whose copy is the newer one: a
terminal that stayed open while another machine went on has an old copy, and its device can be the last holder. So
before a device sends anything of a session, as holder, as last holder, in a release's flush, for an upload request, at
its first upload or while it prepares a lease, it compares its transcript with the stored one. Its copy may be sent when

1. nothing is stored;
2. the stored text is the beginning of the copy, or all of it, with the tokens as this version writes them (§15.2); or
3. the agent here rewrote the conversation (§15.4) and nobody else wrote since: the stored version is the one that this
   device last synced, or a commit of its own since the index that its state was built on. While a device prepares a
   lease this counts only when the lease follows one of its own.

In case 3 the copy also needs lines of its own, unless this run of the program had the stored text whole on its disk. A
copy that is only the beginning of the stored text is one whose end the disk lost, in a power cut or with an older copy
of the disk. An empty file never replaces a conversation. When the stored text has words that a rewritten copy lacks and
this run never saw them here, they go to a conflict branch before the copy goes up.

The commit's `base` is the version that was compared, `{absent: true}` in case 1, never "what is stored now". After a
`409 conflict` the device pulls and compares again.

In every other case the copy is **put aside**: nothing of the session goes up, no `tool-results/`, `file-history/` or lazy
file either, and no event of it is sent or retracted. The lines that only this copy has go to a conflict branch (step 1
above), once for the same content, and the stored conversation takes the copy's place once no process has the session
open and no lease is held here, or while the device prepares one. Right before it replaces the file the device looks
once more: while the session is open again, or the file has lines that nobody looked at yet, a later pass does it. A
release's flush answers with the stored entry then, so that the next holder waits for the right version. Lines
that nobody said make no branch and no warning: only lines in which the adapter's tailer finds a prompt, text or a
thought of the agent, or a tool call count (agents.md §3.3). An agent writes others by itself when it opens or closes.

A device commits a session file only when its local copy differs from the copy it last synced. A local copy equal to
that copy while the stored version has moved on (another holder continued the session) has nothing to upload: the
device materializes the newer version (§13.3) and makes no conflict branch. Nor does it make one when the refusal comes
since the device itself has the session again under a newer epoch: its files go up under that one (D-450).

**Between a person's computers, while Lunafold's own sessions are off** (config.md §3; D-1095, D-1096), three sentences
say who may write:

> While a reply runs, the session is that computer's. Else it is whoever types next.
> Which copy is newer is read from the text: when one is the beginning of the other, the longer one counts.
> When both have words that the other lacks, they become two sessions. No word is lost.

- **A session that nobody holds** can be written by any computer that has it, also one that the router does not know yet
  or that another computer registered: its commit carries `seen[<sid>]`, the stored
  version that its copy goes on from (0: none is stored), in the place of the epoch. The router checks that no other
  device holds the session, that no grant is on its way and that this version is still the stored one, and nothing else.
  After `409 conflict` the computer pulls and compares again. After `409 stale_epoch` a reply runs elsewhere: the computer
  waits for a later pass and makes no conflict branch. A computer that holds the lease sends its epoch, as always, or
  `seen` in its place.
- **No conversation comes from a server,** which reaches nothing of an agent's namespace (files-api.md §2.1). An agent
  opens a conversation with the limits that stand in its file (agents.md §8.5), and such a file can say that it never
  asks.
- **Only lines in which somebody said something count**, on both sides: a prompt, text or a thought of the agent, or a tool
  call. An agent writes others when somebody only opens a session, also an answer that no model gave. So a copy with words
  of its own may replace a stored text whose own lines nobody said, and a stored text with words replaces a copy whose own
  lines nobody said.
- **Words that the agent took back** (D-1108). A line that stood in the version the copy goes on from, and that the stored
  conversation has no more, was taken back by its agent: it is nobody's own. That happens after a broken stream, and when
  somebody goes back to an earlier message. Such a line makes no second session, and it goes up again only when somebody
  went on behind it. The computer knows this as long as its copy begins with all of that version. After a start of the
  daemon a step back looks like a disk that lost the end of the file. So a rewritten copy that lacks words of the stored
  text does not replace it then: with words of its own it becomes a session.
- **A window that has not read the newer words** (D-1109). They can come to this disk while a window begins, and it shows
  the text from before. When somebody goes on in it all the same (agents.md §4.1), his words stand behind others that he
  never saw. The computer notes that in its state. From then on the copy went its own way, whatever the texts say, until
  the stored text takes its place again, or the window closes and nobody said anything in it.
- **The newer words are fetched ahead.** A request for a piece of a conversation goes on when its pass ends (§13.6). What
  came stays in memory until the conversation is in place, at most `conversationKeepBytes` for all of them: past that the
  oldest pieces of the others go first. The newer text of a session that is open here is fetched too. A pass puts what is
  all here in place before it asks the router, so nobody who closes a session for its newer words and opens it again waits
  for the router. New lines that do not fit on the disk are taken off again: no agent finds half a line.
- **The comparison stays.** Cases 1 to 3 above still say when a copy may be sent, and the commit's `base` is the version
  that was compared. A copy that is put aside becomes a session of its own (§13.9).
- **An open copy** is never replaced. While its session is open, the words that only it has go to
  `conflicts/sessions/<sid>/<deviceName>-<deviceId>/`, when its reply rests and not while it runs. This place is the same
  each time and holds the newest text, so a long evening makes one copy and not hundreds (D-1102).

### 13.5 Config-class filters (D-138, D-139)

The trees of the config class, `config/{rules,skills,commands,agents,output-styles,workflows,hooks}/**` and
`config/plugins/{cache,marketplaces}/**`, are filtered on the laptop (upload) and on every device that writes them
(materialization): what is said of the machine below holds for another laptop too, but a Mach-O file is no reason there.
The single files (`config/CLAUDE.md`, `config/settings.json`, `config/claude.json`, the two plugin JSON files,
`config/devices/**`, `tooling/*`) are never filtered. A path is skipped by the first rule that matches:

| Reason | Rule |
|---|---|
| `cache_dir` | a folder on the path below the tree is named `node_modules`, `.venv`, `venv` or `__pycache__` |
| `git_dir` | a path segment below the tree is `.git`: the folder with everything in it, or a file or symlink of that name |
| `mac_binary` | a regular file whose content starts with a Mach-O magic: the bytes `FE ED FA CE`, `FE ED FA CF`, `CE FA ED FE` or `CF FA ED FE`; or `CA FE BA BE` or `CA FE BA BF` followed by a big-endian 32-bit number from 1 to 44 (a universal binary; a Java class file starts with the same four bytes and has its version there, 45 or more) |
| `too_large` | a regular file larger than `configFileMaxBytes` |
| `has_key` | on a laptop only: a file with a value of its environment files in it (values.md §6.7), or with what has the form of a key. Below `config/plugins/` only the first counts: what anybody can install has examples in it |

- **What nobody made** is no part of the listing: `.DS_Store`, `Thumbs.db`, `desktop.ini`, `._*` and the temp file of a
  write that was cut. A laptop removes such temp files at its start.
- **Laptop.** The listing names a skipped folder once and does not enter it. For a regular file of the trees the
  laptop reads the first 8 bytes for `mac_binary`, then compares the size for `too_large`, before it reads or uploads
  the file; it remembers the decision while the file's size and modification time stay the same. A skipped path is
  not uploaded, and the stored entries at or below it that are the laptop's own (§13.7) or carry its `deviceId` are
  deleted by the same pass. With `has_key` nothing is deleted: the others keep the version from before the key.
- **Machine.** The stored namespace can hold entries from before these rules, and a session can start while the Mac
  sleeps, so the machine applies the rules to what is stored. `cache_dir`, `git_dir` and `too_large` are decided
  from the stored entry alone (its path and size): nothing is fetched. `mac_binary` is decided on the bytes it
  fetched: the batch item of a small file, or the first chunk of a bigger file, which is fetched before the others
  (the rest is then not fetched); the decision is remembered by content id, so the blob is not fetched again. The
  machine writes no skipped entry and removes a copy it wrote earlier. A file that is both a Mach-O file and too
  large is `mac_binary` on the laptop and `too_large` on the machine.
- **`skipped.json`** (`SkippedFiles`, one for each laptop, §13.7): `{ "generatedAt": int, "items": [ { "path": string,
  "reason": "cache_dir"|"git_dir"|"mac_binary"|"too_large"|"has_key", "bytes"?: int } ] }`, sorted by `path`. `path` is
  the logical path (the folder for `cache_dir` and for a `.git` folder), `bytes` the file's size, absent for folders.
  Names only, no content. The laptop writes it with every config upload pass, also when the list is empty, and commits
  it only when the items changed (§13.7). It has no device path: no device materializes it. A router that does not know
  the path yet refuses it with `422 invalid_agent_path`; the laptop then leaves it out and the rest of the pass stands.
- **Warning.** While a device skips anything it reports `config_files_skipped` in `device.status`, details `{count,
  bytes, reasons: {<reason>: int}, paths: [the first 20 logical paths]}`: on the laptop the items of its own
  `skipped.json`, on the machine the stored entries it skipped, with a skipped folder counted once.
- **A skill that needs a skipped file** is still copied: its `SKILL.md` and scripts are there, and the agent on the
  machine lists and loads it. Only the skipped file is absent, so a step that runs or reads it fails there with the
  shell's own error. Nothing fails at sync time. A Mach-O program could never run on the Linux machine: the owner
  installs the Linux build in `~/.lunafold/machine-setup.sh` or as a global npm package (agents.md §5). A file over
  the limit, a repository's history and dependency caches are fetched, cloned or installed there the same way. There
  is no allow list.

### 13.6 Materializing the shared and config classes (D-137, D-140)

- **Batches.** A device fetches a file of one chunk of at most `blobBatchItemMaxBytes` through `POST
  /v1/blobs/batch-get` (files-api.md §5), in groups of distinct hashes that fit one response, at most
  `uploadConcurrency` requests at a time; a bigger file is fetched chunk by chunk. This holds for the config class,
  the shared class and a session's files. A hash the router reports absent, or a failed batch request, fails the
  files of that group for the pass; the next pass tries them again. There is no fallback to single requests.
- **What is fetched.** A config entry is fetched when its device path is missing, or when the stored content id
  differs from the one this device recorded for the path. A recorded file that is present is left alone (presence
  only: a file the agent edited on the machine is not reverted until the stored entry changes). A file that is present
  without a matching record is **adopted**: when it is a regular file of the entry's size whose content id and exec
  bit equal the entry's (the device hashes it), or a symlink with the entry's target, the device records it and
  fetches nothing. The files stored tokenized (§13.2) are never adopted: they are merged (§14), and the two that are
  joined are fetched again when their base is missing (§14.6). So a restart with the files kept fetches nothing, a
  lost state file costs one hashing pass, and a wiped or partly wiped config dir gets exactly its missing files back.
- **Shared files a machine lost.** A machine's trees can be lost while its records in `/data/state` stay (an own
  machine's home volumes were deleted, or its container dates from before them; a Fly start could not mount its trees,
  machine.md §1.3). So a machine takes a recorded shared file that is missing for a delete (`memory/**`,
  `agent-memory/**`) or a local eviction (§13.1) only when this runner process has found or written that file on its
  disk. Otherwise it forgets the record and materializes the file again: the stored memory is never deleted because a
  machine lost its disk. A laptop keeps the rule of §13.1, since its owner deletes files while the daemon is off.
- **The lock.** The agent state sync serializes its work with one lock. A config materialization holds it only for
  short steps:
  1. It plans under the lock, fetches and hashes without it, and takes it again to write one group of files. Before
     it writes an entry it checks that the stored content id is still the planned one; if not, the next pass takes
     the entry.
  2. Plan order: the single files first (`config/CLAUDE.md`, `settings.json`, `claude.json`, `config/plugins/*.json`,
     `tooling/*`), then the trees in path order, so the first group holds the files a session depends on most.
  3. One runs at a time. While one runs, `Apply` (a handoff) and the background pass skip the config class, and
     `SyncConfig` (the runner's set-up, machine.md §1.5) waits for it, without the lock, and then runs its own pass:
     set-up never ends while files are still being copied. `Apply` still takes the two files that a machine joins
     (§14.6), and the one that runs reads the feed after each group and takes them when they changed.
  4. `Apply` is bounded: when none runs it materializes the shared class and at most the first group of the config
     class (the first that needs a fetch; symlinks and empty files before it need none and are written with it),
     wakes the background pass for the rest and returns the applied seq. A handoff picks up a small change made on
     the laptop just before it and never copies a big setup inline.
  5. Cancel: when the caller's context ends, the materialization stops fetching and writing, saves its records and
     returns within 5 s. `SyncConfig` also stops waiting when its context ends, for the lock (the background pass can
     hold it while it materializes a session), at its start and between its steps, and for a materialization that is
     running: it returns, and a pass that still needs the lock stops and saves its records as soon as it has it. It
     also saves its records at least every 5 s while it runs, so a killed runner loses at most that much, and
     adoption repairs the rest.
  6. Nothing waits for a program or for a router that fails while it holds the lock (D-602). The calls that list the
     owner's npm tools (agents.md §5) run without it, `toolListTimeoutMs` each at most; when one fails, the last list
     stays and the next try comes after `fullRescanIntervalS`. Such a list is no `lastError`: no file waits for the
     router because of it (D-688). A call that fails with an error that may pass is tried
     again for `syncCallGiveUpMs` at most, never when the router asks for a longer wait. Then the whole pass ends, since
     its next call would only wait again; an `internal` ends it only when the pass is that old already. The status names
     the error (`lastError`). `Apply`, a release's flush and the others that need the lock wait for it no longer than
     their caller does, and a flush that waits ends the running pass at its next step. `Registrations` takes no lock: the
     router hears of the sessions while a pass is stuck.
  7. The shared class and a session's files keep the lock (their conflict rules need a stable view); they fetch in
     groups, so they are short.
- **The laptop's upload.** The laptop uploads the blobs of its config class without the lock, then commits under it;
  the same one-at-a-time rule keeps a second pass from uploading the same set. A release flush
  (`sleepFlushBudgetMs`) therefore never waits behind a config upload. The check of that upload counts for the commit
  too (§2.2, D-398): a second one would touch every chunk, and a touched chunk stays `gcGraceDays` after history released
  it. The two files that a machine joins (§14.6) go before all others, in a commit of their own: every
  `fileSyncDebounceMs` while other blobs go up, and with the flush of a session, too.
- **On a laptop** (D-874) the class is merged and written by §13.7. It is fetched in the same groups, with the same
  lock, order and limits, and nothing is adopted without a look at its content. While the class is held (§13.7) nothing
  of it is written there.
- **Progress.** While a config materialization runs, the namespace's `pendingDownloads` in `device.status` counts
  the files it still has to fetch (stream.md §7.6).

### 13.7 The config class with several laptops (D-390 to D-397, D-874 to D-876)

Every laptop sends its own changes to the config class and takes those of the others, merged by the rules under "The
merge between laptops" below. The machines take what is stored (§13.6).

The entry of a project that is kept on one computer (keep-here.md §1) is left out on every side: a laptop neither sends it nor
takes one, and that it does not send it is no delete. The stored one and the one on each disk stay as they are. So it is with
what else of the setup is about such a project, or a copy from it:

- **In the two plugin lists**, and in `enabledPlugins`, `extraKnownMarketplaces` and `additionalMarketplaces` of
  `config/settings.json`: a marketplace or a plugin whose entry names a place in a kept folder (`projectPath`, `source.path`,
  `source.url`, `installLocation`), and every plugin of such a marketplace.
- **The files of such a marketplace** in `config/plugins/{cache,marketplaces}/<marketplace>/`. While a laptop keeps any folder, it
  does not send the files of a marketplace that its list does not name either: nobody can tell where they came from.
- **A link** whose target, or the place that it leads to, is in a kept folder. It is not sent.

**While a laptop from before D-874 is at work, no laptop takes anything** (D-875). Such a laptop puts whole files and
deletes what it does not know, so a merge beside it would come back as a delete. A laptop that merges announces the
capability `setup_sync` in its hello (stream.md §5), and `GET /v1/devices` shows it. One without it that is not removed
holds the others up while it is `online`, or was heard within `setupHeldMs`; one that is off for longer holds nobody up.
A laptop looks at that at its start, every `setupDevicesMs`, and at once when it sees a commit of the class that a
laptop made without `message: "setup"`; after a question that failed it asks again after `setupAskAgainMs`. A router
that shows no `capabilities` is an older one: nothing is taken there. Meanwhile a laptop sends as before, reports
`setup_held` with `{reason: "old_computer", deviceId, deviceName}`, and does by itself what waited as soon as the hold
ends.

**Until then, and for what the merge does not take:**

- **A change** is a change on the laptop's own disk since its record of the path. The record holds the file's size and
  modification time, the content id of its shared form (sanitized, §14, and tokenized, §15) and the stored version
  that goes with it. When size or time differ, the laptop compares the shared form with the record's, never with what
  is stored: another laptop's version is no change, and neither is an entry that is gone. A file without a record that
  equals the stored entry is recorded, without a commit. Once after a start a laptop makes the shared form of the
  sanitized files again, changed or not, and may put it over its own stored version (§14).
- **The base** of a change is the version it replaces: `{absent: true}` when nothing is stored at the path, and
  `{version}` when the stored entry is the laptop's **own**: it has the content the record says this laptop had, or
  this laptop committed it (`deviceId`). The id counts only on an entry newer than the first index that the laptop's
  state was built on: a laptop that takes a deployment over gets the id of the one before it (auth.md §6). A laptop
  never uses `{any: true}` here.
- **What is not taken stays on its laptop.** While the class is held, a change over another laptop's version is not
  sent, since the router would refuse it; else it is merged first. When the router does refuse a change (`409 conflict`,
  because another laptop was a moment earlier, `409 parent_not_dir`, `400 invalid_path`, `422`), the laptop commits the
  other changes of that commit without it. After a conflict it reads the feed first, which shows the changes that lost;
  any other refusal it narrows down by halves. In both cases it logs that, leaves its file as it is, and records it with
  the stored version it lost to. It looks at the file again when the file or that stored entry changes, and sends it
  when it then can be taken. So the version that reached the router first stays stored, a refused change is not sent
  again after that pass, and one refused file holds back no other. An edit that lost to a delete of the same file is
  sent by the next pass, as a new file. A commit that fails as a whole is tried again after `fileSyncDebounceMs`,
  doubled with every failure, up to `fullRescanIntervalS`; after a refusal for the room or for the day, after
  `uploadHoldRetryMs` (§2.5); one that did not reach the router (`unavailable`), by the next pass.
- **Deletes.** Skipped paths aside (§13.5), a laptop deletes a stored entry when it is its own, a record says the file
  was on this disk, and the file has been gone for `configDeleteWaitMs` from a config dir that can be read. A new
  laptop, a reinstalled one, one that joined again and one that lost its state have no record, so they delete nothing. A
  file or folder that cannot be looked at is not gone.
  - **A wiped config dir deletes nothing,** and no memory either (§13.1). `<cfg>` was wiped when it is missing, when it
    is another folder than the one the records were made in (its identity, §9; a state that names none counts as another
    folder), or when no file in it has the size and modification time of its record (`claude.json` does not count: it
    can outlive a removal of `<cfg>/*`). What is gone with it counts as evicted: it is not deleted from storage, also
    not after Claude has filled the folder again. The wait is there because removing a big folder takes a while, and a
    pass can see the middle of it. A single file that is gone counts as evicted too when the disk lost it (§9, D-712).
  - **What goes out goes everywhere** (D-876). A delete with `message: "setup"` (below) takes the file from every laptop
    whose own is unchanged, after a copy, and the folders that it leaves empty. A laptop that changed its file keeps it
    and sends it again, a skill as a whole folder.
  - **Files that Claude makes again** by itself, `config/settings.json`, `config/claude.json` and the two plugin lists,
    are never deleted: a machine would lose with them what Claude keeps in its own copy. A `settings.json` or
    `claude.json` without any value in it (only empty objects and lists) counts as missing, unless the file is as its
    record has it and a newer version of Lunafold dropped its last value (§14), or it still has a `permissions` key:
    that is what is left when the owner removes his last rule, and it is sent as it is (D-906).
  - **Their rules go all the same (D-906).** While one of these two is missing, Claude asks on that laptop before
    everything. When that has lasted `fileSyncDebounceMs`, the laptop sends its own stored version again without the
    rules (§14.6); the rest of it stays stored. For a file that is no JSON it leaves out only what allows, and what asks
    or refuses stays; beside another laptop with the same setup it leaves out nothing, since a comma too many here takes
    nothing from that one. A wiped config dir takes nothing back, and neither does a file that the disk lost (§9).
  - **No half is left.** A file of a skill is deleted only while every stored file of that skill's folder is the
    laptop's own. A file of a plugin folder is deleted only while the stored list that names it is the laptop's own and
    on its disk: `installed_plugins.json` for `cache/`, `known_marketplaces.json` for `marketplaces/`. The machines use
    those files through the stored lists.
- **Deleted by the owner, or lost.** A laptop's commits of the class carry `message: "setup"`. A delete with that
  message means that the owner deleted the file on that laptop. Another laptop that has the file unchanged removes it
  (above); while the class is held it keeps it and does not send it again. An own entry that is gone without it is lost:
  a laptop from before D-390 deletes what it does not have. The laptop sends its file again: at once, then every
  `configLostResendHours` while the other one deletes it again, and at once when a commit with the message shows that
  the other one was updated. To see every delete, a laptop that starts reads the feed from the seq it had applied, not
  from the index's. When the feed no longer reaches back that far, what is gone counts as deleted by the owner.
- **Commits an hour.** A laptop sends something of the class in at most `configCommitsPerHourMax` passes an hour. Those
  that a quiet hour did not use are saved up, for one hour. When they are used up, the class waits for the next one, a
  few minutes at most, so one file that changes at every pass cannot spend the deployment's requests of a day. The
  commit of the two files that a machine joins (§13.6) counts as a pass, and one of theirs that failed holds back only
  them, as one of the others holds back only the others.
- **Generated lists** describe one laptop, so each has its own (D-880): `config/devices/<deviceId>/manifest.json`,
  `skipped.json` and `redactions.json`. A laptop commits its list when it differs, `generatedAt` aside, from the one it
  last committed; one that an older laptop deleted goes up again once every `configLostResendHours`. The router takes
  them only from the laptop with that id, else `403 forbidden`, also a delete or a move of the folders they are in. The
  lists of a removed laptop stay: they say what a new one can have back. The tool lists of the others are written to
  `~/.lunafold/tooling/devices/`. The two other lists have no device path: a laptop reads those of the others to say
  what stayed there (§13.8).
  - While a device that is not removed lacks `setup_sync`, the laptop that commits its tool list also commits
    `tooling/manifest.json`: every tool of all laptops, each at its highest version. An older machine installs from it.
  - Nobody writes or deletes `config/skipped.json` and `config/redactions.json` any more. An older laptop goes on with
    them.
  - A router from before D-880 answers `422 invalid_agent_path`. The laptop then uses the three old paths, as before.
  - A field of which the laptop can say nothing, since the program it comes from is not there or names nobody (agents.md
    §5), keeps the value of the list that it committed last.
  - The tool list also has the computer's Homebrew tools, its runtimes and the lock files that it installed
    (environment.md §11.1, §11.2, D-899). A reader leaves out an entry whose form it does not know.

- **Before it sends anything** the laptop has read the stored index and knows its own `deviceId` (its first welcome).
  Until a device, laptop or machine, has read the index, it takes nothing of the shared and config classes for deleted.
- **A computer that joined again (D-723)** is another device, here or at another hub, and its state is the one before's.
  The state names its device, so it starts over as if it were lost: what went from the disk in between comes back, and
  what only this disk has stays there and goes to the hub. A state from before D-723 names none: it is this device's
  when it stored an entry of the index.
  An index with an `asOfSeq` below the seq a device had applied belongs to another deployment, or to one that was set
  up again: the device starts over as if its state file were lost, so nothing it recorded there counts here.
- **After a laptop from before D-874.** Once the hold ends, a file that such a laptop put over a version that this one
  had is looked at once. When it is that laptop's old copy, this one's goes up again, and so does a delete of this
  one's. Else both versions meet for the first time (below), and nothing counts as deleted. A file that merges is an old
  copy when the history has the same content right before a commit with `message: "setup"`: only a laptop that merges
  commits so, over a version that it read. A file that is one unit is one when its `mtimeMs` is not newer than that of
  the version before.
- **A laptop from before D-390** puts every file that differs from the stored one and deletes every stored file it does
  not have, with `{any: true}`. It undoes a newer laptop's change in storage within one of its passes. A file that both
  have keeps the older laptop's version. One that only the newer laptop has is sent again and deleted again once every
  `configLostResendHours`, until the older laptop is updated; then it stays. Nothing is lost on the newer laptop's
  disk. Two such old laptops commit over each other without end, until one of them is updated.

#### The merge between laptops (D-870, D-871, D-874)

`app/internal/setupmerge` and `app/internal/agents/claude/setupspec.go` hold these rules.

**Before anything is replaced or removed it is copied** (D-876): the file as it is on the disk goes to
`~/.lunafold/kept/<agent>/<UTC time> <the other laptop>/<logical path>` and is on the disk before the new one is renamed
over it. The folder is 0700, a list in it names the device paths, and it goes after `setupKeptDays`. The files of a
plugin get no copy: anybody can install them again. So no question and no guard stands before a change from another
laptop. `lunafold back --undo` puts the newest folder back and keeps what that replaces; the next pass sends it as a
change of this laptop.

**The first time.** A laptop without a base for a file:

- After the update from a version that only sent, the base is what this disk holds and the stored version that the
  file's record names. So nothing is sent and nothing is lost by the update. When another laptop stored a newer version
  over that one, there is no base: this laptop never read it.
- A new laptop, or one whose change was not taken before, has no base: both sides meet for the first time. A text gets
  the lines of both, each side's together and theirs first; two hook groups of one event and matcher both stay; of a
  file that is one unit the stored one is written, and this laptop's is kept. Where both have another value there is a
  clash, as in any other merge.
- A file of a laptop without records that equals one that the owner deleted on another laptop stays there and is not
  sent (`GET …/deleted`, `lastEntry`). Only a commit with the message `setup` is a delete of the owner's: the laptop
  asks `GET …/history` once for each commit that deleted a file which it has. What a laptop from before D-390 deleted
  is lost, and goes up again.
- A file that is gone here and whose wait of `configDeleteWaitMs` runs is not fetched back meanwhile.

**What is compared.** *Mine* is the shared form of the file on this disk: tokenized (§15), with `\n` line ends, and
without the values that stay here (below). `~/.claude.json` is tokenized with the real paths of the folders alone,
since Claude names a project by its real path (§15.3). *Theirs* is the stored version. The *base* has two parts, both
from the last time that this laptop read or wrote the file: the shared form of what **this disk** held, and the stored
version that went with it. What changed here is the difference between mine and the first part, never between mine and
the stored version. What changed elsewhere is the difference between theirs and the second part. Where the first part
has no value, this disk never held one, and both sides meet there for the first time. The laptop keeps the bytes of the
base for these files; the two parts are the same as long as no value stays here.

**The steps.** The merged version is committed first, with the `{version}` of theirs as the base of the commit. As soon
as it is stored, both parts of the base become mine, and after a clash a copy of the file is kept. So what a person
types before the file is written is measured against his own words, and does not meet older ones of his as a change from
elsewhere. Then the merged version is written, unless the file changed meanwhile: then the next pass merges again. After
the write the first part of the base is the shared form of what the disk holds now, and the second one the stored
version. The base names the commit before it is sent, so a laptop that stops in between knows its own version again,
also when another laptop's came over it. The agent writes `~/.claude.json` all the time. When that file is again as it
was before the write within `setupOldCopyMs`, a program wrote the copy that it had in its memory: that is no change, and
the merged version is written once more, at most `setupMergeRetriesMax` times. It is not written at all while a Claude
Code from before 2.1.259 runs here, which would put back what it read at its start.

| Files | Unit |
|---|---|
| `config/settings.json` | each key path; `permissions.{allow,deny,ask,additionalDirectories}`, `enabledMcpjsonServers` and `disabledMcpjsonServers` are sets; `statusLine` is one value; a list in `hooks` is a set of matcher groups, each known by its event and matcher |
| `config/claude.json` | each MCP server, one value but for its `env` and `headers`, which merge by key; each key of a project that §14.2 lets through, its lists as sets |
| `config/plugins/installed_plugins.json`, `known_marketplaces.json` | each plugin and each marketplace, one value |
| `config/CLAUDE.md` | lines; the whole file above `setupTextMergeMaxBytes` or `setupTextMergeMaxLines` |
| every other file of the class that a person writes | the whole file, by content id, and its right to run |

Values are compared by meaning: the order of keys and of a set, spacing, `1.0` beside `1`, a carriage return before a
line end and, in a text, a missing last line end are no change. A list that is no set, an MCP server's `args` for
example, is one value.

| Mine since the base | Theirs since the base | Result |
|---|---|---|
| changed | unchanged | mine |
| unchanged | changed or deleted | theirs |
| changed | changed to the same | that value |
| changed | changed to another | theirs, and one clash |
| deleted | changed | theirs: a change wins over a delete; in a text with one clash |
| changed | deleted | mine; in a text, theirs and one clash |
| no base: only one side has the value | | that value |
| no base: both have the value, and they differ | | theirs, and one clash; of lines, of sets and of hook groups both |

- **Sets.** What one side added is added and what one side removed is removed, in theirs' order with mine at the end.
- **What is empty.** An object or a list that lost its last value stays, empty, when the side that took it out still
  has it so: a list of plugins without a plugin is still a list.
- **Lines.** Lines that both added at the same place both stay, theirs first. A line that both added there is there
  once. No conflict marks are written, ever: the agent would read them.
- **Plugins.** Of an entry that both changed, the one with the later `lastUpdated` stays, without a clash. The files
  below `config/plugins/{cache,marketplaces}/` go from laptop to laptop, and their deletes do not. When both have
  another version, the stored one stays, without a clash. A marketplace folder with a `.git` of its own is not written.
- **How long the agent keeps conversations** (`cleanupPeriodDays`) goes to another laptop only where it is longer than
  there. With a shorter time, or with none, the agent there would delete conversations at its next start.
- **A clash** names the file and the key path (a JSON pointer) or the lines, never a value. The laptop's whole file from
  before is kept for `setupKeptDays` in `~/.lunafold/kept/`.
- **A file that the agent made again is no change.** A JSON file that is missing, or in which no value of the base is
  left, is filled from the base at once and deletes nothing elsewhere. One line says so, with an undo, and the file as
  it was is kept. The rules that allow something do not come back with it, those that ask or refuse do (D-906). A value
  that every new file gets (a format version, a `$schema`, a project's trust) does not count as left. This takes the
  place of what "Deletes" above says of a file without any value in it. A person can take out the last values too: when
  at most `setupLastValuesMax` are gone, and the objects and lists that held them are still there, that is a change like
  any other. A text that a person emptied is a change; one that is missing is filled again. An empty JSON file counts as
  missing, and where no value is stored none is made.
- **In a wiped config dir** (above) one of these files that is there again is a new one: it meets the stored one for the
  first time, so nothing that it lacks counts as deleted. One that is missing is filled with its rules too. A folder
  whose files all changed counts as wiped here when one beside the two that a machine joins (§13.6) is gone from it, or
  every conversation. Beside a recorded conversation that is still there, or the empty folder of a project where one was
  deleted, they are edits. So is a file that still has more than half of the values or lines of its base.
- **A file that does not parse,** has the same key twice or is no object is not merged, not sent and not written.

**Values that stay on one laptop.** They are no part of the shared form, so no other device gets them, and writing a
merged version leaves them in the file. What stays is a whole unit: a hook group, an MCP server, the status line, one
`env` or `headers` entry, one element of a set, or else the value of a key.

| What stays | How it is known |
|---|---|
| what §14 takes out | keys, passwords, Lunafold's own hooks, the keys that §14.1 drops, everything of `~/.claude.json` that §14.2 does not let through, and a `[redacted]` that an older version left. A unit with a key inside a longer text stays whole |
| a value of this laptop's environment files (values.md §6.7) | wherever it stands, also in a longer text or beside other words: its unit stays |
| a key without a form of its own | what stands beside it says so: a name or an option that ends in a word such as token, secret, password or API key (after a looser one, such as `auth`, the value has to look like a key), an option of one program (`curl -u`), an address that is a key itself (a webhook). So does a word that nobody chose, in an address, an argument, or a value of `env` or `headers` |
| a `false` where a person says yes | `hasTrustDialogAccepted` and the two `hasClaudeMdExternalIncludes` flags of a project. Claude writes a `false` there by itself, so only a `true` travels, and nobody hears of it |
| a path of this laptop | after tokenizing, an absolute path outside `/bin`, `/sbin`, `/usr/bin`, `/usr/sbin`, `/etc`, `/tmp` and `/dev`; one in `~/Library/` or `~/Applications/`; `/mnt/<letter>/`; a path with a drive letter. In a permission rule of a file tool `Read(/src)` is a path in the project and travels, `Read(//opt/x)` is an absolute one |
| a program of one system | in any command of a chain, by its base name. macOS: `osascript`, `afplay`, `say`, `pbcopy`, `pbpaste`, `open`, `terminal-notifier`, `launchctl`, `defaults`, `caffeinate`. Windows: `*.exe`, `*.cmd`, `*.bat`, `*.ps1`, `cmd` and `powershell`, in any case, `wslview`, and a hook whose `shell` is `powershell`. A Linux desktop: `notify-send`, `xdg-open`, `xclip`, `wl-copy`, `paplay` |
| a project outside this laptop's spaces | its key does not start with the token of one. The entry of a link's own path, which Claude does not read, is one too |
| a linked file or folder | `settings.json`, `CLAUDE.md`, `~/.claude.json` or one of the trees is a symlink: never sent, never written over |

- **A place with a value that stays is hidden.** When the stored version has another value there, it stays stored and is
  not written over this laptop's. When this laptop's value goes, the stored one is written. When a shared value becomes
  one that stays, that is no delete for the others. A hook group that stays hides the stored one of its event and
  matcher; Lunafold's own hide none. A unit that the others deleted stays whole when a value in it stays here.
- **A stored value that would stay here** (an older version stored it) is not written, and its absence is no delete. One
  that is a key goes out of what is stored: the first laptop that reads it commits the file without it.
- **A key in `CLAUDE.md`**, a value of this laptop's environment files or what has the form of a key, travels as its
  placeholder, `@@LF_SECRET:<8 hex>@@` (§15.1). The line stays, the file here keeps the value, and a merged version is
  written with the values that this file has. A placeholder whose value is not in this file is a text like any other.
- **What stays is told.** `redactions.json` names each place that keeps a key at home (§14.4), and the other laptops
  show it (§13.8).
- **No echo.** Right after a merged version was written, the file's shared form gives nothing to send and nothing to
  write.

### 13.8 What is back on a new laptop (D-873, D-881)

`app/internal/runtime/restore` holds these rules. `lunafold back` shows them on the laptop (`--json` for programs). With
`--watch` it stays until the owner's work is here, and in a terminal then waits for Enter, which goes on with the last
session, or for Ctrl+C, which ends the screen alone. Without sessions of our own (config.md §3) it names no key, opens
no agent and asks none for its sign-in: it ends when the work is here. The page shows the counts of
`device.status.restore` (stream.md §7.6). A laptop reports it when its state was made at a hub that already had a
project, a session or a setup, and until everything was back once. The first laptop of a hub never does.
`npx lunafold join` ends with `lunafold back --watch` in a terminal, and with status 0 whatever that says.

- **Order.** What the newest session needs to go on comes first, then the other sessions of its project, then every
  session, newest first. The subagent files (the lazy set, §13.2) of all of them come last, in the same order. A
  session that runs or is open on another machine stays there and is only counted.
- **What counts as here.** A project: all its files that are stored are on this disk. A session: its resume set is. The
  setup: every stored file of the config class that this laptop takes. A tool: it is installed. A protected file whose
  newest version waits for review (§10.4) is here.

| State | True when |
|---|---|
| you can go on now | the files of the project used last and its newest session are here, of those that can come |
| your work is here | every project, every session that can go on here, and the setup are here |
| everything is back | the tools and the subagent files are here too |

- **Only true counts.** Nothing is counted before the hub's lists were read. A state is never shown before it is true,
  and a count of what is here never goes down on a screen that is open: a project that was here once stays counted
  while a new file of it comes. What is still to come can grow, since other machines go on working. Work that comes in
  later takes back the second and the third state. The first one stays, with the project and the session it was said
  of, until a newer one is here. A time left is shown only while the speed is steady.
- **Only true words.** While something cannot come, the states say "that can come". When a newer session is open on
  another machine or cannot come, the newest one that is here is called that, and not the last one.
- **A session that its agent would delete here,** or that was deleted here before (§13.3), is no part of a count: the
  page has it, and it comes when it is opened. Without sessions of our own an old one comes when the agent keeps
  conversations for longer.
- **What cannot come** is no part of a count: it is one line of its own with its reason. Told this way are a file or a folder
  that this disk can never hold (§8.1: the rules `windows_*`, `disk_refused`, `name_collision` and `symlink_unsupported`,
  D-1531); a session whose folder is not in the linked one any more, or whose copy on this disk is of a folder outside
  the linked one, since nothing is written over that copy; the projects whose environment files wait for another laptop, with
  what they wait for (values.md §10.6); a key of the setup and a file with a key in it that stay on another laptop, from its
  `redactions.json` and `skipped.json` (§13.7), unless this laptop has something at the same place; and npm tools
  (agents.md §5.1). Of more than two of one kind on one laptop only their number is told. What failed has one line with
  its one fix.
- **Projects made ready, and Homebrew's tools** (environment.md §11, D-905). They count for
  the third state alone: "your work is here" never waits for an install. `Tools` then has Homebrew's tools too, and
  `Projects ready` stands under it. A project whose install failed or waits for the owner's Enter stays in "all" and has
  its line, and so does not hold back "everything that can come". The time that is left is that of the downloads: with
  only installs to come there is none, and a line says what installs now. A project's databases count for its "ready"
  (environment.md §11.7).
- **The hub is asked beside the screen.** The names of sessions, the other devices and their environment files come from
  it at most every `restoreAskMs`. A view waits `restoreAskWaitMs` for that and then shows what it knows. `--watch` asks
  the daemon every `restoreScreenMs`. It waits `daemonStartingMs` for one that just started, and `daemonGoneMs` for one
  that is gone, as during an update.

### 13.9 Two sessions out of one (D-1101)

While Lunafold's own sessions are off, two computers can both have gone on with a session. Once the stored conversation
is to replace a copy with words of its own (§13.4), and no program has that copy open, the computer does three things in
this order:

1. **The copy becomes a session of its own**, written beside the old one: a new id, the title with the computer's name
   (`Fix the login (My PC)`) where the agent keeps titles in the session's file, and the session's `tool-results/` and
   `file-history/`. The files of its helpers are not copied: they stay on this disk under the old id.
2. The stored conversation takes the old place (§13.3). The first step takes its time, so the computer asks once more
   before this one whether a program has the session open. A later pass does it then.
3. The new session goes up like any new one and comes to every computer. It is in the agent's own list.

Each step can be cut by a crash, so doing it again finds what is there:

- **The id** is made from the old id, this computer's id and the first line that only the copy has: no clock, and not the
  length of the text. A second try, also with a longer copy, therefore gives the same id. When a session of that id is
  here that begins with the whole copy, it is that one, whoever went on in it. When it is neither that nor the beginning
  of the new text, the id is made from the whole copy.
- **The adapter writes it** (`SessionSplitter`, agents.md §1). It changes the id wherever the agent's files name their own
  session, and adds the title in the agent's own way. A signed block (`thinking`) keeps every byte. A session of another
  one that a line names stays as it is.
- **A session that cannot be split**, because its adapter cannot or says `not_supported`: its lines go to a conflict
  branch before anything replaces it (§13.4 step 1), as with Lunafold's own sessions on.
- The files on the disk keep their values. What goes up passes the same filters as every session.

## 14. Sanitization and redaction (config class only)

Transcripts and other session files are **not redacted** (they must stay byte-exact apart from path tokens; their
credential-like fields are enums, digests, UUIDs and an email, claude-state.md §8). Those of older sessions are the
exception (§13.3, D-878). The agent namespace is sensitive: the web page never renders raw transcript records, only
canonical events.

Every config-class file is sanitized before upload; a file that does not parse is not uploaded (the stored copy stays)
and the device reports the error. With its first pass after a start a laptop makes the files of §14.1 and §14.2 and the
two plugin lists again, changed or not. When the result is another one than its own stored version (§13.7), it replaces
that: so what a newer version of Lunafold drops leaves the stored copy, and then the machine's file, too. Over another
laptop's version, or where nothing is stored, it sends nothing: that copy is cleaned once its own laptop is updated.

### 14.1 `config/settings.json`

1. Drop keys `apiKeyHelper`, `awsAuthRefresh`, `awsCredentialExport`, `customHeadersHelper`, `otelHeadersHelper`.
2. `env`: drop the entry (name **and** value) when the name is a credential variable (`ANTHROPIC_API_KEY`,
   `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_OAUTH_REFRESH_TOKEN`, `CLAUDE_CODE_USE_BEDROCK`,
   `CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_FOUNDRY`, `AWS_*`, `GOOGLE_APPLICATION_CREDENTIALS`, `ANTHROPIC_PROFILE`,
   `ANTHROPIC_FEDERATION_RULE_ID`, `ANTHROPIC_ORGANIZATION_ID`, `OPENAI_API_KEY`, `CODEX_API_KEY`,
   `CODEX_ACCESS_TOKEN`) or when the name or value is secret-looking (§14.3);
   also drop `CLAUDE_CODE_TRANSCRIPT_LOCAL_GC` and `CLAUDE_CODE_SKIP_PROMPT_HISTORY` (they would trim or stop the
   transcripts Lunafold syncs, CR-32), and `ANTHROPIC_BASE_URL` and `ANTHROPIC_CUSTOM_HEADERS` (they belong to an LLM
   gateway, whose credential stays on the laptop: with the address alone a machine's Claude would send its own login
   there, D-358). All these names are compared without case: Windows looks a variable up in any case, and a PC's settings
   go to every device. The machine's materializer sets `cleanupPeriodDays` to at least `historyRetentionDays`.
3. `hooks`: drop matcher groups whose handler command is the `lunafold` binary (Lunafold's own hooks never run on the
   machine); tokenize the rest.
4. Tokenize every string (hook commands, `statusLine.command`, paths).
5. On the machine, the materializer joins `permissions.allow`, `permissions.deny`, `permissions.ask` and
   `permissions.additionalDirectories` with the machine's own entries (§14.6): what was allowed on the machine itself
   survives the next config sync, and what a laptop's settings no longer have goes (D-906).

### 14.2 `config/claude.json` (allowlist from `~/.claude.json`)

`{ "mcpServers": {…user-scope servers, sanitized…}, "projects": { "<tokenized path of a project inside a space>":
{allowedTools, mcpServers, enabledMcpjsonServers, disabledMcpjsonServers, mcpContextUris, hasTrustDialogAccepted,
hasClaudeMdExternalIncludesApproved, hasClaudeMdExternalIncludesWarningShown} } }`. Nothing else is copied (no
`oauthAccount`, `userID`, `machineID`, `knownAccounts`, caches, counters). MCP servers: `command`, `args` tokenized;
`env` and `headers` entries with secret-looking names or values removed. Every string of the config class (MCP
`command`, `args`, `url`, `env`, `headers`; hook commands; `statusLine.command`) is scanned with §14.3: a secret-looking
`args` item or command word is replaced by `[redacted]`, URL userinfo and secret-named query parameters are stripped
(reason `url_credentials`), and each removal is recorded in `redactions.json` (SEC-2). The machine merges this into its own
`~/.claude.json` (machine-owned keys untouched). It joins a project's `allowedTools`, `enabledMcpjsonServers` and
`disabledMcpjsonServers` with its own entries, and takes the other keys above as the laptop has them. A project that is
gone from the laptop's file counts as an empty one (§14.6). A project that is kept on one computer is not "inside a space":
its path and its entry are not in this file for as long, unless they were stored before (§13.7).

**An MCP server whose command is Lunafold's own never leaves a computer and never arrives,** for the user, for a project and
in every agent's settings (`mcp_servers` of Codex too): the last part of the command's path is `lunafold` or `lunafold.exe`, in
any letters, behind `/` or `\`. Lunafold writes that entry on each computer itself (config.md §7), and on a server its tools
are not there. What stands beside it goes on as before.

### 14.3 Secret detection

- Names (case-insensitive regex): `(api[_-]?key|token|secret|passw(or)?d|credential|private[_-]?key|auth|cookie|session[_-]?key|access[_-]?key)`.
- Values: `sk-ant-`, `oat01-`, `oat02-`, `AKIA[0-9A-Z]{16}`, `ASIA[0-9A-Z]{16}`, `gh[pousr]_[A-Za-z0-9]{30,}`,
  `github_pat_`, `xox[abprs]-`, `-----BEGIN [A-Z ]*PRIVATE KEY-----`, `FlyV1 `, `fm2_`, `lfd_`, `lfa_`, `lfp-`,
  `AIza[0-9A-Za-z_-]{35}`, and any JWT-shaped value `^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.`; added by SEC-2: `sk-proj-`,
  `sk-`, `sk_live_`, `rk_live_`, `glpat-`, `npm_`, `pypi-`, `hf_`, `ya29.`, `GOCSPX-`, `xoxe-`, `SG.`, `dop_v1_`, and URL
  userinfo `://<user>:<password>@`.
- Value prefixes match at the start of the value or after a character outside `[A-Za-z0-9_-]` (so `task-x` does not
  match `sk-`).
- `sk-`, `npm_`, `pypi-` and `hf_` are the beginning of ordinary names, too. What follows one of them is a key only with 20
  characters or more, and with a digit or a capital letter among them. `npm_publish` and `hf_hub_download` are names, and
  a rule that forbids one keeps its word (D-923).

### 14.4 `redactions.json` (one for each laptop, §13.7)

`{ "generatedAt": int, "items": [ { "file": "settings.json"|"claude.json", "keyPath": string (JSON pointer), "reason":
"credential_var"|"secret_name"|"secret_value"|"dropped_key"|"lunafold_hook"|"url_credentials" } ] }` — names only, never
values. The places that the merge keeps at home for a key (§13.7) are among them. The web page status shows these as
"needs a secret on the cloud machine" (injecting them is COULD).

### 14.5 Never synced (enforced by every writer)

Keychain items; `<cfg>/.credentials.json`; every `~/.claude.json` key not in §14.2; `<cfg>/sessions/` (incl. `*.key`),
`session-env/`, `shell-snapshots/`, `ide/`, `rm-guard/`, `state/`, `backups/`, `cache/`, `debug/`, `telemetry/`,
`chrome/`, `paste-cache/` (except with the COULD history item), `stats-cache.json`, `mcp-needs-auth-cache.json`,
`device-keys.json`, `remote-settings*.json`, `policy-limits*`, `child-logs/`, `plugins/data/` (opt-in later),
`plugins/synced/`, `known_marketplaces_claudeai.json`, every unknown entry. Unknown entries stay `local` by default
(allowlist). The project never-synced list (§10.3) applies to agent namespaces too: devices skip matching names in
every agent listing, and the router refuses them there with `422 never_synced_path` (no overrides in agent namespaces).

### 14.6 Joining permissions on a machine (D-906 to D-908)

What a laptop's settings no longer allow, no machine allows. What was allowed on a machine itself stays there.

- **The base.** For each file it joins (`config/settings.json`, `config/claude.json`) a machine keeps the stored text
  that it last joined, with its paths written for this machine (§15), and that text's version and content id, in
  `agentstate/base/<file name>` (0600) in its state folder, which the agent can neither read nor write (machine.md
  §1.2). A base counts only while the device's record of the file names the same version and content id.
- **The join** of one list: the stored list in its order, then the machine's entries that are neither in it nor in the
  base. So an entry that the base has and the stored list has no more is taken out, one that only the machine ever had
  stays, and a list, a `permissions` object or a project that is gone counts as empty. Two entries are the same when
  their JSON values are, and `Bash(rm:*)` is `Bash(rm *)`, which Claude Code takes for one rule. An entry that the
  machine had itself and a laptop had later, too, goes with the laptop's.
- **Without a base** that counts (the first start of a version that keeps one, also after an older version ran in
  between; a base or a state folder that is lost; a base that cannot be read) nobody knows whose an entry is. Then
  what allows, `allow`, `additionalDirectories`, `allowedTools` and `enabledMcpjsonServers`, is the stored list alone,
  also for a project that the stored file does not have; what asks or refuses, `ask`, `deny` and
  `disabledMcpjsonServers`, keeps both. The agent then asks once more for what was allowed on the machine.
- **When.** When the stored file changed (§13.6), when the machine's file is missing, and when no base counts for it,
  also if its record says that it is there.
- **The order of the writes.** The machine reads the base and removes it, writes the joined file, saves its record, and
  writes the new base last. Each step is on disk before the next one starts. So wherever the machine stops, it has the
  base that belongs to the file, or none that counts. A base that cannot be removed does not stop the join: it counts no
  more once the record is saved.
- **A disk that refuses, and links.** The joined file is written beside the old one and takes its place. When that
  fails, as on a full disk, the machine writes over the old one, and when that fails, too, it removes it: a rule that
  was taken back never stays. A link where the machine has the file counts as no file: the joined one takes its place,
  and what the link names is not read. A laptop's `settings.json` that is a link itself is stored as a link and takes
  the place of the machine's file, with nothing joined.
- **When a removed rule stops to count.** The agent reads its settings again by itself when the file changes, also in
  the middle of a reply: a command that runs goes on, the next one asks. Before a machine hands a prompt to the agent,
  and before it starts one for a new session, it takes the setup that is stored (`Apply`, §13.6), for at most
  `promptSetupWaitMs`; after that the prompt goes on, and the next pass takes the setup. A removal waits for nothing
  else: not on the laptop, where these files go first, nor on a machine that is still copying a big setup (§13.6).
- **What it does not reach.** A removal counts from the moment it is stored: a laptop that is off or offline sends it
  when it is back, and one whose settings are not the stored ones does not send it (§13.7). A rule in a project's own
  settings files goes with the files of the space (§10.4). A `settings.json` on the machine that is no JSON refuses
  nothing for Claude either, and the joined file replaces it.

## 15. Path tokens and the rewrite algorithm

### 15.1 Tokens

| Token | Replaces |
|---|---|
| `@@LF_SPACE:<spaceId>@@` | the absolute path of that space's root |
| `@@LF_CLAUDE_CONFIG@@` | the Claude config dir (`~/.claude` or `CLAUDE_CONFIG_DIR`) |
| `@@LF_HOME@@` | the home directory |
| `@@LF_AGENT_HOME:<kind>@@` | the own folder of another agent on this device (`codex`: `CODEX_HOME`, default `~/.codex`) |
| `@@LF_TMP@@` | the Claude temp root `<tmp>/claude-<uid>` (`/private/tmp/claude-501` on the Mac; on the machine `/private/tmp/claude-1000` in mirror mode, `/tmp/claude-1000` in rewrite mode, machine.md §1.3; on a PC `%TEMP%\claude`, without a user id, or `claude` in the folder that `CLAUDE_CODE_TMPDIR` names) |
| `@@LF_ESC@@` | a literal `@@LF_` in the data |
| `@@LF_SECRET:<8 hex>@@` | an exact occurrence of one of the uploading device's own secrets (its device token, the agent credential in its agent environment, values of the credential variables of §14.1 and of `signIn.secretEnv` of every agent's profile, the keys that the owner gave its added agents (agents.md §3.12), values of its environment files by values.md §6.7, the key and the tokens in Codex's `auth.json`, read again when that file changes), or text with the form of a token of Claude Code's own login, whose value no device knows: `sk-ant-oat` or `sk-ant-ort`, two digits, `-` and at least 40 of `[A-Za-z0-9_-]` (D-358). `<8 hex>` = the first 8 hex digits of `sha256(value)`; in the files of a session that are tokenized, in tool results (whatever bytes they have), and in the shared files `memory/**`, `agent-memory/**`, `plans/**` and `tasks/**`; restored on download only by a device holding a value with that digest, else left as is (SEC-2). In a session that a laptop sends as an older one (§13.3, D-878) also every other value with the form of a maker's key, or beside a secret name |

Each device builds its **prefix table** from its PathProfile (stream.md §7.7): every token's path as configured and its
`realpath`, plus `/tmp/…` and `/private/tmp/…` variants on macOS for `@@LF_TMP@@`, each in NFC and in NFD (a disk can
have the name in the other form), sorted by length, longest first.
Detokenizing uses the device's configured (first) path per token; tokens it does not know are kept verbatim. Explicit
secrets shorter than 8 bytes are not tokenized; a credential variable's value counts as a secret only when a §14.3
detector matches it or it is at least 16 bytes. A string that is the path of a file or folder in a space keeps its
names, also when one of them looks like a secret: they are in the store as they are, and an agent finds a session by its
folder.

### 15.2 String transform

- **tokenize(s)**: (1) replace every `@@LF_` in s with `@@LF_ESC@@`; (2) scan left to right; at index i, if
  (i = 0 or s[i−1] ∉ PathChar) and a prefix p from the table matches at i and (i + |p| = |s| or s[i+|p|] = `/` or
  s[i+|p|] ∉ PathChar), replace p by its token (longest match wins) and continue after it. PathChar =
  `[A-Za-z0-9._~+@%-]`.
- **detokenize(s)**: scan left to right for `@@LF_`; `@@LF_ESC@@` → `@@LF_`; a known token → the device's path; an
  unknown token → left as is.
- **After `file://`** (D-575) a path prefix is matched, and written back, as it stands in an address: each space, control
  byte, byte above 0x7E and each of ``"#%<>?\`{}`` as `%XX` in capitals. A path there that is written in another way is not
  replaced, so the guarantee below holds. Codex writes the folder of each command as such an address.
- **On a PC** (D-858) the same steps hold, with these differences:
  - A prefix matches with `\` or `/`, letters A to Z in any case, also behind `\\?\`, as Git Bash writes it (`/c/…`),
    after `file://` (`/C:/…`, where any byte can be `%XX`), and by its short or real name. `C:` starts no path right
    behind a letter, a digit, `/` or `\`, and neither does `/c/` behind a PathChar or a drive (`D:/c/…`). A path with
    doubled `\\` and a UNC path are not found.
  - The folder of a session, and each one between it and its known folder, is a prefix too, as it was typed and as it is
    on the disk. The stored text has the disk's letters, or for a link the folder that it leads to.
  - Each `\` that separates names of the path behind a prefix becomes `/`. Behind `C:\` every `\` does; behind `C:/` none
    in front of one of `[](){}*?!#$&;`, where it is an escape; behind `/c/…`, after `file://` and in a stored text none.
  - That path ends at a control character, a quote, one of `<>:|`, the next token or known folder, and a `\` that
    separates nothing. In a sentence it also ends at `*`, `?` and a space, unless the next word goes on with a separator
    inside it. Right behind a quote it goes to the closing quote, and a text that begins with a path is one path to its
    end, unless a name before a space has an extension or an option follows (`User.php should be`, `check --all`); when
    something of the above is in the way, it ends as in a sentence. A separator right in front of a space, a quote or
    another separator is not part of the path.
  - A token is written as the configured folder with a capital drive letter. The path gets `\` in `sessions/**`, in
    `history/**` and in a text that begins with `PowerShell(`, `cmd ` or `cmd.exe `, else `/`. Right behind a `/` or `\` it
    is written as `/c/…`, after `file://` as an address. With a `\` behind it that another computer stored, it takes the
    first of `C:\`, `C:/` and `/c/…` in which it ends there again.
  - Of two keys of one object that would become the same, one changes: the one that this PC itself writes, else the first.
  - The relative paths of a rewind record (keys of `trackedFileBackups`, and `trackingPath` of `file-history-delta`) are
    stored with `/` and have `\` on a PC.
  - The guarantee there: tokenize(detokenize(x)) = x, but for a `\` in such a relative path, and for a path right behind a
    drive (`D:`) with a `\` behind it that separates nothing.
- Guarantee: detokenize(tokenize(s)) = s on the same device, except that the text of a Claude login stays a secret
  token (§15.1); tokenize is applied to every JSON string value **and every object key** (e.g. `~/.claude.json` project
  keys, `file-history-snapshot.snapshot.trackedFileBackups` keys).
- Not rewritten: file-history backup file names (they hash the original absolute path and are referenced explicitly),
  symlink targets, `.git`, non-JSON files (markdown, scripts, tool results).

### 15.3 JSONL and JSON files (line-wise, lossless)

1. Split into lines on `\n` (no line-length limit; transcript lines over 24 MB exist: stream, never `bufio.Scanner`
   defaults). A trailing line without `\n` is incomplete: not uploaded until complete (except at the final flush after
   the writing process exited).
2. Lex each line as one JSON value. Unparseable lines (or invalid UTF-8) pass through **byte for byte**.
3. For each string token (keys included): decode, transform, and if the result differs, re-encode it with the
   JS-compatible encoder; every other byte of the line is copied verbatim (key order, numbers, whitespace, unknown
   fields untouched). A line with no changed string is byte-identical.
4. JS-compatible encoder (what `JSON.stringify` produces): `"`→`\"`, `\`→`\\`, U+0008 `\b`, U+0009 `\t`, U+000A `\n`,
   U+000C `\f`, U+000D `\r`, other U+0000–U+001F → `\u00xx` (lowercase hex), lone surrogates → `\udxxx` (lowercase);
   everything else literal UTF-8 (no `\/`, no HTML escaping, no U+2028/U+2029 escaping).
5. Whole JSON files (`settings.json`, `meta.json`, …) use the same token-level transform.

### 15.4 Appends, rewrites and truncation (device side)

- Per tracked JSONL file the device keeps a checkpoint `{localSize, tailHash (SHA-256 of the last min(65536, localSize)
  bytes before localSize), logicalSize, remoteVersion}`.
- **Append** (size grew and the tail hash still matches): transform only the new complete lines, append them to the
  logical file, re-chunk from the last chunk boundary, commit with `base: {version: remoteVersion}`: the version that this
  copy grew out of, never the one that is stored at that moment (§13.4, D-600).
- **Rewrite** (size shrank, or the tail hash differs: tail truncation after a streaming error, set-aside replacement,
  local GC): re-transform the whole file and commit it as a new version (unchanged chunks dedupe), where §13.4 lets it go
  up. The tailer then
  recomputes the file's event keys, compares them with the keys it emitted (`GET /v1/sessions/{id}/event-keys`,
  files-api.md §10.4) and emits one `retract` event for keys that disappeared (stream.md §8.5).
- **Materialize** (download): detokenize; if the local file equals the previously materialized content (size + tail
  hash), append only the new lines in place (opened as §5.4 allows); otherwise write a temp file and rename. Never while a local process has the session
  open (§13.3).
- **Open compaction** (CR-8, D-409): Claude Code writes a compaction in several records, a `compact_boundary` first and
  its summary (`isCompactSummary`) later. From the last boundary on, a transcript is open while neither the summary nor
  an `assistant` record follows it (an `assistant` record means that the agent went on, whatever the summary looks
  like). An agent that starts from an open one can lose its whole context. So a device takes a transcript only up to an
  open compaction, whatever asks for it: the background pass, an upload request, a grant, a release or a conflict branch
  (§13.4). It neither stores the rest nor sends its events, and the pass after the summary takes all of it. A release's
  flush waits up to 5 s for that (handoff.md §2.1 R4). No agent starts from an open one either. Before an agent starts
  from this device's own copy, because the device takes the session back or because the last agent ended under the same
  lease, the device cuts the copy at an open compaction, never while a process has the session open (§13.3). When
  somebody said something behind that compaction, the copy goes to a conflict branch first (D-600). A stored transcript
  that a device from before D-409 left open is put in place only up to it, and the holder's next upload replaces it.
- Runners never set `CLAUDE_CODE_TRANSCRIPT_LOCAL_GC`.

## 16. Project-directory name encoding (`enc`)

Input: the absolute cwd exactly as the agent process will see it (the `realpath` of the directory on that device; on
macOS NFC-normalized). Computed per device; never synced.

1. `name` = the input with every UTF-16 code unit outside `[A-Za-z0-9]` replaced by `-` (a non-BMP character becomes `--`;
   no Unicode normalization beyond the input rule).
2. If `len(name) ≤ 200` → `name`.
3. Else → `name[0:200] + "-" + base36(abs(h))`, where `h` is the 32-bit signed Java `String.hashCode` over the UTF-16 code
   units of the **input path** (`h = h*31 + unit`, int32 wrap-around), `abs` computed in 64 bits (so −2³¹ → 2147483648 →
   `zik0zk`), base36 lowercase. Maximum length 208.
4. Linux only, when `len(result) > 143` and creating a 144-character name under `<cfg>/projects` fails with
   `ENAMETOOLONG`: `name[0:126] + "-" + sha256hex(input)[0:16]` (143 characters).
5. `CLAUDE_CODE_PROJECT_DIR_NAME` (only with `CLAUDE_CONFIG_DIR`) overrides; Lunafold never sets it.
6. Windows only: the input has the disk's own letters (§15.2). A folder under `<cfg>/projects` that differs from the
   result in letter case alone is used as it is, since Claude Code keeps the letters that the folder was typed with.

Lookup of an existing session never relies on `enc`: scan `<cfg>/projects/*/<sid>.jsonl`. For names longer than 200
characters, the Claude CLI (Bun) and SDK (Node) hash differently, so an existing directory with the same first 200
characters is reused. Test vectors (A2 MUST): `contracts/examples/state/EncVectors.json` (schema `EncVectors`) holds a
≤ 200 path, a 250-character ASCII path, a path with `é` (NFC and NFD inputs), a path with an emoji (non-BMP) and an input
whose hash is −2³¹, with the expected `output` and `linuxFallback`; both conformance tests check them (IM-18).

## 17. Projects

The owner links one folder, and every project in it shows up by itself: nobody adds one or sets one up (D-380). The
router finds the projects of a space in its index and in the folders of its sessions. Implemented by B1; A1 sends
`movedFrom` (§4.1). In a space with `caseInsensitive: true` folders are compared folded here (§5.3).

### 17.1 What is a project

A project is a folder of the space, its `root` (`""` is the linked folder itself), of one of four kinds:

| Kind | Its folder |
|---|---|
| `repository` | holds a `.git` folder, or a symlink of that name; or a `.git` file that is neither of the two below (its git data is somewhere else) |
| `worktree` | holds a `.git` file whose `gitdir:` ends with `/worktrees/<name>`: a working tree of a repository in another folder |
| `folder` | has no `.git`, and a session was started in it (§17.4) |
| `workspace` | the linked folder itself. With a `.git` at its top it is a `repository` or a `worktree` instead |

- A repository or a worktree inside another project is a project of its own.
- A submodule is no project: its `.git` file names a folder below `/modules/`. It belongs to the repository around it.
- A session that is started inside a project other than the linked folder itself makes no new project: it is that
  project's.
- When the `.git` of a repository goes and its folder stays, it is a `folder` project if a session belongs to it
  (§17.4), and no project otherwise. A `folder` project stays one while its folder is there.
- A folder project inside a repository or a worktree (`git init` in a folder above it) is no project while that one is
  there, and its sessions are that one's. It is back, with its id, when that `.git` goes (D-383).
- What does not sync (§10) is not in the index, so it is no project: a clone in `node_modules/` or in an ignored folder.
- A `.git` folder makes a repository once it holds a `HEAD` or an `objects`, as every one has after `git init`. One that
  is there stays while its `.git` does. A device from before this section leaves empty ones behind: it makes a folder
  that another device renamed or deleted again, with an empty `.git`, for the hooks it keeps in it (§8.1).

### 17.2 The id

An id is `prj_<ulid>`. The router makes it when it finds the project, and never changes it (D-381). The id of the linked
folder itself has the ULID of its space. For everyone else an id is opaque.

1. **An id stays with its place.** A project whose folder or `.git` goes keeps its place as long as the router keeps the
   project (§17.5), and the next project there is that one again: after `git init` in a folder project, after its
   `.git` is removed, after a repository is deleted and cloned again, or restored.
2. **An id moves with its folder.** When a folder is renamed or moved, every project at or below it keeps its id at the
   new place, and what comes to the old place later is a new project. A move is a `move` change of a folder (WebDAV, the
   web page) or a `mkdir` with `movedFrom` (§4.1).
3. **Everything else is a new project:** a clone, a copy, a fork, a folder that came from another disk.

**A `movedFrom` names a folder, not only a place.** It counts when the entry there, before the commit, still has the
version `movedFromVersion`, or is gone, and when there is no `movedFromVersion` (a WebDAV `MOVE` in parts). With another
version, another folder is there by now: that one has the project, and the folder that moved is a new project. When the
same commit gives that place to a third folder, and does not say where the one that is there went, the move counts all
the same: the project there has nowhere else to go. And a project further down in the folder stays at its place when
another writer wrote the entry of its root after `seenSeq`: the device that moved the folder does not have that one, and
its deletes leave it (§4.1).

**The moves of one commit** are read together, against the projects from before it. For each project the move counts
whose `from` is the longest at or above its root. Where two projects come to one folder, the one whose `to` is the
longest has it; the project that was there before gives it up, and is dropped with its name. Then the router looks at
each new place. What came there stays what it was while the `.git` at that place was not written by this commit: that can
still be the one of the folder that was there before, and its own comes later when it is another one. What is still at an
old place (a `MOVE` in parts, deletes that come in a later commit or that the guard holds, files that another device
wrote meanwhile) is no project until the entry of that folder or something in its `.git` is written.

When two devices rename the same folder before they hear of each other, the rename that reaches the router first keeps
the id, and the other folder is a new project.

An id names a project and says nothing about its files. What the owner trusts or approves for files needs a key of its
own, as folder trust has (agents.md §3.9): every device that writes in the space can move an id to another folder.
Environment values and a yes for them are for the project's place, so they move with no id: a move ends them there
(values.md §5.4).

### 17.3 How the router finds them

- **In commits** (D-385). In step 9 (§4.2), in the commit's transaction, the router looks at the paths that changed: a
  `.git` entry; anything written inside a `.git` whose folder is no repository yet; the entry of a folder that is the
  root of a project, holds a `.git`, or is the folder of a session. No device looks for projects, and there is no
  request for it.
- **A `.git` file** is read from the bucket once, after the commit that wrote it, at most `gitFileMaxBytes`. Until then
  a project at that folder stays as it was, and a new one is not there yet, nor a folder project for a session in that
  folder or below it. The list keeps which files are still to be read; a read that failed is tried again at the space's
  next commit and at the hourly maintenance. A file with no `gitdir:` line makes no project. The router keeps the path
  in the file of a worktree, which is one on the device that made it, in the stored list with the project. No answer and
  no message has it.
- **The repository of a worktree** (`mainProjectId`). The `gitdir:` is `<repository>/.git/…/worktrees/<name>`, or
  `<folder>/<bare repository>/worktrees/<name>`. A relative one starts at the worktree's folder. An absolute one is a
  path of the device that made the worktree, with links resolved, so the router looks for the longest end of
  `<repository>` (or `<folder>`) that is the root of a repository or worktree project with the rest of the path in the
  index; that rest can arrive after the `.git` file. It keeps the id it found until the `.git` file names another path:
  git writes the new path into the worktrees of a repository that moved only at `git worktree repair`. With none, the
  repository is not in the linked folder.
- **In registrations.** A registration that gives a session its folder or another one (§17.4) makes the folder project,
  when that folder is in the index and belongs to no project but the linked folder; a folder that arrives later makes it
  in the commit that brings it. A device registers the sessions with the shortest folder first: of the folders without
  git in which old sessions were started, the outermost is the project then, whatever their ids are.
- **After an upgrade.** A router that has no list of a space makes it when it first needs it, from the index (one query)
  and the sessions. Of a session from before this section it knows only where Claude was last, and that makes no folder
  project; the registration that follows does, as for a new session. Each space keeps the number of the last commit that
  its list took in. When it is not the last commit of the space, a router from before this section was back for a while,
  and the list is put right from the index in the same way: what is there is there, what is gone is gone, and a folder
  that was renamed meanwhile is a new project. A list that could not be stored (the rows of the day are used up) is not
  used: made again later it would have other ids. Until it is stored, `GET /v1/projects` answers with that error, a
  viewer gets the sessions without `projects.changed`, and a session keeps the `projectId` it had.

### 17.4 The project of a session

Every session belongs to one project: `projectId` of its summary (stream.md §7.1).

- **The session's folder** is the one it was started in: the `startCwd` of its registration (stream.md §7.5), and
  without one the `cwd` of its first registration. A `cwd` outside of that folder takes its place (a move with `/cd`, a
  resume somewhere else), one below it changes nothing: every `cd` that Claude runs changes the `cwd` it records, so a
  session would else wander between projects (D-384).
- **Its project** is found from that folder upwards, at the first folder that is a project's place, or was one since the
  session was started (its `createdAt`, else its first registration). Of several there, the project that is there now
  comes first, then the last one that moved away since then, then one whose folder is gone. A project that moved away
  before the entry of the session's own folder was written does not count while that folder is there: the session is in
  another folder now, also when it was started before the router heard of the move. For this the router keeps the last
  `projectFormerRootsMax` places of a project and when it left each, and of the older ones those at or around the folder
  of a session that was started by then.
- A project whose folder is gone keeps its sessions, except that those of a worktree go to its repository.
- With no such folder, it is the linked folder itself.

**A session whose folder moved** (D-387). Claude keeps a session under the folder it ran in, so a session stays at the
old path when its project moves. While its `cwd` is not in the index and its project has moved away from there, a prompt
is refused with `409 folder_moved {projectId, from, to}` (files-api.md §10.6), and so is a pick of another device
(§10.7 there): its agent would start in an empty folder at the old path. `from` and `to` are the former and the present
root of the project. A folder project that lies in a repository now (§17.1) counts here itself: they are its own, and
`projectId` is the repository, as in the session's summary.

### 17.5 The list

`GET /v1/projects` (files-api.md §6.1) and `projects.changed` (stream.md §6) carry it, always whole for a space.

- **In it:** the linked folder itself; every project whose folder is there; and one that is gone (`state: missing`)
  while a session that is not archived belongs to it.
- **Name:** the last segment of the root (for the linked folder itself the space's name), or the name the owner gave it,
  which stays through a move. Two projects can have the same name; a list then shows their folders.
- **Order:** by root, in code point order. A client shows a worktree under its repository (`mainProjectId`), and any
  other project under the innermost one around it (`parentProjectId`).
- **Kept:** a project that is gone stays stored while a session belongs to it or was started in it (a worktree that was
  removed), archived or not, and `historyRetentionDays` after it went, as long as its folder can be restored (§7.3).
- **Servers:** `servers` says which servers have the project or a part of it (server-projects.md §6). It is worked out from
  the servers' own lists for each answer, and is no part of the stored list.
- **Limits** (D-389): at most `projectsPerSpaceMax` projects and `projectListMaxBytes` of stored list per space. To add
  one more the router first drops the project that is gone the longest and has no session. With none to drop it adds
  nothing: sessions there belong to the project around, and the status carries the warning `projects_too_many`. When
  moves alone make the stored list too large, the former places go, and no project that is there: the list can be larger
  than `projectListMaxBytes` then.
- **Closed folders** (keep-here.md §5): nothing at or below one is in the list. They stand beside it, in `kept`, with the
  computer that keeps each. The stored rows stay, so a project has the same id when it opens again.
- **Cost:** a space's list is one stored row. It is written once by a commit that changes it, however many projects that
  commit brings. It is read when it is first needed after the router woke, or after a request that it refused.

### 17.6 Devices and routers of other versions

- A device from before this section sends no `movedFrom`: a folder that is renamed there is a new project, and the old
  one is `missing` while sessions belong to it. All else comes from what such a device sends anyway.
- A router from before this section ignores `movedFrom`, sends no `projectId`, and answers `/v1/projects` with `404
  not_found`.
- A reader takes a `kind` it does not know for `folder`, and a `state` it does not know for `present`.

## 18. Signed changes (D-1236 to D-1239)

Implements: A1 (`app/internal/sync/`), B1 (`router/src/control/files/`), A3 (the commands of §18.7 and §18.9). Sources: trust.md §2 and
§3.6; DECISIONS.md §129. **State: built.** Where §1 to §17 say something else about who is believed, trust.md and this section count
(§18.14 names the places). It holds from the first list of machines on (trust.md §14), and no file goes up before that one.

**In one sentence:** a device writes, moves or deletes something on its disk only because of a change that a machine of the list signed
(trust.md §3), that this machine may make, and whose writer had seen what is here. Everything else changes nothing on the disk.

Two words of this section:

- **`K`** of a path: the stamp of the newest change there that this device took, an entry's or a delete's (§18.3). Without one it is 0.
- **Checks out:** steps 1 to 5 of §18.4 say yes.

It holds for the namespaces of spaces. A machine of this version has no agent's namespace (trust.md §6.1): it asks for none, sends into
none, and a head of one says nothing.

### 18.1 What a device sends

Each `put`, `mkdir` and `delete` has `signed` (`ChangeSigned`, trust.md §9), made with the purpose `change` and the day key. Its parts
(trust.md §2.3) come from the change itself:

| Change | kind | content | exec, mtimeMs, bytesFrom, override |
|---|---|---|---|
| `put` of a file, of a link | `file`, `symlink` | `contentId` | as in the change; for a link `exec` is `0` |
| `mkdir` | `dir` | empty | only `mtimeMs`; the others are `0`, empty and `0` |
| `delete` | `gone` | empty | `0`, `0`, empty, `0` |

```json
{"op":"put","path":"work/shop/café.txt","base":{"version":812},"kind":"file","size":6,"crc32":"363a3020","contentId":"2a55…1a04",
 "chunks":[{"sha256":"5891…be03","size":6}],"mtimeMs":1798599999000,
 "signed":{"format":1,"key":0,"by":"dev_…","list":7,"chain":"1d3f9479e0934b37","before":1798500000000,"stamp":1798600000000,"sig":"<86 characters>"}}
```

- **`before` is `K`.** It is never a number that the device did not check itself: a hub that could talk a writer into a higher one could
  have him write over a text that he never saw.
- **`stamp`** is the device's clock in ms, which counts for at most `stampClockMaxMs`. When that is not above `before`, it is `before` + 1 + the
  last three digits of the clock. From there it goes up to the next number whose rest, divided by `stampPlaces`, is the device's place: how many
  machines came onto the lists before it. It keeps that place for good, and nobody gets the one of a machine that left. So no two devices give one
  number, also when they save in the same millisecond or both clocks are behind (D-1669): whoever deletes the one text would seem to have seen the
  other. What a device signs again (§18.8) gets such a number too. Who checks a change does not ask for that rest. A wrong clock makes the number
  large and does nothing else: the next writer goes above it.
- **`mtimeMs`** is never below 0 nor later than the device's clock. The device sees to that before it signs, since the hub changes nothing.
- **`bytesFrom`** is left out when it would name the writer. **`neverSyncOverride`** is sent with each change of such a path: the hub does not
  carry it over any more.
- **One change names one path.** A device sends no `move`, no `copy` and no `recursive`. A folder's delete goes entry by entry, the deepest
  first (§4.1), in as many commits as `commitMaxChanges` asks for. A rename is new entries and deletes, the new ones first, but for a delete that
  frees a name (§5.3).
- **Each folder gets a `mkdir` of its own.** A parent that the hub makes (`autoParents`) has no signature. `movedFrom`, `movedFromVersion` and `seenSeq`
  are not signed: the hub reads them for the ids of projects, and no machine moves or deletes for them.
- **It signs right before it sends,** with the newest list that the hub has taken (trust.md §2.1). A retry sends the same bytes under the same key.
- **It signs nothing that its own guard holds** (§18.7), and nothing on top of what it cannot read (§18.12).

### 18.2 What the hub checks

An honest hub refuses what a machine would leave, so that the writer hears of it. In the order of §4.2:

| Step | Check | Answer |
|---|---|---|
| 1 | the commit comes with a device's token, and `by` is that device. The page, a phone, a file app and an admin token write nothing | `403 forbidden {reason: "unsigned"}`; `{reason: "writer"}`. Before that an admin token hears `{reason: "list"}` (auth.md §13.2), and a page that its feature sleeps (launch.md §3) |
| 1 | the newest list gives a server its files (`files`); `sign` (§18.8) and `neverSyncOverride` come from a computer | `403 forbidden {reason: "rights"}`, for a `sign` also while there is no list yet; a server without `files` hears `waits_for_yes` before that (whole-folder.md §2) |
| 2 | every change has `signed`; no `move`, `copy` or `recursive` | `422 invalid_request {field: "changes", reason: "unsigned"}` |
| 2 | the hub knows the format and the key number | `501 not_supported {capability: "signed"}`: the hub is updated first, as ever |
| 2 | `stamp` is above `before`, and a server's is at most twice `stampClockMaxMs` | `422 invalid_request {field: "signed", reason: "stamp"}` |
| 6 | `base` holds, exactly as today; and **`before` is at least the stamp of the entry that is there, or, with no entry, of the last signed delete there** | `409 conflict` |

- **`base` is the exact state, `before` is "at least"** (D-1214). `base.version` stops two writers at one hub. `before` is for the machines. Were it
  exact here too, a hub whose storage went back would lock each path for good: every machine knows a higher stamp than the hub.
- **What does not check out does not count.** Before the hub refuses for `before`, it checks the signature of the entry or the delete that is
  there, and that its `by` is on the newest list and may write there. If not, only `base` counts. So a change of a removed machine locks no path. The text that is
  replaced goes into the history like any other. The hub looks at no other signature: that would prove nothing to a machine.
- **`result`** (§10.5) and **`wal`** (§18.11) are stored as they came, and they are signed: a hub that sets one, or takes it away, breaks the signature.
- **Git's objects have no `K`** (§18.3), so their changes say `before` 0, and the hub does not look at it for them.
- **An item of that `409`** has `gone` (`SignedGone`, §18.6) when there is no entry and the delete is newer than `before`.
- **The hub stores a signed change as it came.** It clamps no time, adds no field and drops none. What it adds beside it (trust.md §2.3) is
  its own word. `crc32` is one of these: no device decides by it.
- **For good:** the newest signed delete of each path, packed by folder like the index (§1). Not for git's objects.

```json
{"error":{"code":"conflict","message":"…","details":{"conflicts":[{"path":"work/shop/old.txt","expected":{"absent":true},"current":null,
 "gone":{"path":"work/shop/old.txt","signed":{"format":1,"key":0,"by":"dev_…","list":7,"chain":"1d3f9479e0934b37","before":1798500000000,"stamp":1798560000000,"sig":"…"}}}]}}}
```

**What the writer does with a `409`.** It checks the entry or the delete of the item by §18.4 and §18.5. The item's `current` has no pieces: those are
the writer's own when the `contentId` is the same, else it asks the index for that one entry. The same content as its own: `K` moves,
and that is all. Another one: a conflict as in §8, and the next change names the new `K`. One that does not check out is no conflict with
anything: the device sends its change again with the `version` of that entry as `base` and its own `K` as `before`. When the hub refuses that too, its list still
has a machine that was removed here (trust.md §11.3): the change waits until the hub has the removal, the file stays as it is here, and `lunafold status` names it.

### 18.3 What a device knows of a path

- `K` with `by`, and whether it was an entry or a delete, in the device's own records, in the same save as the file (§5.4, §6).
- It moves when a change was taken, when this device's own change was stored, and when both sides have the same content. It never goes down.
- **The record of a file also says who wrote the text that lies here: a server or not.** That is another thing than the `by` of `K`. It becomes "a server" only
  when a server's change put another text here, or this device is a server and wrote it. The same content under a newer stamp, a `sign` and a delete that was not used never make it one. The
  first change of a computer with that content makes it a computer's again, and it stays that.
- **A `K` above `stampClockMaxMs` counts only while its `by` is on the newest list,** and is 0 after that. So is the `K` of a server's delete once the server left (§18.8).
  Else a machine that was removed could leave a number behind that nobody gets above.
- **It outlives the file.** That of a deleted path stays for good, without git's objects. When a folder is another one than before (§9), the
  records of what lies on the disk go and every `K` stays.
- **No number of the hub makes a device forget one.** An `asOfSeq` or a `head` below what it had applied (§6) makes it list the index
  again and ask another machine (§18.10), and nothing else.
- **A hub that went back can be past that number again before the device is there** (D-1586). So the device keeps, in the save of its position, the number of the last
  feed record that it used and a short hash of that one's time, paths and signatures. Its first pull after a start, and after each new connection, begins one record earlier and
  looks at that record again. Another one there, or none, means what a lower number means. That costs one page of the feed with one change at a start, and no listing.
  Before it uses a listing it asks for the record of `asOfSeq` once. Where the feed does not reach back to it any more (`410`), the device lists the index once, and looks at nothing until the next change came.
  - **It is written down before the page is used,** since a pull that ends in the middle has taken a part of it. A commit of its own takes its place only after that look (D-1627).
  - **What had gone up again for that hub goes once more at once,** since it is gone there too. That holds for the first `hubBackAgainMax` times within `fullRescanIntervalS`, and then a path goes up
    again once in that time, as ever. Else a hub that shows another record for each commit would have a device send one file without an end.
  - **No piece counts as there any more** (D-1738). That hub can lack what the one before had. So the device asks for the pieces of a file once more before the file goes up.
  - **The number of its own commit says it as well** (D-1713). A hub gives no number twice. So an answer with one that the device had passed before it sent, or a `head`
    below its own last commit, means what a lower number means. Else a hub that goes back, takes a change and goes back once more to what the device knows
    would have lost that change without a sign. The answer to a repeated `Idempotency-Key` may have an older number.
  - **Its own last commit comes by in its next pull, and the device compares that record every time,** also before it knows of a new connection: the hub can go back
    between the commit and that pull. What stays: a pull that begins behind that record asks for nothing more. When a hub goes back in that moment to a state with higher numbers,
    the device finds it out only when one of its files there is changed again.
  - **That the index has to be listed is saved too,** and is over when it was listed to its end.
  - **The hub gives a number twice then.** So a version that has the number of the one here is the same only when its content is, and which of two versions came first says the stamp.
  - **What waits here for its pieces, and is not there any more, lands.** Then the device asks for it once more, and sends it when the hub has nothing.
- **A page that says "more" and leads nowhere ends the pull with an error,** in the feed as in the index: one without a change that names no later number, or one that names itself, or one before it, as the next (files-api.md §7.1). The next
  pull comes after the usual wait. A listing that ended so counts for nothing.
- **`K` keeps the `before` of its change beside it,** of a file as of a delete: what its writer knew there (§18.5).
- **It holds within one chain of lists.** A computer that was removed and joins again keeps every `K` when it can see that its new list comes after the old one
  (D-1446). A machine that begins to follow another
  first list (`--recover`, trust.md §16.4) drops them all, and meets its folder as if for the first time (§18.10). Else a delete there could
  take a text that nobody there has ever seen.
- A commit in the feed is this device's own when it has the signature that this device made. Else it is somebody's, also with this device's
  id: a copy of its disk, or itself before a backup came back.

### 18.4 What a device does with a change

The same for the index, the feed, one entry, the `current` of a conflict and an entry of the history. In this order, and before the first
byte of it is fetched. The word at the end is the reason that is noted.

1. **It has `signed`.** Else it is not used: `unsigned`. A folder without one is made when the first thing in it lands. An empty one is not.
2. **The format, the key number and the kind are known.** Else `format` (§18.12).
3. **`by` is on the newest list, and `list` and `chain` name one that the device has.** Else it asks for the lists, once in each pull and not before
   every one (trust.md §3.2). Still unknown: `unknown_writer`. Still higher, or another one of the same number: `list`, and like `format` it waits:
   the device signs nothing on top of it (§18.12).
4. **`by` may write there:** `not_allowed`.

   | Where | Who |
   |---|---|
   | a space | each computer; a server that has `files` in the list |
   | an entry with `neverSyncOverride` | computers only |
   | a stamp above twice `stampClockMaxMs` | computers only: a server cannot lock a path with a number that nobody gets above |
   | a folder that stays on this computer only | nobody, whatever the hub says of it (keep-here.md §10). Of a computer it is neither noted nor named: that one may have said "Sync again" a moment ago (D-1629) |

5. **The content is the signed one:** `size` is the sum of the pieces, and `contentId` is worked out from the pieces or the target (§2.3): `content`. Then
   the signature, over this device's own `deploymentId`: `signature`.
6. **The stamps** (§18.5).
7. **All that §5 to §12 ask for.** A signature opens nothing: not a path that never syncs (§10.3), not `.git/hooks/`, not a name that this disk refuses, and a
   server's change of a protected path waits for its review (§10.4). A signed `result` lets a file land that git ignores, and opens no other rule (§10.5). Who wrote it is `by`, and what kind of machine that is says the list.
8. The pieces are fetched, and each has to have its hash, before the file gets its name (§5.4).

**An item that a later one of the same pull replaces** goes through steps 1 to 6 as well, and is not fetched. So the device sees each step of a path
(§18.5). It never asks with `compact=1`.

**What passed steps 1 to 6 before a list took its writer off counts as taken,** also when its pieces are not here yet or a full disk holds it up. When a device takes such a list, it
writes down path and stamp of each change of that machine that passed and has not landed, over restarts too. Their pieces are fetched afterwards, they land, and a computer signs them again
(§18.8). What waits for the review of its owner (§10.4) is the exception.

**One that is not used** stops no other. The position in the feed goes on, and the device notes path, stamp, `by` and reason with its records.
It looks at it again after a new list, after an update of the program, when `K` of the path moves and with each full rescan. Nothing is deleted
or emptied for it, and `lunafold status` has one line for each reason (§18.13). At most `changeNotesMax` are noted: beyond that they are only counted, and
the device lists the index again for them.

**What a command on another machine made,** also a result that somebody named, is a change of that machine: signed by it, never by the computer that asked for it, and
checked here like all others.

### 18.5 Which one is the newer

`S` is the change's stamp, `B` its `before`.

| Here | The change | What happens |
|---|---|---|
| a file, link or folder with `K` | `B` ≥ `K` | it lands, by all rules of §8.1: a file that changed here since becomes a conflict copy |
| | the same content with a higher `S` | only `K` moves. Nothing is written |
| | `S` ≤ `K`, but for the next row | **older: not used** |
| | a file or link with the `before` of `K` < `S` < `K` and another content, not in `.git` | **nobody who wrote `K` saw it: both stay.** What is here becomes a conflict copy, the other one lands, `K` stays, and the device sends it again on top (D-1626) |
| | `B` < `K` < `S`, a file, link or folder | **neither saw the other, both stay:** what is here is kept beside it first, as a conflict copy that this device signs, and then it lands |
| | `B` < `K` < `S`, a delete | not used: its writer never saw what is here. `K` moves to it, and the device sends its file again on top |
| | `S` = `K` with another content | neither saw the other: both stay, as above |
| a file that this device never sent | a file or link | the same content is recorded. Else both stay (§8.1, §9) |
| | a delete | the file stays, and goes up on top of it |
| nothing, and `K` is a delete | `S` > `K` | it lands |
| | `S` ≤ `K`, but for the next row | not used: an old version of a deleted file never comes back |
| | an entry with `before` of that delete < `S` < `K`, when that `before` is not 0 | **nobody who deleted saw it:** it lands, `K` stays, and the device sends it again on top of the delete (D-1589) |
| nothing, and `K` is an entry that the disk lost (§9) | `S` ≥ `K` | it lands: the very one that was here, too |
| nothing, nothing known | any | it lands |

- **A server never takes a computer's text away for good.** When `by` is a server and the record does not say that a server wrote the text that lies here (§18.3), what the
  change replaces or deletes goes into `kept/files/` first, and only then the change lands. The `by` of `K` is not asked: a server that signs the same text once more, or
  a delete that is not used, would make that a server. So a server that was taken over can fill that folder and lose nobody a text. For git's objects: §18.11.
- **Two changes of one path in one pull, of which neither saw the other:** the first one is fetched too, and becomes the copy. A delete that comes after them in the same pull waits until both are here.
- **At one time, on two computers:** the hub takes the first. The other one gets the `409`, puts its own text beside it under a name with its own name
  from the list, and takes the first one. Both texts are on every machine.
- **An honest hub never shows "neither saw the other"** but after its storage went back. One that lies can make it so, by giving each of two
  machines only its own change. Then both texts stay as well, on both. The copy's name (§8) then has the machine and the time (UTC, from the stamp) of the
  change that was here, so every machine makes the same one, with the same content.
- **What "at least" cannot see: a step that was hidden.** A hub can keep a change from a writer, who then writes twice. The second one says a `before`
  above everything, and its writer still never saw the hidden text. So: when `B` is above `K`, and the way from `K` to `B` was not shown here
  (changes that check out, each with the stamp of the one in front as its `before`), then **what is here goes into `kept/files/` first**, and then it lands. A delete
  does the same. No question, and no second file in the folder. In a feed without holes every step is there, so nothing is copied in normal work.
- **The way can come in several pulls** (D-1745). A change that waits here, such as for a command (§8.4), for git or for room, knows where the way to it began, also after a restart when only
  its name waits. A change after it goes on from there. What waited for a command is fetched by its name when that ends: when steps are missing then, the feed is read first, and only what it does not show either is hidden.
  This device's own change that comes back in the feed is where the way to the next one begins. The delete of a server is a step like the others, though it counts for nothing once that server left the list (§18.4).
  The applied position stays in front of the first step of what waits for git, for a program or for room, so a restart reads all of them again.
- **A wait never makes a way out of what had to be put away** (D-1750). When a step has what is here go into `kept/files/` or beside it, such as one of a server or of a machine that was lost, and that step waits, the way
  ends there. What comes on top of it later, alone, has the same put away first, as when both come in one pull.
- **Of two changes of one path, the older one waits on until the newer one is here** (D-1751), also when the line breaks in between.
- **The index shows the newest change of a path alone,** and so does a question for one name. While that one waits here, the folder counts as being where the last change of the path that is here left it (D-1753): nobody hears that it has one
  in between, and no command that needs that one begins.
- **Known and left** (D-1626): a change that is made on top of one from a clock that is ahead says that its writer had seen everything below that number. An older text that he
  never saw can then go from the folders. Look for it in `kept/files/` and among the older versions at the hub (§18.9).
- **`kept/files/`** is `~/.lunafold/kept/files/<UTC time>/<path>`, on a server `/data/state/kept/files/`. It gets a copy, on the
  same disk too, and the file stays at its place until the new version takes it (D-1447). No room for it: the change waits as on a full disk (§8.1). Never for a single object of git (a whole repository: §18.11), nor when the content is the same.
  A version that no machine of the list signed gets `.not-signed` at the end of its name there, so that nothing opens it by its kind.
  - **It is written as the space is** (§5.4): from an open handle of the folder, every step in it made or opened without following a link. Where a link, a file or the same name stands in the
    way, it takes a new `<UTC time>`. A link that is kept is moved or made as a link and never opened. `lunafold restore` reads and writes there in the same way.
  - **It stays until the person has seen the line about it** (`replaced`, §18.13), and `setupKeptDays` after that. "Seen" is as with the news of trust.md §11.4: a person read
    `lunafold status` in a terminal, never an agent or a program. On a server, where nobody looks, the days begin at once: each computer keeps its own.
  - **The line goes once it was read** (D-1755), at the next look and without a wait. What came less than `valuesLookIntervalMs` before the look, or while a round still held its line back, can be on no screen
    yet, so its line stays for the next look. A look of which the status is older than that, such as with a hub that is slow to answer, says nothing. `lunafold status --watch` is such a look once its last text
    stood on the screen for that time. What is kept after that begins a new line with a count of its own. On a server it goes `jobReportMs` after the last change. The files and their days do not depend on the line.
  - **These days are counted, not read from the clock** (D-1587): the time that the file sync ran on this machine, at most `fullRescanIntervalS` between two looks. Something goes when both are over, the counted
    days and those by the clock. So no clock empties the folder too early, however wrong it is and for however long. It stays longer on a machine that is off or asleep for a part of the day, and
    after a clock that was wrong. The log says so once in each run.
- **The hub shows less than this device knows:** the entry that is there now is older than `K` or does not check out, or there is none and no signed
  delete of it. The device keeps its file and sends it again, `before` = `K`, on top of what is there. For one path at most once each
  `fullRescanIntervalS`. When somebody deletes the file before it went up again, the delete goes up on top of what the hub shows. An older item in the middle of a feed says nothing: a newer one follows. **Over an entry of a machine that was taken off, a server sends nothing
  by itself:** its own text can be the older one, and a computer has to keep and name the other one first (§18.8, 3).
  **What the hub showed there was never here** (D-1748). The device notes only where that entry stands. When the hub tells the truth after all and a newer entry checks out, the file here is no edit of it: both stay, and the
  older text never goes up as if its writer had seen the newer one.
  **The note holds only as long as it is true** (D-1758). It ends with the first entry that counts, and what goes up later names that one. It never has a text, also not for a file that was deleted here while the hub
  still shows it: a new file with that very text goes up like any other. While the drive of the path is away, the note deletes nothing (§9). Where a server's change waits for the owner's answer (§10.4), nothing goes up again from
  that path before the answer.
- **A folder that the hub lacks holds up only what goes into it** (D-1620). `409 parent_missing` for a change whose folder is not in the same commit means that the
  device takes a folder for sent that is not there. It asks for that folder, what goes into it waits for the answer, and the rest of the commit goes at once. A signed delete of the
  folder is read as every other one. Where there is neither the folder nor its delete, the hub lost it: the folder goes up again, and so does all that this device had sent into it and
  that is not there any more.
- **A delete that the hub forgot goes up once more** (D-1701). Where the hub shows a file that was deleted here, the file is not used. When the delete had seen that version (`S` ≤ `saw`), it goes up again with `before` = `K`, on top of
  what is there, for one path at most once each `fullRescanIntervalS`: a computer that was off has that file still, and nothing else would take it away there. A version that the delete had not seen lands, as the table says, so no
  text goes that nobody here knew. Each device does it for its own delete, and a computer for that of another computer. **Nobody does it for a server:** in the name of a computer its delete would take a text away that nobody keeps first.
  In `.git`, for a result and for a `-wal` whose database is here it is not sent, and the file stays at the hub.
  Until it went up, what the disk opens at that name under another spelling is still the other name's (§5.3, D-1766). So a file that comes back at the deleted name is written, also with the very text that lies there.
- **What stays after a delete that does not count has no version at the hub any more** (D-1761), also when that delete came as the answer to this device's own change, which then did not get through. So any text that lies there
  later goes up, the one from before the delete too.
- **What the hub only says moves no file** (D-1630). The `op` of an item, the device that the welcome names and the reason for a refusal have no signature. None of them alone renames,
  moves, copies, gives back or takes away a file: only a signed entry or a signed delete does. At most a change waits.
  - **The `op` of an item is that of its entry.** It is a delete only when there is no entry, and then the signed delete has to check out.
  - **Who a device is stands on its list.** The `deviceId` and the `caseInsensitive` of a later welcome change nothing (D-1631).
  - **A refused change waits,** is named in `problems` (config.md §3), and goes again after the next pull, which brings what an honest hub means, then as `uploadRefusedRetryMs` says. That is so for `case_conflict`
    when this device knows no entry whose name differs in case alone, `dir_not_empty` for a file when it knows of nothing in that folder, `not_git_authority`, `mass_delete_guard` on a computer, and for every
    delete that gets a word about folders. When it knows such an entry, §5.3 and §8 go on. A folder that is not empty comes back without the files that were deleted here.
    A new folder that is refused again and again holds up its whole commit, as long as there is something new in it: the folder can be one that got another name here, and the deletes of the old names must
    not go without it (D-1735). The status says that the commit failed. Another name for the folder, or the hub's yes, ends it.
  - **`locked`** makes no conflict copy at a flush (§11.3). The file waits, and no lock holds it up for longer than `fileLockMaxTtlS`.
  - **`not_found` for a delete, and a `409` with neither an entry nor a signed delete,** end it only when the index shows nothing there either.
  - **In `.git` no change goes with `base: {"any": true}`** (§12.3): it names the version that it goes over, so a commit that nobody here saw is met and kept.

### 18.6 Deletes, folders and moves

**What is missing is no delete:** not in the index, not after `410 feed_expired`, not after a first copy that was cut (§6), not after "Sync again"
(keep-here.md §7). Only a `gone` that checks out deletes. A recorded file without one stays, and goes up again as new.

- **`gone` in the index.** Each page of `GET /v1/ns/{ns}/index` has the signed deletes of the paths that it covers, in the same order, for paths without
  an entry, and for a path whose entry is of a machine that is not on the list any more (D-1628): nobody counts that entry, and the delete below it is what a new machine needs to know. `"gone": [SignedGone]`, `SignedGone` = `{path, signed: ChangeSigned}`. Path and signature are all that a delete is. In the feed, in a history
  and in `GET …/deleted` the item of a delete has `signed`.
- **A folder's `gone`** takes the folder when nothing that syncs is in it any more (§8.1). What the writer did not name stays, with its folder.
- **A rename that arrives in part** leaves the file twice, or, when only its deletes come, on the machine that moved it. A writer
  sends the new names first, and the hub keeps that order.

### 18.7 Many deletes at once

The limits of §9 hold, and **the deletes wait on the machine that made them.** A signed delete at the hub could be used at any time, with or without a
yes. So the guard comes before the signature:

1. The device adds up its deletes over `massDeleteWindowMs` itself. The limits are its own defaults, and the hub's settings count when they are stricter.
   The share is of the files outside `.git/**` that it has records of itself (§9), never of a number of the hub. Deletes from a time that is not here yet, of a clock that was ahead, count as made now.
   A file whose content goes up under another name in the same round is a move. One whose content stands at another path of the hub, neither deleted with it nor waiting, does not count: it is of a rename
   that was cut after its new names went up (§18.6), or a second copy. When the others are too many it waits with them, so that all of a folder comes back (D-1633).
2. What is over them is written down with its paths and their `K`, over restarts too. Nothing of it is signed or sent. The files stay on all other
   machines, the paths stay as they are here, and everything else goes on. No clock ends it. `options.clientGuard` is not sent any more.
   Another version at such a path does not end it either, such as the same file signed again (§18.8): the delete waits on, for a yes to that one. It ends with the yes, with `Bring them back`, with
   a signed delete of the path, and when the file is here again.
3. **On a computer** the person answers. `lunafold status` and the icon say it, and the page of trust.md §13 asks: `Delete 1,240 files on all your machines?`
   `They are in work/shop in ~/dev. Older versions stay for 30 days.` with `Delete them` and `Bring them back`. `lunafold sync confirm` opens the same question.
   - **The yes** needs the finger or the password: purpose `deletes`, `with: yes`, by this computer's own yes key, for this computer alone, `{"spaceId", "count", "sha256"}`. `count` is that of the files; `sha256` is that
     of all paths, the folders too (D-1448), as the lines `<K> <path>` and a line feed, in the byte order of the paths. Then the device signs each delete. A path that changed since is not among them:
     it stays, as in §18.5.
   - **The folder** is the one that the status names. Files of several have the first two and how many more there are: `music, photos and 3 more folders in ~/dev`.
   - **`Bring them back`** (`lunafold sync reject`) is a click. The files come again from the hub.
4. **A server has no yes.** Its deletes wait there: `A big delete waits on gpu-box: it deleted 1,240 files in work/shop. Your other machines still have them.` To delete them, delete them on a
   computer; the server then hears of it and stops waiting. To bring them back: `lunafold sync reject` on the server, which a computer can start with
   `lunafold run --older-files`: a start there ends while such deletes wait (jobs.md §13.11). `lunafold sync confirm` says there `Only a computer can say yes to this. Delete the files there.`

**The hub's own guards** (`server_threshold`, `mass_change`) stay as §9 has them, for the commits of a server alone: a server that keeps to this section
never reaches the first one. The hub keeps such a commit as it came. It is a wall against a server in the wrong hands, not against the hub. To a computer that answer is a refusal like any other
(§18.5), and a `confirmed` of the hub ends no change of a server: what the feed does not show signed after it goes up again.

```json
{"spaceId":"spc_…","count":1240,"sha256":"9e23…d602"}
```

### 18.8 Signed again

One more kind of change in a commit, for computers alone. It touches no file on any machine.

**`sign`: this is right, and I stand for it now.** `{"op": "sign", "path", "base": {"version"}, "signed"}`. The entry keeps content, time, number and history,
and gets this signature: a new `stamp`, and every other part is that of the entry. With `base: {"absent": true}` it is the
signed delete of the path that is signed again. The feed says it as a `put`, `mkdir` or `delete` whose entry has a lower `version` than the
record; no history lists it. No lock refuses it. It costs what a commit costs, and it can wait: the
hub answers `503 platform_quota_exceeded` when only `doWaitReservePercent` of the day is left (§2.5).

```json
{"idempotencyKey":"01KDQ…","changes":[
 {"op":"sign","path":"work/shop/a.txt","base":{"version":88},"signed":{"format":1,"key":0,"by":"dev_…","list":8,"chain":"9b1f0c2d3e4a5b6c","before":1798500000000,"stamp":1798600000001,"sig":"…"}}]}
```

**After a machine left the list** (trust.md §3.5, §18), so that a new computer still gets what that one wrote:

1. The computer that removes it first reads the feed to its head, for at most `removePullMaxMs`: **the changes and their signatures, no pieces.** What passes steps 1 to 6 of §18.4
   then counts as taken, however long its pieces take. So a computer that was off for a week does not send its old texts over the newest ones of the machine that it removes. Without an
   answer of the hub, or when the time is over, the question says which of the two it is (trust.md §18).
2. After the new list it signs again each current entry of that machine that it took itself: its content is the one of its record. `before` is
   `K`. All of them get one stamp, so a database and its `-wal` stay together (D-1449): **both are signed in one commit, or neither is** (D-1585), and a `409` for one stops both. So these come at
   the end, when the whole index was read. With a database that has no `-wal` any more the signed delete of the `-wal` is signed again too, also one of a server. A `-wal` that is there and that
   this computer never took goes into `kept/files/`, and the database goes up once more, as this computer has it. **What waits for `lunafold review`** (§10.4) it has not taken: the yes to that review signs it, and nothing before. **A kept delete it signs again only when a computer made it.** A delete
   of a server that left counts for nothing any more, its `K` neither: a computer that was off then sends its file once more, and the file is there again. That is better than a
   delete that empties it there, under this computer's name and without a copy. That is so too when somebody made the file again before the walk, and the hub shows the delete no more.
   A server forgets it with the list, since it signs nothing again.
3. Where the hub has something of that machine that nobody took, and this computer has a file there, **it first puts the other text into `kept/files/`,** and
   then sends its own (§18.5). Without room, or without the pieces, that path waits. Where this computer knows a change that came after that text, by one who had seen it, there is nothing
   to keep: when a hub that went back shows the old text again, its own goes up again at once.
4. Where it has none, the entry stays at the hub as it is. Nobody deletes it, and no machine uses it. `lunafold restore <path>` brings one out (§18.9).
5. The computer names both for `historyRetentionDays`, and for as long as it did not run for a day since: `gpu-box wrote 3 files before it was removed, and no machine took them.` Of a server also what it deleted and a computer had written:
   `gpu-box deleted 12,000 files before you removed it. They are in ~/.lunafold/kept/files/.`

**After a machine was lost** (trust.md §16.1): the recovery code took it off, and nobody of the list was there to do step 1. The list names it in `lost`.

- Its changes then pass steps 1 to 6 of §18.4 with the rights that it had on the last list with it: those of a computer, and those of a server with `files`, but no
  delete of a server. So they land, wait for a review or lose as if it were still there. A protected file (§10.4) of a lost or removed computer that waits here when the list comes needs no yes, as before; one of a server does.
- **It saw nothing that was signed after the list that took it off** (D-1696). Whatever its `before` says, it counts here as the `at` of that list at the most, in the rules of §18.5 and in `K`. So a text
  that is newer than the loss stays, also on a computer that was off for a month and when somebody else has the keys of the lost one by now.
- **Its deletes count, and take no file without a copy** (D-1696). Nobody can tell a delete from before the loss from one of whoever has the machine now. What is here goes into `kept/files/` first, and the
  commit of a git ref gets a name of its own as after a server's delete (§18.5); then it goes, and one line says so (§18.13). Without room for the copy the file stays. Nobody signs such a delete again, so each machine makes its
  own copy. To count none of them would bring back every file and every branch that the person had deleted since the other machine was last on, and send them to all.
- That lasts until this machine has looked at the whole index once after it took the list: with a new computer that is its first copy. The number and the hash of the newest list
  that the code signed by that moment stay in its state; one that a computer signed can still lose its place to another (trust.md §3.4). From then on the lost machine counts for nothing here, whatever the hub shows later, and
  only what waits already still counts, by its sum. A list that comes in the middle of such a look begins another one.
- **The computer that came in with that code signs first and loads later** (D-1695). As soon as it has listed the hub once, before its first copy, it signs again each entry of the lost machine that checks out, as in 2 and
  with the `stamp` of that entry as `before`, or the `at` of the list when that is less. It needs no piece for that: the signature names their hashes. So a file without room, a folder without rights, or a computer that breaks an hour later
  keeps nothing from the next one. git's objects come first, and the refs and HEADs of all repositories last and together. It leaves out a server's file that waits for `lunafold review`, a path where it knows
  something else, and half a database: these alone still count here after that, until the look is done. When the day of the hub is used up it goes on with the rest on the next one, and the first copy waits for nothing.
- What is signed and not on this disk yet is no file of this computer: it lands as a change of the lost machine, and that it is not here deletes nothing.
- Any other computer signs nothing again (2, 3) before its look is done: else its own older text would go over the newest one of the lost machine. Then it does so at once, also for one that was lost before it came.
- What a computer cannot hold or write (§5.3, §5.4) is named there as ever. It is signed all the same, and a later computer that can hold it gets it.

**No half of a database is signed alone** (D-1628). When the hub shows a `-wal` of that machine without its database, it waits while this computer knows the database as an entry, and goes into `kept/files/` else.

**A folder that stays on one computer** (keep-here.md) **is left out** (D-1629): nothing about it goes to the hub, no signature and no name. When a folder syncs again, the walk comes back once more for what it left out.

**A computer that came later, or that met another chain of lists,** saw nobody leave (D-1721). With its first list, and again when it drops what it knew for another chain, it reads in the lists before who is not on the newest one
any more. For these it does 3 to 5 as the others do, so that a file which it brings does not go over the last text of one who left without a copy. Such a file waits for that walk. When the walk is over and this computer has a file
at such a path only later, the walk begins once more, at most once in `signAgainWaitMs`. What the walk kept is written down with its `stamp`, so the file here goes over it also after a restart.

**What waits for a command** (§8.4) **counts as taken from the moment at which it begins to wait** (D-1703), with the change that it waits behind. When its writer leaves the list meanwhile, this computer signs it again like the
rest, once it has landed. So no older text of this computer goes over the newest one of that machine. A result of a server that was signed again before it landed here stays a result of another machine: it lands under a second
name where a file is in its place, as without the removal. An object of `.git` that is here keeps the walk waiting for nothing, and it goes up again with the signature of this computer:
at once, and on every other device in front of the next branch, tag or index that it sends of that repository (§18.11, D-1737).

It begins at once and goes on after a restart. Each other computer looks `signAgainWaitMs` after it took the list (at once when its clock is before the time at which it took it,
D-1587), and signs what is left of what it took itself. So it
gets done when the first one went to sleep. Two at the same moment do no harm: the second gets a `409` with the same content. A computer with new keys in
the list does the same with its own entries.

**After `--recover`** (trust.md §16.4) no entry of before checks out, and the person has said yes to `These files are from your cloud copy. Nobody can prove that they
are as you left them.` That computer, and only that one, only this once, looks at each entry without step 3 and the signature of step 5:
his yes is for the files that the hub has on that day. When the first look at the whole index is over, only what it could not finish still waits, each entry with the content that it had then. Whatever else comes without a signature
is not used, and the file that holds the yes (`state/recovered`) has the id of the space behind it, so a sync database that begins anew begins no second look (D-1702). A hub that breaks off the first look each time keeps it open, and
that look goes on where the hub answers again: until it is over, what the hub shows is believed.

| Its disk | What it does |
|---|---|
| the same content | `sign`, `before` 0 |
| nothing there | fetches the pieces, checks each hash and `contentId`, writes the file, then `sign`, `before` 0. A protected path (§10.4) waits for `lunafold review` first, all of them in one list |
| another content | its own file keeps the name and goes up. The hub's one is put beside it as a conflict copy |

- Deletes of before count for nothing, so a file can come back that was deleted. What never syncs (§10.3) stays out as ever.
- `before` is 0 because this computer saw nothing that it could check. A machine of before that joins later has the same content, or both texts stay.

### 18.9 Older versions

An older version comes back when a computer writes it into the folder. That is an ordinary change with its signature. The hub's restore route is
refused for everybody (§18.2), and so is a purge.

- **`lunafold history <path>`** lists the versions that the hub has (§7.1), the newest first: number, time, machine, size. Machine and time are those of the
  signature. One that does not check out has `not signed by a machine of yours` in the place of the machine. For a folder it lists what was deleted in it.
- **`lunafold restore <path> <number>`** fetches that version and checks it as in §18.4, without the stamps. What is here at the path goes into `kept/files/` first
  (§18.5). When it is not what the hub says is current, nobody else may have it, so it goes beside instead, as a conflict copy that stays for good (D-1552). Then the version takes its
  place, in the way of §5.4, and goes up like any edit.
- **`lunafold restore <path>`** brings back a path that is not there: a file as its delete found it; of a folder each file of its last delete, as in files-api.md §8.11 (D-1553).
  With `--all` everything that was deleted in it and is still kept. What is there now is left alone. For a file
  that is there it says `work/notes.md is there. Choose a version: lunafold history work/notes.md`, exit 2.
- **A version that does not check out never goes into the folder.** It is put into `kept/files/`, and the command says where: `No machine on your list signed this
  version. It is not in your folder. Look at it here: ~/.lunafold/kept/files/….not-signed`. In a folder that comes back it is left out and named, and the others come.
- The path has to sync: one that never syncs, that a rule leaves out or that stays on another computer is refused with that reason. A program that has the
  file open, no room, no hub: nothing is changed, and it says so.

### 18.10 A new computer, one that was away, and the question to another one

**One that was off for weeks** gets the new lists first, then the feed, or the index with its `gone`. Its `K` say what is older. Its own edits of that time
are signed when they go up and meet the others as any conflict. When it was removed meanwhile it stops, and keeps all its files (trust.md
§3.5).

**A new machine** has no `K`. It takes each current entry that checks out. What lies in its folder already is recorded when the content is the same, and both stay
when it is not (§9). It cannot know whether the hub shows it an old state. So a computer asks another machine, once after its first copy and once after a `410
feed_expired`. The question goes through the hub, and only the answer is signed.

`POST /v1/devices/{deviceId}/compare` with `{"spaceId", "ask", "after"?}` → `200 {"answer": Signed}`. The hub sends `state.compare {spaceId, ask, after?}` to that device, whose
`ack` has `{answer: Signed}` as `result`. `ask` is an Ask16, time and errors are those of `job.read` (jobs.md §12, §15.6), with `404 not_found` for a workspace or a machine that the hub does not have and `422` for
the computer's own id. `after` is a path: go on behind it. Absent or empty: from the first one.

The answer has the purpose `answer`, and its text is an AnswerText with `of: "compare"`, without `job`:

```json
{"ask":"q7mXv0yJb2n4T8sLwE1cRg","of":"compare","spaceId":"spc_…","after":"","at":1798603605000,
 "result":{"lines":[["work/shop/a.txt",1798600000000],["work/shop/old.txt",1798560000000,"gone"]],"more":true}}
```

`lines` are the paths that the asked machine has a `K` of, in byte order, with that `K`: an entry only while its file is here. Not git's objects, and not a folder
that stays there only. At most `stateCompareMax` lines and half of `wsMessageMaxBytes`. The asker checks the answer as in jobs.md §15.6, and that `spaceId` and `after` are its own.

- **A path with a higher `K` in the answer** means that the hub did not give this computer the newest state there. It pulls and asks again after `busyFileSyncMs`,
  since the other one can be a moment ahead. What is left is named in `lunafold status`, and nothing is changed for it.
- **It asks the computer that said yes to its join,** else another computer that is on. Until one answered, the line says that nobody could compare, and it
  asks again when one is on. A server that has `files` is asked too: its answer can add to what is behind, and never ends that line.

### 18.11 Git and databases

**Git's files** are changes like any other, each with its own signature. §12 stays, with this:

- An old value of a branch, a `HEAD` or an index never comes back (§18.5), and an invented one has no signature. Held back alone, a branch waits for its
  objects as today.
- **Objects,** those of a submodule too (`.git/modules/<x>/objects/`): their name says their content, so they have no `K`.
  - **One that is here is never written over,** whoever signed the change: a `put` with other bytes is only recorded, for a loose object, a pack and every file beside a pack. Only an empty one, which
    a crash can leave, is fetched again.
  - **A delete that a computer signed:** §12, 2 decides whether it goes. No device and no hub keeps such a delete for good, and an object that comes back does nothing.
  - **A delete that a server signed:** a computer passes it over. The object stays there and is not sent again for it: after a `git gc` on a server what it deleted is in its new pack. Git on the computer
    clears it away in its own time. When something that git makes or moves on that computer leads to it again, such as a commit with the text of a stash that the server
    dropped, it goes up once more, in front of that (D-1670): git finds its file there and writes none anew, so no look would see a change. Another server goes by §12, 2.
  - **One that the hub has only from a machine that left the list** goes up once more from a device that has it (§18.8, D-1737). No other device takes it from that machine any more, and a branch that leads
    there would stand on the others without its commit. And an object never waits for the one who goes through what that machine left: it is the same everywhere.
  - **One that this device took, and that git here threw away before its branch came,** is fetched again (§12.2), also when its writer left the list in between (D-1737). That holds for the very version that the
    device took: with the same content, and with the signature of a machine that was on a list. Nothing newer of that machine is used.
- **A commit that loses its last name** by a change of another machine gets one, since nothing in `kept/files/` keeps its objects: `refs/lunafold/conflicts/<machine>/<time>/<ref>` after a step that
  was hidden or after a server's change, a branch beside the other one when neither saw the other (§12, 3). A repository whose delete never saw a branch that is here stays whole.
  So does one that a server deletes, when a computer was the last to move its `HEAD`, a branch or a tag: it comes back on the server. Else it goes, and the objects that no server wrote go into
  `kept/files/` first, together with the refs (D-1460).
  A submodule or a linked worktree that a server deletes waits for the owner instead, as one question (§10.4): the yes counts for all that the server had seen.
- **The git authority** (§12, 3) and the version of a `.git` folder are the hub's word. They decide which side's commit keeps the branch's name and what
  waits. Both commits stay in every case.

**A database and its `-wal`** (§8.3) go up with one stamp, the larger of their two, also the `gone` of an empty `-wal`. They belong together when `by` and
`stamp` are the same, and only then the `-wal` lands beside the database. The hub's `version` does not say it: an old `-wal` beside a new database
breaks it. `sign` gives both one stamp again (§18.8). Both go into `kept/files/` together, or neither does.

**The database says under its signature whether a `-wal` goes with it** (`wal`, D-1625): `true` when a filled one is in the same commit. So a hub cannot leave the `-wal` out in silence, also not for a device that never knew of one.

**Both land, or both wait** (D-1584). The device looks at what comes, at `K` of the `-wal`, and at what the hub has beside the database:

| The database | At the hub, beside it | What the device does |
|---|---|---|
| with `wal` | the `-wal` with the same `by` and `stamp` | both land |
| | anything else: nothing, a delete, a `-wal` of another version or one that does not count | both wait |
| without it | nothing that counts, a delete, or a `-wal` from before the database | it is whole alone, and lands. An old `-wal` there holds up nobody and is not used |
| | a newer `-wal` | both wait: a newer database has to be there too |
| its delete | the delete of the `-wal`, or nothing where `K` of the `-wal` is no entry | both go, into `kept/files/` first where §18.5 says so |
| | anything else | both wait |

- **What says something about the database says it about its `-wal`.** A `-wal` with a stamp that is not above the `before` of the database here is an old one, also where nothing is known of the `-wal` itself. So is every older one
  when the database was deleted here and a new one is in its place: the new one goes up over the pair, which another machine keeps first (§18.5). And no half alone is ever
  "the same text" (§18.5): the rows of a database are in both.
  And the other way round: when a version of the database lands or stays beside the one here (§18.5), the `-wal` with the same `by` and `stamp` counts too, also where `K` of the `-wal` alone is
  newer (D-1741).
  A `-wal` that the device asks for, because only its database came, is judged as one that comes by itself (§18.5): when its writer had not seen the rows that are here, both pairs stay, and the one that
  was here becomes the conflict copy (D-1743).
- **A `-wal` never lies alone because of a device** (D-1625). One whose database is not here lands only with it or after it. Only a file that begins as no `-wal` does (`37 7f 06`) is one like any other.
- **While they wait nothing of them is written or removed here,** and the device names them once: `unsafe_path {path, rule: half, database: true}`, with the reason and what to do in its message.
  It asks for both again after a pause that grows to `fullRescanIntervalS`, at once in a full rescan, and with every change of one of them. When the hub has both, they land and the
  warning goes. When a machine that has the database writes in it, its next version has both halves again, and ends the wait everywhere. That version goes up while the device waits, when the hub has the one that is here.
- **No device deletes a `-wal` at the hub because it is older than the database.** The delete goes up only in the commit of a version of the database that has no `-wal`, and that
  commit always has it when the hub shows one, also an old one. It never waits alone for the person (§18.7).
- **A `-wal` never goes alone.** When it goes and the database beside it stays the same, both are in `kept/files/` first. When the database is
  deleted and the hub says nothing of its `-wal`, or still shows it, both go into `kept/files/` together, and the device says that the `-wal`
  is gone.
- After a stop between the two halves of a landing the device fetches the half that is missing. It counts for no delete here.

### 18.12 What a program does not know

An entry or a delete with an unknown `format`, `key` or `kind`:

- It is not used, and nothing here is deleted, emptied or moved for it. The file from before stays as it is and can be worked with.
- **The device signs nothing on top of it,** neither a change nor a delete. An edit here stays here and waits. It counts in
  `UnsentPaths`, so no start takes it for sent.
- A folder that holds such a thing is not deleted, also when nothing else is in it.
- One line: "Update Lunafold", and what it means when there is nothing to update (§18.13). After the update the device looks at all of them again.

**Ready for encrypted pieces.** The key number `0` means that contents are as they are. Later a piece can hold encrypted bytes: its hash, `contentId`, the pieces
and all of §18.1 to §18.11 stay the same, since they speak of the stored pieces alone. `size` and `crc32` then get fields of their own for what the
reader sees. So nothing may take a hash or a size of a stored piece for one of the text. Old and new entries can lie side by side. Before
names can be hidden too, these places have to stop reading them at the hub:

| The hub reads | Where |
|---|---|
| paths | order, prefixes and folders of the index; case and never-synced rules (§5.3, §10.3); projects (§17); history and "recently deleted"; locks; closed folders; the names of `.env` files |
| contents | the page's view, downloads and zip (files-api.md §9) |
| link targets | the zip and the page |

### 18.13 What a person reads

One line in `lunafold status` for each reason, with the number and up to three names. The device also reports it as the warning `change_not_used`,
details `{spaceId?, reason, count, paths, deviceName?}` with at most 20 paths.

**A name stands there only when this device has something at that path itself, or when the change is signed well by a key that a list of its chain ever had.** Else the line has the number alone: an
agent reads it, and a name that the hub made up could be an order to it. A delete that is not used, of a path where nothing is, has no line at all.

| `reason` | Line |
|---|---|
| `format` | `Update Lunafold: 4 files were changed by a newer version. Nothing here was changed. If this is the newest one, somebody may be in your Cloudflare account.` |
| `unsigned`, `content`, `signature` | `Your hub sent 5 changes that no machine of yours signed. They were not used, and your files are as they were.` |
| `unknown_writer` | `3 changes are from a machine that is not on your list. They were not used.` On the computer that removed it, for what nobody took: `gpu-box wrote 3 files before it was removed, and no machine took them. To see one: lunafold restore <path>` For those that this computer's own went over: `… They are in ~/.lunafold/kept/files/.` |
| `not_allowed` | `gpu-box changed 2 files that it may not change. They were not used.` |
| `list` | `Your hub holds back the list of your machines, so 3 changes wait.` |
| `older` | `Your hub showed an older state of 12 files. Your newer ones stay and go up again.` For a file that was deleted here: `Your hub showed 1 file that was deleted here. It was not used.` |
| `replaced` | `Earlier versions of 12 files stay in ~/.lunafold/kept/files/ for 30 days. (a, b, c and 9 more)`, of one `An earlier version of 1 file stays in ~/.lunafold/kept/files/ for 30 days. (a)` The file itself can be gone by now, or have another name. A file counts once, as far as its name is known (at most 20 are), and a database with its `-wal` is one. No list that is too long leaves this line out. Until the person has read it (§18.5). For what a lost computer deleted (§18.8), a line for each of them: `MacBook Pro deleted 12 files before you removed it. They are in ~/.lunafold/kept/files/ and stay 30 days. To bring one back: lunafold restore <path>` |
| `behind` | `MacBook Air has newer versions of 12 files than your hub gave to this computer.` |
| `not_compared` | `No other computer was on, so nobody could check that these files are the newest.` |
| `opened` | the line of a folder that the hub alone calls open again (keep-here.md §10) |
| `deletes` | `A big delete waits on this computer: you deleted 1,240 files in work/shop. Your other machines still have them. Delete them there too: "lunafold sync confirm". Bring them back: "lunafold sync reject"` |

### 18.14 What it replaces in §3 to §17

| § | Says today | With signatures |
|---|---|---|
| 1 | page and WebDAV write a space | nobody without a key does |
| 3 | `deviceId` is the writer; no tombstones | `Entry.signed`; `by` is the writer, and `deviceId` is only shown. The hub keeps signed deletes |
| 3, 6 | `data`, `wasData` make a device leave a path alone | not read (data.md §8) |
| 4.1 | folded deletes, `move`, `copy`; the hub drops `bytesFrom` and clamps `mtimeMs` | not used; the hub changes nothing |
| 5.3, 8, 11.3 | a refusal of the hub makes a conflict copy | only when a signed entry that the device knows says the same (§18.5) |
| 6 | what a new listing lacks is deleted; a lower `asOfSeq` drops the state | §18.6, §18.3 |
| 7.3 | the page and a device restore by the route | §18.9 |
| 8 | names with `deviceName` | the name on the list |
| 8.1 | "Sync again" goes by `deletedSeq` | by signed deletes with `before` ≥ `K` |
| 8.3 | one version; an old `-wal` is deleted at the router | one signer, one stamp, and a signed word whether there is a `-wal`; both land or both wait, and nobody deletes a `-wal` for its age (§18.11) |
| 9 | a device's held commit lies at the hub, which applies it | §18.7. For a server's commits that the hub's own guard holds it stays |
| 10.1, 10.4 | the writer's kind from the hub's list of devices | from `by` and the signed list. In the history only versions that check out count (D-879, D-906) |
| 10.4 | a reject restores by the route | the computer sends the version that it had, as a change of its own |
| 10.4 | the message of a commit names the version of a settings file that a laptop went over (D-906) | not read: it is the hub's word. A server puts nothing back into the file: what it had allowed itself goes into `kept/files/`, and the agent asks once more (D-1588) |
| 10.4 | a laptop reads the version before from the history, to see whether a rule was taken back | only the text that its own record names; else its file goes, as one that takes a rule back |
| 13 to 16 | conversations, memory and the setup of agents | asleep: no machine asks for them or sends them |
| 17 | projects | the hub's word: names, cards, order. No machine writes or deletes for it |

### 18.15 What a hacked hub can try

Each row is a test on the fakes: the hub does the left side, and the right side is what the machine does. In all of them every other file and
every other change goes on.

| The hub | The machine |
|---|---|
| changes a byte of a piece; the pieces of an entry and leaves `contentId`; the size, the target, `exec`, the time, the path or the namespace | not used: `content`, `signature`, or the piece is refused |
| gives a change of another workspace | `unknown_writer`, or `list` for a machine that is on both: its list there is another one |
| gives a `Signed` of the purpose `start` as a change | `signature` |
| names a computer as writer of a server's or of its own change | `signature`. A false `deviceId` beside a good signature changes nothing |
| shows version 1 again after version 2, in the feed, the index or a `409` | `older`; the file stays and goes up again |
| shows a file again after its delete | `older`; nothing is written |
| invents a delete; leaves a file out of the index; answers `410` and an empty index | the file stays |
| shows an old signed delete after the file was made again | `older`; the file stays |
| hides a delete or a change | nobody notices at once; a comparison names it (§18.10). A file that then goes up again is there twice, never gone |
| gives each of two computers only its own change, and later both | both texts stay on both, and the copy is there once |
| hides A's change from B until B wrote twice, then gives A only the second one; the same with a delete | A's text is in `kept/files/`, then it lands |
| gives a new database with an old `-wal`, without one, with the real old delete of one, or with one that nobody signed, also to a new machine | neither lands, and the device names the database. Nobody signs a delete for it (§18.11) |
| sets `wal` on a database, or takes it off | `signature` |
| gives a `-wal` and hides its database | the `-wal` waits, and lies nowhere alone |
| gives the first bytes of a database as those of another file | the piece is read whole and has to have its hash |
| says "more" in a page of the feed or of the index, and gives nothing | the pull ends with an error and comes again after the usual wait |
| hides a server's version of a settings file from the computer that deletes it | the computer asks for that one path, and the person is asked |
| gives a server's change of a folder that stays on this computer, or one with `neverSyncOverride`, or of a server without `files` | `not_allowed` |
| says that such a folder is open again | the computer that keeps it goes on keeping it, and no other one sends its copy (keep-here.md §10) |
| gives a change of a machine that was removed, or hides the list without it | `unknown_writer`; `list` when what others sign names a higher number |
| shows two machines two lists of one number | `list`: neither uses what the other signs, and nothing here changes |
| says "stored" and stores nothing | the file is on this disk; the comparison of another machine names it |
| names an invented delete or entry in a `409`, with a high stamp | it does not check out, `before` stays `K`, and nothing is written over |
| applies a delete that the guard held | it has no signature, and the hub never had it |
| gives a false old version to `lunafold restore` | it is in `kept/files/`, never in the folder |
| says `format` 2 | "Update Lunafold", nothing else |
| goes back to `asOfSeq` 5 | the index is listed again, every `K` stays |
| goes back while a machine is off, in the middle of a pull or right before a commit, and is past that one's number when it comes | the same: the last record that it used is another one |
| names another text, or an older one with its real signature, as the settings file before a permission was taken back | the permission is gone on the server too |
| says that the folder has a million files, or that 100 % may be deleted | the guard goes by its own count and limits |
| sends a change without `signed`, from the page, a phone, a file app or a restore | `unsigned` |
| sets `result` on a file that git ignores, or takes it off a named one | `signature`; the file does not land, and is named |
| names a path that is a sentence, in a change that nobody signed | the line has the number and no name |
| says `delete` beside a signed entry | the entry lands; the file stays |
| refuses a change with any code, for this path or for a folder, the repository or a private file | the change waits and is named; nothing has another name, comes back or goes |
| says to a delete that nothing is there, and shows the file to others | the delete waits, and goes when the hub takes it |
| locks a file for a year | it waits an hour at most; a flush makes no copy |
| holds a server's edit as if it were many deletes, and says `confirmed` without having stored it | the edit goes up again |
| says in the welcome that this device is another one | nothing: a delete that waits stays one, and a server's rules wait for the review |
| leaves an object of git out of the index | it stays on every disk, a server's too |
| says later that the space folds names | both files keep their names. A computer that joins while it says so can get a conflict copy of its own, and no text is lost |
| names an entry in a `409` each time, and nothing in the index | after some tries the change waits, with what is below it, and the rest goes up |

**With a server in the wrong hands** (it has a day key and the files):

| The server | The machine |
|---|---|
| changes or deletes every file | what computers wrote is in `kept/files/`, the rest in the history |
| signs each file once more with the same text, then deletes it or empties it | the same: a computer wrote the text that went |
| signs a delete with `before` 0, which is not used, then an empty file on top of that delete | the same |
| deletes the objects of a repository; puts other bytes over a loose object, a pack and its `.idx` | the ones that are here stay on each computer as they are, and `git fsck` finds nothing |
| moves a branch and empties its log | the commit from before has a name in `refs/lunafold/conflicts/` |
| signs a link and then a file below it, both in `kept/files/` by a hidden step | the file lies in a folder of its own `<UTC time>`, and nothing is written outside of `kept/files/` |
| signs a change with a stamp near the largest number | `not_allowed`; the path is as free as before |
| signs one with exactly the largest that it may | no other server gets above it; a computer does. When that server is removed the number counts for nothing |
| answers a comparison with "nothing is newer" | the line "nobody could check" stays |

**A machine that is removed:** a computer that was off for a week removes it with many pieces still to come, and the newest texts of that machine land and are signed again; a computer that it left with
the largest number of all as a stamp is removed, and every one of its paths syncs again; a server with an older text sends nothing over an entry that a removed machine left.

**A machine that was lost:** the only computer is gone, and the new one that the code brings in has every file, commit and link of it, signs them again and keeps nothing waiting, also when its first copy was cut,
when its disk is too small for them or when a second one is lost right after it; a server that stays sends no older text over them. The same machine with the answer `I took it out before` gives
nothing. Whoever has it, writes with its keys and has a hub that shows that: what somebody wrote after the loss stays, what he deletes is in `kept/files/` of each computer, and the commits of a repository that he empties are there.
After the one look he gets nothing in any more.

Two with an honest hub: its storage goes back a day, and every machine's newer files go up again, none is locked; and a machine that was removed left an entry
that nobody took, and the next writer of that path goes on.
