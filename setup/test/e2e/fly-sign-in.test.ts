// Setup's Fly token at a terminal (DECISIONS.md D-130): flyctl makes the org token, after a sign-in in the browser and
// a Homebrew install when they are needed; whatever fails, the owner pastes a token. A login setup made ends with
// `fly auth logout` unless the owner stays signed in; one from before setup stays unless the owner signs out. Without a
// terminal, and with --dry-run, the step is 0.1.0's.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { aborted } from "../../src/errors.ts";
import { World, freshFlyAnswers } from "../helpers/world.ts";

const QUESTION = "Setup needs a Fly organization token for a few minutes (it is never stored).";
const PASTE = "Paste one (`fly tokens create org`, or the Fly dashboard → organization → Tokens)";
const WITH_FLYCTL = "Create one with flyctl (you are logged in to fly)";
const MINUTES = `${DEFAULTS.setupFlyLoginTimeoutMs / 60_000} minutes`;
const SIGN_IN = `Sign in to Fly in the browser (fly auth login; setup waits up to ${MINUTES}). flyctl keeps the login in ~/.fly, where any program running as you can read it; setup offers to sign out at the end.`;
const URL_LINE = "If the browser does not open, go to https://fly.io/app/auth/cli/5f2b9c0e";
const INSTALLED = "ok Installed flyctl with Homebrew; setup leaves it installed (`brew uninstall flyctl` removes it).";
const DASHBOARD = "Create an organization token in the Fly dashboard (organization → Tokens) or with `fly tokens create org`.";
const NO_BREW =
  "Or, to sign in to Fly in the browser instead: install flyctl (`curl -L https://fly.io/install.sh | sh`, then put it on your PATH as it says) and run setup again.";
const STAY =
  "Stay signed in to Fly with flyctl on this Mac? Any program running as you can read that login and use your Fly account (the machine and its secrets, and new machines on your bill).";
const BEFORE =
  "Stay signed in to Fly with the flyctl login you had before setup? Any program running as you can read that login and use your Fly account (the machine and its secrets, and new machines on your bill).";
const UNKNOWN = "`fly auth whoami` failed, so setup cannot tell whether flyctl is signed in to Fly.";
const SIGNED_OUT = "ok Signed out of Fly (fly auth logout).";
const PASTE_PROMPT = "Fly organization token";

/** Without a terminal nothing is made unless the command line says that it is meant. */
const MEANT = ["--device-name", "Studio"];

const offered = (w: World) => w.prompt.selects.find((s) => s.question === QUESTION);
const stayAsked = (w: World) => w.prompt.asked.filter((q) => q.startsWith("Stay signed in to Fly"));
const fresh = (setUp: (w: World) => void = () => undefined): World => {
  const w = freshFlyAnswers(new World());
  setUp(w);
  return w;
};

