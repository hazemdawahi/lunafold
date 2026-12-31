// The hub, looked after from a computer that joined it (config.md §7): the one that made it is sold, lost or broken. The made
// account has a second hub, and a Worker that says it is this one. The texts are in ./texts (stops.test.ts checks them).
import { afterEach, describe, expect, it } from "vitest";
import { SetupError } from "../../src/errors.ts";
import { dropTempDir, liveTempDirs } from "../../src/lib/temp.ts";
import { ACCOUNT_ID } from "../helpers/fake-cloud.ts";
import { FakeFs } from "../helpers/fake-fs.ts";
import { saved, type Terminal } from "../helpers/saved.ts";
import { HOME, World } from "../helpers/world.ts";

const ASKS = "Update it now? You sign in to Cloudflare.";
const R2 = ["--storage", "r2"];
const NEVER = Number.POSITIVE_INFINITY;
const OTHER = { id: "b".repeat(32), name: "Work" };

const computer = (): World => {
  const w = new World();
  w.prompt.on(/Where should sessions continue|Which cloud machine does this deployment use/, "none");
  return w;
};
/** One more computer of the same person: another disk and Keychain, the same account and hub. */
const beside = (w: World): World => {
  const w2 = computer();
  w2.cf = Object.assign(w.cf, { fs: w2.fs });
  w2.router = w.router;
  for (let n = 0; n < 50; n++) w2.io().random.bytes(1);
  return w2;
};
const at = (w: World): World => (Object.assign(w.cf, { fs: w.fs }), w);
const deployment = (w: World) => w.router.deployments.get(w.hub);
const vars = (w: World) => w.cf.workers.get(w.hub)?.config.vars as Record<string, string>;
const running = (w: World) => /router (\S+)/.exec(w.cf.workers.get(w.hub)?.bundle ?? "")?.[1];

/** A hub that one computer made, and a second one that joined it. The first is gone. */
async function joined(own = false): Promise<{ first: World; w: World }> {
  const first = computer();
  if (own) first.cf.notEntitled = NEVER;
  await first.init();
  first.cf.notEntitled = 0;
  const w = beside(first);
  await w.init();
  expect([w.state().joined !== undefined, w.cf.workers.size, deployment(first)?.list?.size]).toEqual([true, 1, 2]);
  Object.defineProperty(w, "hub", { value: first.hub });
  w.prompt.asked = [];
  return { first, w };
}
const stopOf = (run: Promise<unknown>) =>
  run.then(
    () => "it did not stop",
    (e: unknown) => {
      if (!(e instanceof SetupError)) throw e;
      return { code: e.code, what: e.message, fix: e.hint };
    },
  );
/** This computer keeps nothing of the account. */
const knowsNothing = (w: World) => {
  const { cloudflare, bucket, fly, joined } = w.state() as Record<string, unknown>;
  expect([cloudflare, bucket, fly, joined !== undefined]).toEqual([undefined, undefined, undefined, true]);
  expect([...w.cf.live]).toEqual([]);
};

afterEach(async () => {
  for (const dir of liveTempDirs()) await dropTempDir({ remove: async () => undefined } as never, dir);
});

