// The database of a project on a new computer (contracts/environment.md §11.1, §11.7), the whole way with the real programs:
// the hub, two daemons, their files and their values. Docker and Homebrew are stand-ins (src/docker-stand-in.ts,
// src/homebrew-stand-in.ts), so this proves what Lunafold asks them and when, not that they understand it.
//
//   1  The old computer has six projects and is then gone for good. On the new one, without Docker, each project with a database
//      has its line and does not count as ready. He opens Docker, and without another word the Postgres and the Redis of shop
//      start, once, after its .env. blog wanted the same port, lab mounts a folder, base has a Supabase, attic is not in use.
//      He stops his database: it stays so.
//   2  On a Mac, the databases that Homebrew started there start here, also when Homebrew itself comes after everything else, but
//      none of a kind that was here before.
//   3  A server wrote the Compose file since: nothing of it starts.
//
// Both computers are this machine, so what the old one ran is gone from its ports before the new one comes.
import { existsSync, readFileSync } from "node:fs";
import { createServer } from "node:net";
import { dirname, join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { WORK_HERE, type BackWatch, type Wanted } from "../src/coming-back.ts";
import { roomFor } from "../src/disk-image.ts";
import { Databases, Docker, type Composed, type DockerCall } from "../src/docker-stand-in.ts";
import { Downloads } from "../src/downloads.ts";
import { Homebrew, type Brewed } from "../src/homebrew-stand-in.ts";
import { runOnce, type Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { gone, holding, Hub, hubText, installs, lastTouched, newestFirst, saying, startsWithProjects, switches, toldAll } from "../src/new-laptop.ts";
import { git, makeSetup, put, work, writeSession, type OldSession } from "../src/old-laptop.ts";
import { bringWith, letInWithKey, stepUpWithKey, type OpenKey } from "../src/owner-key.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const HOSTNAME = "MacBook-Air.local";
const READY_MS = 240_000;
const MAC = process.platform === "darwin";

/** What may stand in no list, line, log and argument. */
const PASSWORD = "whale-lantern-5521-quartz";
const USER = "shop_keeper_7";
const DATABASE = "shop_orders_7";
const APP_KEY = "harbor-violet-9034-cedar";
const MARKS = [PASSWORD, USER, DATABASE, APP_KEY];

if (gate.binaries === null) {
  it.skip(`the databases of a new computer wait for: ${gate.missing.join("; ")}`, () => {});
}

/** The computer that these tests start on, and all that ends with them. `downloads` is there once the stack is. */
function world() {
  const ends: { stop(): Promise<void> }[] = [];
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `databases-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" }, routerNumbers: { ownerKeysMax: 4 } });
  });
  afterAll(async () => {
    for (const x of ends) await x.stop();
    await downloads?.stop();
  });
  const until = <T extends { stop(): Promise<void> }>(x: T): T => {
    ends.push(x);
    return x;
  };
  return { stack, until, from: () => downloads as Downloads };
}

const folder = (c: Laptop, project: string): string => join(c.spacePath, project);
const composeFile = (c: Laptop, project: string): string => join(folder(c, project), "compose.yaml");

/** A project as its owner left it, and the day of his last session there. */
function makeProject(c: Laptop, project: string, days: number, files: Record<string, string>): OldSession {
  put(c.spacePath, `${project}/README.md`, `# ${project}\n`);
  put(c.spacePath, `${project}/.gitignore`, ".env\nnode_modules/\n");
  for (const [path, text] of Object.entries(files)) put(c.spacePath, `${project}/${path}`, text);
  git(c.home, folder(c, project), "init", "--quiet", "--template=", "--initial-branch=main");
  git(c.home, folder(c, project), "add", ".");
  git(c.home, folder(c, project), "commit", "--quiet", "-m", `Start ${project}`);
  return writeSession(c.claudeConfigDir, c.spacePath, { project, days, title: `Work in ${project}` });
}

const POSTGRES = (port: number, volume = "data:/var/lib/postgresql"): string => `services:\n  db:\n    image: postgres:18-alpine\n    environment:\n      POSTGRES_PASSWORD: postgres\n    ports: ["${port}:5432"]\n    volumes: ["${volume}"]\n${volume.startsWith("data:") ? "volumes:\n  data:\n" : ""}`;

/** What Compose says of `POSTGRES`: its own words for a mount, a port and a network. */
const postgres = (c: Laptop, project: string, port: number, bind = false) => (): Composed => ({
  name: project,
  services: {
    db: {
      command: null, entrypoint: null, environment: { POSTGRES_PASSWORD: "postgres" }, image: "postgres:18-alpine", networks: { default: null },
      ports: [{ mode: "ingress", target: 5432, published: String(port), protocol: "tcp" }],
      volumes: [bind ? { type: "bind", source: join(folder(c, project), "data"), target: "/var/lib/postgresql", bind: {} } : { type: "volume", source: "data", target: "/var/lib/postgresql", volume: {} }],
    },
  },
  networks: { default: { name: `${project}_default`, ipam: {} } },
  ...(!bind && { volumes: { data: { name: `${project}_data` } } }),
});

interface Noted { databases?: { files: string[]; service?: string; kind: string }[]; homebrew?: { formulae: { name: string; started?: boolean }[] }; installed?: { lock: string }[] }

/** The old computer's own list at the hub, once it is as it should be. */
const listOf = (s: Stack, old: Laptop, whole: (l: Noted) => boolean): Promise<string> =>
  waitFor("the list has it all", async (seen) => {
    const text = await hubText(s, old, `config/devices/${s.boot.laptop.device.deviceId}/manifest.json`).catch(() => "{}");
    seen.value = text;
    return whole(JSON.parse(text) as Noted) ? text : undefined;
  }, { timeoutMs: 120_000, intervalMs: 1_000 });

/** The owner's key, and at the hub a copy for it of each of these files: with it values come while the old computer is off. */
async function sealed(s: Stack, files: string[]): Promise<void> {
  const made = await stepUpWithKey(s.phone);
  const { passkeyId } = await s.phone.me();
  await waitFor("a copy of every .env for the owner's key", async (seen) => {
    const known = (await s.phone.values()).files;
    seen.value = known.map((f) => `${f.root}/${f.name}`);
    return files.every((p) => known.some((f) => `${f.root}/${f.name}` === p && f.copies.some((c) => c.to === passkeyId && c.sealKey === made))) ? true : undefined;
  }, { timeoutMs: 120_000 });
}

/** It joins with one Face ID, which brings the values too. */
async function joins(s: Stack, c: NewComputer, want: Wanted, files: number, tools: Homebrew | null = null): Promise<BackWatch> {
  let key: OpenKey | null = null;
  const { back } = await new Hub(s).join(c, tools, want, async (id, number) => (key = await letInWithKey(s.phone, id, number)));
  if (files > 0) expect(await bringWith(s.phone, s.boot.deploymentId, c.deviceId as string, key)).toBe(files);
  await back.says(WORK_HERE, READY_MS);
  return back;
}

/** Whether this computer has the address ::1, as Lunafold asks it. */
const six = (): Promise<boolean> =>
  new Promise((done) => {
    const s = createServer();
    s.once("error", () => done(false));
    s.listen(0, "::1", () => s.close(() => done(true)));
  });

describe.skipIf(gate.binaries === null)("the databases of a new computer, in Docker", () => {
  const { stack, until, from } = world();
  const IN_USE = ["shop", "blog", "lab", "base", "notes"];
  let next: NewComputer;
  let docker: Docker;
  let want: Wanted;
  let at: { db: number; cache: number; lab: number; attic: number };

  const files = (c: Laptop): Record<string, () => Composed> => ({
    shop: () => {
      const values = Object.fromEntries(readFileSync(join(folder(c, "shop"), ".env"), "utf8").split("\n").filter((l) => l !== "").map((l) => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)]));
      const one = postgres(c, "shop", at.db)();
      const db = one.services.db as Record<string, unknown>;
      Object.assign(db, { restart: "unless-stopped", healthcheck: { test: ["CMD", "pg_isready"] }, environment: { POSTGRES_USER: values.DB_USER, POSTGRES_PASSWORD: values.DB_PASSWORD, POSTGRES_DB: DATABASE, APP_KEY: values.APP_KEY } });
      one.services.cache = { command: null, entrypoint: null, image: "redis:8-alpine", networks: { default: null }, ports: [{ mode: "ingress", target: 6379, published: String(at.cache), protocol: "tcp" }] };
      return one;
    },
    blog: postgres(c, "blog", at.db),
    lab: postgres(c, "lab", at.lab, true),
    attic: postgres(c, "attic", at.attic),
  });

  it("the old computer writes down what ran, and nothing of what is in it", async () => {
    const s = stack();
    const old = s.laptop as Laptop;
    await old.stop();
    const [db, cache, lab, attic] = (await Databases.free(4)) as [number, number, number, number];
    at = { db, cache, lab, attic };
    makeSetup(old);
    const shop = `services:
  db:
    image: postgres:18-alpine
    restart: unless-stopped
    environment:
      POSTGRES_USER: \${DB_USER}
      POSTGRES_PASSWORD: \${DB_PASSWORD}
      POSTGRES_DB: \${DB_NAME}
      APP_KEY: \${APP_KEY}
    healthcheck:
      test: ["CMD", "pg_isready"]
    ports: ["${db}:5432"]
    volumes: ["data:/var/lib/postgresql"]
  cache:
    image: redis:8-alpine
    ports: ["${cache}:6379"]
volumes:
  data:
`;
    const values = `DB_USER=${USER}\nDB_PASSWORD=${PASSWORD}\nDB_NAME=${DATABASE}\nAPP_KEY=${APP_KEY}\nDATABASE_URL=postgres://${USER}:${PASSWORD}@localhost:${db}/${DATABASE}\nREDIS_URL=redis://localhost:${cache}\n`;
    const sessions = [
      makeProject(old, "shop", 1, { ...from().project("shop-kit", "shop"), "compose.yaml": shop, ".env": values }),
      makeProject(old, "blog", 2, { "compose.yaml": POSTGRES(db) }),
      makeProject(old, "lab", 3, { "compose.yaml": POSTGRES(lab, "./data:/var/lib/postgresql") }),
      makeProject(old, "base", 4, { "supabase/config.toml": 'project_id = "base"\n' }),
      makeProject(old, "notes", 5, from().project("notes-kit", "notes")),
      makeProject(old, "attic", 40, { "compose.yaml": POSTGRES(attic) }),
    ];
    for (const project of ["shop", "notes"]) await installs(old, project);
    for (const x of sessions) lastTouched(folder(old, x.project), Math.max(x.days, 30));

    const his = until(await Docker.make());
    for (const [project, says] of Object.entries(files(old))) his.files.set(composeFile(old, project), says);
    await his.appear().open();
    await his.up(composeFile(old, "blog")); // before shop, at the same port
    await his.quit("blog-db-1");
    for (const project of ["shop", "lab", "attic"]) await his.up(composeFile(old, project));
    his.supabase(folder(old, "base"));
    old.o.env = { ...switches(from(), null, 10), LUNAFOLD_TEST_DOCKER: his.program };
    await startsWithProjects(s, old);

    await step("its list has each database by its files, its name in them and its kind", "environment.md §11.1", async () => {
      const text = await listOf(s, old, (l) => l.databases?.length === 6 && l.installed?.length === 2);
      const one = (project: string, service: string, kind: string) => expect.objectContaining({ spaceId: s.space.spaceId, files: [`${project}/compose.yaml`], service, kind });
      const { databases = [] } = JSON.parse(text) as Noted;
      expect([...databases].sort((a, b) => `${a.files[0]} ${a.service}`.localeCompare(`${b.files[0]} ${b.service}`))).toEqual([
        one("attic", "db", "postgres"),
        { spaceId: s.space.spaceId, files: ["base/supabase/config.toml"], kind: "supabase", at: expect.any(Number) },
        one("blog", "db", "postgres"),
        one("lab", "db", "postgres"),
        one("shop", "cache", "redis"),
        one("shop", "db", "postgres"),
      ]);
      const noted = JSON.stringify(databases);
      expect([...MARKS, "shop_data", old.home, ...Object.values(at).map(String)].filter((w) => noted.includes(w) || (Number.isNaN(Number(w)) && text.includes(w)))).toEqual([]);
      expect(his.calls.filter((c) => !["context", "container"].includes(c.args[0] as string) && c.line !== "compose version"), "it only asks").toEqual([]);
    });

    await sealed(s, ["shop/.env"]);
    await new Hub(s).hasAll(old, sessions, ["the list"]);
    await toldAll(s, sessions);
    await his.databases.stop(); // both computers are this machine
    const is = (project: string): boolean => {
      const has = (name: string): boolean => docker.containers.some((c) => c.name === name);
      const packed = (): boolean => existsSync(join(folder(next, project), "node_modules", `${project}-kit`, "index.js"));
      switch (project) {
        case "shop": return packed() && has("shop-db-1") && has("shop-cache-1");
        case "blog": return docker.with("pull").length > 0; // shop has its port from the moment when its own is about to start
        case "lab": return has("lab-db-1");
        case "base": return has("supabase_db_base");
        default: return packed();
      }
    };
    want = { files: work(old.spacePath), folders: sessions.map((x) => x.project), sessions: newestFirst(sessions), tools: [], ready: { projects: IN_USE, is } };
  }, 600_000);

  it("without Docker each has its line, and no project with a database counts as ready", async () => {
    const s = stack();
    const dir = await gone(s);
    await (s.laptop as Laptop).control.close();
    roomFor(s, dir);
    docker = until(await Docker.make());
    next = s.newComputer(HOSTNAME, { dir, env: { ...switches(from(), null, 10), LUNAFOLD_TEST_DOCKER: docker.program } });
    const back = await joins(s, next, want, 1);
    for (const [project, says] of Object.entries(files(next))) docker.files.set(composeFile(next, project), says);
    docker.watch.push(join(folder(next, "shop"), ".env"));

    const none = await saying(next, null, want, /Projects ready 1 of 5 .*3 projects have a database/);
    expect(back.wrong, back.text).toEqual([]);
    expect(none).toContain("Everything that can come is back on MacBook-Air.");
    expect(none).toContain("3 projects have a database that starts by itself once Docker runs here. See it: lunafold back base: its Supabase waits for you. Start Docker first. To fix it: cd ~/dev/base && supabase start");
    expect(docker.calls, "there is no Docker to ask").toEqual([]);

    docker.appear();
    await saying(next, null, want, "3 projects have a database that starts by itself once Docker runs here. See it: lunafold back To fix it: open -a Docker");
    expect(docker.calls.filter((c) => c.args[0] !== "context"), "it is closed").toEqual([]);
  }, 600_000);

  it("he opens Docker: without another word his Postgres and his Redis start, once", async () => {
    const go = docker.hold("pull");
    await docker.open();
    await saying(next, null, want, /Now: Docker fetches (Postgres|Redis) for shop[.,]/);
    expect(docker.with("up")).toEqual([]);
    go();
    const text = await saying(next, null, want, /Projects ready 3 of 5 .*started empty/);

    await step("Compose gets a description of Lunafold's own, after the .env", "environment.md §11.7", async () => {
      const dir = folder(next, "shop");
      const hosts = ["127.0.0.1", ...((await six()) ? ["::1"] : [])];
      const listens = (target: number, port: number) => hosts.map((host_ip) => ({ host_ip, protocol: "tcp", published: String(port), target }));
      const db = { environment: { POSTGRES_DB: DATABASE, POSTGRES_PASSWORD: PASSWORD, POSTGRES_USER: USER }, image: "postgres:18-alpine", ports: listens(5432, at.db), restart: "unless-stopped", volumes: [{ source: "data", target: "/var/lib/postgresql", type: "volume" }] };
      const cache = { image: "redis:8-alpine", ports: listens(6379, at.cache) };
      const byName = (calls: DockerCall[]): DockerCall[] => [...calls].sort((a, b) => (a.args.at(-1) as string).localeCompare(b.args.at(-1) as string));
      const ups = byName(docker.with("up"));
      expect(ups.map((c) => c.line)).toEqual(["cache", "db"].map((name) => `compose --project-directory ${dir} --env-file /dev/null -f - up -d --no-deps --no-build --pull never --no-recreate ${name}`));
      expect(ups.map((c) => c.stdin)).toEqual([
        JSON.stringify({ name: "shop", services: { cache }, volumes: {} }),
        JSON.stringify({ name: "shop", services: { db }, volumes: { data: { name: "shop_data" } } }),
      ]);
      expect(byName(docker.with("pull")).map((c) => c.args.at(-1))).toEqual(["cache", "db"]);
      expect(docker.calls.filter((c) => c.args.some((a) => a.startsWith(dir)) && c.there.length === 0).map((c) => c.line), "nothing was asked of shop before its .env was here").toEqual([]);
      expect(docker.calls.filter((c) => !c.path.startsWith(dirname(docker.program)) && !c.path.startsWith(`/private${dirname(docker.program)}`)).map((c) => c.path), "the folder with Docker's helpers is first").toEqual([]);
      expect(docker.calls.filter((c) => MARKS.some((m) => c.line.includes(m)))).toEqual([]);
    });

    await step("the others have their one line, and what waits for nobody comes last", "environment.md §11.6", async () => {
      expect(text).toContain("lab: its Postgres waits for you, since compose.yaml also mounts something from this computer. Look at it first, then: cd ~/dev/lab && docker compose up -d db");
      expect(text).toContain("base: its Supabase waits for you. To fix it: cd ~/dev/base && supabase start");
      expect(text).toMatch(/blog and shop use the same port\. One of them can run at a time\. To change over: cd ~\/dev\/shop && docker compose stop db && cd ~\/dev\/blog && docker compose up -d db The database of shop started empty\. Run its migrations, or bring the data from your other computer\. $/);
      expect(text).not.toContain("attic");
      expect(await next.cliOk("status")).not.toContain("empty");
      console.log(`[e2e]   lunafold back in a terminal:\n${(await next.typed("back")).stdout.replaceAll("\r", "")}`);
      const look = await next.cliOk("back", "--look");
      expect(look).toContain("  Run it yourself: cd ~/dev/lab && docker compose up -d db\n");
      expect(look).toContain("  Run it yourself: cd ~/dev/base && supabase start\n");
      expect(look).not.toMatch(/shop|blog|empty/);
    });
  }, 600_000);

  it("the line's own command does it, and then all are ready", async () => {
    docker.supabase(folder(next, "base"));
    await saying(next, null, want, /Projects ready 4 of 5/);
    const typed = (await next.cliOk("back")).split("\n").find((l) => l.startsWith("Look at it first, then: "))?.replace("Look at it first, then: ", "") as string;
    const r = await runOnce("/bin/sh", ["-c", typed], { HOME: next.home, PATH: `${dirname(docker.program)}:/usr/bin:/bin` }, "", "/");
    expect(r, typed).toMatchObject({ code: 0, stderr: "" });
    const text = await saying(next, null, want, /Projects ready 5 of 5/);
    expect(text).not.toContain("for you");
  }, 420_000);

  it("he stops his database, and it stays stopped", async () => {
    const ups = docker.with("up").length;
    await docker.quit("shop-db-1");
    for (let i = 0; i < 2; i++) {
      await next.stop();
      await next.start();
      expect(await next.cliOk("back", "--look"), "a look now").not.toContain("shop");
      await sleep(5_000);
    }
    expect(docker.with("up")).toHaveLength(ups);
    expect(docker.databases.answers(at.db)).toBe(false);
    expect(await next.cliOk("back")).toContain("The database of shop started empty.");
    expect(await next.cliOk("status")).not.toContain("for you");
    await next.stop();
    expect(holding(join(next.home, ".lunafold"), MARKS), "no log, list or memory has a value").toEqual([]);
    expect(holding(stack().logsDir, MARKS)).toEqual([]);
  }, 420_000);
});

