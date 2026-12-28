// Every end of a run that is not the good one: its words as the person sees them, and that they are true. The texts are in
// ./texts, one file for a window of 80 columns and one for 50.
import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { HAS } from "../../src/commands.ts";
import { type Made } from "../../src/context.ts";
import { ApiError } from "../../src/errors.ts";
import { PATH_MARKER } from "../../src/lib/shell-path.ts";
import { liveTempDirs } from "../../src/lib/temp.ts";
import { saved, type Terminal } from "../helpers/saved.ts";
import { HOME, TMP } from "../helpers/world.ts";


/** What the last line says of this computer and of the account, each beside what the fakes hold. */
function toldAndTrue(t: Terminal): void {
  const files = [...t.fs.files.keys()];
  const words = t.text.replace(/\s+/g, " ");
  const said = words.slice(Math.max(words.lastIndexOf("What exists now"), words.lastIndexOf("Nothing was "), 0));
  const uploads = [...t.cf.workers.values()].map((worker) => worker.deploys);
  const there: Partial<Record<Made | "name", [RegExp, boolean]>> = {
    program: [/Lunafold's program|Claude Code's part|Cloudflare's tool/, files.some((f) => /\.lunafold\/(?:bin|agents|tools)\//.test(f))],
    config: [/settings in ~\/\.lunafold/, files.includes(`${HOME}/.lunafold/config.json`)],
    token: [/this computer's key/, t.keychain.size > 0],
    hooks: [/hooks for Claude Code/, t.hooksInstalled > t.hooksUninstalled],
    background: [/the program in the background/, t.loaded.size > 0],
    profile_line: [/a line in ~/, files.some((f) => t.fs.text(f)?.includes(PATH_MARKER))],
    storage: [/the storage lunafold-/, t.cf.buckets.size > 0],
    hub: [/(?<!a name for )your hub/, uploads.some((n) => n > 0)],
    name: [/a name for your hub/, uploads.includes(0)],
  };
  const which = (at: 0 | 1) => Object.entries(there).filter(([, [words, is]]) => (at === 0 ? words.test(said) : is)).map(([what]) => what);
  expect(which(0)).toEqual(which(1));
  overAtOnce(t);
}

/** Setup's own sign-in has ended at Cloudflare, no folder with a secret is left, and no lock. The programs: main.test.ts. */
function overAtOnce(t: Terminal): void {
  expect([...t.cf.live]).toEqual([]);
  const left = [...t.fs.files.keys(), ...t.fs.dirs.keys()].filter((f) => f.startsWith(`${TMP}/`) || /lunafold-cf-|setup\.lock/.test(f));
  // The process deletes these itself as the last thing it does (closeRun, and the end of a signal).
  expect(left.filter((f) => !liveTempDirs().some((dir) => f.startsWith(dir)))).toEqual([]);
}

/** The upload never ends. Cloudflare has the hub's name by then, and nothing in it; `cut` can wait for the words. */
const uploadsForEver = (t: Terminal): void => {
  const wrangler = t.cf.wrangler.bind(t.cf);
  t.cf.wrangler = (opts) => ({
    ...wrangler(opts),
    deploy: (a) => {
      const { name } = JSON.parse(t.fs.text(a.configPath) ?? "{}") as { name: string };
      t.cf.put(name, {}, { deploys: 0, createdAt: t.t });
      t.screen.onWait("The upload runs");
      return new Promise(() => undefined);
    },
  });
};

describe("a stop", () => {
  it("a hub in the account that this computer did not make", () =>
    saved("hub-there", async (t) => {
      t.cf.put(
        "lunafold-ab12cd",
        { LUNAFOLD_ORIGIN: "https://lunafold-ab12cd.you.workers.dev", LUNAFOLD_WORKSPACE: "dev", LUNAFOLD_MADE_ON: "MacBook-Pro" },
        { createdAt: Date.UTC(2026, 11, 12, 12) },
      );
      expect(await t.run()).toBe(1);
      expect(t.cf.deployCalls).toEqual([]);
      t.cf.workers.clear(); // Somebody else's: the last line is about what setup made.
      toldAndTrue(t);
    }));

  it("no network: before a page opens that would not load", () =>
    saved("no-network", async (t) => {
      t.cf.online = false;
      expect(await t.run()).toBe(1);
      expect([t.browserOpened, t.cf.logins]).toEqual([[], 0]);
      toldAndTrue(t);
    }));

  it("github.com that does not answer: the wait says so, and the stop names one way on", () =>
    saved("no-download", async (t) => {
      const waits: string[] = [];
      t.screen.onWait = (words) => void waits.push(words);
      const io = t.io.bind(t);
      t.io = () => ({ ...io(), downloader: { download: () => Promise.reject(new ApiError("download", 0, null, "GET https://github.com/x: fetch failed", true)) } });
      expect(await t.run()).toBe(1);
      expect(t.screen.lines).toContain(".. Getting Lunafold. github.com does not answer yet");
      expect(t.cf.logins).toBe(0);
      toldAndTrue(t);
    }));

  it("storage that somebody asked for and nobody turns on", () =>
    saved("storage-off", async (t) => {
      t.cf.notEntitled = Number.POSITIVE_INFINITY;
      expect(await t.run("init", "--storage", "r2")).toBe(1);
      toldAndTrue(t);
    }));

  it("a sign-in that nobody finishes, and then no key any more", () =>
    saved("no-allow", async (t) => {
      t.cf.loginEnds = [{ end: "timed_out" }];
      expect(await t.run()).toBe(1);
      toldAndTrue(t);
    }));

  it("an upload that Cloudflare does not take", () =>
    saved("no-upload", async (t) => {
      t.cf.failDeploys = 99;
      expect(await t.run()).toBe(1);
      toldAndTrue(t);
    }));

  it("nobody confirms", () =>
    saved("nobody", async (t) => {
      t.router.onSetupCode = () => undefined;
      expect(await t.run()).toBe(1);
      toldAndTrue(t);
    }));

  it("a system that nobody tried: before anything is made", async () => {
    await saved("another-system", async (t) => {
      t.sys.platform = "freebsd";
      expect(await t.run()).toBe(1);
      expect([...t.fs.dirs.keys()]).not.toContain(`${HOME}/.lunafold`);
    });
  });
});

describe("Ctrl-C", () => {
  it("in the first seconds", () =>
    saved("cut-at-once", async (t) => {
      await t.cut(/^Getting Lunafold/);
      toldAndTrue(t);
    }));

  it("while Cloudflare's page is open", () =>
    saved("cut-at-cloudflare", async (t) => {
      t.cf.loginEnds = ["waits"];
      await t.cut(/^Waiting for Allow/);
      toldAndTrue(t);
    }));

  it("while the hub is made", () =>
    saved("cut-at-the-hub", async (t) => {
      await t.cut(/^Making your hub/);
      toldAndTrue(t);
    }));

  it("in the middle of the hub's upload", () =>
    saved("cut-in-the-upload", async (t) => {
      uploadsForEver(t);
      await t.cut(/^The upload runs/);
      toldAndTrue(t);
    }));

  it("at the dashboard", () =>
    saved("cut-at-the-phone", async (t) => {
      t.router.onSetupCode = () => undefined;
      await t.cut(/^Waiting for you in the browser/);
      toldAndTrue(t);
    }));

  it("after the dashboard", () =>
    saved("cut-after-the-phone", async (t) => {
      await t.cut(/^Waiting for your hub to see/);
      toldAndTrue(t);
    }));
});

describe("an uninstall after a run that was cut", () => {
  /** What this computer still has of Lunafold, but for the record and the settings, which `--purge` takes. */
  const left = (t: Terminal) => [
    ...[...t.fs.files.keys()].filter((f) => /\.lunafold\/(?:bin|agents)\/|LaunchAgents|hooks/.test(f) || t.fs.text(f)?.includes(PATH_MARKER)),
    ...t.loaded,
    ...(t.hooksInstalled > t.hooksUninstalled ? ["the hooks"] : []),
  ];

  it.each<[string, string, RegExp]>([
    ["at Cloudflare's page", "gone-after-cloudflare", /^Waiting for Allow/],
    ["in the hub's upload", "gone-after-the-upload", /^The upload runs/],
    ["at the dashboard", "gone-after-the-code", /^Waiting for you in the browser/],
    ["after the dashboard", "gone-after-the-phone", /^Waiting for your hub to see/],
  ])("%s: takes away what is there, and names in the account only what was made", (_when, name, at) =>
    saved(name, async (t) => {
      if (name === "gone-after-cloudflare") t.cf.loginEnds = ["waits"];
      if (name === "gone-after-the-upload") uploadsForEver(t);
      if (name === "gone-after-the-code") t.router.onSetupCode = () => undefined;
      await t.cut(at);
      t.prompt.on(/^Remove /, true);
      expect(await t.run("uninstall")).toBe(0);
      expect(left(t)).toEqual([]);
      expect(t.text.includes("npx wrangler delete")).toBe(t.cf.workers.size > 0);
      expect(t.text.includes("empty it, then delete it")).toBe(t.cf.buckets.size > 0);
      expect(t.text.includes("security delete-generic-password")).toBe(t.keychain.size > 0);
      // Before the first passkey nobody can open it.
      expect(t.text.replace(/\s+/g, " ").includes("open your dashboard")).toBe(name === "gone-after-the-phone");
      overAtOnce(t);
      // A second one finds nothing.
      const { text } = t;
      expect(await t.run("uninstall")).toBe(0);
      expect(t.text.replace(/\s+/g, " ")).toContain("There was nothing of Lunafold to remove on this Mac.");
      t.text = text;
    }),
  );

  it("says what it could not remove, does the rest, and a later one finishes it", () =>
    saved("gone-but-for-the-program", async (t) => {
      t.router.onSetupCode = () => undefined;
      await t.cut(/^Waiting for you in the browser/);
      t.prompt.on(/^Remove /, true);
      t.fs.fault("remove", `${HOME}/.lunafold/bin`, "EACCES");
      expect(await t.run("uninstall")).toBe(0);
      expect(t.text).toContain("Setup could not remove ~/.lunafold/bin");
      expect(t.text).not.toContain("Removed Lunafold's program");
      expect(left(t)).toEqual([`${HOME}/.lunafold/bin/lunafold`]);
      const { text } = t;
      t.fs.faults.clear();
      expect(await t.run("uninstall")).toBe(0);
      expect(left(t)).toEqual([]);
      t.text = text;
    }));
});

describe("all saved texts", () => {
  const dir = new URL("texts/", import.meta.url);
  const texts = readdirSync(dir).map((name) => [name, readFileSync(new URL(name, dir), "utf8")] as const);

  it("are there", () => expect(texts.length).toBeGreaterThanOrEqual(20));

  it.each(texts)("%s: no word of the code, no sign that setup does not use, no command that is not there, no secret", (name, text) => {
    const words = text.replace(/https:\/\/\S+/g, "").replace(/\s+/g, " ");
    // A command is as it is, and a plan of Cloudflare has its name.
    const prose = words.replace(/`[^`]*`/g, "").replace("Workers Paid", "");
    // The steps of a server from before are as they were.
    if (!/^from-before-with-a/.test(name)) {
      expect(prose).not.toMatch(/\b(?:router|workers?|buckets?|space|daemon|adapter|machine|deployment|lease|laptop|chat|self-hosted)\b/i);
    }
    expect(prose).not.toMatch(/\b(?:beta|planned|coming soon|experimental)\b/i);
    expect(words).not.toMatch(/[–—]|\p{Extended_Pictographic}/u);
    for (const [command, here] of Object.entries(HAS)) if (!here) expect(words).not.toMatch(new RegExp(`\\blunafold ${command}\\b`));
    expect(text).not.toMatch(/lfa_|lfd_|lfm_|lfe_|lfs_|lfp-|cf-oauth|cfut_|FlyV1|sk-ant/);
    const columns = Number(/-(\d+)\.txt$/.exec(name)?.[1]);
    // A line to copy, in a list of commands too, is never broken.
    const toCopy = /^(?: {6}|f=\$\(mktemp\) )/;
    const tooWide = text.split("\n").filter((line) => line.length > columns && !toCopy.test(line) && /\S\s/.test(line.trim().replace(/`[^`]*`/g, "x")));
    expect(tooWide).toEqual([]);
  });
});
