// A Windows PC around a fake world: Windows' paths on the outside, the world's own files inside, a registry, the scheduled
// task and Credential Manager, programs that cannot be deleted while they run, and what lunafold.exe does there. A test
// file that uses it takes the paths of Windows on every system:
//   vi.mock("node:path", () => import("./paths.ts"))   (test/windows/paths.ts)
import { createHash } from "node:crypto";
import { afterAll, beforeAll } from "vitest";
import type { FirstLook } from "../../src/contract.ts";
import type { ExecResult, Fs, Io } from "../../src/io/types.ts";
import { archiveName, archiveUrl } from "../../src/lib/release.ts";
import type { Ran } from "./fake-exec.ts";
import { fakePc, fakeProgram } from "./fake-windows.ts";
import { HOME, tarGz, type World } from "./world.ts";

export const PC_HOME = "C:\\Users\\owner";
export const PC_DIR = `${PC_HOME}\\.lunafold`;
export const PC_BIN = `${PC_DIR}\\bin`;
const RUN = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run";
export const CHOSEN = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\StartupApproved\\Run";
export const SID = "S-1-5-21-1004336348-1177238915-682003330-1001";
const USER = "HKCU\\Environment";
const MACHINE = "HKLM\\SYSTEM\\CurrentControlSet\\Control\\Session Manager\\Environment";
const POLICY = "HKLM\\SYSTEM\\CurrentControlSet\\Control\\CI\\Policy";
const LXSS = "HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Lxss";

/** The path of the fake files for a path of the PC. */
export const inside = (path: string): string => (/^(?:[a-z]:)?\\/i.test(path) ? path.replace(/^[a-z]:/i, "").replaceAll("\\", "/") : path);
const outside = (path: string): string => (path.startsWith("/") ? `C:${path.replaceAll("/", "\\")}` : path);

function deep(value: unknown): unknown {
  if (typeof value === "string") return inside(value);
  if (Array.isArray(value)) return value.map(deep);
  if (value !== null && typeof value === "object" && Object.getPrototypeOf(value) === Object.prototype) {
    return Object.fromEntries(Object.entries(value).map(([key, v]) => [key, deep(v)]));
  }
  return value;
}
/** `part` of the fake world, called with the paths of a PC. */
const from = <P extends object>(part: P): P =>
  new Proxy(part, {
    get(target, key) {
      const member: unknown = Reflect.get(target, key);
      return typeof member === "function" ? (...args: unknown[]) => Reflect.apply(member, target, args.map(deep)) as unknown : member;
    },
  });

/** This process says that it runs on Windows, for all tests of the file. */
export function onWindowsHere(): void {
  const real = Object.getOwnPropertyDescriptor(process, "platform") as PropertyDescriptor;
  beforeAll(() => void Object.defineProperty(process, "platform", { ...real, value: "win32" }));
  afterAll(() => void Object.defineProperty(process, "platform", real));
}

export class WindowsPc<W extends World = World> {
  readonly registry: Record<string, Record<string, string | number | Uint8Array>> = {
    [RUN]: { OneDrive: '"C:\\Program Files\\Microsoft OneDrive\\OneDrive.exe" /background' },
    [USER]: { Path: `${PC_HOME}\\AppData\\Local\\Microsoft\\WindowsApps` },
    [MACHINE]: { PROCESSOR_ARCHITECTURE: "AMD64" },
  };
  task = false;
  /** Setup ran in a terminal of the administrator: only that one may delete the task. */
  taskOfAdmin = false;
  /** Windows lets no lunafold.exe start, though it is there. */
  blocks = false;
  /** The paths of the two programs that run in the background; an update renames them. */
  private background = new Set<string>();
  /** Programs that run besides, by their paths: `lunafold claude` in an open window. */
  open = new Set<string>();
  roams = false;