describe.skipIf(gate.binaries === null || !MAC)("the databases of a new Mac, in Homebrew", () => {
  const { stack, until, from } = world();
  let brewed: Record<string, Brewed>;
  let want: Wanted;
  let first: NewComputer;
  let brew: Homebrew;
  const services = (b: Homebrew): string[] => b.calls().filter((c) => c.args[0] === "services").map((c) => c.args.join(" "));
  /** No role and no database is made in one that started: they come with its data. */
  const nobodyInside = (b: Homebrew): void => expect(b.calls().filter((c) => c.args[0] === "psql")).toEqual([]);
  const empty = (name: string): string => `${name} started empty\\. Bring its data from your other computer if you need it\\. `;

  it("what ran there starts here once, whether a project names it or not", async () => {
    const s = stack();
    const old = s.laptop as Laptop;
    await old.stop();
    const [db, cache] = (await Databases.free(2)) as [number, number];
    brewed = { "postgresql@17": { kind: "formula", port: db }, redis: { kind: "formula", port: cache }, jq: { kind: "formula" } };
    makeSetup(old);
    const session = makeProject(old, "shop", 1, { ".env": `DATABASE_URL=postgres://${USER}:${PASSWORD}@localhost:${db}/${DATABASE}\n` });
    lastTouched(folder(old, "shop"), 30);
    const its = until(new Homebrew(join(old.o.dir, "brew"), old.home, brewed)).appear().has(...Object.keys(brewed)).starts("postgresql@17", "redis");
    old.o.env = switches(from(), its, 10);
    await startsWithProjects(s, old);
    const text = await listOf(s, old, (l) => l.homebrew?.formulae.filter((f) => f.started).length === 2);
    expect(Object.fromEntries((JSON.parse(text) as Required<Noted>).homebrew.formulae.map((f) => [f.name, f.started]))).toEqual({ jq: undefined, "postgresql@17": true, redis: true });
    expect([...MARKS, String(db)].filter((w) => text.includes(w))).toEqual([]);
    await sealed(s, ["shop/.env"]);
    await new Hub(s).hasAll(old, [session], ["the list"]);
    await toldAll(s, [session]);
    const is = (): boolean => brew.databases.answers(db);
    want = { files: work(old.spacePath), folders: ["shop"], sessions: [session], tools: Object.keys(brewed), ready: { projects: ["shop"], is } };

    const dir = await gone(s);
    roomFor(s, dir);
    brew = until(new Homebrew(join(dir, "brew"), join(dir, "h"), brewed)).runs();
    first = s.newComputer(HOSTNAME, { dir, env: switches(from(), brew, 10) });
    const back = await joins(s, first, want, 1, brew);
    await saying(first, brew, want, /Everything that can come is back .* 3 of your tools come from Homebrew, which is not here\./);
    brew.appear(); // he ran the command of that line, whenever that was
    const said = await saying(first, brew, want, new RegExp(`Projects ready 1 of 1 .*${empty("postgresql@17")}${empty("redis")}$`));
    expect(said.slice(0, said.lastIndexOf("postgresql@17 started")), "nothing else of them").not.toMatch(/for you|did not start|redis|started empty/);
    expect(back.wrong, back.text).toEqual([]);
    expect(services(brew).sort()).toEqual(["services start postgresql@17", "services start redis"]);

    await first.stop();
    await first.start();
    await first.cliOk("back", "--look");
    await sleep(5_000);
    expect(services(brew), "once").toHaveLength(2);
    nobodyInside(brew);
    await first.stop();
    expect(holding(join(first.home, ".lunafold"), [PASSWORD, USER, DATABASE])).toEqual([]);
  }, 900_000);

  it("where a Postgres was before, none starts", async () => {
    const s = stack();
    await brew.stop(); // both computers are this machine
    const dir = join(s.runDir, "m");
    roomFor(s, dir);
    const its = until(new Homebrew(join(dir, "brew"), join(dir, "h"), brewed)).appear().runs();
    put(its.prefix, "var/postgresql@17/PG_VERSION", "17\n");
    const second = s.newComputer("Mac-mini.local", { dir, env: switches(from(), its, 10) });
    const back = await joins(s, second, { ...want, ready: { projects: ["shop"], is: () => false } }, 1, its);
    await waitFor("its tools are here, and its Redis runs", () => (Object.keys(its.tools()).length === 3 && services(its).length > 0 ? true : undefined), { timeoutMs: READY_MS });
    const text = await saying(second, its, { ...want, ready: { projects: ["shop"], is: () => false } }, new RegExp(`shop: it needs Postgres on port \\d+, and nothing answers there\\. .*${empty("redis")}$`));
    expect(text.slice(0, text.lastIndexOf("redis started"))).not.toMatch(/started empty|did not start/);
    await sleep(5_000);
    expect(services(its)).toEqual(["services start redis"]);
    nobodyInside(its);
    expect(back.wrong, back.text).toEqual([]);
  }, 600_000);
});

