// `npx lunafold join` from its command line to its last line (auth.md §4.7, config.md §7).
import { afterEach, describe, expect, it } from "vitest";
import { DEFAULTS, parseJoin } from "../../src/contract.ts";
import { BIN, LinuxPc, UNIT } from "../helpers/linux-pc.ts";
import { HOME } from "../helpers/world.ts";
import { laptopConfigValidator } from "../helpers/schema.ts";
import { ApiError } from "../../src/errors.ts";
import { type Answer, HOST, JoinWorld, LINE, publicOf, TODAY } from "./world.ts";

const DEV = `${HOME}/dev`;
/** What stands at the end of the screen. */
const last = (w: JoinWorld, words: string): string => w.said.trim().slice(-words.length);
/** `npx lunafold uninstall`, and the page's next line. */
async function takeOff(w: JoinWorld): Promise<void> {
  w.prompt.on(/^Remove /, true);
  await w.uninstall();
  w.hub1.doors.set("K7QM-4XWP", 0);
}

describe("a new computer", () => {
  for (const [way, argv] of [
    ["by the workspace's name", ["my-workspace"]],
    ["without a name", []],
    ["by the page's line", [LINE]],
  ] as const) {
    it(`joins ${way}, without a question`, async () => {
      const w = new JoinWorld();
      expect(await w.join([...argv])).toBe(0);
      expect(w.prompt.asked).toEqual([]);
      const [computer, ...others] = w.hub1.joined();
      expect(others).toEqual([]);
      expect(computer).toMatchObject({ name: "MacBook-Air", hello: true });
      expect(w.keychain.get("device-token")).toBe(computer?.token);
      expect(w.trusted()).toBe(true);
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
      expect(w.hub1.waiting()).toEqual([]);
      w.noSecrets();
      w.screen.check();
    });
  }

  it("starts no wrangler for the line, also when a run before it left a sign-in", async () => {
    const w = new JoinWorld();
    w.fs.mkdirSync(`${HOME}/.lunafold/lunafold-cf-AbCdEf`, 0o700);
    expect(await w.join([LINE])).toBe(0);
    expect(w.outs.filter((call) => /^(wrangler|cloudflare)\./.test(call))).toEqual([]);
    expect([w.cf.wranglerInits, w.toolRuns]).toEqual([[], []]);
  });

  it("writes nothing before the yes but the record of the run and Cloudflare's tool, and sends the claim only after its own check", async () => {
    const w = new JoinWorld();
    const before = new Set(w.fs.files.keys());
    let seen: string[] = [];
    w.hub1.answers = [
      (hub, asked) => {
        seen = [...w.fs.files.keys()].filter((f) => !before.has(f));
        expect(w.fs.isDir(DEV)).toBe(false);
        expect(w.keychain.size).toBe(0);
        expect(hub.claims()).toEqual([]);
        expect(w.checks).toEqual([]);
        // The program is loaded already.
        expect(w.downloaded).toHaveLength(1);
        hub.sign(asked, w.number());
      },
    ];
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(seen.filter((f) => !/\/(setup-state\.json|setup\.lock)$|lunafold-cf-|\/\.lunafold\/tools\/wrangler\//.test(f))).toEqual([]);
    expect(w.downloaded).toHaveLength(1);
    expect(w.outs.indexOf("hub.call POST")).toBeLessThan(w.outs.findIndex((c) => c.startsWith("lunafold.joinCheck")));
  });

  it("takes the hub's clock for the proof and for the check of the yes", async () => {
    const w = new JoinWorld();
    w.hub1.ahead = 5 * 3600_000;
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(Math.abs((w.checks[0]?.now ?? 0) - w.t - w.hub1.ahead)).toBeLessThan(60_000);
  });

  it("makes one new proof when another computer's took the place of its own", async () => {
    const w = new JoinWorld();
    let puts = 0;
    w.hub1.before = (call) => {
      const worker = w.cf.workers.get("lunafold-k3x9a2");
      if (call === "POST /v1/join-requests" && w.cf.putSecretsCalls.length === 1 && worker !== undefined) worker.secrets.LUNAFOLD_JOIN_SHA256 = `${++puts}`;
    };
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.cf.putSecretsCalls).toHaveLength(2);
    expect(w.hub1.requests).toHaveLength(1);
  });

  it("asks with a name that has no spaces", async () => {
    const w = new JoinWorld();
    w.hostname = "Sam's new Mac.local";
    expect(await w.join([LINE])).toBe(0);
    expect(w.hub1.joined().map((c) => c.name)).toEqual(["Sam-s-new-Mac"]);
  });

  it("a Linux computer joins the same way, and its own system starts the program", async () => {
    const w = new JoinWorld();
    const pc = new LinuxPc(w);
    w.fs.files.delete(BIN);
    w.hostname = "thinkpad";
    expect(await w.join([LINE])).toBe(0);
    expect(w.hub1.requests).toMatchObject([{ name: "thinkpad", os: "linux", arch: "amd64" }]);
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
    expect(await w.join([LINE])).toBe(0);
    const [files, asked] = [w.fs.allText(), w.hub1.requests.length];
    w.keychain.delete("device-token");
    expect(await w.join([LINE])).toBe(1);
    expect(w.said).toContain("The key of this Mac for your hub cannot be read.");
    expect(w.said).toContain("Fix: run the same command again in a terminal window on this computer itself.");
    expect(w.said).toContain("take Lunafold off this computer, then join again: `npx lunafold uninstall`");
    expect(w.said).toContain("Nothing was changed.");
    expect(w.hub1.requests).toHaveLength(asked);
    expect(w.fs.allText()).toBe(files);
  });
});

describe("the last lines", () => {
  const MB20 = { name: "dev", totalBytes: 2e7 };
  const ending = async (takes: number) => {
    const w = new JoinWorld();
    w.hub1.space = MB20;
    w.hub1.helloTakes = takes;
    expect(await w.join([LINE])).toBe(0);
    w.screen.check();
    return w;
  };

  it.each([0, 10_000])("say Full moon once the hub sees this computer, %i ms after its program was started", async (takes) => {
    const w = await ending(takes);
    expect(w.said).toContain("Full moon: this computer is in dev. ~/dev is still downloading (20 MB). It goes on by itself. Your other computers can run commands here. Next: `cd ~/dev` and go on where you stopped.");
    expect(w.said).not.toContain("Almost full");
  });

  const UNSEEN = "Almost full: your hub does not see this Mac yet. Next: run `~/.lunafold/bin/lunafold doctor`. It says what is wrong.";

  it("say what is wrong when it never does, and not that something comes; so does the same command later, until the hub sees it", async () => {
    const w = await ending(Number.POSITIVE_INFINITY);
    expect(last(w, UNSEEN)).toBe(UNSEEN);
    expect(w.said).not.toMatch(/Full moon|still downloading/);
    const [here] = w.hub1.joined();
    for (const argv of [[LINE], []]) {
      const files = w.fs.allText();
      expect(await w.join(argv)).toBe(0);
      expect(w.said).toContain("✓ This computer is in dev already. ○ ◕ Almost full: ");
      expect(last(w, UNSEEN)).toBe(UNSEEN);
      expect(w.said).not.toContain("Nothing to do");
      expect(w.fs.allText()).toBe(files);
      w.screen.check();
    }
    // Its program only lost the connection: it is back while the run looks.
    Object.assign(here!, { helloAt: w.t + DEFAULTS.setupHelloWaitMs / 2 });
    expect(await w.join([LINE])).toBe(0);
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
    const RESTS = "Almost full: your hub rests: Cloudflare's limit for today is reached. Next: wait until 00:00 tomorrow. It goes on by itself then.";
    for (const argv of [[LINE], [LINE], ["my-workspace"], []]) {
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

  const ends = (w: JoinWorld, at: string) => {
    let until = 0;
    w.hub1.before = (call) => {
      if (until === 0 && call === at) until = TODAY + 4 * 3_600_000;
      if (w.t < until) throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, until - w.t, { quota: "doRequestsPerDay", resetAt: until });
    };
    return () => (w.t = until);
  };
  const NEW_LINE = "make a new line on your dashboard, under Add a computer.";
  const RESTS = "Your hub rests: Cloudflare's limit for today is reached. Fix: after 00:00 tomorrow, ";

  it.each(["GET /v1/health", "POST /v1/join-requests", "GET /v1/join-requests/{id}", "POST /v1/join-requests/{id}/device"])(
    "at %s ends the run at once, and the next day the same command comes through, or a new line",
    async (at) => {
      for (const [argv, fix] of [
        [["my-workspace"], "run the same command again."],
        [[LINE], NEW_LINE],
      ] as const) {
        const w = new JoinWorld();
        const nextDay = ends(w, at);
        expect(await w.join([...argv])).toBe(1);
        expect(w.t - TODAY).toBeLessThan(DEFAULTS.joinRequestTtlMs / 2);
        expect(w.said).toContain(RESTS + fix);
        expect(w.said.match(/Your hub rests/g)).toHaveLength(1);
        expect([w.keychain.size, w.fs.isDir(DEV)]).toEqual([0, false]);
        w.screen.check();
        nextDay();
        w.hub1.doors.set("K7QM-4XWP", 0);
        expect(await w.join([...argv])).toBe(0);
        expect(w.said).toContain("Full moon: this computer is in my-workspace.");
        expect(w.hub1.joined()).toHaveLength(1);
      }
    },
  );

  it.each(["GET /v1/health", "POST /v1/join-requests", "GET /v1/join-requests/{id}", "POST /v1/join-requests/{id}/device"])(
    "is no spending limit: at %s that one has no time, and the way on that it names comes through once the limit is raised",
    async (at) => {
      for (const [argv, fix] of [
        [["my-workspace"], "run the same command again. It goes on from here."],
        [[LINE], NEW_LINE],
      ] as const) {
        const w = new JoinWorld();
        w.hub1.before = (call) => {
          if (call === at) throw new ApiError("router", 503, "platform_quota_exceeded", "Router: used up", true, undefined, { quota: "spendingCap" });
        };
        expect(await w.join([...argv])).toBe(1);
        expect(w.said).toContain(`The spending limit that you set at Cloudflare is reached. Fix: raise it there, then ${fix}`);
        w.screen.check();
        w.hub1.before = () => undefined;
        if (fix === NEW_LINE) w.hub1.doors = new Map([["7WXP-2M4K", 0]]);
        expect(await w.join(fix === NEW_LINE ? [`${HOST}/7WXP-2M4K`] : [...argv])).toBe(0);
        expect(w.said).toContain("Full moon: this computer is in my-workspace.");
      }
    },
  );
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

describe("the number", () => {
  it("that was wrong lets nothing in, and the next one does", async () => {
    const w = new JoinWorld();
    w.hub1.answers = ["wrong", (hub, asked) => (expect(hub.joined()).toEqual([]), hub.sign(asked, w.number()))];
    expect(await w.join([LINE])).toBe(0);
    expect(w.said.match(/That was not the number on this computer/g)).toHaveLength(1);
    expect(new Set(w.checks.map((c) => c.number)).size).toBe(2);
    expect(w.hub1.joined()).toHaveLength(1);
    expect(w.hub1.requests).toHaveLength(1);
  });

  it("that was wrong three times ends it: the hub knows, and nothing is left here", async () => {
    const w = new JoinWorld();
    w.hub1.answers = ["wrong", "wrong", "wrong"];
    expect(await w.join([LINE])).toBe(1);
    expect(w.said).toContain("Three numbers were wrong");
    expect(w.hub1.requests).toMatchObject([{ wrong: 3, over: true }]);
    expect(w.hub1.joined()).toEqual([]);
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toBeNull();
    expect(w.keychain.size).toBe(0);
  });

  it("is of three digits and even, and no two runs have the same claim", async () => {
    const numbers = new Set<string>();
    for (let n = 0; n < 5; n++) {
      const w = new JoinWorld();
      for (let i = 0; i < n; i++) w.io().random.bytes(1);
      await w.join([LINE]);
      const [check] = w.checks;
      expect(check?.number).toMatch(/^\d{3}$/);
      expect(check?.claim).toMatch(/^[\w-]{43}$/);
      numbers.add(check?.claim ?? "");
    }
    expect(numbers.size).toBe(5);
  });

  it("is asked for once more after ten minutes, and then no more", async () => {
    const w = new JoinWorld();
    w.hub1.answers = ["nobody"];
    expect(await w.join(["my-workspace"])).toBe(1);
    expect(w.said).toContain("Nobody answered in 10 minutes. Here is a new number:");
    expect(w.said).toContain("Nobody answered. Nothing was changed on this computer.");
    expect(w.hub1.requests[0]?.numbers).toBe(2);
    expect(w.fs.isDir(DEV)).toBe(false);
    // What it loaded for the sign-in has gone too.
    expect(w.toolRuns).toHaveLength(1);
    expect([w.fs.isDir(`${HOME}/.lunafold/tools`), (w.state() as { tool?: string }).tool]).toEqual([false, undefined]);
  });

  it("ends the sign-in at Cloudflare when the hub does not take the request, and keeps Cloudflare's tool for the next try", async () => {
    const w = new JoinWorld();
    w.hub1.is = "old";
    expect(await w.join(["my-workspace"])).toBe(1);
    expect([w.cf.logouts, w.cf.live.size]).toEqual([1, 0]);
    expect(w.said).not.toContain("What exists now");
    w.hub1.is = "new";
    expect(await w.join(["my-workspace"])).toBe(0);
    expect(w.toolRuns).toHaveLength(1);
  });

  it("stays while the hub still waits for it, also when this computer's clock runs ahead", async () => {
    const w = new JoinWorld();
    const start = w.t;
    const slowHub: Answer = (hub, asked) => {
      hub.ahead = (start - w.t) / 2;
      if (w.t - start > 12 * 60_000) hub.sign(asked, w.number());
      else hub.answers.unshift(slowHub);
    };
    w.hub1.answers = [slowHub];
    expect(await w.join([LINE])).toBe(0);
    expect(w.text.match(/^ {6}\d \d \d$/gm)).toHaveLength(1);
    expect(w.said).not.toContain("Nobody answered");
    expect(w.hub1.requests).toMatchObject([{ numbers: 1 }]);
  });
});

describe("this computer's seal key", () => {
  it("is in what the owner signs, and its private half reaches the program alone", async () => {
    const w = new JoinWorld();
    w.hub1.answers = ["wrong"];
    expect(await w.join([LINE])).toBe(0);
    const asked = w.hub1.requests[0]!;
    const secret = w.checks[0]!.sealPrivate;
    expect(secret).toMatch(/^[\w-]{43}$/);
    // Another number, and the check after the token is kept: it is the same key.
    expect(new Set(w.checks.map((c) => c.sealPrivate))).toEqual(new Set([secret]));
    expect(w.checks).toHaveLength(3);
    expect([asked.sealKey, parseJoin(asked.yes!.statement)?.sealKey]).toEqual([publicOf(secret), publicOf(secret)]);
    const left = [w.text, JSON.stringify(w.hub1.calls), JSON.stringify(w.outs), [...w.fs.files.keys()].map((f) => w.fs.text(f)).join("\n")];
    for (const text of left) expect(text).not.toContain(secret);
  });

  it("is another one for each request", async () => {
    const keys = await Promise.all([0, 1].map(async () => {
      const w = new JoinWorld();
      expect(await w.join([LINE])).toBe(0);
      return w.hub1.requests[0]!.sealKey;
    }));
    expect(new Set(keys).size).toBe(2);
  });

  it("is kept too where the hub signs without it", async () => {
    const w = new JoinWorld();
    w.hub1.noSealKeys = true;
    expect(await w.join([LINE])).toBe(0);
    expect(w.checks.at(-1)?.sealPrivate).toBe(w.checks[0]!.sealPrivate);
  });
});

// Its page has nobody to sign in, and `init` on this computer sends him to join: only the first one's setup goes on.
it.each([
  ["by name", "my-workspace", "MacBook-Pro"],
  ["by the line, which knows no computer", LINE, "the computer that made it"],
])("a hub that nobody has confirmed sends him back to the computer that made it, %s", async (_, asked, maker) => {
  const w = new JoinWorld();
  w.hub1.passkeys = false;
  expect(await w.join([asked])).toBe(1);
  expect(w.said).toContain(`Nobody has confirmed your hub yet, so nobody can say yes. Fix: run \`npx lunafold\` again on ${maker}. It goes on from there.`);
  expect([w.hub1.joined(), w.folders(), w.hooksInstalled]).toEqual([[], [], 0]);
});

describe("a hub that lies", () => {
  const FIELDS = { deploymentId: "dep_x", host: "evil.example.com", requestId: "jrq_x", claimSha256: "0".repeat(64), numberSha256: "0".repeat(64), name: "Other", at: 5, passkeyId: "psk_x", sealKey: publicOf(Buffer.alloc(32, 7).toString("base64url")) };
  for (const [field, value] of Object.entries(FIELDS)) {
    if (field === "deploymentId") continue; // it is checked against the answer that brings the key (below)
    it(`with a yes for another ${field}: nothing is written, and no claim is sent`, async () => {
      const w = new JoinWorld();
      w.hub1.answers = [(hub, asked) => hub.sign(asked, w.number(), { [field]: value })];
      expect(await w.join([LINE])).toBe(1);
      expect(w.said).toContain("The hub's answer was not signed for this computer. Nothing was changed.");
      expect(w.hub1.calls.map((c) => c.call).filter((c) => c.endsWith("/device"))).toEqual([]);
      expect([w.keychain.size, w.fs.isDir(DEV), w.fs.text(`${HOME}/.lunafold/config.json`)]).toEqual([0, false, null]);
      expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toBeNull();
      expect(w.hub1.waiting()).toEqual([]);
    });
  }

  it("with a yes for one hub and the key of another", async () => {
    const w = new JoinWorld();
    w.hub1.answers = [(hub, asked) => hub.sign(asked, w.number(), { deploymentId: "dep_01m9zn3d1c0000000000000009" })];
    expect(await w.join([LINE])).toBe(1);
    expect([w.keychain.size, w.fs.isDir(DEV)]).toEqual([0, false]);
  });

  for (const place of ["../../etc", "/etc", ".ssh", "a/../../b", "Library/x", "dev\u001b[2J", "a//b", ""]) {
    it(`about the place, ${JSON.stringify(place)}: the workspace's name counts`, async () => {
      const w = new JoinWorld();
      w.hub1.lies = (call, answer) => (call.endsWith("/device") ? { ...(answer as object), place } : answer);
      expect(await w.join([LINE])).toBe(0);
      expect(w.config().spaces[0]?.path).toBe(`${HOME}/my-workspace`);
      expect(w.folders()).toEqual([`${HOME}/my-workspace`]);
      expect(w.fs.isDir(`${HOME}/.ssh`)).toBe(false);
    });
  }

  it("with a name full of signs: one line of plain text, and no folder of that name", async () => {
    const w = new JoinWorld();
    w.hub1.place = null;
    w.hub1.space.name = "a\u001b[31m`rm -rf`\n../../x";
    expect(await w.join([LINE])).toBe(0);
    expect(w.text).not.toContain("\u001b");
    expect(w.text).not.toContain("`rm");
    expect(w.config().spaces[0]?.path).toBe(`${HOME}/my-workspace`);
  });

  it("with another address of its own: the request is taken back, and the right one is named", async () => {
    const w = new JoinWorld();
    w.hub1.lies = (call, answer) => (call === "POST /v1/join-requests" ? { ...(answer as object), host: "hub.example.com" } : answer);
    expect(await w.join([LINE])).toBe(1);
    expect(w.said).toContain(`Your hub's address is hub.example.com, not ${HOST}. Fix: make a new line in Lunafold`);
    expect(w.hub1.requests).toEqual([]);
    expect(w.text).not.toMatch(/^ {6}\d \d \d$/m);
  });

  for (const [is, lie] of [
    ["an id that leads elsewhere", { "POST /v1/join-requests": { requestId: "../../v1/x", host: HOST, expiresAt: 1 } }],
    ["another host", { "POST /v1/join-requests": { requestId: "jrq_01m9zn3d1c0000000000000002", host: "evil.example.com", expiresAt: 1 } }],
    ["a host that is none", { "POST /v1/join-requests": { requestId: "jrq_01m9zn3d1c0000000000000002", host: "\u001b[2J evil", expiresAt: 1 } }],
    ["no answer that can be read", { "GET /v1/join-requests/{id}": { state: "fine" } }],
    ["a yes without a yes", { "GET /v1/join-requests/{id}": { state: "approved", expiresAt: 1 } }],
    ["a key that is none", { "POST /v1/join-requests/{id}/device": { token: "hello" } }],
  ] as const) {
    it(`with ${is}: a stop, and nothing is kept`, async () => {
      const w = new JoinWorld();
      w.hub1.lies = (call, answer) => (lie as Record<string, unknown>)[call] ?? answer;
      expect(await w.join([LINE])).toBe(1);
      expect([w.keychain.size, w.fs.isDir(DEV)]).toEqual([0, false]);
    });
  }
});

describe("the folder", () => {
  it("that is there keeps every byte: the workspace goes beside it", async () => {
    const w = new JoinWorld();
    w.fs.writeSync(`${DEV}/shop/index.ts`, "old work");
    w.fs.writeSync(`${DEV}-2`, "a file");
    const before = [...w.fs.files].filter(([f]) => f.startsWith(DEV)).map(([f, { data, mode }]) => [f, String(data), mode]);
    expect(await w.join([LINE])).toBe(0);
    expect(w.said).toContain("~/dev has files already, and they stay as they are. Your workspace goes to ~/dev-3.");
    expect(w.config().spaces[0]?.path).toBe(`${DEV}-3`);
    expect([...w.fs.files].filter(([f]) => f.startsWith(DEV)).map(([f, { data, mode }]) => [f, String(data), mode])).toEqual(before);
    expect(w.fs.ops.filter((op) => op.includes(DEV))).toEqual([]);
  });

  it("that is empty is taken, also with the file that the Finder leaves", async () => {
    const w = new JoinWorld();
    w.fs.writeSync(`${DEV}/.DS_Store`, "x");
    expect(await w.join([LINE])).toBe(0);
    expect(w.config().spaces[0]?.path).toBe(DEV);
    expect(w.text).not.toContain("has files already");
  });

  it("that the program refuses is taken away again, and the workspace's name counts", async () => {
    const w = new JoinWorld();
    if (w.firstLook !== null) w.firstLook.refused = { path: DEV, why: "disk" };
    expect(await w.join([LINE])).toBe(0);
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
    expect(await w.join([LINE])).toBe(0);
    expect(w.said).toContain(`${why} Your workspace goes to ~/${goes}.`);
    expect(w.config().spaces).toMatchObject([{ path: `${HOME}/${goes}` }]);
    expect(files.filter((f) => !w.fs.files.has(f))).toEqual([]);
    expect(w.fs.ops.filter((op) => op === `remove ${DEV}`)).toEqual([]);
  });

  it("in iCloud Drive is taken when it was named, with init's line about it", async () => {
    const w = new JoinWorld();
    w.fs.mkdirSync(`${HOME}/Documents`);
    w.icloud = [`${HOME}/Documents`];
    expect(await w.join([LINE, "--folder", "~/Documents/dev"])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${HOME}/Documents/dev` }]);
    expect(w.said).toContain("~/Documents/dev is in iCloud Drive too. To save space, iCloud can take its files off this Mac until you open them.");
  });

  it("that was named wins, and one with files or one that is never linked stops before anybody is asked", async () => {
    const w = new JoinWorld();
    expect(await w.join([LINE, "--folder", "~/work/all"])).toBe(0);
    expect(w.config().spaces[0]?.path).toBe(`${HOME}/work/all`);
    for (const [folder, words] of [
      ["~/work", "~/work has files already."],
      ["~", "Your home folder cannot be a workspace."],
      ["~/.config/x", "is a hidden folder"],
    ] as const) {
      const other = new JoinWorld();
      other.fs.writeSync(`${HOME}/work/a`, "x");
      expect(await other.join([LINE, "--folder", folder])).toBe(1);
      expect(other.said).toContain(words);
      expect(other.hub1.calls).toEqual([]);
    }
  });

  it("does not fit: the hub hears how much room there is, and no request stays open", async () => {
    const w = new JoinWorld();
    w.fs.disk = { total: 40e9, free: 7e9 };
    expect(await w.join([LINE])).toBe(1);
    expect(w.said).toContain("does not fit on this disk");
    expect(w.hub1.calls[0]?.body).toMatchObject({ roomBytes: 1e9 });
    expect(w.hub1.requests).toEqual([]);
    w.fs.disk = null;
    expect(await w.join([LINE])).toBe(0);
    expect(w.hub1.calls[1]?.body).not.toHaveProperty("roomBytes");
  });

  it("fits on a big disk that is nearly full: 10 GB stay free there, and no share of it", async () => {
    const w = new JoinWorld();
    w.fs.disk = { total: 1e12, free: 42e9 };
    expect(await w.join([LINE])).toBe(0);
    expect(w.hub1.calls[0]?.body).toMatchObject({ roomBytes: 42e9 - DEFAULTS.diskReserveMaxBytes });
  });
});

describe("a computer that is set up", () => {
  it("says where it is, and changes nothing", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    const files = w.fs.allText();
    for (const argv of [[], ["my-workspace"], ["My Workspace"], [HOST], [LINE]]) {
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
    await w.join([LINE]);
    await w.fs.remove(DEV);
    const files = w.fs.allText();
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("This computer is in my-workspace, but its folder ~/dev is gone. Fix: put it back, or make a new one and your files come again: `mkdir ~/dev`");
    expect([w.fs.allText(), w.fs.isDir(DEV)]).toEqual([files, false]);
    w.fs.mkdirSync(DEV);
    expect(await w.join([])).toBe(0);
    expect(w.said).toContain("Nothing to do.");
  });

  it("was taken off: it joins again, into the folder it had, and is in the list once", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    w.fs.writeSync(`${DEV}/a.txt`, "mine");
    const [first] = w.hub1.joined();
    await takeOff(w);
    expect(await w.join([LINE])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: DEV }]);
    expect(w.fs.text(`${DEV}/a.txt`)).toBe("mine");
    expect(w.hub1.joined()).toMatchObject([{ name: "MacBook-Air", hello: true }]);
    expect(w.hub1.joined()[0]?.id).not.toBe(first?.id);
    // Its files are there, so nobody is told that they still come.
    expect(w.said).not.toContain("still downloading");
    w.noSecrets();
  });

  it("was taken off, and another folder has the old one's place: that one stays its own", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    await takeOff(w);
    await w.fs.rename(DEV, `${DEV}-old`);
    w.fs.writeSync(`${DEV}/client/plan.md`, "a client's");
    expect(await w.join([LINE])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${DEV}-2` }]);
    expect(w.said).toContain("~/dev has files already, and they stay as they are. Your workspace goes to ~/dev-2.");
    expect(w.fs.ops.filter((op) => op.includes(`${DEV}/`))).toEqual([]);
  });

  it("was taken off by a version that did not note which folder it was: one with files stays its own", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    await takeOff(w);
    w.fs.writeSync(`${DEV}/a.txt`, "mine");
    const { folder, ...record } = w.state() as { folder: { id?: string } };
    delete folder.id;
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...record, folder }));
    expect(await w.join([LINE])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${DEV}-2` }]);
  });

  it("made a hub of its own, was taken off and joins another one: the folder of the first stays its own", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    await takeOff(w);
    w.fs.writeSync(`${DEV}/a.txt`, "of the first hub");
    const record = w.state() as { bootstrap: { deploymentId: string } };
    record.bootstrap.deploymentId = "dep_01m9zn3d1c0000000000000009";
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify(record));
    expect(await w.join([LINE])).toBe(0);
    expect(w.config().spaces).toMatchObject([{ path: `${DEV}-2` }]);
  });

  it("made a hub of its own and never finished: init goes on with that", async () => {
    const w = new JoinWorld();
    w.fs.writeSync(`${HOME}/.lunafold/bin/lunafold`, "x");
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ version: 1, done: {}, router: { workerName: "a", host: "a.b", customDomain: false, deployedAt: 1 } }));
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("go on with it: `npx lunafold init`");
    expect(w.hub1.calls).toEqual([]);
  });

  it("is updated by init alone on this computer: no page opens and nothing is uploaded", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    w.publish("1.3.0");
    const restarts = w.launchdBootstraps;
    await w.init();
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toContain("1.3.0");
    expect(w.launchdBootstraps).toBe(restarts + 1);
    expect([w.cf.logins, w.cf.deployCalls.length, w.prompt.asked.length]).toEqual([0, 0, 0]);
    expect(w.config()).toMatchObject({ deviceId: w.hub1.joined()[0]?.id, spaces: [{ path: DEV }] });
  });
});

describe("init on a computer that joined", () => {
  it("that was removed sends it to join: it takes back no hub that another computer made", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    const [it] = w.hub1.joined();
    if (it !== undefined) it.revoked = true;
    await expect(w.init()).rejects.toMatchObject({ code: "hub_refuses", hint: "join it again: `npx lunafold join`" });
    expect([w.cf.logins, w.cf.deployCalls.length]).toEqual([0, 0]);
  });

  it("does not go on with a run that stopped before its key was kept", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
    const { done, ...record } = w.state() as { done: Record<string, number> };
    delete done.keychain;
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...record, done }));
    await expect(w.init()).rejects.toMatchObject({ code: "join_unfinished" });
    expect(w.cf.logins).toBe(0);
  });

  it("makes no second hub from here", async () => {
    const w = new JoinWorld();
    await w.join([LINE]);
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
    expect(await w.join([LINE])).toBe(0);
    expect(w.exec.ran).toEqual([view]);
    // This computer is in already: nothing comes because of this run.
    expect(await w.join([LINE])).toBe(0);
    expect(w.exec.ran).toEqual([view]);
  });
  it("is not counted while the hub does not see this computer: nothing comes then", async () => {
    Object.assign(process.stdout, { isTTY: true });
    const w = new JoinWorld();
    w.hub1.helloTakes = Number.POSITIVE_INFINITY;
    expect(await w.join([LINE])).toBe(0);
    expect(w.exec.ran).toEqual([]);
  });
  it("is not counted without a terminal, or for nobody who can press a key", async () => {
    const piped = new JoinWorld();
    Object.assign(process.stdout, { isTTY: false });
    expect(await piped.join([LINE])).toBe(0);
    Object.assign(process.stdout, { isTTY: true });
    const script = new JoinWorld();
    script.prompt.interactive = false;
    expect(await script.join([LINE])).toBe(0);
    expect([...piped.exec.ran, ...script.exec.ran]).toEqual([]);
  });
});

describe("the agents", () => {
  const agent = { kind: "claude", name: "Claude Code", command: "claude", version: "2.3.0", state: "signed_out", signIn: { program: "/bin/claude", args: ["auth", "login"] } } as const;
  it("one that is signed out opens its own sign-in, last", async () => {
    const w = new JoinWorld();
    w.firstLook = { complete: true, agents: [{ ...agent, signIn: { ...agent.signIn, args: [...agent.signIn.args] } }], folders: [] };
    expect(await w.join([LINE])).toBe(0);
    expect(w.exec.ran).toMatchObject([{ cmd: "/bin/claude", args: ["auth", "login"], opts: { inherit: true } }]);
    expect(w.launchdBootstraps).toBe(1);
    expect(w.said).toContain("Next: `cd ~/dev` and go on where you stopped.");
  });
  it("none: one line says so", async () => {
    const w = new JoinWorld();
    w.firstLook = { complete: true, agents: [], folders: [] };
    expect(await w.join([LINE])).toBe(0);
    expect(w.said).toContain("Claude Code is not here yet. Install it (");
  });
  it("its part that does not install is said, with the command for it", async () => {
    const w = new JoinWorld();
    w.npmFails = 2;
    expect(await w.join([LINE])).toBe(0);
    expect(w.said).toContain("install it: `npx lunafold init --adapter`");
    expect(w.said).toContain("Almost full: this computer is in my-workspace.");
    expect(w.hub1.joined()[0]?.hello).toBe(true);
  });
});

it("a statement of the fake hub is one of the contract", () => {
  expect(parseJoin("{}")).toBeNull();
});
