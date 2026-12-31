// Setup as people get Lunafold (contracts/launch.md): what sleeps in this version is refused at the command line and left
// out of every step, and what an earlier version put on this computer goes, and only that. The other tests here wake it.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { parseAdd } from "../../src/add/args.ts";
import { parseOptions, usage } from "../../src/args.ts";
import { awakeOn } from "../../src/context.ts";
import { main } from "../../src/main.ts";
import { DOCKER_START } from "../../src/add/words.ts";
import { World as AddWorld } from "../add/world.ts";
import { found, look, sam } from "../helpers/sam.ts";
import { freshFlyAnswers, HOME, World } from "../helpers/world.ts";
import { JoinWorld } from "../join/world.ts";

const NAMES = ["LUNAFOLD_SESSIONS", "LUNAFOLD_TEST_HOOKS", "LUNAFOLD_AWAKE"];
/** The settings of a person: none, and those that wake something only in a test. */
const SETTINGS: [string, Record<string, string>][] = [
  ["no setting", {}],
  ["LUNAFOLD_AWAKE without the test hooks", { LUNAFOLD_AWAKE: "all" }],
  ["LUNAFOLD_SESSIONS without the test hooks", { LUNAFOLD_SESSIONS: "on" }],
  ["the test hooks alone", { LUNAFOLD_TEST_HOOKS: "1" }],
];
const asleep = <W extends { env: Record<string, string | undefined> }>(w: W, env: Record<string, string> = {}): W => {
  for (const name of NAMES) delete w.env[name];
  Object.assign(w.env, env);
  return w;
};
const START_KEY = "LUNAFOLD_START_KEY_SECRET";
const SLEEPS = /hook|conversation|\bFly\b|WebDAV|\/dav|start key|starts? the server|graphics|driver/i;

describe.each(SETTINGS)("the doors, with %s", (_, env) => {
  beforeEach(() => {
    for (const name of NAMES) vi.stubEnv(name, env[name]);
  });
  afterEach(() => void vi.unstubAllEnvs());
  const awake = () => awakeOn({ io: { sys: process } });

  it.each([
    [["init", "--fly-plan", "paid"], "Unknown option '--fly-plan'"],
    [["init", "--region", "fra"], "Unknown option '--region'"],
    [["init", "--machine", "fly"], "--machine"],
    [["init", "--adapter", "x"], "Unknown option '--adapter'"],
    [["uninstall", "--region", "fra"], "Unknown option '--region'"],
  ])("npx lunafold %j ends with status 2 and touches nothing", async (argv, says) => {
    const words: string[] = [];
    const makeIo = vi.fn();
    expect(await main(argv, { root: "/nowhere", makeIo, write: (s) => void words.push(s), installSignalHandlers: false })).toBe(2);
    expect(words.join("")).toContain(says);
    expect(words.join("")).not.toMatch(/fly,|fly or|\bFly\b/);
    expect(makeIo).not.toHaveBeenCalled();
  });

  it.each([["--gpu"], ["--key"]])("npx lunafold add %s is no option", (option) => {
    const answer = parseAdd(["sam@build-box", option], false, awake());
    expect(answer).toMatchObject({ status: 2 });
    expect((answer as { text: string }).text).toContain(option);
  });

  it("the helps name none of it, and what stays is there", () => {
    const add = parseAdd(["--help"], false, awake()) as { text: string; status: number };
    expect(add.status).toBe(0);
    expect(add.text).toContain("  --no-gpu ");
    expect(add.text).not.toMatch(/^ *--(gpu|key)\b/m);
    expect(usage(false)).not.toMatch(/fly|--region|--adapter|hook/i);
    expect(parseOptions(["--machine", "own"], false, awake()).machine).toBe("own");
    expect(parseAdd(["sam@build-box", "--no-gpu"], false, awake())).toMatchObject({ gpu: false });
  });
});

