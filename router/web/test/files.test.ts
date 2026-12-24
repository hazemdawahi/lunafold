import { describe, expect, it } from "vitest";
import conflictCopyEntry from "../../../contracts/examples/state/Entry.conflict-copy.json";
import emptyFile from "../../../contracts/examples/state/Entry.empty-file.json";
import entryFile from "../../../contracts/examples/state/Entry.file.json";
import symlinkEntry from "../../../contracts/examples/state/Entry.symlink.json";
import { D, type Entry } from "../src/contract.ts";
import { backoffDelay } from "../src/lib/backoff.ts";
import { crc32Hex, Crc32 } from "../src/lib/crc32.ts";
import { idempotencyKey, isUlid, ulid, ulidTime } from "../src/lib/ulid.ts";
import { BlobPolicyError, blobUrlFor, canNavigateTo, openBlobUrl } from "../src/files/blobPolicy.ts";
import { chunkRanges, contentIdOf, etagOf, hashBlob, hashBytes, symlinkContentId } from "../src/files/chunker.ts";
import { cleanDeviceName, conflictCopyName, conflictCopyPath } from "../src/files/conflictName.ts";
import { downloadFile, downloadRefusal } from "../src/files/download.ts";
import { decodeText, difference, editability, encodeText } from "../src/files/editorDoc.ts";
import { deleteChange, moveChange, resolveWithCopy, touchesProtected } from "../src/files/fileOps.ts";
import { chunkCount, fileKind, isEditable, maybeText } from "../src/files/fileTypes.ts";
import { baseName, crumbs, cutUtf8, extOf, isHiddenLitter, joinPath, nameProblem, parentOf, pathProblem, splitExt } from "../src/files/paths.ts";
import { ApiError } from "../src/api/errors.ts";

const enc = (s: string) => new TextEncoder().encode(s);

describe("hashing (state.md §2.3)", () => {
  it("matches the Entry.file example", async () => {
    const h = await hashBytes(enc("hello world\n"));
    expect(h.size).toBe(entryFile.size);
    expect(h.chunks).toEqual(entryFile.chunks);
    expect(h.crc32).toBe(entryFile.crc32);
    expect(h.contentId).toBe(entryFile.contentId);
    expect(etagOf(h.contentId)).toBe(entryFile.etag);
  });

  it("matches the empty-file example (no chunks)", async () => {
    const h = await hashBytes(new Uint8Array(0));
    expect(h.chunks).toEqual([]);
    expect(h.crc32).toBe(emptyFile.crc32);
    expect(h.contentId).toBe(emptyFile.contentId);
  });

  it("matches the symlink example", async () => {
    expect(await symlinkContentId(symlinkEntry.target)).toBe(symlinkEntry.contentId);
  });

  it("uses one chunk up to singleChunkMaxBytes, then fixed workerChunkBytes chunks", () => {
    expect(chunkRanges(0)).toEqual([]);
    expect(chunkRanges(D.singleChunkMaxBytes)).toEqual([[0, D.singleChunkMaxBytes]]);
    const size = D.singleChunkMaxBytes + 1;
    expect(chunkRanges(size)).toEqual([[0, size]]);
    expect(chunkRanges(D.workerChunkBytes + 5)).toEqual([
      [0, D.workerChunkBytes],
      [D.workerChunkBytes, D.workerChunkBytes + 5],
    ]);
  });

  it("hashes a multi-chunk file chunk by chunk with one CRC over the whole file", async () => {
    const bytes = new Uint8Array(D.workerChunkBytes + 1000);
    for (let i = 0; i < bytes.length; i++) bytes[i] = (i * 31) & 0xff;
    const progress: number[] = [];
    const h = await hashBlob(new Blob([bytes]), { onProgress: (done) => progress.push(done) });
    expect(h.chunks.map((c) => c.size)).toEqual([D.workerChunkBytes, 1000]);
    expect(progress).toEqual([D.workerChunkBytes, D.workerChunkBytes + 1000]);
    expect(h.crc32).toBe(crc32Hex(bytes));
    const first = await hashBytes(bytes.subarray(0, D.workerChunkBytes));
    expect(h.chunks[0]!.sha256).toBe(first.chunks[0]!.sha256);
    expect(h.contentId).toBe(await contentIdOf(h.chunks));
  });

  it("stops when aborted", async () => {
    const ctrl = new AbortController();
    ctrl.abort();
    await expect(hashBlob(new Blob([enc("x")]), { signal: ctrl.signal })).rejects.toMatchObject({ name: "AbortError" });
  });

  it("CRC-32 has the standard check value and is incremental", () => {
    expect(crc32Hex(enc("123456789"))).toBe("cbf43926");
    expect(new Crc32().update(enc("1234")).update(enc("56789")).hex()).toBe("cbf43926");
    expect(new Crc32().hex()).toBe("00000000");
  });
});

