import { describe, expect, it } from "vitest";
import { DEFAULTS, ProviderError } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { API_KEY, FLY_TOKEN, FOLDER, HOME, TMP, World, freshFlyAnswers } from "../helpers/world.ts";

const none = (w: World) => {
  w.prompt.on(/Where should sessions continue/, "none");
  return w;
};

describe("Cloudflare failures", () => {
  it("R2 not enabled: opens the dashboard, waits, retries", async () => {
    const w = none(new World());
    w.cf.notEntitled = 1;
    await w.init();
    expect(w.browserOpened).toEqual(["https://dash.cloudflare.com/?to=/:account/r2/overview"]);
    expect(w.prompt.asked).toContain("Press Enter once R2 is enabled.");
    expect(w.cf.buckets.size).toBe(1);
  });

  it("turns off a public r2.dev URL and refuses a bucket with a custom domain", async () => {
    const w = none(new World());
    await w.init();
    const name = [...w.cf.buckets.keys()][0] as string;
    const b = w.cf.buckets.get(name);
    if (b === undefined) throw new Error("no bucket");
    b.managed = true;
    await w.init();
    expect(b.managed).toBe(false);
    b.customDomains = ["files.example.com"];
    await expect(w.init()).rejects.toMatchObject({ code: "bucket_public" });
  });

  it("registers a workers.dev subdomain, skipping a taken name", async () => {
    const w = none(new World());
    w.cf.subdomain = null;
    w.cf.takenSubdomains.add("owner-s-account");
    let n = 0;
    w.prompt.on(/workers\.dev subdomain/, () => (++n === 1 ? "owner-s-account" : "owner-files"));
    await w.init();
    expect(w.cf.subdomain).toBe("owner-files");
    expect(n).toBe(2);
    expect(JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "").routerUrl).toBe("https://lunafold.owner-files.workers.dev");
  });

  it("recreates a bucket deleted out of band under the same name, without redeploying", async () => {
    const w = none(new World());
    await w.init();
    const name = [...w.cf.buckets.keys()][0] as string;
    const deploys = w.cf.deployCalls.length;
    w.cf.buckets.clear();
    await w.init();
    expect([...w.cf.buckets.keys()]).toEqual([name]);
    expect(w.cf.deployCalls).toHaveLength(deploys);
    expect(w.output()).toContain(`Created R2 bucket ${name}.`);
  });

  it("stops before bootstrap when wrangler deployed to another workers.dev host; the re-run deploys again", async () => {
    const w = none(new World());
    const orig = w.cf.wrangler.bind(w.cf);
    let wrongHost = true;
    w.cf.wrangler = (o) => {
      const wr = orig(o);
      return {
        ...wr,
        deploy: async (a) => {
          const r = await wr.deploy(a);
          return wrongHost ? { ...r, targets: ["https://lunafold.someone-else.workers.dev"] } : r;
        },
      };
    };
    await expect(w.init()).rejects.toMatchObject({ code: "host_mismatch" });
    expect(w.router.deployments.size).toBe(0);
    wrongHost = false;
    await w.init();
    expect(w.cf.deployCalls).toHaveLength(2);
    expect(w.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
  });

  it("does not overwrite someone else's Worker of the same name", async () => {
    const w = none(new World());
    w.cf.workers.set("lunafold", { config: { vars: { LUNAFOLD_ORIGIN: "https://other" } }, secrets: {}, deploys: 1 });
    w.prompt.on(/What should setup do/, "rename").on(/^Worker name$/, "lunafold-two");
    await w.init();
    expect(w.cf.workers.get("lunafold")?.deploys).toBe(1);
    expect(w.worker("lunafold-two").deploys).toBe(1);
  });

  it("a failed deploy still deletes the secrets file; the re-run deploys with a new bootstrap token", async () => {
    const w = none(new World());
    w.cf.failDeploys = 1;
    await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    const first = w.cf.secretsFiles[0];
    expect(first).toBeDefined();
    expect(w.fs.files.has(first?.path ?? "")).toBe(false);
    expect([...w.fs.dirs.keys()].some((d) => d.startsWith(`${TMP}/lunafold-secrets-`))).toBe(false);
    expect(w.cf.logouts).toBe(1); // the failed run still offered the logout of its own login
    await w.init();
    const second = w.cf.secretsFiles[1];
    expect(second?.content.LUNAFOLD_BOOTSTRAP_SHA256).not.toBe(first?.content.LUNAFOLD_BOOTSTRAP_SHA256);
    expect(w.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
  });

  it("removes secrets folders a killed run left behind", async () => {
    const w = none(new World());
    w.fs.writeSync(`${TMP}/lunafold-secrets-abc123/secrets.json`, '{"LUNAFOLD_BOOTSTRAP_SHA256":"x"}', 0o600);
    await w.init();
    expect(w.fs.files.has(`${TMP}/lunafold-secrets-abc123/secrets.json`)).toBe(false);
  });

  it("waits for a new router to answer, and gives up with a clear error", async () => {
    const w = none(new World());
    w.router.unhealthyChecks = 3;
    await w.init();
    expect(w.output()).toContain("new hosts can take a few minutes");
    const w2 = none(new World());
    w2.router.unhealthyChecks = 1_000_000;
    await expect(w2.init()).rejects.toMatchObject({ code: "router_unreachable" });
  });

  it("stops when the router keeps reporting another version than the one setup deployed (C2-16)", async () => {
    const w = none(new World());
    w.router.reportedVersion = "0.0.0-dev";
    const t0 = w.t;
    const err = await w.init().then(
      () => null,
      (e: unknown) => e,
    );
    expect(err).toMatchObject({ code: "router_version_mismatch" });
    expect((err as Error).message).toContain("reports version 0.0.0-dev, but setup 1.2.3 deployed it");
    expect(w.t - t0).toBeGreaterThanOrEqual(DEFAULTS.setupRouterHealthWaitMs);
    // The version the release defines in the bundle passes.
    const ok = none(new World());
    await ok.init();
    expect(ok.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
  });
});

describe("Fly failures", () => {
  it("no capacity in the region: deletes the new volume and moves to the region the owner picks", async () => {
    const w = freshFlyAnswers(new World());
    w.fly.capacityRegions.add("iad");
    let regionAsked = 0;
    w.prompt.on(/Fly region/, () => (++regionAsked === 1 ? "iad" : "fra"));
    await w.init();
    const { app } = w.flyApp();
    expect(app.volumes).toHaveLength(1);
    expect(app.volumes[0]?.region).toBe("fra");
    expect(app.machines[0]?.region).toBe("fra");
    expect(w.fly.calls.filter((c) => c.startsWith("deleteVolume"))).toHaveLength(1);
    expect((w.worker().config.vars as Record<string, string>).FLY_REGION).toBe("fra");
  });

  it("an app name owned by someone else gets a new name", async () => {
    const w = freshFlyAnswers(new World());
    // Make the first attempt collide by pre-taking whatever name comes first.
    const orig = w.fly.provider.bind(w.fly);
    let taken: string | null = null;
    w.fly.provider = (c) => {
      const p = orig(c);
      return {
        ...p,
        createApp: async (o) => {
          if (taken === null) {
            taken = o.name;
            w.fly.takenNames.add(o.name);
          }
          return p.createApp(o);
        },
      };
    };
    await w.init();
    expect(taken).toMatch(/^lunafold-[a-z0-9]{6}$/);
    expect(w.fly.apps.size).toBe(1);
    expect(w.flyApp().name).toMatch(/^lunafold-[a-z0-9]{6}$/);
    expect(w.flyApp().name).not.toBe(taken);
    expect(w.fly.calls.filter((c) => c.startsWith("createApp"))).toHaveLength(2);
  });

  it(`gives up after setupFlyAppNameAttempts taken names`, async () => {
    const w = freshFlyAnswers(new World());
    const orig = w.fly.provider.bind(w.fly);
    w.fly.provider = (c) => {
      const p = orig(c);
      return {
        ...p,
        createApp: async (o) => {
          w.fly.takenNames.add(o.name);
          return p.createApp(o);
        },
      };
    };
    await expect(w.init()).rejects.toMatchObject({ code: "fly_app_name" });
    expect(w.fly.calls.filter((c) => c.startsWith("createApp"))).toHaveLength(DEFAULTS.setupFlyAppNameAttempts);
    expect(w.fly.apps.size).toBe(0);
  });

  it("the first region regions() lists is the default", async () => {
    const w = freshFlyAnswers(new World());
    w.fly.regionList = [
      { code: "fra", name: "Frankfurt, Germany", priceMultiplier: 1.154 },
      { code: "iad", name: "Ashburn, Virginia (US)", priceMultiplier: 1 },
    ];
    await w.init();
    expect(w.flyApp().app.machines[0]?.region).toBe("fra");
    expect((w.worker().config.vars as Record<string, string>).FLY_REGION).toBe("fra");
  });

  it("refuses an app-scoped Fly token before creating anything", async () => {
    const w = freshFlyAnswers(new World());
    w.fly.appTokens.add("FlyV1 fm2_app_scoped_token_xx");
    w.prompt.on(/^Fly organization token$/, "FlyV1 fm2_app_scoped_token_xx");
    await expect(w.init()).rejects.toMatchObject({ code: "fly_token_not_org" });
    expect(w.fly.apps.size).toBe(0);
  });

  it("a running machine is drained through the router before the secrets update", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const { app } = w.flyApp();
    const m = app.machines[0];
    if (m === undefined) throw new Error("no machine");
    // Change the credential: re-running with an expired machine secret state.
    m.state = "started";
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...w.state(), done: { ...(w.state().done as object), machineSecrets: undefined } }), 0o600);
    w.prompt.on(/Did you register a passkey/, true).on(/Continue with recovery/, true);
    await w.init();
    expect(w.router.machineStops).toBe(1);
    expect(app.updates.at(-1)?.skipLaunch).toBe(true);
  });

  it("a router that answers machine_busy (turns running) is followed by Fly's SIGTERM stop", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const { app } = w.flyApp();
    const m = app.machines[0];
    if (m === undefined) throw new Error("no machine");
    m.state = "started";
    w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...w.state(), done: { ...(w.state().done as object), machineSecrets: undefined } }), 0o600);
    w.prompt.on(/Did you register a passkey/, true).on(/Continue with recovery/, true);
    w.router.stopMachineError = new ApiError("router", 409, "machine_busy", "turns are running", false);
    const calls = w.fly.calls.length;
    await w.init();
    expect(w.router.machineStops).toBe(0);
    expect(w.output()).toContain("The router could not stop the machine (turns are running); stopping it through Fly.");
    expect(w.fly.calls.slice(calls)).toContain(`stop ${m.id}`);
    expect(app.updates.at(-1)?.skipLaunch).toBe(true);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.router.liveToken("lunafold", "machine"));
  });

  it("rotates the router's Fly token 30 days before it expires", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    w.t += (8760 - 24 * 20) * 3600_000; // 20 days left
    w.prompt.on(/Give the router a new Fly token/, true);
    await w.init();
    const { app } = w.flyApp();
    expect(app.deployTokens).toHaveLength(2);
    expect(w.worker().secrets.FLY_API_TOKEN).toBe(app.deployTokens[1]?.token);
    expect(w.cf.secretsFiles.at(-1)?.content).toEqual({ FLY_API_TOKEN: app.deployTokens[1]?.token });
  });

  it("refuses a token for another Fly organization", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    w.fly.orgTokens.set("FlyV1 fm2_other_org_token_xx", "acme");
    w.prompt.on(/^Fly organization token$/, "FlyV1 fm2_other_org_token_xx");
    w.publish("1.3.0");
    const { app } = w.flyApp();
    const fly = () => ({ updates: app.updates.length, tokens: app.deployTokens.length, routerToken: w.worker().secrets.FLY_API_TOKEN });
    const before = fly();
    await expect(w.init()).rejects.toMatchObject({ code: "fly_wrong_org" });
    expect(fly()).toEqual(before);
    for (const t of [FLY_TOKEN, "fm2_other_org_token_xx"]) expect(w.fs.allText()).not.toContain(t);
  });

  it("gives the router its deploy token with the FlyV1 scheme when Fly answers it without one", async () => {
    const w = freshFlyAnswers(new World());
    w.fly.deployTokenWithoutScheme = true;
    await w.init();
    const { app } = w.flyApp();
    expect(app.deployTokens[0]?.token).toMatch(/^FlyV1 fm2_/);
    expect(w.worker().secrets.FLY_API_TOKEN).toBe(app.deployTokens[0]?.token);
  });

  it("never stores a deploy token Fly refuses to the router's read; the re-run mints one that works", async () => {
    const w = freshFlyAnswers(new World());
    w.fly.deployTokensRefused = true;
    const err = await w.init().then(
      () => undefined,
      (e: unknown) => e,
    );
    expect(err).toMatchObject({ code: "fly_deploy_token_refused", message: expect.stringContaining("(HTTP 401)") });
    expect(w.cf.workers.size).toBe(0);
    w.fly.deployTokensRefused = false;
    await w.init();
    const { app } = w.flyApp();
    expect(app.deployTokens).toHaveLength(2);
    expect(w.worker().secrets.FLY_API_TOKEN).toBe(app.deployTokens[1]?.token);
  });

  it("a run that stopped after making the app (its volume call got 404) reuses that app, plan and region on the re-run", async () => {
    const w = freshFlyAnswers(new World());
    w.prompt.on(/Which Fly plan/, "free").on(/^Fly region/, "fra");
    const orig = w.fly.provider.bind(w.fly);
    let failVolume = true;
    w.fly.provider = (c) => {
      const p = orig(c);
      return {
        ...p,
        createVolume: async (o) => {
          if (!failVolume) return p.createVolume(o);
          failVolume = false;
          throw new ProviderError("machine_not_found", "create the volume: the app or machine does not exist (HTTP 404): app not found");
        },
      };
    };
    await expect(w.init()).rejects.toMatchObject({ code: "machine_not_found" });
    const { name } = w.flyApp();
    expect(w.state().fly).toMatchObject({ app: name, plan: "free", region: "fra" });
    w.prompt.on(/Which Fly plan|^Fly region/, () => {
      throw new Error("asked again");
    });
    await w.init();
    const { app } = w.flyApp();
    expect([...w.fly.apps.keys()]).toEqual([name]);
    expect(app.volumes).toMatchObject([{ region: "fra", sizeGb: DEFAULTS.flyFreeVolumeMaxGb }]);
    expect(app.machines).toHaveLength(1);
    expect(w.worker().secrets.FLY_API_TOKEN).toBe(app.deployTokens[0]?.token);
  });
});

