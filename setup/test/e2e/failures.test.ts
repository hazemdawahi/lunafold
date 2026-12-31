import { describe, expect, it } from "vitest";
import { LAUNCHD_LABEL } from "../../src/constants.ts";
import { DEFAULTS, ProviderError } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { ACCOUNT_ID } from "../helpers/fake-cloud.ts";
import { API_KEY, FLY_TOKEN, FOLDER, HOME, TMP, World, freshFlyAnswers } from "../helpers/world.ts";

/** What the work behind the screen said: `--verbose` shows it. */
const behind = (w: World) => w.screen.programs.map(({ text }) => text).join("\n");
/** A server whose install was cut takes a new token, and only `--recover` ends the old ones. */
const PENDING = "! Your server is not set up yet. To go on with it, run `npx lunafold --recover`. Every other device then has to be connected again.";
/** The person's word before `--recover`. */
const NEITHER = "I have neither. Go on?";

describe("Cloudflare failures", () => {
  it("R2 not enabled, and asked for: opens its form once, asks again every setupR2PollMs, and goes on by itself", async () => {
    const w = new World();
    w.cf.notEntitled = 3;
    const asked: number[] = [];
    const api = w.cf.api.bind(w.cf);
    w.cf.api = (token) => {
      const cf = api(token);
      return {
        ...cf,
        getBucket: (...a) => {
          asked.push(w.t);
          return cf.getBucket(...a);
        },
      };
    };
    let keys = 0;
    w.onTrouble = () => {
      keys++;
      return "end";
    };
    await w.init(["--storage", "r2"]);
    // The page of the account that setup uses, whichever one the browser had open last.
    expect(w.browserOpened.filter((u) => u.includes("/r2/"))).toEqual([`https://dash.cloudflare.com/${ACCOUNT_ID}/r2/overview`]);
    expect(asked.slice(1).map((t, i) => t - (asked[i] ?? 0))).toEqual([DEFAULTS.setupR2PollMs, DEFAULTS.setupR2PollMs, DEFAULTS.setupR2PollMs]);
    expect(w.cf.buckets.size).toBe(1);
    expect(keys).toBe(0);
    expect(w.prompt.asked.filter((q) => /R2|Cloudflare|Enter/.test(q))).toEqual([]);
  });

  it("an update turns off a public r2.dev URL and refuses a bucket with a custom domain", async () => {
    const w = new World();
    await w.init();
    const name = [...w.cf.buckets.keys()][0] as string;
    const b = w.cf.buckets.get(name);
    if (b === undefined) throw new Error("no bucket");
    b.managed = true;
    w.publish("1.3.0");
    await w.init();
    expect(b.managed).toBe(false);
    b.customDomains = ["files.example.com"];
    w.publish("1.4.0");
    await expect(w.init()).rejects.toMatchObject({ code: "bucket_public" });
  });

  it("registers a workers.dev subdomain with a drawn name, skipping a taken one, and asks nothing", async () => {
    const first = new World();
    first.cf.subdomain = null;
    await first.init();
    const drawn = first.cf.subdomain ?? "";
    // The same run where somebody has that name already.
    const w = new World();
    w.cf.subdomain = null;
    w.cf.takenSubdomains.add(drawn);
    await w.init();
    for (const name of [drawn, w.cf.subdomain]) expect(name).toMatch(/^lunafold-[a-z0-9]{4}$/);
    expect(w.cf.subdomain).not.toBe(drawn);
    expect(JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "").routerUrl).toBe(`https://${w.hub}.${w.cf.subdomain}.workers.dev`);
    expect(w.prompt.asked.filter((q) => /subdomain|workers\.dev|address/i.test(q))).toEqual([]);
  });

  // An empty one under its name would look like a hub that lost every file, and computers would take that for deletions.
  it("a hub whose storage was deleted gets no empty one: an update stops before it uploads anything, and its way on makes a new hub", async () => {
    const w = new World();
    await w.init();
    const { hub } = w;
    const name = [...w.cf.buckets.keys()][0] as string;
    w.cf.buckets.clear();
    w.publish("1.3.0");
    await expect(w.init()).rejects.toMatchObject({
      code: "bucket_gone",
      message: `Your hub's storage is not in this Cloudflare account any more: ${name}`,
      hint: "take Lunafold off this Mac: `npx lunafold uninstall`. Then `npx lunafold init --new` makes a new hub.",
    });
    expect([w.cf.buckets.size, w.worker().deploys]).toEqual([0, 1]);
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    await w.init(["--new"]);
    expect([w.status, w.cf.buckets.size, w.cf.workers.size, w.hub === hub]).toEqual([0, 1, 2, false]);
  });

  it("stops before bootstrap when wrangler deployed to another workers.dev host; the re-run deploys again", async () => {
    const w = new World();
    const orig = w.cf.wrangler.bind(w.cf);
    let wrongHost = true;
    w.cf.wrangler = (o) => {
      const wr = orig(o);
      return {
        ...wr,
        deploy: async (a) => {
          const r = await wr.deploy(a);
          return wrongHost ? { ...r, targets: [`https://${w.hub}.someone-else.workers.dev`] } : r;
        },
      };
    };
    await expect(w.init()).rejects.toMatchObject({ code: "host_mismatch" });
    expect(w.router.deployments.size).toBe(0);
    wrongHost = false;
    await w.init();
    expect(w.cf.deployCalls).toHaveLength(2);
    expect(w.deployment()?.bootstraps).toHaveLength(1);
  });

  it("does not overwrite someone else's Worker, whatever its name", async () => {
    const first = new World();
    await first.init();
    // The same run where the names "lunafold" and the one that setup draws first belong to something that is no hub.
    const w = new World();
    w.cf.put("lunafold", { SITE: "mine" }).put(first.hub, { SITE: "mine too" });
    const before = structuredClone([w.worker("lunafold"), w.worker(first.hub)]);
    await w.init();
    expect([w.worker("lunafold"), w.worker(first.hub)]).toEqual(before);
    expect(w.hub).not.toBe(first.hub);
    expect(w.worker().deploys).toBe(1);
    expect(w.prompt.asked.filter((q) => /Worker|What should setup do/.test(q))).toEqual([]);
  });

  it("a hub that this computer does not know stays as it is: a run for a new one stops before it makes anything", async () => {
    const w = new World();
    w.cf.put("lunafold", { LUNAFOLD_ORIGIN: "https://lunafold.owner.workers.dev" });
    const before = w.cf.holds();
    await expect(w.init(["--plan", "free"])).rejects.toMatchObject({ code: "hub_exists" });
    expect(w.cf.holds()).toEqual(before);
  });

  it("a failed deploy still deletes the secrets file; the re-run deploys with a new bootstrap token", async () => {
    const w = new World();
    w.cf.failDeploys = 2; // setup tries an upload twice
    await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    const first = w.cf.secretsFiles[0];
    expect(w.cf.secretsFiles).toHaveLength(2);
    for (const f of w.cf.secretsFiles) expect(w.fs.files.has(f.path)).toBe(false);
    expect([...w.fs.dirs.keys()].some((d) => d.startsWith(`${TMP}/lunafold-secrets-`))).toBe(false);
    expect(w.cf.logouts).toBe(1); // the failed run still ended its own sign-in
    await w.init();
    const second = w.cf.secretsFiles[2];
    expect(second).toBeDefined();
    expect(second?.content.LUNAFOLD_BOOTSTRAP_SHA256).not.toBe(first?.content.LUNAFOLD_BOOTSTRAP_SHA256);
    expect(w.deployment()?.bootstraps).toHaveLength(1);
  });

  it("removes secrets folders a killed run left behind", async () => {
    const w = new World();
    w.fs.mkdirSync(`${TMP}/lunafold-secrets-abc123`, 0o700);
    w.fs.writeSync(`${TMP}/lunafold-secrets-abc123/secrets.json`, '{"LUNAFOLD_BOOTSTRAP_SHA256":"x"}', 0o600);
    await w.init();
    expect(w.fs.files.has(`${TMP}/lunafold-secrets-abc123/secrets.json`)).toBe(false);
  });

  it("waits for a new router to answer, waits on after Enter, and gives up with a clear error", async () => {
    const w = new World();
    w.router.unhealthyChecks = 3;
    await w.init();
    expect(w.output()).toContain("A new one can take a few minutes.");
    const w2 = new World();
    w2.router.unhealthyChecks = 1_000_000;
    let stops = 0;
    w2.onTrouble = () => (++stops < 3 ? "enter" : "end");
    const t0 = w2.t;
    await expect(w2.init()).rejects.toMatchObject({ code: "router_unreachable" });
    expect(stops).toBe(3);
    expect(w2.t - t0).toBeGreaterThanOrEqual(3 * DEFAULTS.setupRouterHealthWaitMs);
  });

  it("stops when the router keeps reporting another version than the one setup deployed (C2-16)", async () => {
    const w = new World();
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
    const ok = new World();
    await ok.init();
    expect(ok.deployment()?.bootstraps).toHaveLength(1);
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
    const at = w.out.length;
    await w.init();
    expect(w.out.slice(at)).toContain(PENDING);
    await w.init(["--recover"]);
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
    w.router.stopMachineError = new ApiError("router", 409, "machine_busy", "turns are running", false);
    const calls = w.fly.calls.length;
    const at = w.out.length;
    await w.init();
    expect(w.out.slice(at)).toContain(PENDING);
    await w.init(["--recover"]);
    expect(w.router.machineStops).toBe(0);
    expect(w.output()).toContain("The router could not stop the machine (turns are running); stopping it through Fly.");
    expect(w.fly.calls.slice(calls)).toContain(`stop ${m.id}`);
    expect(app.updates.at(-1)?.skipLaunch).toBe(true);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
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
    const w = new World();
    const url = [...w.downloads.keys()].find((u) => u.includes("darwin-arm64")) as string;
    w.downloads.set(url, new Uint8Array([1, 2, 3]));
    await expect(w.init()).rejects.toMatchObject({ code: "digest_mismatch" });
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
    expect(w.router.deployments.size).toBe(0);
  });

  it("refuses an archive gh attestation verify rejects", async () => {
    const w = new World();
    w.ghVerifyOk = false;
    await expect(w.init()).rejects.toMatchObject({ code: "attestation_failed" });
    expect(w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`)).toBe(false);
  });

  it("skips the attestation check with a warning when gh is not signed in, and when gh is absent", async () => {
    const w = new World();
    w.ghAuthenticated = false;
    await w.init();
    expect(behind(w)).toContain("gh is installed but not signed in");
    expect(w.ghVerified).toHaveLength(0);
    const w2 = new World();
    w2.ghAvailable = false;
    await w2.init();
    expect(behind(w2)).toContain("gh is not installed");
  });
});

describe("interrupted runs and recovery", () => {
  it("bootstrap survives network errors by retrying", async () => {
    const w = new World();
    w.router.bootstrapNetworkFailures = 2;
    await w.init();
    expect(w.deployment()?.bootstraps).toHaveLength(1);
  });

  it("retries while the Worker still answers with the previous bootstrap secret; after the last attempt the re-run deploys a new one", async () => {
    const w = new World();
    w.router.staleBootstrapAnswers = 2;
    await w.init();
    expect(w.router.bootstrapCalls).toBe(3);
    expect(w.deployment()?.bootstraps).toHaveLength(1);

    const w2 = new World();
    w2.router.staleBootstrapAnswers = 1000;
    await expect(w2.init()).rejects.toMatchObject({ code: "code_invalid" });
    expect(w2.router.bootstrapCalls).toBe(DEFAULTS.setupHttpAttempts);
    expect(w2.router.deployments.size).toBe(0);
    const firstHash = w2.worker().secrets.LUNAFOLD_BOOTSTRAP_SHA256;
    w2.router.staleBootstrapAnswers = 0;
    await w2.init();
    expect(w2.worker().secrets.LUNAFOLD_BOOTSTRAP_SHA256).not.toBe(firstHash);
    expect(w2.deployment()?.bootstraps).toHaveLength(1);
  });

  it("a Keychain failure after bootstrap is repaired on the re-run through recovery", async () => {
    const w = freshFlyAnswers(new World());
    w.keychainFailures = 1;
    await expect(w.init()).rejects.toThrow("keychain failure");
    const oldMachineToken = w.liveToken("machine");
    await w.init();
    const d = w.deployment();
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    const { app } = w.flyApp();
    // auth.md §6: the existing machine device is re-tokened (rotate-token), not created again (that answers 409).
    const machines = d?.devices.filter((x) => x.kind === "machine") ?? [];
    expect(machines).toHaveLength(1);
    expect((w.state().bootstrap as Record<string, unknown>).machineDeviceId).toBe(machines[0]?.deviceId);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).not.toBe(oldMachineToken);
    expect(app.secrets.ANTHROPIC_API_KEY).toBe(API_KEY);
    expect(d?.list?.size).toBe(1);
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    expect(cfg.deviceId).toBe(d?.devices.filter((x) => x.kind === "laptop" && !x.revoked)[0]?.deviceId);
  });

  it("--recover ends every key and every passkey of the hub, and asks for one word of the person before it", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const hub = w.deployment();
    if (hub === undefined) throw new Error("no hub");
    w.router.register(hub, "Attacker", "curl/8");
    const asked = w.prompt.asked.length;
    await w.init(["--recover"]);
    const d = w.deployment();
    expect(d?.bootstraps.map((b) => [b.recover ?? false, b.passkeys])).toEqual([[false, undefined], [true, "delete"]]);
    expect(d?.passkeys).toEqual([]);
    expect(w.trustAsks.map((a) => a.call)).toEqual(["first", "new"]);
    // Only its Fly server needs another word.
    expect(w.prompt.asked.slice(asked)).toEqual([NEITHER, "Fly organization token"]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    expect(w.flyApp().app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
    expect(w.cf.putSecretsCalls).toHaveLength(1);
    expect(Object.keys(w.cf.putSecretsCalls[0] ?? {})).toContain("LUNAFOLD_BOOTSTRAP_SHA256");
  });

  // The server keeps the key in its machine.env, or Claude's login on its volume (machine.md §6).
  it.each([
    ["an API key", API_KEY, []],
    ["the owner's Claude plan", "", ["box"]],
  ])('--recover with an own machine over SSH and %s reinstalls and does not ask about Claude again', async (_what, answer, logins) => {
    const w = new World();
    w.prompt
      .on(/^Sign in to Claude on /, answer);
    await w.init(["--own-host", "box"]);
    w.agentLogins.length = 0;
    await w.init(["--recover"]);
    const d = w.deployment();
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false, true]);
    expect(w.sshScripts).toHaveLength(2);
    expect(w.sshScripts[1]?.script).toContain(`LUNAFOLD_ENROLL_CODE=${d?.enrollmentCodes.at(-1)}`);
    expect(w.sshScripts.map((s) => s.script.includes(`'ANTHROPIC_API_KEY=${API_KEY}'`))).toEqual([answer !== "", false]);
    expect(w.prompt.asked.filter((q) => q.startsWith("Sign in to Claude"))).toHaveLength(1);
    // The sign-in opens once, after the reinstall.
    expect(w.agentLogins).toEqual(logins.map((host) => `${host} --if-needed`));
    expect(d?.list?.size).toBe(1);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
  });

  it("a stop before the recovery code was shown goes on with the key that is stored, and shows the code once", async () => {
    const w = new World();
    w.fs.writeSync(`${HOME}/.lunafold/config.json`, "{", 0o600);
    await expect(w.init()).rejects.toMatchObject({ code: "config_invalid" });
    expect(w.codesShown).toBe(0);
    w.fs.writeSync(`${HOME}/.lunafold/config.json`, "{}", 0o600);
    await w.init();
    const d = w.deployment();
    expect([w.prompt.asked, w.codesShown]).toEqual([[], 1]);
    expect(d?.bootstraps.map((b) => b.recover ?? false)).toEqual([false]);
    expect(w.state().done).toMatchObject({ trust: expect.any(Number) });
  });

  it("a second Mac taking over a Fly deployment with --recover adopts its app (owner picks) and machine; nothing new is created", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const { name: appName, app } = w.flyApp();
    w.fly.apps.set("lunafold-zzzzzz", { org: "personal", volumes: [], machines: [], secrets: {}, secretsVersion: 0, deployTokens: [], updates: [], creates: [] });
    const w2 = freshFlyAnswers(new World());
    w2.cf = Object.assign(w.cf, { fs: w2.fs });
    w2.router = w.router;
    w2.fly = w.fly;
    w2.prompt.on(/Which Fly app/, appName);
    const calls = w.fly.calls.length;
    await w2.init(["--recover"]);
    expect(w.fly.calls.slice(calls)).toContain("findApps personal");
    expect(w.fly.calls.slice(calls).some((c) => /^create/.test(c))).toBe(false);
    expect(w2.prompt.asked).toContain("Which Fly app is this deployment's machine?");
    expect(app.machines).toHaveLength(1);
    expect(app.volumes).toHaveLength(1);
    expect(app.deployTokens).toHaveLength(2);
    expect(w.worker().secrets.FLY_API_TOKEN).toBe(app.deployTokens[1]?.token);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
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
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
  });

  /** The hub's calls so far, as the words of each. */
  const recoveries = (w: World) => w.deployment()?.bootstraps.map((b) => (b.recover === true ? b.passkeys : "first"));

  it.each<[string, (w: World) => Promise<void>, string[], string[]]>([
    ["of the first call", async () => undefined, [], ["first", "none"]],
    [
      "of the quiet recovery after a cut",
      async (w) => {
        // Its key was never kept.
        w.keychainFailures = 1;
        await expect(w.init()).rejects.toThrow("keychain failure");
      },
      [],
      ["first", "none", "none"],
    ],
    ["of `--recover`", (w) => w.init().then(() => undefined), ["--recover"], ["first", "delete", "delete"]],
  ])("the answer %s gets lost: setup gets new tokens without another question, and the hub knows this computer at the end", async (_, before, args, calls) => {
    const w = new World();
    await before(w);
    w.router.lostAnswers = 1;
    await w.init(args);
    expect([w.status, w.prompt.asked, recoveries(w)]).toEqual([0, args.length > 0 ? [NEITHER] : [], calls]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    expect(w.deployment()?.list?.size).toBe(1);
  });

  it("no answer comes at all after the call was done: that run stops, and the next one asks nothing and ends as a first one does", async () => {
    const w = new World();
    w.router.lostAnswers = 99;
    await expect(w.init()).rejects.toMatchObject({ service: "router" });
    w.router.lostAnswers = 0;
    await w.init();
    expect([w.status, w.prompt.asked]).toEqual([0, []]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    expect([w.cf.workers.size, w.deployment()?.list?.size]).toEqual([1, 1]);
  });

  it("a hub that was uploaded and never set up is no recovery, also with --recover", async () => {
    const w = new World();
    w.router.bootstrapNetworkFailures = 99;
    await expect(w.init()).rejects.toMatchObject({ service: "router", status: 0 });
    w.router.bootstrapNetworkFailures = 0;
    await w.init(["--recover"]);
    expect([w.status, w.prompt.asked, recoveries(w)]).toEqual([0, [NEITHER], ["first"]]);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
  });

  it("a hub that has a list is never taken back without --recover: with an old record and no key of it this computer joins", async () => {
    const w = new World();
    await w.init();
    const state = `${HOME}/.lunafold/setup-state.json`;
    const { bootstrap: _bootstrap, done: _done, ...left } = w.state();
    w.fs.writeSync(state, JSON.stringify({ ...left, done: {} }), 0o600);
    w.keychain.clear();
    const hub = w.deployment();
    const [live, before] = [w.liveToken("laptop"), [...(hub?.list ?? [])]];
    await w.init();
    expect(hub?.bootstraps).toHaveLength(1);
    expect([w.trustAsks.map((a) => a.call), w.codesShown]).toEqual([["first", "join"], 1]);
    expect(hub?.devices[0]?.token).toBe(live);
    expect([...(hub?.list ?? [])]).toEqual([...before, expect.any(String)]);
  });

  it("a hub that was set up on another Mac: this one joins it with a yes, in the same run, and takes it over only with --recover", async () => {
    const w = new World();
    await w.init();
    // Same Cloudflare account, a second Mac without state.
    const w2 = new World();
    w2.cf = Object.assign(w.cf, { fs: w2.fs });
    w2.router = w.router;
    const before = w.cf.holds();
    // The name of a hub says that a new one is meant.
    await expect(w2.init(["--worker-name", w.hub])).rejects.toMatchObject({ code: "hub_exists" });
    expect(w.cf.holds()).toEqual(before);
    w2.trustSays = [{ ok: false, code: "no", what: "Your other computer said no. Nothing was changed." }];
    await expect(w2.init()).rejects.toMatchObject({ code: "no" });
    expect(w.deployment()?.bootstraps).toHaveLength(1);
    expect([w2.keychain.size, w2.launchdBootstraps, w2.hooksInstalled, w.worker().deploys]).toEqual([0, 0, 0, 1]);
    await w2.init();
    expect([w2.trustAsks.map((a) => a.call), w2.codesShown, w2.launchdBootstraps, w.worker().deploys]).toEqual([["join", "join"], 0, 1, 1]);
    expect([w2.prompt.asked, w.deployment()?.bootstraps.length, w.deployment()?.list?.size]).toEqual([[], 1, 2]);

    const w3 = new World();
    w3.cf = Object.assign(w.cf, { fs: w3.fs });
    w3.router = w.router;
    await w3.init(["--recover"]);
    expect(w3.prompt.asked).toEqual([NEITHER]);
    const d = w.deployment();
    expect(d?.bootstraps.at(-1)).toEqual({ laptop: expect.objectContaining({ name: "Owners-MacBook-Pro" }), recover: true, passkeys: "delete" });
    expect(w3.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    expect(w.worker().deploys, "the takeover puts this package's router there").toBe(2);
    expect([w.cf.buckets.size, d?.list?.size]).toEqual([1, 1]);
  });

  /** A router, another one's bucket that comes first in the account's list, and a second Mac that knows neither. */
  async function secondMac(args: string[] = []) {
    const w = new World();
    const w2 = new World();
    for (const { prompt } of [w, w2]) {
      prompt.on(/Access Key ID/, "c".repeat(32)).on(/Secret Access Key/, "d".repeat(64)).on(/limited to object read and write/, true);
    }
    await w.init(args);
    const own = [...w.cf.buckets.keys()][0] as string;
    w.cf.buckets.set("lunafold-000000", { managed: false, customDomains: [] });
    w2.cf.workers = w.cf.workers;
    w2.cf.buckets = w.cf.buckets;
    w2.router = w.router;
    return { w, w2, own };
  }

  const S3 = ["--storage", "s3"];
  // The takeover is a recovery, so it deploys the router (auth.md §6). The router says how it keeps its files, and there is
  // no way from one kind of bucket to the other.
  it.each<{ router: string[]; again: string[]; deploys: number; refused?: true }>([
    { router: [], again: [], deploys: 2 }, // the same version with the same configuration is not deployed again
    { router: S3, again: S3, deploys: 2 },
    { router: S3, again: [], deploys: 2 },
    { router: [], again: S3, deploys: 2, refused: true },
  ])("a Mac that takes a router over deploys it with the bucket its Worker uses, without asking, and again later (%j)", async ({ router, again, deploys, refused }) => {
    const { w, w2, own } = await secondMac(router);
    const uses = (mode: string[]) => (mode === S3 ? { vars: { LUNAFOLD_STORAGE: "s3", S3_BUCKET: own } } : { r2_buckets: [{ binding: "BUCKET", bucket_name: own }] });
    await w2.init(["--recover"]);
    expect(w.worker().deploys).toBe(2);
    expect(w.worker().config).toMatchObject(uses(router));
    if (refused) await expect(w2.init(again)).rejects.toMatchObject({ code: "storage_stays" });
    else await w2.init(again);
    expect(w.worker().deploys).toBe(deploys);
    expect(w.worker().config).toMatchObject(uses(router));
    expect(w2.prompt.selects.some((s) => /Which bucket/.test(s.question))).toBe(false);
    // The keys of its storage stay in the router.
    expect(w2.prompt.asked.some((q) => /Access Key/.test(q))).toBe(false);
  });

  it("stops when Cloudflare does not say which bucket a router uses: none is guessed, also not the only one, and nothing changes", async () => {
    for (const several of [true, false]) {
      const { w, w2 } = await secondMac();
      if (!several) w2.cf.buckets.delete("lunafold-000000");
      w2.cf.tellsBucket = false;
      const before = w2.cf.holds();
      await expect(w2.init(["--recover"])).rejects.toMatchObject({ code: "bucket_unknown" });
      expect(w2.cf.holds()).toEqual(before);
      expect(w.deployment()?.bootstraps).toHaveLength(1);
      expect(w2.prompt.asked.filter((q) => /bucket|storage/i.test(q))).toEqual([]);
    }
  });

  it("the Worker's bucket wins over the one this Mac recorded: a binding repaired in the dashboard stays repaired", async () => {
    const { w, w2, own } = await secondMac();
    await w2.init(["--recover"]);
    // A wrong answer left this name here. The owner has connected the Worker to its own bucket again since.
    const router = { ...(w2.state().router as object), deployedVersion: undefined }; // the next version deploys again
    w2.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, JSON.stringify({ ...w2.state(), bucket: { name: "lunafold-000000" }, router }), 0o600);
    const { deploys } = w.worker();
    w2.publish("1.3.0");
    await w2.init();
    expect(w.worker().deploys).toBe(deploys + 1);
    expect(w.worker().config.r2_buckets).toEqual([{ binding: "BUCKET", bucket_name: own }]);
    expect(w2.state().bucket).toMatchObject({ name: own });
  });

  it("init --recover puts this package's router back before any token changes, and changes none when it cannot (auth.md §6)", async () => {
    const w = new World();
    await w.init();
    const worker = () => w.worker();
    const honest = worker().bundle;
    const before = w.keychain.get("device-token");
    // Someone else changed the code. It carries the same version, so a plain run takes it for its own.
    worker().bundle = `${honest}\n// reads what every device sends`;

    w.cf.failDeploys = 2; // setup tries an upload twice
    await expect(w.init(["--recover"])).rejects.toThrow();
    expect(w.deployment()?.bootstraps).toHaveLength(1);
    expect(w.keychain.get("device-token")).toBe(before);

    const running: (string | undefined)[] = [];
    const set = w.keychain.set.bind(w.keychain);
    w.keychain.set = (k, v) => {
      running.push(worker().bundle);
      return set(k, v);
    };
    await w.init(["--recover"]);
    expect(running).toEqual([honest]);
    expect(worker().bundle).toBe(honest);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    expect(w.keychain.get("device-token")).not.toBe(before);
  });

  it.each([[[]], [["--domain", "files.example.com"]]])("init --recover on another Mac takes the router's address and its bucket from its Worker, and asks for neither (D-353, %j)", async (args) => {
    const w = new World();
    w.cf.zones.set("zone1", { name: "example.com", alwaysHttps: false });
    await w.init(args);
    const { config } = w.worker();
    const w2 = new World();
    w2.cf = Object.assign(w.cf, { fs: w2.fs });
    w2.router = w.router;
    w.cf.buckets.set("lunafold-aaaaaa", { managed: false, customDomains: [] });
    await w2.init(["--recover"]);
    expect(w2.prompt.asked.filter((q) => /custom domain|Host name|address|Which bucket|Worker name/i.test(q))).toEqual([]);
    expect(w2.hubUrl).toBe(args.length > 0 ? "https://files.example.com" : `https://${w.hub}.owner.workers.dev`);
    expect(w.worker().deploys).toBe(2);
    expect(w.worker().config).toEqual(config);
  });
});

