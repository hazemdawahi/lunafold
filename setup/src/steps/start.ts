// `npx lunafold`, with `init` or without (architecture.md §3.5, D-642): one run that asks nothing. This computer, then
// Cloudflare, then the dashboard; the program that sends files starts last. Each step writes down what it did in
// setup-state.json, so the next run goes on where one stopped.
import { isDeepStrictEqual } from "node:util";
import { initOptions, type Options } from "../args.ts";
import { HAS } from "../commands.ts";
import { type Ctx, persist, sessionsOn } from "../context.ts";
import type { FirstLook, PasskeyNote } from "../contract.ts";
import { SetupError } from "../errors.ts";
import type { Wait } from "../io/types.ts";
import { platformOf } from "../platform/index.ts";
import { agentLines, agentSignIn, agentStart, FIRST_AGENT, sayWsl, withKeys } from "../run/agents.ts";
import { type Background, background } from "../run/background.ts";
import { firstLook, makeFolder, nameWorkspace, type Pick, pickFolder, wasSent } from "../run/folder.ts";
import { keepChosen } from "../run/projects.ts";
import { connectPhone, nobodyConfirmed } from "../run/phone.ts";
import { isSetUp } from "../state.ts";
import { again, hubHere, olderPackage } from "./again.ts";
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
import { forgetHub, hubInAccount, hubOfThisComputer, routerHost } from "./router-host.ts";
import { storage } from "./storage.ts";

const COMMANDS: [string, string][] = [
  ["npx lunafold init", "set up this computer"],
  ...(HAS.join ? ([["npx lunafold join", "add this computer to a workspace"]] as [string, string][]) : []),
  ...(HAS.add ? ([["npx lunafold add", "add a server"]] as [string, string][]) : []),
  ["npx lunafold --help", "all commands"],
];
/** A script or an agent's shell that starts setup by accident makes nothing in an account. */
const NO_TERMINAL = `  Setup needs a terminal: it opens your browser and waits for you
  there.

${COMMANDS.map(([command, what]) => `  ${command.padEnd(25)}${what}`).join("\n")}

  Nothing was created or changed.`;

const nothingNamed = (opts: Options): boolean => isDeepStrictEqual({ ...opts, verbose: false }, initOptions());

/** Answers the exit status: 0; 1 when nobody confirmed; 2 without a terminal. */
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
  if (opts.recover) io.out.warn("This takes your hub back: every phone, browser and other device has to be connected again. Jobs that run on your servers stop.");
  await olderPackage(ctx);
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
      throw new SetupError("join_unfinished", "This computer has not finished joining its workspace.", "go on with it: `npx lunafold join`", { changedNothing: true });
    } else if ((opts.storage ?? opts.plan ?? opts.domain) !== undefined) {
      throw new SetupError("hub_elsewhere", "This computer joined its hub, so it does not change what is in the Cloudflare account.", "run it on the computer that made the hub.", { changedNothing: true });
    }
  }
  try {
    if (isSetUp(state) && opts.keepHere !== undefined) {
      throw new SetupError("set_up_already", "Lunafold is set up here already.", `keep the project with ${ours(ctx, "projects --keep-here <name>")}.`, { changedNothing: true });
    }
    if (isSetUp(state) && !opts.recover && !opts.newHub) return await again(ctx, await hubHere(ctx));
    return await firstSetup(ctx);
  } finally {
    // A run that stopped offers it too (D-130).
    await flyLogout(ctx).catch(() => undefined);
  }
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
  const hub = opts.recover ? null : await hubHere(ctx);
  let passkey = hub?.status?.passkeys?.newest ?? null;
  const atCloudflare = hub?.needs !== "nothing" || serverPending(ctx);
  if (atCloudflare) loadTool(behind);
  const pick = await pickFolder(ctx, look, behind, passkey === null ? undefined : true);
  if (atCloudflare) {
    out.step("Cloudflare", { n: 1, of: passkey === null ? 2 : 1 });
    await cloudflareSignIn(ctx, behind);
  }

  /** From the sign-in to the last lines; false: nobody confirmed. */
  const rest = async (wait: Wait): Promise<boolean> => {
    if (atCloudflare) {
      passkey = await makeHub(ctx, pick, await meanwhile(ctx, look, signedIn));
    }
    // One that still runs here, of a setup whose record is gone, would send its folder with the new key at once.
    if (!wasSent(state)) await (await platformOf(io).service(ctx)).remove();
    // Stored before the dashboard opens: once somebody has a passkey, no run needs another token.
    await keychain(ctx);
    await makeFolder(ctx, pick.now());
    await writeConfig(ctx);
    // Also for an agent that comes later: with them its conversations go on between computers.
    const hooked = behind
      .start(`the hooks for ${FIRST_AGENT.name}`, `The hooks for ${FIRST_AGENT.name} could not be installed.`, hooks)
      .result()
      .catch(() => false);

    if ((await connectPhone(ctx, passkey)) === "nobody") return false;
    wait.say("Finishing");
    const folder = await pick.close();
    // Both write config.json.
    await hooked;
    await makeFolder(ctx, folder);
    // Only a name: another try would hold up the program.
    const named = (work: Promise<void>) => work.catch((e: unknown) => inPassing(ctx, `The workspace keeps its first name: ${(e as Error).message}`));
    await named(nameWorkspace(ctx));
    await writeConfig(ctx);

    // From here on files go to the hub, but for what the person keeps here.
    await keepChosen(ctx);
    state.lastLines = true;
    await persist(ctx);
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
    return true;
  };
  // Something always says that setup goes on: a wait with words of its own stands in its place.
  const wait = out.wait(atCloudflare ? "Getting your hub ready" : "Finishing");
  if (await rest(wait).finally(() => wait.clear())) return 0;
  await endSignIn(ctx);
  nobodyConfirmed(ctx);
  return 1;
}

/** While the hub is made: what the person types to start an agent that can work now. */
async function meanwhile(ctx: Ctx, look: FirstLook | null, signedIn: boolean): Promise<string> {
  if (!sessionsOn(ctx)) return "";
  const command = look?.agents.find((a) => a.state === "signed_in" || a.state === "unknown" || (signedIn && a.state === "signed_out"))?.command;
  // Where `Path` does not have it, Lunafold starts it, and no window knows that yet.
  return command === undefined || (await agentStart(ctx, command)).newWindow ? "" : ` You can use \`${command}\` in another window.`;
}

/** The hub in the person's account, with this run's tokens; the answer as of `bootstrapOrRecover`. */
async function makeHub(ctx: Ctx, pick: Pick, more: string): Promise<PasskeyNote | null> {
  // Nothing is made in the account before these two have looked at it and at the folder.
  await hubInAccount(ctx);
  await pick.settled();
  await routerHost(ctx);
  await storage(ctx);
  await machineChoice(ctx);
  await agentCredential(ctx);
  await flyResources(ctx);
  await deployRouter(ctx, more);
  await alwaysUseHttps(ctx);
  await waitForRouter(ctx);
  const passkey = await bootstrapOrRecover(ctx);
  await checkRouterVersion(ctx);
  return passkey;
}
