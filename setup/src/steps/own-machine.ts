// Own Linux machine (machine.md §6) through deploy/install.sh: over SSH with the secrets in the stdin stream, or a
// printed one-liner with only the router URL and a single-use enrollment code (auth.md §3). A new release re-runs
// install.sh with only `--image` (SEC-12/S-3): the host keeps its machine.env.
import { join } from "node:path";
import { type Look, lookReader, lookScript } from "../add/facts.ts";
import { awakeOn, type Ctx, persist, routerUrl, sessionsOn } from "../context.ts";
import { DEFAULTS, type DeploymentStatus, type Device, type EnrollmentCodeResponse, type MachineStatus } from "../contract.ts";
import { ApiError, SetupError } from "../errors.ts";
import { devInstallInstructions, type Installer, oneLiner, sshInstallStream } from "../lib/remote-script.ts";
import { withRetry } from "../lib/retry.ts";
import { sha256Hex } from "../lib/tokens.ts";
import { knownServers, whichServer } from "../lib/which-server.ts";
import { oneLine } from "../ui/look.ts";
import { older } from "./again.ts";
import { fmtTime, machineImage, need, routerFor, serverName } from "./common.ts";
import { bigFilesKey } from "./data-key.ts";
import { serverPower } from "./server-power.ts";

/** The packaged copy (`assets/deploy/install.sh`), or the checkout's in dev mode. */
export const installShPath = (ctx: Ctx): string =>
  ctx.opts.dev !== undefined ? join(ctx.opts.dev, "deploy", "install.sh") : join(ctx.pkg.root, "assets", "deploy", "install.sh");

async function installer(ctx: Ctx): Promise<Installer> {
  const path = installShPath(ctx);
  const text = await ctx.io.fs.readText(path);
  if (text === null || !text.startsWith("#!/bin/sh")) {
    throw new SetupError(
      "assets_missing",
      `${path} is missing, so setup cannot install the own machine.`,
      ctx.opts.dev !== undefined ? "Pass the root of a Lunafold checkout to --dev." : "Published packages include it; in a checkout run `npm run package-assets`.",
    );
  }
  return { text, sha256: sha256Hex(text) };
}

/** How install.sh ended for `init` where a job runs in the container: it left that alone (machine.md §6.3). */
const JOB_RUNS = 3;

/**
 * `away`: ssh did not reach the server, and all else goes on without it. A recovery has ended its key by then (auth.md §6), and an
 * update can wait while the hub does not show the server online either (machine.md §6).
 */
async function runOverSsh(ctx: Ctx, host: string, stream: string, update = false): Promise<"done" | "away" | "job_runs"> {
  const r = await ctx.io.ssh.runScript(host, stream);
  if (r.code === 0) return "done";
  if (r.code === JOB_RUNS) return "job_runs";
  // ssh keeps 255 for its own failures (no connection, no login); every other status is install.sh's.
  if (r.code === 255) {
    if (ctx.opts.recover || (update && (await machineView(ctx))?.state !== "ready")) return "away";
    throw new SetupError(
      "ssh_failed",
      `Could not connect to ${host} over SSH (ssh exit 255).`,
      `ssh's own message is above. Check that \`ssh ${host} true\` works from this Mac, then re-run setup.`,
    );
  }
  throw new SetupError(
    "ssh_failed",
    `Installing on ${host} failed (exit ${r.code}).`,
    "Fix the problem shown above and re-run setup; it continues from here.",
  );
}

/** What the server at `host` says of itself. null: nothing, as where ssh would have to ask something. */
async function lookAt(ctx: Ctx, host: string, inst: Installer, image: string): Promise<Look | null> {
  const reader = lookReader();
  reader.read(await ctx.io.ssh.look(host, lookScript(inst.text, routerUrl(ctx), image)));
  return reader.look();
}

