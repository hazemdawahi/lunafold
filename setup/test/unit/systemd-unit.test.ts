import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { buildUnit } from "../../src/lib/systemd-unit.ts";

const PATH = "/home/o/.lunafold/bin:/usr/bin:/bin";

describe("the systemd user unit", () => {
  it("is the one of config.md §7", () => {
    const contract = readFileSync(new URL("../../../contracts/config.md", import.meta.url), "utf8");
    const unit = /```ini\n(\[Unit\]\n[\s\S]*?)```/.exec(contract)?.[1] ?? "";
    expect(unit).toContain("ExecStart=%h/.lunafold/bin/lunafold daemon\n");
    expect(buildUnit({ path: PATH, env: {} })).toBe(unit.replace(/"PATH=<[^>]*>"/, `"PATH=${PATH}"`));
  });

  it("gives the program what it needs beside the PATH", () => {
    const lines = buildUnit({ path: PATH, env: { CLAUDE_CONFIG_DIR: "/data/claude work" } }).split("\n");
    expect(lines[lines.indexOf(`Environment="PATH=${PATH}"`) + 1]).toBe('Environment="CLAUDE_CONFIG_DIR=/data/claude work"');
  });

  // systemd 255 reads each of these back as the folder it was (`systemd --user --test` in a container).
  it.each([
    ["/opt/My Tools/bin", '"PATH=/opt/My Tools/bin"'],
    ["/opt/100%/bin", '"PATH=/opt/100%%/bin"'],
    ['/opt/a"b/bin', '"PATH=/opt/a\\"b/bin"'],
    ["/opt/a\\b/bin", '"PATH=/opt/a\\\\b/bin"'],
    ["/opt/$HOME/bin", '"PATH=/opt/$HOME/bin"'],
    ["/opt/a\nb/bin", '"PATH=/opt/a\\nb/bin"'],
  ])("keeps %j as it is", (path, item) => {
    expect(buildUnit({ path, env: {} })).toContain(`\nEnvironment=${item}\n`);
  });
});
