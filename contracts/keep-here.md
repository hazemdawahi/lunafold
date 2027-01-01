# Keep on one computer only

Implemented by: A1 (the list, the marks, the file sync), A2 (conversations), A3 (the click, the list from the router), B1
(the row, the lock, the list), B2 (the page), C2 (setup). Sources: D-1035 to D-1049; state.md §8, §10, §11, §13, §17.

Everything in a linked folder syncs by itself. A person can take one project out of that: it stays on this computer only.
The project's folder is then a **kept folder**. There is one switch for a project, no list of machines and no setting for a
part of it: what a part of a project leaves out is in `.lunafoldignore` (state.md §10.1), the same on every machine.

Two rules carry everything here:

1. **A kept folder counts as outside the linked folder, for everything.** What Lunafold does with a folder outside, it does
   with a kept one: nothing. There is no second set of rules.
2. **The click only stops the sync.** It deletes nothing on any machine and nothing at the router, so it asks nothing, and
   "Sync again" takes it back at any time.

## 1. What is private

Everything of the folder, both ways: nothing is sent, and nothing that comes is written.

| What | Rule |
|---|---|
| Files, folders, links, their names | §4; state.md §10.1, first rule |
| Big files | not looked at, not said, not fetched, not moved (data-moves.md §3) |
| Conversations of every agent: files, title, registration, events, lease requests | §2 |
| Memory of the project, its entry in the agent's own settings file (`~/.claude.json`) | neither sent, nor written, nor deleted; the entry on this disk and on others stays |
| Plans and task lists | only those of a session that syncs go up at all (state.md §13.3) |
| Environment files: names, sealed values, places | left out of values.md §4.4 and §10; the values stay on the list that is kept out of chats |
| Plugins that lie in it, and links into it, in the agent's setup for all projects | their entries in the two plugin lists, the copies of their files and the links are neither sent nor taken (state.md §13.7) |
| Commands that Lunafold keeps, starts, ports, lists of tools and packages, warnings, problems, guards | left out of `device.status`, of every answer and of every request. A command that a private session (§2) runs in another project is said without the session |

A request never names a kept folder, with two exceptions, both for a folder that the router has: the requests of §5, and the
list of its own projects that a server sends, when the folder's files are there (server-projects.md §2, §6). It says no more than
the router's own row of the folder (§5).

**What this cannot do.** A session in another project can read a file of a kept folder without going into it. That text is in
that session, and the session syncs. What a person writes into the setup of his agent for all projects (`CLAUDE.md` in the
agent's folder, an agent's own memory) belongs to no project and syncs as ever. Git is not held back either: a repository that
is made around a kept folder later can take its files into a commit, and a worktree in a plain kept folder commits into the
store of its repository, wherever that is.

**Which folders can be kept.** A folder below the linked one whose git store lies wholly in it, one whose store lies outside the
linked folder, and one that is in no repository. In the list of projects that is the outermost folder with a `.git`, else the
folder directly below the linked one. Named by its path it can lie deeper too: a repository inside another one, a folder in a
folder without git. Nothing inside a kept folder can sync.

**A click on a worktree is about its repository**, also when that is a bare one. **A part of a repository cannot be kept alone**,
because the store of the whole one, which syncs, holds its files too: a folder in it, a submodule, a folder whose `.git` names a
store elsewhere in the linked folder. A linked folder that is a repository itself is such a whole one, and it cannot be kept.
The click is refused with `invalid_request` (`path`), and nothing changes.

## 2. Which conversation is private

One question for every caller (`agentstate.Private`). A session is private when one of these holds:

1. The folder it was started in, or the folder it is in now, is kept.
2. A line of it was written in a kept folder since the click. When the router never had the folder: any line, at any time.
   Lines of its subagents count like its own. The session's id is then written into the entry, and it stays private, also
   when it goes to another project.

While it is not known yet whether the router has the folder (`stopping`, §4), a session with any line in it is held back in
the same way, and nothing is written down.

