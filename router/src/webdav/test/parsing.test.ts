// Parsers: request paths and hrefs (webdav.md §2), XML bodies (§3), the If header (§9), ETag lists and ranges.
import { describe, expect, it } from "vitest";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import { parseEtagList, parseRange, strongMatch, weakMatch } from "../conditions.ts";
import { DavError } from "../errors.ts";
import { evaluateIf, parseIfHeader, submittedTokens, type ConditionState } from "../ifheader.ts";
import { hrefOf, parseDavPath, rawPathOf, resolveRef } from "../paths.ts";
import { parseXml, readBody, serializeInner } from "../xml.ts";

const enc = (s: string) => new TextEncoder().encode(s);
const status = (fn: () => unknown) => {
  try {
    fn();
  } catch (err) {
    if (err instanceof DavError) return err.status;
    if (err instanceof FilesError) return err.code;
    throw err;
  }
  return "ok";
};

describe("request paths (webdav.md §2)", () => {
  it("maps the layout and collapses repeated slashes", () => {
    expect(parseDavPath("/dav")).toEqual({ kind: "root" });
    expect(parseDavPath("//dav//")).toEqual({ kind: "root" });
    expect(parseDavPath("/dav/docs")).toEqual({ kind: "space", davName: "docs", path: "", trailingSlash: false });
    expect(parseDavPath("/dav/docs//a///b/")).toEqual({ kind: "space", davName: "docs", path: "a/b", trailingSlash: true });
    expect(parseDavPath("/other/x")).toEqual({ kind: "outside" });
  });

  it("decodes UTF-8 per segment and normalizes to NFC", () => {
    expect(parseDavPath("/dav/docs/res-%e2%82%ac")).toMatchObject({ path: "res-€" });
    expect(parseDavPath("/dav/docs/e%CC%81t%C3%A9")).toMatchObject({ path: "été" });
    expect(parseDavPath("/dav/docs/put%23test")).toMatchObject({ path: "put#test" });
  });

  it("rejects bad encodings, dot segments, encoded slashes and invalid names", () => {
    expect(status(() => parseDavPath("/dav/docs/%E2%82"))).toBe(400);
    expect(status(() => parseDavPath("/dav/docs/../x"))).toBe(400);
    expect(status(() => parseDavPath("/dav/docs/./x"))).toBe(400);
    expect(status(() => parseDavPath("/dav/docs/a%2Fb"))).toBe(400);
    expect(status(() => parseDavPath("/dav/docs/a%00"))).toBe("invalid_path");
    expect(status(() => rawPathOf("https://h/dav/docs/frag/#ment"))).toBe(400);
    expect(rawPathOf("https://h:1/dav/a?x=1")).toBe("/dav/a");
  });

  it("builds hrefs with each segment percent-encoded and collections ending in /", () => {
    expect(hrefOf("docs", "", true)).toBe("/dav/docs/");
    expect(hrefOf("docs", "a b/ü#?.txt", false)).toBe("/dav/docs/a%20b/%C3%BC%23%3F.txt");
    expect(hrefOf("docs", "dir", true)).toBe("/dav/docs/dir/");
    expect(hrefOf("docs", "a~b-c_d.e", false)).toBe("/dav/docs/a~b-c_d.e");
  });

  it("resolves Destination references against this server's origins", () => {
    const origins = ["https://router.test", "https://lunafold.example"];
    expect(resolveRef("https://router.test/dav/docs/x", origins)).toMatchObject({ kind: "space", path: "x" });
    expect(resolveRef("https://lunafold.example/dav/docs/x", origins)).toMatchObject({ kind: "space", path: "x" });
    expect(resolveRef("/dav/docs/x%20y", origins)).toMatchObject({ kind: "space", path: "x y" });
    expect(resolveRef("https://evil.example/dav/docs/x", origins)).toBe("foreign");
    expect(resolveRef("ftp://router.test/dav/docs/x", origins)).toBe("foreign");
    expect(status(() => resolveRef("not a uri", origins))).toBe(400);
  });
});