describe("an older hub", () => {
  it("is updated after one yes and the sign-in, with every setting and secret that it had, and nothing else in the account is touched", async () => {
    const { w } = await joined();
    // Another hub, one with a chosen name that only says that it is this one, and something that is no hub.
    w.cf.put("lunafold-other1", { LUNAFOLD_ORIGIN: "https://lunafold-other1.owner.workers.dev", LUNAFOLD_WORKSPACE: "work" });
    w.cf.put("copy-of-it", { ...vars(w) });
    w.cf.put("shop", { A: "1" });
    const worker = w.cf.workers.get(w.hub);
    Object.assign(worker?.secrets ?? {}, { START_KEY: "kept" });
    const [was, secrets, others] = [vars(w), { ...worker?.secrets }, ["lunafold-other1", "copy-of-it", "shop"].map((n) => structuredClone(w.cf.workers.get(n)))];
    const { buckets } = w.cf.holds();

    w.publish("1.3.0");
    const deploys = w.cf.deployCalls.length;
    await w.init();
    expect(w.prompt.asked).toEqual([ASKS]);
    expect([w.cf.deployCalls.length - deploys, w.cf.deployCalls.at(-1)?.upgrade, running(w)]).toEqual([1, true, "1.3.0"]);
    const now = vars(w);
    // The image and the sum of the installer are those of the package.
    expect({ ...now, LUNAFOLD_MACHINE_IMAGE: "", LUNAFOLD_INSTALL_SHA256: "" }).toEqual({ ...was, LUNAFOLD_MACHINE_IMAGE: "", LUNAFOLD_INSTALL_SHA256: "" });
    expect(now.LUNAFOLD_MACHINE_IMAGE).toContain(":1.3.0@");
    expect(w.cf.workers.get(w.hub)?.secrets).toMatchObject(secrets);
    expect(["lunafold-other1", "copy-of-it", "shop"].map((n) => w.cf.workers.get(n))).toEqual(others);
    expect(w.cf.holds().buckets).toEqual(buckets);
    expect([w.router.findsFiles(w.hub), deployment(w)?.bootstraps.length]).toEqual([true, 1]);
    expect(w.output()).toContain("ok Your hub runs Lunafold 1.3.0 now.");
    knowsNothing(w);
    // The next run has nothing to do.
    await w.init();
    expect(w.prompt.asked).toEqual([ASKS]);
  });

  const LATER = "To update your hub, run `npx lunafold` in a terminal of your own.";
  it.each<[string, string, (w: World) => void]>([
    ["a no", "It stays as it is. To update it later, run `npx lunafold`.", (w) => w.prompt.on(/^Update it now/, false)],
    ["nobody at the keyboard", LATER, (w) => (w.prompt.interactive = false)],
    ["an agent", LATER, (w) => (w.env.CLAUDECODE = "1")],
  ])("stays with %s: one line with the command, and this computer itself is updated", async (_who, line, who) => {
    const { w } = await joined();
    const [before, logins] = [w.cf.holds(), w.cf.logins];
    w.publish("1.3.0");
    who(w);
    // Without a terminal a run needs a flag that names something, as everywhere.
    await w.init(["--no-modify-path"]);
    expect([w.cf.holds(), w.cf.logins]).toEqual([before, logins]);
    expect(w.output()).toContain(line);
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toContain("1.3.0");
    expect(w.loaded.size).toBe(1);
  });

  it("is not in the account of the sign-in, or only by name: it stays, and so does everything there", async () => {
    const { w } = await joined();
    const { host } = w.state().router as { host: string };
    w.publish("1.3.0");
    w.cf.accounts = [OTHER];
    w.cf.put("lunafold-abcdef", { LUNAFOLD_ORIGIN: `https://${host}` }, {}, OTHER.id);
    const before = w.cf.holds();
    expect(await stopOf(w.init())).toEqual({
      code: "hub_not_here",
      what: `This Cloudflare account does not have your hub: https://${host}`,
      fix: "run the same command again, and sign in with the account that your hub is in. Nothing in this one was touched, and your folder goes on syncing.",
    });
    expect(w.cf.holds()).toEqual(before);
    knowsNothing(w);
    // With the right one it goes on, also where that sign-in opens both.
    w.cf.accounts = [OTHER, { id: ACCOUNT_ID, name: "Owner's Account" }];
    await w.init();
    expect(running(w)).toBe("1.3.0");
    expect(w.cf.elsewhere).toEqual(before.elsewhere);
  });

  it("does not name the same workspace to this computer's key: nothing is touched", async () => {
    const { w } = await joined();
    w.publish("1.3.0");
    const before = w.cf.holds();
    const d = deployment(w);
    if (d !== undefined) d.deploymentId = "dep_01j00000000000000000000999";
    expect(await stopOf(w.init())).toMatchObject({ code: "hub_silent" });
    expect(w.cf.holds()).toEqual(before);
  });

  it("with a sign-in that is cut or refused is as it was, and the same command goes on", async () => {
    const { w } = await joined();
    w.publish("1.3.0");
    const before = w.cf.holds();
    w.cf.loginEnds = [{ end: "refused" }];
    expect(await stopOf(w.init())).toMatchObject({ code: "cloudflare_auth_failed" });
    expect(w.cf.holds()).toEqual(before);
    knowsNothing(w);
    await w.init();
    expect(running(w)).toBe("1.3.0");
  });
});

