// A hub that a test version made (0.1.0-rc.1), and a PC that is built from source, whose package says 0.1.0. Its update asks to
// update the hub, with yes as the default. After that yes no later test version goes on the first computer.
import { afterEach, describe, expect, it } from "vitest";
import { SetupError } from "../../src/errors.ts";
import { dropTempDir, liveTempDirs } from "../../src/lib/temp.ts";
import { World } from "../helpers/world.ts";

const computer = (version: string): World => {
  const w = new World();
  w.prompt.on(/Where should sessions continue|Which cloud machine does this deployment use/, "none");
  w.publish(version);
  return w;
};

afterEach(async () => {
  for (const dir of liveTempDirs()) await dropTempDir({ remove: async () => undefined } as never, dir);
});

describe("a hub of a test version, and a PC from source", () => {
  it("the PC's update takes the hub past every later test version", async () => {
    const mac = computer("0.1.0-rc.1");
    await mac.init();
    const pc = computer("0.1.0-rc.1");
    pc.cf = Object.assign(mac.cf, { fs: pc.fs });
    pc.router = mac.router;
    for (let n = 0; n < 50; n++) pc.io().random.bytes(1);
    await pc.init();
    Object.defineProperty(pc, "hub", { value: mac.hub });
    const runs = () => /router (\S+)/.exec(mac.cf.workers.get(mac.hub)?.bundle ?? "")?.[1];
    console.info(`the hub runs ${runs()}`);

    pc.publish("0.1.0"); // what setup/package.json says in a clone
    pc.prompt.asked = [];
    await pc.init(["--dev", "/src/lunafold"]); // the line that updates a computer from source
    console.info(`asked on the PC: ${JSON.stringify(pc.prompt.asked)}\n${pc.output().split("\n").filter((l) => /hub runs/.test(l)).join("\n")}\nthe hub runs ${runs()}`);

    Object.assign(mac.cf, { fs: mac.fs });
    mac.publish("0.1.0-rc.2");
    const end = await mac.init().then(() => "it went on", (e: unknown) => (e instanceof SetupError ? `${e.code}: ${e.message} Fix: ${e.hint}` : String(e)));
    console.info(`the next test version on the Mac: ${end}`);
    // Without the repair: 0.1.0 and package_older.
    expect([runs(), end]).toEqual(["0.1.0-rc.2", "it went on"]);
  });
});
