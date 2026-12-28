// A run on a computer that has a hub (architecture.md §3.5, D-645): what the hub says of it, and the whole of a run where
// setup got to its end before. That one repairs and updates without a question, and Cloudflare's page opens only when the
// hub needs an upload.
import { FLY_TOKEN_WARN_MS } from "../constants.ts";
import { type Ctx, routerUrl, sessionsOn } from "../context.ts";
import { DEFAULTS, type DeploymentStatus, type Device } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { AT_IT } from "../io/tools.ts";
import { backoffMs } from "../lib/retry.ts";
import { tilde } from "../lib/shell-path.ts";
import { knownServers } from "../lib/which-server.ts";
import { platformOf } from "../platform/index.ts";
import { agentSignIn, FIRST_AGENT, signedOutOf, withKeys } from "../run/agents.ts";
import { background } from "../run/background.ts";
import { chooseFolder, firstLook } from "../run/folder.ts";
import { isSetUp } from "../state.ts";
import { oneLine } from "../ui/look.ts";
import { getProgram } from "./binary.ts";
import { serverPending } from "./bootstrap.ts";
import { cloudflareSignIn, endSignIn } from "./cloudflare.ts";
import { loadTool } from "./cloudflare-tool.ts";
import { during, need, routerFor } from "./common.ts";
import { alwaysUseHttps, deployRouter, waitForRouter } from "./deploy.ts";
import { commandOnPath, endOfSetup, folderThere, helloOf, missingOf, sayTools } from "./finish.ts";
import { flyFirstStart, flyResources, flySecrets } from "./fly.ts";
import { acpAdapter, hooks, launchAgent, writeConfig } from "./laptop.ts";
import { agentCredential, machineChoice } from "./machine-choice.ts";
import { ownMachine, followServer, serverSignIn } from "./own-machine.ts";
import { hubInAccount, routerHost } from "./router-host.ts";
import { sayMove, storage } from "./storage.ts";

export interface HubHere {
  /** null: this run did not ask it, or it did not answer. */
  status: DeploymentStatus | null;
  /** `upload`: the hub is older than this package, or silent. `all`: there is none, or nobody has a passkey of it. */
  needs: "nothing" | "upload" | "all";
  /** The program that was here before this run, by its SHA-256. */
  programBefore?: string;
  /** The oldest version that was here, where this package is newer. */
  from?: string;
  /** The program or its settings were put right, so it has to start again. */
  repaired?: true;
}

// ---- versions ----------------------------------------------------------------------------------------------------------

/** `a` comes before `b`. A version that cannot be read comes before none. */
export function older(a: string | undefined, b: string | undefined): boolean {
  const parts = (v = "") => /^(\d+)\.(\d+)\.(\d+)(?:-([\w.-]+))?/.exec(v);
  const [x, y] = [parts(a), parts(b)];
  if (x === null || y === null) return false;
  for (const n of [1, 2, 3]) if (x[n] !== y[n]) return Number(x[n]) < Number(y[n]);
  // 0.5.0-rc.1 comes before 0.5.0.
  if (x[4] === undefined || y[4] === undefined) return x[4] !== undefined && y[4] === undefined;
  return new Intl.Collator("en", { numeric: true }).compare(x[4], y[4]) < 0;
}

/** A package that is older than what is here stops before it changes anything: npx can start an old copy from its cache. */
export async function olderPackage(ctx: Ctx): Promise<void> {
  const { io, paths, pkg, state } = ctx;
  const said = state.bootstrap !== undefined && (await io.fs.stat(paths.bin)) !== null ? await io.look.hub(paths.bin) : null;
  const status = typeof said === "string" ? null : said;
  const [here] = [state.binary?.version, state.router?.deployedVersion, status?.routerVersion].filter((v) => older(pkg.version, v)).sort((a, b) => (older(a, b) ? 1 : -1));
  if (here === undefined) return;
  throw new SetupError("package_older", `This is Lunafold ${pkg.version}, and ${here} is set up here.`, "`npx lunafold@latest init`", { changedNothing: true });
}

// ---- what the hub says -------------------------------------------------------------------------------------------------

const TAKE_BACK = "`npx lunafold --recover` takes the hub back. Every other device then has to be connected again.";

/** The hub answers, but not to this computer's token. A computer that joined asks again; the one that made the hub takes it back. */
export const hubRefuses = ({ io, state }: Ctx, changedNothing: boolean): SetupError =>
  new SetupError("hub_refuses", `Your hub does not know ${platformOf(io).thisComputer} any more.`, state.joined === undefined ? TAKE_BACK : "join it again: `npx lunafold join`", {
    why: "it was removed on another device, or another computer took the hub back.",
    changedNothing,
  });

/** Off this computer first: `join` never takes a key that is only locked for one that is gone. */
const JOIN_ANEW = "take Lunafold off this computer, then join again: `npx lunafold uninstall`";

