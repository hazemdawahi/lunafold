// A hub with several servers (machine.md §6.7, D-620): only an id says which one of them an address is.
import { describe, expect, it } from "vitest";
import { whichServer } from "../../src/lib/which-server.ts";
import { World } from "./world.ts";

const ATTIC = "sam@attic";
const CELLAR = "sam@cellar";
/** A computer that added these, one after the other, and is not asked anything that a test has to answer. */
async function added(...addresses: string[]): Promise<World> {
  const w = new World();
  for (const address of addresses) {
    if (!w.servers.has(address)) w.another(address);
    await add(w, address);
  }
  return w;
}
async function add(w: World, address = "sam@build-box"): Promise<void> {
  w.answers = ["", "", ""];
  expect(await w.add({ address }), w.drawn(80)).toBe(0);
}
const names = (w: World) => w.hub.servers.map((s) => [s.deviceId, s.name]);
const remove = (w: World, deviceId: string) => void (w.hub.servers = w.hub.servers.filter((s) => s.deviceId !== deviceId));
/** The disk of a server is made new, and the hub still has it. */
const wipe = (w: World, address: string) =>
  void Object.assign(w.servers.get(address)!.facts, { docker: "missing", image: "no", container: "none", files: "no", volumes: "no", who: "", device: "", hub_there: "" });

describe("whichServer", () => {
  const servers = [{ deviceId: "dev_a" }, { deviceId: "dev_b" }];
  it.each([
    [{ tells: "dev_b" }, "dev_b"],
    [{ tells: "dev_b", recorded: "dev_a" }, "dev_b"],
    [{ tells: "", recorded: "dev_a" }, "dev_a"],
    // The id of a server that the owner removed is no answer, and what was recorded for the address is an older word.
    [{ tells: "dev_x", recorded: "dev_a" }, undefined],
    [{ tells: "", recorded: "dev_x" }, undefined],
    [{ tells: "" }, undefined],
  ])("%j is %s", (of, id) => {
    expect(whichServer(servers, of)?.deviceId).toBe(id);
    expect(whichServer([{ deviceId: "dev_a" }], { tells: "" }), "never as the only one").toBeUndefined();
  });
});

