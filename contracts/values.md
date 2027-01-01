# Environment values: a project's `.env` files, sealed for the devices the owner allows

Implemented by: A3 (finding, sealing, opening, writing), B1 (router: §4, §5, §10, §11), B2 (the browser's half of the
seal: §2, §11), C2 (the key of a computer that joins: §10.1). Shapes: `contracts/schema/values.json`; TypeScript
`contracts/ts/src/values.ts`; Go `app/internal/contract/seal.go` and `values.go`. Sources: RFC 9180 (HPKE), WebAuthn
Level 3, DECISIONS.md D-535 to D-549, D-780 to D-787 and D-890 to D-897.

No environment file reaches a machine through the file sync (state.md §10.3). This file defines the one way that it
does: a computer seals each file for that machine's key, the router keeps bytes it cannot read, one yes of the owner
hands them over, and only that machine opens them.

**What the owner sees.** His computers send by themselves (§4.5). The first time a session starts in a project on a
machine, the card that asks for the trust of the folder names the project's values too (§5.6). One tap with his passkey
gives both, and the values are in the project's own files before the agent starts (§6.5). The machine's page lists what
it may have and takes it back. A project without environment files asks nothing.

A computer that joins gets the values of all his projects with the one Face ID of its join, from the computers that are
on (§10). Sections 3 to 9 speak of machines; §10 says what is different for a computer, and §11 what a passkey can open
when none of his computers is on.

## 1. Words

- **Environment file**: `.env`, `.env.<anything>` except `.env.example`, `.env.sample` and `.env.template`, and
  `.dev.vars`, in any folder of a project (`isValuesFile`). The case counts: `.ENV` is none. The three example names
  count in any case (`.env.Example` is none either), since a space that does not tell cases apart syncs them.
