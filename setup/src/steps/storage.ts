// Where the hub keeps its files (config.md §4): the one place that finds out what is there, has it picked
// (lib/storage-choice.ts), and writes it down. A new hub takes R2 where the account has it on, else its own storage, and
// asks nothing. A hub that exists keeps its storage; `--storage r2` over its own storage adds a bucket.
import { type Ctx, persist } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import type { Look } from "../io/types.ts";
import { rand6 } from "../lib/names.ts";
import { chooseStorage, type StorageFacts, type StoragePick, type StorageRefusal } from "../lib/storage-choice.ts";
import { hasHub } from "../state.ts";
import { askS3Credentials, bucket, isOff } from "./bucket.ts";
import { ask } from "./cloudflare.ts";
import { need } from "./common.ts";

/** An error that stays is "unknown", also a refusal: a new hub needs no R2. Only a sign-in that ran out stops setup. */
async function r2Of(ctx: Ctx, accountId: string): Promise<StorageFacts["r2"]> {
  try {
    await ask(ctx, (cf) => cf.listBuckets(accountId));
    return "on";
  } catch (e) {
    if (isOff(e)) return "off";
    if (e instanceof ApiError && e.status !== 401) return "unknown";
    throw e;
  }
}

/** What the hub says to this computer (files-api.md §14.1). Null: no answer, or one that this version cannot read. */
async function hubSays(look: Look, bin: string): Promise<StorageFacts["hub"]> {
  const said = await look.hub(bin);
  // One that refuses this computer's key says nothing either.
  const its = said === null || typeof said === "string" ? undefined : said.storage;
  if (its === undefined || !["do", "r2", "s3"].includes(its.kind)) return null;
  // `own` stands only beside a bucket, also before the first file is in it.
  return { kind: its.kind, moving: its.own === true };
}

async function factsOf(ctx: Ctx): Promise<StorageFacts> {
  const { io, opts, paths, state } = ctx;
  const { accountId, storage, ownStorage } = need(state.cloudflare, "Cloudflare account");
  const { workerName } = need(state.router, "hub");
  const recorded = storage === undefined ? null : { storage, bucket: state.bucket?.name ?? null, own: ownStorage === true };
  const facts: StorageFacts = { exists: hasHub(state) || opts.recover, worker: null, hub: null, recorded, r2: "unknown" };
  if (opts.storage !== undefined) facts.asked = opts.storage;
  if (!facts.exists) {
    if (facts.asked === undefined) facts.r2 = await r2Of(ctx, accountId);
  } else if (ctx.dryRun) {
    // It asks nobody, so the record speaks for both.
    if (recorded !== null) {
      facts.worker = { kind: recorded.storage, bucket: recorded.bucket, own: recorded.own };
      facts.hub = { kind: recorded.storage, moving: false };
    }
  } else {
    facts.worker = await ask(ctx, (cf) => cf.workerStorage(accountId, workerName));
    // A bucket that Cloudflare names is the hub's. A recovery does not go by the hub: its code can be somebody else's.
    const named = facts.worker !== null && facts.worker.kind !== "do" && facts.worker.bucket !== null;
    if (!named && !opts.recover) facts.hub = await hubSays(io.look, paths.bin);
  }
  return facts;
}

const LOST = "with another one the hub would not find your files.";
const UNTOLD = "Your hub did not say where its files are now.";

