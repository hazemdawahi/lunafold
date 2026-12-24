import { describe, expect, it } from "vitest";
import type { Ctx } from "../../src/context.ts";
import { AGENT_PROFILES, DEFAULTS, type FirstLook, type FolderRefusal, type FolderSize, type FolderWhy, type LookFolder } from "../../src/contract.ts";
import { type Chosen, chooseFolder, firstLook, makeFolder, otherFolder, settle, weigh } from "../../src/run/folder.ts";
import { HOME, World } from "../helpers/world.ts";

/** `~/dev` in the fake home. */
const at = (path: string) => path.replace(/^~/, HOME);
const F = " Another\u00a0folder?\u00a0Press\u00a0f";
const NAME_IT = "Fix: name the folder you want: `npx lunafold init --folder <path>`";
const BILLS = "Cloudflare's storage is free up to 10 GB, then it bills by the gigabyte.";

const found = (path: string, why: FolderWhy, projects = 0, lastProject: string | null = null): LookFolder => ({
  path: at(path),
  why,
  projects,
  lastProject: lastProject === null ? null : at(lastProject),
});
const NEW = found("~/my-workspace", "new");
const answer = (folders: LookFolder[], more: Partial<FirstLook> = {}): FirstLook => ({ complete: true, agents: [], folders, ...more });
const refused = (why: FolderRefusal, path: string) => ({ refused: { why, path: at(path) } });

const DEV = found("~/dev", "around", 2, "~/dev/app");
const APP = found("~/dev/app", "repository", 1, "~/dev/app");
const MOST = found("~/dev", "most_used", 2, "~/dev/site");

/** A run in the folder `cwd`. */
async function run(cwd: string, args: string[] = []): Promise<{ w: World; ctx: Ctx }> {
  const w = new World();
  for (const dir of ["~/.lunafold", "~/dev/app", "~/dev/site", "~/play", "~/Documents/app", cwd]) w.fs.mkdirSync(at(dir));
  const ctx = await w.ctx(args);
  ctx.io.sys = { ...ctx.io.sys, cwd: at(cwd) };
  return { w, ctx };
}
/** What a run that stopped, or ended, wrote down. */
const before = (ctx: Ctx, path: string, more: Partial<NonNullable<Ctx["state"]["folder"]>> = {}) =>
  void (ctx.state.folder = { path: at(path), name: "dev", caseInsensitive: true, ...more });
const hubIsThere = (ctx: Ctx) =>
  void (ctx.state.bootstrap = { deploymentId: "dep_1", laptopDeviceId: "dev_1", machineDeviceId: null, spaceId: "spc_1", spaceName: "dev", at: 1 });
/** From then on the program can have sent files of it. */
const phoneIsThere = (ctx: Ctx) => {
  hubIsThere(ctx);
  ctx.state.done.passkey = 1;
};
/** What the stop says, a line each. They fit the screen. */
async function stopOf(work: Promise<unknown>): Promise<string[]> {
  const { message, why, hint } = (await work.then(
    () => Promise.reject(new Error("it did not stop")),
    (e: unknown) => e,
  )) as { message: string; why?: string; hint: string };
  const { out, screen } = new World();
  screen.output().fail({ what: message, ...(why === undefined ? {} : { why }), fix: hint });
  screen.check();
  return [message, ...out.slice(1)];
}