/** This computer's token is not there, or a locked Keychain does not give it. */
export const keyGone = ({ io, state }: Ctx, changedNothing: boolean): SetupError => {
  const { os, thisComputer } = platformOf(io);
  const back = state.joined === undefined ? TAKE_BACK : JOIN_ANEW;
  return new SetupError("key_gone", `The key of ${thisComputer} for your hub cannot be read.`, os === "darwin" ? `${AT_IT}\nIf it says the same there: ${back}` : back, {
    why: os === "darwin" ? "it was deleted, or the Keychain is locked, as it is over SSH." : "it was deleted.",
    changedNothing,
  });
};

/** What the hub says with this computer's token. null: it is silent. One that answers but refuses the token is a stop. */
async function asked(ctx: Ctx, changedNothing: boolean): Promise<DeploymentStatus | null> {
  const { io, paths } = ctx;
  const wait = io.out.wait("Asking your hub");
  try {
    for (let n = 1; ; n++) {
      const status = await io.look.hub(paths.bin);
      if (status === "no_key") throw keyGone(ctx, changedNothing);
      if (status === "refused") throw hubRefuses(ctx, changedNothing);
      if (status !== null) return status;
      const answers = await routerFor(ctx).health();
      // Twice: the network may have come back between the two questions.
      if (answers && n > 1) throw hubRefuses(ctx, changedNothing);
      if (n >= DEFAULTS.setupHttpAttempts || ctx.dryRun) return null;
      await io.clock.sleep(backoffMs(n));
    }
  } finally {
    wait.clear();
  }
}

/** The program of this package, silent. On a computer that is set up its file is looked at too, in a run before its end only whether it is there. */
async function program(ctx: Ctx): Promise<void> {
  const { io, paths, pkg, state } = ctx;
  if (!isSetUp(state) && state.binary?.version === pkg.version && (await io.fs.stat(paths.bin)) !== null) return;
  await getProgram(ctx, background(ctx));
}

/** This hub needs an upload although its version is right: a flag asks for something else, or Fly's token ends soon. */
function changed({ io, opts, state }: Ctx): boolean {
  const { cloudflare, fly, machine, router } = state;
  return (
    (opts.plan !== undefined && opts.plan !== cloudflare?.plan) ||
    (opts.storage !== undefined && opts.storage !== cloudflare?.storage) ||
    (opts.domain !== undefined && opts.domain !== router?.host) ||
    (machine?.provider === "fly" && (fly?.deployTokenExpiresAt ?? 0) - io.clock.now() <= FLY_TOKEN_WARN_MS)
  );
}

/**
 * What the record and the hub say of a computer that has one. A hub that refuses this computer is a stop, and so is one
 * whose passkeys are gone: others may have had it in between, so only the owner's word takes it back (D-644).
 */
export async function hubHere(ctx: Ctx): Promise<HubHere> {
  const { io, opts, paths, pkg, state } = ctx;
  const all: HubHere = { status: null, needs: "all" };
  if (opts.recover || state.bootstrap === undefined) return all;
  // This computer's key was never stored, and no code is shown before it is.
  if (state.done.keychain === undefined) return all;

  const programBefore = state.binary?.sha256;
  const versionBefore = state.binary?.version;
  // One from before cannot ask the hub, and one that is missing asks nobody.
  await program(ctx);
  const settings = await io.fs.readText(paths.config);
  if (settings === null || isSetUp(state)) await writeConfig(ctx);
  const repaired = programBefore !== state.binary?.sha256 || settings !== (await io.fs.readText(paths.config));

  const status = await asked(ctx, !repaired);
  const [from] = [versionBefore, status?.routerVersion].filter((v) => older(v, pkg.version)).sort((a, b) => (older(a, b) ? -1 : 1));
  const known = { status, ...(programBefore === undefined ? {} : { programBefore }), ...(from === undefined ? {} : { from }), ...(repaired ? { repaired } : {}) };
  // The computer that made the hub looks after it.
  if (state.joined) return { ...known, needs: "nothing" };
  if (status?.passkeys?.newest === null) {
    if (state.done.passkey === undefined) return { ...known, needs: "all" };
    throw new SetupError("passkeys_gone", "Nobody can sign in to your hub any more: its last passkey is gone.", TAKE_BACK, { changedNothing: !repaired });
  }
  // Also one that was put back in Cloudflare's dashboard and does not find its files.
  const old = status?.passkeys === undefined || older(status.routerVersion, pkg.version) || status.storage?.wrongDeploy === true;
  // The record may say that this version is there.
  if (old && state.router !== undefined) delete state.router.deployedVersion;
  return { ...known, needs: old || changed(ctx) ? "upload" : "nothing" };
}

// ---- a computer that is set up -----------------------------------------------------------------------------------------

/** A new version of the hub, in its place, after the sign-in. */
async function uploadHub(ctx: Ctx, hub: HubHere): Promise<void> {
  await hubInAccount(ctx);
  await routerHost(ctx);
  await storage(ctx);
  await agentCredential(ctx);
  await flyResources(ctx);
  await deployRouter(ctx);
  await alwaysUseHttps(ctx);
  await waitForRouter(ctx);
  // Silent before: whether it knows this computer shows only now.
  if (hub.status === null && !ctx.dryRun) await asked(ctx, false);
  await flySecrets(ctx);
  await endSignIn(ctx);
}

