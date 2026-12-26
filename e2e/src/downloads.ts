// A stand-in for the places that a server fetches a project's tools and packages from (contracts/environment.md §4, §5):
// nodejs.org, as the runner's test switch LUNAFOLD_TEST_PROJECT_URL asks for it (/nodejs.org/dist/...), and a registry of
// npm packages whose addresses stand in the lock files that this writes. Its Node is the one that runs the test, behind a
// one-line script, and its npm is that Node's. Nothing leaves this machine.
import { execFileSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { dirname, join } from "node:path";

const VERSION = process.versions.node;
const SYSTEM = `${process.platform}-${process.arch}`;
/** The npm of the Node that runs the test. */
export const NPM = join(dirname(process.execPath), "..", "lib", "node_modules", "npm", "bin", "npm-cli.js");

export class Downloads {
  /** Every address that was asked for, in order. */
  readonly asked: string[] = [];
  /** The packages that it answers for. */
  private readonly files = new Map<string, Buffer>();
  private held: Array<() => void> | null = null;
  private holds = /./;
  private gone = false;
  private readonly server = createServer((req, res) => this.answer(req.url ?? "", res));

  private constructor(private readonly dir: string) {
    const top = `node-v${VERSION}-${SYSTEM}`;
    const node = this.packed("node", top, { "bin/node": `#!/bin/sh\nexec '${process.execPath}' "$@"\n`, "bin/npm": `#!/bin/sh\nexec '${process.execPath}' '${NPM}' "$@"\n` });
    const dist = "/nodejs.org/dist/";
    this.files.set(`${dist}index.json`, Buffer.from(JSON.stringify([{ version: `v${VERSION}`, lts: "Test", files: [SYSTEM, `osx-${process.arch}-tar`] }])));
    this.files.set(`${dist}v${VERSION}/SHASUMS256.txt`, Buffer.from(`${createHash("sha256").update(node).digest("hex")}  ${top}.tar.gz\n`));
    this.files.set(`${dist}v${VERSION}/${top}.tar.gz`, node);
  }

  static async start(dir: string): Promise<Downloads> {
    mkdirSync(dir, { recursive: true });
    const d = new Downloads(dir);
    await new Promise<void>((done) => d.server.listen(0, "127.0.0.1", done));
    return d;
  }

  get url(): string {
    return `http://127.0.0.1:${(this.server.address() as AddressInfo).port}`;
  }

  /**
   * package.json and package-lock.json of a project that needs one package, `name`, which says `word`. `scripts` are the
   * project's own, and `bytes` is how much more the package has, which does not pack.
   */
  project(name: string, word: string, more: { scripts?: Record<string, string>; bytes?: number | undefined } = {}): Record<string, string> {
    const tgz = this.packed(name, "package", {
      "package.json": JSON.stringify({ name, version: "1.0.0", main: "index.js" }),
      "index.js": `module.exports = ${JSON.stringify(word)};\n`,
      ...(more.bytes !== undefined && { "big.bin": randomBytes(more.bytes) }),
    });
    const path = `/${name}/-/${name}-1.0.0.tgz`;
    this.files.set(path, tgz);
    const own = { name: "shop", version: "1.0.0", dependencies: { [name]: "1.0.0" }, engines: { node: `>=${VERSION}` } };
    const got = { version: "1.0.0", resolved: `${this.url}${path}`, integrity: `sha512-${createHash("sha512").update(tgz).digest("base64")}` };
    return {
      "package.json": `${JSON.stringify({ ...own, scripts: more.scripts }, null, 2)}\n`,
      "package-lock.json": `${JSON.stringify({ name: own.name, version: own.version, lockfileVersion: 3, requires: true, packages: { "": own, [`node_modules/${name}`]: got } }, null, 2)}\n`,
    };
  }

  /** From now on nobody gets an answer until `letGo`, or nobody who asks for one of these addresses. */
  hold(only = /./): void {
    this.held ??= [];
    this.holds = only;
  }

  letGo(): void {
    const held = this.held ?? [];
    this.held = null;
    for (const go of held) go();
  }

  /** How many wait for an answer now. */
  get waiting(): number {
    return this.held?.length ?? 0;
  }

  /** The server's network is gone: every connection breaks at once. */
  cut(gone: boolean): void {
    this.gone = gone;
  }

  async stop(): Promise<void> {
    this.letGo();
    this.server.closeAllConnections();
    await new Promise<void>((done) => this.server.close(() => done()));
    rmSync(this.dir, { recursive: true, force: true });
  }

  private answer(path: string, res: ServerResponse): void {
    this.asked.push(path);
    if (this.gone) {
      res.destroy();
      return;
    }
    if (this.held !== null && this.holds.test(path)) {
      this.held.push(() => this.answer(path, res));
      return;
    }
    const body = this.files.get(path);
    res.writeHead(body ? 200 : 404, { "content-length": body?.length ?? 0 }).end(body);
  }

  /** A .tar.gz with these programs and files below the folder `top`. */
  private packed(name: string, top: string, files: Record<string, string | Buffer>): Buffer {
    const dir = join(this.dir, name);
    for (const [path, text] of Object.entries(files)) {
      mkdirSync(dirname(join(dir, top, path)), { recursive: true });
      writeFileSync(join(dir, top, path), text, { mode: path.startsWith("bin/") ? 0o755 : 0o644 });
    }
    execFileSync("tar", ["-czf", join(dir, "it.tar.gz"), "-C", dir, top], { env: { PATH: "/usr/bin:/bin", COPYFILE_DISABLE: "1" } });
    return readFileSync(join(dir, "it.tar.gz"));
  }
}
