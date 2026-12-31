# server-projects.md: a server gets the projects that are used there

**Asleep.** A server holds the whole folder (whole-folder.md). What stands here is the rule of a list of projects, which
`contract.ServerProjectLists` turns on. It is false in every build, and only the tests of this code turn it on. The rest
of this file, and what other files say of a server's list, holds while it is on.

Implemented by A1 (`app/internal/sync/used*.go`, `outside.go`), A3 (`runtime/datasync`, `runtime/node`,
`runtime/runner/values.go`) and B1 (`router/src/control/files/within.ts`). Sources: DECISIONS.md D-1050 to D-1059;
state.md §2, §6, §8 to §12, §17.

A computer has the whole linked folder. A server has the projects that a job ran in, and nothing else of the folder:
no file, no record and no name. It keeps one list of them, on its own disk, in the sync database. It writes the list
itself, a new server's list is empty, and there is no setting, command or question for it.

**Where it holds:** with `contract.ServerProjectLists`, on a machine whose node has no sessions of Lunafold's own (`BackgroundOnly`, D-1080).
`SyncDeps.OnlyUsed` says so to the syncer. Everywhere else, on every computer and on a server with sessions, the
device has the whole linked folder and there is no list. A server that has records of a space and no list yet takes
the linked folder itself (`""`) as its list, so what it has stays.

## 1. The list and its rule

The list holds folders, and single files, as paths of the space. `""` is the linked folder itself: everything. No
entry lies in another one. `NamespaceSyncStatus.projects` says it to the router, sorted (§6).

One rule says what belongs to a list W. The router and the device both ask it, for a path p:

| p is | Belongs |
|---|---|
| at or below an entry of W | yes, whatever it is |
| a folder above an entry, `work` for `work/api` | the folder itself; nothing else in it |
| a delete of a folder above an entry, or of a path that no longer says what it was there | yes: only the device's record knows what it was |
| `.gitignore` or `.lunafoldignore` directly in the linked folder, or in a folder above an entry | yes, also with an empty list: without them the server would send what the owner left out |
| a file or a symlink at the path of a folder above an entry | no |
| anything else | no |

In a case-insensitive space the names compare folded (state.md §5.3), the two rule files too. They compare in whole
segments: `work` has nothing to do with `work2`. The cases stand in `examples/state/WithinCases.json` (schema
`WithinCases`), which is normative: Go (`contract.NewWithin`) and TypeScript (`within`) run all of them.

`serverProjectsMaxChars` bounds the list by its length in an address, percent-encoded: the JSON text of §2.

## 2. What the router sends

With each question for the index or the feed of a space, a server with a list sends it as `within` (files-api.md §7.1,
§8.2). The router leaves out what does not belong to it, and stores nothing for it.

- **Index:** entries of the rule only. `prefix` and `cursor` work as ever, on what is left.
- **Feed:** items of the rule only. A `movedFrom` that does not belong becomes null. The `message` becomes null when
  an item of the commit was left out. A record without items is left out. `nextSince` counts all of them, so the
  device goes on from `nextSince`, never from the last record that it got. A page ends with the delete of an entry, or of
  a folder above one: what takes its place can be another project, and the device asks for the rest with the list as it
  is then (§4, "An entry goes by itself").
- **A conflict copy** names the file that it is a copy of, `conflictOf`. In both answers that is null when the file does
  not belong.
- **A new entry** of the list changes nothing in the feed's position: the device asks the index for that folder alone,
  and the feed has it from then on.
- **Environment values:** the question for them has the lists of all spaces (values.md §6.1). What the answer says is
  missing is only of projects that this server has.
- The device looks at each item itself all the same, and leaves out what does not belong and has no record here.

## 3. A job brings its project

`Syncer.Use(ctx, ns, folder)` (architecture.md §5) is called before the files of a job are waited for, and once more
right before its command starts.

**Which folder:** the outermost folder at or above `folder`, below the linked one, that has a `.git`, a folder or a
file. Without one it is `folder` itself. The linked folder itself brings everything. So a submodule and a repository
inside another one come with the outer one. The `.git` file of a worktree names its repository: when that is a folder of
this server's linked folder, it goes on the list in the same call. git writes the absolute path on the computer there,
unless `worktree.useRelativePaths` is set. Where the server has no such folder, the worktree comes without its
repository, with the warning `gitdir_outside_space`.

