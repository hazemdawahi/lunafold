// A Windows PC for tests on any system: its registry behind reg.exe, its files, its clock, and how a program there reads
// the line it was started with.
import type { ExecResult } from "../../src/io/types.ts";
import { fakeExec, type Ran } from "./fake-exec.ts";

type Value = string | number | Uint8Array;
const printed = (value: Value): string =>
  typeof value === "string" ? `REG_SZ    ${value}` : typeof value === "number" ? `REG_DWORD    0x${value.toString(16)}` : `REG_BINARY    ${Buffer.from(value).toString("hex").toUpperCase()}`;

export interface FakePc {
  /** `HKCU\Software\X` → its values by name. */
  registry?: Record<string, Record<string, Value>>;
  /** Every other program than reg.exe. */
  runs?: (r: Ran) => Partial<ExecResult>;
}

export const PC_ENV = { SystemRoot: "C:\\Windows", Path: "C:\\Windows\\System32;C:\\Program Files\\nodejs" };

/** Prints a value as reg.exe of Windows 11 does. */
export function fakePc({ registry = {}, runs = () => ({}) }: FakePc = {}) {
  const { exec, ran } = fakeExec((r) => {
    if (!r.cmd.endsWith("\\reg.exe")) return runs(r);
    const [verb, key = "", , name = ""] = r.args;
    const value = registry[key]?.[name];
    if (value === undefined) return { code: 1, stderr: "ERROR: The system was unable to find the specified registry key or value.\r\n" };
    if (verb === "delete" && r.args.at(-1) === "/f") {
      delete registry[key]?.[name];
      return { stdout: "The operation completed successfully.\r\n" };
    }
    if (verb !== "query") throw new Error(`reg.exe ${verb}: it would ask, or nobody uses it`);
    return { stdout: `\r\n${key}\r\n    ${name}    ${printed(value)}\r\n\r\n` };
  });
  return { exec, ran, env: PC_ENV, registry };
}

/** The words that a program finds in a line (Microsoft's rules for `argv`: a `\` counts only in front of a quote). */
export function argvOf(line: string): string[] {
  const words: string[] = [];
  let word: string | null = null;
  let quoted = false;
  for (let i = 0; i < line.length; i++) {
    const slashes = /^\\*/.exec(line.slice(i))?.[0].length ?? 0;
    if (slashes > 0 && line[i + slashes] === '"') {
      word = (word ?? "") + "\\".repeat(slashes >> 1);
      i += slashes - 1;
      if (slashes % 2 === 1) {
        word += '"';
        i++;
      }
    } else if (line[i] === '"') {
      quoted = !quoted;
      word ??= "";
    } else if (line[i] === " " && !quoted) {
      if (word !== null) words.push(word);
      word = null;
    } else word = (word ?? "") + line[i];
  }
  if (word !== null) words.push(word);
  return words;
}

/** Files of a PC whose programs can be held: a rename of or onto such a path fails with its code, so many times. */
export function fakeDisk(files: Record<string, string>) {
  const held = new Map<string, { code: string; times: number }>();
  const error = (code: string) => Object.assign(new Error(code), { code });
  const disk = {
    files: new Map(Object.entries(files)),
    held,
    async writeFileAtomic(path: string, data: string | Uint8Array) {
      disk.files.set(path, typeof data === "string" ? data : new TextDecoder().decode(data));
    },
    async rename(from: string, to: string) {
      for (const path of [from, to]) {
        const h = held.get(path);
        if (h !== undefined && h.times-- > 0) throw error(h.code);
      }
      const data = disk.files.get(from);
      if (data === undefined) throw error("ENOENT");
      disk.files.delete(from);
      disk.files.set(to, data);
    },
    async remove(path: string) {
      if (held.has(path)) throw error("EPERM");
      disk.files.delete(path);
    },
    async readdir(dir: string) {
      return [...disk.files.keys()].filter((p) => p.startsWith(`${dir}\\`)).map((p) => p.slice(dir.length + 1));
    },
    async stat(path: string) {
      const data = disk.files.get(path);
      return data === undefined ? null : { isFile: true, isDirectory: false, mode: 0o666, size: data.length, id: path };
    },
  };
  return disk;
}

/** A clock that only moves when somebody sleeps. */
export function fakeClock() {
  let now = 1_000;
  const slept: number[] = [];
  return {
    slept,
    now: () => now,
    async sleep(ms: number) {
      slept.push(ms);
      now += ms;
    },
  };
}

/** The start of a program for Windows as a linker writes it, with a certificate table of `signature` bytes. */
export function fakeProgram({ bits = 64, signature = 0 }: { bits?: 32 | 64; signature?: number } = {}): Uint8Array {
  const bytes = new Uint8Array(1024);
  const view = new DataView(bytes.buffer);
  const pe = 0x80;
  const optional = pe + 24;
  const tables = optional + (bits === 64 ? 112 : 96);
  bytes.set([0x4d, 0x5a]);
  view.setUint32(0x3c, pe, true);
  view.setUint32(pe, 0x4550, true);
  view.setUint16(optional, bits === 64 ? 0x20b : 0x10b, true);
  view.setUint32(tables - 4, 16, true);
  view.setUint32(tables + 32, signature === 0 ? 0 : 900, true);
  view.setUint32(tables + 36, signature, true);
  return bytes;
}
