// A new computer has the projects ready by itself (contracts/environment.md §11, D-898 to D-905): the whole way with the real
// programs. A real npm installs, from a stand-in for nodejs.org and a registry on this machine (src/downloads.ts). Homebrew and
// uv are stand-ins too (src/homebrew-stand-in.ts, src/uv-stand-in.ts).
//
// The first computer has six projects, four of them used in the last 14 days, and is then gone for good. The new one gets
// the right Node and the packages, the project used last first, and nothing for the two old ones. A lock file that no
// computer installed waits for one Enter, and so do the scripts of a project that a server changed since. Homebrew is not
// there: one line has its own command, and once it is there the tools come. `lunafold back` never says more than the disk
// has, and the session goes on with the project's Node.
//
// Then a new computer whose small disk gets full in the middle of an install, and one whose old computer runs Lunafold
// without all of this: it left no list, so one line says it, and everything else works.
import { execFileSync } from "node:child_process";
import { appendFileSync, existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, renameSync, rmSync, statSync, utimesSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { untrue, here, WORK_HERE, type HasTools, type Wanted } from "../src/coming-back.ts";
import { DiskImage, DISK_IMAGES, roomFor, space } from "../src/disk-image.ts";
import { Downloads, NPM } from "../src/downloads.ts";
import { Homebrew, type Brewed } from "../src/homebrew-stand-in.ts";
import { runOnce, type Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { Hub, hubText, newestFirst } from "../src/new-laptop.ts";
import { atAnotherPath, makeProjects, makeSetup, put, work, writeSession, type OldSession } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { PYTHON, Uv } from "../src/uv-stand-in.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const FOLDER = "dev";
const HOSTNAME = "MacBook-Air.local";
const READY_MS = 240_000;
const NODE = process.versions.node;
/** Homebrew's tools go from Mac to Mac only. */
const MAC = process.platform === "darwin";
const HOMEBREW = '/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"';

/** The projects by the day of their newest session. The last two are not in use any more. */
const DAYS: Record<string, number> = { shop: 1, api: 3, lab: 5, notes: 9, site: 40, tools: 90 };
const IN_USE = ["shop", "api", "lab", "notes"];
/** What the old computer's owner asked Homebrew for. The first three come by themselves. */
const BREWED: Record<string, Brewed> = {
  jq: { kind: "formula" },
  ripgrep: { kind: "formula" },
  editor: { kind: "app" },
  vpn: { kind: "pkg" },
  terraform: { kind: "formula", tap: "hashicorp/tap" },
};
const COMES = ["editor", "jq", "ripgrep"];

if (gate.binaries === null) {
  it.skip(`projects that are ready on a new computer wait for: ${gate.missing.join("; ")}`, () => {});
}

/** The switches of a daemon that gets projects ready in a test. `counts`: how many bytes each byte of its disk counts for. */
const switches = (downloads: Downloads, brew: Homebrew | null, counts = 1): Record<string, string> => ({
  LUNAFOLD_TEST_PROJECT_URL: downloads.url,
  LUNAFOLD_TEST_PROJECT_DISK: String(counts),
  ...(brew && { LUNAFOLD_TEST_HOMEBREW: brew.prefix }),
});

/** Nobody touched a file or a folder below `dir` since then. The folders are last: packages are younger than their lock file. */
function lastTouched(dir: string, days: number): void {
  const at = (Date.now() - days * 24 * 60 * 60 * 1000) / 1000;
  const all = readdirSync(dir, { withFileTypes: true, recursive: true });
  for (const e of [...all.filter((x) => x.isFile()), ...all.filter((x) => x.isDirectory())]) utimesSync(join(e.parentPath, e.name), at, at);
}

/** The owner's own `npm ci` in a project, long before the new computer. Its registry answers in this process. */
async function installs(c: Laptop, project: string): Promise<void> {
  const r = await runOnce(process.execPath, [NPM, "ci", "--no-audit", "--no-fund"], { ...c.env(), PATH: `${dirname(process.execPath)}:/usr/bin:/bin` }, "", join(c.spacePath, project));
  if (r.code !== 0) throw new Error(`npm ci in ${project} ended with ${r.code}: ${r.stderr}`);
}

/**
 * The first computer starts with its projects, and once more when the hub has them: its list is made of the projects that it
 * knows at its start, and then every five minutes.
 */
async function startsWithProjects(s: Stack, old: Laptop): Promise<void> {
  await old.start();
  await new Hub(s).hasFiles(old);
  await old.stop();
  await old.start();
}

/** The hub has all of these sessions, and the first computer said so: from now on it may be gone. */
async function toldAll(s: Stack, sessions: Pick<OldSession, "id">[]): Promise<void> {
  await waitFor("the first computer keeps no part of a session for itself", async (seen) => {
    const all = await Promise.all(sessions.map(async (x) => (await s.phone.session(x.id)) as unknown as { stateSync: string }));
    seen.value = all.map((x) => x.stateSync);
    return all.every((x) => x.stateSync !== "metadata") ? true : undefined;
  }, { timeoutMs: 120_000, intervalMs: 500 });
}

/** Its packages are on the disk. */
const packed = (c: Laptop, project: string): boolean =>
  project === "notes" ? Uv.ready(join(c.spacePath, project)) : existsSync(join(c.spacePath, project, "node_modules", `${project}-kit`, "index.js"));
/** When its folder of packages was made. */
const madeAt = (c: Laptop, project: string): number => statSync(join(c.spacePath, project, project === "notes" ? ".venv" : "node_modules")).birthtimeMs;

/** Ends the first computer for good. The next one belongs to the same person: its folders have the same names. */
async function gone(s: Stack): Promise<string> {
  const old = s.laptop as Laptop;
  await old.stop();
  renameSync(old.o.dir, `${old.o.dir}-gone`);
  mkdirSync(old.o.dir);
  return old.o.dir;
}

/** What `lunafold back` says now, on one line and without its breaks, which has to be true, and once it says `what`. */
const saying = (c: NewComputer, tools: HasTools | null, want: Wanted, what: string | RegExp, timeoutMs = READY_MS): Promise<string> =>
  waitFor(`lunafold back says ${what}`, async (seen) => {
    const said = await c.cliOk("back");
    seen.value = said;
    expect(untrue(said, here(c, tools, want), want), said).toEqual([]);
    const text = said.replace(/\s+/g, " ");
    return (typeof what === "string" ? text.includes(what) : what.test(text)) ? text : undefined;
  }, { timeoutMs, intervalMs: 1_000 });

/** The session goes on there, and its agent's shell finds the project's Node, which this computer has nowhere else. */
async function goesOnWithNode(s: Stack, hub: Hub, c: NewComputer, id: string, project: string | null): Promise<void> {
  const deviceId = c.deviceId as string;
  if ((await s.phone.session(id)).lastHolderDeviceId !== deviceId) expect([200, 202]).toContain((await s.phone.runOn(id, deviceId)).status);
  const says = project === null ? "ready" : `' + require('${project}-kit') + '`;
  await s.phone.prompt(id, `fake:run node -p "process.versions.node + ' says ${says}'" && command -v node`);
  const said = await waitFor("the agent's shell answered", async (seen) => {
    const text = JSON.stringify(await s.phone.allEvents(id));
    seen.value = text.slice(-1_500);
    return text.includes(`${NODE} says ${project ?? "ready"}`) && (await s.phone.session(id)).state === "idle" ? text : undefined;
  }, { timeoutMs: 120_000, intervalMs: 500 });
  expect(said, "it is Lunafold's").toMatch(/\/\.lunafold\/tools\/path\/\w+\/node\/bin\/node/);
}

interface LookItem {
  id: string;
  project: string;
  command?: string;
}
const waits = async (c: NewComputer): Promise<LookItem[]> => (await c.control.call<{ items: LookItem[] }>("GET", "/v1/back/look")).items;
const yes = (c: NewComputer, id: string): Promise<unknown> => c.control.call("POST", "/v1/back/look", { id });

describe.skipIf(gate.binaries === null)("a new computer, and the old one is gone", () => {
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `ready-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } });
  });
  afterAll(async () => await downloads?.stop());

  let next: NewComputer;
  let brew: Homebrew;
  let want: Wanted;
  let last = "";
  /** What a project's own script writes, which no lock file pins. */
  const own = (c: Laptop): string | null => {
    const at = join(c.spacePath, "api", "node_modules", ".own");
    return existsSync(at) ? readFileSync(at, "utf8") : null;
  };
  const script = (word: string): string => `require("node:fs").writeFileSync("node_modules/.own", "${word}");`;

  it("its projects are ready, the one used last first", async () => {
    const s = stack();
    const hub = new Hub(s);
    const from = downloads as Downloads;
    const old = s.laptop as Laptop;
    const oldId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;

    const sessions = await step("the old computer has six projects", "environment.md §11.1, §11.2", async () => {
      await old.stop();
      makeProjects(old.home, old.spacePath);
      makeSetup(old);
      put(old.spacePath, "api/own.js", script("by the owner"));
      for (const project of Object.keys(DAYS)) {
        const files = project === "notes" ? Uv.project() : from.project(`${project}-kit`, project, project === "api" ? { scripts: { postinstall: "node own.js" } } : {});
        for (const [path, text] of Object.entries(files)) put(old.spacePath, `${project}/${path}`, text);
        if (project === "notes") new Uv(old.home).installs(join(old.spacePath, project));
        else if (project !== "lab") await installs(old, project); // nobody installed that one
        lastTouched(join(old.spacePath, project), Math.max(DAYS[project] as number, 30));
      }
      expect(own(old)).toBe("by the owner");
      const its = new Homebrew(join(old.o.dir, "brew"), old.home, BREWED).appear().has(...Object.keys(BREWED));
      old.o.env = switches(from, its);
      const all = Object.entries(DAYS).map(([project, days]) => writeSession(old.claudeConfigDir, old.spacePath, { project, days, title: `Work in ${project}` }));
      await startsWithProjects(s, old);
      return all;
    });

    await step("its list says what is installed, by names, versions and sizes only", "environment.md §11.1", async () => {
      const text = await waitFor("the list has it all", async (seen) => {
        const list = await hubText(s, old, `config/devices/${oldId}/manifest.json`).catch(() => "{}");
        seen.value = list;
        const { homebrew, installed } = JSON.parse(list) as { homebrew?: { formulae: unknown[] }; installed?: { lock: string }[] };
        return installed?.length === 5 && (!MAC || homebrew?.formulae.length === 3) ? list : undefined;
      }, { timeoutMs: 120_000, intervalMs: 1_000 });
      const list = JSON.parse(text) as { homebrew?: unknown; installed: { lock: string; manager: string; bytes: number }[] };
      expect(list.installed.map((x) => `${x.manager} ${x.lock}`).sort()).toEqual([...["api", "shop", "site", "tools"].map((p) => `npm ${p}/package-lock.json`), "uv notes/uv.lock"]);
      expect(list.installed.find((x) => x.manager === "uv")).toMatchObject({ runtime: PYTHON });
      const one = (name: string) => expect.objectContaining({ name, version: "1.0" });
      if (MAC) expect(list.homebrew).toEqual({ formulae: [one("jq"), one("ripgrep"), expect.objectContaining({ name: "terraform", tap: "hashicorp/tap" })], casks: [one("editor"), one("vpn")], taps: expect.any(Array) });
      expect(text).not.toContain(old.home);
    });

    await step("a server changes a project's own part after that", "environment.md §11.3", async () => {
      await s.phone.web("POST", "/v1/machine/start", {});
      const pack = readFileSync(join(old.spacePath, "api", "package.json"), "utf8");
      const changed = JSON.stringify({ ...(JSON.parse(pack) as object), description: "changed on a server" });
      sessions.push({ ...(sessions[1] as OldSession), id: await hub.start(machineId, "api", `fake:write own.js ${script("by the server")}\nfake:write package.json ${changed}\nfake:echo changed`, "changed") });
      await waitFor("the old computer has the server's files", () => (readFileSync(join(old.spacePath, "api/package.json"), "utf8").includes("on a server") && readFileSync(join(old.spacePath, "api/own.js"), "utf8").includes("server") ? true : undefined), { timeoutMs: 60_000 });
      await s.phone.machineAction("stop");
    });
    last = await hub.start(oldId, "shop", "fake:echo hello from the phone", "hello from the phone");
    const mine = [{ id: last, project: "shop", more: [] }, ...newestFirst(sessions.slice(0, 6))];
    await hub.hasAll(old, [{ id: last, more: [] }, ...sessions.slice(0, 6)], ["the list"]);
    await toldAll(s, mine);
    want = {
      files: work(old.spacePath),
      sessions: mine,
      tools: MAC ? COMES : [],
      unasked: 1,
      ready: { projects: IN_USE, is: (p) => packed(next, p) && (p !== "api" || own(next) !== null) },
    };

    const dir = await gone(s);
    roomFor(s, dir);
    brew = new Homebrew(join(dir, "brew"), join(dir, "h"), BREWED);
    next = s.newComputer(HOSTNAME, { dir, env: switches(from, brew) });
    const uv = new Uv(next.home);
    from.asked.length = 0;
    const { back } = await hub.join(next, brew, want);
    await back.says(WORK_HERE, READY_MS);

    await step("two are ready by themselves, and two wait for the owner", "environment.md §11.3, §11.5", async () => {
      const now = await saying(next, brew, want, /Projects ready 2 of 4 .*lab: its packages wait for your look/);
      expect(back.wrong, back.text).toEqual([]);
      expect(IN_USE.filter((p) => packed(next, p))).toEqual(["shop", "api", "notes"]);
      expect(own(next), "the script that a server changed did not run").toBeNull();
      const kits = from.asked.filter((a) => a.endsWith(".tgz")).map((a) => a.split("/")[1]);
      expect(kits, "the one used last came first, and nothing for the old ones").toEqual(["shop-kit", "api-kit"]);
      expect(["notes", "api", "shop"].sort((a, b) => madeAt(next, a) - madeAt(next, b))).toEqual(["shop", "api", "notes"]);
      expect(readlinkSync(join(next.spacePath, "notes/.venv/bin/python")), "the Python that the project asks for, in Lunafold's own folder").toBe(join(next.home, ".lunafold/tools/python", `cpython-${PYTHON}-test`, "bin/python3"));
      expect(uv.calls().filter((c) => c[0] === "sync" && !c.includes("--offline"))).toEqual([["sync", "--frozen", "--no-install-local", "--no-build"]]);
      expect(from.asked.filter((a) => a.endsWith(".tar.gz")), "one Node for all of them").toHaveLength(1);
      expect(now).toContain("api: almost ready. The last step of its install runs code that an agent may have changed on a server, so it waits for your Enter. To see it: lunafold back --look");
      expect(now).toContain("lab: its packages wait for your look. None of your computers is known to have installed exactly these. To see it: lunafold back --look");
      if (MAC) expect(now).toContain(`4 of your tools come from Homebrew, which is not here. To fix it: ${HOMEBREW}`);
      expect(now, "nothing that cannot come yet is counted").not.toMatch(/Tools \d/);
    });

    await step("the page has the same count", "stream.md §7.6", async () => {
      await waitFor("the hub has the last report", async (seen) => {
        const { restore } = (await s.phone.devices()).find((d) => d.deviceId === next.deviceId) as { restore?: { state: string; cannot?: boolean; ready?: { here: number; all: number } } };
        seen.value = restore;
        return restore?.state === "everything" && restore.cannot === true && restore.ready?.here === 2 && restore.ready.all === 4 ? true : undefined;
      }, { timeoutMs: 60_000 });
    });

    await step("the line for the owner's own terminal works, and no profile has it", "environment.md §11.6", async () => {
      const lines = (await next.cliOk("back")).split("\n");
      const at = lines.findIndex((l) => /^For Node [\d.]+ of shop in this window, paste:$/.test(l));
      expect(at, lines.join("\n")).toBeGreaterThan(-1);
      const said = execFileSync("/bin/sh", ["-c", `${lines[at + 1]}\nnode --version; command -v node`], { env: { HOME: next.home, PATH: "/usr/bin:/bin" }, encoding: "utf8" });
      expect(said).toContain(`v${NODE}\n${next.home}/.lunafold/`);
      const profiles = readdirSync(next.home).filter((n) => /^\.(z|bash|profile)/.test(n)).map((n) => readFileSync(join(next.home, n), "utf8"));
      expect(profiles.filter((text) => text.includes("tools"))).toEqual([]);
    });
    await step("the session goes on with the project's Node", "environment.md §11.4", () => goesOnWithNode(s, hub, next, last, "shop"));
  }, 900_000);

  it("one look and one yes for what waited, and only for what was shown", async () => {
    const from = downloads as Downloads;
    const list = await next.cliOk("back", "--look");
    expect(list).toContain("lab: its packages wait for your look. None of your computers is known to have installed exactly these.\n");
    expect(list).toContain("  It runs: npm ci\n");
    expect(list).toContain("  postinstall: node own.js\n");
    expect(list).toMatch(/A server changed:\n {4}(own\.js\n {4}package\.json|package\.json\n {4}own\.js)\n/);
    const items = await waits(next);
    expect(items.map((x) => x.project).sort()).toEqual(["api", "lab"]);
    expect([own(next), packed(next, "lab")], "a list alone runs nothing").toEqual([null, false]);

    const [api, lab] = ["api", "lab"].map((p) => items.find((x) => x.project === p) as LookItem) as [LookItem, LookItem];
    await yes(next, api.id);
    await waitFor("the project's own script ran", () => own(next) ?? undefined, { timeoutMs: 60_000 });
    expect(own(next)).toBe("by the server");
    await saying(next, brew, want, /Projects ready\s+3 of 4/);

    const pack = join(next.spacePath, "lab", "package.json");
    writeFileSync(pack, JSON.stringify({ ...(JSON.parse(readFileSync(pack, "utf8")) as object), scripts: { install: "node changed.js" } }));
    await expect(yes(next, lab.id), "something else would run than what was shown").rejects.toMatchObject({ status: 409 });
    expect(packed(next, "lab")).toBe(false);
    put(next.spacePath, "lab/changed.js", "");
    want.files = work(next.spacePath);
    await new Hub(stack()).hasFiles(next); // an install reads what the index names
    const again = await waitFor("it is shown as it is now", async () => (await waits(next)).find((x) => x.project === "lab" && x.id !== lab.id), { timeoutMs: 60_000 });
    await yes(next, again.id);
    await saying(next, brew, want, /Projects ready\s+4 of 4/);
    expect(from.asked.some((a) => a.includes("lab-kit"))).toBe(true);
    expect(await waits(next)).toEqual([]);
  }, 600_000);

  it.skipIf(!MAC)("Homebrew comes later, and then its tools", async () => {
    expect(brew.calls()).toEqual([]);
    brew.appear();
    const now = await saying(next, brew, want, /Tools 3 of 3 .*password/);
    expect(now).toMatch(/Everything that can come is back on MacBook-Air/);
    expect(now).toContain("vpn wants your Mac's password. To have it here too: brew install --cask vpn ");
    expect(now).toContain("terraform comes from its maker, not from Homebrew. To have it here too: brew install hashicorp/tap/terraform");
    expect(now).not.toContain("which is not here");
    expect(Object.keys(brew.tools())).toEqual(COMES);
    const calls = brew.calls();
    expect(calls.filter((c) => c.args[0] === "install" && !c.args.includes("--dry-run")).map((c) => c.args), "one after the other, the app last").toEqual([
      ["install", "--formula", "jq"],
      ["install", "--formula", "ripgrep"],
      ["install", "--cask", "editor"],
    ]);
    expect(calls.filter((c) => c.env.HOMEBREW_NO_AUTO_UPDATE !== "1" || c.env.HOMEBREW_NO_INSTALL_UPGRADE !== "1")).toEqual([]);
  }, 420_000);
});

/** One project with one session, installed by its owner. */
async function onlyShop(s: Stack, downloads: Downloads, o: { bytes?: number; env: Record<string, string>; records: boolean }): Promise<Wanted> {
  const old = s.laptop as Laptop;
  await old.stop();
  makeProjects(old.home, old.spacePath);
  makeSetup(old);
  for (const [path, text] of Object.entries(downloads.project("shop-kit", "shop", { bytes: o.bytes }))) put(old.spacePath, `shop/${path}`, text);
  await installs(old, "shop");
  const session = writeSession(old.claudeConfigDir, old.spacePath, { project: "shop", days: 1, title: "Work in shop" });
  old.o.env = o.env;
  await startsWithProjects(s, old);
  const list = `config/devices/${s.boot.laptop.device.deviceId}/manifest.json`;
  await new Hub(s).hasAll(old, [session], o.records ? ["the list"] : []);
  await toldAll(s, [session]);
  if (o.records) await waitFor("its list has the lock file", async () => ((await hubText(s, old, list).catch(() => "")).includes("shop/package-lock.json") ? true : undefined), { timeoutMs: 120_000, intervalMs: 1_000 });
  return { files: work(old.spacePath), sessions: [session], tools: [] };
}

describe.skipIf(gate.binaries === null || !DISK_IMAGES)("a new computer whose disk gets full in the middle", () => {
  const MB = 1024 * 1024;
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `full-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } });
  });
  afterAll(async () => await downloads?.stop());

  it("ends the install, leaves no half folder, and goes on once there is room", async () => {
    const s = stack();
    const from = downloads as Downloads;
    const dir = join(s.runDir, "n");
    const before = await onlyShop(s, from, { bytes: 4 * MB, env: switches(from, null), records: true });
    s.disks.push(new DiskImage(dir, 90));
    // The rule of a test that fills a disk: it is a small one.
    expect(space(dir).total).toBeLessThan(100 * MB);
    const next = s.newComputer(HOSTNAME, { dir, env: switches(from, null, 100) });
    const want: Wanted = { ...before, files: atAnotherPath(before.files), ready: { projects: ["shop"], is: (p) => packed(next, p) } };
    const shop = (): string[] => readdirSync(join(next.spacePath, "shop")).filter((n) => n === "node_modules" || n.startsWith(".lunafold-tmp-"));

    from.hold(/shop-kit/);
    const { back } = await new Hub(s).join(next, null, want);
    await waitFor("npm waits for the package", () => (from.waiting > 0 ? true : undefined), { timeoutMs: READY_MS });
    await back.says(WORK_HERE, READY_MS);
    const filler = join(dir, "somebody else's film");
    const { total } = space(dir);
    for (let n = 0; n < 90 && space(dir).free > total * 0.1; n++) appendFileSync(filler, Buffer.alloc(MB, 1));
    expect(space(dir).free / total).toBeLessThan(0.15);

    const now = await saying(next, null, want, /shop: not enough room \(.+\)\. It goes on when there is room\./);
    expect(now).toMatch(/Projects ready\s+0 of 1/);
    await waitFor("nothing half made is left", (seen) => {
      seen.value = shop();
      return shop().length === 0 ? true : undefined;
    }, { timeoutMs: 30_000 });

    rmSync(filler);
    from.letGo();
    const done = await saying(next, null, want, /Projects ready\s+1 of 1/);
    expect(done).not.toContain("not enough room");
    expect(lstatSync(join(next.spacePath, "shop/node_modules/shop-kit/big.bin")).size).toBe(4 * MB);
    expect(back.wrong, back.text).toEqual([]);
  }, 900_000);
});

