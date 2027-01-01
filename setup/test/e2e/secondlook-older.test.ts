// A second look at D-1762: what each command does in an account with a hub of 0.1.3, and beside one of today.
import { beforeEach, describe, expect, it } from "vitest";
import { HAS } from "../../src/commands.ts";
import { SetupError } from "../../src/errors.ts";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld, MADE_AT } from "../join/world.ts";

const OLD = "lunafold-old123";
const NEW = "lunafold-k3x9a2";
const dec = (day: number) => new Date(2026, 11, day, 12).getTime();
const at = (name: string) => `https://${name}.owner.workers.dev`;
const today = (w: World, name = NEW, more: Record<string, string> = {}, account?: string) =>
  w.cf.put(name, { LUNAFOLD_ORIGIN: at(name), LUNAFOLD_WORKSPACE: "dev", LUNAFOLD_MADE_ON: "MacBook-Pro", ...more }, { createdAt: dec(20) }, account);
const account = (setUp: (w: World) => void): World => {
  const w = new World();
  w.t = dec(23);
  setUp(w);
  return w;
};
const older = (w: World) => void w.cf.putOlder(OLD, dec(12));
const ends = (run: Promise<unknown>) =>
  run.then(
    () => ({ code: "no stop", what: "", fix: "" }),
    (e: unknown) => {
      if (!(e instanceof SetupError)) return { code: "threw", what: String(e), fix: "" };
      return { code: e.code, what: e.message, fix: e.hint ?? "" };
    },
  );
const play = (name: string, it: unknown) => console.log(`PLAY ${name}: ${JSON.stringify(it)}`);

beforeEach(() => {
  HAS.join = true;
});

describe("an older hub and one of today of which this run sees no settings", () => {
  const ways: [string, string[]][] = [["npx lunafold", []], ["init --plan free", ["--plan", "free"]], ["--recover", ["--recover"]]];

  it.each(ways)("today's is silent: %s never sends the person to a second hub", async (_name, args) => {
    const w = account((x) => (older(x), today(x), void x.cf.silent.add(NEW)));
    const before = w.cf.holds();
    const end = await ends(w.init(args));
    play(`silent ${args.join(" ")}`, end);
    expect(w.cf.holds()).toEqual(before);
    expect(end.code).toBe("hub_unknown");
  });

  it.each(ways)("another computer fills it right now: %s waits for it", async (_name, args) => {
    const w = account((x) => (older(x), void x.cf.put(NEW, {}, { deploys: 0, createdAt: dec(23) - 60_000 })));
    const before = w.cf.holds();
    const end = await ends(w.init(args));
    play(`filling ${args.join(" ")}`, end);
    expect(w.cf.holds()).toEqual(before);
    if (!args.includes("--recover")) expect(end.code).toBe("hub_filling");
  });

  it("the same with no older hub beside it, for comparison", async () => {
    const silent = account((x) => (today(x), void x.cf.silent.add(NEW)));
    play("silent alone", await ends(silent.init([])));
    const filling = account((x) => void x.cf.put(NEW, {}, { deploys: 0, createdAt: dec(23) - 60_000 }));
    play("filling alone", await ends(filling.init([])));
  });

  it("join says it the right way round", async () => {
    for (const how of ["silent", "filling"]) {
      const w = new JoinWorld();
      w.cf.workers.clear();
      w.cf.putOlder(OLD, MADE_AT);
      if (how === "silent") (w.put(), w.cf.silent.add(NEW));
      else w.cf.put(NEW, {}, { deploys: 0, createdAt: w.t - 60_000 });
      await w.join([]);
      play(`join ${how}`, w.said.slice(-330));
      expect(w.said).not.toContain("init --new");
    }
  });
});

