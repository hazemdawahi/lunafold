// The hub, looked after from a computer that joined it (config.md §7, "Who looks after the hub"): the one that made it can be
// sold, lost or broken. It asks first, and after the sign-in it takes the Worker of exactly this hub and nothing else of the
// account. What an upload needs of the record is read from that Worker, into a copy: this computer keeps none of it.
import { type Ctx, persist } from "../context.ts";
import type { DeploymentStatus } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { underAgent } from "../io/agents.ts";
import { background, listed } from "../run/background.ts";
import type { SetupState } from "../state.ts";
import { older } from "./again.ts";
import { ask, cloudflareSignIn, endSignIn, guarded } from "./cloudflare.ts";
import { need } from "./common.ts";
import { deployRouter, waitForRouter } from "./deploy.ts";
import { writeConfig } from "./laptop.ts";
import { hostStays, type Hub, lookForHubs, machineOf, planOf, routerOf } from "./router-host.ts";
import { storage } from "./storage.ts";

/** What of the hub is older than this package, or other than the flags of this run. */
function wanted({ opts, pkg, state }: Ctx, { routerVersion, storage }: DeploymentStatus): { update: boolean; change: boolean } {
  const { joined, router } = state;
  if (opts.domain !== undefined && opts.domain !== router?.host) throw hostStays(router?.host ?? "");
  return {
    // Not from source: such a build knows no image for the servers of a hub that a release made (D-1768). Also one that was put
    // back in Cloudflare's dashboard and does not find its files.
    update: (opts.dev === undefined && older(routerVersion, pkg.version)) || storage?.wrongDeploy === true,
    change: (opts.plan !== undefined && opts.plan !== joined?.plan) || (opts.storage !== undefined && opts.storage !== storage?.kind),
  };
}

/** Once the computer itself is as it has to be. A no, or nobody to ask, changes nothing: the folder goes on syncing. */
export async function careForHub(ctx: Ctx, status: DeploymentStatus | null): Promise<void> {
  const { io, opts, pkg } = ctx;
  if (ctx.dryRun) return;
  if (status === null) {
    if ((opts.storage ?? opts.plan) !== undefined) io.out.warn("Your hub does not answer right now, so nothing was changed there. Run the same command again later.");
    return;
  }
  const { update, change } = wanted(ctx, status);
  const from = status.routerVersion;
  if (opts.dev !== undefined && !update && older(from, pkg.version)) {
    // Not for the sake of a flag either: every upload brings this version there.
    io.out.info(`Your hub runs Lunafold ${from}, and it stays so: a build from source updates it only on the computer that made it.`);
    return;
  }
  if (!update && !change) return;
  const what = older(from, pkg.version)
    ? `Your hub runs Lunafold ${from}, and this computer runs ${pkg.version}.`
    : update
      ? "Your hub does not find its files: an earlier version of it was put back at Cloudflare."
      : "This changes your hub.";
  // An agent can type the command. The sign-in is for a person (contracts/trust.md §19).
  const person = io.prompt.interactive && underAgent(io.sys.env) === undefined;
  io.out.info(what);
  if (person && (await io.prompt.confirm("Update it now? You sign in to Cloudflare.", true))) return upload(ctx);
  const flags = [opts.storage && `--storage ${opts.storage}`, opts.plan && `--plan ${opts.plan}`].filter(Boolean);
  const again = `run \`npx lunafold${flags.length > 0 ? ` init ${flags.join(" ")}` : ""}\``;
  io.out.info(person ? `It stays as it is. To update it later, ${again}.` : `To update your hub, ${again} in a terminal of your own.`);
}

/** This run has not put anything right on this computer either. */
const madeNothing = ({ made }: Ctx): boolean => (made?.size ?? 0) === 0;

/** Its address leads to this Worker: a copy of the settings under another name does not count. */
async function isServed(ctx: Ctx, { account, name }: Hub, host: string): Promise<boolean> {
  if (!host.endsWith(".workers.dev")) return (await ask(ctx, (cf) => cf.findZone(account.id, host))) !== null;
  return host === `${name}.${await ask(ctx, (cf) => cf.getWorkersSubdomain(account.id))}.workers.dev`;
}

