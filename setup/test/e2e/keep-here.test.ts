// "Keep on this computer only" in the first run (keep-here.md §9): the names of the projects, the key k, --keep-here, and that
// the choice is in the program's list before that program starts.
import { describe, expect, it } from "vitest";
import { DEFAULTS, type FolderProjects } from "../../src/contract.ts";
import { SetupError } from "../../src/errors.ts";
import type { Io } from "../../src/io/types.ts";
import { runInit } from "../../src/steps/init.ts";
import { at, atTheKey, CLAUDE, found, look, sam } from "../helpers/sam.ts";
import { saved } from "../helpers/saved.ts";
import { type World } from "../helpers/world.ts";
import { JoinWorld } from "../join/world.ts";

const DEV = at("~/dev");
const listOf = (paths: string[], more = 0): FolderProjects => ({
  projects: paths.map((path) => ({ path, name: path.split("/").at(-1) ?? "", lastUsedAt: null })),
  more,
  complete: true,
});
const TWELVE = ["backend", "dashboard", "ml-training", "personal", "search-model", "notes", "shop/site", "blog/site", "api", "infra", "docs", "tools"];
/** Sam with twelve projects in ~/dev. */
const some = (list: FolderProjects | null = listOf(TWELVE)): World => {
  const w = sam();
  w.projects.set(DEV, list);
  return w;
};
const nobody = (w: World) => void w.trustSays.push({ ok: false, code: "nobody", what: "Nobody answered. Nothing was changed.", fix: "run npx lunafold again" });
const NAMES = "backend, dashboard, ml-training, personal and 8 more will sync.";
const KEY = "Keep one on this computer only? Press\u00a0k";
const WHICH = /^Which stay on this computer only\?/;
/** As it works in this window too: a new PATH does not reach one that is open. */
const COMMAND = "`~/.lunafold/bin/lunafold projects --keep-here <name>`";
const picked = (w: World): unknown => w.state().keepHere;
const kept = (...paths: string[]): string[] => paths.map((path) => `${DEV}/${path}`);

/** Presses `key` once in each wait that `words` names, or then, and answers k with `answer`. */
function press(w: World, words: RegExp | typeof STORED, answer: string, key: "k" | "f" = "k"): void {
  const done = new Set<string>();
  w.prompt.on(WHICH, answer);
  if (typeof words === "string") return atTheKey(w, () => expect(w.screen.press(key)).toBe(true));
  w.screen.onWait = (now) => {
    if (!words.test(now) || done.has(now)) return;
    done.add(now);
    expect(w.screen.press(key)).toBe(true);
  };
}
const ALLOW = /^Waiting for Allow in your browser$/;
const STORED = "this computer's key is stored";
/** The program starts only with these in its list. */
function startsWith(w: World, paths: string[]): void {
  const starts = w.calls.indexOf("launchd.bootstrap");
  const last = w.calls.lastIndexOf("lunafold.keepHere");
  expect(starts).toBeGreaterThan(0);
  expect(w.keptHere).toEqual(paths);
  if (paths.length > 0) expect([last > 0, last < starts]).toEqual([true, true]);
}

