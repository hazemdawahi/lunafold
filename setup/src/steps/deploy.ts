// The hub's upload: the prebuilt bundle and the web app with a generated wrangler.json (config.md §4). Secrets go through
// a JSON file in a fresh 0700 temp directory that is deleted in `finally` (SEC-25). Then "Always Use HTTPS" for a custom
// domain (SEC-23), and the wait for the hub's address.
import { join } from "node:path";
import { DASHBOARD } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { awakeOn, type Ctx, persist, routerUrl, sessionsOn } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import { bucketOf } from "../io/cloudflare-api.ts";
import type { WranglerDeployResult } from "../io/types.ts";
import { backoffMs, withRetry } from "../lib/retry.ts";
import { startKeySecret } from "../lib/start-key-secret.ts";
import { TEMP_PREFIXES, withSecretsFile, withTempDir } from "../lib/temp.ts";
import { newBootstrapToken, sha256Hex } from "../lib/tokens.ts";
import { buildWranglerConfig, configSha256, WORKER_ASSETS_DIR, WORKER_MAIN, type WorkerMachine } from "../lib/wrangler-config.ts";
import { begunHere, hasHub, uploadEnded } from "../state.ts";
import { isVersion, newerBy, older } from "./again.ts";
import { ask, cloudflareFor, deletes, guarded } from "./cloudflare.ts";
import { machineImage, need, routerFor, type Trouble, untilEnter, wranglerFor } from "./common.ts";
import { installShPath } from "./own-machine.ts";
import { isOlderHere, lookForHubs, nameRefused, nameTaken, noOtherHub, olderHere } from "./router-host.ts";
import { recordStorage, sayMove } from "./storage.ts";

export const assetsDir = (ctx: Ctx): string => join(ctx.pkg.root, "assets", "router");

function workerMachine(ctx: Ctx): WorkerMachine {
  const provider = need(ctx.state.machine, "machine choice").provider;
  // A server that is added later has to run this image. A dev mode without --image has none to name.
  if (provider === "none") return ctx.opts.dev !== undefined && ctx.opts.image === undefined ? { provider } : { provider, image: machineImage(ctx) };
  if (provider === "own") return { provider, image: machineImage(ctx) };
  const f = need(ctx.state.fly, "Fly state");
  return {
    provider: "fly",
    app: need(f.app, "Fly app"),
    machineId: need(f.machineId, "Fly machine id"),
    region: f.region,
    flyPlan: f.plan,
    image: machineImage(ctx),
  };
}

const assetsMissing = (what: string): SetupError =>
  new SetupError(
    "assets_missing",
    `This copy of Lunafold has no ${what}.`,
    "in a checkout, run `npm run package-assets` after building router/ and router/web/. A published package has it.",
  );

/** SHA-256 of the installer that this package holds: a server that is added later runs this one. */
async function installSha256(ctx: Ctx): Promise<string> {
  const installer = await ctx.io.fs.readBytes(installShPath(ctx));
  if (installer === null && !ctx.dryRun) throw assetsMissing("deploy/install.sh");
  return sha256Hex(installer ?? "");
}

/**
 * An older version never goes over a newer one: another computer can have updated the hub since this run looked. The same
 * version twice is nothing. The version stands in the Worker's settings; without it the hub is from before that, and older: one
 * that gave this computer no list is not taken over (D-1768). Only where Cloudflare gives no settings the hub's own word counts,
 * and a silent one is not known. `--recover` asks no hub: it can be in wrong hands. Then the list of this computer says that the
 * hub is one of today, and without it nobody knows.
 */
async function noneNewer(ctx: Ctx, accountId: string, name: string): Promise<void> {
  const { io, opts, paths, pkg } = ctx;
  const its = await ask(ctx, (cf) => cf.workerSettings(accountId, name));
  if (its !== null && isOlderHere(ctx, its)) throw olderHere();
  let runs = its?.vars.LUNAFOLD_HUB_VERSION;
  const listed = ctx.state.done.trust !== undefined;
  if (its === null && !(opts.recover && listed)) {
    const said = listed ? await io.look.hub(paths.bin) : null;
    if (said === null || typeof said === "string") {
      throw new SetupError("hub_silent", "Cloudflare did not say which version your hub runs, so it stays as it is.", "run the same command again.");
    }
    runs = said.routerVersion;
  }
  if (!older(pkg.version, runs)) return;
  const what = `This is Lunafold ${pkg.version}, and your hub runs ${runs} by now: another computer updated it.`;
  if (!opts.recover) throw new SetupError("package_older", what, newerBy(ctx, "init"));
  throw new SetupError("package_older", what, [newerBy(ctx, "--recover"), "Is there no newer Lunafold? Then somebody else changed your hub. Your files stay on your computers. Delete the hub, and make a new one with `npx lunafold`:", ...deletes(ctx, accountId, name)].join("\n"));
}

