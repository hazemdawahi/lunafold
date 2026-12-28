// Big files go straight to a server with a key of Lunafold's own (contracts/data-moves.md §10). Setup puts it there while the
// owner sits at the keyboard, and uninstall takes it away. Nothing is asked, and no failure of it stops either of them.
import { dirname, join } from "node:path";
import { SAYS } from "../add/words.ts";
import type { Ctx } from "../context.ts";
import type { DataServer } from "../lib/data-key.ts";
import { knownServers } from "../lib/which-server.ts";
import { serverName } from "./common.ts";
import { installShPath } from "./own-machine.ts";

const scriptOf = async (ctx: Ctx): Promise<string | null> => ctx.io.fs.readText(join(dirname(installShPath(ctx)), "data-key.sh"));

/** The keys' folder; each server's is named after its id. */
const keysDir = (ctx: Ctx): string => join(ctx.paths.dir, "secrets", "data");

/** The server that setup reaches over SSH. A line that the owner pasted there tells no address. */
function target({ state }: Ctx): DataServer | undefined {
  const { mode, host, deviceId } = state.own ?? {};
  return state.machine?.provider === "own" && mode === "ssh" && host !== undefined && deviceId !== undefined ? { host, deviceId } : undefined;
}

/** Once the server is online. `run`: `missing` for a server that nothing was done to now, which may lack its key since an earlier version. */
export async function bigFilesKey(ctx: Ctx, run: "installed" | "missing"): Promise<void> {
  const { io, paths } = ctx;
  const server = target(ctx);
  const script = await scriptOf(ctx);
  if (server === undefined || script === null) return;
  if (run === "missing" && (await io.fs.stat(join(keysDir(ctx), server.deviceId))) !== null) return;
  const why = await io.lunafold.openDataWay(paths.bin, script, server);
  if (why === "jump" && run === "installed") io.out.info(SAYS.big_files_stay);
  else if (why !== "") io.out.program("lunafold", `no way for big files: ${why}`);
}

/** For an uninstall, while the program is still there. What comes back names the lines that nobody could take away. */
export async function bigFilesKeysGone(ctx: Ctx): Promise<string[]> {
  const { io, paths } = ctx;
  const dir = keysDir(ctx);
  if ((await io.fs.readdir(dir).catch(() => [])).length === 0) return [];
  const program = (await io.fs.stat(paths.bin))?.isFile === true;
  const left = program ? await io.lunafold.closeDataWays(paths.bin, (await scriptOf(ctx)) ?? "", knownServers(ctx.state)) : null;
  if (left === null) await io.fs.remove(dir).catch(() => undefined);
  if (left === null) return ["Lunafold's key for big files is still on your servers, where it opens nothing now. To take it out, delete the line with lunafold-data: from ~/.ssh/authorized_keys there."];
  return left.map(({ host, line }) => {
    // Without an address of the owner's it is ssh://user@host:port.
    const name = host === "" ? "a server" : serverName(host.replace(/^ssh:\/\/|:\d+$/g, ""));
    return `Lunafold's key for big files is still on ${name}, where it opens nothing now. To take it out, delete the line that ends with ${line} from ~/.ssh/authorized_keys there.`;
  });
}
