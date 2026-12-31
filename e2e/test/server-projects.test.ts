// A server gets only the projects that are used there (contracts/server-projects.md): the real daemon, hub and runner,
// without sessions of Lunafold's own, and between the hub and the runner a proxy that keeps every byte the server hears.
// The owner has a project that is used on the server, one that never is, and a private one beside the used one. A marked
// word stands in everything that the last two are made of. At the end it is nowhere on the server and in nothing that it
// heard, and the word of the used project is. A project is used once a command ran in it there: the owner types it.
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { appendFileSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { Elsewhere } from "../src/elsewhere.ts";
import { harnessEnv, port } from "../src/paths.ts";
import { localTree, step } from "../src/scenario.ts";
import { SeenByServer, words } from "../src/seen-by-server.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const run = promisify(execFile);
const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const OFF = { LUNAFOLD_SESSIONS: "off" };
const NOTHING = "Nothing was started";
/** What the server may never hear, and what it has to: each kind of thing with a word of its own. */
const id = randomBytes(4).toString("hex");
const [PRIVATE, USED] = [`quokka${id}`, `wombat${id}`];
const KINDS = ["text", "name", "folder", "branch", "message", "tree"];

interface Project {
  root: string;
  servers?: string[];
}
interface Warning {
  code: string;
  deviceId: string | null;
  details?: Record<string, unknown>;
}

if (gate.binaries === null) {
  it.skip(`a server's projects wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("a server gets only the projects that are used there", () => {
  const linePort = port(env.portBase, "line");
  const stack = useStack(() =>
    startStack({
      env,
      binaries: gate.binaries,
      idleExitS: 3600,
      routerVars: OFF,
      laptopEnv: OFF,
      runnerEnv: { ...OFF, LUNAFOLD_TEST_SERVER_LISTS: "1" }, // the list is asleep (whole-folder.md §1)
      runnerRouterUrl: `https://localhost:${linePort}`,
    }),
  );

  it("brings the used project whole, and no word of the others", async () => {
    const s = stack();
    const { phone, space, laptop, runner, provider } = s;
    if (laptop === null || runner === null || provider === null) throw new Error("the stack has no laptop or no runner");
    const server = s.machine.device.deviceId;
    const here = (...p: string[]) => join(laptop.spacePath, ...p);
    const there = (...p: string[]) => join(runner.spaceRoot(space.davName), ...p);
    const git = async (cwd: string, ...args: string[]) =>
      (
        await run("git", args, {
          cwd,
          encoding: "utf8",
          env: { PATH: process.env.PATH ?? "", HOME: laptop.home, GIT_CONFIG_NOSYSTEM: "1", GIT_AUTHOR_NAME: "e2e", GIT_AUTHOR_EMAIL: "e2e@example.invalid", GIT_COMMITTER_NAME: "e2e", GIT_COMMITTER_EMAIL: "e2e@example.invalid" },
        })
      ).stdout;
    const write = (path: string, text: string | Buffer) => {
      mkdirSync(dirname(path), { recursive: true });
      writeFileSync(path, text);
    };
    /** A repository in which every kind of thing has the word; `null` for one without it. */
    const project = async (root: string, word: string | null) => {
      const w = (kind: string) => (word === null ? kind : `${word}-${kind}`);
      write(here(root, "README.md"), "first\n");
      await git(here(root), "init", "-q", "-b", "main");
      write(here(root, "src", "text.txt"), `${w("text")}\n`);
      write(here(root, `${w("name")}.txt`), "a file\n");
      write(here(root, w("folder"), "a.txt"), "a folder\n");
      await git(here(root), "add", ".");
      await git(here(root), "commit", "-q", "-m", w("message"));
      await git(here(root), "branch", w("branch"));
      if (word !== null) await git(here(root), "worktree", "add", "-q", "-b", `${word}-tree`, here(root, "trees", `${word}-tree`));
      write(here(root, "README.md"), "changed, and in no commit\n");
    };
    const settled = async (what: string) => {
      await laptop.control.flush(); // its watcher tells of a new project in parts, and it is at rest between two of them
      await waitFor(what, async (seen) => {
        const sp = (await laptop.control.status()).spaces.find((x) => x.spaceId === space.spaceId);
        seen.value = sp;
        return sp?.state === "idle" && sp.pendingUploads === 0 && sp.pendingDownloads === 0 ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    };
    /** The versions of all that the hub has below some folders. */
    const inHub = async (...roots: string[]) => {
      const out: string[] = [];
      for (let cursor = ""; ; ) {
        const q = cursor === "" ? "" : `?cursor=${encodeURIComponent(cursor)}`;
        const page = (await phone.bearer<{ entries: { path: string; version: number }[]; nextCursor: string | null }>(laptop.deviceToken(), "GET", `/v1/ns/${space.spaceId}/index${q}`)).body;
        out.push(...page.entries.filter((e) => roots.some((r) => e.path === r || e.path.startsWith(`${r}/`))).map((e) => `${e.version} ${e.path}`));
        if (page.nextCursor === null) return out;
        cursor = page.nextCursor;
      }
    };
    const onDisk = (root: string) => [...localTree(root)].sort(([a], [b]) => (a < b ? -1 : 1));
    /** The server has said that it has all that is meant for it. */
    const serverInSync = () =>
      waitFor("the server is in sync", async (now) => {
        const sync = (await phone.devices()).find((d) => d.deviceId === server)?.fileSync;
        now.value = sync;
        return sync?.state === "in_sync" ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    const servers = async () => Object.fromEntries((await phone.web<{ projects: Project[] }>("GET", `/v1/projects?spaceId=${space.spaceId}`)).body.projects.map((p) => [p.root, p.servers]));
    /** The owner types a command for the server in a folder. It comes back once the command runs there, or cannot. */
    const type = async (folder: string, ...command: string[]): Promise<string> => {
      const r = await laptop.cliIn(here(folder), "run", MACHINE_NAME, "--without-env", "--", ...command);
      return r.stdout + r.stderr;
    };
    /** What the owner reads once the command is over: its last output, or why nothing was started. */
    const over = async (folder: string, said: string): Promise<string> => {
      if (said.includes(NOTHING)) return said;
      const id = /job_[0-9a-hjkmnp-tv-z]{26}/.exec(said)?.[0] ?? "no job";
      return waitFor(`the end of the command in ${folder}`, async (now) => {
        const { stdout, stderr } = await laptop.cliIn(here(folder), "jobs", "read", id);
        now.value = [said, stdout, stderr];
        return /\bended .*\bafter\b/.test(stdout) || stdout.includes(NOTHING) ? stdout : undefined;
      }, { timeoutMs: SYNC_MS });
    };
    const use = async (folder: string) => over(folder, await type(folder, "cat", "README.md"));
    /** The server keeps the files of a command as they are until it has noted the command's end, also over a restart of its own (state.md §8.4). */
    const noted = () =>
      waitFor("the server has noted the end of its commands", (now) => {
        const dir = join(runner.data, "state", "starts");
        const notes = readdirSync(dir).filter((f) => f.endsWith(".json")).map((f) => JSON.parse(readFileSync(join(dir, f), "utf8")) as { state: string; endedAt?: number });
        return (now.value = notes.filter((n) => n.state === "started" && n.endedAt === undefined)).length === 0 ? true : undefined;
      }, { timeoutMs: SYNC_MS });

    const stop = async () => {
      await fetch(`${provider.url}/stop`, { method: "POST" });
      await waitFor("the runner has ended", () => (provider.current === null ? true : undefined), { timeoutMs: SYNC_MS });
    };
    const start = () => fetch(`${provider.url}/start`, { method: "POST" }); // as Docker starts a container again

    const seen = new SeenByServer({ port: linePort, hub: s.router.url, certs: s.certs });
    await seen.listen();
    try {
      const bank = `work/${PRIVATE}-bank`;
      let lab = "lab";
      await step("a computer has a used project, two private ones and one without a word", "A1 sync of .git (state.md §12), environment values (values.md §4)", async () => {
        write(here("work", ".gitignore"), "*.log\n");
        for (const [root, word] of [["work/shop", USED], [bank, PRIVATE]] as const) {
          write(here(root, ".gitignore"), ".env\n");
          write(here(root, ".env"), `${word}_TOKEN=${word}-not-real\n`);
        }
        await project("work/shop", USED);
        write(here("work", "shop", "assets", "film.mov"), randomBytes(9 * 1024 * 1024));
        await project(bank, PRIVATE);
        await project(lab, PRIVATE);
        await project("work/plain", null);
        await waitFor("the hub has all four", async () => {
          const roots = Object.keys(await servers());
          return ["work/shop", bank, lab, "work/plain"].every((r) => roots.includes(r)) ? true : undefined;
        }, { timeoutMs: SYNC_MS });
        await waitFor("the hub knows of both environment files", async (now) => {
          const { files } = (await phone.bearer<{ files: Project[] }>(laptop.deviceToken(), "GET", "/v1/values")).body;
          now.value = files;
          return ["work/shop", bank].every((r) => files.some((f) => f.root === r)) ? true : undefined;
        }, { timeoutMs: SYNC_MS });
        await settled("the computer has sent everything");
      });

      await step("a new server has no file", "server-projects.md §1", async () => {
        await phone.machineAction("start");
        await serverInSync();
        expect(existsSync(there()) ? readdirSync(there()) : []).toEqual([]);
        const now = await servers();
        expect([now["work/shop"], now[bank], now[lab], now["work/plain"]]).toEqual([[], [], [], []]);
      });

      await step("a project that is used comes whole, also when the server dies in the middle", "A job brings its project (server-projects.md §3, jobs.md §13.4)", async () => {
        const held = seen.holdContentsAfter(1);
        const first = type("work/shop", "cat", "README.md");
        await held;
        const dead = provider.current;
        if (dead === null) throw new Error("the runner does not run");
        dead.killGroup("SIGKILL");
        await dead.wait();
        seen.release();
        expect(onDisk(there("work", "shop")), "it died in the middle").not.toEqual(onDisk(here("work", "shop")));
        await start();
        // The start goes on by itself, and its command finds what the owner sees.
        expect(await over("work/shop", await first)).toContain("changed, and in no commit");
        // Hooks and .env never sync. The .git file of a worktree and git's notes of it have the path of the computer that made it,
        // which leads nowhere on the server (state.md §12.1).
        const synced = (root: string) => onDisk(root).filter(([p]) => !/(^|\/)(\.env|\.git(\/(hooks|worktrees)\/.*)?)$/.test(p));
        expect(synced(there("work", "shop"))).toEqual(synced(here("work", "shop")));
        expect(await git(there("work", "shop"), "log", "--format=%s", `${USED}-branch`)).toBe(`${USED}-message\n`);
        expect(readdirSync(there()), "nothing else of the linked folder").toEqual(["work"]);
        expect(readdirSync(there("work")).sort(), "nothing else of its group").toEqual([".gitignore", "shop"]);
        await waitFor("the hub names the server for this project alone", async (now) => {
          const has = await servers();
          now.value = has;
          return JSON.stringify([has["work/shop"], has[bank], has[lab], has["work/plain"]]) === JSON.stringify([[server], [], [], []]) ? true : undefined;
        }, { timeoutMs: SYNC_MS });
      });

      await step("the page names the server for its project also while it is off and while it starts", "server-projects.md §6", async () => {
        const said = new Set<string>();
        let on = true;
        const watch = (async () => {
          for (; on; await sleep(50)) said.add(JSON.stringify((await servers())["work/shop"]));
        })();
        try {
          await stop();
          await start();
          await serverInSync();
        } finally {
          on = false;
          await watch;
        }
        expect([...said]).toEqual([JSON.stringify([server])]);
      });

      await step("the server asks what is missing of environment values for its own project alone", "`within` of GET /v1/values/mine (values.md §6.1)", async () => {
        seen.cut(); // it asks after every welcome
        await waitFor("the hub names the used project", (now) => {
          now.value = seen.heard.map((h) => h.what).filter((what) => what.includes("/v1/values/mine"));
          return seen.hears('"root":"work/shop"').some((what) => what.startsWith("GET /v1/values/mine?within=")) ? true : undefined;
        }, { timeoutMs: SYNC_MS });
      });

      await step("a conflict copy of a private file that the owner moves into the used project does not say of which file it is one", "`conflictOf` (server-projects.md §2)", async () => {
        const from = `${bank}/README (conflict from another computer).md`;
        await (await Elsewhere.add(s, "e2e-elsewhere")).saves(from, "another text\n", { conflictOf: { path: `${bank}/README.md`, deviceName: "e2e-elsewhere", at: Date.now() } });
        await waitFor("the computer has it", () => (existsSync(here(from)) ? true : undefined), { timeoutMs: SYNC_MS });
        renameSync(here(from), here("work", "shop", "mine.txt"));
        await waitFor("the server has it", () => (existsSync(there("work", "shop", "mine.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
        expect(seen.hears("mine.txt"), "in what the server heard").not.toEqual([]);
      });

      await step("a private project that is renamed and changed meanwhile is no news for the server", "`within` of the feed (files-api.md §8.2)", async () => {
        renameSync(here(lab), here(`${PRIVATE}-lab`));
        lab = `${PRIVATE}-lab`;
        write(here(bank, `${PRIVATE}-later.txt`), `${PRIVATE}\n`);
        await git(here(bank), "add", ".");
        await git(here(bank), "commit", "-q", "-m", `${PRIVATE}-later`);
        await waitFor("the hub has the new name", async () => ((await inHub(lab)).length > 0 && (await inHub("lab")).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
        await settled("the computer has sent everything");
      });
      const others = [bank, lab, "work/plain", "work/.gitignore"];
      const hubBefore = await inHub(...others);
      const diskBefore = () => [bank, lab, "work/plain"].map((r) => onDisk(here(r)));
      const before = diskBefore();

      await step("what a program on the server writes beside the project comes to the computer", "server-projects.md §4", async () => {
        write(there("work", "runs", "one", "result.txt"), "42\n");
        await waitFor("the result on the computer", () => (existsSync(here("work", "runs", "one", "result.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
        expect(readdirSync(there("work")).sort()).toEqual([".gitignore", "runs", "shop"]);
      });

      await step("a folder with the name of the owner's own project stays on the server, and the page says it", "stays_on_server (server-projects.md §4)", async () => {
        write(there("work", "plain", "README.md"), "of the server\n");
        const w = await waitFor("the warning", async (now) => {
          const all = ((await phone.status()) as { warnings: Warning[] }).warnings;
          now.value = all;
          return all.find((x) => x.code === "stays_on_server");
        }, { timeoutMs: SYNC_MS });
        expect(w).toMatchObject({ deviceId: server, details: { spaceId: space.spaceId, path: "work/plain", reason: "taken" } });
        expect(await use("work/plain")).toContain(`${NOTHING}: ${MACHINE_NAME} says: "${MACHINE_NAME} has its own work/plain. `);
        expect(readFileSync(here("work", "plain", "README.md"), "utf8")).toBe("changed, and in no commit\n");
        expect(readdirSync(there("work", "plain")), "nothing is mixed").toEqual(["README.md"]);
      });

      await step("a program on the server that deletes the whole group takes what the server had, and nothing else", "server-projects.md §5", async () => {
        // A worktree's .git file with the path of the computer is not on the server, so no delete of the server takes it.
        await git(here("work", "shop"), "worktree", "remove", "--force", here("work", "shop", "trees", `${USED}-tree`));
        await waitFor("the server has heard of it", () => (existsSync(there("work", "shop", "trees", `${USED}-tree`)) ? undefined : true), { timeoutMs: SYNC_MS });
        await settled("the computer has sent everything");
        await serverInSync();
        // The last thing there would come again: a linked folder that is suddenly empty is filled anew (state.md §9).
        write(there("last.txt"), "of the server\n");
        await waitFor("the last file on the computer", () => (existsSync(here("last.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
        rmSync(there("work"), { recursive: true });
        await waitFor("the project is gone from the computer, as one that is deleted there", () => (!existsSync(here("work", "shop", "README.md")) && !existsSync(here("work", "runs", "one")) ? true : undefined), { timeoutMs: SYNC_MS });
        await settled("the computer is at rest");
        await waitFor("the server has only the last file", (now) => JSON.stringify(now.value = readdirSync(there())) === '["last.txt"]' ? true : undefined, { timeoutMs: SYNC_MS });
        expect(readFileSync(here("work", ".gitignore"), "utf8")).toBe("*.log\n");
        expect(diskBefore(), "the other projects on the computer").toEqual(before);
        expect(await inHub(...others), "and in the hub").toEqual(hubBefore);
      });

      await step("a used project that is renamed leaves the server, and a private one that takes its old name does not come", "server-projects.md §3 and §4", async () => {
        const send = async (word: string | null) => {
          await project("app", word);
          await waitFor("the hub has a project there", async () => ((await inHub("app")).length > 0 ? true : undefined), { timeoutMs: SYNC_MS });
          await settled("the computer has sent all of it");
        };
        write(here("app", ".gitignore"), "data/\n");
        await send(null);
        expect(await use("app")).toContain("changed, and in no commit");
        write(there("app", "data", "result.txt"), "git ignores it\n"); // of a job
        await noted(); // a project that is renamed while a command runs in it is another story
        await stop();
        renameSync(here("app"), here("store"));
        await waitFor("the hub has the new name", async () => ((await inHub("store")).length > 0 && (await inHub("app")).length === 0 ? true : undefined), { timeoutMs: SYNC_MS });
        await send(PRIVATE);
        const hub = await inHub("app", "store");
        await start();
        await serverInSync();
        expect(onDisk(there()).map(([p]) => p), "what git ignores stays, and nothing comes").toEqual(["app/data/result.txt", "last.txt"]);
        expect(await inHub("app", "store"), "and nothing of it goes up").toEqual(hub);
        const now = await servers();
        expect([now["app"], now["store"]]).toEqual([[], []]);
      });

      await step("the server heard every word of the used project and none of the others", "server-projects.md §2", async () => {
        await stop();
        const log = readFileSync(runner.o.logFile, "utf8");
        const serversDisk = [runner.data, runner.home, runner.tmpDir];
        expect(seen.unread, "the proxy could read everything").toEqual([]);
        for (const kind of KINDS) {
          expect(seen.hears(`${USED}-${kind}`), `the used project's ${kind}`).not.toEqual([]);
        }
        expect(seen.hears(PRIVATE), "in what the server heard").toEqual([]);
        expect(words(PRIVATE, ...serversDisk), "on the server's disk: folders, database, logs and state").toEqual([]);
        expect(log.includes(PRIVATE), "in the server's log").toBe(false);
        // The same look finds what is there.
        appendFileSync(join(runner.data, "last.txt"), PRIVATE);
        expect(words(PRIVATE, ...serversDisk)).toEqual([join(runner.data, "last.txt")]);
      });
    } finally {
      await seen.close();
    }
  }, 300_000);
});