- **Project**: named by its folder, `spaceId` and `root` (the path there, `""` for the space's own folder). The
  project of a folder is the closest folder at or above it, inside the space, that has a `.git`; without one, the
  folder itself. Which folder without one stands for a file that nobody sent yet says §4.5. `name` is the file's path in the project. Both are spelled as the computer's disk spells them, in the
  form of state.md §5. The place is the name, never the project's id (state.md §17.2): a device that writes in the
  space could move an id to another folder. It cannot move the file: a device applies a move from elsewhere as a delete
  and a create (state.md §6), and what never syncs stays in its folder. A change to that rule would break this one. So a
  project that moves leaves its values behind, and they end there (§5.4); at its new place they are sent again.
- **Copy**: one environment file, whole, sealed for one holder of a key, with a version: a machine, a computer (§10) or
  an owner's key (§11).
- **Yes**: a statement that the owner's passkey signed (§5). It lets a machine have the copies of a project. For a
  computer it is the statement of its join, or one for every project (§10.2).

| | Names of values, paths, times | The values |
|---|---|---|
| A computer that has the file | yes | yes |
| Another computer of the owner, with a yes (§10.2) | yes | yes |
| Another computer of the owner, without one | yes | no |
| The router, its storage, its logs, its operator | yes, and which of the owner's computers has which name (§10.5) | no; only the length, in steps of `sealPadBytes` |
| The web page | yes | no; only while it opens the owner's copies, after a Face ID for that (§11.4) |
| A machine with a yes | of its files | of its files; everything that runs there can read them |
| A machine without a yes | no | no |

## 2. The seal

### 2.1 Format

HPKE (RFC 9180) in base mode, one message per encapsulation: DHKEM(P-256, HKDF-SHA256) `0x0010`, HKDF-SHA256
`0x0001`, AES-256-GCM `0x0002`; `info` is the context of §2.2, `aad` is empty.

- `sealed` = base64url without padding of the encapsulated key (65 bytes, the uncompressed point) and then the
  ciphertext with its tag. A public key is the 65 bytes of the uncompressed point, a private key 32 bytes, both
  base64url. A reader refuses any other spelling of the same bytes.
- The suite is part of the format's name `lunafold/seal/v1`. Nothing on the wire chooses it.
- Go uses `crypto/hpke` of its standard library. The browser uses the npm package `hpke`, pinned to an exact version,
  on WebCrypto. Neither side has code of its own for a cryptographic step.
- `examples/values/SealVectors.json` is normative: one vector sealed by Go and one by a browser. Each side MUST open
  both.
- The browser opens with the key **pair**: HPKE needs the public half, and not every browser can compute it from a
  private key that cannot be exported.

### 2.2 What a sealed value is bound to

`info` is the UTF-8 text of these eight parts, joined by one NUL byte (`sealInfo`, Go `SealContext.Info`):

| # | Part | Content |
|---|---|---|
| 1 | format | `lunafold/seal/v1` |
| 2 | `kind` | `env`, the only kind so far; another kind of secret gets a word of its own |
| 3 | `deploymentId` | the hub |
| 4 | `to` | the device id of the machine or the computer, or the id of the passkey whose owner's key it is (§11) |
| 5 | `spaceId` | the space |
| 6 | `root` | the project's folder |
| 7 | `name` | the file's path in the project |
| 8 | `version` | the copy's version, decimal |

A part that holds a NUL is refused, so two contexts never give the same bytes. The machine takes parts 3 and 4 from
its own `welcome` and parts 5 to 7 from the place it is about to write, so bytes that were sealed for another hub,
machine, project, file, version or kind do not open there. **Not bound: who sealed them.** Base mode does not say it
(RFC 9180 §9.1): whoever has the public key can seal something for the machine.

### 2.3 Length

Before sealing, one byte `0x80` and zero bytes fill the value up to a multiple of `sealPadBytes`; the reader takes
them off and refuses bytes without them. A ciphertext is as long as what it holds (RFC 9180 §9.7.6).

## 3. Keys

### 3.1 A machine's key

The runner makes a key pair before its first `hello` when `/data/state/values/key` is missing or holds no key. It
writes the file whole or not at all (0600 in a folder 0700, root's) and sends the public half as `hello.sealKey` at
every connect; the router keeps it as `Device.sealKey`. The private half never leaves the machine, and no agent there
can read it. A file that cannot be read gives no key for this run: the `hello` has none and the runner asks for
nothing. A `hello` without a key changes nothing at the router. A computer has a key too (§10.1).

### 3.2 Another key

A machine whose disk is new makes a new key at its next start. When a `hello` brings another key than the stored one,
the router stores it, drops the bytes of that machine's copies (`sealKey: null`, the version stays), raises
`security_event {event: "seal_key_changed", deviceId}` and sends `values.changed` to the laptops. A machine's first
key is only stored and sent on. A yes for that one machine no longer covers it (§5.3). A key that somebody swapped
looks the same as a new disk, so nothing follows it silently (§3.3). Two devices never share a key: a `hello` with the
key of another device that is not removed counts as one without a key. For a computer the same holds.

### 3.3 The keys a computer seals for

This section is about machines; §10.2 has the rule for the owner's computers and §11.3 the one for his own keys. The
router names a key for each machine, and a router that somebody took over could name its own. A computer seals only
for a key that is known in one of two ways, and the first one wins:

1. **Read over SSH.** `lunafold values trust --ssh [user@]host` runs `lunafold runner seal-key` in the server's
   container over the owner's own SSH, finds the machine with that key in `GET /v1/devices`, and pins the key. The
   `ssh` call is that of an install (machine.md §6), which gives the server nothing of the owner's to use. A text that
   is no public key of §2.1 is not pinned. It finds the server's own Docker as a sign-in there does (agents.md §3.10),
   and where sudo asks for a password it asks on the owner's terminal. Setup runs this by itself once a server that it
   installed over SSH is online, and so does `npx lunafold add` (machine.md §6.7). There no password is asked: when it
   fails, they name the command and go on, and the second way is left.
2. **Named in a yes that this computer checked** (§5.5), only for a machine that has **no pin**, and only for the one
   project that this yes names: a yes for every project vouches for no key. The key must be the one that the router
   lists for the machine now, and one that the yes names for it, also in a yes for every machine.

Where a pin names another key than the router, a yes changes nothing, whatever it names: nothing is sealed for that
machine until its key is read over SSH again. The computer says so once for each such key, in its log, and in
`lunafold doctor` and `values send` as long as it lasts; the owner's phone has the event of §3.2.

The second way is weaker, and stays so: the router writes the text that the passkey signs, and the prompt shows only
the host (§8). It exists for a server that this computer cannot reach over SSH. `lunafold doctor` and `values send` name
each machine whose key is known in this way alone, so a machine that the router invents does not stay unseen.

For a machine whose key is not known nothing is sealed; `values send` names the machine and says why. A machine that the
router lists as removed loses its pin at the next look, and its id is kept: nothing is sealed for it again, with a pin or
a yes, also when the router lists it as not removed later. A router never takes a removal back, and a server that is added
again gets a new id.

The pins are in `~/.lunafold/seal-keys.json` (0600): `{ "version": 1, "deploymentId", "keys": [{ "sealKey",
"deviceId", "name", "at" }], "removed"?: [deviceId], "ownerKeys"?: [{ "passkeyId", "sealKey", "at" }] }`, one key per
device and one device per key; a new pin replaces the old ones, and pins of another deployment do not count. `ownerKeys`
are the pins of §11.3.

### 3.4 When a key is lost or leaks, or its machine goes

| What happened | What follows |
|---|---|
| A machine lost its disk | A new key (§3.2). A computer that trusts it seals again, and a yes for that machine is given again. |
| A server runs on a copy of another one's disk | It starts with that one's key and values. Before it joins as a server of its own (machine.md §1.4), both go (§6.4), and it makes its own key: a computer and a yes take it for a new machine. |
| A machine's private key leaked | Whoever has it opens every copy for that machine that he recorded, old ones too (RFC 9180 §9.7.4). A new key helps from then on; the secrets themselves must be changed where they were made. |
| A machine was removed | §6.4. Its copies and the yeses that name only it are deleted. |
| The computer with the files is gone | The copies stay, and the machines keep their files. Another computer that has the files goes on (§4.4), and a new computer gets them from that one (§10). A file that only this computer had comes back only from an owner's key (§11). The names that it was the last to send stay after its removal: they are all that is left of a file that only it had, and a session goes on saying that values are missing (§6.5). A computer that has the file takes them over, also the same one after it joined again as a new device (auth.md §4.7). |

## 4. Names and copies

### 4.1 Finding the files (a computer)

A computer looks through one project's folder, at most `valueScanEntriesMax` files and folders; past that it stops and
says so.

- Of the space's own folder it takes only what lies right in it, unless that has a `.git`: each folder below is a place of its own (§4.5).
- It does not enter a folder that the file sync leaves out (state.md §10.1 to §10.3, with the rule files as they stand
  on the disk), since no machine has it; nor `.git`, a symlinked folder, or a folder with a `.git` of its own: that is
  another project. Upper folders come first. When the project's own folder is left out, or a rule file cannot be read,
  the command says so and sends nothing.
- It takes the regular files that are environment files (§1). A `.lunafoldignore` that names a file leaves it out. A
  `.gitignore` does not: it names these files in nearly every project.
- It leaves out, and names with the reason: a file that git tracks (`tracked`), one above `valueFileMaxBytes`
  (`too_large`), one with a NUL byte (`not_text`), a symlink (`link`), one that cannot be read (`unreadable`), and
  those past `valueFilesPerProjectMax` (`too_many`). Of such a file the router has no names. Where it has them of nobody
  else, the computer tells it the reason once (`left`, §4.2), so that no page says that another computer has it all (§10.6).
  `lunafold status` on that computer names each of them with the reason and what helps, and past `flushPendingMax` how many
  more there are (D-1563).
- Git tracks a file when the index of the closest repository at or above it, inside the space, holds it. An index that
  cannot be read counts as holding it. Git carries such a file, and a machine's own value in it would be committed.

**Names.** A file is read as the dotenv tools read it: `NAME=value`, with an optional `export`; a value in single,
double or backtick quotes may run over several lines; a comment stands on its own line or after a value; the last of
two assignments of one name counts. The router gets only names that `isValueName` takes, sorted, each once, at most
`valueNamesMax`. A value without quotes that starts with `-----BEGIN ` runs to its `-----END` line. So that no part of
a secret passes for a name, these names are neither shown nor sent: those behind a quote or a `-----BEGIN` that never
ends, and those whose value is empty or only `=`, since a secret in base64 or base32 that stands alone on its line
reads like that. The merge on a machine (§6.2) reads such a file line by line, as the tools do. The file is sealed
whole, whatever its names.

### 4.2 Sending (`PUT /v1/values/files`)

`PutValuesFileRequest` carries a file's place, its names and at most `valueCopiesPerRequestMax` copies, each for
another holder of a key; or, for a file that stays on its computer, only the reason (`left`, §4.1). The router, in one
transaction:

1. checks the shapes: the space exists (`404 not_found`); `root` and `name` are paths (`400 invalid_path`); `name` is
   an environment file, the names are names and at most `valueNamesMax`, the copies are at most
   `valueCopiesPerRequestMax`, `sealed` has the form of §2.1 and is no longer than `valueFileMaxBytes` makes it, and no
   `to` is named twice (`422 invalid_request`). An `edited` (§4.4) that is ahead of the router's clock counts as now;
2. answers `413 too_large {limitName: "valueFilesMax"}` for a new file past that limit, and stores nothing;
3. for each copy, in order: `no_key` when `to` is unknown, removed or the sender itself, when it is a computer without a
   yes or with `apart` (§10.2, §10.4), or when `sealKey` is not its `Device.sealKey` (for a passkey: the key that
   `ownerKeys` lists for it); `stored`, with nothing changed, when it is the copy held already (a repeated request);
   `stale` when `replaces` is not the version held (0: none), when `version` is not above it, or when it brings nothing
   to a computer that has the file (§10.5); else `stored`. The answer's `version` is what the router holds now;
4. takes the names, or `left`, with `by` and `at`, when the request has no copies or one was stored that was not held
   already, unless it holds those of another computer, that was not removed, from a later edit or from the same one. The
   names of a file that is gone from its computer, or that stays there, never take the place of another computer's. It
   keeps them sorted, each once, and `edited` with the names and with each stored copy. When all of that is what it holds
   already, it writes no row. One edit that is sent again can have a time that is up to `valuesLookIntervalMs` off (§4.4):
   with the same names it is the same edit, also when a computer that took the whole text passes it on. In the same cases
   it notes what the sender itself has (§10.5), also when another computer's names stand.

The version is a counter, not a time, and never goes back, also not when the bytes were dropped (§3.2, §5.4). It can
skip numbers (§4.4).

### 4.3 Routes and message

| Route | Auth | Request | Response |
|---|---|---|---|
| `GET /v1/values` | owner, laptop | | `ValuesView`: every file with its names and copies, never bytes, and the yeses |
| `PUT /v1/values/files` | laptop | `PutValuesFileRequest` | `PutValuesFileResponse` (§4.2) |
| `GET /v1/values/mine?within=` | machine, laptop | | `MyValuesResponse` (§6.1, §10.5) |
| `GET /v1/values/mine/copy?spaceId&root&name` | machine, laptop | | `MyValuesCopy`; `404 not_found` when `mine` does not list the file |
| `POST /v1/values/mine/have` | laptop | `ValuesHaveRequest` | `204` (§10.5) |
| `POST /v1/values/refused` | laptop | `ValuesRefusedRequest` | `204` (§10.2); `404 not_found` when the computer is not known or has another key |
| `POST /v1/values/hold/end` | laptop | `ValuesHoldEndRequest` | `204`, also when nothing waits; `403 forbidden` from a computer that cannot end it (§10.3) |
| `GET /v1/values/owner/copies?deviceId&passkeyId` | web, step-up | | `OwnerCopiesResponse` (§11.4) |
| `POST /v1/values/owner/copies` | web, step-up | `PutOwnerCopiesRequest` | `PutValuesFileResponse` (§11.4) |
| `POST /v1/values/yes/options` | web | `ValuesYesOptionsRequest` | `ValuesYesOptionsResponse` (§5.2) |
| `POST /v1/values/yes` | web | `LoginVerifyRequest` | `201 ValuesYes` (§5.2) |
| `DELETE /v1/values/yes/{yesId}` | owner | | `204` (§5.4) |
| `DELETE /v1/values/files?spaceId&root[&name]` | owner, laptop | | `204`, also when nothing is known there (§4.6) |
| `POST /v1/values/again` | owner | `ValuesAgainRequest` | `204` (§6.6); `404 not_found` when the machine or its project is not known |

`values.changed` (router to device, no fields, not acknowledged) says "ask again". It goes to a machine when a copy
for it was stored, a yes that covers it was given or taken back, or a project moved whose files it was given (§5.4),
its files were forgotten (§4.6) or the owner asked for the computer's values again (§6.6), and to every laptop when a
machine has a first or another key, a yes was given, a device was removed (§4.4) or a folder became a project (state.md
§17.1), since a computer looks only at projects. It goes to every computer too when one joined with a key or got another
one, when an owner's key was kept (§11.2), and when one said what it has and still lacks something (§10.5); and to one
computer when a copy for it was stored or its hour ended (§10.3). A lost one costs nothing: a machine asks after every
`welcome` too.

### 4.4 When a computer seals again

Two computers can each have their own file for one project, since these files never sync. **The later edit wins,
whichever computer looks first or was away in between.** A computer remembers (`~/.lunafold/state/values.json`) the
SHA-256 of each file's text and when the file got it, `edited`: the file's own time, but now when that time is ahead of
the clock, or when another text came with an older time than the one before it (`mv .env.new .env`). It compares and
sends that time by the router's clock (`now` of `ValuesView`, against its own at the moment when that answer came), since
a computer's own can be wrong. For each file and
machine it remembers the version it last sent or saw, the machine's key then, and the SHA-256 of the text it sent. With
what `GET /v1/values` says:

| The router holds | The computer |
|---|---|
| nothing for the machine's key | seals and sends |
| its own copy of this very text, in the version it remembers or a later one | sends nothing |
| its own copy of another text, or in an older version | seals and sends the next version |
| another computer's copy | seals and sends the next version when its own `edited` is later than the copy's (`at` where the copy has none); else it sends nothing and remembers the version |

**Its own** is a copy with its device id of which it remembers the text that it sent. One with its id that it has no
record of counts as another computer's (D-940): after a recovery a computer has the id of the first one (auth.md §6), and
what that one sent may be newer than the file here. The same holds when `state/values.json` was lost. A computer knows the
router's clock by its answers alone, so one edit that it sends again can have a slightly later time: over a copy with its
own id only an edit counts that is more than `valuesLookIntervalMs` later.

A file that a computer finds for the first time, whose own time is later than what the router has of it from another
computer, has `edited: 0`: a new laptop often makes its `.env` from `.env.example`. It gives way to every other copy until
its text changes.

The next version is one above the router's, or above the last one that this computer sent or saw for the machine's
present key when that is higher: a router whose storage came back from an earlier time would else count up again
through versions that the machine has taken already, and the machine ignores those (§6.1). `replaces` names the
router's version, so a copy that this computer has not seen still answers `stale`.

After `stale` it asks again and decides again, once. Names go alone (`copies: []`) when the router has no name of the
file, has older names from this computer, or has those of a computer that was removed. Where the owner has more than one
computer they also go alone when nothing is sealed and the router has yet to hear of a later edit, or of names that came
into the file here or went out of it: it works out from them what each computer lacks (§10.5). A file that this computer
sent, and that is gone or left out (§4.1) in a project that it looked through, goes once with `names: []`, and with
`left` where it is still there: it counts for no question and no wait any more (§6.1), and what no computer fetched yet of
one that is gone, or that git tracks now, is not brought any more. It deletes nothing on a machine: only the owner takes
values back, and of a folder that moved the router hears from the file sync (§5.4). A start on a machine that has it still says so
(config.md §3, `valuesGone`).

A file that was once sent under a project inside another one is never sent under the project around it: a machine that
writes in the space could delete the inner `.git` and so make its values part of the outer project. Once sent means:
from this computer (`state/values.json`), or listed under that project in `GET /v1/values` by any computer. It goes on under that
place, also when a repository begins around it: each look is at that folder too, as long as it is there (D-1771). A project
that the owner merged into the one around it is let go with `values forget` (§4.6).

### 4.5 A computer sends by itself

The daemon looks at every project of `GET /v1/projects` that is `present` and on this computer's disk, however long ago
it was used, and at each place on that disk that the list lacks and whose files it sent or got before: a folder without
`.git` where nobody worked yet is in no list, and its owner can give its values to a server all the same (D-1528). It finds such
places by itself (below). It looks after a `welcome`, after `values.changed`, after a new list of machines, when a file changed, and when `seal-keys.json` did. For a changed
file it asks the disk every `valuesLookIntervalMs` for the size and time of each environment file it knows, and for the
time of the folders that hold one, of the projects' own folders and of the folders around these. A folder there with a
`.git` that the router does not list yet counts as a project. It reads nothing else, and asks the router nothing. A folder
whose time changed is looked through for a new environment file only when it lists one by name.

No such time tells of the first environment file in a folder further down, of a repository that was cloned there, or of a rule
file that somebody edited in its place. So every `valuesSearchIntervalMs` the daemon searches the projects (§4.1) without the
router, and only what differs from its last look is a reason for a new one (D-1767). It does so at once when a rule file came
or went in one of the folders above, and for the one project when the index of a repository changed that tracks such a file.
Such a rule file is a reason for a whole look too, and at each search one that was edited in its place: what it left out whole is
in no report (D-1772).

**A folder outside every repository** that holds an environment file is a place as if its owner had typed `values send` there (D-1771).

- **Which folder.** The upper one that holds such a file itself, with all that is below it but repositories and places that were
  there before. So a file goes under one place. A place that was sent from, by any computer, or that the router lists, keeps its
  files when an upper folder gets one later, when git begins or ends there, and after a new start. Only a command that runs in a
  folder further down gives the file there the place of that command (§1). The space's own folder stands only for what lies right in it.
  A start in a repository that began around such a place names its file (`values`, jobs.md §14.3) when the server has no yes for the place.
- **What is none.** What §4.1 does not enter, a folder that is kept on one computer, and a file that a `.lunafoldignore` names.
- **When.** After the first look of the daemon and every `valuesSearchIntervalMs` it searches the space for such folders, without the
  router and never at each look at the disk. It looks at no more than `valueScanEntriesMax` files and folders, upper ones first, in one
  folder at half of what is left, and not in the places that it knows. The file sync tells it when its own look met an environment
  file that it did not know. Then both searches of this section run with the next look at the disk, so the first file of any folder
  goes about a minute after the file sync met it.
- **When it has to stop,** there or in one project (§4.1), `lunafold status` says where, and what helps: `values send` in the folder of
  the file makes that a place, and in a repository a `.lunafoldignore` for a folder that can stay.
- **A server** gets nothing of it without a yes, for this folder or for every project (§5.3, §12.5). The question, the status and
  `lunafold values` name the folder.

A project that is kept on one computer (keep-here.md §1) is none of them, on any side: its files are not sent, not asked for,
not written and not named in a request. Their values stay on the list that is kept out of chats (§6.7), since a
session elsewhere could still show one. The daemon asks nothing before the `welcome` of its connection has brought the list
of closed folders.

- A file goes out when it has stood unchanged for `valuesLookIntervalMs`, by its own time, or since it was first seen when
  that time is ahead of the clock, and it is not empty: a program that writes one empties it first. When it was replaced
  while it was read, it waits for the next look. So does a file that came or changed while a look was on its way, whatever its own
  time says (D-1765), also one that stayed on this computer until then (D-1767). A file that was written anew with the same text is no reason to look.
- Before a session leaves this computer (handoff.md §2.1, R4) it looks once without that wait, within the time of the flush:
  the agent on the other machine starts with the newest text.
- Before a command starts on another device it sends the files of that project alone, without that wait (D-1501, config.md §3, `values`).
  A project without such a file asks the router nothing. An empty file whose names the router has counts as one that did not go: a
  program may be writing it.
- One look asks the router once for the projects, once for `GET /v1/values` and once for the devices, for all projects
  together, and sends then what §4.4 says. When no file and nothing at the router changed, nothing is sent.
- Where no machine's key is known, the names go alone, once. So the router can say which project has values (§6.1).
- `values send` and the daemon can run at the same time: both hold a lock (`state/values.lock`) from before a file is read
  until `state/values.json` is saved.
- A project that becomes private while a look is on its way is asked about once more right before each request and each write, also
  for what comes. From then on nothing of it goes or is asked for, no values, no names and no word about a file, and no file of it
  changes (D-1767, D-1773). When it syncs again the daemon looks at once (D-1772).
- A file is read and written in the folder that is there, in whatever form of Unicode the disk has its name. Where a folder is there
  in two forms, it is the one in which the rest of the path exists (D-1773). The router gets the name in NFC (D-1767).
- A fault of the daemon's own in a look ends that look and nothing else of the daemon. `lunafold status` says so until a look
  comes to its end (D-1767).
- What failed and can work later is tried again after a pause of one look, which doubles each time, and at once after the
  next `welcome`; it is no notice. So is a file or a rule file that could not be read: another program can keep it to
  itself for a while on Windows (state.md §8.1).
- **Until the router has a text, `lunafold status` and the icon name its file** (D-1744): `The values of demo/.env wait to go up.`, with `and
  2 more` behind the first. It begins with the edit, before the wait above is over, and it stays while the router is away or does not take a copy, over a new start
  too (`waits` in `state/values.json`). `values` of the folder counts these files (config.md §3), so the first line says `Everything else in ~/dev is in sync.`
  What stays on this computer (§4.1), what it put there itself (§12.3) and a text that came from another computer do not wait.
  While a rule file cannot be read, nobody knows what stays, and an edit that did not go waits (D-1767).

A computer that is asleep has sent already what the machines with a pinned key need. So a yes also works at night.

### 4.6 Forgetting a project's files

`DELETE /v1/values/files` deletes what the router knows of the files of exactly this place, or of one of them: names and
copies. A copy that a machine was given ends there (§5.4) until a new one is stored, and its version goes on; one that
nobody fetched goes with its version. The yeses stay.

The daemon does it by itself for a file that it sent itself, once the router has listed no `present` project at that place
for `valuesForgetAfterMs`, while the space's folder is there on this computer's disk and the project's is not: the history
brings back a folder that was deleted by mistake, but never its environment files. `lunafold values forget [folder]` does
it at once for the files that the router knows under exactly that folder, and lets this computer send them as part of the
project around it (§4.4).

## 5. The owner's yes

### 5.1 The statement

The owner's passkey signs a text; the WebAuthn challenge is the SHA-256 of its UTF-8 bytes. It is compact JSON with
these fields in this order (`ValuesYesStatement`):

| Field | Content |
|---|---|
| `lunafold`, `v` | `"values-yes"`, `1`: no other signature of the owner reads as a yes for values |
| `deploymentId`, `passkeyId` | the hub, and the passkey that is asked |
| `project` | `{spaceId, root}`, or null for every project |
| `deviceId` | the machine, or null for every machine, also one that is added later; or a computer, then with `project` null (§10.2) |
| `keys` | `[{deviceId, sealKey}]`, sorted by `deviceId`: the named machine's key, or those of every machine that has one |
| `at`, `nonce` | the time, and 32 random bytes in base64url |

There is one written form: no spaces, no escapes but those JSON needs and `\u2028` and `\u2029`. A reader parses the
text, writes it again and refuses it when a byte differs, so a repeated or unknown field never has a second meaning
(Go `ParseValuesYesStatement`, TypeScript `parseValuesYes`).

### 5.2 Giving it

1. `POST /v1/values/yes/options {project, deviceId}`. The router checks that the space exists, that the machine exists
   and is not removed (`404 not_found`) and that it has a seal key (`409 invalid_state {state: "no_seal_key"}`). It
   writes the statement and keeps it with a ceremony of this web session (auth.md §2 and §4.6: one use,
   `webauthnChallengeTtlMs`). It asks one passkey, the deployment's oldest (`allowCredentials`): the one that every
   device has had the longest time to learn.
2. The page says in words which project and which machine, how many values, and that everything that runs on the
   machine can read them. Then the browser asks for the passkey.
3. `POST /v1/values/yes` with the assertion, verified as a sign-in is (auth.md §2: with user verification, and the same
   answers for a failure); the passkey must be the one that was asked, and `404 not_found` answers when the machine
   was removed since step 1. The router stores the statement and the assertion, whose parts it writes in base64url
   without padding, drops an older yes for the same `project` and `deviceId`, records `stepUpAt`, sends
   `values.changed` (§4.3) and answers with the `ValuesYes`. No `security_event` for a machine's: `GET /v1/values` lists
   it. One for a computer gives every project, so it is one: `values_allowed {deviceId, name}`.

### 5.3 What it covers

A yes covers project P on machine M with seal key K when `project` is null or is P (the same space and the same
`root`; a folder below is another project), and `deviceId` is null, or is M and `keys` holds M with K
(`valuesYesCovers`). So:

- it covers files and values that are added to the project later: the owner allowed the project, not a list;
- a yes for one machine ends by itself when the machine has another key;
- it covers no computer, also not when it is for every machine: a computer has a yes of its own (§10.2);
- a yes for every machine hands over what is sealed, and a computer still seals only for keys it knows (§3.3). For a
  machine that came later and has no pin, the owner is asked once more (`asks`, §6.1).

A deleted passkey takes the yeses along that it signed, since no device can check them any more (§5.5). A recovery
(auth.md §6) deletes them all. Neither takes a value from a machine. The router forgets the recorded answer (§5.6) for the
machines that the yes named, so the question comes again at the next start.

### 5.4 Taking it back, and a project that moves

`DELETE /v1/values/yes/{yesId}` needs no passkey: it only takes away. A copy counts as given from the time its machine
fetched the bytes. What the yes covered and a machine was given ends, unless another yes covers it too: the router
lists it under `ended`, at every ask, until a yes covers it again. The sealed copies stay for that. Only this act and a
move end a file: a new key (§3.2), a recovery (§5.3) or a yes that is missing ends none, and a file in neither list
changes nothing on the machine. Nor does a file under `ended` that the machine has no record of. A yes that the owner took
back asks nothing again: the recorded answer (§5.6) stays, and the machine's page offers the yes.

**A project that moves away** ends at its old place. In the commit that moves a folder (state.md §17.2: which moves
count, and what one takes along) the router does this for the folder's place and every place below it:

- it drops the bytes of the copies (`sealKey: null`, the versions stay), the names, the yeses for exactly this place and
  their open ceremonies, and it forgets the recorded answers for this place (§5.6);
- it lists what a machine was given there under `ended`, also under a yes for every project, until a new copy for this
  place is stored, and sends that machine `values.changed`;
- it lists the files that it knew there under `ended` for each of the owner's computers but the one whose move it is, whose
  files went along, until that computer says that it knows (§10.5).

So what comes to that place later starts with nothing. A yes for every project goes on, and covers the project where it
is now as soon as a computer sent its files from there; without one the owner says yes to the new place.

**A folder that comes by a move** ends in the same way what is known at its new place of the project before it: all of
it when that one is still there, and what was sent and allowed until its folder was deleted when it went earlier. What
came since stays, because a computer can send before its file sync tells of the move. A folder that is deleted and made
again is the same project (state.md §17.2), so nothing ends. A device that writes in the space can end values by a
move, and gets none by it.

### 5.5 Checking it on a device

Every device checks a yes before it acts on it: a machine before it takes a file, a computer before a key in the yes
counts (§3.3). It does so with the public keys of the owner's passkeys that it keeps from its first contact, and with
the same code as for the yes to modes (auth.md §4.5). The statement names the deployment of that contact and the passkey
that signed; `clientDataJSON` has type `webauthn.get`, the SHA-256 of the statement as its
challenge and an origin on the router's host; `authenticatorData` starts with the SHA-256 of that host and has the flags
UP and UV; the signature over `authenticatorData` and the SHA-256 of `clientDataJSON` verifies with the kept key of
`passkeyId`. It proves that the passkey signed the statement, not that the owner read it (§8), nor that he did not take
it back since. A yes that does not pass counts as none: the machine leaves the file alone and asks again after the next
`welcome` or `settings.changed`, since its first contact may bring the passkeys only then. A device that knows none of
the passkeys that are left takes no yes until it is reset (auth.md §6).

### 5.6 The question

There is no card of its own. A machine that is about to start an agent in a folder adds one item to the list of the
folder's trust (agents.md §3.9) when `asks` (§6.1) has the project of that folder (§1, by the machine's own disk):

- group `values`; `name` says how many, such as `6 values in 2 files`; `root` is the project's; the digest is
  `TrustDigest("values", root, "values", [spaceId, deviceId, sealKey])`. So each server asks once for a project, more
  values ask nothing new, and a server with another key asks again, since the yes for it ended.
- While the item is in the list, `agentTrusted` is false: an agent's own trust of the folder came along from a computer
  and says nothing about values. Laptops never add the item.
- A cut reply that goes on waits for nothing. The chat says that the values are not there (§6.5), and the machine gives the
  session back when that reply has ended, so the next prompt asks.

The router fills `TrustCard.values` for the page (files-api.md §10.3), when `root` is the session's folder or one above
it: a machine cannot ask for another project under this session's card. Its two answers:

1. **The yes.** The page asks for the yes (§5.2) to this project on this machine, or on every machine when the owner
   chose that, and then posts the trust. The yes sets `stepUpAt`, so one passkey prompt does both. When the machine's
   key changed in between, as `keys` of the statement shows, the page asks again. When the second request fails, the
   yes stands and the card stays; the next tap posts the trust alone, with no prompt while `stepUpMaxAgeMs` lasts.
2. **Start without them.** The page posts the trust alone. Its record holds the digest, so nobody is asked again for this
   project on this server, with any agent; the machine's page offers the yes later.

**A start on a server** (jobs.md §13.4) is the second place that waits for this yes. It adds no question of its own: while
`asks` has its project it waits, and the page's offer of the yes answers it. The same digest in the start's `trust`, from an
earlier "Start without them", counts, and so does `withoutEnv` for that one start. Then the command runs without the values,
and the answer says so.

## 6. On the machine

### 6.1 Asking (`GET /v1/values/mine`)

The runner asks after every `welcome` and every `values.changed`, and looks at its files after the answer, so that it
writes nothing once more that has ended. The router answers with the files whose copy is sealed for the machine's
present key and covered by a yes, each with its version, those yeses, and `ended` (§5.4). Of a project in a folder that is kept on
one computer a server hears nothing here (keep-here.md §5), and it leaves the values that it has as they are. Two optional fields say what is
missing; both are absent from an older router, and empty for a machine without a key:

- `asks`: `[{spaceId, root, files, names}]`, the projects of which the router knows at least one name of a value and
  which the owner has not decided for this machine: no yes covers it, or only one that vouches for no key of this machine
  (§3.3: it does not name the present one, or it is for every project) while no file of the project has a copy for that
  key. `files` counts the files with a name, `names` their names. Numbers and places, never a name of a value.
- `waiting`: `[{spaceId, root, files, soon}]`, the other projects that a yes covers and that have files without a copy for
  the machine's present key: `files` counts those that have a name. `soon` says that the computer that sent the names of
  one of them can seal it now: it is `online` (stream.md §3), not asleep and not silent, or the router itself was away
  since it saw that computer last. When it is false nobody should wait.

A start (jobs.md §13.4) reads the last of these answers: with `asks` it waits for the yes, with `waiting` and `soon` for the
copies, and with `waiting` alone it ends with that reason, since no computer can send them now. It looks again after every
pass that ended.

**A machine that has only the projects used on it** (server-projects.md) sends its lists with the question: `within` is a
JSON object with the list of each space, `{"spc_...": ["work/api"]}`, percent-encoded like any other value. Then `asks`
and `waiting` name only the projects that it has, whole or a part of them (server-projects.md §6), and none of a space
that the object does not name: a folder that no job used is no news for the machine. The runner takes the lists from its
file sync at the moment of the question, so the project that a job just brought is there; `{}` while the file sync has not
begun. `files`, `yeses` and `ended` do not go by it: the owner said yes to those. Absent: every project, as on a machine
with the whole linked folder. The text has at most twice `serverProjectsMaxChars` in the address, and a machine leaves out
a space whose list does not fit any more. `422 invalid_request {field: "within", reason}` when it is no such object. The
router does not read it from a computer, which has everything.

For each file the runner looks for a yes in the answer that is in its one form, names this deployment, covers the file's
project for this device id and key, and passes the check of §5.5. Without one it leaves the file alone, as it does when
`root` or `name` is no path (state.md §5), `name` is no environment file, or the space is not on this machine: the router
names the places, and anybody can seal bytes for a public key. It fetches (`mine/copy`) only a
version above the highest one it took for the file as this device, or that same one when its values are out (§6.4);
it logs an older one and leaves it. A machine that is added again has a new id, and its copies count from 1: that also
helps one that took a far too high version from a router that somebody took over. It opens the bytes with the context
of §2.2: the place it asked for and the version that came with them, for which the same rule holds. What fails is
logged with the file's place, never with a value, and the other files go on. When the router does not answer, or not
for one of the files, the runner asks again after a pause of one look, which doubles each time.

### 6.2 Writing the file

The text goes where the project's tools expect it: `<the space's folder>/<root>/<name>`, mode 0600, owned by the
agents' user, through the file sync's confined folder, which follows no link on the way. The runner creates no folder:
until the file sync has brought it, the text waits. It never writes over a file that git tracks there (§4.1), that has
another hard link, or that is larger than twice `valueFileMaxBytes`: such a file stays as it is, and the text waits.
When two projects name one path, the longer `root` counts.

**The file on the disk is the truth, and the machine's own values win.** Name by name against the text given last:

- a value that is different in the file, a name that the text did not have, and a name that was taken out are the
  machine's own and stay so. The same value written in another way, with quotes, `export` or a comment behind it, is
  still the given one. A name that was never given is not its own while it stands there empty, or with the very value
  of the new text, as in a file that somebody copied there by hand, or, before the first text, with the value that the
  project's own example has for it (`.env.example`, `.env.sample` or `.env.template` beside it): it follows the computer
  from then on. A name that stands there empty and that no text has stays too. A name counts as taken out only when the
  machine saw the given text in the file: a first write that failed took nothing out;
- everything else follows the new text, comments and order included; own names that it does not have stand at its end.

The runner writes only when a new version came or the file is gone. It looks at its files every `valuesPassIntervalMs`
and remembers the own values, so that a deleted file comes back with them. A program that writes the file empties it
first, as in `tool > .env`, or writes it in parts. So a new text waits while the file is empty or another one than at the
look before, until it has stayed so for `valuesPassIntervalMs` by its own time. The runner remembers no empty file, and
none that git tracks: an old commit with a `.env` that somebody checks out and leaves again makes nothing the machine's
own. Nothing flows back to a computer or to the router.

When the space's folder moves on the machine (machine.md §1.3), nothing is touched until the file sync has moved. Then
the file in the new folder gets the given values as soon as the project's folder is there and the file can be written, and
only then they leave the one in the old folder; the machine's own values go along when no file stands there yet.

`/data/state/values/<deploymentId>/<hex SHA-256 of spaceId NUL root NUL name>.json` (0600, root's) holds the highest
version taken for each device id that this machine had, the texts that may stand in the file (the one given last, and
each whose write was cut since), a new text before it is written, the file as it stood last, from which the own values are
read, and the space's folder it was written to. When the values are out (§6.4), only the versions stay, as long as the
machine's key lives: an old copy must not come back as a new one. A machine that lost these records takes every value
that differs from the new text for its own; deleting the file there gets the given ones.

**A command does not start on older values in silence** (D-1507, jobs.md §13.4). While a new text waits to be written, a start of
its project waits too. When the machine keeps another value of a name that it was given, that value wins, and the output of each
command there begins with the name of the file. A name that is only the machine's own is not said.

**A file that cannot be written**, since git tracks it there, a link stands in its place, it is too large or the disk is
full, is a warning of the machine, `values_not_written` with the details `{spaceId, path, reason}` (files-api.md §3.2),
until it is written or its values ended. `reason` is `tracked`, `link`, `too_large` or `failed`.

### 6.3 A value that a machine makes for itself

`lunafold values make NAME...` puts a random value (`crypto/rand.Text()`, at least 128 bits) for each name into the
environment file and never prints it: a database on the server gets a password of its own. On a machine it writes the
line `# This machine's own value (Lunafold)` directly above. A name with that line is done and stays as it is, so the
command can run at every start; the line stays with its value when a new text comes. On a computer it fills only names
that are missing or empty, and writes no such line. A machine is where `/data/state` (`$LUNAFOLD_DATA/state`) is a
folder and `~/.lunafold/config.json` is not there.

It changes only an environment file (§1), and none that git tracks (§4.1): the next commit would take the value along. A
file that is there keeps its mode, a new one has 0600; root, in a folder of another user, writes it as that user's with
0600.

### 6.4 When a machine may no longer have them

- **The owner took the yes back, or the project moved away** (`ended`, §5.4): the runner takes the values out of the
  file that are still the given ones, however they are written, also when git tracks the file by now, leaves the
  machine's own ones, deletes the file when no value is left, and then takes the values out of its record. When a new
  yes comes before they are out, they stay and go on following the computer.
- **The machine runs on a copy of another one's disk** (`device.copied`, machine.md §1.4): what that one was given was
  never given here. Before the runner joins as a machine of its own, it does the same for all the files of its records,
  forgets their versions and deletes the key; the next `hello` brings a new one. For the owner it is a new machine: a
  yes for the first one does not cover it, and nothing is sealed for it before he trusts its key (§3.3). A file that is
  in the way is tried again at every look and keeps no copy from joining. A key that cannot be deleted does: then the
  runner stops.
- **The machine was removed**: its token answers `401 unauthorized {reason: "revoked"}`. The runner does the same for
  all its files, those that an earlier hub gave it too, removes what a cut write left beside them, then deletes its
  records and its key. Only this reason counts. Any other `401`, a router that is away, a recovery or an empty answer
  changes nothing. It often learns this at a start, before any `welcome`, so
  `/data/state/welcome.json` keeps the ids of the deployment and the device. The device token goes last: while a value
  is left, the runner stops and keeps it, and the next start goes on.
- What a process read, copied or logged before is out of reach: a secret that must end is changed where it was made.

### 6.5 Before an agent starts

At step A4 of every start (handoff.md) the runner asks (§6.1) and brings its files in line, after the agent's software
is there. While `waiting` has the project of the session's folder with `soon`, it goes on until the copies came, at most
`valuesReadyWaitMs` for the whole step. Another project keeps no start waiting. The router being away, a failed file or
the end of that time never stops a start: the agent starts without, and the file comes when it can. After a wait that
ended in vain the runner does not wait again for this project before its entry in `waiting` is another one or gone.

A project that comes to this machine for the first time has no folder yet at that step: then its project is the longest
`root` in `waiting` that holds the session's folder. The runner looks at its files once more when it lists the folder's
trust, which is after the files came and before the agent starts, without asking the router.

**An agent never starts without values in silence.** When it starts, also for a cut reply, and the owner allowed the
project's values but they are not all in its files, or nobody asked him yet, the session gets one `notice` (stream.md
§8.4, key `notice:values:<key>`) that says so and what helps. It has places and reasons, never a name of a value. After
"Start without them" it says nothing.

