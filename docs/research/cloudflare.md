# Cloudflare platform (Workers, Durable Objects, R2, assets, WebAuthn, Wrangler, tests, Hono 5, Containers): research (retrieved 2026-12-16)

Scope: the platform facts the Lunafold router (Worker + Durable Object `Control`, static-asset PWA, WebDAV endpoint) and
storage (R2 binding, S3-compatible fallback) depend on, plus setup automation, testing, Hono 5 and Cloudflare Containers.

Method: Cloudflare docs read as their markdown twins (`<page>/index.md`) and the changelog RSS on 2026-12-16; npm registry
metadata (`npm view`) and package tarballs read as data (nothing executed); GitHub files read at named tags or commits.
Bracketed tags such as [WL] point to the Sources table at the end. "Inference" marks conclusions that no source states
directly; "Unverified" marks what could not be checked today.

Versions checked today (npm): wrangler 4.175.0 (published 2026-12-16, engines `node >=22.19.0`), miniflare 5.20261210.1,
workerd 1.20261210.1, @cloudflare/vitest-pool-workers 0.23.0 (deprecated), @cloudflare/vitest-plugin 1.12.1, vitest 5.1.2,
@simplewebauthn/server 14.2.1, @simplewebauthn/browser 14.2.0, hono 5.0.3 (dist-tag `latest-4` = 4.13.27),
@hono/cloudflare-workers 1.0.1, aws4fetch 1.0.20, cf (new Cloudflare CLI) 1.1.0 [NPM].

## Answers

### 1. Workers and Durable Objects limits

#### 1.1 Workers: Free vs Paid [WL] [WP]

| Limit | Workers Free | Workers Paid |
| --- | --- | --- |
| Requests | 100,000/day, reset 00:00 UTC; over → error 1027 (route can fail open or closed) | no limit; 10 M/month included, +$0.30/M |
| CPU time per HTTP request | 10 ms | default 30 s, configurable to 5 min (`limits.cpu_ms` ≤ 300,000); 30 M CPU-ms/month included, +$0.02/M CPU-ms |
| Memory | 128 MB per isolate (JS heap + Wasm) | 128 MB |
| Subrequests per invocation | 50 | 10,000 default, configurable up to 10 M (`limits.subrequests`) |
| Subrequests to internal services (R2, KV, D1 …) | 1,000 | equals the configured limit (default 10,000) |
| Connections waiting for response headers | 6 | 6 |
| Env vars + secrets per Worker | 64 (5 KB each) | 128 (5 KB each) |
| Worker size | 64 MiB uncompressed (no compressed-size limit) | 64 MiB |
| Startup (global scope) | 1 s | 1 s |
| Static asset files per version / file size | 20,000 / 25 MiB | 100,000 / 25 MiB |
| Price | $0 | $5/month minimum (includes Durable Objects usage allotments) |

- Request and response: URL 16 KB; request headers 128 KB; response headers 128 KB; response body: no enforced limit (CDN
  cache object limit 512 MB on Free/Pro/Business) [WL].
- Request body limit depends on the zone's Cloudflare plan, not the Workers plan: Free 100 MB, Pro 100 MB, Business
  200 MB, Enterprise up to 5 GB self-serve; over → 413 [WL]. "Your `workers.dev` subdomain is treated as a Free website"
  [WDEV] → Inference: 100 MB for `*.workers.dev`.
- CPU: waiting on fetch/R2/KV does not count; "each isolate has some built-in flexibility … if your Worker starts hitting
  the limit consistently, its execution will be terminated" → error 1102 [WL]. Limits in config are not enforced in local
  dev [WCFG].
- Duration: HTTP requests have no wall-clock limit while the client is connected; `ctx.waitUntil()` extends up to 30 s
  after the response; on Workers runtime updates, existing requests and WebSockets get up to 20 minutes, then are
  disconnected [WL].
- Do R2 and Durable Object binding calls count as subrequests? "A subrequest is any request a Worker makes using the
  Fetch API or to Cloudflare services like R2, KV, or D1" → R2 binding calls count, against the internal-services limit
  (1,000 Free; default 10,000 Paid) [WL]. Durable Object stub calls are not named (Unverified; treat as counted).
  R2 `list/get/put/delete/head` also count toward the 6 connections "waiting for headers"; a 7th is queued [WL].
- WebSockets [WWS] [WP]: received message ≤ 32 MiB (33,554,432 bytes), larger → close 1009; no documented connection-duration
  cap, but runtime updates disconnect after the ≤ 20 min grace; the Upgrade counts as one request, "WebSocket messages
  routed through a Worker do not count as requests". Close codes 1000–4999 except 1004/1005/1006/1015; a reason longer
  than 123 UTF-8 bytes throws `SyntaxError` from compatibility date 2026-03-03; the runtime auto-replies to Close frames
  from 2026-04-07; Worker-side binary frames arrive as `Blob` from 2026-03-17 (`websocket_standard_binary_type`), which
  does not affect the Durable Object hibernation handler (still `ArrayBuffer`) [CL-BLOB].
- Spending limits (with email alerts) exist for Workers and Durable Objects since 2026-11-13 [CL-SPEND].

#### 1.2 Durable Objects

Availability: on Workers Free and Paid; Free supports only SQLite-backed classes [DOL] [DOP]. Since 2026-07-09 accounts
without an existing key-value-backed namespace can create only SQLite-backed namespaces [CL-KV].

Limits of SQLite-backed objects [DOL]:
- Classes per account 100 (Free) / 500 (Paid). Storage per account 5 GB total (Free) / unlimited (Paid). Storage per
  object: the table says 10 GB; the FAQ on the same page says "10 GB on Workers Paid, or 1 GB on the Free plan"; over the
  limit writes fail with `database or disk is full: SQLITE_FULL` while reads and deletes still work.
- KV-API key + value ≤ 8 MB; max string, BLOB or row 8 MB; 100 columns per table; SQL statement ≤ 100 KB; ≤ 100 bound
  parameters per query; ≤ 32 arguments per SQL function; `LIKE`/`GLOB` pattern ≤ 50 bytes.
- WebSocket received message ≤ 32 MiB. Simultaneous outgoing connections 6. Outbound HTTP request body from a DO to an
  external service ≤ 100 MiB by default.
- CPU per request: 30 s default, configurable to 5 min via `limits.cpu_ms`; "each incoming HTTP request or WebSocket
  message resets the remaining available CPU time to 30 seconds". The FAQ also says DOs "have the same per invocation CPU
  limits as any Workers do" (Free = 10 ms) → the Free-plan DO CPU limit is ambiguous (Unverified).
- Soft limit about 1,000 requests/s per object; excess queues then fails as "overloaded". Wall time: alarm handler 15 min;
  HTTP/RPC unlimited while the caller stays connected.

SQL API [DOSQL]: `ctx.storage.sql.exec(query, ...bindings)` → `SqlStorageCursor` (`toArray()`, `one()` (throws unless
exactly one row), `raw()`, `next()`, `columnNames`, `rowsRead`, `rowsWritten`); `ctx.storage.sql.databaseSize`;
`exec` cannot run `BEGIN TRANSACTION` or `SAVEPOINT`: use `ctx.storage.transactionSync(cb)` (synchronous callback) or
`ctx.storage.transaction(async cb)`; consume cursors before the next `await`; FTS5 is available; the KV API (synchronous
`ctx.storage.kv.get/put/delete/list` and the async `get/put/delete/list`) is stored in a hidden `__cf_kv` table;
point-in-time recovery `getCurrentBookmark()`, `getBookmarkForTime(ts)`, `onNextSessionRestoreBookmark(bookmark)` covers
30 days and is not available in local development.

Alarms [DOA]: one alarm per object; `setAlarm(ms)` overrides any existing one; `getAlarm()`, `deleteAlarm()`; handler
`alarm(alarmInfo?: { retryCount: number, isRetry: boolean })`; at-least-once; on a thrown error retried with exponential
backoff starting at 2 s, up to 6 retries (only for the latest `setAlarm`); only one `alarm()` runs at a time; check
`getAlarm()` before calling `setAlarm()` in the constructor; each `setAlarm()` is billed as one row written [DOP];
`deleteAll()` also deletes the alarm since 2026-02-24 [CL-2026].

WebSocket Hibernation API [DOST] [DOWS]:
- `ctx.acceptWebSocket(ws, tags?)`: ≤ 10 tags per socket, each ≤ 256 characters; ≤ 32,768 WebSockets per object.
  `ctx.getWebSockets(tag?)`, `ctx.getTags(ws)`.
- `ws.serializeAttachment(value)` (structured clone, ≤ 16,384 bytes; lost when either side closes) and
  `ws.deserializeAttachment()`.
- `ctx.setWebSocketAutoResponse(new WebSocketRequestResponsePair(request, response))`: exact-match strings, each ≤ 2,048
  characters; answered without waking the object and without duration charges; `ctx.getWebSocketAutoResponse()`,
  `ctx.getWebSocketAutoResponseTimestamp(ws)` (last auto-response `Date` per socket).