describe("the names of the projects", () => {
  it("and k: one question, and the choice is there before the program starts", () =>
    saved("keep-here", async (t) => {
      t.projects.set(DEV, listOf(TWELVE.slice(0, 5)));
      press(t, ALLOW, "4");
      expect(await t.run()).toBe(0);
      startsWith(t, kept("personal"));
      expect(picked(t)).toBeUndefined();
    }));

  it("stand right under the folder's line, before a browser opens over them", async () => {
    const w = some();
    await w.init();
    const from = w.out.findIndex((l) => l.includes("Your folder: ~/dev"));
    expect(from).toBeGreaterThan(0);
    expect(w.out.slice(from + 1, from + 3)).toEqual([NAMES, KEY]);
    expect(w.out[from + 3]).toContain("Cloudflare");
    expect(w.prompt.asked).toEqual([]);
    startsWith(w, []);
  });

  it("hold setup up for a second at most: late ones are said later, and a list that never comes changes nothing", async () => {
    const late = some();
    const slow = await late.ctx();
    const { projects } = slow.io.look;
    let read = () => undefined as void;
    slow.io.look = { ...slow.io.look, projects: (...of) => new Promise((resolve) => (read = () => resolve(projects(...of)))) };
    late.screen.onWait = (now) => void (ALLOW.test(now) && read());
    const before = late.t;
    expect(await runInit(slow)).toBe(0);
    expect(late.out.findIndex((l) => l.includes("Cloudflare"))).toBeLessThan(late.out.indexOf(NAMES));
    expect(late.t - before).toBeGreaterThanOrEqual(DEFAULTS.setupNamesWaitMs);

    const silent = some();
    const io = silent.io();
    const ctx = await silent.ctx();
    ctx.io.look = { ...io.look, projects: () => new Promise(() => undefined) };
    let done = 0;
    void runInit(ctx).then((status) => void (done = status + 1));
    for (let i = 0; i < 2_000 && silent.launchdBootstraps === 0; i++) await new Promise((r) => setImmediate(r));
    // Only the end waits for it, as for all work behind the screen; the program itself gives the list a limit.
    expect([silent.launchdBootstraps, silent.output().includes("will sync")]).toEqual([1, false]);
    expect(done).toBe(0);
  });

  it.each<[string, FolderProjects | null, string[]]>([
    ["one", listOf(["backend"]), ["backend will sync.", KEY]],
    ["four", listOf(TWELVE.slice(0, 4)), ["backend, dashboard, ml-training and personal will sync.", KEY]],
    ["five", listOf(TWELVE.slice(0, 5)), ["backend, dashboard, ml-training, personal and 1 more will sync.", KEY]],
    ["three hundred", listOf(Array.from({ length: 40 }, (_, i) => `p${i}`), 260), ["p0, p1, p2, p3 and 296 more will sync.", KEY]],
    ["the time was over", { projects: listOf(["backend", "api"]).projects, more: 0 }, ["backend, api and more will sync.", KEY]],
    ["plain folders of papers", listOf(["api", "personal", "taxes-2026"]), ["api, personal and taxes-2026 will sync.", KEY]],
    ["two of one name", listOf(["shop/site", "blog/site", "api"]), ["shop/site, blog/site and api will sync.", KEY]],
    ["an escape sequence, a line end and marks that turn the writing", listOf(["\u001b[31mred\u001b[0m\n\u202eevil`x`"]), ["red evil x will sync.", KEY]],
    ["none", listOf([]), []],
    ["no answer", null, []],
  ])("%s", async (_, list, lines) => {
    const w = some(list);
    await w.init();
    expect(w.out.filter((l) => /will sync\.$|Press\u00a0k$/.test(l))).toEqual(lines);
    w.screen.check();
  });

  it("are not there for a computer that is set up", async () => {
    const w = some();
    await w.init();
    const from = w.out.length;
    await w.init();
    expect(w.out.slice(from).join("\n")).not.toMatch(/will sync|Press\u00a0k/);
    await expect(w.init(["--keep-here", "personal"])).rejects.toMatchObject({ code: "set_up_already", hint: `keep the project with ${COMMAND}.`, changedNothing: true });
    expect(w.keptHere).toEqual([]);
  });

  it("without a terminal there is no key, and nothing is asked", async () => {
    const w = some();
    w.prompt.interactive = false;
    w.cf.loginEnds = [];
    await w.init(["--folder", DEV]).catch(() => undefined);
    expect(w.out).toContain(NAMES);
    expect(w.out).not.toContain(KEY);
    expect(w.prompt.asked).toEqual([]);
  });
});