### 6.6 The computer's values again

A machine's own values win (§6.2), also those that a program wrote by mistake, such as a copy of `.env.example`. `POST
/v1/values/again {deviceId, spaceId, root}` asks for the given ones: the router sets the time as `again` on the files of
that project in the machine's `mine`, until a newer one. A runner that has not done so for this time drops the values
that are the machine's own from its record and writes the text given last, whole. Only a value with the line of §6.3
above it stays: a database on this machine has it as its password. A file whose first text comes later was not meant: the
runner takes this time as done for it.

### 6.7 Values stay out of chats

A device replaces its own secrets in what it uploads of a conversation, in the conversation's title, in the agent's
memory, plans and tasks, and in every event (state.md §15.1, stream.md §8.7). Its list has the values of its environment
files too: on a machine those it was given and has in its records, on a computer those of the environment files it found
in its projects and of the copies that came to it, each before it is written. The private half of the device's own key
(§3.1, §10.1) is in the list as well, on both. Each value counts as the tools read it and as it stands in the file. Which
count (`secretValues`):

- **A value whose name says that it is a secret**, from `valueSecretMinBytes` on: the name has `key`, `token`, `secret`,
  `pass`, `pw`, `cred`, `private`, `salt`, `jwt`, `bearer` or `dsn` in it, in any case, or ends with `auth`. A word of
  lower case letters alone, such as `postgres`, counts from `valueSecretPlainMinBytes` on: a shorter one stands in many
  texts for something else.
- **Any other value that looks like a secret**, from `valueSecretPlainMinBytes` on: it has a run of at least
  `valueSecretMinBytes` of `A-Z a-z 0-9 + / =` with a letter and a digit in it. So a region such as `us-east-1`, a
  model's id, a date and the name of the project stay readable.
- **Of an address** (`<scheme>://...`) never the whole, but its parts: the password, as it is written and decoded, by the
  first rule; a user's name without a password and each part of the path and of the fragment by the second; the value of
  a query's field by the rule for the field's name.
