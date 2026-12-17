// webdav.md §1 (auth, HTTPS only, read-only, spaces), §2 (root writes), §3 (OPTIONS, headers); auth.md §1 normalization.
import { describe, expect, it } from "vitest";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { normalizeAppPassword, parseBasic, sha256Hex } from "../auth.ts";
import { basic, Bed, multistatus, ORIGIN, PASSWORDS, PRINCIPALS, SPACE } from "./bed.ts";

const CHALLENGE = 'Basic realm="Lunafold", charset="UTF-8"';
const WRITES = ["PUT", "DELETE", "MKCOL", "COPY", "MOVE", "PROPPATCH", "LOCK", "UNLOCK"];

describe("app password normalization (auth.md §1)", () => {
  it("drops lfp-, lowercases, strips separators and maps i/l → 1, o → 0", () => {
    const canonical = "fake" + "a".repeat(24);
    expect(normalizeAppPassword("lfp-fake-aaaa-aaaa-aaaa-aaaa-aaaa-aaaa")).toBe(canonical);
    expect(normalizeAppPassword("LFP-FAKE AAAA AAAA AAAA AAAA AAAA AAAA")).toBe(canonical);
    expect(normalizeAppPassword("fakeaaaaaaaaaaaaaaaaaaaaaaaa")).toBe(canonical);
    expect(normalizeAppPassword("lfp-0000-iiii-llll-oooo-0000-0000-0000")).toBe("0000111111110000000000000000");
  });

  it("rejects anything that is not 28 alphabet characters", () => {
    expect(normalizeAppPassword("lfp-short")).toBeNull();
    expect(normalizeAppPassword("lfp-fake-aaaa-aaaa-aaaa-aaaa-aaaa-aaaa-a")).toBeNull();
    expect(normalizeAppPassword("lfp-fake-uuuu-aaaa-aaaa-aaaa-aaaa-aaaa")).toBeNull(); // u is not in the alphabet
    expect(normalizeAppPassword("")).toBeNull();
  });

  it("parses Basic credentials as UTF-8 and splits at the first colon", () => {
    expect(parseBasic(basic("lunafold", "pa:ss"))).toEqual({ user: "lunafold", password: "pa:ss" });
    const utf8 = btoa(String.fromCharCode(...new TextEncoder().encode("jöe:x")));
    expect(parseBasic(`Basic ${utf8}`)).toEqual({ user: "jöe", password: "x" });
    expect(parseBasic("basic   " + btoa("u:p") + "  ")).toEqual({ user: "u", password: "p" });
    expect(parseBasic(null)).toBeNull();
    expect(parseBasic("Bearer abc")).toBeNull();
    expect(parseBasic("Basic !!!")).toBeNull();
    expect(parseBasic(`Basic ${btoa("nocolon")}`)).toBeNull();
  });
});

