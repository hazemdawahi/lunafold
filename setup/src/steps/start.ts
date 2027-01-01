// `npx lunafold`, with `init` or without (architecture.md §3.5, D-642): one run that asks nothing. This computer, then
// Cloudflare, then the dashboard; the program that sends files starts last. Each step writes down what it did in
// setup-state.json, so the next run goes on where one stopped.
import { isDeepStrictEqual } from "node:util";
import { initOptions, type Options } from "../args.ts";
import { HAS } from "../commands.ts";
import { awakeOn, type Ctx, persist, sessionsOn } from "../context.ts";
import type { FirstLook } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { goOnJoining, joinAgain, joinHere } from "../join/run.ts";
import { underAgent } from "../io/agents.ts";
import type { Wait } from "../io/types.ts";
import { platformOf } from "../platform/index.ts";
import { agentLines, agentSignIn, agentStart, FIRST_AGENT, sayWsl, withKeys } from "../run/agents.ts";
import { type Background, background } from "../run/background.ts";
import { firstLook, makeFolder, nameWorkspace, type Pick, pickFolder, sayMacAsks, wasSent } from "../run/folder.ts";
import { keepChosen } from "../run/projects.ts";
import { inTheList } from "../run/trust.ts";
import { roomFor } from "../run/room.ts";
import { hasHub, isSetUp } from "../state.ts";
import { again, comesAgain, type HubHere, hubHere, olderPackage } from "./again.ts";
import { getProgram, loadProgram } from "./binary.ts";
import { bootstrapOrRecover, serverPending } from "./bootstrap.ts";
import { cloudflareSignIn, endLeftSignIns, endSignIn } from "./cloudflare.ts";
import { loadTool, needsCloudflare } from "./cloudflare-tool.ts";
import { during, inPassing, ours } from "./common.ts";
import { alwaysUseHttps, checkRouterVersion, deployRouter, waitForRouter } from "./deploy.ts";
import { commandOnPath, endOfSetup, flyLogout, helloOf, type LastFacts } from "./finish.ts";
import { flyFirstStart, flyResources, flySecrets } from "./fly.ts";
import { acpAdapter, hooks, keychain, launchAgent, writeConfig } from "./laptop.ts";
import { agentCredential, machineChoice, serverComesByAdd } from "./machine-choice.ts";
import { ownMachine, serverSignIn } from "./own-machine.ts";
import { acquireLock, checkPlatform, clearLeft } from "./preflight.ts";
import { careForHub } from "./hub-care.ts";
import { forgetHub, HubThere, hubInAccount, hubOfThisComputer, onlyHub, routerHost } from "./router-host.ts";
import { storage } from "./storage.ts";

const COMMANDS: [string, string][] = [
  ["npx lunafold", "set up this computer"],
  ...(HAS.join ? ([["npx lunafold join", "add it to a workspace by name"]] as [string, string][]) : []),
  ...(HAS.add ? ([["npx lunafold user@server", "add a server"]] as [string, string][]) : []),
  ["npx lunafold --help", "all commands"],
];
/** A script or an agent's shell that starts setup by accident makes nothing in an account. */
const NO_TERMINAL = `  Setup needs a terminal: it opens your browser and waits for you
  there.

${COMMANDS.map(([command, what]) => `  ${command.padEnd(25)}${what}`).join("\n")}

  Nothing was created or changed.`;

const nothingNamed = (opts: Options): boolean => isDeepStrictEqual({ ...opts, verbose: false }, initOptions());

/** An agent is nobody who can sign in at Cloudflare, compare a number or keep a code. false: that was said, and the run ends. */
function forAPerson({ dryRun, io }: Ctx, sofar = "", what = ""): boolean {
  const agent = underAgent(io.sys.env);
  if (agent === undefined || dryRun) return true;
  io.out.fail({ what: `This needs you at this computer, and it looks like an agent's shell (${agent} is set).${sofar}`, fix: `run \`npx lunafold\` in a terminal of your own.${what}` });
  return false;
}

