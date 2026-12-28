import { setImmediate as turn } from "node:timers/promises";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Ctx } from "../../src/context.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { consoleOutput } from "../../src/io/output.ts";
import { fitCode } from "../../src/lib/qr.ts";
import { connectPhone, nobodyConfirmed } from "../../src/run/phone.ts";
import type { FakeDeployment } from "../helpers/fake-cloud.ts";
import { scan } from "../helpers/scan.ts";
import { HOME, World } from "../helpers/world.ts";
import { terminalEnv } from "../terminal/env.ts";
import { terminalStream } from "../terminal/screen.ts";

const HUB = "https://lunafold-k3x9a2.you.workers.dev";
const STEP = "== 2 of 2 Your dashboard";
const OPENS = "It opens in your browser now. Confirm there with your fingerprint, face, screen lock or security key.";
const OPENS_ON_LINUX = "It opens in your browser now. Confirm there with a phone, a security key or a password manager.";
/** What a wait offers stays together on one line. */
const WAIT = ".. Waiting for you in the browser. Use\u00a0your\u00a0phone?\u00a0Press\u00a0Enter";
const OPEN = "Open this link on any device. Then confirm with your fingerprint, face or screen lock.";
const SCAN = "Or scan this with your phone:";
const CLOSED = ".. Waiting for you to confirm. Page\u00a0closed?\u00a0Press\u00a0Enter";
const NO_PHONE = ".. Waiting for you to confirm. No\u00a0phone?\u00a0Open\u00a0the\u00a0link\u00a0above";
const AGAIN = "That link ran out. Here is a new one.";
const NO_BROWSER = "No browser opened here.";
const HERE = "ok Connected: MacBook Pro, just now.";
const PHONE = "ok Your phone is connected: iPhone, just now.";
const NOT_YOU = "Not you? Run `npx lunafold --recover`";
const MINUTE = 60_000;

class Run {
  hub: FakeDeployment = {
    deploymentId: "dep_1", usedHashes: new Set(), admins: new Set(["lfa_1"]), devices: [], passkeys: [],
    setupCodes: [], enrollmentCodes: [], spaceId: "spc_1", spaceName: "dev", spaceDavName: "dev", bootstraps: [],
  };
  from: number;
  private due: { at: number; does: () => void }[] = [];

  private constructor(readonly w: World, readonly ctx: Ctx) {
    this.from = w.t;
    w.cf.workers.set("lunafold-k3x9a2", { config: { vars: { LUNAFOLD_ORIGIN: HUB } }, secrets: {}, deploys: 1 });
    w.router.deployments.set("lunafold-k3x9a2", this.hub);
    w.router.onSetupCode = () => undefined;
    ctx.session.adminToken = "lfa_1";
    ctx.state.router = { workerName: "lunafold-k3x9a2", host: "lunafold-k3x9a2.you.workers.dev", customDomain: false };
    ctx.io.clock.sleep = async (ms) => {
      w.t += ms;
      this.due.filter(({ at }) => at <= w.t).forEach(({ does }) => does());
      this.due = this.due.filter(({ at }) => at > w.t);
      await turn();
    };
  }
  /** A run whose hub is there and has no passkey yet. */
  static async start(): Promise<Run> {
    const w = new World();
    w.fs.mkdirSync(`${HOME}/.lunafold`);
    return new Run(w, await w.ctx());
  }
  /** Does it `ms` after the start of the wait. */
  after(ms: number, does: () => void): this {
    this.due.push({ at: this.from + ms, does });
    return this;
  }
  scan = (name = "iPhone") => void this.w.router.register(this.hub, name, "Safari");
  link = (n = 0) => `${HUB}/setup#code=${this.hub.setupCodes[n]?.code}`;
  /** A link as the screen shows it: as text that stays, and as a code under it. */
  code = (n = 0, waits = CLOSED) => [`${OPEN}\n${this.link(n)}`, SCAN, this.link(n), waits];
  enter = () => this.w.screen.press("enter");
  /** What a run leaves behind, whatever its end: no wait, nobody who hears keys. */
  left() {
    this.w.screen.check();
    return [this.w.screen.open, this.w.screen.press("enter")];
  }
}