describe("the Fly token at a terminal", () => {
  it("flyctl signed in: Create one with flyctl, as before; at the end setup asks about that login, default stay (S-4)", async () => {
    const w = fresh((x) => (x.flyctlAvailable = true));
    await w.init();
    expect(offered(w)).toEqual({ question: QUESTION, labels: [WITH_FLYCTL, PASTE], default: "flyctl" });
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly tokens create org"]);
    expect(w.flyctlTokens).toEqual([{ org: "personal", expiryHours: DEFAULTS.flyTokenExpiryHours }]);
    expect(w.prompt.asked).toContain("Fly organization");
    expect(w.prompt.asked).not.toContain(PASTE_PROMPT);
    expect(stayAsked(w)).toEqual([BEFORE]);
    expect(w.prompt.asked.at(-1)).toBe(BEFORE);
    expect(w.prompt.asked.some((q) => q.includes("Cloudflare"))).toBe(false);
    expect(w.flyctlSignedIn).toBe(true);
  });

  it("the owner can end a login from before setup at the end", async () => {
    const w = fresh((x) => (x.flyctlAvailable = true));
    w.prompt.on(/^Stay signed in to Fly with the flyctl login you had before setup/, false);
    await w.init();
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly tokens create org", "fly auth logout"]);
    expect(w.output()).toContain(SIGNED_OUT);
    expect(w.flyctlSignedIn).toBe(false);
  });

  it("a login setup made and left behind (no more input at the sign-out question) is asked about in the next run", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    w.prompt.on(
      /^Stay signed in to Fly with flyctl on this Mac/,
      () => {
        throw aborted("No more input.");
      },
      1,
    );
    await w.init();
    expect(w.flyctlSignedIn).toBe(true);
    w.publish("1.3.0");
    w.flyctlRuns = [];
    w.prompt.asked = [];
    w.prompt.on(/^Stay signed in to Fly with the flyctl login you had before setup/, false);
    await w.init();
    expect(stayAsked(w)).toEqual([BEFORE]);
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly tokens create org", "fly auth logout"]);
    expect(w.flyctlSignedIn).toBe(false);
  });

  it("whoami failing for another reason than a missing login: setup signs in again, and that login stays the owner's (default stay)", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyWhoami = ["unknown"];
    });
    await w.init();
    expect(w.out).toContain(UNKNOWN);
    expect(offered(w)).toEqual({ question: QUESTION, labels: ["Sign in to Fly in the browser", PASTE], default: "login" });
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly auth login", "fly tokens create org"]);
    expect(stayAsked(w)).toEqual([BEFORE]);
    expect(w.flyctlSignedIn).toBe(true);
  });

  it("a failed sign-in that left a login whoami cannot check: the owner pastes a token, and setup offers to end that login", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
      x.flyLogin = "fails-after-saving";
      x.flyWhoami = ["signed-out", "unknown"];
    });
    await w.init();
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(stayAsked(w)).toEqual([STAY]);
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly auth login", "fly auth whoami", "fly auth logout"]);
  });

  it("the org token lives flyTokenExpiryHours only in a run that mints the router's deploy token, else setupFlyOrgTokenHours", async () => {
    const w = fresh((x) => (x.flyctlAvailable = true));
    await w.init();
    w.publish("1.3.0");
    await w.init();
    w.t += (DEFAULTS.flyTokenExpiryHours - 24 * 20) * 3600_000; // 20 days left: the router gets a new deploy token
    w.prompt.on(/Give the router a new Fly token/, true);
    await w.init();
    expect(w.flyctlTokens.map((t) => t.expiryHours)).toEqual([
      DEFAULTS.flyTokenExpiryHours,
      DEFAULTS.setupFlyOrgTokenHours,
      DEFAULTS.flyTokenExpiryHours,
    ]);
    expect(w.flyApp().app.deployTokens).toHaveLength(2);
  });

  it("flyctl not signed in: signs in in the browser showing only the address, makes the token, signs out at the end by default", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    await w.init();
    expect(offered(w)).toEqual({ question: QUESTION, labels: ["Sign in to Fly in the browser", PASTE], default: "login" });
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly auth login", "fly tokens create org", "fly auth logout"]);
    const out = w.out;
    expect(out.indexOf(SIGN_IN)).toBeGreaterThanOrEqual(0);
    expect(out.indexOf(URL_LINE)).toBe(out.indexOf(SIGN_IN) + 1);
    expect(out[out.indexOf(URL_LINE) + 1]).toBe("ok Signed in to Fly.");
    expect(w.prompt.asked).not.toContain(PASTE_PROMPT);
    // At the end: default no, then `fly auth logout`.
    expect(w.prompt.asked.at(-1)).toBe(STAY);
    expect(w.prompt.asked.some((q) => q.includes("Cloudflare"))).toBe(false);
    expect(w.prompt.asked.filter((q) => q === STAY)).toHaveLength(1);
    expect(w.output()).toContain(SIGNED_OUT);
    expect(w.flyctlSignedIn).toBe(false);
  });

  it("keeps the login setup made when the owner stays signed in", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    w.prompt.on(/^Stay signed in to Fly/, true);
    await w.init();
    expect(w.flyctlRuns).not.toContain("fly auth logout");
    expect(w.flyctlSignedIn).toBe(true);
    expect(w.output()).toContain("flyctl keeps the login in ~/.fly. Sign out with `fly auth logout`.");
  });

  it("flyctl missing, Homebrew present: installs flyctl with its progress, signs in, makes the token; says once that it stays installed", async () => {
    const w = fresh((x) => {
      x.brewAvailable = true;
      x.flyctlSignedIn = false;
    });
    await w.init();
    expect(offered(w)).toEqual({ question: QUESTION, labels: ["Install flyctl with Homebrew, then sign in in the browser", PASTE], default: "install" });
    expect(w.flyctlRuns).toEqual(["brew install flyctl", "fly auth whoami", "fly auth login", "fly tokens create org", "fly auth logout"]);
    expect(w.output()).toContain("Installing flyctl with Homebrew (brew install flyctl).");
    expect(w.out.filter((l) => l.includes("leaves it installed"))).toEqual([INSTALLED]);
    expect(w.output()).toContain(URL_LINE);
    expect(w.prompt.asked).toContain(STAY);
    expect(w.flyctlAvailable).toBe(true);
  });

  it("a flyctl that Homebrew installs and that is signed in already (a login from before setup): no sign-in, asked about at the end", async () => {
    const w = fresh((x) => (x.brewAvailable = true));
    await w.init();
    expect(w.flyctlRuns).toEqual(["brew install flyctl", "fly auth whoami", "fly tokens create org"]);
    expect(stayAsked(w)).toEqual([BEFORE]);
    expect(w.flyctlSignedIn).toBe(true);
  });

  it("flyctl and Homebrew missing: the paste prompt as before, with one line on how to install flyctl", async () => {
    const w = fresh();
    await w.init();
    expect(offered(w)).toBeUndefined();
    expect(w.out.slice(w.out.indexOf(DASHBOARD), w.out.indexOf(DASHBOARD) + 2)).toEqual([DASHBOARD, NO_BREW]);
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.flyctlRuns).toEqual([]);
  });

  it("the owner can paste instead in every case", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    w.prompt.on(/^Setup needs a Fly organization token/, "paste");
    await w.init();
    expect(w.flyctlRuns).toEqual(["fly auth whoami"]);
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.prompt.asked.some((q) => q.startsWith("Stay signed in to Fly"))).toBe(false);

    // A login of the owner's that setup does not use is not asked about.
    const own = fresh((x) => (x.flyctlAvailable = true));
    own.prompt.on(/^Setup needs a Fly organization token/, "paste");
    await own.init();
    expect(own.flyctlRuns).toEqual(["fly auth whoami"]);
    expect(stayAsked(own)).toEqual([]);
  });

  it("a pasted token without its scheme gets FlyV1 (a macaroon) or Bearer (another token)", async () => {
    for (const [pasted, header] of [
      ["fm2_pasted_org_token_xx", "FlyV1 fm2_pasted_org_token_xx"],
      ["0123456789abcdef0123456789abcdef", "Bearer 0123456789abcdef0123456789abcdef"],
    ] as const) {
      const w = fresh();
      w.fly.orgTokens.set(header, "personal");
      w.prompt.on(/^Fly organization token$/, pasted);
      await w.init();
      expect(w.prompt.asked).toContain(PASTE_PROMPT);
      expect(w.flyApp().app.machines).toHaveLength(1);
    }
  });

  it("a failed install says so, then the owner pastes a token", async () => {
    const w = fresh((x) => {
      x.brewAvailable = true;
      x.brewInstallWorks = false;
    });
    await w.init();
    expect(w.flyctlRuns).toEqual(["brew install flyctl"]);
    expect(w.out).toContain("! Homebrew could not install flyctl (`brew install flyctl` exited with 1; its output is above).\nPaste a token instead.");
    expect(w.out.at(w.out.lastIndexOf(DASHBOARD) - 1)).toMatch(/^! Homebrew could not install flyctl/);
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.prompt.asked.some((q) => q.startsWith("Stay signed in to Fly"))).toBe(false);
  });

  it("a failed sign-in says so, then the owner pastes a token; there is nothing to sign out of", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
      x.flyLogin = "fails";
    });
    await w.init();
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly auth login", "fly auth whoami"]);
    expect(w.out).toContain("! The Fly sign-in failed (`fly auth login` exited with 1).\nError: failed to log in, please try again\nPaste a token instead.");
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.prompt.asked.some((q) => q.startsWith("Stay signed in to Fly"))).toBe(false);
  });

  it("an abandoned sign-in ends after setupFlyLoginTimeoutMs, then the owner pastes a token", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
      x.flyLogin = "abandoned";
    });
    await w.init();
    expect(w.flyLoginLimits).toEqual([DEFAULTS.setupFlyLoginTimeoutMs]);
    expect(w.out).toContain(`! The Fly sign-in did not finish within ${MINUTES}.\nPaste a token instead.`);
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.prompt.asked.some((q) => q.startsWith("Stay signed in to Fly"))).toBe(false);
  });

  it("a sign-in flyctl saved before it failed is setup's: the token is made and the sign-out question comes", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
      x.flyLogin = "fails-after-saving";
    });
    await w.init();
    expect(w.flyctlRuns).toEqual(["fly auth whoami", "fly auth login", "fly auth whoami", "fly tokens create org", "fly auth logout"]);
    expect(w.prompt.asked).not.toContain(PASTE_PROMPT);
    expect(w.prompt.asked).toContain(STAY);
  });

  it("a token flyctl cannot make: says so, then the owner pastes one; the login setup made is still offered to end", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
      x.flyTokenWorks = false;
    });
    await w.init();
    expect(w.out).toContain("! fly tokens create org failed (exit 1).\nError: Not authorized to manage this organization.\nPaste a token instead.");
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.prompt.asked).toContain(STAY);
    expect(w.flyctlRuns.at(-1)).toBe("fly auth logout");
  });

  it("a run that stops later still offers to sign out of the login it made", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    w.router.unhealthyChecks = 1_000_000;
    await expect(w.init()).rejects.toMatchObject({ code: "router_unreachable" });
    expect(w.prompt.asked).toContain(STAY);
    expect(w.flyctlRuns.at(-1)).toBe("fly auth logout");
  });

  it("no more input at the organization question stops setup as at any question, without the paste prompt", async () => {
    const w = fresh((x) => (x.flyctlAvailable = true));
    w.prompt.on(/^Fly organization$/, () => {
      throw aborted("No more input.");
    });
    await expect(w.init()).rejects.toMatchObject({ code: "aborted" });
    expect(w.prompt.asked).not.toContain(PASTE_PROMPT);
  });

  it("each run that uploads asks for the token again, with the same flow", async () => {
    const w = fresh((x) => {
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    await w.init();
    w.prompt.selects = [];
    w.publish("1.3.0");
    await w.init();
    expect(offered(w)).toEqual({ question: QUESTION, labels: ["Sign in to Fly in the browser", PASTE], default: "login" });
    expect(w.flyctlRuns.filter((r) => r === "fly auth login")).toHaveLength(2);
    expect(w.flyctlRuns.filter((r) => r === "fly auth logout")).toHaveLength(2);
  });
});

