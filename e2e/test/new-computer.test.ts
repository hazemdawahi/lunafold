// "Imagine buying a new laptop, running one command and recovering your projects": the whole way with the real programs
// (state.md §13.3, §13.7, §13.8, §10.4; agents.md §5.1; D-874 to D-881).
//
// The first computer has six projects with branches, a stash, a worktree and uncommitted work, twelve conversations from
// yesterday back to 200 days ago, one more that the phone started (or that somebody typed today, while Lunafold runs no
// sessions of its own), Claude's setup with a key in it, and npm tools. A server wrote a project's `.git/config` last.
// Then that laptop is gone. A new one with the same user name and nothing in its home folder runs `npx lunafold join`:
// the phone gives one yes, and everything is there, but for the keys and the `.env` file, and `lunafold back` said nothing
// on the way that was not true. The hub has nothing less than before.
//
// Then a second story: the first computer stays on while another one joins, and none of its files changes. It goes off,
// both are used, it comes back after a week, and both have everything.
//
// Last, a new computer with a small disk: a part of the disk stays free, and `lunafold back` says what waits.
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, statSync, utimesSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { DiskImage, DISK_IMAGES, roomFor, space } from "../src/disk-image.ts";
import { EVERYTHING, GO_ON, here, untrue, WORK_HERE, type Wanted } from "../src/coming-back.ts";
import type { Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import type { Npm, PublicRegistry } from "../src/npm-stand-in.ts";
import { AGENT_NS, comesBack, holding, Hub, hubText, newestFirst, openRegistry, SYNC_MS, TOOLS, withPast, type Stored } from "../src/new-laptop.ts";
import { AGES, atAnotherPath, differences, gitSays, KEPT_DAYS, makeProjects, makeSetup, put, SECRETS, setupOf, transcriptAt, work, WORKTREE, writes, writeSession, type OldSession } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { ManagedProcess } from "../src/proc.ts";
import { CONFLICT_COPY, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV } from "../src/stubs.ts";
import { runs, takesJobs } from "../src/job.ts";
import { talks } from "../src/talk.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { namesAtHub } from "../src/values-world.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const FOLDER = "dev";
const HOSTNAME = "MacBook-Air.local";

if (gate.binaries === null) {
  it.skip(`a new computer waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("a new laptop, and the old one is gone", () => {
  let registry: PublicRegistry | null = null;
  afterAll(async () => {
    await registry?.close();
  });
  // As at Cloudflare, the hub's address has no port.
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));

  let next: NewComputer;
  let npm: Npm;
  /** The conversation that the phone started, or that was typed last: the newest one. */
  let last = "";
  let sessions: OldSession[] = [];

  it("one command brings everything back", async () => {
    const s = stack();
    const hub = new Hub(s);
    const { phone, spaceNs } = s;
    const firstId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    registry = await openRegistry(s);
    const { old, sessions: before } = await withPast(s, registry);
    sessions = before;
    await hub.hasFiles(old);

    const byServer = await step("a server writes a project's .git/config last", "state.md §10.4", async () => {
      let id = "";
      if (sessionsOn) {
        await phone.web("POST", "/v1/machine/start", {});
        id = await hub.start(machineId, "api", "fake:run git config branch.main.remote origin\nfake:echo the server was here", "the server was here");
      } else {
        await takesJobs(s, "api");
        await runs(old, "api", "git config branch.main.remote origin");
      }
      await waitFor("it waits for a review on the old laptop", async (seen) => {
        const out = await old.cliOk("review");
        seen.value = out;
        return out.includes("api/.git/config") ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      await phone.machineAction("stop");
      return id;
    });
    if (sessionsOn) last = await hub.start(firstId, "shop", "fake:write from-the-phone.md written for the phone\nfake:echo hello from the phone", "hello from the phone");
    else {
      put(old.spacePath, "shop/from-the-phone.md", "written for the phone\n");
      last = await talks("claude", old, "shop", ["hello from the old laptop"]);
    }

    const all = [{ id: last, project: "shop", more: [] }, ...(byServer === "" ? [] : [{ id: byServer, project: "api", more: [] }]), ...newestFirst(sessions)];
    await step("the hub gets all of it, also a session of 200 days", "D-877, D-880", () => hub.hasAll(old, all, Object.keys(TOOLS)));
    // It says only the names of the values, and one that goes before it did so waits for nothing (values.md §10.6).
    await namesAtHub(s, { "shop/.env": "" });
    expect(sessions.map((x) => x.days)).toEqual(AGES);
    // Claude would delete a conversation over that age at its next start, so it waits in the hub until somebody opens it.
    const comes = [{ id: last, project: "shop", more: [] }, ...comesBack(sessions)];
    const want: Wanted = { files: work(old.spacePath), sessions: comes, tools: Object.keys(TOOLS) };
    const said = gitSays(old.home, old.spacePath);
    const setup = setupOf(old);
    const [filesBefore, stateBefore, listBefore] = [await hub.files(spaceNs, old), await hub.files(AGENT_NS, old), await hub.sessions(old)];
    await step("no key and no .env value is in the hub", "D-878, state.md §14, §15.1", async () => {
      expect([...filesBefore.keys()].filter((p) => p.endsWith("/.env"))).toEqual([]);
      expect(holding(join(s.runDir, "router", "state"), Object.values(SECRETS))).toEqual([]);
    });

    await old.stop();
    // It is gone for good. The next one belongs to the same person: its folders have the same names.
    const [dir, gone] = [old.o.dir, `${old.o.dir}-gone`];
    renameSync(dir, gone);
    mkdirSync(dir);
    roomFor(s, dir);
    npm = registry.npm(join(dir, "node"));
    next = s.newComputer(HOSTNAME, { dir, npm });

    const back = await step("the new one joins, and everything comes", "D-874, D-877, D-879, D-881", async () => {
      const { back } = await hub.join(next, npm, want);
      await back.everything(240_000);
      return back;
    });
    expect(next.spacePath, "the same place as on the old one").toBe(join(next.home, FOLDER));
    expect(back.wrong, `lunafold back said:\n${back.text}`).toEqual([]);
    const order = [GO_ON, WORK_HERE, EVERYTHING].map((w) => back.when(w) ?? Number.NaN);
    expect(order, back.text).toEqual([...order].sort((a, b) => a - b));
    expect(back.text).not.toMatch(new RegExp(Object.values(SECRETS).join("|")));

    await step("git says the same in each project", "D-879", async () => {
      expect(differences(want.files, work(next.spacePath)), "every file").toEqual([]);
      expect(gitSays(next.home, next.spacePath)).toEqual(said);
      expect(said.shop?.stash).toContain("half of the discount");
      expect(said.shop?.worktrees).toContain(WORKTREE);
      expect(said.api?.remotes).toContain("git@github.com:somebody/api.git");
      expect(await next.cliOk("review"), "the server's change waits as always").toContain("api/.git/config");
      expect(existsSync(join(next.spacePath, "shop", ".env"))).toBe(false);
      expect(existsSync(join(next.spacePath, "shop", ".git/hooks/pre-commit"))).toBe(false);
    });

    await step("every session is there, as old as it was, and without a key", "D-877, D-878", async () => {
      expect(comes.filter((x) => transcriptAt(next.claudeConfigDir, next.spacePath, x) === null)).toEqual([]);
      for (const x of sessions.filter((o) => o.days <= KEPT_DAYS)) {
        const at = transcriptAt(next.claudeConfigDir, next.spacePath, x) as string;
        expect(Math.abs(statSync(at).mtimeMs - x.at), `the time of "${x.title}"`).toBeLessThan(2_000);
        const text = readFileSync(at, "utf8");
        expect(text).toContain(`Done: ${x.title}`);
        const mine = readFileSync(at.replace(dir, gone), "utf8");
        expect(text === mine, `"${x.title}" is as it was, unless it told a key`).toBe(!x.told);
        if (x.told) expect(mine).toContain(SECRETS.printed);
      }
      if (sessionsOn) expect(back.text, "the server's session is named, and stays there").toContain("1 session is open on e2e-machine and stays there.");
      expect(holding(dir, Object.values(SECRETS))).toEqual([]);
      // One that had no name yet may have got its first line as its name meanwhile.
      const unnamed = new Set(listBefore.filter((x) => x.title === null).map((x) => x.sessionId));
      const list = (l: Awaited<ReturnType<Hub["sessions"]>>) => l.map((x) => [x.sessionId, unnamed.has(x.sessionId) ? null : x.title, x.lastActivityAt]);
      expect(list(await hub.sessions(next)), "the list has them as before, in the same order").toEqual(list(listBefore));
    });

    await step("Claude's setup is there without its key, and the tools", "D-874, D-876, D-881", async () => {
      const servers = (setup.servers ?? {}) as Record<string, { env?: Record<string, string> }>;
      delete servers.issues?.env?.ISSUES_TOKEN;
      expect(setupOf(next)).toEqual({ ...setup, servers });
      expect(npm.tools()).toEqual(TOOLS);
      expect([npm.runs("tidynotes"), npm.runs("greet")]).toEqual(["tidynotes 2.0.1", "greet 1.4.0"]);
      expect(registry?.refused).toEqual([]);
    });

    await step("the hub lost nothing, and no setup went up", "D-725, D-874", async () => {
      const own = `config/devices/${next.deviceId}/`;
      const versions = (m: Stored) => [...m].filter(([p]) => !p.startsWith(own)).map(([p, e]) => `${p} ${e.version}`).sort();
      expect(versions(await hub.files(spaceNs, next))).toEqual(versions(filesBefore));
      expect(versions(await hub.files(AGENT_NS, next))).toEqual(versions(stateBefore));
    });

    await step("the page has the same counts", "stream.md §7.6; files-api.md §12", async () => {
      type Count = { here: number; all: number; bytes: number };
      const report = await waitFor("the page says that everything is back", async (seen) => {
        const d = (await phone.devices()).find((x) => x.deviceId === next.deviceId) as { restore?: { state: string; projects?: Count; sessions?: Count; tools?: Count } } | undefined;
        seen.value = d?.restore;
        return d?.restore?.state === "everything" ? d.restore : undefined;
      }, { timeoutMs: 60_000 });
      expect(report.projects).toMatchObject({ here: 7, all: 7, bytes: 0 });
      expect(report.sessions).toMatchObject({ here: comes.length, all: comes.length, bytes: 0 });
      expect(report.tools).toMatchObject({ here: 2, all: 2 });
    });

    await step("lunafold back says the same when it is asked again", "state.md §13.8", async () => {
      const now = await next.cliOk("back");
      expect(untrue(now, here(next, npm, want), want), now).toEqual([]);
      expect(now).toMatch(/Everything (that can come )?is back on MacBook-Air/);
      expect(now).toMatch(new RegExp(`Sessions\\s+${comes.length} of ${comes.length}`));
      expect(now).toMatch(/Tools\s+2 of 2/);
    });
  }, 900_000);

  it("lunafold back names what does not come: the values of the .env files, and the server with a key of its own", async () => {
    const now = await next.cliOk("back");
    expect(now, "the values wait for a computer that has them (values.md §10.6)").toMatch(/0 of 1 project has its values\.\s+1 waits for \S+ to be on/);
    expect(now).toMatch(/issues/);
  }, 60_000);

  it("the owner goes on, and the lost laptop is removed", async () => {
    const s = stack();
    const hub = new Hub(s);
    const nextId = next.deviceId as string;
    await step("the last conversation goes on where it was", "D-450", () => hub.goOn(last, next, "shop", "on the new laptop"));

    await step("claude --resume goes on with yesterday's", "agents.md §4.4", async () => {
      const id = newestFirst(sessions)[0]?.id as string;
      if (!sessionsOn) return hub.goOn(id, next, newestFirst(sessions)[0]!.project, "a day later");
      const tui = new ManagedProcess("terminal", {
        command: next.lunafold,
        args: ["claude", "--resume", id],
        env: { ...next.env(), [FAKE_TUI_ENV]: next.lunafold },
        cwd: join(next.spacePath, "shop"),
        logFile: join(s.logsDir, "resume.log"),
      });
      await waitFor("it is open in the terminal of the new laptop", async (seen) => {
        const ss = await s.phone.session(id);
        seen.value = ss;
        return (ss.attached as { deviceId?: string } | null)?.deviceId === nextId ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      await tui.stop({ graceMs: 20_000, group: true });
    });

    await step("the lost laptop is removed, and its oldest session still goes on", "files-api.md §12", async () => {
      await s.phone.removeDevice(s.boot.laptop.device.deviceId);
      const oldest = newestFirst(sessions).at(-1) as OldSession;
      expect(transcriptAt(next.claudeConfigDir, next.spacePath, oldest), "it waited in the hub until now").toBeNull();
      if (!sessionsOn) {
        // The page opens none. The owner tells Claude to keep its conversations for longer, and it comes.
        edit(next, (o) => (o.cleanupPeriodDays = 3650));
        await waitFor("it comes", () => transcriptAt(next.claudeConfigDir, next.spacePath, oldest) ?? undefined, { timeoutMs: SYNC_MS });
      }
      await hub.goOn(oldest.id, next, oldest.project, "after more than half a year");
      expect(readFileSync(transcriptAt(next.claudeConfigDir, next.spacePath, oldest) as string, "utf8")).toContain(`Done: ${oldest.title}`);
      expect(npm.tools(), "its tools stay").toEqual(TOOLS);
    });
  }, 420_000);
});

describe.skipIf(gate.binaries === null)("another laptop, and the old one stays", () => {
  let registry: PublicRegistry | null = null;
  afterAll(async () => {
    await registry?.close();
  });
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, laptopRoom: true, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));

  it("changes nothing on the old one, and after a week apart both have everything", async () => {
    const s = stack();
    const hub = new Hub(s);
    registry = await openRegistry(s);
    const { old, npm: oldNpm, sessions } = await withPast(s, registry);
    await hub.hasAll(old, sessions, Object.keys(TOOLS));
    const want: Wanted = { files: atAnotherPath(work(old.spacePath)), sessions: comesBack(sessions), tools: Object.keys(TOOLS) };
    const mine = (): Record<string, unknown> => ({
      files: writes(old.spacePath),
      setup: writes(old.claudeConfigDir),
      servers: readFileSync(join(old.home, ".claude.json"), "utf8"),
      tools: oldNpm.tools(),
    });
    const before = mine();

    const dir = join(s.runDir, "n");
    mkdirSync(dir);
    roomFor(s, dir);
    const npm = registry.npm(join(dir, "node"));
    const next = s.newComputer(HOSTNAME, { dir, npm });
    await step("the other laptop has everything", "D-874, D-877", async () => {
      const { back } = await hub.join(next, npm, want);
      await back.everything(240_000);
      expect(back.wrong, `lunafold back said:\n${back.text}`).toEqual([]);
      expect(differences(want.files, work(next.spacePath))).toEqual([]);
      expect(setupOf(next).hook, "the hook starts its script in this home folder").toEqual(setupOf(old).hook);
      expect(JSON.stringify(setupOf(next))).not.toContain(old.home);
    });
    await step("none of the old one's files was touched", "D-725, D-874", async () => {
      await old.control.flush();
      expect(mine()).toEqual(before);
      expect(existsSync(join(old.home, ".lunafold", "kept")), "nothing of it was replaced").toBe(false);
    });

    await old.stop();
    await step("a week passes, and both are used", "D-870, D-871", async () => {
      // On the old one, offline: a new file, an edit, a skill, a rule and a setting. A clock of a week ago says when.
      const week = (Date.now() - 7 * 24 * 60 * 60 * 1000) / 1000;
      const offline = (root: string, path: string, text: string): void => {
        put(root, path, text);
        utimesSync(join(root, path), week, week);
      };
      offline(old.spacePath, "site/on the train.md", "written offline\n");
      offline(old.spacePath, "site/src/part-0/file-4.ts", "export const offline = true;\n");
      offline(old.claudeConfigDir, "skills/train/SKILL.md", "---\nname: train\n---\nFrom the old one.\n");
      put(old.claudeConfigDir, "CLAUDE.md", `${readFileSync(join(old.claudeConfigDir, "CLAUDE.md"), "utf8")}Prefer small changes.\n`);
      edit(old, (o) => (o.outputStyle = "short"));
      // On the new one: other files, another rule and another setting.
      put(next.spacePath, "site/at the new desk.md", "written on the new one\n");
      put(next.spacePath, "lab/src/part-0/file-0.ts", "export const fresh = true;\n");
      rmSync(join(next.claudeConfigDir, "commands/tidy.md"));
      put(next.claudeConfigDir, "CLAUDE.md", `Say what you changed.\n${readFileSync(join(next.claudeConfigDir, "CLAUDE.md"), "utf8")}`);
      edit(next, (o) => (o.effortLevel = "high"));
      const id = sessionsOn ? await hub.start(next.deviceId as string, "site", "fake:echo at the new desk", "at the new desk") : await talks("claude", next, "site", ["at the new desk"]);
      sessions.push({ id, project: "site", title: "", days: 0, at: Date.now(), told: false, more: [] });
      const later = writeSession(old.claudeConfigDir, old.spacePath, { project: "lab", days: 7, title: "On the train" });
      sessions.push(later);
      await waitFor("the hub has the new one's setup", async (seen) => {
        const text = await hubText(s, next, "config/settings.json");
        seen.value = text;
        return text.includes("effortLevel") ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    });

    await step("the old one is back: both have everything", "D-874 to D-876", async () => {
      await old.start();
      await waitFor("both folders, setups and conversations are the same", (seen) => {
        const files = differences(atAnotherPath(work(old.spacePath)), work(next.spacePath));
        const [a, b] = [JSON.stringify(setupOf(old)).replaceAll(SECRETS.server, ""), JSON.stringify(setupOf(next))];
        const apart = comesBack(sessions).filter((x) => [old, next].some((c) => transcriptAt(c.claudeConfigDir, c.spacePath, x) === null)).map((x) => x.title);
        const setups = [old, next].map((c) => [rules(c), settings(c).outputStyle, settings(c).effortLevel, existsSync(join(c.claudeConfigDir, "skills/train/SKILL.md")), existsSync(join(c.claudeConfigDir, "commands/tidy.md"))]);
        seen.value = { files: files.slice(0, 8), a, b, apart, setups };
        const both = [["Say what you changed.", "Be brief.", "Run the tests before you say that it works.", "Prefer small changes."], "short", "high", true, false];
        return files.length === 0 && apart.length === 0 && setups.every((x) => JSON.stringify(x) === JSON.stringify(both)) ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
      expect([...work(old.spacePath).keys()].filter((p) => CONFLICT_COPY.test(p))).toEqual([]);
      expect(readFileSync(join(next.spacePath, "site/on the train.md"), "utf8")).toBe("written offline\n");
      expect(readFileSync(join(old.spacePath, "lab/src/part-0/file-0.ts"), "utf8")).toBe("export const fresh = true;\n");
      expect(JSON.stringify(setupOf(old)), "its key is still its own").toContain(SECRETS.server);
      // The old one may have gone before it sealed the project's value for the new one (values.md §10): then it does that now.
      await waitFor("the project's value came, sealed", () => existsSync(join(next.spacePath, "shop", ".env")) ? true : undefined, { timeoutMs: SYNC_MS });
      const { env: own, ...others } = SECRETS;
      // A conversation that came after the value has it again where the text had it (state.md §15.1).
      const talks = join(next.claudeConfigDir, "projects");
      expect(holding(dir, [own]).filter((p) => !p.startsWith(talks)), "the project's own value").toEqual([join(next.spacePath, "shop", ".env")]);
      expect(holding(dir, Object.values(others)), "and nobody else's keys").toEqual([]);
      const kept = readdirSync(join(old.home, ".lunafold", "kept"), { recursive: true }).map(String);
      expect(kept.some((p) => p.endsWith("commands/tidy.md")), `what went is kept: ${kept.join(", ")}`).toBe(true);
    });
  }, 900_000);
});

/** One change of settings.json, as a person makes it. */
function edit(c: Laptop, change: (settings: Record<string, unknown>) => void): void {
  const o = settings(c);
  change(o);
  put(c.claudeConfigDir, "settings.json", `${JSON.stringify(o, null, 2)}\n`);
}
const settings = (c: Laptop) => JSON.parse(readFileSync(join(c.claudeConfigDir, "settings.json"), "utf8")) as Record<string, unknown>;
const rules = (c: Laptop) => readFileSync(join(c.claudeConfigDir, "CLAUDE.md"), "utf8").trim().split("\n");

describe.skipIf(gate.binaries === null || !DISK_IMAGES)("a new laptop with a small disk", () => {
  const MB = 1024 * 1024;
  const DISK_MB = 90;
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: FOLDER, routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));

  it("keeps a part of the disk free and says what waits", async () => {
    const s = stack();
    const hub = new Hub(s);
    const old = s.laptop as Laptop;
    makeProjects(old.home, old.spacePath);
    makeSetup(old);
    // Together more than the disk has. Yesterday's is small.
    const sessions = [1, 2, 3, 4, 5, 6, 7].map((days) => writeSession(old.claudeConfigDir, old.spacePath, { project: "shop", days, title: `Session ${days}`, padding: days === 1 ? 1_000 : 15 * MB }));
    await hub.hasAll(old, sessions, []);
    const want: Wanted = { files: atAnotherPath(work(old.spacePath)), sessions: newestFirst(sessions), tools: [] };

    const dir = join(s.runDir, "n");
    s.disks.push(new DiskImage(dir, DISK_MB));
    // The rule of a test that fills a disk: it is a small one.
    expect(space(dir).total).toBeLessThan(100 * MB);
    const next = s.newComputer(HOSTNAME, { dir });
    let least = 1;
    const watch = setInterval(() => {
      const { total, free } = space(dir);
      least = Math.min(least, free / total);
    }, 100);
    try {
      const { back } = await hub.join(next, null, want);
      await back.says(GO_ON, SYNC_MS);
      const line = await waitFor("it says that the disk has no room", (seen) => {
        seen.value = back.text;
        return back.lines.find((l) => /disk|room|space/i.test(l.text))?.text;
      }, { timeoutMs: SYNC_MS });
      expect(line).toMatch(/session/i);
      const now = await waitFor("the projects are here", (seen) => {
        const h = here(next, null, want);
        seen.value = `${h.projects.length} of 7; not the same: ${differences(want.files, work(next.spacePath)).slice(0, 12).join(", ")}`;
        return h.projects.length === 7 ? h : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(now.sessions[0], "the newest session is here").toBe(want.sessions[0]?.id);
      expect(now.sessions.length, "and not all of them").toBeLessThan(sessions.length);
      expect(back.wrong, back.text).toEqual([]);
      expect(back.text).not.toMatch(/Your work is here|Everything is back/);
    } finally {
      clearInterval(watch);
    }
    expect(least, "the part of the disk that was free at the worst moment").toBeGreaterThan(0.13);
  }, 600_000);
});
