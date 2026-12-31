// The separate way for very large files is asleep (contracts/data-moves.md §2.1): in a whole day of two computers and a server no
// function of it runs. The programs of this file count each call into its four packages by themselves (go build -cover): the
// first copy of a project with large files, files that git ignores, commands on the other machines, an edit, a rename and a
// delete, an edit on both sides while both are off, a restart of each, and what a person types. With that way awake, in the
// nightly run, the same day has to show calls: so the count sees them.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DataWay, MIB, noise, writeOld } from "../src/big-files.ts";
import { HttpError } from "../src/http.ts";
import type { Laptop } from "../src/instances.ts";
import { runs } from "../src/job.ts";
import { harnessEnv, program, REPO_ROOT } from "../src/paths.ts";
import { bigFilesOn } from "../src/position.ts";
import { CONFLICT_COPY, sha256 } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const APP = join(REPO_ROOT, "app");
const PACKAGES = ["data", "runtime/datasync", "runtime/datapipe", "runtime/datalink"].map((p) => `github.com/hazemdawahi/lunafold/app/internal/${p}`);
const MOVE_MS = 5 * 60_000;
const SECOND = "e2e-second";

if (gate.binaries === null) it.skip(`a day without big files waits for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("a day of two computers and a server", () => {
  const counts = join(env.stateDir, `calls-${process.pid}`);
  /** Each machine counts into its own folder. */
  const machine = (name: string) => {
    mkdirSync(join(counts, name), { recursive: true });
    return { GOCOVERDIR: join(counts, name), LUNAFOLD_TEST_DATA_QUIET_MS: "3000" };
  };
  const stack = useStack(() => {
    const lunafold = join(counts, program("lunafold"));
    // The program writes its counts only when its main package is counted too.
    execFileSync("go", ["build", "-cover", "-covermode=atomic", `-coverpkg=${[...PACKAGES, "./cmd/lunafold"].join(",")}`, ...(env.goTags === "" ? [] : ["-tags", env.goTags]), "-o", lunafold, "./cmd/lunafold"], { cwd: APP, timeout: 600_000 });
    return startStack({ env, binaries: { ...gate.binaries!, lunafold }, laptopEnv: machine("first"), runnerEnv: machine("server") });
  });

  it(bigFilesOn ? "with the separate way awake the count sees calls" : "calls no function of the separate way for very large files", async () => {
    const s = stack();
    const first = s.laptop!;
    const second = await s.addLaptop(SECOND, { env: machine("second") });
    const server = s.runner!.spaceRoot(s.space.davName);
    const at = (l: Laptop, name: string) => join(l.spacePath, "train", name);
    const arrives = (root: string, name: string, bytes: Buffer) => waitFor(`${name} is in ${root}`, () => {
      const p = join(root, "train", name);
      return existsSync(p) && sha256(readFileSync(p)) === sha256(bytes) ? true : undefined;
    }, { timeoutMs: MOVE_MS, intervalMs: 300 });
    /** The daemons and the server's program of the whole day: each has to have left its count. */
    const programs: [string, number][] = [];
    const seen = (l: Laptop, name: string) => programs.push([name, l.daemon!.pid!]);
    seen(first, "first");
    seen(second, "second");
    if (bigFilesOn) new DataWay(first, s.machine.device.deviceId, s.runner!); // else data/ has no way to the server, and nothing starts

    const model = noise("model", 40 * MIB);
    const set = noise("set", 9 * MIB);
    writeOld(at(first, ".gitignore"), "data/\n");
    writeOld(at(first, "main.py"), "print('one')\n");
    writeOld(at(first, "data/set.bin"), set);
    writeOld(at(first, "model.safetensors"), model);
    await arrives(second.spacePath, "model.safetensors", model);

    await serverIsUp(s);
    programs.push(["server", s.provider!.current!.pid!]);
    for (const on of [undefined, SECOND]) {
      const name = on ?? "server";
      await runs(first, "train", `cksum model.safetensors && mkdir -p out && echo ${name} > out/${name}.txt`, on);
      await arrives(first.spacePath, `out/${name}.txt`, Buffer.from(`${name}\n`));
    }
    await arrives(server, "model.safetensors", model);

    const better = noise("better", 41 * MIB);
    writeOld(at(second, "model.safetensors"), better);
    for (const root of [first.spacePath, server]) await arrives(root, "model.safetensors", better);
    renameSync(at(first, "model.safetensors"), at(first, "best.safetensors"));
    for (const root of [second.spacePath, server]) await arrives(root, "best.safetensors", better);
    await waitFor("the old name is gone", () => (existsSync(at(second, "model.safetensors")) ? undefined : true), { timeoutMs: MOVE_MS });

    await first.stop();
    await second.stop();
    const [mine, yours] = [noise("mine", 33 * MIB), noise("yours", 33 * MIB)];
    writeOld(at(first, "best.safetensors"), mine);
    writeOld(at(second, "best.safetensors"), yours);
    await first.start();
    seen(first, "first");
    await arrives(server, "best.safetensors", mine);
    await second.start();
    seen(second, "second");
    for (const l of [first, second]) {
      await waitFor("both versions are here", (now) => {
        const names = readdirSync(join(l.spacePath, "train")).filter((n) => n.startsWith("best"));
        now.value = names;
        return names.length === 2 && names.some((n) => CONFLICT_COPY.test(n)) &&
          JSON.stringify(names.map((n) => sha256(readFileSync(at(l, n)))).sort()) === JSON.stringify([mine, yours].map(sha256).sort()) ? true : undefined;
      }, { timeoutMs: MOVE_MS });
    }

    await s.phone.machineAction("stop", {}, [200, 202]);
    await waitFor("the server is off", () => (s.provider!.current?.running !== true ? true : undefined), { timeoutMs: MOVE_MS });
    rmSync(at(first, "best.safetensors"));
    await waitFor("it is gone on the second computer", () => (existsSync(at(second, "best.safetensors")) ? undefined : true), { timeoutMs: MOVE_MS });
    await serverIsUp(s);
    programs.push(["server", s.provider!.current!.pid!]);
    await waitFor("and on the server, which was off", () => (existsSync(join(server, "train", "best.safetensors")) ? undefined : true), { timeoutMs: MOVE_MS });
    for (const words of [["status"], ["jobs"]]) await first.cliOk(...words);
    if (!bigFilesOn) {
      expect(readFileSync(at(first, "data/set.bin")).equals(set), "what git ignores is as it was").toBe(true);
      expect([existsSync(at(second, "data")), existsSync(join(server, "train", "data"))], "and nowhere else").toEqual([false, false]);
      const err = await s.phone.web("GET", `/v1/data?spaceId=${s.space.spaceId}`).catch((e: unknown) => e);
      expect((err as HttpError).body?.code).toBe("not_supported");
    }

    // A program writes its count when it ends.
    await s.phone.machineAction("stop", {}, [200, 202]);
    await waitFor("the server is off", () => (s.provider!.current?.running !== true ? true : undefined), { timeoutMs: MOVE_MS });
    await first.stop();
    await second.stop();
    for (const [name, pid] of programs) {
      expect(readdirSync(join(counts, name)).filter((f) => new RegExp(`^covcounters\\..+\\.${pid}\\.\\d+$`).test(f)), `program ${pid} on ${name} left its count`).not.toEqual([]);
    }
    const functions = execFileSync("go", ["tool", "covdata", "func", `-i=${["first", "second", "server"].map((n) => join(counts, n)).join(",")}`], { cwd: APP, encoding: "utf8" })
      .split("\n").filter((l) => l.includes("/internal/"));
    expect(functions.length, "the functions of the four packages").toBeGreaterThan(200);
    const called = functions.filter((l) => !/\s0\.0%$/.test(l));
    if (bigFilesOn) expect(called.length).toBeGreaterThan(50);
    else expect(called).toEqual([]);
    rmSync(counts, { recursive: true });
  }, 6 * MOVE_MS);
});
