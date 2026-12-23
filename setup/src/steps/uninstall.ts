// `npx lunafold uninstall`: removes Lunafold from this computer. Cloud resources hold the owner's files and history, so
// setup only prints how to delete them.
import { join } from "node:path";
import { OWN_CONTAINER_NAME, OWN_VOLUME_NAMES } from "../constants.ts";
import { type Ctx, persist } from "../context.ts";
import { PATH_MARKER, profiles, takeLineOut, terminalProfiles } from "../lib/shell-path.ts";
import { removeStaleTempDirs } from "../lib/temp.ts";
import { platformOf } from "../platform/index.ts";
import { hasHub } from "../state.ts";
import { endLeftSignIns } from "./cloudflare.ts";
import { checkPlatform, runningSetup } from "./preflight.ts";

/** What install.sh keeps in ~/.lunafold, where this computer is a server too. */
const OF_THE_SERVER = ["compose.yaml", "machine.env"];

async function purge({ io, paths }: Ctx): Promise<void> {
  const all = await io.fs.readdir(paths.dir);
  const kept = OF_THE_SERVER.filter((name) => all.includes(name));
  if (kept.length === 0) {
    await io.fs.remove(paths.dir);
    io.out.success("Removed ~/.lunafold.");
    return;
  }
  for (const name of all) if (!kept.includes(name)) await io.fs.remove(join(paths.dir, name));
  io.out.success(`Removed ~/.lunafold, all but ${kept.join(" and ")}: the server on ${platformOf(io).thisComputer} needs them.`);
}

export async function runUninstall(ctx: Ctx): Promise<void> {
  const { io, paths, opts, state } = ctx;
  checkPlatform(ctx, { anyRelease: true });
  const here = platformOf(io);
  io.out.step(`Remove Lunafold from ${here.thisComputer}`);
  const what = opts.purge ? "the daemon, the hooks, the binary and all of ~/.lunafold" : "the daemon, the hooks, the binary and Claude's ACP adapter";
  if (!(await io.prompt.confirm(`Remove ${what}? Your folder and the cloud copy stay.`, false))) return;

  const damaged = state.setupVersion === undefined && (await io.fs.stat(paths.state)) !== null;
  // The next setup would end a sign-in that a killed one left. After this there may be none.
  if ((await runningSetup(ctx)) === null) {
    await endLeftSignIns(ctx);
    await removeStaleTempDirs(io.fs, io.sys.tmpdir, io.sys.uid);
  }
  await (await here.service(ctx)).remove();
  delete state.done.launchd;
  io.out.success("Stopped Lunafold in the background, and removed what starts it.");

  if ((await io.fs.stat(paths.bin))?.isFile === true) {
    try {
      await io.lunafold.hooksUninstall(paths.bin);
      delete state.done.hooks;
      io.out.success("Removed the Claude Code hooks.");
    } catch (e) {
      io.out.warn(`${(e as Error).message}\nRemove the lunafold entries from the "hooks" section of ~/.claude/settings.json by hand.`);
    }
  }
  await io.fs.remove(paths.binDir);
  await io.fs.remove(paths.agentsDir);
  delete state.binary;
  delete state.adapterVersionsInUse;
  if (opts.purge) await purge(ctx);
  else {
    io.out.success(
      "Removed ~/.lunafold/bin and ~/.lunafold/agents (Claude's ACP adapter). The rest of ~/.lunafold stays: config.json, setup-state.json, the daemon's state and logs; --purge removes them.",
    );
  }
  const files = [...profiles(io.sys.home, io.sys.env), ...terminalProfiles(io.sys.home, io.sys.env)];
  await takeLineOut(io, { marker: PATH_MARKER, name: "PATH line", files, made: state.pathLine });
  delete state.pathLine;
  // The next setup that stops says by this record what is there (run/exists.ts).
  if (!opts.purge && state.setupVersion !== undefined) await persist(ctx);

  const lines = here.keyStays(opts.purge);
  if (damaged) lines.push("Setup could not read what it had noted about your hub. If you have one, it is still in your Cloudflare account.");
  else if (state.joined === true) lines.push("Your hub stays, with everything in it: this computer only joined it.");
  else lines.push(...cloudSide(ctx));
  if (lines.length > 0) io.out.info(lines.join("\n"));
}

/** How the owner deletes what lies in the cloud and on the server: only what the record says that setup made. */
function cloudSide({ state }: Ctx): string[] {
  const { bucket, cloudflare, router } = state;
  const lines: string[] = [];
  // The name of a hub is recorded before its upload, so by itself it can be that of somebody else's.
  const hub = hasHub(state) ? router : undefined;
  const files = hub !== undefined || (bucket?.privateCheckedAt !== undefined && !router?.recovering) ? bucket : undefined;
  if (hub !== undefined || files !== undefined) {
    lines.push(`To delete the cloud side too, in your Cloudflare account ${cloudflare?.accountName} (this deletes your synced files and history there):`);
  }
  if (hub !== undefined) lines.push(`  CLOUDFLARE_ACCOUNT_ID=${cloudflare?.accountId} npx wrangler delete --name ${hub.workerName}`);
  if (files !== undefined) lines.push(`  Cloudflare dashboard → R2 → ${files.name} → empty and delete the bucket`);
  if (state.fly?.app !== undefined) lines.push(`  fly apps destroy ${state.fly.app}`);
  if (state.machine?.provider === "own") {
    // docker stop gives the runner its grace period to hand turns back (machine.md §6); never docker rm -f.
    lines.push(
      "  on the Linux machine, sign out of Claude there:",
      `    docker exec ${OWN_CONTAINER_NAME} lunafold agent logout claude`,
      "  then stop and remove the container:",
      "    docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down",
      `    (installed without compose: docker stop -t 30 ${OWN_CONTAINER_NAME} && docker rm ${OWN_CONTAINER_NAME})`,
      // -f: a server from before D-356 has only the first volume.
      `  then delete its data and settings: docker volume rm -f ${OWN_VOLUME_NAMES.join(" ")} && rm ~/.lunafold/machine.env ~/.lunafold/compose.yaml`,
    );
  }
  return lines;
}