describe("conflict-copy names (state.md §8)", () => {
  it("matches the Entry.conflict-copy example", () => {
    const { path, deviceName, at } = conflictCopyEntry.conflictOf;
    expect(conflictCopyPath(path, deviceName, at)).toBe(conflictCopyEntry.path);
  });

  it("puts the counter before the closing parenthesis and keeps dotfiles whole", () => {
    expect(conflictCopyName("report.xlsx", "MacBook", Date.UTC(2026, 11, 16, 14, 30, 5), 2)).toBe("report (conflict from MacBook 2026-12-16 143005 2).xlsx");
    expect(conflictCopyName(".env", "MacBook", Date.UTC(2026, 0, 2, 3, 4, 5))).toBe(".env (conflict from MacBook 2026-01-02 030405)");
    expect(conflictCopyName("archive.tar.gz", "X", 0)).toBe("archive.tar (conflict from X 1970-01-01 000000).gz");
  });

  it("reduces the device name to [A-Za-z0-9 _-] and cuts it to deviceNameMaxChars", () => {
    expect(cleanDeviceName("Sam’s iPhone (2) 🚀")).toBe("Sams iPhone 2 ");
    expect(cleanDeviceName("x".repeat(80))).toHaveLength(D.deviceNameMaxChars);
  });

  it("cuts the stem on a code point boundary so the name fits segmentMaxBytes", () => {
    const name = conflictCopyName(`${"é".repeat(200)}.txt`, "Mac", 0);
    expect(new TextEncoder().encode(name).length).toBeLessThanOrEqual(D.segmentMaxBytes);
    expect(name.endsWith(" (conflict from Mac 1970-01-01 000000).txt")).toBe(true);
    expect(name.normalize("NFC")).toBe(name);
    expect(name).not.toContain("�");
  });
});

describe("paths (state.md §5)", () => {
  it("accepts normal paths", () => {
    for (const p of ["a", "docs/plan.md", ".env.example", "Ünïcode/файл.txt", "a b/c"]) expect(pathProblem(p)).toBeNull();
  });

  it("names the broken rule", () => {
    const cases: Array<[string, string]> = [
      ["", "empty"],
      ["/abs", "leading_slash"],
      ["dir/", "trailing_slash"],
      ["a//b", "empty_segment"],
      ["a/./b", "dot_segment"],
      ["../x", "dot_segment"],
      ["a\u0001b", "control_character"],
      ["a\u007fb", "control_character"],
      ["a\\b", "backslash"],
      ["é", "not_nfc"],
      ["x".repeat(256), "segment_too_long"],
      [`${"abcdefgh/".repeat(114)}x`, "path_too_long"],
    ];
    for (const [p, rule] of cases) expect([p, pathProblem(p)]).toEqual([p, rule]);
  });

  it("checks typed names as one NFC segment", () => {
    expect(nameProblem("a/b")).toBe("empty_segment");
    expect(nameProblem("é.txt")).toBeNull();
  });

  it("splits names and joins paths", () => {
    expect(splitExt(".env")).toEqual({ stem: ".env", ext: "" });
    expect(splitExt("a.tar.gz")).toEqual({ stem: "a.tar", ext: ".gz" });
    expect(extOf("Photo.JPG")).toBe("jpg");
    expect(joinPath("", "a")).toBe("a");
    expect(joinPath("d", "a")).toBe("d/a");
    expect(parentOf("a/b/c")).toBe("a/b");
    expect(parentOf("c")).toBe("");
    expect(baseName("a/b/c")).toBe("c");
    expect(crumbs("a/b")).toEqual([
      { name: "a", path: "a" },
      { name: "b", path: "a/b" },
    ]);
    expect(isHiddenLitter(".DS_Store")).toBe(true);
    expect(isHiddenLitter("._photo.jpg")).toBe(true);
    expect(isHiddenLitter(".env")).toBe(false);
    expect(cutUtf8("aé€😀", 6)).toBe("aé€");
    expect(cutUtf8("aé€😀", 10)).toBe("aé€😀");
  });
});

