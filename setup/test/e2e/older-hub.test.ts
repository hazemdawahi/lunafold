// A hub from before the lists of machines, and what is beside it (contracts/trust.md §20, D-1768): nobody is sent to a second new
// hub, and no program of today goes over the old one, whatever the record of this computer says.
import { beforeEach, describe, expect, it } from "vitest";
import { HAS } from "../../src/commands.ts";
import { SetupError } from "../../src/errors.ts";
import { BIN } from "../helpers/linux-pc.ts";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld, MADE_AT } from "../join/world.ts";

const OLD = "lunafold-old123";
const NEW = "lunafold-k3x9a2";
const dec = (day: number) => new Date(2026, 11, day, 12).getTime();
const at = (name: string) => `https://${name}.owner.workers.dev`;
const today = (w: World, name = NEW) => w.cf.put(name, { LUNAFOLD_ORIGIN: at(name), LUNAFOLD_WORKSPACE: "dev", LUNAFOLD_MADE_ON: "MacBook-Pro" }, { createdAt: dec(20) });

/** What a hub of 0.1.3 has: its bucket, a secret and the class with its files. */
function older(w: World, createdAt = dec(12)): void {
  w.cf.putOlder(OLD, createdAt);
  w.cf.buckets.set("lunafold-old-bucket", { managed: false, customDomains: [] });
  const its = w.cf.workers.get(OLD)!;
  Object.assign(its, { secrets: { LUNAFOLD_BOOTSTRAP_SHA256: "0".repeat(64) } });
  Object.assign(its.config, {
    r2_buckets: [{ binding: "BUCKET", bucket_name: "lunafold-old-bucket" }],
    migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
    durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] },
  });
}

/** The record of a computer of 0.1.3, set up until what `more` leaves of it. */
function record(w: World, more: Record<string, unknown>): void {
  const [account] = w.cf.accounts;
  w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
  w.fs.writeSync(
    `${HOME}/.lunafold/setup-state.json`,
    JSON.stringify({
      version: 1,
      setupVersion: "0.1.3",
      folder: { path: `${HOME}/dev`, name: "dev", caseInsensitive: true },
      deviceName: "Studio",
      cloudflare: { plan: "free", accountId: account!.id, accountName: account!.name, storage: "r2" },
      bucket: { name: "lunafold-old-bucket", privateCheckedAt: 1 },
      router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false, deployedAt: 1, deployedVersion: "0.1.3" },
      machine: { provider: "none", name: "" },
      bootstrap: { deploymentId: "dep_1", laptopDeviceId: "dev_1", machineDeviceId: null, spaceId: "spc_1", spaceName: "dev", at: 1 },
      ...more,
    }),
    0o600,
  );
}
const DONE = { keychain: 1, config: 1, hooks: 1, launchd: 1 };
const program = (w: World) => w.fs.writeSync(BIN, "binary 0.1.3", 0o755);

const world = (setUp: (w: World) => void): World => {
  const w = new World();
  w.t = dec(23);
  setUp(w);
  return w;
};
const ends = (run: Promise<unknown>): Promise<{ code: string; fix: string }> =>
  run.then(
    () => ({ code: "done", fix: "" }),
    (e: unknown) => {
      if (e instanceof SetupError) return { code: e.code, fix: e.hint ?? "" };
      throw e;
    },
  );

beforeEach(() => {
  HAS.join = true;
});

describe("beside an older hub, one of today that this run cannot read is said first", () => {
  const ways: [string, string[]][] = [["npx lunafold", []], ["init --plan free", ["--plan", "free"]], ["--recover", ["--recover"]]];

  it.each(ways)("Cloudflare gives no settings for it: %s", async (_, args) => {
    const w = world((x) => (older(x), today(x), void x.cf.silent.add(NEW)));
    const before = w.cf.holds();
    const { code, fix } = await ends(w.init(args));
    expect([code, fix]).toEqual(["hub_unknown", "run the same command again. Only if you know that it is no hub of yours: `npx lunafold init --new`"]);
    expect(w.cf.holds()).toEqual(before);
  });

  it.each(ways)("another computer makes it right now: %s", async (_, args) => {
    const w = world((x) => (older(x), void x.cf.put(NEW, {}, { deploys: 0, createdAt: dec(23) - 60_000 })));
    const before = w.cf.holds();
    expect(await ends(w.init(args))).toEqual({ code: "hub_filling", fix: "wait 4 minutes, then run the same command again." });
    expect(w.cf.holds()).toEqual(before);
  });
});

