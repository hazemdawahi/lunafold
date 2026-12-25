# Environment values: a project's `.env` files, sealed for the machines the owner allows

Implemented by: A3 (finding, sealing, opening, writing), B1 (router: §4, §5), B2 (the browser's half of the seal:
§2). Shapes: `contracts/schema/values.json`; TypeScript `contracts/ts/src/values.ts`; Go
`app/internal/contract/seal.go` and `values.go`. Sources: RFC 9180 (HPKE), WebAuthn Level 3, DECISIONS.md D-535 to
D-549 and D-780 to D-787.

No environment file reaches a machine through the file sync (state.md §10.3). This file defines the one way that it
does: a computer seals each file for that machine's key, the router keeps bytes it cannot read, one yes of the owner
hands them over, and only that machine opens them.

**What the owner sees.** His computers send by themselves (§4.5). The first time a session starts in a project on a
machine, the card that asks for the trust of the folder names the project's values too (§5.6). One tap with his passkey
gives both, and the values are in the project's own files before the agent starts (§6.5). The machine's page lists what
it may have and takes it back. A project without environment files asks nothing.

## 1. Words

- **Environment file**: `.env`, `.env.<anything>` except `.env.example`, `.env.sample` and `.env.template`, and
  `.dev.vars`, in any folder of a project (`isValuesFile`). The case counts: `.ENV` is none. The three example names
  count in any case (`.env.Example` is none either), since a space that does not tell cases apart syncs them.