/** Whether install.sh gets `--at-home` (power.md §1.3). What the look cannot tell, or was told before, is no question. */
const atHomeOf = async ({ io, paths }: Ctx, look: Look | null): Promise<boolean> =>
  awakeOn({ io })("power") && look !== null && look.at_home !== "yes" && (await io.lunafold.atHome(paths.bin, look.home_ip, look.home_gateway));

/** Prints the command for the host (the release one-liner, or copy instructions in dev mode) and waits for the owner. */
async function printForHost(ctx: Ctx, inst: Installer, args: { image: string; routerUrl?: string; enrollmentCode?: string }): Promise<void> {
  const { io, opts, pkg } = ctx;
  const a = { ...args, sha256: inst.sha256 };
  io.out.block(opts.dev !== undefined ? devInstallInstructions(installShPath(ctx), a) : oneLiner({ ...a, version: pkg.version }));
}

/** The server of the record in setup's words. */
const nameOf = ({ state }: Ctx): string => (state.own?.host !== undefined ? serverName(state.own.host) : (state.machine?.name ?? "Your server"));

/** The record has no server of `own` any more. Those at other addresses stay in it. */
function forget({ state }: Ctx): void {
  const servers = state.servers?.filter(({ host }) => host !== state.own?.host) ?? [];
  if (servers.length > 0) state.servers = servers;
  else delete state.servers;
  state.machine = { provider: "none", name: "No machine" };
  delete state.own;
  delete state.credential;
}

/**
 * Whether the owner removed the server of this computer's record from the hub. Then nothing is installed on it, and the
 * record forgets it (auth.md §6). A record without an id says nothing of that.
 */
export function serverRemoved(ctx: Ctx, devices: Device[]): boolean {
  const { io, state } = ctx;
  const id = state.machine?.provider === "own" ? state.own?.deviceId : undefined;
  if (id === undefined || serversOf(devices).some((d) => d.deviceId === id)) return false;
  io.out.info(`${nameOf(ctx)} is not in your hub any more, so nothing was installed there.`);
  forget(ctx);
  return true;
}

/**
 * The same on a computer that is set up, before anything else. The owner can have added that server again since, on another
 * computer: then it tells its new id at its old address, and the record follows it.
 */
export async function followServer(ctx: Ctx, devices: Device[]): Promise<void> {
  const { machine, own } = ctx.state;
  if (machine?.provider !== "own" || own?.deviceId === undefined) return;
  const servers = serversOf(devices);
  if (own.mode === "ssh" && servers.length > 0 && !servers.some((d) => d.deviceId === own.deviceId)) {
    const look = await lookAt(ctx, need(own.host, "SSH host"), await installer(ctx), machineImage(ctx));
    const its = whichServer(servers, { tells: look?.device ?? "" });
    if (its !== undefined && !elsewhere(ctx, its.deviceId)) {
      own.deviceId = its.deviceId;
      return persist(ctx);
    }
  }
  serverRemoved(ctx, devices);
}

const serversOf = (devices: Device[]): Device[] => devices.filter((d) => d.kind === "machine" && d.revokedAt === null);

/** Whether this computer recorded that id for another address than that of `own`. */
const elsewhere = ({ state }: Ctx, id: string): boolean => knownServers(state).some((s) => s.deviceId === id && s.host !== state.own?.host);

/**
 * Whom a recovery's new code is for: a server's id, "none" for the first server of this hub, or "no code", and then nothing
 * is installed. Only an id says which server one is, never that the hub has one alone (auth.md §6, D-620). A server that was
 * taken over can tell any id, so none that the record speaks against gets a key. A pasted line can tell none first: there the
 * only one of a hub gets it, whose key the recovery has ended, and the line above it names it.
 */