describe("laptop steps", () => {
  it("hooks that cannot be installed are tried twice, named in the last lines, and installed by the next run", async () => {
    const w = new World();
    w.hooksFailures = 2;
    await w.init();
    expect(w.hooksInstalled).toBe(0);
    expect(w.output()).toContain("(almost full) the hooks for Claude Code are missing.");
    expect(w.output()).toContain("Next: run `~/.lunafold/bin/lunafold hooks install`. It says what is in the way.");
    expect((w.state().done as Record<string, unknown>).hooks).toBeUndefined();
    const lines = w.out.length;
    await w.init();
    expect(w.hooksInstalled).toBe(1);
    expect((w.state().done as Record<string, unknown>).hooks).toEqual(expect.any(Number));
    expect(w.out.slice(lines).join("\n")).not.toContain("are missing");
  });

  it("refuses the home folder, also as `~/.`, a folder above it, a missing folder and one inside ~/.lunafold, before anybody signs in", async () => {
    const cases: [string, string][] = [
      [HOME, "Your home folder cannot be a workspace."],
      // Claude keeps its login in the home folder, so neither it nor a folder that holds it becomes a workspace.
      [`${HOME}/`, "Your home folder cannot be a workspace."],
      [`${HOME}/.`, "Your home folder cannot be a workspace."],
      [`/${HOME}`, "Your home folder cannot be a workspace."],
      [`${FOLDER}/..`, "Your home folder cannot be a workspace."],
      ["/Users", "holds your home folder"],
      ["/", "holds your home folder"],
      [`${HOME}/missing`, "There is no folder ~/missing."],
      [`${HOME}/.lunafold/bin`, "is a hidden folder of your home folder"],
      [`${HOME}/notes/../.lunafold/bin/`, "is a hidden folder of your home folder"],
    ];
    for (const [bad, reason] of cases) {
      const w = new World();
      w.fs.mkdirSync(`${HOME}/.lunafold/bin`);
      const err = await w.init(["--folder", bad]).then(
        () => null,
        (e: unknown) => e,
      );
      expect(err).toMatchObject({ code: "folder_invalid" });
      expect((err as Error).message).toContain(reason);
      expect([w.cf.workers.size, w.cf.logins]).toEqual([0, 0]);
    }
  });
});