/** Nothing was made or deployed. */
function refused({ opts, pkg, state }: Ctx, refuse: StorageRefusal, { asked, worker }: StorageFacts): SetupError {
  if (refuse === "no_way_back") {
    return new SetupError("storage_stays", "Your hub keeps its files in R2, and they cannot go back into the hub.", "leave --storage out.");
  }
  if (refuse === "other_bucket_kind") {
    return new SetupError("storage_stays", "Your hub reaches R2 in another way, and keeps it.", "leave --storage out.");
  }
  // After a rollback in the dashboard Cloudflare names no bucket, however often it is asked.
  if (refuse === "unknown_bucket" && worker?.kind === "do") {
    return new SetupError(
      "bucket_unknown",
      "Your hub's files are in R2, and the version of it that runs does not say where.",
      "in Cloudflare, open your hub's Deployments and put back its newest version with the binding BUCKET. Then run the same command again.",
      { why: LOST },
    );
  }
  if (refuse === "unknown_store" && asked !== undefined && asked !== "do") {
    const again = `\`npx lunafold init --storage ${asked}\``;
    const why = "setup adds storage only when it knows that.";
    if (opts.recover) return new SetupError("storage_unknown", UNTOLD, `leave --storage out. Once the hub is back, run ${again}`, { why });
    // A hub of this version tells every computer that is signed in to it.
    if (state.router?.deployedVersion === pkg.version) {
      return new SetupError("storage_unknown", "Your hub did not answer this computer.", "try again in a few minutes. Did another computer take the hub over? Then run it there.", { why });
    }
    return new SetupError("storage_unknown", UNTOLD, `run \`npx lunafold init\` first, then ${again}`, { why });
  }
  return new SetupError("bucket_unknown", "Cloudflare did not say which storage your hub uses.", "run the same command again.", { why: LOST });
}

/** The whole answer: the next run goes by it when nobody else tells. */
export function recordStorage({ state }: Ctx, { storage, ownStorage }: Pick<StoragePick, "storage" | "ownStorage">): void {
  const cloudflare = need(state.cloudflare, "Cloudflare account");
  cloudflare.storage = storage;
  if (ownStorage) cloudflare.ownStorage = true;
  else delete cloudflare.ownStorage;
}

/** Picks the storage of this run. After routerHost, which knows whether there is a hub, and before the deploy. */
export async function storage(ctx: Ctx): Promise<void> {
  await take(ctx, await factsOf(ctx));
}

async function take(ctx: Ctx, facts: StorageFacts): Promise<void> {
  const { io, opts, session, state } = ctx;
  const { accountId } = need(state.cloudflare, "Cloudflare account");
  const pick = chooseStorage(facts);
  if ("refuse" in pick) throw refused(ctx, pick.refuse, facts);

  if (pick.storage === "do") {
    // The name of a bucket that was to be added stays: `--storage r2` goes on with that one.
    if (facts.recorded?.storage !== "do") delete state.bucket;
    recordStorage(ctx, pick);
    session.storage = pick;
    return persist(ctx);
  }

  const name = pick.bucketName ?? `lunafold-${rand6(io.random.bytes)}`;
  session.storage = { ...pick, bucketName: name };
  // Recorded before any call: a run after a cut finds the same bucket instead of making a second one. A hub that gets a
  // bucket now keeps its own storage until the deploy has worked.
  if (state.bucket?.name !== name) state.bucket = { name };
  recordStorage(ctx, pick.bucket === "make" && pick.move ? { storage: "do", ownStorage: true } : pick);
  await persist(ctx);
  // R2 looked on and then said no: a new hub that nobody asked it for does without.
  const there = await bucket(ctx, accountId, name, { wanted: facts.exists || facts.asked !== undefined, kept: pick.bucket === "keep" });
  if (!there) return take(ctx, { ...facts, r2: "off" });

  const router = need(state.router, "hub");
  // A hub that runs with s3 has its keys: Cloudflare takes none without them.
  if (facts.worker?.kind === "s3" && !ctx.dryRun) router.s3SecretsSetAt ??= io.clock.now();
  if (pick.storage === "s3" && router.s3SecretsSetAt === undefined && session.s3 === undefined) await askS3Credentials(ctx, name);
}

/** The end of "Add storage", once in a run, also for one that finds it done already. The record says `do` until it is. */
export function sayMove({ dryRun, io, opts, session, state }: Ctx): void {
  const { storage, ownStorage } = state.cloudflare ?? {};
  if (dryRun || session.moveSaid || opts.storage === undefined || storage === "do" || !ownStorage) return;
  session.moveSaid = true;
  io.out.success("Storage is added. Your hub moves its files over by itself. You can go on working.");
}