describe("ULIDs and idempotency keys (README.md §4)", () => {
  it("are lowercase Crockford ULIDs that encode their time", () => {
    const id = ulid(1_797_431_405_000);
    expect(isUlid(id)).toBe(true);
    expect(ulidTime(id)).toBe(1_797_431_405_000);
    expect(isUlid(idempotencyKey())).toBe(true);
    expect(isUlid("01ARZ3NDEKTSV4RRFFQ69G5FAV")).toBe(false); // uppercase
  });

  it("are strictly increasing within one millisecond", () => {
    const ids = Array.from({ length: 50 }, () => ulid(1_797_431_405_000));
    expect([...ids].sort()).toEqual(ids);
    expect(new Set(ids).size).toBe(50);
  });
});

describe("backoff (stream.md §4.3)", () => {
  it("is full jitter under min(reconnectMaxMs, base × factor^n)", () => {
    expect(backoffDelay(0, () => 0.999999)).toBe(999);
    expect(backoffDelay(3, () => 0.5)).toBe(4000);
    expect(backoffDelay(20, () => 0.999999)).toBe(29999);
    expect(backoffDelay(5, () => 0)).toBe(0);
  });
});

describe("file kinds and download limits (files-api.md §9)", () => {
  it("maps extensions to preview kinds and explicit types", () => {
    expect(fileKind("a.md")).toMatchObject({ preview: "text", inline: true });
    expect(fileKind("a.PDF")).toMatchObject({ preview: "pdf", mime: "application/pdf", inline: true });
    expect(fileKind("a.svg")).toMatchObject({ preview: "svg", mime: "image/svg+xml" });
    expect(fileKind("a.xlsx").preview).toBe("sheet");
    expect(fileKind("a.html")).toMatchObject({ preview: "text", mime: "text/plain" });
    expect(fileKind("a.unknownext")).toMatchObject({ preview: "none", mime: "application/octet-stream", inline: false });
    expect(maybeText("Makefile", 100)).toBe(true);
    expect(maybeText("blob.bin", D.editorMaxBytes + 1)).toBe(false);
  });

  it("counts chunks like the router and refuses downloads above downloadMaxChunkReads", () => {
    expect(chunkCount(0)).toBe(0);
    expect(chunkCount(D.singleChunkMaxBytes)).toBe(1);
    expect(chunkCount(D.singleChunkMaxBytes + 1)).toBe(1);
    expect(chunkCount(D.workerChunkBytes * 2 + 1)).toBe(3);
    const free = { downloadMaxChunkReads: 900 };
    expect(downloadRefusal(900 * D.workerChunkBytes, free)).toBeNull();
    expect(downloadRefusal(900 * D.workerChunkBytes + 1, free)).toMatch(/too large/);
    expect(downloadRefusal(900 * D.workerChunkBytes + 1, null)).toBeNull();
    expect(() => downloadFile("spc_x", "big.bin", "big.bin", 900 * D.workerChunkBytes + 1, { ...free } as never)).toThrow(ApiError);
  });
});

describe("blob URL policy (auth.md §9)", () => {
  it("creates blob URLs only for display types and opens only navigable ones", () => {
    const url = blobUrlFor(new Uint8Array([1]), "image/png");
    expect(url.startsWith("blob:")).toBe(true);
    URL.revokeObjectURL(url);
    for (const bad of ["text/html", "application/xhtml+xml", "text/xml", "application/octet-stream", ""]) {
      expect(() => blobUrlFor(new Uint8Array([1]), bad)).toThrow(BlobPolicyError);
    }
    expect(canNavigateTo("application/pdf")).toBe(true);
    expect(canNavigateTo("image/svg+xml")).toBe(false);
    expect(() => openBlobUrl("blob:x", "text/html")).toThrow(BlobPolicyError);
    expect(() => openBlobUrl("https://evil.example/x.pdf", "application/pdf")).toThrow(BlobPolicyError);
  });
});

