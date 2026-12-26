// A stand-in for uv, Python's package manager (contracts/environment.md §11.4): it answers what Lunafold asks and makes the
// folders that the real one makes. It lies where a computer keeps the uv that Lunafold brought, so none is fetched. Nothing
// leaves this machine.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { PROJECT_DEFAULTS } from "../../contracts/ts/src/index.ts";

/** The Python that `project` asks for. The stand-in has a newer one too. */
export const PYTHON = "3.12.9";

const PROGRAM = `
const { appendFileSync, existsSync, mkdirSync, readFileSync, renameSync, rmSync, symlinkSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
const args = process.argv.slice(2);
appendFileSync(join(__dirname, "calls"), JSON.stringify(args) + "\\n");
const after = (name) => args[args.indexOf(name) + 1];
const dir = args.includes("--directory") ? after("--directory") : process.cwd();
const key = (version) => "cpython-" + version + "-test";
const site = join(dir, ".venv", "lib", "python3.12", "site-packages");
const wanted = () => [...readFileSync(join(dir, "uv.lock"), "utf8").matchAll(/name = "(.+)"\\nversion = "(.+)"\\nsource = \\{ registry/g)].map(([, name, version]) => join(site, name + "-" + version + ".dist-info"));
if (args[0] === "python" && args[1] === "list") {
  console.log(JSON.stringify(["3.13.5", "${PYTHON}"].map((version) => ({ key: key(version), version, path: null, variant: "default", implementation: "cpython" }))));
} else if (args[0] === "python" && args[1] === "install") {
  const [to, half] = [key(args.at(-1)), ".half"].map((name) => join(process.env.UV_PYTHON_INSTALL_DIR, name));
  mkdirSync(join(half, "bin"), { recursive: true });
  writeFileSync(join(half, "bin", "python3"), "#!/bin/sh\\necho 'Python " + args.at(-1) + "'\\n", { mode: 0o755 });
  rmSync(to, { recursive: true, force: true });
  renameSync(half, to);
} else if (args[0] === "venv") {
  const python = after("--python");
  mkdirSync(join(dir, ".venv", "bin"), { recursive: true });
  mkdirSync(site, { recursive: true });
  rmSync(join(dir, ".venv", "bin", "python"), { force: true });
  symlinkSync(python, join(dir, ".venv", "bin", "python"));
  writeFileSync(join(dir, ".venv", ".gitignore"), "*");
  writeFileSync(join(dir, ".venv", "pyvenv.cfg"), "version_info = " + /cpython-([\\d.]+)/.exec(python)[1] + "\\n");
} else if (args[0] === "sync" && args.includes("--check")) {
  process.exit(wanted().every(existsSync) ? 0 : 1);
} else if (args[0] === "sync" && args.includes("--dry-run")) { // its store has each archive, so none would be downloaded
  console.log("Would create project environment at: " + process.env.UV_PROJECT_ENVIRONMENT + "\\nWould install " + wanted().length + " package");
} else if (args[0] === "sync" && args.includes("--frozen")) {
  for (const place of wanted()) {
    mkdirSync(place, { recursive: true });
    writeFileSync(join(place, "METADATA"), "a package");
  }
} else {
  console.error("the uv stand-in refuses: " + args.join(" "));
  process.exit(1);
}
`;

export class Uv {
  private readonly dir: string;

  constructor(private readonly home: string) {
    this.dir = join(home, ".lunafold", "tools", "uv", PROJECT_DEFAULTS.projectUv, ".bin");
    mkdirSync(this.dir, { recursive: true });
    // .cjs: at GitHub this folder lies below e2e/, whose package.json says "module".
    writeFileSync(join(this.dir, "uv.cjs"), PROGRAM);
    writeFileSync(join(this.dir, "uv"), `#!/bin/sh\nexec '${process.execPath}' '${join(this.dir, "uv.cjs")}' "$@"\n`, { mode: 0o755 });
  }

  /** A project that needs one package and Python 3.12. */
  static project(): Record<string, string> {
    return {
      "pyproject.toml": `[project]\nname = "notes"\nversion = "0.1.0"\nrequires-python = "==3.12.*"\ndependencies = ["idna"]\n`,
      "uv.lock": `version = 1\nrevision = 3\nrequires-python = "==3.12.*"\n\n[[package]]\nname = "idna"\nversion = "3.10"\nsource = { registry = "https://pypi.org/simple" }\nwheels = [\n    { url = "https://files.pythonhosted.org/packages/idna-3.10-py3-none-any.whl", hash = "sha256:${"0".repeat(64)}" },\n]\n\n[[package]]\nname = "notes"\nversion = "0.1.0"\nsource = { virtual = "." }\ndependencies = [\n    { name = "idna" },\n]\n`,
    };
  }

  /** The packages of `project` are in the folder. */
  static ready(dir: string): boolean {
    return existsSync(join(dir, ".venv", "lib", "python3.12", "site-packages", "idna-3.10.dist-info", "METADATA"));
  }

  /** The owner's own `uv sync` in a project, with a Python of his own. */
  installs(dir: string): void {
    const pythons = join(this.home, ".local", "share", "uv", "python");
    const run = (...args: string[]): Buffer => execFileSync(join(this.dir, "uv"), args, { cwd: dir, env: { PATH: "/usr/bin:/bin", UV_PYTHON_INSTALL_DIR: pythons } });
    run("python", "install", PYTHON);
    run("venv", "--python", join(pythons, `cpython-${PYTHON}-test`, "bin", "python3"), ".venv");
    run("sync", "--frozen");
  }

  calls(): string[][] {
    const file = join(this.dir, "calls");
    return existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as string[]) : [];
  }
}
