// Finds marked values in what a run left behind: every byte of every file below a folder, and a device's log by level.
import { randomInt } from "node:crypto";
import { lstatSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

/** A value that is nowhere else, so that a find names its source. */
export function marker(): string {
  return `lfm-${Array.from({ length: 8 }, () => String.fromCharCode(97 + randomInt(26))).join("")}`;
}

/** Three times: the end of a database page can cut one of them in two. */
export function thrice(value: string): string {
  return `${value} ${value} ${value}`;
}

/** What `read` returns, or null for a file that is not there, such as a running device's temporary one. */
function ifThere<T>(read: () => T): T | null {
  try {
    return read();
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw err;
  }
}

/** Every file at or below `path`; links are not followed. */
export function filesIn(path: string): string[] {
  const st = ifThere(() => lstatSync(path));
  if (st?.isFile()) return [path];
  return st?.isDirectory() ? (ifThere(() => readdirSync(path)) ?? []).flatMap((name) => filesIn(join(path, name))) : [];
}

/** value → place → the files that hold it. A file counts for the first of `roots` it lies in. */
export function search<P extends string>(roots: [place: P, path: string][], values: string[]): Map<string, Map<P, string[]>> {
  const found = new Map(values.map((v) => [v, new Map<P, string[]>()]));
  const read = new Set<string>();
  for (const [place, path] of roots) {
    for (const file of filesIn(path)) {
      if (read.has(file)) continue;
      read.add(file);
      const bytes = ifThere(() => readFileSync(file));
      for (const [value, places] of found) if (bytes?.includes(value)) places.set(place, [...(places.get(place) ?? []), file]);
    }
  }
  return found;
}

/**
 * The lines of a device's log above `debug`, where no path may be (machine.md §1.8). A line that is not JSON counts too
 * (a crash); the harness's own lines (proc.ts) do not.
 */
export function linesAboveDebug(file: string): string[] {
  return readFileSync(file, "utf8")
    .split("\n")
    .filter((line) => {
      if (line === "" || line.startsWith("--- ")) return false;
      try {
        return (JSON.parse(line) as { level?: unknown }).level !== "DEBUG";
      } catch {
        return true;
      }
    });
}
