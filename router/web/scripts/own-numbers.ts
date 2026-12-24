// The numbers of config.md §9 are one object (contracts/ts, DEFAULTS), and most of them are the hub's and the devices'. The
// page would load them all before its first screen, so its build leaves out the ones that it has no use for.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Plugin } from "vite";

const NUMBERS = /^export const DEFAULTS = \{\n[\s\S]*?^\} as const;$/m;

/**
 * `contracts` (contracts/ts/src/index.ts) without the numbers whose names stand nowhere else, neither in it nor in
 * `sources`: a name can be read as `D.name`, or stand as a word in a list (SettingsForm).
 */
export function ownNumbers(contracts: string, sources: string[]): string {
  const words = new Set([contracts.replace(NUMBERS, ""), ...sources].join("\n").match(/\w+/g));
  const kept = (line: string) => {
    const name = /^ {2}(\w+): /.exec(line)?.[1];
    return name === undefined || words.has(name);
  };
  return contracts.replace(NUMBERS, (all) => all.split("\n").filter(kept).join("\n"));
}

export const texts = (dir: string, but?: string): string[] =>
  readdirSync(dir, { recursive: true, encoding: "utf8" })
    .filter((f) => /\.tsx?$/.test(f) && f !== but)
    .map((f) => readFileSync(join(dir, f), "utf8"));

/** `src`: the page's sources. `contracts`: the folder of the contracts' types. */
export const onlyOwnNumbers = (src: string, contracts: string): Plugin => ({
  name: "only-own-numbers",
  apply: "build",
  enforce: "pre",
  // By its end: a build in a folder behind a link, or on Windows, names it in another way than `contracts`.
  transform: (code, id) => (id.endsWith("/contracts/ts/src/index.ts") ? { code: ownNumbers(code, [...texts(src), ...texts(contracts, "index.ts")]), map: null } : null),
});
