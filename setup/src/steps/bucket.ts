// Step 2b: the R2 bucket `lunafold-<rand6>` (config.md §7), never public (SEC-14), and in `s3` storage mode an R2 API
// token limited to object read and write on that bucket.
import { DASHBOARD } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import { CF } from "../io/cloudflare-api.ts";
import { rand6 } from "../lib/names.ts";
import { withRetry } from "../lib/retry.ts";
import { cloudflareFor, need } from "./common.ts";

export async function bucket(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  if (ctx.opts.recover && state.bucket === undefined) {
    io.out.info("Recovery leaves the router's bucket binding as it is.");
    return;
  }
  const cf = cloudflareFor(ctx);
  const accountId = need(state.cloudflare, "Cloudflare account").accountId;
  const retry = <T>(fn: () => Promise<T>) => withRetry(io.clock, fn);

  if (state.bootstrap !== undefined) {
    // The router exists, so its Worker knows the bucket: it wins over the name this Mac recorded, which the next deploy
    // would bind again. Never create an empty one, and never guess. With another router's bucket this one would not find
    // its own files, and would clean up what it does not know.
    const worker = need(state.router, "router host").workerName;
    let bound = await retry(() => cf.workerBucket(accountId, worker));
    if (bound === null && state.bucket === undefined) {
      const names = (await retry(() => cf.listBuckets(accountId))).map((b) => b.name).filter((n) => n.startsWith("lunafold-"));
      if (names.length === 0) {
        throw new SetupError("bucket_not_found", "No lunafold-* bucket in this Cloudflare account.", "Check the account you signed in to.");
      }
      io.out.warn(
        `Cloudflare did not say which bucket the Worker "${worker}" uses. Look it up in the Worker's settings in the dashboard: the binding BUCKET, or the variable S3_BUCKET.`,
      );
      bound = await io.prompt.select(
        "Which bucket holds this deployment's files?",
        names.map((n) => ({ value: n, label: n })),
        names.length === 1 ? names[0] : undefined,
      );
    }
    if (bound !== null && bound !== state.bucket?.name) {
      state.bucket = { name: bound };
      await persist(ctx);
    }
  }

  let name = state.bucket?.name;
  if (name === undefined || (await retry(() => cf.getBucket(accountId, name as string))) === null) {
    name ??= `lunafold-${rand6(io.random.bytes)}`;
    // Recorded before the call: a retry after a crash finds the same bucket instead of making a second one.
    state.bucket = { name };
    await persist(ctx);
    for (;;) {
      try {
        const r = await retry(() => cf.createBucket(accountId, name as string));
        io.out.success(r === "created" ? `Created R2 bucket ${name}.` : `R2 bucket ${name} exists.`);
        break;
      } catch (e) {
        if (!(e instanceof ApiError && e.code === CF.r2NotEntitled)) throw e;
        io.out.warn(
          `R2 is not enabled on this Cloudflare account yet. Enable it in the dashboard (Storage & databases → R2 → Overview; the checkout may ask for a payment method): ${DASHBOARD.r2Overview}`,
        );
        await io.browser.open(DASHBOARD.r2Overview);
        await io.prompt.pause("Press Enter once R2 is enabled.");
      }
    }
  } else {
    io.out.info(`R2 bucket ${name}.`);
  }

  // Not public: no r2.dev URL, no custom domain.
  const managed = await retry(() => cf.getManagedDomain(accountId, name as string));
  if (managed.enabled) {
    await retry(() => cf.setManagedDomain(accountId, name as string, false));
    io.out.success(`Turned off the public r2.dev URL of ${name}.`);
  }
  const domains = await retry(() => cf.listBucketCustomDomains(accountId, name as string));
  if (domains.length > 0) {
    throw new SetupError(
      "bucket_public",
      `Bucket ${name} is public through ${domains.join(", ")}.`,
      "Remove the custom domain from the bucket (R2 → bucket → Settings), then re-run setup.",
    );
  }
  state.bucket = { name, privateCheckedAt: io.clock.now() };
  await persist(ctx);

  if (state.cloudflare?.storage === "s3" && state.router?.s3SecretsSetAt === undefined && ctx.session.s3 === undefined) {
    await askS3Credentials(ctx, name);
  }
}

const HEX = (n: number) => new RegExp(`^[0-9a-f]{${n}}$`);

async function askS3Credentials(ctx: Ctx, bucketName: string): Promise<void> {
  const { io } = ctx;
  io.out.info(
    [
      "S3 storage mode: create an R2 API token for the router.",
      `Dashboard → R2 → Manage API tokens → Create API token: permission "Object Read & Write", "Apply to specific buckets only" → ${bucketName}.`,
      `Guide: ${DASHBOARD.r2TokensGuide}`,
    ].join("\n"),
  );
  const accessKeyId = await io.prompt.secret("Access Key ID", {
    validate: (v) => (HEX(32).test(v) ? null : "32 hex characters"),
  });
  const secretAccessKey = await io.prompt.secret("Secret Access Key", {
    validate: (v) => (HEX(64).test(v) ? null : "64 hex characters"),
  });
  if (!(await io.prompt.confirm(`Is this token limited to object read and write on ${bucketName} only?`, false))) {
    throw new SetupError("r2_token_scope", "The R2 token must be limited to this one bucket (SEC-14).", "Create a scoped token and re-run.");
  }
  ctx.session.s3 = { accessKeyId, secretAccessKey };
}
