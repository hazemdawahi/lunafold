# Big files between devices: the router's records, who gets what, and the words for it

Implemented by: B1 (`router/src/control/`: `data/` the records, the transfers and the messages, `data-plan.ts` the
planner, `data-lines.ts` the lines of the page) and A3 (`app/internal/runtime/datasync/` a device's loop,
`app/internal/runtime/datalink/` the key on a server and what a host can say). Shapes:
`contracts/schema/data-moves.json`. data.md is the law for what is data, its versions and its bytes; this file says who
hears of them and who moves them. Limits are config.md §9 names. Decisions: DECISIONS.md §78.

**Switched on by the capability `data` alone** (§2): a device whose `hello` lacks it syncs every file as state.md says,
`maxFileBytes` included, and so does every device at a router whose `welcome` lacks `data`. **In the programs that people get no
device says it and no router does:** this way is asleep, and §2.1 is what holds. Everything else here holds where a test wakes it.

## 1. What it is for

A session runs on a server, and its data is there by itself. The work goes on meanwhile, a cut goes on where it stopped,
and the results come home by themselves. Nobody is asked about a size, a transfer or its speed.

**This is the way for what the router cannot carry** (data.md §2.1): what is over `maxFileBytes`, what the router has no room for,
and what git ignores in a data folder. Every other file goes through the router, so it reaches a computer that has no way to
the server, and one that comes when the first is off.

The router keeps who has what and decides who gets what. It never sees a byte of a big file, a manifest, or a file's
name inside a pack. The bytes go straight between a computer and a server that it reached over SSH (data.md §6), and
between two computers through the router's tunnel, for a start alone (§5.8): the router passes them on and keeps none. A
Windows PC is a computer like any other here, but no server can fetch from it (§3.4).

**Where there is no path there is no transfer yet:** between two computers without such a start, between two servers, and
between a server and a computer that has no key to it, such as every computer when the server was added with the pasted
line. The file stays where it is, and the page says where (`no_path`, §7).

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

### 2.1 Asleep

Without `LUNAFOLD_BIG_FILES=on` (config.md §3) every file is an ordinary one (D-1375). Each side keeps to that by itself,
whatever the other one says:

- **A device** has no data layer: it opens no `data.db`, says neither `data` nor `data_relay`, makes no key for servers and sends no
  message of §3. It answers one that comes with `not_supported {capability: "data"}`. A command for it (jobs.md §13) waits for the file sync alone.
- **The router** says no `data`, counts no device as one that has big files, plans nothing and writes no row of §4 but the end of a
  record. A message of §3 gets `not_supported {capability: "data"}`, and the connection goes on. So do `for=data` on a tunnel, the
  page's `GET /v1/data`, `POST /v1/data/bring` and `/forget`, and `GET /v1/data/missing` with another device in `on`. Without `on`, or
  with the caller itself, `missing` counts nothing: a device with an earlier program asks before each command, and starts.

**What an earlier program left behind** stays as it is on every disk: nothing is deleted, moved or renamed because this way
sleeps, `data.db`, its folder of copies and its trash among it. Before its first look a device goes once through what its records say
(D-1376):

| The record says | What happens |
|---|---|
| a big file, and the router's entry is the one that this device had | the file goes up as an edit of that entry |
| a big file that is not on this disk | nothing is deleted at the router. Its entry comes as any other |
| a big file, and the router has another entry | that entry counts as new: it comes, and a different file here stays beside it as after two edits (state.md §8.2) |
| a big file without an entry | the record goes. The file goes up as a new one, or stays here by its name, its size or what git ignores |
| a big file that nobody changed here, and the entry says `data: true` without `dataOn` | the router is one of before, which refuses this text at the path of its own big file. The file stays as it is, and the device looks again at each new connection |

