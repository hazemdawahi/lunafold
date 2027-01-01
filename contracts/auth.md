# Auth and security

With signed commands and changes (trust.md) §13 takes the place of much of this.

Implemented by: B1 (all checks, storage of hashes, rate limits), B2 (passkey ceremonies in the page, CSRF header), B3
(Basic auth through B1's lookup), A3 (device tokens, Keychain), C2 (bootstrap, setup codes),
C1 (machine secrets). Routes and bodies are in files-api.md §15; limits are config.md §9 names.

## 1. Principals

| Kind | Credential | Where accepted | Stored by the router as |
|---|---|---|---|
| `laptop`, `machine` (devices) | device token `lfd_…` in `Authorization: Bearer` | `/v1/*`, `/v1/ws/device`, `/v1/ws/tunnel` | SHA-256 hex of the full token string |
| `admin` | admin token `lfa_…` in `Authorization: Bearer`, short-lived and never stored at rest (§4) | `/v1/*` (not WebSockets) | SHA-256 hex, with `expiresAt` and the issuing laptop |
| `web` (owner in a browser) | web session cookie `__Host-lf_session` | `/v1/*` (except device-only routes), `/v1/ws/view` | SHA-256 hex of the cookie value |
| `app_password` | HTTP Basic, password `lfp-…` | `/dav/*` only | SHA-256 hex of the normalized password |
| `bootstrap` | bootstrap token `lfb_…` in `Authorization: Bearer` | `POST /v1/bootstrap` only | Worker secret `LUNAFOLD_BOOTSTRAP_SHA256` |
| `code` | setup code `lfs_…` or enrollment code `lfe_…` in a JSON body | registration options/verify, `POST /v1/enroll` | SHA-256 hex, single use |
| `join` | the code of a door, a proof `lfj_…` or a claim in a JSON body; the id of the request in the path (§4.7) | `/v1/join-requests` and its `GET`, `/again`, `/device`, `/withdraw` | SHA-256 hex; the proof's also as Worker secret `LUNAFOLD_JOIN_SHA256` |

**Owner** = `web` or `admin`. There is exactly one owner per deployment; Lunafold has no sign-up and no other users.

Secret formats (all random bytes from a CSPRNG: `crypto.getRandomValues` in TS, `crypto/rand` in Go):

| Secret | Format | Entropy |
|---|---|---|
| device, admin, bootstrap tokens; setup, enrollment codes; web session cookie value | prefix (`lfd_`, `lfa_`, `lfb_`, `lfs_`, `lfe_`; cookie: none) + 43 characters base64url without padding (32 bytes) | 256 bits |
| app password | `lfp-` + 7 groups of 4 characters from `0123456789abcdefghjkmnpqrstvwxyz` (Crockford base32, lowercase) joined by `-`, e.g. `lfp-7k2m-9xq4-…` | 140 bits |
| claim of a new server (§3.1) | 43 characters base64url without padding (32 bytes), made and kept on that server; the router keeps only its SHA-256 | 256 bits |
| code of a door for a new computer (§4.7) | `ABCD-EFGH`, 8 characters of `ABCDEFGHJKLMNPQRSTUVWXYZ23456789`; `joinDoorMaxTries` wrong ones close the door | 40 bits |
| proof of the Cloudflare account, and claim of a new computer (§4.7) | `lfj_<13 digits>_` + 43 characters base64url (32 bytes); 43 characters base64url (32 bytes) | 256 bits |
| data pipe key (data.md §6.1) | an Ed25519 SSH key without a passphrase, one for each own machine, in the laptop's files (0600); the router never sees it | 128 bits |
| secret of a data transfer (data.md §6.5) | 64 lowercase hex digits (32 bytes), for one transfer, in memory only | 256 bits |

App password normalization before hashing: drop a leading `lfp-` (case-insensitive), lowercase, remove every
character that is not `[a-z0-9]`, map `i`/`l` → `1` and `o` → `0`; the result must be 28 characters of the alphabet, else
the attempt fails. Hash = SHA-256 of the 28-character string. Lookup is by hash (no constant-time compare needed;
NIST SP 800-63B look-up secret rule: ≥ 112 bits may use a plain approved hash).

## 2. Passkeys (WebAuthn, @simplewebauthn/server 14.2.1)

- RP ID = `LUNAFOLD_RP_ID` = the full router host (e.g. `lunafold.<subdomain>.workers.dev`; never `workers.dev`, a public
  suffix). Expected origin = `LUNAFOLD_ORIGIN`. Changing the host (custom domain) requires registering passkeys again;
  setup says so (DESIGN §16.4).
- One owner user: `rpName "Lunafold"`, `userName "owner"`, `userDisplayName "Lunafold owner"`, `userID` = 32 random bytes
  created at bootstrap and kept in the DO.
- **Registration** (`/v1/auth/register/options` then `/verify`): allowed with a valid setup code (§3) or an existing web
  session with a step-up (adding another passkey, §4.4). Options: `attestationType: "none"`, `authenticatorSelection: {residentKey:
  "required", userVerification: "required"}`, `supportedAlgorithmIDs: [-8, -7, -257]` (explicit: the library default
  depends on runtime ML-DSA detection), `excludeCredentials` = existing passkeys, `timeout: webauthnTimeoutMs`. The
  challenge is stored in the DO under `ceremonyId` (`cer_<ulid>`) for `webauthnChallengeTtlMs`, single use. Verify with
  `requireUserVerification: true`; the setup code is consumed atomically with the passkey insert. Success creates a web
  session (§5) and returns `Set-Cookie`.
- **Sign-in** (`/v1/auth/login/options` then `/verify`): `generateAuthenticationOptions({rpID, userVerification:
  "required"})` with no `allowCredentials` (discoverable credentials); verify against the stored credential whose id
  equals `response.id`, with `requireUserVerification: true`; persist `newCounter` and `lastUsedAt`. Failures count
  toward `loginFailuresMax` (§10).
- `Passkey` = `{ "passkeyId": "psk_…", "name": string (1–64, default "Passkey <n>"), "createdAt", "lastUsedAt":
  int|null, "backedUp": bool, "deviceType": "singleDevice"|"multiDevice", "transports": [string] }`. Stored additionally:
  credential id and public key (base64url), counter.
- The installed iOS Home Screen web app may not share Safari's cookies: the page always offers passkey sign-in when
  `GET /v1/auth/me` returns `401`.
- B1's first test runs the four SimpleWebAuthn functions inside workerd (vitest plugin); support is inferred from code,
  not yet executed (cloudflare.md §4).

## 3. Setup codes and enrollment codes

- **Setup code** (passkey registration): minted by `POST /v1/setup-codes` (an admin token only while the
  deployment has no passkey, §4.2; or a signed-in owner with a step-up); valid `setupCodeTtlMs`, single use; shown as
  the URL `https://<host>/setup#code=<code>` and a QR code in the terminal. The code sits in the URL fragment so it
  never reaches server logs; the page reads it, removes the fragment with `history.replaceState` before any request,
  and sends it in the JSON body. A browser can keep the address that it opened in its own history all the same: the code is
  worth nothing there once it was used, or after `setupCodeTtlMs`.
- **Where the first passkey is made** (D-1089): on this computer. Setup opens the link in its browser once, in a way
  that puts the code into no list of processes, and waits; the owner confirms there with his fingerprint, face, screen
  lock or security key. On Linux setup names a phone, a security key or a password manager. Enter at the terminal prints
  the link as a line that stays, and shows it as a code for a phone; while the code stands, Enter opens the page again.
  Where no browser is or opens, as over SSH, link and code are there at once. The page and the code are one: whichever is
  used first counts, since a code works once. One that ran out is made anew, at most `setupCodesMax` in a run, and the new
  one is only shown: the browser never opens a second time by itself.
- **Who made the passkey** (SEC-16, D-643): setup polls `GET /v1/passkeys` until the first passkey appears, then says in
  one line of its terminal which device made it and when, and how to shut it out: `Not you? Run npx lunafold --recover`
  (§6). It asks nothing. The name comes from the page, so setup prints one line of it without control characters. A
  code works once: when somebody else was faster, the owner's own try is refused, and the page then says how to get a new
  code, and to delete the passkey that he does not know (§13.1). Every passkey registration raises `security_event`.
- **A code that is used, or a page without one** (D-1125): the page offers the sign-in of this device beside those words. The
  answer to a passkey that was made can get lost on its way; the router has the passkey then, and that sign-in lets it in.
  It is the ordinary one of §2: no new right and no new route. A page that sent a passkey and heard no yes and no no of the
  router's own says in place of the words about a used code: "Your passkey may be there already. Sign in with it.", and
  under it: "Does that not work? Somebody else may have used the code." and how to get a new one (§13.1). No
  answer counts so, every `5xx` but `platform_quota_exceeded`, and `400 invalid_request` with `field: "ceremonyId"`: a
  browser may send one request twice by itself, and the router refuses the second.
- **What waits for the passkey** (D-642): setup opens or shows the link only when this computer's token and settings are
  stored, and starts the program in the background, which alone sends files, and installs a server only when a passkey
  exists. So a first setup that nobody confirmed has sent no file, and a run after a cut needs no new token once a passkey
  can exist.
- **Whether there is one**: `DeploymentStatus.passkeys` (files-api.md §14.1) names the newest passkey and its time to
  whoever may read the status. A run of setup that holds no admin token any more asks with this computer's token.
- **Enrollment code** (own machine, the copy-paste one-liner): minted by `POST /v1/enrollment-codes` (admin); valid
  `enrollmentCodeTtlMs`, single use; the runner exchanges it once with `POST /v1/enroll` for its device token and stores
  the token in `LUNAFOLD_DATA` (mode 0600). The one-liner therefore contains no long-lived secret.
- **Code for a copied server** (D-403): a machine that says `hello` with the identity of another one, while that one is
  connected from another system, gets an enrollment code of the same kind in `device.copied` (modes.md §2, stream.md §5).
  Only the holder of a valid device token can cause one. Enrolling with it makes a new machine device with its own
  token, named `<name> 2` (the first free number, the name cut to `deviceNameMaxChars`); the first device keeps its
  token. It comes in beyond `machinesMax` too (D-616): refused, it would go on with the token of the first one and stand
  in its place once that one is off. Both the code and the enrollment raise `security_event`. Removing one of the two
  devices leaves the other.
- **Runner credential order**: the stored token in `LUNAFOLD_DATA`, then `LUNAFOLD_MACHINE_TOKEN`, then
  `LUNAFOLD_ENROLL_CODE`; a `401` moves on to the next. After a recovery (§6) revoked the stored token, the new
  env token or code therefore wins without clearing the volume.
- Wrong or used codes → `401 code_invalid` (no distinction); attempts count toward `codeFailuresMax` (§10). A code
  that is not a string → `422 invalid_request`.

Three kinds of code let a server in (D-630). All start with `lfe_` and live `enrollmentCodeTtlMs`, and the runner sends
each to `POST /v1/enroll`:

| Code | Who may make it | What it may touch | When it ends |
|---|---|---|---|
| an admin's (`POST /v1/enrollment-codes` without `for`; bootstrap with `own`) | an admin token | the server that it was made for, of which it ends the token, or a new device when it was made for none (below) | its first use; its hour; the removal of its computer |
| of a copied server (`device.copied`) | the router itself, for the copy of a server that is connected | only a new device beside the one that was copied, also while there is no room for one more | its first use; its hour; the next code for the same process; the removal of the server that was copied |
| for a new server (`for: "new"`, §3.1) | a computer; the web app, after a step-up | only a new device, and only while there is room for one (§3.1) | the first `hello` of its server; its hour; a no; a newer one in its place; the removal of its computer; a recovery |

**An admin's code is for one server** (D-615). The router writes into the code what it was made for, and nothing that
happens later changes that:

- With `deviceId` it is for that server. At its use that server gets a new token, in the place of the one before. When
  the owner has removed it since, the answer is `401 code_invalid`: no other server ever gets the token instead.
- `deviceId` may be left out while the router has no server or exactly one. With one the code is for that one. With none
  it is for none, as the one of bootstrap: it only ever makes a new server, with a name that is free and while there is
  room, also when another server came in before its use.
- The answer names in `deviceId` the server that the code is for, and has none for a code that makes a new one
  (files-api.md §12). A server can come in between a look at the router and the request for the code: whoever asked
  without an id compares the two, and does not use a code for a server that it did not mean.
- With several servers and no `deviceId` there is no code: `422 invalid_request {field: "deviceId", reason:
  "required"}`. An id that is no server that is there: `422` with the reason `unknown`.
- A refusal, at the making or at the use, ends nobody's token and closes no connection.

An admin's code that gives a server a new token also ends the add that this server came with (§3.1), so the one that had
it before cannot ask its token back.

**A code goes with who made it** (D-940). The router keeps with a setup code the passkey whose web session made it, and
with an admin's code the computer that the token was issued to. Deleting that passkey or removing that computer ends the
code in the same transaction, and nobody registers or enrolls with it any more. A code of another passkey stays: the
owner may have made it for his next phone before he deletes the lost one.

### 3.1 A code for a new server

An admin's code above gives the machine that is there a new token. A code with `for: "new"` only ever makes a new
server, so a computer may make one, and so may the web app (D-627, D-629). A router from before refuses a computer and
a page with `403`.

| `via` | Made by | What lets the server in |
|---|---|---|
| `ssh` | a computer: its device token, or an admin token, which counts as the computer it was issued to | the code. The computer reaches the server over the owner's own SSH, so nothing is typed on the phone |
| `line` | the web app, after a step-up | the owner's yes to the word below: whoever saw the line could have used it first |

- **The yes to the whole folder** (whole-folder.md §1). A code with `via: "ssh"` and `wholeFolder: true` gives it to the server that
  it lets in. Any other server waits for it and gets nothing of the folder: one of a line, of an admin's code above, or
  one that is there from before.
- **A new server only.** No device that exists ever gets a token through such a code. A router whose machine a provider
  runs (`fly`, `local`) takes no new server: `409 invalid_state {state: "other_provider"}`.
- **Room for `machinesMax`** (D-616): all servers that are not removed count, also one that is off. With no room left
  the router answers `409 invalid_state {state: "too_many", limit}`, and its message is "it has 16 servers. Remove one
  first". It asks when the code is made, checked, answered with a yes and used, each time in one transaction. The code
  stays good: once the owner has removed a server it works, while its hour lasts. The router keeps no place for anybody,
  so a yes keeps none either.
- **Each add ends by itself** (D-617). The first `hello` of a server ends the add that it came with and no other, so two
  servers can come in at the same moment.
- **A server that was let in and never said `hello`** does not stay for ever, whichever code it came with. After
  `addQuietMs` without a request from it the router removes it, since its token reads the files without a `hello` too,
  and its add stays in the list as `stopped`. When the same computer adds the same address again, it goes at once. It
  goes at once too when the same server, which its claim tells, comes with another computer's code for the same address;
  the add that it came with leaves the list. Each time it takes no room any more. Any other server that another computer
  let in under the same address stays: `10.0.0.5` in one network is another machine than in the next.
- **Few and short.** A code lives `enrollmentCodeTtlMs`. One computer has at most `enrollmentCodesOpenMax`, and one more
  ends its oldest; the list below holds no more of it, open and stopped together. A newer line ends the older line. A
  newer code for an address ends the older one of the same computer alone, so two computers that add one server do not
  end each other's code, and no computer ends the line that the owner made. Removing a computer ends the codes that it
  made, in the same transaction; a recovery ends them all (§6).
- **Seen.** The server stands in the list of machines at once, with Remove, for as long as it is there. Its
  `Device.addedBy` is the computer that let it in: the server's page and the page of recent changes say so, and the
  question that removes that computer names these servers, because their own tokens go on. `Device.addedVia` says how it
  came in: the page then names a sign-in that works there. Each step also raises `security_event`, with the names of the
  computer and the server in its message: a code was made (`enrollment_code_created {via, by?, name?}`), a word was
  answered (`add_answered {yes, name}`), a server came in (`machine_enrolled {deviceId, by?}`). These are warnings of
  the status, of which the router keeps the newest 50 of all kinds, and no phone rings for them.
- **The claim.** Before its first request the runner makes 32 random bytes, keeps them in `/data/state/claim` (0600) for
  as long as that volume lives, and sends them as `claim`. The router ties the code to the first claim that uses it. Any
  other gets `401 code_invalid`, without a hint that somebody was first. The same claim gets the same server however
  often it asks, each time with a new token that ends the one before: so an answer that was lost makes no second server.
  The first `hello` of that server spends the code. For `ssh` the claim is optional, since an older image has none: then
  the first request spends the code, as in §3.
- **Waiting for the owner.** The first claim of a line gets `202 EnrollWaitingResponse` with the word, and asks again every
  `retryAfterMs`, also after a restart. No device and no token exist before the yes: they are made when that claim asks
  next. A yes that came while the code lived counts for `addQuietMs`, also past the end of the code, but no longer than
  the passkey that gave it: deleting that one ends the add, until the server has its device (D-940). After a no, or when
  the code has ended, the answer is `401 code_invalid`, and the runner asks nothing more until it is started with another
  code. To the claim that has the code this `401` is no wrong code and counts for no limit, so it comes however many
  others guess from the same address. A line used without a claim gets `401 code_invalid` and stays unspent: a runner
  older than this cannot use one.
- **Before anything changes on a server** install.sh asks about the code of a line with `POST /v1/enroll/check`, which
  ties it to no claim (machine.md §6.6). So a line that is over, or that comes second, changes nothing there.
- **The word** is four characters of `ABCDEFGHJKLMNPQRSTUVWXYZ23456789`. The router draws them at random for the first
  claim of a line and sends the same word in each `202`, so no server can choose its own. The server's console shows it,
  and none once the router refused that server. The page asks "Does your server's console end with the word K7QM?" If
  somebody else used the line first, the owner's server was refused and shows no word, so he says no.
- **The answer** comes from the web app alone (files-api.md §12). A yes needs a step-up; a no grants nothing and needs
  none.
- **The name** of the server is the one that its code was made with, else, for a `line`, the `hostname` of its first
  request, cut to a device name by the router too (`hostname` in machine.md §6.2), or `server`. Where another device has
  it already, in upper or lower case, ` 2`, ` 3` and so on follows (D-618). So it is for every device that comes in.

`DeploymentStatus.adds` lists each new server that is not there yet, without a code or a claim:

| `state` | While |
|---|---|
| `waiting` | the code is unused, or its server was let in and has not said `hello` yet |
| `asks` | a server used the line, and its `word` waits for the owner |
| `stopped` | the code has ended; or a server used it and nothing came from it for `addQuietMs`; or the computer that adds the server said that its command ended and nothing is at work there (`POST /v1/adds/{id}/stopped`). A later request of the server takes that back while its code lives |

An add leaves the list with the first `hello` of its server, with a no, when a newer one takes its place, when the owner
takes it away (which ends its code too), with the passkey of its yes as above, and after `addListedMs`. It leaves too,
and does not stay as `stopped`, when its computer says that its command ended while nothing has used its code and a
server with that `address` has said `hello`: another computer was quicker with the same server. The router wakes itself
once for the change to `stopped`, and once when a server that never said `hello` is removed.

The web app shows the list beside the machines (D-632). One that `asks` opens the question, and its ring leads there too
(push.md §5). One that `stopped` has **Try again**: for a `line` a new line, after a step-up; for `ssh` the command with
its `address`, to run on the computer that `by` names, since only that one reaches the server. The router keeps no line,
so a page that was loaded again offers a new one, which ends the old one.

## 4. Device and admin tokens

- Device tokens are created at bootstrap (laptop, machine) or by `POST /v1/devices` (admin). Shown once; the router keeps
  only hashes.
- Laptop: device token in the macOS Keychain, on Linux in a file, on Windows in Credential Manager (config.md §2;
  readable by any process of the user, SEC-4). Machine: `LUNAFOLD_MACHINE_TOKEN` as a Fly app secret, or in the own
  machine's env file (mode 0600), or obtained through enrollment; the runner keeps it root-only (machine.md §1.2,
  SEC-8).
