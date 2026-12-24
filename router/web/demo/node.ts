// What the browser tests' hub takes from Node, for a page: only what it uses. vite.config.ts puts this file in the place of
// node:crypto, node:zlib, ws and xlsx for the files of e2e/mock and for no others, and gives them this Buffer.

const utf8 = new TextEncoder();
// A mark at the start of a file is part of the file.
const text = new TextDecoder("utf-8", { ignoreBOM: true });
const ofChars = (s: string) => Uint8Array.from(s, (c) => c.charCodeAt(0));

// Without the lists of arguments of Uint8Array: TypeScript takes only the last one of a class that has several.
const Bytes = Uint8Array as unknown as { new (...a: unknown[]): Uint8Array<ArrayBuffer> };

export class Buffer extends Bytes {
  static alloc(size: number): Buffer {
    return new Buffer(size);
  }

  static from(from: string | Uint8Array | ArrayBuffer | readonly number[], coding = "utf8"): Buffer {
    if (typeof from !== "string") return new Buffer(from);
    if (coding === "base64url") return new Buffer(ofChars(atob(from.replace(/-/g, "+").replace(/_/g, "/"))));
    return new Buffer(coding === "latin1" || coding === "ascii" ? ofChars(from) : utf8.encode(from));
  }

  static concat(all: readonly Uint8Array[]): Buffer {
    const out = new Buffer(all.reduce((n, b) => n + b.length, 0));
    let at = 0;
    for (const b of all) {
      out.set(b, at);
      at += b.length;
    }
    return out;
  }

  static byteLength(s: string): number {
    return utf8.encode(s).length;
  }

  override toString(coding = "utf8"): string {
    if (coding === "hex") return Array.from(this, (b) => b.toString(16).padStart(2, "0")).join("");
    if (coding === "base64url") return btoa(Array.from(this, (b) => String.fromCharCode(b)).join("")).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
    return text.decode(this);
  }

  private get view(): DataView {
    return new DataView(this.buffer, this.byteOffset, this.byteLength);
  }
  writeUInt16LE(v: number, at = 0): void {
    this.view.setUint16(at, v, true);
  }
  writeUInt32LE(v: number, at = 0): void {
    this.view.setUint32(at, v, true);
  }
  writeUInt32BE(v: number, at = 0): void {
    this.view.setUint32(at, v);
  }
}

export const randomBytes = (n: number): Buffer => new Buffer(crypto.getRandomValues(new Uint8Array(n)));
/** For a code that is only looked at here. */
export const randomInt = (below: number): number => Math.floor(Math.random() * below);

// The constants of SHA-256: the first 32 bits behind the point of the roots of the first primes (FIPS 180-4, 4.2.2 and 5.3.3).
const CUBE = new Uint32Array(64);
const SQUARE = new Uint32Array(8);
for (let n = 2, i = 0; i < 64; n++) {
  let prime = true;
  for (let d = 2; d * d <= n; d++) if (n % d === 0) prime = false;
  if (!prime) continue;
  const bits = (x: number) => (x - Math.floor(x)) * 2 ** 32;
  if (i < 8) SQUARE[i] = bits(Math.sqrt(n));
  CUBE[i++] = bits(Math.cbrt(n));
}
const turn = (x: number, n: number) => (x >>> n) | (x << (32 - n));

/** SHA-256 at once: the page's own (crypto.subtle) answers later, and the hub does not wait for it. */
export function sha256(data: Uint8Array): Buffer {
  const padded = new Uint8Array(((data.length + 72) >> 6) << 6);
  padded.set(data);
  padded[data.length] = 0x80;
  const view = new DataView(padded.buffer);
  view.setUint32(padded.length - 8, Math.floor(data.length / 2 ** 29));
  view.setUint32(padded.length - 4, data.length << 3);
  const sum = SQUARE.slice();
  const w = new Uint32Array(64);
  for (let at = 0; at < padded.length; at += 64) {
    for (let i = 0; i < 64; i++) {
      const [x, y] = [w[i - 15] ?? 0, w[i - 2] ?? 0];
      w[i] = i < 16 ? view.getUint32(at + i * 4) : w[i - 16]! + (turn(x, 7) ^ turn(x, 18) ^ (x >>> 3)) + w[i - 7]! + (turn(y, 17) ^ turn(y, 19) ^ (y >>> 10));
    }
    let [a, b, c, d, e, f, g, h] = sum as unknown as [number, number, number, number, number, number, number, number];
    for (let i = 0; i < 64; i++) {
      const one = (h + (turn(e, 6) ^ turn(e, 11) ^ turn(e, 25)) + ((e & f) ^ (~e & g)) + CUBE[i]! + w[i]!) | 0;
      const two = ((turn(a, 2) ^ turn(a, 13) ^ turn(a, 22)) + ((a & b) ^ (a & c) ^ (b & c))) | 0;
      [h, g, f, e, d, c, b, a] = [g, f, e, (d + one) | 0, c, b, a, (one + two) | 0];
    }
    [a, b, c, d, e, f, g, h].forEach((v, i) => (sum[i]! += v));
  }
  const out = Buffer.alloc(32);
  sum.forEach((v, i) => out.writeUInt32BE(v, i * 4));
  return out;
}

/** One `update`, then `digest`: the hub's parts never add a second piece. */
export function createHash(_name: "sha256") {
  let data: Uint8Array = Buffer.alloc(0);
  function digest(): Buffer;
  function digest(coding: string): string;
  function digest(coding?: string): Buffer | string {
    return coding === undefined ? sha256(data) : sha256(data).toString(coding);
  }
  const hash = { update: (v: string | Uint8Array) => ((data = typeof v === "string" ? Buffer.from(v) : v), hash), digest };
  return hash;
}

// Only the seed of the tests has a picture and a table, and the sample workspace takes its place before anybody sees it.
export const deflateSync = (_data: Uint8Array): Buffer => Buffer.alloc(0);
export const utils = { book_new: () => ({}), aoa_to_sheet: () => ({}), book_append_sheet: () => undefined };
export const write = (): Buffer => Buffer.alloc(0);

/** The hub's end of a socket is there already (hub.ts, PageSocket): it is handed on as it is. */
export class WebSocketServer {
  handleUpgrade<T>(_req: unknown, socket: T, _head: unknown, done: (socket: T) => void): void {
    done(socket);
  }
}
