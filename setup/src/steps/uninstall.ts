// `npx lunafold uninstall`: removes Lunafold from this computer. Cloud resources hold the owner's files and history, so
// setup only prints how to delete them.
import { basename, dirname, isAbsolute, join } from "node:path";
import { OWN_CONTAINER_NAME, OWN_VOLUME_NAMES } from "../constants.ts";
import { awakeOn, type Ctx, persist, sessionsOn } from "../context.ts";
import { SetupError } from "../errors.ts";
import { takeKeys, takePrograms } from "../io/windows.ts";
import { PATH_MARKER, profiles, takeLineOut, terminalProfiles, tilde } from "../lib/shell-path.ts";
import { knownServers } from "../lib/which-server.ts";
import { platformOf } from "../platform/index.ts";
import { FIRST_AGENT, toolLines } from "../run/agents.ts";
import { listed } from "../run/background.ts";
import { fromBefore, hasHub } from "../state.ts";
import { oneLine } from "../ui/look.ts";
import { deletes, endLeftSignIns } from "./cloudflare.ts";
import { bigFilesKeysGone } from "./data-key.ts";
import { toolsOf } from "./finish.ts";
import { agentsWithTools, hooksHere } from "./laptop.ts";
import { checkPlatform, clearLeft, runningSetup } from "./preflight.ts";

/** What install.sh keeps in ~/.lunafold, where this computer is a server too. */
const OF_THE_SERVER = ["compose.yaml", "host.lines", "machine.env"];

/** The host's own pieces take back what they did, the last one first (machine.md §6.9). A server without them changes nothing. */
export const TAKE_BACK =
  `sudo sh -c 'cd /var/lib/lunafold/${OWN_CONTAINER_NAME} 2>/dev/null || exit 0; left=0; ` +
  `for p in $(ls -r pieces/[0-9][0-9]-*.sh 2>/dev/null); do sh "$p" remove --name ${OWN_CONTAINER_NAME} </dev/null || left=1; done; ` +
  `cd /; [ $left = 1 ] || rm -rf /var/lib/lunafold/${OWN_CONTAINER_NAME}'`;

/** The first link on the way from `from` to the folder of `path`: behind it lies a folder of the person, whatever its name is. */
async function linkTo({ io }: Pick<Ctx, "io">, from: string, path: string): Promise<string | null> {
  const ways: string[] = [];
  for (let up = dirname(path); up.startsWith(from); up = dirname(up)) ways.unshift(up);
  for (const way of ways) if ((await io.fs.lstat(way))?.isLink === true) return way;
  return null;
}

/**
 * Takes one path away. What cannot be taken is said, and the rest goes on; false: it is still there, or never was. A link goes
 * by itself, and nothing goes through one that lies between `from` and it.
 */
async function takeAway({ io, paths }: Pick<Ctx, "io" | "paths">, path: string, from = paths.dir): Promise<boolean> {
  try {
    if ((await io.fs.lstat(path)) === null) return false;
    const link = await linkTo({ io }, from, path);
    if (link !== null) {
      io.out.warn(`${tilde(io.sys.home, path)} stays: ${tilde(io.sys.home, link)} is a link to another folder. Look at it, and delete by hand what you do not need.`);
      return false;
    }
    await io.fs.remove(path);
    return true;
  } catch (e) {
    io.out.warn(`Setup could not remove ${tilde(io.sys.home, path)}: ${(e as Error).message}\nDelete it by hand.`);
    return false;
  }
}

/** All of `~/.lunafold/agents` but the files of the agents that the owner added himself (agent-profiles.md §8). */
async function takeAgents(ctx: Ctx): Promise<boolean> {
  const { io, paths } = ctx;
  const all = await io.fs.readdir(paths.agentsDir);
  const ours = all.filter((name) => !name.endsWith(".json"));
  if (ours.length === all.length) return takeAway(ctx, paths.agentsDir);
  let took = false;
  for (const name of ours) took = (await takeAway(ctx, join(paths.agentsDir, name))) || took;
  return took;
}

