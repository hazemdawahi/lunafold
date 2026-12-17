// `npx lunafold uninstall`: removes Lunafold from this Mac. Cloud resources hold the owner's files and history, so
// setup only prints how to delete them.
import { LAUNCHD_LABEL, OWN_CONTAINER_NAME, OWN_VOLUME_NAME } from "../constants.ts";
import { KEYCHAIN } from "../constants-keychain.ts";
import type { Ctx } from "../context.ts";
import { loadState } from "../state.ts";
import { checkPlatform } from "./preflight.ts";

export async function runUninstall(ctx: Ctx): Promise<void> {
  const { io, paths, opts } = ctx;
  checkPlatform(ctx);
  const state = await loadState(io.fs, paths.state).catch(() => null);
  io.out.step("Remove Lunafold from this Mac");
  const what = opts.purge ? "the daemon, the hooks, the binary and all of ~/.lunafold" : "the daemon, the hooks and the binary";
  if (!(await io.prompt.confirm(`Remove ${what}? Your folder and the cloud copy stay.`, false))) return;

  await io.launchd.bootout(LAUNCHD_LABEL);
  await io.fs.remove(paths.plist);
  io.out.success("Stopped the daemon and removed the launchd agent.");

  if ((await io.fs.stat(paths.bin))?.isFile === true) {
    try {
      await io.lunafold.hooksUninstall(paths.bin);
      io.out.success("Removed the Claude Code hooks.");
    } catch (e) {
      io.out.warn(`${(e as Error).message}\nRemove the lunafold entries from the "hooks" section of ~/.claude/settings.json by hand.`);
    }
  }
  await io.fs.remove(paths.binDir);
  if (opts.purge) await io.fs.remove(paths.dir);
  io.out.success(opts.purge ? "Removed ~/.lunafold." : "Removed ~/.lunafold/bin (config.json and setup-state.json stay; --purge removes them).");

  const lines = [
    "Setup does not touch the Keychain. To delete this Mac's device token:",
    `  security delete-generic-password -s ${KEYCHAIN.service} -a ${KEYCHAIN.deviceTokenAccount}`,
  ];
  const worker = state?.router?.workerName;
  if (worker !== undefined) {
    lines.push(
      "To delete the cloud side too (this deletes your synced files and history in the cloud):",
      `  npx wrangler delete --name ${worker}`,
    );
    if (state?.bucket !== undefined) lines.push(`  Cloudflare dashboard → R2 → ${state.bucket.name} → empty and delete the bucket`);
  }
  if (state?.fly?.app !== undefined) lines.push(`  fly apps destroy ${state.fly.app}`);
  if (state?.machine?.provider === "own") {
    // docker stop gives the runner its grace period to hand turns back (machine.md §6); never docker rm -f.
    lines.push(
      "  on the Linux machine, stop and remove the container:",
      "    docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down",
      `    (installed without compose: docker stop -t 30 ${OWN_CONTAINER_NAME} && docker rm ${OWN_CONTAINER_NAME})`,
      `  then delete its data and settings: docker volume rm ${OWN_VOLUME_NAME} && rm ~/.lunafold/machine.env ~/.lunafold/compose.yaml`,
    );
  }
  io.out.info(lines.join("\n"));
}
