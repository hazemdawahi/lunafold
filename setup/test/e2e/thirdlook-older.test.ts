// Third look at D-1768: an older hub that Cloudflare says nothing of, every record of a computer of 0.1.3, and setups of today that are cut anywhere.
import { beforeEach, describe, expect, it } from "vitest";
import { HAS } from "../../src/commands.ts";
import { SetupError } from "../../src/errors.ts";
import { BIN } from "../helpers/linux-pc.ts";
import { HOME, World } from "../helpers/world.ts";

const OLD = "lunafold-old123";
const dec = (day: number) => new Date(2026, 11, day, 12).getTime();
function older(w: World): void {
  w.cf.putOlder(OLD, dec(12));
  w.cf.buckets.set("lunafold-old-bucket", { managed: false, customDomains: [] });
  const its = w.cf.workers.get(OLD)!;
  Object.assign(its, { secrets: { LUNAFOLD_BOOTSTRAP_SHA256: "0".repeat(64) } });
  Object.assign(its.config, {
    r2_buckets: [{ binding: "BUCKET", bucket_name: "lunafold-old-bucket" }],
    migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
    durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] },
  });
}
function record(w: World, more: Record<string, unknown>): void {
  const [account] = w.cf.accounts;
  w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
  w.fs.writeSync(
    `${HOME}/.lunafold/setup-state.json`,
    JSON.stringify({
      version: 1, setupVersion: "0.1.3", folder: { path: `${HOME}/dev`, name: "dev", caseInsensitive: true }, deviceName: "Studio",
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
const states: [string, Record<string, unknown>, boolean][] = [
  ["set up to its end", { done: { ...DONE, passkey: 1 } }, true],
  ["cut before its passkey", { done: DONE }, true],
  ["cut before its program ran", { done: { keychain: 1, config: 1 } }, true],
  ["cut before its key", { done: {} }, true],
  ["cut in its first upload", { bootstrap: undefined, done: {}, router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false } }, true],
  ["cut in its first upload, its name begun", { bootstrap: undefined, done: {}, begun: [{ name: OLD, accountId: "x" }], router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false } }, true],
  ["cut while it was taken back", { done: {}, router: { workerName: OLD, host: `${OLD}.owner.workers.dev`, customDomain: false, recovering: true } }, true],
  ["uninstalled", { done: { passkey: 1 } }, false],
  ["cut, and uninstalled", { done: {} }, false],
  ["joined, and uninstalled", { done: {}, joined: { plan: "free", place: "dev" } }, false],
  ["joined, and cut", { done: {}, joined: { plan: "free", place: "dev" } }, true],
  ["joined, with its key, and cut", { done: { keychain: 1, config: 1 }, joined: { plan: "free", place: "dev" } }, true],
  ["joined, to its end", { done: DONE, joined: { plan: "free", place: "dev" } }, true],
];
const world = (more: Record<string, unknown> | null, here: boolean, silent: boolean): World => {
  const w = new World();
  w.t = dec(23);
  older(w);
  if (silent) w.cf.silent.add(OLD);
  if (more !== null) record(w, more);
  if (here) w.fs.writeSync(BIN, "binary 0.1.3", 0o755);
  w.fs.mkdirSync(`${HOME}/dev`);
  w.fs.writeSync(`${HOME}/dev/a.txt`, "mine");
  w.prompt.on(/I have neither/, true).on(/^Remove /, true);
  return w;
};
const ends = (run: Promise<unknown>): Promise<string> =>
  run.then(
    () => "done",
    (e: unknown) => {
      if (e instanceof SetupError) return `${e.code} | ${e.hint?.split("\n")[0] ?? ""}`;
      return `NO WORDS: ${(e as Error).message}`;
    },
  );
beforeEach(() => void (HAS.join = true));

describe("the older hub stays byte for byte as it is", () => {
  for (const silent of [false, true])
    for (const args of [[], ["--new"], ["--recover"], ["--plan", "paid"], ["--storage", "do"], ["--worker-name", OLD], ["--recover", "--worker-name", OLD], ["--new", "--worker-name", OLD]])
      it.each([["no record", null, false] as const, ...states])(`${silent ? "silent, " : ""}init ${args.join(" ")}: %s`, async (name, more, here) => {
        const w = world(more as Record<string, unknown> | null, here, silent);
        const hub = structuredClone([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]);
        const said = [await ends(w.init(args)), await ends(w.init(args))];
        if (here) said.push(`uninstall ${await ends(w.uninstall())}`, await ends(w.init(args)));
        // Cloudflare says it again.
        w.cf.silent.clear();
        said.push(`then ${await ends(w.init())}`);
        console.log(`PLAY ${silent ? "silent" : "says  "} | init ${args.join(" ")} | ${name} | ${said.join(" || ")} | workers ${w.cf.workers.size}`);
        expect([w.cf.workers.get(OLD), w.cf.buckets.get("lunafold-old-bucket")]).toEqual(hub);
        expect(w.fs.text(`${HOME}/dev/a.txt`)).toBe("mine");
        expect(said.join()).not.toContain("NO WORDS");
      });
});

describe("a hub of today is never taken for an old one", () => {
  it("cut at each of its calls to Cloudflare, the next run goes on with it", async () => {
    const seen: string[] = [];
    let last = 0;
    for (let k = 1; k <= 60; k++) {
      const w = new World();
      w.t = dec(23);
      let n = 0;
      const api = w.cf.api.bind(w.cf);
      const count = (name: string) => {
        if (++n === k) throw Object.assign(new Error(`cut at ${name}`), { cut: true });
      };
      w.cf.api = (token) =>
        new Proxy(api(token), {
          get: (o, p) => {
            const f = (o as unknown as Record<string | symbol, unknown>)[p];
            return typeof f !== "function" ? f : async (...a: unknown[]) => (count(String(p)), (f as (...a: unknown[]) => unknown).apply(o, a));
          },
        });
      const first = await ends(w.init());
      if (n < k) break;
      last = k;
      const second = await ends(w.init());
      const third = second === "done" ? "" : await ends(w.init());
      seen.push(`${k}: ${first} -> ${second} ${third} (${w.cf.workers.size})`);
      expect(`${second} ${third}`).not.toMatch(/older/);
      expect([second, third]).toContain("done");
    }
    console.log(`PLAY cut ${last} places\n${seen.join("\n")}`);
    expect(last).toBeGreaterThan(5);
  });
});
