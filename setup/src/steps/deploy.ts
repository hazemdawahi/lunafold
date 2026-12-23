// Step 2d: deploy the prebuilt router bundle and web assets with a generated wrangler.json (config.md §4); secrets
// go through a JSON file in a fresh 0700 temp directory that is deleted in `finally` (SEC-25). Then "Always Use
// HTTPS" for a custom domain (SEC-23) and a health check.
import { join } from "node:path";
import { DASHBOARD } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { type Ctx, persist, routerUrl } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import { backoffMs, withRetry } from "../lib/retry.ts";
import { TEMP_PREFIXES, withSecretsFile, withTempDir } from "../lib/temp.ts";
import { newBootstrapToken } from "../lib/tokens.ts";
import { buildWranglerConfig, configSha256, WORKER_ASSETS_DIR, WORKER_MAIN, type WorkerMachine } from "../lib/wrangler-config.ts";
import { cloudflareFor, machineImage, need, routerFor, wranglerFor } from "./common.ts";

export const assetsDir = (ctx: Ctx): string => join(ctx.pkg.root, "assets", "router");

function workerMachine(ctx: Ctx): WorkerMachine {
  const provider = need(ctx.state.machine, "machine choice").provider;
  if (provider === "none") return { provider };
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

export function workerConfig(ctx: Ctx): Record<string, unknown> {
  const { state } = ctx;
  const cf = need(state.cloudflare, "Cloudflare account");
  const router = need(state.router, "router host");
  return buildWranglerConfig({
    workerName: router.workerName,
    accountId: cf.accountId,
    plan: cf.plan,
    host: router.host,
    customDomain: router.customDomain,
    storage: cf.storage,
    bucketName: need(state.bucket, "bucket").name,
    machine: workerMachine(ctx),
  });
}

/**
 * A recovery deploys too, also the version that is there, and stops here when it cannot: whoever took the router over may
 * have changed its code, and after the recovery every device trusts what the router names (auth.md §6). Its two secrets,
 * the bootstrap hash and the Fly token, follow in recoverDeployment.
 */
export async function deployRouter(ctx: Ctx): Promise<void> {
  const { io, state, session, pkg } = ctx;
  const { recover } = ctx.opts;
  const router = need(state.router, "router host");
  const accountId = need(state.cloudflare, "Cloudflare account").accountId;
  const config = workerConfig(ctx);
  const sha = configSha256(config);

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
  const upToDate = !recover && router.deployedVersion === pkg.version && router.deployedConfigSha256 === sha;
  if (upToDate && Object.keys(secrets).length === 0) {
    io.out.info(`Router ${pkg.version} is deployed at https://${router.host}.`);
    return;
  }

  const src = assetsDir(ctx);
  const mainSrc = join(src, WORKER_MAIN);
  const webSrc = join(src, WORKER_ASSETS_DIR);
  if (!ctx.dryRun && ((await io.fs.stat(mainSrc))?.isFile !== true || (await io.fs.stat(join(webSrc, "index.html")))?.isFile !== true)) {
    throw new SetupError(
      "assets_missing",
      "This copy of the package has no router bundle or web assets.",
      "Published packages include them; in a checkout run `npm run package-assets` after building router/ and router/web/.",
    );
  }
  const exists = router.deployedAt !== undefined || (await withRetry(io.clock, () => cloudflareFor(ctx).workerExists(accountId, router.workerName)));
  const wrangler = wranglerFor(ctx);

  const result = await withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.deploy, async (dir) => {
    const mainBytes = need(ctx.dryRun ? new Uint8Array() : await io.fs.readBytes(mainSrc), "worker bundle");
    await io.fs.writeFileAtomic(join(dir, WORKER_MAIN), mainBytes, 0o600);
    await io.fs.copyDir(webSrc, join(dir, WORKER_ASSETS_DIR));
    const configPath = join(dir, "wrangler.json");
    await io.fs.writeFileAtomic(configPath, `${JSON.stringify(config, null, 2)}\n`, 0o600);
    const deploy = (secretsFile: string | null) =>
      wrangler.deploy({ dir, configPath, secretsFile, upgrade: exists, accountId });
    io.out.info(`Deploying the router to Cloudflare (${exists ? "update" : "first deploy"})...`);
    return Object.keys(secrets).length > 0
      ? withSecretsFile(io.fs, io.sys.tmpdir, secrets, (file) => deploy(file))
      : deploy(null);
  });

  const now = io.clock.now();
  router.deployedVersion = pkg.version;
  router.deployedConfigSha256 = sha;
  router.deployedAt = now;
  if (flyToken !== undefined) {
    router.flyTokenSetAt = now;
    need(state.fly, "Fly state").deployTokenExpiresAt = flyToken.expiresAt;
    delete session.flyDeployToken;
  }
  if (session.s3 !== undefined) {
    router.s3SecretsSetAt = now;
    delete session.s3;
  }
  await persist(ctx);
  const dev = result.targets.find((t) => t.endsWith(".workers.dev"));
  if (!router.customDomain && dev !== undefined && dev.replace(/^https:\/\//, "") !== router.host) {
    throw new SetupError(
      "host_mismatch",
      `wrangler deployed to ${dev}, but setup configured https://${router.host}.`,
      "Check the workers.dev subdomain in the Cloudflare dashboard, then re-run setup.",
    );
  }
  io.out.success(`Router ${pkg.version} deployed at https://${router.host}.`);
}

const permissionDenied = (e: unknown) => e instanceof ApiError && (e.status === 401 || e.status === 403 || e.code === "10000");

/** SEC-23: "Always Use HTTPS" on the custom domain's zone, by API when the credential may, else by the owner. */
export async function alwaysUseHttps(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const router = need(state.router, "router host");
  if (!router.customDomain || router.alwaysUseHttps !== undefined) return;
  const zoneId = need(router.zoneId, "zone id");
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

export async function waitForRouter(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  const client = routerFor(ctx);
  const deadline = io.clock.now() + DEFAULTS.setupRouterHealthWaitMs;
  for (let n = 1; !(await client.health()); n++) {
    if (n === 2) io.out.info(`Waiting for ${routerUrl(ctx)} to answer (new hosts can take a few minutes)...`);
    if (io.clock.now() >= deadline) {
      throw new SetupError(
        "router_unreachable",
        `${routerUrl(ctx)}/v1/health did not answer within ${DEFAULTS.setupRouterHealthWaitMs / 60000} minutes.`,
        "Check the Worker in the Cloudflare dashboard, then re-run setup.",
      );
    }
    await io.clock.sleep(backoffMs(n));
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
        `The router at ${routerUrl(ctx)} reports version ${version ?? "(none)"}, but setup ${pkg.version} deployed it.`,
        "The package's router bundle carries another version: use a published release, or build router/ with `--define LUNAFOLD_ROUTER_VERSION:'\"<version>\"'` before `npm run package-assets`.",
      );
    }
    await io.clock.sleep(backoffMs(n));
  }
}