- `ctx.setHibernatableWebSocketEventTimeout(ms)` (≤ 604,800,000) / `getHibernatableWebSocketEventTimeout()`.
- Handlers: `webSocketMessage(ws, message: string | ArrayBuffer)`, `webSocketClose(ws, code, reason, wasClean)`,
  `webSocketError(ws, error)`. Protocol ping frames get automatic pongs and do not wake the object. Outgoing WebSockets
  never hibernate.
- Hibernation needs: no `setTimeout`/`setInterval`, no unfinished I/O or `waitUntil` promise, no standard `ws.accept()`,
  no in-flight request; then the object hibernates after 10 s idle; a non-hibernatable idle object is evicted after
  70–140 s [DOLC]. Pending I/O keeps an object alive up to 15 min per operation (default from compatibility date
  2026-10-01) [DOLC] [CL-IO].
- Code updates: default strategy since 2026-10-30 is `deferred` with `max_delay` 300 s (0–86,400); `immediate` resets
  at once; set via `durable_objects.code_update_strategy` or `wrangler deploy --durable-objects-code-update-mode`;
  hibernated WebSockets stay connected when the object adopts new code; forced updates, resets and runtime restarts
  terminate WebSockets, so clients must reconnect [DOCU] [CL-DEFER] [CL-RTU].

Concurrency, input and output gates [DOR] [DOST]: input gates block new events while synchronous JS runs and during
storage operations; awaiting non-storage I/O (`fetch()`, R2) lets other requests interleave; output gates hold outgoing
messages until pending writes are durable; writes with no `await` between them are coalesced into one atomic implicit
transaction; SQL calls are synchronous, so they are atomic without `blockConcurrencyWhile()`. `blockConcurrencyWhile(cb)`
blocks all events, has a 30 s timeout and resets the object if it throws; use it in the constructor for schema migrations.
Automatic retries (2026-11-05): the runtime retries Worker/DO → DO `fetch()` and RPC calls that fail with a retryable error
before reaching the object, up to 4 retries, none starting later than 10 s after the call; not for `ReadableStream`
request bodies; a method never runs twice unless marked `retryable()` from `cloudflare:durable-objects`; per stub
`getByName(name, { retry: { maxRetries: 0–10, timeoutMs: 500–60,000 } })`; needs Wrangler ≥ 4.158.0 [DORT] [CL-RETRY].

Pricing [DOP]:

| | Free | Paid |
| --- | --- | --- |
| Requests (HTTP, RPC sessions, WebSocket messages, alarms) | 100,000/day | 1 M/month, +$0.15/M |
| Duration | 13,000 GB-s/day | 400,000 GB-s/month, +$12.50/M GB-s |
| SQLite rows read | 5 M/day | 25 B/month, +$0.001/M |
| SQLite rows written | 100,000/day | 50 M/month, +$1.00/M |
| SQL stored data | 5 GB total | 5 GB-month, +$0.20/GB-month |

Notes: incoming WebSocket messages are billed 20:1 (billing only; outgoing messages and protocol pings are free);
auto-responses incur no duration; duration is billed at 128 MB per active object; deletes and KV-API calls count as rows;
on Free, exceeding any limit can make operations fail until 00:00 UTC; SQLite storage billing started January 2026 [DOP].
Rows-read/written rules "match D1 pricing" [DOP], and D1 says each write that touches an indexed column writes one extra
row per index [D1P]. Inference: one Control object that never hibernates uses 24 h × 3,600 s × 0.128 GB ≈ 11,059 GB-s/day
(85 % of the Free daily duration).

### 2. R2

Binding API [R2API]:
- `head(key)` → `R2Object | null`.
- `get(key, { onlyIf?, range?, ssecKey? })` → `R2ObjectBody`, `R2Object` with `body` undefined when a precondition
  fails, or `null`. `range`: `{ offset, length? }`, `{ offset?, length }`, `{ suffix }`, or a `Headers` object (R2 parses
  `Range`; one range only; missing, malformed or multiple ranges → full object; unsatisfiable → error whose message ends
  `(10039)`).
- `put(key, value: ReadableStream | ArrayBuffer | ArrayBufferView | string | null | Blob, options?)` → `R2Object`, or
  `null` when `onlyIf` fails. A `ReadableStream` must have a known length (request body with `Content-Length`, or a
  `FixedLengthStream`); otherwise `TypeError: Provided readable stream must have a known length …`, which includes chunked
  request bodies and `TransformStream` readables. Options: `onlyIf` (`R2Conditional | Headers`), `httpMetadata`
  (`contentType`, `contentLanguage`, `contentDisposition`, `contentEncoding`, `cacheControl`, `cacheExpiry`),
  `customMetadata` (`Record<string, string>`), exactly one of `md5 | sha1 | sha256 | sha384 | sha512` (`ArrayBuffer` or hex
  string) "to check the received object's integrity", `storageClass` (`'Standard' | 'InfrequentAccess'`), `ssecKey`.
  A checksum mismatch is error 10037 `BadDigest` (400) [R2ERR] → R2 does verify. Supplied checksums come back in
  `checksums`; MD5 is always present for non-multipart objects.
- `R2Conditional`: `etagMatches`, `etagDoesNotMatch`, `uploadedBefore`, `uploadedAfter`; or a `Headers` object with any
  conditional header except `If-Range`. Since 2023-06-16 the bindings accept multiple, weak or wildcard etags [R2RN] →
  `onlyIf: new Headers({ "If-None-Match": "*" })` is a create-only write (same semantics as the S3 API [R2COND]).
- `delete(key | key[])`: up to 1,000 keys per call; strongly consistent.
- `list({ limit (default and max 1,000), prefix, cursor, delimiter, include: ["httpMetadata", "customMetadata"] })` →
  `{ objects, truncated, cursor?, delimitedPrefixes }`; may return fewer than `limit` → loop on `truncated`; `include` is
  honored only with compatibility date ≥ 2022-08-04.
- `R2Object`: `key`, `version` (random id of one upload, not object versioning), `size`, `etag`, `httpEtag` (quoted),
  `uploaded`, `httpMetadata`, `customMetadata`, `range`, `checksums`, `storageClass`, `ssecKeyMd5`, `writeHttpMetadata()`.
- Multipart: `createMultipartUpload(key, { httpMetadata, customMetadata, storageClass, ssecKey })` → `R2MultipartUpload`
  `{ key, uploadId, uploadPart(partNumber, value, options?), abort(), complete(parts: R2UploadedPart[]) }`;
  `resumeMultipartUpload(key, uploadId)` does no validation and the binding has no list-parts call, so the caller keeps
  each `{ partNumber, etag }`; `uploadPart` options carry no checksum (`R2MultipartOptions` = metadata, storage class,
  SSE-C) → no store-side digest per part through the binding. Parts: ≥ 5 MiB except the last, ≤ 5 GiB, ≤ 10,000 parts,
  all except the last the same size; incomplete uploads are aborted after 7 days by a default bucket lifecycle rule
  [R2MP] [R2LC].