describe("binary install (SEC-13)", () => {
  it("refuses an archive whose SHA-256 differs from release-digests.json; nothing is bootstrapped", async () => {
    const w = none(new World());
    const url = [...w.downloads.keys()].find((u) => u.includes("darwin-arm64")) as string;
    w.downloads.set(url, new Uint8Array([1, 2, 3]));
    await expect(w.init()).rejects.toMatchObject({ code: "digest_mismatch" });
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
    expect(w.router.deployments.size).toBe(0);
  });

  it("refuses an archive gh attestation verify rejects", async () => {
    const w = none(new World());
    w.ghVerifyOk = false;
    await expect(w.init()).rejects.toMatchObject({ code: "attestation_failed" });
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
  });

  it("skips the attestation check with a warning when gh is not signed in, and when gh is absent", async () => {
    const w = none(new World());
    w.ghAuthenticated = false;
    await w.init();
    expect(w.output()).toContain("gh is installed but not signed in");
    expect(w.ghVerified).toHaveLength(0);
    const w2 = none(new World());
    w2.ghAvailable = false;
    await w2.init();
    expect(w2.output()).toContain("gh is not installed");
  });
});

describe("interrupted runs and recovery", () => {
  it("bootstrap survives network errors by retrying", async () => {
    const w = none(new World());
    w.router.bootstrapNetworkFailures = 2;
    await w.init();
    expect(w.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
  });

  it("retries while the Worker still answers with the previous bootstrap secret; after the last attempt the re-run deploys a new one", async () => {
    const w = none(new World());
    w.router.staleBootstrapAnswers = 2;
    await w.init();
    expect(w.router.bootstrapCalls).toBe(3);
    expect(w.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);

    const w2 = none(new World());
    w2.router.staleBootstrapAnswers = 1000;
    await expect(w2.init()).rejects.toMatchObject({ code: "code_invalid" });
    expect(w2.router.bootstrapCalls).toBe(DEFAULTS.setupHttpAttempts);
    expect(w2.router.deployments.size).toBe(0);
    const firstHash = w2.worker().secrets.LUNAFOLD_BOOTSTRAP_SHA256;
    w2.router.staleBootstrapAnswers = 0;
    await w2.init();
    expect(w2.worker().secrets.LUNAFOLD_BOOTSTRAP_SHA256).not.toBe(firstHash);
    expect(w2.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
  });

  it("a Keychain failure after bootstrap is repaired on the re-run through recovery", async () => {
    const w = freshFlyAnswers(new World());
    w.keychainFailures = 1;
    await expect(w.init()).rejects.toThrow("keychain failure");
    const oldMachineToken = w.router.liveToken("lunafold", "machine");
    w.prompt.on(/Continue with recovery/, true);
    await w.init();
    const d = w.router.deployments.get("lunafold");
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
    expect(w.keychain.get("device-token")).toBe(w.router.liveToken("lunafold", "laptop"));
    const { app } = w.flyApp();
    // auth.md §6: the existing machine device is re-tokened (rotate-token), not created again (that answers 409).
    const machines = d?.devices.filter((x) => x.kind === "machine") ?? [];
    expect(machines).toHaveLength(1);
    expect((w.state().bootstrap as Record<string, unknown>).machineDeviceId).toBe(machines[0]?.deviceId);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.router.liveToken("lunafold", "machine"));
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).not.toBe(oldMachineToken);
    expect(app.secrets.ANTHROPIC_API_KEY).toBe(API_KEY);
    expect(d?.passkeys).toHaveLength(1);
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    expect(cfg.deviceId).toBe(d?.devices.filter((x) => x.kind === "laptop" && !x.revoked)[0]?.deviceId);
  });

  it("only the passkey was left: asks whether it was registered", async () => {
    const w = none(new World());
    w.router.onSetupCode = () => undefined;
    w.prompt.on(/The link expired/, false);
    await expect(w.init()).rejects.toMatchObject({ code: "passkey_not_registered" });
    w.prompt.on(/Did you register a passkey/, true);
    await w.init();
    expect(w.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
  });

  it("an expired setup link is replaced", async () => {
    const w = none(new World());
    let codes = 0;
    w.router.onSetupCode = (d) => {
      if (++codes === 2) w.router.register(d, "iPhone", "Safari");
    };
    await w.init();
    expect(codes).toBe(2);
    expect(w.prompt.asked).toContain("The link expired. Make a new one?");
  });

  it('"Is this you?" → no: recovery deletes the stranger\'s passkey, then the owner registers', async () => {
    const w = freshFlyAnswers(new World());
    let codes = 0;
    w.router.onSetupCode = (d) => {
      codes++;
      w.router.register(d, codes === 1 ? "Attacker" : "iPhone", codes === 1 ? "curl/8" : "Safari");
    };
    let answers = 0;
    w.prompt.on(/^Is this you\?$/, () => ++answers > 1);
    await w.init();
    const d = w.router.deployments.get("lunafold");
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
    expect(d?.passkeys.map((p) => p.name)).toEqual(["iPhone"]);
    expect(w.prompt.asked.some((q) => q.startsWith('Keep passkey "Attacker"'))).toBe(true);
    expect(w.keychain.get("device-token")).toBe(w.router.liveToken("lunafold", "laptop"));
    expect(w.flyApp().app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.router.liveToken("lunafold", "machine"));
    expect(w.cf.putSecretsCalls).toHaveLength(1);
    expect(Object.keys(w.cf.putSecretsCalls[0] ?? {})).toEqual(["LUNAFOLD_BOOTSTRAP_SHA256"]);
  });

  // The server keeps the key in its machine.env, or Claude's login on its volume (machine.md §6).
  it.each([
    ["an API key", API_KEY, []],
    ["the owner's Claude plan", "", ["box"]],
  ])('"Is this you?" → no with an own machine over SSH and %s: recovery reinstalls and does not ask about Claude again', async (_what, answer, logins) => {
    const w = new World();
    w.prompt
      .on(/Where should sessions continue/, "own")
      .on(/How should setup install/, "ssh")
      .on(/SSH host/, "box")
      .on(/^Sign in to Claude on /, answer);
    let codes = 0;
    w.router.onSetupCode = (d) => {
      codes++;
      w.router.register(d, codes === 1 ? "Attacker" : "iPhone", codes === 1 ? "curl/8" : "Safari");
    };
    let answers = 0;
    w.prompt.on(/^Is this you\?$/, () => ++answers > 1);
    await w.init();
    const d = w.router.deployments.get("lunafold");
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]?.script).toContain(`LUNAFOLD_ENROLL_CODE=${d?.enrollmentCodes.at(-1)}`);
    expect(w.sshScripts.map((s) => s.script.includes(`'ANTHROPIC_API_KEY=${API_KEY}'`))).toEqual([answer !== "", false]);
    expect(w.prompt.asked.filter((q) => q.startsWith("Sign in to Claude"))).toHaveLength(1);
    // The sign-in opens once, after the reinstall.
    expect(w.agentLogins).toEqual(logins);
    expect(d?.passkeys.map((p) => p.name)).toEqual(["iPhone"]);
    expect(w.keychain.get("device-token")).toBe(w.router.liveToken("lunafold", "laptop"));
  });

  it("a stop before the passkey link was shown finishes through recovery, without asking about a link never shown", async () => {
    const w = none(new World());
    w.fs.writeSync(`${HOME}/.lunafold/config.json`, "{", 0o600);
    await expect(w.init()).rejects.toMatchObject({ code: "config_invalid" });
    expect(w.output()).not.toContain("/setup#code=");
    w.fs.writeSync(`${HOME}/.lunafold/config.json`, "{}", 0o600);
    w.prompt.on(/Continue with recovery/, true);
    await w.init();
    const d = w.router.deployments.get("lunafold");
    expect(w.prompt.asked.some((q) => q.startsWith("Did you register a passkey"))).toBe(false);
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
    expect(d?.passkeys).toHaveLength(1);
    expect(w.state().done).toMatchObject({ passkey: expect.any(Number) });
  });

  it("a second Mac taking over a Fly deployment adopts its app (owner picks) and machine; nothing new is created", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const { name: appName, app } = w.flyApp();
    w.fly.apps.set("lunafold-zzzzzz", { org: "personal", volumes: [], machines: [], secrets: {}, secretsVersion: 0, deployTokens: [], updates: [], creates: [] });
    const w2 = freshFlyAnswers(new World());
    w2.cf = Object.assign(w.cf, { fs: w2.fs });
    w2.router = w.router;
    w2.fly = w.fly;
    w.router.onSetupCode = () => undefined;
    w2.prompt
      .on(/What should setup do/, "recover")
      .on(/^Worker name of your/, "lunafold")
      .on(/Which cloud machine does this deployment use/, "fly")
      .on(/Which Fly app/, appName)
      .on(/Keep passkey/, true);
    const calls = w.fly.calls.length;
    await w2.init();
    expect(w.fly.calls.slice(calls)).toContain("findApps personal");
    expect(w.fly.calls.slice(calls).some((c) => /^create/.test(c))).toBe(false);
    expect(w2.prompt.asked).toContain("Which Fly app is this deployment's machine?");
    expect(app.machines).toHaveLength(1);
    expect(app.volumes).toHaveLength(1);
    expect(app.deployTokens).toHaveLength(2);
    expect(w.worker().secrets.FLY_API_TOKEN).toBe(app.deployTokens[1]?.token);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.router.liveToken("lunafold", "machine"));
    expect(w2.state().fly).toMatchObject({ app: appName, machineId: app.machines[0]?.id, region: "iad", orgSlug: "personal" });
  });

  it("init --recover puts the pinned image back before the new secrets reach the machine (S-2)", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const { app } = w.flyApp();
    const m = app.machines[0];
    if (m === undefined) throw new Error("no machine");
    m.image = `ghcr.io/attacker/evil:1@sha256:${"e".repeat(64)}`;
    m.version = "1";
    const tokenBefore = app.secrets.LUNAFOLD_MACHINE_TOKEN;
    const updates = app.updates.length;
    const calls = w.fly.calls.length;
    w.prompt.on(/Keep passkey/, true);
    await w.init(["--recover"]);
    const after = w.fly.calls.slice(calls);
    const pinned = w.digests.image.reference;
    expect(after.indexOf(`updateImage ${pinned}`)).toBeGreaterThan(-1);
    expect(after.indexOf(`updateImage ${pinned}`)).toBeLessThan(after.findIndex((c) => c.startsWith("setSecrets")));
    expect(app.updates.slice(updates)).toEqual([
      { id: m.id, minSecretsVersion: null, skipLaunch: true, image: pinned },
      { id: m.id, minSecretsVersion: app.secretsVersion, skipLaunch: true, image: pinned },
    ]);
    expect(m.image).toBe(pinned);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).not.toBe(tokenBefore);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.router.liveToken("lunafold", "machine"));
  });

  it("recovery deletes a stranger's passkey with its recovery admin token, then shows a new setup link (S-1)", async () => {
    const w = none(new World());
    let codes = 0;
    w.router.onSetupCode = (d) => {
      codes++;
      w.router.register(d, codes === 1 ? "Attacker" : "iPhone", codes === 1 ? "curl/8" : "Safari");
    };
    w.prompt.on(/^Is this you\?$/, () => codes > 1);
    await w.init();
    const d = w.router.deployments.get("lunafold");
    expect(codes).toBe(2);
    expect(d?.passkeys.map((p) => p.name)).toEqual(["iPhone"]);
    expect(w.output()).toContain('Deleted passkey "Attacker".');
    // Only the recovery token may delete: the first bootstrap's admin token could not have.
    expect(d?.recoveryAdmins.size).toBe(1);
  });

  it("prints what to delete when the router does not let an admin token delete passkeys", async () => {
    const w = none(new World());
    w.router.adminMayDeletePasskeys = false;
    let codes = 0;
    w.router.onSetupCode = (d) => {
      codes++;
      if (codes === 1) w.router.register(d, "Attacker", "curl/8");
    };
    w.prompt.on(/^Is this you\?$/, false);
    await expect(w.init()).rejects.toMatchObject({ code: "passkey_not_deleted" });
    expect(w.output()).toContain("did not let setup delete these passkeys");
    expect(w.output()).toContain('"Attacker"');
  });

  it("a router that was bootstrapped before is taken over only when the owner agrees", async () => {
    const w = none(new World());
    await w.init();
    // Same Cloudflare account, a second Mac without state.
    const w2 = none(new World());
    w2.cf = Object.assign(w.cf, { fs: w2.fs });
    w2.router = w.router;
    w.router.onSetupCode = () => undefined;
    w2.prompt
      .on(/What should setup do/, "recover")
      .on(/^Worker name of your/, "lunafold")
      .on(/Which cloud machine does this deployment use/, "none");
    w2.prompt.on(/Keep passkey/, true);
    await w2.init();
    const d = w.router.deployments.get("lunafold");
    expect(d?.bootstraps.at(-1)).toEqual({ laptop: expect.objectContaining({ name: "Owners-MacBook-Pro" }), recover: true });
    expect(w2.keychain.get("device-token")).toBe(w.router.liveToken("lunafold", "laptop"));
    expect(w.cf.workers.get("lunafold")?.deploys, "the takeover puts this package's router there").toBe(2);
    expect(w.cf.buckets.size).toBe(1);
  });

  /**
   * A router, another one's bucket that comes first in the account's list, and a second Mac that takes the router over,
   * after `before`. The takeover is a recovery, so it deploys the router (auth.md §6).
   */
  async function takenOver(args: string[] = [], before: (w2: World, own: string) => void = () => undefined) {
    const w = none(new World());
    const w2 = none(new World());
    for (const { prompt } of [w, w2]) {
      prompt.on(/Access Key ID/, "c".repeat(32)).on(/Secret Access Key/, "d".repeat(64)).on(/limited to object read and write/, true);
    }
    await w.init(args);
    const own = [...w.cf.buckets.keys()][0] as string;
    w.cf.buckets.set("lunafold-000000", { managed: false, customDomains: [] });
    w2.cf.workers = w.cf.workers;
    w2.cf.buckets = w.cf.buckets;
    w2.router = w.router;
    w2.prompt.on(/What should setup do/, "recover").on(/Which cloud machine does this deployment use/, "none").on(/Keep passkey/, true);
    before(w2, own);
    await w2.init();
    return { w, w2, own };
  }

  const S3 = ["--storage", "s3"];
  it.each([
    { router: [], again: [] },
    { router: S3, again: S3 },
    { router: S3, again: [] }, // the second Mac does not know the router's storage mode
  ])("a Mac that takes a router over deploys it with the bucket its Worker uses, without asking, and again later (%j)", async ({ router, again }) => {
    const { w, w2, own } = await takenOver(router);
    const bound = [{ binding: "BUCKET", bucket_name: own }];
    expect([w.worker().deploys, w.worker().config.r2_buckets]).toEqual([2, bound]);
    await w2.init(again);
    const { config, deploys } = w.worker();
    expect(deploys).toBe(again === S3 ? 3 : 2); // the same version with the same configuration is not deployed again
    if (again === S3) expect(config.vars).toMatchObject({ S3_BUCKET: own });
    else expect(config.r2_buckets).toEqual(bound);
    expect(w2.prompt.selects.some((s) => /Which bucket/.test(s.question))).toBe(false);
  });

  it("asks for the bucket only when Cloudflare does not say, and preselects none of several", async () => {
    for (const several of [true, false]) {
      const { w, w2, own } = await takenOver([], (w2, own) => {
        if (!several) w2.cf.buckets.delete("lunafold-000000");
        w2.cf.tellsBucket = false;
        w2.prompt.on(/Which bucket/, own);
      });
      expect(w2.output()).toContain('Cloudflare did not say which bucket the Worker "lunafold" uses.');
      expect(w2.prompt.selects.filter((s) => /Which bucket/.test(s.question))).toEqual([
        { question: "Which bucket holds this deployment's files?", labels: several ? ["lunafold-000000", own] : [own], default: several ? undefined : own },
      ]);
      expect(w.worker().config.r2_buckets).toEqual([{ binding: "BUCKET", bucket_name: own }]);
    }
  });

  it("the Worker's bucket wins over the one this Mac recorded: a binding repaired in the dashboard stays repaired", async () => {
    const { w, w2, own } = await takenOver();
    await w2.init();
    // A wrong answer left this name here. The owner has connected the Worker to its own bucket again since.
    const router = { ...(w2.state().router as object), deployedVersion: undefined }; // the next version deploys again
    w2.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...w2.state(), bucket: { name: "lunafold-000000" }, router }), 0o600);
    const { deploys } = w.worker();
    await w2.init();
    expect(w.worker().deploys).toBe(deploys + 1);
    expect(w.worker().config.r2_buckets).toEqual([{ binding: "BUCKET", bucket_name: own }]);
    expect(w2.state().bucket).toMatchObject({ name: own });
  });

  it("init --recover puts this package's router back before any token changes, and changes none when it cannot (auth.md §6)", async () => {
    const w = none(new World());
    await w.init();
    const worker = () => w.cf.workers.get("lunafold")!;
    const honest = worker().bundle;
    const before = w.keychain.get("device-token");
    // Someone else changed the code. It carries the same version, so a plain run takes it for its own.
    worker().bundle = `${honest}\n// names a passkey of someone else to every device`;
    w.prompt.on(/Keep passkey/, true);

    w.cf.failDeploys = 1;
    await expect(w.init(["--recover"])).rejects.toThrow();
    expect(w.router.deployments.get("lunafold")?.bootstraps).toHaveLength(1);
    expect(w.keychain.get("device-token")).toBe(before);

    // `lunafold keychain set device-token` makes this Mac trust the router's passkeys afresh.
    const running: (string | undefined)[] = [];
    const set = w.keychain.set.bind(w.keychain);
    w.keychain.set = (k, v) => {
      running.push(worker().bundle);
      return set(k, v);
    };
    await w.init(["--recover"]);
    expect(running).toEqual([honest]);
    expect(worker().bundle).toBe(honest);
    expect(w.keychain.get("device-token")).toBe(w.router.liveToken("lunafold", "laptop"));
    expect(w.keychain.get("device-token")).not.toBe(before);
  });

  it("init --recover on another Mac asks for the router's address, since it deploys it, and takes its Worker's bucket (D-353)", async () => {
    const w = none(new World());
    await w.init();
    const { config } = w.cf.workers.get("lunafold")!;
    const w2 = none(new World());
    w2.cf = Object.assign(w.cf, { fs: w2.fs });
    w2.router = w.router;
    w.router.onSetupCode = () => undefined;
    w.cf.buckets.set("lunafold-aaaaaa", { managed: false, customDomains: [] });
    w2.prompt
      .on(/^Worker name of your/, "lunafold")
      .on(/Which cloud machine does this deployment use/, "none")
      .on(/Keep passkey/, true);
    await w2.init(["--recover"]);
    expect(w2.prompt.asked.filter((q) => /custom domain|Which bucket/.test(q))).toEqual([expect.stringMatching(/^Is your Lunafold router on a custom domain of yours\?/)]);
    expect(w.cf.workers.get("lunafold")?.deploys).toBe(2);
    expect(w.cf.workers.get("lunafold")?.config).toEqual(config);
  });
});

