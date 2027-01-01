# Big files: what is data, its versions, its bytes on a disk, the data pipe

Implemented by: A1 (`app/internal/data/`, its disk side in `app/internal/data/disk/`) and A3 (the data pipe in
`app/internal/runtime/datapipe/`, who uses a file in `app/internal/data/inuse/`). Shapes: `contracts/schema/data.json`.
Limits are config.md §9 names. Decisions: DECISIONS.md §51.

Who hears of a data set and who gets it is data-moves.md. A device without the capability `data`, or at a router without it,
has no data sets: every file syncs there, or stays on its device, as state.md and files-api.md say, `maxFileBytes`
included. **This whole way is asleep in the programs that people get** (config.md §3, data-moves.md §2.1): only tests wake it.

## 1. Goal and words

A file's size never decides whether it reaches the device where the work is. Ordinary files go through the router, with
their history. **What the router can carry, it carries:** then every computer gets the file, also from one that is off by
now. What it cannot carry is **data**, the big files: they get versions of their own and move between devices in pieces, by
any path that works. No size limit but the disk, and no disk is filled for it.

| Word | Meaning |
|---|---|
| Data | a file that §2.1 calls data. Every other file is **ordinary** |
| Data set | what has a version and moves as one: a big file, or a pack |
| Pack | the small files of one data folder, together one data set |
| Piece | a chunk of state.md §2.3 |
| Copy | a version of a data set on one device |
| Origin | the device where the data set first appeared |
| Home | the device that made the current version |

## 2. Which files are data

### 2.1 The rule: the first row that fits

| # | A regular file | Is |
|---|---|---|
| 1 | on the never-synced list (state.md §10.3), also under a laptop's override; or left out by a built-in default, a `.lunafoldignore` or the list of git's own files (state.md §10.1, §10.2, §12) | never data: state.md decides |
| 2 | in Git LFS's store, under the name Git LFS gives it: `.git/lfs/objects/<2>/<2>/<64 hex digits>` | data |
| 3 | any other in `.git/`; in `.lunafold/`; protected (state.md §10.4); one of an agent's files in a project, such as `CLAUDE.md` or `AGENTS.md` (`projectFiles` of any profile, agent-profiles.md §2); or one that steers git or the sync by its name: `.gitignore`, `.gitattributes`, `.lunafoldignore` | ordinary; a pack of git's, `.git/objects/pack/pack-<hash>.<ext>`, over `maxFileBytes`: data a session needs |
| 4 | tracked by git, and `.gitattributes` gives it `filter=lfs` | data when it is over `maxFileBytes`, or the router has no room for it, or it is data already; else ordinary, or by rows 7 and 8 when git ignores it |
| 5 | tracked by git, over `maxFileBytes` | data a session needs |
| 6 | tracked by git and not ignored; and any file of a repository whose index the device cannot read for certain | ordinary |
| 7 | ignored by git, in a data folder or a weights file over `singleChunkMaxBytes`, and its name is no private one | data |
| 8 | ignored by git, any other | stays on its device |
| 9 | over `maxFileBytes`; or already data; or of `dataMinBytes` or more, or a weights file over `singleChunkMaxBytes`, when the router has no room for it | data |
| 10 | any other | ordinary |

- **The router has no room for a file** when its missing contents, with `blobOverheadBytes` for each, are more than the
  router's `roomBig` (files-api.md §5). The file sync asks and decides that, and the data layer takes its word. While the router
  does not answer, such a file waits and nobody says anything of it. A router that tells no `roomBig` has the room. A file
  that did not fit is asked for again (data-moves.md §4.5).
- **Tracked** means in git's index, with skip-worktree and intent-to-add entries. The device reads the index file itself
  and never runs git, which can run a program that the repository names. It is not certain of an index with a version or
  a required extension it does not know, a split index, a checksum that does not fit, a name over `pathMaxBytes`, or more
  names than it can hold. Nor is it certain of an index that is missing beside objects, or without a `HEAD`: that
  repository is still on its way here. Nor of one whose `.git` leads out of the workspace. What is data there already
  stays as it is until the index can be read: nothing new is said of it, and nothing of it counts as deleted.
- **Ignored by git** means excluded by step 2 of state.md §10.1 and not brought back by steps 3 and 4. A laptop reads
  its own copy of the rule files, as for uploads (state.md §10.1): a rule that a machine, a web session, an app
  password or the router changed sends nothing new out. What another of the owner's laptops wrote counts here at once,
  as it does there (D-708). Where the owner's unsent rules here gave way to it, both count until the review (D-1174):
  the file sync leaves out what either ignores, so what is in a data folder has to be data. A server with a list of
  projects goes on by the text of a rule file that went with its folder (server-projects.md §3).
- **A file that git tracks while a rule file ignores it** (`git add -f`) is judged by its folder and its name, as if git did
  not track it. The file sync goes by the rule file alone (state.md §10.1) and leaves it. So one file of a data folder that
  is added to git stays with its folder, and any other stays on its device.
- **Git's index alone sends nothing out.** Rows 4 and 5 make data of a file that git ignores only when row 7 fits it too.
  Every writer can change `.git/index` and `.gitattributes`.
- **A Git LFS pointer is not the file.** A file with that filter and less than 1,024 bytes that starts as a pointer does
  (`version https://git-lfs.github.com/spec/`) stands in for content that is not on this device. No version is made of it,
  and it is no delete.
- **A folder git ignores is entered when its own name is a data name, or when git ignores it for the data folder it is
  in:** by a line in that folder, or by one that names it (`data/*`, `data/raw/`). A line such as `logs/` is about every
  folder of that name, so what is in there stays. So does what is in `bin/`, `build/`, `coverage/`, `dist/`, `env/`,
  `obj/`, `out/` or `target/`, whatever its names and sizes. Below a folder that is entered this way every file counts as
  ignored, and a repository cloned there is plain data without its `.git`.
