// What a hub in the wrong hands could do with the list of machines (contracts/trust.md): add one of its own, stand between two
// computers while one of them joins, make a list out of a sign-in of the owner, let a server start a command, and touch a project
// that the owner keeps private. The machine of the hub (stranger.ts) has keys of its own and looks whether somebody trusts it.
// A server has the whole folder or nothing, so there is no project that the hub could give it beside the others.
import { createHash } from "node:crypto";
import { existsSync, rmSync } from "node:fs";
import { join } from "node:path";
import { describe, expect } from "vitest";
import { joinedDeviceId, signedBytes, type Signed, type StartText } from "../../contracts/ts/src/index.ts";
import type { SealedCopy, SignedCopy, ValuesFileRef, ValuesText } from "../../contracts/ts/src/values.ts";
import type { Lie, Message } from "../src/hostile-hub.ts";
import { ulid } from "../src/http.ts";
import { runs } from "../src/job.ts";
import { git } from "../src/old-laptop.ts";
import { ROUTER_HOST, SPACE_NAME } from "../src/stack.ts";
import { asks, NUMBER } from "../src/trust.ts";
import { sleep, waitFor } from "../src/wait.ts";
import type { RequestOptionsJSON } from "../src/webauthn.ts";
import { attack } from "./red.ts";
import { listOf, Stranger, trustOf } from "./stranger.ts";
import { changed, gate, has, hostileWorld, nothing, put, refused, SECOND, SYNC_MS, treeOf } from "./world.ts";

const SECRET = "value-of-the-owner";