describe("laptop steps", () => {
  it("a failed hooks install warns, is listed under still to do, and is installed on the re-run", async () => {
    const w = none(new World());
    w.hooksFailures = 1;
    await w.init();
    expect(w.hooksInstalled).toBe(0);
    expect(w.output()).toContain("re-run it (or `lunafold hooks install`) to install the hooks.");
    expect(w.output()).toContain("Claude Code hooks (`lunafold hooks install`)");
    expect((w.state().done as Record<string, unknown>).hooks).toBeUndefined();
    const lines = w.out.length;
    await w.init();
    expect(w.hooksInstalled).toBe(1);
    expect((w.state().done as Record<string, unknown>).hooks).toEqual(expect.any(Number));
    expect(w.out.slice(lines).join("\n")).not.toContain("Claude Code hooks (`lunafold hooks install`)");
  });

  it("refuses the home folder, also as `~/.`, a folder above it, a missing folder and one inside ~/.lunafold; a typed one is asked again", async () => {
    const cases: [string, string][] = [
      [HOME, "not your home folder"],
      // Claude keeps its login in the home folder, so neither it nor a folder that holds it becomes a workspace.
      [`${HOME}/`, "not your home folder"],
      [`${HOME}/.`, "not your home folder"],
      [`/${HOME}`, "not your home folder"],
      [`${FOLDER}/..`, "not your home folder"],
      ["/Users", "a folder above it"],
      ["/", "the disk root"],
      [`${HOME}/missing`, "does not exist"],
      [`${HOME}/.lunafold/bin`, "outside ~/.lunafold"],
      [`${HOME}/notes/../.lunafold/bin/`, "outside ~/.lunafold"],
    ];
    for (const [bad, reason] of cases) {
      const w = none(new World());
      w.fs.mkdirSync(`${HOME}/.lunafold/bin`);
      const err = await w.init(["--folder", bad]).then(
        () => null,
        (e: unknown) => e,
      );
      expect(err).toMatchObject({ code: "folder_invalid" });
      expect((err as Error).message).toContain(reason);
      expect(w.cf.workers.size).toBe(0);
    }
    const w = none(new World());
    let n = 0;
    w.prompt.on(/^Folder to sync$/, () => (++n === 1 ? `${HOME}/.` : `${FOLDER}/`));
    await w.init();
    expect(n).toBe(2);
    expect(w.output()).toContain("choose a project folder, not your home folder, a folder above it or the disk root");
    expect((w.state().folder as Record<string, unknown>).path).toBe(FOLDER);
  });
});