function codeFor(ctx: Ctx, servers: Device[], look: Look | null): string {
  const { io, state, opts } = ctx;
  const own = need(state.own, "own machine settings");
  const tells = look?.device ?? "";
  const its = whichServer(servers, { tells, recorded: own.deviceId });
  const only = own.mode === "oneliner" && own.deviceId === undefined && servers.length === 1 ? servers[0] : undefined;
  const server = its ?? only;
  if (server !== undefined) {
    const { deviceId } = server;
    const name = oneLine(server.name);
    if (its !== undefined && (elsewhere(ctx, deviceId) || (deviceId !== own.deviceId && servers.some((d) => d.deviceId === own.deviceId)))) {
      const why = tells === "" ? `This computer has ${name} at two addresses, and ${nameOf(ctx)} is one` : `The server at ${nameOf(ctx)} says that it is ${name}`;
      io.out.warn(`${why}, so setup cannot be sure which one it is. Nothing was installed there.`);
      return "no code";
    }
    state.own = { ...own, deviceId };
    state.machine = { provider: "own", name };
    return deviceId;
  }
  if (own.deviceId === undefined && servers.length === 0) return "none";
  if (serverRemoved(ctx, servers)) return "no code";
  if (own.mode === "ssh" && look === null && opts.recover) sayNoKey(ctx, `${nameOf(ctx)} does not answer over SSH`, "Once it is on");
  else {
    const which = own.mode === "ssh" ? `which server of your hub ${nameOf(ctx)} is, so nothing was installed there` : "which of your servers it is, so there is no line to paste";
    io.out.info(`Setup cannot tell ${which}. Run \`npx lunafold add ${own.host ?? "user@server"}\`.`);
    forget(ctx);
  }
  return "no code";
}

/** Nothing was installed on this server. `had`: the hub has it, and the recovery has ended its key. */
function sayNoKey(ctx: Ctx, why: string, when: string, had = true): void {
  const add = `run \`npx lunafold add ${need(ctx.state.own?.host, "SSH host")}\`.`;
  ctx.io.out.warn(had ? `${why}, so it did not get its new key.\n${when}, take it off with \`lunafold remove\`, then ${add}` : `${why}, so nothing was installed there.\n${when}, ${add}`);
}