- **Of a value on several lines**, such as a private key, also each line of at least `valueSecretLineMinBytes` that is one
  run of `A-Z a-z 0-9 + / =`: an agent's own file tool puts a number before each line.
- **Never:** a number, `true`, `false`, a host with an optional port, an IP address, a path (it starts with `/`, `./`,
  `../` or `~/`, or as on Windows with a drive such as `C:\` or `C:/`, `.\`, `..\` or `\\`, and is no base64 of at least
  `valueSecretLineMinBytes` with a `+` or a `=`), and a value that is part of the path of its own file.

Live text (stream.md §8.6) is replaced once its pieces are joined, and an end that could be the beginning of a value waits
for the next text of its message.

The list follows the files while the device runs. An upload that began with one list ends with it. A value that was in
the list stays there until the process ends, also when it was taken back: the conversation still holds it. A computer
reads the environment files of a project before the first text of a conversation in it goes up. The router names a new
project only once its files are stored, and its first conversation goes up long before.

**While Lunafold's own sessions are off** (config.md §3) every conversation of a computer goes to all others, and an agent
can print a file of any project. So before text of a conversation goes up, or of a file that belongs to it, the computer
looks for what is new since the text before, and asks nobody (D-1106). It reads:

- **The environment files of the projects around:** every project in the folder of a space, in the plain folders right in
  that one, and beside a project that it knows. What lies right in these folders counts too, in a project or not. So does a
  file that it read before, once it changed.
- **Those where the conversation was at work:** right in each folder that its lines name as `cwd` or `workdir`, also in a
  tool's input that is JSON in a text, and in each one that a command went to with `cd`; right in the plain folders in
  such a folder; and each file that the lines name. A command can make a file that only its result shows, so each such
  folder itself is looked at again for the lines after it.
- **The key and the tokens of Codex's sign-in** (agents.md §8.8), also where Codex's own sessions do not sync.

An older session (state.md §13.3) and a tool's result in a file of its own are looked through in the same way. An
environment file that is a link counts here as the file that it leads to, wherever that is, and one that git or a rule
file leaves out counts too. What goes to a server stays as §4.1 says.

### 6.8 Git on a machine

The image has `/etc/lunafold/gitignore`, named by `core.excludesFile` in `/etc/gitconfig`: the environment files (§1),
the temp file of a write (`.lunafold-tmp-*`), and `**/.claude/settings.local.json`, since this setting switches off
`~/.config/git/ignore`, where Claude Code keeps that line. So `git add -A`, `git commit -a` and `git stash -u` leave
them. Still taken: `git add -f`, `git stash -a`, a file that git tracks already, a project whose own `.gitignore` has a
`!.env`, and everything where the agent sets another `core.excludesFile` of its own.

## 7. Commands

None of them prints a value.

| Command | Where | What it does |
|---|---|---|
| `lunafold values send [folder]` | computer | finds the files of the folder's project, seals and sends them (§4); prints per file how many values, and per machine what happened. Without a folder: the current one. A file that the owner lets sync (`lunafold spaces allow-secret`, config.md §1) is readable at the hub all the same, unless a `.gitignore` leaves it out (state.md §10.1); the command says so |
| `lunafold values trust --ssh [user@]host [--name container]` | computer | pins a machine's key (§3.3) |
| `lunafold values forget [folder]` | computer | §4.6; without a folder: the current one. It asks first, since the copies for the recovery code go too (§12.1). A file that is still on a computer goes up again |
| `lunafold values bring` | computer | has the daemon take the values that wait for this computer now, also where it is managed or shared (§10.4), and names what it left as it was (§10.5). Where no daemon runs, or an older one, the command takes them itself |
| `lunafold values allow <computer>` | computer | ends the hour of another computer (§10.3); only in a terminal, since a session's agent runs commands too |
| `lunafold values make NAME... [--file path]` | both | §6.3; without `--file`: `.env` in the current folder |
| `lunafold runner seal-key` | machine | prints the public half of the machine's key; without a key it says so and exits 1 |

## 8. What this stops, and what it does not

**Stopped**

| Attack | By |
|---|---|
| Somebody reads the router's storage, its backups, its logs or the traffic | the copies are sealed on the computer for a key that never leaves the machine. What a conversation shows, and what git took on a computer, is below |
| Sealed bytes are used for another machine, project, file, hub or kind | the context (§2.2) |
| An old copy is played again to a machine | the version is sealed in, and a machine takes none below the highest it took, also after a yes was taken back (§6.1) |
| The router names a key of its own for a machine whose key was read over SSH, or a server is enrolled in that machine's place | the pin wins over every yes, whatever it names (§3.3); the change is a `security_event` |
| The router calls a machine removed, and then lists it again with a key of its own | its id is kept, and nothing is ever sealed for it again (§3.3) |
| The router says that the owner gave a yes, or changes one | every device checks the signature with the passkeys of its first contact (§5.5). A device that meets the router only after somebody took it over learns that person's passkeys |
| A machine asks for a project that the owner did not allow | without a yes the router hands over nothing, a yes names project and machine, and the card shows no other project than the session's (§5.6) |
| A stolen web session gives a yes without the passkey | the passkey signs the statement itself |
| Another signature of the owner, a sign-in or a step-up, is used as a yes | a yes signs the hash of a statement that says what it is; the challenge of a sign-in is random |
| A server moves a folder or puts a link, to get another project's file | a project is its place, environment files never move through the sync, and no link is followed on either side |
| A removed machine asks again | its token, its copies and its yeses are gone |
| The size gives a value away | padding to `sealPadBytes` |

**Not stopped**

| Attack | Why, and what helps |
|---|---|
| Somebody took over the router | He cannot open the sealed bytes, but he runs the sessions: one on a server can print a file that the server has, and one on a computer that is awake every environment file there (auth.md §4.5). He cannot make a yes: every device checks the signature (§5.5). But he can have the next touch of the passkey, a sign-in for example, sign a text of his own, since a passkey prompt does not show it. With that he gets a yes that the owner did not mean and **a key of his own that computers seal for**, under the name of a machine without a pin or of one that he invents: then he reads the values of the one project that the text names. Each further project costs one more touch, and `lunafold doctor` names that machine (§3.3). **A yes for a computer is more: one touch gives every project (§11.6).** A pin keeps his key out of the place of that one server; it does not stop an invented one. After the owner took a yes back, he can hand out that copy again and every later one, since computers go on sealing for a pinned machine without any yes (§4.5). He can put values of his own into a server's file, since the seal does not say who made it; he can already change the files that a session runs. He can hold copies back, or call a machine removed, which takes the given values out there. |
| A server is enrolled in an old one's place | The old one gets a plain `401`, so it keeps the values it has, and no removal reaches it any more. Remove the old server first: then it takes them out. |
| Whoever serves the page reads what is sealed for a browser | The page comes from the router, so one that somebody took over reads whatever a browser opens. Only the owner's copies are opened there (§11), and they are switched off. |
| Somebody has the owner's phone and its code | He lets in a computer of his own, and nobody else is asked. At a new place its values wait an hour, and that computer's page shows them with `Stop` and `Remove this computer` (§10.3). At the owner's own place, or on a network with the same operator in the same country, they come at once. Its files and conversations come at once everywhere. He gets around the hour, too: a server that he adds with a line of the page (auth.md §3.1) has none, and a session that he starts on a computer that is awake prints what is there. Each device that joins and each yes for a computer is a `security_event` on every screen of the owner. |
| A new computer stays with somebody else after it was removed | What came into its files stays there. Change the secrets. |
| Something on a machine with a yes reads the values | The yes allows exactly that. Every session on a machine runs as the same user, so it reads the values of every project there. |
| An agent prints a value in another form, or takes the file into git by force | What it prints as it stands is replaced before it leaves the device, on a computer too (§6.7). The rest goes to the router in the clear: base64, a value that is cut or typed backwards; a line of less than `valueSecretLineMinBytes` of a value on several lines; one that the list leaves out (short, a word, a number, what looks like a path or like no secret); one that was given after the text went up; a line of a transcript that is no JSON; the scratchpad; and any ordinary file that it writes, such as a copy of `.env` under another name. On a machine git leaves the files alone but for the ways that §6.8 names, and those bytes are readable at the router. |
| Git on a computer took an environment file (committed, staged once, `git stash -a`) | Git's copy lies in `.git/`, which the file sync uploads as it is (state.md §12): readable at the router and on every machine, without a yes, also after `git rm --cached`. Change the secret. |
| A machine with a project's yes widens what is sent for that project | It can change the project's `.lunafoldignore`, or delete the `.git` of a project inside it that was never sent before. |
| An agent on a machine renames or copies a project's folder | The file goes along, and the runner does not find it there: no end (§5.4) reaches it, and at the new place its values count as the machine's own. Deleting the file there gets the given ones. |
| The owner deletes a project and puts another one at its place | For the router that is the same project (state.md §17.2), so the yes covers what is there now and the values stay. Take it back before, or rename the old folder: then they end (§5.4). |
| A machine's private key leaks, or its disk is copied | §3.4. Only a copy that runs Lunafold and joins gives up what it has (§6.4). |
| A removed machine is off, or does not do as it is told | It keeps what it had. Change the secrets. |
| A program that runs as the owner on his computer | It reads the files directly. |
| The router sees names of values, paths, times, counts and rough sizes, and of each value that was replaced in a conversation the first 8 hex digits of its SHA-256 | It shows the first to the owner and needs them. The last are enough to check a guess of a weak password. |
| A quantum computer, later | P-256 falls to it, and with it whatever somebody recorded. The format's name leaves room for another suite. |

## 9. Versions of different ages

- A router from before this file ignores `hello.sealKey` and answers `404` on the routes: the runner asks again after
  the next `welcome`, and the commands say that the hub is older.
- A machine from before this file has no `sealKey`: nothing is sealed for it, a yes for it is refused (`no_seal_key`),
  and the command says that its Lunafold is older.
- A device from before this file ignores `values.changed` and `Device.sealKey`.
- A machine that does not know `asks` lists no item of group `values`, so its sessions start without values, and the
  machine's page is the way to a yes. It takes values on a yes without checking it. A router that sends no `asks` and no
  `waiting` makes nobody ask and nobody wait.
- A router that does not know the group `values` shows the item as one more under `more` and keeps its digest: the tap
  trusts the folder and gives no values. A page that does not know `TrustCard.values` does the same.
- A computer from before §4.5 sends only when `values send` runs. A router from before §4.6 and §6.6 answers `404` there,
  or `405` where it knows the path for another method: the command says that the hub is older, and the daemon goes on.
- A machine from before §6.6 does not know `again`. The router answers `204` all the same, and the values there stay as
  they are.
- A computer or a router that does not know `edited` leaves it out: then the copy counts from when the router stored it.
- A reader that does not know a `kind` never opens it, since the kind is part of the seal.
- A router from before §10 lets a computer in with version 1 of its statement, takes no key from a computer and answers
  `403` or `404` on the new routes: that computer has no values, and the terminal says that the hub is older.
- A computer from before §10 has no key and does not name the capability `values`: it gets nothing, seals nothing for
  the others, and what only it has waits for its update (§10.6). It sees no computer in `GET /v1/values`, since it does
  not read `computers`, and a yes for a computer is not in `yeses`.
- A computer that joined with version 1, or before §10, makes its key at the first start after the update. It has no yes
  for that key, so nothing comes before the owner's next one (§10.2).
- A page from before §11 sends no `ownerKey`, so no owner's key is made. A page from before §10 shows nothing of it.

## 10. The owner's computers

A computer that joins (auth.md §4.7) gets the environment files of the projects in the linked folder, from the owner's
computers that are on. The Face ID of the join is the yes, and nothing else is asked. Whoever has one computer sees
nothing of this section.

### 10.1 A computer's key

A key of the form of §2.1, whose private half is in `~/.lunafold/state/values/key` (0600 in a folder 0700) and never
leaves the computer.

- **At a join** the setup program makes a new pair for each request, holds it in memory, and sends the public half as
  `CreateJoinRequest.sealKey`. The router writes it into the statement (auth.md §4.7). `lunafold join-check` gets the
  private half on its standard input, refuses a statement of version 2 that names another key than this one, and writes
  the file only after every other check of the statement passed. When the router answered with version 1, the key is
  written too, and has no yes. The router sets `Device.sealKey` when it lets the computer in.
- **A computer that is in already** makes its key at the first start of its daemon without one, as a runner does (§3.1).
- Every computer sends the public half as `hello.sealKey` at each connect, and names the capability `values`. Another key
  than the stored one is handled as in §3.2: its copies lose their bytes and its yes ends.

### 10.2 The yes, and who seals

The yes for a computer names its key and stands for every project. It is one of two statements:

1. the `JoinStatement` of version 2 with which it came in (auth.md §4.7), and beside it the claim that this computer showed
   for it. The two say that the owner typed the number on its screen: a number typed into a stranger's card is no yes;
2. a `ValuesYesStatement` with `project: null`, `deviceId` this computer and `keys` with its one key. The page asks for
   it on the computer's page, for a computer without a yes: the first one, one that joined with version 1, one that got
   another key, and one after Stop. The router refuses a yes for a computer with a project (`422 invalid_request`).

The router keeps the last one and lists it as `ValuesComputer.yes` while it names the present key. It is not in `yeses`. A
deleted passkey and a recovery end it as they end a machine's (§5.3).

**Every computer that is on seals.** At each look (§4.5) a computer with the capability `values` goes through
`ValuesView.computers`, without itself, those with `apart` (§10.4) and those without `yes`. It seals for one only when all
of this holds:

- the yes passes the check of §5.5 with the passkeys that this computer keeps, whatever the router says about it;
- the statement is about that computer and names the `sealKey` that the router lists for it (`ComputerYesKey`): a
  `JoinStatement` of version 2 whose `requestId` gave the computer its id (auth.md §4.7) and whose two hashes the claim
  opens, or a `ValuesYesStatement` with its id, its one key and every project. Any other names no key;
- the computer's id was never removed, and is that of no pinned machine. Both are kept in `seal-keys.json` (§3.3), so a yes
  of a computer that went cannot come back.

It then sends the copies of every file that it finds in the projects of the linked folder (§4.1, §4.5), once for each file:

| The router holds for the computer | The sealing computer |
|---|---|
| no copy for its present key, and no word that it has the file (§10.5) | seals and sends |
| a copy, and no such word yet | does what §4.4 says for a machine: a later edit replaces the copy, the same text sends nothing |
| the word that it has the file | seals and sends only what still brings it something (§10.5). A later change of a value is that only while its own copy from before the change still waits there |

Two computers that seal one file at the same time make one record: the second gets `stale` (§4.2), asks again and decides
by the same table, so the later edit stays.

A computer that cannot check the yes, for example because it does not know that passkey, seals nothing and says so once
for that key with `POST /v1/values/refused`. The router lists it in `refusedBy` until another yes comes, and the page
offers a yes by the deployment's oldest passkey, the one that every computer knows (§5.2).

**Stop** is `DELETE /v1/values/yes/{yesId}`: the yes goes, and with it the copies that the computer has not fetched, its hour
and its places (§10.3). The values that are in its files stay there. **Remove** is `DELETE /v1/devices/{deviceId}`: its
copies, its yes, its places and what the router knew of its files are deleted with the computer. The names that it was the
last to send stay (§3.4).

### 10.3 The hour

Somebody who has the owner's phone and its code can let in a computer of his own. So the values of a new computer wait
when it is at a place where the owner's computers never were.

- **A place** is the network's operator and the country of a connection, `request.cf.asn` and `request.cf.country`, and
  never an address: a home line gets another address often, and a café around the corner is a new place only when it has
  another operator. The router keeps at most `ownerPlacesMax` of them for each computer, each until `ownerPlacesDays` after
  that computer was last there, and writes a known one again at most every `ownerPlaceNoteMs`.
- **Whose word counts:** that of the computer that made the deployment, from the start; of any other one while it has a yes,
  is in for `valuesNewPlaceWaitMs` and its own values do not wait. The places of their `hello` are known, also the one of
  the last `hello` of a computer that stays connected since. A computer never makes its own place known to itself. The
  place of a server does not count, nor that of a phone.
- **When it is decided:** at each yes for a computer. When the router lets it in, that is by the place of its request; at a
  later yes (§10.2), by the place of its last `hello`. A place that is not known sets `heldUntil` to `valuesNewPlaceWaitMs`
  later. A yes in a running hour leaves that hour as it is, and the first yes after Stop starts a whole one. The computer
  that made the deployment never waits, and a request without `request.cf` has no place and sets no hour: that is a router
  on the owner's own machine.
- **What waits:** only the values. The computer is in, and its settings, files and conversations come at once. The other
  computers seal at once too, so they need not stay on: the router keeps the copies, and `mine` does not list them before
  `heldUntil`. Then it sends `values.changed`.
- **What ends it sooner:** `lunafold values allow <computer>` on another of his computers whose word counts (`POST
  /v1/values/hold/end`); any other gets `403 forbidden`. The web page cannot: whoever has the phone has the page. The command
  runs only in a terminal, since a session that the phone started runs commands on a computer too. An agent that makes a
  terminal for itself gets past that.
- **What forgets places:** Stop, the removal of the computer that was there, and a recovery (auth.md §6), which forgets all.

### 10.4 A computer that somebody else manages

A computer that a company manages, or on which another person has admin rights, takes no values by itself: others can
read there what the owner sends. The computer finds that out before each `hello` and says it as `valuesApart`:

| | `managed` | `shared` |
|---|---|---|
| macOS | `profiles status -type enrollment` says that it is enrolled | another person's account is in the group `admin` |
| Linux | not told | another person's account is in the group `sudo`, `wheel` or `admin` |
| Windows | `dsregcmd /status` says that it is joined to a company | another person's enabled account is in the group of administrators |

`managed` wins where both hold. What cannot be found out counts as neither: the owner let this computer in with his
passkey. While `apart` is set, the router lists no file in `mine`, and the other computers seal nothing for it. `lunafold
values bring` on that computer ends it for good: it writes the owner's word into `state/values-here.json`, the daemon
connects again without `valuesApart`, and the values come as to any other computer, after a yes and the hour.

Such a computer still sends its own files (§4.5), as it did before.

### 10.5 Writing on a computer

A computer asks `GET /v1/values/mine` as a machine does (§6.1): after each `welcome` and `values.changed`. The answer has
the files whose copy is sealed for its key, while it has a yes and nothing waits; `yeses`, `ended`, `asks` and `waiting` are
empty. It checks the place, the version and the seal as §6.1 says. The yes it need not check: the bytes open with its own
key, and it is the owner's computer.

The owner's file is his. So a computer adds and never replaces:

- **No file there:** it writes the text whole, with mode 0600. It creates no folder.
- **A file there:** it adds only the names that the file lacks (below), at its end and in their order, each as the text has
  it, under one comment line that says where they are from (`# From MacBook-Pro (Lunafold)`), and keeps the file's mode. A
  name that stands there empty is there. A value that differs stays as it is: the terminal names it (`lunafold back`,
  `lunafold values bring`), and the page, the log and the events never do.
- **Never written:** a file that git tracks (§4.1), a link, a file with another hard link, one larger than twice
  `valueFileMaxBytes`, and one that ends inside a quote, where a line at the end would become part of a value. The terminal
  names it with the reason. A copy that itself ends inside a quote is added to no file and replaces none, and the next one is
  tried again.
- **All of it came from other computers, and nobody changed it here:** then nothing in it is the owner's of this computer. It
  is the one text that is replaced: by the file of the next project at that place, and by a copy of a later edit. That edit
  gets the names at its end that only the replaced text had, but for those that were taken out where the edit was made. So no
  value is lost with the computer that it came from.
- **It waits** until the file sync has brought the project's folder, and of a repository its `.git`, which says whether git
  tracks the file. It does not wait for the `.git` of a worktree, which can name a path of another computer and then never
  comes (state.md §12). A file that changed within `valuesLookIntervalMs` waits for a later look, unless all of it came from
  other computers. That is no error: `lunafold values bring` ends well, and says that this project is on the way.
- It writes to a temp file beside it and renames that, through a folder that follows no link on the way, and only when the
  file is still the one that it read. Where two projects name one path, the longer `root` counts.

**Its own write is no edit.** The computer remembers a text that it wrote whole with the `edited` of the copy. One that it
added to has a time before the copy's, or that of its own file when that is later (§4.4). So what was merged here never wins
over the file that it came from, and an edit of the owner does. What it brings to others is as new as its newest part: for that
the computer names the time just before the copy's, or that of its own file when that is later, and the router takes no earlier
one for the file afterwards.

**What it says when a file is done** (`POST /v1/values/mine/have`), also of one that it left as it was: the version, the names
in the file now with those of the copy that were to come (one that stands there empty is there), and when it got that text
(`edited`). A text with the `edited` of the copy is exactly that copy's. Without names the file stays as it is there, or is
gone, and nothing more comes for it. That holds until the file gets another text there, also when the computer sends the
names and the text that it has to the others (§4.2). The names that the router had of it stay, since nobody took one out:
that a file is gone the computer says by itself (§4.4). The router notes it and deletes the copy.
The computer also names there, without a version, each environment file of its own of which another one sent the names. When
the router sees by such a word that another computer still has something for this one, it tells the others (§4.3).

**What a file lacks.** The router notes of each computer that has a file: since when (`at`, which no edit there moves), the
latest `edited` of the copies that it took or compared its own file with, the names in the file, and the names that were in it
before. The last ones were taken out there, and do not come back there. A computer that joined anew is another one: nothing
counts as taken out of its files before that (D-1529). The names that a text replaced whole had, and that the
new text has not, were taken out by nobody. A computer lacks each name that another computer's file has now and that its own
never had, but for those that were taken out on the computer of the latest edit (`ValuesOn.lacks`; of a file with
`valueNamesMax` names nobody knows it). One whose file stays as it is lacks nothing, and has `asIs`: names that it does not have
were not taken out there. A copy brings something to a computer that has the file

- when that computer compared its own file with none yet; or
- when the text is from before it got the file (`edited` of the copy is not after `at`), and has a name that the computer
  lacks or is more than `valuesLookIntervalMs` later than what it took last; or
- when it takes the place of a copy from the same sender that still waits. What waits is as the file that it is of.

So what the owner changes or adds on one computer after another one got the file stays there in this version, and the page
says so (`later`, §10.6). Four things follow from what the router can know:

- When a file is merged before the router has heard of the one that is here, all names of the copy come.
- Of a name that only older files have, the value of the one that is sent first comes.
- A file that is deleted stays deleted: it is never brought twice. When the owner makes a new one there, the names of the
  former one count as taken out.
- The router keeps the names in a file for each computer, not only those of the latest edit (§1).

**A project that went elsewhere.** No environment file moves along (§1), so one can still lie at the old place. `mine` lists
it under `ended`. The computer remembers the SHA-256 of what lies there, says that it knows (`ended` of the same request),
and never sends that text as a file of the project that comes there next. It deletes nothing: the terminal names the file.

`~/.lunafold/state/values-here.json` (0600) has the versions taken, the names left as they were by file, hashes of the texts
that came, and the owner's word of §10.4. It holds names, never a value, and nothing of it leaves the computer.

### 10.6 What the owner sees

`ValuesView.computers` lists each of the owner's computers that said `hello`. `ValuesComputer` counts projects, not files. A
project counts when the router knows at least one name of a value in it, or a file that stays on its computer (`left`,
§4.1). It is `here` when this computer has each of its files and lacks nothing of them (§10.5). Each other project is in
`waits` once, with the first of these reasons that fits one of its files, and `by`, a computer that has what is missing: the
one with the latest edit where it is one of them. `name` is there for one that was removed, since no list of devices has it.

- `gone`: all computers that had the file were removed;
- `old`: no computer that has it knows this section (no capability `values`);
- `off`: no computer that has it is on now;
- `coming`: one of them is on, or a copy for this computer is there already;
- `later`: a name came into a file there after this computer got its own (§10.5);
- `left`: a file stays on the computer `by`, for example since git tracks it.

No copy ends the last two in this version.

The page and the terminal say it with these words, and only when the owner has more than one computer:

| When | Words | What he can press |
|---|---|---|
| all are here | `12 of 12 projects have their values` | |
| some are on the way | `9 of 12 projects have their values. 3 are on the way.` | |
| `off` | `3 wait for MacBook-Pro to be on` | |
| `old` | `3 wait for MacBook-Pro to update` | |
| `gone` | `Only MacBook-Pro had the values of 1 project.` | |
| `later` | `1 has a newer value on MacBook-Pro` | |
| `left` | `1 has a file that stays on MacBook-Pro`. The terminal names the files and why, and for one that git has the command: `git checkout -- .env` | |
| `heldUntil` | `Values come at 11:02. This place is new to your computers.` and `To bring them now, run on another of your computers:` `lunafold values allow MacBook-Air` | `Stop`, `Remove this computer` |
| no yes, or `refusedBy` | `3 projects have values on your other computers.` | `Bring them` |
| `managed` | `Managed by a company, so values stay away. To bring them, run there:` `lunafold values bring` | |
| `shared` | `Another person has admin rights here, so values stay away. To bring them, run there:` `lunafold values bring` | |
| `openable` | `3 can come with Face ID` | `Bring them` |

One project reads `1 of 1 project has its values`, `1 is on the way` and `1 waits for MacBook-Pro to be on`. The lines about the
hour, a yes, a company or another person's rights stand only while something can still come: for `coming`, `off`, `old` or
`openable`.

### 10.7 What it costs the hub

A computer that joins 40 projects with two environment files each writes about 80 rows for the copies and 80 for what it has,
and deletes the copies again: some 240 of the 100,000 rows that a free account may write in a day. It makes about 170
requests. Each edit of a file costs one row more, also with one computer, and a day without an edit costs none. An
owner's key costs 80 rows once, and then one for each change of a file. A computer writes one row a day for each place that
it is at.

## 11. The owner's key

A passkey can open copies of the values when none of the owner's computers is on, or none is left. Each computer seals a
copy of each file for a key that only that passkey opens.

### 11.1 The switch

`ownerKeysMax` is 0: the router then answers no `ownerKey`, lists no `ownerKeys`, and nothing of this section happens
anywhere. No other part reads the number. It becomes 4 only after a passkey was tried on the owner's own devices: the same
passkey can give another `prf` output on another device (D-895), and then a key that was made on one does not open on the
other. The app has a page for that trial, `#/passkey-check`, which nothing links to: it asks the passkey twice, compares
what came, wraps and opens a sample, shows 8 characters of a hash to compare on a
second device, and sends nothing.

### 11.2 Making one

Each passkey has a key of its own, a pair of the form of §2.1. It is made at a Face ID that the owner gives anyway: a
step-up, a yes to modes (auth.md §4.5), a yes to values (§5.2) or a join (auth.md §4.7). It is never a question of its own.

1. The page asks for the options. When the asked passkey has no key and there is room, the answer has
   `ownerKey: {do: "offer"}`.
2. The page makes a pair and asks for the options once more, with its public half as `ownerKey`. The router makes `mix`, 32
   random bytes, and answers `{do: "keep", mix}`. The statement's `nonce` is now the SHA-256 of `ownerKeyText(sealKey,
   mix)`: `lunafold/owner-key/v1`, the key and the mix, joined by NUL bytes. So the signature names the key, and every older
   reader still reads the statement. A step-up has no statement otherwise; here it gets an `OwnerKeyStatement`, a kind of
   its own, which says yes to nothing.
3. The page checks that the nonce is that hash and that the challenge is the hash of the statement. Then it asks the
   passkey, with the bytes of `mix` as `prf.eval.first`. HKDF-SHA256 of the output (no salt, `info` =
   `lunafold/owner-key/v1`) gives an AES-256-GCM key, and with it the page wraps the private half (PKCS #8): 12 random bytes,
   then the ciphertext with its tag. It opens the result once to see that it works.
4. `LoginVerifyRequest.ownerKey.wrapped` takes it to the router, which keeps the public half, `mix`, the wrapped half and the
   signed statement. Without it, for example since the passkey gave no `prf`, the router keeps no key and the yes counts all
   the same. The page then offers none again in this session.

The output of `prf`, `clientExtensionResults` and the open private half never leave the page and are never stored. While the
switch is on, a new passkey is asked for `prf` at its registration too: some give it later only when they were asked then.

### 11.3 What a computer seals for it

`ValuesView.ownerKeys` lists each key with its proof. A computer seals for one when the statement passes the check of §5.5,
as one of the four kinds, with a passkey that this computer keeps, and its nonce is the hash of `ownerKeyText`
(`OwnerKey.Named`). It then pins the key in `seal-keys.json`: the first one that it checked for a passkey counts for good,
and another one for the same passkey gets nothing. For a passkey that it does not know it seals nothing.

The copies have `to` = the passkey's id. They follow every change of a file, as those of a machine do (§4.4).

### 11.4 Opening it

Only for a computer that is in, has a yes, does not wait (§10.3) and is not `apart` (§10.4). The computers that are on come
first: while one that has the files is on, the page waits `ownerKeyAfterMs`, and it offers `Bring them` only for what is then
missing (`openable`).

1. The page asks for a step-up with `openOwnerKey: true`. The router asks the oldest passkey that has a key, and answers
   `{do: "open", mix, sealKey, wrapped}`. A join and a yes for a computer answer the same when the asked passkey has a key,
   so its one Face ID is enough.
2. The page opens the private half with the `prf` output. When that fails, it says `This passkey can't open them here. They
   come when MacBook-Pro is on.` and keeps nothing.
3. `GET /v1/values/owner/copies` lists the owner's copies of files that the computer does not have, at most
   `valueCopiesPerRequestMax`. It needs a step-up that is fresh and was made with that passkey. The page checks the
   computer's yes: the key that it names must be `sealKey` of the answer. It opens each copy, seals it for the computer
   with the version `next`, and sends it with `POST /v1/values/owner/copies`. It asks again until none is left.
4. The computer takes them as it takes any copy (§10.5).

### 11.5 Passkeys that come and go

- **A second passkey** gets its own key at its own first Face ID. A computer that joined before that passkey came does not
  know it and seals nothing for it.
- **A deleted passkey** takes its key and its copies along. A key that does not open any more ends in this way too: delete
  the passkey and make a new one.
- **A recovery** (auth.md §6) deletes all owner's keys and their copies, since the passkeys are gone. The values are still
  on the computers. A new key comes with the next Face ID, and computers seal for it once they know the new passkey.
- **When every passkey and every computer is lost**, the values are lost. Nobody can open the copies, the hub neither.

### 11.6 What a hub that somebody took over could do

It serves the page, so it can serve another one. With **one touch** of the owner's passkey on such a page it gets a yes for a
computer of its own, or the `prf` output of that passkey, and with either one every value of every project. It never gets
one without a touch: computers check each signature with passkeys and keys that they keep. It can also leave out the hour
(§10.3), say that a computer is not `apart`, bring back a yes after Stop, and put values of its own into a computer's
missing files; the files that sync it can change already (auth.md §4.5). Without §10 one touch gave it one project at a
time (§8). That is the price of one Face ID for all of them.

**Somebody with the owner's phone and its code** needs no other hub. One touch opens the owner's copies of every file that
one of the owner's computers does not have, in his own browser and without an hour. Nothing here stops that yet, so it has
to be settled before the switch goes on (§11.1).

## 12. With the list of machines

**State: built.** In a workspace with a list of machines it counts before sections 1 to 11. trust.md says who is
believed; this section says what follows for the values. Decision D-1231.

### 12.1 What becomes of each section

| Section | Then |
|---|---|
| §2 the seal | stays. `to` can also be `recovery`. Who sealed it is signed (§12.2) |
| §3.1 a machine's key | stays. The public half stands in the list as `seal`; `hello.sealKey` and `Device.sealKey` are not read any more |
| §3.2, §3.3 another key, pins | go, with `seal-keys.json`, `lunafold values trust` and `lunafold runner seal-key`. A machine with another key is a new machine |
| §4.1, §4.4, §4.5 | stay. "The machine's key" is the one in the newest list that this computer took |
| §4.2 sending | the copies have the shape of §12.2. The router answers `no_key` when its newest list does not name `to`, or gives it no values of that project |
| §4.6 forgetting | the copies for `recovery` stay. Only `lunafold values forget` drops them too, with `recovery=1` in `DELETE /v1/values/files`, which counts from a computer alone. The version of every copy stays, also of one that nobody fetched |
| §5 the yes, its routes and its card | goes. The yes is `values` of the machine in the list, given on the page of trust.md §13 |
| §6.1 asking | `files` as today. A server reads no `yeses` and no `ended`. `asks` and `waiting` only tell it that a project has values that it lacks: whether it waits for a copy or the owner is asked, its own list says. It puts no question on the hub's page: a session begins without them, and the chat names the command that gives them. A job that lacks values says so in its signed report (`waits`: `env`, jobs.md §15), and the computers make the question of that (trust.md §12) |
| §6.2, §6.3, §6.5, §6.7, §6.8 | stay |
| §6.4 when a machine may no longer have them | §12.5 |
| §6.6 the computer's values again | goes: the page only shows, and a runner reads no `again` |
| §9 | goes: nobody has an older version |
| §10.1, §10.2 a computer's key and yes | go. A computer of the list has `values` `{"all":true}` |
| §10.3 the hour | goes. It was there against somebody with the owner's phone, and a phone lets nobody in any more |
| §10.4 a computer that somebody else manages | §12.4 |
| §10.5, §10.6 | stay, without `yes`, `heldUntil`, `apart`, `refusedBy` and `openable`. The page only shows |
| §11 the owner's key | goes: the recovery code opens the values when no computer is on (§12.3) |

### 12.2 A copy

```ts
type ValuesText = {                       // the text of a Signed: purpose "values", with: "day", by a computer
  to: Id | "recovery"; spaceId: Id; root: string; name: string
  version: number; edited: Ms             // below; §4.4
  out?: string[]                          // names that the file had there and that were taken out: only these leave it
  found?: true                            // the computer found this text and saw no edit of it (below)
  was?: Id                                // a computer that is gone sealed it (§12.6)
  sealed: B64
}
type SealedCopy = { signed: Signed; replaces: number }         // in PutValuesFileRequest.copies
type MyValuesCopy = { signed: Signed }                         // GET /v1/values/mine/copy
```

```json
{"replaces":1798500000000,"signed":{"format":1,"key":0,"by":"dev_…","list":8,"chain":"9b1f0c2d3e4a5b6c","with":"day","sig":"…",
 "text":"{\"to\":\"dev_…\",\"spaceId\":\"spc_…\",\"root\":\"work/api\",\"name\":\".env\",\"version\":1798600000000,\"edited\":1798600000000,\"sealed\":\"…\"}"}}
