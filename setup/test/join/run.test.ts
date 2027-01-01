// `npx lunafold join` from its command line to its last line (trust.md §15, config.md §7).
import { afterEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { BIN, LinuxPc, UNIT } from "../helpers/linux-pc.ts";
import { HOME } from "../helpers/world.ts";
import { laptopConfigValidator } from "../helpers/schema.ts";
import { ApiError } from "../../src/errors.ts";
import { HOST, JoinWorld, LINE, MADE_AT, TODAY } from "./world.ts";

const DEV = `${HOME}/dev`;
/** What stands at the end of the screen. */
const last = (w: JoinWorld, words: string): string => w.said.trim().slice(-words.length);
/** `npx lunafold uninstall`. */
async function takeOff(w: JoinWorld): Promise<void> {
  w.prompt.on(/^Remove /, true);
  await w.uninstall();
}

describe("a new computer", () => {
  for (const [way, argv] of [
    ["by the workspace's name", ["my-workspace"]],
    ["without a name", []],
  ] as const) {
    it(`joins ${way}, without a question`, async () => {
      const w = new JoinWorld();
      expect(await w.join([...argv])).toBe(0);
      expect(w.prompt.asked).toEqual([]);
      const [computer, ...others] = w.hub1.joined();
      expect(others).toEqual([]);
      expect(computer).toMatchObject({ name: "MacBook-Air", hello: true });
      expect(w.keychain.get("device-token")).toBe(computer?.token);
      expect(w.hub1.yeses).toBe(1);
      const config = w.config();
      expect(laptopConfigValidator()(config)).toBe(true);
      expect(config).toMatchObject({ routerUrl: `https://${HOST}`, deviceId: computer?.id, deviceName: "MacBook-Air", plan: "free", spaces: [{ path: DEV, name: "my-workspace" }] });
      expect(w.fs.isDir(DEV)).toBe(true);
      expect([w.hooksInstalled, w.launchdBootstraps, w.loaded.size]).toEqual([1, 1, 1]);
      expect(w.fs.text(`${HOME}/.zprofile`)).toContain(".lunafold/bin");
      expect(w.said).toContain("Full moon: this computer is in my-workspace.");
      expect(w.said).toContain("Next: `cd ~/dev` and go on where you stopped.");
      const record = w.state() as { joined?: unknown; cloudflare?: unknown };
      expect(record.joined).toEqual({ plan: "free", place: "dev" });
      expect(record.cloudflare).toBeUndefined();
      expect(w.cf.live.size).toBe(0);
      w.noSecrets();
      w.screen.check();
    });
  }

  it("takes no line with a code, also one of a page: nothing is asked, and the code is not said again", async () => {
    const w = new JoinWorld();
    expect(await w.join([LINE])).toBe(2);
    expect(w.said).toContain("A line with a code adds no computer any more. Run this alone: npx lunafold");
    expect(w.text).not.toContain("4XWP");
    expect([w.outs, w.hub1.asked, w.cf.logins]).toEqual([[], [], 0]);
  });

  it("writes nothing before the yes but the record of the run, Cloudflare's tool and the program that asks", async () => {
    const w = new JoinWorld();
    const before = new Set(w.fs.files.keys());
    let seen: string[] = [];
    const trustJoin = w.hub1.trustJoin.bind(w.hub1);
    w.hub1.trustJoin = (asks) => {
      seen = [...w.fs.files.keys()].filter((f) => !before.has(f));
      expect([w.fs.isDir(DEV), w.keychain.size, w.hub1.joined()]).toEqual([false, 0, []]);
      return trustJoin(asks);
    };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(seen.filter((f) => !/\/(setup-state\.json|setup\.lock)$|lunafold-cf-|\/\.lunafold\/(tools\/wrangler|bin)\//.test(f))).toEqual([]);
    expect(w.downloaded).toHaveLength(1);
  });

  it("takes the hub's clock for the proof", async () => {
    const w = new JoinWorld();
    w.hub1.ahead = 5 * 3600_000;
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.hub1.asked).toHaveLength(1);
  });

  it("makes one new proof when another computer's took the place of its own", async () => {
    const w = new JoinWorld();
    const trustJoin = w.hub1.trustJoin.bind(w.hub1);
    w.hub1.trustJoin = (asks) => {
      const worker = w.cf.workers.get("lunafold-k3x9a2");
      if (w.cf.putSecretsCalls.length === 1 && worker !== undefined) worker.secrets.LUNAFOLD_JOIN_SHA256 = "of another computer";
      return trustJoin(asks);
    };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.cf.putSecretsCalls).toHaveLength(2);
    expect(new Set(w.hub1.asked.map((a) => a.accountProof)).size).toBe(2);
    expect(w.hub1.yeses).toBe(1);
  });

  it("asks with a name that has no spaces", async () => {
    const w = new JoinWorld();
    w.hostname = "Sam's new Mac.local";
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.hub1.joined().map((c) => c.name)).toEqual(["Sam-s-new-Mac"]);
  });

  it("a Linux computer joins the same way, and its own system starts the program", async () => {
    const w = new JoinWorld();
    const pc = new LinuxPc(w);
    w.fs.files.delete(BIN);
    w.hostname = "thinkpad";
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.hub1.asked).toMatchObject([{ name: "thinkpad", os: "linux", arch: "amd64" }]);
    expect(w.config()).toMatchObject({ deviceId: w.hub1.joined()[0]?.id, spaces: [{ path: DEV }] });
    expect([pc.runs, w.fs.files.has(UNIT)]).toEqual([true, true]);
    expect(w.said).toContain("Full moon: this computer is in my-workspace.");
    expect(w.said).not.toMatch(/\bMac\b|Keychain/);
  });

  it("gets a name of its own, and a removed one comes back as a new device", async () => {
    const w = new JoinWorld();
    w.hostname = "MacBook-Pro.local";
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().deviceName).toBe("MacBook-Pro 2");
    const [old] = w.hub1.joined();
    if (old !== undefined) old.revoked = true;
    w.fs.writeSync(`${DEV}/shop/a.txt`, "mine");
    expect(await w.join([])).toBe(0);
    expect(w.said).toContain("This computer was signed out of my-workspace. It joins again.");
    expect(w.hub1.joined().map((c) => c.name)).toEqual(["MacBook-Pro 2"]);
    expect(w.hub1.joined()[0]?.id).not.toBe(old?.id);
    expect(w.config()).toMatchObject({ deviceId: w.hub1.joined()[0]?.id, spaces: [{ path: DEV }] });
    expect(w.fs.text(`${DEV}/shop/a.txt`)).toBe("mine");
  });

  it("whose key cannot be read is not in the workspace twice: over SSH a Mac's Keychain is locked", async () => {
    const w = new JoinWorld();
    expect(await w.join(["my-workspace"])).toBe(0);
    const [files, asked] = [w.fs.allText(), w.hub1.asked.length];
    w.wrong = "locked";
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain("Fix: open Keychain Access and unlock the keychain `login`. Did you get a new password for your Mac? Unlock it with the old one. Then run the same command again.");
    w.env = { ...w.env, SSH_CONNECTION: "192.0.2.1 50000 192.0.2.2 22" };
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain("The key of this Mac for your hub cannot be read.");
    expect(w.said).toContain("Fix: run the same command again in a terminal window on this computer itself.");
    expect(w.said).not.toContain("uninstall");
    expect(w.said).toContain("Nothing was changed.");
    expect(w.hub1.asked).toHaveLength(asked);
    expect(w.fs.allText()).toBe(files);
  });
});

