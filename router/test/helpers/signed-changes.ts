// Machines of a list and what they sign (trust.md §2.3, state.md §18.1), as the program does it.
import { changeBytes, type ChangeSigned, type MachineList } from "../../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, symlinkContentIdOf } from "../../../contracts/ts/src/files-service.ts";
import { base64url, sha256Hex } from "../../src/lib/crypto.ts";
import { call, type Json, type Who } from "./client.ts";

const enc = new TextEncoder();
const NOBODYS = base64url(new Uint8Array(32).fill(9));

export class Signer {
  private constructor(
    readonly id: string,
    readonly workspace: string,
    /** The public half, as the list has it. */
    readonly day: string,
    private readonly key: CryptoKey,
  ) {}

  static async make(id: string, workspace: string): Promise<Signer> {
    const pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
    return new Signer(id, workspace, base64url(new Uint8Array((await crypto.subtle.exportKey("raw", pair.publicKey)) as ArrayBuffer)), pair.privateKey);
  }

  /** `c` with its signature. `there`: what a change of kind `sign` leaves as it is, null for a delete. */
  async change(ns: string, c: Json, before = 0, stamp = Math.max(Date.now(), before + 1), there?: Json | null): Promise<Json & { signed: ChangeSigned }> {
    const head = { format: 1, key: 0, by: this.id, list: 1, chain: "1d3f9479e0934b37" };
    const e: Json = c.op === "sign" ? there : c.op === "delete" ? null : c;
    const kind = e === null ? "gone" : c.op === "mkdir" ? "dir" : e.kind;
    const parts = { namespace: ns, path: c.path, kind, before, stamp, content: e?.contentId ?? "", exec: e?.exec === true, mtimeMs: e?.mtimeMs ?? 0, bytesFrom: e?.bytesFrom ?? "", override: e?.neverSyncOverride === true, result: e?.result === true, cut: e?.cut === true, wal: e?.wal === true };
    const sig = base64url(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, this.key, changeBytes(this.workspace, head, parts))));
    return { ...c, signed: { ...head, before, stamp, sig } };
  }
}

/** One machine of a list. A server has the files when it says so. */
export const machine = (s: Pick<Signer, "id" | "day">, kind: "computer" | "server", files?: "all"): MachineList["machines"][number] => ({
  id: s.id,
  name: s.id.slice(-8),
  kind,
  since: 1,
  day: s.day,
  seal: NOBODYS,
  ...(files && { files }),
  values: kind === "computer" ? { all: true } : { only: [] },
});

export const listOf = (n: number, space: string, machines: MachineList["machines"]): MachineList => ({ n, at: 1, spaces: [{ id: space, name: "Files" }], recovery: { sign: NOBODYS, seal: NOBODYS }, machines });

/** A put of this text, its piece stored first. */
export async function fileOf(who: Who, path: string, text: string, base: Json = { absent: true }, more: Json = {}): Promise<Json> {
  const bytes = enc.encode(text);
  const sha256 = await sha256Hex(bytes);
  const stored = await call("PUT", `/v1/blobs/${sha256}`, who, bytes, { "Content-Type": "application/octet-stream" });
  if (!stored.ok) throw new Error(`the piece was not stored: ${stored.status} ${await stored.text()}`);
  await stored.text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks), ...more };
}
export const linkOf = async (path: string, target: string): Promise<Json> => ({ op: "put", path, base: { absent: true }, kind: "symlink", mtimeMs: 5, size: target.length, target, contentId: await symlinkContentIdOf(target) });
export const folderOf = (path: string, base: Json = { absent: true }): Json => ({ op: "mkdir", path, base, mtimeMs: 7 });
export const deleteOf = (path: string, version: number): Json => ({ op: "delete", path, base: { version } });