**An entry whose newer version only one machine has** (D-1377). The router's records can still say so. It then answers the
entry with `data: true` and `dataOn`, that machine's name, as long as the machine runs an earlier program or was removed. The entry
is the older version, whole as it was. A device takes it as that and reports `unsafe_path {path, rule: newer_elsewhere, device}`,
so nobody takes it for the newest, and no command starts with it. It ends when that machine has the program of now, which
sends its file, or when somebody writes the file and no other machine is known to have a newer one. Then the record ends too.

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
`DataAnswer` for each, in the same order. One that is refused stops no other. `changedAt` of a `put` or a `move` is when the
file itself last changed, by the device's own clock (data.md §2.4). It decides which result comes home first, and nothing else.

| Field | Type | Meaning |
|---|---|---|
| `set` | DataSet | the record as it is after the change, also with an `error`; absent when there is none |
| `held` | string | the change waits for the owner (§4.3): it is not done, and the device says it again after each look |
| `rejected` | `true` | the owner said no to it (§4.3) |
| `older` | `true` | with `conflict`: what the device has is an older version of the same file. The one of `set` takes its place, or nothing when that is deleted. The old one goes to the trash, and there is no conflict copy (§4.5) |
| `waits` | `no_path` | nothing was done, and the file stays where it is: no device could fetch this version (§4.4). The device says it again after later looks, at most every `dataLookEveryMs`, and when its paths change |
| `error` | {`code`, `message`} | `conflict`: take the version of `set` first (data.md §4.2); with an `entry` in `set`, the file is an ordinary one by now (§4.5). `not_found`: no such data set. `invalid_state`: the index has a newer version of this file, or one that the device did not name. It applies that first, and says the file again after the next look (§4.5). `invalid_request`, `invalid_path`, `never_synced_path`, `protected_path`: a record that no device could act on. `forbidden`: a server is not picked for this project (§5.1); the file stays where it is. `platform_quota_exceeded`, for the whole message: say it again after the next look |