describe("k", () => {
  it.each<[string, RegExp | typeof STORED]>([
    ["Cloudflare's page is open", ALLOW],
    [STORED, STORED],
  ])("while %s", async (_, words) => {
    const w = some();
    press(w, words, "4, 7");
    await w.init();
    expect(w.prompt.asked).toEqual(["Which stay on this computer only? Such as 4 or 4 7"]);
    expect(w.out).toContain("ok personal and shop/site stay on this computer only.");
    startsWith(w, kept("personal", "shop/site"));
  });

  it("Enter alone keeps none", async () => {
    const w = some();
    press(w, ALLOW, "");
    await w.init();
    expect(w.out).toContain("All of them will sync.");
    startsWith(w, []);
  });

  it("a second time it shows what was picked, and Enter leaves that; 0 is none", async () => {
    for (const [second, paths] of [[undefined, kept("personal")], ["0", []], ["1", kept("backend")]] as const) {
      const w = some();
      const defaults: (string | undefined)[] = [];
      const text = w.prompt.text.bind(w.prompt);
      w.prompt.text = async (q, opts) => {
        defaults.push(opts?.default);
        return text(q, opts);
      };
      press(w, ALLOW, "unused");
      atTheKey(w, () => expect(w.screen.press("k")).toBe(true));
      w.prompt.rules = w.prompt.rules.filter((r) => String(r.match) !== String(WHICH));
      if (second !== undefined) w.prompt.on(WHICH, second);
      w.prompt.on(WHICH, "4", 1);
      await w.init();
      expect(defaults).toEqual(["", "4"]);
      startsWith(w, [...paths]);
    }
  });

  it("takes only numbers of the list", async () => {
    const w = some();
    const said: (string | null | undefined)[] = [];
    w.prompt.text = async (_, opts) => {
      said.push(...["", "4", "4 7", "4,7", " 12 ", "0", "0 4", "13", "-1", "1.5", "personal", "4-7"].map((typed) => opts?.validate?.(typed)));
      return "4 4";
    };
    press(w, ALLOW, "");
    await w.init();
    const no = "enter numbers from 1 to 12";
    expect(said).toEqual([null, null, null, null, null, null, no, no, no, no, no, no]);
    startsWith(w, kept("personal"));
  });

  it("the answer is waited for: nothing is made in the account, and the program does not start", async () => {
    for (const words of [ALLOW, STORED] as const) {
      const w = some();
      press(w, words, "4");
      const text = w.prompt.text.bind(w.prompt);
      w.prompt.text = async (q, opts) => {
        for (let i = 0; i < 50; i++) await new Promise((r) => setImmediate(r));
        expect(w.launchdBootstraps).toBe(0);
        if (words === ALLOW) expect(w.cf.workers.size).toBe(0);
        return text(q, opts);
      };
      await w.init();
      startsWith(w, kept("personal"));
    }
  });

  it("lists at most what the program answers, and says how another one is named", async () => {
    const w = some(listOf(Array.from({ length: 40 }, (_, i) => `project-${i + 1}`), 260));
    press(w, ALLOW, "40");
    await w.init();
    const rows = w.out.find((l) => l.includes(" 1 project-1 "))?.split("\n") ?? [];
    expect(rows).toHaveLength(20);
    expect(rows[19]).toMatch(/^20 project-20 +40 project-40$/);
    expect(w.out).toContain("Is it not here? Start setup again with `--keep-here <name>`.");
    startsWith(w, kept("project-40"));
    w.screen.check();
  });

  it("names of any length fit the window, one under the other", async () => {
    const w = some(listOf(["a".repeat(200), "日本語".repeat(30), "b"]));
    press(w, ALLOW, "1");
    await w.init();
    expect(w.out).toContain(`1 ${"a".repeat(19)}...\n2 ${"日本語".repeat(3)}...\n3 b`);
    startsWith(w, kept("a".repeat(200)));
    w.screen.check();
  });

  it("says once the program's own command when the folder is final", async () => {
    const w = some();
    press(w, /^Waiting for your hub to see/, "4");
    await w.init();
    expect(w.prompt.asked).toEqual([]);
    expect(w.out.filter((l) => l.includes("projects --keep-here"))).toEqual([`To keep a project on this computer only: ${COMMAND}`]);
    startsWith(w, []);
  });
});

describe("f and k", () => {
  it("another folder makes a new list, and what was picked in the first one is over", async () => {
    const w = some();
    w.fs.mkdirSync(at("~/other"));
    w.projects.set(at("~/other"), listOf(["film", "book"]));
    w.prompt.on(/^Folder /, () => {
      w.firstLook = look([CLAUDE], [found("~/other", "named", 2)]);
      return "~/other";
    });
    w.prompt.on(WHICH, "2").on(WHICH, "4", 1);
    const keys = new Map<RegExp, "f" | "k">([
      [ALLOW, "k"],
      [/^Making your hub/, "f"],
    ]);
    atTheKey(w, () => w.screen.press("k"));
    w.screen.onWait = (now) => {
      for (const [words, key] of keys) {
        if (!words.test(now)) continue;
        keys.delete(words);
        w.screen.press(key);
      }
    };
    await w.init();
    expect(w.prompt.asked).toEqual(["Which stay on this computer only? Such as 4 or 4 7", "Folder (Enter keeps ~/dev)", "Which stay on this computer only? Such as 1 or 1 2"]);
    expect(w.out).toContain("film and book will sync.");
    startsWith(w, [at("~/other/book")]);
  });

  it("a name of --keep-here that the new folder does not have is said, and k is there for it", async () => {
    const w = some();
    w.fs.mkdirSync(at("~/other"));
    w.projects.set(at("~/other"), listOf(["film"]));
    w.prompt.on(/^Folder /, () => {
      w.firstLook = look([CLAUDE], [found("~/other", "named", 1)]);
      return "~/other";
    });
    press(w, STORED, "", "f");
    await w.init(["--keep-here", "personal"]);
    expect(w.out).toContain("ok personal stays on this computer only.");
    expect(w.out).toContain("x There is no project personal in ~/other.");
    expect(w.out).toContain("film will sync.");
    startsWith(w, []);
  });
});

