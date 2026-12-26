// The search of the marked-secrets test (../secrets.test.ts) has to see what is there: these files are small and made up.
import { mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { linesAboveDebug, marker, search, thrice } from "./search.ts";

describe("the search for marked values", () => {
  const dir = mkdtempSync(join(tmpdir(), "lunafold-e2e-search-"));
  afterAll(() => rmSync(dir, { recursive: true, force: true }));
  const put = (path: string, data: string | Buffer): string => {
    const file = join(dir, path);
    mkdirSync(join(file, ".."), { recursive: true });
    writeFileSync(file, data);
    return file;
  };

  it("finds a value between other bytes, in the first place its file lies in, and not behind a link", () => {
    const [a, b, none] = [marker(), marker(), marker()];
    const page = Buffer.concat([Buffer.alloc(4096, 0xff), Buffer.from(thrice(a)), Buffer.alloc(16)]);
    const db = put("disk/state/one.sqlite-wal", page);
    const log = put("disk/logs/daemon.log", `{"msg":"${b}"}\n`);
    symlinkSync(db, join(dir, "disk", "link"));
    const found = search([["log", join(dir, "disk", "logs")], ["disk", join(dir, "disk")], ["gone", join(dir, "nowhere")]], [a, b, none]);
    expect([...(found.get(a) ?? [])]).toEqual([["disk", [db]]]);
    expect([...(found.get(b) ?? [])]).toEqual([["log", [log]]]);
    expect(found.get(none)?.size).toBe(0);
  });

  it("takes a log's lines above debug, those that are no JSON too, and not the harness's own", () => {
    const line = (level: string) => JSON.stringify({ time: "2026-12-22T10:00:00Z", level, msg: "x" });
    const file = put("runner.log", ["--- 2026-12-22T10:00:00Z start runner#1", line("DEBUG"), line("INFO"), line("WARN"), "panic: x", ""].join("\n"));
    expect(linesAboveDebug(file)).toEqual([line("INFO"), line("WARN"), "panic: x"]);
  });
});
