// `lunafold data-link` (contracts/data-moves.md §10): the installed program puts Lunafold's own key for big files on a server,
// over the owner's SSH, and takes it away. It gets deploy/data-key.sh from here, so nothing of it is kept on a server.
import { DEFAULTS } from "../contract.ts";
import type { Exec, ExecOptions, ExecResult } from "../io/types.ts";

/** A server, as the owner types it after `ssh`, and its id in the hub. */
export interface DataServer {
  host: string;
  deviceId: string;
}
/** A line that stays on a server that nobody reached: what it ends with. */
export interface LineLeft {
  host: string;
  line: string;
}

const named = ({ host, deviceId }: DataServer): string[] => ["--ssh", host, "--machine", deviceId];

/** "": big files go straight there. Else one word on why not; `failed` for every end that is no answer. */
export async function openDataWay(run: Exec["run"], bin: string, script: string, server: DataServer, more: ExecOptions = {}): Promise<string> {
  const answer = read(await run(bin, ["data-link", "connect", ...named(server)], { ...more, stdin: script, timeoutMs: 2 * DEFAULTS.addLookTimeoutMs }).catch(() => null));
  if (answer.ok === true) return "";
  return typeof answer.reason === "string" ? answer.reason : "failed";
}

/** Takes away every key of this computer, that of each of `servers` through its own address. null: the program gave no answer. */
export async function closeDataWays(run: Exec["run"], bin: string, script: string, servers: readonly DataServer[]): Promise<LineLeft[] | null> {
  const args = ["data-link", "disconnect", ...servers.flatMap(named)];
  const { left } = read(await run(bin, args, { stdin: script, timeoutMs: DEFAULTS.addLookTimeoutMs }).catch(() => null));
  return Array.isArray(left) ? (left as LineLeft[]) : null;
}

/** An older program knows no `data-link`. */
function read(r: ExecResult | null): Record<string, unknown> {
  try {
    return r?.code === 0 ? Object(JSON.parse(r.stdout)) : {};
  } catch {
    return {};
  }
}