- **A private name** is one of the list `private` of `contracts/examples/state/PathRules.json` without `privateExceptions`,
  such as `*.env`, `token.json`, `credentials` or `cookies.sqlite`, for the file or a folder above it, compared as state.md §10.3
  compares the never-synced list. So is a backup of such a file (`token.json.bak`). Git's line may be there to keep it
  private, so row 7 does not fit it, and it stays on its device by row 8. Where git ignores nothing, the name says nothing.
- **Data that is not data any more was not deleted:** it is an ordinary file by row 6, a rule leaves it out, or a symlink or an
  ordinary folder has its place. The device names it and says nothing of it. The line of an ordinary file stays in a pack until
  the file sync has the file (data-moves.md §4.5).
- **What the owner leaves out of a pack goes at once.** A file that row 1 fits now, such as by a new line in
  `.lunafoldignore`, is not in the pack's next version, which the device says without waiting for anything else. The file
  here stays where it is, and so does the one on a computer that has the rule too. A server moves its copy to the trash. When all
  files of a pack are left out, nothing is said, and every device keeps what it has.
- **A server leaves such a line out too, with its next version.** It gives nobody a file that git has by now or that a rule leaves
  out (§3), so nobody could take a version with that line. When it made the current version itself, it says one without the line
  after `dataSettleMs`, or at once before it stops. The file stays in its folder there.
- **On a server with a list of projects** (server-projects.md) only what belongs to the list is looked at. Nothing is said of
  a big file outside it, whatever its name and size, until its folder joins the list.
- **Symlinks are never data and never followed:** neither the link nor what is behind it moves.
- **A session needs** a file that git there must see, so a new holder waits for it (handoff.md §2.2 A2). It waits for no
  other data.
- Names are compared folded (state.md §5.3): `Data/` and `MODEL.PT` count.

Go: `contract.DataRule`, on the facts that a walk found.

### 2.2 The names