- A device token authorizes only its device id; `hello.role` must equal the device kind (`4403` otherwise).
- **Admin tokens are short-lived and never stored at rest** (SEC-5): every admin token expires `adminTokenTtlMs` after
  it was issued, cannot open WebSockets, and is used by the CLI and setup only. Bootstrap returns one, which the setup run
  keeps in memory and drops at exit. Later CLI owner commands (`lunafold devices revoke`, `lunafold machine start`,
  `stop` and `size <size>`, files-api.md §13, and `lunafold sync confirm <confirmationId>`, files-api.md §8.8) get one
  through the device-authorization flow (§4.1). With a list of machines none of them does (§13.1).
  `POST /v1/admin/rotate-token` (SHOULD) returns a new token with the same expiry and revokes the old one at once.
  Revoking a laptop device revokes the admin tokens issued to it. Admin tokens are not listed or revoked one by one
  (they live at most `adminTokenTtlMs`).

### 4.1 Admin tokens for the CLI (device authorization)

1. The CLI calls `POST /v1/admin-token-requests {purpose}` with the laptop's device token → `{requestId, userCode,
   verifyUrl, expiresAt}` (files-api.md §15) and prints the code and the URL (`https://<host>/approve#atr_…`; the id
   is in the fragment).
2. The owner opens the URL on a signed-in web page, which may read the request (purpose, device, expiry; never the
   code, SHOULD), types the code the CLI shows, and approves with a fresh step-up (§4.4):
   `POST /v1/admin-token-requests/{id}/approve {userCode}`; or denies (no step-up).
3. The CLI polls `GET /v1/admin-token-requests/{id}` every `cliPollIntervalMs`; the first read after approval returns the token once
   (`state: delivered`). Requests expire after `setupCodeTtlMs`; at most 3 open requests per device. A denied one
   keeps its place until it would have expired: each request rings (push.md §1, kind `device`), and a program that
   asks again after every "Deny" must not ring without end (D-369). The page's read in step 2 closes that ring.

### 4.2 What an admin token may do

