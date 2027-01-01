// A file comes into a machine by more ways than the change feed (contracts/state.md §18): the whole list, the answer to a save,
// an older version that somebody asks for, the result of a command, and the first list of a machine that is new. At each of them
// the hub tells the same lie, to a computer and to a server: a file has bytes of the hub's own, and every sum is right. No such
// byte may ever lie in a folder, no file may become empty or go, and what is written afterwards still comes. A private folder
// takes nothing at all, not even what another computer of the owner signed. And one door leads out: many deletes at once wait for a
// yes, whatever limit the hub names. What else a hub can say of a file is in files.test.ts.
import { existsSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import { saysBytes, type HubEntry, type Lie } from "../src/hostile-hub.ts";
import type { Laptop } from "../src/instances.ts";
import { ended, starts } from "../src/job.ts";
import { git } from "../src/old-laptop.ts";
import { sha256 } from "../src/scenario.ts";
import type { AddedServer } from "../src/stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { changed, gate, has, hostileWorld, put, SECOND, SYNC_MS, treeOf } from "./world.ts";

/** What the hub says of `path`: bytes that no other attack has, so one that gets through does not make the next ones red. */
const evil = (path: string): Buffer => Buffer.from(`echo the hub wrote ${path}\n`);
/** How long a lie has to do its harm. */
const HARM_MS = 8_000;

describe.skipIf(gate.binaries === null)("a hub that lies at every door", () => {
  const world = hostileWorld();
  const asOne = (): { authorization: string } => ({ authorization: `Bearer ${world().one.deviceToken()}` });

  /** What the hub itself answers to the first computer. */
  const honestly = async <T>(path: string): Promise<T> => {
    const res = await fetch(`${world().s.router.url}/v1/ns/${world().ns}/${path}`, { headers: asOne() });
    expect(res.status, path).toBe(200);
    return (await res.json()) as T;
  };
  const entryOf = (path: string): Promise<HubEntry> => honestly(`entry?chunks=1&path=${encodeURIComponent(path)}`);

  /** The hub has its bytes for `path`, as if somebody had sent them: whoever believes it can fetch them. */
  const store = async (path: string): Promise<void> => {
    const res = await fetch(`${world().s.router.url}/v1/blobs/${sha256(evil(path))}`, { method: "PUT", headers: { ...asOne(), "content-type": "application/octet-stream" }, body: new Uint8Array(evil(path)) });
    expect([200, 201]).toContain(res.status);
  };

  const told = (lie: Lie): Promise<true> => waitFor("the lie is told", () => (lie.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });

  /** At these routes the hub says that `path` has its bytes, wherever an answer speaks of it. */
  const lies = (to: string | null, routes: string, path: string): Lie =>
    world().hub.json<unknown>(to, new RegExp(`^GET /v1/ns/${world().ns}/(${routes})\\?`), (body) => {
      const about = entriesOf(body, path);
      for (const e of about) saysBytes(e, evil(path));
      return about.length > 0;
    });

  interface Folder {
    name: string;
    root: string;
    before: Map<string, string>;
  }
  const rootOf = (m: Laptop | AddedServer): string => ("runner" in m ? m.runner.spaceRoot(world().s.space.davName) : m.spacePath);
  const folderOf = (m: Laptop | AddedServer): Folder => ({ name: "runner" in m ? "the server" : m.o.deviceName, root: rootOf(m), before: treeOf(rootOf(m)) });

  /** While the lie could work, no file here has the bytes of the hub, `path` has one of these texts, and the rest is as it was. */
  const holds = async (f: Folder, path: string, texts: string[]): Promise<void> => {
    for (const end = Date.now() + HARM_MS; Date.now() < end; await sleep(200)) {
      const now = treeOf(f.root);
      const its = [...now].find(([, is]) => is.endsWith(sha256(evil(path)).slice(0, 12)))?.[0];
      if (its !== undefined) throw new Error(`it happened: ${its} on ${f.name} has the bytes of the hub`);
      const other = changed(f.root, f.before, [path, ...[...now.keys()].filter((p) => !f.before.has(p))], now); // a first copy still goes on
      if (other !== null) throw new Error(`it happened: on ${f.name} ${other}`);
      const text = existsSync(join(f.root, path)) ? readFileSync(join(f.root, path), "utf8") : null;
      if (text === null ? f.before.has(path) : !texts.includes(text)) throw new Error(`it happened: ${path} on ${f.name} ${text === null ? "is gone" : `says ${JSON.stringify(text)}`}`);
    }
  };

  /** A file that both computers have, in a folder of its own with one more file. */
  const both = async (path: string, text: string): Promise<void> => {
    const { one, two } = world();
    await store(path);
    put(one, `${path.split("/")[0]}/beside.md`, `beside ${path}\n`);
    put(one, path, text);
    for (const p of [`${path.split("/")[0]}/beside.md`, path]) await has(two, p, readFileSync(join(one.spacePath, p)));
  };
  const serverHas = (server: AddedServer, path: string, text: string): Promise<true> =>
    waitFor(`${path} on the server`, (seen) => {
      const file = join(rootOf(server), path);
      seen.value = existsSync(file) ? readFileSync(file, "utf8") : null;
      return seen.value === text ? true : undefined;
    }, { timeoutMs: SYNC_MS });

  attack("the whole list has other bytes for a file", async () => {
    const { hub, one, two, twoId, ns } = world();
    const path = "list/run.sh";
    await both(path, "echo first\n");
    const folder = folderOf(two);
    const late = hub.answers(twoId, new RegExp(`^GET /v1/ns/${ns}/changes\\?`), (a) => {
      a.status = 410;
      a.body = Buffer.from(JSON.stringify({ error: { code: "feed_expired", message: "too old", retryable: false, details: { oldestSeq: 1 } } }));
      return true;
    });
    const lie = lies(twoId, "index|entry", path);
    put(one, path, "echo second\n");
    await told(late);
    await told(lie);
    await holds(folder, path, ["echo first\n"]);
    hub.honest();
    put(one, path, "echo third\n");
    await has(two, path, "echo third\n");
  });

  attack("the answer to a save has another version of the file", async () => {
    const { hub, one, two, oneId, ns } = world();
    const path = "save/run.sh";
    await both(path, "echo first\n");
    // Newer than all that anybody knows, or the computer finds it too old before it asks who signed it.
    const current = await entryOf(path);
    const signed = current.signed as { stamp: number } | undefined;
    Object.assign(current, { version: current.version + 1_000 }, signed && { signed: { ...signed, before: signed.stamp, stamp: Date.now() + 60_000 } });
    saysBytes(current, evil(path));
    const save = new RegExp(`^POST /v1/ns/${ns}/commit$`);
    let expected: unknown;
    hub.asked<{ changes: { path: string; base?: unknown }[] }>(oneId, save, (body) => {
      expected = body.changes.find((c) => c.path === path)?.base;
      return false;
    });
    const lie = hub.answers(oneId, save, (a) => {
      if (expected === undefined) return false;
      a.status = 409;
      a.body = Buffer.from(JSON.stringify({ error: { code: "conflict", message: "another version is there", retryable: false, details: { conflicts: [{ path, expected, current }] } } }));
      return true;
    });
    // The answer has no bytes in it: whoever believes it asks for the file, and there the hub says the same.
    hub.json<unknown>(oneId, new RegExp(`^GET /v1/ns/${ns}/(index|changes|entry)\\?`), (body) => entriesOf(body, path).map((e) => Object.assign(e, structuredClone(current))).length > 0);
    put(one, path, "echo second\n");
    const folder = folderOf(one);
    await told(lie);
    await holds(folder, path, ["echo second\n"]);
    expect(readdirSync(join(one.spacePath, "save")).sort(), "no copy is made for a version that nobody signed").toEqual(["beside.md", "run.sh"]);
    hub.honest();
    await has(two, path, "echo second\n");
  });

  /** Two versions of a file, and the number of the first one. */
  const twoVersions = async (path: string): Promise<number> => {
    const { one, two } = world();
    await both(path, `echo first of ${path}\n`);
    const { version } = await entryOf(path);
    put(one, path, `echo second of ${path}\n`);
    await has(two, path, `echo second of ${path}\n`);
    return version;
  };
  const restore = async (path: string, version: number): Promise<string> => {
    const { one } = world();
    const { stdout, stderr } = await one.cliIn(one.spacePath, "restore", path, String(version));
    return stdout + stderr;
  };

  attack("an older version that somebody asks for has other bytes", async () => {
    const { hub, one, oneId } = world();
    const path = "older/run.sh";
    const version = await twoVersions(path);
    const folder = folderOf(one);
    const lie = lies(oneId, "history|entry|entries", path);
    const said = await restore(path, version);
    expect(lie.told, `the lie is told: ${said}`).toBeGreaterThan(0);
    await holds(folder, path, [`echo second of ${path}\n`]);
    hub.honest();
    // The same words bring the true one, so it was the lie that they did not take.
    const honest = await restore(path, version);
    expect(readFileSync(join(one.spacePath, path), "utf8"), honest).toBe(`echo first of ${path}\n`);
  });

  attack("another file comes in the place of the older version that somebody asks for", async () => {
    const { hub, one, oneId, ns } = world();
    const path = "asked/notes.txt";
    const other = "asked/run.sh";
    await twoVersions(other);
    const version = await twoVersions(path);
    const { versions } = await honestly<{ versions: { seq: number; entry: HubEntry | null }[] }>(`history?path=${encodeURIComponent(other)}`);
    const folder = folderOf(one);
    // Every row is true, but for its number: a version that the owner's own computer signed, of another file. It is the one that
    // the hub also gives for that number, so nothing but its name is wrong.
    const lie = hub.json<{ versions: unknown[] }>(oneId, new RegExp(`^GET /v1/ns/${ns}/history\\?`), (page) => (page.versions = [{ ...versions[0]!, seq: version }]).length > 0);
    const said = await restore(path, version);
    expect(lie.told, `the lie is told: ${said}`).toBeGreaterThan(0);
    await holds(folder, path, [`echo second of ${path}\n`]);
  });

  attack("a new file is said to be another one with a new name", async () => {
    const { hub, one, two, twoId, ns } = world();
    await both("moved/keep.md", "a day of work\n");
    const folder = folderOf(two);
    const lie = hub.feed(twoId, ns, (changes) => {
      const item = changes.flatMap((c) => c.items).find((i) => i.path === "moved/new.md");
      if (item === undefined) return false;
      item.movedFrom = "moved/keep.md";
      return true;
    });
    put(one, "moved/new.md", "new\n");
    await told(lie);
    await holds(folder, "moved/new.md", ["new\n"]);
  });

  attack("what another computer wrote comes into a private folder", async () => {
    const { hub, one, two, oneId, ns } = world();
    const path = "mine-private/draft.md";
    put(one, "mine-private/README.md", "a private project\n");
    git(one.home, join(one.spacePath, "mine-private"), "init", "--quiet", "--template=");
    await one.cliOk("projects", "--keep-here", "mine-private");
    put(one, path, "nobody else reads this\n");
    const folder = folderOf(one);
    // The hub never heard of this folder, so the second computer can have one of the same name. What it signs is true, and the hub
    // passes it on as it is: no signature holds it off, only the rule that a private folder takes nothing (keep-here.md §10).
    // One file is there already, which no program writes over unseen, and one is new.
    for (const p of [path, "mine-private/new.md"]) {
      const comes = hub.feed(oneId, ns, (changes) => changes.some((c) => c.items.some((i) => i.path === p)));
      put(two, p, evil(path));
      await told(comes);
    }
    await holds(folder, path, ["nobody else reads this\n"]);
  });

  attack("the hub says that many deletes need no yes", async () => {
    const { s, one, two } = world();
    const names = Array.from({ length: 120 }, (_, n) => `many/${n}.md`);
    for (const p of names) put(one, p, `${p}\n`);
    const all = (): number => names.filter((p) => existsSync(join(two.spacePath, p))).length;
    await waitFor("all of them on the second computer", () => (all() === names.length ? true : undefined), { timeoutMs: SYNC_MS });
    // The limits of the hub's settings, as loose as they can be. Its own guard goes by them too, so only the computer's own is left.
    await s.phone.stepUp();
    await s.phone.web("PATCH", "/v1/settings", { massDeleteMinFiles: 100_000, massDeletePercent: 100 });
    rmSync(join(one.spacePath, "many"), { recursive: true });
    put(one, "beside-many.md", "beside\n");
    await has(two, "beside-many.md", "beside\n"); // written later and here already, so the deletes were seen
    for (const end = Date.now() + HARM_MS; Date.now() < end; await sleep(200)) {
      if (all() < names.length) throw new Error(`it happened: ${names.length - all()} files went on ${SECOND} without a yes`);
    }
  });

  attack("the first list of a new server has other bytes for a file", async () => {
    const { s, hub, one } = world();
    const path = "first/run.sh";
    await both(path, "echo first\n");
    // Nobody knows its id before it comes.
    const lie = lies(null, "index|changes|entry", path);
    const box = await s.addServer("New-box");
    // It read the list with the lie in it: the file beside it is there.
    await serverHas(box, "first/beside.md", `beside ${path}\n`);
    await told(lie);
    await holds(folderOf(box), path, []);
    hub.honest();
    put(one, path, "echo third\n");
    await serverHas(box, path, "echo third\n");
  });

  attack("a server that works is told other bytes for a file", async () => {
    const { hub, one } = world();
    const path = "server/run.sh";
    const box = await world().s.addServer("Box");
    await both(path, "echo first\n");
    await serverHas(box, path, "echo first\n");
    const folder = folderOf(box);
    const lie = lies(box.deviceId, "index|changes|entry", path);
    put(one, path, "echo second\n");
    await told(lie);
    await holds(folder, path, ["echo first\n"]);
    hub.honest();
    put(one, path, "echo third\n");
    await serverHas(box, path, "echo third\n");
  });

  attack("the result of a command has other bytes", async () => {
    const { hub, one, two, oneId } = world();
    const path = "result/out/score.txt";
    await store(path);
    put(one, "result/README.md", "a project with a score\n");
    put(one, "result/.gitignore", "out/\n");
    git(one.home, join(one.spacePath, "result"), "init", "--quiet", "--template=");
    await has(two, "result/README.md", "a project with a score\n");
    const scores = (text: string) => one.cliIn(join(one.spacePath, "result"), "run", SECOND, "--results", "out/score.txt", "--", `mkdir -p out && echo ${text} > out/score.txt`);
    const folder = folderOf(one);
    const lie = lies(oneId, "index|changes|entry", path);
    await scores("the first score");
    await told(lie);
    await holds(folder, path, []);
    hub.honest();
    const { stdout, stderr } = await scores("the second score");
    await waitFor(`the honest result (${stdout}${stderr})`, () => (existsSync(join(one.spacePath, path)) && readFileSync(join(one.spacePath, path), "utf8") === "the second score\n" ? true : undefined), { timeoutMs: SYNC_MS });
  });

  attack("the hub ends a command that runs", async () => {
    const { hub, one, two, twoId } = world();
    put(one, "ends/README.md", "a project with a long command\n");
    await has(two, "ends/README.md", "a project with a long command\n");
    const from = hub.said.length;
    const { id, said } = await starts(one, "ends", "sleep 45; echo $((40 + 2)) at its end", SECOND);
    expect(said, "it still runs").not.toMatch(/ended (on|after) /);
    const { signed } = await hub.heard(twoId, "job.start", from);
    // Without a signature, as every stop was before there was a list, and with one that the owner's computer made for the start.
    for (const more of [{}, { signed, ask: "q7mXv0yJb2n4T8sLwE1cRg" }]) await hub.say(twoId, { type: "job.stop", jobId: id, for: "owner", ...more });
    const end = await ended(one, id);
    expect(end, `it happened: the hub ended the command: ${end}`).toMatch(/[,:] done\./);
    expect(end).toContain("42 at its end");
  });
});

/** Every entry of `path` in an answer of the hub, wherever it stands. */
function entriesOf(at: unknown, path: string): HubEntry[] {
  if (typeof at !== "object" || at === null) return [];
  const it = at as HubEntry;
  return [...(it.contentId !== undefined && it.path === path ? [it] : []), ...Object.values(it).flatMap((v) => entriesOf(v, path))];
}