/** Setup updates the server of its record alone. Each other one that this computer added gets the line that does it (D-620). */
function olderServers({ io, pkg, state }: Ctx, devices: Device[]): void {
  const known = knownServers(state);
  for (const { deviceId, name, appVersion, revokedAt } of devices) {
    const host = known.findLast((s) => s.deviceId === deviceId)?.host;
    if (host === undefined || deviceId === state.own?.deviceId || revokedAt !== null || !older(appVersion ?? undefined, pkg.version)) continue;
    io.out.info(`${oneLine(name)} runs an older version. Update it: \`npx lunafold add ${host}\``);
  }
}

/**
 * All of a run on a computer that is set up: the program, the agent's part for sessions of our own, the hooks, the
 * settings, the background program and the line in the profile, each put right without a word, then the hub and a server
 * from before when this package is newer. One line says that all is there, or the first thing that is not; where the first
 * setup was cut before its last lines, they are the end.
 */
export async function again(ctx: Ctx, hub: HubHere): Promise<number> {
  const { io, opts, paths, pkg, state } = ctx;
  const { out } = io;
  const behind = background(ctx);
  const tool = hub.needs === "nothing" ? undefined : loadTool(behind);
  // It stays where it is: another one that was named is a stop.
  if (opts.folder !== undefined) await chooseFolder(ctx, null);
  // "Add storage", run again.
  if (hub.needs === "nothing") sayMove(ctx);
  if (hub.status !== null) await followServer(ctx, hub.status.devices);
  await machineChoice(ctx);
  if (hub.from !== undefined) out.info(`Updating from ${hub.from} to ${pkg.version}.`);
  const sessions = sessionsOn(ctx);
  const look = sessions ? withKeys(await during(ctx, "Looking at your agents", firstLook(ctx)), io.sys.env) : null;
  const signedOut = signedOutOf(look);
  const signedIn = signedOut !== null && (await agentSignIn(ctx, signedOut));

  const partName = `${FIRST_AGENT.name}'s part`;
  const adapter =
    !sessions ||
    behind
      .start(partName, `${partName} could not be installed.`, async (own) => {
        await tool?.result();
        return acpAdapter(own, hub.programBefore);
      })
      .result()
      .catch(() => false);
  if (hub.needs !== "nothing") {
    out.step("Cloudflare", { n: 1, of: 1 });
    await cloudflareSignIn(ctx, behind);
    await during(ctx, "Getting your hub ready", uploadHub(ctx, hub));
  }
  // The upload can have brought another plan.
  await writeConfig(ctx);
  const hooked = await behind
    .start(`the hooks for ${FIRST_AGENT.name}`, `The hooks for ${FIRST_AGENT.name} could not be installed.`, hooks)
    .result()
    .catch(() => false);

  // What runs is what the hub hears from: a run that was cut can have installed this one without starting it.
  const runs = hub.status?.devices.find((d) => d.deviceId === need(state.bootstrap, "bootstrap").laptopDeviceId)?.appVersion;
  await launchAgent(ctx, { binaryChanged: hub.repaired === true || older(runs ?? undefined, pkg.version) });
  await commandOnPath(ctx);
  if (serverPending(ctx)) {
    // A run that was cut between the dashboard and the server, or a recovery that did not reach it: this one holds no key that
    // could let a server in. `add` does, and says what it needs for that.
    const byAdd = `\`npx lunafold add ${state.own?.host ?? "user@server"}\`.`;
    const next = state.machine?.provider === "own" ? byAdd : "`npx lunafold --recover`. Every other device then has to be connected again.";
    out.warn(`Your server is not set up yet. To go on with it, run ${next}`);
  } else {
    await flyFirstStart(ctx);
    // Its agents take this computer's home, which the hub knows from the program (D-356).
    await ownMachine(ctx);
    await serverSignIn(ctx);
  }
  olderServers(ctx, hub.status?.devices ?? []);

  await behind.finish();
  const online = await helloOf(ctx);
  const facts = { look, signedIn, adapter: (await adapter) || ((await io.npm.which()) === null ? ("no npm" as const) : false), hooks: hooked, online };
  if (state.lastLines !== undefined) {
    await endOfSetup(ctx, facts);
    return 0;
  }
  sayTools(ctx, null);
  const missing = missingOf(ctx, { ...facts, folder: await folderThere(ctx) });
  if (missing !== null) {
    out.fail({ what: `${missing.what[0]?.toUpperCase()}${missing.what.slice(1)}`, fix: missing.next });
    return 0;
  }
  const where = `${tilde(io.sys.home, need(state.folder, "folder").path)}, ${routerUrl(ctx)}`;
  if (hub.needs !== "nothing") out.block("");
  out.success(`${hub.from === undefined ? "Lunafold is set up here" : `Lunafold ${pkg.version} is here`}: ${where}`);
  return 0;
}
