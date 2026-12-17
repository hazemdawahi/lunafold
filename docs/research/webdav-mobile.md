# WebDAV and phone file access: research (retrieved 2026-12-16)

Scope: the "Access everywhere" items of `docs/PLAN.md` and `docs/DESIGN.md` §9a (WebDAV endpoint in the Worker with
per-device app passwords, in-browser editing, open in app). Every download was read as data in
`/private/tmp/claude-501/s/853416228596/scratchpad/contracts-r2/research-webdav/dl/`; nothing downloaded was executed.
The only code run was a local benchmark written for this note (§4.4). Bracketed keys (for example [RFC4918 §9.1 L1950])
point to the Sources list; `L` numbers are lines in the downloaded file. **UNVERIFIED** marks facts that no primary source
confirmed or that need a device or a live deployment.

## Answers

### 1. WebDAV server essentials (RFC 4918 class 1 and 2)

**Classes and OPTIONS**

- Class 1: meet every MUST in RFC 4918 and return `1` in the `DAV` header of every OPTIONS response. Class 2: class 1 plus
  `LOCK`, `DAV:supportedlock`, `DAV:lockdiscovery`, the `Timeout` response header and the `Lock-Token` request header;
  SHOULD also support the `Timeout` request header and `owner`; `DAV` must contain `1` and `2`. Class 3 means "supports
  all the revisions of RFC 4918" [RFC4918 §18.1–18.3 L5738–5765].
- OPTIONS on non-WebDAV parts of the namespace, "including /", SHOULD NOT advertise WebDAV [RFC4918 §10.1 L3871]. So
  the PWA root must not send `DAV:`; only `/dav/*` does.

**Methods and status codes**

All DAV resources MUST support PROPPATCH [RFC4918 §9.2 L2427]; a resource that supports LOCK MUST support UNLOCK
[§9.11 L3781]. Locking itself is optional [§6.3 L1084] but required for class 2.

| Method | Success | Errors |
| --- | --- | --- |
| PROPFIND | 207 | 403 with `<D:propfind-finite-depth/>` when Depth infinity is refused [§9.1.1 L2043]; per property 200 / 403 / 404 inside `propstat` [§9.1.2] |
| PROPPATCH | 207 as soon as the server starts processing [§9.2 L2445] | per property 200, 403 (`cannot-modify-protected-property` for protected props), 409, 424 (failed dependency), 507 [§9.2.1 L2471–2489] |
| MKCOL | 201 | 403, 405 (URL already mapped), 409 (parent missing; MUST NOT create parents), 415 (request body), 507 [§9.3.1 L2601–2620] |
| PUT | 201 new, 204 replaced | 409 when the parent collection is missing [§9.7.1 L2787]; 405 MAY be used on an existing collection [§9.7.2 L2818]; 400 for `Content-Range` when partial PUT is unsupported [RFC9110 §14.5 L6683]; 412, 423 |
| DELETE | 204 | collections are always Depth infinity; on partial failure the ancestors MUST NOT be deleted and the reply can be 207 without 424 or 204 entries [§9.6.1 L2697–2726]; afterwards GET/PROPFIND → 404 [§9.6 L2684] |
| COPY | 201 new, 204 overwrote | 207, 403 (same resource), 409 (intermediate collections missing), 412 (`Overwrite: F` and destination exists), 423, 502 (other server), 507 [§9.8.5 L2995–3041] |
| MOVE | 201, 204 | 207, 403, 409, 412, 423, 502 [§9.9.4 L3260–3294] |
| LOCK | 200 existing, 201 unmapped URL | 409 (missing parents), 412 with `lock-token-matches-request-uri` (refresh outside the lock), 423 with `no-conflicting-lock` [§9.10.6 L3519–3543]; 207 when a Depth-infinity lock cannot be granted on every member [§9.10.3 L3459] |
| UNLOCK | 204 | 400 (no token), 403, 409 with `lock-token-matches-request-uri` [§9.11.1 L3792–3801] |

New status codes: 207, 422, 423, 424, 507 [§11]. 507 "MUST NOT be repeated until requested by a separate user action"
[§11.5 L4385].

**PROPFIND depth and properties**

- Servers MUST support Depth `0` and `1`, SHOULD support `infinity` but MAY disable it; a request without Depth is
  treated as infinity [RFC4918 §9.1 L1950]. Refusal: 403 + `propfind-finite-depth` [§9.1.1 L2043].
- An empty body means `allprop` [L1984]; `allprop` returns dead properties plus the live properties defined in RFC 4918
  only [L2249]. RFC 4331 quota properties SHOULD NOT appear in `allprop` but MUST appear in `propname` [RFC4331 §2 L126].
- Live properties [RFC4918 §15]: `resourcetype` MUST exist on every resource; `getcontentlength`, `getcontenttype`,
  `getlastmodified` and `getetag` MUST exist when GET returns the matching header; `creationdate` SHOULD (clients SHOULD
  NOT use it for sync, use `getetag`) [L5028, L5047]; `displayname` SHOULD NOT be computed from the URL [L5071];
  `getetag`, `lockdiscovery`, `supportedlock` are protected [L5178, L5243, L5369]; `getlastmodified` should change only
  with the body [L5226].
- What real clients ask for:
  - macOS Finder (webdavfs 403.100.1): `getlastmodified getcontentlength creationdate resourcetype`
    [WEBDAVFS webdav_network.c L2597–2604, L5508–5526], `getlastmodified getetag` [L4659–4664],
    `quota-available-bytes quota-used-bytes quota quotaused` [L3664–3671], and Apple's `appledoubleheader` in
    `http://www.apple.com/webdav_fs/props/` [L5519; webdav_parse.c L580–615].
  - rclone (vendor `other`): `displayname getlastmodified getcontentlength resourcetype`, Depth 1 [RCLONE-GO L51, L850–858].
  - Office for Mac 2011 (old): `resourcetype getetag getcontentlength getmodifiedby creationdate getlastmodified
    lockdiscovery supportedlock …` [SABRE msoffice.md L105]. Cyberduck: `allprop` [SABRE cyberduck.md].
  - litmus `props`: dead properties in custom namespaces, high-Unicode values, XML values, and a check of the
    `getlastmodified` format (`propgetlastmod`) [LITMUS src/props.c L625–651].

**ETags, If-Match and the If header**

- Strong ETags are "much more useful for authoring"; weak ETags cannot be used in `If-Match` [RFC4918 §8.6 L1860]. A
  server SHOULD NOT change the ETag or Last-Modified of a resource whose body and location did not change [L1875].
- An ETag (or Last-Modified) may be sent in a PUT response only if the body was stored without transformation
  [RFC9110 §9.3.4 L4145]. Lunafold stores bytes unchanged, so it may return the new ETag on PUT.
- `If-Match` uses the strong comparison [RFC9110 §13.1.1 L5794]; a false `If-None-Match` on a non-GET method → 412
  [L5928]; `If-None-Match: *` makes a PUT create-only.
- The WebDAV `If` header carries tagged or untagged lists of lock tokens and ETags (with `Not`); if every list is false
  the request MUST fail with 412 [RFC4918 §10.4.3 L4095]; ETag matching may use weak or strong comparison [§10.4.4
  L4110]. A lock token counts as "submitted" only when it is in an `If` header [§7.5 L1536].

**LOCK and UNLOCK**

- Exclusive and shared write locks; with shared locks every principal gets its own lock and token [RFC4918 §6.2 L1076].
- Tokens: unique "across all resources for all time"; clients MUST NOT interpret them; the RFC recommends the
  `urn:uuid:` form (`opaquelocktoken:` is legacy) [§6.5 L1129–1160, Appendix C]; avoid version 1 UUIDs, which can carry a
  MAC address [§20.7 L6012].
