// A step of setup that lends the terminal to the installed program, as a program of its own, for a test that sends it a signal:
// the real record, files and signals in a home of its own, and a stand-in for the installed program.
import { mkdirSync } from "node:fs";
import { parseJoinArgs } from "../../src/join/args.ts";
import { closeRun, mainDeps, openRun, stopRun } from "../../src/open-run.ts";

const { ROOT = "", HOME = "", PROGRAM = "", PROOF = "" } = process.env;
mkdirSync(HOME, { recursive: true });
const args = parseJoinArgs([]);
if ("text" in args) throw new Error(args.text);
const deps = mainDeps({ root: ROOT });
const ctx = await openRun(args.opts, deps);
try {
  await ctx.io.lunafold.trust(PROGRAM, "join", { accountProof: PROOF });
  await closeRun(ctx);
} catch (e) {
  await stopRun(ctx, e, deps);
  process.exitCode = 1;
}
