// What Lunafold promises, as one story that a person can follow with a terminal and files, and nothing else. First with git
// and an agent: a file that is not committed is edited on the MacBook, it is on the PC, the server has the same project, an
// agent runs the tests there and starts a training on the PC, the laptop closes, and the results are in its folder when it
// opens again. Then the same with an ordinary folder, on two computers without Claude Code: the MacBook has a git that only
// says that it is not there, as a Mac without Apple's tools has it, and the PC has none at all.
//
// The PC joins with setup's own `npx lunafold join`. With LUNAFOLD_E2E_RELEASE every program, that setup and the hub come out
// of a packed release (src/release.ts). What is played: the agent (a small MCP client), the graphics card (an nvidia-smi on the
// PC's PATH), the training (fixtures/learn.py), the lid: the laptop's program is killed, and its line with it, and the owner
// at his terminals: he types the six digits' yes where a person would. The server stands in his list of machines from the
// start (app/cmd/fake-owner), and no SSH brings it in. The first computer of an empty account is in setup/test/clean/run.mjs.
//
// Each test says one promise. They build on each other, but one that is red leaves the next ones their chance.
import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { GIB, noise, SaidDisk } from "../src/big-files.ts";
import { type Laptop, runOnce } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { harnessEnv } from "../src/paths.ts";
import { bigFilesOn, position } from "../src/position.ts";
import { packedRelease } from "../src/release.ts";
import { CONFLICT_COPY, sha256 } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { LAPTOP_NAME, MACHINE_NAME, startStack, type Stack } from "../src/stack.ts";
import { type Stubs, writeStubs } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const LEARN = fileURLToPath(new URL("fixtures/learn.py", import.meta.url));
/** Setup makes a name out of the host name: a space becomes a dash. */
const PC = "My-PC";
const CARD = "GPU 0: NVIDIA GeForce RTX 4090 (UUID: GPU-played)";
const SYNC_MS = 60_000;
const LONG_MS = 5 * 60_000;
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
const CLOSE = "You can close this computer.";
const WAITS = `Changes made elsewhere wait on ${PC} while it runs.`;
const HOME_NOW = /The results that git does not ignore are in your folder\./;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;

if (gate.binaries === null) it.skip(`the demonstration waits for: ${gate.missing.join("; ")}`, () => {});

const disk = new SaidDisk(join(env.stateDir, `disk-demo-${process.pid}`));
/** Every device is told that its disk is large, and looks at its files after seconds and not after minutes. */
const quick = { ...disk.env, LUNAFOLD_TEST_DATA_QUIET_MS: "3000", SHELL: "/bin/bash" };

function put(root: string, path: string, data: string | Buffer): void {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), data);
}

/** The file is there with these bytes; answers how long that took. */
async function arrives(root: string, path: string, data: string | Buffer, timeoutMs = SYNC_MS): Promise<void> {
  const from = Date.now();
  await waitFor(`${path} is in ${root}`, () => (existsSync(join(root, path)) && sha256(readFileSync(join(root, path))) === sha256(data) ? true : undefined), { timeoutMs, intervalMs: 50 });
  console.info(`[demo] ${path} took ${Date.now() - from} ms`);
}

/** Every file below a folder with its bytes, by its path. */
const files = (dir: string): Record<string, string> =>
  !existsSync(dir)
    ? {}
    : Object.fromEntries(
        readdirSync(dir, { recursive: true, withFileTypes: true })
          .filter((e) => e.isFile() && !e.name.startsWith(".lunafold-tmp"))
          .map((e) => join(e.parentPath, e.name))
          .map((at) => [at.slice(dir.length + 1), sha256(readFileSync(at))]),
      );