describe("the whole story: today beside an old one, and tomorrow", () => {
  it("one computer: init --new, then init again, an update, uninstall, init; the old hub never changes", async () => {
    const w = account((x) => (older(x), void x.cf.put("lunafold", { ITS: "own" }).put("shop")));
    const was = structuredClone([w.cf.workers.get(OLD), w.cf.workers.get("lunafold"), w.cf.workers.get("shop")]);
    const same = () => expect([w.cf.workers.get(OLD), w.cf.workers.get("lunafold"), w.cf.workers.get("shop")]).toEqual(was);
    await w.init(["--new"]);
    const { hub } = w;
    same();
    w.t += 86_400_000;
    expect((await ends(w.init([]))).code).toBe("no stop");
    expect(w.hub).toBe(hub);
    same();
    w.publish("1.2.4");
    expect((await ends(w.init([]))).code).toBe("no stop");
    expect([w.hub, w.worker().deploys >= 2, w.cf.workers.size]).toEqual([hub, true, 4]);
    same();
    play("update again", await ends(w.init(["--new"])));
    same();
    expect(w.cf.workers.size).toBe(4);
    w.prompt.on(/^Remove/, true);
    for (const args of [[], ["--purge"]]) {
      const all = w.cf.holds();
      await w.uninstall(args);
      expect(w.cf.holds()).toEqual(all);
      const end = await ends(w.init([]));
      play(`after uninstall ${args.join(" ")}`, [end, w.cf.workers.size]);
      same();
      expect(w.cf.workers.size).toBe(4);
    }
  });

  it("two old ones, and a Worker of somebody else: each way is a stop, and nothing is written", async () => {
    for (const args of [[], ["--plan", "free"], ["--recover"], ["--recover", "--worker-name", OLD], ["--worker-name", OLD], ["--new", "--worker-name", OLD], ["--recover", "--worker-name", "shop"]]) {
      const w = account((x) => (older(x), void x.cf.putOlder("lunafold", dec(10)).put("shop", { ITS: "own" })));
      const before = w.cf.holds();
      const end = await ends(w.init(args));
      play(`two old ${args.join(" ")}`, end);
      expect(end.code).not.toBe("no stop");
      expect(w.cf.holds()).toEqual(before);
    }
    const w = new JoinWorld();
    w.cf.workers.clear();
    w.cf.putOlder(OLD, MADE_AT).putOlder("lunafold", MADE_AT).put("shop", { ITS: "own" });
    const before = w.cf.holds();
    expect(await w.join([])).toBe(1);
    play("two old join", w.said.slice(-300));
    expect(w.cf.holds()).toEqual(before);
  });

  it("made from source: its version is an old number, and it is one of today", async () => {
    const w = new JoinWorld();
    w.cf.workers.clear();
    w.put();
    Object.assign((w.cf.workers.get(NEW)!.config as { vars: Record<string, string> }).vars, { LUNAFOLD_HUB_VERSION: "0.1.0" });
    w.cf.putOlder(OLD, MADE_AT);
    await w.join([]);
    expect(w.hub1.joined().length).toBe(1);
  });

  it("settings with an address and without a version, as of a hub that was cut: what the person hears", async () => {
    const w = account((x) => today(x, NEW, { LUNAFOLD_HUB_VERSION: "" }));
    play("no version", await ends(w.init([])));
    const none = account((x) => void x.cf.put(NEW, {}, { createdAt: dec(23) - 60_000 }));
    const end = await ends(none.init([]));
    play("settings without any variable", [end, [...none.cf.workers.keys()]]);
  });
});

describe("two accounts behind one sign-in", () => {
  const [ACME, SIDE] = [{ id: "1".repeat(32), name: "Acme" }, { id: "2".repeat(32), name: "Side project" }];
  const two = (w: World) => (w.cf.accounts = [ACME, SIDE]);

  it("the old one in the account of the guess, today's in the other: join and npx lunafold find today's", async () => {
    for (const way of ["join", "init"]) {
      const w = new JoinWorld();
      const its = w.cf.workers.get(NEW)!;
      w.cf.workers.clear();
      two(w);
      w.cf.elsewhere.set(SIDE.id, new Map([[NEW, its]]));
      w.cf.putOlder(OLD, MADE_AT);
      const was = structuredClone(w.cf.workers);
      const secret = () => w.cf.elsewhere.get(SIDE.id)?.get(NEW)?.secrets.LUNAFOLD_JOIN_SHA256;
      w.secret = secret;
      if (way === "join") await w.join([]);
      else play("init in two accounts", await ends(w.init()));
      play(`${way} in two accounts`, [w.hub1.joined().length, w.said.slice(-200)]);
      expect(w.cf.workers).toEqual(was);
      expect(w.hub1.joined().length).toBe(1);
    }
  });

  it("today's in the account of the guess, the old one in the other; and --recover", async () => {
    for (const args of [[], ["--recover"], ["--plan", "free"]]) {
      for (const where of ["old elsewhere", "new elsewhere"]) {
        const w = account((x) => {
          two(x);
          x.cf.elsewhere.set(SIDE.id, new Map());
          if (where === "old elsewhere") (today(x), x.cf.putOlder(OLD, dec(12), SIDE.id));
          else (older(x), today(x, NEW, {}, SIDE.id));
        });
        const before = w.cf.holds();
        const end = await ends(w.init(args));
        play(`two accounts, ${where} ${args.join(" ")}`, end);
        const oldOne = (h: typeof before) => h.workers.get(OLD) ?? h.elsewhere.get(SIDE.id)?.get(OLD);
        expect(oldOne(w.cf.holds())).toEqual(oldOne(before));
      }
    }
  });

  it("only the old one, in the other account", async () => {
    const w = account((x) => (two(x), x.cf.elsewhere.set(SIDE.id, new Map()), void x.cf.putOlder(OLD, dec(12), SIDE.id)));
    const before = w.cf.holds();
    play("two accounts, old one in the other", await ends(w.init([])));
    expect(w.cf.holds()).toEqual(before);
  });
});

