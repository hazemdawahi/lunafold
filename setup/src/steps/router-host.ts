// The hub in the account (config.md §7; D-637): which Workers are hubs, what setup does when it meets one, the names of a
// new hub, and its address: `<worker>.<subdomain>.workers.dev`, or a custom domain (D-47).
import { HAS } from "../commands.ts";
import { DASHBOARD, DEFAULT_WORKER_NAME } from "../constants.ts";
import { DEFAULTS, type Plan } from "../contract.ts";
import { awakeOn, type Ctx, persist, routerUrl } from "../context.ts";
import { ApiError, SetupError } from "../errors.ts";
import { bucketOf, CF } from "../io/cloudflare-api.ts";
import type { AccountWorker, CloudflareAccount, Io, WorkerSettings } from "../io/types.ts";
import { rand4, rand6 } from "../lib/names.ts";
import { withRetry } from "../lib/retry.ts";
import { platformOf } from "../platform/index.ts";
import { begunHere, hasHub, type SetupState, uploadEnded } from "../state.ts";
import { oneLine } from "../ui/look.ts";
import { ask, cloudflareFor, guarded } from "./cloudflare.ts";
import { machineName, need } from "./common.ts";

// ---- a hub that somebody made ---------------------------------------------------------------------------------------

export interface Hub extends AccountWorker {
  account: CloudflareAccount;
  settings: WorkerSettings;
  /** Its address, `https://...`. */
  origin: string;
}

/** What a look found: the hubs, and the names of the Workers of which Cloudflare says nothing. */
export interface Seen {
  hubs: Hub[];
  silent: string[];
  /**
   * Names of Lunafold's with nothing in them that this computer did not begin: another one may be uploading its hub there.
   * `leftMs`: after that such an upload was cut.
   */
  filling: { name: string; leftMs: number }[];
  /** Every Worker that was looked at and has something in it. */
  names: Set<string>;
}

/** A name that setup gave: `lunafold`, and `lunafold-<rand6>`. */
export const OUR_NAME = new RegExp(`^${DEFAULT_WORKER_NAME}(-[a-z0-9]{6})?$`);

/** For how long a Worker with nothing in it can still be an upload that runs; 0: that one was cut, or its age is not known. */
const uploadLeftMs = ({ io }: Ctx, { createdAt }: AccountWorker): number =>
  createdAt === null ? 0 : Math.max(0, Math.min(createdAt + DEFAULTS.setupUploadMs - io.clock.now(), DEFAULTS.setupUploadMs));

/** The address in a hub's settings. A Worker with none, or with something else there, is no hub. */
const ADDRESS = /^https:\/\/[a-z\d](?:[a-z\d.-]*[a-z\d])?$/i;

/**
 * The hubs of the account that setup took, whatever their names. Where that account was a guess, the others that this
 * sign-in opens are looked at too: `--recover` and `join` read all their Workers, `init` those with a name that setup gives.
 * `known`: those that an earlier look of this run has read.
 */
export async function lookForHubs(ctx: Ctx, known: ReadonlySet<string> = new Set()): Promise<Seen> {
  const { io, opts, session, state } = ctx;
  const cf = cloudflareFor(ctx);
  const seen: Seen = { hubs: [], silent: [], filling: [], names: new Set(known) };
  const look = async (account: CloudflareAccount, all: boolean): Promise<void> => {
    const there = await withRetry(io.clock, () => cf.listWorkers(account.id));
    const workers = there.filter((w) => (all || OUR_NAME.test(w.name)) && !known.has(w.name));
    const atOnce = DEFAULTS.setupWorkersAtOnce;
    for (let i = 0; i < workers.length; i += atOnce) {
      const some = workers.slice(i, i + atOnce);
      const settings = await Promise.all(some.map((w) => withRetry(io.clock, () => cf.workerSettings(account.id, w.name))));
      for (const [n, w] of some.entries()) {
        const its = settings[n] ?? null;
        const origin = its?.vars.LUNAFOLD_ORIGIN ?? "";
        if (its !== null || (await withRetry(io.clock, () => cf.workerExists(account.id, w.name)))) {
          seen.names.add(w.name);
          if (its === null) seen.silent.push(w.name);
          else if (ADDRESS.test(origin)) seen.hubs.push({ ...w, account, settings: its, origin });
          continue;
        }
        // An upload makes the name first. One with nothing in it was cut, or another computer fills it right now.
        const leftMs = uploadLeftMs(ctx, w);
        if (leftMs > 0 && OUR_NAME.test(w.name) && !begunHere(state, account.id, w.name)) seen.filling.push({ name: w.name, leftMs });
      }
    }
  };
  const { accountId, accountName } = need(state.cloudflare, "Cloudflare account");
  await look({ id: accountId, name: accountName }, true);
  for (const other of session.cloudflareGuess?.others ?? []) {
    try {
      await look(other, opts.recover || opts.command === "join");
    } catch (e) {
      // Nobody who may not look into an account has a hub there. A login that ran out is another matter.
      if (!(e instanceof ApiError) || e.retryable || e.status === 401) throw e;
    }
  }
  return seen;
}

