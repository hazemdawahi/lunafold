// Big files between the computers and the servers of a run (contracts/data-moves.md): the way to a server with the
// stand-in ssh, files that are big and take little room, and what the page says of them.
import { spawnSync } from "node:child_process";
import { createCipheriv, createHash } from "node:crypto";
import { closeSync, existsSync, fstatSync, ftruncateSync, mkdirSync, openSync, readdirSync, readFileSync, readSync, renameSync, rmSync, statSync, utimesSync, writeFileSync, writeSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import type { DataLine, DataView } from "../../contracts/ts/src/data-moves.ts";
import type { Laptop, Runner } from "./instances.ts";
import type { Phone } from "./phone.ts";
import { waitFor } from "./wait.ts";

export const MIB = 1024 * 1024;
export const GIB = 1024 * MIB;

/** Any time long ago: a file that nobody changed for a while needs no wait. */
const LONG_AGO = new Date("2026-01-02T03:04:05.000Z");
const PIECE = 64 * 1024;

/** Bytes that are always the same for a seed, and that nothing can make smaller. */
export function noise(seed: string, size: number): Buffer {
  const key = createHash("sha256").update(seed).digest();
  return createCipheriv("aes-256-ctr", key, Buffer.alloc(16)).update(Buffer.alloc(size));
}

/** A file of `size` bytes: noise at its start, in its middle and at its end, and a hole everywhere else. */
export interface BigFile {
  size: number;
  seed: string;
}

const places = (f: BigFile): number[] => [0, Math.floor(f.size / 2 / PIECE) * PIECE, f.size - PIECE];

/** Where a file is written before it gets its name, so nobody sees half of it: Lunafold's own name for that never syncs. */
function beside(path: string): string {
  mkdirSync(dirname(path), { recursive: true });
  return join(dirname(path), `.lunafold-tmp-${createHash("sha256").update(path).digest("hex").slice(0, 16)}`);
}

/** The time comes last: the daemon takes an old file of that name for one that a crash left, and removes it. */
function name(fresh: string, path: string): void {
  renameSync(fresh, path);
  utimesSync(path, LONG_AGO, LONG_AGO);
}

export function writeBig(path: string, f: BigFile): void {
  const fresh = beside(path);
  const fd = openSync(fresh, "w");
  try {
    ftruncateSync(fd, f.size);
    places(f).forEach((at, i) => writeSync(fd, noise(`${f.seed}/${i}`, PIECE), 0, PIECE, at));
  } finally {
    closeSync(fd);
  }
  name(fresh, path);
}

/** null: the file is there and whole; else what is wrong. It reads the noise and a part of the holes, not all of it. */
export function wrongWith(path: string, f: BigFile): string | null {
  if (!existsSync(path) || !statSync(path).isFile()) return `${path} is no file`;
  const fd = openSync(path, "r");
  try {
    const { size } = fstatSync(fd);
    if (size !== f.size) return `${path} has ${size} bytes and not ${f.size}`;
    const got = Buffer.alloc(PIECE);
    const read = (at: number): Buffer => got.subarray(0, readSync(fd, got, 0, PIECE, at));
    for (const [i, at] of places(f).entries()) if (!read(at).equals(noise(`${f.seed}/${i}`, PIECE))) return `${path} has other bytes at ${at}`;
    for (let i = 1; i < 32; i++) {
      const at = Math.floor((f.size * i) / 32 / PIECE) * PIECE;
      if (!places(f).includes(at) && read(at).some((b) => b !== 0)) return `${path} has bytes in its hole at ${at}`;
    }
    return null;
  } finally {
    closeSync(fd);
  }
}

/** A file with these bytes that nobody changed for a while. */
export function writeOld(path: string, bytes: string | Buffer): void {
  const fresh = beside(path);
  writeFileSync(fresh, bytes);
  name(fresh, path);
}

/**
 * What a device believes of its disk (LUNAFOLD_TEST_DATA_DISK), so that no test fills a real one and 40 GB fit on any. It
 * reads the file at each look; without one it asks the system.
 */
export class SaidDisk {
  readonly env: Record<string, string>;

  constructor(private readonly file: string) {
    mkdirSync(dirname(file), { recursive: true });
    this.env = { LUNAFOLD_TEST_DATA_DISK: file };
  }

  has(free: number, total = 4_000 * GIB): void {
    writeFileSync(`${this.file}.new`, `${free} ${total}\n`);
    renameSync(`${this.file}.new`, this.file);
  }
}

/** The way from a computer to a server, as setup leaves it (data.md §6.2), but for a key: the stand-in ssh asks for none. */
export class DataWay {
  private readonly dir: string;
  private readonly binary: string;

  constructor(laptop: Laptop, machineId: string, runner: Runner) {
    this.dir = join(laptop.home, ".lunafold", "secrets", "data", machineId);
    this.binary = runner.o.binaries.lunafold;
    mkdirSync(this.dir, { recursive: true, mode: 0o700 });
    writeFileSync(join(this.dir, "server"), `${this.binary}\n${runner.data}\n`);
    writeFileSync(join(this.dir, "pids"), "");
    writeFileSync(join(this.dir, "new-config"), `Host data\n  HostName 192.0.2.1\n  Port 22\n  User me\n  HostKeyAlias ${machineId}\n`);
    renameSync(join(this.dir, "new-config"), join(this.dir, "config"));
  }

  /** The line breaks, and nothing gets through before mend. */
  cut(): void {
    writeFileSync(join(this.dir, "cut"), "");
    this.signal("SIGKILL");
  }

  mend(): void {
    rmSync(join(this.dir, "cut"), { force: true });
  }

  /** What is on its way stands still where it is, until goOn. */
  hold(): void {
    this.signal("SIGSTOP");
  }

  goOn(): void {
    this.signal("SIGCONT");
  }

  private signal(signal: NodeJS.Signals): void {
    for (const pid of new Set(readFileSync(join(this.dir, "pids"), "utf8").split("\n").map(Number))) {
      if (pid <= 1) continue;
      // Another program can have the number by now.
      const { stdout } = spawnSync("ps", ["-o", "command=", "-p", String(pid)], { encoding: "utf8" });
      if (!stdout.includes(`${this.binary} runner data-pipe`)) continue;
      try {
        process.kill(pid, signal);
      } catch (e) {
        if ((e as NodeJS.ErrnoException).code !== "ESRCH") throw e;
      }
    }
  }
}

/** The page's list of big files (`GET /v1/data`). */
export async function bigFiles(phone: Phone, spaceId: string): Promise<DataLine[]> {
  return (await phone.web<DataView>("GET", `/v1/data?spaceId=${encodeURIComponent(spaceId)}`)).body.lines;
}

/** Waits until the page's line of `path` is as `is` says; undefined: there is none. */
export async function waitForLine(phone: Phone, spaceId: string, path: string, what: string, is: (line: DataLine | undefined) => boolean, timeoutMs: number): Promise<void> {
  await waitFor(`${path}: ${what}`, async (seen) => {
    const line = (await bigFiles(phone, spaceId)).find((l) => l.path === path);
    seen.value = line ?? "no line";
    return is(line) ? true : undefined;
  }, { timeoutMs, intervalMs: 500 });
}

/** The daemon looks at every file of its workspaces now, and not when it next notices something. */
export const lookNow = (laptop: Laptop): Promise<unknown> => laptop.control.call("POST", "/v1/sync/rescan", {});

/**
 * What is in a server's own folder for big files, outside every workspace: `keep` has the trash too, and `partial` what is
 * on its way or being put in place. `root` is the runner's LUNAFOLD_DATA.
 */
export function setAside(root: string, part: "keep" | "partial"): string[] {
  const own = ownFolder.get(root) ?? list(root, 4).find((p) => basename(dirname(p)) === ".lunafold-data");
  if (own === undefined) return [];
  ownFolder.set(root, own);
  return list(join(own, part), 8);
}
const ownFolder = new Map<string, string>();

/** All paths below `dir`, some levels deep. What goes while it looks is not there. */
function list(dir: string, levels: number): string[] {
  try {
    return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
      const p = join(dir, e.name);
      return e.isDirectory() && levels > 1 ? [p, ...list(p, levels - 1)] : [p];
    });
  } catch (e) {
    if ((e as NodeJS.ErrnoException).code === "ENOENT") return [];
    throw e;
  }
}