Devices (create, enrollment codes, rename, revoke, rotate a machine's token), app passwords (create, delete), setup codes
**only while the deployment has no passkey** (first setup, or after recovery), sessions (list, read, act), mode, machine
control, status, guards (confirm, reject; §12), taking the owner's yes back (§4.5). Never: giving that yes, passkey
deletion (except the admin token minted by a recovery, §6), web-session revocation, settings changes, files (§12).

### 4.3 Bring-back from the laptop

The PTY wrapper (agents.md §4.5) calls `POST /v1/sessions/{id}/bring-back` with the laptop's **device token**: a laptop
device may bring back the sessions whose home laptop it is (SEC-5); it needs no admin token.

### 4.4 Step-up (SEC-6)

A **step-up** is a passkey assertion with user verification on the same web session: the page runs sign-in with
`LoginOptionsRequest {stepUp: true}` and the router records `WebSession.stepUpAt` instead of creating a session. These
web actions need `now − stepUpAt ≤ stepUpMaxAgeMs`, else `403 step_up_required`: adding a passkey with an existing
session, deleting a passkey, revoking another web session, creating an app password, minting a setup code, opening a
port on a computer (files-api.md §13.1, D-529), changing
settings (for `newSessionModes` alone see below; `olderWork` alone needs none, D-809), deleting a device, starting an own machine (power.md §14; also by a
pick of one that is off, or by a change of the agent there, modes.md §8.1; not where the start only takes back a stop, which costs nothing), making a start
key (power.md §8.6) or removing one (power.md §8.5), making a line for a new server and saying yes to its word (§3.1),
making a line for a new computer (§4.7), confirming a mass-delete guard, purging (files-api.md §8.9), writing protected
paths (state.md §10.4), approving an admin-token request, sending a prompt that changes plugins or Claude's own settings
(files-api.md §10.6, D-350) and trusting a folder's own commands (`POST /v1/session-requests/{id}/trust`, `POST
/v1/sessions/{id}/trust`, files-api.md §10.3, D-344): only the router checks the assertion, and the device still
compares the folder's files with what was trusted (agents.md §3.9, D-346). Answering an `allow_*` permission option of a
session running on a laptop needs `now − stepUpAt ≤ stepUpApproveMaxAgeMs`. So does putting a session a laptop runs, or
would run, into a mode that approves by itself, at its start (files-api.md §10.3, D-378) or later (files-api.md §10.9,
D-143), and making such a mode the default for new sessions (files-api.md §14, D-377): it is a standing allow for
everything it covers. None of these needs a step-up while the owner's yes covers the session's agent (§4.5, D-378). A
mode in which the agent asks before every change (`ASK_FIRST_AGENT_MODES`: `default`, `plan`) grants nothing and needs
no step-up; a mode the router does not know counts as one that approves by itself. Every such action, and every passkey,
app password, admin token and device token created, approved or rotated, raises status warning `security_event` (shown
on the web page). Trusting a folder, a prompt, an answer, a mode, an opened port and the owner's yes raise none: the
folder's record, the session, the list of ports and the settings show them.

The router takes a step-up's assertion once (§2). The page sends one that got lost on its way again while it is open and
the ceremony lasts. A `401 unauthorized` to it says only that this assertion does not count, and signs nobody out: the
page then reads `GET /v1/auth/me`, where a newer `stepUpAt` says that the one before did count (D-687).

**The modes of an added agent** (D-735) have the agent's own names. One of its `phoneModes` asks before every change
when its profile or the list says so (`asks` is `changes` or `plan`, agent-profiles.md §5, §11.3), and so does each mode
that a person's own file names (§8 there). Where nothing but its name is known, only the first of `phoneModes` counts as
one that asks: it is the mode that a session starts in, and the owner answers it with the project's one yes. Any other
mode needs the step-up as above. A change of the agent asks for none, unless it starts a machine, so the session begins
in the first of `phoneModes` when the owner's own default would need one.

Adding an agent (`POST /v1/agents`), removing one and opening a sign-in (`POST /v1/devices/{id}/agents/{kind}/sign-in`,
files-api.md §12.1) need `now − stepUpAt ≤ stepUpMaxAgeMs`: each makes a program run on the owner's machines. A router
that someone took over needs no tap for them. It can add any agent of the list that ships with the device's own version,
and no other program: the kind is a name in that list, and its address, its pins and its command are on the device. It
can start a session of that agent in a mode of `phoneModes`, which the device checks by its own list, and it can open a
maker's sign-in page on the computer, where the owner still signs in himself. It learns no key and no token by it.

A mode asked for a session on the cloud machine needs no step-up, and it does not follow the session to a laptop unless
the request had one of that age: the router ends such a wish, or starts the session in `default`, when it grants the
session to a laptop. Nor does a mode that the machine reports: after a machine ran a session, a laptop goes on in a mode
that approves by itself only when the session left a laptop in that mode, a request for it had such a step-up, or the
owner's yes stands. Else the grant names the mode that asks as the wish (`wantedAgentModeId`): `plan` for a session in
Plan, else `default`. It does so too when the router knows the session in one of these two already, since the
transcript, which the machine's programs could write into, may say another mode. The laptop sets the wish before any
reply goes on.

Letting a machine have a project's environment values (values.md §5) is more than a step-up: the passkey signs a text
that names the project and the machine, and the router keeps it with the signature (§4.6). It asks at every yes,
whatever `stepUpAt` says, and sets `stepUpAt` as a step-up does, so the folder's trust needs no second prompt after it.
Every device checks the yes with the public keys it kept (§4.5), by the same check. It raises no `security_event`; `GET
/v1/values` lists it. One for a computer stands for every project and does raise one (`values_allowed`, values.md §5.2).
Letting a new computer in (§4.7) is such a text too: with the number that the computer shows, and with the computer's seal
key, so that the owner's other computers send it their environment values (values.md §10).

A step-up can also open the owner's copies of the environment values (values.md §11.4). It is then one that asked for
that (`openOwnerKey`), and only the web session that made it reads those copies, while it is fresh.

### 4.5 The owner's yes (D-370 to D-379)

Without sessions of our own (config.md §3) nobody can give one: `ownerYes: true` is refused (files-api.md §2.1), since no
agent runs that it could be about. One that stands can still be taken back.

Auto mode and Bypass permissions (`OWNER_YES_MODES`: a model or nothing answers the agent's permission questions) can be
picked on the web only while the owner's **yes** stands. It is one passkey assertion, given once: it covers both modes,
whichever was picked first, on every computer and server. The router checks it as it checks a sign-in, and **every
device checks it itself** with a public key it kept earlier, so that a router someone took over can neither make a yes
nor put a key of its own in the place of the owner's.

- **What is signed** (D-371). The page runs sign-in with `LoginOptionsRequest {stepUp: true, ownerYes: true}`. The router
  answers with `statement`, compact JSON with exactly these keys in this order, agents sorted by name:
  `{"lunafold":"owner-yes","v":1,"deploymentId":"dep_…","passkeyId":"psk_…","modes":{"claude":["auto","bypassPermissions"]},"at":<epoch ms>,"nonce":"<32 random bytes, base64url>"}`.
  The challenge is the SHA-256 of its UTF-8 bytes, so the signature covers every field. `allowCredentials` names one
  passkey, the oldest of the deployment, which the most devices know. `OwnerYes` = the statement as text, with the
  assertion's `clientDataJSON`, `authenticatorData` and `signature` (base64url). A reader parses the text, writes it
  again and refuses it when a byte differs. An answer without `statement` (an older router) leads to a step-up, never
  to a yes.
- **The router** checks what §2 says of a sign-in (the ceremony lives `webauthnChallengeTtlMs` and counts once), and that
  the passkey it asked answered. It keeps the yes, sets `stepUpAt` (a yes is a step-up too; a step-up is never a yes)
  and sends `owner` to every device.
- **`owner`** (`OwnerProof`), in every `welcome` and `settings.changed`: `{"passkeys": [{"passkeyId", "publicKey"}],
  "yes": OwnerYes | null, "endedAt"?: int}`. `passkeys` are the deployment's, and the one that signed the yes that
  stands, also when it was deleted since; `publicKey` is its SubjectPublicKeyInfo (DER), base64url. The router sends
  `settings.changed` when a passkey is added or deleted, and when the yes is given or ends. So a device that was
  offline, or joins later, has the yes before any session reaches it. While no yes stands, `endedAt` says up to when none
  counts any more: the `at` of the newest one that ended, and at least the router's time less `webauthnChallengeTtlMs`,
  before which no ceremony is open. So a device that was away while a yes was given and taken back learns that it ended.
- **Which keys a device trusts** (D-372). The first `owner` that names a passkey is kept, with the `deploymentId`, in
  `owner.json` of the state folder (config.md §1). From then on the device takes no other key: a passkey that is added
  later is ignored there, and one that `owner` no longer lists is dropped for good, the last one too, with a yes it
  signed. While the record cannot be read, belongs to another user than the device's own process, cannot be written, or
  names another deployment, no yes counts and no key is trusted afresh. Only an act on the device itself
  deletes the record: on a laptop `lunafold keychain set device-token` (config.md §2), which setup runs at a bootstrap
  and a recovery (§6); on a machine a start with another `LUNAFOLD_MACHINE_TOKEN` or `LUNAFOLD_ENROLL_CODE` in its
  environment (machine.md §1.4). An answer of the router, a `401` included, never does. A computer that joined (§4.7)
  has checked a yes against a list already: once its token is stored it keeps that list, as its first `owner`.
- **What a device checks** before it keeps a yes: the statement's form and its `deploymentId`; a key of its record under
  `passkeyId`; in `clientDataJSON` the `type` `webauthn.get`, the `challenge`, an `origin` with the host of the device's
  own router URL, and no `crossOrigin: true`; in `authenticatorData` the SHA-256 of that host, user present and user
  verified; the signature (ES256, EdDSA or RS256); and an `at` later than the one it holds, than the last one that ended
  and than the highest `endedAt` it saw, also at its first contact. An `at` or an `endedAt` more than
  `ownerYesAheadMaxMs` ahead of the device's own clock counts as none: such a yes would outlast every take-back, and such
  an end would rule out every yes to come. A yes that fails changes nothing: the one the device holds stays. A yes opens
  only modes of `OWNER_YES_MODES`, whatever its statement names.
- **What it covers besides:** an `allow_*` answer, Accept edits on a laptop and the default for new sessions (§4.4). It
  covers nothing else: a folder's own commands, a prompt that changes plugins or Claude's settings, the other settings,
  deletes, protected files, passkeys and approvals keep their step-up.
- **Taking it back** (D-373): `DELETE /v1/owner-yes`, with no step-up, since it grants nothing. The router drops the yes,
  a ceremony that is still open for one, every pick of these modes (modes.md §6.1) and a default for new sessions that
  names one, and sends `yes: null`. What only the yes let through for a laptop goes too: a request or a wish that still
  waits starts there in `default`, unless the agent asks first in its mode. A device keeps the `at` of the yes that
  ended, so neither that one nor an older one ever counts again there, and takes its sessions out of these modes at once
  (modes.md §6.1). A take-back that it cannot write to disk holds while the device runs, and no yes counts until it is
  written. A device that is offline does so at its next `welcome`.
- **A deleted passkey** gives no new yes. The yes it gave stands until the owner takes it back: it is his word, and a new
  phone must not end it. Only a passkey that the admin token of a recovery deletes (§6) takes its yes along: the owner
  just said that he does not know it, and whoever has it could give one until then. A device refuses the yes of a passkey
  that it does not know, and tells the owner both reasons this can have: a new phone, or someone else who controls the
  router. The status names the devices that refused (files-api.md §14.1). When no older passkey is left, `npx lunafold
  init --recover` makes every device trust the passkeys of that day.
- **What it does not stop** (D-379): the page comes from the router, and a passkey prompt shows the site, not the
  statement, so a router someone took over can use the owner's next touch there, for anything, as the yes; once the yes
  stands it can use these modes until the yes ends; it can always send prompts, answer questions, also with an answer
  that keeps an allow rule, and change the files that sync, as before; so it can get a command run on a laptop, which can
  rewrite `owner.json` there, a file of the same user (on a machine the record is root's, and the agent is not); a device
  trusts the router of its first contact; and on Fly the router's deploy token can change the machine itself.

### 4.6 What a passkey says yes to

A yes is more than a step-up: the passkey signs a text that the router wrote, whose SHA-256 is the challenge, and the
router keeps the text with the assertion. The text's first field, `lunafold`, says what it is about:

| `lunafold` | It lets | Asked and answered at | Ends |
|---|---|---|---|
| `owner-yes` (§4.5) | every device run the modes that do not ask | `POST /v1/auth/login/options`, `/v1/auth/login/verify` | `DELETE /v1/owner-yes`, a recovery (§6) |
| `values-yes` (values.md §5) | a machine have a project's environment values | `POST /v1/values/yes/options`, `/v1/values/yes` | `DELETE /v1/values/yes/{yesId}`, the project moved, the machine was removed, its passkey was deleted, a recovery (§6) |
| `join` (§4.7) | one new computer in; in version 2 also that computer have the environment values of every project (values.md §10.2) | `POST /v1/join-requests/{id}/yes/options`, `/v1/join-requests/{id}/yes` | the computer came in or took its request back, another number, a no, `joinRequestTtlMs`, a recovery (§6). As a yes for values: `DELETE /v1/values/yes/{yesId}`, the computer got another key or was removed, its passkey was deleted, a recovery |
| `owner-key` (values.md §11.2) | nothing: it names the key that this passkey opens | `POST /v1/auth/login/options`, `/v1/auth/login/verify` | its passkey was deleted, a recovery (§6) |

Each of the four can name an owner's key in its `nonce` (values.md §11.2). A reader that does not look for one reads the
nonce as 32 bytes that mean nothing, as before.

**One function of the router asks for every yes, and one checks it** (router/src/control/routes-auth.ts). Asked is one
passkey, the oldest of the deployment; for `join` and `owner-key` the one of the web session that asks, which is in the
owner's hand, and which the statement names. The answer counts once, in the web session that asked and while its ceremony is open, at
the route of its own kind only, and is verified as a sign-in is (§2). It sets `stepUpAt` too; a sign-in or a step-up is
never a yes. The assertion's three parts are kept in base64url without padding, the one form that a device reads
(`OwnerYes`, `ValuesYes`, `JoinYes`), whatever padding a browser sent. When a yes of one kind ends, the ceremonies that
are open for it end, and never those of the other kind. An answer whose ceremony is over gets `401`, and one to `join`
gets `409 invalid_state {state: "asks"}`: the computer may have taken a new number while the owner's face was asked, so
the page asks for the number again and stays signed in.

### 4.7 A new computer joins

A computer gets its own device through a yes that the owner's passkey signs (D-720 to D-727). `npx lunafold join` asks
for it, in one of two ways:

| `via` | What the computer shows | How it gets it |
|---|---|---|
| `line` | a **door**: a code of 8 characters in the letters of a user code | the web app makes it after a step-up (`POST /v1/join-doors`) and shows `npx lunafold join <host>/<code>` |
| `account` | a **proof**: `lfj_<time>_<43 characters>`, its random part 32 bytes | setup makes it and stores its SHA-256 as the Worker secret `LUNAFOLD_JOIN_SHA256`, with the owner's own Cloudflare sign-in |

- **A door** lives `joinDoorTtlMs`, takes one computer, and closes at the `joinDoorMaxTries`th wrong code. A newer door
  ends the older one. The router keeps its SHA-256 alone. The codes of an address over its limit (§10) do not count
  against the door, or one address could close every line.
- **A proof** counts when its hash is the secret's, its time is within `joinDoorTtlMs` of the router's clock, and the
  router never took that hash before. Setup reads that clock from the `Date` of `GET /v1/health`. The secret may stay:
  it opens nothing twice.
- **A stranger learns nothing.** A wrong or old code or proof, and one that another computer used, gets `401
  code_invalid` and counts as a code failure (§10), and so does one while no door is open. Only what comes with a good
  one is looked at further. Before the yes the computer learns that a router is there, and nothing of the workspace, its
  size, its devices or its files.
- **A line that two computers show.** The second one gets that same `401`. The request of the first says `lineUsedTwice`
  while it stands, and so does its card: one of the two may be a stranger's.
- **Few and short.** At most `joinRequestsOpenMax` requests are open; one more gets `429 rate_limited`. A request ends
  `joinRequestTtlMs` after it was made. Without a passkey there is nobody to say yes: `409 invalid_state {state:
  "no_passkey"}`.
- **The disk.** The computer sends what its disk can take, `roomBytes`: what is free, less `joinDiskFreePercent` of the
  disk and at most `diskReserveMaxBytes`. When the space is bigger, without its private projects (whole-folder.md §3), the answer is `409 invalid_state {state: "disk_too_small"}`, without the size.
- **Only a `201` uses up** a door or a proof: after every other answer the same one counts again while it lives.
- **An answer that was lost.** The same door or proof with the same two hashes is the same computer: while its request
  asks it gets that one again, and nothing opens or counts twice. The same holds for `again`.

**The number.** For each number the computer makes a claim (32 random bytes, base64url) and picks `joinNumberDigits`
digits at random. The request has only two hashes, `claimSha256` = SHA-256 of the claim and `numberSha256` = SHA-256 of
`<claim>:<number>`. So the router cannot know the number before the owner types it, and nobody can work it out from what
the computer sent.

1. The computer shows the number and asks `GET /v1/join-requests/{id}` every `joinPollMs`. The id is all that this route
   needs. It says how the request stands, and from the yes until the first `hello` also the yes, with the number that the
   owner typed, and the public keys of the passkeys. The computer never sends the claim with it.
2. Every signed-in page shows the request by itself (`DeploymentStatus.joins`), and a phone rings (push.md §2). When
   several ask, a page says so and begins with the oldest number. The owner types the number. The page asks for the
   options with it, and his passkey signs the statement (§4.6). The page does not know yet whether the number is right.
3. The computer reads the yes and checks it **itself, before it keeps or sends anything**: the statement has its one
   form, the passkey that it names is on the list and signed its SHA-256, for the host that the request's answer named,
   with user presence and user verification; `requestId`, `claimSha256`, `name` and, in version 2, `numberSha256` and
   `sealKey` are its own; `at` is within `joinRequestTtlMs` of the router's time; and the number is the one on its screen.
4. Only then it shows its claim (`POST /v1/join-requests/{id}/device`). The router checks that the claim is the
   request's, that the typed number opens `numberSha256`, and that the computer made it before the owner first typed it.
   It makes the device in that same transaction, with a token, and answers with the space and its place. The device's id
   is `dev_` and the ULID of the request (`joinedDeviceId`), so the signed text says which device it let in.

**A number is good only on the computer that made it.** Whoever asked reads what the owner typed into his card, so two
rules keep a stranger from showing it as his own (D-722):

- While a request asks, its number stays: `again` gets `409 invalid_state {state: "asks"}` until the number was wrong or
  its time is over. Otherwise somebody who sees the new computer's screen could put that number on his own request.
- The router keeps the numbers that the owner typed for 2 × `joinNumbersMax` × `joinRequestTtlMs`, each with its place
  in their order. One that was typed before the computer made its own opens nothing there, and counts as wrong. So a
  number typed into a stranger's card is lost for him, and still lets the owner's own computer in, which shows it.

**The statement** is compact JSON with the keys in this order, and no other text is one (`joinText`, `parseJoin` in
contracts/ts/src/join.ts; `JoinStatement` in Go):

```json
{"lunafold":"join","v":1,"deploymentId":"dep_…","host":"lunafold.example.com","requestId":"jrq_…","claimSha256":"…","name":"MacBook-Air","number":"482","passkeyId":"psk_…","at":1797431435000,"nonce":"…"}
```

- **A wrong number** gives nothing to anybody: no device was made and no token exists. The computer says so, keeps
  nothing, and asks for another number in the same request (`POST …/again`, with the claim of the number before and two
  new hashes). The router then sees that the typed number did not open the old hash, counts it in `wrongNumbers`, and
  raises `security_event {event: "join_wrong_number", name}`. At most `joinNumbersMax` numbers for one request; after
  the last one it is over (`wrong_number`). A computer that sends the claim of a wrong number gets `409 invalid_state
  {state: "wrong_number"}`, and its request is over too.
- **Nobody answered.** `again` also takes a request whose time is over, for `joinRequestTtlMs` more, when fewer than
  `joinRequestsOpenMax` are open. Setup does it once by itself, then it stops. A new number ends the ceremonies that are
  open for the request.
- **The computer stops** before it is in, by Ctrl-C or an error: it takes the request back with its claim
  (`POST …/withdraw`), and nobody is asked for it any more. A door that it used stays used.
- **A run that was cut.** The same claim gets the same device however often it asks, each time with a new token that ends
  the one before, for `joinRequestTtlMs` after the yes and until that device says its first `hello`.
- **The name** is the computer's own, in letters, digits, `-` and `_`: in the card one with spaces could read like a
  sentence of the page. Where another device has it already, ` 2`, ` 3` and so on follows, so two computers never have
  one name. A laptop gives its name free when a computer that asked with the same one comes in, and is removed, when it
  joined and said no `hello` for `joinRequestTtlMs`, or has no token any more because of a recovery (§6).
- **A computer that was here before** is a new device, and never the one that it was. The token of a removed device goes
  on answering `revoked`. A computer that still holds one from before sends its SHA-256 with the claim
  (`oldTokenSha256`): the router removes the device that it was in the same step, and the servers that this one added
  name the new device from then on (`Device.addedBy`, §3.1).
- **The place** is where the space lies on the laptop that made the deployment, below its home folder (`PathProfile`,
  stream.md §7.7), or null when it is not in there. No other path of that computer is told, only its name
  and the day the deployment was made (`madeOn`, `madeAt`).
- **Seen.** Each of these raises `security_event`: a door was made (`join_door_created`), a wrong number
  (`join_wrong_number`), a computer came in (`join_device_created {deviceId, name, via}`). A no needs no step-up and
  grants nothing. It also takes back a yes that the computer has not used.
- **What it cannot stop.** A router that lies from the first contact on, lists a passkey of its own and gets the number
  typed on its page is believed (§4.5). Without a page it can only guess: `joinNumbersMax` of 1000 numbers for each run.
  Nor does the number stop somebody who holds the owner's phone and its code: he lets in a computer of his own. Its
  values wait an hour when it is at a new place (values.md §10.3); its files do not.

**The new computer's seal key** (values.md §10.1). A request with `sealKey`, the public half of a key that the computer
made for it, gets a statement of **version 2**: `"v":2`, and right after `claimSha256` the request's `numberSha256` and
`sealKey`. Everything else is the same. So one signature says that this computer comes in and which key is its own, and the
owner's other computers check that signature themselves before they seal anything for it.

- A request without `sealKey` gets version 1. A reader refuses a version 1 with one of the two and a version 2 without both.
- **Version 1 stays readable.** A computer whose router knows no version 2 gets version 1 and comes in as before. It has
  no yes for its key then: values come after the owner's next yes for it on the phone (values.md §10.2).
- `sealKey` stays the same when the computer takes another number (`again`): it belongs to the request.
- The router keeps the statement with its assertion and the claim once the device is made, as that device's yes, and sets
  `Device.sealKey` in the same transaction. Before that it is only a part of the request and goes with it. With the claim
  every computer checks that the number which the owner typed was that computer's: the number in a stranger's card, which
  let nobody in, gives him no values either.
- The card of the request says it in one line, `It also gets the values of your projects.`, when the request has `values`:
  the statement will have the key, and the router knows a value of a project.

`DeploymentStatus.joins` lists each request, without a number, a claim, a code or a proof:

| `state` | While |
|---|---|
| `asks` | the number waits for the owner |
| `approved` | he signed, and the computer has not come for its device |
| `joined` | the device is made and has not said `hello` yet |
| `wrong_number` | the last number was wrong too, and the request is over |

A request leaves the list with the first `hello` of its device, with a no, when the computer takes it back, and at its
`expiresAt`. A router from before this knows none of these routes and answers `404 not_found`: setup then says that `npx
lunafold init` on the computer that made the deployment updates it.

## 5. Web sessions and cookies

- Created by registration or sign-in. Cookie:
  `Set-Cookie: __Host-lf_session=<secret>; Path=/; Secure; HttpOnly; SameSite=Strict; Max-Age=<seconds until expiresAt>`.
- Expiry (SEC-6, D-82): idle `webSessionTtlDays` (7) and absolute `webSessionMaxAgeDays` (30):
  `expiresAt = min(lastUsedAt + webSessionTtlDays, createdAt + webSessionMaxAgeDays)`; `lastUsedAt` is written at most
  once per `webSessionTouchIntervalMs`, and the cookie is re-sent with a fresh `Max-Age` when it is.
- `WebSession` = `{ "webSessionId": "wss_…", "createdAt", "lastUsedAt", "expiresAt", "passkeyId", "userAgent": string
  (≤ 200 chars), "current": bool, "stepUpAt"?: int }`.
- Logout deletes the record and sends the cookie with `Max-Age=0`, and with `Clear-Site-Data: "cache"`, as a file that
  was shown in the page can still be in the browser's cache. Deleting a passkey revokes the web sessions created with
  it. Expired or revoked → `401 unauthorized` (WebSocket: close `4401`).
- The page asks before it logs out, and names the files with words that are not saved. Then every tab of that browser
  shows the sign-in at once, and what the page kept there is deleted: the last look (§9), those drafts, what was shared
  to the app and the list of files opened in other apps. When the router cannot be reached the page says that, and logs
  out as soon as it can be, at the latest before the next sign-in.
- A browser's push address (push.md §6) goes with a logout, a revocation and the deletion of the passkey. It stays when the
  session only expires, else a phone would go silent after `webSessionTtlDays` without a word (D-365). A push gives no
  access: the page it opens asks for the passkey again.

## 6. Bootstrap and recovery

- C2 generates a bootstrap token locally, stores its SHA-256 as the Worker secret `LUNAFOLD_BOOTSTRAP_SHA256` at deploy,
  then calls `POST /v1/bootstrap` with it (files-api.md §15). The DO verifies the token's hash equals the secret,
  creates the deployment (`dep_…`), the owner `userID`, the first space, the laptop device, the admin token, and the
  machine device (token for Fly, enrollment code for own machines, none for `none`), records the hash as used, and
  returns the secrets once. A second call → `409 already_bootstrapped`. A missing, empty or non-64-hex
  `LUNAFOLD_BOOTSTRAP_SHA256` → `403 bootstrap_disabled`; the hash comparison is constant-time (SEC-25).
- **Recovery** (owner lost every passkey, or suspects a takeover): the root of trust is the owner's Cloudflare account.
  `npx lunafold init --recover` first deploys the router of its own package, also when that version is there already, and
  stops when it cannot: whoever took the router over may have changed its code, and every device trusts after a recovery
  what the router names (§4.5). Then it generates a new bootstrap token, sets the new hash as the Worker secret, and calls
  `POST /v1/bootstrap {recover: true}`. The DO accepts it only if the hash equals the current secret and was never used
  before; it then revokes every admin token, web session, app password and device token (SEC-5; the hashes of a removed
  device's tokens stay: they open nothing and go on answering `revoked`, D-546), forgets every start key, which whoever
  had the router may have had (power.md §8.2), deletes every outstanding enrollment code with its add (§3.1), door and
  join request (§4.7), setup code and open WebAuthn ceremony (sec-router F6), the push key and every push address
  (push.md §6), every forward (stream.md §12), every yes for environment values (values.md §5.3, §10.2) and every owner's
  key with its copies (values.md §11.5), closes every socket, mints a new admin token (in memory) and a new
  laptop token, and returns them. Setup re-tokens the machine: Fly: `GET /v1/devices`, the unrevoked `machine` device, `POST /v1/devices/{id}/rotate-token` with the admin token, the result as the Fly secret
  `LUNAFOLD_MACHINE_TOKEN` (`POST /v1/devices {kind: "machine"}` only when no machine device exists; while one exists
  it answers `409 already_exists`); own machine: a new enrollment code and one-liner, but only for a server that the
  router still has: when setup knows the device id of the server that it would install on, and `GET /v1/devices` has no
  unrevoked one with it, it makes no code, installs nothing there and forgets that server (D-940). The owner removed it.
  Which server it is, only an id says (D-620): the one that the server tells over SSH, else the one that setup recorded
  for its address. That holds for a server that he names in that run (`--own-host`) too: his word names an address, and
  not which of his servers it is. What a server tells is no proof: one that was taken over can tell every id that it has
  read, and an update writes down what it tells. So an id that setup recorded for another address too gets no code, and
  neither does a told one while the router still has another server that setup recorded for this address. Setup says so in
  one line, and keeps its record. For a pasted line
  (`--own-one-liner`), which can tell no id, a recovery makes a code only when the router has exactly one server, and the
  line above it names that server. Where setup asked for the code of a new server and the answer names one (`deviceId`,
  files-api.md §12), that one came in since setup looked: setup does not use the code, says so and goes on. Every other
  server lost its key too, and setup prints one line for each: it is removed on the dashboard and then added again. One
  that does not answer over SSH, as while it is off, stops no recovery (D-761): setup says that it did not get its new key
  and how it comes back, which is its removal on the dashboard and then `npx lunafold add`, and goes on to its last lines.
  A later run names that `add`, and asks for no second recovery. The router marks this admin
  token as a recovery token: until it expires it may also `DELETE /v1/passkeys/{id}` (`force=1` for the last one).
  With no passkey left the admin token may mint a setup code (§4.2), and setup shows it. With a Fly server it prints how to revoke Fly tokens (`fly tokens list`, `fly tokens revoke <id>`,
  research fly.md). Spaces, history and sessions stay; what somebody read or ran before is not undone. Jobs that run on a
  server end with its key (machine.md §1.5), and setup says so before it begins. The owner's yes
  ends as if he took it back (§4.5), and every device that gets its new token or code trusts the passkeys afresh. The other computers have no token
  any more: each one joins again (§4.7), and setup tells such a computer from one that is in by the answer of `lunafold
  first-look --hub` (architecture.md §4.2). The computer that runs the recovery gets the first one's device. When it had
  joined before, nobody is its own old device any more: the router removes the other computer that has the name which
  this one sends (D-940).
- **What `--recover` takes along** (D-643): it sends `passkeys: "delete"` and asks nothing. In the recovery's own
  transaction every passkey goes, every lease ends (modes.md §5.5) and nothing that waits runs any more: requests for a
  session, queued prompts, a cut reply that would go on, a picked mode, and the folders' trust records (agents.md §3.9).
  With a passkey left, somebody else could sign in and make another one before the owner has answered a question about
  it, and what he had ordered would run on the owner's computer after the recovery. An older setup leaves the field out,
  lists the passkeys and deletes each one that the owner does not keep.
- **A first setup that was cut** (D-644): the tokens of a stopped run are gone with it. While `passkeys.newest` is null
  and setup has never recorded a passkey here, the next run does the same recovery by itself, without a word: all that
  it cuts off was made by the stopped run. It sends `passkeys: "none"`, so the DO refuses it once somebody has a passkey,
  whatever setup knew when it asked. Then a run whose key still works goes on with that passkey, which a code of the
  stopped run made; one without a key stops and names `--recover`, since another computer has the hub. Setup counts its
  own key as gone from the moment before the call: the call ends it, also when its answer gets lost. Where a passkey was
  recorded and none is there now, setup does not do this by itself: other devices may hang on the hub, so it stops and
  names `--recover`.

## 7. App passwords (WebDAV)

- Created by the owner (web page) with `POST /v1/app-passwords`; one per
  device or app; the password is shown exactly once.
- `AppPassword` = `{ "appPasswordId": "apw_…", "name": string (1–64, e.g. "iPhone Owlfiles"), "hint": string (last 4
  characters), "spaces": [spaceId] | null (null = all), "readOnly": bool, "createdAt", "lastUsedAt": int|null }`.
- Scope: files only, via `/dav/*` (webdav.md), never protected paths (state.md §10.4, SEC-1). No sessions, modes,
  machine control, settings, or `/v1` routes. Creating one needs a step-up (§4.4). Deleting one deletes its locks,
  lock-null records and `seen` records in the same transaction (SEC-15).
- Every request carries Basic credentials. B3 normalizes the password (strip `lfp-`, lowercase, Crockford `i`/`l` →
  `1`, `o` → `0`), hashes it (SHA-256 hex) and asks B1, which looks it up on every request: no cache, so revocation
  is immediate. `lastUsedAt` is written at most once per `appPasswordTouchIntervalMs`.
- HTTPS only (SEC-23): every `http:` request gets `403` (never a `401` challenge); a valid app password sent over
  `http:` is revoked at once with status warning `app_password_exposed` (webdav.md §1). Setup turns on "Always Use
  HTTPS" for a custom-domain zone (whether a zone without it passes plain HTTP to the Worker is not verified).

## 8. Origin and CSRF

- Cookie-authenticated requests: `Origin` must equal `LUNAFOLD_ORIGIN` on every non-GET/HEAD request and on the
  `/v1/ws/view` upgrade (`403 origin_mismatch`); on GET it is checked when present. Every cookie-authenticated non-GET
  must also carry `Lunafold-Request: 1` (`403 csrf_required`): a custom header forces a CORS preflight that the router
  never approves.
- Bearer-token requests need no `Origin`; one that is present must match.
- `/dav/*`: cookies are ignored; a request with an `Origin` header other than `LUNAFOLD_ORIGIN` → `403` (browsers with
  cached Basic credentials cannot be used for cross-site writes; non-simple methods need a preflight that never
  succeeds).
- The router never sends `Access-Control-Allow-*` headers and answers preflights `403`.

## 9. Security headers and user content (DESIGN §16.6)

- App shell (assets `_headers`) and every Worker response:
  `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self'; frame-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'`
  (`'unsafe-inline'` for styles only, needed by CodeMirror 6's injected styles),
  `Strict-Transport-Security: max-age=31536000`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
  `X-Frame-Options: DENY`, `Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`,
  `Permissions-Policy: camera=(), microphone=(), geolocation=()`.
- **User content never runs on the page's origin**: file bytes are served only by `/v1/ns/{ns}/file`, `/v1/ns/{ns}/zip`,
  `/v1/blobs/{sha256}` and `/dav/*`, always with `Content-Security-Policy: sandbox` (no `allow-scripts`, no
  `allow-same-origin`) and `X-Content-Type-Options: nosniff`, as `attachment` except the safe inline types of
  files-api.md §9.1. The page renders agent markdown with raw HTML disabled and never as an HTML string (parsed
  tokens become elements, or a sanitizer runs on any HTML it builds), shows images (SVG
  included) only through `<img>` with blob URLs, and renders spreadsheets as text cells (SheetJS). A separate raw-content
  origin is COULD.
- **Inline types** (SEC-18): inline only for the listed image, audio, video and PDF types and for text types; text types
  always go out as `text/plain; charset=utf-8` (never `text/html`, `image/svg+xml`, `application/xml`,
  `text/javascript`), with `sandbox` CSP and nosniff.
- **PDF preview** (IM-26): only `GET /v1/ns/{ns}/file?disposition=inline` for `application/pdf` sends
  `frame-ancestors 'self'` (in its `sandbox` CSP) and no `X-Frame-Options`, so the page can show it in an `<iframe>`;
  every other response stays unframeable.
- **Blob URLs**: the page creates them only for images, audio, video and PDF with an explicit type, and never navigates
  to or opens a blob URL of HTML, SVG, XML or an unknown type (blob documents run in the page's origin).
- **Links** in rendered markdown: only `https:`, `http:`, `mailto:` and in-app routes; external links get
  `rel="noopener noreferrer"`.
- **Taps on their way** (D-687): until the router has them, the page keeps in an IndexedDB database of its own the words of
  a message with the ids of its photos, and the ids of an answer: session, request, and the option or the choices of a
  form. Never an answer with words or numbers that the owner typed, since any of them can be a password; it is sent as long
  as its page is open. Never a photo's bytes, a token or the web session's identifier. Each entry belongs to one web
  session, which alone sends it, and it goes at sign-out, at the router's own `401` and after the time of files-api.md
  §10.8. A `401` is the router's own only with its error body (files-api.md §3.1): the login page of a network signs nobody
  out.
- **Remote strings** (file names, titles, device and app-password names, user agents, lock `owner` XML, dead
  properties, permission and elicitation text, tool titles) are rendered as text with `unicode-bidi: isolate`; bidi
  controls (U+202A–U+202E, U+2066–U+2069) and zero-width characters are shown escaped.
- **`Content-Disposition` ASCII fallback** (`filename="…"`): every byte outside 0x20–0x7E and `"`, `\`, `;`, `%`
  become `_` (bidi and zero-width characters included); the real name goes in `filename*=UTF-8''…`.
- **Permission and elicitation requests** come from the agent: the page shows the tool name, the command and the files
  as the agent sent them, a change to a file as every line that goes, comes and stays, and every other field of the
  raw input by its name, with nothing left out (D-413); it offers no answer that allows while a part of that is folded
  away. It shows URL elicitations as text with the host highlighted and never opens them automatically, and warns when
  a form asks for a password or token.
- **The copy of the last look** (D-412): the page keeps the names, states and times it showed in `localStorage`, to
  open with them the next time, and of a machine how many files only it had, never their names. It never holds the web
  session's identifier or a token (the cookie is `HttpOnly`, §5), a message, a command, a file or the words of a
  request. It has at most `webLastLookMaxBytes` and is gone when the web session ends, and after
  `webLastLookMaxAgeMs` at the latest. Its strings are remote strings, and nothing is allowed because of it.
- **SheetJS** (SEC-19): B2 pins `https://cdn.sheetjs.com/xlsx-0.20.3/xlsx-0.20.3.tgz` (or a newer CDN release) with its
  integrity in the lockfile; CI fails when `xlsx` resolves from the npm registry (whose `xlsx` 0.18.5 is affected by
  CVE-2023-30533 and CVE-2024-22363). Parsing runs in a dedicated Web Worker with the caps `sheetInputMaxBytes`,
  `sheetDecompressedMaxBytes`, `sheetZipEntriesMax`, `sheetRowsMax`, `sheetColumnsMax` and the timeout
  `sheetParseTimeoutMs` (config.md §9); cells render as text.

## 10. Rate limits

- Counters live in the DO, keyed by (kind, client IP from `CF-Connecting-IP`; IPv6 addresses by their /64), window
  `rateWindowMs`: app-password failures (`appPasswordFailuresMax`), passkey sign-in failures (`loginFailuresMax`), code
  failures (`codeFailuresMax`), which a wrong door, proof or claim of a new computer is too (§4.7). A presented
  credential is checked first: valid credentials always pass, and above the limit only failing attempts of that kind
  from that IP get `429 rate_limited` with `Retry-After` until the window ends (a neighbour behind the same address
  cannot lock the owner out). Only failures write rows, two each, and above the limit none: whoever goes on would use up
  the rows that Cloudflare's free plan has for a day. A wrong device token has no limit of its own and writes one row.
  Failures of all IPs above `authFailuresWarnPerWindow` per window raise status warning `auth_failures_high` (SEC-17);
  those above an address's limit are not among them.
- Unauthenticated surface (SEC-17): `GET /v1/health` answers only `{ok}` without credentials; open WebAuthn
  ceremonies are capped at `webauthnOpenCeremoniesMax` per deployment, oldest dropped, and first those that nobody
  signed in asked for.
- Device WebSocket message rate: stream.md §8.8. Fly API calls: at most `flyActionRateLimitPerS` per action.

## 11. Rotation and revocation

| Secret | Rotate | Revoke | Effect |
|---|---|---|---|
| Device token | `POST /v1/devices/{id}/rotate-token` by that device, or by an admin token for a machine device (never a web session, SEC-3): a pending token; the daemon stores it in the Keychain, then reconnects; the runner rotates its own token once after enrollment or first start and keeps it only in `/data/state` (SHOULD, SEC-8); an admin rotation of a machine token is setup's recovery path (§6), which writes the Fly secret; the laptop CLI does not rotate machine tokens in v1 | `DELETE /v1/devices/{id}` (deletes its locks too, CR-25); the router keeps the hashes of its tokens, so that they go on answering `401 {reason: "revoked"}` (D-546) | the old token stays valid until the new one is first used, at most `tokenRotationOverlapMs`; `security_event`; what stays on a machine that was removed: whole-folder.md §4; revoked → its socket and its tunnels closed `4401`, every forward that names it deleted (stream.md §12) |
| Admin token | `POST /v1/admin/rotate-token` (SHOULD; same expiry) | expiry (`adminTokenTtlMs`), revoking its laptop device, recovery (§6) | immediate |
| Web session | idle and absolute expiry (§5) | logout, `DELETE /v1/web-sessions/{id}` (step-up for other sessions), passkey deletion | immediate |
| Door and proof of a new computer (§4.7) | a newer one | used once, `joinDoorTtlMs`; a door also after `joinDoorMaxTries` wrong codes; recovery (§6) | immediate |
| Passkey | — | `DELETE /v1/passkeys/{id}` (step-up, or a recovery admin token, §6; last one needs `force=1`), a recovery with `passkeys: "delete"` (§6) | its web sessions revoked; its open setup codes end, and so does its yes to a line whose server has no device yet (§3); it can give no new yes; the owner's yes it gave stands, but not when a recovery deletes the passkey (§4.5); its yeses for environment values and its owner's key go with it (values.md §5.3, §11.5) |
| The owner's yes (§4.5) | giving it again | `DELETE /v1/owner-yes` (no step-up), recovery (§6) | at once on every connected device, on the others at their next `welcome` |
| App password | create a new one | `DELETE /v1/app-passwords/{id}` (its locks, lock-null and seen records go too); exposure over `http:` (§7) | immediate |
| Agent API key (DESIGN §16.12) | `lunafold agent auth set` on the laptop writes the provider secret directly (Fly API with a short-lived token the owner pastes or the CLI mints with `fly tokens create deploy -a <app> --expiry 1h`, never stored; or SSH to the own machine's env file) and updates the machine with `min_secrets_version` at a safe point | same, and the owner deletes the old key in Anthropic's Console | never passes through the router or storage; the phone cannot change it |
| Agent's own login on a machine (D-355) | the agent renews it; `lunafold agent login claude --on <server>` signs in again (agents.md §3.10) | `lunafold agent logout claude` in the container, or Claude's own account settings | made and kept on that machine by the agent's own program: never in Lunafold's memory, its settings, the router or a sync |
| Push key pair and push addresses (push.md §6) | never by itself | the key: recovery (§6); an address: `DELETE /v1/push/addresses/{pushId}`, logout or revocation of its web session, deletion of its passkey, recovery | every browser subscribes again at its next opening; until then it gets nothing |
| Machine's seal key (values.md §3) | the machine makes a new one when its own is gone; the private half never leaves it | `DELETE /v1/devices/{id}` deletes its sealed copies and the yeses that name only it; the machine takes the values out when it is told `revoked` (values.md §6.4) | new key: its copies are dropped, a yes for it covers it no more, `security_event`; a computer that pinned the old key seals for the new one only after it read that over SSH, one without a pin only once a new yes names it |
| Computer's seal key (values.md §10.1) | a new one at each join, and when its own is gone; the private half never leaves it | `DELETE /v1/devices/{id}` deletes its sealed copies and its yes; what is in its files stays | new key: its copies are dropped, its yes ends, `security_event`; the other computers seal again after a new yes |
| Owner's key (values.md §11), off for now | never | its passkey's deletion, recovery | its copies are deleted with it; the next Face ID makes a new one for a passkey that is there |
| Fly deploy token (`FLY_API_TOKEN`, Worker secret) | setup re-mints it with expiry `flyTokenExpiryHours` (machine.md §3, SEC-12) and re-sets the Worker secret | `fly tokens revoke <id>` or the Fly dashboard | — |
| Start key of a server at AWS or Azure (power.md §8) | a laptop makes a new one with the owner's own sign-in, and deletes the old one there once the router has the new one | `DELETE /v1/devices/{id}/start-key`, `DELETE /v1/devices/{id}`, the machine's next enrollment and a recovery (§6): the router forgets it. At the provider a laptop with the owner's sign-in deletes the IAM user or the app and its role `lunafold-<device id>` | in the router immediate, `security_event`; at the provider when that laptop has done it |

## 12. Scope matrix

| Capability | laptop | machine | web | admin | app password |
|---|---|---|---|---|---|
| Space files: read, commit, locks, history, restore, zip | yes | yes | yes (protected paths: step-up + `allowProtected`) | no (the laptop uses its device token) | `/dav` only (its spaces, `readOnly`, never protected paths) |
| Space files: purge (files-api.md §8.9) | no | no | yes (step-up) | no | no |
| Agent namespace: read | yes | yes | no | no | no |
| Agent namespace: write `session`/`shared` classes | yes (fenced) | yes (fenced) | no | no | no |
| Agent namespace: write `config` class | yes | no | no | no | no |
| Full index listing, event keys | yes | yes | no | no | no |
| Projects: list (files-api.md §6.1) | yes | yes | yes | yes | no |
| Projects: rename | no | no | yes | yes | no |
| Projects: close or open a folder that is kept on one computer (files-api.md §6.2) | yes, any computer | no | no | no | no |
| Projects: ask a computer to keep one (files-api.md §6.2) | no | no | yes | no | no |
| Files at or below a closed folder: change (state.md §11.3) | no | no | no | no | no |
| Sessions: list, read, events | yes | yes | yes | yes | no |
| Sessions: new, prompt, cancel, answers, retry, agent mode, PATCH | no | no | yes (on a laptop, `allow_*` answers and a mode that approves by itself: step-up, or the owner's yes; `OWNER_YES_MODES` anywhere: the owner's yes, §4.5; a prompt that changes plugins or Claude's settings: step-up) | yes (`OWNER_YES_MODES`: only while the owner's yes stands) | no |
| Sessions and session requests: trust the folder | no | no | yes (step-up) | no | no |
| Sessions: bring back | its own home sessions (§4.3) | no | yes | yes | no |
| Sessions: run on a device (`run-on`, files-api.md §10.7) | no | no | yes | yes | no |
| Mode: change | yes | no | yes | yes | no |
| Settings: change; passkeys: delete; web sessions: revoke | no | no | yes (step-up; `newSessionModes` alone: only for a mode that approves by itself, and not with the owner's yes, §4.4; `olderWork` alone: none) | no (SEC-5); passkeys: delete with a recovery admin token (§6) | no |
| The owner's yes: give | no | no | yes (a passkey assertion of its own, §4.5) | no | no |
| The owner's yes: take back | no | no | yes | yes | no |
| Passkeys, web sessions, app passwords: list | no | no | yes | yes | no |
| App passwords: create (step-up for web), delete | no | no | yes | yes | no |
| Push: switches, addresses, test (push.md §7) | no | no | yes | no | no |
| Setup codes: mint | no | no | yes (step-up) | only while no passkey exists | no |
| Admin-token requests: create, poll | yes (its own) | no | read only, no code or token (SHOULD) | no | no |
| Admin-token requests: approve, deny | no | no | yes (approve: step-up) | no | no |
| Devices: create; enrollment codes for the machine that is there | no | no | no | yes | no |
| Enrollment codes for a new server (§3.1) | yes (`ssh`) | no | yes (`line`: step-up) | yes (`ssh`, as the computer it was issued to) | no |
| A new server's word: answer (§3.1) | no | no | yes (a yes: step-up) | no | no |
| An add: take it off the list (§3.1) | no | no | yes | yes | no |
| An add: say that it stopped (§3.1) | yes (its own) | no | no | yes (those of the computer it was issued to) | no |
| New computer (§4.7): open a door | no | no | yes (step-up) | no | no |
| New computer: say yes, say no | no | no | yes (yes: the passkey signs it) | no | no |
| Devices: rename, revoke | no | no | yes (revoke: step-up) | yes | no |
| Own token rotation | yes | yes | — | yes (same expiry) | — |
| A machine device's token rotation | no | no | no (SEC-3) | yes | no |
| A server's yes to the whole folder (whole-folder.md §1): give | yes | no | no | yes | no |
| Start key of a machine (power.md §8.5): add | with a permit, once, for one machine (power.md §8.6) | no | no | yes | no |
| Start key of a machine: have one made (power.md §8.6) | no | no | yes (step-up) | yes | no |
| Start key of a machine: state, never the key; remove | state only | no | yes (remove: step-up) | yes | no |
| Machine: start, stop, resize | an own machine that it has adopted: start and stop, `POST /v1/machines/{id}/…` (power.md §14) | no | yes (start of an own machine: step-up) | yes | no |
| Own machine: restart (power.md §12.3) | no | no | yes | yes | no |
| Ports: open a forward (files-api.md §13.1) | on itself | no | yes, on any laptop (step-up) | no | no |
| Ports: close a forward | its own | no | yes | yes | no |
| Status, settings, devices, machine, ports and forwards: read | yes | yes | yes | yes | no |
| Whether a passkey exists, with the name and time of the newest (in the status) | yes | yes | yes | yes | no |
| Guard: confirm | no | no | yes | yes | no |
| Guard: reject | the writing device | the writing device | yes | yes | no |
| Jobs: start a command on another device of the owner (jobs.md §13, files-api.md §12.2) | yes, never on itself | no | no | no | no |
| Jobs: ask what data is missing (data-moves.md §8.1) | for itself | for itself | no | no | no |
| Environment values: names, sealed copies' versions, yeses (values.md §4.3) | yes | no | yes | yes | no |
| Environment values: store names and sealed copies | yes | no | no | no | no |
| Environment values: sealed bytes | its own copies, with a yes (values.md §10.5) | its own copies, with a yes | the owner's copies, after a step-up with a passkey that has a key (values.md §11.4) | no | no |
| Environment values: end the hour of a new computer (values.md §10.3) | yes, of another one | no | no | no | no |
| Environment values: give a yes | no | no | yes (the passkey signs it) | no | no |
| Environment values: take a yes back; ask for the computer's values again (values.md §6.6) | no | no | yes | yes | no |
| Environment values: forget a project's files (values.md §4.6) | yes | no | yes | yes | no |
| Jobs: list (jobs.md §12), also the one in the status | yes, of every device | those of the sessions it holds now | yes | yes | no |
| Jobs: read an output | yes, of every device | the same | yes | no | no |
| Jobs: stop | one without a session on every device; else its own and those of its home sessions | the same | yes, no step-up | yes | no |
| Jobs: report, and the end of an output | its own | its own | no | no | no |
| `/v1/ws/device` | yes | yes | no | no | no |
| `/v1/ws/tunnel` | yes, to a device it shares a forward with; with `for=data` to a computer with which a transfer runs | to a device it shares a forward with | no | no | no |
| `/v1/ws/view` | no | no | yes | no | no |

**Without sessions of our own** (config.md §3, D-1082, D-1085) the table is narrower. What it says of sessions, session
requests, the mode, added agents, event keys and the owner's yes is refused for every kind (files-api.md §2.1), but a
laptop's list and read of sessions, the delete of a session by the web app, and taking the yes back. A **machine** has no
agent namespace, neither read nor write, no lease and no session: its token reaches the files, and what the owner
allowed there (values, big files, ports, power). It hears of no delete that waits for the owner in such a namespace
(files-api.md §2.1). A **laptop** keeps its agent namespaces and the leases of its terminals: the conversations go on
between computers with them.

Device socket messages (stream.md §5) are checked against the sender: `presence.*` from both kinds (`shutdown` reason
from machines only; `presence.owner` counts from laptops only); `lease.request` with `tui_*` reasons from laptops only;
`session.upload_request` is sent only to the laptop that registered a `metadata` session, or to the device that is
`behind` with a session (stream.md §7.5); session-scoped messages require the lease (modes.md §5.3);
`machine.power_result` and `machine.key_result` from laptops only, and `powers` counts only in a laptop's
`device.status`; `device.poweroff_state` from machines only, and `power` counts only in a machine's.

A job without a session belongs to no session that a machine could hold, so a machine never sees, reads or stops one:
an agent on a server must not reach what the owner runs on his own computers. A Stop needs no step-up: it is the way to
end what should not run, and it starts nothing. An admin token reads no output, which can hold what the owner's programs
print.

**A start is the router's word alone** (jobs.md §13): the target believes the `from` that the router made. So a hub in the
wrong hands, or whoever has the token of one of the owner's computers, can run commands on his other computers, as him and
with his files and keys, unless `runJobs` is `false` there: that switch stands in the computer's own file, and no message of
the hub changes it. The switch is about commands alone: with `data_relay` such a hub can also order the big files of a computer
(data-moves.md §5.8), as it holds the other files of the workspace anyway.

**An admin token starts nothing itself, but it can make the token of a new computer** (`POST /v1/devices`), and that one can.
So whoever has one while it lives (`adminTokenTtlMs`, §4) can start commands until the owner removes that computer. Each device
token that is made raises `security_event`.

## 13. With the list of machines (D-1228, D-1229)

**State: built.** With a list of machines at the hub it counts before §1 to §12. trust.md says who is believed, how a
machine comes in and what the owner's yes is. Two sentences hold for everything below:

- **What the hub gives out opens the hub, and no machine.** A token, a session of the page, a passkey of the page, an admin token: with
  each of them somebody can read what the hub stores. With none of them a machine runs a command, takes a change, lets a
  machine in or gives a value away.
- **The page of the hub shows, and changes nothing** but its own sign-ins and the hub's own settings (config.md §6), which wake nothing on a
  machine (trust.md §6.1).

### 13.1 What becomes of each section

| Section | Then |
|---|---|
| §1 principals | `laptop` and `machine` are the computers and servers of the newest list. `app_password` is refused. `code` is only a setup code, `join` only a claim with its proof |
| §2 passkeys | stay, for signing in to the page. None is a yes for a machine |
| §3 setup codes | stay. A computer's token may ask for one too, at any time, for "The page, opened by a computer" below. The page shows nothing that this computer could not read. The first setup makes no passkey for the page any more |
| §3 enrollment codes, §3.1 a code for a new server | go, with the line, the claim and the word of a server. A server comes in by trust.md §17 |
| §4 device tokens | the token goes to a key of the list (trust.md §10.2). `lfd_…`, its hash and its overlap stay. `rotate-token` goes: a machine asks for a new one with its signature |
| §4.1 an admin token for the command line | goes: a computer answers with its own token, and nothing is left that needs another one (D-1591) |
| §4.2 admin tokens | stay: that of the first setup, and that of `--recover`. It reads what §13.2 says. It makes no device, no code for a machine and no join |
| §4.3 bring-back; §4.5, §4.6 the owner's yes at the hub | go. The yes is that of trust.md §5 |
| §4.4 step-up | stays for the page's own sign-ins: passkeys and web sessions |
| §4.7 a new computer | `via: "account"` with proof and claim stays, with the steps of trust.md §15. The door, the number of `joinNumberDigits`, the owner's typing, the statement, `again` and `POST …/device` go |
| §5, §8, §9, §10 | stay. A wrong signature for a token counts as a wrong code |
| §6 bootstrap and recovery | §13.3 |
| §7 app passwords | asleep: `/dav` answers `501` (launch.md §3), and none can be made. Where a test wakes file apps, `/dav` answers `404` once there is a list (webdav.md §13) |
| §11 rotation and revocation | a machine is removed by a new list alone. What it had is ended in the same transaction (trust.md §10.2) |
| §12 scope matrix | §13.2 |

**The page, opened by a computer** (D-1612, D-1613). `lunafold open` opens the page of the hub in this computer's browser, and so does
`Open Lunafold` at the icon.

| Who asks | The hub has no passkey | It has one |
|---|---|---|
| a click at the icon | the page with a code; when the hub gives none or does not answer, the plain page | the plain page, and the hub is asked for no code |
| `lunafold open` | the person's yes (trust.md §13.7), then the page with a code | the plain page, no yes |
| `lunafold open --new` | the same | the person's yes, then the page with a code |
| over SSH, or without a screen | prints the plain address, and asks the hub for nothing | the same |

- **The address** is made on this computer: `routerUrl` of its config.json, `/setup#code=` and the code, and `&has=passkey` when
  `DeploymentStatus.passkeys` names one. The code must be `lfs_` and 43 characters. The `url` of the hub's answer is neither opened nor
  shown: a hub in the wrong hands could name any address.
- **The code** opens the hub for whoever has it, from anywhere, for as long as a sign-in lasts. It stands in no list of processes
  (trust.md §13.1), no log, no answer of the background program and no output. A computer has one unused code at most: a new one
  takes the place of the last, and stands in the way of no other computer's. One that nobody used ends after `setupCodeTtlMs`. The `security_event`
  `setup_code_created` has one place for each that asks, so many of them push no other warning out.
- **With its computer everything ends that it let in:** its code, each passkey that was made with one of its codes, or further with such a passkey, and their
  sign-ins. A list that leaves the computer out ends them in the same transaction, and `DELETE /v1/devices/{id}` does too. A copy of such a passkey on another
  computer, which a password manager made, ends with it: `lunafold open --new` makes a new one there.
- **And every other sign-in of the page ends with it** (D-1715), by whichever passkey it was made: a password manager brings a passkey to each
  computer of its account, so nobody can say which browser was on the one that is gone. The passkeys of the others stay, and each browser that stays
  signs in again. A copy of such a passkey on the computer that is gone opens the page again for whoever can unlock it: it goes with the account of the
  password manager. A server that is removed ends no sign-in.
- **The newest passkey** and when it was made stand in what `lunafold open` says, with the way to delete it: `Newest passkey: MacBook Air, made Dec 28, 14:02. Not yours?
  Delete it on the page: Settings, Passkeys.`
- **A no of the hub** is said in words of our own with its code. No text of the hub's answer is shown.
- **Without a list of machines** a computer gets no code: `403 forbidden`, `required: ["web", "admin"]`. A server never gets one.
- **At the page:** a browser that is signed in shows the page at once, uses no code, and has `/` as its address. With
  `has=passkey` the sign-in is the first button and `Make a passkey for this browser` the second. Without it there is the one button of §3.
  `has` with another word is as if it was not there. It only chooses the order of two buttons, so a false one gives nobody a right.
- **How to get in** stands on the sign-in page and beside a code that is used, damaged or gone: `Type lunafold open --new on a computer with
  Lunafold.` Somebody else used the code? The page says to sign in and
  delete the passkey that one does not know. It does not name `--recover`: that ends the workspace, and with it the hub's `.env` values.
- **A passkey that was removed** says after the finger: `This passkey does not work here any more. Make a new one.`

### 13.2 Who may do what at the hub

What is not here is refused for everybody: `403 forbidden` with `reason: "list"`, and nothing is changed. Who has no credential gets `401 unauthorized`
as ever where one is needed: the claim of a join is none, but at its own routes. Every row is a wall of an honest hub. What holds against a hub in the wrong hands
is the signature that the machine checks.

| | Computer | Server | Page | Admin token | Join request |
|---|---|---|---|---|---|
| Files: feed, entries, history, pieces | yes | with `files` in the list | read | no | no |
| Files: the whole index, many pieces in one answer | yes | with `files` | no | no | no |
| Files: commit | signed | signed, with `files` | no | no | no |
| Files: restore, purge, a lock | no | no | no | no | no |
| Lists of machines: read | yes | yes | yes | yes | yes, by its own route (trust.md §11.1) |
| Lists of machines: send one | one that a yes signed | no | no | `POST /v1/trust/new`, once after a recovery; the same list again is fine | one that the recovery code signed, by its own route |
| A token | with a signature by a key of the list | the same | not needed | not needed | no |
| Join: ask, `commit`, `open`, `ready` | not needed | no | no | no | yes, its own |
| Join: `answer`, `no` | yes | no | no | no | `no`, its own |
| Commands: start, stop, read with an answer | signed | no | no | no | no |
| Jobs: list, and an output as the hub has it | yes | those of a session that it holds: none in this version | read | no | no |
| `.env` copies: names, versions, times | yes | its own | read, never a value | no | no |
| `.env` copies: send, forget, say which files are here | signed, but for the two last ones | no | no | no | no |
| `.env` copies: get | its own; the ones for `recovery` | its own | no | no | no |
| Comparison (state.md §18.10): ask | yes | no | no | no | no |
| A folder that stays on one computer: close, open | yes | no | no | no | no |
| Devices, status, projects, settings: read | yes | yes | yes | yes | no |
| Settings: change | no | no | yes, with a step-up, but for the two that need none (§4.4: `newSessionModes` to a mode that asks, `olderWork`) | no | no |
| The hub's own guard for a server (state.md §18.7): see | yes | yes | yes | yes | no |
| The same: confirm, reject, whichever server wrote it | yes | no | no | no | no |
| Setup codes for the page | yes | no | with a step-up | no | no |
| Passkeys and sessions of the page: list, end | yes | no | yes, with a step-up | yes; it ends a passkey only after a recovery (§4.2) | no |
| Signing in to the page; a new passkey with a setup code | no | no | yes | no | yes: whoever has no credential |
| The page's own session, the name of a passkey | no | no | yes | no | no |
| What an earlier version gave (launch.md §3): see it, take it back | no | no | yes | no | no |
| A first setup, a recovery (§6, §13.3) | no | no | no | no | with the bootstrap token |
| An admin token: another one in its place | no | no | no | yes | no |
| `/v1/ws/device` | yes | yes | no | no | no |
| `/v1/ws/view` | no | no | yes | no | no |

- **A computer that is gone from the list** has no row any more: `401 unauthorized`. The lists it gets when it asks for a token (trust.md
  §11.1).
- What the machines of the launch refuse by themselves (trust.md §6.1) the hub refuses too, with `501 not_supported`, for everybody: power, start keys,
  ports, the tunnel, big files, sessions, agent namespaces, push.
- **A server without `files` in the list** gets of its column the lists, settings, mode, devices, its token and its line, and nothing that names a project or a file
  (whole-folder.md §2). It hears of each new list. `lunafold add` makes no such server.
- **A join that is over** (`no`, `ended`) reads no list with its claim and hears of nobody who is on (trust.md §15.2).
- **Two calls at once:** no other call comes in between while the hub checks a sign-in, a new passkey, an admin token, a request for a token, a list or a change,
  and then gives something for it. So nothing that a list has just ended is given out behind it. That rests on how the Workers runtime answers `crypto.subtle` today; a test watches it.
- `security_event` stays for what an honest hub sees: a new list, a join that was asked for, a wrong claim, a refused token, a recovery.
- **A device that somebody took off by hand,** on the page of an earlier version, while the newest list names the machine: no machine believed it, so it was
  never gone. At the hub's next start it is a device again, without a token, and the page shows it. The machine gets a new one with its key. Whoever wants it gone types
  `lunafold remove "<name>"` on a computer (trust.md §18).

#### The routes

Each route of this version once. Those of a feature that sleeps are in launch.md §6 and files-api.md §2.1: they answer `501`, and so
does a route that changes files, to a page. `join` is whoever has no
credential.

| Who | Routes |
|---|---|
| computer, server, page, admin, join | `GET /v1/health` |
| computer, server, page, admin | `GET /v1/status`, `GET /v1/settings`, `GET /v1/mode`, `GET /v1/devices`, `GET /v1/machine`, `GET /v1/spaces`, `GET /v1/projects`, `GET /v1/guards`, `GET /v1/trust` |
| computer, server, page | `GET /v1/ns/{ns}/entries`, `GET /v1/ns/{ns}/entry`, `GET /v1/ns/{ns}/changes`, `GET /v1/ns/{ns}/history`, `GET /v1/ns/{ns}/deleted`, `GET /v1/ns/{ns}/locks`, `GET /v1/ns/{ns}/conflicts`, `GET /v1/ns/{ns}/file`, `GET /v1/ns/{ns}/zip`, `GET /v1/blobs/{sha256}`, `GET /v1/jobs`, `GET /v1/devices/{deviceId}/jobs/{jobId}/output`, `POST /v1/data/bring` |
| computer, server | `GET /v1/ns/{ns}/index`, `POST /v1/blobs/batch-get`, `POST /v1/ns/{ns}/commit`, `PUT /v1/blobs/{sha256}`, `POST /v1/blobs/batch`, `POST /v1/blobs/missing`, `GET /v1/values/mine`, `GET /v1/values/mine/copy`, `GET /v1/data/missing` |
| nobody | `POST /v1/ns/{ns}/restore`, `POST /v1/ns/{ns}/purge`, `POST /v1/ns/{ns}/locks`, `POST /v1/ns/{ns}/locks/{lockId}/refresh`, `POST /v1/devices`, `PATCH /v1/devices/{id}`, `DELETE /v1/devices/{id}`, `POST /v1/devices/{id}/rotate-token`, `POST /v1/devices/{id}/whole-folder`, `POST /v1/enrollment-codes`, `POST /v1/enroll`, `POST /v1/enroll/check`, `POST /v1/adds/{id}/answer`, `POST /v1/adds/{id}/stopped`, `DELETE /v1/adds/{id}`, `POST /v1/admin-token-requests`, `GET /v1/admin-token-requests/{id}`, `POST /v1/admin-token-requests/{id}/approve`, `POST /v1/admin-token-requests/{id}/deny`, `POST /v1/spaces`, `PATCH /v1/spaces/{spaceId}`, `PATCH /v1/projects/{projectId}`, `POST /v1/projects/{projectId}/keep`, `POST /v1/join-doors`, `POST /v1/join-requests/{id}/again`, `POST /v1/join-requests/{id}/device`, `POST /v1/join-requests/{id}/withdraw`, `POST /v1/join-requests/{id}/yes/options`, `POST /v1/join-requests/{id}/yes`, `POST /v1/join-requests/{id}/deny`, `POST /v1/values/again`, `POST /v1/values/yes/options`, `POST /v1/values/yes`, `DELETE /v1/values/yes/{id}`, `POST /v1/values/hold/end`, `POST /v1/values/refused`, `GET /v1/values/owner/copies`, `POST /v1/values/owner/copies` |
| computer | `POST /v1/guards/{id}/confirm`, `POST /v1/guards/{id}/reject`, `PUT /v1/ns/{ns}/keep/{id}`, `DELETE /v1/ns/{ns}/keep/{id}`, `PUT /v1/trust/{n}`, `PUT /v1/devices/{deviceId}/jobs/{jobId}`, `POST /v1/devices/{deviceId}/jobs/{jobId}/stop`, `POST /v1/devices/{deviceId}/compare`, `PUT /v1/values/files`, `DELETE /v1/values/files`, `POST /v1/values/mine/have`, `GET /v1/values/recovery` |
| admin | `POST /v1/trust/new`, `POST /v1/admin/rotate-token` |
| join | `POST /v1/trust/token`, `POST /v1/bootstrap`, `POST /v1/join-requests`, `GET /v1/join-requests/{id}/trust`, `PUT /v1/join-requests/{id}/trust/{n}` |
| computer, join | `GET /v1/join-requests/{id}`, `PUT /v1/join-requests/{id}/steps/{step}` |
| computer, page | `GET /v1/values`, `GET /v1/data`, `GET /v1/data/only`, `POST /v1/data/forget`, `POST /v1/setup-codes` |
| page | `PATCH /v1/settings`, `POST /v1/auth/logout`, `GET /v1/auth/me`, `PATCH /v1/passkeys/{id}`, `GET /v1/app-passwords`, `DELETE /v1/app-passwords/{id}`, `DELETE /v1/push/addresses/{pushId}`, `GET /v1/devices/{id}/start-key`, `DELETE /v1/devices/{id}/start-key`, `DELETE /v1/owner-yes`, `DELETE /v1/ns/{ns}/locks/{lockId}` |
| page, join | `POST /v1/auth/register/options`, `POST /v1/auth/register/verify`, `POST /v1/auth/login/options`, `POST /v1/auth/login/verify` |
| computer, page, admin | `GET /v1/passkeys`, `DELETE /v1/passkeys/{id}`, `GET /v1/web-sessions`, `DELETE /v1/web-sessions/{id}` |

### 13.3 `--recover`

For the case that no computer and no code is left (trust.md §16.4). §6 stays with these changes:

- It deploys the hub of its own package first, as today, and says what is lost **before** it changes anything: `.env` values.
- `POST /v1/bootstrap {recover: true}` ends every token, session and passkey as today, and gives an admin token and a device token. The devices of before
  stay in the hub until the new first list is there. The device token reads the files before that list. So can whoever has the Cloudflare sign-in, which a recovery
  needs (trust.md §8): it opens nothing more. No machine takes anything for it.
- The computer makes its keys, the new code and list 1, sends it with `POST /v1/trust/new`, and gets its token by trust.md §10.2.
- Nothing is made anew for a server. It is added again over SSH.
- While the first list is missing, a run that was cut goes on where it was. It asks for no second recovery.
- **Whether a first setup was cut says the list alone:** a hub without one, **and a computer that has no `lists.json` of its own.** A passkey of the
  page that is missing says nothing, since the first setup makes none. So D-644, the recovery that goes on without a word, holds for the two together.
- **A computer that has a list never goes there by itself,** whatever the hub says: after a recovery files are taken without a signature (state.md §18.8), and a
  hub that lies, or that lost its storage, says "no list" too. It sends its own lists again (trust.md §11.3). Only `--recover` that the owner typed ends its workspace.
- `recover: true` with `passkeys: "none"`, at a hub that has a list: `409 invalid_state {state: "listed"}`. Only `passkeys: "delete"`, which `--recover` sends, takes a hub
  with a list back.

### 13.4 What a tester breaks

A page session, an admin token, a server's token and an open join, each at every route of §13.2 that is not theirs; an old token after a removal; a request for
a token with another host, an older time, a key that is not in the list, or the key of a removed machine; a join with a claim of another one. Every
one is refused, and no machine hears of it.
