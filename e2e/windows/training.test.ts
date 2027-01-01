// The pretended training for a real Windows PC (e2e/real/training.ps1), as `lunafold run` starts it there: it has to leave what
// the scripts for real machines look for. It shows nothing about Lunafold, and only Windows has Windows PowerShell.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it } from "vitest";
import { checkTraining, linesOf } from "../real/training.ts";
import { E2E_ROOT, WINDOWS } from "../src/paths.ts";

it.skipIf(!WINDOWS)("the training for a PC writes what the hour with a running command reads", () => {
  const dir = mkdtempSync(join(tmpdir(), "lunafold training "));
  try {
    copyFileSync(join(E2E_ROOT, "real", "training.ps1"), join(dir, "training.ps1"));
    writeFileSync(join(dir, "input.bin"), "new");
    const out = execFileSync("powershell", ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "training.ps1", "11", "0.01"], { cwd: dir, encoding: "utf8" });
    expect(checkTraining(dir, 11)).toMatchObject({ broken: [], ended: true });
    expect(linesOf(join(dir, "read.txt"))).toEqual([createHash("sha256").update("new").digest("hex")]);
    expect(out.replaceAll("\r", "")).toBe(readFileSync(join(dir, "log.txt"), "utf8"));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