describe("the last lines", () => {
  const MB20 = { name: "dev", totalBytes: 2e7 };
  const ending = async (takes: number) => {
    const w = new JoinWorld().put("dev");
    w.hub1.space = MB20;
    w.hub1.helloTakes = takes;
    expect(await w.join(["dev"])).toBe(0);
    w.screen.check();
    return w;
  };

  it.each([0, 10_000])("say Full moon once the hub sees this computer, %i ms after its program was started", async (takes) => {
    const w = await ending(takes);
    expect(w.said).toContain("Full moon: this computer is in dev. ~/dev is still downloading (20 MB). It goes on by itself. Your other computers can run commands here. In a new terminal window: `lunafold status` Next: `cd ~/dev` and go on where you stopped.");
    expect(w.said).not.toContain("Almost done");
  });

  const UNSEEN = "Almost done: your hub does not see this Mac yet. Next: run `~/.lunafold/bin/lunafold doctor`. It says what is wrong.";

  it("say what is wrong when it never does, and not that something comes; so does the same command later, until the hub sees it", async () => {
    const w = await ending(Number.POSITIVE_INFINITY);
    expect(last(w, UNSEEN)).toBe(UNSEEN);
    expect(w.said).not.toMatch(/Full moon|still downloading/);
    const [here] = w.hub1.joined();
    for (const argv of [["dev"], []]) {
      const files = w.fs.allText();
      expect(await w.join(argv)).toBe(0);
      expect(w.said).toContain("✓ This computer is in dev already. ○ ◕ Almost done: ");
      expect(last(w, UNSEEN)).toBe(UNSEEN);
      expect(w.said).not.toContain("Nothing to do");
      expect(w.fs.allText()).toBe(files);
      w.screen.check();
    }
    // Its program only lost the connection: it is back while the run looks.
    Object.assign(here!, { helloAt: w.t + DEFAULTS.setupHelloWaitMs / 2 });
    expect(await w.join(["dev"])).toBe(0);
    const IN = "This computer is in dev already. Nothing to do.";
    expect(last(w, IN)).toBe(IN);
  });
});

