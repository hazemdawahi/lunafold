// Setup as people get Lunafold (contracts/launch.md): what sleeps in this version is refused at the command line and left
// out of every step, and what an earlier version put on this computer goes, and only that. The other tests here wake it.
// The screens that people see are texts/launch-*.txt: read them there. Those of a second computer and of a server with each
// of their stops are ../join/transcripts/launch-*.txt and ../add/transcripts/launch-*.txt, those of a PC come from ../windows.
import { readdirSync, readFileSync } from "node:fs";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { parseAdd } from "../../src/add/args.ts";
import { parseOptions, usage } from "../../src/args.ts";
import { awakeOn } from "../../src/context.ts";
import { main } from "../../src/main.ts";
import { DOCKER_START } from "../../src/add/words.ts";
import { World as AddWorld } from "../add/world.ts";
import type { RoomCheck } from "../../src/contract.ts";
import { FakeFs } from "../helpers/fake-fs.ts";
import { LinuxPc } from "../helpers/linux-pc.ts";
import { found, look, sam } from "../helpers/sam.ts";
import { saved, type Terminal } from "../helpers/saved.ts";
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

/** A screen as a person has it. Nothing of what sleeps is on it, and no hook is made. */
const screen = (name: string, run: (t: Terminal) => Promise<unknown>) =>
  saved(`launch-${name}`, async (t) => {
    await run(asleep(t));
    expect(t.hooksInstalled).toBe(0);
  });

