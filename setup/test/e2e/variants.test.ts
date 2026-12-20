import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { CLAUDE_TOKEN, HOME, INSTALL_SH, World, freshFlyAnswers } from "../helpers/world.ts";

const vars = (w: World) => w.worker().config.vars as Record<string, string>;

describe("plans", () => {
  it("Cloudflare Free and Fly Free: no Paid limits, 5 GB volume, FLY_PLAN free, no Cloudflare spend-limit step", async () => {
    const w = freshFlyAnswers(new World());
    w.prompt.on(/Workers plan/, "free").on(/Which Fly plan/, "free");
    await w.init();
    expect(w.worker().config.limits).toBeUndefined();
    expect(vars(w).LUNAFOLD_PLAN).toBe("free");
    expect(vars(w).FLY_PLAN).toBe("free");
    expect(w.flyApp().app.volumes[0]?.sizeGb).toBe(5);
    expect(w.prompt.asked.some((q) => q.includes("Cloudflare spending limits"))).toBe(false);
    expect(w.output()).toContain("Fly stops every machine after 5 minutes");
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    expect(cfg.plan).toBe("free");
  });

  it("Paid asks for the spending limits and records the confirmation", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    expect(w.prompt.asked).toContain("Have you set the Cloudflare spending limits?");
    expect(w.prompt.asked).toContain("Have you set a Fly spend alert?");
    expect(w.output()).toContain("Billing → Spend limits");
    expect((w.state().cloudflare as Record<string, unknown>).spendLimitsConfirmedAt).toEqual(expect.any(Number));
  });
});