describe("the folder that is linked, and its line", () => {
  it.each<[string, string, FirstLook, string]>([
    ["you are in it", "~/dev", answer([found("~/dev", "here", 2, "~/dev/app"), NEW]), "Your folder: ~/dev, 2 projects."],
    ["around the repository you are in", "~/dev/app", answer([DEV, APP, NEW]), "Your folder: ~/dev, 2 projects, this one too."],
    ["the same from a folder in it", "~/dev/app/src/lib", answer([DEV, APP, NEW]), "Your folder: ~/dev, 2 projects, this one too."],
    ["the repository, nothing else was used", "~/dev/app", answer([APP, NEW]), "Your folder: ~/dev/app, the project you are in."],
    ["two levels up", "~/clients/a/app", answer([found("~/clients", "around", 3), NEW]), "Your folder: ~/clients, 3 projects, this one too."],
    ["the deepest of equal ones", "~/clients/a/app", answer([found("~/clients/a", "around", 2), NEW]), "Your folder: ~/clients/a, 2 projects, this one too."],
    ["a worktree beside its repository", "~/dev/app-fix", answer([found("~/dev", "around", 1, "~/dev/app"), NEW]), "Your folder: ~/dev, with the project you are in."],
    ["a worktree of a repository outside home", "~/fix", answer([found("~/fix", "repository", 1, "~/fix"), NEW]), "Your folder: ~/fix, the project you are in."],
    ["a clone in a repository", "~/dev/app/tools/x", answer([found("~/dev/app", "around", 2), NEW]), "Your folder: ~/dev/app, 2 projects, this one too."],
    ["a repository outside home", "/srv/app", answer([found("/srv/app", "repository", 1), NEW]), "Your folder: /srv/app, the project you are in."],
    ["in Documents", "~/Documents/app", answer([found("~/Documents/app", "repository", 1), NEW]), "Your folder: ~/Documents/app, the project you are in."],
    ["around it in Documents", "~/Documents/code/app", answer([found("~/Documents/code", "around", 2), NEW]), "Your folder: ~/Documents/code, 2 projects, this one too."],
    ["no project in it", "~/notes", answer([found("~/notes", "here"), NEW]), "Your folder: ~/notes."],
    ["at home, where you work most", "~", answer([MOST, NEW], refused("home", "~")), "Your folder: ~/dev, 2 projects. You work there most."],
    ["at home, one project was used", "~", answer([found("~/dev/app", "most_used", 1, "~/dev/app"), NEW], refused("home", "~")), "Your folder: ~/dev/app, the project you used last."],
    ["at home, one that is no repository", "~", answer([found("~/plans", "most_used", 0, "~/plans"), NEW], refused("home", "~")), "Your folder: ~/plans, the project you used last."],
    ["at home, a used folder with one project in it", "~", answer([found("~/dev", "most_used", 1, "~/dev/app"), NEW], refused("home", "~")), "Your folder: ~/dev, 1 project. You work there most."],
    ["at home, a project with more of them in it", "~", answer([found("~/dev", "most_used", 12, "~/dev"), NEW], refused("home", "~")), "Your folder: ~/dev, 12 projects. You work there most."],
    ["at home, found by its name", "~", answer([found("~/code", "usual_name", 5), NEW], refused("home", "~")), "Your folder: ~/code, 5 projects."],
    ["at home, nothing", "~", answer([NEW], refused("home", "~")), "Your folder: ~/my-workspace, a new folder. Put your projects in it."],
    ...(["home", "agent_settings", "hidden", "library", "whole", "temporary", "disk", "not_yours"] as const).map(
      (why): [string, string, FirstLook, string] => [`in one that may not be linked: ${why}`, "/x", answer([MOST, NEW], refused(why, "/x")), "Your folder: ~/dev, 2 projects. You work there most."],
    ),
    // The time was over: what was counted by then is not said.
    ["you are in it, not all was seen", "~/dev", answer([found("~/dev", "here", 2), NEW], { complete: false }), "Your folder: ~/dev."],
    ["around, not all was seen", "~/dev/app", answer([DEV, APP, NEW], { complete: false }), "Your folder: ~/dev, with the project you are in."],
    ["where you work most, not all was seen", "~", answer([MOST, NEW], { complete: false }), "Your folder: ~/dev. You work there most."],
    ["by its name, not all was seen", "~", answer([found("~/code", "usual_name", 5), NEW], { complete: false }), "Your folder: ~/code."],
  ])("%s", async (_, cwd, look, line) => {
    const { w, ctx } = await run(cwd);
    w.firstLook = look;
    const folder = await chooseFolder(ctx, await firstLook(ctx));
    expect(w.looks).toEqual([`--cwd ${at(cwd)}`]);
    expect(folder).toMatchObject({ path: look.folders[0]?.path, why: look.folders[0]?.why });
    expect(w.out).toEqual([`ok ${line}${F}`]);
    expect(w.prompt.asked).toEqual([]);
    w.screen.check();
  });

  it("is the empty one that is there already", async () => {
    const { w, ctx } = await run("~");
    w.fs.mkdirSync(at("~/my-workspace"));
    expect(await chooseFolder(ctx, answer([NEW]))).toMatchObject({ path: at("~/my-workspace"), why: "new" });
    expect(w.out).toEqual([`ok Your folder: ~/my-workspace. Put your projects in it.${F}`]);
    w.screen.check();
  });

  it("names no key where nobody can press one: without a terminal, and in a dry run", async () => {
    const { w, ctx } = await run("~/dev");
    ctx.io.prompt = { ...ctx.io.prompt, interactive: false };
    await chooseFolder(ctx, answer([found("~/dev", "here", 2)]));
    const dry = await run("~/dev", ["--dry-run"]);
    await chooseFolder(dry.ctx, answer([found("~/dev", "here", 2)]));
    expect([w.out, dry.w.out]).toEqual([["ok Your folder: ~/dev, 2 projects."], ["ok Your folder: ~/dev, 2 projects."]]);
  });
});