/** The server of the record: its first install, its new key in a recovery, or its update. A recovery names each other one. */
export async function ownMachine(ctx: Ctx): Promise<void> {
  const { io, state, session } = ctx;
  const isOwn = state.machine?.provider === "own";
  if (isOwn && state.done.machineSecrets !== undefined) return upgradeOwnMachine(ctx);
  if (!isOwn && (!session.recovered || state.machine?.provider !== "none")) return;
  const admin = need(session.adminToken, "admin token");
  // The first code of a hub came with it, for its first server. Only a recovery makes one here.
  const asks = session.enrollment === undefined && !ctx.dryRun;
  const servers = asks ? serversOf(await withRetry(io.clock, () => routerFor(ctx).listDevices(admin))) : [];
  const known = knownServers(state);

  const inst = isOwn ? await installer(ctx) : undefined;
  const image = isOwn ? machineImage(ctx) : "";
  const host = isOwn && state.own?.mode === "ssh" ? need(state.own.host, "SSH host") : undefined;
  const look = inst !== undefined && host !== undefined ? await lookAt(ctx, host, inst, image) : null;
  const target = !isOwn ? "no code" : asks ? codeFor(ctx, servers, look) : "none";
  for (const { deviceId, name } of servers) {
    const address = known.find((s) => s.deviceId === deviceId)?.host ?? "user@server";
    if (deviceId !== target) io.out.info(`${oneLine(name)} lost its key. Take it off with \`lunafold remove\`, then run \`npx lunafold add ${address}\`.`);
  }
  await persist(ctx);
  if (target === "no code" || inst === undefined) return;

  const { name } = need(state.machine, "machine choice");
  const deviceId = target === "none" ? undefined : target;
  // A code lets it reach the hub. In the list of machines it comes by the owner's yes alone (contracts/trust.md §17).
  const byYes = `${name} gets your files after your yes. Run \`npx lunafold add ${host ?? "user@server"}\`.`;
  let enrollment: EnrollmentCodeResponse;
  try {
    enrollment =
      session.enrollment ??
      (await withRetry(io.clock, () => routerFor(ctx).createEnrollmentCode(admin, { kind: "machine", name, ...(deviceId !== undefined && { deviceId }) })));
  } catch (e) {
    // A hub with a list gives no code any more (§10.2).
    if (!(e instanceof ApiError) || e.status !== 403) throw e;
    io.out.info(byYes);
    return;
  }
  if (enrollment.deviceId !== undefined && enrollment.deviceId !== deviceId) {
    // The hub had none when setup asked for its servers. This code would give that one's place to another.
    const add = `npx lunafold add ${state.own?.host ?? "user@server"}`;
    io.out.warn(`Another server came into your hub meanwhile, so nothing was installed on ${nameOf(ctx)}.\nTo add it, run \`${add}\`.`);
    return;
  }
  const url = routerUrl(ctx);
  const own = need(state.own, "own machine settings");
  // Its runner that is online now is replaced by this install.
  const replaced = (await machineView(ctx))?.state === "ready";
  if (host !== undefined) {
    const { apiKey } = session;
    io.out.info(`Installing the machine on ${host} over SSH with install.sh (Docker image ${image}).`);
    const stream = sshInstallStream(inst, image, { routerUrl: url, enrollmentCode: enrollment.code, apiKey }, await atHomeOf(ctx, look));
    const ended = await runOverSsh(ctx, host, stream);
    if (ended !== "done") {
      if (ended === "away") sayNoKey(ctx, `${serverName(host)} does not answer over SSH`, "Once it is on");
      else sayNoKey(ctx, `A job runs or waits on ${serverName(host)}`, "Once it has ended", deviceId !== undefined);
      return;
    }
    if (apiKey !== undefined) {
      state.credential = { kind: "api_key", setAt: io.clock.now() };
      delete own.signIn;
      delete session.apiKey;
    } else if (session.claudePlan || own.signIn !== undefined) own.signIn = "wanted";
    // Else the server keeps the key it has: a reinstall after `--recover`.
  } else {
    io.out.info(`Run this on ${deviceId === undefined ? "your Linux machine" : name}:`);
    await printForHost(ctx, inst, { image, routerUrl: url, enrollmentCode: enrollment.code });
    io.out.info(`The code in it works once and expires ${fmtTime(enrollment.expiresAt)}.`);
    await io.prompt.pause("Press Enter after the command has finished on the machine.");
  }
  delete session.enrollment;
  state.own = { ...own, image, onlineAt: undefined, deviceId }; // a new server has a new id: `waitOnline` learns it
  state.machine = { provider: "own", name, ...(deviceId === undefined && { bySetup: true }) };
  state.done.machineSecrets = io.clock.now();
  await persist(ctx);
  if (await waitOnline(ctx, replaced, enrollment.expiresAt)) await isOnline(ctx, "Own machine installed and online.");
  io.out.info(byYes);
}

/** Says so. Then the server gets the key for big files. */
async function isOnline(ctx: Ctx, says: string): Promise<void> {
  const { io, state } = ctx;
  io.out.success(says);
  const { mode, host } = need(state.own, "own machine settings");
  if (mode !== "ssh" || host === undefined) return;
  await bigFilesKey(ctx, "installed");
}

/**
 * What the server of the record says of itself now. Its id is the newest word: the address can belong to another one since, and
 * the record can have no id yet. `gone`: the hub does not have that one, so the record forgot it. One that is on its way to
 * the hub still tells the id that it had before.
 */
async function lookAgain(ctx: Ctx, host: string, inst: Installer, image: string): Promise<Look | null | "gone"> {
  const look = await lookAt(ctx, host, inst, image);
  const status = await hubNow(ctx);
  if (look === null || look.device === "" || status === null) return look;
  if (look.who === "connecting" && !serversOf(status.devices).some((d) => d.deviceId === look.device)) return look;
  need(ctx.state.own, "own machine settings").deviceId = look.device;
  const gone = serverRemoved(ctx, status.devices);
  await persist(ctx);
  return gone ? "gone" : look;
}

