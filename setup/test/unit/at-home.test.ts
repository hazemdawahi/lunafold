import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it } from "vitest";
import type { ExecResult } from "../../src/io/types.ts";
import { ssh } from "../../src/io/tools.ts";
import { atHome } from "../../src/lib/at-home.ts";
import { TAKE_BACK } from "../../src/steps/uninstall.ts";

const answer = (code: number | null, stdout: string): ExecResult => ({ code, stdout, stderr: "" }) as ExecResult;

it.each<[string, ExecResult | null, boolean]>([
  ["yes", answer(0, "yes\n"), true],
  ["maybe", answer(0, "maybe\n"), false],
  ["no", answer(0, "no\n"), false],
  ["an older program", answer(2, "yes\n"), false],
  ["no program", null, false],
])("only a sure yes counts: %s", async (_what, result, is) => {
  const calls: string[][] = [];
  const run = async (cmd: string, args: string[]) => {
    calls.push([cmd, ...args]);
    if (result === null) throw new Error("ENOENT");
    return result;
  };
  expect(await atHome(run, "/bin/lunafold", "192.168.1.20/24", "aa:bb:cc:dd:ee:01")).toBe(is);
  expect(calls).toEqual([["/bin/lunafold", "at-home", "192.168.1.20/24", "aa:bb:cc:dd:ee:01"]]);
  expect(await atHome(run, "/bin/lunafold", "", "")).toBe(false);
  expect(calls).toHaveLength(1);
});

it("a look over ssh can ask nobody, and shows nothing", async () => {
  const calls: { args: string[]; inherit?: boolean }[] = [];
  const shell = ssh({
    run: async (_cmd: string, args: string[], o?: { inherit?: boolean }) => {
      calls.push({ args, inherit: o?.inherit });
      return answer(255, "");
    },
  } as never);
  expect(await shell.look("box", "true")).toBe("");
  expect(calls[0]?.args).toContain("BatchMode=yes");
  expect(calls[0]?.inherit).toBeUndefined();
  await expect(shell.look("-oProxyCommand=x", "true")).rejects.toMatchObject({ code: "usage" });
  expect(calls).toHaveLength(1);
});

it("the printed command takes the pieces back, the last one first, and keeps what failed", () => {
  const root = mkdtempSync(join(tmpdir(), "lunafold-back-"));
  try {
    const there = join(root, "lunafold-machine");
    const run = () => spawnSync("/bin/sh", ["-c", TAKE_BACK.replaceAll("/var/lib/lunafold", root).replace(/^sudo /, "")], { encoding: "utf8" });
    // A server without pieces: nothing happens.
    expect(run()).toMatchObject({ status: 0, stdout: "", stderr: "" });
    mkdirSync(join(there, "pieces"), { recursive: true });
    for (const n of ["10-power", "20-gpu", "30-admin"]) writeFileSync(join(there, "pieces", `${n}.sh`), `echo "${n} $*" >> ${root}/log\n[ ! -e ${root}/fail-${n} ]\n`);
    writeFileSync(join(there, "pieces", "notes.txt"), "");
    writeFileSync(join(root, "fail-20-gpu"), "");
    const all = ["30-admin", "20-gpu", "10-power"].map((n) => `${n} remove --name lunafold-machine\n`).join("");
    run();
    expect(readFileSync(join(root, "log"), "utf8")).toBe(all);
    expect(readFileSync(join(there, "pieces", "10-power.sh"), "utf8")).toContain("10-power");
    rmSync(join(root, "fail-20-gpu"));
    run();
    expect(readFileSync(join(root, "log"), "utf8")).toBe(all + all);
    expect(() => readFileSync(join(there, "pieces", "10-power.sh"))).toThrow(/ENOENT/);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
