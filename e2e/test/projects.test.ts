// Projects (state.md §17): the owner links one folder and every project in it shows up by itself. Real repositories on
// two computers, their real daemons and the real router. A dozen repositories (one inside another, one without a
// commit), a worktree and two folders where a session ran are found, and nothing else is. Renamed, moved and replaced on
// either computer, each keeps its id and its sessions, and no folder comes back at an old place for what a computer
// keeps to itself there. Both computers print the router's list with `lunafold projects`. While Lunafold runs no sessions of
// its own somebody types them: such a one keeps its project and every word when the folder moves, and what is typed at the
// new place goes on there on the other computer.
import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import type { HttpError } from "../src/http.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { step } from "../src/scenario.ts";
import { SPACE_NAME, startStack } from "../src/stack.ts";
import { comesTo, knownAt, talks, withReplies } from "../src/talk.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const run = promisify(execFile);
const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
/** Each with one commit. With `app/vendor/kit` inside one of them and `empty`, which has none, they are a dozen. */
const REPOSITORIES = ["api", "app", "cli", "docs", "infra", "lib", "mobile", "site", "ui", "web"];

if (gate.binaries === null) {
  it.skip(`projects wait for: ${gate.missing.join("; ")}`, () => {});
}

interface Project {
  projectId: string;
  root: string;
  kind: string;
  name: string;
  mainProjectId: string | null;
  parentProjectId: string | null;
  state: string;
  lastActivityAt: number | null;
}

/** What a list says of each project, without the time of its last session. */
const told = (list: Project[]) => list.map((p) => [p.projectId, p.root, p.kind, p.name, p.mainProjectId, p.parentProjectId, p.state]);