describe("--keep-here", () => {
  /** A repository in ~/dev with folders in it, and in one of them another repository. */
  const git = (w: World, at: string) => {
    for (const path of [".git", "src", "app/lib", "vendor/own/.git"]) w.fs.mkdirSync([DEV, at, path].filter((p) => p !== "").join("/"));
  };

  it.each([
    ["personal", "personal", "personal"],
    ["Personal", "personal", "personal"],
    ["shop/site", "shop/site", "shop/site"],
    ["./shop/site/", "shop/site", "shop/site"],
    ["~/dev/shop/site", "shop/site", "shop/site"],
    [`${DEV}/api`, "api", "api"],
    ["drafts", "drafts", "drafts"],
  ])("%s", async (name, path, shown) => {
    const w = some();
    // A folder of ~/dev that is no project counts by its path.
    w.fs.mkdirSync(`${DEV}/drafts`);
    await w.init(["--keep-here", name]);
    expect(w.out).toContain(`ok ${shown} stays on this computer only.`);
    startsWith(w, kept(path));
    expect(w.prompt.asked).toEqual([]);
  });

  it("a repository in another one can stay alone, and a folder that is in none", async () => {
    const w = some();
    git(w, "api");
    w.fs.mkdirSync(`${DEV}/drafts/2025`);
    await w.init(["--keep-here", "api/vendor/own", "--keep-here", "drafts/2025"]);
    startsWith(w, kept("api/vendor/own", "drafts/2025"));
  });

  it("once for each project; the others are the ones that will sync", async () => {
    const w = some();
    await w.init(["--keep-here", "personal", "--keep-here", "blog/site", "--keep-here", "personal"]);
    expect(w.out).toContain("ok personal and blog/site stay on this computer only.");
    expect(w.out).toContain("backend, dashboard, ml-training, search-model and 6 more will sync.");
    startsWith(w, kept("personal", "blog/site"));
  });

  it.each<[string, string, string, (w: World) => void]>([
    ["persnal", "project_missing", "There is no project persnal in ~/dev.", () => undefined],
    ["..", "project_missing", "There is no project .. in ~/dev.", () => undefined],
    ["~/Downloads/app", "project_missing", "There is no project ~/Downloads/app in ~/dev.", () => undefined],
    ["site", "project_unclear", "2 projects are called site. Name one by its path: shop/site, blog/site.", () => undefined],
    ["personal", "projects_not_listed", "The projects in ~/dev could not be listed.", (w) => void w.projects.set(DEV, null)],
    ["api/src", "project_not_whole", "src belongs to the repository api, so it cannot stay on this computer alone.", (w) => git(w, "api")],
    ["shop/site/app/lib", "project_not_whole", "lib belongs to the repository shop/site, so it cannot stay on this computer alone.", (w) => git(w, "shop/site")],
    ["src", "project_not_whole", "src belongs to the repository dev, so it cannot stay on this computer alone.", (w) => git(w, "")],
  ])("%s, %s: a stop before anything is made", async (name, code, message, change) => {
    const w = some();
    change(w);
    const before = w.cf.holds();
    await expect(w.init(["--keep-here", name])).rejects.toMatchObject({ code, message, hint: expect.any(String) });
    expect(w.cf.holds()).toEqual(before);
    expect(w.calls.filter((c) => /^(?:wrangler\.(?:login|deploy)|cloudflare\.|hub\.|launchd\.bootstrap|lunafold\.)/.test(c))).toEqual([]);
    expect(picked(w)).toBeUndefined();
  });

  it("works without a terminal", async () => {
    const w = some();
    w.prompt.interactive = false;
    nobody(w);
    await w.init(["--folder", DEV, "--keep-here", "personal"]).catch(() => undefined);
    expect(w.out).toContain("ok personal stays on this computer only.");
    expect(picked(w)).toEqual({ folder: DEV, paths: ["personal"] });
  });

  it("a dry run says what it would do, and writes nothing", async () => {
    const w = some();
    await w.init(["--dry-run", "--keep-here", "personal"]);
    expect(w.output()).toContain(`run \`lunafold projects --keep-here ${DEV}/personal\``);
    expect(w.keptHere).toEqual([]);
  });
});

