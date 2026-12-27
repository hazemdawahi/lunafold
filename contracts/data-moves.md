# Big files between devices: the router's records, who gets what, and the words for it

Implemented by: B1 (`router/src/control/`: `data/` the records, the transfers and the messages, `data-plan.ts` the
planner, `data-lines.ts` the lines of the page) and A3 (`app/internal/runtime/datasync/` a device's loop,
`app/internal/runtime/datalink/` the key on a server and what a host can say). Shapes:
`contracts/schema/data-moves.json`. data.md is the law for what is data, its versions and its bytes; this file says who
hears of them and who moves them. Limits are config.md §9 names. Decisions: DECISIONS.md §78.

**Switched on by the capability `data` alone** (§2): a device whose `hello` lacks it syncs every file as state.md says,
`maxFileBytes` included, and so does every device at a router whose `welcome` lacks `data`.

## 1. What it is for

A session runs on a server, and its data is there by itself. The work goes on meanwhile, a cut goes on where it stopped,
and the results come home by themselves. Nobody is asked about a size, a transfer or its speed.

**This is the way for what the router cannot carry** (data.md §2.1): what is over `maxFileBytes`, what the router has no room for,
and what git ignores in a data folder. Every other file goes through the router, so it reaches a computer that has no way to
the server, and one that comes when the first is off.

The router keeps who has what and decides who gets what. It never sees a byte of a big file, a manifest, or a file's
name inside a pack. The bytes go straight between a computer and a server that it reached over SSH (data.md §6).

**Where there is no straight path there is no transfer yet:** between two computers, between two servers, and between a
server and a computer that has no key to it, such as every computer when the server was added with the pasted line. The
file stays where it is, and the page says where (`no_path`, §7).

## 2. Old and new versions side by side

- A device says that it can do this with the capability `data` in its `hello`, the router with `data: true` in its
  `welcome`. Neither sends a message of §3 before it has seen the other's word. A device without the capability gets no
  message, no transfer and no line in a view, and it does not count as a holder.
- **At a router without `data`** a device leaves its big files to the file sync, as if it did not know them. Until the first
  `welcome` after its start it does not know which it is. A file that is data by the rules then waits, and nobody sends it.
- A device without the capability keeps its ordinary files as they are. When one of them becomes a big file elsewhere, its
  index entry stays, marked (§4.5), so nothing is deleted or replaced there.
- A message, a field or a word that a side does not know changes nothing (README §2). An unknown `why` reads as `waits`
  without a reason.

## 3. Messages

Each has an `id` and is answered with `ack` or `error` (stream.md §4). An `ack` has the shape of the third column as its
`result`. All are at most `wsMessageMaxBytes` long.

| `type` | Shape | `ack` | From, and when |
|---|---|---|---|
| `data.say` | `DataSay` | `DataSaid` | device: what changed in its copies, after a look |
| `data.hold` | `DataHold` | `DataHoldResult` | device: what it holds, for each workspace, once a connection |
| `data.report` | `DataReport` | none | device: its disks, its paths, where a program works; once a connection, then when it changed |
| `data.only` | none | `DataOnly` | device: which big files it alone has (§7), as before a stop (power.md §11.3) |
| `data.moved` | `DataMoved` | none | device: how a transfer goes |
| `data.changed` | `DataChanged` | none | router: a delete or a move that this device's copy has not followed |
| `data.transfer` | `DataTransferOrder` | `DataTransferResult` | router: a transfer that this device gives or takes |
| `data.cancel` | `DataCancel` | none | router: a transfer that nobody wants any more |

A page that shows files gets `data.view_changed {spaceId}` (`DataViewChanged`), without an `id`, and asks for the view again
(§7). For one workspace it comes at most every `dataProgressMs` while a transfer only goes on, and at most every
`dataPlanEveryMs` for all else: an end, a removal and a device that falls asleep are on the page at once.

### 3.1 After a connection

1. The device sends `data.report`, then `data.hold` for each workspace, then the `data.say` that was not answered.
2. The router answers, sends the `data.changed` that the device's copies need, and plans (§5).

### 3.2 `data.say`

`changes` are 1 to `dataSayMax` `DataChange`s (data.md §4.1), in the order in which they happened. `answers` has one
`DataAnswer` for each, in the same order. One that is refused stops no other. `changedAt` of a `put` or a `move` is the time of
the file itself (data.md §2.4). It decides which result comes home first, and nothing else.

| Field | Type | Meaning |
|---|---|---|
| `set` | DataSet | the record as it is after the change, also with an `error`; absent when there is none |
| `held` | string | the change waits for the owner (§4.3): it is not done, and the device says it again after each look |
| `rejected` | `true` | the owner said no to it (§4.3) |
| `older` | `true` | with `conflict`: what the device has is an older version of the same file. The one of `set` takes its place, or nothing when that is deleted. The old one goes to the trash, and there is no conflict copy (§4.5) |
| `waits` | `no_path` | nothing was done, and the file stays where it is: no device could fetch this version (§4.4). The device says it again after later looks, at most every `dataLookEveryMs`, and when its paths change |
| `error` | {`code`, `message`} | `conflict`: take the version of `set` first (data.md §4.2); with an `entry` in `set`, the file is an ordinary one by now (§4.5). `not_found`: no such data set. `invalid_state`: the index has a newer version of this file, or one that the device did not name. It applies that first, and says the file again after the next look (§4.5). `invalid_request`, `invalid_path`, `never_synced_path`, `protected_path`: a record that no device could act on. `forbidden`: a server is not picked for this project (§5.1); the file stays where it is. `platform_quota_exceeded`, for the whole message: say it again after the next look |