describe("a new computer", () => {
  it.each(SETTINGS)("gets no hook, no start key and no word of what sleeps, with %s", async (_, env) => {
    const w = asleep(sam(), env);
    await w.init();
    expect(w.status).toBe(0);
    expect([w.hooksInstalled, w.hooksUninstalled]).toEqual([0, 0]);
    expect(w.state().done).not.toHaveProperty("hooks");
    expect(w.worker().secrets).not.toHaveProperty(START_KEY);
    expect(JSON.stringify(w.worker().config)).not.toMatch(/LUNAFOLD_(AWAKE|SESSIONS)/);
    expect(w.output()).not.toMatch(SLEEPS);
    // Again: still nothing.
    w.out.length = 0;
    await w.init();
    expect([w.hooksInstalled, w.hooksUninstalled]).toEqual([0, 0]);
    expect(w.output()).not.toMatch(SLEEPS);
  });

  it("on the owner's own address hears nothing of apps for files", async () => {
    const w = asleep(new World());
    w.cf.zones.set("zone1", { name: "example.com", alwaysHttps: false });
    await w.init(["--domain", "files.example.com"]);
    expect(w.output()).not.toMatch(SLEEPS);
  });

  it("that joins gets its files, and no hook", async () => {
    const w = asleep(new JoinWorld());
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain("Your files download in the background.");
    expect(w.said).not.toMatch(SLEEPS);
    expect([w.hooksInstalled, w.hooksUninstalled]).toEqual([0, 0]);
  });
});

describe("a computer of an earlier version", () => {
  /** With its hooks and a start key's secret. */
  const earlier = async (): Promise<World> => {
    const w = sam(new World(), { seen: look(undefined, [found("~/dev", "here", 1)]) });
    await w.init();
    expect(w.hooksInstalled).toBe(1);
    asleep(w).out.length = 0;
    return w;
  };

  it("loses its hooks with the next run, once, and nothing else", async () => {
    const w = await earlier();
    const secret = w.worker().secrets[START_KEY];
    expect(secret).toBeTruthy();
    const files = [...w.fs.files.keys()].sort();
    await w.init();
    expect([w.hooksInstalled, w.hooksUninstalled]).toEqual([1, 1]);
    expect(w.state().done).not.toHaveProperty("hooks");
    // The keys that the hub keeps for the servers stay readable.
    expect(w.worker().secrets[START_KEY]).toBe(secret);
    expect(files.filter((f) => !w.fs.files.has(f))).toEqual([]);
    await w.init();
    expect(w.hooksUninstalled).toBe(1);
  });

  it("loses them too where only the program knows of them", async () => {
    const w = await earlier();
    const state = w.state() as { done: Record<string, unknown> };
    delete state.done.hooks;
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify(state), 0o600);
    const config = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "") as object;
    w.fs.writeSync(`${HOME}/.lunafold/config.json`, JSON.stringify({ ...config, hooks: { installed: true } }), 0o600);
    await w.init();
    expect(w.hooksUninstalled).toBe(1);
  });

  it("hears it when they cannot go, and the next run tries again", async () => {
    const w = await earlier();
    w.withoutTools = () => {
      throw new Error("lunafold hooks uninstall failed (exit 1).");
    };
    await w.init();
    expect(w.output()).toContain("The hooks for Claude Code of an earlier version are still there.");
    expect(w.state().done).toHaveProperty("hooks");
    w.withoutTools = () => [];
    await w.init();
    expect(w.state().done).not.toHaveProperty("hooks");
  });

  it("is taken off whole by an uninstall, which names the hooks only where there are some", async () => {
    const w = await earlier();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.prompt.asked.join("\n")).toContain("hooks");
    expect(w.hooksUninstalled).toBe(1);
    // A conversation of an earlier version can be in the hub alone, and nothing shows it there.
    const all = "files, their older versions, and any conversations of an earlier version";
    expect(w.output()).toContain(`(this deletes your synced ${all} there):`);

    // Its account has R2 off: the hub keeps the files itself, and deleting it deletes them.
    const made = new World();
    made.cf.notEntitled = Number.POSITIVE_INFINITY;
    const other = asleep(sam(made));
    await other.init();
    other.prompt.on(/^Remove /, true);
    await other.uninstall();
    expect(other.prompt.asked.join("\n")).not.toContain("hooks");
    expect(other.output()).toContain(`That deletes the ${all} in it too, at once.`);
    expect(other.output().replaceAll(all, "")).not.toMatch(SLEEPS);
  });

  it("hears at each update that nothing stops its server at Fly.io any more, and only where there is one", async () => {
    const w = freshFlyAnswers(new World());
    await w.init(["--plan", "paid"]);
    const { name } = w.flyApp();
    asleep(w).out.length = 0;
    await w.init();
    expect(w.output()).toContain("Nothing stops your server at Fly.io any more, so it goes on and costs money.");
    expect(w.output()).toContain(`fly apps destroy ${name}`);

    const without = await earlier();
    await without.init();
    expect(without.output()).not.toContain("Fly.io");
  });
});