describe.skipIf(gate.binaries === null)("a Compose file that a server wrote", () => {
  const { stack, until, from } = world();

  it("starts nothing, and the line says why", async () => {
    const s = stack();
    const hub = new Hub(s);
    const old = s.laptop as Laptop;
    await old.stop();
    const [db] = (await Databases.free(1)) as [number];
    makeSetup(old);
    const mine = makeProject(old, "shop", 1, { "compose.yaml": POSTGRES(db) });
    const his = until(await Docker.make());
    his.files.set(composeFile(old, "shop"), postgres(old, "shop", db));
    await his.appear().open();
    await his.up(composeFile(old, "shop"));
    old.o.env = { ...switches(from(), null, 10), LUNAFOLD_TEST_DOCKER: his.program };
    await startsWithProjects(s, old);
    await listOf(s, old, (l) => l.databases?.length === 1);

    await s.phone.web("POST", "/v1/machine/start", {});
    const written = JSON.stringify({ services: { db: { image: "postgres:18-alpine", environment: { POSTGRES_PASSWORD: "postgres" }, ports: [`${db}:5432`] } } });
    const id = await hub.start(s.machine.device.deviceId, "shop", `fake:write compose.yaml ${written}\nfake:echo changed`, "changed");
    await waitFor("the old computer has the server's file", () => (readFileSync(composeFile(old, "shop"), "utf8").startsWith("{") ? true : undefined), { timeoutMs: 60_000 });
    await s.phone.machineAction("stop");
    const sessions = [{ id, project: "shop", more: [] }, mine];
    await hub.hasAll(old, [mine], ["the list"]);
    await toldAll(s, sessions);
    await his.databases.stop();
    const want: Wanted = { files: work(old.spacePath), folders: ["shop"], sessions, tools: [], ready: { projects: ["shop"], is: () => false } };

    const dir = await gone(s);
    roomFor(s, dir);
    const docker = until(await (await Docker.make()).appear().open());
    const next = s.newComputer(HOSTNAME, { dir, env: { ...switches(from(), null, 10), LUNAFOLD_TEST_DOCKER: docker.program } });
    docker.files.set(join(dir, "h", "dev", "shop", "compose.yaml"), () => { throw new Error("nobody may ask"); });
    const back = await joins(s, next, want, 0);
    const text = await saying(next, null, want, "shop: its Postgres waits for you, since compose.yaml was changed on a server. Look at it first, then: cd ~/dev/shop && docker compose up -d db");
    expect(text).toContain("Projects ready 0 of 1");
    await sleep(5_000);
    expect(docker.calls.filter((c) => c.args[0] === "compose" && c.args[1] !== "version").map((c) => c.line)).toEqual([]);
    expect(back.wrong, back.text).toEqual([]);
  }, 900_000);
});
