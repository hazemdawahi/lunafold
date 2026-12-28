# Push notifications (protocol v1)

Implemented by: B1 (rules, key, addresses, sending), B2 (service worker, settings, what a page reports), A2 (what a
plain terminal asks), A3 (whether somebody is at the computer). Shapes: `contracts/schema/push.json`, and
`stream.json` for the messages of §4. Numbers: config.md §9, group `push`. Reasons and sources: DECISIONS.md §40.

A push tells the owner that a session waits for an answer, that a long job ended, or that a computer left a reply
unfinished. The router sends it itself, to the push service of the browser's maker (RFC 8030). No other service takes
part.

## 1. What rings

A **ring** is one push about one thing, to every browser with an address (§6). The rules name no agent: they read the
events and states that every agent has (stream.md §7, §8). Each ring has a key, and lasts until its key closes.

| Kind | Comes with | Closes with | Switch |
|---|---|---|---|
| `permission` | an open `permission.requested`; `terminalAsk: permission` (§4) | the request is resolved; the state changes | `waits` |
| `plan` | an open `permission.requested` whose tool call has the ACP kind `switch_mode`; `terminalAsk: plan` | the same | `waits` |
| `question` | an open `elicitation.requested`; `terminalAsk: question`; a reply ended, and its last agent message ends with a question mark (`?`, `？` or `؟`) | the same; the next reply starts | `waits` |
| `sign_in` | a reply ended with `agent_auth_failed`; state `paused(agent_auth_missing)` | the next reply starts; the state changes | `waits` |
| `trust` | `paused(trust_needed)`, of a session or a session request | the state changes | `waits` |
| `failed` | a reply ended with another error; state `error`; a session request `failed`; `paused` with `machine_start_failed`, `space_too_large` or `budget_exceeded` | the next reply starts; the state changes; the owner closes the request (files-api.md §10.3) | `waits` |
| `asleep` | §3 | the computer is back | `waits` |
| `device` | a computer asks for the owner's approval: an admin-token request (auth.md §4.1) | its page is opened; it is answered or expires | `waits` |
| `device` | a new computer asks to join (auth.md §4.7) | it is answered, or its time ends | `waits` |
| `device` | a new server shows its word and waits for the owner's answer (auth.md §3.1) | it is answered, or its code ends | `waits` |
| `finished` | a reply longer than `notifyLongReplyMs` ended | the next reply starts | `finished` |
| `job_ended` | reserved, not connected: a job ended (jobs.md §10) | the program's record goes | `finished` |

**Without sessions of our own** (config.md §3, D-1086) only `job_ended` and `device` ring. No other kind opens a ring,
whatever a computer says of a session in one of its terminals.

- **One ring per key.** A key rings at most once until it closes, also after a restart of the router. A machine that is
  away for a while closes none that rang: once it is back, the session waits for the same thing. (What waits in a
  terminal ends when its computer announces a sleep, which rings by itself, §3.) One failure is one key: the `error`
  state that follows a failed reply does not ring again, unless a prompt was sent in between.
- **One cause rings once.** Several sessions can wait for the same thing: a `paused` reason of the same machine (a
  sign-in, missing or refused: of the same agent), or the trust of the same folder. The first of them rings, and while
  one of them waits the others count as sent.
- **A question at the end of a reply** is looked for when the ring is due, since the text can arrive after
  `turn.ended`. Closing quotes, brackets and Markdown marks after the question mark do not count. When no text of that
  reply is in yet, the router looks once more after `notifyDelayMs`.
- **The length of a reply** counts from its first `turn.started`, across a move and an agent that was started again
  (`source: continuation`), without the time in which it waited for an answer of the owner. A reply that did not end
  with `end_turn` "stopped", also at the time limit of modes.md §11 (`cancelled` with the event `notice:<turnId>`).
- **A repeating session rings once until the owner answers.** A reply with `scheduled` (§4) never rings as `finished`,
  and its start closes the ring of the reply before it only when that one was `finished` and went out. Its end closes one
  that went out while it ran, and any `finished` when it failed: the end of a long reply asks nothing, and must not hide a
  question or a failure that comes after it. One that did not go out yet is looked at `notifyDelayMs` after that end at
  the earliest, and a question found then came with it: who saw the long reply end has not seen it. A `sign_in` closes at the end of such a reply that worked, or once the
  device says that it is signed in, not at the start of the next try.
