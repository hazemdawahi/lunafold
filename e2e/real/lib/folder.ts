// The linked folder of this computer and the hub's copy of it (docs/integration/real-machines.md). The hub's copy is read
// over WebDAV with an app password, so a script sees what a file app on another machine would see.
import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { Writable } from "node:stream";
import { contentIdOf, etagOf } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { DavClient } from "../../src/webdav.ts";
import { linkedFolder, NAME, Stopped } from "./common.ts";

/** Asks for the app password, unless LUNAFOLD_APP_PASSWORD holds it. What is typed stays hidden. */
async function appPassword(): Promise<string> {
  const given = process.env.LUNAFOLD_APP_PASSWORD;
  if (given !== undefined && given !== "") return given;
  process.stdout.write("Paste an app password for the linked folder (it stays hidden): ");
  const hidden = createInterface({ input: process.stdin, output: new Writable({ write: (_c, _e, done) => done() }), terminal: process.stdin.isTTY });
  const typed = await new Promise<string>((resolve) => hidden.question("", resolve));
  hidden.close();
  process.stdout.write("\n");
  return typed.trim();
}

/** The ETag that the hub gives these bytes. */
export async function etag(bytes: Buffer): Promise<string> {
  const size = bytes.length <= DEFAULTS.singleChunkMaxBytes ? Math.max(bytes.length, 1) : DEFAULTS.workerChunkBytes;
  const chunks = [];
  for (let at = 0; at < bytes.length; at += size) {
    const chunk = bytes.subarray(at, at + size);
    chunks.push({ sha256: createHash("sha256").update(chunk).digest("hex"), size: chunk.length });
  }
  return etagOf(await contentIdOf(chunks));
}

export class LinkedFolder {
  readonly path: string;
  readonly hub: string;
  readonly dav: DavClient;
  private readonly program: string;

  private constructor(path: string, hub: string, dav: DavClient, program: string) {
    this.path = path;
    this.hub = hub;
    this.dav = dav;
    this.program = program;
  }

  static async open(): Promise<LinkedFolder> {
    const { path, hub } = linkedFolder();
    const password = await appPassword();
    // The root of WebDAV names the folders that this password opens.
    const res = await fetch(`${hub}/dav/`, { headers: { ...NAME, authorization: `Basic ${Buffer.from(`lunafold:${password}`).toString("base64")}` }, signal: AbortSignal.timeout(30_000) });
    const [name] = res.status === 200 ? (await res.text()).split("\n") : [];
    if (name === undefined || name === "") throw new Stopped(`the hub did not take the app password (${res.status})`);
    const program = ["lunafold", "lunafold.exe"].map((n) => join(homedir(), ".lunafold", "bin", n)).find((p) => existsSync(p)) ?? "lunafold";
    return new LinkedFolder(path, hub, new DavClient(hub, name, password), program);
  }

  /** Whether Lunafold on this computer says that it is connected to the hub. */
  async connected(): Promise<boolean> {
    return new Promise((resolve) => {
      execFile(this.program, ["status", "--json"], { timeout: 30_000 }, (err, out) => {
        try {
          resolve(err === null && (JSON.parse(out) as { router: { connected: boolean } }).router.connected);
        } catch {
          resolve(false);
        }
      });
    });
  }

  /** The files of one folder in it, on this computer: name to ETag. */
  async here(folder: string): Promise<Map<string, string>> {
    const dir = join(this.path, folder);
    const out = new Map<string, string>();
    if (!existsSync(dir)) return out;
    for (const name of readdirSync(dir)) if (!name.startsWith(".") && statSync(join(dir, name)).isFile()) out.set(name, await etag(readFileSync(join(dir, name))));
    return out;
  }

  /** The same files as the hub has them. */
  async there(folder: string): Promise<Map<string, string>> {
    const out = new Map<string, string>();
    for (const e of await this.dav.propfind(folder, 1)) if (!e.isCollection) out.set(e.path.slice(folder.length + 1), e.props.get("{DAV:}getetag") ?? "");
    return out;
  }
}

/** What differs between the files that should be there and those that are: a missing one, an old one, one too many. */
export function differences(want: Map<string, string>, got: Map<string, string>, where: string): string[] {
  const out: string[] = [];
  for (const [name, tag] of want) {
    if (!got.has(name)) out.push(`${name} is missing ${where}`);
    else if (got.get(name) !== tag) out.push(`${name} is not the last version ${where}`);
  }
  for (const name of got.keys()) if (!want.has(name)) out.push(`${name} should not be ${where}`);
  return out;
}