describe("a computer of 0.1.3 itself", () => {
  const record = (w: World, more: Record<string, unknown>) => {
    w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
    w.fs.writeSync(
      `${HOME}/.lunafold/setup-state.json`,
      JSON.stringify({
        version: 1,
        setupVersion: "0.1.3",
        folder: { path: `${HOME}/dev`, name: "dev", caseInsensitive: true },
        deviceName: "Studio",
        cloudflare: { plan: "free", accountId: w.cf.accounts[0]!.id, accountName: w.cf.accounts[0]!.name, storage: "r2" },
        bucket: { name: "lunafold-old-bucket", privateCheckedAt: 1 },
        router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false, deployedAt: 1, deployedVersion: "0.1.3" },
        machine: { provider: "none", name: "" },
        bootstrap: { deploymentId: "dep_1", laptopDeviceId: "dev_1", machineDeviceId: null, spaceId: "spc_1", spaceName: "dev", at: 1 },
        ...more,
      }),
      0o600,
    );
  };
  const old = (w: World) => {
    older(w);
    w.cf.buckets.set("lunafold-old-bucket", { managed: false, customDomains: [] });
    const its = w.cf.workers.get(OLD)!;
    (its.config as { r2_buckets?: unknown }).r2_buckets = [{ binding: "BUCKET", bucket_name: "lunafold-old-bucket" }];
    Object.assign(its, { secrets: { LUNAFOLD_BOOTSTRAP_SHA256: "0".repeat(64) } });
    Object.assign(its.config, { migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }], durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] } });
  };
  const DONE = { keychain: 1, config: 1, hooks: 1, launchd: 1 };
  const program = (w: World) => w.fs.writeSync(`${HOME}/.lunafold/bin/lunafold`, "binary 0.1.3", 0o755);

  it.each([
    ["set up to its end", { done: { ...DONE, passkey: 1 } }, true],
    ["cut before its passkey", { done: DONE }, true],
    ["cut before its key", { done: {} }, true],
    ["cut before the hub was begun", { bootstrap: undefined, done: {} }, true],
    ["cut in its first upload", { bootstrap: undefined, done: {}, router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false } }, true],
    ["its end, and uninstalled since", { done: { passkey: 1 } }, false],
  ] as [string, Record<string, unknown>, boolean][])("%s: nothing is written to the old hub", async (name, more, here) => {
    for (const args of [[], ["--new"], ["--recover"]]) {
      const w = account(old);
      record(w, more);
      if (here) program(w);
      w.prompt.on(/I have neither/, true);
      const was = structuredClone(w.cf.workers.get(OLD));
      const end = await ends(w.init(args));
      const now = w.cf.workers.get(OLD);
      const changed = JSON.stringify(now) !== JSON.stringify(was);
      play(`0.1.3 ${name}, ${args.join(" ") || "plain"}`, { ...end, changed, deploys: now?.deploys, workers: [...w.cf.workers.keys()] });
      expect.soft(changed, `${name} ${args.join(" ")}`).toBe(false);
    }
  });

  it("the second computer of 0.1.3, uninstalled, where the first one has a new hub by now", async () => {
    const w = account((x) => (old(x), today(x)));
    record(w, { done: { passkey: 1 } });
    const end = await ends(w.init([]));
    play("second old computer, npx lunafold", end);
    expect.soft(end.fix).not.toContain("init --new");
    const j = new JoinWorld();
    j.cf.putOlder(OLD, MADE_AT);
    record(j, { done: { passkey: 1 } });
    expect(await j.join([])).toBe(0);
    expect(j.hub1.joined().length).toBe(1);
  });

  it("the second computer of 0.1.3, still set up: join", async () => {
    for (const word of [[], ["dev"], ["my-workspace"]]) {
      const j = new JoinWorld();
      j.cf.putOlder(OLD, MADE_AT);
      record(j, { done: { ...DONE, passkey: 1 } });
      program(j);
      const before = structuredClone(j.cf.workers.get(OLD));
      const status = await j.join(word);
      play(`old computer, join ${word.join(" ")}`, [status, j.said.slice(-300)]);
      expect.soft(j.cf.workers.get(OLD)).toEqual(before);
    }
  });
});