/**
 * This computer's folders for big files outside `~/.lunafold`, each with the folder that it is in: a workspace on another disk
 * has one there (data.md §5.1).
 */
async function onOtherDisks({ io, paths }: Ctx): Promise<{ top: string; own: string }[]> {
  let config: { deviceId?: unknown; spaces?: unknown };
  try {
    config = Object(JSON.parse((await io.fs.readText(paths.config)) ?? "{}"));
  } catch {
    return [];
  }
  const id = config.deviceId;
  if (typeof id !== "string" || !/^dev_[A-Za-z0-9]+$/.test(id) || !Array.isArray(config.spaces)) return [];
  const tops = new Set<string>();
  for (const { path } of config.spaces.map(Object) as { path?: unknown }[]) {
    if (typeof path !== "string" || !isAbsolute(path)) continue;
    tops.add(join(path, ".lunafold-tmp-data"));
    for (let up = dirname(path); up !== dirname(up); up = dirname(up)) tops.add(join(up, ".lunafold-data"));
  }
  const found: { top: string; own: string }[] = [];
  for (const top of tops) {
    const own = join(top, id);
    if ((await io.fs.stat(own).catch(() => null)) !== null) found.push({ top, own });
  }
  return found;
}

/** Texts that a change of another machine replaced here. They can stand nowhere else, so no uninstall takes them (config.md §7). */
const KEPT = ["kept", "files"] as const;
const KEPT_SHOWN = `~/.lunafold/${KEPT.join("/")}`;

/** How many files are in `path`. What cannot be read counts as one: it stays. */
async function filesIn(fs: Ctx["io"]["fs"], path: string): Promise<number> {
  const it = await fs.lstat(path).catch(() => undefined);
  if (it === null) return 0;
  const names = it?.isDirectory === true ? await fs.readdir(path).catch(() => null) : null;
  if (names === null) return 1;
  let files = 0;
  for (const name of names) files += await filesIn(fs, join(path, name));
  return files;
}
async function keptFiles({ io, paths }: Ctx): Promise<number> {
  const top = await io.fs.lstat(join(paths.dir, KEPT[0])).catch(() => undefined);
  // A link, or what is no folder: nobody looks through it, and it stays.
  return top === null ? 0 : top?.isDirectory === true ? filesIn(io.fs, join(paths.dir, ...KEPT)) : 1;
}
const someFiles = (n: number): string => (n === 1 ? "the file" : `the ${n.toLocaleString("en-US")} files`);

/** `runs`: a program of Lunafold still runs, so its folder stays too. */
async function purge(ctx: Ctx, runs: boolean, others: readonly { top: string; own: string }[]): Promise<boolean> {
  const { io, paths } = ctx;
  for (const { top, own } of others) {
    if (!(await takeAway(ctx, own, top))) continue;
    // Another computer that had the disk has its own folder in it.
    if ((await io.fs.readdir(top).catch(() => ["?"])).length === 0) await takeAway(ctx, top, top);
    io.out.success(`Removed ${tilde(io.sys.home, top)}, where Lunafold kept big files.`);
  }
  if ((await io.fs.lstat(paths.dir))?.isLink === true) {
    io.out.warn("~/.lunafold is a link to another folder, so what is in it stays. Look at it, and delete it by hand.");
    return false;
  }
  let all = await io.fs.readdir(paths.dir);
  const texts = await keptFiles(ctx);
  if (texts > 0) {
    const [top, inside] = KEPT;
    all = all.filter((name) => name !== top);
    const inKept = (await io.fs.lstat(join(paths.dir, top)))?.isDirectory === true ? await io.fs.readdir(join(paths.dir, top)) : [];
    for (const name of inKept) if (name !== inside) await takeAway(ctx, join(paths.dir, top, name));
    const [stay, them] = texts === 1 ? ["stays", "it"] : ["stay", "them"];
    const link = await linkTo(ctx, join(paths.dir, top), join(paths.dir, ...KEPT, "a text"));
    if (link !== null) io.out.warn(`${tilde(io.sys.home, link)} is a link to another folder, so it stays, with what is in it.`);
    else io.out.info(`${someFiles(texts).replace("t", "T")} in ${KEPT_SHOWN} ${stay}: a newer version took ${texts === 1 ? "its" : "their"} place, and the text may stand nowhere else. Look at ${them}, then delete that folder by hand.`);
  }
  if (runs) {
    for (const name of all) if (name !== basename(paths.binDir)) await takeAway(ctx, join(paths.dir, name));
    return true;
  }
  const kept = OF_THE_SERVER.filter((name) => all.includes(name));
  if (kept.length === 0 && texts === 0) {
    if (!(await takeAway(ctx, paths.dir))) return false;
    io.out.success("Removed ~/.lunafold.");
    return true;
  }
  let took = true;
  for (const name of all) if (!kept.includes(name)) took = (await takeAway(ctx, join(paths.dir, name))) && took;
  if (kept.length > 0 && took) io.out.success(`Removed ~/.lunafold, all but ${kept.join(" and ")}: the server on ${platformOf(io).thisComputer} needs them.`);
  else if (took && all.length > 0) io.out.success("Removed the rest of ~/.lunafold.");
  return kept.length > 0 || all.length > 0;
}