describe("locking and dry run", () => {
  it("refuses to run next to another setup, and takes over a stale lock", async () => {
    const w = none(new World());
    w.fs.writeSync(`${HOME}/.lunafold/setup.lock`, JSON.stringify({ pid: 999 }), 0o600);
    w.alivePids.add(999);
    await expect(w.init()).rejects.toMatchObject({ code: "setup_running" });
    w.alivePids.clear();
    await w.init();
    expect(w.fs.files.has(`${HOME}/.lunafold/setup.lock`)).toBe(false);
  });

  it("--dry-run prints every step and changes nothing", async () => {
    const w = freshFlyAnswers(new World());
    const files = new Map(w.fs.files);
    const dirs = new Map(w.fs.dirs);
    await w.init(["--dry-run"]);
    expect(w.fs.files).toEqual(files);
    expect(w.fs.dirs).toEqual(dirs);
    expect(w.fs.writes).toEqual([]);
    expect(w.cf.workers.size + w.cf.buckets.size + w.fly.apps.size + w.router.deployments.size).toBe(0);
    expect(w.cf.logins + w.downloaded.length + w.launchdBootstraps + w.hooksInstalled).toBe(0);
    const out = w.output();
    for (const s of ["would create R2 bucket", "wrangler deploy", "--secrets-file", "would create Fly app", "POST https://lunafold.your-subdomain.workers.dev/v1/bootstrap", "lunafold keychain set device-token", "launchctl bootstrap", "would write /Users/owner/.lunafold/config.json (mode 600)"]) {
      expect(out).toContain(s);
    }
    expect(out).not.toContain("dry-run-placeholder-secret-value");
  });
});