describe("own Linux machine", () => {
  it("over SSH: enrollment code and credential in the stdin script, never in the one-liner or on disk", async () => {
    const w = new World();
    w.prompt
      .on(/Where should sessions continue/, "own")
      .on(/How should setup install/, "ssh")
      .on(/SSH host/, "me@box.example.com")
      .on(/How should the cloud machine sign in/, "api_key")
      .on(/Paste the API key/, "sk-ant-api03-test-key-not-real-000000");
    await w.init();
    expect(w.sshScripts).toHaveLength(1);
    const { host, script } = w.sshScripts[0] ?? { host: "", script: "" };
    expect(host).toBe("me@box.example.com");
    const code = w.router.deployments.get("lunafold")?.enrollmentCodes[0];
    expect(script).toContain(`LUNAFOLD_ENROLL_CODE=${code}`);
    expect(script).toContain("ANTHROPIC_API_KEY=sk-ant-api03-test-key-not-real-000000");
    // machine.md §6: the packaged install.sh verbatim, then lunafold_install with the secrets in a here-document.
    const head = `LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}`;
    expect(script.startsWith(head)).toBe(true);
    const call = script.slice(head.length).split("\n");
    expect(call[0]).toBe(`lunafold_install --image '${w.digests.image.reference}' --env-stdin <<'LUNAFOLD_ENV'`);
    expect(call.slice(1, -2).map((l) => l.split("=")[0])).toEqual([
      "LUNAFOLD_ROUTER_URL",
      "LUNAFOLD_ENROLL_CODE",
      "ANTHROPIC_API_KEY",
      "LUNAFOLD_AGENT_CREDENTIAL_SET_AT",
    ]);
    expect(call.slice(-2)).toEqual(["LUNAFOLD_ENV", ""]);
    execFileSync("sh", ["-n"], { input: script });
    expect(vars(w).LUNAFOLD_MACHINE_PROVIDER).toBe("own");
    expect(vars(w).LUNAFOLD_MACHINE_IMAGE).toBe(w.digests.image.reference);
    expect(vars(w).FLY_APP_NAME).toBeUndefined();
    expect((w.state().own as Record<string, unknown>).image).toBe(w.digests.image.reference);
    expect(w.worker().config.secrets).toEqual({ required: ["LUNAFOLD_BOOTSTRAP_SHA256"] });
    expect(w.router.deployments.get("lunafold")?.bootstraps[0]?.machine).toEqual({ provider: "own", name: "Own machine" });
    expect(w.output()).toContain("bills every token");
    expect(w.fs.allText()).not.toContain("sk-ant-api03");
    expect(w.fly.calls).toHaveLength(0);
  });

  it("with the one-liner: router URL and enrollment code only; the credential is asked on the host", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "own").on(/How should setup install/, "oneliner");
    await w.init();
    const line = w.out.find((l) => l.startsWith("f=$(mktemp)")) ?? "";
    const code = w.router.deployments.get("lunafold")?.enrollmentCodes[0] ?? "none";
    const sha = createHash("sha256").update(INSTALL_SH).digest("hex");
    expect(line).toBe(
      `f=$(mktemp) && curl -fsSL https://raw.githubusercontent.com/hazemdawahi/lunafold/v1.2.3/deploy/install.sh -o "$f" && ` +
        `if [ "$(sha256sum "$f" | cut -d' ' -f1)" = "${sha}" ]; then sh "$f" --router-url https://lunafold.owner.workers.dev ` +
        `--enroll-code ${code} --image '${w.digests.image.reference}'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`,
    );
    expect(line).not.toContain(CLAUDE_TOKEN);
    execFileSync("sh", ["-n", "-c", line]);
    expect(w.prompt.asked.some((q) => /sign in to Claude/.test(q))).toBe(false);
    expect(w.prompt.asked).toContain("Press Enter after the command has finished on the machine.");
    expect(w.state().done).toMatchObject({ machineSecrets: expect.any(Number) });
  });

  it("stops with a clear error when the SSH install fails, and finishes on the re-run", async () => {
    const w = new World();
    w.prompt
      .on(/Where should sessions continue/, "own")
      .on(/How should setup install/, "ssh")
      .on(/SSH host/, "box")
      .on(/How should the cloud machine sign in/, "oauth");
    w.sshExit = 3;
    await expect(w.init()).rejects.toMatchObject({ code: "ssh_failed" });
    w.sshExit = 0;
    // The enrollment code of the first run died with it: the re-run recovers and mints a new one.
    await w.init();
    const d = w.router.deployments.get("lunafold");
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]?.script).toContain(`LUNAFOLD_ENROLL_CODE=${d?.enrollmentCodes.at(-1)}`);
    expect(d?.bootstraps.at(-1)?.recover).toBe(true);
    expect(w.keychain.get("device-token")).toBe(w.router.liveToken("lunafold", "laptop"));
  });

  it("tells an SSH connection that failed (ssh's own exit 255) from an installer that failed", async () => {
    const stopped = async (exit: number): Promise<unknown> => {
      const w = new World();
      w.prompt
        .on(/Where should sessions continue/, "own")
        .on(/How should setup install/, "ssh")
        .on(/SSH host/, "me@box")
        .on(/How should the cloud machine sign in/, "oauth");
      w.sshExit = exit;
      return w.init().then(
        () => null,
        (e: unknown) => e,
      );
    };
    expect(await stopped(255)).toMatchObject({
      code: "ssh_failed",
      message: "Could not connect to me@box over SSH (ssh exit 255).",
      hint: "ssh's own message is above. Check that `ssh me@box true` works from this Mac, then re-run setup.",
    });
    expect(await stopped(1)).toMatchObject({
      code: "ssh_failed",
      message: "Installing on me@box failed (exit 1).",
      hint: "Fix the problem shown above and re-run setup; it continues from here.",
    });
  });

  // D-339: setup says the machine is installed only once the router shows it online.
  const sshOwn = (w: World): World => {
    w.prompt
      .on(/Where should sessions continue/, "own")
      .on(/How should setup install/, "ssh")
      .on(/SSH host/, "me@box")
      .on(/How should the cloud machine sign in/, "oauth");
    return w;
  };

  it("says the machine is installed only once the router shows it online", async () => {
    const w = sshOwn(new World());
    w.router.ownMachineState = "not_configured";
    let reads = 0;
    const view = w.router.machineView.bind(w.router);
    w.router.machineView = () => {
      if (++reads === 4) w.router.ownMachineState = "ready"; // the runner enrolls a few seconds after install.sh
      return view();
    };
    const t0 = w.t;
    await w.init();
    // One read before the install (no runner to replace), then until the router shows the machine ready.
    expect(reads).toBe(4);
    expect(w.t - t0).toBeLessThan(DEFAULTS.wsCloseGraceMs);
    expect(w.out).toContain("ok Own machine installed and online.");
    expect(w.output()).not.toContain("Own machine installed.\n");
    expect((w.state().own as Record<string, unknown>).onlineAt).toEqual(expect.any(Number));
  });

  it("a machine that does not come online: setup waits setupOwnMachineOnlineMs, says what is wrong and the one thing to do", async () => {
    const w = sshOwn(new World());
    w.router.ownMachineState = "not_configured";
    const t0 = w.t;
    await w.init();
    const out = w.output();
    expect(out).not.toContain("Own machine installed");
    expect(out).toContain("! The machine on me@box is not online after 2 minutes: the router has not seen it enroll.");
    expect(out).toContain(
      "The one thing to do: on the server, run `docker logs --tail 20 lunafold-machine` (`sudo docker logs ...` when your user may not use Docker) " +
        "and fix what its last lines say. Most often the server cannot reach https://lunafold.owner.workers.dev over HTTPS (port 443 out).",
    );
    expect(out).toMatch(/It comes online by itself once it can \(its enrollment code works until .+\); `npx lunafold init` looks again\./);
    expect(w.t - t0).toBeGreaterThanOrEqual(DEFAULTS.setupOwnMachineOnlineMs);
    expect((w.state().own as Record<string, unknown>).onlineAt).toBeUndefined();
    // The next run installs nothing and looks again, through the lunafold CLI (that run has no admin token).
    w.router.ownMachineState = "ready";
    const scripts = w.sshScripts.length;
    await w.init();
    expect(w.sshScripts).toHaveLength(scripts);
    expect(w.out).toContain("ok Own machine online.");
    expect((w.state().own as Record<string, unknown>).onlineAt).toEqual(expect.any(Number));
  });

  it("the pasted line that leaves no machine: the one thing to do is to fix what it said and run it again", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "own").on(/How should setup install/, "oneliner");
    w.router.ownMachineState = "not_configured";
    await w.init();
    const out = w.output();
    expect(out).not.toContain("Own machine installed");
    expect(out).toContain("! The machine is not online after 2 minutes: the router has not seen it enroll.");
    expect(out).toContain("The one thing to do: if the line you ran on the server stopped with an error, fix what it said and run the line again;");
  });

  it("after an update only the new runner counts: a ready inside the old runner's wsCloseGraceMs does not", async () => {
    const w = sshOwn(new World());
    await w.init();
    w.publish("1.2.4");
    const t0 = w.t;
    await w.init();
    expect(w.t - t0).toBeGreaterThanOrEqual(DEFAULTS.wsCloseGraceMs);
    expect(w.out).toContain(`ok Own machine updated to ${w.digests.image.reference} and online.`);
    // An update whose runner never connects: the router shows the machine offline once the old one's grace is over.
    w.publish("1.2.5");
    w.router.ownMachineState = "offline";
    await w.init();
    expect(w.output()).not.toContain("Own machine updated to " + w.digests.image.reference);
    expect(w.output()).toContain("! The machine on me@box is not online after 2 minutes: the router shows it offline.");
    expect((w.state().own as Record<string, unknown>).onlineAt).toBeUndefined();
  });

  it("a new release updates the machine over SSH with only --image, no secrets (S-3)", async () => {
    const w = new World();
    w.prompt
      .on(/Where should sessions continue/, "own")
      .on(/How should setup install/, "ssh")
      .on(/SSH host/, "box")
      .on(/How should the cloud machine sign in/, "oauth");
    await w.init();
    w.publish("1.2.4");
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]).toEqual({ host: "box", script: `LUNAFOLD_INSTALL_DEFER=1\n${INSTALL_SH}lunafold_install --image '${w.digests.image.reference}'\n` });
    expect(w.digests.image.reference).toMatch(/:1\.2\.4@sha256:/);
    expect((w.state().own as Record<string, unknown>).image).toBe(w.digests.image.reference);
    expect(vars(w).LUNAFOLD_MACHINE_IMAGE).toBe(w.digests.image.reference);
    // Up to date: nothing is streamed again.
    await w.init();
    expect(w.sshScripts).toHaveLength(2);
  });

  it("a new release prints the update one-liner with only --image and waits for the owner", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "own").on(/How should setup install/, "oneliner");
    await w.init();
    w.publish("1.2.4");
    const lines = w.out.length;
    const pauses = w.prompt.asked.filter((q) => q.startsWith("Press Enter after the command")).length;
    await w.init();
    const line = w.out.slice(lines).find((l) => l.startsWith("f=$(mktemp)")) ?? "";
    expect(line).toContain("/v1.2.4/deploy/install.sh");
    expect(line).toContain(`then sh "$f" --image '${w.digests.image.reference}'; else echo "install.sh: checksum mismatch" >&2; fi; rm -f "$f"`);
    expect(line).not.toContain("--enroll-code");
    expect(w.prompt.asked.filter((q) => q.startsWith("Press Enter after the command"))).toHaveLength(pauses + 1);
    expect((w.state().own as Record<string, unknown>).image).toBe(w.digests.image.reference);
  });
});