  constructor(readonly w: W, { signed = true }: { signed?: boolean } = {}) {
    w.sys = { ...w.sys, home: PC_HOME, tmpdir: "C:\\tmp\\fake", platform: "win32", osRelease: "10.0.26100", arch: "amd64", hostname: "DESKTOP-7Q2" };
    w.env = { LUNAFOLD_SESSIONS: "on", LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_AWAKE: "all", SystemRoot: "C:\\Windows", Path: "C:\\Windows\\System32;C:\\Program Files\\nodejs", USERPROFILE: PC_HOME };
    w.cwd = outside(w.cwd);
    w.onPath.claude = `${PC_HOME}\\.local\\bin\\claude.exe`;
    if (w.firstLook !== null) w.firstLook = lookOnPc(w.firstLook);
    const { exec } = fakePc({ registry: this.registry, runs: (r) => this.answer(r) });
    w.onExec = (r) => exec.run(r.cmd, r.args, r.opts);
    w.online = () => this.runs;
    if (signed) this.release();
    const io = w.io.bind(w);
    w.io = () => this.wrap(io());
  }

  /** Adds the archives of Windows, which are signed, to the release that is there. */
  release(signature = 5_000): this {
    for (const arch of ["amd64", "arm64"] as const) {
      const name = archiveName(this.w.version, "windows", arch);
      const bytes = tarGz({ "lunafold.exe": this.program("lunafold.exe", arch, signature), "lunafoldw.exe": this.program("lunafoldw.exe", arch, signature) });
      this.w.digests.archives[name] = createHash("sha256").update(bytes).digest("hex");
      this.w.downloads.set(archiveUrl(this.w.version, name), bytes);
    }
    return this;
  }
  program(name: string, arch = "amd64", signature = 5_000): Uint8Array {
    return Buffer.concat([fakeProgram({ signature }), Buffer.from(`${name} ${this.w.version} windows/${arch}`)]);
  }

  /** Lunafold runs in the background. */
  get runs(): boolean {
    return this.background.size > 0;
  }
  stopped(): void {
    this.background.clear();
  }
  private held(path: string): void {
    for (const running of [...this.background, ...this.open]) {
      if (running === path || running.startsWith(`${path}/`)) throw Object.assign(new Error(`EPERM: operation not permitted, unlink '${path}'`), { code: "EPERM" });
    }
  }

  private wrap(io: Io): Io {
    const files = from(io.fs);
    const fs: Partial<Fs> = {
      mkdtemp: async (prefix) => outside(await io.fs.mkdtemp(inside(prefix))),
      remove: async (path) => {
        this.held(inside(path));
        await io.fs.remove(inside(path));
      },
      rename: async (from, to) => {
        const [a, b] = [inside(from), inside(to)];
        this.held(b);
        await io.fs.rename(a, b);
        // What runs goes on under the other name.
        for (const all of [this.background, this.open]) if (all.delete(a)) all.add(b);
      },
    };
    const programs = [io.lunafold, io.look, io.gh, io.npm].map(from) as [Io["lunafold"], Io["look"], Io["gh"], Io["npm"]];
    const [lunafold, look, gh, npm] = programs;
    return {
      ...io,
      fs: new Proxy(files, { get: (target, key) => Reflect.get(fs, key) ?? Reflect.get(target, key) }),
      lunafold,
      look: { ...look, first: async (bin, where) => (await look.first(bin, where), this.w.firstLook) },
      gh,
      npm,
      go: from(io.go),
      wrangler: (mode) => from(io.wrangler(deep(mode) as typeof mode)),
    };
  }

  /** The variables, the task, the credential and the user's `Path`: what a PC has outside its files. */
  outsideFiles() {
    return structuredClone({ registry: this.registry, task: this.task, key: this.w.keychain.get("device-token"), hooks: this.w.hooksInstalled - this.w.hooksUninstalled });
  }