describe("a folder in iCloud Drive", () => {
  const CLOUD = "~/Documents/app is in iCloud Drive, which moves files off this Mac.";
  const here = found("~/Documents/app", "repository", 1, "~/Documents/app");

  it.each<[string, FirstLook, string, string]>([
    ["the next one", answer([here, found("~/dev", "most_used", 12, "~/dev/app"), NEW]), "~/dev", `Your folder: ~/dev, 12 projects. ${CLOUD}`],
    ["the next one that is not there", answer([here, found("~/Documents/site", "most_used", 1), found("~/code", "usual_name", 5), NEW]), "~/code", `Your folder: ~/code, 5 projects. ${CLOUD}`],
    ["a new one, when there is no other", answer([here, NEW]), "~/my-workspace", `Your folder: ~/my-workspace, a new folder. ${CLOUD}`],
  ])("is not taken by itself: %s", async (_, look, path, line) => {
    const { w, ctx } = await run("~/Documents/app");
    w.icloud = [at("~/Documents")];
    expect((await chooseFolder(ctx, look)).path).toBe(at(path));
    expect(w.out).toEqual([`ok ${line}${F}`]);
    w.screen.check();
  });

  it("is known by its place, without asking macOS", async () => {
    const place = "~/Library/Mobile Documents/com~apple~CloudDocs/app";
    const { w, ctx } = await run(place);
    await chooseFolder(ctx, answer([found(place, "repository", 1), NEW]));
    expect(w.out[0]).toContain(`${place} is in iCloud Drive, which moves files off this Mac.`);
    expect(w.icloudChecks).toEqual([]);
  });

  it("is linked when it is named, and one more line says what that means", async () => {
    const { w, ctx } = await run("~", ["--folder", "~/Documents/app"]);
    w.icloud = [at("~/Documents")];
    w.firstLook = answer([found("~/Documents/app", "named", 1)]);
    expect((await chooseFolder(ctx, await firstLook(ctx))).path).toBe(at("~/Documents/app"));
    expect(w.out).toEqual([
      `ok Your folder: ~/Documents/app, 1 project.${F}`,
      "~/Documents/app is in iCloud Drive too. To save space, iCloud can take its files off this Mac until you open them.",
    ]);
    w.screen.check();
  });

  it("is one only on a Mac, and a check that fails counts as no", async () => {
    const mac = await run("~/Documents/app");
    mac.w.icloud = "fail";
    expect((await chooseFolder(mac.ctx, answer([here, NEW]))).path).toBe(at("~/Documents/app"));
    const linux = await run("~/Documents/app");
    linux.w.icloud = [at("~/Documents")];
    linux.ctx.io.sys = { ...linux.ctx.io.sys, platform: "linux" };
    expect((await chooseFolder(linux.ctx, answer([here, NEW]))).path).toBe(at("~/Documents/app"));
    expect(linux.w.icloudChecks).toEqual([]);
  });
});

