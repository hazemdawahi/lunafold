// Where the clean computers of inside.ts differ. `plain` and `server` are containers with Linux. `mac` and `pc` are GitHub's own Mac
// or Windows machine, which is thrown away after the job: what starts a program by itself there, and what keeps a key, is Apple's
// and Microsoft's own. The test changes the whole machine for it (its hosts, the authorities it trusts, on a Mac the home folder
// that launchd hands on), so on any other one it does not start.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { KEYCHAIN } from "../../src/constants-keychain.ts";
import { LAUNCHD_LABEL } from "../../src/constants.ts";

const slashes = (path: string) => (process.platform === "win32" ? path.replaceAll("\\", "/") : path);
export const [computer = "", scene = "", RELEASE = "/release"] = process.argv.slice(2).map(slashes);
export const [MAC, PC] = [computer === "mac", computer === "pc"];
if ((MAC || PC) && process.env.GITHUB_ACTIONS !== "true") throw new Error("this changes the whole machine: it runs on a machine of GitHub's only");

export const WORLD = MAC ? "/opt/lf-world" : PC ? "C:/lf-world" : "/world";
/** The person's home folder. On a Mac inside.ts makes it, on a PC it came with the user whom tests.ps1 made. */
export const SAM = MAC ? "/Users/sam" : PC ? slashes(homedir()) : "/home/sam";
export const HOSTS = PC ? "C:/Windows/System32/drivers/etc/hosts" : "/etc/hosts";
export const EXE = PC ? ".exe" : "";
/** The person's Node.js: on a whole machine a copy, since the test puts its own npm into it. */
const NODE = MAC || PC ? `${WORLD}/node` : "/usr/local";
export const NODE_BIN = PC ? NODE : `${NODE}/bin`;
export const NPM_BIN = `${NODE}/${PC ? "" : "lib/"}node_modules/npm/bin`;
export const NPX_CACHE = `${SAM}/${PC ? "AppData/Local/npm-cache" : ".npm"}/_npx`;

/** On a Mac the person is the user who is signed in there, with another home folder: only he has a screen, and launchd starts his programs. */
const USER = MAC ? (process.env.SUDO_USER ?? "") : "sam";
const windowsEnv = () => Object.entries(process.env).filter((of): of is [string, string] => of[1] !== undefined && !/^(PATH|CI|GITHUB_.*|LUNAFOLD_.*|NPM_CONFIG_.*)$/i.test(of[0]));
export const ENV: Record<string, string> = PC
  ? { ...Object.fromEntries(windowsEnv()), PATH: `${NODE_BIN};${process.env.PATH}`, NODE_EXTRA_CA_CERTS: `${WORLD}/ca.pem`, npm_config_update_notifier: "false" }
  : {
      HOME: SAM, USER, LOGNAME: USER, TERM: "xterm-256color",
      ...(MAC
        ? { SHELL: "/bin/zsh", PATH: `${NODE_BIN}:/usr/bin:/bin:/usr/sbin:/sbin`, LANG: "en_US.UTF-8" }
        : { SHELL: "/bin/bash", PATH: "/usr/local/bin:/usr/bin:/bin", LANG: "C.UTF-8" }),
    };

/** The line that runs `argv` as the person. */
export const asSam = (...argv: string[]): [string, ...string[]] =>
  (PC
    ? argv
    : MAC
      ? ["/bin/launchctl", "asuser", process.env.SUDO_UID ?? "", "/usr/bin/sudo", "-u", USER, "/usr/bin/env", "-i", ...Object.entries(ENV).map(([name, value]) => `${name}=${value}`), ...argv]
      : ["/usr/sbin/runuser", "-u", "sam", "--", ...argv]) as [string, ...string[]];
/** What a program of the person's says, and how it ends. */
export function bySam(...argv: string[]) {
  const [command, ...args] = asSam(...argv);
  const { status, stdout, stderr } = spawnSync(command, args, { encoding: "utf8", env: ENV, windowsHide: true, timeout: 120_000 });
  return { status, stdout: stdout ?? "", said: `${stdout}${stderr}` };
}