**Where a line was written** is what the session's own record says. In Claude's each line names its folder. In Codex's each
turn does (the `cwd` of its `turn_context`; before the first one that of `session_meta`), and all lines of the turn count for
it. An agent whose record names one folder is judged by that one. A session names a folder as it was called then, so it is
compared with every place of the entry, the old ones too (§3, `was`).

**Its plans and task lists** (state.md §13.3) are written into the entry beside it while it is there. When a person deletes the
conversation, nothing else says whose they were.

From that moment nothing more of the session leaves: no registration, no event, no line, no title. What the router has of it
from before stays there. A lease that this device has of it goes back with a `lease.release` that names no path and no text.

## 3. The list on a device, and the marks

`~/.lunafold/keep-here.json` (a machine: the same file in its state folder), 0600, written whole or not at all:

```json
{ "version": 1, "folders": [
  { "id": "kep_01k8zq3v5r7t9w1x3y5z7a9bcd", "spaceId": "spc_01k8zq3v5r7t9w1x3y5z7a9bce", "path": "personal",
    "hubPath": "", "since": 0, "state": "kept", "sessions": [], "by": null } ] }
```

| Field | Meaning |
|---|---|
| `id` | `kep_<ulid>`, made by the click |
| `path` | the folder on this disk, relative to the linked one |
| `hubPath` | the folder's path at the router, written with the click; empty as soon as it is known that the router has nothing of it, or no longer closes it. It differs from `path` once the folder has moved |
| `since` | the time of the click; 0 as soon as it is known that the router never had the folder |
| `state` | `stopping` or `kept` (§4) |
| `sessions` | the private sessions of §2, rule 2, and the plans and task lists that they name: `plans/<file>`, `tasks/<listId>` |
| `was` | optional: the other places of the folder since the click, relative to the linked one. Each path that it had on this disk, and each worktree that was seen beside it. All of them are kept like `path`, until "Sync again" there |
| `by` | `null`: the owner clicked on this computer. Else `{deviceId, name}` of the computer that keeps the folder: the entry came with the router's list (§6). This device's own id: the owner said "Sync again" here, and the folder is on its way back (§7) |
| `at` | optional, with `by`: when this device wrote the entry, by its own clock. Only what a computer signed later ends it (§10) |
| `clicked` | optional, with `by`: the owner said "Sync again" on this computer, which signs that itself (§10) |
| `accepted` | optional, with `by`: this device found the signature that ends the entry, and has not finished (§10) |

One process writes the list: the daemon or the runner, or a command while neither runs. Every other command leaves out what the
daemon leaves out, and only reads it.

**The mark** lies in the folder itself and goes with it when it moves. Where `.git` is a folder it is the file
`.git/lunafold-keep-here`, else the folder `.lunafold-keep-here` with the file `id` and a `.gitignore` of `*`: a repository that is
made around it later never takes it into a commit, from which it would come back after "Sync again". The text is the id and a
newline, and on a second line the id of the computer that keeps the folder when that is another one. Everybody may read the
mark, and it belongs to the owner of the project's folder. Neither name ever syncs, nor what is below it (state.md §10.3).

A path is kept when one of these holds, and nothing takes it back: no `!` line, no force-include, no `neverSyncOverrides`.

- It is at or below the `path`, the `hubPath` or a place in `was` of an entry. Names are compared as the disk does: equal in NFC
  is the same. Names that differ in more than letter case are different. Names that differ only in case are different when both
  are there and are two folders; else they count as the same.
- A mark lies in it, or in a folder on the way up to the linked one. **Either mark counts, always**, also one that cannot be
  read or that is something else with its name. A mark without an entry keeps its folder too, and the device writes an entry
  for it.
- Its `.git` is a file or a link that names a store in a kept folder, or the store of one. So a worktree goes with its
  repository, wherever it lies, and also when that one is bare or has its store in another place.

