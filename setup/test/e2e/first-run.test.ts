// The first computer (architecture.md §3.5, D-642): one command, no question. What a person can meet on the way
// is saved in texts/, at 80 and at 50 columns.
import { describe, expect, it } from "vitest";
import { DEFAULTS, type FirstLook } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { UNDER_AGENTS } from "../../src/io/agents.ts";
import { runInit } from "../../src/steps/init.ts";
import { at, atTheKey, CLAUDE, CLAUDE_OUT, CODEX, CODEX_OUT, DEV, found, look, NEW, sam } from "../helpers/sam.ts";
import { saved } from "../helpers/saved.ts";
import { HOME, World } from "../helpers/world.ts";

/** The person closes the page with the recovery code, once. */
const nobody = (w: World) => void w.trustSays.push({ ok: false, code: "nobody", what: "Nobody answered. Nothing was changed.", fix: "run npx lunafold again" });
/** Where a call stands among all of them; the test fails when it was not made. */
const place = (w: World, call: string | RegExp): number => {
  const n = w.calls.findIndex((c) => (typeof call === "string" ? c === call : call.test(c)));
  expect(n, String(call)).toBeGreaterThanOrEqual(0);
  return n;
};
/** What makes or changes something in the Cloudflare account. */
const MAKES = /^(?:wrangler\.(?:deploy|putSecrets)|cloudflare\.(?:create|set))/;
/** What starts the program that sends files. */
const STARTS = /^launchd\.bootstrap$/;

describe("the usual run", () => {
  it("is one screen: no question, no key, at most 26 lines and 170 words", () =>
    saved("usual", async (t) => {
      expect(await t.run()).toBe(0);
      expect(t.prompt.asked).toEqual([]);
      if (t.columns !== 80) return;
      const lines = t.text.split("\n").filter((l) => l.trim() !== "" && !l.includes("[the code"));
      const words = lines.join(" ").split(/\s+/).filter((word) => /[\p{L}\d]/u.test(word));
      expect(lines.length).toBeLessThanOrEqual(26);
      expect(words.length).toBeLessThanOrEqual(170);
    }));

  it("does its work in this order", async () => {
    const w = sam();
    await w.init();
    const order = [
      "> ok This Mac: macOS 26.1, Apple silicon",
      "downloader.download",
      "npm.run",
      "look.first",
      "> ok Claude Code, signed in",
      /^> ok Your folder: ~\/dev, 12 projects\./,
      "> == 1 of 2 Cloudflare",
      "wrangler.login",
      "> ok Signed in: Sam's Account.",
      "cloudflare.listWorkers",
      "cloudflare.createBucket",
      "wrangler.deploy",
      "hub.health",
      /^> ok Your hub: /,
      "hub.bootstrap",
      "lunafold.keychainSetDeviceToken",
      "lunafold.hooksInstall",
      "> == 2 of 2 Your recovery code",
      "lunafold.trust",
      "> ok Your recovery code is saved. This computer is in your list of machines.",
      "launchd.bootstrap",
      "wrangler.logout",
      "look.hub",
      "> (full) setup is done.",
    ];
    const places = order.map((call) => place(w, call));
    expect(places).toEqual([...places].sort((a, b) => a - b));
    // One of each, and nothing of a server.
    for (const once of ["wrangler.login", "wrangler.deploy", "cloudflare.createBucket", "hub.bootstrap", "lunafold.trust", "launchd.bootstrap"]) {
      expect(w.calls.filter((c) => c === once), once).toHaveLength(1);
    }
    expect([w.fly.calls, w.sshScripts, w.agentLogins]).toEqual([[], [], []]);
    // The page of the hub shows, and nobody is asked to make a key for it here.
    expect(w.calls).not.toContain("hub.createSetupCode");
  });

  it("keeps the keys in the Keychain: in no file, and not in what --verbose shows", async () => {
    const w = sam();
    await w.init(["--verbose"]);
    const kept = `${w.fs.allText("/pkg")}\n${JSON.stringify(w.screen.programs)}`;
    expect(w.screen.programs.length).toBeGreaterThan(0);
    expect(kept).not.toMatch(/lfs_|lfa_|lfd_|lfb_|cf-oauth/);
  });

  it("shows the recovery code while Claude's part still installs, and waits for it at the end", async () => {
    const w = await sam().haveTool();
    let installed = () => undefined as void;
    const done = new Promise<void>((resolve) => (installed = resolve));
    const io = w.io();
    const ctx = await w.ctx();
    let running = false;
    ctx.io.npm = {
      ...io.npm,
      run: async (args, opts) => {
        running = true;
        await done;
        running = false;
        return io.npm.run(args, opts);
      },
    };
    let atCode: boolean | undefined;
    w.onCode = () => void (atCode = running);
    w.screen.onWait = (words) => {
      if (words.startsWith("Finishing: ")) installed();
    };
    expect(await runInit(ctx)).toBe(0);
    expect(atCode).toBe(true);
    expect(w.out).toContain(".. Finishing: Claude Code's part");
    expect(w.out).toContain("(full) setup is done.");
    await ctx.exit?.run();
  });
});

