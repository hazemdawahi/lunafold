// A run on a computer that has met setup before: one that was cut and goes on, one that is set up, an update, a hub that
// went away, `--recover`, and the installs of versions before this one. The texts are in ./texts (stops.test.ts checks them).
import { describe, expect, it } from "vitest";
import { FakeFs } from "../helpers/fake-fs.ts";
import { endsWithTheDay, midnight, saved, type Terminal } from "../helpers/saved.ts";
import { CLAUDE_OUT, look } from "../helpers/sam.ts";
import { ACP_DIR, freshFlyAnswers, HOME, type World } from "../helpers/world.ts";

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
  const passkey = t.deployment()?.passkeys ?? [];
  expect(passkey.length).toBeGreaterThan(0);
  expect(t.fs.text(BIN)).toBe(`binary ${t.version} darwin/arm64`);
  expect(t.fs.text(`${ACP_DIR}/package.json`)).not.toBeNull();
  expect(JSON.parse(t.fs.text(CONFIG) ?? "{}")).toMatchObject({ routerUrl: t.hubUrl });
  expect(t.keychain.get("device-token")).toBe(t.liveToken("laptop"));
  expect([t.loaded.size, t.hooksInstalled > 0]).toEqual([1, true]);
  expect(t.fs.text(`${HOME}/.zprofile`)).toContain(".lunafold/bin");
  expect(t.state().done).toMatchObject({ passkey: expect.any(Number), launchd: expect.any(Number) });
  expect([...t.cf.live]).toEqual([]);
}

