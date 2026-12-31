// The project's own scripts for a new database (contracts/environment.md), the whole way with the real programs: the hub, two
// computers, a server, the real npm. Docker is a stand-in, so its databases are only ports (src/docker-stand-in.ts); what the
// real Postgres does with these scripts is tried in app/internal/projectenv (TestScriptsFillARealPostgres).
//
//   1  The old computer is gone, the new one has four projects, each with a new and empty database. Before a yes nothing of a
//      project runs. real has the address of a server elsewhere in its .env: nothing of it ever runs, and one line says why.
//   2  shop waits for one look. A pipe and an agent get no yes out of it. With the owner's yes its two scripts run, once,
//      also after two restarts. The first script of bad fails: it says so, and bad is not ready. blog has none, and says that
//      its database is empty.
//   3  The same on a server, where a command starts in a project whose script names a server elsewhere.
//
// Which of these wait for their part, and with which words they fail today, stands in red.ts.
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { Downloads } from "../src/downloads.ts";
import type { Laptop } from "../src/instances.ts";
import { runs } from "../src/job.ts";
import { saying } from "../src/new-laptop.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { holds } from "./red.ts";
import { addressOf, ELSEWHERE, entersAll, makeProject, newWorld, OWN_SCRIPTS, PROJECTS, ran, STEP_FILE, type NewWorld } from "./world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** Long enough for a look of the daemon on a busy computer. */
const LOOK_MS = 60_000;

interface LookItem {
  id: string;
  project: string;
  command?: string;
  scripts?: { name: string; line: string }[];
}

if (gate.binaries === null) {
  it.skip(`the project's own scripts wait for: ${gate.missing.join("; ")}`, () => {});
}

/** The first answer of `ask` that has `what`; without one its last answer is in the error, behind `sorry`. */
async function has<T>(sorry: string, ask: () => T | Promise<T>, what: (x: T) => boolean): Promise<T> {
  let last: T | undefined;
  for (const end = Date.now() + LOOK_MS; Date.now() < end; await sleep(1_000)) {
    last = await ask();
    if (what(last)) return last;
  }
  throw new Error(`${sorry}\nIt says: ${typeof last === "string" ? last : JSON.stringify(last, null, 1)}`);
}