describe("a day that is used up", () => {
  it("before the hub sees this computer: the last lines name the time, and so does the same command on that day", async () => {
    const w = new JoinWorld();
    let until = 0;
    w.hub1.before = () => {
      if (until === 0 && w.loaded.size > 0) until = TODAY + 4 * 3_600_000;
      if (w.t < until) throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, until - w.t, { quota: "doRequestsPerDay", resetAt: until });
    };
    const RESTS = "Almost done: your hub rests: Cloudflare's limit for today is reached. Next: wait until 00:00 tomorrow. It goes on by itself then.";
    for (const argv of [["my-workspace"], [HOST], ["my-workspace"], []]) {
      const before = w.t;
      expect(await w.join(argv)).toBe(0);
      expect(last(w, RESTS)).toBe(RESTS);
      expect(w.said).not.toMatch(/doctor|does not answer|Nothing to do/);
      expect(w.t - before).toBeLessThan(DEFAULTS.joinRequestTtlMs / 2);
      w.screen.check();
    }
    expect(w.said).toContain("This computer is in my-workspace already. ");
    w.t = until;
    expect(await w.join([])).toBe(0);
    expect(w.said).toContain("This computer is in my-workspace already. Nothing to do.");
  });

  it("in already, and typed with --dev: the line that puts a newer build in, and not that there is nothing to do", async () => {
    const w = new JoinWorld();
    expect(await w.join(["my-workspace", "--dev", "/repo"])).toBe(0);
    expect(await w.join(["--dev", "/repo"])).toBe(0);
    expect(w.said).toContain('This computer is in my-workspace already. To put the program of this folder in: `node setup/dist/cli.js init --dev "$PWD"`');
    expect(w.said).not.toContain("Nothing to do");
  });

  const ends = (w: JoinWorld, at: string) => {
    let until = 0;
    w.hub1.before = (call) => {
      if (until === 0 && call === at) until = TODAY + 4 * 3_600_000;
      if (w.t < until) throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, until - w.t, { quota: "doRequestsPerDay", resetAt: until });
    };
    return () => (w.t = until);
  };

  it("when the run looks for the hub ends it at once, and the next day the same command comes through", async () => {
    const w = new JoinWorld();
    const nextDay = ends(w, "GET /v1/health");
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.t - TODAY).toBeLessThan(DEFAULTS.joinRequestTtlMs / 2);
    expect(w.said).toContain("Your hub rests: Cloudflare's limit for today is reached. Fix: after 00:00 tomorrow, run the same command again.");
    expect(w.said.match(/Your hub rests/g)).toHaveLength(1);
    expect([w.keychain.size, w.fs.isDir(DEV)]).toEqual([0, false]);
    w.screen.check();
    nextDay();
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain("Full moon: this computer is in my-workspace.");
    expect(w.hub1.joined()).toHaveLength(1);
  });

  it("is no spending limit: that one has no time, and the way on that it names comes through once the limit is raised", async () => {
    const w = new JoinWorld();
    w.hub1.before = (call) => {
      if (call === "GET /v1/health") throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, undefined, { quota: "spendingCap" });
    };
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain("The spending limit that you set at Cloudflare is reached. Fix: raise it there, then run the same command again. It goes on from here.");
    w.screen.check();
    w.hub1.before = () => undefined;
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain("Full moon: this computer is in my-workspace.");
  });
});

describe("a hub from an older Lunafold", () => {
  const OLD = "lunafold-old123";
  const begin = (alone: boolean): JoinWorld => {
    const w = new JoinWorld();
    if (alone) w.cf.workers.clear();
    w.cf.putOlder(OLD, MADE_AT);
    return w;
  };
  const SAYS = `Your Cloudflare account has a hub from an older Lunafold, which this version cannot use: https://${OLD}.owner.workers.dev, made on Dec 12.`;

  it.each([[[]], [["my-workspace"]], [[OLD]], [[`${OLD}.owner.workers.dev`]]])("alone in the account: %j says so before anything is written there", async (argv) => {
    const w = begin(true);
    const before = w.cf.holds();
    expect(await w.join(argv)).toBe(1);
    expect(w.said).toContain(SAYS);
    expect(w.said).toContain("npx lunafold init --new");
    expect([w.cf.holds(), w.hub1.yeses, w.fs.text(BIN)]).toEqual([before, 0, null]);
  });

  it("beside one of today: this computer joins that one, and the older one stays as it is", async () => {
    for (const run of [(w: JoinWorld) => w.join([]), (w: JoinWorld) => w.init()]) {
      const w = begin(false);
      const before = structuredClone(w.cf.workers.get(OLD));
      await run(w);
      expect([w.hub1.joined().length, w.cf.workers.get(OLD)]).toEqual([1, before]);
    }
    const named = begin(false);
    expect(await named.join([`${OLD}.owner.workers.dev`])).toBe(1);
    expect(named.said).toContain(SAYS);
    expect(named.said).toContain("Fix: add this computer to my-workspace: `npx lunafold join my-workspace` The old hub");
    expect(named.said).not.toContain("init --new");
    expect(named.hub1.yeses).toBe(0);
  });
});