describe("what a person can meet on the way", () => {
  const signsIn = (code: number) => (w: World) => {
    const answer = w.onExec;
    w.onExec = (r) => (r.args.join(" ") === "auth login" ? { code } : answer(r));
  };
  const old = { ...CLAUDE, state: "too_old", version: "2.1.300", minVersion: "2.1.327" } as const;
  const home = (folders: FirstLook["folders"], agents = [CLAUDE]) => look(agents, folders, { refused: { path: HOME, why: "home" } });
  it.each<[string, string, { cwd?: string; seen?: FirstLook }, ((w: World) => void)?]>([
    ["the agent is signed out", "agent-signed-out", { seen: look([CLAUDE_OUT]) }, signsIn(0)],
    ["the person ends that sign-in", "agent-sign-in-ended", { seen: look([CLAUDE_OUT]) }, signsIn(130)],
    ["no agent", "no-agent", { seen: look([]) }],
    ["two agents", "two-agents", { seen: look([CLAUDE, CODEX]) }],
    ["the second one is signed out", "second-agent-signed-out", { seen: look([CLAUDE, CODEX_OUT]) }],
    ["the only agent is too old", "agent-too-old", { seen: look([old]) }],
    ["in the home folder", "home-folder", { cwd: "~", seen: home([found("~/dev", "most_used", 12, "~/dev/app"), NEW]) }],
    ["in a project in ~/Downloads", "one-project", { cwd: "~/Downloads/app", seen: look([CLAUDE], [found("~/Downloads/app", "repository", 1), NEW]) }],
    ["no project was found", "new-folder", { cwd: "~", seen: home([NEW]) }],
    ["a browser that is not here: the code comes in the terminal", "no-browser", {}, (w) => void (w.browserHere = false)],
  ])("%s", (_, name, person, change) =>
    saved(name, async (t) => {
      sam(t, person);
      change?.(t);
      expect(await t.run()).toBe(0);
      expect(t.prompt.asked).toEqual([]);
      expect(t.screen.open).toBe(0);
    }));
});

