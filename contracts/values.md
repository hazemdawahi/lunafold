# Environment values: a project's `.env` files, sealed for the machines the owner allows

Implemented by: A3 (finding, sealing, opening, writing), B1 (router: §4, §5), B2 (the browser's half of the seal:
§2). Shapes: `contracts/schema/values.json`; TypeScript `contracts/ts/src/values.ts`; Go
`app/internal/contract/seal.go` and `values.go`. Sources: RFC 9180 (HPKE), WebAuthn Level 3, DECISIONS.md D-535 to
D-549.

No environment file reaches a machine through the file sync (state.md §10.3). This file defines the one way that it
does: a computer seals each file for that machine's key, the router keeps bytes it cannot read, one yes of the owner
hands them over, and only that machine opens them.

**Nothing here is offered to the owner yet.** A runner makes its key and asks for its files, and the answer is empty
until somebody ran `lunafold values send` on a computer and gave a yes. No card, no setup step and no part of the
daemon does either, and `lunafold --help` does not list the commands of §7.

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

The router names a key for each machine, and a router that somebody took over could name its own. So a computer seals
only for a key that the machine itself told it over the owner's own SSH: `lunafold values trust --ssh [user@]host`
runs `lunafold runner seal-key` in the server's container, finds the machine with that key in `GET /v1/devices`, and
pins the key. The `ssh` call is that of an install (machine.md §6), which gives the server nothing of the owner's to
use. A text that is no public key of §2.1 is not pinned.

Nothing that the router, or a page it serves, can write makes a key known, a signature of the owner's passkey
included: the router chooses the text that the passkey signs, and the prompt shows only the host. A yes names the keys
it was given for (§5.1), but it vouches for none.

For a machine whose key is not known, or is another one than the pinned one, nothing is sealed; the command names the
machine and says which of the two it is. A machine that the router lists as removed loses its pin at the next
`values send`.

The pins are in `~/.lunafold/seal-keys.json` (0600): `{ "version": 1, "deploymentId", "keys": [{ "sealKey",
"deviceId", "name", "at" }] }`, one key per device and one device per key; a new pin replaces the old ones, and pins
of another deployment do not count.

### 3.4 When a key is lost or leaks, or its machine goes

| What happened | What follows |
|---|---|
| A machine lost its disk | A new key (§3.2). A computer that trusts it seals again, and a yes for that machine is given again. |
| A server runs on a copy of another one's disk | It starts with that one's key and values. Before it joins as a server of its own (machine.md §1.4), both go (§6.4), and it makes its own key: a computer and a yes take it for a new machine. |
| A machine's private key leaked | Whoever has it opens every copy for that machine that he recorded, old ones too (RFC 9180 §9.7.4). A new key helps from then on; the secrets themselves must be changed where they were made. |
| A machine was removed | §6.4. Its copies and the yeses that name only it are deleted. |
| The computer with the files is gone | The copies stay, and the machines keep their files. Another computer that has the files goes on (§4.4). No computer gets values back in this version. |

## 4. Names and copies

### 4.1 Finding the files (a computer)

A computer looks through one project's folder, at most `valueScanEntriesMax` files and folders; past that it stops and
says so.

- It does not enter a folder that the file sync leaves out (state.md §10.1 to §10.3, with the rule files as they stand
  on the disk), since no machine has it; nor `.git`, a symlinked folder, or a folder with a `.git` of its own: that is
  another project. Upper folders come first. When the project's own folder is left out, the command says so and sends
  nothing.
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
   machine is named twice (`422 invalid_request`);
2. answers `413 too_large {limitName: "valueFilesMax"}` for a new file past that limit, and stores nothing;
3. for each copy, in order: `no_key` when `to` is unknown, removed or no machine, or `sealKey` is not its
   `Device.sealKey`; `stored` when `replaces` is the version held (0: none) and `version` is above it; `stored` too,
   with nothing changed, when it is the copy held already (a repeated request); else `stale`. The answer's `version`
   is what the router holds now;
4. takes the names, with `by` and `at`, when the request has no copies or one was stored that was not held already. It
   keeps them sorted, each once.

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

`values.changed` (router to device, no fields, not acknowledged) says "ask again". It goes to a machine when a copy
for it was stored, a yes that covers it was given or taken back, or a project moved whose files it was given (§5.4), and
to every laptop when a machine has a first or another key or a yes was given. A lost one costs nothing: a machine asks
after every `welcome` too.

### 4.4 When a computer seals again

Two computers can each have their own file for one project, since these files never sync. **The latest edit wins, and a
computer never overwrites what it has not seen.** For each file and machine a computer remembers the version it last
sent or saw, the machine's key then, and the SHA-256 of its own text at that time (`~/.lunafold/state/values.json`).
With what `GET /v1/values` says:

| The router holds | The computer |
|---|---|
| nothing for the machine's key | seals and sends |
| a copy this computer sent, and its record of it is lost | seals and sends |
| any other copy, and the file here is as remembered, or the computer looks at it for the first time | sends nothing; remembers the version and its text |
| any other copy, and the file here changed since | seals and sends the next version |

