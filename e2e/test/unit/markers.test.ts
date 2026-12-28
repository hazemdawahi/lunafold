// The search of markers.ts finds a word in every form in which a hub gets or keeps it, and not one that is not there.
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { deflateSync, gzipSync } from "node:zlib";
import { afterAll, describe, expect, it } from "vitest";
import { find, frames, sha256, wordsIn, type Sent, type Wire } from "../../src/markers.ts";

const WORD = "w7f3a9c21e";
const OTHER = "w0b1c2d3e4";
const dir = mkdtempSync(join(tmpdir(), "lf-markers-"));
afterAll(() => rmSync(dir, { recursive: true, force: true }));

/** A frame as a WebSocket client sends it. */
function frame(text: string, o: { first?: boolean; last?: boolean; control?: boolean } = {}): Buffer {
  const body = Buffer.from(text);
  const mask = Buffer.from([7, 200, 31, 90]);
  const opcode = o.control ? 0x9 : o.first === false ? 0 : 1;
  const head = body.length < 126 ? Buffer.from([0, 0x80 | body.length]) : Buffer.from([0, 0x80 | 126, body.length >> 8, body.length & 255]);
  head[0] = (o.last === false ? 0 : 0x80) | opcode;
  return Buffer.concat([head, mask, body.map((b, i) => b ^ mask[i % 4]!)]);
}

describe("the words in some bytes", () => {
  it.each([
    ["as they are", Buffer.from(`a ${WORD} b`)],
    ["in another letter case", Buffer.from(`A_${WORD.toUpperCase()}_KEY`)],
    ["in base64, at each place", Buffer.from(["", "x", "xy"].map((x) => Buffer.from(`${x}${WORD} and more`).toString("base64")).join(" "))],
    ["in a git object", deflateSync(Buffer.from(`blob 12\0${WORD}`))],
    ["in the second of two packed parts", Buffer.concat([Buffer.from("head"), deflateSync(Buffer.from("nothing here")), gzipSync(Buffer.from(WORD))])],
  ])("%s", (_name, bytes) => {
    expect(wordsIn(bytes, [WORD, OTHER])).toEqual([WORD]);
  });

  it("a file's hash, as text and as bytes", () => {
    const hash = sha256(Buffer.from("a private file"));
    expect(wordsIn(Buffer.from(JSON.stringify({ hash })), [hash])).toEqual([hash]);
    expect(wordsIn(Buffer.concat([Buffer.from("x"), Buffer.from(hash, "hex")]), [hash])).toEqual([hash]);
  });
});

it("reads the messages of a socket, cut anywhere, in parts, and with a ping between two parts", () => {
  const long = `${"x".repeat(300)}${WORD}`;
  const all = Buffer.concat([frame("one"), frame(long), frame(WORD.slice(0, 5), { last: false }), frame("ping", { control: true }), frame(WORD.slice(5), { first: false })]);
  for (const size of [1, 7, all.length]) {
    const got: string[] = [];
    const read = frames((m) => got.push(m.toString()));
    for (let i = 0; i < all.length; i += size) read(all.subarray(i, i + size));
    expect(got).toEqual(["one", long, "ping", WORD]);
  }
});

it("finds a word in a table, a blob, a file's name, a log and a request, and says where", () => {
  const [state, logs] = [join(dir, "state"), join(dir, "logs")];
  mkdirSync(state);
  mkdirSync(logs);
  const db = new DatabaseSync(join(state, "hub.sqlite"));
  db.exec("PRAGMA journal_mode = WAL; CREATE TABLE entries (path TEXT, body BLOB, at INTEGER)");
  // Longer than a page of the file, so its bytes stand in several places there.
  db.prepare("INSERT INTO entries VALUES (?, ?, 1798322455535000000)").run(`${"p".repeat(4090)}${WORD}`, deflateSync(Buffer.from(`${WORD}_body`)));
  writeFileSync(join(state, "blob"), deflateSync(Buffer.from(WORD)));
  writeFileSync(join(state, `${WORD}_name`), "");
  writeFileSync(join(logs, "router.log"), `GET /v1/${WORD}\n`);
  const sent: Sent[] = [{ what: "POST /v1/ns/x/commit?a=1", bytes: Buffer.from(WORD), by: "" }];
  const hub = { state, logs: [logs, join(logs, "router.log")], wire: { sent } as unknown as Wire };
  const found = find(hub, [WORD, OTHER]);
  expect(found.filter((f) => !f.startsWith("the bytes of hub.sqlite")).sort()).toEqual([
    `POST /v1/ns/x/commit: ${WORD}`,
    `the bytes of ${join(logs, "router.log")}: ${WORD}`,
    `the bytes of blob: ${WORD}`,
    `the name of ${WORD}_name: ${WORD}`,
    `the table entries of hub.sqlite: ${WORD}`,
  ].sort());
  expect(find(hub, [OTHER])).toEqual([]);
  db.close();
});