describe("the Fly token without a terminal, and with --dry-run: as in 0.1.0", () => {
  it("no terminal: flyctl only when it is installed; no whoami, no sign-in, no install, no hint", async () => {
    const w = fresh((x) => {
      x.prompt.interactive = false;
      x.brewAvailable = true;
    });
    await w.init(MEANT);
    expect(offered(w)).toBeUndefined();
    expect(w.out).toContain(DASHBOARD);
    expect(w.out).not.toContain(NO_BREW);
    expect(w.prompt.asked).toContain(PASTE_PROMPT);
    expect(w.flyctlRuns).toEqual([]);

    const installed = fresh((x) => {
      x.prompt.interactive = false;
      x.flyctlAvailable = true;
    });
    await installed.init(MEANT);
    expect(offered(installed)).toEqual({ question: QUESTION, labels: [WITH_FLYCTL, PASTE], default: "flyctl" });
    expect(installed.flyctlRuns).toEqual(["fly tokens create org"]);
  });

  it("no terminal and flyctl not signed in: the token fails and setup stops, as in 0.1.0", async () => {
    const w = fresh((x) => {
      x.prompt.interactive = false;
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    await expect(w.init(MEANT)).rejects.toThrow("fly tokens create org failed");
    expect(w.flyctlRuns).toEqual(["fly tokens create org"]);
    expect(w.prompt.asked).not.toContain(PASTE_PROMPT);
  });

  it("--dry-run: the paste prompt as before; nothing installed and no sign-in", async () => {
    const w = fresh((x) => {
      x.brewAvailable = true;
      x.flyctlAvailable = true;
      x.flyctlSignedIn = false;
    });
    await w.init(["--dry-run"]);
    expect(w.flyctlRuns).toEqual([]);
    expect(w.out).toContain(DASHBOARD);
    expect(w.out).toContain("[dry run] Fly organization token → (placeholder secret)");
    expect(w.output()).not.toContain("fly auth login");
    expect(w.output()).not.toContain("brew install");
  });
});
