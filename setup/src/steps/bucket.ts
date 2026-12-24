// The hub's storage: the R2 bucket `lunafold-<rand6>` (config.md §7), never public (SEC-14), and in `s3` storage mode an R2
// API token limited to object read and write on that bucket.
import { DASHBOARD } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { type Ctx, persist } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import { CF } from "../io/cloudflare-api.ts";
import type { CloudflareApi } from "../io/types.ts";
import { rand6 } from "../lib/names.ts";
import { withRetry } from "../lib/retry.ts";
import { platformOf } from "../platform/index.ts";
import { hasHub } from "../state.ts";
import { ask, cloudflareFor, guarded } from "./cloudflare.ts";
import { need } from "./common.ts";

const isOff = (e: unknown): boolean => e instanceof ApiError && e.code === CF.r2NotEntitled;

/**
 * The first call to R2. An account that has never turned R2 on answers 10042: then its page opens once, and setup asks
 * again until R2 is on, for at most setupR2WaitMs. Enter opens the page again.
 */
async function onceR2IsOn<T>(ctx: Ctx, accountId: string, first: (cf: CloudflareApi) => Promise<T>): Promise<T> {
  const { io } = ctx;
  try {
    return await ask(ctx, first);
  } catch (e) {
    if (!isOff(e)) throw e;
  }
  const page = DASHBOARD.r2Overview(accountId);
  const open = () => io.browser.open(page).catch(() => false);
  io.out.warn("Storage (R2) is not turned on in this Cloudflare account yet.");
  io.out.info("Why: Cloudflare has every account turn it on once. It is free up to 10 GB, and its form may ask for a card.");
  const opened = io.browser.here && (await open());
  io.out.info(
    opened
      ? "Fix: turn it on in the page that just opened. Setup goes on by itself."
      : `Fix: turn it on at ${page}, on any device. Setup goes on by itself.`,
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
        throw new SetupError("r2_off", "Storage is still off.", "turn it on in that page, then run the same command again.");
      }
    }
  };
  try {
    const answer = await guarded(ctx, waiting, `Waiting for storage to be on${again ? ". Page closed? Press Enter" : ""}`);
    io.out.success("Storage is on.");
    return answer;
  } finally {
    quiet();
  }
}

/** Finds the bucket `name`, or makes it for a hub that is still to come. `made` has it from right before that call. */
async function findOrMake(ctx: Ctx, cf: CloudflareApi, accountId: string, name: string, exists: boolean): Promise<void> {
  // A dry run asks nobody, so it goes by the record.
  if ((await cf.getBucket(accountId, name)) !== null || (exists && ctx.dryRun)) return;
  if (exists) {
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

/** Where the hub keeps its files: the one place that picks it. Runs before an address name or a hub is made. */
export async function storage(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const accountId = need(state.cloudflare, "Cloudflare account").accountId;

  const exists = hasHub(state) || ctx.opts.recover;
  if (exists) {
    // The hub exists, and a recovery uploads it again too, so it knows its storage: that wins over the name this computer
    // recorded, which the next upload would bind again. Never make an empty one, and never guess: with another hub's
    // storage this one would not find its own files, and would clean up what it does not know.
    const { workerName } = need(state.router, "hub");
    const bound = await ask(ctx, (cf) => cf.workerBucket(accountId, workerName));
    if (bound === null && state.bucket === undefined) {
      throw new SetupError("bucket_unknown", "Cloudflare did not say which storage your hub uses.", "run the same command again.", {
        why: "with another one the hub would not find your files.",
      });
    }
    if (bound !== null && bound !== state.bucket?.name) state.bucket = { name: bound };
  }

  // Recorded before the call: a run after a crash finds the same bucket instead of making a second one.
  const { name } = (state.bucket ??= { name: `lunafold-${rand6(io.random.bytes)}` });
  await persist(ctx);
  await onceR2IsOn(ctx, accountId, (cf) => findOrMake(ctx, cf, accountId, name, exists));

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

  if (state.cloudflare?.storage === "s3" && state.router?.s3SecretsSetAt === undefined && ctx.session.s3 === undefined) {
    await askS3Credentials(ctx, name);
  }
}

const HEX = (n: number) => new RegExp(`^[0-9a-f]{${n}}$`);

async function askS3Credentials(ctx: Ctx, bucketName: string): Promise<void> {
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