The next version is one above the router's, or above the last one that this computer sent or saw for the machine's
present key when that is higher: a router whose storage came back from an earlier time would else count up again
through versions that the machine has taken already, and the machine ignores those (§6.1). `replaces` names the
router's version, so a copy that this computer has not seen still answers `stale`.

After `stale` it asks again and decides again, once. Names go alone (`copies: []`) when the router has no record of the
file, or has older names from this computer. A file that is gone here deletes nothing, at the router or on a machine:
only the owner takes values back, and of a folder that moved the router hears from the file sync (§5.4).

A file that was once sent under a project inside another one is never sent under the project around it: a machine that
writes in the space could delete the inner `.git` and so make its values part of the outer project. Once sent means:
from this computer (`state/values.json`), or listed under that project in `GET /v1/values` by any computer.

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
- a yes for every machine hands over what is sealed, and a computer still seals only for keys it knows (§3.3).

Deleting the passkey that signed leaves its yeses. A recovery (auth.md §6) deletes them all and takes no value from a
machine; the owner says yes again. A passkey that the admin token of a recovery deletes takes the yeses along that it
signed, since the owner does not know it; that ends no file either.

### 5.4 Taking it back, and a project that moves

`DELETE /v1/values/yes/{yesId}` needs no passkey: it only takes away. A copy counts as given from the time its machine
fetched the bytes. What the yes covered and a machine was given ends, unless another yes covers it too: the router
lists it under `ended`, at every ask, until a yes covers it again. The sealed copies stay for that. Only this act and a
move end a file: a new key (§3.2), a recovery (§5.3) or a yes that is missing ends none, and a file in neither list
changes nothing on the machine. Nor does a file under `ended` that the machine has no record of.

**A project that moves away** ends at its old place. In the commit that moves a folder (state.md §17.2: which moves
count, and what one takes along) the router does this for the folder's place and every place below it:

- it drops the bytes of the copies (`sealKey: null`, the versions stay), the names, the yeses for exactly this place and
  their open ceremonies;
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

A device that checks a yes before it acts on it does so with the public keys of the owner's passkeys that it keeps from
its first contact (auth.md §4.5): `clientDataJSON` has type `webauthn.get`, the SHA-256 of the statement as its
challenge and an origin on the router's host; `authenticatorData` starts with the SHA-256 of that host and has the flags
UP and UV; the signature over `authenticatorData` and the SHA-256 of `clientDataJSON` verifies with the kept key of
`passkeyId`. It proves that the passkey signed the statement, not that the owner read it (§8), nor that he did not take
it back since. **No machine does this in this version**: it uses the keys that it keeps only for the yes to modes, and
takes the router's word that a yes for values was signed. The code has one place for the check.

## 6. On the machine

### 6.1 Asking (`GET /v1/values/mine`)

The runner asks after every `welcome` and every `values.changed`, and looks at its files after the answer, so that it
writes nothing once more that has ended. The router answers with the files whose copy is sealed for the machine's
present key and covered by a yes, each with its version, those yeses, and `ended` (§5.4). For each
file the runner looks for a yes in the answer that is in its one form, names this deployment, covers the file's project
for this device id and key, and passes the check of §5.5 where there is one. Without one it leaves the file alone, as
it does when `root` or `name` is no path (state.md §5), `name` is no environment file, or the space is not on this
machine: the router names the places, and anybody can seal bytes for a public key. It fetches (`mine/copy`) only a
version above the highest one it took for the file as this device, or that same one when its values are out (§6.4);
it logs an older one and leaves it. A machine that is added again has a new id, and its copies count from 1: that also
helps one that took a far too high version from a router that somebody took over. It opens the bytes with the context
of §2.2: the place it asked for and the version that came with them, for which the same rule holds. What fails is
logged with the file's place, never with a value, and the other files go on. When the router does not answer, or not
for one of the files, the runner asks again at its next look.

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
  of the new text, as in a file that somebody copied there by hand: it follows the computer from then on. A name that
  stands there empty and that no text has stays too;
- everything else follows the new text, comments and order included; own names that it does not have stand at its end.

The runner writes only when a new version came or the file is gone. It looks at its files every `valuesPassIntervalMs`
and remembers the own values, so that a deleted file comes back with them. A program that writes the file empties it
first, as in `tool > .env`, so a new text waits while the file is empty, until it has stayed so for
`valuesPassIntervalMs`. Nothing flows back to a computer or to the router.

When the space's folder moves on the machine (machine.md §1.3), nothing is touched until the file sync has moved. Then
the given values leave the file in the old folder, and the file in the new one gets them as soon as the project's
folder is there; the machine's own values go along when no file stands there yet.

