// Entry point: handleWebDav keeps the scaffold's signature and answers a client's first steps end to end.
import { describe, expect, it } from "vitest";
import { Bed, multistatus, ORIGIN, propText } from "./test/bed.ts";

describe("handleWebDav entry point", () => {
  it("answers OPTIONS without credentials with the class 1 and 2 headers", async () => {
    const bed = new Bed();
    const res = await bed.dav("OPTIONS", "/dav/", { user: null });
    expect(res.status).toBe(200);
    expect(res.headers.get("DAV")).toBe("1, 2");
    expect(res.headers.get("MS-Author-Via")).toBe("DAV");
    expect(res.headers.get("Allow")).toBe("OPTIONS, GET, HEAD, PUT, DELETE, MKCOL, COPY, MOVE, PROPFIND, PROPPATCH, LOCK, UNLOCK");
    expect(res.headers.get("X-Content-Type-Options")).toBe("nosniff");
    expect(await res.text()).toBe("");
    expect(bed.verifyCalls).toHaveLength(0);
  });

  it("creates, lists and reads a file", async () => {
    const bed = new Bed();
    expect((await bed.put("/dav/docs/hello.txt", "hi there")).status).toBe(201);
    const listing = await multistatus(await bed.dav("PROPFIND", "/dav/docs/", { headers: { Depth: "1" } }));
    expect(listing.map((r) => r.href)).toEqual(["/dav/docs/", "/dav/docs/hello.txt"]);
    expect(propText(listing[1]!, "{DAV:}getcontentlength")).toBe("8");
    const get = await bed.dav("GET", "/dav/docs/hello.txt");
    expect(get.status).toBe(200);
    expect(await get.text()).toBe("hi there");
  });

  it("never answers outside /dav", async () => {
    const bed = new Bed();
    const res = await bed.dav("GET", "/api/x", { url: `${ORIGIN}/davx` });
    expect(res.status).toBe(404);
    expect(res.headers.get("DAV")).toBeNull();
  });
});
