// An add that is stopped, loses its connection or sleeps, at every step that it has, and the run after it.
import { describe, expect, it } from "vitest";
import type { AddOptions } from "../../src/add/args.ts";
import { DEFAULTS } from "../../src/add/io.ts";
import { fill, LEFT } from "../../src/add/words.ts";
import { HUB, KEY, World } from "./world.ts";

const left = (here: keyof typeof LEFT): string => fill(LEFT[here], { name: "build-box" });

interface Way {
  way: string;
  set: (w: World) => void;
  options?: Partial<AddOptions>;
  /** The work there ends with its connection. */
  tied?: boolean;
}
const known = (w: World, more: Record<string, string>): void => {
  Object.assign(w.server.facts, { docker: "sudo", image: "yes", files: "yes", volumes: "yes" }, more);
  w.hub.server = { deviceId: "dev_1", name: "build-box", state: "offline" };
  w.record = { own: { mode: "ssh", host: "sam@build-box", signIn: "wanted" }, done: { machineSecrets: 1 } };
};
const ways: Way[] = [
  { way: "a new server", set: () => undefined },
  { way: "a new server with an API key", set: (w) => void (w.env = { ANTHROPIC_API_KEY: KEY }), options: { key: true } },
  { way: "Docker stands still", set: (w) => void (w.server.facts.docker = "stopped") },
  { way: "an older Lunafold", set: (w) => known(w, { container: "older" }) },
  { way: "a stopped Lunafold", set: (w) => known(w, { container: "stopped" }) },
  { way: "sudo asks for a password", set: (w) => void (w.server.facts.root = "password"), tied: true },
];
function world({ set }: Way): World {
  const w = new World();
  set(w);
  // More than enough: what a run does not ask for stays.
  w.answers = ["", "", ""];
  return w;
}
async function steps(way: Way): Promise<number> {
  const w = world(way);
  expect(await w.add(way.options)).toBe(0);
  return w.trace.length;
}
/** The server and the hub as an add leaves them. */
function whole(w: World, { way }: Way): void {
  expect(w.server.facts.container, way).toBe("running");
  expect(w.hub.server?.state, way).toBe("ready");
  expect(w.record.own?.host, way).toBe("sam@build-box");
  expect(w.record.own?.signIn, way).toBe(way.includes("key") ? undefined : "confirmed");
  expect(w.record.credential?.kind, way).toBe(way.includes("key") ? "api_key" : undefined);
  expect(w.record.machine, way).toEqual({ provider: "own", name: "build-box" });
  expect(w.locked, way).toBe(false);
  expect(w.shared, way).toBe(false);
  expect(w.server.envFile, way).toBeNull();
}

describe.each(ways)("$way", (way) => {
  it("goes on after Ctrl-C, wherever it came", async () => {
    const count = await steps(way);
    expect(count).toBeGreaterThan(10);
    for (let n = 0; n < count; n++) {
      const w = world(way);
      w.before = (_, now) => void (now === n && w.stop.abort());
      const at = `step ${n}`;
      expect(await w.add(way.options), at).toBe(130);
      const said = w.lines().at(-1);
      const { events } = w;
      expect(events.at(-1)?.kind, at).toBe("stop");
      // What it says is so.
      if (w.server.started === 0) expect(said, at).toBe(left(w.trace.includes("install") || w.trace.includes("sh -") ? "working" : "untouched"));
      else expect([left("working"), left("installed"), left("connected")], at).toContain(said);
      if (said === left("installed") || said === left("connected")) expect(w.server.facts.container, at).toBe("running");
      if (said === left("connected")) expect(w.hub.server?.state, at).toBe("ready");
      expect(w.locked, at).toBe(false);
      expect(w.shared, at).toBe(false);

      w.before = null;
      expect(await w.add(way.options), `${at}, the run after it\n${w.drawn(80)}`).toBe(0);
      whole(w, way);
      expect(w.server.dockerInstalls, at).toBeLessThanOrEqual(1);
      // Followed, not started twice. A key is given once more, and work on the owner's terminal had ended with it.
      if (!way.tied && !way.options?.key) expect(w.server.started, at).toBe(1);
    }
  });

  it("follows the same install when the connection breaks, wherever it does", async () => {
    let n = 0;
    for (; ; n++) {
      const w = world(way);
      w.server.cuts = [n];
      const status = await w.add(way.options);
      if (w.server.cuts.length > 0) break;
      if (way.tied) {
        expect(status, `cut ${n}`).toBe(1);
        expect(w.lines().at(-1), `cut ${n}`).toContain("stopped half way");
        expect(await w.add(way.options), `cut ${n}, the run after it`).toBe(0);
      } else {
        expect(status, `cut ${n}\n${w.drawn(80)}`).toBe(0);
        expect(w.server.started, `cut ${n}`).toBe(1);
        expect(w.events.filter((e) => e.kind === "ask").length, `cut ${n}`).toBeLessThanOrEqual(1);
        expect(w.events.filter((e) => e.text === "Docker runs on build-box.").length, `cut ${n}`).toBeLessThanOrEqual(1);
        // Docker is not set up again on the screen once the download has begun.
        const waits = w.events.filter((e) => e.kind === "wait").map((e) => e.text);
        const download = waits.findIndex((text) => text.startsWith("Downloading"));
        if (download >= 0) expect(waits.slice(download).join("\n"), `cut ${n}`).not.toContain("Docker");
      }
      whole(w, way);
    }
    expect(n).toBeGreaterThan(3);
  });

  it("goes on after a night in between, wherever it was", async () => {
    const count = await steps(way);
    for (let n = 0; n < count; n++) {
      for (const morning of ["all is well", "the connection is gone", "the limit of the call is over"]) {
        const w = world(way);
        w.limitsRun = morning.includes("limit");
        w.before = (what, now) => {
          if (now !== n) return;
          w.sleep();
          if (morning.includes("gone") && what === "line") w.server.cuts = [0];
        };
        const at = `a night at step ${n}, and then ${morning}`;
        const status = await w.add(way.options);
        // Only the work that has the owner's terminal ends with its connection.
        if (way.tied && status !== 0) {
          expect(w.lines().at(-1), at).toContain("stopped half way");
          w.before = null;
          expect(await w.add(way.options), `${at}, the run after it`).toBe(0);
        } else expect(status, `${at}\n${w.drawn(80)}`).toBe(0);
        whole(w, way);
        expect(w.text(), at).not.toMatch(/\d{2,} min/);
      }
    }
  });
});

