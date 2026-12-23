// The systemd user unit of config.md §7: Lunafold's program in the background on Linux.
import { PROJECT_URL } from "../contract.ts";

/**
 * `NAME=value` as one quoted item of `Environment=`: systemd reads C escapes inside the quotes and gives `%` a meaning
 * of its own, `$` none. Unquoted it would end at the first space, and Windows puts "Program Files" into the PATH.
 */
const environment = (name: string, value: string): string =>
  `Environment="${name}=${value.replace(/[\\"]/g, "\\$&").replace(/%/g, "%%").replace(/\n/g, "\\n")}"`;

/** A user manager reads no shell profile: the program finds the agents and git through `path`. `env` stands beside it. */
export function buildUnit(p: { path: string; env: Readonly<Record<string, string>> }): string {
  return [
    "[Unit]",
    "Description=Lunafold daemon",
    `Documentation=${PROJECT_URL}`,
    "StartLimitIntervalSec=120",
    "StartLimitBurst=5",
    "",
    "[Service]",
    "Type=simple",
    "ExecStart=%h/.lunafold/bin/lunafold daemon",
    "WorkingDirectory=%h",
    ...Object.entries({ PATH: p.path, ...p.env }).map(([name, value]) => environment(name, value)),
    "Restart=on-failure",
    "RestartSec=5",
    "RestartPreventExitStatus=3",
    "KillMode=process",
    "TimeoutStopSec=45",
    "",
    "[Install]",
    "WantedBy=default.target",
    "",
  ].join("\n");
}
