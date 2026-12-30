// The server of a plain stack, for a test that looks into its folder (docs/integration/harness.md). While Lunafold runs no
// sessions of its own, nobody starts that server by itself: the hub does it only for a session. Once it is up it gets the whole
// folder (contracts/whole-folder.md). A first command waits for its project, so `brings` returns with all of it there, and with
// LUNAFOLD_TEST_SERVER_LISTS=1 it is what brings it (contracts/server-projects.md).
import { existsSync, statSync } from "node:fs";
import { join } from "node:path";
import { runOnce, type Laptop } from "./instances.ts";
import { sessionsOn } from "./position.ts";
import { MACHINE_NAME, type Stack } from "./stack.ts";
import { waitFor } from "./wait.ts";

/** A project comes with all of its files before its first command starts, on a slow computer. */
const COMES_MS = 5 * 60_000;

/** The computer can find out only now that its line was cut, or that the hub is back. It says so and starts nothing: the owner asks again. */
export const onceTheLineIsBack = <T>(start: () => Promise<T>): Promise<T> =>
  waitFor("the computer has its line again", async (seen) => {
    try {
      return { done: await start() };
    } catch (err) {
      if (!String(err).includes("Nothing was started: this computer has no connection to your hub.")) throw err;
      seen.value = String(err);
      return undefined;
    }
  }, { timeoutMs: 60_000, intervalMs: 1_000 }).then((x) => x.done);

/** Returns once the server is up and takes commands. */
export async function serverIsUp(stack: Stack): Promise<void> {
  const { phone, runner, server } = stack;
  if (runner === null) throw new Error("the stack has no server");
  if (server === null) await phone.machineAction("start", {}, [200, 202, 409]);
  await waitFor("the server is ready", async (seen) => {
    const { state, lastError } = await phone.machine();
    seen.value = { state, lastError };
    return state === "ready" ? true : undefined;
  }, { timeoutMs: 120_000 });
  await waitFor("the server takes commands", async (seen) => {
    const it = ((await phone.devices()) as { deviceId: string; presence?: string; capabilities?: string[] }[]).find((d) => d.deviceId === stack.machine.device.deviceId);
    seen.value = [it?.presence, it?.capabilities];
    return it?.presence === "online" && it.capabilities?.includes("job_start") ? true : undefined;
  }, { timeoutMs: 60_000 });
}

/**
 * A first command in this folder of the linked folder, typed on that computer: it brings the project. "" is the linked folder
 * itself, and brings everything; one that holds several projects starts nothing there.
 */
export const brings = (from: Laptop, folder: string, machine = MACHINE_NAME): Promise<void> => onceTheLineIsBack(async () => {
  const { code, stdout, stderr } = await runOnce(from.o.binaries.lunafold, ["run", machine, "--", "true"], from.env(), "", join(from.spacePath, folder), COMES_MS);
  if (code !== 0) throw new Error(`the first command in ${folder === "" ? "the linked folder" : folder} on ${machine} ended with ${code}: ${stdout}${stderr}`);
});

/**
 * Returns once the server is up and has `project`, a folder or a file which must be in the first computer's linked folder already
 * ("" for the linked folder itself). A test that needs a server for longer than its idle time takes one that stays (`ownServer`).
 */
export async function serverHolds(stack: Stack, project: string): Promise<void> {
  await serverIsUp(stack);
  const there = join(stack.runner!.spaceRoot(stack.space.davName), project);
  if (!sessionsOn && project !== "" && !existsSync(there)) {
    if (stack.laptop === null) throw new Error("the stack has no computer that could start a command");
    const top = project.split("/")[0]!;
    await brings(stack.laptop, statSync(join(stack.laptop.spacePath, top)).isDirectory() ? top : "");
  }
  await waitFor(`the server has ${there}`, () => (existsSync(there) ? true : undefined), { timeoutMs: 90_000 });
}
