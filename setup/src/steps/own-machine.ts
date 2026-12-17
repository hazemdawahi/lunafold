// Own Linux machine (machine.md §6) through deploy/install.sh: over SSH with the secrets in the stdin stream, or a
// printed one-liner with only the router URL and a single-use enrollment code (auth.md §3). A new release re-runs
// install.sh with only `--image` (SEC-12/S-3): the host keeps its machine.env.
import { join } from "node:path";
import { type Ctx, persist, routerUrl } from "../context.ts";
import { SetupError } from "../errors.ts";
import { devInstallInstructions, type Installer, oneLiner, sshInstallStream } from "../lib/remote-script.ts";
import { sha256Hex } from "../lib/tokens.ts";
import { fmtTime, machineImage, need, routerFor } from "./common.ts";
import { askAgentCredential } from "./machine-choice.ts";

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

async function runOverSsh(ctx: Ctx, host: string, stream: string): Promise<void> {
  const r = await ctx.io.ssh.runScript(host, stream);
  if (r.code !== 0) {
    throw new SetupError(
      "ssh_failed",
      `Installing on ${host} failed (exit ${r.code}).`,
      "Fix the problem shown above and re-run setup; it continues from here.",
    );
  }
}

/** Prints the command for the host (the release one-liner, or copy instructions in dev mode) and waits for the owner. */
async function printForHost(ctx: Ctx, inst: Installer, args: { image: string; routerUrl?: string; enrollmentCode?: string }): Promise<void> {
  const { io, opts, pkg } = ctx;
  const a = { ...args, sha256: inst.sha256 };
  io.out.block(opts.dev !== undefined ? devInstallInstructions(installShPath(ctx), a) : oneLiner({ ...a, version: pkg.version }));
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
  if (own.mode === "ssh") {
    const host = need(own.host, "SSH host");
    // A reinstall after a takeover ("Is this you?" → no) comes after the first install dropped the credential.
    const credential = session.agentCredential ?? (await askAgentCredential(ctx));
    const now = io.clock.now();
    io.out.info(`Installing the machine on ${host} over SSH with install.sh (Docker image ${image}).`);
    await runOverSsh(ctx, host, sshInstallStream(inst, image, { routerUrl: url, enrollmentCode: enrollment.code, credential, credentialSetAt: now }));
    state.credential = { kind: credential.kind, setAt: now };
    delete session.agentCredential;
  } else {
    io.out.info("Run this on your Linux machine (install.sh asks for the Claude credential there):");
    await printForHost(ctx, inst, { image, routerUrl: url, enrollmentCode: enrollment.code });
    io.out.info(`The code in it works once and expires ${fmtTime(enrollment.expiresAt)}.`);
    await io.prompt.pause("Press Enter after the command has finished on the machine.");
  }
  delete session.enrollment;
  state.own = { ...own, image };
  state.done.machineSecrets = io.clock.now();
  await persist(ctx);
  io.out.success("Own machine installed.");
}

/** machine.md §6 upgrade: install.sh again with only `--image`; no secret travels. */
async function upgradeOwnMachine(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const own = need(state.own, "own machine settings");
  const image = machineImage(ctx);
  if (own.image === image) return;
  const inst = await installer(ctx);
  if (own.mode === "ssh") {
    const host = need(own.host, "SSH host");
    io.out.info(`Updating the machine on ${host} to ${image} over SSH.`);
    await runOverSsh(ctx, host, sshInstallStream(inst, image));
  } else {
    io.out.info(`Update your Linux machine to ${image}: run this on it (it keeps the machine's settings):`);
    await printForHost(ctx, inst, { image });
    await io.prompt.pause("Press Enter after the command has finished on the machine.");
  }
  state.own = { ...own, image };
  await persist(ctx);
  io.out.success(`Own machine updated to ${image}.`);
}