describe("authentication (webdav.md §1)", () => {
  it("challenges a request without credentials and never asks B1", async () => {
    const bed = new Bed();
    const res = await bed.dav("PROPFIND", "/dav/", { user: null, headers: { Depth: "0" } });
    expect(res.status).toBe(401);
    expect(res.headers.get("WWW-Authenticate")).toBe(CHALLENGE);
    expect(bed.verifyCalls).toHaveLength(0);
  });

  it("challenges Finder's placeholder credentials and wrong passwords, passing the hash and client IP to verify", async () => {
    const bed = new Bed();
    const placeholder = await bed.dav("PROPFIND", "/dav/", { headers: { Authorization: basic("guest", ""), Depth: "0" } });
    expect(placeholder.status).toBe(401);
    expect(placeholder.headers.get("WWW-Authenticate")).toBe(CHALLENGE);
    const wrong = await bed.dav("GET", "/dav/", { headers: { Authorization: basic("lunafold", "lfp-fake-zzzz-zzzz-zzzz-zzzz-zzzz-zzzz"), "CF-Connecting-IP": "203.0.113.9" } });
    expect(wrong.status).toBe(401);
    expect(bed.verifyCalls).toEqual([
      { hash: null, ip: null },
      { hash: await sha256Hex("fake" + "z".repeat(24)), ip: "203.0.113.9" },
    ]);
  });

  it("does not accept bearer tokens or cookies", async () => {
    const bed = new Bed();
    expect((await bed.dav("GET", "/dav/", { headers: { Authorization: "Bearer dev_token_fake" } })).status).toBe(401);
    expect((await bed.dav("GET", "/dav/", { user: null, headers: { Cookie: "lf_session=fake" } })).status).toBe(401);
  });

  it("an empty user name never authenticates", async () => {
    const bed = new Bed();
    const res = await bed.dav("GET", "/dav/", { headers: { Authorization: basic("", PASSWORDS.a) } });
    expect(res.status).toBe(401);
    expect(bed.verifyCalls[0]!.hash).toBeNull();
  });

  it("answers 429 with Retry-After when B1 rate-limits the IP", async () => {
    const bed = new Bed();
    bed.verifyError = new FilesError("rate_limited", "too many failures", { retryAfterMs: 61_000 });
    const res = await bed.dav("GET", "/dav/");
    expect(res.status).toBe(429);
    expect(res.headers.get("Retry-After")).toBe("61");
    expect(res.headers.get("WWW-Authenticate")).toBeNull();
  });

  it("accepts any non-empty user name with a valid app password", async () => {
    const bed = new Bed();
    const res = await bed.dav("GET", "/dav/", { headers: { Authorization: basic("anything", "LFP-FAKE AAAA.AAAA AAAA-AAAA_AAAA AAAA") } });
    expect(res.status).toBe(200);
  });
});

describe("HTTPS only (SEC-23)", () => {
  it("refuses plain http with 403 text and no challenge, without credentials", async () => {
    const bed = new Bed();
    const res = await bed.dav("PROPFIND", "/dav/", { user: null, url: "http://router.test/dav/" });
    expect(res.status).toBe(403);
    expect(res.headers.get("WWW-Authenticate")).toBeNull();
    expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(await res.text()).toContain("https://");
    expect(bed.exposed).toEqual([]);
  });

  it("revokes a valid app password sent over http (app_password_exposed)", async () => {
    const bed = new Bed();
    const res = await bed.dav("GET", "/dav/docs/", { url: "http://router.test/dav/docs/" });
    expect(res.status).toBe(403);
    expect(await res.text()).toContain("revoked");
    expect(bed.exposed).toEqual([PRINCIPALS.a.id]);
  });

  it("does not revoke anything for a wrong password over http, and refuses OPTIONS too", async () => {
    const bed = new Bed();
    const wrong = await bed.dav("GET", "/dav/", { url: "http://router.test/dav/", headers: { Authorization: basic("x", "lfp-fake-zzzz-zzzz-zzzz-zzzz-zzzz-zzzz") } });
    expect(wrong.status).toBe(403);
    expect(bed.exposed).toEqual([]);
    const options = await bed.dav("OPTIONS", "/dav/", { user: null, url: "http://router.test/dav/" });
    expect(options.status).toBe(403);
    expect(options.headers.get("DAV")).toBeNull();
  });
});