- **A pause rings once no reply runs.** A budget that is used up lets the running reply end (modes.md §11): nothing
  stands still before that.
- **Silent:** a reply the owner stopped (`cancelled`, `interrupted`); one that goes on elsewhere (`handoff`,
  `lease_lost`) or whose agent is started again (`agent_crashed`); a short reply without a question; a subagent's end;
  what the agent's mode allows; the state `awaiting_permission` alone; the other paused reasons, which pass without
  the owner or have rung before (`input_timeout`).

## 2. When it stays quiet

1. **It waits first.** A ring goes out `notifyDelayMs` after it came. Closed by then, it never does: an answer given
   anywhere counts, on a page, in a terminal or on another device. A prompt sent since a reply ended answers it, also
   while it waits for a machine.
2. **Not where the owner is.** When it is due, the router looks where the session is shown. **What only tells** (the end
   of a reply, also one with a question at its end, and a computer that fell asleep) is over once he saw it. **What
   stops the agent** (all the rest) is not: he can leave without an answer, so it is only held back.

   | The session is | Used since the ring came | Last used before it came, less than `notifyTouchedMs` ago | Else |
   |---|---|---|---|
   | on a visible page (`viewer.screen`, §4) | what only tells was seen and never rings; what stops the agent rings when that touch is `notifyTouchedMs` old | it rings when that touch is `notifyTouchedMs` old | it rings |
   | open in a terminal (`attached`) of the computer that runs it, or ran it last (`presence.owner`, §4) | it rings once nobody has used the computer for `notifyTouchedMs`; the end of a reply never rings | the same, and the end of a reply rings then too | it rings |

   - A page that leaves the session holds a ring as if it still showed it, whether it went to the back, to another
     session or offline. A phone that was put away looks the same as one that went dark by itself, so a page that
     nobody touched proves nothing.
   - A ring without one session of its own (several sessions, a session request) is held back by a page that shows no
     session, and is never seen there.
   - No page holds a ring of the kind `device` back: somebody waits at that computer or server, and a phone that was put
     away after the line was read looks like one in use. An approval's own page closes its ring. A new computer's card,
     which lies over every page, and a new server's question close theirs with the answer.
   - A terminal that was closed after a reply ended or failed counts as used.
   - What stops the agent waits, too, while the machine that asks has no connection: an answer given there comes with
     the next one. It rings `notifyDelayMs` after that one began, or goes with the lease when none comes. A connection
     that comes and goes holds it for `leaseTtlMs` at most.
   - Where more than one row applies, a page on which it was seen decides, else the latest time.
3. **The two switches**, `waits` and `finished`, are on at first and hold for every browser. With its switch off a ring
   counts as sent.

Lunafold has no quiet hours: the phone has them.

## 3. A computer that left a reply unfinished

- `presence.sleeping` from a laptop with a reply running or a question open: one ring of kind `asleep` for the
  computer, `notifySleepAfterMs` later. So does a `lease.release` whose `continuation` is `needed` for `sleep` or
  `shutdown`, from a laptop that is not awake or from a server: the announcement can overtake the first state of a
  reply, and a server that is shut down in order says nothing else. One that the owner stops or resizes himself
  (`device.drain`, modes.md §8) rings nothing.
- A lease that expires during a reply (modes.md §5.5), or with a prompt that the device has taken, of a laptop or a
  server: the device was silent for `leaseTtlMs` already, so the ring comes `notifyDelayMs` later.
- `presence.awake` or a `hello` of that device closes it: a lid that opened again rings nothing.
- When it is due it rings only for sessions that still wait: `pendingContinuation.needed` from that device, cut since
  the ring came, and state `paused` with a reason that §1 does not list: since nothing moves a session by itself
  (modes.md §1), that is every reply cut there. One that the owner picked another machine for, or stopped, rings nothing.

## 4. What devices and pages report

Fields: stream.md §5, §6, §8.3.