Marks are looked for on the disk at most once in a pass for each folder, and again right before a commit for the folders that
it names. Only "Sync again" removes them: first the marks, then the entry, so that a crash in between leaves the folder kept.

| Case | Rule |
|---|---|
| Moved or renamed, Lunafold on or off | A folder that the file sync does not know is asked for a mark before its name goes up. The entry gets the new `path`, the old one goes into `was`, and `hubPath` stays. Only a change of letter case is no other place |
| Renamed more than once while Lunafold was off | The names in between are known to nobody: a conversation from under one of them syncs |
| A worktree beside a kept repository | It goes into `was` when it is first seen, so it stays kept when it is removed or its drive is away |
| Copied | The mark is in the copy: it is kept as well, as an entry of its own, also when the folder itself is on its way back at that moment. A copy of another computer's folder ends with that one. A new folder with files of a kept one may be a copy whose mark comes last: it waits, with its big files, for as long as it is still written, and a command that starts there waits with it (jobs.md §14.3). A file that git ignores and a big one count too, where the kept folder has a file at the same place with the same beginning. What else a program writes there holds nothing up (D-1184) |
| `git init` in a kept folder | The old mark goes on counting |
| Cloned with git, or brought back from a backup that is older than the click | It has no mark: under a new name it is a new project and syncs |
| Deleted and made again under its name | Kept: the path is in the list |
| A folder above it is deleted here | At the router that folder stays, for as long as the router has something of the kept one |
| Moved out of the linked folder, or its disk is away | The entry stays |
| The mark is lost, or a part of it | The path holds. The mark is written again once nothing came into the folder or went for `busyFileSyncMs`: a mark that comes back while a program deletes the folder would keep it from going |
| Its `.git` cannot be looked into | It counts as marked |
| The list is lost or broken | The marks hold. The device looks for them before anything else starts, and writes the list again. A linked folder that cannot be read then, since its drive is away for example, goes into `unread`, a list of space ids beside `folders`: until somebody could look there, everything in it is held back as if its click was on the way (`stopping`) |
| Lunafold taken away and set up again | The list stays; after a `--purge` the marks hold. This computer has another id then. Where the router's list was here before the folder, as when its drive was away, a mark without a second line makes the entry the owner's own again |
| A kept folder inside a project that syncs | Kept. A delete or a move of the outer folder on another device leaves it where it is (state.md §8.1) |

## 4. The click

"Keep on this computer only" asks nothing. Each step is written down before the next, so that a crash goes on from there. Only a
folder that is on this disk can be kept. For another one the answer is `not_found`, with the computer that keeps it when one does.

1. **`stopping`**, at once and also with no connection: nothing of the folder goes up. What is missing here still comes, and what
   others changed comes as always. When another device moved or deleted the folder itself, or one around it, before the router has
   closed it, only the records of what is gone go: the folder stays here with its mark, private, and the new name comes as a
   project of its own. A review that waits below the folder refuses the click before this step: only this computer knows it.
2. The commit that is on its way is waited for, and the change feeds of the files and of the conversations are pulled to their
   heads. Only then the computer looks whether the router has anything of the folder: files, conversations, memory, an entry
   in the stored settings, environment files, big files. A commit whose answer was lost is in the feed by now.
3. **The router has nothing of it:** `kept`, `since` 0, `hubPath` empty. The router was asked nothing. When the click came in the
   middle of a first upload, contents that went before their commit lie there without a name, until `gcGraceDays` are over.
4. **The router has something of it:** once nothing of the folder is on its way here any more, the computer asks the router to
   close it (§5). A named result (jobs.md §13.12) that waits to be written here counts as on its way: because a program has its
   file open, a command runs in the folder or the disk is full. Those that came meanwhile are written first. What cannot come is not waited for: a name that this disk cannot hold, a big file of which the router
   has only the record, a conversation older than what the agent keeps. With the router's yes: `kept`.
5. Not at its end after `keepHereWaitMs`: the person reads that the rest follows by itself, and the computer tries again every
   `keepHereAgainMs` and at each new connection.

