// A run on a computer that has met setup before: one that was cut and goes on, one that is set up, an update, a hub that
// went away, `--recover`, and the installs of versions before this one. The texts are in ./texts (stops.test.ts checks them).
import { describe, expect, it } from "vitest";
import { FakeFs } from "../helpers/fake-fs.ts";
import { endsWithTheDay, midnight, saved, type Terminal } from "../helpers/saved.ts";
import { CLAUDE_OUT, look } from "../helpers/sam.ts";
import { ACP_DIR, freshFlyAnswers, HOME, World } from "../helpers/world.ts";

const BIN = `${HOME}/.lunafold/bin/lunafold`;
const CONFIG = `${HOME}/.lunafold/config.json`;
const RECORD = `${HOME}/.lunafold/setup-state.json`;

/** A run that asks nothing: not one question, and no key but the ones that the test presses. */
async function quiet(t: Terminal, ...args: string[]): Promise<number> {
  const asked = t.prompt.asked.length;
  const status = await t.run("init", ...args);
  expect(t.prompt.asked.slice(asked)).toEqual([]);
  return status;
}
/** Changes the record as a hand or an older version would. */
function record(t: World, change: (state: Record<string, any>) => void): void {
  const state = t.state();
  change(state);
  t.fs.writeSync(RECORD, JSON.stringify(state), 0o600);
}
/** What a computer that is set up has. */
function whole(t: Terminal): void {
  const me = (JSON.parse(t.fs.text(CONFIG) ?? "{}") as { deviceId?: string }).deviceId ?? "";
  expect(t.deployment()?.list?.has(me)).toBe(true);
  expect(t.fs.text(BIN)).toBe(`binary ${t.version} darwin/arm64`);
  expect(t.fs.text(`${ACP_DIR}/package.json`)).not.toBeNull();
  expect(JSON.parse(t.fs.text(CONFIG) ?? "{}")).toMatchObject({ routerUrl: t.hubUrl });
  expect(t.keychain.get("device-token")).toBe(t.liveToken("laptop"));
  expect([t.loaded.size, t.daemonStopped, t.hooksInstalled > 0]).toEqual([1, false, true]);
  expect(t.fs.text(`${HOME}/.zprofile`)).toContain(".lunafold/bin");
  expect(t.state().done).toMatchObject({ trust: expect.any(Number), launchd: expect.any(Number) });
  expect([...t.cf.live]).toEqual([]);
}

