// webdav.md §4 (live and dead properties) and §5 (PROPFIND).
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import { Bed, multistatus, OWNER, propfindBody, proppatchBody, propText, SPACE, xmlKids } from "./bed.ts";

const NS = "http://example.com/neon/litmus/";
const setProps = (props: string) => proppatchBody(`<D:set><D:prop>${props}</D:prop></D:set>`);

describe("PROPFIND (webdav.md §5)", () => {
  it("needs Depth 0 or 1: infinity or none → 403 propfind-finite-depth, junk → 400", async () => {
    const bed = new Bed();
    for (const headers of [{}, { Depth: "infinity" }] as Record<string, string>[]) {
      const res = await bed.dav("PROPFIND", "/dav/docs/", { headers });
      expect(res.status).toBe(403);
      expect(await res.text()).toContain("<D:propfind-finite-depth/>");
    }
    expect((await bed.dav("PROPFIND", "/dav/docs/", { headers: { Depth: "2" } })).status).toBe(400);
  });

  it("refuses malformed bodies (litmus propfind_invalid, propfind_invalid2) and oversized ones", async () => {
    const bed = new Bed();
    const run = (body: string) => bed.dav("PROPFIND", "/dav/docs/", { headers: { Depth: "0" }, body });
    expect((await run("<foo>")).status).toBe(400);
    expect((await run('<?xml version="1.0"?><D:propfind xmlns:D="DAV:"><D:prop><bar:foo xmlns:bar=""/></D:prop></D:propfind>')).status).toBe(400);
    expect((await run('<!DOCTYPE x [<!ENTITY a "b">]><D:propfind xmlns:D="DAV:"><D:allprop/></D:propfind>')).status).toBe(400);
    expect((await run('<D:propfind xmlns:D="DAV:"/>')).status).toBe(400);
    expect((await run('<D:propfind xmlns:D="DAV:"><D:allprop/><D:propname/></D:propfind>')).status).toBe(400);
    expect((await run(propfindBody("<D:allprop/>" + " ".repeat(DEFAULTS.webdavXmlBodyMaxBytes)))).status).toBe(413);
  });

  it("returns the live properties of a file for allprop (empty body), without quota properties", async () => {
    const bed = new Bed();
    const entry = await bed.seed("notes/report.pdf", "%PDF-1.7", undefined, { mtimeMs: Date.UTC(2025, 4, 6, 7, 8, 9, 500) });
    const [r] = await multistatus(await bed.dav("PROPFIND", "/dav/docs/notes/report.pdf", { headers: { Depth: "0" } }));
    expect(r!.href).toBe("/dav/docs/notes/report.pdf");
    expect(propText(r!, "{DAV:}getcontentlength")).toBe("8");
    expect(propText(r!, "{DAV:}getcontenttype")).toBe("application/pdf");
    expect(propText(r!, "{DAV:}getetag")).toBe(entry.etag);
    expect(propText(r!, "{DAV:}getlastmodified")).toBe("Tue, 06 May 2025 07:08:09 GMT");
    expect(propText(r!, "{DAV:}creationdate")).toBe("2025-05-06T07:08:09Z");
    expect(propText(r!, "{DAV:}displayname")).toBe("report.pdf");
    expect(propText(r!, "{DAV:}resourcetype")).toBe("");
    expect(xmlKids(r!.props.get("{DAV:}supportedlock")!.el)).toHaveLength(2);
    expect(propText(r!, "{DAV:}lockdiscovery")).toBe("");
    expect(r!.props.has("{DAV:}quota-used-bytes")).toBe(false);
    expect(r!.props.has("{DAV:}quota-available-bytes")).toBe(false);
  });

  it("describes collections and the space root, quota only when asked by name", async () => {
    const bed = new Bed();
    await bed.seed("dir/a.txt", "12345");
    const [root] = await multistatus(await bed.dav("PROPFIND", "/dav/docs", { headers: { Depth: "0" } }));
    expect(root!.href).toBe("/dav/docs/");
    expect(propText(root!, "{DAV:}displayname")).toBe("Docs");
    const [dir] = await multistatus(await bed.dav("PROPFIND", "/dav/docs/dir", { headers: { Depth: "0" } }));
    expect(dir!.href).toBe("/dav/docs/dir/");
    expect(xmlKids(dir!.props.get("{DAV:}resourcetype")!.el)[0]!.local).toBe("collection");
    expect(propText(dir!, "{DAV:}getcontenttype")).toBe("httpd/unix-directory");
    expect(dir!.props.has("{DAV:}getetag")).toBe(false);
    expect(dir!.props.has("{DAV:}getcontentlength")).toBe(false);
    const named = await multistatus(
      await bed.dav("PROPFIND", "/dav/docs/dir/", {
        headers: { Depth: "0" },
        body: propfindBody("<D:prop><D:quota-used-bytes/><D:quota-available-bytes/><D:getetag/><x:nope xmlns:x='urn:x'/></D:prop>"),
      }),
    );
    const space = (await bed.files.listSpaces(OWNER)).find((s) => s.spaceId === SPACE)!;
    expect(propText(named[0]!, "{DAV:}quota-used-bytes")).toBe(String(space.totalBytes));
    expect(propText(named[0]!, "{DAV:}quota-available-bytes")).toBe(String(DEFAULTS.webdavQuotaAvailableBytes));
    expect(named[0]!.props.get("{DAV:}getetag")!.status).toBe(404);
    expect(named[0]!.props.get("{urn:x}nope")!.status).toBe(404);
    const withInclude = await multistatus(
      await bed.dav("PROPFIND", "/dav/docs/", { headers: { Depth: "0" }, body: propfindBody("<D:allprop/><D:include><D:quota-used-bytes/></D:include>") }),
    );
    expect(withInclude[0]!.props.get("{DAV:}quota-used-bytes")!.status).toBe(200);
    expect(withInclude[0]!.props.has("{DAV:}quota-available-bytes")).toBe(false);
  });

  it("lists members of all list pages at Depth 1, leaving out symlinks and showing lock-null resources as empty files", async () => {
    const bed = new Bed();
    for (let i = 0; i < 3; i++) await bed.seed(`d/f${i}.txt`, "x");
    await bed.seedDir("d/sub");
    await bed.seedSymlink("d/link", "f0.txt");
    await bed.lock("/dav/docs/d/pending.docx", { depth: "0" });
    const ms = await multistatus(await bed.dav("PROPFIND", "/dav/docs/d/", { headers: { Depth: "1" } }));
    expect(ms.map((r) => r.href)).toEqual(["/dav/docs/d/", "/dav/docs/d/sub/", "/dav/docs/d/f0.txt", "/dav/docs/d/f1.txt", "/dav/docs/d/f2.txt", "/dav/docs/d/pending.docx"]);
    const pending = ms[5]!;
    expect(propText(pending, "{DAV:}getcontentlength")).toBe("0");
    expect(pending.props.has("{DAV:}getetag")).toBe(false);
    expect((await bed.dav("PROPFIND", "/dav/docs/d/link", { headers: { Depth: "0" } })).status).toBe(404);
    expect((await bed.dav("PROPFIND", "/dav/docs/d/missing", { headers: { Depth: "0" } })).status).toBe(404);
  });

  it("answers propname with names only, live and dead", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: setProps(`<z:color xmlns:z="urn:z">red</z:color>`) });
    const [r] = await multistatus(await bed.dav("PROPFIND", "/dav/docs/a.txt", { headers: { Depth: "0" }, body: propfindBody("<D:propname/>") }));
    expect([...r!.props.keys()]).toEqual(expect.arrayContaining(["{DAV:}getetag", "{DAV:}resourcetype", "{urn:z}color", "{DAV:}lockdiscovery"]));
    expect(r!.props.get("{urn:z}color")!.el.children).toEqual([]);
  });

  it("shows enforced locks in lockdiscovery with the token only for the holder", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0", owner: "<D:href>mailto:a@example.com</D:href>", timeout: "Second-600" });
    const body = propfindBody("<D:prop><D:lockdiscovery/></D:prop>");
    const mine = await (await bed.dav("PROPFIND", "/dav/docs/a.txt", { headers: { Depth: "0" }, body })).text();
    expect(mine).toContain(`<D:locktoken><D:href>${token}</D:href></D:locktoken>`);
    expect(mine).toContain("<D:timeout>Second-600</D:timeout>");
    expect(mine).toContain("<D:lockroot><D:href>/dav/docs/a.txt</D:href></D:lockroot>");
    expect(mine).toContain('<D:owner><D:href xmlns:D="DAV:">mailto:a@example.com</D:href></D:owner>');
    const theirs = await (await bed.dav("PROPFIND", "/dav/docs/a.txt", { user: "b", headers: { Depth: "0" }, body })).text();
    expect(theirs).toContain("<D:activelock>");
    expect(theirs).not.toContain(token);
  });
});