type HubSays = Awaited<ReturnType<Ctx["io"]["look"]["hub"]>>;

/** What stays at the providers: the key of each server that this computer starts, or that the hub has, by its name alone (power.md §8.1). */
async function atProviders({ io, paths }: Ctx, hub: HubSays): Promise<string[]> {
  let book: unknown;
  try {
    book = JSON.parse((await io.fs.readText(join(paths.dir, "state", "power.json"))) ?? "{}");
  } catch {
    // The hub's word is left.
  }
  const servers = { ...(Object(book) as Record<string, { plan?: { provider?: string } } | null>) };
  // Another computer can have made the key.
  for (const { deviceId, power } of (typeof hub === "object" && hub?.machines) || []) {
    if (deviceId && power && power.key !== "none") servers[deviceId] = { plan: { provider: power.provider } };
  }
  const lines: string[] = [];
  for (const [id, entry] of Object.entries(servers)) {
    if (!/^dev_[A-Za-z0-9]+$/.test(id)) continue;
    const name = `lunafold-${id}`;
    if (entry?.plan?.provider === "aws") lines.push(`  AWS → IAM → Users → ${name}`);
    if (entry?.plan?.provider === "azure") {
      lines.push(`  Azure → App registrations → each app whose name starts with ${name}-`, `  Azure → Subscriptions → Access control → Roles → ${name}`);
    }
  }
  return lines.length > 0 ? ["To delete the start key that Lunafold made for a server, if it has one:", ...lines] : [];
}

/**
 * A command of another computer that runs here would end with the uninstall, or go on where nobody could stop it or bring its
 * results home (config.md §7).
 */
