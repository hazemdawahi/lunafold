// Setup as people get Lunafold (contracts/launch.md): what sleeps in this version is refused at the command line and left
// out of every step, and what an earlier version put on this computer goes, and only that. The other tests here wake it.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { parseAdd } from "../../src/add/args.ts";
import { parseOptions, usage } from "../../src/args.ts";
import { awakeOn } from "../../src/context.ts";
import { main } from "../../src/main.ts";
import { World as AddWorld } from "../add/world.ts";
import { found, look, sam } from "../helpers/sam.ts";
import { HOME, World } from "../helpers/world.ts";
import { JoinWorld } from "../join/world.ts";

const NAMES = ["LUNAFOLD_SESSIONS", "LUNAFOLD_TEST_HOOKS", "LUNAFOLD_AWAKE"];
/** The settings of a person: none, and those that wake something only in a test. */
const SETTINGS: [string, Record<string, string>][] = [
  ["no setting", {}],
  ["LUNAFOLD_AWAKE without the test hooks", { LUNAFOLD_AWAKE: "all" }],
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
    expect(JSON.stringify(w.worker().config)).not.toContain("LUNAFOLD_AWAKE");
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

    // Its account has R2 off: the hub keeps the files itself, and deleting it deletes them.
    const made = new World();
    made.cf.notEntitled = Number.POSITIVE_INFINITY;
    const other = asleep(sam(made));
    await other.init();
    other.prompt.on(/^Remove /, true);
    await other.uninstall();
    expect(other.prompt.asked.join("\n")).not.toContain("hooks");
    expect(other.output()).toContain("That deletes the files and history in it too, at once.");
    expect(other.output()).not.toMatch(SLEEPS);
  });
});

describe("a server", () => {
  const HOME_NETWORK = { home_ip: "192.168.1.20/24", home_gateway: "aa:bb:cc:dd:ee:01" };
  const installs = (w: AddWorld) => w.calls.flatMap((c) => c.stdin ?? []).filter((s) => s.includes("--env-stdin"));

  it("on this computer's own network is told of no start, and no driver is asked for or named", async () => {
    const w = asleep(new AddWorld());
    w.sessions = false;
    Object.assign(w.server.facts, HOME_NETWORK);
    w.networks.add("192.168.1.20/24 aa:bb:cc:dd:ee:01");
    w.server.gpu = { state: "found", needs: "driver toolkit" };
    w.answers = ["", ""];
    expect(await w.add()).toBe(0);
    expect(installs(w).length).toBeGreaterThan(0);
    expect(installs(w).join("\n")).not.toMatch(/ --(at-home|gpu|sign-in)\b/);
    expect(w.lines().join("\n")).not.toMatch(/driver|NVIDIA's license|--gpu|stop and start/);
  });

  it("whose card works is set up without a question for it", async () => {
    const w = asleep(new AddWorld());
    w.sessions = false;
    Object.assign(w.server.facts, { docker: "sudo", image: "no", container: "none", volumes: "no" });
    w.server.gpu = { state: "found", needs: "toolkit" };
    expect(await w.add()).toBe(0);
    expect(w.events.filter((e) => e.kind === "ask")).toEqual([]);
    expect(installs(w).join("\n")).not.toMatch(/ --(no-)?gpu\b/);
  });
});