- **`viewer.screen`** (page): the session the page shows (none while a document covers the chat on a phone), whether the
  page is visible, and how long ago it was touched. Sent after every `welcome`, at once when `sessionId` or `visible`
  changes, and after a touch at most once per `viewerScreenIntervalMs`, the last touch of that time at its end. It
  carries the age of the touch, so that a late message does not make an old touch look like a new one. A touch is a
  tap, a key, a turn of the wheel, or the page coming to the front. A scroll is none: a chat scrolls by itself while
  text arrives. The router keeps it with the socket, writes no row for it, and counts it while the socket was seen
  within `offlineAfterMs`. A message that shows another session or no visible page also ends the one before it: its
  touch was the last one there.
- **`presence.owner`** (laptop): whether somebody used the computer within `notifyTouchedMs`: its keyboard or mouse, or
  the keyboard of the terminal that has the session open, which also works over SSH and in WSL 2. The daemon looks
  every `ownerCheckIntervalMs` while a session is open in a terminal there, and at once when a terminal asks for a
  lease or a hook reports what can ring. It sends a change, and `true` again after a `welcome`. The router takes
  `false` after a `hello` or `presence.sleeping` and while the device is offline. A computer that cannot tell sends
  nothing, which counts as nobody there. After `false` the router takes the last use to be `notifyTouchedMs` and
  `ownerCheckIntervalMs` ago, since the daemon can notice it that late.
- **`session.state` `terminalAsk`** (laptop): `permission`, `question` or `plan` waits in the terminal and can be
  answered only there. `SessionSummary` passes it on, so that a page says where to answer. A permission the router can
  answer has its `permission.requested` and no `terminalAsk`.
- **`turn.started` `scheduled`** (laptop): a schedule or a loop of the agent started the reply, not the owner.

## 5. What a push says

`PushMessage` is the whole text that leaves the router, in the form a browser can show by itself (W3C Push API,
"declarative push message"): `{ "web_push": 8030, "notification": { "title", "body", "navigate", "tag", "renotify":
true } }`. The schema is closed and `body` takes only the sentences below, so a test of it covers privacy too.
**Never** a command, a file name, a path, a question's text, a reply, a session's title or an error message: anyone
near a phone reads its lock screen.

| Field | Value |
|---|---|
| `title` | `<project> on <machine>`; `<machine>` when several sessions fell asleep, or several projects wait for one cause; for `device` the name of the computer or the server; for a test `Lunafold`. The project is the session's (state.md §17.4), by its name; a worktree of Claude Code (in `.claude/worktrees`) goes by its repository, or by the folder above. A session in no project but the linked folder goes by the last part of the folder it was started in, or by the space's name at its root |
| `body` | one of the sentences below |
| `navigate` | `LUNAFOLD_ORIGIN` with `/#/s/<sessionId>`; `/#/` for a request or several sessions, and for a new computer, whose card lies over every page; `/approve#atr_…` for a computer that asks for an approval; `/#/machines?connect=1` for a server that asks: the page with its word and the question |
| `tag` | the first 32 characters of base64url(SHA-256(the session's id, or the ring's key without one)): a newer ring of a session takes the place of the older one, where the system does that |

Names are cut at `pushNameMaxChars`, without control, bidi and zero-width characters. `<Agent>` is the
`pickerName` of its profile (agent-profiles.md §2) or of its row in the list (§11 there), such as `GitHub Copilot`, else
the kind with a capital letter: at most four words of letters and digits. An agent of a person's own file goes by its
kind, never by the name in that file. `<time>` is `1 h 25 min`, `2 h` or `7 min`.