/** machine.md §6 upgrade: install.sh again with only `--image`; no secret travels. */
async function upgradeOwnMachine(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const own = need(state.own, "own machine settings");
  const image = machineImage(ctx);
  const inst = await installer(ctx);
  const host = own.mode === "ssh" ? need(own.host, "SSH host") : undefined;
  let look = host !== undefined && own.deviceId === undefined ? await lookAgain(ctx, host, inst, image) : undefined;
  if (look === "gone") return;
  if (own.image === image && own.onlineAt !== undefined) return bigFilesKey(ctx, "missing");
  const name = nameOf(ctx);
  const power = await powerOf(ctx);
  if (power !== null) {
    if (own.image !== image) io.out.info(`${name} ${power}. It gets this version the next time setup runs while it is on.`);
    return;
  }
  if (own.image === image) {
    // Installed or updated by a run that did not see it come online: look again (D-339).
    if (await waitOnline(ctx, false)) await isOnline(ctx, "Own machine online.");
    return;
  }
  if (host !== undefined) {
    if (look === undefined) look = await lookAgain(ctx, host, inst, image);
    if (look === "gone") return;
    io.out.info(`Updating the machine on ${host} to ${image} over SSH.`);
    const ended = await runOverSsh(ctx, host, sshInstallStream(inst, image, undefined, await atHomeOf(ctx, look)), true);
    if (ended !== "done") {
      io.out.info(
        ended === "away"
          ? `${name} does not answer over SSH. It gets this version the next time setup runs while it is on.`
          : `A job runs or waits on ${name}. It gets this version the next time setup runs after that.`,
      );
      return persist(ctx);
    }
    if (own.signIn !== undefined) own.signIn = "wanted";
    state.own = { ...own, image, onlineAt: undefined };
    await persist(ctx);
    if (!(await waitOnline(ctx, true))) return;
  } else {
    // A checkout has no version of its own to compare.
    const compares = ctx.opts.dev === undefined;
    const there = compares && (await runsThis(ctx));
    if (!there) {
      io.out.info(`Update your Linux machine to ${image}: run this on it (it keeps the machine's settings):`);
      await printForHost(ctx, inst, { image });
      await io.prompt.pause("Press Enter after the command has finished on the machine.");
    }
    state.own = { ...own, onlineAt: undefined };
    await persist(ctx);
    if (!(await waitOnline(ctx, !there))) return;
    // Setup does not see how the line ended there, as with a job that runs: only the hub can say that it did its work.
    if (compares && !(await runsThis(ctx))) {
      io.out.info(`${name} still runs its older version: what the line said there tells why. Setup shows it again the next time it runs.`);
      return;
    }
    state.own = { ...need(state.own, "own machine settings"), image };
    await persist(ctx);
  }
  await isOnline(ctx, `Own machine updated to ${image} and online.`);
}

/** The hub shows the server of the record with the version of this package. */
async function runsThis(ctx: Ctx): Promise<boolean> {
  const version = ownServer(ctx, await hubNow(ctx))?.appVersion;
  return typeof version === "string" && !older(version, ctx.pkg.version);
}

/** How often setup asks the router while it waits for the machine. */
const ONLINE_POLL_MS = 2000;

/** What keeps setup away from the server now, in words, or null. It waits for one that starts. */
async function powerOf(ctx: Ctx): Promise<string | null> {
  const { clock } = ctx.io;
  const end = clock.now() + DEFAULTS.setupOwnMachineOnlineMs;
  for (;;) {
    const view = await machineView(ctx);
    const next = serverPower(view);
    if (next === "go") return null;
    if (next === "leave") return view?.power?.state === "stopping" ? "is stopping" : "is off";
    if (clock.now() >= end) return "is still starting";
    await clock.sleep(ONLINE_POLL_MS);
  }
}

