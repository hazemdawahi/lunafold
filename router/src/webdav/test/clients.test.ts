// webdav.md §11: replayed request sequences of Finder, Windows WebClient, rclone and DAVx⁵.
import { describe, expect, it } from "vitest";
import { Bed, lockTokenOf, multistatus, PRINCIPALS, propText, SPACE } from "./bed.ts";

const FINDER = { "User-Agent": "WebDAVFS/3.0.0 (03008000) Darwin/24.0.0 (arm64)" };
const WINDOWS = { "User-Agent": "Microsoft-WebDAV-MiniRedir/10.0.22631" };
const RCLONE = { "User-Agent": "rclone/v1.69.1" };
const DAVX5 = { "User-Agent": "DAVx5/4.4.2-ose (2024/07/09; dav4jvm; okhttp/4.12.0) Android/14" };

const chunked = (text: string) =>
  new ReadableStream<Uint8Array>({
    start(c) {
      const bytes = new TextEncoder().encode(text);
      for (let i = 0; i < bytes.length; i += 3) c.enqueue(bytes.slice(i, i + 3));
      c.close();
    },
  });

describe("macOS Finder", () => {
  it("mounts, saves a document under a lock with refreshes, and writes AppleDouble files", async () => {
    const bed = new Bed();
    expect((await bed.dav("OPTIONS", "/dav/", { user: null, headers: FINDER })).headers.get("DAV")).toBe("1, 2");
    expect((await bed.dav("PROPFIND", "/dav/", { user: null, headers: { ...FINDER, Depth: "0" } })).status).toBe(401);
    const finderProps =
      '<?xml version="1.0" encoding="utf-8"?><D:propfind xmlns:D="DAV:"><D:prop><D:getlastmodified/><D:getcontentlength/>' +
      "<D:creationdate/><D:resourcetype/></D:prop></D:propfind>";
    expect((await bed.dav("PROPFIND", "/dav/docs/", { headers: { ...FINDER, Depth: "1" }, body: finderProps })).status).toBe(207);

    // Copy-in: an empty placeholder, a lock, the content in a chunked PUT, the AppleDouble file, unlock.
    expect((await bed.dav("PUT", "/dav/docs/Report.docx", { headers: { ...FINDER, "Content-Length": "0" }, body: "" })).status).toBe(201);
    const lock = await bed.lockResponse("/dav/docs/Report.docx", {
      depth: "0",
      timeout: "Second-600",
      owner: "<D:href>http://www.apple.com/webdav_fs/</D:href>",
      headers: FINDER,
    });
    expect(lock.status).toBe(200);
    const token = lockTokenOf(lock);
    const put = await bed.dav("PUT", "/dav/docs/Report.docx", {
      headers: { ...FINDER, "X-Expected-Entity-Length": "12", If: `(<${token}>)` },
      body: chunked("docx content"),
    });
    expect(put.status).toBe(204);
    bed.now += 300_000;
    expect((await bed.dav("LOCK", "/dav/docs/Report.docx", { headers: { ...FINDER, If: `(<${token}>)`, Timeout: "Second-600" } })).status).toBe(200);
    expect((await bed.dav("PUT", "/dav/docs/._Report.docx", { headers: FINDER, body: "appledouble" })).status).toBe(201);
    expect((await bed.dav("PUT", "/dav/docs/.DS_Store", { headers: FINDER, body: "ds" })).status).toBe(201);
    expect((await bed.dav("UNLOCK", "/dav/docs/Report.docx", { headers: { ...FINDER, "Lock-Token": `<${token}>` } })).status).toBe(204);
    expect(await bed.content("Report.docx")).toBe("docx content");

    // "Replace": Finder deletes AppleDouble files that may not exist.
    expect((await bed.dav("DELETE", "/dav/docs/._Other.docx", { headers: FINDER })).status).toBe(204);
  });
});

