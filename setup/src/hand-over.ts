// A command of the installed program, typed where this package stands before it on the PATH: `npm install -g` does that on a
// computer with nvm, and then `lunafold run ...` starts setup (contracts/config.md §7).
import { spawn } from "node:child_process";
import { constants } from "node:os";
import { pathsFor } from "./context.ts";
import { report, SetupError } from "./errors.ts";
import { type MainDeps, packageVersion } from "./open-run.ts";
import { oneLine } from "./ui/look.ts";

/** Runs the program of this computer with the same words, in this terminal. Answers its exit status. */
export async function handOver(argv: readonly string[], { root, makeIo, write }: MainDeps): Promise<number> {
  const { fs, sys } = makeIo(packageVersion(root), {});
  // By its full path: the name alone could start this package again.
  const { bin } = pathsFor(sys.home, sys.platform);
  if ((await fs.stat(bin))?.isFile !== true) {
    report(new SetupError("usage", `Setup has no command ${oneLine(argv[0] ?? "")}, and Lunafold is not set up on this computer yet.`, "set it up first: `npx lunafold`"), write);
    return 2;
  }
  return new Promise<number>((resolve, reject) => {
    const child = spawn(bin, argv, { stdio: "inherit" });
    // The terminal sends Ctrl-C to the program too, which knows what it means. A stop from outside comes to this process alone.
    process.on("SIGINT", () => undefined).on("SIGTERM", () => void child.kill("SIGTERM"));
    child.on("exit", (code, signal) => resolve(code ?? 128 + (signal === null ? 0 : constants.signals[signal])));
    child.on("error", reject);
    // For a program that Windows blocks, Node throws instead.
  }).catch((e: Error) => {
    report(new SetupError("program", `Lunafold's program did not start: ${e.message}`, "put it right: `npx lunafold`"), write);
    return 1;
  });
}