**How it comes.** Nothing is written before the answer is known:

1. A name at, above or below the folder is taken here (§4): `already_exists`. The router does not have the folder, and
   no file in it waits on this disk to go up: `not_found`. What git ignores there does not count as a file.
2. The device asks the index for the folder and adds up what is missing here. More than `machineSpaceMaxPercent` of
   the free space: `insufficient_storage`, details `{spaceBytes, freeBytes, limitName: "machineSpaceMaxPercent"}`. The
   list is as it was, and no other project waits. The list would be longer than `serverProjectsMaxChars`: `too_large`,
   details `{limitName: "serverProjectsMaxChars"}`.
3. The folder goes on the list, with a mark that it is still to come. Its files are written as in any first copy
   (state.md §8.1, §12). A restart, a cut line, a disk that is full in the middle or a file that this disk refused
   leaves the mark: the device asks again for what is missing, and the other projects sync meanwhile. A disk that is full
   in the middle answers `insufficient_storage` with `retryable: true`. A program may have made a folder there in another
   spelling, with nothing in it that syncs. On a disk that folds names the project comes into it, and the folder gets the
   router's spelling.
4. The device looks at the disk for each entry of the project that belongs there. What was refused or failed too often
   before is tried now, in this call. So is what a program moved to a place that stays out (§4): the moved copy stays
   where it is. When a program made a repository of its own in that place, the error is `already_exists` with the words
   of §4: one folder cannot hold two. What a program here deleted is its work, and that delete goes as any other.
5. `Use` returns once all of it is on the disk. Until then its error is a retryable one, and the caller asks again.
   What a commit brings after that is `WaitApplied`'s. When a program took away the project's own folder, the error is a
   retryable `unavailable` until the router knows that, and then `not_found`.

Somebody has to do something on the server first: `invalid_state`, not retryable, details `{path}`. The project lies on
a drive that is not mounted, or a drive is mounted over it (state.md §9). Or a file cannot be written: its folder does
not allow it, the disk is read-only, or a symlink is in the way.

Its messages are `{project} has 48 GB. {server} has 60 GB free and takes at most 40 % of it. Free room outside your
folder on {server}, or use another machine.`, `{folder} is not in your folder any more. Was it renamed?` and, for
`already_exists`, the one of §4. For `invalid_state`:

- `{project} lies on a disk that is not connected to {server}. Connect it there, then start again.`
- `Another disk is mounted over {project} on {server}. Disconnect it there, then start again.`
- `{server} cannot write {path}: its folder does not allow it. Change that there, then start again.`

A project that is renamed on a computer goes from the server as a deleted one does. Its new place is not on the list:
the next job there brings it. Nor is a new project under the old name (§4, "An entry goes by itself"). What git ignores
stays in the old folder and stays out of the sync as if the project's rule files were still there, until the next job
brings a project there or a rule file is made there again.
That holds for a big result too, in a data folder that git ignores (data.md §2.1, row 7): what a job writes in the old
folder after the rename stays on the server, and neither a warning nor the count of unsent files names it.

A computer can rename a project and put another one in its place before it sends either. The server cannot tell that
from a fresh clone (state.md §4.1, "Another folder in its place"): it gets the other one as the same project with other
files.

## 4. What a job writes beside its project

A new folder or file in a folder above a project joins the list by itself, before anything of it goes up. What is
ignored or never synced (state.md §10) is no reason, and a folder without anything that syncs waits. The list is
written first, and then the scan begins again. A folder above that the router has and this server does not comes first,
with its rule files; only then is anything in it sent.

The server cannot see that the owner has a project with that name, so it asks the router, from the top down:

| The router | Then |
|---|---|
| does not have the name | it joins, whole: 500 folders in a new `runs` are one entry |
| does not have the name, and here a repository lies deeper in the folder, as in a new `tools` with `tools/cloned` | the folder is no entry, or every project that the owner puts into it later would come as well. Each thing in it is looked at the same way, without a question: the router has none of them |
| has a plain folder there, and neither side has a `.git` in it | each thing in it is looked at the same way |
| has a folder there, and one of the two has a `.git` in it | it stays out |
| has a folder there, in another spelling of the name | it stays out |
| has another kind there, a file for a folder | it stays out |
| has the name too, and it is a `.git` or something in one | it stays out |
| has a file there, and here is a file too | the file joins, and both are kept side by side (state.md §8) |
| does not answer | the round ends; nothing could be sent anyway |

