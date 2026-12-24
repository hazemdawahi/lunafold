// Claude Code's program on a Windows PC, for every system to test (lib/windows.ts). No step uses it yet (D-862).
import { win32 } from "node:path";
import type { Problem } from "../io/types.ts";
import { type Env, pathEntries, windowsVar } from "./windows.ts";

const { isAbsolute, join } = win32;

/**
 * Claude's real program, folder by folder of `Path`: `claude.exe`, else the one in npm's package behind a `claude.cmd`
 * there. Last comes the folder of Claude's own installer, which does not add it to `Path`. `isProgram` reads the file
 * (`isWindowsProgram`). null: there is none, or only a `claude.cmd` whose package has none.
 */
export function claudeOnWindows(env: Env, isProgram: (p: string) => boolean): string | null {
  const dirs = pathEntries(windowsVar(env, "PATH")).filter((dir) => isAbsolute(dir));
  const places = dirs.flatMap((dir) => [join(dir, "claude.exe"), join(dir, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")]);
  const home = windowsVar(env, "USERPROFILE");
  if (home !== undefined) places.push(join(home, ".local", "bin", "claude.exe"));
  return places.find(isProgram) ?? null;
}

export const CLAUDE_MISSING: Problem = {
  what: "Claude Code's program is not on this PC.",
  fix: "run `irm https://claude.ai/install.ps1 | iex` in PowerShell, then the same command again in a new window.",
};
