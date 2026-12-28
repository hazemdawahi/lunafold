// Chaos: big files on their way from a computer to a server (contracts/data-moves.md), with the real hub, a daemon and a
// runner. The network goes away, the server is killed, the hub starts anew and the server's disk is full: each while the
// bytes of a file move, and while a version of a folder takes the place of the one before. However it goes, no program on
// the server ever finds a half file, and in the end the server has what the computer has, and nothing beside it. A disk is
// full because the test says so (LUNAFOLD_TEST_DATA_DISK): nothing here fills a real one.
import { existsSync, readdirSync, readFileSync, renameSync, statSync } from "node:fs";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { DataWay, GIB, lookNow, MIB, noise, SaidDisk, setAside, waitForLine, writeOld } from "../src/big-files.ts";
import { harnessEnv } from "../src/paths.ts";
import { sessionsOn } from "../src/position.ts";
import { localTree, sha256, step } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { runOnServer } from "./lib/files-world.ts";
import { useNetworkRig } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const on = gate.binaries !== null;
const SYNC_MS = 60_000;
/** A try that failed comes again after dataRetryMs, and then after twice that. */
const MOVE_MS = 8 * 60_000;
const QUIET_MS = 2_000;
const PROJECT = "train";
const FILES = 1_500; // more than dataPackMinFiles: one pack

