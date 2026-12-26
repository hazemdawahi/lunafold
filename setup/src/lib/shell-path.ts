// Setup's lines in the owner's shell profile, each with a mark of its own at its end: the `lunafold` command on PATH,
// as common installers do it, and on Linux without a systemd user manager the start of the background program.
// Uninstall takes them out again.
import { delimiter, join, resolve, sep } from "node:path";
import type { Os } from "../contract.ts";
import type { Fs, Io } from "../io/types.ts";
import { onWindows, pathEntries } from "./windows.ts";

type Env = Readonly<Record<string, string | undefined>>;

/** Ends the line setup adds; uninstall removes the lines that end with it. */
export const PATH_MARKER = "# added by lunafold setup";
/** The line for sh, bash and zsh, as the owner adds it by hand. */
export const PATH_EXPORT = 'export PATH="$HOME/.lunafold/bin:$PATH"';
export const PATH_LINE = `${PATH_EXPORT} ${PATH_MARKER}`;
/** Ends the line that starts the background program (config.md §7). */
export const START_MARKER = "# lunafold daemon start (added by lunafold setup)";
/** bash reads `~/.bashrc` for `ssh host command`, scp and rsync too: only an interactive shell runs it, without a word. */
export const START_LINE = `case $- in *i*) [ -x "$HOME/.lunafold/bin/lunafold" ] && "$HOME/.lunafold/bin/lunafold" daemon start --quiet >/dev/null 2>&1;; esac ${START_MARKER}`;
const BASH_PROFILES = [".bash_profile", ".bash_login", ".profile"];

/** Whether `dir` is an entry of PATH. */
export const onPath = (pathVar: string | undefined, dir: string): boolean =>
  onWindows()
    ? pathEntries(pathVar).some((p) => p.replace(/[\\/]+$/, "").toLowerCase() === dir.toLowerCase())
    : (pathVar ?? "").split(delimiter).some((p) => p.replace(/\/+$/, "") === dir);

/** zsh reads its startup files from `$ZDOTDIR` when set (a relative one from HOME, where a login shell starts). */
const zsh = (home: string, env: Env, file: ".zprofile" | ".zshrc"): string => join(env.ZDOTDIR ? resolve(home, env.ZDOTDIR) : home, file);
const shell = (env: Env): string | undefined => env.SHELL?.split("/").pop();

/** What every shell in a terminal reads, or null for a shell setup does not write. */
export const terminalProfile = (home: string, env: Env): string | null =>
  shell(env) === "zsh" ? zsh(home, env, ".zshrc") : shell(env) === "bash" ? join(home, ".bashrc") : null;

/**
 * The profile of the login shell (`$SHELL`), or null for a shell setup does not write (fish, …). macOS terminals
 * (Terminal, iTerm2, VS Code) open login shells, so:
 * - zsh: `.zprofile` in `$ZDOTDIR`, else in HOME. zsh reads it after /etc/zprofile, whose path_helper rebuilds PATH
 *   and would put a directory added in `.zshenv` behind the system ones; Homebrew's installer adds its PATH line to
 *   `~/.zprofile` too.
 * - bash: the first of `~/.bash_profile`, `~/.bash_login`, `~/.profile` that exists, which is the one a login bash
 *   reads (a new `~/.bash_profile` would hide the other two); else a new `~/.bash_profile`.
 * Linux' terminals open shells that are no login shells: there it is what every shell in a terminal reads.
 */
export async function loginProfile(fs: Fs, home: string, env: Env, os: Os = "darwin"): Promise<string | null> {
  if (os === "linux") return terminalProfile(home, env);
  if (shell(env) === "zsh") return zsh(home, env, ".zprofile");
  if (shell(env) !== "bash") return null;
  for (const f of BASH_PROFILES) {
    if ((await fs.stat(join(home, f)))?.isFile === true) return join(home, f);
  }
  return join(home, ".bash_profile");
}

/** Every profile setup may have written (loginProfile), for uninstall. */
export const profiles = (home: string, env: Env): string[] => [
  ...new Set([zsh(home, env, ".zprofile"), join(home, ".zprofile"), ...BASH_PROFILES.map((f) => join(home, f))]),
];
/** The same for terminalProfile. */
export const terminalProfiles = (home: string, env: Env): string[] => [
  ...new Set([zsh(home, env, ".zshrc"), join(home, ".zshrc"), join(home, ".bashrc")]),
];

