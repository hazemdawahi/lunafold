// `npx lunafold add <user@server>`: not in this version (commands.ts). Its options are its own: args.ts never sees them.
import type { MainDeps } from "../open-run.ts";

/** `argv`: what stands after `add`. Answers the exit status. */
export async function runAdd(_argv: readonly string[], deps: MainDeps): Promise<number> {
  deps.write("This version adds a server only while it sets up the hub: `npx lunafold init --own-host <user@server>`.\n");
  return 2;
}