describe("XML bodies (webdav.md §3)", () => {
  it("parses namespaces, CDATA and character references", () => {
    const el = parseXml(enc('<?xml version="1.0" encoding="UTF-8"?><D:a xmlns:D="DAV:"><b xmlns="urn:x"><![CDATA[<1>]]>&#65536;</b></D:a>'));
    expect(el).toMatchObject({ uri: "DAV:", local: "a" });
    expect(el.children[0]).toMatchObject({ uri: "urn:x", local: "b", children: [{ kind: "text", text: "<1>𐀀" }] });
  });

  it("rejects DTDs, entities, unbound prefixes, undeclared prefix resets, bad UTF-8 and other encodings", () => {
    const bad = [
      '<!DOCTYPE a [<!ENTITY x "y">]><a>&x;</a>',
      "<!DOCTYPE a><a/>",
      "<a>&x;</a>",
      "<x:a/>",
      '<a xmlns:bar=""/>',
      "<a><b></a>",
      "<a/><b/>",
      '<?xml version="1.0" encoding="ISO-8859-1"?><a/>',
      "",
    ];
    for (const doc of bad) expect(status(() => parseXml(enc(doc))), doc).toBe(400);
    expect(status(() => parseXml(new Uint8Array([0x3c, 0x61, 0x3e, 0xff, 0x3c, 0x2f, 0x61, 0x3e])))).toBe(400);
    expect(status(() => parseXml(enc("<a>".repeat(70) + "</a>".repeat(70))))).toBe(400);
  });

  it("accepts webdavXmlDepthMax levels of nesting and refuses one more (R12, config.md §9)", () => {
    const nested = (n: number) => enc("<a>".repeat(n) + "</a>".repeat(n));
    expect(status(() => parseXml(nested(DEFAULTS.webdavXmlDepthMax)))).toBe("ok");
    expect(status(() => parseXml(nested(DEFAULTS.webdavXmlDepthMax + 1)))).toBe(400);
  });

  it("serializes element content so it keeps its namespaces wherever it is embedded", () => {
    const el = parseXml(enc('<p xmlns="urn:p" xmlns:q="urn:q"><q:x a="1&amp;2">t&lt;</q:x><y xmlns=""/><z/></p>'));
    expect(serializeInner(el.children)).toBe('<q:x xmlns:q="urn:q" a="1&amp;2">t&lt;</q:x><y/><z xmlns="urn:p"/>');
    const nested = parseXml(enc("<a><foo xmlns='http://bar'/></a>"));
    expect(serializeInner(nested.children)).toBe('<foo xmlns="http://bar"/>');
  });

  it("caps bodies at webdavXmlBodyMaxBytes, declared or streamed", async () => {
    const declared = new Request("https://h/", { method: "PUT", body: "x".repeat(20), headers: { "Content-Length": "20" } });
    await expect(readBody(declared, 10)).rejects.toMatchObject({ status: 413 });
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(enc("x".repeat(8)));
        c.enqueue(enc("x".repeat(8)));
        c.close();
      },
    });
    const streamed = new Request("https://h/", { method: "PUT", body: stream, duplex: "half" } as RequestInit);
    await expect(readBody(streamed, 10)).rejects.toMatchObject({ status: 413 });
    expect(await readBody(new Request("https://h/", { method: "PUT", body: "abc" }), 10)).toEqual(enc("abc"));
  });
});

