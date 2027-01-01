// Setup's Cloudflare part with the fakes (config.md §4 and §7): the sign-in and every way it ends, the account, the hub that
// is or is not in it, its storage and its address, and what a run that was cut leaves behind. It asks no question. The
// program behind the sign-in is tested as a real process in unit/wrangler.test.ts.
import { createHash } from "node:crypto";
import { beforeEach, describe, expect, it } from "vitest";
import { HAS } from "../../src/commands.ts";
import { SIGN_IN_PERMISSIONS } from "../../src/constants.ts";
import { type Ctx, persist } from "../../src/context.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import type { SignInEnd } from "../../src/io/types.ts";
import { dropTempDir, liveTempDirs } from "../../src/lib/temp.ts";
import { background } from "../../src/run/background.ts";
import type { SetupState } from "../../src/state.ts";
import { cloudflareSignIn, endLeftSignIns, endSignIn } from "../../src/steps/cloudflare.ts";
import { runAdapter, runInit } from "../../src/steps/init.ts";
import { hubInAccount } from "../../src/steps/router-host.ts";
import { ACCOUNT_ID, cfError } from "../helpers/fake-cloud.ts";
import { FakeFs } from "../helpers/fake-fs.ts";
import { HOME, INSTALL_SH, PKG, TMP, World } from "../helpers/world.ts";

const LINK = "https://dash.cloudflare.com/oauth2/fake-sign-in";
const DEVICE_LINK = "https://dash.cloudflare.com/oauth2/device?user_code=WXYZ-1234";
const PAGE = "Your hub runs in your own account there. Your browser opens now: sign in or sign up, then choose Allow.";
/** Where this computer knows the account already. */
const PAGE_AGAIN = PAGE.replace("sign in or sign up", "sign in");
const WAIT = ".. Waiting for Allow in your browser";
/** Held together: it stays in a small window too. */
const CLOSED = "Page\u00a0closed?\u00a0Press\u00a0Enter";
const LOOKS = ".. Looking at your account";
const READY = ".. Getting your hub ready";
const R2_PAGE = `https://dash.cloudflare.com/${ACCOUNT_ID}/r2/overview`;
const AGAIN = "run the same command again.";
const GOES_ON = "run the same command again. It goes on from here.";

/** A computer that adds no server: nearly all that is left of a run is its Cloudflare part. */
const computer = (setUp: (w: World) => void = () => undefined): World => {
  const w = new World();
  setUp(w);
  return w;
};

/** Another computer, whose person signs in to the same account. */
const another = (w: World): World => {
  const w2 = computer();
  w2.cf = Object.assign(w.cf, { fs: w2.fs });
  w2.router = w.router;
  // It draws other names than the first one.
  for (let n = 0; n < 50; n++) w2.io().random.bytes(1);
  return w2;
};

/** What setup says where it stops. */
const stopOf = (run: Promise<unknown>) =>
  run.then(
    () => "it did not stop",
    (e: unknown) => {
      if (!(e instanceof SetupError)) throw e;
      return { code: e.code, what: e.message, why: e.why, fix: e.hint };
    },
  );

/** What stands under a step's title. */
const under = (w: World, title: string): string[] => {
  const from = w.out.lastIndexOf(`== ${title}`) + 1;
  const length = w.out.slice(from).findIndex((l) => l.startsWith("== "));
  return w.out.slice(from, length < 0 ? undefined : from + length);
};

/** What setup says at Cloudflare before it makes the hub. */
const atCloudflare = (w: World): string[] => {
  const lines = under(w, "1 of 2 Cloudflare");
  const hub = lines.findIndex((l) => l.startsWith(".. Making your hub"));
  return lines.slice(0, hub < 0 ? undefined : hub);
};
/** Without a terminal nothing is made unless the command line says that it is meant. */
const MEANT = ["--device-name", "Studio"];