- A change is said until an answer comes. The same change twice changes nothing.
- **A device also says what Lunafold did:** a `drop` once a version that was deleted elsewhere is gone here, and a
  `data.hold` once it followed a move. Both only correct the list of holders (data.md §4.2). Not a `put` after a move:
  that would bring back what was deleted meanwhile.

### 3.3 `data.hold`

| Field | Type | Req | Meaning |
|---|---|---|---|
| `spaceId` | string | yes | |
| `count`, `digest` | integer, string | yes | how many data sets it holds there, and the SHA-256 of the line `<version> <manifestId> <path>` and a line feed for each, in the byte order of the paths |
| `held` | [{`path`, `version`, `manifestId`}] | no | a page of them in the same order, at most `dataSayMax` |
| `after` | string | no | the page begins behind this path; absent: at the first |
| `last` | `true` | no | nothing comes after this page |

A device holds a version when it is in place there. What it has not said yet, what is deleted, and what is on its way do
not count. The first message has no page. The router compares it with its own list of that device's copies. When both
are the same, the answer is `{more: false}`, which is nearly always so. Else, and when one of them is a copy that the
router wants to hear again, `{more: true}`, and the device sends every page.

The router takes each page as the truth for the paths between `after` and the page's last one, or the end with `last`: a
copy that the page lacks is none, and one that it has counts from now on. `unknown` in an answer names the paths of the
page that the device has to say again, as a `put` with the version that it holds as `base`:

- The router has no such version: no record, a lower number, or other bytes under this number. Its storage went back to
  an older state, or an answer was lost.
- The router has the same bytes under another number. The answer to the `put` gives the device the right one.
- Nobody else has a copy that is as new, or the data set was deleted because nobody was known to have one (§4.4).

Of a copy that a newer version replaces at that moment the device says nothing. It says `data.hold` again when that is over.

So a lost answer, a lost message or an older state of the router's storage heals with the next connection.

A device whose folder is another one now, such as a server with a new container, forgets the copies that it lacks at once
and says `data.hold` again. So a file that a program writes there before the router heard of it has `base` 0 (data.md
§4.3), and takes nothing away from the others.

### 3.4 `data.report`

| Field | Type | Meaning |
|---|---|---|
| `disks` | [DataDisk] | one for each disk with a workspace: `spaceIds`, `free`, `total`, `reserve`, `promised`, `trash` and `yields` in bytes, as data.md §5.5 counts them. `yields` is the part of `trash` at most that gives way when a version needs the room (data.md §5.6). Two workspaces on one disk are one entry |
| `reach` | [{`deviceId`, `ownNetwork`}] | from a laptop: the machines it has a key for. `ownNetwork`: the address of the machine is one of the network that the laptop is in now (§10), so no provider counts the bytes |
| `busy` | [{`spaceId`, `root`}] | the project folders where something works now: a turn that runs, or a program that goes on. An agent that only waits for its next prompt does not work |
| `costly` | boolean | this device is on a network that costs money or that its owner told to save data |
| `transfers` | [string] | the transfers that this process knows |
| `paused` | [spaceId] | the workspaces that the owner paused on this device: their big files stay as they are here, in both directions, until he resumes. Absent: none |

It is sent again when something else than `disks` changed, with the room of that moment. The room alone is a reason when
there is more of it by `dataBatchBytes`, at most every `dataProgressMs`, since a version can wait for it. Nothing waits for
less room, and a job can write all day: that is said once in `dataLookEveryMs`, and at once after a transfer that found too
little. After a connection and after a wake the device looks at the facts before
it says anything, its disks too: the network can be another one, and somebody else can have made room. The router keeps
the last one, so it can tell a path to a device that sleeps from no path.

**`transfers` is what ends a transfer that nobody runs.** A device names a transfer from its `ack` on until it said how
it ended. One that it took, and that a later report lacks, has ended: the device started anew, or its last word was
lost. The router needs no other sign for that, and `data.hold` says whether the version arrived. One that the sender
lacks after the receiver said `whole` or `later` has not ended: the sender is done with it before the receiver is.

### 3.5 `data.transfer`, `data.moved`, `data.cancel`

`DataTransferOrder`: `transfer` (data.md §6.5, with its `secret`), `background` (nobody waits for it, data.md §6.2),
`asked: true` when the owner asked for it (§8), and `together` for a folder that has to appear whole (§6).

**A device follows the router in what it sends where.** It does not hold a list of its own of the projects that the owner
picked, so whoever takes the router over can send any big file to any server that this computer has a key for (security.md).
It can send none to a server of its own.

**A device takes no transfer with another side that it does not know:** the id of the other side is a device's id, and on
a laptop one of its own `reach`, else it answers `unavailable`. The id names a folder with a key and settings of ssh.

**The router tells the machine first, and the laptop only after the machine's `ack`.** The laptop is the one that calls,
and a machine that has not heard of the transfer would refuse it. Each has `dataAnswerMs` to answer. When the receiver
has the version whole already, it answers `{whole: true}`, and there is no transfer: a laptop that gives is told
nothing, a machine that gives gets `data.cancel`. The receiver names it in its report and says `placed`, as for any
other.

**The secret lives in the memory of the router and of the two devices,** in no table, file or log. When the router slept
or started anew, a transfer that runs goes on: its row has everything but the secret. The row is made once the transfer
ran for `dataSaveAfterMs`, so many small files cost no row each, and written again at least every `dataStandstillMs`
while bytes move, so a router that slept still knows the speed. A transfer is never told a second time. When a device
needs it again, there is a new transfer with a new secret, and nothing that arrived is lost (data.md §5.3).

`DataMoved`: `transferId`, `state`, `pieces` and `bytes` that came over the line for this transfer, `left`, the bytes
still to come, and `code` with `failed` and `later`.