if (!on) it.skip(`big files under chaos wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(!on)("chaos: big files on their way", () => {
  const disk = new SaidDisk(join(env.stateDir, `disk-chaos-${process.pid}`));
  const quick = { LUNAFOLD_TEST_DATA_QUIET_MS: String(QUIET_MS) };
  const rig = useNetworkRig(env, gate.binaries!, { laptopRoom: true, laptopEnv: quick, runnerEnv: { ...quick, ...disk.env } });
  let way: DataWay | undefined;
  let version = 0;

  function parts() {
    const { stack: s, laptopProxy } = rig();
    const { laptop, runner, provider, phone } = s;
    if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
    way ??= new DataWay(laptop, s.machine.device.deviceId, runner);
    return { s, laptop, runner, provider, phone, laptopProxy, way, spaceId: s.space.spaceId, machineId: s.machine.device.deviceId };
  }
  const here = (...p: string[]) => join(parts().laptop.spacePath, PROJECT, ...p);
  const there = (...p: string[]) => join(parts().runner.spaceRoot(parts().s.space.davName), PROJECT, ...p);
  const presence = async () => {
    const { phone, machineId } = parts();
    return (await phone.devices()).find((d) => d.deviceId === machineId)?.presence;
  };
  const online = async () => {
    if ((await presence()) === "online") return;
    await parts().phone.machineAction("start", {}, [200, 202, 409]);
    await waitFor("the server is online", async (seen) => ((seen.value = await presence()) === "online" ? true : undefined), { timeoutMs: 2 * SYNC_MS });
  };
  /** The first version of the folder is on the server, which the owner picked for the project (D-1161). */
  async function calm(): Promise<void> {
    const { phone, spaceId, machineId } = parts();
    disk.has(2_000 * GIB);
    await online();
    if (version > 0) return;
    writeOld(here("train.py"), "print('training')\n");
    writeOld(here(".gitignore"), "data/\nmodels/\n"); // the hub carries what git does not ignore
    await writeData();
    if (!sessionsOn) {
      await serverHolds(parts().s, `${PROJECT}/train.py`);
      // A start ends at once when its data has no way to the server (jobs.md §13.4), and this way is a moment old: the computer
      // still has to find it. Who starts it again then has it.
      const { laptop } = parts();
      await waitFor("a start on the server, which has a way to the data", async (seen) => {
        try {
          return await runOnServer({ laptop, laptopRoot: laptop.spacePath }, PROJECT, "true");
        } catch (err) {
          if (!(err as Error).message.includes("does not come to e2e-machine by itself")) throw err;
          seen.value = (err as Error).message;
          return undefined;
        }
      }, { timeoutMs: SYNC_MS, intervalMs: 1_000 });
      await arrived(`${PROJECT}/data`);
      return;
    }
    const req = await phone.createSession(spaceId, "fake:echo ready", PROJECT, undefined, machineId);
    await waitFor("the session is there", async (seen) => {
      const r = await phone.sessionRequest(req.requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.state === "created" ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    await arrived(`${PROJECT}/data`);
  }
  /** The next version of the folder: every file of it is another one. */
  async function writeData(): Promise<void> {
    version++;
    const to = version === 1 ? join(parts().laptop.home, "fresh") : here("data");
    for (let i = 0; i < FILES; i++) writeOld(join(to, `part-${i % 10}`, `${i}.bin`), noise(`${version}/${i}`, 2_048));
    if (version === 1) renameSync(to, here("data")); // in one step: a look at a part of the folder would make each file a data set of its own
    await lookNow(parts().laptop);
  }
  const arrived = async (path: string) => {
    const { phone, spaceId, machineId } = parts();
    const bytes = () => (existsSync(join(parts().laptop.spacePath, path)) ? tree(join(parts().laptop.spacePath, path)) : "");
    const want = bytes();
    await waitFor(`${path} is on the server as it is here`, () => (existsSync(join(there(), "..", path)) && tree(join(there(), "..", path)) === want ? true : undefined), { timeoutMs: MOVE_MS, intervalMs: 1_000 });
    await waitForLine(phone, spaceId, path, "the hub knows it", (l) => l !== undefined && l.on.includes(machineId) && l.coming.length === 0, MOVE_MS);
    expect(bytes(), "the computer's own is as it was").toBe(want);
  };
  /** Nothing is left over: no part of a version, and no second copy beside a file. */
  const tidy = async () => {
    const { runner } = parts();
    await waitFor("no part of a version is left", (seen) => ((seen.value = setAside(runner.data, "partial")) as string[]).length === 0 || undefined, { timeoutMs: MOVE_MS, intervalMs: 1_000 });
    for (const root of [here(), there()]) expect(names(root).filter((n) => /conflict|\.lunafold-tmp-/.test(n)), root).toEqual([]);
  };

  /** What goes wrong, while the transfer or the server stands still at the worst moment; the answer makes it good again. */
  const faults: Record<string, () => Promise<() => Promise<void>>> = {
    "the computer's network goes away": async () => {
      const { laptopProxy } = parts();
      laptopProxy.partition();
      way!.cut();
      return async () => {
        await sleep(5_000);
        way!.mend();
        laptopProxy.heal();
      };
    },
    "the server is killed": async () => {
      const killed = parts().provider.current!;
      killed.killGroup("SIGKILL");
      await killed.wait();
      return async () => {
        await waitFor("the hub knows that the server is gone", async (seen) => ((seen.value = await presence()) !== "online" ? true : undefined), { timeoutMs: SYNC_MS });
        await online();
      };
    },
    "the hub starts anew": async () => {
      await parts().s.router.restart();
      return online;
    },
    "the server's disk is full": async () => {
      disk.has(0);
      return async () => {
        await sleep(5 * QUIET_MS);
        disk.has(2_000 * GIB);
      };
    },
  };

  afterEach(() => {
    disk.has(2_000 * GIB);
    way?.goOn();
    way?.mend();
    parts().provider.current?.killGroup("SIGCONT");
  });

  Object.entries(faults).forEach(([name, fault], n) => {
    it(`${name} while the bytes of a file move`, async () => {
      const { runner } = parts();
      await calm();
      const path = `${PROJECT}/models/m${n}.safetensors`;
      const want = noise(path, 192 * MIB);
      const before = new Set(setAside(runner.data, "partial"));
      writeOld(join(parts().laptop.spacePath, path), want);
      await lookNow(parts().laptop);
      const target = join(there(), "..", path);
      await step("a part of it is there", "data.md §5.3", () =>
        waitFor("some of its bytes are on the server", () => {
          if (existsSync(target)) throw new Error("it came before the test could stop it: make the file larger");
          return setAside(runner.data, "partial").some((p) => !before.has(p) && written(p) > 8 * MIB) ? true : undefined;
        }, { timeoutMs: MOVE_MS, intervalMs: 2 }));
      way!.hold();
      const good = await fault();
      // A fault that lasts longer than a line may stand still brings all of it over a new one.
      if (existsSync(target)) expect(sha256(readFileSync(target)), "nobody sees a part of it").toBe(sha256(want));
      way!.goOn();
      await good();
      await waitFor("the file is there", () => (existsSync(target) ? true : undefined), { timeoutMs: MOVE_MS, intervalMs: 20 });
      expect(sha256(readFileSync(target)), "the first look finds all of it").toBe(sha256(want));
      await arrived(path);
      await tidy();
    }, 5 * MOVE_MS);

    it(`${name} while a version is put in place`, async () => {
      const { runner, provider } = parts();
      await calm();
      await writeData();
      await step("the server puts it in place", "data.md §5.4", async () => {
        const deadline = Date.now() + MOVE_MS;
        while (!setAside(runner.data, "partial").some((p) => /\/place-[^/]+$/.test(p))) {
          if (Date.now() > deadline) throw new Error("the server never began");
          await new Promise((resolve) => setImmediate(resolve));
        }
        provider.current!.killGroup("SIGSTOP");
      });
      const good = await fault();
      parts().provider.current?.killGroup("SIGCONT");
      await good();
      await arrived(`${PROJECT}/data`);
      await tidy();
    }, 5 * MOVE_MS);
  });
});

/** The bytes that a file takes on the disk. */
function written(path: string): number {
  try {
    const st = statSync(path);
    return st.isFile() ? st.blocks * 512 : 0;
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") return 0;
    throw e;
  }
}

/** All below `root`, a file or a folder, with its bytes. */
function tree(root: string): string {
  if (statSync(root).isFile()) return sha256(readFileSync(root));
  return sha256([...localTree(root)].map(([p, id]) => `${id} ${p}\n`).sort().join(""));
}

const names = (root: string): string[] => readdirSync(root, { recursive: true }).map(String);
