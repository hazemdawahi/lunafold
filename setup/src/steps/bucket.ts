// The R2 bucket of a hub that has one: `lunafold-<rand6>` (config.md §7), never public (SEC-14), and in `s3` storage mode
// an R2 API token limited to object read and write on that bucket.
import { DASHBOARD } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { type Ctx, persist } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import { CF } from "../io/cloudflare-api.ts";
import type { CloudflareApi } from "../io/types.ts";
import { withRetry } from "../lib/retry.ts";
import { platformOf } from "../platform/index.ts";
import { ask, cloudflareFor, guarded } from "./cloudflare.ts";
import { PAGE_CLOSED } from "./common.ts";

export const isOff = (e: unknown): boolean => e instanceof ApiError && e.code === CF.r2NotEntitled;

/**
 * The first call to R2. An account that has never turned R2 on answers 10042: then its form opens once, and setup asks
 * again until R2 is on, for at most setupR2WaitMs. Enter opens the form again. `wanted`: only a hub that has a bucket, or
 * gets one because the person asked for it, may open it.
 */
async function onceR2IsOn<T>(ctx: Ctx, accountId: string, wanted: boolean, first: (cf: CloudflareApi) => Promise<T>): Promise<T> {
  const { io } = ctx;
  try {
    return await ask(ctx, first);
  } catch (e) {
    if (!wanted || !isOff(e)) throw e;
  }
  const page = DASHBOARD.r2Overview(accountId);
  const open = () => io.browser.open(page).catch(() => false);
  const opened = io.browser.here && (await open());
  io.out.info(
    opened
      ? "Cloudflare's form opens: R2 is free up to 10 GB, then Cloudflare bills it."
      : `Turn on R2 at ${page}, on any device: it is free up to 10 GB, then Cloudflare bills it.`,
  );
  const again = io.browser.here && io.prompt.interactive;
  const quiet = io.keys.listen((key) => {
    if (key !== "enter" || !again) return false;
    void open();
  });
  const until = io.clock.now() + DEFAULTS.setupR2WaitMs;
  const waiting = async (): Promise<T> => {
    for (;;) {
      await io.clock.sleep(DEFAULTS.setupR2PollMs);
      try {
        return await withRetry(io.clock, () => first(cloudflareFor(ctx)));
      } catch (e) {
        if (!isOff(e)) throw e;
      }
      if (io.clock.now() >= until) {
        throw new SetupError("r2_off", "R2 is still off.", "turn it on in that form, then run the same command again.");
      }
    }
  };
  try {
    const answer = await guarded(ctx, waiting, `Waiting for R2 to be on${again ? `. ${PAGE_CLOSED}` : ""}`);
    io.out.success("R2 is on.");
    return answer;
  } finally {
    quiet();
  }
}

/**
 * Finds the bucket `name`, or makes it for a hub that has no file in it yet. `made` has it from right before that call.
 * `kept`: the hub's files are in it, so an empty one never takes its place.
 */
async function findOrMake(ctx: Ctx, cf: CloudflareApi, accountId: string, name: string, kept: boolean): Promise<void> {
  // A dry run asks nobody, so it goes by the record.
  if ((await cf.getBucket(accountId, name)) !== null || (kept && ctx.dryRun)) return;
  if (kept) {
    throw new SetupError(
      "bucket_gone",
      `Your hub's storage is not in this Cloudflare account any more: ${name}`,
      `take Lunafold off ${platformOf(ctx.io).thisComputer}: \`npx lunafold uninstall\`. Then \`npx lunafold init --new\` makes a new hub.`,
      { why: "somebody deleted it, and your hub's files with it. Your folder here is as it was." },
    );
  }
  ctx.made?.add("storage");
  try {
    await cf.createBucket(accountId, name);
  } catch (e) {
    // An answer that is an error made nothing; without an answer nobody knows.
    if (e instanceof ApiError && !e.retryable) ctx.made?.delete("storage");
    throw e;
  }
}

/**
 * The hub's bucket is there and private. Its name is recorded before this runs. `kept`: the hub's files are in it. False:
 * R2 said no, nobody asked for it (not `wanted`), and there is no bucket.
 */
export async function bucket(ctx: Ctx, accountId: string, name: string, { wanted, kept }: { wanted: boolean; kept: boolean }): Promise<boolean> {
  const { io, state } = ctx;
  try {
    await onceR2IsOn(ctx, accountId, wanted, (cf) => findOrMake(ctx, cf, accountId, name, kept));
  } catch (e) {
    if (wanted || !(isOff(e) || (e instanceof ApiError && e.status === 403))) throw e;
    return false;
  }

  // Not public: no r2.dev URL, no custom domain.
  if ((await ask(ctx, (cf) => cf.getManagedDomain(accountId, name))).enabled) {
    await ask(ctx, (cf) => cf.setManagedDomain(accountId, name, false));
    io.out.success("Your hub's storage had a public address. It is off now.");
  }
  const domains = await ask(ctx, (cf) => cf.listBucketCustomDomains(accountId, name));
  if (domains.length > 0) {
    throw new SetupError(
      "bucket_public",
      `Your hub's storage is open to everyone at ${domains.join(", ")}.`,
      `take that address off it in Cloudflare (R2, ${name}, Settings), then run the same command again.`,
    );
  }
  state.bucket = { name, privateCheckedAt: io.clock.now() };
  await persist(ctx);
  return true;
}

const HEX = (n: number) => new RegExp(`^[0-9a-f]{${n}}$`);

export async function askS3Credentials(ctx: Ctx, bucketName: string): Promise<void> {
  const { io } = ctx;
  io.out.info(
    [
      "S3 storage mode: create an R2 API token for your hub.",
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