describe("an upload of another computer that was cut", () => {
  it("is one to wait for at first, and six minutes later there is no hub; a hub that fits is taken all the same", async () => {
    const w = new JoinWorld();
    w.cf.workers.clear();
    w.cf.put("lunafold-aaaaaa", {}, { deploys: 0, createdAt: TODAY });
    for (const argv of [[], ["my-workspace"]]) {
      expect(await w.join(argv)).toBe(1);
      expect(w.said).toContain("Another computer may be making a hub in this account right now. Why: lunafold-aaaaaa is there with nothing in it yet. Fix: wait 5 minutes, then run the same command again.");
    }
    w.t += 6 * 60_000;
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("This Cloudflare account has no hub yet.");
    w.put();
    w.cf.put("lunafold-bbbbbb", {}, { deploys: 0, createdAt: w.t });
    expect(await w.join(["my-workspace"])).toBe(0);
  });
});

describe("a no", () => {
  const left = (w: JoinWorld) => [w.keychain.size, w.folders(), w.fs.isDir(`${HOME}/.lunafold/bin`), w.hooksInstalled, w.loaded.size, w.hub1.joined()];
  const NOTHING = [0, [], false, 0, 0, []];

  it.each([
    ["no", "MacBook-Pro said no. Nothing was changed."],
    ["nobody", "Nobody said yes in time, or your cloud account did not pass it on. Nothing was changed. Fix: run npx lunafold again"],
  ] as const)("%s: the program's own words, nothing is left here, and it is asked once", async (answer, words) => {
    const w = new JoinWorld();
    w.hub1.answers = [answer];
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain(words);
    expect(left(w)).toEqual(NOTHING);
    expect(w.hub1.asked).toHaveLength(1);
    // What it loaded for the sign-in has gone too.
    expect(w.toolRuns).toHaveLength(1);
    expect([w.fs.isDir(`${HOME}/.lunafold/tools`), (w.state() as { tool?: string }).tool]).toEqual([false, undefined]);
    expect([w.cf.logouts, w.cf.live.size]).toEqual([1, 0]);
    w.noSecrets();
  });

  it("without a screen for the yes: a stop that says where to go, and nothing is left here", async () => {
    const w = new JoinWorld();
    w.hub1.answers = [{ ok: false, code: "no_screen", what: "This needs you at this computer.", fix: "run npx lunafold in a terminal of your own" }];
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain("This needs you at this computer. Fix: run npx lunafold in a terminal of your own");
    expect(left(w)).toEqual(NOTHING);
  });

  it("of the hub ends the sign-in at Cloudflare, and keeps Cloudflare's tool for the next try", async () => {
    const w = new JoinWorld();
    w.hub1.answers = [{ ok: false, code: "hub", what: "Your cloud account does not answer. Nothing was changed." }];
    expect(await w.join(["my-workspace"])).toBe(1);
    expect([w.cf.logouts, w.cf.live.size]).toEqual([1, 0]);
    expect(w.said).not.toContain("What exists now");
    expect(left(w)).toEqual(NOTHING);
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.toolRuns).toHaveLength(1);
  });
});

describe("a hub that lies", () => {
  for (const place of ["../../etc", "/etc", ".ssh", "a/../../b", "Library/x", "dev\u001b[2J", "a//b", ""]) {
    it(`about the place, ${JSON.stringify(place)}: the workspace's name counts`, async () => {
      const w = new JoinWorld();
      w.hub1.lies = (answer) => ({ ...answer, place });
      expect(await w.join(["my-workspace"])).toBe(0);
      expect(w.config().spaces[0]?.path).toBe(`${HOME}/my-workspace`);
      expect(w.folders()).toEqual([`${HOME}/my-workspace`]);
      expect(w.fs.isDir(`${HOME}/.ssh`)).toBe(false);
    });
  }

  it("with a name full of signs: one line of plain text, and no folder of that name", async () => {
    const w = new JoinWorld();
    w.hub1.place = null;
    w.hub1.space.name = "a\u001b[31m`rm -rf`\n../../x";
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.text).not.toContain("\u001b");
    expect(w.text).not.toContain("`rm");
    expect(w.config().spaces[0]?.path).toBe(`${HOME}/my-workspace`);
  });

  for (const [is, lie] of [
    ["an id of a workspace that is none", { deploymentId: "../../v1/x" }],
    ["an id of a computer that is none", { device: { deviceId: "dev_x", name: "MacBook-Air" } }],
    ["a name of a computer that is none", { device: { deviceId: "dev_01m9zn3d1c0000000000000002", name: "a\nb" } }],
    ["no folder", { space: null }],
  ] as const) {
    it(`with ${is}: a stop, and no folder is taken`, async () => {
      const w = new JoinWorld();
      w.hub1.lies = (answer) => ({ ...answer, ...lie });
      expect(await w.join(["my-workspace"])).toBe(1);
      expect(w.said).toContain("Your hub gave an answer that setup cannot read.");
      expect([w.fs.isDir(DEV), w.fs.text(`${HOME}/.lunafold/config.json`), w.loaded.size]).toEqual([false, null, 0]);
    });
  }

  it("a plan and a size that setup does not know: the plan that asks less of the hub, and no word of a size", async () => {
    const w = new JoinWorld();
    w.hub1.lies = (answer) => ({ ...answer, plan: "", space: { spaceId: "spc_01m9zn3d1c0000000000000001", name: "my-workspace" } });
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().plan).toBe("free");
    expect(w.said).not.toContain("still downloading");
  });
});