| `state` | From | Meaning |
|---|---|---|
| `moving` | receiver | at work. At most every `dataProgressMs`, and at least that often, **also while it reads its own disk and nothing comes** |
| `whole` | receiver | every byte is here and checked. It is in place soon, or with the rest of its folder (§6) |
| `placed` | receiver | in place: the device holds it. The transfer is over |
| `later` | receiver | whole, and a program uses the copy that it replaces (`locked`). The device tries again by itself, and says `placed` then |
| `failed` | either | over, with the reason in `code` |

A transfer of which the receiver says nothing for `dataStandstillMs` while it is connected has ended: the router cancels
it on both sides. A receiver can read forty gigabytes of its own disk before it asks for a piece, so a limit for bytes
that do not move would have to know every disk. A receiver that says that it works needs no such limit. A router that slept
does not know the last word, only the row. It takes the word for as young as it can be, `dataStandstillMs` after the row or
when the receiver connected, so a silent transfer ends after 10 to 20 minutes then.

`data.cancel {transferId}` ends a transfer on the device that gets it. What came stays, as after any cut. A receiver
that got more than it said says a last `failed` with its numbers, since the bytes of a month are counted by them (§5.7).
A word about a transfer that has ended counts its bytes, and `placed` that the version is in place. A router that does not
know the transfer any more answers `placed` with `not_found`, and the device says `data.hold` for that workspace. Else the
router would take the version for lost when the device that gave it has it no more, and an older one would count (§4.4).

**Where the laptop's network costs money,** the laptop stops at once what is not `asked`, also when it cannot hear the
router, and goes on when the network costs nothing.

### 3.6 `data.changed`

`sets` are at most `dataSayMax` of {`set`, `from`}: records whose current version this device's copy has not, and that
need no bytes. `from` is where the copy is on this device when the data set was moved, also when it was moved twice
meanwhile.

- With `deletedAt` alone the copy goes to the trash (data.md §5.4), and the device says `drop`. Two others hear it too: one
  whose `put` met the version that is deleted now, so it waits for nothing any more (§4.4), and one that never had the big
  file, when the path has a marked entry (§4.5): it can still have the small file from before, and that goes the same way.
  The latter for `historyRetentionDays`.
- With `deletedAt` and `entry` the file is an ordinary one again (§4.5, or a line that was taken off the list, §8): nothing is deleted. The data layer lets go of it, and
  the file sync brings that version of the entry.
- With `from` the copy is renamed, and the device says `data.hold`. When the version is at its new path already, the word
  came twice or late. Nothing is renamed then: what is at `from` can be a newer version with the same bytes (D-988).
- A copy in use waits, and the device tries again with the waits of §5.4. When it is lost on the way, the next
  connection's `data.hold` shows the old version, and the router sends it again.

A new version is never told this way: it comes with a transfer.

## 4. Records

### 4.1 What the router keeps

- For each data set its `DataSet`, also when it is deleted: a version never goes back. The table of data.md §4.2 says
  what a change does, and §4.4 here where that is not enough. `examples/data-moves/DataStories.json` is normative: every
  row of the table, and longer stories, with the record, the holders and the answer after each change. The router and the
  Go stand-in of it both run them. `DataStories.index.json` has those of §4.5, for both as well, and
  `DataStories.held.json` those of §4.3, which the stand-in does not know.
- With the first version of each data set, the version of the index entry that it came from (§4.5).
- For each project of a workspace, the servers that the owner picked for it (§5.1), as a row of its own from the moment of
  his act. The project is the innermost one of state.md §17.3 above the folder that he named, else that folder itself; for a
  file that he brought, the folder that its data folder (data.md §2.2) is in, else its own. A row ends when its server is
  removed or has the workspace no more.
- For each copy: the device, the version and its manifest, since when, whether it came by a transfer, and after a move
  the path where that device still has it. A device that was removed, or that has the workspace no more, has no copy.
- For each device its last report, and for each server the bytes that went out of it in this month (UTC).
- For each transfer its row without the secret.

**A day of Cloudflare's free plan reads 5 million rows and writes 100,000,** and past one of them the router does not
start before the next day. So the records of a workspace are no row each. They are pages of at most `dataPageMaxChars`,
and beside them one row for each message that changed some. After `dataLogMaxRows` of those the pages are written anew.
A router that starts anew reads a few pages and at most that many rows, however many data sets there are.

A deleted data set of which no device has a copy is forgotten after `historyRetentionDays`, and before that when there
are more than `dataDeletedMax`, the oldest first. One whose index entry is marked (§4.5) is never forgotten: without the
record the entry would count again, and bring back what was deleted. A path that data sets were moved away from keeps the last
`dataMovedToMax` of their new ones.

### 4.2 Limits of what a device may say

A device speaks only of the workspaces that it has, and only of itself. The router checks each change as a device checks
a record (data.md §4.1), since another device acts on it.

When `doRowsReservePercent` of the day's rows or requests is all that is left (files-api.md §3.3), the router takes no
`data.say` and starts no transfer until the next day: sessions, files and the page need the rest.

### 4.3 Many deletes at once

The limits of state.md §9 hold here as well. A laptop's change that takes files away from other devices counts with

- a `delete` that counts for everyone: the `files` of the data set;
- a `put` that takes files out of a pack: by how many `files` is less than before.

It counts nothing when no other device has a copy, since nobody else loses anything, and a move counts nothing. When the
sum of one device in one workspace within `massDeleteWindowMs` is more than the larger one of `massDeleteMinFiles` and
`massDeletePercent` of all files of the workspace, ordinary ones and those of data sets, the change is **held**: the
record stays, no other device hears of it, and the answer has `held`. The same change said again has the same answer.