describe("locking and dry run", () => {
  it("refuses to run next to another setup, and takes over a stale lock", async () => {
    const w = new World();
    w.fs.writeSync(`${HOME}/.lunafold/setup.lock`, JSON.stringify({ pid: 999 }), 0o600);
    w.alivePids.add(999);
    await expect(w.init()).rejects.toMatchObject({ code: "setup_running" });
    w.alivePids.clear();
    await w.init();
    expect(w.fs.files.has(`${HOME}/.lunafold/setup.lock`)).toBe(false);
  });

  it("a lock from before this computer's start stops nobody, also when another program has its number now", async () => {
    const w = new World();
    const locked = (startedAt: number) => w.fs.writeSync(`${HOME}/.lunafold/setup.lock`, JSON.stringify({ pid: 999, startedAt }), 0o600);
    w.alivePids.add(999);
    w.sys = { bootedAt: w.t };
    locked(w.t);
    await expect(w.init()).rejects.toMatchObject({ code: "setup_running" });
    locked(w.t - 1);
    await w.init();
    expect(w.status).toBe(0);
  });

  it("takes away what a killed run left: its temporary folders and the files it had not finished writing", async () => {
    const w = new World();
    const half = [".setup-state.json.0123456789ab.tmp", ".config.json.0123456789ab.tmp", "bin/.lunafold.0123456789ab.tmp"].map((f) => `${HOME}/.lunafold/${f}`);
    half.push(`${HOME}/Library/LaunchAgents/.${LAUNCHD_LABEL}.plist.0123456789ab.tmp`);
    const others = [`${HOME}/.lunafold/.notes.0123456789ab.tmp`, `${HOME}/Library/LaunchAgents/.com.other.plist.0123456789ab.tmp`, `${HOME}/.lunafold/.config.json.tmp`];
    for (const file of [...half, ...others]) w.fs.writeSync(file, "x", 0o600);
    for (const dir of [`${TMP}/lunafold-deploy-a1b2c3`, `${HOME}/lunafold-page-a1b2c3`]) w.fs.mkdirSync(dir, 0o700);
    await w.init();
    const there = [...w.fs.files.keys(), ...w.fs.dirs.keys()];
    expect(there.filter((path) => half.includes(path) || /lunafold-(?:deploy|page)-/.test(path))).toEqual([]);
    expect(others.filter((path) => !there.includes(path))).toEqual([]);
  });

  it("--dry-run prints every step and changes nothing", async () => {
    const w = freshFlyAnswers(new World());
    const files = new Map(w.fs.files);
    const dirs = new Map(w.fs.dirs);
    await w.init(["--dry-run", "--storage", "r2"]);
    expect(w.fs.files).toEqual(files);
    expect(w.fs.dirs).toEqual(dirs);
    expect(w.fs.writes).toEqual([]);
    expect(w.cf.workers.size + w.cf.buckets.size + w.fly.apps.size + w.router.deployments.size).toBe(0);
    expect(w.cf.logins + w.downloaded.length + w.launchdBootstraps + w.hooksInstalled).toBe(0);
    expect(w.browserOpened).toEqual([]);
    const out = w.output();
    for (const s of ["would create R2 bucket", "wrangler login", "wrangler deploy", "--secrets-file", "would create Fly app", "wrangler logout", "lunafold keychain set device-token", "launchctl bootstrap", "would write /Users/owner/.lunafold/config.json (mode 600)"]) {
      expect(out).toContain(s);
    }
    expect(out).toMatch(/POST https:\/\/lunafold-[a-z0-9]{6}\.your-subdomain\.workers\.dev\/v1\/bootstrap/);
    expect(out).not.toContain("dry-run-placeholder-secret-value");
    expect(out.split("\n").filter((l) => l.startsWith("[dry run]") && l.includes("→") && /Cloudflare|Worker|domain|spending/i.test(l))).toEqual([]);
    // Nor does it speak of a page or a sign-in that there is not.
    expect(out).not.toMatch(/browser opens now|Setup ended/);
  });

  it("--dry-run on a computer that has a hub goes by its record; without one it finds no hub to take back", async () => {
    for (const args of [[], ["--storage", "s3"], ["--own-host", "me@build-box"]]) {
      const w = new World();
      w.prompt.on(/Access Key ID/, "a".repeat(32)).on(/Secret Access Key/, "b".repeat(64)).on(/limited to object read and write/, true);
      await w.init(args);
      const files = new Map(w.fs.files);
      const before = w.cf.holds();
      for (const again of [["--dry-run"], ["--dry-run", "--recover"]]) {
        w.out.length = 0;
        await w.init(again);
        // Only a hub that is taken back needs the account.
        expect(w.out.includes("ok Signed in: Owner's Account.")).toBe(again.includes("--recover"));
        expect(w.output()).toContain(w.hubUrl);
        expect(w.output()).not.toMatch(/your-subdomain|browser opens now/);
      }
      expect(w.fs.files).toEqual(files);
      expect(w.cf.holds()).toEqual(before);
    }
    await expect(new World().init(["--dry-run", "--recover"])).rejects.toMatchObject({
      code: "dry_run_recover",
      message: "A dry run does not look into your Cloudflare account, so it finds no hub to take back.",
    });
  });
});