/** Answers the exit status: 0, or 2 without a terminal. */
export async function runInit(ctx: Ctx): Promise<number> {
  const { io, opts, paths, state } = ctx;
  if (!io.prompt.interactive && nothingNamed(opts)) {
    io.out.block(NO_TERMINAL);
    return 2;
  }
  await checkPlatform(ctx);
  serverComesByAdd(ctx);
  io.out.title(ctx.pkg.version);
  if (ctx.dryRun) io.out.warn("Dry run: every step is printed, nothing is changed or contacted.");
  if (opts.recover) io.out.warn("This takes your hub back: every other computer, server and browser has to be connected again. Jobs that run on your servers stop.");
  await olderPackage(ctx);
  await olderWorkspace(ctx);
  // An agent is no person to show a recovery code or a number to, so nothing is made first (contracts/trust.md §14).
  if (state.done.trust === undefined && !forAPerson(ctx, " Nothing was changed.", " It shows your recovery code.")) return 2;
  await io.fs.mkdir(paths.dir, 0o700);
  if (!ctx.dryRun) {
    // The exit work gives it back, after the work behind the screen has ended.
    ctx.exit?.add(await acquireLock(ctx));
    await clearLeft(ctx);
  }
  await endLeftSignIns(ctx);
  // Before the program is there: after an uninstall it is missing.
  await hubOfThisComputer(ctx);
  if (state.joined !== undefined) {
    if (opts.recover) {
      // It takes a hub back from here: that it had only joined one is over.
      forgetHub(ctx);
      delete state.cloudflare;
    } else if (!isSetUp(state)) {
      // Setup says "stop here and add R2" before the first upload (run/room.ts), so the hub gets it before the join goes on.
      if ((opts.storage ?? opts.plan ?? opts.domain) !== undefined && state.done.trust !== undefined && (await io.fs.stat(paths.bin)) !== null) {
        const status = await io.look.hub(paths.bin);
        if (typeof status !== "string") await careForHub(ctx, status);
      }
      await goOnJoining(ctx);
      return 0;
    }
  }
  try {
    if (isSetUp(state) && opts.keepHere !== undefined) {
      throw new SetupError("set_up_already", "Lunafold is set up here already.", `keep the project with ${ours(ctx, "projects --keep-here <name>")}.`, { changedNothing: true });
    }
    // Taken back already by a run that was cut before the new first list: its question was answered then.
    if (state.listAnew === true && !opts.newHub) opts.recover = true;
    if (isSetUp(state) && !opts.recover && !opts.newHub) {
      let hub: HubHere;
      try {
        hub = await hubHere(ctx);
      } catch (e) {
        // The same command brings it in again, and its files stay.
        if (!comesAgain(e)) throw e;
        if (!forAPerson(ctx)) return 2;
        await joinAgain(ctx, e);
        return 0;
      }
      const status = await again(ctx, hub);
      if (state.joined !== undefined) await careForHub(ctx, hub.status);
      if (io.prompt.interactive && !ctx.dryRun) await io.lunafold.waiting(paths.bin);
      return status;
    }
    if (opts.recover && state.listAnew !== true && !ctx.dryRun) await onlyWithoutAnother(ctx);
    return await firstSetup(ctx);
  } finally {
    // A run that stopped offers it too (D-130).
    await flyLogout(ctx).catch(() => undefined);
  }
}

/** One from before the lists of machines is not moved over, and nothing of it changes (contracts/trust.md §20). */
async function olderWorkspace({ io, opts, paths, state }: Ctx): Promise<void> {
  const { done, joined } = state;
  const here = done.passkey !== undefined || (joined !== undefined && done.launchd !== undefined);
  if (state.bootstrap === undefined || done.trust !== undefined || !here) return;
  // After the uninstall that is named below.
  if (opts.newHub && (await io.fs.stat(paths.bin)) === null) return;
  throw new SetupError(
    "older_workspace",
    "The hub in your Cloudflare account is from an older Lunafold and cannot be taken over. Your files stay where they are.",
    "set up a new one: `npx lunafold uninstall` on each computer, then `npx lunafold init --new` on this one. Delete the old hub when you have looked at your files.",
    { changedNothing: true },
  );
}