**One question for both kinds.** The deletes of ordinary files and of big ones by one device in one workspace add up in one
window. When one kind is held, what the device deletes of the other in the next `massDeleteWindowMs` joins it: the owner sees
one confirmation with the sum, and his answer counts for all of it. `rm -rf` of a project asks once. A yes to a question of
big files alone has an empty `CommitResult`: nothing in the index changed.

- When the owner confirms, the router does the change if its `base` is still the record's version, and else drops it.
- When the owner rejects it, the answer is `rejected` with the record from then on, until that device holds the version
  again or the record has a newer one. With that answer its copy counts no more. The device takes the version back out
  of its own trash (data.md §5.6) and says it with the next look; what is not there comes with a transfer. After
  `guardConfirmationTtlDays` without a word a held change is rejected.
- A pack that lost as many files as it got shows no difference and is not held. What it lost waits in the trash of each
  device for `historyRetentionDays`, as after every change.

### 4.4 Where the table is not enough

The router does not always know the truth: an answer was lost, a device sleeps, or its own storage went back to an older
state. Then a file must not go, and none may wait for ever.

- **Nobody has the current version any more,** since its server is gone or deleted it, and others have an older one or
  a file of their own. A `put` with any `base` makes the next version. The newest copy that there is counts as one: the
  router asks for it with `unknown` (§3.3). Such a version does not go to a server that deleted the lost one.
- **A delete counted only because no other device was known to have a copy.** A device that turns up with one hears no
  delete. It says its copy (§3.3), the data set is there again with the next version, and that does not go back to the
  server that deleted it. A `placed` that comes after such a delete does the same.
- **The router's storage went back.** A `base` above the record's version was the router's own once. A copy that is said
  again after `unknown` keeps its number, so the newest one counts, whichever device comes first. Any other `put` makes the
  version after its `base`. A `base` counts up to `dataVersionMax`, or to the record's version when that is higher. When
  a number was given twice, the router's version gets the next number, and the device takes it over its own. What goes is
  in the trash of its device (data.md §5.6).
- **Somebody changed a file and changed it back.** A copy with the same bytes under an older number is the current
  version: a change on top of it is no conflict.
- **A `put` met a `conflict`.** Its device wants the version that it met, also where §5.1 would not give it: it cannot
  say its own before.
- **A version that nobody could fetch never becomes the one that the others wait for.** While another device has the current
  version, a `put` is done only when its device has a straight path (§5.2), also to one that sleeps, to some device that has
  the file or wants it. Else the answer has the record as it is and `waits: "no_path"`, and nothing is done. So what the others
  make goes on between them. A delete and a move need no bytes and are done.
- **The first time that a computer and a server meet in an input folder** (data.md §2.2), the computer's file has the name on
  both. While only servers made and have the file, a computer's `put` with `base` 0 and other bytes is the next version, with
  that computer as `origin` and `home`, and no conflict. So what a program made up on a server, before the data came, never
  takes the place of the data. The server gets the version as any other, and keeps its own file as a conflict copy.
- **A conflict copy is moved.** It got a name of its own, so it is a file like any other: the new record has no
  `conflictOf`.

### 4.5 A file changes hands

A file grows, git begins to track it, a rule changes: then an ordinary file becomes a big one, or the other way round. Every
file is with exactly one side at any time, the index of state.md or the records of this file. The router has both in one
database, so it says who has a file, and no device compares two lists.

**An entry is marked.** Each index entry that the router sends, in the index, in the feed, alone, or as `current` in a
conflict, has `data: true` when the path has a record of `kind` `file` without `entry`, a deleted one too. The entry itself
stays as it was. A device that knows big files does not apply it, and does not delete, move or replace the file for it. Any
other device knows no such field and sees the ordinary file as before.

**From ordinary to big.** The `put` of a file that the index has, or had here, names that entry: `entry: {version, same}`.
`version` is the last one that this device applied or sent, and `same` is `true` while the file still has its bytes. `E` is
the version of the index entry now, and `F` the one from which the record's first version came. The first row that fits:

| The record | The `put` has | What happens |
|---|---|---|
| none, or an ordinary file again whose `set.entry` the `put` names | `base` 0 and an entry older than `E`, or none while there is `E` | `invalid_state` |
| none | else | version 1, with `F` = `E` |
| live | the bytes of the current version | the device has it |
| live, or deleted by a device | `base` 0, `same`, and an entry not newer than `F` | `conflict` with `older` |
| live, still the version that came from `F` | `base` 0 and an entry newer than `F`, or `F` itself when that version was said with `same` | the next version: it was made on the same file |
| an ordinary file again | an entry older than `set.entry`, or none, while there is `E` or with `same` | `conflict`, with `entry` in the `set` |
| any other | | the table of data.md §4.2, and §4.4 |

- **On top of a deleted record a `put` is the next version,** also from a device that never had the file. Nobody applies its
  marked entry, so no device is told to take that first. The same when the ordinary file was deleted too: there is no `E`.
- **`older` never hides work.** `same` says that nobody changed the file here since it came. A device that has a change of
  its own gets the ordinary `conflict`, and with it a conflict copy.
- After a delete that counted only because no other device was known to have a copy (§4.4), a `put` with `same` makes the
  next version, and no `older`. The same when no device has the current version any more: there is nothing to take in its place.
- **A move to a path that has an entry which is not marked** is no move: the device says the file there as a `put`.