describe("--folder", () => {
  it.each([
    ["~/dev", "~", "~/dev"],
    [`${HOME}/dev/`, "~", "~/dev"],
    ["../play", "~/dev", "~/play"],
    [".", "~/dev", "~/dev"],
    ["~other", "~/dev", "~/dev/~other"],
  ])("%s: the first look is asked for that one alone", async (typed, cwd, path) => {
    const { w, ctx } = await run(cwd, ["--folder", typed]);
    w.firstLook = answer([found(path, "named", 2)]);
    const folder = await chooseFolder(ctx, await firstLook(ctx));
    expect(w.looks).toEqual([`--cwd ${at(cwd)} --folder ${at(path)}`]);
    expect(folder).toEqual({ path: at(path), why: "named", lastProject: null, smaller: null });
    expect(w.out).toEqual([`ok Your folder: ${path}, 2 projects.${F}`]);
    expect(w.prompt.asked).toEqual([]);
  });
});

/** Every reason that `first-look` has, and what the person reads. */
const REFUSED: [FolderRefusal, string, string[]][] = [
  ["missing", "~/apq", ["There is no folder ~/apq."]],
  ["not_a_folder", "~/notes.txt", ["~/notes.txt is a file, not a folder."]],
  ["home", "~", ["Your home folder cannot be a workspace.", "Why: it holds your keys and sign-ins, and a workspace goes to every device.", "Fix: name a folder in it, such as ~/dev."]],
  // A link to it.
  ["home", "~/x", ["Your home folder cannot be a workspace.", "Why: it holds your keys and sign-ins, and a workspace goes to every device.", "Fix: name a folder in it, such as ~/dev."]],
  ["home", "/Users", ["/Users holds your home folder, so it cannot be a workspace."]],
  ["home", "/", ["/ holds your home folder, so it cannot be a workspace."]],
  ["agent_settings", "~/.claude", ["~/.claude holds an agent's settings, so it cannot be a workspace.", "Why: Lunafold syncs what belongs to your sessions by itself."]],
  ["hidden", "~/.config", ["~/.config is a hidden folder of your home folder, so it cannot be a workspace.", "Why: such folders hold keys and the settings of programs."]],
  ["library", "~/Library/Mail", ["~/Library/Mail belongs to macOS and your apps, so it cannot be a workspace."]],
  ["whole", "~/Documents", ["~/Documents as a whole cannot be a workspace. A folder in it can."]],
  ["temporary", "/tmp/x", ["/tmp/x is a temporary folder: this computer deletes it by itself."]],
  ["disk", "/mnt/c/dev", ["/mnt/c/dev is on a disk that cannot hold a workspace.", "Why: it does not report changes, or does not keep permissions."]],
  ["not_yours", "/srv/app", ["You may not write in /srv/app."]],
];

describe("a folder that may not be linked", () => {
  it.each(REFUSED)("%s (%s), named with --folder: a stop, before anything is made", async (why, path, says) => {
    const { w, ctx } = await run("~/dev", ["--folder", at(path)]);
    w.firstLook = answer([], refused(why, path));
    expect(await stopOf(firstLook(ctx).then((look) => chooseFolder(ctx, look)))).toEqual(says.at(-1)?.startsWith("Fix") ? says : [...says, NAME_IT]);
    expect([w.out, ctx.state.folder, ctx.made?.size]).toEqual([[], undefined, 0]);
  });

  it.each(REFUSED)("%s (%s), after f: it says why and asks once more", async (why, path, says) => {
    const { w, ctx } = await run("~/dev");
    const now: Chosen = { path: at("~/dev"), why: "here", lastProject: null, smaller: null };
    w.prompt.on(/^Folder/, "~/play").on(/^Folder/, at(path), 1);
    ctx.io.look.first = async (_, { folder }) => (folder === at("~/play") ? answer([found("~/play", "named", 3)]) : answer([], refused(why, path)));
    expect(await otherFolder(ctx, now)).toMatchObject({ path: at("~/play"), why: "named" });
    expect(w.prompt.asked).toEqual(["Folder (Enter keeps ~/dev)", "Folder (Enter keeps ~/dev)"]);
    expect(w.out).toEqual([`x ${says[0]}`, ...says.slice(1), `ok Your folder: ~/play, 3 projects.${F}`]);
    w.screen.check();
  });
});