- Timeout: the client suggests, the server decides; a refresh restarts the timer; clients must assume a lock can vanish
  at any time [§6.6 L1164–1200]. `Timeout: Second-n` with n ≤ 2^32−1, sent only with LOCK [§10.7 L4326–4331].
- New lock: XML body required; the server MUST keep the `owner` XML; the reply carries `lockdiscovery` in a `prop` body
  and a `Lock-Token` header [§9.10.1 L3396–3412].
- Refresh: LOCK without a body, with an `If` header naming exactly one token; MUST NOT create a lock; Depth ignored; no
  `Lock-Token` header in the reply [§7.7 L1653–1671, §9.10.2 L3425–3437].
- Depth: only `0` or `infinity` (missing = infinity); one token for the whole tree; all or nothing [§9.10.3 L3443–3468].
  A Depth-infinity lock over members locked in a conflicting way → 423 [§7.4 L1493]; resources added to a locked
  collection join its lock [§7.4 L1499].
- Unmapped URL: a successful LOCK MUST create a locked, empty, non-collection resource and answer 201; it SHOULD NOT
  disappear when the lock goes; MKCOL on it fails; GET returns 204 or an empty 200; RFC 2518 lock-null resources are an
  allowed alternative [§7.3 L1376–1430, §9.10.4 L3481]. litmus `unmapped_lock` only warns when the status is not 201
  [LITMUS src/locks.c L560–577].
- COPY never copies locks; MOVE does not move a lock, but the destination's lock scope applies [§7.6 L1633–1638].

**COPY and MOVE**

- `Destination` is an absolute URI; another server or namespace → fail (502); an unacceptable value → 400
  [RFC4918 §10.3 L3968–3983].
- `Overwrite` defaults to `T`; `F` with an existing destination → 412; authorization is checked before any conditional
  header [§10.6 L4293–4309].
- MOVE of a collection is always Depth infinity; COPY of a collection supports `0` and `infinity`; methods with Depth are
  not atomic unless they say so [§10.2 L3927–3942]. Locked source and destination each need their token [§7.5 L1536].

**MKCOL**: codes in the table; a body → 415 (litmus `mkcol_with_body`).

**PROPPATCH: what minimal behaviour is enough**

- Instructions run in document order, all or nothing, reply 207; servers SHOULD accept arbitrary dead properties
  [RFC4918 §9.2 L2427–2450].
- litmus `props` (planned in DESIGN §14) needs real dead-property storage: set, get, replace, delete (twice), null
  namespace, high Unicode, XML values, many namespaces, survival across MOVE (`propmove`) [LITMUS src/props.c L625–651;
  10 props per request, L190]. Its README also lists "persist dead props across COPY", but no 0.18 test checks it.
- Windows clients may set `Z:Win32FileAttributes`, `Z:Win32CreationTime`, `Z:Win32LastAccessTime` and
  `Z:Win32LastModifiedTime` in `urn:schemas-microsoft-com:` [MS-WDVME 3.1.5.6]. A server that does not advertise the
  Microsoft client extensions MAY reject `X-MSDAVEXT: PROPPATCH` on PUT [MS-WDV 3.2.5.5], so do not advertise them.
- Cyberduck writes custom properties in a `SAR:` namespace [SABRE cyberduck.md] (old note, Cyberduck 4.6).

**XML security**: external entities and nested internal entities can exhaust memory; parsers must reject them
[RFC4918 §20.6 L5963–6010]. Large PUTs and recursive operations are listed DoS vectors [§20.2 L5896–5915].

**Methods and properties the major clients really use**

| Client | Methods | Hard requirements |
| --- | --- | --- |
| macOS Finder (webdavfs 403.100.1) | OPTIONS, PROPFIND 0/1, GET, PUT, LOCK, UNLOCK, DELETE, MKCOL, MOVE | DAV level 2 or the volume mounts read-only (`case 1: *server_mount_flags \|= MNT_RDONLY`) [WEBDAVFS webdav_network.c L2826–2846]; PUT with `Transfer-Encoding: chunked` when the length is unknown [L1827, L3512] plus `X-Expected-Entity-Length` [L3827]; exclusive LOCK, Depth 0, `Timeout: Second-600`, `translate: f`, owner `<D:href>http://www.apple.com/webdav_fs/</D:href>` [L5211–5263]; locks refreshed at twice the rate (600 s default) [webdavd.h L77–78] |
| Windows Explorer (WebClient) | OPTIONS, PROPFIND, LOCK→PUT→PROPFIND→UNLOCK, PROPPATCH (Win32 props), MOVE, DELETE, MKCOL [CFWDS README L104] | Basic only over TLS by default; 50,000,000-byte file cap; 1,000,000 bytes of properties per collection (§2.4) |
| Office desktop | OPTIONS, PROPFIND, LOCK, PUT, UNLOCK | "Locks are required for saving, otherwise MS Word will open the file as read only" [SABRE msoffice.md L41] |
| rclone 1.76.1 (vendor `other`) | PROPFIND Depth 1, GET, PUT, MKCOL, DELETE, MOVE, COPY | no LOCK; no mtimes or hashes for plain WebDAV [RCLONE webdav.md L113–124] |
| DAVx⁵ 4.5.23 mounts | PROPFIND, GET with `Range` + `If-Match` in 2 MB pages, PUT | PUT body of unknown length (§2.3) |
| litmus 0.18 | everything above, shared locks, Depth-infinity collection locks, dead props | §5 |

### 2. Clients and quirks

**2.1 iOS Files app "Connect to Server"**

- Apple's iPhone User Guide for iOS 27 (section "Connect to a computer or file server") says: Files → Browse → … →
  Connect to Server → "Enter a local hostname or a network address" → Guest or Registered User. It names no protocol
  [APPLE-IPHONE-SERVER]. None of the iOS 27 guide pages fetched mention WebDAV; the macOS guide lists WebDAV for Finder
  explicitly [APPLE-MAC-SERVERS].
- Several current App Store apps exist only to "put your WebDAV … server in the Files app" (§2.2), which fits a Files app
  without WebDAV.
- Verdict: the owner's note (SMB only, no WebDAV) matches every source found, but no Apple page states "SMB only" for
  iOS 27. **UNVERIFIED** on a device.

**2.2 iOS apps that could expose Lunafold to other apps**

| App (App Store data, 2026-12-16) | WebDAV | Visible to other apps | Save back | Price |
| --- | --- | --- | --- | --- |
| Owlfiles, Skyjos (id510282524, v14.6.3, 2026-10-27, 4.6★ from 7,297) | yes | "Integrated with iOS Files app" [ITUNES] | Guide: "Edit With … Your changes are saved back to the server" [OWL-IOS-EDIT]. App Store lists "Edit documents in Office apps, iWork apps or Acrobat Reader by using Owlfiles extension, and save back" under Pro, while the pricing page ticks "App extensions" for Basic too [OWL-PRICING] | Basic free (3 connections); Pro $12.99/yr, $1.99/mo, $29.99 lifetime |
| FE File Explorer, Skyjos (id499470113, v11.7.1, 2026-11-09) | yes | "Integrated with iOS Files app" [ITUNES] | not stated | $4.99 |
| WebDAV Manager (id1596487405, v4.0.2, 2026-12-15) | yes (+SMB, SFTP, FTP) | Premium: "Your servers in the Files app, and in the Finder on a Mac. Open and save from any app." [ITUNES] | claimed | one-time Premium purchase |
| Documents, Readdle (id364901807, v8.23.2, 2026-12-05) | in-app: "any other storage that supports the WebDAV/FTP/SFTP protocol connection", plus 2-way folder sync [READDLE-SYNC] | its Files integration goes the other way: a "Files" folder inside Documents that browses Files locations [READDLE-FILESAPP]; the App Store description no longer mentions WebDAV [ITUNES] | no documented open-in-place from other apps | free + Documents Plus |
| Driio, WebDAV Explorer (new 2026 apps, no ratings) | yes | both claim server locations in Files [ITUNES] | claimed | subscription / free |

