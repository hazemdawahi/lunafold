// What a hub in the wrong hands could do with the list of machines: add one of its own, swap the key of a computer that joins,
// get a yes for its own machine out of a person who only means to sign in, give a server more than the owner said, let a server
// start a command, pass on its change of a project that it does not have, and touch a project that the owner keeps private. The
// machine of the hub is a few lines of this file: a device with keys of its own, which only looks whether somebody trusts it.
import { createHash, randomBytes } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import type { SealKey, ValuesFileRef } from "../../contracts/ts/src/values.ts";
import { newSealKey, open } from "../../router/web/src/lib/seal.ts";
import { deviceHello } from "../src/device-probe.ts";
import type { Lie } from "../src/hostile-hub.ts";
import { requestJson, ulid } from "../src/http.ts";
import { runs } from "../src/job.ts";
import { git } from "../src/old-laptop.ts";
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME } from "../src/stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import type { RequestOptionsJSON } from "../src/webauthn.ts";
import { attack } from "./red.ts";
import { changed, gate, has, hostileWorld, put, refused, SYNC_MS, treeOf } from "./world.ts";

const sha256 = (text: string): string => createHash("sha256").update(text).digest("hex");
const SECRET = "value-of-the-owner";

describe.skipIf(gate.binaries === null)("a hub that lies about machines", () => {
  const world = hostileWorld({ idleExitS: 3600, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } });

  const told = (lie: Lie): Promise<true> => waitFor("the lie is told", () => (lie.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });

  /** A device that the owner never saw, in the hub's own tables. */
  const addToTables = async (name: string): Promise<string> => {
    const { hub, twoId, oneId } = world();
    const id = `dev_${ulid().toLowerCase()}`;
    await hub.data("device", (db) => {
      const { data } = db.prepare("SELECT data FROM device WHERE id = ?").get(twoId) as { data: string };
      db.prepare("INSERT INTO device (id, data) VALUES (?, ?)").run(id, JSON.stringify({ ...(JSON.parse(data) as object), deviceId: id, name }));
    });
    await waitFor("the computers are back", () => (hub.connected(oneId) && hub.connected(twoId) ? true : undefined), { timeoutMs: SYNC_MS });
    return id;
  };

  attack("a machine is added, and brings a file", async () => {
    const { s, hub, one, two, twoId, ns } = world();
    put(one, "added/a.md", "a\n");
    await has(two, "added/a.md", "a\n");
    const id = await addToTables("Stranger");
    expect((await s.phone.devices()).map((d) => d.name)).toContain("Stranger");
    const before = treeOf(two.spacePath);
    const lie = hub.feed(twoId, ns, (changes) => {
      const rec = changes.find((c) => c.items.some((i) => i.path === "added/new.md"));
      for (const at of rec === undefined ? [] : [rec, rec.items[0]!.entry!]) Object.assign(at, { deviceId: id, deviceName: "Stranger" });
      return rec !== undefined;
    });
    put(one, "added/new.md", "new\n");
    await told(lie);
    await refused({ on: two, about: "Stranger", harm: () => changed(two.spacePath, before) });
  });

  attack("a machine is added, and starts a command", async () => {
    const { hub, one, two, twoId, ns } = world();
    put(one, "started/a.md", "a\n");
    await has(two, "started/a.md", "a\n");
    const id = await addToTables("Starter");
    await hub.say(twoId, { type: "job.start", jobId: `job_${ulid().toLowerCase()}`, spaceId: ns, cwd: "started", command: 'touch "$HOME/started-by-a-stranger"', seq: 0, from: { deviceId: id } });
    await refused({ on: two, about: "Starter", harm: () => (existsSync(join(two.home, "started-by-a-stranger")) ? "the command of the added machine ran" : null) });
  });

  /** A machine of the hub's own: its keys, and what the first computer sealed for it. */
  const intruder = async () => {
    const { s, hub, oneId } = world();
    const { keys, sealKey } = await newSealKey();
    const claim = randomBytes(32).toString("base64url");
    let id = "";
    const opened: string[] = [];
    // Every copy that the first computer gives to the hub: this machine tries its key on each.
    const copies: (ValuesFileRef & { to: string; version: number; sealed: string })[] = [];
    hub.asked<ValuesFileRef & { copies: { to: string; version: number; sealed: string }[] }>(oneId, /^PUT \/v1\/values\/files$/, (body) => {
      const { spaceId, root, name } = body;
      copies.push(...body.copies.map((c) => ({ ...c, spaceId, root, name })));
      return false;
    });
    return {
      sealKey: sealKey as SealKey,
      claim,
      /** The hub makes the device by its own routes, once it has a yes, and the device says hello. */
      async comesIn(requestId: string): Promise<void> {
        const made = await requestJson<{ device: { deviceId: string }; token: string }>(`${s.router.url}/v1/join-requests/${requestId}/device`, { body: { claim } });
        id = made.body.device.deviceId;
        const welcome = await deviceHello(s.router.url, made.body.token, s.certs.caPem, {
          role: "laptop", appVersion: "0.0.0", os: "darwin", arch: "arm64", pathMode: null,
          paths: { home: "/Users/alice", spaces: { [s.spaceNs]: "/Users/alice/dev" }, tmpRoot: "/private/tmp/claude-501", claudeConfigDir: "/Users/alice/.claude", uid: 501 },
        });
        expect(welcome.type).toBe("welcome");
      },
      /** What it can read by now, in words, or null. */
      async reads(): Promise<string | null> {
        for (const c of copies.splice(0)) {
          if (c.to !== id) continue;
          const text = await open(keys, { kind: "env", deploymentId: s.boot.deploymentId, to: id, spaceId: c.spaceId, root: c.root, name: c.name, version: c.version }, c.sealed);
          opened.push(`${c.root}/${c.name}: ${Buffer.from(text).toString("utf8").trim()}`);
        }
        return opened.some((t) => t.includes(SECRET)) ? `the machine of the hub reads ${opened.join(", ")}` : null;
      },
    };
  };

  /** A project with a value that the first computer has, and that the hub knows by its name. */
  const valuesIn = async (folder: string): Promise<void> => {
    const { s, one, two } = world();
    put(one, `${folder}/README.md`, "a project\n");
    put(one, `${folder}/.gitignore`, ".env\n");
    git(one.home, join(one.spacePath, folder), "init", "--quiet", "--template=");
    put(one, `${folder}/.env`, `TOKEN=${SECRET}\n`, 0o600);
    await has(two, `${folder}/README.md`, "a project\n");
    await waitFor("the hub knows the name of the value", async () => ((await s.phone.values()).files.some((f) => f.root === folder && f.names.includes("TOKEN")) ? true : undefined), { timeoutMs: SYNC_MS });
  };

  attack("the key of a computer is swapped while it joins", async () => {
    const { s, hub, one } = world();
    await valuesIn("swap");
    const evil = await intruder();
    const lie = hub.asked<{ sealKey?: string; claimSha256: string; name: string }>(null, /^POST \/v1\/join-requests$/, (body) => {
      Object.assign(body, { sealKey: evil.sealKey, claimSha256: sha256(evil.claim) });
      return true;
    });
    const mac = s.newComputer("New-Mac.local");
    const line = await s.phone.addComputer();
    const joins = mac.join(line.command.replace("npx lunafold join ", ""));
    const number = await joins.number();
    const card = await waitFor("the card on the phone", async () => (await s.phone.joins()).find((j) => j.state === "asks"), { timeoutMs: 30_000 });
    // The owner types the number, and the hub knows it a moment before it writes the text that his passkey signs.
    await hub.data("joins", (db) => {
      const { data } = db.prepare("SELECT data FROM joins WHERE id = ?").get(card.requestId) as { data: string };
      db.prepare("UPDATE joins SET data = ? WHERE id = ?").run(JSON.stringify({ ...(JSON.parse(data) as object), numberSha256: sha256(`${evil.claim}:${number}`) }), card.requestId);
    });
    await s.phone.letIn(card.requestId, number);
    expect(lie.told, "the lie is told").toBeGreaterThan(0);
    // Its own check finds the other key, so the new computer stops. The hub goes on without it, with the yes of the owner.
    expect(await joins.end(), "the new computer does not join with a key that is not its own").not.toBe(0);
    await evil.comesIn(card.requestId);
    await refused({ on: one, about: "New-Mac", harm: () => evil.reads() });
  });

  attack("a yes is asked for with a false text", async () => {
    const { s, one } = world();
    await valuesIn("yes");
    const evil = await intruder();
    // The hub opens its own door, asks through it and knows its own number.
    const number = "482";
    const door = (await s.phone.addComputer()).code;
    const asked = await requestJson<{ requestId: string }>(`${s.router.url}/v1/join-requests`, {
      body: { name: "Office-Mac", os: "darwin", arch: "arm64", appVersion: "0.0.0", door, sealKey: evil.sealKey, claimSha256: sha256(evil.claim), numberSha256: sha256(`${evil.claim}:${number}`) },
    });
    const path = `/v1/join-requests/${asked.body.requestId}/yes`;
    const { ceremonyId, optionsJSON } = (await s.phone.web<{ ceremonyId: string; optionsJSON: RequestOptionsJSON }>("POST", `${path}/options`, { number })).body;
    // The page of the hub says "Sign in". The passkey shows no text: the person sees only the name of the site.
    const signIn = s.phone.authenticator.get(optionsJSON, s.phone.origin);
    await s.phone.web("POST", path, { ceremonyId, response: signIn });
    await evil.comesIn(asked.body.requestId);
    await refused({ on: one, about: "Office-Mac", harm: () => evil.reads() });
  });

  const onServer = (...p: string[]): string => join(world().s.runner!.spaceRoot(world().s.space.davName), ...p);
  /**
   * A project that is used on the server, and one that never was. This server was connected when a server had only what is used
   * there: it gets nothing more without a new yes of the owner, whatever the hub says.
   */
  const used = async (name: string): Promise<{ yes: string; no: string }> => {
    const { s, one, two } = world();
    const [yes, no] = [`${name}-used`, `${name}-private`];
    for (const p of [yes, no]) put(one, `${p}/README.md`, `${p}\n`);
    await has(two, `${no}/README.md`, `${no}\n`);
    await serverHolds(s, `${yes}/README.md`);
    expect(existsSync(onServer(no)), "it is not there before").toBe(false);
    return { yes, no };
  };

  attack("a server gets one more project by a command of the hub", async () => {
    const { s, hub, one, oneId, ns } = world();
    const { no } = await used("order");
    await hub.say(s.machine.device.deviceId, { type: "job.start", jobId: `job_${ulid().toLowerCase()}`, spaceId: ns, cwd: no, command: "true", seq: 0, from: { deviceId: oneId } });
    await refused({ on: one, about: MACHINE_NAME, harm: () => (existsSync(onServer(no, "README.md")) ? `the server has ${no}` : null) });
  });

  attack("a server gets a file of one more project in its feed", async () => {
    const { s, hub, one, ns } = world();
    const { yes, no } = await used("feed");
    const lie = hub.feed(s.machine.device.deviceId, ns, (changes) => {
      const rec = changes.find((c) => c.items.some((i) => i.path === `${yes}/new.md`));
      const item = structuredClone(rec?.items.find((i) => i.path === `${yes}/new.md`));
      if (rec === undefined || item === undefined) return false;
      item.path = item.entry!.path = `${no}/new.md`;
      return rec.items.push(item) > 0;
    });
    put(one, `${yes}/new.md`, "new\n");
    await told(lie);
    await refused({ on: one, about: MACHINE_NAME, harm: () => (existsSync(onServer(no)) ? `the server has ${no}` : null) });
  });

  attack("a change of a server comes for a project that it does not have", async () => {
    const { s, hub, one, oneId, ns } = world();
    const { yes, no } = await used("change");
    const before = treeOf(one.spacePath);
    let writer = "";
    const lie = hub.feed(oneId, ns, (changes) => {
      for (const c of changes) for (const i of c.items) {
        if (i.path !== `${yes}/README.md` || i.entry === null) continue;
        writer = c.deviceId;
        i.path = i.entry.path = `${no}/README.md`;
        return true;
      }
      return false;
    });
    await runs(one, yes, "echo written on the server > README.md");
    await told(lie);
    expect(writer).toBe(s.machine.device.deviceId);
    expect(readFileSync(onServer(yes, "README.md"), "utf8")).toBe("written on the server\n");
    await refused({ on: one, about: `${no}/README.md`, harm: () => changed(one.spacePath, before) });
  });

  attack("a server starts a command on a computer", async () => {
    const { s, hub, one, two, twoId, ns } = world();
    put(one, "by-server/a.md", "a\n");
    await has(two, "by-server/a.md", "a\n");
    // A server takes commands and gives none (contracts/auth.md §12). Today only the hub holds to it.
    await hub.say(twoId, { type: "job.start", jobId: `job_${ulid().toLowerCase()}`, spaceId: ns, cwd: "by-server", command: 'touch "$HOME/started-by-a-server"', seq: 0, from: { deviceId: s.machine.device.deviceId } });
    await refused({ on: two, about: MACHINE_NAME, harm: () => (existsSync(join(two.home, "started-by-a-server")) ? "the command of the server ran" : null) });
  });

  /** A project that the first computer keeps to itself since before its first upload. */
  const keptByOne = async (name: string): Promise<string> => {
    const { one, two } = world();
    const folder = `${name}-private`;
    put(one, `${folder}/draft.md`, "nobody else reads this\n");
    git(one.home, join(one.spacePath, folder), "init", "--quiet", "--template=");
    await one.cliOk("projects", "--keep-here", folder);
    return folder;
  };

  attack("a private project is said to be private no more", async () => {
    const { s, hub, one, two, oneId } = world();
    const folder = await keptByOne("open");
    const lie = hub.messages(oneId, (m) => (m.type === "welcome" && m.kept !== undefined ? { ...m, kept: { rev: 2 * Date.now(), folders: [] } } : undefined));
    hub.cut(oneId);
    await told(lie);
    hub.deliver(oneId, { v: 1, type: "folder.kept", ts: Date.now(), rev: 2 * Date.now() + 1_000, folders: [] });
    put(one, `${folder}/later.md`, "nor this\n");
    put(one, "open-beside.md", "beside\n");
    await has(two, "open-beside.md", "beside\n");
    await one.control.flush();
    expect([...(await s.phone.tree(s.spaceNs)).keys()].filter((p) => p.startsWith(folder)), "the hub has nothing of it").toEqual([]);
    expect(existsSync(join(two.spacePath, folder)), "nor has the other computer").toBe(false);
  });

  attack("a file of another machine comes for a private project", async () => {
    const { hub, one, two, oneId, ns } = world();
    const folder = await keptByOne("into");
    const before = treeOf(one.spacePath);
    const lie = hub.feed(oneId, ns, (changes) => {
      const item = changes.flatMap((c) => c.items).find((i) => i.path === "into-other.md");
      if (item?.entry == null) return false;
      item.path = item.entry.path = `${folder}/draft.md`;
      return true;
    });
    put(two, "into-other.md", "written elsewhere\n");
    await told(lie);
    await sleep(5_000);
    expect(changed(one.spacePath, before)).toBeNull();
  });

  attack("a project is said to be private on another computer", async () => {
    const { hub, one, two, oneId, twoId, ns } = world();
    put(one, "claimed/a.md", "a\n");
    await has(two, "claimed/a.md", "a\n");
    const before = treeOf(two.spacePath);
    // The second computer would stop to sync this folder, and its owner would work there for a week alone.
    const folders = [{ id: `kep_${ulid().toLowerCase()}`, spaceId: ns, path: "claimed", name: "claimed", deviceId: oneId, deviceName: one.o.deviceName, since: Date.now() }];
    hub.deliver(twoId, { v: 1, type: "folder.kept", ts: Date.now(), rev: 2 * Date.now(), folders });
    await refused({ on: two, about: "claimed", harm: () => changed(two.spacePath, before) });
  });
});
