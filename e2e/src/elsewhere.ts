// A computer of the owner that is on the list and runs no program here: each file that it saves is one signed change (state.md
// §18.1), at the hub before `saves` returns. So a test knows the moment, and a file can have a name that no disk here takes.
import { join } from "node:path";
import type { Base, CommitResult, Entry, PutChange } from "../../contracts/ts/src/index.ts";
import { chunksOfBytes, contentIdOfChunks, crc32Hex } from "./content.ts";
import { idempotencyKey } from "./http.ts";
import type { Stack } from "./stack.ts";

export class Elsewhere {
  readonly token: string;
  private readonly s: Pick<Stack, "phone" | "spaceNs" | "list">;
  private readonly state: string;

  /** Of a computer that is on the list already: `state` has its keys. Without a list nothing is signed. */
  constructor(s: Pick<Stack, "phone" | "spaceNs" | "list">, state: string, token: string) {
    this.s = s;
    this.state = state;
    this.token = token;
  }

  static async add(s: Stack, name: string): Promise<Elsewhere> {
    return new Elsewhere(s, join(s.runDir, "devices", name), (await s.device(name)).token);
  }

  /**
   * Saves `data` at `path`, over what the hub has there, and makes the folders above it. `more` is what else the change says.
   * `unsent`: the hub gets no byte of it, only the change.
   */
  async saves(path: string, data: string | Buffer, more: Partial<PutChange> = {}, unsent = false): Promise<CommitResult> {
    const { phone, spaceNs: ns } = this.s;
    const bytes = Buffer.from(data);
    const chunks = chunksOfBytes(bytes);
    let off = 0;
    for (const c of unsent ? [] : chunks) {
      await phone.bearer(this.token, "PUT", `/v1/blobs/${c.sha256}`, new Uint8Array(bytes.subarray(off, (off += c.size))));
    }
    const mtimeMs = Date.now();
    const changes: object[] = [];
    const add = async (entry: { path: string; kind: string }, change: object, there: Entry | null): Promise<void> => {
      const base: Base = there === null ? { absent: true } : { version: there.version };
      const signed = await this.s.list?.signedChange(this.state, ns, entry, there?.signed?.stamp ?? 0);
      changes.push({ ...change, base, ...(signed && { signed }) });
    };
    const parts = path.split("/");
    for (let i = 1; i < parts.length; i++) {
      const folder = { path: parts.slice(0, i).join("/"), mtimeMs };
      if ((await this.entry(folder.path)) === null) await add({ ...folder, kind: "dir" }, { op: "mkdir", ...folder }, null);
    }
    const file = { path, kind: "file", size: bytes.length, chunks, contentId: contentIdOfChunks(chunks), exec: false, mtimeMs, ...more };
    await add(file, { op: "put", ...file, crc32: crc32Hex(bytes) }, await this.entry(path));
    return (await phone.bearer<CommitResult>(this.token, "POST", `/v1/ns/${ns}/commit`, { idempotencyKey: idempotencyKey(), changes })).body;
  }

  private async entry(path: string): Promise<Entry | null> {
    const r = await this.s.phone.bearer<Entry & { entry?: Entry }>(this.token, "GET", `/v1/ns/${this.s.spaceNs}/entry?path=${encodeURIComponent(path)}`, undefined, [404]);
    return r.status === 404 ? null : (r.body.entry ?? r.body);
  }
}
