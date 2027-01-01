// Lane "last-release" (docs/integration/nightly.md): the newest release beside this tree. First the release's laptop beside
// today's other two, and then its router, from which today's server takes nothing. Then one installation goes from the release to this tree, the router
// first, then the laptop, then the server, so the release's server runs beside today's other two on the way. After each
// step files go both ways, and one conversation goes on at the server and at the laptop. A login file that the release
// still synced stays on both machines, and no edit of it goes up any more. The clone needs its tags (git fetch --tags).
// As people get it, that installation loses what sleeps in this version (contracts/launch.md), and no text with it.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { releaseBinaries, releaseSource } from "../src/binaries.ts";
import { REPO_ROOT } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { startRouter } from "../src/router.ts";
import { MACHINE_NAME, startStack, type Stack } from "../src/stack.ts";
import { addsServer, beginsTheList } from "../src/trust.ts";
import { conversations, TypedClaude } from "../src/typed.ts";
import { useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { entryAt, historyOf, local, world, writeAt, type World as Files } from "../chaos/lib/files-world.ts";
import { checkSession, laptopPresent, machineUp, makeWorld, newSession, routerUnder, type Devices, type World } from "../chaos/lib/power-world.ts";
import { ask, expectFiles, laneGate, restartServer } from "./lib/lane.ts";

const { env, binaries: today } = await laneGate();
const tag = execFileSync("git", ["describe", "--tags", "--abbrev=0", "--match", "v[0-9]*"], { cwd: REPO_ROOT, encoding: "utf8" }).trim();
process.env.GOFLAGS = `-ldflags=-X=main.version=${tag.slice(1)}`; // as its own build names it
const release = { binaries: await releaseBinaries(env, tag), hub: await releaseSource(env, tag) };
delete process.env.GOFLAGS;
if (release.binaries === null || release.hub === null) throw new Error(`the release ${tag} is not whole in this clone`);
const { binaries: before, hub } = release;

const LOGIN = "proj/.codex/auth.json";
/** Once a release has the name on its list, no installation of it has such a file in the router any more. */
const loginSynced = !(JSON.parse(readFileSync(join(hub, "contracts/examples/state/PathRules.json"), "utf8")) as { neverSynced: string[] }).neverSynced.includes(".codex/auth.json");

/** The new hub gives a server from before nothing until its owner said yes to the whole folder there (contracts/whole-folder.md §2). */
async function yesToTheFolder(w: Devices): Promise<void> {
  const waits = async () => ((await w.phone.devices()) as { deviceId: string; waitsForYes?: object }[]).find((d) => d.deviceId === w.machineId)?.waitsForYes !== undefined;
  expect(await waits(), "the server waits for the yes").toBe(true);
  await w.phone.bearer(w.laptop.deviceToken(), "POST", `/v1/devices/${w.machineId}/whole-folder`, {}, [204]);
  expect(await waits(), "the server waits for the yes").toBe(false);
}

/** The router becomes today's, on what it holds. */
async function updatesTheRouter(w: World, sid: string): Promise<void> {
  const { source: _, ...options } = w.s.router.options;
  await w.s.router.stop();
  w.s.router = await startRouter(options);
  await w.v.connect();
  await w.v.subscribeSession(sid, 0);
  await w.laptop.waitConnected();
  await laptopPresent(w);
}

/** One installation with one conversation, which every step uses again. */
class Installation {
  private readonly prompts: string[] = [];
  private constructor(readonly w: World, readonly f: Files, readonly sid: string) {}

  static async of(stack: Stack): Promise<Installation> {
    const w = await makeWorld(stack);
    await laptopPresent(w); // the router of v0.1.3 starts a session at the server while the laptop is not there yet
    await machineUp(w);
    return new Installation(w, world(stack), await newSession(w, "release"));
  }

  /** What the laptop and the server run, as they told the router. */
  async versions(): Promise<unknown[]> {
    const devices = (await this.w.phone.devices()) as { deviceId: string; appVersion?: string }[];
    return [this.w.laptopId, this.w.machineId].map((id) => devices.find((d) => d.deviceId === id)?.appVersion);
  }

  /** Files go both ways, and the conversation goes on at the server and at the laptop. */
  async works(step: string): Promise<void> {
    const { w, f, sid } = this;
    const dir = `proj/${step}`;
    writeAt(f.laptopRoot, `${dir}/from-laptop.md`, `${step} on the laptop`);
    writeAt(f.machineRoot, `${dir}/from-server.md`, `${step} on the server`);
    for (const side of ["cloud", "laptop"] as const) {
      this.prompts.push(await ask(w, sid, side, `fake:write ${dir}/answer-${side}.md ${step}\nfake:echo ${step} on the ${side}`));
    }
    await expectFiles(w, dir, ["answer-cloud.md", "answer-laptop.md", "from-laptop.md", "from-server.md"]);
    await checkSession(w, sid, this.prompts);
  }
}

describe.skipIf(!sessionsOn)(`the laptop of ${tag} beside today's other two`, () => {
  const stack = useStack(() => startStack({ env, binaries: today, laptopBinaries: before }));

  it("files go both ways, and a conversation goes to the server and back", async () => {
    const i = await Installation.of(stack());
    expect(await i.versions()).toEqual([before.version, today.version]);
    await i.works("beside");
  });
});

// Nobody comes here by the add, which refuses a hub that is older (machine.md §6, `hub_too_old`): only by hand.
describe.skipIf(!sessionsOn)(`the router of ${tag} beside today's other two`, () => {
  const stack = useStack(() => startStack({ env, binaries: today, hubSource: hub }));

  it("the server takes nothing from a router that cannot say the owner's yes, and goes on once that is updated", async () => {
    const i = await Installation.of(stack());
    const { w, f } = i;
    expect(await i.versions()).toEqual([today.version, today.version]);
    writeAt(f.laptopRoot, "proj/waits/from-laptop.md", "on the laptop");
    writeAt(f.machineRoot, "proj/waits/from-server.md", "on the server");
    const inTheHub = async (): Promise<string[]> => [...(await routerUnder(w.phone, w.s.spaceNs, "proj/waits")).keys()];
    await waitFor("the laptop's file is in the hub", async () => ((await inTheHub()).includes("proj/waits/from-laptop.md") ? true : undefined), { timeoutMs: 60_000 });
    await sleep(10_000); // a server that takes files has this one within two seconds
    expect(await inTheHub()).toEqual(["proj/waits/from-laptop.md"]);
    expect(existsSync(local(f.machineRoot, "proj/waits/from-laptop.md")), "the server took a file").toBe(false);
    expect(readFileSync(join(w.s.logsDir, "runner.log"), "utf8")).toContain("this server waits for the owner's yes to the whole folder");

    await updatesTheRouter(w, i.sid);
    await yesToTheFolder(w);
    await machineUp(w);
    await expectFiles(w, "proj/waits", ["from-laptop.md", "from-server.md"]);
    await i.works("beside");
  });
});

describe.skipIf(!sessionsOn)(`an update from ${tag}`, () => {
  const stack = useStack(() => startStack({ env, binaries: before, hubSource: hub }));
  let i: Installation;

  it("before: the release on all three sides", async () => {
    i = await Installation.of(stack());
    expect(await i.versions()).toEqual([before.version, before.version]);
    expect(before.version, "the release").not.toBe(today.version);
    if (loginSynced) {
      writeAt(i.f.laptopRoot, LOGIN, "the first sign-in");
      await waitFor("the login file is on the server", () => (existsSync(local(i.f.machineRoot, LOGIN)) ? true : undefined), { timeoutMs: 60_000 });
    }
    await i.works("before");
  });

  it("the router is updated first", async () => {
    const { w } = i;
    await updatesTheRouter(w, i.sid);
    await yesToTheFolder(w);
    await machineUp(w);
    expect(await i.versions()).toEqual([before.version, before.version]);
    await i.works("router");
  });

  it("then the laptop", async () => {
    const { w } = i;
    await w.laptop.stop();
    w.laptop.o.binaries = today;
    await w.laptop.start();
    await laptopPresent(w);
    expect(await i.versions()).toEqual([today.version, before.version]);
    await i.works("laptop");
  });

  it("then the server", async () => {
    await restartServer(i.w, () => void (i.w.runner.o.binaries = today));
    expect(await i.versions()).toEqual([today.version, today.version]);
    await i.works("server");
  });

  it.runIf(loginSynced)("the login file from before stays on both machines, and no edit of it goes up", async () => {
    const { f } = i;
    const stored = await entryAt(f, LOGIN);
    expect([f.laptopRoot, f.machineRoot].map((r) => readFileSync(local(r, LOGIN), "utf8"))).toEqual(["the first sign-in", "the first sign-in"]);
    writeAt(f.laptopRoot, LOGIN, "a new sign-in on the laptop");
    writeAt(f.machineRoot, LOGIN, "a new sign-in on the server");
    await i.works("after"); // the files saved after it arrive, so its turn has passed
    expect((await entryAt(f, LOGIN))?.version, "the router keeps the version it had").toBe(stored?.version);
    expect((await historyOf(f, LOGIN)).length).toBe(1);
    expect([f.laptopRoot, f.machineRoot].map((r) => readFileSync(local(r, LOGIN), "utf8"))).toEqual(["a new sign-in on the laptop", "a new sign-in on the server"]);
  });
});

/** What the logs say again and again in `seconds` in which nobody does anything, whatever its numbers and ids: about once a second, or more often. */
async function repeats(logs: string[], seconds = 20): Promise<string[]> {
  const before = logs.map((log) => readFileSync(log, "utf8").length);
  await sleep(seconds * 1000);
  const counts = new Map<string, number>();
  for (const [i, log] of logs.entries()) {
    for (const line of readFileSync(log, "utf8").slice(before[i]).split("\n").filter((l) => l !== "")) {
      const text = `${log.split("/").at(-1)}: ${line.replace(/\w*\d\w*/g, "#")}`;
      counts.set(text, (counts.get(text) ?? 0) + 1);
    }
  }
  return [...counts].filter(([, n]) => n >= seconds / 2).map(([text, n]) => `${n} times in ${seconds} s: ${text}`);
}

describe.skipIf(sessionsOn)(`an update from ${tag}, as people get it`, () => {
  const stack = useStack(() => startStack({ env, binaries: before, hubSource: hub }));

  it("files go both ways at each step, the old conversation stays, and no side asks for what is gone again and again", async () => {
    const s = stack();
    const { laptop, runner, provider, phone } = s;
    if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
    const w: Devices = { s, laptop, runner, provider, phone, laptopId: s.boot.laptop.device.deviceId, machineId: s.machine.device.deviceId, machineRoot: runner.spaceRoot(s.space.davName) };
    const steps: string[] = [];
    const write = (step: string): void => {
      steps.push(step);
      writeAt(laptop.spacePath, `proj/${step}/from-laptop.md`, `${step} on the laptop`);
      writeAt(w.machineRoot, `proj/${step}/from-server.md`, `${step} on the server`);
    };
    const works = async (laptopRuns: string, serverRuns: string): Promise<void> => {
      await expectFiles(w, "proj", steps.flatMap((x) => [`${x}/from-laptop.md`, `${x}/from-server.md`]));
      const devices = (await phone.devices()) as { deviceId: string; appVersion?: string }[];
      expect([w.laptopId, w.machineId].map((id) => devices.find((d) => d.deviceId === id)?.appVersion)).toEqual([laptopRuns, serverRuns]);
    };

    // Claude deletes a conversation after 30 days, but for this number, which only Lunafold ever wrote here.
    const settings = join(laptop.claudeConfigDir, "settings.json");
    writeFileSync(settings, `${JSON.stringify({ model: "opus", cleanupPeriodDays: 3650 })}\n`);
    await laptop.cliOk("hooks", "install");
    mkdirSync(join(laptop.spacePath, "proj"));
    const window = await TypedClaude.open(laptop, "proj");
    expect(await window.says("where is the old plan")).toBeNull();
    await window.exit();
    const old = conversations("claude", laptop);
    expect(old.map((c) => c.said)).toEqual([["where is the old plan", "heard where is the old plan"]]);
    await machineUp(w);
    write("before");
    await works(before.version, before.version);

    const { source: _, ...options } = s.router.options;
    await s.router.stop();
    s.router = await startRouter(options);
    await laptop.waitConnected();
    // What the server has and nobody else stays there until the yes, and then it goes up.
    write("hub");
    await waitFor("the laptop's file is in the hub", async () => ((await routerUnder(phone, s.spaceNs, "proj/hub")).size > 0 ? true : undefined), { timeoutMs: 60_000 });
    expect([[...(await routerUnder(phone, s.spaceNs, "proj/hub")).keys()], existsSync(local(w.machineRoot, "proj/hub/from-server.md"))]).toEqual([["proj/hub/from-laptop.md"], true]);
    await yesToTheFolder(w);
    await machineUp(w);
    await works(before.version, before.version);

    await laptop.stop();
    laptop.o.binaries = today;
    await laptop.start();
    await laptop.cliOk("hooks", "uninstall"); // as setup does it in this version
    // From now on files go only between the machines of one signed list, which setup has the computer begin. The server comes
    // onto it with its own update, and what both wrote in between goes on then.
    await beginsTheList(laptop);
    write("laptop");
    await provider.stopRunner();
    runner.o.binaries = today;
    delete runner.o.machineToken; // a person's server keeps its token in its own folder
    provider.start();
    w.machineId = await addsServer(laptop, runner, MACHINE_NAME);
    // The list ended the token that the server had until now, so the hub refused it for good. It is in again without a new start.
    await works(today.version, today.version);
    write("server");
    await works(today.version, today.version);

    expect(conversations("claude", laptop)).toEqual(old);
    expect(JSON.parse(readFileSync(settings, "utf8"))).toEqual({ model: "opus", cleanupPeriodDays: 3650 });
    expect(await repeats([join(laptop.home, ".lunafold/logs/daemon.log"), join(s.logsDir, "runner.log"), join(s.logsDir, "router.log")])).toEqual([]);
  });
});
