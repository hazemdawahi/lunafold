// Where a hub keeps its files (config.md §4): a new hub without a question, a hub that exists, and "Add storage", also cut
// anywhere and run again. The fake router says where its files are by its own record, so a run that would put another
// storage under a hub shows up as files that it does not find.
import { afterEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { SetupError } from "../../src/errors.ts";
import { dropTempDir, liveTempDirs } from "../../src/lib/temp.ts";
import { runInit } from "../../src/steps/init.ts";
import { ACCOUNT_ID, cfError } from "../helpers/fake-cloud.ts";
import { FakeFs } from "../helpers/fake-fs.ts";
import { HOME, World } from "../helpers/world.ts";

const LINK = "https://dash.cloudflare.com/oauth2/fake-sign-in";
const R2_PAGE = `https://dash.cloudflare.com/${ACCOUNT_ID}/r2/overview`;
const STATE = `${HOME}/.lunafold/setup-state.json`;
const R2 = ["--storage", "r2"];
const S3 = ["--storage", "s3"];
const ADDED = "ok Storage is added. Your hub moves its files over by itself. You can go on working.";
const NEVER = Number.POSITIVE_INFINITY;

const computer = (setUp: (w: World) => void = () => undefined): World => {
  const w = new World();
  w.prompt.on(/Where should sessions continue|Which cloud machine does this deployment use/, "none").on(/Keep passkey|^Remove /, true);
  w.prompt.on(/Access Key ID/, "c".repeat(32)).on(/Secret Access Key/, "d".repeat(64)).on(/limited to object read and write/, true);
  setUp(w);
  return w;
};

/** Another computer, whose person signs in to the same account. */
const another = (w: World): World => {
  const w2 = computer();
  w2.cf = Object.assign(w.cf, { fs: w2.fs });
  w2.router = w.router;
  // It draws other names than the first one.
  for (let n = 0; n < 50; n++) w2.io().random.bytes(1);
  return w2;
};
/** The first computer has the account's sign-ins again. */
const back = (w: World): World => (Object.assign(w.cf, { fs: w.fs }), w);

/** A hub whose files are in itself: its account has R2 off. `notEntitled` 0 then turns it on. */
const ownHub = async (args: string[] = []): Promise<World> => {
  const w = computer((x) => (x.cf.notEntitled = NEVER));
  await w.init(args);
  w.cf.notEntitled = 0;
  return w;
};

/** A hub that had a bucket from its start. */
const bucketHub = async (args: string[] = []): Promise<World> => {
  const w = computer();
  await w.init(args);
  return w;
};
/** And one that got it beside its own storage. */
const bothHub = async (): Promise<World> => {
  const w = await ownHub();
  await w.init(R2);
  return w;
};

const stopOf = (run: Promise<unknown>) =>
  run.then(
    () => "it did not stop",
    (e: unknown) => {
      if (!(e instanceof SetupError)) throw e;
      return { code: e.code, what: e.message, why: e.why, fix: e.hint };
    },
  );

const record = (w: World) => {
  const { cloudflare, bucket } = w.state() as { cloudflare: { storage?: string; ownStorage?: true }; bucket?: { name: string } };
  return { storage: cloudflare.storage, own: cloudflare.ownStorage === true, bucket: bucket?.name };
};
const write = (w: World, state: Record<string, unknown>) => w.fs.writeSync(STATE, JSON.stringify(state), 0o600);

/** What the deployed hub has, by its configuration. */
const has = (w: World, name = w.hub) => {
  const { vars, r2_buckets, durable_objects, migrations } = w.worker(name).config as {
    vars: Record<string, string>;
    r2_buckets?: { binding: string; bucket_name: string }[];
    durable_objects: { bindings: { name: string }[] };
    migrations: { tag: string }[];
  };
  return {
    storage: vars.LUNAFOLD_STORAGE,
    bucket: r2_buckets?.[0]?.bucket_name ?? vars.S3_BUCKET,
    objects: durable_objects.bindings.map((b) => b.name),
    tags: migrations.map((m) => m.tag),
  };
};
const OWN = { storage: "do", bucket: undefined, objects: ["CONTROL", "BLOBS"], tags: ["v1", "v2"] };
const both = (bucket: string, storage = "r2") => ({ ...OWN, storage, bucket });
const onlyBucket = (w: World) => {
  expect(w.cf.buckets.size).toBe(1);
  return [...w.cf.buckets.keys()][0] as string;
};
const finds = (w: World) => w.router.findsFiles(w.hub);

/** The run ends at call number `at` to the account or at its upload: before Cloudflare hears it, or before setup hears the answer. */
const cutAt = (w: World, at: number, when: "before" | "after"): (() => void) => {
  const [api, wrangler] = [w.cf.api, w.cf.wrangler];
  let n = 0;
  const cut = <A extends unknown[], R>(call: (...args: A) => Promise<R>) => async (...args: A): Promise<R> => {
    const mine = n++ === at;
    if (mine && when === "before") throw new Error("cut");
    // An error is an answer too.
    if (mine) return call(...args).catch(() => undefined).then(() => Promise.reject(new Error("cut")));
    return call(...args);
  };
  w.cf.api = (token) =>
    Object.fromEntries(Object.entries(api.call(w.cf, token)).map(([name, call]) => [name, cut(call as (...a: unknown[]) => Promise<unknown>)])) as unknown as ReturnType<typeof api>;
  w.cf.wrangler = (o) => {
    const its = wrangler.call(w.cf, o);
    return { ...its, deploy: cut(its.deploy) };
  };
  return () => void Object.assign(w.cf, { api, wrangler });
};

/** One run that ends there. A killed run ends nothing itself, and the next one knows nothing of its folders. */
const cutRun = async (w: World, args: string[], at: number, when: "before" | "after"): Promise<void> => {
  const mend = cutAt(w, at, when);
  const ctx = await w.ctx(args);
  await expect(runInit(ctx), `${when} ${at}`).rejects.toThrow("cut");
  mend();
  if (when === "before") await ctx.exit?.run();
  for (const dir of liveTempDirs()) await dropTempDir(new FakeFs(), dir);
};

/** Somebody puts the version before "Add storage" back in Cloudflare's dashboard. */
const rollBack = (w: World, config: Record<string, unknown>) => void (w.worker().config = structuredClone(config));

afterEach(async () => {
  for (const dir of liveTempDirs()) await dropTempDir(new FakeFs(), dir);
});

describe("a new hub", () => {
  const silent = cfError(503, "0", "busy", true);
  const mayNot = cfError(403, "10000", "Authentication error");
  it.each<[string, string, (w: World) => void]>([
    ["on", "free", () => undefined],
    ["on", "paid", () => undefined],
    ["off", "free", (w: World) => void (w.cf.notEntitled = NEVER)],
    ["off", "paid", (w: World) => void (w.cf.notEntitled = NEVER)],
    ["not answering", "free", (w: World) => void w.cf.refuse("listBuckets", silent, 99)],
    ["not answering", "paid", (w: World) => void w.cf.refuse("listBuckets", silent, 99)],
    ["not to be asked any more", "free", (w: World) => void w.cf.refuse("listBuckets", cfError(400, "7003", "no route"), 99)],
    ["not for this sign-in", "free", (w: World) => void w.cf.refuse("listBuckets", mayNot, 99)],
    ["not for this token", "paid", (w: World) => ((w.env.CLOUDFLARE_API_TOKEN = "cfut_scoped_for_tests"), void w.cf.refuse("listBuckets", mayNot, 99))],
  ])("R2 %s, plan %s: no question, no page, no word about a card, and the next run changes nothing", async (r2, plan, setUp) => {
    const w = computer(setUp);
    await w.init(["--plan", plan]);
    if (r2 === "on") {
      const bucket = onlyBucket(w);
      expect(has(w)).toEqual({ storage: "r2", bucket, objects: ["CONTROL"], tags: ["v1"] });
      expect(record(w)).toEqual({ storage: "r2", own: false, bucket });
    } else {
      expect(has(w)).toEqual(OWN);
      expect(record(w)).toEqual({ storage: "do", own: true, bucket: undefined });
      expect(w.cf.buckets.size).toBe(0);
      expect(w.cf.calls.filter((c) => /Bucket |Domain/.test(c))).toEqual([]);
    }
    expect(w.browserOpened).toEqual(w.env.CLOUDFLARE_API_TOKEN === undefined ? [LINK] : []);
    expect(w.prompt.asked.filter((q) => /storage|R2|bucket|bill|card|pay/i.test(q))).toEqual([]);
    expect(w.out.filter((l) => /storage|R2|bucket|\bcard|payment/i.test(l))).toEqual([]);
    expect(finds(w)).toBe(true);

    // Also when R2 is on by then.
    w.cf.notEntitled = 0;
    const { deploys } = w.worker();
    const [holds, was] = [w.cf.holds(), record(w)];
    await w.init();
    expect([w.worker().deploys, w.cf.holds(), record(w)]).toEqual([deploys, holds, was]);
  });

  it("asks the same questions whatever R2 says", async () => {
    const [on, off] = [computer(), computer((w) => (w.cf.notEntitled = NEVER))];
    await on.init();
    await off.init();
    expect(off.prompt.asked).toEqual(on.prompt.asked);
  });

  it("R2 that looks on and then says no: its own storage, without a form", async () => {
    for (const no of [mayNot, cfError(403, "10042", "Please enable R2")]) {
      for (const call of ["getBucket", "createBucket"]) {
        const w = computer((x) => void x.cf.refuse(call, no, 99));
        await w.init();
        expect([has(w), record(w), w.cf.buckets.size, finds(w)], call).toEqual([OWN, { storage: "do", own: true, bucket: undefined }, 0, true]);
        expect([w.browserOpened, w.out.filter((l) => /storage|R2|bucket|\bcard/i.test(l))], call).toEqual([[LINK], []]);
      }
    }
  });

  it("a token that is not valid any more stops setup, with nothing made", async () => {
    const w = computer((x) => (x.env.CLOUDFLARE_API_TOKEN = "cfut_scoped_for_tests"));
    w.cf.refuse("listBuckets", cfError(401, "10000", "Authentication error"), 99);
    const before = w.cf.holds();
    expect(await stopOf(w.init())).toMatchObject({ what: "Cloudflare did not accept CLOUDFLARE_API_TOKEN." });
    expect(w.cf.holds()).toEqual(before);
    expect(record(w)).toEqual({ storage: undefined, own: false, bucket: undefined });
  });

  it("--storage do keeps the files in the hub where R2 is on too", async () => {
    const w = computer();
    await w.init(["--storage", "do"]);
    expect([has(w), w.cf.buckets.size]).toEqual([OWN, 0]);
  });

  it("goes on with the bucket of an older setup that was cut before its hub was made, and without one where R2 is off now", async () => {
    for (const on of [true, false]) {
      const w = computer((x) => (x.cf.failDeploys = 2));
      await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
      const { cloudflare, bucket, ...rest } = w.state() as { cloudflare: object; bucket: { name: string } };
      write(w, { ...rest, bucket, cloudflare: { ...cloudflare, storage: "r2" } });
      if (!on) w.cf.notEntitled = NEVER;
      await w.init();
      expect(has(w)).toEqual(on ? { storage: "r2", bucket: bucket.name, objects: ["CONTROL"], tags: ["v1"] } : OWN);
      expect(record(w).bucket).toBe(on ? bucket.name : undefined);
      expect(onlyBucket(w)).toBe(bucket.name);
      expect(finds(w)).toBe(true);
    }
  });
});

describe("a hub that keeps its files itself", () => {
  it("is made once when its run is cut at any call to the account, also right after its upload", async () => {
    const off = () => computer((x) => (x.cf.notEntitled = NEVER));
    const whole = off();
    await whole.init();
    const calls = whole.cf.calls.length + 1; // and the upload
    let known = 0;
    for (let at = 0; at < calls; at++) {
      for (const when of ["before", "after"] as const) {
        const w = off();
        await cutRun(w, [], at, when);
        const uploaded = [...w.cf.workers.keys()];
        known += uploaded.length;
        await w.init();
        const where = `${when} ${at}`;
        expect([w.cf.workers.size, w.cf.buckets.size, w.deployment()?.bootstraps.length, has(w), finds(w)], where).toEqual([1, 0, 1, OWN, true]);
        expect([w.hub], where).toEqual(uploaded.length > 0 ? uploaded : [w.hub]);
      }
    }
    expect(known).toBe(1);
  });

  it.each([[[]], [["--worker-name", "notes"]]])("that another computer made since is not taken for the one of a run that was cut (%j)", async (args) => {
    const a = computer((x) => (x.cf.notEntitled = NEVER));
    a.cf.failDeploys = 2;
    await expect(a.init(args)).rejects.toMatchObject({ code: "wrangler_failed" });
    const b = another(a);
    await b.init(args);
    const before = a.cf.holds();
    // A run that says how a new hub is to be stops. A plain one joins the hub that is there, and makes nothing.
    for (const again of [["--plan", "free"], args].filter((x) => x.length > 0)) expect(await stopOf(back(a).init(again))).toMatchObject({ code: "hub_exists" });
    expect(a.cf.holds()).toEqual(before);
    if (args.length === 0) await back(a).init();
    expect(a.state().joined !== undefined).toBe(args.length === 0);
    expect([a.cf.workers.size, a.cf.buckets.size]).toEqual([1, 0]);
    expect(b.deployment()?.bootstraps).toHaveLength(1);
  });

  // A chosen name proves nothing, so the same command cannot go on by itself.
  it("a run with --worker-name that was cut right after its upload: --recover finishes it as the first setup it is", async () => {
    const w = computer((x) => Object.assign(x.cf, { notEntitled: NEVER, cutDeploys: 2 }));
    await expect(w.init(["--worker-name", "notes"])).rejects.toMatchObject({ code: "wrangler_failed" });
    expect([...w.cf.workers.keys()]).toEqual(["notes"]);
    expect(await stopOf(w.init(["--worker-name", "notes"]))).toMatchObject({ code: "hub_exists" });
    await w.init(["--recover"]);
    expect([w.hub, has(w), record(w), finds(w)]).toEqual(["notes", OWN, { storage: "do", own: true, bucket: undefined }, true]);
    expect([w.deployment()?.bootstraps.length, w.deployment()?.list?.size, w.keychain.get("device-token")]).toEqual([1, 1, w.liveToken("laptop")]);
    const { deploys } = w.worker();
    await w.init();
    expect(w.worker().deploys).toBe(deploys);
  });

  it("stays as it is when another computer takes it over, and in the runs after that", async () => {
    const w = await ownHub();
    const w2 = another(w);
    await w2.init(["--recover"]);
    expect([has(w2), record(w2), w.worker().deploys]).toEqual([OWN, { storage: "do", own: true, bucket: undefined }, 2]);
    await w2.init();
    expect([has(w2), w.worker().deploys, w.cf.buckets.size, finds(w2)]).toEqual([OWN, 2, 0, true]);
    expect(w2.browserOpened.filter((u) => u.includes("/r2/"))).toEqual([]);
  });

  it("also when the one that takes it over goes on from a cut run of its own with a bucket", async () => {
    const a = computer((x) => (x.cf.failDeploys = 2));
    await expect(a.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    const b = another(a);
    b.cf.notEntitled = NEVER;
    await b.init();
    await back(a).init(["--recover"]);
    expect([a.hub, has(a), record(a), finds(a)]).toEqual([b.hub, OWN, { storage: "do", own: true, bucket: undefined }, true]);
  });

  it("a takeover does not go by what the hub says: its code can be somebody else's", async () => {
    const w = await ownHub();
    const w2 = another(w);
    await w2.init(["--recover"]);
    // It names a bucket that nobody knows, which would hold up the takeover.
    const client = w.router.client.bind(w.router);
    w.router.client = (url) => ({ ...client(url), status: async (token) => ({ ...(await client(url).status(token)), storage: { kind: "r2", usedBytes: 0 } }) });
    await w2.init(["--recover"]);
    expect([has(w2), w.cf.buckets.size]).toEqual([OWN, 0]);
  });

  it("and after this computer lost its record", async () => {
    const w = await ownHub();
    w.fs.files.delete(STATE);
    expect(await stopOf(w.init(["--plan", "free"]))).toMatchObject({ code: "hub_exists" });
    await w.init(["--recover"]);
    expect([has(w), w.cf.buckets.size, finds(w)]).toEqual([OWN, 0, true]);
  });

  it("goes by the hub's word when Cloudflare does not tell, and stops when nobody does", async () => {
    const w = await ownHub();
    w.cf.silent.add(w.hub);
    w.publish("1.2.4"); // a run that uploads
    await w.init();
    expect([record(w), w.worker().deploys, finds(w)]).toEqual([{ storage: "do", own: true, bucket: undefined }, 2, true]);
    const before = w.cf.holds();
    w.router.tellsStorage = false;
    w.publish("1.2.5");
    expect(await stopOf(w.init())).toEqual({
      code: "bucket_unknown",
      what: "Cloudflare did not say which storage your hub uses.",
      why: "with another one the hub would not find your files.",
      fix: "run the same command again.",
    });
    expect(w.cf.holds()).toEqual(before);
  });
});

describe("a hub that has a bucket", () => {
  it.each([
    ["r2", () => bucketHub()],
    ["s3", () => bucketHub(S3)],
    ["r2 beside its own storage", bothHub],
  ] as const)("refuses `--storage do` and the other kind before anything is deployed: %s", async (_name, make) => {
    const w = await make();
    const before = w.cf.holds();
    const deploys = w.cf.deployCalls.length;
    const was = record(w);
    expect(await stopOf(w.init(["--storage", "do"]))).toEqual({
      code: "storage_stays",
      what: "Your hub keeps its files in R2, and they cannot go back into the hub.",
      why: undefined,
      fix: "leave --storage out.",
    });
    expect(await stopOf(w.init(has(w).storage === "s3" ? R2 : S3))).toMatchObject({ code: "storage_stays" });
    // A recovery does not get around it.
    expect(await stopOf(w.init(["--recover", "--storage", "do"]))).toMatchObject({ code: "storage_stays" });
    expect([w.cf.holds(), w.cf.deployCalls.length, record(w)]).toEqual([before, deploys, was]);
  });

  it("keeps the record of an older setup, uploads nothing for it, and asks nothing", async () => {
    for (const args of [R2, S3]) {
      const w = await bucketHub(args);
      expect(Object.keys(w.state().cloudflare as object)).not.toContain("ownStorage");
      const asked = w.prompt.asked.length;
      await w.init();
      expect([w.worker().deploys, w.cf.buckets.size, w.cf.logins]).toEqual([1, 1, 1]);
      // An update uploads it with the same storage.
      w.publish("1.2.4");
      const kept = has(w);
      await w.init();
      expect([w.worker().deploys, w.cf.buckets.size, has(w), finds(w)]).toEqual([2, 1, kept, true]);
      expect(w.prompt.asked.slice(asked).filter((q) => /storage|R2|Access Key/i.test(q))).toEqual([]);
    }
  });

  it("a recovery that was cut goes on with what it had found, also when Cloudflare is silent by then", async () => {
    const w = await bothHub();
    const w2 = another(w);
    w.cf.failDeploys = 2;
    await expect(w2.init(["--recover"])).rejects.toMatchObject({ code: "wrangler_failed" });
    const bucket = onlyBucket(w2);
    w.cf.tellsBucket = false;
    await w2.init(["--recover"]);
    expect([has(w2), finds(w2)]).toEqual([both(bucket), true]);
  });

  it("needs R2: where it was turned off since, its form opens in an update too", async () => {
    const w = await bucketHub();
    w.cf.notEntitled = 2;
    w.publish("1.2.4");
    const pages = w.browserOpened.length;
    await w.init();
    expect(w.browserOpened.slice(pages)).toEqual([LINK, R2_PAGE]);
    expect([w.worker().deploys, w.cf.buckets.size]).toEqual([2, 1]);
  });
});

describe("Add storage", () => {
  it("R2 is on: no form; the bucket is made and private, and the hub has both", async () => {
    const w = await ownHub();
    const [name, url] = [w.hub, w.hubUrl];
    const from = w.out.length;
    const pages = w.browserOpened.length;
    const seen: unknown[] = [];
    const { calls } = w.cf;
    const push = calls.push.bind(calls);
    calls.push = (...c) => {
      // The record has the bucket's name before the bucket is there, and says `do` until the deploy worked.
      if (/^(createBucket|getManagedDomain)/.test(c[0] ?? "")) seen.push([c[0]?.split(" ")[1], record(w)]);
      return push(...c);
    };
    await w.init(R2);
    const bucket = onlyBucket(w);
    expect(seen).toEqual(Array(2).fill([bucket, { storage: "do", own: true, bucket }]));
    expect([w.hub, w.hubUrl, has(w), record(w)]).toEqual([name, url, both(bucket), { storage: "r2", own: true, bucket }]);
    expect(finds(w)).toBe(true);
    expect(w.browserOpened.slice(pages)).toEqual([LINK]);
    const lines = w.out.slice(from).filter((l) => /storage|R2/i.test(l));
    expect(lines).toEqual([ADDED]);
    // The next runs change nothing; the same command says it again.
    const { deploys } = w.worker();
    for (const args of [[], R2]) {
      await w.init(args);
      expect([w.worker().deploys, has(w), w.cf.buckets.size]).toEqual([deploys, both(bucket), 1]);
    }
    expect(w.out.filter((l) => l === ADDED)).toHaveLength(2);
  });

  it("R2 is off: one line says what comes, the form opens once, and setup goes on by itself", async () => {
    const w = await ownHub();
    w.cf.notEntitled = 3;
    const from = w.out.length;
    const pages = w.browserOpened.length;
    const began = w.t;
    await w.init(R2);
    const lines = w.out.slice(from).filter((l) => /storage|R2/i.test(l));
    expect(lines).toEqual([
      "Cloudflare's form opens: R2 is free up to 10 GB, then Cloudflare bills it.",
      ".. Waiting for R2 to be on. Page\u00a0closed?\u00a0Press\u00a0Enter",
      "ok R2 is on.",
      ADDED,
    ]);
    expect(w.browserOpened.slice(pages)).toEqual([LINK, R2_PAGE]);
    expect(w.t - began).toBeGreaterThanOrEqual(3 * DEFAULTS.setupR2PollMs);
    expect([has(w), finds(w)]).toEqual([both(onlyBucket(w)), true]);
    expect(w.prompt.asked.filter((q) => /storage|R2/i.test(q))).toEqual([]);
  });

  it("a form that is closed changes nothing, and the same command goes on later with the same bucket", async () => {
    const w = await ownHub();
    const { deploys } = w.worker();
    const before = w.cf.holds();
    w.cf.notEntitled = NEVER;
    expect(await stopOf(w.init(R2))).toEqual({
      code: "r2_off",
      what: "R2 is still off.",
      why: undefined,
      fix: "turn it on in that form, then run the same command again.",
    });
    expect(w.cf.holds()).toEqual(before);
    const { bucket } = record(w);
    // An ordinary run in between opens nothing and leaves the hub as it is.
    const pages = w.browserOpened.length;
    await w.init();
    expect([w.cf.holds(), w.worker().deploys, w.browserOpened.slice(pages)]).toEqual([before, deploys, []]);
    expect(record(w)).toEqual({ storage: "do", own: true, bucket });
    w.cf.notEntitled = 0;
    await w.init(R2);
    expect([onlyBucket(w), has(w), finds(w)]).toEqual([bucket, both(bucket as string), true]);
  });

  it("a deploy that fails leaves the hub and the record as they were", async () => {
    const w = await ownHub();
    const config = structuredClone(w.worker().config);
    w.cf.failDeploys = 2;
    await expect(w.init(R2)).rejects.toMatchObject({ code: "wrangler_failed" });
    const bucket = onlyBucket(w);
    expect([w.worker().config, record(w)]).toEqual([config, { storage: "do", own: true, bucket }]);
    expect(w.out).not.toContain(ADDED);
    await w.init();
    expect([w.worker().deploys, w.worker().config, finds(w)]).toEqual([1, config, true]);
    await w.init(R2);
    expect([onlyBucket(w), has(w), finds(w)]).toEqual([bucket, both(bucket), true]);
  });

  it("s3 works the same, asks for its keys once, and never again after a cut", async () => {
    const w = await ownHub();
    await w.init(S3);
    const bucket = onlyBucket(w);
    expect([has(w), record(w), finds(w)]).toEqual([both(bucket, "s3"), { storage: "s3", own: true, bucket }, true]);
    expect(Object.keys(w.worker().secrets)).toEqual(expect.arrayContaining(["S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY"]));
    // The hub was uploaded, and the record does not say so.
    const state = w.state() as { cloudflare: object; router: { s3SecretsSetAt?: number } };
    delete state.router.s3SecretsSetAt;
    write(w, { ...state, cloudflare: { ...state.cloudflare, storage: "do" } });
    const asked = w.prompt.asked.length;
    await w.init(S3);
    expect(w.prompt.asked.slice(asked).filter((q) => /Access Key/.test(q))).toEqual([]);
    expect([has(w), record(w), w.cf.buckets.size]).toEqual([both(bucket, "s3"), { storage: "s3", own: true, bucket }, 1]);
  });

  it("does not begin before the hub itself has said where its files are", async () => {
    const w = await ownHub();
    const before = w.cf.holds();
    w.router.tellsStorage = false;
    w.publish("1.2.4"); // the hub is of the version before
    const why = "setup adds storage only when it knows that.";
    expect(await stopOf(w.init(R2))).toEqual({
      code: "storage_unknown",
      what: "Your hub did not say where its files are now.",
      why,
      fix: "run `npx lunafold init` first, then `npx lunafold init --storage r2`",
    });
    expect(await stopOf(another(w).init(["--recover", ...R2]))).toMatchObject({
      code: "storage_unknown",
      fix: "leave --storage out. Once the hub is back, run `npx lunafold init --storage r2`",
    });
    expect(w.cf.holds()).toEqual(before);
    // One of this version says it to every computer that is signed in: an ordinary run would not help this one.
    await back(w).init();
    const updated = w.cf.holds();
    expect(await stopOf(w.init(R2))).toEqual({
      code: "storage_unknown",
      what: "Your hub did not answer this computer.",
      why,
      fix: "try again in a few minutes. Did another computer take the hub over? Then run it there.",
    });
    expect(w.cf.holds()).toEqual(updated);
  });

  it("is a stop on a computer that only joined the hub: it has nothing of the account", async () => {
    const w = await ownHub();
    write(w, { ...w.state(), joined: { plan: "free", place: null } });
    const before = w.cf.holds();
    expect(await stopOf(w.init(R2))).toEqual({
      code: "hub_elsewhere",
      what: "This computer joined its hub, so it does not change what is in the Cloudflare account.",
      why: undefined,
      fix: "run it on the computer that made the hub.",
    });
    expect([w.cf.holds(), w.cf.logins]).toEqual([before, 1]);
  });

  it("nor over a hub of a later version that keeps its files where this one does not know", async () => {
    const w = await ownHub();
    const before = w.cf.holds();
    const client = w.router.client.bind(w.router);
    w.router.client = (url) => ({ ...client(url), status: async () => ({ storage: { kind: "d1", usedBytes: 0 } }) as never });
    expect(await stopOf(w.init(R2))).toMatchObject({ code: "storage_unknown" });
    expect(w.cf.holds()).toEqual(before);
  });

  it("while Cloudflare does not tell, the runs right after it keep the bucket, also before the hub moves its first file", async () => {
    for (const again of [[], R2]) {
      const w = await ownHub();
      w.router.moves = false;
      await w.init(R2);
      const bucket = onlyBucket(w);
      w.cf.silent.add(w.hub);
      for (let run = 0; run < 2; run++) {
        await w.init(again);
        expect([has(w), onlyBucket(w), record(w)], `${again}`).toEqual([both(bucket), bucket, { storage: "r2", own: true, bucket }]);
      }
      w.router.moves = true;
      expect(finds(w)).toBe(true);
    }
  });

  it("cut at any call to the account and run again, also with an ordinary run in between: one bucket, and the hub finds its files", async () => {
    const whole = await ownHub();
    let calls = whole.cf.calls.length;
    await whole.init(R2);
    calls = whole.cf.calls.length - calls + 1; // and the upload
    expect(whole.cf.calls.map((c) => c.split(" ")[0])).toEqual(expect.arrayContaining(["workerStorage", "getBucket", "createBucket", "listBucketCustomDomains"]));
    const left = new Set<string>();
    for (let at = 0; at < calls; at++) {
      for (const when of ["before", "after"] as const) {
        for (const between of [false, true]) {
          const w = await ownHub();
          const name = w.hub;
          const where = `${when} ${at} ${between}`;
          await cutRun(w, R2, at, when);
          const cut = has(w);
          left.add(`${cut.storage}, ${w.cf.buckets.size} bucket, the record says ${record(w).storage}`);
          expect(finds(w), where).toBe(true);
          if (between) {
            await w.init();
            expect([has(w), finds(w)], where).toEqual([cut, true]);
          }
          await w.init(R2);
          const bucket = onlyBucket(w);
          expect([w.hub, w.cf.workers.size, has(w), record(w), finds(w)], where).toEqual([name, 1, both(bucket), { storage: "r2", own: true, bucket }, true]);
          expect(w.out.at(w.out.lastIndexOf(ADDED)), where).toBe(ADDED);
          expect(w.deployment()?.bootstraps, where).toHaveLength(1);
        }
      }
    }
    // Every state that a cut can leave was there.
    expect([...left].sort()).toEqual([
      "do, 0 bucket, the record says do",
      "do, 1 bucket, the record says do",
      "r2, 1 bucket, the record says do",
    ]);
  });

  it("the older version of the hub put back in the dashboard: the next run gives it its bucket again", async () => {
    for (const silent of [false, true]) {
      for (const again of [[], R2, ["--recover"]]) {
        const w = await ownHub();
        const old = w.worker().config;
        await w.init(R2);
        expect(finds(w)).toBe(true);
        rollBack(w, old); // of the same version: the hub itself says that something is wrong
        expect(finds(w)).toBe(false);
        if (silent) w.cf.silent.add(w.hub);
        await w.init(again);
        expect([has(w), finds(w)], `${again} ${silent}`).toEqual([both(onlyBucket(w)), true]);
      }
    }
  });

  it("and when nobody knows that bucket any more it stops, with nothing changed", async () => {
    const w = await ownHub();
    const old = w.worker().config;
    await w.init(R2);
    expect(finds(w)).toBe(true);
    rollBack(w, old);
    const { bucket: _, cloudflare, ...rest } = w.state() as { bucket: object; cloudflare: object };
    write(w, { ...rest, cloudflare: { ...cloudflare, storage: "do" } });
    const before = w.cf.holds();
    for (const args of [[], R2]) {
      expect(await stopOf(w.init(args))).toEqual({
        code: "bucket_unknown",
        what: "Your hub's files are in R2, and the version of it that runs does not say where.",
        why: "with another one the hub would not find your files.",
        fix: "in Cloudflare, open your hub's Deployments and put back its newest version with the binding BUCKET. Then run the same command again.",
      });
    }
    expect(w.cf.holds()).toEqual(before);
  });
});

describe("two computers", () => {
  it("a first run that stopped does not put its bucket over the hub that another one made since", async () => {
    const a = computer((x) => (x.cf.failDeploys = 2));
    await expect(a.init()).rejects.toMatchObject({ code: "wrangler_failed" }); // its bucket is made, its hub is not
    const left = onlyBucket(a);
    const b = another(a);
    await b.init();
    const own = [...a.cf.buckets.keys()].find((name) => name !== left) as string;
    expect(has(b).bucket).toBe(own);
    expect(await stopOf(back(a).init(["--plan", "free"]))).toMatchObject({ code: "hub_exists" });
    expect(has(b).bucket).toBe(own);
    await another(a).init(["--recover"]);
    expect([has(b).bucket, finds(b)]).toEqual([own, true]);
  });

  it("both have the hub, and one adds storage: the other one takes that bucket, also where it had begun with one of its own", async () => {
    for (const begun of [false, true]) {
      const a = await ownHub();
      if (begun) {
        a.cf.failDeploys = 2;
        await expect(a.init(R2)).rejects.toMatchObject({ code: "wrangler_failed" });
      }
      const recordOfA = a.state();
      const b = another(a);
      await b.init(["--recover"]);
      await b.init(R2);
      const { bucket } = has(b);
      expect(bucket).toBeDefined();
      expect(back(a).state()).toEqual(recordOfA);
      // The takeover ended the token of the first computer.
      expect(a.keychain.get("device-token")).not.toBe(b.liveToken("laptop"));
      a.keychain.set("device-token", b.keychain.get("device-token") as string); // or it is signed in again
      a.publish("1.2.4");
      await a.init();
      expect([has(a), record(a), finds(a)]).toEqual([both(bucket as string), { storage: "r2", own: true, bucket }, true]);
    }
  });
});

describe("two computers that add storage in the same minutes", () => {
  it("the second one stops before its upload, and its next run takes the bucket of the first", async () => {
    const a = await ownHub();
    const b = another(a);
    await b.init(["--recover"]);
    back(a).keychain.set("device-token", b.keychain.get("device-token") as string); // both are signed in to it
    const { api } = a.cf;
    let first = true;
    a.cf.api = (token) => {
      const its = api.call(a.cf, token);
      const listBucketCustomDomains: typeof its.listBucketCustomDomains = async (...args) => {
        if (first) {
          first = false;
          a.cf.fs = b.fs;
          await b.init(R2);
          back(a);
        }
        return its.listBucketCustomDomains(...args);
      };
      return { ...its, listBucketCustomDomains };
    };
    expect(await stopOf(a.init(R2))).toMatchObject({ code: "hub_changed", fix: "run the same command again." });
    a.cf.api = api;
    const { bucket } = has(b);
    expect(finds(b)).toBe(true);
    await a.init(R2);
    expect([has(a), record(a), finds(a)]).toEqual([both(bucket as string), { storage: "r2", own: true, bucket }, true]);
  });
});

describe("a dry run", () => {
  const dry = async (w: World, args: string[] = []) => {
    const [files, before, opened] = [new Map(w.fs.files), w.cf.holds(), w.browserOpened.length];
    const [deploys, calls] = [w.cf.deployCalls.length, w.cf.calls.length];
    w.out.length = 0;
    await w.init(["--dry-run", ...args]);
    expect([w.fs.files, w.cf.holds(), w.browserOpened.length]).toEqual([files, before, opened]);
    expect([w.cf.deployCalls.length, w.cf.calls.length]).toEqual([deploys, calls]);
    expect(w.out).not.toContain(ADDED);
    return w.out.filter((l) => /R2|bucket/.test(l));
  };
  const ASKS = "[dry run] would ask Cloudflare whether R2 is on: then your hub keeps its files there, else in its own storage";
  const MAKES = expect.stringMatching(/^\[dry run\] would create R2 bucket lunafold-[a-z0-9]{6}$/);

  it("of a new hub says that it depends on R2, and with --storage r2 which bucket it would make", async () => {
    expect(await dry(computer())).toEqual([ASKS]);
    expect(await dry(computer(), R2)).toEqual([MAKES]);
    expect(await dry(computer(), ["--storage", "do"])).toEqual([]);
  });

  it("goes by the record where there is a hub", async () => {
    const own = await ownHub();
    expect(await dry(own)).toEqual([]);
    expect(await dry(own, ["--recover"])).toEqual([]);
    expect(await dry(own, R2)).toEqual([MAKES]);
    await own.init(R2);
    // Its bucket is there already.
    for (const args of [[], ["--recover"]]) expect(await dry(own, args)).toEqual([]);
    expect(await stopOf(own.init(["--dry-run", "--storage", "do"]))).toMatchObject({ code: "storage_stays" });
  });
});

describe("uninstall", () => {
  const LOSES = "  That deletes the files, conversations and history in it too, at once.";
  const cloud = async (w: World) => {
    w.out.length = 0;
    await w.uninstall();
    return w.output().split("\n").filter((l) => /wrangler delete|That deletes|→ R2 →/.test(l));
  };
  const hub = (w: World) => `  CLOUDFLARE_ACCOUNT_ID=${ACCOUNT_ID} npx wrangler delete --name ${w.hub}`;
  const bucketLine = (w: World) => `  Cloudflare dashboard → R2 → ${record(w).bucket} → empty it, then delete it`;

  it("says that a hub with its own storage takes the files with it, and names the bucket of one that has both", async () => {
    const own = await ownHub();
    expect(await cloud(own)).toEqual([hub(own), LOSES]);
    const two = await bothHub();
    expect(await cloud(two)).toEqual([hub(two), LOSES, bucketLine(two)]);
    const only = await bucketHub();
    expect(await cloud(only)).toEqual([hub(only), bucketLine(only)]);
  });

  it("names a bucket that was to be added only when it was made", async () => {
    const w = await ownHub();
    w.cf.notEntitled = NEVER;
    await expect(w.init(R2)).rejects.toMatchObject({ code: "r2_off" });
    expect(await cloud(w)).toEqual([hub(w), LOSES]);
    w.cf.notEntitled = 0;
    w.cf.failDeploys = 2;
    await w.init(); // the program is back
    await expect(w.init(R2)).rejects.toMatchObject({ code: "wrangler_failed" });
    expect(await cloud(w)).toEqual([hub(w), LOSES, bucketLine(w)]);
  });
});