async function nothingRuns({ io, paths }: Ctx): Promise<void> {
  const jobs = await io.lunafold.running(paths.bin);
  if (jobs.length === 0) return;
  const here = platformOf(io).os === "windows" ? "this PC" : "this computer";
  const [run, them] = jobs.length === 1 ? ["runs", "it"] : ["run", "them"];
  throw new SetupError(
    "program_runs",
    `${listed(jobs.map((job) => job.name))} still ${run} on ${here}.`,
    `wait for ${them}, or stop ${them}: ${jobs.map((job) => `\`lunafold stop ${job.id}\``).join(", ")}. Then run the same command again.`,
  );
}

/** What the person should know before his yes: work that is only on another machine, and what opens the hub afterwards (config.md, "What uninstall says"). */
function beforeTheYes({ opts, state }: Ctx, hub: HubSays): string[] {
  const me = state.bootstrap?.laptopDeviceId;
  if (typeof hub !== "object" || hub === null || me === undefined) return [];
  const on = (id: string): string => oneLine(hub.devices.find((d) => d.deviceId === id)?.name ?? "another machine");
  const lines = (hub.jobs ?? [])
    .filter((j) => j.from?.deviceId === me && j.deviceId !== me && j.lost !== true && j.notStarted === undefined)
    .flatMap((j) => {
      const [name, there] = [oneLine(j.name ?? "a command"), on(j.deviceId)];
      if (j.endedAt === null) return [`${name} still runs on ${there}. It goes on, and without Lunafold here its results do not come to this computer.`];
      const stay = j.results?.stays ?? j.behind;
      const files = stay?.files.map(({ path }) => oneLine(path)) ?? [];
      const some = files.length === 0 ? "" : `: ${listed([...files.slice(0, 3), ...(stay!.count > 3 ? [`${stay!.count - 3} more`] : [])])}`;
      return stay !== undefined || j.endSeq === undefined ? [`Results of ${name} are only on ${there}${some}.`] : [];
    });
  if (lines.length > 0) lines.push("`lunafold jobs` shows each of them, and how its results come home. Afterwards this computer cannot fetch them.");
  const others = hub.devices.some((d) => d.kind === "laptop" && d.deviceId !== me && d.revokedAt === null);
  if (opts.purge && !others && state.done.trust !== undefined) lines.push("This is the only computer of your hub. Afterwards only your recovery code opens it again, with the .env values in it.");
  return lines;
}

/** Works after a setup that was cut too: it takes away what is there, says only that, and says what it could not. */
export async function runUninstall(ctx: Ctx): Promise<void> {
  const { io, paths, opts, state } = ctx;
  await checkPlatform(ctx, { anyRelease: true });
  const here = platformOf(io);
  io.out.step(`Remove Lunafold from ${here.thisComputer}`);
  const tools = await agentsWithTools(ctx);
  // Without agent_state (launch.md §1) only an earlier version can have put hooks here.
  const hooks = awakeOn(ctx)("agent_state") || (await hooksHere(ctx));
  const things = ["Lunafold's program", "what starts it", ...(hooks ? [`the hooks for ${FIRST_AGENT.name}`] : []), ...(tools.length === 0 ? [] : [toolsOf(tools)])];
  const others = await onOtherDisks(ctx);
  const texts = await keptFiles(ctx);
  const all = [`all of ~/.lunafold${texts === 0 ? "" : ` but ${someFiles(texts)} in ${KEPT_SHOWN}`}`, ...others.map(({ top }) => tilde(io.sys.home, top))].join(", ");
  const what = `${listed(things)}${opts.purge ? `, and ${all}` : ""}`;
  const running = await runningSetup(ctx);
  if (running !== null) throw new SetupError("setup_running", `Setup is running here (pid ${running}).`, "end it with Ctrl-C there, then run the same command again.");
  await nothingRuns(ctx);
  // While the program is there: afterwards nobody here can ask it.
  const hub = state.bootstrap === undefined ? null : await io.look.hub(paths.bin);
  const first = beforeTheYes(ctx, hub);
  if (first.length > 0) io.out.warn(first.join("\n"));
  const yes = await io.prompt.confirm(`Remove ${what}? Your folder ${hub === "gone" ? "stays" : "and your hub stay"}.`, false).catch((e: unknown) => {
    if (io.prompt.interactive) throw e;
    throw new SetupError("no_terminal", "Nobody could say yes, so nothing was removed.", "run `npx lunafold uninstall` in a terminal.");
  });
  if (!yes) return io.out.info("Nothing was removed.");
  await nothingRuns(ctx); // one that waited for its files may have begun while somebody read the question

  const damaged = state.setupVersion === undefined && (await io.fs.stat(paths.state)) !== null;
  // The next setup would end a sign-in that a killed one left. After this there may be none.
  await endLeftSignIns(ctx);
  await clearLeft(ctx);
  const before = fromBefore(state);
  const service = await here.service(ctx);
  const started = state.done.launchd !== undefined || state.adapterVersionsInUse !== undefined || (await service.running());
  const keyStored = damaged || started || state.done.keychain !== undefined;
  const stays = (await service.remove()) ?? [];
  delete state.done.launchd;
  if (started) io.out.success("Stopped Lunafold in the background, and removed what starts it.");
  let took = started;

  const byHand = 'Remove the lunafold entries from the "hooks" section of ~/.claude/settings.json by hand.';
  // Without its settings the program has written no hook, and its own word for that is an error.
  const mayHaveHooks = damaged || started || state.done.hooks !== undefined || (await io.fs.stat(paths.config)) !== null;
  if (mayHaveHooks && (await io.fs.stat(paths.bin))?.isFile === true) {
    try {
      const notes = await io.lunafold.hooksUninstall(paths.bin);
      if (state.done.hooks !== undefined || damaged) io.out.success(`Removed the hooks for ${FIRST_AGENT.name}.`);
      delete state.done.hooks;
      // A run that is cut after this has no program to ask, and would say that they stay.
      if (state.setupVersion !== undefined) await persist(ctx);
      for (const line of notes) io.out.warn(line);
    } catch (e) {
      io.out.warn(`${(e as Error).message}\n${byHand}`);
    }
  } else if (state.done.hooks !== undefined || tools.length > 0) {
    const stay = [...(state.done.hooks === undefined ? [] : [`the hooks for ${FIRST_AGENT.name}`]), ...(tools.length === 0 ? [] : [toolsOf(tools)])];
    const ways = [...(state.done.hooks === undefined ? [] : [byHand]), ...(tools.length === 0 ? [] : [`Remove lunafold from the MCP servers of ${listed(tools)} by hand.`])];
    io.out.warn(`Lunafold's program is gone, so ${listed(stay)} stay.\n${ways.join("\n")}`);
  }
  const left = await agentsWithTools(ctx);
  const out = tools.filter((agent) => !left.includes(agent));
  if (out.length > 0) io.out.success(`Removed ${toolsOf(out)}.`);
  // The daemon has ended, and the program is still here to reach the servers.
  const onServers = await bigFilesKeysGone(ctx);
  // Only the program can ask the hub. A computer that joined names none of it.
  const keys = damaged || state.joined !== undefined ? [] : await atProviders(ctx, hub);
  const windows = here.os === "windows";
  // Windows deletes it without a question, so it goes with the rest (D-869).
  const stored = windows ? await takeKeys({ exec: io.exec, env: io.sys.env }, opts.purge) : { ours: false, stay: false };
  const keyGone = stored.ours;
  if (keyGone) {
    io.out.success("Removed this computer's key.");
    delete state.done.keychain;
    took = true;
  }
  const runs = windows && (await linkTo(ctx, paths.dir, join(paths.binDir, "x"))) === null ? await takePrograms(io.fs, io.clock, paths.binDir) : null;
  const program = runs === null && (await takeAway(ctx, paths.binDir));
  const part = await takeAgents(ctx);
  const tool = await takeAway(ctx, paths.toolsDir);
  took ||= program || part || tool;
  const programStays = (await io.fs.stat(paths.binDir)) !== null;
  if (!programStays) delete state.binary;
  delete state.adapterVersionsInUse;
  delete state.tool;
  if (opts.purge) took = (await purge(ctx, runs !== null, others)) || took;
  else if ((program || part || tool) && !programStays) {
    io.out.success(
      `Removed Lunafold's program. The rest of ~/.lunafold stays, for a setup that comes later: \`npx lunafold uninstall --purge\` removes it too${
        texts === 0 ? "" : `, but not ${someFiles(texts)} in ${KEPT_SHOWN}`
      }.`,
    );
  }
  const files = [...profiles(io.sys.home, io.sys.env), ...terminalProfiles(io.sys.home, io.sys.env)];
  took = (await takeLineOut(io, { marker: PATH_MARKER, name: "PATH line", files, made: state.pathLine })) || took;
  delete state.pathLine;
  // The next setup that stops says by this record what is there (run/exists.ts).
  if (!opts.purge && state.setupVersion !== undefined) await persist(ctx);
  if (!took) io.out.info(`There was nothing of Lunafold to remove on ${here.thisComputer}.`);

  const lines = keyStored && !keyGone ? here.keyStays(opts.purge, sessionsOn(ctx)) : [];
  // Nothing here tells the hub: it goes on to take this computer's key, and the dashboard goes on to show the computer.
  // One that is gone lets nobody in, and one that does not know this computer neither.
  if (keyStored && state.bootstrap !== undefined && state.done.trust !== undefined && hub !== "gone" && hub !== "refused") {
    const still = keyGone && opts.purge ? "still lists this PC" : `still lets ${here.thisComputer} in`;
    lines.push(`Your hub ${still}. To end that, run this on another computer of yours: \`lunafold remove "${oneLine(state.deviceName ?? here.thisComputer)}"\``);
    // With the key that its list names a computer gets a new token by itself (trust.md §10.2).
    if (!opts.purge) lines.push("Until then the keys that stay in ~/.lunafold are enough to get in. `npx lunafold uninstall --purge` removes them.");
  }
  if (stored.stay) lines.push("A key that you gave an agent stays in Windows Credential Manager. `npx lunafold uninstall --purge` removes it too.");
  if (stays.length > 0) lines.push("Windows did not let setup take this away. It does nothing without the program:", ...stays.map((what) => `  ${what}`));
  lines.push(...cutUploads(ctx));
  if (damaged) lines.push("Setup could not read what it had noted about your hub. If you have one, it is still in your Cloudflare account.");
  else if (state.joined !== undefined) {
    if (hub !== "gone") lines.push("Your hub stays, with everything in it: this computer only joined it.");
    const n = serversOf(ctx).length;
    if (n === 1) lines.push("The server that you added here stays too. To take Lunafold off it:", ...serverSide(ctx));
    if (n > 1) lines.push("The servers that you added here stay too. To take Lunafold off them:", ...serverSide(ctx));
  } else lines.push(...cloudSide(ctx, before), ...keys);
  lines.push(...onServers, ...(await toolLines(ctx, "remove")));
  if (lines.length > 0) io.out.info(lines.join("\n"));
  if (runs !== null) {
    throw new SetupError("program_runs", `${runs} still runs, so it is still here.`, "close every agent and end Lunafold in every open window, or sign out of Windows and in again. Then run the same command again.");
  }
}

