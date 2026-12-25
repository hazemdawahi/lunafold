// The numbers of config.md §9 are one object (contracts/ts, DEFAULTS), and most of them are the hub's and the devices'. So
// is the most of the list of errors (ERROR_CODES). The page would load them all before its first screen, so its build
// leaves out what it has no use for.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Plugin } from "vite";

const NUMBERS = /^export const DEFAULTS = \{\n[\s\S]*?^\} as const;$/m;
const ERRORS = /^export const ERROR_CODES = \{\n[\s\S]*?^\} as const/m;
// One that begins a line or stands behind a space: "image/*" and "https://" begin none.
const COMMENTS = /(?<=^|[\s{])(?:\/\*[\s\S]*?\*\/|\/\/ .*$)/gm;

/**
 * `contracts` (contracts/ts/src/index.ts) without the numbers that nobody reads: neither the contracts (`theirs`: their
 * other files) as `DEFAULTS.name`, nor the page, whose `sources` have the name as `D.name` or in a list (SettingsForm).
 */
export function ownNumbers(contracts: string, theirs: string[], sources: string[]): string {
  const code = (of: string[]) => of.join("\n").replace(COMMENTS, "");
  const read = new Set([...(code(sources).match(/\w+/g) ?? []), ...(code([contracts.replace(NUMBERS, ""), ...theirs]).match(/(?<=\bDEFAULTS\.)\w+/g) ?? [])]);
  const kept = (line: string) => {
    const name = /^ {2}(\w+): /.exec(line)?.[1];
    return name === undefined || read.has(name);
  };
  return contracts.replace(NUMBERS, (all) => all.split("\n").filter(kept).join("\n"));
}

/** `contracts` with the errors that can go away by themselves alone: of an error the page asks nothing else (api/errors.ts). */
export const ownErrors = (contracts: string): string =>
  contracts.replace(ERRORS, (all) => all.replace(/^ {2}(\w+): \{.*\},\n/gm, (row, name: string) => (row.includes("retryable: true") ? `  ${name}: { retryable: true },\n` : "")));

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
  transform: (code, id) => (id.endsWith("/contracts/ts/src/index.ts") ? { code: ownErrors(ownNumbers(code, texts(contracts, "index.ts"), texts(src))), map: null } : null),
});
