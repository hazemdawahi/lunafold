// The hub's run (e2e/real/hub.ts) against a pretended Cloudflare: which accounts it refuses, what it changes in the one it
// takes, what its file with the numbers says, and that it leaves nothing behind.
import { existsSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { harnessEnv, PORTS } from "../../src/paths.ts";
import { hubRun, type Options } from "../hub.ts";
import { Stopped } from "../lib/common.ts";
import { FakeCloudflare, type FakeAccount } from "./fake-cloudflare.ts";

const env = harnessEnv();
const dir = join(env.stateDir, "hub");
const results = join(env.stateDir, "results");
const TEST = "0123456789abcdef0123456789abcdef";
const WORK = "fedcba9876543210fedcba9876543210";
const paid = { state: "Paid", price: 5, rate_plan: { id: "WORKERS_PAID", public_name: "Cloudflare Workers Paid" } };
const r2 = { state: "Paid", price: 0, rate_plan: { id: "R2_PAID", public_name: "R2 Storage" } };

let cloud: FakeCloudflare;
const account = (o: Partial<FakeAccount> = {}): FakeAccount => ({ name: "lunafold test", workers: [], buckets: null, subdomain: null, subscriptions: [], ...o });
/** The person's other account, with work in it: nothing may ever happen there. */
const work = (): FakeAccount => account({ name: "my company", workers: ["shop"], buckets: ["photos"], subdomain: "my-company", subscriptions: [paid] });
const run = (o: Partial<Options> = {}) =>
  hubRun({ what: "run", account: "lunafold test", yes: true, local: false, files: 2_500, hours: 1, sessions: 0, freePlan: false, place: cloud.place(), ask: async () => true, ...o });

beforeEach(async () => {
  for (const d of [dir, results]) rmSync(d, { recursive: true, force: true });
  cloud = new FakeCloudflare(join(env.stateDir, "fake-cloudflare"), env.portBase + PORTS.testProvider, env.portBase + PORTS.testRouter, env.portBase + PORTS.router);
  await cloud.listen();
  cloud.accounts.set(WORK, work());
});
afterEach(async () => {
  await cloud.close();
  for (const d of [dir, join(env.stateDir, "fake-cloudflare"), results]) rmSync(d, { recursive: true, force: true });
});

describe("an account that is not the empty test account", () => {
  const refused: [string, Partial<FakeAccount>, Partial<Options>, RegExp][] = [
    ["has another name", { name: "something else" }, {}, /no account named "lunafold test". It has: "my company", "something else"/],
    ["pays for Workers", { subscriptions: [r2, paid] }, {}, /not on the free plan. It pays for: Cloudflare Workers Paid/],
    ["does not say what it pays for", { subscriptions: null }, {}, /did not say which plan/],
    ["has a Worker", { workers: ["blog"] }, {}, /is not empty. It has: Worker blog/],
    ["has a bucket", { buckets: ["photos"] }, {}, /is not empty. It has: R2 bucket photos/],
    ["has a database, and a person who says that the plan is free", { databases: ["orders"], subscriptions: null }, { freePlan: true }, /is not empty. It has: D1 database orders/],
  ];
  it.each(refused)("%s: the run stops, changes nothing and ends its sign-in", async (_, what, o, why) => {
    cloud.accounts.set(TEST, account(what));
    const err: unknown = await run(o).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(Stopped);
    expect((err as Error).message).toMatch(why);
    expect(cloud.changes).toEqual([]);
    expect([cloud.signIns, cloud.signOuts]).toEqual([1, 1]);
    expect(existsSync(join(dir, "cloudflare"))).toBe(false);
  });

  it("does nothing at all without --yes", async () => {
    cloud.accounts.set(TEST, account());
    expect(await run({ yes: false })).toBeNull();
    expect(cloud.signIns).toBe(0);
    expect(existsSync(dir)).toBe(false);
  });
});

describe("the empty test account", () => {
  interface Saved {
    name: string;
    keys: { test: string };
    hub: { cookie: string; boot: { laptop: { token: string } } };
  }
  const saved = (): Saved => JSON.parse(readFileSync(join(dir, "state.json"), "utf8")) as Saved;

  it.each([
    ["without R2 and without a workers.dev name", account()],
    ["with R2 and a workers.dev name", account({ buckets: [], subdomain: "tester", subscriptions: [r2] })],
  ])("%s: measures, writes the numbers, and leaves the account as it was", async (_, start) => {
    cloud.accounts.set(TEST, start);
    const before = structuredClone(start);
    expect(await run()).toEqual([]);

    // One thing of each kind, all with this run's own name, all in the one account.
    const { name, keys, hub } = saved();
    expect(name).toMatch(/^lunafold-test-[a-z0-9]{6}$/);
    expect(start.workers).toEqual([name]);
    expect(start.buckets).toEqual(before.buckets === null ? null : [name]);
    expect(start.subdomain).toBe(before.subdomain ?? name);
    for (const change of cloud.changes) expect(change).toMatch(new RegExp(`^\\w+ /accounts/${TEST}/(workers/(scripts|services)/${name}|workers/subdomain$|r2/buckets$)`));

    // The numbers: both counts beside each other, and what Cloudflare did not tell.
    const [file] = readdirSync(results);
    const text = readFileSync(join(results, file!), "utf8");
    expect(text).toContain("- Result: HOLDS");
    expect(text).toContain("| 2,500 entries |");
    expect(text).toMatch(/\| The daily copy \| .* \|\n\| The daily cleanup \| /);
    expect(text).toMatch(/\| Rows written \| [\d,]+ \| 4,200,000 \| 100,000 \|/);
    expect(text).toMatch(/\| Memory in MB, 99\.9% of the time below \| - \| 4 \| 128 \|/);
    expect(text).toMatch(/\| Stopped for too much computing \| - \| look it up \|/);
    for (const secret of [TEST, WORK, "lunafold test", "my company", name, "workers.dev", "tester", keys.test, hub.cookie, hub.boot.laptop.token]) expect(text).not.toContain(secret);

    // The same command goes on where it was: everything is done, so nothing is made again.
    const changes = cloud.changes.length;
    expect(await run()).toEqual([]);
    expect(cloud.changes.length).toBe(changes);

    // A no removes nothing. A yes removes this run's things, and only them, and ends the one sign-in.
    await run({ what: "remove", ask: async () => false });
    expect(start.workers).toEqual([name]);
    await run({ what: "remove" });
    expect(start).toEqual(before);
    expect(cloud.accounts.get(WORK)).toEqual(work());
    expect([cloud.signIns, cloud.signOuts]).toEqual([1, 1]);
    expect(existsSync(dir)).toBe(false);
    expect(existsSync(join(results, file!))).toBe(true);
  });

  it("goes on where it was, whatever stopped it, and never in another account", async () => {
    const start = account({ buckets: [] });
    cloud.accounts.set(TEST, start);
    /** What a run says when Cloudflare or the hub refuses the calls that look like `call`. */
    const stopped = async (call: RegExp, says: string, o: Partial<Options> = {}): Promise<string> => {
      cloud.refuse = { call, says };
      const err: unknown = await run(o).catch((e: unknown) => e);
      cloud.refuse = null;
      expect(err).toBeInstanceOf(Stopped);
      return (err as Error).message;
    };

    /** The sign-in is gone, and the browser is signed in to the other account alone: that sign-in ends too, and nothing happens there. */
    const withTheOtherAccount = async (o: Partial<Options> = {}): Promise<void> => {
      const { signOuts, changes } = structuredClone({ signOuts: cloud.signOuts, changes: cloud.changes });
      rmSync(join(dir, "cloudflare"), { recursive: true });
      cloud.accounts.delete(TEST);
      await expect(run(o)).rejects.toThrow('this sign-in does not see the account "lunafold test", so it was ended');
      cloud.accounts.set(TEST, start);
      expect([cloud.signOuts, cloud.changes, existsSync(join(dir, "cloudflare"))]).toEqual([signOuts + 1, changes, false]);
    };

    expect(await stopped(/^PUT .*\/workers\/scripts\//, "You need to verify your email address to use Workers.")).toContain("verify your email address");
    const { name } = saved();
    await withTheOtherAccount();
    // Stopped in the middle: what was measured until then is written down.
    expect(await stopped(/\/v1\/test-hub\/cleanup$/, "not now")).toMatch(/not now[^]*it goes on where it was/);
    const text = readFileSync(join(results, readdirSync(results).at(-1)!), "utf8");
    expect(text).toMatch(/- Result: STOPPED: .*not now/);
    expect(text).toContain("| 2,500 entries |");
    expect(text).toMatch(/\| Rows written \| [\d,]+ \|/);
    await expect(run({ account: "my company" })).rejects.toThrow('a test hub is still in the account "lunafold test"');
    expect(await run()).toEqual([]);
    expect([start.workers, start.buckets, start.subdomain]).toEqual([[name], [name], name]);

    expect(await stopped(/^DELETE .*\/r2\/buckets\//, "Please try again", { what: "remove" })).toContain("Please try again");
    expect([start.workers, start.buckets]).toEqual([[], [name]]);
    await withTheOtherAccount({ what: "remove" });
    await run({ what: "remove" });
    expect(start).toEqual(account({ buckets: [] }));
    expect(cloud.accounts.get(WORK)).toEqual(work());
  });
});