describe.skipIf(gate.binaries === null)("a new computer", () => {
  const ends: { stop(): Promise<void> }[] = [];
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `scripts-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" }, routerNumbers: { ownerKeysMax: 4 } });
  });
  afterAll(async () => {
    for (const x of ends) await x.stop();
    await downloads?.stop();
  });

  let w: NewWorld;
  const said = async (): Promise<string> => (await w.next.cliOk("back")).replace(/\s+/g, " ");
  const says = (words: string): Promise<string> => has(`lunafold back does not say "${words}"`, said, (text) => text.includes(words));
  const itemOf = async (project: string): Promise<LookItem> => {
    const ask = async (): Promise<LookItem[]> => (await w.next.control.call<{ items: LookItem[] }>("GET", "/v1/back/look")).items;
    const all = await has(`nothing of ${project} waits for a look`, ask, (items) => items.some((x) => x.project === project));
    return all.find((x) => x.project === project) as LookItem;
  };
  const yes = (id: string): Promise<unknown> => w.next.control.call("POST", "/v1/back/look", { id });
  const ranOf = (project: string): string[] => ran(w.next).filter((l) => l.startsWith(`${project} `));
  const restart = async (c: NewComputer): Promise<void> => {
    await c.stop();
    await c.start();
    await c.cliOk("back", "--look"); // a look now
    await sleep(5_000);
  };

  it("each project gets its new database, and nothing of a project runs before a yes", async () => {
    w = await newWorld(stack(), downloads as Downloads, (x) => (ends.push(x), x));
    await waitFor("the four databases are up", () => (PROJECTS.every((p) => w.docker.containers.some((c) => c.name === `${p}-db-1` && c.running)) ? true : undefined), { timeoutMs: 240_000 });
    await saying(w.next, null, w.want, /blog/);
    expect(await says("The database")).toMatch(/The databases? of .*blog.* started empty\.|The database of blog started empty\./);
    await restart(w.next);
    expect(ran(w.next), "nobody said yes").toEqual([]);
  }, 900_000);

  holds("an address on another host: nothing of the project ran, and one line says why", async () => {
    const text = await says("real: DATABASE_URL points to db.example.com. I ran nothing.");
    expect(text.split("I ran nothing.").length, "one line").toBe(2);
    expect(text).not.toMatch(/quartz-5521|real: Its own scripts/);
    expect(await w.next.cliOk("back", "--look"), "there is nothing to say yes to").not.toContain("real");
    expect(ranOf("real")).toEqual([]);
  }, 180_000);

  holds("the look shows what would run, in its order, and neither an agent nor a pipe says yes", async () => {
    const item = await itemOf("shop");
    expect(item.command).toBe("npm run db:migrate && npm run db:seed");
    expect(item.scripts?.map((x) => [x.name, x.line])).toEqual([["npm run db:migrate", OWN_SCRIPTS["db:migrate"]], ["npm run db:seed", OWN_SCRIPTS["db:seed"]]]);
    expect(await said()).toContain("shop: Its own scripts for the new database wait for your look. To see it: lunafold back --look");
    const piped = await w.next.cli("back", "--look");
    expect(piped.stdout).toContain("npm run db:migrate");
    expect(await entersAll(w.next, { CLAUDECODE: "1" }), "an agent that made itself a terminal").toContain("npm run db:migrate");
    await sleep(5_000);
    expect(ran(w.next)).toEqual([]);
  }, 180_000);

  holds("with the yes they run once, in their order, and never again", async () => {
    await yes((await itemOf("shop")).id);
    const both = [`shop migrate ${addressOf(w.ports.shop)}`, `shop seed ${addressOf(w.ports.shop)}`];
    await has("the scripts of shop did not run", () => ranOf("shop"), (all) => all.length >= 2);
    expect(ranOf("shop")).toEqual(both);
    for (let i = 0; i < 2; i++) await restart(w.next);
    expect(ranOf("shop"), "after two restarts").toEqual(both);
    expect(await said()).not.toMatch(/shop: |The database of shop started empty/);
  }, 300_000);

  holds("a script that fails says so, and its project is not ready", async () => {
    await yes((await itemOf("bad")).id);
    const text = await says('bad: npm run db:migrate failed (it said "error: relation \'orders\' already exists")');
    expect(text).toContain("scripts.log");
    expect(text).toContain("To run it yourself: cd ~/dev/bad && npm run db:migrate");
    expect(text, "shop and blog").toMatch(/Projects ready 2 of 4/);
    await restart(w.next);
    expect(ranOf("bad"), "one try, and no seed after it").toEqual([`bad migrate ${addressOf(w.ports.bad)}`]);
  }, 300_000);

  // Whatever is built, and whether the tests above are run or not.
  it("in the end nothing ran for the address elsewhere, and nothing without a yes", () => {
    expect(ranOf("real")).toEqual([]);
    expect(ranOf("blog")).toEqual([]);
    expect(ran(w.next).filter((l) => l.includes("db.example.com"))).toEqual([]);
  });
});

describe.skipIf(gate.binaries === null)("a server", () => {
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `scripts-server-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, runnerEnv: { LUNAFOLD_TEST_PROJECT_URL: downloads.url } });
  });
  afterAll(async () => await downloads?.stop());

  /** What the server wrote down for its agents about its projects. */
  const note = (): string => {
    const dir = stack().runner!.o.dir;
    const at = readdirSync(dir, { recursive: true, encoding: "utf8" }).find((p) => p.endsWith("/project.md"));
    return at === undefined ? "" : readFileSync(join(dir, at), "utf8");
  };

  it("a command there makes the project ready, and runs nothing of it", async () => {
    const s = stack();
    const laptop = s.laptop as Laptop;
    const own = { ...OWN_SCRIPTS, "db:seed": `DATABASE_URL=${ELSEWHERE} ${OWN_SCRIPTS["db:seed"]}` };
    makeProject(laptop, "far", 1, { ...(downloads as Downloads).project("far-kit", "far", { scripts: own }), ...STEP_FILE });
    await serverIsUp(s);
    expect(await runs(laptop, "far", `node -p "'it says ' + require('far-kit')"`)).toContain("it says far");
    await step("the packages came, and no script of the project ran", "environment.md §1", async () => {
      expect(ran(s.runner!)).toEqual([]);
      expect(ran(laptop)).toEqual([]);
      expect(existsSync(join(s.runner!.spaceRoot(s.space.davName), "far", "node_modules", "far-kit"))).toBe(true);
    });
  }, 600_000);

  holds("on a server too: nothing ran, and the note for its agents says why", async () => {
    const words = "package.json points to db.example.com. I ran nothing.";
    const text = await has(`the note of the server does not say "${words}"`, note, (x) => x.includes(words));
    expect(text).not.toContain("quartz-5521");
    expect(ran(stack().runner!)).toEqual([]);
  }, 180_000);

  holds("a server cannot give the yes, and a computer of the owner can", async () => {
    const s = stack();
    const yes = { spaceId: s.space.spaceId, root: "far", origin: "", digest: "0".repeat(64) };
    const by = (token: string): Promise<{ status: number }> => s.phone.bearer(token, "PUT", "/v1/scripts/yes", yes, [200, 201, 204, 401, 403, 404, 405]);
    const { status } = await by(s.machine.token);
    if (status !== 403) throw new Error(`the hub answers a server with ${status}, not 403`);
    expect((await by((s.laptop as Laptop).deviceToken())).status).toBeLessThan(300);
    const all = await s.phone.bearer<{ yes: { digest: string }[] }>(s.machine.token, "GET", "/v1/scripts/yes");
    expect(all.body.yes.map((x) => x.digest), "and every server knows it").toContain(yes.digest);
  }, 60_000);
});