| Kind | `body` |
|---|---|
| `permission` | `<Agent> asks before it runs a command.` (tool kind `execute`); `… before it changes a file.` (`edit`, `delete`, `move`); `… before it opens a web page.` (`fetch`); else `<Agent> asks for your permission.` |
| `plan` | `<Agent> asks about its plan.` |
| `question` | `<Agent> asks you a question.` |
| `sign_in` | `<Agent> needs you to sign in.` |
| `trust` | `<Agent> waits until you trust this folder.`; where a server asks for a project's values too (values.md §5.6) `<Agent> waits for your yes.` |
| `failed` | `<Agent> could not go on.` |
| `finished` | `<Agent> finished after <time>.`; `<Agent> stopped after <time>.` |
| `job_ended` | `A program ended after <time>.`; `A program failed after <time>.` |
| `asleep` | `The computer fell asleep in the middle of a reply.` (`… of 3 replies.`); after an expired lease `The computer cannot be reached. A reply waits there.` (`The server …`, `3 replies wait there.`) |
| `device` | `This computer asks for your approval.`; `This server asks for your approval.` Never the server's word: it is compared in the app |
| test | `Notifications work on this device.` |

There is no Allow in a notification: a tap opens the app, where an answer has its checks (auth.md §4.4).

## 6. Sending

- **Key.** The router makes one P-256 key pair at the first `GET /v1/push` and keeps it in its Durable Object. The
  browser subscribes with the public key. Recovery (auth.md §6) deletes the key and every address.
- **Address.** A browser's push subscription: endpoint, `p256dh`, `auth`. Whoever has it can write to that browser, so
  it is never logged and never in an answer. It goes with its `DELETE`, a `404` or `410` of the push service, a logout
  or revocation of the web session that sent it last, the deletion of that session's passkey, a recovery, and after
  `pushAddressIdleDays` in which the browser did not open Lunafold. It stays when the sign-in only expires (auth.md
  §5). So a new address raises `security_event`: it can outlive the sign-in that added it.
- **Turning another browser off** (`DELETE` with `off=1`) deletes its address and keeps its id in `removed`. That browser
  finds itself there at its next opening, turns itself off and deletes the id. Without that it would take the missing
  address for one that died, and subscribe again. An id that no browser comes for goes after `pushAddressIdleDays`.
- **Where to.** `https`, the default port, no credentials, at most `pushEndpointMaxChars`, and one of these hosts
  (`PUSH_HOSTS`), checked when an address comes in and before each request: any name under `push.apple.com` or
  `notify.windows.com`, and exactly `fcm.googleapis.com` and `updates.push.services.mozilla.com`. Another host → `422
  invalid_request {field: "endpoint"}`. The router follows no redirect.
- **Request.** `POST` to the endpoint, encrypted for that browser (RFC 8291, `aes128gcm`, a new key pair and salt each
  time), padded with zeros to `pushPadBytes` so that its length tells nothing (a longer message goes without). Headers,
  and no others: `Content-Type: application/octet-stream`, `Content-Encoding: aes128gcm`, `TTL`, `Urgency` (`high` for
  `waits`, `normal` for `finished`), `Topic` (= `tag`; the push service can read it) and `Authorization: vapid
  t=<token>, k=<public key>` (RFC 8292). The token names the service (`aud`) and the project's public address (`sub`),
  never the deployment. It lives `pushTokenTtlS` and is used again until `pushTokenRenewBeforeS` before its end.
- **`TTL`** is how long the owner can still act on the ring, at most `pushTtlS`: the rest of `awaitingInputMaxS` for an
  open request, of the request's own time for `device`.
