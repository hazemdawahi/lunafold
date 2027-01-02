# Trust: signed commands, signed changes and the list of machines

Implements: the program (`app/`) and setup (`setup/`); the hub (`router/`) stores and passes on. Sources: DECISIONS.md §127 to
§129, RFC 8032 (Ed25519), RFC 9180 (HPKE), RFC 5869 (HKDF), RFC 9106 (Argon2id), WebAuthn Level 3. **State: built.** The
test values are in §2.4. auth.md, values.md, jobs.md, stream.md and state.md have a section each about what
changes there. Where one of them says something else about who is believed, this file counts.

**The goal.** The hub runs in the owner's own Cloudflare account. Whoever gets into that account can change the hub's code and
its data. Such a hub can read, hold back and delete what it stores. It must not be able to run a command, change a file
that a machine accepts, add a machine or read a `.env` value.

**The one rule.** A machine acts on a word only when a machine or a person that it trusts signed it. Everything else that comes
from the hub is a hint: it may make a machine wait, ask again or stop, and never write, delete, run or give away. **What does not
check out is not used, nothing is deleted or emptied because of it, and `lunafold status` says so in one line.**

**What a person ever does for it:** saves one recovery code; says yes on a computer that he trusts when a machine comes in or
goes, or when a server may have `.env` values. Everything else signs and checks itself.

## 1. Keys

| Key | What | Made | Lies in | Who can use it |
|---|---|---|---|---|
| **day key** | Ed25519. Signs changes, commands, answers, sealed values | by each machine, before it asks to come in | computer: `~/.lunafold/state/trust/key`; server: `/data/state/trust/key`; 0600, on Windows open to its user and the system alone (`ownfile`) | the program, without a question. On a computer every program of the same user, an agent too; on a server only root |
| **seal key** | HPKE, DHKEM(P-256). Opens `.env` values | as today (values.md §3) | as today | as the day key |
| **yes key** | the owner's own yes on one computer (§5): a passkey for `localhost`, or an Ed25519 key that a password locks | at the first setup or the join of a computer; a server has none | passkey: in the system's own store. Password: `~/.lunafold/state/trust/yes`, locked | only with a finger, a face or a password |
| **recovery keys** | one Ed25519 key and one seal key, both worked out of the recovery code (§4.3) | with the first list, and with each new code | nowhere. The public halves stand in the list | whoever has the code |

- **Not in the Keychain** (D-1211). A Mac gives every program of the user what lies there too, and one place on all systems is
  less code. So the day key is never what an agent must not do: that needs the yes key.
- **A lost day or seal key** (the file is gone): the machine makes new keys and asks to come in again, as a new
  machine (§4). Its files stay as they are. It never takes a key from the hub. **`--recover`, `init --new` and each new join make
  new keys too,** also where old ones lie: a copied disk may have those. Only a join that was cut goes on with its own (§15.3). The
  new keys lie beside the old ones, which count until a list with the new ones is here (§10.1; D-1656).
- **A copied key** (a copied disk): both copies are the same machine to everybody. The hub notices two at once (`device.copied`)
  and the second one stops, keeps all its files and says that it has to be added: `npx lunafold` there makes new keys. It takes
  nobody's place, since the other copy goes on (§15.2, `was`). It notes that it is a copy in `state/trust/copy` (§10.1), so a join that
  was cut after it made its new keys takes nobody's place either. The note goes when the hub takes this computer, and while the other one is neither
  on nor asleep it counts for nothing: an old Mac that was given away leaves its place to the new one (D-1642). **A server** notes it too, and
  then it waits until its owner adds it (§17), also while the other one is off (D-1684). Two that sign at once do no harm to a file: §3.6 decides by the
  stamps, as between two machines. Which of the two the hub took first says nothing of which is the older one, so each is told of the other. The
  one that stopped says `Nothing syncs here: when this computer last looked, another one with its key was connected as Desk.`, and names `npx lunafold`,
  which gives it a place of its own. The one that goes on says for as long as the hub has its warning `duplicate_instance`: `Another computer had the
  same key as this one, and it was stopped.` Both name `lunafold remove`, for a copy that is not the owner's.
- **A changed key** for a known id counts only when a new list says so. A key that the hub names counts for nothing.
- `state/trust/lists.json` holds the lists that the machine took. Whoever can write it is the same user: he can make
  *this* computer trust something, never another one.

## 2. What is signed

### 2.1 One form for everything

The bytes that are signed are parts of text, in UTF-8, joined by one NUL byte:

```
lunafold/signed/1 | purpose | workspace | key number | by | list | part | part | ...
```

- `lunafold/signed/1`: the format number is its last part. A reader that meets another number says "Update Lunafold", uses
  nothing of it, and deletes and empties nothing.
  **The parts of each purpose, their number and their order belong to the format.** Once a version that signs is out, a change of them takes the next number: a reader of the
  older form would call every newer signature forged, and say so of the owner's own machines.
- `purpose`: one word from §2.2. A signature for one purpose is good for no other one.
- `workspace`: the `deploymentId`, always the reader's own, never the one that came with the message.
- `key number`: `0`, contents are not encrypted. Later the number of the key that the contents are encrypted with. A
  reader that does not know it does as with an unknown format.
- `by`: the id of the machine that signs, or `recovery`. In a join it is the id of the request.
- `list`: the newest list of the signer **that the hub has taken** (§3), as its number, a dot and the first 16 letters of its hash:
  `7.1d3f9479e0934b37`. A reader with a lower number, or with another list of the same number, gets the lists first. Without them
  it uses nothing of what was signed. So a hub that took a list and hides it from a machine, or shows two machines two lists,
  cannot go on giving one what the other signs. A list that the hub has not taken counts on its own computer alone and is never
  named here: else nobody could check what that computer signs. That others have not heard of it, its page says (§11.3). In a list
  it is the list's own number alone, in a join and for `yes-key` `0`.
- **Whole numbers** are decimal, without a sign or a leading zero. **Yes or no** is `1` or `0`. **Absent** is the empty text.
- A part that holds a NUL or is no valid UTF-8 is refused by whoever signs and whoever checks. So two different things never give
  the same bytes. It is the form that the seal has already (values.md §2.2).
- **Something with structure is one part:** its JSON text, exactly as it is sent. The reader checks the signature over that text
  first and only then reads it, once. Nobody ever writes JSON again to compare it, so there is no canonical JSON.

Go: `contract.SignedBytes`. Worker, browser and setup: `signedBytes` in `contracts/ts/src/signed.ts`.

On the wire a text travels in a `Signed`, its purpose given by the place where it stands:

```json
{"format":1,"key":0,"by":"dev_…","list":7,"chain":"1d3f9479e0934b37","with":"day","text":"{…}","sig":"<64 bytes, base64url>"}
```

`with`: `day`, `yes` or `recovery`: which key. All base64url is without padding, as in values.md.

**With a passkey there are two signatures over the same bytes:** `yes` `{clientDataJSON, authenticatorData, signature}`, whose
challenge is the SHA-256 of the bytes, and `sig` by the day key of the same computer. Who checks wants both. Any page on
`localhost` can ask for a passkey, and the system may bring it to another computer: alone it says nothing about the computer that
asked. The yes of a password is one signature, `sig`.

### 2.2 Purposes

| Purpose | Signed with | Parts after `list` |
|---|---|---|
| `list` | the yes key or the recovery key, never a day key alone | the list's JSON (§3.1); the `list` in front is its own `n` |
| `token` | the day key | §10.2 |
| `change` | the day key | §2.3 |
| `start`, `stop` | the day key of a computer | jobs.md §15 |
| `answer` | the day key of the machine that answers | the whole answer to one question, with the question's own random number: jobs.md §15, state.md §18.10 |
| `jobs` | the day key | what a machine reports of its jobs by itself: jobs.md §15 |
| `values` | the day key of a computer | one sealed copy of a `.env` file: values.md §12.2 |
| `join-commit`, `join-number`, `join-ready` | the first two are hashed and not signed; the third with the day key of the new computer | §4.2 |
| `deletes` | the yes key of this computer, and never sent | the yes to many deletes on this computer: state.md §18.7 |
| `here` | the yes key of this computer, and never sent | the yes to one thing on this computer alone (`HereText`, §5.1) |
| `yes-key` | not signed and never sent | binds the box of a locked yes key: §13.4 |

An unknown purpose is an unknown message: nothing of it is used.

### 2.3 A change

Parts after `list`, each one a field of the entry that the hub stores anyway (`contract.SignedChange`):

| # | Part | Notes |
|---|---|---|
| 1 | namespace | `spc_…` |
| 2 | path | as in state.md §5 |
| 3 | kind | `file`, `symlink`, `dir`, `gone` (a delete). Another one: "Update Lunafold" |
| 4 | before | the stamp of what this change replaces, as its writer knew it; `0`: nothing was known here |
| 5 | stamp | from the larger of the writer's clock in ms, which counts for at most `stampClockMaxMs`, and `before` + 1, the first number that is the writer's own: state.md §18.1 |
| 6 | content | `contentId`; empty for `dir` and `gone` |
| 7 | exec | `1` or `0` |
| 8 | mtimeMs | `0` for `gone` |
| 9 | bytesFrom | state.md §4.1 |
| 10 | override | `neverSyncOverride` |
| 11 | result | `1`: a command made this file and somebody named it as its result, so it lands although git ignores the path (jobs.md §15.1). `2`: such a result that can be half of a file, since its command was cut off soon after it wrote it (`cut`, state.md §10.5). `0` for `dir`, `gone` and every other file. It opens no other rule |
| 12 | wal | `1`: this file is a database, and its `-wal` went up in the same commit (`wal`, state.md §18.11). `0` for everything else |

- **`contentId` is a hash of the names and sizes of the stored pieces** (state.md §2.3) or of the link's target. **The reader works
  it out from the pieces that it got and compares,** before it looks at the signature. So the size, the target and each stored
  piece are signed, and encrypted pieces will be too.
- An entry carries `signed`: `{format, key, by, list, chain, before, stamp, sig}`. A delete carries it on its item in the feed. The other
  fields of an entry (`version`, `committedAt`, `deviceId`, `deviceName`, `crc32`, `conflictOf`) are the hub's
  word: they order the feed and are shown, and decide nothing about who wrote a file or whether it lands.
- **One signature for one change** (D-1213, §7). **One change names one path.** A signed delete never says "and everything below":
  a hub could stretch it to files that its writer had never seen. A device sends the form "entry by entry" of state.md §4.1.
  A rename is a `gone` and a new entry.
- **What a command on another machine made is signed by that machine,** also a result that comes home because somebody named its path.
  No computer signs it for a server: then a server's text would count as the owner's, without a review and without a copy of what
  was there before.

### 2.4 Test values

`examples/trust/SignedVectors.json` is normative. A program that shares no code with Lunafold made it with Go's library. Go checks
it in `app/internal/contract/signed_test.go`, Node with WebCrypto in `contracts/ts/test/signed.test.ts`. It holds:

- the seeds and public halves of two day keys, a yes key and a passkey, with the day key's signature beside the passkey's;
- a recovery code with its 20 bytes and both keys that come out of it (§4.3);
- a new file, a delete by a server, a result by a server and one that was cut off, a database that went up with its `-wal`, list 1 by the recovery code, list 2 with a server by a passkey and once
  more by a locked yes key, a request for a token, and both hashes of a join with its number;
- a yes to a server's change, for one computer alone (`here`). A second program in another language made this one, and all changes.

The bytes of the first one, `|` for the NUL; the file is `hello` and a line feed:

```
lunafold/signed/1|change|dep_01kdq0000000000000000000aa|0|dev_01kdq0000000000000000000bb|2.6a9f91ea98f63e42|spc_01kdq0000000000000000000dd|work/shop/café.txt|file|0|1798600000000|2a5527911074eff7256130a12723695e88267076d21b2c3244e51b3f96be1a04|0|1798599999000||0|0|0
```

## 3. The list of machines

### 3.1 What it holds

`contract.MachineList`, the text of a `Signed` with purpose `list`:

```json
{"n":2,"before":"<hash of list 1>","at":1798600000000,
 "spaces":[{"id":"spc_…","name":"dev"}],
 "recovery":{"sign":"<32 bytes>","seal":"<65 bytes>"},
 "machines":[
  {"id":"dev_…","name":"MacBook Air","kind":"computer","since":1798500000000,"day":"…","seal":"…",
   "yes":{"kind":"passkey","id":"…","key":"<SPKI>"},"folders":{"spc_…":"/Users/ana/dev"},"values":{"all":true}},
  {"id":"dev_…","name":"gpu-box","kind":"server","since":1798600000000,"day":"…","seal":"…",
   "files":"all","values":{"only":[{"spaceId":"spc_…","root":"work/api"}]}}]}
```

| Field | Meaning |
|---|---|
| `n`, `before` | the number, one more than that of the list it follows; the hash of that list (SHA-256 of its signed bytes, hex). A first one has no `before` |
| `spaces` | the linked folder. A machine makes no folder for another one |
| `recovery` | the public halves of the recovery keys (§4.3) |
| `id`, `name`, `kind` | `kind`: `computer` or `server`. The name and the kind that a machine shows and decides by are these, never the hub's. All ids and all keys of a list differ, those of one machine too. All names differ, in upper or lower case. A name has no space at an end and no two in a row |
| `yes` | the yes key: `passkey` with its id and public key, or `password` with an Ed25519 public key; absent: nobody says yes on this computer. Never on a server |
| `folders` | where the space lies on a computer, as it was when that computer signed a list the last time: its own go into each list that it signs. Only a new server reads it: it takes the folder of the computer that added it (machine.md), and keeps that one whatever a later list says. An old one changes nothing |
| `files` | on a server alone, and only `all`: it has the whole folder, both ways, without what stays on one computer (keep-here.md). Absent: it gets no file, and no change of it counts. A computer always has everything |
| `values` | of which projects it may have the `.env` values: `{"all":true}`, or `{"only":[…]}` these. A computer has `all`. A server begins with none |
| `lost` | the ids of the machines that this list takes off since the person lost them; absent: none. Only a list of the recovery code says it (§16.1), and no later list repeats it. What such a machine wrote until then still counts (state.md §18.8) |