/** A new first list ends all that another computer or the code could still open, so that comes first (contracts/trust.md §16.4). */
async function onlyWithoutAnother({ io }: Ctx): Promise<void> {
  io.out.info("Do you have another computer in this workspace, or your recovery code? Use that instead: `npx lunafold`. Without them your .env values are lost.");
  if (!(await io.prompt.confirm("I have neither. Go on?", false))) throw new SetupError("aborted", "Your hub stays as it is.", undefined, { changedNothing: true });
}

/** Claude's part for the sessions that the dashboard starts, behind the screen, once `before` is there. */
async function agentPart(ctx: Ctx, behind: Background, binaryBefore: string | undefined, before: () => Promise<unknown>): Promise<LastFacts["adapter"]> {
  if (!sessionsOn(ctx)) return true;
  const name = `${FIRST_AGENT.name}'s part`;
  return behind
    .start(name, `${name} could not be installed.`, async (own) => {
      await before();
      if (await acpAdapter(own, binaryBefore)) return true;
      if ((await own.io.npm.which()) === null) return "no npm";
      throw new Error(`${name} was not installed.`);
    })
    .result()
    .catch(() => false);
}

/** A computer that is not set up to its end: new, cut before that, or taken back with `--recover`. */
async function firstSetup(ctx: Ctx): Promise<number> {
  const { io, opts, state } = ctx;
  const { out } = io;
  const behind = background(ctx);
  // Cloudflare's tool takes the longest of all, so it starts first.
  const tool = needsCloudflare(ctx) ? loadTool(behind) : undefined;
  const binaryBefore = state.binary?.sha256;

  out.success(await platformOf(io).line(io));
  const program = getProgram(ctx, behind);
  // They would share a slow line, and the person waits for those two.
  const adapter = agentPart(ctx, behind, binaryBefore, () => Promise.all([loadProgram(behind).result(), tool?.result()]));
  await program;
  const look = withKeys(await during(ctx, "Looking for your projects", firstLook(ctx)), io.sys.env);
  const signedOut = agentLines(look, io);
  await sayWsl(ctx, look);
  const signedIn = signedOut !== null && (await agentSignIn(ctx, signedOut));

  // A recovery asks nothing of a hub that may not know this computer any more.
  let hub: HubHere | null;
  try {
    hub = opts.recover ? null : await hubHere(ctx);
  } catch (e) {
    // As in `runInit`, for one that was taken off in between.
    if (!comesAgain(e)) throw e;
    await behind.finish();
    if (!forAPerson(ctx)) return 2;
    await joinAgain(ctx, e);
    return 0;
  }
  /** A run before this one got the recovery code saved, and was cut after that. */
  const listed = !opts.recover && state.done.trust !== undefined;
  const atCloudflare = hub?.needs !== "nothing" || serverPending(ctx);
  if (atCloudflare) loadTool(behind);
  const pick = await pickFolder(ctx, look, behind, listed ? true : undefined);
  if (atCloudflare) {
    out.step("Cloudflare", { n: 1, of: listed ? 1 : 2 });
    await cloudflareSignIn(ctx, behind);
  }

  /** The workspace is there already, so this computer joins it. What setup found here stays as it is. */
  const join = async (wait: Wait, there?: HubThere): Promise<number> => {
    await pick.close();
    await behind.finish();
    wait.clear();
    await joinHere(ctx, there?.hub);
    return 0;
  };
  /** From the sign-in to the last lines; the exit status. */
  const rest = async (wait: Wait): Promise<number> => {
    if (atCloudflare) {
      try {
        await makeHub(ctx, pick, await meanwhile(ctx, look, signedIn));
      } catch (e) {
        if (e instanceof HubThere) return join(wait, e);
        throw e;
      }
    }
    // One that still runs here, of a setup whose record is gone, would send its folder with the new key at once. So would the one of
    // a recovery, before the person has said a word about what does not fit (roomFor).
    if (opts.recover || !wasSent(state)) await (await platformOf(io).service(ctx)).remove();
    await keychain(ctx);
    // The list names the folder, so it is final first.
    const folder = await pick.close();
    await makeFolder(ctx, folder);
    // Only a name: another try would hold up the program.
    const named = (work: Promise<void>) => work.catch((e: unknown) => inPassing(ctx, `The workspace keeps its first name: ${(e as Error).message}`));
    await named(nameWorkspace(ctx));
    await writeConfig(ctx);
    // Also for an agent that comes later: with them its conversations go on between computers.
    const hooked = behind
      .start(`the hooks for ${FIRST_AGENT.name}`, `The hooks for ${FIRST_AGENT.name} could not be ${awakeOn(ctx)("agent_state") ? "installed" : "removed"}.`, hooks)
      .result()
      .catch(() => false);

    // It writes config.json too, which the program reads now.
    await hooked;
    const list = await inTheList(ctx, atCloudflare ? { n: 2, of: 2 } : { n: 1, of: 1 });
    if (list === "taken") return join(wait);
    if (list === "no_screen") return 2;
    wait.say("Finishing");

    // From here on files go to the hub, but for what the person keeps here.
    await keepChosen(ctx);
    await roomFor(ctx);
    state.lastLines = true;
    await persist(ctx);
    sayMacAsks(ctx, folder.path);
    await launchAgent(ctx, { binaryChanged: state.binary?.sha256 !== binaryBefore });
    await commandOnPath(ctx);
    // After `f` the hub says its new name too. A recovery has just uploaded it, and has no `f`.
    if (atCloudflare && !opts.recover) await named(deployRouter(ctx));
    await endSignIn(ctx);
    await flySecrets(ctx);
    await flyFirstStart(ctx);
    // Its agents take this computer's home, which the hub knows from the program (D-356).
    await ownMachine(ctx);
    await serverSignIn(ctx);

    await behind.finish();
    const online = await helloOf(ctx);
    const facts = { look, signedIn, adapter: await adapter, hooks: await hooked, online };
    wait.clear();
    if (ctx.dryRun) out.success("Dry run: nothing was changed. To set up this computer: `npx lunafold init`");
    else await endOfSetup(ctx, facts);
    return 0;
  };
  // Something always says that setup goes on: a wait with words of its own stands in its place.
  const wait = out.wait(atCloudflare ? "Getting your hub ready" : "Finishing");
  const status = await rest(wait).finally(() => wait.clear());
  await endSignIn(ctx);
  return status;
}