- **Answers.** `2xx`: done. `404`, `410`: the address is deleted. `429`, `406` (Microsoft's word for too many), `5xx`,
  no answer within `pushTimeoutMs`: again after each of `pushRetryDelaysMs`, or after `Retry-After` when that is longer,
  until the ring closes or its `TTL` has passed. Any other: the address is marked `refused` and gets nothing until its
  browser sends it again. A test push that works takes the mark away too.
- **One alarm.** Rings and their next time are rows, written before a request goes out: after a crash a push can come
  twice, and none is lost. The router sets no timer for them; the earliest time joins the Durable Object's one alarm,
  so the object hibernates in between. One run sends at most `pushSendsPerRun` requests, the next one the rest. The
  router's cleanup runs in the same alarm, and no ring waits for it (state.md §7.4).

## 7. Routes

For a web session only (auth.md §12), with the `Origin` and `Lunafold-Request` rules of auth.md §8. No step-up: whoever
has the web session sees more than a push says.

| Route | Request | Response |
|---|---|---|
| `GET /v1/push` | | `PushStatus` `{ "publicKey", "waits": bool, "finished": bool, "addresses": [PushAddress], "removed": [pushId], "last": { "at", "path": string\|null }\|null, "open": [path] }` |
| `PATCH /v1/push` | `UpdatePushRequest` `{ "waits"?, "finished"? }`, one at least | `PushStatus` |
| `POST /v1/push/addresses` | `AddPushAddressRequest` `{ "endpoint", "keys": { "p256dh", "auth" } }` | `PushAddress` `{ "pushId": "psh_…", "userAgent", "seenAt", "refused"?: true }`; the endpoint is the key: sent again it updates the address |
| `DELETE /v1/push/addresses/{pushId}` | `?off=1` to turn another browser off (§6) | `204` |
| `POST /v1/push/test` | `PushTestRequest` `{ "pushId" }` | `PushTestResponse` `{ "result": "sent"\|"gone"\|"refused"\|"unreachable" }`, sent at once, with no delay and no second try |

- `last` is the newest ring that went out, also when no browser had an address: when it rang, and the path to show for it
  (`navigate` without the origin). The path is null once its key closed, or once the owner saw it: what only tells (§2)
  was seen when a page that shows its session is touched again, or leaves it, after a touch since it came. Coming to the
  front is not enough: that can be the tap on this very notification.
- `open` has the paths of all rings that went out and are neither closed, nor seen, nor past their `TTL`.
- At most `pushAddressesMax` addresses, with the ids of `removed`: one more takes the place of the one seen the longest
  ago. `seenAt` is written at most once per `pushSeenIntervalMs`. `addresses` begins with the oldest.
- A new address answers `201`, one that is sent again `200`. An unknown `pushId` is `404 not_found`. A key that is no
  P-256 point, or no 16 bytes, is `422 invalid_request` with the field `p256dh` or `auth`.

## 8. The page

- **Turning it on** needs one tap on each browser: the tap asks for the permission and subscribes, `userVisibleOnly`,
  with the key read before. On an iPhone or iPad this works only in the Home Screen app: in a tab the page shows that
  step instead, and on no other system.
- **Settings** has the state of this browser with "Send a test" and "Turn off", the two switches, and the other browsers
  with "Remove". The switches and the list show as soon as any browser has an address: a lost phone is removed from a
  computer that does not ring itself. A test that found the address `gone` or `refused` is sent once more, to the new
  one.
- **Every opening and return to the front** clears the notifications this browser shows. A browser that is on sends its
  address again. It subscribes anew, and deletes its old address, when the key changed, the address is `refused`, or
  `addresses` does not list it any more. A browser that finds itself in `removed` turns itself off instead.
- **Signing out** ends the browser's subscription as well: a sign-in that has expired cannot delete its address.
- **The app on an iPhone's or iPad's Home Screen shows what rang**, since a tap can bring it to the front on its old
  page (DECISIONS.md D-368). When `last.at` is later than the time the page went to the back and `last.path` is not
  null, the page goes there. It stays when `open` has the page it is on (the tap can have meant that one), when something
  is typed, when a tap or a link has led to another page since, and on an approval. Everywhere else a tap finds its page,
  and the page never moves by itself.
- **A phone that does not ring yet** says so once, when `last` is not null: "This iPhone does not ring yet", with the
  one step that is missing. Not after "Turn off" there, not while both switches are off, and not in an iPhone's tab while
  `addresses` has an iPhone.
- **The service worker** shows a push in browsers that do not show it by themselves, and always shows something, since
  Safari takes the permission back otherwise. It leaves a push alone that comes with a ready-made notification
  (`PushEvent.notification`): that browser shows it. A tap brings an open window to the front or opens one, on a path
  of this origin only.

## 9. Tests

No test calls a real push service. `LOCAL_PUSH_URL` (config.md §4) sends every request to a fake one on `127.0.0.1`
with the real endpoint in the header `Lunafold-Push-To`; the host rule of §6 still holds. The fake one has the
browsers' private keys: it checks the token, decrypts, and checks each message against `PushMessage`. A session full of
marks (its title, folder, command, file, question, reply, error) must leave none of them in any byte that goes out.
