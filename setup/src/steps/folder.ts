// Step 1: the folder to sync, the space name, this Mac's device name.
import { basename, join, resolve } from "node:path";
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import type { Fs } from "../io/types.ts";
import { deviceNameFromHostname, validateDeviceName, validateDisplayName } from "../lib/names.ts";
import { tilde } from "../lib/shell-path.ts";

/** Why a folder cannot be the space root, or null. */
async function folderProblem(ctx: Ctx, path: string): Promise<string | null> {
  const st = await ctx.io.fs.stat(path);
  if (st === null) return `${path} does not exist`;
  if (!st.isDirectory) return `${path} is not a folder`;
  // The home folder holds Claude's login and this computer's keys, and so does every folder above it.
  if (path === "/" || `${resolve(ctx.io.sys.home)}/`.startsWith(`${path}/`)) {
    return "choose a project folder, not your home folder, a folder above it or the disk root";
  }
  if (path === ctx.paths.dir || path.startsWith(`${ctx.paths.dir}/`)) return "choose a folder outside ~/.lunafold";
  return null;
}

/**
 * iCloud Drive syncs the same files and can replace them with placeholders ("Optimize Mac Storage"): a folder under
 * ~/Library/Mobile Documents, or one macOS keeps in iCloud Drive (Desktop and Documents while iCloud syncs them). A
 * check that fails counts as not in iCloud Drive.
 */
async function inICloudDrive(ctx: Ctx, path: string): Promise<boolean> {
  const mobile = join(ctx.io.sys.home, "Library", "Mobile Documents");
  if (path === mobile || path.startsWith(`${mobile}/`)) return true;
  return ctx.io.icloud.holds(path).catch(() => false);
}

/** Case-insensitive file system when the same folder answers under a case-flipped name (APFS default). */
export async function isCaseInsensitive(fs: Fs, path: string): Promise<boolean> {
  const flipped = [...path].map((c) => (c === c.toLowerCase() ? c.toUpperCase() : c.toLowerCase())).join("");
  if (flipped === path) return true;
  const st = await fs.stat(flipped);
  return st !== null && st.isDirectory;
}

export async function chooseFolder(ctx: Ctx): Promise<void> {
  const { io, opts, state } = ctx;
  if (state.bootstrap !== undefined && state.folder !== undefined) {
    io.out.info(`Folder: ${tilde(io.sys.home, state.folder.path)} (space "${state.folder.name}")`);
    if (opts.folder !== undefined && resolve(io.sys.cwd, opts.folder) !== state.folder.path) {
      throw new SetupError("folder_change_unsupported", "This Mac already syncs another folder for this deployment.");
    }
    return;
  }
  let path: string;
  for (;;) {
    const typed =
      opts.folder ?? (await io.prompt.text("Folder to sync", { default: state.folder?.path ?? io.sys.cwd }));
    // Absolute as typed, not symlink-resolved (config.md §1), but without `.`, `..` and doubled slashes: `~/.` is the
    // home folder.
    path = resolve(io.sys.cwd, typed);
    const problem = await folderProblem(ctx, path);
    if (problem === null) break;
    if (opts.folder !== undefined) throw new SetupError("folder_invalid", `Cannot sync this folder: ${problem}.`);
    io.out.warn(problem);
  }
  if (await inICloudDrive(ctx, path)) {
    const shown = tilde(io.sys.home, path);
    io.out.warn(
      `${shown} is in iCloud Drive: iCloud syncs the same files and can replace them with placeholders to save space, which breaks Lunafold's sync. Choose a folder outside iCloud Drive, such as ~/lunafold.`,
    );
    if (!(await io.prompt.confirm("Sync this folder anyway?", false))) {
      throw new SetupError(
        "folder_in_icloud",
        `${shown} is in iCloud Drive.`,
        "Use a folder outside iCloud Drive, such as ~/lunafold: run setup in it, or pass --folder <path>.",
      );
    }
  }
  const name =
    opts.spaceName ??
    (await io.prompt.text("Name for this space (shown on the web page)", {
      default: state.folder?.name ?? basename(path),
      validate: validateDisplayName,
    }));
  const nameErr = validateDisplayName(name);
  if (nameErr) throw new SetupError("usage", `Space name: ${nameErr}.`);
  const deviceName = opts.deviceName ?? state.deviceName ?? deviceNameFromHostname(io.sys.hostname);
  const devErr = validateDeviceName(deviceName);
  if (devErr) throw new SetupError("usage", `Device name "${deviceName}": ${devErr}.`, "Pass --device-name.");
  state.folder = { path, name, caseInsensitive: await isCaseInsensitive(io.fs, path) };
  state.deviceName = deviceName;
  await persist(ctx);
  io.out.info(`Folder ${tilde(io.sys.home, path)} → space "${name}"; this Mac is "${deviceName}".`);
}