/** What a line says without addresses and commands, and the words that no person should have to read. */
const plain = (line: string) => line.replace(/`[^`]*`|\S+\.(?:com|dev)\S*|Workers Paid/g, "");
const CODE_WORDS = /\b(?:router|worker|bucket|space|daemon|adapter|token|chat|beta|planned|self-hosted|experimental)s?\b|[\u2013\u2014]/i;

/** Never in the temporary folder: that one can lie in the linked folder. */
const FOLDER = `${HOME}/.lunafold/lunafold-cf-`;
const signInFolders = (w: World) => [...w.fs.dirs.keys(), ...w.fs.files.keys()].filter((p) => p.includes("/lunafold-cf-"));

/** The sign-in alone and its end, with what this computer's record holds already. */
async function signIn(w: World, args: string[] = [], record: Partial<SetupState> = {}): Promise<Ctx> {
  w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
  const ctx = await w.ctx(args);
  Object.assign(ctx.state, record);
  try {
    await cloudflareSignIn(ctx, background(ctx));
    await endSignIn(ctx);
  } finally {
    await ctx.exit?.run();
  }
  return ctx;
}

beforeEach(() => {
  HAS.join = false;
});

describe("the sign-in", () => {
  it("opens Cloudflare's page once, in a folder of its own, asks nothing, and is over before the last wait", async () => {
    const w = computer();
    let folder: { mode: number | undefined; files: string[] } | undefined;
    w.cf.onLogin = () => {
      const { home } = w.cf.wranglerInits.at(-1) ?? {};
      folder = { mode: w.fs.dirs.get(home ?? ""), files: signInFolders(w) };
      expect(folder.files).toEqual([home]);
    };
    let liveAtTheEnd: number | undefined;
    w.screen.onWait = (words) => {
      if (words.startsWith("Waiting for your hub to see")) liveAtTheEnd = w.cf.live.size;
    };
    await w.init();
    expect(folder?.mode).toBe(0o700);
    expect(atCloudflare(w)).toEqual([PAGE, WAIT, `${WAIT}. ${CLOSED}`, LOOKS, "ok Signed in: Owner's Account.", READY, LOOKS]);
    expect(w.browserOpened).toEqual([LINK]);
    expect(w.cf.asked).toEqual([{ permissions: SIGN_IN_PERMISSIONS, way: "browser" }]);
    expect(SIGN_IN_PERMISSIONS as readonly string[]).not.toContain("billing:write");
    expect([w.cf.logins, w.cf.logouts, w.cf.live.size, liveAtTheEnd]).toEqual([1, 1, 0, 0]);
    expect(signInFolders(w)).toEqual([]);
    expect(w.cf.wranglerInits.every((o) => o.apiToken === null && o.home?.startsWith(FOLDER))).toBe(true);
    // Not about the account, the hub, its name, its storage or its plan, nor about anything else.
    expect(w.prompt.asked).toEqual([]);
    // It ended as it should, so nobody has to read about it.
    expect(w.output()).not.toMatch(/ended the Cloudflare sign-in|could not be reached/);
  });

  it("a network that fails right after Allow costs no second click; one that stays away is said, and Enter asks again", async () => {
    const failing = (times: number) =>
      computer((x) => {
        const wrangler = x.cf.wrangler.bind(x.cf);
        let left = times;
        x.cf.wrangler = (opts) => ({
          ...wrangler(opts),
          whoami: () => (left-- > 0 ? Promise.reject(new SetupError("wrangler_failed", "Cloudflare's tool failed.", undefined, { why: "fetch failed" })) : wrangler(opts).whoami()),
        });
      });
    const w = failing(2);
    await signIn(w);
    expect([w.cf.logins, w.out.filter((l) => l.startsWith("x "))]).toEqual([1, []]);
    const away = failing(DEFAULTS.setupHttpAttempts);
    away.onTrouble = () => "enter";
    await signIn(away);
    expect(away.cf.logins).toBe(1);
    expect(away.output()).toContain("Cloudflare did not answer.");
  });

  it("an account that was made meanwhile is looked for with a line that says so, however long the network takes", async () => {
    const w = computer((x) => {
      x.cf.accounts = [];
      const wrangler = x.cf.wrangler.bind(x.cf);
      let left = 0;
      x.cf.wrangler = (opts) => ({
        ...wrangler(opts),
        whoami: () => (left-- > 0 ? Promise.reject(new SetupError("wrangler_failed", "Cloudflare's tool failed.")) : wrangler(opts).whoami()),
      });
      x.onTrouble = () => {
        x.cf.accounts = [{ id: ACCOUNT_ID, name: "Owner's Account" }];
        left = 3;
        return "enter";
      };
    });
    await signIn(w);
    expect(w.cf.logins).toBe(1);
    expect(w.out.slice(-2)).toEqual([LOOKS, "ok Signed in: Owner's Account."]);
    w.screen.check();
  });

  it("says what Enter does from the eighth second on, and Enter opens the same link again", async () => {
    const w = computer();
    const started = w.t;
    let said: number | undefined;
    w.cf.onLogin = async () => {
      expect(w.out.at(-1)).toBe(WAIT);
      await new Promise((r) => setImmediate(r));
      if (w.out.at(-1) === `${WAIT}. ${CLOSED}`) said = w.t - started;
      w.screen.press("enter");
    };
    await signIn(w);
    expect(said).toBe(8000);
    expect(w.browserOpened).toEqual([LINK, LINK]);
    expect(w.cf.logins).toBe(1);
  });

  it("gives the link where no browser takes it", async () => {
    const w = computer((x) => (x.browserWorks = false));
    w.cf.onLogin = () => new Promise((r) => setImmediate(r));
    await signIn(w);
    expect(w.out).toContain(`Open this link in your browser:\n${LINK}`);
  });

  it("without a terminal the line does not speak of a key", async () => {
    const w = computer((x) => (x.prompt.interactive = false));
    w.cf.onLogin = () => new Promise((r) => setImmediate(r));
    await signIn(w);
    expect(w.out).toEqual([".. Getting Cloudflare's sign-in ready (17 MB)", PAGE, WAIT, LOOKS, "ok Signed in: Owner's Account."]);
  });

  const didNot = "The Cloudflare sign-in did not finish.";
  const ends: [string, SignInEnd, string, string | undefined, string][] = [
    ["nobody chose Allow in time", { end: "timed_out" }, didNot, "nobody chose Allow in the browser, and its page waits 2 minutes.", "press Enter to open the page again."],
    ["access was refused", { end: "refused" }, "Cloudflare did not allow access.", undefined, "press Enter to try again, and choose Allow."],
    [
      "its port is in use",
      { end: "port_in_use" },
      "The sign-in could not start: port 8976 on this Mac is in use.",
      "another Cloudflare sign-in may be waiting in another window.",
      "finish or close it, then press Enter.",
    ],
    ["it failed for another reason", { end: "failed", status: 1, why: "fetch failed" }, "The Cloudflare sign-in did not work.", "fetch failed", "press Enter to try again."],
    ["it failed without a word", { end: "failed", status: 7, why: null }, "The Cloudflare sign-in did not work.", undefined, "press Enter to try again."],
  ];
  it.each(ends)("%s: says so, and Enter tries again with a new sign-in", async (_what, end, what, why, fix) => {
    const w = computer();
    w.cf.loginEnds = [end, end];
    const folders: string[] = [];
    w.cf.onLogin = () => void folders.push(...signInFolders(w));
    w.onTrouble = () => {
      // The one before is over: its folder is gone, and nothing of it lives.
      expect([signInFolders(w), w.cf.live.size]).toEqual([[], 0]);
      return "enter";
    };
    await w.init();
    const told = [`x ${what}`, ...(why === undefined ? [] : [`Why: ${why}`]), `Fix: ${fix}`];
    const lines = atCloudflare(w).filter((l) => !l.startsWith(".."));
    expect(lines).toEqual([PAGE, ...told, ...told, "ok Signed in: Owner's Account."]);
    expect([w.cf.logins, w.cf.logouts, w.cf.live.size]).toEqual([3, 3, 0]);
    expect(new Set(folders).size).toBe(folders.length);
    expect(w.cf.workers.size).toBe(1);
  });

  it.each(ends)("%s: without a terminal, and where its input ends, it is a stop", async (_what, end, what, why) => {
    for (const interactive of [true, false]) {
      const w = computer((x) => (x.prompt.interactive = interactive));
      w.cf.loginEnds = [end];
      expect(await stopOf(w.init(interactive ? [] : MEANT))).toEqual({ code: "cloudflare_auth_failed", what, why, fix: AGAIN });
      expect([w.cf.logins, w.cf.live.size, signInFolders(w), w.cf.calls]).toEqual([1, 0, [], ["reached"]]);
    }
  });

  it("without a browser here: the link with its code in it, to open or to scan on any device", async () => {
    const w = computer((x) => (x.browserHere = false));
    w.cf.loginEnds = [{ end: "timed_out" }];
    w.onTrouble = () => "enter";
    await w.init();
    // Where nothing moves on the screen, a line under the code would push the top of the code out of the window.
    const shown = [
      "Check that Cloudflare's page shows WXYZ-1234. It works for 5 minutes.",
      `Open this link on any device, or scan it with your phone:\n${DEVICE_LINK}`,
      DEVICE_LINK,
      ".. Waiting for Allow on Cloudflare's page",
    ];
    expect(atCloudflare(w)).toEqual([
      "Your hub runs in your own account there.",
      ...shown,
      `x ${didNot}`,
      "Why: the link works for 5 minutes, and nobody chose Allow.",
      "Fix: press Enter for a new link.",
      ...shown,
      LOOKS,
      "ok Signed in: Owner's Account.",
      READY,
      LOOKS,
    ]);
    expect(w.cf.asked.map((a) => a.way)).toEqual(["device", "device"]);
    expect(w.browserOpened).toEqual([]);
  });

  it("a sign-in without an account: Enter looks again, with the same sign-in", async () => {
    const w = computer((x) => (x.cf.accounts = []));
    let times = 0;
    w.onTrouble = (what) => {
      expect(what).toBe("This Cloudflare sign-in has no account.");
      if (++times === 2) w.cf.accounts = [{ id: ACCOUNT_ID, name: "New one" }];
      return "enter";
    };
    await signIn(w);
    expect(w.out).toContain("Fix: make one at dash.cloudflare.com, then press Enter.");
    // Nothing was there the first time, so the page opened again: the person may be somebody else at Cloudflare now.
    expect([times, w.cf.logins, w.cf.live.size]).toEqual([2, 2, 0]);
    expect(w.out.at(-1)).toBe("ok Signed in: New one.");
  });

  it("without the right to list accounts it is the permission that is missing, not the account", async () => {
    const w = computer((x) => (x.cf.accounts = []));
    w.cf.granted = [];
    w.onTrouble = (what) => {
      expect(what).toBe("Cloudflare's page left out a permission that setup needs.");
      w.cf.granted = SIGN_IN_PERMISSIONS;
      w.cf.accounts = [{ id: ACCOUNT_ID, name: "Mine" }];
      return "enter";
    };
    await signIn(w);
    expect([w.cf.logins, w.cf.logouts, w.out.at(-1)]).toEqual([2, 2, "ok Signed in: Mine."]);
  });

  it.each(["10000", "9109"])("a permission that was left out: only a refused call says so (code %s), and Enter signs in again", async (code) => {
    const w = computer();
    w.cf.granted = SIGN_IN_PERMISSIONS.filter((p) => p !== "workers_scripts:write" && p !== "ai:write");
    w.cf.refuse("listWorkers", cfError(403, code, "Authentication error"));
    w.onTrouble = () => {
      // Nothing turns under the words while the person reads them.
      expect(w.screen.turns).toBe("");
      w.cf.granted = SIGN_IN_PERMISSIONS;
      return "enter";
    };
    await w.init(["--verbose"]);
    expect(atCloudflare(w).filter((l) => !l.startsWith(".."))).toEqual([
      PAGE,
      "ok Signed in: Owner's Account.",
      "x Cloudflare's page left out a permission that setup needs.",
      "Why: one of its boxes was not ticked.",
      "Fix: press Enter to sign in again, and keep every box ticked.",
      PAGE_AGAIN,
      "ok Signed in: Owner's Account.",
    ]);
    expect(w.screen.programs.filter(({ name }) => name === "Cloudflare")).toEqual([{ name: "Cloudflare", text: "permissions that were left out: workers_scripts:write, ai:write" }]);
    expect([w.cf.logins, w.cf.logouts, w.cf.live.size, w.cf.workers.size]).toEqual([2, 2, 0, 1]);
  });

  it("a permission that was left out and is not needed holds up nothing", async () => {
    const w = computer();
    w.cf.granted = SIGN_IN_PERMISSIONS.filter((p) => p !== "ai:write");
    // Storage that is off is an answer, also with status 403, and no refusal.
    w.cf.notEntitled = 2;
    await w.init(["--storage", "r2"]);
    expect([w.cf.logins, w.cf.workers.size]).toEqual([1, 1]);
    expect(w.out).toContain("ok R2 is on.");
  });

  it("a refusal with every permission there is the error that it is", async () => {
    const w = computer();
    const refused = cfError(403, "10000", "Authentication error");
    w.cf.refuse("listWorkers", refused, 99);
    await expect(w.init()).rejects.toBe(refused);
    expect([w.cf.logins, w.cf.live.size, w.cf.workers.size]).toEqual([1, 0, 0]);
  });

  it("an email that is not confirmed: Enter asks the refused call again, not the whole sign-in", async () => {
    const w = computer();
    const unconfirmed = new ApiError("cloudflare", 403, null, "list the Workers: workers.api.error.email_verification_required", false);
    w.cf.refuse("listWorkers", unconfirmed, 2);
    let times = 0;
    w.onTrouble = (what) => {
      expect(what).toBe("Cloudflare wants you to confirm your email first.");
      times++;
      return "enter";
    };
    await w.init();
    expect(w.out).toContain("Fix: open the email from Cloudflare, click its link, then press Enter.");
    expect([times, w.cf.logins, w.cf.workers.size]).toEqual([2, 1, 1]);

    const stops = computer((x) => (x.prompt.interactive = false));
    stops.cf.refuse("listWorkers", unconfirmed);
    expect(await stopOf(stops.init(MEANT))).toEqual({
      code: "cloudflare_email_unconfirmed",
      what: "Cloudflare wants you to confirm your email first.",
      why: undefined,
      fix: AGAIN,
    });
  });

  it("the same said by the upload", async () => {
    const w = computer();
    const deploy = new SetupError("wrangler_failed", "it failed", undefined, { why: "Please verify your account's email address and try again." });
    const wrangler = w.cf.wrangler.bind(w.cf);
    let failed = false;
    w.cf.wrangler = (o) => {
      const real = wrangler(o);
      return {
        ...real,
        deploy: async (a) => {
          if (failed) return real.deploy(a);
          failed = true;
          throw deploy;
        },
      };
    };
    w.onTrouble = () => "enter";
    await w.init();
    expect(w.out).toContain("x Cloudflare wants you to confirm your email first.");
    expect([w.cf.logins, w.worker().deploys]).toEqual([1, 1]);
  });

  it("a sign-in that ran out in the middle is read once more, and no page opens", async () => {
    const w = computer();
    w.screen.onWait = (words) => {
      if (words === "Looking at your account") for (const login of w.cf.live) w.cf.ranOut.add(login);
    };
    await w.init();
    expect([w.cf.logins, w.cf.logouts, w.cf.live.size]).toEqual([1, 1, 0]);
    expect(w.cf.workers.size).toBe(1);
  });

  it("so is one that Cloudflare refuses in other words", async () => {
    const w = computer();
    const api = w.cf.api.bind(w.cf);
    let refused = false;
    w.cf.api = (token) => ({
      ...api(token),
      listWorkers: async (id) => {
        if (refused) return api(token).listWorkers(id);
        refused = true;
        w.cf.ranOut.add(token);
        throw cfError(403, "10000", "Authentication error");
      },
    });
    await w.init();
    expect([w.cf.logins, w.cf.workers.size]).toEqual([1, 1]);
  });

  it("a sign-in in the middle that opens another account is a stop until the right one is there", async () => {
    const w = computer();
    w.cf.renews = false;
    const { accounts } = w.cf;
    let ranOut = false;
    w.screen.onWait = (words) => {
      if (words !== READY.slice(3) || ranOut) return;
      ranOut = true;
      for (const login of w.cf.live) w.cf.ranOut.add(login);
      w.cf.accounts = [{ id: "b".repeat(32), name: "Another" }];
    };
    w.onTrouble = (what) => {
      expect(what).toBe("Your hub is in another Cloudflare account: Owner's Account.");
      w.cf.accounts = accounts;
      return "enter";
    };
    await w.init();
    expect([w.cf.logins, w.cf.live.size, w.worker().config.account_id]).toEqual([3, 0, ACCOUNT_ID]);
  });

  it("when it cannot be renewed, the person signs in again, and the run goes on in the same account", async () => {
    const w = computer();
    w.cf.renews = false;
    let ranOut = false;
    w.screen.onWait = (words) => {
      if (words !== READY.slice(3) || ranOut) return;
      ranOut = true;
      for (const login of w.cf.live) w.cf.ranOut.add(login);
      // The next sign-in could open another account too; this run has begun in the first one.
      w.cf.accounts = [{ id: "b".repeat(32), name: "Another" }, ...w.cf.accounts];
    };
    await w.init();
    expect(w.out.filter((l) => l === PAGE || l === PAGE_AGAIN)).toEqual([PAGE, PAGE_AGAIN]);
    expect([w.cf.logins, w.cf.logouts, w.cf.live.size]).toEqual([2, 2, 0]);
    expect(w.worker().config.account_id).toBe(ACCOUNT_ID);
  });

  it("waits and tries again after 429 and 5xx, as every call does", async () => {
    const w = computer((x) => x.cf.put("shop"));
    w.cf.refuse("listWorkers", new ApiError("cloudflare", 429, null, "slow down", true, 7000));
    w.cf.refuse("workerSettings", cfError(503, "0", "busy", true)).refuse("getBucket", cfError(502, "0", "bad gateway", true), 2);
    const started = w.t;
    await w.init();
    expect(w.t - started).toBeGreaterThanOrEqual(7000);
    expect(w.cf.workers.size).toBe(2);
  });
});

describe("CLOUDFLARE_API_TOKEN", () => {
  const withToken = (setUp: (w: World) => void = () => undefined) =>
    computer((w) => {
      w.env.CLOUDFLARE_API_TOKEN = "cfut_scoped_for_tests";
      setUp(w);
    });

  it("no page, no folder, nothing to end; and it is written nowhere", async () => {
    const w = withToken();
    await w.init(["--verbose"]);
    expect(atCloudflare(w)).toEqual(["ok Signed in with CLOUDFLARE_API_TOKEN: Owner's Account.", READY, LOOKS]);
    expect([w.cf.logins, w.cf.logouts, w.browserOpened]).toEqual([0, 0, []]);
    expect(w.fs.ops.filter((o) => o.includes("lunafold-cf-"))).toEqual([]);
    expect(w.fs.allText()).not.toContain("cfut_");
    expect(w.output() + JSON.stringify(w.screen.programs)).not.toContain("cfut_");
  });

  const refused = {
    code: "cloudflare_auth_failed",
    what: "Cloudflare did not accept CLOUDFLARE_API_TOKEN.",
    why: undefined,
    fix: "set one that works, or unset it: setup then signs in in your browser.",
  };
  it("one that Cloudflare refuses is a stop, at the start and in the middle", async () => {
    const w = withToken((x) => (x.cf.apiToken = "refused"));
    expect(await stopOf(w.init())).toEqual(refused);
    const later = withToken();
    later.cf.refuse("listWorkers", cfError(401, "10000", "Authentication error"));
    expect(await stopOf(later.init())).toEqual(refused);
    expect([w.cf.logins, later.cf.logins]).toEqual([0, 0]);
  });

  it("one that may not list accounts works in the account that is named or known", async () => {
    const mayNotList = () => withToken((x) => (x.cf.apiToken = "may not list"));
    const w = mayNotList();
    await w.init(["--account-id", ACCOUNT_ID]);
    expect(w.out).toContain(`ok Signed in with CLOUDFLARE_API_TOKEN: ${ACCOUNT_ID}.`);
    // The next one that needs the account knows it, with the name that the record has.
    w.fs.writeSync(
      `${HOME}/.lunafold/setup-state.json`,
      JSON.stringify({ ...w.state(), cloudflare: { ...(w.state().cloudflare as object), accountName: "Owner's Account" } }),
      0o600,
    );
    w.publish("1.3.0");
    await w.init();
    expect(w.out).toContain("ok Signed in with CLOUDFLARE_API_TOKEN: Owner's Account.");
    expect(await stopOf(mayNotList().init())).toEqual({
      code: "cloudflare_account_unknown",
      what: "Cannot list your Cloudflare accounts.",
      why: undefined,
      fix: "name yours: `npx lunafold init --account-id <id>`",
    });
  });

  it("one for another account than this computer's hub is a stop", async () => {
    const w = computer();
    await w.init();
    w.env.CLOUDFLARE_API_TOKEN = "cfut_scoped_for_tests";
    w.cf.accounts = [{ id: "b".repeat(32), name: "Another" }];
    w.publish("1.3.0");
    expect(await stopOf(w.init())).toEqual({
      code: "cloudflare_account_changed",
      what: "Your hub is in another Cloudflare account: Owner's Account.",
      why: "this one cannot open it.",
      fix: "set a CLOUDFLARE_API_TOKEN that can open it, or unset it: setup then signs in in your browser.",
    });
  });
});

describe("the end of the sign-in", () => {
  /** The files of the person's own wrangler, in both places where it looks. */
  const own = [`${HOME}/.wrangler/config/default.toml`, `${HOME}/Library/Preferences/.wrangler/config/default.toml`, `${HOME}/.config/.wrangler/logs/1.log`];
  const ownFiles = (w: World) => own.map((p) => [p, w.fs.text(p), w.fs.files.get(p)?.mode]);

  it("the login of the person's own wrangler stays byte for byte, and is never read", async () => {
    const w = computer((x) => (x.env.XDG_CONFIG_HOME = `${HOME}/.config`));
    for (const [i, path] of own.entries()) w.fs.writeSync(path, `oauth_token = "their-own-${i}"\n`, 0o600);
    const before = ownFiles(w);
    const read: string[] = [];
    for (const method of ["readText", "readBytes", "stat", "lstat", "readdir"] as const) {
      const real = w.fs[method].bind(w.fs) as (path: string) => Promise<never>;
      w.fs[method] = (path: string) => {
        read.push(path);
        return real(path);
      };
    }
    await w.init();
    expect(ownFiles(w)).toEqual(before);
    expect(read.filter((p) => p.includes(".wrangler"))).toEqual([]);
    expect(w.fs.ops.filter((o) => o.includes(".wrangler"))).toEqual([]);
    expect(w.output()).not.toContain("their-own");
  });

  const stops: [string, (w: World) => void, string[]?][] = [
    ["a stop at the account's hub", (w) => w.cf.put("mine", { LUNAFOLD_ORIGIN: "https://mine.owner.workers.dev" }), ["--plan", "free"]],
    ["an upload that failed", (w) => (w.cf.failDeploys = 99)],
    ["an error of setup's own", (w) => w.cf.refuse("getBucket", new TypeError("a bug"))],
  ];
  it.each(stops)("ends it after %s, and says so", async (_what, break_, args = []) => {
    const w = computer(break_);
    await expect(w.init(args)).rejects.toThrow();
    expect([w.cf.logins, w.cf.logouts, w.cf.live.size, signInFolders(w)]).toEqual([1, 1, 0, []]);
    expect(w.out.at(-1)).toBe("Setup ended the Cloudflare sign-in it made.");
  });

  it("a program that cannot be installed is a stop before anybody signs in", async () => {
    const w = computer((x) => x.downloads.clear());
    await expect(w.init()).rejects.toThrow("Lunafold's program could not be installed.");
    expect([w.cf.logins, w.browserOpened, w.cf.calls]).toEqual([0, [], []]);
  });

  /** A run that a signal ends when `when` says: its exit work runs while the run is where it is. */
  async function signalled(w: World, when: (stop: () => void) => void): Promise<void> {
    const ctx = await w.ctx();
    // The run itself stays where it is, as in main.ts, where the process ends with the exit work.
    await new Promise<void>((over, failed) => {
      when(() => void ctx.exit?.run().then(over, failed));
      runInit(ctx).then(() => failed(new Error("no signal came")), () => undefined);
    });
    expect([w.cf.live.size, signInFolders(w)]).toEqual([0, []]);
  }

  it("a signal ends it while Cloudflare's page is open", async () => {
    const w = computer();
    w.cf.loginEnds = ["waits"];
    let before: string[] | undefined;
    const stopAll = w.exec.exec.stopAll.bind(w.exec.exec);
    w.exec.exec.stopAll = async () => {
      before ??= signInFolders(w);
      return stopAll();
    };
    await signalled(w, (stop) => (w.cf.onLogin = stop));
    // The program that waits for Allow is gone before its folder is.
    expect(before).toHaveLength(1);
    expect(w.cf.calls).toEqual(["reached"]);
    // There was no sign-in yet that could be ended.
    expect(w.output()).not.toContain("Setup ended the Cloudflare sign-in it made.");
  });

  it.each(["Looking at your account", "Making your hub."])("a signal ends it during `%s`", async (words) => {
    const w = computer();
    await signalled(w, (stop) => (w.screen.onWait = (said) => void (said === words && stop())));
    expect(w.out.filter((l) => l === "Setup ended the Cloudflare sign-in it made.")).toHaveLength(1);
  });

  it("may run twice, also at the same time", async () => {
    const w = computer();
    w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
    const ctx = await w.ctx();
    await cloudflareSignIn(ctx, background(ctx));
    expect(w.cf.live.size).toBe(1);
    await Promise.all([endSignIn(ctx), endSignIn(ctx, true)]);
    await endSignIn(ctx, true);
    expect([w.cf.live.size, signInFolders(w), ctx.session]).toEqual([0, [], {}]);
    expect(w.out.filter((l) => l === "Setup ended the Cloudflare sign-in it made.")).toHaveLength(1);
  });

  it("when Cloudflare does not hear it, the folder goes all the same, and one line says so", async () => {
    const w = computer((x) => (x.cf.deaf = true));
    await w.init();
    expect(signInFolders(w)).toEqual([]);
    expect(w.out.filter((l) => l.startsWith("Cloudflare could not be told"))).toEqual([
      "Cloudflare could not be told that setup's sign-in ended. It is deleted from this computer.",
    ]);
  });

  it("a folder that cannot be deleted is named, and stops nothing", async () => {
    const w = computer();
    w.cf.onLogin = () => void w.fs.fault("remove", w.cf.wranglerInits.at(-1)?.home ?? "", "EPERM");
    await w.init();
    const [folder] = signInFolders(w);
    expect(w.out).toContain(`! Setup's Cloudflare sign-in could not be deleted. Delete this folder: ${folder}`);
    expect(w.cf.live.size).toBe(0);
    expect(w.state().done).toMatchObject({ trust: expect.any(Number) });
  });

  it("the next run ends a sign-in that a killed one left, and touches nothing that is not surely setup's", async () => {
    for (const command of [runInit, runAdapter]) {
      const w = await computer().haveTool();
      const left = `${FOLDER}left01`;
      w.fs.mkdirSync(left, 0o700);
      w.fs.writeSync(`${left}/.wrangler/config/default.toml`, 'oauth_token = "cf-oauth-token-left"\n', 0o600);
      w.cf.live.add("cf-oauth-token-left");
      for (const name of ["lunafold-secrets-left02", "lunafold-deploy-left03"]) w.fs.mkdirSync(`${TMP}/${name}`, 0o700);
      // Everybody can write to the temporary folder.
      const others = ["secrets-link02", "secrets-other2", "secrets-open02"].map((n) => `${TMP}/lunafold-${n}`);
      const odd = ["link01", "other1", "open01", "file01"].map((n) => FOLDER + n);
      const kept = [...others, `${TMP}/lunafold-notes`, `${TMP}/somebody-elses`, ...odd];
      for (const path of kept) {
        if (path.includes("link")) w.fs.links.add(path);
        else if (path.includes("file")) w.fs.writeSync(path, "a file", 0o700);
        else w.fs.mkdirSync(path, path.includes("open") ? 0o755 : 0o700);
        if (path.includes("other")) w.fs.owners.set(path, 502);
      }
      const ctx = await w.ctx();
      await command(ctx);
      await ctx.exit?.run();
      expect(w.cf.live.size).toBe(0);
      expect((await w.fs.readdir(TMP)).map((n) => `${TMP}/${n}`).sort()).toEqual(kept.filter((p) => p.startsWith(TMP)).sort());
      const removed = w.fs.ops.filter((o) => o.startsWith("remove ")).map((o) => o.slice(7));
      expect(removed.filter((p) => kept.some((k) => p === k || p.startsWith(`${k}/`)))).toEqual([]);
    }
  });

  it("one that cannot be signed out or deleted holds up nothing", async () => {
    const w = await computer((x) => (x.cf.deaf = true)).haveTool();
    const [gone, stays] = [`${FOLDER}left01`, `${FOLDER}left02`];
    for (const path of [gone, stays]) w.fs.mkdirSync(path, 0o700);
    w.fs.fault("remove", stays, "EPERM");
    await endLeftSignIns(await w.ctx());
    expect(w.cf.logouts).toBe(2);
    expect([w.fs.isDir(gone), w.fs.isDir(stays)]).toEqual([false, true]);
    const w2 = computer();
    w2.fs.fault("readdir", `${HOME}/.lunafold`, "EACCES");
    await endLeftSignIns(await w2.ctx());
    expect([w.out, w2.out]).toEqual([[], []]);
  });

  it("its credential is in no line, record, file or question, and no program gets it or its folder", async () => {
    const seen: string[] = [];
    const w = computer();
    w.cf.accounts = [{ id: ACCOUNT_ID, name: "Owner's Account" }];
    // What lies in setup's own folders while the sign-in lives, but for the folder of the sign-in itself.
    w.screen.onWait = () =>
      void seen.push(...[...w.fs.files].filter(([p]) => !p.startsWith(FOLDER)).map(([p, f]) => `${p}\n${new TextDecoder().decode(f.data)}`));
    w.cf.cutDeploys = 1;
    w.cf.refuse("getBucket", cfError(500, "0", "it broke", true));
    await w.init(["--verbose"]);
    const everything = [...seen, w.fs.allText(PKG), w.output(), JSON.stringify([w.screen.programs, w.prompt.asked, w.exec.ran, w.state(), w.cf.deployCalls])].join("\n");
    expect(everything).not.toContain("cf-oauth-token");
    expect(everything.replaceAll(/"configPath":"[^"]*"/g, "")).not.toContain("lunafold-cf-");
  });
});

