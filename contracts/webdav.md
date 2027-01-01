# WebDAV endpoint and the `FilesService` interface

Implemented by: B3 (`router/src/webdav/**`, the protocol layer), B1 (implements `FilesService` over the DO index,
commits, locks and R2). B3 never touches the DO or R2 directly and tests against an in-memory fake of `FilesService`
(§12.4). Every WebDAV write is an ordinary commit (state.md §4): same CAS, history, conflict copies, locks and
mass-delete guard. Limits are config.md §9 names. Sources: docs/research/webdav-mobile.md, cloudflare.md §9.

## 1. Scope and authentication

- RFC 4918 class 1 and 2: OPTIONS, PROPFIND (Depth 0/1), PROPPATCH, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE, LOCK,
  UNLOCK. No class 3, no Microsoft extensions, no partial PUT, no Nextcloud chunking (COULD later).
- **Auth**: HTTP Basic with an app password (auth.md §7). Username: any non-empty string (shown as `lunafold`); password
  `lfp-…`. Missing/invalid → `401` with `WWW-Authenticate: Basic realm="Lunafold", charset="UTF-8"` (Finder first sends
  placeholder credentials and needs this 401 to prompt). Cookies are ignored under `/dav`; no CORS headers; device and
  admin tokens are not accepted here.
- The principal is the app password: its `spaces` restriction (`403 space_not_allowed`) and `readOnly` flag apply.
  Write methods are PUT, DELETE, MKCOL, COPY, MOVE, PROPPATCH, LOCK and UNLOCK: all answer `403 read_only` for a
  read-only app password (SEC-15). Failed attempts count per IP (auth.md §10).
- **HTTPS only** (SEC-23): the Worker answers every `http:` request under `/dav` with `403` and a text body, never a
  `401` challenge. If such a request carries a valid app password, the router revokes that app password and raises
  status warning `app_password_exposed`. Setup turns on "Always Use HTTPS" for a custom-domain zone and always shows
  the WebDAV URL with `https://`.
- App passwords never write protected paths (state.md §10.4): `403` with a text body. FilesService applies this to
  every entry a recursive DELETE, MOVE or COPY removes or creates (members of the source, the copies, and a replaced
  destination), not only to the request paths, and refuses COPY from a protected path. In a case-insensitive space the
  never-synced and protected lists compare folded (`isNeverSyncedIn`/`isProtectedIn` in `files-service.ts`, Go
  `contract.IsNeverSyncedIn`/`IsProtectedIn`): `.VSCODE/tasks.json` is protected like `.vscode/tasks.json`. B3's
  pre-checks may also refuse the request's own spelling (fail-closed); FilesService decides. LOCK on a protected or
  never-synced path → `403` (LOCK is a write method).
- Routing: the Worker dispatches `/dav` and `/dav/*` before any framework (`run_worker_first`, config.md §4).

## 2. URL layout

| URL | Resource |
|---|---|
| `/dav` and `/dav/` | read-only root collection; members = the spaces the principal may access, by `davName` |
| `/dav/<davName>/` | the space root (namespace `spc_…`); `davName` matched case-insensitively (Space.davName, files-api.md §6) |
| `/dav/<davName>/<path>` | entry `<path>` of that space (state.md §5) |

- Request URLs: percent-decode each segment as UTF-8 (invalid → `400`), normalize to NFC, collapse repeated `/`,
  reject `.`/`..` segments and names breaking state.md §5 (`400`). A trailing `/` on a file is ignored.
- `href`s in responses: absolute paths `/dav/<davName>/<segments>`, each segment percent-encoded (RFC 3986 unreserved
  characters kept), collections end with `/`.
- Writes at the root (`/dav/<name>` creation, DELETE of a space) → `403`.

## 3. OPTIONS and common headers

- `OPTIONS` on `/dav` or `/dav/*`, **without auth**: `200`, `DAV: 1, 2`, `MS-Author-Via: DAV`,
  `Allow: OPTIONS, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE, PROPFIND, PROPPATCH, LOCK, UNLOCK`, `Content-Length: 0`.
  Over `http:` OPTIONS also gets `403` (SEC-23 wins). Nothing outside `/dav` ever sends `DAV:`.
