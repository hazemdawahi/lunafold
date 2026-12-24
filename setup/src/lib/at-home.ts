// Whether this computer is on a server's own network for sure (power.md §1.3), by what the server's look says of itself:
// its address and its gateway's card. Only then install.sh gets `--at-home`, and Lunafold may stop and start a server that
// stands at home. The installed lunafold compares them (§7 there), sends nothing and asks nobody.
import { DEFAULTS } from "../contract.ts";
import type { Exec } from "../io/types.ts";

/** An older lunafold does not know the question. That, an error and `maybe` count as no. */
export async function atHome(run: Exec["run"], bin: string, ip: string, gateway: string): Promise<boolean> {
  if (ip === "" || gateway === "") return false;
  const r = await run(bin, ["at-home", ip, gateway], { timeoutMs: DEFAULTS.setupHttpTimeoutMs }).catch(() => null);
  return r?.code === 0 && r.stdout.trim() === "yes";
}