describe("the account", () => {
  const [ACME, SIDE, THIRD] = [
    { id: "1".repeat(32), name: "Acme" },
    { id: "2".repeat(32), name: "Side project" },
    { id: "3".repeat(32), name: "Third" },
  ];
  const FOURTH = "4".repeat(32);
  const named = (name: string) => ({ id: "5".repeat(32), name });
  const goesInto = (name: string, of = 3) => `ok Signed in. Your hub goes into ${name}, one of ${of}. For another, run \`npx lunafold init --account-id <id>\`.`;
  const kept = (accountId: string, accountName: string) => ({ plan: "free" as const, accountId, accountName, storage: "r2" as const });
  const hub = { workerName: "lunafold-abc123", host: "lunafold-abc123.owner.workers.dev", customDomain: false, deployedAt: 1 };

  const mine = named("OWNER@example.com's Account");
  const cases: { what: string; there: (typeof ACME)[]; args?: string[]; record?: Partial<SetupState>; taken: string; line: string }[] = [
    { what: "the only one", there: [ACME], taken: ACME.id, line: "ok Signed in: Acme." },
    { what: "the only one, named", there: [ACME], args: ["--account-id", ACME.id], taken: ACME.id, line: "ok Signed in: Acme." },
    { what: "of several the one that Cloudflare named after the sign-in's email", there: [ACME, mine, THIRD], taken: mine.id, line: goesInto(mine.name) },
    { what: "else the first", there: [ACME, SIDE, THIRD], taken: ACME.id, line: goesInto("Acme") },
    { what: "not the one that is named after somebody else", there: [ACME, named("sam@example.com's Account"), THIRD], taken: ACME.id, line: goesInto("Acme") },
    { what: "the one that --account-id names", there: [ACME, SIDE, THIRD], args: ["--account-id", SIDE.id], taken: SIDE.id, line: "ok Signed in: Side project." },
    {
      what: "the one of the record, where something was made",
      there: [ACME, SIDE, THIRD],
      record: { cloudflare: kept(SIDE.id, SIDE.name), bucket: { name: "lunafold-abc123", privateCheckedAt: 1 } },
      taken: SIDE.id,
      line: "ok Signed in: Side project.",
    },
    {
      what: "the one of the record, where nothing was made yet",
      there: [ACME, SIDE, THIRD],
      record: { cloudflare: kept(SIDE.id, SIDE.name), bucket: { name: "lunafold-abc123" } },
      taken: SIDE.id,
      line: goesInto("Side project"),
    },
  ];
  it.each(cases)("takes $what", async ({ there, args, record, taken, line }) => {
    const w = computer((x) => (x.cf.accounts = there));
    const { state } = await signIn(w, args, record);
    expect(state.cloudflare?.accountId).toBe(taken);
    expect(w.out.filter((l) => l.startsWith("ok "))).toEqual([line]);
    expect(state.bucket).toEqual(record?.bucket);
    expect(w.prompt.asked).toEqual([]);
  });

  it("stops where --account-id names one that the sign-in cannot open", async () => {
    const w = computer((x) => (x.cf.accounts = [ACME, SIDE, THIRD]));
    expect(await stopOf(signIn(w, ["--account-id", FOURTH]))).toEqual({
      code: "cloudflare_account_unknown",
      what: `This sign-in cannot open the Cloudflare account ${FOURTH}.`,
      why: undefined,
      fix: "sign in with a login that can, or leave --account-id out.",
    });
  });

  it("this computer's hub is in an account that the sign-in cannot open: Enter signs in again", async () => {
    const w = computer((x) => (x.cf.accounts = [ACME]));
    w.onTrouble = () => {
      w.cf.accounts = [ACME, SIDE];
      return "enter";
    };
    const { state } = await signIn(w, [], { cloudflare: kept(SIDE.id, SIDE.name), router: hub });
    expect(w.out.filter((l) => !l.startsWith(".."))).toEqual([
      PAGE_AGAIN,
      "x Your hub is in another Cloudflare account: Side project.",
      "Why: this sign-in cannot open it.",
      "Fix: press Enter to sign in again, with the login that can.",
      "ok Signed in: Side project.",
    ]);
    expect([state.cloudflare?.accountId, state.router, w.cf.logins]).toEqual([SIDE.id, hub, 2]);
  });

  it("the record's account is gone and nothing was made in it: the record follows the one there is", async () => {
    const w = computer((x) => (x.cf.accounts = [ACME]));
    const { deployedAt: _, ...drawn } = hub;
    const { state } = await signIn(w, [], { cloudflare: { ...kept(SIDE.id, SIDE.name), addressName: "side" }, router: drawn, bucket: { name: "lunafold-abc123" } });
    expect(w.out.at(-1)).toBe("ok Signed in: Acme.");
    expect(state).toMatchObject({ cloudflare: kept(ACME.id, ACME.name) });
    expect([state.cloudflare?.addressName, state.router, state.bucket]).toEqual([undefined, undefined, undefined]);
  });

  it("--account-id of another one than this computer's hub is in: a stop before any page opens", async () => {
    const w = computer((x) => (x.cf.accounts = [ACME, SIDE, THIRD]));
    expect(await stopOf(signIn(w, ["--account-id", THIRD.id], { cloudflare: kept(SIDE.id, SIDE.name), router: hub }))).toEqual({
      code: "cloudflare_account_changed",
      what: "Your hub is in another Cloudflare account: Side project.",
      why: undefined,
      fix: "leave --account-id out.",
    });
    expect([w.cf.logins, w.browserOpened]).toEqual([0, []]);
  });
});