/** Each first upload that this computer began and never heard to end can have left its name, in the account that it went into. */
function cutUploads(ctx: Ctx): string[] {
  const cut = "The upload of your hub was cut.";
  return (ctx.state.begun ?? []).flatMap(({ name, accountId, typed }) =>
    // Somebody else can have typed that name too, and the line deletes whatever has it. Nobody else draws the same one.
    typed
      ? [`${cut} The name ${name} can still be in your Cloudflare account. Look at what it is before you delete it.`]
      : [`${cut} Its name can still be in your Cloudflare account. If no other computer uses it, delete it:`, ...deletes(ctx, accountId, name)],
  );
}

/**
 * How the owner deletes what lies in the cloud and on the server: only what the record says that setup made. `before`: the hub is
 * from before the lists of machines, so nothing goes back into it.
 */
function cloudSide(ctx: Ctx, before: boolean): string[] {
  const { state } = ctx;
  const { bucket, cloudflare, router } = state;
  const lines: string[] = [];
  // The name of a hub is recorded before its upload, so by itself it can be that of somebody else's.
  const hub = hasHub(state) && router?.deployedAt !== undefined ? router : undefined;
  // The same for a bucket that the hub does not have yet.
  const has = hub !== undefined && cloudflare?.storage !== "do";
  const files = has || (bucket?.privateCheckedAt !== undefined && !router?.recovering) ? bucket : undefined;
  // This version shows no conversation, and one of an earlier version can be there alone.
  const awake = awakeOn(ctx)("agent_state");
  const older = "files, their older versions, and any conversations of an earlier version";
  if (hub !== undefined || files !== undefined) {
    lines.push(`To delete your hub too, in your Cloudflare account ${cloudflare?.accountName} (this deletes your synced ${awake ? "files and history" : older} there):`);
  }
  if (hub !== undefined) lines.push(...deletes(ctx, cloudflare?.accountId, hub.workerName));
  if (hub !== undefined && before) lines.push("To set Lunafold up again: `npx lunafold init --new`. That makes a new hub, and this one keeps your older versions and deleted files until you delete it.");
  else if (hub !== undefined && !ctx.opts.purge) lines.push("To set up in another Cloudflare account instead: `npx lunafold init --new`. `npx lunafold` alone goes back into this hub.");
  if (hub !== undefined && cloudflare?.ownStorage) lines.push(`  That deletes the ${awake ? "files, conversations and history" : older} in it too, at once.`);
  if (files !== undefined) lines.push(`  Cloudflare dashboard → R2 → ${files.name} → empty it, then delete it`);
  if (state.fly?.app !== undefined) lines.push(`  fly apps destroy ${state.fly.app}`);
  if (serversOf(ctx).length > 0) lines.push(...serverSide(ctx));
  if (cloudflare?.addressName !== undefined) lines.push(`Your account keeps its address ${cloudflare.addressName}.workers.dev. It is free.`);
  return lines;
}