**From big to ordinary.** A device that has the current version commits the file as any other (state.md §4), on top of the
entry that is there, with `fromData`: the record's version. In the same transaction the record ends: it gets the next
version, `deletedAt`, and `entry`, the version of the new entry, and nobody holds it any more. So there is no moment without
the file, and no second message that could get lost. Every other device hears it by `data.changed` or finds the unmarked
entry, whichever comes first. It lets its copy go and applies the entry, or the delete of it when both came together. A copy
that was changed there since becomes a conflict copy as any other (state.md §8), and one that was deleted there is a delete of
the new entry, unless that is another version. Only a delete that the router heard in between, on the version that ended,
deletes nothing: the file comes back. So does one that was renamed then, at its old path, beside the one at the new path.

- A put without `fromData`, or with another version than the record has, is `409 conflict` with `data: true` in the item,
  when a device that knows big files, the page or WebDAV sent it. The file is a big one, and the device lets its data layer
  have it.
- The same for another version than the record's when that is deleted, unless it has `entry`: the file was deleted since the
  device had it, and the device follows that. And for anything below the path of a big file.
- **A link or a folder at the path of a big file** goes up in the same way: the `put` or the `mkdir` has `fromData`, and the record
  ends with it. On a server the big file's `delete` would only drop its own copy (data.md §4.2), and the folder could never
  go up. What is in the folder follows in a later commit.
- **What the page or a network drive does to a folder,** or to one file:

  | It | The big files in it |
  |---|---|
  | moves or renames it | go along, also those without an entry: a new version at the new path, which the devices follow as any move (§3.6). A marked entry stays marked there, also that of a deleted one |
  | copies or deletes it | `409 conflict`, with an item for each big file that has an entry, at most 20, and `data: true` in it. Nothing is done. The router has no byte to copy, and only a device keeps what is deleted in its trash |
  | moves or copies something to where a big file is, or a folder with one | the same `409` |

  A big file without an entry, such as one that git ignores, is not in the index. A copy or a delete of its folder leaves it
  where it is, as it does with every file that git ignores.
- **A device that does not know big files** may still write such an entry. It stays marked, and that device's version comes
  to the others when its program is new: it then says the file with that entry (the fifth row, else a conflict).
- A commit that makes an entry at a path without one, while the record there is deleted, makes the path an ordinary one,
  whoever sent it: the record gets the next version and `entry`. So does a write of the page or a drive on top of a marked entry
  whose big file is deleted. A device that the router does not know any more counts as one that knows no big files.
- A line leaves a pack for the file sync only when git tracks the file by now and no rule file ignores it any more. The file sync
  puts the file, on top of the entry that it can have from before, and the pack's next version has no such line. The order of the
  two does not matter. The `put` has no `fromData`: a pack does not end with one file.
- **An old entry under a line.** A folder that was synced can be ignored later. Its small files go into a pack then, and their
  entries stay in the index as they were, without `data`: the router marks only what has a record of `kind` `file`. A device takes
  such an entry for a marked one while a pack that is here has the file. So the old text never replaces the line, which is newer.
  A program that deletes the file where no rule leaves it out deletes the entry too. Where a rule does, no device sends that
  delete, as for any file that git ignores: the file comes back from the entry when the rule goes, and on a computer that joins.

**On a device.** The file sync and the data layer use the same rule for what is data (data.md §2.1), and:

| The file is | The file sync |
|---|---|
| data by the rule, and the router has answered for it | sends no put and no delete, applies no marked entry, and lists it nowhere. It keeps the version of the entry and the file's last size and time, so an older program that is started again finds nothing changed |
| data by the rule, and the router has not heard of it | sends no put. It still sends the delete of an ordinary entry, and applies an entry that is not marked |
| no data by the rule, while the data layer has it | puts it with `fromData`, once it read which entry is there now |
| at a marked entry, and no longer data by its size | leaves it to the data layer: once data, always data (row 9 of the rule) |
| data only without room (rows 4 and 9), and the router has not heard of it | asks for the room. It sends the file when it fits, and leaves it to the data layer when it does not |

- **The way back.** When there is room again, a file that is data only for want of it goes up with `fromData`. The device asks at
  most every `uploadHoldRetryMs`, and at once when the owner changes the budget. It brings one file at a time, the smallest
  first. A file that the router cannot carry at all stays data.
- **Only the file itself waits.** A change that the router refuses, and that no rule here can mend, is left out of its commit
  and tried again later. Everything else in that commit goes up.
- **A version that a rule here leaves out** is noted, and not written. The file of the one before can still be here. It goes on as
  that older one, so nobody takes it for a change of the newer one. When the rule goes, the newest version takes its place, and
  only a file that was changed since becomes a conflict copy.
- **"As it was" is the data layer's own word:** a file counts as unchanged when it has the size, time and number that the data
  layer noted when it put or read the version there. A file that is only there when the news comes can be a change.
- **A file at the place of a folder with big files** waits until those are deleted here, at most `uploadHoldRetryMs`. Then the
  folder becomes a conflict copy. Marked entries go with a folder that something else replaces.
- **What belongs to a database at this moment** (`-wal`, `-shm` and `-journal` beside a file, §11) stays on its device while the
  database is a big file. One that the router has from before goes up when it is empty or gone.
- **Names.** On a disk that tells two spellings apart, a big file's name is a known one, so the newcomer is renamed (state.md §5.3).
  A file whose name on the disk is not in NFC goes through the router: no big file can have such a name.

- **Folders.** The folder of a marked entry is never deleted at the router, and a device does not make a folder that has
  nothing but marked entries. When it lies empty on the disk, it goes from there alone.
- Room on the disk is counted without the marked entries.
- **An older program that is started again** finds the version and the file as they are, so it makes no conflict copy. A file
  changed since goes up on top of the marked entry, as the ordinary file that it was. One over `maxFileBytes` stays where it
  is. A big file that was deleted meanwhile can come back there from its entry, and only there.

## 5. Who gets what