describe("a server", () => {
  const HOME_NETWORK = { home_ip: "192.168.1.20/24", home_gateway: "aa:bb:cc:dd:ee:01" };
  const installs = (w: AddWorld) => w.calls.flatMap((c) => c.stdin ?? []).filter((s) => s.includes("--env-stdin"));
  const DOCKER = { docker: "sudo", image: "no", container: "none", volumes: "no" };
  /** A server that a person adds, and what is there. */
  const person = (facts: Record<string, string>): AddWorld => {
    const w = asleep(new AddWorld());
    w.sessions = false;
    Object.assign(w.server.facts, facts);
    return w;
  };

  it("on this computer's own network is told of no start, and no driver is asked for or named", async () => {
    const w = person({ ...DOCKER, ...HOME_NETWORK });
    w.networks.add("192.168.1.20/24 aa:bb:cc:dd:ee:01");
    w.server.gpu = { state: "found", needs: "driver toolkit" };
    expect(await w.add()).toBe(0);
    expect(installs(w).length).toBeGreaterThan(0);
    expect(installs(w).join("\n")).not.toMatch(/ --(at-home|install-docker|sign-in)\b/);
    expect(w.lines().join("\n")).not.toMatch(/driver|NVIDIA's license|--gpu|stop and start/);
  });

  it("whose card works is set up without a question for it", async () => {
    const w = person(DOCKER);
    w.server.gpu = { state: "found", needs: "toolkit" };
    expect(await w.add()).toBe(0);
    expect(w.events.filter((e) => e.kind === "ask")).toEqual([]);
  });

  it("without Docker is changed by its owner alone: the add names each command, waits and goes on by itself", async () => {
    // What install.sh says while it installs and starts none (contracts/machine.md §6.3).
    const w = person({ docker: "missing", outcome: "docker_by_hand" });
    const { facts } = w.server;
    const since = w.clock.time;
    w.before = () => {
      const minutes = (w.clock.time - since) / 60_000;
      if (minutes > 10 && facts.outcome !== undefined) {
        Object.assign(facts, DOCKER);
        delete facts.outcome;
      } else if (minutes > 2 && facts.docker === "missing") facts.docker = "stopped";
    };
    expect(await w.add()).toBe(0);
    const said = w.lines().join("\n");
    expect(said).toContain("Docker is missing. This installs it:");
    expect(said).toContain("ssh -t sam@build-box 'sudo apt-get update && sudo apt-get install -y docker.io'");
    expect(said).toContain(DOCKER_START.line);
    expect(said).toContain(`ssh -t sam@build-box '${DOCKER_START.command}'`);
    expect(w.events.filter((e) => e.kind === "ask")).toEqual([]);
    expect([installs(w).length, w.server.dockerInstalls, w.server.started]).toEqual([1, 0, 1]);
    expect(installs(w).join("\n")).not.toContain("--install-docker");
  });

  it("whose card was left alone gets it back with a plain add, and stays so with --no-gpu", async () => {
    for (const [typed, sent] of [[undefined, 1], [false, 0]] as const) {
      const w = person(DOCKER);
      w.server.gpu = { state: "found", needs: "" };
      expect(await w.add({ gpu: false })).toBe(0);
      expect(installs(w).join("\n")).toMatch(/ --no-gpu\b/);
      w.hub.gpu = [{ after: 0, is: { state: "off", reason: "turned_off", maker: "nvidia", card: "NVIDIA L4", count: 1, line: "Left alone.", at: 5 } }];
      expect(await w.add(typed === undefined ? {} : { gpu: typed })).toBe(0);
      expect(installs(w).filter((s) => / --gpu\b/.test(s)).length, String(typed)).toBe(sent);
      expect(installs(w).length).toBe(sent);
    }
  });
});