/** While the hub is made: what the person types to start an agent that can work now. */
async function meanwhile(ctx: Ctx, look: FirstLook | null, signedIn: boolean): Promise<string> {
  if (!sessionsOn(ctx)) return "";
  const command = look?.agents.find((a) => a.state === "signed_in" || a.state === "unknown" || (signedIn && a.state === "signed_out"))?.command;
  // Where `Path` does not have it, Lunafold starts it, and no window knows that yet.
  return command === undefined || (await agentStart(ctx, command)).newWindow ? "" : ` You can use \`${command}\` in another window.`;
}

/** The hub in the person's account, with this run's tokens. */
async function makeHub(ctx: Ctx, pick: Pick, more: string): Promise<void> {
  // Nothing is made in the account before these two have looked at it and at the folder.
  await hubInAccount(ctx);
  await pick.settled();
  await routerHost(ctx);
  await storage(ctx);
  await machineChoice(ctx);
  await agentCredential(ctx);
  await flyResources(ctx);
  const first = !hasHub(ctx.state) && !ctx.opts.recover;
  await deployRouter(ctx, more);
  if (first) await onlyHub(ctx);
  await alwaysUseHttps(ctx);
  await waitForRouter(ctx);
  await bootstrapOrRecover(ctx);
  await checkRouterVersion(ctx);
}