const root = (command: string, ...args: string[]) => execFileSync(command, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], maxBuffer: 1 << 26, windowsHide: true });
/** cmd.exe reads a `/` in its own path as an option. */
export const system32 = (name: string) => `C:\\Windows\\System32\\${name}`;
const powershell = (script: string) => root(system32("WindowsPowerShell\\v1.0\\powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script);

/** Where the person's programs put what they need for a moment. */
export const TMP = PC ? slashes(tmpdir()) : MAC ? bySam("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR").stdout.trim() : "/tmp";
const SAM_ID = PC ? "" : MAC ? (process.env.SUDO_UID ?? "") : root("id", "-u", "sam").trim();

/** This computer trusts the authority in `ca.pem`, and has the addresses of the world. */
export function trust(): void {
  if (PC) root(system32("certutil.exe"), "-f", "-addstore", "Root", `${WORLD}/ca.pem`);
  else if (MAC) {
    root("/usr/bin/security", "add-trusted-cert", "-d", "-r", "trustRoot", "-k", "/Library/Keychains/System.keychain", `${WORLD}/ca.pem`);
    for (const at of ["127.0.0.2", "127.0.0.3"]) root("/sbin/ifconfig", "lo0", "alias", at, "up");
  } else {
    cpSync(`${WORLD}/ca.pem`, "/usr/local/share/ca-certificates/lunafold-test.crt");
    root("update-ca-certificates");
  }
}

/** The person moves in: a home folder that nobody used before, and a Node.js. A container has both. */
export function moveIn(): void {
  if (!MAC && !PC) return;
  if (PC && (existsSync(`${SAM}/.lunafold`) || existsSync(`${SAM}/dev`))) throw new Error(`somebody used ${SAM} before`);
  if (MAC) mkdirSync(SAM); // it stops when the folder is there
  cpSync(PC ? dirname(process.execPath) : dirname(dirname(process.execPath)), NODE, { recursive: true, verbatimSymlinks: true });
  // The installer of Node.js makes this one for the person who runs it.
  if (PC) return void mkdirSync(`${SAM}/AppData/Roaming/npm`, { recursive: true });
  for (const [name, text] of [[".zshrc", "alias ll='ls -l'\n"], [".zprofile", "export EDITOR=nano\n"]] as const) writeFileSync(`${SAM}/${name}`, text);
  for (const name of ["Keychains", "Preferences", "LaunchAgents"]) mkdirSync(`${SAM}/Library/${name}`, { recursive: true });
  root("/usr/sbin/chown", "-R", USER, SAM);
  const keychain = `${SAM}/Library/Keychains/login.keychain-db`;
  for (const args of [
    ["create-keychain", "-p", "", keychain],
    ["list-keychains", "-d", "user", "-s", keychain],
    ["default-keychain", "-d", "user", "-s", keychain],
    ["set-keychain-settings", keychain], // it does not lock itself
  ]) {
    const { status, said } = bySam("/usr/bin/security", ...args);
    if (status !== 0) throw new Error(`security ${args[0]}: ${said}`);
  }
  // What launchd starts looks for its files there too.
  bySam("/bin/launchctl", "setenv", "HOME", SAM);
}

export interface Running {
  pid: number;
  /** With `/` in its paths on a PC too. */
  line: string;
}
/** The person's programs. In a container without the login and its own services, on a whole machine those of Lunafold and of npx alone. */
export function programs(): Running[] {
  if (MAC || PC) {
    const all = PC ? powershell('Get-CimInstance Win32_Process | ForEach-Object { "$($_.ProcessId) 0 $($_.CommandLine)" }') : root("/bin/ps", "-axww", "-o", "pid=,uid=,command=");
    return all.split(/\r?\n/).flatMap((row) => {
      const [, pid = "", uid, line = ""] = /^\s*(\d+)\s+(\d+)\s+(.*)$/.exec(slashes(row)) ?? [];
      return (PC || uid === SAM_ID) && /\/\.lunafold\/|\/_npx\//.test(line) ? [{ pid: Number(pid), line }] : [];
    });
  }
  return readdirSync("/proc")
    .filter((pid) => /^\d+$/.test(pid))
    .flatMap((pid) => {
      try {
        if (!/^Uid:\s+(\d+)/m.exec(readFileSync(`/proc/${pid}/status`, "utf8"))?.[1]?.startsWith(SAM_ID)) return [];
        return [{ pid: Number(pid), line: readFileSync(`/proc/${pid}/cmdline`, "utf8").replaceAll("\0", " ").trim() }];
      } catch {
        return [];
      }
    })
    .filter(({ line }) => line !== "" && !/^(\(sd-pam\)|\/usr\/lib\/systemd\/systemd|\/usr\/bin\/dbus-daemon|sshd: |sleep )/.test(line));
}
/** The program that syncs. On a PC another one of the same file watches it, which is not counted. */
export const daemons = () => programs().filter(({ line }) => (PC ? /\/\.lunafold\/bin\/lunafoldw?\.exe"? daemon(?! --supervise)/ : /\/\.lunafold\/\S*lunafold daemon/).test(line));

/** The variables of a program, as one text; null: Windows shows them to nobody. */
export function variables(pid: number): string | null {
  if (PC) return null;
  // Not even root may read it in a container, only sam.
  return MAC ? root("/bin/ps", "-Eww", "-o", "command=", "-p", String(pid)) : bySam("cat", `/proc/${pid}/environ`).stdout;
}

/** The key of this computer, from where the system keeps it; null: there is none. */
export function key(): string | null {
  if (MAC) {
    const { status, stdout } = bySam("/usr/bin/security", "find-generic-password", "-s", KEYCHAIN.service, "-a", KEYCHAIN.deviceTokenAccount, "-w");
    const [, form, text = ""] = /^(?:go-keyring-(base64|encoded):)?(.*)$/m.exec(stdout) ?? [];
    return status !== 0 ? null : form === undefined ? text : Buffer.from(text, form === "base64" ? "base64" : "hex").toString();
  }
  if (PC) {
    // No program of Windows prints a key. These are the size and the place of its bytes in Windows' own CREDENTIALW.
    const text = powershell(
      "$t = Add-Type -Name Keys -Namespace Test -PassThru -MemberDefinition '[DllImport(\"advapi32\", CharSet = CharSet.Unicode)] public static extern bool CredRead(string name, int type, int flags, out IntPtr found);'; " +
        `$p = [IntPtr]::Zero; if (-not $t::CredRead('${KEYCHAIN.service}:${KEYCHAIN.deviceTokenAccount}', 1, 0, [ref]$p)) { exit 0 }; ` +
        "$m = [Runtime.InteropServices.Marshal]; $b = [byte[]]::new($m::ReadInt32($p, 32)); $m::Copy($m::ReadIntPtr($p, 40), $b, 0, $b.Length); [Text.Encoding]::UTF8.GetString($b)",
    ).trim();
    return text === "" ? null : text;
  }
  const file = `${SAM}/.lunafold/secrets/device-token`;
  return existsSync(file) ? readFileSync(file, "utf8").trim() : null;
}

const RUN_KEY = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run";
/** The next sign-in to a PC, played: the command that Windows runs then, as its registry has it. */
export function signIn(): void {
  const command = powershell(`[Console]::OutputEncoding = [Text.Encoding]::UTF8; (Get-ItemProperty 'Registry::${RUN_KEY}').Lunafold`);
  const [, program = "", args = ""] = /^"(.+)" (.+?)\s*$/.exec(command) ?? [];
  spawn(program, args.split(" "), { env: ENV, cwd: SAM, detached: true, stdio: "ignore" }).unref();
}

/** What starts Lunafold by itself on a Mac or a PC, as the system has it. */
export function starts(): string[] {
  const has = (command: string, ...args: string[]) => bySam(command, ...args).status === 0;
  if (MAC) {
    const plist = `${SAM}/Library/LaunchAgents/${LAUNCHD_LABEL}.plist`;
    return [...(existsSync(plist) ? [plist] : []), ...(has("/bin/launchctl", "print", `gui/${SAM_ID}/${LAUNCHD_LABEL}`) ? ["launchd"] : [])];
  }
  const task = /Lunafold-[\w-]+/.exec(root(system32("schtasks.exe"), "/query", "/fo", "csv", "/nh"))?.[0];
  return [...(has(system32("reg.exe"), "query", RUN_KEY, "/v", "Lunafold") ? [RUN_KEY] : []), ...(task === undefined ? [] : [task])];
}
/** The folders for programs that Windows keeps for the person. */
export const userPath = () => bySam(system32("reg.exe"), "query", "HKCU\\Environment", "/v", "Path").stdout.trim();

/** The programs that are connected to a port of this Mac, by their names. */
export const connectedTo = (port: string) =>
  [...spawnSync("/usr/sbin/lsof", ["-nP", `-iTCP:${port}`, "-sTCP:ESTABLISHED", "-Fc"], { encoding: "utf8" }).stdout.matchAll(/^c(.+)$/gm)].map(([, name = ""]) => name);

/** The tool that opens a terminal of Windows (app/cmd/lf-unix-proxy). */
export const TERMINAL = join(process.env.LUNAFOLD_E2E_BIN_DIR ?? "", "lf-unix-proxy.exe");
