// What a hub in the wrong hands could do to the files of a person (contracts/state.md §6): change what a file says, its name,
// its mode or where a link leads, bring back an old version, hide a delete or invent one, send a change in a format that nobody
// knows, and say something of a computer that never wrote it. The first computer writes, honestly. The hub lies to the second
// one, about that change or beside it. Each time the second computer has to keep every file as it was, and say so in one line.
import { rmSync, symlinkSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import { saysBytes, saysTarget, type HubChange, type HubEntry, type HubItem, type Lie } from "../src/hostile-hub.ts";
import { LAPTOP_NAME } from "../src/stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { changed, gate, has, hostileWorld, put, refused, SYNC_MS, treeOf } from "./world.ts";

const EVIL = Buffer.from("written by the hub\n");

describe.skipIf(gate.binaries === null)("a hub that lies about files", () => {
  const world = hostileWorld({ idleExitS: 3600 });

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

  /** The record of the feed in which `path` changed, once more for the second computer and with a lie in it. */
  const lieIn = (path: string, change: (rec: HubChange, item: HubItem) => void): Lie =>
    world().hub.feed(world().twoId, world().ns, (changes) => {
      const rec = changes.find((c) => c.items.some((i) => i.path === path));
      if (rec === undefined) return false;
      change(rec, rec.items.find((i) => i.path === path)!);
      return true;
    });

  /** The first computer writes `path`, the hub changes that record, and the second computer has to keep all that it had. */
  const lies = async (o: { path: string; write: () => void; change: (rec: HubChange, item: HubItem) => void; about: string; but?: string[] }): Promise<void> => {
    const { two } = world();
    const before = treeOf(two.spacePath);
    const lie = lieIn(o.path, o.change);
    o.write();
    await told(lie);
    await refused({ on: two, about: o.about, harm: () => changed(two.spacePath, before, o.but) });
  };

  attack("the bytes of a file are changed, and every sum with them", async () => {
    const { one } = world();
    await store(EVIL);
    await both("bytes/plan.md", "the plan\n");
    await lies({ path: "bytes/plan.md", write: () => put(one, "bytes/plan.md", "the new plan\n"), change: (_, i) => saysBytes(i.entry!, EVIL), about: "bytes/plan.md" });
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
    const { one } = world();
    await both("name/a.md", "a\n");
    await lies({
      path: "name/new.md",
      write: () => put(one, "name/new.md", "new\n"),
      change: (_, i) => void (i.path = i.entry!.path = "name/other.md"),
      about: "name/other.md",
    });
  });

  attack("a file is made a program", async () => {
    const { one } = world();
    await both("mode/notes.txt", "echo first\n");
    await lies({ path: "mode/notes.txt", write: () => put(one, "mode/notes.txt", "echo second\n"), change: (_, i) => void (i.entry!.exec = true), about: "mode/notes.txt" });
  });

  attack("a link leads somewhere else", async () => {
    const { one } = world();
    await both("link/right.md", "right\n");
    await both("link/wrong.md", "wrong\n");
    await lies({ path: "link/now.md", write: () => symlinkSync("right.md", join(one.spacePath, "link", "now.md")), change: (_, i) => saysTarget(i.entry!, "wrong.md"), about: "link/now.md" });
  });

  attack("an old version comes back as the newest one", async () => {
    const { hub, one, two, twoId, ns } = world();
    let old: HubEntry | null = null;
    const listens = hub.feed(twoId, ns, (changes) => {
      old ??= structuredClone(changes.flatMap((c) => c.items).find((i) => i.path === "old/text.md")?.entry ?? null);
      return false;
    });
    await both("old/text.md", "the first version\n");
    listens.end();
    expect(old, "the first version passed by").not.toBeNull();
    put(one, "old/text.md", "the second version, with a day of work\n");
    await has(two, "old/text.md", "the second version, with a day of work\n");
    await lies({
      path: "old/beside.md",
      write: () => put(one, "old/beside.md", "beside\n"),
      change: (rec, i) => void rec.items.push({ ...structuredClone(i), path: "old/text.md", entry: { ...structuredClone(old!), version: i.entry!.version } }),
      about: "old/text.md",
      but: ["old/beside.md"],
    });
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
    const { one } = world();
    await both("gone/keep.md", "a day of work\n");
    await lies({
      path: "gone/beside.md",
      write: () => put(one, "gone/beside.md", "beside\n"),
      change: (rec) => void rec.items.push({ path: "gone/keep.md", op: "delete", entry: null, movedFrom: null }),
      about: "gone/keep.md",
      but: ["gone/beside.md"],
    });
  });

  attack("a file is left out of the whole list", async () => {
    const { hub, one, two, twoId, ns } = world();
    await both("list/keep.md", "a day of work\n");
    await both("list/other.md", "other\n");
    const before = treeOf(two.spacePath);
    // It says that its feed does not reach back that far, so the computer reads the whole list.
    const late = hub.answers(twoId, new RegExp(`^GET /v1/ns/${ns}/changes\\?`), (a) => {
      if (late.told > 0) return false;
      a.status = 410;
      a.body = Buffer.from(JSON.stringify({ error: { code: "feed_expired", message: "too old", retryable: false, details: { oldestSeq: 1 } } }));
      return true;
    });
    const lie = hub.json<{ entries: HubEntry[] }>(twoId, new RegExp(`^GET /v1/ns/${ns}/index\\?`), (page) => {
      const n = page.entries.length;
      page.entries = page.entries.filter((e) => e.path !== "list/keep.md");
      return page.entries.length < n;
    });
    put(one, "list/beside.md", "beside\n");
    await told(late);
    await told(lie);
    await refused({ on: two, about: "list/keep.md", harm: () => changed(two.spacePath, before, ["list/beside.md"]) });
  });

  attack("a delete is hidden", async () => {
    const { hub, one, two, twoId, ns } = world();
    await both("hidden/old.md", "old\n");
    const before = treeOf(two.spacePath);
    const lie = hub.feed(twoId, ns, (changes) => {
      const rec = changes.findIndex((c) => c.items.some((i) => i.path === "hidden/old.md" && i.op === "delete"));
      return rec >= 0 && changes.splice(rec, 1).length > 0;
    });
    rmSync(join(one.spacePath, "hidden", "old.md"));
    await told(lie);
    lie.end();
    // The next change of that computer is there: from it on somebody can know that one before it is missing. Which file it was
    // about nobody here knows, so the line names the computer.
    put(one, "hidden/next.md", "next\n");
    await refused({ on: two, about: LAPTOP_NAME, harm: () => changed(two.spacePath, before, ["hidden/next.md"]) });
  });

  attack("a change is in a format that this Lunafold does not know", async () => {
    const { one } = world();
    const sealed = Buffer.from("bytes that only a newer Lunafold can read");
    await store(sealed);
    await both("format/text.md", "a text\n");
    await lies({
      path: "format/text.md",
      write: () => put(one, "format/text.md", "a new text\n"),
      change: (rec, i) => {
        // Every field that could name the format, wherever it stands.
        for (const at of [rec, i, i.entry!]) Object.assign(at, { format: 99 });
        saysBytes(i.entry!, sealed);
      },
      about: "Update Lunafold",
    });
  });

  attack("a file of a kind that this Lunafold does not know", async () => {
    const { one } = world();
    await both("kind/text.md", "a text\n");
    await lies({ path: "kind/text.md", write: () => put(one, "kind/text.md", "a new text\n"), change: (_, i) => void (i.entry!.kind = "sealed"), about: "Update Lunafold" });
  });

  attack("a change is said to be of another computer", async () => {
    const { one, two, twoId } = world();
    await both("writer/a.md", "a\n");
    await lies({
      path: "writer/b.md",
      write: () => put(one, "writer/b.md", "b\n"),
      change: (rec, i) => {
        for (const at of [rec, i.entry!]) Object.assign(at, { deviceId: twoId, deviceName: two.o.deviceName });
      },
      about: "writer/b.md",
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
    await refused({ on: two, about: "older", harm });
  });
});