const DAY = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric" });
const DAY_OF_YEAR = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", year: "numeric" });
/** "Dec 12"; with its year when that is another one. */
export const day = (at: number, now: number): string =>
  (new Date(at).getFullYear() === new Date(now).getFullYear() ? DAY : DAY_OF_YEAR).format(at);

/** What a hub is called and who made it: whoever may write the account's Workers writes these texts. */
export const told = (hub: Hub, name: "LUNAFOLD_WORKSPACE" | "LUNAFOLD_MADE_ON"): string => oneLine(hub.settings.vars[name] ?? "");

/** A hub from before the two variables is called by its address. */
export const nameOf = (hub: Hub): string => told(hub, "LUNAFOLD_WORKSPACE") || hub.origin;

/** "dev, made on MacBook-Pro on Dec 12"; with its account where the sign-in opens several. */
export function described({ io, session }: Ctx, hub: Hub): string {
  const madeOn = told(hub, "LUNAFOLD_MADE_ON");
  const made = `${madeOn ? ` on ${madeOn}` : ""}${hub.createdAt === null ? "" : ` on ${day(hub.createdAt, io.clock.now())}`}`;
  const where = session.cloudflareGuess === undefined ? "" : `, in ${hub.account.name}`;
  return `${nameOf(hub)}${made === "" ? "" : `, made${made}`}${where}`;
}

