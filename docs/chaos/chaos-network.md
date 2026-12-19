# Chaos: network (agent `chaos-network`)

Scope (docs/PLAN.md "Chaos test", agent 2): network drops, stream reconnects, expired tokens, machine fails to start.
Ports 19100-19199 (stack base 19100: router 19100, inspector 19101, provider 19102; fault proxies 19130-19132; the
proxy unit test 19150-19151; the can-it-fail stack, never at the same time as the unit test, base 19150: 19150-19182).
State directory `e2e/.chaos/nw` (can-it-fail runs: `e2e/.chaos/nw/m`). Scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/chaos-network/`.

Run: `cd e2e && LUNAFOLD_E2E_PORT_BASE=19100 LUNAFOLD_E2E_STATE_DIR=$PWD/.chaos/nw npx vitest run --config
vitest.chaos.config.ts chaos/network.test.ts` (one scenario: add `-t "setup: the phone|N3:"`; N8 and N9 use
`-t "setup: a session|N8:"`).

Status: done. N1-N9 pass (three full runs in a row); one product bug fixed (B1, A1 sync); one contract change (C1,
D-99). Harness changes (additive): `e2e/src/stack.ts` (`laptopRouterUrl`, `runnerRouterUrl`), `e2e/src/provider-server.ts`
(`refuseStart`, `crashNextStarts`), `e2e/src/viewer.ts` (`lastFrameAt`).

## Fault proxy: READY

`e2e/chaos/lib/proxy.ts` (`FaultProxy`, `startProxy`) is ready for the other chaos agents. Unit test
`e2e/chaos/lib/proxy.test.ts` (9 tests, passing). It forwards TCP on 127.0.0.1 without reading the bytes (TLS passes
through; clients keep verifying the router's certificate, whose SAN is `localhost`), and controls each direction (`up`
= client → router, `down` = router → client) of every connection:

- `setFlow(dir, {mode})` with `pass`, `drop` (bytes and FIN vanish), `stall` (bytes wait and flow in order once it
  passes again), `slow` (`bytesPerSecond`); scope: open links, future links, or a filter;
- `drop()`, `stall()`, `slow()`; `reset(filter?)` (RST to both ends); `halfOpen(filter?)` (both directions drop, and
  neither end hears of the other's FIN or RST); `setAccept("pass" | "refuse" | "hang")` for new connections;
  `partition()` (open links half-open, new ones hang) and `heal()`;
- `links()` / `openLinks()` (bytes, drops, last seen per direction, how each end closed) and `faults` (every action
  with the links it touched), to prove where a fault landed.

To put it between a device and the router: start it before the stack (`targetPort` = the router port, base+0), then
`startStack({ ..., laptopRouterUrl: proxy.httpsUrl() })` or `runnerRouterUrl` (additive options in `e2e/src/stack.ts`).
The phone: `new Viewer(proxy.httpsUrl(), s.router.origin, cookie, s.certs.caPem)`.

## Plan

Scenarios in `e2e/chaos/network.test.ts` (helpers in `e2e/chaos/lib/network-*.ts`), on the real binaries with the
fake ACP agent. Each waits for a proven point, injects the fault, asserts it landed there, and checks the invariants
after recovery (no lost or partial file, transcript once and in order on every side, one runner, convergence).

| # | Fault | Point | Expected (contract) | Invariants |
|---|---|---|---|---|
| N1 | laptop network off (test hook) for 5 s, shorter than `wsCloseGraceMs`/self-fence | a viewer prompt's turn runs on the laptop (`turn.started` from the laptop, its first file written, no `turn.ended`) | only delay: lease kept (modes.md §5.5), no handoff (handoff.md §9 row 4), events buffered then sent | no handoff, same epoch, no machine start; files on 3 sides; render map = laptop transcript, each event once |
| N2 | laptop network off (test hook) longer than `leaseTtlMs`, mode auto | as N1, the turn sleeping before a last write | self-fence ≤ `leaseTtlMs − selfFenceMarginMs` (modes.md §5.5); router expiry → `turn.ended {lease_lost}`, continuation `lease_expired`, machine takes over (handoff.md §4); laptop back: `welcome.leases` without it, stops driving (handoff.md §9); the session stays on the machine (D-129) until Switch to laptop, then the next prompt runs on the laptop (§6) | the cut turn's last write never happens anywhere (one runner); files converge; events once, in order |
| N3 | RST on the laptop's connections (proxy) | turn streaming on the laptop | reconnect with backoff (stream.md §4.3), lease confirmed in `welcome.leases`, turn continues; unacked events re-sent and deduped (§8.5) | as N1 |
| N4 | laptop's device socket half-open (proxy, no FIN/RST) | turn streaming on the laptop | daemon notices by its watchdog (`offlineAfterMs`, stream.md §3) or `ackTimeoutMs` (§4.1), reconnects before self-fence; lease kept | as N1; the old link saw no close |
| N5 | phone's viewer socket: reset, half-open (no pong for `offlineAfterMs`), stall; a prompt whose answer is cut | turn streaming, viewer mid-turn | re-subscribe with `sinceSeq` (stream.md §4.3, §8.8) replays the gap; the prompt retried with its `idempotencyKey` is one prompt (files-api.md §1) | viewer seqs contiguous, no duplicate, equal to the router's; one `turn.started` for the prompt |
| N6 | machine's connections reset (proxy) | turn running on the machine | as N3 on the machine | as N3 |
| N7 | laptop link drops mid-upload and mid-download (proxy) | a large file's bytes flowing up (resp. down) | transfer retried; no partial file is ever visible (state.md) | hashes equal on 3 sides; never a partial hash |
| N8 | machine fails to start: runner crashes while booting; provider refuses every start | provider got `POST /start`, no `hello` | retry after `machineStartRetryDelaysMs` (handoff.md §8, modes.md §8); after the last: machine `failed`, session `paused(machine_start_failed)`, `machine.lastError` shown; owner retry works | prompt kept and run once; no file lost |
| N9 | credentials: app password revoked mid-WebDAV; web session revoked mid-stream; device token rotated while connected; admin token rotated | the client is mid-use | WebDAV 401 at once (auth.md §7); viewer close `4401` (auth.md §5); old device token valid until the new one is used (auth.md §11); old admin token refused at once | nothing written lost, nothing partial; recovery through the contract's path without a restart |

## Scenarios and status

`e2e/chaos/network.test.ts`: 11 tests in two stacks (a setup + N1, N3, N4, N7, N5, N2, N6; a setup + N8, N9), real
binaries, the fake ACP agent. Every scenario passes (see "Runs and timings"). The checks after recovery are shared
(`e2e/chaos/lib/network-checks.ts`): router seqs contiguous; one turn open at a time (a `turn.started` while another
turn is open fails: two runners); every viewer prompt ran once; the render map equals the runner's transcript; the
phone's viewer got every seq once, in order, equal to the router's (`eventKey`, `contentHash`); files equal on every
side by hash.

| # | Fault, and where it is proven to land | After recovery (asserted) |
|---|---|---|
| N1 | test hook `/v1/test/network` off 5 s while a viewer turn runs on the laptop (`turn.started` from the laptop, its first file on the router); the turn's next file is written after the cut | same epoch, `end_turn` from the laptop, no `handoff`, no `POST /start`, lease kept; shared checks |
| N3 | `reset()`: RST on every open laptop link mid-stream (links touched > 0) | daemon `lastConnectedAt` ≥ the reset, same lease, `end_turn` from the laptop; shared checks |
| N4 | `halfOpen()`: links stay `drop`/`drop`, neither end sees a FIN or RST | the daemon reconnects ≥ 10 s later through a new link (whichever fires first: a request's `ackTimeoutMs`, close 4000, or the `offlineAfterMs` watchdog; 22-31 s seen), before the self-fence; same lease; no `duplicate_instance`; shared checks. Failed before B1 |
| N7 | upload: a 24 MB file, `up` slowed to 4 MB/s, RST once > 4 MB went up; download: 12 MB PUT by the phone, the laptop's `down` slowed to 1.5 MB/s, RST mid-download | the router never lists a partial version (polled); the laptop never holds a partial file (hash polled every 100 ms); hashes equal |
| N5 | the phone's viewer socket (own proxy): RST mid-turn; `down` stalled 5 s; half-open (no frame, not even a pong, for `offlineAfterMs`, then the page closes it); a prompt POST whose answer is held on its kept-alive connection, RST once the router started its turn | re-subscribe with the last contiguous seq: no gap, no duplicate; the stalled socket carries on (no new `welcome`); the retry with the same `idempotencyKey` gets the same `promptId`, one turn |
| N2 | test hook network off mid-turn (the turn sleeps 50 s before a last write), mode auto | router `turn.ended {deviceId: router, lease_lost}`, `handoff` laptop→cloud continued, continuation turn on the machine; the laptop's last write never happens (checked 55 s after the cut); back online it holds no lease of that epoch; the session stays on the machine (`canSwitchToLaptop`, D-129); after Switch to laptop the next prompt runs on the laptop (handoff.md §6); shared checks on 3 sides |
| N6 | `reset()` of every machine link mid-stream (mode cloud) | an event the machine made after the reset reaches the router (events go only over the socket), through a new link; same lease, `end_turn` from the machine; no handoff; shared checks |
| N8 | (a) the first runner exits 1 before `hello`; (b) the provider answers `503 provider_error` (retryable) to every `POST /start` | (a) 2 starts, the prompt runs once on the machine, the phone saw `machine_crashed`; (b) after 1 + 3 starts the machine is `failed` with `provider_error`, the session `paused(machine_start_failed)` with `queueLength` 1, nothing ran; after the fix `POST /v1/sessions/{id}/retry` runs it once |
| N9 | app password deleted mid-PUT (2 MB at 256 KB/s, the password holding a LOCK); web logout mid-stream; device token rotated while connected; admin token rotated | the PUT is 201 with the whole file or absent; then 401; the laptop's edit of the file locked by the revoked password lands; a new password works at once; viewer closed `4401`, signed in again it resumes from its cursor (every seq once across both sockets); the old device token works until the new one is used, then 401, and the daemon reloads after a reset and syncs; the old admin token is 401 at once, the new one works |

Test fixes on the way (not product bugs): N5's held answer has to be held on a connection that is already up (TLS needs
both directions; stalling `down` before the handshake held the request itself); N9 counted the new viewer's seqs from
1 instead of from its cursor, and assumed `notes/` existed (true only after N8); N6 waited for any new link with bytes
down, which the machine's HTTP traffic satisfies too (found by its can-it-fail check).

## Bugs found and fixed

### B1 (A1 `app/internal/sync`, also stops A2): an HTTP call to the router waits forever on a silent connection

- Found by N4 (laptop links half-open mid-turn). The daemon's socket noticed (renew `ackTimeoutMs`, then close `4000`,
  reconnect after 23 s) and the turn ran on, but the session's transcript events never reached the router, and the
  next prompt (N2) was never delivered: run `mxrx7cnl5bc9` held 25 events, none of the N4 turn's records.
- Root cause (goroutine dump of the daemon, run `mxrxd8xf41ba`): A2's loop (`agentstate.(*Sync).RunOnce` → `pull` →
  `readIndex` → `sync.(*HTTPStorage).Index`) sat in `net/http.(*persistConn).roundTrip` on a pooled keep-alive
  connection that had gone half-open, holding the agent-state mutex (`Registrations` waited on it, so did the event
  tailer). `HTTPStorage` documented "a client without an overall timeout (ctx bounds every call)", but its callers'
  contexts live as long as the daemon, so nothing bounded the call; the OS never ends a TCP connection whose peer
  still acknowledges (and a real black hole only after minutes of retransmissions or keepalive probes).
- Fix (`app/internal/sync/stall.go`, `storage.go` `attempt`): every attempt has a stall watch. An attempt that waits on
  the network for `offlineAfterMs` without progress (request body bytes taken by the transport, response headers, a
  response body read returning) is cancelled and retried like any network failure (`unavailable`, same body and
  idempotency key); a body read that stalls fails as `unavailable`. The caller's own time between body reads does not
  count, so slow consumers and large transfers are unaffected. It mirrors the socket rule of stream.md §3 (nothing from
  the router for `offlineAfterMs` = dead connection). Contract text: "Contract changes" C1.
- Tests (`app/internal/sync/stall_test.go`, fake clock): `TestStorageAbandonsASilentRequestAndRetries` (a router that
  takes the request and says nothing; nothing before the limit, retried after it, the retry answers),
  `TestStorageAbandonsASilentResponseBody` (a body that stops half-way fails `unavailable`; a pause of the caller between
  reads is not a stall), `TestStorageKeepsAProgressingResponse` (a body that comes slowly, each part just inside the
  limit, is read whole). With the cancel removed (mutation) the first two fail ("the call never returned: a silent
  connection holds it"). `go test -race ./internal/sync` passes. N4 and N2 pass with the fix.

## Can-it-fail checks

Product mechanisms are broken in a scratch copy of `app/` only (`mut/app` under the scratch directory; the repo and
the other agents' builds are untouched): each break is a switch read from a scratch file, the copy is built once and
run with `LUNAFOLD_E2E_BIN_DIR` on the can-it-fail stack (base 19150), one scenario at a time (`-t`). Router-side
mechanisms (N5's resume and idempotency, N8's start retries) cannot be broken that way: every stack snapshots
`router/src` from the repo, which other agents run too. Those checks break the client side of the test instead, and
say so. Every switch was turned off again; the repo builds never had them.

| # | Mechanism broken | Failure seen (the right one) |
|---|---|---|
| B1 | `stallWatch` cancel removed (unit) | `TestStorageAbandonsASilentRequestAndRetries`, `TestStorageAbandonsASilentResponseBody`: "the call never returned: a silent connection holds it" |
| N1 | a lease is self-fenced as soon as the socket drops (`CheckDeadlines` fences suspended leases) | "the turn ends on the laptop under the same lease": no `turn.ended` within 60 s (the fenced laptop stops driving the turn) |
| N3 | wsclient never reconnects after a drop | "the daemon reconnects through a new link": `connected: false`, `lastConnectedAt` before the reset |
| N4 | the `offlineAfterMs` watchdog and the `ackTimeoutMs` close both off | "the daemon notices without a FIN or RST and reconnects": after 45 s the daemon still reports `connected: true` on the dead link |
| N2 | the self-fence never fires | "the laptop fenced itself: its cut turn never made its last write": "the laptop ran the cut turn on" (`n2-late.md` written while the machine ran the session: two runners) |
| N6 | wsclient never reconnects (as N3) | first try passed: the break only set a 1 h backoff, which a wake left by the machine token rotation's `Reconnect()` cut short (the scratch copy predates another agent's drain of that wake in `wsclient/client.go`), and the step accepted any new link with bytes down, which HTTP gives too. Test fixed: it waits for an event the machine made after the reset (events go only over the socket). With the break blocking for good: "timed out ... waiting for an event the machine made after the reset reached the router" |
| N7 | downloads written straight to the final name (no temp file + rename) | "download: ... cut mid-download by an RST": "the laptop does not have the file yet" (a partial file sat at the final path when the RST landed) |
| N9 | the daemon never re-reads its token after a 401/4401 (`reloadToken`) | "device token rotated while connected ...": after 60 s `connected: false`, `lastError` `unauthorized` |
| N5 | client side (router-side): the viewer re-subscribes 2 seqs past its cursor | "reset: ... re-subscribes from its last contiguous seq": "seqs the viewer received twice: [1, 2, 3]" (a cursor past the head made the router replay from the start) |
| N5 | client side (router-side): the retry carries a fresh `idempotencyKey`, as a router ignoring the key would behave | "a prompt whose answer is cut ...": "the retry names the same prompt": a second `promptId` |
| N8 | client side (router-side): every start crashes (`crashNextStarts` = 1 + retries), so no retry can succeed | "crash while booting: ...": "timed out after 90000 ms waiting for the prompt runs on the machine" |

## Runs and timings

Full file, base 19100, `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1` (logs in the scratch directory):

| Run | Result | Duration |
|---|---|---|
| run 2-4 | failures that found B1 (N4, N7, N2); a racy check (N1 read the log before the tailer's records came); a wrong expectation (N2 expected `where: cloud` after the laptop came back; handoff.md §5 returns it at once) | - |
| run 5 | stack 1 only (setup, N1, N3, N4, N7, N2): pass | 184 s |
| run 6 | 9/11: N5 (held answer stalled the TLS handshake) and N9 (catch-up counted from seq 1): test bugs, fixed | 365 s |
| green 1 | 11/11 (before the N6 check was tightened) | 301 s |
| green 2, 3, 4 | 11/11 each, three in a row on the final file | 305 s, 308 s, 319 s |

The file takes about 5 minutes and cannot go much lower: its waits are contract timers the router has no test switch
for (N8's refusals ~75 s = `machineStartRetryDelaysMs` 5 + 15 + 45 s; N2 ~60 s = `leaseTtlMs`; N5's half-open ~33 s
= `offlineAfterMs`; N4 22-31 s = `ackTimeoutMs`/`offlineAfterMs`). Each describe block starts its own stack (~20 s).

Flakes: none in the green runs. Variance seen: N2 "the next prompt brings the session back to the laptop" took 5.8-24 s
(within its 60 s wait; cause not investigated).

Other suites: `e2e/chaos/lib/proxy.test.ts` 9/9; `go test -race ./internal/sync` ok, `gofmt -l`, `go vet` clean;
`npx tsc --noEmit` (e2e) clean. The e2e suite (`npm test`, base 19150, `e2e/.chaos/nw/m`, `lunafold` built from the
repo): 9 files and 34 tests pass, 1 file (2 tests) skipped (`demo-page`, opt-in `LUNAFOLD_E2E_PAGE=1`), 35 s. Its first
try could not build `lunafold` while another agent's change to `app/internal/runtime/events/sink.go` was half-done; it
passed once that change landed.

## Contract changes

C1 (bug B1). files-api.md §1 "Conventions", a new bullet after "Idempotency":

> - **Stalled requests (devices).** A device abandons an HTTP request to the router that waits on the network for
>   `offlineAfterMs` without progress (no request body bytes taken by the connection, no response headers, no response
>   body bytes while it waits for them) and retries it as a network failure (`unavailable`, the same body and
>   `idempotencyKey`, the `reconnect*` backoff). Time the device spends between its reads of a response body does not
>   count. A connection that goes silent without a FIN or an RST (a half-open path) would otherwise hold the request,
>   and whatever waits on it, for as long as the operating system keeps the socket; stream.md §3 applies the same limit
>   to device sockets.

DECISIONS.md:

> - **D-99 Stalled device HTTP requests.** Device requests to the router get a no-progress limit, not an overall
>   timeout: an overall timeout would cut large transfers (`maxFileBytes`), while an unbounded request let one
>   half-open keep-alive connection stop a laptop's agent-state loop (its index read held the loop's lock, so no
>   transcript event or registration went out and the next prompt was never delivered). The limit is `offlineAfterMs`,
>   the silence after which a device already treats its socket as dead (stream.md §3). Source: chaos-network B1.

## Not covered, and why

- Machine never ready, never enrolls, or slower than `machineStartTimeoutMs`: each attempt waits 90 s, so the pause
  comes after 4 × 90 s + 65 s of retry delays (~7 min); the router has no test switch for its timers (only unit tests
  override its clock), and the file would take about 12 minutes. N8 covers the retry and pause path those timeouts feed
  (crash, refusal), with the phone's reason.
- Machine lacks space (`insufficient_storage`, then `paused(space_too_large)`): A1 compares the space with the real
  free bytes of the data volume (`internal/sync/apply.go` `diskFree`, replaceable only in unit tests); a space larger
  than `machineSpaceMaxPercent` of this Mac's free disk is not practical. Needs a test-only switch (A1/A3, under
  `LUNAFOLD_TEST_HOOKS=1`, reported by `lunafold version --json`) that caps the free bytes; not added.
- Step-up expiring mid-action (`stepUpMaxAgeMs` 5 min), admin token expiry (`adminTokenTtlMs` 1 h), device token
  expiry (`tokenRotationOverlapMs` 7 days), web session expiry: router timers with no test switch. N9 drives the same
  fail-closed paths (401 / close `4401`) by revocation and rotation instead.
- A device token rotated or revoked while the laptop is offline: not run (time). N9 rotates it while connected.
- Drops mid-handoff (laptop or machine): no outside hook holds a handoff between its grant and the continuation, and it
  takes well under a second; not attempted.

## Check (agent `check-network`)

Independent check of the work above. Ports 19100-19199 (same layout), state directory `e2e/.chaos/nw`, scratch
`/private/tmp/claude-501/s/853416228596/scratchpad/chaos/check-network/`.

Status: done. The final file passed three runs in a row (runs 3-5, 12/12 each). One bug fixed (B2: the B1 fix kept a
dead HTTP/2 connection in use), with an amendment to C1/D-99. Weak tests strengthened: N1, N3, N5, N6, N9. Shared
dedupe check added, plus a new scenario N10 (the machine drops mid-handoff). Six scenarios broken again on purpose,
N5 and N8 in the router itself. Nothing of mine is left running on ports 19100-19199.

Plan:

1. B1 (`app/internal/sync` stall watch): root cause or symptom; its tests fail without it; other paths. Open point: the
   e2e router (workerd, `wrangler dev`) speaks HTTP/1.1 only (`curl --http2` gets 1.1), but a device's default client
   (`&http.Client{}` → `http.DefaultTransport`, `ForceAttemptHTTP2`) negotiates HTTP/2 with Cloudflare's edge. On
   HTTP/2 a cancelled stream does not close the connection (Go 1.27 `net/http/internal/http2/transport.go`: the
   reset stream only holds a concurrency slot until a PING ack), so the retry goes back onto the same dead connection.
   Check with a unit test on an HTTP/2 server behind a freezable proxy; fix at the root if it fails.
2. Tests: N1's lease check is vacuous (`?? turn.epoch`); N5's reset does not prove there was a gap to replay; the
   shared checks never look for an event stored twice under one `eventKey` (stream.md §8.5). Strengthen.
3. Can-it-fail on at least five scenarios, weakest first (N5 and N8 were only broken on the client side: add an
   additive harness switch to run a scratch copy of the router, then break the router's mechanism itself).
4. Missing scope: a machine link drop mid-handoff (handoff.md §7 `cloud → auto` with the laptop present behaves like §5:
   `lease.revoke {when: turn_end}` to the busy machine, a handoff begun and not complete while its turn runs).
5. Finish: three green runs of `chaos/network.test.ts` in a row, the suites of what changed.

All five plan items are done; the details follow.

### Findings per scenario

| # | Fault at the stated point? | Assertions | Change |
|---|---|---|---|
| N1 | yes: the hook cuts the network after the turn's first write, its last write comes after the cut | the lease check was vacuous (`?.epoch ?? turn.epoch` passes with no lease) | the daemon must list the lease at the turn's epoch, and the router keep that epoch and holder |
| N2 | yes; timing holds (self-fence ≤ cut + 45 s, the agent's sleep ends ≈ cut + 49 s, router expiry ≥ cut + 40 s) | sound | shared dedupe check |
| N3 | RST mid-stream, but no canonical event was in flight: with the router's dedupe removed (R3 below) N3 still passed, so "unacked events re-sent and deduped (§8.5)" was never exercised | | the router's acks to the laptop are held (`down` stalled on the open links) until the router stored an event the laptop sent after the stall, then RST: the laptop must re-send it and the router dedupe it |
| N4 | yes (no FIN/RST; reconnect ≥ 10 s later through a new link) | sound | none; B1 confirmed in e2e (below) |
| N5 | reset: nothing proved there was a gap to replay; half-open: the wait for `offlineAfterMs` of silence cannot fail (the harness viewer is not the page; the page's watchdog is router/web's and has its unit test, `router/web/test/viewer.test.ts` "drops a connection that has been silent for offlineAfterMs and reconnects"), so the e2e step covers the router's half (replay after the page reconnects) | | reset now waits until the router logged an event the phone missed and re-subscribes from exactly that cursor |
| N6 | the proof "an event the machine made after the reset" matched the prompt's transcript copy (`fake:echo n6 done` quotes "n6 done"): in a check run it was true 6 ms after the reset, before any new link existed | | matches only the agent's own message (`agentText`); same fix in N9's and N10's waits (N9's could end before the agent's records came, and its exact seq comparison would then flake) |
| N7, N8, N9 | yes | sound | N8: shared seq and dedupe checks |
| N10 (new) | the machine's links get an RST while its lease is `revoking` (handoff.md §7: `cloud → auto` with the laptop present behaves like §5, a `turn_end` revoke) and its turn still runs (no `turn.ended`, last write not made) | the turn ends once on the machine under its epoch; the return to the laptop comes at the turn end (handoff event less than `leaseIdleReleaseMs` after `turn.ended`, so not by the idle release); one runner; events once; files on three sides | new |

While writing N10: during a `turn_end` revoke the router reports the session `state: handoff` (router
`sessions.ts` `derive`: a lease that is not `active` makes a session that needs a runner `handoff`), not `running`.

### B1 checked; B2 (A1 `app/internal/sync`): the B1 fix left the dead connection in use on HTTP/2

- B1 holds: it is the root cause on HTTP/1.1. Its three unit tests fail with the stall watch's cancel removed (overlay
  build of `stall.go`: "the call never returned: a silent connection holds it" ×3), and N4 run on an app build without
  it fails for the right reason: "the same files on the laptop and the router" timed out, the router having nothing
  of the space (its sync calls sat on the half-open pooled connection). Callers: `do()` treats the stall as
  `unavailable` + `unknown` and retries with the same body and idempotency key; `decodeBody` and blob reads surface a
  body stall as `unavailable`; the watch only fires while a call waits on the network, so slow consumers are safe.
- Gap: the e2e router (workerd) speaks HTTP/1.1 only (`curl --http2` against it answers `1.1`), but in production a
  device's storage client is `&http.Client{}` (`HTTPClient` is nil unless `LUNAFOLD_TEST_CA_FILE`), i.e.
  `http.DefaultTransport` with `ForceAttemptHTTP2`, which negotiates HTTP/2 with Cloudflare's edge. On HTTP/2 a
  cancelled request does not close its connection: Go 1.27 `net/http/internal/http2/transport.go` sends RST_STREAM +
  PING and only counts the reset stream against the concurrency limit until a PING ack (`pendingResets`); no timer
  closes the connection (health checks are off by default). So after B1's cancel, every retry went back onto the same
  dead connection, each stalling `offlineAfterMs`, until the kernel gave up on the socket (minutes; never behind a
  path that still acks).
- Fix (`stall.go`, `storage.go` `attempt`): the attempt's request carries an `httptrace.ClientTrace` whose `GotConn`
  records the connection; when the watch abandons the attempt it also closes that connection, so the retry dials a
  new one (HTTP/1.1 closes it on cancel anyway). On HTTP/2 this also fails the other requests on that connection; they
  are retried like any network failure (same body and key), and a connection on which a request made no progress for
  `offlineAfterMs` is the device socket's definition of dead (stream.md §3).
- Test: `TestStorageDropsTheConnectionOfAStalledRequest` (HTTP/2 TLS server behind a freezable TCP proxy in the test:
  a first `Index` opens the HTTP/2 connection, the proxy then silences it without FIN or RST, a second `Index` must be
  abandoned and retried on a new connection; asserts both requests were HTTP/2 and that there were two connections).
  Without the close it fails ("the call never returned: a silent connection holds it"); with it, it passes.
  `go test -race -count=1 ./internal/sync/...` ok; the stall tests `-race -count=5` ok; `gofmt -l`, `go vet`,
  `GOOS=linux go vet ./internal/sync/` clean.

Contract change, amending C1 (files-api.md §1 "Stalled requests (devices)"), replace its first sentence with:

> A device abandons an HTTP request to the router that waits on the network for `offlineAfterMs` without progress (no
> request body bytes taken by the connection, no response headers, no response body bytes while it waits for them),
> closes the connection the request went out on (on HTTP/2 too, where cancelling a request leaves its connection
> open; other requests on it fail and are retried the same way), and retries it as a network failure (`unavailable`,
> the same body and `idempotencyKey`, the `reconnect*` backoff).

and add to D-99: "The connection is closed with the request: HTTP/1.1 does that for a cancelled request, but HTTP/2,
which devices negotiate with the router's edge, keeps it, and every retry would go back onto the dead connection
(chaos check B2)."

### Can-it-fail, redone by the check

App breaks are `go build -overlay` builds into the scratch directory (`binA`, `binB`; the repo untouched), run with
`LUNAFOLD_E2E_BIN_DIR`. Router breaks are scratch copies (`router-R1..R3`) run with the new harness switch
`LUNAFOLD_E2E_ROUTER_SRC` (`e2e/src/router.ts`, additive: the snapshot copies `router/src`, `contracts/ts/src` and
`providers/src` from that root instead of the repository). Base 19150, state directory `e2e/.chaos/nw/c`, one
scenario at a time (`-t`).

| # | Mechanism broken | Result |
|---|---|---|
| B1 | stall watch never cancels (unit, overlay `stall.go`) | the 3 stall tests fail: "the call never returned: a silent connection holds it" |
| B2 | stall watch cancels but keeps the connection (B1 as it was) | `TestStorageDropsTheConnectionOfAStalledRequest` fails the same way |
| N4 | B1 removed (`binA`) | "files and events converge …": timed out waiting for the same files on the laptop and the router (router: nothing; laptop: 4 files) |
| N5 | router replay skips the first missed event (R1, `control/sessions/events.ts` `since`: `sinceSeq + 1`) | "reset: …": timed out waiting for the viewer has every event. A real router-side break (the original check only broke the client) |
| N8 | router never retries a failed start (R2, `control/machine.ts` `startFailed`) | "crash while booting: …": timed out after 90000 ms waiting for the prompt runs on the machine |
| N3 | router dedupe off (R3, `events.ts` rule 1) | the original N3 passed (nothing was in flight); the new N3 fails: "events stored twice under one eventKey and contentHash" |
| N6 | (same R3 run) | exposed the weak proof: the step passed 6 ms after the reset, then "through a new link" failed; fixed (agent's message only) |
| N10 | the engine acks a `turn_end` revoke and forgets it (`binB`, overlay `runtime/engine/handlers.go`) | first try invalid (the in-flight wait expected `running`; fixed to the lease's `revoking`); then "turn end to return (ms): expected 30011 to be less than 30000": the idle release. 11 ms is no margin, so the bound is now `leaseIdleReleaseMs / 2` |

N1, N2, N7 and N9 were not broken again here (their original checks broke the mechanism in the app and failed at the
right step); six of the ten scenarios were.

### Still not covered

- The laptop's side of a drop mid-handoff (scope 1): a drop while the laptop releases (graceful sleep flush,
  handoff.md §3) or acquires (sync towards `resumeFrom`, §2.2 A2), and the machine dropping while it acquires
  (§9 row 2: grant sent, not acked or still syncing). N10 covers the machine dropping while it releases at turn end.
- Device token rotated or expired while offline, step-up expiring mid-action, a viewer session expiring mid-stream,
  admin token expiry (N9 covers revocation and rotation only); machine never ready, never enrolling, slower than
  `machineStartTimeoutMs`, or out of space: as listed above, they need router timer switches or an A1 free-space
  switch under `LUNAFOLD_TEST_HOOKS=1`.
- The page's half of a half-open viewer socket is covered only by router/web's unit test, not end to end.

### Runs (check)

Full file, `LUNAFOLD_E2E_REQUIRE_SCENARIOS=1`, logs in the scratch directory (`run*.log`, `cif-*.log`):

| Run | Result | Duration |
|---|---|---|
| run 0 (before the check's changes, base 19100) | 11/11 | 300 s |
| run 1, run 2 (intermediate files) | N10's in-flight wait wrong (`running` vs `handoff`); an intermediate N3 that held acks before its first RST raced its own "last write after the reset" check (restructured) | 300-310 s |
| run 3 (base 19100) and run 4 (base 19150), at the same time, final file | 12/12 each; N10 turn end → return 71 ms and 107 ms | 311 s, 308 s |
| run 5 (base 19100), final file | 12/12; N10 turn end → return 93 ms | 309 s |

Other suites: `go test -race -count=1 ./internal/sync/...` ok (35 s); the stall tests `-race -count=5` ok; `gofmt -l`,
`go vet ./internal/sync`, `GOOS=linux go vet ./internal/sync/` clean; `npx tsc --noEmit` (e2e) clean; the e2e suite
(`npm test`, base 19150, `e2e/.chaos/nw/m`): 9 files, 34 tests pass, 1 file (2 tests, `demo-page`) skipped.

Files changed by the check: `app/internal/sync/stall.go`, `storage.go`, `stall_test.go`; `e2e/chaos/network.test.ts`,
`e2e/chaos/lib/network-checks.ts`; `e2e/src/router.ts` (additive switch). The file now has 12 tests and takes about
5 minutes 10 s.

## 0.1.1: Switch to laptop (D-129)

In Auto a session the machine ran now stays on it when the laptop comes back, and `cloud → auto` moves nothing
(contracts/modes.md §4.1). Changed in `e2e/chaos/network.test.ts` (now 13 tests):

- N2: back online, the session stays on the machine (`canSwitchToLaptop`); the phone's Switch to laptop comes before
  the prompt that runs on the laptop.
- N10 is now N10a: after `cloud → auto` the session stays on the busy machine (lease `active`, no revoke); Switch to
  laptop when the reply ends sends the `turn_end` revoke, and the RST hits while it is pending. The reply ends once
  (`end_turn`) under its epoch, then the session moves: one `bring_back` handoff, `continued: false`, no continuation,
  83-100 ms after `turn.ended` (under `leaseIdleReleaseMs / 2`).
- N10b (new): Switch to laptop now on the busy machine, then an RST of every machine link at once. The reply is cut
  once, one `bring_back` handoff with `continued: true`, the laptop continues it; the cut reply's last write never
  happens; events once; files on three sides.
