// The way to the npm registry, as the owner set it (config.md §7, "Cloudflare's tool"; D-919): his registry, its sign-in,
// his proxy and his certificates. Everything else of his npm settings stays out, because it could change what is installed.
import { join } from "node:path";
import type { Fs } from "../io/types.ts";

const NAMES = new Set(["registry", "proxy", "https-proxy", "noproxy", "cafile", "ca", "ca[]", "strict-ssl"]);
/** npm's own registry needs no sign-in. */
const NPMS_OWN = "registry.npmjs.org";
/** `${NAME}` in a line of an npmrc, which npm fills in from its environment. */
const NAMED = /\$\{([^${}?]+)\??\}/g;

export interface NpmSettings {
  /** The text of the settings file that npm gets. */
  npmrc: string;
  /** The variables that its lines name. */
  env: Record<string, string>;
  /** Where npm loads from, for a person: the host alone, without a sign-in that an address can hold. */
  registry: string;
}

/** A line as npm reads it, or null for a comment. A name alone means true. */
function parsed(line: string): { key: string; value: string } | null {
  const [, key = "", value = "true"] = /^\s*([^=;#\s][^=]*?)\s*(?:=\s*(.*?)\s*)?$/.exec(line) ?? [];
  return key === "" ? null : { key, value: value.replace(/^(["'])(.*)\1$/, "$2") };
}

/**
 * The lines of npm's global file, of the user's file and of the `npm_config_*` variables that hold, and the sign-in lines of
 * the project that npx was started in: a later one wins, as with npm.
 */
export async function npmSettings(
  fs: Pick<Fs, "readText">,
  env: Readonly<Record<string, string | undefined>>,
  home: string,
): Promise<NpmSettings> {
  // npm takes these names in any case and with "_" for "-", and no empty value. `npx` hands them on.
  const set = Object.entries(env).flatMap(([name, value]): [string, string][] => {
    const key = /^npm_config_(.+)$/i.exec(name)?.[1];
    if (key === undefined || value === undefined || value === "") return [];
    return [[key.startsWith("//") ? key : key.toLowerCase().replaceAll("_", "-"), value]];
  });
  const byName = new Map(set);
  // One that cannot be read is none, for npm too.
  const linesOf = async (path: string): Promise<string[]> => ((await fs.readText(path).catch(() => null)) ?? "").split(/\r?\n/);
  const lines: string[] = [];
  for (const path of [byName.get("globalconfig"), byName.get("userconfig") ?? join(home, ".npmrc")]) {
    if (path !== undefined) lines.push(...(await linesOf(path)));
  }
  // npx hands on what the project's own file says, but not its sign-in lines.
  const project = byName.get("local-prefix");
  if (project !== undefined) lines.push(...(await linesOf(join(project, ".npmrc"))).filter((line) => /^\s*\/\//.test(line)));
  // In quotes, so that a value with a line break or a ";" stays one value.
  lines.push(...set.map(([key, value]) => `${key}=${JSON.stringify(value)}`));

  const filled = (text: string) => text.replace(NAMED, (whole, name: string) => env[name] ?? whole);
  const all = lines.flatMap((line) => {
    const it = parsed(line);
    return it === null ? [] : [{ line: line.trim(), key: filled(it.key), value: filled(it.value) }];
  });
  const address = URL.parse(all.findLast(({ key }) => key === "registry")?.value ?? "") ?? new URL(`https://${NPMS_OWN}/`);
  const place = `//${address.host}${address.pathname.replace(/\/*$/, "/")}`;
  const signsIn = (key: string): boolean => {
    const at = /^(\/\/.+):[^:/]+$/.exec(key)?.[1];
    return at !== undefined && address.host !== NPMS_OWN && place.startsWith(at.replace(/\/*$/, "/"));
  };
  const kept = all.filter(({ key }) => NAMES.has(key) || signsIn(key)).map(({ line }) => line);
  const named = kept.flatMap((line) => [...line.matchAll(NAMED)].map(([, name = ""]) => name));
  return {
    npmrc: kept.map((line) => `${line}\n`).join(""),
    env: Object.fromEntries(named.flatMap((name) => (env[name] === undefined ? [] : [[name, env[name]]]))),
    registry: address.host,
  };
}