describe("no cloud machine", () => {
  it("bootstraps with provider none and touches no machine", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "none");
    await w.init();
    expect(vars(w).LUNAFOLD_MACHINE_PROVIDER).toBe("none");
    expect(w.router.deployments.get("lunafold")?.bootstraps[0]?.machine?.provider).toBe("none");
    expect(w.fly.calls).toHaveLength(0);
    expect(w.sshScripts).toHaveLength(0);
    expect(w.prompt.asked.some((q) => /sign in to Claude/.test(q))).toBe(false);
  });
});

describe("custom domain (D-47)", () => {
  it("routes the Worker to the host, uses it as origin and RP ID, turns on Always Use HTTPS by API", async () => {
    const w = new World();
    w.cf.zones.set("zone1", { name: "example.com", alwaysHttps: false });
    w.prompt.on(/Where should sessions continue/, "none");
    await w.init(["--domain", "files.example.com"]);
    const c = w.worker().config;
    expect(c.routes).toEqual([{ pattern: "files.example.com", custom_domain: true }]);
    expect(vars(w).LUNAFOLD_ORIGIN).toBe("https://files.example.com");
    expect(vars(w).LUNAFOLD_RP_ID).toBe("files.example.com");
    expect(w.cf.zones.get("zone1")?.alwaysHttps).toBe(true);
    expect((w.state().router as Record<string, unknown>).alwaysUseHttps).toBe("api");
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    expect(cfg.routerUrl).toBe("https://files.example.com");
    expect(w.output()).toContain("https://files.example.com/setup#code=");
    expect(w.output()).toContain("turns off Browser Integrity Check for URI paths starting with /dav/: https://developers.cloudflare.com/waf/tools/browser-integrity-check/");
  });

  it("asks the owner to turn on Always Use HTTPS when the credential may not, and waits for it", async () => {
    const w = new World();
    w.cf.zones.set("zone1", { name: "example.com", alwaysHttps: false });
    w.cf.httpsWriteDenied = true;
    w.cf.httpsReadDenied = true;
    w.prompt.on(/Where should sessions continue/, "none").on(/Serve Lunafold on a custom domain/, true).on(/Host name/, "files.example.com");
    let confirms = 0;
    w.prompt.on(/Is "Always Use HTTPS" on/, () => ++confirms > 1);
    await w.init();
    expect(w.output()).toContain("ssl-tls/edge-certificates");
    expect(confirms).toBe(2);
    expect((w.state().router as Record<string, unknown>).alwaysUseHttps).toBe("owner");
  });

  it("refuses a host whose zone is not in the account", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "none");
    await expect(w.init(["--domain", "files.example.org"])).rejects.toMatchObject({ code: "zone_not_found" });
    expect(w.cf.workers.size).toBe(0);
  });
});