describe("a computer whose record names an older hub", () => {
  const states: [string, Record<string, unknown>, boolean][] = [
    ["set up to its end", { done: { ...DONE, passkey: 1 } }, true],
    ["cut before its passkey", { done: DONE }, true],
    ["cut before its program ran", { done: { keychain: 1, config: 1 } }, true],
    ["cut before its key", { done: {} }, true],
    ["cut before its hub was begun", { bootstrap: undefined, done: {} }, true],
    ["cut in its first upload", { bootstrap: undefined, done: {}, router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false } }, true],
    ["uninstalled", { done: { passkey: 1 } }, false],
    ["cut, and uninstalled", { done: {} }, false],
    ["joined, and uninstalled", { done: {}, joined: { plan: "free", place: "dev" } }, false],
  ];
  const on = (more: Record<string, unknown>, here: boolean, beside = (_: World) => {}) =>
    world((x) => {
      older(x);
      beside(x);
      record(x, more);
      if (here) program(x);
      x.fs.mkdirSync(`${HOME}/dev`);
      x.fs.writeSync(`${HOME}/dev/a.txt`, "mine");
      x.prompt.on(/I have neither/, true);
    });

  it.each(states)("%s: no run writes to that hub, and the way that is named ends with one of today", async (_, more, here) => {
    for (const args of [[], ["--new"], ["--recover"]]) {
      const w = on(more, here);
      const [hub, buckets] = structuredClone([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]);
      let { code } = await ends(w.init(args));
      // Where its program runs, the run stops before it changes anything.
      if (here && "launchd" in (more.done as object)) expect([code, w.fs.text(BIN), w.cf.logins]).toEqual(["older_workspace", "binary 0.1.3", 0]);
      if (code === "older_workspace") {
        w.prompt.on(/^Remove /, true);
        await w.uninstall();
        ({ code } = await ends(w.init()));
      }
      if (code !== "done") {
        expect([code, w.cf.workers.size]).toEqual(["older_hub", 1]);
        expect(await ends(w.init(["--new"]))).toEqual({ code: "done", fix: "" });
      }
      expect([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]).toEqual([hub, buckets]);
      expect([w.cf.workers.size, w.deployment()?.bootstraps.length, w.fs.text(`${HOME}/dev/a.txt`)]).toEqual([2, 1, "mine"]);
    }
  });

  it.each(states)("%s, and Cloudflare gives no settings for that hub: --recover does not go over it either", async (_, more, here) => {
    for (const args of [["--recover"], ["--recover", "--worker-name", OLD]]) {
      const w = on(more, here);
      w.cf.silent.add(OLD);
      const [hub, buckets] = structuredClone([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]);
      expect(["older_workspace", "hub_silent", "hub_unknown"]).toContain((await ends(w.init(args))).code);
      expect([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket"), w.cf.workers.size]).toEqual([hub, buckets, 1]);
    }
  });

  it.each(states.filter(([, , here]) => !here))("%s, where another computer has a new hub: npx lunafold joins that one", async (_, more) => {
    const w = new JoinWorld();
    older(w, MADE_AT);
    record(w, more);
    const before = structuredClone(w.cf.workers.get(OLD));
    await w.init();
    expect([w.hub1.joined().length, w.cf.workers.size, w.cf.workers.get(OLD)]).toEqual([1, 2, before]);
  });

  // `init --new` looks for no hub, so those words would make a second new one on each further computer.
  it.each(states)("%s: the uninstall, typed once or twice, names the run that joins the new hub of another computer", async (_, more, here) => {
    for (const times of [1, 2]) {
      const w = new JoinWorld();
      older(w, MADE_AT);
      record(w, more);
      if (here) program(w);
      w.prompt.on(/^Remove /, true);
      for (let n = 0; n < times; n++) {
        w.out.length = 0;
        await w.uninstall();
        expect(w.output()).not.toMatch(/goes back into this hub|init --new/);
        // Nothing is said of a hub that this computer only joined, or never heard to be there.
        expect(w.output().includes("To set Lunafold up again: `npx lunafold`.")).toBe(!("joined" in more) && !("router" in more));
      }
      await w.init();
      expect([w.hub1.joined().length, w.cf.workers.size]).toEqual([1, 2]);
    }
  });

  it("set up, where another computer has a new hub: the way that is named joins that one", async () => {
    const w = new JoinWorld();
    older(w, MADE_AT);
    record(w, { done: { ...DONE, passkey: 1 } });
    program(w);
    const end = await ends(w.init());
    expect(end).toMatchObject({ code: "older_workspace", fix: expect.stringContaining("`npx lunafold init --new` on the first one and `npx lunafold` on the others") });
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    await w.init();
    expect([w.hub1.joined().length, w.cf.workers.size]).toEqual([1, 2]);
  });
});

describe("right before an upload", () => {
  /** Set up, and cut right before its list: the record has none, and the hub answers this computer. */
  async function without(change: (w: World) => void): Promise<World> {
    const w = world(() => undefined);
    await w.init();
    const state = w.state() as { done: Record<string, number> };
    delete state.done.trust;
    delete state.done.launchd;
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify(state), 0o600);
    w.publish("1.3.0");
    change(w);
    return w;
  }

  it("Cloudflare gives no settings, and only the hub says its version: nothing is uploaded", async () => {
    const w = await without((x) => void x.cf.silent.add(x.hub));
    expect((await ends(w.init())).code).toBe("hub_silent");
    expect(w.worker().deploys).toBe(1);
    w.cf.silent.clear();
    expect((await ends(w.init())).code).toBe("done");
    expect(w.worker().deploys).toBeGreaterThan(1);
  });

  it("its settings lose their version after the first look: nothing is uploaded", async () => {
    const w = await without((x) => {
      const api = x.cf.api.bind(x.cf);
      let asked = 0;
      x.cf.api = (token) => {
        const cf = api(token);
        return {
          ...cf,
          workerSettings: async (id, name) => {
            const its = await cf.workerSettings(id, name);
            if (its !== null && ++asked > 1) delete (its.vars as Record<string, string>).LUNAFOLD_HUB_VERSION;
            return its;
          },
        };
      };
    });
    expect((await ends(w.init())).code).toBe("older_workspace");
    expect(w.worker().deploys).toBe(1);
  });
});
