// Lane "last-release" (docs/integration/nightly.md): the newest release beside this tree. First the release's laptop and
// then its router, each beside today's other two. Then one installation goes from the release to this tree, the router
// first, then the laptop, then the server, so the release's server runs beside today's other two on the way. After each
// step files go both ways, and one conversation goes on at the server and at the laptop. A login file that the release
// still synced stays on both machines, and no edit of it goes up any more. The clone needs its tags (git fetch --tags).
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { releaseBinaries, releaseSource } from "../src/binaries.ts";
import { REPO_ROOT } from "../src/paths.ts";
import { startRouter } from "../src/router.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { entryAt, historyOf, local, world, writeAt, type World as Files } from "../chaos/lib/files-world.ts";
import { checkSession, laptopPresent, machineUp, makeWorld, newSession, type World } from "../chaos/lib/power-world.ts";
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

describe.each([
  { side: "laptop", more: { laptopBinaries: before } },
  { side: "router", more: { hubSource: hub } },
])(`the $side of ${tag} beside today's other two`, ({ side, more }) => {
  const stack = useStack(() => startStack({ env, binaries: today, ...more }));

  it("files go both ways, and a conversation goes to the server and back", async () => {
    const i = await Installation.of(stack());
    expect(await i.versions()).toEqual([side === "laptop" ? before.version : today.version, today.version]);
    await i.works("beside");
  });
});

describe(`an update from ${tag}`, () => {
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
    const { source: _, ...options } = w.s.router.options;
    await w.s.router.stop();
    w.s.router = await startRouter(options);
    await w.v.connect();
    await w.v.subscribeSession(i.sid, 0);
    await w.laptop.waitConnected();
    await laptopPresent(w);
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
