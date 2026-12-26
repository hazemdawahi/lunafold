import "fake-indexeddb/auto";
import { beforeEach, describe, expect, it } from "vitest";
import { idb as page, tapsDb as pageTaps } from "../demo/idb.ts";
import { idb as real } from "../src/lib/idb.ts";
import { tapsDb as realTaps, type Tap } from "../src/lib/tapsDb.ts";

// What the demo has in the place of the app's database gives the same answers as the real one (demo/idb.ts).

beforeEach(async () => {
  for (const idb of [page, real]) for (const store of ["drafts", "openInApp", "shares"] as const) await idb.clear(store);
});

/** The same steps with one of the two, and all it answered. */
async function answers(idb: typeof page): Promise<unknown[]> {
  const draft = { text: "typed", savedAt: 1, blob: new Uint8Array([1, 2]) };
  const got: unknown[] = [await idb.get("drafts", "a"), await idb.put("drafts", "b", draft), await idb.put("drafts", "a", { ...draft, text: "first" }), await idb.put("shares", "b", "of another store")];
  // What is kept is a copy, and so is what comes back.
  draft.text = "changed later";
  const back = (await idb.get<typeof draft>("drafts", "b"))!;
  got.push({ ...back });
  back.text = "changed too";
  got.push(await idb.get("drafts", "b"));
  got.push(await idb.put("drafts", "b", { text: "typed again" }));
  got.push(await idb.entries("drafts"));
  got.push(await idb.delete("drafts", "b"), await idb.delete("drafts", "never there"), await idb.entries("drafts"));
  got.push(await idb.clear("drafts"), await idb.entries("drafts"), await idb.entries("shares"));
  got.push(await idb.put("drafts", "c", () => "no copy of it can be made").catch((e: Error) => e.name));
  return got;
}

describe("the app's database in memory", () => {
  it("answers as the real one", async () => {
    const [ours, reals] = [await answers(page), await answers(real)];
    expect(ours).toEqual(reals);
    expect(ours).toContainEqual([["b", "of another store"]]);
  });

  it("answers as the real one for the taps on their way too", async () => {
    const tap = (id: string): Tap => ({ id, owner: 1, sessionId: "s", at: 1, by: "p", until: 0, answer: { optionId: "allow" } });
    const steps = async (db: typeof realTaps) => {
      const got: unknown[] = [];
      for (const id of ["b", "a"]) await db.change(id, (was) => (got.push(was), tap(id)));
      await db.change("a", (was) => ({ ...was!, until: 5 }));
      got.push(await db.all());
      await db.change("b", () => undefined);
      got.push(await db.all());
      await db.clear();
      return [...got, await db.all()];
    };
    expect(await steps(pageTaps)).toEqual(await steps(realTaps));
  });
});
