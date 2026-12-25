# Big files between devices: the router's records, who gets what, and the words for it

Implemented by: B1 (`router/src/control/`: `data/` the records, the transfers and the messages, `data-plan.ts` the
planner, `data-lines.ts` the lines of the page) and A3 (`app/internal/runtime/datasync/` a device's loop,
`app/internal/runtime/datalink/` the key on a server and what a host can say). Shapes:
`contracts/schema/data-moves.json`. data.md is the law for what is data, its versions and its bytes; this file says who
hears of them and who moves them. Limits are config.md §9 names. Decisions: DECISIONS.md §78.

**Not switched on.** No program sends or takes a message of this file. So its messages are not in stream.md and
`schema/stream.json` yet, and its routes not in files-api.md: they get there, with their rows in auth.md, by the change
that switches big files on.

## 1. What it is for

A session runs on a server, and its data is there by itself. The work goes on meanwhile, a cut goes on where it stopped,
and the results come home by themselves. Nobody is asked about a size, a transfer or its speed.

The router keeps who has what and decides who gets what. It never sees a byte of a big file, a manifest, or a file's
name inside a pack. The bytes go straight between a computer and a server that it reached over SSH (data.md §6).

**Where there is no straight path there is no transfer yet:** between two computers, between two servers, and between a
server and a computer that has no key to it, such as every computer when the server was added with the pasted line. The
file stays where it is, and the page says where (`no_path`, §7).

## 2. Old and new versions side by side

- A device says that it can do this with the capability `data` in its `hello`, the router with `data: true` in its
  `welcome`. Neither sends a message of §3 before it has seen the other's word. A device without the capability gets no
  message, no transfer and no line in a view, and it does not count as a holder.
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
| `data.moved` | `DataMoved` | none | device: how a transfer goes |
| `data.changed` | `DataChanged` | none | router: a delete or a move that this device's copy has not followed |
| `data.transfer` | `DataTransferOrder` | `DataTransferResult` | router: a transfer that this device gives or takes |
| `data.cancel` | `DataCancel` | none | router: a transfer that nobody wants any more |

A page that shows files gets `data.view_changed {spaceId}` (`DataViewChanged`), without an `id`, at most every
`dataProgressMs` for one workspace, and asks for the view again (§7).

### 3.1 After a connection

1. The device sends `data.report`, then `data.hold` for each workspace, then the `data.say` that was not answered.
2. The router answers, sends the `data.changed` that the device's copies need, and plans (§5).

### 3.2 `data.say`

`changes` are 1 to `dataSayMax` `DataChange`s (data.md §4.1), in the order in which they happened. `answers` has one
`DataAnswer` for each, in the same order. One that is refused stops no other.

| Field | Type | Meaning |
|---|---|---|
| `set` | DataSet | the record as it is after the change, also with an `error`; absent when there is none |
| `held` | string | the change waits for the owner (§4.3): it is not done, and the device says it again after each look |
| `rejected` | `true` | the owner said no to it (§4.3) |
| `error` | {`code`, `message`} | `conflict`: take the version of `set` first (data.md §4.2). `not_found`: no such data set. `invalid_request`, `invalid_path`, `never_synced_path`, `protected_path`: a record that no device could act on. `platform_quota_exceeded`, for the whole message: say it again after the next look |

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

It is sent again when something else than `disks` changed, and for the free bytes when they changed by `dataBatchBytes`
or more, then at most every `dataProgressMs`. After a connection and after a wake the device looks at the facts before
it says anything, its disks too: the network can be another one, and somebody else can have made room. The router keeps
the last one, so it can tell a path to a device that sleeps from no path.

**`transfers` is what ends a transfer that nobody runs.** A device names a transfer from its `ack` on until it said how
it ended. One that it took, and that a later report lacks, has ended: the device started anew, or its last word was
lost. The router needs no other sign for that, and `data.hold` says whether the version arrived. One that the sender
lacks after the receiver said `whole` or `later` has not ended: the sender is done with it before the receiver is.

### 3.5 `data.transfer`, `data.moved`, `data.cancel`