describe("the folder", () => {
  it("that is there keeps every byte: the workspace goes beside it", async () => {
    const w = new JoinWorld();
    w.fs.writeSync(`${DEV}/shop/index.ts`, "old work");
    w.fs.writeSync(`${DEV}-2`, "a file");
    const before = [...w.fs.files].filter(([f]) => f.startsWith(DEV)).map(([f, { data, mode }]) => [f, String(data), mode]);
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain("~/dev has files already, and they stay as they are. Your workspace goes to ~/dev-3.");
    expect(w.config().spaces[0]?.path).toBe(`${DEV}-3`);
    expect([...w.fs.files].filter(([f]) => f.startsWith(DEV)).map(([f, { data, mode }]) => [f, String(data), mode])).toEqual(before);
    expect(w.fs.ops.filter((op) => op.includes(DEV))).toEqual([]);
  });

  it("that is empty is taken, also with the file that the Finder leaves", async () => {
    const w = new JoinWorld();
    w.fs.writeSync(`${DEV}/.DS_Store`, "x");
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().spaces[0]?.path).toBe(DEV);
    expect(w.text).not.toContain("has files already");
  });

  it("that the program refuses is taken away again, and the workspace's name counts", async () => {
    const w = new JoinWorld();
    if (w.firstLook !== null) w.firstLook.refused = { path: DEV, why: "disk" };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.folders()).toEqual([`${HOME}/my-workspace`]);
    expect(w.config().spaces[0]?.path).toBe(`${HOME}/my-workspace`);
    expect(w.said).toContain("~/dev is on a disk that cannot hold a workspace. Your workspace goes to ~/my-workspace.");
  });

  it.each<[string, (w: JoinWorld) => unknown, string, string]>([
    ["is a file", (w) => w.fs.writeSync(DEV, "x"), "~/dev is not a folder.", "dev-2"],
    ["is a link that leads nowhere", (w) => w.fs.links.add(DEV), "~/dev is not a folder.", "dev-2"],
    ["cannot be read", (w) => (w.fs.mkdirSync(DEV), w.fs.fault("readdir", DEV, "EACCES")), "~/dev cannot be read.", "dev-2"],
    ["is empty and not his", (w) => (w.fs.mkdirSync(DEV), Object.assign(w.firstLook ?? {}, { refused: { path: DEV, why: "not_yours" } })), "You may not write in ~/dev.", "my-workspace"],
    ["would be in iCloud Drive", (w) => (w.fs.mkdirSync(`${HOME}/Documents`), (w.icloud = [`${HOME}/Documents`]), (w.hub1.place = "Documents/dev")), "~/Documents/dev is in iCloud Drive, which moves files off this Mac.", "my-workspace"],
  ])("that %s: it stays as it is, and one line says why the workspace goes elsewhere", async (_, set, why, goes) => {
    const w = new JoinWorld();
    set(w);
    const files = [...w.fs.files.keys()];
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain(`${why} Your workspace goes to ~/${goes}.`);
    expect(w.config().spaces).toMatchObject([{ path: `${HOME}/${goes}` }]);
    expect(files.filter((f) => !w.fs.files.has(f))).toEqual([]);
    expect(w.fs.ops.filter((op) => op === `remove ${DEV}`)).toEqual([]);
  });

  it("in iCloud Drive is taken when it was named, with init's line about it", async () => {
    const w = new JoinWorld();
    w.fs.mkdirSync(`${HOME}/Documents`);
    w.icloud = [`${HOME}/Documents`];
    expect(await w.join(["my-workspace", "--folder", "~/Documents/dev"])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${HOME}/Documents/dev` }]);
    expect(w.said).toContain("~/Documents/dev is in iCloud Drive too. To save space, iCloud can take its files off this Mac until you open them.");
  });

  it("that was named wins, and one with files or one that is never linked stops before anybody is asked", async () => {
    const w = new JoinWorld();
    expect(await w.join(["my-workspace", "--folder", "~/work/all"])).toBe(0);
    expect(w.config().spaces[0]?.path).toBe(`${HOME}/work/all`);
    for (const [folder, words] of [
      ["~/work", "~/work has files already."],
      ["~", "Your home folder cannot be a workspace."],
      ["~/.config/x", "is a hidden folder"],
    ] as const) {
      const other = new JoinWorld();
      other.fs.writeSync(`${HOME}/work/a`, "x");
      expect(await other.join(["my-workspace", "--folder", folder])).toBe(1);
      expect(other.said).toContain(words);
      expect(other.hub1.asked).toEqual([]);
    }
  });

  it("does not fit: the program hears how much room there is", async () => {
    const w = new JoinWorld();
    w.fs.disk = { total: 40e9, free: 7e9 };
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain("Your files do not fit on this computer's disk.");
    expect(w.hub1.asked).toMatchObject([{ roomBytes: 1e9 }]);
    expect(w.hub1.yeses).toBe(0);
    w.fs.disk = null;
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.hub1.asked[1]).not.toHaveProperty("roomBytes");
  });

  it("fits on a big disk that is nearly full: 10 GB stay free there, and no share of it", async () => {
    const w = new JoinWorld();
    w.fs.disk = { total: 1e12, free: 42e9 };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.hub1.asked).toMatchObject([{ roomBytes: 42e9 - DEFAULTS.diskReserveMaxBytes }]);
  });
});

describe("a computer that is set up", () => {
  it("says where it is, and changes nothing", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    const files = w.fs.allText();
    for (const argv of [[], ["my-workspace"], ["My Workspace"], [HOST]]) {
      expect(await w.join(argv)).toBe(0);
      expect(w.said).toContain("This computer is in my-workspace already. Nothing to do.");
    }
    expect(await w.join(["train"])).toBe(1);
    expect(w.said).toContain("take it off first: `npx lunafold uninstall`");
    w.hub1.is = "silent";
    expect(await w.join([])).toBe(0);
    expect(w.said).toContain("Its hub does not answer right now.");
    expect(w.outs.filter((call) => call.startsWith("look.hub"))).toHaveLength(1);
    expect(w.fs.allText()).toBe(files);
    expect(w.hub1.joined()).toHaveLength(1);
  });

  it("lost its folder: one line says so and how it comes back, and nothing is changed", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    await w.fs.remove(DEV);
    const files = w.fs.allText();
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("This computer is in my-workspace, but its folder ~/dev is gone. Fix: put it back, or make a new one and your files come again: `mkdir ~/dev`");
    expect([w.fs.allText(), w.fs.isDir(DEV)]).toEqual([files, false]);
    w.fs.mkdirSync(DEV);
    expect(await w.join([])).toBe(0);
    expect(w.said).toContain("Nothing to do.");
  });

  it("was taken off by itself: it is still in the list, so it comes back into the folder it had, and nobody says yes again", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    w.fs.writeSync(`${DEV}/a.txt`, "mine");
    const [first] = w.hub1.joined();
    await takeOff(w);
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: DEV }]);
    expect(w.fs.text(`${DEV}/a.txt`)).toBe("mine");
    expect(w.hub1.joined()).toMatchObject([{ name: "MacBook-Air", hello: true }]);
    expect([w.hub1.joined()[0]?.id, w.hub1.yeses]).toEqual([first?.id, 1]);
    // Its files are there, so nobody is told that they still come.
    expect(w.said).not.toContain("still downloading");
    w.noSecrets();
  });

  it("was taken off, and another folder has the old one's place: that one stays its own", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    await takeOff(w);
    await w.fs.rename(DEV, `${DEV}-old`);
    w.fs.writeSync(`${DEV}/client/plan.md`, "a client's");
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${DEV}-2` }]);
    expect(w.said).toContain("~/dev has files already, and they stay as they are. Your workspace goes to ~/dev-2.");
    expect(w.fs.ops.filter((op) => op.includes(`${DEV}/`))).toEqual([]);
  });

  it("was taken off by a version that did not note which folder it was: one with files stays its own", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    await takeOff(w);
    w.fs.writeSync(`${DEV}/a.txt`, "mine");
    const { folder, ...record } = w.state() as { folder: { id?: string } };
    delete folder.id;
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...record, folder }));
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${DEV}-2` }]);
  });

  it.each([true, false])("made a hub of its own, was taken off and joins another one: the person says whether the folder of the first comes in (%s)", async (yes) => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    await takeOff(w);
    w.fs.writeSync(`${DEV}/a.txt`, "of the first hub");
    const record = w.state() as { bootstrap: { deploymentId: string } };
    record.bootstrap.deploymentId = "dep_01m9zn3d1c0000000000000009";
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify(record));
    w.prompt.on(/^Use ~\/dev again/, yes);
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: yes ? DEV : `${DEV}-2` }]);
    expect(w.fs.text(`${DEV}/a.txt`)).toBe("of the first hub");
  });

  it("made a hub of its own and never finished: init goes on with that", async () => {
    const w = new JoinWorld();
    w.fs.writeSync(`${HOME}/.lunafold/bin/lunafold`, "x");
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ version: 1, done: {}, router: { workerName: "a", host: "a.b", customDomain: false, deployedAt: 1 } }));
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("go on with it: `npx lunafold init`");
    expect(w.hub1.asked).toEqual([]);
  });

  it("is updated by init alone on this computer: no page opens and nothing is uploaded", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    w.publish("1.3.0");
    const [restarts, logins] = [w.launchdBootstraps, w.cf.logins];
    await w.init();
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toContain("1.3.0");
    expect(w.launchdBootstraps).toBe(restarts + 1);
    expect([w.cf.logins - logins, w.cf.deployCalls.length, w.prompt.asked.length]).toEqual([0, 0, 0]);
    expect(w.config()).toMatchObject({ deviceId: w.hub1.joined()[0]?.id, spaces: [{ path: DEV }] });
  });
});

describe("init on a computer that joined", () => {
  it("whose key is gone gets another by itself, and nobody is asked", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    const [it] = w.hub1.joined();
    w.keychain.clear();
    await w.init();
    expect(w.output()).toContain("Lunafold is set up here");
    expect([w.hub1.joined().length, w.hub1.joined()[0]?.id, w.hub1.yeses, w.keychain.get("device-token")]).toEqual([1, it?.id, 1, it?.token]);
  });

  it.each(["key", "copied"] as const)("that lost its own key, or is a copy (%s), comes in as a new machine with one yes, also cut anywhere, and the old one keeps its place", async (wrong) => {
    const begin = async () => {
      const w = new JoinWorld();
      await w.join(["my-workspace"]);
      w.fs.writeSync(`${DEV}/a.txt`, "mine");
      w.wrong = wrong;
      return w;
    };
    const ends = (w: JoinWorld, at: string) => {
      const [old, it, ...more] = w.hub1.joined();
      expect([more.length, old?.revoked, w.config().deviceId === it?.id, old?.id === it?.id], at).toEqual([0, false, true, false]);
      expect([w.fs.text(`${DEV}/a.txt`), w.config().spaces.map((s) => s.path), w.loaded.size], at).toEqual(["mine", [DEV], 1]);
      expect(w.hub1.yeses, at).toBe(2);
      w.noSecrets();
    };
    const whole = await begin();
    await whole.init();
    expect(whole.output()).toContain(wrong === "copied" ? "Another computer with this one's key is connected as MacBook-Air. This Mac joins as a computer of its own, and the other one stays as it is." : "It joins again.");
    ends(whole, "whole");
    // The same through the other name of the command, killed at each call that leaves setup.
    const other = await begin();
    expect(await other.join([])).toBe(0);
    ends(other, "join");
    const calls = other.outs;
    for (const [i, call] of calls.entries()) {
      if (!/^(?:lunafold|launchd|wrangler|look)\./.test(call)) continue;
      const w = await begin();
      await w.join([], { cut: { at: i + 1, after: true } });
      await w.init();
      ends(w, `cut after ${call}`);
    }
  });

  it("whose hub is gone for a long while: the sentence with both commands, and they lead to a new one", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    w.fs.writeSync(`${DEV}/a.txt`, "mine");
    w.wrong = "gone";
    await expect(w.init()).rejects.toMatchObject({
      code: "hub_gone",
      message: `Your hub does not answer at its address any more: https://${HOST}`,
      hint: "if you deleted it at Cloudflare: `npx lunafold uninstall`, then `npx lunafold`. Your files stay.",
    });
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("Your hub does not answer at its address any more");
    expect([w.cf.deployCalls.length, w.fs.text(`${DEV}/a.txt`)]).toEqual([0, "mine"]);
    w.cf.workers.clear();
    await takeOff(w);
    w.wrong = null;
    // No hub is made in an account by itself: the person hears that there is none, with the command that makes one.
    await expect(w.init()).rejects.toMatchObject({ code: "hub_not_found", hint: expect.stringContaining("`npx lunafold init`") });
    expect(w.state().joined).toBeUndefined();
  });

  it("that was removed on another one joins again in the same run, by one yes, and its files stay", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    w.fs.writeSync(`${DEV}/a.txt`, "mine");
    const [it] = w.hub1.joined();
    if (it !== undefined) it.revoked = true;
    await w.init();
    expect(w.output()).toContain("This computer was signed out of my-workspace. It joins again.");
    expect(w.hub1.joined()).toHaveLength(1);
    expect([w.hub1.yeses, w.cf.deployCalls.length]).toEqual([2, 0]);
    expect([w.fs.text(`${DEV}/a.txt`), w.config().spaces.map((s) => s.path)]).toEqual(["mine", [DEV]]);
  });

  it("goes on with a join that was cut right after the yes, and nobody says yes again", async () => {
    const [whole, w] = [new JoinWorld(), new JoinWorld()];
    await whole.join(["my-workspace"]);
    const at = whole.outs.findIndex((out) => out.startsWith("lunafold.trust")) + 1;
    expect(await w.join(["my-workspace"], { cut: { at, after: true } })).toBeNull();
    expect([w.hub1.yeses, w.state().joined]).toEqual([1, undefined]);
    await w.init();
    expect([w.hub1.yeses, w.hub1.joined().length, w.cf.deployCalls.length]).toEqual([1, 1, 0]);
    expect(w.config().spaces).toMatchObject([{ path: DEV }]);
  });

  it("makes no second hub from here", async () => {
    const w = new JoinWorld();
    await w.join(["my-workspace"]);
    const files = w.fs.allText();
    await expect(w.init(["--new"])).rejects.toThrow();
    expect(w.cf.deployCalls).toEqual([]);
    expect(w.keychain.get("device-token")).toBe(w.hub1.joined()[0]?.token);
    expect(w.fs.allText()).toBe(files);
  });
});