describe("a run that was cut goes on", () => {
  // Nobody is told to sign up at Cloudflare once this computer knows the account. All else is as in a first run.
  const CUTS: [string, string, RegExp | "at the code", ((t: Terminal) => void)?][] = [
    ["in the first seconds", "goes-on", /^Getting Lunafold/],
    ["while Cloudflare's page is open", "goes-on", /^Waiting for Allow/, (t) => (t.cf.loginEnds = ["waits"])],
    ["while the hub is made", "goes-on-in-the-account", /^Making your hub/],
    ["at the recovery code", "goes-on-at-the-code", "at the code"],
  ];
  it.each(CUTS)("%s: the next run asks nothing, also from another folder, and ends as a first one does", async (_name, text, at, before) => {
    await saved(text, async (t) => {
      before?.(t);
      await t.cut(at);
      t.cwd = HOME;
      expect(await quiet(t)).toBe(0);
      whole(t);
      // One hub and one storage, whatever the first run got to, and one list with this computer alone.
      expect([t.cf.workers.size, t.cf.buckets.size, t.deployment()?.list?.size]).toEqual([1, 1, 1]);
      // Drawn names differ from cut to cut.
      t.text = t.text.replace(/lunafold-[a-z0-9]{6}\b/g, "lunafold-k3x9a2");
    });
  });

  it("cut after the code was saved: it is not shown again, and no page of Cloudflare opens", () =>
    saved("goes-on-after-the-code", async (t) => {
      await t.cut(/^Waiting for your hub to see/);
      record(t, (s) => delete s.done.launchd);
      t.loaded.clear();
      const logins = t.cf.logins;
      expect(await quiet(t)).toBe(0);
      expect([t.cf.logins, t.codesShown]).toEqual([logins, 1]);
      whole(t);
    }));

  it("cut after the program had the code confirmed and before setup wrote it down: the program knows it, and shows no second one", () =>
    saved("goes-on-known", async (t) => {
      await t.cut(/^Waiting for your hub to see/);
      record(t, (s) => (delete s.done.launchd, delete s.done.trust));
      t.loaded.clear();
      expect(await quiet(t)).toBe(0);
      expect(t.codesShown).toBe(1);
      whole(t);
    }));

  it("cut in its last seconds, with the program started: the next run says the last lines, and the one after it a single line", () =>
    saved("goes-on-to-the-last-lines", async (t) => {
      await t.cut(/^Waiting for your hub to see/);
      expect([t.loaded.size, t.state().lastLines]).toEqual([1, true]);
      expect(await quiet(t)).toBe(0);
      whole(t);
      const text = t.text;
      expect(t.state().lastLines).toBeUndefined();
      expect(await quiet(t)).toBe(0);
      expect(t.text).toContain("Lunafold is set up here");
      expect(t.text).not.toContain("Full moon");
      t.text = text;
    }));

  it("cut before its key was kept: the hub gives new tokens without a question, and the old ones end", () =>
    saved("goes-on-new-tokens", async (t) => {
      await t.cut("at the code");
      const before = t.liveToken("laptop");
      record(t, (s) => delete s.done.keychain);
      expect(await quiet(t)).toBe(0);
      expect(t.liveToken("laptop")).not.toBe(before);
      expect(t.deployment()?.bootstraps).toHaveLength(2);
      whole(t);
    }));

  const other = (t: Terminal) => {
    const hub = t.deployment();
    if (hub !== undefined) hub.list = new Set(["dev_of_another"]);
  };

  it("another computer was quicker and is in the first list: he reads who it is, and only the run after that joins", () =>
    saved("another-was-quicker", async (t) => {
      await t.cut("at the code");
      other(t);
      const hub = t.deployment();
      expect(await quiet(t)).toBe(1);
      expect(t.text.replace(/\s+/g, " ")).toContain("Another computer began here: MacBook Air. Fix: is it yours? Then run npx lunafold again.");
      expect([hub?.list?.size, t.codesShown, t.loaded.size]).toEqual([1, 1, 0]);
      expect(await quiet(t)).toBe(0);
      expect(t.text.replace(/\s+/g, " ")).toContain("Another computer began here: MacBook Air. If it is not yours, somebody is in your Cloudflare account: change its password.");
      expect([hub?.list?.size, t.codesShown, hub?.list?.has("dev_of_another")]).toEqual([2, 1, true]);
      expect([t.cf.workers.size, t.cf.deployCalls.length]).toEqual([1, 1]);
    }));

  it("another one was quicker while the code stood here: a stop that says that this code is good for nothing", () =>
    saved("another-in-between", async (t) => {
      t.onCode = () => other(t);
      expect(await t.run()).toBe(1);
      expect(t.text.replace(/\s+/g, " ")).toContain("The code that you just saved counts for nothing: throw it away.");
      expect([t.codesShown, t.deployment()?.list?.size, t.loaded.size]).toEqual([1, 1, 0]);
    }));
});