describe("Windows WebClient", () => {
  it("lists with its own properties, saves under a lock, stores Win32 properties and unlocks without brackets", async () => {
    const bed = new Bed();
    await bed.seed("Budget.xlsx", "v1", PRINCIPALS.a);
    const winProps =
      '<?xml version="1.0" encoding="utf-8" ?><D:propfind xmlns:D="DAV:"><D:prop><D:name/><D:parentname/><D:href/><D:ishidden/>' +
      "<D:isreadonly/><D:getcontenttype/><D:contentclass/><D:getcontentlanguage/><D:creationdate/><D:lastaccessed/>" +
      "<D:getlastmodified/><D:getcontentlength/><D:iscollection/><D:isstructureddocument/><D:defaultdocument/>" +
      "<D:displayname/><D:isroot/><D:resourcetype/></D:prop></D:propfind>";
    const ms = await multistatus(await bed.dav("PROPFIND", "/dav/docs/", { headers: { ...WINDOWS, Depth: "1" }, body: winProps }));
    const file = ms.find((r) => r.href === "/dav/docs/Budget.xlsx")!;
    expect(propText(file, "{DAV:}getcontenttype")).toBe("application/vnd.openxmlformats-officedocument.spreadsheetml.sheet");
    expect(file.props.get("{DAV:}ishidden")!.status).toBe(404);

    const lock = await bed.lockResponse("/dav/docs/Budget.xlsx", { depth: "0", timeout: "Second-3600", owner: "<D:href>DESKTOP\\user</D:href>", headers: WINDOWS });
    const token = lockTokenOf(lock);
    expect((await bed.dav("PUT", "/dav/docs/Budget.xlsx", { headers: { ...WINDOWS, If: `(<${token}>)` }, body: "v2" })).status).toBe(204);
    const win32 =
      '<?xml version="1.0" encoding="utf-8" ?><D:propertyupdate xmlns:D="DAV:" xmlns:Z="urn:schemas-microsoft-com:"><D:set><D:prop>' +
      "<Z:Win32CreationTime>Wed, 01 Jan 2025 00:00:00 GMT</Z:Win32CreationTime><Z:Win32LastAccessTime>Wed, 01 Jan 2025 00:00:00 GMT</Z:Win32LastAccessTime>" +
      "<Z:Win32LastModifiedTime>Wed, 01 Jan 2025 00:00:00 GMT</Z:Win32LastModifiedTime><Z:Win32FileAttributes>00000020</Z:Win32FileAttributes>" +
      "</D:prop></D:set></D:propertyupdate>";
    const patch = await multistatus(await bed.dav("PROPPATCH", "/dav/docs/Budget.xlsx", { headers: { ...WINDOWS, If: `(<${token}>)` }, body: win32 }));
    expect([...patch[0]!.props.values()].every((p) => p.status === 200)).toBe(true);
    expect((await bed.dav("UNLOCK", "/dav/docs/Budget.xlsx", { headers: { ...WINDOWS, "Lock-Token": token } })).status).toBe(204);
    expect(await bed.content("Budget.xlsx")).toBe("v2");
  });
});

describe("rclone", () => {
  it("syncs a tree without locks: MKCOL, PUT with X-OC-Mtime, listing, MOVE, DELETE", async () => {
    const bed = new Bed();
    expect((await bed.dav("MKCOL", "/dav/docs/backup/", { headers: RCLONE })).status).toBe(201);
    const put = await bed.dav("PUT", "/dav/docs/backup/photo.jpg", { headers: { ...RCLONE, "X-OC-Mtime": "1735689600", "Content-Type": "image/jpeg" }, body: "jpeg" });
    expect(put.status).toBe(201);
    expect(put.headers.get("X-OC-Mtime")).toBe("accepted");
    const rcloneProps =
      '<?xml version="1.0"?><d:propfind xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="http://nextcloud.org/ns"><d:prop>' +
      "<d:displayname /><d:getlastmodified /><d:getcontentlength /><d:resourcetype /><d:getcontenttype /><oc:checksums /><oc:permissions />" +
      "</d:prop></d:propfind>";
    const ms = await multistatus(await bed.dav("PROPFIND", "/dav/docs/backup/", { headers: { ...RCLONE, Depth: "1" }, body: rcloneProps }));
    const photo = ms.find((r) => r.href === "/dav/docs/backup/photo.jpg")!;
    expect(propText(photo, "{DAV:}getlastmodified")).toBe("Wed, 01 Jan 2025 00:00:00 GMT");
    expect(propText(photo, "{DAV:}getcontenttype")).toBe("image/jpeg");
    expect(photo.props.get("{http://owncloud.org/ns}checksums")!.status).toBe(404);
    expect((await bed.dav("MOVE", "/dav/docs/backup/photo.jpg", { headers: { ...RCLONE, Destination: "https://router.test/dav/docs/backup/renamed.jpg", Overwrite: "T" } })).status).toBe(201);
    expect((await bed.dav("DELETE", "/dav/docs/backup/renamed.jpg", { headers: RCLONE })).status).toBe(204);
  });
});

describe("DAVx⁵", () => {
  it("uploads chunked without length or If-Match and reads with ranged GETs pinned by If-Match", async () => {
    const bed = new Bed();
    expect((await bed.dav("PUT", "/dav/docs/scan.pdf", { headers: DAVX5, body: chunked("%PDF-1.4 scan") })).status).toBe(201);
    const etag = (await bed.stat("scan.pdf"))!.etag!;
    const part = await bed.dav("GET", "/dav/docs/scan.pdf", { headers: { ...DAVX5, Range: "bytes=0-3", "If-Match": etag } });
    expect(part.status).toBe(206);
    expect(new TextDecoder().decode(await part.arrayBuffer())).toBe("%PDF");
    // The laptop changes the file; the pinned ranged read fails instead of mixing versions.
    await bed.seed("scan.pdf", "%PDF-1.4 edited");
    expect((await bed.dav("GET", "/dav/docs/scan.pdf", { headers: { ...DAVX5, Range: "bytes=4-7", "If-Match": etag } })).status).toBe(412);
    // A re-upload after the laptop's edit keeps both versions (implied base from the GET above).
    const res = await bed.dav("PUT", "/dav/docs/scan.pdf", { headers: DAVX5, body: chunked("%PDF-1.4 phone") });
    expect(res.status).toBe(201);
    expect(res.headers.get("Location")).toContain("conflict");
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "scan.pdf")).toBe(etag);
  });
});