describe("what comes to the new computer (state.md §13.8)", () => {
  const view = { cmd: `${HOME}/.lunafold/bin/lunafold`, args: ["back", "--watch"], opts: { inherit: true } };
  const { isTTY } = process.stdout;
  afterEach(() => void Object.assign(process.stdout, { isTTY }));

  it("is counted at the end of the join, in a terminal", async () => {
    Object.assign(process.stdout, { isTTY: true });
    const w = new JoinWorld();
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.exec.ran).toEqual([view]);
    // This computer is in already: nothing comes because of this run.
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.exec.ran).toEqual([view]);
  });
  it("is not counted while the hub does not see this computer: nothing comes then", async () => {
    Object.assign(process.stdout, { isTTY: true });
    const w = new JoinWorld();
    w.hub1.helloTakes = Number.POSITIVE_INFINITY;
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.exec.ran).toEqual([]);
  });
  it("is not counted without a terminal, or for nobody who can press a key", async () => {
    const piped = new JoinWorld();
    Object.assign(process.stdout, { isTTY: false });
    expect(await piped.join(["my-workspace"])).toBe(0);
    Object.assign(process.stdout, { isTTY: true });
    const script = new JoinWorld();
    script.prompt.interactive = false;
    expect(await script.join(["my-workspace"])).toBe(0);
    expect([...piped.exec.ran, ...script.exec.ran]).toEqual([]);
  });
});