describe("other options", () => {
  it("s3 storage: scoped R2 token secrets and S3 vars, no R2 binding", async () => {
    const w = new World();
    w.prompt
      .on(/Where should sessions continue/, "none")
      .on(/Access Key ID/, "c".repeat(32))
      .on(/Secret Access Key/, "d".repeat(64))
      .on(/limited to object read and write/, true);
    await w.init(["--storage", "s3"]);
    const c = w.worker().config;
    expect(c.r2_buckets).toBeUndefined();
    const bucket = [...w.cf.buckets.keys()][0];
    expect(vars(w)).toMatchObject({
      LUNAFOLD_STORAGE: "s3",
      S3_ENDPOINT: `https://${"a".repeat(32)}.r2.cloudflarestorage.com`,
      S3_BUCKET: bucket,
      S3_REGION: "auto",
    });
    expect(w.worker().secrets.S3_ACCESS_KEY_ID).toBe("c".repeat(32));
    expect(w.worker().secrets.S3_SECRET_ACCESS_KEY).toBe("d".repeat(64));
    expect(w.fs.allText()).not.toContain("d".repeat(64));
  });

  it("dev mode builds the binary from the checkout and uses --image", async () => {
    const w = new World();
    const image = `ghcr.io/hazemdawahi/lunafold-machine:dev@sha256:${"f".repeat(64)}`;
    w.prompt.on(/Where should sessions continue/, "fly").on(/How should the cloud machine sign in/, "oauth");
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    expect(w.goBuilds).toBe(1);
    expect(w.downloaded).toHaveLength(0);
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toBe("dev binary");
    expect(w.flyApp().app.creates[0]?.image).toBe(image);
    expect(vars(w).LUNAFOLD_MACHINE_IMAGE).toBe(image);
  });

  it("dev mode with an own machine prints copy instructions for the checkout's install.sh", async () => {
    const w = new World();
    const image = `ghcr.io/hazemdawahi/lunafold-machine:dev@sha256:${"f".repeat(64)}`;
    w.fs.writeSync("/src/lunafold/deploy/install.sh", INSTALL_SH);
    w.prompt.on(/Where should sessions continue/, "own").on(/How should setup install/, "oneliner");
    await w.init(["--dev", "/src/lunafold", "--image", image]);
    const out = w.output();
    expect(out).toContain("scp '/src/lunafold/deploy/install.sh' <machine>:lunafold-install.sh");
    expect(out).toContain(`= "${createHash("sha256").update(INSTALL_SH).digest("hex")}" ] && sh lunafold-install.sh --router-url https://lunafold.owner.workers.dev`);
    expect(out).not.toContain("raw.githubusercontent.com");
  });

  it("mints the Fly org token with flyctl when the owner prefers it", async () => {
    const w = freshFlyAnswers(new World());
    w.flyctlAvailable = true;
    await w.init();
    expect(w.flyctlTokens).toEqual([{ org: "personal", expiryHours: 8760 }]);
    expect(w.prompt.asked.some((q) => q === "Fly organization token")).toBe(false);
  });

  it("uses CLOUDFLARE_API_TOKEN instead of a login", async () => {
    const w = freshFlyAnswers(new World());
    w.env.CLOUDFLARE_API_TOKEN = "scoped-cf-token-for-tests";
    await w.init();
    expect(w.cf.logins).toBe(0);
    expect(w.cf.logouts).toBe(0);
    expect(w.cf.wranglerInits.every((o) => o.apiToken === "scoped-cf-token-for-tests")).toBe(true);
    expect(w.fs.allText()).not.toContain("scoped-cf-token-for-tests");
  });

  it("keeps the wrangler login when the owner asks to stay signed in", async () => {
    const w = freshFlyAnswers(new World());
    w.prompt.on(/Stay signed in to Cloudflare/, true);
    await w.init();
    expect(w.cf.logins).toBe(1);
    expect(w.cf.logouts).toBe(0);
    expect(w.output()).toContain("your own wrangler commands use it after `npx wrangler auth keyring enable`");
  });

  it("tells the owner when wrangler moved their own plaintext login into its keyring store", async () => {
    const w = freshFlyAnswers(new World());
    w.cf.loggedIn = true;
    const orig = w.cf.wrangler.bind(w.cf);
    let first = true;
    w.cf.wrangler = (o) => {
      const wr = orig(o);
      return {
        ...wr,
        whoami: async () => {
          const r = await wr.whoami();
          const migrated = first;
          first = false;
          return migrated ? { ...r, migratedPlaintextLogin: true } : r;
        },
      };
    };
    w.prompt.on(/Stay signed in to Cloudflare/, true);
    await w.init();
    expect(w.output()).toContain("wrangler moved your existing Cloudflare login from its plaintext file into its keyring store");
    expect(w.output()).toContain("readable without a prompt by any program running as you");
    expect(w.cf.logouts).toBe(0);
  });

  it("asks about a wrangler login that existed before setup, says who can read it, and signs out on no (S-4)", async () => {
    const w = freshFlyAnswers(new World());
    w.cf.loggedIn = true;
    await w.init();
    expect(w.cf.logins).toBe(0);
    const q = w.prompt.asked.find((x) => /Stay signed in to Cloudflare/.test(x)) ?? "";
    expect(q).toContain("the wrangler login you had before setup");
    expect(q).toContain("Any program running as you can read that login");
    expect(w.cf.logouts).toBe(1);
    expect(w.cf.loggedIn).toBe(false);

    // Kept by default: the owner's own login stays unless they say no.
    const w2 = new World();
    w2.prompt.on(/Where should sessions continue/, "none");
    w2.cf.loggedIn = true;
    await w2.init();
    expect(w2.prompt.asked.some((x) => x.startsWith("Stay signed in to Cloudflare with the wrangler login you had before setup"))).toBe(true);
    expect(w2.cf.logouts).toBe(0);
  });

  it("a login setup made: the sign-in text and the logout question say that any program running as you can read it", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    expect(w.output()).toContain("any program running as you can read it");
    expect(w.prompt.asked).toContain(
      "Stay signed in to Cloudflare with wrangler on this Mac? Any program running as you can read that login and use your Cloudflare account (the Worker, the bucket, the Fly token).",
    );
    expect(w.cf.logouts).toBe(1);
  });
});

