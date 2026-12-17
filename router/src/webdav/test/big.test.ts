// Limits that need many entries: the MOVE split above commitMaxAffectedEntries (CR-35), webdavPropfindMaxEntries,
// webdavLockInfinityMaxEntries.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import { Bed, LAPTOP, multistatus, proppatchBody, SPACE } from "./bed.ts";

async function seedMany(bed: Bed, paths: string[]): Promise<void> {
  const blob = await bed.files.ingest(LAPTOP, new Response("x").body!, { declaredLength: 1, maxBytes: 10 });
  for (let i = 0; i < paths.length; i += DEFAULTS.commitMaxChanges) {
    await bed.files.commit(LAPTOP, SPACE, {
      idempotencyKey: `many-${paths[i]}`,
      changes: paths.slice(i, i + DEFAULTS.commitMaxChanges).map((path) => ({
        op: "put" as const,
        path,
        base: { absent: true },
        kind: "file" as const,
        size: blob.size,
        chunks: blob.chunks,
        crc32: blob.crc32,
        contentId: blob.contentId,
        mtimeMs: bed.now,
      })),
      options: { autoParents: true },
    });
  }
}

const range = (n: number) => Array.from({ length: n }, (_, i) => i);

describe("MOVE above commitMaxAffectedEntries (CR-35)", () => {
  it("moves the subtree in consecutive commits, each under the cap, keeping dead properties", { timeout: 120_000 }, async () => {
    const bed = new Bed();
    const paths = [...range(5).map((i) => `big/loose${i}.txt`), ...range(11).flatMap((d) => range(1000).map((f) => `big/a/d${d}/f${f}`))];
    await seedMany(bed, paths);
    await bed.dav("PROPPATCH", "/dav/docs/big/", { body: proppatchBody('<D:set><D:prop><t:p xmlns:t="urn:t">v</t:p></D:prop></D:set>') });
    const before = bed.files.head(SPACE);
    // DELETE and COPY of the same tree are refused: they are not split.
    expect((await bed.dav("DELETE", "/dav/docs/big/")).status).toBe(403);
    const copy = await bed.dav("COPY", "/dav/docs/big/", { headers: { Destination: "/dav/docs/copy/" } });
    expect(copy.status).toBe(403);
    expect(await copy.text()).toContain(String(DEFAULTS.commitMaxAffectedEntries));
    const res = await bed.dav("MOVE", "/dav/docs/big/", { headers: { Destination: "/dav/docs/moved/" } });
    expect(res.status).toBe(201);
    expect(await bed.stat("big")).toBeNull();
    expect((await bed.stat("moved/loose4.txt"))!.kind).toBe("file");
    expect((await bed.stat("moved/a/d10/f999"))!.kind).toBe("file");
    const props = await bed.files.props.get(LAPTOP, SPACE, ["moved"]);
    expect(props.get("moved")).toEqual([{ ns: "urn:t", name: "p", valueXml: "v" }]);
    const commits = bed.files.changeLog(SPACE).filter((c) => c.seq > before);
    expect(commits.length).toBeGreaterThan(1);
    for (const c of commits) expect(c.items.length).toBeLessThanOrEqual(DEFAULTS.commitMaxAffectedEntries * 2);
    expect(bed.files.guards()).toEqual([]);
  });
});

describe("entry limits", () => {
  it("refuses Depth 1 PROPFIND and GET listings above webdavPropfindMaxEntries", { timeout: 120_000 }, async () => {
    const bed = new Bed();
    await seedMany(bed, range(DEFAULTS.webdavPropfindMaxEntries + 1).map((i) => `wide/f${i}`));
    const pf = await bed.dav("PROPFIND", "/dav/docs/wide/", { headers: { Depth: "1" } });
    expect(pf.status).toBe(403);
    expect((await bed.dav("GET", "/dav/docs/wide/")).status).toBe(403);
    const ok = await multistatus(await bed.dav("PROPFIND", "/dav/docs/wide/", { headers: { Depth: "0" } }));
    expect(ok).toHaveLength(1);
  });

  it("refuses a Depth infinity LOCK on a collection holding more than webdavLockInfinityMaxEntries entries", { timeout: 60_000 }, async () => {
    const bed = new Bed();
    await seedMany(bed, range(DEFAULTS.webdavLockInfinityMaxEntries).map((i) => `fits/f${i}`));
    await seedMany(bed, range(DEFAULTS.webdavLockInfinityMaxEntries + 1).map((i) => `over/s${i % 3}/f${i}`));
    expect((await bed.lockResponse("/dav/docs/over/", { depth: "infinity" })).status).toBe(403);
    expect((await bed.lockResponse("/dav/docs/over/", { depth: "0" })).status).toBe(200);
    expect((await bed.lockResponse("/dav/docs/fits/", { depth: "infinity" })).status).toBe(200);
  });
});
