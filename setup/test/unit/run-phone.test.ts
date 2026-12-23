import { setImmediate as turn } from "node:timers/promises";
import { describe, expect, it } from "vitest";
import type { Ctx } from "../../src/context.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError, type SetupError } from "../../src/errors.ts";
import { connectPhone, nobodyScanned } from "../../src/run/phone.ts";
import type { FakeDeployment } from "../helpers/fake-cloud.ts";
import { HOME, World } from "../helpers/world.ts";

const HUB = "https://lunafold-k3x9a2.you.workers.dev";
const SCAN = "Scan this with your camera, then use your face, fingerprint or screen lock. No phone here? Press Enter.";
const OPEN = "Open this link on your phone, then use your face, fingerprint or screen lock:";
const WAIT = ".. Waiting for your phone";
const AGAIN = "That code ran out. Here is a new one.";
const HERE = "Opened here: use your fingerprint or this computer's password.";
const PHONE = "ok Your phone is connected: iPhone, just now.";
const NOT_YOU = "Not you? Run `npx lunafold --recover`";
const MINUTE = 60_000;

class Run {
  hub: FakeDeployment = {
    deploymentId: "dep_1", usedHashes: new Set(), admins: new Set(["lfa_1"]), recoveryAdmins: new Set(), devices: [], passkeys: [], webSessions: [],
    appPasswords: [], setupCodes: [], enrollmentCodes: [], spaceId: "spc_1", spaceName: "dev", spaceDavName: "dev", bootstraps: [],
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
  /** A run whose hub is there and has no phone yet. */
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
  link = (n = 0) => this.w.screen.codes[n] ?? "";
  /** What a run leaves behind, whatever its end: no wait, nobody who hears keys. */
  left() {
    this.w.screen.check();
    return [this.w.screen.open, this.w.screen.press("enter")];
  }
}

describe("the code for the phone", () => {
  it("is shown, and the last line says who used it", async () => {
    const r = await Run.start();
    r.after(3 * MINUTE, () => r.scan());
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([SCAN, r.link(), WAIT, PHONE, NOT_YOU]);
    expect(r.link()).toMatch(/^https:\/\/lunafold-k3x9a2\.you\.workers\.dev\/setup#code=lfs_\d+$/);
    expect(r.w.state()).toMatchObject({ done: { passkey: r.w.t }, passkeyLinkShownAt: r.from });
    expect(r.w.t - r.from).toBeLessThanOrEqual(3 * MINUTE + DEFAULTS.cliPollIntervalMs);
    expect(r.w.browserOpened).toEqual([]);
    expect(r.w.prompt.asked).toEqual([]);
    expect(r.left()).toEqual([0, false]);
  });

  it("is a link where no code fits", async () => {
    const r = await Run.start();
    r.w.screen.codeFits = false;
    r.after(MINUTE, () => r.scan());
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([OPEN, r.link(), WAIT, PHONE, NOT_YOU]);
    expect(r.left()).toEqual([0, false]);
  });

  it("is a new one when its time is over", async () => {
    const r = await Run.start();
    r.after(14 * MINUTE, () => r.scan());
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([SCAN, r.link(0), WAIT, AGAIN, r.link(1), PHONE, NOT_YOU]);
    expect(r.link(1)).not.toBe(r.link(0));
    expect(r.left()).toEqual([0, false]);
  });

  it("is not a new one when it was used in its last second", async () => {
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

  it("nobody uses: after setupCodesMax codes the run ends, one short of full", async () => {
    const r = await Run.start();
    expect(await connectPhone(r.ctx)).toBe("nobody");
    nobodyScanned(r.ctx);
    expect(r.w.out).toEqual([
      SCAN, r.link(0), WAIT, AGAIN, r.link(1), AGAIN, r.link(2),
      "(almost full) nobody scanned the code.",
      "Run the same command again with your phone at hand.",
    ]);
    expect(r.hub.setupCodes).toHaveLength(DEFAULTS.setupCodesMax);
    expect(r.w.t - r.from).toBeGreaterThanOrEqual(DEFAULTS.setupCodesMax * DEFAULTS.setupCodeTtlMs);
    expect(r.ctx.state.done.passkey).toBeUndefined();
    expect(r.left()).toEqual([0, false]);
  });
});

describe("Enter", () => {
  it("opens the link here, says so once for each link, and names what connected by its name", async () => {
    const r = await Run.start();
    r.after(MINUTE, () => r.w.screen.press("enter"))
      .after(2 * MINUTE, () => r.w.screen.press("enter"))
      .after(3 * MINUTE, () => r.w.screen.press("f"))
      .after(12 * MINUTE, () => r.w.screen.press("enter"))
      .after(13 * MINUTE, () => r.scan("Mac"));
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual([SCAN, r.link(0), WAIT, HERE, AGAIN, r.link(1), HERE, "ok Connected: Mac, just now.", NOT_YOU]);
    expect(r.w.browserOpened).toEqual([r.link(0), r.link(0), r.link(1)]);
    expect(r.left()).toEqual([0, false]);
  });

  it.each<[string, (r: Run) => void, number]>([
    ["over SSH", (r) => void (r.ctx.io.browser = { ...r.ctx.io.browser, here: false }), 0],
    ["and no browser takes it", (r) => void (r.w.browserHere = false), 1],
    ["and the browser fails", (r) => void (r.ctx.io.browser = { here: true, open: () => Promise.reject(new Error("open: exit 1")) }), 0],
  ])("%s: the link is shown", async (_, set, opened) => {
    const r = await Run.start();
    set(r);
    r.after(MINUTE, () => r.w.screen.press("enter")).after(2 * MINUTE, () => r.scan());
    await connectPhone(r.ctx);
    expect(r.w.out).toEqual([SCAN, r.link(), WAIT, `${OPEN}\n${r.link()}`, PHONE, NOT_YOU]);
    expect(r.w.browserOpened).toHaveLength(opened);
    expect(r.left()).toEqual([0, false]);
  });
});

describe("the hub, while the code waits", () => {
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
    expect(r.w.out).toEqual([SCAN, r.link(), WAIT, PHONE, NOT_YOU]);
  });

  it("no longer takes this run's key: the wait ends with that error", async () => {
    const r = await Run.start();
    const e = new ApiError("router", 401, "unauthorized", "Router GET /v1/auth/passkeys: unauthorized", false);
    failing(r, e, MINUTE, Infinity);
    await expect(connectPhone(r.ctx)).rejects.toBe(e);
    expect(r.left()).toEqual([0, false]);
  });
});

describe("a passkey that is there already", () => {
  it("needs no code: the line says whose it is, and since when", async () => {
    const r = await Run.start();
    r.w.t = Date.UTC(2026, 11, 21, 8, 11);
    r.scan();
    r.w.t += 24 * 60 * MINUTE;
    expect(await connectPhone(r.ctx)).toBe("connected");
    expect(r.w.out).toEqual(["ok Your phone is connected: iPhone, since 2026-12-21 08:11:00 UTC.", NOT_YOU]);
    expect(r.hub.setupCodes).toEqual([]);
    expect(r.w.state()).toMatchObject({ done: { passkey: r.w.t } });
    expect(r.left()).toEqual([0, false]);
  });

  it("is a stop when the person said that it is not his", async () => {
    const r = await Run.start();
    r.scan();
    r.ctx.session.untrustedPasskeys = r.hub.passkeys.map((p) => p.passkeyId);
    const e = (await connectPhone(r.ctx).catch((x: unknown) => x)) as SetupError;
    expect(e).toMatchObject({ code: "passkey_not_deleted", hint: expect.stringContaining("run the same command again") });
    expect(r.w.out).toEqual([]);
    r.w.screen.output().fail({ what: e.message, fix: e.hint ?? "" });
    expect(r.left()).toEqual([0, false]);
  });

  it("keeps its name to one line, and it is no command", async () => {
    const r = await Run.start();
    r.after(MINUTE, () => r.scan("my\n\u001b[2Jiphone `rm -rf ~`\u202e"));
    await connectPhone(r.ctx);
    expect(r.w.out.at(-2)).toBe("ok Your phone is connected: my \u001b[2Jiphone rm -rf ~ \u202e, just now.");
    // The screen takes the rest out.
    expect(r.w.screen.shown(80)).toContain("  ✓ Your phone is connected: my iphone rm -rf ~ , just now.");
  });
});