describe("the screens", () => {
  const DEV = `${HOME}/dev`;
  const GB = 1e9;
  /** The next run stands under this one in the text. */
  const both = async (t: Terminal, next: () => Promise<unknown>): Promise<void> => {
    const { text } = t;
    await next();
    t.text = text + t.text;
  };
  /** Another computer with the same account at Cloudflare, and nothing of Lunafold on it. */
  const anotherMac = (t: Terminal, files: boolean): void => {
    t.keychain.clear();
    t.loaded.clear();
    t.sys = { ...t.sys, hostname: "MacBook-Air.local" };
    const old = t.fs;
    t.fs = new FakeFs();
    t.cf.fs = t.fs;
    t.fs.mkdirSync(files ? `${DEV}/app` : HOME);
    t.fs.mkdirSync("/tmp/fake", 0o777);
    for (const [path, file] of old.files) if (path.startsWith("/pkg/")) t.fs.files.set(path, file);
    for (const [path, mode] of old.dirs) if (path.startsWith("/pkg")) t.fs.dirs.set(path, mode);
    if (!files) [t.cwd, t.firstLook] = [HOME, look([], [found("~/my-workspace", "new")])];
  };

  it("the first computer, a Mac", () =>
    screen("first", async (t) => {
      t.onPath.claude = "/opt/homebrew/bin/claude";
      expect(await t.run()).toBe(0);
      expect(t.text).toContain("Let Claude Code use your other machines");
    }));

  it("the first computer, Linux over SSH", () =>
    screen("first-ssh", async (t) => {
      new LinuxPc(t);
      t.fs.writeSync("/etc/os-release", 'PRETTY_NAME="Ubuntu 24.04.3 LTS"\nNAME="Ubuntu"\nVERSION_ID="24.04"\n');
      Object.assign(t.env, { SSH_CONNECTION: "10.0.0.2 50000 10.0.0.9 22" });
      t.browserHere = false;
      expect(await t.run()).toBe(0);
    }));

  // The yes and the recovery code are pages of the program: setup says the same with each of them.
  it.each([
    ["second", false],
    ["second-with-files", true],
  ])("one more computer with the same command: %s", (name, files) =>
    screen(name, async (t) => {
      await t.run();
      anotherMac(t, files);
      expect(await t.run()).toBe(0);
      expect([...t.router.deployments.values()].map((d) => d.list?.size)).toEqual([2]);
    }));

  it("not everything fits, and one project stays here", () =>
    screen("no-room", async (t) => {
      const room = (kept: string[]): RoomCheck => {
        const all = [["video", 6.1 * GB], ["search-model/data", 1.2 * GB], ["shop", 0.5 * GB]] as const;
        const here = all.filter(([path]) => !kept.includes(`${DEV}/${path}`));
        const bytes = here.reduce((n, [, size]) => n + size, 0);
        const waiting = here.filter(([path]) => path === "video").map(([path, size]) => ({ path, bytes: size }));
        const projects = here.map(([path, size]) => ({ path, files: 100, bytes: size }));
        return { files: 300, bytes, roomBytes: 3 * GB, storage: "do", fits: bytes <= 3 * GB, git: true, projects, more: 0, waiting, waitingMore: 0, tooLarge: [], tooLargeMore: 0, left: [], leftMore: 0 };
      };
      t.rooms.set(DEV, room);
      t.projects.set(DEV, { projects: ["video", "search-model/data", "shop"].map((path) => ({ path, name: path, lastUsedAt: null })), more: 0, complete: true });
      t.prompt.on(/Send what fits: go/, "1");
      expect(await t.run()).toBe(0);
      expect(t.keptHere).toEqual([`${DEV}/video`]);
    }));

  it("set up already, and an update of this computer and its hub", async () => {
    await screen("again", async (t) => {
      await t.run();
      expect(await t.run()).toBe(0);
    });
    await screen("update", async (t) => {
      await t.run();
      t.publish("0.5.0");
      expect(await t.run()).toBe(0);
    });
  });

  it("cut at the recovery code, and the same command goes on", () =>
    screen("cut", async (t) => {
      await t.cut("at the code");
      await both(t, async () => expect(await t.run()).toBe(0));
    }));

  it.each<[string, (t: Terminal) => void]>([
    ["no-network", (t) => void (t.cf.online = false)],
    ["no-allow", (t) => void (t.cf.loginEnds = [{ end: "timed_out" }])],
    ["no-upload", (t) => void (t.cf.failDeploys = 99)],
    ["nobody", (t) => void t.trustSays.push({ ok: false, code: "nobody", what: "Nobody answered. Nothing was changed.", fix: "run npx lunafold again" })],
    ["wsl", (t) => (new LinuxPc(t), void (t.sys = { ...t.sys, osRelease: "6.6.87.2-microsoft-standard-WSL2" }))],
  ])("a first run that stops: %s", (name, breaks) =>
    screen(`stop-${name}`, async (t) => {
      breaks(t);
      expect(await t.run()).toBe(1);
      expect(t.loaded.size).toBe(0);
    }));

  it.each<[string, number, (t: Terminal) => void]>([
    ["hub-gone", 1, (t) => t.cf.workers.clear()],
    ["not-seen", 0, (t) => void (t.online = () => false)],
    ["no-right", 0, (t) => void (t.mayNotRead = true)],
    ["key-locked", 1, (t) => void (t.wrong = "locked")],
    ["key-gone", 0, (t) => (t.keychain.clear(), void (t.wrong = "key"))],
    ["copied", 0, (t) => void (t.wrong = "copied")],
  ])("a computer that is set up, and something is wrong: %s", (name, status, breaks) =>
    screen(`wrong-${name}`, async (t) => {
      await t.run();
      breaks(t);
      expect(await t.run()).toBe(status);
    }));

  it("--recover", () =>
    screen("recover", async (t) => {
      await t.run();
      anotherMac(t, false);
      expect(await t.run("init", "--recover")).toBe(0);
      expect(t.text).toContain("Your files download in the background.");
    }));

  it("an uninstall, plain and with --purge, on the first computer and on one that joined", async () => {
    for (const [name, flags, joined] of [["uninstall", [], false], ["uninstall-purge", ["--purge"], false], ["uninstall-second", [], true]] as const) {
      await screen(name, async (t) => {
        t.onPath.claude = "/opt/homebrew/bin/claude";
        await t.run();
        if (joined) {
          anotherMac(t, false);
          await t.run();
        }
        t.fs.writeSync(`${HOME}/.lunafold/kept/files/2026-12-30/a.txt`, "older");
        t.prompt.on(/^Remove /, true);
        expect(await t.run("uninstall", ...flags)).toBe(0);
        expect(t.fs.text(`${HOME}/.lunafold/kept/files/2026-12-30/a.txt`)).toBe("older");
        t.text = `${`${t.prompt.asked.at(-1)} y`.replace(new RegExp(`(.{1,${t.columns}})(?: |$)`, "g"), "$1\n")}${t.text}`;
      });
    }
  });

  const dir = new URL("texts/", import.meta.url);
  const texts = readdirSync(dir).filter((name) => name.startsWith("launch-"));
  it("are saved", () => expect(texts.length).toBeGreaterThanOrEqual(40));
  it.each(texts)("%s: no word of what sleeps, and none of our own", (name) => {
    const words = readFileSync(new URL(name, dir), "utf8").replace(/https:\/\/\S+/g, "").replace(/\s+/g, " ");
    // Of an earlier version's conversations only the uninstall tells: they can be in the hub alone.
    expect(words.replaceAll("any conversations of an earlier version", "")).not.toMatch(SLEEPS);
    // The one line of an agent that is on this computer: how it gets Lunafold's tools, and loses them.
    const own = words.replace(/Let Claude Code use your other machines: `claude mcp add [^`]*`|If you gave Claude Code Lunafold's tools, take them away: `claude mcp remove [^`]*`/g, "");
    expect(own).not.toMatch(/\bclaude|codex|\bsessions?\b|\breply\b|\brouter\b|\blaptop\b|\blease\b/i);
  });
});
