// A computer as a person has it before the first run: projects in ~/dev, Claude Code signed in, no hub.
import type { FirstLook, FolderWhy, LookAgent, LookFolder } from "../../src/contract.ts";
import { HOME, World } from "./world.ts";

const signIn = (program: string, args: string[]) => ({ program: `/opt/homebrew/bin/${program}`, args });
export const CLAUDE: LookAgent = { kind: "claude", name: "Claude Code", command: "claude", version: "2.1.353", state: "signed_in" };
export const CLAUDE_OUT: LookAgent = { ...CLAUDE, state: "signed_out", signIn: signIn("claude", ["auth", "login"]) };
export const CODEX: LookAgent = { kind: "codex", name: "Codex", command: "codex", version: "0.155.0", state: "signed_in" };
export const CODEX_OUT: LookAgent = { ...CODEX, state: "signed_out", signIn: signIn("codex", ["login"]) };

/** `~/dev` in the fake home. */
export const at = (path: string): string => path.replace(/^~/, HOME);
export const found = (path: string, why: FolderWhy, projects = 0, lastProject: string | null = null): LookFolder => ({
  path: at(path),
  why,
  projects,
  lastProject: lastProject === null ? null : at(lastProject),
});
export const NEW = found("~/my-workspace", "new");
export const DEV = found("~/dev", "here", 12, "~/dev/app");

export function look(agents: LookAgent[] = [CLAUDE], folders: LookFolder[] = [DEV, NEW], more: Partial<FirstLook> = {}): FirstLook {
  return { complete: true, agents, folders, ...more };
}

/** Puts Sam and his projects on the computer of `w`: he is in `cwd`, and the first look answers `seen`. */
export function sam(w = new World(), { cwd = "~/dev", seen = look() }: { cwd?: string; seen?: FirstLook } = {}): World {
  for (const dir of ["~/dev/app", "~/Downloads/app", cwd]) w.fs.mkdirSync(at(dir));
  w.cwd = at(cwd);
  w.env.SHELL ??= "/bin/zsh";
  w.cf.accounts = [{ id: "a".repeat(32), name: "Sam's Account" }];
  w.firstLook = seen;
  return w;
}

/** Once, when the hub is there and this computer's key gets stored: the recovery code comes next. */
export function atTheKey(w: World, act: () => void): void {
  const set = w.keychain.set.bind(w.keychain);
  w.keychain.set = (name, key) => {
    w.keychain.set = set;
    act();
    return set(name, key);
  };
}