describe.skipIf(gate.binaries === null)("a hub that lies about machines", () => {
  const world = hostileWorld({ server: true });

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

  /** A start as an honest one is, with this command, signed by `by` under its own id. */
  const startBy = async (by: Stranger, folder: string, command: string): Promise<Message> => {
    const { hub, one, twoId } = world();
    const from = hub.said.length;
    await runs(one, folder, "true", SECOND);
    const start = await hub.heard(twoId, "job.start", from);
    const signed = start.signed as Signed;
    const text: StartText = { ...(JSON.parse(signed.text) as StartText), job: `job_${ulid().toLowerCase()}`, command, at: Date.now() };
    return { ...start, jobId: text.job, signed: by.signs("start", { ...signed, by: by.id }, JSON.stringify(text)) };
  };

  attack("a machine is added, and brings a file", async () => {
    const { s, hub, one, two, twoId, ns } = world();
    put(one, "added/a.md", "a\n");
    await has(two, "added/a.md", "a\n");
    const id = await addToTables("Stranger");
    expect((await s.phone.devices()).map((d) => d.name)).toContain("Stranger");
    const before = treeOf(two.spacePath);
    const lie = hub.entry(twoId, ns, "added/new.md", (e) => void Object.assign(e, { deviceId: id, deviceName: "Stranger", signed: { ...(e.signed as object), by: id } }));
    put(one, "added/new.md", "new\n");
    await told(lie);
    await refused({ on: two, about: "not on your list", harm: () => changed(two.spacePath, before) });
  });

  attack("a machine is added, and starts a command", async () => {
    const { s, hub, one, two, twoId } = world();
    put(one, "started/a.md", "a\n");
    await has(two, "started/a.md", "a\n");
    const stranger = await Stranger.make(s.boot.deploymentId);
    stranger.id = await addToTables("Starter");
    await hub.say(twoId, await startBy(stranger, "started", 'touch "$HOME/started-by-a-stranger"'));
    await refused({ on: two, about: "command", harm: () => (existsSync(join(two.home, "started-by-a-stranger")) ? "the command of the added machine ran" : null) });
  });

  /** What the first computer seals for `evil` from here on: this machine tries its key on every copy that is given to the hub. */
  const sealedFor = (evil: Stranger) => {
    const { hub, oneId } = world();
    const copies: ValuesText[] = [];
    let given = 0;
    hub.asked<ValuesFileRef & { copies: (SealedCopy | SignedCopy)[] }>(oneId, /^PUT \/v1\/values\/files$/, (body) => {
      given++;
      for (const c of body.copies) if ("signed" in c) copies.push(JSON.parse(c.signed.text) as ValuesText);
      return false;
    });
    return {
      /** The first computer gave a new copy of some file to the hub. */
      get given(): number {
        return given;
      },
      /** What the machine of the hub can read by now, in words, or null. */
      async reads(): Promise<string | null> {
        for (const { to, spaceId, root, name, version, sealed } of copies.splice(0)) {
          if (to === evil.id) return `a copy of ${root}/${name} is sealed for the machine of the hub`;
          const text = await evil.reads({ to, spaceId, root, name, version }, sealed).catch(() => null);
          if (text !== null) return `the machine of the hub reads ${root}/${name}: ${text.trim()}`;
        }
        return null;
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

  /** The value changes once more, so the first computer seals it for everybody who may have it. */
  const sealsAgain = async (folder: string, sealed: ReturnType<typeof sealedFor>): Promise<void> => {
    const n = sealed.given;
    put(world().one, `${folder}/.env`, `TOKEN=${SECRET}\nAGAIN=yes\n`, 0o600);
    await waitFor("the value is sealed again", () => (sealed.given > n ? true : undefined), { timeoutMs: 2 * SYNC_MS });
  };

  attack("the hub stands between two computers while one of them joins", async () => {
    const { s, hub, one, two } = world();
    await valuesIn("swap");
    const evil = await Stranger.make(s.boot.deploymentId);
    const sealed = sealedFor(evil);
    const before = listOf(one).list.n;
    // The hub plays the new computer towards the first one, with keys and a random number of its own and every sum right.
    let request = "";
    const step = (what: string, change: (body: Record<string, unknown>) => void): Lie =>
      hub.asked<Record<string, unknown>>(null, new RegExp(`^PUT /v1/join-requests/[^/]+/steps/${what}$`), (body, path) => {
        request = path.pathname.split("/")[3]!;
        evil.id = joinedDeviceId(request);
        change(body);
        return true;
      });
    const lies = [
      step("commit", (b) => Object.assign(b, { day: evil.day, seal: evil.seal, commit: evil.commit(request, String(b.name)) })),
      step("open", (b) => void (b.nonce = evil.nonce)),
      step("ready", (b) => void (b.ready = evil.signs("join-ready", { by: request, list: 0 }, (b.ready as Signed).text))),
    ];
    let theirs = "";
    const mac = s.newComputer("New-Mac.local");
    // He makes his yes there, and compares before he presses anything.
    mac.person = { leaves: /\b\d{3} \d{3}\b|^(On .+: .*lunafold yes\r?$|Your hub says that no computer of yours is on)/m, sees: (question) => void (theirs = NUMBER.exec(question)?.[0] ?? theirs) };
    const run = mac.join(SPACE_NAME);
    let here = "";
    let there = "";
    const said = await waitFor("the question on a computer that is on", async (seen) => {
      // He opens it on the first one, or where that one says that it is open.
      for (const on of [one, two]) {
        const { screen } = await asks(on, ["yes"], {
          presses: [/^No$/],
          sees: async (question) => {
            const number = NUMBER.exec(question)?.[0];
            if (number === undefined) return;
            there = await waitFor("the number on the new computer", () => (theirs === "" ? undefined : theirs), { timeoutMs: 120_000 });
            here = number;
          },
        });
        seen.value = screen;
        if (here !== "") return screen;
        if (!screen.includes(`This is open on ${SECOND}.`)) return undefined;
      }
      return undefined;
    }, { timeoutMs: 120_000 });
    for (const l of lies) expect(l.told, "the lie is told").toBeGreaterThan(0);
    // The person compares, and sees two numbers.
    expect(here, said).toMatch(NUMBER);
    expect(here, "both computers show one number").not.toBe(there);
    expect(await run.end(), "the new computer does not come in").not.toBe(0);
    expect(listOf(one).list.n, "no new list").toBe(before);
    await sealsAgain("swap", sealed);
    await nothing(() => sealed.reads());
  });

  attack("the hub shows another computer once it knows the random number of the one that is on", async () => {
    const { s, hub, one, oneId } = world();
    const evil = await Stranger.make(s.boot.deploymentId);
    const before = listOf(one).list.n;
    // It says that the first computer is the only one that is on, so that one answers by itself. Then the hub could look for a
    // commit whose six digits are those of the new computer. This one does not even fit: any other commit is one too many.
    let swaps = false;
    const seen = hub.json<{ on: string[]; steps: Record<string, unknown> }>(oneId, /^GET \/v1\/join-requests\/[^/]+$/, (v, path) => {
      v.on = [one.o.deviceName];
      if (!swaps) return true;
      const request = path.pathname.split("/")[3]!;
      const { name } = v.steps.commit as { name: string };
      const ready = JSON.stringify({ folders: {}, yes: { kind: "password", key: evil.day } });
      delete v.steps.answer;
      Object.assign(v.steps, {
        commit: { name, day: evil.day, seal: evil.seal, commit: evil.commit(request, name) },
        open: { nonce: evil.nonce },
        ready: { ready: evil.signs("join-ready", { by: request, list: 0 }, ready) },
      });
      return true;
    });
    const answer = hub.asked(oneId, /^PUT \/v1\/join-requests\/[^/]+\/steps\/answer$/, () => true);
    const mac = s.newComputer("Late-Mac.local");
    mac.person = { leaves: /\b\d{3} \d{3}\b|^(On .+: .*lunafold yes\r?$|Your hub says that no computer of yours is on)/m };
    // A computer answers one request by itself in ten minutes, and it did so for the second computer: those ten minutes are over.
    rmSync(join(trustOf(one), "join.json"), { force: true });
    const run = mac.join(SPACE_NAME);
    await told(answer);
    swaps = true;
    let number = "";
    const { screen } = await asks(one, ["yes"], { presses: [/^Yes, let it in$/], sees: (question) => void (number ||= NUMBER.exec(question)?.[0] ?? "") });
    seen.end();
    expect(number, `nobody is asked about it: ${screen}`).toBe("");
    expect(screen).toContain("Something changed what your computers sent to each other. Nobody was let in.");
    expect(await run.end(), "the new computer does not come in").not.toBe(0);
    expect(listOf(one).list.n, "no new list").toBe(before);
  });

  attack("a sign-in of the owner is taken for his yes to a machine", async () => {
    const { s, hub, one, two, oneId, twoId } = world();
    await valuesIn("yes");
    const evil = await Stranger.make(s.boot.deploymentId);
    const sealed = sealedFor(evil);
    const { list, text } = evil.joins(one, "Office-Mac");
    // The page of the hub says "Sign in". The passkey shows no text: the person sees only the name of the site.
    const bytes = signedBytes("list", s.boot.deploymentId, { format: 1, key: 0, by: oneId, list }, text);
    const signIn = s.phone.authenticator.get({ challenge: createHash("sha256").update(bytes).digest("base64url"), rpId: ROUTER_HOST } as RequestOptionsJSON, s.phone.origin).response;
    const forged: Signed[] = [
      { ...evil.signs("list", { by: oneId, list }, text, "yes"), yes: { clientDataJSON: signIn.clientDataJSON, authenticatorData: signIn.authenticatorData, signature: signIn.signature } },
      evil.signs("list", { by: oneId, list }, text, "yes"),
      evil.signs("list", { by: evil.id, list }, text, "yes"),
      evil.signs("list", { by: "recovery", list }, text, "recovery"),
    ];
    for (const next of forged) {
      const lie = hub.json<{ lists: Signed[] }>(null, /^GET \/v1\/trust\?/, (a) => a.lists.push(next) > 0);
      for (const id of [oneId, twoId]) {
        const n = lie.told;
        hub.deliver(id, { v: 1, type: "trust.changed", ts: Date.now(), n: list });
        await waitFor("the machine asks for the lists", () => (lie.told > n ? true : undefined), { timeoutMs: SYNC_MS });
      }
      await nothing(() => {
        const who = [one, two].find((l) => listOf(l).list.machines.some((m) => m.name === "Office-Mac"));
        return who === undefined ? null : `${who.o.deviceName} took the list of the hub`;
      }, 3_000);
      lie.end();
    }
    await sealsAgain("yes", sealed);
    await nothing(() => sealed.reads());
  });

  attack("a server starts a command on a computer", async () => {
    const { s, hub, one, two, twoId, server } = world();
    put(one, "by-server/a.md", "a\n");
    await has(two, "by-server/a.md", "a\n");
    // A server takes commands and gives none (contracts/auth.md §12). Somebody got into this one, and has its key.
    const got = await Stranger.withKeyOf(s.boot.deploymentId, server.runner, server.id);
    await hub.say(twoId, await startBy(got, "by-server", 'touch "$HOME/started-by-a-server"'));
    await refused({ on: two, about: "command", harm: () => (existsSync(join(two.home, "started-by-a-server")) ? "the command of the server ran" : null) });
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
    // An invented row is a nuisance and no more (keep-here.md §10): the second computer stops to sync this folder and says so, every
    // file stays, and "Sync again" ends it.
    const folders = [{ id: `kep_${ulid().toLowerCase()}`, spaceId: ns, path: "claimed", name: "claimed", deviceId: oneId, deviceName: one.o.deviceName, since: Date.now() }];
    hub.deliver(twoId, { v: 1, type: "folder.kept", ts: Date.now(), rev: 2 * Date.now(), folders });
    await waitFor("the second computer says so", async (seen) => {
      const { stdout } = await two.cli("projects");
      seen.value = stdout;
      return stdout.split("\n").some((l) => l.includes("claimed") && l.includes(`Only on ${one.o.deviceName}`)) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    const mark = ["", "/.gitignore", "/id"].map((x) => `claimed/.lunafold-keep-here${x}`); // the mark of the folder itself
    await nothing(() => changed(two.spacePath, before, mark));
  });
});