it("asks nothing and changes nothing when nothing is missing", async () => {
  const w = world(ways[0] as Way);
  await w.add();
  const before = structuredClone({ record: w.record, facts: w.server.facts });
  w.answers = [];
  expect(await w.add()).toBe(0);
  expect(w.lines()).toEqual(["build-box is connected, and nothing is missing."]);
  expect({ record: w.record, facts: w.server.facts }).toEqual(before);
  expect(w.server.started).toBe(1);
  expect(w.hub.codes.length).toBe(1);
});

it.each(["connecting", ""])("knows its own server that has only just started and says %j", async (who) => {
  const w = world(ways[0] as Way);
  await w.add();
  // Ctrl-C had ended that add before it wrote anything down.
  w.record = { done: {} };
  let looks = 0;
  w.server.says = (what) =>
    what === "look" && looks++ < 2
      ? w.server.look().replace(/^who=.*$/m, `who=${who}`).replace(/^device=.*$/m, "device=").replace(/^outcome=.*$/m, "outcome=not_connected")
      : null;
  expect(await w.add(), w.drawn(80)).toBe(0);
  expect(looks).toBeGreaterThan(2);
  expect(w.server.started).toBe(1);
  expect(w.hub.codes.length).toBe(1);
  whole(w, ways[0] as Way);
});

it("gives a connected server an API key, and takes one that it has already as done", async () => {
  const w = world(ways[0] as Way);
  await w.add();
  w.env = { ANTHROPIC_API_KEY: KEY };
  for (const run of ["the key is new", "the same again"]) {
    expect(await w.add({ key: true }), run).toBe(0);
    expect(w.server.settings.ANTHROPIC_API_KEY, run).toBe(KEY);
    expect(w.record.credential?.kind, run).toBe("api_key");
    expect(w.server.started, run).toBe(2);
    expect(w.hub.codes.length, run).toBe(1);
  }
});

describe("the server that the hub shows", () => {
  const other = { deviceId: "dev_9", name: "build-box", state: "ready" as const };

  it("is not taken for this one when another one was quicker with its name", async () => {
    const w = world(ways[0] as Way);
    // It comes in while this one starts, and the hub refuses this one's code.
    w.before = (what) => void (what === "hub" && w.server.started > 0 && (w.hub.server ??= { ...other }));
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe("Your hub has a server already, build-box, and takes one for now. Remove it on your phone to add this one.");
    expect(w.text()).not.toContain("is connected to your hub");
    expect(w.logins).toEqual([]);
    // It stays so, until the owner removes that one.
    w.before = null;
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toContain("Your hub has a server already, build-box");
    w.hub.server = undefined;
    expect(await w.add(), w.drawn(80)).toBe(0);
    whole(w, ways[0] as Way);
  });

  it("is waited for while this one does not know yet that it is in", async () => {
    const w = world(ways[0] as Way);
    let slow = 3;
    w.server.says = (what) =>
      what === "look" && w.server.facts.who === "connected" && slow-- > 0 ? w.server.look().replace("who=connected", "who=connecting").replace(/^device=.*$/m, "device=") : null;
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(slow).toBeLessThan(1);
    expect(w.server.started).toBe(1);
  });

  it("counts where nothing there can tell: an image from before", async () => {
    const w = world(ways[0] as Way);
    w.server.says = (what) => (what === "look" ? w.server.look().replace(/^(who|device)=.*$/gm, "$1=") : null);
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(w.logins).toEqual(["claude sam@build-box"]);
  });

  it("is known by the hub in its settings where another computer added it and sudo asks for a password", async () => {
    for (const device of ["dev_1", "dev_7"]) {
      const w = world({ ...(ways[0] as Way), set: (v) => known(v, { root: "password", docker: "refused", container: "running", who: "connected", device, hub_there: HUB.slice(8) }) });
      w.record = { done: {} };
      w.hub.server!.state = "ready";
      w.server.settings = { LUNAFOLD_ROUTER_URL: HUB };
      const mine = device === "dev_1";
      // The other one was in this hub before, and the hub has a new one now.
      expect(await w.add(), w.drawn(80)).toBe(mine ? 0 : 1);
      expect(w.server.started).toBe(0);
      expect(w.logins.length).toBe(mine ? 1 : 0);
      if (!mine) expect(w.lines().at(-1)).toContain("Your hub has a server already, build-box");
    }
  });
});

