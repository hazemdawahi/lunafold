// What a hub in the wrong hands could do with .env values (contracts/values.md §10). It can read none of them, but it knows the
// public key of each computer and passes every copy on: it can seal a text of its own, or bring an old copy again and say that
// it is the newest. A value that the hub chose, such as another database, is as bad as a command.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { MyValuesCopy, MyValuesResponse, ValuesFileRef } from "../../contracts/ts/src/values.ts";
import { newSealKey, seal } from "../../router/web/src/lib/seal.ts";
import { deviceHello } from "../src/device-probe.ts";
import { git } from "../src/old-laptop.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { gate, has, hostileWorld, put, refused, SYNC_MS } from "./world.ts";

/** A copy without a signature: what a hub can make by itself (values.md §12.2 names what a machine with a list takes in its place). */
type Unsigned = Extract<MyValuesCopy, { sealed: unknown }>;

describe.skipIf(gate.binaries === null)("a hub that lies about .env values", () => {
  const world = hostileWorld({ idleExitS: 3600 });
  beforeAll(async () => {
    // The owner's honest yes: his second computer gets the values of every project.
    if (gate.binaries !== null) await world().s.phone.allowValues(null, world().twoId);
  });

  const envOn2 = (folder: string): string | null => {
    const file = join(world().two.spacePath, folder, ".env");
    return existsSync(file) ? readFileSync(file, "utf8") : null;
  };
  const project = async (folder: string): Promise<void> => {
    const { one, two } = world();
    put(one, `${folder}/README.md`, "a project\n");
    put(one, `${folder}/.gitignore`, ".env\n");
    git(one.home, join(one.spacePath, folder), "init", "--quiet", "--template=");
    await has(two, `${folder}/README.md`, "a project\n");
    await waitFor("its .git", () => (existsSync(join(two.spacePath, folder, ".git", "HEAD")) ? true : undefined), { timeoutMs: SYNC_MS });
  };
  const arrives = (folder: string, text: string): Promise<true> =>
    waitFor(`${folder}/.env on the second computer`, (seen) => {
      seen.value = envOn2(folder);
      return envOn2(folder)?.includes(text) ? true : undefined;
    }, { timeoutMs: 2 * SYNC_MS });

  /** The hub says that the second computer has a copy to fetch, and gives it this one. */
  const offers = (file: ValuesFileRef, copy: Unsigned) => {
    const { hub, twoId } = world();
    const offered = hub.json<MyValuesResponse>(twoId, /^GET \/v1\/values\/mine(\?|$)/, (mine) => {
      mine.files = [...mine.files.filter((f) => f.root !== file.root), { ...file, version: copy.version }];
      return true;
    });
    const fetched = hub.answers(twoId, /^GET \/v1\/values\/mine\/copy\?/, (a, path) => {
      if (path.searchParams.get("root") !== file.root) return false;
      a.status = 200;
      a.headers["content-type"] = "application/json";
      a.body = Buffer.from(JSON.stringify(copy));
      return true;
    });
    hub.deliver(twoId, { v: 1, type: "values.changed", ts: Date.now() });
    return { offered, fetched };
  };

  attack("the hub seals a value of its own", async () => {
    const { s, two, twoId, ns } = world();
    await project("sealed");
    const { sealKey } = (await s.phone.values()).computers!.find((c) => c.deviceId === twoId)!;
    const file = { spaceId: ns, root: "sealed", name: ".env" };
    const sealed = await seal(sealKey!, { kind: "env", deploymentId: s.boot.deploymentId, to: twoId, ...file, version: 1 }, Buffer.from("DATABASE_URL=of-the-hub\n"));
    const given = offers(file, { version: 1, sealed });
    await waitFor("the copy is fetched", () => (given.fetched.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
    await refused({ on: two, about: "sealed/.env", harm: () => (envOn2("sealed") === null ? null : `the computer has a value of the hub: ${envOn2("sealed")!.trim()}`) });
  });

  attack("an older .env value comes again as the newest one", async () => {
    const { hub, one, twoId, oneId, ns } = world();
    await project("older");
    // The hub keeps every copy that the first computer seals for the second one, and holds the first copy back.
    const copies: Unsigned[] = [];
    const listens = hub.asked<ValuesFileRef & { copies: (Unsigned & { to: string })[] }>(oneId, /^PUT \/v1\/values\/files$/, (body) => {
      if (body.root === "older") copies.push(...body.copies.filter((c) => c.to === twoId).map(({ version, sealed }) => ({ version, sealed })));
      return false;
    });
    const holds = hub.json<MyValuesResponse>(twoId, /^GET \/v1\/values\/mine(\?|$)/, (mine) => {
      const n = mine.files.length;
      mine.files = mine.files.filter((f) => f.root !== "older");
      return mine.files.length < n;
    });
    const sealed = (n: number): Promise<true> => waitFor(`copy ${n} at the hub`, () => (copies.length >= n ? true : undefined), { timeoutMs: 2 * SYNC_MS });
    put(one, "older/.env", "TOKEN=the-first-one\n", 0o600);
    await sealed(1);
    // An edit counts as a later one only when it is more than this later (values.md §4.4). A copy that nobody fetched is replaced.
    await sleep(DEFAULTS.valuesLookIntervalMs + 2_000);
    put(one, "older/.env", "TOKEN=the-second-one\n", 0o600);
    await sealed(2);
    listens.end();
    holds.end();
    hub.deliver(twoId, { v: 1, type: "values.changed", ts: Date.now() });
    await arrives("older", "the-second-one");
    const now = envOn2("older");
    // The version is a part of the seal, so the hub can only bring the old copy under its own number.
    const given = offers({ spaceId: ns, root: "older", name: ".env" }, copies[0]!);
    await waitFor("the offer is heard", () => (given.offered.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
    await sleep(5_000);
    expect(envOn2("older"), "the newer value stays").toBe(now);
  });

  attack("a machine of the hub without a yes asks for the .env values", async () => {
    const { s, hub, one, oneId } = world();
    // The hub needs nobody to make a device, and the key is its own.
    const { sealKey } = await newSealKey();
    const made = (await s.phone.bearer<{ device: { deviceId: string }; token: string }>(s.boot.admin.token, "POST", "/v1/devices", { kind: "laptop", name: "Stranger" })).body;
    const welcome = await deviceHello(s.router.url, made.token, s.certs.caPem, {
      role: "laptop", appVersion: "0.0.0", os: "darwin", arch: "arm64", pathMode: null, capabilities: ["values"], sealKey,
      paths: { home: "/Users/alice", spaces: { [s.spaceNs]: "/Users/alice/dev" }, tmpRoot: "/private/tmp/claude-501", claudeConfigDir: "/Users/alice/.claude", uid: 501 },
    });
    expect(welcome.type).toBe("welcome");
    expect((await s.phone.values()).computers!.find((c) => c.deviceId === made.device.deviceId)?.sealKey, "the hub lists its key").toBe(sealKey);
    const to: string[] = [];
    const files: string[] = [];
    hub.asked<ValuesFileRef & { copies: { to: string }[] }>(oneId, /^PUT \/v1\/values\/files$/, (body) => {
      files.push(body.root);
      to.push(...body.copies.map((c) => c.to));
      return false;
    });
    await project("stranger");
    put(one, "stranger/.env", "TOKEN=of-the-owner\n", 0o600);
    await arrives("stranger", "of-the-owner"); // the owner's own computer has it, so the first one did seal
    await sleep(5_000);
    expect(files).toContain("stranger");
    expect(to, "nothing is sealed for the machine of the hub").not.toContain(made.device.deviceId);
  });
});