/** What the hub says now, with this computer's token. null: no answer. */
async function hubNow({ io, paths }: Ctx): Promise<DeploymentStatus | null> {
  const status = await io.look.hub(paths.bin).catch(() => null);
  return typeof status === "object" ? status : null;
}

/**
 * The server of the record in what the hub says, by its id: what another one does says nothing about it (D-620). Nothing may have
 * told the id of one that a code of setup itself brought in. It is the only one without `addedVia` then, which every add leaves
 * (files-api.md §12). No key goes by that (`codeFor`).
 */
function ownServer({ state }: Ctx, status: DeploymentStatus | null): Device | undefined {
  const servers = serversOf(status?.devices ?? []);
  const id = state.own?.deviceId;
  if (id !== undefined || state.machine?.bySetup !== true) return servers.find((d) => d.deviceId === id);
  const [its, ...more] = servers.filter((d) => d.addedVia === undefined);
  return more.length === 0 ? its : undefined;
}

/** Its state and its power. */
async function machineView(ctx: Ctx): Promise<MachineStatus | null> {
  const status = await hubNow(ctx);
  const its = ownServer(ctx, status);
  return status?.machines?.find((m) => m.deviceId === its?.deviceId) ?? null;
}

/**
 * D-339: setup says the machine is installed or updated only once the router shows it online, after waiting at most
 * setupOwnMachineOnlineMs. A runner the update replaced still counts as online for wsCloseGraceMs after it left
 * (modes.md §8), so after an update only a later `ready` is the new runner's. When the machine does not come online
 * setup says what the router shows and the one thing to do, and records it as not seen online: the next run looks
 * again. It returns whether the machine came online (recorded in state.own.onlineAt). A server whose id setup does not know
 * tells it over SSH. After a pasted line, or where ssh would have to ask something, `ownServer` can know it. Its id is written
 * down then, and where nothing says which one it is, the wait ends at once.
 */
async function waitOnline(ctx: Ctx, replaced: boolean, codeExpiresAt?: number): Promise<boolean> {
  const { io, state } = ctx;
  const own = need(state.own, "own machine settings");
  const start = io.clock.now();
  const counts = start + (replaced ? DEFAULTS.wsCloseGraceMs : 0);
  const minutes = `${Math.round(DEFAULTS.setupOwnMachineOnlineMs / 60_000)} minutes`;
  io.out.info(`Waiting for the machine to come online in Lunafold (at most ${minutes}).`);
  if (ctx.dryRun) {
    state.own = { ...own, onlineAt: start };
    return true;
  }
  let status: DeploymentStatus | null = null;
  let seen: MachineStatus | undefined;
  let unclear = false;
  let unread = 0;
  for (;;) {
    status = await hubNow(ctx);
    const { devices = [], machines = [] } = status ?? {};
    let its = ownServer(ctx, status);
    const now = io.clock.now();
    if (own.deviceId === undefined && now >= counts && machines.some((m) => m.state === "ready")) {
      const look = own.mode === "ssh" ? await lookAt(ctx, need(own.host, "SSH host"), await installer(ctx), machineImage(ctx)) : null;
      its = whichServer(serversOf(devices), { tells: look?.device ?? "", recorded: its?.deviceId });
      // One whose code was used just now can be on its way in.
      unclear = !look?.device && its === undefined && codeExpiresAt === undefined;
    }
    seen = machines.find((m) => m.deviceId === its?.deviceId);
    if (seen?.state === "ready" && now >= counts) {
      state.own = { ...own, onlineAt: now, deviceId: its?.deviceId };
      await persist(ctx);
      return true;
    }
    unread = status === null ? unread + 1 : 0;
    if (unread >= 3 || unclear || now - start >= DEFAULTS.setupOwnMachineOnlineMs) break;
    await io.clock.sleep(ONLINE_POLL_MS);
  }
  const where = own.mode === "ssh" && own.host !== undefined ? `the machine on ${own.host}` : "the machine";
  const logs = "`docker logs --tail 20 lunafold-machine` (`sudo docker logs ...` when your user may not use Docker)";
  const reach = `the server cannot reach ${routerUrl(ctx)} over HTTPS (port 443 out)`;
  const later = `It comes online by itself once it can${codeExpiresAt !== undefined ? ` (its enrollment code works until ${fmtTime(codeExpiresAt)})` : ""}; \`npx lunafold init\` looks again.`;
  if (unclear) {
    const todo = own.host === undefined ? "look at your dashboard, which shows whether it is online" : `run \`npx lunafold add ${own.host}\`, which asks that server`;
    io.out.warn(`Setup cannot tell which server of your hub is ${where}.\nThe one thing to do: ${todo}.`);
    return false;
  }
  if (status === null) {
    io.out.warn(
      `Setup could not ask your router whether ${where} is online.\n` +
        `The one thing to do: look at the web page, or run \`lunafold machine\`, in a minute; if it is not online, run ${logs} on the server.`,
    );
    return false;
  }
  const shows = seen === undefined ? "has not seen it enroll" : `shows it ${seen.state}`;
  const first = `${where[0]?.toUpperCase()}${where.slice(1)} is not online after ${minutes}: the router ${shows}.`;
  // Setup cannot see how the pasted line ended on the server; over SSH it saw install.sh finish.
  const todo =
    own.mode === "oneliner"
      ? `The one thing to do: if the line you ran on the server stopped with an error, fix what it said and run the line again; else run ${logs} there and fix what its last lines say. Most often ${reach}.`
      : `The one thing to do: on the server, run ${logs} and fix what its last lines say. Most often ${reach}.`;
  io.out.warn(`${first}\n${todo}\n${later}`);
  return false;
}