describe("two computers at once", () => {
  it("the same version twice is nothing: the second finds it done after its sign-in", async () => {
    const { first, w } = await joined();
    w.publish("1.3.0");
    first.publish("1.3.0");
    const deploys = w.cf.deployCalls.length;
    w.cf.onLogin = async () => {
      w.cf.onLogin = () => undefined;
      await at(first).init();
      at(w);
    };
    await w.init();
    expect([w.cf.deployCalls.length - deploys, running(w)]).toEqual([1, "1.3.0"]);
    expect(w.output()).toContain("Your hub runs Lunafold 1.3.0 now.");
  });

  it.each(["the computer that made it", "one that joined"])("an older one never goes over a newer one, from %s", async (who) => {
    const { first, w } = await joined();
    const it = who === "one that joined" ? w : at(first);
    it.publish("1.3.0");
    // Right before its upload another computer has uploaded a later version.
    const client = it.router.client.bind(it.router);
    it.router.client = (url) => {
      const real = client(url);
      return { ...real, status: async (token) => ({ ...(await real.status(token)), ...(it.cf.calls.at(-1)?.startsWith("workerSettings") ? { routerVersion: "1.4.0" } : {}) }) };
    };
    const deploys = it.cf.deployCalls.length;
    expect(await stopOf(it.init())).toMatchObject({ code: "package_older", fix: "`npx lunafold@latest init`" });
    expect(it.cf.deployCalls).toHaveLength(deploys);
  });

  it("a hub that is newer than this package is left alone", async () => {
    const { w } = await joined();
    w.router.reportedVersion = "1.9.0";
    const before = w.cf.holds();
    expect(await stopOf(w.init())).toMatchObject({ code: "package_older" });
    expect([w.cf.holds(), w.prompt.asked]).toEqual([before, []]);
  });
});