`contracts/examples/data/DataNames.json` is normative. A **data folder** is the outermost folder with one of these names,
looked for from the folder of its repository on (from the workspace's, without one), or `.git/lfs/objects/`. So a
repository that is called `datasets` is none, and two projects in a folder called `models` never share a pack:

- Inputs: `data`, `dataset`, `datasets`.
- Results: `checkpoints`, `ckpt`, `ckpts`, `runs`, `outputs`, `output`, `results`, `wandb`, `mlruns`, `lightning_logs`.
- Either: `weights`, `models`.

A **weights file** ends in `.pt`, `.pth`, `.ckpt`, `.safetensors`, `.bin`, `.gguf`, `.onnx`, `.h5`, `.hdf5`, `.keras`,
`.tflite`, `.pkl`, `.joblib`, `.npy` or `.npz`. Tables, archives and media are data by their size or their folder only.

### 2.3 Data sets and packs

- A data file is a data set of its own, and its path is the file's. There is one exception.
- In a data folder a file is **small** unless it has `dataMinBytes` or more, or is a weights file over
  `singleChunkMaxBytes`. When a data folder has more than `dataPackMinFiles` small files, those that have no data set of
  their own yet are one pack, whose path is the folder's. Big files stay data sets of their own, so the newest
  checkpoint of a long run moves without the others.
- Nothing flips at a limit. A folder that is a pack stays one while it has a small file of the pack, a small file keeps
  a data set of its own once it has one, and a file that is data stays data when it shrinks, until row 1, 6 or 8 fits.
- A small file that grows big leaves the pack and becomes a data set of its own. A device compares a file with its own
  record of that path, whichever data set the record is from.
- **One path can be in a pack and alone:** two devices had the folder before they met, or a file grew on a server, which
  takes no line out of a pack (§4.3). The file's own data set counts then, and no pack touches a file that has one. The
  device whose program wrote the pack's file keeps that one beside the other as a conflict copy, when their bytes differ.
  The others only have a copy of it, and replace that.
- Such a line leaves the pack where a file that goes from it counts (§4.3): with the next version of the device that
  wrote the file, once it has the other one, or of a laptop on which the file's own data set is deleted, renamed or given
  back to the file sync. A device that did not get that data set before has its file in the trash then. Every other
  version keeps the line. The pack stays on a device that has each of its files as a data set of its own.
- **A laptop that made the file's own data set** and deletes or renames it takes only a line along that has a text of that
  file. Any other line is the file of somebody else, which nobody saw there: it stays, and the laptop lacks that file until
  its line changes. So does a line that is newer than the file that went, whoever made that file.
- Where a file with a data set of its own was, the next small file is one again, also in the folder of a pack. So it is a
  conflict with a line that this device has no file of, and does not replace it unseen.

### 2.4 When a change counts

A data file is **settled** when no program has it open for writing (§5.7) and its size and time have not changed for
`dataSettleMs`. Its time alone can say that, but not for a small file that is new in a data folder and older than the
device's last look: it can be the first one of an archive that is being unpacked, so it has to look the same for
`dataSettleMs`. A file that is missing counts as deleted after it was missing that long. When nobody can say which programs have it
open, its size and time decide alone.

- **The next look** comes when the youngest file that a look found has rested long enough, not a whole `dataSettleMs`
  after it.
- **A look now** takes each file as it is, whatever its age, such as before a server stops. One that a program has open for
  writing still waits.
- **A database that a program has open** is no file that will settle soon: a look names it at once as one that stays here
  (`database_open`, data-moves.md §11), and nothing waits for it.
- `changedAt` of a change is when the file itself last changed on this disk, of a pack the youngest one of what is new in it,
  and never a time that is still to come. It says which result is the newest (data-moves.md §3.2).
- The next version of a pack takes what is settled. A file that is not keeps the line it had, and a new one is left out
  until it is. So a log that a training keeps open for a week holds back no other result.
- A pack in a folder with an input name (§2.2) waits for all of its files, since half a dataset is of no use. A file that
  has not settled for `dataShortLivedMs` holds it back no longer.
- **On Windows** nobody can list what other programs have open (§5.7), so time alone decides: a file is settled when its last
  write and its last change on the disk are both older than `dataSettleMs`, a new small one too.

## 3. The manifest

A version is named by its **manifest**: a text that lists the files, and the pieces of each.

```text
lfm1
file 5 - 1797431405000 a b.txt
2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824 5
file 0 - 1797431406000 sub/empty
file 3 x 1797431400000 tool
acba25512100f80b56fc3ccd14c65be55d94800cda77585c5f41a887e398f9be 3
```

- The first line is `lfm1`. Then, for each file, `file <size> <mode> <mtimeMs> <path>` with mode `x` (executable) or
  `-`, followed by one line `<sha256> <size>` for each piece, in order. Every line ends with a line feed. Numbers are
  decimal, without leading zeros.
- Files are in the byte order of their paths, each path once. A path is relative to the pack's folder, or `.` for a data
  set that is one file, so a data set that is moved keeps its manifest. Names are the disk's own: state.md §5.1 holds
  for them but not its NFC rule, since a program looks a dataset's file up by the exact name. A file whose name breaks a
  rule stays on its device, and so does one that Lunafold may not read. The device names both in its heartbeat, with
  the warning `invalid_name` and `details {path, rule, spaceId}`, at most `dataLeftMax` of a workspace. `rule` is the rule of
  state.md §5.1, or `unreadable`, `database` or `database_open` (data-moves.md §11).
- Pieces are cut as every file's chunks (state.md §2.3), so a file's content id follows from its lines.
- The **manifest id** is the SHA-256 of the same text without the `<mtimeMs> ` fields. The same bytes under the same
  names have one id on every device, whatever their times. The example's id is
  `bcb1154d0628c4e96ea296dcd022859421a4f023edad809e1bbaffd41631963a`.
- A reader checks the text against the data set it was told of (id, size, number of files) and stops at the first line
  that breaks a rule. It checks every path itself: `400 invalid_path`, `422 never_synced_path` for the never-synced
  list, `403 protected_path` for row 3 of §2.1. A data set whose own path is in git's stores may hold the names of row 2
  and of git's packs there, and no other: `info/alternates` would lead git to other objects. Both lists are compared with
  the widest fold (state.md §5.3), whatever the reader's disk. A text that was checked once is known by its id after that.

**A device takes and gives only what its own rules call data.** The other side's word is not enough, for each writer can
change a rule file or a name. So the device holds each path of a version against §2.1 as if the file were on its disk,
with its own copy of the rule files on a laptop. A path that a rule leaves out here, that git ignores and no name says is
data, or that git tracks as an ordinary file refuses the version whole: `403 forbidden {path, rule: "kept_local"}`. It is
asked before anything is written, before a file gets the name of a conflict copy (which no line of a rule file names),
and before a manifest or a piece leaves. An index that is not certain refuses nothing.

`contracts/examples/data/DataVectors.json` has manifests with their ids. Go: `contract.WriteDataManifest`,
`contract.ReadDataManifest`, `contract.DataSet.CheckPath`; `sync.OwnRules`.

## 4. Versions

### 4.1 DataSet and DataChange

`DataSet` is the record of a data set:

| Field | Type | Req | Notes |
|---|---|---|---|
| `spaceId`, `path` | string | yes | one record for each path. `path` is a space path (state.md §5) |
| `kind` | `file`\|`pack` | yes | |
| `version` | integer ≥ 1 | yes | grows by 1 with each change of the record and never goes back |
| `manifestId`, `size`, `files` | string, integer, integer | yes | §3; `size` is the sum of the files |
| `origin`, `home` | deviceId | yes | §1 |
| `changedAt` | integer | yes | when the youngest file of this version last changed, by the router's clock (data-moves.md §3.2) |
| `goneIn` | integer ≥ 1 | yes | the last version that a laptop or the origin made. Only such a version takes files out of a pack (§4.3) |
| `deletedAt` | integer | no | deleted everywhere |
| `entry` | integer ≥ 1 | no | with `deletedAt`: the file was not deleted. It is an ordinary one again since this version of its index entry (data-moves.md §4.5) |
| `conflictOf` | {`path`, `deviceName`, `at`} | no | a conflict copy (state.md §8). It stays on the device that made it until somebody asks for it, or a start does (data-moves.md §5.8) |

A device checks a record before it does anything with it, since its ids become names of files: `422 invalid_request` for
one that is not of this form, and the codes of §3 for its path. Go: `contract.DataSet.Check`.

`DataChange` is what a device says about its copy: `spaceId`, `path`, `kind`, `op`, `base` (the version its copy was, 0
for none), for a `put` and a `move` also `manifestId`, `size` and `files`, for a `move` also `from`, for a `put` of a
conflict copy also `conflictOf`, for a `put` of a file that the index has, or had here, `entry` (data-moves.md §4.5), and
for a `put` that is older than a moment `ageMs`, how long ago the youngest of its files changed on this disk
(data-moves.md §3.2).

### 4.2 What a change does

W is the device that made it.

| `op` | When | The record |
|---|---|---|
| `put` | there is none, or it is deleted | a new version, W is origin and home |
| `put` | it has the same `manifestId` | stays: W holds this version too |
| `put` | `base` is its version | a new version, W is home, the origin stays |
| `put` | any other `base` | stays, and W gets `409 conflict` with it: W takes this version first (§5.4), then says what is new after that |
| `delete` | W is a laptop and `base` is its version, or no other device has a copy | a new version with `deletedAt`: every other copy goes to the trash of its device |
| `delete` | any other | stays: only W's copy is gone |
| `move` | W is a laptop or the origin, `base` is its version, and nothing is at the new path | a new version at the new path: other devices rename their copy, and no piece moves |
| `move` | any other | W's copy at the old path is gone, and there is a `put` at the new one |
| `drop` | Lunafold removed W's copy, or W has another tree now that lacks it (§4.3) | stays |

- An answer can be lost. A device says a change until one comes, and takes a record it gets with `409 conflict` for its
  own when it has the bytes of a version that was here before the change: it says the change again on top of that one. The
  same holds for a `delete` that was said of an older version.
- After a `delete` that the others' copies outlive, W's next `put` at the path has the version that was there as its
  `base`: a training that clears its results and runs again goes on from them, and meets no conflict.

### 4.3 Deletes and moves

- **Only a laptop deletes a data set for everyone.** On a machine a delete removes the machine's copy and nothing else,
  also of a file that was made there. So neither `rm -rf data/` in a session nor a training that clears its old
  checkpoints takes a big file from the laptop. That version comes back to the machine with a new start of a command there
  (data-moves.md §8.1), and not by itself.
- A move, and a small file that goes from a pack, count for everyone when a laptop or the origin made them: a rename
  loses nothing, and the small file waits in the trash of each device. Any other device keeps the lines of a file that
  is gone there in the manifest it sends, but for one that it gives to nobody any more (§2.1). The receiver checks it: a
  version that lacks files of the one here, while `goneIn` is not above the version here, takes none of them away. When
  such a file is still one of the data set here, the answer is `409 invalid_state`, and the transfer is tried again: the
  file sync or the rule that let the file go is on its way to this device too.
- A device takes a missing file for a delete only where state.md §9 allows it (root present, readable, not suddenly
  empty, same tree identity), and only while the data set's folder is on the file system it was on: a disk that was
  mounted inside the space and is gone takes nothing with it.
- **What lies outside a server's list was not deleted** (server-projects.md §4): a program moved it into a folder that stays
  on the server. A look finds it there by its inode and its time of birth, and says neither a delete nor a move of it. Its
  line stays in a pack. Once that folder joins the list, it is a move as any other. Once it is gone from there too, it is
  deleted. While a whole folder waits there, nothing is said of a file of it that a program wrote anew there, nor of what
  stands in the folder's old place by now.
- The tree is known by the space's folder and its volume, by the one rule of state.md §9 (D-710). In another tree nothing
  comes from the versions of the old one. A missing data set is a `drop`, and what was kept of it waits in the trash. A
  file that differs has `base` 0, so the current version is placed first and the other file is kept beside it.
- **Another tree** is also a folder on a disk that went back to an older state (state.md §9, D-712), and any folder once this
  device has another device id: it was removed and added again, so what the router knew of its copies is gone.
- **When a workspace is unlinked,** the records of its big files go, and what was kept of files that are still in place. The
  files stay where they are, and the trash keeps its days. Linked again, the folder is another tree.
- Lunafold's own removals and renames are never taken for a program's: each is a **step** that the device's records hold
  before the disk changes and until it shows the result (§5.4). A look passes over the paths of an open step, and no
  others.
- A move is known by the file itself: the same inode, size, time and time of birth at another path. The birth counts
  where the disk has one, since some file systems give the inode of a file that is gone to the next one.

## 5. On a disk

### 5.1 The folder for data that is not in place

Lunafold keeps it in one folder for each file system, on the file system of the space, because a clone, a link and a
rename do not cross one. The first that can be used, always mode 0700:

| Device | Folder |
|---|---|
| Laptop | `~/.lunafold/data/`; else `.lunafold-data/` in the highest folder above the space that is on its file system and that the daemon may write; else `.lunafold-tmp-data/` in the space, which the built-in `.lunafold-tmp-*` (state.md §10.2) leaves out of sync |
| Machine | `.lunafold-data/` in the nearest folder above the space that nobody but the runner can change (`/Users`, `/work`), root's own |

Each device has a part of its own in it, named by its deviceId: a drive that goes from one computer to another holds both,
and neither cleans up the other's bytes. The part holds `keep/` (whole files, each named by its content id) and `partial/`
(what is not whole or not in place yet). What has another name than Lunafold gives in there stays. Manifests are in the
state directory (`data/manifests/`). On a Mac, Time Machine leaves the folder out. A folder inside a space that is on
another disk than the space has none: its files are found and sent, but nothing is kept or placed there
(`501 not_supported`).

**On Windows** it is `~/.lunafold/data/` when that is on the volume of the space, else `.lunafold-tmp-data/` in the space. No
folder above the space is looked at. It is private by its access list, as Lunafold's other folders there (config.md §1).

### 5.2 Every copy is kept

A file that a device settles (§2.4) or places (§5.4) is also kept in `keep/`:

- where the file system has clones (APFS; XFS and Btrfs, `FICLONE`), as a clone. It never changes, and takes no room until
  a program writes over the file in place; then it takes all of its size. So a file that is in place has a clone only
  while the disk has that much free above the reserve (§5.5): else the program would meet a full disk for Lunafold's copy.
  All clones count together, since a program can write over all of them. When the room for that is short, the biggest
  go first;
- where it has hard links only, a SQLite database under `dataMinBytes` as a copy, when the disk has that room above its
  reserve: its program writes in place, so a link would have those changes too, and nobody could send the version that the
  router knows (D-1170);
- else as a hard link, which survives a delete and a rename over the file, but not a rewrite in place. The device drops
  a link whose size or time is not the recorded one once it has read other bytes in it. No link is ever shared by two
  files in a space, and a kept link that is whole stays when another file with the same bytes comes;
- else not at all: a file Lunafold replaces is then moved there. **On Windows it is always so** (D-1144): one copy of each
  file, no clone, no hard link and no hole. A file that is written again while its version goes to another device ends that
  transfer, and its next version begins anew.

A device sends the kept bytes when it has them, so a file that is written again meanwhile does not stop its version. When
the kept file is damaged it goes, and the file in place is read. A device takes a part of a file for a hole only when the
disk names both the hole and the next data: a file that macOS keeps compressed has neither, and its bytes all the same.

**When a Windows PC opens a file.** Windows puts no file in the place of one that any program has open, also when that program
shares everything (D-424, D-433), and many trainings save in just that way. A look at a file, its size, its times and its ID, opens
nothing: the PC asks for them by the name (D-1182). For its content a file has to be open. So what git ignores in a project is
opened there only for a job of jobs.md §13:

| In that project | What the PC does |
|---|---|
| no job | nothing is opened, not for a moment, and the records stay as they are. Only results that are still on their way home are read |
| a start waits | one look. Outside of the results folders (§2.2) it reads what the records do not have yet. In them it only asks whether the files that it knows are still there. What is gone is said as `drop` and never as `delete`: the person made room here, and his other devices keep theirs. `changedAt` is as in §2.4, so an old model is no result of the new job. When anything changed there since the last look, one more comes right before the command |
| a command runs | nothing that is there is opened, and a transfer from there ends before its next piece. What a version brings anew is put in place all the same, for a second command that waits: only the folders on the way are opened, for a moment |
| the last one ended, and has no `endSeq` yet | one look, only at what the disk changed since the job began, and at files that the command only moved: that is a `move`. What is gone in this first look is a `delete`, as everywhere, and counts at once: no second look comes for it, but for a file whose input folder still waits for another one (§2.4). What goes later was the person's own doing and stays unsaid, as without a job; the look of the next start says it |

Two at once: a command that runs comes before one that ended, and that before a start that waits. A path that may not be opened
is unknown, and not gone. **One piece at a time:** whatever reads a file of the space, a look or a transfer, opens it, reads
one piece and closes it, and before and after each piece it has to be the same file, by its ID, size and both times. Else
the reading ends as for a file that changed. A program that the person starts in his own terminal is left alone in the same way.

**What a look on a PC says.** Windows changes a folder that is renamed, and no file in it. So a file that is older than the
job is known again by its ID, size and time, wherever it lies now. The disk has no executable bit (D-425): a file keeps the
one of its record, also under a new name, and one that is written anew has that of its path. A file that could not be read,
since a program has it, is told with its own time and not with that of the look, so the proof of a job waits for it
(jobs.md §13.9). A look in which a command ran in the project, if only for a moment, is no answer for that proof. And a
version that comes is held against what stands in its place: a file of the same size is read there first, one piece at a
time, and asked for only when it differs. What a program writes through a memory mapping moves no time on Windows (D-421).
So it goes out only once something moves the file's time, and each file that a version replaces or removes is read once more
there, when no program has it: one that holds something else than the version here left counts as changed here (§5.4).

### 5.3 A version on its way

- Pieces are written in the manifest's order into a partial file outside every space, named by its content id. Each
  version on its way has partial files of its own, since two versions can bring the same bytes at the same time. A piece
  whose hash is not the manifest's is refused: `422 digest_mismatch`.
- After each batch (§6.6), and when it stops, the device forces what it wrote to disk, and only then saves how many
  pieces it has. So a saved number never counts a piece the disk lacks. After a cut, a sleep, a crash or a restart the
  version goes on at the first piece that is not counted, from any path. Many drives say too early that bytes are on
  disk: after a restart, or when the drive was away, the counted pieces of the one half file are read again.
- **The records are no proof.** They say which version was put here, and a program can have written or removed its files
  since. A file with the content it has in the version here needs nothing only while that content is in `keep/`, or the
  file in place is as the version left it. Else it comes again. So when a device says that a version is whole, every byte
  of it is there, and others may give up their copies on that word. Only while a command runs on a PC is their word taken,
  since nothing there is opened then (§5.2): placing waits for its end, and looks again.
- Another file whose content is in `keep/` is read and checked again, and not fetched. Where a disk keeps no second copy
  (§5.2), the file that lies in its place is read instead, up to the first piece that is another one: with the same bytes
  it is not fetched, and it needs no room. A piece of `workerChunkBytes` zeros is not fetched either: it stays a hole. On a
  disk without holes (exFAT, HFS+) a file grows with its pieces, and its zeros take room as other bytes do.
- A whole file moves to `keep/`. A partial file goes when no version this device waits for names it.

### 5.4 Placing a version

A version is placed only when it is whole, and never over a copy that is in use (§5.7): `423 locked`, and the caller
tries later. The device asks before it prepares anything, again before the first change, and also when it does a step
again after a crash. The first copy on a device waits for nobody. H is the version here before, if any:

| A file of the new version | On the disk | Then |
|---|---|---|
| has the content and the mode it had in H | anything | nothing: a change made here stays and counts in the next version. A missing file is put back, but not where its delete counts (§4.3) |
| is new, or has another content or mode | nothing | it is put there |
| | the file as H left it | it takes its place |
| | the same content already | the file on the disk stays |
| | any other file | that file becomes a conflict copy (state.md §8) beside it. In git's stores, where a name stands for the content, the file stays and the version is refused: `409 conflict` |
| was in H and is not in the new version | the file as H left it | the file goes |
| | a file changed since, or one of another data set by now | the file stays |

There are two exceptions. When a computer's file took over the name of one that this server made (data-moves.md §4.4), the new
version has another `origin` than H, and H has this server as `home`. Then a file of H that another content replaces becomes a
conflict copy as well. And a path can be in a pack and alone (§2.3): a pack leaves out a file that has a data set of its own
here, or that comes with one in the same step.

A placed file has the manifest's mode and time, and the owner of every file Lunafold writes there (machine.md §1.2). A
data set that was deleted elsewhere is a version without files. What was replaced or went is in the trash (§5.6).

"As H left it" compares size, time, inode and time of birth (state.md §8.1), and so does the last look before each rename
(state.md §5.4), whose no-follow handles serve here too. A file that only has another time or inode is read before it
becomes a conflict copy: with the bytes of H, or of the new version, nothing is lost and none is made. A file that goes
has to be the very one. When it is kept already it is only removed, so a program that still holds it does not write into
the trash's copy.

The order, each part on disk before the next (state.md §5.4, D-323): the files, prepared in the data folder; the step in
the records; the renames; the folders that changed; what was replaced, in the trash; the new version and the stats of its
files, which end the step. So a version that cannot be placed leaves no step. After a crash the step is done again from
the start, with the same result.

- A pack whose folder is not there yet appears in one rename.
- Several data sets can be placed as one: nothing of them appears before all of them are whole, and their steps begin
  together. An input folder (§2.2) comes to a device that way the first time, so no program reads a part of a dataset.
- A data set can have another kind than H: a folder became one file, or the other way round. H then goes to the trash
  first, as one of the two names is the folder of the other.
- Two names that this disk cannot tell apart refuse the version whole, and so does a folder or a file that the disk has
  under another spelling: `409 case_conflict`. A name that only changed its case, of a file or of a folder above it, is a rename.
- **A version that a device can never keep under its name** is refused before a byte of it moves, where the device can know that:
  a name that Windows does not take (D-423) or a path that is too long for the disk with `400 invalid_path`, two names as
  above with `409 case_conflict`. `details.path` is the file itself. The router then gives `refused` (data-moves.md §5.4).
- Something that is no file where a file has to go refuses it too (`409 conflict`), and a folder that is a file or a link,
  also a junction (`409 parent_not_dir`). Behind a link not a byte of it moves: `details.blockingPath` is the link, and the
  router gives `refused` here too.
- A folder that this user may not write, or a locked file in the way (Finder's "Locked", `chattr +i`), refuses it with
  `423 locked` before the step begins: half of a version is worse than the old one.
- A version whose bytes are not all here is refused with `409 invalid_state`, and the next transfer looks again for what
  is missing. That includes a missing file that has to be put back.
- While the space's folder is not the tree that the records are about (§4.3), such as in a container that was made anew,
  or where a drive is not connected, nothing is taken, given or placed: `503 unavailable`, until a look has seen it.
- Folders of a data folder that the files which went leave empty go too, the data folder itself as well.

### 5.5 Room

- **Lunafold never writes data that would take a disk's reserve:** `diskReservePercent` of the disk, and at most
  `diskReserveMaxBytes`. Whatever Lunafold brings to a disk leaves it free, not only data: older sessions, the tools of
  a project, npm tools, the workspace on a new computer. One ledger for each disk serves every space on it: room = free
  bytes − bytes promised − the reserve. Where the number of files of a disk is fixed (ext4), `diskReservePercent` of
  them stays free.
- Two file systems are one disk when they have the same size and the same free bytes, give or take a batch
  (`dataBatchBytes`). So it is on an own machine, where `/Users` is a volume and `/work` in the container's own file
  system (machine.md §1.3), and on a Mac with two volumes in one APFS container.
- A version is promised every byte it still has to fetch, each file rounded up to a block of the file system, before the
  first of them is asked for. It keeps that promise while it is paused and across a restart, until it brought nothing for
  `dataShortLivedMs`; then it asks again when it goes on. When the room is not there, nothing is written:
  `507 insufficient_storage {limitName: "diskReservePercent"}`.
- A version that is bigger than the whole disk, or has more files than the disk can have, is refused before its manifest
  is asked for. Above a megabyte the text of a manifest is written only while its disk is above the reserve.
- Other programs share the disk, so the device looks again at each batch. With no room left the version stops, keeps
  what it has, and goes on when there is room. Windows gives a file that grows more room than it asks for, and takes
  the rest back when the file is closed: until then that room counts as free for the version that writes the file.

### 5.6 The trash

- A version that was replaced or deleted here, by a program or by Lunafold, waits in the trash for
  `historyRetentionDays`, as far as it was kept (§5.2). It shares with the files in place what did not change. A `drop`
  that frees room leaves nothing in the trash.
- Of the versions of a path that lived less than `dataShortLivedMs` and that one device made, only the newest waits. A
  checkpoint that is written again every hour costs one copy more, and the version from before stays its full time. How
  long a version lived says nothing about its files, so an older one goes only when each file that it had and the next
  one has not is itself less than that old.
- The trash never crowds a disk. What a machine made and a machine replaced or deleted gives way first, oldest first:
  when the trash takes more than `machineSpaceMaxPercent` of the free space and itself together, and when a version needs
  the room and gets enough of it that way. When the disk is below the reserve, whatever filled it, the half files of
  versions that nobody brings now go too, since they can come again, and then the rest of the trash, the oldest first.
- A manifest that no version here, on its way or in the trash names goes with the next clean-up. A file or a disk that
  takes no change does not stop the clean-up of the others.
- The trash counts the days that the device sees pass, `dataShortLivedMs` at most for one look at the clock. So a clock
  that jumps ahead empties nothing. A version from a time that the clock has not reached yet is not short-lived.
- A version is restored to its path. What is there by then stays, and the restored file gets a conflict copy's name. A
  restore only adds files, and is no step: what came back is new, as if a program had written it. Each file is read before
  it comes back. When bytes of the version are gone or are others, the other files come back and the answer is
  `404 not_found`.

### 5.7 In use

- **On a machine** a copy is in use while a process of the agent's user has its working folder, or an open file, in its
  project: the nearest folder above it that has `.git`, else the folder that holds its data folder, else its own. That
  covers a job that goes on after its session.
- **On a laptop** it is in use while a program has a file of the data set open. Terminals sit in projects all day.
- **A database** is in use on either device while a program has it open, or while a file with changes of it
  (`<name>-wal` or `<name>-journal`) is beside it and not empty (data-moves.md §11).
- A file that a program has mapped into its memory is open, also after the program closed it, and open for writing when
  what it writes there goes to the file (`MAP_SHARED`).
- The runner is root without `CAP_SYS_PTRACE`, so the kernel refuses it `/proc/<pid>/cwd`, `/proc/<pid>/maps` and the
  targets of `/proc/<pid>/fd` of the agent's processes. It reads them on a thread whose file-system user is the agent's
  (`setfsuid(2)`). A look that fails counts as in use, but for a version that is only read (§2.4). So does one that takes longer
  than `dataUseMaxMs`: a process that hangs in the kernel, such as at a network disk that is gone, holds up everyone who asks
  what it has open. While that question stands, no other one is asked, and nothing else waits for it.
- **On Windows** nobody lists the open files of other programs, and no driver is installed for it. There one file is asked about
  at a time: right before a version takes its place, or removes it, it is opened once for deleting, with everything shared.
  A sharing violation says that somebody holds it, and the version waits as for any copy in use. A look asks nobody. While a
  command of jobs.md §13 runs in the project, all of the project is in use.
- Lunafold's own processes do not count. Neither does a program that the kernel hides from the look for what it is: it
  runs for days or weeks, and would hold back every new version as long. One lets nobody look, not even its own user
  (`PR_SET_DUMPABLE`), and the files in its `/proc` folder are root's: `ssh-agent`, or a desktop's keyring. One has a
  right that the look has not (ptrace(2)): the `systemd --user` that runs for each user may wake the computer
  (`CAP_WAKE_ALARM`). One has another group: a shell of `newgrp docker`. Files that such a program uses are protected by
  the last look at size, time and inode alone (§5.4).
- A look has failed when the kernel refused it a program for neither of the first two reasons, and it saw no other one
  of that user. So root that looks without the agent's identity never says "nobody".
- A process that belongs to another user by now, as one does that starts `sudo` or `ps` on a Mac, is not looked at. On a
  Mac an open folder and a descriptor that only waits for events (`O_EVTONLY`, a Finder window) do not count.

## 6. The data pipe

The straight path between a laptop and an own machine (machine.md §6): `ssh`, started by the laptop's daemon, with a key
that can do nothing else. The laptop pushes and pulls. A machine never holds a key to anything.

**Between two laptops** the same frames, messages and proof (§6.4 to §6.6) go through the router's tunnel (data-moves.md §5.8,
stream.md §12.2) in the place of `ssh`: the receiver has the part of the laptop here, the giver that of the machine. There is
no key, and §6.1 to §6.3 do not apply. The router could read what it passes on, as it can read every file that it stores. And
the router alone orders these transfers. One in the wrong hands could have a laptop's big files sent this way, also from a
laptop that starts no commands for others (`runJobs`, auth.md §12).

### 6.1 The key, and what it may do

The laptop makes one Ed25519 key for each machine. The private part never leaves the laptop. The public part is one line
in the `authorized_keys` of the host's SSH user:

```text
restrict,command="docker exec -i lunafold-machine lunafold runner data-pipe" ssh-ed25519 <key> lunafold-data:<laptop's deviceId>
```

`docker` is `sudo -n docker` where that user may not run it (D-338), and the name is the container's. The key may run
that one command, whatever the client asks: no shell, no file copy, no forwarding, no terminal. The comment says which
line goes when the machine is removed or Lunafold is uninstalled.

### 6.2 On the laptop

`~/.lunafold/secrets/data/<machine's deviceId>/` (0700) holds `key` (0600) with `key.pub`, `known_hosts` with the host's
keys under the machine's deviceId, and `config`. The whole command is `ssh -F <folder>/config data`:

```text
Host data
  HostName <host>
  Port <port>
  User <user>
  HostKeyAlias <machine's deviceId>
  IdentityFile "<folder>/key"
  IdentitiesOnly yes
  IdentityAgent none
  UserKnownHostsFile "<folder>/known_hosts"
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  UpdateHostKeys no
  BatchMode yes
  PreferredAuthentications publickey
  RequestTTY no
  ConnectTimeout <dataPipeOpenMs in seconds>
  Ciphers ^aes128-gcm@openssh.com
  LogLevel ERROR
```

With `-F` ssh reads no other file: not the owner's `~/.ssh/config`, keys or agent. So nothing can ask the owner
anything. Host, port and user come from the laptop's own files, never from the router, and only in these forms: host
`[A-Za-z0-9][A-Za-z0-9._:-]*`, user `[A-Za-z_][A-Za-z0-9._-]*`, port 1 to 65535. A `%` in the folder's path is doubled. A
folder whose path has a quote, a backslash, `${` or a control character is refused. AES comes first, because `ssh` would
take ChaCha20, which costs a Mac 3.5 times the processor time for each byte.

`ssh` starts in a session of its own, so it has no terminal, and without the owner's `SSH_*` and `DISPLAY` variables. A
transfer that nobody waits for has a connection of its own. On a Mac its command is
`/usr/sbin/taskpolicy -b ssh -F <folder>/config data`: in the background state macOS lets all other work and traffic go
first (setpriority(2)). Elsewhere such a transfer shares the line as any other. A Mac with much to do can leave a program in
that state without a turn for minutes. So the laptop first starts `/usr/bin/true` the same way, and when that has not ended
after `dataBackgroundStartMs`, this `ssh` runs as any other program: a copy in front is better than none.

### 6.3 To the runner

`lunafold runner data-pipe` copies its input to the Unix socket `<LUNAFOLD_DATA>/state/data.sock` and the socket's bytes
to its output, both unread, and ends with either. The runner serves the socket. It takes only its own uid there, as the
control socket does (config.md §3); the agent's user cannot enter `/data/state` (machine.md §1.2). So the runner alone
writes, as for every other file.

### 6.4 Frames and messages

A frame is one byte for its kind, four bytes for the length (big-endian, at most `chunkMaxBytes`), and the payload:

| Kind | Payload |
|---|---|
| 0 ping | empty, always |
| 1 message | a `DataPipeMessage`, JSON |
| 2 bytes | one piece, or a part of a manifest's text; empty: the text ends |

| `type` | From | Fields | Meaning |
|---|---|---|---|
| `hello` | laptop | `v`: 1, `transferId`, `challenge` | opens a transfer. It names no path and no size |
| `proof` | both | `mac`; from the machine also `challenge` | §6.5 |
| `want` | receiver | `manifest`: true; or `from`, `count` | send the manifest, or `count` pieces from number `from` on |
| `done` | receiver | `whole` | `true`: everything is here, checked and on disk. `false`: enough for now, what came is saved |
| `fail` | either | `code` (files-api.md §3.2), `message` | the transfer ends, and both sides close the connection. The message never holds a path |

- Pieces are numbered from 0 through the whole manifest, in its order. A receiver asks for the manifest once, and each
  `want` for pieces starts where the last one ended or later. The sender ends a transfer that asks otherwise.
- Each side sends a ping when it has sent nothing for `deviceHeartbeatIntervalMs`, also while its disk is busy, and closes
  a connection on which it waited `offlineAfterMs` without a byte: a piece may take longer than that on a slow line.
- A reader passes over a kind of frame and a type of message that it does not know, and takes a code that it does not
  know for `internal`.
- Between two transfers the machine sends nothing but pings. The laptop closes a connection on which anything else comes.

### 6.5 Proof

`DataTransfer` is what both sides know beforehand: `transferId` (`dtr_<ulid>`), `set` (a DataSet), `from` and `to`
(deviceIds), and `secret`: 32 random bytes as hex, for this transfer only, never logged and never written to disk.

A challenge is 32 random bytes as 64 hex digits. The machine answers the hello with its own challenge and its `mac`. The
laptop checks it, and only then sends its own. A side that gets a wrong one closes the connection, a machine after
`fail {unauthorized}`.

```text
mac = HMAC-SHA256(secret, "lunafold data pipe 1\n" + side + "\n" + transferId + "\n"
                          + laptop's challenge + "\n" + machine's challenge + "\n"),  side = "machine" or "laptop"
```

So a container that was made anew, or another Lunafold on the host, learns the id of a transfer and nothing else. A
machine that knows no such transfer answers `fail {not_found}`, and one that does not know `v`,
`fail {unsupported_version}`. Vectors: `DataVectors.json`. Go: `contract.DataPipeMAC`.

**Before the other side's proof it can be anybody.** Until then a side reads no frame over `dataPipeFirstFrameMaxBytes`. The
machine serves at most `dataPipeUnprovenMax` connections that have proven nothing, closes one more at once, and logs none of
them above debug. The laptop believes only the two codes above, and takes every other answer for `unauthorized`.

### 6.6 A transfer

1. The laptop has ssh running and the machine's right proof within `dataPipeOpenMs`, or the pipe is down.
2. The receiver asks for the manifest unless it has it, and checks it (§3). The sender has checked its own the same way
   before a name leaves. The receiver finds what it has already (§5.3), and takes the room for the rest (§5.5).
3. It asks for the missing pieces, at most `dataBatchBytes` and `dataBatchPieces` in one `want` and two `want`s ahead.
   The sender reads each piece, hashes it again and sends it in the order asked. When a piece is no longer what the
   manifest says, it answers `fail {conflict}`, and the version that settles next goes instead. A receiver to which no
   byte of what it asked for comes for `dataPipeIdleMs`, pings or not, takes the connection for lost.
4. With everything on disk the receiver sends `done`. Placing (§5.4) comes after, and may wait.

The connection serves the next transfer with a new `hello`. Either side closes it after `dataPipeIdleMs` without one. When
a connection that was kept does not answer within a third of `dataPipeOpenMs`, the laptop opens a new one.

A receiver can be reading its own disk for long before its first `want`, and only pings come meanwhile. So the pipe sets no
limit for a sender that waits: whoever starts the transfer ends it when nothing moves.

### 6.7 When it does not work

No route, a changed host key, a refused key, a `sudo` that wants a password, a stopped container, a wrong proof, a shell
that prints a greeting: each ends within `dataPipeOpenMs` with an error, never with a question. A connection that is lost
after pieces came is opened again with the `reconnect*` waits (without jitter; the side that gives sees at the next
connection's first `want` whether the last one brought something) while each one brings at least one piece. What is
counted (§5.3) is never fetched again.

## 7. Not part of this yet

A path for pieces through the router, for two devices without a straight one; the content of a Git LFS file from its own
server, where a pointer stands in for it; a second copy of a file, and a pipe to a server, on Windows (§5.2, data-moves.md §3.4).

## 8. Not in this version

This way for big files is asleep: its code and tests stay, the hub's `welcome` has no `data`, and a machine refuses its messages, whatever the hub says
(trust.md §6.1). Every file goes the way of state.md, up to `maxFileBytes`, with one signature for each change. No signed change of this version is of a big file
of its own kind: an unknown `kind` reads "Update Lunafold", and nothing is deleted or emptied for it (state.md §18.12).

Before it comes back, each version and each delete here needs a signature of its machine over the `manifestId`, and the pipe has to prove both ends.