describe("uninstall", () => {
  it("without a terminal is a stop with one way on, and takes nothing", async () => {
    const w = new World();
    await w.init();
    const files = [...w.fs.files.keys()];
    w.prompt.interactive = false;
    w.prompt.confirm = () => Promise.reject(new Error("setup needs an answer here"));
    await expect(w.uninstall()).rejects.toMatchObject({
      code: "no_terminal",
      message: "Nobody could say yes, so nothing was removed.",
      hint: "run `npx lunafold uninstall` in a terminal.",
    });
    expect([[...w.fs.files.keys()], w.loaded.size]).toEqual([files, 1]);
  });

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
    expect(out).toContain("To delete the cloud side too, in your Cloudflare account Owner's Account (this deletes your synced files and history there):");
    // The person's own wrangler runs it, which can be signed in to another account.
    expect(out).toContain(`  CLOUDFLARE_ACCOUNT_ID=${ACCOUNT_ID} \\\n    npx wrangler delete --name ${w.hub}\n`);
    expect(out).toContain(`fly apps destroy ${w.flyApp().name}`);
    await w.uninstall(["--purge"]);
    expect([...w.fs.files.keys()].some((k) => k.startsWith(`${HOME}/.lunafold`))).toBe(false);
  });

  // Another machine's version took their place in the folder, and a text of a person is never deleted by itself.
  it.each([
    [1, "the file", "The file in ~/.lunafold/kept/files stays: another machine's version took its place, and the text may stand nowhere else. Look at it, then delete that folder by hand."],
    [3, "the 3 files", "The 3 files in ~/.lunafold/kept/files stay: another machine's version took their place, and the text may stand nowhere else. Look at them, then delete that folder by hand."],
  ])("--purge leaves the texts that a change replaced here, and says so before and after: %i", async (n, some, stays) => {
    const w = new World();
    await w.init();
    const texts = Array.from({ length: n }, (_, i) => `${HOME}/.lunafold/kept/files/spc_1/2026-12-0${i + 1}/app/notes.md`);
    for (const p of texts) w.fs.writeSync(p, "an evening's work");
    w.fs.writeSync(`${HOME}/.lunafold/kept/other/a`, "Lunafold's own");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    expect(w.output()).toContain(`\`npx lunafold uninstall --purge\` removes it too, but not ${some} in ~/.lunafold/kept/files.`);
    for (let run = 0; run < 2; run++) {
      await w.uninstall(["--purge"]);
      expect(w.prompt.asked.at(-1)).toContain(`and all of ~/.lunafold but ${some} in ~/.lunafold/kept/files? Your folder and your hub stay.`);
      expect(w.output()).toContain(stays);
      expect(w.output()).not.toContain("Removed ~/.lunafold.");
      expect([...w.fs.files.keys()].filter((k) => k.startsWith(`${HOME}/.lunafold`))).toEqual(texts);
      expect(texts.map((p) => w.fs.text(p))).toEqual(texts.map(() => "an evening's work"));
    }
    // By hand, as the line says: then nothing holds the folder.
    for (const p of texts) w.fs.files.delete(p);
    await w.uninstall(["--purge"]);
    expect(w.fs.isDir(`${HOME}/.lunafold`)).toBe(false);
  });

  // data.md §5.1
  it("takes its folder for big files on another disk with --purge, names it before, and leaves another computer's there", async () => {
    const w = new World();
    await w.init();
    const config = JSON.parse(Buffer.from(w.fs.files.get(`${HOME}/.lunafold/config.json`)!.data).toString()) as { deviceId: string; spaces: object[] };
    config.spaces.push({ spaceId: "spc_01jzx5k8q2w3e4r5t6y7v8b9m1", path: "/Volumes/Big/dev", name: "dev" }, { spaceId: "spc_01jzx5k8q2w3e4r5t6y7v8b9m2", path: "/Volumes/Two/a/dev", name: "two" });
    w.fs.writeSync(`${HOME}/.lunafold/config.json`, JSON.stringify(config), 0o600);
    const mine = [`/Volumes/Big/.lunafold-data/${config.deviceId}/keep/1`, `/Volumes/Two/a/dev/.lunafold-tmp-data/${config.deviceId}/keep/2`];
    const others = ["/Volumes/Big/.lunafold-data/dev_01jzx5k8q2w3e4r5t6y7v8b9m9/keep/3", "/Volumes/Big/dev/train/data/a.bin"];
    for (const p of [...mine, ...others]) w.fs.writeSync(p, "bytes");
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    for (const p of [...mine, ...others]) expect(w.fs.files.has(p), p).toBe(true);
    expect(w.prompt.asked.at(-1)).not.toContain("/Volumes");
    await w.uninstall(["--purge"]);
    expect(w.prompt.asked.at(-1)).toContain("and all of ~/.lunafold, /Volumes/Big/.lunafold-data, /Volumes/Two/a/dev/.lunafold-tmp-data? Your folder and your hub stay.");
    for (const p of mine) expect(w.fs.files.has(p), p).toBe(false);
    for (const p of others) expect(w.fs.files.has(p), p).toBe(true);
    expect(w.fs.isDir("/Volumes/Two/a/dev/.lunafold-tmp-data")).toBe(false);
    expect(w.output()).toContain("Removed /Volumes/Big/.lunafold-data, where Lunafold kept big files.");
  });

  it("after a setup that stopped before the program had its settings, it sends nobody to look for hooks", async () => {
    const w = new World();
    w.prompt.on(/^Remove /, true);
    w.cf.failDeploys = 2;
    await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
    expect([w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`), w.fs.files.has(`${HOME}/.lunafold/config.json`)]).toEqual([true, false]);
    await w.uninstall();
    // The program itself would answer "not set up on this laptop", and the person would look for entries that nobody made.
    expect([w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`), w.hooksUninstalled]).toEqual([false, 0]);
  });

  it("names in the account only what the record says is there", async () => {
    const w = new World();
    w.prompt.on(/^Remove /, true);
    // Stopped right before its upload began: the storage is there, and the name of the hub is only drawn.
    const api = w.cf.api.bind(w.cf);
    w.cf.api = (token) => {
      const cf = api(token);
      return { ...cf, createBucket: async (id, name) => (w.cf.put("lunafold-k3x9a2", {}, { deploys: 0, createdAt: w.t }), cf.createBucket(id, name)) };
    };
    await expect(w.init()).rejects.toMatchObject({ code: "hub_filling" });
    expect(w.state().router).toMatchObject({ workerName: w.hub });
    await w.uninstall();
    expect(w.output()).toContain(`Cloudflare dashboard → R2 → ${(w.state().bucket as { name: string }).name} → empty it, then delete it`);
    expect(w.output()).not.toMatch(/wrangler delete|was cut|asks you to sign in/);
  });

  const DELETES = "Cloudflare asks you to sign in again for it. It may warn of containers: Lunafold made none.";
  describe.each([[[]], [["--purge"]]])("%j, of the hub's name in the account", (args) => {
    it.each<[string, (w: World) => void, number]>([
      ["after an upload that was cut", (w) => (w.cf.emptyDeploys = 2), 0],
      ["after a cut right behind the upload", (w) => (w.cf.cutDeploys = 2), 1],
    ])("%s", async (_, cut, deploys) => {
      const w = new World();
      w.prompt.on(/^Remove /, true);
      cut(w);
      await expect(w.init()).rejects.toMatchObject({ code: "wrangler_failed" });
      const { hub } = w;
      expect(w.worker().deploys).toBeGreaterThanOrEqual(deploys);
      await w.uninstall(args);
      expect(w.output()).toContain(
        `The upload of your hub was cut. Its name can still be in your Cloudflare account. If no other computer uses it, delete it:\n${DELETES}\n  CLOUDFLARE_ACCOUNT_ID=${ACCOUNT_ID} \\\n    npx wrangler delete --name ${hub}\n`,
      );
      // The hub never heard of this computer.
      expect(w.output()).not.toMatch(/still lets|Remove the lunafold entries/);
      expect(w.hooksUninstalled).toBe(0);
    });

    it("of a whole setup", async () => {
      const w = new World();
      w.prompt.on(/^Remove /, true);
      w.cf.subdomain = null;
      await w.init();
      expect(w.state()).not.toHaveProperty("begun");
      const { hub } = w;
      await w.uninstall(args);
      const out = w.output();
      expect(out).toContain(`(this deletes your synced files and history there):\n${DELETES}\n  CLOUDFLARE_ACCOUNT_ID=${ACCOUNT_ID} \\\n    npx wrangler delete --name ${hub}\n`);
      expect(out).toContain("Your hub still lets this Mac in. To end that, run this on another computer of yours: `lunafold remove ");
      expect(out).toMatch(new RegExp(`Your account keeps its address ${w.cf.subdomain}\\.workers\\.dev\\. It is free\\.`));
      expect(out).not.toContain("was cut");
      expect(w.hooksUninstalled).toBe(1);
    });
  });

  it("ends the sign-in that a killed run left, for there may be no next one; beside a setup that runs it stops before it takes anything", async () => {
    const left = `${HOME}/.lunafold/lunafold-cf-left01`;
    for (const args of [[], ["--purge"]]) {
      const w = new World();
      w.prompt.on(/^Remove /, true);
      const killed = () => {
        w.fs.mkdirSync(left, 0o700);
        w.fs.writeSync(`${left}/.wrangler/config/default.toml`, 'oauth_token = "cf-oauth-token-left"\n', 0o600);
        w.cf.live.add("cf-oauth-token-left");
      };
      await w.init();
      killed();
      w.fs.mkdirSync(`${TMP}/lunafold-secrets-left02`, 0o700);
      w.fs.writeSync(`${HOME}/.lunafold/setup.lock`, JSON.stringify({ pid: 999 }), 0o600);
      w.alivePids.add(999);
      const files = [...w.fs.files.keys()];
      await expect(w.uninstall()).rejects.toMatchObject({
        code: "setup_running",
        message: "Setup is running here (pid 999).",
        hint: "end it with Ctrl-C there, then run the same command again.",
      });
      expect([w.cf.live.size, [...w.fs.files.keys()], w.loaded.size]).toEqual([1, files, 1]);
      w.alivePids.clear();
      await w.uninstall(args);
      expect([w.cf.live.size, w.fs.isDir(left), await w.fs.readdir(TMP)]).toEqual([0, false, []]);
    }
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
    await w.init(["--own-one-liner"]);
    w.prompt.on(/^Remove /, true);
    await w.uninstall();
    const out = w.output();
    expect(out).toContain("docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down");
    expect(out).toContain("docker stop -t 30 lunafold-machine && docker rm lunafold-machine");
    expect(out).toContain("docker volume rm -f lunafold-data lunafold-home lunafold-users lunafold-work && rm -f ~/.lunafold/machine.env ~/.lunafold/compose.yaml ~/.lunafold/host.lines");
    expect(out).not.toMatch(/docker rm -f/);
    // Claude signs out first, while its login is there.
    const logout = out.indexOf("docker exec lunafold-machine lunafold agent logout claude");
    expect(logout).toBeGreaterThan(-1);
    expect(logout).toBeLessThan(out.indexOf("compose.yaml down"));
  });
});