/** A path as the owner knows it: `~/…` under HOME, on Windows whole, since CMD has no `~`; on one line. To be shown, not to be opened. */
export const tilde = (home: string, path: string): string =>
  (!onWindows() && path.startsWith(`${home}${sep}`) ? `~${path.slice(home.length)}` : path).replace(/[\r\n\u2028\u2029]+/g, " ");

/** The same path as a word that can be typed after `cd`: with quotes where the shell would read more than a name in it. */
export function typed(home: string, path: string): string {
  const shown = tilde(home, path);
  // CMD and PowerShell both read these quotes. In CMD, `%` could still name a variable.
  if (onWindows()) return /^[\w@+:,.\\-]+$/.test(shown) ? shown : `"${shown}"`;
  if (/^[\w~@%+=:,./-]+$/.test(shown)) return shown;
  const [, start = "", rest = ""] = /^(~\/)?(.*)$/.exec(shown) ?? [];
  return `${start}'${rest.replaceAll("'", "'\\''")}'`;
}

/** A program of a PC by its whole path, at the start of a line: PowerShell takes one in quotes for a text without the `&`. */
export const asCommand = (home: string, program: string): string => {
  const word = typed(home, program);
  return word.startsWith('"') ? `& ${word}` : word;
};

/**
 * A line, not a comment, that sets PATH (`PATH=…`, `export PATH=…`, zsh's `path+=(…)`) with ~/.lunafold/bin in it:
 * setup's marked line or the owner's own. Other lines naming the directory (an alias to the binary) do not count.
 */
export const hasPathLine = (text: string): boolean =>
  text.split("\n").some((l) => !l.trimStart().startsWith("#") && /\b(?:PATH|path)\+?=.*\/\.lunafold\/bin\b/.test(l));

/** Setup's marked line, commented out by the owner: the owner's choice, so setup adds no other line. */
export const pathLineCommentedOut = (text: string): boolean =>
  text.split("\n").some((l) => l.trimStart().startsWith("#") && l.trimEnd().endsWith(PATH_MARKER) && l.includes("/.lunafold/bin"));

/** The profile with one of setup's lines at the end. */
export const withLine = (text: string | null, line: string): string =>
  `${text ?? ""}${text && !text.endsWith("\n") ? "\n" : ""}${line}\n`;
export const withPathLine = (text: string | null): string => withLine(text, PATH_LINE);

/** The profile without setup's lines that end in `marker`; the owner's own lines stay. */
export const withoutLine = (text: string, marker: string): string =>
  text
    .split("\n")
    .filter((l) => !l.trimEnd().endsWith(marker))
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

/**
 * Takes setup's line that ends in `marker` out of `files` and says so; `made` is the record of the one it added. A
 * profile setup cannot read or write only gets a hint: what comes after must still happen. True when it took one.
 */
export async function takeLineOut(
  io: Pick<Io, "fs" | "out" | "sys">,
  { marker, name, files, made }: { marker: string; name: string; files: readonly string[]; made: { profile: string; created: boolean } | undefined },
): Promise<boolean> {
  let took = false;
  for (const profile of new Set([...(made ? [made.profile] : []), ...files])) {
    const shown = tilde(io.sys.home, profile);
    try {
      const text = await readProfile(io.fs, profile);
      if (text === null) continue;
      const rest = withoutLine(text, marker);
      if (rest === text) continue;
      // A profile setup created holds nothing else: an empty ~/.bash_profile would hide ~/.profile from a login bash.
      if (rest.trim() === "" && made?.created === true && made.profile === profile) {
        await io.fs.remove(profile);
        io.out.success(`Removed ${shown}, which setup had created for its ${name}.`);
      } else {
        await writeProfile(io.fs, profile, rest);
        io.out.success(`Removed the ${name} setup added to ${shown}.`);
      }
      took = true;
    } catch (e) {
      io.out.warn(`${(e as Error).message}\nRemove the line ending in "${marker}" from ${shown} by hand.`);
    }
  }
  return took;
}