describe("the dashboard", () => {
  it("opens in this computer's browser, and the last line says who confirmed", async () => {
    const r = await Run.start();
    r.after(3 * MINUTE, () => r.scan("MacBook Pro"));
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, HERE, NOT_YOU]);
    expect(r.w.dashboards).toEqual([r.link()]);
    expect(r.link()).toMatch(/\/setup#code=lfs_\d+$/);
    expect(r.w.screen.codes).toEqual([]);
    expect(r.w.state()).toMatchObject({ done: { passkey: r.w.t } });
    expect(r.w.t - r.from).toBeLessThanOrEqual(3 * MINUTE + DEFAULTS.cliPollIntervalMs);
    expect(r.w.prompt.asked).toEqual([]);
    expect(r.left()).toEqual([0, false]);
  });

  it("gets a new link when the time of the first is over. It is shown, and only Enter opens it in the browser", async () => {
    const r = await Run.start();
    r.after(12 * MINUTE, () => {
      expect(r.w.dashboards).toEqual([r.link(0)]);
      expect(r.enter()).toBe(true);
    }).after(14 * MINUTE, () => r.scan());
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, AGAIN, ...r.code(1), PHONE, NOT_YOU]);
    expect(r.link(1)).not.toBe(r.link(0));
    expect(r.w.dashboards).toEqual([r.link(0), r.link(1)]);
    expect(r.left()).toEqual([0, false]);
  });

  it("gets no new one when the first was used in its last second", async () => {
    const r = await Run.start();
    r.after(DEFAULTS.setupCodeTtlMs - 1, () => r.after(DEFAULTS.setupCodeTtlMs + 1, () => r.scan()));
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.hub.setupCodes).toHaveLength(1);
  });

  it("has its whole time when the hub's clock is far from this computer's", async () => {
    const r = await Run.start();
    r.w.router.onSetupCode = () => void r.hub.setupCodes.forEach((code) => (code.expiresAt = 0));
    const real = r.w.router.client.bind(r.w.router);
    r.ctx.io.router = (url) => {
      const client = real(url);
      return { ...client, createSetupCode: async (admin) => ({ ...(await client.createSetupCode(admin)), expiresAt: 0 }) };
    };
    r.after(9 * MINUTE, () => r.scan());
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.hub.setupCodes).toHaveLength(1);
  });

  // Few computers with Linux have a reader or a lock that a browser takes: there the first words name what can confirm.
  it.each([
    ["darwin", OPENS, ["Run the same command again. It goes on from here.", "What exists now: this computer's key in the Keychain."]],
    ["linux", OPENS_ON_LINUX, ["A phone, a security key or a password manager can confirm. Run the same command again when you have one.", "What exists now: this computer's key in ~/.lunafold."]],
  ] as const)("that nobody uses: after setupCodesMax links the run ends, one short of full (%s)", async (platform, first, last) => {
    const r = await Run.start();
    r.ctx.io.sys = { ...r.ctx.io.sys, platform };
    r.ctx.made?.add("token");
    expect(await connectPhone(r.ctx)).toBe("nobody");
    nobodyConfirmed(r.ctx);
    expect(r.w.out).toEqual([STEP, first, WAIT, AGAIN, ...r.code(1), AGAIN, ...r.code(2), "(almost full) nobody confirmed in the browser.", ...last]);
    expect(r.hub.setupCodes).toHaveLength(DEFAULTS.setupCodesMax);
    expect(r.w.dashboards).toHaveLength(1);
    expect(r.w.t - r.from).toBeGreaterThanOrEqual(DEFAULTS.setupCodesMax * DEFAULTS.setupCodeTtlMs);
    expect(r.ctx.state.done.passkey).toBeUndefined();
    expect(r.left()).toEqual([0, false]);
  });
});

describe("Enter", () => {
  it.each([
    ["the phone confirms", "iPhone", PHONE],
    ["the page in the browser is used all the same: its link still works", "MacBook Pro", HERE],
  ])("shows the same link, once, then opens its page again, and %s", async (_, name, last) => {
    const r = await Run.start();
    r.after(MINUTE, () => expect(r.w.screen.press("f")).toBe(false))
      .after(2 * MINUTE, () => expect([r.enter(), r.w.dashboards.length]).toEqual([true, 1]))
      .after(3 * MINUTE, () => expect([r.enter(), r.w.dashboards.length]).toEqual([true, 2]))
      .after(4 * MINUTE, () => r.scan(name));
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, ...r.code(), last, NOT_YOU]);
    expect(r.w.dashboards).toEqual([r.link(), r.link()]);
    expect(r.hub.setupCodes).toHaveLength(1);
    expect(r.left()).toEqual([0, false]);
  });

  it("where the window has no room for a code: the link alone", async () => {
    const r = await Run.start();
    r.w.screen.codeFits = false;
    r.after(MINUTE, r.enter).after(2 * MINUTE, () => r.scan());
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, `${OPEN}\n${r.link()}`, CLOSED, PHONE, NOT_YOU]);
    expect(r.left()).toEqual([0, false]);
  });
});