/** The programs of a computer of its own, first on its PATH, also in the terminal of its owner. */
function programs(dir: string, more: Record<string, string>, without: string[] = []): Stubs {
  const stubs = writeStubs(dir);
  for (const [name, text] of Object.entries(more)) writeFileSync(join(stubs.binDir, name), text, { mode: 0o755 });
  for (const name of without) rmSync(join(stubs.binDir, name));
  return stubs;
}
const PYTHON = { python: '#!/bin/sh\nexec /usr/bin/python3 "$@"\n' };
const terminalOf = (l: Laptop, path = `${l.o.stubs.binDir}:$PATH`): void => writeFileSync(join(l.home, ".bash_profile"), `export PATH="${path}"\n`);

/** Puts every program of this system but git beside those in `bin`, which is then the whole PATH of a computer without git. */
function allButGit(bin: string): void {
  const there = new Set(readdirSync(bin));
  for (const at of ["/usr/bin", "/bin", "/usr/sbin", "/sbin"].flatMap((dir) => readdirSync(dir).map((name) => join(dir, name)))) {
    if (basename(at).startsWith("git") || there.has(basename(at))) continue;
    symlinkSync(at, join(bin, basename(at)));
    there.add(basename(at));
  }
}

/** What people get: nothing that sleeps in this version is awake, and with a packed release the hub is that of the package. */
async function asPeopleGetIt(s: Stack): Promise<void> {
  expect([process.env.LUNAFOLD_E2E_AWAKE ?? "", position, bigFilesOn]).toEqual(["", "off", false]);
  const release = packedRelease(env.stateDir);
  if (release !== null) expect((await s.phone.status()).routerVersion, "the hub is the package's").toBe(release.version);
}

/** `npx lunafold` there: the first computer shows the same six digits, its owner says yes on both, and the folder is linked. */
async function joins(s: Stack, computer: NewComputer): Promise<string> {
  const run = computer.join();
  await run.letInBy(s.laptop!);
  const said = await run.ok();
  await computer.waitConnected();
  return said;
}

/** `lunafold <args>` as its owner types it in a folder of the workspace. */
async function type(l: Laptop, program: string, folder: string, ...args: string[]): Promise<{ code: number | null; text: string }> {
  const { code, stdout, stderr } = await runOnce(program, args, l.env(), "", join(l.spacePath, folder), LONG_MS);
  return { code, text: stdout + stderr };
}

/** The laptop closes: its program goes in one moment, its line with it, and nobody is told. */
async function lidCloses(l: Laptop): Promise<void> {
  l.daemon!.signal("SIGKILL");
  await l.daemon!.wait();
}

/** What the training noted on its machine, where nothing syncs. */
function learned(l: Laptop): { starts: number; steps: number; ended: boolean } {
  const at = join(l.home, "learned.log");
  const words = existsSync(at) ? readFileSync(at, "utf8").split("\n").map((line) => line.split(" ")[0]) : [];
  return { starts: words.filter((w) => w === "start").length, steps: words.filter((w) => w === "step").length, ended: words.includes("end") };
}

/** The training has what it needs, and ends. */
const finishes = (l: Laptop): void => writeFileSync(join(l.home, "finish-learning"), "");

/** It goes on for some steps more. */
async function goesOn(l: Laptop, more: number): Promise<void> {
  const from = learned(l).steps;
  await waitFor("the training goes on", (seen) => {
    seen.value = learned(l);
    return learned(l).steps >= from + more ? true : undefined;
  }, { timeoutMs: SYNC_MS });
}

interface Report {
  steps: number;
  card: string;
  rates: number[];
  sha256: string;
}
/** The report and the model of the training in a folder, which fit to each other. */
function report(folder: string): Report {
  const all = JSON.parse(readFileSync(join(folder, "outputs", "report.json"), "utf8")) as Report;
  expect(sha256(readFileSync(join(folder, "outputs", "model.bin"))), "the model is whole").toBe(all.sha256);
  return all;
}