`kept` holds both ways: nothing goes up, and no change that comes is written, moved or deleted here.

**Refused.** The router refuses to close a folder while another device works in it (§5). While the person waits for the
answer, the click is taken back as if it had not been. When nobody waits any more (no connection at the click, a restart),
nothing is taken back: the entry stays `stopping`, is tried again, and the folder's line says the reason. A session on
the computer that was clicked refuses nothing.

## 5. The router closes a folder

A row for each closed folder: `KeptFolder { id, spaceId, path, name, deviceId, deviceName, since }`. `name` is the last part
of the path, `since` when it was closed. The routes are in files-api.md §6.2.
After a recovery the new computer has the id of the one of before (auth.md §6), and these folders are not on it: their `deviceId` is then one that
no device has, and `deviceName` stays (D-1716).

- **`PUT /v1/ns/{ns}/keep/{id}`** closes it. `seenSeq` is the position of the namespace that this computer has seen: when
  anything at or below the path is newer the answer is `409 conflict`, and the computer pulls again. It refuses with
  `409 invalid_state`, whose `state` is the first of these that holds, and `deviceName` the device:

  | `state` | When |
  |---|---|
  | `session` | another device has the lease of a session whose first folder or folder now is at or below the path |
  | `command` | a command that Lunafold started on another device in the folder still runs, or that device was asked for one and its list does not have it yet |
  | `results` | such a command has ended and its results are not home yet (jobs.md §13), or big files of it are on their way to this computer |

  A start that never ran, one whose device was lost, and a device that was removed refuse nothing.
- **A closed folder takes no change from anybody.** A commit, a restore, a purge, a move or a delete at or below the path, or
  of a folder above it that would take it along, from a device, a page or WebDAV, is `423 locked` with a `Lock` made from the
  row (state.md §11.3). There is no error code of its own: a device keeps back what is below the path and sends the rest.
  A device makes no conflict copy for such an answer.
- **A folder inside a closed one** that somebody closes too gets a row of its own, after the same checks: whichever opens first, the other one stays closed. The
  same folder has one row, and the one that came first stays (§7).
- **Everything else stays as it was:** the files with their versions, the conversations, the memory, the names and sealed
  values of environment files, the records of big files. A computer and a page read all of it as before. No big file at or below
  the path is counted, moved or fetched. The project is not in the list of projects (§6).
- **For a server nothing is there.** Whatever a device of kind `machine` asks, a path at or below a closed folder gets the answer
  of a path that never was, whether the server heard of the folder before or was added later:

  | Asked | What a server gets |
  |---|---|
  | index, feed, listing, conflicts, locks, list of deleted paths, guards | the same answer without these paths. A copy elsewhere names no original in there, also one that is deleted, and a move out of there no place that it came from. The message of a commit that is shown in part is left out, in the history of a path elsewhere too |
  | one entry, a file, a zip, a version, the history | `404 not_found`, for the history an empty page |
  | a restore, or a lock on such a path | `404 not_found`, `409 parent_missing`, as for a path that never was |
  | a commit into it, or a move or a copy out of it | `423 locked`, as above: the lock names the closed folder and nothing below it |
  | names and sealed values of its environment files | left out; `404` for a copy |
  | nothing: what its WebSocket brings | no `lock.changed` about a path in there. `sync.head` comes, which is a number |

  One question of the router decides this for each path and each caller, so that no door has a rule of its own.
- **Nor under a name from before.** When a project in a closed folder had another place once, its files from that time are not there for a server either: not in the
  feed, the history, the list of deleted paths, nor for `atSeq`. The router knows the former places of a project (state.md §17.2), as many as it keeps. That these paths were
  deleted stays in the feed and in `gone` of the index: without it, a server that was off would send the old folder up again. What is at such a place today is another project, and stays.
  **Not covered:** a folder that is no project (§17.1 there), and a single file that was moved in from another project. Their versions from before stay readable for a server under the old name,
  for as long as older versions are kept.