describe("single-change helpers (files-api.md §8)", () => {
  const file = { ...entryFile, conflictOf: null } as unknown as Entry;
  const dir = { path: "docs", kind: "dir", version: 7 } as unknown as Entry;

  it("flags changes that touch protected paths on either side of a move", () => {
    expect(touchesProtected({ op: "put", path: ".claude/settings.json" } as never, false)).toBe(true);
    expect(touchesProtected(moveChange(file, ".git/config"), false)).toBe(true);
    expect(touchesProtected(moveChange({ ...file, path: ".claude/x.md" } as Entry, "notes/x.md"), false)).toBe(true);
    expect(touchesProtected(deleteChange(file), false)).toBe(false);
    // Folded in a case-insensitive space (state.md §10.4).
    expect(touchesProtected(moveChange(file, ".Claude/settings.json"), true)).toBe(true);
    expect(touchesProtected(moveChange(file, ".Claude/settings.json"), false)).toBe(false);
  });

  it("builds delete, move and resolve changes with the right bases", () => {
    expect(deleteChange(file)).toEqual({ op: "delete", path: "docs/hello.txt", base: { version: 43 } });
    expect(deleteChange(dir)).toEqual({ op: "delete", path: "docs", base: { version: 7 }, recursive: true });
    expect(moveChange(file, "docs/hi.txt")).toEqual({ op: "move", from: "docs/hello.txt", to: "docs/hi.txt", base: { version: 43 }, toBase: { absent: true } });
    const copy = conflictCopyEntry as unknown as Entry;
    expect(resolveWithCopy(copy, { version: 41 } as Entry)).toEqual({
      op: "move",
      from: copy.path,
      to: "docs/plan.md",
      base: { version: 44 },
      toBase: { version: 41 },
    });
    expect((resolveWithCopy(copy, null) as { toBase?: unknown }).toBase).toEqual({ absent: true });
  });
});

describe("editor text (files-api.md §11.2)", () => {
  it("keeps BOM and CRLF line endings on save", () => {
    const bytes = new Uint8Array([0xef, 0xbb, 0xbf, ...enc("a\r\nb\r\n")]);
    const d = decodeText(bytes)!;
    expect(d).toMatchObject({ text: "a\nb\n", bom: true, eol: "\r\n", mixedEol: false });
    expect([...encodeText(`${d.text}c\n`, d)]).toEqual([0xef, 0xbb, 0xbf, ...enc("a\r\nb\r\nc\r\n")]);
  });

  it("detects mixed endings and writes the dominant one", () => {
    const d = decodeText(enc("a\nb\nc\r\nd\n"))!;
    expect(d).toMatchObject({ eol: "\n", mixedEol: true });
    expect(new TextDecoder().decode(encodeText(d.text, d))).toBe("a\nb\nc\nd\n");
    expect(decodeText(enc("a\rb\rc"))!.eol).toBe("\r");
  });

  it("refuses invalid UTF-8, binary and oversized files", () => {
    expect(decodeText(new Uint8Array([0xc3, 0x28]))).toBeNull();
    expect(decodeText(new Uint8Array([0x61, 0x00, 0x62]))).toBeNull();
    expect(editability(10, null)).toEqual({ editable: false, reason: "not_utf8" });
    expect(editability(D.editorMaxBytes + 1, decodeText(enc("x")))).toEqual({ editable: false, reason: "too_large" });
    expect(editability(1, decodeText(enc("x")))).toEqual({ editable: true });
  });

  it("offers the editor for text that is not too much of it, by the file's name and size", () => {
    const file = (path: string, size = 10, kind = "file") => ({ path, size, kind }) as Entry;
    expect([file("a.md"), file("src/a.ts"), file("Makefile")].map(isEditable)).toEqual([true, true, true]);
    expect([file("a.png"), file("a.pdf"), file("a.md", D.editorMaxBytes + 1), file("docs", 0, "dir"), file("a.md", 0, "symlink"), null].map(isEditable)).toEqual([false, false, false, false, false, false]);
  });

  it("finds the one stretch that differs, so that what is around it stays where it is", () => {
    const apply = (from: string, to: string) => {
      const d = difference(from, to);
      return from.slice(0, d.from) + d.insert + from.slice(d.to);
    };
    expect(difference("one\ntwo\nthree\n", "one\nTWO\nthree\n")).toEqual({ from: 4, to: 7, insert: "TWO" });
    expect(difference("same", "same")).toEqual({ from: 4, to: 4, insert: "" });
    // What is the same at both ends is counted once.
    expect(difference("aa", "aaa")).toEqual({ from: 2, to: 2, insert: "a" });
    for (const [from, to] of [["", "x"], ["x", ""], ["aaa", "aa"], ["abcabc", "abc"], ["a\nb\n", "a\nx\nb\n"], ["🙂", "🙃"]] as const) expect(apply(from, to)).toBe(to);
  });
});
