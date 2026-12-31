// A program dies in the middle of "Keep on this computer only" or of "Sync again" (keep-here.md §4, §7): SIGKILL to the hub,
// to either computer's daemon or to the server's runner, at twenty places by chance. Whatever the place, the click ends as
// one of the two: the folder is private and nothing that is written then gets to the hub, or it syncs and every file of
// every folder is there. The seed of a run is printed, and LUNAFOLD_KEEP_SEED=<seed> plays the same places again.
import { createHash, randomInt } from "node:crypto";
import { existsSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import type { Signed } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "../src/instances.ts";
import { Keeping, MARKS, put, SYNC_MS, synced, tree } from "../src/kept-world.ts";
import { find, sha256 } from "../src/markers.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { CONFLICT_COPY } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { killLaptop } from "./lib/power-faults.ts";
import { recoverAfterFailure } from "./lib/recover.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SEED = Number(process.env.LUNAFOLD_KEEP_SEED ?? randomInt(1_000_000));
const PLACES = 20;
/** The kill falls anywhere in this time. "Keep" is through in 0.1 to 0.6 s on a busy Mac; after "Sync again" files come and go. */
const CLICK_MS = { keep: 400, "sync again": 4_000 } as const;
/** Longer than a computer waits for the hub's answer to a click (keepHereWaitMs). */
const AWAY_MS = 12_000;
const QUIET_MS = 10_000;

if (gate.binaries === null) it.skip(`keeping a project here under faults waits for: ${gate.missing.join("; ")}`, () => {});

/** Numbers from 0 to 1, the same ones for the same seed and place. */
function chance(place: number): () => number {
  let n = 0;
  return () => createHash("sha256").update(`${SEED} ${place} ${n++}`).digest().readUInt32LE() / 2 ** 32;
}
const WHO = ["the hub", "the first computer", "the second computer", "the server"] as const;
const PLAN = Array.from({ length: PLACES }, (_, i) => {
  const r = chance(i);
  // Each program dies in each click, and the rest is chance: the moment, and who clicks "Sync again".
  const during = Math.floor(i / 4) % 2 === 0 ? ("keep" as const) : ("sync again" as const);
  return { place: i + 1, who: WHO[i % 4]!, during, afterMs: Math.floor(r() * CLICK_MS[during]), by: r() < 0.5 ? ("first" as const) : ("second" as const) };
});

describe.skipIf(gate.binaries === null)("a program is killed during a click", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", recorded: true, ownServer: { provider: "aws" } }));
  const t = ownServer(stack);
  const keeping = new Keeping(stack);
  let second: Laptop;
  const roots = () => [t.parts().laptop.spacePath, second.spacePath, t.parts().root];
  recoverAfterFailure(stack, {
    then: async (s) => {
      if (!s.router.process.running) await s.router.start();
      if (second.daemon?.running !== true) await second.start();
    },
  });

  beforeAll(async () => {
    console.log(`[keep-here] seed ${SEED}: LUNAFOLD_KEEP_SEED=${SEED} plays these places again`);
    second = await stack().addLaptop("e2e-desktop");
    await t.ready();
    await keeping.serverLevels(t.parts().laptop);
    await keeping.level(roots());
  }, 300_000);

  /** Dies, stays away for longer than anybody waits for it, and comes back. */
  async function dies(who: (typeof WHO)[number]): Promise<void> {
    const { s, laptop, server } = t.parts();
    if (who === "the server") return void server.crashRunner(); // Docker starts it again
    if (who === "the hub") {
      await s.router.kill();
      await sleep(AWAY_MS);
      await s.router.start();
      for (const l of [laptop, second]) await l.waitConnected();
      return;
    }
    const l = who === "the first computer" ? laptop : second;
    await killLaptop(l);
    await sleep(AWAY_MS);
    await l.start();
  }

  /** The click, and the kill at its place in it. The person clicks again when the click is gone without a trace. */
  async function clicks(click: () => Promise<unknown>, there: () => Promise<boolean>, kill: (() => Promise<void>) | null): Promise<void> {
    const tries = async () => click().then(() => null, (err: unknown) => err);
    const [first] = await Promise.all([tries(), kill?.()]);
    if (kill === null && first !== null) throw first;
    await waitFor("the click is through", async (seen) => {
      if (await there()) return true;
      seen.value = String(await tries());
      return (await there()) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 1_000 });
  }

  it.each(PLAN)("place $place: $who dies $afterMs ms into $during (Sync again on the $by computer)", async ({ who, during, afterMs, by, place }) => {
    const { s, laptop } = t.parts();
    const hub = { state: join(s.router.options.dir, "state"), logs: [join(s.logsDir, "router.log")], wire: s.wire! };
    const secret = `private${place}x${SEED}`;
    const folder = await keeping.makeShared(laptop, `kill${place}x${SEED}`, Object.fromEntries(["a.md", "b.md", "gone.md"].map((f) => [f, `${f}, first\n`])));
    const dirs = roots().map((r) => join(r, folder));
    const [a, b, c] = dirs as [string, string, string];
    await keeping.level(roots());
    await keeping.same(dirs, (f) => f["gone.md"] !== undefined && f[".git/HEAD"] !== undefined);
    const before = dirs.map(tree);
    const kill = (when: typeof during) => (when !== during ? null : async () => (await sleep(afterMs), dies(who)));

    const isKept = async () => (await keeping.line(laptop, folder).catch(() => undefined))?.place === "here";
    await clicks(() => keeping.keep(laptop, folder), isKept, kill("keep"));
    await keeping.placed(laptop, folder, "here");
    await keeping.placed(second, folder, "elsewhere");
    await waitFor("the server's mark", () => (MARKS.some((m) => existsSync(join(c, m))) ? true : undefined), { timeoutMs: SYNC_MS });
    expect(dirs.map(tree), "a click changes no file").toEqual(before);

    // What is written now is private on all three.
    const had = await keeping.hub(folder);
    put(a, "a.md", `${secret} on the first\n`);
    put(a, "first.md", `${secret} new on the first\n`);
    rmSync(join(a, "gone.md"));
    put(b, "b.md", `${secret} on the second\n`);
    put(c, "server.md", `${secret} new on the server\n`);
    await keeping.level(roots());
    await sleep(QUIET_MS);
    expect(await keeping.hub(folder)).toEqual(had);
    expect(find(hub, [secret])).toEqual([]);

    const kept = tree(a);
    const [clicked, open] = by === "first" ? [laptop, dirs] : [second, [b, c]];
    const syncs = async () => {
      const p = await keeping.line(clicked, folder).catch(() => undefined);
      return p !== undefined && p.place !== "here" && p.place !== "elsewhere";
    };
    // His yes is there before the click, so the kill falls into the click itself. One that was used, or whose program died, is given again.
    let yes: Signed | null = await keeping.yesToSync(clicked, folder);
    const again = async () => {
      const said = yes ?? (await keeping.yesToSync(clicked, folder));
      yes = null;
      await keeping.clickSyncAgain(clicked, folder, said);
    };
    await clicks(again, syncs, kill("sync again"));
    const text = (x: string) => sha256(Buffer.from(x));
    const all = await keeping.same(open, (f) => f["b.md"] === text(`${secret} on the second\n`) && f["server.md"] !== undefined && (by === "second" || f["first.md"] !== undefined));
    expect(Object.keys(all).filter((p) => CONFLICT_COPY.test(p)), "each file was changed on one side").toEqual([]);
    if (by === "first") {
      expect(all["a.md"]).toBe(text(`${secret} on the first\n`));
      // Where the hub's yes was lost, or the program that had it died, nobody knows any more that this click opened the folder: then the file comes again (D-1041).
      const forgot = during === "sync again" && (who === "the hub" || who === "the first computer");
      if (all["gone.md"] !== undefined || !forgot) expect(all["gone.md"]).toBe(forgot ? text("gone.md, first\n") : undefined);
    } else {
      expect([all["a.md"], all["gone.md"]]).toEqual([text("a.md, first\n"), text("gone.md, first\n")]);
      await keeping.placed(laptop, folder, "here");
      expect(tree(a), "the folder that stays private").toEqual(kept);
      expect(find(hub, [`${secret} on the first`, `${secret} new on the first`])).toEqual([]);
    }
    await sleep(QUIET_MS);
    expect(open.map(synced)).toEqual(open.map(() => all));
  }, 600_000);

  it("no agent was started on any of the three", () => {
    const { agentStarts } = stack();
    expect(existsSync(agentStarts) ? readFileSync(agentStarts, "utf8") : "").toBe("");
  });
});