describe.skipIf(gate.binaries === null)("one folder on a MacBook, a PC and a server, with git and an agent", () => {
  const stack = useStack(() => {
    disk.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopFolder: "dev", laptopRoom: true, laptopEnv: quick, runnerEnv: quick });
  });
  const SHOP = "shop";
  const price = (percent: number): string => `def price(euros):\n    return euros * ${100 - percent} // 100\n`;
  const TESTS = [
    "import unittest", "from price import price", "", "class Sale(unittest.TestCase):", "    def test_twenty_percent_less(self):", "        self.assertEqual(price(50), 40)", "",
    "def tearDownModule():", '    with open("tested.txt", "w") as f:', '        f.write("tested\\n")', "",
  ].join("\n");
  let mac: Laptop;
  let pc: NewComputer;
  let training = "";
  let agent: McpClient | undefined;
  const git = (l: Laptop, ...args: string[]): string =>
    execFileSync("git", ["-c", "user.name=e2e", "-c", "user.email=e2e@example.com", ...args], { cwd: join(l.spacePath, SHOP), env: l.env(), encoding: "utf8" });
  const server = (): string => stack().runner!.spaceRoot(stack().space.davName);
  /** What each of the agent's results has to be named by, in a version that has names for them. */
  const RESULTS = ["outputs/"];

  beforeAll(async () => {
    const s = stack();
    await asPeopleGetIt(s);
    mac = s.laptop!;
    writeFileSync(join(mac.o.stubs.binDir, "python"), PYTHON.python, { mode: 0o755 });
    terminalOf(mac);
    const fresh = join(mac.home, "fresh");
    for (const [path, text] of Object.entries({ "price.py": price(0), "test_price.py": TESTS, "settings.json": '{"rate": 1}\n', ".gitignore": "outputs/\n" })) put(fresh, path, text);
    cpSync(LEARN, join(fresh, "learn.py"));
    renameSync(fresh, join(mac.spacePath, SHOP));
    git(mac, "init", "--quiet", "--initial-branch=main");
    git(mac, "add", ".");
    git(mac, "commit", "--quiet", "-m", "The shop");
    git(mac, "switch", "--quiet", "--create", "spring-sale");
    const stubs = programs(join(s.runDir, "pc-programs"), { ...PYTHON, "nvidia-smi": `#!/bin/sh\necho '${CARD}'\n` });
    pc = s.newComputer(PC, { stubs, env: quick });
    terminalOf(pc);
    await joins(s, pc);
    await serverIsUp(s);
  }, LONG_MS);
  afterAll(() => {
    if (pc !== undefined) finishes(pc); // one that a red test left behind ends too
    if (training !== "") console.info(`[demo] the training was ${training}`);
  });

  it("1 and 2: a file that is edited on the MacBook and not committed is on the PC, and git says the same there", async () => {
    put(mac.spacePath, `${SHOP}/price.py`, price(20));
    put(mac.spacePath, `${SHOP}/notes/idea.md`, "Twenty percent less in spring\n");
    await arrives(pc.spacePath, `${SHOP}/price.py`, price(20));
    await arrives(pc.spacePath, `${SHOP}/notes/idea.md`, "Twenty percent less in spring\n");
    const says = (l: Laptop): string => git(l, "status", "--porcelain", "--branch") + git(l, "log", "--oneline", "--all");
    await waitFor("git says the same on both", (seen) => {
      try {
        seen.value = says(pc);
      } catch (err) {
        seen.value = String(err); // its files are still on their way
      }
      return seen.value === says(mac) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(says(mac)).toContain("## spring-sale\n M price.py\n?? notes/\n");
  });

  it("and back: an edit on the PC is on the MacBook", async () => {
    put(pc.spacePath, `${SHOP}/notes/idea.md`, "Twenty percent less in spring, and in May\n");
    await arrives(mac.spacePath, `${SHOP}/notes/idea.md`, "Twenty percent less in spring, and in May\n");
  });

  it("3: the server has the same project, though no command ran there, and an edit there comes back", async () => {
    await arrives(server(), `${SHOP}/price.py`, price(20));
    await arrives(server(), `${SHOP}/notes/idea.md`, readFileSync(join(mac.spacePath, SHOP, "notes", "idea.md")));
    put(server(), `${SHOP}/from-the-server.txt`, "written on the server\n");
    await arrives(mac.spacePath, `${SHOP}/from-the-server.txt`, "written on the server\n");
  });

  it("4: an agent on the MacBook runs the tests on the server, with the edit that nobody committed", async () => {
    const agent = await McpClient.start(mac, join(mac.spacePath, SHOP));
    const { text: machines } = await agent.call("machines");
    for (const name of [LAPTOP_NAME, PC, MACHINE_NAME]) expect(machines).toContain(`${name}: `);
    const { text } = await agent.call("run", { machine: MACHINE_NAME, command: "/usr/bin/python3 -m unittest -v", folder: join(mac.spacePath, SHOP) });
    const id = JOB_ID.exec(text)?.[0];
    const said = DONE.test(text)
      ? text
      : await waitFor("the tests ended", async (seen) => {
          expect(id, text).toBeDefined();
          seen.value = (await agent.call("jobs", { id, wait: true })).text;
          return DONE.test(String(seen.value)) ? String(seen.value) : undefined;
        }, { timeoutMs: LONG_MS });
    expect(said, "they read the price of a moment ago").toMatch(/test_twenty_percent_less.*ok/);
    await arrives(mac.spacePath, `${SHOP}/tested.txt`, "tested\n");
    await agent.close();
  }, 2 * LONG_MS);

  it("an agent can name the results of a command", async () => {
    const agent = await McpClient.start(mac, join(mac.spacePath, SHOP));
    const run = (await agent.tools()).find((tool) => tool.name === "run");
    await agent.close();
    expect(Object.keys(run?.inputSchema.properties ?? {})).toContain("results");
  });

  it("5: it starts a training on the PC with the graphics card", async () => {
    agent = await McpClient.start(mac, join(mac.spacePath, SHOP));
    const named = (await agent.tools()).find((tool) => tool.name === "run")?.inputSchema.properties?.results !== undefined;
    const { text } = await agent.call("run", { machine: PC, command: "python learn.py", folder: join(mac.spacePath, SHOP), ...(named && { results: RESULTS }) });
    training = JOB_ID.exec(text)?.[0] ?? "";
    expect(training, text).not.toBe("");
    await waitFor("the agent hears that the laptop can be closed", async (seen) => {
      seen.value = (await agent!.call("jobs", { id: training })).text;
      return String(seen.value).includes(CLOSE) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    await goesOn(pc, 2);
  }, LONG_MS);

  it("he works on: his edit goes to the server, and jobs says that it waits at the PC until the training ends", async () => {
    put(mac.spacePath, `${SHOP}/settings.json`, '{"rate": 2}\n');
    await arrives(server(), `${SHOP}/settings.json`, '{"rate": 2}\n');
    await waitFor("jobs says that changes wait", async (seen) => {
      seen.value = (await agent!.call("jobs", { id: training })).text;
      return String(seen.value).includes(WAITS) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(readFileSync(join(pc.spacePath, SHOP, "settings.json"), "utf8"), "the training still reads the file that it started with").toBe('{"rate": 1}\n');
  }, 3 * SYNC_MS);

  it("6: the laptop closes, and the training goes on", async () => {
    expect(training, "it was started").not.toBe("");
    await agent?.kill();
    await lidCloses(mac);
    expect(learned(pc).ended, "the laptop closed in the middle").toBe(false);
    await goesOn(pc, 10);
  }, LONG_MS);

  it("7: the training ends without the laptop, and its results are in the folder when it opens", async () => {
    expect(training, "it was started").not.toBe("");
    finishes(pc);
    await waitFor("the training ended", (seen) => {
      seen.value = learned(pc);
      return learned(pc).ended ? true : undefined;
    }, { timeoutMs: LONG_MS });
    expect(existsSync(join(mac.spacePath, SHOP, "outputs", "model.bin")), "nothing comes to a laptop that is closed").toBe(false);
    await mac.start();
    await waitFor("jobs says that the results are here, also the folder that the agent named and git ignores", async (seen) => {
      seen.value = (await type(mac, mac.o.binaries.lunafold, SHOP, "jobs", "read", training)).text;
      return HOME_NOW.test(String(seen.value)) && /outputs\/ is here: \d+ files, /.test(String(seen.value)) ? true : undefined;
    }, { timeoutMs: LONG_MS, intervalMs: 1_000 });
    const [here, there] = [files(join(mac.spacePath, SHOP, "outputs")), files(join(pc.spacePath, SHOP, "outputs"))];
    expect(here, "and from that moment they are, byte for byte").toEqual(there);
    const { steps } = learned(pc);
    expect(Object.keys(here), "each fifth step saved a checkpoint").toHaveLength(Math.floor(steps / 5) + 2);
    expect(report(join(mac.spacePath, SHOP))).toMatchObject({ steps, card: CARD });
    expect(learned(pc).starts, "it was started once").toBe(1);
  }, 2 * LONG_MS);

  it("the edit that he made meanwhile is on every machine, and nothing has a second version", async () => {
    for (const root of [mac.spacePath, pc.spacePath]) await arrives(root, `${SHOP}/settings.json`, '{"rate": 2}\n');
    for (const root of [mac.spacePath, pc.spacePath]) expect(Object.keys(files(join(root, SHOP))).filter((path) => CONFLICT_COPY.test(path))).toEqual([]);
    expect(git(pc, "status", "--porcelain")).toBe(git(mac, "status", "--porcelain"));
  });

  it("the training kept the files that it started with", () => {
    expect(report(join(pc.spacePath, SHOP)).rates).toEqual([1]);
  });
});

describe.skipIf(gate.binaries === null)("the same without an agent and without git", () => {
  const stack = useStack(() => {
    disk.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, laptopFolder: "elsewhere", laptopEnv: quick, runnerEnv: quick });
  });
  const TRIP = "Our trip to Zürich";
  const photo = noise("a photo", 3 * 1024 * 1024);
  let mac: NewComputer;
  let pc: NewComputer;
  let training = "";
  /** A line for each time that somebody asks the MacBook's git. */
  const asked = (): string => join(stack().runDir, "git-asked.log");
  const own = (l: NewComputer, ...args: string[]): Promise<{ code: number | null; text: string }> => type(l, l.lunafold, TRIP, ...args);

  beforeAll(async () => {
    const s = stack();
    await asPeopleGetIt(s);
    // No Claude Code was ever here: not its program, not its folder.
    const computer = async (name: string, dir: string, more: Record<string, string>): Promise<NewComputer> => {
      const stubs = programs(join(s.runDir, dir), { ...PYTHON, ...more }, ["claude"]);
      const c = s.newComputer(name, { stubs, env: { ...quick, ...(more.git === undefined && { PATH: stubs.binDir }) } });
      rmSync(c.claudeConfigDir, { recursive: true });
      if (more.git === undefined) allButGit(stubs.binDir);
      terminalOf(c, more.git === undefined ? stubs.binDir : undefined);
      const found = execFileSync("/bin/bash", ["-lc", "command -v git || echo none"], { env: c.env(), encoding: "utf8" });
      expect(found, `the git of ${name}`).toBe(more.git === undefined ? "none\n" : `${join(stubs.binDir, "git")}\n`);
      const said = await joins(s, c);
      expect(said, "setup says that it is done, and asks for no agent").not.toMatch(/Claude|Codex|git\b/);
      return c;
    };
    mac = await computer("MacBook-Air", "mac-programs", { git: `#!/bin/sh\necho "$0 $*" >> '${asked()}'\necho 'git: command not found' >&2\nexit 127\n` });
    pc = await computer(PC, "pc-programs", { "nvidia-smi": `#!/bin/sh\necho '${CARD}'\n` });
  }, LONG_MS);
  afterAll(() => {
    if (pc !== undefined) finishes(pc);
  });

  it("setup made nothing for an agent that is not there", () => {
    for (const l of [mac, pc]) expect(existsSync(l.claudeConfigDir), `${l.o.deviceName} has no .claude`).toBe(false);
  });

  it("1 and 2: letters, a table and photos go to the PC, and an edit there comes back", async () => {
    put(mac.spacePath, `${TRIP}/Tickets/Rückfahrt.txt`, "Sunday, 16:32\n");
    put(mac.spacePath, `${TRIP}/IMG 0001.jpg`, photo);
    put(mac.spacePath, `${TRIP}/settings.json`, '{"rate": 1}\n');
    cpSync(LEARN, join(mac.spacePath, TRIP, "learn.py"));
    await arrives(pc.spacePath, `${TRIP}/Tickets/Rückfahrt.txt`, "Sunday, 16:32\n");
    await arrives(pc.spacePath, `${TRIP}/IMG 0001.jpg`, photo);
    await arrives(pc.spacePath, `${TRIP}/learn.py`, readFileSync(LEARN));
    await arrives(pc.spacePath, `${TRIP}/settings.json`, '{"rate": 1}\n');
    put(pc.spacePath, `${TRIP}/Tickets/Rückfahrt.txt`, "Sunday, 17:32\n");
    await arrives(mac.spacePath, `${TRIP}/Tickets/Rückfahrt.txt`, "Sunday, 17:32\n");
  });

  it("3: the server has them too, though no command ran there", async () => {
    const { runner, space } = stack();
    await serverIsUp(stack());
    await arrives(runner!.spaceRoot(space.davName), `${TRIP}/IMG 0001.jpg`, photo);
  });

  it("4: he looks at his machines, and runs something on the server from the terminal", async () => {
    await serverIsUp(stack());
    const { text } = await own(mac, "machines");
    for (const name of [PC, MACHINE_NAME]) expect(text).toMatch(new RegExp(`^${name} +Online`, "m"));
    const run = await own(mac, "run", MACHINE_NAME, "--", "wc -c < 'IMG 0001.jpg' && echo counted > counted.txt");
    expect(run.code, run.text).toBe(0);
    const id = JOB_ID.exec(run.text)?.[0];
    if (!run.text.includes(String(photo.length))) expect((await own(mac, "jobs", "read", id ?? "")).text).toContain(String(photo.length));
    await arrives(mac.spacePath, `${TRIP}/counted.txt`, "counted\n");
  }, 2 * LONG_MS);

  it("5 and 6: he starts the long work on the PC, and closes the laptop", async () => {
    const run = await own(mac, "run", PC, "--", "python learn.py");
    expect(run.code, run.text).toBe(0);
    training = JOB_ID.exec(run.text)?.[0] ?? "";
    expect(training, run.text).not.toBe("");
    await goesOn(pc, 2);
    await lidCloses(mac);
    expect(learned(pc).ended, "the laptop closed in the middle").toBe(false);
    await goesOn(pc, 10);
  }, LONG_MS);

  it("7: the results are in the folder when he opens it", async () => {
    expect(training, "it was started").not.toBe("");
    finishes(pc);
    await waitFor("the work ended", () => (learned(pc).ended ? true : undefined), { timeoutMs: LONG_MS });
    expect(existsSync(join(mac.spacePath, TRIP, "outputs", "model.bin"))).toBe(false);
    await mac.start();
    await waitFor("jobs says that the results are here", async (seen) => {
      seen.value = (await own(mac, "jobs", "read", training)).text;
      return HOME_NOW.test(String(seen.value)) ? true : undefined;
    }, { timeoutMs: LONG_MS, intervalMs: 1_000 });
    expect(files(join(mac.spacePath, TRIP))).toEqual(files(join(pc.spacePath, TRIP)));
    expect(report(join(mac.spacePath, TRIP))).toMatchObject({ steps: learned(pc).steps, card: CARD, rates: [1] });
  }, 2 * LONG_MS);

  it("git was asked for nothing but its owner's name, which commits on a server have", () => {
    const calls = existsSync(asked()) ? readFileSync(asked(), "utf8").split("\n").filter((line) => line !== "") : [];
    expect(calls.filter((line) => !/ config (--global --includes )?--get user\.(name|email)$/.test(line))).toEqual([]);
  });
});
