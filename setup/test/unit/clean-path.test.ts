import { mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { cleanPath, realPath } from "../../src/lib/clean-path.ts";

const temps: string[] = [];
const tempDir = () => {
  const d = mkdtempSync(join(tmpdir(), "lunafold-path-test-"));
  temps.push(d);
  return d;
};
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});

const SYSTEM = "/usr/bin:/bin:/usr/sbin:/sbin";

describe("the PATH that stays (config.md §7)", () => {
  it("loses what npx and npm put in front, and keeps the owner's own order", () => {
    // What `npx lunafold` gets in ~/dev/app with npm 10.9.4: its cache first, then node_modules/.bin of every folder above.
    const npx = [
      "/Users/o/.npm/_npx/5b2f7c0a1d2e3f40/node_modules/.bin",
      "/Users/o/dev/app/node_modules/.bin",
      "/Users/o/dev/node_modules/.bin",
      "/Users/o/node_modules/.bin",
      "/Users/node_modules/.bin",
      "/node_modules/.bin",
      "/opt/homebrew/lib/node_modules/npm/node_modules/@npmcli/run-script/lib/node-gyp-bin",
    ];
    const own = ["/Users/o/.local/bin", "/opt/homebrew/bin", "/usr/bin", "/bin", "/opt/homebrew/bin"];
    expect(cleanPath([...npx, ...own].join(":"))).toBe(own.join(":"));
  });

  it.each([
    ["an npx cache that lies elsewhere", "/tmp/npm-cache/_npx/ab12", ""],
    ["a slash at the end", "/a/node_modules/.bin/", ""],
    ["a way round it", "/a/node_modules/x/../.bin", ""],
    ["a doubled slash", "/a/node_modules//.bin", ""],
    ["an empty entry", "", ""],
    ["the folder it stands in", ".", ""],
    ["a relative folder", "node_modules/.bin", ""],
    ["a tilde that no shell expanded", "~/bin", ""],
    ["node_modules without .bin", "/a/node_modules/tool/bin", "/a/node_modules/tool/bin:"],
    ["a name that only begins like one", "/a/node_modules/.binaries", "/a/node_modules/.binaries:"],
    ["another folder called _npx-tools", "/a/_npx-tools", "/a/_npx-tools:"],
    ["a folder with spaces", "/mnt/c/Program Files/Git/cmd", "/mnt/c/Program Files/Git/cmd:"],
  ])("%s", (_name, entry, kept) => {
    expect(cleanPath(`${entry}:/usr/bin`)).toBe(`${kept}/usr/bin`);
    expect(cleanPath(`/usr/bin:${entry}`)).toBe(kept === "" ? "/usr/bin" : `/usr/bin:${entry}`);
  });

  it("loses every folder inside the linked one, by its name and by where a link leads", () => {
    const path = "/Users/o/dev:/Users/o/dev/tools/bin:/Users/o/dev/app/../bin:/Users/o/dev-tools/bin:/Users/o/bin";
    expect(cleanPath(path, "/Users/o/dev")).toBe("/Users/o/dev-tools/bin:/Users/o/bin");
    expect(cleanPath(path, "/Users/o/dev/")).toBe("/Users/o/dev-tools/bin:/Users/o/bin");
    expect(cleanPath(path)).toBe(path);

    const t = tempDir();
    for (const d of ["disk/dev/bin", "own", "links"]) mkdirSync(join(t, d), { recursive: true });
    symlinkSync(join(t, "disk/dev"), join(t, "links/dev")); // the linked folder is a link
    symlinkSync(join(t, "disk/dev/bin"), join(t, "links/bin")); // a folder outside leads into it
    const own = join(t, "own");
    for (const linked of [join(t, "links/dev"), join(t, "disk/dev")]) {
      for (const bin of [join(t, "disk/dev/bin"), join(t, "links/dev/bin"), join(t, "links/bin"), realpathSync(join(t, "links/bin"))]) {
        expect(cleanPath(`${bin}:${own}`, linked)).toBe(own);
      }
    }
  });

  it.runIf(process.platform === "darwin")("macOS: the same folder in other letters is inside too", () => {
    const t = tempDir();
    mkdirSync(join(t, "Dev", "bin"), { recursive: true });
    expect(cleanPath(`${join(t, "dev", "BIN")}:/usr/bin`, join(t, "Dev"))).toBe("/usr/bin");
  });

  it("is never empty: an empty PATH would mean the folder it stands in", () => {
    for (const path of [undefined, "", ":", ".", "/a/node_modules/.bin", "/w/dev/bin"]) expect(cleanPath(path, "/w/dev")).toBe(SYSTEM);
  });

  it("changes nothing the second time", () => {
    for (const path of ["/a/node_modules/.bin:/x::/usr/bin", "", SYSTEM]) expect(cleanPath(cleanPath(path))).toBe(cleanPath(path));
  });
});

describe("the real folder for npm", () => {
  it("is where a link leads, and a folder that is not there yet stays as it is", () => {
    const at = realpathSync.native(tempDir());
    mkdirSync(join(at, "home", "agents"), { recursive: true });
    symlinkSync(join(at, "home"), join(at, "link"));
    expect(realPath(join(at, "link", "agents"))).toBe(join(at, "home", "agents"));
    expect(realPath(join(at, "link", "none"))).toBe(join(at, "link", "none"));
  });
});
