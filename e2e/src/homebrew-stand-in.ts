// A stand-in for Homebrew on a Mac (contracts/environment.md §11.1, §11.5): a folder as Homebrew keeps it, and a `brew` that
// answers what Lunafold asks. It writes down each call with its environment. The real one is never met: the daemon's test
// switch names this folder in its place. Nothing leaves this machine. A formula of a database (§11.7) has its settings and its
// folder, and `brew services start` puts its file into the home folder, so no launchctl ever runs.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { Databases } from "./docker-stand-in.ts";

/** What Homebrew's lists know: a formula, an app that is only copied, or one with an installer that wants a password. */
export interface Brewed {
  kind: "formula" | "app" | "pkg";
  /** From another tap. */
  tap?: string;
  /** Of a database: the port in its settings, never a usual one. */
  port?: number;
}

const PROGRAM = `
const { appendFileSync, mkdirSync, renameSync, writeFileSync } = require("node:fs");
const { dirname, join } = require("node:path");
const args = process.argv.slice(2);
const appOf = (name) => join(W.apps, name + ".app");
const plist = (name) => join(W.home, "Library", "LaunchAgents", "homebrew.mxcl." + name + ".plist");
const write = (path, text, mode = 0o644) => {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path + ".new", text, { mode });
  renameSync(path + ".new", path);
};
/** One tool in the folders, as an install leaves it. Its receipt comes last. */
const put = (name) => {
  const it = W.catalog[name];
  const receipt = (tap) => JSON.stringify({ installed_on_request: true, time: 1700000000, source: { tap: it.tap ?? tap } });
  if (it.kind === "formula") {
    write(join(W.prefix, "Cellar", name, "1.0", "bin", name), "a program");
    if (it.port && name.startsWith("postgresql")) {
      write(join(W.prefix, "var", name, "postgresql.conf"), "#port = 5432\\nport = " + it.port + "\\t# (change requires restart)\\n");
      // Nobody may call it: a call stands with the others, and is refused.
      write(join(W.prefix, "opt", name, "bin", "psql"), "#!/bin/sh\\nexec '" + process.execPath + "' '" + __filename + "' psql " + name + "\\n", 0o755);
    } else if (it.port) write(join(W.prefix, "etc", name + ".conf"), "port " + it.port + "\\n");
    write(join(W.prefix, "Cellar", name, "1.0", "INSTALL_RECEIPT.json"), receipt("homebrew/core"));
  } else {
    write(join(appOf(name), "Contents", "Info.plist"), "an app");
    mkdirSync(join(W.prefix, "Caskroom", name, "1.0"), { recursive: true });
    write(join(W.prefix, "Caskroom", name, ".metadata", "INSTALL_RECEIPT.json"), receipt("homebrew/cask"));
  }
};
if (args[0] === "the-owner-has") {
  args.slice(1).forEach(put);
  process.exit(0);
}
const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("HOMEBREW_")));
appendFileSync(join(W.prefix, "calls"), JSON.stringify({ args, env }) + "\\n");
const fail = (text) => { console.error("Error: " + text); process.exit(1); };
const name = args.at(-1);
const it = W.catalog[name];
if (!it) fail("No available formula or cask with the name " + name);
const cask = it.kind !== "formula";
if (args[0] === "info" && args[1] === "--json=v2" && args[2] === "--cask" && cask) {
  const artifacts = it.kind === "app" ? [{ app: [name + ".app"], target: appOf(name) }, { zap: [] }] : [{ pkg: [name + ".pkg"] }, { uninstall: [] }];
  console.log(JSON.stringify({ formulae: [], casks: [{ token: name, tap: "homebrew/cask", installed: null, depends_on: {}, artifacts }] }));
} else if (args[0] === "install" && args.includes(cask ? "--cask" : "--formula")) {
  if (args.includes("--dry-run")) console.log("==> Would install 1 " + (cask ? "cask" : "formula") + ": " + name);
  else if (it.kind === "pkg") fail("the stand-in has no password");
  else put(name);
} else if (args[0] === "services" && args[1] === "start" && args.length === 3 && it.port) {
  write(plist(name), "a service");
  console.log("==> Successfully started " + name);
} else fail("the brew stand-in refuses: " + args.join(" "));
`;

export class Homebrew {
  readonly prefix: string;
  /** Its databases that run. */
  readonly databases = new Databases();
  private readonly program: string;
  private readonly home: string;
  private readonly catalog: Record<string, Brewed>;
  private looks: NodeJS.Timeout | null = null;

  /** `home` is the home folder that the apps go to: nothing is written to /Applications. */
  constructor(prefix: string, home: string, catalog: Record<string, Brewed>) {
    this.prefix = prefix;
    this.home = home;
    this.catalog = catalog;
    this.program = join(prefix, "brew.cjs");
    mkdirSync(join(home, "Applications"), { recursive: true });
    mkdirSync(prefix, { recursive: true });
    writeFileSync(this.program, `const W = ${JSON.stringify({ prefix, home, apps: join(home, "Applications"), catalog })};\n${PROGRAM}`);
  }

  /** The person ran Homebrew's own command: from now on it is here. */
  appear(): this {
    const brew = join(this.prefix, "bin", "brew");
    mkdirSync(dirname(brew), { recursive: true });
    writeFileSync(`${brew}.new`, `#!/bin/sh\nexec '${process.execPath}' '${this.program}' "$@"\n`, { mode: 0o755 });
    renameSync(`${brew}.new`, brew);
    return this;
  }

  /** The owner's own `brew install`, some time ago. */
  has(...names: string[]): this {
    execFileSync(process.execPath, [this.program, "the-owner-has", ...names]);
    return this;
  }

  /** From now on macOS starts what has a file of `brew services start`: its port answers a moment later. */
  runs(): this {
    this.looks ??= setInterval(() => {
      for (const [name, { port }] of Object.entries(this.catalog)) {
        if (port !== undefined && !this.databases.answers(port) && this.started(name)) void this.databases.start(name.startsWith("postgresql") ? 5432 : 6379, port);
      }
    }, 200);
    return this;
  }

  /** The computer is off: none of its databases answers any more. */
  async stop(): Promise<void> {
    if (this.looks !== null) clearInterval(this.looks);
    await this.databases.stop();
  }

  started(name: string): boolean {
    return existsSync(join(this.home, "Library", "LaunchAgents", `homebrew.mxcl.${name}.plist`));
  }

  /** The owner's own `brew services start`, some time ago. */
  starts(...names: string[]): this {
    for (const name of names) execFileSync(process.execPath, [this.program, "services", "start", name]);
    rmSync(join(this.prefix, "calls"));
    return this;
  }

  /** What is installed: name → version. One that is being written is not there yet. */
  tools(): Record<string, string> {
    const list = (dir: string, receipt: string): string[] =>
      existsSync(join(this.prefix, dir)) ? readdirSync(join(this.prefix, dir)).filter((n) => existsSync(join(this.prefix, dir, n, receipt))) : [];
    const names = [...list("Cellar", join("1.0", "INSTALL_RECEIPT.json")), ...list("Caskroom", join(".metadata", "INSTALL_RECEIPT.json"))];
    return Object.fromEntries(names.sort().map((n) => [n, "1.0"]));
  }

  calls(): { args: string[]; env: Record<string, string> }[] {
    const file = join(this.prefix, "calls");
    return existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as { args: string[]; env: Record<string, string> }) : [];
  }
}