describe("a run that was cut goes on", () => {
  // Nobody is told to sign up at Cloudflare once this computer knows the account. All else is as in a first run.
  const CUTS: [string, string, RegExp, ((t: Terminal) => void)?][] = [
    ["in the first seconds", "goes-on", /^Getting Lunafold/],
    ["while Cloudflare's page is open", "goes-on", /^Waiting for Allow/, (t) => (t.cf.loginEnds = ["waits"])],
    ["while the hub is made", "goes-on-in-the-account", /^Making your hub/],
    ["at the dashboard", "goes-on-in-the-account", /^Waiting for you in the browser/, (t) => (t.router.onSetupCode = () => undefined)],
  ];
  it.each(CUTS)("%s: the next run asks nothing, also from another folder, and ends as a first one does", async (_name, text, at, before) => {
    await saved(text, async (t) => {
      const { onSetupCode } = t.router;
      before?.(t);
      await t.cut(at);
      t.router.onSetupCode = onSetupCode;
      t.cwd = HOME;
      expect(await quiet(t)).toBe(0);
      whole(t);
      // One hub and one storage, whatever the first run got to, and one setup in the account's passkeys.
      expect([t.cf.workers.size, t.cf.buckets.size, t.deployment()?.passkeys.length]).toEqual([1, 1, 1]);
      // Drawn names differ from cut to cut.
      t.text = t.text.replace(/lunafold-[a-z0-9]{6}\b/g, "lunafold-k3x9a2");
    });
  });

  it("the phone was connected after the stop: it is kept and named, and no page of Cloudflare opens", () =>
    saved("goes-on-connected", async (t) => {
      const { onSetupCode } = t.router;
      t.router.onSetupCode = () => undefined;
      await t.cut(/^Waiting for you in the browser/);
      const hub = t.deployment();
      if (hub === undefined) throw new Error("no hub");
      onSetupCode(hub, "");
      const [passkey] = hub.passkeys;
      const calls = [t.cf.logins, t.cf.calls.length, t.cf.deployCalls.length];
      t.t += 3_600_000;
      expect(await quiet(t)).toBe(0);
      expect([t.cf.logins, t.cf.calls.length, t.cf.deployCalls.length]).toEqual(calls);
      expect(hub.passkeys).toEqual([passkey]);
      whole(t);
    }));

  it("cut after the phone: the same", () =>
    saved("goes-on-after-the-phone", async (t) => {
      await t.cut(/^Waiting for your hub to see/);
      record(t, (s) => delete s.done.launchd);
      t.loaded.clear();
      const logins = t.cf.logins;
      expect(await quiet(t)).toBe(0);
      expect(t.cf.logins).toBe(logins);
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

  it("a hub that nobody has a passkey of gets new tokens without a question, and the old ones end", () =>
    saved("goes-on-new-tokens", async (t) => {
      const { onSetupCode } = t.router;
      t.router.onSetupCode = () => undefined;
      await t.cut(/^Waiting for you in the browser/);
      const before = t.liveToken("laptop");
      t.router.onSetupCode = onSetupCode;
      expect(await quiet(t)).toBe(0);
      expect(t.liveToken("laptop")).not.toBe(before);
      expect(t.deployment()?.bootstraps).toHaveLength(2);
      whole(t);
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

  it("an older package than the hub alone, which another computer updated: the same", async () => {
    await saved("older-than-the-hub", async (t) => {
      await t.run();
      t.router.reportedVersion = "0.6.0";
      expect(await quiet(t)).toBe(1);
    });
  });

  it("the hub refuses this computer", () =>
    saved("hub-refuses", async (t) => {
      await t.run();
      const device = t.deployment()?.devices.find((d) => d.kind === "laptop");
      if (device === undefined) throw new Error("no device");
      device.revoked = true;
      const logins = t.cf.logins;
      expect(await quiet(t)).toBe(1);
      expect(t.cf.logins).toBe(logins);
    }));

  it("this computer's key is gone, or its Keychain is locked", () =>
    saved("key-gone", async (t) => {
      await t.run();
      const key = t.keychain.get("device-token") ?? "";
      t.keychain.clear();
      const logins = t.cf.logins;
      expect(await quiet(t)).toBe(1);
      expect(t.cf.logins).toBe(logins);
      // The way on works also without it.
      const { text } = t;
      expect(await t.run("init", "--recover")).toBe(0);
      expect(t.keychain.get("device-token")).not.toBe(key);
      t.text = text;
    }));

  it("the passkey that was recorded is gone: only the owner's word takes the hub back", () =>
    saved("passkeys-gone", async (t) => {
      await t.run();
      const hub = t.deployment();
      if (hub === undefined) throw new Error("no hub");
      hub.passkeys = [];
      expect(await quiet(t)).toBe(1);
      expect([hub.bootstraps.length, t.cf.logins]).toEqual([1, 1]);
    }));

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

  const passkeyIds = (t: Terminal) => t.deployment()?.passkeys.map((p) => p.passkeyId);

  it("asks nothing: every passkey goes with it, and one link connects the owner again", () =>
    saved("recover", async (t) => {
      await t.run();
      const before = passkeyIds(t);
      newMac(t);
      expect(await quiet(t, "--recover")).toBe(0);
      expect(passkeyIds(t)).toHaveLength(1);
      expect(passkeyIds(t)).not.toEqual(before);
      expect(t.deployment()?.bootstraps).toEqual([expect.anything(), { laptop: expect.anything(), recover: true, passkeys: "delete" }]);
      whole(t);
    }));

  it("cut at its code: no passkey is left, and the next run goes on without the word", () =>
    saved("recover-cut", async (t) => {
      await t.run();
      const { onSetupCode } = t.router;
      t.router.onSetupCode = () => undefined;
      await t.cut(/^Waiting for you in the browser/, "init", "--recover");
      expect(passkeyIds(t)).toEqual([]);
      t.router.onSetupCode = onSetupCode;
      expect(await quiet(t)).toBe(0);
      expect(passkeyIds(t)).toHaveLength(1);
      whole(t);
    }));
});

describe("an install from before this version", () => {
  const OLD = "0.1.3";
  /** What each kind was set up with then. */
  const KINDS: Record<string, { args: string[]; before?: (t: Terminal) => void }> = {
    "without a server": { args: [] },
    "with a server over SSH": { args: ["--own-host", "box"] },
    "with a server by a pasted line": { args: ["--own-one-liner"] },
    "with a Fly server": { args: [], before: (t) => freshFlyAnswers(t) },
  };

  /** Set up by version 0.1.3: its hub is named `lunafold` and does not tell of passkeys, its program cannot ask the hub. */
  async function install(t: Terminal, { args, before }: { args: string[]; before?: (t: Terminal) => void }): Promise<void> {
    t.publish(OLD);
    before?.(t);
    expect(await t.run("init", "--worker-name", "lunafold", ...args)).toBe(0);
    record(t, (s) => {
      delete s.router.madeOn;
      delete s.adapterVersionsInUse;
      s.passkeyLinkShownAt = s.done.passkey;
    });
    const vars = t.worker("lunafold").config.vars as Record<string, string>;
    delete vars.LUNAFOLD_MADE_ON;
    delete vars.LUNAFOLD_WORKSPACE;
    Object.defineProperty(t.router, "tellsPasskeys", { get: () => t.worker("lunafold").bundle?.endsWith(OLD) !== true });
    const io = t.io.bind(t);
    t.io = () => {
      const now = io();
      const hub = async (bin: string) => (t.fs.text(bin)?.startsWith(`binary ${OLD}`) ? null : now.look.hub(bin));
      return { ...now, look: { ...now.look, hub } };
    };
    t.publish("0.4.0");
  }

  it.each(Object.entries(KINDS))("%s: it is updated under its own name, then put right, then taken off", async (name, kind) => {
    await saved(`from-before-${name.replaceAll(" ", "-").toLowerCase()}`, async (t) => {
      await install(t, kind);
      const asked = t.prompt.asked.length;
      const { passkeys, bootstraps } = structuredClone({ passkeys: t.deployment()?.passkeys, bootstraps: t.deployment()?.bootstraps.length });
      expect(await t.run()).toBe(0);
      const update = t.text;
      // Its passkeys and tokens stay: nothing is taken back.
      expect([t.deployment()?.passkeys, t.deployment()?.bootstraps.length]).toEqual([passkeys, bootstraps]);
      expect([...t.cf.workers.keys()]).toEqual(["lunafold"]);
      expect(t.worker().bundle).toContain("0.4.0");
      whole(t);

      // The same version again, and a program that is gone.
      const logins = t.cf.logins;
      t.fs.files.delete(BIN);
      expect(await t.run()).toBe(0);
      expect(t.cf.logins).toBe(logins);
      whole(t);
      // A Fly server and a pasted line need the person, as before.
      expect(t.prompt.asked.slice(asked).filter((q) => !/^Press Enter after|^Fly organization token$/.test(q))).toEqual([]);

      const repair = t.text;
      t.prompt.on(/^Remove /, true);
      expect(await t.run("uninstall")).toBe(0);
      expect([t.loaded.size, t.fs.files.has(BIN), t.hooksUninstalled, t.fs.text(`${HOME}/.zprofile`)]).toEqual([0, false, 1, null]);
      t.text = `${update}${repair}${t.text}`;
    });
  });

  it("cut at its passkey, with its program running: the hub is updated, then a phone connects; the folder stays", () =>
    saved("from-before-cut", async (t) => {
      await install(t, { args: [] });
      const hub = t.deployment();
      if (hub === undefined) throw new Error("no hub");
      hub.passkeys = [];
      record(t, (s) => delete s.done.passkey);
      expect(await quiet(t)).toBe(0);
      expect(t.text).not.toContain("Press f");
      expect([...t.cf.workers.keys()]).toEqual(["lunafold"]);
      whole(t);
    }));

  it("cut there, and the phone was connected since: it is updated and keeps that passkey", () =>
    saved("from-before-cut-connected", async (t) => {
      await install(t, { args: [] });
      const [passkey] = t.deployment()?.passkeys ?? [];
      record(t, (s) => delete s.done.passkey);
      expect(await quiet(t)).toBe(0);
      expect(t.deployment()?.passkeys).toEqual([passkey]);
      whole(t);
    }));
});
