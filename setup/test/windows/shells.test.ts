// The line that a person types on a PC, in each shell that Windows has, with the package as npm gets it: packed here and
// served by a registry on this computer. Windows' own PowerShell runs no script until its user allows it, which is why
// the line says `npx.cmd` (D-862). Elsewhere the same test types `npx` into sh.
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { build } from "esbuild";
import { afterAll, beforeAll, expect, it } from "vitest";
import { childEnv, nodeExec } from "../../src/io/exec.ts";
import { nodeFs } from "../../src/io/fs.ts";
import { npmCli } from "../../src/io/tools.ts";
import { forHere } from "../../src/ui/look.ts";

const SETUP = join(import.meta.dirname, "../..");
const manifest = JSON.parse(readFileSync(join(SETUP, "package.json"), "utf8")) as { version: string };
const exec = nodeExec(process.env);
let home = "";
let served = 0;
let registry: Server;
let env: Record<string, string>;

beforeAll(async () => {
  home = mkdtempSync(join(tmpdir(), "lunafold shells "));
  // The person stands in another folder than the package: npx would take that one from the disk.
  for (const name of ["package", "projects"]) mkdirSync(join(home, name));
  writeFileSync(join(home, "projects", "script.ps1"), "'a script runs'\r\n");
  const from = { bundle: true, platform: "node", format: "esm", logLevel: "error" } as const;
  await build({ ...from, target: "es2018", external: ["./main.js"], entryPoints: [join(SETUP, "src/cli.ts")], outfile: join(home, "package/dist/cli.js") });
  await build({ ...from, target: "node22", entryPoints: [join(SETUP, "src/main.ts")], outfile: join(home, "package/dist/main.js") });
  writeFileSync(join(home, "package", "package.json"), JSON.stringify(manifest));
  writeFileSync(join(home, "npmrc"), "");

  registry = createServer((req, res) => {
    if (req.url === "/lunafold.tgz") {
      served++;
      return void res.end(readFileSync(join(home, "package", `lunafold-${manifest.version}.tgz`)));
    }
    if (req.url !== "/lunafold") return void res.writeHead(404).end("{}");
    const dist = { tarball: `${env["npm_config_registry"]}lunafold.tgz` };
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ name: "lunafold", "dist-tags": { latest: manifest.version }, versions: { [manifest.version]: { ...manifest, dist } } }));
  });
  await new Promise<void>((r) => registry.listen(0, "127.0.0.1", r));
  // No setting and no package of the person who runs the tests.
  env = {
    ...childEnv(process.env),
    HOME: home,
    npm_config_userconfig: join(home, "npmrc"),
    npm_config_cache: join(home, "cache"),
    npm_config_registry: `http://127.0.0.1:${(registry.address() as AddressInfo).port}/`,
    npm_config_update_notifier: "false",
  };
  const packed = await npmCli(exec, nodeFs()).run(["pack"], { env, cwd: join(home, "package"), timeoutMs: 120_000 });
  expect(packed.code, packed.stderr).toBe(0);
}, 180_000);
afterAll(() => {
  registry.close();
  rmSync(home, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 });
});

const LINE = forHere("npx lunafold --version");
const system = (path: string) => join(process.env["SystemRoot"] ?? "C:\\Windows", "System32", path);
// "Restricted" is what a new user has. A script shows that it holds: a rule of the PC could have replaced it. It is no command
// of a module, which a shell started from another PowerShell may not find.
const REFUSED = "try { & ./script.ps1 } catch [System.Management.Automation.PSSecurityException] { 'no script runs' }";
const powershell = ["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Restricted", "-Command", `${REFUSED}; ${LINE}`];
const SHELLS: [name: string, program: string, args: string[], says: string[]][] =
  process.platform === "win32"
    ? [
        ["Windows PowerShell", system("WindowsPowerShell\\v1.0\\powershell.exe"), powershell, ["no script runs"]],
        ["PowerShell 7", join(process.env["ProgramFiles"] ?? "", "PowerShell\\7\\pwsh.exe"), powershell, ["no script runs"]],
        ["CMD", system("cmd.exe"), ["/d", "/c", LINE], []],
      ]
    : [["sh", "/bin/sh", ["-c", LINE], []]];

it.each(SHELLS)("%s starts setup from npm with the line that we show", async (_, program, args, says) => {
  expect(existsSync(program), program).toBe(true);
  const r = await exec.run(program, args, { env, cwd: join(home, "projects"), timeoutMs: 120_000 });
  expect([r.code, r.stdout.trim().split(/\r?\n/)], r.stderr).toEqual([0, [...says, manifest.version]]);
  expect(served, "it came from the registry").toBeGreaterThan(0);
}, 180_000);