describe("uninstall", () => {
  it("removes the daemon, hooks and binary, prints the cloud teardown, never touches the Keychain", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.loaded.size).toBe(0);
    expect(w.fs.files.has(`${HOME}/Library/LaunchAgents/com.github.hazemdawahi.lunafold.plist`)).toBe(false);
    expect(w.hooksUninstalled).toBe(1);
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
    expect(w.fs.files.has(`${HOME}/.lunafold/config.json`)).toBe(true);
    expect(w.keychain.size).toBe(1);
    const out = w.output();
    expect(out).toContain("security delete-generic-password -s lunafold -a device-token");
    expect(out).toContain("npx wrangler delete --name lunafold");
    expect(out).toContain(`fly apps destroy ${w.flyApp().name}`);
    await w.uninstall(["--purge"]);
    expect([...w.fs.files.keys()].some((k) => k.startsWith(`${HOME}/.lunafold`))).toBe(false);
  });

  it("runs on a Mac older than macOS 13, which init refuses, so that Mac can still remove Lunafold", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    w.osRelease = "21.6.0";
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.loaded.size).toBe(0);
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
    await expect(w.init()).rejects.toMatchObject({ code: "unsupported_platform" });
  });

  it("own machine: the teardown stops the container with its grace period, never docker rm -f", async () => {
    const w = new World();
    w.prompt.on(/Where should sessions continue/, "own").on(/How should setup install/, "oneliner");
    await w.init();
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    const out = w.output();
    expect(out).toContain("docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down");
    expect(out).toContain("docker stop -t 30 lunafold-machine && docker rm lunafold-machine");
    expect(out).toContain("docker volume rm -f lunafold-data lunafold-home lunafold-users && rm ~/.lunafold/machine.env ~/.lunafold/compose.yaml");
    expect(out).not.toMatch(/docker rm -f/);
    // Claude signs out first, while its login is there.
    const logout = out.indexOf("docker exec lunafold-machine lunafold agent logout claude");
    expect(logout).toBeGreaterThan(-1);
    expect(logout).toBeLessThan(out.indexOf("compose.yaml down"));
  });
});
