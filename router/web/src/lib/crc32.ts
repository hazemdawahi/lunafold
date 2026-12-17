// CRC-32/ISO-HDLC (zlib crc32), state.md §2.3.
const TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

/** Incremental CRC-32: feed chunks in order, then `hex()`. */
export class Crc32 {
  private crc = 0xffffffff;

  update(bytes: Uint8Array): this {
    let c = this.crc;
    for (let i = 0; i < bytes.length; i++) c = TABLE[(c ^ bytes[i]!) & 0xff]! ^ (c >>> 8);
    this.crc = c;
    return this;
  }

  value(): number {
    return (this.crc ^ 0xffffffff) >>> 0;
  }

  /** 8 lowercase hex digits (`"00000000"` for no input). */
  hex(): string {
    return this.value().toString(16).padStart(8, "0");
  }
}

export function crc32Hex(bytes: Uint8Array): string {
  return new Crc32().update(bytes).hex();
}