describe("a computer that is set up", () => {
  it("the same version: one line, no page of Cloudflare, no call to the account", () =>
    saved("set-up", async (t) => {
      await t.run();
      const calls = [t.cf.logins, t.cf.calls.length, t.cf.deployCalls.length, t.launchdBootstraps, t.npmRuns.length, t.downloaded.length];
      expect(await quiet(t)).toBe(0);
      expect([t.cf.logins, t.cf.calls.length, t.cf.deployCalls.length, t.launchdBootstraps, t.npmRuns.length, t.downloaded.length]).toEqual(calls);
      whole(t);
    }));

  it.each<[string, (t: Terminal) => void]>([
    ["the program is gone", (t) => t.fs.files.delete(BIN)],
    ["the program is another one", (t) => t.fs.writeSync(BIN, "not ours", 0o755)],
    ["Claude's part is gone", (t) => void [...t.fs.files.keys()].filter((f) => f.startsWith(ACP_DIR)).forEach((f) => t.fs.files.delete(f))],
    ["config.json is gone", (t) => t.fs.files.delete(CONFIG)],
    ["the background program is off", (t) => t.loaded.clear()],
    ["`lunafold daemon stop` stopped it", (t) => void (t.daemonStopped = true)],
    ["the line in the profile is gone", (t) => t.fs.writeSync(`${HOME}/.zprofile`, "")],
  ])("%s: it is put right without a word, and nothing else is touched", async (_name, damage) => {
    await saved("set-up", async (t) => {
      await t.run();
      const logins = t.cf.logins;
      const hooks = t.hooksInstalled;
      damage(t);
      expect(await quiet(t)).toBe(0);
      expect([t.cf.logins, t.cf.deployCalls.length]).toEqual([logins, 1]);
      expect(t.hooksInstalled).toBe(hooks + 1);
      whole(t);
    });
  });

  it("a newer package: the hub and this computer, in one step, from which version to which", () =>
    saved("update", async (t) => {
      await t.run();
      const starts = t.launchdBootstraps;
      t.publish("0.5.0");
      expect(await quiet(t)).toBe(0);
      expect([t.cf.deployCalls.length, t.cf.deployCalls.at(-1)?.upgrade, t.launchdBootstraps]).toEqual([2, true, starts + 1]);
      expect(t.state()).toMatchObject({ router: { deployedVersion: "0.5.0" }, binary: { version: "0.5.0" } });
      whole(t);
    }));

  it("an update that is cut at Cloudflare's page goes on as an update", () =>
    saved("update-goes-on", async (t) => {
      await t.run();
      t.publish("0.5.0");
      t.cf.loginEnds = ["waits"];
      await t.cut(/^Waiting for Allow/);
      expect(await quiet(t)).toBe(0);
      expect(t.cf.deployCalls).toHaveLength(2);
      whole(t);
    }));

  it("an older package changes nothing", () =>
    saved("older-package", async (t) => {
      await t.run();
      const files = () => [...t.fs.files].map(([path, f]) => [path, Buffer.from(f.data).toString("base64")]);
      const before = files();
      t.publish("0.3.0");
      const published = files().filter(([path]) => path?.startsWith(`${HOME}/`));
      expect(await quiet(t)).toBe(1);
      expect(files().filter(([path]) => path?.startsWith(`${HOME}/`))).toEqual(published);
      expect(published).toEqual(before.filter(([path]) => path?.startsWith(`${HOME}/`)));
    }));

  it("an older version for testers names the page that has the next one, and a build from source its own folder: npm has neither", async () => {
    const w = new World();
    await w.init();
    for (const [args, fix] of [
      [[], "put in the newest version from https://github.com/hazemdawahi/lunafold/releases, then run `npx lunafold init`"],
      [["--recover"], "put in the newest version from https://github.com/hazemdawahi/lunafold/releases, then run `npx lunafold --recover`"],
      [["--dev", "/repo"], "get the newest code in that folder: `git pull`, then `node setup/scripts/from-source.mjs`. Then run the same command again."],
    ] as const) {
      w.publish("1.2.3-rc.1");
      await expect(w.init([...args])).rejects.toMatchObject({ code: "package_older", hint: fix });
    }
  });

  it("an older package than the hub alone, which another computer updated: the same", async () => {
    await saved("older-than-the-hub", async (t) => {
      await t.run();
      t.router.reportedVersion = "0.6.0";
      expect(await quiet(t)).toBe(1);
    });
  });

  it("it was removed on another computer: the same command joins it again by a yes, and its files stay", () =>
    saved("hub-refuses", async (t) => {
      await t.run();
      t.fs.writeSync(`${HOME}/dev/app/a.txt`, "mine");
      const hub = t.deployment();
      const device = hub?.devices.find((d) => d.kind === "laptop");
      if (device === undefined) throw new Error("no device");
      device.revoked = true;
      hub?.list?.delete(device.deviceId);
      expect(await quiet(t)).toBe(0);
      expect([t.trustAsks.map((a) => a.call), t.codesShown, t.cf.deployCalls.length, hub?.bootstraps.length]).toEqual([["first", "join"], 1, 1, 1]);
      expect(t.fs.text(`${HOME}/dev/app/a.txt`)).toBe("mine");
      expect(JSON.parse(t.fs.text(CONFIG) ?? "{}")).toMatchObject({ spaces: [{ path: `${HOME}/dev` }] });
    }));

  it("this computer's key is gone: it gets another without a word, for its own key is in the list", () =>
    saved("set-up", async (t) => {
      await t.run();
      const key = t.keychain.get("device-token") ?? "";
      t.keychain.clear();
      const calls = [t.cf.logins, t.trustAsks.length];
      expect(await quiet(t)).toBe(0);
      expect(t.keychain.get("device-token")).not.toBe(key);
      expect([t.cf.logins, t.trustAsks.length]).toEqual(calls);
      whole(t);
    }));

  it("its Keychain is locked: a stop that says where to go, and nothing is made anew or deleted", () =>
    saved("key-locked", async (t) => {
      await t.run();
      const [key, files, logins] = [t.keychain.get("device-token"), t.fs.allText(), t.cf.logins];
      t.wrong = "locked";
      expect(await quiet(t)).toBe(1);
      expect([t.keychain.get("device-token"), t.fs.allText(), t.cf.logins]).toEqual([key, files, logins]);
      expect(t.text).not.toContain("--recover");
    }));

  it("its own key or its list is gone, on the computer that made the hub: it comes in as a new machine, and its files stay", () =>
    saved("list-gone", async (t) => {
      await t.run();
      t.fs.writeSync(`${HOME}/dev/app/a.txt`, "mine");
      const hub = t.deployment();
      const old = hub?.devices.find((d) => d.kind === "laptop")?.deviceId ?? "";
      t.wrong = "key";
      expect(await quiet(t)).toBe(0);
      expect([t.trustAsks.at(-1)?.call, t.codesShown, t.cf.deployCalls.length, hub?.bootstraps.length, hub?.list?.size]).toEqual(["join", 1, 1, 1, 2]);
      const config = JSON.parse(t.fs.text(CONFIG) ?? "{}") as { deviceId: string; spaces: { path: string }[] };
      expect(config.deviceId).not.toBe(old);
      expect([config.spaces.map((s) => s.path), t.fs.text(`${HOME}/dev/app/a.txt`)]).toEqual([[`${HOME}/dev`], "mine"]);
      expect(t.text).not.toContain("--recover");
    }));

  it("the same after an uninstall, which leaves the record: the join comes by itself, and not the command that is running", async () => {
    await saved("list-gone-after-uninstall", async (t) => {
      await t.run();
      t.prompt.on(/^Remove /, true);
      await t.run("uninstall");
      t.wrong = "key";
      expect(await t.run()).toBe(0);
      expect([t.trustAsks.at(-1)?.call, t.cf.workers.size, t.cf.deployCalls.length, t.loaded.size]).toEqual(["join", 1, 1, 1]);
    });
  });

  it("a copy of a computer that goes on beside it: one sentence says so, it joins, and the other one keeps its place", () =>
    saved("copied", async (t) => {
      await t.run();
      const hub = t.deployment();
      const other = hub?.devices.find((d) => d.kind === "laptop");
      const token = other?.token;
      t.keychain.set("device-token", token ?? "");
      t.fs.writeSync(`${HOME}/dev/app/a.txt`, "mine");
      t.wrong = "copied";
      expect(await quiet(t)).toBe(0);
      expect([other?.revoked, other?.token, hub?.list?.has(other?.deviceId ?? "")]).toEqual([false, token, true]);
      const config = JSON.parse(t.fs.text(CONFIG) ?? "{}") as { deviceId: string; spaces: { path: string }[] };
      expect(config.deviceId).not.toBe(other?.deviceId);
      expect([config.spaces.map((s) => s.path), t.fs.text(`${HOME}/dev/app/a.txt`)]).toEqual([[`${HOME}/dev`], "mine"]);
    }));

  it("a copy whose other one was given away is simply that computer: its program, which had stopped, starts again", () =>
    saved("set-up", async (t) => {
      await t.run();
      const starts = t.launchdBootstraps;
      // It runs, and the hub does not see it.
      let seen = false;
      t.online = () => seen;
      const { loaded } = t;
      const add = loaded.add.bind(loaded);
      loaded.add = (label) => ((seen = true), add(label));
      expect(await quiet(t)).toBe(0);
      expect([t.launchdBootstraps, t.trustAsks.length]).toEqual([starts + 1, 1]);
    }));

  it("a hub that answers, and a program that cannot ask it: a stop that names the doctor, no upload and no join", async () => {
    await saved("hub-unasked", async (t) => {
      await t.run();
      const { client } = t.router;
      t.router.client = (url) => ({ ...client.call(t.router, url), status: async () => Promise.reject(new Error("no answer")) });
      const before = t.fs.allText();
      expect(await quiet(t)).toBe(1);
      expect([t.cf.deployCalls.length, t.trustAsks.length, t.fs.allText()]).toEqual([1, 1, before]);
    });
  });

  it("the hub's page has no passkey any more: that is the page's own, and this computer is as it was", () =>
    saved("set-up", async (t) => {
      await t.run();
      const hub = t.deployment();
      if (hub === undefined) throw new Error("no hub");
      hub.passkeys = [];
      expect(await quiet(t)).toBe(0);
      expect([hub.bootstraps.length, t.cf.logins]).toEqual([1, 1]);
    }));

  it("what waits for the person is asked at the end, in a terminal alone", async () => {
    await saved("set-up", async (t) => {
      await t.run();
      expect(t.waited).toBe(0);
      await t.run();
      expect(t.waited).toBe(1);
    });
  });

  it("a hub that does not answer is uploaded again; one that is not in the account any more is a stop", async () => {
    await saved("hub-silent", async (t) => {
      await t.run();
      const { status } = t.router.client(t.hubUrl);
      let silent = true;
      const { client } = t.router;
      t.router.client = (url) => {
        const real = client.call(t.router, url);
        const away = silent && t.cf.deployCalls.length === 1;
        return { ...real, health: async () => !away && real.health(), status: async (token) => (away ? Promise.reject(new Error("fetch failed")) : real.status(token)) };
      };
      expect(status).toBeDefined();
      expect(await quiet(t)).toBe(0);
      expect(t.cf.deployCalls).toHaveLength(2);
      silent = false;
      whole(t);
    });
    await saved("hub-gone", async (t) => {
      await t.run();
      t.cf.workers.clear();
      expect(await quiet(t)).toBe(1);
      expect(t.cf.workers.size).toBe(0);
    });
  });

  it("a hub whose day is used up at Cloudflare is not uploaded again: the run says until when, and changes nothing", () =>
    saved("hub-rests", async (t) => {
      await t.run();
      const { logins } = t.cf;
      t.router.usedUpUntil = midnight(t.t);
      expect(await quiet(t)).toBe(1);
      expect([t.cf.deployCalls.length, t.cf.logins]).toEqual([1, logins]);
      endsWithTheDay(t);
      // The next day the same command has nothing to do.
      const { text } = t;
      t.t = t.router.usedUpUntil;
      expect(await quiet(t)).toBe(0);
      expect(t.text).toContain("Lunafold is set up here");
      t.text = text;
    }));

  it("another folder is a stop, and `--plan` uploads the hub with it", async () => {
    await saved("other-folder", async (t) => {
      await t.run();
      t.fs.mkdirSync(`${HOME}/play`);
      expect(await quiet(t, "--folder", "~/play")).toBe(1);
    });
    await saved("other-plan", async (t) => {
      await t.run();
      expect(await quiet(t, "--plan", "paid")).toBe(0);
      expect((t.worker().config.vars as Record<string, string>).LUNAFOLD_PLAN).toBe("paid");
      expect(JSON.parse(t.fs.text(CONFIG) ?? "{}")).toMatchObject({ plan: "paid" });
    });
  });

  it("an agent that is signed out or gone since: its own sign-in opens, or the line names what is missing", async () => {
    await saved("set-up-agent-signed-out", async (t) => {
      await t.run();
      t.firstLook = look([CLAUDE_OUT]);
      const ran = t.exec.ran.length;
      const answer = t.onExec;
      t.onExec = (r) => (r.args.join(" ") === "auth login" ? {} : answer(r));
      expect(await quiet(t)).toBe(0);
      expect(t.exec.ran.slice(ran).filter((r) => r.cmd.endsWith("/claude"))).toEqual([{ cmd: CLAUDE_OUT.signIn?.program, args: ["auth", "login"], opts: { inherit: true } }]);
      whole(t);
    });
    await saved("set-up-no-agent", async (t) => {
      await t.run();
      t.firstLook = look([]);
      expect(await quiet(t)).toBe(0);
    });
  });

  it("its folder is gone: that is said, and nothing makes an empty one in its place", () =>
    saved("folder-gone", async (t) => {
      await t.run();
      for (const dir of [...t.fs.dirs.keys()]) if (`${dir}/`.startsWith(`${HOME}/dev/`)) t.fs.dirs.delete(dir);
      expect(await quiet(t)).toBe(0);
      expect(await t.fs.stat(`${HOME}/dev`)).toBeNull();
    }));

  it("what cannot be put right is named with its one way out", async () => {
    await saved("hooks-missing-again", async (t) => {
      await t.run();
      t.hooksFailures = 2;
      expect(await quiet(t)).toBe(0);
    });
    await saved("not-seen-again", async (t) => {
      await t.run();
      t.online = () => false;
      expect(await quiet(t)).toBe(0);
    });
  });
});