Limits [R2L]: key ≤ 1,024 bytes; metadata ≤ 8,192 bytes; object ≤ 4.995 TiB; single upload ≤ 4.995 GiB ("If you have a
Worker, its inbound request size is constrained by Workers request limits"); ≤ 10,000 parts; 1 concurrent write per second
per key (429 `TooManyRequests`, error 10058 [R2ERR]); 50 bucket-management operations/s per bucket; default bandwidth
100 Gbps upload and 100 Gbps download per account (since 2026-12-01; throttles, may 429 new requests); 1,000,000 buckets
by default (first 100,000 included); R2 REST (management) API 1,200 requests per 5 minutes.

Consistency [R2CON]: read-after-write, metadata update, delete and list are strongly consistent globally; token and
permission changes are eventually consistent (up to a minute).

Versioning: R2 does not support bucket object versioning today: the S3 compatibility table marks `GetBucketVersioning`
and `PutBucketVersioning` unsupported [R2S3]; the R2 release notes (latest entry 2026-04-27) [R2RN] and the 2026 changelog
[CL-2026] announce none. Related features: bucket locks (prefix rules, retention by Age in seconds, by date, or
Indefinite; locked objects cannot be deleted or overwritten, error 10069) [R2LOCK] [R2ERR].

Lifecycle [R2LC] [WCMD-R2]: rules per prefix: expire after N days or on a date, transition to Infrequent Access, abort
incomplete multipart uploads after N days; ≤ 1,000 rules; deletion typically within 24 h of expiry; default rule aborts
multipart uploads 7 days after initiation. CLI: `wrangler r2 bucket lifecycle add <BUCKET> [NAME] [PREFIX]
--expire-days | --expire-date | --ia-transition-days | --ia-transition-date | --abort-multipart-days`, `… lifecycle set
<BUCKET> --file <json>`.

S3-compatible credentials [R2TOK] [R2TMP]: "You must purchase R2 before you can generate an API token." R2 token
permissions: Admin Read & Write, Admin Read only, Object Read & Write, Object Read only (object permissions can be limited
to buckets). From the Create Token API response: Access Key ID = the token's `id`; Secret Access Key = SHA-256 of the
token `value`. Permission groups: "Workers R2 Storage Write/Read" (account) and "Workers R2 Storage Bucket Item
Write/Read" (resource `com.cloudflare.edge.r2.bucket.<ACCOUNT_ID>_<JURISDICTION>_<BUCKET_NAME>`). Short-lived scoped
temporary credentials (scope or actions, prefixes/objects, `ttlSeconds`) can be derived from a parent token. Endpoint
`https://<ACCOUNT_ID>.r2.cloudflarestorage.com`, region `auto` [R2A4F].

aws4fetch [R2A4F] [PKG-A4F]: Cloudflare documents `aws4fetch` for Workers (uses `fetch` + SubtleCrypto, no Node.js
dependencies). API: `new AwsClient({ accessKeyId, secretAccessKey, sessionToken?, service, region, cache?, retries?,
initRetryMs? })`, `client.fetch(...)` / `client.sign(..., { aws: { signQuery?, allHeaders?, singleEncode?,
appendSessionToken? } })`. For `service: "s3"` header-signed requests it sets `X-Amz-Content-Sha256: UNSIGNED-PAYLOAD`
unless the caller sets that header, so bodies (streams included) are not hashed in the Worker (aws4fetch 1.0.20
`dist/aws4fetch.esm.mjs` L102, L208). Object keys must be percent-encoded per path segment (a raw `+` causes
`SignatureDoesNotMatch`). Last published 2024-08-28.

Pricing and free tier [R2P] [CL-R2PRICE]: Standard storage $0.015/GB-month, rising to $0.0185 for pay-as-you-go
subscriptions started on or after 2027-01-01 (existing subscriptions from 2027-03-15); Infrequent Access $0.01/GB-month
(30-day minimum, retrieval $0.01/GB); Class A $4.50/M (IA $9.00/M); Class B $0.36/M (IA $0.90/M); egress free. Free tier
per month (Standard only): 10 GB-month, 1 M Class A, 10 M Class B. Class A = `ListBuckets`, `PutBucket`, `ListObjects`,
`PutObject`, `CopyObject`, multipart create/upload/complete, `ListParts`, `ListMultipartUploads`, lifecycle/CORS puts;
Class B = `HeadBucket`, `HeadObject`, `GetObject`, …; free = `DeleteObject`, `DeleteBucket`, `AbortMultipartUpload`.

Account prerequisites [R2GS] [R2ERR] [R2CB]: "You need a Cloudflare account with an R2 subscription" added through the
dashboard checkout (Storage & databases > R2 > Overview); without it R2 calls fail with 10042 `NotEntitled` (403). Whether
the checkout needs a payment method is not stated (Unverified). Bucket names: 3–63 characters, `a-z`, `0-9`, `-`, not
starting or ending with `-`; an existing name gives 10073 `BucketConflict` (409); invalid → 10005.

### 3. Workers Static Assets

Configuration (`assets` key) [WCFG] [SA-BIND]:
`directory`; `binding` (e.g. `ASSETS`, only useful with `main`); `base_path` (default `/`, Wrangler ≥ 4.148.0 [CL-BASE]);
`run_worker_first: boolean | string[]` (default `false`; array of up to 100 patterns starting with `/` or `!/`, `*` glob,
negative patterns win, order irrelevant); `html_handling: "auto-trailing-slash" (default) | "force-trailing-slash" |
"drop-trailing-slash" | "none"`; `not_found_handling: "single-page-application" | "404-page" | "none" (default)`.
`.assetsignore` (gitignore syntax) in the assets directory excludes files. `env.ASSETS.fetch(request | URL | string)`
matches only the pathname (case-sensitive) and applies `html_handling` and `not_found_handling`.

Routing [SA-WS] [SA-SPA]: by default a request that matches an asset is served without the Worker; otherwise the Worker's
`fetch` runs (a missing asset is not an automatic 404). With `not_found_handling: "single-page-application"` and a
compatibility date ≥ 2025-04-01 (`assets_navigation_prefers_asset_serving`), navigation requests (`Sec-Fetch-Mode:
navigate`) that match no asset get `/index.html` with 200 without invoking the Worker (so a browser navigation to an API
URL returns HTML); non-navigation requests (fetch/XHR, Go clients, WebDAV apps) reach the Worker. Using `run_worker_first`
as an array "disables the automatic `Sec-Fetch-Mode: navigate` detection" and gives explicit control; the SPA fallback is
kept for everything else.

Headers [SA-HDR] [WL]: a `_headers` file in the assets directory sets headers on asset responses only ("not applied to
responses generated by your Worker code"); ≤ 100 rules, ≤ 2,000 characters per line; `_redirects` ≤ 2,000 static + 100
dynamic. Defaults on assets: `Content-Type`, revalidating `Cache-Control`, `ETag`.

Billing and other limits [SA-BILL] [WP]: asset requests are free and unlimited; requests matching `run_worker_first`
always invoke the Worker and, on Free after the daily limit, get 429 instead of falling back to assets; asset responses
ignore `Range` (200 with the full file); 20,000 (Free) / 100,000 (Paid) files per version (Wrangler ≥ 4.34.0), 25 MiB per
file. Assets can also be deployed without Wrangler through the Direct Upload API:
`POST /accounts/{account_id}/workers/scripts/{script_name}/assets-upload-session` with a manifest
`{ "/path": { hash (≤ 32 hex chars), size } }`, then `POST /accounts/{account_id}/workers/assets/upload?base64=true`
with the returned JWT (valid 1 h) [SA-DU].

### 4. WebAuthn on Workers

@simplewebauthn/server 14.2.1 (published 2026-12-15) [PKG-SWA]:
- Officially supported runtimes: "Node LTS 22.x and higher" and "Deno v2.4.x and higher" (README.md L8–9); Cloudflare
  Workers is not listed. `engines.node >=22.0.0` (irrelevant to a bundled Worker).
- Static analysis (code read, not executed): the ESM build gets WebCrypto from `globalThis.crypto`
  (`esm/helpers/iso/isoCrypto/getWebCrypto.js`); no `node:` or Node built-in imports in the package or in its dependency
  tree as resolved today (@peculiar/x509 2.2.0, @peculiar/asn1-* 2.11.1, asn1js 3.1.0, pvtsutils 1.3.6, tsyringe 4.10.0,
  reflect-metadata 0.2.2, @hexagon/base64 1.1.28, @levischuck/tiny-cbor 0.2.13, tslib, @peculiar/utils 2.0.3);
  `Buffer` appears only as a fallback behind `typeof btoa`/`atob` checks. Inference: `nodejs_compat` is not needed;
  not runtime-tested (Unverified).
- Workers WebCrypto supports ECDSA P-256/P-384/P-521, RSASSA-PKCS1-v1_5, Ed25519 (and legacy `NODE-ED25519`),
  ML-DSA-44/65/87, and the non-standard `crypto.subtle.timingSafeEqual(a, b)` [WCRYPTO].
- API (d.ts of 14.2.1): `generateRegistrationOptions({ rpName, rpID, userName, userID?: Uint8Array, challenge?,
  userDisplayName?, timeout? = 60000, attestationType? = 'none', excludeCredentials?: { id, transports? }[],
  authenticatorSelection? = { residentKey: 'preferred', userVerification: 'preferred' }, extensions?,
  supportedAlgorithmIDs?, preferredAuthenticatorType?: 'securityKey' | 'localDevice' | 'remoteDevice' })`. Default
  algorithms `[ES384 (-35), EdDSA (-8), ES256 (-7), RS256 (-257)]`, with ML-DSA-44 (-48) put first when
  `SubtleCrypto.supports('verify', 'ML-DSA-44')` exists and returns true (`esm/registration/generateRegistrationOptions.js`
  L13–15, L23–29; `esm/helpers/iso/isoCrypto/runtimeSupportsWebCryptoKeyAlg.js` L5–16).
  `verifyRegistrationResponse({ response, expectedChallenge: string | (c) => boolean | Promise<boolean>, expectedOrigin:
  string | string[], expectedRPID?, expectedType?, expectedTopOrigin?, requireUserPresence?, requireUserVerification?,
  supportedAlgorithmIDs?, attestationSafetyNetEnforceCTSCheck? })` → `{ verified, registrationInfo: { fmt, aaguid,
  credential: { id, publicKey, counter, transports? }, credentialType, attestationObject, userVerified,
  credentialDeviceType, credentialBackedUp, origin, rpID?, … } }`. `generateAuthenticationOptions({ rpID,
  allowCredentials?, challenge?, timeout?, userVerification?, extensions? })`. `verifyAuthenticationResponse({ response,
  expectedChallenge, expectedOrigin, expectedRPID, credential: { id, publicKey, counter, transports? }, expectedType?,
  expectedTopOrigin?, requireUserVerification?, advancedFIDOConfig? })` → `{ verified, authenticationInfo: { credentialID,
  newCounter, userVerified, credentialDeviceType, credentialBackedUp, origin, rpID } }`.
- @simplewebauthn/browser 14.2.0: `startRegistration({ optionsJSON, useAutoRegister? })`,
  `startAuthentication({ optionsJSON, useBrowserAutofill?, verifyBrowserAutofillInput? })` [PKG-SWA].

RP ID rules [WEBAUTHN] [PSL]: the RP ID defaults to the origin's effective domain and may be set to "a registrable domain
suffix of or … equal to" it; an effective domain that is not a valid domain (for example an IP address) is rejected;
anything else needs Related Origin Requests (`https://<rpId>/.well-known/webauthn` JSON listing `origins`, subject to a
client-defined label limit). `workers.dev` is on the Public Suffix List (private section) → for
`https://<worker>.<account-subdomain>.workers.dev` the valid RP IDs are `<worker>.<account-subdomain>.workers.dev` and
`<account-subdomain>.workers.dev`, never `workers.dev`. For a custom domain `lunafold.example.com`: that host or
`example.com`. Passkeys are bound to the RP ID: moving the router from workers.dev to a custom domain needs new passkeys
(or Related Origin Requests, which the client must support).

iOS home-screen web app: WebKit describes Home Screen web apps as opening "like any other app", installable more than
once to support "multiple accounts" [WK-PUSH], and with the same storage quota as in Safari [WK-STOR]. No primary source
found today on passkey support or limits inside a standalone Home Screen web app, or on whether its cookies are shared
with Safari (Unverified; WebKit's "multiple accounts" wording suggests per-install storage).

### 5. Wrangler 4.175.0 automation for a setup CLI

- Package [NPM] [PKG-WR]: `engines.node >=22.19.0`; bins `wrangler`, `wrangler2`, `cf-wrangler`; dependencies include
  workerd 1.20261210.1 (platform binary package @cloudflare/workerd-darwin-arm64 148 MB unpacked, linux-64 153 MB),
  esbuild 0.28.2, miniflare 5.20261210.1 (which depends on sharp 0.35.5) and the `cloudflare` SDK 5.2.0.
- Login [WCMD-G] [CL-DEVICE] [CL-SCOPES] [CL-KEYRING] [CL-PROFILES]: `wrangler login` (OAuth; callback server on
  `localhost:8976`; `--browser=false` prints the URL; `--callback-host`, `--callback-port`; `--scopes "<space separated>"`,
  `--scopes-list`; `--device` = RFC 8628 device grant with URL + user code, 5-minute expiry, no callback server, Wrangler
  ≥ 4.119.0; `--use-keyring` stores credentials AES-256-GCM-encrypted with the key in the OS keychain, otherwise a
  plaintext TOML file "typically `~/.config/.wrangler/config/default.toml`"; `CLOUDFLARE_AUTH_USE_KEYRING` overrides).
  Since 2026-08-22 the consent screen lets users deselect optional OAuth scopes; a command needing a declined scope fails
  until re-authorization. Named auth profiles (`wrangler auth create|activate`, `--profile`) exist;
  `CLOUDFLARE_API_TOKEN` takes precedence over profiles.
- `wrangler auth token [--json]` prints the current credential; with `--json`: `{ "type": "api_token" | "oauth",
  "token": … }` or `{ "type": "api_key", "key", "email" }`; OAuth tokens are refreshed automatically [WCMD-G].
- API-token alternative [WENV] [TPL]: set `CLOUDFLARE_API_TOKEN` (and `CLOUDFLARE_ACCOUNT_ID`). The "Edit Cloudflare
  Workers" template grants Zone: Workers Routes Write; Account: Workers Scripts Write, Workers KV Storage Write, Workers
  Tail Read, Workers R2 Storage Write, Account Settings Read; User: User Details Read, User Memberships Read. The OAuth
  scope descriptions name `workers_scripts:write` ("scripts, durable objects, subdomains, triggers, and tail data"),
  `workers:write`, `account:read`, `user:read`; which scope covers R2 is not documented (Unverified) (cli.js L31060–31140).
- `wrangler whoami [--account <id|name>] [--json]`: JSON = `{ loggedIn: true, authType, email, accounts,
  tokenPermissions }`; when not authenticated it exits non-zero with `{ loggedIn: false }` (cli.js L207614, L207933)
  [WCMD-G]. `accounts` are the API account objects the login can use (filtered by memberships; each has `id`, `name`)
  (cli.js L29662–29690).
- Choosing an account: `account_id` in the config or `CLOUDFLARE_ACCOUNT_ID`; with several accounts and neither set, a
  non-interactive run fails with "More than one account available but unable to select one in non-interactive mode" and
  a list of accounts (cli.js L29724, L29690–29697, L26019) [WCFG].
- `wrangler r2 bucket create <NAME> [--location <hint>] [--storage-class|-s] [--jurisdiction|-J] [--binding]
  [--update-config] [--use-remote]`; `wrangler r2 bucket list` [WCMD-R2].
- `wrangler deploy [SCRIPT]` flags include `--config`, `--name`, `--no-bundle`, `--assets <dir>`, `--compatibility-date`,
  `--dry-run`, `--outdir`, `--secrets-file <json|.env>` (secrets uploaded with the version; existing ones preserved),
  `--keep-vars`, `--strict` (refuses to override remote settings in non-interactive runs), `--tag`, `--message`, `--var`,
  `--define`, `--minify`, `--durable-objects-code-update-mode` [WCMD-W]. Config `no_bundle: true` uploads `main` as-is
  (`find_additional_modules` defaults to true) [WCFG]. Without a config file Wrangler ≥ 4.68.0 runs automatic project
  configuration [CL-AUTOCONF] → always pass `--config`. Size check: `wrangler deploy --outdir bundled/ --dry-run` [WL].
- Secrets [WCMD-W] [CL-SECRETS]: `wrangler secret put <KEY> [--name]` accepts piped stdin; `wrangler secret bulk [FILE]`
  takes JSON or `.env`, reads stdin when FILE is omitted, ≤ 100 secrets per command, `null` in JSON deletes (Wrangler
  ≥ 4.97.0); each `secret` command creates and deploys a new version. Config `secrets: { required: [...] }` (2026-03-24) makes
  deploy fail when a listed secret is missing and drives `wrangler types`.
- Durable Object class config [DOEX] [WCFG] [CL-EXPORTS]: new declarative `exports` (2026-07-04), e.g.
  `"exports": { "Control": { "type": "durable-object", "storage": "sqlite" } }`, with tombstone states `deleted`,
  `renamed` (+`renamed_to`), `transferred`, `expecting-transfer`; the legacy `migrations` array
  (`[{ "tag": "v1", "new_sqlite_classes": ["Control"] }]`) still works; a Worker uses one or the other; storage type is
  immutable (`storage_type_mismatch`).
- workers.dev URL [WDEV] [WCFG] [API-SUB] [API-SSUB]: `https://<worker-name>.<account-subdomain>.workers.dev`; Worker
  names used there ≤ 63 characters, alphanumerics and `-`, not starting or ending with `-`; `workers_dev` defaults to true
  when the config has no routes (a dashboard disable is undone by the next deploy unless `workers_dev: false`);
  `preview_urls` controls version/preview URLs. API: `GET /accounts/{account_id}/workers/subdomain` →
  `{ "result": { "subdomain": "…" } }` (accepted permissions include Workers Scripts Read/Write);
  `POST /accounts/{account_id}/workers/scripts/{script_name}/subdomain` `{ "enabled": true, "previews_enabled"?: bool }`
  is marked deprecated. Wrangler's deploy flow (cli.js L61303–61314, L61366–61400): `GET …/workers/subdomain`; on error
  10007 (no subdomain) it asks "Would you like to register a workers.dev subdomain now?" (non-interactive → no → error
  pointing to `https://dash.cloudflare.com/<account_id>/workers/onboarding`); registration checks
  `GET /accounts/{id}/workers/subdomains/{name}` (10031 = unavailable) and then `PUT /accounts/{id}/workers/subdomain`
  `{ "subdomain": "<name>" }`; automatic registration happens only when Wrangler detects an AI agent (cli.js L165650).
- Machine-readable output [WENV]: `WRANGLER_OUTPUT_FILE_PATH` (or `WRANGLER_OUTPUT_FILE_DIRECTORY`) makes Wrangler append
  ND-JSON; the deploy entry is `{ type: "deploy", version: 1, worker_name, worker_tag, version_id, targets, … }`
  (cli.js L10261, L71240).
- Programmatic APIs [WAPI] [USW] [TS]: `createTestHarness({ root?, workers: [{ configPath, env?, vars?, secrets?,
  bindingOverrides? } | { config }] })` → `listen()` (`{ url }`), `fetch()`, `getWorker(name?)` (`fetch`, `scheduled`,
  `getEnv`, `getExport`, `getDurableObjectStorage`, …), `update()`, `reset()` (storage recreated), `close()`; recommended
  for integration tests. `unstable_startWorker()` and `unstable_dev()` are deprecated. `getPlatformProxy()` gives Node.js
  proxies to local bindings (Node only). A separate `@cloudflare/test-server` (`createTestServer({ projectDir })`) exists.
- New `cf` CLI (npm `cf` 1.1.0, `cloudflare.config.ts`; engines `node ^22.23.0 || ^24.22.0 || ^26.12.0`); docs now show it
  first ("Use `cf` for new projects") but Wrangler projects keep working [CF-CLI] [NPM].

### 6. Testing

- `@cloudflare/vitest-pool-workers` 0.23.0 (2026-10-07) is deprecated on npm: "has been renamed to
  @cloudflare/vitest-plugin. This package will not receive future updates"; it pins wrangler 4.124.0 and miniflare
  5.20260815.0-alpha, peer vitest ^4.1.0. Successor `@cloudflare/vitest-plugin` 1.12.1 (2026-12-16): peer vitest
  `^4.1.0 || ^5.0.0`, miniflare 5.20261210.1 [NPM] [CL-VITEST]. Migration: package name, imports, tsconfig types
  `@cloudflare/vitest-plugin/types`; helpers come from the package root (no `/config` subpath); codemod
  `npx @cloudflare/codemods vitest:pool-workers-to-vitest-plugin`; outbound mocks via `@msw/cloudflare` [VT-MIG].
- Configuration [VT-CFG]:
  ```ts
  import { cloudflareTest } from "@cloudflare/vitest-plugin";
  import { defineConfig } from "vitest/config";
  export default defineConfig({
    plugins: [cloudflareTest({ wrangler: { configPath: "./wrangler.jsonc" } })], // or { config: true } for cloudflare.config.ts
  });
  ```
  Options: `config` | `wrangler` (mutually exclusive), `main`, `miniflare` (overrides; `compatibilityFlags`, bindings);
  `.dev.vars`/`.env` and `secrets.required` are loaded.
- Test APIs [VT-API] [CL-EVICT]: `env` and `exports` from `cloudflare:workers` (`exports.default.fetch()`; unlike the old
  `SELF`, `exports` does not serve Assets); `cloudflare:test`: `createExecutionContext()`, `waitOnExecutionContext()`,
  `runInDurableObject(stub, (instance, state) => …)`, `runDurableObjectAlarm(stub)`, `evictDurableObject(stub,
  { webSockets: "hibernate" | "close" })`, `evictAllDurableObjects()`, `abortAllDurableObjects()`,
  `listDurableObjectIds(namespace)`, `reset()`.
- Isolation [VT-ISO] [VT-KI]: storage is isolated per test file, shared within a file; `isolatedStorage` and
  `singleWorker` are removed (ignored); Durable Object WebSockets work with per-file isolation in the plugin; fake timers
  do not fire alarms (use `runDurableObjectAlarm`); consume every response/R2 body; dynamic `import()` inside handlers is
  not supported.
- Upstream example at tag `wrangler@4.175.0` (`fixtures/vitest-plugin-examples/durable-objects/test/websockets.test.ts`):
  `stub.fetch("https://example.com/…", { headers: { Upgrade: "websocket" } })`, `response.webSocket.accept()`, then
  send/receive and assert ordering [GH-VTEX].
- Local dev for an external Go client [WCMD-W] [LDATA] [LD]: `wrangler dev --local --ip 127.0.0.1 --port 8787
  --persist-to <dir> [--inspector-port <n>] [--show-interactive-dev-session=false]`; default address `localhost:8787`;
  default state directory `.wrangler/state` (KV, R2, D1, Durable Objects); `--persist-to` must be repeated on every run
  and on other local commands (`--local --persist-to`); Durable Objects cannot be seeded from the CLI; Miniflare/workerd
  "is not a hardened sandbox". `limits` are not enforced locally [WCFG]; PITR is unavailable locally [DOSQL]; Browser
  Integrity Check (section 9) does not exist locally (Inference). For a Docker client (litmus) the server must listen
  beyond loopback (`--ip 0.0.0.0`) and the container reaches the Mac at `host.docker.internal` (Docker Desktop behavior,
  not checked here).
- WebDAV conformance precedent: r2-webdav (a WebDAV server on Workers + R2, class 1 and 2) runs litmus `basic`,
  `copymove`, `props` and `locks` against `wrangler dev --local` in CI; the `http` suite is excluded because "local Workers
  runs still time out on the interim `Expect: 100-continue` response check" [R2WD].

### 7. Hono 5 on Workers

- hono 5.0.0 was released 2026-12-08 (package about half the size of v4); 5.0.3 published 2026-12-14; `engines.node
  >=22.12.0`; v4 line continues as `latest-4` = 4.13.27 [HONO-REL] [NPM].
- Breaking changes that matter here [HONO-MIG]: ESM only (TypeScript `moduleResolution` `bundler`, `node16` or
  `nodenext`); runtime adapters moved to separate packages (`hono/cloudflare-workers` → `@hono/cloudflare-workers` 1.0.1,
  peer `hono >=4.13.9 || ^5.0.0-0`; `upgradeWebSocket` is now imported from there; `hono/cloudflare-pages` removed);
  non-Error throws go to `onError` wrapped in an `Error` (`err.cause`); `c.req.query()` values are `string | undefined`;
  `c.req.json()` returns `unknown`; the request body is cached as one source; `c.json(undefined)` throws `TypeError`;
  wildcards are unified (a `*` at the end of a segment may match nothing; a segment that is only `*` matches one non-empty
  segment; `/files/*/:name?` unsupported); signed cookies now sign the cookie name (v4 cookies fail verification);
  `app.mount()` → `mount()` from `hono/mount`; `req.routePath`/`matchedRoutes` → `hono/route`; `timingSafeEqual()` in
  `hono/utils/buffer` takes strings only.
- Custom methods: `app.on(method | method[], path, ...handlers)` upper-cases any method name and registers it
  (`dist/hono-base.js` L46–54); the built-in method list is get/post/put/delete/options/patch/query (`dist/router.js`
  L4–12) → WebDAV verbs work through `app.on(["PROPFIND", "MKCOL", …], …)` or `app.all()` [PKG-HONO].
- WebSocket forwarding to a Durable Object needs no adapter: the Worker returns `stub.fetch(request)` and the object
  answers `101` with `webSocket: client` after `ctx.acceptWebSocket(server)` [DOHIB]. Hono's docs warn that
  header-modifying middleware (for example CORS) on WebSocket routes fails with immutable headers [HONO-WS]; Inference:
  the same applies to a 101 response returned from a Durable Object.

### 8. Cloudflare Containers (brief)

- Generally available since 2026-04-13 (with Sandboxes) [CL-CTGA]; Workers Paid plan only [CT-IDX] [CT-P].
- Instance types: lite (1/16 vCPU, 256 MiB, 2 GB disk), basic (1/4, 1 GiB, 4 GB), standard-1 (1/2, 4 GiB, 8 GB),
  standard-2 (1, 6 GiB, 12 GB), standard-3 (2, 8 GiB, 16 GB), standard-4 (4, 12 GiB, 20 GB); custom types; default
  per-instance maximum 4 vCPU / 12 GiB / 20 GB; image size ≤ instance disk; 50 GB image storage per account; env vars
  ≤ 16,000 bytes each and 640,000 total; outbound request bodies ≤ 100 MiB [CT-L].
- Pricing: billed per 10 ms while running; Paid includes 25 GiB-hours memory, 375 vCPU-minutes, 200 GB-hours disk per
  month, then $0.0000025/GiB-s, $0.000020/vCPU-s (active CPU only), $0.00000007/GB-s; egress $0.025/GB in North America
  and Europe (1 TB included), $0.05 Oceania/Korea/Taiwan, $0.04 elsewhere (500 GB included); plus Worker and Durable Object
  charges (each container has its own Durable Object) [CT-P].
- Disk is ephemeral (fresh image disk on each start); snapshots for the `durable_object` scheduling policy or FUSE to R2
  for persistence; cold starts "often in the 1-3 second range"; no guaranteed run time (host restarts) [CT-FAQ]. 2026
  additions: SSH, `exec()`, Docker Hub and Google Artifact Registry images, snapshots, inbound TCP (public beta) [CL-2026].

### 9. WebDAV on Workers (added for the owner's plan change: WebDAV endpoint in the router)

- HTTP methods: workerd's HTTP library (kj) lists COPY, LOCK, MKCOL, MOVE, PROPFIND, PROPPATCH, SEARCH, UNLOCK and ACL as
  known methods and parses any RFC 9110 token of ≤ 32 characters as `OTHER` (capnproto `c++/src/kj/compat/http.h`
  L50–89, L125–131) [KJ]; r2-webdav is a deployed-on-Workers WebDAV server advertising class 1 and 2 [R2WD]. No Cloudflare
  document states which methods the edge forwards to Workers (the docs search for WebDAV/PROPFIND returns nothing)
  (Unverified in production).
- Request bodies: PUT ≤ the request-body limit (Inference: 100 MB on workers.dev); R2 `put(request.body)` needs a
  `Content-Length`; chunked uploads must be buffered (128 MB isolate memory) or cut into uniform multipart parts
  (≥ 5 MiB) [R2API] [WL].
- Browser Integrity Check: every request to `*.workers.dev` is evaluated by BIC, which "cannot be turned off, either by
  the site owner or by Cloudflare support"; "automated clients that send some default library `User-Agent` headers (for
  example, the default Python `urllib` user agent) receive error 1010 before your Worker runs" and these blocks do not
  appear in Worker logs. Fixes: send a descriptive `User-Agent`, or serve on a custom domain in your own zone and skip BIC
  with a configuration or custom rule [WDEV] [E1010] [BIC]. Which user agents are blocked is not documented.
- Hashing and checksums available in the Worker: `crypto.subtle.digest()` and the streaming `crypto.DigestStream("SHA-256")`
  (a `WritableStream`; `await stream.digest`) [WCRYPTO]; `FixedLengthStream(length)` gives a stream a known length;
  `IdentityTransformStream` passes bytes through [WSTREAM].

## Implications for Lunafold (changes for docs/DESIGN.md and the contracts)

1. §0 and §14, test stack (contradicts DESIGN): replace `@cloudflare/vitest-pool-workers` 0.23.0 (deprecated, pinned to
   wrangler 4.124.0) with `@cloudflare/vitest-plugin` 1.12.1 + vitest 5.1.x (4.1.x also allowed); `cloudflareTest({
   wrangler: { configPath } })`; types `@cloudflare/vitest-plugin/types`. Hibernation, eviction and alarm tests use
   `evictDurableObject`, `runDurableObjectAlarm`, `runInDurableObject`.
2. §12, Node version (contradicts DESIGN "Node ≥ 20"): wrangler 4.175.0 needs Node ≥ 22.19.0 (hono 5 and vitest 5 need
   ≥ 22.12) → `lunafold` setup requires Node ≥ 22.19; check it first with a clear message. The owner's Node 22.22.1 is
   fine. Do not use the new `cf` CLI (needs Node ≥ 22.23 and a different config format). Depending on wrangler pulls about
   150 MB of workerd binaries on first `npx lunafold init`; acceptable, or spawn `npx --yes wrangler@4.175.0` lazily.
3. §12, setup steps the contract should spell out (C2):
   - Auth: `wrangler login` (add `--device` when no local browser callback is possible) or `CLOUDFLARE_API_TOKEN` with
     at least Account: Workers Scripts Write, Workers R2 Storage Write, Account Settings Read; User: User Details Read,
     User Memberships Read (the "Edit Cloudflare Workers" template is a superset). Tell users not to deselect scopes.
   - `wrangler whoami --json` → pick the account (ask when more than one); pass `CLOUDFLARE_ACCOUNT_ID` and write
     `account_id` into the generated config.
   - R2 entitlement is a manual step: a new account gets 10042 `NotEntitled` until the owner completes the R2 checkout at
     `https://dash.cloudflare.com/?to=/:account/r2/overview`; setup must detect this, open the link, wait, retry. Treat
     10073 `BucketConflict` as "exists" (confirm with `wrangler r2 bucket list`) so re-runs are idempotent.
   - workers.dev subdomain: new accounts may have none; non-interactive `wrangler deploy` then fails. Before deploying,
     `GET /accounts/{id}/workers/subdomain` with the token from `wrangler auth token --json`; on 10007 propose a name, check
     `GET …/workers/subdomains/{name}`, `PUT …/workers/subdomain`, or run the deploy interactively.
   - Deploy from a generated `wrangler.json`: `name`, `main` = prebuilt `worker.js`, `no_bundle: true`,
     `compatibility_date: "2026-12-10"` (the bundled workerd is 1.20261210.1; Wrangler's `DEFAULT_COMPAT_DATE` and
     `--latest` date are "2026-12-10", cli.js L14488, L165443),
     `account_id`, `r2_buckets`, `durable_objects.bindings`, `exports: { Control: { type: "durable-object", storage:
     "sqlite" } }` (or legacy `migrations` with `new_sqlite_classes`; pick one forever), `assets` (below),
     `workers_dev: true`, `preview_urls: false`, `secrets.required`. Run `wrangler deploy --config <file> --secrets-file
     <mode-600 temp JSON>`; on upgrades add `--durable-objects-code-update-mode immediate` (otherwise an active `Control`
     can run old code for up to 300 s). Read the URL from the `WRANGLER_OUTPUT_FILE_PATH` deploy entry (`targets`) or build
     `https://<name>.<subdomain>.workers.dev`. Later secret changes: `wrangler secret bulk` from stdin.
4. §11 and §9, passkeys: RP ID = the full router hostname (`<name>.<subdomain>.workers.dev`); `expectedOrigin =
   https://<host>`; store the RP ID in config; a later custom domain means re-registering passkeys (document it).
   Registration: `rpName "Lunafold"`, `userName "owner"`, `userID` = one random 32-byte id kept in the DO,
   `attestationType "none"`, `authenticatorSelection { residentKey: "required", userVerification: "required" }`,
   `supportedAlgorithmIDs [-8, -7, -257]` set explicitly (the default depends on runtime ML-DSA detection),
   `excludeCredentials` = existing passkeys, `timeout 120000`; verify with `requireUserVerification: true` and single-use
   challenges stored in the DO with a short TTL. Sign-in: `generateAuthenticationOptions({ rpID, userVerification:
   "required" })` with no `allowCredentials` (discoverable credentials), verify with the stored credential, persist
   `newCounter`. No `nodejs_compat`. B1's first test must run the four functions inside the vitest plugin (workerd),
   because support is inferred, not tested. The PWA must offer passkey sign-in inside the installed Home Screen app
   (do not assume the Safari session carries over).
5. §8, Free-plan budget (replace the VERIFY with numbers and design for them):
   - Heartbeats: use `setWebSocketAutoResponse` with a constant string pair (for example `{"v":1,"type":"ping"}` →
     `{"v":1,"type":"pong"}`) so a heartbeat does not wake the DO, costs no duration and writes no rows; derive presence
     from `getWebSocketAutoResponseTimestamp(ws)` in an alarm. The ping must be byte-identical (no `ts`, `id` or `seq`).
     Persist lease expiry on grant and coarse renewals, not on every heartbeat.
   - Rows written (100,000/day on Free, each index adds a row): store one commit-log row per commit (changes as JSON),
     keep secondary indexes few, batch index updates. A first sync of a folder with tens of thousands of files can
     exhaust the Free daily allowance; document "Workers Paid ($5/month) recommended above about 10,000 files" and make
     the router surface the DO error instead of failing silently.
   - Requests (100,000/day on Free for both the Worker and the DO): one upload request per small file does not scale;
     add a batched blob upload (many small blobs per request, each stored as its own object with `sha256`).
   - Reads per request (1,000 R2 calls per invocation on Free, 10,000 default on Paid): a single download or zip that
     needs more than 1,000 chunk reads (about 1 GiB at 1 MiB average chunks) fails on Free → cap with a clear error, use
     larger chunks for big files, and on Paid set `limits.subrequests`; prefetch at most about 4 chunks at once (6
     connections waiting for headers).
   - CPU (10 ms on Free): WebAuthn (native WebCrypto), JSON and stream pass-through are fine; no hashing, chunking or
     compression of large bodies in the Worker.
   - `run_worker_first` only for API, WebSocket and WebDAV paths; everything else stays free asset traffic.
6. §4, storage model: R2 `put` with `sha256` is verified by R2 (10037 `BadDigest`) as assumed. Remove "large blobs via
   multipart" for content blobs: with FastCDC max 4 MiB every blob is a single put (multipart parts carry no checksum in
   the binding and need ≥ 5 MiB uniform parts). Write blobs create-only with `onlyIf: new Headers({ "If-None-Match": "*" })`
   (null = already there); two devices uploading the same blob can hit 10058 (1 write/s per key) → treat as success
   after a `head()` shows the object. R2 has no bucket versioning, confirming application-level history. Optional safety
   net: an R2 bucket lock (Age ≥ GC grace, 7 days) on `blobs/` so a GC bug cannot delete young blobs. Note R2 Standard
   storage becomes $0.0185/GB-month for subscriptions started from 2027-01-01.
7. §9a, WebDAV (several contradictions with "PUT bodies stream straight to storage"):
   - Size cap: 100 MB per request on workers.dev and Free/Pro zones (Business 200 MB, Enterprise up to 5 GB); document.
   - Chunked PUTs (no `Content-Length`) cannot go straight to `put()`: buffer up to a cap or stream into uniform
     multipart parts.
   - Content addressing needs SHA-256 (and crc32 for zips) of the body, i.e. Worker CPU that the Free plan does not have.
     Decide in the contracts: either store a WebDAV or browser upload as one staged object and commit a file entry of a
     "whole-object" kind that a device later re-chunks and replaces, or hash with `crypto.DigestStream` in the Worker and
     state that WebDAV writes of large files need Workers Paid. The in-browser editor can hash in the browser.
   - BIC on workers.dev cannot be disabled and third-party WebDAV apps cannot change their `User-Agent` → smoke-test
     Documents, Solid Explorer, Finder, Windows and rclone against a deployed workers.dev router; fallback documented:
     custom domain plus a configuration rule that skips BIC for `/dav/*`.
   - Put `/dav` and `/dav/*` in `run_worker_first` and dispatch them before any header-changing middleware; serve
     `Range` GETs with `range: request.headers`.
   - litmus `http` (Expect: 100-continue) may time out under `wrangler dev`; run basic, copymove, props, locks locally and
     the full suite against a deployed Worker.
8. §8 and §6, every Go client (laptop daemon, cloud runner, E2E) sends a descriptive `User-Agent`, for example
   `lunafold/<version> (+https://github.com/hazemdawahi/lunafold)`; Go's default may trigger error 1010 on workers.dev,
   invisible in Worker logs.
9. §8, Worker framework: Hono 5 works on Workers but is 8 days old and changed adapters and wildcard rules. Recommended:
   a top-level `fetch` that sends `/v1/ws/*` upgrades straight to `env.CONTROL.getByName("control").fetch(request)` and
   `/dav` to the WebDAV handler, and Hono 5.0.3 (or 4.13.27 if B1 prefers) only for the JSON API. Do not use
   `upgradeWebSocket` (it terminates sockets in the Worker, which defeats DO hibernation). Static-asset config:
   `assets: { directory: "./web", binding: "ASSETS", not_found_handling: "single-page-application", run_worker_first:
   ["/v1/*", "/dav", "/dav/*"] }` (whether `/dav/*` also matches `/dav` is not documented, hence both), CSP and HSTS for
   the app shell in `_headers`, and the same security headers set in code on Worker responses.
10. §8, Durable Object details for the contracts: tags such as `kind:laptop|machine|view`, `device:<id>`, `session:<id>`
    (≤ 10 tags, ≤ 256 characters); attachment ≤ 16 KiB (keep subscriptions in SQL, not in the attachment); envelope
    messages < 1 MiB are far under the 32 MiB limit; DO resets and runtime updates drop sockets, so reconnect with
    `sinceSeq` replay stays mandatory; never wrap Fly API calls in `blockConcurrencyWhile` (30 s timeout) and re-check
    state after every `await fetch`; give commit RPCs idempotency keys and do not mark them `retryable()`; keep request
    bodies out of DO calls (streaming bodies are not retried).
11. §14, E2E: run the router with `wrangler dev --local --ip 127.0.0.1 --port 8787 --persist-to e2e/.state
    --show-interactive-dev-session=false` (`--ip 0.0.0.0` when litmus runs in Docker), or start it from Node with
    `createTestHarness()`; add a small post-deploy smoke test (BIC with the Go user agent, WebDAV verbs, Expect:
    100-continue, WebSocket upgrade) because local runs cannot show those.
12. §10 and later hosting: Containers are GA but Paid-only, with ephemeral disk (restore from R2 or snapshots), ≤ 4 vCPU /
    12 GiB / 20 GB by default and 1–3 s cold starts; keep them as a later `MachineProvider` that assumes a fresh disk.

## Open risks and unknowns

- Free-plan Durable Object CPU limit (10 ms like Workers, or the 30 s in the DO table) is ambiguous in the docs.
- Free-plan storage per Durable Object: 10 GB (table) vs 1 GB (FAQ) on the same page.
- Whether incoming WebSocket messages count 1:1 or 20:1 against the Free 100,000 DO requests/day is not stated (20:1 is
  stated for billing).
- Whether Durable Object stub calls count against the subrequest limits is not stated.
- The 100 MB request-body limit for `*.workers.dev` is inferred from "treated as a Free website".
- WebDAV verbs through Cloudflare's edge in production, `Expect: 100-continue` handling, and whether the static-asset
  layer ever answers non-GET methods on asset paths are undocumented; needs a deployed smoke test.
- Which user agents BIC blocks on workers.dev is undocumented; third-party WebDAV apps may be blocked.
- SimpleWebAuthn 14.2.1 under workerd was checked only by reading code (execution not allowed here).
- Passkeys inside an iOS Home Screen web app and cookie sharing with Safari: no primary source found.
- Which OAuth scope covers R2 for `wrangler login`, and what the R2 checkout requires (payment method), are undocumented.
- CPU accounting for native work (`DigestStream`, stream piping) is not documented.
- Hono 5.0.x is 8 days old; agents trained on v4 may write v4 imports (`hono/cloudflare-workers`).
- Docs pages and limits change often (several items above changed during 2026); re-check before launch.

## Sources

All Cloudflare pages were fetched on 2026-12-16 as `https://developers.cloudflare.com/<path>/index.md`.

| Tag | Source |
| --- | --- |
| WL | https://developers.cloudflare.com/workers/platform/limits/ |
| WP | https://developers.cloudflare.com/workers/platform/pricing/ |
| WWS | https://developers.cloudflare.com/workers/runtime-apis/websockets/ |
| WDEV | https://developers.cloudflare.com/workers/configuration/routing/workers-dev/ |
| WCRYPTO | https://developers.cloudflare.com/workers/runtime-apis/web-crypto/ |
| WSTREAM | https://developers.cloudflare.com/workers/runtime-apis/streams/transformstream/ |
| WCFG | https://developers.cloudflare.com/workers/wrangler/configuration/ |
| WENV | https://developers.cloudflare.com/workers/wrangler/system-environment-variables/ |
| WCMD-G | https://developers.cloudflare.com/workers/wrangler/commands/general/ |
| WCMD-W | https://developers.cloudflare.com/workers/wrangler/commands/workers/ |
| WCMD-R2 | https://developers.cloudflare.com/workers/wrangler/commands/r2/ |
| WAPI | https://developers.cloudflare.com/workers/wrangler/api/ |
| USW | https://developers.cloudflare.com/workers/testing/unstable_startworker/ |
| TS | https://developers.cloudflare.com/workers/testing/test-server/ |
| LD | https://developers.cloudflare.com/workers/local-development/ |
| LDATA | https://developers.cloudflare.com/workers/local-development/local-data/ |
| TPL | https://developers.cloudflare.com/fundamentals/api/reference/template/ |
| API-SUB | https://developers.cloudflare.com/api/resources/workers/subresources/subdomains/methods/get/ |
| API-SSUB | https://developers.cloudflare.com/api/resources/workers/subresources/scripts/subresources/subdomain/methods/create/ |
| SA-BIND | https://developers.cloudflare.com/workers/static-assets/binding/ |
| SA-SPA | https://developers.cloudflare.com/workers/static-assets/routing/single-page-application/ |
| SA-WS | https://developers.cloudflare.com/workers/static-assets/routing/worker-script/ |
| SA-HDR | https://developers.cloudflare.com/workers/static-assets/headers/ |
| SA-BILL | https://developers.cloudflare.com/workers/static-assets/billing-and-limitations/ |
| SA-DU | https://developers.cloudflare.com/workers/static-assets/direct-upload/ |
| DOL | https://developers.cloudflare.com/durable-objects/platform/limits/ |
| DOP | https://developers.cloudflare.com/durable-objects/platform/pricing/ |
| DOSQL | https://developers.cloudflare.com/durable-objects/api/sqlite-storage-api/ |
| DOST | https://developers.cloudflare.com/durable-objects/api/state/ |
| DOA | https://developers.cloudflare.com/durable-objects/api/alarms/ |
| DOWS | https://developers.cloudflare.com/durable-objects/best-practices/websockets/ |
| DOR | https://developers.cloudflare.com/durable-objects/best-practices/rules-of-durable-objects/ |
| DOLC | https://developers.cloudflare.com/durable-objects/concepts/durable-object-lifecycle/ |
| DOEX | https://developers.cloudflare.com/durable-objects/reference/durable-objects-migrations/ (class `exports`) |
| DOCU | https://developers.cloudflare.com/durable-objects/deployments/durable-objects-code-updates/ |
| DORT | https://developers.cloudflare.com/durable-objects/best-practices/automatic-retries/ |
| DOHIB | https://developers.cloudflare.com/durable-objects/examples/websocket-hibernation-server/ |
| D1P | https://developers.cloudflare.com/d1/platform/pricing/ |
| R2API | https://developers.cloudflare.com/r2/api/workers/workers-api-reference/ |
| R2L | https://developers.cloudflare.com/r2/platform/limits/ |
| R2P | https://developers.cloudflare.com/r2/pricing/ |
| R2MP | https://developers.cloudflare.com/r2/objects/multipart-objects/ and https://developers.cloudflare.com/r2/api/workers/workers-multipart-usage/ |
| R2LC | https://developers.cloudflare.com/r2/buckets/object-lifecycles/ |
| R2S3 | https://developers.cloudflare.com/r2/api/s3/api/ |
| R2COND | https://developers.cloudflare.com/r2/api/s3/conditional-operations/ |
| R2TOK | https://developers.cloudflare.com/r2/api/tokens/ |
| R2TMP | https://developers.cloudflare.com/r2/api/s3/temporary-credentials/ |
| R2A4F | https://developers.cloudflare.com/r2/examples/aws/aws4fetch/ |
| R2CON | https://developers.cloudflare.com/r2/reference/consistency/ |
| R2ERR | https://developers.cloudflare.com/r2/api/error-codes/ |
| R2RN | https://developers.cloudflare.com/r2/platform/release-notes/ |
| R2LOCK | https://developers.cloudflare.com/r2/buckets/bucket-locks/ |
| R2GS | https://developers.cloudflare.com/r2/get-started/ |
| R2CB | https://developers.cloudflare.com/r2/buckets/create-buckets/ |
| VT-CFG | https://developers.cloudflare.com/workers/testing/vitest-integration/configuration/ |
| VT-API | https://developers.cloudflare.com/workers/testing/vitest-integration/test-apis/ |
| VT-ISO | https://developers.cloudflare.com/workers/testing/vitest-integration/isolation-and-concurrency/ |
| VT-KI | https://developers.cloudflare.com/workers/testing/vitest-integration/known-issues/ |
| VT-MIG | https://developers.cloudflare.com/workers/testing/vitest-integration/migration-guides/migrate-to-vitest-plugin/ |
| CT-IDX | https://developers.cloudflare.com/containers/ |
| CT-L | https://developers.cloudflare.com/containers/platform/limits/ |
| CT-P | https://developers.cloudflare.com/containers/platform/pricing/ |
| CT-FAQ | https://developers.cloudflare.com/containers/faq/ |
| CF-CLI | https://developers.cloudflare.com/cf/ |
| BIC | https://developers.cloudflare.com/waf/tools/browser-integrity-check/ |
| E1010 | https://developers.cloudflare.com/support/troubleshooting/http-status-codes/cloudflare-1xxx-errors/error-1010/ |
| CL-2026 | https://developers.cloudflare.com/changelog/rss/index.xml (1,634 items; newest 2026-12-16) |
| CL-BLOB | https://developers.cloudflare.com/changelog/post/2026-04-21-websocket-standard-binary-type/ |
| CL-SPEND | https://developers.cloudflare.com/changelog/post/2026-11-13-spend-management/ |
| CL-KV | https://developers.cloudflare.com/changelog/post/2026-07-09-restrict-new-kv-backed-namespaces/ |
| CL-IO | https://developers.cloudflare.com/changelog/post/2026-10-01-pending-io-keep-alive/ |
| CL-DEFER | https://developers.cloudflare.com/changelog/post/2026-10-30-durable-objects-deferred-code-updates/ |
| CL-RTU | https://developers.cloudflare.com/changelog/post/2026-11-19-durable-objects-runtime-update-reliability/ |
| CL-RETRY | https://developers.cloudflare.com/changelog/post/2026-11-05-durable-objects-automatic-retries/ |
| CL-R2PRICE | https://developers.cloudflare.com/changelog/post/2026-12-08-r2-pricing-update/ |
| CL-BASE | https://developers.cloudflare.com/changelog/post/2026-11-11-static-assets-base-path/ |
| CL-DEVICE | https://developers.cloudflare.com/changelog/post/2026-08-04-wrangler-login-device-flow/ |
| CL-SCOPES | https://developers.cloudflare.com/changelog/post/2026-08-22-wrangler-mcp-optional-oauth-scopes/ |
| CL-KEYRING | https://developers.cloudflare.com/changelog/post/2026-06-03-wrangler-keyring-credential-storage/ |
| CL-PROFILES | https://developers.cloudflare.com/changelog/post/2026-07-02-wrangler-auth-profiles/ |
| CL-SECRETS | https://developers.cloudflare.com/changelog/post/2026-03-24-secrets-config-property/ |
| CL-EXPORTS | https://developers.cloudflare.com/changelog/post/2026-06-30-declarative-do-class-exports/ |
| CL-AUTOCONF | https://developers.cloudflare.com/changelog/post/2026-02-25-wrangler-autoconfig-ga/ |
| CL-VITEST | https://developers.cloudflare.com/changelog/post/2026-08-19-vitest-plugin/ |
| CL-EVICT | https://developers.cloudflare.com/changelog/post/2026-06-25-durable-object-eviction-test-helpers/ |
| CL-CTGA | https://developers.cloudflare.com/changelog/post/2026-04-13-containers-sandbox-ga/ |
| NPM | `npm view` on 2026-12-16: wrangler@4.175.0, miniflare@5.20261210.1, workerd@1.20261210.1, @cloudflare/workerd-darwin-arm64@1.20261210.1, @cloudflare/workerd-linux-64@1.20261210.1, @cloudflare/vitest-pool-workers@0.23.0, @cloudflare/vitest-plugin@1.12.1, vitest@5.1.2, hono@5.0.3, hono@4.13.27, @hono/cloudflare-workers@1.0.1, @simplewebauthn/server@14.2.1, @simplewebauthn/browser@14.2.0, aws4fetch@1.0.20, cf@1.1.0, sharp@0.35.5 |
| PKG-WR | wrangler@4.175.0 tarball: `package/package.json` (engines, dependencies); `package/wrangler-dist/cli.js` lines cited inline (L10261, L14488, L26019, L29662–29697, L29724, L31060–31140, L61303–61400, L71240, L165443, L165650, L207614, L207933) |
| PKG-SWA | @simplewebauthn/server@14.2.1 tarball: `README.md` L8–9; `esm/helpers/iso/isoCrypto/getWebCrypto.js`; `esm/registration/generateRegistrationOptions.js` L13–15, L23–29; `esm/helpers/iso/isoCrypto/runtimeSupportsWebCryptoKeyAlg.js` L5–16; `esm/**/*.d.ts`; dependency tarballs as listed in section 4; @simplewebauthn/browser@14.2.0 `esm/methods/start*.d.ts` |
| PKG-A4F | aws4fetch@1.0.20 tarball: `dist/aws4fetch.esm.mjs` L102, L208; `dist/main.d.ts` |
| PKG-HONO | hono@5.0.3 tarball: `dist/hono-base.js` L46–54; `dist/router.js` L4–12; `package.json` |
| HONO-MIG | https://github.com/honojs/hono/blob/v5.0.3/docs/MIGRATION.md (tag v5.0.3 = commit 2486a2d31bbe) |
| HONO-REL | https://github.com/honojs/hono/releases/tag/v5.0.0 (published 2026-12-08) |
| HONO-WS | https://github.com/honojs/website/blob/main/docs/helpers/websocket.md (commit 0b56c11da95c, 2026-12-11) |
| GH-VTEX | https://github.com/cloudflare/workers-sdk/tree/wrangler@4.175.0/fixtures/vitest-plugin-examples (tag commit d691b651a13f): `durable-objects/{vitest.config.ts, cloudflare.config.ts, src/index.ts, test/websockets.test.ts, test/alarm.test.ts}`, `kv-r2-caches/vitest.config.ts` |
| KJ | https://github.com/capnproto/capnproto/blob/v2/c%2B%2B/src/kj/compat/http.h (latest commit touching it b1bc8ea5c6fe, 2026-12-16) L50–89, L125–131 |
| R2WD | https://github.com/abersheeran/r2-webdav README.md (commit 5214e036edb3, 2026-12-04) |
| PSL | https://publicsuffix.org/list/public_suffix_list.dat (VERSION 2026-12-16_07-47-58_UTC, COMMIT 19e7f321a5e7) L12879–12881 |
| WEBAUTHN | https://www.w3.org/TR/webauthn-3/ (W3C Recommendation; §5.1.3, §5.11.1, RP ID definition) |
| WK-PUSH | https://webkit.org/blog/13878/web-push-for-web-apps-on-ios-and-ipados/ (2023-02-16) |
| WK-STOR | https://webkit.org/blog/14403/updates-to-storage-policy/ |
