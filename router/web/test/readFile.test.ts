import { afterEach, describe, expect, it } from "vitest";
import { setFetch } from "../src/api/http.ts";
import { keptContents, readContents, warmContents, type Contents } from "../src/files/readFile.ts";
import { forgetAll } from "../src/state/kept.ts";
import { apiError } from "./helpers/fakeRouter.ts";

// The contents of files on the page (src/files/readFile.ts): read once for each ETag, and never shown under another one.

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const of = (path: string, etag: string | null, seq?: number): Contents => ({ ns: NS, entry: { path, etag }, seq });
const text = (b: Uint8Array | undefined) => (b ? new TextDecoder().decode(b) : undefined);

/** A hub whose files are `text`, under the ETag it says. */
function serve(files: Record<string, { text: string; etag: string }>): { asked: string[] } {
  const asked: string[] = [];
  setFetch(async (url) => {
    const u = new URL(url, "https://router.test");
    const seq = u.searchParams.get("atSeq");
    asked.push(`${u.searchParams.get("path")}${seq ? `@${seq}` : ""}`);
    const f = files[`${u.searchParams.get("path")}${seq ? `@${seq}` : ""}`];
    return f ? new Response(f.text, { headers: { ETag: f.etag } }) : apiError(404, "not_found");
  });
  return { asked };
}
afterEach(forgetAll);

describe("a file's contents", () => {
  it("are read once, whoever asks and how often, and again when the file has other ones", async () => {
    const files = { "a.md": { text: "one", etag: '"c1"' } };
    const { asked } = serve(files);
    const [first, second] = await Promise.all([readContents(of("a.md", '"c1"')), readContents(of("a.md", '"c1"'))]);
    expect([text(first), text(second)]).toEqual(["one", "one"]);
    await readContents(of("a.md", '"c1"'));
    expect(asked).toEqual(["a.md"]);
    files["a.md"] = { text: "two", etag: '"c2"' };
    expect(keptContents(of("a.md", '"c2"'))).toBeUndefined();
    expect(text(await readContents(of("a.md", '"c2"')))).toBe("two");
    // The first ones are on the shelf still: the version one comes back to shows at once.
    expect(text(keptContents(of("a.md", '"c1"')))).toBe("one");
  });

  it("stay under the ETag of the answer, when the file changed between its entry and the read", async () => {
    serve({ "a.md": { text: "newer", etag: '"c9"' } });
    expect(text(await readContents(of("a.md", '"c1"')))).toBe("newer");
    expect(keptContents(of("a.md", '"c1"'))).toBeUndefined();
    expect(text(keptContents(of("a.md", '"c9"')))).toBe("newer");
  });

  it("of an earlier version are asked for by its commit", async () => {
    const { asked } = serve({ "a.md@41": { text: "before", etag: '"c0"' } });
    expect(text(await readContents(of("a.md", '"c0"', 41)))).toBe("before");
    expect(asked).toEqual(["a.md@41"]);
  });

  it("are asked for again after a failure, and are forgotten with the sign-out", async () => {
    const files: Record<string, { text: string; etag: string }> = {};
    const { asked } = serve(files);
    await expect(readContents(of("a.md", '"c1"'))).rejects.toThrow();
    files["a.md"] = { text: "one", etag: '"c1"' };
    expect(text(await readContents(of("a.md", '"c1"')))).toBe("one");
    expect(asked).toHaveLength(2);
    forgetAll();
    expect(keptContents(of("a.md", '"c1"'))).toBeUndefined();
  });

  it("are read ahead only for a small file, and a failure of that says nothing", async () => {
    const { asked } = serve({});
    warmContents({ ns: NS, entry: { path: "large.txt", etag: '"l"', size: 20 * 1024 * 1024 } });
    warmContents({ ns: NS, entry: { path: "small.txt", etag: '"s"', size: 10 } });
    await new Promise((r) => setTimeout(r, 0));
    expect(asked).toEqual(["small.txt"]);
  });
});