describe("If header (RFC 4918 §10.4, webdav.md §9)", () => {
  it("parses untagged and tagged lists with Not, tokens and ETags", () => {
    expect(parseIfHeader('(<urn:uuid:1> ["e1"]) (Not <DAV:no-lock> [W/"e2"])')).toEqual([
      { resource: null, conditions: [{ not: false, token: "urn:uuid:1" }, { not: false, etag: '"e1"' }] },
      { resource: null, conditions: [{ not: true, token: "DAV:no-lock" }, { not: false, etag: 'W/"e2"' }] },
    ]);
    expect(parseIfHeader("<https://h/dav/docs/a> (<urn:uuid:1>) (not <urn:uuid:2>) </dav/docs/b> ([\"x\"])")).toEqual([
      { resource: "https://h/dav/docs/a", conditions: [{ not: false, token: "urn:uuid:1" }] },
      { resource: "https://h/dav/docs/a", conditions: [{ not: true, token: "urn:uuid:2" }] },
      { resource: "/dav/docs/b", conditions: [{ not: false, etag: '"x"' }] },
    ]);
    expect(submittedTokens(parseIfHeader("(<urn:uuid:1>) (Not <DAV:no-lock>) (<urn:uuid:1>)"))).toEqual(["urn:uuid:1"]);
  });

  it("evaluates a header cut off inside its last list without that list (litmus complex_cond_put)", () => {
    const etag = `"${"f".repeat(64)}"`;
    const full = `(<urn:uuid:3b15ce4a-55a6-4709-948b-f13b7f24c387> [${etag}]) (Not <DAV:no-lock> [${etag}])`;
    expect(parseIfHeader(full.slice(0, 199))).toEqual([{ resource: null, conditions: [{ not: false, token: "urn:uuid:3b15ce4a-55a6-4709-948b-f13b7f24c387" }, { not: false, etag }] }]);
    expect(parseIfHeader("</dav/docs/a> (<urn:uuid:1>) </dav/docs/b>")).toHaveLength(1);
    expect(status(() => parseIfHeader("(<urn:uuid:1"))).toBe(400);
    expect(status(() => parseIfHeader('(<urn:uuid:1>) (["x" junk'))).toBe(400);
  });

  it("accepts webdavIfConditionsMax conditions and refuses one more (R12, config.md §9)", () => {
    expect(status(() => parseIfHeader("(<urn:x>)".repeat(DEFAULTS.webdavIfConditionsMax)))).toBe("ok");
    expect(status(() => parseIfHeader("(<urn:x>)".repeat(DEFAULTS.webdavIfConditionsMax + 1)))).toBe(400);
  });

  it("rejects malformed headers with 400", () => {
    for (const bad of ["<urn:x>", "(", "()", "(<a>", "([abc])", '(["x")', "(<a>) <https://h/a> (<b>)", "junk", "(<>)", `${"(<a>)".repeat(65)}`]) {
      expect(status(() => parseIfHeader(bad)), bad).toBe(400);
    }
  });

  it("is true when any list is true; DAV:no-lock never matches; ETags compare weakly", async () => {
    const state: ConditionState = { etag: '"e1"', hasToken: async (t) => t === "urn:uuid:1" };
    const at = async () => state;
    expect(await evaluateIf(parseIfHeader('(<urn:uuid:1> ["e1"])'), at)).not.toBeNull();
    expect(await evaluateIf(parseIfHeader('(<DAV:no-lock> ["e1"])'), at)).toBeNull();
    expect(await evaluateIf(parseIfHeader("(<urn:uuid:2>) (Not <DAV:no-lock>)"), at)).toMatchObject({ conditions: [{ not: true }] });
    expect(await evaluateIf(parseIfHeader('(<urn:uuid:1> ["e9"]) (Not <DAV:no-lock> ["e9"])'), at)).toBeNull();
    expect(await evaluateIf(parseIfHeader('([W/"e1"])'), at)).not.toBeNull();
    expect(await evaluateIf(parseIfHeader('(Not ["e1"])'), at)).toBeNull();
  });
});

describe("ETag lists and ranges", () => {
  it("parses If-Match/If-None-Match values", () => {
    expect(parseEtagList("*")).toBe("*");
    expect(parseEtagList('"a", W/"b" ,"c"')).toEqual(['"a"', 'W/"b"', '"c"']);
    expect(strongMatch(['"a"'], '"a"')).toBe(true);
    expect(strongMatch(['W/"a"'], '"a"')).toBe(false);
    expect(strongMatch(['"a"'], null)).toBe(false);
    expect(weakMatch(['W/"a"'], '"a"')).toBe(true);
  });

  it("accepts one bytes range and ignores multi-range or malformed values", () => {
    expect(parseRange("bytes=0-9")).toEqual({ offset: 0, length: 10 });
    expect(parseRange("bytes=5-")).toEqual({ offset: 5 });
    expect(parseRange("bytes=-3")).toEqual({ suffix: 3 });
    expect(parseRange("bytes=0-1,4-5")).toBeNull();
    expect(parseRange("bytes=9-2")).toBeNull();
    expect(parseRange("items=0-1")).toBeNull();
    expect(parseRange("bytes=-")).toBeNull();
    expect(parseRange(null)).toBeNull();
  });
});
