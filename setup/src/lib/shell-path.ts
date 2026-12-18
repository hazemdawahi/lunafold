// The `lunafold` command on PATH: setup adds one marked line to the profile of the owner's login shell, as common
// installers do, and uninstall removes the line it added.
import { join, resolve } from "node:path";
import type { Fs } from "../io/types.ts";

type Env = Readonly<Record<string, string | undefined>>;

/** Ends the line setup adds; uninstall removes the lines that end with it. */
export const PATH_MARKER = "# added by lunafold setup";
/** The line for sh, bash and zsh, as the owner adds it by hand. */
export const PATH_EXPORT = 'export PATH="$HOME/.lunafold/bin:$PATH"';
export const PATH_LINE = `${PATH_EXPORT} ${PATH_MARKER}`;
const BASH_PROFILES = [".bash_profile", ".bash_login", ".profile"];

/** Whether `dir` is an entry of PATH. */
export const onPath = (pathVar: string | undefined, dir: string): boolean =>
  (pathVar ?? "").split(":").some((p) => p.replace(/\/+$/, "") === dir);

/** zsh reads its startup files from `$ZDOTDIR` when set (a relative one from HOME, where a login shell starts). */
const zprofile = (home: string, env: Env): string => join(env.ZDOTDIR ? resolve(home, env.ZDOTDIR) : home, ".zprofile");

/**
 * The profile of the login shell (`$SHELL`), or null for a shell setup does not write (fish, …). macOS terminals
 * (Terminal, iTerm2, VS Code) open login shells, so:
 * - zsh: `.zprofile` in `$ZDOTDIR`, else in HOME. zsh reads it after /etc/zprofile, whose path_helper rebuilds PATH
 *   and would put a directory added in `.zshenv` behind the system ones; Homebrew's installer adds its PATH line to
 *   `~/.zprofile` too.
 * - bash: the first of `~/.bash_profile`, `~/.bash_login`, `~/.profile` that exists, which is the one a login bash
 *   reads (a new `~/.bash_profile` would hide the other two); else a new `~/.bash_profile`.
 */
export async function loginProfile(fs: Fs, home: string, env: Env): Promise<string | null> {
  const name = env.SHELL?.split("/").pop();
  if (name === "zsh") return zprofile(home, env);
  if (name !== "bash") return null;
  for (const f of BASH_PROFILES) {
    if ((await fs.stat(join(home, f)))?.isFile === true) return join(home, f);
  }
  return join(home, ".bash_profile");
}

/** Every profile setup may have written (loginProfile), for uninstall. */
export const profiles = (home: string, env: Env): string[] => [
  ...new Set([zprofile(home, env), join(home, ".zprofile"), ...BASH_PROFILES.map((f) => join(home, f))]),
];

/** A path as the owner knows it: `~/…` under HOME. */
export const tilde = (home: string, path: string): string => (path.startsWith(`${home}/`) ? `~${path.slice(home.length)}` : path);

/**
 * A line, not a comment, that sets PATH (`PATH=…`, `export PATH=…`, zsh's `path+=(…)`) with ~/.lunafold/bin in it:
 * setup's marked line or the owner's own. Other lines naming the directory (an alias to the binary) do not count.
 */
export const hasPathLine = (text: string): boolean =>
  text.split("\n").some((l) => !l.trimStart().startsWith("#") && /\b(?:PATH|path)\+?=.*\/\.lunafold\/bin\b/.test(l));

/** Setup's marked line, commented out by the owner: the owner's choice, so setup adds no other line. */
export const pathLineCommentedOut = (text: string): boolean =>
  text.split("\n").some((l) => l.trimStart().startsWith("#") && l.trimEnd().endsWith(PATH_MARKER) && l.includes("/.lunafold/bin"));

/** The profile with setup's line at the end. */
export const withPathLine = (text: string | null): string =>
  `${text ?? ""}${text && !text.endsWith("\n") ? "\n" : ""}${PATH_LINE}\n`;

/** The profile without setup's marked lines; the owner's own lines stay. */
export const withoutPathLine = (text: string): string =>
  text
    .split("\n")
    .filter((l) => !l.trimEnd().endsWith(PATH_MARKER))
    .join("\n");

/**
 * Writes a profile in place, through a symlink (dotfile managers link profiles): it keeps its owner, mode and hard
 * links, and one this user may not write fails (EACCES) instead of being replaced. A new one gets 0644. The text is
 * Latin-1 from readProfile, so every byte goes back as it was.
 */
export const writeProfile = (fs: Fs, path: string, text: string): Promise<void> =>
  fs.writeInPlace(path, Buffer.from(text, "latin1"), 0o644);

/**
 * A profile as Latin-1 text, one character per byte: a profile that is not UTF-8 (a 0xE9 byte) keeps its bytes when
 * setup adds or removes its line, which is ASCII. null when it does not exist.
 */
export const readProfile = async (fs: Fs, path: string): Promise<string | null> => {
  const bytes = await fs.readBytes(path);
  return bytes === null ? null : Buffer.from(bytes).toString("latin1");
};