So Documents works as an in-app WebDAV client and sync tool, but nothing documents other apps opening and saving Lunafold
files through it. For "open or save with any app", Owlfiles, WebDAV Manager Premium or FE File Explorer fit (all
**UNVERIFIED** against Lunafold: LOCK use, `If-Match` use, conflict behaviour).

**2.3 Android apps**

| App | WebDAV | Storage Access Framework provider (open and save from other apps) |
| --- | --- | --- |
| Owlfiles (com.skyjos.apps.fileexplorerfree) | yes | yes. Play: "SAF(Storage Access Framework) Provider: Open and edit files in Owlfiles from other apps" [PLAY-OWL]; guide: Word → Open → Browse → Owlfiles → edit → "Your changes are saved back to the server" [OWL-ANDROID-EDIT] |
| DAVx⁵ (at.bitfire.davdroid, v4.5.23-ose, 2026-12-16, GPL-3.0) | "WebDAV mounts" since 4.0 | yes (`DavDocumentsProvider`). Open modes `r`, `w`, `wt` only; `rw` throws `UnsupportedOperationException("Mode $mode not supported by WebDAV")` [DAVX5 OpenDocumentOperation.kt L48–52]; the manual warns that apps opening files read/write fail [DAVX5-MANUAL §4.3]. PUT streams with no length ("uses chunked transfer encoding for PUT requests because it doesn't know the file size in advance", §4.2) and sends no `If-Match` [StreamingFileDescriptor.kt L118–150]; reads use 2 MB `Range` pages guarded by `If-Match` [RandomAccessCallback.kt L61, L194–202]; installed file managers must add the mount as an external location [manual §4.5.2] |
| Solid Explorer (pl.solidexplorer2) | yes, in app [PLAY-SOLID] | not claimed in the Play listing or the vendor FAQ [SOLID-FAQ] → **UNVERIFIED** |
| Cx File Explorer (com.cxinventor.file.explorer) | yes, in app [PLAY-CX] | not claimed → **UNVERIFIED** |
| Material Files v1.7.5 (2026-09-20) | yes, in app [PLAY-MF] | no: manifest comment "Unusable until we implement DocumentsProvider" [MF-MANIFEST L128–134]; issues #680 and #1673 open |

**2.4 Desktop**

- **Finder**: read-write only with `DAV: 1, 2` (above). It probes OPTIONS before sending credentials, first sends
  placeholder credentials, constantly PROPFINDs `.DS_Store` and `._*` sidecars, deletes `._*` files that may not exist
  during "Replace" [CFWDS README L108–114, misc/finder_handshake_dump.txt]; it leaves `.DS_Store` and `._*` files behind
  [SABRE finder.md L45]; servers that answer 411 to chunked PUTs break it [SABRE finder.md L24–35].
- **Windows Explorer (mini-redirector)**: the WebClient (WebDAV) service is deprecated since November 2023 and "isn't
  started by default in Windows" [MS-DEPRECATED]; on Windows Server the WebDAV Redirector is deprecated and not installed
  by default [MS-DEPRECATED-SRV]. Registry defaults under `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`:
  `BasicAuthLevel` 1 (Basic only for TLS sites), `FileSizeLimitInBytes` 50,000,000, `FileAttributesLimitInBytes`
  1,000,000 ("maximum size … for all properties on a specific collection"), `SendReceiveTimeoutInSec` 60,
  `SupportLocking` 1; Windows is case-insensitive, so case-only name differences break [MS-REDIRECTOR]. Windows may send
  `Lock-Token` without angle brackets on UNLOCK [SABRE windows.md L162–172]. A Microsoft Q&A answer (community, not
  official) says `FileSizeLimitInBytes` tops out at 0xFFFFFFFF ≈ 4 GB [MS-QA-4GB].
- **Office desktop**: needs LOCK to save, else read-only [SABRE msoffice.md L37–46]. Office for Mac (current versions)
  with WebDAV: **UNVERIFIED**.
- **rclone 1.76.1** (2026-12-09): vendors `fastmail nextcloud owncloud infinitescale sharepoint sharepoint-ntlm rclone
  other`; plain WebDAV has no mtimes or hashes [RCLONE webdav.md L113–175]; vendor `rclone` streams uploads and sends
  `X-OC-Mtime` (Unix seconds), and if the reply lacks `X-OC-Mtime: accepted` it sets the time by PROPPATCH [RCLONE-GO
  L790–793, L1268–1282]; vendor `nextcloud` uses chunked uploads (default 10 MiB) only when the URL matches
  `^(.*)/dav/files/([^/]+)` [RCLONE-GO L164, L708]; `--webdav-pass` must be obscured [RCLONE webdav.md L185–189].
- **Cyberduck**: Basic auth, `allprop` PROPFIND [SABRE cyberduck.md].

### 3. Open in app and save back from a web page

**(a) Office URI schemes**

- Syntax `<scheme>:<command>|u|<uri>`; commands `ofv` (view), `ofe` (edit), `nft` (new from template, optional `|s|`
  save folder); schemes `ms-word ms-powerpoint ms-excel ms-visio ms-access ms-project ms-publisher ms-spd ms-infopath`;
  only `http`/`https` document URIs; path ≤ 256 characters (Excel 216). Supported in Office 2010 SP2 and later on Windows,
  SharePoint 2013, "Office for iPhone, Office for iPad, and Office for Mac 2011" (page last updated 2022-06-28)
  [MS-OFFICE-URI].
- For Microsoft 365 mobile apps Microsoft documents a different form, `ms-word:ofe|u|<WOPISrc>|d|<service>|e|<user>|n|<file
  name>|a|App|Web`, and "the Microsoft 365 for mobile app then opens the file directly using the WOPI protocol"
  [MS-M365-MOBILE]. WOPI integration with Microsoft 365 for mobile requires membership of the Cloud Storage Partner
  Program [MS-CSPP-MOBILE].
- Auth for a plain HTTPS or WebDAV URL on iOS/Android, and save-back to that URL: not documented anywhere → treat as
  unavailable (**UNVERIFIED** on devices). On desktop, Office saves back to WebDAV through LOCK/PUT (§2.4).

**(b) Android**

