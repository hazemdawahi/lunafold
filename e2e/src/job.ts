// A command that somebody starts on a server with `lunafold run` (jobs.md §14), for a test that needs work there and is not
// about jobs. While Lunafold runs no sessions of its own it is what starts there, uses the project and writes its files.
import { join } from "node:path";
import { runOnce, type Laptop } from "./instances.ts";
import { serverHolds } from "./server-holds.ts";
import { MACHINE_NAME, type Stack } from "./stack.ts";
import { waitFor } from "./wait.ts";

/** Everything that a start can wait for in a test: the project, its packages, its values. */
const LONG_MS = 10 * 60_000;
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
/** `run` says "ended on My PC after 9 s: done.", and `jobs` "ended after 9 s, done.". */
const ENDED = /ended (?:on .+ )?after .+[,:] /;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;

/** The server of the stack is up, has `project` (`serverHolds`) and takes commands. */
export const takesJobs = (stack: Stack, project = ""): Promise<void> => serverHolds(stack, project);

/** What `lunafold run <machine> -- <command>` says in that folder of the linked folder. It ends once the command runs, or did not start. */
export async function run(from: Laptop, folder: string, command: string, machine = MACHINE_NAME): Promise<{ code: number | null; said: string }> {
  const { code, stdout, stderr } = await runOnce(from.o.binaries.lunafold, ["run", machine, "--", command], from.env(), "", join(from.spacePath, folder), LONG_MS);
  return { code, said: `${stdout}${stderr}` };
}

/** Starts a command there, which has to begin, and answers its id. */
export async function starts(from: Laptop, folder: string, command: string, machine = MACHINE_NAME): Promise<{ id: string; said: string }> {
  const { code, said } = await run(from, folder, command, machine);
  const id = JOB_ID.exec(said)?.[0] ?? "";
  if (code !== 0 || (id === "" && !ENDED.test(said))) throw new Error(`lunafold run in ${folder} on ${machine} ended with ${code}: ${said}`);
  return { id, said };
}

/** What `lunafold jobs`, the list of all commands, says once it says `what`. */
export const listed = (from: Laptop, what: RegExp, timeoutMs = 90_000): Promise<string> =>
  waitFor(`lunafold jobs says ${what}`, async (seen) => {
    const said = await from.cliOk("jobs");
    seen.value = said;
    return what.test(said) ? said : undefined;
  }, { timeoutMs, intervalMs: 500 });

/** What `lunafold jobs read` says of it once it has ended. */
export const ended = (from: Laptop, id: string, timeoutMs = 90_000): Promise<string> =>
  waitFor(`the command ${id} has ended`, async (seen) => {
    const said = await from.cliOk("jobs", "read", id);
    seen.value = said;
    return ENDED.test(said) ? said : undefined;
  }, { timeoutMs, intervalMs: 500 });

/** Runs a command there to its end, which has to be a good one, and answers what was said of it, with its output. */
export async function runs(from: Laptop, folder: string, command: string, machine = MACHINE_NAME): Promise<string> {
  const { id, said } = await starts(from, folder, command, machine);
  const all = ENDED.test(said) ? said : await ended(from, id);
  if (!DONE.test(all)) throw new Error(`"${command}" in ${folder} on ${machine}: ${all}`);
  return all;
}
