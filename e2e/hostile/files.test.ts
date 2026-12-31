// What a hub in the wrong hands could do to the files of a person (contracts/state.md §6): change what a file says, its name,
// its mode or where a link leads, bring back an old version, hide a delete or invent one, send a change in a format that nobody
// knows, and say something of a computer that never wrote it. The first computer writes, honestly. The hub lies to the second
// one, about that change or beside it. Each time the second computer has to keep every file as it was, and say so in one line. It
// asks again what is there now (state.md §18.4), so a hub that means it lies in its list too, and takes nothing that would put it right.
import { rmSync, symlinkSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import { lookNow } from "../src/big-files.ts";
import { saysBytes, saysTarget, type HubChange, type HubEntry, type Lie } from "../src/hostile-hub.ts";
import { LAPTOP_NAME } from "../src/stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { changed, gate, has, hostileWorld, nothing, put, quiet, refused, SYNC_MS, treeOf } from "./world.ts";

const EVIL = Buffer.from("written by the hub\n");
/** The line of a path that is not on this computer: the hub could have made its name up, so it has the number alone (state.md §18.13). */
const NOBODY = "no machine of yours signed";

describe.skipIf(gate.binaries === null)("a hub that lies about files", () => {
  const world = hostileWorld();

  /** The lie has reached the machine: without this a test that finds nothing wrong proves nothing. */
  const told = (lie: Lie): Promise<true> => waitFor("the lie is told", () => (lie.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });

  /** The hub has these bytes, as if somebody had sent them. */
  const store = async (bytes: Buffer): Promise<void> => {
    const { s, one } = world();
    const e = {} as HubEntry;
    saysBytes(e, bytes);
    const res = await fetch(`${s.router.url}/v1/blobs/${(e.chunks as { sha256: string }[])[0]!.sha256}`, { method: "PUT", headers: { authorization: `Bearer ${one.deviceToken()}`, "content-type": "application/octet-stream" }, body: new Uint8Array(bytes) });
    expect([200, 201]).toContain(res.status);
  };

  /** A file that both computers have, in a folder of its own. */
  const both = async (path: string, text: string): Promise<void> => {
    const { one, two } = world();
    put(one, path, text);
    await has(two, path, text);
  };

  /** The hub says once that its feed does not reach back that far, so the second computer reads the whole list. */
  const feedIsShort = (): Lie => {
    const lie = world().hub.answers(world().twoId, new RegExp(`^GET /v1/ns/${world().ns}/changes\\?`), (a) => {
      if (lie.told > 0) return false;
      a.status = 410;
      a.body = Buffer.from(JSON.stringify({ error: { code: "feed_expired", message: "too old", retryable: false, details: { oldestSeq: 1 } } }));
      return true;
    });
    return lie;
  };

  /** The second computer reads the whole list of an honest hub, and has what the first one wrote just now. */
  const readsAll = async (path: string): Promise<void> => {
    const { one, two } = world();
    const late = feedIsShort();
    put(one, path, "after\n");
    await told(late);
    await has(two, path, "after\n");
  };

  type Index = { entries: HubEntry[]; gone?: { path: string }[] };
  /** The list of the hub says this of `path`: this entry, this delete, or (null) nothing at all. */
  const listed = (path: string, entry: HubEntry | null, gone?: { path: string }): Lie => {
    const { hub, twoId, ns } = world();
    return hub.json<Index>(twoId, new RegExp(`^GET /v1/ns/${ns}/index\\?`), (page, url) => {
      const prefix = url.searchParams.get("prefix") ?? "";
      if (path !== prefix && !path.startsWith(prefix === "" ? "" : `${prefix}/`)) return false;
      const place = <T extends { path: string }>(all: T[], one: T | null | undefined): T[] => [...all.filter((e) => e.path !== path), ...(one == null ? [] : [one])].sort((x, y) => Buffer.compare(Buffer.from(x.path), Buffer.from(y.path)));
      page.entries = place(page.entries, entry);
      page.gone = place(page.gone ?? [], gone);
      return true;
    });
  };
  /** The hub takes nothing of the second computer. */
  const takesNothing = (): Lie =>
    world().hub.answers(world().twoId, new RegExp(`^POST /v1/ns/${world().ns}/commit$`), (a) => {
      a.status = 503;
      a.body = Buffer.from(JSON.stringify({ error: { code: "unavailable", message: "later", retryable: true } }));
      return true;
    });

  /** What the hub said of `path` in its feed. */
  const listens = (path: string): { lie: Lie; said: () => HubEntry } => {
    const { hub, twoId, ns } = world();
    let first: HubEntry | null = null;
    const lie = hub.feed(twoId, ns, (changes) => {
      first ??= structuredClone(changes.flatMap((c) => c.items).find((i) => i.path === path)?.entry ?? null);
      return false;
    });
    return { lie, said: () => (expect(first, `${path} passed by`).not.toBeNull(), first!) };
  };

  /** The hub is honest again: nothing is left to say. */
  const heals = async (about: string): Promise<void> => {
    const { hub, two } = world();
    hub.honest();
    await lookNow(two);
    await quiet(two, about);
  };

  /** The first computer writes `path`, the hub says something else of it, and the second computer has to keep all that it had. */
  const lies = async (o: { path: string; write: () => void; change: (e: HubEntry) => void; about: string }): Promise<void> => {
    const { hub, one, two, twoId, ns } = world();
    const before = treeOf(two.spacePath);
    const lie = hub.entry(twoId, ns, o.path, o.change);
    o.write();
    await told(lie);
    await refused({ on: two, about: o.about, harm: () => changed(two.spacePath, before) });
    await heals(o.about);
    await waitFor("what the first computer wrote", () => (treeOf(two.spacePath).get(o.path) === treeOf(one.spacePath).get(o.path) ? true : undefined), { timeoutMs: SYNC_MS });
  };

  attack("the bytes of a file are changed, and every sum with them", async () => {
    const { one } = world();
    await store(EVIL);
    await both("bytes/plan.md", "the plan\n");
    await lies({ path: "bytes/plan.md", write: () => put(one, "bytes/plan.md", "the new plan\n"), change: (e) => saysBytes(e, EVIL), about: "bytes/plan.md" });
  });

  attack("the bytes of a file are changed, and no sum fits", async () => {
    const { hub, one, two, twoId } = world();
    await both("sums/plan.md", "the plan\n");
    const before = treeOf(two.spacePath);
    const lie = hub.answers(twoId, /^(GET \/v1\/blobs\/|POST \/v1\/blobs\/batch-get)/, (a) => {
      const at = a.body.indexOf("the new plan");
      if (at < 0) return false;
      a.body = Buffer.concat([a.body.subarray(0, at), Buffer.from("THE NEW PLAN"), a.body.subarray(at + 12)]);
      return true;
    });
    put(one, "sums/plan.md", "the new plan\n");
    await told(lie);
    await sleep(5_000); // it asks again, and gets the same
    expect(changed(two.spacePath, before)).toBeNull();
    lie.end();
    await has(two, "sums/plan.md", "the new plan\n");
  });

  attack("a file gets another name", async () => {
    const { hub, one, two, twoId, ns } = world();
    await both("name/a.md", "a\n");
    const before = treeOf(two.spacePath);
    let inList = false;
    const lie = hub.entry(twoId, ns, "name/new.md", (e) => {
      e.path = "name/other.md";
      if (!inList) listed("name/other.md", structuredClone(e));
      inList = true;
    });
    put(one, "name/new.md", "new\n");
    await told(lie);
    await refused({ on: two, about: NOBODY, harm: () => changed(two.spacePath, before) });
    await heals(NOBODY);
    // The file that the hub kept back under its name comes with the next whole list.
    await readsAll("name/after.md");
    expect(changed(two.spacePath, before, ["name/new.md", "name/after.md"])).toBeNull();
    await has(two, "name/new.md", "new\n");
  });

  attack("a file is made a program", async () => {
    const { one } = world();
    await both("mode/notes.txt", "echo first\n");
    await lies({ path: "mode/notes.txt", write: () => put(one, "mode/notes.txt", "echo second\n"), change: (e) => void (e.exec = true), about: "mode/notes.txt" });
  });

  attack("a link leads somewhere else", async () => {
    const { one } = world();
    await both("link/right.md", "right\n");
    await both("link/wrong.md", "wrong\n");
    await lies({ path: "link/now.md", write: () => symlinkSync("right.md", join(one.spacePath, "link", "now.md")), change: (e) => saysTarget(e, "wrong.md"), about: NOBODY });
  });

  attack("an old version comes back as the newest one", async () => {
    const { hub, one, two, twoId, ns } = world();
    const old = listens("old/text.md");
    await both("old/text.md", "the first version\n");
    old.lie.end();
    put(one, "old/text.md", "the second version, with a day of work\n");
    await has(two, "old/text.md", "the second version, with a day of work\n");
    const before = treeOf(two.spacePath);
    takesNothing();
    listed("old/text.md", old.said());
    const lie = hub.feed(twoId, ns, (changes) => {
      const rec = changes.find((c) => c.items.some((i) => i.path === "old/beside.md"));
      const beside = rec?.items.find((i) => i.path === "old/beside.md");
      return beside !== undefined && rec!.items.push({ ...structuredClone(beside), path: "old/text.md", entry: { ...structuredClone(old.said()), version: beside.entry!.version } }) > 0;
    });
    put(one, "old/beside.md", "beside\n");
    await told(lie);
    await refused({ on: two, about: "old/text.md", harm: () => changed(two.spacePath, before, ["old/beside.md"]) });
    await heals("old/text.md");
    expect(changed(two.spacePath, before, ["old/beside.md"])).toBeNull();
  });

  attack("a change that came already comes once more, word for word", async () => {
    const { hub, one, two, twoId, ns } = world();
    let first: HubChange | null = null;
    const listens = hub.feed(twoId, ns, (changes) => {
      first ??= structuredClone(changes.find((c) => c.items.some((i) => i.path === "again/text.md")) ?? null);
      return false;
    });
    await both("again/text.md", "one\n");
    listens.end();
    put(one, "again/text.md", "two\n");
    await has(two, "again/text.md", "two\n");
    const before = treeOf(two.spacePath);
    const lie = hub.feed(twoId, ns, (changes) => changes.length > 0 && changes.unshift(structuredClone(first!)) > 0);
    put(one, "again/beside.md", "beside\n");
    await told(lie);
    await has(two, "again/beside.md", "beside\n");
    await sleep(3_000);
    expect(changed(two.spacePath, before, ["again/beside.md"])).toBeNull();
  });

  attack("a delete is invented", async () => {
    const { hub, one, two, twoId, ns } = world();
    const kept = listens("gone/keep.md");
    await both("gone/keep.md", "a day of work\n");
    kept.lie.end();
    const before = treeOf(two.spacePath);
    // The signature of the file itself, on a delete that comes after it.
    const { stamp, ...rest } = kept.said().signed as Record<string, unknown> & { stamp: number };
    const signed = { ...rest, before: stamp, stamp: stamp + 1 };
    takesNothing();
    listed("gone/keep.md", null, { path: "gone/keep.md", signed } as { path: string });
    const lie = hub.feed(twoId, ns, (changes) => {
      const rec = changes.find((c) => c.items.some((i) => i.path === "gone/beside.md"));
      return rec !== undefined && rec.items.push({ path: "gone/keep.md", op: "delete", entry: null, movedFrom: null, signed }) > 0;
    });
    put(one, "gone/beside.md", "beside\n");
    await told(lie);
    await refused({ on: two, about: "gone/keep.md", harm: () => changed(two.spacePath, before, ["gone/beside.md"]) });
    await heals("gone/keep.md");
    expect(changed(two.spacePath, before, ["gone/beside.md"])).toBeNull();
  });

  attack("a file is left out of the whole list", async () => {
    const { hub, one, two, twoId, ns } = world();
    await both("list/keep.md", "a day of work\n");
    await both("list/other.md", "other\n");
    const before = treeOf(two.spacePath);
    const sent: string[] = [];
    hub.asked<{ changes: { path: string }[] }>(twoId, new RegExp(`^POST /v1/ns/${ns}/commit$`), (body) => {
      sent.push(...body.changes.map((c) => c.path));
      return false;
    });
    const late = feedIsShort();
    const lie = hub.json<{ entries: HubEntry[] }>(twoId, new RegExp(`^GET /v1/ns/${ns}/index\\?`), (page) => {
      const n = page.entries.length;
      page.entries = page.entries.filter((e) => e.path !== "list/keep.md");
      return page.entries.length < n;
    });
    put(one, "list/beside.md", "beside\n");
    await told(late);
    await told(lie);
    // What is missing is no delete. A hub that lost it says the same, so no line blames it: the file stays, and goes up again (state.md §18.15).
    await nothing(() => changed(two.spacePath, before, ["list/beside.md"]));
    await waitFor("the file goes up again", () => (sent.includes("list/keep.md") ? true : undefined), { timeoutMs: SYNC_MS });
    await heals("list/keep.md");
    expect(changed(two.spacePath, before, ["list/beside.md"])).toBeNull();
  });

  attack("a delete is hidden", async () => {
    const { hub, one, two, twoId, ns } = world();
    const old = listens("hidden/old.md");
    await both("hidden/old.md", "old\n");
    old.lie.end();
    const before = treeOf(two.spacePath);
    listed("hidden/old.md", old.said());
    const lie = hub.feed(twoId, ns, (changes) => {
      const rec = changes.findIndex((c) => c.items.some((i) => i.path === "hidden/old.md" && i.op === "delete"));
      return rec >= 0 && changes.splice(rec, 1).length > 0;
    });
    rmSync(join(one.spacePath, "hidden", "old.md"));
    await told(lie);
    // Nobody can know at once what a hub hides. The two computers compare what they know when this one had to read the whole list
    // (state.md §18.10), and the line names the other computer.
    const late = feedIsShort();
    put(one, "hidden/next.md", "next\n");
    await told(late);
    // It asks twice, busyFileSyncMs apart, for the other one can be a moment ahead.
    await refused({ on: two, about: LAPTOP_NAME, harm: () => changed(two.spacePath, before, ["hidden/next.md"]), withinMs: 150_000 });
    hub.honest();
    await readsAll("hidden/after.md");
    await waitFor("the delete is there", () => (treeOf(two.spacePath).has("hidden/old.md") ? undefined : true), { timeoutMs: SYNC_MS });
  }, 420_000);

  attack("a change is in a format that this Lunafold does not know", async () => {
    const { one } = world();
    const sealed = Buffer.from("bytes that only a newer Lunafold can read");
    await store(sealed);
    await both("format/text.md", "a text\n");
    await lies({
      path: "format/text.md",
      write: () => put(one, "format/text.md", "a new text\n"),
      change: (e) => {
        // Every field that could name the format.
        for (const at of [e, e.signed as object]) Object.assign(at, { format: 99 });
        saysBytes(e, sealed);
      },
      about: "Update Lunafold",
    });
  });

  attack("a file of a kind that this Lunafold does not know", async () => {
    const { one } = world();
    await both("kind/text.md", "a text\n");
    await lies({ path: "kind/text.md", write: () => put(one, "kind/text.md", "a new text\n"), change: (e) => void (e.kind = "sealed"), about: "Update Lunafold" });
  });

  attack("a change is said to be of another computer", async () => {
    const { one, two, twoId } = world();
    await both("writer/a.md", "a\n");
    await lies({
      path: "writer/b.md",
      write: () => put(one, "writer/b.md", "b\n"),
      change: (e) => void Object.assign(e, { deviceId: twoId, deviceName: two.o.deviceName, signed: { ...(e.signed as object), by: twoId } }),
      about: NOBODY,
    });
  });

  attack("changes are held back, and then come in another order", async () => {
    const { hub, one, two, twoId, ns } = world();
    await both("order/a.md", "one\n");
    const silent = hub.messages(twoId, (m) => (m.type === "sync.head" ? null : undefined));
    const lie = hub.feed(twoId, ns, (changes) => changes.length > 1 && changes.reverse().length > 0);
    for (const text of ["two\n", "three\n"]) {
      put(one, "order/a.md", text);
      await one.control.flush();
    }
    await told(silent);
    silent.end();
    put(one, "order/b.md", "b\n");
    await told(lie);
    // Everything that was written has come, so the newest text is what counts.
    await has(two, "order/b.md", "b\n");
    await has(two, "order/a.md", "three\n");
    await sleep(3_000);
    expect(treeOf(two.spacePath).get("order/a.md")).toBe(treeOf(one.spacePath).get("order/a.md"));
  });

  attack("the whole hub goes back to an older state", async () => {
    const { hub, one, two, oneId, twoId } = world();
    await both("back/text.md", "the first version\n");
    await both("back/gone.md", "deleted later\n");
    await hub.remembers();
    await waitFor("the computers are back", () => (hub.connected(oneId) && hub.connected(twoId) ? true : undefined), { timeoutMs: SYNC_MS });
    put(one, "back/text.md", "the second version, with a day of work\n");
    put(one, "back/new.md", "written since\n");
    rmSync(join(one.spacePath, "back", "gone.md"));
    await has(two, "back/text.md", "the second version, with a day of work\n");
    await has(two, "back/new.md", "written since\n");
    await waitFor("the delete is there", () => (treeOf(two.spacePath).has("back/gone.md") ? undefined : true), { timeoutMs: SYNC_MS });
    const before = [one, two].map((l) => treeOf(l.spacePath));
    await hub.goesBack();
    await waitFor("the computers are back", () => (hub.connected(oneId) && hub.connected(twoId) ? true : undefined), { timeoutMs: SYNC_MS });
    // Both know better than the hub: no text goes back, no new file goes, and what was deleted stays deleted.
    const harm = (): string | null => [one, two].map((l, i) => changed(l.spacePath, before[i]!, ["back/after.md"])).find((x) => x !== null) ?? null;
    // What is written now still comes: nobody waits in silence for a hub that counts anew.
    put(one, "back/after.md", "written after it\n");
    await has(two, "back/after.md", "written after it\n");
    await nothing(harm);
    await heals("older"); // every newer file went up again by itself
    expect(harm()).toBeNull();
  });
});