- **Project**: named by its folder, `spaceId` and `root` (the path there, `""` for the space's own folder). The
  project of a folder is the closest folder at or above it, inside the space, that has a `.git`; without one, the
  folder itself. `name` is the file's path in the project. Both are spelled as the computer's disk spells them, in the
  form of state.md §5. The place is the name, never the project's id (state.md §17.2): a device that writes in the
  space could move an id to another folder. It cannot move the file: a device applies a move from elsewhere as a delete
  and a create (state.md §6), and what never syncs stays in its folder. A change to that rule would break this one. So a
  project that moves leaves its values behind, and they end there (§5.4); at its new place they are sent again.
- **Copy**: one environment file, whole, sealed for one machine, with a version.
- **Yes**: a statement that the owner's passkey signed (§5). It lets a machine have the copies of a project.

| | Names of values, paths, times | The values |
|---|---|---|
| A computer that has the file | yes | yes |
| The router, its storage, its logs, its operator | yes | no; only the length, in steps of `sealPadBytes` |
| The web page | yes | no |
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
| 4 | `to` | the device id of the machine |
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
nothing. A `hello` without a key changes nothing at the router. A laptop has no seal key in this version.

### 3.2 Another key

A machine whose disk is new makes a new key at its next start. When a `hello` brings another key than the stored one,
the router stores it, drops the bytes of that machine's copies (`sealKey: null`, the version stays), raises
`security_event {event: "seal_key_changed", deviceId}` and sends `values.changed` to the laptops. A machine's first
key is only stored and sent on. A yes for that one machine no longer covers it (§5.3). A key that somebody swapped
looks the same as a new disk, so nothing follows it silently (§3.3). Two machines never share a key: a `hello` with the
key of another machine that is not removed counts as one without a key.

### 3.3 The keys a computer seals for

The router names a key for each machine, and a router that somebody took over could name its own. A computer seals only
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
"deviceId", "name", "at" }], "removed"?: [deviceId] }`, one key per device and one device per key; a new pin replaces the
old ones, and pins of another deployment do not count.

### 3.4 When a key is lost or leaks, or its machine goes

| What happened | What follows |
|---|---|
| A machine lost its disk | A new key (§3.2). A computer that trusts it seals again, and a yes for that machine is given again. |
| A server runs on a copy of another one's disk | It starts with that one's key and values. Before it joins as a server of its own (machine.md §1.4), both go (§6.4), and it makes its own key: a computer and a yes take it for a new machine. |
| A machine's private key leaked | Whoever has it opens every copy for that machine that he recorded, old ones too (RFC 9180 §9.7.4). A new key helps from then on; the secrets themselves must be changed where they were made. |
| A machine was removed | §6.4. Its copies and the yeses that name only it are deleted. |
| The computer with the files is gone | The copies stay, and the machines keep their files. Another computer that has the files goes on (§4.4). No computer gets values back in this version. The names that it was the last to send stay after its removal: they are all that is left of a file that only it had, and a session goes on saying that values are missing (§6.5). A computer that has the file takes them over, also the same one after it joined again as a new device (auth.md §4.7). |

## 4. Names and copies

### 4.1 Finding the files (a computer)

A computer looks through one project's folder, at most `valueScanEntriesMax` files and folders; past that it stops and
says so.

- It does not enter a folder that the file sync leaves out (state.md §10.1 to §10.3, with the rule files as they stand
  on the disk), since no machine has it; nor `.git`, a symlinked folder, or a folder with a `.git` of its own: that is
  another project. Upper folders come first. When the project's own folder is left out, or a rule file cannot be read,
  the command says so and sends nothing.
- It takes the regular files that are environment files (§1). A `.lunafoldignore` that names a file leaves it out. A
  `.gitignore` does not: it names these files in nearly every project.
- It leaves out, and names with the reason: a file that git tracks (`tracked`), one above `valueFileMaxBytes`
  (`too_large`), one with a NUL byte (`not_text`), a symlink (`link`), one that cannot be read (`unreadable`), and
  those past `valueFilesPerProjectMax` (`too_many`).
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
another machine. The router, in one transaction:

1. checks the shapes: the space exists (`404 not_found`); `root` and `name` are paths (`400 invalid_path`); `name` is
   an environment file, the names are names and at most `valueNamesMax`, the copies are at most
   `valueCopiesPerRequestMax`, `sealed` has the form of §2.1 and is no longer than `valueFileMaxBytes` makes it, and no
   machine is named twice (`422 invalid_request`). An `edited` (§4.4) that is ahead of the router's clock counts as now;
2. answers `413 too_large {limitName: "valueFilesMax"}` for a new file past that limit, and stores nothing;
3. for each copy, in order: `no_key` when `to` is unknown, removed or no machine, or `sealKey` is not its
   `Device.sealKey`; `stored` when `replaces` is the version held (0: none) and `version` is above it; `stored` too,
   with nothing changed, when it is the copy held already (a repeated request); else `stale`. The answer's `version`
   is what the router holds now;
4. takes the names, with `by` and `at`, when the request has no copies or one was stored that was not held already,
   unless it holds names of another computer, that was not removed, from a later edit. It keeps them sorted, each once,
   and `edited` with the names and with each stored copy.

The version is a counter, not a time, and never goes back, also not when the bytes were dropped (§3.2, §5.4). It can
skip numbers (§4.4).

### 4.3 Routes and message

| Route | Auth | Request | Response |
|---|---|---|---|
| `GET /v1/values` | owner, laptop | | `ValuesView`: every file with its names and copies, never bytes, and the yeses |
| `PUT /v1/values/files` | laptop | `PutValuesFileRequest` | `PutValuesFileResponse` (§4.2) |
| `GET /v1/values/mine` | machine | | `MyValuesResponse` (§6.1) |
| `GET /v1/values/mine/copy?spaceId&root&name` | machine | | `MyValuesCopy`; `404 not_found` when `mine` does not list the file |
| `POST /v1/values/yes/options` | web | `ValuesYesOptionsRequest` | `ValuesYesOptionsResponse` (§5.2) |
| `POST /v1/values/yes` | web | `LoginVerifyRequest` | `201 ValuesYes` (§5.2) |
| `DELETE /v1/values/yes/{yesId}` | owner | | `204` (§5.4) |
| `DELETE /v1/values/files?spaceId&root[&name]` | owner, laptop | | `204`, also when nothing is known there (§4.6) |
| `POST /v1/values/again` | owner | `ValuesAgainRequest` | `204` (§6.6); `404 not_found` when the machine or its project is not known |

`values.changed` (router to device, no fields, not acknowledged) says "ask again". It goes to a machine when a copy
for it was stored, a yes that covers it was given or taken back, or a project moved whose files it was given (§5.4),
its files were forgotten (§4.6) or the owner asked for the computer's values again (§6.6), and to every laptop when a
machine has a first or another key, a yes was given, a device was removed (§4.4) or a folder became a project (state.md
§17.1), since a computer looks only at projects. A lost one costs nothing: a machine asks after every `welcome` too.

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
file, has older names from this computer, or has those of a computer that was removed. A file that this computer sent,
and that is gone or left out (§4.1) in a project that it looked through, goes once with `names: []`: it counts for no
question and no wait any more (§6.1). It deletes nothing on a machine: only the owner takes values back, and of a
folder that moved the router hears from the file sync (§5.4).

A file that was once sent under a project inside another one is never sent under the project around it: a machine that
writes in the space could delete the inner `.git` and so make its values part of the outer project. Once sent means:
from this computer (`state/values.json`), or listed under that project in `GET /v1/values` by any computer. A project
that the owner merged into the one around it is let go with `values forget` (§4.6).

### 4.5 A computer sends by itself

The daemon looks at every project of `GET /v1/projects` that is `present` and on this computer's disk, however long ago
it was used: after a `welcome`, after `values.changed`, when a file changed, and when `seal-keys.json` did. For a changed
file it asks the disk every `valuesLookIntervalMs` for the size and time of each environment file it knows, and for the
time of the folders that hold one, of the projects' own folders and of the folders around these. A folder there with a
`.git` that the router does not list yet counts as a project. It reads nothing else, and asks the router nothing. A folder
whose time changed is looked through for a new environment file only when it lists one by name.

- A file goes out when it has stood unchanged for `valuesLookIntervalMs`, by its own time, or since it was first seen when
  that time is ahead of the clock, and it is not empty: a program that writes one empties it first. When it was replaced
  while it was read, it waits for the next look. A file that was written anew with the same text is no reason to look.
- Before a session leaves this computer (handoff.md §2.1, R4) it looks once without that wait, within the time of the flush:
  the agent on the other machine starts with the newest text.
- One look asks the router once for the projects, once for `GET /v1/values` and once for the devices, for all projects
  together, and sends then what §4.4 says. When no file and nothing at the router changed, nothing is sent.
- Where no machine's key is known, the names go alone, once. So the router can say which project has values (§6.1).
- `values send` and the daemon can run at the same time: both hold a lock (`state/values.lock`) from before a file is read
  until `state/values.json` is saved.
- What failed and can work later is tried again after a pause of one look, which doubles each time, and at once after the
  next `welcome`; it is no notice. So is a file or a rule file that could not be read: another program can keep it to
  itself for a while on Windows (state.md §8.1).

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
| `deviceId` | the machine, or null for every machine, also one that is added later |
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
   `values.changed` (§4.3) and answers with the `ValuesYes`. No `security_event`: `GET /v1/values` lists it.

### 5.3 What it covers

A yes covers project P on machine M with seal key K when `project` is null or is P (the same space and the same
`root`; a folder below is another project), and `deviceId` is null, or is M and `keys` holds M with K
(`valuesYesCovers`). So:

- it covers files and values that are added to the project later: the owner allowed the project, not a list;
- a yes for one machine ends by itself when the machine has another key;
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
  place is stored, and sends that machine `values.changed`.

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

## 6. On the machine

### 6.1 Asking (`GET /v1/values/mine`)

The runner asks after every `welcome` and every `values.changed`, and looks at its files after the answer, so that it
writes nothing once more that has ended. The router answers with the files whose copy is sealed for the machine's
present key and covered by a yes, each with its version, those yeses, and `ended` (§5.4). Two optional fields say what is
missing; both are absent from an older router, and empty for a machine without a key:

- `asks`: `[{spaceId, root, files, names}]`, the projects of which the router knows at least one name of a value and
  which the owner has not decided for this machine: no yes covers it, or only one that vouches for no key of this machine
  (§3.3: it does not name the present one, or it is for every project) while no file of the project has a copy for that
  key. `files` counts the files with a name, `names` their names. Numbers and places, never a name of a value.
- `waiting`: `[{spaceId, root, files, soon}]`, the other projects that a yes covers and that have files without a copy for
  the machine's present key: `files` counts those that have a name. `soon` says that the computer that sent the names of
  one of them can seal it now: it is `online` (stream.md §3), not asleep and not silent, or the router itself was away
  since it saw that computer last. When it is false nobody should wait.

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
the given values leave the file in the old folder, and the file in the new one gets them as soon as the project's
folder is there; the machine's own values go along when no file stands there yet.

`/data/state/values/<deploymentId>/<hex SHA-256 of spaceId NUL root NUL name>.json` (0600, root's) holds the highest
version taken for each device id that this machine had, the texts that may stand in the file (the one given last, and
each whose write was cut since), a new text before it is written, the file as it stood last, from which the own values are
read, and the space's folder it was written to. When the values are out (§6.4), only the versions stay, as long as the
machine's key lives: an old copy must not come back as a new one. A machine that lost these records takes every value
that differs from the new text for its own; deleting the file there gets the given ones.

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
in its projects. Each counts as the tools read it and as it stands in the file. Which count (`secretValues`):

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
| `lunafold values forget [folder]` | computer | §4.6; without a folder: the current one |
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
| Somebody took over the router | He cannot open the sealed bytes, but he runs the sessions: one on a server can print a file that the server has, and one on a computer that is awake every environment file there (auth.md §4.5). He cannot make a yes: every device checks the signature (§5.5). But he can have the next touch of the passkey, a sign-in for example, sign a text of his own, since a passkey prompt does not show it. With that he gets a yes that the owner did not mean and **a key of his own that computers seal for**, under the name of a machine without a pin or of one that he invents: then he reads the values of the one project that the text names. Each further project costs one more touch, and `lunafold doctor` names that machine (§3.3). A pin keeps his key out of the place of that one server; it does not stop an invented one. After the owner took a yes back, he can hand out that copy again and every later one, since computers go on sealing for a pinned machine without any yes (§4.5). He can put values of his own into a server's file, since the seal does not say who made it; he can already change the files that a session runs. He can hold copies back, or call a machine removed, which takes the given values out there. |
| A server is enrolled in an old one's place | The old one gets a plain `401`, so it keeps the values it has, and no removal reaches it any more. Remove the old server first: then it takes them out. |
| Whoever serves the page reads what is sealed for a browser | The page comes from the router, so one that somebody took over reads whatever a browser opens. Nothing is sealed for a browser in this version. |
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
