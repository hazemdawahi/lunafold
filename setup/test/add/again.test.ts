// An add that is stopped, loses its connection or sleeps, at every step that it has, and the run after it.
import { describe, expect, it } from "vitest";
import type { AddOptions } from "../../src/add/args.ts";
import { DEFAULTS } from "../../src/add/io.ts";
import { fill, LEFT, SAYS, STOPS } from "../../src/add/words.ts";
import { HUB, KEY, World } from "./world.ts";

const left = (here: keyof typeof LEFT): string => fill(LEFT[here], { name: "build-box" });
const halfWay = fill(STOPS.half_way.line, { name: "build-box" });

/** No agent there, so the record says nothing of a sign-in. */
const ALONE = "without sessions of our own";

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
  w.record = { own: { mode: "ssh", host: "sam@build-box", deviceId: "dev_1", signIn: "wanted" }, done: { machineSecrets: 1 } };
};
const ways: Way[] = [
  { way: "a new server", set: () => undefined },
  { way: "a new server with an API key", set: (w) => void (w.env = { ANTHROPIC_API_KEY: KEY }), options: { key: true } },
  { way: "Docker stands still", set: (w) => void (w.server.facts.docker = "stopped") },
  { way: "an older Lunafold", set: (w) => known(w, { container: "older" }) },
  { way: "a stopped Lunafold", set: (w) => known(w, { container: "stopped" }) },
  { way: "sudo asks for a password", set: (w) => void (w.server.facts.root = "password"), tied: true },
  { way: `a new server, ${ALONE}`, set: (w) => void (w.sessions = false) },
  { way: `sudo asks for a password, ${ALONE}`, set: (w) => void ((w.sessions = false), (w.server.facts.root = "password")), tied: true },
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
  expect(w.record.own?.signIn, way).toBe(way.includes("key") || way.includes(ALONE) ? undefined : "confirmed");
  if (way.includes(ALONE)) expect([w.logins, w.server.signedIn, w.calls.filter((c) => JSON.stringify(c).includes("--sign-in"))], way).toEqual([[], [], []]);
  expect(w.record.credential?.kind, way).toBe(way.includes("key") ? "api_key" : undefined);
  expect(w.record.machine, way).toEqual({ provider: "own", name: "build-box" });
  expect(w.locked, way).toBe(false);
  expect(w.shared, way).toBe(false);
  expect(w.server.envFile, way).toBeNull();
  // Of all the runs together, for the owner's .env values.
  expect(w.trusted.length, way).toBeGreaterThan(0);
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
      // What it says is so. Work on the owner's terminal ends with it.
      const working = way.tied ? halfWay : left("working");
      if (w.server.started === 0) expect(said, at).toBe(w.trace.includes("install") || w.trace.includes("sh -") ? working : left("untouched"));
      else expect([working, left("installed"), left("connected")], at).toContain(said);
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

describe("the server's key for the .env values", () => {
  const LINES = ["This computer could not read the key of build-box, which it seals your .env values for. To try again:", "lunafold values trust --ssh sam@build-box"];

  it("is read by each computer once, also where another one added the server and nothing is missing", async () => {
    const w = world(ways[0] as Way);
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(w.text()).not.toContain("could not read the key");
    // A computer that joined has no record of the server.
    for (const [record, reads] of [[w.record, 0], [{ done: {} }, 1], [null, 0]] as const) {
      if (record !== null) w.record = record;
      w.trusted.length = 0;
      expect(await w.add()).toBe(0);
      expect(w.lines().at(-1)).toContain("build-box is connected, and nothing is missing.");
      expect(w.trusted.length).toBe(reads);
    }
  });

  it("stops no add where this computer cannot read it, and the command stands there", async () => {
    const w = world(ways[0] as Way);
    w.trusts = false;
    expect(await w.add(), w.drawn(80)).toBe(0);
    const at = w.lines().indexOf(LINES[0]!);
    expect(w.lines().slice(at, at + 2)).toEqual(LINES);
    expect(w.logins).toEqual(["claude sam@build-box"]);
    expect(w.record.own?.signIn).toBe("confirmed");
  });
});

// data-moves.md §10: every add leaves the way open, also of a server that came in with an earlier version.
describe("the way for big files", () => {
  const STAY = "Big files stay on the computer they are on: this server is reached through another one.";
  it("is opened over the add's own connection, and again where nothing else is missing", async () => {
    const w = world(ways[0] as Way);
    expect(await w.add(), w.drawn(80)).toBe(0);
    const once = `sam@build-box ${w.hub.server?.deviceId} ${w.trustSockets[0]}`;
    expect(w.dataWays).toEqual([once]);
    expect([w.loginSockets, w.trustSockets[0]]).toEqual([[w.trustSockets[0]], expect.stringMatching(/^\/Users\/sam\/\.lunafold\/ssh\/\w+$/)]);
    expect(await w.add()).toBe(0);
    expect(w.lines().at(-1)).toContain("nothing is missing.");
    expect(w.dataWays).toHaveLength(2);
    expect(w.text()).not.toContain("Big files stay");
  });

  it("stops no add where there is none, and one line says so for a server behind another one", async () => {
    for (const why of ["jump", "older", "unreached", "failed"]) {
      const w = world(ways[0] as Way);
      w.dataWay = why;
      expect(await w.add(), w.drawn(80)).toBe(0);
      expect(w.text().split(STAY), why).toHaveLength(why === "jump" ? 2 : 1);
      expect(w.record.own?.signIn).toBe("confirmed");
    }
  });
});

describe("the server that the hub shows", () => {
  const other = { deviceId: "dev_9", name: "build-box", state: "ready" as const };

  it("is not taken for this one when another one was quicker with its name", async () => {
    const w = world(ways[0] as Way);
    // It comes in while this one starts, and is online first.
    w.before = () => void (w.server.started > 0 && (w.hub.server ??= { ...other }));
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(w.hub.servers.map(({ name }) => name)).toEqual(["build-box", "build-box 2"]);
    expect(w.lines()).toContain("build-box 2 is connected to your hub.");
    expect(w.text()).not.toContain("build-box is connected");
    expect(w.record.own?.deviceId).toBe(w.hub.servers[1]?.deviceId);
    expect(w.dataWays).toEqual([expect.stringContaining(` ${w.hub.servers[1]?.deviceId} `)]);
    // Every further run follows this one, also when the owner has removed the other one.
    for (const servers of [w.hub.servers, w.hub.servers.slice(1)]) {
      w.hub.servers = servers;
      expect(await w.add(), w.drawn(80)).toBe(0);
      expect(w.lines()).toEqual(["build-box 2 is connected, and nothing is missing."]);
    }
    expect(w.hub.codes).toHaveLength(1);
  });

  it("is waited for while this one does not know yet that it is in", async () => {
    const w = world(ways[0] as Way);
    // Longer than the install waits for it.
    w.hub.takes = DEFAULTS.serverJoinWaitS * 1000 + 5_000;
    let slow = 3;
    w.server.says = (what) =>
      what === "look" && w.server.facts.who === "connected" && slow-- > 0 ? w.server.look().replace("who=connected", "who=connecting").replace(/^device=.*$/m, "device=") : null;
    expect(await w.add(), w.drawn(80)).toBe(0);
    expect(slow).toBeLessThan(1);
    expect(w.server.started).toBe(1);
    expect(w.trusted).toEqual(["sam@build-box"]);
  });

  it("is known by the hub in its settings where another computer added it and sudo asks for a password", async () => {
    for (const device of ["dev_1", "dev_7"]) {
      const w = world({ ...(ways[0] as Way), set: (v) => known(v, { root: "password", docker: "refused", container: "running", who: "connected", device, hub_there: HUB.slice(8) }) });
      w.record = { done: {} };
      w.hub.server!.state = "ready";
      w.server.settings = { LUNAFOLD_ROUTER_URL: HUB };
      const mine = device === "dev_1";
      // The other one was in this hub before, and the hub has a new one now: it comes in as one more.
      expect(await w.add(), w.drawn(80)).toBe(0);
      expect([w.server.started, w.hub.codes.length, w.logins.length]).toEqual(mine ? [0, 0, 1] : [1, 1, 1]);
      expect(w.hub.servers.map(({ name }) => name)).toEqual(mine ? ["build-box"] : ["build-box", "build-box 2"]);
      expect(w.record.own?.deviceId).toBe(w.hub.servers.at(-1)?.deviceId);
    }
  });
});

describe("a server whose id a look cannot tell", () => {
  /** sudo asks for a password there, so Docker tells a look nothing. The hub has `dev_1`. */
  function blind(device: string, more: Record<string, string> = {}): World {
    const facts = { root: "password", docker: "refused", container: "running", who: "connected", device, hub_there: HUB.slice(8), ...more };
    const w = world({ ...(ways[0] as Way), set: (v) => known(v, facts) });
    w.record = { done: {} };
    w.hub.server!.state = "ready";
    w.env = { ANTHROPIC_API_KEY: KEY };
    return w;
  }

  it("gets no key of the owner before it has told it", async () => {
    // Its settings name this hub, as anybody can write there. It is another server, so it comes in as one more.
    const other = blind("dev_7");
    expect(await other.add({ key: true }), other.drawn(80)).toBe(0);
    const sent = other.calls.flatMap((c) => (c.stdin?.startsWith("umask 077") ? [c.stdin] : []));
    expect(sent.map((s) => [s.includes(KEY), s.includes("LUNAFOLD_ENROLL_CODE")])).toEqual([[false, false], [true, true]]);
    expect(other.hub.servers.map(({ deviceId, name }) => [deviceId, name])).toEqual([["dev_1", "build-box"], [other.record.own?.deviceId, "build-box 2"]]);

    const mine = blind("dev_1");
    expect(await mine.add({ key: true }), mine.drawn(80)).toBe(0);
    expect(mine.server.settings.ANTHROPIC_API_KEY).toBe(KEY);
    expect(mine.server.settings).not.toHaveProperty("LUNAFOLD_ENROLL_CODE");
    expect(mine.hub.codes).toEqual([]);
    expect(mine.record.own?.deviceId).toBe("dev_1");
  });

  it("is not the hub's server when it never tells it", async () => {
    const w = blind("dev_1");
    w.server.mute = true;
    w.env = {};
    w.server.says = (what) => (what === "install" ? "step=password\r\nstep=start\r\nwho=\r\ndevice=\r\noutcome=done\r\n" : null);
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe(halfWay);
    expect(w.logins).toEqual([]);
    expect(w.text()).not.toContain("connected to your hub");
  });

  it("has lost its key when the hub does not know it any more, and when its settings are gone", async () => {
    const lost = "Your hub knows build-box, but this server lost its key. Remove build-box on your dashboard, then add it again.";
    for (const [files, installs] of [["yes", true], ["no", false]] as const) {
      const w = blind("", { files });
      w.hub.server!.state = "offline";
      w.server.id = null;
      w.env = {};
      w.record = { own: { mode: "ssh", host: "sam@build-box", deviceId: "dev_1", signIn: "confirmed" }, done: { machineSecrets: 1 } };
      expect(await w.add()).toBe(1);
      expect(w.lines().at(-1)).toBe(lost);
      expect(w.calls.some((c) => c.terminal)).toBe(installs);
      expect(w.logins).toEqual([]);
    }
  });
});

describe("the sign-in where sudo asks for a password", () => {
  const passwords = (w: World): number => w.events.filter((e) => e.text.startsWith("[sudo]")).length;

  it("opens in the call of the install, so sudo asks once", async () => {
    for (const docker of ["missing", "refused"]) {
      const w = world({ ...(ways[0] as Way), set: (v) => void Object.assign(v.server.facts, { root: "password", docker }) });
      w.signIns = [false];
      expect(await w.add(), w.drawn(80)).toBe(0);
      expect([passwords(w), w.logins]).toEqual([1, ["claude in the install"]]);
      expect(w.lines().slice(-4)).toEqual([
        "build-box is connected to your hub.",
        "Sign in to Claude on build-box",
        "build-box is connected. One thing is left, the sign-in to Claude. This opens it:",
        "npx lunafold add sam@build-box",
      ]);
      // That command, now that the hub has the server: the look cannot tell the id there, the install does.
      expect(await w.add(), w.drawn(80)).toBe(0);
      expect([passwords(w), w.logins.length, w.server.started]).toEqual([1, 2, 1]);
      expect(w.lines().at(-1)).toBe(SAYS.projects);
      whole(w, ways[0] as Way);
    }
  });

  it("opens there only once the server is known to be one of the hub's, and for no API key", async () => {
    const facts = { root: "password", docker: "refused", container: "running", who: "connected", device: "dev_7", hub_there: HUB.slice(8) };
    const other = world({ ...(ways[0] as Way), set: (v) => known(v, facts) });
    other.hub.server!.state = "ready";
    expect(await other.add(), other.drawn(80)).toBe(0);
    expect([other.logins, other.hub.codes.length]).toEqual([["claude in the install"], 1]);
    expect(other.lines().indexOf("Sign in to Claude on build-box")).toBeGreaterThan(-1);
    expect(other.lines().join("\n")).toContain("build-box 2 is connected, in ");

    const key = world({ ...(ways[1] as Way), set: (v) => void ((v.env = { ANTHROPIC_API_KEY: KEY }), (v.server.facts.root = "password")) });
    expect(await key.add({ key: true })).toBe(0);
    expect([key.logins, key.calls.some((c) => c.args.join(" ").includes("--sign-in"))]).toEqual([[], false]);
  });
});

describe("the sign-in", () => {
  it("is asked for on a new server at the address of an older one, also after Ctrl-C", async () => {
    const w = world(ways[0] as Way);
    await w.add();
    expect(w.record.own).toMatchObject({ deviceId: "dev_1", signIn: "confirmed" });
    // Removed on the dashboard, and made new.
    const again = world(ways[0] as Way);
    again.record = w.record;
    let lines = 0;
    again.before = (what) => void (what === "line" && ++lines === 2 && again.stop.abort());
    expect(await again.add()).toBe(130);
    expect(again.record.own).toMatchObject({ signIn: "wanted" });
    expect(again.record.own?.deviceId).toBeUndefined();
    again.before = null;
    expect(await again.add(), again.drawn(80)).toBe(0);
    expect(again.logins).toEqual(["claude sam@build-box"]);
    whole(again, ways[0] as Way);
  });

  it("is asked for again once it has ended there", async () => {
    const w = world(ways[0] as Way);
    await w.add();
    w.server.signedIn = [];
    w.logins = [];
    expect(await w.add()).toBe(0);
    expect(w.logins).toEqual(["claude sam@build-box"]);
    expect(w.lines()).not.toContain("build-box is connected, and nothing is missing.");
    expect(w.server.started).toBe(1);
  });

  it("is waited for in the hub, and not for ever", async () => {
    for (const [hears, at, most] of [[6_000, 6_000, 6_000 + DEFAULTS.cliPollIntervalMs + 1_000], [Infinity, DEFAULTS.addSignInSeenMs, DEFAULTS.addSignInSeenMs + 10_000]] as const) {
      const w = world(ways[0] as Way);
      w.hub.hears = hears;
      expect(await w.add()).toBe(0);
      const took = w.clock.time - (w.server.signedIn[0]?.at ?? 0);
      expect(took).toBeGreaterThanOrEqual(at);
      expect(took).toBeLessThan(most);
      expect(w.lines().at(-1)).toBe(SAYS.projects);
    }
  });
});

describe("the hub", () => {
  const ADD = "add_01mc4y8n7q2r5s8t1v4w7x0y3z";
  const fails = (at: "image" | "start", outcome: string) => (w: World) => void (w.server.ends = { at, outcome, reason: "no space left on device" });
  it.each<[string, (w: World) => void, number, boolean]>([
    ["hears of a download that broke", fails("image", "image_failed"), 1, true],
    ["hears of a start that failed", fails("start", "start_failed"), 1, true],
    ["hears of work that ended with its terminal", (w) => (Object.assign(w.server.facts, { root: "password" }), void (w.server.cuts = [2])), 1, true],
    ["hears nothing when no code was made", (w) => void (w.answers = ["no"]), 1, false],
    ["hears nothing after Ctrl-C: the server goes on", (w) => void (w.before = (what) => void (what === "line" && w.stop.abort())), 130, false],
    ["hears nothing when the connection is lost", (w) => void ((w.server.cuts = [3]), (w.before = (what) => void (what === "sleep" && (w.server.away = 9)))), 1, false],
    ["hears nothing while the server is on its way", (w) => void (w.hub.takes = 3_600_000), 1, false],
    // Another computer can have been quicker with the same server, and then nobody uses this code any more.
    ["hears that all is well", () => undefined, 0, true],
  ])("%s", async (_, set, status, told) => {
    const w = world(ways[0] as Way);
    set(w);
    expect(await w.add(), w.drawn(80)).toBe(status);
    expect(w.hub.stopped).toEqual(told ? [ADD] : []);
  });

  it("does not steer this screen with a name that somebody else gave its server", async () => {
    const w = world(ways[0] as Way);
    w.hub.server = { deviceId: "dev_9", name: "gpu\u001b[2J\u202e`box`", state: "offline" };
    w.record = { own: { mode: "ssh", host: "sam@build-box", deviceId: "dev_9" }, done: {} };
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe("Your hub knows gpubox, but this server lost its key. Remove gpubox on your dashboard, then add it again.");
  });
});

it("shows only the last part of why a download broke", async () => {
  const w = world(ways[0] as Way);
  w.server.ends = { at: "image", outcome: "image_failed", reason: "failed to resolve reference ghcr.io/a/b@sha256:1f: dial tcp 127.0.0.1:443: connect: connection refused" };
  expect(await w.add()).toBe(1);
  expect(w.lines().at(-1)).toBe("The download of Lunafold stopped: connection refused. Add the server again to go on.");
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
    expect(w.events.filter((e) => e.kind === "ask").map((e) => e.text)).toEqual([SAYS.agree_again]); // for the folder, and not for Docker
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

describe("the yes to the whole folder", () => {
  const gets = "build-box gets all your projects (31 projects, 2.1 GB), without their .env values. Private projects stay where they are.";
  /** A server that this hub had before anybody was asked, or whose yes ended. */
  const waiting = (w: World): void => {
    Object.assign(w.server.facts, { docker: "sudo", image: "yes", container: "running", files: "yes", volumes: "yes", version: "0.2.0", who: "connected", device: "dev_1" });
    w.hub.server = { deviceId: "dev_1", name: "build-box", state: "ready", waitsForYes: true };
    w.server.signedIn = [{ agent: "claude", at: 0 }];
    w.record = { own: { mode: "ssh", host: "sam@build-box", deviceId: "dev_1", signIn: "confirmed" }, done: { machineSecrets: 1 } };
  };
  const ready = { docker: "ok", image: "no", container: "none", volumes: "no" };

  it("is asked for before anything is installed, and a no changes nothing", async () => {
    const w = new World();
    Object.assign(w.server.facts, ready);
    w.answers = ["no"];
    expect(await w.add()).toBe(1);
    expect(w.lines()).toContain(gets);
    expect(w.lines().at(-1)).toBe("Nothing changed on build-box.");
    expect([w.hub.codes, w.server.started, w.server.dockerInstalls]).toEqual([[], 0, 0]);
  });

  it("is said by --yes, and without it nobody at the terminal ends the add", async () => {
    const w = new World();
    Object.assign(w.server.facts, ready);
    w.terminal = false;
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe("This needs your yes, and there is no terminal to say it on. Add --yes to the command.");
    expect(w.server.started).toBe(0);
    expect(await w.add({ yes: true })).toBe(0);
    expect(w.lines()).toContain(gets);
    expect(w.server.started).toBe(1);
  });

  it("is one question together with Docker", async () => {
    const w = new World();
    w.answers = [""];
    expect(await w.add()).toBe(0);
    expect(w.events.filter((e) => e.kind === "ask")).toHaveLength(1);
    expect(w.lines()).toContain(gets);
  });

  it("goes to the hub for a server that waits, and nothing is installed again", async () => {
    const w = new World();
    waiting(w);
    expect(await w.add()).toBe(0);
    expect([w.hub.yeses, w.server.started]).toEqual([["dev_1"], 0]);
    expect(w.lines()).toContain(gets);
    // The next add asks nothing.
    expect(await w.add()).toBe(0);
    expect([w.hub.yeses.length, w.events.filter((e) => e.kind === "ask").length]).toEqual([1, 0]);
  });

  it("a no leaves a server waiting", async () => {
    const w = new World();
    waiting(w);
    w.answers = ["no"];
    expect(await w.add()).toBe(1);
    expect([w.hub.yeses, w.server.started]).toEqual([[], 0]);
    expect(w.hub.server?.waitsForYes).toBe(true);
  });

  it("is not asked for where the projects have no room, and both numbers are said", async () => {
    const w = new World();
    Object.assign(w.server.facts, { ...ready, disk_free_mb: "4800" }); // 5.0 GB, of which 40 % are 2.0
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-1)).toBe(
      "build-box has too little room: your projects are 2.1 GB, and it has 5.0 GB free, of which Lunafold fills at most 40 %. Free some space or take a bigger disk, then add it again.",
    );
    expect([w.hub.codes, w.server.started, w.server.dockerInstalls, w.trace.includes("ask")]).toEqual([[], 0, 0, false]);
    w.server.facts.disk_free_mb = "5120"; // 5.4 GB
    expect(await w.add()).toBe(0);
  });

  it("needs a program and a hub that know it", async () => {
    const w = new World();
    w.hub.folder = undefined;
    expect(await w.add()).toBe(1);
    expect(w.lines().at(-2)).toBe("Lunafold on this computer is an older version. Run this, then add the server again:");
    expect(w.server.started).toBe(0);
  });
});