// Most windows have 24 rows. The code of a new account's link takes all but one of them.
describe("on the screen of a person without a phone, in a window of 24 rows", () => {
  const LINK = "https://lunafold-k3x9a2.lunafold-7q2m.workers.dev/setup#code=lfs_q3Zk9TnW8yLhR2vXbM5sJdPfG7aEuC4oKiQ1wNxYz6B";
  afterEach(() => void vi.useRealTimers().unstubAllEnvs());

  it.each([
    [80, true, "Waiting for you to confirm. Page closed? Press Enter"],
    [50, true, "Page closed? Press Enter"],
    [80, false, "Waiting for you to confirm. No phone? Open the link above"],
    [50, false, "No phone? Open the link above"],
  ])("and %i columns (a browser: %s): the code is whole, the line under it says how to go on, and the link stands above", async (columns, here, line) => {
    // No seconds in the line, however slow this computer is.
    vi.useFakeTimers({ toFake: ["Date"] });
    terminalEnv();
    const { screen, stream } = terminalStream(columns, 24);
    const r = await Run.start();
    const { router, browser } = r.ctx.io;
    r.ctx.io.out = consoleOutput(stream, stream, { fitCode });
    r.ctx.io.browser = { ...browser, here };
    r.ctx.io.router = (url) => ({ ...router(url), createSetupCode: async (admin) => ({ ...(await router(url).createSetupCode(admin)), url: LINK }) });
    let looked = 0;
    const look = () => {
      looked++;
      expect(screen.window()).toHaveLength(24);
      expect(scan(screen.window())).toBe(LINK);
      expect(screen.all().join("").split(LINK)).toHaveLength(looked + 1);
      expect(screen.window().at(-1)?.slice(4)).toBe(line);
    };
    if (here) r.after(MINUTE, r.enter);
    r.after(2 * MINUTE, look).after(12 * MINUTE, look).after(13 * MINUTE, () => r.scan("MacBook Pro"));
    expect(LINK).toHaveLength(108);
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(looked).toBe(2);
  });
});

describe("where no browser is", () => {
  it("the code is there at once, and Enter has no use", async () => {
    const r = await Run.start();
    r.ctx.io.browser = { ...r.ctx.io.browser, here: false };
    r.after(MINUTE, () => expect(r.enter()).toBe(false)).after(2 * MINUTE, () => r.scan());
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([STEP, ...r.code(0, NO_PHONE), PHONE, NOT_YOU]);
    expect(r.w.dashboards).toEqual([]);
    expect(r.left()).toEqual([0, false]);
  });

  it("and where no terminal is, the page opens and the code stands there too: nobody can press Enter", async () => {
    const r = await Run.start();
    r.w.prompt.interactive = false;
    r.after(MINUTE, () => r.scan("MacBook Pro"));
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([STEP, OPENS, ...r.code(0, NO_PHONE), HERE, NOT_YOU]);
    expect(r.w.dashboards).toEqual([r.link()]);
  });
});

describe("a browser that does not open", () => {
  /** The browser answers, all that it was asked, when the function that comes back is called. */
  const slow = (r: Run) => {
    const asked: ((opened: boolean) => void)[] = [];
    r.ctx.io.browser = { ...r.ctx.io.browser, openSecret: () => new Promise((resolve) => void asked.push(resolve)) };
    return () => asked.forEach((answer) => answer(false));
  };

  it.each<[string, (r: Run) => void]>([
    ["says no", (r) => void (r.w.browserWorks = false)],
    ["fails", (r) => void (r.ctx.io.browser = { ...r.ctx.io.browser, openSecret: () => Promise.reject(new Error("open: exit 1")) })],
  ])("and %s: the code is there at once", async (_, set) => {
    const r = await Run.start();
    set(r);
    r.after(MINUTE, () => expect(r.enter()).toBe(false)).after(2 * MINUTE, () => r.scan());
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, NO_BROWSER, ...r.code(0, NO_PHONE), PHONE, NOT_YOU]);
    expect(r.left()).toEqual([0, false]);
  });

  it("when Enter opens it again: the line under the code names no key any more, also under the next one", async () => {
    const r = await Run.start();
    r.after(MINUTE, r.enter)
      .after(2 * MINUTE, () => {
        r.w.browserWorks = false;
        expect(r.enter()).toBe(true);
      })
      .after(3 * MINUTE, () => expect(r.enter()).toBe(false))
      .after(12 * MINUTE, () => expect(r.enter()).toBe(false))
      .after(13 * MINUTE, () => r.scan());
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, ...r.code(), NO_BROWSER, NO_PHONE, AGAIN, ...r.code(1, NO_PHONE), PHONE, NOT_YOU]);
    expect(r.w.dashboards).toEqual([r.link(0), r.link(0)]);
    expect(r.left()).toEqual([0, false]);
  });

  it("and says so late: once, also when Enter has asked again, and after the end there is no word", async () => {
    const shown = await Run.start();
    const late = slow(shown);
    shown.after(MINUTE, shown.enter).after(1.5 * MINUTE, shown.enter).after(2 * MINUTE, late).after(3 * MINUTE, () => shown.scan());
    await connectPhone(shown.ctx);
    expect(shown.w.out).toEqual([STEP, OPENS, WAIT, ...shown.code(), NO_BROWSER, NO_PHONE, PHONE, NOT_YOU]);

    const over = await Run.start();
    const after = slow(over);
    over.after(MINUTE, () => over.scan("MacBook Pro"));
    await connectPhone(over.ctx);
    after();
    await turn();
    expect(over.w.out).toEqual([STEP, OPENS, WAIT, HERE, NOT_YOU]);
    expect(over.left()).toEqual([0, false]);
  });
});