  private answer({ cmd, args }: Ran): Partial<ExecResult> {
    const line = args.join(" ");
    const [run, user] = [this.registry[RUN] as Record<string, string>, this.registry[USER] as Record<string, string>];
    if (cmd.endsWith("\\powershell.exe")) {
      if (!line.includes("'Environment'")) return { stdout: this.roams ? "2\r\n" : "0\r\n" };
      user.Path = (user.Path ?? "").split(";").filter((entry) => !entry.endsWith("\\.lunafold\\bin")).join(";");
      return {};
    }
    if (cmd.endsWith("\\cmdkey.exe")) {
      // In German: only the names in it are the same on every PC.
      if (line === "/list") return { stdout: [...this.w.keychain.keys()].map((name) => `\r\n    Ziel: LegacyGeneric:target=lunafold:${name}\r\n    Typ: Generisch\r\n`).join("") };
      const there = this.w.keychain.delete(/^\/delete:lunafold:(.+)$/.exec(line)?.[1] ?? "");
      return there ? {} : { code: 1, stdout: "CMDKEY: Element nicht gefunden.\r\n" };
    }
    if (cmd.endsWith("\\whoami.exe")) return { stdout: `"desktop-7q2\\owner","${SID}"\r\n` };
    if (cmd.endsWith("\\schtasks.exe")) {
      if (!this.task || args[2] !== `Lunafold-${SID}`) return { code: 1 };
      if (args[0] === "/delete" && this.taskOfAdmin) return { code: 1, stderr: "ERROR: Access is denied.\r\n" };
      if (args[0] === "/delete") this.task = false;
      return {};
    }
    if (cmd !== `${PC_BIN}\\lunafold.exe`) return {};
    if (!this.w.fs.files.has(inside(cmd))) return { code: 127, stderr: `spawn ${cmd} ENOENT` };
    if (this.blocks) return { code: 127, stderr: "spawn UNKNOWN" };
    switch (line) {
      case "version":
        return { stdout: `lunafold ${this.w.version}\n` };
      case "startup add":
      case "startup add --no-modify-path":
        if (args.length === 2 && !user.Path?.startsWith(PC_BIN)) user.Path = `${PC_BIN};${user.Path}`;
        run.Lunafold = `"${PC_BIN}\\lunafoldw.exe" daemon --supervise`;
        this.task = true;
        return {};
      case "startup remove":
        delete run.Lunafold;
        delete this.registry[CHOSEN]?.Lunafold;
        user.Path = (user.Path ?? "").replace(`${PC_BIN};`, "");
        if (this.taskOfAdmin) return { code: 1, stderr: `lunafold: the scheduled task Lunafold-${SID} is still there: schtasks.exe /delete: exit status 1` };
        this.task = false;
        return {};
      case "daemon start --quiet":
        for (const name of ["lunafold.exe", "lunafoldw.exe"]) this.background.add(inside(`${PC_BIN}\\${name}`));
        return {};
      case "daemon stop":
        this.background.clear();
        return {};
      case "status --json":
        return { code: this.runs ? 0 : 1 };
      default:
        throw new Error(`lunafold.exe ${line}: nobody asked for that on a PC`);
    }
  }

  smartAppControl(state: number): void {
    this.registry[POLICY] = { VerifiedAndReputablePolicyState: state };
  }
  wsl(): void {
    this.registry[LXSS] = { DefaultDistribution: "{0c1d}" };
  }
  arm(): void {
    (this.registry[MACHINE] as Record<string, string>).PROCESSOR_ARCHITECTURE = "ARM64";
  }
}

/** The first look, as the program on a PC says it. */
export const lookOnPc = (look: FirstLook): FirstLook => {
  const path = <T extends { path: string }>(it: T): T => ({ ...it, path: outside(it.path) });
  return {
    ...look,
    folders: look.folders.map((f) => ({ ...path(f), lastProject: f.lastProject === null ? null : outside(f.lastProject) })),
    ...(look.refused === undefined ? {} : { refused: path(look.refused) }),
  };
};

/** A path of the fake home, on the PC. */
export const onPc = (path: string): string => outside(path.replace(/^~/, HOME));