/** `workspace`: the name that the hub carries now, for a recovery, which has no other. */
export async function workerConfig(ctx: Ctx, workspace?: string): Promise<Record<string, unknown>> {
  const { state } = ctx;
  const cf = need(state.cloudflare, "Cloudflare account");
  const router = need(state.router, "router host");
  const { storage, bucketName, ownStorage } = need(ctx.session.storage, "storage");
  return buildWranglerConfig({
    workerName: router.workerName,
    accountId: cf.accountId,
    plan: cf.plan,
    host: router.host,
    customDomain: router.customDomain,
    storage,
    ...(bucketName === null ? {} : { bucketName }),
    ownStorage,
    machine: workerMachine(ctx),
    workspace: state.bootstrap?.spaceName ?? workspace ?? need(state.folder, "folder").name,
    madeOn: router.madeOn ?? need(state.deviceName, "device name"),
    installSha256: await installSha256(ctx),
    version: ctx.pkg.version,
    sessions: sessionsOn(ctx),
  });
}

/**
 * A recovery deploys too, also the version that is there, and stops here when it cannot: whoever took the router over may
 * have changed its code, and after the recovery every device trusts what the router names (auth.md §6). Its two secrets,
 * the bootstrap hash and the Fly token, follow in recoverDeployment. `meanwhile`: a sentence for the wait of a new hub.
 */
