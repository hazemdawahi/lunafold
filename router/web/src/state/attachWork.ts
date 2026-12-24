import { D } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { filesApi } from "../api/routes.ts";
import { hashBlob } from "../files/chunker.ts";
import { caseInsensitiveOf } from "../files/pathRules.ts";
import { commit, prepareFile, putChange, recheckIfStale, type PreparedFile } from "../files/upload.ts";
import { uploadProblem } from "../files/uploadFlow.ts";
import type { AttachPlace } from "./attach.ts";

// What makes a photo or a file ready to go with a prompt (state/attach.ts loads this with the first one).

export type Ready = { kind: "photo"; sha256: string; mimeType: string; /** What was sent, when this page sent it. */ blob?: Blob } | { kind: "file"; file: PreparedFile };

/** What Claude reads as it is, and every browser can write. */
const AS_IT_IS = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);
/** One blob holds a picture whole. */
const PHOTO_MAX_BYTES = D.chunkMaxBytes;

interface Decoded {
  source: CanvasImageSource;
  width: number;
  height: number;
  close(): void;
}

/** The picture itself, turned the way it was taken. Safari opens a HEIC photo; other browsers say they cannot. */
async function decode(blob: Blob): Promise<Decoded> {
  try {
    const b = await createImageBitmap(blob, { imageOrientation: "from-image" });
    return { source: b, width: b.width, height: b.height, close: () => b.close() };
  } catch {
    const url = URL.createObjectURL(blob);
    const img = new Image();
    img.src = url;
    try {
      await img.decode();
    } catch {
      URL.revokeObjectURL(url);
      throw new Error("This browser cannot open the picture.");
    }
    return { source: img, width: img.naturalWidth, height: img.naturalHeight, close: () => URL.revokeObjectURL(url) };
  }
}

const drawn = (canvas: HTMLCanvasElement, type: string, quality?: number) =>
  new Promise<Blob>((resolve, reject) => canvas.toBlob((b) => (b ? resolve(b) : reject(new Error("The picture could not be made smaller."))), type, quality));

/** A photo at the size Claude reads: at most `webPhotoMaxEdgePx` on its long side, and small enough for one blob. */
export async function smallPhoto(file: Blob): Promise<Blob> {
  const picture = await decode(file);
  try {
    let scale = Math.min(1, D.webPhotoMaxEdgePx / Math.max(picture.width, picture.height));
    if (scale === 1 && file.size <= PHOTO_MAX_BYTES && AS_IT_IS.has(file.type)) return file;
    // A screenshot keeps its sharp letters; a photo is far smaller as a JPEG.
    const type = file.type === "image/png" ? "image/png" : "image/jpeg";
    for (let tries = 0; tries < 6; tries++) {
      const canvas = document.createElement("canvas");
      canvas.width = Math.max(1, Math.round(picture.width * scale));
      canvas.height = Math.max(1, Math.round(picture.height * scale));
      const to = canvas.getContext("2d")!;
      const as = tries === 0 ? type : "image/jpeg";
      if (as === "image/jpeg") {
        to.fillStyle = "#ffffff";
        to.fillRect(0, 0, canvas.width, canvas.height);
      }
      to.drawImage(picture.source, 0, 0, canvas.width, canvas.height);
      const blob = await drawn(canvas, as, 0.86);
      if (blob.size <= PHOTO_MAX_BYTES) return blob;
      if (tries > 0) scale *= 0.8;
    }
    throw new Error("The picture is too big.");
  } finally {
    picture.close();
  }
}

export async function readyPhoto(file: File, signal: AbortSignal, onDone: (done: number) => void): Promise<Ready> {
  const small = await smallPhoto(file);
  onDone(0.3);
  const { chunks } = await hashBlob(small, { signal });
  const { sha256 } = chunks[0]!;
  const { missing } = await filesApi.blobsMissing([sha256]);
  onDone(0.45);
  if (missing.includes(sha256)) await filesApi.putBlob(sha256, small, signal);
  return { kind: "photo", sha256, mimeType: small.type || "image/jpeg", blob: small };
}

export async function readyFile(file: File, signal: AbortSignal, onDone: (done: number) => void): Promise<Ready> {
  const problem = uploadProblem(file.name, file.size, true);
  if (problem) throw new Error(problem);
  // Reading it is quick, sending it is not: the line goes on with what is sent.
  const prepared = await prepareFile(file, file.name, {
    signal,
    onProgress: (p) => onDone(p.phase === "hashing" ? 0.15 * (p.doneBytes / Math.max(1, p.totalBytes)) : 0.15 + 0.85 * (p.totalBytes === 0 ? 1 : p.doneBytes / p.totalBytes)),
  });
  return { kind: "file", file: prepared };
}

/** "notes (2).pdf": the next name for a file whose name is taken. */
export function nextName(name: string, n: number): string {
  if (n < 2) return name;
  const dot = name.lastIndexOf(".");
  return dot > 0 ? `${name.slice(0, dot)} (${n})${name.slice(dot)}` : `${name} (${n})`;
}

const NAMES = 30;

/** Puts files into a folder, each under a free name, and says their names in it. The same file twice stays one file. */
export async function putInto({ spaceId, dir }: AttachPlace, files: readonly PreparedFile[]): Promise<string[]> {
  const caseInsensitive = await caseInsensitiveOf(spaceId);
  const names: string[] = [];
  for (const file of files) {
    await recheckIfStale(file);
    let put: string | null = null;
    for (let n = 1; n <= NAMES && put === null; n++) {
      const name = nextName(file.path, n);
      const path = dir ? `${dir}/${name}` : name;
      const problem = uploadProblem(path, file.blob.size, caseInsensitive);
      if (problem) throw new Error(`${name}: ${problem}`);
      try {
        await commit(spaceId, [putChange(file, { absent: true }, { path })], { message: "attached to a session", autoParents: true });
        put = name;
      } catch (e) {
        if (!isApiError(e, "conflict", "case_conflict")) throw e;
      }
    }
    if (put === null) throw new Error(`${file.path}: every name for it is taken.`);
    names.push(put);
  }
  return names;
}
