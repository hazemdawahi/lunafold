import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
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
