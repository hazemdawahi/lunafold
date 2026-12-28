// Databases on a synced folder while a program uses them (state.md §8.3, D-1074 to D-1077), with the real SQLite in
// processes of its own on three computers and a server: a database is whole wherever it lands or it is not there, no row is
// lost when two computers wrote, the status says what waits and why, and everything else syncs meanwhile.
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { createInterface } from "node:readline";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import type { BootstrapResult } from "../src/phone.ts";
import { step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** Five tries of a version that waits take 52 s, and the look at what waits comes at least once a minute. */
const WAIT = { timeoutMs: 180_000, intervalMs: 500 };
const SCENE_MS = 900_000;
/** A round of the file sync: what a program wrote has gone up, or is not going to. */
const QUIET_MS = 6_000;

/** A program that has a database open: each line on its stdin is one statement, and it answers with the rows. */
const PROGRAM = `
import { DatabaseSync } from "node:sqlite";
import { createInterface } from "node:readline";
const db = new DatabaseSync(process.argv[1]);
db.exec("PRAGMA busy_timeout = 5000");
for await (const line of createInterface({ input: process.stdin })) {
  const sql = JSON.parse(line);
  if (sql === null) db.close();
  let answer = {};
  try { if (sql !== null) answer = { rows: db.prepare(sql).all() }; } catch (e) { answer = { error: String(e) }; }
  process.stdout.write(JSON.stringify(answer) + "\\n");
  if (sql === null) break;
}
process.stdin.destroy();
`;

const programs = new Set<ChildProcessWithoutNullStreams>();

class App {
  private readonly child: ChildProcessWithoutNullStreams;
  private readonly answers: AsyncIterator<string>;
  private stderr = "";
  private readonly gone: Promise<void>;

  constructor(file: string) {
    mkdirSync(dirname(file), { recursive: true });
    this.child = spawn(process.execPath, ["--no-warnings", "--input-type=module", "-e", PROGRAM, file], { stdio: "pipe" });
    this.child.stderr.on("data", (c: Buffer) => (this.stderr += c.toString("utf8")));
    this.answers = createInterface({ input: this.child.stdout })[Symbol.asyncIterator]();
    programs.add(this.child);
    this.gone = new Promise((resolve) =>
      this.child.on("exit", () => {
        programs.delete(this.child);
        resolve();
      }),
    );
  }

  private async ask(what: string | null): Promise<Record<string, unknown>[]> {
    this.child.stdin.write(`${JSON.stringify(what)}\n`);
    const line = await this.answers.next();
    if (line.done === true) throw new Error(`the program ended at ${String(what)}: ${this.stderr}`);
    const { rows, error } = JSON.parse(line.value) as { rows?: Record<string, unknown>[]; error?: string };
    if (error !== undefined) throw new Error(`${String(what)}: ${error}`);
    return rows ?? [];
  }

  /** Runs statements, one after the other: the rows of the last one. */
  async sql(...statements: string[]): Promise<Record<string, unknown>[]> {
    let rows: Record<string, unknown>[] = [];
    for (const s of statements) rows = await this.ask(s);
    return rows;
  }

  /** The way most apps have one open: with a -wal. */
  async wal(): Promise<this> {
    await this.sql("PRAGMA journal_mode = WAL", "CREATE TABLE IF NOT EXISTS item (id INTEGER PRIMARY KEY, name TEXT UNIQUE)");
    return this;
  }

  /** Adds the rows `<who> 1` to `<who> n`, from `from` on, each in a transaction of its own. */
  async add(who: string, n: number, from = 1): Promise<void> {
    for (let i = from; i < from + n; i++) await this.sql(`INSERT INTO item (name) VALUES ('${who} ${i}')`);
  }

  async close(): Promise<void> {
    await this.ask(null);
    await this.gone;
  }

  /** As with kill -9: what it wrote stays in the -wal. */
  async kill(): Promise<void> {
    this.child.kill("SIGKILL");
    await this.gone;
  }
}

const names = (who: string, n: number) => Array.from({ length: n }, (_, i) => `${who} ${i + 1}`);

interface Warning {
  code: string;
  deviceId: string | null;
  details: Record<string, unknown> | null;
}

if (gate.binaries === null) {
  it.skip(`databases in use wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("databases that a program has open", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let a: Laptop;
  let b: Laptop;

  /** One more computer, without a disk of its own (`addLaptop`): it takes no session. */
  const computer = async (n: number): Promise<Laptop> => {
    const s = stack();
    const name = `e2e-laptop-${n}`;
    const made = (await s.phone.bearer<BootstrapResult["laptop"]>(s.boot.admin.token, "POST", "/v1/devices", { kind: "laptop", name })).body;
    const l = new Laptop({ ...a.o, dir: join(s.runDir, `l${n}`), logFile: join(s.logsDir, `daemon-${n}.log`), boot: { ...s.boot, laptop: made }, deviceName: name });
    s.moreLaptops.push(l);
    l.writeConfig();
    await l.storeToken(made.token);
    await l.start();
    return l;
  };
  const on = (l: Laptop, path: string) => join(l.spacePath, path);
  const text = (p: string) => (existsSync(p) ? readFileSync(p, "utf8") : null);
  const write = (p: string, content: string) => {
    mkdirSync(dirname(p), { recursive: true });
    writeFileSync(p, content);
  };
  /** What a program finds in the database: a copy of it is opened, with its -wal, so that this look changes nothing. */
  const rows = async (file: string): Promise<string[]> => {
    const dir = mkdtempSync(join(stack().runDir, "look-"));
    const copy = join(dir, "copy.db");
    try {
      copyFileSync(file, copy);
      if (existsSync(`${file}-wal`)) copyFileSync(`${file}-wal`, `${copy}-wal`);
      const app = new App(copy);
      expect(await app.sql("PRAGMA integrity_check"), file).toEqual([{ integrity_check: "ok" }]);
      const got = (await app.sql("SELECT name FROM item ORDER BY id")).map((r) => String(r["name"]));
      await app.close();
      return got;
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  };
  const has = (file: string, want: string[]) =>
    waitFor(`${file} has ${want.length} rows`, async (seen) => {
      // While it is put in place the look may fail; what is there in the end counts.
      const got = existsSync(file) ? await rows(file).catch((e: unknown) => String(e)) : "not there";
      seen.value = got;
      return JSON.stringify([...got].sort()) === JSON.stringify([...want].sort()) ? true : undefined;
    }, { ...WAIT, intervalMs: 1_000 });
  /** Another file goes from one computer to the other. */
  const goesAlong = async (from: Laptop, to: Laptop, path: string): Promise<void> => {
    write(on(from, path), `${path}\n`);
    await waitFor(`${path} arrives`, () => (text(on(to, path)) === `${path}\n` ? true : undefined), WAIT);
  };
  const inUse = async (l: Laptop, path: string) =>
    ((await stack().phone.status()) as { warnings: Warning[] }).warnings.find((w) => w.code === "unsafe_path" && w.deviceId === l.o.boot.laptop.device.deviceId && w.details?.["path"] === path && w.details["rule"] === "in_use");
  const hub = async (): Promise<{ head: number; paths: string[] }> => {
    const s = stack();
    const page = (await s.phone.bearer<{ asOfSeq: number; entries: { path: string }[] }>(a.deviceToken(), "GET", `/v1/ns/${s.spaceNs}/index?limit=1000`)).body;
    return { head: page.asOfSeq, paths: page.entries.map((e) => e.path) };
  };
  const quiet = async (...computers: Laptop[]): Promise<void> => {
    let [last, since] = [-1, Date.now()];
    await waitFor("the computers are level", async (seen) => {
      const { head } = await hub();
      const spaces = await Promise.all(computers.map(async (l) => (await l.control.status()).spaces.find((x) => x.spaceId === stack().spaceNs)));
      seen.value = { head, spaces };
      if (head !== last || !spaces.every((x) => x?.state === "idle" && x.pendingUploads === 0 && x.pendingDownloads === 0)) [last, since] = [head, Date.now()];
      return Date.now() - since > QUIET_MS ? true : undefined;
    }, WAIT);
  };
  /** The files of SQLite in a folder of a computer, but its notes about the -wal, which never travel. */
  const databases = (dir: string) => readdirSync(dir).filter((n) => n.includes(".db") && !n.endsWith("-shm")).sort();

  beforeAll(async () => {
    const s = stack();
    if (s.laptop === null) throw new Error("the stack has no laptop");
    a = s.laptop;
    b = await computer(2);
  });
  afterAll(() => {
    for (const p of programs) p.kill("SIGKILL");
  });

  it("an app stays open here while another computer uses its database: no row is lost, and other files go on", async () => {
    const path = "shop/app.db";
    await step("a closed database syncs", "D-1074", async () => {
      const app = await new App(on(a, path)).wal();
      await app.add("first", 10);
      await app.close();
      await has(on(b, path), names("first", 10));
      await quiet(a, b);
    });

    const app = await step("the app is open here, and another computer writes into the database", "D-1075", async () => {
      const open = await new App(on(a, path)).wal();
      await open.add("here", 20);
      const other = await new App(on(b, path)).wal();
      await other.add("there", 5);
      await other.close();
      await goesAlong(b, a, "shop/notes-1.md");
      await goesAlong(a, b, "shop/notes-2.md");
      return open;
    });

    await step("the status says what waits, and other files go on", "state.md §8.3", async () => {
      const w = await waitFor("the line about the database", () => inUse(a, path), WAIT);
      expect(w.details).toMatchObject({ path, rule: "in_use", database: true });
      expect(await a.cliOk("status")).toContain("app.db is in use. It syncs when the program closes it.");
      await goesAlong(b, a, "shop/notes-3.md");
      await goesAlong(a, b, "shop/notes-4.md");
      expect((await app.sql("PRAGMA integrity_check", "SELECT count(*) AS n FROM item"))[0], "the app has its own rows and nobody else's").toEqual({ n: 30 });
    });

    await step("the app goes on and closes: both are there, each as a whole, on both computers", "D-1076", async () => {
      await app.add("here", 10, 21);
      await app.close();
      await waitFor("the line is gone", async () => ((await inUse(a, path)) === undefined ? true : undefined), WAIT);
      const [mine, theirs] = [[...names("first", 10), ...names("here", 30)], [...names("first", 10), ...names("there", 5)]];
      const want = [mine, theirs].map((x) => [...x].sort());
      for (const l of [a, b]) {
        await waitFor(`two whole databases in ${l.spacePath}`, async (seen) => {
          const files = databases(join(l.spacePath, "shop")).filter((n) => !n.endsWith("-wal"));
          const got: unknown[] = [];
          for (const f of files) got.push((await rows(on(l, `shop/${f}`)).catch((e: unknown) => [String(e)])).sort());
          seen.value = { files, rows: got.map((g) => (g as string[]).length) };
          return got.length === 2 && want.every((x) => got.some((g) => JSON.stringify(g) === JSON.stringify(x))) ? true : undefined;
        }, { ...WAIT, intervalMs: 1_000 });
      }
      await quiet(a, b);
      const [here, there] = [databases(join(a.spacePath, "shop")), databases(join(b.spacePath, "shop"))];
      expect(here).toEqual(there);
      expect(here.filter((n) => n.endsWith("-wal") && !here.includes(n.slice(0, -"-wal".length))), "no -wal without its database").toEqual([]);
      expect((await hub()).paths.filter((p) => /-(shm|journal)$/.test(p))).toEqual([]);
    });
  }, SCENE_MS);

  it("the folder of a database server stays on its computer, and the rest of the project arrives", async () => {
    write(on(a, "pg/pgdata/PG_VERSION"), "18\n");
    write(on(a, "pg/pgdata/global/pg_control"), "its state");
    write(on(a, "pg/pgdata/base/1/1259"), "a table");
    write(on(a, "pg/pgdata/pg_wal/000000010000000000000001"), "a log");
    write(on(a, "pg/redis/appendonlydir/appendonly.aof.manifest"), "file appendonly.aof.1.incr.aof seq 1 type i\n");
    write(on(a, "pg/redis/appendonlydir/appendonly.aof.1.incr.aof"), "SET a 1\n");
    write(on(a, "pg/redis/dump.rdb"), "REDIS");
    await goesAlong(a, b, "pg/schema/one.sql");
    await waitFor("the file beside Redis's folder arrives", () => (text(on(b, "pg/redis/dump.rdb")) === "REDIS" ? true : undefined), WAIT);
    await quiet(a, b);
    expect((await hub()).paths.filter((p) => p.startsWith("pg/")).sort()).toEqual(["pg/redis", "pg/redis/dump.rdb", "pg/schema", "pg/schema/one.sql"]);
    expect([existsSync(on(b, "pg/pgdata")), existsSync(on(b, "pg/redis/appendonlydir"))]).toEqual([false, false]);
    expect(text(on(a, "pg/pgdata/base/1/1259"))).toBe("a table");
  }, SCENE_MS);

  it("a new computer joins while an app is open: a database it gets is whole, or it is not there and the status counts it", async () => {
    const old = await new App(on(a, "crm/crm.db")).wal();
    await old.add("synced", 10);
    await old.close();
    await has(on(b, "crm/crm.db"), names("synced", 10));
    await quiet(a, b);
    const [again, fresh] = [await new App(on(a, "crm/crm.db")).wal(), await new App(on(a, "crm/fresh.db")).wal()];
    await again.add("later", 10);
    await fresh.add("new", 10);

    const c = await computer(3);
    await goesAlong(a, c, "crm/notes.md");
    await has(on(c, "crm/crm.db"), names("synced", 10));
    // The status counts what waits at once. It names the program after gitLockMaxWaitMs, ten minutes, as for a lock of git.
    await sleep(QUIET_MS);
    const space = (await a.control.status()).spaces.find((x) => x.spaceId === stack().spaceNs);
    expect(space, "both databases wait here").toMatchObject({ state: "syncing", pendingDownloads: 0 });
    expect(space?.pendingUploads).toBeGreaterThanOrEqual(2);
    expect(await a.cliOk("status")).toMatch(/\d files wait to go up, the oldest since/);
    expect(databases(join(c.spacePath, "crm")), "nothing of the new one").toEqual(["crm.db"]);

    await again.close();
    await fresh.kill();
    for (const l of [b, c]) {
      await has(on(l, "crm/crm.db"), [...names("synced", 10), ...names("later", 10)]);
      await has(on(l, "crm/fresh.db"), names("new", 10));
    }
    for (const path of ["crm/crm.db", "crm/fresh.db"]) await waitFor("the lines are gone", async () => ((await inUse(a, path)) === undefined ? true : undefined), WAIT);
    await quiet(a, b, c);
    for (const l of [a, b, c]) expect(databases(join(l.spacePath, "crm")).filter((n) => !n.endsWith("-wal")), "no copy beside them").toEqual(["crm.db", "fresh.db"]);
  }, SCENE_MS);

  it("a database that a job on the server writes comes home whole, whether the job closes it or is killed", async () => {
    const s = stack();
    if (s.runner === null) throw new Error("the stack has no server");
    write(on(a, "train/main.py"), "train\n");
    await s.phone.web("POST", "/v1/machine/start", {});
    const there = join(s.runner.spaceRoot(s.space.davName), "train");
    await waitFor("the project is on the server", () => (text(join(there, "main.py")) === "train\n" ? true : undefined), WAIT);
    const [closed, killed] = [await new App(join(there, "results.db")).wal(), await new App(join(there, "metrics.db")).wal()];
    await Promise.all([closed.add("step", 200), killed.add("loss", 200)]);
    await closed.close();
    await killed.kill();
    for (const l of [a, b]) {
      await has(on(l, "train/results.db"), names("step", 200));
      await has(on(l, "train/metrics.db"), names("loss", 200));
      expect(databases(join(l.spacePath, "train")).filter((n) => !n.endsWith("-wal")).map((n) => basename(n))).toEqual(["metrics.db", "results.db"]);
    }
  }, SCENE_MS);
});