describe("nothing leaves before its time", () => {
  /** What the hub has: files come only from the program, and a computer is online only through it. */
  const untouched = (w: World) => {
    expect(w.calls.filter((c) => STARTS.test(c))).toEqual([]);
    expect([w.loaded.size, w.launchdBootstraps, w.exec.ran.filter(({ args }) => args[0] === "daemon" && args[1] !== "stop")]).toEqual([0, 0, []]);
  };

  it("the program starts only after this computer is in its list of machines", async () => {
    const w = sam();
    nobody(w);
    await expect(w.init()).rejects.toMatchObject({ code: "nobody", message: "Nobody confirmed the recovery code." });
    untouched(w);
    expect([w.trustAsks.length, w.deployment()?.list]).toEqual([1, undefined]);
    // In the next run he confirms, and it starts.
    w.onCode = () => untouched(w);
    await w.init();
    expect([w.status, w.launchdBootstraps, w.codesShown]).toEqual([0, 1, 1]);
  });

  it("a program of an earlier setup that still runs here is taken away before the new key is stored: with that key it would send its old folder", async () => {
    const w = sam();
    await w.init();
    await w.fs.remove(at("~/.lunafold/setup-state.json"));
    expect(w.loaded.size).toBe(1);
    const from = w.calls.length;
    const running: number[] = [];
    w.onCode = () => void running.push(w.loaded.size);
    await w.init(["--new"]);
    const calls = w.calls.slice(from);
    expect(running).toEqual([0]);
    expect(calls).toContain("launchd.bootout");
    expect(calls.indexOf("launchd.bootout")).toBeLessThan(calls.indexOf("lunafold.keychainSetDeviceToken"));
    expect([w.status, w.loaded.size, w.cf.workers.size]).toEqual([0, 1, 2]);
  });

  it("says what macOS asks right before its program starts, only for a folder that macOS guards", async () => {
    const line = "macOS asks now if Lunafold may open your Documents folder. Choose Allow, or nothing syncs.";
    for (const [folder, says] of [["~/Documents/GitHub", true], ["~/dev", false]] as const) {
      const w = sam(undefined, { cwd: folder, seen: look([CLAUDE], [found(folder, "around", 2), NEW]) });
      let started = -1;
      const add = w.loaded.add.bind(w.loaded);
      w.loaded.add = (label) => ((started = w.out.length), add(label));
      await w.init();
      const said = w.out.findIndex((l) => l.includes(line));
      expect([said >= 0, started > said], folder).toEqual([says, true]);
      // The next run finds it running, and nobody is asked again.
      if (says) {
        w.out = [];
        await w.init();
        expect(w.output()).not.toContain("macOS asks");
      }
    }
  });

  it("nor before it when a run was cut there", async () => {
    const w = sam();
    w.onCode = () => {
      throw new Error("cut");
    };
    await expect(w.init()).rejects.toThrow("cut");
    untouched(w);
    expect(w.keychain.has("device-token")).toBe(true);
  });

  it("without a screen for the recovery code nothing starts and no list is made: it says where to go, with status 2", async () => {
    const w = sam();
    w.codeCanShow = false;
    await w.init();
    expect(w.status).toBe(2);
    untouched(w);
    expect(w.deployment()?.list).toBeUndefined();
    expect(w.output()).toContain("This needs you at this computer.");
    w.codeCanShow = true;
    await w.init();
    expect([w.status, w.codesShown, w.cf.workers.size]).toEqual([0, 1, 1]);
  });

  it.each(UNDER_AGENTS)("under an agent, which sets %s, it says so before anything is made, with status 2", async (name) => {
    const w = sam();
    w.env = { ...w.env, [name]: "1" };
    await w.init();
    expect(w.output()).toContain(`it looks like an agent's shell (${name} is set)`);
    expect(w.status).toBe(2);
    expect(w.output()).toContain("run `npx lunafold` in a terminal of your own. It shows your recovery code.");
    expect([w.cf.logins, w.cf.workers.size, w.trustAsks, w.fs.isDir(`${HOME}/.lunafold`)]).toEqual([0, 0, [], false]);
  });

  it("setup itself hands the program no key and no word that could name a code", async () => {
    const w = sam();
    await w.init(["--verbose"]);
    expect(w.trustAsks).toEqual([{ call: "first", asks: {} }]);
  });

  it("nothing is made in the account when the sign-in, the account or the hub rule stops the run", async () => {
    const stops: [string, (w: World) => void, string[]?][] = [
      ["the sign-in is refused", (w) => {
        w.prompt.interactive = false;
        w.cf.loginEnds = [{ end: "refused" }];
      }, ["--folder", at("~/dev")]],
      ["another account is named", () => undefined, ["--account-id", "f".repeat(32)]],
      ["a hub is there, and a new one was asked for by its name", (w) => void w.cf.put("lunafold-aaaaaa", { LUNAFOLD_ORIGIN: "https://x", LUNAFOLD_WORKSPACE: "dev", LUNAFOLD_MADE_ON: "MacBook-Pro" }), ["--space-name", "other"]],
      ["the folder that was named is not there", (w) => void (w.firstLook = look([CLAUDE], [], { refused: { path: at("~/gone"), why: "missing" } })), ["--folder", at("~/gone")]],
    ];
    for (const [why, change, args] of stops) {
      const w = sam();
      change(w);
      const before = w.cf.holds();
      await expect(w.init(args), why).rejects.toThrow();
      expect(w.calls.filter((c) => MAKES.test(c)), why).toEqual([]);
      expect(w.cf.holds(), why).toEqual(before);
      untouched(w);
      expect([...w.cf.live], why).toEqual([]);
    }
    const w = sam();
    await w.init();
    expect(place(w, MAKES)).toBeGreaterThan(place(w, "cloudflare.listWorkers"));
  });
});