- A request whose `Origin` header is present and is not `LUNAFOLD_ORIGIN` → `403` with a text body.
- XML request bodies: ≤ `webdavXmlBodyMaxBytes` (`413`), `<!DOCTYPE`/`<!ENTITY` → `400`; parsed with a strict
  namespace-aware SAX parser (saxes or sax ≥ 1.8.1; not @xmldom/xmldom ≤ 0.9.11, not fast-xml-parser). Responses:
  `Content-Type: application/xml; charset=utf-8`.
- Every response carries `X-Content-Type-Options: nosniff`; GET responses also carry `Content-Security-Policy: sandbox`
  and `Content-Disposition: attachment` (RFC 4918 §20.8; DESIGN §16.6).

## 4. Properties

### 4.1 Live properties

| Property (`DAV:` unless noted) | Files | Collections | Value |
|---|---|---|---|
| `resourcetype` | empty | `<D:collection/>` | protected |
| `getcontentlength` | `size` | — | protected |
| `getcontenttype` | from the extension table (files-api.md §9.1) | `httpd/unix-directory` | protected |
| `getlastmodified` | RFC 1123 date of `mtimeMs` | same | protected |
| `getetag` | `Entry.etag` (strong, quoted) | — | protected |
| `creationdate` | ISO 8601 of `mtimeMs` (Lunafold does not track creation) | same | protected |
| `displayname` | last path segment | same (space: `Space.name`) | protected |
| `supportedlock` | exclusive and shared write | same | protected |
| `lockdiscovery` | active enforced locks covering the resource (`locktoken` only for the caller's own locks) | same | protected |
| `quota-used-bytes`, `quota-available-bytes` (RFC 4331) | — | `Space.totalBytes`, `webdavQuotaAvailableBytes` | only when asked by name or `propname`; never in `allprop` |

`allprop` returns the RFC 4918 live properties plus all dead properties. Unknown properties → `404` inside `propstat`.

### 4.2 Dead properties (PROPPATCH)

- Stored by `FilesService.props` per (namespace, path): `DeadProp` = `{ ns: string (namespace URI, "" = none), name:
  string, valueXml: string (raw inner XML, ≤ webdavDeadPropValueMaxBytes) }`; per resource ≤ `webdavDeadPropsMax`
  properties and ≤ `webdavDeadPropsTotalMaxBytes`; per space ≤ `webdavDeadPropsSpaceMaxBytes` (SEC-10). The web page
  shows dead properties and lock `owner` XML only as escaped text (SEC-18).
- PROPPATCH: `set`/`remove` in document order, all or nothing, reply `207`. Protected (live) properties →
  `403` with `<D:cannot-modify-protected-property/>`, the rest of the batch `424`. Over a limit → `507` for the offending
  property, `424` for the rest. Windows `Z:Win32*` properties (`urn:schemas-microsoft-com:`) are stored as dead
  properties; mapping `Win32LastModifiedTime` to `mtimeMs` is COULD.
- Dead properties move with MOVE, are copied by COPY, deleted with the resource, and are invisible to devices (they do
  not sync to disk).

## 5. PROPFIND, GET, HEAD

- PROPFIND Depth `0` and `1`; `infinity` or a missing Depth → `403` with `<D:error><D:propfind-finite-depth/></D:error>`.
  Empty body = `allprop`; `propname` supported. Depth 1 with more than `webdavPropfindMaxEntries` members → `403`
  (`too_many_entries`). Members come from `FilesService.list` (all pages). Lock-null resources (§7.3) appear as empty
  files. Symlink entries are left out of PROPFIND (IM-25); a request on a symlink path → `404`.
- GET/HEAD on a file: like files-api.md §9.1 (single `Range` → `206`, `If-Match`, `If-None-Match` → `304`, `ETag`,
  `Last-Modified`, `Accept-Ranges: bytes`). GET (not HEAD, which returns no content) records the implied base
  (`seen.record`, §6; IM-24). More chunks than `downloadMaxChunkReads` → `403` with a plain-text explanation. Lock-null
  resource → `200`, empty body.
- GET on a collection → `200` `text/plain; charset=utf-8`, one member name per line (no HTML).

## 6. PUT and the implied base version (DESIGN §16.3)

1. Target is a collection → `405`. Parent missing → `409`. `Content-Range` present → `400`.
2. Declared length = `Content-Length`, else `X-Expected-Entity-Length` (Finder), else unknown. Declared length >
   `caps.webdavPutMaxBytes` → `413` before reading the body.
3. `FilesService.ingest` (§8) stores the body as blobs and returns `{size, chunks, crc32, contentId}`; bodies larger than
   the cap abort with `413`.
4. **Base**, first match:
   1. `If-Match` → `{etag}` strict: mismatch → `412`, no conflict copy.
   2. `If-None-Match: *` → `{absent: true}`; exists → `412`.
   3. An `If` header submits a lock token of a lock held by this principal on this path → `{etag: lock.baseEtag}`
      (`{absent: true}` for a lock-null resource).
   4. An `If` header naming a **tombstoned** token of this principal on this path (§7.3) → `{etag: tombstone.baseEtag}`.
   5. The path is absent → `{absent: true}` (a `seen` record of a deleted or moved path is ignored).
   6. Its current version was written by this same principal → `{etag: <that version's etag>}` (a retried PUT whose
      answer was lost replaces its own version; the old version stays in history).
   7. `seen.get(principal, path)` within `webdavSeenTtlMs` → `{etag: <seen etag>}`.
   8. Otherwise `{absent: true}`, which turns into a conflict copy (CR-16: an editor kept open for a day, or an app
      with its own cache, never silently overwrites another writer's version).
   Bases are pinned before the body is ingested; a version another writer commits meanwhile makes the commit a conflict
   copy (never `{any: true}`).
5. Commit one `put` (`kind: file`, `exec` kept from the existing entry else false, `mtimeMs` from `X-OC-Mtime` (Unix
   seconds) when present else now, `message: "WebDAV PUT"`, `lockTokens` from the `If` header, `onConflict:
   "conflict_copy"` for bases 3–8, else `fail`).
6. Response: `201` (created) or `204` (replaced) with the new `ETag`; `X-OC-Mtime: accepted` when that header was used.
   If the base was stale and a conflict copy was written: `201` with `Location: <href of the conflict copy>` (the
   original stays; neither edit is lost).
7. Successful PUT records the new etag with `seen.record`; after a conflict copy, only for the copy's path (the
   original path keeps no seen record, so the next save there cannot overwrite the other writer's version silently).

## 7. Write methods

### 7.1 MKCOL

Body present → `415`. URL mapped → `405`. Parent missing → `409`. Else commit `mkdir` with `base {absent: true}` →
`201`.

### 7.2 COPY and MOVE

- `Destination` must be an absolute URI on this origin under `/dav/<same davName>/` (`400` if unparsable; another space
  or origin → `502`, RFC 4918 §9.9.4); a path-absolute `Destination` (RFC 4918 §8.3) is accepted, and "this origin" is
  the request's own origin or `LUNAFOLD_ORIGIN` (the same holds for resource tags in `If`). Same source and
  destination → `403`.
- `Overwrite: F` with an existing destination → `412`. `Overwrite: T` (default): the destination is replaced
  (`toBase {any: true}`), subject to the recent-other-writer guard (state.md §9, CR-34: held → `403` with a text body
  as §7.4).
- MOVE (collections always Depth infinity) → one commit with one `move` change: atomic for the whole subtree. A subtree
  above `commitMaxAffectedEntries` is moved as moves of child subtrees, each under the cap, in consecutive commits
  (CR-35); if one of them fails, the parts already moved stay moved and the error is returned. The first of these
  commits makes the new collection, and its `mkdir` has `movedFrom`, so the projects in it keep their ids (state.md
  §4.1).
  COPY Depth infinity (default) → one `copy` change; COPY Depth 0 on a collection → `mkdir` of the destination plus its
  dead properties.
- Locks: a locked source (MOVE) and a locked destination each need their token in the `If` header (`423` otherwise).
- Response `201` (new) or `204` (overwritten); `207` is never needed because commits are all or nothing.

### 7.3 LOCK and UNLOCK

- New lock: `lockinfo` body (`lockscope` exclusive|shared, `locktype` write, optional `owner` kept as raw XML ≤ 4 KiB);
  `Depth` `0` or `infinity` (missing = infinity; on a collection that is a space root or holds more than
  `webdavLockInfinityMaxEntries` entries → `403`, SEC-15); at most `locksPerPrincipalMax` locks plus lock-null records
  per principal (more → `429`); `Timeout: Second-n`/`Infinite` clamped to `webdavLockTimeoutMaxS`,
  default `webdavLockTimeoutDefaultS` (setting). → `FilesService.locks.acquire({kind: "webdav", reason: "webdav",
  informational: false})`. Reply `200` (existing resource) or `201` (unmapped URL) with `Lock-Token: <urn:uuid:…>` and a
  `<D:prop><D:lockdiscovery>` body. Conflict → `423` with `<D:no-conflicting-lock/>`. Parent missing → `409`.
- **Unmapped URL** (lock-null): only a lock record with `lockNull: true` is created, no index entry and nothing syncs.
  The resource shows as an empty file to WebDAV until a PUT with the token creates the entry (the lock then becomes a
  normal lock). If the lock expires or is unlocked without a PUT, nothing remains (deliberate deviation from RFC 4918
  §7.3's SHOULD; litmus only checks the `201`).
- A successful LOCK on an existing file records `seen` with the entry's etag (IM-24, D-41).
- Refresh: no body + `If` header with one token → `200` with `lockdiscovery`, no `Lock-Token` header; unknown token →
  `412` with `<D:lock-token-matches-request-uri/>`.
- **Tombstones** (CR-17): an expired lock leaves a tombstone `{token, principal, path, baseEtag}` for
  `webdavSeenTtlMs`. An `If` list naming a tombstoned token of the same principal and path evaluates to true, and the
  PUT uses base `{etag: baseEtag}` with `onConflict: conflict_copy` (§6 base 4), so a phone that slept past its lock
  still saves (a conflict copy when someone else wrote meanwhile). UNLOCK of a tombstoned token → `204`.
- UNLOCK: `Lock-Token` header, with or without angle brackets (Windows) → `204`; missing → `400`; not a lock on this
  resource → `409` with `<D:lock-token-matches-request-uri/>`; held by another principal → `403`.
- The web page lists locks with their holder and offers the owner's release (`DELETE …/locks/{lockId}?force=1`).
- WebDAV locks are the shared lock records of state.md §11: the syncer, the web page and WebDAV see and respect each
  other's enforced locks.

### 7.4 DELETE

- Files: commit `delete` (base from `If-Match`/`If`, else `{any: true}`) → `204`. Collections: `delete` with
  `recursive: true` → `204`, subject to the recent-other-writer guard (state.md §9, CR-34). Missing → `404`, except
  names `._*`, which answer `204` (Finder "Replace"). DELETE of a lock-null resource releases the caller's lock-null
  lock when its token is submitted (else `423`).
- Mass-delete guard (state.md §9): the commit is stored as a pending confirmation and the client gets `403` with a
  plain-text body ("Lunafold held this delete of N files for confirmation in the web page"); nothing is deleted until
  the owner confirms in the web page.
- Locked → `423` with `<D:lock-token-submitted><D:href>…</D:href></D:lock-token-submitted>`.

## 8. Worker-side ingest (DESIGN §16.1–§16.2)

- Only WebDAV PUT bodies are chunked and hashed in the Worker. The body is read as a stream into a buffer of
  `workerChunkBytes` (4 MiB); each full buffer (and the last partial one) is hashed with `crypto.subtle.digest
  ("SHA-256")`, its CRC-32 continued with `node:zlib` `crc32(chunk, previous)` when present (needs `nodejs_compat`;
  its presence under the pinned workerd is not verified), else the `crc32` exported by `files-service.ts` (IM-22), and stored with
  `put("blobs/<sha256>", bytes, {sha256, onlyIf: If-None-Match *})`. One chunk is buffered at a time (isolate memory is
  128 MB shared). An empty body gives zero chunks.
- Caps (`Caps`, config.md §8): `webdavPutMaxBytes` = 8 MiB on Free (10 ms CPU), the zone body limit on Paid
  (100 MB on workers.dev/Free/Pro zones). Above → `413` with a text body naming the cap and suggesting sync or Paid.
  Whether hashing 8 MiB fits Free's 10 ms CPU is not verified: B3 adds a `wrangler dev` test and a deployed Free smoke
  test that measures it, and if it does not fit, the Free value of `webdavPutMaxBytes` is lowered in config.md §9 (IM-22).
- `Expect: 100-continue` is handled by the platform; its behaviour on deployed Workers must be smoke-tested (litmus
  `http`).
- The budgets of files-api.md §3.3 are checked before the body is read and again before each further chunk, so uploads at
  the same time pass them by one chunk each at most.
- Blobs stored before an aborted, refused or oversized upload are left to GC (state.md §7.4).

## 9. Preconditions

- `If-Match` uses strong comparison against `Entry.etag` (dirs have no ETag: `If-Match` on a dir → `412`);
  `If-None-Match` uses weak comparison (RFC 9110 §13.1.2; Lunafold ETags are strong, so only a client sending `W/"…"`
  sees the difference).
- `If` header (RFC 4918 §10.4): tagged and untagged lists of lock tokens and ETags with `Not`; evaluated against the
  current state; all lists false → `412`. Every lock token that appears is "submitted" and passed as
  `options.lockTokens`. More than `webdavIfConditionsMax` conditions → `400`. A header that ends inside its last list
  (clients that format `If` into a fixed buffer cut it there) is evaluated without that list, which can only make it
  fail more; any other malformed header → `400`.
- XML request bodies nested deeper than `webdavXmlDepthMax` → `400`.
- GET answered `304` records `seen` (the client holds that version). PUT onto a symlink path → `409` with a text body
  (symlinks are not visible over WebDAV); the `/dav` root has an empty `supportedlock` and LOCK there → `403`; `href`s
  echo the request's spelling of `davName`; the password is trimmed before normalization (auth.md §7).
- Authorization is checked before conditional headers.

## 10. Error mapping (FilesError code → WebDAV status)

| Code | Status | Code | Status |
|---|---|---|---|
| `invalid_path`, `bad_request` | 400 | `locked` | 423 + `lock-token-submitted` |
| `unauthorized` | 401 + challenge (never over `http:`, §1) | `mass_delete_guard`, `never_synced_path`, `protected_path`, `invalid_request` | 403 + text body |
| `forbidden`, `read_only`, `space_not_allowed`, `too_many_entries`, `step_up_required` | 403 | `too_large` | 413 for PUT; 403 + text body for GET/HEAD/COPY/MOVE/DELETE/LOCK (IM-25; e.g. above `commitMaxAffectedEntries`) |
| `not_found` | 404 | `unsupported_media_type` | 415 |
| `already_exists` (MKCOL), `method_not_allowed` | 405 (with `Allow`) | `range_not_satisfiable` | 416 |
| `parent_missing`, `parent_not_dir`, `case_conflict`, `not_git_authority`, `dir_not_empty` | 409 | `rate_limited` | 429 + `Retry-After` |
| `conflict` with an explicit base (`If-Match`, `If`, `Overwrite: F`) | 412 | `insufficient_storage`, `upload_budget_exceeded` | 507 + text body |
| `conflict` with `data: true` in an item: a big file, also with an explicit base, since reading it again would not help (data-moves.md §4.5) | 409 | | |
| `conflict` with an implied base | never surfaces: conflict copy, `201` | `platform_quota_exceeded`, `unavailable` | 503 + `Retry-After` |
| `precondition_failed` | 412 | anything else | 500 |

## 11. Client compatibility and what phones need

| Client | Notes |
|---|---|
| macOS Finder | needs `DAV: 1, 2` (else read-only mount); chunked PUT + `X-Expected-Entity-Length`; LOCK Depth 0, `Timeout: Second-600`, refresh every 300 s; writes `.DS_Store` and `._*` (stored, hidden in the web page, ignored by devices) |
| Windows Explorer (WebClient) | best effort: deprecated and off by default; Basic only over TLS; 50,000,000-byte file cap (`windowsWebdavFileMaxBytes`); 1,000,000 bytes of properties per collection; unbracketed `Lock-Token`. Recommend rclone or Cyberduck on Windows |
| Office desktop | needs LOCK to save (else read-only) |
| rclone (vendor `other` or `rclone`) | no LOCK; `X-OC-Mtime` honoured |
| Cyberduck | `allprop` PROPFIND |
| DAVx⁵ (Android) | chunked PUT with no length and no `If-Match` (implied base applies); 2 MB `Range` reads with `If-Match`; apps opening files read-write fail (DAVx⁵ limit) |
| iOS File Provider apps | Owlfiles (free tier), WebDAV Manager (Premium), FE File Explorer: put `/dav/` into the Files app so Office, iWork, Preview open and save in place (unverified end to end) |
| Android SAF provider | Owlfiles (documented with Word and Acrobat), DAVx⁵ |
| In-app WebDAV clients | Documents (Readdle), Solid Explorer: browse and edit inside the app only (PLAN's examples; they do not let other apps save back) |

- **Phones** (web page "Connect a file app"): URL `https://<host>/dav/`, username `lunafold`, the app
  password (shown once). iOS: install Owlfiles or WebDAV Manager (or FE File Explorer), add a WebDAV server with these
  values, enable its Files integration. Android: Owlfiles (or DAVx⁵ → WebDAV mount). The iPhone Files app's own
  "Connect to Server" is SMB only.
- **workers.dev Browser Integrity Check** cannot be disabled and may answer error 1010 to some WebDAV user agents before
  the Worker runs (invisible in logs). If a client fails with 1010, use a custom domain with a configuration rule that
  skips BIC for `/dav/*` (setup offers it; passkeys must then be registered again, DESIGN §16.4). A post-deploy smoke
  test sends PROPFIND, LOCK, MKCOL, MOVE with Finder, Windows, rclone and DAVx⁵ user agents.
- Conformance: litmus `basic copymove props locks` against `wrangler dev`; `http` against a deployed Worker; rclone
  scripted; replayed Finder and Windows sequences in unit tests.

## 12. `FilesService` (TypeScript, `contracts/ts/src/files-service.ts`)

B1 implements it inside the router; the HTTP files API (files-api.md §5–§9) and B3 both call it. Every method, `caps()`
included, returns a Promise of the type shown. All others take the calling `FilesPrincipal` first, enforce its scope
(auth.md §12: admin principals get `forbidden`, only devices reach agent namespaces), and throw `FilesError` on
failure. Paths are relative, NFC, validated (state.md §5).

### 12.1 Types

| Type | Definition |
|---|---|
| `FilesPrincipal` | `{kind: "app_password", id: "apw_…", name, spaces: string[] \| null, readOnly: boolean}` \| `{kind: "web_session", id: "wss_…", name, stepUpAt?: number}` (last passkey step-up, auth.md §4.4) \| `{kind: "device", id: "dev_…", name, deviceKind: "laptop" \| "machine"}` \| `{kind: "admin", id: "admin", name}` |
| `FilesError` | class extending `Error` with `code` (files-api.md §3.2), `status` (HTTP status of that code), `retryable: boolean`, `details?: object` |
| `SpaceInfo` | `Space` (files-api.md §6) |
| `Entry`, `Chunk`, `CommitRequest`, `CommitResult`, `Lock` | state.md §2.3, §3, §4, §11 |
| `ReadRange` | `{offset: number, length?: number}` \| `{suffix: number}` |
| `ReadResult` | `{entry: Entry, status: 200 \| 206, range: {offset: number, length: number} \| null, size: number, body: ReadableStream<Uint8Array>}` |
| `IngestResult` | `{size: number, chunks: Chunk[], crc32: string, contentId: string}` |
| `LockRequest` | `{path, depth: 0 \| "infinity", scope: "exclusive" \| "shared", kind: "advisory" \| "webdav", reason, informational: boolean, timeoutS: number, owner: string \| null}` |
| `DeadProp` | `{ns: string, name: string, valueXml: string}` |
| `PropPatchOp` | `{op: "set", prop: DeadProp}` \| `{op: "remove", ns: string, name: string}` |
| `PropPatchResult` | `{ok: boolean, results: {ns, name, status: 200 \| 403 \| 409 \| 424 \| 507}[]}` |

### 12.2 Methods

| Method | Semantics | Errors |
|---|---|---|
| `caps(): Caps` | effective plan caps (config.md §8) | — |
| `listSpaces(p): SpaceInfo[]` | spaces the principal may access | — |
| `resolveSpace(p, davName): SpaceInfo \| null` | case-insensitive `davName` match, scope-checked | `space_not_allowed` |
| `stat(p, ns, path, opts?: {atSeq?}): Entry \| null` | current (or historical) entry; `""` → synthetic root dir | `invalid_path` |
| `list(p, ns, dir, opts: {cursor?, limit?}): {entries: Entry[], nextCursor}` | direct children, files-api.md §7.2 order, without chunks | `not_found` (dir missing or a file) |
| `openRead(p, ns, path, opts: {range?: ReadRange, ifMatch?: string, atSeq?}): ReadResult` | streams the content; at most `downloadPrefetchChunks` reads in flight | `not_found`, `precondition_failed`, `range_not_satisfiable`, `too_large`, `invalid_request` (not a file) |
| `ingest(p, body: ReadableStream<Uint8Array>, opts: {declaredLength: number \| null, maxBytes: number, signal?: AbortSignal}): IngestResult` | §8; blobs exist when it returns | `too_large`, `read_only` |
| `commit(p, ns, req: CommitRequest): CommitResult` | state.md §4; app-password principals get `force: false` | every commit code |
| `locks.list(p, ns, opts: {path: string, includeAncestors: boolean, includeDescendants: boolean}): Lock[]` | active locks covering or inside `path`; `token` only for the principal's own locks | — |
| `locks.acquire(p, ns, req: LockRequest): Lock` | state.md §11.2 compatibility; sets `baseEtag`; lock-null when the path is unmapped and the parent exists | `locked`, `parent_missing` |
| `locks.refresh(p, ns, token, timeoutS): Lock` | holder only | `not_found`, `forbidden` |
| `locks.release(p, ns, token, opts?: {force?: boolean}): void` | holder only; with `force: true` a web session (the owner) releases any lock; a tombstoned token of the caller succeeds | `not_found`, `forbidden` |
| `locks.tombstone(p, ns, path, token): {baseEtag} \| null` | the tombstone an expired `webdav` lock of this principal on `path` left, within `webdavSeenTtlMs` (§7.3) | — |
| `props.get(p, ns, paths: string[]): Map<path, DeadProp[]>` | dead properties per path | — |
| `props.patch(p, ns, path, ops: PropPatchOp[], opts: {lockTokens: string[]}): PropPatchResult` | all or nothing (§4.2); respects locks | `locked`, `not_found` |
| `seen.record(p, ns, path, etag): void` | implied-base record for app-password principals (no-op for others), TTL `webdavSeenTtlMs` | — |
| `seen.get(p, ns, path): string \| null` | the last recorded etag within TTL | — |

### 12.3 Rules every implementation keeps

- A commit through `FilesService` is indistinguishable from one through the HTTP API (same log, history, events,
  `sync.head`), except `deviceId`/`deviceName` = the principal (`apw_…`, app password name).
- `move`/`copy` carry dead properties; deletes drop them; locks are never copied.
- `seen` records are keyed by (principal id, namespace, path); deleting an app password deletes its records.

### 12.4 In-memory fake (for B3 tests; written by the next agent next to the interface)

Same signatures; state in maps; injectable clock; implements CAS bases, `onConflict: conflict_copy` naming
(state.md §8), recursive move/copy/delete, lock compatibility, expiry and tombstones, dead properties, `seen` TTL, the
per-commit guard threshold (returns `mass_delete_guard`; the windowed sums, mass-change and recent-other-writer guards
are B1's), never-synced paths (every namespace) and protected paths (`isNeverSyncedIn`, `isProtectedIn`: folded in
case-insensitive spaces, every member of a subtree change, web step-up), `parent_not_dir`, and caps from its
constructor. Blobs are kept as `Uint8Array` by SHA-256.

## 13. Not in this version

File apps are asleep. The hub makes no app password, and everything under `/dav` answers `501` without a challenge (launch.md §3). Where a test wakes file apps, it
answers `404` once there is a list of machines. The code and its tests stay.

**The reason is not only the scope.** A file app has no key, so nobody can prove who wrote what comes from it. No machine takes a change without the signature of a
machine on the list (trust.md §3.6), so what a file app had written would be seen in the hub and on no disk. Before this comes back, such changes need a yes on a computer that
signs them.