describe("almost full: the one thing that is missing, and its command", () => {
  it.each<[string, (t: Terminal) => unknown]>([
    // It needed npm for Cloudflare's tool too: npm went after that.
    ["no-npm", async (t) => ((await t.haveTool()).npmOnPath = false)],
    ["part-missing", (t) => (t.npmFails = 9)],
    ["hooks-missing", (t) => (t.hooksFailures = 9)],
    ["not-seen", (t) => (t.online = () => false)],
  ])("%s", async (name, breaks) => {
    await saved(name, async (t) => {
      await breaks(t);
      expect(await quiet(t)).toBe(0);
    });
  });

  it("--plan paid ends with the page for a limit", () =>
    saved("plan-paid", async (t) => {
      expect(await quiet(t, "--plan", "paid")).toBe(0);
    }));
});

describe("--recover", () => {
  /** The same account from a computer that knows nothing of its hub. */
  const newMac = (t: Terminal): void => {
    t.keychain.clear();
    t.loaded.clear();
    const old = t.fs;
    t.fs = new FakeFs();
    t.cf.fs = t.fs;
    t.fs.mkdirSync(`${HOME}/dev/app`);
    t.fs.mkdirSync("/tmp/fake", 0o777);
    for (const [path, file] of old.files) if (path.startsWith("/pkg/")) t.fs.files.set(path, file);
    for (const [path, mode] of old.dirs) if (path.startsWith("/pkg")) t.fs.dirs.set(path, mode);
  };

  const list = (t: Terminal) => [...(t.deployment()?.list ?? [])];

  it("asks once whether he has another way, and then makes a new list and a new code", () =>
    saved("recover", async (t) => {
      await t.run();
      const [before] = list(t);
      newMac(t);
      expect(await t.run("init", "--recover")).toBe(0);
      expect(t.prompt.asked).toEqual(["I have neither. Go on?"]);
      expect([list(t).length, t.codesShown]).toEqual([1, 2]);
      expect(before).toBeDefined();
      expect(t.deployment()?.bootstraps).toEqual([expect.anything(), { laptop: expect.anything(), recover: true, passkeys: "delete" }]);
      whole(t);
    }));

  it("without a yes, or with Enter alone, the hub, its tokens and the list stay as they are", () =>
    saved("recover-no", async (t) => {
      await t.run();
      const [before, token] = [structuredClone(t.deployment()?.list), t.liveToken("laptop")];
      t.prompt.on(/^I have neither/, false);
      expect(await t.run("init", "--recover")).toBe(1);
      expect([t.deployment()?.list, t.liveToken("laptop"), t.deployment()?.bootstraps.length, t.cf.logins]).toEqual([before, token, 1, 1]);
    }));

  it("cut in the call that takes the hub back: the next run finds its own hub with a list, and comes in as a computer that joins", () =>
    saved("recover-cut-in-the-call", async (t) => {
      await t.run();
      record(t, (s) => (delete s.done.trust, delete s.done.keychain));
      expect(await t.run()).toBe(0);
      expect(t.text).not.toContain("older Lunafold");
      expect(t.text.replace(/\s+/g, " ")).toContain("This Mac joins it.");
      expect(t.state().done).toMatchObject({ trust: expect.any(Number), launchd: expect.any(Number) });
    }));

  it("cut at its new code: the next run goes on without the word and without the question, and ends with one new list", () =>
    saved("recover-cut", async (t) => {
      await t.run();
      await t.cut("at the code", "init", "--recover");
      const asked = t.prompt.asked.length;
      expect(await t.run()).toBe(0);
      expect(t.prompt.asked).toHaveLength(asked);
      expect([list(t).length, t.trustAsks.at(-1)?.call, t.state().listAnew]).toEqual([1, "new", undefined]);
      whole(t);
      // And it is over: the next run is an ordinary one.
      const { text } = t;
      const calls = t.trustAsks.length;
      expect(await quiet(t)).toBe(0);
      expect(t.trustAsks).toHaveLength(calls);
      t.text = text;
    }));
});