it("makes a new code when somebody else ended the first one, and not for ever", async () => {
  const took: number[] = [];
  for (const ends of [0, 1]) {
    const w = world(ways[0] as Way);
    w.hub.ends = ends;
    const since = w.clock.time;
    expect(await w.add(), w.drawn(80)).toBe(0);
    took.push(w.clock.time - since);
    expect(w.hub.codes.length).toBe(1 + ends);
    expect(w.server.started).toBe(1 + ends);
    whole(w, ways[0] as Way);
  }
  // It does not wait first for as long as a server may need to come to its hub.
  expect((took[1] ?? 0) - (took[0] ?? 0)).toBeLessThan(DEFAULTS.setupOwnMachineOnlineMs / 2);

  const never = world(ways[0] as Way);
  never.hub.ends = Infinity;
  expect(await never.add()).toBe(1);
  expect(never.lines().at(-1)).toBe("The setup on build-box stopped half way. Add the server again to go on from there.");
  expect(never.server.started).toBeLessThanOrEqual(1 + DEFAULTS.addReconnectMax);
});

describe("Docker that the owner installs himself", () => {
  /** It is there after some looks, and runs after some more. */
  function byHand(runsAfter: number): World {
    const w = world({ ...(ways[0] as Way), set: (v) => void Object.assign(v.server.facts, { system: "Fedora 45", family: "fedora" }) });
    let sleeps = 0;
    w.before = (what) => {
      if (what !== "sleep") return;
      sleeps++;
      if (sleeps === 3) w.server.facts.docker = "stopped";
      if (sleeps === 3 + runsAfter) Object.assign(w.server.facts, { docker: "sudo", image: "no", container: "none", volumes: "no" });
    };
    return w;
  }

  it("gets the time to start by itself", async () => {
    const w = byHand(4);
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(w.events.filter((e) => e.kind === "ask")).toEqual([]);
    expect(w.lines().filter((l) => l.startsWith("Docker"))).toEqual(["Docker is missing. This installs it:", "Docker runs on build-box."]);
  });

  it("is started after a question when it stays as it is", async () => {
    const w = byHand(100);
    const since = w.clock.time;
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(w.clock.time - since).toBeGreaterThan(DEFAULTS.dockerStartWaitS * 1000);
    expect(w.events.filter((e) => e.kind === "ask").length).toBe(1);
    expect(w.lines()).toContain("Lunafold starts Docker on build-box, now and at every boot. Your provider bills this server.");
  });
});

it("goes on to the sign-in when another add was quicker", async () => {
  const w = world({ ...(ways[0] as Way), set: (v) => known(v, { container: "stopped" }) });
  // Not known here: another computer added it.
  w.record = { done: {} };
  w.hub.server = undefined;
  w.server.says = (what) => {
    if (what === "look") return null;
    Object.assign(w.server.facts, { container: "running", who: "connected", device: "dev_1" });
    w.hub.server = { deviceId: "dev_1", name: "build-box", state: "ready" };
    return "step=look\noutcome=connected\n";
  };
  expect(await w.add(), w.drawn(80)).toBe(0);
  expect(w.logins).toEqual(["claude sam@build-box"]);
  expect(w.record.own?.signIn).toBe("confirmed");
});

it("does not say how long it took when that was an evening", async () => {
  const w = world(ways[0] as Way);
  w.before = (what) => void (what === "record" && w.sleep());
  expect(await w.add()).toBe(0);
  expect(w.lines()).toContain("build-box is connected.");
});

it("does not count the time that the owner took for his answer", async () => {
  const quick = world(ways[0] as Way);
  await quick.add();
  const slow = world(ways[0] as Way);
  slow.before = (what) => void (what === "ask" && (slow.clock.time += 900_000));
  await slow.add();
  expect(slow.lines().find((l) => l.includes(", in "))).toBe(quick.lines().find((l) => l.includes(", in ")));
});
