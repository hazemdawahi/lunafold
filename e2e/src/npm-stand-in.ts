// A stand-in for npm and for its public registry (agents.md §5, §5.1). A computer that gets one has an `npm` of its own
// with an empty folder of global tools, and the registry is an HTTPS server on 127.0.0.1. The programs find it as they
// find a company's: npm's own settings name a proxy and a certificate. So no program has a switch that could send it to
// another registry, and nothing here reaches the real one: the proxy opens no other address.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { appendFileSync, chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import { createServer as createTlsServer, type Server as TlsServer } from "node:https";
import type { Socket } from "node:net";
import { basename, dirname, join } from "node:path";
import { NPM_REGISTRY, type Certificates } from "./tls.ts";

/** What the program below reads: where its folders are, and what it says of its settings. */
interface NpmSettings {
  prefix: string;
  packages: string;
  settings: { "https-proxy": string } & Record<string, unknown>;
}

/** npm 10.9.4 as far as Lunafold calls it. It does with a package what npm does: a plan first, then unpack, commands last. */
const PROGRAM = `
const { execFileSync } = require("node:child_process");
const { appendFileSync, existsSync, mkdirSync, readFileSync, readdirSync, symlinkSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
const args = process.argv.slice(2);
const folder = join(W.prefix, "lib", "node_modules");
appendFileSync(join(W.prefix, "calls"), JSON.stringify(args) + "\\n");
const fail = (code) => { console.error("npm error code " + code); process.exit(1); };
const own = (dir) => JSON.parse(readFileSync(join(dir, "package.json"), "utf8"));
const here = () => readdirSync(folder).filter((n) => !n.startsWith(".")).flatMap((n) => (n.startsWith("@") ? readdirSync(join(folder, n)).map((m) => n + "/" + m) : [n]));
if (args[0] === "root") console.log(folder);
else if (args[0] === "config" && args[1] === "list") console.log(JSON.stringify(W.settings));
else if (args[0] === "ls") console.log(JSON.stringify({ name: "lib", dependencies: Object.fromEntries(here().map((n) => [n, { version: own(join(folder, n)).version, overridden: false }])) }));
else if (args[0] === "install") {
  const spec = args.at(-1);
  const [name, version] = [spec.slice(0, spec.lastIndexOf("@")), spec.slice(spec.lastIndexOf("@") + 1)];
  const record = join(W.packages, name, version + ".json");
  if (!existsSync(record)) fail("E404");
  const { dist, bin } = JSON.parse(readFileSync(record, "utf8"));
  if (args.includes("--package-lock-only")) {
    const packages = { "": {}, ["node_modules/" + name]: { version, resolved: dist.tarball, integrity: dist.integrity } };
    writeFileSync("package-lock.json", JSON.stringify({ lockfileVersion: 3, packages }));
    process.exit(0);
  }
  if (!args.includes("-g") || !args.includes("--ignore-scripts")) fail("ESTANDIN");
  const dir = join(folder, name);
  mkdirSync(dir, { recursive: true });
  execFileSync("/usr/bin/tar", ["-xzf", join(W.packages, name, version + ".tgz"), "-C", dir, "--strip-components=1"]);
  for (const [command, file] of Object.entries(bin)) symlinkSync(join("../lib/node_modules", name, file), join(W.prefix, "bin", command));
  console.log("added 1 package");
} else fail("EUSAGE");
`;

export class PublicRegistry {
  /** The path of every request that it answered. */
  readonly asked: string[] = [];
  /** Every other address that somebody wanted through the proxy: none was opened. */
  readonly refused: string[] = [];
  private readonly packages: string;
  private readonly port: number;
  private readonly certs: Certificates;
  private readonly tls: TlsServer;
  private readonly proxy: Server;
  private readonly sockets = new Set<Socket>();

  constructor(o: { dir: string; port: number; certs: Certificates }) {
    this.packages = join(o.dir, "packages");
    mkdirSync(this.packages, { recursive: true });
    this.port = o.port;
    this.certs = o.certs;
    this.tls = createTlsServer({ key: readFileSync(o.certs.keyPath), cert: readFileSync(o.certs.certPath) }, (req, res) => {
      const path = decodeURIComponent(new URL(req.url ?? "/", `https://${NPM_REGISTRY}`).pathname).slice(1);
      this.asked.push(path);
      const [name, file] = path.includes("/-/") ? path.split("/-/") as [string, string] : [dirname(path), `${basename(path)}.json`];
      // <name>/-/<name without its scope>-<version>.tgz
      const at = join(this.packages, name, file.endsWith(".tgz") ? file.slice(basename(name).length + 1) : file);
      if (existsSync(at)) res.end(readFileSync(at));
      else res.writeHead(404, { "content-type": "application/json" }).end('"Not Found"');
    });
    this.proxy = createServer((req, res) => {
      this.refused.push(String(req.url));
      res.writeHead(403).end();
    });
    this.proxy.on("connect", (req, socket: Socket) => {
      this.sockets.add(socket);
      socket.on("close", () => this.sockets.delete(socket)).on("error", () => {});
      if (req.url !== `${NPM_REGISTRY}:443`) {
        this.refused.push(String(req.url));
        socket.end("HTTP/1.1 403 Forbidden\r\n\r\n");
        return;
      }
      socket.write("HTTP/1.1 200 Connection Established\r\n\r\n");
      this.tls.emit("connection", socket);
    });
  }

