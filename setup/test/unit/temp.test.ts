// Setup's temporary folders on a real disk: whose they are, how long they live, and which ones of an earlier run go. Everybody
// can write to /tmp, so a name proves nothing.
import { chmodSync, mkdirSync, mkdtempSync, readdirSync, realpathSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { nodeFs } from "../../src/io/fs.ts";
import { ending, freeFs, heldFs, standStill } from "../../src/io/over.ts";
import { dropTempDir, liveTempDirs, openTempDir, removeStaleTempDirs, SIGN_IN_PREFIX, staleTempDirs, TEMP_PREFIXES, withTempDir } from "../../src/lib/temp.ts";
import { FakeFs } from "../helpers/fake-fs.ts";

const fs = nodeFs();
const uid = process.getuid?.() ?? 0;
const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});
/** A temporary folder of its own, as `sys.tmpdir`. */
const place = (): string => {
  const dir = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-test-")));
  temps.push(dir);
  return dir;
};
const folder = (path: string, mode = 0o700): string => {
  mkdirSync(path);
  chmodSync(path, mode);
  return path;
};

describe("a temporary folder", () => {
  it("is new, for this user alone, and counts as in use until it is gone", async () => {
    const tmp = place();
    const [one, two] = [await openTempDir(fs, tmp, SIGN_IN_PREFIX), await openTempDir(fs, tmp, SIGN_IN_PREFIX)];
    expect(one).toMatch(/\/lunafold-cf-[A-Za-z0-9]{6}$/);
    expect(two).not.toBe(one);
    expect(statSync(one).mode & 0o7777).toBe(0o700);
    expect(liveTempDirs()).toEqual(expect.arrayContaining([one, two]));
    writeFileSync(join(one, "login"), "x");
    // What this run uses is no leftover.
    expect(await staleTempDirs(fs, tmp, uid, [SIGN_IN_PREFIX])).toEqual([]);
    for (const dir of [one, two]) await dropTempDir(fs, dir);
    // Twice, as a signal in the middle of the first one would.
    await dropTempDir(fs, one);
    expect(readdirSync(tmp)).toEqual([]);
    expect(liveTempDirs().filter((d) => d.startsWith(tmp))).toEqual([]);
  });

  it("stays in use when it could not be deleted, so that the end of the run tries again", async () => {
    const fake = new FakeFs();
    const dir = await openTempDir(fake, "/tmp/stays", SIGN_IN_PREFIX);
    fake.fault("remove", dir, "EPERM");
    await expect(dropTempDir(fake, dir)).rejects.toThrow("EPERM");
    expect(liveTempDirs()).toContain(dir);
    fake.faults.clear();
    await dropTempDir(fake, dir);
    expect(liveTempDirs()).not.toContain(dir);
  });

  it("goes when the work in it fails", async () => {
    const tmp = place();
    await expect(
      withTempDir(fs, tmp, TEMP_PREFIXES.wrangler, async (dir) => {
        writeFileSync(join(dir, "x"), "x");
        throw new Error("it failed");
      }),
    ).rejects.toThrow("it failed");
    expect(readdirSync(tmp)).toEqual([]);
  });
});

describe("what an earlier run left", () => {
  it("is a real folder of this user with mode 0700, and nothing else with such a name", async () => {
    const tmp = place();
    const left = folder(join(tmp, "lunafold-cf-left01"));
    const elsewhere = folder(join(tmp, "somebody-elses"));
    writeFileSync(join(elsewhere, "kept"), "x");
    symlinkSync(elsewhere, join(tmp, "lunafold-cf-link01"));
    writeFileSync(join(tmp, "lunafold-cf-file01"), "x", { mode: 0o700 });
    for (const [name, mode] of [["open01", 0o755], ["open02", 0o770], ["open03", 0o1700], ["less01", 0o500]] as const) folder(join(tmp, `lunafold-cf-${name}`), mode);
    folder(join(tmp, "my-lunafold-cf-notes"));
    expect(await staleTempDirs(fs, tmp, uid, [SIGN_IN_PREFIX])).toEqual([left]);
    expect(await staleTempDirs(fs, tmp, uid + 1, [SIGN_IN_PREFIX])).toEqual([]);
    chmodSync(join(tmp, "lunafold-cf-less01"), 0o700);
  });

  it("is nothing where the temporary folder cannot be read", async () => {
    const fake = new FakeFs();
    fake.fault("readdir", "/tmp/closed", "EACCES");
    expect(await staleTempDirs(fake, "/tmp/closed", 501, [SIGN_IN_PREFIX])).toEqual([]);
    expect(await staleTempDirs(fs, join(place(), "missing"), uid, [SIGN_IN_PREFIX])).toEqual([]);
  });

  it("goes, but for a sign-in, which has to be ended first", async () => {
    const tmp = place();
    const mine = Object.values(TEMP_PREFIXES).map((prefix) => `${prefix}left01`);
    for (const name of [...mine, "lunafold-cf-left01", "lunafold-notes"]) folder(join(tmp, name));
    mkdirSync(join(tmp, mine[0] ?? "", "deep", "er"), { recursive: true });
    expect((await removeStaleTempDirs(fs, tmp, uid)).sort()).toEqual([...mine].sort());
    expect(readdirSync(tmp).sort()).toEqual(["lunafold-cf-left01", "lunafold-notes"]);
  });

  it("one that cannot be removed holds up neither the others nor the run", async () => {
    const fake = new FakeFs();
    const [stays, goes] = ["/tmp/x/lunafold-secrets-a", "/tmp/x/lunafold-secrets-b"];
    for (const dir of [stays, goes]) fake.mkdirSync(dir, 0o700);
    fake.fault("remove", stays, "EPERM");
    expect(await removeStaleTempDirs(fake, "/tmp/x", 501)).toEqual(["lunafold-secrets-b"]);
    expect([fake.isDir(stays), fake.isDir(goes)]).toEqual([true, false]);
    // One of which nothing can be said is left alone.
    fake.mkdirSync(goes, 0o700);
    fake.fault("lstat", goes, "EACCES");
    expect(await removeStaleTempDirs(fake, "/tmp/x", 501)).toEqual([]);
  });
});

// The last one: a run that is over stays over.
it("after a signal the run writes no file more, but its end still finds every folder and takes it away", async () => {
  const tmp = place();
  const files = heldFs(fs);
  const [first, late] = [vi.fn(), vi.fn()];
  void files.writeFileAtomic(join(tmp, "first"), "", 0o600).then(first);
  const made = openTempDir(files, tmp, SIGN_IN_PREFIX);
  standStill();
  // Its folder was already on its way, so its name is still heard.
  const dir = await made;
  expect(liveTempDirs()).toContain(dir);
  void files.writeFileAtomic(join(dir, "late"), "", 0o600).then(late);
  await vi.waitFor(() => expect(readdirSync(tmp)).toContain("first"));
  await new Promise((r) => setTimeout(r, 100));
  expect([first, late].map((heard) => heard.mock.calls.length)).toEqual([0, 0]);
  expect(readdirSync(dir)).toEqual([]);
  // The work that ends the run, and the install that a signal stops in its own way.
  await ending(() => files.writeFileAtomic(join(tmp, "kept"), "", 0o600));
  await freeFs(files).writeFileAtomic(join(tmp, "kept too"), "", 0o600);
  await ending(() => dropTempDir(files, dir));
  expect(readdirSync(tmp).sort()).toEqual(["first", "kept", "kept too"]);
});