- A change is said until an answer comes. The same change twice changes nothing.
- **`ageMs` of a `put`** is how long ago the youngest file of the version last changed on that disk. The disk's own time says
  it (`ctime`), which `cp -p` and `touch` do not set back. Absent or 0: just now, or nobody knows, as when files only went.
  The router takes it from its own time of the message, and that is `changedAt`, never earlier than that of the version
  before. So a file is as old as it is, however late a first look finds it: an old checkpoint is no result of a command that
  began meanwhile (§5.8). A device whose clock was set ahead says at most the time since its last look that did not see the
  file as it is now.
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
not count. Nothing in a folder that is kept on one computer counts either, on the device and on the router's side: no `data.say`
names it, and the router leaves the records below a closed folder as they are, with their holders, plans no transfer for
them and sends no `data.changed` about them (keep-here.md §5). What a device says of such a path all the same, a delete that
waited for the owner's yes, and an order to forget a copy there get the error `locked`; `POST /v1/data/bring` for one is `404
not_found`. The first message has no page. The router compares it with its own list of that device's copies. When both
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
So it does when it is asked for a version that is not here (`failed` with `not_found`, §3.5): the router thought that it was.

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
| `noReach` | `true` | from a computer: no server can fetch from it, whatever its owner does, since the way over SSH does not exist on its system. A Windows PC says it, and its `reach` is empty. Absent: one can, once it has a key |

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
`asked: true` when the owner asked for it (§8), `relay: true` between two computers (§5.8), and `together` for a folder that
has to appear whole (§6).

**A device follows the router in what it sends where.** It does not hold a list of its own of the projects that the owner
picked, so whoever takes the router over can send any big file to any server that this computer has a key for (security.md).
It can send none to a server of its own.

**A device takes no transfer with another side that it does not know:** the id of the other side is a device's id, and on
a laptop one of its own `reach`, else it answers `unavailable`. The id names a folder with a key and settings of ssh.
With `relay` nothing of the kind is opened, so the other side can be any device but itself.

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
- With `from`, on a server whose list of projects has no place for the new path (server-projects.md §4), nothing is written
  there. The copy goes to the trash as with `deletedAt`, and the device says `drop` for the new path.
  A version that comes with a transfer, of a project that is not on the list, waits until a job has brought its project:
  nothing of it is written at its path before that.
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
- For each project in which a device runs commands that a computer asked for (jobs.md §13), a row of `data_start`: the space,
  the project, the device that runs them (`device`), the computer that asked (`by`), and `since`, the router's own time of
  the first one. It is written before the device is asked, and ends with the space, with `device` and with `by`. A server gets
  the row above as well.
- **A device that refuses a start gets no files for it.** With `refused`, but for `same` and `over` (jobs.md §13.2), what the
  router wrote for this start goes again: both rows, and what came again by §8.1. A transfer that began for it ends. What was
  there before stays, and so does what another start needs that was taken or has no answer yet. When no answer came, the device
  may have the start, so everything stays until it says no to the same `jobId`.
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

**No path gets a version twice,** also when its record was forgotten: a device that was away for longer still has the old
number, and compares it. So the router keeps one number for each workspace, the highest version of a record that it forgot.
The first version of a path without a record is the next one after it, and 1 as long as nothing was forgotten.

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
`massDeletePercent` of all files of the workspace outside `.git/**` (state.md §9), ordinary ones and those of data sets, the change is **held**: the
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
- **The router's storage went back.** A `base` above the record's version, or without a record above the highest one that was
  forgotten (§4.1), was the router's own once. A copy that is said again after `unknown` keeps its number, so the newest one
  counts, whichever device comes first. Any other `put` makes the version after its `base`. A `base` counts up to
  `dataVersionMax`, or to the record's version when that is higher. When a number was given twice, the router's version gets
  the next number, and the device takes it over its own. What goes is in the trash of its device (data.md §5.6).
- **Such a `base` is newer than what the index had then** (§4.5). Without a record the `put` is taken whatever entry there
  is: its device can have noted that entry as a marked one, and would never take it. After an end it counts as one that
  names the entry of that end. When the path has a newer entry than that, it is a `conflict` as any other, and the end
  gets the `base` as its version: else the device would take its own for the newer one, and never let go.
- **Somebody changed a file and changed it back.** A copy with the same bytes under an older number is the current
  version: a change on top of it is no conflict.
- **A `put` met a `conflict`.** Its device wants the version that it met, also where §5.1 would not give it: it cannot
  say its own before.
- **A version that nobody could fetch never becomes the one that the others wait for.** While another device has the current
  version, a `put` is done only when its device has a straight path (§5.2), also to one that sleeps, to some device that has
  the file or wants it. Between two computers the way through the router counts too, where a start gives it in that direction
  (§5.8, D-998). Else the answer has the record as it is and `waits: "no_path"`, and nothing is done. So what the others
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

**An entry is marked.** Each index entry of a file that the router sends, in the index, in the feed or alone, has
`data: true` when the path has a record of `kind` `file` without `entry`, a deleted one too. The entry itself stays as it
was. A device that knows big files does not apply it, and does not delete, move or replace the file for it. Any other
device knows no such field and sees the ordinary file as before. A folder or a link is never marked. An entry that is
`current` in a conflict has neither `data` nor `wasData`: the item says `data: true` beside it when the path is a big
file's.

**And an entry says where a big file ended.** When the record of the path has `entry`, the entry with that version and each
newer one have `wasData`: the version of the record. So has each delete in the feed that is newer than that entry, in its item.

**From ordinary to big.** The `put` of a file that the index has, or had here, names that entry: `entry: {version, same}`.
`version` is the last one that this device applied or sent, and `same` is `true` while the file still has its bytes. `E` is
the version of the index entry now, whether that is a file, a folder or a link, and `F` the one from which the record's first
version came. The first row that fits:

| The record | The `put` has | What happens |
|---|---|---|
| none | an entry older than `E`, or none while there is `E`, with any `base` but that of §4.4 | `invalid_state` |
| none | else | the first version (§4.1), with `F` = `E` |
| an ordinary file again whose `set.entry` the `put` names, or a newer one | `base` 0 and an entry older than `E` | `invalid_state` |
| live | the bytes of the current version | the device has it |
| live, or deleted by a device | `base` 0, `same`, and an entry not newer than `F` | `conflict` with `older` |
| live, still the version that came from `F` | `base` 0 and an entry newer than `F`, or `F` itself when that version was said with `same` | the next version: it was made on the same file |
| an ordinary file again | an entry older than `set.entry`, or none, while there is `E` or with `same`; or a `base` above 0 and an entry older than `E` | `conflict`, with `entry` in the `set` |
| any other | | the table of data.md §4.2, and §4.4 |

- **What the index has counts, whatever it is.** A folder or a link that took the place of a big file is as new as a file
  there. A device names the entry of a file, and that of a folder or a link when it is not on its own disk: a rule that came
  later leaves such an entry in the index, and no device deletes it there. A folder or a link that was on the disk until now is
  deleted first, and the `put` waits for that.
- **Without a record the `base` says nothing:** the router forgot the end, and what came after it is in the entry. The device
  takes that first. Its own file goes, or becomes a conflict copy when somebody changed it here.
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
entry, or its delete in the feed. It lets its copy go and applies the entry, or the delete of it. A copy
that was changed there since becomes a conflict copy as any other (state.md §8), and one that was deleted there is a delete of
the new entry, unless that is another version. Only a delete that the router heard in between, on the version that ended,
deletes nothing: the file comes back. So does one that was renamed then, at its old path, beside the one at the new path.

- **The version of the end decides, not the order of the news** (D-997). An entry or a delete can come late or twice, or
  wait here while a transfer holds the file. The device compares its `wasData` with the version that its data layer has.
  That one, or an older one: the big file is over, the data layer lets go, and the entry or the delete is applied. A newer
  one: a program wrote the file here since and the router took it, so the file stays with the data layer, and the news is
  left out. The data layer compares again in the moment in which it lets go: the answer for such a file can come just
  then. A folder or a link that is left out like this is not noted as a marked entry, and nothing is sent for it: what
  came after it follows in the feed. `data.changed` has the device ask the index at once, and with no entry there it
  counts as the delete, with the version that it names.
  When the data layer has nothing at the path yet and the file sync has the ordinary file, a delete is applied to that file, also when
  the entry is marked again: the mark speaks of the big file that came there later, and that one the data layer takes by itself.
- **That it let go, and of which file, is the data layer's to remember.** The file sync saves which file it is about to
  ask for before it asks. So a program that was stopped in between asks again, and gets the same answer. Where the ordinary
  file is the very version that was here, its records have that one by then too: it is not applied once more, and what a program
  or a person wrote here since is a change of it, never a conflict copy.
- **Without `wasData`** the router is an older one, or it has forgotten the end. For an entry the device asks the index, and takes the
  end from there. A delete takes nothing away then: `data.changed` does. Until that came, a deleted file can come back with an
  older router: a device for which it is no data any more gives it back (`fromData`), and only a router with `wasData` refuses
  that. So the router is updated first, as ever (D-567).
- **While the records of the data layer are not open,** what has `wasData` waits, and nobody guesses what they say. So does a
  file of `dataMinBytes` or more, and a weights file, that the file sync has no record of: the data layer may have it, and
  another device may have deleted it meanwhile. An entry without `wasData` that would take the place of such a file waits too: the
  router can have forgotten where the big file ended. All of them are looked at again as soon as the records are open. When they do not
  open, such a change holds AppliedSeq for as many tries as that of a file in use (state.md §8.1). After that what came
  later counts as applied. The change waits alone, also over a restart, its own project does not count as complete here, and
  the device reports `unsafe_path {path, rule: big_files_closed}` until the records open.
- **A records file that is broken,** so that the database cannot read it, is put aside as `data.db.broken` in the same
  folder, and new records begin: the next look finds the files that are here. A full disk, a missing right or another
  process that has the file is not that: the device tries again. With new records a big file that another device deleted in
  the meantime counts as a new one, so it can come back.

- A put without `fromData`, or with another version than the record has, is `409 conflict` with `data: true` in the item,
  when a device that knows big files, the page or WebDAV sent it. The file is a big one, and the device lets its data layer
  have it.
- The same for another version than the record's when that is deleted, unless it has `entry` and the index has an entry
  there, a file, a folder or a link: the file was deleted since the device had it, as a big one or as the ordinary one
  that it became, and the device follows that. With such an entry the `base` decides as for any other commit. And the same
  for anything below the path of a big file.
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
  to the others when its program is new: it then says the file with that entry (the sixth row, else a conflict). A folder or a
  link that it puts there instead is not marked, so it takes the place of the big file on every device. The big file is in the
  trash of each of them then (data.md §5.6), and its record stays as it was.
- A commit that makes an entry at a path without one, while the record there is deleted, makes the path an ordinary one,
  whoever sent it: the record gets the next version and `entry`. So does a write of the page or a drive on top of a marked entry
  whose big file is deleted. A device that the router does not know any more counts as one that knows no big files.
- A line leaves a pack for the file sync only when git tracks the file by now and no rule file ignores it any more. The file sync
  puts the file, on top of the entry that it can have from before, and the pack's next version has no such line, whichever device
  makes it. The order of the two does not matter: a version of the pack without the line, and the pack's delete, take away no file
  that the file sync has as an ordinary one by then. The `put` has no `fromData`: a pack does not end with one file.
- **An old entry under a line.** A folder that was synced can be ignored later. Its small files go into a pack then, and their
  entries stay in the index as they were, without `data`: the router marks only what has a record of `kind` `file`. A device takes
  such an entry for a marked one while a pack that is here has the file. So the old text never replaces the line, which is newer.
  A program that deletes the file where no rule leaves it out deletes the entry too. Where a rule does, no device sends that
  delete, as for any file that git ignores: the file comes back from the entry when the rule goes, and on a computer that joins.
  The delete of such an entry, on the page, over a network drive or by an older program, takes only the entry away: the file
  here is the line of the pack by now, which is newer, and it stays on every device.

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
  folder becomes a conflict copy. Marked entries go with a folder that something else replaces, each path once in that
  commit: the router refuses the whole of one that names a path twice (`overlapping_changes`).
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
- **A device in which a computer started a command** (jobs.md §13) wants the data sets of that project from its first start
  there, as a server does that the owner picked: all of them, also what another server made in an input folder.
- **Whoever is asked for** (§8) gets it: a path that the owner wants on a device, or a server for itself, in the
  projects that it has.
- A conflict copy stays on the device that made it until somebody asks for it. One that a device made after a computer's
  first start there (§5.8) goes to that computer: two machines can make one file at the same time, and nothing that a job
  made is lost without a word.
- **A server that deleted its copy does not get that version again by itself:** a training that clears its old
  checkpoints would find them back. A newer version comes, and with a new start there what the project needs (§8.1). A copy that
  Lunafold itself removed, or that a container made anew lacks, comes again.

### 5.2 From where

From a device that has the current version, is connected, and has a straight path: one of the two is a laptop whose
`reach` names the other. Two computers have the path of §5.8, and a server with a straight path to the receiver comes
before it. A version that is on its way is not ended by a newer one: the sender keeps its bytes (data.md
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
| `day` | §5.8: the router's free day has no messages left for it | `againAt`, 00:00 UTC |
| `refused` | the device that wants it cannot keep it there: for its name, or since a link stands where a folder has to be. The receiver ended its transfer with one of the codes below, with `case_conflict` or with `parent_not_dir` | another version or another name; with the last two also the next try |

A transfer that failed is planned again after `dataRetryMs`, twice as long after each further time, at most
`dataRetryMaxMs`. The wait ends at once when one of the two devices connects, when its report has another path or
network, when there is a new version, and when the owner asks. One that the receiver refuses by its own rules
(`forbidden`, `invalid_request`, `invalid_path`, `never_synced_path`, `protected_path`) is planned again only with a new
version.

### 5.5 Room

- **By itself** Lunafold fills a device only up to `machineSpaceMaxPercent` of what is free there, together with what it
  brought there already and the trash, but for the part of the trash that gives way (`yields`), and not with the copy
  that the new version replaces.
- **Down to the reserve,** and never below, goes what somebody asked for, on a server the data of a project in which a
  session runs there now, and on every device that of a project in which a start waits there (jobs.md §13.4): one about
  which it asked (§8.1, without `on`) within the last two `runDataAskMs`. Such a project also counts as one in which a session
  runs there now, for the order (§5.3). What comes home from a job keeps the share above.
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

### 5.8 Between two computers

Both have the capability `data_relay`, which a computer says beside `data`. Their transfers go through `GET
/v1/ws/tunnel?peer=<deviceId>&for=data` (stream.md §12.2). The router passes the bytes on unread and stores none, so both
computers have to be on at the same time.

**The way has a direction,** and `data_start` (§4.1) gives it. For a row (project, `device`, `by`, `since`) there is a path only

1. **to `device`,** for the data sets of that project, from every computer that has them;
2. **from `device` to `by`,** for the data sets of that project that `device` made, that changed after `since` and that are in
   no input folder (data.md §2.2): checkpoints, runs, weights beside the code, and its conflict copies. Not while something
   works in the project on `device` (`busy`): until then they are `paced`, so a checkpoint of each hour does not use up the
   day before the last one. The newest goes first.

Everything else between two computers stays `no_path`: the target's own data sets, its old checkpoints, a third computer. For
a server as `device` the plan is that of §5.1 to §5.7, and only the conflict copies of §5.1 are new.

- **No file goes twice.** What the file sync carries between computers is not planned here.
- **To `device` nothing goes in the background** (`background`, §3.5): its command waits for it from the first file on. What
  goes away from there is `paced` while something works, also on its way to a second `device`.
- **Two machines write one name.** The first version that the router hears of has it. The other machine keeps its own beside it
  as a conflict copy, says that one and sends it to the computer that asked. Until it is said, `Said` names it (§9), so the end
  of a job waits for it. The small ignored files of one folder are one pack, which becomes the union of both, with conflict
  copies for equal names only. For that a pack whose `put` met a conflict (its copy says version 0) has a way between the
  computer that asked and `device`, in both directions and whatever its age. A single file has none: each side keeps its own.
- **One transfer through the router at a time,** for all pairs together. The order is that of §5.3.
- **The receiver starts, the giver serves.** The receiver is the `laptop` of data.md §6.5 and the giver the `machine`, and the
  router tells the giver first (§3.5). A piece, a cut, a proof and "whole or not at all" are as on the straight path. The
  receiver asks for `dataRelayBatchBytes` at a time in the place of `dataBatchBytes`: the router closes a tunnel behind which
  more than `tunnelBufferBytes` wait.
- **The day.** Each message through the router counts, and a free router stops passing on at `forwardDaySharePercent` of the
  day's requests (stream.md §12.5): about 14 GB. While it is paused no relay is planned, one that runs ends, and what waits
  for it has `day`. A new plan is made when the day begins. A router on a paid plan has no such stop.
- **A network that costs money** on either side: `costly`, as in §5.4.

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

### 8.1 What is missing

`GET /v1/data/missing?spaceId=<id>&cwd=<folder>[&on=<deviceId>]` → `DataMissing`. For a computer or a server, about itself, in
a space that it has. The project is the innermost one above `cwd` (§4.1). It is counted from the records, with no plan in
between, so right after a `data.say` it counts what was said. Never counted: deleted data sets, and what this device
deleted itself.

- **Without `on`:** what the caller still needs for a start there: the current versions of all data sets of the project that
  it has not, also in an input folder that a server made. No conflict copies.
- **What a server deleted itself comes again with a start.** Before the router asks the server, it forgets that the server
  deleted a data set of the project, while another device still has it: `rm -rf data` at the end of one job does not leave the
  next one without its data. Not so for what that server made itself outside of an input folder: a training clears its old
  checkpoints, and no start waits for them. What is deleted there after the start stays deleted.
- **What only a device without a path to the caller has holds no start up.** When a computer asked for a start there (a row of
  `data_start` with the caller as `device`) and has not got the current version itself, it is not counted, but told in
  `elsewhere`. What a computer in `by` has is counted, also with `no_path`: that is what the person can repair.
- **With `on`, another device:** what of its results is not here: the current versions that `on` made (their `home`), that
  changed after `since` of its row in `data_start`, that are in no input folder, and that the caller has not. Its conflict
  copies count. `404 not_found` when `on` has no row for the project, also when its folder had the name `cwd` before and has
  another one now: nothing is known.
- **A database that is open where the start was asked for** (D-1170): the start names it (jobs.md §13.2), and the router keeps
  that with its record until the next version is said, or that computer asks for a start in the project without naming it.
  Without `on` it is counted only while its older version moves or has its turn before it. It is not when the last try
  failed or something keeps it (`why`): on a disk without clones the bytes of that version are gone once the program writes.
- **A computer with `noReach`** (§3.4) that asks for a start on a server does not count as one that has a file: a file that
  only such computers have holds no start up and ends none, since nobody could open a way for it.
- **With `on`, the caller itself:** the same for each computer in `by` of its own rows, and the answer is that of the one
  that lacks the most bytes. So a computer knows when it may sleep.

| Field | Type | Meaning |
|---|---|---|
| `files`, `bytes` | integer | how many data sets, and what is still to come of them. 0 and 0: nothing is missing |
| `folder` | string | the input or results folder, or the file itself, that waits longest. With `refused` always the data set itself: the file, or the folder of its pack |
| `from` | deviceId | the device that it comes from |
| `why` | §5.4 | absent while it moves or waits for its turn. Before every device has said whom it reaches, `no_path` can be the answer for some seconds: no start ends for that alone (jobs.md §13.4) |
| `againAt` | integer | when it goes on: always with `day`, with `paced` when it is known |
| `atLeastDays` | integer | from 2 on: the days that a free router needs to pass `bytes` on, by the count of §5.8. Only for what has no straight path |
| `stays` | {`folder`, `bytes`} | with `on`: what `on` made in input folders after `since`, and the largest of them. Not counted: nobody brings it home |
| `elsewhere` | {`files`, `bytes`, `folder`, `from`} | without `on`: what is only on devices without a path to the caller, all of it. `folder` is the largest of it, and `from` the device that has that, absent when none has it any more |
| `seq` | integer | the last commit of the space at the answer. A data set that is counted no more can have become an ordinary file (§4.5), and that came with a commit up to `seq`: whoever waits for it is not done before it has applied that one |

`422 invalid_request`: `cwd` is no folder of a space. `404 not_found`: the caller does not have the space. `501 not_supported`:
it has no capability `data`, or this way is asleep at the router (§2.1).

## 9. On a device

`app/internal/runtime/datasync/` is one loop for a laptop and a server. It knows the layer, the store and the pipe of
data.md only by small interfaces, so it builds on every system.

- **Look** at a workspace `dataLookAfterEventMs` after something changed in it, when the youngest unsettled file of the
  last look has rested (data.md §2.4), and at least every `dataLookEveryMs`; and before a workspace is served for the first
  time. It looks at once when an answer left something to say or a version came back out of the trash, but three times in a
  row at most. Then **say**, then **tidy** (data.md §5.6). One look at a time for all workspaces.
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
- **Said:** one look at a project that began after somebody asked, back when the router has answered every change of it. It
  gives the files that the router does not know yet as they are, each with the time of its own last change: those that have
  not settled, those of an input folder that is held back as a whole, and, marked as such, those that never go by themselves,
  since nobody can read them or their name breaks a rule. A folder that nobody can read stands there as one, with a `/` at its
  end, and no start waits for it: often a database keeps its files there. No connection, a look that failed or an answer that
  did not come is an error, never an empty list. The caller of a start and the end of a job ask it (jobs.md §13.4, §13.9).
- **A folder in which a job of jobs.md §13 runs** counts as one where a program works (`busy`), on a computer too.
- **On a Windows PC** a look goes into what git ignores only as data.md §5.2 has it. The looks for a start and after a job come
  at once, and again every `dataSettleMs` only while something there has not settled. A transfer from there that a command
  stops ends as `later` would for a copy in use: the router then plans it as `paced`, and goes on when nothing runs there.
  A PC says `data` and `data_relay` only together with `jobs` and `job_start` (jobs.md §13.1). It gives and takes through the
  relay (§5.8) alone, and asks nothing about the cost of its network.
- **A laptop on power stays awake** while a session on a server waits for a file that comes from this laptop, and bytes
  of it move: when none moved for `dataStandstillMs` it may sleep, until one moves again. On battery it does not stay
  awake. Where the system offers nothing for it, the transfer goes on after the next wake. A PC is kept awake for a job and its
  results alone (jobs.md §13.8).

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
- **The command** for all this is `lunafold data-link connect --ssh <[user@]host> --machine <deviceId>`, for exactly one server.
  `disconnect` takes away every way of this computer. It takes that pair once for each server that this computer knows, or none:
  a server that has a pair is reached at the owner's own address in it, each other one at the address in the laptop's folder for
  it. The command gets deploy/data-key.sh on stdin, asks nothing, stands in no help text, and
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

The files sync has the same rule for such a folder that it would carry itself, whatever the switch says (state.md §8.3).

**A database that is one file**, as SQLite makes it, travels like any other file, but only while it is whole by itself:

- A `<name>-wal`, `<name>-journal` or `<name>-shm` beside a file `<name>` is a part of it (`contract.DatabasePart`). It is never
  said and never placed. Without `<name>` beside it, it is a file like any other.
- While the first or the second is there and not empty, changes of the database are in it that the file lacks. The database
  waits, and the device names it (`database_open`), until a program opens and closes it once. When no program has it open, the
  one that made those changes was killed, and a start and an end say so (jobs.md §13.9).
- One that a program has open for writing waits and is named in the same way with nothing beside it (D-1170): in SQLite's
  default mode it looks so while nobody writes. It is known by the 16 bytes that each such database begins with. It holds back
  no other file of its pack. That program closes it without a change on the disk, so the device looks again after
  `dataSettleMs`. A Windows PC cannot tell who has a file open (data.md §5.7), so there it goes once it is settled.
- A version is placed over a database only when no program has it open and nothing is in those two files: else `423 locked`. That
  holds also for the first version that comes, and with nothing beside the database (D-1170). When the program has closed it and
  it had changed, the version that comes gets the name and the own one becomes the conflict copy, as for every big file. Empty
  ones and `-shm` go with the old version. Where the database is gone and one with changes was left, that one gets the name of
  a conflict copy, since the next program would read it into the new database.

## 12. Not in this version

All of this file is asleep (data.md §8). A machine opens no tunnel, gives and takes no transfer, and deletes nothing because of a `data.changed`. It answers
`error not_supported` to a message with an `id` and drops the others, by its own build and not by a capability of the hub (stream.md §13.3).