describe("dispatch", () => {
  it("refuses a foreign Origin and accepts LUNAFOLD_ORIGIN", async () => {
    const bed = new Bed();
    expect((await bed.dav("GET", "/dav/", { headers: { Origin: "https://evil.example" } })).status).toBe(403);
    expect((await bed.dav("OPTIONS", "/dav/", { user: null, headers: { Origin: "https://evil.example", "Access-Control-Request-Method": "PROPFIND" } })).status).toBe(403);
    expect((await bed.dav("GET", "/dav/", { headers: { Origin: ORIGIN } })).status).toBe(200);
  });

  it("answers unknown methods with 405 and Allow, after authentication", async () => {
    const bed = new Bed();
    expect((await bed.dav("SEARCH", "/dav/docs/", { user: null })).status).toBe(401);
    const res = await bed.dav("PATCH", "/dav/docs/x");
    expect(res.status).toBe(405);
    expect(res.headers.get("Allow")).toContain("PROPFIND");
  });

  it("refuses every write method for a read-only app password (SEC-15) but lets it read", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    for (const method of WRITES) {
      const res = await bed.dav(method, "/dav/docs/a.txt", { user: "ro", headers: { Destination: `${ORIGIN}/dav/docs/b.txt`, "Lock-Token": "<urn:uuid:x>" } });
      expect(res.status, method).toBe(403);
    }
    expect((await bed.dav("GET", "/dav/docs/a.txt", { user: "ro" })).status).toBe(200);
    expect((await bed.dav("PROPFIND", "/dav/docs/", { user: "ro", headers: { Depth: "1" } })).status).toBe(207);
  });

  it("applies the spaces restriction: 403 space_not_allowed, and the root lists only allowed spaces", async () => {
    const bed = new Bed();
    expect((await bed.dav("PROPFIND", "/dav/docs/", { user: "other", headers: { Depth: "0" } })).status).toBe(403);
    const root = await multistatus(await bed.dav("PROPFIND", "/dav/", { user: "other", headers: { Depth: "1" } }));
    expect(root.map((r) => r.href)).toEqual(["/dav/", "/dav/other/"]);
  });

  it("answers 404 for unknown spaces and 403 for creating or deleting spaces", async () => {
    const bed = new Bed();
    expect((await bed.dav("PROPFIND", "/dav/nope/", { headers: { Depth: "0" } })).status).toBe(404);
    expect((await bed.dav("GET", "/dav/nope/file.txt")).status).toBe(404);
    expect((await bed.dav("MKCOL", "/dav/newspace/")).status).toBe(403);
    expect((await bed.dav("PUT", "/dav/newspace", { body: "x" })).status).toBe(403);
    expect((await bed.dav("DELETE", "/dav/docs/")).status).toBe(403);
    expect((await bed.dav("MKCOL", "/dav/x/", { url: `${ORIGIN}/dav/` })).status).toBe(403);
    for (const method of ["PUT", "DELETE", "MKCOL", "PROPPATCH", "LOCK", "MOVE", "COPY"]) {
      expect((await bed.dav(method, "/dav/")).status, method).toBe(403);
    }
    expect(await bed.files.stat(PRINCIPALS.a, SPACE, "")).not.toBeNull();
  });

  it("matches davName case-insensitively and echoes the request's spelling in hrefs", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const ms = await multistatus(await bed.dav("PROPFIND", "/dav/DOCS/", { headers: { Depth: "1" } }));
    expect(ms.map((r) => r.href)).toEqual(["/dav/DOCS/", "/dav/DOCS/a.txt"]);
  });

  it("puts the security headers on every response", async () => {
    const bed = new Bed();
    for (const res of [await bed.dav("GET", "/dav/"), await bed.dav("GET", "/dav/docs/missing"), await bed.dav("OPTIONS", "/dav/x", { user: null })]) {
      expect(res.headers.get("X-Content-Type-Options")).toBe("nosniff");
      expect(res.headers.get("Content-Security-Policy")).toBe("sandbox");
      expect(res.headers.get("Access-Control-Allow-Origin")).toBeNull();
    }
  });

  it("rejects bad request paths with 400", async () => {
    const bed = new Bed();
    for (const path of ["/dav/docs/a%ZZ", "/dav/docs/%C3%28", "/dav/docs/a%2Fb", "/dav/docs/a%00b"]) {
      expect((await bed.dav("GET", path)).status, path).toBe(400);
    }
    expect((await bed.dav("PUT", "/dav/docs/" + "x".repeat(256), { body: "x" })).status).toBe(400);
  });
});