- Web Share Target: Chrome Android 76+, Samsung Internet 12+; not in Safari or Firefox [BCD
  `manifests.webapp.share_target`]. Files need `method: "POST"`, `enctype: "multipart/form-data"` and
  `params.files: [{name, accept}]`, handled in the service worker [MDN-SHARE-TARGET; CHROME-SHARE-TARGET: "Chrome 76 or
  later for Android, or Chrome 89 or later" on desktop].
- File Handling (`file_handlers`, `launchQueue`): Chrome desktop 102+ only, not Android [BCD].
- `showOpenFilePicker` / `showSaveFilePicker`: Chrome Android 132+, WebView 132+, Samsung Internet 29 [BCD]. A PWA could
  save a copy through the picker, keep the `FileSystemFileHandle` and re-read it after the user edits the file in Office.
  Whether the handle and permission survive and whether Office edits that same document in place: **UNVERIFIED**.
- `navigator.share({files})`: Chrome Android 76+ [BCD `api.Navigator.share.data_files_parameter`].

**(c) iOS**

- `navigator.share({files})`: Safari iOS 14+ [BCD]. The receiving app gets a copy; nothing flows back.
- Safari iOS supports neither `share_target`, nor `file_handlers`, nor the file pickers [BCD], so a home-screen web app
  cannot receive a file back except through a user-chosen `<input type="file">`. iOS 27 adds sites to the Home Screen with
  an "Open as Web App" toggle [APPLE-WEBAPP].
- Apple Shortcuts' "Get Contents of URL" supports GET, POST, PUT, PATCH, DELETE with a JSON, Form or File request body
  [APPLE-SHORTCUTS-API], so a share-sheet shortcut could PUT an edited file back. Setting an `Authorization` header there
  is not covered by the page fetched (**UNVERIFIED**).

**(d) Quick Look, Preview and Markup on iOS**

- Files: "Open With", "Always Open With", and "Preview with Quick Look" for images and PDFs [APPLE-FILES-VIEW].
- iOS 27 has a Preview app: annotate, highlight, fill and sign PDFs, crop, rotate [APPLE-PREVIEW, APPLE-ANNOTATE].
- Safari: Share → Save to Files for a PDF [APPLE-DOWNLOAD-PDF]. Edits made in Preview or Office to a file stored in a
  File Provider location (for example one exposed by Owlfiles) are saved to that location; for a local copy they stay on
  the phone until uploaded.

**(e) Realistic open-and-save-back flows today, ranked**

iOS (iOS 27, Safari / home-screen web app):

1. A WebDAV File Provider app (Owlfiles, WebDAV Manager Premium, FE File Explorer) connected to `/dav/`: Office, Pages,
   Numbers, Preview open the file in place and the app PUTs it back. Needs a third-party (often paid) app;
   **UNVERIFIED** end to end.
2. PDFs, no extra app: Lunafold page → open PDF → Save to Files or open in Preview → annotate → back in Lunafold
   "Replace with new version" (`<input type="file">`) → CAS commit against the version that was downloaded.
3. Office files, no extra app: "Open in app" → `navigator.share({files})` → Word/Excel (a copy) → save to Files → Lunafold
   "Replace with new version".
4. Baseline that always works: download with the right type and name (`Content-Disposition: attachment;
   filename*=UTF-8''…`), edit anywhere, upload "replace" with CAS.

Android (Chrome):

1. A SAF provider app: Owlfiles (documented with Word and Acrobat) or DAVx⁵ (free, open source; editors that need `rw`
   fail). Office → Browse → provider → open and save in place.
2. Installed PWA as share target: "Open in app" shares or downloads the file → edit → Office "Share" → Lunafold → the
   service worker receives the multipart POST → the page hashes and commits it to the path recorded at "Open in app"
   (CAS against that version; ask when the match is ambiguous).
3. Chrome Android 132+ file-handle flow (save copy via `showSaveFilePicker`, re-read after editing): **UNVERIFIED**.
4. Baseline download + replace.

Desktop: Finder/rclone/Cyberduck mounts; Office desktop via `ms-word:ofe|u|https://<router>/dav/<space>/<path>` with
Basic auth over HTTPS (LOCK needed to save; **UNVERIFIED** against Lunafold); Windows Explorer best effort; baseline.

### 4. WebDAV inside a Cloudflare Worker

**4.1 Do WebDAV methods reach the Worker?**

- Cloudflare: "In Workers, all HTTP request methods are supported, except for CONNECT" [CF-REQUEST] (written for the
  Request constructor).
- workerd's HTTP library (KJ, capnproto `v2` at 6a9e65c2, 2026-12-16) lists `COPY LOCK MKCOL MOVE PROPFIND PROPPATCH
  SEARCH UNLOCK ACL` as known request methods and parses any other RFC 9110 token of ≤ 32 characters as `OTHER`
  [KJ-HTTP L50–89, L125–131].
- Two open-source WebDAV servers run on Workers and report Finder and Windows Explorer use against deployed Workers
  [CFWDS README L5–11, L103–104; R2WD]. No Cloudflare page mentions WebDAV or PROPFIND (docs search, 2026-12-16).
  Edge pass-through of every WebDAV method: **UNVERIFIED** by me; needs a smoke test on the first deploy.
- `*.workers.dev`: every request passes Browser Integrity Check, which cannot be turned off there; "automated clients
  that send some default library `User-Agent` headers … receive error 1010 before your Worker runs" and do not appear in
  logs [CF-WORKERSDEV L41–47]. WebDAV clients cannot usually change their User-Agent (Finder sends `WebDAVFS/3.0.0
  (03008000) Darwin/…` [CFWDS finder_handshake_dump.txt]). Which WebDAV user agents BIC blocks is not documented
  (**UNVERIFIED**); the fallback is a custom domain with BIC turned off by a configuration rule [CF-WORKERSDEV L51–63].

**4.2 Request-body limits and big PUTs**

- Inbound request body: Free 100 MB, Pro 100 MB, Business 200 MB, Enterprise up to 5 GB self-serve; set by the domain's
  Cloudflare plan, not the Workers plan; over the limit → 413 from Cloudflare [CF-LIMITS L64–73]. `workers.dev` "is
  treated as a Free website" [CF-WORKERSDEV L22] → 100 MB (inference). URL ≤ 16 KB, request headers ≤ 128 KB [CF-LIMITS
  L59–60].
- R2 single upload ≤ 5 GiB − 5 MiB; multipart ≤ 10,000 parts, 5 MiB–5 GiB per part, every part but the last ≥ 5 MiB
  [R2-LIMITS L29–32; R2-MPU-OBJECTS]. So the Worker's 100 MB is the binding cap for WebDAV PUT.
- No common WebDAV client splits uploads. RFC 9110 partial PUT (`Content-Range`) "depends on private agreements" and
  SHOULD get 400 when unsupported [RFC9110 §14.5 L6675–6687]. The one widely used extension is Nextcloud chunking v2:
  `MKCOL …/uploads/<user>/<id>` with `Destination`, chunks named 1–10000, 5 MB–5 GB each except the last,
  `OC-Total-Length`, then `MOVE …/.file` [NC-CHUNKING]; rclone's `nextcloud` vendor uses it [RCLONE-GO L708–751]. Its
  limits match R2 multipart. The IETF resumable-upload protocol is still a draft (draft-ietf-httpbis-resumable-upload-16,
  2026-11-30) [IETF-RESUMABLE].

**4.3 Streaming a PUT body into R2**

- `R2Bucket.put()` needs a stream of known length (a request body with `Content-Length`, or the readable side of a
  `FixedLengthStream`), else `TypeError: Provided readable stream must have a known length …`; "This includes a request
  body sent without Content-Length (chunked) and the readable side of a TransformStream" [R2-API L139].
  `uploadPart()` has the same rule [R2-API L231].
- Bodies without `Content-Length` are normal for WebDAV: Finder (chunked + `X-Expected-Entity-Length`) and DAVx⁵
  (chunked on HTTP/1.1; HTTP/2 bodies carry no length either) (§1, §2.3). `FixedLengthStream(n)` fixes Finder's case;
  DAVx⁵'s case must be buffered [CF-TRANSFORMSTREAM].
- The R2 binding has `head get put delete list createMultipartUpload resumeMultipartUpload` and no copy or rename
  [R2-API L130–160]. A content-addressed key (`blobs/<sha256>`) is unknown until the bytes are hashed, so a body cannot be
  streamed straight to its final key.
- R2 computes MD5 for non-multipart objects (`checksums.md5`) and verifies a caller-supplied `sha256` [R2-API L285–290,
  L428–437]; it does not compute SHA-256 itself. Writes to one key: 1 per second, more → 429 [R2-LIMITS L32].
- Memory: 128 MB per isolate, shared by all requests in it [CF-LIMITS L133–141] → buffer at most a few MiB per request.
- What works: cut the body into fixed-size chunks in the router (for example 4 MiB), buffer one chunk, hash it, `put`
  `blobs/<sha256>` with the `sha256` option, continue. This handles unknown lengths and content addressing at once, and
  fits DESIGN §4 ("writers pick chunking").

**4.4 Hashing cost and CPU limits**

- `crypto.DigestStream(alg)` is a non-standard `WritableStream` (SHA-1/256/384/512, MD5) [CF-WEBCRYPTO]; workerd hashes
  in `DigestStream::write` with `EVP_DigestUpdate` on the isolate thread [WORKERD crypto.c++ L1740–1878], so it is CPU
  time. CPU time excludes waiting on I/O [CF-LIMITS L81–90].
- `node:zlib` `crc32` is native zlib in workerd (`ZlibUtil::crc32Sync` → `crc32()`) [WORKERD zlib-util.c++ L239–241];
  it needs `nodejs_compat` [CF-NODEJS].
- Local measurement (Apple M4 Pro, Node 22.22.1, 256 MiB buffer; indicative only, Cloudflare runs other CPUs): SHA-256
  0.33 ms/MiB (64 KiB updates), WebCrypto `digest` on 4 MiB chunks 0.38 ms/MiB, MD5 1.12 ms/MiB, native CRC32 0.034
  ms/MiB, plain-JS table CRC32 1.74 ms/MiB, JS `TransformStream` pass-through 0.16 ms/MiB (64 KiB chunks); hashing a
  40-byte password 0.43 µs (sync) / 8.8 µs (WebCrypto).
- Limits: Workers Free 10 ms CPU per request; Paid 30 s default, up to 5 min; over → error 1102 [CF-LIMITS L29, L87–100].
  Estimate: on Free the router can hash roughly 10–20 MiB per request before hitting 10 ms (**UNVERIFIED**; measure on
  Cloudflare). On Paid, 100 MB costs well under a second.
- Durable Objects: the SQLite-backed limits table says "CPU per request: 30 seconds (default)", every incoming request
  resets it, and SQLite DOs exist on Free; the same page's FAQ says DOs "have the same per invocation CPU limits as any
  Workers do" [CF-DO-LIMITS L38, L59–61, L134, L203]. So hashing inside a DO might lift the Free cap; ambiguous
  (**UNVERIFIED**). Soft limit 1,000 requests/s per object [L117].

**4.5 HTTP Basic auth cost and caching**

- Cost: SHA-256 of an app password is microseconds (§4.4). Lookup by the hash means no constant-time compare is needed.
- NIST SP 800-63B-4 §3.1.2.2: look-up secrets are stored hashed with an approved hash; only secrets shorter than 112
  bits need a salted password-hashing scheme [NIST-63B]. A ≥ 128-bit app password stored as SHA-256 fits that rule by
  analogy.
- Challenge: `WWW-Authenticate: Basic realm="…", charset="UTF-8"` (UTF-8 + NFC) [RFC7617 §2.1 L271–303]. Clients resend
  Basic on every request; Finder first sends placeholder credentials and must get 401 so its prompt appears [CFWDS
  README L111].
- Caching: an isolate-memory map keyed by the SHA-256 with a short TTL (for example 60 s) bounds revocation lag. The
  Workers Rate Limiting binding only supports 10 s or 60 s periods, counted per Cloudflare location [CF-RATELIMIT
  L53, L178–179], so DESIGN's "10 failures per 15 min per IP" needs counters in the DO.

**4.6 XML parsing without DOMParser**

| Package (npm, 2026-12-16) | Namespaces | DTD / entities | Advisories |
| --- | --- | --- | --- |
| saxes 6.0.0 (ISC, last release 2022-05-17, 1 dep) | `xmlns: true` | handles only the predefined entities; DTD entity declarations ignored [SAXES README L61–70] | none found [GHSA] |
| sax 1.8.1 (BlueOak-1.0.0, released 2026-12-16, 0 deps) | `xmlns` | `strictEntities`, `maxEntityCount`; DTD entities not processed unless added [SAX README L50–59, L124–139] | none found |
| @xmldom/xmldom 0.9.12 (MIT) | yes (DOM) | — | 12 advisories published 2026-09-08 for ≤ 0.9.11 / ≤ 0.8.14 (quadratic memory, ReDoS, well-formedness bypasses) [GHSA]; used by r2-webdav (`^0.8.11`) and cloudflare_webdav_server (`^0.9.12`) |
| fast-xml-parser 5.12.1 (MIT, 6 deps) | not evaluated | — | 12 advisories 2023–2026 incl. entity-expansion DoS (GHSA-jmr7-xgp7-cmfj, GHSA-8gc5-j5rx-235r, GHSA-8r6m-32jq-jx6q) [GHSA] |
| @rgrove/parse-xml 5.2.0, txml 6.0.4 | not evaluated | parse-xml ignores DTDs [PARSE-XML README L41–43] | none found |

Request bodies are small: litmus sends at most 10 properties per PROPPATCH [LITMUS src/props.c L190]; Finder's LOCK body
is ~300 bytes [WEBDAVFS L5211–5217].

**4.7 Existing WebDAV code on Workers**

- abersheeran/r2-webdav (Apache-2.0, commit 5214e036, 2026-12-05): class 1 + 2; CI runs litmus `basic copymove props
  locks` against `wrangler dev --local`; "The `http` suite is currently excluded because local Workers runs still time
  out on the interim `Expect: 100-continue` response check" [R2WD README L42–45, litmus.yml L62–66]; PUT buffers the
  whole body (`await request.arrayBuffer()`) [src/index.ts L880–905]; files keyed by path in R2.
- bugparty/cloudflare_webdav_server (MIT, commit 2d1f8cf2, 2026-11-28): Finder- and Explorer-tested, D1 locks, 290
  tests including replayed Finder/Explorer sequences, litmus `basic copymove props locks` (100 tests); buffers chunked
  Finder PUTs after checking `X-Expected-Entity-Length` [CFWDS src/webdav-delegate.ts L679–704; README L72–77, L200].
- fanchenggang/Davflare (MIT, pushed 2026-12-15): class 1/2 at `/webdav`, litmus badge [DAVFLARE README].
- None matches Lunafold's model (DO index, content-addressed chunks, CAS commits). Reuse their quirk handling, test
  sequences and litmus CI, not their storage code.

**4.8 Routing next to the PWA's static assets**

In single-page-application mode Cloudflare serves `/index.html` for navigation requests (`Sec-Fetch-Mode: navigate`)
without running the Worker; `run_worker_first` (boolean or ≤ 100 patterns) forces the Worker first for chosen paths
[CF-SPA L22, L161–200; CF-ASSETS L70–150].

### 5. Testing

**litmus**

- notroj/litmus (GPL-2.0): latest tag 0.18 (commit 46a541de, 2026-06-28; adds optional `lockbomb`, `lockbomb-single`,
  `protected`; neon 0.37.1) [LITMUS NEWS]. Default suites `basic copymove props locks http` [configure.ac L23]; optional
  `largefile http lockbomb-single protected` [Makefile.in L37].
- Usage: `litmus [OPTIONS] URL [USERNAME PASSWORD]`; `-k/--keep-going`, `-i/--insecure`, `-q/--quiet`; env `TESTS="…"`
  picks suites; it creates a collection `litmus` under the URL; every request carries an `X-Litmus` header; a neon trace
  goes to `debug.log` [LITMUS README, litmus.in L11–42].
- Tests per suite (0.18): `basic`: options put_get put_get_utf8_segment put_no_parent put_location mkcol_over_plain
  delete delete_null delete_fragment mkcol mkcol_again delete_coll mkcol_no_parent mkcol_with_body; `copymove`: copy_init
  copy_simple copy_overwrite copy_abspath copy_nodestcoll copy_cleanup copy_coll copy_shallow move move_coll
  move_cleanup; `locks`: options precond init_locks put lock_excl discover refresh notowner_modify notowner_lock
  owner_modify copy cond_put fail_cond_put cond_put_with_not cond_put_corrupt_token complex_cond_put
  fail_complex_cond_put unlock fail_cond_put_unlocked lock_shared double_sharedlock prep_collection lock_collection
  indirect_refresh unmapped_lock; `http`: direct_connect expect100; `props`: see §1 [LITMUS src/*.c].
- Install: no Homebrew formula (`formulae.brew.sh/api/formula/litmus.json` → 404); Debian forky/sid 0.17-1,
  bookworm/trixie 0.13-5 [DEBIAN-SRC]; Ubuntu 26.04 "resolute" 0.17-1, 24.04 "noble" 0.13-5build2 [LAUNCHPAD]; Docker Hub
  `owncloud/litmus` last updated 2018-06-13 [DOCKERHUB] (stale). Official images `debian:forky-slim` and `debian:sid-slim`
  exist.
- Recipe (not run): `wrangler dev --ip 0.0.0.0 --port 8787`, then
  `docker run --rm debian:forky-slim sh -c 'apt-get update && apt-get install -y litmus && TESTS="basic copymove props
  locks" litmus -k http://host.docker.internal:8787/dav/<space>/ <user> <app-password>'`. Run `http` only against a
  deployed Worker (Expect: 100-continue issue, §4.7).

**rclone as a scripted client** (v1.76.1): on-the-fly remotes such as
`":webdav,url='http://127.0.0.1:8787/dav/<space>/',vendor=other,user=<name>,pass=<obscured>:"` [RCLONE docs.md
"Connection strings"; webdav.md L185–189 for `rclone obscure`]. Use `copyto`, `cat`, `lsf`, `mkdir`, `moveto`,
`deletefile`, and `check --download` (plain WebDAV has no hashes). `vendor=rclone` exercises `X-OC-Mtime`.

**Client replays**: cloudflare_webdav_server keeps a captured Finder session (`misc/finder_handshake_dump.txt`) and replay
tests (`test/macos.spec.ts`, `test/windows-client.spec.ts`) [CFWDS] — a model for Lunafold's unit tests.

### 6. In-browser editing on phones

- Monaco (`monaco-editor` 0.58.0, 2026-12-11): its FAQ answers "Is the editor supported in mobile browsers or mobile web
  app frameworks?" with "No." [MONACO README L104–106].
- CodeMirror 6 (`codemirror` 6.0.2, `@codemirror/view` 6.44.3 of 2026-12-10, `@codemirror/state` 6.7.6): basic setup +
  one language ≈ 400 KB minified / 135 KB gzipped; minimal setup ≈ 250 KB / 75 KB [CM-BUNDLE]. The view has explicit
  iOS and Android input handling (iOS detection, Safari 26 `preventScroll` breakage, Enter/Backspace and autocapitalize
  handling on iOS, Chrome Android key events) [CM-VIEW dist/index.js L15–32, L728–730, L4611–4746] and sets
  `spellcheck="false" autocorrect="off" autocapitalize="off" writingsuggestions="false"` on the content element
  [L8527–8530].
- Conflicts: `@codemirror/merge` 6.13.0 exports `MergeView` (side by side) and `unifiedMergeView`, plus
  `acceptChunk`/`rejectChunk` [CM-MERGE dist/index.d.ts L442].
- Save with conflict detection: keep the ETag of the opened version; save = conditional write (`If-Match` or the CAS base
  version); on 412/409 fetch the current text and show `unifiedMergeView` with overwrite / merge / save as conflict copy.
  Keep drafts in IndexedDB; `navigator.storage.persist()` exists on Safari iOS 15.2+ [BCD].

## Implications for Lunafold (changes for docs/DESIGN.md and the contracts)

1. **§9a, §4, §8: WebDAV PUT cannot "stream straight to storage" (contradicts DESIGN).** WebDAV clients send no hash,
   often no `Content-Length` (Finder, DAVx⁵), and the R2 binding can neither take a stream of unknown length nor rename
   an object. Specify instead: the router cuts PUT bodies into fixed 4 MiB chunks, buffers one at a time, hashes each with
   SHA-256, stores `blobs/<sha256>` (head first; `sha256` option on put), computes the file CRC32 with `node:zlib`
   `crc32` (enable `nodejs_compat`), then makes one CAS commit. Use `FixedLengthStream` only when a known length is
   needed. Reject `Content-Range` on PUT with 400.
2. **§8 "no hashing big bodies in the Worker" conflicts with WebDAV on Free.** Hashing costs ≈ 0.3–0.4 ms/MiB (local);
   Free allows 10 ms CPU per request, so roughly 10–20 MiB per PUT. Put the chunker behind the `FilesService` contract so
   it can run in the Worker (Paid) or in a dedicated `Ingest` Durable Object (never in `Control`), if a Free-plan test
   confirms the documented 30 s DO CPU budget. Make the cap a config value (`webdav.maxPutBytes`), default per plan after
   measuring, answer 413 above it, and document "Workers Paid for large WebDAV uploads" if the DO route fails. Browser
   uploads and in-browser edits hash on the client (WebCrypto) and need no router hashing.
3. **§9a / §15 size cap**: state the numbers: 100 MB (Free/Pro zone, and `workers.dev`), 200 MB Business, ≤ 5 GB
   Enterprise; Windows clients additionally stop at 50,000,000 bytes by default. Files above the cap reach the phone and
   laptops only through sync. Optional later: Nextcloud chunking v2 at `/dav/uploads/<user>/<id>` for rclone; that needs
   the URL shape `/dav/files/<user>/<space>/…` (COULD; decide the URL shape now if it is wanted).
4. **§9a OPTIONS and headers**: `/dav/*` answers `DAV: 1, 2`, `MS-Author-Via: DAV`, `Allow`, also without credentials
   (Finder probes first); `/` and the PWA never send `DAV`. Do not advertise Microsoft extensions.
5. **§9a PROPFIND**: Depth 0 and 1; `infinity` and a missing Depth → 403 `propfind-finite-depth`. Live props:
   `resourcetype getcontentlength getlastmodified` (HTTP-date) `getetag getcontenttype creationdate supportedlock
   lockdiscovery`, `displayname` = name, RFC 4331 `quota-used-bytes` / `quota-available-bytes` on collections (Finder
   asks). Keep a 1-level listing compact: Windows refuses more than 1,000,000 bytes of properties per collection.
6. **§9a / §4 ETag**: define the strong ETag as a hash of the content identity (chunk-hash list + size), quoted, unchanged
   by metadata-only changes; send it on GET/HEAD/PUT/PROPFIND; GET honours `Range` + `If-Match` (DAVx⁵ random reads).
7. **§4 per-file locks → WebDAV locks (DESIGN fields are too thin)**: add `token` (`urn:uuid:` from
   `crypto.randomUUID()`), `scope` (exclusive | shared), `depth` (0 | infinity, prefix match for collections),
   `owner` (raw XML), `timeoutS`, `root`. Default timeout 600 s (what Finder requests; it refreshes every 300 s), max
   3600 s, `Infinite` clamped. Accept unbracketed `Lock-Token` (Windows). LOCK on an unmapped URL → 201 and a provisional
   empty entry visible to WebDAV but not synced to devices until the first PUT, dropped if the lock lapses without a PUT
   (deliberate deviation from RFC 4918 §7.3's SHOULD; litmus only checks the 201). Commits from other devices to a path
   under someone else's WebDAV lock get 423; the syncer keeps its change pending and turns it into a conflict copy if the
   path changed meanwhile.
8. **§9a "every WebDAV write is an ordinary CAS commit" needs a base version for unconditional PUTs.** Proposal: base =
   `If-Match` ETag (strict 412 on mismatch); else the version at LOCK time when the PUT carries this device's lock token;
   else the ETag this app password last saw for the path (recorded on GET/HEAD/PROPFIND, 24 h TTL); else current (plain
   overwrite, old version kept in history). When the base is stale, store the upload as a conflict copy and answer 201,
   so a phone edit racing an agent edit (PLAN chaos test, Agent 3) never loses either side.
9. **§9a PROPPATCH is not "minimal" if litmus `props` must pass**: store dead properties (namespace, name, raw XML value;
   cap per entry, for example 32 props / 4 KiB) in the DO, copy/move them with entries, 403 for protected props, 424 for
   the rest of an atomic batch. Optionally map `Z:Win32LastModifiedTime` to the entry mtime.
10. **§4 ignore rules / §9a client litter**: add AppleDouble `._*` next to `.DS_Store` in the built-in ignore list; the
    WebDAV layer stores these per space without syncing them, answers 404 fast for missing ones, and DELETE of a missing
    `._*` → 204 so Finder's "Replace" works.
11. **§4 mass-delete guard via WebDAV**: a collection DELETE over the threshold → 403 with an explanation and a pending
    confirmation in the web page (WebDAV clients cannot confirm).
12. **§11 auth details**: Basic realm with `charset="UTF-8"`; app passwords looked up by SHA-256 (NIST look-up-secret
    rule); isolate cache ≤ 60 s; failure counters in the DO (the Rate Limiting binding cannot express 15 minutes); `/dav/`
    ignores cookies and sends no CORS headers. `/dav/` shares the PWA's origin, so GET responses for active types (HTML,
    SVG, XML, JS) need `Content-Security-Policy: sandbox`, `X-Content-Type-Options: nosniff` and
    `Content-Disposition: attachment` (RFC 4918 §20.8 "Hosting Malicious Content").
13. **§8 routing**: `run_worker_first` must list `/dav/*` (and the API paths), because SPA mode answers navigations
    without the Worker. Use a dedicated XML parser path: reject `<!DOCTYPE`/`<!ENTITY` with 400, cap XML bodies at
    64 KiB, parse with saxes (or sax 1.8.1) in strict namespace mode; avoid @xmldom/xmldom ≤ 0.9.11 and fast-xml-parser.
14. **§9a phones (and PLAN's note)**: Documents (Readdle) and Solid Explorer are in-app WebDAV clients; neither
    documents letting other apps open and save Lunafold files. Setup step 7 should suggest Owlfiles or WebDAV Manager
    (iOS, Files integration) and Owlfiles or DAVx⁵ (Android, SAF). The native apps in PLAN's "Later" remain the real fix.
15. **§9a open in app**: drop `ms-excel:ofe|u|<url>` for phones (Microsoft 365 mobile needs WOPI + Cloud Storage Partner
    Program); keep it as a desktop COULD. Android: `share_target` (POST multipart) + `navigator.share({files})`; iOS:
    `navigator.share({files})` or download, Preview/Office, then "Replace with new version". The baseline stays; record
    the downloaded version id so "replace" is CAS-checked.
16. **§9 in-browser editing**: CodeMirror 6 (Monaco is unsupported on mobile); budget ≈ 75–135 KB gzipped; conflicts via
    `@codemirror/merge`. Make the "editing lock while open" informational (presence), not a blocking lock: a phone left
    open would otherwise stall the agent's syncs. Save = CAS against the opened version.
17. **§14 testing**: no maintained litmus image and no Homebrew formula → Debian forky/sid litmus 0.17-1 in Docker (or
    build 0.18); run `basic copymove props locks` against `wrangler dev`, `http` against a deployed Worker; rclone 1.76.1
    scripted; replay captured Finder and Windows sequences in unit tests; a deploy smoke test that sends PROPFIND, LOCK,
    MKCOL, MOVE with Finder's, Windows', rclone's and DAVx⁵'s User-Agents to `workers.dev` (BIC, §4.1).
18. **§9a desktop**: Windows Explorer is best effort (WebClient deprecated and off by default); recommend rclone or
    Cyberduck on Windows.

## Open risks and unknowns

- Cloudflare edge pass-through of PROPFIND/PROPPATCH/MKCOL/LOCK/UNLOCK/MOVE/COPY to a Worker, and of chunked request
  bodies (with the 100 MB limit enforced on them): not documented; not tested here.
- Browser Integrity Check on `workers.dev` may answer 1010 to some WebDAV clients' User-Agents; the blocked list is not
  documented. A custom domain with BIC off may be required for WebDAV.
- CPU per MiB for SHA-256 on Cloudflare hardware, and whether Free-plan Durable Objects really get 30 s CPU per request
  (the DO limits page contradicts itself).
- iOS 27 Files "Connect to Server": no Apple statement of the protocols; confirm on a device that WebDAV is absent.
- Third-party apps (Owlfiles, WebDAV Manager, FE File Explorer, DAVx⁵): LOCK and `If-Match` use, behaviour on 412/423/
  507, Office save-back through them, and whether Office for Android opens SAF documents in `rw` mode (DAVx⁵ rejects
  `rw`). Owlfiles' App Store text and pricing page disagree on whether "Edit With" needs Pro.
- Office mobile with a plain HTTPS/WebDAV URL (`ofe`): auth and save-back undocumented. Office for Mac and WebDAV: not
  checked.
- Finder: effect of refusing or diverting `._*` writes; Unicode normalization of names sent by clients (webdavfs does no
  NFC/NFD conversion in its URL code; DESIGN normalizes to NFC, so lookups must normalize too).
- litmus `http` (`expect100`) under local workerd times out (two projects report it); behaviour on a deployed Worker
  unknown.
- Windows may drop the WebClient service in a future release.
- Chrome Android 132+ file-handle flow and Shortcuts header support: untested.
- Request storms: Finder issues many PROPFINDs; each needs the `Control` DO (soft limit 1,000 requests/s per object).

## Sources

All retrieved 2026-12-16.

- [RFC4918] RFC 4918, https://www.rfc-editor.org/rfc/rfc4918.txt. [RFC9110] RFC 9110,
  https://www.rfc-editor.org/rfc/rfc9110.txt. [RFC4331] RFC 4331, https://www.rfc-editor.org/rfc/rfc4331.txt.
  [RFC7617] RFC 7617, https://www.rfc-editor.org/rfc/rfc7617.txt.
- [WEBDAVFS] github.com/apple-oss-distributions/webdavfs, tag `webdavfs-403.100.1`: `mount.tproj/webdav_network.c`,
  `webdav_parse.c`, `webdavd.h`, `webdav_agent.c`.
- [MS-REDIRECTOR] https://learn.microsoft.com/en-us/iis/publish/using-webdav/using-the-webdav-redirector (updated
  2025-12-20). [MS-DEPRECATED] https://learn.microsoft.com/en-us/windows/whats-new/deprecated-features (updated
  2026-12-14). [MS-DEPRECATED-SRV]
  https://learn.microsoft.com/en-us/windows-server/get-started/removed-deprecated-features-windows-server.
  [MS-WDVME] https://learn.microsoft.com/en-us/openspecs/sharepoint_protocols/ms-wdvme/23aa2795-9b78-44dc-8c57-dd252d591424.
  [MS-WDV] https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-wdv/d5bbe830-800d-440a-a5fc-e2278f0a9a85.
  [MS-QA-4GB] https://learn.microsoft.com/en-us/answers/questions/2260796/ (community answer).
  [MS-OFFICE-URI] https://learn.microsoft.com/en-us/office/client-developer/office-uri-schemes (2022-06-28).
  [MS-M365-MOBILE]
  https://learn.microsoft.com/en-us/microsoft-365/cloud-storage-partner-program/mobile/scenarios/from-app.
  [MS-CSPP-MOBILE] https://learn.microsoft.com/en-us/microsoft-365/cloud-storage-partner-program/mobile/.
