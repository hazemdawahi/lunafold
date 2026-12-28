// Own Linux machine (machine.md §6) through deploy/install.sh: over SSH with the secrets in the stdin stream, or a
// printed one-liner with only the router URL and a single-use enrollment code (auth.md §3). A new release re-runs
// install.sh with only `--image` (SEC-12/S-3): the host keeps its machine.env.
import { join } from "node:path";
import { lookReader, lookScript } from "../add/facts.ts";
import { type Ctx, persist, routerUrl, sessionsOn } from "../context.ts";
import { DEFAULTS, type Device, type MachineStatus } from "../contract.ts";
import { SetupError } from "../errors.ts";
import { devInstallInstructions, type Installer, oneLiner, sshInstallStream } from "../lib/remote-script.ts";
import { sha256Hex } from "../lib/tokens.ts";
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

/** false: a recovery did not reach the server, whose key it has ended. All else goes on without it (auth.md §6). */
async function runOverSsh(ctx: Ctx, host: string, stream: string): Promise<boolean> {
  const r = await ctx.io.ssh.runScript(host, stream);
  if (r.code === 0) return true;
  // ssh keeps 255 for its own failures (no connection, no login); every other status is install.sh's.
  if (r.code === 255) {
    if (ctx.opts.recover) return false;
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

/** Whether install.sh gets `--at-home` (power.md §1.3). What the look cannot tell, or was told before, is no question. */
async function atHomeOf(ctx: Ctx, host: string, inst: Installer, image: string): Promise<boolean> {
  const { io, paths } = ctx;
  const reader = lookReader();
  reader.read(await io.ssh.look(host, lookScript(inst.text, routerUrl(ctx), image)));
  const look = reader.look();
  return look !== null && look.at_home !== "yes" && (await io.lunafold.atHome(paths.bin, look.home_ip, look.home_gateway));
}

/** Prints the command for the host (the release one-liner, or copy instructions in dev mode) and waits for the owner. */
async function printForHost(ctx: Ctx, inst: Installer, args: { image: string; routerUrl?: string; enrollmentCode?: string }): Promise<void> {
  const { io, opts, pkg } = ctx;
  const a = { ...args, sha256: inst.sha256 };
  io.out.block(opts.dev !== undefined ? devInstallInstructions(installShPath(ctx), a) : oneLiner({ ...a, version: pkg.version }));
}

/**
 * Whether the owner removed the server of this computer's record from the hub, where another one may have its place now.
 * Then nothing is installed on it, and the record forgets it (auth.md §6). A record of an earlier version has no id.
 */
export function serverRemoved({ io, state }: Ctx, devices: Device[]): boolean {
  const own = state.machine?.provider === "own" ? state.own : undefined;
  if (own?.host === undefined || own.deviceId === undefined) return false;
  if (devices.some((d) => d.deviceId === own.deviceId && d.revokedAt === null)) return false;
  io.out.info(`${serverName(own.host)} is not in your hub any more, so nothing was installed there.`);
  state.machine = { provider: "none", name: "No machine" };
  delete state.own;
  delete state.credential;
  return true;
}

export async function ownMachine(ctx: Ctx): Promise<void> {
  const { state } = ctx;
  if (state.machine?.provider !== "own") return;
  if (state.done.machineSecrets !== undefined) return upgradeOwnMachine(ctx);
  const { io, session } = ctx;
  let enrollment = session.enrollment;
  if (enrollment === undefined) {
    const admin = need(session.adminToken, "admin token");
    const r = await routerFor(ctx).createEnrollmentCode(admin, { kind: "machine", name: need(state.machine.name, "machine name") });
    enrollment = { code: r.code, expiresAt: r.expiresAt };
  }
  const image = machineImage(ctx);
  const url = routerUrl(ctx);
  const own = need(state.own, "own machine settings");
  const inst = await installer(ctx);
  // A runner online now (a machine installed before, on this server or another) is replaced by this install.
  const replaced = (await machineView(ctx))?.state === "ready";
  if (own.mode === "ssh") {
    const host = need(own.host, "SSH host");
    const { apiKey } = session;
    io.out.info(`Installing the machine on ${host} over SSH with install.sh (Docker image ${image}).`);
    const stream = sshInstallStream(inst, image, { routerUrl: url, enrollmentCode: enrollment.code, apiKey }, await atHomeOf(ctx, host, inst, image));
    if (!(await runOverSsh(ctx, host, stream))) {
      const next = `Once it is on, remove it on your dashboard, then run \`npx lunafold add ${host}\`.`;
      return io.out.warn(`${serverName(host)} does not answer over SSH, so it did not get its new key.\n${next}`);
    }
    if (apiKey !== undefined) {
      state.credential = { kind: "api_key", setAt: io.clock.now() };
      delete own.signIn;
      delete session.apiKey;
    } else if (session.claudePlan || own.signIn !== undefined) own.signIn = "wanted";
    // Else the server keeps the key it has: a reinstall after `--recover`.
  } else {
    io.out.info("Run this on your Linux machine:");
    await printForHost(ctx, inst, { image, routerUrl: url, enrollmentCode: enrollment.code });
    io.out.info(`The code in it works once and expires ${fmtTime(enrollment.expiresAt)}.`);
    await io.prompt.pause("Press Enter after the command has finished on the machine.");
  }
  delete session.enrollment;
  state.own = { ...own, image, onlineAt: undefined, deviceId: undefined }; // the server has a new id: `waitOnline` learns it
  state.done.machineSecrets = io.clock.now();
  await persist(ctx);
  if (await waitOnline(ctx, replaced, enrollment.expiresAt)) await isOnline(ctx, "Own machine installed and online.");
}

/**
 * Says so, and has this computer read the server's key over the SSH that just worked: it then seals the owner's .env
 * values for a key that the router had no part in (values.md §3.3). Without it the owner's yes vouches for the key, so
 * a failure stops nothing. Then the server gets the key for big files.
 */
async function isOnline(ctx: Ctx, says: string): Promise<void> {
  const { io, state, paths } = ctx;
  io.out.success(says);
  const { mode, host } = need(state.own, "own machine settings");
  if (mode !== "ssh" || host === undefined) return;
  if (!(await io.lunafold.valuesTrust(paths.bin, host))) {
    io.out.info(`This computer could not read the key of ${serverName(host)}, which it seals your .env values for. To try again: \`lunafold values trust --ssh ${host}\`.`);
  }
  await bigFilesKey(ctx, "installed");
}

/** machine.md §6 upgrade: install.sh again with only `--image`; no secret travels. */
async function upgradeOwnMachine(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const own = need(state.own, "own machine settings");
  const image = machineImage(ctx);
  if (own.image === image && own.onlineAt !== undefined) return bigFilesKey(ctx, "missing");
  const power = await powerOf(ctx);
  if (power !== null) {
    const name = own.host !== undefined ? serverName(own.host) : (state.machine?.name ?? "Your server");
    if (own.image !== image) io.out.info(`${name} ${power}. It gets this version the next time setup runs while it is on.`);
    return;
  }
  if (own.image === image) {
    // Installed or updated by a run that did not see it come online: look again (D-339).
    if (own.onlineAt === undefined && (await waitOnline(ctx, false))) await isOnline(ctx, "Own machine online.");
    return;
  }
  const inst = await installer(ctx);
  if (own.mode === "ssh") {
    const host = need(own.host, "SSH host");
    io.out.info(`Updating the machine on ${host} to ${image} over SSH.`);
    await runOverSsh(ctx, host, sshInstallStream(inst, image, undefined, await atHomeOf(ctx, host, inst, image)));
    if (own.signIn !== undefined) own.signIn = "wanted";
  } else {
    io.out.info(`Update your Linux machine to ${image}: run this on it (it keeps the machine's settings):`);
    await printForHost(ctx, inst, { image });
    await io.prompt.pause("Press Enter after the command has finished on the machine.");
  }
  state.own = { ...own, image, onlineAt: undefined };
  await persist(ctx);
  if (await waitOnline(ctx, true)) await isOnline(ctx, `Own machine updated to ${image} and online.`);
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

/**
 * The machine as the router sees it (GET /v1/machine): with this run's admin token, or in a run without one (an
 * update) through `lunafold machine status --json` with this Mac's device token. null when neither answers.
 */
async function machineView(ctx: Ctx): Promise<MachineStatus | null> {
  const { io, session } = ctx;
  try {
    if (session.adminToken !== undefined) return await routerFor(ctx).machine(session.adminToken);
    return await io.lunafold.machineStatus(ctx.paths.bin);
  } catch {
    return null;
  }
}

/**
 * D-339: setup says the machine is installed or updated only once the router shows it online, after waiting at most
 * setupOwnMachineOnlineMs. A runner the update replaced still counts as online for wsCloseGraceMs after it left
 * (modes.md §8), so after an update only a later `ready` is the new runner's. When the machine does not come online
 * setup says what the router shows and the one thing to do, and records it as not seen online: the next run looks
 * again. It returns whether the machine came online (recorded in state.own.onlineAt).
 */
async function waitOnline(ctx: Ctx, replaced: boolean, codeExpiresAt?: number): Promise<boolean> {
  const { io, state } = ctx;
  const own = need(state.own, "own machine settings");
  const start = io.clock.now();
  const counts = start + (replaced ? DEFAULTS.wsCloseGraceMs : 0);
  const minutes = `${Math.round(DEFAULTS.setupOwnMachineOnlineMs / 60_000)} minutes`;
  io.out.info(`Waiting for the machine to come online in Lunafold (at most ${minutes}).`);
  let seen: MachineStatus | null = null;
  let unread = 0;
  for (;;) {
    seen = await machineView(ctx);
    const now = io.clock.now();
    if (seen?.state === "ready" && now >= counts) {
      state.own = { ...own, onlineAt: now, ...(seen.deviceId !== null && { deviceId: seen.deviceId }) };
      await persist(ctx);
      return true;
    }
    unread = seen === null ? unread + 1 : 0;
    if (unread >= 3 || now - start >= DEFAULTS.setupOwnMachineOnlineMs) break;
    await io.clock.sleep(ONLINE_POLL_MS);
  }
  const where = own.mode === "ssh" && own.host !== undefined ? `the machine on ${own.host}` : "the machine";
  const logs = "`docker logs --tail 20 lunafold-machine` (`sudo docker logs ...` when your user may not use Docker)";
  const reach = `the server cannot reach ${routerUrl(ctx)} over HTTPS (port 443 out)`;
  const later = `It comes online by itself once it can${codeExpiresAt !== undefined ? ` (its enrollment code works until ${fmtTime(codeExpiresAt)})` : ""}; \`npx lunafold init\` looks again.`;
  if (seen === null) {
    io.out.warn(
      `Setup could not ask your router whether ${where} is online.\n` +
        `The one thing to do: look at the web page, or run \`lunafold machine\`, in a minute; if it is not online, run ${logs} on the server.`,
    );
    return false;
  }
  const shows = seen.state === "not_configured" ? "has not seen it enroll" : `shows it ${seen.state}`;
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