describe("f", () => {
  const now: Chosen = { path: at("~/dev"), why: "around", lastProject: null, smaller: null };

  it.each(["", "  "])("Enter alone keeps the folder (%j)", async (typed) => {
    const { w, ctx } = await run("~/dev");
    w.prompt.on(/^Folder \(Enter keeps ~\/dev\)$/, typed);
    expect(await otherFolder(ctx, now)).toBe(now);
    expect([w.out, w.looks, w.prompt.asked.length]).toEqual([["ok Your folder: ~/dev, as before."], [], 1]);
    w.screen.check();
  });

  it.each([
    ["~/play", "~/play"],
    ["../play ", "~/play"],
    ["app", "~/dev/app"],
    // Pulled into the terminal.
    [`'${HOME}/My Projects'`, "~/My Projects"],
    [`"${HOME}/My Projects" `, "~/My Projects"],
    [`${HOME}/My\\ Projects\\ \\(old\\) `, "~/My Projects (old)"],
  ])("%s links that one", async (typed, path) => {
    const { w, ctx } = await run("~/dev");
    w.prompt.on(/^Folder/, typed);
    w.firstLook = answer([found(path, "named", 2)]);
    expect(await otherFolder(ctx, now)).toMatchObject({ path: at(path), why: "named" });
    expect(w.looks).toEqual([`--cwd ${at("~/dev")} --folder ${at(path)}`]);
    expect(w.out).toEqual([`ok Your folder: ${path}, 2 projects.${F}`]);
  });

  it("asks twice at most: then the folder stays", async () => {
    const { w, ctx } = await run("~/dev");
    w.prompt.on(/^Folder/, "~/apq");
    w.firstLook = answer([], refused("missing", "~/apq"));
    expect(await otherFolder(ctx, now)).toBe(now);
    expect(w.prompt.asked).toHaveLength(2);
    expect(w.out).toEqual(["x There is no folder ~/apq.", "x There is no folder ~/apq.", "ok Your folder: ~/dev, as before."]);
  });
});