describe("the lunafold command on PATH", () => {
  const line = 'export PATH="$HOME/.lunafold/bin:$PATH" # added by lunafold setup';
  const askedPath = (w: World) => w.prompt.asked.filter((q) => q.includes("PATH"));

  // D-126: no question; one line names the file and how to undo it.
  it("zsh: adds one marked line to ~/.zprofile without asking and names the file and the undo; uninstall removes just that line", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.fs.writeSync(`${HOME}/.zprofile`, 'eval "$(/opt/homebrew/bin/brew shellenv)"\n', 0o600);
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe(`eval "$(/opt/homebrew/bin/brew shellenv)"\n${line}\n`);
    expect(w.fs.files.get(`${HOME}/.zprofile`)?.mode).toBe(0o600);
    expect(w.fs.files.has(`${HOME}/.zshrc`)).toBe(false);
    expect(w.out).toContain(
      'ok Added ~/.lunafold/bin to your PATH in ~/.zprofile with a line marked "# added by lunafold setup" (uninstall removes it): open a new terminal to use the `lunafold` command.',
    );
    // A re-run in the same terminal (its PATH predates the line) adds nothing and asks nothing.
    const before = w.out.length;
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe(`eval "$(/opt/homebrew/bin/brew shellenv)"\n${line}\n`);
    expect(w.out.slice(before).join("\n")).toContain("~/.zprofile puts ~/.lunafold/bin on your PATH: open a new terminal to use the `lunafold` command.");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe('eval "$(/opt/homebrew/bin/brew shellenv)"\n');
    expect(w.output()).toContain("Removed the PATH line setup added to ~/.zprofile.");
  });

  it("--no-modify-path: the profile stays as it is and setup prints the line to add", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    await w.init(["--no-modify-path"]);
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    expect(w.state()?.pathLine).toBeUndefined();
    expect(w.output()).toContain('To use the `lunafold` command, add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
    // setup-state.json keeps the choice: a later plain init prints the line again and writes nothing.
    expect(w.state()?.noModifyPath).toBe(true);
    const before = w.out.length;
    await w.init();
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    expect(w.out.slice(before).join("\n")).toContain('add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
  });

  it("a marked line the owner commented out is the owner's choice: setup adds nothing", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.fs.writeSync(`${HOME}/.zprofile`, `# ${line}\n`);
    await w.init();
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe(`# ${line}\n`);
    expect(w.output()).toContain("~/.zprofile has setup's PATH line commented out");
  });

  it("init --dry-run says what it would add, not that it added it", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    await w.init(["--dry-run"]);
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    expect(w.output()).not.toContain("Added ~/.lunafold/bin");
    expect(w.output()).toContain(`Would add this line to ~/.zprofile:\n  ${line}`);
  });

  it("refuses a Mac older than macOS 13 (Darwin 22)", async () => {
    const w = freshFlyAnswers(new World());
    w.osRelease = "21.6.0";
    await expect(w.init()).rejects.toMatchObject({ code: "unsupported_platform", message: expect.stringContaining("macOS 13") });
  });

  it("asks nothing when ~/.lunafold/bin is on PATH already", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.env.PATH = `${HOME}/.lunafold/bin:/opt/homebrew/bin:/usr/bin:/bin`;
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
  });

  it("bash: the profile a login bash reads (~/.profile when it is the only one), else a new ~/.bash_profile", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/bash";
    w.fs.writeSync(`${HOME}/.profile`, "export EDITOR=vi\n");
    await w.init();
    expect(w.fs.text(`${HOME}/.profile`)).toBe(`export EDITOR=vi\n${line}\n`);
    expect(w.fs.files.has(`${HOME}/.bash_profile`)).toBe(false);
    const fresh = freshFlyAnswers(new World());
    fresh.env.SHELL = "/bin/bash";
    await fresh.init();
    expect(fresh.fs.text(`${HOME}/.bash_profile`)).toBe(`${line}\n`);
    expect(fresh.fs.files.get(`${HOME}/.bash_profile`)?.mode).toBe(0o644);
    // Uninstall: the owner's profile keeps its lines; the one setup created goes, since an empty ~/.bash_profile
    // would hide a later ~/.profile from a login bash.
    for (const x of [w, fresh]) {
      x.prompt.on(/^Remove /, true);
      await x.uninstall();
    }
    expect(w.fs.text(`${HOME}/.profile`)).toBe("export EDITOR=vi\n");
    expect(fresh.fs.files.has(`${HOME}/.bash_profile`)).toBe(false);
    expect(fresh.output()).toContain("Removed ~/.bash_profile, which setup had created for its PATH line.");
  });

  it("zsh with $ZDOTDIR: the line goes to $ZDOTDIR/.zprofile, the one zsh reads", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.env.ZDOTDIR = `${HOME}/.config/zsh`;
    w.fs.writeSync(`${HOME}/.config/zsh/.zshrc`, "setopt autocd\n");
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect(w.fs.text(`${HOME}/.config/zsh/.zprofile`)).toBe(`${line}\n`);
    expect(w.output()).toContain("Added ~/.lunafold/bin to your PATH in ~/.config/zsh/.zprofile with a line marked");
    expect(w.fs.files.has(`${HOME}/.zprofile`)).toBe(false);
    await w.init();
    expect(w.output()).toContain("~/.config/zsh/.zprofile puts ~/.lunafold/bin on your PATH");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.fs.files.has(`${HOME}/.config/zsh/.zprofile`)).toBe(false);
    expect(w.fs.text(`${HOME}/.config/zsh/.zshrc`)).toBe("setopt autocd\n");
  });

  it("a read-only profile stays as it is, and setup prints the line to add", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    w.fs.writeSync(`${HOME}/.zprofile`, "export A=1\n", 0o444);
    await w.init();
    expect(w.fs.text(`${HOME}/.zprofile`)).toBe("export A=1\n");
    expect(w.fs.files.get(`${HOME}/.zprofile`)?.mode).toBe(0o444);
    expect(w.output()).toContain(`Could not write ~/.zprofile: EACCES: permission denied, open '${HOME}/.zprofile'`);
    expect(w.output()).toContain('To use the `lunafold` command, add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
  });

  it("a profile setup cannot read fails neither a finished run nor uninstall's cleanup list", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/bin/zsh";
    // Profiles are read as bytes (lib/shell-path.ts readProfile).
    const readBytes = w.fs.readBytes.bind(w.fs);
    w.fs.readBytes = async (p: string) => {
      if (p === `${HOME}/.zprofile`) throw Object.assign(new Error(`EACCES: permission denied, open '${p}'`), { code: "EACCES" });
      return readBytes(p);
    };
    await w.init();
    await w.init();
    expect(w.doctorRuns).toBe(2);
    expect(askedPath(w)).toEqual([]);
    expect(w.output()).toContain(`Could not read your shell profile: EACCES: permission denied, open '${HOME}/.zprofile'`);
    expect(w.output()).toContain('To use the `lunafold` command, add this line to ~/.zprofile:\n  export PATH="$HOME/.lunafold/bin:$PATH"');
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).toContain('Remove the line ending in "# added by lunafold setup" from ~/.zprofile by hand.');
    expect(w.output()).toContain("security delete-generic-password");
    expect(w.output()).toContain("fly apps destroy");
  });

  it("another login shell: no profile is touched, setup says what to add", async () => {
    const w = freshFlyAnswers(new World());
    w.env.SHELL = "/opt/homebrew/bin/fish";
    await w.init();
    expect(askedPath(w)).toEqual([]);
    expect([...w.fs.files.keys()].filter((k) => k.startsWith(`${HOME}/.`) && !k.startsWith(`${HOME}/.lunafold/`))).toEqual([]);
    expect(w.output()).toContain("To use the `lunafold` command, add ~/.lunafold/bin to your PATH in your shell's startup file");
  });
});