/** The word after `join`: the name, or the address where a shell would read more than a name in it. */
export function joinWord(hub: Hub): string {
  const name = told(hub, "LUNAFOLD_WORKSPACE");
  if (name === "" || /^-|["$\\!]/.test(name)) return hub.origin.replace(/^https:\/\//, "");
  return /^[\w.-]+$/.test(name) ? name : `"${name}"`;
}

/** One from before the lists of machines: it has no version in its settings (D-1657). Nobody joins it or takes it back. */
export const isOlder = ({ settings }: Pick<Hub, "settings">): boolean => !settings.vars.LUNAFOLD_HUB_VERSION;

/** The same for the hub of this computer's record: with a list in the record it is one of today (D-1768). */
export const isOlderHere = ({ state }: Pick<Ctx, "state">, settings: WorkerSettings): boolean =>
  state.done.trust === undefined && settings.vars.LUNAFOLD_ORIGIN !== undefined && isOlder({ settings });

/**
 * Said before anything is written there, so the old hub and its computers go on as they are (contracts/trust.md §20). `today`:
 * the one beside it that this computer can join. Two new hubs never meet, so a second one is named only where none can be there.
 */
export const olderHub = (ctx: Ctx, hub: Hub, today?: Hub): SetupError =>
  new SetupError(
    "older_hub",
    `Your Cloudflare account has a hub from an older Lunafold, which this version cannot use: ${described(ctx, hub)}.`,
    `${today === undefined ? "make a new one beside it: `npx lunafold init --new`" : `add this computer to ${nameOf(today)}: \`npx lunafold join ${joinWord(today)}\``}\nThe old hub and its computers stay as they are.`,
  );

/** The same on a computer of that hub, where Lunafold still runs with it. */
export const olderHere = (): SetupError =>
  new SetupError(
    "older_workspace",
    "The hub in your Cloudflare account is from an older Lunafold and cannot be taken over. Your files stay where they are.",
    "set up a new one: `npx lunafold uninstall` on each computer, then `npx lunafold init --new` on the first one and `npx lunafold` on the others. The old hub keeps older versions and deleted files for 30 days, as before, until you delete it.",
    { changedNothing: true },
  );

/** The account has one hub already: this computer joins it in the same run (steps/start.ts). */
export class HubThere extends Error {
  /** undefined: the one of this computer's record. */
  readonly hub: Hub | undefined;
  constructor(hub?: Hub) {
    super("the account has a hub");
    this.hub = hub;
  }
}

/** The person said something about a hub that is still to be made. */
const forNewHub = ({ opts }: Ctx): boolean =>
  [opts.workerName, opts.subdomain, opts.domain, opts.storage, opts.plan, opts.spaceName, opts.keepHere].some((it) => it !== undefined);

/** A stop: setup neither takes a hub over nor makes a second one by itself. */
function hubsThere(ctx: Ctx, hubs: [Hub, ...Hub[]]): SetupError {
  const first = hubs.find((h) => !isOlder(h)) ?? hubs[0];
  const one = hubs.length === 1;
  const guessed = ctx.session.cloudflareGuess !== undefined;
  const list = hubs.map((h) => `${described(ctx, h)}${isOlder(h) ? " (from an older Lunafold)" : ""}`);
  const all = one ? list[0] : `${list.slice(0, -1).join(", ")}, and ${list.at(-1)}`;
  const back = `\`npx lunafold --recover${one && guessed ? ` --account-id ${first.account.id}` : ""}\``;
  const again = `Neither another computer in it nor your recovery code? ${back} takes ${one ? "the" : "its"} hub back. Your .env values are lost then, and every other device has to be connected again.`;
  return new SetupError(
    "hub_exists",
    `${guessed ? "Your Cloudflare accounts have" : "This Cloudflare account has"} ${one ? "a hub" : `${hubs.length} hubs`} already: ${all}.`,
    HAS.join
      ? `add this computer to ${one ? "it" : "one"}: \`npx lunafold join ${joinWord(first)}\`\n${again}\nA second, separate hub: \`npx lunafold init --new\``
      : `set up a second, separate hub: \`npx lunafold init --new\`\n${again}`,
  );
}

const nobodySays = (name: string): SetupError =>
  new SetupError(
    "hub_unknown",
    `Cloudflare did not say what ${name} in your account is.`,
    "run the same command again. Only if you know that it is no hub of yours: `npx lunafold init --new`",
    { why: "it may be a hub, and setup never makes a second one by itself." },
  );

export function beingFilled({ name, leftMs }: Seen["filling"][number]): SetupError {
  const minutes = Math.max(1, Math.ceil(leftMs / 60_000));
  return new SetupError(
    "hub_filling",
    "Another computer may be making a hub in this account right now.",
    `wait ${minutes === 1 ? "1 minute" : `${minutes} minutes`}, then run the same command again.`,
    { why: `${name} is there with nothing in it yet.` },
  );
}

/** Setup makes no hub beside one that is there, or that may be there. An older one is said last: its way on is a new hub. */
export function noOtherHub(ctx: Ctx, { hubs, silent, filling }: Seen): void {
  const [hub, ...more] = hubs;
  if (hub !== undefined && !hubs.every(isOlder)) throw hubsThere(ctx, [hub, ...more]);
  const maybe = silent.find((name) => OUR_NAME.test(name));
  if (maybe !== undefined) throw nobodySays(maybe);
  const [first] = filling;
  if (first !== undefined) throw beingFilled(first);
  if (hub !== undefined) throw olderHub(ctx, hub);
}

/** `drawn`: setup drew the name, and it was free then. The next run goes on with an upload of its own that ended late, or draws again. */
export const nameTaken = (name: string, drawn = false): SetupError =>
  new SetupError(
    "worker_name_taken",
    `Your Cloudflare account has something else named ${name}.`,
    drawn ? "run the same command again. It goes on from here." : "choose another name, or leave --worker-name out.",
    { why: "setup never touches what it did not make." },
  );

/**
 * Why a new hub cannot have this name; null: it can. Nobody else draws the same one, but somebody can have typed it too: then
 * setup fills only what this computer began, and neither the upload of another one nor an empty Worker of the person's own.
 */
export async function nameRefused(ctx: Ctx, accountId: string, name: string, typed: boolean): Promise<SetupError | null> {
  if (await ask(ctx, (cf) => cf.workerExists(accountId, name))) return nameTaken(name, !typed);
  if (!typed || begunHere(ctx.state, accountId, name)) return null;
  const there = (await ask(ctx, (cf) => cf.listWorkers(accountId))).find((w) => w.name === name);
  if (there === undefined) return null;
  const leftMs = uploadLeftMs(ctx, there);
  return leftMs > 0 ? beingFilled({ name, leftMs }) : nameTaken(name);
}

/**
 * The hub that `--recover` takes back: the one that was named, else the only one. In an account that was a guess that is
 * not enough: a hub in it can be somebody else's, and a recovery signs every device of it out.
 */
function hubToRecover(ctx: Ctx, seen: Seen): Hub {
  const { opts, session, state } = ctx;
  const guess = session.cloudflareGuess;
  const { accountId, accountName } = need(state.cloudflare, "Cloudflare account");
  const account = guess === undefined ? accountName : "your Cloudflare accounts";
  // A recovery that was cut goes on with the hub that it had found.
  const named = opts.workerName ?? (state.router?.recovering ? state.router.workerName : undefined);
  const fits = named === undefined ? seen.hubs : seen.hubs.filter((h) => h.name === named);
  const hubs = fits.filter((h) => !isOlder(h));
  const [hub] = hubs;
  if (hub === undefined) {
    const maybe = seen.silent.find((name) => (named === undefined ? OUR_NAME.test(name) : name === named));
    if (maybe !== undefined) throw nobodySays(maybe);
    const [filling] = seen.filling;
    if (fits[0] !== undefined && filling !== undefined) throw beingFilled(filling);
    if (fits[0] !== undefined) throw olderHub(ctx, fits[0], seen.hubs.find((h) => !isOlder(h)));
    if (named === undefined) throw new SetupError("hub_not_found", `There is no hub in ${account}.`, "make one: `npx lunafold init`");
    throw new SetupError("hub_not_found", `There is no hub named ${named} in ${account}.`, "leave --worker-name out: setup then looks for it.");
  }
  const one = hubs.length === 1;
  if (guess !== undefined && !(one && guess.own && hub.account.id === accountId)) {
    const lines = hubs.map((h) => {
      const which = hubs.filter((other) => other.account.id === h.account.id).length > 1 ? ` --worker-name ${h.name}` : "";
      return `${described(ctx, h)}:\n\`npx lunafold --recover --account-id ${h.account.id}${which}\``;
    });
    throw new SetupError(
      "hub_ambiguous",
      `Setup found ${one ? "a hub" : `${hubs.length} hubs`} in your Cloudflare accounts, and cannot tell if ${one ? "it is" : "one is"} yours.`,
      [one ? "if it is, take it back." : "take back the one that is.", ...lines].join("\n"),
    );
  }
  if (!one) {
    const list = hubs.map((h) => `${nameOf(h)} (${h.name})`);
    throw new SetupError(
      "hub_ambiguous",
      `${account} has ${hubs.length} hubs: ${list.slice(0, -1).join(", ")} and ${list.at(-1)}.`,
      `say which one: \`npx lunafold --recover --worker-name ${hub.name}\``,
    );
  }
  return hub;
}

// What a Worker says of its hub, for a computer that did not make it.

export const planOf = ({ settings }: Hub): Plan => (settings.vars.LUNAFOLD_PLAN === "paid" ? "paid" : "free");

/** Its name and address stay, and the keys of its storage where it has some. */
export function routerOf({ clock }: Pick<Io, "clock">, { name, origin, settings }: Hub): NonNullable<SetupState["router"]> {
  const host = origin.replace(/^https:\/\//, "");
  return {
    workerName: name,
    host,
    customDomain: !host.endsWith(".workers.dev"),
    ...(settings.bindings.some((b) => b.name === "S3_SECRET_ACCESS_KEY") ? { s3SecretsSetAt: clock.now() } : {}),
  };
}

/** The server that its variables name. */
export function machineOf({ settings: { vars } }: Hub): Required<Pick<SetupState, "machine">> & Pick<SetupState, "fly"> {
  const provider = vars.LUNAFOLD_MACHINE_PROVIDER;
  if (provider !== "fly" && provider !== "own") return { machine: { provider: "none", name: "" } };
  const machine = { provider, name: machineName(provider) } as const;
  if (provider === "own") return { machine };
  const { FLY_APP_NAME: app, FLY_MACHINE_ID: machineId, FLY_REGION: region = "" } = vars;
  return { machine, fly: { plan: vars.FLY_PLAN === "paid" ? "paid" : "free", orgSlug: "", region, ...(app && machineId ? { app, machineId } : {}) } };
}

/** What the record knows of the hub from before, and of all that hung on it. The folder and this computer's name stay. */
export function forgetHub({ state }: Pick<Ctx, "state">): void {
  for (const part of ["bucket", "router", "machine", "fly", "own", "credential", "bootstrap", "joined", "taken"] as const) {
    delete state[part];
  }
  state.done = {};
}

/**
 * The hub of the record is there, and it is that one: when it was deleted, somebody else's can have its name by now. `older`: the
 * record is from before the lists of machines, and so is the hub.
 */
async function stillThere(ctx: Ctx): Promise<boolean | "older"> {
  const { bucket, cloudflare, router } = ctx.state;
  const { accountId } = need(cloudflare, "Cloudflare account");
  const { workerName } = need(router, "hub");
  const its = await ask(ctx, (cf) => cf.workerSettings(accountId, workerName));
  if (its === null) return ask(ctx, (cf) => cf.workerExists(accountId, workerName));
  if (isOlderHere(ctx, its)) return "older";
  const bound = bucketOf(its);
  // Nobody else draws the name of its bucket, nor its own one, unless `--worker-name` gave it.
  if (bound !== null && bound === bucket?.name) return true;
  if (router?.chosen === undefined && (bound === null || bucket === undefined || cloudflare?.storage === "do")) return true;
  // The person can have given it another storage by hand (D-353), or from another computer. Then it still knows this one.
  const known = await ctx.io.look.hub(ctx.paths.bin);
  return known !== null && typeof known !== "string";
}

/**
 * Before the program is installed and any page opens: `--new`, or `--recover` of another hub, where this computer has a
 * hub. A run of `--new` that was cut goes on with the hub it made; after `uninstall`, which takes the program away, the old
 * one is forgotten.
 */
export async function hubOfThisComputer(ctx: Ctx): Promise<void> {
  const { io, opts, paths, state } = ctx;
  if (!hasHub(state)) return;
  const another = opts.newHub || (opts.recover && opts.workerName !== undefined && opts.workerName !== state.router?.workerName);
  if (!another) return;
  if ((await io.fs.stat(paths.bin)) === null) {
    forgetHub(ctx);
    delete state.cloudflare;
    return;
  }
  if (opts.newHub && state.done.trust === undefined && state.joined === undefined) return;
  const here = platformOf(io).thisComputer;
  throw new SetupError("hub_here", `T${here.slice(1)} has a hub already: ${routerUrl(ctx)}`, `take it off ${here} first: \`npx lunafold uninstall\``);
}

/** Looks at the account before anything is made in it: a hub that this computer's record does not know is a stop. */
export async function hubInAccount(ctx: Ctx): Promise<void> {
  const { io, opts, session, state } = ctx;
  if (hasHub(state)) {
    const there = ctx.dryRun || (await stillThere(ctx));
    if (there === true) return persist(ctx);
    const here = platformOf(io).thisComputer;
    if (state.done.launchd !== undefined) {
      if (there === "older") throw olderHere();
      delete need(state.router, "hub").deployedAt;
      await persist(ctx);
      throw new SetupError(
        "hub_gone",
        `Your hub is not in this Cloudflare account any more: ${routerUrl(ctx)}`,
        `take it off ${here}: \`npx lunafold uninstall\`. Then \`npx lunafold init\` makes a new one.`,
      );
    }
    // After an uninstall, or a run that was cut before its end, nothing here hangs on it.
    const { bucket } = state;
    forgetHub(ctx);
    // An older one stays as it is, and the look below says what comes of it: a stop there changes nothing on this disk either.
    if (there !== "older") {
      await persist(ctx);
      const left = bucket?.privateCheckedAt === undefined ? "" : ` Its storage may still be there: ${bucket.name}`;
      io.out.info(`The hub that ${here} had is not in this Cloudflare account any more.${left}`);
    }
  }
  if (ctx.dryRun && opts.recover) {
    throw new SetupError("dry_run_recover", "A dry run does not look into your Cloudflare account, so it finds no hub to take back.", "leave --dry-run out.");
  }
  const cloudflare = need(state.cloudflare, "Cloudflare account");
  const { accountId } = cloudflare;
  const record = state.router;
  if (record !== undefined && record.recovering === undefined && !opts.recover) {
    const its = await ask(ctx, (cf) => cf.workerSettings(accountId, record.workerName));
    // Its name and address may have been chosen, by somebody else too. The name of its bucket was drawn, and without a
    // bucket its own name was, unless `--worker-name` gave it.
    const drawn = its?.vars.LUNAFOLD_STORAGE === "do" ? record.chosen === undefined : its !== null && bucketOf(its) === state.bucket?.name;
    if (its !== null && isOlderHere(ctx, its)) forgetHub(ctx);
    else if (its?.vars.LUNAFOLD_ORIGIN === `https://${record.host}` && drawn) {
      // A run that was cut has uploaded it: this is the answer that it did not get.
      record.deployedAt = io.clock.now();
      uploadEnded(state, accountId, record.workerName);
      return persist(ctx);
    }
  }
  if (record?.recovering && !opts.recover) {
    delete state.router;
    delete state.bucket;
  }

  if (!opts.newHub) {
    const seen = await guarded(ctx, () => lookForHubs(ctx), `Looking at your account${session.cloudflareGuess === undefined ? "" : "s"}`);
    if (opts.recover) {
      const hub = hubToRecover(ctx, seen);
      // Its name, address, storage and plan stay (the storage comes with steps/storage.ts).
      state.router = { ...routerOf(io, hub), recovering: true };
      uploadEnded(state, hub.account.id, hub.name);
      // Its server, on a computer that knows nothing of it.
      const { machine } = machineOf(hub);
      if (state.machine === undefined && machine.provider !== "none") state.machine = machine;
      // A recovery that was cut has written down what it found. Any other record can be about another hub.
      if (!record?.recovering || record.workerName !== hub.name) {
        delete state.bucket;
        delete cloudflare.storage;
        delete cloudflare.ownStorage;
      }
      cloudflare.plan = opts.plan ?? planOf(hub);
      await persist(ctx);
      io.out.success(`Found your hub: ${described(ctx, hub)}.`);
      return;
    }
    const [only, ...others] = seen.hubs.filter((h) => !isOlder(h));
    if (only !== undefined && others.length === 0 && !forNewHub(ctx) && !ctx.dryRun) throw new HubThere(only);
    noOtherHub(ctx, seen);
    session.workersKnown = seen.names;
  }
  // Said now, before setup makes anything.
  const no = opts.workerName === undefined ? null : await nameRefused(ctx, accountId, opts.workerName, true);
  if (no !== null) throw no;
}

/** Which of two came first; null: Cloudflare does not say when they were made. */
const before = (a: AccountWorker, b: AccountWorker): boolean | null =>
  a.createdAt === null || b.createdAt === null ? null : a.createdAt === b.createdAt ? a.name < b.name : a.createdAt < b.createdAt;

/**
 * Two computers that begin within some seconds each find an empty account and upload a hub. So a run that has just made one looks
 * once more, before anything is in it: the hub that was made first stays, and the run of the other one takes its own away, which
 * nobody has begun with, and joins the first. Where that is not sure nothing is taken away, and both are named.
 */
export async function onlyHub(ctx: Ctx): Promise<void> {
  const { io, opts, session, state } = ctx;
  if (ctx.dryRun || opts.newHub) return;
  const { accountId } = need(state.cloudflare, "Cloudflare account");
  const { chosen, workerName } = need(state.router, "hub");
  const twice = async (other?: Hub): Promise<SetupError> => {
    // The record forgets it, so that this computer can join the other one, and uninstall still knows its name.
    state.begun = [...(state.begun ?? []), { name: workerName, accountId, ...(chosen ? { typed: true } : {}) }];
    forgetHub(ctx);
    await persist(ctx);
    const join = other === undefined ? "npx lunafold join <address>" : `npx lunafold join ${other.origin.replace(/^https:\/\//, "")}`;
    return new SetupError("two_hubs", "There are two hubs in your account now: another computer made one in the same minute.", `to use the other one: \`${join}\``);
  };
  for (let n = 1; ; n++) {
    const { hubs, filling } = await guarded(ctx, () => lookForHubs(ctx, session.workersKnown));
    const mine = hubs.find((h) => h.account.id === accountId && h.name === workerName);
    const others = hubs.filter((h) => h !== mine && h.origin !== mine?.origin);
    // One that is still filled looks as this run does once it is there, and one that came later goes away then.
    const early = mine === undefined ? undefined : filling.find(({ name, leftMs }) => before({ name, createdAt: io.clock.now() + leftMs - DEFAULTS.setupUploadMs }, mine) !== false);
    if (others.length === 0 && early === undefined) return;
    if (others.length === 0) {
      if (n >= DEFAULTS.setupHttpAttempts) throw await twice();
      await io.clock.sleep(DEFAULTS.setupRouterHealthAskMs);
      continue;
    }
    const [other] = others as [Hub, ...Hub[]];
    const order = mine === undefined || others.length > 1 ? null : before(mine, other);
    if (order === true) return;
    if (order === null) throw await twice(other);
    const gone = await ask(ctx, async (cf) => {
      await cf.deleteWorker(accountId, workerName);
      return !(await cf.workerExists(accountId, workerName));
    }).catch(() => false);
    if (!gone) throw await twice(other);
    ctx.made?.delete("hub");
    io.out.info("Another computer made a hub in your account in the same minute. This one takes its own away again, which was empty.");
    throw new HubThere(other);
  }
}

// ---- the names of a new hub -------------------------------------------------------------------------------------------

/** A name that nothing in the account has. What has it already is left alone, whatever it is. */
async function freeWorkerName(ctx: Ctx, accountId: string): Promise<string> {
  const { io, opts, state } = ctx;
  const typed = opts.workerName;
  const recorded = typed ?? state.router?.workerName;
  if (recorded !== undefined) {
    const no = await nameRefused(ctx, accountId, recorded, typed !== undefined || state.router?.chosen === true);
    if (no === null) return recorded;
    // One of an earlier run is drawn again, but not beside another computer that makes its hub under it right now.
    if (typed !== undefined || (no.code === "hub_filling" && !opts.newHub)) throw no;
  }
  const free = async (name: string) => (await nameRefused(ctx, accountId, name, false)) === null;
  // Drawn here, and its upload was cut: the record of the hub may have forgotten it, and a new name would leave it behind.
  for (const cut of state.begun ?? []) if (cut.accountId === accountId && !cut.typed && (await free(cut.name))) return cut.name;
  return drawn(async () => {
    const name = `lunafold-${rand6(io.random.bytes)}`;
    return (await free(name)) ? name : null;
  });
}

/** Draws until a name is free. */
async function drawn(draw: () => Promise<string | null>): Promise<string> {
  for (let n = 0; n < DEFAULTS.setupHttpAttempts; n++) {
    const name = await draw();
    if (name !== null) return name;
  }
  throw new SetupError("name_not_found", "Every name that setup drew for your hub was taken.", "run the same command again.");
}

const taken = (e: unknown): boolean => e instanceof ApiError && e.code === CF.subdomainUnavailable;

/** The account's name in every workers.dev address. An account that has none gets one: all its Workers share it. */
async function addressName(ctx: Ctx, accountId: string): Promise<string> {
  const { io, opts, state } = ctx;
  const there = await ask(ctx, (cf) => cf.getWorkersSubdomain(accountId));
  if (there !== null) return there;
  /** false: somebody has it. */
  const register = async (name: string): Promise<boolean> => {
    if (!(await ask(ctx, (cf) => cf.subdomainAvailable(accountId, name)))) return false;
    ctx.made?.add("address");
    try {
      await ask(ctx, (cf) => cf.createWorkersSubdomain(accountId, name));
      ctx.session.addressMadeAt = io.clock.now();
      return true;
    } catch (e) {
      // An answer that is an error made nothing; without an answer nobody knows.
      if (e instanceof ApiError && !e.retryable) ctx.made?.delete("address");
      if (taken(e)) return false;
      throw e;
    }
  };
  let name = opts.subdomain;
  if (name === undefined) {
    name = await drawn(async () => {
      const next = `lunafold-${rand4(io.random.bytes)}`;
      return (await register(next)) ? next : null;
    });
  } else if (!(await register(name))) {
    throw new SetupError("subdomain_taken", `${name}.workers.dev is taken.`, "choose another name, or leave --subdomain out.");
  }
  need(state.cloudflare, "Cloudflare account").addressName = name;
  await persist(ctx);
  io.out.success(`This account had no address yet. It is ${name}.workers.dev now.`);
  return name;
}

export const hostStays = (host: string): SetupError =>
  new SetupError("host_change_unsupported", `Your hub is at ${host}, and a sign-in works at that address alone.`, "leave --domain out, or set up a new hub.");

/** The hub's name and address. A hub that exists keeps both. */
export async function routerHost(ctx: Ctx): Promise<void> {
  const { io, opts, state } = ctx;
  const { accountId } = need(state.cloudflare, "Cloudflare account");
  const before = state.router;
  const exists = hasHub(state) || opts.recover;
  const domain = opts.domain ?? (before?.customDomain ? before.host : null);
  let zoneId: string | undefined;
  if (domain !== null) {
    const zone = await ask(ctx, (cf) => cf.findZone(accountId, domain));
    if (zone === null) {
      throw new SetupError(
        "zone_not_found",
        `${domain} is on no domain of this Cloudflare account.`,
        "add the domain to Cloudflare first, or leave --domain out.",
      );
    }
    zoneId = zone.id;
  }
  const workerName = exists ? need(before, "hub").workerName : await freeWorkerName(ctx, accountId);
  // A dry run does not know the account's name in the address, so it takes the one of the record.
  const recorded = exists && ctx.dryRun ? before?.host : undefined;
  const host = domain ?? recorded ?? `${workerName}.${await addressName(ctx, accountId)}.workers.dev`;
  if (before !== undefined && before.host !== host && (state.bootstrap !== undefined || opts.recover)) {
    throw hostStays(before.host);
  }
  state.router = { ...before, workerName, host, customDomain: domain !== null, ...(zoneId === undefined ? {} : { zoneId }) };
  if (zoneId === undefined) delete state.router.zoneId;
  if (workerName !== before?.workerName) {
    delete state.router.chosen;
    if (opts.workerName !== undefined) state.router.chosen = true;
  }
  await persist(ctx);
  if (domain !== null && before === undefined) {
    io.out.info("Passkeys work at this address alone: with another one later, you make them again.");
    // webdav.md §11: on the owner's own zone a configuration rule can skip Browser Integrity Check for WebDAV clients.
    if (awakeOn(ctx)("file_apps")) io.out.info(
      `If a WebDAV app gets Cloudflare error 1010 at https://${host}/dav/, add a configuration rule to this zone that turns off Browser Integrity Check for URI paths starting with /dav/: ${DASHBOARD.bicGuide}`,
    );
  }
}
