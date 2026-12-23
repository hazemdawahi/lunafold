// `npx lunafold join <workspace>`: not in this version (commands.ts). Its options are its own: args.ts never sees them.
import type { MainDeps } from "../open-run.ts";

/** `argv`: what stands after `join`. Answers the exit status. */
export async function runJoin(_argv: readonly string[], deps: MainDeps): Promise<number> {
  deps.write("This version connects one computer to a hub, so it has no `join`.\n");
  return 2;
}