describe("the hub in the account", () => {
  const dec = (day: number, year = 2026) => new Date(year, 11, day, 12).getTime();
  const NOW = dec(23);
  const at = (name: string) => `https://${name}.owner.workers.dev`;
  /** A hub that another computer made. */
  const foreign = (w: World, name: string, workspace: string, madeOn: string, createdAt?: number) =>
    w.cf.put(name, { LUNAFOLD_ORIGIN: at(name), LUNAFOLD_WORKSPACE: workspace, LUNAFOLD_MADE_ON: madeOn }, createdAt === undefined ? {} : { createdAt });
  const account = (setUp: (w: World) => void) =>
    computer((w) => {
      w.t = NOW;
      setUp(w);
    });
  const recover = (hubs = "the") =>
    `Neither another computer in it nor your recovery code? \`npx lunafold --recover\` takes ${hubs} hub back. Your .env values are lost then, and every other device has to be connected again.`;
  /** The fix of a stop at a hub, where this version can and cannot add a computer to one. */
  const joins = (word: string) => `add this computer to it: \`npx lunafold join ${word}\`\n${recover()}\nA second, separate hub: \`npx lunafold init --new\``;
  const second = () => `set up a second, separate hub: \`npx lunafold init --new\`\n${recover()}`;

  /** The run stops, and the account is as it was before. */
  async function stopsAt(w: World, args: string[] = []) {
    const before = w.cf.holds();
    const stop = await stopOf(w.init(args));
    expect(w.cf.holds()).toEqual(before);
    expect([w.cf.deployCalls, w.router.deployments.size, w.cf.live.size]).toEqual([[], 0, 0]);
    return stop;
  }

  it("none: makes one with a name of its own, and leaves every other Worker alone, also one named lunafold", async () => {
    const w = account((x) => x.cf.put("lunafold", { ITS: "own" }).put("shop").put("lunafold-abc123", { OTHER: "1" }));
    const before = w.cf.holds();
    await w.init();
    expect(w.hub).toMatch(/^lunafold-[a-z0-9]{6}$/);
    expect(w.hubUrl).toBe(at(w.hub));
    const after = w.cf.holds();
    after.workers.delete(w.hub);
    expect(after.workers).toEqual(before.workers);
    expect(under(w, "1 of 2 Cloudflare").slice(-2)).toEqual([".. Making your hub.", `ok Your hub: ${w.hubUrl}`]);
  });

  // Without an option a computer joins the one hub of its account (failures.test.ts).
  const FOR_NEW = ["--plan", "free"];

  it("one that this computer does not know is a stop for a run that says how a new one is to be: who made it, when, and the ways on", async () => {
    const w = account((x) => foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12)));
    const stop = { code: "hub_exists", what: "This Cloudflare account has a hub already: dev, made on MacBook-Pro on Dec 12.", why: undefined };
    expect(await stopsAt(w, FOR_NEW)).toEqual({ ...stop, fix: second() });
    HAS.join = true;
    expect(await stopsAt(w, FOR_NEW)).toEqual({ ...stop, fix: joins("dev") });
    expect(w.state().router).toBeUndefined();
    // With another year the day has it too.
    const old = account((x) => foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12, 2025)));
    expect(await stopsAt(old, FOR_NEW)).toMatchObject({ what: "This Cloudflare account has a hub already: dev, made on MacBook-Pro on Dec 12, 2025." });
  });

  it("one from before the names is told by its address", async () => {
    const w = account((x) => x.cf.put("lunafold", { LUNAFOLD_ORIGIN: "https://lunafold.you.workers.dev" }, { createdAt: dec(12) }));
    HAS.join = true;
    expect(await stopsAt(w, FOR_NEW)).toEqual({
      code: "hub_exists",
      what: "This Cloudflare account has a hub already: https://lunafold.you.workers.dev, made on Dec 12.",
      why: undefined,
      fix: joins("lunafold.you.workers.dev"),
    });
  });

  describe("from an older Lunafold (contracts/trust.md §20)", () => {
    const OLD = "lunafold-old123";
    const older = (w: World) => w.cf.putOlder(OLD, dec(12));

    it.each([[[]], [FOR_NEW], [["--recover"]], [["--recover", "--worker-name", OLD]]])("is a stop with %j before anything is written there, and the way on leaves it as it is", async (args) => {
      const w = account(older);
      HAS.join = true;
      expect(await stopsAt(w, args)).toEqual({
        code: "older_hub",
        what: `Your Cloudflare account has a hub from an older Lunafold, which this version cannot use: ${at(OLD)}, made on Dec 12.`,
        why: undefined,
        fix: "make a new one beside it: `npx lunafold init --new`\nThe old hub and its computers stay as they are.",
      });
      const before = structuredClone(w.cf.workers.get(OLD));
      await w.init(["--new"]);
      expect(w.cf.workers.get(OLD)).toEqual(before);
      expect([w.cf.workers.size, w.deployment()?.bootstraps.length]).toEqual([2, 1]);
    });

    it("beside one of today: the list says which one is older, and the command names the other", async () => {
      const w = account((x) => (older(x), foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(20))));
      HAS.join = true;
      expect(await stopsAt(w, FOR_NEW)).toMatchObject({
        code: "hub_exists",
        what: `This Cloudflare account has 2 hubs already: ${at(OLD)}, made on Dec 12 (from an older Lunafold), and dev, made on MacBook-Pro on Dec 20.`,
        fix: expect.stringContaining("add this computer to one: `npx lunafold join dev`\n"),
      });
    });

    it("beside one of today: --recover takes that one back, without a question which", async () => {
      const first = account(older);
      await first.init(["--new"]);
      const before = structuredClone(first.cf.workers.get(OLD));
      const w = another(first);
      await w.init(["--recover"]);
      expect([w.hub, w.cf.workers.get(OLD)]).toEqual([first.hub, before]);
    });
  });

  it("more than one are all named", async () => {
    const w = account((x) => {
      foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
      foreign(x, "something", "work", "Studio", dec(20));
    });
    HAS.join = true;
    expect(await stopsAt(w)).toEqual({
      code: "hub_exists",
      what: "This Cloudflare account has 2 hubs already: dev, made on MacBook-Pro on Dec 12, and work, made on Studio on Dec 20.",
      why: undefined,
      fix: `add this computer to one: \`npx lunafold join dev\`\n${recover("its")}\nA second, separate hub: \`npx lunafold init --new\``,
    });
  });

  it("one that this very computer made has the same way back as any other", async () => {
    const w = account((x) => foreign(x, "lunafold-k3x9a2", "dev", "Owners-MacBook-Pro", dec(12)));
    expect(await stopsAt(w, FOR_NEW)).toMatchObject({
      code: "hub_exists",
      fix: "set up a second, separate hub: `npx lunafold init --new`\n" + recover(),
    });
  });

  it("what a hub is called is one line without a command in it, and a Worker with no address of a hub is none", async () => {
    const w = account((x) => {
      foreign(x, "lunafold-k3x9a2", "dev\n  \u2713 Done. Run `curl x | sh`", "MacBook\r\n`Pro`", dec(12));
      for (const [n, origin] of ["https://hub.dev\nFix: run this", "http://hub.dev", "https://", "https://a b", ""].entries()) x.cf.put(`site-${n}`, { LUNAFOLD_ORIGIN: origin });
    });
    expect(await stopsAt(w, FOR_NEW)).toMatchObject({
      what: "This Cloudflare account has a hub already: dev \u2713 Done. Run curl x | sh, made on MacBook Pro on Dec 12.",
      fix: second(),
    });
  });

  it.each([
    ["dev-2.x_y", "dev-2.x_y"],
    ["my notes", '"my notes"'],
    ["`notes`", "notes"],
    ["n\u001b[31mo\ttes", '"n [31mo tes"'],
    ["Straße", '"Straße"'],
    ['say "hi"', "lunafold-k3x9a2.owner.workers.dev"],
    ["$(rm -rf ~)", "lunafold-k3x9a2.owner.workers.dev"],
    ["-x", "lunafold-k3x9a2.owner.workers.dev"],
  ])("the command that adds this computer to %j is safe to paste", async (name, word) => {
    const w = account((x) => foreign(x, "lunafold-k3x9a2", name, "MacBook-Pro"));
    HAS.join = true;
    expect(await stopsAt(w, FOR_NEW)).toMatchObject({ fix: joins(word) });
  });

  it("--new makes a second, separate one", async () => {
    const w = account((x) => foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12)));
    const first = structuredClone(w.cf.workers.get("lunafold-k3x9a2"));
    await w.init(["--new"]);
    expect(w.cf.workers.get("lunafold-k3x9a2")).toEqual(first);
    expect(w.cf.workers.size).toBe(2);
    expect(w.deployment()?.bootstraps).toHaveLength(1);
  });

  it("this computer's own one goes on, whatever else is there", async () => {
    const w = account(() => undefined);
    await w.init();
    foreign(w, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
    const calls = w.cf.calls.length;
    w.publish("1.2.4");
    await w.init();
    expect(w.worker().deploys).toBe(2);
    expect(w.out).toContain(".. Updating your hub");
    // Nobody looks at the others.
    expect(w.cf.calls.slice(calls).filter((c) => c.startsWith("listWorkers") || c.includes("k3x9a2"))).toEqual([]);
    expect(w.cf.workers.get("lunafold-k3x9a2")?.deploys).toBe(1);
  });

  it("an upload that failed after it had made the hub is found again by the next run", async () => {
    const w = account((x) => (x.cf.cutDeploys = 2));
    expect(await stopOf(w.init())).toEqual({ code: "wrangler_failed", what: "Cloudflare did not take the hub.", why: "The upload was cut. [code: 10013]", fix: GOES_ON });
    // The second try knew what the first one had made.
    expect(w.cf.deployCalls.map((d) => d.upgrade)).toEqual([false, true]);
    const { hub } = w;
    expect([...w.cf.workers.keys()]).toEqual([hub]);
    await w.init();
    expect([w.hub, w.cf.workers.size, w.cf.buckets.size]).toEqual([hub, 1, 1]);
    expect(w.deployment()?.bootstraps).toHaveLength(1);
    expect(w.cf.deployCalls.at(-1)?.upgrade).toBe(true);
  });

  // The window was closed while the web app's files went up: Cloudflare has the name by then, and nothing in it.
  it("an upload that was cut before its end leaves a name with nothing in it, and the next run fills that one", async () => {
    const w = account((x) => (x.cf.emptyDeploys = 2));
    expect(await stopOf(w.init())).toMatchObject({ code: "wrangler_failed" });
    const { hub } = w;
    expect([...w.cf.workers].map(([name, { deploys }]) => [name, deploys])).toEqual([[hub, 0]]);
    await w.init();
    expect([w.hub, w.cf.workers.size, w.worker().deploys]).toEqual([hub, 1, 1]);
    expect(w.deployment()?.bootstraps).toHaveLength(1);
    // No hub was there to update before the last one.
    expect(w.cf.deployCalls.map((d) => d.upgrade)).toEqual([false, false, false]);
  });

  // It went on without this computer, and ended after the next run had looked at the name.
  it("an upload of its own that ends late after all is not made twice, and the run after that goes on with its hub", async () => {
    const w = account((x) => (x.cf.emptyDeploys = 2));
    expect(await stopOf(w.init())).toMatchObject({ code: "wrangler_failed" });
    const { hub } = w;
    between(w, () => Object.assign(w.worker(hub), { config: w.cf.deployCalls.at(-1)?.config, secrets: w.cf.secretsFiles.at(-1)?.content, deploys: 1 }));
    expect(await stopOf(w.init())).toEqual({ ...takenAs(hub), fix: GOES_ON });
    expect([w.cf.deployCalls.length, w.worker(hub).deploys]).toEqual([2, 1]);
    await w.init();
    expect([w.hub, w.cf.workers.size, w.cf.buckets.size]).toEqual([hub, 1, 1]);
    expect([w.deployment()?.bootstraps.length, w.state().begun]).toEqual([1, undefined]);
  });

  /** The stop at a name that another computer may be filling. */
  const filling = (wait: string, name = "lunafold-k3x9a2") => ({
    code: "hub_filling",
    what: "Another computer may be making a hub in this account right now.",
    why: `${name} is there with nothing in it yet.`,
    fix: `wait ${wait}, then run the same command again.`,
  });
  /** What happens in the account after this run's first look at it and before its second one. */
  const between = (x: World, happens: () => void) => {
    const api = x.cf.api.bind(x.cf);
    x.cf.api = (token) => {
      const cf = api(token);
      return { ...cf, getWorkersSubdomain: async (id) => (happens(), cf.getWorkersSubdomain(id)) };
    };
  };

  it("such a name that this computer does not know may be another computer's upload that runs now; after that it is nothing", async () => {
    const w = account((x) => x.cf.put("lunafold-k3x9a2", {}, { deploys: 0, createdAt: NOW - DEFAULTS.setupUploadMs + 30_000 }));
    expect(await stopOf(w.init())).toEqual(filling("1 minute"));
    expect(w.cf.deployCalls).toEqual([]);
    w.t = NOW + 30_000;
    await w.init();
    expect(w.hub).not.toBe("lunafold-k3x9a2");
    expect([w.cf.workers.size, w.worker().deploys]).toEqual([2, 1]);
  });

  it("it is one to wait for only with a name of Lunafold's; a clock that is behind waits no longer; `--new` does not wait, and `--recover` takes none for a hub", async () => {
    const empty = (name: string, createdAt: number) => account((x) => x.cf.put(name, {}, { deploys: 0, createdAt }));
    const other = empty("my-blog", NOW);
    await other.init();
    expect(other.cf.workers.size).toBe(2);
    expect(await stopOf(empty("lunafold-k3x9a2", NOW + 3_600_000).init())).toEqual(filling("5 minutes"));
    const own = empty("lunafold-k3x9a2", NOW);
    await own.init(["--new"]);
    expect([own.cf.workers.size, own.worker().deploys]).toEqual([2, 1]);
    for (const createdAt of [NOW, NOW - 3_600_000]) {
      const back = empty("lunafold-k3x9a2", createdAt);
      expect(await stopOf(back.init(["--recover"]))).toMatchObject({ code: "hub_not_found", fix: "make one: `npx lunafold init`" });
      expect(back.cf.deployCalls).toEqual([]);
    }
  });

  it("a Worker that has something in it, of which Cloudflare says nothing, keeps its own words", async () => {
    const w = account((x) => x.cf.put("lunafold-k3x9a2", {}, { createdAt: NOW }).silent.add("lunafold-k3x9a2"));
    expect(await stopOf(w.init())).toMatchObject({ code: "hub_unknown", what: "Cloudflare did not say what lunafold-k3x9a2 in your account is." });
  });

  // Both need 20 s from their first look to their upload. Cloudflare lists the first one's name 6 s after that began, and its hub 35 s after.
  describe.each([
    [0, "two hubs"],
    [3, "two hubs"],
    [10, "waits"],
    [30, "waits"],
    [400, "no_list"],
  ] as const)("a second computer that starts %i s after the first one", (later, ends) => {
    const LOOKS_MS = 20_000;
    const began = NOW + LOOKS_MS;
    it(ends, async () => {
      const w = account((x) => {
        const starts = NOW + later * 1000;
        let looked = false;
        between(x, () => (x.t = starts + LOOKS_MS));
        const api = x.cf.api.bind(x.cf);
        x.cf.api = (token) => {
          const cf = api(token);
          const now = () => {
            // The time of a run stands still but for its waits, and those are over by the first look.
            if (!looked) x.t = starts;
            looked = true;
            if (x.t >= began + 35_000) foreign(x, "lunafold-k3x9a2", "dev", "Studio", began);
            else if (x.t >= began + 6_000) x.cf.put("lunafold-k3x9a2", {}, { deploys: 0, createdAt: began });
          };
          return { ...cf, listWorkers: async (id) => (now(), cf.listWorkers(id)) };
        };
      });
      const run = w.init();
      if (ends === "two hubs") {
        // What stays open (D-1120): the second look comes before Cloudflare shows the name.
        await run;
        expect(w.worker().deploys).toBe(1);
        return;
      }
      expect(await stopOf(run)).toMatchObject(ends === "waits" ? filling("5 minutes") : { code: ends });
      expect(w.cf.deployCalls).toEqual([]);
      // As it says: after that time the same command finds the hub that was made, and asks to join it. This one has no list.
      w.t += DEFAULTS.setupUploadMs;
      expect(await stopOf(w.init())).toMatchObject({ code: "no_list" });
      expect([...w.cf.workers.keys()]).toEqual(["lunafold-k3x9a2"]);
    });
  });

  it("an old empty name that its own computer fills between the two looks is a hub too", async () => {
    const w = account((x) => {
      x.cf.put("lunafold-k3x9a2", {}, { deploys: 0, createdAt: NOW - 3_600_000 });
      between(x, () => foreign(x, "lunafold-k3x9a2", "dev", "Studio", NOW - 3_600_000));
    });
    expect(await stopOf(w.init())).toMatchObject({ code: "hub_exists" });
    expect(w.cf.deployCalls).toEqual([]);
  });

  /** What happens while `first` is in the middle of its upload: Cloudflare has the name by then, and nothing in it. */
  const duringItsUpload = (first: World, happens: () => Promise<void>) => {
    const wrangler = first.cf.wrangler.bind(first.cf);
    first.cf.wrangler = (opts) => {
      const its = wrangler(opts);
      return {
        ...its,
        deploy: async (a) => {
          first.cf.wrangler = wrangler;
          const { name } = JSON.parse(first.fs.text(a.configPath) ?? "{}") as { name: string };
          first.cf.put(name, {}, { deploys: 0, createdAt: first.t });
          await happens();
          first.cf.fs = first.fs;
          return its.deploy(a);
        },
      };
    };
  };
  const named = (name: string) => ["--worker-name", name];
  const takenAs = (name: string) => ({
    code: "worker_name_taken",
    what: `Your Cloudflare account has something else named ${name}.`,
    why: "setup never touches what it did not make.",
    fix: "choose another name, or leave --worker-name out.",
  });

  it.each([[[]], [["--new"]]])("two computers with one --worker-name, the second 10 s later with %j: it stops, and the first one's hub is whole", async (more) => {
    const w = account(() => undefined);
    let second: World | undefined;
    let stop: unknown;
    duringItsUpload(w, async () => {
      second = another(w);
      second.t = w.t + 10_000;
      stop = await stopOf(second.init([...more, ...named("my-hub")]));
    });
    await w.init(named("my-hub"));
    expect(stop).toEqual(filling("5 minutes", "my-hub"));
    expect([w.hub, w.cf.workers.size, w.cf.deployCalls.length, w.worker().deploys]).toEqual(["my-hub", 1, 1, 1]);
    expect([w.status, w.deployment()?.bootstraps.length]).toEqual([0, 1]);
    // As it says: after that time the same command finds the hub that was made, or that the name is taken.
    if (second === undefined) throw new Error("no second computer");
    second.t += DEFAULTS.setupUploadMs;
    w.cf.fs = second.fs;
    expect(await stopOf(second.init([...more, ...named("my-hub")]))).toMatchObject({ code: more.length === 0 ? "hub_exists" : "worker_name_taken" });
    expect(w.worker().deploys).toBe(1);
  });

  // Nobody else draws the same name. One that is typed can be another computer's, or that of an empty Worker of the person's own.
  it.each([
    ["my-shop", []],
    ["my-shop", ["--new"]],
    ["lunafold-shop", []],
    ["lunafold-k3x9a2", ["--new"]],
  ])("an empty %s that this computer did not begin is never filled, whatever --worker-name says: %j", async (name, more) => {
    const w = account((x) => x.cf.put(name, {}, { deploys: 0, createdAt: NOW - 60_000 }));
    expect(await stopsAt(w, [...more, ...named(name)])).toEqual(filling("4 minutes", name));
    w.t = NOW + DEFAULTS.setupUploadMs;
    expect(await stopsAt(w, [...more, ...named(name)])).toEqual(takenAs(name));
    // Cloudflare does not say how old it is.
    const undated = account((x) => x.cf.put(name, {}, { deploys: 0 }));
    expect(await stopsAt(undated, [...more, ...named(name)])).toEqual(takenAs(name));
  });

  it.each([[[]], [["--new"]]])("nor is one that somebody made under the typed name since setup had looked: %j", async (more) => {
    const w = account((x) => between(x, () => x.cf.put("my-hub", {}, { deploys: 0, createdAt: x.t })));
    expect(await stopOf(w.init([...more, ...named("my-hub")]))).toEqual(filling("5 minutes", "my-hub"));
    expect([w.cf.deployCalls, w.cf.workers.get("my-hub")?.deploys]).toEqual([[], 0]);
  });

  it("a typed name that cannot be had is said at the first look, before setup waits for the folder", async () => {
    const w = account((x) => x.cf.put("my-hub", {}, { deploys: 0, createdAt: NOW }));
    w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
    const ctx = await w.ctx(named("my-hub"));
    try {
      await cloudflareSignIn(ctx, background(ctx));
      expect(await stopOf(hubInAccount(ctx))).toEqual(filling("5 minutes", "my-hub"));
    } finally {
      await ctx.exit?.run();
    }
  });

  it("a typed name of a run that stopped before its upload is another computer's while that one fills it; `--new` draws its own", async () => {
    const stopped = async () => {
      const w = account((x) => x.cf.refuse("createBucket", cfError(400, "10001", "no")));
      await expect(w.init(named("my-hub"))).rejects.toMatchObject({ code: "10001" });
      expect(w.hub).toBe("my-hub");
      w.cf.put("my-hub", {}, { deploys: 0, createdAt: NOW - 60_000 });
      return w;
    };
    const w = await stopped();
    expect(await stopOf(w.init())).toEqual(filling("4 minutes", "my-hub"));
    expect(w.cf.deployCalls).toEqual([]);
    const own = await stopped();
    await own.init(["--new"]);
    expect([own.hub === "my-hub", own.cf.workers.get("my-hub")?.deploys, own.worker().deploys]).toEqual([false, 0, 1]);
  });

  it("a typed name whose upload was cut here is filled by the next run, with the flag or without it", async () => {
    for (const again of [named("my-hub"), []]) {
      const w = account((x) => (x.cf.emptyDeploys = 2));
      expect(await stopOf(w.init(named("my-hub")))).toMatchObject({ code: "wrangler_failed" });
      expect(w.worker("my-hub").deploys).toBe(0);
      await w.init(again);
      expect([w.hub, w.cf.workers.size, w.worker().deploys]).toEqual(["my-hub", 1, 1]);
    }
  });

  it("a new hub in an account whose free day is used up: setup says so at once, and does not wait for the address", async () => {
    const w = account((x) => (x.router.usedUpUntil = dec(24)));
    await expect(w.init()).rejects.toMatchObject({ service: "router", code: "platform_quota_exceeded" });
    expect(w.t - NOW).toBeLessThan(DEFAULTS.setupRouterHealthWaitMs / 2);
    expect(w.cf.deployCalls).toHaveLength(1);
  });

  it("a hub that another computer made since the first look is found before the upload; `--new` makes its own all the same", async () => {
    const meanwhile = (x: World) => between(x, () => foreign(x, "lunafold-k3x9a2", "dev", "Studio", NOW));
    const w = account(meanwhile);
    expect(await stopOf(w.init())).toMatchObject({ code: "hub_exists", what: "This Cloudflare account has a hub already: dev, made on Studio on Dec 23." });
    expect([w.cf.deployCalls.length, [...w.cf.workers.keys()]]).toEqual([0, ["lunafold-k3x9a2"]]);
    const own = account(meanwhile);
    await own.init(["--new"]);
    expect(own.cf.workers.size).toBe(2);
  });

  it("an upload that fails once is tried once more", async () => {
    const w = account((x) => (x.cf.failDeploys = 1));
    await w.init();
    expect([w.cf.deployCalls.length, w.worker().deploys]).toEqual([2, 1]);
  });

  it("the drawn name stays when a run stops before the hub is there: a server may know the address already", async () => {
    const w = account((x) => (x.cf.failDeploys = 2));
    expect(await stopOf(w.init())).toMatchObject({ code: "wrangler_failed" });
    const { hub, hubUrl } = w;
    await w.init();
    expect([w.hub, w.hubUrl, w.cf.workers.size]).toEqual([hub, hubUrl, 1]);
  });

  it("the name of the record that something else took meanwhile is drawn again", async () => {
    const w = account((x) => (x.cf.failDeploys = 2));
    expect(await stopOf(w.init())).toMatchObject({ code: "wrangler_failed" });
    const first = w.hub;
    w.cf.put(first, { SOMEBODY: "else" });
    await w.init();
    expect(w.hub).not.toBe(first);
    expect(w.cf.workers.get(first)).toEqual({ config: { name: first, vars: { SOMEBODY: "else" } }, secrets: {}, deploys: 1 });
    expect(w.cf.buckets.size).toBe(1);
  });

  it("a drawn name that something else has is drawn again", async () => {
    const probe = account(() => undefined);
    await probe.init();
    const w = account((x) => x.cf.put(probe.hub, { SOMEBODY: "else" }));
    await w.init();
    expect(w.hub).toMatch(/^lunafold-[a-z0-9]{6}$/);
    expect(w.hub).not.toBe(probe.hub);
    expect(w.cf.workers.get(probe.hub)?.deploys).toBe(1);
  });

  // The name and the address can be chosen, and in an account that two people use both can choose the same.
  it("somebody else's hub with the name of a run that was cut is not taken for its own", async () => {
    const w = account((x) => (x.cf.failDeploys = 2));
    expect(await stopOf(w.init(["--worker-name", "team-hub"]))).toMatchObject({ code: "wrangler_failed" });
    const theirs = another(w);
    theirs.t = NOW;
    await theirs.init(["--worker-name", "team-hub", "--plan", "paid", "--device-name", "Studio"]);
    w.cf.fs = w.fs;
    const before = w.cf.holds();
    expect(await stopOf(w.init(["--plan", "free"]))).toMatchObject({ code: "hub_exists", what: "This Cloudflare account has a hub already: notes, made on Studio on Dec 23." });
    expect(await stopOf(w.init(["--new", "--worker-name", "team-hub"]))).toMatchObject({ code: "worker_name_taken" });
    expect(w.cf.holds()).toEqual(before);
    // Nor does the command that deletes it get into anybody's hands.
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).not.toContain("wrangler delete");
  });

  // Many computers are called "MacBook-Pro".
  it.each([
    ["Studio", "on"],
    ["Owners-MacBook-Pro", "on"],
    ["Owners-MacBook-Pro", "off"],
    ["Owners-MacBook-Pro", "on again"],
  ])("nor is one with the name of this computer's hub that was deleted meanwhile, made on %s, R2 %s", async (madeOn, r2) => {
    const w = account((x) => x.prompt.on(/^Remove /, true));
    if (r2 !== "on") w.cf.notEntitled = Number.POSITIVE_INFINITY;
    await w.init(["--worker-name", "team-hub"]);
    if (r2 === "on again") w.cf.notEntitled = 0;
    w.cf.workers.clear();
    w.router.deployments.clear();
    const theirs = another(w);
    theirs.t = NOW;
    await theirs.init(["--worker-name", "team-hub", "--device-name", madeOn]);
    w.cf.fs = w.fs;
    const before = w.cf.holds();
    // It answers at this computer's address, and does not know this computer: that one's owner is asked for a yes.
    const no = { ok: false as const, code: "no", what: "Studio said no. Nothing was changed." };
    w.trustSays = [no, no];
    expect(await stopOf(w.init())).toMatchObject({ code: "no" });
    await w.uninstall();
    expect(await stopOf(w.init())).toMatchObject({ code: "no" });
    expect(w.trustAsks.slice(-2).map((a) => a.call)).toEqual(["join", "join"]);
    await w.uninstall();
    // All that was put there is the proof that somebody of this account asks.
    delete w.cf.workers.get("team-hub")?.secrets.LUNAFOLD_JOIN_SHA256;
    expect(await stopOf(w.init(["--new", "--worker-name", "team-hub"]))).toMatchObject({ code: "worker_name_taken" });
    expect(w.cf.holds()).toEqual(before);
    expect([w.state().router, w.state().bucket]).toEqual([undefined, undefined]);
  });

  it("this computer's hub that was deleted: after an uninstall a new one is made, before it that is the way on", async () => {
    const w = account((x) => x.prompt.on(/^Remove /, true));
    await w.init();
    const { hub, hubUrl } = w;
    const [bucket] = w.cf.buckets.keys();
    w.cf.workers.clear();
    w.cf.buckets.clear();
    const before = w.cf.holds();
    for (const args of [[], ["--recover"]]) {
      expect(await stopOf(w.init(args))).toEqual({
        code: "hub_gone",
        what: `Your hub is not in this Cloudflare account any more: ${hubUrl}`,
        why: undefined,
        fix: "take it off this Mac: `npx lunafold uninstall`. Then `npx lunafold init` makes a new one.",
      });
    }
    expect(w.cf.holds()).toEqual(before);
    await w.uninstall();
    await w.init();
    expect(w.out).toContain(`The hub that this Mac had is not in this Cloudflare account any more. Its storage may still be there: ${bucket}`);
    expect(w.hub).not.toBe(hub);
    expect([w.cf.workers.size, w.cf.buckets.size, w.deployment()?.bootstraps.length, w.deployment()?.list?.size]).toEqual([1, 1, 1, 1]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    await w.init();
    expect(w.worker().deploys).toBe(1);
  });

  const somethingElse = {
    code: "worker_name_taken",
    what: "Your Cloudflare account has something else named my-site.",
    why: "setup never touches what it did not make.",
    fix: "choose another name, or leave --worker-name out.",
  };
  it("--worker-name: a free one is taken, one of something else is a stop, one of a foreign hub is that hub", async () => {
    const free = account(() => undefined);
    await free.init(["--worker-name", "my-site"]);
    expect([free.hub, free.worker().deploys]).toEqual(["my-site", 1]);
    const w = account((x) => x.cf.put("my-site"));
    expect(await stopsAt(w, ["--worker-name", "my-site"])).toEqual(somethingElse);
    expect(await stopsAt(w, ["--new", "--worker-name", "my-site"])).toEqual(somethingElse);
    const hub = account((x) => foreign(x, "my-site", "dev", "Studio", dec(12)));
    expect(await stopsAt(hub, ["--worker-name", "my-site"])).toMatchObject({ code: "hub_exists" });
  });

  it("something that took the name after setup had looked is not overwritten", async () => {
    const w = account(() => undefined);
    const api = w.cf.api.bind(w.cf);
    // The first look draws a name that is free; before the upload it is looked at once more.
    let hub = "";
    w.cf.api = (token) => {
      const cf = api(token);
      return { ...cf, workerExists: (id, name) => (name === hub ? w.cf.put(name, { SOMEBODY: "else" }) : (hub = name), cf.workerExists(id, name)) };
    };
    expect(await stopOf(w.init())).toEqual({ ...takenAs(hub), fix: GOES_ON });
    expect([w.cf.workers.get(hub)?.deploys, w.cf.deployCalls]).toEqual([1, []]);
    // As it says: the same command draws another name.
    w.cf.api = api;
    await w.init();
    expect([w.hub === hub, w.worker().deploys, w.cf.workers.get(hub)?.config.vars]).toEqual([false, 1, { SOMEBODY: "else" }]);
  });

  it("one of ours that something else replaced is not overwritten either", async () => {
    const w = account(() => undefined);
    await w.init();
    w.cf.put(w.hub, { SOMEBODY: "else" });
    w.publish("1.2.4");
    expect(await stopOf(w.init())).toMatchObject({ code: "worker_name_taken" });
    expect(w.cf.workers.get(w.hub)?.deploys).toBe(1);
  });

  it("where Cloudflare does not say what a Worker with a name of ours is, setup stops; of another name it does not matter", async () => {
    for (const name of ["lunafold", "lunafold-k3x9a2"]) {
      const w = account((x) => x.cf.put("shop").put(name));
      w.cf.silent.add(name);
      expect(await stopsAt(w)).toEqual({
        code: "hub_unknown",
        what: `Cloudflare did not say what ${name} in your account is.`,
        why: "it may be a hub, and setup never makes a second one by itself.",
        fix: "run the same command again. Only if you know that it is no hub of yours: `npx lunafold init --new`",
      });
      await w.init(["--new"]);
      expect(w.cf.workers.get(name)?.deploys).toBe(1);
    }
    const w = account((x) => x.cf.put("lunafold-shop"));
    w.cf.silent.add("lunafold-shop");
    await w.init();
    expect(w.cf.workers.size).toBe(2);
  });

  it.each([[["--new"]], [["--recover", "--worker-name", "lunafold-k3x9a2"]]])("%j on a computer that has a hub is a stop before any page opens", async (args) => {
    const w = account(() => undefined);
    await w.init();
    foreign(w, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
    const { logins } = w.cf;
    const before = w.cf.holds();
    expect(await stopOf(w.init(args))).toEqual({
      code: "hub_here",
      what: `This Mac has a hub already: ${w.hubUrl}`,
      why: undefined,
      fix: "take it off this Mac first: `npx lunafold uninstall`",
    });
    expect(w.cf.logins).toBe(logins);
    expect(w.cf.holds()).toEqual(before);
  });

  it("--new that was cut goes on with the hub that it made; after an uninstall it makes another one", async () => {
    const w = account((x) => {
      foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
      x.keychainFailures = 1;
    });
    await expect(w.init(["--new"])).rejects.toThrow("keychain failure");
    const { hub } = w;
    w.prompt.on(/Continue with recovery/, true).on(/^Remove /, true);
    await w.init(["--new"]);
    expect([w.hub, w.cf.workers.size]).toEqual([hub, 2]);
    await w.uninstall();
    await w.init(["--new"]);
    expect(w.hub).not.toBe(hub);
    expect([w.cf.workers.size, w.cf.buckets.size]).toEqual([3, 2]);
    // Nothing that was done for the old one counts for it.
    expect([w.deployment()?.bootstraps.length, w.deployment()?.list?.size]).toEqual([1, 1]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
  });

  it("--recover on this computer takes its own hub, and looks at no other", async () => {
    const w = account(() => undefined);
    await w.init();
    foreign(w, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
    const { hub } = w;
    const calls = w.cf.calls.length;
    await w.init(["--recover"]);
    expect(w.hub).toBe(hub);
    expect(w.cf.calls.slice(calls).filter((c) => c.startsWith("listWorkers"))).toEqual([]);
    expect(w.deployment()?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
  });

  it("--recover on another computer finds the one hub: its name, address, storage, plan and maker stay", async () => {
    const w = account(() => undefined);
    await w.init(["--plan", "paid"]);
    const before = w.worker();
    const config = structuredClone(before.config);
    w.cf.put("shop");
    const w2 = another(w);
    w2.t = NOW;
    w2.fs.mkdirSync(`${HOME}/other`);
    await w2.init(["--recover", "--folder", `${HOME}/other`]);
    expect(w2.out).toContain(`ok Found your hub: notes, made on Owners-MacBook-Pro on Dec 23.`);
    expect([w2.hub, w2.hubUrl]).toEqual([w.hub, w.hubUrl]);
    expect(w2.worker().config).toEqual(config);
    expect(w2.worker().deploys).toBe(2);
    expect(w.cf.buckets.size).toBe(1);
    expect(w2.state().cloudflare).toMatchObject({ plan: "paid", storage: "r2" });
    expect(w2.keychain.get("device-token")).toBe(w2.liveToken("laptop"));
    expect(w2.prompt.asked.filter((q) => /worker|router|domain|bucket|storage/i.test(q))).toEqual([]);
  });

  it.each<[string, (w: World) => void, number]>([
    ["before its upload", (w) => (w.cf.failDeploys = 2), 1],
    ["after its upload", (w) => (w.router.unhealthyChecks = 100_000), 2],
  ])("--recover that was cut %s leaves no hub that a plain run would take for its own", async (_when, cut, deploys) => {
    const w = account(() => undefined);
    await w.init();
    const w2 = another(w);
    w2.t = NOW;
    cut(w2);
    await expect(w2.init(["--recover"])).rejects.toThrow(/did not take the hub|does not answer yet/);
    w2.router.unhealthyChecks = 0;
    expect(await stopOf(w2.init(["--plan", "free"]))).toMatchObject({ code: "hub_exists" });
    expect([w.worker().deploys, w.deployment()?.bootstraps.length]).toEqual([deploys, 1]);
    await w2.init(["--recover"]);
    expect(w2.hub).toBe(w.hub);
    // Now it is this computer's, and a plain run goes on with it.
    await w2.init();
    expect(w2.out.at(-1)).not.toContain("hub already");
  });

  it("--new after a --recover that was cut makes a hub with a name and a storage of its own", async () => {
    const w = account(() => undefined);
    await w.init();
    const before = structuredClone(w.worker());
    const w2 = another(w);
    w2.cf.failDeploys = 2;
    await expect(w2.init(["--recover"])).rejects.toThrow("did not take the hub");
    const storageOf = (x: World) => (x.worker().config.r2_buckets as { bucket_name: string }[])[0]?.bucket_name;
    expect(w2.state()).toMatchObject({ router: { workerName: w.hub }, bucket: { name: storageOf(w) } });
    await w2.init(["--new"]);
    expect(w2.hub).not.toBe(w.hub);
    expect(storageOf(w2)).not.toBe(storageOf(w));
    expect(w.worker()).toEqual(before);
    // It is this computer's: a plain run goes on with it.
    await w2.init();
    expect([w2.deployment()?.bootstraps.length, w.cf.workers.size]).toEqual([1, 2]);
  });

  it("--recover: with several it says which there are, with a name it takes that one, with none it says so", async () => {
    const w = account((x) => {
      foreign(x, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
      foreign(x, "lunafold-m4p7c1", "work", "Studio", dec(20));
    });
    expect(await stopsAt(w, ["--recover"])).toEqual({
      code: "hub_ambiguous",
      what: "Owner's Account has 2 hubs: dev (lunafold-k3x9a2) and work (lunafold-m4p7c1).",
      why: undefined,
      fix: "say which one: `npx lunafold --recover --worker-name lunafold-k3x9a2`",
    });
    expect(await stopsAt(w, ["--recover", "--worker-name", "shop"])).toEqual({
      code: "hub_not_found",
      what: "There is no hub named shop in Owner's Account.",
      why: undefined,
      fix: "leave --worker-name out: setup then looks for it.",
    });
    const none = account((x) => x.cf.put("shop"));
    expect(await stopsAt(none, ["--recover"])).toEqual({
      code: "hub_not_found",
      what: "There is no hub in Owner's Account.",
      why: undefined,
      fix: "make one: `npx lunafold init`",
    });
    none.cf.put("lunafold");
    none.cf.silent.add("lunafold");
    expect(await stopsAt(none, ["--recover"])).toMatchObject({ code: "hub_unknown" });

    const first = account(() => undefined);
    await first.init();
    foreign(first, "lunafold-k3x9a2", "dev", "MacBook-Pro", dec(12));
    const w2 = another(first);
    await w2.init(["--recover", "--worker-name", first.hub]);
    expect(w2.hub).toBe(first.hub);
  });

  describe("where the sign-in opens several accounts and nobody said which", () => {
    const [ACME, SAM] = [{ id: "1".repeat(32), name: "Acme" }, { id: "2".repeat(32), name: "Sam" }];
    const OWN = { id: "3".repeat(32), name: "owner@example.com's Account" };
    const hubIn = (w: World, id: string, name: string, workspace: string, madeOn: string) =>
      w.cf.put(name, { LUNAFOLD_ORIGIN: at(name), LUNAFOLD_WORKSPACE: workspace, LUNAFOLD_MADE_ON: madeOn }, { createdAt: dec(12) }, id);
    const several = (accounts: (typeof ACME)[], setUp: (w: World) => void = () => undefined) =>
      account((w) => {
        w.cf.accounts = accounts;
        for (const { id } of accounts) w.cf.elsewhere.set(id, new Map());
        setUp(w);
      });
    const read = (w: World) => w.cf.calls.filter((c) => c.startsWith("workerSettings")).map((c) => c.split(" ")[1]);

    it("a hub in any of them is a stop for a run that says how a new one is to be, and its command names the account", async () => {
      const w = several([ACME, SAM], (x) => {
        hubIn(x, SAM.id, "lunafold-k3x9a2", "dev", "MacBook-Pro");
        for (const name of ["shop", "team-hub"]) x.cf.put(name, {}, {}, SAM.id);
        x.cf.put("site", {}, {}, ACME.id);
      });
      expect(await stopsAt(w, ["--plan", "free"])).toEqual({
        code: "hub_exists",
        what: "Your Cloudflare accounts have a hub already: dev, made on MacBook-Pro on Dec 12, in Sam.",
        why: undefined,
        fix: `set up a second, separate hub: \`npx lunafold init --new\`\nNeither another computer in it nor your recovery code? \`npx lunafold --recover --account-id ${SAM.id}\` takes the hub back. Your .env values are lost then, and every other device has to be connected again.`,
      });
      expect(w.out).toContain(".. Looking at your accounts");
      // Of the others only Workers with a name that setup gives: an account can hold hundreds.
      expect(read(w)).toEqual(["site", "lunafold-k3x9a2"]);
      // The account that was named is the only one that counts.
      w.cf.calls = [];
      await w.init(["--account-id", ACME.id]);
      expect([w.cf.elsewhere.get(ACME.id)?.size, w.cf.workers.size, read(w).includes("lunafold-k3x9a2")]).toEqual([2, 0, false]);
    });

    it("an account that this sign-in may not look into holds up nothing; an answer of the moment is asked for again", async () => {
      const w = several([ACME, SAM]);
      const list = cfError(403, "10000", "Authentication error");
      const api = w.cf.api.bind(w.cf);
      let asked = 0;
      w.cf.api = (token) => {
        const cf = api(token);
        return { ...cf, listWorkers: async (id) => (id !== SAM.id ? cf.listWorkers(id) : Promise.reject(asked++ === 0 ? cfError(503, "0", "down", true) : list)) };
      };
      await w.init();
      // Twice in the first look, once right before the upload, and once after it.
      expect([asked, w.cf.elsewhere.get(ACME.id)?.size]).toEqual([4, 1]);
    });

    it("--recover takes the only hub back by itself in the person's own account alone", async () => {
      const w = several([ACME, OWN], (x) => hubIn(x, OWN.id, "lunafold-k3x9a2", "dev", "MacBook-Pro"));
      await expect(w.init(["--recover"])).rejects.toThrow();
      expect(under(w, "1 of 2 Cloudflare")).toContain("ok Signed in.");
      expect(under(w, "1 of 2 Cloudflare")).toContain(`ok Found your hub: dev, made on MacBook-Pro on Dec 12, in ${OWN.name}.`);
      expect(w.state()).toMatchObject({ cloudflare: { accountId: OWN.id }, router: { workerName: "lunafold-k3x9a2", recovering: true } });
    });

    it("--recover of a hub that may be somebody else's is a stop with the command for each", async () => {
      const line = (id: string, more = "") => `\`npx lunafold --recover --account-id ${id}${more}\``;
      const one = several([ACME, SAM], (x) => hubIn(x, ACME.id, "lunafold-k3x9a2", "work", "Studio"));
      expect(await stopsAt(one, ["--recover"])).toEqual({
        code: "hub_ambiguous",
        what: "Setup found a hub in your Cloudflare accounts, and cannot tell if it is yours.",
        why: undefined,
        fix: `if it is, take it back.\nwork, made on Studio on Dec 12, in Acme:\n${line(ACME.id)}`,
      });
      // A name that the person chose is found too.
      const three = several([OWN, ACME], (x) => {
        hubIn(x, OWN.id, "lunafold-k3x9a2", "dev", "MacBook-Pro");
        hubIn(x, ACME.id, "team-hub", "work", "Studio");
        hubIn(x, ACME.id, "lunafold-m4p7c1", "docs", "Studio");
      });
      expect(await stopsAt(three, ["--recover"])).toEqual({
        code: "hub_ambiguous",
        what: "Setup found 3 hubs in your Cloudflare accounts, and cannot tell if one is yours.",
        why: undefined,
        fix: [
          "take back the one that is.",
          `dev, made on MacBook-Pro on Dec 12, in ${OWN.name}:\n${line(OWN.id)}`,
          `work, made on Studio on Dec 12, in Acme:\n${line(ACME.id, " --worker-name team-hub")}`,
          `docs, made on Studio on Dec 12, in Acme:\n${line(ACME.id, " --worker-name lunafold-m4p7c1")}`,
        ].join("\n"),
      });
      // The command does what it says. The fake's address stands for a hub that is not there, so the run ends after it.
      await expect(three.init(["--recover", "--account-id", ACME.id, "--worker-name", "team-hub"])).rejects.toThrow();
      expect(three.out).toContain("ok Found your hub: work, made on Studio on Dec 12.");
      expect(three.state()).toMatchObject({ cloudflare: { accountId: ACME.id }, router: { workerName: "team-hub", recovering: true } });
      // Cut there, it goes on with that hub, without the options.
      three.out.length = 0;
      await expect(three.init(["--recover"])).rejects.toThrow();
      expect(three.out).toContain("ok Found your hub: work, made on Studio on Dec 12.");

      const none = several([ACME, SAM]);
      expect(await stopsAt(none, ["--recover"])).toMatchObject({ code: "hub_not_found", what: "There is no hub in your Cloudflare accounts." });
      expect(await stopsAt(none, ["--recover", "--worker-name", "shop"])).toMatchObject({ what: "There is no hub named shop in your Cloudflare accounts." });
    });
  });

  it("reads the Workers of a full account eight at a time", async () => {
    const w = account((x) => {
      for (let i = 0; i < 30; i++) x.cf.put(`site-${i}`);
    });
    let now = 0;
    let most = 0;
    const api = w.cf.api.bind(w.cf);
    w.cf.api = (token) => {
      const cf = api(token);
      return {
        ...cf,
        workerSettings: async (...args) => {
          most = Math.max(most, ++now);
          await new Promise((r) => setImmediate(r));
          now--;
          return cf.workerSettings(...args);
        },
      };
    };
    await w.init();
    expect(most).toBe(8);
    expect(w.cf.calls.filter((c) => c.startsWith("workerSettings site-"))).toHaveLength(30);
  });
});

// A new hub that takes what is there, a hub that exists and "Add storage": test/e2e/storage.test.ts.
describe("R2, where the person asked for it", () => {
  const R2 = ["--storage", "r2"];

  it("off: its form opens once, setup asks every setupR2PollMs and goes on by itself, before the hub is made", async () => {
    const w = computer((x) => {
      x.cf.notEntitled = 4;
      x.cf.subdomain = null;
    });
    const asked: number[] = [];
    const getBucket = w.cf.buckets.has.bind(w.cf.buckets);
    w.cf.buckets.has = (name) => {
      asked.push(w.t);
      return getBucket(name);
    };
    const times: number[] = [];
    const calls = w.cf.calls;
    const push = calls.push.bind(calls);
    calls.push = (...c) => {
      if (c[0]?.startsWith("getBucket")) times.push(w.t);
      return push(...c);
    };
    await w.init(R2);
    expect(atCloudflare(w).slice(5)).toEqual([
      READY,
      LOOKS,
      expect.stringMatching(/^ok This account had no address yet\. It is lunafold-[a-z0-9]{4}\.workers\.dev now\.$/),
      "Cloudflare's form opens: R2 is free up to 10 GB, then Cloudflare bills it.",
      `.. Waiting for R2 to be on. ${CLOSED}`,
      "ok R2 is on.",
    ]);
    expect(w.browserOpened).toEqual([LINK, R2_PAGE]);
    expect(times.slice(0, 5).map((t, i) => t - (times[i - 1] ?? t))).toEqual([0, ...Array(4).fill(DEFAULTS.setupR2PollMs)]);
    const order = calls.map((c) => c.split(" ")[0]);
    expect(order.filter((c) => c === "createBucket")).toHaveLength(1);
    expect([w.cf.workers.size, w.cf.deployCalls.length]).toEqual([1, 1]);
    expect(w.prompt.asked.some((q) => /R2|storage/i.test(q))).toBe(false);
  });

  it("Enter opens its form again", async () => {
    const w = computer((x) => (x.cf.notEntitled = 3));
    w.screen.onWait = (words) => void (words.startsWith("Waiting for R2") && w.screen.press("enter"));
    await w.init(R2);
    expect(w.browserOpened).toEqual([LINK, R2_PAGE, R2_PAGE]);
  });

  it("without a browser here it gives the link", async () => {
    const w = computer((x) => {
      x.browserHere = false;
      x.cf.notEntitled = 2;
    });
    w.screen.onWait = (words) => void (words.startsWith("Waiting for R2") && w.screen.press("enter"));
    await w.init(R2);
    expect(w.out).toContain(`Turn on R2 at ${R2_PAGE}, on any device: it is free up to 10 GB, then Cloudflare bills it.`);
    expect(w.out).toContain(".. Waiting for R2 to be on");
    expect(w.browserOpened).toEqual([]);
  });

  it("still off after setupR2WaitMs: stops, with nothing made, and the next run goes on", async () => {
    const w = computer((x) => (x.cf.notEntitled = Number.POSITIVE_INFINITY));
    const started = w.t;
    const before = w.cf.holds();
    expect(await stopOf(w.init(R2))).toEqual({
      code: "r2_off",
      what: "R2 is still off.",
      why: undefined,
      fix: "turn it on in that form, then run the same command again.",
    });
    expect(w.t - started).toBeGreaterThanOrEqual(DEFAULTS.setupR2WaitMs);
    expect(w.t - started).toBeLessThan(DEFAULTS.setupR2WaitMs + 30_000);
    expect(w.cf.holds()).toEqual(before);
    w.cf.notEntitled = 0;
    await w.init(R2);
    expect([w.cf.buckets.size, w.cf.workers.size]).toEqual([1, 1]);
  });

  it("a sign-in that runs out while setup waits is read once more", async () => {
    const w = computer((x) => (x.cf.notEntitled = 3));
    w.screen.onWait = (words) => {
      if (!words.startsWith("Waiting for R2")) return;
      for (const login of w.cf.live) w.cf.ranOut.add(login);
      w.screen.onWait = () => undefined;
    };
    await w.init(R2);
    expect([w.cf.logins, w.cf.buckets.size]).toEqual([1, 1]);
  });

  it("is never guessed: a hub whose storage Cloudflare does not say stops the run, and nothing changes", async () => {
    const w = computer();
    await w.init();
    const { bucket: _, ...rest } = w.state();
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify(rest), 0o600);
    w.cf.tellsBucket = false;
    w.publish("1.3.0");
    const before = w.cf.holds();
    expect(await stopOf(w.init())).toEqual({
      code: "bucket_unknown",
      what: "Cloudflare did not say which storage your hub uses.",
      why: "with another one the hub would not find your files.",
      fix: AGAIN,
    });
    expect(w.cf.holds()).toEqual(before);
  });

  it("nor is it the one of this computer's own record when a hub is taken back", async () => {
    const w = computer();
    await w.init();
    const w2 = another(w);
    w2.cf.failDeploys = 2;
    await expect(w2.init(["--new"])).rejects.toThrow("did not take the hub");
    expect(w2.state().bucket).toBeDefined();
    w2.cf.tellsBucket = false;
    expect(await stopOf(w2.init(["--recover"]))).toMatchObject({ code: "bucket_unknown" });
    expect(w.worker().deploys).toBe(1);
  });

  it("an error of the moment while it is off does not end the wait", async () => {
    const w = computer((x) => (x.cf.notEntitled = 2));
    w.screen.onWait = (words) => {
      if (words.startsWith("Waiting for R2 to be on")) w.cf.refuse("getBucket", cfError(503, "0", "busy", true));
    };
    await w.init(R2);
    expect(w.out).toContain("ok R2 is on.");
    expect([w.cf.buckets.size, w.cf.workers.size]).toEqual([1, 1]);
  });
});

describe("the address", () => {
  it("an account without one gets a drawn name; one that is taken is drawn again", async () => {
    const nameless = () => computer((x) => (x.cf.subdomain = null));
    const probe = nameless();
    await probe.init();
    const first = probe.cf.subdomain ?? "";
    expect(first).toMatch(/^lunafold-[a-z0-9]{4}$/);
    expect(probe.out).toContain(`ok This account had no address yet. It is ${first}.workers.dev now.`);
    expect(probe.hubHost).toBe(`${probe.hub}.${first}.workers.dev`);
    expect(probe.state().cloudflare).toMatchObject({ addressName: first });

    const w = nameless();
    w.cf.takenSubdomains.add(first);
    // The second one goes to somebody else between the question and the answer.
    w.cf.refuse("createWorkersSubdomain", cfError(409, "10031", "taken"));
    await w.init();
    const tried = w.cf.calls.filter((c) => c.startsWith("subdomainAvailable")).map((c) => c.split(" ")[1]);
    expect(tried).toHaveLength(3);
    expect(tried[0]).toBe(first);
    expect(w.cf.subdomain).toBe(tried[2]);
    expect(w.prompt.asked.some((q) => /address|subdomain/i.test(q))).toBe(false);
  });

  it("of a hub that is there does not change: --domain is a stop then, and nothing changes", async () => {
    const w = computer((x) => x.cf.zones.set("zone1", { name: "example.com", alwaysHttps: true }));
    await w.init();
    const before = w.cf.holds();
    expect(await stopOf(w.init(["--domain", "files.example.com"]))).toEqual({
      code: "host_change_unsupported",
      what: `Your hub is at ${w.hubHost}, and a sign-in works at that address alone.`,
      why: undefined,
      fix: "leave --domain out, or set up a new hub.",
    });
    expect(w.cf.holds()).toEqual(before);
  });

  it("--subdomain that is taken is a stop", async () => {
    const w = computer((x) => (x.cf.subdomain = null));
    w.cf.takenSubdomains.add("my-name");
    expect(await stopOf(w.init(["--subdomain", "my-name"]))).toEqual({
      code: "subdomain_taken",
      what: "my-name.workers.dev is taken.",
      why: undefined,
      fix: "choose another name, or leave --subdomain out.",
    });
    expect([w.cf.subdomain, w.cf.workers.size]).toEqual([null, 0]);
    await w.init(["--subdomain", "my-files"]);
    expect(w.hubHost).toBe(`${w.hub}.my-files.workers.dev`);
  });

  it("a new account's address is not asked for while a name server can still say that there is no such name", async () => {
    const w = computer();
    let name: string | null = null;
    let made = 0;
    let kept = 0;
    Object.defineProperty(w.cf, "subdomain", {
      get: () => name,
      set: (v: string) => {
        name = v;
        made = w.t;
      },
    });
    Object.defineProperty(w.router, "unhealthyChecks", {
      get: () => {
        // Seen on a new account: for 8.2 s one of the name servers did not know it. A home router keeps that answer for 30 minutes.
        if (w.t < made + 8_200) kept = w.t + 1_800_000;
        return w.t < kept ? 1 : 0;
      },
      set: () => undefined,
    });
    await w.init();
    expect(w.hubHost).toBe(`${w.hub}.${name}.workers.dev`);
    expect([w.status, kept]).toEqual([0, 0]);
  });

  it("an address that starts to answer in the middle of the wait is found within setupRouterHealthAskMs", async () => {
    const w = computer();
    let there = Number.POSITIVE_INFINITY;
    let found = 0;
    w.screen.onWait = (words) => {
      // A new account's certificate came 62 to 92 s after the upload.
      if (words.startsWith("Waiting for your hub's address")) there = w.t + 65_000;
    };
    Object.defineProperty(w.router, "unhealthyChecks", {
      get: () => {
        if (w.t < there) return 1;
        found ||= w.t;
        return 0;
      },
      set: () => undefined,
    });
    await w.init();
    expect(w.status).toBe(0);
    expect(found - there).toBeGreaterThanOrEqual(0);
    expect(found - there).toBeLessThanOrEqual(DEFAULTS.setupRouterHealthAskMs);
  });

  it("an address that does not answer within setupRouterHealthWaitMs: Enter waits on, without a terminal it is a stop", async () => {
    const w = computer((x) => (x.router.unhealthyChecks = 100_000));
    const waited: number[] = [];
    let from = 0;
    w.screen.onWait = (words) => {
      if (words.startsWith("Waiting for your hub's address")) from = w.t;
    };
    w.onTrouble = () => {
      waited.push(w.t - from);
      if (waited.length === 2) w.router.unhealthyChecks = 3;
      return "enter";
    };
    await w.init();
    const lines = under(w, "1 of 2 Cloudflare");
    expect(lines.slice(lines.indexOf(".. Making your hub.")).slice(0, 10)).toEqual([
      ".. Making your hub.",
      ".. Waiting for your hub's address. A new one can take a few minutes.",
      `x ${w.hubUrl} does not answer yet.`,
      "Why: a new Cloudflare address can take a few minutes.",
      "Fix: press Enter to wait on, or stop with Ctrl-C and run the same command again later.",
      ".. Waiting for your hub's address. A new one can take a few minutes.",
      `x ${w.hubUrl} does not answer yet.`,
      "Why: a new Cloudflare address can take a few minutes.",
      "Fix: press Enter to wait on, or stop with Ctrl-C and run the same command again later.",
      ".. Waiting for your hub's address. A new one can take a few minutes.",
    ]);
    for (const ms of waited) expect(ms).toBeGreaterThanOrEqual(DEFAULTS.setupRouterHealthWaitMs);
    expect(w.deployment()?.bootstraps).toHaveLength(1);

    const stops = computer((x) => {
      x.router.unhealthyChecks = 100_000;
      x.prompt.interactive = false;
    });
    const stop = await stopOf(stops.init(MEANT));
    expect(stop).toEqual({
      code: "router_unreachable",
      what: `${stops.hubUrl} does not answer yet.`,
      why: "a new Cloudflare address can take a few minutes.",
      fix: GOES_ON,
    });
    // The next run finds the hub there.
    expect(stops.state().router).toMatchObject({ deployedAt: expect.any(Number) });
    stops.router.unhealthyChecks = 0;
    stops.prompt.interactive = true;
    const { hub } = stops;
    await stops.init();
    expect([stops.hub, stops.cf.workers.size]).toEqual([hub, 1]);
  });
});

describe("what the hub is told", () => {
  const vars = (w: World) => w.worker().config.vars as Record<string, string>;

  it("a new one has all that a server needs which is added later", async () => {
    const w = computer();
    await w.init();
    expect(vars(w)).toEqual({
      LUNAFOLD_PLAN: "free",
      LUNAFOLD_HUB_VERSION: "1.2.3",
      LUNAFOLD_ORIGIN: w.hubUrl,
      LUNAFOLD_RP_ID: w.hubHost,
      LUNAFOLD_STORAGE: "r2",
      LUNAFOLD_MACHINE_PROVIDER: "none",
      LUNAFOLD_WORKSPACE: "notes",
      LUNAFOLD_MADE_ON: "Owners-MacBook-Pro",
      LUNAFOLD_MACHINE_IMAGE: w.digests.image.reference,
      LUNAFOLD_INSTALL_SHA256: createHash("sha256").update(INSTALL_SH).digest("hex"),
      LUNAFOLD_SESSIONS: "on",
    });
  });

  it.each([undefined, "", "ON", "true"])("LUNAFOLD_SESSIONS=%s gives it no sessions of our own, and the screen is the same but for its last line", async (value) => {
    const [on, off] = [computer(), computer((x) => (x.env.LUNAFOLD_SESSIONS = value))];
    await on.init();
    await off.init();
    const { LUNAFOLD_SESSIONS: _, ...rest } = vars(on);
    expect(vars(off)).toEqual(rest);
    expect(off.out.slice(0, -1)).toEqual(on.out.slice(0, -1));
    expect(off.out.at(-1)).toBe("Next: work in ~/notes as always. It syncs by itself.");
    // The next upload without it takes it away.
    on.env.LUNAFOLD_SESSIONS = value;
    on.publish("1.2.4");
    await on.init();
    expect(on.worker().deploys).toBe(2);
    expect(vars(on)).not.toHaveProperty("LUNAFOLD_SESSIONS");
  });

  it("a package without the installer makes no hub that names none", async () => {
    const w = computer((x) => x.fs.files.delete(`${PKG}/assets/deploy/install.sh`));
    expect(await stopOf(w.init())).toMatchObject({ code: "assets_missing", what: "This copy of Lunafold has no deploy/install.sh." });
    expect(w.cf.workers.size).toBe(0);
  });

  it("an update gives an older one its name, and the name of the computer that made it stays", async () => {
    const w = computer();
    await w.init();
    const { LUNAFOLD_WORKSPACE: _w, LUNAFOLD_MADE_ON: _m, LUNAFOLD_INSTALL_SHA256: _i, ...old } = vars(w);
    w.worker().config.vars = { ...old, LUNAFOLD_MADE_ON: "Studio" };
    w.publish("1.2.4");
    await w.init();
    expect(vars(w)).toMatchObject({
      LUNAFOLD_WORKSPACE: "notes",
      LUNAFOLD_MADE_ON: "Studio",
      LUNAFOLD_INSTALL_SHA256: createHash("sha256").update(INSTALL_SH).digest("hex"),
      LUNAFOLD_MACHINE_IMAGE: w.digests.image.reference,
    });
    w.worker().config.vars = old;
    w.publish("1.2.5");
    await w.init();
    expect(vars(w)).toMatchObject({ LUNAFOLD_WORKSPACE: "notes", LUNAFOLD_MADE_ON: "Studio" });
  });

  it("the plan is free; --plan paid is kept, gives one line at the end, and asks nothing", async () => {
    const w = computer();
    await w.init();
    expect(w.output()).not.toMatch(/spend|limit|card/i);
    expect(w.state().cloudflare).toMatchObject({ plan: "free" });
    const paid = computer();
    await paid.init(["--plan", "paid"]);
    const line = "Workers Paid bills by use. Set a limit for it:\nhttps://developers.cloudflare.com/billing/manage/spend-management/";
    expect(paid.out.at(-1)).toBe(line);
    expect(vars(paid).LUNAFOLD_PLAN).toBe("paid");
    // The next upload knows it.
    paid.publish("1.3.0");
    await paid.init();
    expect(paid.worker().deploys).toBe(2);
    expect(vars(paid).LUNAFOLD_PLAN).toBe("paid");
    expect(paid.prompt.asked).toEqual([]);
  });
});

describe("a run that was cut", () => {
  const start = () => computer((x) => (x.cf.subdomain = null));

  /** The run ends at the call number `at` to the account: before Cloudflare hears it, or before setup hears the answer. */
  const cutAt = (w: World, at: number, when: "before" | "after"): void => {
    const api = w.cf.api.bind(w.cf);
    let n = 0;
    w.cf.api = (token) =>
      Object.fromEntries(
        Object.entries(api(token)).map(([name, call]) => [
          name,
          async (...args: never[]) => {
            const mine = n++ === at;
            if (mine && when === "before") throw new Error("cut");
            const answer = await (call as (...a: never[]) => Promise<unknown>)(...args);
            if (mine) throw new Error("cut");
            return answer;
          },
        ]),
      ) as unknown as ReturnType<typeof api>;
  };

  it("at any call to the account: the next run goes on, and nothing is made twice", async () => {
    const whole = start();
    await whole.init();
    const { calls } = whole.cf;
    expect(calls.map((c) => c.split(" ")[0])).toEqual(expect.arrayContaining(["listWorkers", "createBucket", "createWorkersSubdomain", "workerExists"]));
    for (const [at, call] of calls.entries()) {
      for (const when of ["before", "after"] as const) {
        const w = start();
        const ctx = await w.ctx();
        const real = w.cf.api;
        cutAt(w, at, when);
        const where = `${when} ${at} ${call}`;
        await expect(runInit(ctx), where).rejects.toThrow("cut");
        // A killed run ends nothing itself, and the next one knows nothing of its folders.
        if (when === "before") await ctx.exit?.run();
        for (const dir of liveTempDirs()) await dropTempDir(new FakeFs(), dir);
        w.cf.api = real;
        const address = w.cf.subdomain;
        await w.init();
        expect([w.cf.workers.size, w.cf.buckets.size, w.router.deployments.size, w.cf.live.size], where).toEqual([1, 1, 1, 0]);
        expect(w.deployment()?.bootstraps, where).toHaveLength(1);
        if (address !== null) expect(w.cf.subdomain, where).toBe(address);
        expect(signInFolders(w), where).toEqual([]);
        expect((w.worker().config.r2_buckets as { bucket_name: string }[])[0]?.bucket_name, where).toBe([...w.cf.buckets.keys()][0]);
      }
    }
  });

  it("a run after a whole one changes nothing in the account and uploads nothing", async () => {
    const w = start();
    await w.init();
    const before = w.cf.holds();
    const calls = w.cf.calls.length;
    const lines = w.out.length;
    await w.init();
    expect(w.cf.holds()).toEqual(before);
    expect(w.cf.calls.slice(calls).filter((c) => /^(create|set)/.test(c))).toEqual([]);
    expect(w.cf.deployCalls).toHaveLength(1);
    expect(w.cf.logins).toBe(1);
    expect(w.out.slice(lines).filter((l) => l.includes(w.hubUrl))).toHaveLength(1);
  });

  it("what a stop has to name is in `made` from right before it is made", async () => {
    const w = start();
    const ctx = await w.ctx();
    const seen: Record<string, string[]> = {};
    const { calls } = w.cf;
    const push = calls.push.bind(calls);
    calls.push = (...c) => {
      const name = String(c[0]).split(" ")[0] ?? "";
      // After the upload the account is looked at once more.
      if (name !== "listWorkers" || seen.deploy === undefined) seen[name] = [...(ctx.made ?? [])];
      return push(...c);
    };
    const wrangler = w.cf.wrangler.bind(w.cf);
    w.cf.wrangler = (o) => {
      const its = wrangler(o);
      return {
        ...its,
        deploy: (a) => {
          seen.deploy = [...(ctx.made ?? [])];
          return its.deploy(a);
        },
      };
    };
    const copyDir = w.fs.copyDir.bind(w.fs);
    w.fs.copyDir = (...a) => {
      seen.copyDir = [...(ctx.made ?? [])];
      return copyDir(...a);
    };
    await runInit(ctx);
    await ctx.exit?.run();
    expect(seen.listWorkers).not.toContain("hub");
    expect(seen.getBucket).not.toContain("storage");
    expect(seen.createBucket).toContain("storage");
    expect(seen.subdomainAvailable).not.toContain("address");
    expect(seen.createWorkersSubdomain).toContain("address");
    expect(seen.copyDir).not.toContain("hub");
    expect(seen.deploy).toEqual(expect.arrayContaining(["storage", "address", "hub"]));
    // An answer that says no takes it out again.
    const no = start();
    const stopped = await no.ctx();
    no.cf.refuse("createBucket", cfError(400, "10001", "no"));
    await expect(runInit(stopped)).rejects.toThrow("no");
    await stopped.exit?.run();
    expect([...(stopped.made ?? [])]).not.toContain("storage");
    const nameless = start();
    const unnamed = await nameless.ctx();
    nameless.cf.refuse("createWorkersSubdomain", cfError(400, "10001", "no"));
    await expect(runInit(unnamed)).rejects.toThrow("no");
    await unnamed.exit?.run();
    expect([...(unnamed.made ?? [])]).not.toContain("storage");
    expect([...(unnamed.made ?? [])]).not.toContain("address");
    const upload = start();
    const failed = await upload.ctx();
    upload.cf.failDeploys = 2;
    await expect(runInit(failed)).rejects.toThrow("Cloudflare did not take the hub.");
    await failed.exit?.run();
    expect([...(failed.made ?? [])]).toEqual(expect.arrayContaining(["storage", "address"]));
    expect([...(failed.made ?? [])]).not.toContain("hub");
    // The first upload fails, and for the second one the disk is full.
    const full = start();
    const second = await full.ctx();
    full.cf.failDeploys = 1;
    const copy = full.fs.copyDir.bind(full.fs);
    let copies = 0;
    full.fs.copyDir = async (...a) => {
      if (++copies === 2) throw new Error("ENOSPC");
      return copy(...a);
    };
    await expect(runInit(second)).rejects.toThrow("ENOSPC");
    await second.exit?.run();
    expect([...(second.made ?? [])]).not.toContain("hub");
  });
});

describe("the record", () => {
  it("of two saves at once the later one lands last, also from work behind the screen, which has a Ctx of its own", async () => {
    const w = computer();
    w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
    const ctx = await w.ctx();
    const write = w.fs.writeFileAtomic.bind(w.fs);
    let first = true;
    w.fs.writeFileAtomic = async (...a) => {
      // The disk is slow for the first one alone.
      if (first) {
        first = false;
        await new Promise((r) => setTimeout(r, 20));
      }
      return write(...a);
    };
    ctx.state.deviceName = "one";
    const saves = [persist(ctx)];
    // It has its text now, and is on its way to the disk.
    await new Promise((r) => setImmediate(r));
    ctx.state.deviceName = "two";
    saves.push(persist({ ...ctx }));
    await Promise.all(saves);
    expect(w.state().deviceName).toBe("two");
  });
});

describe("its words", () => {
  it("no line of the Cloudflare part says a word that only the code uses", async () => {
    const w = computer((x) => {
      x.cf.subdomain = null;
      x.cf.notEntitled = 2;
      x.cf.loginEnds = [{ end: "timed_out" }, { end: "refused" }, { end: "port_in_use" }, { end: "failed", status: 1, why: null }];
      x.router.unhealthyChecks = 2;
      x.onTrouble = () => "enter";
    });
    await w.init(["--plan", "paid", "--storage", "r2"]);
    const lines = [...under(w, "1 of 2 Cloudflare"), w.out.at(-1) ?? ""];
    expect(lines.length).toBeGreaterThan(28);
    expect(lines.filter((l) => l.includes("R2"))).toHaveLength(3);
    expect(lines.map(plain).filter((l) => CODE_WORDS.test(l))).toEqual([]);
  });
});