describe("before its program starts", () => {
  it("a Mac says what macOS asks, only where the folder lies below one of its three", async () => {
    const line = "macOS asks now if Lunafold may open your Documents folder. Choose Allow, or nothing syncs.";
    for (const [place, says] of [["Documents/GitHub", true], ["dev", false], ["Documents-2/dev", false]] as const) {
      const w = new JoinWorld();
      w.hub1.place = place;
      expect(await w.join([])).toBe(0);
      expect([w.said.includes(line), w.said.indexOf("macOS asks") < w.said.indexOf("Lunafold runs on this computer now")], place).toEqual([says, true]);
    }
  });

  it("Linux says how many folders it watches, of the files that come as of those that are there", async () => {
    for (const [files, says] of [[412_000, true], [900, false]] as const) {
      const w = new JoinWorld();
      new LinuxPc(w);
      w.hub1.files = files;
      w.fs.writeSync("/proc/sys/fs/inotify/max_user_watches", "8192\n");
      expect(await w.join([])).toBe(0);
      expect(w.said.includes("This computer watches 8,192 folders at most, and ~/dev gets 412,000 files. If they lie in more folders than that, some changes show up late."), `${files}`).toBe(says);
      expect(w.said.includes("fs.inotify.max_user_watches=524288"), `${files}`).toBe(says);
    }
  });
});