export async function deployRouter(ctx: Ctx, meanwhile = ""): Promise<void> {
  const { io, state, session, pkg } = ctx;
  const { recover } = ctx.opts;
  const router = need(state.router, "router host");
  const accountId = need(state.cloudflare, "Cloudflare account").accountId;

  const secrets: Record<string, string> = {};
  if (state.bootstrap === undefined && !recover) {
    // A fresh token every run: an earlier run's token died with its process.
    session.bootstrapToken = newBootstrapToken(io.random.bytes);
    secrets.LUNAFOLD_BOOTSTRAP_SHA256 = session.bootstrapToken.sha256;
  }
  const flyToken = recover ? undefined : session.flyDeployToken;
  if (flyToken !== undefined) secrets.FLY_API_TOKEN = flyToken.token;
  if (session.s3 !== undefined) {
    secrets.S3_ACCESS_KEY_ID = session.s3.accessKeyId;
    secrets.S3_SECRET_ACCESS_KEY = session.s3.secretAccessKey;
  }
  const upToDate =
    !recover &&
    // After a rollback in the dashboard the hub runs without the bucket that this computer's last deploy gave it.
    !need(session.storage, "storage").move &&
    router.deployedVersion === pkg.version &&
    router.deployedConfigSha256 === configSha256(await workerConfig(ctx));
  if (upToDate && Object.keys(secrets).length === 0) return sayMove(ctx);

  const src = assetsDir(ctx);
  const mainSrc = join(src, WORKER_MAIN);
  const webSrc = join(src, WORKER_ASSETS_DIR);
  if (!ctx.dryRun && ((await io.fs.stat(mainSrc))?.isFile !== true || (await io.fs.stat(join(webSrc, "index.html")))?.isFile !== true)) {
    throw assetsMissing("hub in it");
  }

  const uploaded = () => ask(ctx, (cf) => cf.workerExists(accountId, router.workerName));
  const exists = hasHub(state) || recover;
  // Nothing had this name when it was chosen. Whatever has it by now is not ours.
  const no = exists ? null : await nameRefused(ctx, accountId, router.workerName, router.chosen === true);
  if (no !== null) throw no;
  // Somebody who sets up two computers at once would get two hubs: the first look was before the storage and the address.
  if (!exists && !ctx.opts.newHub) noOtherHub(ctx, await guarded(ctx, () => lookForHubs(ctx, session.workersKnown)));
  // An upload replaces every plain variable, so the two that belong to the hub are read before each.
  const there = exists ? await ask(ctx, (cf) => cf.workerSettings(accountId, router.workerName)) : null;
  const bound = there === null ? null : bucketOf(there);
  if (there !== null && there.vars.LUNAFOLD_ORIGIN === undefined) throw nameTaken(router.workerName);
  if (bound !== null && bound !== state.bucket?.name) {
    throw new SetupError("hub_changed", "Another computer changed your hub's storage just now.", "run the same command again.");
  }
  router.madeOn = there?.vars.LUNAFOLD_MADE_ON || router.madeOn || need(state.deviceName, "device name");
  const config = await workerConfig(ctx, there?.vars.LUNAFOLD_WORKSPACE || undefined);
  // One from an earlier version stays: without it the keys that the hub keeps could never be read again.
  if (awakeOn(ctx)("power")) Object.assign(secrets, startKeySecret(exists ? there : "none", io.random.bytes));

  const upload = (upgrade: boolean) => (): Promise<WranglerDeployResult> =>
    withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.deploy, async (dir) => {
      const mainBytes = need(ctx.dryRun ? new Uint8Array() : await io.fs.readBytes(mainSrc), "worker bundle");
      await io.fs.writeFileAtomic(join(dir, WORKER_MAIN), mainBytes, 0o600);
      await io.fs.copyDir(webSrc, join(dir, WORKER_ASSETS_DIR));
      const configPath = join(dir, "wrangler.json");
      await io.fs.writeFileAtomic(configPath, `${JSON.stringify(config, null, 2)}\n`, 0o600);
      const deploy = (secretsFile: string | null) => {
        if (!upgrade) ctx.made?.add("hub");
        return wranglerFor(ctx).deploy({ dir, configPath, secretsFile, upgrade, accountId });
      };
      return Object.keys(secrets).length > 0
        ? withSecretsFile(io.fs, io.sys.tmpdir, secrets, (file) => deploy(file))
        : deploy(null);
    });
  // Written down first: an upload that is cut can leave the name.
  if (!exists && !begunHere(state, accountId, router.workerName)) {
    state.begun = [...(state.begun ?? []), { name: router.workerName, accountId, ...(router.chosen ? { typed: true } : {}) }];
    await persist(ctx);
  }
  let result: WranglerDeployResult;
  for (let n = 1; ; n++) {
    try {
      // The upload before this one may have made the hub before it failed.
      const made = exists || (n > 1 && (await uploaded()));
      if (!made) ctx.made?.delete("hub");
      if (exists && !ctx.dryRun) await noneNewer(ctx, accountId, router.workerName);
      result = await guarded(ctx, upload(made), exists ? "Updating your hub" : `Making your hub.${meanwhile}`);
      break;
    } catch (e) {
      if (!(e instanceof SetupError && e.code === "wrangler_failed")) throw e;
      if (n < DEFAULTS.setupUploadAttempts) {
        await io.clock.sleep(backoffMs(n));
        continue;
      }
      if (!exists && !(await uploaded().catch(() => true))) ctx.made?.delete("hub");
      throw new SetupError(e.code, "Cloudflare did not take the hub.", "run the same command again. It goes on from here.", { why: e.why });
    }
  }

  const now = io.clock.now();
  router.deployedVersion = pkg.version;
  router.deployedConfigSha256 = configSha256(config);
  router.deployedAt = now;
  uploadEnded(state, accountId, router.workerName);
  if (flyToken !== undefined) {
    router.flyTokenSetAt = now;
    need(state.fly, "Fly state").deployTokenExpiresAt = flyToken.expiresAt;
    delete session.flyDeployToken;
  }
  if (session.s3 !== undefined) {
    router.s3SecretsSetAt = now;
    delete session.s3;
  }
  const stored = need(session.storage, "storage");
  recordStorage(ctx, stored);
  // A first setup uploads once more when its workspace got another name: that begins no other move.
  session.storage = { ...stored, move: false };
  await persist(ctx);
  sayMove(ctx);
  const dev = result.targets.find((t) => t.endsWith(".workers.dev"));
  if (!router.customDomain && dev !== undefined && dev.replace(/^https:\/\//, "") !== router.host) {
    throw new SetupError(
      "host_mismatch",
      `Cloudflare put your hub at ${dev}, and not at https://${router.host}.`,
      "look at your account's workers.dev name in the Cloudflare dashboard, then run the same command again.",
    );
  }
}

const permissionDenied = (e: unknown) => e instanceof ApiError && (e.status === 401 || e.status === 403 || e.code === "10000");