Another spelling of a name is the same name where the space folds names.

That the router has a name counts until the next look at the whole folder that is due by time (`fullRescanIntervalS`),
whatever a job writes there meanwhile. So a name that is free again is found within that time. `Use` and
`lunafold sync rescan` ask anew, and before a new name in such a folder the folders above it are asked for again. That
the router does not have a name is never kept.

What joined by itself fills at most half of `serverProjectsMaxChars`, so that a job always finds room for its project.
What is gone from this disk takes no room in that half. A project that a job used counts for the whole alone, also when
it had joined by itself. What has no room stays out, and the router is not asked for it. That is no reason to refuse a
project that the router has: `Use` asks for the names at, above and below it whatever the list holds, and what a job
wrote in its folder comes along with it. Only a folder that this server alone has is refused then: `already_exists`,
with the reason and the words below.

**What stays out** is not on the list, is not sent and is never mixed with the owner's project. `Syncer.Unsent` names
it as held, it does not count as on its way, and the warning `stays_on_server` says it, details `{spaceId, path,
reason, from}`:

- `taken`: `{server} has its own {folder}. That name is taken in your folder, so this one stays on {server}. Give it
  another name there.` When it was a folder of a project here, `from` is where that lay, and the text goes on:
  ` Until then, {from} stays as it is in your folder.` Without one there is no `from`.
- `no_room`: `{server} has no room for more files beside its projects, so new ones stay there. Put them into one folder,
  or into a project.`

With another name it joins by itself, and then its old place goes. Until then no delete that belongs to it goes out:
after `mv app app2`, where `app2` stays out, the delete of `app` waits as that of a file that cannot be read does
(state.md §8.1), or the only copy of the files would be gone from the owner's computers. It waits after a restart too,
and when a program puts something else in the place of `app`: nothing that is made in the place of such a folder goes up.
After `mv app lib/app`, where `lib` stays out, it waits as long as `lib` does, also when a program deletes `lib/app` or
writes all in it anew: it can have packed the files there. The owner can delete `app` on a computer. A single file that
went and is made anew is an edit, and it goes. A delete goes only when an earlier look had missed the file already,
since a program can move things while the device looks.

The device knows a file that went by its number on the disk. Linux gives the number of a deleted file to the next new
one. So what was made after the device last saw the file is another one, and the delete goes (D-1180). Where the disk
does not say when something was made, the delete waits as long as the thing with that number stays out.

A copy is another file. After `cp -r app app2 && rm -rf app`, or an `mv` from one disk to another, the delete of `app`
goes: the files are on the server then, and in the history.

A big file in what stays out is not said to the router either, and nobody takes it for deleted or moved (data.md §2,
§4). When a big file of this server moves on a computer to a folder outside the list, the server's own copy goes, as a
deleted one does. One that is offered before its project is on the list waits for it (data-moves.md §3.6).

**An entry goes by itself** when the router has nothing at or below it, nothing waits there, and nothing that is there on
this disk would sync. The device looks at that at the end of the feed, and right after a commit in which another device
deletes the folder of an entry or one above it: it reads no further before that, so what comes under the same name later
in the feed is not on the list. What git ignores keeps no entry. A result that did not go up yet keeps it, and goes up.
With the last entry below them, the folders above and their rule files go from this disk; the router keeps them. Nothing
else takes an entry away.

## 5. What a server never deletes

A server deletes only what it has a record of, and it has none outside its list. Inside it a delete is a delete, as on
a computer: a project that is deleted on a server is deleted everywhere. Three deletes would reach further than the
server sees. They are never sent, and the device fetches the entry again. While a file of this server stands in its
place, it waits instead.

- **a folder above a project**, gone or replaced by something else. A recursive delete would take the projects in it
  that this server never had. A move is named (`movedFrom`) only from a folder at or below an entry, for the same
  reason;