// The status screen's hint for a machine without a device (router/web MachineCard.tsx, `lunafold machine`) names
// `lunafold setup --recover`, which runs `init --recover`: a plain re-run leaves a machine setup set up alone.
describe("a machine the router counts as not set up", () => {
  it("own machine that never enrolled: a re-run prints no command; recovery prints one with a new code", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "own").on(/How should setup install/, "oneliner");
    await w.init();
    const d = w.router.deployments.get("lunafold");
    const oneLiners = () => w.out.filter((l) => l.startsWith("f=$(mktemp)"));
    await w.init();
    expect(d?.enrollmentCodes).toHaveLength(1);
    expect(oneLiners()).toHaveLength(1);
    w.prompt.on(/Keep passkey/, true);
    await w.init(["--recover"]);
    expect(d?.enrollmentCodes).toHaveLength(2);
    expect(oneLiners()).toHaveLength(2);
    expect(oneLiners()[1]).toContain(`--enroll-code ${d?.enrollmentCodes[1]}`);
  });

  it("Fly machine whose device was revoked: a re-run leaves it without one; recovery gives it a new device token", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const d = w.router.deployments.get("lunafold");
    const machine = d?.devices.find((x) => x.kind === "machine");
    if (machine === undefined) throw new Error("no machine device");
    machine.revoked = true; // the Devices page's Revoke
    await w.init();
    expect(w.router.liveToken("lunafold", "machine")).toBeNull();
    w.prompt.on(/Keep passkey/, true);
    await w.init(["--recover"]);
    expect(d?.devices.filter((x) => x.kind === "machine" && !x.revoked)).toHaveLength(1);
    expect(w.router.liveToken("lunafold", "machine")).not.toBeNull();
    expect(w.flyApp().app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.router.liveToken("lunafold", "machine"));
  });
});