describe("a workspace from before the lists of machines", () => {
  /** What an older version left: a passkey in the record, and no list. */
  async function older(t: Terminal, change: (s: Record<string, any>) => void): Promise<void> {
    await t.run();
    delete t.deployment()?.list;
    record(t, (s) => {
      delete s.done.trust;
      change(s);
    });
    t.publish("0.5.0");
  }

  it.each<[string, (s: Record<string, any>) => void]>([
    ["that this computer made", (s) => (s.done.passkey = 1)],
    ["that this computer made, and where nobody made a passkey yet", () => {}],
    ["that this computer joined", (s) => (s.joined = { plan: "free", place: "dev" })],
  ])("%s: one clear sentence, and nothing changes, on this disk or in the account", (_, change) =>
    saved("older-workspace", async (t) => {
      await older(t, change);
      const [files, account, tokens] = [t.fs.allText(), t.cf.holds(), t.liveToken("laptop")];
      for (const args of [["init"], ["init", "--recover"], ["init", "--new"]]) {
        expect(await t.run(...args)).toBe(1);
        expect(t.text.replace(/\s+/g, " ")).toContain("is from an older Lunafold and cannot be taken over. Your files stay where they are.");
      }
      expect([t.fs.allText(), t.cf.holds(), t.liveToken("laptop"), t.cf.logins, t.prompt.asked]).toEqual([files, account, tokens, 1, []]);
      expect(await t.run()).toBe(1);
    }));

  it.each<[string, (s: Record<string, any>) => void]>([
    ["made", (s) => (s.done.passkey = 1)],
    ["joined", (s) => (s.joined = { plan: "free", place: "dev" })],
  ])("the way that it names works, where this computer %s it: uninstall, then a new one with the same folder, and the old hub stays", async (how, change) => {
    await saved(`older-workspace-new-${how}`, async (t) => {
      await older(t, change);
      t.fs.writeSync(`${HOME}/dev/app/a.txt`, "mine");
      t.prompt.on(/^Remove /, true);
      expect(await t.run("uninstall")).toBe(0);
      expect(await t.run("init", "--new")).toBe(0);
      expect([t.cf.workers.size, t.codesShown, t.fs.text(`${HOME}/dev/app/a.txt`)]).toEqual([2, 2, "mine"]);
      whole(t);
      t.text = t.text.replace(/lunafold-[a-z0-9]{6}\b/g, "lunafold-k3x9a2");
    });
  });
});