describe.skipIf(gate.binaries === null)("projects show up by themselves and stay themselves", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("keeps the ids and the sessions of projects that are renamed and moved, on two computers", async () => {
    const s = stack();
    const laptop = s.laptop;
    if (laptop === null) throw new Error("the stack has no laptop");
    const { phone, space } = s;
    const dir = (...p: string[]) => join(laptop.spacePath, ...p);
    // Never execFileSync here: while it runs, this process does not see the router close an idle connection.
    const git = async (l: Laptop, cwd: string, ...args: string[]) =>
      (
        await run("git", args, {
          cwd,
          encoding: "utf8",
          env: { PATH: process.env.PATH ?? "", HOME: l.home, GIT_CONFIG_NOSYSTEM: "1", GIT_AUTHOR_NAME: "e2e", GIT_AUTHOR_EMAIL: "e2e@example.invalid", GIT_COMMITTER_NAME: "e2e", GIT_COMMITTER_EMAIL: "e2e@example.invalid" },
        })
      ).stdout;
    const v = await s.viewer(["sessions"]);
    const fetched = async () => (await phone.web<{ projects: Project[] }>("GET", `/v1/projects?spaceId=${space.spaceId}`)).body.projects;
    /** The projects by their folder, in the router's order, once `ready` takes them; the viewer's last list says the same. */
    const projects = (what: string, ready: (p: Map<string, Project>) => boolean) =>
      waitFor(
        what,
        async (seen) => {
          const list = await fetched();
          seen.value = list.map((p) => `${p.root || "(top)"}: ${p.kind} ${p.state}`);
          const pushed = v.frames.findLast((f) => f.type === "projects.changed" && f.spaceId === space.spaceId)?.projects as Project[] | undefined;
          const same = JSON.stringify(pushed?.map((p) => [p.projectId, p.root, p.kind, p.state])) === JSON.stringify(list.map((p) => [p.projectId, p.root, p.kind, p.state]));
          const byRoot = new Map(list.map((p) => [p.root, p]));
          return same && ready(byRoot) ? byRoot : undefined;
        },
        { timeoutMs: SYNC_MS },
      );
    const start = async (cwd: string) => {
      if (!sessionsOn) return talks("claude", laptop, cwd, ["hello"]);
      const req = await phone.createSession(space.spaceId, "fake:echo hello", cwd);
      return waitFor(`a session in ${cwd}`, async (seen) => {
        const r = await phone.sessionRequest(req.requestId);
        seen.value = r;
        if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
        if (r.state !== "created" || r.sessionId === null) return undefined;
        return (await phone.session(r.sessionId)).state === "idle" ? r.sessionId : undefined;
      }, { timeoutMs: SYNC_MS });
    };
    /** The project of a session, undefined while the router does not know the session. */
    const projectOf = async (id: string) =>
      (await (sessionsOn ? phone.web<{ projectId?: string }>("GET", `/v1/sessions/${id}`, undefined, [404]) : phone.bearer<{ projectId?: string }>(laptop.deviceToken(), "GET", `/v1/sessions/${id}`, undefined, [200, 404]))).body?.projectId;
    const belongs = (what: string, id: string, project: string) =>
      waitFor(what, async (seen) => ((seen.value = await projectOf(id)) === project ? true : undefined), { timeoutMs: SYNC_MS });
    const moved = async (id: string) =>
      (
        await phone.prompt(id, "fake:echo again").then(
          () => null,
          (e: unknown) => e as HttpError,
        )
      )?.body;
    /** Whether the router's index has an entry at `path` (files-api.md §7.3). */
    const inIndex = async (path: string) => {
      const res = await phone.web<{ deleted?: boolean }>("GET", `/v1/ns/${space.spaceId}/entry?path=${encodeURIComponent(path)}`, undefined, [404]);
      return res.status === 200 && res.body.deleted !== true;
    };
    const text = (...p: string[]) => (existsSync(join(...p)) ? readFileSync(join(...p), "utf8") : null);
    const idle = (l: Laptop, what: string) =>
      waitFor(`${what} has nothing left to sync`, async (seen) => {
        const sp = (await l.control.status()).spaces.find((x) => x.spaceId === space.spaceId);
        seen.value = sp;
        return sp?.state === "idle" && sp.pendingUploads === 0 && sp.pendingDownloads === 0 ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    /**
     * A session that ran in a terminal on this computer: Claude's transcript, whose first record names the folder it
     * was started in and whose last one the folder Claude is in now (agents.md §3.1). In this computer's own Claude
     * folder of the run.
     */
    const terminalSession = (l: Laptop, startedIn: string, nowIn: string) => {
      const id = randomUUID();
      const root = realpathSync(l.spacePath);
      const record = (type: string, cwd: string, parentUuid: string | null, message: unknown) => ({ parentUuid, isSidechain: false, userType: "external", entrypoint: "cli", cwd: join(root, cwd), sessionId: id, version: "2.1.0", type, uuid: randomUUID(), timestamp: new Date().toISOString(), message });
      const first = record("user", startedIn, null, { role: "user", content: [{ type: "text", text: "sketch the idea" }] });
      const last = record("assistant", nowIn, first.uuid, { role: "assistant", content: [{ type: "text", text: "done" }] });
      const folder = join(l.claudeConfigDir, "projects", join(root, startedIn).replace(/[^A-Za-z0-9]/g, "-"));
      mkdirSync(folder, { recursive: true });
      writeFileSync(join(folder, `${id}.jsonl`), `${JSON.stringify(first)}\n${JSON.stringify(last)}\n`);
      return id;
    };

    const before = await step("a dozen repositories and a worktree show up by themselves", "A1 sync of .git (state.md §12); router projects (state.md §17.3)", async () => {
      const repository = async (name: string) => {
        mkdirSync(dir(name), { recursive: true });
        await git(laptop, dir(name), "init", "-q", "-b", "main");
        writeFileSync(dir(name, "README.md"), `${name}\n`);
        await git(laptop, dir(name), "add", ".");
        await git(laptop, dir(name), "commit", "-q", "-m", "one");
      };
      await Promise.all(REPOSITORIES.map(repository));
      await repository("app/vendor/kit"); // after the commit of app, which it is no part of
      mkdirSync(dir("empty"));
      await git(laptop, dir("empty"), "init", "-q", "-b", "main");
      await git(laptop, dir("app"), "worktree", "add", "-q", "../app-fix");
      // What this computer keeps to itself (state.md §10.2, §12): a hook of the owner, and what a package manager installed.
      mkdirSync(dir("lib", ".git", "hooks"), { recursive: true });
      writeFileSync(dir("lib", ".git", "hooks", "pre-commit"), "#!/bin/sh\n", { mode: 0o755 });
      mkdirSync(dir("docs", "node_modules", "dep"), { recursive: true });
      writeFileSync(dir("docs", "node_modules", "dep", "index.js"), "module.exports = 1;\n");
      // Folders without git, in which no session ran yet.
      mkdirSync(dir("notes"));
      writeFileSync(dir("notes", "today.md"), "notes\n");
      mkdirSync(dir("scratch", "deep"), { recursive: true });
      writeFileSync(dir("scratch", "deep", "idea.md"), "idea\n");
      const roots = ["", "api", "app", "app-fix", "app/vendor/kit", "cli", "docs", "empty", "infra", "lib", "mobile", "site", "ui", "web"];
      const list = await projects("the dozen repositories and the worktree, and nothing else", (p) => JSON.stringify([...p.keys()]) === JSON.stringify(roots) && p.get("app-fix")?.mainProjectId === p.get("app")?.projectId);
      expect(list.get("")).toMatchObject({ projectId: `prj_${space.spaceId.slice(4)}`, kind: "workspace", name: SPACE_NAME, state: "present" });
      for (const name of [...REPOSITORIES, "empty"]) {
        expect(list.get(name), name).toMatchObject({ kind: "repository", name, state: "present", mainProjectId: null, parentProjectId: null, lastActivityAt: null });
      }
      expect(list.get("app/vendor/kit"), "a repository inside another one").toMatchObject({ kind: "repository", name: "kit", parentProjectId: list.get("app")!.projectId });
      expect(list.get("app-fix")).toMatchObject({ kind: "worktree", state: "present", parentProjectId: null });
      expect(new Set([...list.values()].map((p) => p.projectId)).size, "every project has its own id").toBe(roots.length);
      return list;
    });
    const id = (root: string) => before.get(root)!.projectId;

    const [inApp, inNotes, inLib, inScratch, notes] = await step("a session carries its project, and makes a folder without git one", "router registrations (state.md §17.4); A2 startCwd (stream.md §7.5)", async () => {
      // Started in scratch in a terminal of this computer, and Claude went on in a folder below.
      const t = terminalSession(laptop, "scratch", "scratch/deep");
      const a = await start("app");
      const l = await start("lib");
      const n = await start("notes");
      const list = await projects("notes and scratch in the list", (p) => p.has("notes") && p.has("scratch") && (sessionsOn || p.get("lib")?.lastActivityAt != null));
      expect(list.get("notes")).toMatchObject({ kind: "folder", name: "notes", state: "present" });
      expect(list.get("scratch")).toMatchObject({ kind: "folder", name: "scratch", state: "present" });
      expect(list.has("scratch/deep"), "the folder that Claude went on in").toBe(false);
      expect(list.size).toBe(before.size + 2);
      if (!sessionsOn) await Promise.all(([[a, "app"], [l, "lib"], [n, "notes"]] as const).map(([x, root]) => belongs(`the session of ${root}`, x, list.get(root)!.projectId)));
      expect(await projectOf(a)).toBe(id("app"));
      expect(await projectOf(l)).toBe(id("lib"));
      expect(await projectOf(n)).toBe(list.get("notes")!.projectId);
      await belongs("the session from the terminal is the project's it was started in", t, list.get("scratch")!.projectId);
      expect(list.get("lib")!.lastActivityAt, "a project with a session says when it was used").toEqual(expect.any(Number));
      for (const p of before.values()) expect(list.get(p.root)?.projectId, p.root).toBe(p.projectId);
      return [a, n, l, t, list.get("notes")!.projectId];
    });

    const desk = await step("a second computer has the same projects", "A1 first copy (state.md §3); `lunafold projects` (files-api.md §6.1)", async () => {
      const d = await s.addLaptop("e2e-desktop");
      await waitFor("the repositories on the second computer", (seen) => {
        const missing = [...REPOSITORIES, "app/vendor/kit", "app-fix"].filter((name) => text(d.spacePath, name, "README.md") === null);
        seen.value = missing;
        return missing.length === 0 && existsSync(join(d.spacePath, "empty", ".git", "HEAD")) && existsSync(join(d.spacePath, "lib", ".git", "refs", "heads", "main")) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      await idle(d, "the second computer");
      expect((await git(d, join(d.spacePath, "lib"), "log", "-1", "--format=%s")).trim(), "a repository there too").toBe("one");
      expect(existsSync(join(d.spacePath, "lib", ".git", "hooks", "pre-commit")), "a hook stays on its computer").toBe(false);
      expect(existsSync(join(d.spacePath, "docs", "node_modules")), "node_modules stays on its computer").toBe(false);
      const json = await d.cli("projects", "--json");
      expect(json, json.stderr).toMatchObject({ code: 0 });
      expect(told((JSON.parse(json.stdout) as { projects: Project[] }).projects)).toEqual(told(await fetched()));
      return d;
    });
    const at = (...p: string[]) => join(desk.spacePath, ...p);

    await step("renamed and moved, each keeps its id and its sessions", "A1 movedFrom (state.md §4.1); router projects (§17.2)", async () => {
      mkdirSync(dir("work"));
      renameSync(dir("app"), dir("work", "shop")); // moved and renamed at once
      renameSync(dir("ui"), dir("app")); // and another one takes its place
      renameSync(dir("notes"), dir("journal"));
      const list = await projects("the projects at their new places", (p) => p.has("work/shop") && p.has("work/shop/vendor/kit") && p.get("app")?.state === "present" && p.has("journal") && !p.has("ui") && !p.has("notes"));
      expect(list.get("work/shop")!.projectId).toBe(id("app"));
      expect(list.get("work/shop/vendor/kit"), "the repository inside went along").toMatchObject({ projectId: id("app/vendor/kit"), parentProjectId: id("app") });
      expect(list.get("app")!.projectId).toBe(id("ui"));
      expect(list.get("journal")!.projectId).toBe(notes);
      expect(list.get("app-fix")).toMatchObject({ projectId: id("app-fix"), mainProjectId: id("app") });
      expect(list.size).toBe(before.size + 2);
      await belongs("the session of notes is still its project's", inNotes, notes);
      // Another project is in the folder of the first session now: it would work there.
      await belongs("the session of app is the project's that is there now", inApp, id("ui"));
      if (sessionsOn) expect(await moved(inNotes)).toMatchObject({ code: "folder_moved", details: { projectId: notes, from: "notes", to: "journal" } });
      await waitFor("the moves on the second computer", (seen) => {
        seen.value = { shop: text(at("work", "shop", "README.md")), app: text(at("app", "README.md")), journal: text(at("journal", "today.md")) };
        return text(at("work", "shop", "README.md")) === "app\n" && text(at("app", "README.md")) === "ui\n" && text(at("journal", "today.md")) === "notes\n" && !existsSync(at("ui")) && !existsSync(at("notes")) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      if (sessionsOn) return;
      // Claude keeps a session under the folder it ran in (state.md §17.4): the old ones stay whole, and new ones are typed here.
      for (const x of [inApp, inNotes, inLib]) await comesTo(phone, "claude", x, laptop, desk);
      for (const [root, project] of [["work/shop", id("app")], ["journal", notes]] as const) {
        const x = await talks("claude", laptop, root, [`at the new place, ${root}`]);
        await belongs(`the session typed in ${root}`, x, project);
        await comesTo(phone, "claude", x, laptop, desk);
        await talks("claude", desk, root, ["and on the second computer"], x);
        await comesTo(phone, "claude", x, desk, laptop);
        expect(knownAt("claude", laptop, x)).toEqual(withReplies(`at the new place, ${root}`, "and on the second computer"));
        await belongs(`and it is still that project's`, x, project);
      }
    });

    await step("renamed, moved and deleted on the second computer, nothing comes back at an old place", "A1 movedFrom and remote folder deletes (state.md §4.1, §8.1); router projects (§17.2)", async () => {
      await idle(desk, "the second computer");
      renameSync(at("lib"), at("library"));
      mkdirSync(at("archive"));
      renameSync(at("docs"), at("archive", "docs"));
      rmSync(at("web"), { recursive: true });
      const there = (p: Map<string, Project>) => p.has("library") && p.has("archive/docs") && !p.has("lib") && !p.has("docs") && !p.has("web");
      const list = await projects("the projects where the second computer put them", there);
      expect(list.get("library")!.projectId).toBe(id("lib"));
      expect(list.get("archive/docs")!.projectId).toBe(id("docs"));
      // The first computer takes the old folders away, but for what it never synced there. With that it made them again
      // for everyone before: an empty repository at each old place, a project of its own.
      await waitFor("the moves on the first computer", (seen) => {
        seen.value = { library: text(dir("library", "README.md")), docs: text(dir("archive", "docs", "README.md")), old: ["lib", "docs", "web"].filter((name) => existsSync(dir(name, "README.md"))) };
        return text(dir("library", "README.md")) === "lib\n" && text(dir("archive", "docs", "README.md")) === "docs\n" && (seen.value as { old: string[] }).old.length === 0 ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      await laptop.control.flush();
      await idle(laptop, "the first computer");
      expect(text(dir("lib", ".git", "hooks", "pre-commit")), "the owner's hook is still on its computer").toBe("#!/bin/sh\n");
      expect(text(dir("docs", "node_modules", "dep", "index.js")), "and so is node_modules").toBe("module.exports = 1;\n");
      for (const path of ["lib", "lib/.git", "docs", "web", "web/.git"]) expect(await inIndex(path), `${path} is back in the router`).toBe(false);
      const after = await projects("the same projects after the first computer synced", there);
      expect([...after.keys()]).toEqual(["", "api", "app", "app-fix", "archive/docs", "cli", "empty", "infra", "journal", "library", "mobile", "scratch", "site", "work/shop", "work/shop/vendor/kit"]);
      for (const [from, to] of [["api", "api"], ["app", "work/shop"], ["app-fix", "app-fix"], ["app/vendor/kit", "work/shop/vendor/kit"], ["cli", "cli"], ["docs", "archive/docs"], ["empty", "empty"], ["infra", "infra"], ["lib", "library"], ["mobile", "mobile"], ["site", "site"], ["ui", "app"]] as const) {
        expect(after.get(to)?.projectId, `${from} is ${to} now`).toBe(id(from));
      }
      await belongs("the session of lib is still its project's", inLib, id("lib"));
      await belongs("the session from the terminal too", inScratch, after.get("scratch")!.projectId);
      if (sessionsOn) expect(await moved(inLib)).toMatchObject({ code: "folder_moved", details: { projectId: id("lib"), from: "lib", to: "library" } });
    });

    if (!sessionsOn)
      await step("the conversation of a project that the second computer moved goes on under the new path", "a typed session (state.md §13.4, §17.4)", async () => {
        const x = await talks("claude", desk, "library", ["in the library"]);
        await belongs("the session typed there", x, id("lib"));
        await comesTo(phone, "claude", x, desk, laptop);
        await talks("claude", laptop, "library", ["and on the first computer"], x);
        await comesTo(phone, "claude", x, laptop, desk);
        expect(knownAt("claude", desk, x)).toEqual(withReplies("in the library", "and on the first computer"));
        for (const l of [laptop, desk]) for (const old of [inApp, inNotes, inLib]) expect(knownAt("claude", l, old), `an old one on ${l.o.deviceName}`).toEqual(withReplies("hello"));
      });

    await step("both computers list them", "`lunafold projects` (files-api.md §6.1)", async () => {
      const hub = told(await fetched());
      for (const l of [laptop, desk]) {
        const json = await l.cli("projects", "--json");
        expect(json, json.stderr).toMatchObject({ code: 0 });
        expect(told((JSON.parse(json.stdout) as { projects: Project[] }).projects), l.o.deviceName).toEqual(hub);
      }
      const all = await laptop.cli("projects", "--all");
      const lines = all.stdout.trim().split("\n").map((l) => l.replace(/ {2,}/g, "  ").split("  "));
      const [first, second] = [lines.findIndex((l) => l[0] === "shop"), lines.findIndex((l) => l[1] === "app-fix")];
      expect(second, all.stdout).toBe(first + 1); // the worktree under its repository
    });
  }, 600_000);
});
