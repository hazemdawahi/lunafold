// Fourth look at D-1763 and D-1764: what a person of an older workspace reads and types, one line after the other, and setups of today cut anywhere.
import { beforeEach, describe, expect, it } from "vitest";
import { HAS } from "../../src/commands.ts";
import { SetupError } from "../../src/errors.ts";
import { fromBefore, type SetupState } from "../../src/state.ts";
import { BIN } from "../helpers/linux-pc.ts";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld, MADE_AT } from "../join/world.ts";

const OLD = "lunafold-old123";
const RECORD = `${HOME}/.lunafold/setup-state.json`;
const dec = (day: number) => new Date(2026, 11, day, 12).getTime();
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
/** What setup of 0.1.3 has written down, set up until what `more` leaves of it: with its storage, its program and the part in use. */
function record(w: World, more: Record<string, unknown>): void {
  const [account] = w.cf.accounts;
  w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
  w.fs.writeSync(
    RECORD,
    JSON.stringify({
      version: 1, setupVersion: "0.1.3", folder: { path: `${HOME}/dev`, name: "dev", caseInsensitive: true }, deviceName: "Studio",
      cloudflare: { plan: "free", accountId: account!.id, accountName: account!.name, storage: "r2" },
      bucket: { name: "lunafold-old-bucket", privateCheckedAt: 1 },
      router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false, deployedAt: 1, deployedVersion: "0.1.3" },
      machine: { provider: "none", name: "" },
      binary: { version: "0.1.3", sha256: "0".repeat(64), source: "release", installedAt: 1 },
      bootstrap: { deploymentId: "dep_1", laptopDeviceId: "dev_1", machineDeviceId: null, spaceId: "spc_1", spaceName: "dev", at: 1 },
      ...more,
    }),
    0o600,
  );
}
const used = { adapterVersionsInUse: { binary: "0".repeat(64), versions: ["0.1.0"] } };
const DONE = { keychain: 1, config: 1, hooks: 1, launchd: 1 };
const bare = { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false };
// In the order of steps/init.ts of 0.1.3: folder, Cloudflare, name, bucket, server, program, upload, bootstrap, key, server, settings, hooks, program, passkey.
const states: [string, Record<string, unknown>, boolean][] = [
  ["cut after its folder", { cloudflare: undefined, bucket: undefined, router: undefined, machine: undefined, binary: undefined, bootstrap: undefined, done: {} }, false],
  ["cut after its name", { bucket: undefined, machine: undefined, binary: undefined, router: bare, bootstrap: undefined, done: {} }, false],
  ["cut after its program was put there", { router: bare, bootstrap: undefined, done: {} }, true],
  ["cut after its upload", { bootstrap: undefined, done: {} }, true],
  ["cut after its bootstrap", { done: {} }, true],
  ["cut after its key", { done: { keychain: 1 } }, true],
  ["cut after its settings", { done: { keychain: 1, config: 1 } }, true],
  ["cut after its hooks", { done: { keychain: 1, config: 1, hooks: 1 } }, true],
  ["cut before its passkey", { ...used, done: DONE }, true],
  ["cut after somebody else took its passkey link, in its own recovery", { ...used, done: { config: 1, hooks: 1 } }, true],
  ["the same, with its new key", { ...used, done: { keychain: 1, config: 1, hooks: 1 } }, true],
  ["to its end", { ...used, done: { ...DONE, passkey: 1, appPassword: 1 } }, true],
  ["to its end, and taken off by the uninstall of 0.1.3", { ...used, done: { ...DONE, passkey: 1 } }, false],
  ["before its passkey, and taken off by the uninstall of 0.1.3", { ...used, done: DONE }, false],
];
const start = (w: World, more: Record<string, unknown>, here: boolean, at?: number): void => {
  older(w, at);
  record(w, more);
  if (here) w.fs.writeSync(BIN, "binary 0.1.3", 0o755);
  w.fs.mkdirSync(`${HOME}/dev`);
  w.fs.writeSync(`${HOME}/dev/a.txt`, "mine");
  w.prompt.on(/I have neither/, true).on(/^Remove /, true);
};
const words = (line: string): string[] => line.split(" ").slice(2);
/** One line typed: what came of it, and the lines that it names. */
async function type(w: World, line: string): Promise<{ end: string; names: string[] }> {
  const args = words(line);
  w.out.length = 0;
  try {
    if (args[0] === "uninstall") await w.uninstall(args.slice(1));
    else if (args[0] === "join") return { end: `join ${await (w as JoinWorld).join(args.slice(1))}`, names: [...(w as JoinWorld).text.replace(/\s+/g, " ").matchAll(/`(npx lunafold[^`]*)`/g)].map((m) => m[1]!) };
    else await w.init(args[0] === "init" ? args.slice(1) : args);
    return { end: "done", names: args[0] === "uninstall" ? [...w.output().matchAll(/`(npx lunafold[^`]*)`/g)].map((m) => m[1]!) : [] };
  } catch (e) {
    if (!(e instanceof SetupError)) return { end: `NO WORDS: ${(e as Error).message}`, names: [] };
    return { end: e.code, names: [...(e.hint ?? "").matchAll(/`(npx lunafold[^`]*)`/g)].map((m) => m[1]!) };
  }
}
beforeEach(() => void (HAS.join = true));

describe("1. word for word", () => {
  const firsts = ["npx lunafold", "npx lunafold init --new", "npx lunafold --recover", "npx lunafold init --dev /repo", "npx lunafold init --new --dev /repo", "npx lunafold init --plan paid", "npx lunafold init --storage r2", "npx lunafold init --folder /Users/owner/dev", "npx lunafold uninstall", "npx lunafold uninstall --purge"];
  for (const silent of [false, true])
    it.each(states)(`${silent ? "silent first, " : ""}%s: the first line that is named, then the next, ends with a hub of today`, async (name, more, here) => {
      for (const first of firsts) {
        const w = new World();
        w.t = dec(23);
        start(w, more, here);
        if (first.includes("--dev")) await w.haveTool();
        if (silent) w.cf.silent.add(OLD);
        const before = structuredClone([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]);
        const way: string[] = [];
        let line = first;
        let ended = false;
        for (let n = 0; n < 8; n++) {
          const { end, names } = await type(w, line);
          way.push(`${line.replace("npx lunafold", "L")} -> ${end}`);
          if (n === 0) w.cf.silent.clear();
          if (end === "done" && !line.includes("uninstall")) {
            ended = true;
            break;
          }
          // "run the same command again" has no line of its own first.
          line = end === "hub_unknown" || end === "hub_silent" || end === "hub_filling" ? line : line.includes("uninstall") ? (names.find((x) => x.includes("--new")) ?? "npx lunafold") : (names[0] ?? "npx lunafold");
        }
        console.log(`PLAY1 ${silent ? "silent" : "says  "} | ${name} | ${way.join(" || ")} | workers ${w.cf.workers.size}`);
        expect([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]).toEqual(before);
        expect([ended, w.cf.workers.size, w.fs.text(`${HOME}/dev/a.txt`), way.join()]).toEqual([true, 2, "mine", expect.not.stringContaining("NO WORDS")]);
      }
    });
});

describe("2. the second computer, where the first one has made the new hub", () => {
  it.each(states)("%s: what the last words on the screen name does not make another hub", async (name, more, here) => {
    const w = new JoinWorld();
    start(w, more, here, MADE_AT);
    const way: string[] = [];
    const { names } = await type(w, "npx lunafold uninstall");
    const line = names.find((x) => x.includes("--new")) ?? "npx lunafold";
    const { end } = await type(w, line).catch((e: Error) => ({ end: e.message }));
    way.push(`uninstall names ${JSON.stringify(names)}`, `${line} -> ${end}`);
    console.log(`PLAY2 ${name} | ${way.join(" || ")} | workers ${[...w.cf.workers.keys()].join()} | joined ${w.hub1.joined().length}`);
    expect([w.cf.workers.size, w.hub1.joined().length]).toEqual([2, 1]);
  });
  it.each(states)("%s: in a world where a second new hub can come to its end", async (name, more, here) => {
    const w = new World();
    w.t = dec(23);
    start(w, more, here);
    w.cf.put("lunafold-k3x9a2", { LUNAFOLD_ORIGIN: "https://lunafold-k3x9a2.owner.workers.dev", LUNAFOLD_WORKSPACE: "dev", LUNAFOLD_MADE_ON: "MacBook-Pro" }, { createdAt: dec(20) });
    const { names } = await type(w, "npx lunafold uninstall");
    const line = names.find((x) => x.includes("--new")) ?? "npx lunafold";
    const { end } = await type(w, line).catch((e: Error) => ({ end: e.message }));
    console.log(`PLAY2c ${name} | ${line} -> ${end} | workers ${w.cf.workers.size} | last line: ${w.out.at(-1)?.slice(0, 120)}`);
    expect(w.cf.workers.size).toBe(2);
  });
  it.each(states)("%s: npx lunafold join my-workspace", async (name, more, here) => {
    const w = new JoinWorld();
    start(w, more, here, MADE_AT);
    const way: string[] = [];
    let line = "npx lunafold join my-workspace";
    for (let n = 0; n < 6; n++) {
      const { end, names } = await type(w, line);
      way.push(`${line.replace("npx lunafold", "L")} -> ${end} ${end === "join 1" ? w.said.slice(-260) : ""}`);
      if (end === "join 0" || (end === "done" && !line.includes("uninstall"))) break;
      line = line.includes("uninstall") ? "npx lunafold" : (names[0] ?? "npx lunafold");
    }
    console.log(`PLAY2b ${name} | ${way.join(" || ")} | workers ${w.cf.workers.size} | joined ${w.hub1.joined().length}`);
    expect([w.cf.workers.size, w.hub1.joined().length]).toEqual([2, 1]);
  });
});

describe("3. what the uninstall says", () => {
  it("the whole of it, in an older workspace and in one of today", async () => {
    for (const [name, more] of [["older, with a passkey", { ...used, done: { ...DONE, passkey: 1 } }], ["older, without one", { ...used, done: DONE }]] as const) {
      const w = new World();
      w.t = dec(23);
      start(w, more, true);
      await type(w, "npx lunafold uninstall");
      console.log(`PLAY3 ${name}, first:\n${w.output()}`);
      await type(w, "npx lunafold uninstall");
      console.log(`PLAY3 ${name}, second:\n${w.output()}`);
      expect.soft(w.output(), name).not.toContain("goes back into this hub");
    }
    const w = new World();
    await w.init();
    w.prompt.on(/^Remove /, true);
    await type(w, "npx lunafold uninstall");
    console.log(`PLAY3 today:\n${w.output()}`);
  });
  it("one that is cut anywhere, and typed again, never says that the old hub takes this computer back", async () => {
    const wrong: string[] = [];
    let k = 1;
    for (; k < 80; k++) {
      const w = new World();
      w.t = dec(23);
      start(w, { ...used, done: DONE }, true);
      let n = 0;
      let dead = false;
      for (const op of ["writeFileAtomic", "remove"] as const) {
        const real = (w.fs[op] as (...a: unknown[]) => Promise<void>).bind(w.fs);
        (w.fs as unknown as Record<string, unknown>)[op] = async (...a: unknown[]) => {
          if (dead) throw new Error("cut");
          if (++n === k) {
            dead = true;
            throw new Error("cut");
          }
          return real(...a);
        };
      }
      await type(w, "npx lunafold uninstall");
      if (n < k) break;
      n = 1000;
      dead = false;
      await type(w, "npx lunafold uninstall");
      const text = w.output();
      if (/goes back into this hub/.test(text)) wrong.push(`${k}: wrong way`);
      if (/the hooks for Claude Code stay/.test(text)) wrong.push(`${k}: hooks`);
      const { end } = await type(w, "npx lunafold");
      const next = end === "older_hub" ? (await type(w, "npx lunafold init --new")).end : end;
      if (next !== "done" || w.cf.workers.size !== 2) wrong.push(`${k}: ${end} ${next} ${w.cf.workers.size}`);
    }
    console.log(`PLAY3b ${k - 1} places: ${JSON.stringify(wrong)}`);
    expect(wrong).toEqual([]);
  });
});

describe("4. a computer of today is never taken for an older one", () => {
  /** Cut at the k-th change of the disk, of the account or of the hub. */
  const cutAt = (w: World, k: number): { n: () => number; heal: () => void } => {
    let n = 0;
    let on = true;
    const step = () => {
      if (on && ++n >= k) throw new Error("cut");
    };
    const write = w.fs.writeFileAtomic.bind(w.fs);
    w.fs.writeFileAtomic = async (path: string, ...rest: [string | Uint8Array, number]) => {
      if (path === RECORD) step();
      return write(path, ...rest);
    };
    const io = w.io.bind(w);
    w.io = () => {
      const it = io();
      const wire = <P extends object>(part: P): P => new Proxy(part, { get: (o, p) => { const f: unknown = Reflect.get(o, p); return typeof f === "function" ? async (...a: unknown[]) => { step(); return f.apply(o, a); } : f; } });
      return { ...it, router: (url) => wire(it.router(url)), wrangler: (m) => wire(it.wrangler(m)), launchd: wire(it.launchd), lunafold: wire(it.lunafold) };
    };
    return { n: () => n, heal: () => void (on = false) };
  };
  const runs: [string, string[][], string[]][] = [
    ["a first setup", [], []],
    ["--recover", [[]], ["--recover"]],
    ["a second run", [[]], []],
    ["--new after an uninstall", [[], ["uninstall"]], ["--new"]],
    ["a run after an uninstall", [[], ["uninstall"]], []],
    ["an uninstall", [[]], ["uninstall"]],
  ];
  it.each(runs)("%s, cut at every step", async (name, first, args) => {
    const seen = new Map<string, number>();
    const wrong: string[] = [];
    let k = 1;
    for (; k < 200; k++) {
      const w = new World();
      w.t = dec(23);
      w.prompt.on(/I have neither/, true).on(/^Remove /, true);
      for (const a of first) a[0] === "uninstall" ? await w.uninstall() : await w.init(a);
      const cut = cutAt(w, k);
      await (args[0] === "uninstall" ? w.uninstall() : w.init(args)).catch(() => undefined);
      if (cut.n() < k) break;
      cut.heal();
      if (fromBefore(w.state() as unknown as SetupState)) wrong.push(`${k}: the record looks older`);
      let way = "";
      let line = "npx lunafold";
      for (let n = 0; n < 5; n++) {
        const { end, names } = await type(w, line);
        way += `${line.replace("npx lunafold", "L")} -> ${end}; `;
        if (end === "done") break;
        line = names[0] ?? "npx lunafold";
      }
      seen.set(way, (seen.get(way) ?? 0) + 1);
      if (!way.endsWith("done; ") || /older/.test(way)) wrong.push(`${k}: ${way}`);
    }
    console.log(`PLAY4 ${name}: ${k - 1} places: ${JSON.stringify([...seen])} wrong ${JSON.stringify(wrong)}`);
    expect(k).toBeGreaterThan(3);
    expect(wrong).toEqual([]);
  });
});

describe("5. --recover of a person who needs it", () => {
  it("a computer with its list, where Cloudflare gives no settings and the hub is silent or lies, and a new computer", async () => {
    const said: string[] = [];
    for (const silent of [false, true])
      for (const fresh of [false, true]) {
        const w = new World();
        w.t = dec(23);
        w.prompt.on(/I have neither/, true);
        await w.init();
        const hub = w.hub;
        if (silent) w.cf.silent.add(hub);
        if (fresh) for (const path of [...w.fs.files.keys()]) if (path.startsWith(`${HOME}/.lunafold`)) w.fs.files.delete(path);
        const deploys = w.worker(hub).deploys;
        const a = await type(w, "npx lunafold --recover");
        const moved = w.worker(hub).deploys > deploys;
        w.cf.silent.clear();
        const b = a.end === "done" ? a : await type(w, "npx lunafold --recover");
        said.push(`silent ${silent}, new computer ${fresh}: ${a.end} (uploaded ${moved}), then ${b.end}, workers ${w.cf.workers.size}`);
        expect.soft([b.end, w.cf.workers.size]).toEqual(["done", 1]);
      }
    // Taken back, cut before the new list, and Cloudflare says nothing in the next run.
    const w = new World();
    w.t = dec(23);
    w.prompt.on(/I have neither/, true);
    await w.init();
    const s = w.state() as { done: Record<string, unknown>; listAnew?: true };
    delete s.done.trust;
    delete s.done.launchd;
    s.listAnew = true;
    w.fs.writeSync(RECORD, JSON.stringify(s), 0o600);
    w.cf.silent.add(w.hub);
    const c = await type(w, "npx lunafold");
    w.cf.silent.clear();
    const d = await type(w, "npx lunafold");
    said.push(`taken back and cut, silent: ${c.end}, then ${d.end}`);
    // Cut in the call that takes it back, and typed again while Cloudflare says nothing.
    const v = new World();
    v.t = dec(23);
    v.prompt.on(/I have neither/, true);
    await v.init();
    const r = v.state() as { done: Record<string, unknown> };
    delete r.done.trust;
    delete r.done.keychain;
    v.fs.writeSync(RECORD, JSON.stringify(r), 0o600);
    v.cf.silent.add(v.hub);
    const e1 = await type(v, "npx lunafold --recover");
    v.cf.silent.clear();
    const e2 = await type(v, "npx lunafold --recover");
    said.push(`cut in the call, then --recover, silent: ${e1.end}, then ${e2.end}`);
    console.log(`PLAY5 ${said.join("\n")}`);
    expect.soft(d.end).toBe("done");
  });
});