The planner is one function without a memory: from the records, the copies, the devices with their reports, the projects
and the transfers that run, it says which transfers to start, which to end, and what each thing that is wanted waits
for. The same facts give the same plan. It runs when a fact changed, and at the time that it named itself, at most every
`dataPlanEveryMs`; only the plan after a transfer that ended waits for nothing. **The room on a disk is a fact only where
something waits for it:** a job that writes says a new number every half minute, and each plan of a router that slept reads
all records.

### 5.1 Who wants a data set

- **A computer** wants every data set of the workspaces that it has. One that a server made in an input folder (data.md
  §2.2) is an exception: it stays there until somebody asks for it, since that server got it from a source that is still
  there.
- **A server** wants the data sets of a project once the owner picked it for that project, and keeps them current from then
  on. He does it when he starts a session or a command of the project there, when he moves a session there, and when he brings
  a file of it there (§8). It never gets those of another project. Nothing here moves a session. **Only his act counts:** not
  a session that the server registers or leases itself, not the folder in which one goes on, and nothing at a connection.
- **What a server says counts only there too.** Its `put` or `move` in a project that it is not picked for is `forbidden`,
  and what it says it holds there counts for nothing, unless the file came to it by a transfer. A project inside the folder of
  a picked one is picked for this. What it made elsewhere stays where it is.
- **Whoever is asked for** (§8) gets it: a path that the owner wants on a device, or a server for itself, in the
  projects that it has.
- A conflict copy stays on the device that made it until somebody asks for it.
- **A server that deleted its copy does not get that version again by itself:** a training that clears its old
  checkpoints would find them back. A newer version comes. A copy that Lunafold itself removed, or that a container made
  anew lacks, comes again.

### 5.2 From where

From a device that has the current version, is connected, and has a straight path: one of the two is a laptop whose
`reach` names the other. A version that is on its way is not ended by a newer one: the sender keeps its bytes (data.md
§5.2), and a file that is written faster than the line is would never arrive. A delete and a move end it.

### 5.3 In which order, and how many

At one receiver: first what is in `.git/`, since git needs it there; then what somebody asked for, the owner or the
server itself; then the projects in which a session runs there now; then the rest. Within each, the newest
change first, by the file's own time that its device said (`changedAt` of a `put`), and never later than when it said it.

One transfer runs at a time on each of the two connections between a laptop and a machine (data.md §6.2): one for what
somebody waits for, one in the background for the rest. Somebody waits when it was asked for, or when a session of that
project runs on the receiver now.

**Order is all that a server gets by asking.** Below, "asked for" means the owner, on the page or on a computer. An agent
on a server never spends the owner's money or his disk by asking.

### 5.4 What waits, and why

| `why` | When | Until |
|---|---|---|
| `paused` | the owner paused the workspace on this device (`device`), or on the only one that could bring it | he resumes it |
| `asleep` | a device with the version and a path is not connected | it is |
| `no_path` | none of the devices with the version has a straight path | one has |
| `no_room` | §5.5 | the receiver's report has room, or the data set got smaller |
| `in_use` | a program uses the copy that it replaces | the device placed it |
| `costly` | the laptop's network costs money, and the owner did not ask for this one | it does not |
| `paced` | §5.6 | that long |
| `month_limit` | §5.7 | the next month |

A transfer that failed is planned again after `dataRetryMs`, twice as long after each further time, at most
`dataRetryMaxMs`. The wait ends at once when one of the two devices connects, when its report has another path or
network, when there is a new version, and when the owner asks. One that the receiver refuses by its own rules
(`forbidden`, `invalid_request`, `invalid_path`, `never_synced_path`, `protected_path`) is planned again only with a new
version.

### 5.5 Room

- **By itself** Lunafold fills a device only up to `machineSpaceMaxPercent` of what is free there, together with what it
  brought there already and the trash, but for the part of the trash that gives way (`yields`), and not with the copy
  that the new version replaces.
- **Down to the reserve,** and never below, goes what somebody asked for, and on a server the data of a project in which
  a session runs there now.
- What runs already and what this plan starts count with what is still to come: what came is in the free bytes already.
  The receiver has the last word: it looks at its disk before and during each transfer (data.md §5.5), and
  `failed {insufficient_storage}` reads as `no_room`.
- The router never tells a device to remove a copy.

### 5.6 Results come home

A data set whose current version a server made goes to the computers. While something works in its project on that
server (`busy`), only the newest file and the pack of each results folder go, and to each computer at most one every
`dataResendMinMs`. The rest is `paced`. When the work ends, everything goes. So a checkpoint that is written again every
half hour travels once a day, and the last one at the end.

What is smaller than `dataMinBytes` comes home while the work goes on, once nobody has written it for a while (§9). A log that gets a line
every few seconds comes at the end. **The small results of a project have a share of the day:** `dataResultsDayBytes` to each
computer. What is used of it grows back evenly over a day, and what does not fit is `paced` until then. So a file of 60 MB that
is written again every five minutes sends one gigabyte a day and not seventeen. What the owner asked for is never paced.

### 5.7 What a server sends out

Providers bill for bytes that leave a server. Nothing that the owner did not ask for leaves one after
`dataAutoOutboundMonthlyBytes` in this month, counted before the start, with what is still to come of the version. A
transfer that would pass the limit, or whose laptop's network became costly, ends unless the owner asked for it.

**The last version is the one that counts.** While something works in a project, its results stop `dataOutboundKeptPercent`
before the limit, and are `paced`. That part of the month is for what the project has when the work ends.