- **a rule file above a project** (§1). The other projects of that folder would lose what says what stays out;
- **git's notes of a worktree that is not there**, `worktrees/<name>` in a `.git`, also in the repository of a submodule
  (`.git/modules/<path>`). git removes them when it does not see the worktree's folder. While that folder does not lie at
  or below an entry, this is no delete. While the notes do not say where it lies, the delete waits. Notes that git on
  this server wrote itself go as any file: that worktree was made here. Those that a program here moved with their
  repository are still the other device's: the server sends whose bytes their `gitdir` has (`bytesFrom`, state.md §4.1).

**What such a worktree needs.** git on the server sees nothing of it, so `git gc` there drops what only that worktree
names, or puts it into a pack of the server's own, which the next `git gc` replaces. So while a repository has such
notes, no pack and no object that another device made is deleted there: the device fetches it again (state.md §12).
`bytesFrom` tells them too once a program here moved the repository. A pack that this server made is deleted only while
the commit on which such a worktree stands without a branch is in a pack here. Otherwise git made its new pack without
it, and the old one is fetched again too.

**While a rule file is fetched again, no delete goes up:** nobody can tell yet what went and what only moved.

**A symlink in the place of a project**, or of a folder above one, is not sent, and nothing behind it was deleted: a
program may have moved the project to a bigger disk. All of it waits, with the warning `unsafe_path`, details `{path}`.
Once the link is gone, the device fetches again what is missing there. Only a big file that is missing then counts as
deleted (data.md §4.3).

**A linked folder that is suddenly empty** is fetched again too (state.md §9).

## 6. Who sees the list

- `device.status` carries it: `sync.namespaces[].projects` (stream.md §7.6). Absent: the device has everything. Empty:
  it has none. The router keeps it with the device's row, so a server that is off keeps its projects. The part of a
  report that stays with the socket does not hold it. A report that does not name a space says nothing about it, as the
  first one of a server that starts: the list of before stays, and how the files there stand is not known until the next.
- `GET /v1/projects` and `projects.changed` say of each project which servers have it: `servers` (files-api.md §6.1).
  It names each server that is not removed, has said how its files in this space stand, and has no list or has an
  entry at, above or below the project's folder. The linked folder itself names a server only when all of it is on the
  list. A server that has said nothing yet is not named. Computers and pages always get the field, also when it is
  empty. A server's token never does. When a server's list changes, or a server is removed, viewers get
  `projects.changed`.

## 7. The list is no wall

It says what comes to a server, not what a server may ask for. The token of a server can ask for every file of every
space, as before (auth.md §12): index and feed without `within`, `GET /v1/projects`, a file by its path. The name of a
file outside the list can still reach a server in `lock.changed`, in `GET /v1/status`, in a `data.changed` with
`from`, and in the owner's own `neverSyncOverrides`. A folder that a computer keeps and that the router has is named to
every device, a server too (keep-here.md §6). The environment values of a project go by the owner's yes and not by
the list: `files`, `yeses` and `ended` of values.md §6.1 can name one that the server does not have.

## 8. This version: every server has the whole folder

**§1 to §7 are asleep.** Their code and tests stay, and no machine of this version uses a list of projects. A trusted server has the whole
linked folder, without the folders that stay on one computer (keep-here.md). With signed changes (trust.md, state.md §18):

- **The list of machines says it in one field,** `files: "all"`, given with the owner's yes. A server without it gets no index, no feed and no piece, and no change
  of it counts. One that was connected before gets nothing more by itself.
- **It has everything or nothing.** `SyncDeps.OnlyUsed` is false on every machine. A server asks without `within` and reports no `projects`. When it has no room for the
  folder (`machineSpaceMaxPercent`) it takes nothing and says so (`space_too_large`). It looks at its disk every `rootLookIntervalMs`, and takes the folder by itself once
  there is room.
- **What it may do:** change files in the folder, signed with its own key. **What it may not:** change anything in a folder that stays on a computer, send
  `neverSyncOverride`, sign for another machine, start a command elsewhere, change the list, or have `.env` values without a yes of their own.
- **Its deletes** are those of a machine with the whole folder: §5 is not asked, and state.md §18.7 holds many deletes back on the server itself.
- The hub keeps a server without `files` out. That is a wall against a server in the wrong hands, not against the hub, which can read all files anyway.