describe("the /dav root", () => {
  it("lists the spaces as collections with their names and a read-only root", async () => {
    const bed = new Bed();
    const ms = await multistatus(await bed.dav("PROPFIND", "/dav", { headers: { Depth: "1" } }));
    expect(ms.map((r) => r.href)).toEqual(["/dav/", "/dav/docs/", "/dav/other/"]);
    expect(propText(ms[0]!, "{DAV:}displayname")).toBe("Lunafold");
    expect(propText(ms[0]!, "{DAV:}supportedlock")).toBe("");
    expect(propText(ms[1]!, "{DAV:}displayname")).toBe("Docs");
    expect(propText(ms[2]!, "{DAV:}displayname")).toBe("Other things");
    const get = await bed.dav("GET", "/dav/");
    expect(get.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(await get.text()).toBe("docs\nother\n");
  });
});

describe("PROPPATCH (webdav.md §4.2)", () => {
  it("sets and removes in document order and returns the values on PROPFIND (litmus propset, propget, propremoveset)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const patch = proppatchBody(
      `<D:set><D:prop><t:p1 xmlns:t="${NS}">one</t:p1><t:p2 xmlns:t="${NS}">two</t:p2></D:prop></D:set>` +
        `<D:remove><D:prop><t:p1 xmlns:t="${NS}"/></D:prop></D:remove>` +
        `<D:set><D:prop><t:p1 xmlns:t="${NS}">again</t:p1></D:prop></D:set>`,
    );
    const res = await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: patch });
    expect(res.status).toBe(207);
    const [r] = await multistatus(res);
    expect(r!.props.get(`{${NS}}p1`)!.status).toBe(200);
    const [got] = await multistatus(
      await bed.dav("PROPFIND", "/dav/docs/a.txt", { headers: { Depth: "0" }, body: propfindBody(`<D:prop><t:p1 xmlns:t="${NS}"/><t:p2 xmlns:t="${NS}"/></D:prop>`) }),
    );
    expect(propText(got!, `{${NS}}p1`)).toBe("again");
    expect(propText(got!, `{${NS}}p2`)).toBe("two");
    // Removing a property that does not exist succeeds (litmus propdeletes twice).
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: proppatchBody(`<D:remove><D:prop><t:zz xmlns:t="${NS}"/></D:prop></D:remove>`) })).status).toBe(207);
  });

  it("keeps XML values, the null namespace and high Unicode intact (litmus propvalnspace, propnullns, prophighunicode)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.dav("PROPPATCH", "/dav/docs/a.txt", {
      body: setProps(`<t:valnspace xmlns:t="${NS}"><foo xmlns='http://bar'/></t:valnspace><nonamespace xmlns="">randomvalue</nonamespace><t:high xmlns:t="${NS}">&#65536;</t:high>`),
    });
    const text = await (await bed.dav("PROPFIND", "/dav/docs/a.txt", { headers: { Depth: "0" } })).text();
    expect(text).toContain(`<x:valnspace xmlns:x="${NS}"><foo xmlns="http://bar"/></x:valnspace>`);
    expect(text).toContain('<nonamespace xmlns="">randomvalue</nonamespace>');
    expect(text).toContain("𐀀");
  });

  it("refuses live properties with 403 cannot-modify-protected-property and fails the rest with 424, storing nothing", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const res = await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: setProps(`<t:ok xmlns:t="${NS}">1</t:ok><D:getetag>"x"</D:getetag>`) });
    const [r] = await multistatus(res);
    expect(r!.props.get("{DAV:}getetag")!.status).toBe(403);
    expect(r!.props.get(`{${NS}}ok`)!.status).toBe(424);
    expect(r!.errors).toContain("cannot-modify-protected-property");
    expect((await bed.files.props.get(OWNER, SPACE, ["a.txt"])).get("a.txt") ?? []).toEqual([]);
  });

  it("answers 507 for the property over a limit and 424 for the rest (SEC-10)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const big = "v".repeat(DEFAULTS.webdavDeadPropValueMaxBytes + 1);
    const [r] = await multistatus(await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: setProps(`<t:ok xmlns:t="${NS}">1</t:ok><t:big xmlns:t="${NS}">${big}</t:big>`) }));
    expect(r!.props.get(`{${NS}}big`)!.status).toBe(507);
    expect(r!.props.get(`{${NS}}ok`)!.status).toBe(424);
    const many = Array.from({ length: DEFAULTS.webdavDeadPropsMax + 1 }, (_, i) => `<t:p${i} xmlns:t="${NS}">v</t:p${i}>`).join("");
    const [m] = await multistatus(await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: setProps(many) }));
    expect([...m!.props.values()].some((p) => p.status === 507)).toBe(true);
    expect([...m!.props.values()].every((p) => p.status === 507 || p.status === 424)).toBe(true);
    expect((await bed.files.props.get(OWNER, SPACE, ["a.txt"])).get("a.txt") ?? []).toEqual([]);
  });

  it("refuses bodies without operations, wrong roots, missing resources and protected paths", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: proppatchBody("") })).status).toBe(400);
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: propfindBody("<D:allprop/>") })).status).toBe(400);
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: "" })).status).toBe(400);
    expect((await bed.dav("PROPPATCH", "/dav/docs/missing", { body: setProps("<a xmlns='urn:a'>1</a>") })).status).toBe(404);
    await bed.seed(".vscode/settings.json", "{}");
    const prot = await bed.dav("PROPPATCH", "/dav/docs/.vscode/settings.json", { body: setProps("<a xmlns='urn:a'>1</a>") });
    expect(prot.status).toBe(403);
    expect(prot.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
  });

  it("respects locks: 423 for another principal's lock and without the token, 207 with it", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    const body = setProps(`<t:random xmlns:t="${NS}">foobar</t:random>`);
    const other = await bed.dav("PROPPATCH", "/dav/docs/a.txt", { user: "b", body });
    expect(other.status).toBe(423);
    expect(await other.text()).toContain("<D:lock-token-submitted><D:href>/dav/docs/a.txt</D:href></D:lock-token-submitted>");
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body })).status).toBe(423);
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body, headers: { If: `(<${token}>)` } })).status).toBe(207);
  });

  it("dead properties move with MOVE, are copied by COPY and go with DELETE (litmus propmove)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: setProps(`<t:p xmlns:t="${NS}">v</t:p>`) });
    expect((await bed.dav("COPY", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/b.txt" } })).status).toBe(201);
    expect((await bed.dav("MOVE", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/c.txt" } })).status).toBe(201);
    const props = await bed.files.props.get(OWNER, SPACE, ["a.txt", "b.txt", "c.txt"]);
    expect(props.get("b.txt")).toEqual([{ ns: NS, name: "p", valueXml: "v" }]);
    expect(props.get("c.txt")).toEqual([{ ns: NS, name: "p", valueXml: "v" }]);
    expect(props.get("a.txt") ?? []).toEqual([]);
    expect((await bed.dav("DELETE", "/dav/docs/c.txt")).status).toBe(204);
    await bed.seed("c.txt", "new");
    expect((await bed.files.props.get(OWNER, SPACE, ["c.txt"])).get("c.txt") ?? []).toEqual([]);
  });

  it("stores Windows Win32 properties as dead properties", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const win = proppatchBody(
      '<D:set><D:prop><Z:Win32LastModifiedTime xmlns:Z="urn:schemas-microsoft-com:">Wed, 01 Jan 2025 00:00:00 GMT</Z:Win32LastModifiedTime>' +
        '<Z:Win32FileAttributes xmlns:Z="urn:schemas-microsoft-com:">00000020</Z:Win32FileAttributes></D:prop></D:set>',
    );
    const [r] = await multistatus(await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: win }));
    expect([...r!.props.values()].map((p) => p.status)).toEqual([200, 200]);
    expect((await bed.files.props.get(OWNER, SPACE, ["a.txt"])).get("a.txt")).toHaveLength(2);
  });
});