/** SEC-23: "Always Use HTTPS" on the custom domain's zone, by API when the credential may, else by the owner. */
export async function alwaysUseHttps(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const router = need(state.router, "router host");
  if (!router.customDomain || router.alwaysUseHttps !== undefined) return;
  const zoneId = need(router.zoneId, "zone id");
  // Not through `ask`: the sign-in does not ask for this right, so a refusal is an answer.
  const cf = cloudflareFor(ctx);
  try {
    await withRetry(io.clock, () => cf.setAlwaysUseHttps(zoneId));
    if (await withRetry(io.clock, () => cf.getAlwaysUseHttps(zoneId))) {
      router.alwaysUseHttps = "api";
      await persist(ctx);
      io.out.success(`"Always Use HTTPS" is on for ${router.host}'s zone.`);
      return;
    }
  } catch (e) {
    if (!permissionDenied(e)) throw e;
  }
  io.out.info(
    [
      `Turn on "Always Use HTTPS" for the zone of ${router.host} (setup's Cloudflare credential may not change zone settings):`,
      `${DASHBOARD.edgeCertificates} → Always Use HTTPS → On`,
    ].join("\n"),
  );
  for (;;) {
    await io.prompt.pause("Press Enter once it is on.");
    let on: boolean | null = null;
    try {
      on = await cf.getAlwaysUseHttps(zoneId);
    } catch (e) {
      if (!permissionDenied(e)) throw e;
    }
    if (on === false) {
      io.out.warn("Cloudflare still reports it off.");
      continue;
    }
    if (on === null && !(await io.prompt.confirm(`Is "Always Use HTTPS" on for ${router.host}?`, true))) continue;
    router.alwaysUseHttps = "owner";
    await persist(ctx);
    return;
  }
}

/** Waits until the hub answers at its address, as long as the person wants to. */
export async function waitForRouter(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  const client = routerFor(ctx);
  const url = routerUrl(ctx);
  const trouble: Trouble = {
    code: "router_unreachable",
    what: `${url} does not answer yet.`,
    why: "a new Cloudflare address can take a few minutes.",
    fix: "press Enter to wait on, or stop with Ctrl-C and run the same command again later.",
  };
  while (!(await answersInTime(ctx, client.health))) {
    await untilEnter(ctx, trouble, "run the same command again. It goes on from here.");
  }
  // A recovery has named the hub that it found.
  if (!ctx.opts.recover) io.out.success(`Your hub: ${url}`);
}

async function answersInTime({ io, session }: Ctx, health: () => Promise<boolean>): Promise<boolean> {
  // For 8 s one or another of Cloudflare's name servers did not know a new account's name, and on a fast line the upload ends sooner.
  const early = (session.addressMadeAt ?? 0) + DEFAULTS.setupNewAddressMs - io.clock.now();
  if (early <= 0 && (await health())) return true;
  const wait = io.out.wait("Waiting for your hub's address. A new one can take a few minutes.");
  const deadline = io.clock.now() + DEFAULTS.setupRouterHealthWaitMs;
  try {
    if (early > 0) {
      await io.clock.sleep(early);
      if (await health()) return true;
    }
    for (let n = 1; io.clock.now() < deadline; n++) {
      // The certificate of a new address comes after one to two minutes: with the backoff alone up to half a minute more was lost then.
      await io.clock.sleep(Math.min(backoffMs(n), DEFAULTS.setupRouterHealthAskMs));
      if (await health()) return true;
    }
    return false;
  } finally {
    wait.clear();
  }
}

/**
 * C2-16: once setup holds an admin token, `GET /v1/health` must report the version this package deployed (the release
 * build defines it in the bundle); a router still answering with another version past `setupRouterHealthWaitMs` stops setup.
 */
export async function checkRouterVersion(ctx: Ctx): Promise<void> {
  const { io, state, session, pkg } = ctx;
  const admin = session.adminToken;
  if (ctx.dryRun || admin === undefined || state.router?.deployedVersion !== pkg.version) return;
  const client = routerFor(ctx);
  const deadline = io.clock.now() + DEFAULTS.setupRouterHealthWaitMs;
  for (let n = 1; ; n++) {
    const version = await withRetry(io.clock, () => client.version(admin));
    if (version === pkg.version) return;
    if (io.clock.now() >= deadline) {
      throw new SetupError(
        "router_version_mismatch",
        `Your hub at ${routerUrl(ctx)} reports ${isVersion(version) ? `version ${version}` : "no version"}, but setup ${pkg.version} deployed it.`,
        "use a published release, or build router/ with `--define LUNAFOLD_ROUTER_VERSION:'\"<version>\"'` before `npm run package-assets`.",
      );
    }
    await io.clock.sleep(backoffMs(n));
  }
}