describe("the folder of a run before", () => {
  it("stays when somebody has a passkey of its hub, and no other one can be named with f", async () => {
    const { w, ctx } = await run("~/play");
    before(ctx, "~/dev");
    phoneIsThere(ctx);
    ctx.state.done.config = 1;
    w.firstLook = answer([found("~/dev", "named", 12)]);
    expect(await chooseFolder(ctx, await firstLook(ctx))).toMatchObject({ path: at("~/dev"), why: "named" });
    expect(w.looks).toEqual([`--cwd ${at("~/play")} --folder ${at("~/dev")}`]);
    expect(w.out).toEqual(["ok Your folder: ~/dev, 12 projects."]);
    w.screen.check();
  });

  it.each<[string, FirstLook | null]>([
    ["the first look does not answer", null],
    ["it is gone", answer([], refused("missing", "~/dev"))],
  ])("stays also when %s", async (_, look) => {
    const { w, ctx } = await run("~/play");
    before(ctx, "~/dev");
    phoneIsThere(ctx);
    ctx.state.done.config = 1;
    if (look !== null) await w.fs.remove(at("~/dev"));
    expect(await chooseFolder(ctx, look)).toMatchObject({ path: at("~/dev"), why: "named" });
    expect(w.out).toEqual(["ok Your folder: ~/dev."]);
  });

  it("is still to be made when the run stopped before the settings", async () => {
    const { w, ctx } = await run("~/play");
    before(ctx, "~/my-workspace");
    phoneIsThere(ctx);
    const folder = await chooseFolder(ctx, answer([], refused("missing", "~/my-workspace")));
    expect(folder).toMatchObject({ path: at("~/my-workspace"), why: "new" });
    expect(w.out).toEqual(["ok Your folder: ~/my-workspace, a new folder. Put your projects in it."]);
    await makeFolder(ctx, folder);
    expect((await w.fs.stat(at("~/my-workspace")))?.isDirectory).toBe(true);
  });

  it("does not change for another --folder once somebody has a passkey of its hub", async () => {
    const { w, ctx } = await run("~", ["--folder", "~/play"]);
    before(ctx, "~/dev");
    phoneIsThere(ctx);
    expect(await stopOf(chooseFolder(ctx, null))).toEqual([
      "This computer's workspace is ~/dev, and it stays there.",
      "Fix: leave `--folder` out.\nAnother folder gets a hub of its own: `npx lunafold uninstall`, then `npx lunafold init --new --folder ~/play`",
    ]);
    const same = await run("~", ["--folder", "~/dev"]);
    before(same.ctx, "~/dev");
    phoneIsThere(same.ctx);
    expect((await chooseFolder(same.ctx, null)).path).toBe(at("~/dev"));
    expect([w.out, same.w.out]).toEqual([[], ["ok Your folder: ~/dev."]]);
  });

  it("is taken again, wherever the person is now, when that run stopped before the hub", async () => {
    const { w, ctx } = await run("~/play");
    before(ctx, "~/dev");
    w.firstLook = answer([found("~/dev", "named", 12, "~/dev/app")]);
    const folder = await chooseFolder(ctx, await firstLook(ctx));
    // Setup had found it, so its size still counts.
    expect(folder).toMatchObject({ path: at("~/dev"), why: "here", smaller: { path: at("~/dev/app") } });
    expect(w.out).toEqual([`ok Your folder: ~/dev, 12 projects.${F}`]);
  });

  it("stays the person's own when he had named it", async () => {
    const { w, ctx } = await run("~/play");
    before(ctx, "~/Documents/app", { named: true });
    w.icloud = [at("~/Documents")];
    w.firstLook = answer([found("~/Documents/app", "named", 1)]);
    expect(await chooseFolder(ctx, await firstLook(ctx))).toMatchObject({ path: at("~/Documents/app"), why: "named" });
    expect(w.out).toHaveLength(2);
  });

  it("is forgotten when it is gone and nothing hangs on it: setup looks again", async () => {
    const { w, ctx } = await run("~/play");
    before(ctx, "~/apq");
    ctx.io.look.first = async (_, { folder }) => {
      w.looks.push(folder ?? "-");
      return folder === undefined ? answer([found("~/play", "here"), NEW]) : answer([], refused("missing", "~/apq"));
    };
    expect((await chooseFolder(ctx, await firstLook(ctx))).path).toBe(at("~/play"));
    expect(w.looks).toEqual([at("~/apq"), "-"]);
    expect(w.out).toEqual([`ok Your folder: ~/play.${F}`]);
  });

  it("gives way to --folder before the hub is there", async () => {
    const { w, ctx } = await run("~", ["--folder", "~/play"]);
    before(ctx, "~/dev");
    w.firstLook = answer([found("~/play", "named")]);
    expect((await chooseFolder(ctx, await firstLook(ctx))).path).toBe(at("~/play"));
  });
});