/**
 * Claude's own sign-in on a server over SSH (D-355, agents.md §3.10), once a passkey exists, for sessions of our own: the installed lunafold
 * opens it on this terminal, or finds that the server needs none, and setup learns only from its exit status whether
 * Claude can work there. After an update it looks again, so that a login that did not survive is found while the owner
 * is here. A server that still has a pasted token is asked about first, and keeps it until a sign-in is confirmed. A
 * sign-in that did not happen never fails setup: a line names the command, and the next run offers it again.
 */
export async function serverSignIn(ctx: Ctx): Promise<void> {
  if (!sessionsOn(ctx)) return;
  const { io, state, session } = ctx;
  const own = state.own;
  if (state.machine?.provider !== "own" || own?.mode !== "ssh" || own.host === undefined || state.done.machineSecrets === undefined) return;
  const pasted = own.signIn === undefined && state.credential?.kind === "oauth";
  if (own.signIn !== "wanted" && !pasted) return;
  const server = serverName(own.host);
  const command = `lunafold agent login claude --on ${own.host}`;
  // A server that is not online cannot sign in yet; setup has said what to do about it.
  const view = await machineView(ctx);
  const online = serverPower(view) === "go" && (own.onlineAt !== undefined || view?.state === "ready");
  if (pasted) {
    if (!online || !io.prompt.interactive) return;
    if (!(await io.prompt.confirm(`${server} still uses the Claude token you pasted. Sign in to Claude there now, with your plan?`, true))) {
      io.out.info(`To sign it in later, run \`${command}\`.`);
      return;
    }
  }
  if (online) {
    io.out.step(`Sign in to Claude on ${server}`);
    // An API key that the owner gave the server later stays, unless he chose his plan just now.
    if (await io.lunafold.agentLogin(ctx.paths.bin, own.host, session.claudePlan !== true)) {
      own.signIn = "confirmed";
      delete state.credential;
      await persist(ctx);
      return;
    }
  }
  io.out.info(`Claude is not signed in on ${server} yet. Sign in later: \`${command}\``);
}