`DataTransferOrder`: `transfer` (data.md §6.5, with its `secret`), `background` (nobody waits for it, data.md §6.2),
`asked: true` when the owner asked for it (§8), and `together` for a folder that has to appear whole (§6).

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
that do not move would have to know every disk. A receiver that says that it works needs no such limit.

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

- With `deletedAt` the copy goes to the trash (data.md §5.4), and the device says `drop`.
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
  Go stand-in of it both run them. `DataStories.held.json` has those of §4.3, which the stand-in does not know.
- For each copy: the device, the version and its manifest, since when, whether it came by a transfer, and after a move
  the path where that device still has it. A device that was removed, or that has the workspace no more, has no copy.
- For each device its last report, and for each server the bytes that went out of it in this month (UTC).
- For each transfer its row without the secret.

**A day of Cloudflare's free plan reads 5 million rows and writes 100,000,** and past one of them the router does not
start before the next day. So the records of a workspace are no row each. They are pages of at most `dataPageMaxChars`,
and beside them one row for each message that changed some. After `dataLogMaxRows` of those the pages are written anew.
A router that starts anew reads a few pages and at most that many rows, however many data sets there are.

A deleted data set of which no device has a copy is forgotten after `historyRetentionDays`, and before that when there
are more than `dataDeletedMax`, the oldest first. A path that data sets were moved away from keeps the last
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
- **A conflict copy is moved.** It got a name of its own, so it is a file like any other: the new record has no
  `conflictOf`.

## 5. Who gets what

The planner is one function without a memory: from the records, the copies, the devices with their reports, the projects
and the transfers that run, it says which transfers to start, which to end, and what each thing that is wanted waits
for. The same facts give the same plan. It runs when a fact changed, and at the time that it named itself.

### 5.1 Who wants a data set

- **A computer** wants every data set of the workspaces that it has. One that a server made in an input folder (data.md
  §2.2) is an exception: it stays there until somebody asks for it, since that server got it from a source that is still
  there.
- **A server** wants the data sets of a project once a session was started there or moved there by the owner's pick, and
  keeps them current from then on. It never gets those of another project. Nothing here moves a session.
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
server itself; then the projects in which a session runs there now; then the rest. Within each, the newest change first.

One transfer runs at a time on each of the two connections between a laptop and a machine (data.md §6.2): one for what
somebody waits for, one in the background for the rest. Somebody waits when it was asked for, or when a session of that
project runs on the receiver now.

**Order is all that a server gets by asking.** Below, "asked for" means the owner, on the page or on a computer. An agent
on a server never spends the owner's money or his disk by asking.

### 5.4 What waits, and why

| `why` | When | Until |
|---|---|---|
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

What is smaller than `dataMinBytes` is not paced: the logs of a run are at home while it runs. What the owner asked for
is not paced either.

### 5.7 What a server sends out

Providers bill for bytes that leave a server. Nothing that the owner did not ask for leaves one after
`dataAutoOutboundMonthlyBytes` in this month, counted before the start, with what is still to come of the version. A
transfer that would pass the limit, or whose laptop's network became costly, ends unless the owner asked for it.

Every byte counts, also of what the owner asked for and of what stayed in the laptop's own network: the count is on the
safe side. There is no limit where a laptop reaches the server in its own network. The router counts what the receivers
say. It saves the sum every `dataOutSaveBytes`, when a receiver goes away and when a transfer ends. A receiver that
started anew has forgotten its numbers: then what is missing of `left` since the last word came over the line as well. A
server that was removed and added again starts at zero.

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
again. What is whole already is answered with `{whole: true}`. When the folder does not fit as a whole, none of it
starts. Once a part of the folder is in place, each of the others comes alone, also one that was told with a `together`
before: there will never be `count` of it.

A folder is recognised by its path: the first name below the project's folder that is a data name of data.md §2.2, when
it is one for inputs.

## 7. What the page can say

`GET /v1/data?spaceId=<id>`, for the owner on the page and for a laptop, not for a machine → `DataView`: `spaceId`, and
`lines`, one for each data set that is not deleted. **An input
folder is one line** with the folder's path, always, not only while it comes. What is on its way comes first, then the
largest. There are at most `dataViewMax`; `more: true` says that there are others.