describe("without an answer of the first look", () => {
  it.each<[string, string, string]>([
    ["the folder you are in", "~/dev", "Your folder: ~/dev."],
    ["a folder in Documents", "~/Documents/app", "Your folder: ~/Documents/app."],
    ...["~", "/", "/Users", "/srv/app", "~/.ssh", "~/.config/nvim", "~/.lunafold", "~/Library/Mail", "~/Documents", "~/Desktop", "~/Downloads", "~/apq"].map(
      (cwd): [string, string, string] => ["not one that must never be linked", cwd, "Your folder: ~/my-workspace, a new folder. Put your projects in it."],
    ),
  ])("%s: %s", async (_, cwd, line) => {
    const { w, ctx } = await run(cwd);
    if (cwd === "~/apq") await w.fs.remove(at(cwd));
    await chooseFolder(ctx, await firstLook(ctx));
    expect(w.out).toEqual([`ok ${line}${F}`]);
  });

  it("not an agent's settings folder either, wherever it is", async () => {
    const variable = AGENT_PROFILES.find((p) => p.shown)?.home.dirEnv ?? "";
    for (const cwd of ["~/work", "~/work/settings", "~/work/settings/projects"]) {
      const { w, ctx } = await run(cwd);
      ctx.io.sys = { ...ctx.io.sys, env: { ...ctx.io.sys.env, [variable]: at("~/work/settings") } };
      await chooseFolder(ctx, null);
      expect(w.out[0]).toContain("Your folder: ~/my-workspace");
    }
  });

  it("a folder that was named is linked when setup sees nothing against it", async () => {
    const good = await run("~", ["--folder", "~/dev"]);
    expect(await chooseFolder(good.ctx, null)).toMatchObject({ path: at("~/dev"), why: "named" });
    expect(good.w.out).toEqual([`ok Your folder: ~/dev.${F}`]);
    const bad = await run("~", ["--folder", "~/apq"]);
    expect(await stopOf(chooseFolder(bad.ctx, null))).toEqual(["There is no folder ~/apq.", NAME_IT]);
    const above = await run("~", ["--folder", "/Users"]);
    expect(await stopOf(chooseFolder(above.ctx, null))).toEqual(["/Users holds your home folder, so it cannot be a workspace.", NAME_IT]);
    const file = await run("~", ["--folder", "~/notes.txt"]);
    file.w.fs.writeSync(at("~/notes.txt"), "x");
    expect(await stopOf(chooseFolder(file.ctx, null))).toEqual(["~/notes.txt is a file, not a folder.", NAME_IT]);
  });
});

describe("the size of the folder", () => {
  const small: FolderSize = { files: 10, folders: 2, bytes: 1e9, over: false };
  const big: FolderSize = { files: 9e5, folders: 9e4, bytes: DEFAULTS.setupFolderMaxBytes + 1, over: true };
  const HERE = found("~/dev", "here", 12, "~/dev/app");
  const ALL = found("~/dev", "around", 12, "~/dev/site");

  it.each<[string, FirstLook, Record<string, FolderSize | null>, string, string[]]>([
    ["it fits", answer([HERE]), { "~/dev": small }, "~/dev", []],
    ["too big: the project used last", answer([HERE]), { "~/dev": big, "~/dev/app": small }, "~/dev/app", [`! ~/dev is over 7 GB. Setup takes ~/dev/app instead, the project you used last.${F}`]],
    ["too big, around the project you are in", answer([ALL, APP]), { "~/dev": big, "~/dev/app": small }, "~/dev/app", [`! ~/dev is over 7 GB. Setup takes ~/dev/app instead, the project you are in.${F}`]],
    // A worktree beside its repository: git needs both, so there is no folder for it alone.
    ["too big, and the one you are in cannot stand alone", answer([ALL]), { "~/dev": big, "~/dev/site": small }, "~/dev/site", [`! ~/dev is over 7 GB. Setup takes ~/dev/site instead, the project you used last.${F}`]],
    ["its size does not come", answer([HERE]), { "~/dev": null, "~/dev/app": small }, "~/dev/app", [`! ~/dev is very big. Setup takes ~/dev/app instead, the project you used last.${F}`]],
    ["a new one has none", answer([NEW]), {}, "~/my-workspace", []],
  ])("%s", async (_, look, sizes, path, lines) => {
    const { w, ctx } = await run("~/dev");
    for (const [dir, size] of Object.entries(sizes)) w.folderSizes.set(at(dir), size);
    const folder = await chooseFolder(ctx, look);
    w.out.length = 0;
    const weighed = await weigh(ctx, folder);
    // The counting goes on behind the screen: it says nothing.
    expect(w.out).toEqual([]);
    expect(settle(ctx, folder, weighed).path).toBe(at(path));
    expect(w.out).toEqual(lines);
    expect(w.looks).toEqual(Object.keys(sizes).sort().map((dir) => `--size ${at(dir)} --max-bytes 7000000000`));
    w.screen.check();
  });

  it("the folder that setup would make counts when it is there already, from an install before", async () => {
    const { w, ctx } = await run("~/dev");
    const path = at("~/my-workspace");
    w.fs.mkdirSync(path);
    const folder = await chooseFolder(ctx, answer([NEW]));
    w.folderSizes.set(path, small);
    expect(settle(ctx, folder, await weigh(ctx, folder))).toBe(folder);
    w.folderSizes.set(path, big);
    const weighed = await weigh(ctx, folder);
    expect(await stopOf((async () => settle(ctx, folder, weighed))())).toEqual(["~/my-workspace is over 7 GB.", `Why: ${BILLS}`, NAME_IT]);
  });

  it.each<[string, FirstLook, Record<string, FolderSize | null>, string]>([
    ["both are too big", answer([HERE]), { "~/dev": big, "~/dev/app": big }, "~/dev is over 7 GB, and ~/dev/app is too."],
    ["one is, of the other nothing is known", answer([HERE]), { "~/dev": big, "~/dev/app": null }, "~/dev is over 7 GB, and ~/dev/app is very big."],
    ["no project was used there", answer([found("~/code", "usual_name", 5)]), { "~/code": big }, "~/code is over 7 GB."],
    ["it is the project itself", answer([APP]), { "~/dev/app": big }, "~/dev/app is over 7 GB."],
    ["no size, and no project was used there", answer([found("~/code", "usual_name", 5)]), { "~/code": null }, "~/code is very big."],
  ])("a stop when %s", async (_, look, sizes, what) => {
    const { w, ctx } = await run("~/dev");
    for (const [dir, size] of Object.entries(sizes)) w.folderSizes.set(at(dir), size);
    const folder = await chooseFolder(ctx, look);
    const weighed = await weigh(ctx, folder);
    expect(await stopOf((async () => settle(ctx, folder, weighed))())).toEqual([what, `Why: ${BILLS}`, NAME_IT]);
    expect(ctx.made?.size).toBe(0);
  });

  it("does not matter for a folder that was named: over the limit one line says what it can cost", async () => {
    const { w, ctx } = await run("~", ["--folder", "~/dev"]);
    const look = answer([found("~/dev", "named", 12, "~/dev/app")]);
    const folder = await chooseFolder(ctx, look);
    w.out.length = 0;
    for (const size of [big, small, null]) {
      w.folderSizes.set(at("~/dev"), size);
      expect(settle(ctx, folder, await weigh(ctx, folder))).toBe(folder);
    }
    expect(w.out).toEqual([`~/dev is over 7 GB. ${BILLS}`]);
    expect(w.looks).toHaveLength(3);
    w.screen.check();
  });
});