Every byte counts, also of what the owner asked for and of what stayed in the laptop's own network: the count is on the
safe side. There is no limit where a laptop reaches the server in its own network. The router counts what the receivers
say. It saves the sum every `dataOutSaveBytes`, when a receiver goes away and when a transfer ends. A receiver that
started anew has forgotten its numbers, and a router that slept the last of its own: what is missing of `left` since the last
number that is known came over the line as well, and counts with the first word of the next transfer. A server that was removed
and added again starts at zero.

## 6. A folder that appears whole

Half a dataset is of no use, and a program that finds the folder would train on the half. So the data sets of an input
folder, its pack and its big files, come together the first time: when the receiver has none of them. Each has a
transfer of its own, with the same `together`:

| Field | Type | Meaning |
|---|---|---|
| `id` | string | the SHA-256 of the line `<manifestId> <path>` and a line feed for each member, in the byte order of the paths |
| `path` | string | the folder |
| `count` | integer | how many data sets belong to it |

The receiver keeps each one whole and out of sight. When it has `count` of one `id`, it places all of them as one
(data.md §5.4) and says `placed` for each. When a member changes meanwhile, the others have another `id` and are told
again, also those that wait for a program (`later`). What is whole already is answered with `{whole: true}`. When the folder does not fit as a whole, none of it
starts. Once a part of the folder is in place, each of the others comes alone, also one that was told with a `together`
before: there will never be `count` of it.

A folder is recognised by its path: the first name below the project's folder that is a data name of data.md §2.2, when
it is one for inputs.

## 7. What the page can say

`GET /v1/data?spaceId=<id>`, for the owner on the page and for a laptop, not for a machine → `DataView`: `spaceId`, and
`lines`, one for each data set that is not deleted. `ways` has the servers that some computer has a key for (`reach`, §3.4),
also while one sleeps: to any other server nothing goes that the hub cannot carry, and the page names the one command that
changes it. An older router leaves it out. **An input
folder is one line** with the folder's path, always, not only while it comes. What is on its way comes first, then the
largest. There are at most `dataViewMax`; `more: true` says that there are others.

| Field of a line | Type | Meaning |
|---|---|---|
| `path`, `size` | string, integer | the file or the folder, and the bytes of the current version |
| `on` | [deviceId] | the devices that have the current version, of a folder all of it |
| `coming` | [DataComing] | the devices that want it and have it not |
| `conflictOf` | ConflictOf | a conflict copy |
| `wasOn` | string | no device has it any more: the name of the last one, which the owner removed |

| Field of `DataComing` | Type | Meaning |
|---|---|---|
| `to` | deviceId | |
| `state` | `moving`\|`waits` | `waits` with `asleep` as soon as one of the two is not connected, also in the middle of a transfer |
| `left` | integer | bytes still to come |
| `secondsLeft` | integer | `left` at the speed of the last `dataSpeedWindowMs`, from when both devices were awake. Absent while nobody knows it: nothing moved yet, or it waits |
| `why` | §5.4 | with `waits`. Absent when it waits for its turn |
| `device` | deviceId | where it comes from, or the device that sleeps |

**What only one device has:** `data.only` for the device itself, `GET /v1/data/only?deviceId=<id>` for the owner on the
page and for a laptop → `DataOnly`: `files`, the largest first, at most `dataViewMax`, with `more: true` when there are
others. Each has `spaceId`, `path` and `size`, and `coming: true` while it goes to another device or is about to; else
`why` and `device` as above, or neither when no other device wants it. A plan that is due is made before the answer. A stop
waits for what comes, and the question before a removal names all of them.

The page says these in words of its own, such as "On gpu-box" or "about 25 min". It never shows the words data set,
pack, piece or manifest, and none of this is a card, a warning or a push.

## 8. Asking for a file

`POST /v1/data/bring {spaceId, path, deviceId}` (`DataBringRequest`) → `200` with the `DataView` line of the path.
`path` is a data set or a folder above some. The device wants what is there now, until it has it. Then it is as any
other copy.

- For the owner on the page, and for a laptop: both count as the owner. A file that he brings to a server picks that server
  for its project (§5.1). A machine may ask for itself only, and gets by it
  only the data sets below `path` whose own project it has (§5.1); `403 forbidden` when there is none. Its wish gives
  order and no more (§5.3), and changes nothing of one that the owner had before.
- `404 not_found`: nothing is there, or the device does not have the workspace. `501 not_supported`: the device has no
  capability `data`.
- No path, no room and a device that sleeps are no errors. The line says what it waits for.

`POST /v1/data/forget {spaceId, path}` (`DataForgetRequest`), for the owner and a laptop → `204`: takes a line off the
list that has `wasOn`. `409 conflict` while a device has the version, `404 not_found` when there is no such line. No
file is deleted: where the path has a marked entry, that small file from before is an ordinary one again.

## 9. On a device

`app/internal/runtime/datasync/` is one loop for a laptop and a server. It knows the layer, the store and the pipe of
data.md only by small interfaces, so it builds on every system.

- **Look** at a workspace `dataLookAfterEventMs` after something changed in it, when the youngest unsettled file of the
  last look has rested (data.md §2.4), and at least every `dataLookEveryMs`; and before a workspace is served for the first
  time. Then **say**, then **tidy** (data.md §5.6). One look at a time for all workspaces.
- **A look goes only where something changed.** The events of the file system name the paths, and the look reads those, with
  the folder that a changed rule file or index is about. The first look, one each `dataLookEveryMs`, a look now, and one
  after events were lost read the whole workspace. A folder with 100,000 files is so read once an hour and not at each event.
- **A look now** (`LookNow`) takes the files as they are, and ends when what it found is said. A server does it before it
  stops, and waits for what is on its way.
- **A pause** by the owner holds for a workspace: nothing of it is looked at, said, moved or placed, and a transfer that runs
  ends here. What came stays. The report names the workspace (`paused`), and when he resumes the device looks at once.