| Field of a line | Type | Meaning |
|---|---|---|
| `path`, `size` | string, integer | the file or the folder, and the bytes of the current version |
| `on` | [deviceId] | the devices that have the current version, of a folder all of it |
| `coming` | [DataComing] | the devices that want it and have it not |
| `conflictOf` | ConflictOf | a conflict copy |

| Field of `DataComing` | Type | Meaning |
|---|---|---|
| `to` | deviceId | |
| `state` | `moving`\|`waits` | |
| `left` | integer | bytes still to come |
| `secondsLeft` | integer | `left` at the speed of the last `dataSpeedWindowMs`. Absent while nobody knows it: nothing moved yet, or it waits |
| `why` | §5.4 | with `waits`. Absent when it waits for its turn |
| `device` | deviceId | where it comes from, or the device that sleeps |

The page says these in words of its own, such as "On gpu-box" or "about 25 min". It never shows the words data set,
pack, piece or manifest, and none of this is a card, a warning or a push.

## 8. Asking for a file

`POST /v1/data/bring {spaceId, path, deviceId}` (`DataBringRequest`) → `200` with the `DataView` line of the path.
`path` is a data set or a folder above some. The device wants what is there now, until it has it. Then it is as any
other copy.

- For the owner on the page, and for a laptop: both count as the owner. A machine may ask for itself only, and gets by it
  only the data sets below `path` whose own project it has (§5.1); `403 forbidden` when there is none. Its wish gives
  order and no more (§5.3), and changes nothing of one that the owner had before.
- `404 not_found`: nothing is there, or the device does not have the workspace. `501 not_supported`: the device has no
  capability `data`.
- No path, no room and a device that sleeps are no errors. The line says what it waits for.

## 9. On a device

`app/internal/runtime/datasync/` is one loop for a laptop and a server. It knows the layer, the store and the pipe of
data.md only by small interfaces, so it builds on every system.

- **Look** at a workspace `dataLookAfterEventMs` after something changed in it, `dataSettleMs` after a look that left
  files unsettled, and at least every `dataLookEveryMs`; and before a workspace is served for the first time. Then
  **say**, then **tidy** (data.md §5.6). One look at a time for all workspaces.
- **Move:** on a laptop, each transfer of the router with the pipe to that machine. On a machine, the pipe's server asks
  the loop for the transfer. The receiver counts what comes for `data.moved`.
- **Place** when a version, or its folder, is whole. `locked` tries again after `dataRetryMs`, twice as long after each
  further time, at most `dataRetryMaxMs`. `invalid_state` is `failed`, and the next transfer brings what is missing.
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
- **Its own network** (`ownNetwork`) is told by the address of the machine, for each report: one in the subnet of a
  network card of the laptop that is up, can broadcast and is no tunnel, or one name with `.local`. A private address
  behind a VPN is none, and a loopback address neither: it can be the end of a tunnel, and a provider can count those
  bytes.
- **Taking it away** removes every line with that comment and the laptop's folder for the machine. A server that does
  not answer keeps a line that opens nothing: the laptop's half of the key is gone.
- **A network that costs money** is what the system says: on a Mac an expensive or constrained path (a phone's hotspot,
  Low Data Mode), on Linux a connection that NetworkManager calls metered. Where nobody can say, it costs nothing.

## 11. Databases

A database that runs has its files open, so they wait. One that is stopped is a folder of files like any other: below an
ignored `data/` it is data (data.md §2.1, row 7) and travels. That is one switch, `dataStoppedDatabasesTravel`, `true`.

`contract.IsDatabaseFolder` tells such a folder by the names in it, for the day the switch is `false`: PostgreSQL
(`PG_VERSION` with `base`), MySQL and MariaDB (`ibdata1`), MongoDB (`WiredTiger`), Redis (`appendonlydir`). A `dump.rdb`
alone is no database folder: Redis writes it whole and renames it into place, so it is a good copy at any time. Nothing
asks for either yet.