describe("another folder: f", () => {
  /** The hub is there and knows this computer, and the recovery code comes next. */
  const KEY = "this computer's key is stored";
  /** Presses f in the wait `words`, or then, and types `answer`. */
  const change = (w: World, words: RegExp | typeof KEY, answer = "~/other") => {
    let pressed = 0;
    w.fs.mkdirSync(at("~/other"));
    const first = w.firstLook;
    w.prompt.on(/^Folder \(Enter keeps /, () => {
      w.firstLook = look([CLAUDE], [found("~/other", "named", 3)]);
      return answer;
    });
    const press = () => {
      if (pressed++ === 0) expect(w.screen.press("f")).toBe(true);
    };
    if (words === KEY) atTheKey(w, press);
    else w.screen.onWait = (now) => void (words.test(now) && press());
    return { again: () => void (w.firstLook = first) };
  };
  const linked = (w: World) => JSON.parse(w.fs.text(at("~/.lunafold/config.json")) ?? "").spaces[0];

  it.each<[string, RegExp | typeof KEY, number]>([
    ["Cloudflare's page is open", /^Waiting for Allow in your browser$/, 1],
    [KEY, KEY, 2],
  ])("while %s: that folder is linked, and the hub has its name", async (_, words, uploads) => {
    const w = sam();
    change(w, words);
    await w.init();
    expect(w.status).toBe(0);
    expect(w.prompt.asked).toEqual(["Folder (Enter keeps ~/dev)"]);
    expect(linked(w)).toMatchObject({ path: at("~/other"), name: "other" });
    expect(w.deployment()?.spaceName).toBe("other");
    expect((w.worker().config.vars as Record<string, string>).LUNAFOLD_WORKSPACE).toBe("other");
    expect(w.cf.deployCalls).toHaveLength(uploads);
    // Its settings are written before the program reads them.
    expect(w.launchdBootstraps).toBe(1);
    expect(w.out.at(-1)).toBe("Next: run `cd ~/other`, type `claude` and ask something. Your dashboard shows the reply.");
  });

  it("the answer is waited for: neither the account nor the program hears of the folder before", async () => {
    const w = sam();
    change(w, KEY);
    const text = w.prompt.text.bind(w.prompt);
    w.prompt.text = async (q, opts) => {
      for (let i = 0; i < 50; i++) await new Promise((r) => setImmediate(r));
      expect(w.launchdBootstraps).toBe(0);
      return text(q, opts);
    };
    await w.init();
    expect(linked(w).path).toBe(at("~/other"));
  });

  it("asks nothing any more once the run writes the last settings: it says once what another folder takes", async () => {
    const w = sam();
    let pressed = 0;
    w.screen.onWait = (now) => {
      if (!now.startsWith("Waiting for your hub to see")) return;
      for (; pressed < 2; pressed++) w.screen.press("f");
    };
    await w.init();
    expect([pressed, w.prompt.asked]).toEqual([2, []]);
    expect(linked(w).path).toBe(at("~/dev"));
    expect(w.out.filter((l) => l.startsWith("~/dev is your folder"))).toEqual([
      "~/dev is your folder now, and it stays there. Another folder gets a hub of its own: `npx lunafold uninstall`, then `npx lunafold init --new --folder <path>`",
    ]);
  });

  it.each([
    ["goes again when it is empty", () => undefined, false],
    ["stays when somebody has put something into it", (w: World) => w.fs.writeSync(at("~/my-workspace/notes.md"), "mine"), true],
  ])("the folder that setup made for a run without a project %s", async (_, put, stays) => {
    const w = sam();
    w.cwd = HOME;
    w.firstLook = look([CLAUDE], [NEW], { refused: { path: HOME, why: "home" } });
    // The list names the folder, so it is made only then: `f` comes in the run after, when nobody confirmed the code.
    nobody(w);
    await expect(w.init()).rejects.toMatchObject({ code: "nobody" });
    expect(await w.fs.stat(at("~/my-workspace"))).toMatchObject({ isDirectory: true });
    put(w);
    change(w, /^Finishing/);
    await w.init();
    expect(w.prompt.asked).toEqual(["Folder (Enter keeps ~/my-workspace)"]);
    // The hub keeps the name of the run that made it: only that one had the key for it.
    expect(linked(w)).toMatchObject({ path: at("~/other"), name: "my-workspace" });
    expect((await w.fs.stat(at("~/my-workspace"))) !== null).toBe(stays);
    expect(w.state().folder).toEqual({ path: at("~/other"), name: "other", caseInsensitive: false, named: true, id: expect.any(String) });
  });
});

describe("work behind the screen that fails", () => {
  const last = (w: World) => w.out.slice(w.out.findIndex((l) => /^\((?:almost )?full\)/.test(l)));

  it("the program, twice: the run stops before the account, and names the way on", async () => {
    const w = sam();
    w.downloads.clear();
    await expect(w.init()).rejects.toMatchObject({ message: "Lunafold's program could not be installed.", hint: expect.stringContaining("run the same command again") });
    expect(w.downloaded.length).toBeGreaterThanOrEqual(2);
    expect(w.calls.filter((c) => (c.startsWith("wrangler") && c !== "wrangler.version") || c.startsWith("cloudflare"))).toEqual([]);
  });

  it("the program, once: nobody hears of it", async () => {
    const w = sam();
    const [url] = [...w.downloads.keys()];
    const io = w.io();
    const ctx = await w.ctx();
    let failed = 0;
    ctx.io.downloader = {
      download: async (from, max) => {
        if (failed++ === 0) throw new ApiError("download", 0, null, "no network", true);
        return io.downloader.download(from, max);
      },
    };
    expect(url).toBeDefined();
    expect(await runInit(ctx)).toBe(0);
    expect(w.output()).not.toContain("no network");
    await ctx.exit?.run();
  });

  it.each([
    ["early", 0],
    ["late, after the recovery code", 1],
  ])("Claude's part, twice and %s: the end says it, and one command", async (_, when) => {
    const w = await sam().haveTool();
    const io = w.io();
    const ctx = await w.ctx();
    let connected = () => undefined as void;
    const phone = new Promise<void>((resolve) => (connected = resolve));
    let tries = 0;
    ctx.io.npm = {
      ...io.npm,
      run: async (args, opts) => {
        tries++;
        if (when === 1) await phone;
        w.npmFails = 1;
        return io.npm.run(args, opts);
      },
    };
    w.onCode = () => void setTimeout(connected, 5);
    expect(await runInit(ctx)).toBe(0);
    expect(tries).toBe(2);
    expect(last(w)[0]).toBe("(almost full) Claude Code's part for sessions from your dashboard is missing.");
    expect(last(w).at(-1)).toBe("Next: run `npx lunafold init --adapter`. It says what is in the way. Sessions that you start here show on your dashboard already.");
    await ctx.exit?.run();
  });

  it("the hooks, twice: the end says it, and the next run installs them", async () => {
    const w = sam();
    w.hooksFailures = 2;
    await w.init();
    expect(last(w)[0]).toBe("(almost full) the hooks for Claude Code are missing.");
    expect(last(w).at(-1)).toBe("Next: run `~/.lunafold/bin/lunafold hooks install`. It says what is in the way.");
    await w.init();
    expect(w.hooksInstalled).toBe(1);
  });

  it("the size of the folder: it is linked all the same", async () => {
    const w = sam();
    w.folderSizes.set(at("~/dev"), null);
    await w.init();
    expect(w.state().folder).toMatchObject({ path: at("~/dev") });
    expect(w.status).toBe(0);
  });
});

describe("a run that goes on", () => {
  it("after nobody confirmed the code: the code again, no page of Cloudflare, and nothing is made a second time", async () => {
    const w = sam();
    nobody(w);
    await expect(w.init()).rejects.toMatchObject({ code: "nobody" });
    const from = w.out.length;
    await w.init();
    expect(w.status).toBe(0);
    expect(w.prompt.asked).toEqual([]);
    expect([w.cf.workers.size, w.cf.buckets.size, w.cf.logins, w.codesShown]).toEqual([1, 1, 1, 1]);
    expect(w.out.slice(from).filter((l) => l.startsWith("== "))).toEqual(["== 1 of 1 Your recovery code"]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
  });

  it("cut after the code was saved: the code is not shown again, and nothing of Cloudflare is asked again", async () => {
    const w = sam();
    const cut = await w.ctx();
    cut.io.launchd = { ...cut.io.launchd, bootstrap: () => Promise.reject(new Error("cut")) };
    await expect(runInit(cut)).rejects.toThrow();
    await cut.exit?.run();
    expect(w.loaded.size).toBe(0);
    const [from, logins] = [w.out.length, w.cf.logins];
    await w.init();
    expect(w.status).toBe(0);
    expect([w.codesShown, w.cf.logins, w.cf.workers.size]).toEqual([1, logins, 1]);
    expect(w.out.slice(from).filter((l) => l.startsWith("== "))).toEqual([]);
  });
});

describe("a run that must not do anything", () => {
  it("--dry-run writes and calls nothing, and gets to the end", async () => {
    const w = sam();
    const before = w.cf.holds();
    await w.init(["--dry-run"]);
    expect(w.status).toBe(0);
    expect(w.fs.writes).toEqual([]);
    expect(w.cf.holds()).toEqual(before);
    expect([w.cf.logins, w.downloaded, w.npmRuns, w.hooksInstalled, w.launchdBootstraps, w.browserOpened, w.router.bootstrapCalls]).toEqual([0, [], [], 0, 0, [], 0]);
    expect(w.keychain.size).toBe(0);
    expect(w.prompt.asked).toEqual([]);
    // Its end is no moon, no list of what was added and no first message: nothing is there.
    expect(w.out.at(-1)).toBe("ok Dry run: nothing was changed. To set up this computer: `npx lunafold init`");
    expect(w.output()).not.toMatch(/\(full\)|Added here|Next:/);
  });

  it("without a terminal it says the commands and makes nothing; an option says that it is meant", async () => {
    const w = sam();
    w.prompt.interactive = false;
    await w.init();
    expect(w.status).toBe(2);
    expect(w.calls.filter((c) => !c.startsWith("> "))).toEqual([]);
    expect(w.fs.writes).toEqual([]);
    expect(w.output()).toBe(
      "  Setup needs a terminal: it opens your browser and waits for you\n  there.\n\n  npx lunafold             set up this computer\n  npx lunafold join        add it to a workspace by name\n  npx lunafold user@server add a server\n  npx lunafold --help      all commands\n\n  Nothing was created or changed.",
    );
    await w.init(["--verbose"]);
    expect(w.status).toBe(2);
    await w.init(["--folder", at("~/dev")]);
    expect(w.status).toBe(0);
    expect(w.prompt.asked).toEqual([]);
  });
});