- **Its name stays known.** A server hears the path of each closed folder in `kept` of its `welcome`, in `folder.kept` and in `GET
  /v1/projects` (§6). It needs that: what is not shown is not deleted.
- **What a server keeps:** its own copy of the files from before, which stops syncing (§6), and what it read before the click. The
  router takes nothing back.
- **What still counts it:** the position of the namespace, and `usedBytes` of the router's whole storage. `trackedFiles` and `totalBytes` of a space and a
  namespace are for a server the sums of what it may see, in `GET /v1/status`, `GET /v1/spaces` and its `welcome`. The signed lists of machines (trust.md) are texts that nobody can cut: a list can name the root of a project
  whose values a server gets, never a file.
- **`DELETE /v1/ns/{ns}/keep/{id}`** opens it, for any computer. Without such a row the answer is the same.

Conversations, memory and environment values are not looked at by the router: a device holds them back itself, and it sends
none before the `welcome` of its connection has brought it the list (§6).

**What the router learns.** Of a folder that it never had: a number, `keptHere` of `device.status` (stream.md §7.6), and
nothing else. Of one that it has: the row, until "Sync again".

## 6. Every device hears of it

A device with the capability `keep_here` gets **the whole list** of the closed folders of its spaces, as `kept: { rev, folders:
[KeptFolder] }` in each `welcome` and in `folder.kept` each time it changes (stream.md §5.2). It answers nothing, and the router
waits for nobody: a device that was off hears the list when it connects, before it sends anything. `rev` only grows; a list
that is older than one that the device has heard since its program started changes nothing. One case is different: the list of a `welcome` has a lower `rev` than the
device knew before its `hello`. Then the router's storage went back to an older state, `rev` with it, and the device goes by this list and the ones after it.

- **New in the list:** the device writes an entry with the same id, `state` `kept`, the time of the click and the computer that
  keeps it, and the mark in the folder. A device without the folder writes the entry alone, makes nothing and fetches nothing.
  Its copy stays where it is and stops syncing.
- **A folder of that name that another computer keeps** and one that this computer's owner keeps are two entries.
- **Gone from the list:** an entry with `by` ends, however old it is (§7). One without `by` never ends that way: only its
  `hubPath` becomes empty, and that path goes into `was`.

**What is not shown is not deleted.** `kept` of an index page and of a feed page names, for a server alone, the closed folders of the
space (files-api.md §7.1, §8.2), since the answer leaves out what is in them. A server uses such a page only when it has an entry
for each of these folders. Without one, because the list of this section is still on its way or its disk takes no new entry, it
drops the page: it deletes nothing, writes nothing, keeps its position, and asks again. So no position passes a change
that the server was not shown, and no missing path is taken for a delete. The list comes on the same connection within a moment, or
in the next `welcome`.

A device without `keep_here` is sent nothing of this. It cannot be asked to keep a folder: a page says that its Lunafold has to
be updated.

**The lists of projects.** `GET /v1/projects` and `projects.changed` have `kept` beside `projects`, and nothing at or below a
closed folder in `projects`.

## 7. Sync again

On any computer, never on a page or a phone. It asks one question, because the folder goes up. **Its answer is the owner's yes, with
his finger or his password** (trust.md §5.1, `here`): the background program opens nothing without it, whoever asks.

- A folder that the router never had: the marks and the entry go, and it goes up like a new one.
- Else the router is asked to open it first. Without its yes nothing changes. After it the project is open for all.
- **On another computer than the one that keeps it:** the project opens for all, and the one that keeps it stays private with
  its own folder.
- **The folder has moved.** "Sync again" where it is now: the project gets its new name everywhere. "Sync again" at an old
  place (§3): that place alone syncs again, once the router opened it if it had closed it. What the router has there comes,
  and the moved folder stays private.
