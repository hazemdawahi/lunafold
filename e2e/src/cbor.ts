// The CBOR subset WebAuthn needs (RFC 8949): unsigned and negative integers, byte strings, text strings, arrays and
// maps (insertion order; callers give canonical order). Decoding covers the same subset for tests.

export type CborValue = number | string | Uint8Array | boolean | null | CborValue[] | CborMap;
export type CborMap = Map<number | string, CborValue>;

export function encode(v: CborValue): Uint8Array {
  const out: number[] = [];
  write(out, v);
  return Uint8Array.from(out);
}

function head(out: number[], major: number, n: number): void {
  const m = major << 5;
  if (n < 24) out.push(m | n);
  else if (n < 0x100) out.push(m | 24, n);
  else if (n < 0x10000) out.push(m | 25, n >> 8, n & 0xff);
  else if (n < 0x100000000) out.push(m | 26, (n >>> 24) & 0xff, (n >>> 16) & 0xff, (n >>> 8) & 0xff, n & 0xff);
  else throw new RangeError("CBOR: length or integer too large");
}

function write(out: number[], v: CborValue): void {
  if (typeof v === "number") {
    if (!Number.isInteger(v)) throw new TypeError("CBOR: only integers");
    if (v >= 0) head(out, 0, v);
    else head(out, 1, -1 - v);
  } else if (typeof v === "string") {
    const b = new TextEncoder().encode(v);
    head(out, 3, b.length);
    for (const x of b) out.push(x);
  } else if (v instanceof Uint8Array) {
    head(out, 2, v.length);
    for (const x of v) out.push(x);
  } else if (typeof v === "boolean") {
    out.push(v ? 0xf5 : 0xf4);
  } else if (v === null) {
    out.push(0xf6);
  } else if (Array.isArray(v)) {
    head(out, 4, v.length);
    for (const x of v) write(out, x);
  } else {
    head(out, 5, v.size);
    for (const [k, x] of v) {
      write(out, k);
      write(out, x);
    }
  }
}

export function decode(bytes: Uint8Array): CborValue {
  const r = { pos: 0 };
  const v = read(bytes, r);
  if (r.pos !== bytes.length) throw new Error("CBOR: trailing bytes");
  return v;
}

function readLength(b: Uint8Array, r: { pos: number }, info: number): number {
  if (info < 24) return info;
  const n = info === 24 ? 1 : info === 25 ? 2 : info === 26 ? 4 : 0;
  if (n === 0) throw new Error("CBOR: unsupported length");
  let v = 0;
  for (let i = 0; i < n; i++) v = v * 256 + byteAt(b, r.pos++);
  return v;
}

function byteAt(b: Uint8Array, i: number): number {
  const x = b[i];
  if (x === undefined) throw new Error("CBOR: truncated");
  return x;
}

function read(b: Uint8Array, r: { pos: number }): CborValue {
  const first = byteAt(b, r.pos++);
  const major = first >> 5;
  const info = first & 0x1f;
  switch (major) {
    case 0:
      return readLength(b, r, info);
    case 1:
      return -1 - readLength(b, r, info);
    case 2: {
      const n = readLength(b, r, info);
      if (r.pos + n > b.length) throw new Error("CBOR: truncated");
      const v = b.slice(r.pos, r.pos + n);
      r.pos += n;
      return v;
    }
    case 3: {
      const n = readLength(b, r, info);
      if (r.pos + n > b.length) throw new Error("CBOR: truncated");
      const v = new TextDecoder().decode(b.subarray(r.pos, r.pos + n));
      r.pos += n;
      return v;
    }
    case 4: {
      const n = readLength(b, r, info);
      const a: CborValue[] = [];
      for (let i = 0; i < n; i++) a.push(read(b, r));
      return a;
    }
    case 5: {
      const n = readLength(b, r, info);
      const m: CborMap = new Map();
      for (let i = 0; i < n; i++) {
        const k = read(b, r);
        if (typeof k !== "number" && typeof k !== "string") throw new Error("CBOR: map key type");
        m.set(k, read(b, r));
      }
      return m;
    }
    case 7:
      if (first === 0xf4) return false;
      if (first === 0xf5) return true;
      if (first === 0xf6) return null;
      throw new Error("CBOR: unsupported simple value");
    default:
      throw new Error(`CBOR: unsupported major type ${major}`);
  }
}