- **What a kind may do:** a computer sends commands and stops to every machine of the list, and may change files everywhere. A
  server takes commands and gives none. It adds no machine and says no yes.
- **There is no list of projects for a server.** Whoever wants a project on one computer alone keeps it there (keep-here.md): no
  server and no other computer gets it, whatever a list says.
- A reader ignores a field that it does not know, and trusts nothing because of it. `trustListMaxBytes` bounds the text.
- The hub reads the list too: it gives nothing to a server without `files`, and ends the token of a machine that is gone from it.
  That is a wall against a server in the wrong hands, not against the hub.

### 3.2 Where it is, and how a machine learns a new one

The hub keeps every list for good (§11.1). A machine asks at each connection, on `trust.changed`, and when something signed names
a machine or a list that it does not know: never before each look at files or values. A removed machine finds them in its `401`.
It takes list `new` after the list `known` that it has, one after the other, when all of this holds:

1. The format and the key number are known, `new.before` is the hash of `known`, and `new.n` is `known.n` + 1.
2. It is signed by the `yes` of a computer in `known`, or by `known.recovery`.
3. When `recovery` is another one, it is signed by the new recovery key as well (`recoverySig` in the `Signed`).
4. It has the form of §3.1 and at least one computer.
5. **Nobody comes back.** An id keeps its day key, its seal key and its kind for good; its yes key may be another one (§13.5), and the
   news says so. An id or a key that is in `dropped` and not in `known` stands in no list again, in one of the recovery code neither.

**One exception to 1:** a list that `known.recovery` signed is taken with any higher number, whatever it follows (§3.4).

**`dropped` is what this machine never forgets:** id, name and keys of each machine that a list which it took, or a removal that was
signed here, took off (§10.1). It only grows. No other list, no join, no server's `runner trust`, no `--recover` and no answer of the
hub empties it. **Whoever stands in it counts for nothing here,** also when the newest list still names him: that happens when the hub
took another computer's list in the place of a removal (§11.3). Each list that this computer signs leaves him out.

Then the machine writes the list and `dropped` down before it uses them. Each computer tells its owner what changed, worked out from the two lists by
itself: `My PC joined. Not you? Type: lunafold remove "My PC"` (§11.4)

### 3.3 Every list needs a yes

**A day key signs no list,** not even one that only takes something away (D-1216). A program on that computer has the day key, and
with it a hub could show two machines two lists. So `lunafold values take-back` asks for the finger or the password too, and a
computer that finds out later that somebody else manages it takes no values any more, without a list (values.md §12.4).

### 3.4 An older one, a second one, none

| The hub shows | The machine |
|---|---|
| a list with a lower or the same number that it has already | leaves it. It never goes back |
| **another list with the same number,** or a higher one that does not come after its own, **and that follows, with a good signature (2 to 5 above), one that both have** | keeps its own and takes no other. It says it (§11.5). Files and commands go on between machines that have the same list |
| only older lists of its own chain: the storage of the hub went back | sends the newer ones again (§11.3) |
| a list signed by its own recovery key, with a higher number | takes it, when it brings nobody back (§3.2, 5): the code decides |
| no list, an answer that fails, or a list that nobody signed who may | goes on with the list that it has. Nothing changes, nobody is let in, and no number is used up |
| nothing, and it never had one | takes and sends no file, and says what has to be done (§4, §20) |

**Two lists of one number never come from an honest hub:** it takes one and tells the other computer (§11.3). They mean that the
hub lied to one of them, or that its storage went back and a list was made meanwhile. No machine can know which one is right, so
none decides it (D-1217). The person does: he adds the computer that says it again, with the same number on both screens or with the
recovery code.

### 3.5 A machine that is removed

A yes on one computer makes a list without it. From then on, for everyone who has that list:

- **Nothing that its key signed counts,** neither a command nor a change, whenever it was signed. What a machine has accepted before
  stays on its disk untouched.
- The computer that signed the list, and after it each other one, **signs again** what the removed machine wrote and they had
  taken, so that new machines get it, but no delete of a server. What nobody had taken is named, and kept before a file of this
  computer goes over it (state.md §18.8). No text is deleted.
- **One exception: a machine that was lost** (§16.1). The recovery code took it off, and nobody was there to take what it had sent. Its changes
  count on each machine until that one has looked once at everything that the hub has, and only as far as it saw: nothing that
  was signed after the list without it. What it deletes is kept first (state.md §18.8).
- Nobody seals a value for it, and its copies go from the hub. The hub ends its token.
- **A server** that sees a signed list without itself takes the `.env` values that it was given out of its files and drops its keys
  (values.md §12.5). **Without such a list it takes nothing away,** whatever the hub answers: a `401`, `4401`, `device.copied` or
  `ended` makes it stop and ask again later, and its token stays.
- **A stolen computer** can do nothing with its day key any more. For a list of its own the thief needs the finger or the password.
  Was he quicker, the recovery code decides (§18). What the computer had, it keeps: the page says which values to change where
  they come from. What it changed before the removal has come already, as any change of a computer: the older versions are there
  for 30 days (state.md §18.9).

Nobody removes the last computer.

### 3.6 A change, on the machine that gets it

`K` is what this machine knows about the path: the stamp of the change that it took last there, an entry's or a delete's. One above
`stampClockMaxMs` counts only while its writer is on the list, and is 0 after that: so nobody leaves a path behind that is locked
for good. The whole of it, case by case: state.md §18.

1. No `signed`: not used. A folder is the exception: it is made when something signed inside it lands, and an empty one is not made.
2. An unknown format, key number or kind: "Update Lunafold". An unknown `by`, a higher `list` or another one of the same number: get
   the lists; still so: not used.
3. `by` may write there: a computer everywhere, a server only when the list gives it the files, and `override` only a computer.
   **A folder that stays on this computer only (keep-here.md) takes no change from anybody.** This computer knows that from its
   own records.
4. `contentId` is that of the pieces, and the signature is good. A server's stamp is not above twice `stampClockMaxMs`.
5. **There is a file, link or folder here (K known): `before` is at least `K`.** Its writer knew what is here, or something newer.
   Else it is older and not used, or neither saw the other: then both texts stay (state.md §18.5), and a delete of that kind is
   not used. **There is nothing here (never known, or deleted): `stamp` is higher than `K`.** An old version of a deleted file
   never comes back.
6. **A server never takes a computer's text away for good.** What its change replaces or deletes here goes into `kept/files/` first when
   a computer wrote **the text that lies here**. The machine keeps that in its record of the file: a server that signs the same text
   once more did not write it (state.md §18.3). Without room there the change waits. A computer carries out no server's delete of an
   object of git, and **no machine ever writes over an object of git that it has,** whoever signed the change.
7. Then everything as in state.md: paths, never-synced names, conflicts, review of a server's protected files. "Who wrote it" is
   `by`, its kind is that of the list, and `bytesFrom` counts only against a file, as today.

- **What is missing in the index is no delete,** also after `410 feed_expired`. Only a signed `gone` deletes. Without one the file
  stays and is sent again as new. The hub keeps the newest signed delete of each path for good and gives them with the index; a
  machine keeps its own `K` of deleted paths for good. Objects of git are left out of both: their name says their content.
- **At least `K`, and not exactly `K`** (D-1214). The exact one is `base.version`, the hub's own number, which stops two writers
  at one hub. `before` is for the machines, and there "at least" never locks a path: a hub whose storage went back is below every
  machine's `K`, and takes the newer word. What "at least" cannot see: a hub that hid a change from the writer, who then wrote
  twice. So when `before` is higher than `K` and the feed did not show each step in between, the machine first puts what is here
  into `kept/files/` (state.md §18.5).
- **The hub checks `before` too,** so that an honest hub never passes on what a machine would leave. Else the writer gets `409
  conflict` with the entry or delete that is there, looks at it by these rules, and signs again. The same content under a newer
  stamp is no conflict.
- **Nobody without a key changes a file.** The hub refuses a commit without signatures, whoever sends it: its page, a phone, a
  file app, its own restore. A machine would not use it anyway. An older version comes back when a computer writes it into the
  folder: an ordinary change with its signature (`lunafold restore`, state.md §18.9).
- **Signing again** is signing an entry with the same content: `before` its stamp, a new `stamp`. It makes no new version and no
  history; whoever waits for it hears of it through the feed. It serves a removal (§3.5) and `--recover` (§16.4). `K` counts
  within one chain of lists: a machine that begins to follow another first list drops every `K` and compares (state.md §18.3,
  §18.8).
- **Many deletes at once wait on the machine that made them,** unsigned, until a yes with the finger or the password on that
  computer (state.md §18.7).

## 4. Coming in

### 4.1 The steps

| | The person | Sent, by whom | What a hacked hub could do |
|---|---|---|---|
| **First computer** (§14) | `npx lunafold`, signs in to Cloudflare, looks at the folder, saves the recovery code; the button under the code asks for the finger, which makes the yes key | the computer: list 1, signed by the recovery key | refuse to store it. No machine takes a list from it |
| **Another computer, one is on: the normal way** (§15) | `npx lunafold` on the new one, signs in to Cloudflare, gives the finger that makes its yes key, and reads six digits; gives the yes on the one that is on, which shows the same six; presses "The same" on the new one | public keys, name, two random numbers, then the new list | show each side another partner: the digits then differ, but for one time in a million. Hold it up. Show the right digits on a page of its own: both computers say that only the window at `localhost` counts |
| **Another computer, none is on** (§16) | the same, looks at the names of the machines that come along, and pastes the recovery code into the page or terminal of the new computer | the new computer: a list with itself, signed by the recovery key | show an old state, with a machine that was removed since: its name is on that page. The computer says that nobody could compare |
| **A server over SSH** (§17) | `npx lunafold` on a connected computer, its address, and the yes to one sentence | over the owner's own SSH: the server's public keys to the computer, the newest list to the server. To the hub: the new list | refuse. The keys never pass through it |
| **No computer and no code** (§16.4) | `npx lunafold --recover` and the yes to one sentence | a new first list | give false files. The person reads that before he says yes. `.env` values are lost |

- **Nobody is asked for the recovery code in the normal way.** The new computer names the computers that are on. The code is a
  second choice under it, and the first one only when no computer of the list is on.
- **A machine that is on no list takes nothing and sends nothing,** and has no token (§10.2). The Cloudflare sign-in alone lets
  nobody in.
- The number is new on each try, and a join ends after `joinRequestTtlMs`.
- **A server that SSH does not reach cannot be added.** The hub makes no line to paste, and refuses to be asked for one (§6.1).

### 4.2 The number of a join

`N` is the new computer, `T` the one that is on.

1. `N` → hub → `T`: its name, `day` and `seal`, and `commit` = SHA-256 of the bytes `join-commit` (by the request's id, list `0`;
   parts: day, seal, name, nonceN). nonceN is 32 random bytes and is not sent yet.
2. `T` → `N`: its newest list as a `Signed`, and nonceT, 32 random bytes. It answers one `commit` only once, and by itself only as
   in §15.3. **A request has one `commit` for good:** another one after the answer ends it, and nobody is let in. Whoever knows nonceT
   could look for a `commit` whose six digits fit.