/** The Worker of this computer's hub, in an account that the sign-in opens. */
async function thisHub(ctx: Ctx): Promise<Hub> {
  const { host } = need(ctx.state.router, "hub");
  const { hubs } = await guarded(ctx, () => lookForHubs(ctx), "Looking for your hub");
  const its: Hub[] = [];
  for (const hub of hubs) if (hub.origin.toLowerCase() === `https://${host.toLowerCase()}` && (await isServed(ctx, hub, host))) its.push(hub);
  const [hub] = its;
  if (hub !== undefined && its.length === 1) return hub;
  if (hub !== undefined) {
    throw new SetupError(
      "hub_twice",
      `${its.length} Workers in your Cloudflare account say that they are your hub, https://${host}: ${listed(its.map((h) => h.name))}`,
      "nothing in the account was touched. Look at Cloudflare which one has the address, take the other one away, then run the same command again.",
      { changedNothing: madeNothing(ctx) },
    );
  }
  throw new SetupError(
    "hub_not_here",
    `${ctx.session.cloudflareGuess === undefined ? "This Cloudflare account does" : "Your Cloudflare accounts do"} not have your hub: https://${host}`,
    "run the same command again, and sign in with the account that your hub is in. Nothing in this one was touched, and your folder goes on syncing.",
    { changedNothing: madeNothing(ctx) },
  );
}

/** The record of the computer that made the hub, as far as an upload needs it. */
function recordOf(ctx: Ctx, hub: Hub, status: DeploymentStatus): SetupState {
  const { io, opts, state } = ctx;
  const { fly: _, ...own } = structuredClone(state);
  const { machine, fly } = machineOf(hub);
  const record: SetupState = {
    ...own,
    cloudflare: { plan: opts.plan ?? planOf(hub), accountId: hub.account.id, accountName: hub.account.name },
    router: { ...routerOf(io, hub), deployedAt: hub.createdAt ?? io.clock.now() },
    machine,
    ...(fly === undefined ? {} : { fly }),
  };
  // A bucket that a cut run of this computer began: it counts only while the hub itself has its files at home.
  if (status.storage?.kind === "do" && status.storage.own !== true) need(record.cloudflare, "Cloudflare account").storage = "do";
  else delete record.bucket;
  return record;
}

async function upload(ctx: Ctx): Promise<void> {
  const { io, opts, paths, pkg, session, state } = ctx;
  const { deploymentId } = need(state.bootstrap, "workspace");
  const work = background(ctx);
  try {
    // The account is not this computer's own, so it is asked for and looked at as `join` does.
    const { bootstrap: _, ...known } = structuredClone(state);
    const asks: Ctx = { ...ctx, state: known, opts: { ...opts, command: "join" }, save: async () => undefined };
    await cloudflareSignIn(asks, work);
    // The person took his time, and another computer can have done it meanwhile.
    const now = await io.look.hub(paths.bin);
    if (now === null || typeof now === "string" || now.deploymentId !== deploymentId) {
      throw new SetupError("hub_silent", "Your hub did not say that it is the one of this computer, so it stays as it is.", "run the same command again.", { changedNothing: madeNothing(ctx) });
    }
    const { update, change } = wanted(ctx, now);
    if (update || change) {
      const hub = await thisHub(asks);
      delete session.cloudflareGuess;
      const record = recordOf(ctx, hub, now);
      const at: Ctx = {
        ...ctx,
        state: record,
        // A run after a cut finds the bucket that it had begun, instead of making a second one.
        save: async () => {
          if (record.bucket !== undefined) state.bucket = record.bucket;
          await persist(ctx);
        },
      };
      await storage(at);
      await deployRouter(at);
      delete state.bucket;
      need(state.joined, "workspace").plan = need(record.cloudflare, "Cloudflare account").plan;
      await persist(ctx);
      // A join that was cut has no folder yet, and writes its settings when it goes on.
      if (state.folder !== undefined) await writeConfig(ctx);
      await waitForRouter(at);
    }
    io.out.success(`Your hub runs Lunafold ${pkg.version} now.`);
  } finally {
    await endSignIn(ctx);
    await work.finish();
  }
}
