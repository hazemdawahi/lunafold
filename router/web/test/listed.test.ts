import { afterEach, describe, expect, it } from "vitest";
import { setFetch } from "../src/api/http.ts";
import { listedFile, listedFolder, loadFolder, openFolder, readAhead } from "../src/files/listed.ts";
import { forgetAll } from "../src/state/kept.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { flush } from "./helpers/timers.ts";

// What the folders of this page have said about their files (src/files/listed.ts).

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const entry = (path: string) => ({ path, kind: "file", version: 1, size: 1, etag: `"${path}"` });

/** A folder of three files that comes in two pages. */
function serve(): string[] {
  const asked: string[] = [];
  setFetch(async (url) => {
    const { searchParams: q } = new URL(url, "https://router.test");
    asked.push(`${q.get("path")}${q.get("cursor") ? `+${q.get("cursor")}` : ""}`);
    const second = q.get("cursor") === "next";
    return json(200, { dir: {}, entries: second ? [entry("docs/c.md")] : [entry("docs/a.md"), entry("docs/b.md")], locks: second ? [] : [{ lockId: "lck_1", path: "docs/a.md" }], nextCursor: second ? null : "next", asOfSeq: second ? 9 : 7 });
  });
  return asked;
}
afterEach(forgetAll);

describe("a file as its folder has it", () => {
  it("is there once the folder was read, with the locks of the folder, and not before", async () => {
    serve();
    expect(listedFile(NS, "docs/a.md")).toBeUndefined();
    await loadFolder(NS, "docs");
    expect(listedFile(NS, "docs/a.md")).toMatchObject({ entry: { path: "docs/a.md" }, locks: [{ lockId: "lck_1" }] });
    // Of another folder, or of another space, the list says nothing.
    expect(listedFile(NS, "a.md")).toBeUndefined();
    expect(listedFile("spc_other", "docs/a.md")).toBeUndefined();
  });

  it("of a long folder is there as far as the folder was read", async () => {
    const asked = serve();
    const first = await loadFolder(NS, "docs");
    expect(listedFile(NS, "docs/c.md")).toBeUndefined();
    const all = await loadFolder(NS, "docs", first);
    expect(all.entries.map((e) => e.path)).toEqual(["docs/a.md", "docs/b.md", "docs/c.md"]);
    // The head of the first page counts: a change after it is news.
    expect(all).toMatchObject({ nextCursor: null, asOfSeq: 7, locks: [{ lockId: "lck_1" }] });
    expect(listedFile(NS, "docs/c.md")?.entry.path).toBe("docs/c.md");
    expect(asked).toEqual(["docs", "docs+next"]);
  });

  it("comes from the answer that is on its way already, when the folder was read a moment before it opened", async () => {
    const asked = serve();
    readAhead(NS, "docs");
    readAhead(NS, "docs");
    expect((await openFolder(NS, "docs")).entries.map((e) => e.path)).toEqual(["docs/a.md", "docs/b.md"]);
    expect(asked).toEqual(["docs"]);
    // It was read: nothing is asked ahead any more, and opening it again asks for how it is now.
    readAhead(NS, "docs");
    expect(asked).toHaveLength(1);
    await openFolder(NS, "docs");
    expect(asked).toEqual(["docs", "docs"]);
  });

  it("is asked for once more when what was read ahead did not come", async () => {
    setFetch(async () => apiError(500, "internal"));
    readAhead(NS, "docs");
    await flush();
    await flush();
    const asked = serve();
    expect((await openFolder(NS, "docs")).entries).toHaveLength(2);
    expect(asked).toEqual(["docs"]);
  });

  it("is forgotten with the sign-out", async () => {
    serve();
    await loadFolder(NS, "docs");
    forgetAll();
    expect(listedFolder(NS, "docs")).toBeUndefined();
  });
});