/** Each server that this computer set up or added, by the address that it was given. A line that was pasted tells none. */
function serversOf({ state }: Ctx): string[] {
  const own = state.machine?.provider === "own" ? [state.own?.host ?? "the one you added"] : [];
  return [...new Set([...own, ...knownServers(state).map(({ host }) => host)])];
}

/** The servers' part of it: a computer that joined can have added some too. */
function serverSide(ctx: Ctx): string[] {
  const servers = serversOf(ctx);
  const which = servers.length === 1 ? `your server is ${servers[0]}` : `your servers are ${listed(servers)}, and each needs all of this`;
  // docker stop gives the runner its grace period to hand turns back (machine.md §6); never docker rm -f.
  return [
    `  ${which}; where docker says "permission denied" there, put sudo in front of it`,
    "  some files are only there, such as results that Git ignores, and they are gone after these lines. Copy what you need first:",
    `    docker cp ${OWN_CONTAINER_NAME}:/Users old-users; docker cp ${OWN_CONTAINER_NAME}:/work old-work`,
    // A server without sessions of our own has no agent, and its lunafold refuses that command (machine.md §1.10).
    ...(sessionsOn(ctx)
      ? [
          "  on the Linux machine, sign out of Claude there:",
          `    docker exec ${OWN_CONTAINER_NAME} lunafold agent logout claude`,
          "  a sign-in or a key of another agent ends at its maker",
          "  then stop and remove the container:",
        ]
      : ["  on the Linux machine, stop and remove the container:"]),
    "    docker compose --project-directory ~/.lunafold -f ~/.lunafold/compose.yaml down",
    `    (installed without compose: docker stop -t 30 ${OWN_CONTAINER_NAME} && docker rm ${OWN_CONTAINER_NAME})`,
    `  then take back what Lunafold set up on the server itself${awakeOn(ctx)("power") ? ", such as its stop from the app" : ""}:`,
    `    ${TAKE_BACK}`,
    // -f: a server from before D-356 has only the first volume, and one without root no host.lines.
    `  then delete its data and settings: docker volume rm -f ${OWN_VOLUME_NAMES.join(" ")} && rm -f ~/.lunafold/machine.env ~/.lunafold/compose.yaml ~/.lunafold/host.lines; rm -rf ~/.lunafold/install.*`,
  ];
}
