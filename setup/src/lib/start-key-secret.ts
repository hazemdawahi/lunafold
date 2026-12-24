// The Worker secret under which the hub seals a server's start key (config.md §4, power.md §8.2). A second one would make
// every key that is kept useless, so the first deploy that finds none makes it, and no later one replaces it. It is only
// in the file with the deploy's secrets: never kept on this computer, never printed.
import type { WorkerSettings } from "../io/types.ts";

const NAME = "LUNAFOLD_START_KEY_SECRET";

/** `there`: what Cloudflare says of the hub that runs, "none" for a new hub. null: it does not say, so nothing is made. */
export function startKeySecret(there: WorkerSettings | "none" | null, bytes: (n: number) => Uint8Array): Record<string, string> {
  if (there === null || (there !== "none" && there.bindings.some((b) => b.name === NAME))) return {};
  return { [NAME]: Buffer.from(bytes(32)).toString("base64url") };
}