describe.skipIf(gate.binaries === null)("a new computer, and the old one has no list", () => {
  let downloads: Downloads | null = null;
  const stack = useStack(async () => {
    downloads = await Downloads.start(join(env.stateDir, `older-${process.pid}`));
    return startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, laptopRoom: true, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } });
  });
  afterAll(async () => await downloads?.stop());

  it("says it in one line, and everything else works", async () => {
    const s = stack();
    const hub = new Hub(s);
    const from = downloads as Downloads;
    // As the version before this one: without the switch it writes no list and no proof.
    const before = await onlyShop(s, from, { env: {}, records: false });
    const dir = join(s.runDir, "n");
    mkdirSync(dir);
    roomFor(s, dir);
    const next = s.newComputer(HOSTNAME, { dir, env: switches(from, null) });
    const want: Wanted = { ...before, files: atAnotherPath(before.files), ready: { projects: ["shop"], is: (p) => packed(next, p) } };
    from.asked.length = 0;
    const { back } = await hub.join(next, null, want);
    await back.says(WORK_HERE, READY_MS);
    const now = await saying(next, null, want, "shop: its packages wait for your look. None of your computers is known to have installed exactly these. To see it: lunafold back --look");
    expect(now.match(/To (fix|see) it/g), now).toHaveLength(1);
    await saying(next, null, want, /Everything that can come is back/);
    expect(back.wrong, back.text).toEqual([]);
    expect(from.asked.filter((a) => a.endsWith(".tgz"))).toEqual([]);
    await goesOnWithNode(s, hub, next, (want.sessions[0] as OldSession).id, null);
  }, 900_000);
});
