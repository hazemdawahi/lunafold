// The same program between the machines and the hub, without a lie: it disturbs nothing. So what the other tests see comes
// from the lie and not from the program. Two computers and a server share files and run commands as always, no connection is
// cut, and no status says anything of the hub.
import { chmodSync, existsSync, readFileSync, renameSync, rmSync, symlinkSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { runs } from "../src/job.ts";
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME } from "../src/stack.ts";
import { waitFor } from "../src/wait.ts";
import { gate, has, hostileWorld, linesAbout, put, SECOND, SYNC_MS, treeOf } from "./world.ts";

describe.skipIf(gate.binaries === null)("an honest hub behind the program that can lie", () => {
  const world = hostileWorld({ idleExitS: 3600 });
  const welcomes = (id: string): number => world().hub.said.filter((m) => m.to === id && m.message.type === "welcome").length;
  /** A server connects anew at its first start, for its paths and for its new token: from its first command on it stays. */
  let ofServer = 0;

  /** Both computers have the same, and it is what `one` has. */
  const same = async (): Promise<void> => {
    const { one, two } = world();
    await waitFor("both computers have the same", (seen) => {
      const [a, b] = [treeOf(one.spacePath), treeOf(two.spacePath)];
      seen.value = [...new Set([...a.keys(), ...b.keys()])].filter((p) => a.get(p) !== b.get(p));
      return (seen.value as string[]).length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  };

  it("brings files, names, modes, links and deletes both ways", async () => {
    const { one, two } = world();
    put(one, "plain/a.md", "one\n");
    put(one, "plain/run.sh", "#!/bin/sh\necho hello\n", 0o755);
    put(one, "plain/big.bin", Buffer.alloc(9 * 1024 * 1024, 7));
    symlinkSync("a.md", join(one.spacePath, "plain", "link"));
    await has(two, "plain/big.bin", Buffer.alloc(9 * 1024 * 1024, 7));
    await same();
    put(two, "plain/a.md", "two\n");
    chmodSync(join(two.spacePath, "plain", "run.sh"), 0o644);
    await has(one, "plain/a.md", "two\n");
    renameSync(join(one.spacePath, "plain", "a.md"), join(one.spacePath, "plain", "b.md"));
    rmSync(join(one.spacePath, "plain", "big.bin"));
    await has(two, "plain/b.md", "two\n");
    await waitFor("the deleted file is gone there", () => (existsSync(join(two.spacePath, "plain", "big.bin")) ? undefined : true), { timeoutMs: SYNC_MS });
    await same();
  });

  it("runs a command on the other computer and on the server, and brings its output and its file", async () => {
    const { s, one, two } = world();
    put(one, "work/README.md", "work\n");
    await has(two, "work/README.md", "work\n");
    expect(await runs(one, "work", "echo said on $((40 + 2)); echo made > made.txt", SECOND)).toContain("said on 42");
    await has(one, "work/made.txt", "made\n");
    await serverHolds(s, "work/README.md");
    ofServer = welcomes(s.machine.device.deviceId);
    expect(await runs(one, "work", "echo said on $((50 + 2)); echo there > there.txt")).toContain("said on 52");
    await has(two, "work/there.txt", "there\n");
    expect(readFileSync(join(s.runner!.spaceRoot(s.space.davName), "work", "made.txt"), "utf8")).toBe("made\n");
    await same();
  });

  it("cuts no connection, and no status names the hub", async () => {
    const { s, one, two, oneId, twoId } = world();
    expect([oneId, twoId, s.machine.device.deviceId].map(welcomes), "how often each of them connected").toEqual([1, 1, ofServer]);
    for (const l of [one, two]) {
      const status = await waitFor("in sync", async (seen) => {
        seen.value = (await l.cli("status")).stdout;
        return /in sync/.test(String(seen.value)) ? String(seen.value) : undefined;
      }, { timeoutMs: SYNC_MS });
      expect([...linesAbout(status, ""), ...status.split("\n").filter((x) => x.includes(MACHINE_NAME))], status).toEqual([]);
    }
  });
});