- **The rest has no clock.** From the router's yes on, the entry goes back by itself, however long the files take: it is
  tried again every `keepHereAgainMs` and after a restart. The person hears yes at the end, or after `keepHereWaitMs`.

The router took no change below the folder while it was closed. So each device compares, once and before the rule goes, the
router's index at every place of the folder with its own records. It names an old place to the router only when it has a
record there with a version of the router.

| Found | What happens |
|---|---|
| Newer at the router | It comes as always. Changed on both sides: both files stay (state.md §8.1) |
| Gone at the router, and its list of deleted paths (files-api.md §8.5) has it with a `deletedSeq` above the record's version | Somebody deleted it while this device did not listen: right before the click, or once another computer had opened the folder. The delete comes as always, and a file that changed here stays |
| Gone at the router, and that list does not have it any more | Only the record goes. The file stays and goes up again |
| Nothing left at the router once another computer had opened the folder | The folder of the computer that keeps it goes up like a new one |
| Gone here, in the folder that this very "Sync again" opened, or in a worktree that stands beside it | The owner's own delete or move: it goes up |
| Gone here in any other case: on another device, when another computer opened the folder before, after a restart, at an old place, or with the whole folder | The record goes, and the file comes again |

**A server has the whole project after it,** whatever it saw before: the comparison reads the index of the folder from its
beginning and never counts on the feed, whose position went past the folder while it was closed. That goes for a server that was on,
for one that was off, for one that was added meanwhile and never saw an entry of it, and for one with an old copy. A page
of this comparison whose `kept` names the folder again, or one above it, ends it: somebody closed the folder once more, and
the entry stays.

So **taking the rule away is no delete**: a file goes from a disk only when somebody deleted or moved it on another device. What
another entry keeps too stays as it is. An edit made while the folder was kept is a plain edit.

**A computer that was removed or lost** leaves its row: "Sync again" on any other computer opens it. One that joins again with
its old folder keeps what its list and its marks say.

## 8. The lines a person reads

A computer has its own list (`GET /v1/projects` of the control socket, config.md §3). A page has the router's, so it never has
the name of a folder that the router never had: it says the number.

| `place` | Line | When |
|---|---|---|
| `all` | All computers; with a server "All computers + gpu-box", with more than two "All computers + 3 servers" | the project syncs. A server counts once it has connected |
| `coming` | On its way | its first copy is not whole at the router, or it goes back (§7); only in the computer's own list |
| `here` | This computer only | an entry without `by` |
| `elsewhere` | Only on MacBook Air | closed, and another computer keeps it. A page says it of every closed folder, with "Your hub still has the old copy." under it |

The line says where a project goes. Whether it has arrived is the state of the sync (stream.md §7.6).

**A click that is not at its end** has no line, only its sentence: "Nothing of ml-training goes up any more. The rest follows by
itself.", or the reason alone when there is one, such as "A session is working in ml-training on gpu-box. Stop it first."

**An old place** (§3, `was`) has a row only when a folder is there, which is kept like any other, or when the workspace has a
project of that name. That one has neither a line nor a path, but the sentence "Your workspace has a project of this name too." and
"Sync again" (§7).

**In the menu bar** the row of a kept project has its line beside its name, and it is always among the `trayProjectsMax`. The last
line says what has no row: "45 more: lunafold projects". What a click came to stands there until the project changes or the menu
opens a second time, for `trayProjectsOrderMs` at most.

| Sentence | When |
|---|---|
| src belongs to the repository api, so it cannot stay on this computer alone. | a click on a part of a repository (§1); the terminal ends with exit code 2. A page says "src is part of another project, so it cannot stay on MacBook Air alone." |
| This project stays on MacBook Air only. | a click on a folder that is not here, and another computer keeps it |
| infra syncs again. | the terminal, after a yes to "Sync again" and the router's |
| The copies on your other machines stay there and stop syncing. | under "Keep on MacBook Air only" on a page, when there is another machine |

