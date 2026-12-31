// The launchd agent of config.md §7: runs `lunafold daemon`, KeepAlive, logs under ~/.lunafold/logs/.
import { join } from "node:path";
import { LAUNCHD_LABEL } from "../constants.ts";
import { AGENT_PROFILES } from "../contract.ts";
import { cleanPath } from "./clean-path.ts";

export interface PlistParams {
  binary: string;
  logsDir: string;
  home: string;
  /** launchd starts agents with a minimal PATH; the daemon needs the owner's (claude, node, npx). */
  path: string;
  /** What it needs beside PATH (`agentDirs`). */
  env: Readonly<Record<string, string>>;
}

const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const str = (s: string) => `<string>${esc(s)}</string>`;

export function buildPlist(p: PlistParams): string {
  const env = Object.entries({ PATH: p.path, ...p.env });
  return [
    `<?xml version="1.0" encoding="UTF-8"?>`,
    `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">`,
    `<plist version="1.0">`,
    `<dict>`,
    `  <key>Label</key>${str(LAUNCHD_LABEL)}`,
    `  <key>ProgramArguments</key>`,
    `  <array>${str(p.binary)}${str("daemon")}</array>`,
    `  <key>RunAtLoad</key><true/>`,
    // Again after a crash, and not after `lunafold daemon stop`, which ends with 0 (D-1581).
    `  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>`,
    `  <key>WorkingDirectory</key>${str(p.home)}`,
    `  <key>EnvironmentVariables</key>`,
    `  <dict>${env.map(([k, v]) => `<key>${esc(k)}</key>${str(v)}`).join("")}</dict>`,
    `  <key>StandardOutPath</key>${str(join(p.logsDir, "launchd.out.log"))}`,
    `  <key>StandardErrorPath</key>${str(join(p.logsDir, "launchd.err.log"))}`,
    `</dict>`,
    `</plist>`,
    ``,
  ].join("\n");
}

/**
 * PATH for the daemon, in the plist and in the systemd unit: the binary's directory first, then the owner's clean PATH
 * (lib/clean-path.ts) without duplicates.
 */
export const daemonPath = (binDir: string, ownerPath: string | undefined, linked?: string): string =>
  [...new Set([binDir, ...cleanPath(ownerPath, linked).split(":")])].join(":");

/** Where the owner moved an agent's own folder, by its variable: a program that no shell starts does not hear of it. */
export function agentDirs(env: Readonly<Record<string, string | undefined>>): Record<string, string> {
  const dirs: Record<string, string> = {};
  for (const { shown, home } of AGENT_PROFILES) {
    const { dirEnv = "" } = home;
    const dir = env[dirEnv];
    if (shown && dir) dirs[dirEnv] = dir;
  }
  return dirs;
}