describe("the agents", () => {
  const agent = { kind: "claude", name: "Claude Code", command: "claude", version: "2.3.0", state: "signed_out", signIn: { program: "/bin/claude", args: ["auth", "login"] } } as const;
  it("one that is signed out opens its own sign-in, last", async () => {
    const w = new JoinWorld();
    w.firstLook = { complete: true, agents: [{ ...agent, signIn: { ...agent.signIn, args: [...agent.signIn.args] } }], folders: [] };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.exec.ran).toMatchObject([{ cmd: "/bin/claude", args: ["auth", "login"], opts: { inherit: true } }]);
    expect(w.launchdBootstraps).toBe(1);
    expect(w.said).toContain("Next: `cd ~/dev` and go on where you stopped.");
  });
  it("none: one line says so", async () => {
    const w = new JoinWorld();
    w.firstLook = { complete: true, agents: [], folders: [] };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain("Claude Code is not here yet. Install it (");
  });
  it("its part that does not install is said, with the command for it", async () => {
    const w = new JoinWorld();
    w.npmFails = 2;
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.said).toContain("install it: `npx lunafold init --adapter`");
    expect(w.said).toContain("Almost done: this computer is in my-workspace.");
    expect(w.hub1.joined()[0]?.hello).toBe(true);
  });
});