describe("the choice and the program", () => {
  it("one that cannot be written stops setup: the program does not start, and the next run goes on with the choice", async () => {
    const w = some();
    w.keepFails = "no space left on device";
    await expect(w.init(["--keep-here", "personal"])).rejects.toMatchObject({
      code: "keep_here_failed",
      message: "personal could not be kept on this computer only, so setup stopped.",
      why: "no space left on device",
    });
    expect([w.launchdBootstraps, w.loaded.size, w.keptHere]).toEqual([0, 0, []]);
    expect(picked(w)).toEqual({ folder: DEV, paths: ["personal"] });
    w.keepFails = null;
    await w.init();
    expect(w.status).toBe(0);
    startsWith(w, kept("personal"));
    expect(picked(w)).toBeUndefined();
  });

  it("one that the program refuses for good is let go: the next run goes on, and the others stay", async () => {
    const w = some();
    w.keepFails = new SetupError("project_not_whole", "api belongs to the repository store, so it cannot stay on this computer alone.");
    await expect(w.init(["--keep-here", "api", "--keep-here", "personal"])).rejects.toBe(w.keepFails);
    expect([w.launchdBootstraps, picked(w)]).toEqual([0, { folder: DEV, paths: ["personal"] }]);
    w.keepFails = null;
    await w.init();
    expect(w.status).toBe(0);
    startsWith(w, kept("personal"));
  });

  it("a run that ended while nobody confirmed keeps it, says it again, and shows it to k", async () => {
    const w = some();
    nobody(w);
    press(w, ALLOW, "4");
    await expect(w.init()).rejects.toMatchObject({ code: "nobody" });
    expect(w.keptHere).toEqual([]);
    w.screen.onWait = () => undefined;
    const from = w.out.length;
    await w.init();
    expect(w.out.slice(from)).toContain("ok personal stays on this computer only.");
    expect(w.out.slice(from)).toContain("backend, dashboard, ml-training, search-model and 7 more will sync.");
    startsWith(w, kept("personal"));
  });

  const WRITES = new Set(["writeFileAtomic", "rename", "remove", "mkdir"]);
  /** Runs init and lets call number `n` after the choice was written down, and all behind it, stand still. false: there were fewer. */
  async function cutAt(w: World, n: number, after: boolean): Promise<boolean> {
    const ctx = await w.ctx(["--keep-here", "personal", "--keep-here", "api"]);
    let count = 0;
    let dead = false;
    let stop = () => undefined as void;
    const cut = new Promise<true>((resolve) => (stop = () => resolve(true)));
    const held = <T extends object>(part: T, counts: (name: string) => boolean): T =>
      new Proxy(part, {
        get(of, key) {
          const member: unknown = Reflect.get(of, key);
          if (typeof member !== "function" || typeof key !== "string") return member;
          return (...args: unknown[]): unknown => {
            const still = new Promise(() => undefined);
            if (dead) return still;
            if (!counts(key) || picked(w) === undefined || ++count !== n) return Reflect.apply(member, of, args);
            dead = true;
            if (after) void Promise.resolve(Reflect.apply(member, of, args)).then(stop, stop);
            else stop();
            return still;
          };
        },
      });
    const io: Io = ctx.io;
    Object.assign(io, { fs: held(io.fs, (name) => WRITES.has(name)), lunafold: held(io.lunafold, () => true), launchd: held(io.launchd, () => true) });
    return Promise.race([cut, runInit(ctx).then(() => false)]);
  }

  it("a cut between any two steps: the program never starts without the choice, and the next run keeps it", async () => {
    const both = kept("personal", "api");
    for (const after of [false, true]) {
      let n = 1;
      for (; ; n++) {
        const w = some();
        const launchd = w.launchdBootstraps;
        const cut = await cutAt(w, n, after);
        const what = `call ${n}, ${after ? "after" : "before"} it`;
        if (w.launchdBootstraps > launchd) expect(w.keptHere, what).toEqual(both);
        if (!cut) break;
        w.screen.onWait = () => undefined;
        await w.init();
        expect(w.status, what).toBe(0);
        expect(w.launchdBootstraps, what).toBeGreaterThan(0);
        startsWith(w, both);
      }
      expect(n).toBeGreaterThan(8);
    }
  }, 120_000); // Setup runs twice for each place of a cut.
});

describe("a computer that joins", () => {
  it("is shown no names and asked nothing, also when it comes back with its own old folder", async () => {
    const w = new JoinWorld();
    w.projects.set(DEV, listOf(TWELVE));
    expect(await w.join(["my-workspace"])).toBe(0);
    w.fs.writeSync(`${DEV}/personal/a.txt`, "mine");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.looks.filter((l) => l.startsWith("--projects"))).toEqual([]);
    expect(w.calls.filter((c) => c === "lunafold.keepHere")).toEqual([]);
    expect(w.said).not.toMatch(/will sync|this computer only/);
    expect(w.prompt.asked.filter((q) => WHICH.test(q))).toEqual([]);
  });
});