3. `N` → `T`: nonceN. `T` checks `commit`; wrong: the join is over.
4. `N` makes its yes key and sends `join-ready` (by the request's id, list `0`), signed by its day key.
5. Both show the number: the bytes `join-number` (by the request's id, list `0`; parts: day, seal, name, the hash of `T`'s list,
   nonceN, nonceT), SHA-256, the first 8 bytes as a number, big endian, modulo 10 to the power of `trustNumberDigits`, with zeros
   in front. Shown as `739 815`.
6. The person compares and gives the yes on `T`, which signs the new list with `N` in it. The id of `N` is `dev_` and the ULID of
   the request; no list ever takes an id that an earlier one had.
7. The person presses "The same" on `N`, before or after that. Only then `N` takes the list, and only when it follows the one of
   step 2.

- **Six digits are enough because each side is bound before it sees the other's number.** A hub in the middle has to name its own
  keys and `commit` before it knows nonceT, and cannot see nonceN before it gave its own nonceT. So it has one try for each time
  that a person runs `npx lunafold` to join, or `lunafold yes`, 1 in 1,000,000. So a request that ends without a yes is the last one
  of that `lunafold yes`, and a clock that goes back makes no second nonceT. Without step 1 it could try keys until the digits fit, and 6 digits
  would take it a second.
- **Both sides ask.** Without "The same" on `N` a hub could show `N` a workspace of its own while the person says no on `T`, and `N`
  would take its files and commands.
- **The number proves nothing on a page of the hub.** The hub can play the other computer, and then it knows the number of `N`. So the
  page of the hub never shows one, and `N` and `T` say where the true one stands: in the window that Lunafold opens on that
  computer, whose address begins with `localhost` and which asks for the finger (§15.3).

### 4.3 The recovery code

- 20 random bytes in 32 characters of `0123456789ABCDEFGHJKMNPQRSTVWXYZ` (base32 of Crockford), in 8 groups of 4. A reader takes
  lower case, spaces, `O` as `0`, `I` and `L` as `1`.
- **What it opens:** HKDF-SHA256 (salt: the workspace id) of the 20 bytes, with `info` `lunafold/recovery-sign/1`, is the seed of
  the Ed25519 key that may sign any list; with `lunafold/recovery-seal/1` it is the input of HPKE's DeriveKeyPair, whose key opens
  the `.env` values. Both are 32 bytes long. Computers seal one copy of each file `to` `recovery`. The code has 160 bits, so no slow
  hash is needed. The hub holds nothing that is made of it but public halves and sealed copies.
- **How it is shown:** once, on the local page (§5), never in the output of a command: an agent that runs the setup would send it to
  its maker. Without a screen it goes to the terminal itself (`/dev/tty`). No computer keeps it. The page and the saved file say
  with it: `Only the window that Lunafold opens here asks for this code. Its address begins with localhost.` So a page of the
  hub that asks for it is a false one. The file is always `lunafold-recovery-code.txt`. A file whose name begins with
  `lunafold-recovery-code` never syncs (state.md §10.3), so a save into the folder brings the code to no hub.
- **How a new computer checks the list with it:** it looks for the first list that names the code's key and is signed by it, and
  goes on from there by §3.2. The newest list has to name the same key.
- **A new code** needs a yes on any computer, or the old code. The old one signs no list from then on. The computers seal the
  values for the new one and the hub drops the old copies.

## 5. The yes on the owner's own computer

### 5.1 When

| One yes for | Signed |
|---|---|
| a new computer; a new server; a removal; `.env` values for a server, or for a computer that somebody else manages; taking them back; a new recovery code; another yes key | a list |
| many deletes that this computer holds back (state.md §18.7) | `deletes`, for this computer alone |
| a server's change to a protected file, `lunafold review accept` (state.md §10.4); "Sync again" for a project that stays on one computer (keep-here.md §7); letting other computers start commands here, `lunafold jobs on`; letting a file with a secret's name sync, `lunafold spaces allow-secret`; a code for the page of the hub, `lunafold open` when it needs one (§13.7); many changes of a server that the hub holds, `lunafold sync confirm <id>` (state.md §9); `.env` values on a computer that others can read, `lunafold values bring` (values.md §12.4) | `here`, for this computer alone |

**None for** a command, a job that comes home, or any change of a file. **None for less:** a no, `lunafold review reject`,
`lunafold sync reject <id>`, `lunafold projects --keep-here` and `lunafold jobs off`.

**The text of `here`** is `HereText` `{ "kind": "review"|"sync-again"|"jobs-on"|"allow-secret"|"open-page"|"take-changes"|"bring-values", "spaceId"?, "path"?, "pattern"?, "from"?,
"count"?, "contentId"?, "stamp"?, "gone"?, "nonce" }`. The background program makes it, `POST /v1/here` (config.md §3), from what waits there,
with 16 random bytes as `nonce`. `from` is the machine that wrote the change, or that keeps the project. For a change that waits, the text
names its content and its stamp. **The background program checks the yes, right before it does the thing:** the signature by the yes key
of this very computer, a text that it gave out itself and takes once, and that what waits is still the same. Another change by
then is `409 conflict`, and nothing is taken. Without a good yes: `403 forbidden`, `rule: needs_yes`. For `jobs-on`, `allow-secret`,
`open-page` and `bring-values` (both without a space or a path) and `take-changes` (`from` the server, `count` its files) the command asks and nobody checks: §19 says what that is worth. On a computer that never had a list nothing asks.

**Every question is made on the computer that shows it,** from its own list, its own files, and for a join from what the two
computers checked. The hub has no questions: its page shows that a computer wants to join and that something waits, says on which
computer to answer, and has no button and no number of a join.

### 5.2 The page

- The program serves it at `http://localhost:<port>/<secret>`: a free port that the system gives, only while something waits, at
  most `yesPageTtlMs`; the secret is 32 random bytes. It listens on the loopback addresses only.
- It answers only a `Host` of `localhost:<its port>`, only with the secret, and a `POST` only with its own `Origin`. CSP: nothing
  from outside, no frame may hold it. Nothing on it comes from the hub but names, which are shown as text.
- It shows one thing at a time: what changes, worked out from the very bytes that are signed, for whom, and who asked where that is
  known. Of `here` it is only known when: `Asked at 3:12.`
- **The page types nothing into another program.** Its port is free again when the program ends, and another program can take it. So
  every answer carries `Lunafold-Page`, 32 random bytes that stand in the page itself. An answer without it: the page says that it is
  over, empties its fields and asks no more.
- **It opens only after the person did something:** a click at Lunafold's icon, or a command in a terminal. So a page that
  comes by itself is not Lunafold's.

### 5.3 How the program knows that it is the person

**Never by the click.** An agent can click and type. It counts what only the person has:

| Where | What |
|---|---|
| Mac | the browser asks for Touch ID or the Mac's password |
| Windows | the browser asks for Windows Hello: finger, face or PIN |
| Linux with a desktop | the password of the yes key, on the page (D-1414) |
| over SSH, without a screen, or a browser without a passkey of the system | `lunafold yes` in that terminal takes the password of the yes key, from `/dev/tty`, not shown. Without one: another computer or the recovery code. Every yes can be given on any computer of the list that has a yes key |

- **Passkey:** RP ID `localhost`, `userVerification: required`, `authenticatorAttachment: platform`. Who checks looks at: type
  `webauthn.get`, the challenge (§2.1), the origin `http://localhost` with any port (the program itself: with its own), no
  `crossOrigin`, the hash of the RP ID, the flags for present **and** verified, the signature with the key of the list.
- **Only a passkey of the system counts.** Some password managers answer for the person after a click or with none. So at its
  making the program reads the AAGUID and takes those of `YES_AAGUIDS` (below). Another one, or only zeros: the page offers a
  password instead.
- **Password:** at least `yesPasswordMinChars`. Argon2id (`yesArgonPasses`, `yesArgonMemoryKib`, `yesArgonLanes`, 16 random bytes of
  salt, 32 bytes out) gives an AES-256-GCM key, which locks the seed of an Ed25519 key; the additional data are the bytes `yes-key`.
  The page asks for "a password for your yes on this computer". The program does not compare it with that of the system.
- `YES_AAGUIDS`: Apple `fbfc3007-154e-4ecc-8c0b-6e020557d7bd`, `dd4ec289-e01d-41c9-bb89-70fa845d4bf2`; Windows Hello
  `08987058-cadc-4b81-b6e1-30de50dcbe96`, `9ddd1817-af5a-4672-a2b9-3e3dd95000a9`, `6028b017-b1d4-4c02-b4b3-afcdafc96bb2`; Chrome
  on a Mac `adce0002-35bc-c60a-648b-0b25f1f05503`; Edge on a Mac `771b48fd-d3d4-4f74-9232-fc157ab0507a`; Google Password Manager
  `ea9b8d66-4d01-1d21-3ce4-b6b48cb575d4`. Not tried yet with each browser.
- A yes is good for the bytes that it names and nothing else, so it has no end time of its own: a list has its number,
  `deletes` its paths with their stamps, and `here` its random number.

## 6. Every message and every answer

**signed**: §2.2, by a machine of the list that may. **sealed**: only the other end can read or change it. **checked by content**:
a hash or a proof that the hub did not make. **harmless**: at worst it waits, stops, asks again or shows something false that
nothing acts on. **refused**: the machine does not do it.

### 6.1 The table

| From the hub | Word | What the machine does |
|---|---|---|
| lists (`GET /v1/trust`, in a `401`), `trust.changed` | signed | §3.2 |
| `job.start` | signed | §6.2. `from` is `by`; `trust` of the hub is not read |
| `job.stop` | signed | §6.2 |
| `job.read`, `state.compare` | harmless | a question. The answer is signed; the hub reads outputs and paths anyway |
| answers to a start, a stop, a read, a comparison; `GET /v1/jobs`; the kept end of an output | signed | §6.2, by the machine that ran it or was asked |
| index, feed, one entry, history, conflicts, what a commit answers | signed | §3.6. An entry that is missing says nothing |
| `sync.head`, `version`, `seq`, `asOfSeq`, `nextSince` | harmless | they order the asking. A lower number never makes a machine forget what it knows |
| pieces (`/v1/blobs/…`) | checked by content | SHA-256 |
| "no server wrote it", "a computer wrote it" | signed | from `by`, the list and `bytesFrom` |
| `welcome`: device id, name, kind, `spaces`, `laptopPaths` | refused | the machine knows its own id; the rest is in the list |
| `welcome`: `owner` (passkeys, the yes) | refused | a passkey of the hub opens its page and nothing else |
| `welcome`: `serverTime`; `ts` | harmless | for waiting only. Whether an order is too old says the machine's own clock |
| `welcome`: `heads`, `caps`, `routerVersion` | harmless | |
| `welcome.settings`, `settings.changed` | harmless | a limit against many deletes counts only when it is stricter than the default; `olderWork` only keeps more. Nothing else in it is read, `agents` and `pathMode` neither |
| `welcome.kept`, `folder.kept` | harmless | this machine stops syncing that folder. No file goes, and the computer that keeps a folder believes only its own records (keep-here.md) |
| `folder.keep` | refused | a folder is kept by a command on that computer. The page only shows it |
| `guard.resolved` | harmless | what comes back are signed entries. A machine signs no delete that its own guard holds (state.md §18.7) |
| `lock.changed`, locks | harmless | |
| `values.changed` | harmless | it asks for its values |
| my values and their copies | sealed and signed | `values`, by a computer of the list, not older than what is here. On a server only for projects in its `values` |
| `ended`, `again`, `yeses` in my values | refused | the list's `values` says what ends; `out` in a signed copy says which names go (values.md §12.2). A computer notes a project that went elsewhere and deletes nothing (values.md §10.5) |
| `GET /v1/values`: keys, yeses; the owner's copies | refused | keys and rights are in the list. A yes from the hub's page counts for nothing |
| `values/refused`, `values/hold` | refused | no hour and no yes at the hub any more (values.md §12.1) |
| `device.copied`, `401`, `4401`, `4403`, `4409`, `retryAfterMs`, `resetAt` | harmless | stop or wait. Nothing is taken away, the token and the keys stay (§3.5) |
| `GET /v1/devices`, `/v1/status`, `/v1/projects` | harmless | what is on, room, cards. Names, kinds and keys come from the list, so a command goes to the machine that was named. The `address` of a server is for the eye: it never stands in a command that a person types (D-1609) |
| answers about a folder that stays here | harmless | shown as "the hub says" |
| `joins.changed`, the answers of a join | checked by content | the number, then a signed list (§4.2) |
| the token and its answer | harmless | a token opens the hub and gives no trust: the list names the keys |
| the address in an admin token request | checked by content | only the hub's own host is opened |
| versions of programs, digests, images, `LUNAFOLD_INSTALL_SHA256` | refused | from the npm package with its fixed digests. A higher version at the hub only stops a run and says so |
| `ping`, `pong`, `ack`, `error`, an unknown type | harmless | an `ack` proves nothing about another machine. An unknown type with `signed` in it is answered with `error not_supported` |

The page of the hub and its cookies go to the person and not to a machine: they give nothing that a machine
believes. The local socket is not the hub's: whoever reaches it is the same user (config.md §3).

**What a machine of the launch refuses.** The code of these features stays in the repository, asleep. **The machine refuses each
of these by itself, whatever the hub says or offers:** no setting, capability, version or answer of the hub wakes one (D-1235).
None has a signature. Before one wakes up again, its messages get one and a row above. An order with an `id` is answered with
`error not_supported`; everything else is dropped. Nothing is written, started or opened for it (stream.md §13.3).

| Feature | From the hub | What it could do without this rule |
|---|---|---|
| starting, stopping and restarting servers; start keys | `machine.power`, `machine.plans`, `machine.key`, `device.poweroff` | stop or start a server, spend money, erase its disks |
| ports of a server | `forwards.changed`, `GET /v1/ports`, `/v1/ws/tunnel` without `for`, and `for=ports` | open a port on a computer |
| the separate way for large files | `data.changed`, `data.transfer`, `data.cancel`, `data.view_changed`, `GET /v1/data`, answers to `data.say`, `data/missing`, `/v1/ws/tunnel` with `for=data`, `data` in a `welcome` or in an entry | order big files from a computer, or name a false version |
| Lunafold's own sessions, and the sign-in of agents | `session.create`, `session.prompt`, `session.cancel`, `session.set_mode`, `session.permission_response`, `session.elicitation_response`, `session.upload_request`, `agent.sign_in`, `agent.sign_in_cancel`, `lease.granted`, `lease.revoke`, `lease.revoke_cancel`, `lease.lost`, the answer to `lease.request`, `leases` in a `welcome`, `device.drain`, `GET /v1/sessions` | run an agent, end a reply in a terminal |
| conversations, memory, skills and settings of agents | everything in an `agt_…` namespace: index, feed, entries, pieces | write what an agent believes |
| lists of tools and packages, `machine-setup.sh`, projects made ready | the entries that name them, `trust` in a start | install or run a program |
| changes on the page, by a phone, a file app or the hub's own restore | an entry or a delete without `signed` (§3.6, 1) | change a file |
| ways in of before | enrollment codes, `rotate-token` by somebody else, doors, a line to paste, the word for a new server, yeses of the hub's page for a computer or for values | add a machine, or give it values |

**Push** goes from the hub to a browser. No machine gets one, and the hub of the launch sends none.

### 6.2 Commands and their answers

- **A computer of the list may start and stop commands on every other machine of the list. A server may not,** and the page
  neither.
- The target checks: the signature; `by` is a computer of the list; `to` is itself; by its own clock `at` is not later than
  now + `trustClockSlackMs`, and `until`, which is `at` + `orderValidMs`, not earlier than now less the same; the id is new.
  An id is remembered for `jobKeepDays`, far longer than `until`, so none runs twice. A stop has no time in it: it names one
  job, and no job runs twice.
- Then `runJobs`, space, folder and form as in jobs.md §13. What the hub sends beside the signed text is not read.
- **`answer`.** The question carries `ask`, 16 random bytes of the asker. The answer signs it, what was asked, the job's id
  and the whole result: state, exit code, `from`, `to`, `size` and the text, masked before it is signed. The asker takes only
  an answer to its own `ask`, by the machine that it asked. So neither an agent nor a person reads an output that the hub
  made up or an old one. What does not check out reads as "no answer that can be trusted", never as a result.
- `jobs` and the kept end have a time instead of an `ask`, and are shown with it.
- All fields, the order of the checks and the words: jobs.md §15. The messages: stream.md §13.

## 7. What it costs

Go 1.27's `crypto/ed25519`, 100,000 changes with texts of 290 bytes, on an Apple M4 Pro. Processor time of one core, the slower of
two runs, while the Mac was very busy with other work; an idle one is faster.

| | Sign | Check |
|---|---|---|
| **one signature for each change** | 3.2 s (32 µs each) | 7.2 s (72 µs each) |
| one for 100 changes, over their hashes | 0.07 s | 0.11 s |
| one for 1000 | 0.04 s | 0.04 s |

**One signature for each change.** A batch is faster, but each change would then need its whole batch to be checked: the index
gives single entries, and an entry outlives the commit that it came in. The time of the single form comes once, with a first copy
of 100,000 files, and can be spread over the cores; a save costs one signature. It adds about 200 bytes to an entry. The hub
checks form and stamps, and a signature only before it refuses because of it (state.md §18.2): its check proves nothing to anybody.

## 8. What is not protected

For the guide, in these words or simpler ones:

- **Whoever is in your Cloudflare account can read** your files, their names, their history, your commands and their
  output. They can't read `.env` values. Full encryption comes later.
- **They can delete the copy in the cloud and hold things back,** also one half of a change that belongs together. Your machines
  keep what they have, but one of them may go on with older files, or run your command on them. A new computer without another one
  to compare with can be shown an older state.
- **Sizes, times and which machine is on** can be seen.
- **A computer of yours that is taken over counts as you.** So does a program that runs as you, an agent too: it can read your
  files, change them, and start commands on your other machines. It can't let a machine in, remove one or open `.env` values for a
  server without your finger or password. But it reads the `.env` files on that computer, and it can show you a false page or ask
  for your finger under a false reason: only say yes when you asked for something yourself.
- **A server is trusted with your folder.** What it changes there comes to your computers, and runs when you run it. What you
  wrote before is kept for a while. It can't start commands elsewhere, add a machine or touch a project that you keep on one
  computer.
- **A removed machine keeps what it had.** Change the keys in your `.env` files at the services that they are from. What it changed
  before you removed it has come to your machines already: look at the older versions.
- **A removed machine together with your Cloudflare account:** the hub can hide the removal from a machine that has not heard of
  it yet. Until it has, whoever has both can use that machine, and through it your others. `lunafold machines` says which one that
  is: open Lunafold there, or turn it off. The same holds for an old recovery code, and for a computer that comes back from a
  backup of before the removal. A computer that you add with the recovery code shows you which machines come along: look at the names.
- **A web page can show anything,** also a number, a question or a command to type. Lunafold's own window has an address that begins
  with `localhost`. Never type a command because a page tells you to.
- **Whoever has your recovery code and gets into your Cloudflare account has everything.**
- **The first contact with a new server** believes the key that it shows over SSH, as `ssh` does.
- **Lunafold itself comes from npm and GitHub.** Whoever takes over those accounts is not stopped by any of this.

## 9. Who builds what

The names in this section are fixed. "Needs" can be replaced by a fake with the same shape until it is there.

| Slice | Owns | Needs |
|---|---|---|
| **S2** keys and list | new `app/internal/signing/` (`keys.go`, `list.go`, `book.go`, `recovery.go`); hub: new `router/src/control/lists.ts`; `runtime/values/`, `runtime/runner/{values,tokens,paths}.go`; `runtime/owner/owner.go` is for a workspace without a list | S5 for a yes |
| **S3** commands and output | `runtime/starts/`, `runtime/jobhost/`, `jobs/tools/there.go`, `runtime/cli/run.go`; hub: `job-start.ts`, `jobs.ts`; the refusals of §6.1 on both kinds of machines | S2 `Book` |
| **S4** changes | `app/internal/sync/`, `runtime/node/keep.go`; hub: `files/`, `routes-files.ts`, `files-rpc.ts`, `keep.ts` | S2 `Book`; S5 for `deletes` |
| **S5** the yes | new `runtime/yes/` (page, passkey, password; the check from `runtime/owner/verify.go`), `runtime/cli/yes.go`, the icon's line | nothing |
| **S6** installation and updates | `setup/src/steps/{binary,common,own-machine,again}.ts`, `setup/src/lib/release.ts`, `deploy/install.sh`; hub: the line in `app.ts` and `adds.ts` goes | nothing |
| **B** joining and the code | `setup/src/join/`, `setup/src/add/`, `setup/src/run/`, `runtime/joining/`, `runtime/cli/{join,add,trust}.go`; hub: `joins.ts`, `join-steps.ts`, `routes-joins.ts` | S2, S5 |

**There already:** `app/internal/contract/signed.go` and `contracts/ts/src/signed.ts` with the same names in both (`Signed`,
`SignedHead`, `ChangeSigned`, `SignedChange`, `MachineList`, `Machine`, `ValuesScope`, `PasskeyYes`, `SignedBytes`), the texts and
bodies of sections 10 to 15 in `trustwire.go` and `trust-wire.ts`, `schema/trust.json` and the test values (§2.4).

```go
package signing

// Book is what a machine knows of the others. It is safe for use by several goroutines.
type Book interface {
	Me() string                             // this machine's id; "" while it is on no list
	List() contract.MachineList             // the newest one that was taken, without whoever is in `dropped` (§3.2)
	Take(lists []contract.Signed) error     // §3.2; an error leaves the known one
	Fresh(ctx context.Context) error        // asks the hub for newer ones and sends what it has not got
	Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error)
	Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error) // the signer, with its rights and the right key
	SignChangeAt(ns string, e contract.Entry, before, stamp int64) (contract.ChangeSigned, error) // a delete: the path and the kind gone
	CheckChange(ns string, e contract.Entry, s contract.ChangeSigned) (contract.Machine, error)   // §3.6, 1 to 4
}

// Asker gives the owner's yes on this computer, runtime/yes. It returns when he answered.
type Asker interface {
	Yes(ctx context.Context, purpose contract.SignedPurpose, text string) (contract.Signed, error) // it makes the words from the text and the Book
}

var ErrUpdate, ErrNotOnList, ErrMayNot, ErrSignature, ErrNewerList error // ErrNewerList: another list of the same number too
```

`CheckChange` answers who and whether; the stamps of §3.6, 5, are the sync engine's, since only it knows `K`. The engine takes its part of the
`Book` as `contract.ChangeBook`, which also has `Place` (state.md §18.1), `Since` (the lists from one on) and `Ever` (whether a machine that left signed it).

**The order in which it is switched on:** the refusals of §6.1, the list, then changes, then commands. A machine without a list
refuses, it never falls back to believing the hub.

## 10. The machines in detail: what each one keeps

Sections 10 to 20 say who does what for §3, §4 and §5, step by step (D-1228 to D-1231). Shapes are in the form of
`contracts/ts/src`: `?` may be absent. `Id` is an id with its prefix, `B64` base64url without padding, `Ms` epoch milliseconds.

### 10.1 Files

In `~/.lunafold/state/trust/` (0700) on a computer, in `/data/state/trust/` (root's, 0700) on a server. Every file is 0600, is
written whole or not at all, and reaches the disk before anything acts on it. Nothing in this folder ever syncs or goes into a
log.

| File | On | Content |
|---|---|---|
| `key` | all | the seed of the day key, 32 bytes as B64, one line |
| `key.new` | all | the day key of a way in that is not over, with `values/key.new`, its seal key (D-1656). They count for nothing until `lists.json` has a list with them: that write is the moment, and then they take the place of `key` and `values/key`. A program that was ended in between does it at its next look |
| `yes` | a computer whose yes is a password | §13.4. `yes.new` beside it is the next one, until the newest list names its key (§13.5) |
| `lists.json` | all | `{"v":1,"workspace":Id,"me":Id,"lists":[Signed],"unsent"?:int,"had"?:int,"dropped"?:[{"id":Id,"name":string,"day":B64,"seal":B64}],"undone"?:[{"hash":hex,"old":MachineList,"new":MachineList}]}`: every list that it took, the oldest first. `unsent` is the number of the first one that the hub has not taken yet (§11.3). `had` is the number of the newest one that the hub had before it lost some. `dropped` are the machines that were taken off (§3.2): a new join writes other `lists` and keeps `dropped`. `undone` are lists of this computer that went nowhere, until the person has heard of it (§11.3) |
| `join.json` | a computer | what it bound itself to when it answered a join: request, `commit`, nonce and its list (§4.2, §15.3). An entry goes when it is `joinRequestTtlMs` away, before or after |
| `told` | a server | the moment of the last `lunafold runner trust` that went well (§17, 5): one that the hub refused for good starts again by it (machine.md §1.5) |
| `copy` | all | one line, the id of the machine that this one is a copy of (§1). It counts only while `me` of `lists.json` is that id |
| `news.json` | a computer | the words of §11.4 that nobody has seen yet |

- **A file that cannot be read or parsed is not taken for a missing one.** The machine then uses nothing that is signed and signs
  nothing. It changes no file and says `<file> cannot be read. Nothing was changed.` A join stops there too, before it makes a key.
- **`key` or `lists.json` is missing:** it makes new keys and asks to come in as a new machine, in the place of the one that it
  was (`was`, §15.2), also where its token still works. Until a list with the new keys is here it stays who it was: a no, a cut, a full disk or a hub that lied once take nothing. It never takes a list from the hub in their place. `lunafold status` says `This computer is on no list yet, so
  nothing syncs here. Your files stay here. Type: npx lunafold`, and that leads into the join, on the computer that made the hub too
  (D-1641).
- A machine whose own signed list no longer names it keeps `lists.json` and deletes `key`: a key that was taken off a list never
  comes back. A server deletes `values/key` too, once the given values are out of its files. On a computer `values/key` stays until
  it comes in again with new keys. Nobody seals a value for it any more.

### 10.2 A token goes to a key of the list

The token of a device opens the hub and proves nothing to a machine. So one rule gives it out, for each way in and after each
loss: **who signs with the day key that the newest list names gets a token.** `POST /v1/trust/token`, without a credential:

```ts
type TokenRequest = Signed        // purpose "token", with: "day"; text: TokenText {"host": string, "at": Ms, "nonce": B64 (16 bytes)}
type TokenAnswer = { token: string; device: Device }                                                            // 201
```

```json
{"format":1,"key":0,"by":"dev_…","list":2,"chain":"6a9f91ea98f63e42","with":"day","text":"{\"host\":\"lunafold.example.com\",\"at\":1798600000000,\"nonce\":\"…\"}","sig":"…"}
```

- The hub checks the signature with the key that its newest list has for `by`, `host` against its own, `at` against its own clock
  (`trustClockSlackMs`), and that `at` is later than in the last one that it took from this machine. `host` stands in it so that a
  false hub cannot use at the real one what it was sent. So a machine that knows the hub by an older address of it hears `signature`, and
  goes on with its token while that one counts.
- The token before goes on until the new one is used, at most `tokenRotationOverlapMs`.
- Refused: `401 unauthorized` with `reason`: `not_on_list` (and `lists`, up to the one that took it off, §11.1), `signature`, or `clock` (and `now`, the hub's
  time). A wrong signature counts as a wrong code (auth.md §10). After `clock` the machine asks once more with the hub's time as
  `at`: a wrong clock keeps nobody out, and the time proves nothing to a machine.
- **A machine asks for one** when it has none, also in setup's first look (architecture.md §4.2), and once after a `401` or `4401` that is no `device.copied`. A `401` to any request with the token that counts now closes the connection and opens it anew, so that the
  answer there decides: another program of this computer can have asked for a token, and the socket that is open would go on with the old one. For the same token it does so
  again only after `reconnectMaxMs`, doubled each time up to `trustAskAgainMs`. A Keychain that is locked then says nothing: the program looks again each `reconnectMaxMs`. After a no it stops,
  keeps its files, values, keys and its token (§3.5), and asks again at each start and every `trustAskAgainMs`.
- **The hub's devices are the machines of the newest list.** With a new list it makes the missing ones, with the id and the name
  of the list, and ends the token and the sealed copies of those that are gone, all in the transaction that keeps the list.
  `Device.name` and `kind` are the list's.
- **A machine that the hub alone has taken off** is a device again at the hub's next start, and gets a token when it asks (auth.md §13.2). A removal is a list.
- So no code that lets a machine in is left (auth.md §13), and after `--recover` or a lost token a machine of the list comes back
  by itself.

## 11. The list: routes, news and two at once

### 11.1 Routes

| Route | Who | Answer |
|---|---|---|
| `GET /v1/trust?after=<n>` | each device's token; the page; an admin token | `200 {"lists":[Signed],"more"?:true}`: those with a number above `after` (0: from the first one), in order, as many as fit into `trustAnswerMaxBytes` and always one. No list yet: `{"lists":[]}` |
| `PUT /v1/trust/{n}` with a `Signed` | a computer's token | `204`, also for the very same text once more |
| `GET /v1/join-requests/{id}/trust?after=<n>`, `PUT /v1/join-requests/{id}/trust/{n}` | a request with its claim (§15.1), open or `in`; the `PUT` only while it is open, for a list that the recovery key signed | as the two above; `GET` once it is `no` or `ended`: `410 expired` |
| `POST /v1/trust/token` | §10.2 | |
| `POST /v1/trust/new` with a `Signed` | the admin token of a recovery (§16.4), for one first list | `204`, also for the very same text once more; `403 forbidden {reason: "recovery"}` for another one, or without a recovery |

`PUT` is checked as a machine checks (§3.2), the signature too: a wrong list would end the token of every machine. In this order:

| Answer | When | What the computer does |
|---|---|---|
| `501 not_supported {capability: "signed"}` | the format or the key number is one that this hub does not know | the hub is updated first |
| `413 too_large {limitName: "trustListMaxBytes"}` | the text is longer | says so |
| `422 invalid_request {field, reason}` | the form of §2.1 or §3.1; `n` is not that of the address; a name, id or key twice; an id that an earlier list had for another key; `yes` on a server; no computer | a fault in the program: it says so and signs nothing more |
| `409 conflict {n, hash}` | `before` does not name the newest list, which is `n` with `hash` (`n` 0 and no `hash`: there is none yet). A list of the recovery key only needs a higher number | §11.3 |
| `403 forbidden {reason: "signature"}`, `{reason: "rights"}` | a signature is not good or one of two is missing; it is no yes (§3.2, §3.3); it brings somebody back | says "Your cloud account did not take this." |
| `409 invalid_state {state: "too_many", limit}` | more servers than `machinesMax` | "It has 16 servers. Remove one first." |

**Who hears of it.** Every device and page: `trust.changed`, without an id and an `ack`.

```json
{"v":1,"type":"trust.changed","ts":1798600000000,"n":8}
```

- **A machine asks from its newest number less one on,** so it sees whether the hub still has that one. When the first list that
  comes is another one, or none comes, it asks once more with `after=0`. `trust.changed` is a hint: a lower or an equal number
  changes nothing.
- A `401` to `POST /v1/trust/token` for a key that stood in a list and stands in the newest one no more has
  `details: {reason: "not_on_list", lists: [Signed]}`: those after `list` of the request, up to and with the first one without it, and
  never a later one. That one is enough to hear of its removal, without a token, and what came later is no longer its business: the
  names of the machines and folders since. A machine whose token ended asks there first (§10.2).
- **A server that waits for its yes to your files** and is on the list gets all of them: it has to follow the chain (whole-folder.md §2). To a
  device that the newest list does not name the hub answers `{"lists":[]}`.

### 11.2 Making one

A computer makes one list at a time and holds a lock on `state/trust/` for it. The page and `lunafold yes` use the same code.

1. It asks for the lists after its own and takes them. For a removal it also pulls to the head of the feed (state.md §18.8).
   Without an answer, or after `removePullMaxMs`, it goes on without, and the question says so (§18).
2. It writes the text: the newest list, the one change that the person was asked about, `n` + 1, `before`, `at`, this computer's
   own `folders` as they are now, and nobody who is in `dropped`. Nothing else changes, and a field that it does not know stays as it
   is.
3. It works out the words of the question **from the two texts**, by the same code as the news (§11.4). So the page can never say
   less than what is signed.
4. When the person presses the button it asks for the lists once more. Something new: the words are made again, with "My PC
   changed something a moment ago. Look again." Else the finger or the password signs this text.
5. It writes it down as `unsent`. From then on it counts on this computer, and what this computer signs still names the list before
   it (§2.1). It sends it, and takes `unsent` away once the hub has it.

### 11.3 When the hub does not take it

- **`409 conflict`:** another computer was quicker. This one gets that list. When it follows the list from before `unsent`, nobody
  else has seen `unsent`: it goes, the other one is taken, and it begins again at 1, at most `trustRetriesMax` times. The person is
  asked again at once, with the words of step 4. A list that does not check out changes nothing: §11.5. The list that takes the place can be one of
  the recovery code with the same number: all that it says counts, also whom it names as lost (§16.1). A list that the hub had once gives its place to no
  other, also when the hub lost it and gets it again (`had`).
- **When nobody sits there any more,** the person hears what did not go through, at the icon, in `lunafold status` and first of all in
  `lunafold yes`, until he answered: `Your last yes on this computer did not go through: a new recovery code. The one that you had before
  still counts, the new one opens nothing. Do it once more.` Or `a new key for your yes. The one from before still counts`, `gpu-box was
  not let in`, `a right was not taken back: gpu-box`, `a right was not given: gpu-box`. The words come from the difference between that
  list and the one that it followed. It is no news of another computer (§11.4). While a list with a new code is not at the hub:
  `Your new recovery code is not with your hub yet. Keep both codes until it is.`
- **A removal does not go with it.** The machine is in `dropped`, so it counts for nothing here from the first yes on, also after a
  restart and with nobody there. The question stays until it is answered (§12): `MacBook Pro is still on the list of your other
  machines: another computer changed it at the same moment. Here it counts for nothing already.` It has the button `Remove MacBook
  Pro` and no other one: whoever wants that machine back removes it and adds it again.
- **`413`, `422` or `too_many`:** the hub never takes it, so it goes, and the page says why. Only one that takes a machine away
  stays and is sent again: nobody undoes a removal by saying no.
- **No answer, a `403` or a `5xx`:** it is sent again until the hub has it: at each connection, and while one stays open after
  `reconnectMaxMs`, then after twice as long each time, at most `trustAskAgainMs` (D-1643). The background program does it, also for a list that `lunafold remove` made. The page says "It counts on this
  computer. Your other machines hear of it when your cloud account answers." After a removal it goes on: "Until then gpu-box still gets what is new." So a hub that refuses a removal cannot stop it here.
- **The hub's newest list is an older one of this computer's own chain,** with the same hash: its storage went back. `unsent` is that
  number + 1 again, and the computer sends its newer ones. A server sends none.
- **Who has heard of it:** a machine sends a report right after it took a list. The page and `lunafold machines` read it from `list` and
  `chain` of the last report that a machine signed (jobs.md §15.6), never from what the hub says. After a removal, for each machine that has not: `My PC has not heard of it yet.
  Open Lunafold there, or turn it off. Until then whoever has MacBook Pro and your Cloudflare account can use My PC, and through it
  your other machines.` A report whose time is later than this computer's clock and `trustClockSlackMs` never counts as the last.

### 11.4 The news

Each computer compares the list that it had with the one that it takes, and says each change that it did not make itself at
Lunafold's icon and in `lunafold status` (§12). It stays there until the person has seen it: `lunafold yes` says it in his terminal, a
click at the icon says it on the page, and both wait for his `OK`. What comes while he reads stays for the next time. `lunafold status`
alone has not shown it to him, since an agent can run that. A server
says none.

What can be taken back names its command, `Not you? Type: lunafold remove gpu-box`, with quotes around a name that a shell would cut.
It is left out once that machine is on no list any more: there is nothing to remove then.

| Change | Words |
|---|---|
| a new computer | `My PC joined. Not you? …` By the code: `My PC joined with the recovery code. Not you? …` |
| a new server | `gpu-box was added on MacBook Air. Not you? Type: lunafold remove gpu-box` |
| a machine is gone | `My PC was removed on MacBook Air.` |
| more values | `gpu-box may now use the .env values of search-model.`, all: `gpu-box may now use all your .env values.` |
| a new recovery code | `A new recovery code was made on MacBook Air. The old one lets nobody in any more. Not you? Type: lunafold remove "MacBook Air"` |
| another yes key | `MacBook Air has a new key for your yes. Not you? …` |
| a server of the list gets the files | `gpu-box now gets your whole folder.` |
| less of anything | `gpu-box may do less now.` |
| its own `folders` alone | nothing |
| any other difference | `The list of machines was changed on MacBook Air. Not you? …` |

Where the code signed the list, the last words of a new code and of any other difference are `Not you? Make a new recovery code: lunafold yes
--new-code`: no machine can be removed for it.

### 11.5 Two lists

A list that the machine's own chain does not lead to, though it follows one that both have, with a good signature: the same number
with another hash, or a higher one that does not come after its newest. Whatever else the hub sends is no list at all (§3.4). The
other one is no list for this machine: it goes on with its own, takes none of the other chain, and says it, a server in
`lunafold machines`:

`Your cloud account has another list of machines than this computer, so changes that name it are not used here. No file was
changed. Add this computer again here: npx lunafold`

- **`npx lunafold`** then is an ordinary join (§15): the number says that the list which comes is the one of the computer in front of
  him. When none is on, the recovery code does it (§16). His files stay where they are. It comes in as a new machine, and the page
  says how to take the old one off: `lunafold remove "MacBook Air"`.
- **A join never brings back whom this computer dropped** (§3.2). A list that names one of them ends the join before the number, `no`
  with `person`: `MacBook Pro is on the list of New Mac, and you removed it here. Remove it on New Mac first, then type once more:
  npx lunafold`. With the recovery code it does not come along, and the page names it (§16.1).
- A server on the wrong side is added again from a computer on the right one (§17).
- No command says "my list is the right one": the computer that says it would only be another one that can be wrong.

## 12. What waits for a yes

A question lies on the computer that shows it, in the memory of its program, and is made again from what is there after a restart.
**None comes from the hub, and no machine ever acts on one.** On each computer of the list with a yes key:

| Question | Made when |
|---|---|
| a computer wants to join | the hub says that a join is open and its `commit` is there (§15.2) |
| `.env` values for a server | the signed report of a server has a job that waits for `env` (jobs.md §15) **and whose start this computer signed**: the project is the one of that start, never one that the server names. The program that signs such a start notes it before it sends it (`state/asked/<jobId>.json`, config.md §1) |
| `.env` values for a computer that somebody else manages | `lunafold values bring` there (values.md §12.4) |
| many deletes | this computer holds them back (state.md §18.7) |
| what `here` allows (§5.1) | its command ran where nobody could say yes, or somebody clicked "Sync it" at the icon. At most `hereWaitsMax` wait, and the same thing asked twice is one question. One more is refused, `409 queue_full`: `20 questions wait here already. Answer them first: lunafold yes`. None that waits ever goes for another one. It goes with a restart: the change of a server still waits in `lunafold review` |
| a machine that was removed here and is on the newest list all the same | it is in `dropped` and in the list (§11.3) |
| a new server, a removal, a new code, `lunafold values allow` | the person's own command here: it asks at once, and nothing waits after it |

- **Where it is seen:** `lunafold status` has one line for each, `My PC wants to join. To answer, type: lunafold yes`, the oldest
  first, and Lunafold's icon has one line above all others: the words of the one thing, or `2 things wait for your yes`. A click on it
  opens the page. Both stay until the question is answered or over. There is no notice of the system.
- `yes` of the daemon's status (config.md §3) has them, and what the person has not seen of §11.4. The daemon makes it from this
  computer's list, files and notes. It asks the hub for reports only while a start is noted that can still wait, every
  `jobProgressMs` at first and at last every `runRetryMaxMs`.
- **`lunafold yes`** asks all of it, one after the other, the kind of the oldest first. When the background program does not run, it asks
  what the files here say and ends with `Lunafold does not run on this computer, so more can wait than it knows. To start it: lunafold
  daemon start`, never with `Nothing waits for your yes.` On a computer that was taken off the list it says that and how to come back.
- **The icon is named only where it is:** the program that shows it holds a lock on `state/icon`. On a computer without it, on a
  server and over SSH the words name the command alone.
- The first answer counts. Elsewhere the question goes when the new list is there. A terminal in which somebody types a password at
  that moment says `This question is over. Press Enter.`, shows nothing of what is typed until then, and drops it.
- **After a no** the same question for the same job does not come again: its note goes. The job goes on waiting there, and the answer
  names the command that ends it.

## 13. The page for a yes

### 13.1 Opening it

- **Port:** the program asks the system for a free port and takes it only when it can listen there on `127.0.0.1` and, where the
  system has it, on `::1` too. Else a program of somebody else could answer for `localhost` on the other one.
- **The address stands in no list of processes:** the program opens the browser in the way in which setup opens the link with a
  setup code (auth.md §3).
- **It opens** when the person clicked the line at the icon, or typed `npx lunafold`, `lunafold yes` or a command that needs a
  yes in a terminal. Under an agent it does not open: the caller has no terminal, or one of the variables is set that agents set for
  what they start, `CLAUDECODE`, `CODEX_CI`, `GEMINI_CLI`, `OPENCODE` and `QWEN_CODE` (one list, in the program and in setup). Then one line more says
  why, since a person's own terminal can have it from the program that opened it: `This looks like an agent's shell (CLAUDECODE is set).
  Open a new terminal window and type it there.` The command names
  itself, `this needs your yes. Run it in a terminal of your own: lunafold remove gpu-box`, and exits 2. Where a question waits for it
  (§12), it names the icon and `lunafold yes`, and exits 1. An agent that hides from that gains nothing: it has no finger.
- One page for one program that asks (D-1413). It shows its questions one after the other, the oldest first.
- **After a click at the icon no terminal is there to read.** So what a terminal would say at the end stands on the page, with an `OK`:
  why a yes did not go through, and that the list of questions could not be read.
- It closes `yesPageTtlMs` after the last answer or opening. The question stays.

### 13.2 Routes on `http://localhost:<port>`

`<s>` is the secret. Another path, method or `Host`, and a `POST` without the page's own `Origin`: `404` with an empty body. Every other
answer has the header `Lunafold-Page` (§5.2).

| Route | Answer |
|---|---|
| `GET /<s>` | the page, one HTML file with its script and style. `Content-Security-Policy: default-src 'none'; script-src 'nonce-…'; style-src 'nonce-…'; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`, `Cross-Origin-Opener-Policy: same-origin`, `X-Content-Type-Options: nosniff` |
| `GET /<s>/next` | `200 YesQuestion`, or `204` when nothing waits |
| `POST /<s>/press` with `{"id","do"}` | `200 {"options"?: …}`: what the browser hands to the passkey (§13.3), made now; without `options` for a password or a click; `409` when the words are others by now: the page gets the question again |
| `POST /<s>/answer` with `YesAnswer` | `200 {"said": ""}`: the sentence that says what is done comes as the next question, without buttons, once the hub was asked; `403` for a yes that does not check out: "That did not work. Nothing was changed."; `409` as above |

```ts
type YesQuestion = {
  id: string; title: string; lines: string[]; asked?: string
  code?: string                    // the recovery code, on the page that shows it
  field?: string; twice?: true     // the words over a field for a password or the code; asked for twice
  buttons: { do: string; text: string; need: "passkey" | "password" | "make" | "click" }[]
}
type YesAnswer = { id: string; do: string; passkey?: PasskeyYes; password?: string; twice?: string; made?: MadeKey }
type MadeKey = { id: B64; clientDataJSON: B64; authenticatorData: B64; publicKey: B64 }          // publicKey: SPKI, as the browser gives it
```

```json
{"id":"q3","title":"Let gpu-box use the .env values of search-model?","lines":["6 values in 2 files. Everything that runs on gpu-box can read them."],"asked":"Claude on this computer asked at 14:02.",
 "buttons":[{"do":"this","text":"Only search-model","need":"passkey"},{"do":"all","text":"All my .env values","need":"passkey"},{"do":"no","text":"No","need":"click"}]}
```

Each yes button signs a text of its own. The program keeps the text of the press in memory, uses it once, and drops it with the
next press. An answer names no text: the page never sends what is signed.

### 13.3 The passkey

- **Making one** (`need: "make"`), the options for `navigator.credentials.create`:

  ```json
  {"rp":{"id":"localhost","name":"Lunafold"},"user":{"id":"<32 random bytes>","name":"My PC","displayName":"Lunafold on My PC"},
   "challenge":"<32 random bytes>","pubKeyCredParams":[{"type":"public-key","alg":-7},{"type":"public-key","alg":-8},{"type":"public-key","alg":-257}],
   "authenticatorSelection":{"authenticatorAttachment":"platform","residentKey":"discouraged","userVerification":"required"},
   "attestation":"none","timeout":120000}
  ```

  `timeout` is `webauthnTimeoutMs`. The program checks `type` `webauthn.create`, its challenge, the origin with its own port, no
  `crossOrigin`, the hash of the RP ID, the flags for present, verified and a new key, and the AAGUID, bytes 37 to 52 of
  `authenticatorData`. The list gets `{"kind":"passkey","id":"…","key":"<SPKI>"}`.
- **No `excludeCredentials`:** a system can bring the passkey of one computer to the other. Each computer makes its own all the
  same, with a random `user.id`, since no two machines of the list have the same key. A yes needs the day key of its own computer
  beside it (§2.1), so a passkey that travelled gives none elsewhere.
- **Asking one,** for `navigator.credentials.get`:

  ```json
  {"rpId":"localhost","allowCredentials":[{"type":"public-key","id":"<of this computer>","transports":["internal"]}],
   "userVerification":"required","challenge":"<SHA-256 of the signed bytes>","timeout":120000}
  ```

  The checks are those of §5.3, by one function for this page and for a yes in a list. It takes ES256, EdDSA and RS256, by the
  kind of the key in the list.
- **Not a passkey of the system,** or none, or the person closed the question of the browser: the page says "This browser cannot
  ask for your finger or your computer's password here. Choose a password for your yes on this computer.", with a field for it,
  twice. Where a passkey of this computer does not answer it says: `Did you make your yes in another browser? Open this address there.`, with
  the address to copy, and names `lunafold yes --new-key` (§13.5).

### 13.4 The password

`state/trust/yes`:

```json
{"v":1,"id":"dev_…","public":"<32 bytes>","salt":"<16 bytes>","passes":3,"memoryKib":65536,"lanes":4,"nonce":"<12 bytes>","box":"<48 bytes>"}
```

- `box` is the seed under AES-256-GCM with the key of Argon2id (§5.3). The additional data are the bytes of §2.1 for the purpose
  `yes-key`, by `id`, list `0`, with the parts `public`, `salt`, `passes`, `memoryKib`, `lanes`. A reader refuses numbers above
  four times those of config.md §9, so a changed file cannot stop the computer.
- A password has at least `yesPasswordMinChars` characters, counted and used in NFC (`x/text` is there already), and is not the
  name of the computer or of the workspace. The page says how weak a short one is: "A program on this computer can try many. Four
  words are good."
- The seed and the password are in memory for one signature.
- **`lunafold yes`** shows the same questions in the terminal, one after the other, with the same words. The button's text is
  typed as a number. A yes asks `Password for your yes on this computer:` on `/dev/tty` (Windows: `CONIN$`), not shown. Without a
  terminal it does nothing and exits 2. On a computer whose yes is a passkey it opens the page; without a screen it says `this
  computer's yes needs its screen. Say it there, or on My-PC. Or make a password for it here: lunafold yes --new-key`.
- **`lunafold yes --waiting`** is for setup: it asks what waits now and says nothing where nothing does.

### 13.5 The key for the yes is gone

Another browser, a new system or a forgotten password: this computer has no yes any more. Everything else goes on. Every yes can
be given on another computer of the list. To have one here again: `lunafold yes --new-key` makes a new key (§13.3 or §13.4) and
signs the list that names it with the old key where it still works, else, with `--code`, with the recovery code. Until that list is
there a new password key lies in `yes.new`, so a cut never costs the old one. Without both, add this computer again (§15): another
computer says the yes to that. The page names the first way where a passkey does not answer. The question for the code names the last one
where another computer is on the list: `On another computer of yours, type: lunafold remove "MacBook Air". Then here: npx lunafold`.

### 13.6 The words

The program writes them from its list, its files and the text that is signed. A name is shown in quotes when it could pass for a
sentence (jobs.md §14). `asked` is there when an agent did: `Claude on this computer asked at 14:02.`

| Question | Title and lines | Buttons |
|---|---|---|
| a computer joins | §15.3 | |
| a new server | `Add gpu-box?` `It gets your whole folder, 48 GB, but no .env values. What runs there can change your files. Projects that you keep on one computer stay out.` | `Add gpu-box`, `No` |
| `.env` values | `Let gpu-box use the .env values of search-model?` `6 values in 2 files. Everything that runs on gpu-box can read them.` | `Only search-model`, `All my .env values`, `No` |
| many deletes | state.md §18.7 | |
| a server's change to a protected file | `Take the change of shop/.vscode/tasks.json from gpu-box?` `Programs on this computer act on this file by themselves, so it waits for you.` `To see it first, type: lunafold review` For a delete: `Delete shop/.vscode/tasks.json here too?` `It was deleted on gpu-box.` | `Take it` or `Delete it`, `No` |
| "Sync again" | `Sync own again?` `It goes to your hub and to all your machines.` Where another computer keeps it: `… to all your machines but MacBook Air.` | `Sync it`, `No` |
| `lunafold jobs on` | `Let your other computers run commands on this computer?` `What they start here can read and change all that you can.` | `Let them`, `No` |
| `lunafold spaces allow-secret` | `Sync the files that ".env.shared" names?` `Their names look like secrets. Your hub can read them, and your other computers get them.` `Now: shop/.env.shared.` | `Sync them`, `No` |
| many changes of a server that the hub holds, `lunafold sync confirm <id>` | `Take the changes of 1,240 files from gpu-box?` `They go to all your machines.` `The older text stays as a version for 30 days.` For deletes: `Delete 1,240 files on all your machines?` `gpu-box deleted them.` `You can bring them back for 30 days.` | `Take them` or `Delete them`, `Not now` |
| `lunafold values bring`, where the list gives them already | `Bring your .env values to this computer?` `Others can read what is on this computer.` | `Bring them`, `No` |
| `lunafold open`, when it needs a code | `Let a browser on this computer make a passkey for your page?` `With the passkey it sees your machines, your files and your jobs, from anywhere.` | `Let it`, `No` |
| remove | §18 | |
| a new recovery code | §16.3 | |
| less | `Take the .env values of search-model away from gpu-box?` | `Take them away`, `No` |
| this computer's folders are others than its list says, as one more line of any of these | `This computer's folder is /Users/ana/dev.` | |

`No` is always a click. Less comes from `lunafold values take-back <server> [<project>]`.

### 13.7 The page of the hub (D-1612 to D-1614)

`lunafold open` and `Open Lunafold`, the first item below the lines at the icon, open the page of the hub (auth.md §13.1).

- **The command asks for the person's yes before it asks the hub for a code:** purpose `here`, kind `open-page`, with nothing but its random number. An
  agent can type the command too, with a `PATH` and a browser of its own. The words: `Let a browser on this computer make a passkey for your
  page?` `With the passkey it sees your machines, your files and your jobs, from anywhere.` `Let it`, `No`. The command itself
  reads the answer, so this is a guard as strong as that of `jobs-on`: a program that runs as the person can read the computer's token itself.
- **Without a terminal of the person** it exits 2, opens nothing and asks the hub for no code. It says `this needs your yes.`, then
  `Click Open Lunafold at Lunafold's icon, or run it in a terminal of your own: lunafold open`. Where no icon runs, or where the hub has a passkey already, the command alone. Nothing waits after it.
- **The click needs no yes:** it is the person's, the icon runs in the environment that the background program gives it (config.md §7),
  and the browser asks for the finger when it makes the passkey. When the page does not open, the icon's status line says why.
- **On a PC and on Linux** a file that only the user can read sends the browser on (§13.1). The command waits until the hub has a new passkey
  and takes the file away, after a minute at the latest. One that a program left, since it ended before that, goes the next time: when a page opens, and
  when the icon starts. On a PC the opener is `rundll32.exe` in the folder that Windows itself names, never one of the `PATH`.

## 14. The first computer

`npx lunafold`, after the sign-in to Cloudflare, the upload of the hub and the look at the folder:

1. Setup calls `POST /v1/bootstrap` as today. From the answer it takes the ids of the workspace, the space and this computer. They
   are names; no key comes from it.
2. The program makes the day key and the seal key, then 20 random bytes in memory. The local page shows the code with `Copy` and
   `Save as a file`: `This is your recovery code. It opens your .env values and lets a new computer in when all others are off.
   Keep it where you keep your passwords. Lunafold cannot show it again.`, `Only this code counts from now on. If you saved one before, throw it away.`, and the line of §4.3. The button is `I saved it`.
3. The button makes the yes key (§13.3).
4. List 1: this computer, the space, the recovery keys, no `before`; signed by the recovery key, `by` `recovery`, `list` `1`.
   It is written as `unsent` first, then sent (`PUT /v1/trust/1`). Only then the bytes of the code go from memory, and the program
   begins to send files, each one signed.

- **Cut before list 1 is written down,** also after the button: nothing counts, and the next run shows a new code. Its line says that the
  one from before is for nothing. Cut after it: the next run sends the same `unsent` text, and the code that was saved counts.
- **`409 conflict` at list 1:** somebody else began. This one stops, keeps nothing of its list, and says `Another computer began
  here: MacBook Air. The code that you just saved counts for nothing: throw it away.`, and `is it yours? Then run npx lunafold again. If not,
  somebody is in your Cloudflare account: change its password`. It never goes on as a join by itself: the name is the hub's word.
- **Without a screen:** the code and the question for a password go to `/dev/tty`. Where there is none, or under an agent, setup
  says it before it uploads anything: `Run npx lunafold in a terminal of your own. It shows your recovery code.`, exit 2.
- **The page of the hub needs no passkey here** (auth.md §13): it asks for one when it is opened for the first time.

## 15. Another computer

### 15.1 Its request

`npx lunafold` finds the hub through the Cloudflare sign-in and asks with `POST /v1/join-requests`, as in auth.md §4.7 with `via`
`account`: its proof and the hash of a claim, without `numberSha256`, `sealKey` and `name`.

```ts
type JoinOpenResponse = { requestId: Id; host: string; expiresAt: Ms; deploymentId: Id; deviceId: Id }
```

- **No token.** The request with its claim opens its own steps and the two routes for lists below it (§11.1). It opens no file. The
  token comes by §10.2, once a list names the key of this computer.
- **Each join makes the hub begin anew,** so all lines of the workspace are cut for about a second and come back by themselves.
- `deviceId` is `dev_` and the ULID of the request. A request lives `joinRequestTtlMs`. A new number is a new request.
- A computer that was here before asks in the same way, with new keys (§10.1, §11.5).

### 15.2 The steps

The hub is a letter box: it keeps the first text of each step and hands out all of them.
`PUT /v1/join-requests/{id}/steps/{step}`; the new computer (`N`) has the header `Lunafold-Claim`, the other one (`T`) its token.

| `step` | By | Body | Taken after |
|---|---|---|---|
| `commit` | N | `{"name":string,"day":B64,"seal":B64,"commit":hex}` | the request |
| `answer` | T | `{"list":Signed,"nonce":B64}` | `commit` |
| `open` | N | `{"nonce":B64}` | `answer` |
| `ready` | N | `{"ready":Signed}`: purpose `join-ready`, text `{"yes"?:{…},"folders":{"spc_…":"/Users/ana/dev"},"apart"?:"managed"\|"shared","was"?:Id}` | `open` |
| `no` | N or T | `{"why":"number"\|"person"\|"code"}` | any |

`204`, also for the same body again; `409 already_resolved` for another body; `409 invalid_state {state}` out of order;
`410 expired`; `401 code_invalid` for a wrong claim. `GET /v1/join-requests/{id}`, with the claim or a computer's token:

```json
{"state":"asks","expiresAt":1798600600000,"deviceId":"dev_…","on":["MacBook Air"],"icon":["MacBook Air"],"steps":{"commit":{"name":"My-PC","day":"…","seal":"…","commit":"…"}}}
```

`state`: `asks`, `in` (a list names `deviceId` with that `day`), `no`, `ended` (its time is over, or a later list took that computer off). **A request that is over reads nothing more:** with `no` and `ended`, `on` and `icon` are empty and `steps` has at most the `no`. The rest is shown and decides nothing: `on`, the
computers that are on and may say yes; `icon`, those of them where Lunafold's icon can be, a Mac or a PC; `answeredBy`, the id behind `answer`; and with `in` the space with `place`, `madeOn` and
`madeAt`, where its folder lies and when it was linked, and the `plan` of the Cloudflare account.

**`was`** is the id that this computer had. It sends it only when its own day key is gone, and the list that came (of `answer`, or the newest one of the hub) still names that id with the day key that this computer had: after
`--recover` the id can be another computer's. A
copied disk sends none, also when it has its new keys already (`state/trust/copy`, §1): the other copy goes on under that id. `T` never takes itself off for it.

Both sides ask every
`joinPollMs` while the question is open. `joins.changed` goes to every computer and page with each step, and a computer finds the
open requests in `joins` of `GET /v1/status`. It looks there after each `welcome` too, so a lost message costs nothing.

```json
{"v":1,"type":"joins.changed","ts":1798600000000}
```

### 15.3 What each side does and shows

1. **N** sends `commit`. While there is no `answer` it says `On MacBook Air: click Lunafold's icon, or type: lunafold yes`, and only
   `On MacBook Air: type lunafold yes` where none of them is in `icon`. Under it stands one more way, `No computer is on? Use your recovery code` (§16.1). When `on` is empty that one stands first, with `Your hub says
   that no computer of yours is on. Is one on? Open Lunafold there: that is the safer way.` The names are the hub's word: only those
   that a list could have are shown, at most five, else `your other computer`.
2. **T** says `My-PC wants to join.` at its icon and in `lunafold status`. **When T is the only computer in `on`, its daemon answers at once,** the first request
   in each `joinRequestTtlMs` and no other, and keeps in `join.json` what it bound itself to. So the number is there when the
   person comes. Else, and for each further request, T answers when the person opens the question. `answer` has T's newest list
   and a new nonce, once for each request. A computer whose connection ended with the hub's own restart is still in `on`. A second
   computer whose person opens it gets the `409`: `This is open on MacBook Air.`
3. **N** reads the list's form, that its workspace is the one of the request and that it names nobody whom N dropped (§11.5), and
   sends `open`. It does not know the list to be true: the number says so. Then it makes its yes key and sends `ready`.
4. **T** checks `commit` against `day`, `seal`, `name` and the nonce, and `ready` with that `day`. Wrong: `no` with `code`, and
   `Something changed what your computers sent to each other. Nobody was let in.`, with the advice to try once more, and to change the
   password of the Cloudflare account if it happens again.
5. **N shows the number:** `739 815` `On MacBook Air: click Lunafold's icon, or type: lunafold yes` `Does it show the same number? Say yes there, and here.`
   `Only its own window counts: the address begins with localhost, and it asks for your finger or password. A number on any other page
   is false.` with `The same` and `Not the same`. **T**, when the person opens it: `Let My-PC in?` `Does My-PC show 739 815 too? If not, say No.` `It gets your projects and their .env values, and
   can start commands on your machines.` with `Yes, let it in` and `No`. The two may be pressed in any order.
6. **T**'s yes signs a list with N: `kind` `computer` and `values` `{"all":true}`, or `{"only":[]}` with `apart` (values.md §12.4). With
   `was`, and only when that id is a computer of its list, the old one goes in the same list, and the page says `It takes the
   place of My PC from before.` That is a removal like any other: the pull first, then signed again (§18). A name that is taken
   gets a 2 behind it.
7. **N** waits for `The same` and for `in`. Then it gets the lists after the one of step 2, less one: the first has to be that very
   text, and each next one has to follow by §3.2, up to the first that names N's own id with N's own keys. It writes
   `lists.json`, gets its token, and begins. Anything else: it takes nothing, and says
   `MacBook Air said yes, but what came here is something else. Nothing was changed.`

**A cut after the yes** costs no second machine. N keeps the keys of this join until a list that it took names them. At the next `npx
lunafold` it asks with the same keys, finds them in the list of `answer`, and sends `ready` without `yes` and `was`. Both show the
number once more, T signs nothing, and N takes the lists as in 7.

**When T took N off in between,** as the words below ask for, these keys never count again. So N looks once into the lists of the hub, before its
first step: an older one names its keys and the newest does not, and it makes new ones (D-1717). A hub that lies about it costs nothing,
since new keys never harm. T says `My-PC is in.` only when its newest list names N with these keys. Else it ends the request with `no` and says
`Nobody was let in: that computer was taken off your list before, and it came with the same keys.`

`Not the same` or `No` on either side ends the request on both: `The numbers were not the same, so nothing was changed here. Did you
say yes on MacBook Air? Then remove My-PC there.`, on T `The numbers were not the same, so nobody was let in.`, or `MacBook Air said
no.`

### 15.4 What a tester breaks here

A hub that gives T another key, another name or another nonce; that gives N another list, a list of another workspace or an older
one; that sends `open` before `answer`; that keeps `ready` and shows T a made one; that says `in` without a list; that gives N a
next list that a key outside of the first one signed; that opens ten requests in a minute, of which T answers one. Each time the
numbers differ or a check fails, no list names a key that was not on N's screen, and N has not one file more.

**A removed machine that the hub brings back:** it answers a removal with `409` and another computer's list; it shows a computer that
joins again, or one with the code, the list from before the removal. After a restart too, the removed machine counts for nothing on
each computer that dropped it, no list that is signed there names it, and a computer that joins with the code and never knew it shows
its name before the list is signed. With the code no server gets a `.env` value before a new yes.

## 16. The recovery code

### 16.1 Letting a computer in

Only when no computer of the list is on, or the person chose it. N has its request (§15.1).

1. The person pastes the code into the local page of `npx lunafold` or, without a screen, into its terminal. It goes nowhere else. The
   program reads it by §4.3; not 32 characters after that: `A recovery code has 32 letters and digits. This one has 31.`
2. It works out both keys, asks for all lists from the first one (§11.1), and looks for the first list that names the code's `sign`
   key and is signed by it (`with: recovery`, or `recoverySig` for a code that came later). From there it goes on by §3.2.
3. The newest list names the same key: good. An older one names it:
   `this is an older code: a newer one was made since`. None: `this is not the code of this workspace`.
   The two last ones change nothing.
4. **It shows who comes along,** since the hub can show an older list, with a machine on it that he removed since:
   `These machines come along: MacBook Air, since December 1; MacBook Pro, since May 4, 2025; gpu-box, since December 30. Did you remove one of them, or lose it? Take it out here.` There is
   one button for each name, `Take out MacBook Pro`, and `All of these are mine`. The computer that this one was before has no button: it goes by itself (6). Whom he takes out stands in the new list no more
   and goes into `dropped`; nobody else leaves, `was` neither. Whoever is in `dropped` already is out before he looks: `MacBook Pro
   was removed here, so it does not come along.` **For each one that he takes out it asks why,** since the list looks the same in both cases and only
   he knows: `Take out MacBook Pro`, with `Did you take it out before, also because it was lost or stolen? Then nothing of it comes here.` and `Is it lost or
   broken now? Then what it wrote until now comes to this computer.` The buttons are `I took it out before`, `It is lost or broken now` and `Back`.
   After the first one it asks once more, with `Leave them out` and `Back`: `Then files that only MacBook Pro had sent do not come to this computer.
   You cannot change that later.`
5. N makes its yes key, then a list with itself as in §15.3, 6, signed by the recovery key, `by` `recovery`, and sends it. **In it
   each server has `values` `{"only":[]}`:** an older list can name a right that he took back since. The first job that needs them
   asks once more (§12). Whom he lost stands in its `lost`. `409`: once more from 2; the person is asked only about names that he has not seen.
6. It opens the values (values.md §12.3), then the code and both keys go from memory. The computer that this one was before goes
   when this one has its first copy, by a question here (§18). One line stays until another machine was on and compared (state.md
   §18.10): `No other computer was on, so nobody can say whether your cloud account shows the newest state.`

**What a lost machine wrote** (D-1672). When the only computer is gone, nobody was there to take what it had sent, and without more its files
and values would be gone with it. So its changes count once more on every machine that takes this list, until that machine
has looked at everything that the hub has (state.md §18.8), and so do the values that it sealed for the code (values.md §12.3). `contract.LostSince`
says of whom: of the lists that the code signed since this machine looked the last time. For one that comes in later with the code, the lost ones
of up to `historyRetentionDays` before count too, since the first new computer can have broken before it was done. No command of a
lost machine counts, and no delete of a lost server. After the wrong
answer `I took it out before`, `lunafold restore <path>` puts a file that the hub still has into `kept/files/` (state.md §18.9). It takes no path in a `.git`,
so branches and commits that only the lost one had stay out of reach.

**`lunafold yes --code`** on a computer of the list does one thing: it opens the `.env` values that only the code can open, also after a
join that was cut in 6. It signs nothing, and an older code of this workspace is good for it too (§16.3). On a computer that is on no
list it says `This computer is on no list yet. Type: npx lunafold`. Each sentence that says that values could not be opened names it: at the end of a
join with the code, for each file that did not come back, and after a new code.

### 16.2 What it signs

Only a list. Never a change, a command or a value. A list of the code may do all that a yes may. It brings nobody back that a machine
saw dropped (§3.2, 5): such a machine keeps its own list and says so.

### 16.3 A new code

`lunafold yes --new-code`, in a terminal. The local page shows the new code as in §14 with `I saved it`, with other last words: `It counts
after your yes. Keep the one from before until then.` It opens also where the yes is a password: a code in a terminal stays there for
whoever reads it later. Then comes the yes, `Use the new recovery code?`, with `Say yes only if you saved this code yourself just now.` The list has the new public halves; `sig` or `yes` is the yes, `recoverySig`
the new recovery key over the same bytes. With the old code the old recovery key signs in place of the yes. After it
`The new code counts. Your old code lets nobody in any more.` While the hub has not got the list: `Keep both codes until this is with your
hub: lunafold status says when.` (§11.3). Then `Throw it away.`, or with another computer on the list `Keep the old one until all your
computers were on: it opens the .env values that only they have.`

The values are sealed for the new one by each computer, file by file; the hub drops a copy for the old one only when the same file
has one for the new one. So a value that only a computer has which is off stays readable with the old code until then:
that is why the page says to keep it.

### 16.4 No computer and no code

`npx lunafold --recover` (auth.md §6 and §13.3). It asks first: `Do you have another computer
in this workspace, or your recovery code? Use that instead: npx lunafold. Without them your .env values are lost.` `I have neither. Go on?` Then, after the redeployment
of the hub:

1. The local page says `These files are from your cloud copy. Nobody can prove that they are as you left them.` and shows a new
   code as in §14. Its button makes a new yes key. A list with `n` 1, no `before` and this computer alone, signed by the new
   recovery key.
2. `POST /v1/trust/new` with it. The hub puts the lists of before aside for good and begins anew. **From `POST /v1/bootstrap {recover}` on the
   lists of before count for nothing** (D-1716): who is on one gets no token, `401 not_on_list` with no lists, and a list that follows them is
   refused, `403 forbidden {reason: "recovery"}`. This computer has the id of the first one of before, which can be in other hands. So the new list ends all
   that was made in its name until then: setup codes, passkeys with their sign-ins, its line, and every token but the one that the recovery itself gave. With that the right of the recovery's admin token is over, also when it is changed for another one: it begins no second list and ends no passkey.
3. The files come and are signed again: state.md §18.8. What is on this disk with another text stays, and the hub's one is put
   beside it.

- **A machine of the old chain** gets no token any more, or lists that do not follow its own, and changes nothing. `Your cloud copy
  does not know this computer any more. Your files stay here. Did you set it up again with npx lunafold --recover? Then join it
  here: npx lunafold`. It joins as in §15, with a new id and new keys, drops every stamp that it knew (state.md §18.3), and sends
  what only it has.
- The sealed copies for the old code and the lists that were put aside stay at the hub. Nothing in this version opens them.

## 17. A server, over SSH

`npx lunafold` on a computer of the list, with an address, or `npx lunafold add user@server`:

1. The look and the install are those of machine.md §6. No code goes along. The runner makes both keys at its first start, before
   it asks the hub for anything. Without a list it stays up, takes and sends nothing, and `who` says `state=waits`.
2. `docker exec <container> lunafold runner keys` over the same SSH:
   `{"v":1,"day":B64,"seal":B64,"hostname":string,"workspace"?:Id,"device"?:Id}`, the two last ones when it has a list. Its `day` is
   in the newest list already, with `files` `all`: nothing is signed, go on at 5. In the list without `files`, 3 asks `Give gpu-box your
   whole folder?` and 4 signs `files` `all` for that same machine. **Its `day` is in `dropped` of this computer:** it was removed while it
   was off and has not heard of it. Then `lunafold runner keys --new` makes it forget both keys, make new ones and wait for a list,
   as after a removal (§18), and answers as above. `runner keys` does the same by itself when the server knows that it was removed,
   or that it runs on a copy of another server's disk ("A copied server", below).
   **Its `workspace` is another one than this computer's,** as after a hub that was made new under the same address: nothing is asked
   and nothing is signed. `gpu-box belongs to another workspace of Lunafold. To move it to yours, run this first. It deletes the Lunafold
   there, with its files:`, and the command is that of `other_hub` (machine.md §6.3).
3. The question of §13.6, with the size of the folder and the room on the server from the look. Without enough room nothing is
   asked and nothing is signed: `gpu-box has 20 GB free, and your folder needs 48 GB. It was not added.` When the hub does not say the
   size, the question has `The size of your folder is not known now.` in the place of both numbers, and all its other words. The size is
   `folder.bytes` of `GET /v1/status`, which counts no private project (whole-folder.md §3). The name is that of the
   address or `--name`, else `hostname`; one that is taken gets a 2 behind it.
4. The yes signs a list with the server: a new `dev_` id that this computer makes, `files` `all`, `values` `{"only":[]}`.
5. `lunafold runner trust` over SSH, on its input `{"workspace":Id,"device":Id,"list":Signed}`. The runner takes it when the list
   names its own `day` for `device`, in the place of any check of a chain: whoever has root there may say whom it trusts. A list
   of another workspace: machine.md §1.4, "Another hub". It answers `{"ok":true}`, or `{"ok":false,"reason":"not_me"|"form"|"older"|
   "dropped","name"?:string}`, and the add stops with that. `older`: it has this very list and a newer one after it, so this computer
   goes by an old state: `gpu-box has a newer list of your machines than this computer. Open Lunafold here, wait until it is in sync,
   and add it again.` `dropped`: the list names a machine that the server saw taken off, `name`: `gpu-box heard that MacBook Pro was
   removed, and here it is still on your list. Remove it here first: lunafold remove "MacBook Pro"`.
6. The runner gets its token (§10.2) and connects. The add ends when the hub shows it `ready`, as today.

- **A cut between 4 and 5** leaves a server in the list that never came. `lunafold machines` shows it as `Offline`. The
  next add finds its key in the list and goes on at 5.
- **`.env` values:** the add does not ask. The first job that needs them does (§12).
- **A copied server** (D-1684), as when somebody clones a machine at his cloud: the one that comes second hears it from the hub, notes it
  (`copy`, §10.1), ends all that it runs, and says `this server runs on a copy of gpu-box. Add this one anew on a computer with npx
  lunafold add`. It stays up and waits as in 1, with `state=waits`, also after a restart and while the other one is off: else it had that
  one's place as soon as that one starts again. Its keys, its token and its files stay as they are, for so far it is only the hub's word.
  When the owner's `add` asks for its keys, it deletes what only the first one may use, that is the token, the leases and the claim, and
  makes new keys. Then all goes on as for any new server: the question, an id and a name of its own, `values` empty, so the values that
  the first one was given leave its files (values.md §12.5). What only it had goes up. The first one keeps its keys, its place on the
  list and its files. **Which one is the first?** The one that the hub has at the moment: nothing on two equal disks tells which one
  was made from the other. An `add` before the server heard of it, in its first `duplicateCheckMs`, takes it for the first one and
  changes nothing; the next `add` makes it a new one.
- **An agent's shell** gets as far as 3. Nothing is signed then, and the server waits without a list. The same command in a terminal
  of the person goes on from there.

## 18. Removing a machine

`lunafold remove <name>`, or the question behind a line of the news (§11.4). It shows:

`Remove My PC?` `It gets nothing new, and nothing that it sends counts any more. The files that it has stay on it. Files that it had
not sent stay only there.` When the hub did not answer in the pull of 1: `Your cloud account does not answer, so what My PC wrote last
is not here yet.` When the time was over before the end: `This computer has not heard of everything that My PC wrote yet. Wait until
it is in sync, or go on: what is missing then is kept and named.` For a server also `The .env values that you gave it are taken out there when it is on.` Buttons `Remove My PC` and `Keep
it`. The last computer cannot be removed: `This is your last computer. To take Lunafold off it: npx lunafold
uninstall`. This computer cannot remove itself while another one is there that could: `Do this on My PC.` An uninstall takes
nothing off the list and says the same.

1. This computer reads the feed to its head, for at most `removePullMaxMs`, so that what the other one sent until now still counts here:
   the changes alone, not their pieces, which can come later (state.md §18.8). Then the yes signs a list without it. From here on it counts for nothing here (§3.5), also when the hub
   has not taken the list (§11.3).
2. The hub ends its token and its sealed copies in the same transaction (§10.2). When a computer goes, every sign-in of the page ends too
   (auth.md §13.1): whoever stays signs in again with his passkey.
3. The computer signs again what the removed one wrote and it had taken (state.md §18.8). It says when that is done, and names
   what nobody had taken. The values that only the removed one had sealed for the recovery code are signed again as they are
   (values.md §12.6).
4. The page then says `My PC is removed. The files that it has stay on it.`, and for a computer or a server that had values `It had the .env
   values of 2 projects: api, search-model. Whoever has it can read them: change those keys where they are from.` For a computer, while
   the list has a server, a line stands below: `If My PC has an SSH key for gpu-box, take it out of ~/.ssh/authorized_keys there.`
   (D-1722). That key is the person's own, since a server is added over the person's SSH (§17): Lunafold neither made it nor can take it away, and no list ends
   it.

**The one that is removed** finds a signed list that follows its own and does not name it:

- a computer stops the sync, commands and values, deletes its day key (§10.1), keeps every file, and says once
  `This computer was removed on MacBook Air. Your files stay here. To add it again: npx lunafold`. Its `.env` files stay as they
  are, and what it had not sent yet is named in `lunafold status` and goes up when it joins again;
- a server ends the starts that wait, takes out the values that it was given (values.md §12.5) and deletes both keys. Commands that
  run go on, and their output stays on its disk. All files stay.

Without that list nothing of this happens (§3.5). A machine that was removed and is added again is a new one, with a new id and
new keys.

**A stolen computer:** remove it on another one, then change its `.env` keys. When its thief was quicker, so that the owner's own
computer reads `This computer was removed on My PC`, he types `npx lunafold` there, uses his recovery code and takes `My PC` out. That is the join of §16.1, with nothing of its own: this computer comes in with new keys, and `My PC` goes by the button
beside its name. Every other machine that the thief took off is added again (§15, §17), since nobody comes back. Did he make a new
recovery code too, for which he needs the finger or the password as well, then the old one is no longer good, and `npx lunafold
--recover` begins anew from the files that are here. What the thief changed before the removal came to the other machines as any
change does: `lunafold history <path>` shows the versions of before.

## 19. What an agent can do

An agent runs as the person on a computer, or as the user of the container on a server.

| It can | It cannot |
|---|---|
| read and change files that are on that machine; from a computer, start and stop commands on the other machines | let a machine in, remove one, give `.env` values to a server, take a server's change that waits, open a project that stays on one computer: each needs a finger or a password. When it deletes many files, they wait for the same |
| make a question appear, by a start that needs `.env` values, by many deletes or by a command that needs `here` (§5.1); hear which command its person has to type | answer it: that needs the finger or the password |
| from a server: nothing on another machine | start a command elsewhere, or change a folder that stays on one computer |

- **The wait for many deletes is a guard against a mistake,** not against a program that wants harm: it stands in Lunafold's program,
  and whoever runs as the person can read the day key and sign deletes himself. Then the older versions are what is left (state.md
  §18.9).
- What waits is said in Lunafold's own words, `gpu-box needs your yes to use the .env values of search-model.`, with
  the way to give it (jobs.md §15.8). The agent goes on with what it has.
- **What each yes is worth against a program that runs as the person** depends on who checks it. A list is checked by the hub and by every
  machine: no program gets around it. `here` for a held change and for "Sync again" is checked by the background program: no
  command and no local door gets around it, and what is left is to change Lunafold's own files or program. The two settings,
  `lunafold jobs on` and `lunafold spaces allow-secret`, are lines of `config.json`, which every program of the person can write: there the
  yes of the command is a guard against a mistake, as with many deletes. `--yes` does not stand for it, and no other flag does.
  Many changes of a server that the hub holds, `lunafold sync confirm <id>`, are the same: the hub takes the confirm from a computer's
  token, which every program of the person can read. The older versions are what is left then (state.md §18.9).
- **A terminal that an agent makes itself, without the variables, is a terminal.** There it can open the page, read the address, and with
  `lunafold yes --new-code` see a new code and press `I saved it`. It gets no further than the question for the finger or the password,
  which says `Say yes only if you saved this code yourself just now.` It can also show the person a false window and ask for his password
  there: so he says yes only when he asked for something himself.
- **A private project is private to Lunafold.** An agent can copy its files into another folder, as any program of the person can.
- `lunafold mcp` has no tool that asks for more rights.

**Every door, from an agent's shell** (D-1596). "Nothing" in the last column: it gives no machine more than it had.

| Door | What it does there | What it cannot, and what holds it |
|---|---|---|
| `status`, `machines`, `projects`, `devices`, `jobs`, `jobs read`, `history`, `review`, `sync` without a word, `back`, `doctor`, `version`, `first-look`, `join-check` | reads and shows. `doctor` also has the background program look again | nothing |
| `run`, `jobs stop`, `stop <job id>`; `run`, `jobs_list`, `jobs_read`, `jobs_wait` and `jobs_stop` of `lunafold mcp` | starts, reads and stops commands on the owner's machines: what Lunafold is for | no `.env` values that the person did not give that server, and no start on a computer with `runJobs` false: that machine checks both |
| `jobs off`, `projects --keep-here`, `review reject`, `sync reject`, `sync pause\|resume\|flush\|rescan` | less, or the same once more | nothing |
| `values forget` | after a typed `y`, without a finger or a password: the hub deletes its sealed copies of one folder's `.env` files, also those that only the recovery code opens | the files on the machines stay. A copy whose computer is lost can be the last one, and nothing but that `y` holds it |
| `review accept` | makes the question | taking the server's change: the background program checks the yes. An agent may write such a file itself, and that is then a change of this computer |
| `projects --sync-again` | makes the question | sending the folder: the same check |
| `jobs on`, `spaces allow-secret` | makes the question | the command asks; the file is open to every program of the person (above) |
| `open` | opens the plain page of the hub, where the browser asks for a passkey | a code for a new passkey: the command asks. The computer's token is open to every program of the person (above) |
| `sync confirm` | nothing | the background program checks the yes, `deletes`; a guard against a mistake (above) |
| `sync confirm <id>` | makes the question | many changes or deletes of a server that the hub holds: the command alone asks. A program that uses the computer's token itself can let them through without a yes (above) |
| `yes`, `yes --new-key`, `yes --new-code`, `remove`, `values allow`, `values take-back`; `trust server`, which `add` calls | nothing | each is a new list. The hub and every machine take it only with the signature of a yes key or of the recovery code |
| `trust first`, `trust new` | nothing where the workspace has a list | the hub takes one first list; a new one needs the owner's sign-in at Cloudflare (§16.4) |
| `trust join`, `trust code` | nothing on a computer that is in | a yes on another computer, or the recovery code |
| `add` | reads the server and says what it would change | the list, as above. The old ways, a code for a server and a server's folder by the hub's word, answer `403`, `reason: list` once there is a list |
| `devices revoke` | nothing where there is a list: it names `lunafold remove` | its route is closed for everybody (auth.md §13.2) |
| `values send` | seals the values for the machines that may have them already | another machine: its key gets no copy |
| `values bring` | takes what waits for this computer | on a computer that somebody else manages: a new list, or `here` where the list gives them already |
| `values make` | writes random values into a `.env` here and shows none | nothing: every program of the person can write that file |
| `restore` | writes an older version into the folder, as a change of this computer. What was there goes to `kept/files/` first | nothing: also a version that waits for review is only a text that the agent could write itself |
| `daemon`, `tray`, `startup`, `hooks uninstall`, `keychain set`, `data-link`, `runner`, `claude` | starts and stops Lunafold's own programs and the agent, and writes Lunafold's own files | nothing: the keys of the list stay as they are, and a token alone signs nothing |
| `mode`, `sessions`, `agent`, `bring-back`, `hooks install`, `hook`, `start`, `stop <server>`, `at-home`, `machine`, `ports`, `copies` | they answer that this version does not have them (launch.md) | |
| `setup` and `npx lunafold`: `init` and `join` with `--folder`, `--keep-here`, `--send-what-fits`, `--space-name`, `--device-name`, `--account-id`, `--subdomain`, `--domain`, `--plan`, `--storage`, `--no-modify-path`, `--dry-run`, `--verbose`, and the few that the help leaves out | sets up a computer, or its own settings once more | getting in: `trust first`, `join` and `code`, as above. No option answers for them |
| `npx lunafold add` with `--name`, `--gpu`, `--no-gpu`, `--verbose`, `--yes`, `--dev`, `--image` | changes the server by the person's own SSH, as the agent could | the folder for it: `--yes` agrees to what changes on the server, never to the list |
| `npx lunafold --recover`, `init --new` | begins, with the person's sign-in at Cloudflare | the old list: the recovery code (§16) |
| `npx lunafold uninstall`, `--purge` | asks, and takes Lunafold and its keys off this computer | the folder and the hub stay |

The local doors of the background program (config.md §3) answer to every program of the person, so each has the check of its command:

| Local doors | What holds them |
|---|---|
| `GET` of `status`, `events`, `back`, `sessions`, `sync/applied`, `sync/deletes`, `projects`, `review`, `review/change`, `here`; `POST` of `doctor`, `sync/flush`, `sync/pause`, `sync/resume`, `sync/rescan`, `sync/read`, `sync/reject`, `icon`, `shutdown`, `projects/keep`, `here`, `here/no` | they read, or do less or the same |
| `POST /v1/review` with `accept`, `POST /v1/projects/sync-again` | the yes, `here` |
| `POST /v1/sync/deletes` with a yes | the yes, `deletes` |
| `POST /v1/sync/results` | it only looks whether paths can be results. A result goes around `.gitignore` alone (§2.3, 11): one at a protected path waits for review all the same |
| `POST /v1/sync/seen` | it only starts the time after which files that were kept are cleaned (`setupKeptDays`). A guard against a mistake |
| `POST /v1/values/bring` | it takes only values that the list lets this computer have |
| `/v1/mode`, `/v1/hooks`, `/v1/wrapper`, `/v1/servers`, `/v1/ports`, `/v1/back/look` | they sleep |
| `/v1/test/…` | only there with the switch of the tests |

## 20. A workspace from before this file

It is not moved over. Whoever meets one says one clear sentence, stops, and **changes nothing, on any disk or in the cloud
account.**

| Who | Sees | Says |
|---|---|---|
| `npx lunafold`, `join` and `--recover` with a hub in the account from before the lists | when they look into the account, before anything is written there: that hub's settings name no version (config.md §4, D-1762) | `Your Cloudflare account has a hub from an older Lunafold, which this version cannot use: dev, made on MacBook-Pro on Dec 12. Make a new one beside it: npx lunafold init --new. The old hub and its computers stay as they are.` Beside a hub of today it is passed over: this computer joins that one, or takes that one back. One of today that Cloudflare gives no settings for, or that another computer is making right now, is said first (config.md §7), and where one of today is known its `npx lunafold join <name>` stands in the place of `init --new`: two new hubs never meet (D-1768). A hub that shows only by its answer to a join that it is older gets the same sentence |
| `npx lunafold` on a computer that is in such a workspace itself | at its start | `The hub in your Cloudflare account is from an older Lunafold and cannot be taken over. Your files stay where they are. Set up a new one: npx lunafold uninstall on each computer, then npx lunafold init --new on the first one and npx lunafold on the others. The old hub keeps older versions and deleted files for 30 days, as before, until you delete it.` A computer is in one when its record has no list and has a passkey, or a program that runs with its own key: 0.1.3 started the program before anybody made a passkey, and ran without one (D-1763) |
| `npx lunafold uninstall` on such a computer | after its yes | how the old hub is deleted, as for every hub, and then `To set Lunafold up again: npx lunafold.` That run joins the hub of today that another computer made meanwhile, or says the first line of this table: `init --new` looks for none, so those words would make a second new hub on each further computer. Wherever the record has no list, whatever else it has lost, it never says that `npx lunafold` alone goes back into that hub (D-1763) |
| `npx lunafold` on a computer that was in one, after that uninstall, or whose setup for it was cut before its program ran | at its start, or when it looks at the hub of its record | nothing of the old hub: it is a new computer, and joins the hub of today that the account has, or says the first line of this table (D-1768) |
| the program of a computer or a server with a token and no list | at its start | `This computer is on no list yet, so nothing syncs here. Your files stay here. Type: npx lunafold` It takes and sends no file. A setup that was cut before its list says the same, and the next run goes on |

**A hub that has devices and no list refuses nobody for that:** list 1 itself comes with the token of a device (§14, 4). The device
says the line above by its own look at its own folder.

**A program from before at a hub with a list** has no key on it, so its token ended when the first list came, and it gets no other.

A folder with files is an ordinary start for a new workspace: they go up, and on the second computer the same content is recorded
and two different texts both stay (state.md §18.10).