`/data/state/values/<deploymentId>/<hex SHA-256 of spaceId NUL root NUL name>.json` (0600, root's) holds the highest
version taken for each device id that this machine had, the texts that may stand in the file (the one given last, and
one whose write was cut), a new text before it is written, the file as it stood last, from which the own values are
read, and the space's folder it was written to. When the values are out (§6.4), only the versions stay, as long as the
machine's key lives: an old copy must not come back as a new one. A machine that lost these records takes every value
that differs from the new text for its own; deleting the file there gets the given ones.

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

## 7. Commands

None of them prints a value.

| Command | Where | What it does |
|---|---|---|
| `lunafold values send [folder]` | computer | finds the files of the folder's project, seals and sends them (§4); prints per file how many values, and per machine what happened. Without a folder: the current one. A file that the owner lets sync (`lunafold spaces allow-secret`, config.md §1) is readable at the hub all the same, unless a `.gitignore` leaves it out (state.md §10.1); the command says so |
| `lunafold values trust --ssh [user@]host [--name container]` | computer | pins a machine's key (§3.3) |
| `lunafold values make NAME... [--file path]` | both | §6.3; without `--file`: `.env` in the current folder |
| `lunafold runner seal-key` | machine | prints the public half of the machine's key; without a key it says so and exits 1 |

## 8. What this stops, and what it does not

**Stopped**

| Attack | By |
|---|---|
| Somebody reads the router's storage, its backups, its logs or the traffic | the values are sealed on the computer for a key that never leaves the machine |
| Sealed bytes are used for another machine, project, file, hub or kind | the context (§2.2) |
| An old copy is played again to a machine | the version is sealed in, and a machine takes none below the highest it took, also after a yes was taken back (§6.1) |
| The router names a key of its own for a machine, or a server is enrolled in a machine's place | a computer seals only for a key that the machine told it over SSH, and no signature on the router's page replaces that (§3.3); the change is a `security_event` |
| A machine asks for a project that the owner did not allow | without a yes the router hands over nothing, and a yes names project and machine |
| A stolen web session gives a yes without the passkey | the passkey signs the statement itself |
| Another signature of the owner, a sign-in or a step-up, is used as a yes | a yes signs the hash of a statement that says what it is; the challenge of a sign-in is random |
| A server moves a folder or puts a link, to get another project's file | a project is its place, environment files never move through the sync, and no link is followed on either side |
| A removed machine asks again | its token, its copies and its yeses are gone |
| The size gives a value away | padding to `sealPadBytes` |

**Not stopped**

| Attack | Why, and what helps |
|---|---|
| Somebody took over the router | He cannot open the sealed bytes, but he runs the sessions: one on a server can print a file that the server has. Since no device checks a yes yet (§5.5), he can hand a copy to its machine before the owner says yes. After the owner took a yes back, he can hand out that same copy again, also once devices check: a yes has no end that a device could see. He can have the next touch of the passkey sign another text, since a passkey prompt does not show it. He can put values of his own into a server's file, since the seal does not say who made it; he can already change the files that a session runs. He can hold copies back, or call a machine removed, which takes the given values out there. |
| A server is enrolled in an old one's place | The old one gets a plain `401`, so it keeps the values it has, and no removal reaches it any more. Remove the old server first: then it takes them out. |
| Whoever serves the page reads what is sealed for a browser | The page comes from the router, so one that somebody took over reads whatever a browser opens. Nothing is sealed for a browser in this version. |
| Something on a machine with a yes reads the values | The yes allows exactly that. Every session on a machine runs as the same user, so it reads the values of every project there. |
| An agent on a machine prints a value, or commits or stashes the file | Chats and git's own files go to the router in the clear, as they do from a computer today. `git add -A` in the moment when the file is written takes its temp file (`.lunafold-tmp-...`) along too. One reason why nothing here is offered yet. |
| A machine with a project's yes widens what is sent for that project | It can change the project's `.lunafoldignore`, or delete the `.git` of a project inside it that was never sent before. |
| An agent on a machine renames or copies a project's folder | The file goes along, and the runner does not find it there: no end (§5.4) reaches it, and at the new place its values count as the machine's own. Deleting the file there gets the given ones. |
| The owner deletes a project and puts another one at its place | For the router that is the same project (state.md §17.2), so the yes covers what is there now and the values stay. Take it back before, or rename the old folder: then they end (§5.4). |
| A machine's private key leaks, or its disk is copied | §3.4. Only a copy that runs Lunafold and joins gives up what it has (§6.4). |
| A removed machine is off, or does not do as it is told | It keeps what it had. Change the secrets. |
| A program that runs as the owner on his computer | It reads the files directly. |
| The router sees names of values, paths, times, counts and rough sizes | It shows them to the owner and needs them. |
| A quantum computer, later | P-256 falls to it, and with it whatever somebody recorded. The format's name leaves room for another suite. |

## 9. Versions of different ages

- A router from before this file ignores `hello.sealKey` and answers `404` on the routes: the runner asks again after
  the next `welcome`, and the commands say that the hub is older.
- A machine from before this file has no `sealKey`: nothing is sealed for it, a yes for it is refused (`no_seal_key`),
  and the command says that its Lunafold is older.
- A device from before this file ignores `values.changed` and `Device.sealKey`.
- A reader that does not know a `kind` never opens it, since the kind is part of the seal.