- [SABRE] github.com/sabre-io/sabre.io at a1027f28a6 (2026-12-04): `source/dav/clients/windows.md`, `finder.md`,
  `msoffice.md`, `cyberduck.md`.
- [APPLE-IPHONE-SERVER] https://support.apple.com/guide/iphone/iphe9aff429a/ios (iOS 27).
  [APPLE-FILES-VIEW] …/find-and-view-files-and-folders-iphe4bff8827/27/ios/27. [APPLE-PREVIEW]
  …/get-started-with-preview-on-iphone-iph7239ea3b5/27/ios/27. [APPLE-ANNOTATE] …/annotate-a-pdf-or-image-iph73ca5c8e6/27/ios/27.
  [APPLE-DOWNLOAD-PDF] …/download-a-pdf-ipha9ed5131c/27/ios/27. [APPLE-WEBAPP] …/open-as-web-app-iphea86e5236/27/ios/27
  (all under https://support.apple.com/guide/iphone/). [APPLE-MAC-SERVERS]
  https://support.apple.com/guide/mac-help/servers-shared-computers-connect-mac-mchlp3015/mac.
  [APPLE-SHORTCUTS-API] https://support.apple.com/guide/shortcuts/request-your-first-api-apd58d46713f/ios.
- [ITUNES] https://itunes.apple.com/lookup?id=510282524,364901807&country=us and
  https://itunes.apple.com/search?term=webdav&entity=software&country=us&limit=60.
- [OWL-IOS-EDIT] https://www.skyjos.com/en/owlfiles/guide/ios/document-editing/. [OWL-ANDROID-EDIT]
  https://www.skyjos.com/en/owlfiles/guide/android/document-editing/. [OWL-PRICING]
  https://www.skyjos.com/en/owlfiles/pricing/.
- [READDLE-SYNC] https://support.readdle.com/documents/synchronization/sync-files-using-cloud-storage and
  …/sync-a-folder-from-cloud-storage. [READDLE-FILESAPP]
  https://support.readdle.com/documents/view-and-manage-your-files/access-your-device-files-via-the-files-app-folder.
- Google Play listings (en_US): [PLAY-OWL] com.skyjos.apps.fileexplorerfree, [PLAY-SOLID] pl.solidexplorer2, [PLAY-CX]
  com.cxinventor.file.explorer, [PLAY-MF] me.zhanghai.android.files, at.bitfire.davdroid. [SOLID-FAQ]
  https://neatbytes.com/solidexplorer/index.php/solid-explorer-faq/.
- [DAVX5] github.com/bitfireAT/davx5-ose tag `v4.5.23-ose`: `core/src/main/kotlin/at/bitfire/davdroid/webdav/`
  (`DavDocumentsProvider.kt`, `operation/OpenDocumentOperation.kt`, `StreamingFileDescriptor.kt`,
  `RandomAccessCallback.kt`). [DAVX5-MANUAL] https://manual.davx5.com/webdav_mounts.html (last updated 2026-10-29).
- [MF-MANIFEST] github.com/zhanghai/MaterialFiles `master` (pushed 2026-10-15), `app/src/main/AndroidManifest.xml`;
  issues #680, #1673.
- [RCLONE] github.com/rclone/rclone tag `v1.76.1`: `docs/content/webdav.md`, `docs/content/docs.md`; [RCLONE-GO]
  `backend/webdav/webdav.go`.
- [NC-CHUNKING] https://docs.nextcloud.com/server/latest/developer_manual/client_apis/WebDAV/chunking.html.
  [IETF-RESUMABLE] https://datatracker.ietf.org/doc/draft-ietf-httpbis-resumable-upload/ (rev 16, 2026-11-30).
- Cloudflare (markdown via `<page>/index.md`): [CF-LIMITS] https://developers.cloudflare.com/workers/platform/limits/;
  [CF-WORKERSDEV] …/workers/configuration/routing/workers-dev/; [CF-REQUEST] …/workers/runtime-apis/request/;
  [CF-WEBCRYPTO] …/workers/runtime-apis/web-crypto/; [CF-TRANSFORMSTREAM] …/workers/runtime-apis/streams/transformstream/;
  [CF-NODEJS] …/workers/runtime-apis/nodejs/; [CF-RATELIMIT] …/workers/runtime-apis/bindings/rate-limit/; [CF-SPA]
  …/workers/static-assets/routing/single-page-application/; [CF-ASSETS] …/workers/static-assets/binding/; [R2-API]
  …/r2/api/workers/workers-api-reference/; [R2-LIMITS] …/r2/platform/limits/; [R2-MPU-OBJECTS]
  …/r2/objects/multipart-objects/; [CF-DO-LIMITS] …/durable-objects/platform/limits/ (all under
  https://developers.cloudflare.com). Docs search `/.well-known/search?q=WebDAV` and `?q=PROPFIND`: no results.
- [WORKERD] github.com/cloudflare/workerd tag `v1.20261216.1`: `src/workerd/api/node/zlib-util.c++`,
  `src/workerd/api/crypto/crypto.c++`. [KJ-HTTP] github.com/capnproto/capnproto branch `v2` at 6a9e65c21896,
  `c++/src/kj/compat/http.h`.
- [R2WD] github.com/abersheeran/r2-webdav at 5214e036 (2026-12-05). [CFWDS] github.com/bugparty/cloudflare_webdav_server
  at 2d1f8cf2 (2026-11-28). [DAVFLARE] github.com/fanchenggang/Davflare README (2026-12-15).
- [LITMUS] github.com/notroj/litmus `master` at 58c1c68e (2026-08-01), tag 0.18 at 46a541de. [DEBIAN-SRC]
  https://sources.debian.org/api/src/litmus/. [LAUNCHPAD] Launchpad API `getPublishedSources?source_name=litmus`.
  [DOCKERHUB] https://hub.docker.com/v2/repositories/owncloud/litmus/. Homebrew: https://formulae.brew.sh/api/formula/litmus.json (404).
- [BCD] `@mdn/browser-compat-data` 8.1.13 (2026-12-10), `data.json`. [MDN-SHARE-TARGET] github.com/mdn/content `main`,
  `files/en-us/web/progressive_web_apps/manifest/reference/share_target/index.md`. [CHROME-SHARE-TARGET]
  https://developer.chrome.com/docs/capabilities/web-apis/web-share-target.
- [CM-VIEW] `@codemirror/view` 6.44.3 `dist/index.js`; [CM-MERGE] `@codemirror/merge` 6.13.0; [CM-BUNDLE]
  https://codemirror.net/examples/bundle/; [MONACO] github.com/microsoft/monaco-editor `main` README.md; npm versions
  from `npm view`.
- [SAXES] saxes 6.0.0, [SAX] sax 1.8.1, [PARSE-XML] @rgrove/parse-xml 5.2.0 (npm tarball READMEs); [GHSA] GitHub advisory database
  (`/advisories?ecosystem=npm&affects=<package>`).
- [NIST-63B] NIST SP 800-63B-4, https://pages.nist.gov/800-63-4/sp800-63b.html §3.1.2.2.
- Local benchmark: `/private/tmp/claude-501/s/853416228596/scratchpad/contracts-r2/research-webdav/scripts/bench.mjs`
  (Apple M4 Pro, Node 22.22.1).