  async listen(): Promise<void> {
    await new Promise<void>((resolve, reject) => this.proxy.once("error", reject).listen(this.port, "127.0.0.1", resolve));
  }

  async close(): Promise<void> {
    for (const s of this.sockets) s.destroy();
    await new Promise<void>((resolve) => this.proxy.close(() => resolve()));
  }

  /** Puts `name`@`version` with one command into the registry. */
  publish(name: string, version: string, command: string): void {
    const dir = join(this.packages, name);
    const files = join(dir, "package");
    mkdirSync(files, { recursive: true });
    const own = { name, version, bin: { [command]: "cli.js" } };
    writeFileSync(join(files, "package.json"), JSON.stringify(own));
    writeFileSync(join(files, "cli.js"), `#!/bin/sh\necho ${command} ${version}\n`, { mode: 0o755 });
    const tgz = join(dir, `${version}.tgz`);
    execFileSync("tar", ["--format=ustar", "-czf", tgz, "-C", dir, "package"], { env: { PATH: "/usr/bin:/bin", COPYFILE_DISABLE: "1" } });
    const integrity = `sha512-${createHash("sha512").update(readFileSync(tgz)).digest("base64")}`;
    const tarball = `https://${NPM_REGISTRY}/${name}/-/${basename(name)}-${version}.tgz`;
    writeFileSync(join(dir, `${version}.json`), JSON.stringify({ ...own, dist: { tarball, integrity } }));
  }

  /** A computer's own npm, with its folder at `prefix`. */
  npm(prefix: string): Npm {
    const settings = { registry: `https://${NPM_REGISTRY}/`, "npm-version": "10.9.4", before: null, "https-proxy": `http://127.0.0.1:${this.port}`, cafile: this.certs.caCertPath };
    return new Npm({ prefix, packages: this.packages, settings });
  }
}

export class Npm {
  readonly binDir: string;
  /** The one way to its registry, which opens no other address. */
  readonly proxy: string;
  private readonly prefix: string;
  private readonly folder: string;

  constructor(o: NpmSettings) {
    this.prefix = o.prefix;
    this.binDir = join(o.prefix, "bin");
    this.proxy = o.settings["https-proxy"];
    this.folder = join(o.prefix, "lib", "node_modules");
    // As Node.js puts it there: bin/npm is a link into the package.
    const program = join(this.folder, "npm", "bin", "npm-cli.js");
    for (const d of [dirname(program), this.binDir]) mkdirSync(d, { recursive: true });
    writeFileSync(join(this.folder, "npm", "package.json"), JSON.stringify({ name: "npm", version: "10.9.4", type: "commonjs" }));
    writeFileSync(program, `#!${process.execPath}\nconst W = ${JSON.stringify(o)};\n${PROGRAM}`);
    chmodSync(program, 0o755);
    symlinkSync("../lib/node_modules/npm/bin/npm-cli.js", join(this.binDir, "npm"));
    appendFileSync(join(this.prefix, "calls"), "");
  }

  /** The owner's own `npm install -g`. */
  install(name: string, version: string): void {
    execFileSync(join(this.binDir, "npm"), ["install", "-g", "--ignore-scripts", `${name}@${version}`], { env: { PATH: "/usr/bin:/bin" }, stdio: ["ignore", "ignore", "pipe"] });
  }

  /** A tool from the owner's company, which the public registry does not have. */
  installOwn(name: string, version: string, command: string): void {
    const dir = join(this.folder, name);
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, "package.json"), JSON.stringify({ name, version, bin: { [command]: "cli.js" } }));
    writeFileSync(join(dir, "cli.js"), "#!/bin/sh\necho own\n", { mode: 0o755 });
    symlinkSync(join("../lib/node_modules", name, "cli.js"), join(this.binDir, command));
  }

  /** Its global tools without npm itself: name → version. One that npm writes right now is not there yet. */
  tools(): Record<string, string> {
    const names = readdirSync(this.folder).filter((n) => !n.startsWith(".") && n !== "npm");
    const all = names.flatMap((n) => (n.startsWith("@") ? readdirSync(join(this.folder, n)).map((m) => `${n}/${m}`) : [n]));
    return Object.fromEntries(all.sort().flatMap((n) => {
      try {
        return [[n, (JSON.parse(readFileSync(join(this.folder, n, "package.json"), "utf8")) as { version: string }).version]];
      } catch {
        return [];
      }
    }));
  }

  /** What `command` prints. */
  runs(command: string): string {
    return execFileSync(join(this.binDir, command), { env: { PATH: "/usr/bin:/bin" }, encoding: "utf8" }).trim();
  }

  /** The calls so far. */
  calls(): string[][] {
    return readFileSync(join(this.prefix, "calls"), "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as string[]);
  }
}
