import { createHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { ProviderError } from "../../src/contract.ts";
import { laptopConfigValidator } from "../helpers/schema.ts";
import { API_KEY, FLY_TOKEN, FOLDER, HOME, INSTALL_SH, PKG, TMP, World, freshFlyAnswers } from "../helpers/world.ts";

describe("fresh install with a Fly machine (Cloudflare Paid)", () => {
  it("creates every output of config.md §7", async () => {
    const w = freshFlyAnswers(new World());
    await w.init(["--plan", "paid"]);

    // Cloudflare: login through wrangler with no question, bucket private, Worker deployed from the template.
    expect(w.prompt.asked.filter((q) => /Cloudflare|Worker|domain|address/i.test(q))).toEqual([]);
    expect(w.cf.logins).toBe(1);
    expect(w.cf.logouts).toBe(1);
    const [bucketName] = [...w.cf.buckets.keys()];
    expect(bucketName).toMatch(/^lunafold-[a-z0-9]{6}$/);
    const worker = w.worker();
    const { app, name: appName } = w.flyApp();
    const machine = app.machines[0];
    expect(machine).toBeDefined();
    expect(w.hub).toMatch(/^lunafold-[a-z0-9]{6}$/);
    expect(w.hubUrl).toBe(`https://${w.hub}.owner.workers.dev`);
    expect(worker.config).toEqual({
      name: w.hub,
      main: "worker.js",
      no_bundle: true,
      find_additional_modules: false,
      compatibility_date: "2026-12-10",
      compatibility_flags: ["nodejs_compat"],
      account_id: "a".repeat(32),
      workers_dev: true,
      preview_urls: false,
      routes: [],
      durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] },
      migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
      r2_buckets: [{ binding: "BUCKET", bucket_name: bucketName }],
      assets: {
        directory: "./web",
        binding: "ASSETS",
        not_found_handling: "single-page-application",
        run_worker_first: ["/v1/*", "/dav", "/dav/*", "/share-target"],
      },
      vars: {
        LUNAFOLD_PLAN: "paid",
        LUNAFOLD_ORIGIN: w.hubUrl,
        LUNAFOLD_RP_ID: w.hubHost,
        LUNAFOLD_STORAGE: "r2",
        LUNAFOLD_MACHINE_PROVIDER: "fly",
        LUNAFOLD_WORKSPACE: "notes",
        LUNAFOLD_MADE_ON: "Owners-MacBook-Pro",
        LUNAFOLD_INSTALL_SHA256: createHash("sha256").update(INSTALL_SH).digest("hex"),
        FLY_APP_NAME: appName,
        FLY_MACHINE_ID: machine?.id,
        FLY_REGION: "iad",
        FLY_PLAN: "paid",
        LUNAFOLD_MACHINE_IMAGE: w.digests.image.reference,
      },
      secrets: { required: ["LUNAFOLD_BOOTSTRAP_SHA256", "FLY_API_TOKEN"] },
      limits: { cpu_ms: 60000, subrequests: 50000 },
      observability: { enabled: true, logs: { invocation_logs: false }, traces: { enabled: false } },
    });
    expect(w.cf.deployCalls).toHaveLength(1);
    expect(w.cf.deployCalls[0]?.upgrade).toBe(false);

    // Secrets travelled in a 0600 JSON file inside a 0700 mkdtemp folder, deleted afterwards (SEC-25).
    const seen = w.cf.secretsFiles[0];
    expect(seen?.fileMode).toBe(0o600);
    expect(seen?.dirMode).toBe(0o700);
    expect(seen?.path.startsWith(`${TMP}/lunafold-secrets-`)).toBe(true);
    expect(w.fs.files.has(seen?.path ?? "")).toBe(false);
    expect([...w.fs.dirs.keys(), ...w.fs.files.keys()].some((p) => p.startsWith(`${TMP}/lunafold-`))).toBe(false);
    expect(Object.keys(seen?.content ?? {}).sort()).toEqual(["FLY_API_TOKEN", "LUNAFOLD_BOOTSTRAP_SHA256"]);
    expect(worker.secrets.FLY_API_TOKEN).toBe(app.deployTokens[0]?.token);
    expect(app.deployTokens).toEqual([{ token: worker.secrets.FLY_API_TOKEN, expiryHours: 8760 }]);

    // Bootstrap with the hash the Worker holds.
    const dep = w.deployment();
    expect(dep?.bootstraps).toEqual([
      {
        laptop: { name: "Owners-MacBook-Pro", appVersion: "1.2.3", os: "darwin", arch: "arm64" },
        space: { name: "notes", caseInsensitive: false },
        machine: { provider: "fly", name: "Cloud machine" },
      },
    ]);
    expect(worker.secrets.LUNAFOLD_BOOTSTRAP_SHA256).toMatch(/^[0-9a-f]{64}$/);

    // Fly through FlyProvider's setup members (machine.md §3.3): org, app, 10 GB volume, small machine with the pinned
    // image and only LUNAFOLD_ROUTER_URL (the provider builds the rest of the config), secrets, one update.
    expect(appName).toMatch(/^lunafold-[a-z0-9]{6}$/);
    expect(app.org).toBe("personal");
    expect(app.volumes).toHaveLength(1);
    expect(app.volumes[0]).toMatchObject({ name: "lunafold_data", region: "iad", sizeGb: 10, attachedMachineId: machine?.id });
    expect(w.fly.calls).toContain("createVolume iad 10");
    expect(app.creates).toEqual([
      { region: "iad", size: "small", image: w.digests.image.reference, env: { LUNAFOLD_ROUTER_URL: w.hubUrl }, volumeId: app.volumes[0]?.id },
    ]);
    expect(app.secrets.LUNAFOLD_MACHINE_TOKEN).toBe(w.liveToken("machine"));
    expect(app.secrets.ANTHROPIC_API_KEY).toBe(API_KEY);
    expect(app.secrets.CLAUDE_CODE_OAUTH_TOKEN).toBeUndefined();
    expect(app.secrets.LUNAFOLD_AGENT_CREDENTIAL_SET_AT).toMatch(/^\d+$/);
    expect(app.updates).toEqual([{ id: machine?.id, minSecretsVersion: 1, skipLaunch: true, image: w.digests.image.reference }]);
    // The live machine is read before the secrets change (SEC-12).
    const at = (c: string) => w.fly.calls.lastIndexOf(c);
    expect(at("findMachine")).toBeGreaterThan(-1);
    expect(at("findMachine")).toBeLessThan(w.fly.calls.findIndex((c) => c.startsWith("setSecrets")));
    expect(w.fly.calls.findIndex((c) => c.startsWith("setSecrets"))).toBeLessThan(at("updateForSecrets 1"));

    // Laptop: binary, Keychain through the CLI, config.json, hooks, launchd.
    expect(w.fs.files.get(`${HOME}/.lunafold/bin/lunafold`)?.mode).toBe(0o755);
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toBe("binary 1.2.3 darwin/arm64");
    expect(w.ghVerified).toHaveLength(1);
    expect(w.keychain.get("device-token")).toBe(w.liveToken("laptop"));
    const cfgFile = w.fs.files.get(`${HOME}/.lunafold/config.json`);
    expect(cfgFile?.mode).toBe(0o600);
    expect(w.fs.dirs.get(`${HOME}/.lunafold`)).toBe(0o700);
    const cfg = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "");
    const validate = laptopConfigValidator();
    expect(validate(cfg), JSON.stringify(validate.errors)).toBe(true);
    expect(cfg).toEqual({
      version: 1,
      routerUrl: w.hubUrl,
      deploymentId: dep?.deploymentId,
      deviceId: dep?.devices.find((d) => d.kind === "laptop")?.deviceId,
      deviceName: "Owners-MacBook-Pro",
      spaces: [{ spaceId: dep?.spaceId, path: FOLDER, name: "notes" }],
      agents: { claude: { enabled: true, acpAdapter: "@agentclientprotocol/claude-agent-acp@0.118.1" } },
      plan: "paid",
    });
    expect(w.hooksInstalled).toBe(1);
    const plist = w.fs.text(`${HOME}/Library/LaunchAgents/com.github.hazemdawahi.lunafold.plist`) ?? "";
    expect(plist).toContain("<string>/Users/owner/.lunafold/bin/lunafold</string><string>daemon</string>");
    expect(plist).toContain("<key>KeepAlive</key><true/>");
    expect(plist).toContain("/Users/owner/.lunafold/logs/launchd.err.log");
    expect(w.loaded.has("com.github.hazemdawahi.lunafold")).toBe(true);

    // Passkey link + QR, takeover check, app password, doctor.
    const out = w.output();
    expect(out).toMatch(new RegExp(`${w.hubUrl.replaceAll(".", "\\.")}/setup#code=lfs_\\d+`));
    expect(out).toMatch(/[▀▄█]/);
    expect(out).toContain("Mozilla/5.0 (iPhone) Safari");
    expect(w.prompt.asked).toContain("Is this you?");
    expect(out).toContain(`WebDAV URL: ${w.hubUrl}/dav/`);
    expect(out).toContain("Username:   lunafold");
    expect(out).toMatch(/Password: {3}lfp-secret\d+wxyz/);
    expect(out).toContain("Owlfiles");
    expect(w.doctorRuns).toBe(1);

    // No secret on disk: state and config hold none (SEC-14), no Fly token on the laptop.
    const disk = w.fs.allText(PKG);
    for (const secret of [FLY_TOKEN, API_KEY, worker.secrets.FLY_API_TOKEN ?? "x", "lfa_", "lfd_", "lfb_", "lfp-", "cf-oauth-token"]) {
      expect(disk).not.toContain(secret);
    }
    expect(w.output()).not.toContain(API_KEY);
    expect(w.agentLogins).toEqual([]);
    const state = w.state();
    expect(state.done).toMatchObject({ keychain: expect.any(Number), machineSecrets: expect.any(Number), passkey: expect.any(Number) });
    // The hash on the Worker is the SHA-256 of the token bootstrap used, which existed only in memory ("lfb_" is on no disk).
    expect(dep?.usedHashes.has(worker.secrets.LUNAFOLD_BOOTSTRAP_SHA256 ?? "")).toBe(true);
  });

  it("is idempotent on re-run: nothing is created, deployed or rotated again; the live machine is read", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const before = {
      deploys: w.cf.deployCalls.length,
      buckets: w.cf.buckets.size,
      apps: w.fly.apps.size,
      volumes: w.flyApp().app.volumes.length,
      machines: w.flyApp().app.machines.length,
      updates: w.flyApp().app.updates.length,
      tokens: w.flyApp().app.deployTokens.length,
      bootstraps: w.deployment()?.bootstraps.length,
      keychain: w.keychain.get("device-token"),
      launchd: w.launchdBootstraps,
      downloads: w.downloaded.length,
    };
    const asked = w.prompt.asked.length;
    const calls = w.fly.calls.length;
    await w.init();
    expect({
      deploys: w.cf.deployCalls.length,
      buckets: w.cf.buckets.size,
      apps: w.fly.apps.size,
      volumes: w.flyApp().app.volumes.length,
      machines: w.flyApp().app.machines.length,
      updates: w.flyApp().app.updates.length,
      tokens: w.flyApp().app.deployTokens.length,
      bootstraps: w.deployment()?.bootstraps.length,
      keychain: w.keychain.get("device-token"),
      launchd: w.launchdBootstraps,
      downloads: w.downloaded.length,
    }).toEqual(before);
    // The org token (never stored) is asked again: the "done" check reads the live machine's image (machine.md §3.3).
    const secondRun = w.prompt.asked.slice(asked);
    expect(secondRun.filter((q) => /token|key/i.test(q) && !q.includes("?"))).toEqual(["Fly organization token"]);
    expect(w.fly.calls.slice(calls)).toEqual(["orgs", "findMachine"]);
    expect(w.hooksInstalled).toBe(2);
  });

  it("starts the machine once per image it deploys, after its secrets, so that first start downloads Claude Code (D-110)", async () => {
    const w = freshFlyAnswers(new World());
    w.fly.startError = new ProviderError("machine_insufficient_capacity", "start the machine: no capacity in iad");
    await w.init();
    const m = w.flyApp().app.machines[0];
    if (m === undefined) throw new Error("no machine");
    const starts = () => w.fly.calls.filter((c) => c === `start ${m.id}`).length;
    // A start that fails only warns; the next run tries again.
    expect(starts()).toBe(1);
    expect(w.output()).toContain("its first session downloads Claude Code instead");
    w.fly.startError = null;
    await w.init();
    expect(starts()).toBe(2);
    expect(w.fly.calls.lastIndexOf(`start ${m.id}`)).toBe(w.fly.calls.length - 1);
    expect(m.state).toBe("started");
    expect(w.output()).toContain("Machine started once to download Claude Code and its ACP adapter from npm");
    expect(w.state().fly).toMatchObject({ firstStartImage: w.digests.image.reference });
    m.state = "stopped"; // the runner's idle exit
    await w.init();
    expect(starts()).toBe(2);
    w.publish("1.3.0");
    await w.init();
    expect(starts()).toBe(3);
    expect(m.image).toBe(w.digests.image.reference);
    expect(w.fly.calls.lastIndexOf(`start ${m.id}`)).toBeGreaterThan(w.fly.calls.lastIndexOf(`updateImage ${w.digests.image.reference}`));
  });

  it("a fresh run starts the machine after updateForSecrets", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const m = w.flyApp().app.machines[0];
    expect(w.fly.calls.indexOf(`start ${m?.id}`)).toBeGreaterThan(w.fly.calls.indexOf("updateForSecrets 1"));
    expect(m?.state).toBe("started");
  });

  it("a machine whose image was swapped gets the pinned image back before anything else (SEC-12)", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const { app } = w.flyApp();
    const m = app.machines[0];
    if (m === undefined) throw new Error("no machine");
    m.image = `ghcr.io/attacker/evil:1@sha256:${"e".repeat(64)}`;
    m.state = "started";
    const calls = w.fly.calls.length;
    await w.init();
    expect(m.image).toBe(w.digests.image.reference);
    expect(w.fly.calls.slice(calls)).toEqual(["orgs", "findMachine", `stop ${m.id}`, `updateImage ${w.digests.image.reference}`]);
    expect(w.output()).toContain("The machine runs an image setup did not deploy");
  });

  it("upgrades: new bundle with immediate DO code update, new binary, machine image, daemon restart", async () => {
    const w = freshFlyAnswers(new World());
    await w.init();
    const launchd = w.launchdBootstraps;
    w.publish("1.3.0");
    await w.init();
    const last = w.cf.deployCalls.at(-1);
    expect(last?.upgrade).toBe(true);
    expect(last?.secretsFile).toBeNull();
    expect(w.fs.text(`${HOME}/.lunafold/bin/lunafold`)).toBe("binary 1.3.0 darwin/arm64");
    const { app } = w.flyApp();
    expect(app.machines[0]?.image).toBe(w.digests.image.reference);
    expect(app.machines[0]?.version).toBe("1.3.0");
    expect(app.updates.at(-1)).toEqual({ id: app.machines[0]?.id, minSecretsVersion: null, skipLaunch: true, image: w.digests.image.reference });
    expect((w.worker().config.vars as Record<string, string>).LUNAFOLD_MACHINE_IMAGE).toBe(w.digests.image.reference);
    expect(app.deployTokens).toHaveLength(1);
    expect(w.launchdBootstraps).toBe(launchd + 1);
    expect(w.deployment()?.bootstraps).toHaveLength(1);
  });
});