describe("a flag for the hub", () => {
  it("--storage r2 adds the storage from here, and its files are found", async () => {
    const { w } = await joined(true);
    await w.init(R2);
    expect(w.prompt.asked).toEqual([ASKS]);
    expect([w.cf.buckets.size, vars(w).LUNAFOLD_STORAGE, w.router.findsFiles(w.hub)]).toEqual([1, "r2", true]);
    expect(w.output()).toContain("Storage is added. Your hub moves its files over by itself.");
    knowsNothing(w);
    await w.init(R2);
    expect([w.prompt.asked.length, w.cf.buckets.size]).toEqual([1, 1]);
  });

  it("cut after its bucket was made: the same command takes that one, and makes no second", async () => {
    const { w } = await joined(true);
    w.cf.failDeploys = 2;
    expect(await stopOf(w.init(R2))).toMatchObject({ code: "wrangler_failed" });
    expect([w.cf.buckets.size, w.router.findsFiles(w.hub)]).toEqual([1, true]);
    await w.init(R2);
    expect([w.cf.buckets.size, vars(w).LUNAFOLD_STORAGE, w.router.findsFiles(w.hub)]).toEqual([1, "r2", true]);
    knowsNothing(w);
  });

  it("--storage r2 before the first files go up, as a join says when they do not fit: the hub gets it, and then the join goes on", async () => {
    const first = computer();
    first.cf.notEntitled = NEVER;
    await first.init();
    first.cf.notEntitled = 0;
    const w = beside(first);
    w.fs.fault("mkdir", `${HOME}/dev`, "ENOSPC");
    await expect(w.init()).rejects.toThrow();
    w.fs.faults.clear();
    expect([w.state().joined !== undefined, w.loaded.size]).toEqual([true, 0]);
    Object.defineProperty(w, "hub", { value: first.hub });
    w.prompt.asked = [];
    await w.init(R2);
    expect(w.prompt.asked).toEqual([ASKS]);
    expect([w.cf.buckets.size, vars(w).LUNAFOLD_STORAGE, w.router.findsFiles(w.hub), w.loaded.size, w.state().joined !== undefined]).toEqual([1, "r2", true, 1, true]);
    expect(deployment(w)?.list?.size).toBe(2);
    knowsNothing(w);
  });

  it("a bucket that a cut run began here counts for nothing once another computer gave the hub one", async () => {
    const { first, w } = await joined(true);
    w.cf.failDeploys = 2;
    expect(await stopOf(w.init(R2))).toMatchObject({ code: "wrangler_failed" });
    await at(first).init(R2);
    const bound = JSON.stringify(first.cf.workers.get(first.hub)?.config.r2_buckets);
    at(w).publish("1.3.0");
    await w.init();
    expect(JSON.stringify(w.cf.workers.get(w.hub)?.config.r2_buckets)).toBe(bound);
    expect([running(w), w.router.findsFiles(w.hub)]).toEqual(["1.3.0", true]);
  });

  it("--plan paid goes to the hub and into this computer's settings", async () => {
    const { w } = await joined();
    await w.init(["--plan", "paid"]);
    expect([vars(w).LUNAFOLD_PLAN, JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "{}").plan]).toEqual(["paid", "paid"]);
    knowsNothing(w);
  });

  it("--domain is a stop before anything is asked: an address stays", async () => {
    const { w } = await joined();
    const logins = w.cf.logins;
    expect(await stopOf(w.init(["--domain", "hub.example.com"]))).toMatchObject({ code: "host_change_unsupported" });
    expect([w.cf.logins, w.prompt.asked]).toEqual([logins, []]);
  });

  it("while the hub is silent: that is said, and nothing is asked", async () => {
    const { w } = await joined();
    const client = w.router.client.bind(w.router);
    w.router.client = (url) => ({ ...client(url), health: async () => false, status: async () => Promise.reject(new Error("fetch failed")) });
    const logins = w.cf.logins;
    await w.init(R2);
    expect(w.output()).toContain("Your hub does not answer right now, so nothing was changed there.");
    expect([w.cf.logins, w.prompt.asked]).toEqual([logins, []]);
  });
});

describe("what stands there", () => {
  /** The Mac that made the hub is gone, and this one is new: it joins with a yes. */
  async function second(t: Terminal): Promise<void> {
    await t.run();
    Object.defineProperty(t, "hub", { value: t.hub });
    const old = t.fs;
    t.keychain.clear();
    t.loaded.clear();
    t.fs = new FakeFs();
    t.cf.fs = t.fs;
    t.fs.mkdirSync("/tmp/fake", 0o777);
    for (const [path, file] of old.files) if (path.startsWith("/pkg/")) t.fs.files.set(path, file);
    for (const [path, mode] of old.dirs) if (path.startsWith("/pkg")) t.fs.dirs.set(path, mode);
    t.cwd = HOME;
    t.fs.mkdirSync(HOME, 0o750);
    expect(await t.run()).toBe(0);
    t.publish("0.5.0");
  }

  it("an update from the second computer", () =>
    saved("care-update", async (t) => {
      await second(t);
      expect(await t.run()).toBe(0);
      expect(t.worker().bundle).toContain("0.5.0");
    }));

  it("a no", () =>
    saved("care-no", async (t) => {
      await second(t);
      t.prompt.on(/^Update it now/, false);
      expect(await t.run()).toBe(0);
    }));

  it("another account", () =>
    saved("care-other-account", async (t) => {
      await second(t);
      t.cf.accounts = [OTHER];
      t.cf.put("shop", {}, {}, OTHER.id);
      expect(await t.run()).toBe(1);
    }));
});
