import { createHash as nodeHash } from "node:crypto";
import { describe, expect, it } from "vitest";
import { Buffer as PageBuffer, createHash, randomBytes, sha256 } from "../demo/node.ts";

// What the demo's hub has in the place of Node's parts gives the same answers as Node's (demo/node.ts).

const bytes = (n: number) => Uint8Array.from({ length: n }, (_, i) => (i * 131 + (i >> 8) * 7 + 3) & 255);
const TEXTS = ["", "plain", "Größe, 日本, 🌙", "\uFEFFwith a mark", "a\u0000b\r\n"];

describe("SHA-256", () => {
  it("is Node's for every length around its blocks, and for a big one", () => {
    for (const n of [...Array(300).keys(), 65_535, 1024 * 1024 + 7]) expect(sha256(bytes(n)).toString("hex")).toBe(nodeHash("sha256").update(bytes(n)).digest("hex"));
  });

  it("takes text and bytes, and gives its sum as bytes or as text", () => {
    for (const text of TEXTS) {
      expect(createHash("sha256").update(text).digest("hex")).toBe(nodeHash("sha256").update(text).digest("hex"));
      expect([...createHash("sha256").update(text).digest()]).toEqual([...nodeHash("sha256").update(text).digest()]);
    }
  });
});

describe("Buffer", () => {
  it("reads and writes text as Node's", () => {
    for (const text of TEXTS) {
      const [ours, nodes] = [PageBuffer.from(text), Buffer.from(text)];
      expect([...ours]).toEqual([...nodes]);
      expect(ours.toString("utf8")).toBe(nodes.toString("utf8"));
      expect(PageBuffer.byteLength(text)).toBe(Buffer.byteLength(text));
    }
    const all = String.fromCharCode(...Array(256).keys());
    for (const coding of ["latin1", "ascii"] as const) expect([...PageBuffer.from(all, coding)]).toEqual([...Buffer.from(all, coding)]);
  });

  it("codes every byte and every length as Node's", () => {
    for (const n of [0, 1, 2, 3, 4, 31, 32, 256, 1000]) {
      for (const coding of ["hex", "base64url"] as const) expect(PageBuffer.from(bytes(n)).toString(coding)).toBe(Buffer.from(bytes(n)).toString(coding));
      expect([...PageBuffer.from(Buffer.from(bytes(n)).toString("base64url"), "base64url")]).toEqual([...bytes(n)]);
    }
  });

  it("joins, cuts and writes numbers as Node's", () => {
    const made = (B: typeof PageBuffer) => {
      const head = B.alloc(14);
      head.writeUInt16LE(0xbeef, 1);
      head.writeUInt32LE(0xdeadbeef, 3);
      head.writeUInt32BE(0xfeedc0de, 9);
      const part = B.concat([head, B.from([1, 2, 3]), B.alloc(0)]).subarray(2, 16) as PageBuffer;
      return `${part.length} ${part.toString("hex")}`;
    };
    expect(made(PageBuffer)).toBe(made(Buffer as unknown as typeof PageBuffer));
  });

  it("copies what it is made from", () => {
    const from = bytes(4);
    const copy = PageBuffer.from(from);
    from[0] = 99;
    expect(copy[0]).toBe(3);
  });
});

it("random bytes have their length and differ", () => {
  expect(randomBytes(16)).toHaveLength(16);
  expect(randomBytes(16).toString("hex")).not.toBe(randomBytes(16).toString("hex"));
});