- **Move:** on a laptop, each transfer of the router with the pipe to that machine. On a machine, the pipe's server asks
  the loop for the transfer. The receiver counts what comes for `data.moved`.
- **Place** when a version, or its folder, is whole. `locked` tries again after `dataRetryMs`, twice as long after each
  further time, at most `dataRetryMaxMs`. `invalid_state` is `failed`, and the next transfer brings what is missing. A
  pack waits while the delete of a file in its folder still has to be done here: it can have a new file of that name.
- **At a wake** the laptop closes its pipes, since their lines are dead, and the transfers go on over new ones.
- Without the router a transfer that runs goes on, and nothing new starts.
- **A laptop on power stays awake** while a session on a server waits for a file that comes from this laptop, and bytes
  of it move: when none moved for `dataStandstillMs` it may sleep, until one moves again. On battery it does not stay
  awake. Where the system offers nothing for it, the transfer goes on after the next wake.

## 10. The key on a server

`app/internal/runtime/datalink/` puts Lunafold's key (data.md §6.1) on a server while its owner adds it, over the
owner's own SSH session. It takes it away when the server is removed or Lunafold is uninstalled. Nothing is asked, and
nothing of it can make adding a server fail.

- **The address** is what `ssh -G <host>` says: `hostname`, `port`, `user`. When it names a `ProxyJump` or
  `ProxyCommand`, there is no straight path, and no key is made. The host's public keys are read in the owner's session
  from `/etc/ssh/ssh_host_*_key.pub`, never from the network.
- **The line** goes to the end of `~/.ssh/authorized_keys` of that user, with a line feed before it where the file lacks
  one. One with the same comment, `lunafold-data:<laptop's deviceId>`, is replaced. Every other byte of the file stays,
  and so do its owner, its mode and the link that it may be. The folder is made with mode 0700 and the file with 0600
  where they are missing. A file, folder or home that is not this user's alone, a file with a second name, and a link that
  leads nowhere are left as they are, and there is no straight path.
- **The first try** follows at once, while the owner is at the keyboard: macOS asks once whether Lunafold may reach the
  local network. It ends within `dataPipeOpenMs`. There is one: a host that counts failed sign-ins would lock the owner
  out. The laptop's folder for the machine is `new-<deviceId>` until it succeeded. When it fails, the line and the folder
  go again, and the laptop does not name the machine in `reach`. What a host answers is no reason to take away the folder
  of another machine, unless both have the same host keys and the first try succeeded.
- **A key that the server refuses later**, such as after its owner took the line away, is not tried again for `dataRefusedKeyMs`,
  whatever wakes the laptop or connects it: failed sign-ins would lock the owner out here too. Each of the two lines
  to a server, the one in front and the one behind, may find it out once. Meanwhile the machine is not in `reach`, so its
  files take another way. The time is in the laptop's folder for the machine, so it outlives a restart, and the next add
  begins anew. A server that does not answer refused nothing.
- **Its own network** (`ownNetwork`) is told by the address of the machine, for each report: one in the subnet of a
  network card of the laptop that is up, can broadcast and is no tunnel, or one name with `.local`. A private address
  behind a VPN is none, and a loopback address neither: it can be the end of a tunnel, and a provider can count those
  bytes.
- **Taking it away** removes every line with that comment and the laptop's folder for the machine. A server that does
  not answer keeps a line that opens nothing: the laptop's half of the key is gone. **When the owner removes the server on
  the page,** the laptop hears `values.changed`, asks for its devices, and deletes its half at once, or at its next
  connection. Nobody has a session on the server then, so its line stays there and opens nothing.
- **The command** for all this is `lunafold data-link connect --ssh <[user@]host> --machine <deviceId>`, and `disconnect` with
  the same or without them for every server. It gets deploy/data-key.sh on stdin, asks nothing, stands in no help text, and
  answers in one JSON object: `ok`, a `reason` where there is no way, and `left` with the lines (`host`, `line`) that stay
  on a server that nobody reached. That there is no way is an answer and no failure. `connect` asks the hub first, and leaves
  a server that does not say `data` alone.
- **A network that costs money** is what the system says: on a Mac an expensive or constrained path (a phone's hotspot,
  Low Data Mode), on Linux a connection that NetworkManager calls metered. Where nobody can say, it costs nothing.

## 11. Databases

**The folder of a database server stays on its device**, also below an ignored `data/`: each of its files is good only together
with the others of the same moment, and a server that starts on half of them loses the data. That is one switch, `false`:
`contract.DataStoppedDatabasesTravel`. `contract.IsDatabaseFolder` tells such a folder by the names in it: PostgreSQL
(`PG_VERSION` with `base`), MySQL and MariaDB (`ibdata1`), MongoDB (`WiredTiger`), Redis (`appendonlydir`). The device names it
(data.md §3, `database`), and its files are no delete when they were data before. A `dump.rdb` alone is no database folder:
Redis writes it whole and renames it into place, so it is a good copy at any time.

**A database that is one file**, as SQLite makes it, travels like any other file, but only while it is whole by itself:

- A `<name>-wal`, `<name>-journal` or `<name>-shm` beside a file `<name>` is a part of it (`contract.DatabasePart`). It is never
  said and never placed. Without `<name>` beside it, it is a file like any other.
- While the first or the second is there and not empty, changes of the database are in it that the file lacks. The database
  waits, and the device names it (`database_open`), until a program opens and closes it once.
- A version is placed over a database only when no program has it open and nothing is in those two files: else `423 locked`. Empty
  ones and `-shm` go with the old version. Where the database is gone and one with changes was left, that one gets the name of
  a conflict copy, since the next program would read it into the new database.