```

**For whom a computer seals:** for each other machine of its newest list whose `values` have the
project (trust.md §3.1), and for `recovery`, with `recovery.seal` of the list. The copy for `recovery` goes in the same request as the first one for a machine, or alone. So
the values of every project come back with the code, also when nobody else has them. A project that stays on one computer
(keep-here.md) is sealed for nobody, as today.

**`version` is made like a stamp** (state.md §18.1): the larger of the computer's clock in ms and the highest one that it
knows itself, from a copy that checked out, + 1. `replaces` is the router's number and only orders the storing. So a
router cannot make a computer use up the numbers, and one that lost its storage takes the next copy. `edited` is the time
of this computer's own clock. The clock counts for at most `stampClockMaxMs`, and **a number more than `trustClockSlackMs` ahead of a
machine's clock counts there only while the computer that signed it is on the list.** The machine keeps it beside the highest other one,
which counts again after that: so a computer that was removed leaves no file behind that nobody can send any more. The router counts its
own number so too.

**`found`:** a computer that meets a text for the first time only knows the time that the disk says, and a router can have kept a newer
text from it. So the reader takes a text that was found only when its `edited` is not later than the version of the copy that is there
from another computer: a later one says nothing, since it may be from a clone or a copied folder. An edit that the computer saw has no
`found`. What the reader keeps as `edited` is never later than its own clock at that moment.

**A file without one name that has a value is no text.** A stub, a comment or an empty file is not sealed for anybody, takes the place of
no copy, and is no word that the names are gone.

**What a reader checks,** in this order. What fails is left alone, named with its place in the log and never with a
value, and the other files go on.

1. `by` is a computer of its newest list, and the signature is good. An unknown `by`, a higher `list` or another one of the
   same number: it gets the lists first, and not before every look.
2. `to` is itself; `spaceId`, `root` and `name` are the ones that it asked for, and are a space, a path and an
   environment file.
3. On a server its own `values` in the list have the project.
4. `version` is above the highest that it took for this file (§6.1). It keeps that number for good, also when the project
   went (`ended` says only that nothing is to be sent). A server that has a text of another computer of the list also takes none whose
   `edited` is earlier, and none that was only found, as above.
5. The seal opens with the context of §2.2, all of it taken from this text.

`edited` counts from the text, never from the router's answer. What the router says beside it (`mine`, names, times,
`now`, `lacks`) orders the asking and is shown, no more.

**What `lunafold status` says of a copy that was not used:** that no computer of the list signed it, or, when it is good by the last list
that names its computer, `shop/.env was sent by MacBook-Pro, which you removed, so it was not used.` with the way to it. It names a file only
when it has one there or a computer signed its place. While the router gives no lists at all it says nothing: nobody can tell then.

### 12.3 Opened with the recovery code

`GET /v1/values/recovery?after=<cursor>` for a computer's token: `{"copies":[Signed],"next"?:string}`, at most
`valueCopiesPerRequestMax`. There is one copy for each file. The computer that came in with the code (trust.md §16.1)
does this while it still has the key:

1. it checks each copy as in §12.2, 1, 2 (`to` is `recovery`) and 5. A copy of a computer that a list names as lost (trust.md §16.1)
   counts too, and this computer signs it again with `was`, as in §12.6, so that a second recovery finds it. One of a computer that was
   removed before counts for nothing, and the line names that computer;
2. it seals the text for its own key at once and keeps that in `state/values/recovered/` (0600);
3. when all are through it forgets the code. Each file is written once its project's folder is there, and only then the kept one goes.

**The code replaces no file that is there.** Into one that is there it adds the names that the file lacks (§10.5). When a value differs,
the whole text is written beside it as `.env.from-MacBook-Pro`, with the name of its computer. A copy with `was` changes nothing in a file
that is there, and always lies beside it. Such a file is an environment file for every computer, by its name: it goes to no machine, only to
the copy for `recovery`. Lunafold never deletes it. `lunafold status` names it until the file has all that is in it, or it is gone.

**There is one copy of each file for the code: the one of the last edit.** When two computers have two texts of one file, the code opens one.
So while a text that the code opened is not on this disk yet, this computer seals nothing of that file for `recovery`.

The terminal says `The .env values of 12 projects came back.` when all of them are on the disk, else `Your code opened the .env values of 12
projects.` and what they wait for. It says for each file that failed its place and why, and only how many no computer of the list signed:
their places are words of the router. It names how old the newest edit is: a router in the wrong hands can hand out an older copy, and nobody could tell a new
computer. A cut before 3 loses nothing: the copies are still at the router, and the next `lunafold yes --code` goes on.

### 12.4 A computer that somebody else manages

It finds that out as in §10.4 and says it in `join-ready` as `apart`. The other computer's page then says
`It is managed by a company, so it gets no .env values.` or
`Another person has admin rights on it, so it gets no .env values.`, and the list gives it `values` `{"only":[]}`.
`lunafold values bring` there opens the question
`Others can read what is on this computer. Bring your .env values all the same?`; the yes is a list with `{"all":true}`. A
computer that finds it out later takes no more values from then on and says so. The list stays as it is, its files too,
and after a `bring` it takes them again. The list gives them already then, so the yes is that of `here`, kind `bring-values` (trust.md §5.1 and §13.6),
with a finger or a password as every other one: a click is no yes, since an agent can click. The command asks and nobody checks. It stops an
agent that uses `lunafold`, and no program that writes `state/values-here.json` itself.

### 12.5 A server that may have values, and one that may no longer

- **To give them:** the question of trust.md §13.6, from a job that waits for them or from `lunafold values allow <server> [<project>]`. The
  yes is a list. The job begins by itself when the server has the values.
- **The question comes only for a start that this computer signed,** and names the project of that start. A server that
  asks for a project by itself is not heard: only `lunafold values allow` gives it that one.
- **To take them back:** `lunafold values take-back <server> [<project>]`, a yes like any other (trust.md §13.6).
- **After a join with the recovery code** no server has a right any more (trust.md §16.1): the router could have shown a list from
  before a take-back. Each server then takes the given values out, as below, and its next job that needs them asks once more.
- **A right is for a place.** Whatever lies there later is covered too, until it is taken back; the question says the place. A
  project that moved is asked for anew at its new place, by the next job there. No list changes by itself. The copy for
  `recovery` of the old place stays, so its text is there twice.

**When its newest signed list does not give a server the project any more, or does not name the server,** it does what §6.4 says for a yes
that was taken back: the given values leave the file, its own ones stay. A copied server that is added again is a new machine whose `values`
are empty, so the same rule covers it.

**Nothing else takes a value out:** no `401`, no `4401`, no `device.copied`, no `ended`, no missing file in `mine`, no
answer without lists. Which folder a space has on a server is still the router's word (machine.md §1.3). When it names another one, the
values go into the new folder once the project is there, and the file in the old one stays as it is. The record names both, so a take-back
or a removal takes them out of both.

A project that stays private (keep-here.md) gets nothing new on a server. A take-back takes its values out there too.

**A start waits for no copy of a computer that was removed.** It ends with `They were sent by MacBook-Pro, which you removed.` and the way to
them: another computer that has the file, or `lunafold yes --code`.

### 12.6 A computer that is removed, and a new code

- What a removed computer signed counts for nothing any more. Every other computer that has the file seals it again for the machines, by
  §4.4.
- **A file that only the removed one had:** its copy for `recovery` would be lost. So the computer that signs the
  removal checks its signature by the list before the removal (§12.2, 1 and 2), and signs each good one again as it is, the same
  `sealed` and the same `version`, with `was`. One that does not check out stays as it is at the router and is named: everybody can
  seal for `recovery`, so without that check a router could have its own text signed. It cannot read what it signs.
  Whoever opens it later is told `Some are from My PC, which you removed on December 30.`
- **It can be the only copy of a later edit.** `GET /v1/values` says `was` of such a copy. Another computer puts its own text over it only
  when it knows that one: at a look before, its own text was of the same edit, with every value, or the person opened it here with the code. Else it
  leaves the copy, and `lunafold status` says `MacBook-Pro, which you removed, had another shop/.env than this computer. To bring it:
  lunafold yes --code`. The removal ends with the same words.
- **The same holds for a computer's own copy with a version that its record does not know,** as after a backup of last month was put back
  with Lunafold's own files: the later text can be at the router alone. Status says `This computer sent another shop/.env before than the
  one here. To bring it: lunafold yes --code`. An answer that got lost looks the same only when the file was changed before the next look.
- When the copies could not be signed again, the question of the removal says that the code does not bring them back after the yes.
- **After a new recovery code** the copies for the old one stay until the same file has one for the new one (trust.md
  §16.3).

### 12.7 What this stops, and what it does not

The rows of §8 about a router that somebody took over change so. It can no longer get a key into the place of a machine,
get a yes with a touch that was meant for something else, write a line into a `.env` file, or have a server drop its
values. It still sees names of values, places, times and rough sizes, can hold a copy back, and can hand an old copy to
a computer that is new. While it hides the list of a removal from a computer, that one still seals new values for the machine that was
removed (trust.md §8).

A program that runs as the owner on his computer reads the files there directly and can sign copies with the day key, so
it can change the `.env` values of a server that may have them. It cannot give values to a machine that has no right to
them. Whoever has the recovery code and the Cloudflare account reads all values.
