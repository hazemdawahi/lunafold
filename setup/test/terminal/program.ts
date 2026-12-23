// A small run for terminal.test.ts, with the real screen, keys, programs and end of a run: it waits for a key, shows a
// code, gives the terminal to `cat`, and ends as its argument says.
import { parseOptions } from "../../src/args.ts";
import { report } from "../../src/errors.ts";
import type { Key } from "../../src/io/types.ts";
import { closeRun, mainDeps, openRun } from "../../src/open-run.ts";

const deps = mainDeps();
const ctx = await openRun(parseOptions(["init"]), deps);
const { exec, keys, out } = ctx.io;
const key = () =>
  new Promise<Key>((resolve) => {
    const stop = keys.listen((pressed) => {
      // Its signal ends the run.
      if (pressed === "interrupt") return;
      stop();
      resolve(pressed);
    });
  });
try {
  out.info(`pid ${process.pid}`);
  const wait = out.wait("Waiting for a key");
  wait.done(`The first key: ${await key()}.`);
  const code = out.code("https://hub.example/setup#code=lfs_0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrst", "Waiting for a phone");
  out.info(`The second key: ${await key()}.`);
  // On a computer that has a lot to do, the Ctrl-C and the end of `cat` that it brings are heard of at the same time.
  const busy = setInterval(() => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 200), 5);
  await exec.run("sh", ["-c", "echo cat is ready; exec cat"], { inherit: true });
  clearInterval(busy);
  code.say("Waiting for the end");
  if (process.argv[2] === "error") throw new Error("an error of its own");
  if (process.argv[2] === "exit") process.exit(3);
  code.done(`The last key: ${await key()}.`);
  await closeRun(ctx);
} catch (e) {
  await closeRun(ctx);
  report(e, deps.write);
  process.exitCode = 1;
}
