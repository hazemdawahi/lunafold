// `npx lunafold@<version> init` (DESIGN §12, architecture.md §3.5): every step is idempotent and records its
// progress in setup-state.json, so a re-run picks up where a run stopped.
import type { Ctx } from "../context.ts";
import { SetupError } from "../errors.ts";
import { removeStaleTempDirs } from "../lib/temp.ts";
import { appPassword, passkey } from "./passkey.ts";
import { bootstrapOrRecover, recoverDeployment } from "./bootstrap.ts";
import { storage } from "./bucket.ts";
import { cloudflareSignIn, endLeftSignIns, endSignIn } from "./cloudflare.ts";
import { installBinary } from "./binary.ts";
import { alwaysUseHttps, checkRouterVersion, deployRouter, waitForRouter } from "./deploy.ts";
import { commandOnPath, doctor, flyLogout, summary } from "./finish.ts";
import { flyFirstStart, flyResources, flySecrets } from "./fly.ts";
import { chooseFolder } from "./folder.ts";
import { acpAdapter, hooks, keychain, launchAgent, writeConfig } from "./laptop.ts";
import { agentCredential, machineChoice } from "./machine-choice.ts";
import { claudeSignIn, ownMachine } from "./own-machine.ts";
import { acquireLock, checkPlatform, preflight } from "./preflight.ts";
import { hubInAccount, hubOfThisComputer, routerHost } from "./router-host.ts";

export async function runInit(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  if (ctx.dryRun) io.out.warn("Dry run: every step is printed, nothing is changed or contacted.");
  if (ctx.opts.recover) io.out.warn("This takes your hub back: every other device, browser and file app has to sign in again.");
  checkPlatform(ctx);
  await io.fs.mkdir(ctx.paths.dir, 0o700);
  const unlock = ctx.dryRun ? null : await acquireLock(ctx);
  let finished = false;
  try {
    io.out.step("Checking this Mac");
    await preflight(ctx);
    await endLeftSignIns(ctx);
    const binaryBefore = ctx.state.binary?.sha256;

    io.out.step("1. Folder");
    await chooseFolder(ctx);

    io.out.step("2. Cloudflare");
    await hubOfThisComputer(ctx);
    await cloudflareSignIn(ctx);
    // Nothing is made in the account before these two have looked at it.
    await hubInAccount(ctx);
    await storage(ctx);
    await routerHost(ctx);

    io.out.step("3. Cloud machine");
    await machineChoice(ctx);
    await agentCredential(ctx);
    await flyResources(ctx);

    io.out.step("Laptop app");
    await installBinary(ctx);
    const binaryChanged = ctx.state.binary?.sha256 !== binaryBefore;
    await acpAdapter(ctx, binaryBefore);

    io.out.step("Your hub");
    await deployRouter(ctx);
    await alwaysUseHttps(ctx);
    await waitForRouter(ctx);
    await bootstrapOrRecover(ctx);
    await checkRouterVersion(ctx);

    const afterBootstrap = async (restart: boolean) => {
      await keychain(ctx);
      await flySecrets(ctx);
      await writeConfig(ctx);
      await hooks(ctx);
      await launchAgent(ctx, { binaryChanged: binaryChanged || restart });
      await flyFirstStart(ctx);
      // After the daemon: the router then knows this Mac's home, which the server's agents take from its first start on
      // (D-356).
      await ownMachine(ctx);
    };
    io.out.step("This Mac and the machine");
    await afterBootstrap(false);

    await passkey(ctx, async () => {
      await recoverDeployment(ctx);
      await afterBootstrap(true);
    });
    // Nothing after this needs the account: a takeover, which `passkey` runs, was the last.
    await endSignIn(ctx);
    io.out.step("7. App password (optional)");
    await appPassword(ctx);

    await commandOnPath(ctx);
    await flyLogout(ctx);
    await claudeSignIn(ctx);
    finished = true;
    await doctor(ctx);
    summary(ctx);
  } finally {
    // A failed run still offers the logout of a login it made (D-130).
    if (!finished) await flyLogout(ctx).catch(() => undefined);
    if (!ctx.dryRun) {
      await removeStaleTempDirs(io.fs, io.sys.tmpdir, io.sys.uid);
      await unlock?.();
    }
  }
}

/**
 * `init --adapter` (`lunafold setup --adapter`, doctor's fix, agents.md §2.1): only Claude's ACP adapter (npm and its
 * registry), under the setup lock; no question, no other step, nothing else installed or restarted. The daemon needs no
 * restart: it looks for the adapter at each session start, and doctor reads its version from disk.
 */
export async function runAdapter(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  if (ctx.dryRun) io.out.warn("Dry run: every step is printed, nothing is changed or contacted.");
  checkPlatform(ctx);
  await io.fs.mkdir(ctx.paths.dir, 0o700);
  const unlock = ctx.dryRun ? null : await acquireLock(ctx);
  try {
    await preflight(ctx);
    await endLeftSignIns(ctx);
    if (!(await acpAdapter(ctx, ctx.state.binary?.sha256))) {
      throw new SetupError("adapter_not_installed", "Claude's ACP adapter is not installed.", "do what the warning above says, then run `lunafold setup --adapter` again.");
    }
  } finally {
    if (!ctx.dryRun) {
      await removeStaleTempDirs(io.fs, io.sys.tmpdir, io.sys.uid);
      await unlock?.();
    }
  }
}