describe("the hub, while the page waits", () => {
  const failing = (r: Run, e: ApiError, from: number, to: number) => {
    const real = r.w.router.client.bind(r.w.router);
    r.ctx.io.router = (url) => {
      const client = real(url);
      return {
        ...client,
        listPasskeys: async (admin) => {
          if (r.w.t - r.from > from && r.w.t - r.from < to) throw e;
          return client.listPasskeys(admin);
        },
      };
    };
  };

  it("may be away for a while: the wait goes on, without a word", async () => {
    const r = await Run.start();
    failing(r, new ApiError("router", 0, null, "fetch failed", true), MINUTE, 5 * MINUTE);
    r.after(2 * MINUTE, () => r.scan());
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.t - r.from).toBeGreaterThanOrEqual(5 * MINUTE);
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, PHONE, NOT_YOU]);
  });

  it("no longer takes this run's key: the wait ends with that error", async () => {
    const r = await Run.start();
    const e = new ApiError("router", 401, "unauthorized", "Router GET /v1/auth/passkeys: unauthorized", false);
    failing(r, e, MINUTE, Infinity);
    await expect(connectPhone(r.ctx)).rejects.toBe(e);
    expect(r.left()).toEqual([0, false]);
  });
});

describe("a passkey", () => {
  it("made on two devices in the same moment is one owner's: the hub's first is named, and nothing more is asked", async () => {
    const r = await Run.start();
    r.after(MINUTE, () => (r.scan("MacBook Pro"), r.scan("iPhone")));
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([STEP, OPENS, WAIT, HERE, NOT_YOU]);
    expect(r.left()).toEqual([0, false]);
  });
});

describe("a passkey that is there already", () => {
  it("needs no code: the line says whose it is, and since when", async () => {
    const r = await Run.start();
    r.w.t = new Date(2026, 11, 21, 8, 11).getTime();
    r.scan();
    r.w.t += 24 * 60 * MINUTE;
    // The hub gives no key once it has a passkey: it names the newest one.
    delete r.ctx.session.adminToken;
    expect(await connectPhone(r.ctx, r.hub.passkeys[0])).toBe("connected");
    expect(r.w.out).toEqual(["ok Your phone is connected: iPhone, since Dec 21, 08:11.", NOT_YOU]);
    expect(r.hub.setupCodes).toEqual([]);
    expect(r.w.state()).toMatchObject({ done: { passkey: r.w.t } });
    expect(r.left()).toEqual([0, false]);
  });

  it("is named without the question who it is when an earlier run has said it", async () => {
    const r = await Run.start();
    r.scan();
    delete r.ctx.session.adminToken;
    r.ctx.state.done.passkey = 1;
    await connectPhone(r.ctx, r.hub.passkeys[0]);
    expect(r.w.out).toEqual([expect.stringMatching(/^ok Your phone is connected: iPhone, since /)]);
  });

  it("keeps its name to one line, and it is no command", async () => {
    const r = await Run.start();
    r.after(MINUTE, () => r.scan("my\n\u001b[2Jiphone `rm -rf ~`\u202e"));
    await connectPhone(r.ctx);
    // Without its signs a sequence for the terminal is only text.
    expect(r.w.screen.shown(80)).toContain("  ✓ Your phone is connected: my [2Jiphone rm -rf ~, just now.");
  });

  it("keeps its name short", async () => {
    const r = await Run.start();
    r.after(MINUTE, () => r.scan("🌙".repeat(200)));
    await connectPhone(r.ctx);
    expect(r.w.out).toContain(`ok Connected: ${"🌙".repeat(DEFAULTS.deviceNameMaxChars)}, just now.`);
  });
});

describe("a dry run", () => {
  it("opens nothing and asks the hub for no link", async () => {
    const r = await Run.start();
    r.ctx.dryRun = true;
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual(["[dry run] would open your dashboard in the browser, and wait until you confirm there"]);
    expect(r.hub.setupCodes).toEqual([]);
  });
});