describe("a new folder", () => {
  const folder: Chosen = { path: at("~/my-workspace"), why: "new", lastProject: null, smaller: null };

  it("is made when setup says so, and written down as setup's own", async () => {
    const { w, ctx } = await run("~");
    before(ctx, "~/my-workspace");
    await makeFolder(ctx, folder);
    expect(await w.fs.stat(folder.path)).toMatchObject({ isDirectory: true, mode: 0o755 });
    expect(ctx.made?.has("folder")).toBe(true);
    expect(w.state().folder).toMatchObject({ path: folder.path, made: true });
  });

  it("is not made when it is there, and never in place of a folder that setup did not choose as new", async () => {
    const { w, ctx } = await run("~");
    before(ctx, "~/dev");
    await makeFolder(ctx, { ...folder, path: at("~/dev") });
    await makeFolder(ctx, { ...folder, path: at("~/apq"), why: "named" });
    expect([await w.fs.stat(at("~/apq")), ctx.made?.size, ctx.state.folder?.made]).toEqual([null, 0, undefined]);
  });

  it("that cannot be made is a stop, and nothing is said to be there", async () => {
    const { ctx } = await run("~");
    before(ctx, "~/my-workspace");
    ctx.io.fs.mkdir = () => Promise.reject(Object.assign(new Error("EACCES"), { code: "EACCES" }));
    expect(await stopOf(makeFolder(ctx, folder))).toEqual(["The folder ~/my-workspace could not be made.", NAME_IT]);
    expect([ctx.made?.size, ctx.state.folder?.made]).toEqual([0, undefined]);
  });
});