A page can ask a computer to keep a project (`POST /v1/projects/{id}/keep`, files-api.md §6.2): the router asks that computer with
`folder.keep` (stream.md §5.2) and passes its answer on. After `stopping` the page that asked says that answer in the project's row,
in place of where it is, and offers no second click, until the router has closed the folder or the page is loaded again. Nobody can
order a kept folder up from a page. With a list of machines a page only shows, and asks nothing (§10).

## 9. Before the first upload

`npx lunafold init` names what syncs as one in the folder before it goes up (`first-look --projects`, architecture.md §4.2): each
outermost repository, and each folder directly below the linked one that has a file outside a repository. A linked folder
that is a repository itself has none. The names of the first `setupNamesShown`, last used first, stand under the folder. Setup waits
at most `setupNamesWaitMs` for them before the step that opens a browser, which would cover them. While the look was cut,
or the names have not come, nothing says that they are all. The key `k` opens a list of at most `setupKeepListMax`.

What the person picks there, or names with `--keep-here <project>`, is written into the list of §3 before the background program
starts. When that fails, setup ends there: nothing goes up that he chose to keep. A folder that cannot be kept alone (§1) ends
setup with the name of its repository, and that choice is forgotten. A computer that joins has an empty folder, or its own old
one with its list and marks, and is asked nothing here; `join --keep-here <project>` writes into that list too. When not everything
has room at the router, setup asks once more, with the largest projects by name (state.md §2.6).

## 10. With signed changes (D-1239)

**State: built.** Where §1 to §9 say something else about who is believed, trust.md, state.md §18 and this section
count. The question is the same as everywhere: what may the hub's word do alone? **It may stop the sync of a folder. It may
never start it again.**

- **The computer that keeps a folder** (an entry without `by`) goes by its own list and marks alone. It sends nothing of the folder, and it takes no
  change at or below it, whoever signed it and whatever the hub says. That goes for a change of a server and of another computer alike.
- **On every other machine** an entry comes with the hub's list (§6). It needs no signature, since it only stops the sync there. An invented
  one is a nuisance: the folder says `Only on MacBook Air`, and "Sync again" ends it.
- **Such an entry ends only when a computer signed it.** "Gone from the list" (§6) alone is not enough: else a hub could have a machine send up what its
  person wrote there since the click. The entry ends when the hub's list does not have it any more, **and** the folder's own entry at `hubPath` checks out
  (state.md §18.4), is of a computer, and its `stamp` is above this device's `K` and above the time, by this device's clock, at which it wrote the entry.
  A signed delete of the folder by a computer, as new, ends it too: it was opened, and then it went. An entry for a copy of the folder goes by the folder itself.
- **Found once, it holds for that entry.** The device writes `accepted` into the entry before it takes anything of the folder. A full disk, a cut line or a restart can stop it
  in the middle, and by then its own `K` is that `stamp`: the next try goes on, and does not ask for a later one. A new closing is a new entry, without it.
- **"Sync again" makes that signature:** right after the hub opened the folder, the computer sends a `mkdir` of it, with the `version` of its entry as `base` and
  as `before` its own `K`, or the stamp of that entry when it checks out and is higher: a folder has no text that somebody could lose.
- **Until then** the folder stays as it is there, with the line `Your hub says that work/shop syncs again, but no computer of yours signed that. Its files here
  stay here.` The same line comes when the clock of the other computer is behind. "Sync again" on this computer ends it.
- **The comparison of §7** goes by signed deletes and not by `deletedSeq`: a file goes from this disk only for a `gone` that checks out (state.md §18.6).
- **The page only shows.** It asks no computer to keep a folder: `folder.keep` and `POST /v1/projects/{id}/keep` are not in this version, and a computer
  refuses the message (trust.md §6.1).

A tester tries: a server's signed change in a kept folder; an empty list of closed folders, on the computer that keeps one and on another one with an edit
made since the click; an old signed `mkdir` of the folder beside that empty list; an invented row. No file leaves a machine, and none changes.