describe("several servers", () => {
  it("adds a first, a second and a third one, and remembers each", async () => {
    const w = await added("sam@build-box", ATTIC, CELLAR);
    expect(names(w)).toEqual([["dev_1", "build-box"], ["dev_2", "attic"], ["dev_3", "cellar"]]);
    expect(w.hub.servers.map((s) => s.state)).toEqual(["ready", "ready", "ready"]);
    expect(w.record.own).toMatchObject({ host: CELLAR, deviceId: "dev_3" });
    expect(w.record.machine).toEqual({ provider: "own", name: "cellar" });
    expect(w.record.servers).toEqual([{ host: "sam@build-box", deviceId: "dev_1" }, { host: ATTIC, deviceId: "dev_2" }, { host: CELLAR, deviceId: "dev_3" }]);
    expect(w.hub.asks.map(({ name }) => name)).toEqual(["build-box", "attic", "cellar"]);
  });

  it("finds the first one again at its address, and changes nothing on any", async () => {
    const w = await added("sam@build-box", ATTIC);
    await add(w);
    expect(w.lines().at(-1)).toBe("build-box is connected, and nothing is missing.");
    expect([w.hub.yeses, [...w.servers.values()].map((s) => s.started)]).toEqual([2, [1, 1]]);
    expect(w.record.own).toMatchObject({ host: "sam@build-box", deviceId: "dev_1" });
    expect(w.record.servers).toContainEqual({ host: ATTIC, deviceId: "dev_2" });
  });

  it("knows one whose Docker needs a password by what the install tells", async () => {
    const w = await added("sam@build-box");
    w.another(ATTIC, { root: "password" });
    await add(w, ATTIC);
    expect(names(w)).toEqual([["dev_1", "build-box"], ["dev_2", "attic"]]);
    // Another computer has no record of it, and a look there tells it nothing.
    const other = new World(w);
    other.servers.set(ATTIC, w.servers.get(ATTIC)!);
    await add(other, ATTIC);
    expect(names(w)).toHaveLength(2);
    expect(other.record.own).toMatchObject({ host: ATTIC, deviceId: "dev_2" });
  });

  it("takes two that two computers add", async () => {
    const one = await added("sam@build-box");
    const other = new World(one);
    other.another(ATTIC);
    await add(other, ATTIC);
    expect(names(one)).toEqual([["dev_1", "build-box"], ["dev_2", "attic"]]);
    expect([one.record.own?.deviceId, other.record.own?.deviceId]).toEqual(["dev_1", "dev_2"]);
    expect(other.record.servers).toEqual([{ host: ATTIC, deviceId: "dev_2" }]);
  });

  it("never takes one that another computer adds at the same time for its own", async () => {
    const w = await added("sam@build-box");
    w.another(ATTIC);
    // It comes in while this one waits for its own.
    w.before = (what) => {
      if (what === "yes") w.hub.servers.push({ deviceId: "dev_9", name: "elsewhere", state: "ready" });
    };
    await add(w, ATTIC);
    expect(w.record.own?.deviceId).not.toBe("dev_9");
    expect(w.hub.servers.find((s) => s.deviceId === w.record.own?.deviceId)?.name).toBe("attic");
  });

  it("never ends as one that came in meanwhile, also where its own runner says nothing", async () => {
    const w = await added("sam@build-box");
    w.another(ATTIC).mute = true;
    // It never gets in: the owner says no. The server of another computer does.
    w.yes = false;
    w.before = (what) => {
      if (what === "yes") w.hub.servers.push({ deviceId: "dev_9", name: "elsewhere", state: "ready" });
    };
    w.answers = ["", "", ""];
    expect(await w.add({ address: ATTIC }), w.drawn(80)).toBe(1);
    expect(w.text()).not.toContain("elsewhere");
    expect(w.record.own?.deviceId).toBeUndefined();
    expect([w.record.servers, w.hub.list.size]).toEqual([[{ host: "sam@build-box", deviceId: "dev_1" }], 1]);
  });

  it("adds one that was removed again on its old disk, as a new one", async () => {
    const w = await added("sam@build-box", ATTIC);
    remove(w, "dev_1");
    Object.assign(w.server.facts, { who: "refused", device: "dev_1" });
    await add(w);
    expect(names(w)).toEqual([["dev_2", "attic"], [w.record.own?.deviceId, "build-box"]]);
    expect(w.record.own?.deviceId).not.toBe("dev_1");
  });

  it.each([
    ["build-box 2", '"build-box 2"'],
    ["box;id", '"box;id"'],
    ["$(id)", "<machine>"],
  ])("the command for one with the name %s runs nothing of the name", async (name, inCommand) => {
    const w = await added("sam@build-box", ATTIC);
    wipe(w, "sam@build-box");
    Object.assign(w.hub.servers[0]!, { state: "offline", name });
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe(`Your hub knows ${name}, but this server lost its key. Remove it with \`lunafold remove ${inCommand}\`, then add it again.`);
  });

  it("stops at one that was made new and not removed: this computer knows whose address it is", async () => {
    const w = await added("sam@build-box", ATTIC);
    wipe(w, "sam@build-box");
    w.hub.servers[0]!.state = "offline";
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toContain("lunafold remove build-box");
    expect([w.hub.yeses, names(w).length]).toEqual([2, 2]);
    // As it says: removed, then added.
    remove(w, "dev_1");
    await add(w);
    expect(names(w).map(([, name]) => name)).toEqual(["attic", "build-box"]);
  });

  // The owner gave the first one another address, where it works on. What answers at the old one is another machine.
  describe.each<[string, Record<string, string>]>([
    ["is empty", {}],
    ["has a key that the hub refuses, and names the first one", { docker: "sudo", container: "running", files: "yes", volumes: "yes", who: "refused", device: "dev_1" }],
    ["tells only its install that its key is refused", { root: "password", docker: "refused", container: "running", files: "yes", volumes: "yes", who: "refused", device: "dev_1" }],
  ])("a machine at the old address of a server that works, which %s", (_, facts) => {
    async function moved(): Promise<World> {
      const w = await added("sam@build-box");
      w.servers.set("sam@old-box", w.server);
      w.another("sam@build-box", facts);
      return w;
    }

    it("comes in as a new one, and nobody is told to remove the other", async () => {
      const w = await moved();
      await add(w);
      expect(names(w)).toEqual([["dev_1", "build-box"], ["dev_2", "build-box 2"]]);
      expect(w.text()).not.toContain("Remove");
      expect(w.record.servers).toEqual([{ host: "sam@build-box", deviceId: "dev_2" }]);
      expect([w.server.started, w.server.facts.who]).toEqual([1, "connected"]);
      await add(w);
      expect([names(w).length, w.hub.yeses, w.record.own?.deviceId]).toEqual([2, 2, "dev_2"]);
    });

    it("comes in too while that one starts again", async () => {
      const w = await moved();
      w.hub.servers[0]!.state = "starting";
      let sleeps = 0;
      w.before = (what) => void (what === "sleep" && ++sleeps === 20 && (w.hub.servers[0]!.state = "ready"));
      await add(w);
      expect(names(w).map(([, name]) => name)).toEqual(["build-box", "build-box 2"]);
    });

    it("counts as that one when the hub showed it only for a moment more", async () => {
      const w = await moved();
      let sleeps = 0;
      w.before = (what) => void (what === "sleep" && ++sleeps === 3 && (w.hub.servers[0]!.state = "offline"));
      expect(await w.add(), w.drawn(80)).toBe(1);
      expect(w.lines().at(-1)).toBe("Your hub knows build-box, but this server lost its key. Remove it with `lunafold remove build-box`, then add it again.");
      expect(w.hub.yeses).toBe(1);
    });
  });

  it("hears that the hub is full before the owner is asked anything", async () => {
    const w = new World();
    w.hub.servers = Array.from({ length: 16 }, (_, i) => ({ deviceId: `dev_${40 + i}`, name: `box-${i}`, state: "offline" as const }));
    expect(await w.add(), w.drawn(80)).toBe(1);
    expect(w.lines().at(-1)).toBe("Your hub did not take this server: it has 16 servers. Remove one first.");
    expect([w.trace.includes("ask"), w.server.dockerInstalls, w.server.started, w.hub.asks]).toEqual([false, 0, 0, []]);
    // One is removed, as it says.
    w.hub.servers.pop();
    await add(w);
    expect([w.hub.servers.length, w.record.own?.deviceId]).toEqual([16, "dev_1"]);
  });

  it("adds the same one from another computer under the next name, and says why", async () => {
    const w = await added("sam@build-box");
    wipe(w, "sam@build-box");
    w.hub.servers[0]!.state = "offline";
    const other = new World(w);
    other.servers.set("sam@build-box", w.server);
    await add(other);
    expect(names(w)).toEqual([["dev_1", "build-box"], ["dev_2", "build-box 2"]]);
    expect(other.lines()).toContain("Your hub has build-box already, and it is offline. This one is build-box 2.");
  });

  it("says nothing of a name that an online server has", async () => {
    const w = await added("sam@build-box");
    w.hub.names = "build-box";
    w.another(ATTIC);
    await add(w, ATTIC);
    expect(names(w)[1]).toEqual(["dev_2", "build-box 2"]);
    expect(w.text()).not.toContain("and it is offline");
  });

  it("after a recovery each one is removed, then added", async () => {
    const w = await added("sam@build-box", ATTIC, CELLAR);
    for (const [n, address] of ["sam@build-box", ATTIC, CELLAR].entries()) {
      const id = `dev_${n + 1}`;
      w.hub.lost.add(id);
      Object.assign(w.servers.get(address)!.facts, { who: "refused", device: id });
      Object.assign(w.hub.servers.find((s) => s.deviceId === id)!, { state: "offline" });
    }
    for (const address of ["sam@build-box", ATTIC, CELLAR]) {
      const yeses = w.hub.yeses;
      const before = names(w).length;
      expect(await w.add({ address })).toBe(1);
      expect(w.hub.yeses).toBe(yeses);
      remove(w, w.record.own?.host === address ? w.record.own!.deviceId! : w.record.servers!.find((s) => s.host === address)!.deviceId);
      await add(w, address);
      expect(names(w)).toHaveLength(before);
    }
    expect(names(w).map(([, name]) => name)).toEqual(["build-box", "attic", "cellar"]);
    expect(w.hub.servers.map((s) => s.state)).toEqual(["ready", "ready", "ready"]);
  });

  it.each(["line_over", "refused", "expired"])("a command for this computer is not sent to the server: %s", async (outcome) => {
    const w = await added("sam@build-box");
    Object.assign(w.server.facts, { container: "older" });
    w.server.ends = { at: "start", outcome };
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe("npx lunafold add user@server");
  });

  it("a job on the server stays, and nothing is written down", async () => {
    const w = await added("sam@build-box", ATTIC);
    Object.assign(w.server.facts, { container: "older" });
    w.server.ends = { at: "start", outcome: "job_runs" };
    expect(await w.add()).toBe(1);
    expect(w.lines().slice(-2)).toEqual([expect.stringContaining("A job runs or waits on this server"), "lunafold jobs"]);
    w.server.ends = null;
    await add(w);
    expect(names(w)).toHaveLength(2);
  });
});
